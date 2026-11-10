<script setup lang="ts">
// 4.10 回收站（M3.8 第 5 批；第七十五轮重做界面与交互）。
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
//
// ── 第七十五轮：为什么整体重做 ──────────────────────────────────────────
//
// 用户的判断是"回收站界面太丑，功能与界面都要对齐行业标准"。对照下来，
// 旧实现有四处**结构性**偏离，不只是样式问题：
//   ① **没有多选**。回收站是"批量处置"最典型的场景（清掉一周里删错的一批），
//      Google Drive 回收站、Apple 照片「最近删除」、Notion 垃圾箱**都支持**
//      "选中若干 → 恢复 / 永久删除"。旧实现只能一条一条点，或者被迫"清空"。
//      为此本轮给 `POST /api/notes/batch` 增加了 `purge` 动作（服务端单事务、
//      只删确实在回收站里的、附件先入孤儿队列、提交后摘倒排索引）。
//   ② **没有"当前有多少篇"**。标题旁边一个数字是回收站的**唯一规模感**。
//   ③ **卡片是一条条横幅**：在 700px 宽的第三栏里，一行只有一条笔记，
//      30 篇要滚三屏。行业口径是**网格**（240px 起自适应），一屏看全。
//   ④ **操作是两枚并排的文字按钮**，与"打开这篇"抢同一行 —— 主操作（恢复）
//      反而比危险操作（彻底删除）更不起眼。
import { computed, ref } from 'vue'
import { useViewRefresh } from '../composables/useViewRefresh'
import { useRouter } from 'vue-router'
import { FolderClosed, RotateCcw, Trash2 } from '@lucide/vue'
import { api, ApiRequestError } from '../api/client'
import type { TrashItem } from '@shared/types'
import { pushToast } from '../ui/toast'
import ConfirmDialog from '../components/ConfirmDialog.vue'

const router = useRouter()

const items = ref<TrashItem[]>([])
/**
 * 【第 30 轮 · B9】回收站**总篇数**（不是已加载条数）。
 * 列表是游标分页，未点「加载更多」时 items.length 只是第一页；后端
 * `DELETE /api/notes/trash` 删的却是全部。标题与清空确认框都曾用
 * items.length，会出现「确认框写 50 篇、实际删 200 篇」的谎报。
 */
const trashTotal = ref<number | null>(null)
const cursor = ref<string | null>(null)
const loading = ref(false)
const loadingMore = ref(false)
const errorText = ref('')
const retainDays = ref(0)
/** 批量操作进行中：禁用按钮，避免连点产生重复请求。 */
const acting = ref(false)
/** 多选：勾选的 uid。为空的语义是"没有选择"，不是"选择了 0 个"。 */
const selected = ref<Set<string>>(new Set())
const selectedCount = computed(() => selected.value.size)
const allSelected = computed(() => items.value.length > 0 && selectedCount.value >= items.value.length)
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

function clearSelection(): void {
  selected.value = new Set()
}

async function load(reset: boolean, silent = false): Promise<void> {
  if (reset) {
    if (!silent) loading.value = true
    cursor.value = null
    // 清单换了，勾选的 uid 可能已经不在这批里 —— 不清就会带着幽灵选中。
    clearSelection()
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
    if (reset) void loadTotal()
  } catch (e) {
    errorText.value = e instanceof ApiRequestError ? e.message : '加载失败'
  } finally {
    loading.value = false
    loadingMore.value = false
  }
}

