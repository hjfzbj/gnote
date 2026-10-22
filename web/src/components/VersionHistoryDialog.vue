<script setup lang="ts">
// 4.11 版本历史（M3.8 第 5 批）+ 5.9 / 5.9.1 的数据契约。
//
// 口径（4.11 表格 + 5.9.1）：
//  ① **左侧版本列表**（时间倒序，游标分页 `GET /api/notes/:uid/versions`），
//     列表**不含正文**（服务端只回 title / size / createdAt）；
//  ② **右侧与当前版本的 diff**（双栏）：`GET /api/notes/:uid/versions/:vid/diff`
//     返回**两段全文**，diff 在前端算（5.9.1）；支持 `?against=<vid>` 对比
//     任意两个历史版本；
//  ③ 顶部固定提示"保留最近 30 个版本"——**不得承诺 30 天内任意版本可回滚**
//     （5.9：双上限取交集，数量上限通常先触发）；
//  ④ 底部"恢复此版本"**二次确认**（4.12：破坏性操作），恢复前服务端会自动
//     把当前内容存入历史；恢复走乐观锁（5.9 验收 C）。
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { api, ApiRequestError } from '../api/client'
import type { DiffResult, VersionItem } from '@shared/types'
import { diffRows, type DiffRow } from '../markdown/difflines'
import { pushToast } from '../ui/toast'
import ConfirmDialog from './ConfirmDialog.vue'

const props = defineProps<{ uid: string }>()
const emit = defineEmits<{ (e: 'close'): void }>()

const items = ref<VersionItem[]>([])
const cursor = ref<string | null>(null)
const loading = ref(false)
const loadingMore = ref(false)
const errorText = ref('')

/** 左侧选中的版本 id；null = 与当前版本对比。 */
const selected = ref<number | null>(null)
/** 双栏对比的另一方（against）；null = 当前版本。 */
const against = ref<number | null>(null)

const diffRowsData = ref<DiffRow[]>([])
const diffLoading = ref(false)
const diffError = ref('')
const diffTruncated = ref(false)

/** 恢复此版本的二次确认（4.12）。 */
const restoring = ref(false)
const confirmRestore = ref<number | null>(null)

/** 4.12：喂给全局 ConfirmDialog 的载荷。 */
const restorePayload = computed(() =>
  confirmRestore.value !== null
    ? {
        title: '恢复到此版本？',
        detail:
          '当前内容会先自动存入版本历史，然后被此版本覆盖。此操作可通过再次选择版本回退。',
        confirmText: '恢复',
      }
    : null,
)

// ── 4.12「模态框」行：`Esc` 关闭 + 焦点归还 ─────────────────────────────
//
// 此前本对话框**完全没有 Esc 处理**：打开后按 Esc 毫无反应，只能点「关闭」。
// 焦点归还同理 —— 关掉后焦点被扔回文档开头，读屏用户要重新找一遍。
//
// 嵌套顺序必须写清：二次确认开着时，Esc 只关确认框，**不关整个版本历史**
// （否则用户按一次 Esc 就从两层界面直接掉出去，恢复操作也无从取消）。
let prevFocus: HTMLElement | null = null

function onKeydown(e: KeyboardEvent): void {
  if (e.key !== 'Escape') return
  e.preventDefault()
  e.stopPropagation()
  if (confirmRestore.value !== null) {
    confirmRestore.value = null
    return
  }
  emit('close')
}

onMounted(() => {
  prevFocus = document.activeElement as HTMLElement | null
  document.addEventListener('keydown', onKeydown, true)
})

onBeforeUnmount(() => {
  document.removeEventListener('keydown', onKeydown, true)
  if (prevFocus && document.contains(prevFocus)) prevFocus.focus()
  prevFocus = null
})

async function load(reset: boolean): Promise<void> {
  if (reset) {
    loading.value = true
    cursor.value = null
  } else {
    if (cursor.value === null || loadingMore.value) return
    loadingMore.value = true
  }
  errorText.value = ''
  try {
    const params = new URLSearchParams({ limit: '50' })
    if (!reset && cursor.value) params.set('cursor', cursor.value)
    const r = await api.getList<VersionItem[]>(`/api/notes/${props.uid}/versions?${params.toString()}`)
    const data = (r as { data?: VersionItem[] }).data ?? []
    const next = (r as { cursor?: string | null }).cursor ?? null
    if (reset) items.value = data
    else items.value.push(...data)
    cursor.value = next
  } catch (e) {
    errorText.value = e instanceof ApiRequestError ? e.message : '加载失败'
  } finally {
    loading.value = false
    loadingMore.value = false
  }
}

