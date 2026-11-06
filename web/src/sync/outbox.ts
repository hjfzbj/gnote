// 5.17.3 待落库队列（outbox）与 5.17.4 草稿（localStorage）。
//
// **本文件最关键的一行是写入顺序**：先落草稿，再发请求。两行顺序颠倒，等于
// 在请求在途的那段时间里没有任何兜底（5.17.4 原文）。
//
// 为什么用 localStorage 而不是 IndexedDB：localStorage 是**同步** API，
// setItem() 返回时数据已落盘；IndexedDB 是异步事务，页面被销毁时事务可能尚未
// 提交——恰恰在最需要兜底的那一刻不可靠。这是硬技术依据，不得因为"IndexedDB
// 容量大"而改用。
//
// 队列不是操作日志，而是"每篇笔记一个待落库快照"。保存动作是整篇 PUT，因此
// 同一篇笔记的多次改动只保留最后一次（中间态合并、最后一次胜出）。

import { generateUuidV4 } from '../state/uid'

const DRAFT_PREFIX = 'draft:'
/** 篇数上限（5.17.4）。主约束是字节预算，篇数是副约束。 */
const MAX_ITEMS = 30
/**
 * 全局字节预算（按字符数计，5.17.4）。**只约束内存队列，不约束草稿落盘。**
 *
 * 【第五十九轮】从 2 MB 提到 4 MB：`localStorage` 的常见配额是 5 MB/来源，
 * 原预算只用了一半，多留 2 MB 能显著降低"多篇长文同时离线"时互相淘汰的概率；
 * 剩下的那点余量留给 preferences / 主题等其它键。
 *
 * 【第十七轮 · 数据安全】原先超预算的 LRU 淘汰会连 `localStorage` 草稿键一起
 * 删掉 —— 草稿是未落库内容的**唯一副本**，删它等于静默丢掉另一篇的全部离线
 * 改动（用户报的"网络不稳导致笔记丢大片内容"正是这条路径）。现在淘汰只移出
 * 内存队列，草稿一律保留：下次打开 `scanDrafts()` 仍会读到并提示恢复，一个字
 * 都不丢。真要清草稿只有两个出口：`dequeue`（服务端已确认落库）与
 * `purgeDraft`（用户显式丢弃）。
 */
const MAX_BYTES = 4 * 1024 * 1024

/** outbox 快照。baseContent/baseTitle 是三方比较的基准（5.17.3）。 */
export interface OutboxItem {
  uid: string
  title: string
  content: string
  /** 我这次改动所基于的服务端版本号。缺了它下一次保存必然 409。 */
  baseVersion: number
  /** 我这次改动所基于的服务端正文。三方比较的基准。 */
  baseContent: string
  /** 我这次改动所基于的服务端标题。 */
  baseTitle: string
  /** 是否为离线新建（尚未成功创建）。 */
  isNew: boolean
  updatedAt: number
  clientId: string
  /**
   * 【第 4 批】4.4.2.5：图标 / 封面 / 别名 / 自定义属性都在 `metadata` 里，
   * 走 `PUT /api/notes/:uid` 的**同一把乐观锁**。
   *
   * 它是快照的一部分，而不是"保存时另发一个请求"：另发请求会与本篇的正文保存
   * 争用同一个 version（两个请求都拿同一个 version 提交 → 后者必然 409），
   * 用户会看到"我一个人编辑却报冲突"。随快照一起走，则一次 PUT 同时提交正文与
   * metadata，version 只推进一次。
   *
   * 可选：绝大多数保存不带它（后端对缺失的 metadata 保持原值）。
   */
  metadata?: Record<string, unknown>
  /**
   * 快照来自**草稿恢复**（5.17.4）——即 baseContent / baseTitle 不可用。
   *
   * 5.17.4 的草稿结构只持久化 `baseVersion`，不存 baseContent（重开页面时会由
   * GET 重新取得）。因此这类快照的三方比较**不能**用 `serverContent === baseContent`
   * 判定：空基准会让该条件恒不成立，于是每次恢复都掉进"离线期间有别的写入"分支
   * → 弹冲突 → 队列不清 → 草稿留着 → 下次打开又提示恢复，死循环。
   * see save.ts 的 resolveAndPut：本标记为 true 时改用 **version** 判定。
   */
  fromDraft?: boolean
  /**
   * 【第五十九轮】**贴了"存不进去"的标签**（目前只有 `note_gone`：笔记已在别处
   * 删除 / 移入回收站，PUT 恒回 400/404）。
   *
   * 为什么要单独一个字段而不是直接出队：出队会连 localStorage 草稿一起删掉，
   * 也就是**把用户刚敲的内容连同唯一副本一起扔掉**。原实现正是这么做的 ——
   * 状态栏还显示"已保存"。贴标签则相反：内容留在队列与草稿里，`flush` 跳过它，
   * 由 UI 提供"另存为新笔记 / 复制正文 / 下载 .md"三条出口，用户显式处置后才清。
   */
  blocked?: 'note_gone'
}

