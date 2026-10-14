<script setup lang="ts">
// 3.1 冲突弹窗：**必须提供三个出口**。
//
// 为什么必须有"另存为副本"：本方案无 OT / CRDT，冲突只能靠用户二选一，而
// 二选一意味着必有一方的编辑成果消失——"放弃我的"这一侧从未成功 PUT 过，因此
// 不在版本历史里，一旦丢弃就是无任何痕迹的永久丢失。先保证两边都还在，再谈取舍。
import { onBeforeUnmount, onMounted, ref } from 'vue'
import { api } from '../api/client'
import type { ConflictPayload } from '../sync/save'

const props = defineProps<{ payload: ConflictPayload | null }>()
const emit = defineEmits<{
  (e: 'resolve', action: 'mine' | 'copy' | 'theirs'): void
  (e: 'close'): void
}>()

const confirmingDrop = ref(false)

function keepMine(): void {
  emit('resolve', 'mine')
}

async function saveAsCopy(): Promise<void> {
  const p = props.payload
  if (!p) return
  // 零后端改动：复用已有的 POST /api/notes。
  await api.post('/api/notes', {
    title: `${p.localTitle || p.title}（冲突副本）`,
    content: p.localContent,
  })
  emit('resolve', 'copy')
}

function dropMine(): void {
  emit('resolve', 'theirs')
}

// 4.12：模态框 `Esc` 关闭。
//
// 关闭**不等于裁决**：冲突不会因为关掉弹窗而消失。调用方收到 close 后会把载荷
// 还回 pending，状态栏的"版本冲突 · 点击解决"继续可点 —— 否则用户关一次就再也
// 打不开这个弹窗，冲突永远无法解决。
function onKeydown(e: KeyboardEvent): void {
  if (e.key === 'Escape') {
    e.preventDefault()
    emit('close')
  }
}

onMounted(() => window.addEventListener('keydown', onKeydown))
onBeforeUnmount(() => window.removeEventListener('keydown', onKeydown))
</script>

<template>
  <div v-if="payload" class="mask" role="dialog" aria-modal="true">
    <div class="dialog">
      <h3 class="title">笔记已在其他设备被修改</h3>
      <p class="hint">服务端版本 v{{ payload.serverVersion }}，你的修改尚未保存。</p>

      <div class="cols">
        <div class="col">
          <div class="col-head">服务端最新</div>
          <pre class="body">{{ payload.serverContent }}</pre>
        </div>
        <div class="col">
          <div class="col-head">我的修改</div>
          <pre class="body">{{ payload.localContent }}</pre>
        </div>
      </div>

      <div v-if="!confirmingDrop" class="acts">
        <button class="btn primary" type="button" @click="keepMine">保留我的修改</button>
        <button class="btn" type="button" @click="saveAsCopy">另存为副本</button>
        <button class="btn danger" type="button" @click="confirmingDrop = true">放弃我的修改</button>
      </div>

      <div v-else class="confirm">
        <p class="warn">你的修改将被丢弃且无法恢复，是否先另存为副本？</p>
        <div class="acts">
          <!-- 默认焦点在"取消" -->
          <button ref="cancelBtn" class="btn" type="button" @click="confirmingDrop = false">
            取消
          </button>
          <button class="btn" type="button" @click="saveAsCopy">另存为副本</button>
          <button class="btn danger" type="button" @click="dropMine">仍要放弃</button>
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.mask {
  position: fixed;
  inset: 0;
  background: rgba(0, 0, 0, 0.45);
  display: flex;
  align-items: center;
  justify-content: center;
  z-index: 100;
}
.dialog {
  background: var(--c-surface);
  border: 1px solid var(--c-border);
  border-radius: 8px;
  padding: 20px;
  width: min(880px, 92vw);
  max-height: 84vh;
  overflow: auto;
}
.title {
  margin: 0 0 4px;
  font-size: 16px;
}
.hint {
  margin: 0 0 12px;
  color: var(--c-muted);
  font-size: 13px;
}
.cols {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 12px;
}
.col-head {
  font-size: 12px;
  color: var(--c-muted);
  margin-bottom: 4px;
}
.body {
  margin: 0;
  max-height: 320px;
  overflow: auto;
  background: var(--c-bg);
  border: 1px solid var(--c-border);
  border-radius: 4px;
  padding: 8px;
  font-size: 12px;
  white-space: pre-wrap;
}
.acts {
  display: flex;
  gap: 8px;
  margin-top: 16px;
  flex-wrap: wrap;
}
.btn {
  border: 1px solid var(--c-border);
  background: transparent;
  color: var(--c-text);
  border-radius: 4px;
  padding: 6px 12px;
  cursor: pointer;
  font-size: 13px;
}
.btn.primary {
  border-color: var(--c-accent);
  background: var(--c-accent);
  color: #fff;
}
.btn.danger {
  border-color: var(--c-danger);
  color: var(--c-danger);
}
.warn {
  margin: 12px 0 0;
  color: var(--c-danger);
  font-size: 13px;
}
</style>
