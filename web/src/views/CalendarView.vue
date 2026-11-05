<script setup lang="ts">
// 5.8 日历视图（M3.7 第 5 批）。
//
// 口径（5.8 表格 + 5.8.4）：
//  ① 日历视图只承载两件事：**每日笔记映射**与**写作热图**，不叠加任务
//     （`tasks` 表没有日期字段，"提醒 / 截止日期"14.6 明确不纳入）；
//  ② **点击某天 → 打开该天的每日笔记**，无映射时按 5.15.4 创建
//     （`POST /api/daily-notes/:date`，200 命中 / 201 新建，前端无需区分）；
//  ③ 数据源两路：日期的**映射**走 `GET /api/daily-notes?from=&to=`（日历网格），
//     当天的**写作量**走 `GET /api/stats/heatmap?from=&to=`（热力深浅，
//     数据源固定为 `daily_stats`，5.8.4 明文禁止 `GROUP BY DATE(updated_at)`）；
//  ④ 一律只读跳转（4.10 编辑态约束）：点格子进编辑器，不在日历内编辑。
import { computed, onActivated, onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import { ChevronDown, ChevronLeft, ChevronRight } from '@lucide/vue'
import PanelPopover from '../components/PanelPopover.vue'
import { api, ApiRequestError } from '../api/client'
import type { DailyNoteItem, DailyStatItem } from '@shared/types'
import { pushToast } from '../ui/toast'
import { dailyNoteTarget } from '../state/daily'

const router = useRouter()

/**
 * 是否作为**嵌入**组件使用（任务视图的"日历"标签，见 TasksView 的 Mode）。
 *
 * 嵌入时根元素必须是 `<section>` 而不是 `<main>`：HTML 规范要求一个文档里
 * **只有一个可见的 `main`**，而 TasksView 自己的根已经是 `<main>`。嵌套
 * `main` 同时违反规范与 4.13 的语义要求，读屏会报"多个 main 地标"。
 */
const props = defineProps<{ embedded?: boolean }>()
const rootTag = computed(() => (props.embedded ? 'section' : 'main'))

/** 当前显示的月份（`YYYY-MM`）。 */
const ym = ref(monthOf(new Date()))
const loading = ref(false)
const errorText = ref('')

/** 当月每日笔记映射：date → item。 */
const dailyMap = ref<Map<string, DailyNoteItem>>(new Map())
/** 当月每日写作量：date → stat。 */
const statMap = ref<Map<string, DailyStatItem>>(new Map())

function monthOf(d: Date): string {
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}`
}

/**
 * `YYYY-MM-DD`（**浏览器本地时区**，5.8.1）。
 *
 * 【第十二轮】原来这套 `getFullYear / padStart / getDate` 在 `monthRange`、
 * `cells`、`todayStr` 三处各写了一遍 —— 三份都靠肉眼保证一致，改一处漏两处
 * 就是"某个月少一天"或"今天不亮"这类只在特定日期出现的 bug。
 */
function ymd(d: Date): string {
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`
}

function shiftMonth(delta: number): void {
  const [y, m] = ym.value.split('-').map(Number)
  const d = new Date(y, m - 1 + delta, 1)
  ym.value = monthOf(d)
  void load()
}

/**
 * 当月的首日 / 次月首日（`to` 是**开区间**上界）。
 *
 * 【第十二轮】**删掉了返回的 `days: string[]`**：它把当月每一天都算一遍，
 * 而唯一的调用点（`load` 只取 from/to）从不用它 —— 纯死代码，每翻一次月
 * 白算 28–31 个 `Date`。真正需要"这个月有哪些天"的地方是 `cells`，它必须
 * 从**周一**起算并补齐到 42 格，与自然月不是一回事，自己算。
 */
function monthRange(ymStr: string): { from: string; to: string } {
  const [y, m] = ymStr.split('-').map(Number)
  const first = new Date(y, m - 1, 1)
  const next = new Date(y, m, 1)
  const to = ymd(next)
  const from = ymd(first)
  return { from, to }
}

async function load(): Promise<void> {
  loading.value = true
  errorText.value = ''
  /*
   * 【第十二轮】每次取数顺手刷新"今天"。
   *
   * `todayStr` 原本是 computed 里 `new Date()` —— computed 只在其响应式依赖
   * 变化时重算，而 `new Date()` 不是响应式的，所以它**只在组件首次求值时算一次**。
   * 应用开着跨过午夜，日历上"今天"的实心圆还停在前一天，点它打开的是昨天的日记。
   * `load` 是翻月、切回视图、点「今天」的公共入口，在这里刷新覆盖全部路径。
   */
  todayStr.value = ymd(new Date())
  try {
    const { from, to } = monthRange(ym.value)
    const [daily, stats] = await Promise.all([
      api.get<DailyNoteItem[]>(`/api/daily-notes?from=${from}&to=${to}`),
      api.get<DailyStatItem[]>(`/api/stats/heatmap?from=${from}&to=${to}`),
    ])
    dailyMap.value = new Map((daily ?? []).map((d) => [d.date, d]))
    statMap.value = new Map((stats ?? []).map((s) => [s.date, s]))
  } catch (e) {
    errorText.value = e instanceof ApiRequestError ? e.message : '加载失败'
  } finally {
    loading.value = false
  }
}

onMounted(() => {
  void load()
})

/**
 * 【第四十四轮】从缓存里被"重新显示"时**必须重拉**。
 *
 * 用户实测：点日历某天 → 新建了当天的日记 → 编辑完再回日历，**那个日期上什么
 * 都没有**，必须按 F5 刷新才出现。
 *
 * 根因在外壳的 `<KeepAlive :max="2">`（4.4.1 要求"切换视图时编辑器保持挂载"）：
 * 回到日历复用的是**旧实例**，`onMounted` 不会重跑，而 `dailyMap` 里还是上次
 * 拉到的快照 —— 数据其实早就变了，界面在说旧话。
 *
 * 为什么不在 `onMounted` 之外再加一份逻辑、而是单独一个钩子：`onActivated` 在
 * **首次挂载时也会触发**（紧随 onMounted），直接在里面 load 会请求两次。故用
 * `activatedOnce` 跳过第一次，让"首次 = onMounted、之后 = onActivated"各管一段。
 */
