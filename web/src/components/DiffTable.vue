<script setup lang="ts">
// 【第六十二轮】diff 表格：**版本历史与冲突弹窗共用的一份实现**。
//
// 【第六十三轮】补「单栏 / 双栏」切换：
//   · 单栏（unified / inline）= git diff 的原生格式，也是 GitHub 网页端 commit /
//     PR 的默认视图。当前默认即它，按用户评审授权"若标准则锁定通过"。
//   · 双栏（split / side-by-side）= 同一份 diff 的等价呈现，专业比对工具
//     （Beyond Compare / Meld / WinMerge）与 GitHub 齿轮菜单都提供。
//   两者都是行业标准，差别只在场景：单栏适合窄面板、长文分散改动；双栏适合逐行
//   对照。故默认单栏，另给一个切换，而不是用两栏替换掉已被验收的单栏。
//
// 计算仍在 `markdown/difflines.ts`（懒加载 `diff` 包，不进首屏主包），折叠规则
// （foldSame / alignSplit / foldSplit）也在那边，都是纯函数、可单测。
import { computed, ref, watch } from 'vue'
import {
  FOLD_CONTEXT,
  foldSame,
  alignSplit,
  foldSplit,
  type DiffRow,
  type DisplayRow,
  type SplitLine,
} from '../markdown/difflines'

const props = withDefaults(
  defineProps<{
    /** 全量 diff 行（未折叠）。 */
    rows: DiffRow[]
    /** 上下文行数，默认与 `git diff -U3` 一致。 */
    context?: number
    /** 表格的可访问名（两块用在不同对话框里，名不能一样）。 */
    label?: string
    /**
     * 双栏视图左右两半的表头。
     *
     * 左 = 旧/基准、右 = 新，这是 diff 的固定方向，但「旧/新」在业务上叫什么
     * 取决于场景：版本历史里是「版本 #3 / 当前版本」，冲突弹窗里是「服务端最新 /
     * 我的修改」。写死在组件里会让另一个场景读到错的名字（第六十三轮修）。
     */
    leftLabel?: string
    rightLabel?: string
  }>(),
  {
    context: FOLD_CONTEXT,
    label: '文本对比',
    leftLabel: '旧版本',
    rightLabel: '新版本',
  },
)

type DiffMode = 'unified' | 'split'
const mode = ref<DiffMode>('unified')
/** 已展开的折叠条起点（两种视图含义不同，切换时清空）。 */
const opened = ref<Set<number>>(new Set())

function expand(from: number): void {
  // 造新 Set 而不是 `.add()`：Set 是引用类型，原地改不会触发 computed。
  const next = new Set(opened.value)
  next.add(from)
  opened.value = next
}
function collapseAll(): void {
  opened.value = new Set()
}
function setMode(m: DiffMode): void {
  if (mode.value === m) return
  mode.value = m
  // 单栏的 from 是 DiffRow 下标，双栏的 from 是 SplitLine 下标 —— 互不相通。
  opened.value = new Set()
}
// 换一份 diff（选了另一个版本 / 新的冲突）时，旧下标同样失效。
watch(
  () => props.rows,
  () => {
    opened.value = new Set()
  },
)

const hasOpened = computed(() => opened.value.size > 0)

/** 单栏渲染序列：展开的折叠条替换回它盖住的那一段行。 */
const display = computed<DisplayRow[]>(() => {
  const folded = foldSame(props.rows, props.context)
  const out: DisplayRow[] = []
  for (const d of folded) {
    if (d.kind !== 'fold' || !opened.value.has(d.from)) {
      out.push(d)
      continue
    }
    for (let k = d.from; k < d.from + d.count; k += 1) out.push(props.rows[k])
  }
  return out
})

/** 双栏渲染序列。用判别联合包装，模板里的类型收窄才可靠。 */
type SplitDisplayRow =
  | { type: 'fold'; from: number; count: number }
  | { type: 'line'; line: SplitLine }

const splitLines = computed<SplitLine[]>(() => alignSplit(props.rows))
const splitDisplay = computed<SplitDisplayRow[]>(() => {
  const folded = foldSplit(splitLines.value, props.context)
  const out: SplitDisplayRow[] = []
  for (const d of folded) {
    if ('kind' in d && d.kind === 'fold') {
      if (opened.value.has(d.from)) {
        for (let k = d.from; k < d.from + d.count; k += 1) {
          out.push({ type: 'line', line: splitLines.value[k] })
        }
      } else {
        out.push({ type: 'fold', from: d.from, count: d.count })
      }
    } else {
      out.push({ type: 'line', line: d as SplitLine })
    }
  }
  return out
})
</script>