/** 草稿的持久化形态（5.17.4）。必须含 baseVersion。 */
interface DraftRecord {
  uid: string
  title: string
  content: string
  baseVersion: number
  updatedAt: number
  clientId: string
  /**
   * 是否为离线新建（尚未成功创建）。
   *
   * 漏掉这个字段，草稿恢复后会一律变成 isNew=false，flush 时 GET 404 便走
   * "笔记已被删除"分支 → 丢弃快照。**离线新建的内容就这样被静默丢弃**
   * （5.17.0 原则 3：绝不静默丢弃）。旧草稿不存在该字段，按 false 兜底。
   */
  isNew?: boolean
  /** 与 OutboxItem.metadata 同源：离线期间改的属性也要能恢复（5.17.0 原则 3）。 */
  metadata?: Record<string, unknown>
  /** 与 OutboxItem.blocked 同源：刷新后不必再朝一个已删除的 uid 发一次注定失败的 PUT。 */
  blocked?: 'note_gone'
}

/**
 * 每标签页一个 clientId（5.17.6）：存 sessionStorage —— 刷新保持、新标签不同。
 *
 * 若草稿 key 只含 uid，两个标签会互相覆盖草稿，在离线场景下这就是丢内容。
 *
 * 【第五十轮 · 真机白屏的真因】这里原先直接调 `crypto.randomUUID()`，而本函数
 * 是在**模块顶层**求值的（`export const CLIENT_ID = clientIdOf()`）。`randomUUID`
 * 只存在于**安全上下文**（HTTPS / localhost），局域网明文地址 `http://192.168.x.x`
 * 下它是 `undefined` ⇒ TypeError ⇒ 整个入口模块图求值失败 ⇒ 一片空白，且服务端
 * 日志里连一条 `/assets/*.js` 之外的线索都没有（请求全 200，因为是**执行期**崩的）。
 * 改用 `generateUuidV4()`（内部按 randomUUID → getRandomValues → Math.random 降级）。
 *
 * `sessionStorage` 也包了 try：隐私模式 / 站点数据被禁时它是**抛错**而不是返回
 * null。同样因为这里是顶层执行，"抛一次就白屏"的代价远大于"退化成内存内唯一"。
 */
function clientIdOf(): string {
  const KEY = 'gnote:clientId'
  try {
    const v = sessionStorage.getItem(KEY)
    if (v) return v
    const created = generateUuidV4()
    sessionStorage.setItem(KEY, created)
    return created
  } catch {
    // sessionStorage 不可用：本次页面内保持唯一即可（刷新后会是新 id，
    // 代价只是旧草稿在本标签页内不再被复用 —— 不丢内容，只是少一次命中）。
    return generateUuidV4()
  }
}

export const CLIENT_ID = clientIdOf()

function draftKey(uid: string): string {
  return `${DRAFT_PREFIX}${CLIENT_ID}:${uid}`
}

