<script setup lang="ts">
// 4.4.3.2 桌面端信息面板（大纲 / 出链 / 反链 / 导图）。
//
// 5.6 已在后端完整实现这四项能力，但桌面端三栏布局里**没有任何打开它们的入口**。
// 本组件就是那个入口的内容侧：编辑器标题栏的「信息面板」按钮负责呼出容器，
// 容器与本组件之间只传 `uid` 与 `content`。
//
// 与 4.4.2.5 属性面板的关系（方案书写死）：
//   · **互斥**：同时只允许展开一个（两者都占右侧 320px）；
//   · **对称**：同一套折叠组件、同一套 `localStorage` 键规范、同一套挤压/覆盖
//     规则（见 state/panel.ts 与 NoteEditorView 的 .body / .panel 布局）。
//
// 移动端**不引入本组件**：4.4.3.2 明文"移动端沿用 4.3.5 的右抽屉"。
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { api } from '../api/client'
import type { BacklinkRef, OutgoingLink } from '@shared/types'
import { buildOutline, type OutlineItem } from '../editor/outline'
import ConfirmDialog from './ConfirmDialog.vue'
import { loadMarkmap } from '../markdown/lazy'

type Tab = 'outline' | 'outgoing' | 'backlinks' | 'mindmap'

const TABS: { key: Tab; text: string }[] = [
  { key: 'outline', text: '大纲' },
  { key: 'outgoing', text: '出链' },
  { key: 'backlinks', text: '反向链接' },
  { key: 'mindmap', text: '思维导图' },
]

const props = defineProps<{
  uid: string
  /** 源码正文：大纲与导图都由它现算（预览组件未必挂载）。 */
  content: string
  /**
   * 5.6：编辑器可视区顶部的**源码行号**（1-based），由编辑器页滚动时算出并
   * 节流传入。大纲据此高亮"当前所在章节"。
   *
   * 【第七轮代码审查补录】此前没有这个 prop —— 5.6 的"监听编辑器滚动，当前
   * 滚动位置对应的大纲条目高亮"没有任何载体。
   */
  activeLine?: number
}>()

const emit = defineEmits<{
  /** 跳到本篇第 N 行（1-based，与 data-line 同基准）。 */
  (e: 'goto-line', line: number): void
  /**
   * 打开另一篇笔记。`line` 可选 —— **只有反链上下文能带**：
   * 反链的 contexts[].line 命中行就在被打开的那篇里（5.6 跳转协议）；
   * 出链的 line 是链接写在**当前篇**里的行号，带到目标篇没有意义，故不带。
   */
  (e: 'open-note', uid: string, line?: number): void
  (e: 'error', message: string): void
}>()

const tab = ref<Tab>('outline')

// ── 大纲 ──────────────────────────────────────────────────────────────
const outline = computed<OutlineItem[]>(() => buildOutline(props.content))

/**
 * 5.6：当前所在的标题索引 —— **最后一个行号 ≤ activeLine 的标题**。
 *
 * 取"最后一个 ≤"而不是"最近的一个"：两个标题之间可能有几十行，用户在中间
 * 任何位置都应归属**上一个**标题 —— 这是所有编辑器的通行做法（VS Code 大纲、
 * Typora 目录、Notion 目录同理）。
 *
 * activeLine 小于第一个标题行号时返回 -1（标题之前的导言区不高亮任何项）。
 */
const activeOutlineIndex = computed<number>(() => {
  const line = props.activeLine
  if (!line || line <= 0) return -1

  /*
   * 【M3 第 4 批 · 性能 · 第二轮】**二分查找**取代线性扫描。
   *
   * 原实现从 0 扫到第一个 `line > 目标` 的位置，即 O(k)（k = 命中位置）。
   * 长文标题可达数百个，而这个 computed 在滚动时**每帧都可能重算** ——
   * 线性扫描在最坏情况下就是"每帧几百次比较"。
   *
   * 大纲是按行号**升序**生成的（buildOutline 逐行扫描），天然有序，
   * 故可直接二分：找**最后一个 `line <= 目标`** 的下标，O(log n)。
   * 这正是不额外建索引的理由 —— 有序性是大纲结构的固有属性。
   */
  const items = outline.value
  let lo = 0
  let hi = items.length - 1
  let ans = -1
  while (lo <= hi) {
    const mid = (lo + hi) >> 1
    if (items[mid].line <= line) {
      ans = mid
      lo = mid + 1
    } else {
      hi = mid - 1
    }
  }
  return ans
})

