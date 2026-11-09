// 5.17.1 连接状态判定 / 5.17.2 探活与恢复 / 5.17.7 长时间离线升级告警。
//
// 三条不可动摇的原则（5.17.0）：
//   1. 服务端是唯一权威数据源——本地只有"待落库快照"，禁止向用户呈现
//      "已保存到本地"这类说法，只有"已保存（到服务端）"与"未保存"两种；
//   2. 离线是降级窗口，不是工作模式；
//   3. 绝不静默丢弃——任何一层兜底失效都必须升级为可见告警。

import { ApiRequestError, api } from '../api/client'
import * as outbox from './outbox'

/** 4.4.2.4 保存状态机的六种取值。 */
export type SyncState = 'synced' | 'saving' | 'dirty' | 'deferred' | 'conflict' | 'error'

/**
 * 4.4.2.4 的 reason 枚举。
 *
 * `quota` 是 5.17.4 的"本地草稿空间已满" —— 它属于 `error`（不可自愈）而不属于
 * `deferred`。两者混用的后果是：quota 时仍在探活重试，而重试对一个写不进
 * localStorage 的浏览器毫无意义，只会把"请立刻复制正文"这个唯一有效的动作
 * 埋在一堆无谓请求里。
 */
export type DeferReason =
  | 'offline'
  | 'server_busy'
  | 'db_busy'
  | 'maintenance'
  | 'auth_expired'
  | 'disk_full'
  | 'quota'
  /**
   * 【第 28 轮】保存请求被服务端**按内容拒绝**（400 INVALID_ARGUMENT：
   * 请求体格式错误、正文超过 8 MiB、version < 1 等），不是网络问题、
   * 更不是「笔记被删了」。内容仍在 outbox 与草稿里，用户改小正文后可自愈，
   * 故归 deferred 继续重试，但状态条必须说清真正原因，别让人误判成离线。
   */
  | 'request_rejected'
  /**
   * 【第五十九轮】有改动**注定存不进原处**：那篇笔记已在别处删除 / 移进回收站
   * （PUT 恒回 400/404）。属于 `error` 而不属于 `deferred`：网络再好也不会自愈，
   * 重试只会刷服务端日志。内容是留在队列与草稿里的，用户在状态条上选择
   * "另存为新笔记 / 复制正文 / 下载 .md"。
   */
  | 'orphan'

export interface SyncStatus {
  state: SyncState
  reason: DeferReason | null
  /** 待落库篇数（deferred 呈现"离线 · N 项待保存"）。 */
  pending: number
  /** 已重试次数。 */
  attempt: number
}

type Listener = (s: SyncStatus) => void

const listeners = new Set<Listener>()

let cur: SyncStatus = { state: 'synced', reason: null, pending: 0, attempt: 0 }

function emit(): void {
  cur = { ...cur, pending: outbox.size() }
  for (const l of listeners) l(cur)
}

export function subscribe(l: Listener): () => void {
  listeners.add(l)
  l(cur)
  return () => listeners.delete(l)
}

export function status(): SyncStatus {
  return cur
}

export function setState(state: SyncState, reason: DeferReason | null = null): void {
  cur.state = state
  cur.reason = reason
  if (state !== 'deferred') cur.attempt = 0
  emit()
}

/**
 * 标记「有未保存改动」。
 *
 * **不得用 setState('dirty') 直接覆盖**：deferred / error / conflict 期间用户
 * 继续打字会把状态打回 dirty，而 4.12 连接状态条的可见判据是
 * `state === 'deferred' || 'error'` —— 黄条随之消失，状态栏又退回「未保存」。
 * 于是每次击键都在「黄条 ↔ 未保存」之间来回跳，用户既看不到稳定告警，也
 * 丢失了「N 项待保存」的计数。手动 4 判据要求黄条**常驻**，故这三个态不覆盖。
 */
export function markDirty(): void {
  if (cur.state === 'deferred' || cur.state === 'error' || cur.state === 'conflict') return
  //
  // 【第七轮性能】已经脏了就不再广播：`emit()` 会把新对象推给**所有**订阅者，
  // 每个订阅方随即重渲染（编辑器状态栏 + 连接状态条）。而 `markDirty()` 是每
  // 击键一次的。状态从 dirty 到 dirty 没有任何信息量 —— pending 计数只跟着
  // 队列增减走，不跟着打字变。
  if (cur.state === 'dirty') return
  setState('dirty')
}

/** 5.17.2：探活间隔 1→2→4→8→16→30s（封顶），每次叠加 ±20% 抖动。 */
const BACKOFF_MS = [1000, 2000, 4000, 8000, 16000, 30000]

/**
 * 抖动不是可选优化：多标签页（4.8）与多设备会同时恢复，不加抖动会在同一秒
 * 打出一片请求。
 */
function jitter(ms: number): number {
  return Math.round(ms * (0.8 + Math.random() * 0.4))
}

let timer: number | null = null
let attempt = 0
let offlineSince = 0
let escalated = false

/** 5.17.7：持续离线 ≥ 30 分钟升级为模态告警一次。 */
const ESCALATE_MS = 30 * 60 * 1000

/**
 * 5.17.7 的**第二个**阈值：累计未落库改动 ≥ 200 次。
 *
 * 方案书给的是"**或**"——两个阈值满足任一即升级。只实现 30 分钟那一条的话，
 * 高频短时离线（网络反复抖动、每敲几个字就掉一次）永远触发不了告警：
 * 每次掉线只有几十秒，但改动已经累积了几百次，风险反而比"安静地离线半小时"
 * 更高。故两条都要。
 *
 * 计数口径：每有一次「本该落库却没落库」的改动 +1（即每次进入暂缓的保存尝试），
 * flush 全部成功后清零。
 */
