<script setup lang="ts">
// 4.3.2 笔记列表视图 + 4.10 的列表框架。
//
// 本批范围（15.4 第 2 批 = M3.2 + M3.4）：列表与筛选（4.3.2 / 4.10 / 5.2.1）。
// 编辑器、搜索面板、五个视图、回收站视图分属第 3–5 批，不在此实现。
//
// 三处容易写错、且写错了不会报错的地方，已在下方各常量处注明理由。

import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { PanelLeft } from '@lucide/vue'
import { api, ApiRequestError } from '../api/client'
import { ListFilter, ListViewMode, type ApiResponse, type NoteListItem } from '@shared/types'
import NoteCard from '../components/NoteCard.vue'
import ConfirmDialog from '../components/ConfirmDialog.vue'
import WelcomeGuide from '../components/WelcomeGuide.vue'
import FilterChip from '../components/FilterChip.vue'
import ContextMenu from '../components/ContextMenu.vue'
import PickerDialog from '../components/PickerDialog.vue'
import { pushToast } from '../ui/toast'
import { clearListContext, setListContext } from '../state/listContext'

/** 4.10 / 9.5：无限滚动到 2000 条停止加载并提示使用搜索。 */
const MAX_ITEMS = 2000
/** 5.2 批量接口上限；4.3.2 要求达到上限时"全选"自动截断并提示。 */
const MAX_SELECT = 200
/** 4.3.2：容器 < 420px 自动以紧凑样式渲染（渲染层自适应，不是另一个默认值）。 */
const NARROW_PX = 420
/**
 * 4.12：骨架屏条目数。
 *
 * 【审查修正 M3.2-R33】取 5 而非 3：骨架屏的作用是**占位**，若条数远少于真实
 * 首屏（limit=50，常见是一屏十几条），数据返回时列表高度会成倍增长，页面被
 * 撑开而抖动。条数与单条高度都要贴近真实值，切换才平顺。
 */
const SKELETON_COUNT = 5
const PAGE_SIZE = 50

const items = ref<NoteListItem[]>([])
const cursor = ref<string | null>(null)
const loading = ref(false)
const errorText = ref('')
/** 没有下一页了：不再发请求，避免"到底了还在转圈"。 */
const reachedEnd = ref(false)
/**
 * 【审查修正 M3.2-R31】"已经成功取到过（或至少尝试过）一次结果"。
 *
 * 修复前只用 `loading` 排除空态，但**首帧** loading 还是 false（onMounted 尚未
 * 跑），于是组件第一次渲染时 items=[] 且 loading=false —— `emptyText` 立刻判空
 * 并显示"还没有笔记"，下一帧 loading 变 true 才换成骨架屏。用户看到的就是
 * "先闪一句『还没有笔记』，再变成列表"。切筛选时同理（reload 先清空 items）。
 *
 * 这个闪烁比空白更像数据错乱：它先给出一个**确定**的结论（没有笔记），
 * 随后又自己推翻。故判空前必须先确认"确实取到过结果"，而不是只看 loading。
 */
const loadedOnce = ref(false)
/**
 * 达到 2000 条上限（4.10 / 9.5）。
 *
 * 【审查修正 M3.2-R3】此前与"到底了"共用一个 reachedCap，文案却固定写成
 * "更多结果请使用搜索"。于是笔记不足 2000 条时（绝大多数真实情况）用户会看到
 * 一句指向不存在的结果的提示 —— 提示本身成了误导。两者必须分开。
 */
const atCap = ref(false)

const filter = ref<ListFilter>(ListFilter.ALL)
/**
 * 【第 15 章审查补录 · M3.1 第 1 批】4.4.1 左栏的文件夹树 / 标签落地后，列表
 * 必须能按它们收窄 —— 否则"点了文件夹没反应"。
 *
 * 二者**互斥**（folderId / tagId 不能同时下传，6.4 同一口径），故用一个
 * `scope` 承载，切换时整体替换。
 */
const scope = ref<{ folderId: number | null; tagId: number | null }>({
  folderId: null,
  tagId: null,
})
/** 用户偏好值，跨设备同步（4.3.2）。窄列降级不改这个值。 */
const viewMode = ref<ListViewMode>(ListViewMode.CARD)
/** 渲染层按容器宽度的自动降级结果，与 viewMode 无关。 */
const narrow = ref(false)

const selectMode = ref(false)
const selected = ref<Set<string>>(new Set())

// ── 4.3.2 批量操作 ──────────────────────────────────────────────────
//
// 【审查修正 M3.2-R2】4.3.2 原文：多选模式"提供『全选（当前筛选结果）』、
// 批量移动 / 加标签 / 归档 / 删除"。此前只实现了"选"，四个操作一个都没有 ——
// 多选模式能进、能全选，却没有任何可执行动作，等于半个功能。
// 后端 POST /api/notes/batch 已支持 trash / archive / move / addTag，此处接上。

interface FolderNodeDTO {
  id: number
  name: string
  children?: FolderNodeDTO[]
}
interface TagDTO {
  id: number
  name: string
}

const folders = ref<{ id: number; name: string }[]>([])
const tags = ref<TagDTO[]>([])
const moveTarget = ref<number | null>(null)
const tagTarget = ref<number | null>(null)
/** 批量操作进行中：禁用按钮，避免连点产生重复的批量请求。 */
const acting = ref(false)
/**
 * 【审查修正 M3.2-R32】批量操作的**成功**反馈。
 *
 * 修复前 batch() 成功后只调用 reload()，界面**没有任何提示**。而"移动"这个
 * 动作在"全部"筛选下**不会让笔记离开列表**（只是改了 folder_id，列表里看不出来），
 * 于是用户点完"移动"看到的是"什么都没发生" —— 实测反馈："测试了移动没反应"。
 *
 * 没有反馈的操作等于没执行：用户无法区分"成功了但看不出来"与"根本没生效"。
 * 成功反馈与错误同等重要，不能只做一半。
 */
const noticeText = ref('')
let noticeTimer: ReturnType<typeof setTimeout> | null = null

function notify(msg: string): void {
  noticeText.value = msg
  if (noticeTimer) clearTimeout(noticeTimer)
  // 4 秒足够读完一句短提示；不清空的话会长期占着一行。
  noticeTimer = setTimeout(() => {
    noticeText.value = ''
  }, 4000)
}

/** 按动作生成中文结果文案；trash 额外说明去向（回收站视图不在本批）。 */
function resultText(action: string, n: number): string {
  switch (action) {
    case 'move':
      return `已移动 ${n} 篇`
    case 'addTag':
      return `已为 ${n} 篇加标签`
    case 'archive':
      return `已归档 ${n} 篇（可在"归档"筛选中查看）`
    case 'trash':
      return `已将 ${n} 篇移入回收站（回收站视图随后续批次落地）`
    default:
      return `已完成 ${n} 篇`
  }
}

/** 文件夹树是嵌套的，下拉需要扁平列表（带缩进体现层级）。 */
function flattenFolders(nodes: FolderNodeDTO[], depth = 0): { id: number; name: string }[] {
  const out: { id: number; name: string }[] = []
  for (const n of nodes ?? []) {
    if (typeof n?.id === 'number') {
      out.push({ id: n.id, name: '　'.repeat(depth) + String(n.name ?? '') })
    }
    if (Array.isArray(n?.children)) out.push(...flattenFolders(n.children, depth + 1))
  }
  return out
}

