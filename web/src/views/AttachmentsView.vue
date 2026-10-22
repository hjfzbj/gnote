<script setup lang="ts">
// 4.11 附件管理（M3.8 第 5 批）。
//
// 口径（4.11 表格 + 5.10 / 5.2.2）：
//  ① 总占用空间、待清理队列（缩略图 + 文件名 + 大小 + 脱离时间）、
//     "立即清理"与"恢复关联"（后者需选择目标笔记，5.2.2）；
//  ② **`count` / `totalBytes` 是全量聚合**（M2.8-R2：`items` 按 limit 截断，
//     但"预计释放空间"不能随分页变小，否则用户的清理决策被误导）；
//  ③ "立即清理"不等 30 天保留期（5.10 明文：保留期约束的是定时任务），
//     但它是破坏性操作 → 4.12 二次确认；
//  ④ 仍绑定笔记的附件**不禁止删除**（5.10：用户可能确实要回收空间），
//     删除即标记 `orphaned_at` 进待清理队列（统一单一语义）。
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { api, ApiRequestError } from '../api/client'
import type { Attachment, OrphanQueue } from '@shared/types'
import { pushToast } from '../ui/toast'
import ConfirmDialog from '../components/ConfirmDialog.vue'

const router = useRouter()

const queue = ref<OrphanQueue | null>(null)
const all = ref<Attachment[]>([])
const loading = ref(false)
const errorText = ref('')
const confirmPurge = ref(false)

/** 4.12：喂给全局 ConfirmDialog 的载荷（写明数量与体积 —— 清理前先看见代价）。 */
const purgePayload = computed(() =>
  confirmPurge.value
    ? {
        title: '立即清理待清理队列？',
        detail: `将永久删除 ${queue.value?.count ?? 0} 个附件（${fmtSize(queue.value?.totalBytes ?? 0)}），不等 30 天保留期。此操作不可恢复。`,
        confirmText: '立即清理',
      }
    : null,
)

/** 恢复关联：选择目标笔记（5.2.2：需选择目标笔记）。 */
const restoreTarget = ref<{ attachment: Attachment; noteUid: string } | null>(null)
const noteQuery = ref('')
const noteHits = ref<{ uid: string; title: string }[]>([])
const noteSearching = ref(false)

async function load(): Promise<void> {
  loading.value = true
  errorText.value = ''
  try {
    const [q, list] = await Promise.all([
      api.get<OrphanQueue>('/api/attachments/orphans?limit=200'),
      api.getList<Attachment[]>('/api/attachments?limit=200'),
    ])
    queue.value = q
    all.value = (list as { data?: Attachment[] }).data ?? []
  } catch (e) {
    errorText.value = e instanceof ApiRequestError ? e.message : '加载失败'
  } finally {
    loading.value = false
  }
}

onMounted(() => {
  void load()
})

function fmtSize(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`
  return `${(bytes / 1024 / 1024).toFixed(2)} MB`
}

function fmtTime(iso: string | null): string {
  if (!iso) return '—'
  const t = Date.parse(iso)
  if (Number.isNaN(t)) return iso
  const d = new Date(t)
  const p = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`
}

/** 缩略图：图片类型走内容端点（鉴权后同源可用），其余用文件类型占位。 */
function thumbUrl(a: Attachment): string | null {
  return a.mimeType.startsWith('image/') ? `/api/attachments/${a.uid}/content` : null
}

const totalBytes = computed(() => all.value.reduce((s, a) => s + a.size, 0))

async function purge(): Promise<void> {
  confirmPurge.value = false
  try {
    const r = await api.del<{ deleted: number; freedBytes: number }>('/api/attachments/orphans')
    pushToast(`已清理 ${r.deleted} 个附件，释放 ${fmtSize(r.freedBytes)}`, 'info')
    await load()
  } catch (e) {
    pushToast(`清理失败：${e instanceof Error ? e.message : '未知错误'}`, 'error')
  }
}

/** 恢复关联：搜目标笔记（标题搜索，取前几条即可）。 */
async function searchNotes(): Promise<void> {
  const q = noteQuery.value.trim()
  if (!q) {
    noteHits.value = []
    return
  }
  noteSearching.value = true
  try {
    // 【第二十二轮审查修正】`api.get` **默认已剥掉响应体的 `data` 外层**
    // （见 api/client.ts 的 request），这里拿到的直接是 `SearchItem[]`。
    //
    // 原写法 `api.get<{ data?: {...}[] }>` 再读 `r.data` —— 类型断言骗过了
    // `vue-tsc`，运行时 `r.data` 恒为 undefined，于是"恢复关联"的搜索**永远
    // 搜不出任何笔记**，整个恢复流程不可用（而 build / typecheck / vitest 全绿）。
    const hits = await api.get<{ uid: string; title: string }[]>(
      `/api/search?q=${encodeURIComponent(q)}&scope=title&limit=8`,
    )
    noteHits.value = hits ?? []
  } catch {
    noteHits.value = []
  } finally {
    noteSearching.value = false
  }
}

