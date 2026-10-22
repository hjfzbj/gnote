<script setup lang="ts">
// 4.4.3.1 右键菜单里"移动到…" / "合并至…"的目标选择。
//
// 这两个动作的共同点：菜单**不能直接完成**（要先选一个目标），而下拉子菜单
// 在右键菜单里会带来"移动鼠标跨过兄弟项即关闭"的经典问题。故走模态选择。
//
// 4.12：遮罩点击与 `Esc` 都要能关闭，且**必须有取消** —— 合并是不可逆动作，
// 没有出口的对话框等于把用户锁死在一次误操作里。

import { onBeforeUnmount, onMounted, ref, watch } from 'vue'

interface PickOption {
  key: string
  text: string
}

const props = defineProps<{
  open: boolean
  title: string
  options: PickOption[]
  confirmText?: string
}>()

const emit = defineEmits<{
  (e: 'pick', key: string): void
  (e: 'close'): void
}>()

const picked = ref<string | null>(null)

function onKey(e: KeyboardEvent): void {
  if (props.open && e.key === 'Escape') emit('close')
}

// ── 4.12 + 4.13：焦点进入并在关闭后归还 ────────────────────────────────
//
// 【第四轮代码审查补录】此前只有 `Esc`，没有焦点管理。4.13 明写"模态框焦点
// 不逃逸（`Esc` 关闭并归还焦点）"。
//
// 焦点默认落在**取消**（4.12：破坏性操作的主按钮为危险色、默认焦点在取消）。
// 本组件的两个用途（合并至… / 移动到… / 改色）中，合并不可逆（5.2：源笔记
// 进回收站），误触发的代价不对称，故默认停在取消。
const boxEl = ref<HTMLElement | null>(null)
let prevFocus: HTMLElement | null = null

function focusIn(): void {
  prevFocus = document.activeElement as HTMLElement | null
  const cancel = boxEl.value?.querySelector<HTMLElement>('.pick-btn')
  ;(cancel ?? boxEl.value)?.focus()
}

function restoreFocus(): void {
  prevFocus?.focus?.()
  prevFocus = null
}

// 本组件是**常驻挂载**的（遮罩层用 v-if 控制显隐），故焦点管理挂在
// `open` 的变化上，而不是 onMounted —— 后者只在组件创建时跑一次。
// 4.12：模态框打开时**锁滚动**。挂在 `open` 上（本组件是常驻挂载的，
// 挂 onMounted 等于没做 —— 第 4 轮处理焦点管理时已踩过一次）。
let prevBodyOverflow = ''

watch(
  () => props.open,
  (v) => {
    if (v) {
      prevBodyOverflow = document.body.style.overflow
      document.body.style.overflow = 'hidden'
      requestAnimationFrame(focusIn)
    } else {
      document.body.style.overflow = prevBodyOverflow
      restoreFocus()
    }
  },
)

onMounted(() => window.addEventListener('keydown', onKey))
onBeforeUnmount(() => {
  window.removeEventListener('keydown', onKey)
  // 带遮罩关闭时兜底解锁：否则组件被卸载而 body 还留着 overflow: hidden。
  if (props.open) document.body.style.overflow = prevBodyOverflow
  restoreFocus()
})

function confirm(): void {
  if (!picked.value) return
  emit('pick', picked.value)
  emit('close')
}
</script>

<template>
  <!--
    Teleport 到 body：本组件挂在 SidebarNav 里，而侧边栏在 ≤1080px 是
    `transform: translateX(-100%)` 的抽屉 —— 变换后的祖先会篡夺 `position: fixed`
    的包含块，让整个遮罩层被定位到屏幕外（与 ConfirmDialog 同源，见那里的说明）。
  -->
  <Teleport to="body">
    <div v-if="open" class="pick-mask" @click.self="emit('close')">
      <div ref="boxEl" class="pick" role="dialog" aria-modal="true" :aria-label="title" tabindex="-1">
        <p class="pick-title">{{ title }}</p>
        <ul class="pick-list">
          <li v-for="o in options" :key="o.key">
            <label class="pick-item">
              <input v-model="picked" type="radio" :value="o.key" />
              <span class="pick-text">{{ o.text }}</span>
            </label>
          </li>
        </ul>
        <div v-if="options.length === 0" class="pick-empty">暂无可选目标</div>
        <div class="pick-acts">
          <button class="pick-btn" type="button" @click="emit('close')">取消</button>
          <button
            class="pick-btn pick-primary"
            type="button"
          :disabled="!picked"
          @click="confirm"
        >
          {{ confirmText ?? '确定' }}
        </button>
        </div>
      </div>
    </div>
  </Teleport>
</template>

<style scoped>
.pick-mask {
  position: fixed;
  inset: 0;
  background: rgba(0, 0, 0, 0.45);
  display: flex;
  align-items: center;
  justify-content: center;
  /* 4.6：模态 1000。 */
  z-index: var(--z-modal, 1000);
}
.pick {
  background: var(--c-surface);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-md);
  width: min(420px, 92vw);
  /*
   * 【第五轮】`70dvh`：移动端地址栏 / 软键盘会改变可视高度，`vh` 按大视口取值，
   * 抽屉会伸到可视区之外。先写 vh 作旧浏览器回退。
   */
  max-height: 70vh;
  max-height: 70dvh;
  display: flex;
  flex-direction: column;
  padding: var(--sp-4);
}
.pick-title {
  margin: 0 0 var(--sp-2);
  font-size: var(--fs-14);
}
.pick-list {
  list-style: none;
  margin: 0;
  padding: 0;
  overflow-y: auto;
  flex: 1 1 auto;
  min-height: 0;
}
.pick-item {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: var(--sp-2);
  min-height: 32px;
  border-radius: var(--radius-xs);
  cursor: pointer;
  font-size: var(--fs-14);
}
.pick-item:hover {
  background: var(--c-hover, var(--c-border));
}
.pick-text {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.pick-empty {
  color: var(--c-muted);
  font-size: var(--fs-14);
  padding: 8px 6px;
}
.pick-acts {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
  margin-top: 12px;
}
.pick-btn {
  border: 1px solid var(--c-border);
  background: transparent;
  color: var(--c-text);
  border-radius: var(--radius-xs);
  padding: 6px 14px;
  min-height: var(--tap-min);
  cursor: pointer;
  font-size: var(--fs-14);
}
.pick-primary:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}
</style>