let activatedOnce = false
onActivated(() => {
  if (!activatedOnce) {
    activatedOnce = true
    return
  }
  void load()
})

/** 月历格子：前置当月 1 号所在周的第一天（周一为首日），后置到整周。 */
const cells = computed(() => {
  const [y, m] = ym.value.split('-').map(Number)
  const first = new Date(y, m - 1, 1)
  const lead = (first.getDay() + 6) % 7 // 周一 = 0
  const start = new Date(y, m - 1, 1 - lead)
  const out: { date: string; inMonth: boolean }[] = []
  for (let i = 0; i < 42; i++) {
    const d = new Date(start.getFullYear(), start.getMonth(), start.getDate() + i)
    out.push({
      date: `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`,
      inMonth: d.getMonth() === m - 1,
    })
  }
  return out
})

const WEEKDAYS = ['一', '二', '三', '四', '五', '六', '日']

/**
 * 今天（本地时区）。
 *
 * 【第十二轮】由 `computed(() => new Date())` 改成 `ref`：`new Date()` 不是
 * 响应式依赖，computed 只会在首次求值时算一次 —— 应用跨过午夜后"今天"标记
 * 还停在昨天。现在由 `load()` 在每次取数时刷新（翻月 / 切回视图 / 点今天
 * 都走它）。
 */
const todayStr = ref(ymd(new Date()))

/** 月份标题：`2026年11月`（本地化写法，而不是 `2026-11` 这种键值形状）。 */
const monthLabel = computed(() => {
  const [y, m] = ym.value.split('-').map(Number)
  return `${y}年${m}月`
})

/**
 * 本月统计：有日记的天数 + 总写作量。
 *
 * 为什么值得放在标题下：日历是"写作节奏"的视图，而**节奏需要数字**——
 * 光看 42 个格子的深浅只能读出"最近比较勤"，读不出"这个月写了 12 天"。
 * 数据全部来自已加载的当月两份 map（`daily-notes` 与 `heatmap`），零额外请求。
 * 注意：`dailyMap` 覆盖整个自然月（含前后补齐格之外的日期不会出现在这里）。
 */
const monthStats = computed(() => {
  let days = 0
  let words = 0
  for (const s of statMap.value.values()) words += Math.max(0, s.wordsAdded || 0)
  for (const [date] of dailyMap.value) {
    if (date.slice(0, 7) === ym.value) days += 1
  }
  return { days, words }
})

/** 当月是否有每日笔记（空状态判据：当月无每日笔记 → 显示"打开今天的每日笔记"）。 */
const monthHasDaily = computed(() => monthStats.value.days > 0)

// ── 月份 / 年份跳转（第七十六轮）──────────────────────────────────────
//
// 【为什么必须有】用户原话："当前是没法快速切换到年的，比如要选择 2021 年，
// 是没法跳的"。旧实现只有 ‹ › 两个箭头，逐月翻 —— 从 2026-11 到 2021-01 要按
// 59 次。这不是"少个功能"，是日历**根本不能当作时间导航器用**。
//
// 行业口径（Apple 日历点标题 → 月网格 + 年份翻页、Google 日历点标题 →
// 月份网格 + 年份切换、Notion Calendar 同）一致是**标题可点 + 年月两级网格**：
//   · 一级 = 12 个月份格子 + 年份翻页（一年内的跳转 1 次点击）；
//   · 二级 = 年份网格（12 年一屏），点年份数字进入 ⇒ **任意年份 2 次点击**。
//
// 为什么不做"只给一个年份下拉"：下拉能跳年但跳不了月，跳完还要再翻月 ——
// 两级网格是唯一能同时覆盖"同一年的另一个月"和"另一个年"的形状。
const picker = ref(false)
/** `month` = 月份网格；`year` = 年份网格。 */
const pickerStep = ref<'month' | 'year'>('month')
/** 待选年份（与 `ym` 分开：在网格里翻年不该立刻改变日历内容）。 */
const pickerYear = ref(0)
/** 年份网格的起始年（12 年一屏，翻页以 12 为步长）。 */
const yearBase = ref(0)
const titleBtn = ref<HTMLButtonElement | null>(null)
const titleAnchor = ref<HTMLElement | null>(null)

const YEARS_PER_PAGE = 12

const ymYear = computed(() => Number(ym.value.slice(0, 4)))
const ymMonth = computed(() => Number(ym.value.slice(5, 7)))

/** 年份网格这一屏的年份。 */
const yearPage = computed(() =>
  Array.from({ length: YEARS_PER_PAGE }, (_, i) => yearBase.value + i),
)

function openPicker(): void {
  if (picker.value) {
    picker.value = false
    return
  }
  pickerYear.value = ymYear.value
  /*
   * 年份窗口以当前年为**第 6 格**（前后各留 5 年）。
   *
   * 为什么不是"以当前年开头"：用户报的原文是"比如要选择 2021 年，是没法跳的"，
   * 而当前是 2026 年 —— 起手就少算的这一格让 2021 落在屏外，还得先翻一页，
   * 那就等于没解决"跳过去"。往前留 5 年覆盖了"回看前几年"这个绝大多数场景
   * （日记从哪年开始写，通常就在最近五年内）。
   */
  yearBase.value = ymYear.value - 5
  titleAnchor.value = titleBtn.value
  pickerStep.value = 'month'
  picker.value = true
}

function stepYear(delta: number): void {
  if (pickerStep.value === 'month') pickerYear.value += delta
  else yearBase.value += delta * YEARS_PER_PAGE
}

function chooseMonth(m: number): void {
  ym.value = `${pickerYear.value}-${String(m).padStart(2, '0')}`
  picker.value = false
  void load()
}

function chooseYear(y: number): void {
  pickerYear.value = y
  pickerStep.value = 'month'
}

/**
 * 当月写作量的**最大值**（热力档位的分母）。
 *
 * 【第十二轮】原来这一步藏在 `heatLevel()` 里 —— 模板给 42 个格子各调一次，
 * 每次都要把 `statMap` 整个遍历一遍求 max，等于每帧 42×31 次比较。提成
 * computed 之后只在数据变化时算一次，42 次调用退化成一次 `get` + 几次除法。
 */
