// 4.10 / 3.3 / 6.4：搜索结果的**分页判据**。
//
// 为什么单独一个文件：这是本批踩过的最深的一个坑 —— 判据写在组件 computed 里
// 时没有任何单测能覆盖它，而它错起来的姿态非常安静（多一个能点的按钮、多一次
// 必然为空的请求、一句把"全部显示完"说成"被上限截断"的文案），不报任何错。
//
// **6.4 明文**：`hasMore` 的语义是"命中数超过 `total`（即被截断）"，
// **不是"还有下一页"**。有没有下一页只有 `total` 知道：
//
//   · `hasMore = true`（真实命中 > 1000，total 被截断为 1000）：还能翻，
//     直到 1000 条硬上限。UI 承诺"结果过多，仅显示前 1000 条"，所以最后一页
//     取到 offset=950（第 951–1000 条）就停 —— **不取 offset=1000 那一页**，
//     取了就会显示第 1001 条起，与承诺自相矛盾；
//   · `hasMore = false`（total 是精确值）：`offset + PAGE_SIZE < total` 才翻。
//     漏掉这个判定时，3 条结果也会渲染一个"加载更多"按钮：点一次发一个必然
//     返回空数组的请求，最后还显示"已显示 3 条（上限 1000）"。

/** 每页条数（与 `run()` 里发给后端的 limit 一致）。 */
export const SEARCH_PAGE_SIZE = 50

/** 3.3：搜索端点的 offset 硬上限。 */
export const SEARCH_MAX_OFFSET = 1000

export interface PagingState {
  /** 是否已发起过一次查询（区分"还没搜"与"搜了没有"）。 */
  searched: boolean
  /** 已累加展示的条数。 */
  count: number
  /** 下一次请求将使用的 offset。 */
  offset: number
  /** 6.4：命中数是否超过 total（被截断）。 */
  hasMore: boolean
  /** total（最多统计到 1000；hasMore 为假时是精确值）。 */
  total: number
}

/** 还能不能翻页（"加载更多"按钮的显隐与 `loadMore` 的守卫共用这一个判据）。 */
export function hasMorePages(s: PagingState): boolean {
  if (!s.searched || s.count === 0) return false
  if (s.hasMore) return s.offset + SEARCH_PAGE_SIZE < SEARCH_MAX_OFFSET
  return s.offset + SEARCH_PAGE_SIZE < s.total
}