async function loadBatchTargets(): Promise<void> {
  try {
    // 【审查修正 M3.2-R18】api 层已剥掉 `{ data }` 外壳，这里拿到的**就是数组**。
    // 泛型再包一层 ApiResponse 并取 `.data` 会恒为 undefined —— 静默空列表。
    const fr = await api.get<FolderNodeDTO[]>('/api/folders/tree')
    folders.value = flattenFolders(fr ?? [])
    if (folders.value.length > 0 && moveTarget.value === null) {
      moveTarget.value = folders.value[0].id
    }
  } catch {
    folders.value = [] // 取不到就不提供"移动"，其余批量操作不受影响。
  }
  try {
    const tr = await api.get<TagDTO[]>('/api/tags')
    tags.value = tr ?? []
    if (tags.value.length > 0 && tagTarget.value === null) {
      tagTarget.value = tags.value[0].id
    }
  } catch {
    tags.value = []
  }
}

// ── 4.12：确认对话框（全局唯一组件）───────────────────────────────────
const confirmPayload = ref<{ title: string; detail: string; confirmText: string } | null>(null)
const confirmAction = ref<(() => Promise<void>) | null>(null)
/** 确认后重跑 batch 时不再二次确认（否则会无限弹）。 */
const skipConfirm = ref(false)

async function onConfirmed(): Promise<void> {
  const fn = confirmAction.value
  confirmPayload.value = null
  confirmAction.value = null
  if (!fn) return
  skipConfirm.value = true
  await fn()
  skipConfirm.value = false
}

function onConfirmClosed(): void {
  confirmPayload.value = null
  confirmAction.value = null
  skipConfirm.value = false
}

async function batch(action: string, extra?: Record<string, unknown>): Promise<void> {
  const uids = Array.from(selected.value)
  if (uids.length === 0) {
    // 明确指向"先勾选"，而不是笼统的失败 —— 用户实测点了"移动"没反应，
    // 很可能就是没勾选，而错误提示离按钮较远容易被忽略。
    errorText.value = '请先勾选笔记，再执行批量操作'
    return
  }
  // 批量删除影响面大且可撤销（进回收站），但仍需一次确认 —— 4.12 的确认规范。
  //
  // 【第十轮】改用 4.12 的**全局**确认对话框：C 项明写"页面不得各写一套"，
  // 而原生 confirm 的按钮文案、默认焦点、危险色均不可控，且阻塞主线程。
  if (action === 'trash' && !skipConfirm.value) {
    confirmPayload.value = {
      title: '移入回收站',
      detail: `将 ${uids.length} 篇笔记移入回收站。\n可在回收站中恢复。`,
      confirmText: '移入回收站',
    }
    confirmAction.value = () => batch('trash', extra)
    return
  }
  skipConfirm.value = false
  acting.value = true
  errorText.value = ''
  try {
    await api.post('/api/notes/batch', { uids, action, ...extra })
    // 必须显式告知结果：移动在"全部"筛选下不改变可见条目，光靠界面变化
    // 用户根本看不出操作是否生效（R32）。
    notify(resultText(action, uids.length))
    // 操作后列表内容已变（归档 / 删除都会让条目离开当前筛选），必须重新拉取。
    reload()
  } catch (e) {
    errorText.value = e instanceof ApiRequestError ? e.message || '操作失败' : '操作失败'
  } finally {
    acting.value = false
  }
}

let resizeObserver: ResizeObserver | null = null
let sentinelObserver: IntersectionObserver | null = null
const listEl = ref<HTMLElement | null>(null)
const sentinelEl = ref<HTMLElement | null>(null)

const CHIPS: { key: ListFilter; text: string }[] = [
  { key: ListFilter.ALL, text: '全部' },
  { key: ListFilter.FAVORITE, text: '收藏' },
  { key: ListFilter.PINNED, text: '置顶' },
  { key: ListFilter.ARCHIVED, text: '归档' },
]

/** 4.3.2：紧凑是渲染层的降级结果；用户偏好值始终参与计算。 */
const effectiveMode = computed<'card' | 'list' | 'compact'>(() =>
  narrow.value ? 'compact' : (viewMode.value as 'card' | 'list'),
)

const selectedCount = computed(() => selected.value.size)

function query(): string {
  const p = new URLSearchParams({ limit: String(PAGE_SIZE) })
  // "全部"不传 filter（后端恒带 is_archived=0 AND deleted_at IS NULL）。
  if (filter.value !== ListFilter.ALL) p.set('filter', filter.value)
  // 4.4.1：中间栏顶部第②行的排序（服务端白名单，见 6.2）。
  if (sortKey.value !== 'updated') p.set('sort', sortKey.value)
  if (sortOrder.value !== 'desc') p.set('order', sortOrder.value)
  // 4.4.1：左栏文件夹树 / 标签的收窄（服务端过滤，见 6.2）。
  if (scope.value.folderId !== null) p.set('folderId', String(scope.value.folderId))
  if (scope.value.tagId !== null) p.set('tagId', String(scope.value.tagId))
  if (cursor.value) p.set('cursor', cursor.value)
  return `/api/notes?${p.toString()}`
}

async function loadMore(): Promise<void> {
  if (loading.value || reachedEnd.value) return
  loading.value = true
  errorText.value = ''
  try {
    // 列表走 getList：cursor 是 data 的兄弟字段，用 api.get 会把它丢掉。
    const res = await api.getList<NoteListItem[]>(query())
    const batch = res.data ?? []
    items.value.push(...batch)
    cursor.value = res.cursor ?? null

    // 4.10：到 2000 条停止加载。
    if (items.value.length >= MAX_ITEMS) {
      atCap.value = true
      reachedEnd.value = true
    }
    // 没有下一页游标也停止（否则会一直用同一个游标重复拉同一页）。
    if (!cursor.value) reachedEnd.value = true
  } catch (e) {
    errorText.value = e instanceof ApiRequestError ? e.message || '加载失败' : '加载失败'
  } finally {
    loading.value = false
    // 失败也要置 true：否则会永远停在骨架屏，连错误提示都看不到。
    loadedOnce.value = true
  }
}

function reload(): void {
  items.value = []
  cursor.value = null
  loadedOnce.value = false
  reachedEnd.value = false
  atCap.value = false
  selected.value = new Set()
  void loadMore()
}

watch(filter, reload)
watch(scope, reload, { deep: true })

function setFilter(f: ListFilter): void {
  if (filter.value === f) return
  filter.value = f
}

function setMode(m: ListViewMode): void {
  viewMode.value = m
}

function toggleSelect(uid: string): void {
  const s = new Set(selected.value)
  if (s.has(uid)) s.delete(uid)
  else if (s.size < MAX_SELECT) s.add(uid)
  // 达上限时静默忽略会让用户以为点击失效，故给出提示。
  else errorText.value = `最多选择 ${MAX_SELECT} 篇`
  selected.value = s
}

