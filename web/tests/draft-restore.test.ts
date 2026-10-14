// 5.17.3 / 5.17.4 草稿恢复的回归测试。
//
// 为什么要写这一组：手动 5 暴露的三个现象——「点了恢复，正文还是上次保存的」
// 「一恢复就弹冲突」「之后每次打开都提示恢复」——用人工点浏览器**无法稳定重放**
// （要停服务、关标签、重启、再进页面），而它们的根因全在 outbox + save 这条
// 模块链路上。这里用假服务端（内存表 + 乐观锁）把它变成可重复运行的断言。
//
// 测试对象是**模块链路**而非 Vue 组件：组件层那一条（草稿内容必须写进预览镜像）
// 由 scripts/verify/m33 的静态断言覆盖，因为它依赖 CodeMirror 是否挂载。

import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import type { OutboxItem } from '../src/sync/outbox'
import type { ConflictPayload } from '../src/sync/save'

/** localStorage / sessionStorage 的内存实现（5.17.4 要求是**同步** API）。 */
class MemStorage {
  private m = new Map<string, string>()
  get length(): number {
    return this.m.size
  }
  key(i: number): string | null {
    return [...this.m.keys()][i] ?? null
  }
  getItem(k: string): string | null {
    return this.m.has(k) ? this.m.get(k)! : null
  }
  setItem(k: string, v: string): void {
    this.m.set(k, v)
  }
  removeItem(k: string): void {
    this.m.delete(k)
  }
  clear(): void {
    this.m.clear()
  }
}

interface ServerNote {
  uid: string
  title: string
  content: string
  version: number
}

type OutboxMod = typeof import('../src/sync/outbox')
type SaveMod = typeof import('../src/sync/save')
type ConnMod = typeof import('../src/sync/connection')

let outbox: OutboxMod
let save: SaveMod
let connection: ConnMod
let VERSION_CONFLICT: string

/** 假服务端：内存表 + 乐观锁。 */
let server: Map<string, ServerNote>
/** true = 模拟服务进程停了：fetch 抛 TypeError（5.17.1 的网络层失败）。 */
let offline = false
/** 请求序列，用于断言"恢复有没有先 GET"。 */
let calls: string[]

function json(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  })
}

beforeAll(async () => {
  vi.stubGlobal('localStorage', new MemStorage())
  vi.stubGlobal('sessionStorage', new MemStorage())
  //
  // vitest 默认 environment 是 node，而 connection.ts 的探活退避用
  // window.setTimeout 调度。这里给一个最小 window，而不是为这组测试引入
  // jsdom —— 被测的是模块链路，不是 DOM。
  //
  // addEventListener 做成空实现：连接层的 online/offline 加速信号（5.17.1）在
  // 这组用例里不需要，留空即可保证 startNetworkSignals 不会被间接触发。
  vi.stubGlobal('window', {
    setTimeout: (fn: () => void, ms?: number) => setTimeout(fn, ms) as unknown as number,
    clearTimeout: (id: number) => clearTimeout(id as unknown as NodeJS.Timeout),
    addEventListener: () => {},
    removeEventListener: () => {},
  })
  outbox = await import('../src/sync/outbox')
  save = await import('../src/sync/save')
  connection = await import('../src/sync/connection')
  const t = await import('@shared/types')
  VERSION_CONFLICT = t.ErrorCode.VERSION_CONFLICT
})

