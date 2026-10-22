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

import { onBeforeUnmount, onMounted, ref, watch } from 'vue'

interface MenuItem {
  key: string
  text: string
  /** 未落地的项：给出批次说明，不做"点了没反应"的假入口。 */
  hint?: string
  danger?: boolean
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
/** 视口内翻转后的实际坐标：贴边弹出会被裁掉，看不全等于没有。 */
const pos = ref({ left: 0, top: 0 })

function place(): void {
  const w = el.value?.offsetWidth ?? 180
  const h = el.value?.offsetHeight ?? 0
  const left = props.x + w > window.innerWidth ? Math.max(0, props.x - w) : props.x
  const top = props.y + h > window.innerHeight ? Math.max(0, props.y - h) : props.y
  pos.value = { left, top }
}

/*
 * 参数类型是 **`Event` 而不是 `MouseEvent`**：这个函数同时挂在 `mousedown`
 * 与 `resize` 上（`resize` 时菜单要重新贴边或收起），而 `resize` 的监听者
 * 签名是 `(e: UIEvent)` —— 写 `MouseEvent` 会让 `addEventListener('resize', …)`
 * 的类型对不上（`vue-tsc` 报 TS2769）。函数体只用到 `e.target`，`Event` 足够。
 */
function onDocDown(e: Event): void {
  if (!props.open) return
  if (el.value && e.target instanceof Node && el.value.contains(e.target)) return
  emit('close')
}

function onKey(e: KeyboardEvent): void {
  if (!props.open) return
  if (e.key === 'Escape') emit('close')
}

watch(() => [props.open, props.x, props.y], () => {
  if (props.open) requestAnimationFrame(place)
})

onMounted(() => {
  document.addEventListener('mousedown', onDocDown)
  window.addEventListener('keydown', onKey)
  window.addEventListener('resize', onDocDown)
})

onBeforeUnmount(() => {
  document.removeEventListener('mousedown', onDocDown)
  window.removeEventListener('keydown', onKey)
  window.removeEventListener('resize', onDocDown)
})

function pick(item: MenuItem): void {
  emit('select', item.key)
  emit('close')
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
      <button
        v-for="it in items"
        :key="it.key"
        class="ctx-item"
        :class="{ 'ctx-danger': it.danger }"
        type="button"
        role="menuitem"
        :title="it.hint ?? it.text"
        @click="pick(it)"
      >
        {{ it.text }}
      </button>
    </div>
  </Teleport>
</template>

<style scoped>
.ctx {
  position: fixed;
  z-index: 400;
  min-width: 168px;
  /*
   * 【M3 第 4 批 · 响应式 · 第三轮】补**高度上限 + 滚动**。
   *
   * 上面的翻转逻辑只在"菜单超出视口时把 left/top 翻到另一侧"，但翻到 top=0 之后
   * 若菜单**本身比视口还高**，它仍然溢出屏幕底部 —— 项目多了（如笔记右键菜单
   * 有十余项）在手机竖屏上必然发生，且溢出部分是**点不到的**（fixed 定位 + 屏幕外）。
   *
   * 用 `100dvh` 而不是 `100vh`：移动端浏览器地址栏收放会让 vh 与实际可视高度
   * 不一致，`dvh` 才是当前真实可视高度（`vh` 在 iOS Safari 上取值偏大，正是
   * "菜单底部一截点不到"的典型成因）。
   * 减 16px 留上下各 8px 边距，与翻转逻辑的 `Math.max(0, ...)` 不冲突。
   */
  max-height: calc(100dvh - 16px);
  overflow-y: auto;
  overscroll-behavior: contain;
  padding: var(--sp-1);
  background: var(--c-surface);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-md);
  box-shadow: var(--shadow-2);
  display: flex;
  flex-direction: column;
  gap: 1px;
}
.ctx-item {
  display: block;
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
</style>
