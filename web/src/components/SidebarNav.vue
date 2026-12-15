<script setup lang="ts">
// 4.4.1 左侧栏（自上而下四段）+ 4.4.3.1 文件夹树 / 标签的右键菜单。
//
// 【方案书第 15 章审查补录】4.4.1「三栏布局」此前未被 15.4 任何子阶段认领
// （M3.1 只写了 4.11 / 5.1 / 13 章 / 12 章 / 11.1），结果是三栏骨架无处落地：
// 列表页与编辑器页各自全屏，桌面端没有"左 240 / 中 320 / 右自适应"的结构。
// 现补入 **M3.1（第 1 批）**——它是其余所有页面的地基，与路由守卫同批。
//
// 本组件只负责左栏**内容**，宽度 / 折叠 / 抽屉形态由 AppShell（4.4.4）控制。
//
// 四段（4.4.1 明文，**顺序固定**）：
//   ① 快速访问（六项，不随使用频率变化）
//   ② 笔记本 + 文件夹树
//   ③ 标签
//   ④ 底部固定（写作热图迷你 + 设置）
// 另：任务 / 看板 / 日历 / 图谱 / 标签管理 / 模板管理 / 附件管理 / 导入导出 /
// 写作统计是**视图**，单列在快速访问下方的独立分组（它们占右侧主区域，
// 与"筛选笔记"不是一类东西）。【M3 第 5 批】这九项已全部落地。
//
// 【M3 第 4 批 · UI 修复】折叠态由"文字缩写块"改为**真图标**。
//
// 原实现为了避免在补录路径上引入新图标名，折叠态用文字前两字的缩写块
// （"今日""收件"…）。它满足"零新增依赖"，但不满足**行业标准**：56px 的图标条
// （icon rail）里出现两个汉字，既不是图标也不是文字标签 —— 用户实测反馈
// "折叠后第一栏还是一堆字"。
//
// 现改为图标，**且不构成新增依赖**：`@lucide/vue` 已是 2.2 锁定的图标库
// （编辑器、列表都在用），这里只是引用同一包里已存在的图标名。
//
// 【关于确认对话框】删除文件夹 / 删除标签走 4.12 的**全局**确认对话框
// （`ConfirmDialog.vue`）—— 4.12 把它列为"全局唯一、任何页面不得自造"的反馈
// 组件，且 C 项明写"页面不得各写一套"。原生 confirm 的按钮文案、默认焦点
// （4.12 要求落在"取消"）、主按钮危险色均不可控，且阻塞主线程。
//
// **新建 / 重命名仍用原生 `window.prompt`**：它们是输入型而非确认型，文案与
// 焦点要求都不适用。【M3 第 5 批】标签管理页（TagsView）已带完整表单落地，
// 但本文件的 prompt 入口是 4.11 表格里"文件夹管理 → 侧边栏长按 / 右键"的
// **明文规定入口**（4.11 把文件夹管理定义为侧栏操作而非独立页面），故保留；
// 两处并存不构成功能重复 —— 前者是随手新建，后者是成体系管理。

import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import {
  Archive,
  ArrowLeftRight,
  CalendarDays,
  ChartColumn,
  ChevronRight,
  ChevronsDownUp,
  ChevronsUpDown,
  Clock,
  Columns2,
  FileText,
  FolderTree,
  Inbox,
  LayoutTemplate,
  Maximize2,
  Minimize2,
  MoreHorizontal,
  Network,
  PanelLeftClose,
  PanelLeftOpen,
  Paperclip,
  Pin,
  Plus,
  Settings,
  Search,
  Command,
  SquareCheck,
  Star,
  Tags,
  Trash,
} from '@lucide/vue'
import { api, ApiRequestError } from '../api/client'
import { bindingFor, prettyCombo } from '../composables/useKeybindings'
import { onLongPress } from '../composables/useGestures'
import ConfirmDialog from './ConfirmDialog.vue'
import ContextMenu from './ContextMenu.vue'
import PanelPopover from './PanelPopover.vue'
import PickerDialog from './PickerDialog.vue'
import WritingStatsPanel from './WritingStatsPanel.vue'
import { recentNotes } from '../state/recents'
import { DEFAULT_TAG_COLOR } from '../tags/palette'
import { countChildTags } from '../tags/hierarchy'
import { pushToast } from '../ui/toast'

/** 4.4.1：快速访问六项，顺序固定。 */
type QuickKey = 'today' | 'inbox' | 'all' | 'favorite' | 'archived' | 'trash'
/** 4.4.1：视图分组（占右侧主区域）。 */
type ViewKey = 'tasks' | 'kanban' | 'calendar' | 'graph' | 'tags' | 'templates' | 'attachments' | 'transfer' | 'stats'

const emit = defineEmits<{
  /*
   * `'settings'` 必须**显式列进联合类型**：模板里"设置"按钮 emit 的就是它，
   * 漏了这一项时 `vue-tsc` 报 TS2345。而运行时它照样派发，父组件的 handler
   * 类型里没有这个分支 —— 这就是"点了没反应"最难查的一种（类型与运行不一致）。
   * 【第二十轮】父组件（AppShell）现在打开设置窗体（SettingsDialog），
   * 主题选择等偏好在该窗体里完成。
   */
  (e: 'navigate', key: QuickKey | ViewKey | 'pinned' | 'settings'): void
  /** 选中文件夹 / 标签 → 收窄列表。传 null 表示回到"全部"。 */
  (e: 'select-folder', id: number | null, name: string): void
  (e: 'select-tag', id: number | null, name: string): void
  /**
   * 折叠 / 展开为**图标条**（icon rail）。
   *
   * 状态仍由 AppShell 持有（4.4.4：折叠是外壳的形态，不是导航的内容），
   * 导航只上报"用户点了"，避免两处各存一份 collapsed 而后漂移。
   */
  (e: 'toggle-collapse'): void
  /**
   * 【M3 第 4 批 · UI 修复】**沉浸模式**：收起第一栏与第二栏，只留编辑区。
   *
   * 与 `toggle-collapse` 是**两个不同的折叠**，不能合并成一个"折叠"：
   *   · `toggle-collapse` = 第一栏变窄（240 → 56px 图标条），列表与编辑区不变；
   *   · `toggle-focus`    = 第一栏与第二栏一起收起，编辑区吃满剩余宽度。
   * 二者目标不同（省横向空间 vs 进入写作），行业里也是两个独立入口。
   */
  (e: 'toggle-zen'): void
  /**
   * 【第四十七轮】平板横屏档（840–1080px）"固定侧边栏"：抽屉 → 占位栏。
   * 4.2 / 4.4.4 要求这一档"可固定或折叠，用户选择存 localStorage"，
   * 此前只有读取没有写入入口（`pinned` 永远为 false），故补这个上报事件。
   */
  (e: 'pin'): void
  /** 折叠态点击"文件夹 / 标签"图标：请求恢复展开态（层级信息无法用图标表达）。 */
  (e: 'expand'): void
}>()

const props = withDefaults(
  defineProps<{
    collapsed?: boolean
    /**
     * ≤ 1080px 时用户选择"固定"（侧边栏占位而非浮层）。
     *
     * 只有它为真时折叠按钮才有意义：抽屉态下侧边栏根本不占栏位，
     * 折叠它没有任何可见效果（抽屉本就靠遮罩关闭）。
     */
    pinned?: boolean
    /**
     * 【第四十四轮】沉浸模式**当前是否开启**。
     *
     * 只用于按钮自己的状态表达（图标 `Maximize2` ⇄ `Minimize2` + `aria-pressed`）。
     * 状态仍归 AppShell —— 这里收的是**只读**副本，导航不写它。
     *
     * 为什么需要：沉浸模式开启了，按钮却仍显示"进入"的图标与文案，用户无法从
     * 按钮判断"再点一下会回到哪"。而侧边栏在沉浸态是 `display: none`，这个按钮
     * 只在折叠（56px 图标条）而非沉浸时可见 —— 折叠态没有文字，图标就是唯一线索。
     */
    zen?: boolean
  }>(),
  { collapsed: false, pinned: false, zen: false },
)

/*
 * ── 【第二十五轮】当前在哪：快速访问项与视图项的**高亮真源** ────────────
 *
 * 此前两侧都无高亮：点「收藏」后中间栏标题虽变成"收藏"，但侧栏六项
 * 毫无变化 —— 用户实测把这种状态描述成"第二栏没有切换"。行业口径
 * （Apple Reminders / Apple Mail / VS Code / Notion 一致）：侧边栏必须
 * 标出当前所处的智能列表或视图，它是"我在哪"的第一信号，比中间栏
 * 顶部那小行标题更靠近用户视线。
 *
 * 两条高亮走**两个真源**，因为两类导航的落点性质不同：
 *   · 快速访问项（全部 / 收藏 / 归档）改的是**列表筛选态**，不产生
 *     路由变化 ⇒ 只能由点击方（本组件）记录，路由推导不出来；
 *   · 视图项（任务 / 看板 / 日历 / …）是**路由** ⇒ 由 route.path 推导，
 *     刷新、前进后退都自动正确，不需要第二个写入方。
 *
 * 互斥：点视图项清掉快速项高亮（视图占第三栏，与"在看哪个筛选"无关）；
 * 路由回到视图路径时同样清（用户可能用了浏览器后退）。
 */
const route = useRoute()

/** 快速访问当前项（'' = 无）。点文件夹 / 标签 / 视图时清空。 */
const activeQuick = ref<QuickKey | ''>('')

/** 视图路径 → 视图 key（看板是 /tasks?view=kanban，与 AppShell 入口一致）。 */
const activeView = computed<string>(() => {
  const p = route.path
  if (p === '/tasks') return route.query.view === 'kanban' ? 'kanban' : 'tasks'
  if (p === '/calendar') return 'calendar'
  if (p === '/graph') return 'graph'
  if (p === '/tags') return 'tags'
  if (p === '/templates') return 'templates'
  if (p === '/attachments') return 'attachments'
  if (p === '/transfer') return 'transfer'
  return ''
})

/** 路由进入任何视图路径 ⇒ 快速访问高亮作废（视图与筛选是两件事）。 */
watch(
  () => route.path,
  () => {
    if (activeView.value !== '') activeQuick.value = ''
  },
)

/**
 * 【第二十七轮】「回收站」的选中态**必须从路由推导**。
 *
 * 它在 4.4.1 的六项快速访问里，但落地形态与其他五项不同：`/trash` 是**第三栏
 * 的视图路由**（回收站列表占右侧主区），不是中间栏的筛选态。原先把它记进
 * `activeQuick`（点击态）会产生两个具体错误：
 *
 *   ① 在回收站里点开一篇笔记（路由 `/note/:uid`）→ 右侧已不是回收站，
 *      侧栏「回收站」却仍然高亮（"我在回收站"是假的）；
 *   ② 刷新 / 浏览器前进后退回到 `/trash` → 高亮丢失（点击态没有第二次写入方）。
 *
 * 路由是真源，这条与多标签的 `currentUid`、视图项的高亮同一条纪律。
 */
const activeTrash = computed(() => route.path === '/trash')

/**
 * 快速访问项是否高亮（`activeQuick` 只覆盖"列表筛选态"这一种）。
 *
 * · `trash` → 路由（见 `activeTrash`）；
 * · `today` → 点击态（【第三十七轮】口径反转，原因见下）；
 * · 其余四项（收件箱 / 全部 / 收藏 / 归档）→ 点击态，因为它们只改列表筛选，
 *   路由推导不出来。
 *
 * 【第三十七轮 · 反转】原口径是「今日笔记是动作，不设持久高亮」（Obsidian 的
 * "Open today's daily note" 是命令面板里的一条命令，没有位置）。但本产品的
 * 今日笔记**现在有列表上下文**：点了之后第二栏显示的是"每日笔记"这一批，
 * 用户确实"在"某个位置。行业对照（Craft 的 Daily Notes 侧栏项）会亮。
 * 不亮反而是缺陷：屏幕左侧写着六项导航，没有任何一项能回答"我现在在哪"。
 */
function quickActive(key: QuickKey): boolean {
  if (key === 'trash') return activeTrash.value
  return activeQuick.value === key
}