beforeEach(() => {
  outbox.clearAll()
  server = new Map()
  calls = []
  offline = false
  connection.stopProbing()
  connection.setState('synced')
  // 处理器是模块级状态：不重置的话，上一个用例注册的闭包会在这里被触发。
  save.setSaveHandlers({ conflict: async () => {}, orphan: () => {} })
  vi.stubGlobal(
    'fetch',
    async (url: string, init?: RequestInit): Promise<Response> => {
      const method = (init?.method ?? 'GET').toUpperCase()
      const u = String(url)
      //
      // 探活（5.17.2）不计入 calls，且恒定返回 503：它由退避计时器驱动，与本组
      // 断言无关；计进去会污染"恢复必须先 GET"的顺序断言，返回 200 则会让 tick
      // 抢先 flush 一次，把用例自己排的队列消费掉。
      if (u.includes('/api/ping')) return new Response(null, { status: 503 })
      calls.push(`${method} ${u}`)
      if (offline) throw new TypeError('Failed to fetch')
      const uid = /\/api\/notes\/([^/?]+)/.exec(u)?.[1] ?? ''
      const n = server.get(uid)
      if (method === 'GET') {
        if (!n) return json({ error: { code: 'NOT_FOUND', message: 'not found' } }, 404)
        return json({
          data: { uid: n.uid, title: n.title, content: n.content, version: n.version },
        })
      }
      if (method === 'PUT') {
        const body = JSON.parse(String(init?.body ?? '{}')) as {
          title: string
          content: string
          version: number
        }
        if (!n) return json({ error: { code: 'NOT_FOUND', message: 'not found' } }, 404)
        if (body.version !== n.version) {
          return json(
            {
              error: { code: VERSION_CONFLICT, message: '版本冲突' },
              server: { version: n.version, title: n.title, content: n.content },
            },
            409,
          )
        }
        const next = { ...n, title: body.title, content: body.content, version: n.version + 1 }
        server.set(uid, next)
        return json({ data: { version: next.version } })
      }
      return json({ error: { code: 'INTERNAL', message: 'unsupported' } }, 500)
    },
  )
})

afterEach(() => {
  connection.stopProbing()
})

/** 走一遍"在线保存成功"。返回服务端最新 version。 */
async function saveOk(
  uid: string,
  content: string,
  version: number,
  baseContent: string,
): Promise<number> {
  await save.save({
    uid,
    title: 'T',
    content,
    baseVersion: version,
    baseContent,
    baseTitle: 'T',
    isNew: false,
  })
  return server.get(uid)!.version
}

describe('5.17.4 草稿内容必须跟得住输入', () => {
  it('暂缓态下继续输入，草稿必须同步推进（5.17.0 的 RPO = 0）', async () => {
    const uid = 'note-draft-live'
    server.set(uid, { uid, title: 'T', content: 'v1', version: 3 })

    const v = await saveOk(uid, 'v2', 3, 'v1')
    expect(v).toBe(4)
    expect(outbox.scanDrafts().find((x) => x.uid === uid)).toBeUndefined()

    // 停服：这一次入队并落草稿，随后失败转入暂缓。
    offline = true
    await save.save({
      uid,
      title: 'T',
      content: 'v3',
      baseVersion: 4,
      baseContent: 'v2',
      baseTitle: 'T',
      isNew: false,
    })
    expect(outbox.get(uid)).toBeTruthy()
    expect(outbox.scanDrafts().find((x) => x.uid === uid)?.content).toBe('v3')

    //
    // 用户在暂缓态下**继续打字**（防抖不再发请求，但内容不能停在 v3）。
    // 修复前这里什么都不做，草稿冻结在"进入暂缓那一刻" —— 用户关页面后恢复出来
    // 的正是已经保存过的 v2/v3，于是认定"恢复功能没生效"。
    const updated = outbox.updateContent(uid, 'T', 'v4-关页面前的最后一句话')
    expect(updated).toBe(true)
    expect(outbox.scanDrafts().find((x) => x.uid === uid)?.content).toBe(
      'v4-关页面前的最后一句话',
    )
  })

  it('updateContent 不得凭空入队（否则黄条与 beforeunload 会误报）', () => {
    const uid = 'note-no-snapshot'
    // 该笔记从未失败过，队列里没有它。
    expect(outbox.updateContent(uid, 'T', 'anything')).toBe(false)
    expect(outbox.size()).toBe(0)
    expect(outbox.scanDrafts().find((x) => x.uid === uid)).toBeUndefined()
  })
})