const heatMax = computed(() => {
  let max = 0
  for (const s of statMap.value.values()) max = Math.max(max, s.wordsAdded || 0)
  return max
})

/** 热力档位（0–4）：按当月最大 wordsAdded 归一。 */
function heatLevel(date: string): number {
  const s = statMap.value.get(date)
  if (!s || s.wordsAdded <= 0 || heatMax.value <= 0) return 0
  const r = s.wordsAdded / heatMax.value
  if (r > 0.75) return 4
  if (r > 0.5) return 3
  if (r > 0.25) return 2
  return 1
}

/**
 * 【第十一轮 · 对标专业日历】每日笔记的默认标题**就是日期串** ——
 * `internal/services/dailyNoteService.go:createDailyNote` 把 `date` 原样写进
 * `notes.title`。旧实现把这个标题当成「事件条」画进格子，于是每个有日记的
 * 格子里都出现一条 `2026-11-04`：格子本身已经代表这一天，把年月日再写一遍
 * 是纯冗余，也正是用户说的「有的日期里面出现了年月日的条形文字」。
 *
 * 行业口径（Apple 日历 / Google 日历 / Notion Calendar / Obsidian Calendar
 * 插件 / Bear）：月视图只承载**存在性与写作量的指示**，事件名是用户自己写的
 * 内容。每日笔记没有自定义标题时就不该有事件条，只留右上角一个热力点。
 *
 * 用户也常把标题改成「2026年11月4日」「11月4日」这类同义写法，一并识别。
 */
function isDateLikeTitle(title: string, date: string): boolean {
  const t = title.trim().replace(/\s+/g, '')
  if (t === '' || t === date) return true
  const y = date.slice(0, 4)
  const m = String(Number(date.slice(5, 7)))
  const d = String(Number(date.slice(8, 10)))
  const mm = date.slice(5, 7)
  const dd = date.slice(8, 10)
  /*
   * 【第十二轮】只留下面这条正则**覆盖不到**的三种写法。
   *
   * 原来这里是一张 16 项的 forms 表，其中 12 项与末尾正则完全重复
   * （`2026-11-04`、`2026/11/4`、`2026.11.04`、`2026年11月4日`、`11月4日`…）。
   * 重复不是"更保险"：两份判据日后只要有一份改宽/改窄，就会对同一个标题
   * 给出两种结论，而且没人知道该信哪一份。
   *
   * 正则覆盖：`YYYY[-/.年]M[-/.月]D日?`、`M月D日`，以及可选的星期后缀。
   * 剩下必须显式列举的：紧凑数字 `20261104`、两位的 `11-4` / `11/4` / `11/04`
   * （正则要求四位年或「月」字，不匹配）。
   */
  const extra = [`${y}${mm}${dd}`, `${m}-${d}`, `${m}/${d}`, `${mm}/${dd}`]
  if (extra.includes(t)) return true
  // 「2026年11月4日星期三」「11月4日周三」这类日期 + 星期后缀
  return /^(?:\d{4}[-/.年]\d{1,2}[-/.月]\d{1,2}日?|\d{1,2}月\d{1,2}日)(?:星期[一二三四五六日天]|周[一二三四五六日天])?$/.test(t)
}

/**
 * 日期 → 格子里那一行自定义标题。**一次算好**：旧实现对同一个格子要调三次
 * `cellLabel()`（`v-if` / `:title` / 文本各一次），每次都要 `dailyMap.get`
 * 加一遍标题同义判断；42 个格子就是 126 次重复计算。
 */
const labelMap = computed(() => {
  const m = new Map<string, string>()
  for (const [date, it] of dailyMap.value) {
    const t = (it.title || '').trim()
    if (!isDateLikeTitle(t, date)) m.set(date, t)
  }
  return m
})

/** 格子的悬停说明：日期 + 有无日记 + 当天写作量（热力点只有颜色，数字在这里）。 */
function cellTitle(date: string): string {
  const parts = [date]
  const d = dailyMap.value.get(date)
  /*
   * 【第十二轮】默认标题（日期串）不再回显成「日记：2026-11-04」——
   * 格子的坐标已经写在第一行，悬停提示里再重复一遍是同一份冗余。
   */
  parts.push(d ? `日记：${labelMap.value.get(date) ?? '已创建'}` : '无日记（点击新建）')
  const s = statMap.value.get(date)
  if (s && s.wordsAdded > 0) parts.push(`写作 ${s.wordsAdded} 字`)
  return parts.join(' · ')
}

/**
 * 格子的**读屏标签**：视觉上格子里只有一个日号，读屏用户拿不到"几月""星期几"。
 *
 * 与 `title`（鼠标悬停用）分开：悬停提示可以省，读屏标签必须自足 ——
 * 一个孤零零的「4」在一组 42 个按钮里无从定位。
 */
function cellAria(date: string, index: number): string {
  const mm = Number(date.slice(5, 7))
  const dd = Number(date.slice(8, 10))
  const wd = ['一', '二', '三', '四', '五', '六', '日'][index % 7]
  const parts = [`${mm}月${dd}日，星期${wd}`]
  const d = dailyMap.value.get(date)
  if (d) parts.push(labelMap.value.get(date) ? `有日记：${labelMap.value.get(date)}` : '有日记')
  const s = statMap.value.get(date)
  if (s && s.wordsAdded > 0) parts.push(`写作 ${s.wordsAdded} 字`)
  return parts.join('，')
}

/**
 * 方向键在月网格里移动焦点（Apple 日历 / Google 日历 / Notion Calendar 同款）。
 *
 * 42 个 `<button>` 天然可 Tab，但逐格 Tab 过一个月的成本是 42 次按键 ——
 * 专业日历一律给箭头键。这里**不跨月翻页**：翻月是一次数据请求，焦点会
 * 落在被重建的 DOM 上而丢失；跨月交给标题行的 ‹ › 。
 */
const gridEl = ref<HTMLElement | null>(null)

