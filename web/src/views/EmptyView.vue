<script setup lang="ts">
// 4.4.1 右侧视图容器的**空态**：未选中任何笔记时的默认视图。
//
// 【方案书第 15 章审查补录】三栏骨架补入 M3.1（第 1 批）后，右侧视图容器在
// 未打开笔记时必须有一个明确取值 —— 空白容器会被当成"页面坏了"，与真 bug
// 无法区分。按 4.12 的空状态规范：一句说明。
//
// 【入口统一】这里原先还有一个"新建笔记"按钮，与中间栏顶部那枚、欢迎引导那枚
// 凑成**三处入口**：同一个动作出现三次，且出现的组合随"是否有笔记 / 当前筛选"
// 变化（新建一篇后本按钮与欢迎引导同时消失），用户据此以为新建失败了。
// 现收成**中间栏顶部那一枚常驻按钮**，此处只留说明并把主操作指过去 ——
// 主操作在一个视图里只应有一处（4.1 第 5 条）。
</script>

<template>
  <div class="empty">
    <p class="empty-text">从中间栏选择一篇笔记，或点击列表顶部的「+」新建一篇。</p>
  </div>
</template>

<style scoped>
.empty {
  flex: 1 1 auto;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 16px;
  color: var(--c-muted);
}
.empty-text {
  margin: 0;
  font-size: var(--fs-14);
}
</style>
