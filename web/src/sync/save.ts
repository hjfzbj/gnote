// 保存链路：5.17.3 标准动作序列、歧义消解（三方比较）、5.17.5 最后一次 flush。
//
// **本文件最容易写错的地方**是三方比较的第 3 行（5.17.3 原文强调）：直觉写法是
// "拿到新 version 直接 PUT"，但 version 一旦匹配服务端就会接受——另一设备的改动
// 被静默覆盖，用户毫无察觉。三方比较是唯一能区分"我自己重放"与"别人改过"的
// 手段，这也正是 outbox 必须存 baseContent 的原因。

import { ApiRequestError, api, classifyFetchError } from '../api/client'
import { ErrorCode } from '@shared/types'
import * as outbox from './outbox'
import { type DeferReason, defer, markDirty, setState, status } from './connection'

/**
 * 这篇笔记**再也存不进去了**（被删除 / 在回收站里 / uid 非法等终态 4xx）。
 *
 * 【第二十三轮 · 真实缺陷】此前这类失败会掉进 `reasonOf` 的兜底分支、被归类成
 * `offline`（它的兜底就是"其余一律算离线"），于是"笔记已被删除"被当成
 * "服务不可用"处理：
 *
 *   · 保存进 deferred ⇒ 连接层启动**探活 + 重试**，用户每敲一个字再入队一次；
 *   · 状态栏黄条常驻"离线"、下面反复提示"是否恢复草稿"；
 *   · 服务端控制台被一轮轮 PUT 刷屏 —— 用户看到的就是"系统错乱 / 崩溃"。
 *
 * 终态 4xx 与离线是**两类性质完全相反的失败**：离线会自己好，它永远不会好。
 * 对一个注定失败的请求做退避重试只会放大故障，正确动作是
 * **出队 + 上报孤儿 + 停手**（与 5.17 的"绝不静默丢弃"一致：内容交 UI 处置）。
 */
export class NoteGoneError extends Error {
  readonly uid: string
  readonly title: string
  constructor(uid: string, title: string, message: string) {
    super(message || '笔记已不可编辑')
    this.name = 'NoteGoneError'
    this.uid = uid
    this.title = title
  }
}

/**
 * **不可重试的客户端错误**（4xx 终态）。
 *
 * 逐类排除后剩下的 4xx 一律判终态，理由：
 *   · 401 —— 鉴权过期，有专门通路（跳登录，不该出队）；
 *   · 409 —— 版本冲突，由 `putOnce` 抛 ConflictError 走冲突弹窗；
 *   · 429 —— 限流，**可重试**（`reasonOf` 里归 server_busy）；
 *   · 其余 400 / 403 / 404 / 422 —— 请求本身不可能成功，重试一万次也一样。
 *
 * 实测两种就是这条路径：软删除后 PUT 回 **400 INVALID_ARGUMENT**
 * （"笔记在回收站中，请先恢复再编辑"），彻底删除后回 **404 NOT_FOUND**。
 * 只认 404 会漏掉前一种 —— 而"移入回收站"恰恰是最常用的删除方式。
 */
export function isTerminalClientError(e: unknown): boolean {
  if (!(e instanceof ApiRequestError)) return false
  if (e.status === 404 || e.status === 410) return true
  // 【第 28 轮】400 里只有「笔记在回收站 / 已删除」才是真的存不回原处。
  // 其余 400（请求体格式错误、正文超过服务端 8 MiB 上界、version < 1）
  // 是**请求本身**不合格，原来一律按 note_gone 处理：贴 orphan 标签、
  // 状态条写「笔记已在别处删除」、引导「另存为副本」，用户会以为笔记丢了，
  // 而另存副本还会丢掉原笔记的版本历史 / 标签 / 文件夹关联。
  if (e.status === 400 && /回收站|已删除|不可编辑/.test(e.message)) return true
  return false
}

/** 冲突请求：由 flush 抛出，交给 UI 弹 3.1 的冲突弹窗。 */
export interface ConflictPayload {
  uid: string
  title: string
  serverVersion: number
  serverTitle: string
  serverContent: string
  localTitle: string
  localContent: string
  /**
   * D8：本地这次编辑的属性快照（随 OutboxItem.metadata 走同一把乐观锁）。
   *
   * 冲突「另存为副本」用它补齐副本的图标 / 封面 / 别名 / 自定义属性；
   * 缺失时回落到 GET 到的服务端 metadata。
   */
  localMetadata?: Record<string, unknown>
}

