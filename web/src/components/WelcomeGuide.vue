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
 * 【第四十四轮 · 指路文案必须指向真实存在的控件】上面那句"点列表顶部的「+」"
 * 在本组件唯一出现的场景里**是假的**：本组件只在"全部笔记 + 无收窄 + 库为空"
 * 时显示，而第四十一轮定稿的"创建属于容器、不属于聚合视图"恰恰把那一枚 `+`
 * 在这个视图里藏了起来（见 NoteListView 的 noCreateEntry）。空库首屏因此是一句
 * "点一个不存在的按钮"，用户第一眼就撞上。
 *
 * 修的是文案不是判据：给空库开例外会让 `+` 在"建完第一篇"时当场消失，
 * 重新制造"入口随数据状态变化"。所以照实指路 —— 侧栏「收件箱」是容器，
 * 那里才有新建；`Alt+N` 则是全局直达（同样落到收件箱）。
 *
 * 5.17.3 的离线草稿兜底已随入口一并迁到唯一入口（`NoteListView.createNoteInScope`）
 * —— 入口搬走了，兜底必须跟着走，否则"统一入口"等于砍掉离线新建能力。
 */
</script>

<template>
  <div class="welcome">
    <h2 class="welcome-title">欢迎使用笔记</h2>
    <p class="welcome-desc">
      还没有任何笔记。点左侧「收件箱」，再点列表顶部的「+」新建第一篇；也可以直接按
      <kbd>Alt</kbd>+<kbd>N</kbd>。
    </p>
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
  line-height: 1.7;
}
/* 键帽：与全站 `.kbd` 同一观感（边框 + 浅底，不抢正文）。 */
.welcome-desc kbd {
  font-family: inherit;
  font-size: var(--fs-12);
  padding: 1px 5px;
  border: 1px solid var(--c-border);
  border-radius: 4px;
  background: var(--c-surface-2);
  color: var(--c-text);
}
</style>
