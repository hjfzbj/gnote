// 2.3 懒加载策略：以下模块一律走动态 import()，且在 vite.config.ts 里有
// 对应的 advancedChunks test 组兜底（不进首屏主包）。
//
// PDF 不在其中——它由浏览器内置查看器渲染（5.10.1），不占任何前端包体。

export function loadMermaid() {
  return import('mermaid')
}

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