export class ConflictError extends Error {
  readonly payload: ConflictPayload
  constructor(p: ConflictPayload) {
    super('版本冲突')
    this.name = 'ConflictError'
    this.payload = p
  }
}

/**
 * 4.4.2.1：**自动保存**遇 409 时不得直接弹窗。
 *
 * 自动保存是 1.5 s 防抖触发的，用户正在连续输入；此时弹出模态框会打断写作，
 * 且用户大概率正在打字、随手一点就可能选错出口。方案书为此写死了另一条路径：
 * 暂停自动保存定时器 + 状态栏显示"版本冲突 · 点击解决"，**用户显式点击**后才
 * 按 3.1 弹窗。
 *
 * 故冲突载荷先存在这里，由 UI 在用户点击时取走。
 */
let pending: ConflictPayload | null = null

export function pendingConflict(): ConflictPayload | null {
  return pending
}

export function clearPendingConflict(): void {
  pending = null
}

/**
 * 冲突裁决的**状态收口**：清掉该笔记的待落库快照、本地草稿（含其它标签页写的）
 * 与悬空的冲突载荷。
 *
 * 3.1 的三个出口里，`另存为副本` 与 `放弃我的修改` 都意味着本地内容已另有归宿
 * （副本笔记里 / 明确不要了）。此时队列里那份快照若不清掉，它会继续参与 flush：
 * GET + 三方比较 → 基准还是旧的 → 又撞同一把乐观锁 → **再次弹窗**，用户被钉在
 * 循环里；草稿不清，则下一次进入笔记又会问"是否恢复草稿"（用户实测）。
 *
 * `保留我的修改` **不能**走这里：它的内容还要靠队列里那份快照发出去，清了就没了。
 */
export function settleConflict(uid: string): void {
  outbox.purgeDraft(uid)
  clearPendingConflict()
}

/**
 * 冲突弹窗被关闭但**未裁决**（`Esc`）时，把载荷还回 `pending`。
 *
 * `openConflict()` 取出载荷后会清空 pending。此时若直接关掉弹窗，状态栏虽然还
 * 显示"版本冲突 · 点击解决"，再点却取不到载荷 —— 用户再也打不开这个弹窗，
 * 冲突永远无法裁决。故关闭时必须还回去（仅当队列里仍有该笔记的快照时才需要）。
 */
export function restorePendingConflict(p: ConflictPayload): void {
  pending = p
}

let onConflict: ((p: ConflictPayload) => Promise<void>) | null = null
let onOrphan: ((uid: string, title: string) => void) | null = null

export interface SaveHandlers {
  conflict: (p: ConflictPayload) => Promise<void>
  orphan: (uid: string, title: string) => void
}

/**
 * 注册冲突 / 孤儿处理器。
 *
 * **返回上一组处理器**，调用方须在卸载时用它交还（5.17.5：编辑器页与根级
 * App 都注册时，后注册者会永久覆盖前者；离开编辑器页后若不交还，冲突弹窗
 * 会持续指向已销毁的组件 —— 表现为"冲突了但没有任何弹窗"）。
 */
export function setSaveHandlers(h: SaveHandlers): SaveHandlers {
  const prev: SaveHandlers = {
    conflict: onConflict ?? (async () => {}),
    orphan: onOrphan ?? (() => {}),
  }
  onConflict = h.conflict
  onOrphan = h.orphan
  return prev
}

/** 5.17.1：把失败归为暂缓 reason。507 DISK_FULL 单独处理（不重试、不进暂缓）。 */
export function reasonOf(e: unknown): DeferReason {
  if (e instanceof ApiRequestError) {
    if (e.status === 401) return 'auth_expired'
    if (e.status === 507 || e.code === ErrorCode.DISK_FULL) return 'disk_full'
    if (e.status === 503) return e.code === ErrorCode.DB_BUSY ? 'db_busy' : 'server_busy'
    if (e.status >= 500 || e.status === 429) return 'server_busy'
    // 400 / 403 / 422 既不是网络故障也不是笔记消失：说「离线」会把用户
    // 引向错误的排查方向。409 保留原路径（由 resolveAndPut 做三方比较消歧）。
    if (e.status === 400 || e.status === 403 || e.status === 422) return 'request_rejected'
  }
  return 'offline'
}

