<script setup lang="ts">
// 4.3.1 底部导航栏（M3.9 第 6 批）：五个位置 + FAB。
//
// 五个位置逐条对应 4.3.1 的表，一个都不能少 —— "任务"是第五章已定义的后端
// 能力，没有入口就等于没实现（4.10 亦把它列为移动端入口）。
//
// **只出现在 < 840px**（4.2：Tablet Landscape 起是"可固定 / 折叠"的侧边栏，
// 不再是移动端形态）。用 CSS 媒体查询控制显隐，不用 JS 判宽度 —— 断点必须
// 只有一个口径（4.14："确需 JS 判定时必须与 CSS 断点取同一数值"），能纯 CSS
// 就纯 CSS。
//
// safe-area（4.3.1）：**两种运行形态取两套值**，不要只写一套：
//   · 已安装（standalone）：没有浏览器工具栏，`env(safe-area-inset-bottom)` 抬升后
//     即为最终值；
//   · 普通网页：还有一条浏览器工具栏，必须**额外留出**它的高度，否则导航栏被遮挡。
// 判定用 `navigator.standalone`（iOS）或 `matchMedia('(display-mode: standalone)')`。

import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { FileText, Menu, Plus, Search } from '@lucide/vue'
import { CheckCheck } from '@lucide/vue'
import { onLongPress } from '../composables/useGestures'

const route = useRoute()
const router = useRouter()

/**
 * 【第二十七轮】底部导航的**当前位置**。
 *
 * 4.3.1 的五个位置里只有两个是"页"（列表 / 任务），其余三个是动作
 * （搜索 / 新建 / 菜单）。位置栏不标当前位置的话，手机用户在任何页面看到的
 * 底栏都一模一样 —— 从列表点进一篇笔记、再点侧栏进任务视图，视觉上没有任何
 * "我现在在哪"的信号（侧边栏在手机上还是抽屉，收起后完全看不见）。
 *
 * 取值口径与 AppShell 的单列判定**同源**：`/tasks*` → 任务；`/` 与 `/note/*`
 * → 列表（笔记是列表这一支的下钻层级，行业惯例是保持父级 tab 选中）。
 * 九个管理视图由抽屉进入、不属于任何 tab ⇒ 返回 `''`，底栏不假装高亮。
 */
const activeTab = computed<'list' | 'tasks' | ''>(() => {
  if (route.path === '/tasks') return 'tasks'
  if (route.path === '/' || route.path.startsWith('/note/')) return 'list'
  return ''
})

/** 已安装（standalone）判定：决定底部留白取哪一套。 */
const standalone = ref(false)

function syncStandalone(): void {
  const ns = (navigator as Navigator & { standalone?: boolean }).standalone === true
  const mm = window.matchMedia?.('(display-mode: standalone)').matches === true
  standalone.value = ns || mm
}

/**
 * 当前是否停在某篇笔记上（4.3.4 沉浸模式的触发前提）。
 *
 * 【第二十七轮】从 `ref` + `router.afterEach(syncRoute)` 改成 `computed`：
 * 那条 `afterEach` 注册后**从不注销**（`onBeforeUnmount` 里没有对应移除），
 * 组件一旦被卸载，回调仍持有已销毁组件的 ref 继续写值。`computed` 跟着响应式
 * 依赖（`route`）走，既不需要手工同步，也没有生命周期泄漏。
 */
const onNote = computed(() => route.path.startsWith('/note/'))

// ── 4.3.4 沉浸模式：阅读时自动隐藏，点击屏幕重新显示 ─────────────────────
//
// 自动隐藏的条件是**闲置**（一段时间没有任何指针 / 滚动活动），不是"一进预览
// 就藏"：后者会让用户刚点开一篇笔记就看不到导航栏，以为是 bug。
// 显示条件是"任何活动"——4.3.4 原文写的是"点击屏幕中央"，但"只在正中央点击
// 才管用"是个无法发现的隐藏规则（用户点偏一点就没反应，只会以为坏了），
// 故放宽为任意交互，效果与原文一致且可发现。
const hidden = ref(false)
let idleTimer: number | null = null
const IDLE_MS = 3000