function byteLen(s: string): number {
  // 5.17.4 明确"按字符数计"预算。用 UTF-16 code unit 近似，与 localStorage
  // 的实际占用同量级。
  return s.length
}

/** 内存中的待落库队列。key = uid。 */
const outbox = new Map<string, OutboxItem>()

type QuotaListener = (title: string) => void
type QuotaFatalListener = () => void

let onEvicted: QuotaListener | null = null
let onQuotaFatal: QuotaFatalListener | null = null

export function setDraftListeners(evicted: QuotaListener, fatal: QuotaFatalListener): void {
  onEvicted = evicted
  onQuotaFatal = fatal
}

/**
 * 扫描全部草稿键（5.17.6：按前缀扫描，键数上限 = 20 × 标签数）。
 * 同一 uid 取 updatedAt 最新的一份。
 */
export function scanDrafts(): OutboxItem[] {
  const byUid = new Map<string, OutboxItem>()
  for (let i = 0; i < localStorage.length; i++) {
    const k = localStorage.key(i)
    if (!k || !k.startsWith(DRAFT_PREFIX)) continue
    let rec: DraftRecord
    try {
      rec = JSON.parse(localStorage.getItem(k) ?? '') as DraftRecord
    } catch {
      continue
    }
    if (!rec || typeof rec.uid !== 'string') continue
    const prev = byUid.get(rec.uid)
    if (prev && prev.updatedAt >= rec.updatedAt) continue
    byUid.set(rec.uid, {
      uid: rec.uid,
      title: rec.title,
      content: rec.content,
      baseVersion: rec.baseVersion,
      // 草稿不持久化 baseContent（它是"我改动前"的服务端内容，重开页面时会
      // 由 GET 重新取得），此处置空，由 flush 前的 GET 填补。
      baseContent: '',
      baseTitle: '',
      isNew: rec.isNew === true,
      updatedAt: rec.updatedAt,
      clientId: rec.clientId,
      fromDraft: true,
      metadata: rec.metadata,
      blocked: rec.blocked === 'note_gone' ? 'note_gone' : undefined,
    })
  }
  return [...byUid.values()]
}

/** 当前全部快照，按 updatedAt 升序（5.17.3：flush 顺序）。 */
export function items(): OutboxItem[] {
  return [...outbox.values()].sort((a, b) => a.updatedAt - b.updatedAt)
}

/**
 * 可以真正发请求的快照：排除被贴了 `blocked` 标签的（它们发一次失败一次）。
 *
 * flush 只遍历这个；UI 展示待保存列表仍用 `items()`（用户需要看到"这篇卡住了"）。
 */
export function flushable(): OutboxItem[] {
  return items().filter((it) => !it.blocked)
}

export function size(): number {
  return outbox.size
}

export function get(uid: string): OutboxItem | undefined {
  return outbox.get(uid)
}

/** 全局字节占用。 */
function totalBytes(): number {
  let n = 0
  for (const it of outbox.values()) n += byteLen(it.content) + byteLen(it.title)
  return n
}

/**
 * 按 LRU（updatedAt 最旧）从**内存队列**淘汰一篇。返回被淘汰项。
 *
 * 【第十七轮】**绝不删除 localStorage 草稿键**。淘汰只意味着"本会话不再自动
 * 补传这一篇"，内容仍完整躺在草稿里，下次打开由 `scanDrafts()` 恢复。
 * `exceptUid` 排除当前正在写入的那一篇（`updateContent` 时它已在队列中，
 * 不能被自己淘汰掉）。
 */
function evictOldest(exceptUid?: string): OutboxItem | null {
  let oldest: OutboxItem | null = null
  for (const it of outbox.values()) {
    if (it.uid === exceptUid) continue
    if (!oldest || it.updatedAt < oldest.updatedAt) oldest = it
  }
  if (!oldest) return null
  outbox.delete(oldest.uid)
  return oldest
}