export function isNetworkFailure(e: unknown): boolean {
  return classifyFetchError(e) !== null
}

/**
 * 5.17.3：对**尚未在服务端创建**的那篇发 POST，而不是 PUT。
 *
 * `PUT /api/notes/:uid` 对不存在的 uid 恒回 404，而 404 属于"终态 4xx"——
 * 若被 `isTerminalClientError` 归类，就会走到「笔记已被删除 / 内容存不回原处」。
 * 对离线新建而言这是**双重伤害**：不仅没建出来，还把内容踢成 orphan 态，用户的
 * 第一段输入随即陷入"等待救援"。故 `isNew` 的快照遇到 404 必须换成 POST。
 */
async function createViaPost(it: outbox.OutboxItem): Promise<boolean> {
  const n = await api.post<{ uid?: string; version?: number }>(`/api/notes`, {
    uid: it.uid,
    title: it.title,
    content: it.content,
    ...(it.metadata ? { metadata: it.metadata } : {}),
  })
  outbox.advanceBase(it.uid, n?.version ?? 1, it.content, it.title)
  // 同样按内容判定（在途期间可能又有新输入）。
  outbox.dequeueIfUnchanged(it.uid, it.content, it.title)
  return true
}

/**
 * 一次保存尝试。
 *
 * 返回 true 表示服务端已确认落库。抛 ConflictError 表示需要用户裁决。
 * 其余失败按 5.17.1 归类并返回 false（调用方置暂缓）。
 */
async function putOnce(it: outbox.OutboxItem): Promise<boolean> {
  try {
    const n = await api.put<{ version: number }>(`/api/notes/${it.uid}`, {
      title: it.title,
      content: it.content,
      version: it.baseVersion,
      // 4.4.2.5：metadata 随正文一起提交（同一把乐观锁）。缺失字段不传，
      // 后端对 null / 缺失保持原值，不会把属性清掉。
      metadata: it.metadata,
    })
    // 5.17.3 出队顺序：**仅在 200 之后**移除快照，并**随后**删草稿。
    //
    // 【第五十九轮】改用 `dequeueIfUnchanged`：请求在途期间用户可能又敲了新内容
    // 把同一个 uid 的快照覆盖掉了，此时按 uid 无条件出队删掉的是**新内容**，
    // 而服务端确认的是旧内容 —— 那段输入既没发出去、也不在草稿里了。
    outbox.advanceBase(it.uid, n.version, it.content, it.title)
    outbox.dequeueIfUnchanged(it.uid, it.content, it.title)
    return true
  } catch (e) {
    /*
     * 【第六十轮】`isNew` 的快照遇 404：**这不是"笔记被删了"，是"还没建出来"**。
     *
     * 本篇尚未在服务端存在过（离线新建 / 快速捕获离线落草稿），PUT 必然 404。
     * 若按 `isTerminalClientError` 处理，它会带着用户的第一段输入进 orphan 态
     * ——界面写「笔记已在别处删除」，而真相是它从未被创建过。正确动作是改发 POST。
     */
    if (it.isNew && e instanceof ApiRequestError && e.status === 404) {
      return createViaPost(it)
    }
    if (isTerminalClientError(e)) {
      // 笔记删了 / 在回收站里：立即抛 NoteGoneError，交给上层出队 + 上报孤儿。
      // **绝不能**让它掉到 reasonOf 被归成 offline（见 NoteGoneError 的说明）。
      // 把服务端的原话带给 UI（"笔记在回收站中，请先恢复再编辑"这类），
      // 用户据此知道下一步该做什么。
      const msg = e instanceof ApiRequestError ? e.message : ''
      throw new NoteGoneError(it.uid, it.title, msg || '笔记已不可编辑')
    }
    if (e instanceof ApiRequestError && e.code === ErrorCode.VERSION_CONFLICT) {
      const s = e.server as { version?: number; title?: string; content?: string } | undefined
      throw new ConflictError({
        uid: it.uid,
        title: it.title,
        serverVersion: s?.version ?? it.baseVersion,
        serverTitle: s?.title ?? '',
        serverContent: s?.content ?? '',
        localTitle: it.title,
        localContent: it.content,
        localMetadata: it.metadata,
      })
    }
    throw e
  }
}

