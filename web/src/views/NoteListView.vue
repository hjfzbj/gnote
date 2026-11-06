<script setup lang="ts">
// 4.3.2 笔记列表视图 + 4.10 的列表框架。
//
// 本批范围（15.4 第 2 批 = M3.2 + M3.4）：列表与筛选（4.3.2 / 4.10 / 5.2.1）。
// 编辑器、搜索面板、五个视图、回收站视图分属第 3–5 批，不在此实现。
//
// 三处容易写错、且写错了不会报错的地方，已在下方各常量处注明理由。

import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import {
  Archive,
  Check,
  ChevronDown,
  ChevronRight,
  Ellipsis,
  FolderInput,
  LayoutTemplate,
  ListChecks,
  PanelLeft,
  Plus,
  SquareCheckBig,
  Tag,
  Trash2,
  X,
} from '@lucide/vue'
import { api, ApiRequestError, downloadFile, exportZipFallbackName } from '../api/client'
import { fetchAllNoteOptions } from '../api/noteOptions'
import { noteTitlePatch } from '../state/noteTitle'
import { inboxFolderId } from '../state/inbox'
import { ListFilter, ListViewMode, type NoteListItem } from '@shared/types'
import NoteCard from '../components/NoteCard.vue'
import ConfirmDialog from '../components/ConfirmDialog.vue'
import WelcomeGuide from '../components/WelcomeGuide.vue'
import ContextMenu from '../components/ContextMenu.vue'
import PickerDialog from '../components/PickerDialog.vue'
import { pushToast } from '../ui/toast'
import * as outbox from '../sync/outbox'
import { clearListContext, setListContext } from '../state/listContext'
import { onThisDayRows, type DailyRow } from '../state/daily'
import { closeTab, closeTabAndNext } from '../state/tabs'
import { generateUid as uidGenerate } from '../state/uid'
import TemplatePickerDialog from '../components/TemplatePickerDialog.vue'
import PanelPopover from '../components/PanelPopover.vue'
import VersionHistoryDialog from '../components/VersionHistoryDialog.vue'
import type { Template } from '@shared/types'
// 【M3 第 6 批 · 4.3.2 / 4.3.6】卡片的三类移动端手势（归属 M3.9）。
import { onHorizontalDrag, onLongPress, onPullToRefresh, SWIPE_PX } from '../composables/useGestures'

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

/**
 * 【第七十三轮】选择态专用的提示（"请先勾选笔记" / "最多选择 200 篇"）。
 *
 * 与 `errorText` **分开**是因为两者生命周期完全不同：列表加载失败要一直留到
 * 下一次加载（它是页面级状态），而"请先勾选笔记再执行批量操作"属于**这一次
 * 选择态** —— 用户点「完成」退出多选后就该消失。
 *
 * 用户实测：没勾选就点「移动」→ 顶部出现该提示 → 点「完成」退出多选，提示
 * 仍挂在列表顶部。共用一个变量时，`exitSelectMode` 只清了 `selected` 与
 * `selectMode`，提示留在原地，看起来像"连退出都没成功"。
 *
 * 行业口径（Gmail / Apple Photos / 访达一致）：**提示隶属于触发它的那块 UI**，
 * 那块 UI 消失，提示就该跟着消失；同时选中集一变化（用户把该勾的勾上了），
 * 旧提示也立刻作废，否则会一直否定用户已经做对的动作。
 */
const selectError = ref('')

/** 两个提示共用同一条展示位（`list-error`），后者只在没有前者时显示。 */
const inlineError = computed(() => errorText.value || selectError.value)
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
/**
 * 【第三十七轮】「每日笔记」是**列表上下文**，不再只是一个动作。
 *
 * 原先侧栏「今日笔记」只做一件事：`POST /api/daily-notes/today` 然后打开那篇。
 * 于是点完之后三块屏幕说三件事 —— 左栏写着"今日笔记"（且不亮）、中间栏还是
 * 点之前那个列表（比如"全部笔记"）、右栏是一篇标题为日期的笔记。用户报的
 * "显示全部笔记是有歧义的"正是这个脱节。
 *
 * 行业口径（Craft 的 Daily Notes、日历类笔记的按日列表、Evernote 的
 * "按笔记本列出"）：**每日笔记是一批独立对象**，点它就该看到"这批对象"的列表，
 * 当前那篇在列表里高亮。Obsidian 之所以可以"侧栏不动"，是因为它的侧栏是
 * 文件树（稳定导航）而不是筛选结果 —— 我们的第二栏是筛选结果，不动就有歧义。
 *
 * 与 `filter` / `scope` 的关系：与 filter 叠加（`daily=1&filter=favorite` 成立），
 * 与 folder / tag **互斥**（进 daily 时清掉收窄，否则界面上看不出是交集 ——
 * 第 36 轮修过同一类"筛选 ∩ 收窄"的坑）。
 */
const dailyMode = ref(false)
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
      // 回收站视图已在第 5 批（M3.8）落地，文案里的"随后续批次落地"是过期说明。
      return `已将 ${n} 篇移入回收站（可在"回收站"中恢复）`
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

/**
 * 【第二十三轮】笔记被移入回收站 / 彻底删除后的**内容区收口**。
 *
 * 此前删除只重拉列表：若被删的正是**当前打开的那篇**，第三栏与顶部标签条
 * 仍停在那篇上。用户接着在正文里打字 → 自动保存对一篇已不存在的笔记发 PUT
 * → 服务端 404 → 保存链路把 404 归成"离线" ⇒ 无限重试、黄条常驻、状态栏反复
 * 问"是否恢复草稿"。从用户视角看就是"系统错乱"，而真正的触发条件只是
 * "删掉了正在编辑的那篇"。
 *
 * 行业口径（Bear / Obsidian / Notion / Apple Notes 一致）：删除当前打开的笔记
 * **必须让出编辑区** —— 要么切到下一篇打开的笔记（标签条里还有），要么回空态。
 * 入口有三处（批量 trash、单篇菜单 trash、左滑删除），故收口成一个函数，
 * 不允许各写一份（否则漏一处就复活同一个 bug）。
 */
function leaveDeleted(uids: string[]): void {
  if (!uids.length) return
  if (currentUid.value && uids.includes(currentUid.value)) {
    const next = closeTabAndNext(currentUid.value)
    void router.push(next ? { path: `/note/${next}` } : { path: '/' })
    return
  }
  // 删的不是当前这篇：只把它从标签条上摘掉（它可能还开着）。
  for (const u of uids) closeTab(u)
}