/**
 * 清掉**同一 uid 下其它标签页留下的旧草稿键**，为当前写入腾出真实配额。
 *
 * `scanDrafts()` 按 uid 取 `updatedAt` 最新的一份，所以比当前这份更旧的键是纯
 * 冗余：删它们既释放空间，又不丢任何未落库内容。键形如
 * `draft:<clientId>:<uid>`，按结构精确切分（不用 `endsWith`，uid 可互为后缀）。
 * 解析不了的旧键一律保留 —— 无法证明它冗余时，宁可占空间也不冒丢内容的风险。
 */
function pruneStaleDraftsFor(uid: string, keepKey: string, updatedAt: number): void {
  const dead: string[] = []
  for (let i = 0; i < localStorage.length; i++) {
    const k = localStorage.key(i)
    if (!k || k === keepKey || !k.startsWith(DRAFT_PREFIX)) continue
    const rest = k.slice(DRAFT_PREFIX.length)
    const sep = rest.indexOf(':')
    if (sep < 0 || rest.slice(sep + 1) !== uid) continue
    try {
      const old = JSON.parse(localStorage.getItem(k) ?? '') as DraftRecord
      if (!old || typeof old.updatedAt !== 'number' || old.updatedAt <= updatedAt) dead.push(k)
    } catch {
      /* 保留：无法证明冗余 */
    }
  }
  for (const k of dead) {
    try {
      localStorage.removeItem(k)
    } catch {
      /* ignore */
    }
  }
}

/**
 * 写 localStorage 草稿。
 *
 * **必须在 fetch 之前调用**（5.17.4）。失败时按 LRU 淘汰后重试一次，仍失败才
 * 升级为 quota 告警——不得省略"先淘汰再重试"直接告警。
 *
 * @returns false 表示草稿未落盘（配额确实写不进），调用方必须升级告警。
 */
export function writeDraft(it: OutboxItem): boolean {
  // 【第十七轮】删掉 512 KiB 的"预估超限就不写"硬拒绝。服务端接受任意长度正文，
  // 本地配额才是真瓶颈且每个来源不同；因为一个拍脑袋的常量让 600 KB 的长文
  // 草稿根本不落盘、内容只剩内存一份，关标签页即丢。正解是让 setItem 自己
  // 决定，写不进才升级为**可见**告警，绝不假定"大 = 存不下"。
  const rec: DraftRecord = {
    uid: it.uid,
    title: it.title,
    content: it.content,
    baseVersion: it.baseVersion,
    updatedAt: it.updatedAt,
    clientId: it.clientId,
    isNew: it.isNew,
    metadata: it.metadata,
    blocked: it.blocked,
  }
  const raw = JSON.stringify(rec)
  const key = draftKey(it.uid)

  for (let attempt = 0; attempt < 2; attempt++) {
    try {
      localStorage.setItem(key, raw)
      return true
    } catch {
      // QuotaExceededError：第一次先清同 uid 的旧标签页冗余草稿（真释放空间、
      // 不丢内容），再按 LRU 移出内存队列项（**不删草稿**），然后重试一次。
      if (attempt === 0) pruneStaleDraftsFor(it.uid, key, it.updatedAt)
      const ev = evictOldest(it.uid)
      if (ev) onEvicted?.(ev.title || ev.uid)
    }
  }
  onQuotaFatal?.()
  return false
}

/**
 * 入队（并同步落草稿）。
 *
 * 顺序：**先写草稿，再更新内存队列**。草稿写不进去时仍然入队（内存里保住内容），
 * 但返回 false 让调用方升级为可见告警（5.17.0 原则 3：绝不静默丢弃）。
 */
