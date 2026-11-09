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
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import {
  CheckCircle2,
  ExternalLink,
  Inbox,
  Paperclip,
  RotateCcw,
  Trash2,
} from '@lucide/vue'
import { api, ApiRequestError } from '../api/client'
import { useViewRefresh } from '../composables/useViewRefresh'
import type { Attachment, AttachmentStats, OrphanQueue } from '@shared/types'
import { pushToast } from '../ui/toast'
import ConfirmDialog from '../components/ConfirmDialog.vue'

const router = useRouter()

const queue = ref<OrphanQueue | null>(null)
const all = ref<Attachment[]>([])
/** 全部附件的游标（3.3）：非 null 表示还有下一页。 */
const allCursor = ref<string | null>(null)
const moreLoading = ref(false)
const stats = ref<AttachmentStats | null>(null)
const loading = ref(false)
const errorText = ref('')

/**
 * 【第七十三轮】一次确认对话框，两种破坏性动作（清理队列 / 移入待清理）。
 *
 * 与 TagsView 的处理一致：全局只有一个 ConfirmDialog 实例，同页挂两例会双遮罩、
 * 锁滚动互相覆盖。故用一个小状态机把两类载荷收敛到同一个 `payload` 上。
 */
type PendingConfirm =
  | { kind: 'purge' }
  | { kind: 'orphan'; att: Attachment; detail: string }
const pending = ref<PendingConfirm | null>(null)

/** 4.12：喂给全局 ConfirmDialog 的载荷（写明数量与体积 —— 清理前先看见代价）。 */
const confirmPayload = computed(() => {
  const p = pending.value
  if (!p) return null
  if (p.kind === 'purge') {
    return {
      title: '立即清理待清理队列？',
      detail: `将永久删除 ${queue.value?.count ?? 0} 个附件（${fmtSize(queue.value?.totalBytes ?? 0)}），不等 30 天保留期。此操作不可恢复。`,
      confirmText: '立即清理',
    }
  }
  return {
    title: `把「${p.att.filename}」移入待清理？`,
    detail: p.detail,
    confirmText: '移入待清理',
  }
})

/**
 * 头部那行总计（`共 N 个附件，总占用 X；待清理 M 个（Y）`）。
 *
 * 拼成一整条字符串而不是几个并列 `<template>`：相邻模板之间的换行会被 Vue 的
 * 空白压缩成一个空格，渲染成 `412 B ；待清理` —— 中文全角标点前多一个西文空格，
 * 排版上是可见的瑕疵（真机截图核对时发现的）。
 */
const headLine = computed(() => {
  const st = stats.value
  if (!st) return '正在统计占用…'
  const base = `共 ${st.count} 个附件，总占用 ${fmtSize(st.totalBytes)}`
  const q = queue.value
  return q ? `${base}；待清理 ${q.count} 个（${fmtSize(q.totalBytes)}）` : base
})

/**
 * 【第二十六轮】附件状态文案。
 *
 * 旧写法 `a.noteUid ? '已被笔记引用' : '未关联'` 把「上传时绑定过哪篇笔记」
 * 直接说成「仍在被引用」—— 用户把正文里的图片 markdown 整段删掉之后，界面
 * 依然写着"已被笔记引用"，而实际谁都不引用它了。状态一律以服务端给的
 * `referenced`（现行正文 / 封面）为准；`noteUid` 只用于"打开来源笔记"。
 */
function stateLabel(a: Attachment): string {
  if (a.orphanedAt) return '待清理'
  if (a.referenced) return '使用中'
  return '未被引用'
}

/** 恢复关联：选择目标笔记（5.2.2：需选择目标笔记）。 */
const restoreTarget = ref<{ attachment: Attachment; noteUid: string } | null>(null)
const noteQuery = ref('')
const noteHits = ref<{ uid: string; title: string }[]>([])
const noteSearching = ref(false)