/**
 * 5.17.3 歧义消解：探活成功后**先** GET 读服务端最新，再做三方比较。
 *
 * 不采用客户端幂等键（reqId）方案——那需要加列与服务端重放识别，与"不引入复杂"
 * 的原则不符；歧义失败是低频事件，一次 GET 代价可忽略。
 */
async function resolveAndPut(it: outbox.OutboxItem): Promise<boolean> {
  let sv: { version: number; title: string; content: string } | null = null
  try {
    sv = await api.get<{ version: number; title: string; content: string }>(
      `/api/notes/${it.uid}`,
      { headers: { 'Cache-Control': 'no-store' } },
    )
  } catch (e) {
    if (e instanceof ApiRequestError && e.status === 404 && it.isNew) {
      // 离线新建：GET 404 说明从未创建成功，走 POST 携带原 uid。
      return createViaPost(it)
    }
    /*
     * 【第二十三轮】其余终态 4xx 一律"这篇存不进去了"。
     *
     * 原实现只判 404，而软删除后的 GET 同样可能回 400（"笔记在回收站中"）
     * —— 那种情况会掉进下面的 `throw e`，被归成 offline 后无限重试。
     * 判据统一走 `isTerminalClientError`（见该处逐类排除的说明）。
     *
     * 【第五十九轮】**不再在这里出队 + 静默上报**：出队会把草稿一起删掉。
     * 改为抛 NoteGoneError，由统一的处置路径给快照贴 `blocked` 标签并保留内容，
     * 等用户显式选择"另存为新笔记 / 复制正文 / 下载 .md"。
     */
    if (isTerminalClientError(e)) {
      const msg = e instanceof ApiRequestError ? e.message : ''
      throw new NoteGoneError(it.uid, it.title, msg)
    }
    throw e
  }
  if (!sv) throw new Error('GET 返回空')

  const sameLocal = sv.content === it.content && sv.title === it.title
  //
  // 【M3.3 实测修正】草稿恢复来源的快照**没有 baseContent**（5.17.4 的草稿结构
  // 只持久化 baseVersion，扫描时按空填入）。沿用 content 比较有二选一的坏结果：
  //   · 拿空基准比 → 恒不成立 → 每次恢复都掉进第三行"有别的写入"→ 弹冲突 →
  //     队列不清 → 草稿留着 → 下次打开又提示恢复，**死循环**；
  //   · 拿本次 GET 的内容填基准 → 恒成立 → 直接 PUT 覆盖他设备的改动，
  //     违反 1.0 红线（3413 行明文禁止）。
  //
  // 正确判据是 **version**：乐观锁的 version 单调递增，"服务端 version == 我改动
  // 前的基准"即**证明**这段时间内没有任何写入（含我自己的重放）。这正是 5.17.4
  // 只要求草稿存 baseVersion 的原因 —— 不需要 baseContent 也能做出安全判定。
  const sameBase = it.fromDraft
    ? sv.version === it.baseVersion
    : sv.content === it.baseContent && sv.title === it.baseTitle

  if (sameLocal) {
    // 歧义成功：请求其实已落库，只是响应丢了。**不弹冲突弹窗**。
    outbox.advanceBase(it.uid, sv.version, it.content, it.title)
    outbox.dequeueIfUnchanged(it.uid, it.content, it.title)
    return true
  }
  if (sameBase) {
    // 期间无人改过：用 GET 返回的新 version 提交本地内容，安全。
    it.baseVersion = sv.version
    return putOnce(it)
  }
  // 离线期间有别的写入：**必须弹冲突弹窗**，禁止直接 PUT。
  throw new ConflictError({
    uid: it.uid,
    title: it.title,
    serverVersion: sv.version,
    serverTitle: sv.title,
    serverContent: sv.content,
    localTitle: it.title,
    localContent: it.content,
    localMetadata: it.metadata,
  })
}

/** 是否处于"需要歧义消解"的暂缓恢复（首次进入 flush 时走 GET）。 */
let resuming = false

/**
 * flush / save 的并发互斥。
 *
 * 两者都会对同一篇笔记发 PUT 且都带 baseVersion。并发时会出现「两个请求都拿
 * 同一个 version 提交」：第一个把 version 推到 N+1，第二个立刻 409 ——
 * 表现就是**单机、单标签、独自编辑却被弹「内容已在其它设备编辑」**。
 * 探活 tick 触发的 flush 与编辑器自动保存恰好会在服务刚恢复的那一刻撞上。
 */