// ── 出链 / 反链：切到该标签时才取数（首屏不为两个面板各发一次请求）──────

const outgoing = ref<OutgoingLink[]>([])
const backlinks = ref<BacklinkRef[]>([])
const loading = ref(false)
const loaded = ref<Record<string, boolean>>({})

async function loadLinks(kind: 'outgoing' | 'backlinks'): Promise<void> {
  if (loaded.value[kind]) return
  loading.value = true
  try {
    if (kind === 'outgoing') {
      const r = await api.get<OutgoingLink[]>(`/api/notes/${props.uid}/outgoing-links`)
      outgoing.value = r ?? []
    } else {
      const r = await api.get<BacklinkRef[]>(`/api/notes/${props.uid}/backlinks`)
      backlinks.value = r ?? []
    }
    loaded.value[kind] = true
  } catch (e) {
    emit('error', e instanceof Error ? e.message : '加载失败')
  } finally {
    loading.value = false
  }
}

watch(
  () => props.uid,
  () => {
    // 换笔记：缓存作废，否则会拿上一篇的链接关系渲染。
    loaded.value = {}
    outgoing.value = []
    backlinks.value = []
    destroyMindmap()
  },
)

function onTab(k: Tab): void {
  tab.value = k
  if (k === 'outgoing' || k === 'backlinks') void loadLinks(k)
  if (k === 'mindmap') void renderMindmap()
}

// ── 思维导图 ──────────────────────────────────────────────────────────

/**
 * 5.6 / 9.5 的同一阈值：正文 **> 50 KB** 时二次确认。
 *
 * 方案书明文"**按字节判而非按行判**，因为超长单行同样拖慢渲染"——
 * `content.length` 是 UTF-16 code unit 数，中文一个字算 1，会低估到 1/3；
 * 必须走 TextEncoder 拿真实字节数。
 */
const MINDMAP_CONFIRM_BYTES = 50 * 1024

const mmHost = ref<HTMLDivElement | null>(null)
let mm: { destroy: () => void } | null = null
const mmPending = ref(false)
const mmBusy = ref(false)
/** 5.6 / 9.5：> 50 KB 的二次确认载荷（走 4.12 的全局确认对话框）。 */
const mmConfirm = ref<{ title: string; detail: string; confirmText: string } | null>(null)

function onMindmapConfirmed(): void {
  mmConfirm.value = null
  mmPending.value = false
  void doRenderMindmap()
}

function onMindmapCancelled(): void {
  mmConfirm.value = null
  mmPending.value = false
}

const contentBytes = computed(() => {
  try {
    return new TextEncoder().encode(props.content).length
  } catch {
    // TextEncoder 在极老环境缺失：退回按 code unit 估（偏保守，因为中文 1 字 3 字节）。
    return props.content.length * 3
  }
})

function destroyMindmap(): void {
  try {
    mm?.destroy()
  } catch {
    /* markmap 在未完成渲染时 destroy 可能抛，忽略即可 */
  }
  mm = null
  if (mmHost.value) mmHost.value.innerHTML = ''
}

async function renderMindmap(): Promise<void> {
  if (mm) return
  if (contentBytes.value > MINDMAP_CONFIRM_BYTES && !mmPending.value) {
    // 二次确认：不确认就直接渲染会把主线程钉住数秒，用户只能强制刷新。
    //
    // 【第十轮】改用 4.12 的**全局**确认对话框，不再用 `window.confirm`：
    // 4.12 把确认对话框列为"全局唯一、任何页面不得自造"的反馈组件。原生
    // confirm 的按钮文案、默认焦点、配色全都不可控，且阻塞主线程（正在跑的
    // 防抖保存会被一起冻住）。
    mmPending.value = true
    mmConfirm.value = {
      title: '正文较大，渲染可能较卡',
      detail: `正文 ${(contentBytes.value / 1024).toFixed(0)} KB，思维导图渲染可能持续数秒。是否继续？`,
      confirmText: '继续渲染',
    }
    return
  }
  void doRenderMindmap()
}