export function enqueue(it: Omit<OutboxItem, 'updatedAt' | 'clientId'>): boolean {
  const full: OutboxItem = { ...it, updatedAt: Date.now(), clientId: CLIENT_ID }
  /*
   * 新一次入队**清掉 blocked 标签**：用户可能刚把笔记从回收站恢复出来又改了字，
   * 那一发应当真的发出去（成功就自然解除；仍失败会再贴一次，代价只有一条请求）。
   * 反之若把标签粘死，恢复后永远存不进去，比误发一次糟得多。
   */
  delete full.blocked
  const ok = writeDraft(full)
  outbox.set(full.uid, full)

  // 超预算：只从内存队列 LRU 移出最旧的（**草稿保留**，见 evictOldest 说明）。
  while (outbox.size > MAX_ITEMS || totalBytes() > MAX_BYTES) {
    const ev = evictOldest(full.uid)
    if (!ev) break
    onEvicted?.(ev.title || ev.uid)
  }
  return ok
}

/**
 * 推进**已有**快照的内容并同步落草稿（5.17.4 的写入时机：与 1.5 s 防抖同一拍）。
 *
 * 5.17.2 规定"进入暂缓态**停止自动保存定时器**"，停的是**发请求**——不是停止
 * 落盘。若在暂停期间只把内容留在内存镜像里，5.17.0 承诺的"服务不可用期间继续
 * 编辑 RPO = 0（关闭页面也不丢）"会退化成"关页面丢失自进入暂态以来的全部输入"：
 * 草稿里躺着的是**进入暂缓那一刻**的内容，用户恢复出来一看，正是上次保存过的
 * 东西，于是认为恢复功能坏了。
 *
 * 只更新**已有**快照（返回 false 而不凭空入队）：凭空入队会让一篇从未失败过的
 * 笔记也冒出待落库项，进而点亮黄条并注册 beforeunload —— 那是误报。
 */
export function updateContent(uid: string, title: string, content: string): boolean {
  const it = outbox.get(uid)
  if (!it) return false
  it.title = title
  it.content = content
  it.updatedAt = Date.now()
  return writeDraft(it)
}

/** 出队。仅在服务端返回 200 **之后**调用，随后删草稿（顺序不可颠倒）。 */
export function dequeue(uid: string): void {
  outbox.delete(uid)
  try {
    localStorage.removeItem(draftKey(uid))
  } catch {
    /* ignore */
  }
}

/**
 * **仅当队列里那份快照仍是刚提交成功的内容时**才出队（第五十九轮）。
 *
 * 修的是一个只在"联网恢复"那一刹那出现、却会静默吃掉一次输入的竞态：
 * 探活 flush 正在处理旧快照 A，编辑器把新内容 B 入队覆盖了 Map 里的同一 uid；
 * flush 拿到 200 后按 uid 出队——**删掉的是 B**，A 已落库，B 从未发出去。
 * 用户看到的是一条"已恢复，N 项改动已保存"，而最后那段输入已经没了。
 *
 * 按内容比较而不是按时间戳：同一毫秒内的两次入队时间戳可能相同。
 * 判定为"有新内容"时保留快照并重写草稿（基准已由 `advanceBase` 推进）。
 *
 * @returns true = 已出队（服务端内容与队列一致）；false = 队列里还有更新的内容
 */
export function dequeueIfUnchanged(uid: string, content: string, title: string): boolean {
  const it = outbox.get(uid)
  if (it && (it.content !== content || it.title !== title)) {
    // 保留：它代表用户在此之后的新输入，草稿也要同步刷新（原文已被 dequeue 前的
    // 目标内容覆盖过，必须写回最新值，否则关页面恢复出来的是旧内容）。
    writeDraft(it)
    return false
  }
  dequeue(uid)
  return true
}

/**
 * 给快照贴"存不进去"的标签（第五十九轮）：**保留内容与草稿**，只让 flush 跳过它。
 *
 * 用于笔记已被删除 / 在回收站中的终态 4xx。真正的内容清理由用户显式动作触发
 * （另存为新笔记 → `purgeDraft`），不再由保存链路替用户决定丢弃。
 */
export function block(uid: string, reason: 'note_gone'): void {
  const it = outbox.get(uid)
  if (!it) return
  it.blocked = reason
  writeDraft(it)
}

