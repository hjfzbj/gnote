<script setup lang="ts">
// 4.4.1 右侧视图容器的**空态**：未选中任何笔记时的默认视图。
//
// 【方案书第 15 章审查补录】三栏骨架补入 M3.1（第 1 批）后，右侧视图容器在
// 未打开笔记时必须有一个明确取值 —— 空白容器会被当成"页面坏了"，与真 bug
// 无法区分。按 4.12 的空状态规范：一句说明 + 一个主操作（新建笔记）。

import { useRouter } from 'vue-router'
import { api, ApiRequestError } from '../api/client'
import { pushToast } from '../ui/toast'

const router = useRouter()

/** 4.4.1：容器默认视图是编辑器，空态提供直达入口。 */
async function createNote(): Promise<void> {
  try {
    const r = await api.post<{ uid: string }>('/api/notes', { title: '', content: '' })
    if (r?.uid) void router.push({ path: `/note/${r.uid}` })
  } catch (e) {
    pushToast(e instanceof ApiRequestError ? e.message || '新建失败' : '新建失败', 'error')
  }
}
</script>

<template>
  <div class="empty">
    <p class="empty-text">选择一篇笔记，或新建一篇开始写作。</p>
    <button class="empty-btn" type="button" @click="createNote">新建笔记</button>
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
  font-size: 14px;
}
.empty-btn {
  border: 1px solid var(--c-border);
  background: transparent;
  color: var(--c-text);
  border-radius: 6px;
  padding: 8px 16px;
  min-height: 36px;
  cursor: pointer;
  font-size: 13px;
}
</style>
