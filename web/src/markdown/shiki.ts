// 5.3.2 自研 fence renderer 依赖的 Shiki core 单例。
//
// 2.2 明确**不使用 @shikijs/markdown-it**：该插件依赖异步初始化的 highlighter，
// 与 markdown-it 的同步 render() 及本方案的两阶段管线冲突。
// 因此这里只持有 highlighter 单例 + 缓存，由 fence renderer 在需要时取用。

import type { Highlighter } from 'shiki'

export type { Highlighter }

/** 首屏不加载：语言包按需由 shiki 内部动态取（2.3）。 */
const LANGS = [
  'bash', 'c', 'cpp', 'csharp', 'css', 'diff', 'go', 'html', 'ini', 'java',
  'javascript', 'json', 'kotlin', 'lua', 'markdown', 'php', 'python', 'rust',
  'sql', 'swift', 'toml', 'tsx', 'typescript', 'xml', 'yaml',
] as const

const THEMES = ['github-light', 'github-dark'] as const

let cached: Promise<Highlighter> | null = null

/** 懒加载 + 单例 + 缓存：重复渲染不重复创建 highlighter。 */
export function getHighlighter(): Promise<Highlighter> {
  cached ??= import('shiki').then((m) =>
    m.createHighlighter({ themes: [...THEMES], langs: [...LANGS] }),
  )
  return cached
}

/** 已声明的语言数量——2.5 的 Vite 烟囱要求 ≥ 20 种。 */
export const langCount = LANGS.length
