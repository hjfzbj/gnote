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
    /** 语义角色：属性候选是 dialog，动作菜单是 menu，选择列表是 listbox。 */
    role?: 'dialog' | 'menu' | 'listbox'
  }>(),
  { minWidth: 240, maxWidth: 340, align: 'start', label: '', role: 'dialog' },
)

const emit = defineEmits<{ (e: 'close'): void }>()

const el = ref<HTMLElement | null>(null)
/**
 * 实算坐标与可用高度；`up` 只用于换箭头方向与圆角朝向。
 *
 * 【第十轮】`sheet`：≤600px 时改为**底部抽屉**形态。窄屏上锚定浮层有两个
 * 硬伤：① 锚点常在屏幕右缘，浮层被钳到 8px 边距后只剩一条窄带；
 * ② 系统键盘弹出后 `innerHeight` 变小，浮层会被推到可视区外。
 * Material 3 与 iOS HIG 对 compact width 的下拉/菜单一致规定为底部 sheet，
 * 宽度 = 视口宽 − 两侧安全边距、底部对齐、内部滚动。
 */
const pos = ref({ left: 0, top: 0, width: 0, maxHeight: 320, up: false, sheet: false })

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
  // 窄屏：底部 sheet，宽度吃满视口，不再按锚点定位。
  if (vw <= 600) {
    pos.value = {
      left: EDGE,
      top: 0,
      width: vw - EDGE * 2,
      maxHeight: Math.max(MIN_ROOM, Math.round(vh * 0.6)),
      up: false,
      sheet: true,
    }
    return
  }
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
  pos.value = { left, top, width, maxHeight, up, sheet: false }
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

/**
 * 【第十轮 · 下拉框无障碍】ARIA 菜单 / listbox 的键盘模型。
 *
 * 此前只有 Esc：键盘用户打开「展开全部」菜单或标签候选后，Tab 能逐项走，
 * 但方向键完全无效 —— 而 `role="menu"` / `role="listbox"` 的**契约**就是
 * ↑/↓ 移动、Home/End 跳首尾、Enter 激活（WAI-ARIA Authoring Practices）。
 * 缺这层时读屏会宣布"菜单"，实际操作却要 Tab 出浮层才能到下一项。
 * 只对 menu / listbox 生效：属性候选那种 `role="dialog"` 里有输入框，
 * 抢方向键会破坏文本编辑。
 */
function menuItems(): HTMLElement[] {
  if (!el.value) return []
  return Array.from(
    el.value.querySelectorAll<HTMLElement>('[role="menuitem"], [role="option"]'),
  ).filter((n) => !n.hasAttribute('disabled') && n.getAttribute('aria-disabled') !== 'true')
}
function onKey(e: KeyboardEvent): void {
  if (!props.open) return
  if (e.key === 'Escape') {
    e.preventDefault()
    emit('close')
    // 焦点归还触发控件：否则菜单关掉后焦点掉到 body，键盘用户丢位置。
    props.anchor?.focus?.()
    return
  }
  if (props.role !== 'menu' && props.role !== 'listbox') return
  const items = menuItems()
  if (!items.length) return
  const cur = items.indexOf(document.activeElement as HTMLElement)
  let next = -1
  if (e.key === 'ArrowDown') next = cur < 0 ? 0 : (cur + 1) % items.length
  else if (e.key === 'ArrowUp') next = cur < 0 ? items.length - 1 : (cur - 1 + items.length) % items.length
  else if (e.key === 'Home') next = 0
  else if (e.key === 'End') next = items.length - 1
  else return
  e.preventDefault()
  items[next].focus()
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
      :class="{ 'pop-up': pos.up, 'pop-sheet': pos.sheet }"
      :role="role"
      :aria-label="label"
      :style="{
        left: `${pos.left}px`,
        top: pos.sheet ? undefined : `${pos.top}px`,
        bottom: pos.sheet ? '8px' : undefined,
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
/*
 * ≤600px：底部 sheet（坐标由 place() 给出，这里只补形态）。
 * 圆角比桌面锚定浮层大一档、阴影高一档 —— 它是"从底部抬起的一张纸"，
 * 不是"贴着按钮的小卡片"；底部内边距让最后一枚菜单项不压在手势条下。
 */
.pop-sheet {
  border-radius: var(--radius-lg);
  box-shadow: var(--shadow-3);
  padding-bottom: max(var(--sp-2), env(safe-area-inset-bottom, 0px));
}
</style>