function onGridKeydown(e: KeyboardEvent): void {
  const key = e.key
  if (key !== 'ArrowLeft' && key !== 'ArrowRight' && key !== 'ArrowUp' && key !== 'ArrowDown'
    && key !== 'Home' && key !== 'End') return
  const cur = (e.target as HTMLElement | null)?.closest('.cal-cell') as HTMLElement | null
  const grid = gridEl.value
  if (!cur || !grid) return
  const all = Array.from(grid.querySelectorAll<HTMLElement>('.cal-cell'))
  const i = all.indexOf(cur)
  if (i < 0) return
  const rowStart = i - (i % 7)
  let next = i
  if (key === 'ArrowLeft') next = i - 1
  else if (key === 'ArrowRight') next = i + 1
  else if (key === 'ArrowUp') next = i - 7
  else if (key === 'ArrowDown') next = i + 7
  else if (key === 'Home') next = rowStart
  else next = rowStart + 6
  if (next < 0 || next >= all.length) return
  e.preventDefault()
  all[next].focus()
}

/** 回到本月（`今天` 按钮）：已经是本月时也重拉一次，行为可预期。 */
function goToday(): void {
  const t = monthOf(new Date())
  if (t === ym.value) {
    void load()
    return
  }
  ym.value = t
  void load()
}

/**
 * 点某天：打开（必要时创建）该天的每日笔记（5.15.4 / 5.8.4）。
 *
 * 【第四十四轮】打开之前**先把第二栏切到「每日笔记」上下文**。
 *
 * 用户实测："点日历上的日期 → 自动创建/打开那篇 → 然后第二栏变为全部笔记"。
 * 一句"第二栏变为全部笔记"就是 bug：第三栏明明是一篇**每日笔记**，第二栏却停在
 * 全部笔记、第一栏高亮也在全部笔记上 —— 三处说三件事。
 *
 * 顺序不可颠倒：POST 先完成（库里已有当天这篇），再让列表切上下文并重查，
 * 这样它一出现就在列表里；反过来会先查到一个"还没有今天"的列表。
 * 与侧栏「每日笔记」入口（AppShell 的 `case 'today'`）逐字同一条路径。
 */
async function openDay(date: string): Promise<void> {
  try {
    const r = await api.post<{ uid: string; content?: string }>(`/api/daily-notes/${date}`)
    if (r?.uid) {
      // 日历视图是路由视图，拿不到列表实例 → 走既有的事件惯例（见 AppShell）。
      window.dispatchEvent(new CustomEvent('gnote:daily-list'))
      // 空页直接进编辑态（与侧边栏「每日笔记」同一口径，见 state/daily.ts）。
      void router.push(dailyNoteTarget(r.uid, r.content))
    }
  } catch (e) {
    pushToast(e instanceof ApiRequestError ? e.message || '打开每日笔记失败' : '打开每日笔记失败', 'error')
  }
}

/** 空状态的主操作：打开今天的每日笔记（当月一篇都没有时）。 */
async function createToday(): Promise<void> {
  await openDay(todayStr.value)
}
</script>