let flushing: Promise<boolean> | null = null
/**
 * 保存串行链（B3）。
 *
 * 旧实现只靠 `savingNow` 让 flush 等待"最近一次"保存在途 Promise，但**两次连续
 * 保存之间没有互斥**：用户快速输入时 save(A) 与 save(B) 会同时带同一个
 * baseVersion 发 PUT —— 第一个把 version 推到 N+1，第二个立刻 409，界面弹出
 * 「内容已在其它设备编辑」，可用户只是一个人连续敲字。
 *
 * 现在每次 save() 都挂到同一条链上：前一发（含重试）彻底结束后才开始下一发，
 * 于是第二发读到的 outbox 快照已由 advanceBase 推进到最新 version。
 * 链本身吞掉 rejection，避免一次异常让后续保存永远不执行。
 */
let saveChain: Promise<boolean> = Promise.resolve(true)

/**
 * 每篇笔记最近一次 save() 的序号（B3）。
 *
 * 排队中的旧保存如果已被同一篇的新保存覆盖，内容已由新快照接管：
 * 旧任务直接跳过网络请求，避免把**旧正文**发给服务端、再用
 * dequeueIfUnchanged 把新草稿删掉。
 */
const saveGen = new Map<string, number>()

/**
 * flush 整个队列（5.17.3 标准动作序列第 5–6 步）。
 *
 * 冲突弹窗必须**串行弹出**（处理完一篇再弹下一篇），禁止同时堆叠多个模态框。
 */
export function flush(): Promise<boolean> {
  // 已在跑就复用同一个 Promise：并发调用者共享结果，而不是各发一轮 PUT。
  if (flushing) return flushing
  flushing = doFlush().finally(() => {
    flushing = null
  })
  return flushing
}

async function doFlush(): Promise<boolean> {
  // 等待当前链上的保存收尾；saveChain 已吞掉 rejection，这里不会因单次失败中断。
  await saveChain.catch(() => false)
  // 跳过贴了 blocked 标签的：它们发一次失败一次，重试只会刷服务端日志。
  const list = outbox.flushable()
  if (list.length === 0) {
    /*
     * 队列里只剩贴了标签的：那不是"没有待保存"，而是"有、但存不进原处"。
     * 返回 true 会让探活层宣告"已恢复，N 项改动已保存"——正是最坏的那句谎话。
     */
    if (outbox.size() > 0) {
      setState('error', 'orphan')
      return false
    }
    return true
  }
  resuming = true
  let allOk = true
  let blockedAny = false
  for (const it of list) {
    try {
      // 队列里**每一项**都可能是"歧义失败"（请求已落库、响应丢失），因此
      // 每项都要歧义消解，不能只在第一次做。若后续项改用 putOnce，它们会带
      // 旧 version 命中乐观锁 → 409 → 用户独自编辑却被弹冲突（5.17.3 要防的
      // 正是这个）。多一次 GET 的代价远小于误报冲突。
      const ok = resuming ? await resolveAndPut(it) : await putOnce(it)
      if (!ok) allOk = false
    } catch (e) {
      if (e instanceof NoteGoneError) {
        /*
         * 这篇存不进去了（已在别处删除 / 移入回收站）。
         *
         * 【第五十九轮】**贴标签、保留内容**，不再 dequeue —— 出队会连草稿一起
         * 删掉，而那份草稿是用户这段输入的唯一副本。继续处理队列里的下一篇
         * （既不 defer 启动无意义的探活重试，也不 break 卡住其它笔记）。
         */
        outbox.block(e.uid, 'note_gone')
        onOrphan?.(e.uid, e.title)
        allOk = false
        blockedAny = true
        continue
      }
      if (e instanceof ConflictError) {
        resuming = false
        setState('conflict')
        await onConflict?.(e.payload)
        allOk = false
        break // 串行：等用户裁决完再继续
      }
      const r = reasonOf(e)
      if (r === 'disk_full') {
        setState('error', 'disk_full')
        return false
      }
      defer(r)
      return false
    }
  }
  resuming = false
  // 有笔记被贴标签：状态必须是 error（可见、且会暂停自动保存），不能是 synced。
  if (blockedAny) setState('error', 'orphan')
  return allOk
}