function scheduleHide(): void {
  if (idleTimer !== null) clearTimeout(idleTimer)
  idleTimer = window.setTimeout(() => {
    idleTimer = null
    if (onNote.value) hidden.value = true
  }, IDLE_MS)
}

function wake(): void {
  if (hidden.value) hidden.value = false
  scheduleHide()
}

function onScroll(): void {
  // 4.3.1：向下滚动隐藏、向上滚动显示（只处理滚动方向，不重置闲置计时）。
  const y = window.scrollY || document.documentElement.scrollTop || 0
  if (y > lastY + 8) hidden.value = true
  else if (y < lastY - 8) hidden.value = false
  lastY = y
}
let lastY = 0

// 4.8 的"位置 3 = 新建"：单击新建、长按快速捕获（4.3.1）。
// 长按的**视觉反馈**（按钮放大）由 CSS 的 `.fab-press` 承担，触觉反馈
// （`navigator.vibrate`，Android 支持、iOS 不支持）作为可选增强。
const fabPressed = ref(false)
const fabEl = ref<HTMLElement | null>(null)
let unbindLongPress: (() => void) | null = null

function newNote(): void {
  window.dispatchEvent(new CustomEvent('gnote:command', { detail: { id: 'note.new' } }))
}
function quickCapture(): void {
  // 触觉反馈：`vibrate` 在 iOS Safari 上不存在，故做存在性判断而不是直接调。
  const nav = navigator as Navigator & { vibrate?: (p: number | number[]) => boolean }
  if (typeof nav.vibrate === 'function') nav.vibrate(15)
  window.dispatchEvent(new CustomEvent('gnote:command', { detail: { id: 'capture' } }))
}

onMounted(() => {
  syncStandalone()
  window.addEventListener('resize', syncStandalone)
  // 捕获阶段：滚动发生在内层容器（列表 / 编辑器），冒泡阶段收不到。
  window.addEventListener('scroll', onScroll, true)
  window.addEventListener('pointerdown', wake)
  scheduleHide()
  if (fabEl.value) {
    unbindLongPress = onLongPress(fabEl.value, () => {
      fabPressed.value = true
      quickCapture()
      window.setTimeout(() => (fabPressed.value = false), 220)
    })
  }
})

onBeforeUnmount(() => {
  window.removeEventListener('resize', syncStandalone)
  window.removeEventListener('scroll', onScroll, true)
  window.removeEventListener('pointerdown', wake)
  if (idleTimer !== null) clearTimeout(idleTimer)
  unbindLongPress?.()
})

watch(onNote, (v) => {
  if (!v && hidden.value) hidden.value = false
  if (v) scheduleHide()
})

function goList(): void {
  void router.push({ path: '/' })
}
function openSearch(): void {
  window.dispatchEvent(new CustomEvent('gnote:command', { detail: { id: 'search' } }))
}
function openMenu(): void {
  window.dispatchEvent(new Event('gnote:open-sidebar'))
}
function gotoTasks(): void {
  void router.push({ path: '/tasks' })
}
</script>

<template>
  <!-- 4.3.1：底部导航栏 56px，FAB 随导航栏一起隐藏 -->
  <nav
    class="mtb"
    :class="{ 'mtb-hidden': hidden, 'mtb-standalone': standalone }"
    aria-label="底部导航"
  >
    <button
      type="button"
      class="mtb-btn"
      :class="{ 'mtb-on': activeTab === 'list' }"
      :aria-current="activeTab === 'list' ? 'page' : undefined"
      aria-label="笔记列表"
      @click="goList"
    >
      <FileText :size="20" />
      <span class="mtb-txt">列表</span>
    </button>
    <button type="button" class="mtb-btn" aria-label="搜索" @click="openSearch">
      <Search :size="20" />
      <span class="mtb-txt">搜索</span>
    </button>

    <!-- 位置 3：FAB（单击新建 / 长按快速捕获） -->
    <button
      ref="fabEl"
      type="button"
      class="mtb-fab"
      :class="{ 'fab-press': fabPressed }"
      aria-label="新建笔记（长按为快速捕获）"
      title="新建笔记；长按 = 快速捕获"
      @click="newNote"
    >
      <Plus :size="22" />
    </button>

    <button
      type="button"
      class="mtb-btn"
      :class="{ 'mtb-on': activeTab === 'tasks' }"
      :aria-current="activeTab === 'tasks' ? 'page' : undefined"
      aria-label="任务"
      @click="gotoTasks"
    >
      <CheckCheck :size="20" />
      <span class="mtb-txt">任务</span>
    </button>
    <button type="button" class="mtb-btn" aria-label="菜单" @click="openMenu">
      <Menu :size="20" />
      <span class="mtb-txt">菜单</span>
    </button>
  </nav>
