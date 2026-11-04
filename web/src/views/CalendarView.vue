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

function shiftMonth(delta: number): void {
  const [y, m] = ym.value.split('-').map(Number)
  const d = new Date(y, m - 1 + delta, 1)
  ym.value = monthOf(d)
  void load()
}

/** 当月 [起, 止) 的日期串（按**浏览器本地时区**，5.8.1：前端渲染按本地时区）。 */
function monthRange(ymStr: string): { from: string; to: string; days: string[] } {
  const [y, m] = ymStr.split('-').map(Number)
  const first = new Date(y, m - 1, 1)
  const next = new Date(y, m, 1)
  const to = `${next.getFullYear()}-${String(next.getMonth() + 1).padStart(2, '0')}-${String(next.getDate()).padStart(2, '0')}`
  const days: string[] = []
  for (let d = new Date(first); d < next; d.setDate(d.getDate() + 1)) {
    days.push(`${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`)
  }
  const from = `${first.getFullYear()}-${String(first.getMonth() + 1).padStart(2, '0')}-01`
  return { from, to, days }
}

async function load(): Promise<void> {
  loading.value = true
  errorText.value = ''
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

const todayStr = computed(() => {
  const d = new Date()
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`
})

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

/** 热力档位（0–4）：按当月最大 wordsAdded 归一。 */
function heatLevel(date: string): number {
  const s = statMap.value.get(date)
  if (!s || s.wordsAdded <= 0) return 0
  let max = 1
  for (const v of statMap.value.values()) max = Math.max(max, v.wordsAdded)
  const r = s.wordsAdded / max
  if (r > 0.75) return 4
  if (r > 0.5) return 3
  if (r > 0.25) return 2
  return 1
}

/** 格子的悬停说明：日期 + 有无日记 + 当天写作量（热力点只有颜色，数字在这里）。 */
function cellTitle(date: string): string {
  const parts = [date]
  const d = dailyMap.value.get(date)
  parts.push(d ? `日记：${d.title || '（无标题）'}` : '无日记（点击新建）')
  const s = statMap.value.get(date)
  if (s && s.wordsAdded > 0) parts.push(`写作 ${s.wordsAdded} 字`)
  return parts.join(' · ')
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
          每日笔记月历 ·
          <template v-if="monthStats.days > 0">
            本月 {{ monthStats.days }} 天有日记<template v-if="monthStats.words > 0">，共 {{ monthStats.words }} 字</template>
          </template>
          <template v-else>本月还没有日记，点任意一天即可新建</template>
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
        <div class="cal-grid" role="grid" aria-label="月视图">
          <div v-for="w in WEEKDAYS" :key="w" class="cal-wd" role="columnheader">{{ w }}</div>
          <!--
            格子（第七十五轮重排）：
              · 「今天」由整格描边改为**日期数字上的实心圆点** —— 描边与"有日记"
                的悬停描边撞色，而日历里"哪天是今天"必须一眼可辨（Apple 日历同款）；
              · 写作量由**整格底色**改为日期右侧的**小圆点**（4 档强调色透明度）。
                整格染色的问题是：有日记的格子同时还压着标题文字，底色一深文字
                就糊；而热图（GitHub / Obsidian）本来就是"颜色即数值"，数值放在
                `title` 里（见 cellTitle）。
              · 周末两列底色略深一档，帮助扫读"这一周到哪结束"。
          -->
          <button
            v-for="(c, i) in cells"
            :key="c.date"
            type="button"
            class="cal-cell"
            :class="[
              {
                out: !c.inMonth,
                today: c.date === todayStr,
                weekend: i % 7 >= 5,
                has: dailyMap.has(c.date),
              },
            ]"
            role="gridcell"
            :aria-label="`${c.date}${dailyMap.has(c.date) ? '，有每日笔记' : ''}`"
            :title="cellTitle(c.date)"
            @click="openDay(c.date)"
          >
            <span class="cal-dayrow">
              <span class="cal-day">{{ Number(c.date.slice(8)) }}</span>
              <span
                v-if="heatLevel(c.date) > 0"
                class="cal-heat"
                :class="'heat-' + heatLevel(c.date)"
                aria-hidden="true"
              />
            </span>
            <span v-if="dailyMap.has(c.date)" class="cal-title">{{
              dailyMap.get(c.date)!.title || '（无标题）'
            }}</span>
          </button>
        </div>

        <!-- 4.10 空状态：当月无每日笔记 → "打开今天的每日笔记"按钮。 -->
        <div v-if="!monthHasDaily" class="cal-empty">
          <p class="cal-empty-t">当月还没有每日笔记</p>
          <button type="button" class="cal-primary" @click="createToday()">打开今天的每日笔记</button>
        </div>
        <p v-else class="cal-hint">
          点击任意日期：打开或新建当天的每日笔记 · 右上角小圆点 = 当天写作量（越深写得越多） · 点标题可跳月份/年份
        </p>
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
  padding: var(--sp-3) var(--sp-4);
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
  font-size: var(--fs-18);
  font-weight: 600;
  color: var(--c-text);
  line-height: 1.3;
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
  transition: background-color 120ms ease;
}
.cal-h1-btn:hover {
  background: var(--c-hover);
}
.cal-h1-caret {
  color: var(--c-muted);
  transition: transform 140ms ease, color 140ms ease;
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
  min-height: 30px;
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
  font-weight: 600;
}
.cal-pick-hint {
  margin: 0;
  padding-top: 2px;
  border-top: 1px solid color-mix(in srgb, var(--c-border) 60%, transparent);
  font-size: 11px;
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
  transition: border-color 120ms ease, color 120ms ease;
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
  transition: background-color 120ms ease, color 120ms ease;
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
  padding: 6px 0;
  border-bottom: 1px solid var(--cal-line);
  background: color-mix(in srgb, var(--c-surface-2) 55%, transparent);
  font-size: 11px;
  font-weight: 600;
  letter-spacing: 0.02em;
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
  gap: 2px;
  align-items: flex-start;
  padding: var(--sp-1) 6px;
  border-right: 1px solid var(--cal-line);
  border-bottom: 1px solid var(--cal-line);
  border-radius: 0;
  background: transparent;
  color: var(--c-text);
  cursor: pointer;
  text-align: left;
  overflow: hidden;
  transition: background-color 120ms ease;
}
/* 最右列（7n）与最后一行：去掉贴外框的那条重复线。 */
.cal-cell:nth-child(7n) {
  border-right: 0;
}
.cal-cell:nth-last-child(-n + 7) {
  border-bottom: 0;
}
.cal-cell:hover {
  background: color-mix(in srgb, var(--c-accent) 7%, var(--c-surface));
}
/*
 * 非本月的补齐格：**只淡化日期文字**，不整格降透明度。
 * 整格 `opacity: .4` 会把分隔线一起淡掉，于是外框在月初/月末处"断掉"。
 */
.cal-cell.out .cal-day,
.cal-cell.out .cal-title {
  color: var(--c-muted);
  opacity: 0.6;
}
/* 周末：一档淡底（Google 日历 / Notion Calendar 同款）。
 * 40% 在浅色主题下几乎看不出分区，抬到 55% —— 它只承担"这一周在哪结束"。 */
.cal-cell.weekend {
  background: color-mix(in srgb, var(--c-surface-2) 55%, transparent);
}
.cal-cell.out.weekend {
  background: transparent;
}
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
  min-width: 22px;
  height: 22px;
  padding: 0 4px;
  border-radius: 999px;
  font-size: var(--fs-12);
  font-weight: 600;
  font-variant-numeric: tabular-nums;
}
/* 「今天」= 日期数字上的实心圆点（不是整格描边：描边会与悬停态撞色）。 */
.cal-cell.today .cal-day {
  background: var(--c-accent);
  color: var(--c-on-accent);
}
/*
 * 写作量圆点（第七十六轮：挪到格子**右上角**）。
 *
 * 原来是紧挨日期数字的同行小点 —— 今天那格的日期本身已经是强调色实心圆，
 * 右边再挂一个强调色小点，视觉上是"两个蓝点并排"，读不出哪个是"今天"。
 * 分到另一个角之后，"今天"（左上数字）与"写了多少"（右上圆点）各占一个位置，
 * 不再互相干扰，也给日期下方的标题腾出了整行宽度。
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

.cal-title {
  font-size: 11px;
  line-height: 1.4;
  color: var(--c-muted);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  max-width: 100%;
}
/* 有日记的那天：标题给正文色，让它从 42 个格子里浮出来。 */
.cal-cell.has .cal-title {
  color: var(--c-text);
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

@media (prefers-reduced-motion: reduce) {
  .cal-cell,
  .cal-nav,
  .cal-today {
    transition: none;
  }
}
</style>
