<script setup lang="ts">
// 4.4.3.1 桌面端右键菜单（必须有）。
//
// 【方案书第 15 章审查补录】4.4.3.1 此前**未被 15.4 任何子阶段认领**
// （M3.5 只写了 4.4.2.5 / 4.4.3.2），而 4.4.3.1 明文"桌面端必须有等价入口，
// 否则复制、合并、移动、彻底删除、版本历史这些只有菜单里才有的操作在桌面端
// 无路可走"。现补入 **M3.5（第 4 批）**，与同属 4.4.3 的信息面板同批收口。
//
// 本组件是**受控**的：只渲染 items 并回抛 key，不含任何业务分支。
// 菜单内容由各挂载点自己给（笔记列表项 / 编辑器选区 / 文件夹树节点 / 标签 /
// 预览区图片各有一张表，见 4.4.3.1），这样新增挂载点不必改本组件。
//
// 【第六十五轮】支持一级子菜单。
//
// 动因：编辑器的「⋯」里"导出 PDF / 导出 Word / 下载 .md"三项并列，占了整整三行
// 却只是同一件事的三个格式。行业口径（Notion 的 ⋯ → Export ▸、macOS 的
// File ▸ Export ▸、VS Code 的 Share ▸）都是**一个入口 + 一个格式列表**。
//
// 【第六十六轮 · 修 bug】子菜单被屏幕截断、hover 上去什么都没有。
//
// 根因不在翻转逻辑，而在**裁剪**：`.ctx` 为了"菜单比视口高时能滚动"设了
// `max-height + overflow-y: auto`。按 CSS 规范，一个轴不是 `visible` 时另一个
// 轴会被**计算成 auto** —— 于是 `.ctx` 成了双向裁剪的滚动容器，而当时的子菜单是
// `.ctx-row` 里 `position: absolute; left: 100%` 的后代：它整个落在父容器的
// padding box 之外，**一个像素都不显示**。加多少翻转判定都救不回来（越界判定的
// 前提是元素先能被看见）。
//
// 修法按浮层库（Radix / floating-ui / VS Code）的通行做法：**让子菜单脱离裁剪链**。
//   · 滚动只留给内层 `.ctx-body`（`.ctx` 恢复 overflow: visible）；
//   · 子菜单改为 `.ctx-body` 的**兄弟节点** + `position: fixed`，坐标由被点击 /
//     悬停那一行的 `getBoundingClientRect()` 实算 —— 既逃出裁剪，也不再受
//     "父菜单已经贴边所以再放一个子菜单会越界"的连累；
//   · 上下左右四个方向都做钳制（子菜单比视口高时自己滚），贴右边缘向左翻。

import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'

interface MenuItem {
  key: string
  text: string
  /** 未落地的项：给出批次说明，不做"点了没反应"的假入口。 */
  hint?: string
  danger?: boolean
  /** 子菜单（一级）。有子项的父项**不**回抛 select —— 它只是一个分组标题。 */
  children?: { key: string; text: string; hint?: string }[]
}

const props = withDefaults(
  defineProps<{
    open: boolean
    x: number
    y: number
    items: MenuItem[]
  }>(),
  { open: false },
)

const emit = defineEmits<{
  (e: 'select', key: string): void
  (e: 'close'): void
}>()

const el = ref<HTMLElement | null>(null)
const subEl = ref<HTMLElement | null>(null)
/** 视口内翻转后的实际坐标：贴边弹出会被裁掉，看不全等于没有。 */
const pos = ref({ left: 0, top: 0 })
/** 当前展开的子菜单所属父项的 key（null = 没有子菜单展开）。 */
const subKey = ref<string | null>(null)
/** 子菜单的实算坐标（fixed，相对视口）。 */
const subPos = ref({ left: 0, top: 0 })
/** 子菜单是否向左翻（菜单贴右边缘时为真）。只用于箭头方向。 */
const subFlip = ref(false)
/** 子菜单定位锚点：展开时那一行。 */
let subAnchor: HTMLElement | null = null

const subItem = computed<MenuItem | null>(() => {
  if (subKey.value === null) return null
  return props.items.find((i) => i.key === subKey.value && i.children?.length) ?? null
})

const EDGE = 8
const GAP = 4

function place(): void {
  const w = el.value?.offsetWidth ?? 180
  const h = el.value?.offsetHeight ?? 0
  const left = props.x + w > window.innerWidth ? Math.max(0, props.x - w) : props.x
  const top = props.y + h > window.innerHeight ? Math.max(0, props.y - h) : props.y
  pos.value = { left, top }
}

