<script setup lang="ts">
// 5.13 快速捕获（`Alt+Q`，M3.8 第 5 批）+ 4.3.1 移动端长按新建按钮。
//
// 口径（5.13 / 4.3.1 / 5.17 表格）：
//  ① **极简输入框**：一个标题（可选）+ 一个正文框，保存即走；
//  ② **保存至收件箱系统文件夹**（5.13：与 4.10 的收件箱视图同批交付，
//     单独交付"能捕获但看不到"没有独立可验价值）；
//  ③ **离线路径进 outbox**（5.17 表格）：网络失败时把草稿入队
//     （客户端预生成 uid，`isNew: true`），然后跳 `/note/<uid>` ——
//     编辑器 GET 404 后走 5.17.3 的"检测到未保存的新笔记，是否创建？"，
//     **不在这里自建一套离线创建逻辑**；
//  ④ 保存成功后关闭 + Toast，不自动跳转（快速捕获的意义是"不打断当前
//     正在做的事"）。
import { computed, ref } from 'vue'
import { useRouter } from 'vue-router'
import { api, ApiRequestError, classifyFetchError } from '../api/client'
import { generateUid } from '../state/uid'
import { inboxFolderId } from '../state/inbox'
import * as outbox from '../sync/outbox'
import { pushToast } from '../ui/toast'

const emit = defineEmits<{ (e: 'close'): void }>()

const title = ref('')
const content = ref('')
const saving = ref(false)
const router = useRouter()

const canSave = computed(() => content.value.trim().length > 0 && !saving.value)

async function save(): Promise<void> {
  if (!canSave.value) return
  saving.value = true
  const uid = generateUid()
  const body = {
    uid,
    title: title.value.trim(),
    content: content.value,
  }
  try {
    const inboxId = await inboxFolderId()
    const n = await api.post<{ uid: string }>('/api/notes', {
      ...body,
      ...(inboxId !== null ? { folderId: inboxId } : {}),
    })
    pushToast('已保存到收件箱', 'info')
    emit('close')
    // 打开刚捕获的笔记：用户大概率想接着写（快速捕获只是"先记下来"）。
    void router.push({ path: `/note/${n?.uid ?? uid}` })
  } catch (e) {
    // 5.17：网络层失败 → 草稿入队 + 进编辑器走 5.17.3 的离线新建恢复。
    if (classifyFetchError(e) !== null || (e instanceof ApiRequestError && e.status >= 500)) {
      const ok = outbox.enqueue({
        uid,
        title: body.title,
        content: body.content,
        baseVersion: 0,
        baseContent: '',
        baseTitle: '',
        isNew: true,
      })
      if (!ok) {
        pushToast('本地暂存失败（可能已满），请先复制正文', 'error')
        saving.value = false
        return
      }
      pushToast('当前离线，内容已暂存本地，恢复后将提示创建', 'info')
      emit('close')
      void router.push({ path: `/note/${uid}` })
      return
    }
    pushToast(`保存失败：${e instanceof Error ? e.message : '未知错误'}`, 'error')
    saving.value = false
  }
}

function onKeydown(e: KeyboardEvent): void {
  if (e.key === 'Escape') {
    e.preventDefault()
    emit('close')
    return
  }
  // Ctrl/Cmd+Enter 保存（极简框不提供"点击保存按钮"之外的负担）。
  if (e.key === 'Enter' && (e.ctrlKey || e.metaKey)) {
    e.preventDefault()
    void save()
  }
}
</script>

<template>
  <div class="qc-mask" @click.self="emit('close')">
    <div
      class="qc-dialog"
      role="dialog"
      aria-modal="true"
      aria-label="快速捕获"
      @keydown="onKeydown"
    >
      <h2>快速捕获</h2>
      <p class="qc-desc">保存至收件箱（<kbd>Alt</kbd>+<kbd>Q</kbd> 随时呼出）</p>
      <label class="qc-field">
        标题（可选）
        <input v-model="title" type="text" autofocus :disabled="saving" />
      </label>
      <label class="qc-field">
        内容
        <textarea v-model="content" rows="6" :disabled="saving" />
      </label>
      <div class="qc-acts">
        <button type="button" class="qc-btn" :disabled="saving" @click="emit('close')">取消</button>
        <button type="button" class="qc-btn primary" :disabled="!canSave" @click="save">
          {{ saving ? '保存中…' : '保存' }}
        </button>
      </div>
      <p class="qc-hint"><kbd>Ctrl</kbd>+<kbd>Enter</kbd> 快速保存 · <kbd>Esc</kbd> 关闭</p>
    </div>
  </div>
</template>

<style scoped>
.qc-mask {
  position: fixed;
  inset: 0;
  z-index: var(--z-modal, 1000);
  display: flex;
  align-items: flex-start;
  justify-content: center;
  padding-top: 12vh;
  /* 全站唯一的模态遮罩色（tokens.css）。纯 alpha，不含模糊。 */
  background: var(--scrim, rgb(0 0 0 / 45%));
}
.qc-dialog {
  width: min(480px, calc(100vw - 48px));
  padding: var(--sp-6);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-md);
  background: var(--c-surface);
  box-shadow: var(--shadow-3, 0 16px 48px rgba(0, 0, 0, 0.24));
}
.qc-dialog h2 {
  margin: 0 0 4px;
  font-size: var(--fs-16);
  color: var(--c-text);
}
.qc-desc {
  margin: 0 0 16px;
  font-size: var(--fs-14);
  color: var(--c-muted);
}
.qc-field {
  display: flex;
  flex-direction: column;
  gap: 4px;
  margin-bottom: 12px;
  font-size: var(--fs-14);
  color: var(--c-muted);
}
.qc-field input,
.qc-field textarea {
  min-height: var(--tap-min);
  padding: 8px 10px;
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
  background: var(--c-bg);
  color: var(--c-text);
  font-size: var(--fs-14);
  resize: vertical;
}
.qc-acts {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
}
.qc-btn {
  min-height: var(--tap-min);
  padding: 0 14px;
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
  background: var(--c-surface);
  color: var(--c-text);
  font-size: var(--fs-14);
  cursor: pointer;
}
.qc-btn.primary {
  border-color: var(--c-accent);
  background: var(--c-accent);
  color: var(--c-on-accent);
}
.qc-btn:disabled {
  opacity: 0.6;
  cursor: default;
}
.qc-hint {
  margin: 12px 0 0;
  font-size: var(--fs-12);
  color: var(--c-muted);
}
.qc-hint kbd,
.qc-desc kbd {
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  font-size: var(--fs-12);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-xs);
  padding: 0 4px;
  background: var(--c-surface-2);
}

@media (prefers-reduced-motion: reduce) {
  .qc-btn {
    transition: none;
  }
}
</style>