<template>
  <component :is="rootTag" class="cal" aria-label="日历视图">
    <!--
      标题行（第七十五轮）：月份标题 + 一行统计 / 右侧「今天」+ 翻月箭头。
      行业口径（Apple 日历、Notion Calendar、Google 日历）都是"标题在左、
      导航在右、今天按钮紧贴箭头"；旧实现把 ‹ 月份 › 摆在正中，两侧没有
      "回到今天"的出口 —— 翻了三个月之后想回来只能一格一格翻。
    -->
    <header class="cal-head">
      <div class="cal-title-wrap">
        <!--
          月份标题 = **一个按钮**（第七十六轮）。
          旧实现是一个静态 `<h1>`，全屏唯一的"年月"信息不可交互 —— 用户想跳
          2021 年只能按 59 次箭头。Apple 日历 / Google 日历 / Notion Calendar
          的标题都是可点的：点开是年月选择，这是日历的**导航主干**而不是彩蛋。
          `<h1>` 保留在外层（地标与标题层级不变），按钮只承担交互。
        -->
        <h1 class="cal-h1">
          <button
            ref="titleBtn"
            class="cal-h1-btn"
            type="button"
            :aria-expanded="picker"
            aria-haspopup="dialog"
            :aria-label="`当前 ${monthLabel}，点击选择月份与年份`"
            @click="openPicker"
          >
            <span class="cal-h1-text">{{ monthLabel }}</span>
            <ChevronDown class="cal-h1-caret" :size="16" aria-hidden="true" />
          </button>
        </h1>
        <p class="cal-sub">
          <!--
            【第十二轮】加载中也走一句话。
            原来直接渲染 `monthStats`（首帧是空的）⇒ 翻月那一瞬间副标题会先断言
            「本月还没有日记」，两百毫秒后再改成真实数字。日历是"一眼看结论"的
            视图，先说错再改口比空白更糟。
          -->
          <template v-if="loading">正在加载本月数据…</template>
          <template v-else>
            每日笔记月历 ·
            <template v-if="monthStats.days > 0">
              本月 {{ monthStats.days }} 天有日记<template v-if="monthStats.words > 0">，共 {{ monthStats.words }} 字</template>
            </template>
            <template v-else>本月还没有日记，点任意一天即可新建</template>
          </template>
        </p>
      </div>
      <div class="cal-nav-group">
        <button type="button" class="cal-today" title="回到本月" @click="goToday">今天</button>
        <div class="cal-arrows" role="group" aria-label="翻月">
          <button type="button" class="cal-nav" aria-label="上个月" @click="shiftMonth(-1)">
            <ChevronLeft :size="16" aria-hidden="true" />
          </button>
          <button type="button" class="cal-nav" aria-label="下个月" @click="shiftMonth(1)">
            <ChevronRight :size="16" aria-hidden="true" />
          </button>
        </div>
      </div>

      <!--
        年月选择（第七十六轮）：两级网格。
        一级点月份（同年跳转 1 次点击）；点中间年份进二级网格（任意年份 2 次点击）。
        浮层是 fixed，日历网格不会因它展开而位移 —— 「今天」与箭头仍在原处。
      -->
      <PanelPopover
        :open="picker"
        :anchor="titleAnchor"
        :min-width="264"
        :max-width="288"
        label="选择月份与年份"
        @close="picker = false"
      >
        <div class="cal-pick">
          <div class="cal-pick-head">
            <button
              class="cal-pick-nav"
              type="button"
              :aria-label="pickerStep === 'month' ? '上一年' : '向前 12 年'"
              @click="stepYear(-1)"
            >
              <ChevronLeft :size="14" aria-hidden="true" />
            </button>
            <button
              class="cal-pick-title"
              type="button"
              :aria-expanded="pickerStep === 'year'"
              :title="pickerStep === 'month' ? '选择年份' : '回到月份'"
              @click="pickerStep = pickerStep === 'month' ? 'year' : 'month'"
            >
              {{
                pickerStep === 'month'
                  ? `${pickerYear}年`
                  : `${yearBase}–${yearBase + YEARS_PER_PAGE - 1}`
              }}
            </button>
            <button
              class="cal-pick-nav"
              type="button"
              :aria-label="pickerStep === 'month' ? '下一年' : '向后 12 年'"
              @click="stepYear(1)"
            >
              <ChevronRight :size="14" aria-hidden="true" />
            </button>
          </div>

          <div v-if="pickerStep === 'month'" class="cal-pick-grid">
            <button
              v-for="m in 12"
              :key="m"
              class="cal-pick-cell"
              :class="{ on: pickerYear === ymYear && m === ymMonth }"
              type="button"
              :aria-current="pickerYear === ymYear && m === ymMonth ? 'true' : undefined"
              @click="chooseMonth(m)"
            >
              {{ m }}月
            </button>
          </div>
          <div v-else class="cal-pick-grid cal-pick-years">
            <button
              v-for="y in yearPage"
              :key="y"
              class="cal-pick-cell"
              :class="{ on: y === ymYear }"
              type="button"
              :aria-current="y === ymYear ? 'true' : undefined"
              @click="chooseYear(y)"
            >
              {{ y }}
            </button>
          </div>

          <p class="cal-pick-hint">
            {{
              pickerStep === 'month'
                ? '点中间的年份可跳到任意年份'
                : '选一个年份，再选月份'
            }}
          </p>
        </div>
      </PanelPopover>
    </header>

    <p v-if="errorText" class="cal-error" role="alert">{{ errorText }}</p>

    <div class="cal-body">
      <p v-if="loading" class="cal-loading">加载中…</p>
      <template v-else>
        <!--
          【第十二轮 · 语义修正】网格用 `role="group"`，不再冒充 `role="grid"`。
          原来给容器 `role="grid"`、星期头 `role="columnheader"`、格子
          `role="gridcell"`，但 DOM 里没有 `role="row"` —— ARIA grid 必须有行，
          缺行时读屏要么把 42 格读成一整行，要么直接忽略这个 grid。
          补行需要把 42 格按周包进 `display: contents` 的 row 里，而那会让
          `:nth-child(7n)` 这类"去掉最右列分隔线"的规则全部失效（每行只剩 7 个子项）。
          这里的每个格子本来就是**一个完整可点的日期按钮**（aria-label 里有
          日期 + 是否有日记 + 写作量），用 group 包一组按钮是合法且读屏准确的形状。
          键盘另有方向键导航（见 onGridKeydown），不需要 grid 语义去提供。
        -->
        <div
          ref="gridEl"
          class="cal-grid"
          role="group"
          aria-label="月视图"
          @keydown="onGridKeydown"
        >
          <div v-for="w in WEEKDAYS" :key="w" class="cal-wd" aria-hidden="true">{{ w }}</div>
          <!--
            格子（第七十五轮重排）：
              · 「今天」由整格描边改为**日期数字上的实心圆点** —— 描边与"有日记"
                的悬停描边撞色，而日历里"哪天是今天"必须一眼可辨（Apple 日历同款）；
              · 写作量由**整格底色**改为日期右侧的**小圆点**（4 档强调色透明度）。
                整格染色的问题是：有日记的格子同时还压着标题文字，底色一深文字
                就糊；而热图（GitHub / Obsidian）本来就是"颜色即数值"，数值放在
                `title` 与 aria-label 里（见 cellTitle）。
          -->
          <button
            v-for="(c, i) in cells"
            :key="c.date"
            type="button"
            class="cal-cell"
            :class="{ out: !c.inMonth, today: c.date === todayStr }"
            :aria-label="cellAria(c.date, i)"
            :title="cellTitle(c.date)"
            @click="openDay(c.date)"
          >
            <span class="cal-dayrow">
              <span class="cal-day">{{ Number(c.date.slice(8)) }}</span>
              <!--
                有日记 = 一个右上角圆点（存在性），颜色深浅 = 当天写作量。
                新建的空白日记字数为 0，也要有最浅的一档，否则「有」与「无」
                在格子里完全一样。
              -->
              <span
                v-if="dailyMap.has(c.date)"
                class="cal-heat"
                :class="'heat-' + Math.max(1, heatLevel(c.date))"
                aria-hidden="true"
              />
            </span>
            <!-- 只有用户改过的标题才显示；默认的日期串标题不再重复画一遍。 -->
            <span v-if="labelMap.get(c.date)" class="cal-title" :title="labelMap.get(c.date)">
              <span class="cal-title-txt">{{ labelMap.get(c.date) }}</span>
            </span>
          </button>
        </div>

        <!-- 4.10 空状态：当月无每日笔记 → "打开今天的每日笔记"按钮。 -->
        <div v-if="!monthHasDaily" class="cal-empty">
          <p class="cal-empty-t">当月还没有每日笔记</p>
          <button type="button" class="cal-primary" @click="createToday()">打开今天的每日笔记</button>
        </div>
        <p v-else class="cal-hint">点日期打开当日笔记 · 圆点越深写得越多 · 点年月可跳转</p>
      </template>
    </div>
  </component>
</template>