async function batch(action: string, extra?: Record<string, unknown>): Promise<void> {
  const uids = Array.from(selected.value)
  if (uids.length === 0) {
    // 明确指向"先勾选"，而不是笼统的失败 —— 用户实测点了"移动"没反应，
    // 很可能就是没勾选，而错误提示离按钮较远容易被忽略。
    selectError.value = '请先勾选笔记，再执行批量操作'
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
  selectError.value = ''
  try {
    await api.post('/api/notes/batch', { uids, action, ...extra })
    // 必须显式告知结果：移动在"全部"筛选下不改变可见条目，光靠界面变化
    // 用户根本看不出操作是否生效（R32）。
    notify(resultText(action, uids.length))
    // 【第二十三轮】删除类动作要把编辑区一起收走（见 leaveDeleted 的说明）。
    if (action === 'trash' || action === 'delete') leaveDeleted(uids)
    /*
     * 【第七十二轮】移动：**每一篇**都要单独告诉编辑器"它现在在哪个文件夹"。
     *
     * 批量端点不返回逐篇结果，而接收方（编辑器）一次只显示一篇，所以按 uid
     * 逐条广播 —— 只有命中的那一条会真的触发面包屑重拉，其余零代价。
     * 放在 `reload()` **之前**：先让界面变（即时反馈），再让服务端对齐。
     */
    if (action === 'move' && typeof extra?.['folderId'] === 'number') {
      const folderId = extra['folderId'] as number
      for (const u of uids) notifyNoteProps({ uid: u, kind: 'folder', folderId })
    }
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
  // 【第三十七轮】每日笔记优先：它是"我在看哪一批"最具体的一层。
  if (dailyMode.value) return '每日笔记'
  // 5.8.4：从热图点进来时，"我在看什么"是**日期**而不是筛选 —— 必须优先显示，
  // 否则用户会以为自己看到的是"全部笔记"（只是恰好很少）。
  if (dateRangeLabel.value) return `${dateRangeLabel.value} 创建的笔记`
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
 * 【第三十八轮】新建笔记的**归属文件夹**。
 *
 * 行业口径（Evernote 的默认笔记本 / OneNote 的默认分区 / Joplin 的默认笔记本）：
 * 新建必须落在一个**确定的容器**里。当前在某个文件夹里 → 那个文件夹（这是
 * 4.3.1「单击 = 在当前文件夹下新建」的原口径，也是 Apple Notes / Notion 的行为）；
 * 不在任何文件夹里（全部笔记 / 收件箱 / 标签收窄）→ **收件箱**。
 *
 * 为什么不再"谁都不属于"（folder_id = NULL）：无归属的笔记在界面上表现为
 * "建在了全部笔记"—— 可全部笔记不是容器，是个筛选结果，用户没有办法把一篇
 * 笔记"从全部笔记里移出来"，只能感受到"它好像没有家"。收件箱是系统准备好的
 * 那个家（Evernote 同款：先落默认笔记本，用户再自行归档到各笔记本）。
 *
 * 标签收窄态同理：位置落收件箱，标签在建完后补打（见 createNoteInScope），
 * 与 Bear 的"标签是横切维度、不影响笔记位置"一致。
 *
 * 取不到收件箱 id（树为空 / 请求失败）时返回 null —— 退回旧行为而不是报错：
 * 宁可在库里留一篇无归属笔记，也不能让"新建"这个主操作失败。
 */
async function createFolderTarget(): Promise<number | null> {
  if (scope.value.folderId !== null) return scope.value.folderId
  return inboxFolderId()
}

/**
 * 新建按钮的悬浮提示要**说清建在哪** —— 同样一个"新建"，在"工作"文件夹里
 * 和在"收件箱"里结果不同，不说明的话用户只能靠建完再看它出现在哪。
 *
 * 【第三十八轮】无收窄时的落点从"谁都不属于"改为**收件箱**（见
 * createFolderTarget），提示随之改口 —— 旧文案"新建笔记"不说是建在收件箱，
 * 用户按 Evernote 的心智（新建进默认笔记本）本来就会猜对，但提示应该明说。
 *
 * 【第二十五轮】收藏 / 归档两档**不再显示新建按钮**（见 isSmartFilter），
 * 故这两条分支随之删除 —— 留着就是"给一个渲染不出来的控件写提示"。
 */
const newBtnHint = computed(() => {
  if (scope.value.folderId !== null) return `在「${scopeFolderName.value || '该文件夹'}」下新建笔记`
  if (scope.value.tagId !== null || scope.value.tagName !== '') {
    return `在「收件箱」下新建并打上「${scopeTagName.value || '该标签'}」标签`
  }
  return '在「收件箱」下新建笔记'
})

/**
 * 【第二十五轮】**智能列表筛选**：收藏 / 归档。
 *
 * 这两个筛选下的列表内容由**笔记自身的标记**决定，不由"新建"产生：
 *   · 新建一篇笔记 → 它不是收藏、也不在归档里 → **不会出现在当前列表**。
 *     用户点完新建、写完回来，列表里没有它，只会得到"新建失败了"的误判；
 *   · 行业口径（Apple Mail 的智能邮箱、Gmail 的星标 / 归档标签视图、
 *     Apple Reminders 的"已标记"）：智能列表**不提供创建入口** ——
 *     创建属于"全部笔记 / 文件夹 / 标签"这些**容器**上下文，不属于**视图**。
 *
 * 故这两档隐藏「新建 / 从模板」两枚按钮；要新建先回「全部笔记」（侧边栏
 * 一步即达）。多选（选择）按钮**保留**：批量移动 / 加标签 / 归档 / 删除
 * 在收藏视图里全都成立（收藏的笔记也是普通笔记），在归档视图里
 * 「取消归档 / 删除 / 移动」同样成立。
 *
 * 【第三十七轮】「每日笔记」并入这一档，理由同构：在每日笔记列表里新建一篇
 * **普通笔记**不会进这个列表（它没有 `daily_notes` 映射），建完就"消失"。
 * 想补写别的日子，入口在日历视图（点那天）—— 那里是"选日期建日记"的正确位置。
 */
const isSmartFilter = computed(
  () =>
    dailyMode.value ||
    filter.value === ListFilter.FAVORITE ||
    filter.value === ListFilter.ARCHIVED,
)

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

/**
 * 组装列表查询参数（**单一真源**）。
 *
 * 【第四十轮】抽出来是因为 reorder 端点也要同一套"视图身份"参数：服务端用
 * folderId / tagId / tagPrefix / filter / daily / from-to 推导 view_key，
 * 决定这次排序写进**哪个视图**的位置表。若 reorder 只发 `{}`（不带收窄），
 * 服务端会推出 `all` —— 在「工作」文件夹里点"上移"，改的却是全部笔记视图的
 * 顺序，用户的文件夹顺序原地不动。两份参数各写一遍必然漂移，故共用本函数。
 */
function buildQuery(): URLSearchParams {
  const p = new URLSearchParams({ limit: String(PAGE_SIZE) })
  // "全部"不传 filter（后端恒带 is_archived=0 AND deleted_at IS NULL）。
  if (filter.value !== ListFilter.ALL) p.set('filter', filter.value)
  // 【第三十八轮】每日笔记上下文**只有一种正确顺序：按日期**（后端会强制，
  // 这里显式传是为了让 URL 与屏幕一致）。用户的 sort 偏好被临时让位，
  // 退出每日笔记后自动恢复 —— 不修改 sortKey/sortOrder 本身。
  if (dailyMode.value) {
    p.set('sort', 'daily')
    p.set('order', 'desc')
  } else {
    // 4.4.1：中间栏顶部第②行的排序（服务端白名单，见 6.2）。
    if (sortKey.value !== 'updated') p.set('sort', sortKey.value)
    /*
     * 【第三十九轮】手动排序**不传 order**。
     *
     * 服务端对 manual 强制忽略 order（ListNotes 开头归一），传 asc 不会改变
     * 结果；但 URL 里留着它会让"排序只有一条方向"这件事在地址栏上变成可猜的，
     * 用户手改 `order=desc` 后再刷新，界面与 URL 各说各话。
     * 不传 = 这一个维度不存在，比传一个被忽略的值诚实。
     */
    if (sortKey.value !== 'manual' && sortOrder.value !== 'desc') p.set('order', sortOrder.value)
  }
  // 4.4.1：左栏文件夹树 / 标签的收窄（服务端过滤，见 6.2）。
  if (scope.value.folderId !== null) p.set('folderId', String(scope.value.folderId))
  // 有名字一律走 `tagPrefix`（命中整棵子树，含虚拟父节点）；
  // 只有 id 没有名字时（如老代码路径）才退回精确 tagId。
  if (scope.value.tagName !== '') p.set('tagPrefix', scope.value.tagName)
  else if (scope.value.tagId !== null) p.set('tagId', String(scope.value.tagId))
  // 【第三十七轮】每日笔记上下文（后端 ListParams.Daily）。
  if (dailyMode.value) p.set('daily', '1')
  // 5.8.4：热图某天 → "该天创建"的笔记（UTC 时刻边界，见 dateRange 的说明）。
  if (dateRange.value) {
    p.set('from', dateRange.value.from)
    p.set('to', dateRange.value.to)
  }
  return p
}

function query(): string {
  const p = buildQuery()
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

/**
 * 广播"**这一篇的属性变了**"（第七十二轮：本页也是发送方，不只接收方）。
 *
 * 上一版本页只**听**这条事件（编辑器发的），自己移动笔记时什么都不发 ——
 * 于是"在第二栏勾选后批量移动 / 右键移动"，第三栏（编辑器）不更新面包屑，
 * 标题左边的归属停在旧文件夹上，必须刷新网页。用户实测原话："如果通过第二栏
 * 顶部的选择按钮，然后移动……当前打开的笔记标题左边的归属也是没同步。"
 *
 * 为什么不让编辑器去"猜"：它没有理由轮询，也不知道是哪一篇被移动。
 * 同一条事件由**任何一个改动方**发出，才是"同一件事只有一个名字"。
 * 本页自己也在监听它（`onNoteProps`），所以移动后列表会就地摘卡片 / 改字段；
 * 随后的 `reload()` 再从服务端对齐，两者不冲突（前者是即时反馈，后者是真相）。
 */
function notifyNoteProps(d: NotePropsDetail): void {
  window.dispatchEvent(new CustomEvent('gnote:note-props', { detail: d }))
}

/* ── 【第六十七轮】属性面板 → 第二栏的**就地更新** ────────────────────────
 *
 * 用户报的是三件事，其实是一个：在属性面板里改笔记本 / 标签 / 图标，第二栏
 * 不跟着变，"必须刷新页面才显示"。
 *
 * 根因不是列表不会更新，而是**没有人告诉它**：编辑器在属性变更后只广播了
 * `gnote:notes-changed`，而那一条只有左栏（SidebarNav）在听 —— 它要做的是
 * 重拉文件夹树与标签树来刷新**计数**。第二栏（本组件）作为常驻子组件不会
 * 重新挂载（见 router 里"中间栏列表常驻"的说明），于是它手里的 `items`
 * 永远是打开页面那一刻的那一份。
 *
 * ── 行业口径：要不要实时更新？**必须** ────────────────────────────────
 *
 * Notion（移动页面即时从数据库视图消失）、Obsidian（改文件所在目录，文件树
 * 即时移动）、Apple Notes（移出当前文件夹，列表立刻少一条）、Evernote 同理。
 * 反例没有：列表是"某个集合的投影"，集合变了而投影不动，用户会认为操作没生效，
 * 进而重复操作 —— 这正是本次反馈的来源。
 *
 * ── 性能：三类事件、三种代价，不做"一律重拉" ─────────────────────────
 *
 *   · `meta`（图标 / 封面）：**零请求**。只改当前这一条的 `icon` / `cover`
 *     两个字段，Vue 的 keyed diff 只会重绘那一张卡片。
 *   · `folder` / `tags` 且判定为"确定还在列表里"：同样零请求，只改字段。
 *   · 判不准：**一次** `GET /api/notes?...`（≤50 条，与翻页同一个端点），
 *     并且**保持滚动位置**（原地刷新，不是切上下文）。
 *
 * 判不准的情况刻意少：只有在"收件箱视图 + 笔记被移出到无归属"这类**服务端
 * 语义带特例**的地方才问服务端（收件箱把 `folder_id IS NULL` 也算在内，见
 * 后端 `noteService.go` 的收件箱语义说明）。本地的收窄判断只做**能确定的**
 * 那一半，说不准就交给服务端 —— 猜错的代价是"笔记凭空消失"，比多一次请求贵。
 *
 * 高频场景由 150 ms 合并兜住：连点五个标签只会合并成一次刷新。
 */

interface NotePropsDetail {
  uid: string
  /**
   * `trash` 是第七十五轮补的第四种。
   *
   * 前三者（meta / folder / tags）回答"这一篇的**某一面**变了"，
   * `trash` 回答的是"这一篇**从活动列表里出去了**"。
   * 它的判据与视图无关：回收站在本产品里是**独立视图**（TrashView），
   * 不在本组件的筛选上下文里 —— 所以收到即摘，不需要 `stillInScope` 那套
   * 三态判定（那里判的是"还在不在**这个**列表里"）。
   *
   * 为什么必须单独一个 kind，而不是复用 `folder` 或干脆让列表 reload：
   *   · 复用 `folder` 语义不通（回收站不是文件夹），且"全部笔记"视图下
   *     `stillInScope` 对 folder 恒返回 true ⇒ 卡片不会被摘掉，正是本轮的缺陷；
   *   · 整页 reload 会把滚动位置与多选态一起清掉，而用户只是删了一篇。
   *
   * `restore` 是反方向（从回收站恢复）：**不能**据此把卡片加回列表 ——
   * 它可能属于别的文件夹 / 标签，是否命中当前收窄只有服务端知道，
   * 故只触发一次"原地重拉"。
   */
  kind: 'meta' | 'folder' | 'tags' | 'trash' | 'restore'
  metadata?: Record<string, unknown>
  folderId?: number | null
  tags?: { id: number; name: string }[]
}

/** 合并窗口：连点标签 / 连续改属性时只刷一次。 */
const PROPS_MERGE_MS = 150
let propsTimer: number | null = null

function schedulePropsRefresh(): void {
  if (propsTimer !== null) clearTimeout(propsTimer)
  propsTimer = window.setTimeout(() => {
    propsTimer = null
    refreshInPlace()
  }, PROPS_MERGE_MS)
}

/**
 * 原地刷新：重取**当前查询的第一页**，但**不动滚动位置、不清空选择**。
 *
 * 与 `reload()` 的差别只有一处，但很关键：`reload` 是"换了一个浏览上下文"
 * （点另一个筛选 / 文件夹），按行业口径要回到顶部；这里只是"同一批东西里
 * 少了一条 / 多了一条"，用户视线还停在原处，滚回顶部等于把他的位置弄丢。
 *
 * 代价说明：已加载的第 2..N 页会被首屏替换掉（游标分页没有"第 N 页"的概念）。
 * 这是可接受的 —— 触发它的是一个低频动作（改归属），而正确性（列表与服务端
 * 一致）优先于"保留已滚过的页"。`refreshing` 只画一条 2px 进度条，不出现骨架屏。
 */
function refreshInPlace(): void {
  applySortIfViewChanged()
  querySeq += 1
  cursor.value = null
  reachedEnd.value = false
  atCap.value = false
  refreshing.value = true
  void loadMore(true)
}

/**
 * 这一篇**还在不在当前列表里**。
 *
 * 三态：`true` 确定在 / `false` 确定不在 / `null` 判不准（交给服务端）。
 * 只做能确定的那一半判断 —— 见上面"判不准的代价"那段。
 */
function stillInScope(d: NotePropsDetail): boolean | null {
  // 每日笔记 / 热图按日期取，成员资格与 folder、tag 都无关，也不在载荷里
  if (dailyMode.value || dateRange.value) return null
  // 收藏 / 置顶 / 归档：判据是 flag，而载荷里没有 flag ⇒ 一律问服务端
  if (filter.value !== ListFilter.ALL) return null

  const folderScoped = scope.value.folderId !== null
  const tagScoped = scope.value.tagId !== null || scope.value.tagName !== ''

  // 没有任何收窄（"全部笔记"）：归属怎么变都还在这个列表里
  if (!folderScoped && !tagScoped) return true

  if (folderScoped) {
    // 标签变化不改变文件夹归属（两个维度正交）
    if (d.kind !== 'folder') return true
    const f = d.folderId ?? null
    if (f === scope.value.folderId) return true
    /*
     * 移到"未归入"：收件箱（系统文件夹）把 `folder_id IS NULL` 也算成员，
     * 普通文件夹不算 —— 而本地不知道当前这个 id 是不是收件箱。问服务端。
     */
    if (f === null) return null
    return false
  }

  /*
   * 标签收窄：文件夹变化不改变标签归属。
   *
   * 【第六十七轮 · 真缺陷】这里原来写的是 `d.kind !== 'folder'` —— 与本意
   * 「除 folder 外一律不管」正好反过来：它把 `kind === 'tags'` 的载荷本身
   * 也挡在了门外，于是"在标签视图里摘掉当前标签"永远返回 `true`，卡片
   * 不移除。事件与服务端都是对的，唯独这一步把答案吃掉了。
   */
  if (d.kind !== 'tags') return true

  const ids = new Set((d.tags ?? []).map((t) => t.id))
  /*
   * 空载荷（刚摘掉最后一个标签）是**确定性**情形：当前标签一定不在里面。
   * 写成显式返回，不依赖 `[].every() === true` 这种隐式语义 —— 免得下一轮
   * 有人把下面改成 `(d.tags ?? []).every(...)` 之外的写法就悄悄失效。
   */
  if (ids.size === 0) return false
  if (scope.value.tagId !== null && ids.has(scope.value.tagId)) return true
  const prefix = scope.value.tagName
  if (prefix === '') return false
  const names = (d.tags ?? []).map((t) => t.name)
  // 层级标签按前缀命中整棵子树（与服务端 TagPrefix 同一条口径）
  if (names.some((n) => n === prefix || n.startsWith(prefix + '/'))) return true
  /*
   * 名字解析不到就说不准：载荷里带的是 id+name，而 `tags` 字典可能还没加载完
   * （首屏与属性面板并行请求）。此时"没命中"可能只是名字未知，不能据此摘卡片。
   */
  const allKnown = (d.tags ?? []).every((t) => tags.value.some((x) => x.id === t.id))
  return allKnown ? false : null
}

function onNoteProps(e: Event): void {
  const d = (e as CustomEvent<NotePropsDetail>).detail
  if (!d?.uid) return
  const item = items.value.find((n) => n.uid === d.uid)

  if (d.kind === 'meta') {
    if (!item) return // 不在列表里：图标变化不会让它进来
    const m = d.metadata ?? {}
    /*
     * 与后端同一个口径：列表接口是
     * `json_extract(metadata,'$.icon') AS icon`（`noteService.go`），
     * 缺键 / 空串 / 非字符串都要落成 null，否则会渲染出一个空白的图标位。
     */
    item.icon = typeof m['icon'] === 'string' && m['icon'] !== '' ? m['icon'] : null
    item.cover = typeof m['cover'] === 'string' && m['cover'] !== '' ? m['cover'] : null
    return
  }

  /*
   * 【第七十五轮 · 真缺陷】移入回收站 → 卡片必须立刻消失。
   *
   * 用户实测原话："打开一篇笔记，在第三栏顶部的...菜单中将其移入回收站，
   * 第二栏的笔记列表中仍然有这篇笔记，必须刷新页面才没有。"
   *
   * 根因不是列表不会更新，而是**没有人告诉它**：编辑器的 `case 'trash'`
   * 只打了请求、弹了 toast、跳了路由，一条事件都没广播 —— 它之前只补过
   * "文件夹 / 标签变了"的两个出口（见 onFolderChanged / onTagsChanged），
   * 删除这条路是**第三个出口**，当初就漏了。同类的第二个漏点是"合并"
   * （源笔记被软删），一并走 `afterTrash`。
   *
   * 这里刻意**不判视图**：回收站不是本组件的上下文（独立视图），任何活动列表
   * 都不该再有这一篇。摘卡片的同时把可能存在的勾选一起清掉，否则"已选 N 篇"
   * 会包含一条已经不在列表里的记录，之后的批量操作会打到一个已删的 uid 上。
   */
  if (d.kind === 'trash') {
    if (!item) return
    items.value = items.value.filter((n) => n.uid !== d.uid)
    if (selected.value.has(d.uid)) {
      const s = new Set(selected.value)
      s.delete(d.uid)
      selected.value = s
    }
    return
  }

  /*
   * 从回收站恢复：方向相反，语义也不同 —— 这一篇**可能**要回到当前列表，
   * 但"它属于哪个文件夹 / 打了什么标签"只有服务端知道（载荷里没有）。
   * 判不准就问一次（保持滚动位置），不猜。
   */
  if (d.kind === 'restore') {
    if (!item) schedulePropsRefresh()
    return
  }

  const keep = stillInScope(d)
  if (!item) {
    // 不在列表里：只有"可能刚进来"才值得问一次服务端（判不准 ⇒ 问）
    if (keep !== false) schedulePropsRefresh()
    return
  }
  if (keep === true) {
    // 确定还在：就地改字段，零请求
    if (d.kind === 'folder') item.folderId = d.folderId ?? null
    if (d.kind === 'tags') {
      // 载荷只带 id+name（颜色是标签自己的属性，与"这篇打了哪些标签"无关）：
      // 已存在的引用保留原色，新出现的暂时留空，等下次拉列表时由服务端补齐。
      const prev = item.tags
      item.tags = (d.tags ?? []).map((t) => ({
        id: t.id,
        name: t.name,
        color: prev.find((x) => x.id === t.id)?.color ?? '',
      }))
    }
    return
  }
  if (keep === false) {
    // 确定离开：立刻摘掉，不等服务端 —— 用户刚做的动作，反馈必须是即时的
    items.value = items.value.filter((n) => n.uid !== d.uid)
    return
  }
  // 判不准：以服务端为准（保持滚动位置）
  schedulePropsRefresh()
}

function reload(): void {
  // 【第四十一轮】切到新视图时先把它记住的排序应用回来，再发请求 ——
  // 必须在 buildQuery 之前，否则第一次请求会用上一个视图的排序键。
  applySortIfViewChanged()
  querySeq += 1
  cursor.value = null
  reachedEnd.value = false
  atCap.value = false
  selected.value = new Set()
  refreshing.value = true
  /*
   * 【第三十六轮】换上下文（筛选 / 文件夹 / 标签 / 日期）时**回到列表顶部**。
   *
   * 不重置滚动位置的后果很具体：从"全部笔记"（已滚到第 300 条）点某个标签，
   * 新列表只有两条，浏览器把 `scrollTop` 钳到 0 —— 这一步没问题；但两个
   * **都够长**的上下文之间切换（全部 ⇄ 收藏，各有几百条）时，视口会停在
   * 一个"用户从未读过"的中段位置，看起来就像列表内容没换。
   *
   * 行业口径一致（Evernote / Bear / Apple Notes / 邮件客户端）：切换集合是
   * 一次**新的浏览**，回到顶部；只有"加载更多 / 原地刷新"才保持位置。
   */
  if (listEl.value) listEl.value.scrollTop = 0
  notifyNotesChanged()
  void loadMore(true)
}

/**
 * 【第五十四轮】底栏「列表」键的**第二次点击** = 回到列表顶部。
 *
 * 用户原话："首页底部的最左边一个列表似乎点了没用，也不能点，一直处于激活
 * 状态，看看这个功能是无用呢？还是占位的？"
 *
 * 它不是占位：`列表` 是 tab bar 的"一级页面"位置，手机上进笔记详情页之后
 * 底栏不渲染，回列表就靠它。**但它当时确实是个无效点击**：
 * `goList()` 里的守卫是 `if (route.path !== '/') push('/')` —— 已经在首页时
 * 什么都不做，而底栏在首页上又恰好高亮着它。用户看到的是"一个高亮、能按、
 * 按了没反应"的按钮。
 *
 * 行业口径（iOS HIG 的 tab bar、Material 3 的 navigation bar、Apple Notes /
 * Twitter / Instagram 移动端）：**再次点击当前 tab = 回到该 tab 的根/顶部**。
 * 这条是有意义的 —— 列表可以滚到第 300 条，而底部那个键是用户手边最容易够到的
 * "回到起点"。
 *
 * 滚动容器在本组件（`listEl`），底栏在 App 层，故用一次自定义事件转达
 * （与 `gnote:open-folder` 同一条既有做法，不为一个滚动动作引入共享状态）。
 */
function scrollListToTop(): void {
  const el = listEl.value
  if (!el) return
  // 已经在顶部时不做任何事：平滑滚动到一个相同位置会白跑一帧动画，还会把
  // "点了没反应"这个观感重新带回来。
  if (el.scrollTop <= 0) return
  const reduce = window.matchMedia?.('(prefers-reduced-motion: reduce)').matches === true
  el.scrollTo({ top: 0, behavior: reduce ? 'auto' : 'smooth' })
}

/*
 * 【第三十六轮】两个筛选源**合并成一个 watch**。
 *
 * 分开写时，`setScope` 若同时改动 filter 与 scope（见下方"换上下文归零"），
 * 会连续触发两次 `reload` ⇒ 两次 `/api/notes` 请求。`querySeq` 能保证结果
 * 正确（先发的被丢弃），但白付一次往返，且在慢网络下会看到刷新条闪两次。
 * 数组源 + `deep` 把同一 tick 内的多次变更合并成一次回调。
 */
watch([filter, scope, dailyMode], reload, { deep: true })

function setFilter(f: ListFilter): void {
  /*
   * 【第三十七轮】留一个"同筛选值但要退出每日笔记"的出口。
   *
   * 在每日笔记里点「全部笔记」时 `filter` 本来就是 ALL —— 若照旧的
   * `filter === f` 直接 return，这次点击会被吞掉，界面停在每日笔记，
   * 用户会认为"点全部笔记没反应"。
   */
  if (filter.value === f && !dailyMode.value) return
  // 【第二十五轮】切换筛选 = 切换列表上下文 ⇒ 多选态作废（见 exitSelectMode）。
  exitSelectMode()
  dailyMode.value = false
  filter.value = f
}

/**
 * 【第三十七轮】切进 / 退出「每日笔记」上下文（侧栏「今日笔记」的入口）。
 *
 * 所有变更写在同一个 tick 里：合并后的 watch 只发**一次** `/api/notes?daily=1`。
 */
function setDaily(on: boolean): void {
  if (dailyMode.value === on) {
    /*
     * 【第四十四轮】**已经在这个上下文里时再点一次 = 刷新**。
     *
     * 旧实现直接 return，于是"在日历里建了今天的日记 → 回来点「每日笔记」"
     * 什么都不会发生（`dailyMode` 没变、没有 reload），用户必须点别的入口绕一圈
     * 才能看到刚建的那篇 —— 这正是用户实测报的"必须点第一栏的每日笔记，
     * 第二栏才刷新出刚才创建的笔记"。
     *
     * 同一个入口点两次的语义在导航里是通用的：第二次是"再取一次"（Apple Notes
     * 点当前文件夹、浏览器点当前标签的地址栏都是刷新），不是"取消"。
     */
    if (on) {
      reload()
      void loadOnThisDay()
    }
    return
  }
  exitSelectMode()
  if (on) {
    // 每日笔记与文件夹 / 标签收窄互斥（见 dailyMode 的说明）。
    if (scope.value.folderId !== null || scope.value.tagId !== null || scope.value.tagName !== '') {
      scope.value = { folderId: null, tagId: null, tagName: '' }
    }
    if (filter.value !== ListFilter.ALL) filter.value = ListFilter.ALL
  }
  dailyMode.value = on
}

// 侧栏据此维护「今日笔记」的选中态：它是一个**位置**（现在第二栏显示的是
// 每日笔记列表），不再是"点一下就走"的动作。
watch(dailyMode, (v) => {
  window.dispatchEvent(new CustomEvent('gnote:daily-scope', { detail: { active: v } }))
  void loadOnThisDay()
})

// ── 每日笔记的回顾结构：平铺时间线 + 往年今天（第七十一轮定稿）──────────
//
// 用户口径（原话，第七十一轮）：「每日笔记对应的第二栏笔记列表，当前的组织
// 形式仍不合理，我觉得还不如同全部笔记那样全部列出来，现在这个折叠按钮体验
// 不好，不合理的……实在不行就同其它的如全部笔记也好，收件箱也好，做的一样。」
//
// 行业口径（本轮重新核对，**推翻**第四十一轮的"按月分组 + 折叠"判断）：
//   · Obsidian：每日笔记就是**普通笔记文件**，列表就是文件列表 / 日历插件，
//     没有"按月折叠"这一层；
//   · Logseq / Roam：Journal 是**一条连续时间线**，日期即条目、向下无限滚，
//     同样不折叠 —— 时间线的语义是"往下翻我写过什么"，折叠与它相反；
//   · Day One（最贴近"日记回顾"的产品）：日历 + 时间线，**没有月折叠**，
//     但它有 "On This Day"（往年今天）—— 那才是每日笔记真正的回顾能力，
//     因此本轮**保留**它；
//   · Apple Notes / Bear / Notion：列表平铺，最多做"不可点"的日期分段标题。
// 结论：**折叠是这一层里唯一没有行业对应的交互**，而它恰好让每次回顾都多付
// 一次点击。故删除"月标题 + 折叠"，改为与「全部笔记 / 收件箱」**同构**的平铺
// 列表（卡片自带映射日期，见 NoteCard 的 `daily-date`），只保留往年今天。
//
// 为什么不做成"分组但不可折叠"（Apple Notes 那种分段标题）：标题要占一整行，
// 而它提供的信息（"这是哪个月"）卡片上的日期已经给了；更关键的是它会破坏
// **同构** —— 同一份列表在两种上下文里长得不一样，是这一栏反复出问题的根源
// （样式规则、骨架屏、空态、选中态全部要各写一套）。

/** 本地今天（`YYYY-MM-DD`）。只用"月-日"，不参与服务端的日期归属判定。 */
function localToday(): string {
  const d = new Date()
  const p = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}`
}

/** 「往年今天」的行（同月同日、往年）。 */
const otdRows = ref<DailyRow[]>([])
/** 「往年今天」的日期文案（`10 月 25 日`）。 */
const otdDateLabel = computed(() => {
  const [, m, d] = localToday().split('-')
  return `${Number(m)} 月 ${Number(d)} 日`
})

/**
 * 拉「往年今天」。
 *
 * **失败就整条不显示**（置空，不弹错）：它是回顾的增强信息，不是列表能否
 * 使用的前提；为它弹一个错误条会把"日记列表能看"这件事也搞得不干净。
 * 只在**进入每日笔记上下文时**拉一次 —— 它统计的是"往年"，本次会话里不会变。
 */
async function loadOnThisDay(): Promise<void> {
  if (!dailyMode.value) {
    otdRows.value = []
    return
  }
  try {
    otdRows.value = await onThisDayRows(localToday())
  } catch {
    otdRows.value = []
  }
}

/**
 * 【第七十一轮】**删除了"按月分组 + 折叠"这一层**（理由见文件上方的行业口径）。
 *
 * 模板因此直接 `v-for="n in items"` 渲染卡片 —— 与「全部笔记 / 收件箱」**同一段
 * 渲染代码、同一套样式规则**。这正是本轮的目的：同一份列表在两种上下文里长得
 * 不一样时，样式 / 骨架屏 / 空态 / 选中态都得各写一套，而那份差异没有用户价值。
 *
 * 日期没有丢：卡片通过 `daily-date` 拿到映射日期，这正是 Logseq / Roam 的
 * Journal 列表给日期的方式（条目自带日期，而不是靠分组带）。
 */


/** 打开一篇往年今天的日记（预览态即可：那是"看"，不是"补写"）。 */
function openOnThisDay(r: DailyRow): void {
  void router.push({ path: `/note/${r.uid}` })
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
//
// 【第三十九轮】`SortOption` / `SORT_OPTIONS` 移到下方"4.4.1 中间栏顶部第②行：
// 排序"一节（与 sortKey / sortOrder / pickSort 同处）—— 手动排序加进来后，
// 排序的全部定义（类型、选项表、当前值、选择动作）必须只有一处真源，
// 分居文件两处必然漏改（第 34 轮判据滞后就是这么来的）。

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

/*
 * 【第五十四轮】一级菜单项：**一次点击就要展开二级**。
 *
 * 用户原话："点击顶部的 ... 按钮，会弹出一级菜单如 排序方式，展示方式，这个
 * 一级菜单必须要点击两下才能弹出对应的二级菜单，这个体验不好，请修正。"
 *
 * 根因比"两个处理器打架"更绕一层 —— 一条点击链上有**三个**写 `barSub` 的地方：
 *
 *   ① 组上的 `@mouseenter`（悬停展开）；
 *   ② 按钮上的 `@focus`（键盘展开）；
 *   ③ 按钮上的 `@click`（切换）。
 *
 * 触屏点一次的顺序是 `pointerdown → focus → mouseenter(合成) → click`。
 * 于是 ② 或 ① 先把 `barSub` 置成 'sort'，紧接着 ③ 发现"已经展开了"就切回
 * null —— 净效果为零，用户必须点第二下（第二下不再有 focus/enter）。
 * 桌面端看不出来：鼠标一直悬停着，①已经展开，用户根本不会去点。
 *
 * 修法两条，缺一不可：
 *   · `focus` 加守卫：pointerdown 先于 focus，标记立起时 focus 不展开
 *     （否则只删 `@focus` 会毁掉键盘可达性 —— Tab 进父项就该展开子菜单）；
 *   · `click` 认识"本次交互已经由 hover 展开过"：那就**保持展开**而不是切换
 *     （否则每一次点按都先把悬停展开的东西关掉，正是那个"点两下"）。
 *
 * 保留切换语义：指针没有制造过展开时，再点一次仍然收起（触屏需要一个不依赖
 * 遮罩的撤回方式）。
 */
let submenuByPointer = false
let submenuHoverOpened = false
function onSubmenuParentDown(): void {
  submenuByPointer = true
}
function onSubmenuParentFocus(kind: 'sort' | 'view'): void {
  if (submenuByPointer) return
  barSub.value = kind
}
function onSubmenuGroupEnter(kind: 'sort' | 'view'): void {
  if (barSub.value === kind) return
  barSub.value = kind
  // 记录"这次展开是悬停/合成 enter 带来的"，随后的 click 据此保持展开。
  submenuHoverOpened = true
}
function onSubmenuParentClick(kind: 'sort' | 'view'): void {
  submenuByPointer = false
  if (submenuHoverOpened) {
    submenuHoverOpened = false
    barSub.value = kind
    return
  }
  barSub.value = barSub.value === kind ? null : kind
}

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
  // 两个交互标记同时复位：留着上一次的 true 会让下一次点击"保持展开"而不是切换。
  if (!barMenuOpen.value) {
    barSub.value = null
    submenuByPointer = false
    submenuHoverOpened = false
  }
}

/**
 * 菜单里"当前项打勾"的判据。
 *
 * 【第三十九轮】抽成函数而不是在模板里写两遍 `sortKey === o.key && ...`：
 * 手动排序没有方向，比它要多一个 `o.order === undefined` 分支，而模板里
 * 同样的表达式出现两次（aria-checked 与 ✓ 文本）—— 复制两遍的判断，
 * 改一处漏另一处时界面会"显示打着勾、实际选的是另一项"。
 */
function sortActive(o: SortOption): boolean {
  return sortKey.value === o.key && (o.order === undefined || sortOrder.value === o.order)
}

function pickSort(o: SortOption): void {
  if (sortActive(o)) {
    barSub.value = null
    return
  }
  sortKey.value = o.key
  // manual 没有方向：把 order 归一成 asc，让"当前项"判断与 URL 入站都只有
  // 一个答案（不改成 asc 的话，上次用过的 desc 会让 tick 判错一次）。
  sortOrder.value = o.order ?? 'asc'
  // 【第四十一轮】记住"这个视图选了这个排序"（切走再回来仍是它）。
  writeSortStore(sortViewKey.value, { key: sortKey.value, order: sortOrder.value })
  barSub.value = null
  reload()
}

function pickView(k: Density): void {
  setMode(k)
  barSub.value = null
}

// ── 【第四十一轮】「导入到此」：在容器里直接导入 ────────────────────────
//
// 行业口径：导入的目标要先有，再选文件（Apple Notes 在侧栏选中文件夹后
// File → Import；Joplin 导入到当前选中的笔记本）。本系统原来只有"导入 / 导出"
// 那一页一个入口，且固定落收件箱 —— 用户想往「工作」里批量放一批 .md，
// 只能先导入、再一辆辆移动。
//
// 入口放在**容器上下文**的 ⋯ 菜单里（文件夹 / 收件箱）：标签与聚合视图不显示，
// 因为"导入到某个标签"不是一个可达状态（导入进来的笔记本来就没有标签）。
const importHereInput = ref<HTMLInputElement | null>(null)
const importingHere = ref(false)

/** 当前上下文可作导入落点的文件夹 id（标签 / 聚合视图下为 null）。 */
const importHereFolderId = computed(() =>
  scope.value.folderId !== null ? scope.value.folderId : null,
)

function openImportHere(): void {
  barMenuOpen.value = false
  importHereInput.value?.click()
}

type ImportJobLite = {
  status: string
  error?: string
  notes: { total: number; created: number; skipped: number } | null
}

async function onImportHere(ev: Event): Promise<void> {
  const input = ev.target as HTMLInputElement
  const picked = input.files ? Array.from(input.files) : []
  input.value = ''
  const folderId = importHereFolderId.value
  if (picked.length === 0 || folderId === null) return
  importingHere.value = true
  try {
    const fd = new FormData()
    for (const f of picked) fd.append('files', f)
    // 默认口径与导入面板**逐字一致**（第四十二轮）：只收录随包的本地资源、
    // 不转第三方语法、不从正文猜标签。
    //
    // 这个入口没有选项面板（它是"先有落点再选文件"的快捷路径），所以必须
    // 与服务端缺省完全对齐 —— 否则同一个动作从两个入口做出来的结果不同，
    // 用户会以为是 bug。要改口径就改服务端默认值，别只改这里。
    const qs = new URLSearchParams({ assetPolicy: 'local', cleanup: 'off', inlineTags: 'off',
      folderId: String(folderId) })
    const r = await api.post<{ jobId: string }>(`/api/import?${qs.toString()}`, fd, { headers: {} })
    // 说清"这个入口用的是最简设置" —— 它没有选项面板，用户有权知道刚才
    // 到底做了什么（哪些附加处理没做），否则会以为"导入把格式弄丢了"。
    notify('已按最简设置开始导入（不转语法、不改正文，只收随包资源）')
    // 轮询到终态：最多约 2 分钟（2000 个小文件足够），超时就不再等。
    for (let i = 0; i < 140; i++) {
      await new Promise((res) => window.setTimeout(res, 800))
      let job: ImportJobLite | null = null
      try {
        job = await api.get<ImportJobLite>(`/api/import/${r.jobId}`)
      } catch {
        break
      }
      if (job === null) break
      if (job.status === 'done' || job.status === 'failed' || job.status === 'cancelled') {
        if (job.status === 'done' && job.notes) {
          notify(`导入完成：新建 ${job.notes.created} 篇（共 ${job.notes.total} 篇）`)
        } else {
          notify(`导入未完成：${job.error || job.status}`)
        }
        reload()
        return
      }
    }
    notify('导入仍在进行，可到「导入 / 导出」页查看进度')
  } catch (e) {
    notify(`导入失败：${e instanceof Error ? e.message : '未知错误'}`)
  } finally {
    importingHere.value = false
  }
}

// ── 【第四十三轮】「导出此视图」：在容器里直接导出 ──────────────────────
//
// 与「导入到此」成对：导入的目标要先有，导出的范围也该是**你正看着的那个东西**。
// 行业口径：Apple Notes 导出跟着侧栏当前文件夹走，Joplin 导出当前笔记本 ——
// 用户不需要在导出页里重新拼一遍"我刚才筛的是什么"。
//
// 逐档对应（与后端 ResolveExportNotes 的 scope 一一对应）：
//   收件箱 → inbox    （= 系统文件夹 + 未归入，排除每日笔记，与列表口径同源）
//   文件夹 → folder   （递归含子孙）
//   标签   → tag
//   收藏   → favorite
//   归档   → archived
//   每日   → daily
//   其余   → all
//
// 多选态下优先导"所选"（`ids`）：此时用户的注意力在那几个勾上，导出整个视图
// 会明显不是他要的东西。
// 收件箱 = 系统文件夹，它的列表口径是「等于它 或 未归入」并排除每日笔记，
// 与普通文件夹（严格相等 + 递归子孙）**不是一回事**。导出必须用 `scope=inbox`
// 才对得上用户此刻看到的那些笔记 —— 用 `scope=folder&id=收件箱id` 会漏掉
// `folder_id IS NULL` 那批，而它们正是收件箱里最多的东西。
const isInboxScope = computed(
  () => scope.value.folderId !== null && scopeFolderName.value === '收件箱',
)

// 与导入页同一个理由：不能把 http 链接交给系统下载器。
//
// 【第四十五轮】这里原来也是 `<a href="/api/export?…" download>` —— 用户实测
// 被迅雷抢走、文件名退化成 `export.txt`、浏览器那条报"下载不下来"。改走
// `downloadFile`（fetch → Blob → `a.download="notes-export-YYYYMMDD.zip"`），
// 完整论证见 `api/client.ts` 的 `downloadFile` 注释。
async function exportViewNow(): Promise<void> {
  barMenuOpen.value = false
  const qs = new URLSearchParams({ mode: 'archive' })
  if (selectMode.value && selectedCount.value > 0) {
    const ids = items.value.filter((n) => selected.value.has(n.uid)).map((n) => n.id)
    if (ids.length === 0) {
      notify('请先勾选笔记')
      return
    }
    qs.set('scope', 'ids')
    qs.set('ids', ids.join(','))
  } else if (isInboxScope.value) {
    qs.set('scope', 'inbox')
  } else if (scope.value.folderId !== null) {
    qs.set('scope', 'folder')
    qs.set('id', String(scope.value.folderId))
  } else if (scope.value.tagId !== null) {
    qs.set('scope', 'tag')
    qs.set('id', String(scope.value.tagId))
  } else if (dailyMode.value) {
    qs.set('scope', 'daily')
  } else if (filter.value === ListFilter.FAVORITE) {
    qs.set('scope', 'favorite')
  } else if (filter.value === ListFilter.ARCHIVED) {
    qs.set('scope', 'archived')
  } else {
    qs.set('scope', 'all')
  }
  try {
    // `/api/exports/download` 而非 `/api/export`：后者会被迅雷按「第一段路径 =
    // export」拦成 204，见 `internal/routes/router.go` 的实测记录。
    await downloadFile(`/api/exports/download?${qs.toString()}`, exportZipFallbackName())
    notify('导出完成，已开始下载 ZIP 文件')
  } catch (e) {
    notify(`导出失败：${e instanceof Error ? e.message : '未知错误'}`)
  }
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
  // 提示同理：它说的是"这一次选择态"的状态，退出即失效（见 selectError）。
  selectError.value = ''
}

/**
 * 【第二十五轮】**退出多选态**（导航切换时调用）。
 *
 * 用户实测：在「全部笔记」里点「选择」→ 选一篇 → 不点「完成」→ 点左栏
 * 「收藏」→ 第二栏换了内容，「选择」按钮却仍停在"退出多选"的按下态
 * （已选 0 篇）—— 界面与状态两套真源，且下一屏的批量操作会作用到
 * "上一篇列表"的遗留语义上。
 *
 * 行业口径（Gmail / Apple Photos / 访达文件管理器一致）：多选态**属于
 * 当前列表上下文**，切换上下文（筛选 / 收窄 / 日期）即退出，选中集作废。
 * 批量操作执行后**不退出**（Gmail 同）：此时用户往往还要接着操作下一批。
 */
function exitSelectMode(): void {
  // 提示必须先清：`early return` 的分支（已退出且无选中）同样要清 ——
  // "没勾选就点移动 → 点完成" 正是这条分支：`selectMode` 本来就是 false
  // （用户还没进多选？不是），而 selectError 已经写进去了。
  selectError.value = ''
  if (!selectMode.value && selected.value.size === 0 && anchorUid.value === null) return
  selectMode.value = false
  selected.value = new Set()
  anchorUid.value = null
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

/**
 * 【第三十七轮】批量目标的候选列表**每次打开弹窗前现拉**。
 *
 * 原先 `folders` / `tags` 只在 `onMounted` 拉一次，而左栏新建文件夹走的是
 * SidebarNav 自己的 `loadTree()` —— 两处各存一份缓存、互不通知。于是
 * "在左栏新建子文件夹 → 回列表选笔记 → 移动到…"的弹窗里**看不到刚建的那个**，
 * 必须 F5 才出现（用户实测）。这不是渲染问题，是**目标列表是旧的**。
 *
 * 行业口径（Notion 的 Move to、Evernote 的 Move note）：候选集在弹窗打开时
 * 现查 —— 目标列表是一次性数据，缓存它没有任何收益（一次 `GET /api/folders/tree`
 * 走主键/整表扫描，几十行，~1ms），却必然与"刚建的那个"漂移。
 *
 * 失败时不阻断：保留上一次的候选（比空列表好），错误由 `loadBatchTargets`
 * 内部吞掉并降级成空数组的逻辑处理。
 */
async function refreshBatchTargets(): Promise<void> {
  await loadBatchTargets()
}

async function openBatchPicker(kind: BatchKind): Promise<void> {
  if (selectedCount.value === 0) {
    selectError.value = '请先勾选笔记，再执行批量操作'
    return
  }
  await refreshBatchTargets()
  if (kind === 'batchMove') {
    if (folders.value.length === 0) {
      // 控件不可用时给出**理由**，而不是让它消失（4.12 同款要求）。
      selectError.value = '暂无文件夹，请先新建文件夹'
      return
    }
    openPicker(kind, '移动到…', folders.value.map((f) => ({ key: String(f.id), text: f.name })))
  } else {
    if (tags.value.length === 0) {
      selectError.value = '暂无标签，请先新建标签'
      return
    }
    openPicker(kind, '添加标签', tags.value.map((t) => ({ key: String(t.id), text: t.name })))
  }
}

function toggleSelect(uid: string): void {
  // 选中集一变化，上一次"请先勾选 / 已达上限"就作废（见 selectError）。
  selectError.value = ''
  const s = new Set(selected.value)
  if (s.has(uid)) s.delete(uid)
  else if (s.size < MAX_SELECT) s.add(uid)
  // 达上限时静默忽略会让用户以为点击失效，故给出提示。
  else selectError.value = `最多选择 ${MAX_SELECT} 篇`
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
  selectError.value = ''

  const s = new Set(selected.value)
  if (mode === 'toggle') {
    if (s.has(uid)) s.delete(uid)
    else if (s.size < MAX_SELECT) s.add(uid)
    else {
      selectError.value = `最多选择 ${MAX_SELECT} 篇`
      return
    }
  } else {
    const picked = rangeTo(uid)
    // 区间一次性加入时同样受 200 上限约束；截断要提示，不能静默。
    const room = MAX_SELECT - s.size
    if (picked.length > room) {
      selectError.value = `最多选择 ${MAX_SELECT} 篇，本次区间已截断`
      picked.length = Math.max(0, room)
    }
    for (const u of picked) s.add(u)
  }
  selected.value = s
  anchorUid.value = uid
}

function selectAll(): void {
  selectError.value = ''
  // 4.3.2：达到上限时"全选"自动截断并提示。
  const capped = items.value.slice(0, MAX_SELECT)
  selected.value = new Set(capped.map((n) => n.uid))
  if (items.value.length > MAX_SELECT) {
    selectError.value = `已选至上限 ${MAX_SELECT} 篇（当前筛选结果共 ${items.value.length} 篇）`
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
  // 4.10：**收件箱**的空态必须引导快速捕获 —— 这个文件夹里的内容只可能来自
  // `Alt+Q`（或移动端长按 FAB），不写这句话用户会以为收件箱坏了。
  if (scope.value.folderId !== null && scopeFolderName.value === '收件箱') {
    return '还没有快速捕获的内容，按 Alt+Q 试试'
  }
  if (scope.value.folderId !== null) return '这个文件夹还没有笔记'
  if (scope.value.tagId !== null) return '这个标签下还没有笔记'
  /*
   * 【第三十七轮】每日笔记的空态。
   *
   * 这个列表**恒不为空**（点侧栏入口本身就 `POST today` 建了一篇），所以它
   * 只在"用户手动删光了所有日记"或接口异常时出现；文案指向产生方式即可。
   */
  if (dailyMode.value) return '还没有每日笔记'
  /*
   * 【第二十五轮】收藏 / 归档是**智能列表**（内容由笔记标记决定），它们的
   * 空态与"筛选无结果"是两件不同的事，文案必须分开：
   *   · 旧文案"无匹配笔记，试试清空筛选"暗示"你设了筛选、清掉就好"——
   *     而用户什么都没设，只是还没收藏过任何笔记。按这句话去找"筛选"
   *     在哪，只会更困惑（用户实测把这种空态描述成"第二栏没有切换"）；
   *   · 新文案直接说清**这个视图是什么、怎么产生第一条**，行业口径
   *     （Apple Reminders 的"已标记"、Apple Mail 的智能邮箱空态）同此：
   *     一句说明 + 一个产生方式的提示，不放按钮。
   */
  if (filter.value === ListFilter.FAVORITE) return '还没有收藏的笔记'
  if (filter.value === ListFilter.ARCHIVED) return '还没有归档的笔记'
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
 * 【第二十五轮】空态的**第二句**：怎么产生第一条。
 *
 * 只给智能列表（收藏 / 归档）—— 这两处旧文案被用户读成"第二栏没有切换"，
 * 根源是空态没有告诉用户"这个视图是干嘛的、怎么往里放东西"。
 * 文件夹 / 标签收窄态不配这句：顶部那枚常驻「新建」就是它的主操作
 * （且建在当前收窄作用下），再写一句"去新建"是同一信息第二处真源。
 */
const emptyHint = computed(() => {
  if (loading.value || !loadedOnce.value || items.value.length > 0) return ''
  if (dailyMode.value) return '点左侧「每日笔记」，或到日历视图点任意一天'
  if (filter.value === ListFilter.FAVORITE) return '在笔记卡片或编辑器里点星标，即可加入收藏'
  if (filter.value === ListFilter.ARCHIVED) return '在右键菜单选择「归档」，即可移入归档'
  return ''
})

/**
 * 5.13 / 15.4「第 3 批补充」：首次使用（全部筛选下确认为零篇）显示欢迎引导，
 * 而不是一行占位文案。
 *
 * 【第六轮代码审查补录】**收窄态下不得显示欢迎引导**：用户库里有笔记，
 * 只是这个文件夹 / 标签是空的，此时弹"创建第一篇笔记"是错的。
 */
const showWelcome = computed(
  () =>
    emptyText.value !== '' &&
    filter.value === ListFilter.ALL &&
    !isScoped.value &&
    // 【第三十七轮】每日笔记的"空"不是"库是空的"：这里不该弹欢迎引导
    // （它的主操作是"去写今天"，不是"创建第一篇笔记"）。
    !dailyMode.value,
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
/**
 * 22 字符 base64url（16 字节随机），与 1.3 / 5.17.3 的 uid 规格一致。
 *
 * 【M3 第 5 批】实现已提取到 `state/uid.ts`（编辑器、快速捕获共用同一份），
 * 此处不再保留第二份 —— 两处各自生成的随机算法一旦有一处漏了 `=` 裁剪或
 * 用了非 url-safe 字母表，就会出现"有的入口建的 uid 后端拒收"这类
 * 只在特定入口复现的问题。
 */
const generateUid = uidGenerate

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
    const folderId = await createFolderTarget()
    const body: Record<string, unknown> = { uid: offlineDraftUid, title: '', content: '' }
    if (folderId !== null) body.folderId = folderId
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

// ──【M3 第 5 批】4.11 模板管理的应用入口：新建笔记 → "从模板" ──────────
//
// 5.2.4 的四个变量，**替换时机 = 用户选择模板新建笔记时，前端立即替换**，
// 且只替换一次（不把模板来源写进正文，来源记 `metadata.templateId`）：
//
//   | 变量        | 替换值                                              |
//   |-------------|-----------------------------------------------------|
//   | `{{date}}`  | 当前**用户时区**日期 `YYYY-MM-DD`                    |
//   | `{{time}}`  | 当前**用户时区**时间 `HH:mm:ss`                      |
//   | `{{title}}` | 笔记标题；**标题为空时保留占位符**（用户还可回填）    |
//   | `{{folder}}`| 文件夹名取路径**最后一段**；**新建时无文件夹 → 空串** |
//
// 为什么 `{{title}}` 空标题时保留占位符而 `{{folder}}` 替换为空串：标题是
// "之后还要填的东西"，留着占位符正好提示用户这里该填什么；文件夹是"建的时候
// 就定了的"，没有就是没有，留一个 `{{folder}}` 在正文里只会让用户以为渲染坏了。
const templatePickerOpen = ref(false)

/*
 * ──【第七十七轮】「新建」与「从模板新建」合并成一枚**分体按钮** ──────────
 *
 * 用户原话："第二栏顶部 + 按钮旁边有个从模板创建的按钮，这个排布不合理，
 * 应当合为一个按钮，然后弹出下拉菜单选择创建空白还是从模板创建，这个请评审下，
 * 参考专业的笔记软件，看看这一块要如何调整才最优。"
 *
 * ── 为什么不是"一个纯菜单按钮" ────────────────────────────────────────
 *
 * 纯菜单按钮（点开才出现两个选项）会让**最高频的动作多付一次点击**：新建空白
 * 笔记是这一栏每天点最多的东西，行业里没有任何一家把它藏进菜单。所以取
 * Material 3 的 **split button**（分体按钮）：主段直接执行默认动作，尾段
 * 一枚小三角展开同族的其它动作。M3 对它的定义就是"一个动作 + 一组变体"，
 * 并明确要求变体不得与主操作同权重。
 *
 * 之所以能把原先两枚并列按钮改成它：两者的关系本来就是"同一件事的两种开始
 * 方式"（建一篇笔记），并列摆着会让用户以为它们是两个不同的功能，而它们共用
 * 同一个 `creating` 锁、同一个归属规则、同一个建完跳转 —— 本来就是一枚按钮。
 *
 * ── 为什么菜单项里还要有一条"新建空白笔记" ────────────────────────────
 *
 * 菜单一旦只放"从模板新建…"，它的语义就退化成"模板入口"，用户点开前不知道
 * 里面有什么。两条并列写全，菜单自己说明"这一族动作有哪两个"，这也正是
 * M3 split button 菜单的推荐内容（默认动作 + 变体）。
 *
 * 分体按钮的层级与定位复用 `PanelPopover`（属性面板那套锚定浮层）：它已经解决
 * 了"祖先 overflow 裁剪""fixed 在 contain 祖先里失效""下方放不下向上翻"三件事，
 * 菜单没有理由再造一套。
 */
const createMenuOpen = ref(false)
/** 尾段按钮既是开关也是浮层锚点 —— 它必须常驻（见 PropertyPanel 的同一教训）。 */
const createCaretBtn = ref<HTMLButtonElement | null>(null)
const createMenuAnchor = ref<HTMLElement | null>(null)

function toggleCreateMenu(): void {
  if (creating.value) return
  if (createMenuOpen.value) {
    createMenuOpen.value = false
    return
  }
  createMenuAnchor.value = createCaretBtn.value
  createMenuOpen.value = true
}

function closeCreateMenu(): void {
  createMenuOpen.value = false
}

function onCreateBlank(): void {
  createMenuOpen.value = false
  void createNoteInScope()
}

function onCreateFromTemplate(): void {
  createMenuOpen.value = false
  templatePickerOpen.value = true
}

/** 5.2.4：取文件夹路径的最后一段（`GET /api/folders/:id/path`，root → leaf）。 */
async function folderNameOf(id: number): Promise<string> {
  try {
    const r = await api.getList<{ name: string }[]>(`/api/folders/${id}/path`)
    const arr = (r as { data?: { name: string }[] }).data ?? []
    return arr.length > 0 ? arr[arr.length - 1].name : ''
  } catch {
    // 取不到路径不阻断新建：`{{folder}}` 退化为空串（与"无文件夹"同口径）。
    return ''
  }
}

function pad2(n: number): string {
  return String(n).padStart(2, '0')
}

/**
 * 5.2.4 变量替换。
 *
 * 用 `String.prototype.replace` + 全局正则一次扫完：模板正文里同一变量可能出现
 * 多次（如正文标题与页脚各一个 `{{date}}`），逐个 `indexOf` 替换会漏。
 */
function applyTemplateVars(raw: string, title: string, folder: string): string {
  const now = new Date()
  const date = `${now.getFullYear()}-${pad2(now.getMonth() + 1)}-${pad2(now.getDate())}`
  const time = `${pad2(now.getHours())}:${pad2(now.getMinutes())}:${pad2(now.getSeconds())}`
  return raw
    .replace(/\{\{date\}\}/g, date)
    .replace(/\{\{time\}\}/g, time)
    .replace(/\{\{title\}\}/g, title !== '' ? title : '{{title}}')
    .replace(/\{\{folder\}\}/g, folder)
}

async function createFromTemplate(t: Template): Promise<void> {
  if (creating.value) return
  templatePickerOpen.value = false
  creating.value = true
  const uid = generateUid()
  try {
    // 与 createNoteInScope 同口径：没有文件夹上下文时落**收件箱**（见 createFolderTarget）。
    const folderId = await createFolderTarget()
    // 模板变量 `{{folder}}` 要填**真实的归属名**：落在收件箱时就填「收件箱」
    // （系统文件夹不可重命名，5.15.1），不能因为 scope 为空就填空串。
    const folder =
      scope.value.folderId !== null
        ? await folderNameOf(folderId as number)
        : folderId !== null
          ? '收件箱'
          : ''
    const content = applyTemplateVars(t.content, '', folder)
    const body: Record<string, unknown> = {
      uid,
      title: '',
      content,
      folderId: folderId ?? undefined,
      metadata: { templateId: t.id },
    }
    const r = await api.post<{ uid: string }>('/api/notes', body)
    const newUid = r?.uid ?? uid
    // 标签收窄态：与 createNoteInScope 同口径，建完补打标签（否则它不在当前列表）。
    if (scope.value.tagId !== null) {
      try {
        await api.put(`/api/notes/${newUid}/tags`, { tagIds: [scope.value.tagId] })
      } catch {
        // 打标失败不阻断：模板内容已经落库，用户可在属性面板补上。
      }
    }
    reload()
    pushToast(`已用模板「${t.name}」创建`, 'info')
    void router.push({ path: `/note/${newUid}`, query: { mode: 'edit' } })
  } catch (e) {
    pushToast(e instanceof Error ? e.message : '从模板新建失败', 'error')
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

  // 【M3 第 6 批 · 4.3.2 / 4.3.6】卡片手势随 M3.9 一并收口（见 4.3.2 的批次澄清）。
  attachCardGestures()

  // 【M3 第 4 批 · UI 修复】「⋯」菜单的两种关闭方式：点外部、按 Esc。
  // 只靠"再点一次按钮"关闭的菜单，用户在菜单外点了别处会发现菜单一直挂着，
  // 遮住列表 —— 这是自绘下拉最常见的缺陷。
  document.addEventListener('pointerdown', onDocPointerDown)
  window.addEventListener('keydown', onDocKeydown)

  /*
   * 【第五十四轮】底栏「列表」键的第二次点击 —— 回到列表顶部。
   * 见 `scrollListToTop` 上方那段（底栏在 App 里，够不到本组件的滚动容器，
   * 故走一次自定义事件转达；与 `gnote:open-folder` 同一条既有做法）。
   */
  window.addEventListener('gnote:list-top', scrollListToTop)

  /*
   * 【第六十七轮】属性面板改归属 / 标签 / 图标 → 原地更新本列表。
   * 见 `onNoteProps` 上方那一段（含行业口径与性能取舍）。
   */
  window.addEventListener('gnote:note-props', onNoteProps)

  await loadMore()
})

/**
 * 点菜单外部关闭：只在菜单打开时判断，命中菜单内部则放过。
 *
 * 用 `pointerdown` 而不是 `click`：click 在按钮上会与按钮自身的 click 竞态
 * （同一次点击先关后开，等于没关）。
 */
function onDocPointerDown(e: Event): void {
  const t = e.target as HTMLElement | null
  /*
   * 【M3 第 6 批】滑动露出的操作条：点卡片别处即收起。
   *
   * 只留"再滑回去"一条收起路径是不够的 —— 用户滑开一张卡之后最常见的下一步
   * 是去点另一张卡，而上一张的操作条还在原地，看上去像"列表坏了"。
   */
  if (swipeUid.value && !t?.closest('.card-swipe')) closeSwipe()
  if (!barMenuOpen.value) return
  // 菜单已 Teleport 到 body，**不在 .list-menu-wrap 里了**，必须单独放过它，
  // 否则点菜单里的选项会先被判成"点了外部"而关掉，选项永远点不到。
  if (t?.closest('.list-menu-wrap') || t?.closest('.list-menu')) return
  barMenuOpen.value = false
  barSub.value = null
  // 【第五十四轮】点外部关闭时同样复位交互标记（见 `onSubmenuParentClick`）。
  submenuByPointer = false
  submenuHoverOpened = false
}

/* ── 4.3.2 / 4.3.6：移动端卡片手势（M3.9 第 6 批） ──────────────────────
 *
 * 4.3.2 明文把这三类手势（左右滑动露出按钮 / 长按快捷菜单 / 下拉刷新）划给
 * M3.9，故随本批收口。三条硬规定，实现时逐条对着看：
 *
 *   ① **滑动本身不执行任何操作**，只"露出"按钮（4.3.2 / 4.12）；
 *   ② **手势不是唯一路径** —— 四个动作与右键菜单逐条同 key（4.13）；
 *   ③ **只在触摸 / 笔输入下生效** —— 鼠标按住 500ms 弹菜单、拖一下就刷新
 *      在桌面端是纯粹的干扰（桌面端已有 4.4.3.1 的右键菜单）。
 */

/** 当前露出操作条的卡片。 */
const swipeUid = ref('')
/** 露出的方向：左滑 → 删除 / 归档；右滑 → 置顶 / 收藏。 */
const swipeSide = ref<'left' | 'right' | null>(null)
/** 本次按下落在哪张卡上（手势回调只报位移，uid 由按下那一刻落定）。 */
let pressUid = ''
/** 本次按下的指针类型（`mouse` 一律不参与，见 ③）。 */
let pressType = ''
/** 滑动刚结束时抑制一次 click，否则松手会顺带把笔记打开。 */
let swipeGuard = false
let unbindGestures: (() => void)[] = []

function closeSwipe(): void {
  swipeUid.value = ''
  swipeSide.value = null
}

function cardUidAt(x: number, y: number): string {
  const el = document.elementFromPoint(x, y) as HTMLElement | null
  return el?.closest<HTMLElement>('.card')?.dataset.uid ?? ''
}

function attachCardGestures(): void {
  const body = listEl.value
  if (!body) return

  // 必须先于 `onHorizontalDrag` 注册：它的回调只给位移，卡片 uid 由这里落定。
  const onDown = (e: PointerEvent): void => {
    pressType = e.pointerType ?? ''
    pressUid = pressType === 'mouse' ? '' : cardUidAt(e.clientX, e.clientY)
    swipeGuard = false
  }
  body.addEventListener('pointerdown', onDown)
  unbindGestures.push(() => body.removeEventListener('pointerdown', onDown))

  // ① 左滑 / 右滑**露出**操作条。
  unbindGestures.push(
    onHorizontalDrag(body, (dx, done) => {
      if (!pressUid) return
      if (Math.abs(dx) < SWIPE_PX) {
        // 没够阈值就松手 → 收起（半途而废的状态不该留在屏幕上）。
        if (done && swipeUid.value === pressUid) closeSwipe()
        return
      }
      if (swipeUid.value && swipeUid.value !== pressUid) closeSwipe()
      swipeUid.value = pressUid
      swipeSide.value = dx < 0 ? 'left' : 'right'
      if (done) swipeGuard = true
    }),
  )

  // 松手后浏览器仍会派发 click（卡片里的 `router-link` 会因此跳走）。
  const onClick = (e: MouseEvent): void => {
    if (!swipeGuard) return
    swipeGuard = false
    e.preventDefault()
    e.stopPropagation()
  }
  body.addEventListener('click', onClick, true)
  unbindGestures.push(() => body.removeEventListener('click', onClick, true))

  // ② 长按 → 快捷菜单（与桌面端右键菜单同一份 `menuItems`）。
  unbindGestures.push(
    onLongPress(body, (e) => {
      if (e.pointerType === 'mouse') return
      const uid = cardUidAt(e.clientX, e.clientY)
      if (!uid) return
      menuUid.value = uid
      menuX.value = e.clientX
      menuY.value = e.clientY
      menuOpen.value = true
    }),
  )

  // ③ 下拉刷新：容器已在顶部才生效（判定在 `onPullToRefresh` 内）。
  unbindGestures.push(
    onPullToRefresh(body, () => {
      if (pressType === 'mouse') return
      void reload()
    }),
  )
}

/**
 * 滑动露出的按钮被点击 → 走**右键菜单的同一套实现**。
 *
 * 不另写一份：手势与菜单是两条入口、一个执行体，"等价入口"（4.13）才成立；
 * 写成两份时，改了菜单忘了手势就是必然。
 */
function onSwipeAction(uid: string, key: 'trash' | 'archive' | 'pin' | 'favorite'): void {
  closeSwipe()
  menuUid.value = uid
  void onMenuSelect(key)
}

// ── 【第四十轮】手动排序：视图级顺序 + 菜单「上移 / 下移一位」──────────────
//
// 口径几经转折，最终定案：
//   · 第三十八轮用户问"列表里能不能把某篇上移 / 下移"；第三十九轮做成
//     **notes.position 全局一条序 + 全列表拖拽**；第四十轮用户复盘后否定，
//     理由成立：「排序是视图的属性，不是笔记的属性，不同视图之间互不干扰」。
//   · **现在**：每个列表视图（全部笔记 / 某文件夹 / 某标签 / 收藏 / 归档）
//     各自保存一份位置序，服务端按 view_key 分片存放（view_note_order），
//     一个视图里排的序**不影响任何其他视图**。见 migrations/006 与 viewOrder.go。
//     行业口径：OneNote 是 per-section（页面只属一个 section）、Notion 是
//     per-view（每个 view 各自存 Sort / Manual 顺序），本项目第二栏的多个入口
//     正是 view 对同一批 notes 的过滤，与 Notion 同构。
//   · 交互**只保留右键 / 长按菜单的「上移一位 / 下移一位」**，去掉整套拖拽：
//     拖拽要 Pointer Events 状态机 + ghost + Teleport + 命中测试 + 跨段吸附 +
//     失败回滚，约 200 行且移动端与列表滑动手势天然抢手势；而 OneNote 本身也
//     提供右键"上移 / 下移"等价入口，属于行业标准做法，够用。
//   · 位置值由**服务端**算（视图内中点插入，间隔耗尽只重排该视图），客户端只传
//     **前后邻居 uid**（PUT /api/notes/:uid/reorder）—— 不传"第几篇"，
//     因为序号在分页 + 过滤视图下没有稳定含义。
//   · **置顶仍前置**：ORDER BY 首键恒为 is_pinned DESC（cursor.go 的
//     sortSpecOf），置顶段是数组的一个前缀。邻居因此只在同段内取，
//     否则点"上移"会让卡片凭空跨过置顶段 —— 与置顶的"钉住"语义冲突。
//   · 每日笔记列表不参与（顺序即日期，第 38 轮口径）；排序不是手动时不提供入口。
//   · 移动**不动 updated_at**（服务端保证），所以列表不会因为排了一次
//     就在"修改时间"视图里跳到最前。

/**
 * 菜单里是否提供「上移 / 下移一位」。
 *
 * 两道闸：
 *   ① 只有**手动排序**下给入口。其他排序里位置改了列表也不动（服务端按
 *      时间 / 标题排），点了没反应比没有入口更糟；
 *   ② 每日笔记列表不参与（顺序即日期）。
 * 与 menuItems 是同一处真源，不另写一份判断。
 */
const manualSortable = computed(() => sortKey.value === 'manual' && !dailyMode.value)

/** 置顶段长度：ORDER BY 首键是 is_pinned DESC，置顶项必是数组的一个前缀。 */
function pinnedCount(): number {
  return items.value.reduce((n, it) => n + (it.isPinned ? 1 : 0), 0)
}

/**
 * 第 i 项允许的插入下标区间（同置顶段内）。
 *
 * 置顶篇只能在 [0, pinnedCount) 内插，非置顶篇只能在 [pinnedCount, len) 内插。
 * 为什么必须钳：服务端按视图内 position 定序、按 is_pinned 分段，跨段发邻居时
 * 服务端仍会算出一个位置，但渲染结果落在另一段 —— 用户点了"上移"却发现卡片
 * 跨过整个置顶段跳到别处（与置顶"钉在最前"的语义直接冲突）。
 */
function sectionBounds(i: number): { lo: number; hi: number } {
  const pc = pinnedCount()
  return items.value[i].isPinned ? { lo: 0, hi: pc } : { lo: pc, hi: items.value.length }
}

/**
 * 一次移动的目标方案：前后邻居 uid + 在 `items` 里的插入下标。
 *
 * `index` 是**取出该项之前**的下标（applyReorder 里再按 splice 语义换算）。
 */
interface MovePlan {
  prev: string | null
  next: string | null
  index: number
}

/**
 * 菜单「上移一位 / 下移一位」的目标方案。
 *
 * 目标位置 = 本置顶段内前后各走一格；段界处（已在该段最前 / 最后）返回 null，
 * 由调用方给明确提示而不是静默 —— "点了没反应"会被当成功能坏了。
 *
 * 邻居只在段内取（sectionBounds 钳制）：段界处只给一个邻居
 * （只 next = 插到本段最前；只 prev = 插到本段最后）。
 */
function stepPlan(uid: string, dir: -1 | 1): MovePlan | null {
  const arr = items.value
  const i = arr.findIndex((n) => n.uid === uid)
  if (i < 0) return null
  const { lo, hi } = sectionBounds(i)
  const t = i + dir
  if (t < lo || t >= hi) return null
  return dir === -1
    ? { prev: t > lo ? arr[t - 1].uid : null, next: arr[t].uid, index: t }
    : { prev: arr[t].uid, next: t + 1 < hi ? arr[t + 1].uid : null, index: t + 1 }
}

/**
 * 提交一次位置变更，并在**本地乐观重排**。
 *
 * 为什么不 reload：reload 会清滚动位置与多选态、还要闪一次刷新条，而顺序的
 * 新真值就是"把这一篇移到 index"（服务端按邻居算视图内位置，结果与之一一对应；
 * 间隔耗尽只重排该视图、相对顺序不变，本地重排仍然正确）。
 *
 * 失败才 reload：回滚到服务端真值，并明确告知（位置操作没有"静默失败"的选项，
 * 用户刚看着卡片换了位置，不告诉他就等于数据凭空消失）。
 */
async function applyReorder(uid: string, plan: MovePlan): Promise<void> {
  const arr = items.value
  const i = arr.findIndex((n) => n.uid === uid)
  if (i < 0) return
  const body: Record<string, unknown> = {}
  if (plan.prev) body.prevUid = plan.prev
  if (plan.next) body.nextUid = plan.next
  // 只带"视图身份"参数（见 buildQuery 的说明）：少了它服务端会推出 view_key=all，
  // 在文件夹 / 标签视图里点"上移"就改到全部笔记的顺序上去了。
  const q = buildQuery()
  q.delete('limit')
  q.delete('sort')
  q.delete('order')
  try {
    await api.put(`/api/notes/${uid}/reorder?${q.toString()}`, body)
    const [moved] = arr.splice(i, 1)
    // 插入下标按"取出之后"的数组算：目标在取出点之后时整体左移一格。
    const at = plan.index > i ? plan.index - 1 : plan.index
    arr.splice(at, 0, moved)
  } catch (e) {
    notify(errText(e, '调整顺序失败'))
    reload()
  }
}

/**
 * 4.11 / 5.9：右键 / 长按菜单的「版本历史」打开**该篇**的版本历史（模态框）。
 *
 * 与编辑器页同一个组件、同一份契约（只收 `uid`、`@close` 收起），不另写一份：
 * 版本历史的 diff / 恢复逻辑在组件内，两处各写一套必然漂移。
 */
const versionsUid = ref('')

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
  if (propsTimer !== null) clearTimeout(propsTimer)
  resizeObserver?.disconnect()
  sentinelObserver?.disconnect()
  for (const f of unbindGestures) f()
  unbindGestures = []
  document.removeEventListener('pointerdown', onDocPointerDown)
  window.removeEventListener('keydown', onDocKeydown)
  window.removeEventListener('gnote:list-top', scrollListToTop)
  window.removeEventListener('gnote:note-props', onNoteProps)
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
    /*
     * 手动排序的两个入口（第四十轮：菜单是**唯一**入口，拖拽已整条移除）。
     *
     * 判据 manualSortable：只在"手动排序 + 非每日笔记"时出现。菜单入口而不是
     * 拖拽的理由：拖拽要 Pointer Events 状态机 + ghost + Teleport + 命中测试 +
     * 跨段吸附 + 失败回滚，约 200 行，移动端还要与列表滑动手势抢手势；而
     * OneNote 本身也提供右键"上移 / 下移"等价入口，属于行业标准做法。
     *
     * 段界处（本段第一篇 / 最后一篇）**照常显示**、点了给提示，不置灰：
     * 置灰会让用户以为菜单坏了，而提示本身就在说明"置顶的排在最前"这条规则。
     */
    ...(manualSortable.value
      ? [
          { key: 'move-up', text: '上移一位' },
          { key: 'move-down', text: '下移一位' },
        ]
      : []),
    { key: 'pin', text: n?.isPinned ? '取消置顶' : '置顶' },
    { key: 'favorite', text: n?.isFavorite ? '取消收藏' : '收藏' },
    { key: 'archive', text: n?.isArchived ? '取消归档' : '归档' },
    { key: 'trash', text: '移入回收站', danger: true },
    { key: 'versions', text: '版本历史' },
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
      case 'merge': {
        /*
         * 【第十七轮】候选从"当前视图已加载项"改为**全库**（与编辑器同一份实现）。
         *
         * 原实现用 `items.value`：第二栏一页 50 条，且当前可能是某个文件夹 / 标签
         * 的视图。用户要合并到的那篇往往**不在这个视图里**，PickerDialog 的搜索
         * 只能过滤已传入的选项 —— 表现就是"明明有那篇笔记，合并至里搜不到"。
         * 行业口径（Notion「Move to」/ Evernote「合并笔记」）都是全库可选 + 输入即搜。
         */
        const all = await fetchAllNoteOptions()
        const list = all.filter((n) => n.uid !== uid)
        if (list.length === 0) {
          notify('没有其他笔记可合并至')
          return
        }
        openPicker(
          'merge',
          '合并至…（源笔记并入目标，源进入回收站）',
          list.map((n) => ({ key: n.uid, text: n.title || '（无标题）' })),
        )
        return
      }
      case 'move':
        /*
         * 【第二十三轮】目标列表加一项「不归入文件夹」（key = `''`）。
         *
         * 后端 `PUT /api/notes/:uid/move` 的 `folderId` 本来就是**可空**的
         * （`MoveNote` 里 `folderID != nil` 才校验），传 null = 把笔记放回顶层。
         * 前端此前只列文件夹，于是"移出文件夹"这个方向**没有任何入口** ——
         * 表现就是用户看到的"移动只能选到收件箱"（库里只有收件箱时更是如此）。
         *
         * 行业口径（Apple Notes / Bear / Obsidian 一致）：移动是**双向**的，
         * 既能进也能出。只做一半会让"误移进文件夹"无法撤销到原状。
         * 批量 move 的后端契约要求 folderId 必填（6.x 已定），故这一项只在
         * 单篇菜单里给；批量"移到顶层"是低频需求，不为它改契约。
         *
         * 【第三十八轮】文案「移到顶层」→「回到收件箱」：本产品没有文件树，
         * "顶层"在界面上不对应任何可见的目的地。第三十六轮起「收件箱 = 所有
         * 未归入用户文件夹的笔记」，NULL 正是那个状态的库内表示 —— 说"回到
         * 收件箱"用户立刻知道去哪找它，说"移到顶层"还要猜。
         */
        // 【第三十七轮】候选集现拉：左栏刚建的子文件夹必须立刻可选（见
        // refreshBatchTargets 的说明）。
        await refreshBatchTargets()
        openPicker('move', '移动到…', [
          ...folders.value.map((f) => ({ key: String(f.id), text: f.name })),
          { key: '', text: '不归入文件夹（回到收件箱）' },
        ])
        return
      case 'move-up': {
        // 手动排序的入口（第四十轮起也是**唯一**入口，拖拽已移除）。
        // 与 applyReorder 共用同一套邻居推算，不另写一份（两份实现必然漂移）。
        const plan = stepPlan(uid, -1)
        if (!plan) {
          // 段界处给明确提示而不是静默：点了没反应会被当成功能坏了。
          notify(current?.isPinned ? '置顶段内已在最前' : '已经是当前段的最前一项')
          return
        }
        await applyReorder(uid, plan)
        return
      }
      case 'move-down': {
        const plan = stepPlan(uid, 1)
        if (!plan) {
          notify(current?.isPinned ? '置顶段内已在最后' : '已经是当前段的最后一项')
          return
        }
        await applyReorder(uid, plan)
        return
      }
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
        // 【第二十三轮】删掉的正是当前打开的那篇时，编辑区必须让出来
        // （否则用户继续打字会对一篇不存在的笔记自动保存 → 404 → 假离线）。
        // 放在 Toast 之前：撤销会把笔记恢复回来，届时再点开即可，**不需要**
        // 在这里反向恢复编辑区（那要重开标签、重拉内容，成本高且易错）。
        leaveDeleted([uid])
        // 4.12：「左滑删除后 Toast 显示『已移入回收站 · 撤销』，5 s 内可撤销」。
        //
        // 撤销 = 批量接口的 `restore`（5.2），不是另开一个端点。**只对单篇给
        // 撤销**：批量删除最多 200 篇，而 `restore` 会把传入 uid 里**所有**已删
        // 的笔记都恢复，若其中有本来就在回收站里的，撤销会把它一并救回来 ——
        // 那不是用户点的那一次删除。
        pushToast('已移入回收站', 'info', null, {
          label: '撤销',
          run: () => {
            void api
              .post('/api/notes/batch', { uids: [uid], action: 'restore' })
              .then(() => {
                notify('已撤销，笔记已恢复')
                reload()
              })
              .catch((e: unknown) => notify(errText(e, '撤销失败')))
          },
        })
        reload()
        return
      case 'versions':
        // 4.11 / 5.9：版本历史是"看**这篇**笔记的过去"，用模态框而不是跳路由
        // （跳走会丢掉列表与编辑上下文，回来还要重新定位）。
        //
        // 此前这里是一句「版本历史页随第 5 批（M3.8）落地」的占位提示 ——
        // 第 5 批落地时**忘了把入口接上**，于是编辑器里能看版本历史、
        // 列表的右键 / 长按菜单却永远只弹那句过期文案。
        versionsUid.value = uid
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
      // key 为 `''` = 「不归入文件夹」→ 传 null（后端 folderId 可空）。
      // 不能写 `Number('')`（那是 0，会指向 id=0 这个不存在的文件夹 → 404）。
      const folderId = key === '' ? null : Number(key)
      await api.put(`/api/notes/${uid}/move`, { folderId })
      notify(folderId === null ? '已回到收件箱' : '已移动')
      /*
       * 【第七十二轮】单篇右键 / 长按菜单的"移动到…"同样要通知编辑器 ——
       * 被移动的可能正是第三栏正在显示的那一篇（用户常从列表右键整理）。
       * 理由与 `batch()` 里那段一致，收口到同一条事件。
       */
      notifyNoteProps({ uid, kind: 'folder', folderId })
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
  // 【第二十五轮】点侧栏其它入口（文件夹 / 标签 / 收藏 / 归档）= 换了列表
  // 上下文 ⇒ 多选态作废。旧实现只清选中集、不清 selectMode，于是"选择"
  // 按钮仍停在按下态（已选 0 篇）—— 界面与状态两套真源（见 exitSelectMode）。
  exitSelectMode()
  /*
   * 【第三十六轮 · 修 bug】**换文件夹 / 标签时把智能筛选归零。**
   *
   * 这是用户报的"点标签后第二栏说笔记为空"的直接原因：筛选（收藏 / 归档）与
   * 收窄（文件夹 / 标签）此前是**叠加**的 —— 用户先点过「归档」，再点标签
   * "工作"，实际查询是 `filter=archived&tagPrefix=工作`，结果当然可能是 0 条，
   * 而界面上没有任何地方写着"你同时还筛着归档"。同一路径点文件夹也会空。
   *
   * 为什么归零而不是保留叠加：4.10 允许两者并存，但产品没有提供任何"显式
   * 叠加"的入口（没有第二个 chip、标题区也不显示当前筛选），用户脑子里的模型
   * 是"我在工作标签下"，不是"工作 ∩ 归档"。行业口径（Evernote 点笔记本、
   * Bear 点标签、Apple Notes 点文件夹）一律是**换位置**，筛选随之复位。
   *
   * 与 `scope` 在同一次赋值里改动，合并后的 watch 只会发一次请求。
   */
  if (filter.value !== ListFilter.ALL) filter.value = ListFilter.ALL
  // 【第三十七轮】文件夹 / 标签是另一个上下文 ⇒ 退出每日笔记（见 setDaily）。
  dailyMode.value = false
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
type SortKey = 'updated' | 'created' | 'title' | 'manual'
type SortOrder = 'desc' | 'asc'

/**
 * 【第三十九轮】`order` 改为**可选**：手动排序没有方向。
 *
 * 服务端对 `sort=manual` 强制忽略 `order`（ListNotes 开头把 Desc 归一为 false，
 * 见 noteService.go），position 只有升序一条序。写成必填时就只能塞一个**假的**
 * 方向进去，于是"当前项打勾"要多判一次 `order === 'asc'`、URL 入站也要多认
 * 一个本不存在的组合 —— 为一个不存在维度写的代码，迟早会变成真 bug。
 */
type SortOption = { key: SortKey; order?: SortOrder; text: string }

const sortKey = ref<SortKey>('updated')
const sortOrder = ref<SortOrder>('desc')

const SORT_OPTIONS: SortOption[] = [
  /*
   * 手动排序**排在选项第一位**。
   *
   * 位置理由：它是"设一次、长期有效"的那一档，时间 / 标题是"偶尔切一下"；
   * 更要紧的是文本必须点明**怎么调**（右键菜单的上移 / 下移）—— 不写这句话，
   * 用户选了"手动排序"却不知道顺序由谁决定，会以为功能坏了（列表不再按时间动）。
   *
   * 第四十轮去掉了拖拽，文本随之从"拖动卡片调整"改为"上移 / 下移调整"：
   * 提示语与真实交互必须逐字对应，否则用户会去找一个已经不存在的把手。
   *
   * 与「每日笔记不显示排序组」（第 38 轮）不冲突：那一组在 dailyMode 整组
   * 隐藏，手动排序同样不参与每日笔记列表（后端 SortDaily 按日期）。
   */
  { key: 'manual', text: '手动排序（上移 / 下移调整）' },
  { key: 'updated', order: 'desc', text: '修改时间（新→旧）' },
  { key: 'updated', order: 'asc', text: '修改时间（旧→新）' },
  { key: 'created', order: 'desc', text: '创建时间（新→旧）' },
  { key: 'created', order: 'asc', text: '创建时间（旧→新）' },
  { key: 'title', order: 'asc', text: '标题（A→Z）' },
  { key: 'title', order: 'desc', text: '标题（Z→A）' },
]

// ── 【第二十二轮 · 5.8.4】热图某天 → "该天创建"的笔记 ──────────────────
//
// 设置页的热图把"哪一天"编码进**路由 query**（`?sort=created&order=desc&from=&to=`），
// 本页是它唯一的下游。放在路由而不是组件状态里：用户点进来后按 F5 仍停在这天的
// 结果上，链接也可分享。
//
// ⚠️ `from` / `to` 是 **UTC 的 RFC3339 时刻**，不是 `YYYY-MM-DD`：后端
// `created_at` 存 `2026-02-19T12:34:56Z`，`to=2026-02-19` 走 `<=` 比较时
// `'2026-02-19T…' > '2026-02-19'`，**一行都匹配不到**（端点实现了但用不出来）。
const dateRange = computed<{ from: string; to: string } | null>(() => {
  const f = typeof route.query.from === 'string' ? route.query.from : ''
  const t = typeof route.query.to === 'string' ? route.query.to : ''
  return f !== '' && t !== '' ? { from: f, to: t } : null
})

/** 顶部标题里显示的日期（`from` 的前 10 位就是本地日，见 SettingsDialog.rfc3339）。 */
const dateRangeLabel = computed(() => dateRange.value?.from.slice(0, 10) ?? '')

/**
 * 【第四十一轮】**聚合视图不提供创建入口**。
 *
 * 用户口径（原话）："全部笔记点击后，第二栏的全部笔记不要有创建按钮，
 * 不合理。" 这条与 4.3.2 早已定下的"智能列表不给创建入口"是同一条原则：
 * **创建属于容器（收件箱 / 文件夹 / 标签），不属于视图（全部 / 收藏 / 归档 /
 * 每日 / 某天）**。全部笔记是"所有容器内容的并集"，在这里新建等于让系统
 * 替用户选一个容器 —— 那个容器就是收件箱，却没有任何控件说明这件事。
 *
 * 与之配套的通路都在，不会出现"新用户无处下笔"：
 *   · `Alt+N`（5.13.1 全局键位）落到收件箱；
 *   · 侧栏「收件箱」（一步可达，那才是容器）与任意文件夹里的常驻「新建」。
 *
 * 判定只认"是否有容器上下文"，与列表内容无关：
 *   收窄到文件夹 / 标签 → 有容器 → 给创建；
 *   全部 + 无收窄（含热图某天的时间收窄）→ 聚合视图 → 不给。
 *
 * 【第四十四轮 · 不要为空库开例外】空库首屏确实是"全部 + 无收窄"，按本判据
 * 这里没有 `+`。曾经想过给空库开一条例外（库为空就放行），但那会**重新制造**
 * 入口"随数据状态出现与消失"的老问题：建完第一篇，`items.length` 变成 1，
 * 例外失效，`+` 当场消失 —— 用户刚点完的按钮跑了，比一开始就没有更让人困惑
 * （这正是第二十七轮把三处入口收成一处的起因）。
 *
 * 正确的修法是把**引导文案**改成指向真实存在的路径，而不是让本判据妥协。
 * 见 WelcomeGuide.vue 的说明：空库首屏那句话原来写着"点击列表顶部的「+」"，
 * 而本视图此刻恰恰没有那一枚 `+` —— 一句指向空气的指路。
 */
const noCreateEntry = computed(
  () =>
    isSmartFilter.value ||
    (!dailyMode.value &&
      scope.value.folderId === null &&
      scope.value.tagId === null &&
      scope.value.tagName === '' &&
      filter.value === ListFilter.ALL &&
      dateRangeLabel.value === ''),
)

/** 清掉日期收窄：连 `sort` / `order` 一起清，否则会留下一份"创建时间倒序"的副作用。 */
function clearDateRange(): void {
  const q: Record<string, string> = {}
  for (const [k, v] of Object.entries(route.query)) {
    if (k === 'from' || k === 'to' || k === 'sort' || k === 'order') continue
    if (typeof v === 'string') q[k] = v
  }
  void router.push({ path: route.path, query: q })
}

// ── 【第四十一轮】排序**按视图分别记忆** ───────────────────────────────
//
// 第四十轮把"顺序"做成了视图的属性（`view_note_order` 按 `view_key` 分片），
// 但**排序键本身**（修改时间 / 创建时间 / 标题 / 手动）还只是一份内存状态：
// 在「工作」里选了手动排序，切到「全部笔记」再切回来，就变回"修改时间"了。
// 这和"顺序是视图的"是同一件事的两半 —— 行业口径里这两半是一起记的：
//   · Notion：Sort / Filter 都属于 view settings，每个 view 各存一份；
//   · Apple Notes：全局默认 + **每个文件夹可单独覆盖**（文件夹 ⋯ → Sort By）。
//
// 所以这里也按视图存一份，键与后端 `services.DeriveViewKey` 同构（`folder:` /
// `tag:` / `tagp:` / `all` + `f:` 筛选 + 日期区间）。存 `localStorage` 而不是
// 服务端：排序是**本机偏好**（Notion 的"Save for everyone"是可选项，
// Apple Notes 的覆盖也是本机的），为它加一张表 + 一个端点属于过度设计。
const SORT_STORE = 'gnote.sort.byView'

const sortViewKey = computed(() => {
  if (dailyMode.value) return 'daily'
  const parts: string[] = []
  if (scope.value.folderId !== null) parts.push(`folder:${scope.value.folderId}`)
  else if (scope.value.tagId !== null) parts.push(`tag:${scope.value.tagId}`)
  else if (scope.value.tagName !== '') parts.push(`tagp:${scope.value.tagName}`)
  else parts.push('all')
  if (filter.value !== ListFilter.ALL) parts.push(`f:${filter.value}`)
  if (dateRange.value) parts.push(`t:${dateRange.value.from}~${dateRange.value.to}`)
  return parts.join('|')
})

interface StoredSort {
  key: SortKey
  order: SortOrder
}

function readSortStore(): Record<string, StoredSort> {
  try {
    const raw = localStorage.getItem(SORT_STORE)
    if (!raw) return {}
    const v: unknown = JSON.parse(raw)
    return v !== null && typeof v === 'object' ? (v as Record<string, StoredSort>) : {}
  } catch {
    // 隐私模式 / 配额满 / 坏数据：记忆失效不影响排序本身可用。
    return {}
  }
}

function writeSortStore(view: string, s: StoredSort): void {
  try {
    const all = readSortStore()
    all[view] = s
    localStorage.setItem(SORT_STORE, JSON.stringify(all))
  } catch {
    /* 同上：写不进去就退化成"不记忆"。 */
  }
}

/**
 * 上一次**已应用**排序的视图键。
 *
 * 用"视图变了才重读"而不是"每次 reload 都重读"：`reload()` 也会被
 * pickSort 调用，若每次都从存储重读，刚点的那一项会被立刻覆盖回旧值
 * （写存储成功时看不出来，写失败时表现为"点了没反应"）。
 */
let lastSortView = ''

/** 切到新视图时把该视图记住的排序应用回来；没记过就回默认（修改时间倒序）。 */
function applySortIfViewChanged(): void {
  const view = sortViewKey.value
  if (view === lastSortView) return
  lastSortView = view
  const stored = readSortStore()[view]
  if (stored && (stored.key === 'updated' || stored.key === 'created' ||
    stored.key === 'title' || stored.key === 'manual')) {
    sortKey.value = stored.key
    sortOrder.value = stored.order === 'asc' ? 'asc' : 'desc'
    return
  }
  sortKey.value = 'updated'
  sortOrder.value = 'desc'
}

// 从 URL 进来的排序方向要生效（热图链接带 `sort=created`）：只认服务端白名单值，
// 非法值一律忽略并回落默认，免得一个手改的 URL 让列表静默变成"空"。
{
  const s = route.query.sort
  // 【第三十九轮】manual 入站：分享 / 刷新后仍停在手动排序上（与 updated /
  // created / title 同一条路径）。它不认 order（没有方向），故不做第二维判断。
  const inbound =
    s === 'updated' || s === 'created' || s === 'title' || s === 'manual' ? s : null
  if (inbound !== null) {
    sortKey.value = inbound
    if (route.query.order === 'asc') sortOrder.value = 'asc'
    if (inbound === 'manual') sortOrder.value = 'asc'
    // URL 带来的排序**算这个视图的选择**：写回记忆，并把"已应用"的视图键
    // 对齐，否则紧随其后的首次 reload 会用存储值把它覆盖掉。
    writeSortStore(sortViewKey.value, { key: sortKey.value, order: sortOrder.value })
    lastSortView = sortViewKey.value
  }
}

// URL 里的日期收窄变了就重查（点热图 → push 新 query → 本页同一实例被复用）。
// 【第二十五轮】日期收窄同样是一次"换上下文"，多选态一并作废。
watch(dateRange, () => {
  exitSelectMode()
  reload()
})

/**
 * 【第 15 章审查补录 · M3.1 第 1 批】4.4.1 三栏布局补入后，列表页成为左栏
 * "快速访问"的下游：点"全部笔记 / 收藏 / 归档"要切的是**本页的筛选态**，
 * 而不是跳路由。
 *
 * 只暴露这一个方法（而不是把 `filter` 提上去）：筛选态的所有权仍在列表页，
 * 左栏拿不到可变引用就不会与 chip 互相踩 —— 与 5.16 的客户端状态归属一致。
 */
/*
 * 【M3 第 6 批】多暴露一个 `createNoteInScope`。
 *
 * 5.13.1 的 `newNote`（`Alt+N`）是**全局**键位，而"在当前文件夹下新建"这个
 * 动作的实现（含 scope、离线 uid 生成、outbox 入队）**只在列表页** —— 外壳只
 * 有它的实例引用，不能也不该自己再实现一遍（第二份实现必然与按钮那一份漂移：
 * 一个走收件箱、一个走当前文件夹）。
 *
 * 与 `setFilter` / `setScope` 同一口径：只暴露方法，状态所有权不变。
 *
 * 【第二十五轮】再暴露一个 `createFromTemplate`：模板管理页（第三栏）的
 * 「用此模板新建」要走**列表页这一份**实现（变量替换、scope 归属、建完
 * 进编辑态全在里面），管理页经 `gnote:create-from-template` 事件请外壳
 * 转发到这里 —— 与 `gnote:open-folder` 同一条事件惯例，不把列表实例
 * 泄漏给路由视图。
 */
defineExpose({ setFilter, setScope, setDaily, createNoteInScope, createFromTemplate })
</script>

<template>
  <ConfirmDialog :payload="confirmPayload" @confirm="onConfirmed" @close="onConfirmClosed" />
  <!--
    4.11 / 5.9：右键 / 长按菜单的「版本历史」。模态框形态，列表不被卸载。
    `v-if` 而不是 `:uid` 常驻空串：组件挂载即拉版本列表，空 uid 会打一发 404。
  -->
  <VersionHistoryDialog
    v-if="versionsUid"
    :uid="versionsUid"
    @close="versionsUid = ''"
    @restored="reload()"
  />
  <!--
    4.13【语义】中间栏是**导航列**，用 `<section aria-label="笔记列表">` 而不是
    `<main>`：HTML 规范要求一份文档只有**一个可见的 `main`**，而右侧视图容器
    （编辑器 / 任务 / 日历 …）才是主内容区。此前两者都是 `main`，读屏会报
    "两个 main 地标"，键盘用户的主内容跳转也会落错位置。
  -->
  <section class="list" aria-label="笔记列表">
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
      <!--
        5.8.4：日期收窄必须能一键退出。只把日期写进标题、不给出口的话，用户
        点错一天就只能按浏览器后退或手动翻左栏，而左栏的"全部笔记"**清不掉
        URL 里的 from/to**（它们不是组件状态）。
      -->
      <button
        v-if="dateRangeLabel"
        class="list-date-clear"
        type="button"
        title="清除日期筛选，回到全部笔记"
        aria-label="清除日期筛选，回到全部笔记"
        @click="clearDateRange"
      >
        <X :size="14" />
      </button>
      <span class="grow" />

      <!--
        【第九轮 · 三个图标按钮统一】

        新建 / 多选 / 菜单是**同一组工具**，此前三者的形态各不相同：新建是
        强调色实心底、多选是带文字的白色按钮、菜单是图标 —— 一排里三种视觉
        语言。现统一为**无背景的图标按钮**（同尺寸、同悬停反馈），只有主操作
        （新建）用强调色图标表示权重。

        图标按钮没有可读名称，`aria-label` 与 `title` 必须都给（4.13）：
        `title` 还承担"建在哪"的说明（见 newBtnHint）。

        【第四十一轮】判定改为 `v-if="!noCreateEntry"`（第二十五轮只排除了
        收藏 / 归档两档，现在连"全部笔记 + 无收窄"也一起排除，理由见
        noCreateEntry 处：创建属于容器，不属于聚合视图）。
        用 `v-if` 而不是 `disabled`：置灰的按钮仍在暗示"这里可以新建"，
        而它建出来的东西用户看不见 —— 那比没有按钮更糟。
      -->
      <!--
        【第七十七轮】「新建」与「从模板新建」合并为一枚**分体按钮**。

        旧形态是两枚并列的图标按钮（`+` 与 `LayoutTemplate`），用户原话：
        "这个排布不合理，应当合为一个按钮，然后弹出下拉菜单选择创建空白还是
        从模板创建"。

        ── 为什么是分体按钮而不是纯菜单按钮 ──────────────────────────────
        "新建空白"是这一栏最高频的动作。行业里没有一家把最高频动作藏进菜单：
        Notion 的 `+` 直接建页、Bear 的铅笔直接建笔记、Apple Notes 的撰写钮
        直接建笔记；变体（模板 / 任务 / 列表）都挂在它右边的一枚小三角上。
        Material 3 把这个控件写成 **split button**：主段执行默认动作，尾段展开
        同族变体，且变体不得与主操作同权重。

        ── 为什么两段能合成一个控件 ──────────────────────────────────────
        两者本来就是"同一件事的两种开始方式"：共用 `creating` 锁、共用归属规则
        （`createFolderTarget`）、共用建完跳转。并列摆成两颗等权重的按钮，会让
        用户以为它们是两个功能。

        ── 细节 ────────────────────────────────────────────────────────
        · 主段保留 `.list-new`（判据、FAB、`Alt+N` 都指着它），行为一字未改；
        · 尾段常驻，因为**它同时是浮层锚点** —— 若点开就隐藏，浮层会停在旧坐标
          （属性面板标签选择器第六十七轮踩过同一个坑）；
        · 菜单项写全两条（含"新建空白笔记"）：只写模板，菜单就退化成"模板入口"，
          用户点开前不知道里面有什么。
      -->
      <div v-if="!noCreateEntry" class="list-new-split" :class="{ 'is-open': createMenuOpen }">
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
        <button
          ref="createCaretBtn"
          class="list-new-caret"
          type="button"
          :disabled="creating"
          aria-label="新建笔记的其它方式"
          aria-haspopup="menu"
          :aria-expanded="createMenuOpen"
          title="新建：空白 / 从模板"
          @click="toggleCreateMenu"
        >
          <ChevronDown :size="12" />
        </button>
      </div>
      <PanelPopover
        :open="createMenuOpen"
        :anchor="createMenuAnchor"
        :min-width="212"
        :max-width="260"
        align="end"
        role="menu"
        label="新建笔记"
        @close="closeCreateMenu"
      >
        <button class="list-menu-item" type="button" role="menuitem" @click="onCreateBlank">
          <Plus :size="16" aria-hidden="true" />
          新建空白笔记
        </button>
        <button class="list-menu-item" type="button" role="menuitem" @click="onCreateFromTemplate">
          <LayoutTemplate :size="16" aria-hidden="true" />
          从模板新建…
        </button>
      </PanelPopover>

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

            配套四条（**第四十四轮**补齐后两条）：
              · 悬停 / 键盘聚焦即展开（`@mouseenter` + `@focus`），点击同样可用
                （触屏与键盘没有 hover）；
              · 右侧空间不足时翻到左侧（`submenuFlip`）；
              · 整块菜单的 `@mouseleave` 复位，从父项移进子菜单不会触发
                （子菜单是菜单的子节点，仍在区内）；
              · **移到同级项就收起**（`@mouseenter="barSub = null"`）。少了这一条，
                子菜单会一直浮在「导入到此…」的右上方，与那一项**垂直重叠**，
                视觉上就像"这两个是展示方式的子项" —— 用户报的正是这个观感。
          -->
          <!--
            【第三十八轮】每日笔记上下文**不显示「排序方式」**。

            每日笔记只有一种正确顺序 —— 按日期（身份即日期，见 ListParams.Daily
            与 SortDaily 的注释）。把六种通用排序摆在这里，用户选「修改时间」后
            得到的仍是日期序，勾号却打在「修改时间」上 —— 控件说了谎。
            没有可选值时隐藏整组，比留一个只显示 ✓ 的组更诚实（同 4.3.2 的
            "智能列表不提供创建入口"：给一个改不动的结果，不如不给控件）。
          -->
          <div v-if="!dailyMode" class="list-menu-group" @mouseenter="onSubmenuGroupEnter('sort')">
            <button
              class="list-menu-item list-menu-parent"
              :class="{ 'list-menu-parent-open': barSub === 'sort' }"
              type="button"
              role="menuitem"
              aria-haspopup="true"
              :aria-expanded="barSub === 'sort'"
              @pointerdown="onSubmenuParentDown"
              @focus="onSubmenuParentFocus('sort')"
              @click="onSubmenuParentClick('sort')"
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
                :key="`${o.key}-${o.order ?? 'x'}`"
                class="list-menu-item list-menu-sub"
                type="button"
                role="menuitemradio"
                :aria-checked="sortActive(o)"
                @click="pickSort(o)"
              >
                <!-- 【第四十七轮 · 图标统一】勾选标记由 `✓` 字符改为 lucide `Check`：
                 字符随字体渲染，与全站线性图标的线宽 / 圆角不一致，且不同平台字形宽度不同。 -->
                <span class="mi-tick" aria-hidden="true">
                  <Check v-if="sortActive(o)" :size="14" />
                </span>
                <span class="mi-text">{{ o.text }}</span>
              </button>
            </div>
          </div>

          <div class="list-menu-group" @mouseenter="onSubmenuGroupEnter('view')">
            <button
              class="list-menu-item list-menu-parent"
              :class="{ 'list-menu-parent-open': barSub === 'view' }"
              type="button"
              role="menuitem"
              aria-haspopup="true"
              :aria-expanded="barSub === 'view'"
              @pointerdown="onSubmenuParentDown"
              @focus="onSubmenuParentFocus('view')"
              @click="onSubmenuParentClick('view')"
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
                <span class="mi-tick" aria-hidden="true">
                  <Check v-if="normalizeMode(viewMode) === v.key" :size="14" />
                </span>
                <span class="mi-text">{{ v.text }}</span>
              </button>
            </div>
          </div>

          <!--
            【第四十一轮】容器上下文（文件夹 / 收件箱）里的「导入到此…」。

            为什么放在 ⋯ 菜单而不是列表头部：它是**低频批量动作**，不是主操作；
            放在头部会与"新建"抢同一行的视觉权重。行业里同类入口也都在菜单/设置页
            （Apple Notes 是 File → Import，Joplin 是 File → Import）。
            标签视图不显示：导入进来的笔记没有标签，落进去就"消失"，与收藏/归档
            不给创建入口是同一条原则。
          -->
          <button
            v-if="importHereFolderId !== null"
            class="list-menu-item"
            type="button"
            role="menuitem"
            :disabled="importingHere"
            @mouseenter="barSub = null"
            @click="openImportHere"
          >
            <span class="mi-text">{{ importingHere ? '正在导入…' : '导入到此…' }}</span>
          </button>
          <input
            ref="importHereInput"
            type="file"
            multiple
            accept=".zip,.md,.markdown,.mdown,.mkd,.png,.jpg,.jpeg,.gif,.webp,.svg,.avif,.bmp,.pdf,.mp3,.mp4,.webm,.wav,.txt,.json,.csv"
            class="import-here-input"
            @change="onImportHere"
          />
          <!--
            【第四十三轮】「导出此视图」—— 与「导入到此」成对。

            位置与它相邻：两者都是**容器级批量动作**（对整个视图生效），
            不是对某一篇。多选态下文案变成"导出所选（N 篇）"，因为此时用户
            的注意力在那几个勾上。
          -->
          <button
            class="list-menu-item"
            type="button"
            role="menuitem"
            @mouseenter="barSub = null"
            @click="exportViewNow"
          >
            <span class="mi-text">{{
              selectMode && selectedCount > 0 ? `导出所选（${selectedCount} 篇）` : '导出此视图…'
            }}</span>
          </button>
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
        <span class="list-count">已选 <b>{{ selectedCount }}</b> 篇</span>
        <!--
          多选态的**文字型出口**（第七十五轮）。
          右上角那枚图标按钮会从 `ListChecks` 变成 `SquareCheckBig`，
          但"图标换了形状"不足以让人确信"点它就能退出"—— 用户在多选态里
          想的第一件事就是"怎么结束"。行业口径（Apple Notes / Gmail / 照片）：
          多选态永远给一个写着「完成」的文字出口，位置固定在选择条右端。
        -->
        <button class="sel-done" type="button" @click="toggleSelectMode">完成</button>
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
      批量操作条**在列表底部**（见 `.list-body` 之后的同名块）。
      位置挪下去的理由：多选态里"选什么"在顶、而"做什么"是这一屏的主操作，
      Apple Notes / Gmail / 照片的批量条都在**底**（拇指区），且底条不会把列表
      往下推 —— 顶条会，用户勾选时选中的那行会跟着下移，勾选动作本身在跳动。
    -->

    <p v-if="noticeText" class="list-notice" role="status" aria-live="polite">{{ noticeText }}</p>
    <!--
      【第七十三轮】展示位只有一处，内容来自两个来源：列表加载错误（长期）
      与选择态提示（随退出多选 / 选中集变化即失效）。理由见 `selectError`。
    -->
    <p v-if="inlineError" class="list-error" role="status" aria-live="polite">{{ inlineError }}</p>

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

      <!--
        【第四十一轮】「往年今天」（Day One 的 On This Day）。

        只在**每日笔记**上下文出现，且只在这一天往年确实写过日记时才出现
        （没写过就整块消失，不留一条空标题）。它回答的是"去年 / 前年的今天我在
        想什么"—— 每日笔记列表里**唯一**的回顾形式（月份分组那一层已在第七十一轮
        删除，见文件上方的行业口径）。

        用按钮而不是卡片：它是一条**跳转**（去看那一篇），不是列表里的条目 ——
        做成卡片会让它混进可多选 / 可右键的卡片流里，而多选与右键对"回顾条"
        没有意义（那是列表项的操作）。
      -->
      <div v-if="dailyMode && otdRows.length > 0" class="daily-otd">
        <p class="daily-otd-head">往年今天 · {{ otdDateLabel }}</p>
        <button
          v-for="r in otdRows"
          :key="r.uid"
          class="daily-otd-item"
          type="button"
          :title="`打开 ${r.date} 的日记`"
          @click="openOnThisDay(r)"
        >
          <span class="otd-year">{{ r.date.slice(0, 4) }}</span>
          <span class="otd-title">{{ r.title || '（无标题）' }}</span>
          <span class="otd-meta">{{ r.wordCount }} 字</span>
        </button>
      </div>

      <!--
        【第七十一轮】卡片**平铺**，与「全部笔记 / 收件箱」同一段渲染代码：
        没有月分组标题，也没有折叠（理由见文件上方的行业口径）。
        每日笔记的差别只剩一个 `daily-date`（卡片右侧显示映射日期）。
      -->
      <NoteCard
        v-for="n in items"
        :key="n.uid"
        :note="n"
        :mode="effectiveMode"
        :selectable="selectMode"
        :selected="selected.has(n.uid)"
        :current="n.uid === currentUid"
        :daily-date="dailyMode ? n.dailyDate ?? '' : ''"
        @toggle-select="toggleSelect"
        @multi-select="onMultiSelect"
        @contextmenu="onCardContextMenu($event, n)"
        :swipe="n.uid === swipeUid ? swipeSide : null"
        @swipe-action="onSwipeAction"
      />

      <WelcomeGuide v-if="showWelcome" />
      <!--
        【第二十五轮】空态 = **一句说明 +（智能列表）一句产生方式的提示**，
        不再带按钮。

        删除的是两枚按钮：
          · 收窄态（空文件夹 / 空标签）的「创建笔记」—— 用户明确要求
            "只用一处"：顶部那枚常驻「新建」就建在当前收窄作用下
            （文件夹收窄 → 直接归入该文件夹；标签收窄 → 建完自动打标），
            空态再放一枚是同一动作的第二入口，且它只在"一篇都没有"时
            出现，用户会以为那是空态专属的新建（第二十三轮从任务视图
            空态删掉的正是同一枚按钮，同一口径）；
          · 智能列表（收藏 / 归档）的「清空筛选」—— 那是导航动作，
            侧边栏「全部笔记」一步即达，空态里再放一枚等于第三个入口。

        行业口径（Notion / Bear / Apple Reminders 的空列表）：一句说明
        讲清"这里会显示什么"，需要时补一句"怎么产生第一条"，主操作不放
        在空态里 —— 空态是**信息**，不是操作台。
      -->
      <div v-else-if="emptyText" class="list-empty">
        <p class="list-empty-text">{{ emptyText }}</p>
        <p v-if="emptyHint" class="list-empty-hint">{{ emptyHint }}</p>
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
      多选态的**底部操作条**（第七十五轮从顶部挪到这里）：只管"做什么"。

      位置的两条理由：
        · 顶条会把列表整体下推 —— 用户点勾选时，那一行正跟着往下跳，勾选动作
          本身在动；底条不占列表的竖向空间（它是 flex 列的最后一项）。
        · 底部是拇指区（Apple Notes / Gmail / 照片的批量条都在底），
          而"移动 / 加标签 / 归档 / 删除"正是选完之后立刻要做的事。

      形态：**图标在上、文字在下**的工具条，不是四枚并排的描边按钮。
      四个同尺寸、同描边、同字号的文字按钮并排，读起来是"一张表格的四格"，
      没有任何一处提示这四个动作分别属于什么类别。行业口径（Apple Notes 批量条、
      Gmail 选择态底栏、Google Drive 工具栏）统一是图标承担"扫一眼识别"、
      文字承担"确认"；图标还给"删除"提供了唯一可靠的**危险色**通道 ——
      纯文字按钮只能把描边和文字都染红，四个按钮里会有一个像被按下过。

      按钮常驻、不可用时给理由（置灰 + 说明行）而不是消失（M3.2-R32 的既有口径）。
      `aria-label` / `title` 逐条保留：图标不是可读名称（4.13）。
    -->
    <div v-if="selectMode" class="list-actbar" role="toolbar" aria-label="批量操作">
      <button
        class="act-btn"
        type="button"
        :disabled="acting || folders.length === 0"
        :title="folders.length === 0 ? '暂无文件夹' : '批量移动到…'"
        aria-label="批量移动到…"
        @click="openBatchPicker('batchMove')"
      >
        <FolderInput :size="18" aria-hidden="true" />
        <span>移动</span>
      </button>
      <button
        class="act-btn"
        type="button"
        :disabled="acting || tags.length === 0"
        :title="tags.length === 0 ? '暂无标签' : '批量添加标签…'"
        aria-label="批量添加标签…"
        @click="openBatchPicker('batchTag')"
      >
        <Tag :size="18" aria-hidden="true" />
        <span>加标签</span>
      </button>
      <button
        class="act-btn"
        type="button"
        :disabled="acting"
        title="批量归档"
        aria-label="批量归档"
        @click="batch('archive')"
      >
        <Archive :size="18" aria-hidden="true" />
        <span>归档</span>
      </button>
      <button
        class="act-btn act-btn-danger"
        type="button"
        :disabled="acting"
        title="批量删除（移入回收站）"
        aria-label="批量删除（移入回收站）"
        @click="batch('trash')"
      >
        <Trash2 :size="18" aria-hidden="true" />
        <span>删除</span>
      </button>
      <!--
        M3.2-R32：目标为空时控件**常驻 + 置灰 + 说明原因**，三件套缺一不可。
        置灰用 `:disabled`，理由不能只挂 `:title` —— disabled 按钮在 Chrome 等
        浏览器不弹原生 tooltip（用户只看到一片灰却不知道为什么）。故补一条
        **常驻可见**的说明行，建好第一个文件夹 / 标签后它自动消失。
      -->
      <p v-if="folders.length === 0 || tags.length === 0" class="act-hint">
        {{ batchHint }}
      </p>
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

    <!--【M3 第 5 批】4.11：新建笔记 → "从模板"。模态框（4.12）。 -->
    <TemplatePickerDialog
      v-if="templatePickerOpen"
      :folder-name="scope.folderId !== null ? scopeFolderName : ''"
      @pick="createFromTemplate"
      @close="templatePickerOpen = false"
    />
  </section>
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
/*
 * 【第七十七轮 · 性能】删掉 `backdrop-filter: blur(1px)`。
 *
 * 1px 的模糊在这块浅底上**肉眼看不见**，但它会强制浏览器为整个列表栏开一个
 * backdrop root：底图每帧要被读回、重采样、再合成，而收益是 0。批量操作通常
 * 1s 内结束，遮罩存在的 1s 里每帧都在付这笔钱。底色已经是 60% 的 `--c-bg`
 * 半透明，够"蒙一层"了；让文字自己发光反而更清楚。
 */
.list-mask {
  position: absolute;
  inset: 0;
  z-index: var(--z-sticky, 10);
  display: flex;
  align-items: center;
  justify-content: center;
  background: color-mix(in srgb, var(--c-bg) 60%, transparent);
}
.list-mask-text {
  padding: 8px 16px;
  /* 4.6 字号阶梯无 13px 档，取相邻的 14px。 */
  font-size: var(--fs-14);
  color: var(--c-text);
  background: var(--c-surface);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-lg);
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
  /*
   * 【第五十三轮】手机档（< 600px）**不再显示**。
   *
   * 用户原话："顶部标题栏最左边有个侧边栏折叠按钮，我看了这和底下的一排按钮中
   * 的菜单按钮功能是一样的，能否取消这个折叠按钮，这样也可以节省顶部标题栏空间，
   * 所有涉及到这个折叠按钮的取消，有底部菜单驱动即可。"
   *
   * 判据成立：手机档是单列全屏 + 底部 tab bar，底栏的「菜单」键与它**同向同效**
   * （都只是 `drawerOpen = true`）。同一个动作在屏幕的两个角上各摆一次，除了
   * 占掉标题栏 48px 之外没有别的作用 —— 而手机标题栏正是最挤的一行
   * （视图名 + 新建 + 多选 + ⋯ 已经占了 4 个 48px 位）。
   *
   * 为什么不是全档删除：≥ 600px 没有底栏（4.2：Tablet Portrait 起是双栏 +
   * 侧栏抽屉），那时这枚按钮是**唯一**入口，删了就再也打不开侧边栏。
   *
   * 为什么不是 `v-if` + JS 断点：显隐是纯表现的事，交给 CSS 就不需要监听
   * resize；而 JS 判宽度必须与 CSS 断点取同一数值（4.14），两处各写一遍迟早
   * 出现"按钮没了但底栏也没出来"的死区间。
   */
  display: none;
  align-items: center;
  justify-content: center;
  flex: 0 0 auto;
  width: var(--tap-min);
  height: var(--tap-min);
  border: 1px solid transparent;
  background: transparent;
  color: var(--c-muted);
  border-radius: var(--radius-sm);
  cursor: pointer;
  padding: 0;
}
/* ≥ 600px（Tablet Portrait 起）恢复：那时没有底栏，它是唯一入口。 */
@media (min-width: 600px) {
  .list-burger {
    display: inline-flex;
  }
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
/*
 * 【第四十一轮】「导入到此」的隐藏 input：与导入页同一套"按钮 → programmatic
 * click"手法（原生 file input 在 Windows 上是一条灰框，与主题控件语言不符）。
 */
.import-here-input {
  display: none;
}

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
 * 5.8.4：日期收窄的清除按钮。
 *
 * 尺寸与 `.list-icon-btn` **同一规格**（同排的一个图标按钮，尺寸不一致会被
 * 当成"另一类控件"）；4.5 的 36 / 48 下限与同排其余按钮一并由同一条规则承担，
 * 见 `.list-icon-btn` 处的断点。
 */
.list-date-clear {
  flex: 0 0 auto;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: var(--tap-min);
  height: var(--tap-min);
  padding: 0;
  border: 0;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--c-muted);
  cursor: pointer;
}
.list-date-clear:hover {
  background: var(--c-hover);
  color: var(--c-text);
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
  width: var(--tap-min);
  height: var(--tap-min);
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

/* ── 新建：分体按钮（主段 + 尾段 ▾），第七十七轮 ──────────────────────
 *
 * 两段**共用一条外轮廓**：段间只有一道发丝线（`inset box-shadow`），没有外边距。
 * 间距会让它重新读成两颗按钮 —— 那正是这次要修的问题。分隔靠"线的重量"表达
 * 归属，不靠留白。
 *
 * 尾段宽度取 `--tap-min` 的一半（移动 24 / 桌面 18）：它必须够手指按（M3 的
 * split button 尾段图标区 24dp），又不能与主段争夺视觉权重。
 *
 * 圆角只在外侧：`6px 0 0 6px` / `0 6px 6px 0`。内侧留圆角会在接缝处露出两个
 * 半圆缺口，读起来像"两颗按钮挨得很近"。
 */
.list-new-split {
  display: inline-flex;
  align-items: center;
  flex: 0 0 auto;
  border-radius: var(--radius-sm);
}
.list-new-split .list-new {
  border-top-right-radius: 0;
  border-bottom-right-radius: 0;
}
.list-new-caret {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex: 0 0 auto;
  width: calc(var(--tap-min) / 2);
  height: var(--tap-min);
  padding: 0;
  color: var(--c-muted);
  background: transparent;
  border: 0;
  border-radius: 0 var(--radius-sm) var(--radius-sm) 0;
  cursor: pointer;
  /* 发丝线用 inset 阴影而不是 border-left：border 会把盒子撑宽 1px，
   * 两段的 `height: --tap-min` 就不等高了（错位 1px 肉眼可见）。 */
  box-shadow: inset 1px 0 0 var(--c-border);
  transition:
    background var(--transition),
    color var(--transition);
}
.list-new-caret:hover:not(:disabled) {
  background: var(--c-hover);
  color: var(--c-text);
}
.list-new-split.is-open .list-new-caret {
  background: var(--c-hover);
  color: var(--c-text);
}
.list-new-caret:disabled {
  opacity: 0.55;
  cursor: not-allowed;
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
  /*
   * 【第四十四轮】从父项里侧"滑出" 4px —— 纯 transform 的一次性入场，用来表达
   * "这一层是从那个父项派生出来的"。没有它时子菜单是凭空出现的，加上父项
   * 又被浅底高亮，很容易被读成"整块面板变高了"（就是"下拉式"的观感）。
   *
   * 只在**插入那一刻**跑（元素是 v-if 新建的），不影响 hover 的稳定性。
   */
  animation: list-submenu-in 120ms ease-out;
}
@keyframes list-submenu-in {
  from {
    opacity: 0;
    transform: translateX(-4px);
  }
  to {
    opacity: 1;
    transform: none;
  }
}
/*
 * 【第十二轮】`@media (prefers-reduced-motion: reduce)` → `:root[data-motion='reduce']`。
 *
 * 组件里的媒体查询只看系统偏好，看不到用户在设置里选的「完整动画」——
 * 系统是 reduce（Windows「最佳性能」）、用户明确选了完整动画时，这一条会把
 * 过渡/动画继续关掉，与 `state/motion.ts` 的覆盖机制直接打架。
 * 全站现在只有一个判据：`<html data-motion>`。
 */
:root[data-motion='reduce'] .list-submenu {
  animation: none;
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
  /* 【第四十七轮】勾选标记改成 lucide 图标后要显式居中：字符时代靠
   * `text-align: center` 与字形本身的位置，SVG 是替换元素，需 flex 居中。 */
  display: inline-flex;
  align-items: center;
  justify-content: center;
  font-size: var(--fs-12);
  color: var(--c-accent);
}
.mi-text {
  min-width: 0;
}

/*
 * 父项"子菜单已展开"的态：**只加强调色与浅底，不转箭头**。
 *
 * 【第四十四轮 · 用户实测】原来这里还有一条 `transform: rotate(90deg)`，把「›」
 * 转成「⌄」。它和真实行为**互相矛盾** —— 子菜单明明浮在右侧，箭头却指向下方，
 * 用户因此把下面那两个同级项（「导入到此…」「导出此视图…」）读成了「展示方式」
 * 的子项（原话："它是下拉式的，导致导入到此 / 导出此视图成了展示方式的子菜单"）。
 *
 * 行业口径（macOS / Windows 原生菜单、VS Code、Notion）：级联子菜单的父项箭头
 * **恒指向子菜单所在方向**，展开与否只由高亮表示；手风琴式的"箭头朝下"是另一种
 * 控件（accordion / disclosure），两者不能混用。
 */
.list-menu-parent-open {
  background: var(--c-hover);
  color: var(--c-accent);
}
.list-menu-parent-open .mi-text {
  font-weight: 500;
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
 * 多选态顶行：全选 / 已选计数 / 完成。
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
/* 计数里的数字用正文色 + 等宽数字：它是这一行唯一的"实时值"。 */
.list-count b {
  color: var(--c-text);
  font-weight: 600;
  font-variant-numeric: tabular-nums;
}
/* 「完成」：多选态唯一的文字型出口，靠右固定（见模板处注释）。 */
.sel-done {
  margin-left: auto;
  min-height: 28px;
  padding: 0 var(--sp-2);
  border: 0;
  border-radius: var(--radius-xs);
  background: transparent;
  color: var(--c-accent);
  font-size: var(--fs-12);
  font-weight: 600;
  cursor: pointer;
}
.sel-done:hover {
  background: var(--c-hover);
}

/*
 * 多选态的**吸底操作条**。
 *
 * 【M3 第 4 批】四个按钮 + 一条上边框，横向排满中间栏。
 * 它不进标题栏（那里已经没有横向空间了），也不随列表滚动 —— 批量操作
 * 是"对整屏内容生效"的动作，操作条必须始终可见，否则勾选完还得滚回去找按钮。
 *
 * 【第七十五轮】形态由"四个描边按钮"改为**图标在上的工具条**：
 *   · `border: 0` + 透明底：四个并排的描边框在 280px 栏里会挤成一条锯齿轮廓，
 *     去掉描边后靠**图标本身**区分，hover 才给一块圆角底（Apple Notes 底栏、
 *     Google Drive 工具栏同款）；
 *   · 等分（`flex: 1`）不变：中间栏 280–420px 可调，固定宽度必然溢出；
 *   · `min-height: 48px` 守住 4.5 的触摸目标下限；
 *   · 危险动作只染**图标颜色**（`.act-btn-danger`），不整块变红 ——
 *     底条上同时有"删除"的红色和"完成"的强调色才不会打架。
 */
.list-actbar {
  flex: 0 0 auto;
  display: flex;
  align-items: stretch;
  gap: var(--sp-1);
  padding: var(--sp-2) var(--sp-3);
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
  padding: 0 var(--sp-1) var(--sp-1);
  font-size: var(--fs-12);
  color: var(--c-muted);
}
.act-btn {
  flex: 1 1 0;
  min-width: 0;
  min-height: 48px;
  /* 图标在上、文字在下：图标负责"扫一眼识别"，文字负责"确认"。 */
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 2px;
  padding: var(--sp-1) 2px;
  font-size: var(--fs-12);
  /*
   * `nowrap` 必须配 `overflow:hidden` + `ellipsis`：四个按钮等分，
   * 中间栏最窄 280px 时每格约 62px，换字体或加第五个按钮就会溢出。
   * 加 ellipsis 后最坏情况是截断成"加标…"，而不是破坏布局。
   */
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  /*
   * 常态用正文色而不是 muted：这一条**只在多选态出现**，四个都是可执行的动作；
   * 灰一档会让底条读成"四个都不可用"，而它们其实都能点（Apple Notes / Gmail
   * 的选择态底栏同样用高对比色）。禁用态由 `:disabled` 的透明度表达。
   */
  color: var(--c-text);
  background: transparent;
  border: 0;
  border-radius: var(--radius-md);
  cursor: pointer;
  transition: background-color 120ms ease, color 120ms ease;
}
/* 文字自身也要能截断（flex 子项默认 `min-width: auto`，不加这行不生效）。 */
.act-btn > span {
  max-width: 100%;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.act-btn:hover:not(:disabled) {
  background: var(--c-hover);
  color: var(--c-text);
}
.act-btn:disabled {
  opacity: 0.35;
  cursor: not-allowed;
}
.act-btn-danger {
  color: var(--c-danger);
}
.act-btn-danger:hover:not(:disabled) {
  color: var(--c-danger);
  background: color-mix(in srgb, var(--c-danger) 12%, transparent);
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
  /*
   * 与 .list-bar 同一梯度：侧向 / 纵向均 16px。
   *
   * 【第七十一轮 · 恢复】第六十四轮为了"吸顶月份标题不许漏缝"把纵向 padding
   * 归零（`position: sticky` 被钳制在包含块 content box 内，容器带 padding 时
   * 标题会停在 padding 下沿、上方缝隙持续穿过卡片）。第七十一轮删除了月分组与
   * 折叠，**没有任何吸顶元素**了，故恢复常规纵向内边距 —— 那套"padding 归零 +
   * 首尾 margin 补位"的写法只在有吸顶元素时才划算（它让 padding 与 margin 两处
   * 共同承担同一件事，改一处就得同时改另一处）。
   */
  padding: var(--sp-3) var(--sp-4);
}

/*
 * 【第七十一轮 · 撤销】首尾补位的 margin 已随"纵向 padding 归零"一起删除：
 * 那是吸顶标题那一轮的配套写法，容器恢复常规 padding 后它只会让首尾各多 12px。
 */

/*
 * 【第三十六轮 · 撤销】`content-visibility: auto` 已从列表卡片上删除。
 *
 * 与第三十四轮预览态撤销的是同一个 API、同一类副作用，四条实测理由：
 *
 *   ① **占位高度必然估错**：`contain-intrinsic-size: auto 96px` 的 96px 是
 *      卡片态中位值，而列表态的实际行高是 64px、带封面的卡片可到 180px。
 *      屏幕外卡片按 96px 占位 ⇒ 总高系统性偏差 ⇒ 滚动条长度与真实内容不符。
 *   ② **换上下文时整块重排**：切筛选 / 文件夹 / 标签后，`items` 整体替换，
 *      新卡片的子树全是"未布局"状态，先按 96px 铺一遍、进入视口再逐个校正
 *      ⇒ 一屏之内的内容会**二次跳动**。用户报的"第二栏刷新有残影"就是它。
 *   ③ **滚动锚定被牵着走**：占位与真实高度不一致时，浏览器为"保持视口内容
 *      不跳"会反向调整 `scrollTop`，表现为切换列表后位置莫名偏移。
 *   ④ 收益在 320px 宽的窄栏里很有限：一屏只放得下 7–9 张卡，屏幕外跳过的
 *      布局量远小于全文明细页（那里跳过一屏等于跳过几十行富文本）。
 *
 * 保留 `contain: layout paint`（只做局部隔离，不影响尺寸计算）：
 * 卡片内部改动不会触发整列表重排，这条没有副作用。
 *
 * 真正的长列表性能问题（2000 条）由"分页 50 条 + 滚动加载"承担；若将来
 * 实测确实需要虚拟化，应引入**固定行高**的窗口化实现，而不是再用一个
 * 会改变高度语义的 CSS 开关 —— 后者与"跳转要精确落点"是天然冲突的。
 */
.list-body > .card,
.list-body > .list-more {
  contain: layout paint;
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

/*
 * 空态 / 加载中 / 触顶提示。
 *
 * 【第二十三轮】`.list-empty` 与 WelcomeGuide 此前是 `flex: 0 0 auto`
 * （`.list-body > *` 那条统一规则给的），高度只有内容高 ⇒ **贴在列表顶部**，
 * 而列表栏有一整个栏的高度可用 —— 用户报的"提示信息在顶部、不居中"就是它。
 *
 * 行业口径（Bear / Apple Notes / Notion 的空列表）：空态**占满内容区并在
 * 其中居中**，而不是紧跟在标题栏下面。故这里把两者改成 `flex: 1 1 auto`
 * 并自己 `justify-content: center`。
 *
 * 选择器必须比 `.list-body > *`（同为 (0,2,0)）更具体，故用
 * `.list-body > .x` 加一层类 —— 单靠顺序不可靠（组件样式注入顺序不由本文件决定）。
 */
.list-empty,
.list-loading,
.list-cap {
  margin: 0;
  padding: var(--sp-4);
  font-size: var(--fs-14);
  color: var(--c-muted);
  text-align: center;
}
.list-body > .list-empty {
  flex: 1 1 auto;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: var(--sp-3);
}
/* WelcomeGuide 是子组件：必须 `:deep()` 才能碰到它的根节点。 */
.list-body > :deep(.welcome) {
  flex: 1 1 auto;
}

.list-empty-text {
  margin: 0;
}
/*
 * 【第二十五轮】智能列表空态的第二句（怎么产生第一条）。
 * 12px 弱化色 —— 辅助信息，不抢主文案；与主文案同列居中。
 */
.list-empty-hint {
  margin: 0;
  font-size: var(--fs-12);
  color: var(--c-muted);
}

.list-sentinel {
  height: 1px;
}

/*
 * ── 每日笔记的回顾：只有「往年今天」这一层 ─────────────────────────────
 *
 * 【第七十一轮】这一层原本是"往年今天 + 月份分组"两件，月份分组（可点、可折叠、
 * 带篇数徽标）整层删除 —— 理由见文件上方的行业口径。删掉之后这里只剩一条
 * 回顾带，它与列表的卡片一样是 `.list-body` 的**直接子节点**（不打 wrapper），
 * 因而自动继承 `.list-body > * { flex: 0 0 auto }`，不需要再声明一遍。
 *
 * 视觉分工：回顾带是一条**带框的窄条**，靠背景色与列表拉开层次 —— 用户一眼
 * 要能分清"这块是回顾、下面才是日记列表"。卡片仍是主体，不再有分段标题。
 */
.daily-otd {
  display: flex;
  flex-direction: column;
  gap: 2px;
  margin: var(--sp-2) var(--sp-2) 0;
  padding: var(--sp-2);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-md);
  background: var(--c-surface-2);
}

.daily-otd-head {
  margin: 0 0 2px;
  font-size: var(--fs-12);
  font-weight: 600;
  color: var(--c-muted);
}

/*
 * 回顾条的一项：年份是**锚点**（同月同日、不同年，年份就是唯一区别），
 * 故左列固定宽、等宽数字；标题可省略号截断，字数沉到右侧弱化色。
 */
.daily-otd-item {
  display: flex;
  align-items: baseline;
  gap: var(--sp-2);
  width: 100%;
  padding: var(--sp-1) var(--sp-2);
  border: 0;
  border-radius: var(--radius-xs);
  background: transparent;
  color: inherit;
  font: inherit;
  text-align: left;
  cursor: pointer;
}

.daily-otd-item:hover {
  background: var(--c-surface);
}

.daily-otd-item:focus-visible {
  outline: 2px solid var(--c-accent);
  outline-offset: 1px;
}

.otd-year {
  flex: 0 0 auto;
  min-width: 3.2em;
  font-size: var(--fs-12);
  font-variant-numeric: tabular-nums;
  font-weight: 600;
  color: var(--c-accent);
}

.otd-title {
  flex: 1 1 auto;
  min-width: 0;
  overflow: hidden;
  white-space: nowrap;
  text-overflow: ellipsis;
  font-size: var(--fs-14);
}

.otd-meta {
  flex: 0 0 auto;
  font-size: var(--fs-12);
  color: var(--c-muted);
}

/*
 * 【第七十一轮】**删除了"月份带"这一层**：不再有可点的月标题，也就没有吸顶、
 * 没有折叠、没有"篇数"徽标。每日笔记的列表与「全部笔记 / 收件箱」完全同构，
 * 唯一的区别是卡片右侧的映射日期（`daily-date`）。理由见文件上方的行业口径。
 *
 * 行业对照（当时为什么加、现在为什么删）：
 *   · 当时（第四十一轮）参照的是 Apple Notes / Day One 的**分段标题**；
 *   · 但它们的分组标题**不可点**、也不折叠，我们把它做成了折叠按钮 ——
 *     那是本实现多出来的一层交互，也是用户说的"折叠按钮体验不好"；
 *   · 而 Logseq / Roam 的 Journal 列表干脆没有标题（条目自带日期），
 *     Obsidian 则把每日笔记当普通笔记列出来 —— 平铺才是主流。
 *
 * 随它一起删掉的样式（不留占位，需要时按上面的口径重新加）：
 *   · 月标题本体与它的悬停 / 焦点 / 折叠箭头过渡（`.daily-month*`）；
 *   · 标题内的年份 / 月份 / 篇数三格（`.daily-month-year / -label / -count`）；
 *   · 折叠态的 `.list-card-hidden { display: none }` —— 折叠没了就没有"被折叠
 *     月份的卡片"这种状态，模板已改为直接 `v-for="n in items"`。
 */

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

/* 骨架屏脉冲：同上，改由 `<html data-motion>` 驱动（系统偏好只是默认值）。 */
:root[data-motion='reduce'] .sk-line {
  animation: none;
}
</style>