onMounted(() => {
  void load(true)
})

/** 右侧标题：说明左右两侧各是什么版本。 */
const rightTitle = computed(() => {
  if (against.value !== null) {
    const a = items.value.find((v) => v.id === against.value)
    return a ? `对比版本 #${a.id}` : `对比版本 #${against.value}`
  }
  return '当前版本'
})

async function loadDiff(): Promise<void> {
  const vid = selected.value
  if (vid === null) {
    diffRowsData.value = []
    return
  }
  diffLoading.value = true
  diffError.value = ''
  diffTruncated.value = false
  try {
    const params = new URLSearchParams()
    if (against.value !== null) params.set('against', String(against.value))
    const qs = params.toString()
    const r = await api.get<DiffResult>(
      `/api/notes/${props.uid}/versions/${vid}/diff${qs ? `?${qs}` : ''}`,
    )
    const rows = await diffRows(r.base.content ?? '', r.compareTo.content ?? '')
    diffRowsData.value = rows
    diffTruncated.value = Boolean(r.base.truncated || r.compareTo.truncated)
  } catch (e) {
    diffError.value = e instanceof ApiRequestError ? e.message : '对比失败'
  } finally {
    diffLoading.value = false
  }
}

function selectVersion(v: VersionItem): void {
  selected.value = v.id
  // 选新基准时清掉 against（否则两个历史版本的组合会让用户失去方位）。
  against.value = null
  void loadDiff()
}

function fmt(iso: string): string {
  const t = Date.parse(iso)
  if (Number.isNaN(t)) return iso
  const d = new Date(t)
  const p = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`
}

function fmtSize(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`
  return `${(bytes / 1024 / 1024).toFixed(1)} MB`
}

async function doRestore(): Promise<void> {
  const vid = confirmRestore.value
  confirmRestore.value = null
  if (vid === null) return
  restoring.value = true
  try {
    await api.post(`/api/notes/${props.uid}/restore/${vid}`)
    pushToast('已恢复到此版本', 'info')
    await load(true)
    await loadDiff()
  } catch (e) {
    if (e instanceof ApiRequestError && e.status === 409) {
      pushToast('版本冲突：笔记已被其他设备修改，请刷新后重试', 'error')
    } else {
      pushToast(`恢复失败：${e instanceof Error ? e.message : '未知错误'}`, 'error')
    }
  } finally {
    restoring.value = false
  }
}
</script>