async function doRestore(): Promise<void> {
  const t = restoreTarget.value
  if (!t || !t.noteUid) return
  try {
    await api.post(`/api/attachments/${t.attachment.uid}/restore`, { noteUid: t.noteUid })
    pushToast('已恢复关联', 'info')
    closeRestore()
    await load()
  } catch (e) {
    pushToast(`恢复失败：${e instanceof Error ? e.message : '未知错误'}`, 'error')
  }
}

/** 手动把某个附件标记为待清理（5.2.2：脱离即标记，由清理任务删除）。 */
async function markOrphan(a: Attachment): Promise<void> {
  try {
    await api.del(`/api/attachments/${a.uid}`)
    pushToast('已移入待清理队列', 'info')
    await load()
  } catch (e) {
    pushToast(`操作失败：${e instanceof Error ? e.message : '未知错误'}`, 'error')
  }
}

/**
 * 【第二十五轮】打开引用该附件的笔记。
 *
 * 行业标准（Evernote / Notion / 苹果邮件）：附件管理不是孤岛，"这个附件
 * 用在哪"必须能一步定位回笔记。`noteUid` 由 `GET /api/attachments` 直接
 * 给出，跳转即可，不再让用户回列表里凭文件名人肉找。
 */
function openNote(uid: string): void {
  void router.push({ path: `/note/${uid}` })
}

// ── 恢复关联模态的四个行为（4.12 / 4.13）────────────────────────────────
//
// 【第二十五轮】此前只有"点遮罩关闭"：键盘用户按 Esc 毫无反应，关掉后焦点
// 被扔回文档开头。与 TagsView 的编辑模态同一条规范，就地补齐。
//
// 【同时修掉一个真 bug】原遮罩是 `position: absolute`：本视图没有定位祖先，
// 包含块会上漂到**有 transform 的 `.shell-main`**（固定画布整体平移），
// 于是遮罩只盖得住主区域、盖不住左侧侧栏 —— 模态打开时还能点侧栏切换
// 视图，模态被"绕过"。改 Teleport + fixed（与 ConfirmDialog 同一条理由，
// 见那里的注释），fixed 重新以视口为包含块。
const restoreSearch = ref<HTMLInputElement | null>(null)
let restorePrevFocus: HTMLElement | null = null

function closeRestore(): void {
  restoreTarget.value = null
  if (restorePrevFocus && document.contains(restorePrevFocus)) restorePrevFocus.focus()
  restorePrevFocus = null
}

function onRestoreKeydown(e: KeyboardEvent): void {
  if (e.key !== 'Escape' || !restoreTarget.value) return
  e.preventDefault()
  e.stopPropagation()
  closeRestore()
}

watch(restoreTarget, (v) => {
  if (v) {
    restorePrevFocus = document.activeElement as HTMLElement | null
    document.addEventListener('keydown', onRestoreKeydown, true)
    // 等一帧：打开与挂载在同一拍时，输入框尚未进入 DOM。
    window.requestAnimationFrame(() => restoreSearch.value?.focus())
  } else {
    document.removeEventListener('keydown', onRestoreKeydown, true)
  }
})

onBeforeUnmount(() => {
  document.removeEventListener('keydown', onRestoreKeydown, true)
})
</script>