interface Entry {
  key: QuickKey | ViewKey
  text: string
  /**
   * 折叠态（56px 图标条）显示的图标组件。
   *
   * 【M3 第 4 批 · UI 修复】图标**必须逐项给全**：折叠态下文字标签全部隐藏，
   * 缺一个图标就等于该项在折叠态凭空消失（而它的展开态还在），用户会据此
   * 认为"折叠后功能少了一半"。图标取自已锁定的 `@lucide/vue`（2.2），
   * 不新增依赖。
   */
  icon: unknown
  /**
   * 【第二十七轮】`title` 的补充说明（只给"名字本身说不清行为"的项用）。
   *
   * 例：「今日笔记」的字面意思是"今天的笔记"，但它实际是**取或建**当天那一篇。
   * 缺省的 `title` 只重复文字（"今日笔记"），等于没有提示 —— 用户点下去才知道
   * 会新建。`hint` 只在需要解释时才写，避免整列 `title` 变成长句。
   */
  hint?: string
}

/** 快速访问项（【第二十五轮】从 Entry 收窄 key：onItem 只服务这一类）。 */
interface QuickEntry extends Entry {
  key: QuickKey
}

const QUICK: QuickEntry[] = [
  {
    key: 'today',
    text: '每日笔记',
    icon: CalendarDays,
    /*
     * 【第二十七轮】提示必须写清"不存在则创建"，否则这项读起来像"筛选出今天的笔记"。
     *
     * 它是 5.15.4 的**每日笔记**入口：按用户时区算今天，取当天那篇，没有就当场
     * 建一篇（标题 = 日期、正文为空、直接进编辑态）。幂等 —— 第二次点打开的还是
     * 同一篇，不会堆出一堆"今天"。
     *
     * 【第四十四轮 · 统一叫法】名称从「今日笔记」改成**「每日笔记」**：第一栏叫
     * "今日笔记"、第二栏列表标题叫"每日笔记"，同一个东西两个名字，用户会以为是
     * 两种不同的列表（用户实测原话："每日笔记作为统一叫法，不要第一栏叫今日笔记，
     * 第二栏叫每日笔记"）。行业里也没有"今日笔记"这个词 —— Obsidian 是 Daily
     * Notes、Logseq 是 Journals、Day One 是 Daily Entries。
     */
    hint: '每日笔记：打开今天这一篇（首次点击自动创建，标题为日期）',
  },
  {
    key: 'inbox',
    text: '收件箱',
    icon: Inbox,
    /*
     * 【第四十四轮】收件箱的口径必须写在入口上。
     *
     * 用户实测问："给收件箱里的笔记加了标签后它仍在收件箱里，这对吗？"——
     * **对的**：收件箱是"位置"（未归入任何文件夹的笔记都在这里），标签是另一
     * 个维度，打标签不改变位置（Apple Notes 的 Inbox / Evernote 的默认笔记本
     * 同此）。但按钮上只有"收件箱"三个字，用户无从知道这条口径，于是把"打标签
     * 后还在"当成了 bug。提示语是这一条口径唯一的可见出口。
     */
    hint: '收件箱：还没归入任何文件夹的笔记（打标签不改变位置）',
  },
  { key: 'all', text: '全部笔记', icon: FileText },
  { key: 'favorite', text: '收藏', icon: Star },
  { key: 'archived', text: '归档', icon: Archive },
  { key: 'trash', text: '回收站', icon: Trash },
]

/*
 * 【第二十三轮 · 图标去重】「任务」原先用的是 `ListChecks`，与**中间栏顶部
 * 的"多选"按钮**同一个图标 —— 同一屏上两个形状相同、语义无关的入口
 * （一个是"去看所有任务"，一个是"勾选一批笔记"），用户无法靠图标区分。
 *
 * 图标的**唯一性**是导航可用性的底线：侧边栏折叠成 56px 图标条后没有文字，
 * 重复图标会直接变成"两个说不清是什么的按钮"。
 *
 * 换法取"任务 = 一张清单上的已完成项"这个最直白的语义：`SquareCheck`
 * （方框 + 勾）与 `ListChecks`（整列都带勾）形状差异明显，且与任务列表里
 * 未完成项的 `Circle`（空心圆）同属"勾选"家族、不同形状。
 */
const VIEWS: Entry[] = [
  { key: 'tasks', text: '任务', icon: SquareCheck },
  { key: 'kanban', text: '看板', icon: Columns2 },
  { key: 'calendar', text: '日历', icon: CalendarDays },
  { key: 'graph', text: '图谱', icon: Network },
  { key: 'tags', text: '标签管理', icon: Tags },
  { key: 'templates', text: '模板管理', icon: LayoutTemplate },
  { key: 'attachments', text: '附件管理', icon: Paperclip },
  { key: 'transfer', text: '导入导出', icon: ArrowLeftRight },
  { key: 'stats', text: '写作统计', icon: ChartColumn },
]

/*
 * 【M3 第 4 批 · UI 修复】侧边栏**不再提供"置顶"入口**。
 *
 * 置顶与收藏的分工（此前二者在侧边栏并列，功能上是同一件事做了两遍）：
 *
 *   · **收藏 = 集合**：这些笔记对我重要，故在侧边栏有一个总览入口，
 *     任何上下文下都能一步到达。
 *   · **置顶 = 位置**：这篇笔记在**当前列表里固定排最前**（覆盖用户选的排序）。
 *     它是排序优先级，不是"又一类重要笔记"。给它也开一个"列出所有置顶"的入口，
 *     那就只是收藏换了个名字 —— 用户完全可以合理地问"我为什么不直接用收藏"。
 *
 * 故置顶**不设独立入口**：它只在列表里表现为"排在最前 + 卡片上的置顶徽标"，
 * 操作入口仍在右键菜单（置顶 / 取消置顶）。这与 Bear / Joplin / Apple Notes
 * 的行为一致 —— 它们的 pin 都是位置属性，没有 pin 列表页。
 */

// ── 5.15.1 文件夹树 / 5.15.2 标签 ──────────────────────────────────────

interface FolderNodeDTO {
  id: number
  name: string
  noteCount: number
  isSystem: boolean
  children?: FolderNodeDTO[]
}
interface TagDTO {
  id: number
  name: string
  color: string
  noteCount: number
}

const tree = ref<FolderNodeDTO[]>([])
const tags = ref<TagDTO[]>([])
const expanded = ref<Set<number>>(new Set())
const activeFolder = ref<number | null>(null)
const activeTag = ref<number | null>(null)
/** 当前选中的标签完整名（扁平列表按名字标记选中，收窄也走这个名字）。 */
const activeTagName = ref('')

/*
 * 【第十轮 · 标签溢出】标签多起来时不能把文件夹树、最近查看全推到屏幕外。
 *
 * 行业口径（Bear 的 Tag 列表、Obsidian 的 tag pane、Notion 侧栏的
 * "private / favourites" 分段）一致是**分组内限量 + 显式"显示全部"**：
 * 侧栏不是一个无限长的页面，它是导航；一个分组吃掉整屏就等于别的分组
 * 不可用。默认只渲染前 8 个标签，展开后给这一组**自己的**滚动容器
 * （限高 40vh），不是让整个侧栏跟着变长。
 */
const TAG_COLLAPSED_LIMIT = 8
const tagShowAll = ref(false)

/*
 * 【第十轮 · 批量展开 / 折叠】**只有文件夹段头**有「⋯」菜单。
 *
 * 行业评审：VS Code 资源管理器有 "Collapse Folders in Explorer"、
 * Obsidian 有 "Collapse all folders"、Joplin 有笔记本的展开/折叠全部；
 * Notion / Apple Notes 没有。共同点是都不常驻一排按钮 —— 批量动作是低频
 * 整理操作，常驻图标会与每行自己的 caret 抢权重；单个节点用行首 caret
 * 与 ← / → 键，不另造按钮。
 *
 * 【第十一轮】标签区**不再有**这个菜单：标签是扁平集合，没有层级可展开 /
 * 折叠。给扁平列表配「展开全部 / 折叠全部」是语义错误（用户实测指出的），
 * 标签多起来时的正解是限量 + 「显示全部」+ 分组内滚，见 TAG_COLLAPSED_LIMIT。
 */
const bulkAnchor = ref<HTMLElement | null>(null)
const bulkOpen = ref(false)

function openBulkMenu(e: MouseEvent): void {
  const btn = e.currentTarget as HTMLElement
  if (bulkOpen.value) {
    bulkOpen.value = false
    return
  }
  bulkAnchor.value = btn
  bulkOpen.value = true
}

// ──【M3 第 4 批 · UI 修复】文件夹树：**任意层级**渲染 ──────────────────────
//
// 后端 `GET /api/folders/tree` 本来就是**无限层级**（5.15.1：`parent_id` 自引用，
// 递归 CTE），但前端此前**硬编码只画两层**（父 + 一层子），第三层及更深的文件夹
// 在界面上彻底不可见、不可点 —— 数据有、界面没有，是"功能缺失"而非"没实现"。
// （注释原文写"个人场景层级有限，递归一层足够"——这个判断没有依据：导入
// `工作/项目A/2026` 这类嵌套路径的笔记就会造出三层，见 5.11 导入。）
//
// 改法：把树**展平**成 `{节点, 深度}` 的列表再渲染。为什么不写递归子组件：
// 递归组件要额外处理 props 透传、事件冒泡与 scoped 样式作用域，而这里的层级
// 在个人场景下 < 10，展平后一个 `v-for` 就够（1.2 复杂度禁令）。
interface FlatFolder {
  node: FolderNodeDTO
  depth: number
  hasChildren: boolean
}

/*
 * 【第三十六轮 · 收件箱去重】文件夹树**跳过系统文件夹**（`isSystem: true`，
 * 全库仅"收件箱"一个）。
 *
 * 后端 `folderService.go` 的注释写得很明确："收件箱是系统文件夹：不可删除、
 * 不可重命名、**不出现在笔记本列表中** —— 由前端按 isSystem 字段过滤实现，
 * 因此 5.15.1 的 tree 响应才必须带 isSystem 一列"。前端这一层**从未实现过滤**，
 * 于是"收件箱"同时出现在「快速访问」与「文件夹」两处，指向同一个 folderId：
 * 用户看到两个入口，点哪个都一样，还会疑惑"为什么文件夹区多了一个不能删的"。
 *
 * 保留「快速访问」那一处（它支持计数、且是 GTD 里每天要进的门），
 * 树里只留用户自己建的文件夹。这也解释了 `.side-tree` 的增删改入口
 * 一直对系统文件夹特判（拒绝重命名 / 移动 / 删除）—— 那些特判存在的理由
 * 就是"它根本不该出现在这里"。
 */
const flatFolders = computed<FlatFolder[]>(() => {
  const out: FlatFolder[] = []
  const walk = (list: FolderNodeDTO[], depth: number): void => {
    for (const n of list) {
      if (n.isSystem) continue
      const kids = n.children ?? []
      out.push({ node: n, depth, hasChildren: kids.length > 0 })
      // 只有展开的节点才递归：折叠的子树不进渲染列表（省的不仅是 DOM，
      // 还有"数了一堆不显示的行"这件事本身）。
      if (expanded.value.has(n.id) && kids.length > 0) walk(kids, depth + 1)
    }
  }
  walk(tree.value, 0)
  return out
})

/*
 * 「展开全部」需要的是**整棵树**里所有可展开节点的 id，而不是 `flatFolders`
 * —— 后者只包含当前已展开的分支（折叠的子树压根没进渲染列表），拿它去
 * 展开会永远差一层。这里单独递归全树，不受展开态影响。
 */
function collectFolderIds(list: FolderNodeDTO[], out: number[]): void {
  for (const n of list) {
    if (n.isSystem) continue
    const kids = n.children ?? []
    if (kids.length) out.push(n.id)
    collectFolderIds(kids, out)
  }
}
const allFolderIds = computed<number[]>(() => {
  const out: number[] = []
  collectFolderIds(tree.value, out)
  return out
})
function expandAllFolders(): void {
  expanded.value = new Set(allFolderIds.value)
  bulkOpen.value = false
}
function collapseAllFolders(): void {
  expanded.value = new Set()
  bulkOpen.value = false
}
/** 右键菜单的「展开此文件夹（含子层）」：只动这一棵子树，不动别的分支。 */
function expandSubtree(root: FolderNodeDTO): void {
  const ids: number[] = []
  collectFolderIds([root], ids)
  const s = new Set(expanded.value)
  for (const id of ids) s.add(id)
  expanded.value = s
}
function collapseSubtree(root: FolderNodeDTO): void {
  const ids: number[] = []
  collectFolderIds([root], ids)
  const s = new Set(expanded.value)
  s.delete(root.id)
  for (const id of ids) s.delete(id)
  expanded.value = s
}