<style scoped>
.cal {
  /*
   * 日历网格线（第七十六轮）。
   *
   * 单独一个变量而不是直接用 `--c-border`：日历的内部分隔线要**比正文描边淡
   * 一档**。用同一档颜色时，42 条线会与卡片边框抢注意力，网格看起来像一组
   * 独立控件；淡一档之后它是"背景结构"，日期数字与标题才是前景。
   */
  --cal-line: color-mix(in srgb, var(--c-border) 62%, transparent);
  display: flex;
  flex-direction: column;
  min-height: 0;
  height: 100%;
  overflow: hidden;
}

/* 标题行：与任务视图的 `.tv-head` 同一档内边距（12/16），两个视图切换时不变形。 */
.cal-head {
  display: flex;
  align-items: center;
  gap: var(--sp-3);
  /* 【第十轮】12/16 → 16/20：日历是"一屏一张表"的视图，标题行要撑得住
     下面 42 个格子；Google 日历 / Notion Calendar 的页头都是 20–24px 内边距。 */
  padding: var(--sp-4) var(--sp-4) var(--sp-3);
  border-bottom: 1px solid var(--c-border);
}
.cal-title-wrap {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}
/*
 * 月份标题（第七十六轮：由静态文字改为可点按钮）。
 *
 * 按钮只包住"年月 + 箭头"，而不是整行 —— 标题行右侧是"今天 / 翻月"，
 * 让一个 100% 宽的按钮铺在下面会把它们的点击区抢走（透明层拦截）。
 * 悬停给一个浅底，表达"这里能点"，不做下划线（下划线在这里读作链接）。
 */
.cal-h1 {
  margin: 0;
  /* 【第十轮】18 → 24px。月份是整页唯一的主标题，18px 与格子里的日期
     只差一档，主次读不出来；行业口径 Apple 日历 26 / Google 22 /
     Notion Calendar 28，取阶梯里的 24。 */
  font-size: var(--fs-24);
  font-weight: 600;
  letter-spacing: -0.01em;
  color: var(--c-text);
  line-height: 1.3;
  font-variant-numeric: tabular-nums;
}
.cal-h1-btn {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  margin: 0 0 0 -6px;
  padding: 2px 6px;
  border: 0;
  border-radius: var(--radius-xs);
  background: transparent;
  color: inherit;
  font: inherit;
  font-variant-numeric: tabular-nums;
  cursor: pointer;
  transition: background-color var(--dur-fast, 120ms) var(--ease-standard, ease);
}
.cal-h1-btn:hover {
  background: var(--c-hover);
}
.cal-h1-caret {
  color: var(--c-muted);
  /* 【第十二轮】140ms 是硬编码，与全站 --dur-fast(120ms) 差一拍；同一屏里的
     两枚过渡不同步，翻月时箭头会"晚一点"归位。 */
  transition:
    transform var(--dur-fast, 120ms) var(--ease-standard, ease),
    color var(--dur-fast, 120ms) var(--ease-standard, ease);
}
.cal-h1-btn[aria-expanded='true'] .cal-h1-caret {
  color: var(--c-accent);
  transform: rotate(180deg);
}

/* ── 年月选择浮层（第七十六轮）───────────────────────────────────────── */
.cal-pick {
  display: flex;
  flex-direction: column;
  gap: var(--sp-2);
}
.cal-pick-head {
  display: flex;
  align-items: center;
  gap: 2px;
}
.cal-pick-nav {
  flex: none;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 26px;
  height: 26px;
  border: 0;
  border-radius: var(--radius-xs);
  background: transparent;
  color: var(--c-muted);
  cursor: pointer;
}
.cal-pick-nav:hover {
  background: var(--c-hover);
  color: var(--c-accent);
}
/* 中间那枚是"年份"入口：它看起来像标题，但可点（Apple 日历同款）。 */
.cal-pick-title {
  flex: 1 1 auto;
  min-width: 0;
  height: 26px;
  border: 0;
  border-radius: var(--radius-xs);
  background: transparent;
  color: var(--c-text);
  font-size: var(--fs-14);
  font-weight: 600;
  font-variant-numeric: tabular-nums;
  cursor: pointer;
}
.cal-pick-title:hover {
  background: var(--c-hover);
  color: var(--c-accent);
}
.cal-pick-grid {
  display: grid;
  grid-template-columns: repeat(3, 1fr);
  gap: 2px;
}
/* 年份是四位数字，4 列更紧凑；月份带「月」字，3 列才不至于挤成两行。 */
.cal-pick-years {
  grid-template-columns: repeat(4, 1fr);
}
.cal-pick-cell {
  /* 第十轮：30 → 34px，年月格子在触屏上更接近 36px 的可点高度。 */
  min-height: 34px;
  padding: 0;
  border: 0;
  border-radius: var(--radius-xs);
  background: transparent;
  color: var(--c-text);
  font-size: var(--fs-12);
  font-variant-numeric: tabular-nums;
  cursor: pointer;
}
.cal-pick-cell:hover {
  background: var(--c-hover);
}
/* 当前显示的月份/年份：实底强调，与日历里的"今天"同一套强调语义。 */
.cal-pick-cell.on {
  background: var(--c-selected-soft);
  color: var(--c-accent);
  /* 【第十四轮】激活态不靠字重（P313/P314 同一纪律）：字重变化会让 7 列网格
     的每个格子重新量宽 ⇒ 选择器整条真重排。 */
}
.cal-pick-hint {
  margin: 0;
  padding-top: 2px;
  border-top: 1px solid color-mix(in srgb, var(--c-border) 60%, transparent);
  font-size: var(--fs-12);
  line-height: 1.5;
  color: var(--c-muted);
}
.cal-nav-group {
  margin-left: auto;
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  flex: 0 0 auto;
}
/* 「今天」：次级按钮形态（不是主操作），高度与右边的箭头组一致。 */
.cal-today {
  min-height: 30px;
  padding: 0 var(--sp-3);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-xs);
  background: var(--c-surface);
  color: var(--c-text);
  font-size: var(--fs-12);
  font-weight: 600;
  cursor: pointer;
  transition:
    border-color var(--dur-fast, 120ms) var(--ease-standard, ease),
    color var(--dur-fast, 120ms) var(--ease-standard, ease);
}
.cal-today:hover {
  border-color: var(--c-accent);
  color: var(--c-accent);
}
/* 翻月箭头：连体分段（与版本历史的单栏/双栏、任务的状态筛选同一套语言）。 */
.cal-arrows {
  display: inline-flex;
  border: 1px solid var(--c-border);
  border-radius: var(--radius-xs);
  overflow: hidden;
}
.cal-nav {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 30px;
  height: 30px;
  border: 0;
  background: transparent;
  color: var(--c-text);
  cursor: pointer;
  transition:
    background-color var(--dur-fast, 120ms) var(--ease-standard, ease),
    color var(--dur-fast, 120ms) var(--ease-standard, ease);
}
.cal-nav + .cal-nav {
  border-left: 1px solid var(--c-border);
}
.cal-nav:hover {
  background: var(--c-hover);
  color: var(--c-accent);
}
.cal-sub {
  margin: 0;
  font-size: var(--fs-12);
  color: var(--c-muted);
  font-variant-numeric: tabular-nums;
}