// ── 4.4.3.1 桌面端多选：Ctrl/Cmd + 点击 / Shift + 点击 ───────────────────
//
// 【第 15 章第二轮审查补录 · M3.5 第 4 批】此前多选只有 4.3.2 的"先点选择按钮"
// 一条路径（移动端形态），桌面端那两种键鼠组合没有实现。
//
// 区间选择需要两个列表页才有的东西：**上次点击的锚点**与**当前渲染顺序**，
// 故放在这里而不是卡片里。

/** 区间选择的锚点：上一次 Ctrl/Cmd 点击（或上一次 Shift 点击）的 uid。 */
const anchorUid = ref<string | null>(null)

/** Shift + 点击：取锚点到当前项之间的**全部**项（含两端）。 */
function rangeTo(uid: string): string[] {
  const uids = items.value.map((n) => n.uid)
  const from = anchorUid.value ? uids.indexOf(anchorUid.value) : -1
  const to = uids.indexOf(uid)
  if (from < 0 || to < 0) return [uid]
  const lo = from <= to ? from : to
  const hi = from <= to ? to : from
  return uids.slice(lo, hi + 1)
}

function onMultiSelect(uid: string, mode: 'toggle' | 'range'): void {
  // 桌面端键鼠多选**隐含进入多选模式**：否则选完了却看不到批量操作条，
  // 用户不知道下一步能干什么（4.12：任何操作都要有可见的下一步）。
  if (!selectMode.value) selectMode.value = true

  const s = new Set(selected.value)
  if (mode === 'toggle') {
    if (s.has(uid)) s.delete(uid)
    else if (s.size < MAX_SELECT) s.add(uid)
    else {
      errorText.value = `最多选择 ${MAX_SELECT} 篇`
      return
    }
  } else {
    const picked = rangeTo(uid)
    // 区间一次性加入时同样受 200 上限约束；截断要提示，不能静默。
    const room = MAX_SELECT - s.size
    if (picked.length > room) {
      errorText.value = `最多选择 ${MAX_SELECT} 篇，本次区间已截断`
      picked.length = Math.max(0, room)
    }
    for (const u of picked) s.add(u)
  }
  selected.value = s
  anchorUid.value = uid
}

function selectAll(): void {
  // 4.3.2：达到上限时"全选"自动截断并提示。
  const capped = items.value.slice(0, MAX_SELECT)
  selected.value = new Set(capped.map((n) => n.uid))
  if (items.value.length > MAX_SELECT) {
    errorText.value = `已选至上限 ${MAX_SELECT} 篇（当前筛选结果共 ${items.value.length} 篇）`
  }
}

/**
 * 4.12：首屏加载用**骨架屏**（复用卡片轮廓），禁止空白。
 *
 * 【审查修正 M3.2-R11】修复前首屏只有一行"加载中…"文字，且 `emptyText` 未排除
 * 加载态 —— items 为空 + loading 为真时会同时渲染"还没有笔记"。于是每次打开
 * 列表（含切筛选后的 reload）都会闪一下"还没有笔记"，再跳成列表。用户看到的是
 * "先说没有、又冒出来"，比空白更容易被当成数据错乱。
 *
 * 骨架屏只在 items 为空时出现；滚动追加时 items 非空，仍用"加载中…"即可。
 */
const showSkeleton = computed(
  () => !loadedOnce.value || (loading.value && items.value.length === 0),
)

const emptyText = computed(() => {
  // 加载中不判空：此时"空"只是还没取到，不是真的没有笔记。
  if (loading.value) return ''
  // 一次结果都还没拿到（首帧 / 切筛选后）也不判空 —— 见 R31。
  if (!loadedOnce.value) return ''
  if (errorText.value) return ''
  if (items.value.length > 0) return ''
  // 5.13：空文件夹 / 空标签是**第三种**空态，既不是"首次使用"也不是
  // "筛选无结果" —— 用户库里明明有笔记，只是这个文件夹 / 标签下没有。
  // 此前三者共用一句"还没有笔记"，于是在空文件夹里也会弹欢迎引导
  // （引导文案是"创建第一篇笔记"），与事实矛盾。
  if (scope.value.folderId !== null) return '这个文件夹还没有笔记'
  if (scope.value.tagId !== null) return '这个标签下还没有笔记'
  // 4.10：筛选无结果 ≠ 首次使用，两者文案不同。
  return filter.value === ListFilter.ALL
    ? '还没有笔记'
    : '无匹配笔记，试试清空筛选'
})

/** 当前是否处于文件夹 / 标签收窄态（4.10 的"中间栏按文件夹筛选"）。 */
const isScoped = computed(
  () => scope.value.folderId !== null || scope.value.tagId !== null,
)

/**
 * 5.13 / 15.4「第 3 批补充」：首次使用（全部筛选下确认为零篇）显示欢迎引导，
 * 而不是一行占位文案。
 *
 * 【第六轮代码审查补录】**收窄态下不得显示欢迎引导**：用户库里有笔记，
 * 只是这个文件夹 / 标签是空的，此时弹"创建第一篇笔记"是错的。
 */
const showWelcome = computed(
  () => emptyText.value !== '' && filter.value === ListFilter.ALL && !isScoped.value,
)

// ── 5.13：空文件夹 / 空标签的"创建笔记"按钮 ─────────────────────────────
//
// 【第六轮代码审查补录】5.13 明写"空文件夹 / 空标签显示'创建笔记'按钮"。
// 此前空态只有一个"清空筛选"按钮，而收窄态下 filter 本就是 ALL —— 按钮
// 点了等于什么都没做，用户既建不了笔记也退不回收窄前。
//
// 在文件夹收窄态下新建的笔记**直接归入该文件夹**（POST /api/notes 带
// `folderId`）：用户此刻的意图就是"在这个文件夹里写一篇"，建完再手动移动一次
// 是多余的。
async function createNoteInScope(): Promise<void> {
  try {
    const body: Record<string, unknown> = { title: '', content: '' }
    if (scope.value.folderId !== null) body.folderId = scope.value.folderId
    const r = await api.post<{ uid: string }>('/api/notes', body)
    if (r?.uid) {
      pushToast('已创建笔记', 'info')
      void router.push({ path: `/note/${r.uid}` })
      return
    }
    reload()
  } catch (e) {
    pushToast(e instanceof ApiRequestError ? e.message || '新建失败' : '新建失败', 'error')
  }
}

onMounted(async () => {
  // 4.10：搜索面板的收窄 chip 默认值取自"当前列表所处的文件夹 / 标签"。
  // 【第 15 章审查补录】左栏文件夹树 / 标签已随 4.4.1 落地，上下文改由
  // `setScope` → `setListContext` 写入；此处仍先清一次，避免模块级 ref 带着
  // 上一次会话的值漂进来（见 state/listContext.ts）。
  clearListContext()

  // 4.3.2：视图模式取自 preferences，默认 card。
  try {
    type Prefs = { list_view_mode?: ListViewMode }
    const res = await api.get<Prefs>('/api/preferences')
    const m = res?.list_view_mode
    if (m === 'card' || m === 'list' || m === 'compact') viewMode.value = m
  } catch {
    // 取不到偏好就用默认 card，不阻断列表渲染。
  }

  // 窄容器自动降级（ResizeObserver 而不是 matchMedia：中间栏宽度可变，
  // 视口媒体查询无法反映"三栏布局下中间栏被挤压"的情况）。
  if (listEl.value && typeof ResizeObserver !== 'undefined') {
    resizeObserver = new ResizeObserver((entries) => {
      const w = entries[0]?.contentRect.width ?? 0
      narrow.value = w > 0 && w < NARROW_PX
    })
    resizeObserver.observe(listEl.value)
  }

  // 无限滚动。
  if (sentinelEl.value && typeof IntersectionObserver !== 'undefined') {
    sentinelObserver = new IntersectionObserver((entries) => {
      if (entries.some((e) => e.isIntersecting)) void loadMore()
    })
    sentinelObserver.observe(sentinelEl.value)
  }

  // 批量移动 / 加标签的目标列表。失败不影响列表本身，故不 await 到底。
  void loadBatchTargets()

  await loadMore()
})

