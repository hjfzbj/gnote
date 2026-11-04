<script setup lang="ts">
// 4.12 通用反馈组件：**确认对话框**（全局唯一，任何页面不得自造）。
//
// 用途：破坏性操作（彻底删除、版本回滚、立即清理附件）。规范要求：
//   1. 必须说明后果；
//   2. 主按钮为**危险色**；
//   3. **默认焦点落在"取消"**；
//   4. 模态框通用行为：打开时锁滚动、`Esc` 关闭、点击遮罩关闭、
//      焦点进入模态框并在关闭后归还（4.12 / 4.13）。
//
// 为什么**不用 `window.confirm`**：
//   1. 按钮文案不可控（原生只有"确定 / 取消"，无法写"彻底删除"这种明确后果的
//      文案，用户点下去才知道自己在做什么）；
//   2. 默认焦点不可控 —— 4.12 明写"默认焦点落在取消"，原生对话框做不到；
//   3. 样式不可控 —— "主按钮为危险色"无法表达；
//   4. 它是**阻塞式**的，会冻结整个主线程（含正在跑的防抖保存）。
//
// 【第十轮】此前项目没有这个组件。4.12 把它列为全局唯一的反馈组件之一，
// 而"彻底删除必须二次确认"又明写在 4.12 与 4.3.2 两处 —— 组件缺位时，
// 这两条要求没有任何载体可以实现。
import { computed, onBeforeUnmount, ref, watch } from 'vue'

const props = defineProps<{
  /** 为 null 时不渲染（与 ConflictDialog 同形态：由调用方持有载荷）。 */
  payload: {
    title: string
    /** 后果说明。4.12：必须说明后果。 */
    detail: string
    /** 主按钮文案（危险动作本身的名字，如"彻底删除"）。 */
    confirmText: string
  } | null
}>()

const emit = defineEmits<{
  (e: 'confirm'): void
  (e: 'close'): void
}>()

const dialogEl = ref<HTMLElement | null>(null)
const cancelEl = ref<HTMLButtonElement | null>(null)

// ── 4.12：打开时锁滚动 ────────────────────────────────────────────────
let prevOverflow = ''
let prevFocus: HTMLElement | null = null

function lockScroll(): void {
  prevOverflow = document.body.style.overflow
  document.body.style.overflow = 'hidden'
}
function unlockScroll(): void {
  document.body.style.overflow = prevOverflow
}

// ── 4.12 + 4.13：焦点进入模态框并在关闭后归还 ──────────────────────────
//
// **默认焦点落在"取消"** —— 4.12 明文。对破坏性操作而言这是唯一安全的默认值：
// 用户按回车时不应该执行一个不可撤销的动作。
function onOpen(): void {
  prevFocus = document.activeElement as HTMLElement | null
  lockScroll()
  document.addEventListener('keydown', onKeydown, true)
  // 等一帧：打开与挂载在同一拍时，按钮尚未进入 DOM。
  window.requestAnimationFrame(() => cancelEl.value?.focus())
}

function onClose(): void {
  document.removeEventListener('keydown', onKeydown, true)
  unlockScroll()
  // 归还焦点：不归还的话读屏用户会被扔回文档开头。
  if (prevFocus && document.contains(prevFocus)) prevFocus.focus()
  prevFocus = null
}

watch(
  () => props.payload,
  (p) => {
    if (p) onOpen()
    else onClose()
  },
  { immediate: true },
)

onBeforeUnmount(() => {
  if (props.payload) onClose()
})

function onKeydown(e: KeyboardEvent): void {
  if (e.key === 'Escape') {
    e.preventDefault()
    e.stopPropagation()
    emit('close')
    return
  }
  // 焦点陷阱：Tab 只在框内循环（4.13：模态框焦点不逃逸）。
  if (e.key === 'Tab' && dialogEl.value) {
    const items = dialogEl.value.querySelectorAll<HTMLElement>(
      'button, [href], input, select, textarea, [tabindex]:not([tabindex="-1"])',
    )
    if (items.length === 0) return
    const first = items[0]
    const last = items[items.length - 1]
    if (!e.shiftKey && document.activeElement === last) {
      e.preventDefault()
      first.focus()
    } else if (e.shiftKey && document.activeElement === first) {
      e.preventDefault()
      last.focus()
    }
  }
}

const open = computed(() => props.payload !== null)
</script>