<template>
  <main class="att" aria-label="附件管理">
    <header class="at-head">
      <h1>附件管理</h1>
      <p class="at-total">
        共 {{ all.length }} 个附件，总占用 {{ fmtSize(totalBytes) }}
        <template v-if="queue">
          ；待清理 {{ queue.count }} 个（{{ fmtSize(queue.totalBytes) }}）
        </template>
      </p>
    </header>

    <p v-if="errorText" class="at-error" role="alert">{{ errorText }}</p>
    <p v-if="loading" class="at-loading">加载中…</p>

    <template v-else>
      <!-- 待清理队列。 -->
      <section class="at-section" aria-label="待清理队列">
        <div class="at-sec-head">
          <h2>待清理队列</h2>
          <button v-if="queue && queue.count > 0" type="button" class="at-purge" @click="confirmPurge = true">
            立即清理（释放 {{ fmtSize(queue.totalBytes) }}）
          </button>
        </div>
        <p v-if="queue && queue.truncated" class="at-note">列表仅显示前 200 条，计数与体积为全量。</p>
        <p v-if="!queue || queue.count === 0" class="at-empty">没有待清理的附件</p>
        <ul v-else class="at-list">
          <li v-for="a in queue.items" :key="a.uid" class="at-row">
            <img v-if="thumbUrl(a)" :src="thumbUrl(a)!" class="at-thumb" alt="" loading="lazy" />
            <span v-else class="at-thumb ph" aria-hidden="true">{{ a.mimeType.split('/')[1]?.toUpperCase() ?? '文件' }}</span>
            <span class="at-name" :title="a.filename">{{ a.filename }}</span>
            <span class="at-meta">{{ fmtSize(a.size) }} · 脱离于 {{ fmtTime(a.orphanedAt) }}</span>
            <button type="button" class="at-act" @click="restoreTarget = { attachment: a, noteUid: '' }">
              恢复关联
            </button>
          </li>
        </ul>
      </section>

      <!-- 全部附件。 -->
      <section class="at-section" aria-label="全部附件">
        <h2>全部附件</h2>
        <ul class="at-list">
          <li v-for="a in all" :key="a.uid" class="at-row">
            <img v-if="thumbUrl(a)" :src="thumbUrl(a)!" class="at-thumb" alt="" loading="lazy" />
            <span v-else class="at-thumb ph" aria-hidden="true">{{ a.mimeType.split('/')[1]?.toUpperCase() ?? '文件' }}</span>
            <span class="at-name" :title="a.filename">{{ a.filename }}</span>
            <span class="at-meta">
              {{ fmtSize(a.size) }} · {{ a.noteUid ? '已被笔记引用' : '未关联' }}
              <span v-if="a.orphanedAt"> · 待清理</span>
            </span>
            <!-- 【第二十五轮】定位回引用笔记（附件管理不是孤岛）。 -->
            <button v-if="a.noteUid" type="button" class="at-act" @click="openNote(a.noteUid!)">打开</button>
            <button type="button" class="at-act" @click="markOrphan(a)">移入待清理</button>
          </li>
          <li v-if="all.length === 0" class="at-empty">还没有附件</li>
        </ul>
      </section>
    </template>

    <!--
      立即清理：4.12 二次确认（破坏性操作）→ 走**全局唯一**的 ConfirmDialog。
      页面自造的那份没有 Esc、没有焦点陷阱、没有焦点归还、也没有锁滚动。
    -->
    <ConfirmDialog
      :payload="purgePayload"
      @confirm="purge"
      @close="confirmPurge = false"
    />

    <!--
      恢复关联：选择目标笔记（5.2.2）。输入型模态，不是确认框，故保留自有形态。

      【第二十五轮】Teleport 到 body + `position: fixed`：与 ConfirmDialog
      同一条理由 —— 本视图没有定位祖先，absolute 的包含块会上漂到有
      transform 的 `.shell-main`，遮罩盖不到侧栏（模态被"绕过"）。同时补齐
      4.12 / 4.13 的四个模态行为：Esc 关闭、焦点进入并在关闭后归还（见
      script 里的 onRestoreKeydown / closeRestore）。
    -->
    <Teleport to="body">
      <div v-if="restoreTarget" class="at-mask" @click.self="closeRestore">
        <div class="at-dialog" role="dialog" aria-modal="true" aria-label="恢复关联">
          <h2>恢复关联到哪篇笔记？</h2>
          <p class="at-dlg-desc">{{ restoreTarget.attachment.filename }}</p>
          <input
            ref="restoreSearch"
            v-model="noteQuery"
            class="at-search"
            type="search"
            placeholder="搜索笔记标题"
            @input="searchNotes"
          />
          <p v-if="noteSearching" class="at-dlg-hint">搜索中…</p>
          <ul v-else-if="noteHits.length > 0" class="at-hits">
            <li v-for="n in noteHits" :key="n.uid">
              <button type="button" class="at-hit" @click="restoreTarget!.noteUid = n.uid; doRestore()">
                {{ n.title || '（无标题）' }}
              </button>
            </li>
          </ul>
          <p v-else-if="noteQuery.trim()" class="at-dlg-hint">没有匹配的笔记</p>
          <div class="at-dlg-acts">
            <button type="button" class="at-btn" @click="closeRestore">取消</button>
          </div>
        </div>
      </div>
    </Teleport>
  </main>
</template>