/**
 * 冲突的两种呈现（4.4.2.1 写死，不得合并）。
 *
 * 手动保存：直接弹 3.1 的冲突弹窗 —— 用户就是为保存而点的，弹窗是他要的结果。
 * 自动保存：**只置 `conflict` 态并把载荷留在 `pending`**，由状态栏的
 * "版本冲突 · 点击解决"等用户主动点击。
 */
async function handleConflict(p: ConflictPayload, manual: boolean): Promise<void> {
  setState('conflict')
  if (manual) {
    pending = null
    await onConflict?.(p)
    return
  }
  pending = p
}

/** 保存来源。4.4.2.1：自动保存与手动保存走**不同**的冲突交互路径。 */
export interface SaveOptions {
  /** true = 用户显式触发（按钮 / Ctrl+S）；false = 1.5 s 防抖自动保存。 */
  manual?: boolean
  /**
   * true = **只入队并落草稿，不发请求**（5.17.3）。返回 true 表示"已入队"，
   * 不表示"服务端已确认"。
   *
   * 草稿恢复必须走这条路。恢复属于典型的**歧义失败**场景：页面被销毁时那次请求
   * 到底落库了没有、关闭期间有没有别的设备改过，客户端一概不知。直接拿草稿里的
   * baseVersion 发 PUT，只要期间有任何写入就是 409 → 弹窗 → 队列不清 → 草稿留着
   * → 下次打开又提示恢复，用户被钉在循环里。正确顺序是：先入队（落草稿），再由
   * `flush()` 做 GET + 三方比较，按 5.17.3 的三行表决定出队 / 提交 / 弹窗。
   */
  enqueueOnly?: boolean
}

/**
 * 普通保存入口（编辑器自动保存 / 手动保存共用）。
 *
 * 顺序写死（5.17.3）：① 落草稿 → ② 发 PUT → ③ 网络层失败重试 1 次 →
 * ④ 仍失败置 deferred 并停止定时器、启动探活。
 */
export function save(
  it: Omit<outbox.OutboxItem, 'updatedAt' | 'clientId'>,
  opts: SaveOptions = {},
): Promise<boolean> {
  // ① 先落草稿是硬约束（RPO=0）：必须在调用当下入队，不能等排到链首才写。
  const draftOk = outbox.enqueue(it)
  if (opts.enqueueOnly) {
    // 只入队 / 落草稿，不发请求；后续由 flush() 做 GET + 三方比较。
    markDirty()
    if (!draftOk) setState('error', 'quota')
    return Promise.resolve(true)
  }
  const gen = (saveGen.get(it.uid) ?? 0) + 1
  saveGen.set(it.uid, gen)
  // ② 所有网络事务串行执行（B3）。
  //
  // 链尾再兜一层 `catch(() => false)`：`save()` 的契约是 `Promise<boolean>`，
  // `saveItem` 的 catch 分支里仍可能抛出（典型是 `handleConflict` 调用 UI 回调时
  // 抛错）。若不兜住，调用方拿到的是 rejected Promise，未 await 的调用会触发
  // `unhandledrejection`，而保存失败的正确语义是"没保存成功"，不是崩溃。
  const run = saveChain
    .then(() => saveItem(it, gen, opts.manual === true, draftOk))
    .catch(() => false)
  saveChain = run
  // 最新一发收尾后清掉序号，避免 Map 无界增长。run 已保证不会 reject。
  void run.finally(() => {
    if (saveGen.get(it.uid) === gen) saveGen.delete(it.uid)
  })
  return run
}