/** 取消标签（用户把笔记从回收站恢复后，重新入队即可再试）。 */
export function unblock(uid: string): void {
  const it = outbox.get(uid)
  if (!it) return
  delete it.blocked
  writeDraft(it)
}

/**
 * 5.17.3 基准推进：保存成功后必须用响应的 version 更新 baseVersion，
 * **同时**把本次提交的 content/title 写入 baseContent/baseTitle（并清 isNew）。
 *
 * 漏掉 version 那一步，下一次保存必然 409（用户会看到"我一个人编辑却一直报冲突"）；
 * 漏掉 baseContent 那一步，三方比较失去基准。
 */
/** 服务端确认过的最新 version（保存成功后读回，用于推进下一次提交基准）。 */
const confirmed = new Map<string, number>()

export function confirmedVersion(uid: string): number | null {
  return confirmed.has(uid) ? confirmed.get(uid)! : null
}

export function advanceBase(uid: string, version: number, content: string, title: string): void {
  const it = outbox.get(uid)
  if (!it) return
  it.baseVersion = version
  it.baseContent = content
  it.baseTitle = title
  it.isNew = false
  // 记录服务端确认过的 version，供调用方在出队后读回。
  //
  // 出队后 item 已不存在，调用方无从取回新 version。此前编辑器只能靠
  // 「note.version + 1」猜测，而 note.version 是加载时的快照、从未被服务端
  // 响应更新过 —— 于是第二次保存必然拿旧 version 提交 → 409 →
  // 用户一个人编辑却反复看到冲突弹窗。
  confirmed.set(uid, version)
}

/**
 * 丢弃某一篇的草稿（冲突裁决 / 用户点"丢弃草稿" / 笔记被删除）。
 *
 * **必须删掉所有标签页写的键，不能只删当前 clientId 的那一个**。
 *
 * `scanDrafts()` 按 `draft:` 前缀扫**全部**键、同一 uid 取 updatedAt 最新的一份，
 * 也就是说草稿提示的判定看到的是所有标签页（含早前会话）的**并集**。若只删自己
 * 这一份，另一标签页留下的旧草稿会在下一次进入笔记时浮出来 —— 表现为"点了丢弃
 * 草稿，返回再进还问一遍"，用户实测的死循环。
 *
 * 键形如 `draft:<clientId>:<uid>`，按结构精确切分：不用 `endsWith(':'+uid)`，
 * 因为 uid 之间可能互为后缀（如 `abc` 与 `xabc`）。
 */
export function purgeDraft(uid: string): void {
  outbox.delete(uid)
  const dead: string[] = []
  for (let i = 0; i < localStorage.length; i++) {
    const k = localStorage.key(i)
    if (!k || !k.startsWith(DRAFT_PREFIX)) continue
    const rest = k.slice(DRAFT_PREFIX.length)
    const sep = rest.indexOf(':')
    if (sep < 0) continue
    if (rest.slice(sep + 1) === uid) dead.push(k)
  }
  for (const k of dead) {
    try {
      localStorage.removeItem(k)
    } catch {
      /* ignore */
    }
  }
}

/**
 * 5.17.5：序列化后请求体 > 60 KiB 时不做网络 flush。
 *
 * fetch(keepalive) 与 sendBeacon 的载荷上限都是 64 KiB（65,536 字节）。5 KB 的
 * 平均正文安全，但长文会超限并被**静默丢弃**——漏掉这条，"最后一道拦截"会在
 * 最需要它的长文场景下失效。
 */
export const KEEPALIVE_LIMIT_BYTES = 60 * 1024

export function exceedsKeepalive(body: string): boolean {
  return byteLen(body) > KEEPALIVE_LIMIT_BYTES
}

/** 清空（仅供测试与登出）。 */
export function clearAll(): void {
  for (const uid of [...outbox.keys()]) dequeue(uid)
}
