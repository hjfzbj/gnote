import { describe, expect, it } from 'vitest'
import { hasMorePages, SEARCH_MAX_OFFSET, SEARCH_PAGE_SIZE, type PagingState } from '../src/search/paging'

/**
 * 4.10 / 3.3 / 6.4：搜索结果的分页判据。
 *
 * 这组用例钉的是一个**已经发生过的真实缺陷**：判据曾写成"offset 没到 1000
 * 就能翻"，于是 3 条结果也渲染"加载更多"按钮 —— 点一次发一个必然返回空数组
 * 的请求，最后还显示"已显示 3 条（上限 1000）"，把"全部显示完"说成"被上限
 * 截断"。错误姿态非常安静（不报错、界面只是多一个按钮），只有把判据提成
 * 纯函数才能钉住。
 */
function st(over: Partial<PagingState> = {}): PagingState {
  return { searched: true, count: 50, offset: 0, hasMore: false, total: 3, ...over }
}

describe('hasMorePages（6.4：hasMore 是被截断，不是还有下一页）', () => {
  it('还没搜过 → 不能翻', () => {
    expect(hasMorePages(st({ searched: false }))).toBe(false)
  })

  it('没有任何结果 → 不能翻', () => {
    expect(hasMorePages(st({ count: 0, total: 0 }))).toBe(false)
  })

  it('全部显示完（total 精确且已取尽）→ 不能翻', () => {
    // 3 条结果、第一页就取完了：曾经这里会返回 true，渲染一个空转的按钮。
    expect(hasMorePages(st({ count: 3, total: 3 }))).toBe(false)
  })

  it('total 精确且还有下一页 → 能翻', () => {
    expect(hasMorePages(st({ count: 50, total: 120 }))).toBe(true)
  })

  it('total 精确、下一页会越界 → 不能翻', () => {
    // 100 条已取尽（offset=50，50+50=100 不小于 100）。
    expect(hasMorePages(st({ count: 100, total: 100, offset: 50 }))).toBe(false)
  })

  it('hasMore 为真（被截断）→ 未到硬上限前能翻', () => {
    expect(hasMorePages(st({ count: 50, offset: 0, hasMore: true, total: SEARCH_MAX_OFFSET }))).toBe(
      true,
    )
  })

  it('hasMore 为真、翻到 1000 条即停（不取 offset=1000 那一页）', () => {
    // offset=900 → 取第 901–1000 条（1000 条整），这是最后一页。
    expect(
      hasMorePages(st({ count: 900, offset: 900, hasMore: true, total: SEARCH_MAX_OFFSET })),
    ).toBe(true)
    // 取完那一页后 offset=950：900+50=1000 不小于 1000 → 停。
    // UI 承诺"仅显示前 1000 条"，再翻就会显示第 1001 条起，自相矛盾。
    expect(
      hasMorePages(st({ count: 1000, offset: 950, hasMore: true, total: SEARCH_MAX_OFFSET })),
    ).toBe(false)
  })

  it('total 恰好 1000（未被截断）→ 同样在 1000 条处停', () => {
    expect(
      hasMorePages(st({ count: 1000, offset: 950, hasMore: false, total: SEARCH_MAX_OFFSET })),
    ).toBe(false)
    expect(
      hasMorePages(st({ count: 950, offset: 900, hasMore: false, total: SEARCH_MAX_OFFSET })),
    ).toBe(true)
  })

  it('页大小与 offset 上限与 3.3 / 6.4 一致', () => {
    expect(SEARCH_PAGE_SIZE).toBe(50)
    expect(SEARCH_MAX_OFFSET).toBe(1000)
  })
})