/*
 * 网格区（第七十六轮：让网格吃掉剩余高度）。
 *
 * 视口 1000px 高、格子上限 72px 时网格只占上半屏，下面一片空白 —— 而日历是
 * **一屏一张表**的视图，专业日历（Google / Apple / Outlook）的格子永远铺满可用
 * 高度，行高随窗口变化。故这里是 flex 列 + 网格 `flex: 1 1 auto`，
 * 行高由 `minmax(72px, 1fr)` 均分：小窗时 72px 起（超出滚动），大窗时自然长高。
 */
.cal-body {
  flex: 1 1 auto;
  min-height: 0;
  overflow-y: auto;
  display: flex;
  flex-direction: column;
  gap: var(--sp-3);
  padding: var(--sp-3) var(--sp-4) var(--sp-4);
}
.cal-error {
  margin: var(--sp-2) var(--sp-4) 0;
  color: var(--c-danger);
  font-size: var(--fs-14);
}
.cal-loading {
  margin: 0;
  color: var(--c-muted);
  font-size: var(--fs-14);
}

/*
 * 月网格（第七十六轮重做）：**一个连续网格**，不是 42 张卡片。
 *
 * 上一版每格都带 1px 描边 + 8px 圆角 —— 42 个圆角方块铺满屏幕，读起来是
 * "卡片网格"而不是"日历"。行业口径（Apple 日历 / Google 日历 / Outlook /
 * Notion Calendar）没有一家给日期格子加圆角：整月是**一张有内部分隔线的表**，
 * 靠线分隔而不是靠间隙。
 *
 * 实现：容器画外框 + 圆角 + `overflow: hidden`（圆角裁掉内部线的端头），
 * 格子只画右/下两条内线，最后一行与最右列各自去掉多余的那条。
 * `grid-auto-rows: minmax(72px, 1fr)`：行等高且随可用高度伸展，与专业日历一致
 * （各行高度不同会让"这个月有几周"变成视觉上的随机）。
 */
.cal-grid {
  display: grid;
  grid-template-columns: repeat(7, minmax(0, 1fr));
  grid-auto-rows: minmax(72px, 1fr);
  gap: 0;
  flex: 1 1 auto;
  min-height: 0;
  border: 1px solid var(--cal-line);
  border-radius: var(--radius-md);
  overflow: hidden;
  background: var(--c-surface);
}
.cal-wd {
  display: flex;
  align-items: center;
  justify-content: center;
  /*
   * 【第十一轮 · 对标】星期栏头 = **淡字 + 一条发丝线**，不加整条底色。
   * Apple 日历 / Google 日历 / Notion Calendar 月视图的星期栏都是透明的；
   * 上一版压了 72% 的 surface-2，与「今天淡底」「周末淡底」「hover 底」
   * 叠在一起，同一张表里出现四五档灰 —— 网格读起来发脏，是「整齐但丑」
   * 的主要来源。
   */
  min-height: 30px;
  padding: 6px 0;
  border-bottom: 1px solid var(--cal-line);
  background: transparent;
  font-size: var(--fs-12);
  font-weight: 600;
  letter-spacing: 0.08em;
  color: var(--c-muted);
}
/*
 * 格子：**无圆角、无独立外框**，只有右/下两条内部分隔线。
 *
 * 线的颜色比正文描边淡一档（`--cal-line`）：日历里"一格"的边界是**辅助信息**，
 * 抢到与卡片边框同级就会把 42 个格子读成 42 个按钮。
 */
.cal-cell {
  position: relative;
  display: flex;
  flex-direction: column;
  gap: 3px;
  align-items: flex-start;
  /* 第十一轮：6/6/4 → 7/7/5，去掉整格底色后靠留白建立层次。 */
  padding: 7px 7px 5px;
  border-right: 1px solid var(--cal-line);
  border-bottom: 1px solid var(--cal-line);
  border-radius: 0;
  background: transparent;
  color: var(--c-text);
  /*
   * 【第十二轮】`<button>` 不继承页面字体。不写这条时，日历的日号与标题
   * 用系统 UI 字体渲染，而正文用编辑器字体 —— 同一屏两套字形，专业日历
   * （Apple / Google / Notion Calendar）不会出现这种割裂。
   */
  font-family: inherit;
  cursor: pointer;
  text-align: left;
  overflow: hidden;
  transition: background-color var(--dur-fast, 120ms) var(--ease-standard, ease);
}
/* 最右列（7n）与最后一行：去掉贴外框的那条重复线。 */
.cal-cell:nth-child(7n) {
  border-right: 0;
}
.cal-cell:nth-last-child(-n + 7) {
  border-bottom: 0;
}
.cal-cell:hover {
  background: var(--c-hover);
}
/*
 * 【第十二轮】键盘焦点环。
 *
 * 网格里 42 个格子现在支持方向键移动，**没有焦点环的键盘导航等于没有导航**
 * —— 用户按了 → 但看不出焦点落在哪一格。`outline-offset: -2px` 把环画在
 * 格子内侧：格子是 `overflow: hidden` 的，正向偏移会被邻居裁掉一半。
 */
