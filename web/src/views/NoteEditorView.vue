<script setup lang="ts">
// 4.4.2 编辑器区域结构：标题栏 / 工具栏 / 正文 / 状态栏 四段固定结构。
// 缺任何一段都会导致某项能力无处安放。
//
// 保存状态机的六种取值（4.4.2.4）+ 5.17 的离线保护。
import {
  computed,
  nextTick,
  onActivated,
  onBeforeUnmount,
  onDeactivated,
  onMounted,
  ref,
  watch,
} from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { Annotation, Compartment, EditorState } from '@codemirror/state'
import { EditorView, keymap, lineNumbers, type KeyBinding, type ViewUpdate } from '@codemirror/view'
import { history, historyKeymap, defaultKeymap } from '@codemirror/commands'
import { markdown } from '@codemirror/lang-markdown'
import { api, ApiRequestError, classifyFetchError, downloadFile } from '../api/client'
import { fetchAllNoteOptions } from '../api/noteOptions'
import { ErrorCode } from '@shared/types'
import * as save from '../sync/save'
import * as outbox from '../sync/outbox'
import {
  type SyncStatus,
  setState,
  subscribe,
  markDirty,
  probeNow,
} from '../sync/connection'
import { setBackupProvider, copyContent, downloadMarkdown } from '../sync/backup'
import { pushToast } from '../ui/toast'
import { railShiftPx } from '../state/layout'
// 【第六十一轮】排版偏好 → CSS 变量 / 初始打开模式（见 state/typography.ts 文件头）。
import {
  applyLineWidth,
  applyTypography,
  initialLineWidth,
  initialNarrowWidth,
  initialOpenMode,
  getShowLineNumbers,
  getSpellcheck,
  TYPOGRAPHY_EVENT,
  type TypographyPrefs,
} from '../state/typography'
import { generateUid as uidGenerate } from '../state/uid'
import { publishNoteTitle } from '../state/noteTitle'
import { runCommand, type CommandName } from '../editor/commands'
// 5.13.1 键位体系：编辑器内四个动作读它，不再硬编码（审查修正 M4）。
import {
  bindingFor,
  comboToCM6,
  onBindingsChange,
  DEFAULT_BINDINGS,
} from '../composables/useKeybindings'
// 5.13「表格内编辑增强」（M4.6）：Tab / Shift+Tab / Enter，命令面板提供
// 「新增列 / 删除行」。仅作用于管道表格单元格内，其余位置原样放行。
import {
  tableEditorKeymap,
  tableCommands,
  runTableCommand,
} from '../editor/tableEdit'
import { toggleTaskLine } from '../editor/taskline'
import ConflictDialog from '../components/ConflictDialog.vue'
import ConfirmDialog from '../components/ConfirmDialog.vue'
import NotePreview from '../components/NotePreview.vue'
import PropertyPanel from '../components/PropertyPanel.vue'
import InfoPanel from '../components/InfoPanel.vue'
import PickerDialog from '../components/PickerDialog.vue'
import VersionHistoryDialog from '../components/VersionHistoryDialog.vue'
// 4.8（M3.10 第 6 批）：多标签与最近查看的本地登记。
import { closeTabAndNext, openTab, renameTab } from '../state/tabs'
import { dailyDateOf, dailyNoteTarget, shiftDailyDate } from '../state/daily'
import { pushRecentNote } from '../state/recents'
// 4.3.6（M3.9 第 6 批）：双击编辑器切换编辑 / 预览。
import { onDoubleTap } from '../composables/useGestures'
// 面板宽度（320px）与挤压分界（1440px）写在 CSS 里（见 .panel 的媒体查询），
// 常量本身留在 state/panel.ts 作为**规格真源**，由 m35 的判据比对二者一致。
import { readPanelState, togglePanel, writePanelState, type PanelKind } from '../state/panel'
import { takeSearchNav } from '../state/searchNav'
import {
  normalizeMetadata,
  type Metadata as RawMetadata,
} from '../metadata/custom'
import {
  SearchQuery,
  findNext,
  openSearchPanel,
  search as cmSearch,
  setSearchQuery,
} from '@codemirror/search'
import { autocompletion } from '@codemirror/autocomplete'
// 【第 15 章审查补录 · M3.3】5.13 的打字机模式、自动补全（` @ ` / `[` / 斜杠命令）
// 与笔记内查找替换（Ctrl+F / Ctrl+H）此前无子阶段认领，随编辑器本体一并落地。
import { typewriterEnabled, typewriterMode } from '../editor/typewriter'
import { completionSources, invalidateTitles } from '../editor/completion'
// 第六十九轮：`[[标题]]` 在编辑态也着色（markdown 语言不认识这套语法）。
import { wikiHighlight } from '../editor/wikiHighlight'
// 5.6：锚点滚动与预览区内部锚点链接**共用**这一个实现。
import { scrollToAnchor } from '../markdown/anchor'
import { buildOutline, resolveOutlineTargetLine } from '../editor/outline'
import {
  FILE_ACCEPT,
  IMAGE_ACCEPT,
  filterPickedFiles,
  htmlToMarkdown,
  markupFor,
  placeholderFor,
  remoteImages,
  uploadFile,
} from '../composables/useImageUpload'
import FloatingToolbar from '../components/FloatingToolbar.vue'
import ContextMenu from '../components/ContextMenu.vue'
import {
  Bold,
  Italic,
  Strikethrough,
  Highlighter,
  Heading,
  Heading1,
  Heading2,
  Heading3,
  Heading4,
  List,
  ListOrdered,
  ListChecks,
  ListTree,
  Quote,
  Code,
  SquareCode,
  Link as LinkIcon,
  Image as ImageIcon,
  Table as TableIcon,
  // 【第二十五轮】「插入附件」用回形针、「网络图片」用链接图示，三者图标互不重复。
  Paperclip,
  Link2,
  Star,
  Pin,
  Columns2,
  Eye,
  Pencil,
  Save,
  ArrowLeft,
  Ellipsis,
  Maximize2,
  Minimize2,
  SlidersHorizontal,
  Info,
  Copy,
  FileDown,
  ChevronLeft,
  ChevronRight,
  // 【第五十三轮】底栏第二行图标条：表格增列 / 删行要互不相同的图示。
  Columns3,
  Rows3,
} from '@lucide/vue'

/**
 * 4.4.2.3 三种模式：仅编辑 / 仅预览 / 分屏。
 *
 * 默认进入**预览**：打开一篇已存在的笔记，第一诉求是"看"，不是"改"；
 * 默认进编辑态会让"打开即进入可修改状态"成为常态，误触改字的代价由用户承担。
 *
 * 【新建即编辑】唯一例外是**刚新建**的笔记：它是空的，预览态下一片空白，
 * 用户还得再点一次「编辑」。新建入口带 `?mode=edit`，在 `route` 就绪后立刻
 * 落到 `mode`（见下方 route 定义处）—— 必须在 watch(mode) 注册之前改，
 * 否则 setMode 会额外触发一次 buildEditor，与 onMounted 里那次叠成"建了又拆再建"。
 */
type Mode = 'edit' | 'preview' | 'split'
const NEW_NOTE_EDIT_QUERY = 'edit'
/*
 * 【第六十一轮】初始模式改为读偏好（`preferences.default_open_mode`，
 * 经 `state/typography.ts` 的**本地镜像**同步取得）。
 *
 * 为什么不用异步读回来的值再切：路由就绪到首帧之间没有等待 HTTP 的余地，
 * 晚一步切会先画一帧预览再跳成编辑（可见的闪动，长文下更明显）。
 * 镜像由设置改动时写入，读起来是同步的 —— 与 `index.html` 用内联脚本
 * 先定主题是同一条理由。默认值仍是 `'preview'`（下方原始口径不变）。
 */
const mode = ref<Mode>(initialOpenMode())

/** 4.4.2.3：分屏后每栏需 ≥ 420px，反推视口需 ≥ 1440px。 */
const SPLIT_MIN_PANE_PX = 420
const SPLIT_MIN_VIEWPORT_PX = 1440
/** 分隔条可拖动范围（4.4.2.3：30%–70%）。 */
const SPLIT_MIN_RATIO = 0.3
const SPLIT_MAX_RATIO = 0.7
/**
 * 分隔条自身占位（与 .split-divider 的 flex-basis 一致）。
 *
 * 栏宽判定要先把它扣掉：分隔条是 flex 兄弟项，不扣就会把 4px 算进某一栏，
 * 420px 边界上产生 2px 误差（早降级/晚降级各一次）。
 */
const SPLIT_DIVIDER_PX = 4

/**
 * 4.4.2.3 / 4.6：正文区的阅读舒适宽度。
 *
 * 与编辑区同一口径（`--content-max-width`，方案书 934 行：编辑与预览共用、
 * 宽屏居中）。默认**不要全屏**——超过该宽度的行串行率显著上升；同时提供
 * 一个图标按钮在全屏 / 窄栏之间切换（用户明确要求，行业惯例同 Obsidian
 * 的阅读视图）。
 *
 * **自动处理最小宽度**：视口 ≤ 舒适宽度时窄栏没有意义（列与视口等宽甚至
 * 更宽，还会挤出双向滚动条），此时自动回到全屏，不需要用户手动切。
 *
 * 【M3.3 第三轮 UI 修正】720 → 800，与 tokens.css 的令牌同步（排版学
 * 45–75 字符区间，正文 768px ≈ 48 个中文字符）。**这两个数必须一起改**：
 * 阈值小于令牌时，视口落在两者之间会出现"窄栏已满却仍居中"的怪状态。
 *
 * 【第六十二轮】改为引用 `state/typography.ts` 的 `COMFORT_WIDTH`：这个阈值
 * 同时也是"设置里没有行宽档位、只有工具栏按钮"那条决定的判据来源，两处各写
 * 一个 800 就是下一次"改了这边忘了那边"的起点。
 *
 * 【第十三轮】改为**用户可调的窄宽宽度**（`editor_narrow_width`，640–960）。
 * 旧版硬编码 800 与 `--content-max-width` 同源；现在窄宽宽度由设置窗体控制，
 * 阈值跟随用户设定。
 */
const narrowWidth = ref(initialNarrowWidth())
// 窄宽设置变更时同步（设置窗体改 editor_narrow_width → typography 写 localStorage → 此处跟上）。
function syncNarrowWidth(): void {
  narrowWidth.value = initialNarrowWidth()
}

/**
 * 用户显式选择：true = 全屏铺满；false = 舒适宽度窄栏。
 *
 * 【第六十二轮】**初值来自本地镜像**（`ui:line-width`），不再是写死的 `false`。
 * 原来这个选择是会话级的：切到全屏、离开笔记再回来又变回窄栏，用户会以为
 * "按钮没记住"。行宽是偏好（Bear / Ulysses / Obsidian 都会记住），
 * 持久化后与设置里的其它排版项同一语义。
 */
const previewWide = ref(initialLineWidth() === '100%')

/**
 * 切换"舒适宽度 ↔ 铺满"。
 *
 * 一次点击做三件事：改视觉（CSS 变量）、记本地（首帧宽度）、同步服务端
 * （跨设备）。**顺序不能反**：先落视觉，用户立刻看到；网络失败只影响下一次
 * 首帧（读到旧值），不会让按钮"点了没反应"。
 */
function toggleWidth(): void {
  const next = previewWide.value ? String(narrowWidth.value) : '100%'
  previewWide.value = !previewWide.value
  applyLineWidth(next)
  void api.put('/api/preferences', { editor_line_width: next }).catch(() => {
    // 偏好同步失败：视觉已经变了，不回滚（回滚会让按钮"闪一下又回去"）。
    // 下一次进笔记读到的是服务端旧值，属于可自愈的偏差，不打扰用户。
  })
}


/**
 * 6.2 单篇笔记的完整形态。
 *
 * 【第 4 批补充】属性面板要读到 `metadata`（图标 / 封面 / 别名 / 自定义属性）、
 * `folderId`、`tags`、`createdAt` / `updatedAt`。此前只声明了编辑器用到的六个
 * 字段 —— 属性面板按它取 `metadata` 会永远读到 undefined，且不报错。
 */
interface NoteDTO {
  uid: string
  title: string
  content: string
  version: number
  deletedAt: string | null
  isPinned?: boolean
  isFavorite?: boolean
  isArchived?: boolean
  /** 后端是 json.RawMessage：可能是任意对象，也可能是 null。 */
  metadata?: RawMetadata | null
  folderId?: number | null
  createdAt?: string
  updatedAt?: string
  tags?: { id: number; name: string; color?: string }[]
}

/** 预览用的图片尺寸映射（`metadata.imageSizes`，5.14）。 */
function imageSizesOf(m: RawMetadata | null | undefined): Record<string, 'small' | 'medium' | 'full'> {
  const o = normalizeMetadata(m)
  const v = o['imageSizes']
  if (v && typeof v === 'object' && !Array.isArray(v)) {
    return v as Record<string, 'small' | 'medium' | 'full'>
  }
  return {}
}

const route = useRoute()
const router = useRouter()

/*
 * 【新建即编辑】`?mode=edit` 落到 `mode` —— 必须在 **`watch(mode)` 注册之前**。
 *
 * 晚一步（例如放进 onMounted）就会先被 watch(mode) 触发一次，与 onMounted 里
 * 那次 `buildEditor()` 叠成"建了又拆再建"（见 mode 声明处的注释）。setup 体
 * 早于所有 watch 注册，是唯一安全的位置。
 */
if (route.query.mode === NEW_NOTE_EDIT_QUERY) mode.value = 'edit'

/**
 * 消费 `?mode=edit`：把"新建后直接开写"这个**一次性意图**从地址栏抹掉。
 *
 * `mode` 的初值已在上方按该参数取过，这里只负责清参数 —— 留着它会让
 * 刷新页面、或把地址分享出去时**再次**进入编辑态；一次性意图不该有第二次
 * 副作用（也正因如此，`?line=` 那种可分享的参数不在此列）。
 *
 * 两处调用：① `onMounted`，整页导航 / 刷新进来的首次挂载；
 * ② `watch([uid, line])` 的换篇分支，KeepAlive 复用组件、setup 不再执行。
 */
function consumeEditIntent(): void {
  if (route.query.mode !== NEW_NOTE_EDIT_QUERY) return
  const next: Record<string, string> = {}
  for (const [k, v] of Object.entries(route.query)) {
    if (k !== 'mode' && typeof v === 'string') next[k] = v
  }
  void router.replace({ path: route.path, query: next })
}

const uid = computed(() => String(route.params.uid ?? ''))
const note = ref<NoteDTO | null>(null)
const title = ref('')
/**
 * 标题输入框的**字符宽度**：跟随文字增长（4.4.2.1），上限由 CSS 的 `max-width`
 * 按断点封顶。`size` 是 `<input>` 原生的内容宽度属性，零 JS 测量、零重排。
 */
const titleSize = computed(() => Math.min(60, Math.max(8, (title.value?.length ?? 0) + 2)))

/*
 * 【第十二轮】改名**立刻**同步第二栏（列表 / 卡片）。
 *
 * 旧行为要等下一次 reload（切筛选、刷新页面）第二栏才变，而标题栏里已经是新标题
 * —— 同一个名字在同一屏上显示两个值，用户只会判定"没保存上"。
 * 行业口径（Notion / Bear / Apple Notes / 语雀）都是**改名即同步列表**：
 * 列表就在旁边看着，延迟同步等于给了两个互相矛盾的真相。
 *
 * 走共享 ref 而不是 reload：reload 要打一次分页请求、还会把滚动位置与
 * 多选状态清掉，为改一个标题付这个代价不值得（列表数据本来就在内存里）。
 * 落库仍走既有的防抖保存，与显示无关。
 */
watch(title, (t) => {
  if (uid.value) publishNoteTitle(uid.value, t)
  // 4.8：标签条显示的是标题，改名后要跟着变（否则标签上永远是旧名）。
  if (uid.value) renameTab(uid.value, t)
})
const loading = ref(true)
const loadErr = ref('')
/**
 * 5.15.4 第 3 条：**当前这篇是不是每日笔记**，是则记下它的 `date`。
 *
 * 空串 = 不是每日笔记（或还没查）⇒ 标题栏的「昨天 / 明天」不渲染。
 * 换篇时在 `load()` 开头清空，避免上一篇的日期残留在新篇上。
 */
const dailyDate = ref('')

/** 4.10：deletedAt 非空 = 回收站笔记 = 只读态。自动保存定时器不启动。 */
const readOnly = computed(() => !!note.value?.deletedAt)

/** 4.4.2.1 收藏 / 置顶：两个图标开关，当前态高亮。 */
const isPinned = ref(false)
const isFavorite = ref(false)

// 服务端基准（三方比较用）
const baseVersion = ref(0)
const baseContent = ref('')
const baseTitle = ref('')

const status = ref<SyncStatus>({ state: 'synced', reason: null, pending: 0, attempt: 0 })
let unsub: (() => void) | null = null

let view: EditorView | null = null

/*
 * 【M3 第 4 批 · 二次审查】编辑器实例的**响应式版本号**。
 *
 * `view` 是普通变量（非 ref），`watch(() => view, ...)` 在 Vue 里**建立不起依赖** ——
 * 它对一个非响应式值求值时拿不到 dep，于是回调**永远不会在 view 变化时触发**。
 * 后果是换笔记重建编辑器后，大纲的滚动监听仍挂在**已销毁的 scrollDOM** 上
 * （或被摘掉后再也不补），表现为"切到第二篇笔记后大纲高亮不动了"。
 *
 * 把 view 整体改成 ref 要动几十处引用、风险过大；这里用一个计数器表达
 * "实例换过了"，只改实例创建/销毁的三处写入点。
 */
const viewSeq = ref(0)
const host = ref<HTMLDivElement | null>(null)
const bodyEl = ref<HTMLElement | null>(null)
const previewRef = ref<{ rootEl: () => HTMLElement | null } | null>(null)

/**
 * 编辑器内容的外部镜像。
 *
 * 切到预览时宿主 div 被 v-else 卸载，而 view 仍持有已销毁的 DOM 节点；
 * 切回编辑时新 div 建好，但 `!view` 为 false 故不重建 —— 表现为「正文没了、
 * 连编辑框都没了」，必须返回首页重进才恢复。销毁前把内容存到这里，
 * 重建时灌回去即可。
 */
let docText = ''

/** 预览用的正文副本：随击键更新，供 NotePreview 渲染（分屏同步滚动的基础）。 */
const contentRef = ref('')

/** 1.5 s 防抖自动保存（5.17.4 与草稿同一拍）。 */
const AUTOSAVE_MS = 1500
let timer: number | null = null
const dirty = ref(false)
/**
 * 自动保存是否已暂停（4.4.2.1 / 4.4.2.4）。
 *
 * 三个态都必须暂停：`deferred`、`error`、`conflict`。前两个由 5.17.2 的探活
 * flush 统一接管（否则一边退避探活、一边每 1.5 s 再发请求）；`conflict` 必须
 * 等用户裁决，继续自动保存只会不断撞同一把乐观锁。
 */
let autoPaused = false

/**
 * 5.8.3：字符数与词数**一趟扫描**同时算出来。
 *
 * 口径（第六十六轮修订）：
 *   · 字符数按**码点**计（不用 `.length`，它按 UTF-16 code unit，一个 emoji 算 2）；
 *   · 词数 = **CJK 逐字** + **西文按连续字母数字串**。
 *
 * 【为什么 CJK 要逐字】旧实现只有 `/[\p{L}\p{N}]+/gu` 一条规则，而 Han 属于
 * `\p{L}` —— 一整段中文只算 1 个词（"今天天气不错" = 1），中文用户看到的「词」
 * 越写越不动，会被读成"统计坏了"。MS Word / WPS 的「字数」口径就是 CJK 一字一词，
 * 这里照此对齐：CJK 一个字算一个词，西文仍按串。
 *
 * 【为什么是单趟 + 码点分类，而不是两条正则】三种实现实测（80 万字符中文文档，
 * `tmp/r66-stats2.mjs` / `r66-stats3.mjs`）：
 *   · 旧口径（单条正则数西文串）        48 ms / 次 —— 中文还数错了；
 *   · exec 循环逐字数 CJK + replace 一次 129 ms / 次；
 *   · 本实现（一趟码点循环，区间判定 CJK）**11.7 ms / 次**，且口径正确。
 * 慢在"正则扫全串"与"建一份等长的临时串"这两件上，都是可以省掉的：CJK 的区间
 * 是固定的几段码点（汉字 / 假名 / 谚文），比 `\p{Script=…}` 的属性查表快一个量级；
 * 非 ASCII 且非 CJK 的字符才退回去问一次 `\p{L}\p{N}`（中文文档里这类字符极少）。
 *
 * 规模参照（同一台机器，均为单次耗时）：1 万字符 0.3 ms / 10 万 1.6 ms /
 * 51.2 万（单篇上限）7.5 ms。调用点每 200 ms 最多一次，故 51 万字的长文也只占
 * 约 4% 的主线程。
 */
const WORD_ONE_RE = /[\p{L}\p{N}]/u

/** 汉字 / 假名 / 谚文的码点区间（`\p{Script=Han}` 等的等价手写版）。 */
function isCJKCodePoint(cp: number): boolean {
  return (
    (cp >= 0x1100 && cp <= 0x11ff) || // 谚文字母
    (cp >= 0x3040 && cp <= 0x309f) || // 平假名
    (cp >= 0x30a0 && cp <= 0x30ff) || // 片假名
    (cp >= 0x3400 && cp <= 0x4dbf) || // 汉字扩展 A
    (cp >= 0x4e00 && cp <= 0x9fff) || // 汉字基本区
    (cp >= 0xac00 && cp <= 0xd7af) || // 谚文音节
    (cp >= 0xf900 && cp <= 0xfaff) || // 汉字兼容
    (cp >= 0x20000 && cp <= 0x3ffff) // 汉字扩展 B 及以后
  )
}

/** 是否"词字符"（西文口径：字母或数字，**不含** CJK，CJK 另行逐字计）。 */
function isWordCodePoint(cp: number): boolean {
  if ((cp >= 0x30 && cp <= 0x39) || (cp >= 0x41 && cp <= 0x5a) || (cp >= 0x61 && cp <= 0x7a)) return true
  if (cp < 0x80) return false
  if (isCJKCodePoint(cp)) return false
  return WORD_ONE_RE.test(String.fromCodePoint(cp))
}

/** 一次遍历同时得到字符数与词数（见上方口径与实测）。 */
function scanText(s: string): { chars: number; words: number } {
  let chars = 0
  let cjk = 0
  let latin = 0
  let inRun = false
  for (let i = 0; i < s.length; ) {
    const cp = s.codePointAt(i) ?? 0
    chars += 1
    if (isCJKCodePoint(cp)) {
      cjk += 1
      inRun = false
    } else if (isWordCodePoint(cp)) {
      // 连续串只记一次（"hello" = 1 词，不是 5 词）。
      if (!inRun) {
        latin += 1
        inRun = true
      }
    } else {
      inRun = false
    }
    i += cp > 0xffff ? 2 : 1
  }
  return { chars, words: cjk + latin }
}

/**
 * 4.4.2.4：字符数 · 词数（**200 ms 节流**，与预览渲染同一拍）。
 *
 * 【第七轮】原实现是 `computed(() => charCount(currentText()))`。`currentText()`
 * 读的是**非响应式**的 `view` / `docText`，这个 computed 实际只依赖 `note.value`
 * —— Vue 于是把它永久缓存住：编辑正文时状态栏的计数**纹丝不动**（只有替换
 * note 对象的少数几条路径会刷新它）。5.8.3 的口径是对的，问题出在响应式上。
 *
 * 改成 ref + 定时器后副作用还有两个：① 计数真的会跟着输入走；② O(n) 的统计从
 * "每击键一次"降为"每 200 ms 最多一次"。
 *
 * 【第六十六轮 · 措辞校正】这里是**节流**（trailing throttle），不是防抖：
 * `statsTimer !== null` 时直接 return，后续击键**不重置**定时器。对统计来说节流
 * 才是对的 —— 防抖会在连续输入时一直不刷新（一边打字一边看不到字数变化），
 * 而节流保证每 200 ms 最多重算一次、匀速更新。上限固定为 5 次/秒。
 */
const stats = ref({ chars: 0, words: 0 })
let statsTimer: number | null = null

/**
 * 信息面板（大纲 / 导图）要读正文。
 *
 * **必须是 ref**：模板里直接写 `:content="currentText()"` 读的是非响应式的
 * `view` / `docText`，Vue 建立不起依赖 —— 表现为"打开信息面板，输入一大段，
 * 大纲纹丝不动"。与状态栏计数同一个坑（4.4.2.4 那条），故挂在**同一个 200 ms
 * 节流**上，不额外增加每击键一次的开销。
 */
const panelContent = ref('')

function scheduleStats(): void {
  if (statsTimer !== null) return
  statsTimer = window.setTimeout(() => {
    statsTimer = null
    const t = currentText()
    stats.value = scanText(t)
    /*
     * 【M3 第 4 批 · 第十二轮 · 修 bug】`panelContent` **无条件更新**。
     *
     * 旧写法是 `if (outlineVisible.value) panelContent.value = t`，理由是
     * "面板不可见时不要为 buildOutline 付 O(n) 的解析代价"。但这条优化**是假的**：
     *
     *   · `buildOutline` 是 InfoPanel 里的 `computed`，只在 **InfoPanel 被渲染时**
     *     才求值 —— 而 InfoPanel 的渲染条件是 `activePanel !== null`（面板可见）。
     *     面板不可见 ⇒ 组件根本没挂载 ⇒ 写不写这个字符串，解析都**不会**发生；
     *   · 反过来，面板可见时它**本来就该**解析 —— 这正是"大纲实时同步"的定义；
     *   · 而 `t = currentText()` 这一行**无论如何都要执行**（状态栏字数要用），
     *     写一次 ref 只是多一次赋值，成本可忽略。
     *
     * 于是这条守卫只带来了 bug，没带来任何收益：面板隐藏期间用户敲的字
     * **不会**进 panelContent，而打开面板时又有 `if (!panelContent.value)` 这个
     * "只在空时才补"的条件 —— 字符串非空 ⇒ 永远不刷新。表现就是用户实测的
     * "加了 H2 / H3，大纲还是只显示原来那一条 H1"，且必须再敲一个字才突然出现。
     *
     * 去掉守卫后：隐藏期间照常写（免费），可见时自然是最新的。
     * ref 赋值有相等性检查，内容没变不会触发重算，不会多跑 buildOutline。
     */
    panelContent.value = t
  }, 200)
}

function stopStats(): void {
  if (statsTimer !== null) {
    window.clearTimeout(statsTimer)
    statsTimer = null
  }
}

function currentText(): string {
  return view ? view.state.doc.toString() : docText || (note.value?.content ?? '')
}

/*
 * 【第二十四轮 · 真实缺陷】**程序性写入不是用户改动**。
 *
 * `updateListener` 里原本写的是"docChanged 就 scheduleSave()"，而触发
 * docChanged 的远不止用户击键：
 *
 *   · `load()` 换篇时灌入新一篇的正文；
 *   · `setContentText()`（恢复草稿 / 恢复历史版本 / 命令面板整篇替换）；
 *   · 构建编辑器、切换模式时的重建。
 *
 * 于是**每次打开一篇笔记都会立刻产生一次"未保存改动"** —— 保存的就是刚从
 * 服务端读回来的那一份，服务端版本被白白推进一次。更糟的是换篇那一次会与
 * 失焦保存、防抖保存**并发**：三发 PUT 都带同一个 baseVersion，第一发成功，
 * 其余必然 409 ⇒ 冲突态 ⇒ 队列不清 ⇒ localStorage 里的草稿删不掉 ⇒
 * 下一次进入这篇又弹"检测到未保存的草稿，是否恢复？"，恢复又 409 ——
 * 用户实测的**恶性循环**（新建一篇、关掉标签、再进来就反复问，且此后新建
 * 任何笔记都一直提示"未保存"）。
 *
 * CM6 的正规做法是给"不是用户敲出来的" transaction 打 annotation
 * （`@codemirror/state` 的 `Annotation`，协同编辑的 `Transaction.remote`
 * 就是这个用法）。这里照此办理：**只有不带本标记的变更才置脏**。
 *
 * 判据写成"存在任一未标记的 transaction"而不是"全部带标记"：一次 dispatch
 * 里混了用户改动时（罕见但可能），宁可多存一次也不能漏存 —— 漏存是丢内容，
 * 多存只是多一次 PUT。
 */
const programmaticChange = Annotation.define<boolean>()

/** 程序性整篇替换：灌正文但不置脏（调用方需要落库时自行 doSave）。 */
function dispatchProgrammatic(text: string): void {
  if (!view) return
  view.dispatch({
    changes: { from: 0, to: view.state.doc.length, insert: text },
    annotations: programmaticChange.of(true),
  })
  // 第十六轮：整篇替换（如恢复历史版本）后高度树作废，重新全量测准。
  scheduleHeightWarmUp()
}

/**
 * 把正文推给预览副本。
 *
 * 【第七轮性能】只在**分屏**下做。这一步是 `doc.toString()` —— 一次 O(文档
 * 长度) 的全量拷贝，每个击键都要来一次；而它的唯一消费者是 NotePreview，
 * 单栏编辑模式下那个组件根本没挂载，拷出来的字符串当即成为垃圾。
 * 进预览 / 分屏时 destroyEditor 与 setContentText 各补一次（那是一次额模式
 * 切换一次的代价，不是每键一次）。
 */
function syncPreview(): void {
  if (mode.value === 'split') contentRef.value = currentText()
}

/** 把整篇正文替换为 text（编辑区或镜像，取决于编辑器是否挂载）。 */
function setContentText(text: string): void {
  // 整篇替换一律走"程序性"通道：它不是用户敲出来的，不该点亮"未保存"。
  dispatchProgrammatic(text)
  if (!view) docText = text
  contentRef.value = text
  scheduleStats()
}

async function load(): Promise<void> {
  loading.value = true
  loadErr.value = ''
  // 换篇：先回到"服务端有这篇"的默认假设。命中本地孤儿草稿时由
  // checkOrphanDraft 重新置真（不重置会一路用 POST 提交，服务端拒重复 uid）。
  notYetCreated.value = false
  dailyDate.value = ''
  try {
    const n = await api.get<NoteDTO>(`/api/notes/${uid.value}`)
    note.value = n
    title.value = n.title
    /*
     * 【M3 第 6 批】4.8：打开一篇笔记 = 往"多标签"里加一条 + 记一次最近查看。
     *
     * 放在**取到笔记之后**而不是路由变化时：路由变化只能拿到 uid，而标签条
     * 要显示标题；此时再补一次 `renameTab` 会让"先建空标题、再改名"这个中间态
     * 短暂可见（标签条闪一下"未命名笔记"）。
     */
    openTab(uid.value, n.title)
    pushRecentNote(uid.value, n.title)
    baseVersion.value = n.version
    baseContent.value = n.content
    baseTitle.value = n.title
    docText = n.content
    contentRef.value = n.content
    isPinned.value = !!n.isPinned
    isFavorite.value = !!n.isFavorite
    // 属性面板的本地真源：之后所有 metadata 变更都在这个对象上做增量。
    metadataObj.value = normalizeMetadata(n.metadata)
    // 换篇灌正文 = 程序性写入（不置脏，见 programmaticChange 的说明）。
    dispatchProgrammatic(n.content)
    /*
     * 【第九轮】换篇后必须把正文同步给信息面板。
     *
     * `panelContent` 曾只在面板可见时更新，于是"面板开着 → 点另一篇"时，
     * 大纲仍是**上一篇**的标题（上一篇没有标题时就是"这篇笔记还没有标题"，
     * 看起来像大纲坏了）。第十二轮去掉了那道守卫（见 scheduleStats），
     * 这里无条件写一次，让换篇**当场**生效，不必等 200ms 防抖。
     */
    panelContent.value = n.content
    scheduleStats()
    checkDraft()
    // 从搜索面板跳转进来的关键词高亮（一次性，取走即清空）。
    applySearchNav()
    // 5.15.4 第 3 条：「昨天 / 明天」只在**每日笔记**上出现。失败不阻塞打开
    // （一次多余的范围查询而已），安静退化成"没有导航按钮"。
    void refreshDailyDate()
  } catch (e) {
    // 5.17.1：网络层失败说人话，不把 TypeError 原文（"Failed to fetch"）甩给
    // 用户。判定一律走 api 层导出的 classifyFetchError，组件不自行判断。
    const ne = classifyFetchError(e)
    loadErr.value =
      e instanceof ApiRequestError
        ? `${e.code}`
        : ne
          ? '网络不可达（服务未启动或离线）'
          : String(e)
    /*
     * 【第二十三轮】**打开的这篇根本不存在**（GET 4xx）。
     *
     * 到这一步时 `note.value` 还是**上一篇**的内容（组件被复用、没有清空），
     * 于是界面显示的是"上一篇的标题与正文 + 一个不存在的新 uid" —— 用户会
     * 以为自己正在编辑当前这篇，继续打字 → 保存 PUT 必然 4xx。入口不止一个：
     * 任务视图点一条属于已删笔记的任务、书签里留着的旧链接、回收站清空后的
     * 历史记录，都会走到这里。
     *
     * ⚠️ **回收站笔记不在此列**：软删除的笔记 GET 仍返回 200（`deletedAt`
     * 非空），由 4.10 的只读态 + 恢复入口承担，此时**必须留在原地**让用户看
     * 内容、点恢复。只有彻底删除（404）与链接失效（400 非法 uid）才落到这里。
     *
     * 故这里**主动让出编辑区**：提示 + 关掉它的标签 + 回到相邻笔记或空态。
     * 只有 4xx 才这么做，**网络层失败一律不动**（5.17：离线时编辑器必须留在
     * 原地，草稿与恢复入口都在它身上），401 交给统一的鉴权出口。
     *
     * ⚠️ **"本地新建"必须排除**：离线新建的笔记在服务端根本不存在，GET 同样
     * 是 404，而那时编辑器**必须留在原地**（草稿与"是否创建"的入口都在它
     * 身上，5.17.3）。判据是"本地有没有这篇的证据"：`?mode=edit`（新建即
     * 编辑的入口参数）或 outbox / 草稿里有它。否则"离线新建"会被这条
     * 当成"笔记不存在"直接弹走 —— 5.17 最重要的一条兜底就此失效。
     */
    const isLocalNew =
      route.query.mode === NEW_NOTE_EDIT_QUERY ||
      !!outbox.get(uid.value) ||
      outbox.scanDrafts().some((d) => d.uid === uid.value)
    if (
      !isLocalNew &&
      e instanceof ApiRequestError &&
      e.status >= 400 &&
      e.status < 500 &&
      e.status !== 401
    ) {
      const gone = uid.value
      const next = closeTabAndNext(gone)
      // 措辞只说"不存在"：走到这里的一定是彻底删除 / 链接失效，回收站笔记
      // 走的是只读态，不会看到这句话（说"在回收站中"会与 4.10 的提示条打架）。
      pushToast('这篇笔记已不存在（可能已被彻底删除）', 'error')
      void router.push(next ? { path: `/note/${next}` } : { path: '/' })
      return
    }
    // 5.13 / 5.17.3：**草稿存在但 GET 404 = 离线新建、尚未创建成功**。
    // 原实现在此直接结束，离线新建的内容永远找不回来（草稿躺在 localStorage
    // 里却没有入口）—— 违反 5.17.0 原则 3「绝不静默丢弃」。
    checkOrphanDraft()
  } finally {
    loading.value = false
  }
}

/**
 * 5.15.4 第 3 条：刷新"当前这篇是不是每日笔记"。
 *
 * 只查**本月**一行范围（跨月的相邻日由端点自己按 `:date` 新建，前端不需要
 * 知道下个月有哪些天）。失败时安静留空 —— 一次多余的范围查询不值得打断打开。
 */
async function refreshDailyDate(): Promise<void> {
  try {
    dailyDate.value = (await dailyDateOf(uid.value)) ?? ''
  } catch {
    dailyDate.value = ''
  }
}

/**
 * 「昨天 / 明天」：跳到相邻日期的每日笔记（5.15.4 第 3 条）。
 *
 * 走 `POST /api/daily-notes/:date`（200 命中 / 201 新建）而不是前端算 uid ——
 * "不存在就新建"是端点的语义，前端重复一遍就会和它漂移。打开目标复用
 * `dailyNoteTarget`：相邻日若是空页同样直接进编辑态（空页给光标）。
 */
async function gotoDaily(offset: number): Promise<void> {
  if (!dailyDate.value) return
  const date = shiftDailyDate(dailyDate.value, offset)
  try {
    const r = await api.post<{ uid: string; content?: string }>(`/api/daily-notes/${date}`)
    if (r?.uid) void router.push(dailyNoteTarget(r.uid, r.content))
  } catch (e) {
    pushToast(e instanceof ApiRequestError ? e.message || e.code : '网络不可达', 'error')
  }
}

/** 起一个 1.5 s 的自动保存定时器。 */
function armTimer(): void {
  if (timer !== null) clearTimeout(timer)
  timer = window.setTimeout(() => void doSave(false), AUTOSAVE_MS)
}

/**
 * 拆分第 ② 步失败时的常驻提示（5.2 要求给出新笔记链接）。
 * 非空时渲染顶部提示条，由用户显式关闭 —— 不用 Toast，见 onSplitSelection 处说明。
 */
const splitNotice = ref<{ uid: string; title: string } | null>(null)

// ── 5.2「笔记重组（拆分）」 ──────────────────────────────────────────────
//
// 【第 15 章第六轮审查补录】5.2 表格末段与 1.2 复杂度禁令表都要求拆分，
// 但**前端从未实现、15.4 也未给归属**。它挂在编辑器选区上，随 M3.3 的编辑器
// 落地（第 3 批），属第 4 批补充**之前**的欠账，故本批补齐。
//
// 做法严格按 5.2 原文（**不新增后端端点**）：
//   ① `POST /api/notes`  新笔记 content = 选区文本；
//   ② 原笔记移除该段，走**普通保存**（乐观锁）。
//
// **失败分支必须明确**（5.2 明文要求）：第 ② 步失败时提示"新笔记已创建，
// 请手动删除原笔记中的该段"并给出新笔记链接，**绝不回滚第 ① 步** —— 回滚会
// 让用户选中的那段两头都丢（新笔记没了、原笔记也没删）。
async function onSplitSelection(): Promise<void> {
  if (readOnly.value || !view || !note.value) return
  const { from, to } = view.state.selection.main
  if (from === to) return
  const sel = view.state.sliceDoc(from, to)
  if (!sel.trim()) {
    pushToast('选中的是空白，无法拆分', 'info')
    return
  }
  // 新笔记标题：取选区首个非空行，剥掉行首的 # 与 - 等标记，太长则截断。
  const firstLine = sel.split('\n').find((l) => l.trim()) ?? ''
  const raw = firstLine.replace(/^\s*#{1,6}\s*/, '').replace(/^\s*[-*+]\s+/, '').trim()
  const newTitle = (raw || '未命名').slice(0, 80)

  let newUid = ''
  try {
    newUid = generateUid()
    await api.post('/api/notes', { uid: newUid, title: newTitle, content: sel })
  } catch (e) {
    pushToast('拆分失败：新笔记创建未成功', 'error')
    void e
    return
  }

  // 第 ② 步：从原笔记移除该段。改编辑器文档 → 走普通保存（自动防抖会接手，
  // 这里立即 flush，让用户马上看到结果而不是等 1.5 s）。
  view.dispatch({ changes: { from, to, insert: '' } })
  try {
    await doSave(true)
    pushToast(`已拆分：新笔记《${newTitle}》已创建`, 'info')
  } catch {
    /*
     * 5.2 明文：第二次失败**不回滚**第一次 —— 回滚会让选中的那段两头都丢。
     *
     * 此时状态是"新笔记已存在、原笔记里的那段没删掉"，必须把两件事都告诉
     * 用户，并**给出新笔记的链接**（5.2 原文要求）。链接不能塞进 Toast：
     * Toast 3–5 s 就消失，而这个信息用户需要点进去处理，故用**常驻提示条**
     * （与本页既有的 `degrade` 同构），由用户显式关闭。
     */
    splitNotice.value = { uid: newUid, title: newTitle }
  }
}

function scheduleSave(): void {
  // 预览态不是编辑上下文：标题与正文都不应触发自动保存。
  // 分屏态**要**保存（编辑区仍在），故只排除 preview。
  if (readOnly.value || mode.value === 'preview') return
  syncPreview()
  scheduleStats()
  dirty.value = true
  // 用 markDirty 而非 setState('dirty')：后者会把 deferred 打回 dirty，
  // 黄条随之消失（4.12 可见判据是 deferred/error），用户每敲一个字就看到
  // 告警闪一下又没了。手动 4 判据要求离线期间黄条**常驻**。
  markDirty()
  if (autoPaused) {
    //
    // 5.17.2 的"停止自动保存定时器"停的是**发请求**，不是停止落盘。
    //
    //    5.17.4 的写入时机是"与 1.5 s 防抖同一拍"，而防抖在暂停期间照样在跑
    //    （用户还在输入）。若这里直接 return，快照与草稿就冻结在**进入暂缓那一刻**：
    //    5.17.0 承诺的"服务不可用期间继续编辑 RPO = 0（关闭页面也不丢）"随之落空，
    //    用户关页面后恢复出来的，正是进入暂缓前保存过的那份 —— 于是一口咬定
    //    "恢复功能没生效"，而真正的原因是后续输入根本没进草稿。
    outbox.updateContent(uid.value, title.value, currentText())
    return
  }
  armTimer()
}

/** 4.4.2.4：进入暂缓 / 错误 / 冲突态时停止自动保存定时器。 */
function applyAutoPause(s: SyncStatus): void {
  const shouldPause = s.state === 'deferred' || s.state === 'error' || s.state === 'conflict'
  if (shouldPause) {
    autoPaused = true
    if (timer !== null) {
      clearTimeout(timer)
      timer = null
    }
    return
  }
  if (autoPaused) {
    autoPaused = false
    // 恢复后若仍有未落库改动，立即补一次——否则要等用户再敲一个字才保存。
    if (dirty.value && timer === null) armTimer()
  }
}

/**
 * metadata 的**唯一本地真源**。
 *
 * 属性面板改的是 metadata，而 metadata 走 `PUT /api/notes/:uid`（带乐观锁、
 * 与正文同一个 version）。若面板自己去发 PUT，就会与编辑器的自动保存争用同一
 * 个 version —— "两个请求都拿同一个 version 提交" 的必然结果是后者 409。
 * 故面板只把新的 metadata 上抛到这里，由既有保存链路统一提交。
 *
 * 【第六十七轮 · 声明位置上移】原声明在属性面板那一节（约 +3600 行）。移到
 * 这里是**功能性的**：`adoptBaseline()` / `currentMetaKey()` 要读它，而
 * `subscribe()` **订阅即回调**（`connection.ts` 里 `listeners.add(l); l(cur)`），
 * 那句回调在 setup 期间就会同步执行一次 —— 声明留在后面，第一次广播就会踩
 * `<script setup>` 的 TDZ，整个编辑页白屏。本文件已因同类问题栽过一次
 * （见 setup 声明顺序相关的说明）。
 */
const metadataObj = ref<Record<string, unknown>>({})

/** 最近一次**提交给服务端**的内容（用于推进本地基准）。 */
let lastSubmitted: { content: string; title: string; meta: string } | null = null

/**
 * 采用服务端已确认的基准。
 *
 * 探活恢复后的 flush 是**连接层**驱动的（save.flush），它成功后会更新
 * outbox 的 confirmedVersion 并出队，但编辑器的 baseVersion 并不知情——
 * 于是下一次自动保存仍拿旧 version 提交 → 409 → 弹出「内容已在其它设备编辑」。
 * 这就是"单机独自编辑却报冲突"的成因：不是真有别人改，而是本地基准没跟上。
 * 因此每次状态广播都要尝试同步一次。
 */
function adoptBaseline(): void {
  if (outbox.get(uid.value)) return // 仍有待落库项，基准尚未确认
  const v = outbox.confirmedVersion(uid.value)
  if (v == null || !lastSubmitted) return
  baseVersion.value = v
  baseContent.value = lastSubmitted.content
  baseTitle.value = lastSubmitted.title
  /*
   * 已确认落库：清掉脏标记，避免卸载 / 切模式时又发一次重复 PUT。
   *
   * 【第六十七轮 · 真缺陷】比较必须**带上 metadata**。
   *
   * 原判据只看正文与标题，而属性面板改的恰好是**既不显示在正文、也不显示在
   * 标题**里的那类东西（图标 / 封面 / 别名 / 自定义属性）。于是：
   *
   *   `onMetadata` 把 dirty 置真 → `markDirty()` 广播状态 → 本函数被订阅回调
   *   同步调用 → 正文与标题都没变 ⇒ **dirty 被抹回 false**。
   *
   * 之后 1.5 s 定时器照常触发 `doSave`，而 `doSave` 见到 `dirty === false`
   * 就早退（见那里的注释）——**这一发永远不会发出**。用户看到的就是
   * "图标 / 封面改了，属性面板里显示新值，第二栏与刷新后的页面仍是旧值"，
   * 与正文编辑(能存)形成鲜明对比。
   */
  if (
    currentText() === lastSubmitted.content &&
    title.value === lastSubmitted.title &&
    currentMetaKey() === lastSubmitted.meta
  ) {
    dirty.value = false
  }
}

/**
 * metadata 的**比较键**（稳定序列化）。
 *
 * 为什么不用引用比较：`metadataObj` 每次提交都是新对象（属性面板按不可变方式
 * 构造），引用相等永远为假，脏标记就再也清不掉了。键按 key 排序后用 JSON 串，
 * 既不受键顺序影响，也是"服务端收到的字节"的忠实近似。
 */
function metaKeyOf(m: Record<string, unknown> | null | undefined): string {
  const o = m ?? {}
  const keys = Object.keys(o).sort()
  try {
    return JSON.stringify(keys.map((k) => [k, o[k]]))
  } catch {
    // 循环引用等异常输入：退化成"永远不等"，宁可多发一次 PUT 也不吞改动。
    return String(Date.now())
  }
}

function currentMetaKey(): string {
  return metaKeyOf(metadataObj.value)
}

/**
 * 在途的自动保存（**同一时刻只允许一发**）。
 *
 * 【第二十四轮 · 真实缺陷】"失焦即保存"与"1.5 s 防抖"会在同一拍里**并发**
 * 触发两次 `doSave`（实测相隔 5 ms）：两发都读到同一个 `baseVersion`，第一发
 * 成功后服务端版本已推进，第二发**必然 409** ⇒ 冲突态 ⇒ 队列不清 ⇒ 草稿删不掉
 * ⇒ 下次进入又问"是否恢复草稿"。故这里排队：后来的先等在途那一发，等它把
 * 脏标记清掉再决定是否还需要发第二次。
 */
let savingInFlight: Promise<void> | null = null

/**
 * @param manual true = 用户显式触发（保存按钮 / Ctrl+S）。
 * @param targetUid **要保存到哪一篇**。省略时取"编辑区当前装的那一篇"。
 *
 *   【第二十四轮】这个参数不能省。换篇 / 关闭标签时路由**已经先变**了，
 *   `uid.value`（= `route.params.uid`）此时是新一篇；若不显式传旧 uid，
 *   本次保存会把**旧正文 + 旧基准**发到**新笔记**上 —— 轻则白白推进新笔记
 *   的版本号，重则 409 冲突（用户实测"关个标签就冲突、然后一直问草稿"）。
 *   语义上，保存的目标永远是"编辑区里现在装着的那一篇"。
 *
 * 4.4.2.1：自动保存遇 409 **不弹窗**，只置 conflict 态等用户点击状态栏；
 * 手动保存遇 409 才立即弹 3.1 的冲突弹窗。
 */
async function doSave(manual: boolean, targetUid?: string): Promise<void> {
  if (readOnly.value || !note.value) return
  if (savingInFlight) {
    await savingInFlight.catch(() => undefined)
    /*
     * 在途那一发可能已经把本次改动带走了；内容没再变就不必重复发。
     *
     * 【第六十七轮 · 注意】这道早退**只对"内容类改动"成立**：
     * `dirty` 现在由 `adoptBaseline()` 按 正文 / 标题 / metadata 三者一起判定
     * （见那里的说明），所以"只改了图标"的脏标记不会再被抹掉，第二次保存也
     * 就不会被这里吞掉。
     */
    if (!dirty.value) return
  }
  /*
   * 【第六十七轮 · 真缺陷】`savingInFlight` 原来**永远清不掉**。
   *
   * 旧写法 `savingInFlight = run.finally(() => { if (savingInFlight === run) ... })`
   * 比较的是两个不同的 Promise：`run` 是 `doSaveOnce` 的原始 promise，而
   * `savingInFlight` 是它 `.finally()` 出来的**另一个** promise —— 恒不相等，
   * 于是 `savingInFlight` 一旦被赋值就永远是那个已结算的 promise。
   *
   * 后果不在第一发，而在**之后每一发**：`doSave` 每次都进上面那个分支，
   * `await` 一个早已结算的 promise 后按 `dirty` 决定去留。正文改动时 dirty
   * 还是真的，所以"写字能存"；而属性面板改的 metadata 会被 adoptBaseline
   * 抹掉 dirty（第六十七轮同批修的另一半），于是**第二次以后的所有属性改动
   * 一律发不出去**，且全程不报错、状态栏还会闪一下"未保存"。
   *
   * 修法：闭包里比较**被记住的那个**变量，而不是捕获时那个 promise。
   */
  let tracked: Promise<void>
  tracked = doSaveOnce(manual, targetUid ?? note.value.uid).finally(() => {
    if (savingInFlight === tracked) savingInFlight = null
  })
  savingInFlight = tracked
  await tracked
}

async function doSaveOnce(manual: boolean, target: string): Promise<void> {
  /*
   * 把"这一发要提交的内容"**快照**下来（第五十九轮）。
   *
   * 原实现直接在 await 之后再读 `currentText()` / `title.value`，于是请求在途
   * 期间用户敲的字会被算进"已保存"的比较里 —— 这是 R2 那类"界面说已保存、
   * 内容其实没发出去"的根源。快照之后，下面的判定才有意义：
   * **只有当前内容仍等于快照，才能宣告已保存**。
   */
  /*
   * 快照里**必须带 metadata**（第六十七轮）。与 `adoptBaseline` 同一个理由：
   * 属性面板改的东西不在正文 / 标题里，只比这两项会把"在途期间又改了图标"
   * 判成"已保存"，那段改动就再也不会被补发。
   */
  const sentMeta = { ...(metadataObj.value ?? {}) }
  const sent = { content: currentText(), title: title.value, meta: metaKeyOf(sentMeta) }
  lastSubmitted = sent
  const saved = await save.save(
    {
      uid: target,
      title: sent.title,
      content: sent.content,
      // 4.4.2.5：图标 / 封面 / 别名 / 自定义属性都在 metadata 里，走**同一条**
      // PUT + 乐观锁（触发版本历史与 FTS 重建）。标签与文件夹另走各自的端点，
      // 不在这里（它们不带 version）。
      metadata: metadataObj.value,
      baseVersion: baseVersion.value,
      baseContent: baseContent.value,
      baseTitle: baseTitle.value,
      // 【第六十轮】离线新建（服务端还没有这篇）必须诚实标记：它为假时 PUT 会
      // 撞 404，而 404 属于终态失败，内容会被误判成"笔记已被删除"。
      isNew: notYetCreated.value,
    },
    { manual },
  )
  const it = outbox.get(target)
  // 【第十七轮】两个条件都要成立：`save.save()` 返回 true 表示这一发被服务端
  // 确认，队列里该 uid 的快照已出队表示没有更新的输入在等。旧实现丢掉了返回值、
  // 只看后者这个间接信号 —— 出队语义一旦变化就可能"虚报已保存"。
  if (saved && !it) {
    /*
     * 服务端已确认这一发。**第二栏要立刻知道**（第六十七轮）。
     *
     * 图标 / 封面 / 别名都不在正文里，而第二栏的卡片是 `NoteListItem` 的独立
     * 快照（`icon` / `cover` 由后端从 metadata 里抽出来），不会因为编辑器里
     * 的对象变了就跟着变。只靠"整页刷新"才更新，用户看到的就是"改了图标，
     * 列表里还是旧的"。
     *
     * 广播的是**这一发提交的** metadata 快照（`sentMeta`）而不是当前值：
     * 请求在途期间用户可能又改了别的属性，那些还没落库，广播出去会让列表
     * 显示一份服务端并不存在的状态 —— 与"已保存"文案的判定同一条口径。
     */
    notifyNoteProps({ uid: target, kind: 'meta', metadata: sentMeta })

    // 出队即成功：推进本地基准。
    //
    // version 必须取**服务端响应**确认过的值。原实现用
    // 「note.version + 1」猜测，而 note.version 是加载时的快照、从未被服务端
    // 响应更新过：第二次保存时服务端已是 v3、客户端仍按 v2 提交 → 必然 409 →
    // 用户独自编辑却反复被弹冲突窗。这正是「动不动跳冲突」的根因。
    //
    // 【第二十四轮】**换篇那一拍不推进基准**：此时 `baseVersion` 属于刚离开的
    // 那一篇，而 `adoptBaseline` 读的是 `uid.value`（已是新一篇）—— 拿旧篇的
    // 确认版本去写新篇的基准，下一次保存必然撞乐观锁。换篇后的基准由
    // `load()` 用 GET 的结果整体重设，这里什么都不做才是对的。
    if (target === uid.value) {
      adoptBaseline()
      // 服务端确认落库的时刻（与上面的 2xx 同一拍）。状态栏的"已保存"从此
      // 锚在一次真实的服务端确认上，而不是"请求发出去了"或"本地 state 改了"。
      lastSavedAt.value = Date.now()
      /*
       * 【第五十九轮 · 真丢内容的一处】只有**当前内容仍等于这次提交的内容**
       * 才允许清脏标记。
       *
       * 原实现无条件 `dirty.value = false`，时序是：
       *   敲 A → PUT 在途 → 用户继续敲 B（dirty=true，1.5 s 后再触发一次
       *   doSave）→ A 的 200 返回、把 dirty 置 false → 排队的那次 doSave
       *   见 `!dirty` 直接早退 → **B 从未入队、也从未落草稿**（草稿里还是 A，
       *   且随即被出队删掉）。
       * 用户停手后关标签：outbox 为空 ⇒ beforeunload 不注册 ⇒ B 静默消失，
       * 而界面全程显示"已保存"。
       *
       * 不清脏标记、并立刻补发一次，B 才有机会真正落库。
       */
      if (
        currentText() === sent.content &&
        title.value === sent.title &&
        currentMetaKey() === sent.meta
      ) {
        dirty.value = false
        // 队列里可能还有**别的**笔记待落库，此时不能宣告"已保存"。
        if (outbox.size() === 0) setState('synced')
      } else {
        dirty.value = true
        markDirty()
        if (!autoPaused) armTimer()
      }
    }
    // target !== uid.value（换篇那一拍）：脏标记属于**新一篇**的编辑状态，
    // 不能因为旧篇保存成功就动它。
  }
}

/**
 * 用户点击状态栏的"版本冲突 · 点击解决"（4.4.2.1）。
 *
 * 自动保存路径下冲突载荷被留在 save 模块里，只有这里才把它取出来弹窗 ——
 * 否则正在连续输入的用户会被一个自己没触发的模态框打断。
 */
function openConflict(): void {
  const p = save.pendingConflict()
  if (!p) return
  save.clearPendingConflict()
  conflict.value = p
}

const conflict = ref<save.ConflictPayload | null>(null)

// 5.13 + 5.17.4 草稿恢复：重新打开该笔记时，若草稿 content ≠ 服务端 content，
// **弹一次**提示。
//
// **不比较时间戳**：原写法"草稿时间 > 服务端 updatedAt"依赖客户端时钟不落后于
// 服务端，而时钟漂移、系统时间错误、时区配置错误都会让该条件恒不成立 →
// 恢复提示永不出现 → 草稿静默作废，兜底形同虚设。content 不同本身就是充分条件。
const draftPrompt = ref<{
  content: string
  title: string
  baseVersion: number
  isNew: boolean
} | null>(null)

/*
 * 本次会话**已经问过**（用户已裁决）的草稿。
 *
 * 【第二十四轮】"是否恢复草稿"是一次性决策，不是每次打开都问一遍。此前
 * 恢复失败（409）时队列与草稿都不清，于是**每进一次这篇就弹一次**，用户
 * 无论选"恢复"还是"丢弃"都摆脱不掉 —— 实测的"恶性循环"。裁决过一次就
 * 记下来，本次会话不再打扰（刷新页面会重新问一次，那时用户可以从头再来）。
 */
const draftSettled = new Set<string>()

function checkDraft(): void {
  if (!note.value || readOnly.value) return
  const d = outbox.scanDrafts().find((x) => x.uid === uid.value)
  if (!d) return
  if (d.content === note.value.content) {
    // 内容一致说明上次已成功落库，草稿是残留，清掉。
    outbox.purgeDraft(uid.value)
    return
  }
  if (draftSettled.has(uid.value)) return
  draftPrompt.value = {
    content: d.content,
    title: d.title,
    baseVersion: d.baseVersion,
    isNew: false,
  }
}

/** 22 字符 base64url（16 字节随机）见 state/uid.ts（1.3 / 5.17.3 的唯一实现）。 */
const generateUid = uidGenerate

/** 离线新建草稿的落地：POST 携带原 uid（5.17.3），而非对不存在的 uid 发 PUT。 */
async function createFromDraft(): Promise<void> {
  const body = { uid: uid.value, title: title.value, content: currentText() }
  try {
    const n = await api.post<NoteDTO>('/api/notes', body)
    note.value = n
    // 服务端已确认它存在：此后走普通 PUT + 乐观锁（再发 POST 会被拒 uid 重复）。
    notYetCreated.value = false
    title.value = n.title
    baseVersion.value = n.version
    baseContent.value = n.content
    baseTitle.value = n.title
    outbox.purgeDraft(uid.value)
    dirty.value = false
    setState('synced')
  } catch (e) {
    if (e instanceof ApiRequestError && e.code === ErrorCode.UID_EXISTS) {
      // 方案书 498：客户端重新生成后重试一次。16 字节随机空间下碰撞概率可忽略。
      const nu = generateUid()
      try {
        const n2 = await api.post<NoteDTO>('/api/notes', { ...body, uid: nu })
        outbox.purgeDraft(uid.value)
        notYetCreated.value = false
        note.value = n2
        baseVersion.value = n2.version
        dirty.value = false
        setState('synced')
        await router.replace(`/note/${nu}`)
        return
      } catch {
        /* 落到下方统一报错 */
      }
    }
    loadErr.value = e instanceof ApiRequestError ? `${e.code}` : String(e)
  }
}

/**
 * 这篇**在服务端还不存在**（5.13 / 5.17.3 离线新建：GET 404 + 本地有草稿）。
 *
 * 置 true 后所有保存改走 POST 创建（见 doSaveOnce 的 isNew 传参）。
 *
 * 【第六十轮】此前没有这个标记，编辑器对新 uid 一律发 PUT：服务端如实回 404，
 * 而 404 属"终态 4xx"，于是被判成「笔记已在别处删除 / 内容存不回原处」。笔记
 * **从未被创建过**，界面却写着"已被删除"，用户的第一段输入随即被踢进 orphan
 * 态排队等救援 —— 而这台机器上根本没人删过它。
 */
const notYetCreated = ref(false)

/**
 * GET 404 且本地有草稿 —— 离线新建的恢复入口（5.13 / 5.17.3）。
 * 先把草稿内容装进编辑器，让用户看到自己的东西，再问要不要创建。
 */
function checkOrphanDraft(): void {
  const d = outbox.scanDrafts().find((x) => x.uid === uid.value)
  if (!d) return
  notYetCreated.value = true
  note.value = {
    uid: uid.value,
    title: d.title,
    content: d.content,
    version: 0,
    deletedAt: null,
  }
  title.value = d.title
  baseVersion.value = d.baseVersion
  baseContent.value = ''
  baseTitle.value = ''
  loadErr.value = ''
  contentRef.value = d.content
  draftPrompt.value = {
    content: d.content,
    title: d.title,
    baseVersion: d.baseVersion,
    isNew: true,
  }
}

async function restoreDraft(): Promise<void> {
  const d = draftPrompt.value
  draftPrompt.value = null
  if (!d) return
  // 裁决已作出：本次会话不再就这篇重复提问（见 draftSettled 的说明）。
  draftSettled.add(uid.value)
  //
  // ① 把草稿内容装进编辑器 —— **必须走 setContentText 覆盖预览镜像**。
  //
  //    原实现只写 `if (view) view.dispatch(...)`，而默认视图模式是 preview
  //    （4.4.2.3：打开一篇已存在的笔记，第一诉求是"看"），此时编辑器宿主 div
  //    根本没渲染、`view` 为 null —— 内容既不进编辑区也不进预览副本，用户看到
  //    的就是"点了恢复，正文还是上次保存的"。更糟的是紧随其后的 doSave 会把
  //    **服务端内容**当成本地改动提交：PUT 一成功就出队删草稿，草稿内容被自己
  //    的请求抹掉 —— 5.17.0 原则 3「绝不静默丢弃」的反例。
  setContentText(d.content)
  if (d.title) title.value = d.title
  baseVersion.value = d.baseVersion
  baseContent.value = ''
  baseTitle.value = ''
  dirty.value = true

  if (d.isNew) {
    // 离线新建：本次 load 的 GET 已确认 404（服务端没有这篇），可直接 POST。
    await createFromDraft()
    return
  }
  //
  // ② 恢复是**歧义失败**场景，禁止直接 PUT（5.17.3 第三行明文）。
  //
  //    页面被销毁那一刻的请求到底落库没有、关闭期间有没有别的设备改过，客户端
  //    一概不知。拿草稿里的 baseVersion 直接 PUT，只要期间有写入就是 409 →
  //    弹窗 → 队列不清 → 草稿留着 → 下次打开又提示恢复，用户被钉在循环里。
  //    正确顺序：先入队落草稿，再由 flush 做 GET + 三方比较，按三行表处置。
  // 【第六十七轮】快照补齐 `meta`：漏了它，恢复草稿后的第一次属性改动会被
  // `adoptBaseline` 判成"没变过"而清掉脏标记（见那里的说明）。
  lastSubmitted = { content: d.content, title: title.value, meta: currentMetaKey() }
  await save.save(
    {
      uid: uid.value,
      title: title.value,
      content: d.content,
      baseVersion: d.baseVersion,
      baseContent: '',
      baseTitle: '',
      isNew: false,
      fromDraft: true,
    },
    { enqueueOnly: true },
  )
  const ok = await save.flush()
  //
  // flush 平时由连接层的探活循环驱动，成功后由 tick 广播 synced 并顺带让编辑器
  // 跟进基准；这里是我们**主动**调用的，没有那次广播。不同步基准，下一次自动
  // 保存就会拿响应前的旧 version 撞 409 —— 又是"我一个人编辑却说被别的设备改过"。
  adoptBaseline()
  if (ok && outbox.size() === 0) setState('synced')
}

function discardDraft(): void {
  // 清草稿要连**其它标签页**写的键一起清（scanDrafts 看的是并集）：只删自己这份，
  // 旧草稿会在下次进入笔记时浮出来，表现为"丢弃了却还问"。
  save.settleConflict(uid.value)
  draftPrompt.value = null
  // 裁决已作出：本次会话不再就这篇重复提问（见 draftSettled 的说明）。
  draftSettled.add(uid.value)
  // 丢弃后本地不再有未落库改动：撤销脏标记与定时器，防止 1.5 s 后又把内容存回草稿。
  dirty.value = false
  if (timer !== null) {
    clearTimeout(timer)
    timer = null
  }
  lastSubmitted = null
  // 悬空的冲突态必须一起清：载荷已不在，状态栏却仍显示"版本冲突 · 点击解决"，
  // 点了还没有反应（用户实测）。仅当没有别的笔记待落库时才宣告已保存。
  if (status.value.state === 'conflict' && outbox.size() === 0) setState('synced')
}

async function onConflictAction(action: 'mine' | 'copy' | 'theirs'): Promise<void> {
  const p = conflict.value
  conflict.value = null
  if (!p) return
  if (action === 'mine') {
    // 以 server.version 为基线重试一次 PUT（仍冲突则再次弹窗）。
    // 这条路**不能**清队列：内容还要靠队列里那份快照发出去。
    baseVersion.value = p.serverVersion
    await doSave(true)
    return
  }
  /*
   * 【第十七轮 · 数据安全】"放弃我的修改"不再是无痕的永久丢失。
   *
   * 版本历史只记录**已成功落库过的旧内容**（`recordVersion` 在每次改动前插入
   * 旧正文），而冲突里"我的"这一侧从未 PUT 成功过 ⇒ 它既不在版本历史、也不在
   * 服务端。原实现直接 `settleConflict`（清队列 + 删草稿）+ 采用服务端内容，
   * 这段输入连一份副本都不剩，是彻底的、不可恢复的丢失 —— `ConflictDialog`
   * 顶部注释第 4–6 行自己点明了这个风险，却只靠"用户可以选择另存副本"来兜，
   * 一旦选了"放弃"就等于放弃兜底。
   *
   * 行业口径（Google Docs 版本历史 / Notion 页面历史 / VS Code 冲突编辑器）
   * 是任何被丢弃的分支都可追溯。故清草稿之前先把本地内容建一篇副本笔记；
   * 副本没建出来就**不允许丢弃**（保住队列与草稿、把弹窗还回去让用户改选），
   * 绝不做"点了没反应还把内容删了"的事。
   */
  if (action === 'theirs') {
    try {
      await api.post('/api/notes', {
        title: `${p.localTitle || p.title}（冲突前本地副本）`,
        content: p.localContent,
      })
      pushToast('已把放弃的本地内容另存为一篇副本笔记，可在全部笔记中找到', 'info')
    } catch {
      pushToast('无法创建本地副本，已取消「放弃我的修改」，请改选其它出口', 'error')
      conflict.value = p
      return
    }
  }
  //
  // 另存为副本 / 放弃我的修改：本地内容已另有归宿，**必须**清掉队列快照与草稿。
  // 不清则 flush 会继续拿旧基准撞乐观锁、反复弹窗，草稿也会让下次进入笔记时
  // 再问"是否恢复"（用户实测的死循环）。
  save.settleConflict(uid.value)
  //
  // 采用服务端内容必须走 **setContentText**，不能只 `if (view) view.dispatch(...)`：
  // 默认视图模式是 preview（4.4.2.3），此时 view 为 null，docText 与 contentRef
  // 仍留着"我输掉的那个版本"。于是下一次自动保存会把它 PUT 回服务端 ——
  // **静默覆盖别人的改动**（1.0 红线），并且草稿被重新写出来、提示再次出现。
  setContentText(p.serverContent)
  if (p.serverTitle) title.value = p.serverTitle
  baseVersion.value = p.serverVersion
  baseContent.value = p.serverContent
  baseTitle.value = p.serverTitle
  if (note.value) {
    // 状态栏的版本号也要跟上，否则用户看到的是裁决前的旧版本。
    // （版本号只在状态栏显示一处，标题栏那个重复的已去掉。）
    note.value = {
      ...note.value,
      version: p.serverVersion,
      title: p.serverTitle,
      content: p.serverContent,
    }
  }
  // 已采用服务端内容：本地不再有未落库改动。清脏标记并撤销可能已 armed 的定时器
  // （setContentText 的 dispatch 会经 scheduleSave 把 dirty 置真），否则 1.5 s 后会
  // 拿着旧内容再发一次保存。
  dirty.value = false
  if (timer !== null) {
    clearTimeout(timer)
    timer = null
  }
  lastSubmitted = { content: p.serverContent, title: p.serverTitle, meta: currentMetaKey() }
  setState('synced')
}

/**
 * 冲突弹窗被关闭但未裁决（`Esc`，4.12）。
 *
 * 载荷必须还回 `pending`：`openConflict` 取出时已清空，直接关掉弹窗会让状态栏的
 * "版本冲突 · 点击解决"变成点了没反应，冲突再也无法裁决。
 */
function onConflictDismiss(): void {
  const p = conflict.value
  conflict.value = null
  if (p && outbox.get(uid.value)) save.restorePendingConflict(p)
}

/**
 * 5.17.0：预览区任务 checkbox 勾选 —— 阅读模式"不保存"的**唯一例外**。
 *
 * 勾选即改正文并走普通 PUT（进 outbox）。漏掉它，阅读模式下勾待办会静默丢失。
 * 行号来自 lines.ts 打的 `data-line`（1-based，与后端 taskService 同口径），
 * 由 NotePreview 的 `closest('[data-line]')` 取出后经 `toggle-task` 事件送来。
 */
function onToggleTask(line: number): void {
  if (readOnly.value) return
  const cur = currentText()
  const next = toggleTaskLine(cur, line)
  // 点到的不是任务行（或行号越界）：不变更即不保存，不发无意义的请求。
  if (next === cur) return
  setContentText(next)
  dirty.value = true
  void doSave(false)
}

/** 4.4.2.1 收藏 / 置顶开关。失败要显式提示——点了没反应等于没做。 */
async function toggleFlag(kind: 'pin' | 'favorite'): Promise<void> {
  if (!note.value || readOnly.value) return
  const want = kind === 'pin' ? !isPinned.value : !isFavorite.value
  try {
    const n = await api.put<NoteDTO>(
      `/api/notes/${uid.value}/${kind === 'pin' ? 'pin' : 'favorite'}`,
      { value: want },
    )
    isPinned.value = !!n.isPinned
    isFavorite.value = !!n.isFavorite
  } catch (e) {
    pushToast(
      `设置${kind === 'pin' ? '置顶' : '收藏'}失败：${e instanceof ApiRequestError ? e.code : String(e)}`,
      'error',
      () => void toggleFlag(kind),
    )
  }
}

/** 销毁前先把内容存进 docText，避免切回编辑时正文丢失。 */
function destroyEditor(): void {
  if (!view) return
  docText = view.state.doc.toString()
  contentRef.value = docText
  cancelHeightWarmUp()
  // 先摘监听再销毁：scrollDOM 随实例一起销毁，留着监听只是挂着已失效的节点。
  detachOutlineTracking()
  view.scrollDOM.removeEventListener('scroll', onEditorScrollPin)
  if (pinRaf !== 0) {
    window.cancelAnimationFrame(pinRaf)
    pinRaf = 0
  }
  // 键位变更订阅随编辑器一起销毁（避免重复订阅与闭包泄漏）。
  if (stopBindingsWatch) {
    stopBindingsWatch()
    stopBindingsWatch = null
  }
  view.destroy()
  view = null
  viewSeq.value++
}

// ── 5.13 编辑器增强（第 15 章审查补录 · M3.3） ──────────────────────────
//
// 三项此前**无子阶段认领**、且只有装上编辑器才可能存在的能力，随本批落地：
//
//   1. **笔记内查找 / 替换**（`Ctrl+F` / `Ctrl+H`）：`@codemirror/search` 已随
//      `cmSearch()` 挂上，缺的只是**触发入口** —— 没有键位就等于没实现；
//   2. **专注模式**（`Alt+Z`）：CSS 状态切换，隐藏工具栏与状态栏；
//   3. **打字机模式**（`Alt+Z` 之外的独立开关）：`preferences` 持久化，见下方。
//
// 多光标是 CM6 **原生**能力（`Alt+Click`），无需代码，故此处不留实现。

const focusMode = ref(false)
const typewriterOn = ref(false)
/** 打字机模式的装载位：便于按 5.13.2「关闭时完全卸载」做 reconfigure。 */
const typewriterCompartment = new Compartment()
/** 第六十三轮：显示行号 / 拼写检查的装载位（设置页改完即时 reconfigure）。 */
const lineNumbersCompartment = new Compartment()
const spellcheckCompartment = new Compartment()

/**
 * 5.13.1 四个编辑器内动作（findInNote / replaceInNote / focusMode / typewriter）的装载位。
 *
 * 【审查修正 M4】这四项原为**硬编码**的 `Mod-f` / `Mod-h` / `Alt-z` / `Alt-Shift-z`，
 * 与 `preferences.keybindings` 完全脱节：用户在设置页改了键位，编辑器内仍是旧键。
 * 用 Compartment 装载后，改键位即时生效，不必重开笔记。
 */
const keybindingsCompartment = new Compartment()

/**
 * 四个编辑器内动作 → CM6 KeyBinding 数组，**每次都重读**当前生效的键位。
 *
 * 键位串（如 `Ctrl+F`）由 `comboToCM6` 转成 CM6 格式（如 `Mod-f`）；
 * 解析失败时回落 `DEFAULT_BINDINGS` 的默认值 —— **绝不绑空串**：
 * CM6 会把空 key 当成"匹配任意键"，后果比不绑严重得多。
 */
function editorActionKeymap(): KeyBinding[] {
  const bind = (
    action: 'findInNote' | 'replaceInNote' | 'focusMode' | 'typewriter',
    fallback: string,
    run: KeyBinding['run'],
  ): KeyBinding => {
    // 自定义值解析不出时回落默认：宁可用默认键，也不绑一个非法键。
    const key = comboToCM6(bindingFor(action)) ?? comboToCM6(fallback) ?? fallback
    return { key, run } as KeyBinding
  }
  return [
    // 【CM6 6.x 无独立替换面板】`SearchPanel` 在非只读状态下始终渲染替换行
    // （replace 输入框 + replace / replace all 两个按钮），`openSearchPanel` 打开的
    // 就是这一个面板 —— 两个快捷键的差别只在**焦点落在哪个输入框**。
    bind('findInNote', DEFAULT_BINDINGS.findInNote, (v) => {
      openSearchPanel(v)
      return true
    }),
    bind('replaceInNote', DEFAULT_BINDINGS.replaceInNote, (v) => {
      openSearchPanel(v)
      focusReplaceField(v)
      return true
    }),
    // focusMode = Alt+Z（`F11` 是浏览器保留键，JS 不可拦截）。
    bind('focusMode', DEFAULT_BINDINGS.focusMode, () => {
      toggleFocusMode()
      return true
    }),
    // 打字机模式（5.13.2）。设置页的图形化开关调用同一个 `toggleTypewriter`。
    bind('typewriter', DEFAULT_BINDINGS.typewriter, () => {
      toggleTypewriter()
      return true
    }),
  ]
}

/** 键位变更订阅的取消函数（编辑器销毁时一并退订）。 */
let stopBindingsWatch: (() => void) | null = null

/** 选区浮层（5.13 快捷操作菜单 / 4.4.3.1 编辑器选区右键菜单）的状态。 */
const selRect = ref<{ top: number; left: number; bottom: number } | null>(null)
/** 选区矩形的 rAF 句柄与"上次已测量的选区"，用于合并与早退（见 syncSelectionRect）。 */
let selRaf = 0
let lastSelKey = '' 
const hasSelection = ref(false)
/** 右键触发：即便选区未变化也要显示浮层。 */
const selForced = ref(false)

function toggleFocusMode(): void {
  focusMode.value = !focusMode.value
}

/*
 * ──【M3 第 6 批】命令总线的**编辑器级**分支 ────────────────────────────
 *
 * 4.4.3.2 要求的四个可搜索动作（显示大纲 / 显示出链 / 显示反向链接 / 显示思维
 * 导图）是信息面板的**键盘可达路径**：面板本体只有"鼠标悬停停靠条"与"点停靠
 * 条"两条入口，键盘与读屏用户到不了大纲、出链、反链、导图这四项已实现的能力。
 *
 * 面板的**开合状态**在编辑器里（`panel`），标签页选中态在 `InfoPanel` 内部
 * （`tab`）—— 故这里持有一个 `infoTab` 传下去，命令只改这两个值，不去碰
 * InfoPanel 的内部状态。这是 prop 下传而不是"命令面板直接改组件"，
 * 方向是对的：面板状态的所有者仍是编辑器。
 */
const infoTab = ref<'outline' | 'outgoing' | 'backlinks' | 'mindmap'>('outline')

/*
 * 4.3.3：移动端底部工具栏的 6 个常用按钮。
 *
 * 取 6 个而不是 12 个：4.3.3 明写"5～6 个常用格式按钮，其余进'更多'底部抽屉"，
 * 而 56px 高的底部条里塞 12 个按钮会让每个只有 32px 宽 —— 低于 4.5 的
 * 48px 触摸目标下限。选哪 6 个按"写一段笔记的实际频率"：加粗 / 斜体 / 高亮 /
 * 无序列表 / 任务列表 / 链接。
 */
const MOBILE_TOOLS: { name: CommandName; label: string; icon: unknown }[] = [
  { name: 'bold', label: '加粗', icon: Bold },
  { name: 'italic', label: '斜体', icon: Italic },
  { name: 'highlight', label: '高亮', icon: Highlighter },
  { name: 'bullet', label: '无序列表', icon: List },
  { name: 'task', label: '任务列表', icon: ListChecks },
  { name: 'link', label: '链接', icon: LinkIcon },
]

/**
 * 底部第二行图标条：其余格式命令 + 移动端被省略的状态栏信息。
 *
 * 【第五十三轮】从"文字按钮"改成**图标** —— 它现在是一条 48px 高的横向滚动条，
 * 一行里要塞下十几个动作，文字标签无论怎么排都会溢出；图标 + `aria-label`
 * + `title` 是移动端工具条的标准做法（iA Writer / Obsidian Mobile / 语雀）。
 */
const MOBILE_MORE: {
  name: SheetToolName
  label: string
  icon: unknown
}[] = [
  { name: 'strike', label: '删除线', icon: Strikethrough },
  { name: 'quote', label: '引用', icon: Quote },
  { name: 'inlineCode', label: '行内代码', icon: Code },
  { name: 'codeBlock', label: '代码块', icon: SquareCode },
  { name: 'ordered', label: '有序列表', icon: ListOrdered },
  { name: 'heading1', label: '一级标题', icon: Heading1 },
  { name: 'heading2', label: '二级标题', icon: Heading2 },
  { name: 'heading3', label: '三级标题', icon: Heading3 },
  { name: 'heading4', label: '四级标题', icon: Heading4 },
  /*
   * 【第六十轮】补回「图片」；【第二十五轮】改成真正唤起文件选择器。
   *
   * 桌面端这一项在下拉形的 MORE_BUTTONS 里，而移动/平板的第二行图标条
   * （MOBILE_MORE）是从桌面那 14 项里挑的，**漏了它** —— 于是导出资源单选
   * 之类的抽屉全都还在，唯独"插入图片"在触屏上彻底没按钮。这是"编辑能力按
   * 终端设备缺失"，不是"少个快捷方式"：手机拍的图插不进笔记。
   *
   * 位置：排在模板类之前、正文字这一类之后 —— 图片要唤起文件选择器，属于
   * "打断式"动作，不宜夹在纯文本命令中间（放在最后一组之前即可）。
   */
  { name: 'pickImage', label: '插入图片', icon: ImageIcon },
  // 【第二十五轮】触屏同样要有附件入口：手机拍的 PDF / 文本不能只靠桌面下拉。
  { name: 'pickAttachment', label: '插入附件', icon: Paperclip },
  { name: 'image', label: '网络图片', icon: Link2 },
  { name: 'table', label: '表格', icon: TableIcon },
  /*
   * 5.13「表格内编辑增强」：命令面板提供「新增列 / 删除行」。
   *
   * 标签取自 `tableEdit.ts` 的 `tableCommands`，**不在本表再抄一份** ——
   * 抄一份就是两处真源，改一处漏一处（第六轮实机测试踩过同一类坑：三处各抄
   * 一份样式块，改聚焦反馈时只改了 LoginView，设置密码页就没有蓝框）。
   */
  ...tableCommands.map((c) => ({
    name: c.name,
    label: c.label,
    // 新增列 / 删除行：用"列/行"的图示而不是都塞一张表格图，否则第二行
    // 出现两个一模一样的图标、只有 title 不同（读屏能区分，眼睛不能）。
    icon: c.name === 'tableAddColumn' ? Columns3 : Rows3,
  })),
  { name: 'copyAll', label: '复制全文', icon: Copy },
]

/*
 * 4.3.3：预览模式的底部工具栏**换成四个按钮** —— 沉浸阅读 / 复制全文 / 导出 PDF /
 * 大纲与链接。
 *
 * 为什么不能沿用编辑态那 6 个格式按钮：预览态下编辑器实例是销毁的
 * （`view === null`），`runCommand` 无处可施，`toolbarDisabled` 恒真 ——
 * 六个按钮全部灰掉，整条工具栏变成一排废按钮。4.3.3 明文写了这一条换法。
 *
 * 出口用 `onMoreSelect('pdf')` 而不是自己再实现一份导出：`Ctrl+P` 已被命令
 * 面板占用（4.7 的连带后果），导出 PDF 的入口本就挂在"更多"菜单里，
 * 复用同一条路径才能保住"菜单等价入口"这一条（4.13）。
 *
 * 【第五十九轮】删掉了最左的「编辑」（原第一位，`Pencil` 图标）—— 用户原话：
 * "顶部有个编辑预览切换，底下的一栏最左边的编辑模式图标可以删除，看看是不是
 * 多余了"。核实**确实多余**：标题栏的 `.flag-mode` 在 <840 一直可见（本文件
 * 5398 起），同一个动作在同一屏上摆两遍，且底栏那个还占着"最左"这个最显眼的
 * 位置。删掉后底栏从 5 个按钮变 4 个，每个按钮更宽（56px 高的一行里 4×48 比
 * 5×48 松快），也没有第二个入口与标题栏抢注意力。
 */
const MOBILE_PREVIEW: {
  key: 'immerse' | 'copyAll' | 'pdf' | 'info'
  label: string
  icon: unknown
}[] = [
  /*
   * 【第五十二轮】沉浸阅读入口（删除「编辑」后移到最左）。
   *
   * 位置调整过一次（原第二位）：它现在是"阅读这件事的延伸"（看得更干净），
   * 与"复制全文 / 导出"这种"带走内容"的动作不同族，放在最左与「正文优先」
   * 的阅读心智一致。
   *
   * 图标用 `Maximize2`（对角双箭头）—— 全屏语汇在移动端是行业共识
   * （Safari / Chrome / 各家阅读器一致），比"眼睛"更能表达"把界面收起来"。
   * 退出用右上角常驻的 `Minimize2` 悬浮钮（成对的图标，见 `.ed-exit`）。
   */
  { key: 'immerse', label: '沉浸阅读', icon: Maximize2 },
  { key: 'copyAll', label: '复制全文', icon: Copy },
  { key: 'pdf', label: '导出 PDF', icon: FileDown },
  /*
   * 【第五十三轮】信息面板入口从 `⋯` 挪到这里。
   *
   * 原先预览态的 `⋯` 打开的是底部抽屉（12 个文字按钮网格），而预览态其实
   * 只有"大纲 / 出链 / 反链 / 导图"这一件事需要抽屉。`⋯` 改为"展开第二行"之后
   * （只在编辑态有意义），预览态就必须给一个**直给的图标**，否则
   * 4.13 的"菜单等价入口"在预览态断了（边缘滑动不是键盘/读屏可达的路径）。
   */
  { key: 'info', label: '大纲与链接', icon: ListTree },
]

function onPreviewTool(key: 'immerse' | 'copyAll' | 'pdf' | 'info'): void {
  if (key === 'immerse') {
    toggleImmersive()
    return
  }
  if (key === 'copyAll') {
    void onCopyBody()
    return
  }
  if (key === 'info') {
    togglePanelOf('info')
    return
  }
  onMoreSelect('pdf')
}

/**
 * 【第五十三轮】底栏第二行（"更多格式"图标条）是否展开。
 *
 * 它不是抽屉：展开只把正文往上推 48px，不盖住任何字。换笔记 / 切模式 / 打开
 * 信息抽屉时都要收起来 —— 留着一个"半展开的工具栏"跨笔记存在，用户下次进来
 * 会以为那是默认形态。
 *
 * 名字不能叫 `moreOpen`：标题栏右侧的 `⋯` 菜单已经占了那个名字（本文件 3704 行），
 * 重名会被 babel 判 `Identifier has already been declared`，整份 SFC 编译失败。
 */
const moreStripOpen = ref(false)

/** 第二行里的「专注写作」：先收起第二行再进沉浸，否则工具条跟着被收进 `display:none`。 */
function onStripImmersive(): void {
  moreStripOpen.value = false
  toggleImmersive()
}

function onSheetTool(c: { name: SheetToolName }): void {
  if (c.name === 'copyAll') {
    void onCopyBody()
    return
  }
  // 5.13「表格内编辑增强」：新增列 / 删除行走表格专用分发。
  if (c.name === 'tableAddColumn' || c.name === 'tableRemoveRow') {
    onTableCommand(c.name)
    return
  }
  onTool(c.name)
}

/**
 * 4.3.6：双击编辑器切换编辑 / 预览。
 *
 * 只在**移动端**（< 840px）接：桌面上双击是"选中一个词"的通用操作，抢掉它
 * 会让编辑体验明显倒退。判定用 `matchMedia` 与 CSS 断点取同一个数值（4.14）。
 */
let unbindDoubleTap: (() => void) | null = null
function attachDoubleTap(): void {
  unbindDoubleTap?.()
  unbindDoubleTap = null
  /*
   * 【第二十一轮 · 真实缺陷】宿主必须挑**两种模式下都存在**的那个容器。
   *
   * 原先挑的是 `.cm-host` 或 `.np-body`，而这两个元素是**互斥渲染**的
   * （编辑 / 预览各一个）。冷启动直接进预览时 `.cm-host` 不存在，函数当场
   * `return`、什么也没挂上；而重新挂载的时机是 `watch(mode)` —— 也就是
   * "切模式"才会触发。于是**双击这个手势在首次进入时就永久失效**：用户双击
   * 没反应，而代码里看不出任何异常（既不报错也不缺绑定）。
   *
   * `.body-main` 是包住这两种形态的**常驻**正文列，挂它一次就覆盖全场景。
   */
  const host =
    document.querySelector<HTMLElement>('.body-main') ??
    document.querySelector<HTMLElement>('.cm-host') ??
    document.querySelector<HTMLElement>('.np-body')
  if (!host) return
  // 与 CSS 断点同口径、用 min-width（4.2 / 4.14）：桌面档不接。
  if (window.matchMedia?.('(min-width: 840px)').matches) return
  unbindDoubleTap = onDoubleTap(host, () => {
    setMode(mode.value === 'preview' ? 'edit' : 'preview')
  })
}

function onEditorCommand(e: Event): void {
  const d = (e as CustomEvent<{ id?: string; tab?: string }>).detail
  if (!d?.id) return
  switch (d.id) {
    case 'editor.preview':
      setMode(mode.value === 'preview' ? 'edit' : 'preview')
      return
    case 'editor.focus':
      toggleFocusMode()
      return
    case 'editor.typewriter':
      toggleTypewriter()
      return
    case 'editor.exportPdf':
      // 4.7：`Ctrl+P` 被命令面板占用后，导出 PDF 的唯一键盘路径就是这里。
      void onMoreSelect('pdf')
      return
    case 'editor.tableAddColumn':
      onTableCommand('tableAddColumn')
      return
    case 'editor.tableRemoveRow':
      onTableCommand('tableRemoveRow')
      return
    case 'info': {
      const t = d.tab
      if (t === 'outline' || t === 'outgoing' || t === 'backlinks' || t === 'mindmap') {
        infoTab.value = t
      }
      /*
       * 桌面档 → 右侧面板（4.4.3.2）；移动端 → 底部抽屉（4.3.5）。
       *
       * 【第五十四轮】二者现在是**同一个状态（`panel`）、两个容器**，故不再在
       * 这里分流 —— 容器由 CSS 断点决定（≤840 底部抽屉 / ≥841 右侧停靠），
       * 调用方只需要说"我要看信息面板"。第五十三轮之前两处各写一份入口，
       * 结果就是"从 ⋯ 菜单打开的那个没有关闭按钮"（用户报的第 4 条后半段）。
       */
      if (panel.value !== 'info') togglePanelOf('info')
      return
    }
  }
}

/**
 * 4.3.5：右边缘滑动 → 打开信息面板（由 AppShell 转发）。
 *
 * 【第五十四轮】不再写 `sheet`：移动端抽屉与桌面停靠面板是**同一个 `panel`
 * 状态**，容器由 CSS 断点选。命令语义是"打开"而不是"切换"（边缘滑动的用户
 * 意图永远是"我要看"，不是"关掉它"），故已开就什么都不做。
 */
function onRightDrawer(): void {
  if (panel.value !== 'info') togglePanelOf('info')
}

/*
 * 4.3.4 沉浸阅读 / 沉浸写作：**显式开关**，退出只走一个明确的按钮。
 *
 * ── 【第五十二轮】删掉"闲置几秒自动隐藏"（那枚 3 秒计时器让底栏在用户想点的
 *    时候恰好不在），改成一个显式开关。用户当场认可"不再自己藏"，但次日报出新问题。
 *
 * ── 【第五十三轮 · 用户实测后第二次返工】────────────────────────────
 *
 * 用户原话："手机端沉浸模式毫无意义，无论是预览笔记还是编辑笔记，都要手滑滚动，
 * 手一滑动就退出，因此等于没有。看看行业标准如何做的，当前的逻辑肯定不行，比如
 * 预览模式下沉浸模式可以手滑动，然后要退出可以按个退出按钮。"
 *
 * 第五十二轮把"点正文"当成退出方式，看着顺手，**实际是这一版最大的错误**：
 *
 *   ① 手机上的滚动就是"手指按下 → 移动 → 抬起"，`pointerdown` 在**手指落下的
 *      第一帧**就触发 —— 用户不是"读完一段点了一下"，而是**每次想把页面往上推
 *      都先退出了沉浸**。这条交互在触屏上根本不可能成立，只有鼠标才成立。
 *   ② 而"点屏幕呼出 / 隐藏 chrome"（iBooks / Kindle / 微信读书）之所以可行，
 *      是因为它**只在预览态**：阅读时点击没有别的含义。编辑态点击 = 放光标，
 *      抢掉它会直接毁掉输入。
 *
 * 所以这一版把两件事分开，各按各的行业口径做：
 *
 *   · **预览沉浸 = 阅读器的"全屏阅读"**。正文可以自由滚动（滚动不再退出），
 *     退出靠右上角一枚常驻的悬浮「退出」钮（`Minimize2`，与入口的 `Maximize2`
 *     成对）。为什么不做"点屏幕才浮出控件"：那需要一个"几秒后自动隐藏"的计时器，
 *     而自动隐藏正是第五十二轮被否掉的那件事。常驻一枚 36px 的钮在右上角，
 *     代价是盖住两行字的右端，换来的是"随时知道怎么出去"。
 *
 *   · **编辑沉浸 = 专注写作（focus writing）**。手机上没有键盘附件栏，隐藏格式
 *     工具条等于"能进不能干"（想加粗时没有任何入口）。故编辑沉浸只收
 *     "标题栏 + 状态行"，**保留底部格式工具条**，正文多出 76px。行业口径一致：
 *     iA Writer / Ulysses / Bear 的 focus mode 都是收导航与标题、留工具条；
 *     没有一家给手机编辑器做"无工具条全屏"。
 *
 *   · 两种沉浸都保留 `Esc`（外接键盘）与"切模式 / 换笔记自动退出"（沉浸态没有
 *     标题栏，留着状态会让用户卡在一个没有出口的界面里）。
 *
 * 桌面端不用它：桌面档的"隐藏 UI"是 5.13 的 `focusMode`（专注模式）。
 */
const immersive = ref(false)

function toggleImmersive(): void {
  immersive.value = !immersive.value
  if (immersive.value) {
    // 编辑态进沉浸：先收键盘。否则"全屏"只剩下半屏，且键盘会把底栏顶出视口。
    if (mode.value !== 'preview') (document.activeElement as HTMLElement | null)?.blur()
    /*
     * 【第五十三轮】**不再弹 toast**。
     *
     * 第五十二轮那句"点屏幕任意处退出"既是错的（正文点击已不再是出口），也会
     * 盖住专注写作态底部的格式工具条 —— 实测截图里 toast 正压在工具条上，
     * 用户"刚进全屏就被一块黑条挡住按钮"。
     *
     * 现在不需要它：右上角常驻一枚写着「退出」的钮，出口是**看得见**的，
     * 不需要再用一句话解释。少一个动效，也少一次遮挡。
     */
  }
}

/** `Esc` 退出沉浸（外接键盘 / 桌面浏览器缩放测试时唯一的键盘出口）。 */
function onImmersiveKey(e: KeyboardEvent): void {
  if (e.key !== 'Escape') return
  /*
   * 【第十轮 · 下拉框键盘可达性】最上层锚定浮层优先消费 Esc。
   *
   * 本监听挂在 window 的 **capture** 阶段（见下方 addEventListener 第三个
   * 参数），比 PanelPopover 的 window 冒泡监听更早；若这里照旧直接
   * stopPropagation，属性面板里打开的下拉 / 候选 / 菜单按 Esc 会变成
   * 「整块面板消失、浮层还挂在屏幕上、焦点丢失」。WAI-ARIA menu / listbox
   * 的惯例是逐层关闭：先收最上面那层，第二次 Esc 才收面板。
   *
   * `.pop` 是 PanelPopover 唯一且 Teleport 到 body 的根类名（v-if="open"），
   * 存在即代表有一层浮层正压在面板之上。
   */
  if (document.querySelector('.pop')) return
  if (immersive.value) {
    immersive.value = false
    e.stopPropagation()
    return
  }
  /*
   * 【第五十四轮】`Esc` 也是移动端抽屉的第三个出口（遮罩点击 / 下滑之外的
   * 键盘路径）。顺序放在沉浸之后：沉浸态下屏幕上根本没有抽屉，两者不会同时成立，
   * 但"先关最外层"这条视觉层级规则要写在代码里才不会被随手改反。
   */
  if (activePanel.value !== null) {
    closePanel()
    e.stopPropagation()
  }
}

watch([mode, () => route.params.uid], () => {
  immersive.value = false
  // 第二行工具栏同样是"当前这篇 / 这个模式"的临时展开态，换上下文必须收起。
  moreStripOpen.value = false
})


function toggleTypewriter(): void {
  typewriterOn.value = !typewriterOn.value
  // 写回 preferences（5.13.2：跨设备同步）。失败只提示，不回滚本地开关 ——
  // 回滚会让"点了没反应"，而本地状态本身是自洽的。
  void api
    .put('/api/preferences', { typewriter_mode: typewriterOn.value })
    .catch(() => pushToast('打字机模式未能同步到服务端，仅本设备生效', 'info'))
}

// ── 4.4.3.1 预览区图片右键菜单 + 5.14 图片尺寸控制 ────────────────────────
//
// 【第 15 章审查补录 · M3.5 第 4 批】4.4.3.1 的表格最后一行「预览区图片 →
// 显示尺寸：小 / 中 / 原图」此前无人认领：5.14 只归了 M2.8（后端），而尺寸是
// **前端渲染类**（`metadata.imageSizes[attachmentUid]` → 追加 `img-*` class），
// 没有入口就永远写不进去。现随同属 4.4.3 的右键菜单一并补入。

const imgMenuOpen = ref(false)
const imgMenuX = ref(0)
const imgMenuY = ref(0)
/** 被右键的那张图对应的 attachment uid。 */
const imgMenuUid = ref('')

const IMG_SIZE_ITEMS = [
  { key: 'small', text: '显示尺寸：小' },
  { key: 'medium', text: '显示尺寸：中' },
  { key: 'full', text: '显示尺寸：原图' },
]

function onPreviewContextMenu(e: MouseEvent): void {
  const t = e.target as HTMLElement | null
  // 只对图片生效：正文里右键应当交回浏览器默认菜单（复制 / 检查等仍在用）。
  if (!t || t.tagName !== 'IMG') return
  const src = t.getAttribute('src') ?? ''
  const m = /\/api\/attachments\/([^/]+)\/content/.exec(src)
  if (!m) return
  e.preventDefault()
  imgMenuUid.value = m[1]
  imgMenuX.value = e.clientX
  imgMenuY.value = e.clientY
  imgMenuOpen.value = true
}

function onImageSize(key: string): void {
  imgMenuOpen.value = false
  const auid = imgMenuUid.value
  if (!auid || readOnly.value) return
  const size = key === 'small' || key === 'medium' ? key : 'full'
  const next = { ...imageSizes.value, [auid]: size }
  // 走 metadata 的唯一本地真源 + 既有保存链路（与属性面板同一条路，
  // 不与自动保存争用 version）。只读态下文已挡在前面。
  metadataObj.value = { ...metadataObj.value, imageSizes: next }
  if (note.value) {
    note.value = {
      ...note.value,
      metadata: { ...(note.value.metadata ?? {}), imageSizes: next } as RawMetadata,
    }
  }
  dirty.value = true
  markDirty()
  if (autoPaused) return
  armTimer()
}

/**
 * 5.10.2：粘贴 / 拖放上传。
 *
 * 插入瞬间先写占位 `![图片上传中…]()`，成功后原地替换 —— 上传中用户能看到
 * "有东西在动"，失败则移除占位并 toast。**绝不静默丢内容**。
 */
// ── 4.12 上传进度：标题栏下方的细进度条 ──────────────────────────────────
//
// 【第 15 章第二轮审查补录 · M3.3 第 3 批】4.12 明文：附件上传在编辑器内以
// **标题栏下方的细进度条**呈现（多文件时显示"3 / 8"），**不走 Toast** ——
// 上传是持续性过程，Toast 会反复刷新干扰阅读。
// 第一轮补录做了占位符（"有东西在动"），但缺了这条进度条：一次粘 8 张图时
// 用户只能看到占位符一个个被替换，不知道还要多久、也不知道有几张失败了。
const uploadTotal = ref(0)
const uploadDone = ref(0)

/**
 * 5.10.2：deferred 态下粘贴 / 拖放图片的拦截提示文案。
 *
 * 带 `attempt` 时补一句"第 N 次重试"，与 4.4.2.4 的 deferred 文案同一口径 ——
 * 用户此刻最想知道的是"系统在重试，不是彻底没救"。
 */
function deferredUploadToast(noun: '图片' | '附件' = '图片'): string {
  const n = status.value.attempt
  return n > 0
    ? `当前离线，${noun}无法上传（第 ${n} 次重试），请恢复网络后再插入`
    : `当前离线，${noun}无法上传，请恢复网络后再插入`
}

/** 5.10.2：单图 > 5 MB 时提示（但**不阻止**上传）。 */
const BIG_IMAGE_BYTES = 5 * 1024 * 1024

/**
 * 【第二十五轮】工具栏「插入图片 / 插入附件」的两个原生 file input。
 *
 * 用两个而不是一个动态改 accept 的 input：Vue 的属性更新要等一帧，用户点按钮
 * 与 `input.click()` 在同一拍里发生时可能拿到**上一次**的 accept（上一轮选附件、
 * 这一轮点图片，对话框却仍按附件过滤）。两个 input 各自静态绑定，零时序风险。
 *
 * 隐藏方式沿 `PropertyPanel.vue` 的 `.pp-file`：1px + opacity:0 + 不出 tab 序，
 * 而不是 `display:none` —— 部分浏览器对 display:none 的 input 不派发 click。
 * 键盘可达性由工具栏按钮承担（`@mousedown.prevent` 保住编辑器选区）。
 */
const imageFileInput = ref<HTMLInputElement | null>(null)
const attachFileInput = ref<HTMLInputElement | null>(null)

/** 唤起系统文件选择对话框（不插入任何文本；选完由 `onPickedFiles` 接管）。 */
function openFilePicker(kind: 'image' | 'file'): void {
  // 预览态 `view === null`，命令无处施力 —— 4.12 要求给明确反馈，不静默无反应。
  if (!view) {
    pushToast('请先切到编辑模式再插入文件', 'info')
    return
  }
  if (readOnly.value) {
    pushToast('回收站中的笔记只读', 'info')
    return
  }
  // 5.10.2 同 paste / drop：deferred 态提前拦截，不插入占位、不发起必失败的上传。
  if (status.value.state === 'deferred') {
    pushToast(deferredUploadToast(kind === 'image' ? '图片' : '附件'), 'error')
    return
  }
  const input = kind === 'image' ? imageFileInput.value : attachFileInput.value
  if (!input) return
  // 连续两次选同一个文件也要重新触发 change，否则第二次毫无反应。
  input.value = ''
  input.click()
}

/** 选中文件后复用 paste / drop 的同一条上传链路（占位 → 上传 → 替换 → 失败回滚）。 */
async function onPickedFiles(e: Event, kind: 'image' | 'file'): Promise<void> {
  const input = e.target as HTMLInputElement
  const files = Array.from(input.files ?? [])
  input.value = ''
  if (!view || files.length === 0 || readOnly.value) return
  if (status.value.state === 'deferred') {
    pushToast(deferredUploadToast(kind === 'image' ? '图片' : '附件'), 'error')
    return
  }
  const picked = filterPickedFiles(files, kind)
  if (kind === 'image' && picked.length !== files.length) {
    pushToast('已跳过非图片文件；PDF / 文本请改用「插入附件」', 'info')
  }
  if (picked.length === 0) return
  const pos = view.state.selection.main.head
  await insertUploads(picked, pos)
  // 原生文件对话框一定会让编辑器失焦；选完把光标送回去，用户可以直接继续写。
  view.focus()
}

async function insertUploads(files: File[], atPos: number): Promise<void> {
  if (!view || readOnly.value) return
  // 同一批内累计：连续两次粘贴时，批号与已完成数都从当前值继续，
  // 归零在**全部完成之后**（见下方 finally）。
  uploadTotal.value += files.length
  for (const file of files) {
    // 5.10.2：单图 > 5 MB 时**提示但允许上传**（不生成缩略图 / 不压缩，
    // 显示尺寸由 5.14 的 CSS 类控制）。此前完全没有这条提示 —— 大图上传
    // 耗时长又没有任何反馈，用户会以为卡住了而反复粘贴（重复上传同一张）。
    if (file.size > BIG_IMAGE_BYTES) {
      pushToast(`《${file.name}》${(file.size / 1024 / 1024).toFixed(1)} MB，文件较大，上传可能需要一些时间`, 'info')
    }
    const insertAt = view.state.doc.length >= atPos ? atPos : view.state.doc.length
    // 【第二十五轮】占位是**程序性写入**，不是用户内容：打 annotation 让
    // updateListener 不把它当成一次编辑去自动保存。否则上传耗时超过 1.5 s
    // 防抖（大图 / 慢网），服务端就会存下一句 `![图片上传中…]()`；用户此刻
    // 关页面，那句占位就永久留在笔记里。成功的替换才是真正的内容变更，
    // 保持不带标记，由它触发落库。失败时回滚同样打标记（正文没变，无需存）。
    const ph = placeholderFor(file)
    view.dispatch({
      changes: { from: insertAt, insert: `${ph}\n` },
      annotations: programmaticChange.of(true),
    })
    const from = insertAt
    const to = from + ph.length
    atPos = to + 1
    try {
      const a = await uploadFile(file, uid.value)
      uploadDone.value += 1
      // 占位可能已被后续插入移动过，用当前 doc 长度夹取，避免越界。
      const end = Math.min(to, view.state.doc.length)
      if (end > from) {
        view.dispatch({ changes: { from, to: end, insert: markupFor(a, file.name) } })
      }
      // 新增了笔记标题候选（本笔记自身），下次 @ 应能看到。
      invalidateTitles()
    } catch (e) {
      // 失败也计入"已完成"：进度条关心的是**这批有没有处理完**，
      // 失败本身由 Toast 提示（4.12：失败态常驻 5 s 并带重试按钮）。
      uploadDone.value += 1
      const end = Math.min(to, view.state.doc.length)
      if (end > from) {
        view.dispatch({
          changes: { from, to: end, insert: '' },
          annotations: programmaticChange.of(true),
        })
      }
      pushToast(`《${file.name}》上传失败：${e instanceof Error ? e.message : '未知错误'}`, 'error')
    }
  }
  // 一批结束即归零：进度条是"当前有没有上传在跑"的指示，常驻会变成噪声。
  uploadTotal.value = 0
  uploadDone.value = 0
}

/**
 * 把焦点送进搜索面板的**替换输入框**（5.13.1 的 `Ctrl+H`）。
 *
 * `@codemirror/search` 6.x **没有** `openReplacePanel` 这个导出（6.7.2 的导出清单
 * 已逐一核对），引入它 `tsc` 查不出来——`tsc --noEmit` 不检查 `.vue`——要到
 * `npm run build` 才爆 `MISSING_EXPORT`。而 6.x 的 `SearchPanel` 在**非只读**时
 * 总是渲染替换行，所以 `Ctrl+H` 的正确实现是"打开同一个面板 + 把焦点挪到替换框"
 * （`openSearchPanel` 自身会把焦点给第一个输入框，即查找框）。
 *
 * 只读态下替换行压根不渲染，取不到元素就什么都不做（不报错）。
 */
function focusReplaceField(v: EditorView): void {
  const sel = '.cm-search input[name="replace"]'
  const found = v.dom.querySelector<HTMLInputElement>(sel)
  if (found !== null) {
    found.focus()
    found.select()
    return
  }
  // 面板 DOM 若尚未挂载（首次按下时搜索扩展是 append 上去的），下一帧再取一次。
  requestAnimationFrame(() => {
    const el = v.dom.querySelector<HTMLInputElement>(sel)
    el?.focus()
    el?.select()
  })
}

/**
 * 【第十六轮】开篇后做一次**全量高度测量**（warm-up）—— 治"滚动条颤抖 /
 * 滚不到底"的真因。
 *
 * 现象：编辑态把滚动条拖到底，thumb 反复缩放；用固定滚动量（滚轮）滚，
 * 到不了底。
 *
 * 实测证据（逐帧采样 `.cm-scroller` 的 scrollTop / scrollHeight）：
 * 滚动过程中 `scrollHeight` 在 3747 → 4665 → 4128 → 5583 之间反复跳，
 * 一帧一个值。thumb 高度 = ch×ch/sh 随之反复缩放 = **颤抖**；总高边滚
 * 边长 = **滚不到底**。
 *
 * 根因：CM6 的高度树是**懒测量**的 —— 未测量的块按"文档行数 × 默认行高"
 * 估算（`HeightOracle.heightForLine`），而本项目开着
 * `EditorView.lineWrapping`：中文长行实际要换行 2–3 行，估算值系统性偏小
 * 近一半。于是每滚到一批新块，总高就被修正一次，thumb 就跳一次。
 * （这与"滚动容器是谁"无关：第十一轮前 `.body-main` 滚时同样抖，那是同
 * 一个根因的另一种表现。）
 *
 * 解法：借 CM6 **自己打印前用的同一个开关**（view/dist 里的 `onPrint`）——
 * 把 `viewState.printing` 置 true 再 `measure()`，像素视口就从"可见区"
 * 变成"整篇 DOM"，一次 measure 把全文渲染出来并逐块测准；随后置回 false
 * 并 `requestMeasure()`，DOM 收回到"可见区 + 1000px"，而**测到的高度留在
 * 高度树里**（CM6 正是靠它保证往上滚不回抖）—— 此后 thumb 与 max 恒定。
 *
 * 前置条件（同等重要，见下方 `.cm-scroller` 的 CSS 注释）：CM6 baseTheme
 * 比页面 CSS 晚一帧挂载，行高/字体/white-space 三连跳会触发高度树全表
 * 重估，把 warm-up 的成果**当场作废**（实测测得 6381 后被吞回估算值
 * 3882）。那三个属性已用项目规则提前钉死，warm-up 测到的才是留得住的。
 *
 * 【已知库级限制 · 不修】**距底约 10% 时滚轮会进入 CM6/Chrome 合成振荡**
 * （1600 视口实测：st 6240→6274(+34)→6514→6754→6520(−234)→6760→6296(−464)
 * →…→7013 到底），以及**程序化一步到底**（`scrollTop = scrollHeight` 大跳转、
 * PageDown 连打）会被 CM6 的粘底机制在视口切换中间态 clamp（写入 3430 生效
 * 后被拉回 1214）。根因是 CM6 measure 循环的 `scroll.scrollTop = scroll.scrollHeight`
 * （view/dist 8264-8277）读到 DOM 重建的半塌中间态：贴底值只存在约 6ms，
 * 且"CM6 拽离底部"与"用户主动上滚"在 scroll 事件层观测不可区分（浏览器合并
 * 帧内滚动，只派发最终值），强行补偿会误伤用户意图。滚轮连续滚动、Ctrl+End、
 * 慢拖 thumb 等真实主路径实测均能到底，故本项目不修、记录于此。
 * 另记一条同族未定位项：**视口 < 1440 时点"分屏"被降级为单栏后**（出现常驻
 * 降级提示条、编辑栏矮 32px），滚轮在距底约 500px 处被持续小修正拉回
 * （1280 实测停 2963 / max 3462；无提示条的同宽单栏不受影响、1600 真分屏
 * 不受影响）。触发条件窄（用户主动点了结构上不可用的按钮，且已有可见提示），
 * 未定位到项目侧根因，暂按已知限制记录。
 *
 * 代价与边界：
 *   · 一次性全量渲染。`行数 ≤ WARMUP_MAX_LINES` **且** `字符数 ≤ WARMUP_MAX_CHARS`
 *     才做（两个维度见下方 WARMUP_MAX_CHARS 的说明；超限改排**延迟精确化**，
 *     见 `exactifyHeightModel`）；
 *   · 排在**首屏之后**（等两帧），不占用首次绘制；
 *   · `viewState` / `measure` 是 CM6 未导出类型的内部 API，故整体包在
 *     try/catch + 存在性判断里：将来改名就静默降级为改前的懒测量，
 *     不影响任何功能。
 */
const WARMUP_MAX_LINES = 4000
/*
 * 【第三十七轮】**规模判据必须同时看字符数**。
 *
 * 原来 `runHeightWarmUp` 只比 `doc.lines`。而 CM6 的 "行" 是**逻辑行**
 * （`\n` 分隔），测量成本却与**视觉行**（折行后的行）成正比 —— 一整段
 * 无换行的长文（粘贴进来的一章、导入的 Markdown 单段）逻辑行数是 1，
 * 视觉行可能上千。实测用户库里的「长文测试」：**47 行 / 34556 字符**，
 * 它走的是"即时全量测量"分支，完全绕过了 `EXACTIFY_MAX_LINES` 的保护。
 * 若这种形态长到 50 万字，进入编辑态后两帧就会同步卡 1s+ —— 而所有
 * 行数判据都认为它"很小"。
 *
 * 取值口径与 `WARMUP_MAX_LINES` 对齐到同一个"规模"：4000 行 × 约 50 字/行
 * ≈ 20 万字符。两者是 OR 关系（任一超限即改走延迟精确化）。
 */
const WARMUP_MAX_CHARS = 200000
let warmUpRaf = 0

/**
 * 【第三十一轮】超 `WARMUP_MAX_LINES` 的长文：允许"按需精确化"的行数上限。
 *
 * 精确化 = 借 CM6 的 `viewState.printing` 做全量测量（见 `exactifyHeightModel`），
 * 成本约 38μs/行（实测 28002 行 1081ms、3922 行 130ms）。取 20000 行 ⇒ 单次
 * 阻塞约 760ms，只在两个用户能感知的时机发生（见 `scheduleExactify` 与
 * `revealEditorLine` 的预精确化），且每篇仅一次。超过此规模的巨型文档放弃
 * 精确化，退回懒测量 + `revealEditorLine` 的 settle 兜底（改前行为）。
 */
const EXACTIFY_MAX_LINES = 20000

/**
 * 【第三十七轮】精确化的**字符数**上限（理由同 `WARMUP_MAX_CHARS`）。
 *
 * 只按行数把门会放过"少行巨字符"的文档：1 个逻辑行、400 万字符去跑
 * `measureAllNow()` 就是十几秒的同步阻塞 —— 比"不精确"糟得多。
 * 取 80 万字符 ≈ 16000 视觉行，与 20000 行是同一个量级。
 */
const EXACTIFY_MAX_CHARS = 800000

/**
 * 【第三十一轮】延迟精确化的等待时长（ms）。
 *
 * 排在**首屏之后**：用户刚切到编辑态时正在阅读/定位，此刻来一次数百毫秒的
 * 阻塞会很突兀；等这么久通常已经安顿下来。等待期间若检测到交互（敲字 /
 * 滚动，见 `lastEditorActivityAt`）就顺延，绝不打断正在进行中的操作。
 */
const EXACTIFY_DEFER_MS = 900

/** 交互静默多久才允许跑延迟精确化（ms）：与 `EXACTIFY_DEFER_MS` 同数量级。 */
const EXACTIFY_QUIET_MS = 700

/**
 * 【第三十一轮补】视口外大变更的字符差门限：超过即视为"可能改变视口外区域高度"。
 *
 * 行数差判据（>100）漏掉"少行数、大字符"的变更 —— 一整段无换行的巨段粘贴 /
 * 重做 / 程序插入，行数差只有 1，高度却能多出数屏。此类变更若发生在视口外，
 * 该区域的高度模型是估值（中文文档系统性偏低），旧封顶会把真实正文裁到滚不到。
 */
const OUT_OF_VIEW_CHAR_DELTA = 3000

/**
 * 变更点距光标多远算"视口外"（字符数）。光标恒被 CM6 拉在视口内，一屏约 700px
 * ≈ 1000–1500 个中文字符；取 2000 必然在视口外，且正常输入/光标处粘贴都远小于
 * 此值，不会误伤。
 */
const OUT_OF_VIEW_DISTANCE = 2000

/** 延迟精确化的 timer 句柄（0 = 未排）。 */
let exactifyTimer = 0
/** 本篇是否已经尝试过精确化（成功与否各只试一次，避免每次跳转都付成本）。 */
let triedExactify = false
/** 编辑器最近一次交互（任意 update / 滚动）的时刻，用于延迟精确化的静默判据。 */
let lastEditorActivityAt = 0

/**
 * 高度模型是否已是**实测真值**（全量测量成功）。
 *
 * 「精确」的判据不是"跑过 warm-up"，而是 warm-up 里那条内部 API 真的可用：
 * `viewState.printing` / `view.measure` 将来改名，`measureAllNow()` 会返回
 * false，此处保持 false —— `pinContentHeight` 就不写 `max-height`
 * （否则拿估算值封顶会把真实正文裁掉）。
 */
let heightModelExact = false

/** `max-height` 相对模型高度的余量：吸收子像素与行高取整，避免切掉末行。 */
const CONTENT_H_CAP_SLACK_PX = 16

/**
 * 借 CM6 自己的 `viewState.printing` 开关做一次**全量测量**（内部 API，
 * 全程 try/catch；不可用则返回 false，调用方静默降级）。
 *
 * 打印态下像素视口从"可见区"变成"整篇 DOM"，一次 measure 把全文渲染出来
 * 并逐块测准；随后置回 false 并把测到的高度留在高度树里。
 */
function measureAllNow(): boolean {
  const v = view
  if (!v) return false
  try {
    const inner = v as unknown as {
      viewState?: { printing?: boolean }
      measure?: () => void
    }
    if (!inner.viewState || typeof inner.measure !== 'function') return false
    inner.viewState.printing = true
    inner.measure()
    inner.viewState.printing = false
    v.requestMeasure()
    return true
  } catch {
    return false
  }
}

function scheduleHeightWarmUp(): void {
  if (warmUpRaf !== 0) window.cancelAnimationFrame(warmUpRaf)
  // 等两帧：第一帧后 CM6 已完成自己的首次 measure（它的调度也在 rAF），
  // 第二帧确保布局稳定 —— 此时全量测量不会打断首屏绘制。
  warmUpRaf = window.requestAnimationFrame(() => {
    warmUpRaf = window.requestAnimationFrame(() => {
      warmUpRaf = 0
      runHeightWarmUp()
    })
  })
}

function runHeightWarmUp(): void {
  const v = view
  if (!v) return
  // 任一维度超限都算"大文档"（见 WARMUP_MAX_CHARS：少行巨字符最容易被漏判）。
  if (v.state.doc.lines > WARMUP_MAX_LINES || v.state.doc.length > WARMUP_MAX_CHARS) {
    /*
     * 超上限：不即时全量测量（会把"刚进入编辑态"拖成一次数百毫秒卡顿），
     * 改排一次**延迟精确化**；超过 `EXACTIFY_MAX_LINES` 的巨型文档连这个也不排
     * （成本不可接受），退回懒测量。两种情况下 `heightModelExact` 都是 false，
     * `pinContentHeight` 不写 max-height —— 模型是估值，封顶会裁掉真实正文。
     */
    heightModelExact = false
    pinContentHeight()
    if (v.state.doc.lines <= EXACTIFY_MAX_LINES && v.state.doc.length <= EXACTIFY_MAX_CHARS) {
      scheduleExactify()
    }
    return
  }
  /*
   * 【第三十轮】warm-up 成不成功直接决定 `pinContentHeight` 敢不敢写
   * `max-height`（见 heightModelExact 注释）：成功 = 模型是实测真值。
   */
  heightModelExact = measureAllNow()
  // 全量测完后立刻钉一次：此时模型已收敛，min/max-height 从第一帧起就是终值。
  pinContentHeight()
}

/**
 * 【第三十一轮】把高度模型测成**全文真值**（循环 printing 全量测量，直到模型
 * 总高停止增长）。
 *
 * 为什么这是"残影/抖屏/要点两次/滚动条抖"四类症状的共同解：
 *   · CM6 的 scroll 处理器在滚动事件里**同步**跑 `view.measure()`
 *     （view/dist 7236-7241），模型精确时 DOM 在绘制前就修正到位，跳转干净；
 *   · 模型不精确时（长文未测量区域是估值，中文文档因 `measureTextSize` 只认
 *     纯 ASCII 行而系统性低估约 1.6 倍），同一条路径产出错误垫片：视口落在
 *     巨型 `BlockGapWidget` 里 ⇒ 空白帧，随后多帧弹跳校正 ⇒ 残影/抖屏，
 *     偶发校正不完 ⇒ "要点两次"；内容盒总高一帧内摆动 ⇒ 滚动条抖。
 *
 * 为什么一次 `measureAllNow()` 就够（实测 28002 行）：printing 态下像素视口
 * 取 `.cm-content` 自身矩形（`fullPixelRange`），而应用自己的
 * `pinContentHeight` 每次 update 都把 `min-height` 钉到模型总高 —— 盒子被
 * 撑高后，`measure()` 内部循环（view/dist 8191-8285，最多 6 轮）下一轮就
 * 覆盖到更远的区域，数轮内收敛到全文。外循环再兜一层"总高不再增长即停"。
 *
 * 成本：一次性阻塞（≈38μs/行）。调用方负责时机（延迟到用户安顿下来，或在
 * 跳转前预精确化），不要放在热路径上。
 */
function exactifyHeightModel(): boolean {
  const v = view
  if (!v) return false
  if (v.state.doc.lines > EXACTIFY_MAX_LINES || v.state.doc.length > EXACTIFY_MAX_CHARS) return false
  let last = -1
  /**
   * 【第三十三轮】**收敛才认领精确**。
   *
   * 旧写法无论 4 轮是否收敛都在末尾 `heightModelExact = true`。不收敛意味着
   * 模型里仍有大量估值行（巨型文档 / 极端排版下 printed 视口一轮覆盖不完），
   * 而"认领精确"会立刻带来两个后果：`pinContentHeight` 拿估值总高写
   * `max-height`（+ `overflow: clip`）⇒ **真实正文被裁掉、滚不到底**；
   * 后续跳转拿估值定位 ⇒ 落点偏。两者都是不可逆的用户可见错误，
   * 而"不认领"只退回改前的 settle 兜底路径（慢一点，正确）。
   */
  let converged = false
  for (let i = 0; i < 4; i++) {
    if (!measureAllNow()) return false
    const inner = v as unknown as {
      viewState?: { contentHeight?: number; scaleY?: number }
    }
    const vs = inner.viewState
    if (!vs || typeof vs.contentHeight !== 'number') return false
    const scale = typeof vs.scaleY === 'number' && vs.scaleY > 0 ? vs.scaleY : 1
    const total = vs.contentHeight / scale
    // 总高不再增长 ⇒ 已收敛到全文真值（实测第二轮即 1ms 空转）。
    if (total - last < 2) {
      converged = true
      break
    }
    last = total
  }
  if (!converged) {
    // 模型仍有估值区域：不能封顶、也不能拿它当跳转依据。
    heightModelExact = false
    pinContentHeight()
    return false
  }
  heightModelExact = true
  pinContentHeight()
  return true
}

/** 排一次延迟精确化（重复调用会重置计时器）。 */
function scheduleExactify(): void {
  /*
   * 【第三十五轮】本篇已经试过一次就不再排（`triedExactify`）。
   *
   * 精确化是一次数百毫秒的**同步阻塞**（实测 14002 行约 990ms）。第三十一～
   * 三十四轮把它放在点击路径上，用户点一下大纲就卡一秒；现在点击路径不再需要
   * 它（落点由 DOM 收敛负责），它只剩"给 `pinContentHeight` 的封顶提供真值"
   * 这一个用途 —— 更不该反复付。大变更（行数差 >100 或视口外大字符）会把这个
   * 标志清零并重新排一次，那才是需要重测的唯一时机。
   */
  if (triedExactify) return
  if (exactifyTimer !== 0) window.clearTimeout(exactifyTimer)
  exactifyTimer = window.setTimeout(() => {
    exactifyTimer = 0
    if (!view) return
    if (view.state.doc.lines > EXACTIFY_MAX_LINES || view.state.doc.length > EXACTIFY_MAX_CHARS) return
    /*
     * 已经精确过就什么都不做（几百毫秒的阻塞，纯属白付）。
     */
    if (heightModelExact) return
    // 用户还在操作就顺延：精确化是一次性阻塞成本，不能打断正在进行中的交互。
    if (performance.now() - lastEditorActivityAt < EXACTIFY_QUIET_MS) {
      scheduleExactify()
      return
    }
    triedExactify = true
    exactifyHeightModel()
  }, EXACTIFY_DEFER_MS)
}

function cancelHeightWarmUp(): void {
  if (warmUpRaf !== 0) {
    window.cancelAnimationFrame(warmUpRaf)
    warmUpRaf = 0
  }
  if (exactifyTimer !== 0) {
    window.clearTimeout(exactifyTimer)
    exactifyTimer = 0
  }
}

/**
 * 【第十七轮】把 `.cm-content` 的 `min-height` 钉在 CM6 高度模型的正确值上 ——
 * 治"编辑态滚不到底 / 靠近底部来回颤抖"的真因。
 *
 * 现象：滚轮滚到接近底部时被拽回数百像素，随后在底部附近振荡，稳态停在距底
 * 约 500px 处（用户第十七轮实测复现，前几轮记录的"库级限制"不成立）。
 *
 * 真因链（CDP 逐帧采样 `.cm-scroller` 的 scrollTop / scrollHeight +
 * MutationObserver + Element.prototype.scrollTop 原型级 hook 实测）：
 *   1. CM6 只渲染视口附近的块，视口外的高度由 `BlockGapWidget`（`.cm-gap`
 *      垫片）补，垫片高度取自高度树模型（view/dist `computeBlockGapDeco`）。
 *   2. 视口切换的那一两帧里，**旧垫片的高度来不及重算**（实测尾垫片仍是上一
 *      视口的 2910.8，正确值应为 2194.3），子元素总和因此瞬时偏离模型 ——
 *      偏大（如 4867）或偏小（如 3635）都可能，各持续 1–2 帧，而模型本身
 *      全程恒定（4142.27）。
 *   3. 偏小的帧里 `.cm-scroller` 的 `scrollHeight` 瞬时小于
 *      `scrollTop + clientHeight`，**浏览器同步把 scrollTop 钳制回新的 max**
 *      （实测 3133 → 2915，恰为 3635 − 720）。垫片下一帧修正回 4150，但
 *      scrollTop 已被钳下、不会自动回去 —— 用户继续滚就再钳一次，表现为
 *      "颤抖 + 滚不到底"。
 *   4. 排除项（都有实测支撑）：不是 JS 写入（原型级 hook 0 次调用）、不是
 *      滚动锚定（全局 `overflow-anchor: none` 后拽回依旧）、不是 CM6 的
 *      补偿分支（`scroll.scrollTop += diff` 同样 0 次）—— 是引擎对内容塌陷
 *      的标准钳制，只能从"不让内容塌陷"这一侧修。
 *
 * 解法：`min-height` 把内容盒托在模型高度上。塌陷帧的子元素总和被抬回
 * 4150.27，浏览器没有钳制的触发条件；CM6 自己在 `tile.sync` 里也会把
 * `.cm-content` 显式设为模型高再清空（dist 3031/3041），与 min-height 天然
 * 共存、互不覆盖。overshoot 帧（子元素多于模型）无害：max 只会瞬时变大，
 * 不触发钳制。
 *
 * 实测（CDP，1280×900，45 次滚轮）：下跌帧 1 → 0，末 20 帧全部
 * st = max = 3430 恒定；唯一残留 overshoot 帧出现在文档中部，无感。
 *
 * 调用点：updateListener（内容 / 模型变化）、编辑器 scroll（滚动驱动的模型
 * 变化，另排一帧 rAF 复钉以覆盖 CM6 measure 之后那一轮）、warm-up 之后。
 *
 * `viewState` / `contentHeight` / `scaleY` 是 CM6 未导出内部 API，整体包在
 * try/catch + 存在性判断里：将来改名就静默跳过，不影响任何功能（退回为本条
 * 之前的库级表现）。
 */
function pinContentHeight(): void {
  const v = view
  if (!v) return
  try {
    const inner = v as unknown as {
      viewState?: { contentHeight?: number; scaleY?: number }
    }
    const vs = inner.viewState
    if (!vs || typeof vs.contentHeight !== 'number') return
    const scale = typeof vs.scaleY === 'number' && vs.scaleY > 0 ? vs.scaleY : 1
    const px = vs.contentHeight / scale
    const next = px.toFixed(2) + 'px'
    if (v.contentDOM.style.minHeight !== next) v.contentDOM.style.minHeight = next
    /*
     * 【第三十轮】同时**封顶**（配合 `.cm-content { overflow: clip }`）。
     *
     * `min-height` 只托住"垫片偏小"的那一帧；"新行先插入、垫片后收缩"的那一帧
     * 是**偏大**（实测 +671px ≈ 一屏），`min-height` 挡不住 —— 盒子照涨、
     * `.cm-scroller` 的 scrollHeight 跟着变、原生滚动条拇指就跳一下。
     * 两条一起写，盒子在两个方向上都钉死在模型值上，scrollHeight 恒定。
     *
     * 只在 `heightModelExact`（warm-up 成功 = 模型是实测真值）时封顶：
     * 长文（超 WARMUP_MAX_LINES）走懒测量、模型是估值，封顶会裁掉真实正文，
     * 故此时清空 max-height，退回改前行为。
     * `CAP_SLACK_PX` 吸收子像素/行高取整误差，避免最后一行被切掉一两像素。
     */
    const cap = heightModelExact ? (px + CONTENT_H_CAP_SLACK_PX).toFixed(2) + 'px' : ''
    if (v.contentDOM.style.maxHeight !== cap) v.contentDOM.style.maxHeight = cap
  } catch {
    // 内部 API 结构变化：静默跳过（见函数注释末尾的降级说明）。
  }
}

/** scroll 句柄：事件即钉 + 下一帧复钉（覆盖 CM6 measure 之后那一轮的模型变化）。 */
let pinRaf = 0
function scheduleContentHeightPin(): void {
  if (pinRaf !== 0) return
  pinRaf = window.requestAnimationFrame(() => {
    pinRaf = 0
    pinContentHeight()
  })
}
function onEditorScrollPin(): void {
  /*
   * 【第三十一轮】滚动也是交互：延迟精确化的静默判据要把它算上（用户一直在
   * 滚的时候就别插一次阻塞进来）。注意滚动本身会顺带把滚过的区域测成真值，
   * 等用户停手静默后再精确化，剩下的未测量区域通常已经不多了。
   */
  lastEditorActivityAt = performance.now()
  pinContentHeight()
  scheduleContentHeightPin()
}

/**
 * 【第三十四轮】用户自己动手滚了（指针 / 滚轮 / 触摸 / 键盘）。
 *
 * 跳转已经改成"同一任务内一次性收敛"，不再有跨帧校正，所以这里**不再需要**
 * 用它去中止任何 settle 循环 —— 保留的唯一用途是把 `lastEditorActivityAt`
 * 往前推（延迟精确化不该插在用户正在滚的时候）。
 */
function markEditorScrollIntent(): void {
  const now = performance.now()
  // 顺带算作"还在操作"：延迟精确化不该插在用户正在滚的时候。
  lastEditorActivityAt = now
}

function buildEditor(): void {
  if (view || !host.value) return
  // 换篇 = 换高度模型：封顶资格要重新由本轮的 warm-up 授予。
  heightModelExact = false
  // 同理，精确化是"每篇一次"的：新篇重新获得机会（延迟精确化由
  // runHeightWarmUp 按本篇行数决定排不排）。
  triedExactify = false
  lastEditorActivityAt = performance.now()
  view = new EditorView({
    parent: host.value,
    state: EditorState.create({
      doc: docText || (note.value?.content ?? ''),
      extensions: [
        history(),
        // 静态键位：CM6 默认键、历史（撤销/重做）、5.13 表格编辑。
        // 这三类不含用户可改项，故不需要 reconfigure。
        keymap.of([...defaultKeymap, ...historyKeymap, ...tableEditorKeymap]),
        // 5.13.1 的四个编辑器内动作装在 **Compartment** 里（与打字机模式同一手法）：
        // CM6 的 keymap 在 `EditorState.create` 时静态装配，不 reconfigure 的话
        // 用户在设置页改完键位要重开笔记才生效 —— 表现为"改了没反应"。
        // 键位变更由 `onBindingsChange` 订阅后即时 reconfigure。
        keybindingsCompartment.of(keymap.of(editorActionKeymap())),
        /*
         * 5.4「跳转后关键词高亮」依赖它：`setSearchQuery` 是 `search()` 扩展
         * 里的 StateEffect，没有这个扩展就没人处理它 —— 从搜索结果跳进来
         * 会静默不高亮。它**不开面板**（`searchPanelOpen` 默认 false），
         * 只是把搜索状态挂上，代价可忽略。
         */
        cmSearch(),
        markdown(),
        // 5.13：语法自动补全（`@` 提及 / `[[` `[` 链接 / 行首 `/` 斜杠命令）。
        autocompletion({ override: completionSources() }),
        // 第六十九轮：`[[标题]]` 在源码里着色（否则链接与普通方括号无法区分）。
        wikiHighlight(),
        // 5.13.2：打字机模式。用 Compartment 装载 —— 关闭时**完全卸载**
        // 该扩展（reconfigure 见下方 watch），而不是留一个空跑的监听器。
        typewriterCompartment.of(
          typewriterOn.value ? typewriterMode(typewriterEnabled) : [],
        ),
        // 第六十三轮：显示行号（默认关，与 Obsidian「Show line numbers」同款）。
        lineNumbersCompartment.of(getShowLineNumbers() ? lineNumbers() : []),
        // 第六十三轮：浏览器原生拼写检查（默认关）。
        spellcheckCompartment.of(
          EditorView.contentAttributes.of({ spellcheck: getSpellcheck() ? 'true' : 'false' }),
        ),
        EditorView.editable.of(!readOnly.value),
        EditorView.lineWrapping,
        // 形参显式标注：沙箱与部分环境拿不到 @codemirror/view 的类型声明，
        // 隐式 any 在 strict 下会直接编译失败（TS7006）。
        EditorView.updateListener.of(
          (u: ViewUpdate) => {
            /*
             * 【第二十四轮】只有**未打程序性标记**的变更才置脏。
             *
             * 原写法 `if (u.docChanged) scheduleSave()` 把"换篇时灌入正文"
             * 也当成了用户改动 —— 详见 `programmaticChange` 处的说明：
             * 它是"打开一篇笔记就立刻存一次、并发保存撞 409、草稿删不掉"
             * 这条链的起点。
             */
            if (
              u.docChanged &&
              u.transactions.some((tr) => tr.annotation(programmaticChange) !== true)
            ) {
              scheduleSave()
            }
            /*
             * 【第三十一轮】记录交互时刻：延迟精确化靠它判断"用户是否已安顿"
             * （见 scheduleExactify）。任何 update（含滚动驱动的视口切换）都算。
             */
            lastEditorActivityAt = performance.now()
            /*
             * 【第三十一轮】大变更作废精确化资格。
             *
             * 精确化后模型是全文真值，`pinContentHeight` 才敢写 max-height。
             * 一次巨型粘贴/删除会让大段区域退回估值，而此时 max-height 若停在
             * 旧真值上，`overflow: clip` 会把真实正文**裁掉**（滚不到底）。
             * 行数陡增即视为大变更：清掉封顶、重新排一次精确化（静默后跑）。
             *
             * 【第三十一轮补】行数差只抓得住"多行"变更；"少行数、大字符"的
             * 无换行巨段（粘贴 / 重做 / 程序插入）行数差仅 1 却会多出数屏高。
             * 若它落在视口外（距光标 > OUT_OF_VIEW_DISTANCE），该区域高度就是
             * 估值 —— 旧封顶同样会裁掉真实正文。字符差超门限且视口外即作废，
             * 与行数判据取并集。
             */
            if (u.docChanged && heightModelExact) {
              const lineDelta = Math.abs(u.state.doc.lines - u.startState.doc.lines)
              let outOfView = false
              const charDelta = Math.abs(u.state.doc.length - u.startState.doc.length)
              if (charDelta > OUT_OF_VIEW_CHAR_DELTA) {
                const head = u.state.selection.main.head
                u.changes.iterChanges((_fa, _ta, fb, tb) => {
                  if (fb - head > OUT_OF_VIEW_DISTANCE || head - tb > OUT_OF_VIEW_DISTANCE) {
                    outOfView = true
                  }
                })
              }
              if (lineDelta > 100 || outOfView) {
                heightModelExact = false
                pinContentHeight()
                if (
                  u.state.doc.lines <= EXACTIFY_MAX_LINES &&
                  u.state.doc.length <= EXACTIFY_MAX_CHARS
                ) {
                  triedExactify = false
                  scheduleExactify()
                }
              }
            }
            // 5.13 快捷操作菜单：选区位置随选区变化刷新。
            syncSelectionRect()
            /*
             * 【第三轮专项审查】**正文变了也要重算大纲高亮**，不能只靠滚动。
             *
             * 旧实现只有滚动这一个触发源，于是"在可视区里敲字"永远不会更新
             * 高亮：光标在可视区中部时 CM6 不需要滚动，`scrollTop` 不变，
             * `computeActiveLine` 的早退闸直接返回。而在阅读线**上方**插入
             * 内容时（回车、粘贴一段），阅读线处的行号整体后移，高亮却仍停
             * 在旧行号上 —— 用户看到的是"我已经在第五章了，大纲还亮着第四章"。
             *
             * 与行业口径的对齐：Typora / Obsidian / Notion 的目录跟滚动，
             * VS Code 的大纲跟光标；本项目按 5.6 取"阅读线"这一条，就应当
             * 在**任何会改变阅读线内容的时刻**重算，而不只是滚动时刻。
             *
             * 成本可控：rAF 合帧后每帧至多一次，单次是 `lineBlockAtHeight`
             * 的一次 O(log n) 二分 + 一次 O(log n) 的大纲二分；且只在
             * `outlineVisible` 时才排（面板不可见为零成本，与滚动监听同一口径）。
             */
            if (u.docChanged) scheduleActiveLineRefresh()
            // 第十七轮：内容 / 模型变化后同步钉内容高度（防"滚不到底"，
            // 见 pinContentHeight 注释）。updateListener 与 CM6 的 measure
            // 循环同帧同步收尾，早于本轮布局，值即终值。
            pinContentHeight()
            /*
             * 【第三十轮】`docChanged` 这一拍模型还没重新测量，而 max-height
             * 若停在旧值会把**新插入的行裁掉**（`overflow: clip` 会真的裁）。
             * 排一拍复钉：CM6 的 measure 也在 rAF 里、且先于本次注册，
             * 故这一拍拿到的是测量后的模型值。
             */
            if (u.docChanged) scheduleContentHeightPin()
          },
        ),
        // 失焦即保存：只有 Ctrl+S 与 1.5 s 防抖时，用户点向别处（或直接关页面）
        // 那一刻的改动会丢。返回 false 表示不拦截事件。
        EditorView.domEventHandlers({
          blur: () => {
            // 失焦时路由可能已经在切（点标签 × / 点列表另一篇），目标同取
            // 编辑区当前那一篇，避免把正文存到刚点开的邻居上。
            if (dirty.value && !readOnly.value && note.value) void doSave(false, note.value.uid)
            return false
          },
          // 5.10.2：剪贴板图片 → 上传 → 光标处插入 GFM 图片语法。
          paste: (_e, v) => {
            const e = _e as ClipboardEvent
            if (readOnly.value) return false
            const items = e.clipboardData?.items
            const files: File[] = []
            if (items) {
              for (const it of Array.from(items)) {
                if (it.kind === 'file' && it.type.startsWith('image/')) {
                  const f = it.getAsFile()
                  if (f) files.push(f)
                }
              }
            }
            if (files.length > 0) {
              // 5.10.2：**离线 / 暂缓态必须提前拦截，而不是事后移除**。
              // 处于 `deferred` 时粘贴图片立即提示，**不插入占位文本、不发起上传**。
              // 理由（方案书原文）：事后移除占位会让用户以为"刚才粘贴成功过"，
              // 而实际上图片二进制从未被任何地方保留 —— 提前拦截至少让"丢失"
              // 发生在用户动手之前。
              e.preventDefault()
              if (status.value.state === 'deferred') {
                pushToast(deferredUploadToast(), 'error')
                return true
              }
              void insertUploads(files, v.state.selection.main.head)
              return true
            }
            // 富文本粘贴：HTML → Markdown 最小转换（5.10.2）。
            const html = e.clipboardData?.getData('text/html') ?? ''
            if (html) {
              const md = htmlToMarkdown(html)
              if (md) {
                e.preventDefault()
                const pos = v.state.selection.main.head
                v.dispatch({ changes: { from: pos, insert: md } })
                // 外链图片：提示走导入流程转本地附件（5.10.2 明文路径）。
                if (remoteImages(html).length > 0) {
                  pushToast('粘贴内容含外链图片，建议在导入导出页用导入转成本地附件', 'info')
                }
                return true
              }
              // 转换失败 → 不拦截，按 text/plain 原样插入（**不得静默丢内容**）。
              pushToast('富文本转换失败，已按纯文本粘贴', 'info')
            }
            return false
          },
          // 5.10.2：拖放文件 → 图片插 `![]()`，PDF / 文本插 `[]()`。
          drop: (_e, v) => {
            const e = _e as DragEvent
            if (readOnly.value) return false
            const files = Array.from(e.dataTransfer?.files ?? [])
            if (files.length === 0) return false
            e.preventDefault()
            // 同 paste：5.10.2 要求 deferred 态提前拦截（不插入占位、不发起上传）。
            if (status.value.state === 'deferred') {
              pushToast(deferredUploadToast(), 'error')
              return true
            }
            const pos = v.posAtCoords({ x: e.clientX, y: e.clientY }) ?? v.state.selection.main.head
            void insertUploads(files, pos)
            return true
          },
          // 4.4.3.1：编辑器选区右键菜单 —— 复用 5.13 的快捷操作菜单本体。
          contextmenu: (_e, v) => {
            const e = _e as MouseEvent
            const { from, to } = v.state.selection.main
            if (from === to) return false
            e.preventDefault()
            const pos = v.posAtCoords({ x: e.clientX, y: e.clientY }) ?? to
            const r = v.coordsAtPos(pos)
            if (r) selRect.value = { top: r.top, left: r.left, bottom: r.bottom }
            selForced.value = true
            return true
          },
        }),
      ],
    }),
  })
  // 5.6：大纲高亮靠"编辑器滚动 → 当前顶部行号"。必须在**实例建好后**挂，
  // 且用 passive —— 滚动回调里只做一次节流后的坐标换算，不调 preventDefault。
  //
  // **与 attachSync 的 editorScrolled 不是重复实现**：那个是分屏同步滚动
  // （把编辑器的滚动位置映射到预览区），只在 `mode === 'split'` 时挂；
  // 这个是大纲高亮（把滚动位置映射成行号给信息面板），编辑 / 分屏都要。
  // 两者都读 posAtCoords 只是为了拿行号，目的不同，故不合并 —— 合并后
  // 分屏态下"关掉同步"就要连带关掉大纲高亮，是错误的耦合。
  /*
   * 【M3 第 4 批 · 性能】不再无条件挂滚动监听。
   *
   * 改为"信息面板可见时才挂"（`attachOutlineTracking`），不可见时代价为 0。
   * 这里只负责**实例重建后补挂**：换笔记 / 切回编辑态都会新建 EditorView，
   * 旧的 scrollDOM 随之销毁，监听也就没了 —— 不补挂则大纲高亮会静默失效。
   */
  outlineListening = false
  if (outlineVisible.value) attachOutlineTracking()
  else refreshActiveLine()
  viewSeq.value++
  // 第十七轮：滚动即钉内容高度。与 outline 监听分开挂 —— 那个只在信息面板
  // 可见时才在，而"滚不到底"与大纲开不开无关；scroll 事件的派发早于本帧
  // 布局，在这里钉住的值本轮布局就能用上。
  view.scrollDOM.addEventListener('scroll', onEditorScrollPin, { passive: true })
  /*
   * 【第三十四轮】记录**用户自己的**滚动操作（见 `markEditorScrollIntent`）。
   * 四种事件覆盖所有"人手让视口移动"的入口：滚轮、拖动滚动条 / 触摸滑动、
   * 键盘翻页（PageDown/Home/End/方向键）。用途只剩"延迟精确化顺延"，因为
   * 跳转已改成同一任务内收敛、不再有跨帧 settle 需要中止。
   * 监听挂在 `scrollDOM` 上，随 EditorView 一起销毁，无需显式摘除。
   */
  for (const ev of ['pointerdown', 'wheel', 'touchstart', 'keydown'] as const) {
    view.scrollDOM.addEventListener(ev, markEditorScrollIntent, { passive: true })
  }
  pinContentHeight()
  /*
   * 测试钩子：`scripts/ui/*` 与 `tmp/probe/*` 的 CDP 判据要读高度模型
   * （`lineBlockAt().top` / `viewState.contentHeight`），只能从 EditorView 实例上取。
   * 仅在 `localStorage['gnote:probe'] === '1'` 时暴露，正常用户拿不到。
   */
  if (localStorage.getItem('gnote:probe') === '1') {
    ;(window as unknown as Record<string, unknown>).__gnv = view
  }
  // 第十六轮：新实例的高度树全是估算值，开篇即全量测准（见函数注释）。
  scheduleHeightWarmUp()
}

/**
 * 选区矩形：有选区时浮层才有落点。
 *
 * 用 `coordsAtPos(to)` 取**选区末尾**而不是行首 —— 选区跨行时行首坐标在屏幕外，
 * 浮层会被定位到看不见的地方。
 */
/*
 * 【M3 第 4 批 · 第十二轮】选区浮层的**锚点跟随**。
 *
 * 背景：`selRect` 是 `coordsAtPos()` 给出的**视口坐标快照**。下面这些情况里
 * 选区一个字没动，但它在屏幕上的位置变了：
 *   · 折叠 / 展开第一栏、第二栏（第三栏整体平移，第十二轮还带 160ms 过渡）；
 *   · 进 / 出沉浸模式；
 *   · 编辑器滚动、窗口缩放、正文换行（宽度变化导致的重排）。
 * 只在"选区变化"时重测的话，浮层就会停在旧坐标 —— 用户实测的"折叠后菜单
 * 不跟着正文走，重新选一段才正常"。
 *
 * 行业标准（Notion / Medium / Google Docs，以及它们底下的 Floating UI
 * `autoUpdate`）的做法是：**浮层可见期间持续跟随锚点**。这里取它的低成本形态：
 *
 *   · 只在**浮层真的可见**时跑（有选区 + 在编辑态），其余时间零开销；
 *   · 任何位移信号都只是把"截止时间"往后推，循环本身**有界**（420ms 后自停）；
 *   · 每帧只做一次 `coordsAtPos`（一次强制布局），420ms 约 25 帧，
 *     且只在用户正看着浮层时发生。
 *
 * 为什么不做"每帧无条件重测"的常驻循环：那是把一次布局读变成常驻开销，
 * 与"性能第一"冲突；而位移信号的**到来频率**本来就很低，有界循环足够覆盖。
 */
let anchorRaf = 0
let anchorUntil = 0

/** 有位移信号时调用：让浮层在接下来的一小段时间内持续跟随锚点。 */
function requestAnchor(): void {
  if (!view || !hasSelection.value) return
  // 420ms：160ms 的折叠过渡 + 其后可能跟随的一轮重排（换行 / CM6 重测量）。
  anchorUntil = performance.now() + 420
  if (anchorRaf !== 0) return
  const tick = (): void => {
    anchorRaf = 0
    if (!view || !hasSelection.value) return
    syncSelectionRect(true)
    if (performance.now() < anchorUntil) anchorRaf = requestAnimationFrame(tick)
  }
  anchorRaf = requestAnimationFrame(tick)
}

function syncSelectionRect(force = false): void {
  if (!view) return
  const { from, to } = view.state.selection.main
  if (from === to) {
    // 空选区：直接收起，**不测量**（测量是这里的全部开销）。
    if (selRaf !== 0) {
      cancelAnimationFrame(selRaf)
      selRaf = 0
    }
    lastSelKey = ''
    hasSelection.value = false
    selForced.value = false
    return
  }
  hasSelection.value = true
  /*
   * 【M3 第 4 批 · 性能】两条闸门，缺一不可：
   *
   * ① **选区未变则早退**。本函数挂在 `updateListener` 上，**每次击键都会触发**
   *    （docChanged 与 selection 变化走同一个回调）。而 `coordsAtPos` 要读
   *    CM6 的行块坐标 —— 那是一次强制布局。等于"每敲一个字就量一次屏幕"，
   *    与"选区动了没有"完全无关。
   *
   * ② **rAF 合并**。拖拽选区时 selection 每帧变好几次，逐次测量会把多次强制
   *    布局堆在同一帧里。合并后每帧至多量一次（4.14 的"每帧至多算一次"）。
   *
   * 之所以**不删掉这个浮层**：它不是工具栏的重复品 —— 4.4.3.1 明文规定
   * "编辑器选区"的右键菜单复用它，而右键菜单是桌面端触达这些命令的等价入口
   * （4.13 要求每项手势都有菜单等价入口）。删了浮层等于连右键菜单一起删。
   */
  const key = `${from}:${to}`
  if (!force && key === lastSelKey) return
  lastSelKey = key
  if (selRaf !== 0) return
  selRaf = requestAnimationFrame(() => {
    selRaf = 0
    if (!view) return
    const cur = view.state.selection.main
    if (cur.from === cur.to) return
    const r = view.coordsAtPos(cur.to)
    if (r) selRect.value = { top: r.top, left: r.left, bottom: r.bottom }
  })
}

/*
 * 【M3 第 4 批 · 第十一轮】折叠 / 沉浸切换后**重测选区坐标**。
 *
 * `selRect` 是 `coordsAtPos()` 给出的**视口坐标快照**，只在"选区变化"时更新。
 * 而折叠左栏 / 中栏（以及进出沉浸模式）是第三栏的 `translateX` 变化 ——
 * 选区一个字没动，`syncSelectionRect` 的"选区未变则早退"闸门就会把它挡住，
 * 于是正文整体左移了、浮层仍停在**旧坐标**，表现为"菜单不跟着正文走，
 * 重新选一段文字才回到正上方"（重新选 → key 变了 → 重测）。
 *
 * 只在这两个来源上补测：`--rail-shift` 变化与视口 resize。两者都是
 * **低频**（不是每帧），且都有 rAF 合并，不会把 `coordsAtPos`（一次强制布局）
 * 变成每帧开销。
 *
 * `force` 的作用只是绕过"选区未变则早退"——坐标得重测，选区本身没变。
 */
watch(railShiftPx, () => {
  requestAnchor()
})

watch(typewriterOn, (on) => {
  if (!view) return
  view.dispatch({
    effects: typewriterCompartment.reconfigure(
      on ? typewriterMode(typewriterEnabled) : [],
    ),
  })
})

// 5.13.1：键位在设置页被改动后，**当前打开的编辑器**也要立刻跟着变。
//
// 订阅是全局的（键位是跨设备同步的 preferences），故用 `stopBindingsWatch`
// 记下取消函数，在编辑器销毁时退订；编辑器不存在时 dispatch 直接早退，
// 不会因"键位先于编辑器加载"而报错。
stopBindingsWatch = onBindingsChange(() => {
  if (!view) return
  view.dispatch({
    effects: keybindingsCompartment.reconfigure(keymap.of(editorActionKeymap())),
  })
})

/**
 * 第六十三轮：设置页改了排版/行为开关后，已挂载的编辑器即时跟随。
 *
 * applyTypography 写完 localStorage 镜像后派发 TYPOGRAPHY_EVENT；这里只负责
 * CM6 的两项（行号、拼写检查），阅读态的严格换行由 NotePreview 自己监听重渲染。
 * 用 Compartment.reconfigure 而不是销毁重建：滚动位置、选区、撤销栈全部保留。
 */
function onTypographyChange(): void {
  syncNarrowWidth()
  if (!view) return
  view.dispatch({
    effects: [
      lineNumbersCompartment.reconfigure(getShowLineNumbers() ? lineNumbers() : []),
      spellcheckCompartment.reconfigure(
        EditorView.contentAttributes.of({ spellcheck: getSpellcheck() ? 'true' : 'false' }),
      ),
    ],
  })
}
onMounted(() => {
  window.addEventListener(TYPOGRAPHY_EVENT, onTypographyChange)
})
onBeforeUnmount(() => {
  window.removeEventListener(TYPOGRAPHY_EVENT, onTypographyChange)
})

// ── 4.4.2.2 工具栏 ────────────────────────────────────────────────────
//
// 桌面端常驻 12 个（4.4.2.2 原文顺序），图片与表格进"更多"下拉。
// 按钮**只复用命令**，不新增渲染逻辑。

/**
 * 【第二十五轮】工具栏「动作」**不是编辑器命令**：它们要唤起系统文件对话框、
 * 发起网络请求，而 `runCommand` 是纯 CM6 命令（单测里用无 DOM 的假 view）。
 * 单独成一族名字，`onTool` 在分发给 `runCommand` 之前先处理它们 ——
 * 混进 `CommandName` 会让"某个入口漏了拦截"变成静默无反应的假按钮。
 */
type ToolbarAction = 'pickImage' | 'pickAttachment'

/** 底部第二行图标条的名字域 = 编辑器命令 + 工具栏动作 + 两个非命令动作。 */
type SheetToolName = CommandName | ToolbarAction | 'copyAll' | 'tableAddColumn' | 'tableRemoveRow'

interface CmdButton {
  kind: 'cmd'
  name: CommandName | ToolbarAction
  label: string
  icon: unknown
  /**
   * 窄容器下**仍然常驻**的按钮（见 `toolbarCompact`）。
   *
   * 常驻 12 个是按 4.4.2.2 给的桌面口径；第三列窄到装不下时不能简单把右侧
   * 一排推出屏幕（那是"被截断"的另一种形态），也不能把入口直接删掉（用户会
   * 以为功能没了）。故挑出使用频率最高的六个常驻，其余**收进"更多"下拉** ——
   * 与 Google Docs / Notion 移动端的处理一致：按钮变少，功能一个不少。
   */
  keep?: boolean
  /**
   * 【响应式修正】**极窄**容器（手机单列）下仍然常驻的按钮，是 `keep` 的子集。
   *
   * 560px 那一档是按"双栏下第三列 440px"算的，没算过手机：390px 的视口里
   * 12 个按钮（6 常驻 + 标题 + 更多 + 保存 + 三个模式 + 宽度）需要 408px，
   * 比容器本身还宽 18px —— 精简判据生效了，但精简后的集合对手机仍然太宽。
   * 于是再加一档：手机下只留加粗 / 斜体 / 高亮 / 无序列表 / 任务列表 / 链接
   * 六个（与 4.4.2.2 移动端口径一致），其余一律进下拉。
   *
   * 【第八轮修复】光裁命令组仍然不够：右侧的 保存 / 分屏 / 宽度 三个按钮
   * 不在 `MAIN_BUTTONS` 里，`cmdVisible` 管不到它们，实测手机档仍有 13 个
   * 按钮、408px 内容宽 —— 600px 视口的双栏态（容器 320px）下最后两个按钮
   * 被 shell 的 overflow:hidden 裁掉。现三者一并按 `toolbarPhone` 隐藏
   * （保存 = 自动保存 + Ctrl+S 已覆盖；分屏 = 视口结构上不可达；宽度 =
   * narrowAvailable 恒假），分隔线也收起，手机档共 10 个按钮 ≈ 314px，
   * 320px 的容器放得下。
   */
  keepCore?: boolean
}

/** 下拉触发器：自己不执行命令，展开后才给出真正的命令项。 */
interface DropButton {
  kind: 'drop'
  menu: 'heading' | 'more'
  label: string
  icon: unknown
}

type ToolButton = CmdButton | DropButton

/**
 * 【第七轮】标题按钮由"一键 H2"改成下拉：4.4.2.2 把常驻按钮钉死在 12 个、
 * "更多"钉死在 2 项，H1 / H3 / H4 既挤不进第 13 个按钮位，也不该混进"更多"
 * （那两项的使用频率是按"显著低于前 12 个"挑出来的）。
 *
 * 于是标题仍是那**一个**按钮位，只是点开后给 4 档 —— 这也是 Obsidian /
 * 腾讯文档 / Notion 的通行做法。触发图标用**通用 Heading**（不是 Heading2），
 * 否则按钮看起来像"只能出 H2"。
 */
const HEADING_BUTTONS: CmdButton[] = [
  { kind: 'cmd', name: 'heading1', label: '一级标题', icon: Heading1 },
  { kind: 'cmd', name: 'heading2', label: '二级标题', icon: Heading2 },
  { kind: 'cmd', name: 'heading3', label: '三级标题', icon: Heading3 },
  { kind: 'cmd', name: 'heading4', label: '四级标题', icon: Heading4 },
]

const MAIN_BUTTONS: ToolButton[] = [
  { kind: 'cmd', name: 'bold', label: '加粗', icon: Bold, keep: true, keepCore: true },
  { kind: 'cmd', name: 'italic', label: '斜体', icon: Italic, keep: true, keepCore: true },
  { kind: 'cmd', name: 'strike', label: '删除线', icon: Strikethrough },
  { kind: 'cmd', name: 'highlight', label: '高亮', icon: Highlighter, keepCore: true },
  { kind: 'drop', menu: 'heading', label: '标题级别', icon: Heading },
  { kind: 'cmd', name: 'bullet', label: '无序列表', icon: List, keep: true, keepCore: true },
  { kind: 'cmd', name: 'ordered', label: '有序列表', icon: ListOrdered },
  { kind: 'cmd', name: 'task', label: '任务列表', icon: ListChecks, keep: true, keepCore: true },
  { kind: 'cmd', name: 'quote', label: '引用', icon: Quote },
  { kind: 'cmd', name: 'inlineCode', label: '行内代码', icon: Code },
  { kind: 'cmd', name: 'codeBlock', label: '代码块', icon: SquareCode },
  { kind: 'cmd', name: 'link', label: '链接', icon: LinkIcon, keep: true, keepCore: true },
]

/**
 * 【第十二轮】工具栏的**类别边界**（在其之前插一条竖线）。
 *
 * 索引对应 `MAIN_BUTTONS`：0–3 加粗组（加粗 / 斜体 / 删除线 / 高亮）、
 * 4–8 块级组（标题 / 无序 / 有序 / 任务 / 引用）、9–11 行内代码组
 * （行内代码 / 代码块 / 链接）。行业口径（Word / Google Docs / Notion）
 * 都是"同类按钮聚成一组、组间一条 1px 竖线" —— 12 个同形图标连成一排时，
 * 眼睛只能靠位置记忆，分组线把"找按钮"变成"先找组"。
 */
const MAIN_SEP_AT = new Set([4, 9])

/** 一个按钮在当前档位下是否真的出现（下拉触发器恒出现）。 */
function btnShown(b: ToolButton): boolean {
  return b.kind === 'drop' || cmdVisible(b)
}

/**
 * 第 `i` 个按钮前要不要竖线：**两侧都得有可见按钮**。
 * 只判断"自己可见"会画出悬空竖线（精简档下整组被收进下拉时，线还留在那一排）。
 */
function showSep(i: number): boolean {
  if (toolbarPhone.value || !MAIN_SEP_AT.has(i)) return false
  return MAIN_BUTTONS.slice(0, i).some(btnShown) && MAIN_BUTTONS.slice(i).some(btnShown)
}

/**
 * 【第二十五轮】「更多」下拉：**插入图片 / 插入附件 / 表格 / 网络图片**。
 *
 * 用户实测："点击工具栏⋯里的图片，没有弹出选择图片的对话框，而是插入了图片
 * markdown 语法" —— 旧实现把「图片」当成纯文本命令（`runCommand('image')` 写
 * `![图片描述](https://)`），项目里其实早有 `useImageUpload` 的上传链路，却只接了
 * paste / drop，没有任何按钮能唤起它；非图片附件更是完全没有入口。
 *
 * 行业口径（Typora / Obsidian / Notion / 语雀）：「插入图片」直接唤起**本地文件
 * 选择对话框**，多图可选，上传后正文写内置附件 URL；「插入附件」唤同一对话框但
 * 接受任意受支持类型（PDF / 文本 / 图片），非图片写成 GFM 链接。外链图片仍要有
 * 入口，故单列「网络图片」，保留原来的 `runCommand('image')` 占位行为 —— 加本地
 * 能力不能把已有的 URL 图片能力删掉。
 */
const MORE_BUTTONS: CmdButton[] = [
  { kind: 'cmd', name: 'pickImage', label: '插入图片', icon: ImageIcon },
  { kind: 'cmd', name: 'pickAttachment', label: '插入附件', icon: Paperclip },
  { kind: 'cmd', name: 'table', label: '表格', icon: TableIcon },
  { kind: 'cmd', name: 'image', label: '网络图片', icon: Link2 },
]


/**
 * 当前展开的下拉（互斥）。
 *
 * 用单一枚举而不是 `moreOpen` / `headingOpen` 两个布尔：两个布尔需要在每一处
 * 打开动作里记得把另一个关掉，漏一处就会出现两个浮层同时挂着的怪状态。
 */
const openMenu = ref<'none' | 'heading' | 'more'>('none')

function toggleMenu(m: 'heading' | 'more'): void {
  openMenu.value = openMenu.value === m ? 'none' : m
}

const toolbarDisabled = computed(() => readOnly.value || mode.value === 'preview')

function onTool(name: CommandName | ToolbarAction): void {
  openMenu.value = 'none'
  // 【第二十五轮】文件选择动作不碰编辑器文档，直接分派；只有真正的 CM6 命令
  // 才走 runCommand。TS 在此把 name 收窄成 CommandName，漏拦截会在编译期暴露。
  if (name === 'pickImage' || name === 'pickAttachment') {
    openFilePicker(name === 'pickImage' ? 'image' : 'file')
    return
  }
  if (!view) return
  runCommand(view, name)
  syncPreview()
  scheduleStats()
  dirty.value = true
  markDirty()
  if (!autoPaused) armTimer()
}

/**
 * 5.13「表格内编辑增强」的命令面板分发。
 *
 * 与 `onTool` 同构：表格结构被改后正文已变，必须走 `scheduleSave` 落草稿
 * （否则改动只在内存里，关页面就丢 —— 5.17.0 原则 3「绝不静默丢弃」）。
 * 两条命令都返回 false 表示光标不在表格内，此时不置脏、不重启定时器，
 * 行为与 Tab / Enter 放行默认逻辑一致。
 */
function onTableCommand(name: 'tableAddColumn' | 'tableRemoveRow'): void {
  openMenu.value = 'none'
  const label = name === 'tableAddColumn' ? '新增列' : '删除行'
  if (!view) {
    /*
     * 预览态编辑器实例是销毁的（`view === null`），命令无从施力。
     * 4.12：不可用要给明确反馈，不能静默无反应 —— 静默失败会被当成 bug。
     */
    pushToast(`请先切到编辑模式再${label}`, 'info')
    return
  }
  if (readOnly.value) {
    // 4.10：只读态不提供任何编辑入口；走到这里说明入口未屏蔽，仍要明确拒绝。
    pushToast('回收站中的笔记只读', 'info')
    return
  }
  const ok = runTableCommand(view, name)
  if (!ok) {
    /*
     * 光标不在表格单元格内。这是 Obsidian Advanced Tables 的口径：
     * 命令可用但上下文不符时给一条通知，而不是什么都不发生 ——
     * 否则用户会反复点、以为功能坏了。
     */
    pushToast(`光标需位于表格单元格内才能${label}`, 'info')
    return
  }
  syncPreview()
  scheduleStats()
  dirty.value = true
  markDirty()
  if (autoPaused) {
    // 5.17.2：暂停期间停的是发请求，不是落盘（见 scheduleSave 同口径）。
    outbox.updateContent(uid.value, title.value, currentText())
    return
  }
  armTimer()
}

// ── 4.4.2.3 分屏 ──────────────────────────────────────────────────────

const splitRatio = ref(0.5)
const viewportWidth = ref(typeof window === 'undefined' ? 0 : window.innerWidth)
const degradeNotice = ref('')
const dragging = ref(false)

/**
 * 正文容器的实测宽度（`.body-main`，面板挤压后已经不含面板占位）。
 *
 * 【响应式修正】阅读宽度此前拿 **视口宽度** 判定，而第三列的实际宽度是
 * "视口 − 侧边栏 240 − 列表 320"（桌面），两者相差 560px。于是 1200px
 * 的窗口里第三列只有 640px，开关却按 1200 > 800 判成"窄栏" —— `.np-body`
 * 的 `max-width: 800px` 对 640px 的容器不产生任何约束，窄栏与铺满长得一模
 * 一样，按下去**没有任何可见变化**，这就是用户说的"展开为最大宽度、收缩为
 * 窄宽彻底乱套"。
 *
 * 判定必须基于**容器**：三栏里只有容器宽度才是正文真正能用的宽度，视口宽度
 * 是布局的输入、不是结果。容器宽度会随侧边栏折叠、面板开合、窗口缩放变化，
 * 故用 ResizeObserver 观察容器本身（观察容器 = 自动覆盖上述所有来源，
 * 不必为每个来源各挂一个监听）。
 *
 * 为什么是 ResizeObserver 而不是 `window.resize`：后者会在拖动窗口时每帧
 * 强制同步布局；前者只在目标元素尺寸真的变了时才回调，且自带批量合并。
 * 这是观察"某个元素尺寸"的唯一正确工具。
 */
/*
 * 【M3 第 4 批 · UI 修复】宽度判定换基准。
 *
 * 旧基准是 `.body-main` 的实测宽度。它在窄宽模式下被 `min(800px, 可用宽)` 夹住，
 * 于是**折叠两栏腾出来的那一段永远量不到** —— 折叠后可见宽明明变大了，程序却
 * 仍按旧的（较小的）值判定"舒适宽度不可达"，窄宽按钮继续禁用。
 *
 * 新基准是**分配给笔记区域的最大宽度**（= 可用宽）：
 *
 *     可用宽 = 盒子宽 − rail-shift
 *
 * 盒子宽由 ResizeObserver 量 `.body`（它在桌面端恒等于第三栏盒子 = 视口宽），
 * rail-shift 由 AppShell 经共享 ref 写入 —— 两者都是响应式的，折叠 / 缩放窗口
 * 都会立刻反映到可用宽上，进而决定"这一档给不给得起 800px 舒适宽度"。
 */
const boxWidth = ref(0)
/** 分配给笔记区域的最大（可见）宽度。窄宽 / 铺满两档都由它推导。 */
const availableWidth = computed(() => Math.max(0, boxWidth.value - railShiftPx.value))
let widthObserver: ResizeObserver | null = null

/**
 * 常量：容器窄到这个宽度以下时，工具栏改用精简排布。
 *
 * 560px 是这么来的：精简后常驻 6 个按钮（6×28 + 5×4 = 188px）+ 右侧四个
 * 模式 / 宽度按钮（4×28 = 112px）+ 分隔间距与两侧内边距，合计约 340px；
 * 留到 560px 才精简，是让 840–1080px 双栏下只有 440px 宽的第三列也能把
 * "六个常驻 + 右侧四个"排在一行里而不互相挤压。
 */
const TOOLBAR_COMPACT_PX = 560

/**
 * 【响应式修正】工具栏是否精简。
 *
 * 依据是**容器宽度**，不是视口宽度：第三列的实际宽度是"视口 − 侧边栏 − 列表"，
 * 840–1080px 双栏下它只有 280–520px；而 ≤ 840px 单列时编辑器反而占满整屏
 * （工具栏宽得很）。按视口判定会出现"窗口越窄、工具栏越宽"的荒唐结果 ——
 * 因为 ≤ 840px 时容器就等于视口。
 */
const toolbarCompact = computed(
  () => availableWidth.value > 0 && availableWidth.value < TOOLBAR_COMPACT_PX,
)

/**
 * 常量：容器窄到这个宽度以下时，工具栏改用**极简**排布（手机单列）。
 *
 * 480px 的来历是一次实测：390px 视口里"精简后"的 12 个按钮需要 408px，
 * 仍比容器宽 18px（见 `keepCore` 处的说明）。留到 480 才进入本档，是为了
 * 让 480–560px 这一小段仍走普通精简档 —— 那一档多留一个"任务列表"按钮，
 * 在 500px 上放得下（11 个按钮约 376px）。
 */
const TOOLBAR_PHONE_PX = 480

/** 极简档：容器窄于 480px（手机单列，或双栏下第三列被压到极窄）。 */
const toolbarPhone = computed(
  () => availableWidth.value > 0 && availableWidth.value < TOOLBAR_PHONE_PX,
)

/**
 * 某个命令按钮在当前容器宽度下是否常驻可见。
 *
 * 下拉触发器（标题 / 更多）不在此列 —— 它们各只占一个按钮位，且"更多"是
 * 所有被收起功能的唯一入口，任何一档下都不能消失。
 */
function cmdVisible(b: ToolButton): boolean {
  if (b.kind !== 'cmd') return true
  if (toolbarPhone.value) return b.keepCore === true
  if (toolbarCompact.value) return b.keep === true
  return true
}

/**
 * "更多"下拉的内容：精简态下把收起来的按钮**放进下拉**，而不是删掉。
 *
 * 收起按钮不等于删功能 —— 进了下拉，功能与快捷键一样不少，只是多点一下。
 * 顺序保持 4.4.2.2 的原始顺序（先被收起的六项，再原来的两项）。
 */
const moreItems = computed<CmdButton[]>(() => {
  if (toolbarPhone.value) {
    const folded = MAIN_BUTTONS.filter(
      (b): b is CmdButton => b.kind === 'cmd' && b.keepCore !== true,
    )
    return [...folded, ...MORE_BUTTONS]
  }
  if (toolbarCompact.value) {
    const folded = MAIN_BUTTONS.filter(
      (b): b is CmdButton => b.kind === 'cmd' && b.keep !== true,
    )
    return [...folded, ...MORE_BUTTONS]
  }
  return MORE_BUTTONS
})

/**
 * 预览区是否走舒适宽度窄栏（4.4.2.3 / 4.6）。
 *
 * 三个"铺满"条件，任一成立即放弃窄栏：
 *   · **分屏态**：每栏已经比窄栏还窄，再套 800px 上限只会更挤，还会与分隔条
 *     拖动互相打架（方案书 782 行：分屏取消该上限）；
 *   · **用户显式选了全屏**；
 *   · **容器 ≤ 窄宽设定**：窄栏没有意义，自动全屏（见 narrowWidth）。
 *
 * 最后一条按容器实测宽度判定（理由见 `availableWidth` 处）。
 */
const contentNarrow = computed(() => {
  if (mode.value === 'split') return false
  if (previewWide.value) return false
  return availableWidth.value > narrowWidth.value
})

/** 窄栏当前是否"有意义"：容器必须宽于窄宽设定，否则窄栏 = 铺满。 */
const narrowAvailable = computed(() => availableWidth.value > narrowWidth.value)

/**
 * 铺满态是否生效（供按钮高亮）。
 *
 * 【M3 第 4 批 · UI 修复】编辑态同样参与 —— 宽度缩放按钮编辑 / 预览同一口径，
 * 按钮的高亮态当然也要跟着编辑态走。只有**双栏模式**排除在外（它没有"居中窄栏"
 * 这一档，按钮本就不生效）。
 */
const previewFullOn = computed(() => mode.value !== 'split' && !contentNarrow.value)

/** 切换按钮的说明文案：不可用时说清为什么，而不是一个灰按钮。 */
const widthToggleTitle = computed(() => {
  if (mode.value === 'split') return '双栏模式两栏平分宽度，无需切换'
  if (!narrowAvailable.value) {
    return `当前可用宽度 ${Math.round(availableWidth.value)}px，未超过窄宽设定 ${narrowWidth.value}px，已是铺满显示`
  }
  return contentNarrow.value ? '切换为全屏宽度' : '切换为舒适宽度'
})

/** 4.4.2.3：分屏只在 ≥ 1440px 可用。 */
const splitAvailable = computed(() => viewportWidth.value >= SPLIT_MIN_VIEWPORT_PX)

/*
 * 【M3 第 4 批 · 响应式 · 第五轮】**列表列是否已同屏可见**。
 *
 * 4.2 / 4.4.4：双栏自 **600px** 起（Tablet Portrait），三栏自 1081px 起。
 * 只要列表那一列在屏幕上，"返回"就是多余的 —— 用户看得见列表，点一下就回去了。
 *
 * 判定必须用**视口宽度**而不是 `availableWidth`（容器宽度）：列表列是否显示由
 * 视口断点决定，与本栏被挤到多窄无关。用容器宽度会在"双栏但本栏很窄"时
 * 误判成单栏，把返回箭头又加回来。
 */
const listColumnVisible = computed(() => viewportWidth.value >= 600)

function setMode(m: Mode): void {
  if (m === 'split' && !splitAvailable.value) {
    // 自动降级必须**对用户可见**（4.4.2.3 明文）：1080–1440px 是最常见的桌面
    // 宽度，悄悄不给分屏会被当成 bug。
    degradeNotice.value = `当前窗口宽度 ${viewportWidth.value}px 不足，已切换为单栏；≥ ${SPLIT_MIN_VIEWPORT_PX}px 可使用分屏`
    mode.value = 'edit'
    return
  }
  degradeNotice.value = ''
  mode.value = m
}

/** 任一侧 < 420px 时自动降级为单栏（4.4.2.3）。 */
function checkSplitWidth(): void {
  if (mode.value !== 'split') return
  const w = availableWidth.value
  if (w === 0) return
  // 可用宽度 = 正文区宽 - 分隔条占位；两栏按比例分这剩下的部分。
  const avail = w - SPLIT_DIVIDER_PX
  const left = avail * splitRatio.value
  const right = avail * (1 - splitRatio.value)
  if (left < SPLIT_MIN_PANE_PX || right < SPLIT_MIN_PANE_PX) {
    degradeNotice.value = `分屏后每栏需 ≥ ${SPLIT_MIN_PANE_PX}px，当前窗口宽度不足，已切换为单栏`
    mode.value = 'edit'
  }
}

/*
 * 【M3 第 4 批 · 二次审查】resize 用 `requestAnimationFrame` 合并。
 *
 * 拖拽窗口时 resize 每帧都来，而回调里写 `viewportWidth`（ref）会触发一次响应式
 * 更新链（`splitAvailable` 重算、模板重渲染）。一帧内来多次时，除最后一次外的
 * 更新全是白做的。rAF 合并后每帧至多算一次，与 4.14 的"每帧至多算一次"同口径。
 */
let resizeRaf = 0

function onResize(): void {
  if (resizeRaf !== 0) return
  resizeRaf = window.requestAnimationFrame(() => {
    resizeRaf = 0
    doResize()
  })
}

function doResize(): void {
  viewportWidth.value = window.innerWidth
  /*
   * 【第十一轮】视口变化后重测选区坐标：`selRect` 是视口坐标快照，
   * 窗口一改，正文的位置（也常连带行宽与换行）就变了，浮层必须跟过去。
   */
  requestAnchor()
  if (mode.value === 'split' && !splitAvailable.value) {
    degradeNotice.value = `当前窗口宽度 ${viewportWidth.value}px 不足，已切换为单栏；≥ ${SPLIT_MIN_VIEWPORT_PX}px 可使用分屏`
    mode.value = 'edit'
    return
  }
  checkSplitWidth()
  /*
   * 【第二十八轮 · CDP 实测缺陷】视口/断点一变，预览容器可能整体重建，而
   * `outlineVisible` 仍是 true ⇒ 没有 watch 会去补挂滚动监听，高亮从此定住
   * 不动（实测：1600→1120 后三档滚动恒停在第 0 项，切一次标签才恢复）。
   * 等这一帧 DOM 落定后核对一次容器，换了就重挂。
   */
  window.requestAnimationFrame(() => ensureOutlineTracking())
}

function onDividerDown(e: PointerEvent): void {
  dragging.value = true
  const el = e.currentTarget as HTMLElement | null
  el?.setPointerCapture?.(e.pointerId)
  // 见 onDividerMove 处的说明：容器矩形在这里量一次，拖动期间复用。
  const r = bodyEl.value?.getBoundingClientRect()
  dragRect = r && r.width > 0 ? { left: r.left, width: r.width } : null
  //
  // 【第七轮性能】pointermove / pointerup 只在**拖动期间**挂：挂成全局常驻时，
  // 鼠标在页面上每移动一个像素都会进一次回调（哪怕用户只是在读文档），而
  // onDividerMove 里第一行就是 `if (!dragging) return`。按需挂接后这条判断
  // 连同事件本身的开销一起消失。
  window.addEventListener('pointermove', onDividerMove)
  window.addEventListener('pointerup', onDividerUp)
}

/*
 * 【M3 第 4 批 · 性能 · 第四轮】拖拽期间的两处开销，一并去掉。
 *
 * **① 布局抖动（layout thrash）**：原实现每次 pointermove 都
 * `bodyEl.getBoundingClientRect()`。而上一帧刚写过 `splitRatio`（改了分栏的
 * flex-basis），样式是脏的 —— 于是这次读会**强制浏览器同步完成一次布局**。
 * 指针事件的触发频率高于帧率（高刷屏可达 120–240 Hz），等于每帧做多次
 * 强制布局，这正是拖拽"发涩"的成因。
 *
 * 改法：**矩形在 pointerdown 时量一次**。拖动过程中分栏容器的位置与尺寸
 * 是固定的（变的是内部两栏的比例），缓存完全安全。
 *
 * **② 每事件一次响应式更新**：`splitRatio.value = ...` 是 ref 写入，会触发
 * 重渲染。一帧内来 3 个 pointermove 就渲染 3 次，其中 2 次是白做的。
 * 用 rAF 合并，每帧至多更新一次（与 resize 的处理同口径）。
 */
let dragRect: { left: number; width: number } | null = null
let dragRaf = 0
let dragRatio = 0

function onDividerMove(e: PointerEvent): void {
  if (!dragging.value || !dragRect || dragRect.width === 0) return
  const ratio = (e.clientX - dragRect.left) / dragRect.width
  dragRatio = Math.min(SPLIT_MAX_RATIO, Math.max(SPLIT_MIN_RATIO, ratio))
  if (dragRaf !== 0) return
  dragRaf = window.requestAnimationFrame(() => {
    dragRaf = 0
    splitRatio.value = dragRatio
  })
}

function onDividerUp(): void {
  dragging.value = false
  window.removeEventListener('pointermove', onDividerMove)
  window.removeEventListener('pointerup', onDividerUp)
  // 收尾：把最后一次 rAF 里还没落下去的比例补写，否则松手瞬间会回跳一帧。
  if (dragRaf !== 0) {
    window.cancelAnimationFrame(dragRaf)
    dragRaf = 0
    splitRatio.value = dragRatio
  }
  dragRect = null
}

// ── 分屏同步滚动（5.6 / 4.4.2.3）──────────────────────────────────────
//
// 双向映射按 data-line：编辑器取可视区顶部所在行 → 预览区找 ≤ 该行的最后一个
// `[data-line]` 节点；反向同理。用行号而不是"滚动比例"，是因为编辑区与渲染区
// 的高度并不成比例（一个代码块源码 3 行、渲染后 20 行）。

/**
 * 同步闸：**来源标记 + 时间戳**。
 *
 * 【第十六轮】原实现是 `syncLock = true` + `requestAnimationFrame(() => syncLock = false)`。
 * 它挡不住乒乓：程序化写 `scrollTop` 后，对侧的 scroll 事件在**下一帧才派发**
 * （浏览器滚动事件是异步的），而 rAF 早已把锁释放 —— 于是"编辑→预览→编辑"
 * 无限往返，两侧互相当对方的锚，且 `y: 'start'` 与用户位置每轮都有 -8px 级
 * 偏差，**永远收敛不了**：实测双栏下滚轮滚到底被拉回中途（max=3462 停在
 * 2963）并持续微抖，正是用户报的"双栏预览模式不稳定"。
 *
 * 【第十九轮】再补一层：布尔闸会把**同侧连续滚动**一起挡掉（写入后 120ms 内
 * 用户继续滚也不更新，预览滞后最多 8 帧）。改为记录 `syncSource`：只有"对侧
 * 回显"被抑制，同侧事件一律放行 —— 回显（我们写出来的那次滚动）仍被挡住，
 * 乒乓不会回来，而连续滚动不再有可见滞后。
 *
 * 时间戳闸覆盖"写入后 120ms 内对侧派发的所有 scroll 事件"（一帧 16ms +
 * CM6 的 measure 调度，120ms 足够走完一次同步写入）。代价：闸内用户在对侧的
 * 输入被忽略一次 —— 120ms 相对一次连续滚动的第一帧，用户不可感知。
 */
let syncUntil = 0
/** 最后一次写入方：'editor' | 'preview'。只用于抑制对侧回显。 */
let syncSource = ''
let syncEls: { editor: HTMLElement; preview: HTMLElement } | null = null

/**
 * 预览区 `[data-line]` 节点的**快照**。
 *
 * 【第七轮性能】原实现在每个 scroll 事件里 `querySelectorAll('[data-line]')`
 * 再 `Array.from(...)`。滚动是每帧一次的高频事件，而这份节点列表只在**渲染
 * 结果**变化时才变 —— 长文滚动时等于每帧做一次全量子树查询 + 一次数组分配。
 * 改为渲染结束后（`@rendered` → attachSync）快照一次，滚动回调只读缓存。
 */
let lineNodes: HTMLElement[] = []

/*
 * 【M3 第 4 批 · 性能 · 第三轮】同步滚动的**连续性游标**。
 *
 * 两个滚动回调都在 `lineNodes` 里线性扫描定位（带 break，最坏 O(n)）。
 * 长文（几千个 `data-line` 节点）滚到末尾时，一次 scroll 就要扫几千个节点
 * 的 `getBoundingClientRect()` —— 而这发生在**每一帧**。
 *
 * 改用"上次命中位置附近起搜"：滚动是连续的，相邻两次的目标位置几乎总是
 * 相邻或只差几行，从 `lastLineIdx` 向前后线性走，平均 O(1)。
 *
 * 之所以**不改成二分查找**：二分要求节点 top 严格单调，而 markdown 正文里
 * 脚注、图注、`position` 类内联样式都可能破坏单调性，届时二分会静默定位到
 * 错误的行（比慢更糟 —— 错是用户能感知的）。线性 + 游标不引入任何正确性假设，
 * 最坏情况退化为全扫，与修复前等价，不会更差。
 */
let lastLineIdx = 0

function snapshotLineNodes(): void {
  const pv = syncEls?.preview
  lineNodes = pv ? Array.from(pv.querySelectorAll<HTMLElement>('[data-line]')) : []
  lastLineIdx = 0
}

/**
 * 从 `lastLineIdx` 起搜索，返回**最后一个**满足 `pred` 的节点下标；
 * 完全没命中返回 -1（调用方按各自语义回落）。
 *
 * 先向后推进（`start` 本身满足时，命中段就在它后面），再向前退
 * （`start` 本身不满足时，目标在它前面）。两段都在第一个不满足处停，
 * 与修复前"遇到第一个不满足就 break"的语义一致。
 */
function scanLineNodes(pred: (node: HTMLElement) => boolean): number {
  const n = lineNodes.length
  if (n === 0) return -1
  const start = Math.min(Math.max(lastLineIdx, 0), n - 1)
  let hit = -1
  for (let i = start; i < n; i++) {
    if (!pred(lineNodes[i]!)) break
    hit = i
  }
  if (hit === -1) {
    for (let i = start - 1; i >= 0; i--) {
      if (pred(lineNodes[i]!)) {
        hit = i
        break
      }
    }
  }
  if (hit !== -1) lastLineIdx = hit
  return hit
}

/**
 * 第十九轮：**源映射插值同步**（行业标准做法，替换原"节点锚定阶跃"）。
 *
 * 旧实现的问题（用户报"编辑区滚动时预览区的内容没有跟着动"）：它只在编辑器
 * 顶部行跨过某个 `[data-line]` 节点边界时，才把该节点**整体对齐**到预览顶部
 * —— 锚点之间预览**完全静止**，跨锚点时**整段跳**。实测 1600 档：编辑器从
 * 0 滚到 2400px，预览只在 59 与 661 两档之间跳了两次，中途纹丝不动。
 * 根因是锚点密度远低于滚动粒度（一篇 160 行的笔记只有 16 个 data-line 节点）。
 *
 * 行业口径（VS Code markdown preview 的 source-map 同步、Markdown Preview
 * Enhanced、mdsync 同款）：以源码行 ↔ 渲染元素做**分段线性插值**——
 *   · 编辑器视口顶落在源行 L：找预览里 L 前后的两个锚点块 B、A；
 *   · frac = (编辑器视口顶的文档高 − B 的文档高) / (A − B)；
 *   · 预览位置 = pB + frac × (pA − pB)（pX = 节点在预览内容里的顶边）。
 * 锚点处严格对齐、锚点之间连续跟随，两端（编辑器顶 ↔ 预览顶、编辑器底 ↔
 * 预览底）由虚拟锚点兜住。代价是每次同步多两次高度树查询（O(log n)，
 * 不碰 DOM），比原来的阶跃实现还便宜 —— 原来每次都用 `posAtCoords`
 * （要走 DOM 坐标映射，CM6 作者明确比 `lineBlockAtHeight` 贵一个量级）。
 *
 * 文档坐标 ↔ scrollTop 的关系是**实测**出来的（第十九轮探针，勿凭感觉改）：
 * `documentTop = 滚动容器客户区顶 − scrollTop + 上内边距`，故
 * "视口顶部的文档高" = `scrollTop − documentPadding.top`，反过来
 * 要把文档高 y 放到视口顶部就是 `scrollTop = y + documentPadding.top`。
 */
/** 节点在滚动内容里的顶边（与 scrollTop 同一坐标系）。 */
function nodeContentTop(el: HTMLElement, pv: HTMLElement, pvTop: number): number {
  return el.getBoundingClientRect().top - pvTop + pv.scrollTop
}

/** 源行号 → 该行所在块顶边的**文档高度**（高度树二分，O(log n)）。 */
function lineDocTop(v: NonNullable<typeof view>, lineNo: number): number {
  const n = Math.min(Math.max(1, Math.trunc(lineNo)), v.state.doc.lines)
  return v.lineBlockAt(v.state.doc.line(n).from).top
}

function syncEditorToPreview(): void {
  const v = view
  const pv = syncEls?.preview
  if (!v || !pv) return
  const sc = v.scrollDOM
  const pvRect = pv.getBoundingClientRect()
  const pvTop = pvRect.top
  const pvMax = pv.scrollHeight - pv.clientHeight
  // 视口顶部对应的文档高度（ clamp 防 −padding 的负值）。
  const yTop = Math.max(0, sc.scrollTop - v.documentPadding.top)
  const nodes = lineNodes

  if (nodes.length === 0) {
    // 没有任何 data-line 锚点（理论上不会）：退化为比例同步兜底，
    // 至少"大体跟着动"，好过完全不动。
    const stMax = sc.scrollHeight - sc.clientHeight
    pv.scrollTop = stMax > 0 ? (sc.scrollTop / stMax) * pvMax : 0
    return
  }

  // 视口顶部所在块 → 源行号（与大纲高亮同一条链路，不另起一套）。
  const block = v.lineBlockAtHeight(yTop)
  const line = v.state.doc.lineAt(block.from).number
  const idx = scanLineNodes((el) => Number(el.getAttribute('data-line')) <= line)
  const B = idx === -1 ? null : nodes[idx]!
  const A = idx + 1 < nodes.length ? nodes[idx + 1]! : null

  const yB = B ? lineDocTop(v, Number(B.getAttribute('data-line'))) : 0
  const pB = B ? nodeContentTop(B, pv, pvTop) : 0
  let yA: number
  let pA: number
  if (A) {
    yA = lineDocTop(v, Number(A.getAttribute('data-line')))
    pA = nodeContentTop(A, pv, pvTop)
  } else {
    // 尾虚拟锚点：编辑器滚到底 ↔ 预览滚到底（否则最后一章永远对不齐）。
    yA = sc.scrollHeight - sc.clientHeight
    pA = pvMax
  }
  const span = yA - yB
  const frac = span > 0 ? Math.min(1, Math.max(0, (yTop - yB) / span)) : 1
  pv.scrollTop = Math.max(0, Math.min(pB + frac * (pA - pB), pvMax))
  syncUntil = performance.now() + 120
  syncSource = 'editor'
}

function syncPreviewToEditor(): void {
  const v = view
  const pv = syncEls?.preview
  if (!v || !pv) return
  const sc = v.scrollDOM
  const pvRect = pv.getBoundingClientRect()
  const pvTop = pvRect.top
  const stMax = sc.scrollHeight - sc.clientHeight
  const yP = pv.scrollTop
  const nodes = lineNodes

  if (nodes.length === 0) {
    const pvMax = pv.scrollHeight - pv.clientHeight
    sc.scrollTop = pvMax > 0 ? (yP / pvMax) * stMax : 0
    syncUntil = performance.now() + 120
    syncSource = 'preview'
    return
  }

  const idx = scanLineNodes((el) => nodeContentTop(el, pv, pvTop) <= yP)
  const B = idx === -1 ? null : nodes[idx]!
  const A = idx + 1 < nodes.length ? nodes[idx + 1]! : null

  const pB = B ? nodeContentTop(B, pv, pvTop) : 0
  const pA = A ? nodeContentTop(A, pv, pvTop) : pv.scrollHeight - pv.clientHeight
  const yB = B ? lineDocTop(v, Number(B.getAttribute('data-line'))) : 0
  const yA = A ? lineDocTop(v, Number(A.getAttribute('data-line'))) : stMax
  const span = pA - pB
  const frac = span > 0 ? Math.min(1, Math.max(0, (yP - pB) / span)) : 1
  // 手动写 scrollTop，**不用 scrollIntoView effect**：effect 滚动会被 CM6 的
  // 粘底机制在视口切换中间态 clamp（第十七轮实测 3430→1214），且会连动编辑器
  // 外的祖先容器。公式 = 目标文档高 + 上内边距（第十九轮探针实测）。
  sc.scrollTop = Math.max(0, Math.min(yB + frac * (yA - yB) + v.documentPadding.top, stMax))
  syncUntil = performance.now() + 120
  syncSource = 'preview'
}

/**
 * 同步写入合并到**一帧一次**。
 *
 * 滚动事件每帧可来多次（尤其触控板/惯性），而每次同步要读 4 个 rect + 3 次
 * 高度树查询。合并后一帧最多一份读写，且读全部先于写，不会在回调里反复
 * 触发同步布局。代价是预览比编辑器晚至多一帧（16ms），不可感知。
 */
let syncRaf = 0
let syncDir: 'editor' | 'preview' = 'editor'
function scheduleSync(dir: 'editor' | 'preview'): void {
  syncDir = dir
  if (syncRaf !== 0) return
  syncRaf = window.requestAnimationFrame(() => {
    syncRaf = 0
    if (syncDir === 'editor') syncEditorToPreview()
    else syncPreviewToEditor()
  })
}

function editorScrolled(): void {
  if (mode.value !== 'split' || !view || syncEls === null) return
  // 只抑制"对侧回显"：刚被预览拖动过就不回写（乒乓），自己连续滚动一律放行。
  if (performance.now() < syncUntil && syncSource === 'preview') return
  scheduleSync('editor')
}

function previewScrolled(): void {
  if (mode.value !== 'split' || !view || syncEls === null) return
  if (performance.now() < syncUntil && syncSource === 'editor') return
  scheduleSync('preview')
}

function detachSync(): void {
  if (syncRaf !== 0) {
    window.cancelAnimationFrame(syncRaf)
    syncRaf = 0
  }
  if (!syncEls) return
  syncEls.editor.removeEventListener('scroll', editorScrolled)
  syncEls.preview.removeEventListener('scroll', previewScrolled)
  syncEls = null
  lineNodes = []
  syncSource = ''
  syncUntil = 0
}

/** 预览渲染完成后再挂：此时 `[data-line]` 节点才存在。 */
function attachSync(): void {
  if (mode.value !== 'split' || !view) return
  detachSync()
  const pv = previewRef.value?.rootEl()
  const sc = view.scrollDOM
  if (!pv || !sc) return
  sc.addEventListener('scroll', editorScrolled, { passive: true })
  pv.addEventListener('scroll', previewScrolled, { passive: true })
  syncEls = { editor: sc, preview: pv }
  snapshotLineNodes()
}

// ── 5.13.1 / 5.17.2 Ctrl+S ────────────────────────────────────────────
//
// 暂缓态下按保存要的是"一个明确答复"（5.17.2 原文），不得静默点击。

async function onSaveShortcut(): Promise<void> {
  if (status.value.state === 'deferred') {
    pushToast('正在尝试重新连接…')
    // probeNow 会把退避计时重置为 1 s（5.17.2）。
    const ok = await probeNow()
    pushToast(
      ok ? '已恢复，正在保存改动' : '仍无法连接，改动已保存在本地',
      ok ? 'info' : 'error',
      ok ? null : () => void probeNow(),
    )
    return
  }
  await doSave(true)
}

function onKeydown(e: KeyboardEvent): void {
  if ((e.ctrlKey || e.metaKey) && (e.key === 's' || e.key === 'S')) {
    e.preventDefault()
    void onSaveShortcut()
  }
}

let prevHandlers: save.SaveHandlers | null = null
let unsetBackup: (() => void) | null = null

onMounted(async () => {
  // 【M3 第 6 批】命令总线监听（首次挂载时挂上；KeepAlive 停用/激活的
  // 挂摘见下方 onActivated / onDeactivated 那一对）。
  window.addEventListener('gnote:command', onEditorCommand)
  window.addEventListener('gnote:right-drawer', onRightDrawer)
  // 5.13.2：打字机模式开关存 `preferences.typewriter_mode`（跨设备同步）。
  // 取不到就按默认关闭，不阻断编辑器渲染 —— 与列表页取 `list_view_mode` 同一口径。
  // 【第六十一轮】同一次请求顺带把排版四项应用一遍：启动期那次 `loadTypography`
  // 有可能比编辑器晚到（深链直开 /note/xxx 时尤其明显），这里补一次幂等调用，
  // 代价是零（都是同一批 `setProperty`）。
  void (async () => {
    try {
      const res = await api.get<{ typewriter_mode?: boolean } & TypographyPrefs>(
        '/api/preferences',
      )
      if (res?.typewriter_mode === true) typewriterOn.value = true
      if (res) applyTypography(res)
    } catch {
      // 偏好取不到 → 关闭。
    }
  })()

  unsub = subscribe((s) => {
    status.value = s
    // 每次状态广播都尝试同步基准——flush 成功后连接层只会 setState('synced')，
    // 编辑器若不跟进就会在下一次自动保存时拿旧 version 撞 409。
    adoptBaseline()
    applyAutoPause(s)
  })
  // 编辑器页接管冲突处理（三个出口需要操作编辑器内容，App 根级做不到）。
  // **必须保存并交还上一组**：否则离开编辑器后 onConflict 仍指向已销毁组件，
  // 列表页触发 flush 冲突时表现为"卡在队列里但没有任何弹窗"。
  prevHandlers = save.setSaveHandlers({
    conflict: async (p) => {
      conflict.value = p
    },
    orphan: (orphanUid, t) => {
      /*
       * 【第五十九轮】**不再关编辑区、不再清脏标记、不再删草稿。**
       *
       * 原来的四步处置里，第 ③④ 步（关标签 + 让出编辑区 + dirty=false）与
       * "绝不静默丢弃"是反着的：
       *   · 关掉编辑区 = 用户连手动复制正文都来不及；
       *   · dirty=false = 卸载/隐藏时不会再落草稿；
       *   · 而 save.ts 那一侧还 dequeue 了（连 localStorage 草稿一起删）——
       *     注释写着"内容由草稿兜底"，代码却在删草稿。
       *
       * 现在只有一件事要做：**明确告知 + 停自动保存 + 把内容留住**。后续每次
       * 击键仍会走 `scheduleSave` 的 autoPaused 分支写进草稿（`updateContent`），
       * 所以继续打字也不会丢。去向由顶部红色状态条上的三个出口交给用户决定：
       * 另存为新笔记 / 复制正文 / 下载 .md。
       */
      pushToast(
        `《${t || '未命名笔记'}》已在别处删除或移入回收站，这段改动存不回原处。` +
          '内容已完整保留，可在顶部红色状态条里「另存为新笔记」或复制走。',
        'error',
      )
      autoPaused = true
      if (timer !== null) {
        clearTimeout(timer)
        timer = null
      }
      // 若此刻编辑区装的正是这篇，把它的最新正文再落一次草稿（双保险）。
      if (orphanUid === uid.value) {
        outbox.updateContent(orphanUid, title.value, currentText())
      }
    },
  })
  // 5.17.4 / 4.12：quota 与 disk_full 时的两个备份出口需要当前正文，
  // 而连接状态条拿不到它，故在此登记提供方，卸载时注销。
  unsetBackup = setBackupProvider(() => ({ title: title.value, content: currentText(), uid: uid.value }))

  window.addEventListener('keydown', onKeydown)
  // 沉浸阅读的键盘出口（`Esc`）。用**捕获阶段**：CM6 自己也吃 Esc（关闭补全、
  // 结束多选），冒泡阶段会先被它处理掉，沉浸态反而退不出来。
  window.addEventListener('keydown', onImmersiveKey, true)
  window.addEventListener('resize', onResize)
  syncDesktop()
  window.addEventListener('resize', syncDesktop)
  //
  // 容器宽度：观察会**立即回调一次**当前尺寸，故不必等第一次 resize 才有值
  // （否则首屏预览会先铺满、下一帧才收成窄栏，看起来像闪了一下）。
  // 回调里丢掉 0（组件被 KeepAlive 缓存时容器会退出布局、报告 0宽）——
  // 否则切走一次再回来，预览宽度会先塌成 0 再弹回。
  if (bodyEl.value) {
    boxWidth.value = bodyEl.value.clientWidth
    widthObserver = new ResizeObserver((entries) => {
      const w = entries[0]?.contentRect.width ?? 0
      // 丢掉 0（KeepAlive 缓存时容器退出布局会报告 0 宽），且**只在真变时**做事：
      // 宽度一变，CM6 会把整个高度树作废重估（换行行高全变，view/dist 里
      // `oracle.refresh` → `HeightMap.empty().applyChanges`），懒测量的颤抖
      // 会回来 —— 故重新做一次全量测量（第十六轮）。
      if (w > 0 && w !== boxWidth.value) {
        boxWidth.value = w
        scheduleHeightWarmUp()
      }
    })
    widthObserver.observe(bodyEl.value)
  }
  // 下面三个都要等 `note` 就绪（onMounted 里 load() 可能还没回来），
  // 故统一由下面的 watch(note) 驱动，此处不再直接调。

  await load()
  consumeEditIntent()
  docText = note.value?.content ?? ''
  if (mode.value !== 'preview') {
    await nextTick()
    buildEditor()
  }
  // 5.6 跳转协议：直接打开（或刷新）带 `?line=` 的链接时也要定位到该行。
  await nextTick()
  applyLineJump()
})

// 模式切换：进预览销毁（内容存 docText），回编辑重建（内容灌回去）。
// 缺这段时切回编辑会出现「正文没了、编辑框也没了」，只能返回首页重进。
watch(mode, async (m) => {
  if (m === 'preview') {
    // 进预览前先把未保存改动落盘（必须在 destroy 之前，currentText 依赖 view）。
    // 换篇也会走到这里（`setMode('preview')`），那时 uid 已是新一篇，故显式
    // 指定"编辑区当前这一篇"（见 doSave 的 targetUid 说明）。
    if (dirty.value && !readOnly.value) await doSave(false, note.value?.uid)
    detachSync()
    destroyEditor()
    return
  }
  // edit ↔ split 之间也要**销毁后重建**：宿主 div 随分支切换被卸载重建，
  // 而 view 仍持有已销毁的旧节点 —— 不重建会表现为"切到分屏后编辑器不见了"。
  destroyEditor()
  await nextTick()
  buildEditor()
  if (m === 'split') {
    await nextTick()
    checkSplitWidth()
    attachSync()
  }
})

// 4.4.1 / 4.4.4：容器切走时编辑器**保持挂载不销毁**（KeepAlive），因此走的是
// `deactivated` 而不是 `unmounted`。
//
// 【第二轮审查补录】加了 KeepAlive 之后，从编辑器切到空态（或将来切到任务 /
// 看板 / 日历 / 图谱）时 `onBeforeUnmount` **不会触发**，卸载时的那次 flush
// 也就不会发生。而 5.2 规定"切换笔记时立即 flush"—— 少这一拍就会出现
// "切走了、改动还在本地没进服务端"。
//
// 故这里把 flush 独立成一个函数，两个时机都调。
function flushOnLeave(): void {
  if (timer !== null) {
    clearTimeout(timer)
    timer = null
    // 同上：路由可能已经变过，目标取"编辑区里装着的那篇"（`note.value.uid`）。
    if (dirty.value && !readOnly.value && note.value) void doSave(false, note.value.uid)
  }
}

onDeactivated(flushOnLeave)

/*
 * 【M3 第 6 批】命令总线监听的**挂摘必须与 KeepAlive 的激活态同步**。
 *
 * 编辑器被 KeepAlive 缓存时 `onBeforeUnmount` **不会触发**（组件没卸载，
 * 只是停用）。若监听只在卸载时摘除，那么"切到任务视图再按命令面板里的
 * '显示大纲'"会作用在一个**不可见的编辑器**上 —— 面板状态被改了，用户
 * 却什么都没看到，还以为命令坏了。
 *
 * 故挂摘成对放在 `onActivated` / `onDeactivated`，与 `flushOnLeave` 同一口径。
 */
onActivated(() => {
  window.addEventListener('gnote:command', onEditorCommand)
  window.addEventListener('gnote:right-drawer', onRightDrawer)
})
onDeactivated(() => {
  window.removeEventListener('gnote:command', onEditorCommand)
  window.removeEventListener('gnote:right-drawer', onRightDrawer)
})

/*
 * 4.3.6：双击切换的**挂载点**是正文宿主（CM6 的 `.cm-host` 或预览容器）。
 *
 * 它不能挂在 `onMounted`：换篇 / 切模式时宿主会被卸载重建（CM6 实例随之
 * 重建），旧的监听挂在死节点上 —— 表现为"换一篇之后双击失效"。故跟着
 * 模式变化重挂一次。
 */
watch(mode, () => {
  window.setTimeout(attachDoubleTap, 0)
})

/*
 * 【第二十一轮 · 真实缺陷】**首次进入也必须挂一次**。
 *
 * 之前只有上面那个 `watch(mode)`。而冷启动打开一篇笔记是直接进预览 / 编辑的，
 * mode 从头到尾没变过 ⇒ 回调一次都不触发 ⇒ 双击手势在**整个首次会话里**都是
 * 死的。用户双击正文没反应，控制台干干净净，最难查的一类问题。
 * 放在 mounted 后一拍：宿主 `.body-main` 要等首帧渲染完才在 DOM 里。
 */
onMounted(() => {
  window.setTimeout(attachDoubleTap, 0)
})

onBeforeUnmount(() => {
  unbindDoubleTap?.()
  unbindDoubleTap = null
  window.removeEventListener('gnote:command', onEditorCommand)
  // 切换笔记 / 离开编辑器：**立即 flush 这一拍**，不得 clearTimeout 了事
  // （1153 明确"切换笔记时立即 flush"）。草稿虽已落盘，但 flush 能让内容
  // 当场进服务端，避免"明明保存了却要等下次打开才恢复"的困惑。
  // doSave 依赖 view.state 取值，必须在 destroy 之前完成派发。
  flushOnLeave()
  unsub?.()
  if (prevHandlers) {
    save.setSaveHandlers(prevHandlers)
    prevHandlers = null
  }
  unsetBackup?.()
  unsetBackup = null
  window.removeEventListener('keydown', onKeydown)
  window.removeEventListener('keydown', onImmersiveKey, true)
  window.removeEventListener('gnote:right-drawer', onRightDrawer)
  window.removeEventListener('resize', syncDesktop)
  window.removeEventListener('resize', onResize)
  if (resizeRaf !== 0) {
    window.cancelAnimationFrame(resizeRaf)
    resizeRaf = 0
  }
  cancelHeightWarmUp()
  if (anchorRaf !== 0) {
    cancelAnimationFrame(anchorRaf)
    anchorRaf = 0
  }
  // 观察器挂在 DOM 元素上，不随组件卸载消失 —— 不断开会泄漏整棵子树。
  widthObserver?.disconnect()
  widthObserver = null
  // 拖动中被卸载时也要摘掉（正常路径由 onDividerUp 摘）。
  window.removeEventListener('pointermove', onDividerMove)
  window.removeEventListener('pointerup', onDividerUp)
  detachSync()
  stopStats()
  // 必须在 view.destroy() **之前**：destroy 之后 scrollDOM 随之失效，
  // 摘不掉的就是一个挂在死节点上的监听。
  detachOutlineTracking()
  view?.destroy()
  view = null
  viewSeq.value++
})

watch(readOnly, (ro) => {
  if (view) view.dispatch({ effects: [] })
  // 只读态下停止自动保存（4.10 补充）。
  if (ro && timer !== null) {
    clearTimeout(timer)
    timer = null
  }
})

/**
 * 「已保存」是**瞬时**提示：约 2 s 后淡出为空白（4.4.2.4 / 手动 2 判据）。
 *
 * 而不淡出会让它永久占据状态栏，与"未保存"无法区分——用户看不出这次是
 * 保存成功了还是又变脏了。反过来「未保存」**必须常驻**（同判据），因此
 * 只有 synced 参与淡出。
 */
const syncedFlash = ref(false)
let flashTimer: number | null = null

watch(
  () => status.value.state,
  (s) => {
    if (flashTimer !== null) {
      clearTimeout(flashTimer)
      flashTimer = null
    }
    if (s !== 'synced') {
      syncedFlash.value = false
      return
    }
    syncedFlash.value = true
    flashTimer = window.setTimeout(() => {
      syncedFlash.value = false
      flashTimer = null
    }, 2000)
  },
)

onBeforeUnmount(() => {
  if (flashTimer !== null) {
    clearTimeout(flashTimer)
    flashTimer = null
  }
})

/**
 * 【第十七轮】最后一次**服务端确认落库**的时刻。
 *
 * 用户问："浏览器提示已保存时，是真实反映了服务器数据保存情况吗？还是虚报？"
 * 现有链路只在 2xx 之后才出队 + `setState('synced')`（第五十九轮修掉了历史上
 * `return true` 的虚报），所以状态本身不虚报；但状态栏只有一个 2 s 就淡出的
 * "已保存"，既没有时间锚点、也没说明依据什么，用户完全无从核对。
 *
 * 行业口径（Notion 的 Saved / Apple Notes 的"上次编辑时间" / Google Docs 的
 * "所有更改已保存"）都给可核对的时间。这里把时间戳绑在 `save.save()` 返回
 * true 且快照已出队的同一拍（即服务端 2xx），不做任何本地猜测。
 */
const lastSavedAt = ref<number | null>(null)

/** HH:MM 绝对时刻：相对时间会随渲染漂移，不方便与版本历史的时间戳核对。 */
function fmtSavedClock(ts: number): string {
  const d = new Date(ts)
  return `${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`
}

/** hover 可读完整时间；"已保存"淡出后它仍在 DOM，仍是唯一的常驻核对入口。 */
const statusHint = computed(() => {
  if (status.value.state !== 'synced' || !lastSavedAt.value) return '保存状态'
  const full = new Date(lastSavedAt.value).toLocaleString('zh-CN')
  return `服务端已确认写入 · ${full}（点版本号可查看服务端版本历史）`
})

function statusText(): string {
  const s = status.value
  if (s.state === 'synced') {
    return lastSavedAt.value ? `已保存 · ${fmtSavedClock(lastSavedAt.value)}` : '已保存'
  }
  if (s.state === 'saving') return '正在保存…'
  // 常驻，不淡出：这是"有改动没落库"的告警，必须一直可见。
  if (s.state === 'dirty') return '未保存'
  if (s.state === 'conflict') return '版本冲突 · 点击解决'
  if (s.state === 'deferred') {
    return s.pending > 0 ? `暂缓保存 · ${s.pending} 项待保存` : '暂缓保存'
  }
  if (s.state === 'error') return '无法保存'
  return ''
}

/** synced 且已过淡出窗口 → 透明（文字仍在 DOM 中，靠 opacity 过渡淡出）。 */
const stDim = computed(() => status.value.state === 'synced' && !syncedFlash.value)

/** 4.4.2.4：`error` 态必须给出两个备份出口（5.17.4）。 */
const showBackup = computed(() => status.value.state === 'error')

async function onCopyBody(): Promise<void> {
  const ok = await copyContent()
  pushToast(ok ? '正文已复制到剪贴板' : '复制失败，请手动选中正文复制', ok ? 'info' : 'error')
}

function onDownloadBody(): void {
  const ok = downloadMarkdown()
  pushToast(ok ? '已下载 .md 文件' : '下载失败，请手动复制正文', ok ? 'info' : 'error')
}

const imageSizes = computed(() => imageSizesOf(note.value?.metadata))

// ─────────────────────────────────────────────────────────────────────────
// ── 4.4.2.1 桌面端面包屑 ──────────────────────────────────────────────
//
// 【第 15 章第三轮审查补录 · M3.3 第 3 批】4.4.2.1 的标题栏表格第一行是
// "返回 / 面包屑"，并写明：**桌面端**用面包屑 `笔记本 / 文件夹 / …`
// （`GET /api/folders/:id/path`），点击任一段跳该文件夹列表；**移动端**才是
// 返回箭头。此前只实现了返回箭头一种形态 —— 桌面端看不到"这篇笔记在哪个
// 文件夹里"。
const crumbs = ref<{ id: number; name: string }[]>([])
/** > 1080px 视为桌面端（4.2 断点），与 4.4.4 的侧边栏形态判定同一口径。 */
const isDesktop = ref(true)
/**
 * 【第五十轮】标题栏是否宽到能放下**全部五个**图标按钮（≥ 900px）。
 *
 * 量出来的事实：五个 `.flag` 各 36px + 4 个 8px 间隙 = **212px**，加上条内边距
 * 24px 与汉堡 36px，标题栏里写死的内容就要吃掉 **272px**。而 768px 的平板竖屏
 * 里第三栏只有 484px —— 图标占掉 272、留给标题的只剩 70 余字宽（实测 72px，
 * 也就是"第五十…"）；手机 393px 更极端：整排图标**直接溢出到屏幕外**被
 * `overflow: hidden` 裁掉，用户看到的按钮从 5 个变成 3 个，且没有任何提示。
 *
 * 处置沿用"窄容器下减少固定宽元素"这条既有原则（见 `.titlebar` 上方注释），
 * 但**不能只靠 CSS 藏**：属性面板 / 信息面板的唯一入口就在这两个按钮上
 * （4.4.4 验收 C），藏掉了就没有别的路可走。所以这里把可见性交给同一套断点，
 * 并在 ⋯ 菜单里**补上同样两项**作为窄屏入口 —— 与 Notion / Bear 的"窄屏把
 * 次要动作收进 ⋯"同一口径。
 *
 * 900px 是量出来的：第三栏宽度 ≈ 视口 − 284（列表列）时，900 − 284 = 616，
 * 减去 272 图标与 36 汉堡仍给标题留下 300px 以上；再窄就该收动作了。
 */
const wideTitlebar = ref(true)

/*
 * 【第五十四轮】面板的**容器形态**断点 = 841px（与 CSS 里 `.panel` 那条
 * `@media (min-width: 841px)` 同一数值，4.14）。
 *
 * 它供三处使用：遮罩与抓手只在移动档渲染、`panel` 是否读 localStorage、
 * 以及"从桌面缩到手机时把常驻面板收起"（否则抽屉一进来就是开着的）。
 *
 * **初始化必须就地取值，不能等 `syncDesktop()`**：`panel` 的初值在 setup
 * 期间就要读它（见下方 `const panel = ref(panelDesktop.value ? ...)`），
 * 而 `syncDesktop()` 在 `onMounted` 才第一次跑 —— 用 `ref(false)` 起步会让
 * 桌面端永远读不到上次记住的面板（这正是本文件另一处 TDZ/时序类事故的同族：
 * 声明顺序即依赖顺序）。
 */
const panelDesktop = ref(window.matchMedia?.('(min-width: 841px)').matches === true)

function syncDesktop(): void {
  isDesktop.value = window.matchMedia('(min-width: 1081px)').matches
  wideTitlebar.value = window.matchMedia('(min-width: 900px)').matches
  const wasDesktop = panelDesktop.value
  panelDesktop.value = window.matchMedia('(min-width: 841px)').matches
  // 桌面 → 移动：常驻面板要收起。移动档没有停靠条可以点，留着就是"关不掉的板"。
  if (wasDesktop && !panelDesktop.value && panel.value !== null) closePanel()
}

async function loadCrumbs(): Promise<void> {
  const fid = note.value?.folderId
  if (!fid) {
    crumbs.value = []
    return
  }
  try {
    crumbs.value = (await api.get<{ id: number; name: string }[]>(`/api/folders/${fid}/path`)) ?? []
  } catch {
    crumbs.value = []
  }
}

/** 点任一段跳该文件夹列表：列表的收窄状态在 AppShell 持有的列表组件里，
 * 编辑器拿不到引用，故用一次自定义事件通知外壳。 */
function openFolderOf(id: number): void {
  window.dispatchEvent(new CustomEvent('gnote:open-folder', { detail: { id } }))
  void router.push('/')
}

// ── 4.4.2.1 标题栏「更多（⋯）」菜单 ─────────────────────────────────────
//
// 【第 15 章第三轮审查补录 · M3.3 第 3 批】4.4.2.1 表格明文列出"更多（⋯）"
// 八项：复制副本 / 合并至… / 移动到… / 归档 / 导出 PDF / 下载 .md / 版本历史 /
// 移入回收站。此前标题栏只有收藏 / 置顶 / 属性 / 信息四个按钮，这八项在编辑器
// 内**一项都没有入口** —— 4.4.3.1 的右键菜单只覆盖列表页，编辑器里无从触达。
const moreOpen = ref(false)
const moreX = ref(0)
const moreY = ref(0)
/** 【M3 第 5 批】版本历史对话框开合（4.11：笔记右键菜单 / 长按菜单 / 状态栏版本号）。 */
const versionsOpen = ref(false)

/**
 * 恢复历史版本之后：**重新拉这一篇**。
 *
 * 【第四十九轮 · 修真实缺陷】恢复只发生在对话框内部，编辑器此前完全不知情 ——
 * 正文与标题还是恢复前那一份，`baseVersion` 也没更新。用户关掉对话框继续打字时，
 * 那次保存带的是过期 baseVersion ⇒ 服务端 409（"笔记已在其他设备被修改"），
 * 而"另一台设备"其实就是他自己刚点的恢复。
 *
 * 走 `load()` 而不是手工拼字段：它会同时刷新标题 / 正文 / metadata / baseVersion /
 * 标签与最近记录，并且用 `dispatchProgrammatic` 灌进编辑器（**不置脏**，不会立刻
 * 触发一次把同样内容写回去的保存）。恢复后编辑器处于"干净"状态是正确的。
 */
async function onVersionsRestored(): Promise<void> {
  await load()
}

/**
 * 导出类动作的子菜单（第六十五轮）。
 *
 * 之前「导出 PDF（打印）」「导出 Word (.docx)」「下载 .md」在 ⋯ 菜单里各占一行 ——
 * 三行都只是同一件事（拿到一份文件）的三个格式，而菜单本身已经很长。
 * 行业口径（Notion 的 ⋯ → Export ▸、macOS 的 File ▸ Export ▸）一律是
 * **一个入口 + 一个格式列表**，故这里收成子菜单。
 *
 * 「打印…」留在外面、不进子菜单：打印是"送到打印机"，导出是"得到一个文件"，
 * 两者的产物与后续操作都不同，混在一起会让人以为打印也要另存。
 */
const EXPORT_CHILDREN: { key: string; text: string; hint: string }[] = [
  { key: 'md', text: 'Markdown (.md)', hint: '纯文本，保留全部 Markdown 语法' },
  { key: 'docx', text: 'Word (.docx)', hint: '带标题样式与目录域，Word 里可直接改' },
  { key: 'pdf', text: 'PDF (.pdf)', hint: 'A4 版式、带页码，文字可选可搜索' },
]

const MORE_ITEMS = computed<{ key: string; text: string; hint?: string; danger?: boolean; children?: typeof EXPORT_CHILDREN }[]>(() => {
  // 4.10：只读态（回收站）"不提供任何编辑入口"。写操作**整项移除**而不是置灰 ——
  // 置灰仍会让人去找"为什么不能点"，而回收站笔记根本不该出现这些动作。
  // 保留的三项都是**只读**：导出、打印、版本历史。
  if (readOnly.value) {
    return [
      { key: 'export', text: '导出', children: EXPORT_CHILDREN },
      { key: 'print', text: '打印…', hint: '交给打印机（版式与 PDF 一致）' },
      { key: 'versions', text: '版本历史' },
    ]
  }
  return [
    { key: 'duplicate', text: '复制副本' },
    { key: 'merge', text: '合并至…' },
    { key: 'move', text: '移动到…' },
    { key: 'archive', text: note.value?.isArchived ? '取消归档' : '归档' },
    // 【第五十轮】窄屏（< 900px）两个图标按钮被收起，这里的同名项就是它们的
    // 唯一入口。宽屏不重复给 —— 4.4.4 验收 C 要求"属性按钮只有一处"。
    ...(wideTitlebar.value
      ? []
      : [
          { key: 'property', text: '属性面板…' },
          { key: 'info', text: '信息面板（大纲 / 出链）' },
        ]),
    // 【第五十轮】窄屏时「前一天 / 后一天」也被收进这里（与上两项同一个 900 断点，
    // 见下方 `.daily-nav` 的实测账）。只在"确实是每日笔记"时给 —— 普通笔记没有
    // 日期轴，多两项只会让人猜。
    ...(dailyDate.value && !wideTitlebar.value
      ? [
          { key: 'daily-prev', text: '前一天' },
          { key: 'daily-next', text: '后一天' },
        ]
      : []),
    { key: 'export', text: '导出', children: EXPORT_CHILDREN },
    { key: 'print', text: '打印…', hint: '交给打印机（版式与 PDF 一致）' },
    { key: 'versions', text: '版本历史' },
    { key: 'trash', text: '移入回收站', danger: true },
  ]
})

// ── 4.10 / 5.2：只读态（回收站）顶部提示条 ───────────────────────────────
//
// 【第五轮代码审查补录】此前只读态只在标题栏写一行小字"只读（回收站）"，
// 4.10 要求的是**提示条**：
//   · 被合并进别的笔记 → 显示去处 + 跳转按钮（5.2 的引导链路）；
//   · 否则 → "此笔记在回收站中 · 剩余 N 天自动清理" + 恢复。
//
// 合并提示优先：用户点进一篇被合并的笔记时，最想知道的是"内容去哪了"，
// 而不是"它什么时候被清理"。
const mergedInto = computed(() => {
  const v = normalizeMetadata(note.value?.metadata)['mergedInto']
  return typeof v === 'string' && v ? v : ''
})
const mergedTitle = ref('')

/** 剩余天数需要 `trash_retain_days`（5.2.2 的公式），取不到就只说"已删除"。 */
const trashRetainDays = ref(0)

const trashRemaining = computed<number | null>(() => {
  const at = note.value?.deletedAt
  if (!at || trashRetainDays.value <= 0) return null
  const t = Date.parse(at)
  if (Number.isNaN(t)) return null
  const days = Math.floor((Date.now() - t) / 86400000)
  return Math.max(0, trashRetainDays.value - days)
})

async function loadMergedTitle(): Promise<void> {
  const uid = mergedInto.value
  if (!uid) {
    mergedTitle.value = ''
    return
  }
  try {
    const n = await api.get<{ title?: string }>(`/api/notes/${uid}`)
    mergedTitle.value = n?.title?.trim() || '（无标题）'
  } catch {
    // 目标也取不到时仍留一个可点的入口，只是没有标题。
    mergedTitle.value = '（无标题）'
  }
}

async function loadTrashRetainDays(): Promise<void> {
  if (!note.value?.deletedAt) return
  try {
    const p = await api.get<{ trash_retain_days?: number }>('/api/preferences')
    const n = Number(p?.trash_retain_days)
    trashRetainDays.value = Number.isFinite(n) && n > 0 ? n : 0
  } catch {
    trashRetainDays.value = 0
  }
}

// ── 4.10 / 4.12：只读态操作区的第二个按钮「彻底删除」─────────────────────
//
// 【第十轮】4.10 明写"操作区只保留**恢复**与**彻底删除**两个按钮"，此前只有
// "恢复"一个 —— 用户在只读态下无法永久删除，只能回列表页再找入口。
//
// 4.12 + 4.3.2：彻底删除**必须二次确认**，且确认框必须写明"此操作不可恢复"。
// 它不进 Toast 撤销链（4.3.2 的滑动删除撤销只覆盖"移入回收站"）。
const purgePayload = ref<{ title: string; detail: string; confirmText: string } | null>(null)

function askPurge(): void {
  purgePayload.value = {
    title: '彻底删除这篇笔记？',
    detail: '此操作不可恢复：笔记及其版本历史将被永久删除，不进回收站。',
    confirmText: '彻底删除',
  }
}

async function onPurgeConfirmed(): Promise<void> {
  purgePayload.value = null
  try {
    await api.del(`/api/notes/${uid.value}/permanent`)
    pushToast('已彻底删除', 'info')
    await router.push('/')
  } catch (e) {
    pushToast(`彻底删除失败：${e instanceof Error ? e.message : '未知错误'}`, 'error')
  }
}

async function restoreNote(): Promise<void> {
  const uid = route.params.uid as string
  if (!uid) return
  try {
    await api.post('/api/notes/batch', { uids: [uid], action: 'restore' })
    pushToast('已恢复', 'info')
    // 恢复后 deletedAt 变空，readOnly 随之转假 —— 重新拉一次即可。
    await load()
    await loadCrumbs()
  } catch (e) {
    pushToast(e instanceof Error ? e.message : '恢复失败', 'error')
  }
}

const edPickerOpen = ref(false)
const edPickerTitle = ref('')
const edPickerOptions = ref<{ key: string; text: string }[]>([])
const edPickerKind = ref<'move' | 'merge'>('move')

function openMore(e: MouseEvent): void {
  e.preventDefault()
  moreX.value = e.clientX
  moreY.value = e.clientY
  moreOpen.value = true
}

async function onMoreSelect(key: string): Promise<void> {
  moreOpen.value = false
  const uid = route.params.uid as string
  if (!uid) return
  try {
    switch (key) {
      case 'duplicate': {
        const r = await api.post<{ uid: string }>(`/api/notes/${uid}/duplicate`)
        pushToast('已创建副本', 'info')
        if (r?.uid) void router.push({ path: `/note/${r.uid}` })
        return
      }
      case 'merge': {
        /*
         * 【第二十二轮 · 真实缺陷修复】`/api/notes` 的列表响应是
         * `{ data: [...], cursor }`（3.3），而 `api.get` **已经**把 `data` 剥掉
         * 返回数组。原来的写法 `api.get<{ items: ... }>` 再读 `r.items` 恒得
         * undefined ⇒ 编辑器右键菜单的「合并至…」**永远**提示"没有其他笔记
         * 可合并至"。类型断言骗过了 vue-tsc，源码级判据也看不出来。
         *
         * 【第十六轮 · 修"目标永远找不到"】再往下一层：上面修好之后取的是
         * `?limit=20` —— 库里超过 20 篇时，排在第 21 篇之后的目标**根本不在
         * 候选里**，而 PickerDialog 的搜索框只能过滤已传入的选项（搜不到就是
         * 搜不到），用户会以为"合并功能坏了"。行业口径（Notion「Move to」、
         * Evernote「合并笔记」）是**全部可选 + 输入即搜**。
         *
         * 3.3 的 limit 硬上限是 200，故用 cursor 分页拉全（只取 uid / title，
         * 几千篇也就几十 KB，且只在点开菜单时拉一次）；页数与"游标不再前进"
         * 双闸门防止异常 cursor 造成死循环。
         *
         * 【第十七轮】分页逻辑抽到 `api/noteOptions.ts` 的 `fetchAllNoteOptions()`：
         * 第二栏右键菜单的「合并至…」也走同一份实现（此前它只拿当前视图已加载
         * 的条目，在大库里目标不在视图中就永远选不到）。
         */
        const list = (await fetchAllNoteOptions()).filter((n) => n.uid !== uid)
        if (list.length === 0) {
          pushToast('没有其他笔记可合并至', 'info')
          return
        }
        edPickerKind.value = 'merge'
        edPickerTitle.value = '合并至…（本篇并入目标，本篇进入回收站）'
        edPickerOptions.value = list.map((n) => ({ key: n.uid, text: n.title || '（无标题）' }))
        edPickerOpen.value = true
        return
      }
      case 'move': {
        const tree = (await api.get<{ id: number; name: string; children?: unknown[] }[]>(
          '/api/folders/tree',
        )) ?? []
        const flat: { id: number; name: string }[] = []
        /*
         * 【第三十七轮】层级用缩进表达（与列表页 `flattenFolders` 同一口径）。
         *
         * 原先 `walk` 平铺，父子文件夹在弹窗里同级显示 —— 子文件夹与父文件夹
         * 名字相同或近似时无法分辨，且"移到哪个层级"完全看不出。
         * 全角空格宽度 ≈ 一个汉字，在中文字体下缩进最稳（不依赖 padding）。
         */
        const walk = (ns: { id: number; name: string; children?: unknown[] }[], depth = 0): void => {
          for (const n of ns) {
            flat.push({ id: n.id, name: '　'.repeat(depth) + n.name })
            if (Array.isArray(n.children)) walk(n.children as never, depth + 1)
          }
        }
        walk(tree)
        if (flat.length === 0) {
          pushToast('还没有文件夹', 'info')
          return
        }
        edPickerKind.value = 'move'
        edPickerTitle.value = '移动到…'
        edPickerOptions.value = flat.map((f) => ({ key: String(f.id), text: f.name }))
        edPickerOpen.value = true
        return
      }
      case 'archive':
        await api.post('/api/notes/batch', {
          uids: [uid],
          action: note.value?.isArchived ? 'unarchive' : 'archive',
        })
        pushToast(note.value?.isArchived ? '已取消归档' : '已归档', 'info')
        await load()
        return
      // 【第五十轮】窄屏收起两个图标按钮后，⋯ 菜单接过它们的职责。
      // 复用的仍是标题栏那几个按钮调用的同一个 `togglePanelOf`（互斥逻辑在那里面）。
      case 'property':
        togglePanelOf('property')
        return
      case 'info':
        togglePanelOf('info')
        return
      // 【第五十轮】窄屏接管标题栏那两枚日期间导航（同一个 `gotoDaily`，
      // 不另写一套翻页逻辑 —— 否则"菜单翻页会跳过草稿保存"这类分叉迟早出现）。
      case 'daily-prev':
        void gotoDaily(-1)
        return
      case 'daily-next':
        void gotoDaily(1)
        return
      case 'pdf':
        /*
         * 【第六十五轮】**真正的 PDF 导出**：服务端排版成文件，前端只负责下载。
         *
         * 上一版这里是"打开 `/print/:uid` 再 `window.print()`"。那条路的问题不在
         * 样式，而在**产物归属**：文件是用户在打印对话框里自己另存的，版式取决于
         * 他当时选的纸张方向 / 缩放 / 是否勾了页眉页脚，两次导出可能不一样；
         * 而且没有客户端就导不出，也没法批量导。
         *
         * 现在的链路与 Word 一致（`downloadFile` = fetch → Blob → `<a download>`），
         * 理由见下方 docx 分支的注释。字体由服务端探测（`internal/services/pdfFont.go`），
         * 宿主没有中文字体时后端会返回带解决步骤的错误，这里照原样弹出。
         */
        await downloadFile(`/api/notes/${uid}/export/pdf`, `${note.value?.title || 'note'}.pdf`)
        pushToast('已开始下载 PDF', 'info')
        return
      case 'print':
        /*
         * 「打印…」= 把这篇笔记交给打印机。与"导出 PDF"是两个动作：
         * 前者送达设备（份数、单双面、装订），后者得到一个文件。
         *
         * 落点仍是 `/print/:uid` 这份**只含这篇笔记的独立文档**（不是对应用界面
         * 按 Ctrl+P）：应用界面带高度约束与内部滚动，任何一处 `overflow` 没掰开
         * 就只出第一页；而这份文档有自己的版心、目录与分页规则。
         *
         * 新标签页而不是原地跳转：打印是"顺便打一份"，不该把用户从正在编辑的
         * 笔记里搬走。`noopener` 是必须的，否则新窗口能反向操作本页。
         */
        {
          const url = router.resolve({
            name: 'print',
            params: { uid },
            query: { auto: '1' },
          }).href
          const w = window.open(url, '_blank', 'noopener')
          if (w === null) {
            // 被拦截（弹窗拦截器 / 内嵌浏览器）：退回原地跳转，功能不丢。
            await router.push({ name: 'print', params: { uid }, query: { auto: '1' } })
          }
        }
        return
      case 'docx':
        /*
         * Word 走**服务端生成的真 .docx**（不经过打印、不改扩展名）：
         * 标题映射到 Word 的 Heading 1–6 样式 ⇒ 导航窗格/大纲视图里就是大纲；
         * 另插一个 TOC 域作目录页（`?toc=0` 可关）。
         *
         * 下载必须 fetch → Blob → `<a download>`（`downloadFile` 就是这么做的）：
         * 直接把地址塞进 `<a href>` 会让下载器的系统级拦截有机可乘，而且拿不到
         * 服务端给的中文文件名。理由与第四十五轮导出的那套一致。
         */
        await downloadFile(`/api/notes/${uid}/export/docx`, `${note.value?.title || 'note'}.docx`)
        pushToast('已开始下载 Word 文档', 'info')
        return
      case 'md':
        await onDownloadBody()
        return
      case 'versions':
        // 【M3 第 5 批】4.11 的版本历史落地：对话框（模态）而非独立页面 ——
        // 版本历史是"看当前笔记的过去"，跳走到一个没有笔记上下文的页面，
        // 回来还要重新定位；模态框保持笔记在场，对比与恢复的决策链更短。
        versionsOpen.value = true
        return
      case 'trash':
        await api.post('/api/notes/batch', { uids: [uid], action: 'trash' })
        pushToast('已移入回收站', 'info')
        // 【第七十五轮】先广播再跳走：不广播的话第二栏的卡片会留在原地，
        // 用户必须刷新页面才看不到它（这是本轮报的缺陷）。
        afterTrash(uid)
        void router.push('/')
        return
    }
  } catch (e) {
    pushToast(e instanceof Error ? e.message : '操作失败', 'error')
  }
}

async function onEdPick(key: string): Promise<void> {
  edPickerOpen.value = false
  const uid = route.params.uid as string
  if (!uid) return
  try {
    if (edPickerKind.value === 'move') {
      const folderId = Number(key)
      await api.put(`/api/notes/${uid}/move`, { folderId })
      pushToast('已移动', 'info')
      /*
       * 【第七十二轮 · 真缺陷】⋯ 菜单的"移动到…"此前只做了 `load()` + `loadCrumbs()`
       * ——**只重拉了这一篇自己**，一个事件都没广播。
       *
       * 于是同一次移动，从属性面板做和从 ⋯ 菜单做，界面上是两个结果：
       *   · 属性面板（走 `onFolderChanged`）：左栏计数、第二栏列表都跟着变；
       *   · ⋯ 菜单（这里）：左栏文件夹的篇数停在旧值、第二栏卡片也不动，用户
       *     原话"必须刷新网页"。
       *
       * 修法不是在这里再补两行 dispatch —— 那样"同一件事、两条实现"会一直存在
       * （这次就是漏了一条）。收口到 `onFolderChanged`：它已经是"归属变了"的
       * 唯一出口（面包屑 + 左栏 + 第二栏三件事），这里只负责发请求。
       *
       * `load()` 仍保留：PUT 会更新 `updated_at`，不重拉的话 `baseVersion` 落后，
       * 下一次保存会凭空 409。
       */
      await load()
      onFolderChanged(folderId)
      return
    }
    // 5.2：合并必须**校验两侧乐观锁**，缺 targetVersion 会被服务端拒绝。
    const t = await api.get<{ version: number }>(`/api/notes/${key}`)
    await api.post('/api/notes/merge', {
      sourceUid: uid,
      sourceVersion: note.value?.version ?? 0,
      targetUid: key,
      targetVersion: t?.version ?? 0,
    })
    pushToast('已合并，本篇已进入回收站', 'info')
    // 合并同样让源笔记进了回收站 —— 与 ⋯ 菜单的「移入回收站」同一个后果，
    // 走同一个出口（见 afterTrash 注释）。
    afterTrash(uid)
    void router.push({ path: `/note/${key}` })
  } catch (e) {
    pushToast(e instanceof Error ? e.message : '操作失败', 'error')
  }
}

/**
 * 只读提示条 / 面包屑的三个依赖都要等 `note` 就绪。
 *
 * 挂在 `note` 上而不是 onMounted 里直接调：onMounted 时 `load()` 可能还没回来，
 * `note.value` 仍是 null，取不到 `deletedAt` / `folderId` / `metadata`。
 * 换 uid（路由复用同一组件）时也要跟着重取。
 */
watch(
  () => note.value?.uid,
  () => {
    void loadCrumbs()
    void loadTrashRetainDays()
    void loadMergedTitle()
    void loadAttachmentMimes()
  },
)

/** 4.4.2.4：状态栏版本号点一下打开版本历史对话框（4.11，第 5 批落地）。 */
function onOpenVersions(): void {
  versionsOpen.value = true
}

// ── 5.10.1：PDF 附件内联预览所需的 uid → MIME 映射 ─────────────────────
//
// 【第六轮代码审查补录】预览区要把 PDF 附件链接换成 `<iframe sandbox>`，前提是
// 知道哪个 uid 是 PDF。由本页一次性取 `GET /api/attachments?referencedBy=` 建好
// 映射再传给预览组件 —— 预览区每次渲染都会跑一遍替换，让它自己去取会放大成
// 几十个请求。
//
// 【第二十六轮】参数由 `noteUid` 改为 `referencedBy`：正文里出现的可能是
// **别的笔记上传**的附件（复制粘贴 markdown 就成立），按"上传来源"取会拿不到
// 它的 MIME，那个 PDF 就被降级成普通链接、不内联预览。
const attachmentMimes = ref<Record<string, string>>({})

async function loadAttachmentMimes(): Promise<void> {
  const uid = note.value?.uid
  if (!uid) {
    attachmentMimes.value = {}
    return
  }
  try {
    /*
     * 【第二十二轮 · 真实缺陷修复】同一根因：`/api/attachments` 走
     * `NewListBody(items, cursor)`，`api.get` 拿到的**就是数组**，`r.items`
     * 恒 undefined ⇒ `attachmentMimes` 永远空 ⇒ 正文里的图片/附件一律按
     * "普通链接"降级渲染（不裂、不报错，只是退化 —— 最难发现的那种）。
     */
    const rows = await api.get<{ uid?: string; mimeType?: string }[]>(
      `/api/attachments?referencedBy=${encodeURIComponent(uid)}&limit=200`,
    )
    const map: Record<string, string> = {}
    for (const it of rows ?? []) {
      if (it?.uid && it.mimeType) map[it.uid] = it.mimeType
    }
    attachmentMimes.value = map
  } catch {
    // 取不到就全走"普通链接"的降级形态，不影响正文本身。
    attachmentMimes.value = {}
  }
}

// 4.4.2.5 属性面板 + 4.4.3.2 信息面板
//
// 两个面板**共用一个状态变量**（state/panel.ts 的 `togglePanel`），互斥由类型
// 保证：一个变量不可能同时等于 'property' 与 'info'。默认值取自 localStorage，
// 故"上次打开的是属性面板"在重进后被记住（4.4.2.5：折叠状态存 localStorage）。
// ─────────────────────────────────────────────────────────────────────────

const panel = ref<PanelKind | null>(panelDesktop.value ? readPanelState() : null)

/**
 * 【第五十四轮】面板开关：**桌面写 storage，移动端不写**。
 *
 * 移动端不写的原因是"还原"这件事在那一档不成立：手机上没有停靠条（`.dock`
 * 基础态 `display: none`），用户没法用"再点一次 dock"把它关掉 —— 持久化一个
 * 移动端打不开也关不上的状态，只会让下次进页面先弹一块板。
 *
 * 顺带统一了两条入口的语义：预览底栏的「大纲与链接」、右缘滑动、`⋯` 菜单的
 * 「属性面板 / 信息面板」现在都走这一个函数，所以"从 ⋯ 打开的那个没法关"
 * （用户报的第 4 条后半段）从根上不会再有第二个实现。
 */
function togglePanelOf(kind: PanelKind): void {
  panel.value = togglePanel(panel.value, kind)
  if (panelDesktop.value) writePanelState(panel.value)
  // 固定后清掉悬停预览态：固定态本身已经显示了面板，再留一个 peek 会让
  // "移出后是否收起"取决于两个状态的组合，用户无法预测。
  if (panel.value !== null) {
    peekPanel.value = null
    // 移动端：抽屉一开就收起第二行工具栏 —— 两者都贴底，叠在一起会把抽屉
    // 挤到只剩一半（48px 工具条 + 72dvh 抽屉 = 超出屏幕）。
    moreStripOpen.value = false
  }
}

/** 关闭面板（遮罩点击 / 下滑手势 / Esc 三个出口共用）。 */
function closePanel(): void {
  panel.value = null
  peekPanel.value = null
  if (panelDesktop.value) writePanelState(null)
}

/*
 * ── 【第五十四轮】移动端底部抽屉：遮罩 + 下滑关闭 ──────────────────────
 *
 * 用户报的两条其实是同一个病：**移动端有两个"面板"容器**。预览底栏那个
 * （`.ed-sheet`）有遮罩、有标题行、有 ✕；`⋯` 菜单那个（`.panel` 的抽屉形态）
 * 既没有遮罩也没有关闭按钮 —— 用户只能再点一次 `⋯` 把它 toggle 回来。
 *
 * 处置是**合并成一个**（`.panel`），并补齐 sheet 该有的三个关闭方式：
 *   ① 点遮罩（iOS sheet / Material bottom sheet 的默认行为）；
 *   ② 下滑（抓手 + 位移，超过 80px 松手即关；这是触屏上最"顺手"的那个）；
 *   ③ Esc（外接键盘）。
 * 标题行与 ✕ **不再需要**：iOS 的 sheet 从不给自己的内容配 ✕，关闭动作属于容器
 * 边缘（遮罩/抓手），不属于内容区。
 */
const PANEL_CLOSE_DY = 80
/** 手势过程中的位移（px，只允许向下）。0 = 没有手势，面板走 CSS 的常态。 */
const panelDragY = ref(0)
let grabPointer: number | null = null
let grabStartY = 0

function onPanelGrabDown(e: PointerEvent): void {
  if (panelDesktop.value) return
  grabPointer = e.pointerId
  grabStartY = e.clientY
  panelDragY.value = 0
  ;(e.currentTarget as HTMLElement | null)?.setPointerCapture?.(e.pointerId)
}
function onPanelGrabMove(e: PointerEvent): void {
  if (grabPointer !== e.pointerId) return
  // 只跟向下：向上拖是"再展开一点"，而抽屉已经是最大高度，跟上去只会露出背后的正文。
  panelDragY.value = Math.max(0, e.clientY - grabStartY)
}
function onPanelGrabUp(e: PointerEvent): void {
  if (grabPointer !== e.pointerId) return
  grabPointer = null
  const dy = panelDragY.value
  panelDragY.value = 0
  if (dy >= PANEL_CLOSE_DY) closePanel()
}

/*
 * 【M3 第 4 批 · 性能】**停靠区（dock）** 的状态。
 *
 * `panel` = 固定态（点击产生，写 localStorage，跨会话保留）；
 * `peekPanel` = 悬停 / 键盘聚焦产生的**临时预览**（不持久化）。
 * 实际显示的面板 = `activePanel = panel ?? peekPanel`。
 *
 * 为什么要两个状态而不是只留一个固定态：面板默认是"不看"的，但用户又需要
 * 频繁瞄一眼大纲。若只有固定态，每次瞄一眼都要"点开 → 再点关"两次点击；
 * 悬停预览把这件事降为 0 次点击，且**离开自动收起**，不需要用户记得关。
 *
 * 键盘可达性：`@focus` 与 `@mouseenter` 走同一个入口。只读屏用户拿不到 hover，
 * 没有 focus 分支就等于把这条路径对他们关掉了（4.13）。
 */
const peekPanel = ref<PanelKind | null>(null)

const activePanel = computed<PanelKind | null>(() => panel.value ?? peekPanel.value)

/**
 * 【第七十八轮 · 真缺陷】**在悬停预览态里做任何交互，先把面板固定下来**。
 *
 * 用户报的现象：桌面端悬停「属性」图标 → 面板出现 → 点里面的「添加标签」或
 * 「添加封面」，**面板立刻收起，什么也没发生**。
 *
 * 根因不在点击本身，而在"面板自己派生的界面把焦点带走了"：
 *   · 「添加标签」的候选层是 `PanelPopover`，按项目不变量它 **Teleport 到 body**
 *     （`.shell-main` 有 `contain: layout paint`，不 Teleport 会被裁）。浮层一开
 *     就把焦点收进去，于是 `.panel-zone` 的 `focusout` 触发、`relatedTarget`
 *     落在 zone 之外 ⇒ `peekPanel = null` ⇒ 整个 `.panel` 卸载；
 *   · 「添加封面」走的是**原生文件选择框**，同样是一次 focus 外移；面板一卸载，
 *     挂在 `PropertyPanel` 里的 `change` 监听也跟着没了 —— 选完图片无处落地。
 *
 * 这就是"悬停预览"这种容器的固有缺陷：它只有 hover 一条生命线，任何把焦点或
 * 指针带出容器的交互都会把它吹灭。行业处理一致 —— **预览态一旦被交互，就转成
 * 固定态**（Notion 的 page peek、Slack 的 hover card 都是"点进去即留住"）。
 * 反过来"让预览态承受复杂交互"没有任何产品这么做，因为它无法预知子控件会把
 * 焦点带到哪里。
 *
 * 因此这里不修补 focusout 的判据（那会变成给每个浮层加一处白名单），而是把
 * 语义提前：**pointerdown / focusin 一进面板就固定**。固定后 `activePanel` 由
 * `panel` 决定，`peekPanel` 的清理不再影响显示。
 *
 * 与 `togglePanelOf` 的差别：那个是"再点一次 dock 取消固定"，这个是单向固定。
 * 固定态要写 storage，与"点击固定"完全同义 —— dock 按钮的 `aria-pressed`
 * 立刻跟着变，用户不会看到"状态与外观不一致"。
 */
function pinPeekedPanel(): void {
  if (panel.value !== null) return
  const kind = peekPanel.value
  if (kind === null) return
  panel.value = kind
  peekPanel.value = null
  if (panelDesktop.value) writePanelState(kind)
}

/**
 * 【第七十八轮 · 动效】**面板渲染用"最后一个非空的面板种类"**。
 *
 * 出场动画与 `v-if` 天生冲突：`activePanel` 一置 null，`<aside>` 因为
 * `<Transition>` 会再活 120ms 用来播退场，可它**内部的子面板**是按
 * `activePanel === 'property'` 判的 —— 那一刻已经是 null，于是用户看到一块
 * 空白面板往下滑。这个 ref 就是"退场期间继续渲染上一次的内容"。
 *
 * 用 `flush: 'pre'`（Vue 默认）：在渲染副作用之前更新，切换面板种类
 * （property → info）时不会先闪一帧旧面板。
 */
const lastPanelKind = ref<PanelKind | null>(panel.value)
watch(activePanel, (v) => {
  if (v !== null) lastPanelKind.value = v
})

/**
 * focusout 的处理：只在**焦点真的离开了整个停靠区**时才收起预览。
 *
 * 直接用 focusout 会在"从停靠按钮移到面板内部"时也触发（焦点在同一区内移动），
 * 表现为刚 Tab 进面板它就消失了。`relatedTarget` 是焦点的新去向，还在区内就忽略。
 */
function onZoneFocusOut(e: FocusEvent): void {
  const next = e.relatedTarget as Node | null
  if (next && (e.currentTarget as HTMLElement)?.contains(next)) return
  peekPanel.value = null
}

/** 属性面板的 metadata 变更 → 并入保存链路。 */
function onMetadata(next: Record<string, unknown>): void {
  metadataObj.value = next
  // 只受**回收站只读态**约束：`预览态不是编辑上下文` 说的是**正文**，
  // 而属性面板改的是笔记的属性（标签 / 封面 / 别名…），在预览态照样是有意义的
  // 操作（行业惯例：Notion / Obsidian 的阅读视图同样能改属性）。
  if (readOnly.value) return
  dirty.value = true
  markDirty()
  if (autoPaused) return
  armTimer()
}

/**
 * 属性面板的只读态：**只由"这篇笔记能不能改"决定**（回收站 / 归档回收 = 只读）。
 *
 * 【第六十九轮回退】第六十八轮曾按用户口径把**预览态**也算成只读，那是决策
 * 偏离行业标准：Notion / Obsidian / Bear / Craft 的阅读视图都能改属性（阅读态
 * 约束的是**正文**，不是元数据）。用户的后续指示是"当我的决策与行业标准偏离时，
 * 以行业标准为唯一参考" —— 因此这里退回只认 `readOnly`（回收站）。
 *
 * 判据也跟着反过来（见 check_p 的 P266）：预览态下同一个控件必须**可写**，
 * 只读提示不得出现。反向断言是必要的 —— 只删标记不改判据，这条会永远绿。
 */
const panelReadOnly = computed(() => readOnly.value)

/**
 * 服务端已落库的 metadata（第六十八轮：移除封面）。
 *
 * 与 `onMetadata` 的关键差别：**不置脏、不排期保存**。数据已经在库里，再走一遍
 * 保存链路只会白涨一个版本，而版本号正是乐观锁的判据 —— 无谓的版本跳变会让
 * 另一个标签页的保存凭空 409。
 */
function onMetadataAdopted(next: Record<string, unknown>): void {
  metadataObj.value = next
  // 第二栏的卡片要跟着变（图标 / 封面都在这一份 metadata 里）。
  notifyNoteProps({ uid: uid.value, kind: 'meta', metadata: next })
}

/** 标签写入成功（端点在面板内打），只回写本地引用，不重载整篇。 */
function onTagsChanged(tags: { id: number; name: string; color?: string }[]): void {
  if (note.value) note.value = { ...note.value, tags }
  // 左栏的标签计数也要跟着变（见 SidebarNav 的 gnote:notes-changed 监听）。
  notifyNotesChanged()
  /*
   * 【第六十七轮】第二栏也要立刻跟上。
   *
   * 标签是**多对多**、且左栏的标签树就是第二栏的一种收窄维度：在"工作"标签
   * 视图里给一篇笔记新打一个标签、或者把某个标签摘掉，都会改变"这篇还在不在
   * 当前列表里"。原来只有左栏收到通知，第二栏要整页刷新才变 —— 用户原话
   * "新建标签也是，必须刷新页面"。
   *
   * 广播的是**这一篇的完整标签集**（不是增量）：列表侧要判断"是否仍命中
   * 当前 tag 收窄"，只有全集才判得出来。
   */
  notifyNoteProps({ uid: uid.value, kind: 'tags', tags: tags.map((t) => ({ id: t.id, name: t.name })) })
}

/** 移动成功：端点返回的是更新后的 folderId。 */
function onFolderChanged(folderId: number | null): void {
  if (note.value) note.value = { ...note.value, folderId }
  /*
   * 【第六十八轮 · 真缺陷】面包屑必须跟着重拉。
   *
   * 用户实测："改完笔记本，第二栏同步了，但笔记顶部标题左边的归属没变，
   * 必须刷新网页才行。" `crumbs` 只在换篇时由 `loadCrumbs()` 拉一次
   * （`GET /api/folders/:id/path`），移动之后没有人再拉 —— 于是 title 左边
   * 那条路径停在旧文件夹上，和第二栏显示的归属**互相矛盾**。
   * 这里**不 await**：面包屑是装饰性信息，慢一点不能拖住移动的成功反馈。
   */
  void loadCrumbs()
  /*
   * 【第九轮 · 文件夹计数恒为 0】
   *
   * 左栏的文件夹树只在挂载时拉一次（`/api/folders/tree` 的 noteCount 由后端
   * 现算）。移动笔记走的是属性面板里的端点，打完**没有任何人通知左栏**，
   * 于是 `noteCount` 一直停在打开页面时的值 —— 新建的文件夹永远是 0，
   * 移进去多少篇都不变，除非手动刷新整页。
   *
   * 用一次全局事件把"数据变了"这件事广播出去，比让编辑器持有侧栏引用轻，
   * 也不引入新的全局状态（与 `gnote:open-folder` 同一惯例）。
   */
  notifyNotesChanged()
  /*
   * 【第六十七轮】第二栏：文件夹是**归属维度**，"改笔记本"直接决定这篇还在不在
   * 当前列表里。用户原话："从某个文件夹改为收件箱后，如果第二栏处于收件箱的
   * 视图，其列表不能立即显示，必须刷新页面才显示。"
   *
   * `gnote:notes-changed` 只有左栏在听（标签树 / 文件夹计数），第二栏听不到
   * —— 这是"必须刷新页面"的唯一原因，不是列表本身不会更新。
   */
  notifyNoteProps({ uid: uid.value, kind: 'folder', folderId })
}

/** 笔记归属 / 标签变化 → 通知左栏刷新文件夹树与标签计数。 */
function notifyNotesChanged(): void {
  window.dispatchEvent(new CustomEvent('gnote:notes-changed'))
}

/**
 * 广播"**这一篇的属性变了**"，供第二栏就地更新（第六十七轮）。
 *
 * 为什么不复用 `gnote:notes-changed`：那条是"左侧导航的计数脏了"，接收方
 * （SidebarNav）会合并 120 ms 后重拉两棵树（`/api/folders/tree` + `/api/tags`）。
 * 第二栏需要的是**另一件事**：知道哪一篇、变了什么。合并重拉两个树对列表毫无
 * 用处，而让第二栏跟着重拉整页列表则会在"只改了图标"时白付一次往返、还会
 * 把已经滚了几页的位置打回去。两件事、两条事件。
 *
 * 载荷是**判别联合**，接收方按 kind 分支：
 *   · `meta`   —— 图标 / 封面等（不影响归属，列表就地改两个字段即可）；
 *   · `folder` —— 归属变了，可能进入 / 离开当前列表；
 *   · `tags`   —— 标签全集，同上（标签也是左栏的收窄维度）；
 *   · `trash`  —— 这篇已离开所有活动列表（删除 / 合并）。
 */
function notifyNoteProps(d: {
  uid: string
  kind: 'meta' | 'folder' | 'tags' | 'trash' | 'restore'
  metadata?: Record<string, unknown>
  folderId?: number | null
  tags?: { id: number; name: string }[]
}): void {
  window.dispatchEvent(new CustomEvent('gnote:note-props', { detail: d }))
}

/**
 * 「这篇进回收站了」的**唯一出口**（第七十五轮）。
 *
 * 与 `onFolderChanged` 同一套分工：调用点只负责打请求，"通知谁"收口在
 * 一个函数里，否则同一个事实会被写成两处（本轮的缺陷正是少写了一处：
 * ⋯ 菜单的「移入回收站」只打了请求，什么都没广播，第二栏的卡片要刷新
 * 页面才消失）。
 *
 * 两件事缺一不可：
 *   · `gnote:notes-changed`：左栏的文件夹 / 标签计数脏了（回收站会把计数减一）；
 *   · `gnote:note-props { kind:'trash' }`：第二栏就地摘卡片
 *     （"列表是某个集合的投影"，集合变了投影必须跟着变）。
 *
 * 两个入口共用：`case 'trash'` 与「合并」分支（合并会把源笔记软删）。
 */
function afterTrash(uid: string): void {
  notifyNotesChanged()
  notifyNoteProps({ uid, kind: 'trash' })
}

/**
 * **别人改了这一篇** —— 面包屑要跟着走（第七十二轮）。
 *
 * 上一版只有"编辑器改 → 通知别人"这一个方向，反方向没有：用户在**第二栏**
 * （勾选后批量移动 / 右键菜单移动）把当前打开的这篇挪到别的文件夹，编辑器
 * 毫不知情，标题左边的归属一直停在旧文件夹上，直到整页刷新。用户实测原话：
 * "如果通过第二栏顶部的选择按钮，然后移动，移动后第一栏文件夹下面对应的
 * 会有数量同步，但是当前打开的笔记标题左边的归属也是没同步。"
 *
 * 行业口径（Notion 数据库视图里改 page 的上级、Obsidian 在文件树里拖动文件）：
 * 同一篇的元数据在任何一处改动，其余**同屏可见**的视图立刻反映 —— 它们读的
 * 是同一个东西。
 *
 * 三条纪律：
 *   1. **只认这一篇**（`d.uid !== uid` 直接返回）：编辑器一次只显示一篇。
 *   2. **只认归属**（`folder`）：标签 / 图标改的是属性面板自己的状态，面板与
 *      编辑器共享同一个 `note` 引用，不需要这里再动。
 *   3. **幂等**：值没变就不重拉。`onFolderChanged` 自己也派发同一条事件
 *      （它先改 `note`、再 `loadCrumbs`），监听器会在派发后立刻收到一次自己
 *      的广播 —— 靠这条判断把"自己发给自己"变成零代价，而不是多一次往返。
 */
function onExternalNoteProps(e: Event): void {
  const d = (e as CustomEvent<{
    uid?: string
    kind?: 'meta' | 'folder' | 'tags' | 'trash' | 'restore'
    folderId?: number | null
  }>).detail
  if (!d?.uid || d.uid !== uid.value) return
  // 编辑器只关心归属；`trash` 是"这篇被删了"，它由路由跳转处理（不在这里）。
  if (d.kind !== 'folder') return
  const next = d.folderId ?? null
  if (note.value && (note.value.folderId ?? null) === next) return
  if (note.value) note.value = { ...note.value, folderId: next }
  void loadCrumbs()
}

onMounted(() => window.addEventListener('gnote:note-props', onExternalNoteProps))
onBeforeUnmount(() => window.removeEventListener('gnote:note-props', onExternalNoteProps))

/** 面板内的失败统一走 Toast（4.12：失败反馈全局唯一）。 */
function onPanelError(msg: string): void {
  pushToast(msg, 'error')
}
function onPanelSaved(msg: string): void {
  pushToast(msg)
}

// ── 4.4.3.2 大纲点击 → 跳到对应行 ──────────────────────────────────────

/**
 * 跳转后标题与视口顶部的间距（px）。
 *
 * 【第二十九轮】**24 → 0：标题必须贴顶。**
 *
 * 行业口径（Notion / 语雀 / Typora / VS Code 的目录跳转）都是"标题落在视口
 * 第一行"：点目录的语义是"从这一章的开头往下读"。旧值 24 的后果实测可见 ——
 * 目标标题上方仍露出上一段的末行（用户报"还残留有上一段落文字的一小部分"）。
 * 标题自身的 `margin-top` 仍在（它在 border box 之外，会被滚出视口），
 * 呼吸位由排版本身承担，不占滚动偏移。
 */
const JUMP_MARGIN_PX = 0

/**
 * 点击大纲时的行号解析（第二十八轮重写）。
 *
 * 大纲由 `panelContent` 驱动，而它挂在 **200 ms 的字数节流**上（4.4.2.4 口径）。
 * 于是"刚粘贴/删掉一大段 → 立刻点大纲"时，条目携带的仍是**改动前的行号**。
 *
 * 旧实现用「标题文本 + 离旧行号最近」猜位置，有两个真缺陷（CDP 实测）：
 *   · 同名标题不止一个时，行号整体漂移会猜中**另一个**同名章节 —— 在开头
 *     插入 100 行后点第 3 个「重复章节」，实际跳到了第 1 个；
 *   · 手写 ATX 正则不跳围栏，Python/Shell 代码块里的 `# comment` 会被当成标题。
 *
 * 现在用条目的**出现序号**（同名标题第几次出现）作稳定标识，在同一份
 * `buildOutline` 上解析到当前正文的真实行号：行号怎么漂都不受影响，围栏
 * 口径与大纲面板完全一致。点击是低频事件，一次 O(n) 扫描完全划算；
 * 滚动高亮路径不受影响。
 *
 * `?line=` 这类不带标题文本的跳转仍直接返回原行号（由调用方 clamp）。
 */
function resolveOutlineLine(line: number, text?: string, occurrence?: number): number {
  const n = Math.max(1, line)
  if (!text || occurrence === undefined || occurrence < 0) return n
  // 编辑 / 分屏取 CM6 的 live doc（刚敲的字一定在里面）；预览取渲染用的正文。
  const md = view ? view.state.doc.toString() : contentRef.value
  return Math.max(1, resolveOutlineTargetLine(md, text, occurrence, n))
}

/**
 * 跳到本篇第 N 行（1-based，与 `data-line` 同基准）。
 *
 * 编辑 / 分屏：光标设到该行行首 + 滚动容器手动定位（见 `revealEditorLine`）。
 * 仅预览：滚动预览区 `.np-body`，让对应 `[data-line="N"]` 节点到视口顶部
 * （见 `revealPreviewLine`）。
 *
 * **立即高亮**（第十八轮）：进来先把 `activeLine` 置为目标行 —— 大纲高亮
 * 此前只由滚动监听驱动，点击后要等正文真的滚起来才亮，用户看到的是
 * "点了没反应，滚一下才亮"。点击是明确的用户意图，应当立即反馈；
 * 随后滚动监听会按真实位置重算，值一致时高亮不变（跟实际位置走）。
 */
function gotoLine(line: number, text?: string, _level?: number, occurrence?: number): void {
  const n = resolveOutlineLine(Math.max(1, line), text, occurrence)
  activeLine.value = n
  // 立即高亮之后开一道抑制窗：挡住跳转重排中间态把高亮改掉（问题 3）。
  jumpSuppressUntil = performance.now() + 300
  if (view && (mode.value === 'edit' || mode.value === 'split')) {
    const total = view.state.doc.lines
    const ln = Math.min(n, total)
    /*
     * 【第三十四轮 · 顺序修正】选区事务交给 `revealEditorLine` 发 —— 它必须在
     * **写 scrollTop 之后**发，才能逼 CM6 重算视口垫片（见该函数里的对照实验）。
     * 在这里先发一次等于在旧视口上重算，白付一次 update。
     */
    /*
     * 【第三十四轮 · 顺序修正】聚焦与选区事务都交给 `revealEditorLine` —— 它把
     * 选区事务与 focus 放在"垫片已建好、落点已校正"的那一拍里做。
     * 在这里先 `view.focus()` 会让浏览器在**旧布局**上执行一次"把光标滚进视野"
     * （光标这时已移到屏幕外的目标行），把刚写好的 scrollTop 顶掉，
     * 正是"点了没反应 / 要点两次"的另一半成因。
     */
    revealEditorLine(ln)
    return
  }
  revealPreviewLine(n)
}

/**
 * 【第十八轮 · 重写 / 第二十九轮 · 收敛 / 第三十五轮 · 定稿】编辑态跳转定位。
 *
 * ## 第三十五轮：此前所有"同步读 DOM 拿不到新布局"的结论，其实是 CSS 造成的
 *
 * 前几轮反复测到"在同一个任务里改完 `.cm-gap` 的 height，`getBoundingClientRect()`
 * 与 `offsetHeight` 仍返回旧值，隔两帧才变"，于是断定"同步量 DOM 不可用"，把落点
 * 全押在高度模型上。真相在 `tokens.css` 的 reduced-motion 块：给 `*` 设了
 * `transition-duration`，而 `transition-property` 的初始值是 `all` —— 等于给**每个
 * 元素的每个可动画属性**都开了过渡。于是：
 *
 *   · 任何几何变更（`.cm-gap` 高度、`.cm-content` 高度）都变成"过渡"，**当帧绘制
 *     的是过渡起点（旧值）**，下一帧才到位 ⇒ 写 scrollTop 的那一帧正文被旧垫片顶
 *     在视口外 ⇒ **整屏空白**（"残影"），下一帧才落位 ⇒ **分两步移动**（"抖动"）；
 *   · 中间态里 max-height / 垫片不一致，引擎会把 scrollTop 钳回去 ⇒ **要点两次**。
 *
 * 修掉那段 CSS（把 transition-property 限定到非几何属性）之后，同一任务内的
 * `getBoundingClientRect()` 立即返回新值 ⇒ 落点可以**直接以 DOM 为真值**，不必再依赖
 * 高度模型。这条也解释了两件事：为什么"空白页里同样的操作立即生效"，以及为什么
 * 判据里测到的时序总是比真实浏览器慢一帧（headless 默认就是 reduce）。
 *
 * ## 现在的口径：同任务三步收敛，DOM 说了算
 *
 *   ① 用模型估值写第一落点（零 DOM 读取，快）；
 *   ② 循环（≤4 轮，全在同一个同步任务里）：目标行已渲染 ⇒ 用它的 rect 补差；
 *      没渲染 ⇒ 用视口里已渲染的一段做「局部密度比」把模型距离缩放到真实尺度；
 *      每写一次都发一个**非空选区事务**逼 `DocView.update()` 重算垫片；
 *   ③ 收敛后 `focus()`，然后 `pinContentHeight()`。
 *
 * 关键是**不跨帧**：同一任务内的多次写入不会产生中间 paint，用户只看到最终位置。
 * 只要把校正摊到 rAF/定时器里，中间态就一定会被画出来 —— 第三十二～三十三轮的
 * 8 拍 settle、第三十四轮的 rAF 兜底，失败都在这一点上。
 *
 * ## 为什么不做"跳转前全量精确化"了
 *
 * 模型对中文长文系统性低估 30%（`measureTextSize` 只认纯 ASCII 行，退回英文样本
 * ⇒ charWidth 8px，实测平均 14.5px），所以旧实现先花 760–1000ms 全量测量再跳。
 * 实测这篇 14002 行的散文**第一下点击同步成本 992ms** —— 用户感受就是"点一下卡住
 * 一秒"，卡顿之后的重排又叠加成"跳过去再抖一下"。落点改由上面三步收敛负责后，
 * 模型准不准都能贴顶，这笔成本就不必付了。
 *
 * 其余保留结论：
 *   · **不用 `EditorView.scrollIntoView` effect**：它在未测量区域算错坐标（实测跳
 *     70% 处直接落到文末 st=580227 / 目标 405740），且会滚动所有可滚祖先。
 *   · **不用 `coordsAtPos` 二次校正**：它读上一次 measure 的缓存，会把这次滚动重复
 *     计入一次（第二十九轮实测第一次点击落到 29068 / 目标 4436）。
 *   · 不写 `scroll-behavior: smooth`：目录跳转是一次性定位，动画会让"点完立刻读"
 *     的判据拿到中间态。
 */
function clampEditorScroll(v: number): number {
  const sc = view?.scrollDOM
  if (!sc) return 0
  const max = sc.scrollHeight - sc.clientHeight
  return Math.max(0, Math.min(v, max > 0 ? max : 0))
}

/** 立刻跑一轮 CM6 的 measure（内部 API；不可用时静默退回，由下一拍的 DOM 校正兜住）。 */
function refreshMeasure(v: EditorView): void {
  const inner = v as unknown as { measure?: (flush?: boolean) => void }
  if (typeof inner.measure !== 'function') return
  try {
    inner.measure()
  } catch {
    /* 内部 API 不可用：不影响跳转，只是垫片晚一拍 */
  }
}

/** 在**已渲染**的行里找 pos 所在行的 DOM（找不到说明该行还没进渲染窗口）。 */
function renderedLineEl(v: NonNullable<typeof view>, pos: number): HTMLElement | null {
  const want = v.state.doc.lineAt(pos).number
  const lines = v.contentDOM.querySelectorAll<HTMLElement>('.cm-line')
  for (const el of Array.from(lines)) {
    try {
      if (v.state.doc.lineAt(v.posAtDOM(el, 0)).number === want) return el
    } catch {
      /* widget / 非正文节点：跳过 */
    }
  }
  return null
}

function revealEditorLine(ln: number): void {
  const v = view
  if (!v) return
  const total = v.state.doc.lines
  const pos = v.state.doc.line(Math.min(Math.max(1, ln), total)).from
  /*
   * 【第三十五轮 · 关键修正】**不再在点击路径上做全量精确化**。
   *
   * 第三十一～三十四轮把"跳转前先 `exactifyHeightModel()`"当作前置条件：模型不精确
   * ⇒ 落点错 ⇒ 先花 760–1000ms 把全文测准。实测这篇 14002 行的散文，第一下点击
   * 的同步成本 **992ms**（`tmp/probe/jump-seq.mjs`）—— 用户感受到的就是"点一下
   * 卡死一秒"，而卡顿本身又和随后的重排叠加成"跳过去又抖一下"。
   *
   * 现在落点改由**同任务内的三步收敛**负责（见下方循环），模型准不准都能贴顶，
   * 因此这里不再付那笔成本；延迟精确化仍保留在 `scheduleExactify` 的空闲路径上，
   * 它只服务于 `pinContentHeight` 的封顶。
   */
  const sc = v.scrollDOM
  const margin = JUMP_MARGIN_PX

  /** 模型给出的目标行顶边（文档坐标）。中文长文里它是估值，只当**第一落点**用。 */
  const modelTop = (): number => {
    try {
      return v.lineBlockAt(pos).top + v.documentPadding.top
    } catch {
      return Number.NaN
    }
  }

  /** 写 scrollTop，返回**读回值**（引擎可能把超界值钳掉，不能假定写入即生效）。 */
  const write = (px: number): number => {
    const next = clampEditorScroll(px)
    if (Math.abs(sc.scrollTop - next) >= 0.5) sc.scrollTop = next
    return sc.scrollTop
  }

  /**
   * 写完必须逼 CM6 重算视口与垫片。
   *
   * `DocView.update()` 只在**非空** ViewUpdate 时跑，而垫片（`.cm-gap`）就是它按新
   * 视口重算的。光标已经在目标行时 `{selection:{anchor:pos}}` 是空事务
   * （`update.empty == true`），垫片会停在旧视口的高度上 —— 那一帧滚动条在目标处、
   * 正文还被旧垫片顶在视口外，就是用户说的"残影"。先挪一格再回来，保证事务非空。
   */
  const refresh = (): void => {
    const cur = v.state.selection.main
    if (cur.anchor === pos && cur.head === pos) {
      v.dispatch({
        selection: { anchor: pos < v.state.doc.length ? pos + 1 : Math.max(0, pos - 1) },
      })
    }
    v.dispatch({ selection: { anchor: pos } })
    refreshMeasure(v)
  }

  /**
   * 目标行还没进渲染窗口时的位置推算：用视口里已渲染的一段做**局部密度比**。
   *
   * 模型绝对值不可信（实测这篇全文总高比真值少 30%，行 9801 的顶边差 9.4 万 px），
   * 但**同一区域内的相对密度**是稳的 —— real/model ≈ 1.4。把"锚点行 → 目标行"的
   * 模型距离按这个比值缩放，一次就能把误差压进一屏，下一轮交给 rect 补差收尾。
   */
  const densityGuess = (): number => {
    const nodes = v.contentDOM.querySelectorAll<HTMLElement>('.cm-line')
    if (nodes.length < 2) return Number.NaN
    const head = nodes[0]
    const tail = nodes[nodes.length - 1]
    let a = -1
    let b = -1
    try {
      a = v.posAtDOM(head, 0)
      b = v.posAtDOM(tail, 0)
    } catch {
      return Number.NaN
    }
    let ma = 0
    let mb = 0
    try {
      ma = v.lineBlockAt(a).top
      mb = v.lineBlockAt(b).bottom
    } catch {
      return Number.NaN
    }
    const sr = sc.getBoundingClientRect()
    const ra = head.getBoundingClientRect().top - sr.top + sc.scrollTop
    const rb = tail.getBoundingClientRect().bottom - sr.top + sc.scrollTop
    const modelH = mb - ma
    const realH = rb - ra
    if (!(modelH > 0) || !(realH > 0)) return Number.NaN
    const ratio = realH / modelH
    // 视口里混进代码块 / 表格这类异形块时比值不可信：宁可不动，交给下一轮 rect 补差。
    if (ratio < 0.5 || ratio > 2.5) return Number.NaN
    const mt = modelTop()
    if (!Number.isFinite(mt)) return Number.NaN
    return ra + (mt - ma) * ratio
  }

  /*
   * 第一落点用模型估值（零 DOM 读取、最快），随后在**同一个同步任务**里收敛：
   * 每轮都是"写 scrollTop → 逼 CM6 重建视口与垫片 → 量一次"。中间的滚动位置
   * 不会被绘制（同一任务内不会有 paint），所以用户只看到最终位置 ——
   * 这就是"没有残影、没有抖动"的全部要求，也是唯一可靠的做法：只要还跨帧，
   * 中间态就一定会被画出来。
   */
  const first = modelTop()
  if (!Number.isFinite(first)) return
  let last = write(first - margin)
  refresh()
  for (let i = 0; i < 4; i += 1) {
    const el = renderedLineEl(v, pos)
    if (el) {
      // ① 目标行已渲染：rect 就是真值，与模型准不准无关。
      const delta = el.getBoundingClientRect().top - sc.getBoundingClientRect().top - margin
      if (Math.abs(delta) <= 1) break
      const after = write(sc.scrollTop + delta)
      if (Math.abs(after - last) < 1) break // 被引擎钳住、没推进：别在原地打转
      last = after
      refresh()
      continue
    }
    // ② 目标行不在渲染窗口：按局部密度比推算下一次落点。
    const guess = densityGuess()
    if (!Number.isFinite(guess)) break
    const after = write(guess)
    if (Math.abs(after - last) < 1) break
    last = after
    refresh()
  }
  pinContentHeight()
  /*
   * 焦点放到最后：`view.focus()` 会让浏览器把光标滚进视野，此时光标已在视口顶部，
   * 那次原生滚动是空操作。反过来（先 focus 再跳）会把刚写好的 scrollTop 顶掉 ——
   * 这是"点了没反应 / 要点两次"的另一半成因。
   */
  v.focus()
}


/**
 * 【第三十四轮 · 重写】预览态跳转定位：**一次写入，不再有后续校正**。
 *
 * 第三十三轮那套"区间强制 → 写 → 两帧后摘类 → 再校正"是在跟
 * `content-visibility: auto` 搏斗：块被跳过时只有 88px 占位，几何全是假的，
 * 所以必须临时把块布局出来才能算出真位置。而"摘类"本身又会再触发一次布局，
 * 页面被滚动锚定重新摆位 —— 实测每次点击总高缩水 10–27%，两帧后的那次校正
 * 实际发生在 **+1202ms**，用户看到的是"跳过去、过一秒又动一下"。
 *
 * 现在 `markdown.css` 已撤销块级跳过（见该文件顶部注释：行业做法 + 实测对照），
 * 预览的文档几何**自渲染起就是真值且恒定**，于是跳转退化成一件简单的事：
 * 量一次目标标题的文档坐标 → 写 scrollTop → 完成。没有任何类翻转、没有 rAF
 * 校正、没有第二次写入。
 *
 * 保留一次**同帧**校验：读 rect 会强制刷新布局，若此刻真有 ±1px 以上的残差
 * （字体加载完成、图片撑开），就地补掉，仍然只有一次 paint 被看到。
 * 超过一屏的偏差不补 —— 那说明目标节点已被 v-html 重渲染（脱离文档的节点
 * rect 恒为 0），补了等于把视口写进错误位置，交给下一次点击更安全。
 *
 * 找不到目标节点 = 预览还在渲染（`renderWithMath` + Shiki 是异步的），
 * 记下待办由 `@rendered` 回调补跳 —— 否则用户必须点第二次。
 */
let pendingPreviewJump: number | null = null

function revealPreviewLine(n: number): void {
  const scroller = previewRef.value?.rootEl()
  if (!scroller) return
  const el = scroller.querySelector<HTMLElement>(`[data-line="${n}"]`)
  if (!el) {
    pendingPreviewJump = n
    return
  }
  pendingPreviewJump = null

  const sr = scroller.getBoundingClientRect()
  const target = el.getBoundingClientRect().top - sr.top + scroller.scrollTop - JUMP_MARGIN_PX
  const max = scroller.scrollHeight - scroller.clientHeight
  const want = Math.max(0, Math.min(target, max > 0 ? max : 0))
  scroller.scrollTop = want

  // 同帧校验（同一次 paint 内的第二次读，不会产生额外的可见帧）。
  const sr2 = scroller.getBoundingClientRect()
  const delta = el.getBoundingClientRect().top - sr2.top - JUMP_MARGIN_PX
  if (Math.abs(delta) > 1 && Math.abs(delta) <= scroller.clientHeight) {
    const max2 = scroller.scrollHeight - scroller.clientHeight
    scroller.scrollTop = Math.max(0, Math.min(scroller.scrollTop + delta, max2 > 0 ? max2 : 0))
  }
}

/** 预览渲染完成：补做渲染前就请求过的跳转（见 `pendingPreviewJump`）。 */
function onPreviewRendered(): void {
  /*
   * 【第三十三轮】v-html 重建了整个正文 ⇒ 旧块引用全部脱离文档（对其测 rect
   * 一律返回 0），几何缓存与前缀必须作废重扫。不在这里作废的话，正文长度相同
   * 的重渲染（切编辑再切回预览）会撞上同一个失效键，索引指向死节点。
   */
  invalidatePreviewGeom()
  attachSync()
  // v-html 重建可能换掉滚动容器；核对一次，别让大纲监听挂在旧节点上。
  ensureOutlineTracking()
  if (pendingPreviewJump !== null) {
    const n = pendingPreviewJump
    pendingPreviewJump = null
    revealPreviewLine(n)
  }
}

/** 信息面板里点另一篇笔记：直接换路由（编辑器随 uid 重新加载）。 */
function openNote(target: string, line?: number): void {
  // 5.6 跳转协议：反链上下文行携带 `line`（该行在**被打开的那篇**里，服务端
  // 返回的 contexts[].line 就是来源笔记里的命中行）。出链**不能带** ——
  // OutgoingLink.line 是链接写在**当前篇**里的行号，带到目标篇没有意义。
  if (line !== undefined && Number.isFinite(line) && line >= 1) {
    void router.push({ path: `/note/${target}`, query: { line: String(Math.floor(line)) } })
    return
  }
  void router.push(`/note/${target}`)
}

// ── 5.4 跳转后关键词高亮（复用 @codemirror/search，不自建匹配逻辑）──────

/**
 * 从搜索面板跳转进来时，把关键词装进 CM6 的搜索状态并跳到首个匹配。
 *
 * 必须**先**有 `search()` 扩展（见 createEditor），否则 `setSearchQuery`
 * 这个 StateEffect 没有任何字段处理它 —— 表现为"跳进来了但什么都没高亮"，
 * 且不报任何错。
 */
function applySearchNav(): void {
  const term = takeSearchNav()
  if (!term || !view) return
  try {
    view.dispatch({
      effects: setSearchQuery.of(new SearchQuery({ search: term, caseSensitive: false })),
    })
    findNext(view)
    view.focus()
  } catch {
    /* 高亮失败不影响正文本身，静默降级（用户仍停在正确的笔记上） */
  }
}

// ── 5.6：可视区顶部行号 → 大纲条目高亮 ─────────────────────────────────
//
// 【第七轮代码审查补录】5.6 的大纲面板要求三件事：① 从渲染结果提取 h1–h6；
// ② 点击条目平滑滚动；③ **监听编辑器滚动，当前滚动位置对应的大纲条目高亮
// （滚动事件 100 ms 节流）**。前两件已落地，第三件完全没有 —— 编辑器没有把
// "现在看到第几行"告诉面板，面板也就无从高亮。
const activeLine = ref(1)

/*
 * 【第十一轮 · 整段重写】大纲高亮 = **一个滚动监听 + 一条 rAF 合并**，
 * 编辑 / 预览共用同一套（此前是两套，且两套都不工作）。
 *
 * 为什么推翻原设计（实测证据在 `scripts/ui/acc-ui11.mjs`）：
 *
 *   ① **编辑态的监听挂在永不滚动的元素上**。CM6 此前是自动高度，真正的滚动
 *      容器是外层的 `.body-main`；`view.scrollDOM` 的 `clientHeight ===
 *      scrollHeight === 4150`，**一次 scroll 事件都不发**。实测编辑态从 0 滚到
 *      100%，高亮下标恒为 -1。
 *   ② **预览态用 IntersectionObserver 是错的**。IO 只能回答"谁进入了判定带"，
 *      而"当前章节"是**最后一个越过阅读线的标题** —— 这是位置问题不是相交
 *      问题。更要命的是尾部必错：最后一个章节比视口短时，它的标题**永远进
 *      不了顶部判定带**，实测滚到底大纲停在倒数第四章不动（8 章只走到第 5 章）。
 *
 * 新设计（行业通例，VitePress / MDN / Typora 目录同款）：
 *   · 阅读线 = 滚动容器顶部 + 8px；当前章节 = **最后一个顶边 ≤ 阅读线的标题**；
 *   · 触底时直接取**最后一个标题**（tail fix，否则尾部章节永远高亮不到）；
 *   · 每帧至多算一次（rAF），且 `scrollTop` 没变就早退；
 *   · 面板不可见时**一个监听都不挂**。
 *
 * 两个形态只有"行号怎么来"不同，判定逻辑完全共用：
 *   · 编辑 / 分屏：CM6 的 `lineBlockAtHeight`（高度树二分，O(log n)，不碰 DOM）；
 *   · 预览：**在缓存下来的真值顶边上二分**（见下方"预览态几何"整段 ——
 *     第三十四轮撤销了块级 `content-visibility`，全文几何都是真值，
 *     缓存只是省 DOM 读，不再需要"只信前缀"那套降级）。
 */
/** 阅读线：滚动容器顶部再往下 8px（与 4.6 的行高口径无关，只是"已进入"的判据）。 */
const READ_LINE_OFFSET = 8
/**
 * 触底哨兵行号：比任何真实行号都大 ⇒ InfoPanel 的二分必然落在**最后一个**标题。
 *
 * 必要性见上面的 tail fix：最后一个章节比视口短时，它的标题永远到不了阅读线，
 * 不做这条处理就是"滚到最后三章，大纲仍停在第四章"。
 */
const OUTLINE_TAIL_LINE = Number.MAX_SAFE_INTEGER

let activeLineRaf = 0
/** 上一次计算时的 scrollTop：用于"位置没变就不算"这道早退闸。 */
let lastOutlineScrollTop = -1
/**
 * 【第十八轮】**跳转抑制窗**（时间戳，与第十六轮分屏 `syncUntil` 同模式）。
 *
 * 点击大纲跳转时，CM6 的 measure / 锚点补偿在随后几十毫秒里还会写好几次
 * `scrollTop`（视口切换的重排中间态）。滚动监听若照常重算，会按**跳转中间
 * 态**的位置算出错误行，把刚点击的高亮改掉 —— 实测编辑态点击第 0 章，
 * `activeLine` 被中间态改成第 3 章所在行（acc-ui11 抓到 afterClick=3）。
 * 预览态没有 CM6 故不受影响，但两模式用同一道闸更稳。
 *
 * 窗内一律不重算（高亮稳定保持在用户点击项）；窗外第一次 scroll 按真实
 * 位置算 —— 跳转已收敛，算出来就是目标章节，值一致、无跳变。
 * 300ms 覆盖"双 rAF 校正（≈32ms）+ CM6 后续 measure 收敛"的全过程；
 * 真人在窗内立刻反滚是小概率，代价仅是丢一次高亮更新，下次滚动即恢复。
 */
let jumpSuppressUntil = 0
let outlineListening = false
/** 当前挂着监听的滚动容器（编辑 / 分屏 = CM6 的 scroller；预览 = `.np-body`）。 */
let outlineScroller: HTMLElement | null = null

/*
 * ── 预览态几何：**全文真值 + 二分**（第三十四轮重写）───────────────────────
 *
 * 前提变了：`markdown.css` 不再给顶层块加 `content-visibility: auto`
 * （撤销理由与实测对照见该文件顶部）。于是预览的排版**从渲染完成那一刻起就是
 * 真值**，而且整个会话里不变 —— 除非正文、宽度或图片把高度改了。
 *
 * 因此这里退回最朴素、也最接近行业实现的做法（VitePress / MDN / Typora 的
 * 目录同款）：缓存每个标题的**文档坐标顶边**，滚动时在缓存上二分。
 *
 * 失效键 = 容器 + 正文长度 + 内容宽 + scrollHeight，四项都必要：
 *   · 容器 —— 预览 ↔ 编辑切换会整体重挂 DOM，旧节点脱离文档后 rect 恒为 0
 *     （对死节点二分恒命中第 0 项，表现为"永远高亮第一个标题"）；
 *   · 正文长度 —— 同一容器内重渲染（编辑后切回预览）；
 *   · 内容宽 —— 宽度变 ⇒ 换行变 ⇒ 全部顶边失效；
 *   · scrollHeight —— 图片 / 字体（Shiki 异步着色）撑开高度，长度与宽度都没变，
 *     只有总高变了。少了这一项，插图加载后大纲会整体偏移。
 *
 * 第三十三轮那套 frontier / `.jump-measure` / 延迟修补，全部是"块被跳过 ⇒
 * 只有前缀可信"的产物。前提消失后它们只剩复杂度与副作用（实测每次点击让总高
 * 缩水 10–27%，并触发一次 +1202ms 的延迟校正 = 用户报的"跳完又动一下"）。
 */
/** 预览态：文档序的标题节点。 */
let previewHeads: HTMLElement[] = []
/** 与 `previewHeads` 同序的**文档坐标顶边**（相对滚动内容顶部）。 */
let previewTops: number[] = []
/** 几何缓存对应的滚动容器（换容器 = 换 DOM，必须重建）。 */
let previewScrollerEl: HTMLElement | null = null
/** 几何缓存的失效键（正文长度 + 内容宽 + 总高）。 */
let previewGeomKey = ''
let fallbackOutline: ReturnType<typeof buildOutline> | null = null

/**
 * 该监听谁 —— **不能写死 `view.scrollDOM`**。
 *
 * 预览态下编辑器是销毁的（`view === null`），且真正滚动的是 `.np-body`；
 * 分屏态下大纲跟的是编辑那一栏，故仍取 `view.scrollDOM`。
 */
function pickOutlineScroller(): HTMLElement | null {
  if (mode.value === 'preview') return previewRef.value?.rootEl() ?? null
  return view?.scrollDOM ?? null
}

/** 清空几何缓存（换容器 / 重渲染 / 摘监听时调用）。 */
function invalidatePreviewGeom(): void {
  previewScrollerEl = null
  previewGeomKey = ''
  previewHeads = []
  previewTops = []
  fallbackOutline = null
}

/**
 * 预览态：标题索引与顶边**失效才重建**。
 *
 * 一次重建读 N 次 rect（N = 标题数；实测 1001 个约 2–4ms，第一次读触发一次
 * 布局、其余命中缓存）—— 只在失效键变化时付，滚动路径上零 DOM 读。
 */
function ensurePreviewGeom(scroller: HTMLElement): void {
  const key = `${contentRef.value.length}|${scroller.clientWidth}|${scroller.scrollHeight}`
  if (scroller === previewScrollerEl && key === previewGeomKey) return
  previewScrollerEl = scroller
  previewGeomKey = key
  fallbackOutline = null
  previewHeads = Array.from(scroller.querySelectorAll<HTMLElement>('h1,h2,h3,h4,h5,h6'))
  const sr = scroller.getBoundingClientRect()
  const st = scroller.scrollTop
  previewTops = previewHeads.map((h) => h.getBoundingClientRect().top - sr.top + st)
}

/** 预览标题 → 大纲行号。优先 `data-line`（lines.ts 给 heading_open 打了），退化按序配对。 */
function headingToLine(index: number): number | null {
  const el = previewHeads[index]
  if (!el) return null
  const dl = el.getAttribute('data-line')
  if (dl) {
    const n = Number.parseInt(dl, 10)
    if (Number.isFinite(n) && n > 0) return n
  }
  // 退化：预览里的第 i 个标题 ↔ 大纲的第 i 项。数量不一致时宁可不高亮，
  // 也不要高亮错（高亮错比不高亮更容易被当成 bug）。
  fallbackOutline ??= buildOutline(contentRef.value)
  if (fallbackOutline.length !== previewHeads.length) return null
  return fallbackOutline[index]?.line ?? null
}

/**
 * 预览态：阅读线之上最靠下的那个标题的下标（找不到返回 -1）。
 *
 * 顶边数组单调递增（文档序），故直接二分 —— 这是 4.6 目录高亮的通例口径：
 * "当前章节 = 最后一个顶边 ≤ 阅读线的标题"。**不碰 DOM**，每帧都能跑。
 */
function previewActiveIndex(scroller: HTMLElement): number {
  ensurePreviewGeom(scroller)
  if (previewTops.length === 0) return -1
  const y = scroller.scrollTop + READ_LINE_OFFSET
  let lo = 0
  let hi = previewTops.length - 1
  let ans = -1
  while (lo <= hi) {
    const mid = (lo + hi) >> 1
    if (previewTops[mid] <= y) {
      ans = mid
      lo = mid + 1
    } else {
      hi = mid - 1
    }
  }
  return ans
}

function computeActiveLine(): void {
  // 跳转抑制窗内不重算（见 jumpSuppressUntil 声明处：挡住 CM6 重排中间态）。
  if (performance.now() < jumpSuppressUntil) return
  const scroller = outlineScroller
  if (!scroller) return

  // 早退闸：滚动位置没变就什么都不做（惯性滚动下每帧都来事件，而多数时候
  // 章节其实没变）。这是整条链路里最便宜的一道闸。
  const top = scroller.scrollTop
  if (top === lastOutlineScrollTop) return
  lastOutlineScrollTop = top

  /*
   * 触底 → 最后一个标题（tail fix，见 OUTLINE_TAIL_LINE 的说明）。
   *
   * 容差不能只写 2px：CM6 对**尚未测量**的行块用估算高度，滚到尾部时它会边
   * 测边把 `scrollHeight` 往上抬 —— 实测"按旧 max 滚到底"之后仍差出约 50px，
   * 写成 2px 就判不出触底，大纲会从第 7 章倒退回第 6 章（第十一轮实测）。
   * 取 `max(24px, 一屏的 10%)`：既覆盖重测量带来的抖动，又不会在正常滚动中
   * 过早切换（10% 一屏 ≈ 用户已经读到最后一段）。
   */
  const max = scroller.scrollHeight - scroller.clientHeight
  const slack = Math.max(24, Math.round(scroller.clientHeight * 0.1))
  if (max > 0 && top >= max - slack) {
    activeLine.value = OUTLINE_TAIL_LINE
    return
  }

  if (mode.value === 'preview') {
    const i = previewActiveIndex(scroller)
    if (i < 0) return
    const ln = headingToLine(i)
    if (ln !== null) activeLine.value = ln
    return
  }

  /*
   * 编辑 / 分屏：`lineBlockAtHeight` 是 CM6 作者在 issue 里给的标准做法 ——
   * 高度树上做一次二分（O(log n)），比 `posAtCoords`（要经 DOM 坐标映射）贵
   * 一个量级地省。传的是**文档相对高度**，故 `rect.top - view.documentTop`
   * （marijn 原话："Pass rect.top - editor.documentTop"）。
   *
   * 不要用 `view.viewport.from` 取行号：viewport 在可视区外还包一圈 1000px
   * 渲染余量，报的是"可视区顶部再往上 500–1000px 处"的行 —— 大纲会系统性
   * 滞后一到两个章节（第五轮踩过，已回退）。
   */
  if (!view) return
  try {
    const rect = scroller.getBoundingClientRect()
    const block = view.lineBlockAtHeight(rect.top - view.documentTop + READ_LINE_OFFSET)
    const ln = view.state.doc.lineAt(block.from).number
    if (ln > 0) activeLine.value = ln
  } catch {
    // 编辑器尚未布局完成 / 文档为空时保持上一次的值，不影响其它功能。
  }
}

function onOutlineScroll(): void {
  // 滚动改变选区在屏幕上的位置（也可能让它滚出可视区），浮层要跟着走。
  requestAnchor()
  scheduleActiveLineRefresh()
}

/**
 * 排一次 `computeActiveLine`（rAF 合帧，每帧至多一次）。
 *
 * 与滚动共用同一个 rAF 闸门，故"一边滚一边打字"也只算一次。
 * 面板不可见时直接返回 —— 与 `attachOutlineTracking` 的"不可见零成本"同源。
 */
function scheduleActiveLineRefresh(): void {
  if (!outlineVisible.value) return
  if (activeLineRaf !== 0) return
  activeLineRaf = window.requestAnimationFrame(() => {
    activeLineRaf = 0
    // 早退闸比的是 scrollTop，而正文变化时 scrollTop 往往没动 ——
    // 不强制失效一次，这次重算会被那道闸挡掉（等于没排）。
    lastOutlineScrollTop = -1
    computeActiveLine()
  })
}

/** 信息面板（大纲）当前是否可见 —— 不可见就一个监听都不挂。 */
/*
 * 【第三轮专项审查】大纲同步的可见性判据**必须落到"大纲那个标签"**，
 * 不能停在"信息面板开着"。
 *
 * 信息面板有四个标签（大纲 / 出链 / 反向链接 / 思维导图）。原判据
 * `activePanel === 'info'` 只认面板不认标签 —— 用户停在"出链"时，大纲一个
 * 像素都没渲染，滚动监听却照挂、`computeActiveLine` 照跑（每帧一次
 * `lineBlockAtHeight` + 一次二分）。这正是"不可见就零成本"该覆盖的场景。
 *
 * 组件内部的 `tab` 父级拿不到，故由 InfoPanel 通过 `outline-visible` 事件
 * 上报（声明处有完整理由）；初值取 `true` 与组件的默认标签一致，这样
 * 挂载时的那次 `immediate` 上报是**无变化的赋值**，不会引发动荡。
 */
const outlineTabOn = ref(true)
const outlineVisible = computed(() => activePanel.value === 'info' && outlineTabOn.value)

function onOutlineVisible(v: boolean): void {
  outlineTabOn.value = v
}

/**
 * 容器还没挂载时不能静默放弃：有限次 rAF 重试补挂。
 *
 * `outlineVisible` 一旦从 false→true，watch 只会在那一拍调一次
 * `attachOutlineTracking`；若此刻预览组件还没建好（`previewRef.value === null`），
 * 旧实现直接 return，此后再没有任何时机补挂 —— 高亮永久失效且不报错。
 */
let outlineAttachTries = 0

function attachOutlineTracking(): void {
  if (outlineListening) return
  const sc = pickOutlineScroller()
  if (!sc) {
    if (outlineAttachTries < 10) {
      outlineAttachTries += 1
      window.requestAnimationFrame(() => {
        if (outlineVisible.value && !outlineListening) attachOutlineTracking()
      })
    }
    return
  }
  outlineAttachTries = 0
  outlineScroller = sc
  sc.addEventListener('scroll', onOutlineScroll, { passive: true })
  outlineListening = true
  refreshActiveLine()
}

/**
 * **自愈入口**：容器换了就重挂，没换就什么都不做。
 *
 * resize / 断点切换 / 预览重渲染都可能替换 `.np-body` 或让 InfoPanel 重新挂载，
 * 而 `outlineVisible` 的真值没变 ⇒ 没有任何 watch 会被触发。此时旧监听要么
 * 挂在已脱离文档的节点上，要么压根没挂上：两种都表现为"滚动时大纲不动"。
 * 这是低频路径，一次比较 + 一次重挂的成本可以忽略。
 */
function ensureOutlineTracking(): void {
  if (!outlineVisible.value) return
  const sc = pickOutlineScroller()
  if (!sc) {
    if (!outlineListening) attachOutlineTracking()
    return
  }
  if (outlineListening && outlineScroller === sc) return
  detachOutlineTracking()
  attachOutlineTracking()
}

function detachOutlineTracking(): void {
  /*
   * 【第十三轮】守卫**只判标志位，不判 `view`**。
   *
   * 原写法 `if (!view || !outlineListening) return`：预览态下 `view` 已销毁
   * 为 null，这次调用直接返回、**标志位保持 true**。之后切回编辑态时
   * `attachOutlineTracking` 又被 `if (..., outlineListening) return` 挡住 ——
   * 高亮监听从此再也挂不上。
   */
  if (!outlineListening) return
  outlineListening = false
  outlineAttachTries = 0
  outlineScroller?.removeEventListener('scroll', onOutlineScroll)
  outlineScroller = null
  // 预览态的几何缓存与信任边界一并作废：重新挂上时容器 / 内容可能已经换了，
  // 留着旧前缀只会让第一次判断用错坐标（宁可重扫，成本是几块 rect 读）。
  invalidatePreviewGeom()
  if (activeLineRaf !== 0) {
    window.cancelAnimationFrame(activeLineRaf)
    activeLineRaf = 0
  }
}

/** 面板打开 / 切形态时立刻算一次，否则要等第一次滚动才有高亮。 */
function refreshActiveLine(): void {
  lastOutlineScrollTop = -1 // 强制重算（早退闸要失效一次）
  computeActiveLine()
}

/*
 * 可见性变化时挂 / 摘监听。
 *
 * `flush: 'post'` 让它在 DOM 更新后再跑 —— 组件刚挂载时 view / previewRef 可能
 * 还没建好，同步跑会拿到 null 从而"挂了个空监听、之后再也不补"。
 */
watch(
  outlineVisible,
  (v) => {
    if (!v) {
      detachOutlineTracking()
      return
    }
    /*
     * 打开面板时要**立刻补一次正文**。
     *
     * 【第九轮 · 大纲恒为空的真 bug】这里原来还要求 `&& view`，而 `view` 只在
     * **编辑态**存在 —— 预览态下编辑器是销毁的（`destroyEditor`），`view` 为
     * null，于是这次补写**永远不执行**：用户打开一篇已有标题的笔记（默认预览）、
     * 点开信息面板，看到的是"这篇笔记还没有标题"。
     *
     * 【第十二轮 · 大纲只剩 H1 的真 bug】这里原来还有 `if (!panelContent.value)`
     * —— **只在空时才补**。于是第二次及以后打开面板，拿到的是**上一次**的快照：
     * 面板隐藏期间敲的 H2 / H3 全丢了。打开面板是低频动作，无条件刷一次
     * （一次 `doc.toString()`）完全值得。
     *
     * `currentText()` 自带兜底（`view ? doc : docText || note.content`），
     * 不需要调用方再判 `view`。
     */
    panelContent.value = currentText()
    attachOutlineTracking()
  },
  { flush: 'post' },
)

/*
 * **滚动容器换了就重新挂**：切编辑 / 预览 / 分屏、以及 CM6 实例重建
 * （换篇、`destroyEditor` 后再 `buildEditor`）—— 这四条的滚动容器都不同。
 *
 * 必须 watch 响应式的 `viewSeq` 而不是 `view`：`view` 是普通变量（非 ref），
 * `watch(() => view, ...)` 建立不起依赖、回调永不触发，是个静默失效的空 watch。
 *
 * 注意**不要**把 `contentRef` 放进依赖：正文每敲一个字就变，那样每击键都要
 * 摘挂一次监听。顶边缓存自己带失效键，不需要靠重挂来保证新鲜。
 */
watch([() => mode.value, viewSeq], () => {
  ensureOutlineTracking()
}, { flush: 'post' })

onBeforeUnmount(() => {
  detachOutlineTracking()
})

// ── 5.6 跳转协议：`/note/:uid?line=<行号>` ──────────────────────────────

/**
 * 落地 5.6「跳转协议（全局统一）」—— `/note/:uid?line=<行号>&anchor=<标题锚点 id>`。
 *
 * 协议原文的消费顺序是**有 `anchor` 优先**：滚动到该 id 对应的标题；无 `anchor`
 * 有 `line` 则滚动到该行；两者都无则打开到顶部。
 *
 * 【第六轮代码审查补录】此前只消费了 `line`，`anchor` 半边缺失 —— 5.6 明写
 * "编辑器消费顺序：有 `anchor` 则滚动到该 `id` 对应的标题"，而 5.3.1 的内部锚点
 * 链接与大纲跳转都走这一套。生产者（图谱节点 / 任务条目）虽在后续批次，
 * 但消费方是路由参数，属本批的编辑器职责，且成本极低。
 *
 * 与 5.3.1 的内部锚点链接**共用同一个滚动函数**（`scrollToAnchor`）：
 * 5.6 明文要求"复用同一套滚动函数，不得交给 Vue Router"。
 */
function applyLineJump(): void {
  const anchor = typeof route.query.anchor === 'string' ? route.query.anchor : ''
  if (anchor) {
    // 渲染是异步的（分屏态还要等 CM6 就绪），首帧可能还没有这个 id。
    // 只重试有限次：无限等会让"跳转到不存在的锚点"永远卡住。
    let tries = 0
    const tick = (): void => {
      if (scrollToAnchor(anchor)) return
      if (++tries < 20) window.setTimeout(tick, 50)
    }
    tick()
    return
  }
  const raw = route.query.line
  if (raw === undefined || raw === null) return
  const n = Number(raw)
  if (!Number.isFinite(n) || n < 1) return
  gotoLine(Math.floor(n))
}


// ── 换篇：同一条路由记录下的 uid 变化 ──────────────────────────────────

/**
 * **本批最关键的一处修复**：Vue Router 对同一条路由记录（`/note/:uid`）是
 * **复用组件实例**的 —— 从 `/note/A` 推到 `/note/B` 时组件不卸载、不重挂，
 * `onMounted` 不会二次执行。没有这个 watch 时：
 *
 *   · 信息面板点出链 / 反链、搜索面板点结果，地址栏变成 B，界面仍显示 A 的
 *     标题与正文，且**不报任何错**（用户点"跳转"看到的是纹丝不动）；
 *   · `onBeforeUnmount` 里"切换笔记立即 flush"那一段对此路径完全不生效
 *     （组件没有卸载），A 的未保存改动要等下一次巧合才落库。
 *
 * 依赖 `[uid, line]` 两者而不只 uid：同篇内只改行号（在反链面板里点当前篇的
 * 另一条上下文）也要能跳过去。
 */
watch(
  [() => uid.value, () => route.query.line, () => route.query.mode],
  async ([n, ln, md], [o, ol, od]) => {
    // 【第二十五轮】早退条件加 md：**同篇 + query 里出现 `?mode=edit`** 必须
    // 放行。典型路径：已在预览态打开今日笔记，再点侧栏「今日笔记」—— uid 没变、
    // line 没变，只有 query 多出 mode=edit。此前三者全同即早退，"空页给光标"
    // 的意图被整个吞掉：模式不切、URL 还残留 mode=edit，要等用户手动刷新才生效。
    if (n === o && ln === ol && md === od) return
    if (n !== o) {
      // 拆分提示是**针对某一篇**的：换篇后它还挂着会指向一篇用户已经离开的笔记。
      splitNotice.value = null
      // 与 onBeforeUnmount 同一口径：先把旧篇这一拍 flush 掉再换篇。
      //
      // 【第二十四轮】目标 uid 必须是**旧篇**（watch 的 `o`）：此时路由已经变
      // 了，`doSave` 若自己取 `uid.value` 会把旧正文存到新笔记上（见该函数
      // `targetUid` 参数的说明）。
      if (timer !== null) {
        clearTimeout(timer)
        timer = null
        if (dirty.value && !readOnly.value) await doSave(false, o ?? note.value?.uid)
      }
      // load() 内部会：灌正文（view 存在时直接 dispatch）、重置 metadata 基准、
      // 重排统计、检查草稿、消费搜索跳转高亮。
      await load()
    }
    /*
     * 【新建即编辑 · 意图消费】编辑器已被 KeepAlive 缓存、组件不会重新挂载时，
     * "初始值消费"那条路径走不到（mode 还是上一次的值）。这里补上：
     * 带 `?mode=edit` 进来就切到编辑态（watch(mode) 负责重建编辑器）。
     *
     * 【第二十五轮】去掉 `n !== o` 前提：同篇也要能消费（见上方早退条件处
     * 的说明）。mode 已是编辑态时不动它（setMode 同值不触发重建，但跳过更稳）。
     */
    if (route.query.mode === NEW_NOTE_EDIT_QUERY) {
      if (mode.value !== 'edit') setMode('edit')
      consumeEditIntent()
    }
    /*
     * 【第十一轮】换篇后的**编辑器存在性兜底**。
     *
     * `setMode('edit')` 在 mode 已经是 'edit' 时**不改变值**，`watch(mode)`
     * 因此不触发、`buildEditor()` 不会被调用。正常情况下编辑器本就该还在
     * （换篇不销毁编辑器是本组件的既定口径），但只要它在某个路径下丢了
     * （宿主被卸载、KeepAlive 上限为 2 把实例挤出去…），用户看到的就是
     * "标题能改、正文点不动"，且**没有任何报错**。
     *
     * 这里补一次"该有却没有就建"：成本是一次 `view` 判空（零开销），
     * 换来的是这条静默失效路径永远不成立。
     */
    if (n !== o && mode.value !== 'preview' && !view) {
      await nextTick()
      buildEditor()
    }
    /*
     * 【第九轮 · 打开已有笔记一律预览】
     *
     * `mode` 是组件级状态，而 KeepAlive 复用实例 —— 上一轮停在编辑态时，
     * 点另一篇笔记会**继承编辑态**。两种入口的语义必须分开：
     *   · 新建（`?mode=edit`）→ 编辑：笔记是空的，让用户直接写；
     *   · 打开已有笔记 → 预览：第一诉求是"看"，误触改字的代价由用户承担。
     * 故换篇且没有 `?mode=edit` 时，强制回预览。
     */
    if (n !== o && route.query.mode !== NEW_NOTE_EDIT_QUERY) {
      setMode('preview')
    }
    applyLineJump()
  },
)
</script>

<template>
  <div
    class="editor"
    :class="{
      'editor-focus': focusMode,
      'editor-immersive': immersive,
      'editor-immersive-read': immersive && mode === 'preview',
    }"
  >
    <!--
      5.10.2 /【第二十五轮】：工具栏「插入图片」「插入附件」的原生文件选择器。

      挂在 `.editor` 根部而不是 `.toolbar` 内：工具栏那层有 overflow / contain
      上下文，隐藏节点被裁剪后，部分浏览器不会为它弹出系统文件对话框。
      两个 input 静态绑定各自的 accept，避免"点按钮与改 accept 在同一拍"的时序坑。
    -->
    <input
      ref="imageFileInput"
      class="ed-file-input"
      type="file"
      :accept="IMAGE_ACCEPT"
      multiple
      aria-label="选择本地图片"
      tabindex="-1"
      @change="onPickedFiles($event, 'image')"
    />
    <input
      ref="attachFileInput"
      class="ed-file-input"
      type="file"
      :accept="FILE_ACCEPT"
      multiple
      aria-label="选择本地附件"
      tabindex="-1"
      @change="onPickedFiles($event, 'file')"
    />

    <!-- 4.4.2.1 标题栏 -->
    <header class="titlebar">
      <!--
        【第六十一轮 · 删掉这里的汉堡】用户实测："平板端显示笔记正文的那一栏顶部左侧
        有个侧边栏展开按钮，而显示全部笔记列表的那一栏顶部左侧也有侧边栏折叠按钮，
        是否重复了？"—— 确实重复。

        抽屉入口**应当只出现在最左侧那一栏的标题行**（`.list-burger`，列表页）。
        本按钮的可见区间是 600–1080px（<600 隐藏、≥1081 隐藏），而这一段里
        列表栏**始终与编辑器并排**，它自己的汉堡就在左边 8px 处 —— 同一屏上有两个
        同义按钮，中间只隔一条分隔线，用户会以为是"两个不同的开关"。

        行业口径一致：VS Code / Obsidian / Notion / Bear 在双栏或三栏形态下，
        侧栏开关只出现在**最左栏**的标题行，不会每栏各摆一个。

        删掉之后 600–1080px 的入口仍在（列表栏汉堡）；<600px 仍是"返回首页 → 再开
        抽屉"那条路（第五十四轮已定），≥1081px 侧栏常驻，本来就不需要。
      -->
      <!--
        4.4.2.1：移动端返回箭头；桌面端面包屑（同一行的两种形态）。
        【第五轮】返回箭头的条件是"**列表列不可见**"而不是"非桌面"：
        600–1080px 是双栏，列表就在旁边，再给一个"返回首页"箭头是重复入口，
        而且它是移动端语汇，放在平板横屏上会让用户以为点了会退出当前布局。
        那一档改为**两者都不显示**，把宽度让给标题（1081px 起才上桌面面包屑）。
      -->
      <button
        v-if="!listColumnVisible"
        class="back"
        type="button"
        aria-label="返回首页"
        title="返回首页"
        @click="router.push('/')"
      >
        <ArrowLeft :size="20" />
      </button>
      <nav v-else-if="isDesktop && crumbs.length > 0" class="crumbs" aria-label="文件夹路径">
        <button
          v-for="(c, i) in crumbs"
          :key="c.id"
          class="crumb"
          type="button"
          @click="openFolderOf(c.id)"
        >
          {{ c.name }}<span v-if="i < crumbs.length - 1" class="crumb-sep" aria-hidden="true">/</span>
        </button>
      </nav>
      <!--
        标题：**预览态不是编辑上下文**（与"预览态正文编辑区不出现"同一口径，
        Obsidian / Notion / Bear 的阅读视图标题均为静态文本）。
        曾做成"预览态也给一个 readonly input"——仍可点击聚焦、还有一圈
        readonly 虚线边框，用户实测反馈"预览模式标题框可以被聚焦，且聚焦后
        外面有一层虚线"。故预览态改渲染不可聚焦的 <h1>，编辑 / 分屏保留输入框。
      -->
      <input
        v-if="mode !== 'preview'"
        v-model="title"
        class="title-input"
        :size="titleSize"
        :readonly="readOnly"
        placeholder="无标题"
        aria-label="笔记标题"
        @input="scheduleSave"
      />
      <h1 v-else class="title-text">{{ title || '无标题' }}</h1>
      <!--
        只读（回收站）的提示已由下方 4.10 的**提示条**承担，此处不再重复一行小字
        —— 同一信息出现两遍，用户会以为是两个不同的东西（与版本号只显示一处的
        口径一致）。
      -->
      <!--
        预览态的属性可改（第七十轮清理：这里曾写"预览中（只读）"，那是第六十八轮
        「预览=只读」误判留下的残迹 —— 已按行业口径回退，预览只影响正文形态，
        属性面板照常可编辑，只读只剩回收站一个来源）。只标模式，不标"只读"。
      -->
      <span v-if="!readOnly && mode === 'preview'" class="ro">预览中</span>
      <!--
        5.15.4 第 3 条：每日笔记的「昨天 / 明天」。**只在当前这篇是每日笔记时
        出现**（dailyDate 非空 = 它在 daily_notes 里有映射）。
        行业口径（Obsidian Daily Notes / Logseq / Roam / Notion 日记）一致：
        日记是连续的时间线，前后翻比"回列表再找"自然得多。
        标题本身已是日期（第二十四轮），所以这里只放箭头，日期进 title 提示，
        不在标题栏重复一遍文字。
      -->
      <div v-if="dailyDate" class="daily-nav">
        <button
          class="daily-nav-btn"
          type="button"
          :aria-label="`前一天的每日笔记（${shiftDailyDate(dailyDate, -1)}）`"
          :title="`前一天（${shiftDailyDate(dailyDate, -1)}）`"
          @click="gotoDaily(-1)"
        >
          <ChevronLeft :size="18" />
        </button>
        <button
          class="daily-nav-btn"
          type="button"
          :aria-label="`后一天的每日笔记（${shiftDailyDate(dailyDate, 1)}）`"
          :title="`后一天（${shiftDailyDate(dailyDate, 1)}）`"
          @click="gotoDaily(1)"
        >
          <ChevronRight :size="18" />
        </button>
      </div>
      <!--
        【第十二轮】右侧图标组（置顶 / 收藏 / 属性 / 信息 / 更多）单独成层。
        理由同 `.tb-row`：折叠时它必须贴在**可见区右缘**，而可见区右缘相对
        盒子右缘正好差一个 `--rail-shift` —— 用 `translateX(-rail)` 表达就是
        纯 transform，不用改 `padding-right`（布局）也就不会抖。
      -->
      <div class="title-right">
      <!--
        4.4.2.1：收藏 / 置顶两个图标开关，当前态高亮。

        【第七十七轮 · 补 hover 提示】用户原话："标题栏上，置顶，收藏按钮 hover
        时没有文字提示，请优化。" 同组另外三颗（属性 / 信息 / 更多）都有 `title`，
        只有这两颗漏了 —— 一排图标按钮里"有的有提示、有的没有"比全都没有更糟：
        用户会以为没提示那两颗是"坏了的图标"。

        `title` 写**动作**而不是状态（"取消置顶"而非"已置顶"），与 `.flag-mode`
        的图标口径一致：图标/提示描述"点了会发生什么"。状态本身由
        `aria-pressed` + `.on` 高亮承担，两者不重复表达同一件事。
      -->
      <button
        class="flag"
        type="button"
        :class="{ on: isPinned }"
        :aria-pressed="isPinned"
        aria-label="置顶"
        :title="isPinned ? '取消置顶' : '置顶（固定到列表顶部）'"
        :disabled="readOnly"
        @click="toggleFlag('pin')"
      >
        <Pin :size="20" />
      </button>
      <button
        class="flag"
        type="button"
        :class="{ on: isFavorite }"
        :aria-pressed="isFavorite"
        aria-label="收藏"
        :title="isFavorite ? '取消收藏' : '收藏'"
        :disabled="readOnly"
        @click="toggleFlag('favorite')"
      >
        <Star :size="20" />
      </button>
      <!--
        4.4.2.5 / 4.4.3.2：属性面板与信息面板的**唯一入口**（4.4.4 验收 C：
        "属性按钮只有一处（标题栏）"）。
        二者**互斥**（共用一个状态变量，见 script 里的 `togglePanelOf`）：
        同时展开会各占 320px，把正文行宽挤到不可用。
      -->
      <button
        class="flag flag-opt"
        type="button"
        :class="{ on: panel === 'property' }"
        :aria-pressed="panel === 'property'"
        aria-label="属性面板"
        title="属性面板（标签 / 笔记本 / 图标 / 封面 / 别名 / 自定义属性）"
        @click="togglePanelOf('property')"
      >
        <SlidersHorizontal :size="20" />
      </button>
      <button
        class="flag flag-opt"
        type="button"
        :class="{ on: panel === 'info' }"
        :aria-pressed="panel === 'info'"
        aria-label="信息面板"
        title="信息面板（大纲 / 出链 / 反向链接 / 思维导图）"
        @click="togglePanelOf('info')"
      >
        <Info :size="20" />
      </button>
      <!--
        【第五十四轮】**预览 / 编辑切换**（只在 < 900px 出现，见 `.flag-mode`）。

        用户原话："点击一篇笔记进入后，点击编辑，会进入编辑模式，但是没法回退到
        预览模式，只能通过返回首页再点笔记进入，请问这样符合行业标准吗？"

        不符合。移动端"进得去出不来"是纯粹的功能缺失 —— 第五十二轮把预览态的
        「编辑」按钮做出来了，却没有给编辑态做对称的那个（编辑态底栏是格式命令，
        位置被 14 个按钮占满）。

        行业口径：模式切换是**标题栏右上角的一枚图标**，不是底栏的一格 ——
        Apple Notes 的「Done」、Obsidian Mobile 的眼睛/铅笔、Craft 的「完成」
        都在这个位置。理由是这个动作属于"文档级"而不是"光标级"，与收藏 / 置顶 /
        ⋯ 同族，放底栏会和"对选中文字做点什么"混在一起。

        图标成对且**显示的是"点了会变成什么"**：预览态给铅笔（去编辑），编辑态给
        眼睛（去阅读）。这与沉浸态的 Maximize2/Minimize2 是同一条：图标描述去向，
        不描述现状。
      -->
      <button
        v-if="!readOnly || mode === 'edit'"
        class="flag flag-mode"
        type="button"
        :aria-label="readOnly ? '预览' : mode === 'preview' ? '编辑' : '预览'"
        :title="readOnly ? '以只读预览查看' : mode === 'preview' ? '进入编辑' : '返回预览'"
        @click="setMode(readOnly ? 'preview' : mode === 'preview' ? 'edit' : 'preview')"
      >
        <Pencil v-if="mode === 'preview'" :size="20" />
        <Eye v-else :size="20" />
      </button>
      <!--
        4.4.2.1：更多（⋯）—— 八项里那些"只在编辑器里才想得起来做"的操作。
        与工具栏的"更多"同名但不同物：那个是格式命令的下拉（4.4.2.2）。
      -->
      <button
        class="flag"
        type="button"
        aria-label="更多"
        aria-haspopup="true"
        :aria-expanded="moreOpen"
        title="更多"
        @click="openMore"
      >
        <Ellipsis :size="20" />
      </button>
      <!--
        版本号只在状态栏显示一处（4.4.2.4：状态栏右段版本号）。标题栏曾也放
        一个，同一信息出现两遍，用户会以为是两个不同的东西。
      -->
      </div>
    </header>

    <!--
      ── 【第五十二轮 · 移动端状态行】────────────────────────────────────
      用户实测："笔记在预览模式没有预览只读提示，且编辑模式下没有已保存、
      未保存等提示"。

      根因是两处**各自都对的**设计叠在一起：
        · `.ro`（"预览中（只读）"）是标题栏里的居中 chip，桌面档 `absolute`；
          < 900px 为了让出宽度被整体收起（第 50 轮定的内容级断点）；
        · `.statusbar`（字符数 / 已保存 / 版本号）在 < 840px `display: none`
          （4.3.3 的"移动端省略状态栏"）。
      两条都不算错，但合起来的净效果是**手机上一个状态都看不到** —— 用户不知道
      这篇是不是只读、刚写的东西有没有存上。

      补法不是把桌面元素塞回手机（标题栏已经没有宽度了），而是一条**独立的
      24px 状态行**，行业里就是"标题下方的副标题行"（Apple Notes 的日期行、
      Bear 的字数行、Notion 移动端的 "Saved" 都在这条位置上）：
        · 左：身份 —— `预览中` / `编辑中` / `回收站 · 只读`（预览不是只读：
          属性面板可编辑，"只读"只属于回收站）；
        · 中：保存态 —— 直接复用桌面状态栏的 `statusText()`（同一个真源，
          不另写一套映射，否则"已保存"两处措辞迟早会漂）；
        · 右：字数（4.3.3 原本把它藏在"更多"抽屉里，但它是**持续变化的**
          弱信息，放在常驻行里比让人翻抽屉更合理）。
      只在 < 840px 出现：桌面有完整状态栏，再显示一遍是重复。
    -->
    <div class="ed-meta">
      <!--
        ⚠️ 类名**不能**写 `ro`：本文件另有一个 `.ro`（桌面标题栏那个居中的
        "预览中"chip），它的基础态是 `display: none`（< 900 收起）。
        类名撞上之后，scoped 样式里 `.ro { display: none }` 会一并命中这里 ——
        实测该标签宽度 0、`display: none`，而这正是用户抱怨的"没有只读提示"。
        故这里用 `edm-ro` 前缀命名，与状态行其它子项同一族。
      -->
      <span v-if="readOnly" class="edm-tag edm-ro">回收站 · 只读</span>
      <span v-else-if="mode === 'preview'" class="edm-tag edm-ro">预览中</span>
      <span v-else class="edm-tag">编辑中</span>
      <!--
        保存态单独挂 `role="status"`：整行挂着会把字数变化也一起播报
        （200ms 防抖，打字时几乎每两拍一条），读屏根本听不出重点是保存状态。
        状态类同样加 `is-` 前缀：`dirty` / `error` 这类词太通用，一旦别处出现
        同名类就会互相染色。

        【第五十四轮】补 `is-dim`：与桌面状态栏同一个 `stDim`。用户原话："已保存
        一直显示，没有像桌面端那样，保存过后通过一个定时的时间将状态自动消失，
        可以和桌面端一样。" 详见样式处那段反转记录。
      -->
      <span
        v-if="!readOnly"
        class="edm-save"
        role="status"
        aria-live="polite"
        :title="statusHint"
        :class="[`is-${status.state}`, { 'is-dim': stDim }]"
      >
        {{ statusText() }}
      </span>
      <!-- 与桌面状态栏同一个口径、同一个词（原来这里写「字」、桌面写「字符」，
           同一个数在两端两个名字，会被当成两个指标）。 -->
      <span class="edm-stat">{{ stats.chars }} 字符</span>
    </div>

    <!--
      4.10 / 5.2：只读态（回收站）顶部提示条。
      合并提示优先：此时用户最关心"内容去哪了"，而不是"什么时候被清理"。
    -->
    <div v-if="readOnly && mergedInto" class="ro-bar" role="status">
      <span>本笔记已合并至《{{ mergedTitle }}》</span>
      <button class="ro-btn" type="button" @click="router.push(`/note/${mergedInto}`)">
        打开目标笔记
      </button>
    </div>
    <div v-else-if="readOnly" class="ro-bar" role="status">
      <span>
        此笔记在回收站中{{
          trashRemaining === null ? '' : ` · 剩余 ${trashRemaining} 天自动清理`
        }}
      </span>
      <button class="ro-btn primary" type="button" @click="restoreNote">恢复</button>
      <!-- 4.10：操作区只保留恢复与彻底删除两个；4.12：彻底删除必须二次确认。 -->
      <button class="ro-btn danger" type="button" @click="askPurge">彻底删除</button>
    </div>

    <!--
      4.12：附件上传的进度条 —— **标题栏下方的细条**，不走 Toast。
      多文件时显示"3 / 8"（上传是持续性过程，Toast 会反复刷新干扰阅读）。
    -->
    <div v-if="uploadTotal > 0" class="upbar" role="status" aria-live="polite">
      <div
        class="upbar-fill"
        :style="{ transform: `scaleX(${uploadTotal > 0 ? uploadDone / uploadTotal : 0})` }"
      ></div>
      <span v-if="uploadTotal > 1" class="upbar-text">{{ uploadDone }} / {{ uploadTotal }}</span>
    </div>

    <!-- 4.4.2.2 工具栏 -->
    <div class="toolbar" :class="{ 'toolbar-phone': toolbarPhone }">
      <!--
        【M3 第 4 批 · 第十二轮】`.tb-row` 是把"整排按钮"从工具栏条里**独立出来**
        的那一层。

        它存在的唯一理由：折叠左/中栏时，第三栏盒子只做 `transform` 平移，
        而按钮排必须**跟着可见区一起移动**。若让按钮排靠 `padding-right` 或
        `width` 去适配可见宽，那是一次**布局变化** —— 每折叠一次整排按钮重新
        排版，与盒子的平移错开一帧，肉眼就是"抖动 / 重影"（用户实测）。
        换成"绝对定位 + `justify-content:center` + `translateX(-rail/2)`"后，
        折叠**只改 transform**：零布局、零重排，且与盒子同一条合成层动画，
        观感就是一整块平滑移动（VS Code / Notion 折叠侧栏同一观感）。
      -->
      <div class="tb-row">
      <!--
        @mousedown.prevent 是手动 10a 的修复关键之一（DOM 侧）：mousedown 的默认
        动作是把焦点移到按钮上，编辑器随即失焦；失焦后 CM6 不再同步 DOM 选区，
        程序化 dispatch 的选区映射就落不到屏幕上。拦住默认动作后编辑器始终持有
        焦点。ProseMirror 官方菜单栏示例同样这么做。

        【第七轮】它只管 DOM 侧，**并不够**：状态侧还得靠行级命令自己算出新光标
        （见 editor/commands.ts 的 applyLineEdits），否则光标在行首时会被 CM6 的
        默认映射留在插入内容之前，屏幕上照样看不出光标跟着走。
      -->
      <!--
        【响应式修正】窄容器下只留 `keep` 标记的六个常驻按钮，其余收进"更多"
        （见 script 里的 `toolbarCompact` / `moreItems`）。
        此前 12 个按钮 + 右侧 4 个是**固定宽度**的一排，容器一窄就整排溢出到
        屏幕外被裁掉 —— 用户看到的"右侧被屏幕截断"有一半来自这里。
      -->
      <template v-for="(b, bi) in MAIN_BUTTONS" :key="b.kind === 'drop' ? b.menu : b.name">
        <!-- 类别之间的竖线：加粗组 / 块级组 / 行内代码组 / 插入组 / 视图保存组。 -->
        <span v-if="showSep(bi)" class="tb-sep" />
        <button
          v-if="b.kind === 'cmd' && cmdVisible(b)"
          class="tb"
          type="button"
          :disabled="toolbarDisabled"
          :aria-label="b.label"
          :title="b.label"
          @mousedown.prevent
          @click="onTool((b as CmdButton).name)"
        >
          <component :is="b.icon" :size="18" />
        </button>
        <!--
          标题下拉（第七轮）：仍然是第 5 个按钮位，点开才有 H1–H4。
          菜单里的每一项自己也用 @mousedown.prevent —— 浮层里的按钮与工具栏
          按钮一样会把焦点抢走，光标同样回不去。
        -->
        <!--
          `b.kind === 'drop'` 必须**显式写在条件里**：Vue 的模板类型收窄看不懂
          前一条 `v-if` 里的复合条件（`b.kind === 'cmd' && cmdVisible(b)`），
          走到 `v-else-if` 时 `b` 仍可能是 `CmdButton`，而它没有 `menu` 字段
          —— `vue-tsc` 会报 TS2339。加上 kind 判据后收窄才成立。
        -->
        <div v-else-if="b.kind === 'drop' && b.menu === 'heading'" class="tb-drop">
          <button
            class="tb"
            type="button"
            :disabled="toolbarDisabled"
            :class="{ active: openMenu === 'heading' }"
            aria-label="标题级别"
            aria-haspopup="true"
            :aria-expanded="openMenu === 'heading'"
            title="标题级别（H1–H4）"
            @mousedown.prevent
            @click="toggleMenu('heading')"
          >
            <component :is="b.icon" :size="18" />
          </button>
          <div v-if="openMenu === 'heading' && !toolbarDisabled" class="tb-menu">
            <button
              v-for="hb in HEADING_BUTTONS"
              :key="hb.name"
              class="tb-menu-item"
              type="button"
              @mousedown.prevent
              @click="onTool(hb.name)"
            >
              <component :is="hb.icon" :size="18" />
              <span>{{ hb.label }}</span>
            </button>
          </div>
        </div>
      </template>

      <!--
        【响应式修正 · 手机档】分隔线也只在非手机档出现：极简档一共 10 个按钮，
        320px 的容器里（600px 视口的双栏态）每一像素都要算 —— 分隔线连边距
        占 9px，去掉它才放得下（见 TOOLBAR_PHONE_PX 处的算术）。
      -->
      <span v-if="!toolbarPhone" class="tb-sep" />
      <div class="tb-drop">
        <button
          class="tb"
          type="button"
          :disabled="toolbarDisabled"
          aria-label="更多"
          aria-haspopup="true"
          :aria-expanded="openMenu === 'more'"
          title="更多"
          @mousedown.prevent
          @click="toggleMenu('more')"
        >
          <!--
            "更多"用横向三点（Ellipsis）—— 行业标准的"还有更多"语义。
            曾复用图片图标（MORE_BUTTONS[0]），用户以为点是插图片（手动 10b）。
          -->
          <Ellipsis :size="18" />
        </button>
        <div v-if="openMenu === 'more' && !toolbarDisabled" class="tb-menu">
          <button
            v-for="b in moreItems"
            :key="b.name"
            class="tb-menu-item"
            type="button"
            @mousedown.prevent
            @click="onTool(b.name)"
          >
            <component :is="b.icon" :size="18" />
            <span>{{ b.label }}</span>
          </button>
        </div>
      </div>

      <!-- 视图 / 保存组：与前面的"插入"组用竖线分隔。 -->
      <span v-if="!toolbarPhone" class="tb-sep" />
      <!--
        【响应式修正 · 手机档】保存按钮在容器 < 480px 时隐藏。

        三个理由：① 自动保存（1.5s 防抖）与 Ctrl+S 已覆盖持久化，这个按钮只是
        "立刻落盘"的手动加速；② 极简档一共只剩 10 个按钮，320px 的容器里
        （600px 视口的双栏态）放不下第 11 个；③ 4.12 的口径是"不可用要给理由"，
        而这里是"冗余"—— 该给理由的是消失的功能，保存功能并没有消失。
      -->
      <button
        v-if="!toolbarPhone"
        class="tb tb-save"
        type="button"
        :disabled="readOnly || mode === 'preview'"
        aria-label="保存"
        title="保存（Ctrl+S）"
        @mousedown.prevent
        @click="doSave(true)"
      >
        <Save :size="18" />
      </button>
      <button
        class="tb"
        type="button"
        :class="{ active: mode === 'edit' }"
        aria-label="编辑"
        title="编辑"
        @click="setMode('edit')"
      >
        <Pencil :size="18" />
      </button>
      <button
        class="tb"
        type="button"
        :class="{ active: mode === 'preview' }"
        aria-label="预览"
        title="预览"
        @click="setMode('preview')"
      >
        <Eye :size="18" />
      </button>
      <!--
        【响应式修正 · 手机档】分屏按钮在容器 < 480px 时隐藏：分屏的前提是
        视口 ≥ 1440px（splitAvailable），而容器 < 480px 只可能出现在视口
        < 1080px 的布局里（单列 = 视口宽；双栏 = 视口 − 280）—— 这一档里
        分屏**结构上不可用**，放一个永远点不动的按钮不如不放。
      -->
      <button
        v-if="!toolbarPhone"
        class="tb"
        type="button"
        :class="{ active: mode === 'split' }"
        aria-label="分屏"
        :title="splitAvailable ? '分屏（≥1440px）' : '分屏需窗口 ≥1440px'"
        @click="setMode('split')"
      >
        <Columns2 :size="18" />
      </button>
      <!--
        宽度缩放（默认舒适宽度，可切铺满）。图标表示"点下去的动作"：
        当前舒适宽度 → 显示放大（去铺满）；当前铺满 → 显示缩小（回舒适宽度）。

        【M3 第 4 批 · UI 修复】**编辑态同样生效**。
        旧实现把它限定在预览态（`mode !== 'preview'` 即禁用），而"限制行宽"这条
        排版原则对**写作**同样成立 —— 4.6 明文"编辑与预览共用 800px"。编辑态正文
        本来就是 800px 列，却没有按钮让它铺满，等于宽度约束在这两个态里不对称。
        唯一不生效的是**双栏模式**：两栏按 splitRatio 平分可用宽，没有"居中窄栏"
        这一档，按钮按下去无处发力（这是对的，保持不变）。
      -->
      <!--
        容器不够宽时窄栏与铺满长得一样，按钮按下去**没有任何可见变化**
        —— 那比没有按钮更糟（用户会以为没点上）。故此时禁用，并在 title
        里写明实际宽度与阈值（4.12：不可用要给出原因，不是一个灰按钮）。
      -->
      <!--
        【响应式修正 · 手机档】阅读宽度按钮在容器 < 480px 时隐藏：
        `narrowAvailable` 要求容器宽于舒适宽度 800px，而手机档容器最大也不到
        480px —— 这一档里窄栏与铺满完全同形，按钮去了也永远 disabled。
        工具栏空间让给"编辑 / 预览"这两个真需要的模式开关。
      -->
      <button
        v-if="!toolbarPhone"
        class="tb"
        type="button"
        :class="{ active: previewFullOn }"
        :disabled="mode === 'split' || !narrowAvailable"
        :aria-label="contentNarrow ? '切换为全屏宽度' : '切换为舒适宽度'"
        :title="widthToggleTitle"
        @click="toggleWidth"
      >
        <Maximize2 v-if="contentNarrow" :size="18" />
        <Minimize2 v-else :size="18" />
      </button>
      </div>
    </div>

    <p v-if="degradeNotice" class="degrade" role="status">{{ degradeNotice }}</p>

    <!--
      5.2 拆分第 ② 步失败：新笔记已创建但原笔记的段没删掉。**常驻**，带去新笔记
      的链接（5.2 原文要求"给出新笔记链接"），由用户显式关闭。
    -->
    <div v-if="splitNotice" class="split-bar" role="status">
      <span>新笔记《{{ splitNotice.title }}》已创建，但原笔记中的该段未能删除，请手动删除</span>
      <button class="sbtn" type="button" @click="router.push(`/note/${splitNotice.uid}`)">
        打开新笔记
      </button>
      <button class="sbtn" type="button" @click="splitNotice = null">知道了</button>
    </div>

    <!-- 4.4.2.3 正文区 -->
    <div ref="bodyEl" class="body" :class="{ 'body-with-panel': panel !== null }">
      <!--
        正文：面板**不降低正文行宽**（4.4.2.5）。
        视口 < 1440px 时面板是**覆盖式**（浮于正文之上，正文保持 800px 列宽）；
        ≥ 1440px 时改为**挤压式**（正文区收窄）。两个面板共用同一套规则与同一个
        容器 —— 4.4.3.2 明文"不得各写一套，否则同一位置会出现两种不同的动画与
        布局行为"。判定用**纯 CSS 媒体查询**，不引入 resize 监听（性能优先）。
      -->
      <!--
        正文容器的宽度由 `.body`（第三栏盒子）实测后减去 rail-shift 得出
        （理由见 script 里的 `availableWidth`）。它不含右侧面板 —— 面板在
        ≥ 1440px 时是流内的 flex 项，容器宽度自己就被面板压掉了。
      -->
      <div class="body-main" :class="{ 'body-full': !contentNarrow }">
        <!--
          【M3 第 4 批 · 第十一轮】`v-if` 改为 **`loading && !note`**。

          原写法是 `v-if="loading"`，而 `load()` 一进来就把 `loading` 置 true ——
          于是**换篇时 `cm-host` 会被卸载、再由 Vue 重建一个新的空 div**。
          CM6 的 `view` 变量却仍在（编辑器只在 mode 变化时 destroy），它持有的
          是**已经被移出文档的旧节点** —— 界面上看到的是一个空壳 `cm-host`：
          正文不显示、点进去也没有光标，而标题（普通 input）照常可编辑。
          用户实测的"新建后标题能编辑、正文不能编辑，切到预览再切回才好"
          正是这一条：切模式会走 `destroyEditor` + `buildEditor`，把 view 与
          新 DOM 重新对上。

          首次加载（`note` 为 null）才需要"加载中"占位 —— 那时本来就没有
          编辑器可保留。换篇时 `note` 已有值，`cm-host` 必须**一次都不卸载**，
          `load()` 里的 `view.dispatch(...)` 才灌得进去。

          顺带的性能收益：少一次 CM6 宿主的卸载 + 重建，换篇不再触发整片重排。

          `loadErr` 分支**保持 `!note` 之外的原样**：失败态要让错误可见优先于
          "保住编辑器"（此时正文内容已不可信），且失败后下一步必然是重建。
        -->
        <div v-if="loading && !note" class="ph">加载中…</div>
        <div v-else-if="loadErr" class="ph err">加载失败：{{ loadErr }}</div>
        <!--
          【第十一轮】单栏预览也要带 `ref="previewRef"`：大纲高亮要靠它取真正的
          滚动容器（`.np-body`）。此前只有分屏那一处带 ref，于是单栏预览态
          `previewRef` 恒为 null，高亮链路拿不到滚动容器。
          两个分支互斥（v-else-if），同一时刻只有一个组件挂载，不会互相覆盖。
        -->
        <NotePreview
          v-else-if="mode === 'preview'"
          ref="previewRef"
          :content="contentRef"
          :image-sizes="imageSizes"
          :disabled="readOnly"
          :narrow="contentNarrow"
          :attachment-mimes="attachmentMimes"
          @toggle-task="onToggleTask"
          @rendered="onPreviewRendered"
          @contextmenu="onPreviewContextMenu"
        />
        <template v-else-if="mode === 'split'">
        <!--
          分屏两栏的宽度**只由分隔条比例决定**：基准归零、grow 各占一份。
           *
           * 原实现：编辑栏 `flex-basis: 50%`、预览栏 `flex: 1 1 auto`（内容
           * 基准）。于是预览栏的基准宽度等于其内容的 max-content —— 长段落
           * 不断行时可达数万 px，两栏一起 shrink，编辑栏被按比例挤到
           * **272px**（1600px 视口、两段长文实测；预览栏独吞 1324px）。
           * 这就是用户报的"双栏模式下编辑那一侧太窄"（第四轮问题 2a）。
           *
           * 基准归零后，内容再也影响不了栏宽；窄不下去时各栏自行滚动
           * （.split-pane 有 min-width:0 + overflow:hidden）。比例仍由
           * splitRatio 驱动，拖动分隔条的语义不变。
        -->
        <div class="split">
          <div class="split-pane" :style="{ flexGrow: splitRatio, flexBasis: 0 }">
            <div ref="host" class="cm-host split-cm" />
          </div>
          <div
            class="split-divider"
            role="separator"
            aria-orientation="vertical"
            @pointerdown="onDividerDown"
          />
          <div
            class="split-pane split-preview"
            :style="{ flexGrow: 1 - splitRatio, flexBasis: 0 }"
          >
            <NotePreview
              ref="previewRef"
              :content="contentRef"
              :image-sizes="imageSizes"
              :disabled="readOnly"
              :attachment-mimes="attachmentMimes"
              @toggle-task="onToggleTask"
              @rendered="attachSync"
              @contextmenu="onPreviewContextMenu"
            />
          </div>
        </div>
      </template>
        <!--
          【第五十三轮】正文**不再绑 `@pointerdown`**。沉浸态点一下正文就退出，
          是"一滑动就退出"的直接原因（手指落下即触发 pointerdown，根本没到滚动
          判定）：用户原话"沉浸模式毫无意义，都要手滑滚动，手一滑动就退出"。
          退出只保留一个入口 —— 右上角的悬浮「退出」钮（见模板末尾的 `.ed-exit`）。
        -->
        <div
          v-else
          ref="host"
          class="cm-host"
          :class="{ wide: !contentNarrow }"
        />
      </div>

      <!--
        4.4.2.5 / 4.4.3.2 右侧面板容器。

        属性面板与信息面板**共用这一个容器**：互斥由 `panel` 的单值语义保证，
        容器只负责"当前该显示哪一个"。这样"两个面板同时展开"不是靠约定避免的，
        而是**不可能发生**。
      -->
      <!--
        【M3 第 4 批 · 性能】**右侧停靠区（dock）** —— 原"面板进入布局流、挤压正文"
        的做法作废，改为恒覆盖式。
      -->
      <div
        class="panel-zone"
        :class="{ 'zone-open': activePanel !== null }"
        @mouseleave="peekPanel = null"
        @focusout="onZoneFocusOut"
      >
        <!--
          【第四十八轮 · 定稿】**右上角的无容器图标组**。

          三轮演进，每一版都是被用户一句具体的话否掉的，值得记下来：
            · M3 第 4 批：满高、`--c-surface` 底 + `border-left` 的竖条 ——
              "像是信息面板的侧边，这个效果不好，很丑"（面板收起后它还在，
              右缘永远挂着一条面板的边）；
            · 第四十七轮：贴右缘的玻璃浮标（左半圆、右齐平），垂直居中 ——
              "靠右居中不合理，应当右上，且圆角太大，很丑"；
            · 本轮：**右上角 + 小圆角 + 无容器**。

          三条依据：
            ① **右上角**是面板入口的行业位置：Notion 的 ⋯ / 评论、Craft 的工具组、
               Obsidian 与 VS Code 的右侧面板开关，全在标题行右侧。原因不神秘 ——
               面板从右滑出、它的头部就在右上，入口与目标同处一个角落，视线不用
               重新定位。而"右缘垂直居中"是**抽屉把手**的语汇，读作"这里能拉出
               一块板"，与"开关一个面板"不是一件事。
            ② **小圆角**：28px 的按钮配 18px 半径（= 半个宽度）就是正圆或胶囊，
               在面板这种矩形语汇里显卡通。取 `--radius-xs`（6px），与工具栏 `.tb`
               和菜单项同档。圆角在系统里有语义：越大越"漂浮/临时"，越小越
               "嵌在界面里" —— 面板开关属于后者。
            ③ **无容器**：上一版那枚玻璃浮标在最常见的状态（白底正文）下是一块
               白面，只能靠影和圆角成形，这正是"丑"的来源。行业做法是**图标本身
               就是控件**（Notion 右上角那组完全没有容器底），hover 单枚才出浅底。
               ⇒ 静止时画面上只多两枚浅灰图标，不多任何一块面。
        -->
        <div class="dock" role="toolbar" aria-label="右侧面板">
          <div class="dock-pill">
            <button
              class="dock-btn"
              :class="{ 'dock-on': panel === 'info' }"
              type="button"
              aria-label="大纲与信息面板（悬停预览，点击固定）"
              :aria-pressed="panel === 'info'"
              title="大纲 / 信息面板 —— 悬停预览，点击固定"
              @mouseenter="peekPanel = 'info'"
              @focus="peekPanel = 'info'"
              @click="togglePanelOf('info')"
            >
              <ListTree :size="16" />
            </button>
            <button
              class="dock-btn"
              :class="{ 'dock-on': panel === 'property' }"
              type="button"
              aria-label="属性面板（悬停预览，点击固定）"
              :aria-pressed="panel === 'property'"
              title="属性面板 —— 悬停预览，点击固定"
              @mouseenter="peekPanel = 'property'"
              @focus="peekPanel = 'property'"
              @click="togglePanelOf('property')"
            >
              <SlidersHorizontal :size="16" />
            </button>
          </div>
        </div>

        <!--
          【第七十八轮】进出场动画。用户原话："弹出与隐藏能否加个动画……现在太生硬"。

          容器自己**不写起点 / 终点**：几何由 `.panel` 的既有规则决定（移动端
          `translateY(100%)`、桌面端贴右缘），`motion.css` 的 `.sheet-*` 只提供
          时长与曲线。这样动画不会与"面板贴可见区右缘"那套 transform 打架。
        -->
        <Transition name="sheet">
        <aside
          v-if="activePanel !== null"
          class="panel"
          :class="{ 'panel-pinned': panel !== null, 'is-dragging': panelDragY > 0 }"
          :style="panelDragY > 0 ? { transform: `translateY(${panelDragY}px)` } : undefined"
          :aria-label="lastPanelKind === 'property' ? '属性面板' : '信息面板'"
          @pointerdown="pinPeekedPanel"
          @focusin="pinPeekedPanel"
        >
          <!--
            抓手（grabber）：移动端抽屉的**下滑关闭**手柄。
            它不是按钮 —— 只承接触摸手势，读屏用户走 Esc 或点遮罩，故 role 置空。
            桌面档不渲染：停靠面板没有"下拉收起"这回事。
          -->
          <div
            v-if="!panelDesktop"
            class="panel-grab"
            role="presentation"
            @pointerdown="onPanelGrabDown"
            @pointermove="onPanelGrabMove"
            @pointerup="onPanelGrabUp"
            @pointercancel="onPanelGrabUp"
          >
            <span class="panel-grab-bar" aria-hidden="true" />
          </div>
        <PropertyPanel
          v-if="lastPanelKind === 'property'"
          :uid="uid"
          :folder-id="note?.folderId ?? null"
          :tags="note?.tags ?? []"
          :metadata="metadataObj"
          :version="note?.version ?? 0"
          :created-at="note?.createdAt ?? ''"
          :updated-at="note?.updatedAt ?? ''"
          :char-count="stats.chars"
          :read-only="panelReadOnly"
          @metadata="onMetadata"
          @metadata-adopted="onMetadataAdopted"
          @tags-changed="onTagsChanged"
          @folder-changed="onFolderChanged"
          @error="onPanelError"
          @saved="onPanelSaved"
        />
        <InfoPanel
          v-else
          :uid="uid"
          :content="panelContent"
          :active-line="activeLine"
          :active-tab="infoTab"
          @goto-line="gotoLine"
          @open-note="openNote"
          @outline-visible="onOutlineVisible"
          @error="onPanelError"
        />
        </aside>
        </Transition>
      </div>
    </div>

    <!-- 4.4.2.4 状态栏 -->
    <footer class="statusbar">
      <span>{{ stats.chars }} 字符 · {{ stats.words }} 词</span>
      <!--
        4.13 状态播报：保存状态变化必须经 `aria-live="polite"` 播报，否则读屏
        用户完全无感知。`role="status"` 自带 polite，显式再写一次是为了让
        "必须播报"在代码里可见 —— 只靠 role 的隐含语义，下次容易被顺手删掉。

        4.10：只读态下**整体隐藏** —— 没有可保存的内容，展示"已保存"是误导。
        前提是本篇自身没有待落库改动（只读笔记改不了，必成立）；其他笔记的
        待落库改动由 4.12 的全局连接状态条承担，不受此处隐藏影响。
      -->
      <span
        v-if="!readOnly"
        class="st"
        role="status"
        aria-live="polite"
        :title="statusHint"
        :class="[status.state, { dim: stDim, clickable: status.state === 'conflict' }]"
        @click="status.state === 'conflict' ? openConflict() : null"
      >
        {{ statusText() }}
      </span>
      <span class="st-right">
        <!-- 5.17.4 / 4.12：兜底失效时给出两个备份出口 -->
        <template v-if="showBackup">
          <button class="sb-btn" type="button" @click="onCopyBody">复制正文</button>
          <button class="sb-btn" type="button" @click="onDownloadBody">下载 .md</button>
        </template>
        <!--
          【第十三轮】版本号**可点**（4.4.2.4 的规定："点一下跳版本历史"）。
          此前 `onOpenVersions` 定义了却没接进模板 —— 它就是个死函数，
          `vue-tsc` 报 TS6133 才暴露出来（tsc 不看 .vue，抓不到）。
          【M3 第 5 批】版本历史已落地（VersionHistoryDialog 模态框，
          见 4.11 / 5.9），此按钮现在打开真实的版本历史。
        -->
        <button class="ver" type="button" title="版本历史" @click="onOpenVersions">
          v{{ note?.version ?? 0 }}
        </button>
      </span>
    </footer>

    <!--
      4.3.3 / 4.3.5：移动端底部工具栏 + 信息抽屉（M3.9 第 6 批）。

      ① **工具栏在底部**（4.3.3 表格）：避开拇指盲区，顶部那一行在手机上
         手指够不到；按钮收为 6 个常用的，其余进「更多」。
      ② **状态栏省略**（4.3.3）：字数改在 `.ed-meta` 状态行里看（第五十二轮），
         保存状态走 Toast / 全局连接状态条。上方那条 `.statusbar` 由 CSS 在
         < 840px 隐藏。
      ③ **信息抽屉**（4.3.5 右抽屉）：承载信息面板的四项（大纲 / 出链 / 反链 /
         导图）。移动端不引入"面板"概念（4.4.3.2 明文），但同一份数据仍要
         可触达 —— 故复用 `<InfoPanel>` 本体，只换容器。

      ── 【第五十三轮 · "更多"从**弹窗**改成**第二行图标条**】──────────────

      用户原话："编辑模式下，底下一排编辑按钮那个更多…体验不好，弹出的窗体占了
      大部分屏幕，都把正文遮挡了，还怎么编辑，不能全弄成图标，然后在底下一栏
      滑动么？这样不遮挡正文。或者弹出窗体高度矮一点也行，就弄个比如两行，
      然后滑动。这个看看行业标准做法是什么。"

      旧实现是 `max-height: 72dvh` 的底部抽屉：12 个**纯文字**按钮铺成网格，
      盖住屏幕下方近四分之三 —— 而"格式命令"恰恰是**要对着正文用**的东西，
      盖住正文等于把工具和使用对象隔开。这是把"信息面板"（整块内容，该用抽屉）
      和"格式命令"（一排图标，不该用抽屉）装进了同一个容器。

      行业口径（iA Writer / Obsidian Mobile / 语雀 / Craft / Notion 移动端的
      格式条）：**横向可滚动的第二行图标条**，不遮正文，`⋯` 只负责展开/收起。
      用户自己给的方案也正是这一条（"全弄成图标，然后在底下一栏滑动"）。

      所以：`⋯` 不再是"打开抽屉"，而是"展开第二行"。第二行 48px 高、横向滚动、
      图标全部复用 lucide（每个 48×48，4.5 的下限），正文只被推上去 48px ——
      **它压的是滚动容器的高度，不是盖在文字上**。

      显隐全部由 CSS 的 `min-width: 840px` 控制（4.1：移动优先，禁止 max-width），
      不用 JS 判宽度，避免与 CSS 断点给出相反答案。
    -->
    <div class="ed-bottom-wrap">
      <!--
        第二行：其余格式命令 + 整屏动作。**在主动作行上方**（主动作永远贴着
        屏幕最下缘，离拇指最近；展开的次要动作往上长，符合"主次由位置表达"）。
        横向滚动而不是换行：换行会把底栏顶到 96~144px 高，正文被压掉的面积
        比抽屉还大；滚动则永远只占一行。
      -->
      <div
        v-if="mode !== 'preview' && moreStripOpen"
        id="ed-more-strip"
        class="ed-more-strip"
        role="toolbar"
        aria-label="更多格式"
      >
        <button
          v-for="c in MOBILE_MORE"
          :key="c.name"
          type="button"
          class="ed-bt"
          :aria-label="c.label"
          :title="c.label"
          :disabled="toolbarDisabled && c.name !== 'copyAll'"
          @click="onSheetTool(c)"
        >
          <component :is="c.icon" :size="18" />
        </button>
        <span class="ed-strip-sep" aria-hidden="true" />
        <button
          type="button"
          class="ed-bt"
          aria-label="专注写作（隐藏标题栏）"
          title="专注写作"
          @click="onStripImmersive"
        >
          <Maximize2 :size="18" />
        </button>
        <button
          type="button"
          class="ed-bt"
          aria-label="大纲 / 出链 / 反向链接 / 思维导图"
          title="大纲与链接"
          @click="togglePanelOf('info')"
        >
          <ListTree :size="18" />
        </button>
      </div>

      <div
        class="ed-bottom"
        role="toolbar"
        :aria-label="mode === 'preview' ? '预览操作栏' : '移动端格式工具栏'"
      >
        <!-- 4.3.3：预览态换为「编辑 / 沉浸阅读 / 复制全文 / 导出 PDF / 大纲」。 -->
        <template v-if="mode === 'preview'">
          <button
            v-for="p in MOBILE_PREVIEW"
            :key="p.key"
            type="button"
            class="ed-bt"
            :aria-label="p.label"
            :title="p.label"
            @click="onPreviewTool(p.key)"
          >
            <component :is="p.icon" :size="18" />
          </button>
        </template>
        <template v-else>
          <button
            v-for="c in MOBILE_TOOLS"
            :key="c.name"
            type="button"
            class="ed-bt"
            :aria-label="c.label"
            :title="c.label"
            :disabled="toolbarDisabled"
            @click="onTool(c.name)"
          >
            <component :is="c.icon" :size="18" />
          </button>
          <!--
            `⋯` = 展开/收起第二行（不再是"打开抽屉"）。
            `aria-expanded` + `aria-controls` 让读屏用户知道它展开的是什么 ——
            这是"菜单等价入口"（4.13）在移动端的具体形态。
          -->
          <button
            type="button"
            class="ed-bt"
            :class="{ 'ed-bt-on': moreStripOpen }"
            :aria-expanded="moreStripOpen"
            aria-controls="ed-more-strip"
            aria-label="更多格式"
            title="更多格式"
            @click="moreStripOpen = !moreStripOpen"
          >
            <Ellipsis :size="18" />
          </button>
        </template>
      </div>
    </div>

    <!--
      ── 【第五十四轮】**移动端唯一的底部抽屉 = `.panel`** ──────────────────

      这里原先还有一个 `.ed-sheet`（遮罩 + 标题行 "大纲与链接" + ✕ + InfoPanel），
      而 `⋯` 菜单打开的属性 / 信息面板走的是另一个容器（`.panel` 的抽屉形态）。
      两个容器装着同一份内容，差别只在"有没有关闭按钮" —— 用户就在那上面卡住：
      "点击标题栏的 ⋯ 按钮，弹出的菜单中也可以点击属性面板、信息面板，而通过它
      弹出来的窗体就没有关闭按钮，导致窗体无法关闭，必须再次点击 ⋯ 才能关闭"。

      `.ed-sheet` 已随本轮整块删除，理由三条：
        ① **一个对象只能有一个容器**。两份容器必然长出两套关闭逻辑，而只要有一套
           漏了，"关不掉的板"就会出现在某个入口后面（这就是用户遇到的那条）；
        ② 它那行标题是**冗余**的 —— 用户原话："最上面还有大纲与链接这个标签和
           关闭按钮独占一行，这个文字没必要写吧，因为它下面有切换 tab 的，tab
           切换后顶部的大纲与链接的字也不变化"。内容区自己带 tab 时，容器再写一遍
           名字等于把同一个信息说两遍，而且说错（tab 切到"出链"时它仍写着大纲）；
        ③ ✕ 也不是 sheet 的语汇：iOS / Material 的 sheet 一律靠**遮罩点击**或
           **下滑**关闭，✕ 只出现在"必须明确确认"的对话框上。

      容器侧的三个出口（遮罩 / 抓手下滑 / Esc）见 `.panel-mask` 与 `.panel-grab`。
    -->
    <!--
      移动端抽屉的遮罩：点空白关闭（iOS sheet / Material bottom sheet 同款）。
      桌面档不渲染 —— 那时面板是右侧停靠区，遮住正文会挡住"边看边改"的用法。
    -->
    <Transition name="scrim">
      <div v-if="activePanel !== null && !panelDesktop" class="panel-mask" @click="closePanel" />
    </Transition>

    <!--
      【第五十三轮】沉浸态的**唯一出口**：右上角一枚常驻的悬浮钮。

      为什么常驻而不是"点正文才浮出"：后者需要一枚"几秒后自动隐藏"的计时器，
      而自动隐藏正是第五十二轮被用户否掉的那件事（"想点的时候它恰好不在"）。
      常驻一枚 36px 的钮，代价是盖住右上角两行字的末端，换来的是"随时能出去"。

      图标 `Minimize2` 与入口的 `Maximize2` 成对：全屏语汇里"进 = 展开对角箭头、
      出 = 收拢对角箭头"，用户不需要读文字就知道哪个方向。

      位置用 `absolute`（`.editor` 在沉浸态才有 `position: relative`，见样式），
      不用 `fixed`：`.shell-main` 上有 `translateX(--rail-shift)`，那会成为 fixed
      的包含块，桌面端沉浸态一旦折叠过侧栏就会偏。
    -->
    <button
      v-if="immersive"
      type="button"
      class="ed-exit"
      aria-label="退出全屏 / 专注模式"
      title="退出（Esc）"
      @click="immersive = false"
    >
      <Minimize2 :size="16" />
      <span class="ed-exit-txt">退出</span>
    </button>

    <!--
      5.13 / 4.12 草稿恢复提示（M4.6 增强）。

      `aria-live="polite"` 是这里唯一真正的增量：提示条是**异步出现**的
      （进笔记后由 checkDraft 异步判定），读屏用户若没有 live region，
      界面上多出一条他永远听不到 —— 提示等于不存在。
      它**不是模态**，故不给 role="alertdialog"、也不抢焦点：
      草稿提示不该打断正在输入的用户（4.12 的焦点陷阱要求只针对模态框）。
    -->
    <div v-if="draftPrompt" class="draft-bar" role="status" aria-live="polite">
      <span>{{
        draftPrompt.isNew ? '检测到未保存的新笔记，是否创建？' : '检测到未保存的草稿，是否恢复？'
      }}</span>
      <button class="dbtn primary" type="button" @click="restoreDraft">
        {{ draftPrompt.isNew ? '创建笔记' : '恢复草稿' }}
      </button>
      <button class="dbtn" type="button" @click="discardDraft">丢弃草稿</button>
    </div>

    <!-- 4.12：确认对话框（全局唯一组件，彻底删除 / 版本回滚 / 立即清理附件共用）。 -->
    <ConfirmDialog :payload="purgePayload" @confirm="onPurgeConfirmed" @close="purgePayload = null" />
    <ConflictDialog :payload="conflict" @resolve="onConflictAction" @close="onConflictDismiss" />

    <!--
      【M3 第 5 批】4.11 版本历史：模态框（不跳路由）—— 版本历史是"看当前笔记
      的过去"，跳走到一个没有笔记上下文的页面，回来还要重新定位；模态框保持
      笔记在场，对比与恢复的决策链更短。恢复成功后由对话框自己刷新列表，
      本页的状态栏版本号等下一次 load 更新（对话框不代改，避免两处状态漂移）。
    -->
    <VersionHistoryDialog
      v-if="versionsOpen"
      :uid="route.params.uid as string"
      @close="versionsOpen = false"
      @restored="onVersionsRestored"
    />

    <!--
      5.13 快捷操作菜单 / 4.4.3.1 编辑器选区右键菜单。

      同一个组件服务两个触发方式：有选区时自动浮起（5.13），选区内右键时同位置
      弹出（4.4.3.1 明文"复用 5.13 的快捷操作菜单"，不另写一套）。
    -->
    <FloatingToolbar
      :view="view"
      :has-selection="hasSelection"
      :rect="selRect"
      :forced="selForced"
      :read-only="readOnly"
      @split="onSplitSelection"
    />

    <!--
      4.4.3.1 预览区图片右键菜单（5.14 图片尺寸控制）。
      菜单项 显示尺寸：小 / 中 / 原图 → 写入 `metadata.imageSizes[attachmentUid]`。
    -->
    <ContextMenu
      :open="imgMenuOpen"
      :x="imgMenuX"
      :y="imgMenuY"
      :items="IMG_SIZE_ITEMS"
      @select="onImageSize"
      @close="imgMenuOpen = false"
    />

    <!-- 4.4.2.1 标题栏「更多（⋯）」菜单及其目标选择。 -->
    <ContextMenu
      :open="moreOpen"
      :x="moreX"
      :y="moreY"
      :items="MORE_ITEMS"
      @select="onMoreSelect"
      @close="moreOpen = false"
    />
    <PickerDialog
      :open="edPickerOpen"
      :title="edPickerTitle"
      :options="edPickerOptions"
      @pick="onEdPick"
      @close="edPickerOpen = false"
    />
  </div>
</template>

<style scoped>
/*
 * 【第二十五轮】工具栏唤起系统文件对话框用的隐藏 input。
 * 沿 PropertyPanel.vue `.pp-file` 的口径（1px + opacity:0 + 不出 tab 序），
 * 不用 `display:none`：部分浏览器对 display:none 的 file input 不派发 click。
 * 键盘可达性由工具栏按钮承担，故 tabindex="-1"。
 */
.ed-file-input {
  position: absolute;
  width: 1px;
  height: 1px;
  padding: 0;
  border: 0;
  opacity: 0;
  overflow: hidden;
  pointer-events: none;
}

.editor {
  display: flex;
  flex-direction: column;
  height: 100%;
  /*
   * 【第二十八轮 · 配色】第三栏用**内容表面色**（paper 下为纯白），
   * 不再是继承来的画布色。
   *
   * 原状：本容器没有 background，于是继承 `body` 的 `--c-bg`。而中间栏
   * `.list` 同样没有 background、同样继承 `--c-bg` —— **第二栏与第三栏在
   * paper 下是同一个颜色**（#f7f6f3），中间只隔一条 1px 发丝线。用户实测
   * "两栏颜色太相近、分不清边界"，根因即在此，不是边框不够重。
   *
   * 更糟的是第三栏**自己内部**就不一致：工具栏 / 状态栏 / 只读提示条用的都
   * 是 `--c-surface`（纯白），而正文区是画布色 —— 同一个容器里上下两段底色
   * 不同，看起来像"正文被挖了一个洞"。
   *
   * 行业口径（Notion / Bear / Craft / Apple Notes 的三栏文档应用）：
   * **明度朝内容递增** —— 导航与列表是画布色，正文是纯白纸面。阅读区永远是
   * 整屏最亮的那一块，用户视线被自然引到内容上；这也正是 paper 主题注释里
   * "卡片 / 正文纯白 #ffffff"那条本来就写好的口径，只是落地时漏给了容器。
   */
  background: var(--c-surface);
}
/*
 * 【第十二轮】右侧图标组：基础态（移动端）`margin-left: auto` 贴右；
 * 桌面折叠态改由 AppShell 的 `position: absolute + translateX(-rail)` 接管
 * （见 AppShell 1081px 断点块），避免折叠时的布局变化。
 */
.title-right {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-left: auto;
  flex: 0 0 auto;
}
/*
 * 【响应式修正】标题栏**必须能让内容收缩**。
 *
 * 此前它是 `display: flex` + 若干固定宽按钮，唯一的 `min-width: 0` 在标题输入
 * 框上；容器一窄，按钮们按 `flex-shrink: 0`（inline-flex 的默认表现）拒绝收缩，
 * 整排溢出到父容器外面，而外壳有 `overflow: hidden` —— 右侧按钮就此被裁掉。
 * 真正的解法有两条，都要：① 让可收缩的元素能收缩（标题框已有 min-width:0）；
 * ② 窄容器下减少固定宽元素的数量（见 `.toolbar` 的精简与下方 `.flag-opt`）。
 */
.titlebar {
  height: 56px;
  /* `.title-right` 在桌面档是绝对定位（见 AppShell），这里先立好包含块。 */
  position: relative;
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  border-bottom: 1px solid var(--c-border);
  padding: 0 12px;
}
/*
 * 【第六十一轮】`.ed-burger` 整组规则随按钮一起删除。
 *
 * 它不是"少了个快捷方式"而是**重复入口**：可见区间恰好是 600–1080px，
 * 而这一档列表栏与编辑器始终并排、列表栏自己的 `.list-burger` 就在同一条
 * 水平线上 8px 处。两个按钮都只做 `drawerOpen = true`，用户看到的是
 * "两个侧边栏开关"，点了之后的效果还完全一样。
 *
 * 删按钮必须同时删这三段（基础几何 / ≥600 恢复 / ≥1081 隐藏），否则会留下
 * 三条永远匹配不到元素的选择器 —— 那种"死规则"下一次改动时最容易被误读成
 * "这个按钮还在"。判据 P213 同批反转成"文件里不存在 .ed-burger"。
 */
/*
 * 4.4.2.1 标题输入框的**框线口径**（M3 第 4 批 · 第十二轮定稿）。
 *
 * 结论：**编辑态的标题没有任何框** —— 不是"细一点的框"，是**根本没有框**。
 *
 * 行业口径一致（Notion / Bear / Obsidian / Apple Notes / 语雀 / WordPress
 * Gutenberg）：标题是"一段可以直接改的文字"，不是表单控件。编辑态与预览态的
 * 标题**长得一模一样**，差别只在"能不能输入"——这个差别由光标（caret）承担，
 * 不由边框承担。给标题画框的产品（部分 CMS 后台）是表单语汇，不是笔记语汇。
 *
 * 历史上这里出现过两种框，都被实测否掉，记录在此避免回潮：
 *   · **常驻实线描边**：把"标题"读成"输入框"，与预览态的静态 <h1> 割裂
 *     （用户原话"默认没有点击的时候，要求无任何框线"）；
 *   · **聚焦虚线框**（第十轮，含 `padding: 0 2px` 的紧贴版）：仍是"一个框"，
 *     用户继续判定"不符合行业标准"。故这一版连虚线一起去掉。
 *
 * 边框属性仍写 `1px solid transparent`（占位，不是可见框）：
 * 聚焦时才加边框会让文字跳 1px，反复点进点出时整行在抖。
 */
.title-input {
  flex: 0 1 auto;
  width: auto;
  /*
   * 最大宽度 = **正文内容列的净宽**（4.6：舒适宽度 800px − 左右各 16px 内边距
   * = 768px）。行业口径：标题与正文**同属一个内容列**，两者左右边界对齐
   * （Notion 的 title block 与 text block 等宽）。
   *
   * 用**固定 px** 而不是百分比：百分比会让标题框随折叠/窗口变化而改变宽度，
   * 那是用户实测到的"标题栏抖动"的一个来源。固定值下它只在"窗口真的变了"时才变。
   */
  max-width: 100%;
  border: 1px solid transparent;
  border-radius: 0;
  background: transparent;
  color: var(--c-text);
  font-size: var(--fs-16);
  font-weight: 600;
  line-height: var(--lh-body);
  padding: 0 2px;
  outline: none;
}
@media (min-width: 600px) {
  .title-input,
  .title-text {
    max-width: 768px;
  }
}
/*
 * 预览态的标题：静态文本，**不是输入框**（行业标准：阅读视图标题不可编辑）。
 *
 * 视觉与编辑态标题对齐（同字号、同占位），但无边框、无背景、不可聚焦——
 * 预览态整个都不是编辑上下文，留一个能点的输入框只会让用户以为可以改标题。
 * <h1> 语义同时服务读屏与文档大纲。
 */
.title-text {
  /*
   * 【M3 第 4 批 · 第十三轮】`flex: 1` → **`flex: 0 1 auto`**。
   *
   * `flex: 1` 会让标题**撑满整条 flex 行的剩余空间**，于是排在它后面的
   * 「预览中（只读）」被顶到**盒子右缘** —— 而盒子比可见区宽出 `--rail-shift`
   * （4.14.4 固定画布），那一段在屏幕外。全展开时 rail = 560，用户看到的
   * 就是"预览只读模式下，『预览中（只读）』显示错位"。
   *
   * 改回 `0 1 auto` 后标题按内容宽排版，后续元素紧跟其后，位置由内容决定
   * 而不再由"盒子剩余空间"决定 —— 这一条对所有折叠状态都成立，无需补偿。
   */
  flex: 0 1 auto;
  min-width: 0;
  margin: 0;
  /* 与 `.title-input` 同一 padding：编辑 / 预览切换时标题不左右跳动。 */
  padding: 0 2px;
  /* 与 `.title-input` 同一上限：两态切换时标题宽度不跳。 */
  max-width: 100%;
  font-size: var(--fs-16);
  font-weight: 600;
  line-height: var(--lh-body);
  color: var(--c-text);
  overflow: hidden;
  white-space: nowrap;
  text-overflow: ellipsis;
}
.grow {
  flex: 1;
}
/* 返回按钮：图标形态，与工具栏按钮同规格（统一取 4.5 的 `--tap-min`）。 */
.back {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex: 0 0 auto;
  width: var(--tap-min);
  height: var(--tap-min);
  border: 1px solid transparent;
  background: transparent;
  color: var(--c-muted);
  border-radius: var(--radius-xs);
  cursor: pointer;
}
.back:hover {
  color: var(--c-text);
  border-color: var(--c-border);
}
/*
 * 【第十三轮】「预览中（只读）」**居中于可见区**（用户要求还原的居中方案）。
 *
 * 做法与工具栏按钮排 `.tb-row` 完全同一套：**脱离 flex 流 + `left: 50%` +
 * `translateX(-50%)`**，桌面档再由 AppShell 叠加 `-rail/2` 的补偿
 * （见 AppShell 1081 断点块里的「右缘补偿登记处」）。
 *
 * **为什么必须脱离 flex 流**：流内元素的位置由"盒子剩余空间"决定，而第三栏
 * 盒子比可见区宽出 `--rail-shift`（4.14.4 固定画布）—— 折叠一改变它，
 * 居中参照系就整个偏出去，标签被推到屏幕外（用户报的"错位"）。上一版把
 * `.title-text` 的 `flex: 1` 去掉来躲这个坑，代价是标签紧贴标题、失去居中。
 * 绝对定位后参照系是**整条栏**，再补一个 transform 就把中心搬回可见区中心，
 * 与折叠状态、与标题长短都无关。
 *
 * 【长标题交叠】居中标签与超长标题会重叠（标题最宽 768px，可见区中心在
 * 全展开时约 360px 处）。给一层与条同色的底，重叠时标签仍可完整阅读 ——
 * 这比"把标签挪走"更贴近用户要的居中语义。
 */
.ro {
  position: absolute;
  left: 50%;
  top: 0;
  bottom: 0;
  display: flex;
  align-items: center;
  /*
   * `-50%` 是**自身宽度的一半**（translate 的百分比以自身为基准），
   * 与 `left: 50%` 合成真正的居中。桌面档的 `-0.5 × rail-shift` 那一半
   * 由 AppShell 追加，此处不写 —— 移动端没有 rail-shift，写了也恒为 0。
   */
  transform: translateX(-50%);
  color: var(--c-warning);
  font-size: var(--fs-12);
  white-space: nowrap;
  /*
   * 【第二十八轮】**不再垫底色**。
   *
   * 用户实测（纸白主题）："预览中（只读）"背后有一块 `--c-surface` 方块，
   * 与标题栏同色时看不出来，但纸白主题的 `--c-surface` 比标题栏底更白 ⇒
   * 一眼看到一块补丁。状态提示应当只有文字，不该有底板。
   *
   * 原先垫底是为了"长标题与居中标签交叠时仍可读"。现在两层保障替代它：
   *   · 桌面档（≥1081px）由 `.titlebar:has(.ro) .title-text` 限宽，
   *     标题在撞到标签之前就省略号 —— 根本不交叠；
   *   · 窄屏标题栏不够宽、限宽会让标题只剩几个字，故那一档改为
   *     **与纸面同色的柔光描边**（text-shadow，不是底色块），交叠时
   *     标签文字仍能压住底下的标题。
   */
  background: transparent;
  padding: 0;
  text-shadow:
    0 0 3px var(--c-bg),
    0 0 3px var(--c-bg);
}
/*
 * ── 【第五十轮 · 修真 bug】窄屏（<1081px）标签订正：`.ro` 不再绝对居中 ──────
 *
 * 现场（平板 768 / 手机 393 实拍）：
 *   · **768**：标题右侧的「预览中（只读）」与 `☆` 图标压在一起，文字互相穿透；
 *   · **393**：标题**整个消失** —— 只剩一个孤零零的 `⋮`。
 *
 * 根因是同一个：`.ro` 恒为 `position: absolute; left: 50%`。桌面档（≥1081px）
 * 成立 —— 那里第三栏是比可见区更宽的固定画布，标题另有
 * `.titlebar:has(.ro) .title-text { max-width: ... }` 把它限在中线左侧，两者
 * 不会相撞。**窄屏没有那条限宽**（限了标题就只剩几个字），于是：
 *   ① `.ro` 浮在中线上，标题与右侧图标组在流内正常排布 ⇒ 三者叠在一起；
 *   ② 更糟的是标题可收缩：`flex: 0 1 auto` 一路缩到 0，标题就"不见了"。
 *
 * 修法按"谁承载信息"排优先级，而不是简单挪位置：
 *   · 窄屏把 `.ro` 从"浮层"降级为**流内的尾随标签**（跟着标题走、可省略号），
 *     这与移动端通行做法一致（GitHub 的 "Public" 徽标、Notion 的只读徽标都是
 *     紧跟标题的 chip，而不是页头正中浮一个）；
 *   · 标题改成 `flex: 1 1 0`：**让标题吃掉剩余空间**，它才是这一行的主语；
 *     窄到极限时先牺牲标签，不牺牲标题。
 *
 * 居中语义只在 ≥1081px 保留 —— 那是它有意义的唯一一档（宽画布 + 限宽标题）。
 *
 * 【第五十轮 · 返工】断点方向反转成**移动优先**（4.1 第 1 条 / P60 / P138）。
 * 上一版写成 `@media (max-width: 1080px)`，语义对但方向错：项目铁律是
 * "基础态 = 最小屏，断点只做增强"，`max-width` 属桌面优先，直接判 FAIL。
 * 现在两档从上往下读正好是小屏 → 大屏：
 *   ① 基础态（<900px）：**放弃标签**（实测理由见下方，600 档标题只剩 4px）；
 *   ② `min-width: 900px`：标签回到流内尾随；
 *   ③ `min-width: 1081px`：恢复绝对居中（见下方那条断点块）。
 */

/* ① 基础态（<900px）：**放弃「预览中（只读）」这枚标签**。
 *
 * 为什么是 900 而不是 520：600–1080 这一段是**双栏**，列表列吃掉 280，
 * 第三栏只剩「视口 − 280」—— 600 → 320、700 → 420、768 → 488。
 * 这一行的固定开销（内边距 24 + 汉堡 48 + 返回 48 + 右侧图标组 160 + 间隙）
 * 已接近 300，实测（本轮逐档量 `titlebar.scrollWidth` 与标题宽）：
 *   600 档标题只剩 **4px**、700 档 76px —— 都不是"能用"的宽度；
 *   900 档（栏 620）标题 152px、768 档（栏 488）144px。
 * 状态标签是**注解**，标题是**主语**：注解不该把主语挤没。所以 520–899
 * 这一段宁可不出标签 —— 是否在预览态，工具栏"编辑"按钮的高亮与正文有无光标
 * 都在说同一件事（4.10 的"同一信息只出现一处"说的是不要重复，不是必须重复）。
 *
 * 900 同时也是「日期间导航」与「属性 / 信息按钮」的上线宽度，界面上
 * "窄屏收次要内容"因此只有**一条**分界线。
 */
.ro {
  display: none;
}
/* ② ≥900px：标签回到流内，跟在标题后面（可省略号，不再浮在中线上）。 */
@media (min-width: 900px) {
  .ro {
    position: static;
    transform: none;
    display: flex;
    align-self: center;
    /*
     * 【第五十轮 · 二次修正】`0 0 auto` → **`0 1 auto`**（可收缩）。
     *
     * 原写 `0 0 auto`（不参与收缩）在第三栏窄的档位会把整行顶出去：实测
     * 600px 视口下列表列吃掉 280，第三栏只剩 320，而「汉堡 48 + 返回 48 +
     * 固定宽 88 的标签 + 右侧图标组 160 + 内边距 24」就已经 368 —— 溢出 48，
     * 最后一个图标被裁在栏外（`overflow: hidden` 不报错）。
     * 让它可收缩后，空间不够时它自己先省略，行不会再顶出去。
     */
    flex: 0 1 auto;
    min-width: 0;
    max-width: 42%;
    margin-left: 4px;
    overflow: hidden;
    text-overflow: ellipsis;
    /* 居中档那层"柔光描边"是为交叠兜底的；不交叠了就不该再有，否则文字发虚。 */
    text-shadow: none;
  }
  /*
   * 标题用 `flex: 1 1 0`（basis 0）而不是 `1 1 auto`。
   *
   * `<input>` 带 `:size` 属性 ⇒ 它的 intrinsic 宽度是"20 个字符"那么宽，
   * 作为 flex-basis 会让这一行的**自由空间变成负数**，于是所有项一起收缩：
   * 实测 393px 下标题缩到 64px、`.ro` 缩到 13px（只剩一个"预"）。
   * basis 归零之后，"剩下多少全给标题"才真正成立 —— 这也是行业里给输入框
   * 做弹性布局的标准写法。
   *
   * `min-width` 必须是 **0，不能是 `4em`**：`4em` 曾经写在上一版里（本意是
   * "别让标题缩成一个字"），但它等于给这一行加了一个不可压缩的下限，在
   * 600–760 这类"列表列占掉 280、第三栏只剩 320"的档位上直接把行顶出栏外
   * （实测溢出 84px）。标题缩窄只是难看，把右侧图标挤出可视区是**不能用**。
   */
  .title-input,
  .title-text {
    flex: 1 1 0;
    min-width: 0;
  }
}
/*
 * 预览态（有「预览中（只读）」时）给标题让出中线的位置。
 *
 * 桌面档第三栏是固定画布（比可见区宽出 `--rail-shift`）：可见区中心在盒内是
 * `50% − rail/2`，标签就压在那里。标题按这个上限截断，两者不会重叠。
 * `104px` = 标签半宽（约 45px）+ 与标题的间隙 + 一点余量。
 */
@media (min-width: 1081px) {
  /* ③ 桌面档：`.ro` 恢复**绝对居中**（回到上方基础规则的那套几何）。 */
  .ro {
    position: absolute;
    left: 50%;
    top: 0;
    bottom: 0;
    transform: translateX(-50%);
    align-self: auto;
    max-width: none;
    margin-left: 0;
    overflow: visible;
    text-overflow: clip;
    text-shadow:
      0 0 3px var(--c-bg),
      0 0 3px var(--c-bg);
  }
  /*
   * 标题回到"按内容宽排版"（= 两个基础规则里的 `flex: 0 1 auto`）。
   *
   * `min-width` 必须**各自还原成各自的原值**，不能统一写 0：
   * `.title-input` 基础态没写 `min-width`（默认 `auto`，受 `:size` 抑制收缩），
   * `.title-text` 基础态是 `0`。统一写成 0 会顺手放宽桌面档 `<input>` 的收缩
   * 下限 —— 那是一个没人要求的行为变更，且只在极端窄输入框上才看得出。
   */
  .title-input {
    flex: 0 1 auto;
    min-width: auto;
  }
  .title-text {
    flex: 0 1 auto;
    min-width: 0;
  }
  .titlebar:has(.ro) .title-text {
    max-width: calc(50% - 0.5 * var(--rail-shift, 0px) - 104px);
  }
}
/* 版本号是可点的按钮（见模板处的说明）：外观仍是一行小字，不要按钮框。 */
.ver {
  color: var(--c-muted);
  font-size: var(--fs-12);
  background: transparent;
  border: none;
  padding: 0;
  font-family: inherit;
  cursor: pointer;
}
.ver:hover {
  color: var(--c-text);
  text-decoration: underline;
}
/*
 * 5.15.4 第 3 条：每日笔记的「昨天 / 明天」。
 * 与 .flag 同尺寸同交互（--tap-min 是唯一来源），只是不参与"高亮态"那套
 * on/aria-pressed —— 它是导航不是开关。两个按钮贴在一起算一组，故 gap 0、
 * 各自圆角，避免视觉上像两个独立开关。
 */
.daily-nav {
  /*
   * 【第五十轮】基础态**隐藏**，≥ 900 起才出现（与 `.flag-opt` 同一档）。
   *
   * 为什么不是 520：这一行的固定开销是
   *   内边距 24 + 汉堡 48 + 返回 48 + 标签 88 + 右侧图标组 160 + 间隙 24 = 392，
   * 再加两个 `--tap-min` 的日期间导航 96 = **488**。而 600–1080 这一段是
   * **双栏**：列表列吃掉 280，第三栏只剩「视口 − 280」——
   *   600 → 320、700 → 420、768 → 484、900 → 620。
   * 实测（强制显示后逐档量 `titlebar.scrollWidth`）：760 还溢出 24、788 才归零，
   * 而 900 档标题仍有 152px 可用 —— 所以取 900，与另外两枚图标按钮同一档，
   * 界面上"窄屏收动作"只有**一条**分界线。
   *
   * 隐藏不等于丢功能：`⋯` 菜单里补了同样的「前一天 / 后一天」（见
   * `MORE_ITEMS`），手机上没有别的入口能维持"时间线前后翻"这个语义。
   */
  display: none;
  align-items: center;
  gap: 0;
  flex: 0 0 auto;
  margin-left: 4px;
}
/* ≥900px 才有空间（断点只用 min-width，见 4.1 / P60）。 */
@media (min-width: 900px) {
  .daily-nav {
    display: inline-flex;
  }
}
.daily-nav-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: var(--tap-min);
  height: var(--tap-min);
  border: 1px solid transparent;
  background: transparent;
  color: var(--c-muted);
  border-radius: var(--radius-sm);
  cursor: pointer;
  padding: 0;
}
/*
 * 【第三十七轮】hover 与 `.flag` 对齐成"图标按钮"口径：**底色**先亮、边框不亮。
 * 原实现只给 `border-color: var(--c-border)` —— 一个 1px 方框在暗色主题上几乎
 * 看不见，且同一行里 `.flag` 是填色反馈、这两枚是描边反馈，看起来像两种控件。
 */
.daily-nav-btn:hover {
  color: var(--c-text);
  background: var(--c-hover);
}
.daily-nav-btn:active {
  background: var(--c-active);
}
.flag {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  /*
   * 【第二十九轮】**触摸目标回归 4.5**：原实现是 `padding: 4px` + 20px 图标
   * = 28×28 的盒子，只有桌面档下限（36）的 78%，鼠标点得中、触屏点不准。
   * 与 .tb / .back / .dock-btn 统一取 `--tap-min`，图标仍 20px（标题栏这一组
   * 同档，不与工具栏的 18 混）。
   */
  width: var(--tap-min);
  height: var(--tap-min);
  border: 1px solid transparent;
  background: transparent;
  color: var(--c-muted);
  border-radius: var(--radius-md);
  padding: 0;
  cursor: pointer;
  /*
   * 【第三十六轮 · 补齐交互三态】这一组按钮（置顶 / 收藏 / 属性 / 信息 / 更多）
   * 此前**只有 `:disabled` 一种状态**，鼠标悬停没有任何反馈 —— 用户原话
   * "标题栏右侧按钮 hover 时没有样式"。同屏的 `.tb`（工具栏）与 `.back`
   * 都有 hover，唯独这一组没有，属于漏写而不是刻意。
   *
   * 口径与 `.tb` / `.back` / `.side-item` 一致：
   *   hover → `--c-hover` 底 + 文字升到 `--c-text`（默认是 muted，稍淡）；
   *   active → `--c-active` 底（按下的一档，比 hover 重，避免"按了没反应"）；
   *   `.on` → accent 图标 + accent 细框（已开启的置顶 / 收藏）。
   * 全部走令牌 ⇒ 六套主题自动跟随，不写任何字面色值。
   *
   * 用 `background-color` 而不是描边：这一排 5 个按钮紧挨标题，逐项加框会让
   * 标题栏变得像一排输入框；底色变化是"可点"的通行表达（GitHub / Notion 顶栏）。
   */
  transition:
    background-color var(--transition),
    color var(--transition),
    border-color var(--transition);
}

.flag:hover:not(:disabled) {
  background: var(--c-hover);
  color: var(--c-text);
}

.flag:active:not(:disabled) {
  background: var(--c-active);
}

.flag:focus-visible {
  /* 键盘可达：环由全局 `:focus-visible` 提供，这里只保证它不被圆角裁切。 */
  outline-offset: 1px;
}

.flag.on {
  color: var(--c-accent);
  border-color: var(--c-accent);
  background: color-mix(in srgb, var(--c-accent) 8%, transparent);
}

.flag.on:hover:not(:disabled) {
  background: color-mix(in srgb, var(--c-accent) 14%, transparent);
}
.flag:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}
/*
 * ── 【第五十轮】标题栏的"可收"图标（属性 / 信息）──────────────────────────
 *
 * 五个 `.flag` 各 36px + 4 个 8px 间隙 = 212px，加条内边距与汉堡共 **272px**。
 * 768px 平板竖屏的第三栏只有 484px ⇒ 标题被挤到 72px（"第五十…"）；
 * 393px 手机上整排图标**溢出到屏幕外**被裁掉，用户看到 5 个按钮里的 3 个，
 * 而且没有任何提示。
 *
 * 只让其中两个（属性 / 信息）随宽度让位：置顶 / 收藏是高频开关，⋯ 是出口，
 * 三个必须常驻；属性与信息是"偶尔看一眼"的面板，收进 ⋯ 正是行业做法
 * （Notion / Bear / Craft 的窄屏一致）。
 *
 * 用 `display: none` 而不是 `visibility` / `opacity`：隐藏的按钮必须是
 * **真正退出布局**，否则它占的 36px 仍然在，等于没省。
 */
.flag-opt {
  display: none;
}
@media (min-width: 900px) {
  .flag-opt {
    display: inline-flex;
  }
}
/*
 * 【第五十四轮】预览 / 编辑切换：与 `.flag-opt` **正好相反** —— 基础态显示，
 * ≥ 900px 隐藏。
 *
 * 桌面端不需要它：`.toolbar` 上有「预览 / 编辑 / 分屏」三个分段按钮（4.4.2.3），
 * 那是"文档级视图切换"的正规位置；标题栏再放一枚就是同一动作两处入口。
 * 而 900 以下 `...` 那一行工具栏是**格式命令**、没有模式切换，所以这一枚是
 * 窄屏唯一的那条路（4.13 的"菜单等价入口"在模式切换上的对应项）。
 */
.flag-mode {
  display: inline-flex;
}
/*
 * 【第五十九轮】隐藏断点从 900 收到 **840**，与顶部工具栏的出现线对齐。
 *
 * 原来两档不同步：`.ed-bottom-wrap`（底栏）在 ≥840 就已经收掉（编辑/预览的底栏
 * 入口随之消失），而 `.flag-mode` 要到 ≥900 才隐藏 —— 于是 840–899 这 60px 的
 * 窗口里，同一个动作同时有三个入口：标题栏那枚图标 + 工具栏的「编辑」「预览」
 * 两枚按钮。用户报的"最左边那个编辑图标是不是多余"正是这一族重复的显影。
 *
 * 对齐后的口径：**<840 用标题栏图标，≥840 用工具栏**，任何一档都只有一个入口。
 */
@media (min-width: 840px) {
  .flag-mode {
    display: none;
  }
}
/*
 * 4.12：上传进度条 —— 标题栏下方的细条（2px），多文件时右侧显示"3 / 8"。
 *
 * 做成 2px 细条是刻意的：它只在上传期间出现，粗进度条会挤动下方工具栏与正文，
 * 造成"输入时界面抖一下"。
 */
.upbar {
  position: relative;
  height: 2px;
  background: var(--c-border);
  overflow: visible;
}
.upbar-fill {
  height: 100%;
  background: var(--c-accent);
  /*
   * 【M3 第 4 批 · 性能】用 `transform: scaleX()` 取代动画 `width`。
   *
   * `width` 是**布局属性**：动画它的每一帧都要重算布局并重绘，而进度条在上传
   * 期间每 200 ms 更新一次（0.2s 过渡 × 多次更新 = 连续重排）。
   * `scaleX` 走合成层，不触发布局、不触发重绘 —— 4.14 的"禁止动画化布局属性"。
   * 故这里 width 恒为 100%（基准），进度由 scaleX 表达，见模板里的绑定。
   */
  /*
   * 【第十三轮】基准宽度 = **可见宽**（盒子宽 − rail-shift），不是盒子宽。
   *
   * `scaleX` 的比例是相对自身宽度的：基准取盒子宽时，可见区只显示前
   * (W−rail)/W，于是"传到 50%"在屏幕上看起来是 77%（W=1600 / rail=560 实测）
   * —— 与 `.upbar` 那条被裁到可见区的底槽也对不上。
   */
  width: calc(100% - var(--rail-shift, 0px));
  transform-origin: left center;
  transform: scaleX(0);
  /* 【第十轮】与全站动效令牌同源（原本是硬编码 0.2s ease-out）。 */
  transition: transform var(--dur-base, 180ms) var(--ease-standard, ease);
}
.upbar-text {
  position: absolute;
  right: var(--sp-3, 12px);
  top: 4px;
  font-size: var(--fs-12, 12px);
  color: var(--c-muted);
}

/*
 * 5.13 专注模式：开启时**自动隐藏**工具栏与状态栏（4.4.2.2 明文）。
 * 【第 15 章审查补录 · M3.3】此前只有状态切换的语义，没有对应样式 ——
 * 表现为"按了 Alt+Z 什么都没发生"。
 */
/*
 * 4.4.2.1：桌面端面包屑。移动端用返回箭头（同一行的两种形态）。
 * 段名过长时省略号截断 —— 面包屑挤爆标题栏会把标题输入框压没。
 */
.crumbs {
  display: flex;
  align-items: center;
  min-width: 0;
  overflow: hidden;
  padding-left: var(--sp-2, 8px);
}
.crumb {
  border: 0;
  background: transparent;
  color: var(--c-muted);
  font-size: var(--fs-12, 12px);
  padding: 0;
  cursor: pointer;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
  max-width: 160px;
}
.crumb:hover {
  color: var(--c-text);
  text-decoration: underline;
}
.crumb-sep {
  margin: 0 4px;
  color: var(--c-border);
}

/* 4.10：只读态提示条（合并引导 / 回收站剩余天数）。 */
.ro-bar {
  display: flex;
  align-items: center;
  gap: 12px;
  /*
   * 【响应式修正】提示语 + 两个按钮是固定宽度的一排，窄容器下会把按钮挤出
   * 屏幕边缘（与工具栏同一类问题）。这里允许换行：提示条是**内容**，高度
   * 让位给内容是移动端的通行取舍（短文本换行后仍可读）。
   */
  flex-wrap: wrap;
  min-width: 0;
  padding: 8px 16px;
  /* 4.6 字号阶梯为 12 / 14 / 16 / 18 / 20 / 24，没有 13px 这一档。
     本条是紧贴工具栏的细条，与 4.4.2.4 的状态栏同一角色，取 12px。 */
  font-size: var(--fs-12);
  color: var(--c-text);
  background: var(--c-surface);
  border-bottom: 1px solid var(--c-border);
}
.ro-bar .ro-btn {
  border: 1px solid var(--c-border);
  background: transparent;
  color: inherit;
  font: inherit;
  padding: 2px 10px;
  border-radius: var(--radius-sm);
  cursor: pointer;
}
.ro-bar .ro-btn.danger {
  /* 4.12：破坏性操作的主按钮为危险色。 */
  background: transparent;
  border-color: var(--c-danger);
  color: var(--c-danger);
}

.ro-bar .ro-btn.primary {
  border-color: var(--c-accent);
  color: var(--c-accent);
}
.ro-bar .ro-btn:hover {
  background: var(--c-bg);
}

/* 4.4.2.4：版本号改成可点按钮后需重置 UA 外观（原来是个 span）。 */
.ver {
  border: 0;
  background: transparent;
  color: inherit;
  font: inherit;
  padding: 0;
  cursor: pointer;
}
.ver:hover {
  color: var(--c-accent);
  text-decoration: underline;
}

.editor-focus .toolbar,
.editor-focus .statusbar {
  display: none;
}

/* ── 4.3.3 移动端底部工具栏 ──────────────────────────────────────────── */
/*
 * 【第五十三轮】底栏改为**两行一组**：主动作行（`.ed-bottom`，56px）+ 可展开的
 * 第二行（`.ed-more-strip`，48px）。外层包一层是为了给"一起隐藏"一个单点
 * （≥ 840px 时两行同时消失，只写一条规则）。
 *
 * 两行都是 `flex: 0 0 auto` 的流内元素 —— 它们**压缩正文的可用高度**，
 * 而不是盖在正文上。这正是用户要的"不遮挡正文"：视觉上正文变矮 48px，
 * 但每一个字仍然完整可见、可点、可滚。
 */
.ed-bottom-wrap {
  flex: 0 0 auto;
  display: flex;
  flex-direction: column;
  background: var(--c-surface);
}

/*
 * 第二行：横向滚动的图标条。
 *
 * 为什么滚动而不是换行：14 个动作按 48px 排是 672px，换行会变成 3 行 144px，
 * 正文被压掉的面积比旧抽屉还大；滚动则永远只占一行 48px。
 * `-webkit-overflow-scrolling: touch` 已不需要（iOS 13 起默认动量滚动），
 * 写上只是让老版本 Safari 也顺滑。
 */
.ed-more-strip {
  flex: 0 0 auto;
  display: flex;
  align-items: center;
  gap: 2px;
  height: 48px;
  padding: 0 6px;
  overflow-x: auto;
  overflow-y: hidden;
  scrollbar-width: none;
  border-top: 1px solid var(--c-border);
  background: var(--c-bg);
  -webkit-overflow-scrolling: touch;
}
.ed-more-strip::-webkit-scrollbar {
  height: 0;
}
/* 分隔：把"格式命令"与"整屏动作（专注写作 / 信息面板）"分开 —— 两者的
 * 作用域不同（改一处字 vs 换整个界面），混成一串会让人以为它们是同类。 */
.ed-strip-sep {
  flex: 0 0 1px;
  width: 1px;
  height: 24px;
  margin: 0 4px;
  background: var(--c-border);
}

.ed-bottom {
  flex: 0 0 auto;
  display: flex;
  align-items: center;
  justify-content: space-around;
  gap: 4px;
  height: 56px;
  padding: 0 6px;
  /* 4.5：按钮不许收缩（见 `.ed-bt`），360px 以下极端窄屏允许横向滚动兜底，
   * 而不是把按钮压到下限之下或被裁掉。 */
  overflow-x: auto;
  overflow-y: hidden;
  scrollbar-width: none;
  border-top: 1px solid var(--c-border);
  background: var(--c-surface);
}
.ed-bottom::-webkit-scrollbar {
  height: 0;
}
/*
 * 4.5：移动端触摸目标 ≥ 48×48。中间那颗"更多"同样是 48。
 * 7 个 × 48 = 336，360px 视口（内边距 12）放得下。
 *
 * 【第二十二轮】`flex` 从 `0 1 48px` 改成 **`0 0`（不许收缩）**：
 * 原来带 `flex-shrink: 1`，在 360px 视口里 7×48 + 4×6 比可用宽多 12px，
 * 浏览器就把每颗静默缩到 46.3px —— 尺寸看起来"差不多"，实际已经跌到
 * 4.5 的下限之下，而且没有任何报错。宁可让这一条横向滚动兜底，也不许缩小。
 */
.ed-bt {
  flex: 0 0 var(--tap-min);
  width: var(--tap-min);
  height: var(--tap-min);
  display: flex;
  align-items: center;
  justify-content: center;
  border: 0;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--c-text);
  cursor: pointer;
}
.ed-bt:disabled {
  opacity: 0.4;
}
/*
 * 4.3.4 的沉浸态**不用单独一个类**（原 `.ed-bottom.ed-hidden`）。
 * 沉浸是编辑器级的整体状态（标题栏 / 状态行 / 工具栏一起收），由根节点的
 * `.editor-immersive` 一处控制（见 `.editor-immersive ...` 那组规则）。
 *
 * 【第五十三轮】`⋯` 展开的第二行也交给同一个开关收起 —— 第二行属于"移动端底栏"，
 * 桌面档（≥ 840px）本来就没有，故只隐藏外层容器一处即可。
 */
@media (min-width: 840px) {
  .ed-bottom-wrap {
    display: none;
  }
}
/* ⋯ 处于展开态时的按下提示（`aria-expanded` 的视觉对应）。 */
.ed-bt.ed-bt-on {
  background: var(--c-bg);
  color: var(--c-accent);
}

/* ── 4.3.5 底部抽屉：容器 = `.panel`（移动档形态） ────────────────────── */
/*
 * 【第五十四轮】`.ed-sheet` 整组删除（遮罩 / 本体 / 标题行 / ✕ 四条）。
 *
 * 它不是被替换，是**被合并**：属性面板与信息面板在移动端都进 `.panel` 的抽屉
 * 形态（那条 `@media (min-width: 841px)` 之上的默认态）。所以这里的四条样式
 * 一个都不该留下 —— 留下就是给"第三块板"预备了一套皮。
 *
 * 两个新件：遮罩（点空白关闭）与抓手（下滑关闭）。
 */
.panel-mask {
  position: fixed;
  inset: 0;
  /*
   * 低于 `.panel-zone`（`--z-drawer`）一档：面板必须画在遮罩**之上**，
   * 而同为 drawer 级会互相打架（同 z-index 只看 DOM 顺序，顺序一变就翻车）。
   *
   * 【第七十七轮】从 `calc(--z-drawer - 1)` 改成显式的 `--z-scrim`：表达式
   * 版本的 99 与移动端底栏同值，同值只按 DOM 顺序决胜负 —— 底栏在 App.vue
   * 里排在 AppShell 之后，于是"编辑器面板的遮罩盖不住底栏"。层级阶梯现在
   * 是 底栏 90 < 遮罩 95 < 抽屉 100，三档各占一个数，不再有借用。
   */
  z-index: var(--z-scrim, 95);
  /*
   * 纯色 alpha，不叠 `backdrop-filter`：全屏模糊要每帧重采样底图、另开
   * backdrop root，成本与面积成正比（第五十三轮的性能评审结论）。
   * 这里面积是全屏，收益为零。
   */
  background: var(--scrim-soft, rgb(0 0 0 / 35%));
  /*
   * 遮罩出现的常见掉帧源不是遮罩本身，而是"底下列表还在跟着手指滚"
   * —— 关掉遮罩上的触摸手势，让这一层只做"点即关闭"。
   */
  touch-action: none;
}
/*
 * 抓手：iOS sheet 的标准件（36×5 的圆角条，桌面语汇里没有）。
 *
 * 高度给 28px 而不是 5px：**命中区**要够手指按（4.5 的 48px 是按钮下限，
 * 抓手是拖拽手柄，行业惯例给 24–32px 的按压带），视觉上仍只有 5px。
 */
.panel > .panel-grab {
  /* 特异性必须高于 `.panel > *`（那条给所有子项 `flex: 1 1 auto` 以便内容伸缩）——
   * 抓手不参与伸缩，否则它会被拉成抽屉高度的 1/3 那么厚。 */
  flex: 0 0 auto;
  display: flex;
  align-items: center;
  justify-content: center;
  height: 28px;
  padding-top: 8px;
  cursor: grab;
  touch-action: none;
}
.panel > .panel-grab:active {
  cursor: grabbing;
}
.panel-grab-bar {
  width: 36px;
  height: 5px;
  border-radius: 3px;
  background: color-mix(in srgb, var(--c-muted) 45%, transparent);
}
/*
 * 拖拽中**必须关掉过渡**：`.panel` 的 `transition: transform 180ms` 会让手指
 * 移动与面板位移之间差出半拍，看起来像"橡皮筋"。松手复位时再让过渡回来，
 * 于是"关掉"是一个 180ms 的动画、"没到阈值"是一次弹回。
 */
.panel.is-dragging {
  transition: none;
}
/*
 * 旧的"更多"抽屉网格（`.ed-sheet-grid` / `.ed-more` / `.ed-more-wide` /
 * `.ed-sheet-stat`）**整组删除**：第五十三轮把"更多"改成第二行图标条之后，
 * 这几个类在模板里已经没有任何使用者。
 *
 * 留着它们的代价很实在：`.ed-more { min-height: 48px; border: 1px solid ... }`
 * 是一个**看起来随时可以复用**的样式，下一次有人要给信息抽屉加个按钮时就会
 * 顺手用上，于是"抽屉里又长出一排文字按钮"，用户报过的问题原样复发。
 */

/*
 * 【M3 第 6 批 · 4.3.3】**移动端工具栏在底部**。
 *
 * 移动优先写法（4.1 第 1 条：断点只用 `min-width`）：基础态（< 840px）顶部
 * 那一行**不显示**，≥ 840px 才显示。写成 `max-width: 839px { display: none }`
 * 也能得到同样效果，但那是桌面优先（先给桌面样式再撤销），与本节同一条规则
 * 冲突。
 */
.toolbar {
  /*
   * 4.4.2.2「按钮区高度 40px」→ 写成 **min-height**。
   *
   * 4.5 把按钮尺寸钉成 `--tap-min`（36 / 48）之后，容器再窄也不许缩小按钮，
   * 于是极窄容器只剩「换行」与「裁切」两条路。固定 `height: 40px` 会让第二行
   * 溢到盒外（shell 的 overflow:hidden 直接切掉，正是第 4 批修过的那类 bug）；
   * 改 min-height 后正常宽度仍是 40px，需要换行时才长高。
   */
  min-height: 40px;
  display: none;
  align-items: center;
  border-bottom: 1px solid var(--c-border);
  padding: 0 12px;
  /*
   * ╔══════════════════════════════════════════════════════════════════╗
   * ║ 【第六十七轮 · 真缺陷】这里的 `z-index` 是**功能性的**，不是修饰。 ║
   * ╚══════════════════════════════════════════════════════════════════╝
   *
   * 现象：编辑模式下点工具栏的「⋯」，**看起来什么都没发生** —— 菜单其实已经
   * 渲染进 DOM（实测 `.tb-menu` 有 168×84 的真实宽高），只是被正文盖住了。
   * 判据：`document.elementFromPoint(菜单中心)` 命中的是 `.cm-line`，不是菜单。
   *
   * 根因不在 `.tb-menu` 的 `z-index: 30`，而在**它的祖先成了一个层叠上下文**：
   * AppShell 为了让工具栏按钮排"折叠侧栏后仍居中在可见区"，给 `.tb-row` 加了
   * `transform: translateX(-rail/2)`（见 AppShell 的右缘补偿登记处）。按规范，
   * 非 none 的 transform 会创建层叠上下文 —— 于是 `z-index: 30` 只在 `.tb-row`
   * **内部**有效，对外整体退化成"一个 z-index: auto 的块"，与正文
   * `.cm-editor`（`position: relative`，DOM 在后）同层，后者按文档顺序盖住了它。
   *
   * `overflow` 也是同一个家族的坑（第六十六轮的导出子菜单）：**浮层能不能被
   * 看见，取决于它的祖先有没有被"关进"某个层叠上下文，而不是它自己的 z-index。**
   *
   * 修法：把整条工具栏抬到正文之上（`position: relative` 早已有，这里补
   * `z-index`）。工具栏是"浮动层（下拉 / 菜单）的宿主"，本来就该在内容层之上；
   * 20 是给本栏留的层级号，全站更大的浮层（`ContextMenu` 400、模态 500+）都在
   * body 下，与这里不冲突。
   */
  position: relative;
  z-index: 20;
}
@media (min-width: 840px) {
  .toolbar {
    display: flex;
  }
}
/*
 * 【第十二轮】按钮排：**居中** + 组间竖线。
 *
 * 居中：工具栏按钮少（12 个图标 + 5 个视图/保存），左对齐时右侧留一大片空，
 * 视觉重心压在左端、与居中的正文列也不在同一个轴上。Word / Google Docs /
 * Notion / 语雀的工具条都是居中的（或至少与内容列同轴）。
 *
 * 独立成 `.tb-row` 而不是直接给 `.toolbar` 加 `justify-content: center`：
 * 折叠时这一排要整体 `translateX(-rail/2)` 才能继续居中在**可见区**，
 * 而 `.toolbar` 自己带着 `border-bottom` —— 它一平移，分隔线也跟着跑。
 */
.tb-row {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 4px;
  min-width: 0;
  /*
   * 4.5 + 4.4.2.2：按钮**不许为了塞进一行而缩小**（每颗恒 ≥ `--tap-min`）。
   * 容器窄到放不下时允许换行 —— 换行只是多占一行高，缩小则直接失去合规性；
   * 裁切更糟（按钮消失且无任何提示）。放得下时这一行与 `nowrap` 完全一致。
   */
  flex-wrap: wrap;
  row-gap: 2px;
}
/*
 * 【响应式修正】极简档（容器 < 480px）把间距也收一档。
 *
 * 只减集合不够：390px 视口里 11 个按钮按 4px 间距要 372px，加上 24px 内边距
 * 已经贴近 390px 的上限，任何一档按钮尺寸变动都会重新溢出。间距 4→2、
 * 内边距 12→8 之后同样的按钮只占 344px，留出 46px 余量。
 * 按钮**不缩小**（现在是 4.5 的 `--tap-min`）：触控目标再小就够不着了，
 * 宁可让间距让步、再不行让 `.tb-row` 换行。
 */
.toolbar-phone {
  padding: 0 8px;
}
.toolbar-phone .tb-row {
  gap: 2px;
}
.tb {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  /* 4.5：图标按钮最小尺寸**只取令牌**，不再写 28px 字面量。 */
  width: var(--tap-min);
  height: var(--tap-min);
  border: 1px solid transparent;
  background: transparent;
  color: var(--c-muted);
  border-radius: var(--radius-md);
  cursor: pointer;
}
.tb:hover:not(:disabled) {
  color: var(--c-text);
  border-color: var(--c-border);
}
.tb:disabled {
  opacity: 0.4;
  cursor: not-allowed;
}
.tb.active {
  border-color: var(--c-accent);
  color: var(--c-accent);
}
.tb-save {
  color: var(--c-text);
}
.tb-save:hover:not(:disabled) {
  color: var(--c-accent);
}
.tb-sep {
  width: 1px;
  height: 20px;
  background: var(--c-border);
  margin: 0 4px;
}
/* 菜单挂在自己按钮的容器上：工具栏宽度随按钮增减变化，
   写死 right 偏移会在布局一变时就错位。 */
.tb-drop {
  position: relative;
  display: inline-flex;
}
.tb-menu {
  position: absolute;
  top: calc(100% + var(--sp-1));
  right: 0;
  z-index: 30;
  display: flex;
  flex-direction: column;
  gap: 2px;
  background: var(--c-surface);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-md);
  padding: var(--sp-1);
  min-width: 168px;
  box-shadow: var(--shadow-2);
  /*
   * 【响应式修正】菜单在窄容器下会收进全部六个格式命令（见 `moreItems`），
   * 项数从 2 涨到 8；不设上限时它能长过视口高度，末尾几项在屏幕外点不到。
   * 60vh 是浮层的常规上限（Ant Design / Radix 同量级）。
   */
  max-height: 60vh;
  overflow-y: auto;
}
.tb-menu-item {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  border: none;
  background: transparent;
  color: var(--c-text);
  padding: var(--sp-2) 10px;
  border-radius: var(--radius-xs);
  cursor: pointer;
  font-size: var(--fs-14);
  line-height: 20px;
  text-align: left;
  white-space: nowrap;
}
.tb-menu-item:hover {
  background: var(--c-hover);
}
.degrade {
  margin: 0;
  padding: 6px 12px;
  font-size: var(--fs-12);
  color: var(--c-warning);
  background: var(--c-surface);
  border-bottom: 1px solid var(--c-border);
}

/*
 * 拆分第 ② 步失败的常驻提示条（5.2）。
 * 与 `.ro-bar` 同构：贴顶、带两个动作按钮；用 `--c-warning` 底色 ——
 * 它不是错误（新笔记已成功创建），而是"需要用户补一步"的提醒。
 */
.split-bar {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: var(--sp-2);
  padding: var(--sp-2) var(--sp-4);
  font-size: var(--fs-12);
  color: var(--c-text);
  /*
   * 底色用 `--c-surface-2`（浅灰）而不是 `--c-warning`：4.6 定下"彩色配额 = 一处
   * （danger）"，而这条提示**不是错误** —— 新笔记已成功创建，只是需要用户补一步。
   * 用黄底会与连接状态条的 deferred 黄条撞色，用户会以为保存挂了。
   */
  background: var(--c-surface-2);
  border-bottom: 1px solid var(--c-border);
}
.sbtn {
  min-height: var(--tap-min);
  padding: 0 var(--sp-2);
  font-size: var(--fs-12);
  color: var(--c-text);
  background: var(--c-surface);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
  cursor: pointer;
}
/*
 * 正文区。
 *
 * 【第 4 批】改成 **flex row 容器**：正文（.body-main）与右侧面板（.panel）
 * 是它的两个子项。面板的挤压 / 覆盖两种形态**只由一条媒体查询切换**，
 * 不引入任何 resize 监听（性能优先，与 4.4.2.3 的"判据放 computed、
 * 不要 resize 监听"同一口径）。
 */
.body {
  flex: 1;
  min-height: 0;
  display: flex;
  position: relative;
  overflow: hidden;
}
.body-main {
  flex: 1 1 auto;
  min-width: 0;
  overflow: auto;
  /*
   * 【M3 第 4 批 · UI 修复】正文区铺底色。
   *
   * 【第二十九轮 · 用户实测"编辑框/预览框看不出边界"】改的是**层次关系**，
   * 不是给正文加框：
   *   · 外层（本层）= 画布色 `--c-bg`（paper 下 #f7f6f3 的暖白），
   *     内容是**一列纸面** `--c-surface`（#ffffff）；
   *   · 纸面列由 `.cm-host` / `.np-body` 自己的 max-width 决定 —— 栏宽
   *     ≤ 800px 时它铺满，看不出接缝（这时"无边界"是正确的：整栏都是正文）；
   *     栏宽 > 800px 时两侧自然出现一条画布色留白，边界由**明度差**表达。
   *
   * 为什么仍不加边框 / 圆角 / 阴影（4.6「正文编辑区视觉」明文）：
   * Notion / Typora / Obsidian / 语雀的正文列都是无框的 —— 正文外面再套一圈
   * 描边是"框中框"，视觉权重会从内容转到边框上。纸面感由底色承担，够了。
   *
   * 这也让"侧栏 / 列表 = 画布，正文 = 纸面"重新成立（4.6 明度朝内容递增），
   * 而第三栏与第二栏仍能分辨（工具栏 / 状态栏是 surface，正文沟槽是 bg）。
   */
  background: var(--c-bg);
}
/*
 * 【M3 第 4 批 · 性能】**右侧停靠区**：面板恒为覆盖式，永不进入布局流。
 *
 * 原实现在 ≥ 1440px 把面板改成 `position: static`（挤压式），正文区被收窄 ——
 * 那会让 CM6 与预览区**整片重排重绘**；而宽屏恰恰是长文场景，最不该动行宽。
 * 方案书 4.4.2.5 的"≥ 1440px 挤压"规则已随 4.14.1 作废。
 *
 * `.panel-zone` 绝对定位于正文区右缘，**只占停靠条那点宽**：
 *   · 未展开时宽 = 停靠条宽（28px），鼠标移出即收起；
 *   · 展开时宽 = 停靠条 + 面板，这样"从停靠条移进面板"仍在区内，不会被
 *     mouseleave 判定为离开而把用户正在看的面板收掉。
 * 宽度变化只影响这个绝对定位元素自身，**不触发兄弟节点的重排**。
 */
.panel-zone {
  position: absolute;
  top: 0;
  right: 0;
  bottom: 0;
  z-index: var(--z-drawer);
  display: flex;
  align-items: stretch;
  /*
   * 【M3 第 4 批 · 二次审查】基础态（移动端）宽度为 **0**。
   *
   * 移动端面板是底部抽屉（fixed 全宽），停靠区里唯一占位的是 `.dock`；而移动端
   * **没有 hover**，停靠条的"悬停预览"语义不成立，它只剩下一根 28px 的竖条白占
   * 横向空间并压住正文右缘 —— 375px 的屏上这是 7.5% 的宽度。
   * 移动端打开抽屉走**工具栏按钮**（已有 property / info 两个入口），不依赖停靠条。
   */
  width: 0;
  pointer-events: none;
}
.panel-zone > * {
  pointer-events: auto;
}

/*
 * 停靠区容器（第四十八轮定稿）：**透明、满高、右上角定位、不吞点击**。
 *
 * 它现在只是"位置与热区"，不画任何东西。上一版在它里面塞了一枚玻璃浮标，
 * 白底正文下就是一块贴边的白面 —— 那就是"丑"的来源。行业口径（Notion / Craft /
 * Obsidian / VS Code）里，收起态的面板入口**没有一个是常驻的一块面**：要么是
 * 标题行里的一枚图标，要么是 hover 到边缘才浮出来的按钮。
 *
 * 三个落点：
 *   ① 位置 = **右上角**（`align-self: flex-start` + `padding-top`），不是右缘居中
 *      —— 后者是抽屉把手的语汇；
 *   ② `pointer-events: none`：收起态下右缘 36px 内的正文**重新可点可选**
 *      —— 旧实现整条把点击吞掉，最后 36px 里的文字点不到，是个隐性缺陷；
 *   ③ 一切视觉交给按钮自己（hover 单枚出浅底），容器不带底、不带影、不带圆角。
 */
.dock {
  /* 【二次审查】基础态（移动端）**隐藏**：移动端无 hover，停靠区失去"悬停预览"
   * 语义，且会白占横向空间；打开抽屉走工具栏按钮。≥ 841px 才由断点显示。 */
  display: none;
  /*
   * 【第四十八轮】**从 flex 流里脱出来，钉在停靠区右上。**
   *
   * 作为 `.panel-zone` 的 flex 子项时，面板一展开（zone 宽 36 → 356），按钮组就
   * 被推到左边 320px —— 而展开恰恰是由"hover 按钮"触发的：鼠标停在按钮上的一瞬间
   * 按钮自己跑了，鼠标落到面板上，想接着点第二枚按钮得重新找位置。右上角的入口
   * 一旦会漂移，就不再是"角落里的固定控件"了。
   *
   * 绝对定位到 `right: 0; top: 0` 后，面板从它**下面**滑出，入口原地不动；
   * `.panel` 由下面断点让出 `--tap-min` 宽的通道，两者不重叠。
   */
  position: absolute;
  top: 0;
  right: 0;
  /* 4.5：宽度仍与触摸目标同源（`--panel-reserve` 的推导依赖它）。 */
  width: var(--tap-min);
  flex-direction: column;
  /* 内容靠右贴到 `padding-right` 让出的边界上。 */
  align-items: flex-end;
  justify-content: flex-start;
  /*
   * 顶 16、右 8：`.panel-zone` 的定位原点已在工具栏之下，所以 16 就落在内容区
   * 顶部 —— 图标组正好贴在**标题行右侧**，与面板滑出时的头部同一处。
   * 右边留 8 让图标组离窗缘有一条缝：贴窗缘的元素读作"栏"，离窗缘的读作"控件"。
   */
  padding: 16px 8px 0 0;
  background: transparent;
  border-left: 0;
  pointer-events: none;
}
/*
 * 按钮组容器：**纯布局** —— 没有背景、没有影、没有圆角。
 *
 * 它只负责把两枚按钮竖着码起来（gap 2），让它们成为一个可预期的矩形；
 * 一切视觉由按钮自己承担。这就是"无容器"：静止时屏幕上不多一块面。
 *
 * 尺寸推演：条宽 `--tap-min`（桌面 36），右边让出 8 ⇒ 内容区 28 ⇒ 按钮 28×28。
 * 28 低于设计系统的 36 触摸档，这里是有意的：停靠区只在 ≥841px 出现，那是指针
 * 设备档（WCAG 2.5.8 AA 要求 24×24，28 有 4px 余量）；触摸档（< 841px）停靠区
 * 本就 `display: none`，入口走工具栏按钮。
 */
.dock-pill {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 2px;
  padding: 0;
  background: transparent;
  /* 父级两层都是 none（为了让右缘正文可点），按钮自己把事件收回来。 */
  pointer-events: none;
}
/*
 * 这里**没有** `.dock-pill:hover` —— 容器没有形体，就谈不上"容器被悬停"。
 *
 * 上一版需要它，是因为胶囊自己有底：鼠标落在两枚按钮之间的 2px 间隙时，不点亮
 * 胶囊就毫无反馈。现在视觉单元是**按钮**，反馈也由按钮给：落在按钮上就亮，
 * 落在间隙里什么都不亮 —— 与 Notion 右上角那组图标的行为一致。
 */
/*
 * 图标按钮：**它自己就是控件**（外层没有容器底），hover 才出浅底。
 *
 * 尺寸从 `--tap-min` 派生、不写死 28：桌面档 36 − 8 = 28，触摸档 48 − 8 = 40。
 * 这 8px 与 `.dock` 的 `padding-right: 8px` 是同一个数 —— 让按钮组正好铺满停靠区
 * 的内容宽，不会溢出压住面板左缘（P137「尺寸不散落成字面量」）。
 *
 * 圆角 `--radius-xs`（6px，与 `.tb` / 菜单项同档）：28px 的方块配 18px 半径就是
 * 正圆，在矩形面板语汇里显卡通。圆角在系统里有语义 —— 越大越"漂浮/临时"，
 * 越小越"嵌在界面里"，面板开关属于后者。
 */
.dock-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: calc(var(--tap-min) - 8px);
  height: calc(var(--tap-min) - 8px);
  padding: 0;
  color: var(--c-muted);
  background: transparent;
  border: none;
  border-radius: var(--radius-xs);
  /* 父级两层是 pointer-events: none（右缘正文要可点），事件在这里收回。 */
  pointer-events: auto;
  cursor: pointer;
  transition:
    background var(--transition),
    color var(--transition);
}
.dock-btn:hover {
  color: var(--c-text);
  background: var(--c-hover);
}
/*
 * 固定态：**柔和强调色**（16% 底 + 强调色图标），不用实心强调色块。
 *
 * 实心块在这里会变成一个"实心方块 + 白图标"，重量压过同组的另一枚按钮，且与
 * 侧边栏 `aria-pressed` 的软底风格不一致（那里也是 `--c-selected-soft`）。
 * 柔和底同样能一眼看出"这一个开着"，但不会把一组里的两枚拉出主次。
 */
.dock-btn.dock-on {
  color: var(--c-accent);
  background: color-mix(in srgb, var(--c-accent) 16%, transparent);
}

/*
 * 面板本体：**只靠 transform 进出**，不动画任何布局属性。
 *
 * `translateX(100%)` → `0` 全程走合成层：不触发布局、不触发重绘，
 * 正文区的排版一动不动（这正是把"挤压"改成"覆盖"的全部收益）。
 * `contain` 把重排/重绘范围锁在面板内，不外溢到正文。
 */
/*
 * 【M3 第 4 批 · 移动优先】`.panel` 的**基础态是底部抽屉**（最小屏的默认形态，
 * 4.4.2.5："移动端为底部抽屉"）；≥ 841px 的右侧停靠形态由下方断点**追加**。
 *
 * 原写法是基础态为右侧面板、`max-width:840px` 里改抽屉 —— 桌面优先的"小屏例外"。
 * 移动优先下抽屉是基准，桌面形态靠断点叠加，规则之间不存在"撤销"关系。
 *
 * 【性能】进出只动 `transform`（`translateY`）：纯合成层，不触发布局、不重绘。
 */
.panel {
  position: fixed;
  top: auto;
  left: 0;
  right: 0;
  bottom: 0;
  width: auto;
  /*
   * 【M3 第 4 批 · 响应式 · 第四轮】`72dvh` 而不是 `72vh`。
   *
   * 属性面板里有 5 个输入控件。移动端键盘弹出后可视高度可能只剩一半，而
   * `vh` 按**大视口**取值（不随键盘变化），于是 `max-height: 72vh` 的抽屉
   * 会一直顶到布局视口底部 —— 正好被键盘盖住，用户点输入框后**看不到自己
   * 在输入什么**。
   *
   * `dvh` 是动态视口单位，随键盘 / 地址栏实时变化。先写 vh 作旧浏览器回退
   * （不支持 dvh 的浏览器忽略第二条，仍是原行为）。
   *
   * **已知残留**：`position: fixed` + `bottom: 0` 的锚点是布局视口，个别浏览器
   * 键盘弹出时不缩放布局视口，抽屉整体上移不到可视区内。彻底修要监听
   * `visualViewport` 的 resize 并动态设 bottom —— 属 4.3.1 移动端形态适配
   * （**M3.9，第 6 批**），本批只做 CSS 层的缓解。
   */
  max-height: 72vh;
  max-height: 72dvh;
  display: flex;
  flex-direction: column;
  min-width: 0;
  background: var(--c-surface);
  border-left: none;
  border-top: 1px solid var(--c-border);
  border-radius: var(--radius-lg) var(--radius-lg) 0 0;
  box-shadow: var(--shadow-2);
  overflow: hidden;
  contain: layout paint;
  /*
   * 【第五十四轮】底部让出手势条：抽屉现在是移动端**唯一**的底部容器（`.ed-sheet`
   * 已并入），原先只有那块有这条内边距 —— 不收的话，iOS 上最后一排属性值会压在
   * 手势横条底下，点不到。
   */
  padding-bottom: env(safe-area-inset-bottom, 0px);
  transform: translateY(100%);
  /* 【第十轮】基础态也用令牌：原 `180ms ease` 是唯一一处没跟全站曲线同源的
     面板过渡。实际进出场由 `.sheet-enter-active / .sheet-leave-active` 覆写，
     这里只负责"没有 Transition 类时"的兜底，时长与曲线仍须一致。 */
  transition: transform var(--dur-base, 180ms) var(--ease-standard, ease);
}
/*
 * `will-change` **只在展开态开**：常驻会让浏览器为面板永久保留一个合成层，
 * 白占显存（面板大部分时间是不可见的）。只在即将动画时才提示浏览器提升，
 * 动画结束由浏览器自行回收。
 */
.panel-zone.zone-open .panel {
  will-change: transform;
}
.panel-pinned,
.panel-zone.zone-open .panel {
  transform: translateY(0);
}

/*
 * ── 【第七十八轮】面板进出场的**几何** ────────────────────────────────
 *
 * 时长与曲线来自 `styles/motion.css` 的 `.sheet-*`（跨组件共用）；这里只补
 * "从哪儿来、往哪儿去"，因为那由 `.panel` 的两种形态决定：
 *   · ≤840px 底部抽屉：从下方 100% 处升起（原生 sheet 的语汇）；
 *   · ≥841px 右侧停靠：只给 28px 的位移 + 淡入。**不是**整块 348px 滑入 ——
 *     正文在左，一大片面板横向扫过会持续抢视线，而停靠面板是"边看边改"的
 *     常驻物，行业（VS Code / Obsidian 右栏）用的都是"淡入 + 极小位移"。
 *     28px 而不是 16px：16px 在 320px 面板上只有 5%，读作"闪了一下"。
 *
 * 为什么选择器要带 `.panel-zone` 前缀：`.panel-zone.zone-open .panel` 已经写了
 * 终态 `translateY(0)`，与 `.panel.sheet-enter-from`（0,2,0）**同特异性**时会
 * 按源序决胜。带上前缀后（0,3,0）严格更高，不会因为"这条写在文件更前面"而失效。
 *
 * `transition` 也必须在本地重写一遍：`.panel` 自己的 `transition: transform
 * 180ms ease` 带 scoped 属性选择器（0,2,0），会盖住 motion.css 里只有单类的
 * `.sheet-enter-active`（0,1,0）—— 那样 opacity 根本不过渡，只有位移在动。
 *
 * 【第八十轮 · 修正】**起点 / 终点与减动效守卫不能写在这里**。
 * 下方 `@media (min-width: 841px)` 那块（`.panel { transform: translateX(100%) }` 与
 * `.panel-zone.zone-open .panel { transform: translateX(0) }`）在本文件**更靠后**，
 * 与 `.panel-zone .panel.sheet-enter-from` 同特异性、源序后手 ⇒ 进场那 28px 位移被
 * 清成 `translateX(0)`。实测进场 transform 首帧就是 `matrix(1,0,0,1,0,0)`，
 * 只剩纯淡入 —— 这正是"还是快入快出"的直接原因。三条规则统一挪到那个断点块之后。
 */
.panel.sheet-enter-active {
  transition:
    transform var(--dur-slow, 240ms) var(--ease-standard, ease),
    opacity var(--dur-slow, 240ms) var(--ease-standard, ease);
}
.panel.sheet-leave-active {
  transition:
    transform var(--dur-base, 180ms) var(--ease-exit, ease),
    opacity var(--dur-base, 180ms) var(--ease-exit, ease);
}

/*
 * 【第八十一轮】动画期间面板**不参与命中测试**。
 *
 * 面板贴的是可见区右缘，而停靠条就紧贴它右边（实测面板右缘 1404、按钮
 * 1404–1432，两者零间隙）—— 进场那 28px 位移会**扫过刚被悬停的那枚图标**。
 * 而 `transform` 是合成层动画、不触发布局，Chrome 的 `:hover` 只在真实输入
 * 事件时重算 ⇒ 图标"忘了"自己被悬停，面板落位后高亮再也不回来，直到指针
 * 动 1px。实测（`tmp/r83-probe-hover.mjs`）：那一刻 `elementFromPoint` 命中的
 * 确实是按钮、面板右缘也没遮住，但 `background` 仍是 `transparent`；挪 1px
 * 立刻恢复 —— 所以这不是"被盖住"，是**悬停状态过期**。acc-ui28 本轮因此
 * 由绿转红（它是真回归，不是误报）。
 *
 * 顺带修掉一个更实的坑：那 240ms 里点停靠条会落在移动中的面板上，而不是
 * 按钮（想"点一下固定"的用户会点空）。
 */
.panel.sheet-enter-active,
.panel.sheet-leave-active {
  pointer-events: none;
}

/*
 * ── 固定（点击）态：**仍然是覆盖式** ────────────────────────────────
 *
 * 【第九轮 · 性能】原来的 ≥1440px「挤压式」已删除。
 *
 * 挤压式把 `.panel-zone` 改成 `position: relative; flex: 0 0 348px`，正文区
 * 因此从 1576px 缩到 1228px —— 一次**整片重排**：CM6 重新测量行块、预览区
 * 重新折行。而宽屏恰恰是长文场景，最不该动行宽（用户实测反馈"面板一开就
 * 重排重绘"）。
 *
 * 行业口径（VS Code / Obsidian / Bear 的默认侧栏）也是**覆盖 + 平移**：
 * 面板进出只动 `transform`，代价是一个合成层，正文的排版一动不动。
 *
 * 面板贴的是**可见区**右缘：桌面端第三栏是一个比视口更宽的固定画布，
 * `.panel-zone` 的 `right: 0` 落在画布右缘（视口外），故由 AppShell 的
 * ≥1081 块统一加 `translateX(-rail-shift)` 把它拉回可见区右缘。
 * 少了那一条的后果就是用户报的"折叠两栏后信息面板被推出屏幕、再也不出现"。
 */

/*
 * 直接子节点（.pp / .ip）参与 flex 分配：容器被 max-height 夹住时它们随之收缩
 * （min-height: 0 允许缩到内容以下），各自的 overflow-y: auto 接管滚动。
 * 不这么做的话 .pp 的 height: 100% 在 auto 高度的父级上解析成 auto，
 * 长内容会顶破 max-height 后被 .panel 的 overflow: hidden 裁掉。
 */
.panel > * {
  flex: 1 1 auto;
  min-height: 0;
}
/* 4.13 + 【第十一轮】：减动效改由 `<html data-motion>` 驱动（设置页可覆盖系统）。
 * 位移是前庭不适的主要来源，必须关掉；淡入仍由 .sheet-enter-active 保留。 */
:root[data-motion='reduce'] .panel {
  transition: none;
}
/* 首屏兜底：JS 写入 data-motion 之前仍尊重系统偏好。 */
@media (prefers-reduced-motion: reduce) {
  :root:not([data-motion]) .panel {
    transition: none;
  }
}
/*
 * ≤ 840px（4.2 断点表的 Phone / Tablet Portrait）：面板改为**底部抽屉** ——
 * 4.4.2.5 形态行原文"移动端为底部抽屉"。
 *
 * 为什么不是把 320px 按比例缩小：390px 手机上右侧覆盖层会盖掉正文的 82%，
 * 只剩 70px 缝；底部抽屉是移动端的行业标准形态（iOS sheet / Android
 * bottom sheet 同款），也与侧边栏在窄屏的抽屉形态一致（4.4.4）。
 *
 * position: fixed 的包含块是视口：.body 只有 overflow: hidden、没有
 * transform，抽屉既不会被裁剪，也不会被 transform 祖先篡夺包含块
 * （≤1080px 时对话框被定位到屏幕外的那个坑，见三个 Teleport 浮层）。
 */
/*
 * 【M3 第 4 批 · 移动优先】≥ 841px：面板恢复为**右侧停靠区**内的右侧面板。
 *
 * 断点取 841 而不是 840：`min-width` 含下界，若写 `min-width:840` 会把 840px
 * 这一像素划进桌面档；原 `max-width:840` 则含 840。取 841 让两套写法在任意
 * 整数宽度上完全等价（前者含 840 ⟺ 后者从 841 起），4.2 表格不必改。
 */
@media (min-width: 841px) {
  /* 桌面端恢复停靠条与 28px 停靠区宽度（移动端已隐藏，见各自的基础态注释）。 */
  .panel-zone {
    width: var(--tap-min);
  }
  /*
   * 展开态宽度 = 停靠条 + 面板。
   * **必须放在本断点内**：它是 `.panel-zone` 的更高特异性覆写（0,2,0 > 0,1,0），
   * 若留在基础态（移动端）规则里，移动端打开抽屉也会把它撑成 348px。
   */
  .panel-zone.zone-open {
    /* 展开宽 = 面板 320 + 停靠条（`--tap-min`），不再把 348 写死。 */
    width: calc(320px + var(--tap-min));
  }
  .dock {
    display: flex;
  }

  .panel {
    position: relative;
    top: auto;
    left: auto;
    right: auto;
    bottom: auto;
    flex: 1 1 auto;
    /*
     * 【第四十八轮】给右上角的图标组让出 `--tap-min` 宽的通道。
     *
     * `.dock` 现在绝对定位在停靠区右上（面板开合时原地不动，见上方注释），
     * 若不在这里让位，面板会伸到它底下、盖住按钮。zone 展开宽 =
     * `calc(320px + var(--tap-min))`，减去这段 margin，面板本体仍是 320。
     */
    margin-right: var(--tap-min);
    max-height: none;
    border-left: 1px solid var(--c-border);
    border-top: none;
    border-radius: 0;
    transform: translateX(100%);
  }
  .panel-pinned,
  .panel-zone.zone-open .panel {
    transform: translateX(0);
  }
}

/*
 * ── 面板进出场的**起点 / 终点**（第八十轮 · 位置修正）──────────────────
 *
 * 这三条**必须留在上面那个断点块之后**，原因见前文"起点 / 终点不能写在这里"：
 * 上面块里的 `.panel-zone.zone-open .panel { transform: translateX(0) }` 与
 * `.panel-zone .panel.sheet-enter-from` 特异性相同（0,4,0，含 scoped 属性选择器），
 * 谁写在后面谁生效。放在前面 = 进场位移被静默清掉，退场却正常（因为退场时
 * `zone-open` 已随 `activePanel = null` 移除）—— 一种"半边生效"的错，最难发现。
 *
 * 位移从 16px 提到 **28px**：16px 在 320px 宽的面板上只有 5%，配 240ms 淡入
 * 读作"闪了一下"；28px 配 240ms 才有"被推出来"的空间感，又远不到整块 348px
 * 横扫（那会持续抢正文的视线）。
 */
.panel-zone .panel.sheet-enter-from,
.panel-zone .panel.sheet-leave-to {
  transform: translateY(100%);
  opacity: 0.4;
}
@media (min-width: 841px) {
  .panel-zone .panel.sheet-enter-from,
  .panel-zone .panel.sheet-leave-to {
    transform: translateX(28px);
    opacity: 0;
  }
}
/* 减动效守卫也必须在起点规则之后：它要把位移按下去。
 * 【第十一轮】改由 data-motion 驱动；1ms → 120ms 淡入（1ms 等于硬切，
 * 用户连续两轮反馈的「感觉不到任何动画」正有一半来自这里）。 */
:root[data-motion='reduce'] .panel.sheet-enter-active,
:root[data-motion='reduce'] .panel.sheet-leave-active {
  transition: opacity var(--dur-fast, 120ms) linear;
}
:root[data-motion='reduce'] .panel-zone .panel.sheet-enter-from,
:root[data-motion='reduce'] .panel-zone .panel.sheet-leave-to {
  transform: none;
}
@media (prefers-reduced-motion: reduce) {
  :root:not([data-motion]) .panel.sheet-enter-active,
  :root:not([data-motion]) .panel.sheet-leave-active {
    transition: opacity var(--dur-fast, 120ms) linear;
  }
  :root:not([data-motion]) .panel-zone .panel.sheet-enter-from,
  :root:not([data-motion]) .panel-zone .panel.sheet-leave-to {
    transform: none;
  }
}
/*
 * 正文编辑区：**无外框、无圆角、无独立卡片背景**（UI-1 的反向修正）。
 *
 * 【M3 第 4 批 · UI 修复】此前这里是一个"圆角 + 描边 + 独立白底 + 聚焦变色"
 * 的卡片，三层问题：
 *   ① **框中框**：正文已经在 800px 的内容列里居中，外面再套一圈圆角描边，
 *      视觉权重从内容转移到边框上，屏幕上是"一个白框里写着字"；
 *   ② **聚焦变色**：点击正文后整圈边框变强调色，等于把"正在编辑"这件事
 *      用一圈 800px 长的彩色描边喊出来 —— 而光标本身已经说明了这一点；
 *   ③ **贴着工具栏**：上下内边距都是 16px，与上方 40px 工具栏之间没有呼吸。
 *
 * 行业口径（Bear / Typora / Obsidian / Notion 一致）：**正文是视觉主体，
 * 圆角与阴影只留给明确的内容对象**（图片、代码块、引用、卡片），
 * 正文最外层不再重复这些装饰。故：
 *   · `border: 0` / `border-radius: 0` / `background: transparent`；
 *   · 与工具栏之间给 24px（"呼吸间距"，不是无意义的空白带）；
 *   · 左右保留 16px，与预览列的 32px 一起构成"窄容器小边距、宽容器大边距"。
 */
/*
 * 【M3 第 4 批 · 第十一轮 · 滚动容器回归】**CM6 必须自己滚**。
 *
 * 此前 `.cm-host` 是**自动高度**（CM6 默认行为），于是：
 *   · 编辑器把整篇文档一次性撑到 4000+ px，真正的滚动容器变成了外层的
 *     `.body-main`（`overflow: auto`）；
 *   · CM6 自己的 `.cm-scroller` 高度 == 内容高度，**永远不滚** ——
 *     实测 `ch == sh == 4150`；
 *   · 后果有三条，全是真 bug：
 *       ① 大纲实时高亮的监听挂在 `view.scrollDOM` 上，**一次都不触发**
 *          （实测编辑态滚到底，高亮下标恒为 -1）；
 *       ② 分屏同步滚动同理失效（`attachSync` 取的也是 `view.scrollDOM`）；
 *       ③ 分屏态下 `.split-pane` 是 `overflow: hidden`，撑高的编辑器**直接被裁掉**，
 *          超出首屏的正文滚不到也看不着。
 *   · 性能上更糟：CM6 的 viewport 是按"自己滚动容器的可见范围 + 1000px 余量"
 *     算的，容器不滚 ⇒ 可见范围 = 整篇 ⇒ **整篇全部渲染**。长文（几千行）下
 *     这是"每敲一个字都要重排整篇"的根源，也是用户实测的"滚动条颤抖 /
 *     整屏抖动"。
 *
 * 改法（也是 CM6 官方用法）：给 `.cm-host` 与 `.cm-editor` 定高，让
 * `.cm-scroller` 成为真正的滚动容器 —— 于是 CM6 只渲染可视区 + 余量，
 * 上面 ①②③ 一并消失。
 */
.cm-host {
  max-width: var(--content-max-width);
  margin: 0 auto;
  border: 0;
  border-radius: 0;
  /*
   * 纸面：与 `.body-main` 的画布色形成一层明度差（见 .body-main 注释）。
   * 栏宽 ≤ 800 时本盒铺满，色差不可见；> 800 时两侧留白就是"纸的边"。
   */
  background: var(--c-surface);
  overflow: hidden;
  height: 100%;
  /* 上 24px 是与工具栏的呼吸间距；左右 16px + 内容列 800px 的既有口径。 */
  padding: var(--sp-6) var(--sp-4) var(--sp-8);
}
/*
 * `:deep()` 不是可选的：`.cm-editor` / `.cm-scroller` 由 CM6 **在运行时创建**，
 * 拿不到本组件的 scoped 属性 —— 写成 `.cm-host .cm-editor` 会被编译成
 * `.cm-host .cm-editor[data-v-xxx]`，**一条都匹配不上**（与 4.14 记录的
 * "跨组件结构规则必须放非 scoped 块"是同一个坑）。
 */
.cm-host :deep(.cm-editor) {
  height: 100%;
}
/*
 * 【第十六轮 · 颤抖/滚不到底的第一处根治】**把 CM6 baseTheme 的三个属性
 * 提前钉死**，取值与 baseTheme 逐字相同（视觉零变化，只改生效时机）。
 *
 * 为什么必须钉：CM6 的 baseTheme 样式表**不是**随页面 CSS 一起到的 ——
 * 它是 EditorView 构造后首次 measure 时才 `mount` 到 `<head>`（CDP 实测：
 * 项目 CSS 在 t=45ms 就位，CM6 的 `<style>` 到 t=226ms 才插入）。在这约
 * 一帧的间隙里，编辑器 DOM 已按**继承来的 body 行高（--lh-body = 1.6）**
 * 与 body 字体排版；baseTheme 一挂载，三个属性同时跳到最终值：
 *   · line-height  1.6 → 1.4（`.cm-scroller`）
 *   · font-family  sans → monospace（`.cm-scroller`）
 *   · white-space  normal → break-spaces（`.cm-lineWrapping`）
 * 任一跳变都会让 HeightOracle 全表重估（`refresh` 的 `|ΔlineHeight| > 0.3`
 * 或 `mustRefreshForHeights` 发现采样行高与记录不符）—— 于是 warm-up 刚
 * 测好的全量高度被当场作废，退回"文档行数 × 默认行高"的估算，正是
 * scrollHeight 反复跳（thumb 颤抖）、总高边滚边长（滚不到底）的来源。
 *
 * 本项目规则的特异性高于 baseTheme（`.cm-host[data-v-x] .cm-scroller` 是
 * (0,3,0)，baseTheme 的 `.cm-scroller` 是 (0,1,0)），且项目 CSS 第一帧就
 * 在位 ⇒ 这三个属性从第一帧起就是终值，**跳变不会发生**，warm-up 的成果
 * 才留得住。
 *
 * 取值刻意与 baseTheme 同值而不是"设计上更想要的值"：本条的职责是消除
 * 时序抖动，不是改编辑器排版。【第六十一轮】起排版确实改成可配置了，
 * 故这里读 `--ed-*`（默认值仍是 sans / 1.7 / 16px），钉定的**时机**不变。
 */
.cm-host :deep(.cm-scroller) {
  overflow-y: auto;
  overflow-x: hidden;
  /* 滚动锚定会在 CM6 重测量时反向补偿 scrollTop，是"颤抖"的放大器。 */
  overflow-anchor: none;
  /*
   * 【第六十一轮】**改成读共用排版变量**（字体 / 字号 / 行距）。
   *
   * 上面那段"钉定值必须与 baseTheme 同值"的理由，本质是**消除首帧跳变**：
   * 三条排版属性必须在第一帧就已是终值，否则 HeightOracle 会作废刚测好的全量
   * 高度。这一点换不换值都成立 —— 项目 CSS 的特异性（(0,3,0)）高于 baseTheme
   * （(0,1,0)），且三个变量的默认值写在 `tokens.css` 里、随首屏一起到位，
   * 所以"从第一帧起就是终值"这条前提没有变。
   *
   * 真正变了的是取值来源：原来写死 monospace/1.4，于是设置里的字号根本调不动
   * 编辑区（连字号都没写，继承 body 的 16px），而右侧预览用的是 sans ——
   * 同一篇笔记在编辑与阅读两种模式下字形不同，"所见即所得"无从谈起。
   * 现在两侧同读 `--ed-*`，默认值（sans / 1.7 / 16px）也与阅读态一致。
   */
  font-family: var(--ed-font-family);
  font-size: var(--ed-font-size);
  line-height: var(--ed-line-height);
}
/*
 * 同上：`white-space` 三件套对应 baseTheme 的 `.cm-lineWrapping`。
 * 不钉的后果不只是"折行样式晚一帧"—— normal 下中文长行不换行，懒测量
 * 的"每行字符数"折算全错，是高度估算失真的最大单一来源。
 */
.cm-host :deep(.cm-content) {
  white-space: break-spaces;
  word-break: break-word;
  overflow-wrap: anywhere;
  /*
   * 【第三十轮 · 治"滚动条抖一下"】把子元素的瞬时溢出**挡在滚动区之外**。
   *
   * 实测根因（CDP 逐帧采样，1600 视口、562 行已暖机文档）：
   *   · 帧 N：nL=23、lineSum=717、gapSum=97847 ⇒ sum=98564、sh=98572（模型值）；
   *   · 帧 N+1：CM6 先把新渲染的 21 行插进来（nL=44、lineSum=1388，+671），
   *     **底部 BlockGap 垫片要到下一帧才收缩**（gapSum 仍是 97847）；
   *   · 于是这 1–2 帧内容比模型高出 671px（≈ 一屏），原生滚动条按新
   *     scrollHeight 重算拇指 ⇒ 拇指位置跳一下；下一帧垫片收缩后又跳回来。
   * `min-height`（pinContentHeight，第十七轮）只兜"偏小"方向，对"偏大"无效：
   * 子元素和超过 min-height 时盒子照涨。
   *
   * 修法：盒子高度钉死（见 pinContentHeight 新增的 max-height）+
   * 本条的 `overflow: clip` 阻止溢出向 `.cm-scroller` 传播。
   * 只在**高度模型是精确值**时才钉 max-height，所以不会裁到正文：
   * 模型不精确（超 warm-up 上限的长文）时不写 max-height，此处退化为
   * 普通可溢出盒子，行为与改前一致。
   */
  overflow: clip;
}

/*
 * 焦点反馈：**不再用边框变色，也不画 focus ring**。
 *
 * 为什么连 focus ring 一起去掉（4.13 的"焦点可见"仍是要求，此处换了承担者）：
 *   · CM6 的 `.cm-content` 是 `contenteditable`，而 Chrome 对文本输入类的
 *     `:focus-visible` 启发式是"**任何聚焦方式都匹配**"（与 `<input>` 同款，
 *     见 tokens.css 表单原语段的实测记录）。也就是说给正文加 focus ring，
 *     鼠标点击照样会出现 —— 那正是用户明确反对的"点击后外面一圈颜色"。
 *   · 故焦点指示交给**更贴切的两处**：CM6 自身的闪烁光标（它只在 `cm-focused`
 *     时显示，比一圈描边精确得多）+ 状态栏的保存状态。二者合起来已经完整
 *     回答了"我现在在编辑哪一篇、改动有没有保存"，不需要再画一圈 800px 的线。
 */
/*
 * 4.4.2.3：分屏时取消 720px 上限，按栏宽铺满。
 *
 * 【M3.3 第五轮修正】`margin: 0` 不能删：`.cm-host` 是 `.split-pane`
 * （flex column）的 item，基础规则里的 `margin: 0 auto` 是**交叉轴
 * auto margin** —— 它会把 item 的交叉尺寸变成 fit-content（内容宽）！
 * 实测短笔记下编辑卡片塌到 74px（长笔记才涨到栏宽 798px），正是用户报的
 * "编辑框随内容撑大"。分屏态要的是**撑满栏宽**，故必须把 auto margin
 * 清零，让 align-items:stretch 接管。
 */
/*
 * 铺满态（编辑模式点了宽度缩放按钮）：与预览的铺满态同一口径 ——
 * 摘掉 `--content-max-width` 上限，侧向内边距按 4.6 的**铺满档 32px**
 * （舒适档是每侧 16px，两档必须分清，否则切换宽度时正文左右跳动 16px）。
 */
.cm-host.wide {
  max-width: none;
  padding: var(--sp-6) var(--sp-8) var(--sp-8);
}
.cm-host.split-cm {
  max-width: none;
  margin: 0;
  /* 是 column flex 的 item：不给 min-height:0 会按内容最小高度撑开、不再滚动。 */
  min-height: 0;
  /*
   * 【M3 第 4 批 · UI 修复】分屏态同样**无框无圆角**，与单栏态同一口径。
   *
   * 左右内边距改为 32px：分屏时每栏更窄，两栏之间只有 4px 的分隔条，
   * 若沿用 16px，两栏文字会隔着 4px 的线贴在一起（用户报的"两侧都贴边"）。
   */
  padding: var(--sp-6) var(--sp-8) var(--sp-8);
}
.split {
  display: flex;
  height: 100%;
  min-height: 0;
}
.split-pane {
  display: flex;
  flex-direction: column;
  min-width: 0;
  flex-grow: 0;
  flex-shrink: 1;
  overflow: hidden;
}
/*
 * 预览栏：宽度由模板里的 flexGrow / flexBasis 内联样式按分隔条比例驱动，
 * 这里**不再写 flex 简写** —— `flex: 1 1 auto` 的内容基准会被长段落绑架，
 * 把编辑栏挤到 272px（见模板注释，第三轮问题 2）。
 *
 * 水平内边距也一并取消（原 `padding: 0 16px`）：改由 NotePreview 的
 * .np-body 统一提供 32px。两处叠加会把正文挤成 48px 边距；而原来那 16px
 * 也被用户判为"预览那一侧右侧直接贴边，缺内边距"（第三轮问题 2）。
 */
.split-preview {
  padding: 0;
}
.split-divider {
  flex: 0 0 4px;
  cursor: col-resize;
  background: var(--c-border);
}
.split-divider:hover {
  background: var(--c-accent);
}
.ph {
  padding: 24px;
  color: var(--c-muted);
}
.err {
  color: var(--c-danger);
}
/* ── 【第五十二轮】移动端状态行（< 840px 才出现） ───────────────────────
 *
 * 24px：比正文行高（约 27px）矮，不与内容争视觉重量；比状态栏（28px）矮 4px，
 * 因为它是"副标题"而不是"栏"。断点与 `.ed-bottom` / `.statusbar` 同一档
 * （840），一条线上只换一次形态。
 *
 * 三个子项用 `gap` 分列并允许收缩：360px 视口下"预览 · 只读 + 已保存 + 1234 字"
 * 约 180px，宽裕；标题栏里的 `.ro` 之所以要收，是因为它和标题抢同一行的
 * flex 空间，而这一行是**独占的一整行**，不存在这个冲突。
 */
.ed-meta {
  flex: 0 0 auto;
  display: flex;
  align-items: center;
  gap: 8px;
  height: 24px;
  padding: 0 12px;
  border-bottom: 1px solid var(--c-border);
  background: var(--c-surface);
  font-size: var(--fs-12);
  color: var(--c-muted);
  white-space: nowrap;
  overflow: hidden;
}
.edm-tag {
  flex: 0 0 auto;
  padding: 0 6px;
  border-radius: var(--radius-xs);
  background: color-mix(in srgb, var(--c-text) 6%, transparent);
  font-weight: 500;
}
/*
 * 只读 / 预览用 warning 色：它与 `.ro`（桌面标题栏那个居中 chip）同一语义、
 * 同一配色 —— 同一个状态在两档界面上不该是两种颜色。
 */
.edm-tag.edm-ro {
  color: var(--c-warning);
  background: color-mix(in srgb, var(--c-warning) 12%, transparent);
}
/*
 * 保存态的配色与桌面状态栏同一口径（saving / dirty / deferred / error）。
 *
 * ── 【第五十四轮 · 推翻第五十二轮的"不淡出"】────────────────────────────
 *
 * 第五十二轮这里写的是"已保存**不淡出**：移动端这一行是用户唯一的保存反馈，
 * 淡出等于消失"。用户实测后否掉："已保存一直显示，没有像桌面端那样，保存过后
 * 通过一个定时的时间将状态自动消失，这个请按照行业标准调整，可以和桌面端一样。"
 *
 * 上一轮那条判断错在**把"有反馈"与"常驻"混成一件事**：
 *   · 保存反馈的价值在**变化的那几秒**（Apple Notes 的 "Saved"、Notion 的
 *     "Saved"、Bear 的 "已保存" 都是浮现 1.5–2s 后淡出）；
 *   · 常驻的"已保存"反而是**噪声**：一行永远不变的字，用户很快学会忽略它，
 *     真正需要看见的"正在保存 / 未保存 / 无法保存"就被同一个位置的惯性吃掉。
 *   · 而"唯一的反馈"这个前提本身已经不成立：失败态有 toast + 4.12 的连接状态条
 *     + 状态栏的备份出口，`dirty` 也仍会立刻显示。
 *
 * 做法与桌面 `.st.dim` 完全同一份真源（`stDim` = synced 且 2s 淡出窗口已过），
 * 只留 `opacity` 不留 `display` —— 文字仍在 DOM 里，`aria-live` 的播报不受影响，
 * 且占位不变（`display: none` 会让右侧字数**横向跳一下**）。
 */
.edm-save {
  flex: 0 1 auto;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  /* 【第十四轮】旧写法 `opacity 240ms var(--transition, ease)`：`--transition`
     存在时展开成 `240ms 200ms`（200ms 被解析成 delay，淡出晚 200ms 才开始），
     不存在时 fallback 的 `ease` 又落在时长位。时长/缓动各用各的令牌。 */
  transition: opacity var(--dur-slow, 240ms) var(--ease-standard, ease);
}
.edm-save.is-dim {
  opacity: 0;
}
/* 4.6：尊重"减少动效" —— 淡出走瞬时切换。
 *
 * 【第十二轮】媒体块保留（P216 钉着它），但里面补一条 full 覆盖：
 * 块的条件是**系统**偏好，而用户可以在设置里选「完整动画」把系统偏好覆盖掉。
 * 不补这条时，"系统 reduce + 用户选完整动画"下「已保存」仍然硬切 ——
 * 用户报的"改了还是看不到动画"里就有这一份。 */
@media (prefers-reduced-motion: reduce) {
  .edm-save {
    transition: none;
  }
  :root[data-motion='full'] .edm-save {
    transition: opacity var(--dur-slow, 240ms) var(--ease-standard, ease);
  }
}
.edm-save.is-saving {
  color: var(--c-text);
}
.edm-save.is-dirty,
.edm-save.is-deferred {
  color: var(--c-warning);
  font-weight: 600;
}
.edm-save.is-error,
.edm-save.is-conflict {
  color: var(--c-danger);
  font-weight: 600;
}
.edm-stat {
  flex: 0 0 auto;
  margin-left: auto;
  font-variant-numeric: tabular-nums;
}
@media (min-width: 840px) {
  .ed-meta {
    display: none;
  }
}

/*
 * ── 沉浸态（`immersive`）──────────────────────────────────────────────
 *
 * 三件事一起做，缺一件就"藏了但没全屏"：
 *   ① 藏掉标题栏 / 状态行（桌面状态栏在移动端本就隐藏）；
 *   ② 正文容器占满剩余高度 —— `.editor` 是 `flex-direction: column`，上面几块
 *      都是 `flex: 0 0 auto`，`display: none` 后正文自然吃掉全部高度；
 *   ③ `App.vue` 那条 `padding-bottom` 已按需（笔记页不出底栏）归零，
 *      所以屏幕底部不会留空白带。
 *
 * 【第五十三轮 · 两种沉浸的区别】：
 *   · **预览沉浸（`.editor-immersive-read`）**= 阅读器的全屏阅读，
 *     `.ed-bottom-wrap` 一起收（它上面的按钮此刻全无意义）；
 *   · **编辑沉浸**= 专注写作，**保留 `.ed-bottom-wrap`** —— 手机上没有键盘
 *     附件栏，收掉格式条就等于"能进不能干"（想加粗时没有任何入口）。
 *     它只让正文多出 76px（标题栏 52 + 状态行 24）。
 *
 * 退出：右上角常驻的 `.ed-exit`、`Esc`、切模式或换笔记。**正文点击不再退出**
 * —— 触屏上"滚动"的第一步就是 `pointerdown`，点一下就退出等于"一滑就退出"。
 */
.editor-immersive {
  /* `.ed-exit` 的包含块（见模板注释：不能用 fixed，`.shell-main` 上有 transform）。 */
  position: relative;
}
.editor-immersive .titlebar,
.editor-immersive .ed-meta,
.editor-immersive .statusbar,
.editor-immersive .ro-bar,
.editor-immersive .draft-bar,
.editor-immersive .upbar {
  display: none;
}
/* 阅读沉浸才收底栏；专注写作留着（见上面两条口径）。 */
.editor-immersive-read .ed-bottom-wrap {
  display: none;
}

/*
 * 沉浸态的悬浮退出钮。
 *
 * 尺寸只到 32px 图标 + 文字：它是**状态出口**，不是工具栏按钮，做大反而会
 * 侵占正文。`backdrop-filter` 在这里是划算的（36px 高、80px 宽的小面积），
 * 它让按钮压在任何底色上都能读清 —— 这与"给全屏遮罩加模糊"是两件性质
 * 完全不同的事（后者每帧重采样整屏，前者只重采样自己那一小块）。
 */
.ed-exit {
  position: absolute;
  top: calc(8px + env(safe-area-inset-top, 0px));
  right: 8px;
  z-index: var(--z-sticky, 10);
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 32px;
  padding: 0 10px 0 8px;
  border: 1px solid var(--c-border);
  border-radius: 999px;
  background: color-mix(in srgb, var(--c-surface) 84%, transparent);
  -webkit-backdrop-filter: blur(8px) saturate(1.4);
  backdrop-filter: blur(8px) saturate(1.4);
  color: var(--c-text);
  font-size: var(--fs-12);
  box-shadow: 0 1px 6px rgb(0 0 0 / 10%);
  cursor: pointer;
  /* 常态略透：不挡住正文太狠；hover/聚焦回到不透明（桌面用）。 */
  opacity: 0.92;
  transition: opacity var(--transition);
}
.ed-exit:hover,
.ed-exit:focus-visible {
  opacity: 1;
}
.ed-exit-txt {
  line-height: 1;
}

.statusbar {
  height: 28px;
  /*
   * 【M3 第 6 批 · 4.3.3】状态栏在**移动端省略**（4.3.3 表格：字数改在"更多"
   * 抽屉里看，保存失败走 Toast / 全局连接状态条）。
   *
   * 与顶部工具栏同一口径，用移动优先的 `min-width` 写：基础态 `none`，
   * ≥ 840px 才 `flex`。
   */
  display: none;
  align-items: center;
  /*
   * 【第十三轮】`space-between` → **`flex-start`**。
   *
   * `.st-right`（版本号 / 备份按钮）已改为绝对定位、**脱离 flex 流**，于是
   * `space-between` 只剩两个流内项：左端「字符 · 词」、右端「已保存」——
   * 右端就是**盒子右缘**，比可见区右缘多出 `--rail-shift`，直接被推出屏幕。
   * 用户实测的"底下的未保存、已保存文字也是，偏了"即此。
   *
   * 改 `flex-start` 后两项**相邻排布**，位置由内容决定，与折叠状态无关。
   * （VS Code 状态栏同样是"左组连续 + 右组绝对定位"的形态。）
   */
  justify-content: flex-start;
  /* `.st-right` 在桌面档是绝对定位（见 AppShell），这里先立好包含块。 */
  position: relative;
  /*
   * 【响应式修正】状态栏是固定高度的一行（`height: 28px`），窄容器下内容只能
   * 横向溢出 —— 而它下面没有滚动容器，溢出的部分直接被外壳裁掉。
   * `min-width: 0` 让文字段可以被压缩（否则 `min-width: auto` 会把整行撑破），
   * `gap` 保证三段即使挤在一起也有间隔。
   */
  min-width: 0;
  gap: var(--sp-2);
  border-top: 1px solid var(--c-border);
  padding: 0 12px;
  font-size: var(--fs-12);
  color: var(--c-muted);
  overflow: hidden;
  white-space: nowrap;
}
@media (min-width: 840px) {
  .statusbar {
    display: flex;
  }
}
.st-right {
  display: inline-flex;
  align-items: center;
  gap: 8px;
}
.sb-btn {
  border: 1px solid var(--c-danger);
  background: transparent;
  color: var(--c-danger);
  border-radius: var(--radius-xs);
  padding: 1px 8px;
  cursor: pointer;
  font-size: var(--fs-12);
}
.draft-bar {
  display: flex;
  align-items: center;
  gap: 12px;
  /* 同 .ro-bar：窄容器下允许换行，别把按钮挤出屏幕（响应式修正）。 */
  flex-wrap: wrap;
  min-width: 0;
  padding: 8px 12px;
  background: var(--c-warning);
  /*
   * 【第三十六轮】`#1a1a1a` → `--c-on-warning`。
   * paper 的 warning 是**深橙** #9e5409，近黑字只有约 3.1:1（不到 AA）；
   * 深色主题的 warning 是亮黄，才需要深字。写死一个值不可能同时满足两族主题。
   */
  color: var(--c-on-warning);
  font-size: var(--fs-14);
}
.dbtn {
  border: 1px solid currentColor;
  background: transparent;
  color: inherit;
  border-radius: var(--radius-xs);
  padding: 2px 10px;
  cursor: pointer;
  font-size: var(--fs-12);
}
.dbtn.primary {
  /* 反色按钮：底色 = 警告底色之上的前景色，文字回到警告色本身。 */
  background: var(--c-on-warning);
  color: var(--c-warning);
}
/*
 * 【第十三轮】保存状态（已保存 / 正在保存 / 未保存）**居中于可见区**。
 *
 * 与标题栏的「预览中（只读）」同一套做法（理由见 `.ro` 处的注释，此处不重复）：
 * 脱离 flex 流 + `left: 50%` + `translateX(-50%)`，桌面档由 AppShell 追加
 * `-rail/2` 补偿。
 *
 * 状态栏因此是标准的三段式（VS Code / Obsidian 同一形态）：
 *   左段「N 字符 · N 词」流内居左 —— 盒子左缘就是可见区左缘，天然正确；
 *   中段「已保存」**绝对定位居中**，只走 transform；
 *   右段「版本号 / 备份出口」绝对定位贴右，补偿 `-rail`（见 AppShell）。
 * 三段互不挤占，折叠时中 / 右两段与盒子同一条合成层动画，零重排。
 *
 * 【注意】`.st` 有 `v-if="!readOnly"`：只读态下它不渲染，中段为空即可，
 * 不需要额外的占位元素（绝对定位元素本来就不占位）。
 */
.st {
  position: absolute;
  left: 50%;
  top: 0;
  bottom: 0;
  display: flex;
  align-items: center;
  transform: translateX(-50%);
  white-space: nowrap;
  transition: opacity 0.5s ease;
}
.st.dim {
  opacity: 0;
}
.st.clickable {
  cursor: pointer;
  text-decoration: underline;
}
.st.dirty {
  color: var(--c-warning);
}
.st.deferred {
  color: var(--c-warning);
}
.st.conflict,
.st.error {
  color: var(--c-danger);
}
</style>