/** 取回收站总数（4.12：破坏性确认框必须写准确篇数）。 */
async function loadTotal(): Promise<void> {
  try {
    const r = await api.get<{ total?: number }>('/api/notes/trash/count')
    const n = Number(r?.total)
    trashTotal.value = Number.isFinite(n) && n >= 0 ? n : null
  } catch {
    trashTotal.value = null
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

/*
 * 保留天数只在挂载时取一次：它是偏好，不随列表刷新而变化。
 * （`useViewRefresh` 只负责清单，两者独立。）
 */
void loadRetainDays()

/*
 * 【第七十一轮】回收站同样在 `<KeepAlive :max="2">` 里被缓存：删掉一篇笔记、
 * 或从回收站恢复 / 彻底删除之后离开再回来，只靠 `onMounted` 会保留旧清单
 * （"我刚删的那篇怎么还在回收站里"就是这么来的）。口径见 useViewRefresh。
 */
useViewRefresh((reason) => load(true, reason === 'activate'))

const empty = computed(() => !loading.value && items.value.length === 0 && !errorText.value)

function fmt(iso: string): string {
  const t = Date.parse(iso)
  if (Number.isNaN(t)) return iso
  const d = new Date(t)
  const p = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`
}

/** 卡片上只放"月-日 时:分"：年份在 30 天的窗口里没有信息量。 */
function shortDate(iso: string): string {
  const t = Date.parse(iso)
  if (Number.isNaN(t)) return iso
  const d = new Date(t)
  const p = (n: number) => String(n).padStart(2, '0')
  return `${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`
}

function openNote(t: TrashItem): void {
  void router.push({ path: `/note/${t.uid}` })
}

// ── 多选 ────────────────────────────────────────────────────────────────

function toggleOne(uid: string): void {
  const s = new Set(selected.value)
  if (s.has(uid)) s.delete(uid)
  else s.add(uid)
  selected.value = s
}

function toggleAll(): void {
  selected.value = allSelected.value ? new Set() : new Set(items.value.map((t) => t.uid))
}

// ── 通知别的视图 ────────────────────────────────────────────────────────

/**
 * 回收站里的每一次成功操作，都会改变**别的视图**看到的东西：
 *   · 侧栏的文件夹 / 标签计数（`gnote:notes-changed`）；
 *   · 第二栏列表：恢复的笔记可能重新出现在某个列表里（`gnote:note-props`）。
 *
 * 第二栏按 uid 处理（"这篇的哪一面变了"），所以恢复是**逐条**广播；
 * 那边有 150ms 合并窗口，50 条也只触发一次重拉，不会把接口打成串。
 * 而"彻底删除"不需要通知第二栏 —— 列表里本来就没有它。
 */
function notifyNotesChanged(): void {
  window.dispatchEvent(new CustomEvent('gnote:notes-changed'))
}

function notifyRestored(uids: string[]): void {
  for (const uid of uids) {
    window.dispatchEvent(new CustomEvent('gnote:note-props', { detail: { uid, kind: 'restore' } }))
  }
}

// ── 操作 ────────────────────────────────────────────────────────────────

async function runRestore(uids: string[]): Promise<void> {
  if (acting.value || uids.length === 0) return
  acting.value = true
  try {
    await api.post('/api/notes/batch', { uids, action: 'restore' })
    pushToast(uids.length === 1 ? '已恢复' : `已恢复 ${uids.length} 篇`, 'info')
    notifyNotesChanged()
    notifyRestored(uids)
    await load(true, true)
  } finally {
    acting.value = false
  }
}

async function restore(t: TrashItem): Promise<void> {
  try {
    await runRestore([t.uid])
  } catch (e) {
    pushToast(`恢复失败：${e instanceof Error ? e.message : '未知错误'}`, 'error')
  }
}

async function restoreSelected(): Promise<void> {
  try {
    await runRestore(Array.from(selected.value))
  } catch (e) {
    pushToast(`恢复失败：${e instanceof Error ? e.message : '未知错误'}`, 'error')
  }
}

/**
 * 彻底删除（单篇或所选）。
 *
 * 不可撤销 ⇒ 必须二次确认并写明后果（4.12）。多篇时确认框里写**篇数**，
 * 而不是"这些笔记" —— 用户要能核对"我到底选中了几篇"。
 */
function askPurge(uids: string[]): void {
  if (uids.length === 0) return
  const one = uids.length === 1
  confirm.value = {
    title: one ? '彻底删除这篇笔记？' : `彻底删除所选的 ${uids.length} 篇笔记？`,
    detail: '此操作不可恢复：笔记及其版本历史将被永久删除，不进回收站。',
    confirmText: one ? '彻底删除' : `彻底删除 ${uids.length} 篇`,
    run: async () => {
      await api.post('/api/notes/batch', { uids, action: 'purge' })
      pushToast(one ? '已彻底删除' : `已彻底删除 ${uids.length} 篇`, 'info')
      notifyNotesChanged()
      await load(true, true)
    },
  }
}

/** 清空回收站：二次确认 + 写明受影响篇数（4.12 明文）。 */
async function askEmpty(): Promise<void> {
  // 确认框打开前**重新取一次总数**：用户可能刚在别的标签页删了笔记，
  // 也可能列表还停在旧缓存上。拿不到时才退回已加载条数，并明确写"已加载"。
  await loadTotal()
  const n = trashTotal.value
  const scope = n === null
    ? `已加载的 ${items.value.length} 篇笔记（总数获取失败，实际将清空全部）`
    : `${n} 篇笔记`
  confirm.value = {
    title: '清空回收站？',
    detail: `回收站中的 ${scope}将被永久删除，此操作不可恢复。`,
    confirmText: '全部彻底删除',
    run: async () => {
      await api.del('/api/notes/trash')
      pushToast('回收站已清空', 'info')
      notifyNotesChanged()
      await load(true, true)
    },
  }
}

async function onConfirm(): Promise<void> {
  const c = confirm.value
  if (!c) return
  confirm.value = null
  acting.value = true
  try {
    await c.run()
  } catch (e) {
    pushToast(`操作失败：${e instanceof Error ? e.message : '未知错误'}`, 'error')
  } finally {
    acting.value = false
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
      <div class="tr-head-main">
        <h1 class="tr-h1">
          回收站
          <!-- 篇数是回收站唯一的"规模感"：没有它，用户不知道还剩多少要清理。 -->
          <span v-if="(trashTotal ?? items.length) > 0" class="tr-total">{{ trashTotal ?? items.length }}</span>
        </h1>
        <p class="tr-note">
          删除的笔记先放在这里，{{ retainDays > 0 ? retainDays + ' 天内可恢复' : '保留期内可恢复' }}，到期自动清理
        </p>
      </div>
      <button
        v-if="items.length > 0"
        type="button"
        class="tr-empty-btn"
        :disabled="acting"
        title="清空回收站（不可恢复）"
        @click="askEmpty"
      >
        清空回收站
      </button>
    </header>

    <p v-if="errorText" class="tr-error" role="alert">{{ errorText }}</p>

    <!-- 加载态：骨架卡而不是一行"加载中…"—— 网格视图的占位要保住布局， -->
    <!-- 否则正文区域会在加载完成的一瞬间从 0 高跳到满屏（滚动条闪烁）。 -->
    <div v-if="loading" class="tr-skel" aria-hidden="true">
      <div v-for="i in 6" :key="i" class="tr-skel-card" />
    </div>

    <div v-else-if="empty" class="tr-empty">
      <span class="tr-empty-ico"><Trash2 :size="22" aria-hidden="true" /></span>
      <p class="tr-empty-t">回收站是空的</p>
      <p class="tr-empty-sub">
        在笔记的 ⋯ 菜单里选「移入回收站」就会出现在这里，
        {{ retainDays > 0 ? retainDays + ' 天内' : '保留期内' }}随时可以恢复。
      </p>
    </div>

    <template v-else>
      <!--
        批量条：全选 / 已选计数 / 恢复 / 彻底删除。
        与第二栏的多选条同一套语言（图标 + 文字、危险动作只染图标色），
        两个视图的"选中之后能做什么"长得一样，用户不需要重新学一遍。
      -->
      <div class="tr-bar" role="toolbar" aria-label="回收站批量操作">
        <label class="tr-all">
          <input
            type="checkbox"
            :checked="allSelected"
            :indeterminate="selectedCount > 0 && !allSelected"
            aria-label="全选回收站"
            @change="toggleAll"
          />
          <span>全选</span>
        </label>
        <span class="tr-selcount">已选 <b>{{ selectedCount }}</b> 篇</span>
        <button
          type="button"
          class="tr-bar-btn"
          :disabled="acting || selectedCount === 0"
          :title="selectedCount === 0 ? '请先勾选笔记' : '恢复所选的笔记'"
          aria-label="恢复所选"
          @click="restoreSelected"
        >
          <RotateCcw :size="15" aria-hidden="true" />
          <span>恢复</span>
        </button>
        <button
          type="button"
          class="tr-bar-btn tr-bar-danger"
          :disabled="acting || selectedCount === 0"
          :title="selectedCount === 0 ? '请先勾选笔记' : '彻底删除所选的笔记（不可恢复）'"
          aria-label="彻底删除所选"
          @click="askPurge(Array.from(selected))"
        >
          <Trash2 :size="15" aria-hidden="true" />
          <span>彻底删除</span>
        </button>
      </div>

      <div class="tr-scroll">
        <ul class="tr-grid">
          <li
            v-for="t in items"
            :key="t.uid"
            class="tr-card"
            :class="{ 'tr-card-sel': selected.has(t.uid) }"
          >
            <label class="tr-check">
              <input
                type="checkbox"
                :checked="selected.has(t.uid)"
                :aria-label="`选择 ${t.title || '（无标题）'}`"
                @change="toggleOne(t.uid)"
              />
            </label>
            <!--
              卡片主体是一枚**按钮**：点它 = 打开这篇（只读）。
              勾选框在卡片左上角、独立于按钮 —— 把勾选框嵌进按钮里，
              点击与勾选会互相触发（`<button>` 里不能有 `<input>`）。

              除 `.tr-open` 外还挂着旧名 `.tr-main`：验收脚本（acc-ui14）按这个
              类名点"从回收站打开一篇"，保留别名比改脚本更稳（同一节点两个名字
              没有歧义，而改脚本要同步所有引用）。
            -->
            <button type="button" class="tr-open tr-main" @click="openNote(t)">
              <span class="tr-title">
                <span v-if="t.icon" class="tr-ico" aria-hidden="true">{{ t.icon }}</span>
                <span class="tr-title-text">{{ t.title || '（无标题）' }}</span>
              </span>
              <span v-if="t.excerpt" class="tr-excerpt">{{ t.excerpt }}</span>
              <span class="tr-foot">
                <span class="tr-date" :title="fmt(t.deletedAt)">{{ shortDate(t.deletedAt) }} 删除</span>
                <!--
                  【第八十轮】原位置。只有"删除文件夹"连带进来的笔记才有这条路径，
                  而恢复时它会按这条路径挂回去 —— 用户点"恢复"之前有权知道去哪。
                  没有路径时（用户直接删的笔记）不渲染，避免一排无意义的空标签。
                -->
                <span v-if="t.folderPath && t.folderPath.length" class="tr-from" :title="`原位置：${t.folderPath.join(' / ')}`">
                  <FolderClosed :size="11" aria-hidden="true" />
                  <span class="tr-from-text">{{ t.folderPath.join(' / ') }}</span>
                </span>
                <!-- 剩余天数 ≤ 3 天转危险色：这是"再不处理就没了"的唯一提示。 -->
                <span class="tr-days" :class="{ 'tr-days-warn': t.remainingDays <= 3 }">
                  {{ t.remainingDays }} 天后清理
                </span>
              </span>
            </button>
            <!--
              恢复 / 彻底删除：**图标按钮**，悬停或键盘聚焦时显形。
              常驻两枚文字按钮会让每一张卡都长出一条"操作栏"，网格里 30 张卡
              就是 60 个按钮；行业口径（Google Drive、Finder、Apple 照片）
              都是"选中后从工具栏操作"或"悬停出图标"。触屏没有 hover，
              由 `@media (hover: none)` 常驻显形，不会变成点不到的功能。
            -->
            <div class="tr-acts">
              <button
                type="button"
                class="tr-act"
                title="恢复"
                :aria-label="`恢复：${t.title || '（无标题）'}`"
                :disabled="acting"
                @click="restore(t)"
              >
                <RotateCcw :size="15" aria-hidden="true" />
              </button>
              <button
                type="button"
                class="tr-act tr-act-danger"
                title="彻底删除"
                :aria-label="`彻底删除：${t.title || '（无标题）'}`"
                :disabled="acting"
                @click="askPurge([t.uid])"
              >
                <Trash2 :size="15" aria-hidden="true" />
              </button>
            </div>
          </li>
        </ul>
        <div class="tr-more">
          <button v-if="cursor !== null" type="button" :disabled="loadingMore" @click="load(false)">
            {{ loadingMore ? '加载中…' : '加载更多' }}
          </button>
        </div>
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
 * 宽屏（≥600px）才回到"一行内左中右"。
 */
.tr-head {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--sp-2) var(--sp-3);
  padding: var(--sp-3) var(--sp-4);
  border-bottom: 1px solid var(--c-border);
}
@media (min-width: 600px) {
  .tr-head {
    flex-wrap: nowrap;
    justify-content: space-between;
  }
}
.tr-head-main {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}
.tr-h1 {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  margin: 0;
  font-size: var(--fs-18);
  font-weight: 600;
  color: var(--c-text);
}
/* 篇数徽标：中性底，不与危险色的「清空」抢注意力。 */
.tr-total {
  min-width: 22px;
  height: 20px;
  padding: 0 7px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  border-radius: 999px;
  background: var(--c-surface-2);
  color: var(--c-muted);
  font-size: var(--fs-12);
  font-weight: 600;
  font-variant-numeric: tabular-nums;
}
.tr-note {
  margin: 0;
  font-size: var(--fs-12);
  color: var(--c-muted);
}
/*
 * 「清空回收站」= 破坏性批量动作的**次级**形态：描边危险色。
 * 不能用实心红 —— 它常驻在标题栏里，实心红会让整个视图看起来"正在报警"。
 */
.tr-empty-btn {
  flex: 0 0 auto;
  min-height: 30px;
  padding: 0 var(--sp-3);
  border: 1px solid color-mix(in srgb, var(--c-danger) 55%, var(--c-border));
  border-radius: var(--radius-xs);
  background: transparent;
  color: var(--c-danger);
  font-size: var(--fs-12);
  font-weight: 600;
  cursor: pointer;
  transition: background-color 120ms ease;
}
.tr-empty-btn:hover:not(:disabled) {
  background: color-mix(in srgb, var(--c-danger) 10%, transparent);
}
.tr-empty-btn:disabled {
  opacity: 0.4;
  cursor: not-allowed;
}

/* 批量条：与第二栏多选条同一梯度（12px 文字、28–30px 控件）。 */
.tr-bar {
  flex: 0 0 auto;
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  padding: var(--sp-2) var(--sp-4);
  border-bottom: 1px solid var(--c-border);
  background: var(--c-surface);
  font-size: var(--fs-12);
  color: var(--c-muted);
}
.tr-all {
  display: inline-flex;
  align-items: center;
  gap: var(--sp-1);
  cursor: pointer;
}
.tr-all input {
  margin: 0;
  cursor: pointer;
}
.tr-selcount b {
  color: var(--c-text);
  font-weight: 600;
  font-variant-numeric: tabular-nums;
}
/*
 * 两个批量动作**成组靠右**：`margin-left: auto` 加在每一枚上，第一枚吃掉
 * 全部剩余空间 ⇒ 两枚紧挨着贴在右端，与左侧的"全选 / 已选 N 篇"分开。
 * （只给危险那枚加 auto 会让两个动作被整条空白隔开，读起来像两个不同区段。）
 */
.tr-bar-btn {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  min-height: 28px;
  margin-left: auto;
  padding: 0 var(--sp-2);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-xs);
  background: var(--c-surface);
  color: var(--c-text);
  font-size: var(--fs-12);
  cursor: pointer;
}
.tr-bar-btn:hover:not(:disabled) {
  background: var(--c-hover);
}
.tr-bar-btn:disabled {
  opacity: 0.4;
  cursor: not-allowed;
}
/* 危险动作只染色，不额外推位置（位置由上面那条 `margin-left: auto` 统一决定）。 */
.tr-bar-danger {
  color: var(--c-danger);
  border-color: color-mix(in srgb, var(--c-danger) 45%, var(--c-border));
}
.tr-bar-danger:hover:not(:disabled) {
  background: color-mix(in srgb, var(--c-danger) 10%, transparent);
}

.tr-error {
  margin: var(--sp-2) var(--sp-4);
  color: var(--c-danger);
  font-size: var(--fs-14);
}

.tr-scroll {
  flex: 1 1 auto;
  min-height: 0;
  overflow-y: auto;
}

/*
 * 网格：240px 起自适应。
 * 回收站的卡片里**没有需要横向阅读的长文本**（标题 + 两行摘要），
 * 所以可以网格化 —— 一屏看全 12–20 篇，而不是一屏 6 条横幅。
 */
.tr-grid {
  list-style: none;
  margin: 0;
  padding: var(--sp-3) var(--sp-4);
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(240px, 1fr));
  gap: var(--sp-3);
}
.tr-card {
  position: relative;
  display: flex;
  flex-direction: column;
  border: 1px solid var(--c-border);
  border-radius: var(--radius-md);
  background: var(--c-surface);
  transition: border-color 140ms ease, box-shadow 140ms ease;
}
.tr-card:hover {
  border-color: color-mix(in srgb, var(--c-accent) 40%, var(--c-border));
  box-shadow: var(--shadow-1);
}
/* 选中：换成强调色描边 + 淡底（与第二栏卡片的选中态同一视觉通道）。 */
.tr-card-sel {
  border-color: var(--c-accent);
  background: var(--c-selected-soft);
}
.tr-check {
  position: absolute;
  top: var(--sp-2);
  left: var(--sp-2);
  z-index: 1;
  display: flex;
  padding: 2px;
  border-radius: var(--radius-xs);
  background: var(--c-surface);
  cursor: pointer;
}
.tr-check input {
  margin: 0;
  cursor: pointer;
}
.tr-open {
  display: flex;
  flex-direction: column;
  gap: var(--sp-1);
  flex: 1 1 auto;
  min-width: 0;
  /* 左侧留出勾选框的位置：文字不能压在勾选框底下。 */
  padding: var(--sp-3) var(--sp-3) var(--sp-2) 34px;
  border: 0;
  border-radius: var(--radius-md);
  background: transparent;
  text-align: left;
  cursor: pointer;
}
.tr-title {
  display: flex;
  align-items: flex-start;
  gap: 4px;
  min-width: 0;
}
.tr-ico {
  flex: none;
  font-size: var(--fs-14);
  line-height: 20px;
}
.tr-title-text {
  font-size: var(--fs-14);
  font-weight: 600;
  color: var(--c-text);
  /* 两行截断：标题是这张卡唯一的强标识，不能压成半句话。 */
  display: -webkit-box;
  -webkit-box-orient: vertical;
  -webkit-line-clamp: 2;
  line-clamp: 2;
  overflow: hidden;
  overflow-wrap: anywhere;
}
.tr-excerpt {
  font-size: var(--fs-12);
  line-height: 1.55;
  color: var(--c-muted);
  display: -webkit-box;
  -webkit-box-orient: vertical;
  -webkit-line-clamp: 2;
  line-clamp: 2;
  overflow: hidden;
}
.tr-foot {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  margin-top: auto;
  padding-top: var(--sp-1);
  font-size: var(--fs-12);
  color: var(--c-muted);
}
.tr-date {
  white-space: nowrap;
}
/*
 * 原位置（第八十轮）。`min-width: 0` + 省略号：路径可能很长（`工作/客户/2026/Q4`），
 * 而这一行还有"删除时间"和"剩余天数"两个不可压缩的字段 —— 缺了 min-width，
 * flex 子项的最小内容宽度会把它们挤出卡片。
 */
.tr-from {
  display: inline-flex;
  align-items: center;
  gap: 3px;
  min-width: 0;
  overflow: hidden;
  white-space: nowrap;
  text-overflow: ellipsis;
  opacity: 0.9;
}
.tr-from svg {
  flex: 0 0 auto;
}
/* 截断必须落在**文本自身**上：`inline-flex` 容器上的 text-overflow 不生效。 */
.tr-from-text {
  min-width: 0;
  overflow: hidden;
  white-space: nowrap;
  text-overflow: ellipsis;
}
.tr-days {
  margin-left: auto;
  white-space: nowrap;
  font-variant-numeric: tabular-nums;
}
.tr-days-warn {
  color: var(--c-danger);
  font-weight: 600;
}
/*
 * 操作按钮浮在卡片底部右侧：默认透明，悬停 / 键盘聚焦时显形。
 * 触屏（`hover: none`）常驻显形 —— 否则"恢复"在手机上根本看不见。
 */
.tr-acts {
  position: absolute;
  right: var(--sp-2);
  bottom: 34px;
  display: flex;
  gap: 2px;
  opacity: 0;
  transition: opacity 120ms ease;
}
.tr-card:hover .tr-acts,
.tr-card:focus-within .tr-acts {
  opacity: 1;
}
@media (hover: none) {
  .tr-acts {
    opacity: 1;
  }
}
.tr-act {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 28px;
  height: 28px;
  border: 1px solid var(--c-border);
  border-radius: var(--radius-xs);
  background: var(--c-surface);
  color: var(--c-text);
  cursor: pointer;
  box-shadow: var(--shadow-1);
}
.tr-act:hover:not(:disabled) {
  border-color: var(--c-accent);
  color: var(--c-accent);
}
.tr-act-danger:hover:not(:disabled) {
  border-color: var(--c-danger);
  color: var(--c-danger);
}
.tr-act:disabled {
  opacity: 0.4;
  cursor: not-allowed;
}

/* 空态：图标 + 一句结论 + 一句"怎么产生第一条"。 */
.tr-empty {
  display: flex;
  flex: 1 1 auto;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: var(--sp-2);
  padding: var(--sp-8) var(--sp-4);
  text-align: center;
}
.tr-empty-ico {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 44px;
  height: 44px;
  margin-bottom: var(--sp-1);
  border-radius: 50%;
  background: var(--c-surface-2);
  color: var(--c-muted);
}
.tr-empty-t {
  margin: 0;
  font-size: var(--fs-14);
  font-weight: 600;
  color: var(--c-text);
}
.tr-empty-sub {
  margin: 0;
  max-width: 34em;
  font-size: var(--fs-12);
  line-height: 1.6;
  color: var(--c-muted);
}

/* 骨架卡：只画轮廓，不做闪光动画（`prefers-reduced-motion` 下无需再降级）。 */
.tr-skel {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(240px, 1fr));
  gap: var(--sp-3);
  padding: var(--sp-3) var(--sp-4);
}
.tr-skel-card {
  height: 108px;
  border: 1px solid var(--c-border);
  border-radius: var(--radius-md);
  background: var(--c-surface-2);
}

.tr-more {
  padding: 0 var(--sp-4) var(--sp-4);
}
.tr-more button {
  min-height: var(--tap-min);
  padding: 0 var(--sp-3);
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

</style>