.cal-cell:focus-visible {
  outline: 2px solid var(--c-accent);
  outline-offset: -2px;
  /* 抬高到相邻格的分隔线之上，环的四条边才完整。 */
  z-index: 1;
}
/*
 * 【第十一轮 · 对标】"今天"只靠**日期数字上的实心反白圆**表达（见下方
 * `.cal-cell.today .cal-day`）。Apple 日历 / Google 日历 / Notion Calendar
 * 月视图都不给今天整格铺底；上一版 6% 的整格淡底叠加周末 55% 灰底、
 * 星期栏头 72% 灰底与 hover 底，同一张表出现四五档灰。数字圆点 +
 * hover 反馈足够，且形状通道在色觉障碍下依然成立。
 */
/*
 * 非本月的补齐格：**只淡化日期文字与标题**，不整格降透明度。
 * 整格 `opacity: .4` 会把分隔线一起淡掉，外框在月初/月末处"断掉"。
 */
.cal-cell.out .cal-day {
  color: var(--c-muted);
  opacity: 0.6;
}
.cal-cell.out .cal-title {
  opacity: 0.65;
}
/*
 * 周末列**不染色**，且 `weekend` class 已在【第十二轮】随模板一并删除。
 *
 * 它此前只被 `:class="{ weekend: i % 7 >= 5 }"` 生产、却没有任何样式规则
 * 消费（上一轮去掉整列灰底时删了规则、留下了 class），而注释还写着"辅助
 * 技术与既有判据依赖它"—— 实测两个 acc 脚本都只查 `.cal-cell` / `.cal-cell.today`，
 * 没有任何判据依赖它。留着就是一个每年都要重新评估"这玩意儿有用吗"的死物。
 * 专业日历靠网格线与周次读「这一周在哪结束」，不靠大面积色块。
 */
.cal-dayrow {
  display: flex;
  align-items: center;
  gap: var(--sp-1);
  width: 100%;
  /* 给右上角的热力点让出位置，日期数字不会被它压住。 */
  padding-right: 12px;
}
.cal-day {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  /* 【第十轮】22 → 24px、12 → 14px。日期是格子里的主读数，12px 在
     一张铺满屏幕的表里太轻；行业（Apple / Google / Notion Calendar）
     的日期数字是 13–15px。 */
  min-width: 24px;
  height: 24px;
  padding: 0 4px;
  border-radius: 999px;
  font-size: var(--fs-14);
  font-weight: 600;
  font-variant-numeric: tabular-nums;
}
/* 「今天」= 日期数字上的实心圆点（不是整格描边：描边会与悬停态撞色）。 */
.cal-cell.today .cal-day {
  background: var(--c-accent);
  color: var(--c-on-accent);
}
/*
 * 存在性 + 写作量圆点（第七十六轮挪到格子**右上角**；第十一轮改为
 * 「有日记就画、深浅表示写了多少」）。
 *
 * 原来是紧挨日期数字的同行小点 —— 今天那格的日期本身已经是强调色实心圆，
 * 右边再挂一个强调色小点，视觉上是"两个蓝点并排"，读不出哪个是"今天"。
 * 分到另一个角之后，"今天"（左上数字）与"写了多少"（右上圆点）各占一个位置。
 * 第十一轮起，字数 0 的空白日记也画最浅一档（heat-1）：否则「有日记」
 * 与「没日记」在格子里完全没有区别。
 */
.cal-heat {
  position: absolute;
  top: 6px;
  right: 7px;
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: var(--c-accent);
}
.cal-heat.heat-1 { opacity: 0.28; }
.cal-heat.heat-2 { opacity: 0.5; }
.cal-heat.heat-3 { opacity: 0.74; }
.cal-heat.heat-4 { opacity: 1; }

/*
 * 【第十一轮】只在**用户改过标题**时显示的一行紧凑标题。
 *
 * 上一版把每日笔记的默认标题（`YYYY-MM-DD`）套成带左竖条与浅底的「事件条」，
 * 于是几乎每个有日记的格子里都横着一条年月日 —— 那是把格子的坐标又写了
 * 一遍，专业日历不会这么做（详见 script 里的 isDateLikeTitle）。
 * 现在改成「小圆点 + 单行省略标题」，无底色、无边框，与日期数字同属前景
 * 文字层；存在性与写作量交给右上角热力点。
 */
.cal-title {
  display: flex;
  align-items: center;
  gap: 5px;
  width: 100%;
  max-width: 100%;
  min-width: 0;
  font-size: var(--fs-12);
  line-height: 1.5;
  color: var(--c-text);
}
.cal-title::before {
  content: '';
  flex: 0 0 auto;
  width: 5px;
  height: 5px;
  border-radius: 50%;
  background: var(--c-accent);
}
.cal-title-txt {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/*
 * 空态（第七十六轮：由"垂直居中大空块"改为**一行**）。
 *
 * 原来它是一块上下各 `--sp-6` 内边距 + 竖排居中，把网格挤下去、下方留一大片白
 * —— 而日历的主体是**网格**，空态只是网格下方的一句说明 + 一个入口。行业口径
 * （Google 日历 / Apple 日历）空月份里根本不提示，格子照常铺满；我们要保留
 * 说明（4.10 空状态要求），但压成一行。
 *
 * `flex-grow: 0` 必须写，而且**光写在这里还不够**：AppShell 有一组
 * `.shell-main :deep(.cal-empty) { flex: 1 1 auto }`（特异性更高），本轮已把它从
 * 那一组里移除 —— 两处同时成立，这条才是最终生效的那个。
 */
.cal-empty {
  flex-grow: 0;
  flex-shrink: 0;
  flex-basis: auto;
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: center;
  gap: var(--sp-2) var(--sp-3);
  padding: var(--sp-1) 0 0;
  color: var(--c-muted);
  font-size: var(--fs-14);
}
.cal-empty-t {
  margin: 0;
  color: var(--c-muted);
}
.cal-primary {
  min-height: var(--tap-min);
  padding: 0 var(--sp-4);
  border: 0;
  border-radius: var(--radius-sm);
  background: var(--c-accent);
  color: var(--c-on-accent);
  font-size: var(--fs-14);
  cursor: pointer;
}
.cal-hint {
  margin: var(--sp-3) 0 0;
  font-size: var(--fs-12);
  color: var(--c-muted);
}

</style>