/**
 * 把子菜单放到锚点行的右侧（右侧放不下就翻到左侧），纵向钳在视口内。
 *
 * 必须先 `await nextTick()` 才有真实宽高：用估计宽度定坐标，长文案（"以 PDF 格式
 * 导出"）会比估计宽，翻转判定就会在最后 20px 上判错。
 */
function placeSub(): void {
  const a = subAnchor
  if (!a || !subEl.value) return
  const r = a.getBoundingClientRect()
  const w = subEl.value.offsetWidth
  const h = subEl.value.offsetHeight
  let left = r.right + GAP
  let flip = false
  if (left + w > window.innerWidth - EDGE) {
    left = r.left - w - GAP
    flip = true
    if (left < EDGE) left = EDGE
  }
  // 纵向：默认与父项顶部对齐（-5px 抵消父菜单的内边距），超出下边缘则上移。
  const want = r.top - 5
  const top = h >= window.innerHeight - EDGE * 2 ? EDGE : Math.min(Math.max(EDGE, want), window.innerHeight - h - EDGE)
  subFlip.value = flip
  subPos.value = { left, top }
}

/** 参数是 `Event` 而非 `MouseEvent`：它同时挂在 `mousedown` 与 `resize` 上。 */
function onDocDown(e: Event): void {
  if (!props.open) return
  if (el.value && e.target instanceof Node && el.value.contains(e.target)) return
  emit('close')
}

function onKey(e: KeyboardEvent): void {
  if (!props.open) return
  if (e.key === 'Escape') {
    // 先收子菜单，再关菜单：一次 Escape 把整屏弹层全清掉会让人失去上下文。
    if (subKey.value !== null) subKey.value = null
    else emit('close')
  }
}

function onResize(): void {
  if (!props.open) return
  place()
  if (subKey.value !== null) placeSub()
}

watch(
  () => [props.open, props.x, props.y],
  () => {
    if (props.open) requestAnimationFrame(place)
    else subKey.value = null
  },
)

// 子菜单挂上去之后才知道真实尺寸，故定位必须在 DOM 更新之后。
watch(subKey, () => {
  if (subKey.value !== null) void nextTick().then(placeSub)
})

onMounted(() => {
  document.addEventListener('mousedown', onDocDown)
  window.addEventListener('keydown', onKey)
  window.addEventListener('resize', onResize)
})

onBeforeUnmount(() => {
  document.removeEventListener('mousedown', onDocDown)
  window.removeEventListener('keydown', onKey)
  window.removeEventListener('resize', onResize)
})

function pick(item: MenuItem): void {
  emit('select', item.key)
  emit('close')
}

/**
 * 展开某个父项的子菜单。
 *
 * 锚点从**事件目标**取，不用 `querySelector` 反查：父菜单可能正在滚动，
 * 反查要按 key 拼选择器（key 里有 `export` 这类安全字符，但不值得赌）。
 */
function openSub(key: string, anchor: HTMLElement | null): void {
  subAnchor = anchor
  subKey.value = key
}

function onRowEnter(it: MenuItem, e: MouseEvent): void {
  if (it.children && it.children.length > 0) {
    openSub(it.key, (e.currentTarget as HTMLElement) ?? null)
  } else {
    // 指针移到没有子菜单的行：收起，避免两个子菜单同时挂在屏上。
    subKey.value = null
  }
}

function onRowClick(it: MenuItem, e: MouseEvent): void {
  if (!it.children || it.children.length === 0) {
    pick(it)
    return
  }
  // 触屏没有 hover，点击也要能开；再点一次收起。
  if (subKey.value === it.key) subKey.value = null
  else openSub(it.key, (e.currentTarget as HTMLElement).parentElement ?? null)
}

/**
 * 选中子项：子项没有 danger / children 语义，转成 MenuItem 后走同一条回抛路径。
 */
function pickChild(c: { key: string; text: string; hint?: string }): void {
  emit('select', c.key)
  emit('close')
}

/** 父菜单自身滚动了：子菜单坐标随即失效，直接收起（与 macOS 菜单一致）。 */
function closeSub(): void {
  if (subKey.value !== null) subKey.value = null
}
</script>