onBeforeUnmount(() => {
  if (noticeTimer) clearTimeout(noticeTimer)
  resizeObserver?.disconnect()
  sentinelObserver?.disconnect()
})

// ── 4.4.3.1 桌面端右键菜单（笔记列表项） ────────────────────────────────
//
// 【第 15 章审查补录 · M3.5 第 4 批】4.4.3.1「桌面端右键菜单（必须有）」此前
// 未被 15.4 任何子阶段认领 —— 4.4.3.2 信息面板归了 M3.5，与它同属 4.4.3 的
// 右键菜单却整节落空，桌面端因此**没有任何入口**能触达复制副本 / 合并 / 移动
// / 版本历史这些"只存在于菜单里"的操作。现随本批补上。
//
// 菜单项与 4.4.3.1 表格逐条对齐（顺序一致）：
// 打开 / 复制副本 / 合并至… / 移动到… / 置顶 / 收藏 / 归档 / 移入回收站 / 版本历史。
//
// 其中"合并至…"与"移动到…"需要**先选目标**，不能由菜单一步完成，故走模态选择
// （PickerDialog）：右键菜单里的子菜单有"移动鼠标跨过兄弟项即关闭"的老问题。

const router = useRouter()

interface MenuItem {
  key: string
  text: string
  hint?: string
  danger?: boolean
}
interface PickOption {
  key: string
  text: string
}

const menuOpen = ref(false)
const menuX = ref(0)
const menuY = ref(0)
const menuUid = ref('')

const pickerOpen = ref(false)
const pickerTitle = ref('')
const pickerOptions = ref<PickOption[]>([])
/** 模态确认后走哪条分支：move 改 folder_id，merge 走合并端点。 */
const pickerKind = ref<'move' | 'merge'>('move')

/** 置顶 / 收藏 / 归档三项按**当前态**给出反向文案，避免出现两个"取消置顶"。 */
const menuItems = computed<MenuItem[]>(() => {
  const n = items.value.find((x) => x.uid === menuUid.value)
  return [
    { key: 'open', text: '打开' },
    { key: 'duplicate', text: '复制副本' },
    { key: 'merge', text: '合并至…' },
    { key: 'move', text: '移动到…' },
    { key: 'pin', text: n?.isPinned ? '取消置顶' : '置顶' },
    { key: 'favorite', text: n?.isFavorite ? '取消收藏' : '收藏' },
    { key: 'archive', text: n?.isArchived ? '取消归档' : '归档' },
    { key: 'trash', text: '移入回收站', danger: true },
    { key: 'versions', text: '版本历史', hint: '版本历史页随第 5 批（M3.8）落地' },
  ]
})

function onCardContextMenu(ev: MouseEvent, n: NoteListItem): void {
  ev.preventDefault()
  menuUid.value = n.uid
  menuX.value = ev.clientX
  menuY.value = ev.clientY
  menuOpen.value = true
}

function errText(e: unknown, fallback: string): string {
  return e instanceof ApiRequestError ? e.message || fallback : fallback
}

function openPicker(kind: 'move' | 'merge', title: string, options: PickOption[]): void {
  pickerKind.value = kind
  pickerTitle.value = title
  pickerOptions.value = options
  pickerOpen.value = true
}

async function onMenuSelect(key: string): Promise<void> {
  menuOpen.value = false
  const uid = menuUid.value
  if (!uid) return
  const current = items.value.find((x) => x.uid === uid)
  try {
    switch (key) {
      case 'open':
        void router.push({ path: `/note/${uid}` })
        return
      case 'duplicate': {
        const r = await api.post<{ uid: string }>(`/api/notes/${uid}/duplicate`)
        notify('已创建副本')
        // 打开副本而不是停在列表：复制的下一步几乎总是改名 / 改内容。
        if (r?.uid) void router.push({ path: `/note/${r.uid}` })
        else reload()
        return
      }
      case 'merge':
        openPicker(
          'merge',
          '合并至…（源笔记并入目标，源进入回收站）',
          items.value
            .filter((n) => n.uid !== uid)
            .map((n) => ({ key: n.uid, text: n.title || '（无标题）' })),
        )
        return
      case 'move':
        openPicker(
          'move',
          '移动到…',
          folders.value.map((f) => ({ key: String(f.id), text: f.name })),
        )
        return
      case 'pin':
        // 5.2：置顶 / 收藏不带 version（不存在"基于旧版本修改"语义），
        // body 为空即取反。
        await api.put(`/api/notes/${uid}/pin`, {})
        notify(current?.isPinned ? '已取消置顶' : '已置顶')
        reload()
        return
      case 'favorite':
        await api.put(`/api/notes/${uid}/favorite`, {})
        notify(current?.isFavorite ? '已取消收藏' : '已收藏')
        reload()
        return
      case 'archive':
        await api.post('/api/notes/batch', {
          uids: [uid],
          action: current?.isArchived ? 'unarchive' : 'archive',
        })
        notify(current?.isArchived ? '已取消归档' : '已归档')
        reload()
        return
      case 'trash':
        await api.post('/api/notes/batch', { uids: [uid], action: 'trash' })
        notify('已移入回收站')
        reload()
        return
      case 'versions':
        pushToast('版本历史页随第 5 批（M3.8）落地', 'info')
        return
    }
  } catch (e) {
    notify(errText(e, '操作失败'))
  }
}

async function onPick(key: string): Promise<void> {
  const uid = menuUid.value
  if (!uid) return
  try {
    if (pickerKind.value === 'move') {
      await api.put(`/api/notes/${uid}/move`, { folderId: Number(key) })
      notify('已移动')
    } else {
      const src = items.value.find((n) => n.uid === uid)
      const dst = items.value.find((n) => n.uid === key)
      if (!src || !dst) return
      // 5.2：合并两端都带 version —— 任一侧版本落后即 409（3.1）。
      await api.post('/api/notes/merge', {
        sourceUid: src.uid,
        sourceVersion: src.version,
        targetUid: dst.uid,
        targetVersion: dst.version,
      })
      notify('已合并')
    }
    reload()
  } catch (e) {
    notify(errText(e, '操作失败'))
  }
}

/**
 * 4.4.1：左栏选中文件夹 / 标签 → 收窄列表。
 *
 * 同时写 `listContext`（4.10）—— 搜索面板的收窄 chip 默认值取自"当前列表所处的
 * 文件夹 / 标签上下文"。不写的话用户在"工作"文件夹里按 `Ctrl+K`，chip 默认不
 * 收窄，搜索范围就与列表不一致。
 *
 * 传 null 表示回到"全部"（清收窄）。
 */