<template>
  <div class="vh-mask" @click.self="emit('close')">
    <div class="vh-dialog" role="dialog" aria-modal="true" aria-label="版本历史">
      <header class="vh-head">
        <h2>版本历史</h2>
        <!-- 5.9：双上限取交集，数量上限通常先触发 → 文案统一写"保留最近 30 个版本"。 -->
        <p class="vh-retain">保留最近 30 个版本（约 7.5 小时连续编辑）</p>
        <button type="button" class="vh-close" aria-label="关闭" @click="emit('close')">✕</button>
      </header>

      <div class="vh-body">
        <!-- 左：版本列表（时间倒序）。 -->
        <aside class="vh-list" aria-label="版本列表">
          <p v-if="errorText" class="vh-error" role="alert">{{ errorText }}</p>
          <p v-if="loading" class="vh-loading">加载中…</p>
          <ul v-else>
            <li v-for="v in items" :key="v.id">
              <button
                type="button"
                class="vh-item"
                :class="{ on: selected === v.id }"
                :aria-current="selected === v.id"
                @click="selectVersion(v)"
              >
                <span class="vh-item-title">{{ v.title || '（无标题）' }}</span>
                <span class="vh-item-meta">{{ fmt(v.createdAt) }} · {{ fmtSize(v.size) }}</span>
              </button>
            </li>
          </ul>
          <div class="vh-more">
            <button v-if="cursor !== null" type="button" :disabled="loadingMore" @click="load(false)">
              {{ loadingMore ? '加载中…' : '加载更多' }}
            </button>
          </div>
        </aside>

        <!-- 右：与当前版本（或另一历史版本）的双栏 diff。 -->
        <section class="vh-diff" aria-label="版本对比">
          <div class="vh-diff-head">
            <span>版本 #{{ selected ?? '—' }}</span>
            <span class="vh-arrow">→</span>
            <span>{{ rightTitle }}</span>
          </div>
          <p v-if="diffTruncated" class="vh-banner" role="status">
            版本正文超过 500 KB，服务端已截断，对比结果可能不完整。
          </p>
          <p v-if="diffError" class="vh-error" role="alert">{{ diffError }}</p>
          <p v-if="diffLoading" class="vh-loading">计算对比中…</p>
          <p v-else-if="selected === null" class="vh-hint">在左侧选择一个版本查看与当前内容的对比</p>
          <div v-else class="vh-diff-scroll">
            <table class="vh-table">
              <tbody>
                <tr v-for="(r, i) in diffRowsData" :key="i" :class="r.kind">
                  <td class="vh-no">{{ r.oldNo ?? '' }}</td>
                  <td class="vh-no">{{ r.newNo ?? '' }}</td>
                  <td class="vh-line">{{ r.text || ' ' }}</td>
                </tr>
              </tbody>
            </table>
          </div>
        </section>
      </div>

      <footer class="vh-foot">
        <button type="button" class="vh-btn" @click="emit('close')">关闭</button>
        <button
          v-if="selected !== null"
          type="button"
          class="vh-btn primary"
          :disabled="restoring"
          @click="confirmRestore = selected"
        >
          {{ restoring ? '恢复中…' : '恢复此版本' }}
        </button>
      </footer>

      <!--
        4.12：恢复此版本需二次确认（4.11 原文）→ 走**全局唯一**的 ConfirmDialog。
        它 Teleport 到 body，故叠在本对话框之上（DOM 顺序在后），z-order 正确。
        Esc 的嵌套语义见 script 里的 onKeydown：确认框开着时只关确认框。
      -->
      <ConfirmDialog
        :payload="restorePayload"
        @confirm="doRestore"
        @close="confirmRestore = null"
      />
    </div>
  </div>
</template>

<style scoped>
.vh-mask {
  position: fixed;
  inset: 0;
  z-index: var(--z-modal, 1000);
  display: flex;
  align-items: center;
  justify-content: center;
  background: rgba(0, 0, 0, 0.35);
}
.vh-mask.inner {
  position: absolute;
}
.vh-dialog {
  position: relative;
  display: flex;
  flex-direction: column;
  width: min(880px, calc(100vw - 48px));
  height: min(640px, calc(100vh - 48px));
  border: 1px solid var(--c-border);
  border-radius: var(--radius-md);
  background: var(--c-surface);
  box-shadow: var(--shadow-3, 0 16px 48px rgba(0, 0, 0, 0.24));
  overflow: hidden;
}
.vh-head {
  position: relative;
  padding: 16px 48px 12px 20px;
  border-bottom: 1px solid var(--c-border);
}
.vh-head h2 {
  margin: 0;
  font-size: var(--fs-16);
  color: var(--c-text);
}
.vh-retain {
  margin: 4px 0 0;
  font-size: var(--fs-12);
  color: var(--c-muted);
}
.vh-close {
  position: absolute;
  top: 12px;
  right: 12px;
  width: var(--tap-min);
  height: var(--tap-min);
  border: 0;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--c-muted);
  cursor: pointer;
}
.vh-close:hover {
  color: var(--c-text);
  background: var(--c-hover);
}

