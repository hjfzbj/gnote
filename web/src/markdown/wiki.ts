// wiki 链接（`[[标题]]`）的渲染规则（第六十九轮）。
//
// 【为什么自带一套而不用第三方插件】`markdown-it-wikilinks` 那几个包都自带
// "标题 → 文件名"的转换策略（空格换连字符、大小写折叠等），与本系统的
// "标题就是标题"口径冲突；而我们要的只是一条 inline 规则 + 一个 token，
// 自己写 60 行比改别人的默认行为更可控。
//
// 【为什么产出的是"没有 href 的 <a>"】解析标题 → uid 需要服务端（浏览器没有
// 全库标题表），而 markdown-it 的 render 是**同步**的。这里先产出占位节点，
// 由 `wikiLink.ts` 的 hydrate 阶段批量解析后回填 href —— 一次请求解决整篇
// 文档的所有 wiki 链接，而不是每条一个请求。
//
// XSS：html 关闭（pipeline.ts），且本文件所有输出都过 `escapeHtml`。

import type { StateInline } from 'markdown-it'
import type { MarkdownInstance } from './pipeline'

/** 与 CSS / 解析侧共用的 token 名。 */
export const WIKI_TOKEN = 'gnote_wiki'

interface WikiMeta {
  /** 解析用的标题（`[[A|显示]]` 里是 A）。 */
  title: string
  /** 显示文字（没有 `|` 时等同 title）。 */
  label: string
}

const CH_BRACKET_L = 0x5b // [
const CH_BRACKET_R = 0x5d // ]
const CH_NL = 0x0a

/**
 * inline 规则：`[[标题]]` / `[[标题|显示文字]]`。
 *
 * 解析失败（跨行、内嵌方括号、空标题）时返回 false，交给 markdown-it 当普通
 * 文本处理 —— 宁可渲染成原文，也不要吞掉一段正文。
 */
function wikiRule(state: StateInline, silent: boolean): boolean {
  const start = state.pos
  if (state.src.charCodeAt(start) !== CH_BRACKET_L) return false
  if (state.src.charCodeAt(start + 1) !== CH_BRACKET_L) return false

  const max = Math.min(state.src.length, state.posMax)
  let i = start + 2
  let end = -1
  for (; i < max; i++) {
    const c = state.src.charCodeAt(i)
    if (c === CH_NL) return false
    // 内嵌 `[`：不是我们要的语法（`[[a[b]]` 极可能是正文而非链接）。
    if (c === CH_BRACKET_L) return false
    if (c === CH_BRACKET_R) {
      if (state.src.charCodeAt(i + 1) === CH_BRACKET_R) {
        end = i
        break
      }
      return false
    }
  }
  if (end < 0) return false

  const inner = state.src.slice(start + 2, end)
  if (inner.trim() === '') return false
  const bar = inner.indexOf('|')
  const title = (bar >= 0 ? inner.slice(0, bar) : inner).trim()
  const label = bar >= 0 ? inner.slice(bar + 1).trim() : title
  if (title === '') return false

  if (!silent) {
    const token = state.push(WIKI_TOKEN, '', 0)
    token.meta = { title, label: label === '' ? title : label } satisfies WikiMeta
    token.content = label === '' ? title : label
  }
  state.pos = end + 2
  return true
}

/** 把规则与 renderer 挂到 markdown-it 实例上。 */
export function wikiLinkPlugin(md: MarkdownInstance): void {
  md.inline.ruler.before('link', WIKI_TOKEN, wikiRule)

  md.renderer.rules[WIKI_TOKEN] = (tokens, idx) => {
    // `Token.meta` 在类型上是 `Record<string, unknown> | null`，这里的形状由
    // 上面的 wikiRule 独占写入，故断言到 WikiMeta。
    const meta = tokens[idx].meta as unknown as WikiMeta | null
    if (!meta) return ''
    const esc = md.utils.escapeHtml
    /*
     * 只有 `data-wiki-title`，没有 href：
     *   · 一开始就给 href（哪怕是空串）浏览器会把它当"可点但无效"的链接，
     *     点击后整页跳走或 URL 变成 `#`；
     *   · hydrate 回填 href 之后，预览区的 `attachInternalNoteLinks` 才能按
     *     `/note/` 前缀把它接住、走路由。
     */
    return `<a class="wiki-link" data-wiki-title="${esc(meta.title)}">${esc(meta.label)}</a>`
  }
}
