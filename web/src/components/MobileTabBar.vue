<script setup lang="ts">
// 4.3.1 底部导航栏（M3.9 第 6 批）：五个位置 + FAB。
//
// 五个位置逐条对应 4.3.1 的表，一个都不能少 —— "任务"是第五章已定义的后端
// 能力，没有入口就等于没实现（4.10 亦把它列为移动端入口）。
//
// **只出现在 < 600px**（4.2：Tablet Portrait 起就是双栏 + 侧边栏抽屉，
// 不再是"底部 tab"这种手机形态）。用 CSS 媒体查询控制显隐，不用 JS 判宽度 ——
// 断点必须只有一个口径（4.14："确需 JS 判定时必须与 CSS 断点取同一数值"），
// 能纯 CSS 就纯 CSS。
//
// ── 【第五十二轮 · 移动端返工】三处推翻 ─────────────────────────────────
//
// ① **不再在任何页面出现**，改为"一级页面才有"。原先是根级无条件挂载，
//    于是**登录页底部也压着一排按钮**（用户实测第一条）：点"列表/任务"被路由
//    守卫弹回来、点"菜单"没有任何外壳可打开 —— 五个里四个死键，剩下一个
//    "登录"页根本用不上的"搜索"。底栏是**导航**，导航只在有去处时成立。
//    现在由 App 按路由判定（`show` prop）：登录 / 首次设置 / 改密 / 打印页
//    与**笔记详情页**一律不渲染。
//
// ② **笔记详情页不再有底栏**。这是"手机端点进一篇笔记，底部两排按钮叠在一起"
//    的根因：App 底栏（101px）+ 编辑器自己的操作栏（56px）= 156px，占掉
//    852px 屏幕的 18%。行业口径一致（Apple Notes / Notion / Bear / Google Docs
//    / 语雀的移动端）：**详情页收起 tab bar**，让文章占满屏。返回走上方的
//    返回箭头，导航回到列表再出现。
//
// ③ **删掉"闲置 3 秒自动隐藏"与"向下滚动隐藏"**。用户原话："手指滚动阅读时，
//    停下来的时候底下一排按钮会自动褪去隐藏"。文档类站点的底栏是**常驻**的
//    （微信读书 / Notion / Bear 只在用户主动进沉浸阅读时才收起 chrome）；
//    定时消失会让用户"想点的时候它正好不在"。真正的沉浸交给编辑器页的
//    显式"沉浸阅读"开关（见 NoteEditorView）。
//
// safe-area（4.3.1）：只留 `env(safe-area-inset-bottom)`。
// **原先写死 `+ 44px` 是错的** —— 那是"普通网页还有一条浏览器工具栏"的估算值，
// 在 Android（`env()` 恒为 0）上白占 44px，底栏实际 101px 高；而 iOS 上的
// 工具栏由 `dvh` / visual viewport 自己处理，不需要这里补。宁可让 iOS Safari
// 在极端情况下压住几像素，也不该让所有 Android 用户永久损失 44px 阅读区。

import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { CheckCheck, FileText, Menu, Plus, Search } from '@lucide/vue'
import { onLongPress } from '../composables/useGestures'
/*
 * 【第五十三轮】「菜单」键改成**开关**。
 *
 * 旧实现只发 `gnote:open-sidebar`（单向），于是同一个键连点两次的净效果是
 * "还是开着"，用户只能去点遮罩才能收起侧边栏 —— 用户原话："底部菜单不具备
 * 切换，它仅能弹出侧边栏，要隐藏必须点击空白处"。
 *
 * 现在直接读写共享状态（`state/drawer.ts`）：点一下开、再点一下关，且按钮
 * 能反映"当前是开着的"（`aria-expanded` + 高亮）。抽屉的所有权仍在 AppShell，
 * 这里只是第二个写入者。
 */
import { drawerOpen, toggleDrawer } from '../state/drawer'

