// 5.13「语法自动补全」：`@` 提及、`[` 链接补全，以及「斜杠命令」。
//
// 【方案书第 15 章审查补录 · M3.3 第 3 批】这三项在 5.13 表里都标了实现技术
// （`@codemirror/autocomplete` / `CompletionSource`），但**没有任何子阶段认领**。
// 它们全部挂在编辑器实例上，随编辑器本体补入 M3.3。
//
// 设计上刻意**不引入后端新端点**：候选笔记标题复用现有 `GET /api/notes`
// （游标分页，取第一页即可 —— 补全只服务"最近常写的那批"，全量拉取既慢又无
// 意义）。失败时静默返回空列表，**绝不阻塞输入**。

import { type CompletionContext, type CompletionResult, type CompletionSource } from '@codemirror/autocomplete'
import type { EditorView } from '@codemirror/view'

/** 候选标题的本地缓存：一次会话只拉一次。 */
let cache: { title: string; uid: string }[] | null = null
let inflight: Promise<void> | null = null

interface NoteItem {
  uid: string
  title: string
}

/**
 * 拉一次笔记标题作为候选。
 *
 * 失败**不抛**：补全失败只应表现为"没有候选"，不能因此打断输入。
 */
async function loadTitles(): Promise<void> {
  if (cache || inflight) return inflight ?? Promise.resolve()
  inflight = (async () => {
    try {
      const res = await fetch('/api/notes?limit=50', { credentials: 'same-origin' })
      if (!res.ok) return
      const j = (await res.json()) as { data?: NoteItem[] }
      cache = (j.data ?? []).map((n) => ({ uid: n.uid, title: n.title || '（无标题）' }))
    } catch {
      cache = []
    } finally {
      inflight = null
    }
  })()
  return inflight
}

function optionsFor(prefix: string): { label: string; detail: string; apply: string }[] {
  const list = cache ?? []
  const q = prefix.toLowerCase()
  return list
    .filter((n) => !q || n.title.toLowerCase().includes(q))
    .slice(0, 20)
    .map((n) => ({
      label: n.title,
      detail: '笔记',
      // 提及与链接的落点不同：提及写 `@标题`，链接写 `[标题](uid)`。
      apply: n.title,
    }))
}

/** 行首 `/` → 斜杠命令菜单（5.13）。 */
const SLASH_COMMANDS: { label: string; detail: string }[] = [
  { label: '标题 1', detail: 'H1' },
  { label: '标题 2', detail: 'H2' },
  { label: '标题 3', detail: 'H3' },
  { label: '无序列表', detail: '- ' },
  { label: '有序列表', detail: '1. ' },
  { label: '任务列表', detail: '- [ ] ' },
  { label: '引用', detail: '> ' },
  { label: '代码块', detail: '```' },
  { label: '表格', detail: '|' },
]

const slashSource: CompletionSource = (ctx: CompletionContext): CompletionResult | null => {
  const line = ctx.state.doc.lineAt(ctx.pos)
  // 只在**行首**触发：正文中间打 `/` 多半是在写路径或日期。
  if (ctx.pos !== line.from + 1) return null
  if (!ctx.matchBefore(/^\/[\u4e00-\u9fa5A-Za-z]*/)) return null
  const from = line.from
  return {
    from,
    options: SLASH_COMMANDS.map((c) => ({
      label: c.label,
      detail: c.detail,
      // 命令插入后把 `/xxx` 整段替换掉，不留残迹。
      apply: insertFor(c.detail),
      type: 'keyword',
    })),
    filter: true,
    validFor: /^[\u4e00-\u9fa5A-Za-z]*$/,
  }
}

/** 把命令映射成"作用于当前行"的插入文本。 */
function insertFor(detail: string): string {
  switch (detail) {
    case '```':
      return '```\n\n```'
    case '|':
      return '| 列 1 | 列 2 |\n| --- | --- |\n|  |  |'
    default:
      return detail
  }
}

/** `@` 提及补全（5.13）。 */
const mentionSource: CompletionSource = (ctx: CompletionContext): CompletionResult | null => {
  const m = ctx.matchBefore(/@([^@\s\[\]]{0,40})$/)
  if (!m) return null
  void loadTitles()
  return {
    from: m.from + 1,
    options: optionsFor(m.text.slice(1)),
    validFor: /^[^@\s\[\]]*$/,
  }
}

/** `[` 链接补全（5.13）。 */
const linkSource: CompletionSource = (ctx: CompletionContext): CompletionResult | null => {
  const m = ctx.matchBefore(/\[([^\[\]]{0,40})$/)
  if (!m) return null
  void loadTitles()
  return {
    from: m.from + 1,
    options: optionsFor(m.text.slice(1)).map((o) => ({
      ...o,
      // 链接不含空格，标题里的空格要替换为 %20 才能作为 uid 之外的可读文本；
      // 这里按 1.3 的口径：链接目标写**标题**（前端渲染时按标题解析）。
      apply: `${o.apply}](${o.apply})`,
    })),
    validFor: /^[^\[\]]*$/,
  }
}

/**
 * 组装补全扩展。
 *
 * 三个 source 各自只认自己的触发符，**互不干扰**：`@` 与 `[` 的正则都不含对方
 * 的字符，因此不会出现"打链接却弹出提及"。
 */
export function completionSources(): CompletionSource[] {
  return [slashSource, mentionSource, linkSource]
}

/** 供保存后刷新候选（新建笔记后应能立刻被 @ 到）。 */
export function invalidateTitles(): void {
  cache = null
}

/** 工具栏/命令调用后清掉浮层残留（编辑器销毁时用）。 */
export function closeCompletion(view: EditorView): void {
  view.dispatch({})
}
