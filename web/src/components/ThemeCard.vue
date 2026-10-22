<script setup lang="ts">
// 设置窗体 · 主题缩略卡（4.6.1，第二十轮）。
//
// 为什么单独立项而不是在 SettingsDialog 里 v-for：卡片模板带 8 处内联样式
// 绑定（预览色来自 theme.ts 的 THEMES.preview），在父组件里出现四次
// （跟随系统开 / 关 × 浅 / 深），复制粘贴的模板块必然漂移。抽成组件后
// "改卡片长相"只有一处。
//
// 预览是**静态 swatch**：颜色取自注册表（与 tokens.css 同值），不挂载真实
// 界面副本 —— 六张卡各挂一棵真实 DOM 树的代价远超一次纯 CSS 渲染。
import { Check } from '@lucide/vue'
import { THEMES, type ThemeId } from '../theme'

defineProps<{
  id: ThemeId
  /** 是否当前生效（选中态 = 强调色描边 + 对勾）。 */
  active: boolean
  /** 读屏标签前缀（"浅色主题" / "深色主题" / "浅色时使用" 等）。 */
  labelPrefix: string
}>()

const emit = defineEmits<{
  (e: 'pick', id: ThemeId): void
}>()
</script>

<template>
  <button
    type="button"
    class="tc-card"
    :class="{ 'is-active': active }"
    :aria-pressed="active ? 'true' : 'false'"
    :aria-label="`${labelPrefix}：${THEMES[id].label}`"
    @click="emit('pick', id)"
  >
    <span class="tc-swatch" :style="{ background: THEMES[id].preview.bg }">
      <span class="tc-swatch-side" :style="{ background: THEMES[id].preview.dim }" />
      <span class="tc-swatch-main" :style="{ background: THEMES[id].preview.surface }">
        <span class="tc-line" :style="{ background: THEMES[id].preview.text, width: '70%' }" />
        <span class="tc-line" :style="{ background: THEMES[id].preview.text, width: '52%', opacity: 0.55 }" />
        <span class="tc-line" :style="{ background: THEMES[id].preview.text, width: '60%', opacity: 0.3 }" />
        <span class="tc-dot" :style="{ background: THEMES[id].preview.accent }" />
      </span>
      <span v-if="active" class="tc-check" aria-hidden="true"><Check :size="12" /></span>
    </span>
    <span class="tc-card-name">{{ THEMES[id].label }}</span>
  </button>
</template>

<style scoped>
.tc-card {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 8px;
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
  background: var(--c-surface);
  cursor: pointer;
  text-align: left;
  transition: border-color var(--transition), box-shadow var(--transition);
}
.tc-card:hover {
  border-color: var(--c-accent);
}
.tc-card.is-active {
  border-color: var(--c-accent);
  box-shadow: 0 0 0 1px var(--c-accent);
}
.tc-card-name {
  font-size: var(--fs-12);
  color: var(--c-text);
  text-align: center;
}

/* 缩略卡：静态 mini 应用预览（侧栏 + 正文三行 + 交互点），颜色全走内联 */
.tc-swatch {
  position: relative;
  display: flex;
  height: 64px;
  border: 1px solid var(--c-border);
  border-radius: var(--radius-md);
  overflow: hidden;
}
.tc-swatch-side {
  flex: 0 0 20%;
}
.tc-swatch-main {
  flex: 1 1 auto;
  display: flex;
  flex-direction: column;
  justify-content: center;
  gap: 5px;
  padding: 0 10px;
}
.tc-line {
  height: 4px;
  border-radius: 2px;
}
.tc-dot {
  position: absolute;
  right: 8px;
  bottom: 8px;
  width: 10px;
  height: 10px;
  border-radius: 50%;
}
/* 选中对勾：右上角小圆底，避免压住缩略卡内容 */
.tc-check {
  position: absolute;
  right: 6px;
  top: 6px;
  display: flex;
  align-items: center;
  justify-content: center;
  width: 18px;
  height: 18px;
  border-radius: 50%;
  background: var(--c-accent);
  color: var(--c-on-accent);
}
</style>
