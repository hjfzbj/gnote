// 5.13 链接补全的回归测试（第六十八轮起，第六十九轮重写）。
//
// 用户先后报了两件事：
//   ① 「方案书说是 `[笔记标题](/note/<uid>)`，但 uid 怎么获得？」——
//      补全当时生成的是 `[标题](标题)`，服务端 `linkRe` 只认 `/note/<uid>`，
//      于是插进去的是**纯文本**，出链面板永远空。
//   ② 「打一个 `[` 有提示，打两个 `[[` 什么都没有」——
//      根因是 `[[` 与 `[` 曾经是两个 source，而 CodeMirror 在输入时只重跑
//      **已经 active 的那批** source：第二个 `[` 让 `[` 的 source 返回 null，
//      框关闭，而 `[[` 的 source 从来没被重新问过。
//
// 判据因此分两层：
//   · **机制**：`[` 与 `[[` 必须由同一个 source 处理，且 `validFor` 要能容下
//     两个方括号（否则输入第二个 `[` 时框照样关）；
//   · **产物**：`[[` 插 `[[标题]]`，`[` 插 `标题](/note/<uid>)`。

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
    state: { doc: { lineAt: () => ({ from: 0, to: doc.length }) } },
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
  })

  it('`validFor` 必须容得下第二个方括号', async () => {
    // 这条是"框不掉"的**机制判据**：CodeMirror 在输入第二个 `[` 时，先用上一条
    // 结果的 validFor 判断要不要关框。旧的 `/^[^\[\]]*$/` 会让框当场关闭。
    const r = await call(linkSource(), '[')
    expect(r).not.toBeNull()
    const vf = r!.validFor
    expect(vf).toBeInstanceOf(RegExp)
    expect((vf as RegExp).test('[')).toBe(true)
    expect((vf as RegExp).test('[[')).toBe(true)
    expect((vf as RegExp).test('[[项目')).toBe(true)
  })

  it('`[` 在行内常规位置触发，且 `from` 停在方括号之后', async () => {
    const r = await call(linkSource(), '见 [')
    expect(r).not.toBeNull()
    expect(r!.from).toBe(3) // `见 ` 两个字符 + 一个 `[`
  })
})

describe('插入的产物', () => {
  it('`[[` 插入 `[[标题]]`（wiki 语法，不是长 URL）', async () => {
    const r = await call(linkSource(), '[[周报')
    expect(r).not.toBeNull()
    expect(r!.from).toBe(0)
    const o = r!.options.find((x) => x.label === '项目周报')
    expect(o).toBeDefined()
    expect(o!.apply).toBe('[[项目周报]]')
  })

  it('`[` 插入 `标题](/note/<uid>)`，与留在文档里的 `[` 合成完整链接', async () => {
    const r = await call(linkSource(), '[')
    expect(r).not.toBeNull()
    expect(r!.from).toBe(1)
    const o = r!.options[0]
    expect(o.apply).toBe(`项目周报](/note/${NOTES[0].uid})`)
    expect('[' + o.apply).toBe(`[项目周报](/note/${NOTES[0].uid})`)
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
})