function setScope(next: { folderId?: number | null; tagId?: number | null }): void {
  scope.value = { folderId: next.folderId ?? null, tagId: next.tagId ?? null }
  setListContext({
    folderId: scope.value.folderId,
    tagId: scope.value.tagId,
    folderName: '',
    tagName: '',
  })
}

/**
 * 4.2 / 4.4.4：≤ 1080px 时左栏退化为抽屉，这是**打开抽屉的入口**。
 *
 * 抽屉此前没有任何入口（AppShell 里 `drawerOpen` 只会被关闭、从未被打开），
 * 于是窄屏下文件夹 / 标签 / 快速访问全部点不到 —— 形态做了、入口没做。
 *
 * 按钮放在本视图标题栏的 flex 流里（而不是由外壳挂一个 absolute 悬浮按钮）：
 * 位置由容器决定，不会盖住内容，也不需要外壳与视图互相泄漏样式。
 * 显隐由纯 CSS 媒体查询控制（≤ 1080px 才出现），不引入 resize 监听。
 */
function openSidebar(): void {
  window.dispatchEvent(new CustomEvent('gnote:open-sidebar'))
}

// ── 4.4.1 中间栏顶部第②行：排序下拉 ────────────────────────────────────
//
// 【第 15 章第二轮审查补录 · M3.1 第 1 批】4.4.1 的中间栏规定顶部**两行**：
// ① 筛选 chip；② 排序下拉（修改时间 / 创建时间 / 标题 + 升降序）。
// 后端 `sort` / `order` 白名单早已就绪（6.2），前端却**完全没有排序入口** ——
// 用户只能按默认（修改时间倒序）看列表，"创建时间""标题"两种排法无处可点。
//
// 取值严格对齐服务端白名单（`services.ParseSort` / `ParseOrder`）：
// sort ∈ {updated, created, title}；order ∈ {desc, asc}（缺省 desc）。
type SortKey = 'updated' | 'created' | 'title'
type SortOrder = 'desc' | 'asc'

const sortKey = ref<SortKey>('updated')
const sortOrder = ref<SortOrder>('desc')

const SORT_LABELS: Record<SortKey, string> = {
  updated: '修改时间',
  created: '创建时间',
  title: '标题',
}

/** 排序改了必须回到第一页：游标是按当前排序键编码的，换键后旧游标无意义。 */
function setSort(k: SortKey): void {
  if (sortKey.value === k) return
  sortKey.value = k
  reload()
}

function toggleOrder(): void {
  sortOrder.value = sortOrder.value === 'desc' ? 'asc' : 'desc'
  reload()
}

/**
 * 【第 15 章审查补录 · M3.1 第 1 批】4.4.1 三栏布局补入后，列表页成为左栏
 * "快速访问"的下游：点"全部笔记 / 收藏 / 归档"要切的是**本页的筛选态**，
 * 而不是跳路由。
 *
 * 只暴露这一个方法（而不是把 `filter` 提上去）：筛选态的所有权仍在列表页，
 * 左栏拿不到可变引用就不会与 chip 互相踩 —— 与 5.16 的客户端状态归属一致。
 */
defineExpose({ setFilter, setScope })
</script>