// ──【M3 第 4 批 · UI 修复】标签按 `/` 归类为树 ────────────────────────────
//
/*
 * 【第十一轮 · 标签语义审查】标签 = **扁平的多对多集合**，不分层级。
 *
 * 行业口径：WordPress / Ghost / Hexo / Typecho 等博客与文档系统的 tag 都是
 * 扁平集合；Notion 的「多选」、GitHub Labels、Bear 的标签栏同样没有父子关系。
 * Obsidian / Bear 的 `#work/meeting` 是**命名空间**（可前缀筛选），属于可选的
 * 高级写法而不是树形控件 —— 它们也不会给标签配「折叠全部 / 展开全部」这种
 * 文件夹语义的操作。本项目里层次归属由**文件夹**唯一承担，标签跨文件夹
 * 归类、一篇可挂多个（见 6.4 的不变量）。
 *
 * 旧实现把 `tags.name` 按 `/` 拆成树、造出「虚拟父节点」，是设计越界：后端
 * `tags.name` 从来只存完整字符串、不解析 `/`（见 tagService.go 文件头），前端
 * 单方面造层级，于是出现了用户指出的荒谬组合 —— 标签区里有「折叠全部 /
 * 展开全部」，可标签本身根本没有层级可折叠。
 *
 * 现在改回扁平：一行 = 一条真实标签行，名称原样显示（历史数据里已存在的
 * `A/B` 当普通字符，不再拆树）。后端 `tagPrefix` 前缀筛选保持不变以兼容
 * 历史数据，但界面不再把它表达成树，也不再引导用户用 `/` 建层级。
 */
interface FlatTag {
  /** 标签全名（含历史数据里的 `/`，原样显示，也是收窄用的筛选前缀）。 */
  fullName: string
  id: number
  color: string
  count: number
}

/**
 * 扁平标签列表：一行对应 `tags` 表里的一条真实记录。
 *
 * 排序放在前端是为了让顺序不随接口返回顺序漂移（后端 `ListTags` 只按 name
 * 排序，但历史数据里大小写 / 全角会让 SQLite 的二进制序与中文习惯不一致）。
 */
const flatTags = computed<FlatTag[]>(() =>
  [...tags.value]
    .sort((a, b) => a.name.localeCompare(b.name, 'zh-Hans-CN'))
    .map((t) => ({
      fullName: t.name,
      id: t.id,
      color: t.color,
      count: t.noteCount ?? 0,
    })),
)

/* 第十轮：限量渲染 + 「显示全部」（见上方 TAG_COLLAPSED_LIMIT 处的行业评审）。 */
const visibleTags = computed<FlatTag[]>(() =>
  tagShowAll.value ? flatTags.value : flatTags.value.slice(0, TAG_COLLAPSED_LIMIT),
)
const tagHidden = computed(() => Math.max(0, flatTags.value.length - visibleTags.value.length))

/** 「收起标签」：回到限量视图。扁平列表没有展开态可收，只需关掉开关。 */
function collapseTagList(): void {
  tagShowAll.value = false
}

/*
 * ARIA treeview 的键盘语义：→ 展开当前、← 折叠当前。
 * 这就是"展开当前 / 折叠当前"的行业做法 —— 不另造按钮，行本身的 caret
 * 与方向键是同一件事（VS Code / Obsidian / macOS Finder 列表视图同款）。
 *
 * 【第十一轮】**只对文件夹树成立**：标签是扁平列表，没有可展开的子层，
 * 因此不再给它绑 ← / →（绑了也是空操作，反而误导键盘用户）。
 */
function onFolderKeydown(e: KeyboardEvent, row: FlatFolder): void {
  if (!row.hasChildren) return
  if (e.key === 'ArrowRight' && !expanded.value.has(row.node.id)) {
    e.preventDefault()
    toggleExpand(row.node.id)
  } else if (e.key === 'ArrowLeft' && expanded.value.has(row.node.id)) {
    e.preventDefault()
    toggleExpand(row.node.id)
  }
}

// ──【M3 第 4 批 · UI 修复】新建文件夹 / 新建标签的**常驻入口** ──────────────
//
// 段头右侧的「+」，行业口径（VNote / QOwnNotes / Bear / Apple Notes / Joplin 一致）：
// 组织类面板的**创建入口挂在段头**，不藏在右键菜单里。
//
// 修复前这是个**死锁**：唯一能建文件夹的入口是右键菜单里的"新建子文件夹"，
// 而它需要一个已存在的节点作为菜单宿主 —— 于是"暂无文件夹"这个空状态下
// 用户**一个文件夹都建不出来**，却没有任何提示告诉他该去哪儿建。
// （与"新建笔记按钮一点左栏就消失"是同一类缺陷：主操作只有隐藏入口。）
//
// 输入沿用 4.4.3.1 已确立的原生 `window.prompt`（该处明文："新建 / 重命名仍用
// 原生 window.prompt：它们是输入型而非确认型"）—— 与右键菜单保持同一种交互，
// 不为一个入口另发明一套行内输入控件。
async function createFolder(): Promise<void> {
  const name = window.prompt('新建顶层文件夹的名称', '')
  if (!name || !name.trim()) return
  try {
    await api.post('/api/folders', { name: name.trim() })
    await loadTree()
    pushToast('已新建文件夹', 'info')
  } catch (e) {
    pushToast(e instanceof ApiRequestError ? e.message || '新建失败' : '新建失败', 'error')
  }
}

/**
 * 新建标签。
 *
 * 【第十一轮】不再引导 `/` 层级：标签是扁平集合（见 FlatTag 处的行业评审），
 * 层次归属用文件夹。旧提示语「用 / 表示层级，如 工作/会议」会让用户以为
 * 标签有父子关系，进而期待一套根本不存在的树操作 —— 用户实测正是这么问的。
 *
 * 输入含 `/` 时直接拒绝并说明原因；历史数据里已有的 `A/B` 仍原样显示，
 * 后端前缀筛选也保留兼容，只是不再新增这种含混命名。
 *
 * 【第七十三轮】默认色与管理页共用 `tags/palette.ts` 的同一个常量。
 */
async function createTag(): Promise<void> {
  const name = window.prompt('新建标签的名称', '')
  if (!name || !name.trim()) return
  const clean = name.trim()
  if (clean.includes('/')) {
    pushToast('标签不支持层级。需要层级请使用文件夹；标签可跨文件夹归类。', 'error')
    return
  }
  try {
    await api.post('/api/tags', { name: clean, color: DEFAULT_TAG_COLOR })
    await loadTags()
    pushToast('已新建标签', 'info')
  } catch (e) {
    // 409 ALREADY_EXISTS 是唯一可预期的失败（标签名 UNIQUE）。
    pushToast(e instanceof ApiRequestError ? e.message || '新建失败' : '新建失败', 'error')
  }
}

async function loadTree(): Promise<void> {
  try {
    tree.value = (await api.get<FolderNodeDTO[]>('/api/folders/tree')) ?? []
  } catch {
    // 树加载失败不拖垮整个导航：其余段照常可用。
  }
}

async function loadTags(): Promise<void> {
  try {
    tags.value = (await api.get<TagDTO[]>('/api/tags')) ?? []
  } catch {
    // 同上。
  }
}

onMounted(() => {
  void loadTree()
  void loadTags()
  window.addEventListener('gnote:notes-changed', onNotesChanged)
  window.addEventListener('gnote:daily-scope', onDailyScope)
})

/*
 * 【第三十七轮】「今日笔记」从**动作**升格为**位置**，侧栏要跟着亮。
 *
 * 判定权不在侧栏：列表页才是"当前上下文"的所有者（它可能被筛选、被文件夹
 * 收窄、被视图退出改变），故由列表在 `dailyMode` 变化时广播，侧栏只负责
 * 把高亮对齐过去。这样"在每日笔记列表里点一篇别的笔记 → 高亮仍在今日笔记"
 * 也自动成立（列表上下文没变）。
 */
function onDailyScope(e: Event): void {
  const active = (e as CustomEvent<{ active?: boolean }>).detail?.active === true
  if (active) {
    // 每日笔记是独立上下文：文件夹 / 标签的收窄已被列表清掉，侧栏不能还亮着。
    activeFolder.value = null
    activeTag.value = null
    activeTagName.value = ''
    activeQuick.value = 'today'
  } else if (activeQuick.value === 'today') {
    // 退出每日笔记（用户点了别的筛选 / 文件夹）：高亮交给那次点击自己设置。
    // 只在高亮仍停在 today 时清，避免覆盖刚设置的 'favorite' 之类。
    activeQuick.value = ''
  }
}

/*
 * 【第九轮 · 文件夹 / 标签计数不刷新】
 *
 * `noteCount` 由后端现算（`/api/folders/tree` 与 `/api/tags`），而这两个接口
 * 此前**只在挂载时各拉一次** —— 之后新建 / 移入 / 打标签 / 删除都不会重拉，
 * 用户看到的就是"文件夹数量永远是 0，移进去也不变"。
 *
 * 刷新时机由数据变更方广播（列表页的新建 / 批量 / 删除，编辑器属性面板的
 * 移动与打标签），侧栏只负责重拉。合并到一帧里执行：一次批量操作可能连发
 * 多个事件，逐个拉会把接口打成串。
 */
let notesChangedTimer = 0
function onNotesChanged(): void {
  if (notesChangedTimer !== 0) return
  notesChangedTimer = window.setTimeout(() => {
    notesChangedTimer = 0
    void loadTree()
    void loadTags()
  }, 120)
}

onBeforeUnmount(() => {
  window.removeEventListener('gnote:notes-changed', onNotesChanged)
  window.removeEventListener('gnote:daily-scope', onDailyScope)
  if (notesChangedTimer !== 0) window.clearTimeout(notesChangedTimer)
})

// ── 4.4.3.1 文件夹树节点 / 标签的右键菜单 ────────────────────────────────

interface MenuItem {
  key: string
  text: string
  hint?: string
  danger?: boolean
}

const menuOpen = ref(false)
const menuX = ref(0)
const menuY = ref(0)
/** 菜单挂在什么上：文件夹节点 / 标签。 */
const menuKind = ref<'folder' | 'tag'>('folder')
const menuFolder = ref<FolderNodeDTO | null>(null)
// ── 4.12：确认对话框（全局唯一组件）───────────────────────────────────
const confirmPayload = ref<{ title: string; detail: string; confirmText: string } | null>(null)
/** 确认后要执行的动作：对话框是异步的，原同步流程拆成"存动作 + 稍后跑"。 */
const pendingAction = ref<(() => Promise<void>) | null>(null)

async function onConfirmed(): Promise<void> {
  const fn = pendingAction.value
  confirmPayload.value = null
  pendingAction.value = null
  if (!fn) return
  try {
    await fn()
  } catch (e) {
    pushToast(e instanceof Error ? e.message : '操作失败', 'error')
  }
}

function onConfirmClosed(): void {
  confirmPayload.value = null
  pendingAction.value = null
}

const menuTag = ref<TagDTO | null>(null)

/** 4.4.3.1 表格：新建子文件夹 / 重命名 / 移动到… / 上移 / 下移 / 删除。 */
const folderMenuItems = computed<MenuItem[]>(() => {
  const f = menuFolder.value
  if (!f) return []
  return [
    /* 第十轮：行级的"展开当前 / 折叠当前"放在右键菜单，与段头的批量动作分开。 */
    { key: 'expand-subtree', text: '展开此文件夹（含子层）' },
    { key: 'collapse-subtree', text: '折叠此文件夹' },
    { key: 'new', text: '新建子文件夹' },
    { key: 'rename', text: '重命名', hint: f.isSystem ? '系统文件夹拒绝重命名（5.15.1）' : '' },
    { key: 'move', text: '移动到…', hint: f.isSystem ? '系统文件夹不可移动' : '' },
    { key: 'up', text: '上移' },
    { key: 'down', text: '下移' },
    { key: 'delete', text: '删除', danger: true },
  ]
})

/** 4.4.3.1 表格：重命名 / 改色 / 删除。 */
const TAG_MENU_ITEMS: MenuItem[] = [
  { key: 'rename', text: '重命名' },
  { key: 'color', text: '改色' },
  { key: 'delete', text: '删除', danger: true },
]

