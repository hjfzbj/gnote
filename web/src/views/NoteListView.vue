<script setup lang="ts">
// 4.3.2 笔记列表视图 + 4.10 的列表框架。
//
// 本批范围（15.4 第 2 批 = M3.2 + M3.4）：列表与筛选（4.3.2 / 4.10 / 5.2.1）。
// 编辑器、搜索面板、五个视图、回收站视图分属第 3–5 批，不在此实现。
//
// 三处容易写错、且写错了不会报错的地方，已在下方各常量处注明理由。

import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { ChevronRight, Ellipsis, ListChecks, PanelLeft, Plus, SquareCheckBig } from '@lucide/vue'
import { api, ApiRequestError } from '../api/client'
import { noteTitlePatch } from '../state/noteTitle'
import { ListFilter, ListViewMode, type NoteListItem } from '@shared/types'
import NoteCard from '../components/NoteCard.vue'
import ConfirmDialog from '../components/ConfirmDialog.vue'
import WelcomeGuide from '../components/WelcomeGuide.vue'
import ContextMenu from '../components/ContextMenu.vue'
import PickerDialog from '../components/PickerDialog.vue'
import { pushToast } from '../ui/toast'
import * as outbox from '../sync/outbox'
import { clearListContext, setListContext } from '../state/listContext'

/** 4.10 / 9.5：无限滚动到 2000 条停止加载并提示使用搜索。 */
const MAX_ITEMS = 2000
/** 5.2 批量接口上限；4.3.2 要求达到上限时"全选"自动截断并提示。 */
const MAX_SELECT = 200
/**
 * 【M3 第 4 批 · UI 修复】窄容器自动降级的阈值：**420 → 300px**。
 *
 * 原值 420 与 4.4.1 的中间栏宽度（320px，≤1080px 时 280px）直接冲突：
 * 中间栏**永远是窄容器**，于是降级**恒成立**，用户无论选"卡片"还是"列表"，
 * 渲染出来的都是同一个降级态 —— 这就是"卡片和列表样式完全一致"的根因。
 * 它不是样式写错，而是这条规则让两个偏好值永远落不到自己的分支上。
 *
 * 【二次修正】真正的判据是**列表容器（`.list-body`）的内容宽**，不是中间栏宽度：
 * 容器宽 = 中间栏宽 − 左右各 16px 内边距 = 中间栏宽 − 32px。
 *   桌面（≥ 1081px）中间栏 320px → 容器 **288px**
 *   平板（840–1080px）中间栏 280px → 容器 **248px**
 * 上一轮取 300 仍然**大于 288**，于是桌面上降级依旧恒成立 —— 卡片视图还是显示不出来
 * （同一个 bug 没修干净）。阈值必须低于**最窄那一档的容器宽 248px**。
 *
 * 取 **220**：两档都不降级，用户偏好真正生效；它只作为兜底保留 —— 若将来中间栏
 * 允许调到 280px 以下，容器窄于 220px 时卡片（竖排三行 + 封面横幅）确实放不下，
 * 此时自动降为列表是合理的响应式行为。
 */
const NARROW_PX = 220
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
/**
 * 【M3 第 4 批 · UI 修复】`tagName` 是标签节点的**完整名**（如 `工作/会议`）。
 *
 * 为什么除 `tagId` 之外还要带名字：层级标签的父节点可以是**虚拟节点** —— 用户
 * 只建了 `工作/会议` 这一个标签时，父节点 `工作` 在 `tags` 表里**没有对应行**，
 * 也就没有 id。若只用 id 表达收窄，虚拟父节点就点不动，而它恰恰是"按标签归类"
 * 最主要的入口（5.15.2：筛选某父标签时按前缀命中整棵子树）。
 */