const ESCALATE_CHANGES = 200
let deferredChanges = 0

let onEscalate: ((minutes: number) => void) | null = null
let onFlush: (() => Promise<boolean>) | null = null
let onReconnected: ((n: number) => void) | null = null
let onAuthExpired: (() => void) | null = null

export function setHandlers(h: {
  flush: () => Promise<boolean>
  reconnected: (n: number) => void
  escalate: (minutes: number) => void
  /** 5.17.2：探活返回 401 —— 先落草稿（调用前已完成）再跳登录。 */
  authExpired: () => void
}): void {
  onFlush = h.flush
  onReconnected = h.reconnected
  onEscalate = h.escalate
  onAuthExpired = h.authExpired
}

function clearTimer(): void {
  if (timer !== null) {
    clearTimeout(timer)
    timer = null
  }
}

/** 探活结果的三种形态：可用 / 不可达 / 认证失效。 */
type ProbeResult = 'up' | 'down' | 'auth'

/**
 * 5.17.2 探活：GET /api/ping → 204。
 *
 * 它是判定"已恢复"的**唯一依据**。`navigator.onLine` 只作加速信号：连着 Wi-Fi
 * 但无外网、captive portal、服务进程崩溃、TLS 证书错误——这些场景下它一律返回
 * true，且恰好全部命中自托管部署的常见故障。
 *
 * **401 必须单独识别**：ping 走的是 `AuthLite`（只校验签名与 exp），返回 401
 * 说明会话已失效。若把它当成"不可达"，探活会一直退避重试，而这时服务其实是
 * 活着的 —— 用户看到的是"一直在离线黄条里"，真正的处置（重新登录）永远不触发。
 */
async function probe(): Promise<ProbeResult> {
  try {
    await api.get('/api/ping')
    return 'up'
  } catch (e) {
    if (e instanceof ApiRequestError && e.status === 401) return 'auth'
    return 'down'
  }
}

async function tick(): Promise<boolean> {
  clearTimer()
  const r = await probe()
  if (r === 'auth') {
    // 5.17.2：先落草稿（save 路径在发请求**之前**已写过，此处补一次确保
    // 队列里每一篇都在盘上）→ 再跳登录。停止探活：登录后自然会重新开始。
    for (const it of outbox.items()) outbox.writeDraft(it)
    setState('deferred', 'auth_expired')
    stopProbing()
    onAuthExpired?.()
    return false
  }
  if (r === 'up') {
    const n = outbox.size()
    attempt = 0
    offlineSince = 0
    escalated = false
    if (n > 0 && onFlush) {
      setState('saving')
      const done = await onFlush()
      if (done) {
        // 全部落库：累计改动归零（否则第二次离线会立刻又触发升级）。
        deferredChanges = 0
        escalated = false
        setState('synced')
        onReconnected?.(n)
        return true
      }
      /*
       * 【第五十九轮】flush 把状态置成 `error`（orphan / disk_full / quota）时
       * **不得**继续往下覆盖成 deferred：那会把"内容存不进原处"退化成"网络暂时
       * 不通"，于是退避重试到天荒地老，而用户看不到唯一有效的动作
       * （另存为新笔记 / 复制正文 / 下载 .md）。
       */
      if (cur.state === 'error') return false
    } else {
      setState('synced')
      return true
    }
  }

  // 仍在离线：累计次数，检查升级阈值。
  cur.attempt = ++attempt
  if (!offlineSince) offlineSince = Date.now()
  const elapsed = Date.now() - offlineSince
  // 5.17.7：两个阈值是"或"的关系，满足任一即升级。
  if (!escalated && onEscalate && (elapsed >= ESCALATE_MS || deferredChanges >= ESCALATE_CHANGES)) {
    escalated = true
    onEscalate(Math.floor(elapsed / 60000))
  }
  setState('deferred', cur.reason ?? 'offline')
  schedule()
  return false
}

function schedule(): void {
  const idx = Math.min(attempt, BACKOFF_MS.length - 1)
  timer = window.setTimeout(() => void tick(), jitter(BACKOFF_MS[idx]))
}

/** 进入暂缓态并启动探活（5.17.3 标准动作序列第 4 步）。 */
export function defer(reason: DeferReason): void {
  // 5.17.7 第二阈值的计数点：又一次"本该落库却没落库"的改动。
  deferredChanges++
  setState('deferred', reason)
  if (timer === null) {
    if (!offlineSince) offlineSince = Date.now()
    schedule()
  }
}

/**
 * 5.17.2 加速：online 事件触发时**立即**探活一次（不等退避计时）。
 * 用户点"立即重试"与暂缓态下按 `Ctrl+S` 同样走这里。
 *
 * 返回值是"是否已恢复"，**不是** void：5.17.2 规定暂缓态下按保存"不得给出
 * 一个无反馈的静默点击"，调用方要拿它决定提示文案。
 */
export async function probeNow(): Promise<boolean> {
  attempt = 0
  return await tick()
}

export function stopProbing(): void {
  clearTimer()
  attempt = 0
  offlineSince = 0
  escalated = false
  deferredChanges = 0
}

/**
 * 5.17.1 加速信号注册：offline 事件让 UI 立即进入离线态；online 事件**只用于
 * 立刻触发一次探活**，不得据此判定"已恢复"。
 */
let started = false
export function startNetworkSignals(): void {
  if (started) return
  started = true
  window.addEventListener('offline', () => {
    if (outbox.size() > 0) defer('offline')
  })
  window.addEventListener('online', () => {
    probeNow()
  })
}