describe('5.17.3 草稿恢复必须走三方比较', () => {
  /** 造出"停服 → 输入 → 关页面"的现场，返回恢复所需的草稿快照。 */
  async function makeDanglingDraft(uid: string, finalContent: string): Promise<OutboxItem> {
    server.set(uid, { uid, title: 'T', content: '服务端旧内容', version: 5 })
    const v = await saveOk(uid, '已保存内容', 5, '服务端旧内容')
    offline = true
    await save.save({
      uid,
      title: 'T',
      content: '第一次失败的内容',
      baseVersion: v,
      baseContent: '已保存内容',
      baseTitle: 'T',
      isNew: false,
    })
    outbox.updateContent(uid, 'T', finalContent)
    return outbox.scanDrafts().find((x) => x.uid === uid)!
  }

  it('恢复不得直接 PUT：必须先 GET（5.17.3 消解规则第 1 步）', async () => {
    const uid = 'note-restore-get'
    const d = await makeDanglingDraft(uid, '关页面前的最后一句话')
    expect(d.fromDraft).toBe(true)

    offline = false
    calls = []
    await save.save({ ...d }, { enqueueOnly: true })
    expect(calls).toEqual([]) // enqueueOnly 不发任何请求

    const ok = await save.flush()
    expect(ok).toBe(true)
    // GET 在前，PUT 在后 —— 顺序颠倒就无法判定"期间有没有别的写入"。
    expect(calls[0]).toContain('GET')
    expect(calls.some((c) => c.startsWith('PUT'))).toBe(true)
  })

  it('期间无人改过：恢复成功、内容落库、草稿清除（不再循环提示）', async () => {
    const uid = 'note-restore-clean'
    const d = await makeDanglingDraft(uid, '关页面前的最后一句话')
    offline = false

    await save.save({ ...d }, { enqueueOnly: true })
    const ok = await save.flush()

    expect(ok).toBe(true)
    expect(server.get(uid)!.content).toBe('关页面前的最后一句话')
    // 草稿清掉是"不再循环提示恢复"的唯一保证：留着就会每次打开都问一遍。
    expect(outbox.scanDrafts().find((x) => x.uid === uid)).toBeUndefined()
    expect(outbox.size()).toBe(0)
  })

  it('恢复成功后基准必须跟进服务端 version（否则下一次保存假 409）', async () => {
    const uid = 'note-restore-baseline'
    const d = await makeDanglingDraft(uid, '关页面前的最后一句话')
    offline = false

    //
    // 先记下恢复**之前**的基准。少了这一步，这条用例会虚假通过：makeDanglingDraft
    // 里那次成功保存已经把 confirmed 写成 6，而"恢复失败"时它仍然是 6，
    // `toBe(server.version)` 照样成立 —— 等于没测。
    const before = outbox.confirmedVersion(uid)

    await save.save({ ...d }, { enqueueOnly: true })
    await save.flush()

    // 恢复本身必须再推进一次基准：停在旧值上，下一次自动保存必然 409。
    expect(outbox.confirmedVersion(uid)).not.toBe(before)
    expect(outbox.confirmedVersion(uid)).toBe(server.get(uid)!.version)
  })

  it('关闭期间有别的设备改过 → 弹冲突，且**绝不**静默覆盖（1.0 红线）', async () => {
    const uid = 'note-restore-conflict'
    const d = await makeDanglingDraft(uid, '我在这台设备写的内容')
    // 别的设备在页面关闭期间保存过：version 推进 + 内容变化。
    server.set(uid, { uid, title: 'T', content: '别的设备写的内容', version: 9 })

    let payload: ConflictPayload | null = null
    save.setSaveHandlers({
      conflict: async (p) => {
        payload = p
      },
      orphan: () => {},
    })

    offline = false
    await save.save({ ...d }, { enqueueOnly: true })
    const ok = await save.flush()

    expect(ok).toBe(false)
    expect(payload).not.toBeNull()
    expect(payload!.serverContent).toBe('别的设备写的内容')
    expect(payload!.localContent).toBe('我在这台设备写的内容')
    // 服务端内容必须原样保留 —— 直接 PUT 会把它抹掉，这是本用例最重的一条断言。
    expect(server.get(uid)!.content).toBe('别的设备写的内容')
    // 用户尚未裁决，草稿与队列都不得丢。
    expect(outbox.scanDrafts().find((x) => x.uid === uid)).toBeTruthy()
  })

  it('歧义成功（请求其实已落库、响应丢了）→ 出队删草稿，不弹冲突', async () => {
    const uid = 'note-restore-ambiguous'
    const d = await makeDanglingDraft(uid, '其实已经落库的内容')
    // 服务端内容与草稿一致，但 version 已推进：说明那次请求成功过、响应丢了。
    server.set(uid, { uid, title: 'T', content: '其实已经落库的内容', version: 12 })

    let payload: ConflictPayload | null = null
    save.setSaveHandlers({
      conflict: async (p) => {
        payload = p
      },
      orphan: () => {},
    })

    offline = false
    await save.save({ ...d }, { enqueueOnly: true })
    const ok = await save.flush()

    expect(ok).toBe(true)
    // 5.17.3 第一行：歧义成功**不得**弹冲突弹窗。
    expect(payload).toBeNull()
    expect(outbox.scanDrafts().find((x) => x.uid === uid)).toBeUndefined()
    expect(outbox.size()).toBe(0)
  })
})

