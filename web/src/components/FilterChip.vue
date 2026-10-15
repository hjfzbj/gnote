<script setup lang="ts">
// 4.10：筛选 chip 的**唯一实现**。
//
// 方案书原文（搜索面板的收窄交互）：「组件与中间栏的筛选器**复用同一套**
// （样式、交互、选中态一致），不另写一份。」
//
// 此前 `.chip` 是 NoteListView 的 scoped 样式，搜索面板要用只能抄一份 ——
// 抄完必然漂移：改了列表的选中态颜色，搜索面板还是旧的那套，而两处都是
// "筛选器"，用户会当成两个不同的东西。提到组件里，样式与语义只有一份。

interface Props {
  /** 显示文案。 */
  text: string
  /** 是否选中。 */
  on: boolean
  /** 4.5 桌面端按钮最小高度 36px —— chip 由 padding 撑到该高度。 */
  disabled?: boolean
  /**
   * chip 的语义角色。
   *
   * 列表那一行是"单选切换视图口径"，用 `role="tab"`（父级 role="tablist"）；
   * 搜索面板顶部那一行是"收窄条件"，用 `aria-pressed` 的开关语义。
   * 二者**不能混用**：给开关挂 tab 角色会让读屏把它念成"标签页"，
   * 用户按下去却只是在加一个筛选条件。
   */
  role?: 'tab' | 'toggle'
  title?: string
}

const props = withDefaults(defineProps<Props>(), {
  disabled: false,
  role: 'toggle',
  title: '',
})

const emit = defineEmits<{ (e: 'click'): void }>()
</script>

<template>
  <button
    class="chip"
    :class="{ 'chip-on': props.on }"
    type="button"
    :role="props.role"
    :aria-selected="props.role === 'tab' ? props.on : undefined"
    :aria-pressed="props.role === 'toggle' ? props.on : undefined"
    :disabled="props.disabled"
    :title="props.title || props.text"
    @click="emit('click')"
  >
    <slot>{{ props.text }}</slot>
  </button>
</template>

<style scoped>
/* 4.6：圆角用容器档（16px），字号 14，颜色一律走语义变量（不写死色值）。 */
.chip {
  padding: var(--sp-1) var(--sp-3);
  font-size: var(--fs-14);
  color: var(--c-muted);
  background: var(--c-surface);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-lg);
  white-space: nowrap;
  transition: color var(--transition), border-color var(--transition);
}
.chip:hover:not(:disabled) {
  color: var(--c-text);
}
/*
 * 选中态：文字提亮 + 边框变强调色。
 * 不用背景填充 —— 深色主题下"实心块 + 白字"对比度会掉到 AA 以下，
 * 而描边强调在两个主题下都稳定（4.6 对比度一行）。
 */
.chip-on {
  color: var(--c-text);
  border-color: var(--c-accent);
}
.chip:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}
</style>