</template>

<style scoped>
/*
 * 【移动优先】基础态（< 600px）即显示；≥ 840px 隐藏（4.2：Tablet Landscape
 * 起侧边栏可固定，不再是移动端形态）。
 *
 * 4.5：底部导航栏高度 56px。
 */
.mtb {
  position: fixed;
  left: 0;
  right: 0;
  bottom: 0;
  z-index: var(--z-drawer, 100);
  display: flex;
  align-items: center;
  justify-content: space-around;
  height: 56px;
  /* 普通网页：除 safe-area 外再留出浏览器工具栏的高度（4.3.1 表格第 2 行） */
  padding-bottom: calc(env(safe-area-inset-bottom, 0px) + 44px);
  padding-top: 0;
  box-sizing: content-box;
  background: var(--c-surface);
  border-top: 1px solid var(--c-border);
  transition: transform var(--transition);
}
/* 已安装（standalone）：没有浏览器工具栏，抬升后即为最终值 */
.mtb.mtb-standalone {
  padding-bottom: env(safe-area-inset-bottom, 0px);
}

/* 4.3.1：向下滚动 / 闲置时隐藏（只走 transform，不引起重排） */
.mtb.mtb-hidden {
  transform: translateY(calc(100% + env(safe-area-inset-bottom, 0px)));
}

.mtb-btn {
  flex: 1 1 0;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 2px;
  height: 56px;
  border: 0;
  background: transparent;
  color: var(--c-muted);
  font-size: var(--fs-12);
  cursor: pointer;
}
.mtb-btn:active {
  color: var(--c-text);
}
/*
 * 【第二十七轮】当前位置（4.3.1 的"我要知道自己在哪"）。
 *
 * 颜色 + 字重**两条通道**同时表达，不只靠颜色：色觉障碍用户与深色主题下
 * 单靠色相区分不可靠；`aria-current="page"` 给读屏第三条通道。
 * 必须写在 `:active` 之后 —— 两者特异性相同（都是两个类级选择器），
 * 靠顺序决胜，否则点按瞬间当前项会被按成普通文字色。
 */
.mtb-btn.mtb-on {
  color: var(--c-accent);
  font-weight: 600;
}
.mtb-txt {
  font-size: var(--fs-12);
}

/*
 * FAB：圆形浮动按钮，抬升 `env(safe-area-inset-bottom)` 以免被 iOS 手势条遮挡
 * （4.3.1 原文）。4.5 触摸目标 ≥ 48px，取 52px。
 */
.mtb-fab {
  flex: 0 0 auto;
  width: 52px;
  height: 52px;
  margin-top: -22px;
  display: flex;
  align-items: center;
  justify-content: center;
  border: 0;
  border-radius: 50%;
  background: var(--c-accent);
  color: var(--c-on-accent, #fff);
  box-shadow: 0 2px 8px rgba(0, 0, 0, 0.25);
  cursor: pointer;
  transition: transform 120ms ease;
}
/* 4.3.1：长按需有视觉反馈（按钮放大） */
.mtb-fab.fab-press {
  transform: scale(1.18);
}

/* 4.6：尊重"减少动效" */
@media (prefers-reduced-motion: reduce) {
  .mtb,
  .mtb-fab {
    transition: none;
  }
}

@media (min-width: 840px) {
  .mtb {
    display: none;
  }
}
</style>