<template>
  <!--
    Teleport 到 body：菜单挂在 SidebarNav / NoteListView 里，而侧边栏在 ≤1080px
    是 `transform: translateX(-100%)` 的抽屉。变换后的祖先会篡夺 `position: fixed`
    的包含块，菜单会被定位到屏幕外（与 ConfirmDialog 同源，见那里的说明）。
    菜单的 left/top 取自 `clientX/clientY`（视口坐标），Teleport 后语义正好对上。
  -->
  <Teleport to="body">
    <div
      v-if="open"
      ref="el"
      class="ctx"
      role="menu"
      :style="{ left: `${pos.left}px`, top: `${pos.top}px` }"
    >
      <!-- 滚动容器。子菜单**不能**放在它里面（会被裁剪），见文件头。 -->
      <div class="ctx-body" @scroll.passive="closeSub">
        <div v-for="it in items" :key="it.key" class="ctx-row" @mouseenter="onRowEnter(it, $event)">
          <button
            class="ctx-item"
            :class="{ 'ctx-danger': it.danger, 'ctx-has-sub': it.children && it.children.length > 0 }"
            type="button"
            role="menuitem"
            :aria-haspopup="it.children && it.children.length > 0 ? 'menu' : undefined"
            :aria-expanded="it.children && it.children.length > 0 ? subKey === it.key : undefined"
            :title="it.hint ?? it.text"
            @click="onRowClick(it, $event)"
          >
            <span class="ctx-text">{{ it.text }}</span>
            <span
              v-if="it.children && it.children.length > 0"
              class="ctx-arrow"
              aria-hidden="true"
              >{{ subFlip ? '‹' : '›' }}</span
            >
          </button>
        </div>
      </div>
      <!--
        子菜单：`.ctx-body` 的兄弟节点 + fixed 定位。放在滚动容器里必被裁剪
        （父容器两个轴的 overflow 都会被计算成 auto），这是第 66 轮修的 bug。
      -->
      <div
        v-if="subItem"
        ref="subEl"
        class="ctx-sub"
        role="menu"
        :style="{ left: `${subPos.left}px`, top: `${subPos.top}px` }"
      >
        <button
          v-for="c in subItem.children"
          :key="c.key"
          class="ctx-item"
          type="button"
          role="menuitem"
          :title="c.hint ?? c.text"
          @click="pickChild(c)"
        >
          {{ c.text }}
        </button>
      </div>
    </div>
  </Teleport>
</template>

<style scoped>
.ctx {
  position: fixed;
  z-index: 400;
  min-width: 168px;
  /*
   * 这里**不能**有 overflow / max-height（第六十六轮）。滚动交给 `.ctx-body`：
   * 一旦本元素是滚动容器，子菜单（无论 absolute 还是 fixed 之外的普通后代）都会被
   * 裁在 padding box 里 —— "hover 导出什么都不出现"就是这个。
   */
  padding: var(--sp-1);
  background: var(--c-surface);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-md);
  box-shadow: var(--shadow-2);
}
/*
 * 滚动容器。高度上限按 `100dvh` 而不是 `100vh`：移动端地址栏收放会让 vh 与实际
 * 可视高度不一致（iOS Safari 上 vh 偏大，正是"菜单底部一截点不到"的成因）。
 * 减掉自身 padding（上下各 `--sp-1`）与上下各 8px 边距。
 */
.ctx-body {
  display: flex;
  flex-direction: column;
  gap: 1px;
  max-height: calc(100dvh - 16px - 2 * var(--sp-1));
  overflow-y: auto;
  overscroll-behavior: contain;
}
.ctx-row {
  display: block;
}
.ctx-item {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  width: 100%;
  border: 0;
  background: transparent;
  color: var(--c-text);
  text-align: left;
  padding: 6px 10px;
  border-radius: var(--radius-xs);
  font-size: var(--fs-14);
  line-height: 20px;
  min-height: var(--tap-min);
  cursor: pointer;
  white-space: nowrap;
  /* 【响应式审查】菜单项文字过长时截断，不撑破菜单宽度。 */
  overflow: hidden;
  text-overflow: ellipsis;
}
.ctx-item:hover {
  background: var(--c-hover);
}
.ctx-danger {
  color: var(--c-danger);
}
.ctx-text {
  flex: 1 1 auto;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
}
/* 带子菜单的项：右侧一个细箭头（与 macOS / VS Code 的子菜单指示一致）。 */
.ctx-arrow {
  flex: 0 0 auto;
  color: var(--c-muted);
  font-size: var(--fs-14);
  line-height: 1;
}
/*
 * 子菜单。fixed 是**功能性的**而不是顺手写的：它是逃出 `.ctx-body` 裁剪的唯一
 * 方式（fixed 元素的包含块是视口，不参与祖先的 overflow 裁剪）。坐标全由
 * `placeSub()` 实算，故这里不写 left/top 的默认值，也不做 `left: 100%` 的翻转。
 */
.ctx-sub {
  position: fixed;
  z-index: 401;
  min-width: 152px;
  max-height: calc(100dvh - 16px);
  overflow-y: auto;
  overscroll-behavior: contain;
  display: flex;
  flex-direction: column;
  gap: 1px;
  padding: var(--sp-1);
  background: var(--c-surface);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-md);
  box-shadow: var(--shadow-2);
}
</style>
