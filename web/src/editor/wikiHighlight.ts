// 编辑器内 `[[标题]]` 的着色（第六十九轮）。
//
// 为什么值得单独做：`[[ ]]` 是本系统的**主语**，但 CodeMirror 的 markdown
// 语言不认识它 —— 在源码里它和普通方括号文本长得一模一样。用户写了十个链接，
// 界面上却看不出哪些是链接、哪些是写错的方括号，只能靠脑内逐个比对。
// 行业里 Obsidian / Logseq 的实时预览都会把这层标出来。
//
// 只做着色（mark decoration + 一层主题），**不改变文档内容、不做点击**：
// 点击跳转属于预览态的职责，编辑态点链接会打断输入。

import { MatchDecorator, ViewPlugin, Decoration, EditorView } from '@codemirror/view'
import type { DecorationSet, ViewUpdate } from '@codemirror/view'
import type { Extension } from '@codemirror/state'

const wikiMatcher = new MatchDecorator({
  // 与 `internal/services/linkService.go` 的 noteWikiRe 同源：
  // 不含方括号、竖线、换行，最多 200 字。
  regexp: /\[\[[^\[\]|\n]{1,200}(?:\|[^\[\]\n]{0,200})?\]\]/g,
  decoration: Decoration.mark({ class: 'cm-wiki-link' }),
})

const wikiPlugin = ViewPlugin.fromClass(
  class {
    decorations: DecorationSet
    constructor(view: EditorView) {
      this.decorations = wikiMatcher.createDeco(view)
    }
    update(u: ViewUpdate) {
      this.decorations = wikiMatcher.updateDeco(u, this.decorations)
    }
  },
  { decorations: (v) => v.decorations },
)

/** 把 `[[标题]]` 着色挂到编辑器上。 */
export function wikiHighlight(): Extension {
  return [
    wikiPlugin,
    // 用 baseTheme 而不是全局 CSS：样式随扩展走，编辑器销毁即失效，
    // 不会在别的页面留下一条只对 `.cm-wiki-link` 有效的规则。
    EditorView.baseTheme({
      '.cm-wiki-link': {
        color: 'var(--c-accent)',
        textDecorationLine: 'underline',
        textDecorationStyle: 'dotted',
        textUnderlineOffset: '2px',
      },
    }),
  ]
}