/** 确认后的实际渲染（从同步流程拆出来，因为对话框是异步的）。 */
async function doRenderMindmap(): Promise<void> {
  if (!mmHost.value || mmBusy.value) return
  mmBusy.value = true
  try {
    const [lib, view] = await loadMarkmap()
    const { root } = new lib.Transformer().transform(props.content)
    destroyMindmap()
    mm = view.Markmap.create(mmHost.value, undefined, root)
  } catch (e) {
    emit('error', e instanceof Error ? e.message : '导图渲染失败')
  } finally {
    mmBusy.value = false
  }
}

onBeforeUnmount(destroyMindmap)
</script>

<template>
  <div class="ip">
    <ConfirmDialog
      :payload="mmConfirm"
      @confirm="onMindmapConfirmed"
      @close="onMindmapCancelled"
    />
    <h2 class="ip-title">信息</h2>

    <div class="ip-tabs" role="tablist" aria-label="信息面板">
      <button
        v-for="t in TABS"
        :key="t.key"
        type="button"
        class="ip-tab"
        :class="{ 'ip-tab-on': tab === t.key }"
        role="tab"
        :aria-selected="tab === t.key"
        @click="onTab(t.key)"
      >
        {{ t.text }}
      </button>
    </div>

    <div class="ip-body">
      <!-- 大纲 -->
      <ul v-if="tab === 'outline'" class="ip-list">
        <li v-for="(o, i) in outline" :key="`${o.line}-${o.text}`" class="ip-item">
          <button
            type="button"
            class="ip-ol"
            :class="{ 'is-active': i === activeOutlineIndex }"
            :style="{ paddingLeft: `${(o.level - 1) * 12 + 4}px` }"
            :aria-current="i === activeOutlineIndex ? 'true' : undefined"
            @click="emit('goto-line', o.line)"
          >
            <span class="ip-lv">H{{ o.level }}</span>
            <span class="ip-tx">{{ o.text || '（无标题文本）' }}</span>
          </button>
        </li>
        <li v-if="outline.length === 0" class="ip-empty">这篇笔记还没有标题</li>
      </ul>

      <!-- 出链 -->
      <ul v-else-if="tab === 'outgoing'" class="ip-list">
        <li v-for="l in outgoing" :key="l.uid" class="ip-item">
          <button type="button" class="ip-link" @click="emit('open-note', l.uid)">
            <span class="ip-tx">{{ l.title }}</span>
            <span v-if="l.isDangling" class="ip-badge">未创建</span>
            <span v-else class="ip-line">第 {{ l.line }} 行</span>
          </button>
        </li>
        <li v-if="!loading && outgoing.length === 0" class="ip-empty">还没有指向其它笔记的链接</li>
        <li v-if="loading" class="ip-empty">加载中…</li>
      </ul>

      <!-- 反向链接（含上下文行 ±1 行） -->
      <ul v-else-if="tab === 'backlinks'" class="ip-list">
        <li v-for="b in backlinks" :key="b.uid" class="ip-blk">
          <button type="button" class="ip-link" @click="emit('open-note', b.uid)">
            <span class="ip-tx">{{ b.title }}</span>
          </button>
          <p v-for="c in b.contexts" :key="c.line" class="ip-ctx">
            <!-- 5.6 跳转协议：带 line 打开来源笔记并定位到命中行 -->
            <button type="button" class="ip-ctx-btn" @click="emit('open-note', b.uid, c.line)">
              第 {{ c.line }} 行
            </button>
            <span class="ip-snip">{{ c.snippet }}</span>
          </p>
        </li>
        <li v-if="!loading && backlinks.length === 0" class="ip-empty">还没有笔记链接到本篇</li>
        <li v-if="loading" class="ip-empty">加载中…</li>
      </ul>

      <!-- 思维导图 -->
      <div v-else class="ip-mm">
        <div ref="mmHost" class="ip-mm-host" />
        <p v-if="mmBusy" class="ip-empty">渲染中…</p>
      </div>
    </div>
  </div>
