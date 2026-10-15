// 5.4.3.1 搜索摘要的高亮切分。
//
// **本文件是"不得对搜索结果使用 v-html"这条 P0 防线的正面实现。**
//
// 服务端返回的 `excerpt` 是**纯文本**（已剥掉 snippet() 插入的 `<mark>`），
// 匹配区间 `matches` 是相对 `excerpt` 的**码点**偏移。前端的本职工作只有一件事：
// 按偏移把 `excerpt` 切成「命中 / 未命中」的片段，交给模板用 `{{ }}` 渲染，
// 全程不构造 HTML 字符串、不碰 `v-html`。
//
// 为什么必须这样：正文里写一句 `<img src=x onerror=...>`，若前端拿原文（哪怕是
// "转义后再拼 <mark>"）去 v-html，就是一次存储型 XSS。而"偏移量 + slice"方案
// 里，无论正文写的是什么，它都只是**一段字符串**，永远不会被当成标签解析。
//
// 曾并列过"服务端转义 + 哨兵字符"的第二方案，方案书已删除、明确写着
// "若发现代码里同时存在两条路径，属于实现错误" —— 故本文件是唯一实现。

import type { SearchMatch } from '@shared/types'

export interface HighlightSegment {
  text: string
  /** true = 命中区间，模板渲染成 `<span class="hl">`。 */
  hit: boolean
}

/**
 * 把 `excerpt` 按 `matches` 切段。
 *
 * 三条防御性规则（都不是"理论上不会发生"，而是服务端/网络异常时的兜底）：
 *   · 区间按 start 升序排 —— 顺序错乱会让 slice 产生负长度而拼出乱串；
 *   · 越界与 `end <= start` 的区间直接丢弃 —— 不丢会切出空串片段或无意义高亮；
 *   · 区间**重叠**时后一段起点取 `max(prevEnd, start)` —— 重叠会让同一段文字
 *     被渲染两遍。
 *
 * **按码点切，不用 substring**：`matches` 的偏移是码点（与 5.8.3 一致），
 * 而 `substring` 按 UTF-16 code unit。emoji / 生僻字（ surrogate pair）会让
 * 高亮整体右移一位——这是最容易被"英文测试通过"掩盖的一类错位。
 *
 * @param excerpt 服务端返回的纯文本摘要。
 * @param matches 匹配区间（码点偏移）。
 */
export function splitHighlight(excerpt: string, matches: SearchMatch[] | undefined): HighlightSegment[] {
  if (!excerpt) return []
  const chars = Array.from(excerpt) // 一次转成码点数组：O(n)，比逐次 codePointAt 更好读
  if (!matches || matches.length === 0) return [{ text: excerpt, hit: false }]

  const ranges = matches
    .filter((m) => Number.isFinite(m.start) && Number.isFinite(m.end) && m.end > m.start)
    .map((m) => ({ start: Math.max(0, Math.min(m.start, chars.length)), end: Math.max(0, Math.min(m.end, chars.length)) }))
    .filter((r) => r.end > r.start)
    .sort((a, b) => a.start - b.start)

  if (ranges.length === 0) return [{ text: excerpt, hit: false }]

  const out: HighlightSegment[] = []
  let pos = 0
  for (const r of ranges) {
    const start = Math.max(pos, r.start)
    if (start >= r.end) continue // 被前一段完全覆盖
    if (start > pos) out.push({ text: chars.slice(pos, start).join(''), hit: false })
    out.push({ text: chars.slice(start, r.end).join(''), hit: true })
    pos = r.end
  }
  if (pos < chars.length) out.push({ text: chars.slice(pos).join(''), hit: false })
  return out
}

/**
 * 标题里是否命中的**判定**用不上（标题整体展示），这里导出的是给测试与
 * 未来"标题内高亮"预留的同一套切分：与摘要共用实现，避免两处各写一次偏移换算。
 */
export function highlightTitle(title: string, matches: SearchMatch[] | undefined): HighlightSegment[] {
  return splitHighlight(title, matches)
}
