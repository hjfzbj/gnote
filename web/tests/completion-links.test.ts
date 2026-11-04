// 5.13 链接补全的回归测试（第六十八轮起，第六十九轮重写，第七十轮反转机制判据）。
//
// 用户先后报了三件事：
//   ① 「方案书说是 `[笔记标题](/note/<uid>)`，但 uid 怎么获得？」——
//      补全当时生成的是 `[标题](标题)`，服务端 `linkRe` 只认 `/note/<uid>`，
//      于是插进去的是**纯文本**，出链面板永远空。
//   ② 「打一个 `[` 有提示，打两个 `[[` 什么都没有」——第六十九轮合并 source 后
//      **依然没好**。第七十轮读 @codemirror/autocomplete 源码才定位到真正根因：
//      · validFor 命中 ⇒ 不重查 source，而是拿旧候选按 `doc.slice(from, to)`
//        就地模糊过滤 —— 旧 validFor 容得下 `[`，第二个 `[` 让过滤词变成 `[`，
//        没有标题含 `[` ⇒ 候选全灭、框关；
//      · wiki 分支 from 落在 `[[` 之前 ⇒ 过滤词自带 `[[`，新候选也留不下。
//   ③ 「输入标题的部分文字是否会继续智能提示和检索」——要求走服务端检索，
//      不许只在"最近 N 篇"里本地过滤。
//
// 判据因此分三层（旧版把 validFor 容下 `[` 当机制判据，恰好钉住了 bug）：
//   · **机制 1**：结果不带 validFor 且 `filter: false` —— 每次按键重查 source
//     （第二个 `[` 时重查而不是就地过滤），候选不被 CM 二次模糊过滤误杀；
//   · **机制 2**：`from` 落在开括号**之后** —— 过滤/替换范围里没有 `[`；
//   · **产物**：`[[` 插 `标题]]`（与留在文档里的 `[[` 合成 `[[标题]]`），
//     `[` 插 `标题](/note/<uid>)`；任务清单 `- [ ]` 与图片 `![` 不触发。

import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { CompletionContext, CompletionResult, CompletionSource } from '@codemirror/autocomplete'
import { completionSources, invalidateTitles, scoreTitle } from '../src/editor/completion'

const NOTES = [
  { uid: 'UidAlpha0000000000001', title: '项目周报' },
  { uid: 'UidBeta00000000000002', title: '读书笔记' },
]

/** 造一个只够补全用的 CompletionContext（单行文档）。 */
function makeCtx(doc: string): CompletionContext {
  const pos = doc.length
  return {
    pos,
    state: {
      doc: { lineAt: () => ({ from: 0, to: doc.length }) },
      sliceDoc: (a: number, b: number) => doc.slice(a, b),
    },
    matchBefore(re: RegExp) {
      // 按 CodeMirror 的语义：从 pos 向前找**恰好结束于 pos** 的匹配。
      for (let i = 0; i <= doc.length; i++) {
        const tail = doc.slice(i)
        const m = tail.match(re)
        if (m && m[0] === tail) return { from: i, text: tail, ...m }
      }
      return null
    },
  } as unknown as CompletionContext
}

/** 取链接补全源（`completionSources()` 的最后一项）。 */
function linkSource(): CompletionSource {
  const list = completionSources()
  return list[list.length - 1]
}

/** 调用一次并等异步结果。 */
async function call(src: CompletionSource, doc: string): Promise<CompletionResult | null> {
  return (await src(makeCtx(doc))) as CompletionResult | null
}

beforeEach(() => {
  invalidateTitles()
  vi.stubGlobal(
    'fetch',
    vi.fn(async () => ({
      ok: true,
      json: async () => ({ data: NOTES }),
    })),
  )
})

describe('`[[` 与 `[` 由同一个 source 处理（打两个 `[` 不能掉框）', () => {
  it('同一个 source 对 `[` 与 `[[` 都返回候选', async () => {
    const link = linkSource()
    expect(await call(link, '[')).not.toBeNull()
    expect(await call(link, '[[')).not.toBeNull()
    expect(await call(link, '[[周报')).not.toBeNull()
  })

  it('机制 1：不带 validFor + filter:false —— 第二个 `[` 重查而不是就地过滤', async () => {
    /*
     * 这是"打 `[[` 不掉框"的机制判据。CM 的 ActiveResult.updateFor：
     *   checkValid(validFor) 命中 → 保留旧候选，按 doc.slice(from,to) 过滤；
     *   不命中 → source 重新查询（弹窗 disabled 态撑住，不闪断）。
     * 所以：**绝不能**给出容得下 `[` 的 validFor（旧实现的死因），也不给
     * 任何 validFor（= 每次按键都重查，满足"部分文字继续服务端检索"）。
     */
    for (const doc of ['[', '[[', '[[周报']) {
      const r = await call(linkSource(), doc)
      expect(r, doc).not.toBeNull()
      expect(r!.validFor, doc).toBeUndefined()
      expect(r!.filter, doc).toBe(false)
    }
  })

  it('机制 2：from 落在开括号之后 —— 过滤/替换范围里没有方括号', async () => {
    /*
     * CM 的 sortOptions 用 doc.slice(from, to) 当过滤词去模糊匹配候选标题。
     * from 若落在括号之前，过滤词自带 `[[`，标题里没有 `[` ⇒ 候选全灭。
     */
    const wiki = await call(linkSource(), '[[周报')
    expect(wiki!.from).toBe(2) // `[[` 之后
    const uid = await call(linkSource(), '见 [')
    expect(uid!.from).toBe(3) // `见 ` + `[` 之后
    for (const [doc, r] of [
      ['[[周报', wiki!],
      ['见 [', uid!],
    ] as const) {
      const pattern = doc.slice(r.from)
      expect(pattern.includes('['), `${doc} 过滤词不得含方括号`).toBe(false)
    }
  })
})