<template>
  <ConfirmDialog :payload="confirmPayload" @confirm="onConfirmed" @close="onConfirmClosed" />
  <main class="list">
    <header class="list-bar">
      <div class="list-bar-row">
      <!--
        4.4.4：抽屉入口（汉堡）。**只在 ≤ 1080px 出现**（见下方媒体查询）——
        桌面三栏里侧边栏常驻，再放一个打开侧边栏的按钮会让用户以为侧边栏
        是"可以收起来的浮层"，与它常驻的事实矛盾。
      -->
      <button
        class="list-burger"
        type="button"
        aria-label="打开侧边栏"
        title="侧边栏"
        @click="openSidebar"
      >
        <PanelLeft :size="20" />
      </button>
      <!--
        4.10：筛选 chip 与搜索面板顶部的收窄 chip **复用同一个组件**
        （FilterChip），样式 / 交互 / 选中态只有一份。此前是本视图 scoped 的
        `.chip`，搜索面板要用只能抄一份，抄完必然漂移。

        这里的语义是"切换列表口径"，故 `role="tab"`（父级 role="tablist"）；
        搜索面板那两枚是"叠加筛选条件"，用 `aria-pressed`。二者不可混用。
      -->
      <div class="list-chips" role="tablist" aria-label="列表筛选">
        <FilterChip
          v-for="c in CHIPS"
          :key="c.key"
          :text="c.text"
          :on="filter === c.key"
          role="tab"
          @click="setFilter(c.key)"
        />
      </div>

      </div>

      <!--
        4.4.1 中间栏顶部第②行：排序下拉（修改时间 / 创建时间 / 标题 + 升降序）。

        【第二轮审查补录】此前只有第①行（筛选 chip），第②行整行缺失。

        用原生 `<select>` 而不是自绘下拉：这里只有三个选项、没有图标也没有
        分组，自绘要额外处理浮层定位、键盘导航与 aria，收益为零（1.2 复杂度禁令）。
        升降序单独做成按钮——它是对同一字段的正反切换，塞进 select 会变成
        六个冗长选项（"修改时间（新→旧）"…），反而更难选。
      -->
      <div class="list-sort">
        <label class="sort-label" for="list-sort-key">排序</label>
        <select
          id="list-sort-key"
          class="sort-select"
          :value="sortKey"
          @change="setSort(($event.target as HTMLSelectElement).value as SortKey)"
        >
          <option v-for="k in (['updated', 'created', 'title'] as SortKey[])" :key="k" :value="k">
            {{ SORT_LABELS[k] }}
          </option>
        </select>
        <button
          class="sort-dir"
          type="button"
          :aria-label="sortOrder === 'desc' ? '当前降序，点击切升序' : '当前升序，点击切降序'"
          :title="sortOrder === 'desc' ? '降序（点击切升序）' : '升序（点击切降序）'"
          @click="toggleOrder"
        >
          {{ sortOrder === 'desc' ? '↓ 降序' : '↑ 升序' }}
        </button>
      </div>

      <div class="list-bar-row">
      <!-- 4.3.2：切换入口在中间栏右上角。 -->
      <div class="list-modes">
        <button
          class="mode"
          :class="{ 'mode-on': viewMode === 'card' }"
          type="button"
          aria-label="卡片视图"
          @click="setMode('card')"
        >
          卡片
        </button>
        <button
          class="mode"
          :class="{ 'mode-on': viewMode === 'list' }"
          type="button"
          aria-label="列表视图"
          @click="setMode('list')"
        >
          列表
        </button>
        <button
          class="mode"
          :class="{ 'mode-on': viewMode === 'compact' }"
          type="button"
          aria-label="紧凑视图"
          @click="setMode('compact')"
        >
          紧凑
        </button>
        <!-- 4.3.2 多选入口：必须常驻可见（见下方 selectbar 的修正说明）。 -->
        <button
          class="list-btn"
          type="button"
          :aria-pressed="selectMode"
          @click="selectMode = !selectMode"
        >
          {{ selectMode ? '退出选择' : '选择' }}
        </button>
      </div>
      </div>
    </header>

    <!--
      4.12 加载遮罩：批量操作期间盖一层**局部**遮罩。

      【第四轮代码审查补录】此前只把按钮置灰（`acting`），没有任何"正在处理"
      的视觉信号 —— 批量移动 200 条时界面完全静止，用户会以为点击没生效而连点
      （按钮虽已 disabled，但"没反应"的观感是一样的）。4.12 明列"加载遮罩"
      用于"保存、批量操作、导入提交"，且要求**局部遮罩优先**。

      为什么盖在列表上而不是全屏：批量操作的作用范围就是这张列表，全屏遮罩
      会把左栏与标题一起盖住，用户连自己在哪个筛选下都看不见。
    -->
    <div v-if="acting" class="list-mask" role="status" aria-live="polite">
      <span class="list-mask-text">正在处理 {{ selectedCount }} 篇…</span>
    </div>

    <!--
      【审查修正 M3.2-R30】"选择"按钮原本放在 `.list-selectbar` **内部**，
      而该容器的默认样式是 `display: none`，只有进入多选模式（selectMode=true）
      才显示 —— 于是"选择"按钮自己也是隐藏的，用户永远点不到它，也就永远
      进不了多选模式（实测："手动9 右上角有选择、移动，我没看到"）。
      这是个死锁：显示 selectbar 的前提是 selectMode，而 selectMode 只能靠
      selectbar 里的按钮切换。
      修复：把"选择 / 退出选择"移到 header（始终可见），selectbar 只承载
      进入多选**之后**才需要的操作项。
    -->
    <div class="list-selectbar" :class="{ 'list-selectbar-on': selectMode }">
      <template v-if="selectMode">
        <span class="list-count">已选 {{ selectedCount }}</span>
        <button class="list-btn" type="button" @click="selectAll">全选</button>

        <!--
          4.3.2：批量移动 / 加标签 / 归档 / 删除四项。

          【审查修正 M3.2-R32】移动 / 加标签原本整块包在 `v-if="folders.length > 0"`
          里 —— 一旦后端返回空（新建库里没有额外文件夹是完全正常的），
          **"移动"按钮会整个消失**，用户连入口都看不到，只会以为功能没做。
          改为：按钮常驻，目标为空时置灰并显示原因（"暂无文件夹"）。
          控件不可用时**给出理由**，比让它凭空消失好得多。

          另外给下拉加了可见的文字标签（"移动到" / "标签"）。修复前只有一个
          光秃秃的 <select>，紧挨着"移动"按钮，用户实测没意识到那是选目标的
          地方（"点了也没有弹出来要移动到哪里"）。
        -->
        <div class="list-field">
          <span class="list-field-label">移动到</span>
          <select
            v-if="folders.length > 0"
            v-model="moveTarget"
            class="list-select"
            aria-label="批量移动目标文件夹"
          >
            <option v-for="f in folders" :key="f.id" :value="f.id">{{ f.name }}</option>
          </select>
          <span v-else class="list-hint">暂无文件夹</span>
          <button
            class="list-btn"
            type="button"
            :disabled="acting || folders.length === 0 || moveTarget === null"
            @click="batch('move', { folderId: moveTarget })"
          >
            移动
          </button>
        </div>

        <div class="list-field">
          <span class="list-field-label">标签</span>
          <select
            v-if="tags.length > 0"
            v-model="tagTarget"
            class="list-select"
            aria-label="批量加标签目标"
          >
            <option v-for="t in tags" :key="t.id" :value="t.id">{{ t.name }}</option>
          </select>
          <span v-else class="list-hint">暂无标签</span>
          <button
            class="list-btn"
            type="button"
            :disabled="acting || tags.length === 0 || tagTarget === null"
            @click="batch('addTag', { tagId: tagTarget })"
          >
            加标签
          </button>
        </div>

        <button class="list-btn" type="button" :disabled="acting" @click="batch('archive')">
          归档
        </button>
        <button
          class="list-btn list-btn-danger"
          type="button"
          :disabled="acting"
          @click="batch('trash')"
        >
          删除
        </button>
      </template>
    </div>

    <p v-if="noticeText" class="list-notice" role="status" aria-live="polite">{{ noticeText }}</p>
    <p v-if="errorText" class="list-error" role="status" aria-live="polite">{{ errorText }}</p>

    <!-- overscroll-behavior-y: contain —— 4.3.2：否则下拉会触发浏览器原生刷新。 -->
    <div ref="listEl" class="list-body">
      <!--
        4.12：首屏骨架屏（复用卡片轮廓），只在这一屏还没有任何卡片时出现。

        【审查修正 M3.2-R33】骨架屏必须与真实卡片**同构**：加 `card-${mode}` 让
        它继承当前视图模式的排布（列表 / 紧凑是横排一行，卡片是竖排），紧凑态
        同样不渲染摘要线。修复前骨架屏一律是竖排三条线，而列表 / 紧凑的真实卡片
        是横排 —— 数据返回瞬间整块区域从"三行竖条"重排成"一行"，实测表现为
        "屏闪 + 抖动"。骨架屏的意义是**占位**，占位形状不像，切换就不会平顺。
      -->
      <template v-if="showSkeleton">
        <div
          v-for="i in SKELETON_COUNT"
          :key="`sk-${i}`"
          class="card card-skeleton"
          :class="`card-${effectiveMode}`"
          aria-hidden="true"
        >
          <div class="sk-line sk-title"></div>
          <div v-if="effectiveMode !== 'compact'" class="sk-line sk-excerpt"></div>
          <div class="sk-line sk-meta"></div>
        </div>
      </template>

      <NoteCard
        v-for="n in items"
        :key="n.uid"
        :note="n"
        :mode="effectiveMode"
        :selectable="selectMode"
        :selected="selected.has(n.uid)"
        @toggle-select="toggleSelect"
        @multi-select="onMultiSelect"
        @contextmenu="onCardContextMenu($event, n)"
      />

      <WelcomeGuide v-if="showWelcome" />
      <!--
        4.12 全局规范：空状态「一律包含：一句说明 + 一个主操作按钮 +（可选）一句提示」。
        筛选无结果此前只有一行文字，缺主操作按钮 —— 4.10 的文案"试试清空筛选"
        本身就把主操作指向了"清空筛选"，这里把它做成可点击的按钮而非只写在文案里。
      -->
      <div v-else-if="emptyText" class="list-empty">
        <p class="list-empty-text">{{ emptyText }}</p>
        <!--
          5.13：空文件夹 / 空标签 → "创建笔记"；筛选无结果 → "清空筛选"。
          两种空态的主操作**不同**，不能只给一个按钮：收窄态下 filter 本就是
          ALL，"清空筛选"点了没反应。
        -->
        <button
          v-if="isScoped"
          class="list-empty-btn"
          type="button"
          @click="createNoteInScope"
        >
          创建笔记
        </button>
        <button v-else class="list-empty-btn" type="button" @click="setFilter(ListFilter.ALL)">
          清空筛选
        </button>
      </div>

      <div ref="sentinelEl" class="list-sentinel" aria-hidden="true"></div>
      <!--
        骨架屏与"加载中…"**互斥**：两者同时出现时，数据回来后下方会凭空少一行
        文字，整块内容往上跳一次（实测"抖动"的一个来源）。
        骨架屏已经承担了"正在加载"的表达，此时再叠一行文字是重复且有害的。
      -->
      <p v-if="loading && !showSkeleton" class="list-loading">加载中…</p>
      <!-- 4.10：只有**真的撞上 2000 上限**才提示用搜索。 -->
      <!-- 仅"到底了"时不提示——否则笔记不足 2000 条也会看到指向不存在结果的文案。 -->
      <p v-if="atCap" class="list-cap">已加载 {{ items.length }} 条，更多结果请使用搜索</p>
    </div>

    <!--
      4.4.3.1 右键菜单与目标选择：二者都挂在列表页根下，不进卡片。
      菜单是 fixed 定位（不受列表滚动影响），但它的**状态**属于列表页 ——
      卡片只上报"被右键了"，不知道有哪些操作。
    -->
    <ContextMenu
      :open="menuOpen"
      :x="menuX"
      :y="menuY"
      :items="menuItems"
      @select="onMenuSelect"
      @close="menuOpen = false"
    />
    <PickerDialog
      :open="pickerOpen"
      :title="pickerTitle"
      :options="pickerOptions"
      @pick="onPick"
      @close="pickerOpen = false"
    />
  </main>
