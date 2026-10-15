// 5.4「跳转后关键词高亮」的**一次性**跨页面传值。
//
// 场景：用户在 Ctrl+K 面板里搜「周报」，点开某条结果 —— 笔记正文有 3000 字，
// 打开后没有任何提示告诉她"你要找的词在哪里"，等于搜索只做了一半。
// 方案书为此写死了实现：用**搜索词原文**在编辑器里建 `Decoration.mark`
// 高亮全部匹配并滚到首个匹配，**复用 `@codemirror/search` 的 `setSearchQuery`
// + `findNext`，不自建匹配逻辑**。
//
// 为什么不放进路由 query：搜索词含空格 / 中文 / 特殊字符时会污染 URL 与历史
// 记录（后退一次回到上一个关键词），而它只需要被消费**一次**。故走模块级变量，
// 由编辑器在挂载后取走并清空。

let pending: string | null = null

/** 搜索面板跳转前调用，把关键词交给下一个编辑器实例。 */
export function armSearchNav(query: string): void {
  const q = query.trim()
  pending = q === '' ? null : q
}

/**
 * 编辑器取走待高亮的关键词（**取走即清空**，避免切模式重建编辑器时反复高亮）。
 */
export function takeSearchNav(): string | null {
  const v = pending
  pending = null
  return v
}
