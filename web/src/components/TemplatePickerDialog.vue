<script setup lang="ts">
// 4.11 模板管理的**应用入口**：新建笔记 → "从模板"（M3.8 第 5 批）。
//
// 分工（5.15.3 / 5.2.4）：
//   · **本组件只负责"选哪份模板"** —— 列表 + 预览 + 确认；
//   · **变量替换与新建在调用方**（NoteListView）完成：5.2.4 明写"替换时机：
//     用户选择模板新建笔记时，前端立即替换"，且替换需要知道"新笔记建在哪个
//     文件夹"（`{{folder}}）与标题（`{{title}}`）—— 这两个上下文只有调用方有。
//
// 为什么不内联在列表页里：新建入口在中间栏顶部（320px 宽），而模板预览需要
// 至少 400px 的正文区；做成模态框才能在两个尺寸下都成立。
import { computed, onMounted, ref } from 'vue'
import { X } from '@lucide/vue'
import { api, ApiRequestError } from '../api/client'
import type { Template } from '@shared/types'
import { pushToast } from '../ui/toast'

const props = defineProps<{
  /** 调用方（列表页）的收窄上下文，仅用于预览里提示"将建在何处"。 */
  folderName?: string
}>()
const emit = defineEmits<{
  (e: 'pick', t: Template): void
  (e: 'close'): void
}>()

const templates = ref<Template[]>([])
const activeId = ref<number | null>(null)
const loading = ref(false)
const errorText = ref('')

async function load(): Promise<void> {
  loading.value = true
  errorText.value = ''
  try {
    const r = await api.getList<Template[]>('/api/templates')
    templates.value = (r as { data?: Template[] }).data ?? []
    if (activeId.value === null && templates.value.length > 0) activeId.value = templates.value[0].id
  } catch (e) {
    errorText.value = e instanceof ApiRequestError ? e.message : '加载失败'
    pushToast('模板加载失败', 'error')
  } finally {
    loading.value = false
  }
}

onMounted(() => {
  void load()
})

const active = computed(() => templates.value.find((t) => t.id === activeId.value) ?? null)

function onKeydown(e: KeyboardEvent): void {
  if (e.key === 'Escape') {
    e.preventDefault()
    emit('close')
  }
}
</script>

<template>
  <div class="tp-mask" @click.self="emit('close')">
    <div
      class="tp-dialog"
      role="dialog"
      aria-modal="true"
      aria-label="从模板新建"
      @keydown="onKeydown"
    >
      <header class="tp-head">
        <h2>从模板新建</h2>
        <p class="tp-where">
          将建在{{ props.folderName ? `「${props.folderName}」` : '默认位置（未收窄文件夹）' }}
        </p>
        <!-- 【第四十七轮 · 图标统一】`✕` 字符改为 lucide `X`，与全站其他关闭按钮同源。 -->
        <button type="button" class="tp-close" aria-label="关闭" @click="emit('close')">
          <X :size="16" />
        </button>
      </header>

      <div class="tp-body">
        <aside class="tp-list" aria-label="模板列表">
          <p v-if="loading" class="tp-hint">加载中…</p>
          <p v-else-if="errorText" class="tp-error" role="alert">{{ errorText }}</p>
          <p v-else-if="templates.length === 0" class="tp-hint">还没有模板</p>
          <ul v-else>
            <li v-for="t in templates" :key="t.id">
              <button
                type="button"
                class="tp-item"
                :class="{ on: activeId === t.id }"
                :aria-current="activeId === t.id"
                @click="activeId = t.id"
                @dblclick="emit('pick', t)"
              >
                <span class="tp-item-name">{{ t.name }}</span>
                <span v-if="t.isBuiltin" class="tp-badge">内置</span>
              </button>
            </li>
          </ul>
        </aside>

        <section class="tp-preview" aria-label="模板预览">
          <p v-if="active === null" class="tp-hint">在左侧选择一份模板</p>
          <pre v-else class="tp-pre">{{ active.content }}</pre>
        </section>
      </div>

      <footer class="tp-foot">
        <button type="button" class="tp-btn" @click="emit('close')">取消</button>
        <button
          type="button"
          class="tp-btn primary"
          :disabled="active === null"
          @click="active && emit('pick', active)"
        >
          用此模板新建
        </button>
      </footer>
    </div>
  </div>