const COLORS: { key: string; text: string }[] = [
  { key: '#e05252', text: '红' },
  { key: '#e08a3c', text: '橙' },
  { key: '#4a9e5c', text: '绿' },
  { key: '#3f7fd0', text: '蓝' },
  { key: '#8a5cc4', text: '紫' },
  { key: '#8a8a8a', text: '灰' },
]

const pickerOpen = ref(false)
const pickerTitle = ref('')
const pickerOptions = ref<{ key: string; text: string }[]>([])
const pickerKind = ref<'folder-move' | 'tag-color'>('folder-move')

function openMenu(e: MouseEvent, kind: 'folder' | 'tag'): void {
  e.preventDefault()
  e.stopPropagation()
  menuKind.value = kind
  menuX.value = e.clientX
  menuY.value = e.clientY
  menuOpen.value = true
}

function onFolderContextMenu(e: MouseEvent, f: FolderNodeDTO): void {
  menuFolder.value = f
  openMenu(e, 'folder')
}

function onTagContextMenu(e: MouseEvent, t: TagDTO): void {
  menuTag.value = t
  openMenu(e, 'tag')
}

/**
 * 4.3.6 **长按 = 右键菜单的触屏等价入口**（第六十轮补）。
 *
 * 缺了这一环，触屏设备上"右键"这条与 `@contextmenu` 绑死的链路**完全不可达**：
 * 移动端浏览器不会为一次普通点击派发 contextmenu，手指按住 500 ms 只会弹出
 * 系统自己的菜单（或什么都不发生）。于是文件夹与标签的全部高级动作 —— 重命名、
 * 新建子级、移动、上/下移、删除、标签改色 —— 在手机和平板上**一项都点不到**。
 * 这不是"少个快捷方式"，是整组功能缺失，直接违反 4.3.6「手势必须有等价菜单
 * 入口」的反向要求：**菜单也必须有等价的手势入口**。
 *
 * 判定逻辑复用既有的 `onLongPress`（阈值 500 ms、位移 > 10 px 取消、
 * 忽略鼠标），不另写第二套常量 —— 两处的时长一旦分叉，用户学的是一个手感、
 * 得到的是两个结果。
 */
type RowRef = Element | { $el: unknown } | null

function rowElement(el: RowRef): HTMLElement | null {
  if (el instanceof Element) return el as HTMLElement
  if (el && typeof el === 'object' && '$el' in el) {
    const inner = (el as { $el: unknown }).$el
    return inner instanceof Element ? (inner as HTMLElement) : null
  }
  return null
}

/** key → 解绑函数。按 key 记录是为了让行被复用 / 卸载时能精确解绑。 */
const longPressUnbinds = new Map<string, () => void>()

function bindLongPress(el: RowRef, key: string, cb: (e: PointerEvent) => void): void {
  const prev = longPressUnbinds.get(key)
  if (prev) {
    prev()
    longPressUnbinds.delete(key)
  }
  const node = rowElement(el)
  if (!node) return
  longPressUnbinds.set(
    key,
    onLongPress(node, (e) => {
      // PointerEvent 自带 clientX / clientY 与 preventDefault，
      // 正是 ContextMenu 定位与"拦掉系统菜单"两件事要的。
      cb(e)
    }),
  )
}

onBeforeUnmount(() => {
  for (const u of longPressUnbinds.values()) u()
  longPressUnbinds.clear()
})

function errText(e: unknown, fallback: string): string {
  return e instanceof ApiRequestError ? e.message || fallback : fallback
}

/** 拍平树，供"移动到…"的目标列表使用（排除自身及其子孙，5.15.1 禁止成环）。 */
function flatten(nodes: FolderNodeDTO[], out: FolderNodeDTO[] = []): FolderNodeDTO[] {
  for (const n of nodes) {
    out.push(n)
    if (n.children?.length) flatten(n.children, out)
  }
  return out
}

function descendantsOf(id: number): Set<number> {
  const out = new Set<number>()
  const walk = (nodes: FolderNodeDTO[]): void => {
    for (const n of nodes) {
      out.add(n.id)
      if (n.children?.length) walk(n.children)
    }
  }
  const self = flatten(tree.value).find((n) => n.id === id)
  if (self?.children?.length) walk(self.children)
  return out
}

/** 找同层兄弟及其索引（上移 / 下移要用到）。 */
function siblingsOf(id: number): { list: FolderNodeDTO[]; index: number } | null {
  const walk = (nodes: FolderNodeDTO[]): { list: FolderNodeDTO[]; index: number } | null => {
    const i = nodes.findIndex((n) => n.id === id)
    if (i >= 0) return { list: nodes, index: i }
    for (const n of nodes) {
      if (n.children?.length) {
        const r = walk(n.children)
        if (r) return r
      }
    }
    return null
  }
  return walk(tree.value)
}

async function onMenuSelect(key: string): Promise<void> {
  menuOpen.value = false
  try {
    if (menuKind.value === 'folder') {
      const f = menuFolder.value
      if (!f) return
      switch (key) {
        case 'expand-subtree':
          expandSubtree(f)
          return
        case 'collapse-subtree':
          collapseSubtree(f)
          return
        case 'new': {
          const name = window.prompt('新建子文件夹的名称', '')
          if (!name) return
          await api.post('/api/folders', { name, parentId: f.id })
          await loadTree()
          emit('select-folder', f.id, f.name)
          return
        }
        case 'rename': {
          if (f.isSystem) {
            pushToast('系统文件夹不可重命名（5.15.1）', 'error')
            return
          }
          const name = window.prompt('重命名为', f.name)
          if (!name || name === f.name) return
          await api.put(`/api/folders/${f.id}`, { name })
          await loadTree()
          return
        }
        case 'move': {
          if (f.isSystem) {
            pushToast('系统文件夹不可移动', 'error')
            return
          }
          const skip = descendantsOf(f.id)
          skip.add(f.id)
          pickerKind.value = 'folder-move'
          pickerTitle.value = '移动到…（不能移动到自身子树）'
          pickerOptions.value = flatten(tree.value)
            .filter((n) => !skip.has(n.id))
            .map((n) => ({ key: String(n.id), text: n.name }))
          pickerOpen.value = true
          return
        }
        case 'up':
        case 'down': {
          const s = siblingsOf(f.id)
          if (!s) return
          const target = key === 'up' ? s.list[s.index - 1] : s.list[s.index + 1]
          if (!target) {
            pushToast(key === 'up' ? '已在最前' : '已在最后', 'info')
            return
          }
          // 5.15.1：reorder 用 beforeId / afterId 表达"置于某兄弟前后"。
          await api.put(`/api/folders/${f.id}/reorder`, {
            [key === 'up' ? 'beforeId' : 'afterId']: target.id,
          })
          await loadTree()
          return
        }
        case 'delete': {
          if (f.isSystem) {
            pushToast('系统文件夹不可删除（5.15.1）', 'error')
            return
          }
          /*
           * 【第八十轮】确认框必须说清**实际后果**，而后果里有两个前端算不出来的
           * 数字：子树节点数（要递归）和笔记数（列表是懒加载的）。
           * 于是先向服务端要一次预检；失败时回落到"只数当前层的子文件夹"，
           * 宁可能少说一个数字，也不能因为预检挂了就删不了。
           *
           * 文案的底线是**不和用户玩文字游戏**：
           *   · 文件夹结构确实是删掉的（不是软删），只有"含笔记"的那条路径会在
           *     恢复笔记时被重建 —— 空文件夹删了就没了，必须直说；
           *   · 以前写"笔记移入回收站（可恢复）"，用户会以为整棵树都能回来。
           */
          let info: { folders: number; notes: number; folderNames: string[] } | null = null
          try {
            info = await api.get<{ folders: number; notes: number; folderNames: string[] }>(
              `/api/folders/${f.id}/delete-info`,
            )
          } catch {
            /* 预检失败就按本地已知信息降级 */
          }
          const subFolders = info ? Math.max(0, info.folders - 1) : flatten(f.children ?? []).length
          const names = info?.folderNames ?? []
          const nameHint = names.length
            ? `（${names.map((n) => `《${n}》`).join('')}${subFolders > names.length ? ' 等' : ''}）`
            : ''
          const notes = info?.notes ?? null
          let detail: string
          if (notes !== null && notes > 0) {
            detail =
              subFolders > 0
                ? `《${f.name}》下还有 ${subFolders} 个子文件夹${nameHint}与 ${notes} 篇笔记。\n` +
                  `删除后：文件夹结构删除；这 ${notes} 篇笔记移入回收站，` +
                  `保留期内可恢复，恢复时会按原路径自动重建文件夹。`
                : `《${f.name}》中有 ${notes} 篇笔记。\n` +
                  `删除后：文件夹删除；笔记移入回收站，保留期内可恢复，` +
                  `恢复时会自动重建这个文件夹。`
          } else if (subFolders > 0) {
            detail =
              `《${f.name}》下还有 ${subFolders} 个子文件夹${nameHint}，其中没有笔记。\n` +
              `删除后：整棵子树一并删除，不可恢复（空文件夹不会进回收站）。`
          } else {
            detail = `《${f.name}》是空文件夹，删除后不可恢复。`
          }
          confirmPayload.value = {
            title: '删除文件夹',
            detail,
            confirmText: '删除',
          }
          pendingAction.value = async () => {
            await api.del(`/api/folders/${f.id}`)
            pushToast('已删除，其中笔记已移入回收站', 'info')
            await loadTree()
            emit('select-folder', null, '')
          }
          return
        }
      }
      return
    }

    const t = menuTag.value
    if (!t) return
    switch (key) {
      case 'rename': {
        const oldName = t.name
        const name = window.prompt('重命名为', t.name)
        if (!name || name === t.name) return
        await api.put(`/api/tags/${t.id}`, { name })
        await loadTags()
        // D2：标签层级是纯前端按 `/` 拆段的表达（5.15.2），改名**刻意不级联**。
        // 不提示的话，用户会以为 `工作/会议` 跟着变成了 `职场/会议`。
        const childCount = countChildTags(tags.value, oldName)
        if (childCount > 0) {
          pushToast(`有 ${childCount} 个子标签未跟随改名，请在标签管理中逐个调整`, 'info')
        }
        return
      }
      case 'color': {
        pickerKind.value = 'tag-color'
        pickerTitle.value = '选择标签颜色'
        pickerOptions.value = COLORS
        pickerOpen.value = true
        return
      }
      case 'delete': {
        // 4.11：删除标签不被拒绝，级联移除 note_tags 关联行，笔记本身不受影响。
        confirmPayload.value = {
          title: '删除标签',
          detail: `该标签下还有 ${t.noteCount} 篇笔记。\n删除后：仅移除标签关联，笔记本身不受影响。`,
          confirmText: '删除',
        }
        pendingAction.value = async () => {
          await api.del(`/api/tags/${t.id}`)
          await loadTags()
        }
        return
      }
    }
  } catch (e) {
    pushToast(errText(e, '操作失败'), 'error')
  }
}

async function onPick(key: string): Promise<void> {
  try {
    if (pickerKind.value === 'folder-move') {
      const f = menuFolder.value
      if (!f) return
      await api.put(`/api/folders/${f.id}/move`, { parentId: Number(key) })
      await loadTree()
    } else {
      const t = menuTag.value
      if (!t) return
      await api.put(`/api/tags/${t.id}`, { color: key })
      await loadTags()
    }
  } catch (e) {
    pushToast(errText(e, '操作失败'), 'error')
  }
}

// ── 交互 ────────────────────────────────────────────────────────────

const showLabels = computed(() => !props.collapsed)

/*
 * 【第五十五轮】桌面端的**可见搜索入口**。
 *
 * 用户原话："桌面端，没有搜索按钮，没有像手机端底部的搜索按钮，搜索功能是靠
 * 命令面板吗？"
 *
 * 核实结果：桌面端搜索**只有** `Ctrl+K` 一个入口（4.10 把"桌面入口"写死成
 * 快捷键模态框，"不占栏"）。功能在，但**不可发现** —— 手机有底栏「搜索」，
 * 桌面什么都没有。行业里没有一家是这个做法：快捷键是加速器，不能是唯一入口。
 *   · Notion：侧边栏顶部一行「搜索」+ `Ctrl+K`
 *   · Obsidian：左 ribbon 顶部放大镜 + `Ctrl+Shift+F`
 *   · Linear：侧边栏顶部 Search 行
 *   · Evernote / Bear：列表顶部搜索框
 *
 * 位置取**侧边栏顶部第一行**（不是中间栏标题栏）：中间栏标题行 320px 里已经
 * 排了标题 + 新建 + 模板 + 多选 + ⋯ 四枚图标，再塞第五枚会把标题挤到只剩
 * 两个字；而侧边栏是"导航 + 全局入口"的容器，搜索正是全局入口。
 *
 * 只在 ≥600px 出现（CSS 控制）：手机底栏已经有「搜索」，两处都摆就是第五十三
 * 轮刚删掉的那类重复入口。
 */