async function saveItem(
  it: Omit<outbox.OutboxItem, 'updatedAt' | 'clientId'>,
  gen: number,
  manual: boolean,
  draftOk: boolean,
): Promise<boolean> {
  // B3：本次保存已被同一篇更新的保存取代 —— 内容已在新快照里，跳过旧正文的发送。
  if ((saveGen.get(it.uid) ?? 0) > gen) return true
  // 排队期间上一发可能已成功并通过 advanceBase 推进 version；采用最新基准。
  const prev = outbox.get(it.uid)
  if (prev && prev.baseVersion > it.baseVersion) {
    it = {
      ...it,
      baseVersion: prev.baseVersion,
      baseContent: prev.baseContent,
      baseTitle: prev.baseTitle,
      isNew: prev.isNew,
    }
  } else if (!prev) {
    const confirmedV = outbox.confirmedVersion(it.uid)
    if (confirmedV != null && confirmedV > it.baseVersion) {
      it = { ...it, baseVersion: confirmedV, isNew: false }
    }
  }
  // ② 已入队 / 草稿已落（见 save()），这里只负责发送与结果分类。
  //
  // 【第五十九轮】草稿写不进去（本地配额 / 单篇超 512 K 字符）**不再中止保存**。
  // 原实现 return false 直接放弃发请求 —— 服务端其实接受任意长度的正文，于是
  // "本地存不下"被升级成"完全不保存"，长文只剩内存一份，关页面就没。
  // 现在照常发；只有**连请求也失败**时才把配额问题升格为可见的 error（见下方
  // 各失败分支），此时内容确实只剩内存，必须让用户看见。
  setState('saving')
  // 与 flush 互斥：flush 正在跑就等它结束。若它已把本篇成功提交并出队，
  // 本次无需再发 PUT（再发会带旧 version → 409 → 假冲突弹窗）。
  if (flushing) {
    await flushing.catch(() => false)
    if (!outbox.get(it.uid)) return true
  }
  const snap = outbox.get(it.uid)!
  try {
    return await putOnce(snap)
  } catch (e) {
    if (e instanceof NoteGoneError) {
      /*
       * 【第五十九轮】笔记存不进去了（已在别处删除 / 移入回收站）。
       *
       * 原实现是 `dequeue` + `onOrphan` + `return true`，三件事都要改：
       *   · `dequeue` 会**连 localStorage 草稿一起删**，而那是用户这段输入的
       *     唯一副本 —— 注释当时写着"内容由草稿兜底"，代码却在删草稿；
       *   · `return true` 让调用方以为"处理完了"，于是 `dirty=false`、
       *     `setState('synced')`：状态栏显示"已保存"，内容却已经没了；
       *   · 编辑器随后关掉标签、让出编辑区，用户连手动复制都来不及。
       *
       * 现在：贴 `blocked` 标签（队列项与草稿都留着）、置 `error/orphan`
       * （可见，且会暂停自动保存）、返回 false（不宣告成功）。内容去向交给
       * 用户显式选择（ConnectionBar 的「另存为新笔记 / 复制正文 / 下载 .md」）。
       */
      outbox.block(e.uid, 'note_gone')
      onOrphan?.(e.uid, e.title)
      setState('error', 'orphan')
      return false
    }
    if (e instanceof ConflictError) {
      await handleConflict(e.payload, manual)
      return false
    }
    if (isNetworkFailure(e)) {
      // ③ 网络层失败：重试 1 次（同 baseVersion）。单次失败不立即判定离线
      // （可能是瞬时抖动），代价是约 1 s 延迟，换来"抖一下就弹黄条"的误报消失。
      try {
        return await putOnce(outbox.get(it.uid)!)
      } catch (e2) {
        // 重试这一发也可能撞上终态 4xx（网络恢复后服务端如实作答）。
        // 与上面同一条处置：贴标签 + 保留内容 + 不宣告成功。
        if (e2 instanceof NoteGoneError) {
          outbox.block(e2.uid, 'note_gone')
          onOrphan?.(e2.uid, e2.title)
          setState('error', 'orphan')
          return false
        }
        if (e2 instanceof ConflictError) {
          await handleConflict(e2.payload, manual)
          return false
        }
        // 用**第二次**的错误归类：两次失败原因可能不同（先超时、后 503 DB_BUSY）。
        // 沿用第一次的 e 会把 db_busy 误报成 offline，文案与退避随之错位。
        const r2 = reasonOf(e2)
        if (r2 === 'disk_full') {
          setState('error', 'disk_full')
          return false
        }
        if (!draftOk) {
          // 草稿没落盘 + 请求也没成功 ⇒ 内容只剩内存，必须让用户立刻看见。
          setState('error', 'quota')
          return false
        }
        defer(r2)
        return false
      }
    }
    const r = reasonOf(e)
    if (r === 'disk_full') {
      setState('error', 'disk_full')
      return false
    }
    if (!draftOk) {
      setState('error', 'quota')
      return false
    }
    defer(r)
    return false
  }
}