const scope = ref<{ folderId: number | null; tagId: number | null; tagName: string }>({
  folderId: null,
  tagId: null,
  tagName: '',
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

/**
 * 【M3 第 4 批 · UI 修复】中间栏顶部**不再放与左栏重复的筛选 chip**。
 *
 * 原顶部四枚（全部 / 收藏 / 置顶 / 归档）与 4.4.1 左栏"快速访问"六项里的
 * 全部笔记 / 收藏 / 归档**逐项重复**：同一组导航在屏幕上出现两次，
 * 用户改了一处另一处不跟着变，会直接被判成"筛选失效"。
 *
 * 行业口径（Bear / Obsidian / Apple Notes / Notion 一致）：**导航归左栏，
 * 列表顶部只负责"当前结果怎么排、怎么看"**。故 chip 整排删除，改为显示
 * **当前视图名**（由左栏的导航决定），筛选的唯一入口回到左栏。
 */
const VIEW_TITLES: Record<string, string> = {
  all: '全部笔记',
  favorite: '收藏',
  pinned: '置顶',
  archived: '归档',
}

/** 当前视图名：让"我在看哪个筛选"始终可见（chip 删掉后不能变成无从判断）。 */
const viewTitle = computed(() => {
  if (scope.value.folderId !== null) return scopeFolderName.value || '文件夹'
  if (scope.value.tagId !== null) return scopeTagName.value || '标签'
  return VIEW_TITLES[filter.value] ?? '全部笔记'
})
/** 左栏收窄时给出的具体名字（由 AppShell 的 setScope 一并写入）。 */
const scopeFolderName = ref('')
const scopeTagName = ref('')

/** 新建中：防止连点建出两篇空笔记（POST 不是幂等的）。 */
const creating = ref(false)

/**
 * 新建按钮的悬浮提示要**说清建在哪** —— 同样一个"新建"，在"工作"文件夹里
 * 和在"全部笔记"里结果不同，不说明的话用户只能靠建完再看它出现在哪。
 */
const newBtnHint = computed(() => {
  if (scope.value.folderId !== null) return `在「${scopeFolderName.value || '该文件夹'}」下新建笔记`
  if (scope.value.tagId !== null) return `新建笔记并打上「${scopeTagName.value || '该标签'}」标签`
  if (filter.value === ListFilter.ARCHIVED) return '新建笔记（不归档，出现在「全部笔记」里）'
  if (filter.value === ListFilter.FAVORITE) return '新建笔记（出现在「全部笔记」里）'
  return '新建笔记'
})

/**
 * 【M3 第 4 批 · UI 修复】**当前打开的笔记**在列表里要高亮。
 *
 * 这是三栏笔记器的通用约定（Bear / Apple Notes / Joplin / Obsidian 都有）：
 * 中间栏与右侧编辑区是**同一份数据**的两个视图，若列表里看不出"正在看哪一篇"，
 * 用户在列表与正文之间来回时必须靠标题文字去比对。
 *
 * 只读路由，不订阅 —— 列表只需要"当前 uid"这一个值，且它变化时必须重渲染
 * （Vue Router 的 `route.params` 本身就是响应式的，computed 会自动追踪）。
 *
 * 【修复】`useRoute()` 返回的是**响应式路由对象本身**（inject 得到的
 * shallowReactive(reactiveRoute)），**不是 ref** —— 写 `route.value.path` 会读
 * undefined 抛 TypeError，整个 NoteListView 渲染崩塌，中栏只剩一个注释占位
 * （`<!---->`）：卡片全消失但侧边栏与右侧正常，控制台只有一条 Vue 记录的
 * console.error。正确写法就是 `route.path`（与 AppShell 的 editorOpen 一致）。
 */
const currentUid = computed(() => {
  const p = route.path
  return p.startsWith('/note/') ? p.slice('/note/'.length) : ''
})

/**
 * 4.3.2 的**两档**展示密度：卡片 / 列表（紧凑并入列表，见下方说明）。
 *
 * 【M3 第 4 批 · UI 修复】紧凑档删除：它与列表的差异只在字号与行高，
 * 在 320px 的中间栏里用户看不出区别，却要为此多一个按钮、多一个偏好值。
 * 已存的 `preferences.list_view_mode = 'compact'` **不报错、按列表渲染**
 * （见下方 normalizeMode）—— 直接把枚举值删掉会让老用户的偏好变成非法值。
 */
type Density = 'card' | 'list'

/** 老值 `compact` → `list`：偏好是跨设备同步的单值，不能因为改名而失效。 */
function normalizeMode(m: unknown): Density {
  return m === 'card' ? 'card' : 'list'
}

const effectiveMode = computed<Density>(() =>
  narrow.value ? 'list' : normalizeMode(viewMode.value),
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
  // 有名字一律走 `tagPrefix`（命中整棵子树，含虚拟父节点）；
  // 只有 id 没有名字时（如老代码路径）才退回精确 tagId。
  if (scope.value.tagName !== '') p.set('tagPrefix', scope.value.tagName)
  else if (scope.value.tagId !== null) p.set('tagId', String(scope.value.tagId))
  if (cursor.value) p.set('cursor', cursor.value)
  return `/api/notes?${p.toString()}`
}

/**
 * 【第九轮 · 刷新不闪骨架屏】
 *
 * `reload()` 原来做的是 `items = []` + `loadedOnce = false` —— 于是每次切筛选
 * （左栏点"全部笔记/收藏/归档"）或新建笔记后，列表里先出现 5 个**脉冲骨架块**，
 * 再被真实卡片替换。深色主题下那是一整片会呼吸的深灰块，用户描述为
 * "严重的黑影 + 抖动"。
 *
 * 行业做法是 **stale-while-revalidate**：旧内容先留着（它最多存在 100ms），
 * 新结果回来了再原子替换。视觉上只有内容更新，没有任何中间态。
 *
 * `refreshing` 只驱动一条 2px 的顶部进度条（绝对定位，不占布局）；
 * `querySeq` 是竞态守卫：连续切换筛选时，先发的请求晚回来会被丢弃，
 * 否则列表会停在"上一次筛选"的结果上。
 */
const refreshing = ref(false)
let querySeq = 0

async function loadMore(reset = false): Promise<void> {
  /*
   * `reset`（重新查询）**不能被 `loading` 挡掉**。
   *
   * 原写法 `if (loading) return` 在"快速连点两个筛选"时会出事：第一个请求
   * 还在飞，第二次 reload 直接 return —— 而它已经把 `querySeq` 递增过，
   * 在飞的旧响应回来时被判定过期丢弃，于是**谁也没写 items，列表永远空着**。
   * （实测：点"收藏"→ 立刻点"全部笔记"，列表停在 0 条。）
   *
   * 重新查询走"新请求覆盖旧请求"，由 `querySeq` 决定谁说了算；
   * 只有**追加**（滚动加载）才需要 `loading` 互斥。
   */
  if (!reset && (loading.value || reachedEnd.value)) return
  const seq = querySeq
  loading.value = true
  errorText.value = ''
  try {
    // 列表走 getList：cursor 是 data 的兄弟字段，用 api.get 会把它丢掉。
    const res = await api.getList<NoteListItem[]>(query())
    // 已经有更新的查询发出 → 这份结果作废（否则会覆盖新筛选的内容）。
    if (seq !== querySeq) return
    const batch = res.data ?? []
    if (reset) items.value = batch
    else items.value.push(...batch)
    cursor.value = res.cursor ?? null

    // 4.10：到 2000 条停止加载。
    if (items.value.length >= MAX_ITEMS) {
      atCap.value = true
      reachedEnd.value = true
    }
    // 没有下一页游标也停止（否则会一直用同一个游标重复拉同一页）。
    if (!cursor.value) reachedEnd.value = true
  } catch (e) {
    if (seq === querySeq) {
      errorText.value = e instanceof ApiRequestError ? e.message || '加载失败' : '加载失败'
    }
  } finally {
    if (seq === querySeq) {
      loading.value = false
      refreshing.value = false
      // 失败也要置 true：否则会永远停在骨架屏，连错误提示都看不到。
      loadedOnce.value = true
    }
  }
}

/**
 * 通知左栏"数据变了"：文件夹 / 标签的 noteCount 由后端现算，而侧栏只在挂载时
 * 拉一次。本页的每一次 reload 都对应一次数据变更（新建 / 批量 / 删除 / 打标）
 * 或一次筛选切换，顺手广播一次，比在每个调用点各写一行更不容易漏。
 * 侧栏那边有 120ms 合并，不会把接口打成串。
 */
function notifyNotesChanged(): void {
  window.dispatchEvent(new CustomEvent('gnote:notes-changed'))
}

function reload(): void {
  querySeq += 1
  cursor.value = null
  reachedEnd.value = false
  atCap.value = false
  selected.value = new Set()
  refreshing.value = true
  notifyNotesChanged()
  void loadMore(true)
}

watch(filter, reload)
watch(scope, reload, { deep: true })

function setFilter(f: ListFilter): void {
  if (filter.value === f) return
  filter.value = f
}

function setMode(m: Density): void {
  viewMode.value = m
  // 展示密度是跨设备偏好（5.16），改完立刻落库；失败不影响本次渲染。
  void api.put('/api/preferences', { list_view_mode: m }).catch(() => {})
}

// ── 【M3 第 4 批 · UI 修复】中间栏顶部的「⋯」菜单 ─────────────────────────
//
// 原顶部把 chip、排序下拉、三个视图按钮、"选择"平铺成**两行还带换行**，
// 在 320px 的中间栏里必然挤爆（chip 组被迫 flex-wrap，把标题栏撑成三行）。
//
// 改法（与 Bear / Apple Notes / Notion 同一口径）：**高频的一个不留、低频的收进菜单**。
// 顶部只留三样：当前视图名（告知"我在哪"）、"选择"（批量操作的唯一入口）、
// "⋯"（排序 + 展示方式两级菜单）。菜单项**当前项打勾** —— 触发器是纯文字时，
// 没有勾选标记用户无法判断当前处于哪一项。
type SortOption = { key: SortKey; order: SortOrder; text: string }

const SORT_OPTIONS: SortOption[] = [
  { key: 'updated', order: 'desc', text: '修改时间（新→旧）' },
  { key: 'updated', order: 'asc', text: '修改时间（旧→新）' },
  { key: 'created', order: 'desc', text: '创建时间（新→旧）' },
  { key: 'created', order: 'asc', text: '创建时间（旧→新）' },
  { key: 'title', order: 'asc', text: '标题（A→Z）' },
  { key: 'title', order: 'desc', text: '标题（Z→A）' },
]

const VIEW_OPTIONS: { key: Density; text: string }[] = [
  { key: 'card', text: '卡片' },
  { key: 'list', text: '列表' },
]

/** 菜单整体开关。 */
const barMenuOpen = ref(false)
/** 二级面板：null = 只显示一级；'sort' / 'view' = 展开对应子菜单。 */
const barSub = ref<'sort' | 'view' | null>(null)
/** 「⋯」触发器，用于给 Teleport 出去的菜单算位置。 */
const menuBtnEl = ref<HTMLElement | null>(null)
/** 菜单的 fixed 定位坐标（Teleport 到 body 后必须自己算，见模板处说明）。 */
const menuPos = ref({ top: 0, right: 0 })

/**
 * 子菜单是否改为**向左展开**。
 *
 * 级联菜单的行业标准（macOS / Windows 原生菜单、VS Code、Notion）是：
 * 默认向**右**展开，右侧空间不足时翻到左侧。`menuPos.right` 正是"菜单右缘到
 * 视口右缘的距离"，即右侧可用空间 —— 小于子菜单宽度就必须翻，否则子菜单会
 * 被视口裁掉一半（被裁掉的菜单项点不到，等于没有）。
 */
const SUBMENU_MIN_PX = 200
const submenuFlip = computed(() => menuPos.value.right < SUBMENU_MIN_PX)

function toggleBarMenu(): void {
  if (!barMenuOpen.value) {
    /*
     * 【菜单可见性修复】菜单原本是 `.list-menu-wrap` 内的绝对定位元素，而它的
     * 祖先 `.list-bar-row` 带 `overflow: hidden`（用于防止换行撑破标题栏）——
     * 菜单被**裁到标题栏那一行的高度里**，视觉上几乎看不见，命中测试也落到
     * 下面的列表上。用户看到的就是"按了没反应"（aria-expanded 已经变 true、
     * DOM 里菜单也在，只是被裁没了）。
     *
     * 这与"transform 祖先篡夺 fixed 包含块"是同一类病：浮层不能待在会裁剪
     * 或变换的祖先里。故按项目既有口径把菜单 `<Teleport to="body">` + `fixed`，
     * 位置在这里按触发器的矩形算一次。
     */
    const r = menuBtnEl.value?.getBoundingClientRect()
    if (r) {
      menuPos.value = {
        top: Math.round(r.bottom + 4),
        right: Math.round(Math.max(8, window.innerWidth - r.right)),
      }
    }
  }
  barMenuOpen.value = !barMenuOpen.value
  // 关闭时一并收起二级面板，否则下次打开会直接停在上一组子菜单里。
  if (!barMenuOpen.value) barSub.value = null
}

function pickSort(o: SortOption): void {
  if (sortKey.value === o.key && sortOrder.value === o.order) {
    barSub.value = null
    return
  }
  sortKey.value = o.key
  sortOrder.value = o.order
  barSub.value = null
  reload()
}

function pickView(k: Density): void {
  setMode(k)
  barSub.value = null
}

// ── 批量操作 ────────────────────────────────────────────────────────────
//
// 【M3 第 4 批 · UI 修复】"选择"进入多选后，原实现把"全选 + 两个下拉 + 两个
// 目标按钮 + 归档 + 删除"全部塞进**同一行**并允许 flex-wrap —— 320px 的行里
// 根本放不下，撑破后把右侧内容顶出容器（用户报的"点击选择，布局直接撑破了"）。
//
// 改法：多选态拆成**两条各司其职的横条**：
//   · 顶行（在 .list-bar 内）：全选 / 已选计数 / 完成 —— 只管"选了哪些"；
//   · 底条（吸在列表底部）：移动 / 加标签 / 归档 / 删除 —— 只管"做什么"。
// 目标（移到哪个文件夹、加哪个标签）不再用行内下拉（它是撑破的直接原因），
// 改为点击后弹**模态选择**（复用 4.4.3.1 的 PickerDialog）—— 这与桌面端右键
// 菜单里"移动到…"的处理方式一致，同一类动作在两处不应两套交互。

/** 模态选择的分支：批量移动 / 批量加标签（与单篇的 move / merge 区分）。 */
type BatchKind = 'batchMove' | 'batchTag'

/**
 * 批量操作条的**可见理由行**（M3.2-R32：置灰必须配看得见的原因）。
 *
 * 只说明"缺什么、去哪建"：左栏的文件夹 / 标签段头都有常驻「+」创建入口
 * （第 4 批条目 18），指路到那里比指路到右键菜单准确（右键需要宿主节点）。
 */
const batchHint = computed(() => {
  const miss: string[] = []
  if (folders.value.length === 0) miss.push('文件夹')
  if (tags.value.length === 0) miss.push('标签')
  return `暂无${miss.join(' / ')}，请先在左侧栏创建`
})

function toggleSelectMode(): void {
  selectMode.value = !selectMode.value
  // 退出多选必须清空选中：残留的选中集会在下次进入时凭空多出几篇已选，
  // 且卡片上的勾选框仍处于勾选态（界面与状态两套真源）。
  if (!selectMode.value) {
    selected.value = new Set()
    anchorUid.value = null
  }
}

/**
 * 全选 / 取消全选（三态复选框的宿主逻辑）。
 *
 * `indeterminate` 只能由 JS 设置（HTML 属性不生效），故这里用 `:indeterminate`
 * 绑定表达式 —— 部分选中时显示横线，全选时显示对勾，这是原生复选框的语义，
 * 不自己画图标（自绘的三态框读屏读不出来）。
 */
function onSelectAllToggle(): void {
  if (selectedCount.value >= items.value.length && items.value.length > 0) {
    selected.value = new Set()
  } else {
    selectAll()
  }
}

function openBatchPicker(kind: BatchKind): void {
  if (selectedCount.value === 0) {
    errorText.value = '请先勾选笔记，再执行批量操作'
    return
  }
  if (kind === 'batchMove') {
    if (folders.value.length === 0) {
      // 控件不可用时给出**理由**，而不是让它消失（4.12 同款要求）。
      errorText.value = '暂无文件夹，请先新建文件夹'
      return
    }
    openPicker(kind, '移动到…', folders.value.map((f) => ({ key: String(f.id), text: f.name })))
  } else {
    if (tags.value.length === 0) {
      errorText.value = '暂无标签，请先新建标签'
      return
    }
    openPicker(kind, '添加标签', tags.value.map((t) => ({ key: String(t.id), text: t.name })))
  }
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
/**
 * 【第九轮】骨架屏**只在真正的首屏**出现：`!loadedOnce`。
 *
 * 原来还带一个 `(loading && items.length === 0)` 分支 —— 切筛选时若上一次
 * 结果是空（例如"收藏"里没有笔记），紧接着切到别的筛选就会命中这个分支，
 * 于是又闪一遍骨架块。骨架屏的职责是"首屏没有内容可占位"，不是"每次加载都
 * 重画一遍"；刷新时旧内容留着（见 reload），根本不需要占位。
 */
const showSkeleton = computed(() => !loadedOnce.value)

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
/**
 * 【M3 第 4 批 · UI 修复】**新建笔记（常驻入口）**。
 *
 * 修复前的状态：全应用**只有三处**能新建笔记 —— 欢迎引导（仅"零笔记 + 全部 +
 * 未收窄"时可见）、空态按钮、搜索面板空态。于是一旦用户点了左栏的任何一个入口
 * （文件夹 / 标签 / 收藏 / 归档），"新建笔记"这个动作就**从界面上彻底消失**，
 * 且没有任何替代路径。这不是视觉瑕疵，是主操作缺失：
 * 4.1 第 5 条明写"每个视图只有一个主操作"，列表视图的主操作是"打开笔记"，
 * 但**"新建"必须是常驻可得的**——它是把内容放进这个列表的唯一方式。
 *
 * 行业口径（Bear / Apple Notes / Joplin / QOwnNotes / VNote 一致）：
 * 新建笔记是**列表列顶部的一个常驻按钮**，与当前列表的筛选 / 收窄状态无关。
 *
 * 落点选在**中间栏顶部**而不是左栏：
 *   · 新建笔记是"作用于当前列表"的动作（建在哪、归到哪个文件夹由当前列表决定），
 *     与列表同栏才能表达这种归属；
 *   · 左栏是导航，把"新建"放进去会让"导航项"与"动作"混排，且左栏折叠为 56px
 *     图标条时它还得为图标条再设计一次。
 *
 * 作用域：文件夹收窄态下新建的笔记**直接归入该文件夹**（POST 带 `folderId`）；
 * 标签收窄态下**先建后打标**（建完 PUT tags）—— 用户的意图是"在这个标签下写一篇"，
 * 建完再手动打一次标签是多余的，且不打标的话新建的笔记会立刻从当前列表消失，
 * 用户会以为新建失败。
 */
/** 22 字符 base64url（16 字节随机），与 1.3 / 5.17.3 的 uid 规格一致。 */
function generateUid(): string {
  const b = new Uint8Array(16)
  crypto.getRandomValues(b)
  let s = ''
  for (const x of b) s += String.fromCharCode(x)
  return btoa(s).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '')
}

async function createNoteInScope(): Promise<void> {
  if (creating.value) return
  creating.value = true
  /*
   * 5.17.3【离线新建】POST 失败且判定为**网络层失败**时，把内容写为 `isNew: true`
   * 的本地草稿，再进该 uid —— 编辑器页的 checkOrphanDraft 会问"检测到未保存的
   * 新笔记，是否创建？"。这是 5.17.0 原则 3「绝不静默丢弃」在本入口的落点。
   *
   * 【入口统一后必须搬过来】离线兜底原先只存在于 WelcomeGuide 的"创建第一篇"
   * 里；三处入口收成一处之后，那一处没了，兜底必须跟着迁到唯一入口上，
   * 否则"统一入口"等于**砍掉离线新建能力**。
   */
  const offlineDraftUid = generateUid()
  try {
    const body: Record<string, unknown> = { uid: offlineDraftUid, title: '', content: '' }
    if (scope.value.folderId !== null) body.folderId = scope.value.folderId
    const r = await api.post<{ uid: string }>('/api/notes', body)
    const uid = r?.uid
    if (!uid) {
      reload()
      return
    }
    // 标签收窄态：建完立刻打上当前标签，否则它不在当前列表里（见上）。
    if (scope.value.tagId !== null) {
      try {
        await api.put(`/api/notes/${uid}/tags`, { tagIds: [scope.value.tagId] })
      } catch {
        // 打标失败不阻断：笔记已建好，用户可在属性面板补上。
        // 静默失败比"整篇新建回滚"好——后者会让用户以为内容丢了。
      }
    }
    /*
     * 【新建后必须刷新列表】此前建完只 push 路由，列表数据一动不动 ——
     * 中间栏仍显示 0 条（于是"欢迎引导"继续挂着，看起来像"新建了但没建出来"），
     * 用户只能去左栏点一次「全部笔记」触发 scope 变更 → reload 才看得到它。
     * 新建是**列表自身**的状态变更，列表必须自己重拉一次。
     */
    reload()
    pushToast('已创建笔记', 'info')
    /*
     * 【新建即进入编辑】默认模式是 preview（打开已有笔记的默认口径），但新建的
     * 笔记是空的 —— 预览态下一片空白，用户还得再点一次「编辑」才能开始写。
     * 带 `mode=edit` 让编辑器这一跳直接落到编辑态（消费后即清，见编辑器处）。
     */
    void router.push({ path: `/note/${uid}`, query: { mode: 'edit' } })
  } catch (e) {
    // 网络层失败（含离线）：落 isNew=true 草稿，把"新建"这件事保下来。
    // 不发第二次请求 —— 离线时重试只会多一次注定失败的往返。
    if (!(e instanceof ApiRequestError) || e.status === 0) {
      const ok = outbox.writeDraft({
        uid: offlineDraftUid,
        title: '',
        content: '',
        baseVersion: 0,
        baseContent: '',
        baseTitle: '',
        isNew: true,
        updatedAt: Date.now(),
        clientId: outbox.CLIENT_ID,
      })
      if (ok) {
        pushToast('当前离线，已在本机保存为草稿', 'info')
        void router.push({ path: `/note/${offlineDraftUid}`, query: { mode: 'edit' } })
        return
      }
      pushToast('本机存储写入失败，无法离线新建', 'error')
      return
    }
    pushToast(e.message || '新建失败', 'error')
  } finally {
    creating.value = false
  }
}

/*
 * 【第十二轮】改名**立刻**反映到列表 / 卡片。
 *
 * 命中就改内存里那一条（`items` 里的对象本就是响应式的），不 reload：
 * reload 要打一次分页请求，还会清掉滚动位置与多选状态 —— 为一个标题付这个
 * 代价不值得。落库由编辑器页既有的防抖保存负责，与本处无关。
 *
 * 排序键是 title 时不重排：重排会让用户正在看的那一行动位置，比"顺序暂时
 * 没更新"更干扰；下次 reload（切筛选 / 刷新）自然归位。
 */
watch(noteTitlePatch(), (p) => {
  if (!p) return
  const n = items.value.find((x) => x.uid === p.uid)
  if (n && n.title !== p.title) n.title = p.title
})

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
    if (m === 'card' || m === 'list' || m === 'compact') viewMode.value = normalizeMode(m)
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

  // 【M3 第 4 批 · UI 修复】「⋯」菜单的两种关闭方式：点外部、按 Esc。
  // 只靠"再点一次按钮"关闭的菜单，用户在菜单外点了别处会发现菜单一直挂着，
  // 遮住列表 —— 这是自绘下拉最常见的缺陷。
  document.addEventListener('pointerdown', onDocPointerDown)
  window.addEventListener('keydown', onDocKeydown)

  await loadMore()
})