describe('插入的产物', () => {
  it('`[[` 插入 `标题]]`，与留在文档里的 `[[` 合成 `[[标题]]`', async () => {
    const r = await call(linkSource(), '[[周报')
    expect(r).not.toBeNull()
    const o = r!.options.find((x) => x.label === '项目周报')
    expect(o).toBeDefined()
    expect(o!.apply).toBe('项目周报]]')
    // 与文档里保留的 `[[` 合成完整 wiki 链接
    expect('[[' + o!.apply).toBe('[[项目周报]]')
  })

  it('`[` 插入 `标题](/note/<uid>)`，与留在文档里的 `[` 合成完整链接', async () => {
    const r = await call(linkSource(), '[')
    expect(r).not.toBeNull()
    const o = r!.options[0]
    expect(o.apply).toBe(`项目周报](/note/${NOTES[0].uid})`)
    expect('[' + o.apply).toBe(`[项目周报](/note/${NOTES[0].uid})`)
  })
})

describe('误触发防护（单 `[` 的任务清单 / 图片场景）', () => {
  it('任务清单标记后的 `[` 不触发（GFM `- [ ]` 逐字输入不能被劫持）', async () => {
    for (const doc of ['- [', '* [', '+ [', '1. [', '1) [', '  - [']) {
      expect(await call(linkSource(), doc), doc).toBeNull()
    }
  })

  it('`![`（图片 alt / 嵌入）不触发', async () => {
    expect(await call(linkSource(), '![')).toBeNull()
    expect(await call(linkSource(), '![[')).toBeNull()
    expect(await call(linkSource(), '![alt')).toBeNull()
  })

  it('常规位置照常触发：行首、句中、任务行里的 wiki 链接', async () => {
    expect(await call(linkSource(), '[')).not.toBeNull()
    expect(await call(linkSource(), '见 [' )).not.toBeNull()
    expect(await call(linkSource(), '- [[')).not.toBeNull() // `- ` 后是 wiki 链接不是任务标记
    expect(await call(linkSource(), '- [ ] [[' )).not.toBeNull() // 任务写完再写链接
  })
})

describe('候选排序（输入标题的一部分也要能命中）', () => {
  it('前缀 > 包含 > 跳字，不匹配为 0', () => {
    const prefix = scoreTitle('项目周报', '项目')
    const contains = scoreTitle('年度项目总结', '项目')
    const skip = scoreTitle('预算法说明', '预算明') // 跳字
    expect(prefix).toBeGreaterThan(contains)
    expect(contains).toBeGreaterThan(0)
    expect(skip).toBeGreaterThan(0)
    expect(scoreTitle('读书笔记', '项目')).toBe(0)
  })

  it('英文标题大小写不敏感', () => {
    expect(scoreTitle('Weekly Report', 'weekly')).toBeGreaterThan(0)
  })

  it('服务端候选按查询词重排：前缀命中的排到最前', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn(async () => ({
        ok: true,
        // 服务端顺序故意把"包含"排在前面，前端必须按打分纠正过来。
        json: async () => ({ data: [NOTES[1], NOTES[0]] }),
      })),
    )
    invalidateTitles()
    const r = await call(linkSource(), '[[周报')
    expect(r).not.toBeNull()
    expect(r!.options[0].label).toBe('项目周报')
    // 完全不匹配的候选应被过滤掉，而不是排在后面。
    expect(r!.options.map((o) => o.label)).not.toContain('读书笔记')
  })

  it('查询词会带进请求（服务端检索，不再是本地 50 篇的缓存）', async () => {
    const fetchMock = vi.fn(async (_input: unknown) => ({ ok: true, json: async () => ({ data: [] }) }))
    vi.stubGlobal('fetch', fetchMock)
    invalidateTitles()
    await call(linkSource(), '[[项目')
    expect(fetchMock).toHaveBeenCalled()
    const url = String(fetchMock.mock.calls[0][0])
    expect(url).toContain('/api/notes/suggest')
    expect(decodeURIComponent(url)).toContain('q=项目')
  })

  it('无 validFor ⇒ 每次按键都重查服务端（部分文字继续检索全库）', async () => {
    const fetchMock = vi.fn(async (_input: unknown) => ({ ok: true, json: async () => ({ data: NOTES }) }))
    vi.stubGlobal('fetch', fetchMock)
    invalidateTitles()
    await call(linkSource(), '[[')
    await call(linkSource(), '[[项')
    await call(linkSource(), '[[项目')
    const qs = fetchMock.mock.calls.map((c) => decodeURIComponent(String(c[0])))
    expect(qs.some((u) => u.includes('q=项'))).toBe(true)
    expect(qs.some((u) => u.includes('q=项目'))).toBe(true)
  })
})