const searchCombo = computed(() => prettyCombo(bindingFor('search')))
const paletteCombo = computed(() => prettyCombo(bindingFor('commandPalette')))
function openSearch(): void {
  window.dispatchEvent(new CustomEvent('gnote:command', { detail: { id: 'search' } }))
}
/** 4.13：命令面板的可点入口（触屏上没有 `Ctrl+P`，见模板处注释）。 */
function openPalette(): void {
  window.dispatchEvent(new CustomEvent('gnote:command', { detail: { id: 'palette' } }))
}

function toggleExpand(id: number): void {
  const s = new Set(expanded.value)
  if (s.has(id)) s.delete(id)
  else s.add(id)
  expanded.value = s
}

function pickFolder(f: FolderNodeDTO): void {
  activeTag.value = null
  /*
   * 【第三十六轮 · 修 bug】这里必须**同时清 `activeTagName`**。
   *
   * 标签树的高亮判定读的是 `activeTagName`（虚拟父节点没有 id，只能按名字比），
   * 而清选中原先只把 `activeTag` 置 null —— 于是"点过标签『工作』再点某个
   * 文件夹"之后，侧栏**同时高亮两行**：文件夹（按 id）与『工作』（名字还在）。
   * 用户看到的是"我到底在哪个上下文里"，与"第二栏内容对不上导航"是同一个
   * 观感的两个来源。`pickTagNode` 那边清的是文件夹，两边对称。
   */
  activeTagName.value = ''
  activeFolder.value = f.id
  activeQuick.value = ''
  emit('select-folder', f.id, f.name)
  if (f.children?.length) toggleExpand(f.id)
}

/*
 * 【第十三轮】删掉了 `pickTag`（旧扁平标签项入口，无调用点）。
 *
 * 教训与 4.15 同源：`.vue` 里的死代码 tsc 看不见（它不检查 .vue），只有
 * `vue-tsc` 或实跑能抓到。
 *
 * 【第十一轮】标签改回扁平后，`pickTagNode` 也回归为「点一条真实标签」：
 * 不再有虚拟父节点，也不再顺带展开子树。`fullName` 仍作为 `tagPrefix` 传给
 * 父级 —— 历史数据里含 `/` 的标签依然能按前缀收窄，但界面不做树形表达。
 */
/** 点击一条标签：把中间栏收窄到该标签。 */
function pickTagNode(n: FlatTag): void {
  activeFolder.value = null
  activeTag.value = n.id
  activeTagName.value = n.fullName
  activeQuick.value = ''
  emit('select-tag', n.id, n.fullName)
}

/** 点"全部笔记"要把文件夹 / 标签的收窄一起清掉（两者互斥，见 6.4）。 */
/**
 * 4.8：点"最近查看"里的一条 → 直接打开该笔记。
 *
 * 走路由而不是列表收窄 —— 这一条指的是**某一篇具体的笔记**，不是"某个文件夹
 * 下的全部"。侧边栏本身不发路由（它的职责是导航语义），故经由父级转一次。
 */
function openRecent(uid: string): void {
  window.dispatchEvent(new CustomEvent('gnote:open-note', { detail: { uid } }))
}

function onItem(e: QuickEntry): void {
  /*
   * 【M3 第 4 批 · UI 修复】点"快速访问"时**清掉文件夹 / 标签的高亮**。
   *
   * 原实现只在"全部笔记"这一项上清。于是：点了"工作"文件夹（高亮），再点
   * "收藏" → 列表变成收藏，但左栏"工作"仍高亮着，界面同时在说两件不同的事；
   * 用户只能靠猜才知道当前列表到底按什么收窄。
   *
   * 例外：`all` 还要额外发一次 `select-folder(null)` —— 它同时承担"取消收窄"
   * 的职责（回到全部），其余项只切筛选、不改收窄（归档下仍可停留在某文件夹里，
   * 这是 4.10 允许的叠加）。
   *
   * 【第二十五轮】快速访问项自己也要高亮（见 activeQuick 处的说明）：
   * 六项全部记，不只记 all —— "我在收藏里"和"我在全部里"一样需要被看见。
   */
  /*
   * 【第三十六轮 · 统一"换位置"语义】
   *
   * 快速访问的六个入口分两类，必须区别对待：
   *
   *   · **列表目的地**（全部 / 收藏 / 归档 / 收件箱）—— 它们回答"我在看哪一批
   *     笔记"。点它们等于**换位置**，上一处的文件夹 / 标签收窄必须清掉，否则
   *     列表显示的是 `收藏 ∩ 某个文件夹`，而界面上没有任何地方写着这个交集
   *     （这正是用户报"点标签后第二栏说笔记为空"的同源问题：先点归档再点标签，
   *     结果是归档 ∩ 标签）。
   *     收件箱不清 scope —— `onNavigate('inbox')` 自己会 `setScope(folderId)`
   *     覆盖掉，多清一次只会多发一个请求。
   *   · **去别处**（今日笔记 / 回收站）—— 它们离开列表（打开一篇笔记 / 进回收站
   *     视图），列表上下文**原样保留**：用户在"工作"文件夹里点回收站、再回来，
   *     应该还站在"工作"里。此时也不动侧栏高亮，让用户知道"退回来还在原处"
   *     （Evernote / Bear 同）。
   */
  const LIST_KEYS = new Set(['all', 'favorite', 'archived'])
  if (LIST_KEYS.has(e.key)) {
    activeFolder.value = null
    activeTag.value = null
    activeTagName.value = ''
    emit('select-folder', null, '')
  } else if (e.key === 'inbox') {
    activeFolder.value = null
    activeTag.value = null
    activeTagName.value = ''
  }
  /*
   * 【第二十七轮】两项不由点击记录高亮（口径见 `quickActive`）：
   *   · `trash` → 路由（`/trash` 是第三栏视图）；
   *   · `today` → 动作，不设持久选中态。
   * 点「回收站」时把筛选态高亮清掉：进回收站是一次**位置切换**（右侧主区让给
   * 回收站），此时侧栏同时亮着"收藏"和"回收站"两句不同的话。
   */
  if (e.key === 'trash') {
    activeQuick.value = ''
  } else if (e.key !== 'today') {
    activeQuick.value = e.key
  }
  emit('navigate', e.key)
}

// 树结构变化后，展开态里可能残留已删除的 id —— 清掉，避免下次渲染空分支。
watch(tree, (t) => {
  const ids = new Set(flatten(t).map((n) => n.id))
  expanded.value = new Set([...expanded.value].filter((id) => ids.has(id)))
})
</script>

