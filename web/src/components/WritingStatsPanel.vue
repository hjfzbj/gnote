<script setup lang="ts">
// 4.10 写作热图（侧边栏底部固定区**迷你版**）+ 5.8.2 今日写作目标进度
// （M3.7 第 5 批）。
//
// 口径（5.8.2 / 5.8.4）：
//  ① **今日新增字数 ≠ 编辑器全文字符数**：前者读 `daily_stats.words_added`
//     （保存事务内按码点增量累计，`GET /api/stats/today`，O(1)），后者是当前
//     全文。UI 必须分开标注，否则用户会把两个数字当同一个指标对不上；
//  ② **数据源固定为 daily_stats**（5.8.4 明文禁止 `GROUP BY DATE(updated_at)`
//     现算）：`GET /api/stats/heatmap?from=&to=` 一次拿一段区间，无记录的日子
//     前端补 0；
//  ③ **streak 由前端计算**（5.8.4）：从今天往前推 `notes_touched > 0` 的连续
//     天数；**今天还没写时不立即断连**（断连判定从昨天开始），否则用户每天
//     打开都会先看到 streak 归零；
//  ④ 完整版热图（可点击跳转）在设置页（4.9 / M3.10），本组件是侧边栏的
//     常驻迷你形态（4.10 表格"侧边栏底部固定区（迷你）"）。
import { computed, onMounted, ref } from 'vue'
import { Flame } from '@lucide/vue'
import { api } from '../api/client'
import type { DailyStatItem } from '@shared/types'

const stats = ref<DailyStatItem[]>([])
const today = ref<{ wordsAdded: number; goal: number; progress: number } | null>(null)