async function load(silent = false): Promise<void> {
  if (!silent) loading.value = true
  errorText.value = ''
  try {
    /*
     * 【第七十三轮】三件事一起取：
     *   ① 待清理队列（count / totalBytes 是**全量**聚合，items 受 limit 截断）；
     *   ② 全部附件的**第一页**（`getList` 才拿得到 cursor，`get` 会把 cursor 丢掉
     *      ⇒ 永远只有第一页且不报错）；
     *   ③ 全库统计（`/stats`）。头部"共 N 个 / 总占用 X"原来是把 ② 这一页求和，
     *      附件多于 200 个时数字偏小 —— 用户据此判断要不要清理，结论是错的。
     */
    const [q, page, st] = await Promise.all([
      api.get<OrphanQueue>('/api/attachments/orphans?limit=200'),
      api.getList<Attachment[]>('/api/attachments?limit=200'),
      api.get<AttachmentStats>('/api/attachments/stats'),
    ])
    queue.value = q
    all.value = page?.data ?? []
    allCursor.value = page?.cursor ?? null
    stats.value = st
  } catch (e) {
    errorText.value = e instanceof ApiRequestError ? e.message : '加载失败'
  } finally {
    loading.value = false
  }
}

/** 全部附件翻页（游标分页，3.3：`cursor` 是 `data` 的兄弟字段）。 */
async function loadMore(): Promise<void> {
  const cur = allCursor.value
  if (!cur || moreLoading.value) return
  moreLoading.value = true
  try {
    const page = await api.getList<Attachment[]>(
      `/api/attachments?limit=200&cursor=${encodeURIComponent(cur)}`,
    )
    all.value = [...all.value, ...(page?.data ?? [])]
    allCursor.value = page?.cursor ?? null
  } catch (e) {
    pushToast(`加载更多失败：${e instanceof Error ? e.message : '未知错误'}`, 'error')
  } finally {
    moreLoading.value = false
  }
}

/*
 * 【第七十一轮】同 TagsView / TemplatesView：本视图在 `<KeepAlive :max="2">` 里被
 * 缓存，只靠 `onMounted` 会在"删掉一篇笔记的附件后再回来"时仍显示旧清单。
 */
useViewRefresh((reason) => load(reason === 'activate'))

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

/**
 * 非图片附件的占位标签（缩略图位置上的那三个字母）。
 *
 * 【第七十八轮】原来直接取 MIME 子类型：`application/vnd.openxmlformats-
 * officedocument.wordprocessingml.document` 会渲染成一长串塞满 40px 的方块，
 * `application/octet-stream` 则显示成无意义的 "OCTET-STREAM"。
 * 改为**优先取扩展名**（用户认的是 .docx / .pdf，不是 MIME），并限长 4 字符。
 */
function extLabel(a: Attachment): string {
  const dot = a.filename.lastIndexOf('.')
  const ext = dot > 0 ? a.filename.slice(dot + 1) : ''
  const label = ext && ext.length <= 5 ? ext : (a.mimeType.split('/')[1] ?? '文件')
  return label.toUpperCase().slice(0, 4)
}

/**
 * 已加载页的条数（**不是**全库条数）。
 *
 * 全库条数与总占用一律取 `stats`：把这一页求和当总数，只要有第 201 个附件，
 * 头部就是在说谎（见 load 的注释）。这里保留它只用于"已加载"这句文案。
 */
const loadedCount = computed(() => all.value.length)