<template>
  <ConfirmDialog :payload="confirmPayload" @confirm="onConfirmed" @close="onConfirmClosed" />
  <nav class="side" :class="{ 'side-collapsed': collapsed, 'side-pinned': pinned }" aria-label="主导航">
    <!--
      4.4.4：折叠 / 展开按钮**独占一行标题行**。

      【布局修正】此前这个按钮由 AppShell `position: absolute` 挂在侧边栏外面
      （`right: -1px` + `translateX(100%)`），于是：
        · 按钮与侧边栏之间凭空多出 17px 空白（用户报的"有一段空白宽度"）；
        · 按钮悬在中间列上方，把列表左侧 19px 连同它的内边距一起遮住
          （用户报的"第二列内容左边贴边、缺少左内边距"）。
      根因是它脱离了任何 flex 流，位置靠手算偏移维持 —— 手算的偏移在宽度一变
      （折叠 56px / 抽屉形态）就会漂。

      改法不是"换个偏移值"，而是**让它回到布局里**：按钮是标题行的 flex 项，
      位置由容器决定，展开态右对齐、折叠态居中，都不可能偏出侧边栏，
      也不可能盖住相邻列。这也是 Notion / 语雀 等把折叠入口放在侧边栏
      自身头部（而不是悬在内容区边缘）的原因。
    -->
    <div class="side-head">
      <!--
        【M3 第 4 批 · UI 修复】标题行两个按钮，两件事，不合并：

        ① **图标条折叠**：第一栏 240px → 56px 纯图标（无文字），列表与编辑区
           宽度不变。这是"省横向空间"的入口，对应 `toggle-collapse`。
        ② **沉浸模式**：第一栏 + 第二栏一起收起，只留内容区。这是"进入写作"的
           入口，对应 `toggle-zen`。

        两个按钮都用**图标 + title**，不放文字：标题行只有 56px（折叠态）/
        240px（展开态）宽，放文字会让两个按钮在折叠态直接溢出。

        【第四十四轮 · 图标重选（用户要求评审）】原来两个按钮用的是
        `ChevronsLeft/Right`（折叠）与 `PanelLeftClose`（沉浸）—— 一个"双箭头"、
        一个"面板图标"，在 56px 图标条里形状相近、语义都不指向自己的动作。

        现在按**动作的对象**分开：
          · 折叠 = `PanelLeftClose` / `PanelLeftOpen` —— 对象是"左面板"本身，
            收起来变成图标条，放开来回到 240px，与 VS Code / Notion 的
            侧栏开关同一语汇；
          · 沉浸 = `Maximize2` / `Minimize2` —— 对象是"内容区"，两栏一起让位、
            内容占满整屏；这也是全屏播放器"退出全屏"的图标，用户无需学习。

        两者形状差异明显（面板 vs 四向箭头），折叠态没有文字也分得清。
        **不能再让"沉浸"用面板类图标**：那会与折叠按钮成为同一家族的两枚
        近似图标，而它们的后果完全不同（一个是变窄，一个是全消失）。
      -->
      <button
        class="side-collapse"
        type="button"
        :aria-label="collapsed ? '展开侧边栏（显示文字）' : '折叠侧边栏（只留图标）'"
        :aria-expanded="!collapsed"
        :title="collapsed ? '展开侧边栏：恢复文字与层级' : '折叠侧边栏：只留图标'"
        @click="emit('toggle-collapse')"
      >
        <component :is="collapsed ? PanelLeftOpen : PanelLeftClose" :size="18" />
      </button>
      <button
        class="side-collapse side-collapse-focus side-zen"
        type="button"
        :aria-pressed="zen"
        aria-label="沉浸模式：只显示内容区"
        :title="zen ? '退出沉浸模式：恢复侧边栏与列表' : '沉浸模式：收起侧边栏与列表，只留内容区'"
        @click="emit('toggle-zen')"
      >
        <component :is="zen ? Minimize2 : Maximize2" :size="18" />
      </button>
      <!--
        【第四十七轮】平板横屏（840–1080px）的「固定侧边栏」入口。
        见样式区 `.side-head .side-pin` 处的说明：这一档按 4.2 / 4.4.4 应"可固定
        或折叠"，而此前偏好无法被设置、也就永远固定不了。
      -->
      <button
        v-if="!pinned"
        class="side-collapse side-pin"
        type="button"
        aria-label="固定侧边栏"
        title="固定侧边栏：让它常驻占位（平板横屏档）"
        @click="emit('pin')"
      >
        <Pin :size="18" />
      </button>
    </div>
    <div class="side-scroll">
      <!--
        ── 【第六十二轮】搜索与命令面板**分开**：搜索留在顶部，命令面板下到底部 ──

        上一轮把两者排成"搜索整行 + 命令面板图标钮"的一行，用户看过之后否了：
        "把命令面板按钮放在搜索框的后面，也就是放在一行不合理，违反行业规范，
        这两个既然不是一个东西，不应该放一起。"

        这个判断是对的，而且驳回理由比"并排不好看"更硬 —— 两者根本不是同一类东西：

          · 「搜索」（Ctrl+K）→ `SearchPanel`：**内容检索**，全文命中 + 高亮 +
            文件夹/标签/日期收窄 + 结果内跳转。它属于"找一篇笔记"。
          · 「命令面板」（Ctrl+P）→ `CommandPalette`：**命令执行** + 按标题跳转。
            它属于"让应用做一件事"。

        行业里这两类入口的位置从来是分开的：VS Code 的搜索在活动栏（视图），
        命令面板只有快捷键 + 「查看」菜单项、**活动栏里没有它的图标**；
        Obsidian 的放大镜在左侧 ribbon，命令面板默认只在 Ctrl+P；
        Notion / Bear / Craft 干脆没有命令面板。

        所以：搜索独占顶部一行（它需要被看见），命令面板移到**底部动作区**，
        与「设置」相邻 —— 那里放的都是"应用级动作"，语义正确，也不会被读成
        "第二个搜索"。
      -->
      <button
        class="side-item side-search"
        :class="{ 'side-item-icon': !showLabels }"
        type="button"
        :title="`搜索笔记（${searchCombo}）`"
        :aria-label="`搜索笔记，快捷键 ${searchCombo}`"
        @click="openSearch"
      >
        <Search :size="18" class="side-ico" />
        <span v-if="showLabels" class="side-text">搜索</span>
        <kbd v-if="showLabels" class="side-kbd">{{ searchCombo }}</kbd>
      </button>

      <!-- 4.4.1 ① 快速访问：六项，顺序固定，不随使用频率变化。 -->
      <p v-if="showLabels" class="side-title">快速访问</p>
      <ul class="side-list">
        <li v-for="e in QUICK" :key="e.key">
          <button
            class="side-item"
            :class="{ 'side-item-icon': !showLabels, 'side-active': quickActive(e.key) }"
            type="button"
            :title="e.hint ?? e.text"
            :aria-label="e.hint ?? e.text"
            :aria-current="quickActive(e.key) ? 'page' : undefined"
            @click="onItem(e)"
          >
            <component :is="e.icon" :size="18" class="side-ico" />
            <span v-if="showLabels" class="side-text">{{ e.text }}</span>
          </button>
        </li>
      </ul>

      <!-- 视图分组：占右侧主区域，与"筛选笔记"不是一类东西。 -->
      <p v-if="showLabels" class="side-title side-title-2">视图</p>
      <ul class="side-list">
        <li v-for="e in VIEWS" :key="e.key">
          <button
            class="side-item"
            :class="{ 'side-item-icon': !showLabels, 'side-active': activeView === e.key }"
            type="button"
            :title="e.text"
            :aria-current="activeView === e.key ? 'page' : undefined"
            @click="activeQuick = ''; emit('navigate', e.key)"
          >
            <component :is="e.icon" :size="18" class="side-ico" />
            <span v-if="showLabels" class="side-text">{{ e.text }}</span>
          </button>
        </li>
      </ul>

      <!--
        折叠态下的**文件夹 / 标签入口**。
        层级树与标签列表是文字信息，压成 56px 后无法表达层级，故折叠态只保留
        一枚图标入口，点击请求恢复展开态 —— 入口不消失（消失就是"折叠后功能少了
        一半"），也不假装一个图标能表达一棵树。
      -->
      <ul v-if="!showLabels" class="side-list">
        <li>
          <button
            class="side-item side-item-icon"
            type="button"
            title="文件夹（展开后查看层级）"
            @click="emit('expand')"
          >
            <FolderTree :size="18" class="side-ico" />
          </button>
        </li>
        <li>
          <button
            class="side-item side-item-icon"
            type="button"
            title="标签（展开后查看）"
            @click="emit('expand')"
          >
            <Tags :size="18" class="side-ico" />
          </button>
        </li>
      </ul>

      <!--
        4.8 最近查看（M3.10 第 6 批）。

        位置在"快速访问"之后、"文件夹树"之前：它是一条**跨文件夹的捷径**
        （与快速访问同性质），而文件夹 / 标签是归属维度的树。把它塞进树里
        会让"最近"看起来像是某种文件夹。

        只显示前 8 条：侧边栏总高有限，50 条全列出来会把文件夹树推到屏幕外，
        而"最近"的价值就在最近这几条（完整列表由命令面板承接）。
      -->
      <template v-if="showLabels && recentNotes.length">
        <p class="side-title side-title-2">最近查看</p>
        <ul class="side-list">
          <li v-for="r in recentNotes.slice(0, 8)" :key="r.uid">
            <button
              class="side-item"
              type="button"
              :title="r.title || '未命名笔记'"
              @click="openRecent(r.uid)"
            >
              <Clock :size="18" class="side-ico" />
              <span class="side-text">{{ r.title || '未命名笔记' }}</span>
            </button>
          </li>
        </ul>
      </template>

      <template v-if="showLabels">
        <!--
          4.4.1 ② 笔记本 + 文件夹树（5.15.1：一次返回全树）。

          【M3 第 4 批 · UI 修复】改为**任意层级**渲染（原实现硬编码只画两层，
          第三层及更深的文件夹在界面上不可见也不可点）。
          深度用 `padding-left` 表达（每层 14px），与树的缩进惯例一致；
          不画引导竖线 —— 56px 折叠态下它会消失，展开态又出现，两种形态不一致。
        -->
        <div class="side-head">
          <p class="side-title side-title-2">文件夹</p>
          <div class="side-head-acts">
            <button
              class="side-add"
              type="button"
              aria-label="文件夹的展开与折叠操作"
              title="展开全部 / 折叠全部"
              :aria-expanded="bulkOpen"
              aria-haspopup="menu"
              @click="openBulkMenu($event)"
            >
              <MoreHorizontal :size="14" />
            </button>
            <button
              class="side-add"
              type="button"
              aria-label="新建顶层文件夹"
              title="新建顶层文件夹"
              @click="createFolder"
            >
              <Plus :size="14" />
            </button>
          </div>
        </div>
        <!--
          【第十轮】树行按 ARIA treeview 语义标注：role=tree / treeitem +
          aria-expanded + aria-level，并补 → 展开当前 / ← 折叠当前。
          行高单独收紧到 28px（见 .side-node 的行业评审），缩进 14 → 12px/级。
        -->
        <ul class="side-list side-tree" role="tree" aria-label="文件夹树">
          <li v-for="row in flatFolders" :key="row.node.id" role="none">
            <div
              class="side-item side-node"
              :class="{ 'side-active': activeFolder === row.node.id }"
              :style="{ paddingLeft: 8 + row.depth * 12 + 'px' }"
              role="treeitem"
              :aria-level="row.depth + 1"
              :aria-expanded="row.hasChildren ? expanded.has(row.node.id) : undefined"
              :aria-selected="activeFolder === row.node.id"
              tabindex="0"
              :ref="(el) => bindLongPress(el as RowRef, 'f' + row.node.id, (ev) => onFolderContextMenu(ev, row.node))"
              @click="pickFolder(row.node)"
              @keydown.enter="pickFolder(row.node)"
              @keydown="onFolderKeydown($event, row)"
              @contextmenu="onFolderContextMenu($event, row.node)"
            >
              <button
                v-if="row.hasChildren"
                class="side-caret"
                :class="{ 'is-open': expanded.has(row.node.id) }"
                type="button"
                :aria-label="expanded.has(row.node.id) ? '折叠' : '展开'"
                @click.stop="toggleExpand(row.node.id)"
              >
                <ChevronRight :size="14" class="side-caret-ico" aria-hidden="true" />
              </button>
              <span v-else class="side-caret side-caret-empty" aria-hidden="true"></span>
              <span class="side-text">{{ row.node.name }}</span>
              <span class="side-count">{{ row.node.noteCount }}</span>
            </div>
          </li>
        </ul>
        <p v-if="tree.length === 0" class="side-empty">暂无文件夹</p>

        <!--
          4.4.1 ③ 标签（5.15.2：含颜色点与笔记数）。

          【第十一轮】标签 = 扁平的多对多集合（见 script 里 FlatTag 处的行业评审）。
          一行就是一条真实标签行；没有虚拟父节点、没有 caret、没有展开/折叠，
          段头也**没有**「⋯」批量菜单 —— 那些都属于有层级的文件夹树。
          点任一行 → `tagPrefix` 收窄（历史数据里含 `/` 的名字仍可按前缀命中）。
        -->
        <div class="side-head">
          <p class="side-title side-title-2">标签</p>
          <div class="side-head-acts">
            <button
              class="side-add"
              type="button"
              aria-label="新建标签"
              title="新建标签（标签不分层级，层级请用文件夹）"
              @click="createTag"
            >
              <Plus :size="14" />
            </button>
          </div>
        </div>
        <!--
          【第十轮】标签分组**自己**限高内滚：默认只渲染 8 个标签，
          超出给「显示全部」；展开后这一组最多 40vh 且内部滚动。
          无论有多少标签，文件夹树、最近查看与底部设置都仍在原位。
        -->
        <ul class="side-list side-tags" :class="{ 'is-expanded': tagShowAll }" role="list" aria-label="标签">
          <li v-for="n in visibleTags" :key="n.id">
            <div
              class="side-item side-node"
              :class="{ 'side-active': activeTagName === n.fullName }"
              role="button"
              :aria-current="activeTagName === n.fullName ? 'true' : undefined"
              tabindex="0"
              :title="n.fullName"
              :ref="(el) => bindLongPress(el as RowRef, 't' + n.id, (ev) => onTagContextMenu(ev, { id: n.id, name: n.fullName, color: n.color, noteCount: n.count }))"
              @click="pickTagNode(n)"
              @keydown.enter="pickTagNode(n)"
              @contextmenu="onTagContextMenu($event, { id: n.id, name: n.fullName, color: n.color, noteCount: n.count })"
            >
              <span
                class="side-dot"
                :style="{ background: n.color || 'var(--c-muted)' }"
                aria-hidden="true"
              ></span>
              <span class="side-text">{{ n.fullName }}</span>
              <span class="side-count">{{ n.count }}</span>
            </div>
          </li>
        </ul>
        <button
          v-if="tagHidden > 0"
          type="button"
          class="side-more"
          @click="tagShowAll = true"
        >
          显示全部 {{ flatTags.length }} 个标签
        </button>
        <button
          v-else-if="tagShowAll && flatTags.length > TAG_COLLAPSED_LIMIT"
          type="button"
          class="side-more"
          @click="collapseTagList"
        >
          收起标签
        </button>
        <p v-if="tags.length === 0" class="side-empty">暂无标签</p>
      </template>
    </div>

    <!-- 4.4.1 ④ 底部固定段：写作热图迷你 + 设置。 -->
    <div class="side-foot">
      <!--
        4.4.1 ④ 底部固定段：写作热图迷你 + 设置。

        【M3 第 5 批】"写作热图"不再是文字占位，改为挂 **WritingStatsPanel**
        （4.10 / 5.8.2 / 5.8.4）：今日新增字数 + 目标进度 + streak + 70 天迷你
        热图。折叠态（56px）放不下这个面板，只留"设置"一枚图标 —— 面板不是
        入口，收起来不损失任何可达性（完整版在"写作统计"视图）。

        【第二十轮】"设置"按钮点击由 AppShell 打开**设置窗体**
        （SettingsDialog，含主题选择，见 4.6.1）。原第一栏的"主题循环切换"
        按钮按用户要求**并入设置窗体**（主题从 2 套变 6 套后，循环切换这种
        交互本身也不再适用 —— 6 选 1 属于选择，不属于循环）。
      -->
      <WritingStatsPanel v-if="showLabels" />
      <!--
        命令面板的可点入口（第六十二轮从搜索行旁移到此处）。

        为什么必须有：`Ctrl+P` 在触屏上不存在，而命令面板是全站唯一能到达
        "大纲 / 出链 / 反链 / 导图、快速访问六项、保真导出"这一整类动作的门 ——
        按不到就等于这套能力在手机与平板上**整组缺失**。4.13「菜单等价入口」
        是双向的：既要求每个手势有菜单入口，也要求只给了键位的菜单额外配可点入口。

        为什么在这里：它属于**应用级动作**，与下面的「设置」同类；底部动作区
        不参与"内容导航"的视觉分组，放在这里不会被读成"第二个搜索"。
      -->
      <button
        class="side-item"
        :class="{ 'side-item-icon': !showLabels }"
        type="button"
        :title="`命令面板（${paletteCombo}）`"
        :aria-label="`打开命令面板，快捷键 ${paletteCombo}`"
        @click="openPalette"
      >
        <Command :size="18" class="side-ico" />
        <span v-if="showLabels" class="side-text">命令面板</span>
        <kbd v-if="showLabels" class="side-kbd">{{ paletteCombo }}</kbd>
      </button>
      <button
        class="side-item"
        :class="{ 'side-item-icon': !showLabels }"
        type="button"
        title="设置（主题等偏好）"
        @click="emit('navigate', 'settings')"
      >
        <Settings :size="18" class="side-ico" />
        <span v-if="showLabels" class="side-text">设置</span>
      </button>
    </div>

    <!--
      第十轮：段头「⋯」的批量展开 / 折叠菜单。
      用锚定浮层而不是内联展开 —— 内联会把下面每一节往下推（PanelPopover
      文件头那条"整棵面板子树重排"的实测），浮层不改变侧栏布局。
    -->
    <PanelPopover
      :open="bulkOpen"
      :anchor="bulkAnchor"
      :min-width="200"
      :max-width="240"
      label="文件夹的批量操作"
      role="menu"
      @close="bulkOpen = false"
    >
      <div class="side-bulk">
        <button type="button" role="menuitem" class="side-bulk-item" @click="expandAllFolders">
          <ChevronsUpDown :size="15" aria-hidden="true" />展开全部文件夹
        </button>
        <button type="button" role="menuitem" class="side-bulk-item" @click="collapseAllFolders">
          <ChevronsDownUp :size="15" aria-hidden="true" />折叠全部文件夹
        </button>
        <p class="side-bulk-hint">单个文件夹：点行首箭头，或用 ← / → 键</p>
      </div>
    </PanelPopover>

    <!-- 4.4.3.1：文件夹树节点 / 标签的右键菜单。 -->
    <ContextMenu
      :open="menuOpen"
      :x="menuX"
      :y="menuY"
      :items="menuKind === 'folder' ? folderMenuItems : TAG_MENU_ITEMS"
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
  </nav>