function isoDay(d: Date): string {
  const p = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}`
}

async function load(): Promise<void> {
  try {
    // 迷你热图取最近 10 周（70 天）—— 侧边栏放不下更多，且 streak 只需近日。
    const end = new Date()
    const start = new Date(end.getFullYear(), end.getMonth(), end.getDate() - 69)
    const [heat, t] = await Promise.all([
      api.get<DailyStatItem[]>(
        `/api/stats/heatmap?from=${isoDay(start)}&to=${isoDay(end)}`,
      ),
      api.get<{ wordsAdded: number; goal: number; progress: number }>('/api/stats/today'),
    ])
    stats.value = heat ?? []
    today.value = t
  } catch {
    // 侧边栏迷你面板静默失败：它不是主路径，不值得弹 Toast 打扰。
  }
}

onMounted(() => {
  void load()
})

/** 5.8.4：streak = 从**昨天**往前连续的 `notesTouched > 0` 天数（今天不计入断连判定）。 */
const streak = computed(() => {
  const touched = new Map(stats.value.map((s) => [s.date, s.notesTouched > 0]))
  let n = 0
  const d = new Date()
  d.setDate(d.getDate() - 1) // 从昨天开始
  for (;;) {
    const key = isoDay(d)
    const v = touched.get(key)
    if (v === true) {
      n += 1
      d.setDate(d.getDate() - 1)
      continue
    }
    // 取不到的日期（更早，无记录）也按断连载止。
    break
  }
  return n
})

/** 今日是否已写（决定 streak 展示是否 +1 的语义由上面的算法保证，这里只做文案）。 */
const wroteToday = computed(() => (today.value?.wordsAdded ?? 0) > 0)

/** 迷你格子：最近 70 天，按周分列（7 行 × 10 列）。 */
const cells = computed(() => {
  const byDate = new Map(stats.value.map((s) => [s.date, s.wordsAdded]))
  const out: { date: string; words: number; future: boolean }[] = []
  const end = new Date()
  for (let i = 69; i >= 0; i--) {
    const d = new Date(end.getFullYear(), end.getMonth(), end.getDate() - i)
    const key = isoDay(d)
    out.push({ date: key, words: byDate.get(key) ?? 0, future: false })
  }
  return out
})

const maxWords = computed(() => Math.max(1, ...cells.value.map((c) => c.words)))

function level(words: number): number {
  if (words <= 0) return 0
  const r = words / maxWords.value
  if (r > 0.66) return 3
  if (r > 0.33) return 2
  return 1
}
</script>

<template>
  <section class="ws" aria-label="写作统计">
    <div class="ws-today">
      <span class="ws-label">今日新增</span>
      <strong class="ws-words">{{ today?.wordsAdded ?? 0 }}</strong>
      <span class="ws-goal">/ {{ today?.goal ?? 0 }} 字</span>
      <div class="ws-bar" role="progressbar" :aria-valuenow="today?.wordsAdded ?? 0" :aria-valuemax="today?.goal ?? 0">
        <!-- 进度用 scaleX 而不是 width：width 是布局属性，每次刷新统计都要逐帧重排；
             transform 走合成层。0 值仍是 0，非零但极小时给 3% 的可视下限。 -->
        <div
          class="ws-bar-inner"
          :style="{ transform: 'scaleX(' + (today?.progress ? Math.max(0.03, Math.min(1, today.progress)) : 0) + ')' }"
        />
      </div>
    </div>
    <div class="ws-streak">
      <Flame :size="13" aria-hidden="true" />
      <span>连续写作 <strong>{{ streak }}</strong> 天</span>
      <span v-if="wroteToday" class="ws-flag">今天已写</span>
    </div>
    <div class="ws-heat" aria-hidden="true">
      <span
        v-for="c in cells"
        :key="c.date"
        class="ws-cell"
        :class="'lv' + level(c.words)"
        :title="`${c.date}：+${c.words} 字`"
      />
    </div>
  </section>
</template>

<style scoped>
.ws {
  display: flex;
  flex-direction: column;
  gap: 6px;
  padding: 10px 12px;
  border-top: 1px solid var(--c-border);
}
.ws-today {
  display: flex;
  align-items: baseline;
  gap: 4px;
  flex-wrap: wrap;
}
.ws-label {
  font-size: var(--fs-12);
  color: var(--c-muted);
}
.ws-words {
  font-size: var(--fs-18);
  line-height: 1.2;
  color: var(--c-text);
  /* 等宽数字：这个数字每保存一次都会变，比例数字会让整行左右抖动。 */
  font-variant-numeric: tabular-nums;
}
.ws-goal {
  font-size: var(--fs-12);
  color: var(--c-muted);
  font-variant-numeric: tabular-nums;
}
.ws-bar {
  flex: 1 1 100%;
  height: 5px;
  border-radius: 999px;
  background: var(--c-surface-2);
  overflow: hidden;
}
.ws-bar-inner {
  /* 【第十轮】宽度恒定、只缩放：进度条不再动画布局属性。
     极小的非零进度由模板里的 0.03 下限保证可见。 */
  width: 100%;
  height: 100%;
  transform-origin: left center;
  border-radius: 999px;
  background: var(--c-accent);
  transition: transform var(--dur-base, 180ms) var(--ease-standard, ease);
}
/*
 * 连续天数：图标 + 数字 + 一个"今天已写"的小标记。
 *
 * 这里是侧栏底部唯一的"成就型"信息，数字用 600 加粗 —— 它是**静态**的
 * （每次挂载算一次），不随交互变，不会引起重排抖动：加粗的性能代价只在
 * "状态切换时改字重"这一种情况，静态排版没有。
 */
.ws-streak {
  display: flex;
  align-items: center;
  gap: 4px;
  font-size: var(--fs-12);
  color: var(--c-muted);
}
.ws-streak strong {
  font-weight: 600;
  color: var(--c-text);
  font-variant-numeric: tabular-nums;
}
.ws-flag {
  margin-left: auto;
  padding: 0 6px;
  border-radius: 999px;
  background: color-mix(in srgb, var(--c-accent) 12%, transparent);
  color: var(--c-nav-active-fg, var(--c-accent));
  font-size: var(--fs-12);
  line-height: 1.8;
}
.ws-heat {
  display: grid;
  grid-template-rows: repeat(7, 1fr);
  grid-auto-flow: column;
  gap: 2px;
}
.ws-cell {
  width: 8px;
  height: 8px;
  border-radius: 2px;
  background: var(--c-surface-2);
}
.ws-cell.lv1 { background: color-mix(in srgb, var(--c-accent) 30%, var(--c-surface)); }
.ws-cell.lv2 { background: color-mix(in srgb, var(--c-accent) 55%, var(--c-surface)); }
.ws-cell.lv3 { background: var(--c-accent); }

</style>
