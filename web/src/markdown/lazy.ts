// 2.3 懒加载策略：以下模块一律走动态 import()，且在 vite.config.ts 里有
// 对应的 advancedChunks test 组兜底（不进首屏主包）。
//
// PDF 不在其中——它由浏览器内置查看器渲染（5.10.1），不占任何前端包体。

/*
 * KaTeX 的样式表必须是**静态导入**（第五十五轮）。
 *
 * 先试过与 JS 一起动态加载：产物理应生成独立的 `katex-*.css`，产物里确实有
 * 这个文件，但**运行时不会被注入** —— 实测打开含公式的笔记后，document 里
 * 没有任何指向它的 `<link>`，`.katex-display` 的计算样式仍是 `display: inline`、
 * 字体仍是系统字体（排查脚本 tmp/dbg55b.mjs）。"动态 CSS chunk 自动注入"这条
 * 在本构建链上不成立，不能依赖。
 *
 * 静态导入后它进入**编辑器页自己的 CSS chunk**（`NoteEditorView-*.css`），
 * 只在打开笔记时加载，不进首屏；代价是含公式与不含公式的笔记都要付这 30 KB
 * （gzip ≈ 8 KB）。KaTeX 的运行时（256 KB）仍是懒加载，那才是大头。
 *
 * 为什么必须加载：KaTeX 产出的是**没有视觉语义的 span 树**，`.katex-display`
 * 的块级居中、`KaTeX_Main` 数学字体、分式 / 上下标 / 根号的垂直堆叠全写在这份
 * CSS 里。缺了它，公式"结构对、排版全错"—— 而且代码里搜不出来（只有一条
 * CSS 引用，只搜 JS 引用会误判成已实现）。
 */
import 'katex/dist/katex.min.css'

export function loadMermaid() {
  return import('mermaid')
}

/** KaTeX 运行时（样式表见上方静态导入）。 */
export function loadKaTeX() {
  return import('katex')
}

export function loadShikiTransformers() {
  return import('@shikijs/transformers')
}

export function loadCytoscape() {
  return import('cytoscape')
}

export function loadMarkmap() {
  return Promise.all([import('markmap-lib'), import('markmap-view')])
}

export function loadDiff() {
  return import('diff')
}