</template>

<style scoped>
.side {
  height: 100%;
  display: flex;
  flex-direction: column;
  min-height: 0;
  min-width: 0;
  background: var(--c-surface-2, var(--c-surface));
  border-right: 1px solid var(--c-border);
}
/*
 * 侧边栏自己的标题行：折叠按钮的容器。
 *
 * 高度 40px 与中间列表页的标题栏（.list-bar）对齐，三栏顶部才有同一条基线。
 * 按钮**右对齐**：快速访问的标题从下一行开始，按钮不与任何条目重叠。
 */
.side-head {
  flex: 0 0 auto;
  height: 40px;
  display: flex;
  align-items: center;
  justify-content: flex-end;
  padding: 0 var(--sp-2);
  border-bottom: 1px solid var(--c-border);
}
/*
 * 折叠态（56px 图标条）：侧边栏窄到装不下"右对齐 + 内边距"的那种排布，
 * 按钮改为**居中** —— 图标条的惯例是内容居中，右对齐会在左侧留一块死区。
 *
 * 【第四十四轮】**两个按钮在图标条里竖排，一个都不能少。**
 *
 * 旧实现在折叠态把「沉浸模式」按钮整个 `display: none` 掉了，理由是"折叠后再点
 * 收起全部是重复动作"。这个理由站不住：折叠（240 → 56px）与沉浸（两栏全消失）
 * 是**两个不同的结果**，用户先折叠再进沉浸是完全正常的路径。实际后果是用户报的
 * "把第一栏折叠后，必须先展开第一栏，才能点沉浸模式按钮"。
 *
 * 竖排而不是并排：图标条只有 56px，两个 48px 触摸目标并排放不下（横向溢出后
 * 右半个按钮被裁掉，比藏起来更难用）。
 */
.side-collapsed .side-head {
  flex-direction: column;
  justify-content: center;
  gap: 2px;
  height: auto;
  padding: 4px 0;
}
.side-collapse {
  /* 【移动优先】基础态**隐藏**：抽屉形态下侧边栏不占布局流，折叠它没有意义。
   * 下方的 ≥1080px 断点（三栏常驻）才显示它。 */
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
  font-size: var(--fs-14);
  cursor: pointer;
  padding: 0;
}
.side-collapse:hover {
  color: var(--c-text);
  border-color: var(--c-border);
}
/*
 * 【第十七轮 · 用户实测修复】沉浸模式入口**所有档位常驻**。
 *
 * 折叠按钮按"侧栏是否占位"隐藏（见下方两条 min-width 断点），但沉浸是
 * **布局动作**：`toggleZen()` 明确全场景可用、进入时主动关抽屉、左缘
 * `.shell-rail` 常驻保证随时可退出（AppShell.vue 第四十四轮的设计说明）。
 * 而抽屉档（<840px 手机、840–1080px 未固定侧栏的平板）此前因为共用
 * `.side-collapse` 的 `display:none` 基础态，连按钮都看不到 —— 用户实测
 * "平板端没有沉浸模式的按钮，进不了沉浸模式"，注释写着入口在抽屉里、
 * CSS 却把它藏了，属于自相矛盾的死功能。
 *
 * 两个动作必须分开：折叠的对象是"侧栏本身"（抽屉态无意义），沉浸的对象是
 * "内容区"（抽屉态同样需要）。用 `.side-head .side-zen`（0,2,0）压过
 * `.side-collapse`（0,1,0）的基础隐藏，且不依赖任何媒体查询。
 */
.side-head .side-zen {
  display: inline-flex;
}
/*
 * 4.2 / 4.4.4：≤ 1080px 且**未固定**时侧边栏是抽屉，此时它不占栏位，
 * 折叠按钮点了没有任何可见效果（抽屉本来就靠遮罩 / Esc 关闭）。
 * 留一个点了没反应的按钮，比没有这个按钮更糟 —— 用户会以为功能坏了。
 */
/*
 * 【M3 第 4 批 · 移动优先】折叠按钮：**基础态隐藏**，≥ 1080px 才出现。
 *
 * 折叠按钮只对"侧边栏常驻"的三栏有意义（抽屉形态下侧边栏本就不占布局流，
 * 折叠它没有意义）。移动优先下"隐藏"是基础态、由大屏断点**追加**显示 ——
 * 与 4.2 的 Tablet Portrait（600–840px）"只有抽屉"同一口径。
 */
/*
 * ── ≥ 840px（Tablet Landscape）：仅在用户"固定"侧边栏时可折叠 ──────────
 *
 * 4.4.4：840–1080px 侧边栏**可固定或折叠**（偏好存 localStorage）。这一档里
 * 侧边栏默认是抽屉 —— 抽屉不占栏位，折叠它没有可见效果，故只在 `pinned` 为真
 * （侧边栏已占位）时才给折叠入口。
 */
@media (min-width: 840px) {
  .side-pinned .side-collapse {
    display: inline-flex;
  }
}

/*
 * ── ≥ 1081px（Desktop）：**无条件**可折叠 ────────────────────────────
 *
 * 【M3 第 4 批 · 响应式 · 第四轮】原选择器是 `.side:not(.side-pinned)
 * .side-collapse`，即"未固定才显示"。
 *
 * 而 `pinned` 是**跨档持久化的**（localStorage `ui:sidebar-pinned`），它的语义
 * 按 props 注释只覆盖 ≤ 1080px。于是：用户在平板上勾了"固定"，换到桌面打开时
 * `pinned` 仍为 true —— 而桌面的侧边栏**本来就是常驻占位的**，此时
 * `:not(.side-pinned)` 不成立，折叠按钮**消失**，桌面用户再也收不起侧边栏。
 *
 * 修正：Desktop 档侧边栏恒为占位态，折叠入口与 `pinned` 无关，无条件显示。
 * 两条规则的书写顺序即覆盖顺序（都是 min-width，后者源序在后）：
 *   840–1080 + pinned     → 上一条命中 → 显示
 *   840–1080 + 未 pinned  → 都不命中   → 隐藏（基础态）
 *   ≥ 1081                → 本条命中   → 显示（无论 pinned）
 * 这里**不用 `max-width`** 收上界 —— 4.2 明令禁止，且上面的分档靠"两条 min-width
 * 叠加"就能表达，不需要上界。
 */
@media (min-width: 1081px) {
  .side-collapse {
    display: inline-flex;
  }
}

/*
 * ── 「固定侧边栏」（仅 840–1080px 的抽屉态）─────────────────────────────
 *
 * 【第四十七轮 · 响应式审查补缺】4.2 / 4.4.4 写明 Tablet Landscape
 * （840–1080px）"**可固定或折叠**，用户选择存 localStorage"，但此前**没有任何
 * 入口能设置这个偏好** —— `pinned` 只是从 localStorage 读，永远读不到 `'1'`，
 * 于是这一档实际等于"只能抽屉"，而 iPad 横屏（1024）上 Apple Notes / Notion
 * 都是常驻三栏。一个写在方案书里的能力，实现里却不可达，等于没做。
 *
 * 按钮只在**抽屉态**出现（`v-if="!pinned"` 已保证），且只在 840–1080 这一档
 * 可见：< 840 是平板竖屏 / 手机，固定会把正文挤到 320px 以下，方案书也不要求；
 * ≥ 1081 侧边栏本来就常驻，"固定"没有意义。
 *
 * 断点仍全部用 `min-width` 叠加表达（4.1 禁止 `max-width`）：
 *   基础 → 隐藏；≥ 840 → 显示；≥ 1081 → 再隐藏。
 * 用 `.side-head .side-pin`（0,2,0）而不是裸 `.side-pin`：后者与 `.side-collapse`
 * 同级，会被上面那条 ≥1081 的 `.side-collapse` 规则按源序反超。
 */
.side-head .side-pin {
  display: none;
}
@media (min-width: 840px) {
  .side-head .side-pin {
    display: inline-flex;
  }
}
@media (min-width: 1081px) {
  .side-head .side-pin {
    display: none;
  }
}
.side-scroll {
  flex: 1 1 auto;
  min-height: 0;
  overflow-y: auto;
  padding: 8px 6px;
}
.side-title {
  margin: 8px 8px 4px;
  font-size: var(--fs-12);
  color: var(--c-muted);
  letter-spacing: 0.04em;
}

/*
 * 【第五十五轮】桌面端搜索入口。
 *
 * 基础态 `display: none`（手机：底栏已有「搜索」，见 MobileTabBar），
 * `@media (min-width: 600px)` 恢复 —— 与 `.list-burger` / `.ed-burger`
 * 同一套"移动优先、只写 min-width"的写法（4.1）。**不得**改写成
 * `max-width` 反推（那会在 600px 边界上与其它三处断点漂移）。
 *
 * 快捷键提示做成 `<kbd>`（右侧、次要色、发丝边框）：Notion / Linear / Raycast
 * 的侧栏搜索行都是"文字 + 键位"两段式。它同时回答"有没有更快的路径"，
 * 让用户第一次点之前就知道 `Ctrl+K` 存在。
 */
.side-item.side-search {
  /* 两个类：`.side-item` 的 `display: flex` 在本文件里排在后面且特异性相同，
   * 单写 `.side-search` 会被它覆盖（基础态失效、手机上又冒出搜索行）。 */
  display: none;
  /*
   * 搜索独占一行（第六十二轮）：`width: 100%` 而不是 `flex: 1`，
   * 因为它已经不在任何 flex 行容器里 —— 行高与其它 `.side-item` 一致。
   */
  width: 100%;
  min-width: 0;
}

.side-kbd {
  flex: 0 0 auto;
  margin-left: auto;
  padding: 1px 6px;
  border: 1px solid var(--c-border);
  border-radius: var(--radius-xs);
  font-size: var(--fs-12);
  font-family: inherit;
  color: var(--c-muted);
}
@media (min-width: 600px) {
  .side-item.side-search {
    display: flex;
  }
}

/*
 * 【M3 第 4 批 · UI 修复】段头行：标题 + 常驻的「+」创建入口。
 *
 * 「+」做成**弱化图标**（次要文字色、无边框），悬停才加深：
 * 它在一个要放几十个条目的面板里，做成实心按钮会把每段都压出一个视觉重块，
 * 与"内容为王、工具退居幕后"（4.1 第 2 条）冲突；但也不能靠 hover 才出现 ——
 * 那样在触屏上永远摸不到，且"这里能新建"这件事就没人知道。
 */