async function purge(): Promise<void> {
  pending.value = null
  try {
    const r = await api.del<{ deleted: number; freedBytes: number; marked?: number; skipped: number }>(
      '/api/attachments/orphans',
    )
    // 【第二十六轮】「仅历史版本引用」的行会保留在队列里（物理删除会让恢复
    // 旧版本裂图）。必须说清楚，否则用户点"立即清理"看到条目还在，只当功能坏了。
    // 【第二十七轮】`skipped` 此前只在 service / UI 两端改了，HTTP handler 手工
    // 拼 map 时漏掉 ⇒ 这里的 `r.skipped` 恒为 undefined，提示永远不出现。
    // handler 已改为直接透传 PurgeResult，字段不会再被中间层截断。
    const held = r.skipped > 0 ? `；${r.skipped} 个仍被历史版本引用，已保留在待清理队列` : ''
    pushToast(`已清理 ${r.deleted} 个附件，释放 ${fmtSize(r.freedBytes)}${held}`, 'info')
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

/**
 * 手动把某个附件标记为待清理（5.2.2：脱离即标记，由清理任务删除）。
 *
 * 【第七十三轮】两步走，因为"还在被用"这件事只有服务端算得准：
 *   ① 先按默认语义发 DELETE —— 仍被正文 / 封面引用时服务端回 409
 *      `ATTACHMENT_IN_USE`（附一句说明"几篇正文、几处封面"）；
 *   ② 收到 409 不报错，而是把服务端那句话原样放进**二次确认**，用户确认后带
 *      `?force=1` 再删一次。
 *
 * 为什么不做"客户端先判"：前端只知道 `noteUid`（上传时绑定过），既不知道正文里
 * 还有没有这段 URL，也不知道有没有别的笔记拿它当封面 —— 只看 `noteUid` 会把
 * "上传了但没插进正文"的图也拦下来，属于误报。
 */
async function markOrphan(a: Attachment): Promise<void> {
  try {
    await api.del(`/api/attachments/${a.uid}`)
    pushToast('已移入待清理队列', 'info')
    await load()
  } catch (e) {
    if (e instanceof ApiRequestError && e.status === 409) {
      pending.value = { kind: 'orphan', att: a, detail: e.message }
      return
    }
    pushToast(`操作失败：${e instanceof Error ? e.message : '未知错误'}`, 'error')
  }
}

/** 用户在二次确认里点头后执行：带 `force=1` 越过引用检查。 */
async function forceMarkOrphan(a: Attachment): Promise<void> {
  try {
    await api.del(`/api/attachments/${a.uid}?force=1`)
    pushToast('已移入待清理队列（30 天内可恢复）', 'info')
    await load()
  } catch (e) {
    pushToast(`操作失败：${e instanceof Error ? e.message : '未知错误'}`, 'error')
  }
}

/** 确认框分发：清理队列走 purge，移入待清理走 forceMarkOrphan。 */
function onConfirm(): void {
  const p = pending.value
  if (!p) return
  if (p.kind === 'purge') void purge()
  else void forceMarkOrphan(p.att)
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
      <div class="at-head-copy">
        <h1>附件管理</h1>
        <p class="at-total">
          <!--
            【第七十三轮】数字改由 `GET /api/attachments/stats` 提供（全量聚合）。
            原来写 `共 {{ all.length }} 个`，而 `all` 只是**第一页**：300 个附件
            时头部显示"共 200 个，总占用 …"，其中体积也只是前 200 个的和。
            文案由 `headLine` 一次拼好（理由见该 computed）。
          -->
          {{ headLine }}
        </p>
      </div>
    </header>

    <p v-if="errorText" class="at-error" role="alert">{{ errorText }}</p>
    <p v-if="loading" class="at-loading">加载中…</p>

    <template v-else>
      <!-- 待清理队列。 -->
      <section class="at-section at-section-warn" aria-label="待清理队列">
        <div class="at-sec-head">
          <h2>
            <Trash2 :size="16" aria-hidden="true" />
            待清理队列
            <span v-if="queue && queue.count > 0" class="at-badge">{{ queue.count }}</span>
          </h2>
          <button v-if="queue && queue.count > 0" type="button" class="at-purge" @click="pending = { kind: 'purge' }">
            立即清理（释放 {{ fmtSize(queue.totalBytes) }}）
          </button>
        </div>
        <p class="at-sec-sub">脱离笔记的附件保留 30 天后自动删除；也可以现在就清出空间。</p>
        <p v-if="queue && queue.truncated" class="at-note">列表仅显示前 200 条，计数与体积为全量。</p>
        <p v-if="!queue || queue.count === 0" class="at-empty">
          <CheckCircle2 :size="16" aria-hidden="true" />
          没有待清理的附件
        </p>
        <ul v-else class="at-list">
          <li v-for="a in queue.items" :key="a.uid" class="at-row">
            <img v-if="thumbUrl(a)" :src="thumbUrl(a)!" class="at-thumb" alt="" loading="lazy" />
            <span v-else class="at-thumb ph" aria-hidden="true">{{ extLabel(a) }}</span>
            <span class="at-info">
              <span class="at-name" :title="a.filename">{{ a.filename }}</span>
              <span class="at-meta">{{ fmtSize(a.size) }} · 脱离于 {{ fmtTime(a.orphanedAt) }}</span>
            </span>
            <button type="button" class="at-act" @click="restoreTarget = { attachment: a, noteUid: '' }">
              <RotateCcw :size="14" aria-hidden="true" />恢复关联
            </button>
          </li>
        </ul>
      </section>

      <!-- 全部附件。 -->
      <section class="at-section" aria-label="全部附件">
        <div class="at-sec-head">
          <h2>
            <Paperclip :size="16" aria-hidden="true" />
            全部附件
          </h2>
        </div>
        <p v-if="stats && stats.count > loadedCount" class="at-note">
          已加载 {{ loadedCount }} / {{ stats.count }} 个（按上传时间倒序，可继续加载）。
        </p>
        <ul class="at-list">
          <li v-for="a in all" :key="a.uid" class="at-row">
            <img v-if="thumbUrl(a)" :src="thumbUrl(a)!" class="at-thumb" alt="" loading="lazy" />
            <span v-else class="at-thumb ph" aria-hidden="true">{{ extLabel(a) }}</span>
            <span class="at-info">
              <span class="at-name" :title="a.filename">{{ a.filename }}</span>
              <span class="at-meta">
                {{ fmtSize(a.size) }} · {{ stateLabel(a) }}
                <span v-if="a.noteUid"> · 来源笔记</span>
              </span>
            </span>
            <!-- 【第二十五轮】打开上传时绑定的来源笔记（不是"引用它的笔记"，见 stateLabel）。 -->
            <button v-if="a.noteUid" type="button" class="at-act" @click="openNote(a.noteUid!)">
              <ExternalLink :size="14" aria-hidden="true" />打开
            </button>
            <button type="button" class="at-act danger" @click="markOrphan(a)">
              <Trash2 :size="14" aria-hidden="true" />移入待清理
            </button>
          </li>
          <li v-if="all.length === 0" class="at-empty">
            <Inbox :size="16" aria-hidden="true" />还没有附件
          </li>
        </ul>
        <!--
          【第七十三轮】翻页入口。原来固定 `limit=200` 且没有游标，第 201 个之后的
          附件既看不见也删不掉 —— 而附件管理存在的意义就是"能把空间清出来"。
        -->
        <button
          v-if="allCursor"
          type="button"
          class="at-more"
          :disabled="moreLoading"
          @click="loadMore"
        >
          {{ moreLoading ? '加载中…' : '加载更多' }}
        </button>
      </section>
    </template>

    <!--
      立即清理：4.12 二次确认（破坏性操作）→ 走**全局唯一**的 ConfirmDialog。
      页面自造的那份没有 Esc、没有焦点陷阱、没有焦点归还、也没有锁滚动。
    -->
    <ConfirmDialog
      :payload="confirmPayload"
      @confirm="onConfirm"
      @close="pending = null"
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
/*
 * ── 【第七十八轮】附件管理的版式重做 ────────────────────────────────
 *
 * 与标签管理同一套问题：每行一枚描边卡片 + 一枚描边按钮，行内四样东西
 * （缩略图 / 文件名 / 一串"大小 · 状态 · 时间" / 按钮）全挤在同一条基线上，
 * 文件名一长就把元信息挤成半截，而"文件名"和"元信息"其实是**两个层级**。
 *
 * 行业口径（Notion 的文件块列表 / macOS 访达列表 / Evernote 附件栏）：
 *   · 行 = 缩略图 + **两行文本**（名称 / 元信息）+ 次级动作；
 *   · 列表 = 一张卡片内用发丝线分行，不给每行描边；
 *   · 分区头 = 图标 + 标题 +（可选的）计数徽标，右端是该区的唯一动作；
 *   · 破坏性动作（清理 / 移入待清理）用危险色的**文字按钮**，不做实心红块
 *     —— 实心红在列表里会变成视觉焦点，而这页的主体是文件。
 *
 * 类名一个没改：`.at-section` ≥ 2、`.at-section:last-child .at-row`、`.at-act`
 * 的文案（恢复关联 / 打开 / 移入待清理）、`.at-name`、`.at-total`、`.at-search`
 * 全被 2 个 acc 脚本按 textContent 精确匹配，加图标不改变 `textContent`。
 */
.att {
  display: flex;
  flex-direction: column;
  gap: 16px;
  min-height: 0;
  height: 100%;
  overflow-y: auto;
  padding: 16px;
}
.at-head-copy {
  min-width: 0;
}
.at-head h1 {
  margin: 0;
  font-size: var(--fs-18);
  line-height: 1.3;
  color: var(--c-text);
}
.at-total {
  margin: 2px 0 0;
  font-size: var(--fs-12);
  line-height: 1.5;
  color: var(--c-muted);
  /* 数字等宽：头部这行会随"加载更多"变化，等宽避免数字跳动。 */
  font-variant-numeric: tabular-nums;
}
.at-error {
  margin: 0;
  color: var(--c-danger);
  font-size: var(--fs-14);
}
.at-loading {
  margin: 0;
  color: var(--c-muted);
  font-size: var(--fs-14);
}
.at-section {
  flex: 0 0 auto;
  padding: 12px 14px 14px;
  border: 1px solid var(--c-border);
  border-radius: var(--radius-md);
  background: var(--c-surface);
}
/* 待清理队列：给一层极淡的警示底。它是"需要处理"的一区，与下面的资产盘点
 * 不是同一性质的内容；用底色的差别表达，而不是再加一条粗边框。 */
.at-section-warn {
  background: color-mix(in srgb, var(--c-warning) 5%, var(--c-surface));
  border-color: color-mix(in srgb, var(--c-warning) 28%, var(--c-border));
}
.at-sec-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
}
.at-section h2 {
  display: flex;
  align-items: center;
  gap: 6px;
  margin: 0;
  font-size: var(--fs-16);
  line-height: 1.4;
  color: var(--c-text);
}
.at-section-warn h2 {
  color: var(--c-text);
}
/* 计数徽标：数字本身就是"还有几件事要做"，做成小胶囊贴在标题后面。 */
.at-badge {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  min-width: 20px;
  height: 20px;
  padding: 0 6px;
  border-radius: 999px;
  background: var(--c-warning);
  color: var(--c-on-accent);
  font-size: var(--fs-12);
  font-variant-numeric: tabular-nums;
}
.at-sec-sub {
  margin: 2px 0 10px;
  font-size: var(--fs-12);
  line-height: 1.6;
  color: var(--c-muted);
}
.at-purge {
  flex: 0 0 auto;
  display: inline-flex;
  align-items: center;
  gap: 4px;
  min-height: var(--tap-min);
  padding: 0 12px;
  border: 1px solid color-mix(in srgb, var(--c-danger) 45%, var(--c-border));
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--c-danger);
  font-size: var(--fs-12);
  cursor: pointer;
  transition:
    background var(--dur-fast, 120ms) var(--ease-standard, ease),
    color var(--dur-fast, 120ms) var(--ease-standard, ease);
}
.at-purge:hover {
  background: var(--c-danger);
  color: var(--c-on-danger);
  border-color: var(--c-danger);
}
.at-note {
  margin: 0 0 8px;
  font-size: var(--fs-12);
  color: var(--c-muted);
}
.at-empty {
  display: flex;
  align-items: center;
  gap: 6px;
  margin: 10px 0 2px;
  font-size: var(--fs-14);
  color: var(--c-muted);
}
.at-list {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-direction: column;
}
.at-row {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 6px 4px;
  min-height: 52px;
  border-top: 1px solid var(--c-border);
  transition: background var(--dur-fast, 120ms) var(--ease-standard, ease);
}
.at-row:first-child {
  border-top: 0;
}
/* 悬停底色向外扩一点（负 margin + 内边距抵消），让行看起来是"整条可点"，
 * 而不是中间一块方块。 */
.at-row:hover {
  background: var(--c-hover);
  border-radius: var(--radius-xs);
}
.at-thumb {
  width: 44px;
  height: 44px;
  flex: 0 0 auto;
  border-radius: var(--radius-sm);
  object-fit: cover;
  background: var(--c-surface-2);
  /* 图片缩略图加一道发丝描边：浅色图片贴着白卡片会"糊"进背景。 */
  box-shadow: inset 0 0 0 1px color-mix(in srgb, var(--c-text) 8%, transparent);
}
.at-thumb.ph {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  font-size: var(--fs-12);
  font-weight: 500;
  letter-spacing: 0.02em;
  color: var(--c-muted);
  background: var(--c-surface-2);
  box-shadow: inset 0 0 0 1px var(--c-border);
}
/* 名称 / 元信息 = 上下两层，这是文件列表里"标题 + 副标题"的标准层级。 */
.at-info {
  flex: 1 1 auto;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 1px;
}
.at-name {
  min-width: 0;
  font-size: var(--fs-14);
  line-height: 1.4;
  color: var(--c-text);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.at-meta {
  min-width: 0;
  font-size: var(--fs-12);
  line-height: 1.4;
  color: var(--c-muted);
  font-variant-numeric: tabular-nums;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.at-act {
  flex: 0 0 auto;
  display: inline-flex;
  align-items: center;
  gap: 4px;
  min-height: var(--tap-min);
  padding: 0 8px;
  border: 0;
  border-radius: var(--radius-xs);
  background: transparent;
  color: var(--c-muted);
  font-size: var(--fs-12);
  cursor: pointer;
  transition:
    background var(--dur-fast, 120ms) var(--ease-standard, ease),
    color var(--dur-fast, 120ms) var(--ease-standard, ease);
}
.at-act:hover {
  background: var(--c-surface-2);
  color: var(--c-text);
}
.at-act:focus-visible {
  outline: 2px solid var(--c-accent);
  outline-offset: 1px;
}
.at-act.danger:hover {
  color: var(--c-danger);
  background: color-mix(in srgb, var(--c-danger) 10%, transparent);
}
/* 翻页入口：整行宽、次级按钮（不是主操作，不该抢"立即清理"的视觉权重）。 */
.at-more {
  width: 100%;
  min-height: var(--tap-min);
  margin-top: 10px;
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--c-muted);
  font-size: var(--fs-14);
  cursor: pointer;
}
.at-more:hover:not(:disabled) {
  border-color: var(--c-accent);
  color: var(--c-accent);
}
.at-more:disabled {
  color: var(--c-muted);
  cursor: default;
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
  /* 全站唯一的模态遮罩色（tokens.css）。纯 alpha，不含模糊。 */
  background: var(--scrim, rgb(0 0 0 / 45%));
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
  /* 文件名不用等宽字体：它不是代码，而等宽字体会让中文文件名排得稀稀拉拉。 */
  font-size: var(--fs-14);
  color: var(--c-text);
  overflow-wrap: anywhere;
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
.at-search:focus {
  outline: none;
  border-color: var(--c-accent);
  box-shadow: 0 0 0 3px color-mix(in srgb, var(--c-accent) 18%, transparent);
}
.at-hits {
  list-style: none;
  margin: 0 0 12px;
  padding: 0;
  max-height: 240px;
  overflow-y: auto;
  overscroll-behavior: contain;
  display: flex;
  flex-direction: column;
}
.at-hit {
  width: 100%;
  min-height: var(--tap-min);
  padding: 0 10px;
  border: 0;
  border-radius: var(--radius-xs);
  background: transparent;
  color: var(--c-text);
  font-size: var(--fs-14);
  text-align: left;
  cursor: pointer;
}
.at-hit:hover {
  background: var(--c-hover);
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

</style>