.vh-body {
  flex: 1 1 auto;
  min-height: 0;
  display: grid;
  /* 4.2【移动优先】：基础态单列（版本列表在上、diff 在下），宽屏才左右分栏。 */
  grid-template-columns: 1fr;
  grid-template-rows: 180px 1fr;
}
.vh-list {
  border-right: 0;
  border-bottom: 1px solid var(--c-border);
  overflow-y: auto;
  padding: 8px;
  display: flex;
  flex-direction: column;
}
.vh-list ul {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
}
.vh-item {
  width: 100%;
  display: flex;
  flex-direction: column;
  gap: 2px;
  align-items: flex-start;
  padding: 8px 10px;
  border: 1px solid transparent;
  border-radius: var(--radius-sm);
  background: transparent;
  text-align: left;
  cursor: pointer;
}
.vh-item:hover {
  background: var(--c-hover);
}
.vh-item.on {
  border-color: var(--c-accent);
  background: var(--c-selected-soft);
}
.vh-item-title {
  font-size: var(--fs-14);
  color: var(--c-text);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  max-width: 100%;
}
.vh-item-meta {
  font-size: var(--fs-12);
  color: var(--c-muted);
}
.vh-more {
  padding: 8px 0 0;
}
.vh-more button {
  min-height: var(--tap-min);
  padding: 0 12px;
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
  background: var(--c-surface);
  color: var(--c-text);
  font-size: var(--fs-14);
  cursor: pointer;
}

.vh-diff {
  display: flex;
  flex-direction: column;
  min-height: 0;
}
.vh-diff-head {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 10px 16px;
  border-bottom: 1px solid var(--c-border);
  font-size: var(--fs-14);
  color: var(--c-muted);
}
.vh-arrow {
  color: var(--c-accent);
}
.vh-banner {
  margin: 8px 16px 0;
  padding: 6px 10px;
  border: 1px solid var(--c-warning);
  border-radius: var(--radius-sm);
  font-size: var(--fs-12);
  color: var(--c-text);
}
.vh-error {
  margin: 8px 16px;
  color: var(--c-danger);
  font-size: var(--fs-14);
}
.vh-loading,
.vh-hint {
  margin: 8px 16px;
  color: var(--c-muted);
  font-size: var(--fs-14);
}
.vh-diff-scroll {
  flex: 1 1 auto;
  min-height: 0;
  overflow: auto;
  padding: 8px 0;
}
.vh-table {
  width: 100%;
  border-collapse: collapse;
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  font-size: var(--fs-12);
  line-height: 1.5;
}
.vh-table td {
  padding: 0 8px;
  vertical-align: top;
  white-space: pre-wrap;
  word-break: break-all;
}
.vh-no {
  width: 3em;
  text-align: right;
  color: var(--c-muted);
  user-select: none;
}
.vh-line {
  color: var(--c-text);
}
.vh-table tr.add .vh-line {
  background: color-mix(in srgb, var(--c-success) 16%, var(--c-surface));
}
.vh-table tr.del .vh-line {
  background: color-mix(in srgb, var(--c-danger) 16%, var(--c-surface));
}

.vh-foot {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
  padding: 12px 20px;
  border-top: 1px solid var(--c-border);
}
.vh-btn {
  min-height: var(--tap-min);
  padding: 0 14px;
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
  background: var(--c-surface);
  color: var(--c-text);
  font-size: var(--fs-14);
  cursor: pointer;
}
.vh-btn.primary {
  border-color: var(--c-accent);
  background: var(--c-accent);
  color: var(--c-on-accent);
}
.vh-btn:disabled {
  opacity: 0.6;
  cursor: default;
}

.vh-confirm {
  width: min(420px, calc(100vw - 48px));
  padding: 20px;
  border: 1px solid var(--c-border);
  border-radius: var(--radius-md);
  background: var(--c-surface);
  box-shadow: var(--shadow-3, 0 16px 48px rgba(0, 0, 0, 0.24));
}
.vh-confirm h3 {
  margin: 0 0 8px;
  font-size: var(--fs-16);
  color: var(--c-text);
}
.vh-confirm p {
  margin: 0 0 16px;
  font-size: var(--fs-14);
  color: var(--c-muted);
}
.vh-confirm-acts {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
}

/* 4.2【移动优先】：宽度够了左右分栏（列表 + diff）。 */
@media (min-width: 721px) {
  .vh-body {
    grid-template-columns: 260px 1fr;
    grid-template-rows: auto;
  }
  .vh-list {
    border-right: 1px solid var(--c-border);
    border-bottom: 0;
  }
}

@media (prefers-reduced-motion: reduce) {
  .vh-item,
  .vh-btn {
    transition: none;
  }
}
</style>
