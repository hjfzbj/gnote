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
// 另：任务 / 看板 / 日历 / 图谱是**视图**，单列在快速访问下方的独立分组
// （它们占右侧主区域，与"筛选笔记"不是一类东西）。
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
// 焦点要求都不适用；第 5 批（M3.8）的文件夹管理 / 标签管理页落地后，这三类
// 操作一并改走页面内的表单。

import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import {
  Archive,
  CalendarDays,
  ChevronsLeft,
  ChevronsRight,
  Columns2,
  FileText,
  Flame,
  FolderTree,
  Inbox,
  ListChecks,
  Network,
  Moon,
  PanelLeftClose,
  Plus,
  Settings,
  Star,
  Sun,
  Tags,
  Trash,
} from '@lucide/vue'
import { api, ApiRequestError } from '../api/client'
// 4.6.1 主题
import { cycleTheme, resolvedTheme, themeLabel } from '../theme'
import ConfirmDialog from './ConfirmDialog.vue'
import ContextMenu from './ContextMenu.vue'
import PickerDialog from './PickerDialog.vue'
import { pushToast } from '../ui/toast'

/** 4.4.1：快速访问六项，顺序固定。 */
type QuickKey = 'today' | 'inbox' | 'all' | 'favorite' | 'archived' | 'trash'
/** 4.4.1：视图分组（占右侧主区域）。 */
type ViewKey = 'tasks' | 'kanban' | 'calendar' | 'graph'

const emit = defineEmits<{
  /*
   * `'settings'` 必须**显式列进联合类型**：模板里"设置"按钮 emit 的就是它，
   * 漏了这一项时 `vue-tsc` 报 TS2345。而运行时它照样派发，父组件的 handler
   * 类型里没有这个分支 —— 这就是"点了没反应"最难查的一种（类型与运行不一致）。
   * 设置页随第 5 批（M3.8）落地，这里先把类型补齐，届时父组件加分支即可。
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
  }>(),
  { collapsed: false, pinned: false },
)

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
  /** 第 5 批（M3.7 / M3.8）才落地的项：给出明确去向，不做假入口。 */
  pending?: boolean
}

const QUICK: Entry[] = [
  { key: 'today', text: '今日笔记', icon: CalendarDays },
  { key: 'inbox', text: '收件箱', icon: Inbox, pending: true },
  { key: 'all', text: '全部笔记', icon: FileText },
  { key: 'favorite', text: '收藏', icon: Star },
  { key: 'archived', text: '归档', icon: Archive },
  { key: 'trash', text: '回收站', icon: Trash, pending: true },
]