<template>
  <!--
    【布局修正】模态框必须 Teleport 到 body。

    `position: fixed` 的包含块会被**有 transform / filter / will-change 的祖先**
    篡夺：侧边栏在 ≤1080px 是 `transform: translateX(-100%)` 的抽屉，而本组件
    正是挂在 SidebarNav 里的。实测在 900px 视口下对话框被定位到 left=-264、
    right=-16 —— 整块在屏幕外，用户点"删除文件夹"后看不到任何确认框，
    也点不到"取消"，只能按 Esc。

    Teleport 到 body 之后，fixed 重新以视口为包含块，与祖先怎么变换无关。
    这是模态框的标准做法（Element Plus / Naive / Radix 的 Dialog 全都这么做），
    也顺带覆盖了将来任何"给某个祖先加动画"的改动。
  -->
  <Teleport to="body">
    <div v-if="open" class="cd-mask" @click="emit('close')">
      <div
        ref="dialogEl"
        class="cd-box"
        role="alertdialog"
        aria-modal="true"
        :aria-label="payload?.title ?? '确认'"
        @click.stop
      >
        <h2 class="cd-title">{{ payload?.title }}</h2>
        <!-- 4.12：必须说明后果。 -->
        <p class="cd-detail">{{ payload?.detail }}</p>
        <div class="cd-actions">
          <button ref="cancelEl" type="button" class="cd-btn" @click="emit('close')">取消</button>
          <!-- 4.12：主按钮为危险色。 -->
          <button type="button" class="cd-btn is-danger" @click="emit('confirm')">
            {{ payload?.confirmText }}
          </button>
        </div>
      </div>
    </div>
  </Teleport>
</template>

<style scoped>
/* z-index 走 4.6 的模态档令牌（1000），不写死 —— 第 4 轮的教训：
   写死的值会与 Toast（1100）、右键菜单（400）打架。 */
.cd-mask {
  position: fixed;
  inset: 0;
  z-index: var(--z-modal, 1000);
  display: flex;
  align-items: center;
  justify-content: center;
  /* 全站唯一的模态遮罩色（tokens.css）。纯 alpha，不含模糊。 */
  background: var(--scrim, rgb(0 0 0 / 45%));
  padding: 16px;
}

.cd-box {
  width: min(440px, 100%);
  /*
   * 【M3 第 4 批 · 响应式 · 第五轮】补**高度上限 + 内部滚动**。
   *
   * 遮罩是 `position: fixed; inset: 0` + `align-items: center`。内容一旦高于视口
   * （详情文案长、或手机横屏 844×390 这种矮视口），盒子会**同时向上和向下溢出**，
   * 而遮罩没有滚动能力 —— 溢出部分是**点不到的**。确认按钮正好在最下面，
   * 于是用户看到"确定"却点不到，只能杀掉页面。
   *
   * 用 `dvh` 而不是 `vh`：移动端地址栏收放 / 软键盘弹出时 `vh` 取值偏大，
   * 正是"底部一截点不到"的成因（与右键菜单同一处教训）。扣掉遮罩 16px 内边距。
   */
  max-height: calc(100dvh - 32px);
  overflow-y: auto;
  overscroll-behavior: contain;
  /* 【第二十九轮】对话框是**表面**（paper 下纯白），不是画布：原来用 --c-bg
     会让它在纸白主题里是一块灰板，与全站"浮层=白纸"的语言相反。 */
  background: var(--c-surface);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-lg);
  padding: var(--sp-6);
  box-shadow: var(--shadow-3);
}

.cd-title {
  margin: 0 0 var(--sp-2);
  font-size: var(--fs-16);
  line-height: var(--lh-heading);
  font-weight: 600;
  color: var(--c-text);
}

.cd-detail {
  margin: 0 0 var(--sp-6);
  font-size: var(--fs-14);
  line-height: 1.7;
  color: var(--c-muted);
  white-space: pre-line;
}

.cd-actions {
  display: flex;
  justify-content: flex-end;
  gap: var(--sp-2);
}

.cd-btn {
  min-height: var(--tap-min);
  padding: 0 var(--sp-4);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-md);
  background: var(--c-surface);
  color: var(--c-text);
  font-size: var(--fs-14);
  cursor: pointer;
  transition:
    background-color var(--transition),
    border-color var(--transition);
}
.cd-btn:hover {
  background: var(--c-hover);
}

.cd-btn.is-danger {
  background: var(--c-danger);
  border-color: var(--c-danger);
  color: var(--c-on-danger);
}
.cd-btn.is-danger:hover {
  background: color-mix(in srgb, var(--c-danger) 88%, black);
}

/* 4.13：按钮等非文本控件走全局 :focus-visible 的强调色环（由 tokens.css 统一）。 */
</style>