</template>

<style scoped>
.tp-mask {
  position: fixed;
  inset: 0;
  z-index: var(--z-modal, 1000);
  display: flex;
  align-items: center;
  justify-content: center;
  /* 全站唯一的模态遮罩色（tokens.css）。纯 alpha，不含模糊。 */
  background: var(--scrim, rgb(0 0 0 / 45%));
}
.tp-dialog {
  position: relative;
  display: flex;
  flex-direction: column;
  width: min(640px, calc(100vw - 48px));
  height: min(480px, calc(100vh - 48px));
  border: 1px solid var(--c-border);
  border-radius: var(--radius-md);
  background: var(--c-surface);
  box-shadow: var(--shadow-3, 0 16px 48px rgba(0, 0, 0, 0.24));
  overflow: hidden;
}
.tp-head {
  position: relative;
  padding: 16px 48px 12px 20px;
  border-bottom: 1px solid var(--c-border);
}
.tp-head h2 {
  margin: 0;
  font-size: var(--fs-16);
  color: var(--c-text);
}
.tp-where {
  margin: 4px 0 0;
  font-size: var(--fs-12);
  color: var(--c-muted);
}
.tp-close {
  position: absolute;
  top: 12px;
  right: 12px;
  /* 图标形态（第四十七轮）：`✕` 字符改用 lucide `X` 后，必须显式居中 ——
   * 字符时代靠按钮 UA 的 `text-align: center` 居中，SVG 是替换元素，
   * 默认按基线对齐，垂直方向会偏下。 */
  display: flex;
  align-items: center;
  justify-content: center;
  width: var(--tap-min);
  height: var(--tap-min);
  border: 0;
  background: transparent;
  color: var(--c-muted);
  cursor: pointer;
  border-radius: var(--radius-sm);
}
.tp-close:hover {
  color: var(--c-text);
  background: var(--c-hover);
}
.tp-body {
  flex: 1 1 auto;
  min-height: 0;
  display: flex;
}
.tp-list {
  flex: 0 0 200px;
  overflow-y: auto;
  border-right: 1px solid var(--c-border);
  padding: 8px;
}
.tp-list ul {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
}
.tp-item {
  display: flex;
  align-items: center;
  gap: 6px;
  width: 100%;
  padding: 8px 10px;
  border: 0;
  border-radius: var(--radius-xs);
  background: transparent;
  color: var(--c-text);
  font-size: var(--fs-14);
  text-align: left;
  cursor: pointer;
}
.tp-item:hover {
  background: var(--c-hover);
}
.tp-item.on {
  background: var(--c-hover);
  /* 【第十四轮】激活态不靠字重（P313/P314 同一纪律）：模板行是"标题 + 描述"
     的 grid，字重变化会让每行重新量宽 ⇒ 列表真重排。 */
}
.tp-item-name {
  flex: 1 1 auto;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.tp-badge {
  flex: 0 0 auto;
  font-size: var(--fs-12);
  color: var(--c-muted);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-xs);
  padding: 0 4px;
}
.tp-preview {
  flex: 1 1 auto;
  min-width: 0;
  overflow: auto;
  padding: 12px 16px;
}
.tp-pre {
  margin: 0;
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  font-size: var(--fs-12);
  line-height: 1.6;
  white-space: pre-wrap;
  word-break: break-word;
  color: var(--c-text);
}
.tp-hint,
.tp-error {
  font-size: var(--fs-14);
  color: var(--c-muted);
}
.tp-error {
  color: var(--c-danger, #d33);
}
.tp-foot {
  flex: 0 0 auto;
  display: flex;
  justify-content: flex-end;
  gap: 8px;
  padding: 12px 16px;
  border-top: 1px solid var(--c-border);
}
.tp-btn {
  min-height: var(--tap-min);
  padding: 0 14px;
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
  background: var(--c-surface);
  color: var(--c-text);
  font-size: var(--fs-14);
  cursor: pointer;
}
.tp-btn.primary {
  border-color: var(--c-accent);
  background: var(--c-accent);
  color: var(--c-on-accent);
}
.tp-btn:disabled {
  opacity: 0.6;
  cursor: default;
}
</style>