// ───────────────────────────────────────────────────────────────────────────
// 3.1 冲突裁决的收口
//
// 这一组对应**实机测试暴露的死循环**（同一台电脑开两个窗口编辑同一篇）：
//   · 选"放弃我的修改"后，下次进入笔记又问"是否恢复草稿"；
//   · 选"丢弃草稿"后，返回再进还问一遍 —— 丢弃形同没发生；
//   · 裁决后再次进入笔记，一直提示"版本冲突要解决"。
// 三者的共同根因是**裁决只改了编辑器内容，没有收口同步状态**：队列快照与草稿
// 留在原地，于是 flush 继续撞同一把乐观锁、checkDraft 继续扫到草稿。
// ───────────────────────────────────────────────────────────────────────────

describe('3.1 冲突裁决后必须收口（队列 / 草稿 / 悬空载荷）', () => {
  /**
   * 造出"我保存 → 别的设备改过 → 我又写 → 自动保存撞 409"的现场。
   * 返回服务端随 409 回传的冲突载荷。
   */
  async function makeConflict(uid: string): Promise<ConflictPayload> {
    server.set(uid, { uid, title: 'T', content: '服务端 v1', version: 1 })
    // 我先保存成功 → 服务端 version 2，内容"我保存的内容"。
    await saveOk(uid, '我保存的内容', 1, '服务端 v1')
    // 别的设备紧接着保存 → version 3，内容被换掉。
    server.set(uid, { uid, title: 'T', content: '别的设备写的内容', version: 3 })
    // 我基于 version 2 又写了一段 → 自动保存 → 409（自动路径不直接弹窗，
    // 载荷留在 pending 里等用户点状态栏）。
    await save.save({
      uid,
      title: 'T',
      content: '我又写的内容',
      baseVersion: 2,
      baseContent: '我保存的内容',
      baseTitle: 'T',
      isNew: false,
    })
    const p = save.pendingConflict()
    expect(p).not.toBeNull()
    // 未裁决：快照与草稿都必须还在（绝不静默丢弃）。
    expect(outbox.get(uid)?.content).toBe('我又写的内容')
    expect(outbox.scanDrafts().find((x) => x.uid === uid)?.content).toBe('我又写的内容')
    return p!
  }

  it('settleConflict 清空快照、草稿与悬空载荷', async () => {
    const uid = 'note-settle'
    await makeConflict(uid)

    save.settleConflict(uid)

    expect(outbox.size()).toBe(0)
    expect(outbox.scanDrafts().find((x) => x.uid === uid)).toBeUndefined()
    expect(save.pendingConflict()).toBeNull()
  })

  it('丢弃草稿必须连**其它标签页**写的键一起清（否则下次进入还问）', async () => {
    const uid = 'note-stale-tab'
    await makeConflict(uid)
    // 早前另一个标签页（不同 clientId）也写过这篇的草稿。localStorage 在同一
    //  profile 的标签页之间是共享的，scanDrafts 看的正是这份并集。
    localStorage.setItem(
      `draft:早前会话的clientId:${uid}`,
      JSON.stringify({
        uid,
        title: 'T',
        content: '早前会话的内容',
        baseVersion: 1,
        updatedAt: 1,
        clientId: '早前会话的clientId',
        isNew: false,
      }),
    )
    expect(outbox.scanDrafts().find((x) => x.uid === uid)).toBeTruthy()

    save.settleConflict(uid)

    // 进入笔记时的判定就是 scanDrafts：一个键都不许剩。
    expect(outbox.scanDrafts().find((x) => x.uid === uid)).toBeUndefined()
    const left: string[] = []
    for (let i = 0; i < localStorage.length; i++) {
      const k = localStorage.key(i)
      if (k && k.includes(uid)) left.push(k)
    }
    expect(left).toEqual([])
  })

  it('裁决"放弃我的修改"后重新进入笔记，不得再提示恢复草稿', async () => {
    const uid = 'note-theirs-loop'
    const p = await makeConflict(uid)

    // 用户选"放弃我的修改"：采用服务端内容 + 收口。
    save.settleConflict(uid)

    // 模拟"返回首页 → 再次进入笔记"：NoteEditorView.checkDraft 的判定逻辑
    // 就是 scanDrafts 找到草稿且内容与服务端不同 → 弹提示。
    const serverContent = server.get(uid)!.content
    const d = outbox.scanDrafts().find((x) => x.uid === uid)
    expect(d).toBeUndefined()
    expect(serverContent).toBe('别的设备写的内容')
    // 悬空载荷也不能留：否则状态栏显示"版本冲突 · 点击解决"，点了却打不开弹窗。
    expect(save.pendingConflict()).toBeNull()
    expect(p.serverContent).toBe('别的设备写的内容')
  })

  it('裁决后若再触发一次保存，必须成功且不让草稿复活', async () => {
    const uid = 'note-after-settle'
    const p = await makeConflict(uid)
    save.settleConflict(uid)

    // 组件在裁决后会以服务端内容与 serverVersion 为基准补一次保存。
    await save.save({
      uid,
      title: p.serverTitle,
      content: p.serverContent,
      baseVersion: p.serverVersion,
      baseContent: p.serverContent,
      baseTitle: p.serverTitle,
      isNew: false,
    })

    expect(server.get(uid)!.content).toBe('别的设备写的内容')
    expect(outbox.size()).toBe(0)
    expect(outbox.scanDrafts().find((x) => x.uid === uid)).toBeUndefined()
  })

  it('弹窗被关闭但未裁决（Esc）：载荷必须还回 pending', async () => {
    const uid = 'note-esc'
    const p = await makeConflict(uid)

    // openConflict 取出载荷时会清空 pending；直接关掉弹窗的话，
    // 状态栏虽然还显示"版本冲突 · 点击解决"，再点却取不到东西。
    save.clearPendingConflict()
    expect(save.pendingConflict()).toBeNull()

    save.restorePendingConflict(p)

    expect(save.pendingConflict()).not.toBeNull()
    expect(save.pendingConflict()!.serverContent).toBe('别的设备写的内容')
    expect(save.pendingConflict()!.localContent).toBe('我又写的内容')
  })

  it('"保留我的修改"不清队列：以 serverVersion 为基准重发后成功出队', async () => {
    const uid = 'note-mine-keep'
    const p = await makeConflict(uid)

    // 保留我的修改 = 拿服务端最新 version 为基准重试一次 PUT（仍冲突则再弹窗）。
    await save.save({
      uid,
      title: 'T',
      content: '我又写的内容',
      baseVersion: p.serverVersion,
      baseContent: p.serverContent,
      baseTitle: p.serverTitle,
      isNew: false,
    })

    expect(server.get(uid)!.content).toBe('我又写的内容')
    expect(server.get(uid)!.version).toBe(p.serverVersion + 1)
    expect(outbox.size()).toBe(0)
    expect(outbox.scanDrafts().find((x) => x.uid === uid)).toBeUndefined()
  })
})