/**
 * 点菜单外部关闭：只在菜单打开时判断，命中菜单内部则放过。
 *
 * 用 `pointerdown` 而不是 `click`：click 在按钮上会与按钮自身的 click 竞态
 * （同一次点击先关后开，等于没关）。
 */
function onDocPointerDown(e: Event): void {
  if (!barMenuOpen.value) return
  const t = e.target as HTMLElement | null
  // 菜单已 Teleport 到 body，**不在 .list-menu-wrap 里了**，必须单独放过它，
  // 否则点菜单里的选项会先被判成"点了外部"而关掉，选项永远点不到。
  if (t?.closest('.list-menu-wrap') || t?.closest('.list-menu')) return
  barMenuOpen.value = false
  barSub.value = null
}

function onDocKeydown(e: KeyboardEvent): void {
  if (!barMenuOpen.value) return
  if (e.key === 'Escape') {
    // 二级面板先退一级：一次 Esc 关掉整个菜单会让"只是想换一组"的用户重来一遍。
    if (barSub.value !== null) barSub.value = null
    else barMenuOpen.value = false
  }
}

onBeforeUnmount(() => {
  if (noticeTimer) clearTimeout(noticeTimer)
  resizeObserver?.disconnect()
  sentinelObserver?.disconnect()
  document.removeEventListener('pointerdown', onDocPointerDown)
  window.removeEventListener('keydown', onDocKeydown)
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
const route = useRoute()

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
const pickerKind = ref<'move' | 'merge' | BatchKind>('move')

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

function openPicker(kind: 'move' | 'merge' | BatchKind, title: string, options: PickOption[]): void {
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
  // 批量分支：目标是"选中的一批"，与单篇分支（menuUid）互斥，先走。
  if (pickerKind.value === 'batchMove' || pickerKind.value === 'batchTag') {
    const action = pickerKind.value === 'batchMove' ? 'move' : 'addTag'
    const extra = pickerKind.value === 'batchMove' ? { folderId: Number(key) } : { tagId: Number(key) }
    await batch(action, extra)
    return
  }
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
function setScope(next: {
  folderId?: number | null
  tagId?: number | null
  folderName?: string
  tagName?: string
}): void {
  scope.value = {
    folderId: next.folderId ?? null,
    tagId: next.tagId ?? null,
    tagName: next.tagName ?? '',
  }
  // 收窄态下中间栏标题要显示"我在哪个文件夹 / 标签"（chip 删除后这是唯一提示）。
  scopeFolderName.value = next.folderName ?? ''
  scopeTagName.value = next.tagName ?? ''
  setListContext({
    folderId: scope.value.folderId,
    tagId: scope.value.tagId,
    folderName: scopeFolderName.value,
    tagName: scopeTagName.value,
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
        【M3 第 4 批 · UI 修复】中间栏顶部 = **当前视图名 + 新建 + 选择 + ⋯**，一行放下。

        删掉的四枚筛选 chip（全部 / 收藏 / 置顶 / 归档）与左栏"快速访问"逐项
        重复：同一组导航在屏幕出现两次，改一处另一处不跟变，会被直接判成
        "筛选失效"。行业口径是**导航归左栏，列表顶部只管"怎么排 / 怎么看"**。

        视图名**必须留下来**：它是"我现在看的是哪个筛选"的唯一提示，chip 一删
        而标题不留，用户就只剩列表内容可猜。
      -->
      <h2 class="list-title">{{ viewTitle }}</h2>
      <span class="grow" />

      <!--
        【第九轮 · 三个图标按钮统一】

        新建 / 多选 / 菜单是**同一组工具**，此前三者的形态各不相同：新建是
        强调色实心底、多选是带文字的白色按钮、菜单是图标 —— 一排里三种视觉
        语言。现统一为**无背景的图标按钮**（同尺寸、同悬停反馈），只有主操作
        （新建）用强调色图标表示权重。

        图标按钮没有可读名称，`aria-label` 与 `title` 必须都给（4.13）：
        `title` 还承担"建在哪"的说明（见 newBtnHint）。
      -->
      <button
        class="list-icon-btn list-new"
        type="button"
        :disabled="creating"
        :aria-label="newBtnHint"
        :title="newBtnHint"
        @click="createNoteInScope"
      >
        <Plus :size="18" />
      </button>

      <!--
        4.3.2 多选入口：必须常驻可见（原实现把它放进默认 `display:none` 的
        selectbar 里，于是"选择"按钮自己也是隐藏的 —— 用户永远点不到它）。

        【第九轮】文案改成图标：`ListChecks`（进入多选）/ `SquareCheckBig`
        （已在多选中，图标转强调色）。状态靠图标 + 颜色两条通道表达，
        比"选择 / 完成"两个字的切换在一排图标里更易读。
      -->
      <button
        class="list-icon-btn list-select-toggle"
        :class="{ 'list-icon-btn-on': selectMode }"
        type="button"
        :aria-pressed="selectMode"
        :aria-label="selectMode ? '退出多选' : '多选'"
        :title="selectMode ? '退出多选' : '多选'"
        @click="toggleSelectMode"
      >
        <SquareCheckBig v-if="selectMode" :size="18" />
        <ListChecks v-else :size="18" />
      </button>

      <!--
        【M3 第 4 批 · UI 修复】排序 + 展示方式收进一个「⋯」菜单。

        原实现把排序下拉、三个视图按钮平铺成两行（还允许换行），320px 的
        中间栏里必然挤爆；而这两项都属于**低频设置**（设一次用很久），
        没有理由长期占着横向空间。

        两级菜单：一级两项（排序方式 / 展示方式），**鼠标悬停**即展开对应的
        二级选项（点击同样可用，触屏与键盘走点击）；选项内**当前项打勾**（✓）
        —— 没有勾选标记用户无法判断当前处于哪一项（macOS / Windows 原生菜单惯例）。
      -->
      <div class="list-menu-wrap">
        <button
          ref="menuBtnEl"
          class="list-icon-btn list-menu-btn"
          type="button"
          aria-label="列表设置"
          aria-haspopup="true"
          :aria-expanded="barMenuOpen"
          title="排序与展示方式"
          @click="toggleBarMenu"
        >
          <Ellipsis :size="18" />
        </button>
        <!--
          【菜单可见性修复】菜单 Teleport 到 body。

          留在 `.list-menu-wrap` 里时，祖先 `.list-bar-row` 的 `overflow: hidden`
          会把它裁掉（见 toggleBarMenu 处的说明）。Teleport 之后它不再是任何
          裁剪容器的后代，`fixed` 定位的矩形按触发器算好即可。
        -->
        <Teleport to="body">
          <div
            v-if="barMenuOpen"
            class="list-menu"
            role="menu"
            :style="{ top: menuPos.top + 'px', right: menuPos.right + 'px' }"
            @mouseleave="barSub = null"
          >
          <!--
            【M3 第 4 批 · UI 修复】子菜单由**向下展开（手风琴）**改为**向右级联**。

            手风琴是"在一列里展开"，它的两个毛病在只有两项的菜单里尤其明显：
              ① 展开 / 收起会**改变菜单自身的高度**，鼠标的位置随之从"组名"跳到
                 别处，悬停态与目标项一起移动 —— 这就是"抖动"的来源；
              ② 两组同时展开时菜单会突然变高一截，与其说是菜单不如说是面板。

            级联（cascading submenu）是菜单控件的行业最佳实践（macOS / Windows
            原生菜单、VS Code、Notion、Bear 全部如此）：子菜单浮在**父项右侧**，
            父菜单的高度与布局一动不动，鼠标横向平移即可进入子项。

            配套三条：
              · 悬停 / 键盘聚焦即展开（`@mouseenter` + `@focus`），点击同样可用
                （触屏与键盘没有 hover）；
              · 右侧空间不足时翻到左侧（`submenuFlip`）；
              · 整块菜单的 `@mouseleave` 复位，从父项移进子菜单不会触发
                （子菜单是菜单的子节点，仍在区内）。
          -->
          <div class="list-menu-group" @mouseenter="barSub = 'sort'">
            <button
              class="list-menu-item list-menu-parent"
              :class="{ 'list-menu-parent-open': barSub === 'sort' }"
              type="button"
              role="menuitem"
              aria-haspopup="true"
              :aria-expanded="barSub === 'sort'"
              @focus="barSub = 'sort'"
              @click="barSub = barSub === 'sort' ? null : 'sort'"
            >
              <span class="mi-text">排序方式</span>
              <ChevronRight :size="16" />
            </button>
            <div
              v-if="barSub === 'sort'"
              class="list-submenu"
              :class="{ 'list-submenu-left': submenuFlip }"
              role="menu"
              aria-label="排序方式"
            >
              <button
                v-for="o in SORT_OPTIONS"
                :key="`${o.key}-${o.order}`"
                class="list-menu-item list-menu-sub"
                type="button"
                role="menuitemradio"
                :aria-checked="sortKey === o.key && sortOrder === o.order"
                @click="pickSort(o)"
              >
                <span class="mi-tick" aria-hidden="true">{{
                  sortKey === o.key && sortOrder === o.order ? '✓' : ''
                }}</span>
                <span class="mi-text">{{ o.text }}</span>
              </button>
            </div>
          </div>

          <div class="list-menu-group" @mouseenter="barSub = 'view'">
            <button
              class="list-menu-item list-menu-parent"
              :class="{ 'list-menu-parent-open': barSub === 'view' }"
              type="button"
              role="menuitem"
              aria-haspopup="true"
              :aria-expanded="barSub === 'view'"
              @focus="barSub = 'view'"
              @click="barSub = barSub === 'view' ? null : 'view'"
            >
              <span class="mi-text">展示方式</span>
              <ChevronRight :size="16" />
            </button>
            <div
              v-if="barSub === 'view'"
              class="list-submenu"
              :class="{ 'list-submenu-left': submenuFlip }"
              role="menu"
              aria-label="展示方式"
            >
              <button
                v-for="v in VIEW_OPTIONS"
                :key="v.key"
                class="list-menu-item list-menu-sub"
                type="button"
                role="menuitemradio"
                :aria-checked="normalizeMode(viewMode) === v.key"
                @click="pickView(v.key)"
              >
                <span class="mi-tick" aria-hidden="true">{{
                  normalizeMode(viewMode) === v.key ? '✓' : ''
                }}</span>
                <span class="mi-text">{{ v.text }}</span>
              </button>
            </div>
          </div>
          </div>
          </Teleport>
        </div>
      </div>

      <!--
        多选态的**第一行**：只管"选了哪些"。

        【M3 第 4 批 · UI 修复】它原先与"移动 / 加标签 / 归档 / 删除"挤在同一行，
        还要再塞两个下拉 —— 320px 里放不下，撑破后把内容顶出容器。
        拆成"选哪些"（顶行）与"做什么"（底条）两条之后，每行都只有两三个控件。
      -->
      <div v-if="selectMode" class="list-selrow">
        <label class="sel-all">
          <input
            type="checkbox"
            :checked="selectedCount > 0 && selectedCount >= items.length && items.length > 0"
            :indeterminate="selectedCount > 0 && selectedCount < items.length"
            aria-label="全选当前列表"
            @change="onSelectAllToggle"
          />
          <span>全选</span>
        </label>
        <span class="list-count">已选 {{ selectedCount }} 篇</span>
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
    <!--
      多选态的**第二行（吸底操作条）**：只管"做什么"。

      【M3 第 4 批 · UI 修复】四个批量操作 + 两个目标下拉原先挤在同一行，
      是"点击选择后布局撑破"的直接来源。现在：
        · 操作条**吸在列表底部**（`position: sticky` 于滚动容器末尾），不占
          标题栏的横向空间 —— 这与 Apple Notes / Gmail 的批量操作条同形态；
        · 移动 / 加标签的**目标不再用行内下拉**，改为点击后弹模态选择
          （PickerDialog）：下拉是最占宽度的控件，把它移出这一行，四个按钮
          就稳稳放得下，且与右键菜单里"移动到…"的交互保持一致。

      按钮常驻、不可用时给理由（置灰 + title）而不是消失（M3.2-R32 的既有口径）。
    -->
    <div v-if="selectMode" class="list-actbar" role="toolbar" aria-label="批量操作">
      <button
        class="act-btn"
        type="button"
        :disabled="acting || folders.length === 0"
        :title="folders.length === 0 ? '暂无文件夹' : '批量移动到…'"
        @click="openBatchPicker('batchMove')"
      >
        移动
      </button>
      <button
        class="act-btn"
        type="button"
        :disabled="acting || tags.length === 0"
        :title="tags.length === 0 ? '暂无标签' : '批量添加标签…'"
        @click="openBatchPicker('batchTag')"
      >
        加标签
      </button>
      <button class="act-btn" type="button" :disabled="acting" @click="batch('archive')">
        归档
      </button>
      <button
        class="act-btn act-btn-danger"
        type="button"
        :disabled="acting"
        @click="batch('trash')"
      >
        删除
      </button>
      <!--
        M3.2-R32：目标为空时控件**常驻 + 置灰 + 说明原因**，三件套缺一不可。

        置灰用 `:disabled`，理由不能只挂 `:title` —— disabled 按钮在 Chrome 等
        浏览器不弹原生 tooltip（鼠标事件被抑制），用户只看到一片灰却不知道
        为什么。故这里补一条**常驻可见**的说明行：左栏建第一个文件夹 / 标签
        后它自动消失，不占常驻空间。

        `flex-wrap` + `flex-basis:100%`：四个按钮仍在一行（等分不变），
        说明行自己换行到下一行 —— 没有理由行时布局与此前完全一致。
      -->
      <p v-if="folders.length === 0 || tags.length === 0" class="act-hint">
        {{ batchHint }}
      </p>
    </div>

    <p v-if="noticeText" class="list-notice" role="status" aria-live="polite">{{ noticeText }}</p>
    <p v-if="errorText" class="list-error" role="status" aria-live="polite">{{ errorText }}</p>

    <!-- overscroll-behavior-y: contain —— 4.3.2：否则下拉会触发浏览器原生刷新。 -->
    <div
      ref="listEl"
      class="list-body"
      :class="`list-body-${effectiveMode}`"
      :aria-busy="refreshing ? 'true' : 'false'"
    >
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
          <!-- 与 NoteCard 同口径：两种密度都有摘要行（理由见 NoteCard 处的注释）。 -->
          <div class="sk-line sk-excerpt"></div>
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
        :current="n.uid === currentUid"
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

        【第九轮】再加一条 `items.length === 0`：刷新时旧内容还留着（见 reload），
        此时在列表末尾补一行"加载中…"会让整列高度突然 +28px，同样是一次抖动。
        只在**真的什么都没有**时才显示这行。
      -->
      <p v-if="loading && !showSkeleton && items.length === 0" class="list-loading">加载中…</p>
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
  /* 【移动优先】基础态**可见**：小屏没有常驻侧边栏，抽屉入口是刚需。
   * 下方的 ≥1080px 断点才把它隐藏（那时侧边栏常驻，不需要入口）。 */
  display: inline-flex;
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
/*
 * 【M3 第 4 批 · 移动优先】汉堡按钮：**基础态可见**，≥ 1080px（三栏常驻）才隐藏。
 *
 * 原写法是 `max-width:1080px { display:inline-flex }`（基础态隐藏、小屏才显示），
 * 那是桌面优先的"按需补一个入口"；移动优先下入口是**默认就有的** —— 小屏没有
 * 常驻侧边栏，抽屉入口是刚需，不该是"到了某个尺寸才追加"。
 */


/*
 * 【M3 第 4 批 · 响应式 · 第四轮】汉堡按钮的**隐藏规则此前根本不存在**。
 *
 * 改成移动优先（基础态可见）时，只把基础态从 `display:none` 翻成 `inline-flex`，
 * 却**忘了补上"≥ 1081px 隐藏"这一半** —— 原来那半藏在 `max-width:1080px` 的
 * 块里，随整块一起删掉了。于是汉堡在**所有宽度**下都显示，包括桌面三栏。
 *
 * 后果正是上面那段注释警告的那件事：桌面上侧边栏是常驻的，旁边再摆一个
 * "打开侧边栏"的按钮，用户会以为侧边栏是个可以收起的浮层。而且它白占
 * 标题栏 28px（三栏下标题本来就被两个按钮挤着）。
 */
@media (min-width: 1081px) {
  .list-burger {
    display: none;
  }
}

/*
 * 【M3 第 4 批 · UI 修复】中间栏顶部：一行，不换行。
 *
 * 原顶部是 chip 组 + 排序行 + 视图按钮行三段，每段都允许 `flex-wrap`
 * （为了在 280px 的窄栏里塞下四枚 chip），结果标题栏在实际使用中会长成
 * 三行高、且换行位置随内容长短漂移。现在顶部只有"标题 + 两个按钮"，
 * 一行固定，不再需要 wrap —— `flex-wrap: nowrap` 是**故意**的：
 * 一旦允许换行，任何新增控件都会悄悄把标题栏顶高。
 */
.list-title {
  /* 视图名是这一栏的"面包屑"，不是章节大标题：16px 会与笔记标题抢权重。 */
  margin: 0;
  font-size: var(--fs-14);
  font-weight: 600;
  line-height: 1.4;
  color: var(--c-text);
  min-width: 0;
  /* 标题被两个按钮挤到时先截断标题，而不是把按钮挤出去。 */
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.grow {
  flex: 1 1 auto;
  min-width: 0;
}

/*
 * 【第九轮 · 统一图标按钮】新建 / 多选 / 菜单**共用一条规格**。
 *
 * 此前三者是三种视觉语言：新建 = 强调色实心底、多选 = 带文字的白色按钮、
 * 菜单 = 无底图标。同一排工具长成三个样子，既不好看也不好读。
 *
 * 现在统一为：28×28、**无背景、无边框**、图标色为 `--c-text`（次要）或
 * `--c-muted`，悬停时才出现一层 `--c-hover` 底色。主操作不靠"更大的块"，
 * 而靠**图标用强调色**（4.1 第 5 条：主操作唯一且突出仍然成立）。
 *
 * 为什么悬停底色用 `background` 而不是缩放/阴影：这类 28px 控件一排三个，
 * 任何几何变化都会让相邻按钮看起来在动。
 */
.list-icon-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex: 0 0 auto;
  width: 28px;
  height: 28px;
  padding: 0;
  color: var(--c-text);
  background: transparent;
  border: 0;
  border-radius: var(--radius-sm);
  cursor: pointer;
  transition: background var(--transition), color var(--transition);
}
.list-icon-btn:hover:not(:disabled) {
  background: var(--c-hover);
}
.list-icon-btn:disabled {
  opacity: 0.55;
  cursor: not-allowed;
}
/* 新建：唯一的主操作 —— 只把**图标**染成强调色，不加背景。 */
.list-new {
  color: var(--c-accent);
}
/* 多选已开启：图标换成"已勾选"并转强调色（颜色是第二条状态通道）。 */
.list-icon-btn-on {
  color: var(--c-accent);
}

/* 「⋯」菜单：定位在标题栏内，浮层绝对定位于按钮下方右对齐。 */
.list-menu-wrap {
  position: relative;
  flex: 0 0 auto;
}

/* 4.6：下拉用 --shadow-2 与 --z-sticky；菜单必须浮在列表之上。
 *
 * 【菜单可见性修复】`position: fixed` + Teleport 到 body：菜单原先是 `.list-menu-wrap`
 * 内的 absolute 元素，被祖先 `.list-bar-row` 的 `overflow: hidden` 裁掉（"按了没反应"）。
 * Teleport 之后坐标由 `menuPos` 给出（相对视口），不再依赖任何祖先的包含块。
 */
.list-menu {
  position: fixed;
  z-index: var(--z-sticky, 10);
  min-width: 200px;
  padding: var(--sp-1);
  background: var(--c-surface);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
  box-shadow: var(--shadow-2);
  display: flex;
  flex-direction: column;
}

.list-menu-item {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  width: 100%;
  padding: var(--sp-2);
  font-size: var(--fs-14);
  color: var(--c-text);
  background: transparent;
  border: 0;
  border-radius: var(--radius-sm);
  text-align: left;
}
.list-menu-item:hover {
  background: var(--c-hover);
}
/*
 * 父项：名称 + 右侧「›」。
 *
 * 【M3 第 4 批 · UI 修复】**不再把当前值拼进菜单项名称**（旧实现是
 * "排序方式  修改时间↓"）。菜单项的名称必须是**它自己**——把当前选中项也写进
 * 名称，一行里就出现了两个名词，用户读不出"点这一行会发生什么"；而当前值已经
 * 由子菜单里的「✓」承担，再写一遍是同一信息的第二处真源，改一处必漏另一处。
 * 名称回归"排序方式"，「›」本身就是"还有下级"的行业通行暗示。
 */
.list-menu-parent .mi-text {
  flex: 1 1 auto;
}
/*
 * 级联子菜单：浮在父项**右侧**（`left: 100%`），垂直方向对齐父项。
 *
 * 定位基准是 `.list-menu-group`（`position: relative`），故子菜单的 top 自动
 * 跟着父项走 —— 不需要 JS 量高度，也就不会因为量高度产生一次强制布局。
 */
.list-menu-group {
  position: relative;
}
.list-submenu {
  position: absolute;
  left: 100%;
  top: 0;
  z-index: 1;
  min-width: 180px;
  padding: var(--sp-1);
  background: var(--c-surface);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
  box-shadow: var(--shadow-2);
  display: flex;
  flex-direction: column;
}
/* 右侧空间不足 → 翻到父项左侧（判据见 script 里的 submenuFlip）。 */
.list-submenu-left {
  left: auto;
  right: 100%;
}
/*
 * 勾选位**固定宽度**：不占位的话，未选中项的文字会比选中项左移一个字符，
 * 鼠标上下移动时整列文字在跳 —— 这类"抖动"在纯文字菜单里特别刺眼。
 */
.mi-tick {
  flex: 0 0 16px;
  font-size: var(--fs-12);
  color: var(--c-accent);
  text-align: center;
}
.mi-text {
  min-width: 0;
}

/*
 * 手风琴展开时，组名右侧的「›」转 90°（纯 transform，不重排）。
 * 组名本身也保持一层浅底，表示"这一组正在展开"。
 */
.list-menu-parent-open {
  background: var(--c-hover);
}
.list-menu-parent-open svg {
  transform: rotate(90deg);
}
.list-menu-parent svg {
  margin-left: var(--sp-1);
  color: var(--c-muted);
  transition: transform var(--transition);
}

/*
 * 二级选项：勾选位 + 名称。
 * 子菜单已经是独立的浮层（有自己的边框与阴影），不再需要"缩进 + 竖线"去表达
 * 归属 —— 位置本身就是归属。
 */
.list-menu-sub {
  padding-left: var(--sp-1);
}

/*
 * 多选态顶行：全选 / 已选计数。
 * 与 .list-bar 同一梯度（字号 12–14），不抢标题的位置。
 */
.list-selrow {
  display: flex;
  align-items: center;
  gap: var(--sp-3);
  font-size: var(--fs-12);
  color: var(--c-muted);
}
.sel-all {
  display: inline-flex;
  align-items: center;
  gap: var(--sp-1);
  cursor: pointer;
}
.sel-all input {
  margin: 0;
  cursor: pointer;
}

/*
 * 多选态的**吸底操作条**。
 *
 * 【M3 第 4 批 · UI 修复】四个按钮 + 一条上边框，横向排满中间栏。
 * 它不进标题栏（那里已经没有横向空间了），也不随列表滚动 —— 批量操作
 * 是"对整屏内容生效"的动作，操作条必须始终可见，否则勾选完还得滚回去找按钮。
 *
 * 四个按钮等分（`flex: 1`）：中间栏宽度会变（280–420px，4.4.1 可调），
 * 固定宽度在 280px 下必然溢出，等分则永远放得下。
 */
.list-actbar {
  flex: 0 0 auto;
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  padding: var(--sp-2) var(--sp-4);
  border-top: 1px solid var(--c-border);
  background: var(--c-surface);
  /* 理由行（.act-hint）独占一行：四个按钮的等分布局不受影响。 */
  flex-wrap: wrap;
}
/*
 * 批量操作条的理由行（M3.2-R32）：目标为空时说明"缺什么、去哪建"。
 * 12px 弱化色 —— 它是辅助信息，不能抢四个操作的视觉权重。
 */
.act-hint {
  flex: 1 1 100%;
  margin: 0;
  font-size: var(--fs-12);
  color: var(--c-muted);
}
.act-btn {
  flex: 1 1 0;
  min-width: 0;
  padding: var(--sp-2) var(--sp-1);
  font-size: var(--fs-14);
  /*
   * 【M3 第 4 批 · 响应式审查】`nowrap` 必须配 `overflow:hidden` + `ellipsis`。
   *
   * 四个按钮 `flex:1 1 0` 等分：中间栏最窄 280px（4.4.1），扣掉 actbar 左右各
   * 16px 内边距与 3 × 8px 间距，每格只有约 **56px**。而按钮文案有 3 字的
   * （"加标签" ≈ 42px + 左右各 4px padding = 50px）—— 余量不足 6px，换了字体
   * 或加了第五个按钮就会**溢出按钮边界、叠到相邻按钮上**（nowrap 不允许折行，
   * 又没有 overflow 兜住，文字只能画到框外）。
   * 加 ellipsis 后最坏情况是截断成"加标…"，而不是破坏布局。
   */
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--c-text);
  background: var(--c-surface);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
  white-space: nowrap;
}
.act-btn:hover:not(:disabled) {
  background: var(--c-hover);
}
.act-btn:disabled {
  opacity: 0.45;
  cursor: not-allowed;
}
.act-btn-danger {
  color: var(--c-danger);
  border-color: var(--c-danger);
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
/*
 * 【M3 第 4 批 · UI 修复】顶部行**不再允许换行**。
 *
 * 原 `.list-chips / .list-modes / .list-sort` 共用"允许 wrap + min-width:0"
 * 的规则，那是为四枚 chip 能在 280px 里放下而加的权宜之计；现在顶部只有
 * 标题 + 两个 28px 按钮，wrap 只会让它在极端窄栏下把标题栏顶成两行。
 */
.list-bar-row {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  flex-wrap: nowrap;
  min-width: 0;
  /* 【响应式审查】nowrap 容器的兜底：子项自身应有 ellipsis，容器这里再挡一层，
   * 避免任一子项忘了加 min-width:0 时把整行撑破。 */
  overflow: hidden;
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
 * 【M3 第 4 批 · 性能】**长列表的渲染跳过**：`content-visibility: auto`。
 *
 * 列表上限是 2000 条（4.10 的 MAX_ITEMS），全部渲染成 DOM 是数千个节点 ——
 * 内存占用大、首屏慢、滚动时每一帧都要为屏幕外的节点计算样式。
 *
 * `content-visibility: auto` 让浏览器**跳过屏幕外子树的布局与绘制**（只保留
 * 盒子尺寸占位），效果接近虚拟滚动，但：
 *   · **零 JS、零依赖**（4.14 明令不引入虚拟滚动库）；
 *   · 不破坏 DOM 结构，Ctrl+F 页内查找与读屏仍可访问（Chrome 90+ 起
 *     `auto` 的内容对 find-in-page 可见）；
 *   · 骨架屏与"加载中"同样受益。
 *
 * 必须配 `contain-intrinsic-size`：不给占位尺寸的话，屏幕外元素高度为 0，
 * 滚动条会在滚动过程中不断伸缩（用户看到的是"滚动条长度乱跳"）。
 * 取 96px（卡片态的实测中位高度）作为估计值，真实高度进入视口后再修正。
 */
.list-body > .card,
.list-body > .list-more {
  content-visibility: auto;
  contain-intrinsic-size: auto 96px;
}

/*
 * 【M3 第 4 批 · UI 修复】**列表态行间距归零**。
 *
 * 卡片态靠 12px 间距分隔（卡片本身有框、有背景，间距是分组手段）；
 * 列表态的分隔手段是**每行底部那条 1px 分隔线**，此时再给 12px 间距，
 * 线与线之间会出现一段空白，整列看起来是"若干条断开的横线"而不是一张表 ——
 * 这是列表视图最典型的观感问题（Apple Notes / Joplin 的列表行间距都是 0）。
 */
.list-body-list {
  gap: 0;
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
  background: var(--c-skeleton);
  /*
   * 【M3 第 4 批 · 性能 · 第三轮】shimmer 由 `background-position` 改为 **`opacity`**。
   *
   * `background-position` 是**重绘**属性：15 个骨架块（5 条 × 3 行）在加载期间
   * 每帧各重绘一次自己，且它与首屏的数据请求、markdown 渲染抢同一帧。
   * `opacity` 走**合成层**，由 GPU 处理、不重绘 —— 骨架屏要的是"在动"这个
   * 信号，不是精确的扫光位置，用 opacity 脉冲视觉等价、代价低一个量级。
   */
  animation: sk-pulse 1.4s ease-in-out infinite;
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

@keyframes sk-pulse {
  0%,
  100% {
    opacity: 0.5;
  }
  50% {
    opacity: 1;
  }
}

@media (prefers-reduced-motion: reduce) {
  .sk-line {
    animation: none;
  }
}
</style>