defineProps<{
  /**
   * 是否渲染。
   *
   * 由 App 按路由给出（唯一口径），组件自己不重复判定：两处各判一次，
   * 迟早会出现"底栏显示了但 App.main 没留出空间"这种半截状态。
   */
  show: boolean
}>()

const route = useRoute()
const router = useRouter()

/**
 * 【第二十七轮】底部导航的**当前位置**。
 *
 * 4.3.1 的五个位置里只有两个是"页"（列表 / 任务），其余三个是动作
 * （搜索 / 新建 / 菜单）。位置栏不标当前位置的话，手机用户在任何页面看到的
 * 底栏都一模一样。
 *
 * 【第五十二轮】笔记详情页已经不渲染本组件，故 `list` 不再需要覆盖 `/note/*`
 * —— 那条"下钻保持父级 tab 选中"的规则只对**仍显示 tab bar 的页面**有意义。
 * 九个管理视图由抽屉进入、不属于任何 tab ⇒ 返回 `''`，底栏不假装高亮。
 */
const activeTab = computed<'list' | 'tasks' | ''>(() => {
  if (route.path === '/tasks') return 'tasks'
  if (route.path === '/') return 'list'
  return ''
})

/** 已安装（standalone）判定：safe-area 已由 CSS 承担，这里只留作状态类。 */
const standalone = ref(false)

function syncStandalone(): void {
  const ns = (navigator as Navigator & { standalone?: boolean }).standalone === true
  const mm = window.matchMedia?.('(display-mode: standalone)').matches === true
  standalone.value = ns || mm
}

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
  const nav = navigator as Navigator & { vibrate?: (p: number | number[]) => boolean }
  if (typeof nav.vibrate === 'function') nav.vibrate(15)
  window.dispatchEvent(new CustomEvent('gnote:command', { detail: { id: 'capture' } }))
}

onMounted(() => {
  syncStandalone()
  window.addEventListener('resize', syncStandalone)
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
  unbindLongPress?.()
})

/**
 * 【第五十四轮】「列表」键：**不在首页时跳首页，已在首页时回到列表顶部**。
 *
 * 原先的写法是 `if (route.path !== '/') push('/')` —— 在首页按它什么也不做，
 * 而这个键在首页恰好是高亮的。用户原话："首页底部的最左边一个列表似乎点了
 * 没用，也不能点，一直处于激活状态，看看这个功能是无用呢？还是占位的？"
 *
 * 既不无用也不是占位：它是手机返回"一级页面"的唯一入口（笔记详情页不渲染
 * 底栏）。缺的是第二次点击的语义 —— iOS HIG / Material 3 / Apple Notes /
 * Instagram 一致：再点当前 tab = 回到该 tab 的起点（列表顶部）。
 * 滚动容器在 NoteListView 里，故发一次事件，不把滚动位置搬成共享状态。
 */
function goList(): void {
  if (route.path !== '/') {
    void router.push({ path: '/' })
    return
  }
  window.dispatchEvent(new CustomEvent('gnote:list-top'))
}
function openSearch(): void {
  window.dispatchEvent(new CustomEvent('gnote:command', { detail: { id: 'search' } }))
}
function openMenu(): void {
  toggleDrawer()
}
function gotoTasks(): void {
  if (route.path !== '/tasks') void router.push({ path: '/tasks' })
}
</script>

<template>
  <!-- 4.3.1：底部导航栏 56px，FAB 抬升 22px 探出上缘。 -->
  <nav
    v-if="show"
    class="mtb"
    :class="{ 'mtb-standalone': standalone }"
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
    <button
      type="button"
      class="mtb-btn"
      :class="{ 'mtb-on': drawerOpen }"
      :aria-expanded="drawerOpen"
      aria-controls="gnote-sidebar"
      aria-label="菜单（侧边栏）"
      @click="openMenu"
    >
      <Menu :size="20" />
      <span class="mtb-txt">菜单</span>
    </button>
  </nav>
