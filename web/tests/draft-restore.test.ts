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
      // 5.17.3 离线新建：`POST /api/notes`（携带客户端预生成的 uid）。
      if (method === 'POST') {
        const body = JSON.parse(String(init?.body ?? '{}')) as {
          uid?: string
          title?: string
          content?: string
        }
        const newUid = body.uid ?? 'server-generated-uid'
        if (server.has(newUid)) {
          return json({ error: { code: 'UID_EXISTS', message: 'uid 已存在' } }, 400)
        }
        server.set(newUid, {
          uid: newUid,
          title: body.title ?? '',
          content: body.content ?? '',
          version: 1,
        })
        return json({ data: { uid: newUid, version: 1 } }, 201)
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

/*
 * ── 第五十八轮：终态失败不许"假装已保存" ─────────────────────────────
 *
 * 这一组钉的是四条**会真丢内容**的路径。它们共同的特征是"界面看起来正常"：
 * 状态栏写"已保存"、编辑区被关掉、报告全绿 —— 而用户写的东西已经不在任何
 * 地方留底了。四条的根因都在 save/outbox 这条链上，用浏览器点不出来
 * （需要"先把笔记删掉再保存"这种现场），所以放在这里用假服务端重放。
 */
describe('第五十八轮 数据安全：终态失败与队列保真', () => {
  it('笔记在服务端已被删除（终态 404）：内容与草稿必须留着，状态是 error/orphan', async () => {
    const uid = 'note-gone'
    // 服务端没有这篇 ⇒ PUT 直接 404。终态 4xx 与"离线"是**相反**的两类失败：
    // 离线会自愈，4xx 永远不会，所以绝不能按"稍后重试"处置。
    let orphaned = ''
    save.setSaveHandlers({
      conflict: async () => {},
      orphan: (u) => {
        orphaned = u
      },
    })

    await save.save({
      uid,
      title: 'T',
      content: '绝不能丢的一句话',
      baseVersion: 1,
      baseContent: '',
      baseTitle: 'T',
      isNew: false,
    })

    // 修复前：出队 + 删草稿 + 返回 true ⇒ 界面显示"已保存"，内容只剩服务端那一份
    // （而它已经被删了）。现在必须原地贴 blocked 标签，一个字节都不许丢。
    expect(outbox.size()).toBe(1)
    expect(outbox.flushable().length).toBe(0)
    expect(outbox.scanDrafts().find((x) => x.uid === uid)?.content).toBe('绝不能丢的一句话')
    expect(orphaned).toBe(uid)
    expect(connection.status().state).toBe('error')
    expect(connection.status().reason).toBe('orphan')

    // flush 也不许把这件"报成已恢复"（否则黄条会消失，用户失去唯一出口）。
    const ok = await save.flush()
    expect(ok).toBe(false)
    expect(outbox.size()).toBe(1)
  })

  it('dequeueIfUnchanged：在途期间又写了新内容，成功响应不得把新快照删掉', () => {
    const uid = 'note-inflight'
    outbox.enqueue({
      uid,
      title: 'T',
      content: 'A-发出去的那一版',
      baseVersion: 1,
      baseContent: '',
      baseTitle: 'T',
      isNew: false,
      fromDraft: false,
    })
    // 请求在路上时用户又打了字：队列里的内容已经推进到 B。
    outbox.updateContent(uid, 'T', 'B-后来的内容')

    // 老响应回来时只有 A 的凭据 ⇒ 不能动队列里的 B（修复前按 uid 无脑出队）。
    expect(outbox.dequeueIfUnchanged(uid, 'A-发出去的那一版', 'T')).toBe(false)
    expect(outbox.get(uid)?.content).toBe('B-后来的内容')

    // 内容一致才允许出队，并连草稿一起清掉。
    expect(outbox.dequeueIfUnchanged(uid, 'B-后来的内容', 'T')).toBe(true)
    expect(outbox.get(uid)).toBeUndefined()
    expect(outbox.scanDrafts().find((x) => x.uid === uid)).toBeUndefined()
  })

  it('草稿写不进去（配额满）也要照常发请求：内容先进服务端再说', async () => {
    const uid = 'note-quota'
    server.set(uid, { uid, title: 'T', content: 'v1', version: 2 })

    // localStorage 写满：writeDraft 返回 false。修复前这里直接中止保存，
    // 于是"配额满"= "内容永远上不去"，而用户只看到状态转红。
    const spy = vi.spyOn(localStorage, 'setItem').mockImplementation(() => {
      throw new Error('QuotaExceededError')
    })
    try {
      await save.save({
        uid,
        title: 'T',
        content: '配额满了也要保存',
        baseVersion: 2,
        baseContent: 'v1',
        baseTitle: 'T',
        isNew: false,
      })
    } finally {
      spy.mockRestore()
    }

    expect(server.get(uid)!.content).toBe('配额满了也要保存')
    expect(server.get(uid)!.version).toBe(3)
  })

  it('blocked 项可另存为新笔记（用户的显式出口）', async () => {
    const uid = 'note-rescue'
    save.setSaveHandlers({ conflict: async () => {}, orphan: () => {} })
    await save.save({
      uid,
      title: 'T',
      content: '要救回来的内容',
      baseVersion: 1,
      baseContent: '',
      baseTitle: 'T',
      isNew: false,
    })
    expect(outbox.flushable().length).toBe(0)

    // 服务端 POST /api/notes 建新篇：假服务端只实现了 GET/PUT，这里补一条最小分支。
    const realFetch = globalThis.fetch
    vi.stubGlobal('fetch', async (url: string, init?: RequestInit) => {
      if (String(url).endsWith('/api/notes') && (init?.method ?? '').toUpperCase() === 'POST') {
        const body = JSON.parse(String(init?.body ?? '{}')) as { content: string }
        const newUid = 'rescued-uid'
        server.set(newUid, { uid: newUid, title: 'T', content: body.content, version: 1 })
        return json({ data: { uid: newUid, version: 1 } }, 201)
      }
      return realFetch(url, init)
    })
    const ok = await save.saveBlockedAsNew(uid)
    vi.stubGlobal('fetch', realFetch)

    expect(ok).toBe(true)
    expect(server.get('rescued-uid')!.content).toBe('要救回来的内容')
    // 救出来之后队列与草稿才允许清掉。
    expect(outbox.get(uid)).toBeUndefined()
  })
})
/*
 * ── 第六十轮：离线新建不得被误判成"笔记已被删除" ──────────────────────
 *
 * 这一组来自一次通读保存/冲突链路时发现的定向缺陷：编辑器对新 uid 一律发 PUT，
 * 而离线新建的笔记在服务端**根本不存在**，PUT 必然 404。404 又落在"终态 4xx"
 * 里，与"笔记已被删除 / 移入回收站"共用同一条处置路径 —— 于是这台机器上从未
 * 有人删过的笔记，界面却写着「笔记已在别处删除或移入回收站」，第一段输入随即
 * 被踢进 orphan 态排队等救援。
 *
 * 判据的方向是**双向**的：放宽之后也不能把真正的删除放过去（那一条才是不许
 * 静默丢弃的底线）。故下面两条例句成对出现。
 */
describe('第六十轮 离线新建 vs 真删除：两类 404 必须分开处置', () => {
  it('离线新建（isNew=true）撞 404：改发 POST 把它建出来，不得判成 orphan', async () => {
    const uid = 'note-offline-new'
    // 服务端没有这篇 ⇒ PUT 必然 404；这是"还没创建"，不是"被删了"。
    let orphaned = ''
    save.setSaveHandlers({
      conflict: async () => {},
      orphan: (u) => {
        orphaned = u
      },
    })

    const ok = await save.save({
      uid,
      title: 'T',
      content: '离线时打下的第一句话',
      baseVersion: 0,
      baseContent: '',
      baseTitle: '',
      isNew: true,
    })

    expect(ok).toBe(true)
    // 修复前：orphaned === uid，状态转 error/orphan，界面写"笔记已被删除"。
    expect(orphaned).toBe('')
    expect(connection.status().state).not.toBe('error')
    // 内容必须真的到了服务端，而且是 POST 建的（不是重试 PUT）。
    expect(server.get(uid)!.content).toBe('离线时打下的第一句话')
    expect(calls.filter((c) => c.startsWith('POST'))).toHaveLength(1)
    // 已确认落库：队列与草稿都要清干净。
    expect(outbox.size()).toBe(0)
    expect(outbox.scanDrafts().find((x) => x.uid === uid)).toBeUndefined()
  })

  it('flush 队列里的离线新建项：GET 404 同样改为 POST 建出来', async () => {
    const uid = 'note-offline-new-flush'
    await save.save(
      {
        uid,
        title: 'T',
        content: '快速捕获时离线的内容',
        baseVersion: 0,
        baseContent: '',
        baseTitle: '',
        isNew: true,
      },
      { enqueueOnly: true },
    )
    expect(outbox.get(uid)).toBeTruthy()

    const ok = await save.flush()

    expect(ok).toBe(true)
    expect(server.get(uid)!.content).toBe('快速捕获时离线的内容')
    expect(outbox.size()).toBe(0)
  })

  it('**真的**被删除的旧笔记（isNew=false）仍然必须进 orphan：上一条的放宽不得外溢', async () => {
    const uid = 'note-really-deleted'
    let orphaned = ''
    save.setSaveHandlers({
      conflict: async () => {},
      orphan: (u) => {
        orphaned = u
      },
    })

    // 这篇**存在过**（version 已从 1 起步），之后被彻底删掉。客户端据此知道它
    // 不是"还没建"，因此不得偷偷再 POST 一篇同 uid 的回来。
    const ok = await save.save({
      uid,
      title: 'T',
      content: '对一个已删除 uid 的改动',
      baseVersion: 7,
      baseContent: '旧内容',
      baseTitle: 'T',
      isNew: false,
    })

    expect(ok).toBe(false)
    expect(orphaned).toBe(uid)
    expect(connection.status().state).toBe('error')
    expect(connection.status().reason).toBe('orphan')
    // 内容与草稿必须留着（同一个 uid 被"重新创建"会伪造出"恢复成功"的假象）。
    expect(outbox.get(uid)?.content).toBe('对一个已删除 uid 的改动')
    expect(outbox.scanDrafts().find((x) => x.uid === uid)?.content).toBe(
      '对一个已删除 uid 的改动',
    )
    // 服务端不能有这篇 —— 悄悄建回来会让用户误以为原笔记被找回来了。
    expect(server.has(uid)).toBe(false)
  })

  it('另存为新笔记走的是 POST 且保留原标题正文（用户的显式出口）', async () => {
    const uid = 'note-rescue-title'
    save.setSaveHandlers({ conflict: async () => {}, orphan: () => {} })
    await save.save({
      uid,
      title: '被删掉的那篇的标题',
      content: '要救回来的正文',
      baseVersion: 3,
      baseContent: '',
      baseTitle: '',
      isNew: false,
    })
    expect(outbox.flushable()).toHaveLength(0)

    const ok = await save.saveBlockedAsNew(uid)

    expect(ok).toBe(true)
    /*
     * 必须落成**另一篇**（服务端重新分配 uid），而不是把同 uid 那篇"复活"：
     * 原笔记的标签 / 文件夹 / 版本历史都属于那一个 uid，复用它会造出"看起来
     * 就是原来那篇"的错觉，而它其实是从回收站之外凭空冒出来的。
     */
    expect(server.has(uid)).toBe(false)
    const created = [...server.values()].find((n) => n.content === '要救回来的正文')
    expect(created).toBeTruthy()
    expect(created!.title).toBe('被删掉的那篇的标题')
    expect(created!.uid).not.toBe(uid)
    expect(outbox.get(uid)).toBeUndefined()
  })
})