<style scoped>
.att {
  display: flex;
  flex-direction: column;
  gap: 16px;
  min-height: 0;
  height: 100%;
  overflow-y: auto;
  padding: 16px;
}
.at-head h1 {
  margin: 0;
  font-size: var(--fs-18);
  color: var(--c-text);
}
.at-total {
  margin: 4px 0 0;
  font-size: var(--fs-14);
  color: var(--c-muted);
}
.at-error {
  color: var(--c-danger);
  font-size: var(--fs-14);
}
.at-loading {
  color: var(--c-muted);
  font-size: var(--fs-14);
}
.at-section {
  padding: 16px;
  border: 1px solid var(--c-border);
  border-radius: var(--radius-md);
  background: var(--c-surface);
}
.at-sec-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
}
.at-section h2 {
  margin: 0 0 8px;
  font-size: var(--fs-16);
  color: var(--c-text);
}
.at-purge {
  min-height: var(--tap-min);
  padding: 0 12px;
  border: 1px solid var(--c-danger);
  border-radius: var(--radius-sm);
  background: var(--c-surface);
  color: var(--c-danger);
  font-size: var(--fs-14);
  cursor: pointer;
}
.at-purge:hover {
  background: var(--c-danger);
  color: var(--c-on-danger);
}
.at-note {
  margin: 0 0 8px;
  font-size: var(--fs-12);
  color: var(--c-muted);
}
.at-empty {
  margin: 8px 0;
  font-size: var(--fs-14);
  color: var(--c-muted);
}
.at-list {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: 4px;
}
.at-row {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 6px 8px;
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
}
.at-thumb {
  width: 40px;
  height: 40px;
  flex: 0 0 auto;
  border-radius: var(--radius-sm);
  object-fit: cover;
  background: var(--c-surface-2);
}
.at-thumb.ph {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  font-size: var(--fs-12);
  color: var(--c-muted);
}
.at-name {
  flex: 1 1 auto;
  min-width: 0;
  font-size: var(--fs-14);
  color: var(--c-text);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.at-meta {
  flex: 0 0 auto;
  font-size: var(--fs-12);
  color: var(--c-muted);
}
.at-act {
  min-height: var(--tap-min);
  padding: 0 10px;
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
  background: var(--c-surface);
  color: var(--c-text);
  font-size: var(--fs-14);
  cursor: pointer;
}
.at-act:hover {
  border-color: var(--c-accent);
  color: var(--c-accent);
}

.at-mask {
  /*
   * 【第二十五轮】`absolute` → `fixed` + Teleport 到 body。
   *
   * 原写法没有定位祖先时包含块会上漂到有 transform 的 `.shell-main`
   * （固定画布整体平移），遮罩盖不到侧栏 —— 模态打开时还能点侧栏，
   * 模态被"绕过"。与 ConfirmDialog 同一条修正路径。
   */
  position: fixed;
  inset: 0;
  z-index: var(--z-modal, 1000);
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 16px;
  background: rgba(0, 0, 0, 0.35);
}
.at-dialog {
  width: min(440px, 100%);
  padding: 20px;
  border: 1px solid var(--c-border);
  border-radius: var(--radius-md);
  background: var(--c-surface);
  box-shadow: var(--shadow-3, 0 16px 48px rgba(0, 0, 0, 0.24));
  /* 矮视口 / 长结果列表时按钮必须可点（与 ConfirmDialog 同一条教训）。 */
  max-height: calc(100dvh - 32px);
  overflow-y: auto;
  overscroll-behavior: contain;
}
.at-dialog h2 {
  margin: 0 0 8px;
  font-size: var(--fs-16);
  color: var(--c-text);
}
.at-dialog p {
  margin: 0 0 12px;
  font-size: var(--fs-14);
  color: var(--c-muted);
}
.at-dlg-desc {
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  font-size: var(--fs-14);
}
.at-dlg-hint {
  font-size: var(--fs-14);
}
.at-search {
  width: 100%;
  min-height: var(--tap-min);
  padding: 0 10px;
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
  background: var(--c-bg);
  color: var(--c-text);
  font-size: var(--fs-14);
  margin-bottom: 8px;
}
.at-hits {
  list-style: none;
  margin: 0 0 12px;
  padding: 0;
  max-height: 200px;
  overflow-y: auto;
  display: flex;
  flex-direction: column;
  gap: 2px;
}
.at-hit {
  width: 100%;
  min-height: var(--tap-min);
  padding: 0 10px;
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
  background: var(--c-surface);
  color: var(--c-text);
  font-size: var(--fs-14);
  text-align: left;
  cursor: pointer;
}
.at-hit:hover {
  border-color: var(--c-accent);
  color: var(--c-accent);
}
.at-dlg-acts {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
}
.at-btn {
  min-height: var(--tap-min);
  padding: 0 14px;
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
  background: var(--c-surface);
  color: var(--c-text);
  font-size: var(--fs-14);
  cursor: pointer;
}

@media (prefers-reduced-motion: reduce) {
  .at-btn,
  .at-act,
  .at-hit {
    transition: none;
  }
}
</style>