/**
 * 把被 `blocked` 标签卡住的快照**另存为一篇新笔记**（第五十九轮）。
 *
 * 这是"笔记已在别处删除/移入回收站"这条死路上的唯一安全出口：原笔记存不进去，
 * 但内容一个字节都不能丢 —— 用普通 `POST /api/notes` 建一篇新的，标题与正文
 * 原样带过去（不做任何格式化，符合 1.2「正文纯净性」）。
 *
 * 新版是**新笔记**，不继承原篇的标签/文件夹/版本历史：那些是原篇的属性，
 * 硬搬过来会产生"看起来同一篇"的错觉。宁可让用户看到两个不同的 uid。
 *
 * 成功后才 `purgeDraft`（内容已确认落到服务端新篇里），失败则保持原状、
 * 由调用方提示，内容仍在草稿里。
 */
export async function saveBlockedAsNew(uid: string): Promise<boolean> {
  const it = outbox.get(uid)
  if (!it) return false
  await api.post('/api/notes', { title: it.title || '未命名笔记', content: it.content })
  outbox.purgeDraft(uid)
  // 还有别的卡住的就维持 error（不能让状态条提前变绿）。
  if (outbox.size() === 0) setState('synced')
  return true
}

/**
 * 5.17.5：页面隐藏时的最后一次 flush。
 *
 * 载荷 > 60 KiB 时**只落草稿、不发请求**——keepalive / sendBeacon 的 64 KiB 上限
 * 会让超限请求被静默丢弃，那比不发更糟（用户以为发出去了）。
 */
export function flushOnHide(): void {
  const list = outbox.items()
  // 5.17.5：暂缓态下**只落草稿，不发请求** —— 请求注定失败，而 keepalive
  // 配额（64 KiB）有限，浪费它会挤掉真正能成功的那一次。
  const deferred = status().state === 'deferred'
  for (const it of list) {
    outbox.writeDraft(it)
    // 贴了 blocked 标签的不发：它注定 400/404，而 keepalive 配额（64 KiB）有限，
    // 浪费它会挤掉真正能成功的那一次。
    if (it.blocked) continue
    if (deferred) continue
    if (outbox.exceedsKeepalive(JSON.stringify({ title: it.title, content: it.content }))) continue
    const keepaliveBody = it.isNew
      ? JSON.stringify({ uid: it.uid, title: it.title, content: it.content })
      : JSON.stringify({
          title: it.title,
          content: it.content,
          version: it.baseVersion,
          metadata: it.metadata,
        })
    // keepalive 让浏览器在页面终止后代为把请求发完。不能用 sendBeacon：
    // 它无法携带自定义头（5.1 要求 X-Notes-Client），也无法读取响应判定成败。
    //
    // 【第六十轮】离线新建（isNew）这一发必须走 POST：PUT 一个尚不存在的 uid
    // 恒回 404，等于白占一份 64 KiB 的 keepalive 配额去换一个必然的失败。
    void fetch(it.isNew ? '/api/notes' : `/api/notes/${it.uid}`, {
      method: it.isNew ? 'POST' : 'PUT',
      headers: { 'Content-Type': 'application/json', 'X-Notes-Client': '1' },
      credentials: 'same-origin',
      keepalive: true,
      body: keepaliveBody,
    })
      .then(async (resp) => {
        if (!resp.ok) return // 失败：草稿原样保留，下次打开提示恢复（正确路径）
        /*
         * 【第十七轮】成功路径必须清草稿。
         *
         * 旧实现 `void fetch(...).catch(() => {})` 完全不看成败：请求其实已经
         * 落库，草稿却还在 ⇒ 下次打开必弹"检测到未保存的草稿"，用户以为上次
         * 没保存（虚报）；真失败时又没有任何即时反馈。现在只在 2xx 之后推进
         * 基准并按内容判定出队（`dequeueIfUnchanged` 会保住在途期间的新输入），
         * 既消除误报，也不会误删更新过的内容。
         */
        let version = it.baseVersion
        try {
          const raw = (await resp.json()) as { data?: { version?: number }; version?: number }
          version = raw?.data?.version ?? raw?.version ?? version
        } catch {
          // 页面已销毁、响应体读不到：仍按内容判定清理，version 由下次加载重取。
        }
        outbox.advanceBase(it.uid, version, it.content, it.title)
        outbox.dequeueIfUnchanged(it.uid, it.content, it.title)
      })
      .catch(() => {
        /* 页面正在销毁，失败由下次打开时的草稿恢复兜底 */
      })
  }
}
