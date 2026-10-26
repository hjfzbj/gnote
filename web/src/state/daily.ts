// 5.15.4 每日笔记的**打开目标**与**前后翻天**（一处定义，侧边栏「今日笔记」、
// 日历点某天、编辑器标题栏的"昨天 / 明天"共用）。

import type { RouteLocationRaw } from 'vue-router'
import { api } from '../api/client'

/**
 * 每日笔记该以哪种模式打开。
 *
 * 【第二十四轮 · 对标行业】原实现一律 `push('/note/:uid')`，落到**预览模式**
 * —— 而刚创建的每日笔记正文是空的（5.15.4 第 2 条：不预填任何内容），预览
 * 态下就是一整片空白：用户点"今日笔记"是想**写今天**，结果得到一个什么都没
 * 有的阅读视图，还得自己再找一次「编辑」。
 *
 * 行业口径（Obsidian Daily Notes / Logseq / Roam / Notion 日记）：日记是
 * **先写后看**的物件，打开就是可编辑的；空页尤其必须直接给光标 —— 一个空
 * 白页上"预览"没有任何可预览的东西。
 *
 * 故判据取**正文是否为空**，而不是"这次是不是新建"：
 *   · 新建 → 空 → 编辑；
 *   · 已存在但被清空 → 同样是空页 → 编辑（空页给光标是本质判据，与"新建
 *     即编辑"的实现同走 `?mode=edit`，不必新增第二种机制）；
 *   · 已存在且有内容 → 预览（沿用 4.4.2.3：打开已有笔记的第一诉求是"看"）。
 *
 * 用 `?mode=edit` 而不是组件内状态：这个意图要跨组件传递，且编辑器已实现
 * "消费后即清"的一次性语义（见编辑器 `NEW_NOTE_EDIT_QUERY`）。
 */
export function dailyNoteTarget(uid: string, content?: string): RouteLocationRaw {
  const empty = (content ?? '').trim() === ''
  return { path: `/note/${uid}`, query: empty ? { mode: 'edit' } : {} }
}

/** `GET /api/daily-notes` 的一行（范围查询，日历视图同源）。 */
export interface DailyRow {
  date: string
  uid: string
  title: string
  wordCount: number
  updatedAt: string
}

const pad2 = (n: number) => String(n).padStart(2, '0')

/** `YYYY-MM-DD` 的纯日期运算（UTC 锚定，不受机器时区/夏令时影响）。 */
export function shiftDailyDate(date: string, days: number): string {
  const [y, m, d] = date.split('-').map(Number)
  const t = new Date(Date.UTC(y, m - 1, d + days))
  return `${t.getUTCFullYear()}-${pad2(t.getUTCMonth() + 1)}-${pad2(t.getUTCDate())}`
}

/**
 * 查一篇笔记**是不是**每日笔记，是则返回它的 `date`（`YYYY-MM-DD`），否则 `null`。
 *
 * 5.15.4 第 3 条：每日笔记视图顶部要有「昨天 / 明天」快捷按钮 —— 按钮的显隐
 * 判据就是"当前这篇在不在 `daily_notes` 里"。查**本月**一行范围即可：
 * 跨月按钮点的也是"相邻日"，端点自己会按 `:date` 新建，不需要前端知道下个月。
 *
 * 软删除的每日笔记查不到（`ListDailyNotes` 只返回未删除的）⇒ 回收站里不显示
 * 导航按钮，这是对的：那里没有"前一天"可去。
 */
export async function dailyDateOf(uid: string): Promise<string | null> {
  const now = new Date()
  const y = now.getFullYear()
  const m = now.getMonth()
  const from = `${y}-${pad2(m + 1)}-01`
  const to = `${y}-${pad2(m + 1)}-${pad2(new Date(y, m + 1, 0).getDate())}`
  const rows = (await api.get<DailyRow[]>(`/api/daily-notes?from=${from}&to=${to}`)) ?? []
  const hit = rows.find((r) => r.uid === uid)
  return hit ? hit.date : null
}

/**
 * 【第四十一轮】"往年今天"：**同月同日、往年**的每日笔记（Day One 的 On This Day）。
 *
 * 为什么要单独请求：每日笔记列表按日期倒序**游标分页**，往年同一天的那条在
 * 几千行之外 —— 靠"已加载的那一页"永远碰不到它。故走后端一个按 `MM-DD`
 * 过滤的窄查询（见 `ListDailyNotesOnMonthDay`），与列表分页完全解耦。
 *
 * 本年那条**在这里就剔掉**：它就是列表最上面的"今天"，在回顾条里再出现一次
 * 是噪音。`today` 由调用方按浏览器本地日期给出（与 `dailyDateOf` 同源口径）——
 * 只有"月-日"参与过滤，跨时区最多差一天，不影响"往年"这个语义。
 */
export async function onThisDayRows(today: string): Promise<DailyRow[]> {
  const md = today.slice(5)
  const rows = (await api.get<DailyRow[]>(`/api/daily-notes/on-this-day?md=${md}`)) ?? []
  const year = today.slice(0, 4)
  return rows
    .filter((r) => r.date.slice(0, 4) !== year)
    .sort((a, b) => b.date.localeCompare(a.date))
}
