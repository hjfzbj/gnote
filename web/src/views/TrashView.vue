<script setup lang="ts">
// 4.10 回收站（M3.8 第 5 批）。
//
// 口径（4.10 / 4.3.2 / 4.11）：
//  ① **独立视图**（不是筛选器）：有自己的端点 `GET /api/notes/trash` 与两个
//     主操作（恢复 / 彻底删除），占右侧主区域；
//  ② 顶部一行说明"回收站内的笔记将在 N 天后自动清理"（`trash_retain_days`，
//     服务端在每行已算好 `remainingDays`，此处取偏好补全局说明）；
//  ③ 右上角"清空回收站"（`DELETE /api/notes/trash`）**二次确认、不可撤销**，
//     确认框必须写明受影响篇数（4.12）；
//  ④ 卡片显示**删除时间 + 剩余天数**，右下角固定提供**恢复**与**彻底删除**
//     （回收站的主操作不是"打开"，是"恢复"）；
//  ⑤ **条目可打开，但只读**：点卡片进 `/note/:uid`，编辑器按 `deletedAt`
//     非空判定只读态（4.10，复用同一端点，无新增能力）；
//  ⑥ 游标分页（3.3）；空状态"回收站是空的"。
import { computed, onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import { RotateCcw, Trash2 } from '@lucide/vue'
import { api, ApiRequestError } from '../api/client'
import type { TrashItem } from '@shared/types'
import { pushToast } from '../ui/toast'
import ConfirmDialog from '../components/ConfirmDialog.vue'

const router = useRouter()

const items = ref<TrashItem[]>([])
const cursor = ref<string | null>(null)
const loading = ref(false)
const loadingMore = ref(false)
const errorText = ref('')
const retainDays = ref(0)
/**
 * 二次确认的待执行动作（4.12：破坏性操作必须说明后果、主按钮危险色）。
 *
 * 分两段：`confirm` 只是"要不要做 + 文案"，`run` 是确认后真正要做的事。
 * 载荷单独拆一层是为了喂给**全局 ConfirmDialog**（它只收 `title/detail/
 * confirmText`，不持有业务回调 —— 全局组件里出现业务分支就再也不是通用的了）。
 */
const confirm = ref<{
  title: string
  detail: string
  confirmText: string
  run: () => Promise<void>
} | null>(null)

/** ConfirmDialog 的载荷（它的契约只有三个字段）。 */
const confirmPayload = computed(() =>
  confirm.value
    ? {
        title: confirm.value.title,
        detail: confirm.value.detail,
        confirmText: confirm.value.confirmText,
      }
    : null,
)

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
    const r = await api.getList<TrashItem[]>(`/api/notes/trash?${params.toString()}`)
    const data = (r as { data?: TrashItem[] }).data ?? []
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

/** 保留天数来自偏好（4.11：顶部说明要用它）。 */
async function loadRetainDays(): Promise<void> {
  try {
    const p = await api.get<{ trash_retain_days?: number }>('/api/preferences')
    const n = Number(p?.trash_retain_days)
    retainDays.value = Number.isFinite(n) && n > 0 ? n : 0
  } catch {
    retainDays.value = 0
  }
}

onMounted(() => {
  void loadRetainDays()
  void load(true)
})

const empty = computed(() => !loading.value && items.value.length === 0 && !errorText.value)

function fmt(iso: string): string {
  const t = Date.parse(iso)
  if (Number.isNaN(t)) return iso
  const d = new Date(t)
  const p = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`
}

function openNote(t: TrashItem): void {
  void router.push({ path: `/note/${t.uid}` })
}

async function restore(t: TrashItem): Promise<void> {
  try {
    await api.put(`/api/notes/${t.uid}/restore`)
    pushToast('已恢复', 'info')
    await load(true)
  } catch (e) {
    pushToast(`恢复失败：${e instanceof Error ? e.message : '未知错误'}`, 'error')
  }
}

/** 彻底删除：不可撤销，必须二次确认并写明后果（4.12）。 */
function askPurge(t: TrashItem): void {
  confirm.value = {
    title: '彻底删除这篇笔记？',
    detail: '此操作不可恢复：笔记及其版本历史将被永久删除，不进回收站。',
    confirmText: '彻底删除',
    run: async () => {
      await api.del(`/api/notes/${t.uid}/permanent`)
      pushToast('已彻底删除', 'info')
      await load(true)
    },
  }
}

/** 清空回收站：二次确认 + 写明受影响篇数（4.12 明文）。 */
function askEmpty(): void {
  confirm.value = {
    title: '清空回收站？',
    detail: `回收站中的 ${items.value.length} 篇笔记将被永久删除，此操作不可恢复。`,
    confirmText: '全部彻底删除',
    run: async () => {
      await api.del('/api/notes/trash')
      pushToast('回收站已清空', 'info')
      await load(true)
    },
  }
}

async function onConfirm(): Promise<void> {
  const c = confirm.value
  if (!c) return
  confirm.value = null
  try {
    await c.run()
  } catch (e) {
    pushToast(`操作失败：${e instanceof Error ? e.message : '未知错误'}`, 'error')
  }
}
</script>

<template>
  <main class="trash" aria-label="回收站">
    <!--
      【第二十七轮】**补一个 h1**：其余八个视图都有标题，只有回收站没有 ——
      桌面档靠侧栏高亮还能认出在哪，手机单列档（第三栏占满整屏、侧栏收成抽屉）
      就只剩一行保留期说明，用户看不出这是"回收站"。
      标题用 h1 而不是 aria-label：`aria-label` 只给读屏，视障以外的用户看不到。
    -->
    <header class="tr-head">
      <h1 class="tr-h1">回收站</h1>
      <p class="tr-note">
        回收站内的笔记将在 {{ retainDays > 0 ? retainDays + ' 天' : '达到保留期' }}后自动清理
      </p>
      <button v-if="items.length > 0" type="button" class="tr-empty-btn" @click="askEmpty">
        清空回收站
      </button>
    </header>

    <p v-if="errorText" class="tr-error" role="alert">{{ errorText }}</p>
    <p v-if="loading" class="tr-loading">加载中…</p>

    <div v-else-if="empty" class="tr-empty">
      <p>回收站是空的</p>
    </div>

    <template v-else>
      <ul class="tr-list">
        <li v-for="t in items" :key="t.uid" class="tr-card">
          <button type="button" class="tr-main" @click="openNote(t)">
            <span class="tr-title">{{ t.title || '（无标题）' }}</span>
            <span class="tr-meta">删除于 {{ fmt(t.deletedAt) }} · 剩余 {{ t.remainingDays }} 天</span>
            <span v-if="t.excerpt" class="tr-excerpt">{{ t.excerpt }}</span>
          </button>
          <!-- 4.3.2：回收站卡片右下角固定提供恢复与彻底删除两个操作。 -->
          <div class="tr-acts">
            <button type="button" class="tr-act" title="恢复" :aria-label="`恢复：${t.title}`" @click="restore(t)">
              <RotateCcw :size="16" aria-hidden="true" />
              恢复
            </button>
            <button type="button" class="tr-act danger" title="彻底删除" :aria-label="`彻底删除：${t.title}`" @click="askPurge(t)">
              <Trash2 :size="16" aria-hidden="true" />
              彻底删除
            </button>
          </div>
        </li>
      </ul>
      <div class="tr-more">
        <button v-if="cursor !== null" type="button" :disabled="loadingMore" @click="load(false)">
          {{ loadingMore ? '加载中…' : '加载更多' }}
        </button>
      </div>
    </template>

    <!--
      4.12 确认对话框：走**全局唯一**的 ConfirmDialog。
      它 Teleport 到 body，故放在 `</main>` 之前只是为了阅读顺序 —— 实际 DOM
      不在 `<main class="trash">` 里，不会把对话框嵌进主内容地标。
    -->
    <ConfirmDialog
      :payload="confirmPayload"
      @confirm="onConfirm"
      @close="confirm = null"
    />
  </main>
</template>

<style scoped>
.trash {
  display: flex;
  flex-direction: column;
  min-height: 0;
  height: 100%;
  overflow: hidden;
}

/*
 * 【第二十七轮 · 移动优先】基础态：标题 / 说明 / 按钮**允许折行**。
 *
 * 原来是 `display:flex + justify-content:space-between`（只有两个子节点：说明 +
 * 按钮）。补进标题后若仍是 nowrap，390px 下三个子节点会互相挤压，标题会被压成
 * 每行两字。宽屏（≥600px）才回到"一行内左中右"。
 */
.tr-head {
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  gap: 4px 12px;
  padding: 12px 16px;
  border-bottom: 1px solid var(--c-border);
}
.tr-h1 {
  margin: 0;
  font-size: var(--fs-18);
  color: var(--c-text);
}
@media (min-width: 600px) {
  .tr-head {
    flex-wrap: nowrap;
    align-items: center;
    justify-content: space-between;
  }
}
.tr-note {
  margin: 0;
  font-size: var(--fs-14);
  color: var(--c-muted);
}
.tr-empty-btn {
  min-height: var(--tap-min);
  padding: 0 12px;
  border: 1px solid var(--c-danger);
  border-radius: var(--radius-sm);
  background: var(--c-surface);
  color: var(--c-danger);
  font-size: var(--fs-14);
  cursor: pointer;
}
.tr-empty-btn:hover {
  background: var(--c-danger);
  color: var(--c-on-danger);
}

.tr-error {
  margin: 8px 16px;
  color: var(--c-danger);
  font-size: var(--fs-14);
}
.tr-loading {
  margin: 8px 16px;
  color: var(--c-muted);
  font-size: var(--fs-14);
}
.tr-empty {
  display: flex;
  flex: 1 1 auto;
  align-items: center;
  justify-content: center;
  color: var(--c-muted);
  font-size: var(--fs-14);
}

.tr-list {
  list-style: none;
  margin: 0;
  padding: 12px 16px;
  display: flex;
  flex-direction: column;
  gap: 8px;
  overflow-y: auto;
  min-height: 0;
}
.tr-card {
  display: flex;
  align-items: center;
  gap: 12px;
  padding: 10px 12px;
  border: 1px solid var(--c-border);
  border-radius: var(--radius-md);
  background: var(--c-surface);
}
.tr-main {
  flex: 1 1 auto;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 4px;
  align-items: flex-start;
  border: 0;
  background: transparent;
  text-align: left;
  cursor: pointer;
  padding: 0;
}
.tr-title {
  font-size: var(--fs-14);
  font-weight: 600;
  color: var(--c-text);
}
.tr-meta {
  font-size: var(--fs-12);
  color: var(--c-muted);
}
.tr-excerpt {
  font-size: var(--fs-12);
  color: var(--c-muted);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  max-width: 100%;
}
.tr-acts {
  display: flex;
  gap: 8px;
  flex: 0 0 auto;
}
.tr-act {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  min-height: var(--tap-min);
  padding: 0 10px;
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
  background: var(--c-surface);
  color: var(--c-text);
  font-size: var(--fs-14);
  cursor: pointer;
}
.tr-act:hover {
  border-color: var(--c-accent);
  color: var(--c-accent);
}
.tr-act.danger:hover {
  border-color: var(--c-danger);
  color: var(--c-danger);
}

.tr-more {
  padding: 0 16px 16px;
}
.tr-more button {
  min-height: var(--tap-min);
  padding: 0 14px;
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
  background: var(--c-surface);
  color: var(--c-text);
  cursor: pointer;
}

/* 4.12：二次确认走**全局** ConfirmDialog（任何页面不得自造对话框）。
 *
 * 【第二十二轮审查修正】此前这里自建了一套 `.tr-mask / .tr-dialog /
 * [role=alertdialog]`：没有 Esc 关闭、没有焦点陷阱、没有焦点归还、没有滚动锁，
 * 且遮罩是 `position: absolute`（限制在本视图内，右侧主区域高 100% 时正好，
 * 一换容器就被裁）。这些行为在 ConfirmDialog 里全都有，且是全站唯一实现 ——
 * 复制第 6 份的代价是"下一次改确认框只改了 5 个地方"。
 */

@media (prefers-reduced-motion: reduce) {
  .tr-card,
  .tr-act {
    transition: none;
  }
}
</style>