<template>
  <div class="dt-wrap">
    <div class="dt-toolbar">
      <!-- GitHub 齿轮菜单同款：Unified / Split 二选一，默认单栏。 -->
      <div class="dt-modes" role="group" aria-label="对比视图">
        <button
          type="button"
          class="dt-mode-btn"
          :class="{ 'is-on': mode === 'unified' }"
          :aria-pressed="mode === 'unified'"
          @click="setMode('unified')"
        >
          单栏
        </button>
        <button
          type="button"
          class="dt-mode-btn"
          :class="{ 'is-on': mode === 'split' }"
          :aria-pressed="mode === 'split'"
          @click="setMode('split')"
        >
          双栏
        </button>
      </div>
      <button v-if="hasOpened" type="button" class="dt-collapse-all" @click="collapseAll">
        收起全部未改动行
      </button>
    </div>

    <div class="dt-scroll">
      <!-- ── 单栏（unified）：双行号 + 符号列 + 正文，git diff 原生格式 ── -->
      <table v-if="mode === 'unified'" class="dt-table" :aria-label="label">
        <colgroup>
          <col class="dt-c-no" />
          <col class="dt-c-no" />
          <col class="dt-c-sign" />
          <col />
        </colgroup>
        <tbody>
          <template v-for="(d, i) in display" :key="d.kind === 'fold' ? `f${d.from}` : i">
            <tr v-if="d.kind === 'fold'" class="dt-fold">
              <td colspan="4">
                <button
                  type="button"
                  :aria-label="`展开 ${d.count} 行未改动内容`"
                  @click="expand(d.from)"
                >
                  ⋯ 展开 {{ d.count }} 行未改动
                </button>
              </td>
            </tr>
            <tr v-else :class="d.kind">
              <td class="dt-no">{{ d.oldNo ?? '' }}</td>
              <td class="dt-no">{{ d.newNo ?? '' }}</td>
              <td class="dt-sign" aria-hidden="true">
                {{ d.kind === 'add' ? '+' : d.kind === 'del' ? '−' : '' }}
              </td>
              <td class="dt-line">
                <template v-if="d.mark">
                  <span>{{ d.text.slice(0, d.mark[0]) }}</span
                  ><mark>{{ d.text.slice(d.mark[0], d.mark[1]) }}</mark
                  ><span>{{ d.text.slice(d.mark[1]) }}</span>
                </template>
                <template v-else>{{ d.text || ' ' }}</template>
              </td>
            </tr>
          </template>
        </tbody>
      </table>

      <!-- ── 双栏（split）：左=旧/服务端，右=新/我的，逐行对照 ───────── -->
      <table v-else class="dt-table dt-split" :aria-label="`${label}（双栏）`">
        <colgroup>
          <col class="dt-c-no" />
          <col />
          <col class="dt-c-no" />
          <col />
        </colgroup>
        <thead>
          <tr class="dt-split-head">
            <th colspan="2">{{ leftLabel }}</th>
            <th colspan="2">{{ rightLabel }}</th>
          </tr>
        </thead>
        <tbody>
          <template
            v-for="(d, i) in splitDisplay"
            :key="d.type === 'fold' ? `f${d.from}` : `l${i}`"
          >
            <tr v-if="d.type === 'fold'" class="dt-fold">
              <td colspan="4">
                <button
                  type="button"
                  :aria-label="`展开 ${d.count} 行未改动内容`"
                  @click="expand(d.from)"
                >
                  ⋯ 展开 {{ d.count }} 行未改动
                </button>
              </td>
            </tr>
            <tr v-else>
              <td class="dt-no">{{ d.line.left.oldNo ?? '' }}</td>
              <td class="dt-line" :class="d.line.left.kind">
                <template v-if="d.line.left.mark">
                  <span>{{ d.line.left.text.slice(0, d.line.left.mark[0]) }}</span
                  ><mark>{{ d.line.left.text.slice(d.line.left.mark[0], d.line.left.mark[1]) }}</mark
                  ><span>{{ d.line.left.text.slice(d.line.left.mark[1]) }}</span>
                </template>
                <template v-else>{{ d.line.left.text || ' ' }}</template>
              </td>
              <td class="dt-no">{{ d.line.right.newNo ?? '' }}</td>
              <td class="dt-line" :class="d.line.right.kind">
                <template v-if="d.line.right.mark">
                  <span>{{ d.line.right.text.slice(0, d.line.right.mark[0]) }}</span
                  ><mark>{{ d.line.right.text.slice(d.line.right.mark[0], d.line.right.mark[1]) }}</mark
                  ><span>{{ d.line.right.text.slice(d.line.right.mark[1]) }}</span>
                </template>
                <template v-else>{{ d.line.right.text || ' ' }}</template>
              </td>
            </tr>
          </template>
        </tbody>
      </table>
    </div>
  </div>
</template>

