<script setup lang="ts">
/**
 * 5.13「空状态与引导」+ 15.4「第 3 批补充」。
 *
 * 方案书 5652 明确要求本批以 WelcomeGuide.vue 收口空状态，理由是"否则会出现
 * M3.2 以为归 M3.3、M3.3 以为 M3.2 已做而两头落空"。因此这里不是可选增强，
 * 而是 M3.3 的验收项之一。
 *
 * 4.10 表格：笔记列表空状态为"首次使用 → 欢迎引导（5.13）"，而非占位文案。
 * 5.13 要求"不依赖后端新增字段"——判定"首次使用"只用列表总数，不加表不加列。
 *
 * 【入口统一】这里原先还有一个"创建第一篇笔记"按钮，与中间栏顶部那枚、右侧
 * 空态那枚凑成**三处入口**。后果不是"多两个按钮"，而是入口的**出现与消失**随
 * 数据状态变化：新建一篇后本按钮与右侧空态同时消失，用户据此以为新建失败了。
 * 现收成**中间栏顶部那一枚常驻按钮**，本组件只做 5.13 要求的引导说明。
 *
 * 5.17.3 的离线草稿兜底已随入口一并迁到唯一入口（`NoteListView.createNoteInScope`）
 * —— 入口搬走了，兜底必须跟着走，否则"统一入口"等于砍掉离线新建能力。
 */
</script>

<template>
  <div class="welcome">
    <h2 class="welcome-title">欢迎使用笔记</h2>
    <p class="welcome-desc">还没有任何笔记。点击列表顶部的「+」，创建第一篇。</p>
  </div>
</template>

<style scoped>
.welcome {
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: var(--sp-2);
  padding: var(--sp-6) var(--sp-3);
  text-align: center;
}
.welcome-title {
  margin: 0;
  font-size: var(--fs-20);
  color: var(--c-text);
}
.welcome-desc {
  margin: 0;
  color: var(--c-muted);
  font-size: var(--fs-14);
}
</style>
