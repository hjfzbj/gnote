// 5.13「语法自动补全」：行首 `/` 斜杠命令、`@` 提及、`[[` / `[` 笔记链接。
//
// ── 第六十九轮 + 第七十轮（`[[` 不弹候选的完整根因链）──────────────────
//
// 用户实测两轮都是：打一个 `[` 有提示，打第二个 `[` 变成 `[[` 框就没了。
// 第六十九轮把 `[[`/`[` 合并成一个 source（旧的"两个 source 不重跑"根因）后
// **依然没好**，因为还有两层更硬的机制问题（读 @codemirror/autocomplete 源码确认）：
//
// 【机制 1：validFor 命中 ⇒ 不重问 source，而是拿旧候选就地过滤】
//   CM 在每次输入时对上一条结果跑 `checkValid(validFor, …)`：
//     · 命中 → 保留旧 result，`sortOptions` 拿 `doc.slice(from, to)` 当过滤词
//       对旧候选做模糊过滤；
//     · 不命中 → 该 source 重新查询（弹窗以 disabled 态保留旧列表，不闪断）。
//   旧实现的 `validFor: /^\[{0,2}…$/` **容得下** `[`，于是第二个 `[` 命中
//   validFor，过滤词是 `[`，没有任何笔记标题含 `[` ⇒ 全部被滤掉、框关。
//   「validFor 要容得下两个方括号」这个说法恰好把 bug 钉成了正确行为。
//
// 【机制 2：from 在括号前 ⇒ 过滤词自带 `[[`，新候选也留不下】
//   wiki 分支旧实现 `from = m.from`（两个方括号之前）、apply 写整段 `[[标题]]`。
//   就算触发了重查，`sortOptions` 的过滤词也是 `[[` + 已输入文字，标题里找得到
//   字母也找不到 `[` ⇒ 候选照样全灭。from 必须落在**开括号之后**，过滤词才是
//   纯标题文字。
//
// 【机制 3：服务端检索要求每次按键重问，不能本地过滤】
//   「输入标题部分文字要继续检索」（笔记多于一页时不许只搜最近 30 篇）⇒
//   候选必须跟着按键刷新自服务端。故不给 validFor（= 每次输入都重查），
//   并 `filter: false`（候选已是服务端按 q 检索+排好序的结果，CM 的模糊过滤
//   反而会把别名命中、跳字命中的候选误杀）。弹窗在异步间隙由 CM 的
//   `setDisabled()` 撑着，100ms debounce + 本机 fetch 后就地更新。
//
// 产物形态（1.3 分工）：`[[` 插 `[[标题]]`（主语法）；`[` 插
// `[标题](/note/<uid>)`（显式稳定指针）。两种语法共存是行业口径（Obsidian
// 同时认两种），触发键行业统一是 `[[`；单 `[` 触发是为 uid 形态保留的入口，
// 且必须避开任务清单 `- [ ]` 与图片 `![` 的误触发。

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

/** `@` 提及补全（5.13）：与链接共用同一套服务端检索，同一套"不本地过滤"口径。 */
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
    // 同 linkSource：每次按键重查服务端（输入部分文字继续检索），
    // 候选交给 `filter: false` 原样展示，不做 CM 侧二次过滤。
    filter: false,
  }))
}

/**
 * 笔记链接补全：`[[` 与 `[` 共用**同一个** source，内部按方括号个数分支。
 *
 * 两者插入的东西不同，这是刻意的（1.3 分工）：
 *   · `[[标题]]` —— wiki 链接，行业主语法的落点。可读、可手写、改名会被跟随
 *     （服务端 `RewriteWikiLinks`），也是导入导出时唯一被识别的双链形态；
 *   · `[标题](/note/<uid>)` —— 显式 Markdown 链接。带 uid，不随标题变，适合
 *     "就是要指死这一篇"的场合；也是历史数据与外部粘贴进来的形态。
 *
 * 三个关键取舍（详见文件头机制 1/2/3）：
 *   · `from` 落在**开括号之后**，apply 只写闭括号一侧 —— 过滤/替换范围里
 *     不含 `[`，CM 才不会拿括号把候选滤光；
 *   · **不给 validFor** —— 每次按键重查服务端（部分文字继续检索全库）；
 *   · `filter: false` —— 候选是服务端检索+排序的产物，不再让 CM 二次模糊过滤
 *     （它会误杀别名命中）。
 */
const linkSource: CompletionSource = (ctx: CompletionContext) => {
  // 不跨行、不含 `]` 与 `|`：出现这些字符就说明已经不是"正在写链接"了。
  const m = ctx.matchBefore(/\[{1,2}([^\[\]|\n]{0,60})$/)
  if (!m) return null
  const wiki = m.text.startsWith('[[')
  const open = wiki ? 2 : 1
  const q = m.text.slice(open)
  if (!wiki) {
    /*
     * 单 `[` 的误触发防护。行业里只有 `[[` 触发补全，单 `[` 是我们为 uid
     * 形态保留的入口，代价是两种高频场景会被劫持：
     *   · 任务清单 `- [ ]` / `- [x]`（GFM 列表标记，逐字输入必撞）；
     *   · 图片/嵌入 `![…]` 的 alt 文本。
     * 判定只看 `[` 之前的行内文本，不猜后文（后文还没打出来）。
     */
    const line = ctx.state.doc.lineAt(ctx.pos)
    const before = ctx.state.sliceDoc(line.from, m.from)
    if (/(^|\s)([-*+]|\d+[.)])\s$/.test(before)) return null
  }
  // `![`（图片 alt / 嵌入）一律不触发 —— `![[` 在正文里也不是本系统的活语法。
  if (m.from > 0 && ctx.state.sliceDoc(m.from - 1, m.from) === '!') return null
  /*
   * `from` 必须落在开括号**之后**：
   *   `[[` → from 在两个 `]` 之前，apply 写 `标题]]`，与留在文档里的 `[[` 合成
   *   `[`  → from 在 `[` 之后，apply 写 `标题](/note/<uid>)`。
   * 这样替换/过滤范围（doc.slice(from, to)）里没有方括号。
   */
  const from = m.from + open
  return fetchSuggest(q).then((items) => ({
    from,
    options: rank(items, q).map((it) => ({
      label: it.title,
      detail: wiki ? '链接到笔记' : '插入链接',
      apply: wiki ? `${it.title}]]` : `${it.title}](/note/${it.uid})`,
    })),
    filter: false,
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
