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
import { computed, onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import { ChevronLeft, ChevronRight } from '@lucide/vue'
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

/** 当月是否有每日笔记（空状态判据：当月无每日笔记 → 显示"创建今日笔记"）。 */
const monthHasDaily = computed(() => dailyMap.value.size > 0)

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

/** 点某天：打开（必要时创建）该天的每日笔记（5.15.4 / 5.8.4）。 */
async function openDay(date: string): Promise<void> {
  try {
    const r = await api.post<{ uid: string; content?: string }>(`/api/daily-notes/${date}`)
    // 空页直接进编辑态（与侧边栏「今日笔记」同一口径，见 state/daily.ts）。
    if (r?.uid) void router.push(dailyNoteTarget(r.uid, r.content))
  } catch (e) {
    pushToast(e instanceof ApiRequestError ? e.message || '打开当日笔记失败' : '打开当日笔记失败', 'error')
  }
}

/** 空状态的主操作：创建今日笔记（当月一篇都没有时）。 */
async function createToday(): Promise<void> {
  await openDay(todayStr.value)
}
</script>

<template>
  <component :is="rootTag" class="cal" aria-label="日历视图">
    <header class="cal-head">
      <button type="button" class="cal-nav" aria-label="上个月" @click="shiftMonth(-1)">
        <ChevronLeft :size="18" aria-hidden="true" />
      </button>
      <h1>{{ ym }}</h1>
      <button type="button" class="cal-nav" aria-label="下个月" @click="shiftMonth(1)">
        <ChevronRight :size="18" aria-hidden="true" />
      </button>
    </header>

    <p v-if="errorText" class="cal-error" role="alert">{{ errorText }}</p>
    <p v-if="loading" class="cal-loading">加载中…</p>

    <template v-else>
      <div class="cal-grid" role="grid" aria-label="月视图">
        <div v-for="w in WEEKDAYS" :key="w" class="cal-wd" role="columnheader">{{ w }}</div>
        <button
          v-for="c in cells"
          :key="c.date"
          type="button"
          class="cal-cell"
          :class="[
            { out: !c.inMonth, today: c.date === todayStr },
            'heat-' + heatLevel(c.date),
          ]"
          role="gridcell"
          :aria-label="`${c.date}${dailyMap.has(c.date) ? '，有每日笔记' : ''}`"
          @click="openDay(c.date)"
        >
          <span class="cal-day">{{ Number(c.date.slice(8)) }}</span>
          <span v-if="dailyMap.has(c.date)" class="cal-title">{{
            dailyMap.get(c.date)!.title || '（无标题）'
          }}</span>
          <span v-else-if="statMap.has(c.date)" class="cal-words">
            +{{ statMap.get(c.date)!.wordsAdded }}
          </span>
        </button>
      </div>

      <!-- 4.10 空状态：当月无每日笔记 → "创建今日笔记"按钮。 -->
      <div v-if="!monthHasDaily" class="cal-empty">
        <p>当月还没有每日笔记</p>
        <button type="button" class="cal-primary" @click="createToday()">创建今日笔记</button>
      </div>
      <p v-else class="cal-hint">点击日期可打开（或新建）当天的每日笔记</p>
    </template>
  </component>
</template>

<style scoped>
.cal {
  display: flex;
  flex-direction: column;
  min-height: 0;
  height: 100%;
  overflow: hidden;
  padding: 12px 16px;
}

.cal-head {
  display: flex;
  align-items: center;
  gap: 12px;
}
.cal-head h1 {
  margin: 0;
  font-size: var(--fs-18);
  font-weight: 600;
  color: var(--c-text);
  min-width: 7em;
  text-align: center;
}
.cal-nav {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: var(--tap-min);
  height: var(--tap-min);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
  background: var(--c-surface);
  color: var(--c-text);
  cursor: pointer;
}
.cal-nav:hover {
  color: var(--c-accent);
  border-color: var(--c-accent);
}

.cal-error {
  margin: 8px 0 0;
  color: var(--c-danger);
  font-size: var(--fs-14);
}
.cal-loading {
  margin: 8px 0 0;
  color: var(--c-muted);
  font-size: var(--fs-14);
}

.cal-grid {
  margin-top: 12px;
  display: grid;
  grid-template-columns: repeat(7, 1fr);
  gap: 4px;
  flex: 0 0 auto;
}
.cal-wd {
  text-align: center;
  font-size: var(--fs-12);
  color: var(--c-muted);
  padding: 4px 0;
}
.cal-cell {
  display: flex;
  flex-direction: column;
  gap: 2px;
  align-items: flex-start;
  min-height: 72px;
  padding: 6px;
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
  background: var(--c-surface);
  color: var(--c-text);
  cursor: pointer;
  text-align: left;
  overflow: hidden;
}
.cal-cell.out {
  opacity: 0.45;
}
.cal-cell.today {
  border-color: var(--c-accent);
}
.cal-cell:hover {
  border-color: var(--c-accent);
}
.cal-day {
  font-size: var(--fs-14);
  font-weight: 600;
}
.cal-title {
  font-size: var(--fs-12);
  color: var(--c-muted);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  max-width: 100%;
}
.cal-words {
  font-size: var(--fs-12);
  color: var(--c-accent);
}

/* 热力四档：只改底色，不动文字色（对比度由文字令牌保证）。 */
.cal-cell.heat-1 { background: var(--c-selected-soft); }
.cal-cell.heat-2 { background: color-mix(in srgb, var(--c-accent) 18%, var(--c-surface)); }
.cal-cell.heat-3 { background: color-mix(in srgb, var(--c-accent) 34%, var(--c-surface)); }
.cal-cell.heat-4 { background: color-mix(in srgb, var(--c-accent) 52%, var(--c-surface)); }

.cal-empty {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 12px;
  padding: 24px 0;
  color: var(--c-muted);
  font-size: var(--fs-14);
}
.cal-primary {
  min-height: var(--tap-min);
  padding: 0 16px;
  border: 0;
  border-radius: var(--radius-sm);
  background: var(--c-accent);
  color: var(--c-on-accent);
  font-size: var(--fs-14);
  cursor: pointer;
}
.cal-hint {
  margin: 12px 0 0;
  font-size: var(--fs-12);
  color: var(--c-muted);
}

@media (prefers-reduced-motion: reduce) {
  .cal-cell,
  .cal-nav {
    transition: none;
  }
}
</style>
