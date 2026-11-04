<script setup lang="ts">
// 7.6 锚定浮层（第七十六轮）。
//
// ── 为什么必须有这个组件 ────────────────────────────────────────────────
//
// 属性面板（`.pp`）是一个 `overflow-y: auto` 的**滚动容器**。原来的标签/图标
// 选择器是面板内的**内联块**（`position: static`），一展开就把下面每一节往下推：
// 实测展开标签选择器使 `.pp` 的 `scrollHeight` 从 877 涨到 1146（+269px），
// 「笔记本」「图标」「封面」「别名」「自定义属性」五节整体位移 270px 以上。
//
// 用户报的正是这件事："控件的隐藏与弹出导致整个面板的内容伸缩，要确认没有
// 重排重绘等性能问题"。弹层把面板推高，浏览器必须重排**整棵面板子树**，
// 而面板里的 `<select>`、`<img>`、多行输入都是重排代价较高的节点。
//
// 行业口径（Notion 的属性选择器、Obsidian 的属性候选、Bear 的标签建议）一致是
// **浮层**：贴着触发控件弹出，覆盖在内容之上，**不改变宿主容器的布局** ——
// 面板高度、滚动位置、下方各节坐标全部不动，浏览器只需要绘制浮层本身。
//
// ── 为什么 Teleport + fixed ─────────────────────────────────────────────
//
// 浮层若留在 `.pp` 内：① 它是滚动容器，浮层一旦长于面板可视区就被**裁剪**
// （且 `overflow-y: auto` 会把 x 轴也算成 auto，双向裁）；② 面板的祖先
// `.shell-main` 带 `contain: layout paint`，`position: fixed` 后代会被它以
// 包含块处理并一起裁剪。两条都只能靠"搬到 body 下 + 视口坐标"解决。
//
// 定位全部来自触发控件的 `getBoundingClientRect()`，并做两件事：
//   · 横向钳在视口内（面板贴右边时向左挤）；
//   · 纵向**下方放不下就向上翻**，并把可用高度算成 `maxHeight` 交给内容滚动。
// 这样"标签很多"时被撑开的是浮层内部的滚动区，而不是面板。

import { nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'

const props = withDefaults(
  defineProps<{
    open: boolean
    /** 触发控件（浮层的锚点）。为 null 时不渲染（ref 尚未落位）。 */
    anchor: HTMLElement | null
    /** 浮层宽度下限（默认按锚点宽度算）。 */
    minWidth?: number
    /** 浮层宽度上限：属性面板只有 300 多像素宽，再宽就变成一堵墙。 */
    maxWidth?: number
    align?: 'start' | 'end'
    label?: string
    /** 语义角色：属性候选是 dialog，动作菜单是 menu（第七十七轮补）。 */
    role?: 'dialog' | 'menu'
  }>(),
  { minWidth: 240, maxWidth: 340, align: 'start', label: '', role: 'dialog' },
)

const emit = defineEmits<{ (e: 'close'): void }>()

const el = ref<HTMLElement | null>(null)
/** 实算坐标与可用高度；`up` 只用于换箭头方向与圆角朝向。 */
const pos = ref({ left: 0, top: 0, width: 0, maxHeight: 320, up: false })

const EDGE = 8
const GAP = 6
/** 纵向可用高度下限：低于这个值就不值得就地展开，宁可贴边（仍可滚动）。 */
const MIN_ROOM = 140

function place(): void {
  const a = props.anchor
  const box = el.value
  if (!a || !box) return
  const r = a.getBoundingClientRect()
  const vw = window.innerWidth
  const vh = window.innerHeight
  const width = Math.min(Math.max(props.minWidth, r.width), Math.min(props.maxWidth, vw - EDGE * 2))
  let left = props.align === 'end' ? r.right - width : r.left
  left = Math.min(Math.max(EDGE, left), Math.max(EDGE, vw - width - EDGE))
  const roomBelow = vh - r.bottom - GAP - EDGE
  const roomAbove = r.top - GAP - EDGE
  // 内容真实高度（受上一次 maxHeight 限制时用 scrollHeight 才对）
  const want = Math.max(box.offsetHeight, box.scrollHeight)
  const up = want > roomBelow && roomAbove > roomBelow
  const maxHeight = Math.max(MIN_ROOM, up ? roomAbove : roomBelow)
  const top = up
    ? Math.max(EDGE, r.bottom - GAP - Math.min(want, maxHeight))
    : Math.min(r.bottom + GAP, Math.max(EDGE, vh - MIN_ROOM))
  pos.value = { left, top, width, maxHeight, up }
}

/** 尺寸变化（候选列表变长/变短）也要重算可用高度，否则会出现"半截浮层"。 */
let ro: ResizeObserver | null = null

function onDocDown(e: Event): void {
  if (!props.open) return
  const t = e.target
  if (!(t instanceof Node)) return
  if (el.value?.contains(t)) return
  // 点在锚点上不算"外面"：锚点自己会切换开关，交给它处理，否则会关掉又被开回来。
  if (props.anchor?.contains(t)) return
  emit('close')
}

function onKey(e: KeyboardEvent): void {
  if (!props.open) return
  if (e.key === 'Escape') {
    e.preventDefault()
    emit('close')
  }
}

const onViewportChange = (): void => {
  if (props.open) place()
}

watch(
  () => props.open,
  (v) => {
    if (!v) return
    void nextTick(() => {
      place()
      // 字体加载 / 列表渲染完成的下一帧尺寸才稳定。
      requestAnimationFrame(place)
    })
  },
)

onMounted(() => {
  document.addEventListener('pointerdown', onDocDown, true)
  window.addEventListener('keydown', onKey)
  window.addEventListener('resize', onViewportChange)
  // capture=true：`.pp` 自身的滚动也要触发重定位（浮层跟着锚点走）。
  window.addEventListener('scroll', onViewportChange, true)
  ro = new ResizeObserver(() => {
    if (props.open) place()
  })
  if (el.value) ro.observe(el.value)
})

onBeforeUnmount(() => {
  document.removeEventListener('pointerdown', onDocDown, true)
  window.removeEventListener('keydown', onKey)
  window.removeEventListener('resize', onViewportChange)
  window.removeEventListener('scroll', onViewportChange, true)
  ro?.disconnect()
  ro = null
})

// 浮层是 v-if 挂载的：挂上之后才拿得到元素，故每次打开都重新 observe。
watch(el, (v, old) => {
  if (old) ro?.unobserve(old)
  if (v) {
    ro?.observe(v)
    place()
  }
})
</script>

<template>
  <Teleport to="body">
    <div
      v-if="open"
      ref="el"
      class="pop"
      :class="{ 'pop-up': pos.up }"
      :role="role"
      :aria-label="label"
      :style="{
        left: `${pos.left}px`,
        top: `${pos.top}px`,
        width: `${pos.width}px`,
        maxHeight: `${pos.maxHeight}px`,
      }"
    >
      <slot />
    </div>
  </Teleport>
</template>

<style scoped>
/*
 * 浮层本体。
 *
 * `position: fixed` 是**功能性的**：它逃离 `.pp` 的滚动裁剪与 `.shell-main` 的
 * `contain: paint`。坐标全由 `place()` 实算，故这里不写任何默认 left/top。
 *
 * 高度由外部的 `maxHeight` 控制，内部滚动交给内容自己的列表容器 —— 也就是
 * "标签再多，长的是浮层内部，不是面板"。
 */
.pop {
  position: fixed;
  z-index: 320;
  display: flex;
  flex-direction: column;
  min-width: 0;
  padding: var(--sp-2);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-md);
  background: var(--c-surface);
  box-shadow: var(--shadow-2);
  overflow-y: auto;
  overscroll-behavior: contain;
}
</style>