.side-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--sp-1);
  padding-right: 6px;
}
.side-head .side-title {
  flex: 1 1 auto;
  min-width: 0;
}
.side-add {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex: 0 0 auto;
  width: var(--tap-min);
  height: var(--tap-min);
  padding: 0;
  color: var(--c-muted);
  background: transparent;
  border: none;
  border-radius: var(--radius-sm);
}
.side-add:hover {
  color: var(--c-text);
  background: var(--c-hover);
}
/*
 * 【第十轮】分组间距 14 → 10px。用户原话"文件夹名字之间的空隙太大"，
 * 一部分来自行高（见 .side-node），另一部分来自每个分组标题的上边距。
 * 行业口径（VS Code 资源管理器 / Obsidian 文件树 / Notion 侧栏）分组间隔
 * 是 8–12px，14px 配 36px 的段头就拉出近 50px 的空档。
 */
.side-title-2 {
  margin-top: 10px;
}
/* 段头右侧两枚图标成组，之间只留 2px；不要各自 space-between 拉开。 */
.side-head-acts {
  display: flex;
  align-items: center;
  gap: 2px;
  flex: 0 0 auto;
}
/*
 * 【第十四轮 · 段头紧凑化】行业口径（Apple Notes 侧栏 / Notion / Obsidian /
 * Bear 的文档类软件侧栏）：分组标签是**轻量小标**（24–32px 高、无分隔线），
 * 不是工具栏。本产品段头复用 `.side-head`（40px + border-bottom，那是顶部
 * 折叠条对齐 .list-bar 的规格）+ 36px 图标按钮，两组之间拉出近 50px 空档 ——
 * 用户报的"上下间隙过大"，行高之外的另一半就在这里。
 *
 * 只压**段头**（`.side-scroll` 内的），顶部折叠条不动（它要与中间栏标题栏
 * 共基线）。按钮 28×28：桌面指针端 ≥ WCAG 2.5.8（AA）24×24，且与树行 28px
 * 同一密度档；触摸端（<840）维持 --tap-min 不变（移动优先：紧凑是大屏追加）。
 */
@media (min-width: 840px) {
  .side-scroll .side-head {
    height: auto;
    min-height: 30px;
    border-bottom: none;
  }
  .side-scroll .side-add {
    width: 28px;
    height: 28px;
  }
}
.side-list {
  list-style: none;
  margin: 0;
  padding: 0;
}
.side-sub {
  padding-left: 12px;
}
/*
 * 标签分组自己限高内滚：**第一栏不会被标签撑爆**。
 * 行业口径见 script 里 TAG_COLLAPSED_LIMIT 处的评审；展开态最多 40vh，
 * 其余高度留给文件夹树、最近查看和底部设置。
 */
.side-tags.is-expanded {
  max-height: min(40vh, 320px);
  overflow-y: auto;
  overscroll-behavior: contain;
}
.side-more {
  display: block;
  width: calc(100% - 12px);
  margin: 4px 6px 0;
  padding: 4px 8px;
  border: 0;
  border-radius: var(--radius-xs);
  background: transparent;
  color: var(--c-muted);
  font-size: var(--fs-12);
  text-align: left;
  cursor: pointer;
}
.side-more:hover {
  background: var(--c-hover);
  color: var(--c-nav-active-fg, var(--c-accent));
}
.side-item {
  display: flex;
  align-items: center;
  gap: 8px;
  width: 100%;
  border: 0;
  background: transparent;
  color: var(--c-text);
  border-radius: var(--radius-xs);
  padding: 8px 10px;
  min-height: var(--tap-min);
  font-size: var(--fs-14);
  cursor: pointer;
  text-align: left;
}
.side-item:hover {
  background: var(--c-hover, var(--c-border));
}
/*
 * 【第十轮 · 树行紧凑化】28px 而不是 36/48px。
 *
 * 行业实测口径：VS Code 资源管理器 22px、Obsidian 文件树 26px、
 * Notion 侧栏 27px、Apple Notes 文件夹列表 28px；本产品原来给树行套用了
 * 通用 `.side-item` 的 `min-height: var(--tap-min)`（桌面 36 / 移动 48），
 * 加上 8px 上下内边距，视觉行高接近 52px —— 同样高度的侧栏里少放近一半
 * 条目，层级深时还得滚。这正是用户说的"上下间距太大"。
 *
 * 28px 仍高于 WCAG 2.5.8（AA）对指针目标 24×24 的下限；`--tap-min`
 * 那档是给**纯图标按钮**定的，树行是带文字的列表项，不需要同档。
 *
 * 但断点方向按本仓库纪律必须**移动优先**：基础态就是触摸端的
 * `--tap-min`（48px，沿用 `.side-item` 的原始内边距），只有 ≥840px 的
 * 鼠标端才覆盖成 28px 紧凑行。反过来写窄屏覆盖会撞 P60 / P138。
 *
 * 缩进也由 14px/级收到 12px/级（VS Code 12 / Notion 16），
 * 配合 lucide chevron 让深层级不至于把名称挤成省略号。
 */
.side-item.side-node {
  min-height: var(--tap-min);
  gap: 6px;
  line-height: 1.35;
}
@media (min-width: 840px) {
  .side-item.side-node {
    min-height: 28px;
    padding-top: 2px;
    padding-bottom: 2px;
  }
}
/* 段头「⋯」菜单（锚定浮层，展开不推动侧栏布局）。 */
.side-bulk {
  display: flex;
  flex-direction: column;
  gap: 2px;
}
.side-bulk-item {
  display: flex;
  align-items: center;
  gap: 8px;
  width: 100%;
  min-height: 34px;
  padding: 0 10px;
  border: 0;
  border-radius: var(--radius-xs);
  background: transparent;
  color: var(--c-text);
  font-size: var(--fs-14);
  text-align: left;
  cursor: pointer;
}
.side-bulk-item:hover,
.side-bulk-item:focus-visible {
  background: var(--c-hover);
  color: var(--c-nav-active-fg, var(--c-accent));
}
.side-bulk-hint {
  margin: 4px 0 0;
  padding: 6px 10px 2px;
  border-top: 1px solid var(--c-border);
  color: var(--c-muted);
  font-size: var(--fs-12);
  line-height: 1.45;
}
/*
 * 【第三十六轮】**当前项与 hover 必须可分**。
 *
 * 原先 `.side-active` 与 `.side-item:hover` 引用同一个 `--c-hover`：鼠标停在
 * "收藏"上时，它与"全部笔记"（当前项）的底色一模一样，用户无法判断自己
 * 在哪一项。这不是调色深浅的问题 —— hover 是瞬时的指针反馈，active 是持久的
 * 位置状态，两者共用一个令牌属于建模错误。
 *
 * 现用 `--c-active`（新增槽位，六套主题各一档，比 hover 深约 4–6% 明度）。
 *
 * 【第七十八轮】**去掉 `font-weight: 600`，改用前景色**。
 *
 * 用户原话："既加了背景又把字体加粗，字体加粗的性能不如前景色，会重排重绘。"
 * 这条判断是对的，代价可以精确描述：
 *   · 字重改变**字形步进**（advance width）⇒ 这一行的每个 flex 子项都要重新
 *     量宽度 ⇒ 触发**重排**；而文字变宽会推动右侧的计数与省略号，于是不只是
 *     重绘，是"整条侧栏行 + 收缩成省略号的文字"一起跳一下；
 *   · 前景色只触发**重绘字形**，不改变任何盒尺寸。
 * 同项目里已有同一结论的先例（`InfoPanel.vue` 的大纲高亮：那里连底色都因为
 * "滚动中的高频事件"被去掉，只留前景色）。
 *
 * 但**不能**直接把前景色换成 `--c-accent`：激活项还叠着一层 `--c-active`
 * 半透明底，实测六套里五套不达 4.5（最低 3.23）。故新增 `--c-nav-active-fg`，
 * 六套各自按实算取值（5.03–5.90）。见 tokens.css 该令牌处的说明。
 *
 * 底色保留：它是"持久位置"的主通道，且只在点击时变一次，重绘代价可忽略；
 * 前景色是第二条通道（色觉障碍可用性），两条都不靠字重。
 */
.side-active {
  background: var(--c-active, var(--c-hover));
  color: var(--c-nav-active-fg, var(--c-accent));
}
.side-active:hover {
  /* 当前项上再悬停不应"变浅"回到 hover 档，否则看起来像失去了选中。 */
  background: var(--c-active, var(--c-hover));
}
.side-text {
  flex: 1 1 auto;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

/*
 * 【M3 第 4 批 · UI 修复】折叠态 = 纯图标，56px 内不允许出现文字。
 *
 * 三条必须一起成立，缺一条就会漏出文字或把图标挤歪：
 *   ① `.side-ico` 固定 18px 且 `flex: 0 0 auto` —— 图标被挤压会变形；
 *   ② `.side-item-icon` 居中、去横向内边距 —— 56px 的栏里再给 10px 内边距，
 *      图标就只剩 36px 的活动空间，看起来是偏左的；
 *   ③ 文字由模板的 `v-if="showLabels"` 关闭，**不靠 CSS 隐藏** —— 靠 CSS 隐藏
 *      的话读屏仍会读到文字，与"这一栏只剩图标"的视觉不一致（4.13）。
 */
.side-ico {
  flex: 0 0 auto;
  display: inline-flex;
}
.side-item-icon {
  justify-content: center;
  padding: 8px 0;
  gap: 0;
}
/*
 * 【第十轮】caret 由文本符号 `▾ / ▸` 改成 lucide `ChevronRight` + 旋转。
 *
 * 文本符号有三个问题：字形随系统字体变（Windows / macOS 宽度不同）、
 * 无法用主题令牌控制颜色、也没有"旋转 90° 表示展开"这个行业通用的
 * 状态语言（VS Code / Obsidian / Finder / Notion 都是右箭头转 90°）。
 * 项目自己的图标纪律也要求一律用 lucide，不用文本符号。
 *
 * 旋转只动 transform（合成层），每帧零重排；`is-open` 只切换一个 class。
 */
.side-caret {
  flex: 0 0 auto;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 16px;
  height: 20px;
  padding: 0;
  border: 0;
  border-radius: var(--radius-xs);
  background: transparent;
  color: var(--c-muted);
  cursor: pointer;
}
.side-caret:hover {
  background: var(--c-hover);
  color: var(--c-text);
}
.side-caret-ico {
  transition: transform var(--dur-fast, 120ms) var(--ease-standard, ease);
}
.side-caret.is-open .side-caret-ico {
  transform: rotate(90deg);
}
.side-caret-empty {
  width: 16px;
  height: 20px;
  cursor: default;
}
.side-dot {
  flex: 0 0 auto;
  width: 8px;
  height: 8px;
  border-radius: 50%;
}
.side-count {
  flex: 0 0 auto;
  font-size: var(--fs-12);
  color: var(--c-muted);
}
.side-empty {
  margin: 4px 10px;
  font-size: var(--fs-12);
  color: var(--c-muted);
}
.side-foot {
  flex: 0 0 auto;
  border-top: 1px solid var(--c-border);
  padding: 4px 6px 6px;
}
/*
 * 【第四十四轮】「沉浸模式」按钮在折叠态**保留**（旧实现把它藏起来，导致
 * "先展开才能进沉浸"）。两个按钮在图标条里竖排，规则见上方 `.side-collapsed .side-head`。
 *
 * 【第四十六轮 · 用户口径】这里**不再**给沉浸按钮单独上一层底。第四十四轮给过
 * `.side-collapsed .side-collapse-focus { background: var(--c-surface) }`，理由是
 * "折叠态没有文字，两枚图标要靠有没有底区分主次"。实测下来效果相反：侧栏底色是
 * `--c-surface-2`（paper 主题 #ebeae8），白底（#ffffff）在上面是一块**比周围更亮**
 * 的方块，两枚按钮从"一对同级动作"变成"一个被选中的按钮 + 一个普通按钮"，
 * 用户原话是"有个白色背景和其它的不协调"。
 *
 * 现在两枚按钮视觉完全一致：同为透明底、`--c-muted` 图标、hover 时描边 + 转正文色。
 * 区分靠**图标形状**（面板 vs 四向箭头）与 `title`，不靠底色 —— 底色在这个位置
 * 表达的语义是"被选中"，而折叠/沉浸都不是开关状态（沉浸虽有 `aria-pressed`，
 * 但它进入后整条侧栏都消失了，不留可见的"选中"样式）。
 *
 * 判据是**反向**的（P187 ③）：这条规则若存在，既不许 `display: none`，也不许声明
 * `background`。别把它加回来。
 */
</style>