</template>

<style scoped>
.list {
  display: flex;
  flex-direction: column;
  height: 100%;
  min-height: 0;
  /* 4.12：局部加载遮罩用 absolute 定位，需要本容器作为包含块。 */
  position: relative;
}

/**
 * 4.4.1：中间栏顶部是**两行** —— ① 筛选 chip；② 排序下拉。
 *
 * 【第二轮审查补录】此前是单行 flex，第②行无处安放。改为两行后，
 * 第一行维持"chip 靠左、视图切换靠右"（4.3.2：切换入口在右上角），
 * 第二行放排序。
 */
/*
 * 4.12：批量操作的局部加载遮罩。
 *
 * 用半透明底 + 居中文字，不做旋转指示器 —— 批量操作通常在 1 s 内完成，
 * 转圈还没转满一圈就消失了，反而像闪了一下。
 */
.list-mask {
  position: absolute;
  inset: 0;
  z-index: var(--z-sticky, 10);
  display: flex;
  align-items: center;
  justify-content: center;
  background: color-mix(in srgb, var(--c-bg) 60%, transparent);
  backdrop-filter: blur(1px);
}
.list-mask-text {
  padding: 8px 16px;
  /* 4.6 字号阶梯无 13px 档，取相邻的 14px。 */
  font-size: var(--fs-14);
  color: var(--c-text);
  background: var(--c-surface);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-lg, 12px);
  box-shadow: var(--shadow-2);
}

/*
 * 【响应式修正】抽屉入口按钮：桌面（> 1080px）侧边栏常驻，按钮隐藏。
 *
 * 用 `display: none` 而不是 `v-if` + JS 断点：显隐是**纯表现**的事，交给
 * CSS 就不需要把"当前视口宽度"搬进 JS —— 搬进去就必须监听 resize，而
 * resize 回调里读 `offsetWidth` 会强制同步布局，拖动窗口时每帧都触发一次。
 */
.list-burger {
  display: none;
  align-items: center;
  justify-content: center;
  flex: 0 0 auto;
  width: 28px;
  height: 28px;
  border: 1px solid transparent;
  background: transparent;
  color: var(--c-muted);
  border-radius: var(--radius-sm);
  cursor: pointer;
  padding: 0;
}
.list-burger:hover {
  color: var(--c-text);
  border-color: var(--c-border);
}
@media (max-width: 1080px) {
  .list-burger {
    display: inline-flex;
  }
}

/*
 * 【布局修正】中间栏的左右内边距 **12px → 16px**。
 *
 * 12px 在 320px 的窄栏里贴着两侧 1px 竖线，卡片与边框几乎相接，视觉上就像
 * "内容没有内边距" —— 用户报的"第二列内容左边贴边"有一半来自这里
 * （另一半是折叠按钮悬在中间列上方，把原本 12px 的内边距遮掉了）。
 * 侧向留白与行高同属阅读体感的组成部分：贴边的卡片会让竖线看起来是卡片的
 * 一部分。16px 与编辑器正文的 32px 形成"窄容器小边距、宽容器大边距"的梯度。
 */
.list-bar {
  display: flex;
  flex-direction: column;
  gap: var(--sp-2);
  padding: var(--sp-3) var(--sp-4);
  border-bottom: 1px solid var(--c-border);
}

.list-bar-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--sp-3);
}

/*
 * 筛选 chip 组：**允许换行**，且允许收缩到内容宽以下。
 *
 * 中间栏在 ≤ 1080px 时是 280px（4.4.1 的可调范围下限），减掉两侧 16px 内边距
 * 只剩 248px；而"汉堡 28 + 四枚 chip + 间距"需要 280px。chip 自身
 * `white-space: nowrap`（chip 文字不该折行），所以只能让**这一组**换行 ——
 * 不换行的那一版会把 `.list-bar-row` 撑到 280px，进而把 `.list` / `.shell-mid`
 * 一起撑破（实测 296 > 279），多出来的 17px 被外壳的 `overflow: hidden` 裁掉，
 * 表现就是"排序下拉少一截 / 右侧被切"。
 *
 * `min-width: 0` 同样必需：flex item 的自动最小尺寸是 min-content，不给 0
 * 时这一组拒绝收缩，`flex-wrap` 根本没有发挥机会。
 */
.list-chips,
.list-modes,
.list-sort {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  flex-wrap: wrap;
  min-width: 0;
}

/* 4.4.1 第②行：排序下拉 + 升降序切换。 */
.sort-label {
  font-size: var(--fs-12);
  color: var(--c-muted);
}
.sort-select {
  padding: var(--sp-1) var(--sp-2);
  font-size: var(--fs-12);
  color: var(--c-text);
  background: var(--c-surface);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
  min-height: 28px;
}
.sort-dir {
  padding: var(--sp-1) var(--sp-2);
  font-size: var(--fs-12);
  color: var(--c-muted);
  background: var(--c-surface);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
  min-height: 28px;
  cursor: pointer;
}
.sort-dir:hover {
  color: var(--c-text);
  border-color: var(--c-accent);
}

/*
 * `.chip` / `.chip-on` **已从本视图删除**，改由 `components/FilterChip.vue`
 * 承载（4.10：搜索面板与列表筛选器复用同一套）。
 *
 * 为什么不留一份"兜底"：Vue 的 scoped 样式会把父级作用域属性打到子组件
 * **根节点**上，于是这里留下的 `.chip` 会照样命中 FilterChip —— 两处样式
 * 同时生效、特异性相同，胜负取决于编译顺序，改一个地方等于掷骰子。
 * `.mode`（视图切换）与 chip 只是碰巧长得像，语义不同，故保留在这里。
 */
.mode {
  padding: var(--sp-1) var(--sp-3);
  font-size: var(--fs-14);
  color: var(--c-muted);
  background: var(--c-surface);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-lg);
}

.mode-on {
  color: var(--c-text);
  border-color: var(--c-accent);
}