<style scoped>
.dt-wrap {
  display: flex;
  flex-direction: column;
  min-height: 0;
  flex: 1 1 auto;
}
.dt-toolbar {
  flex: 0 0 auto;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 4px 16px;
  border-bottom: 1px solid var(--c-border);
}
/* 单栏 / 双栏：互斥分段控件，选中态一眼可见。 */
.dt-modes {
  display: inline-flex;
  gap: 2px;
}
.dt-mode-btn {
  min-height: var(--tap-min);
  padding: 0 10px;
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
  background: var(--c-surface);
  color: var(--c-muted);
  font-size: var(--fs-12);
  cursor: pointer;
}
.dt-mode-btn:hover {
  color: var(--c-text);
  background: var(--c-hover);
}
.dt-mode-btn.is-on {
  background: var(--c-accent);
  border-color: var(--c-accent);
  color: var(--c-on-accent);
}
.dt-collapse-all {
  min-height: var(--tap-min);
  padding: 0 10px;
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
  background: var(--c-surface);
  color: var(--c-muted);
  font-size: var(--fs-12);
  cursor: pointer;
}
.dt-collapse-all:hover {
  color: var(--c-text);
  background: var(--c-hover);
}
.dt-scroll {
  flex: 1 1 auto;
  min-height: 0;
  overflow: auto;
  overscroll-behavior: contain;
}
.dt-table {
  width: 100%;
  table-layout: fixed;
  border-collapse: collapse;
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  font-size: var(--fs-12);
  line-height: 1.6;
}
.dt-c-no {
  width: 3.4em;
}
.dt-c-sign {
  width: 1.8em;
}
.dt-table td {
  padding: 0 8px;
  vertical-align: top;
  white-space: pre-wrap;
  /* `break-all` 会劈开英文单词；`anywhere` 只在放不下且无断点时强制断。 */
  overflow-wrap: anywhere;
}
.dt-table td:last-child {
  padding-right: 20px;
}
.dt-no {
  text-align: right;
  color: var(--c-muted);
  user-select: none;
}
/* 单栏：两列行号之间的发丝线。 */
.dt-table td.dt-no + td.dt-no {
  border-right: 1px solid var(--c-border);
}
.dt-sign {
  text-align: center;
  color: var(--c-muted);
  user-select: none;
  font-weight: 600;
}
.dt-line {
  color: var(--c-text);
}
/* 单栏：行级底色铺在符号列 + 正文列（不铺行号，避免三条彩带）。 */
.dt-table tr.add .dt-sign,
.dt-table tr.add .dt-line {
  background: color-mix(in srgb, var(--c-success) 12%, var(--c-surface));
}
.dt-table tr.del .dt-sign,
.dt-table tr.del .dt-line {
  background: color-mix(in srgb, var(--c-danger) 12%, var(--c-surface));
}
.dt-table tr.add .dt-sign {
  color: var(--c-success);
}
.dt-table tr.del .dt-sign {
  color: var(--c-danger);
}
/* 行内差异：同一套色相加深一档 —— "这行变了"里的"哪几个字变了"。 */
.dt-table mark {
  background: color-mix(in srgb, var(--c-success) 38%, transparent);
  color: inherit;
  border-radius: 2px;
}
.dt-table tr.del mark {
  background: color-mix(in srgb, var(--c-danger) 38%, transparent);
}

/* ── 双栏专属 ────────────────────────────────────────────────────────── */
.dt-split-head th {
  position: sticky;
  top: 0;
  z-index: 1;
  padding: 4px 8px;
  text-align: left;
  font-weight: 600;
  font-size: var(--fs-12);
  color: var(--c-muted);
  background: var(--c-bg);
  border-bottom: 1px solid var(--c-border);
}
/* 右半栏左缘一条分界，读作"左旧右新"。 */
.dt-split td:nth-child(3) {
  border-left: 1px solid var(--c-border);
}
.dt-split .dt-line.add {
  background: color-mix(in srgb, var(--c-success) 12%, var(--c-surface));
}
.dt-split .dt-line.del {
  background: color-mix(in srgb, var(--c-danger) 12%, var(--c-surface));
}
.dt-split .dt-line.blank {
  background: var(--c-bg);
}
.dt-split .dt-line.del mark {
  background: color-mix(in srgb, var(--c-danger) 38%, transparent);
}
.dt-split .dt-line.add mark {
  background: color-mix(in srgb, var(--c-success) 38%, transparent);
}

/* 折叠条：淡底 + 虚线边框，横跨整行（两种视图都是 4 列）。 */
.dt-fold td {
  padding: 0;
  background: var(--c-bg);
  border-top: 1px dashed var(--c-border);
  border-bottom: 1px dashed var(--c-border);
}
.dt-fold button {
  display: block;
  width: 100%;
  min-height: 28px;
  padding: 0 16px;
  border: 0;
  background: transparent;
  color: var(--c-accent);
  font-family: inherit;
  font-size: var(--fs-12);
  text-align: left;
  cursor: pointer;
}
.dt-fold button:hover {
  background: var(--c-hover);
}
</style>