const VIEWS: Entry[] = [
  { key: 'tasks', text: '任务', icon: ListChecks, pending: true },
  { key: 'kanban', text: '看板', icon: Columns2, pending: true },
  { key: 'calendar', text: '日历', icon: CalendarDays, pending: true },
  { key: 'graph', text: '图谱', icon: Network, pending: true },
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
/** 标签树的展开态用**完整名**做键：父节点可能是虚拟节点（没有 id）。 */
const tagExpanded = ref<Set<string>>(new Set())
const activeFolder = ref<number | null>(null)
const activeTag = ref<number | null>(null)
/** 当前选中的标签**完整名**（虚拟父节点没有 id，只能靠名字标记选中）。 */
const activeTagName = ref('')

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

const flatFolders = computed<FlatFolder[]>(() => {
  const out: FlatFolder[] = []
  const walk = (list: FolderNodeDTO[], depth: number): void => {
    for (const n of list) {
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

// ──【M3 第 4 批 · UI 修复】标签按 `/` 归类为树 ────────────────────────────
//
// 4.8 与 5.15.2 明文要求：`工作/会议` 这类名字按 `/` 拆分**渲染为树形**，
// 点父标签命中**整棵子树**。此前标签是**一字排开的扁平列表**：建了
// `工作/会议`、`工作/周报`、`生活/记账` 之后，界面上是三条互不相干的项，
// "按标签归类"这个能力等于没做 —— 用户（VNote / QOwnNotes 的使用习惯）
// 期待的是能折叠展开的标签树。
//
// 后端不参与：`tags.name` 仍存完整字符串、仍不解析 `/`（5.15.2 的刻意为之），
// 拆树纯在前端做，不加表不加列。
interface TagNode {
  /** 完整名（如 `工作/会议`），树的键，也是发给后端的筛选前缀。 */
  fullName: string
  /** 末段显示名（如 `会议`）。 */
  label: string
  /** 该节点是否对应一条**真实**标签行。虚拟父节点（如只有 `工作/会议` 时的 `工作`）为 null。 */
  id: number | null
  color: string
  /** 直接挂在本标签上的笔记数（不含子孙）。 */
  ownCount: number
  /** 含全部子孙的累计笔记数 —— 父节点显示这个才是用户要的（QOwnNotes 同）。 */
  total: number
  children: TagNode[]
  depth: number
}

const tagTree = computed<TagNode[]>(() => {
  const roots: TagNode[] = []
  const index = new Map<string, TagNode>()

  for (const t of tags.value) {
    const parts = t.name.split('/').map((s) => s.trim()).filter((s) => s !== '')
    if (parts.length === 0) continue
    let parent: TagNode | null = null
    let path = ''
    for (let i = 0; i < parts.length; i++) {
      path = path === '' ? parts[i] : path + '/' + parts[i]
      let node = index.get(path)
      if (!node) {
        node = {
          fullName: path,
          label: parts[i],
          id: null,
          color: '',
          ownCount: 0,
          total: 0,
          children: [],
          depth: i,
        }
        index.set(path, node)
        if (parent) parent.children.push(node)
        else roots.push(node)
      }
      parent = node
    }
    // 末段才是真实标签行：带上 id / color / 自身笔记数。
    if (parent) {
      parent.id = t.id
      parent.color = t.color
      parent.ownCount = t.noteCount
    }
  }

  // 累计：自底向上把子树的笔记数加到父节点。
  const sumUp = (n: TagNode): number => {
    let s = n.ownCount
    for (const c of n.children) s += sumUp(c)
    n.total = s
    return s
  }
  for (const r of roots) sumUp(r)

  // 排序：有子节点的一律排在前面（文件夹优先是树形控件的通行顺序），
  // 同级内按名字排，保证顺序稳定不随接口返回顺序漂移。
  const sortRec = (list: TagNode[]): void => {
    list.sort((a, b) => {
      const ga = a.children.length > 0 ? 0 : 1
      const gb = b.children.length > 0 ? 0 : 1
      if (ga !== gb) return ga - gb
      return a.label.localeCompare(b.label, 'zh-Hans-CN')
    })
    for (const n of list) sortRec(n.children)
  }
  sortRec(roots)
  return roots
})

/** 展平后的标签渲染列表（与文件夹树同一手法）。 */
const flatTags = computed<TagNode[]>(() => {
  const out: TagNode[] = []
  const walk = (list: TagNode[]): void => {
    for (const n of list) {
      out.push(n)
      if (tagExpanded.value.has(n.fullName) && n.children.length > 0) walk(n.children)
    }
  }
  walk(tagTree.value)
  return out
})

function toggleTagExpand(name: string): void {
  const s = new Set(tagExpanded.value)
  if (s.has(name)) s.delete(name)
  else s.add(name)
  tagExpanded.value = s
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
 * 新建标签。名字里写 `/` 即建出层级（如 `工作/会议`）—— 这是"按标签归类"
 * 的入口，故提示语里就要把这件事说清，否则用户只会建出一堆平级标签。
 */
async function createTag(): Promise<void> {
  const name = window.prompt('新建标签的名称（用 / 表示层级，如 工作/会议）', '')
  if (!name || !name.trim()) return
  try {
    await api.post('/api/tags', { name: name.trim(), color: '#8a8a8a' })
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
})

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
          const kids = flatten(f.children ?? []).length
          // 4.12：删除类确认必须写明实际后果，且走**全局唯一**的确认对话框
          // （原生 confirm 的文案 / 默认焦点 / 危险色都不可控）。
          confirmPayload.value = {
            title: '删除文件夹',
            detail: kids > 0
              ? `《${f.name}》下还有 ${kids} 个子文件夹与其中的笔记。\n删除后：子文件夹一并删除，其中笔记移入回收站（可恢复）。`
              : `将删除《${f.name}》，其中笔记移入回收站（可恢复）。`,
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
        const name = window.prompt('重命名为', t.name)
        if (!name || name === t.name) return
        await api.put(`/api/tags/${t.id}`, { name })
        await loadTags()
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

function toggleExpand(id: number): void {
  const s = new Set(expanded.value)
  if (s.has(id)) s.delete(id)
  else s.add(id)
  expanded.value = s
}

function pickFolder(f: FolderNodeDTO): void {
  activeTag.value = null
  activeFolder.value = f.id
  emit('select-folder', f.id, f.name)
  if (f.children?.length) toggleExpand(f.id)
}

/*
 * 【第十三轮】删掉了 `pickTag`（扁平标签项入口）。
 *
 * 它在 `vue-tsc` 下报 TS6133「声明但从未使用」—— 全仓搜索确认**没有任何调用点**：
 * 侧栏的标签区早已全部改成标签**树**（`flatTags` 渲染的也是 `TagNode`，
 * 走 `pickTagNode`），右键菜单的"筛选此标签"同样走 `pickTagNode`。
 * 注释里那句"右键菜单等老路径仍在用"是**过期说明**，函数本身是死代码。
 *
 * 教训与 4.15 同源：`.vue` 里的死代码 tsc 看不见（它不检查 .vue），只有
 * `vue-tsc` 或实跑能抓到。
 */

/**
 * 【M3 第 4 批 · UI 修复】点击标签**树节点**。
 *
 * 树节点可能是**虚拟父节点**（`tags` 表里没有对应行、`id` 为 null）。此时也要
 * 能收窄 —— 靠 `fullName` 走 `tagPrefix` 前缀命中（5.15.2：父标签命中整棵子树）。
 *
 * 有子节点时顺带展开：点"工作"却只收窄不展开，用户还得再点一次箭头才能
 * 看到下面有哪些子标签，等于把两步拆成了三步。
 */
function pickTagNode(n: TagNode): void {
  activeFolder.value = null
  activeTag.value = n.id
  activeTagName.value = n.fullName
  emit('select-tag', n.id, n.fullName)
  if (n.children.length > 0 && !tagExpanded.value.has(n.fullName)) {
    toggleTagExpand(n.fullName)
  }
}

/** 点"全部笔记"要把文件夹 / 标签的收窄一起清掉（两者互斥，见 6.4）。 */
function onItem(e: Entry): void {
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
   */
  if (e.key !== 'all') {
    activeFolder.value = null
    activeTag.value = null
    activeTagName.value = ''
  } else {
    activeFolder.value = null
    activeTag.value = null
    activeTagName.value = ''
    emit('select-folder', null, '')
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
        ② **沉浸模式**：第一栏 + 第二栏一起收起，只留编辑区，屏幕左边缘留一条
           很窄的恢复条。这是"进入写作"的入口，对应 `toggle-focus`。

        两个按钮都用**图标 + title**，不放文字：标题行只有 56px（折叠态）/
        240px（展开态）宽，放文字会让两个按钮在折叠态直接溢出。
        图标取"点下去的动作"语义（`ChevronsLeft` 收 / `ChevronsRight` 开），
        与 Notion / Obsidian 的侧边栏折叠同一语汇。
      -->
      <button
        class="side-collapse"
        type="button"
        :aria-label="collapsed ? '展开侧边栏（显示文字）' : '折叠侧边栏（只留图标）'"
        :aria-expanded="!collapsed"
        :title="collapsed ? '展开侧边栏（Ctrl/⌥ 无，纯点击）' : '折叠侧边栏：只留图标'"
        @click="emit('toggle-collapse')"
      >
        <component :is="collapsed ? ChevronsRight : ChevronsLeft" :size="18" />
      </button>
      <button
        class="side-collapse side-collapse-focus"
        type="button"
        aria-label="沉浸模式：只显示笔记"
        title="沉浸模式：收起侧边栏与列表，只留笔记"
        @click="emit('toggle-zen')"
      >
        <PanelLeftClose :size="18" />
      </button>
    </div>
    <div class="side-scroll">
      <!-- 4.4.1 ① 快速访问：六项，顺序固定，不随使用频率变化。 -->
      <p v-if="showLabels" class="side-title">快速访问</p>
      <ul class="side-list">
        <li v-for="e in QUICK" :key="e.key">
          <button
            class="side-item"
            :class="{ 'side-item-icon': !showLabels }"
            type="button"
            :title="e.pending ? `${e.text}（第 5 批 M3.7 / M3.8 落地）` : e.text"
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
            :class="{ 'side-item-icon': !showLabels }"
            type="button"
            :title="e.pending ? `${e.text}（第 5 批 M3.7 落地）` : e.text"
            @click="emit('navigate', e.key)"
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
        <ul class="side-list side-tree">
          <li v-for="row in flatFolders" :key="row.node.id">
            <div
              class="side-item side-node"
              :class="{ 'side-active': activeFolder === row.node.id }"
              :style="{ paddingLeft: 10 + row.depth * 14 + 'px' }"
              role="button"
              tabindex="0"
              @click="pickFolder(row.node)"
              @keydown.enter="pickFolder(row.node)"
              @contextmenu="onFolderContextMenu($event, row.node)"
            >
              <button
                v-if="row.hasChildren"
                class="side-caret"
                type="button"
                :aria-label="expanded.has(row.node.id) ? '折叠' : '展开'"
                @click.stop="toggleExpand(row.node.id)"
              >
                {{ expanded.has(row.node.id) ? '▾' : '▸' }}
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

          【M3 第 4 批 · UI 修复】按 `/` 归类为**标签树**（4.8 / 5.15.2 明文要求，
          原实现是扁平列表，"按标签归类"等于没做）。
          点任一节点 → `tagPrefix` 命中**整棵子树**（含虚拟父节点）。
        -->
        <div class="side-head">
          <p class="side-title side-title-2">标签</p>
          <button
            class="side-add"
            type="button"
            aria-label="新建标签（用 / 表示层级）"
            title="新建标签（用 / 表示层级，如 工作/会议）"
            @click="createTag"
          >
            <Plus :size="14" />
          </button>
        </div>
        <ul class="side-list">
          <li v-for="n in flatTags" :key="n.fullName">
            <div
              class="side-item side-node"
              :class="{ 'side-active': activeTagName === n.fullName }"
              :style="{ paddingLeft: 10 + n.depth * 14 + 'px' }"
              role="button"
              tabindex="0"
              :title="n.children.length > 0 ? `${n.fullName}（含子标签共 ${n.total} 篇）` : n.fullName"
              @click="pickTagNode(n)"
              @keydown.enter="pickTagNode(n)"
              @contextmenu="n.id !== null ? onTagContextMenu($event, { id: n.id, name: n.fullName, color: n.color, noteCount: n.ownCount }) : null"
            >
              <button
                v-if="n.children.length > 0"
                class="side-caret"
                type="button"
                :aria-label="tagExpanded.has(n.fullName) ? '折叠' : '展开'"
                @click.stop="toggleTagExpand(n.fullName)"
              >
                {{ tagExpanded.has(n.fullName) ? '▾' : '▸' }}
              </button>
              <span v-else class="side-caret side-caret-empty" aria-hidden="true"></span>
              <span
                class="side-dot"
                :style="{ background: n.color || 'var(--c-muted)' }"
                aria-hidden="true"
              ></span>
              <span class="side-text">{{ n.label }}</span>
              <span class="side-count">{{ n.total }}</span>
            </div>
          </li>
        </ul>
        <p v-if="tags.length === 0" class="side-empty">暂无标签</p>
      </template>
    </div>

    <!-- 4.4.1 ④ 底部固定段：写作热图迷你 + 设置。 -->
    <div class="side-foot">
      <!--
        4.4.1 ④ 底部固定段：写作热图迷你 + 设置。

        两者本身随 **M3.7 / M3.8（第 5 批）** 落地，此处只占位。占位必须
        **明确告知未落地**，不能默默执行一个不相干的动作 —— 此前"设置"按钮
        发的是 `navigate('all')`，点下去实际效果是**把列表筛选重置为"全部"**，
        用户以为进设置页，结果是自己的筛选被清掉了。

        与上方"视图"分组同一口径：用 `pending` 标记 + 点击给 Toast。
      -->
      <div v-if="showLabels" class="side-heatmap" aria-label="写作热图迷你">
        <Flame :size="16" class="side-ico" />
        <span>写作热图</span>
      </div>
      <!--
        4.6.1：主题切换（浅色 → 深色 → 跟随系统 循环）。

        落点在底部段、与"设置"并列：设置页本身属 M3.10（第 6 批），届时本入口
        并入设置页；在那之前它必须**常驻可见**（4.4.1 第 12 条同一口径：主操作
        不得只有隐藏入口）。

        图标随**当前实际呈现**的主题变（跟随系统时显示系统算出来的那个），
        而不是随设置值变 —— 否则选了"跟随系统"后图标永远停在太阳，用户无法
        从图标判断现在到底是浅是深。
      -->
      <button
        class="side-item"
        :class="{ 'side-item-icon': !showLabels }"
        type="button"
        :aria-label="`主题：${themeLabel}，点击切换`"
        :title="`主题：${themeLabel}（点击切换）`"
        @click="cycleTheme()"
      >
        <Sun v-if="resolvedTheme === 'light'" :size="18" class="side-ico" />
        <Moon v-else :size="18" class="side-ico" />
        <span v-if="showLabels" class="side-text">{{ themeLabel }}</span>
      </button>
      <button
        class="side-item"
        :class="{ 'side-item-icon': !showLabels }"
        type="button"
        title="设置（第 5 批 M3.8 落地）"
        @click="emit('navigate', 'settings')"
      >
        <Settings :size="18" class="side-ico" />
        <span v-if="showLabels" class="side-text">设置</span>
      </button>
    </div>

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
 */
.side-collapsed .side-head {
  justify-content: center;
  padding: 0;
}
.side-collapse {
  /* 【移动优先】基础态**隐藏**：抽屉形态下侧边栏不占布局流，折叠它没有意义。
   * 下方的 ≥1080px 断点（三栏常驻）才显示它。 */
  display: none;
  align-items: center;
  justify-content: center;
  flex: 0 0 auto;
  width: 28px;
  height: 28px;
  border: 1px solid transparent;
  background: transparent;
  color: var(--c-muted);
  border-radius: var(--radius-sm, 4px);
  font-size: 13px;
  cursor: pointer;
  padding: 0;
}
.side-collapse:hover {
  color: var(--c-text);
  border-color: var(--c-border);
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
.side-scroll {
  flex: 1 1 auto;
  min-height: 0;
  overflow-y: auto;
  padding: 8px 6px;
}
.side-title {
  margin: 8px 8px 4px;
  font-size: 11px;
  color: var(--c-muted);
  letter-spacing: 0.04em;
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
  width: 22px;
  height: 22px;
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
.side-title-2 {
  margin-top: 14px;
}
.side-list {
  list-style: none;
  margin: 0;
  padding: 0;
}
.side-sub {
  padding-left: 14px;
}
.side-item {
  display: flex;
  align-items: center;
  gap: 8px;
  width: 100%;
  border: 0;
  background: transparent;
  color: var(--c-text);
  border-radius: 6px;
  padding: 8px 10px;
  min-height: 36px;
  font-size: 13px;
  cursor: pointer;
  text-align: left;
}
.side-item:hover {
  background: var(--c-hover, var(--c-border));
}
.side-active {
  background: var(--c-hover, var(--c-border));
  font-weight: 600;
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
.side-caret {
  flex: 0 0 auto;
  width: 14px;
  border: 0;
  background: transparent;
  color: var(--c-muted);
  font-size: 10px;
  cursor: pointer;
  padding: 0;
}
.side-caret-empty {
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
  font-size: 11px;
  color: var(--c-muted);
}
.side-empty {
  margin: 4px 10px;
  font-size: 12px;
  color: var(--c-muted);
}
.side-foot {
  flex: 0 0 auto;
  border-top: 1px solid var(--c-border);
  padding: 8px 6px;
}
.side-heatmap {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  font-size: 11px;
  color: var(--c-muted);
  padding: 6px 10px 8px;
}
/*
 * 沉浸模式按钮：与"图标条折叠"同一行、同一规格，只在**展开态**有意义。
 * 折叠态（56px）下再点"收起全部"是重复动作，故隐藏 —— 留一个点了没变化的
 * 按钮比没有更糟（与 ≤1080px 抽屉态隐藏折叠按钮同一口径）。
 */
.side-collapsed .side-collapse-focus {
  display: none;
}
</style>