.list-selectbar {
  display: none;
  gap: var(--sp-2);
  align-items: center;
  /* 侧向与 .list-bar / .list-body 同一梯度（16px）。 */
  padding: var(--sp-2) var(--sp-4);
  font-size: var(--fs-14);
}

.list-selectbar-on {
  display: flex;
}

.list-count {
  color: var(--c-muted);
}

.list-btn {
  padding: var(--sp-1) var(--sp-3);
  font-size: var(--fs-14);
  color: var(--c-text);
  background: var(--c-surface);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
}

.list-btn:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}

.list-btn-danger {
  color: var(--c-danger);
  border-color: var(--c-danger);
}

/*
 * R32：批量操作的目标选择区。
 * .list-field 让"标签 + 下拉 + 按钮"成为一个视觉整体，避免下拉孤零零地
 * 夹在两个按钮之间被当成装饰。
 */
.list-field {
  display: flex;
  align-items: center;
  gap: var(--sp-1);
}

.list-field-label {
  color: var(--c-muted);
  font-size: var(--fs-12);
  white-space: nowrap;
}

/* 目标为空时说明原因，而不是让控件凭空消失。 */
.list-hint {
  padding: var(--sp-1) var(--sp-2);
  font-size: var(--fs-12);
  color: var(--c-muted);
  background: var(--c-surface);
  border: 1px dashed var(--c-border);
  border-radius: var(--radius-sm);
  white-space: nowrap;
}

/* 成功反馈：与错误同等重要（R32），不能只做错误不做成功。 */
.list-notice {
  margin: 0;
  padding: var(--sp-2) var(--sp-3);
  font-size: var(--fs-12);
  color: var(--c-accent);
  background: var(--c-surface);
  border-bottom: 1px solid var(--c-border);
}

.list-select {
  max-width: 140px;
  padding: var(--sp-1);
  font-size: var(--fs-14);
  color: var(--c-text);
  background: var(--c-surface);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
}

.list-body {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  overscroll-behavior-y: contain;
  display: flex;
  flex-direction: column;
  gap: var(--sp-3);
  /* 与 .list-bar 同一梯度：侧向 16px（见 .list-bar 处说明）。 */
  padding: var(--sp-3) var(--sp-4);
}

/*
 * 【审查修正 M3.2-R28】列表项**禁止收缩**。
 *
 * 实测现象："笔记多了以后，卡片内边距下边贴底，甚至被底边截断"。
 *
 * 根因：`.list-body` 是 flex column 容器，子项默认 `flex-shrink: 1`；而
 * `.card` 带 `overflow: hidden`，按 CSS 规范 `overflow != visible` 的元素其
 * 自动最小尺寸（automatic minimum size）解析为 **0**，于是卡片可以被压缩到
 * 任意矮 —— 内容被 `overflow: hidden` 裁掉。笔记少时不触发（没超出容器高度），
 * 笔记多了超出后才出现，这也解释了"仅笔记多时出现"。
 *
 * 修复：显式 `flex: 0 0 auto`。
 */
.list-body > * {
  flex: 0 0 auto;
}

.list-error {
  margin: 0;
  padding: var(--sp-2) var(--sp-3);
  font-size: var(--fs-14);
  color: var(--c-danger);
}

.list-empty,
.list-loading,
.list-cap {
  margin: 0;
  padding: var(--sp-4);
  font-size: var(--fs-14);
  color: var(--c-muted);
  text-align: center;
}

.list-empty-text {
  margin: 0 0 var(--sp-3);
}

.list-empty-btn {
  padding: var(--sp-2) var(--sp-4);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--c-text);
  font-size: var(--fs-14);
  cursor: pointer;
}

.list-sentinel {
  height: 1px;
}

/*
 * 4.12 骨架屏：复用卡片轮廓，禁止首屏空白。
 *
 * 三条要点（实测"屏闪 / 抖动 / 黑影"逐条对应）：
 *
 * ① **黑影**：填充色不能复用 `--c-border`。border 色是为 1px 描边调的，拿来
 *    作大面积填充块明显偏重，脉动时整片区域像影子在闪。改用专用 `--c-skeleton`
 *    （只比背景略深）。同理，渐变两端**不能写 `transparent`** —— 它在渐变里
 *    等于 `rgba(0,0,0,0)`，与浅色高光插值时中段会经过"黑色透明"而发暗，
 *    这是 CSS 渐变的经典陷阱。这里两端直接用 `--c-skeleton` 自身，无透明插值。
 *
 * ② **屏闪**：用 shimmer（高光横向扫过）而不是整块 opacity 脉动。脉动是
 *    "整片一起亮灭"，对比强烈；shimmer 任一小块始终只有一条窄高光经过，
 *    其余部分恒定不动，视觉上平顺得多（这也是 Ant Design / Material 的做法）。
 *
 * ③ **抖动**：骨架屏必须与真实卡片**同构且等高**。同构由模板加 `card-${mode}`
 *    保证；等高由下面的 min-height 保证。占位形状不像、高度不接近，数据返回
 *    瞬间就会整体重排 —— 骨架屏的意义是占位，占位不像就失去了平顺切换的前提。
 */
.card-skeleton {
  gap: var(--sp-2);
  padding: var(--sp-3);
}

/* 高度贴近真实卡片：卡片态含两行摘要，列表 / 紧凑是单行。 */
.card-skeleton.card-card {
  min-height: 124px;
}

.card-skeleton.card-list {
  min-height: 44px;
}

.card-skeleton.card-compact {
  min-height: 36px;
}

.sk-line {
  height: 12px;
  border-radius: var(--radius-sm);
  background-color: var(--c-skeleton);
  background-image: linear-gradient(
    90deg,
    var(--c-skeleton) 0%,
    var(--c-skeleton-hi) 50%,
    var(--c-skeleton) 100%
  );
  background-repeat: no-repeat;
  background-size: 400% 100%;
  animation: sk-shimmer 1.4s ease-in-out infinite;
}

/* 竖排（卡片态）：标题 / 摘要 / 元信息各占一行。 */
.card-skeleton.card-card .sk-title {
  width: 45%;
  height: 16px;
}

.card-skeleton.card-card .sk-excerpt {
  width: 90%;
  /* 模拟两行摘要，让占位高度贴近真实卡片。 */
  height: 40px;
}

.card-skeleton.card-card .sk-meta {
  width: 30%;
}

/* 横排（列表 / 紧凑态）：三段挤在一行，与真实卡片一致。
   宽度必须改由 flex 分配 —— 竖排那套百分比在横排下会互相挤压换行。 */
.card-skeleton.card-list .sk-title,
.card-skeleton.card-compact .sk-title {
  flex: 0 1 30%;
  width: auto;
  height: 14px;
}

.card-skeleton.card-list .sk-excerpt {
  flex: 1 1 auto;
  width: auto;
  height: 14px;
}

.card-skeleton.card-compact .sk-excerpt {
  display: none;
}

.card-skeleton.card-list .sk-meta,
.card-skeleton.card-compact .sk-meta {
  flex: 0 0 22%;
  width: auto;
  height: 14px;
}

@keyframes sk-shimmer {
  0% {
    background-position: 100% 50%;
  }
  100% {
    background-position: 0 50%;
  }
}

@media (prefers-reduced-motion: reduce) {
  .sk-line {
    animation: none;
  }
}
</style>
