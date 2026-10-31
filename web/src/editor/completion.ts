// 5.13「语法自动补全」：行首 `/` 斜杠命令、`@` 提及、`[[` / `[` 笔记链接。
//
// ── 第六十九轮重做（三处真缺陷）────────────────────────────────────────
//
// 【缺陷 1：`[[` 从来不弹候选】
// 原实现把 `[[` 与 `[` 拆成**两个** CompletionSource，靠"后者给前者让位"
// 来分工。而 CodeMirror 的补全在每次输入时只**重跑当前 active 的那批 source**
// （哪些 source 产生过结果，就只有它们会再被调用）。于是：
//   输入第一个 `[` → 只有 `[` 的 source 有结果，进入 active；
//   输入第二个 `[` → 只重跑 `[` 的 source，它识别到 `[[` 就 `return null`，
//   结果为空 ⇒ 补全框关闭；而 `[[` 的 source **从来没被重新问过**。
// 表现就是用户报的"打一个 `[` 有提示，打两个 `[[` 什么都没有"。
// 修法只有一个：**合并成一个 source**，在内部按方括号个数分支。合并后输入第二个
// `[` 时重跑的是同一个 source，它认得 `[[`，框不关、候选就地换成笔记列表。
//
// 【缺陷 2：补全只覆盖"最近 50 篇"】
// 原实现拉一页 `GET /api/notes?limit=50` 缓存起来本地过滤。笔记超过 50 篇后，
// 第 51 篇起**永远不出现在候选里**，且界面毫无提示。补全的对象是全库，口径必须
// 走服务端检索（`GET /api/notes/suggest`，见 suggestService.go）。
//
// 【缺陷 3：只做大小写无关的子串匹配】
// 输入标题的一部分文字时，应当能匹配"包含"、能跳字（"项报" → "项目周报"）、
// 能命中别名。现在：服务端负责"包含"与别名（SQL 侧），这里负责**排序与跳字**
// （纯内存打分，不额外发请求）。

import {
  type CompletionContext,
  type CompletionResult,
  type CompletionSource,
} from '@codemirror/autocomplete'
import type { EditorView } from '@codemirror/view'
import { invalidateWikiTitles } from '../markdown/wikiLink'

/** 服务端候选（`GET /api/notes/suggest`）。 */
interface SuggestItem {
  uid: string
  title: string
}

const SUGGEST_LIMIT = 30
const SUGGEST_TTL_MS = 30_000

/** q → 候选。命中 30 s 内复用：打字过程中 `项`/`项目` 会各发一次，翻回来时不重发。 */
const suggestCache = new Map<string, { at: number; items: SuggestItem[] }>()

/**
 * 问服务端要候选。
 *
 * 失败**不抛**：补全失败只应表现为"没有候选"，绝不能因此打断输入。
 *
 * 竞态：并发请求由 CodeMirror 自己丢弃过期结果（它会比对完成时的补全状态），
 * 这里不再加序号 —— 自己丢结果反而会让框偶发地闪成空列表。
 */
async function fetchSuggest(q: string): Promise<SuggestItem[]> {
  const key = q.trim().toLowerCase()
  const hit = suggestCache.get(key)
  if (hit && Date.now() - hit.at < SUGGEST_TTL_MS) return hit.items
  try {
    const url = `/api/notes/suggest?limit=${SUGGEST_LIMIT}&q=${encodeURIComponent(q)}`
    const res = await fetch(url, { credentials: 'same-origin' })
    if (!res.ok) return []
    const j = (await res.json()) as { data?: SuggestItem[] }
    const items = (j.data ?? []).filter((n) => n.uid !== '' && n.title !== '')
    suggestCache.set(key, { at: Date.now(), items })
    return items
  } catch {
    return []
  }
}

/**
 * 候选打分（越大越靠前，0 = 不匹配）。
 *
 * 三档，与主流补全器的权重顺序一致：
 *   ① 前缀命中  >  ② 包含命中  >  ③ 跳字命中（子序列）
 * 同档内标题越短越靠前（"项目"应排在"项目周报归档 2026"前面）。
 */
export function scoreTitle(title: string, q: string): number {
  const s = q.trim().toLowerCase()
  if (s === '') return 1
  const t = title.toLowerCase()
  const idx = t.indexOf(s)
  if (idx === 0) return 1000 - t.length
  if (idx > 0) return 600 - idx * 2 - t.length
  // 子序列：按顺序出现即可，间隔越散得分越低。
  let from = 0
  let gaps = 0
  let last = -1
  for (const ch of s) {
    const at = t.indexOf(ch, from)
    if (at < 0) return 0
    if (last >= 0) gaps += at - last - 1
    last = at
    from = at + 1
  }
  return Math.max(1, 300 - gaps * 5 - t.length)
}