</template>

<style scoped>
.ip {
  display: flex;
  flex-direction: column;
  height: 100%;
  min-height: 0;
}
.ip-title {
  margin: 0;
  padding: var(--sp-4) var(--sp-4) var(--sp-2);
  font-size: var(--fs-18);
  line-height: var(--lh-heading);
}
.ip-tabs {
  display: flex;
  gap: var(--sp-1);
  padding: 0 var(--sp-4) var(--sp-2);
  border-bottom: 1px solid var(--c-border);
}
.ip-tab {
  padding: var(--sp-1) var(--sp-2);
  font-size: var(--fs-12);
  color: var(--c-muted);
  background: transparent;
  border: none;
  border-bottom: 2px solid transparent;
  border-radius: 0;
}
.ip-tab-on {
  color: var(--c-text);
  border-bottom-color: var(--c-accent);
}
.ip-body {
  flex: 1 1 auto;
  min-height: 0;
  overflow-y: auto;
  padding: var(--sp-2) var(--sp-4) var(--sp-4);
}
.ip-list {
  list-style: none;
  margin: 0;
  padding: 0;
}
.ip-item,
.ip-blk {
  padding: var(--sp-1) 0;
}
.ip-ol,
.ip-link {
  display: flex;
  align-items: baseline;
  gap: var(--sp-2);
  width: 100%;
  text-align: left;
  font-size: var(--fs-14);
  color: var(--c-text);
  background: transparent;
  border: none;
  padding: var(--sp-1);
  border-radius: var(--radius-sm);
}
/* 5.6：当前所在章节高亮（由编辑器的滚动位置驱动，100 ms 节流）。 */
.ip-ol.is-active {
  color: var(--c-accent);
  background: var(--c-surface);
  font-weight: 600;
}

.ip-ol:hover,
.ip-link:hover {
  background: var(--c-bg);
}
.ip-lv {
  flex: 0 0 auto;
  font-size: var(--fs-12);
  color: var(--c-muted);
}
.ip-tx {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.ip-line,
.ip-badge {
  flex: 0 0 auto;
  margin-left: auto;
  font-size: var(--fs-12);
  color: var(--c-muted);
}
.ip-badge {
  color: var(--c-warning);
  border: 1px solid var(--c-warning);
  border-radius: var(--radius-lg);
  padding: 0 var(--sp-1);
}
.ip-ctx {
  margin: var(--sp-1) 0 0;
  padding-left: var(--sp-2);
  font-size: var(--fs-12);
  color: var(--c-muted);
  display: flex;
  gap: var(--sp-2);
  align-items: baseline;
}
.ip-ctx-btn {
  flex: 0 0 auto;
  font-size: var(--fs-12);
  color: var(--c-accent);
  background: transparent;
  border: none;
  padding: 0;
}
.ip-snip {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.ip-mm {
  height: 100%;
}
.ip-mm-host {
  width: 100%;
  /*
   * 【M3 第 4 批 · 响应式 · 第四轮】补**高度上限**。
   *
   * 移动端面板是底部抽屉（`max-height: 72dvh`）。小屏手机（如 568px 高的 SE）
   * 上 72dvh ≈ 409px，扣掉抽屉头与标签条约 76px，只剩约 330px —— 而导图固定
   * 占 320px，加上它上方的段落几乎必然溢出，且溢出部分在 `overflow:hidden`
   * 的抽屉里**看不到也滚不到**（导图是唯一的 children，不进滚动流）。
   * 用 `min(320px, 50dvh)`：大屏维持 320px 的既定观感，小屏自动让位。
   */
  height: min(320px, 50dvh);
}
.ip-mm-host :deep(svg) {
  width: 100%;
  height: 100%;
}
.ip-empty {
  padding: var(--sp-2) 0;
  font-size: var(--fs-12);
  color: var(--c-muted);
}
</style>