</template>

<style scoped>
/*
 * 【移动优先】基础态即显示；≥ 600px 隐藏（4.2：Tablet Portrait 起是双栏 +
 * 侧边栏抽屉，底栏不再出现）。
 *
 * 4.5：底部导航栏高度 56px。
 */
.mtb {
  position: fixed;
  left: 0;
  right: 0;
  bottom: 0;
  /*
   * ── 层级（第七十七轮改正）────────────────────────────────────────────
   *
   * 旧写法是 `calc(var(--z-drawer, 100) - 1)`，注释还写着"抽屉打开时必须盖住
   * 底栏" —— 但同一个值被抽屉遮罩也用了，**同值只能按 DOM 顺序决胜负**，而底栏
   * 在 App.vue 里排在 AppShell **之后**，于是实际结果是底栏压在遮罩上、抽屉
   * 与遮罩都盖不住它（用户在原机上看到的就是这个）。
   *
   * 现在底栏占独立一档 90：低于抽屉遮罩（95）与抽屉（100），高于吸顶（10）。
   * 底栏是**常驻 chrome**，不是浮层 —— 任何浮层（抽屉 / 浮层面板 / 模态）都
   * 必须能盖住它，这是这一档存在的唯一理由。
   */
  z-index: var(--z-tabbar, 90);
  display: flex;
  align-items: center;
  justify-content: space-around;
  /*
   * 总高 = 56 + 手势条安全区，**含 1px 上边框**（`border-box`）。
   *
   * 旧实现是 `content-box` + `height: 56` + `border-top: 1px` ⇒ 实际 57px，
   * 而 `App.vue` 那边按 56 / 100 预留 —— 两者差 1px 时最后一张卡片会被压掉
   * 一条边（不报错，只是"总有一点被切住"）。现在几何只有一个数：56。
   */
  box-sizing: border-box;
  height: calc(56px + env(safe-area-inset-bottom, 0px));
  padding-bottom: env(safe-area-inset-bottom, 0px);
  padding-top: 0;
  background: var(--c-surface);
  border-top: 1px solid var(--c-border);
}

.mtb-btn {
  flex: 1 1 0;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 2px;
  /* 撑满导航栏内容区（`border-box` 下是 55px），不写死 56 ——
   * 写死会在有手势条的机型上把按钮顶出可见区 1px。 */
  height: 100%;
  border: 0;
  background: transparent;
  color: var(--c-muted);
  font-size: var(--fs-12);
  cursor: pointer;
  /* Android 点击高亮会整块泛蓝，与"透明底"的形态打架。 */
  -webkit-tap-highlight-color: transparent;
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
  /*
   * 抬起 10px（探出底栏上缘），与 Material 3 的 bottom-app-bar FAB、
   * Notion 移动端的"新建"同一档。
   *
   * 旧写法 `margin-top: -22px` 是给"101px 高"的旧底栏配的：负 margin 在
   * `align-items: center` 下会把元素整体上移一半（≈11px），再叠 22px 的 margin，
   * 实测探出 23px、离底 25px —— 56px 的底栏里看起来像"浮在半空"，
   * 而不是"从栏里长出来"。改用 `transform` 精确给 10px，且不影响布局。
   */
  transform: translateY(-10px);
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
  -webkit-tap-highlight-color: transparent;
}
/* 4.3.1：长按需有视觉反馈（按钮放大）。必须带上 `translateY` ——
 * `transform` 是整条覆盖，只写 `scale` 会让按钮在按下瞬间掉回栏里。 */
.mtb-fab.fab-press {
  transform: translateY(-10px) scale(1.18);
}

/* 4.6：尊重"减少动效" */
@media (prefers-reduced-motion: reduce) {
  .mtb-fab {
    transition: none;
  }
}

@media (min-width: 600px) {
  .mtb {
    display: none;
  }
}
</style>