/** 按打分排序并丢掉不匹配项。 */
function rank(items: SuggestItem[], q: string): SuggestItem[] {
  return items
    .map((it) => ({ it, s: scoreTitle(it.title, q) }))
    .filter((x) => x.s > 0)
    .sort((a, b) => b.s - a.s)
    .map((x) => x.it)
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

/** `@` 提及补全（5.13）：与链接共用同一套服务端检索。 */
const mentionSource: CompletionSource = (ctx: CompletionContext) => {
  const m = ctx.matchBefore(/@([^@\s\[\]|]{0,60})$/)
  if (!m) return null
  const q = m.text.slice(1)
  return fetchSuggest(q).then((items) => ({
    from: m.from + 1,
    options: rank(items, q).map((it) => ({
      label: it.title,
      detail: '提及',
      apply: it.title,
    })),
    validFor: /^[^@\s\[\]|]*$/,
  }))
}

/**
 * 笔记链接补全：`[[` 与 `[` 共用**同一个** source（合并的原因见文件头缺陷 1）。
 *
 * 两者插入的东西不同，这是刻意的：
 *   · `[[标题]]` —— wiki 链接，行业主语法的落点。可读、可手写、改名会被跟随
 *     （服务端 `RewriteWikiLinks`），也是导入导出时唯一被识别的双链形态；
 *   · `[标题](/note/<uid>)` —— 显式 Markdown 链接。带 uid，不随标题变，适合
 *     "就是要指死这一篇"的场合；也是历史数据与外部粘贴进来的形态。
 *
 * 用户不需要知道 uid：两条路径都由候选给出，这也是"`[[` 是入口、uid 不用记"
 * 的落实处。
 */
const linkSource: CompletionSource = (ctx: CompletionContext) => {
  // 不跨行、不含 `]` 与 `|`：出现这些字符就说明已经不是"正在写链接"了。
  const m = ctx.matchBefore(/\[{1,2}([^\[\]|\n]{0,60})$/)
  if (!m) return null
  const wiki = m.text.startsWith('[[')
  const open = wiki ? 2 : 1
  const q = m.text.slice(open)
  /*
   * `from` 的取法决定"保留几个方括号"：
   *   `[[` 从两个方括号之前开始替换 → apply 写完整的 `[[标题]]`；
   *   `[`  从第一个方括号之后开始替换 → apply 只写 `标题](/note/<uid>)`，
   *   留在文档里的那个 `[` 与前文合起来才是完整链接。
   */
  const from = m.from + (wiki ? 0 : 1)
  return fetchSuggest(q).then((items) => ({
    from,
    options: rank(items, q).map((it) => ({
      label: it.title,
      detail: wiki ? '链接到笔记' : '插入链接',
      apply: wiki ? `[[${it.title}]]` : `${it.title}](/note/${it.uid})`,
    })),
    /*
     * `validFor` 必须同时容得下 `[` 与 `[[`：
     *
     * 输入第二个 `[` 时，CodeMirror 会先用**上一条结果**的 validFor 判断要不要
     * 关掉补全框。写成 `/^[^\[\]]*$/` 的话，第二个 `[` 直接让框关闭 —— 而这正是
     * 原实现"打 `[[` 没提示"的第二层原因（第一层是 source 不重跑）。
     */
    validFor: /^\[{0,2}[^\[\]|\n]*$/,
  }))
}

/**
 * 组装补全扩展。
 *
 * 顺序有意义：`[` 系的正则与 `/`、`@` 的触发字符互不相交，不会互相抢；
 * 唯一的交叉点是 `[` 与 `[[`，它们现在是同一个 source，不存在"谁让位"的问题。
 */
export function completionSources(): CompletionSource[] {
  return [slashSource, mentionSource, linkSource]
}

/** 供保存后刷新候选（新建笔记后应能立刻被检索到）。 */
export function invalidateTitles(): void {
  suggestCache.clear()
  invalidateWikiTitles()
}

/** 工具栏/命令调用后清掉浮层残留（编辑器销毁时用）。 */
export function closeCompletion(view: EditorView): void {
  view.dispatch({})
}
