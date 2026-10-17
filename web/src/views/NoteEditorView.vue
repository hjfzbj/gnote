<script setup lang="ts">
// 4.4.2 编辑器区域结构：标题栏 / 工具栏 / 正文 / 状态栏 四段固定结构。
// 缺任何一段都会导致某项能力无处安放。
//
// 保存状态机的六种取值（4.4.2.4）+ 5.17 的离线保护。
import {
  computed,
  nextTick,
  onBeforeUnmount,
  onDeactivated,
  onMounted,
  ref,
  watch,
} from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { Compartment, EditorState } from '@codemirror/state'
import { EditorView, keymap } from '@codemirror/view'
import { history, historyKeymap, defaultKeymap } from '@codemirror/commands'
import { markdown } from '@codemirror/lang-markdown'
import { api, ApiRequestError, classifyFetchError } from '../api/client'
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
import { runCommand, type CommandName } from '../editor/commands'
import { toggleTaskLine } from '../editor/taskline'
import ConflictDialog from '../components/ConflictDialog.vue'
import ConfirmDialog from '../components/ConfirmDialog.vue'
import NotePreview from '../components/NotePreview.vue'
import PropertyPanel from '../components/PropertyPanel.vue'
import InfoPanel from '../components/InfoPanel.vue'
import PickerDialog from '../components/PickerDialog.vue'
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
// 5.6：锚点滚动与预览区内部锚点链接**共用**这一个实现。
import { scrollToAnchor } from '../markdown/anchor'
import { buildOutline } from '../editor/outline'
import { htmlToMarkdown, markupFor, PLACEHOLDER, remoteImages, uploadFile } from '../composables/useImageUpload'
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
  PanelLeft,
  X,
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
const mode = ref<Mode>('preview')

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
 */
const PREVIEW_COMFORT_PX = 800

/** 用户显式选择：true = 全屏铺满；false（默认）= 舒适宽度窄栏。 */
const previewWide = ref(false)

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
const loading = ref(true)
const loadErr = ref('')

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
 * 5.8.3：字符数按**码点**计算（不用 `.length`，它按 UTF-16 code unit，一个
 * emoji 会被算成 2）。
 *
 * 这里用 `codePointAt` 步进而不是 `[...s].length`：后者会先建一个长度等于字数
 * 的临时数组，长文每次统计多一次 O(n) 分配（见下方 scheduleStats 的防抖说明）。
 */
function charCount(s: string): number {
  let n = 0
  for (let i = 0; i < s.length; ) {
    i += (s.codePointAt(i) ?? 0) > 0xffff ? 2 : 1
    n++
  }
  return n
}

/** 词数：`match` 返回全部匹配同样会建中间数组，改用 exec 循环计数。 */
function wordCount(s: string): number {
  const re = /[\p{L}\p{N}]+/gu
  let n = 0
  while (re.exec(s) !== null) n++
  return n
}

/**
 * 4.4.2.4：字符数 · 词数（**200 ms 防抖**，与预览渲染同一拍）。
 *
 * 【第七轮】原实现是 `computed(() => charCount(currentText()))`。`currentText()`
 * 读的是**非响应式**的 `view` / `docText`，这个 computed 实际只依赖 `note.value`
 * —— Vue 于是把它永久缓存住：编辑正文时状态栏的计数**纹丝不动**（只有替换
 * note 对象的少数几条路径会刷新它）。5.8.3 的口径是对的，问题出在响应式上。
 *
 * 改成 ref + 防抖后副作用还有两个：① 计数真的会跟着输入走；② O(n) 的统计从
 * "每击键一次"降为"每 200 ms 一次"。
 */
const stats = ref({ chars: 0, words: 0 })
let statsTimer: number | null = null

/**
 * 信息面板（大纲 / 导图）要读正文。
 *
 * **必须是 ref**：模板里直接写 `:content="currentText()"` 读的是非响应式的
 * `view` / `docText`，Vue 建立不起依赖 —— 表现为"打开信息面板，输入一大段，
 * 大纲纹丝不动"。与状态栏计数同一个坑（4.4.2.4 那条），故挂在**同一个 200 ms
 * 防抖**上，不额外增加每击键一次的开销。
 */
const panelContent = ref('')

function scheduleStats(): void {
  if (statsTimer !== null) return
  statsTimer = window.setTimeout(() => {
    statsTimer = null
    const t = currentText()
    stats.value = { chars: charCount(t), words: wordCount(t) }
    /*
     * 【M3 第 4 批 · 性能 · 第二轮】`panelContent` **只在信息面板可见时才更新**。
     *
     * 它是 InfoPanel 里 `buildOutline(content)` 的输入 —— 那是全文逐行扫描 +
     * 每行一次正则，O(n)。面板不可见时写它，等于让每个用户每 200 ms 为
     * "可能打开大纲"付一次全文解析的代价，而这次解析的结果根本没人看。
     *
     * 状态栏的字符 / 词数**不受此限**（它常驻可见，必须更新）。
     */
    if (outlineVisible.value) panelContent.value = t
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
  if (view) {
    view.dispatch({ changes: { from: 0, to: view.state.doc.length, insert: text } })
  } else {
    docText = text
  }
  contentRef.value = text
  scheduleStats()
}

async function load(): Promise<void> {
  loading.value = true
  loadErr.value = ''
  try {
    const n = await api.get<NoteDTO>(`/api/notes/${uid.value}`)
    note.value = n
    title.value = n.title
    baseVersion.value = n.version
    baseContent.value = n.content
    baseTitle.value = n.title
    docText = n.content
    contentRef.value = n.content
    isPinned.value = !!n.isPinned
    isFavorite.value = !!n.isFavorite
    // 属性面板的本地真源：之后所有 metadata 变更都在这个对象上做增量。
    metadataObj.value = normalizeMetadata(n.metadata)
    if (view) {
      view.dispatch({ changes: { from: 0, to: view.state.doc.length, insert: n.content } })
    }
    /*
     * 【第九轮】换篇后必须把正文同步给信息面板。
     *
     * `panelContent` 只在面板可见时更新，且上面的 watch 只在"可见性变化"时
     * 补一次 —— 于是"面板开着 → 点另一篇"时，大纲仍是**上一篇**的标题
     * （上一篇没有标题时就是"这篇笔记还没有标题"，看起来像大纲坏了）。
     */
    if (outlineVisible.value) panelContent.value = n.content
    scheduleStats()
    checkDraft()
    // 从搜索面板跳转进来的关键词高亮（一次性，取走即清空）。
    applySearchNav()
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
    // 5.13 / 5.17.3：**草稿存在但 GET 404 = 离线新建、尚未创建成功**。
    // 原实现在此直接结束，离线新建的内容永远找不回来（草稿躺在 localStorage
    // 里却没有入口）—— 违反 5.17.0 原则 3「绝不静默丢弃」。
    checkOrphanDraft()
  } finally {
    loading.value = false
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

/** 最近一次**提交给服务端**的内容（用于推进本地基准）。 */
let lastSubmitted: { content: string; title: string } | null = null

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
  // 已确认落库：清掉脏标记，避免卸载/切模式时又发一次重复 PUT。
  if (currentText() === lastSubmitted.content && title.value === lastSubmitted.title) {
    dirty.value = false
  }
}

/**
 * @param manual true = 用户显式触发（保存按钮 / Ctrl+S）。
 *
 * 4.4.2.1：自动保存遇 409 **不弹窗**，只置 conflict 态等用户点击状态栏；
 * 手动保存遇 409 才立即弹 3.1 的冲突弹窗。
 */
async function doSave(manual: boolean): Promise<void> {
  if (readOnly.value || !note.value) return
  lastSubmitted = { content: currentText(), title: title.value }
  await save.save(
    {
      uid: uid.value,
      title: title.value,
      content: currentText(),
      // 4.4.2.5：图标 / 封面 / 别名 / 自定义属性都在 metadata 里，走**同一条**
      // PUT + 乐观锁（触发版本历史与 FTS 重建）。标签与文件夹另走各自的端点，
      // 不在这里（它们不带 version）。
      metadata: metadataObj.value,
      baseVersion: baseVersion.value,
      baseContent: baseContent.value,
      baseTitle: baseTitle.value,
      isNew: false,
    },
    { manual },
  )
  const it = outbox.get(uid.value)
  if (!it) {
    // 出队即成功：推进本地基准。
    //
    // version 必须取**服务端响应**确认过的值。原实现用
    // 「note.version + 1」猜测，而 note.version 是加载时的快照、从未被服务端
    // 响应更新过：第二次保存时服务端已是 v3、客户端仍按 v2 提交 → 必然 409 →
    // 用户独自编辑却反复被弹冲突窗。这正是「动不动跳冲突」的根因。
    adoptBaseline()
    dirty.value = false
    // 队列里可能还有**别的**笔记待落库，此时不能宣告"已保存"。
    if (outbox.size() === 0) setState('synced')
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

function checkDraft(): void {
  if (!note.value || readOnly.value) return
  const d = outbox.scanDrafts().find((x) => x.uid === uid.value)
  if (!d) return
  if (d.content === note.value.content) {
    // 内容一致说明上次已成功落库，草稿是残留，清掉。
    outbox.purgeDraft(uid.value)
    return
  }
  draftPrompt.value = {
    content: d.content,
    title: d.title,
    baseVersion: d.baseVersion,
    isNew: false,
  }
}

/** 22 字符 base64url（16 字节随机），与 1.3 / 5.17.3 的 uid 规格一致。 */
function generateUid(): string {
  const b = new Uint8Array(16)
  crypto.getRandomValues(b)
  let s = ''
  for (const x of b) s += String.fromCharCode(x)
  return btoa(s).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '')
}

/** 离线新建草稿的落地：POST 携带原 uid（5.17.3），而非对不存在的 uid 发 PUT。 */
async function createFromDraft(): Promise<void> {
  const body = { uid: uid.value, title: title.value, content: currentText() }
  try {
    const n = await api.post<NoteDTO>('/api/notes', body)
    note.value = n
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
 * GET 404 且本地有草稿 —— 离线新建的恢复入口（5.13 / 5.17.3）。
 * 先把草稿内容装进编辑器，让用户看到自己的东西，再问要不要创建。
 */
function checkOrphanDraft(): void {
  const d = outbox.scanDrafts().find((x) => x.uid === uid.value)
  if (!d) return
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
  lastSubmitted = { content: d.content, title: title.value }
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
  lastSubmitted = { content: p.serverContent, title: p.serverTitle }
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
  // 先摘监听再销毁：scrollDOM 随实例一起销毁，留着监听只是挂着已失效的节点。
  detachOutlineTracking()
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
function deferredUploadToast(): string {
  const n = status.value.attempt
  return n > 0
    ? `当前离线，图片无法上传（第 ${n} 次重试），请恢复网络后再插入`
    : '当前离线，图片无法上传，请恢复网络后再插入'
}

/** 5.10.2：单图 > 5 MB 时提示（但**不阻止**上传）。 */
const BIG_IMAGE_BYTES = 5 * 1024 * 1024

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
    view.dispatch({ changes: { from: insertAt, insert: `${PLACEHOLDER}\n` } })
    const from = insertAt
    const to = from + PLACEHOLDER.length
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
      if (end > from) view.dispatch({ changes: { from, to: end, insert: '' } })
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

function buildEditor(): void {
  if (view || !host.value) return
  view = new EditorView({
    parent: host.value,
    state: EditorState.create({
      doc: docText || (note.value?.content ?? ''),
      extensions: [
        history(),
        keymap.of([
          ...defaultKeymap,
          ...historyKeymap,
          // 5.13.1：`Ctrl+F` 查找、`Ctrl+H` 替换。
          // 【CM6 6.x 无独立替换面板】`SearchPanel` 在**非只读**状态下始终渲染替换行
          // （replace 输入框 + replace / replace all 两个按钮），`openSearchPanel`
          // 打开的就是这一个面板 —— 两个快捷键的差别只在**焦点落在哪个输入框**。
          { key: 'Mod-f', run: (v) => { openSearchPanel(v); return true } },
          { key: 'Mod-h', run: (v) => { openSearchPanel(v); focusReplaceField(v); return true } },
          // 5.13.1：`focusMode` = `Alt+Z`（`F11` 是浏览器保留键，不可用）。
          { key: 'Alt-z', run: () => { toggleFocusMode(); return true } },
          // 5.13.2：打字机模式。`Alt+Shift+Z` —— 5.13.1 原表未列该动作的键位
          // （表中只有 `focusMode`），故在 5.13.1 补一行，使 4.7 的 C 判据
          // "键位表与 5.13 逐条一致"仍然成立。设置页的图形化开关随 M3.10（4.9）
          // 落地时调用同一个 `toggleTypewriter`。
          { key: 'Alt-Shift-z', run: () => { toggleTypewriter(); return true } },
        ]),
        /*
         * 5.4「跳转后关键词高亮」依赖它：`setSearchQuery` 是 `search()` 扩展
         * 里的 StateEffect，没有这个扩展就没人处理它 —— 从搜索结果跳进来
         * 会静默不高亮。它**不开面板**（`searchPanelOpen` 默认 false），
         * 只是把搜索状态挂上，代价可忽略。
         */
        cmSearch(),
        markdown(),
        // 5.13：语法自动补全（`@` 提及 / `[` 链接 / 行首 `/` 斜杠命令）。
        autocompletion({ override: completionSources() }),
        // 5.13.2：打字机模式。用 Compartment 装载 —— 关闭时**完全卸载**
        // 该扩展（reconfigure 见下方 watch），而不是留一个空跑的监听器。
        typewriterCompartment.of(
          typewriterOn.value ? typewriterMode(typewriterEnabled) : [],
        ),
        EditorView.editable.of(!readOnly.value),
        EditorView.lineWrapping,
        // 形参显式标注：沙箱与部分环境拿不到 @codemirror/view 的类型声明，
        // 隐式 any 在 strict 下会直接编译失败（TS7006）。
        EditorView.updateListener.of(
          (u: { docChanged: boolean; state: EditorState; view: EditorView }) => {
            if (u.docChanged) scheduleSave()
            // 5.13 快捷操作菜单：选区位置随选区变化刷新。
            syncSelectionRect()
          },
        ),
        // 失焦即保存：只有 Ctrl+S 与 1.5 s 防抖时，用户点向别处（或直接关页面）
        // 那一刻的改动会丢。返回 false 表示不拦截事件。
        EditorView.domEventHandlers({
          blur: () => {
            if (dirty.value && !readOnly.value) void doSave(false)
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
}

/**
 * 选区矩形：有选区时浮层才有落点。
 *
 * 用 `coordsAtPos(to)` 取**选区末尾**而不是行首 —— 选区跨行时行首坐标在屏幕外，
 * 浮层会被定位到看不见的地方。
 */
function syncSelectionRect(): void {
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
  if (key === lastSelKey) return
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

watch(typewriterOn, (on) => {
  if (!view) return
  view.dispatch({
    effects: typewriterCompartment.reconfigure(
      on ? typewriterMode(typewriterEnabled) : [],
    ),
  })
})

// ── 4.4.2.2 工具栏 ────────────────────────────────────────────────────
//
// 桌面端常驻 12 个（4.4.2.2 原文顺序），图片与表格进"更多"下拉。
// 按钮**只复用命令**，不新增渲染逻辑。

interface CmdButton {
  kind: 'cmd'
  name: CommandName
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

/** 4.4.2.2：进"更多"下拉的两项（使用频率显著低于前 12 个）。 */
const MORE_BUTTONS: CmdButton[] = [
  { kind: 'cmd', name: 'image', label: '图片', icon: ImageIcon },
  { kind: 'cmd', name: 'table', label: '表格', icon: TableIcon },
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

const editing = computed(() => mode.value === 'edit' || mode.value === 'split')
const toolbarDisabled = computed(() => readOnly.value || mode.value === 'preview')

function onTool(name: CommandName): void {
  openMenu.value = 'none'
  if (!view) return
  runCommand(view, name)
  syncPreview()
  scheduleStats()
  dirty.value = true
  markDirty()
  if (!autoPaused) armTimer()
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
const mainEl = ref<HTMLElement | null>(null)
const contentWidth = ref(0)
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
  () => contentWidth.value > 0 && contentWidth.value < TOOLBAR_COMPACT_PX,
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
  () => contentWidth.value > 0 && contentWidth.value < TOOLBAR_PHONE_PX,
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
 *   · **容器 ≤ 舒适宽度**：窄栏没有意义，自动全屏（见 PREVIEW_COMFORT_PX）。
 *
 * 最后一条按容器实测宽度判定（理由见 `contentWidth` 处）。
 */
const previewNarrow = computed(() => {
  if (mode.value === 'split') return false
  if (previewWide.value) return false
  return contentWidth.value > PREVIEW_COMFORT_PX
})

/** 窄栏当前是否"有意义"：容器必须宽于舒适宽度，否则窄栏 = 铺满。 */
const narrowAvailable = computed(() => contentWidth.value > PREVIEW_COMFORT_PX)

/** 全屏态是否生效（仅预览态可见效，供按钮高亮）。 */
const previewFullOn = computed(() => mode.value === 'preview' && !previewNarrow.value)

/** 切换按钮的说明文案：不可用时说清为什么，而不是一个灰按钮。 */
const widthToggleTitle = computed(() => {
  if (mode.value === 'split') return '双栏模式下预览按栏宽铺满，无需切换'
  if (mode.value === 'edit') return '仅预览模式可切换阅读宽度'
  if (!narrowAvailable.value) {
    return `当前可阅读宽度 ${Math.round(contentWidth.value)}px，未超过舒适宽度 ${PREVIEW_COMFORT_PX}px，已是铺满显示`
  }
  return previewNarrow.value ? '切换为全屏预览' : '切换为舒适宽度预览'
})

/** 4.4.2.3：分屏只在 ≥ 1440px 可用。 */
const splitAvailable = computed(() => viewportWidth.value >= SPLIT_MIN_VIEWPORT_PX)

/*
 * 【M3 第 4 批 · 响应式 · 第五轮】**列表列是否已同屏可见**。
 *
 * 4.2 / 4.4.4：双栏自 **600px** 起（Tablet Portrait），三栏自 1081px 起。
 * 只要列表那一列在屏幕上，"返回"就是多余的 —— 用户看得见列表，点一下就回去了。
 *
 * 判定必须用**视口宽度**而不是 `contentWidth`（容器宽度）：列表列是否显示由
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
  const w = bodyEl.value?.clientWidth ?? 0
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
  if (mode.value === 'split' && !splitAvailable.value) {
    degradeNotice.value = `当前窗口宽度 ${viewportWidth.value}px 不足，已切换为单栏；≥ ${SPLIT_MIN_VIEWPORT_PX}px 可使用分屏`
    mode.value = 'edit'
    return
  }
  checkSplitWidth()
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

let syncLock = false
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

function editorScrolled(): void {
  if (mode.value !== 'split' || !view || syncLock || !syncEls) return
  const pv = syncEls.preview
  const sc = view.scrollDOM
  const r = sc.getBoundingClientRect()
  const pos = view.posAtCoords({ x: r.left + 4, y: r.top + 4 }, false)
  if (pos == null) return
  const line = view.state.doc.lineAt(pos).number
  const nodes = lineNodes
  if (nodes.length === 0) return
  const idx = scanLineNodes((el) => {
    const ln = Number(el.getAttribute('data-line'))
    return Number.isFinite(ln) && ln <= line
  })
  const target = (idx === -1 ? nodes[0] : nodes[idx]) as HTMLElement
  syncLock = true
  const pr = pv.getBoundingClientRect()
  const tr = target.getBoundingClientRect()
  pv.scrollTop += tr.top - pr.top - 8
  window.requestAnimationFrame(() => {
    syncLock = false
  })
}

function previewScrolled(): void {
  if (mode.value !== 'split' || !view || syncLock || !syncEls) return
  const pv = syncEls.preview
  const pr = pv.getBoundingClientRect()
  const nodes = lineNodes
  const idx = scanLineNodes((el) => el.getBoundingClientRect().top <= pr.top + 8)
  if (idx === -1) return
  const best = nodes[idx] as HTMLElement
  const ln = Number(best.getAttribute('data-line'))
  if (!Number.isFinite(ln)) return
  const doc = view.state.doc
  const lineNo = Math.min(Math.max(1, Math.trunc(ln)), doc.lines)
  syncLock = true
  view.dispatch({
    effects: EditorView.scrollIntoView(doc.line(lineNo).from, { y: 'start' }),
  })
  window.requestAnimationFrame(() => {
    syncLock = false
  })
}

function detachSync(): void {
  if (!syncEls) return
  syncEls.editor.removeEventListener('scroll', editorScrolled)
  syncEls.preview.removeEventListener('scroll', previewScrolled)
  syncEls = null
  lineNodes = []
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
  // 5.13.2：打字机模式开关存 `preferences.typewriter_mode`（跨设备同步）。
  // 取不到就按默认关闭，不阻断编辑器渲染 —— 与列表页取 `list_view_mode` 同一口径。
  void (async () => {
    try {
      const res = await api.get<{ typewriter_mode?: boolean }>('/api/preferences')
      if (res?.typewriter_mode === true) typewriterOn.value = true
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
    orphan: (_uid, t) => {
      loadErr.value = `笔记《${t}》已被删除，本地未保存的改动未应用`
    },
  })
  // 5.17.4 / 4.12：quota 与 disk_full 时的两个备份出口需要当前正文，
  // 而连接状态条拿不到它，故在此登记提供方，卸载时注销。
  unsetBackup = setBackupProvider(() => ({ title: title.value, content: currentText(), uid: uid.value }))

  window.addEventListener('keydown', onKeydown)
  window.addEventListener('resize', onResize)
  syncDesktop()
  window.addEventListener('resize', syncDesktop)
  //
  // 容器宽度：观察会**立即回调一次**当前尺寸，故不必等第一次 resize 才有值
  // （否则首屏预览会先铺满、下一帧才收成窄栏，看起来像闪了一下）。
  // 回调里丢掉 0（组件被 KeepAlive 缓存时容器会退出布局、报告 0宽）——
  // 否则切走一次再回来，预览宽度会先塌成 0 再弹回。
  if (mainEl.value) {
    contentWidth.value = mainEl.value.clientWidth
    widthObserver = new ResizeObserver((entries) => {
      const w = entries[0]?.contentRect.width ?? 0
      if (w > 0) contentWidth.value = w
    })
    widthObserver.observe(mainEl.value)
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
    if (dirty.value && !readOnly.value) await doSave(false)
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
    if (dirty.value && !readOnly.value) void doSave(false)
  }
}

onDeactivated(flushOnLeave)

onBeforeUnmount(() => {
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
  window.removeEventListener('resize', syncDesktop)
  window.removeEventListener('resize', onResize)
  if (resizeRaf !== 0) {
    window.cancelAnimationFrame(resizeRaf)
    resizeRaf = 0
  }
  // 观察器挂在 DOM 元素上，不随组件卸载消失 —— 不断开会泄漏整棵子树。
  widthObserver?.disconnect()
  widthObserver = null
  // 拖动中被卸载时也要摘掉（正常路径由 onDividerUp 摘）。
  window.removeEventListener('pointermove', onDividerMove)
  window.removeEventListener('pointerup', onDividerUp)
  detachSync()
  stopStats()
  detachOutlineTracking()
  view?.scrollDOM?.removeEventListener('scroll', onEditorScroll)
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

function statusText(): string {
  const s = status.value
  if (s.state === 'synced') return '已保存'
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

function syncDesktop(): void {
  isDesktop.value = window.matchMedia('(min-width: 1081px)').matches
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

/**
 * 4.2 / 4.4.4：≤ 1080px 时左栏退化为抽屉，这是它的**打开入口**。
 *
 * 与列表页那一枚同源同义：抽屉此前没有任何入口，窄屏下导航整体不可达。
 * 显隐由纯 CSS 媒体查询控制，不引入额外的断点状态。
 */
function openSidebar(): void {
  window.dispatchEvent(new CustomEvent('gnote:open-sidebar'))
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

const MORE_ITEMS = computed<{ key: string; text: string; hint?: string; danger?: boolean }[]>(() => {
  // 4.10：只读态（回收站）"不提供任何编辑入口"。写操作**整项移除**而不是置灰 ——
  // 置灰仍会让人去找"为什么不能点"，而回收站笔记根本不该出现这些动作。
  // 保留的三项都是**只读**：导出 PDF、下载 .md、版本历史。
  if (readOnly.value) {
    return [
      { key: 'pdf', text: '导出 PDF' },
      { key: 'md', text: '下载 .md' },
      { key: 'versions', text: '版本历史', hint: '版本历史页随第 5 批（M3.8）落地' },
    ]
  }
  return [
    { key: 'duplicate', text: '复制副本' },
    { key: 'merge', text: '合并至…' },
    { key: 'move', text: '移动到…' },
    { key: 'archive', text: note.value?.isArchived ? '取消归档' : '归档' },
    { key: 'pdf', text: '导出 PDF' },
    { key: 'md', text: '下载 .md' },
    { key: 'versions', text: '版本历史', hint: '版本历史页随第 5 批（M3.8）落地' },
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
        const r = await api.get<{ items: { uid: string; title: string }[] }>('/api/notes?limit=20')
        const list = (r?.items ?? []).filter((n) => n.uid !== uid)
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
        const walk = (ns: { id: number; name: string; children?: unknown[] }[]): void => {
          for (const n of ns) {
            flat.push({ id: n.id, name: n.name })
            if (Array.isArray(n.children)) walk(n.children as never)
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
      case 'pdf':
        // 4.11：导出 PDF 走 window.print()；Ctrl+P 已被命令面板占用，故必须有菜单入口。
        //
        // 【第八轮代码审查补录】print.css 只保留**预览区**，而编辑态下预览组件
        // 根本没渲染 —— 直接 print 会得到一页空白。故导出前先确保处于预览态：
        // 用户要的是"这篇笔记的 PDF"，切到预览正是它的呈现形态（且打印前后
        // 界面一致，不会让用户以为点了没反应）。
        if (mode.value !== 'preview') {
          setMode('preview')
          // 预览是防抖渲染的（与字数统计同一拍），立刻 print 会打到上一帧。
          // 等一帧 + 一拍防抖再打印，代价远小于打出空白页。
          await new Promise<void>((r) => window.setTimeout(r, 260))
        }
        window.print()
        return
      case 'md':
        await onDownloadBody()
        return
      case 'versions':
        pushToast('版本历史页随第 5 批（M3.8）落地', 'info')
        return
      case 'trash':
        await api.post('/api/notes/batch', { uids: [uid], action: 'trash' })
        pushToast('已移入回收站', 'info')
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
      await api.put(`/api/notes/${uid}/move`, { folderId: Number(key) })
      pushToast('已移动', 'info')
      await load()
      await loadCrumbs()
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

/** 4.4.2.4：状态栏版本号点一下跳版本历史（页面随 M3.8 落地）。 */
function onOpenVersions(): void {
  pushToast('版本历史页随第 5 批（M3.8）落地', 'info')
}

// ── 5.10.1：PDF 附件内联预览所需的 uid → MIME 映射 ─────────────────────
//
// 【第六轮代码审查补录】预览区要把 PDF 附件链接换成 `<iframe sandbox>`，前提是
// 知道哪个 uid 是 PDF。由本页一次性取 `GET /api/attachments?noteUid=` 建好映射
// 再传给预览组件 —— 预览区每次渲染都会跑一遍替换，让它自己去取会放大成
// 几十个请求。
const attachmentMimes = ref<Record<string, string>>({})

async function loadAttachmentMimes(): Promise<void> {
  const uid = note.value?.uid
  if (!uid) {
    attachmentMimes.value = {}
    return
  }
  try {
    const r = await api.get<{ items?: { uid?: string; mimeType?: string }[] }>(
      `/api/attachments?noteUid=${encodeURIComponent(uid)}`,
    )
    const map: Record<string, string> = {}
    for (const it of r?.items ?? []) {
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

const panel = ref<PanelKind | null>(readPanelState())

function togglePanelOf(kind: PanelKind): void {
  panel.value = togglePanel(panel.value, kind)
  writePanelState(panel.value)
  // 固定后清掉悬停预览态：固定态本身已经显示了面板，再留一个 peek 会让
  // "移出后是否收起"取决于两个状态的组合，用户无法预测。
  if (panel.value !== null) peekPanel.value = null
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

/** 关闭：固定态与预览态一起清，否则点关闭后鼠标一移回来它又冒出来。 */
function closePanel(): void {
  if (panel.value !== null) {
    togglePanelOf(panel.value)
  }
  peekPanel.value = null
}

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

/**
 * metadata 的**唯一本地真源**。
 *
 * 属性面板改的是 metadata，而 metadata 走 `PUT /api/notes/:uid`（带乐观锁、
 * 与正文同一个 version）。若面板自己去发 PUT，就会与编辑器的自动保存争用同一
 * 个 version —— "两个请求都拿同一个 version 提交" 的必然结果是后者 409。
 * 故面板只把新的 metadata 上抛到这里，由既有保存链路统一提交。
 */
const metadataObj = ref<Record<string, unknown>>({})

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

/** 标签写入成功（端点在面板内打），只回写本地引用，不重载整篇。 */
function onTagsChanged(tags: { id: number; name: string; color?: string }[]): void {
  if (note.value) note.value = { ...note.value, tags }
  // 左栏的标签计数也要跟着变（见 SidebarNav 的 gnote:notes-changed 监听）。
  notifyNotesChanged()
}

/** 移动成功：端点返回的是更新后的 folderId。 */
function onFolderChanged(folderId: number | null): void {
  if (note.value) note.value = { ...note.value, folderId }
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
}

/** 笔记归属 / 标签变化 → 通知左栏刷新文件夹树与标签计数。 */
function notifyNotesChanged(): void {
  window.dispatchEvent(new CustomEvent('gnote:notes-changed'))
}

/** 面板内的失败统一走 Toast（4.12：失败反馈全局唯一）。 */
function onPanelError(msg: string): void {
  pushToast(msg, 'error')
}
function onPanelSaved(msg: string): void {
  pushToast(msg)
}

// ── 4.4.3.2 大纲点击 → 跳到对应行 ──────────────────────────────────────

/**
 * 跳到本篇第 N 行（1-based，与 `data-line` 同基准）。
 *
 * 编辑 / 分屏：直接把光标设到该行行首（CM6 的 `line(n).from`）。
 * 仅预览：编辑器没挂载，改为滚动预览区里对应的 `[data-line="N"]` 节点。
 * 两种都做，否则"在预览态点大纲没反应"会被当成大纲坏了。
 */
function gotoLine(line: number): void {
  const n = Math.max(1, line)
  if (view && (mode.value === 'edit' || mode.value === 'split')) {
    const total = view.state.doc.lines
    const ln = Math.min(n, total)
    const pos = view.state.doc.line(ln).from
    view.dispatch({
      selection: { anchor: pos },
      effects: EditorView.scrollIntoView(pos, { y: 'center' }),
    })
    view.focus()
    return
  }
  const root = previewRef.value?.rootEl()
  if (!root) return
  const el = root.querySelector<HTMLElement>(`[data-line="${n}"]`)
  if (el) el.scrollIntoView({ block: 'center' })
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
 * 【M3 第 4 批 · 性能】大纲高亮的滚动追踪 —— **面板不可见时完全不监听**。
 *
 * 原实现有两个真实代价（4.14.1）：
 *   ① 滚动监听**无条件常驻**：用户即使从不打开大纲，每次滚动都在跑
 *      `posAtCoords`（它会触发一次强制布局），纯属白烧 CPU；
 *   ② 用 `setTimeout(100ms)` 节流：与帧不对齐，一帧内可能算多次、也可能跨帧漂移。
 *
 * 改法：
 *   · 监听随"信息面板是否可见"**挂上 / 摘掉**（见下方 watch）——不可见时代价为 0；
 *   · 回调用 `requestAnimationFrame` 合并：每帧至多算一次，且发生在布局干净之后；
 *   · 加 `scrollTop` 早退闸：滚动位置没变就直接返回，连布局都不触发。
 */
let activeLineRaf = 0
/** 上一次计算时的 scrollTop：用于"位置没变就不算"这道早退闸。 */
let lastOutlineScrollTop = -1
let outlineListening = false

function computeActiveLine(): void {
  if (!view) return
  const scroller = view.scrollDOM
  // 早退闸①：滚动位置没变就什么都不做。这是最便宜的一道闸 —— 滚动事件在惯性
  // 滚动下每帧都来，而大多数时候行号其实没变。
  const top = scroller.scrollTop
  if (top === lastOutlineScrollTop) return
  lastOutlineScrollTop = top

  /*
   * 【M3 第 4 批 · 性能 · 第五轮·修正】`view.viewport.from` **是错的**，已改回几何定位。
   *
   * 第四轮之前用 `view.viewport.from` 取"可视区顶部行号"，理由是它不读几何属性。
   * 但 `view.viewport` 是 CM6 的**渲染范围**，它在可视区之外**还包了一圈
   * `VP.Margin = 1000` 像素的渲染余量**（@codemirror/view 的 viewstate.ts），
   * 且这 1000px 按滚动方向 bias 分配：
   *     静止（bias≈0） → 上方约 500px、下方约 500px
   *     向上滚（bias<0）→ 上方最多 1000px、下方 0
   * 于是 `viewport.from` 报的是"可视区顶部再往上 500–1000px 处"的行。
   *
   * 后果是**大纲高亮系统性滞后**：正文行高约 20–24px，500px ≈ 21–25 行、
   * 1000px ≈ 42–50 行 —— 恰好是整整一到两个章节。表现为"滚过下一个标题了，
   * 高亮还停在上一个标题上"，向上滚时更明显（滞后一屏）。
   * 这是拿**正确性**换了一次几乎可忽略的加速：读一次 rect 是 O(1)，
   * 而滚动回调本来就有"scrollTop 没变就早退"这道闸，每帧至多一次。
   *
   * 改回**几何定位**，但用 CM6 作者推荐的 `lineBlockAtHeight` 而不是
   * `posAtCoords`：前者是在高度树上做一次二分（O(log n)），后者要经 DOM
   * 坐标映射，贵一个量级。
   *
   * `lineBlockAtHeight` 接受的是**文档相对高度**（不是屏幕坐标），
   * 故传 `rect.top - view.documentTop`（marijn 的原话："Pass rect.top -
   * editor.documentTop"）。可视区顶部的行块必然已渲染，取到的是实测值。
   */
  try {
    const scroller = view.scrollDOM
    const rect = scroller.getBoundingClientRect()
    const block = view.lineBlockAtHeight(rect.top - view.documentTop)
    const ln = view.state.doc.lineAt(block.from).number
    if (ln > 0) activeLine.value = ln
  } catch {
    // 编辑器尚未布局完成 / 文档为空时保持上一次的值，不影响其它功能。
  }
}

function onEditorScroll(): void {
  // 每帧至多一次：rAF 与帧对齐，比 setTimeout 节流更准也更省。
  if (activeLineRaf !== 0) return
  activeLineRaf = window.requestAnimationFrame(() => {
    activeLineRaf = 0
    computeActiveLine()
  })
}

/** 信息面板（大纲）当前是否可见 —— 不可见就一个监听都不挂。 */
const outlineVisible = computed(() => activePanel.value === 'info')

function attachOutlineTracking(): void {
  if (!view || outlineListening) return
  view.scrollDOM.addEventListener('scroll', onEditorScroll, { passive: true })
  outlineListening = true
  refreshActiveLine()
}

function detachOutlineTracking(): void {
  if (!view || !outlineListening) return
  view.scrollDOM.removeEventListener('scroll', onEditorScroll)
  outlineListening = false
  if (activeLineRaf !== 0) {
    window.cancelAnimationFrame(activeLineRaf)
    activeLineRaf = 0
  }
}

/** 面板打开 / 切到编辑态时立刻算一次，否则要等第一次滚动才有高亮。 */
function refreshActiveLine(): void {
  lastOutlineScrollTop = -1 // 强制重算（早退闸要失效一次）
  computeActiveLine()
}

/*
 * 可见性变化时挂 / 摘监听。
 *
 * `flush: 'post'` 让它在 DOM 更新后再跑 —— 组件刚挂载时 view 可能还没建好，
 * 同步跑会拿到 null 从而"挂了个空监听、之后再也不补"。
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
     * `panelContent` 为省 CPU 只在面板可见时更新（见 scheduleStats），于是
     * "开了一篇笔记直接点开大纲"时它还是空串 —— 大纲会是一片空白，且要等用户
     * 敲下一个字才出现。这是把优化做成了 bug，故这里补一次。
     *
     * 【第九轮 · 大纲恒为空的真 bug】这里原来还要求 `&& view`，而 `view` 只在
     * **编辑态**存在 —— 预览态下编辑器是销毁的（`destroyEditor`），`view` 为
     * null，于是这次补写**永远不执行**：用户打开一篇已有标题的笔记（默认预览）、
     * 点开信息面板，看到的是"这篇笔记还没有标题"，进编辑态敲一个字才突然出现。
     *
     * `currentText()` 本身就带兜底（`view ? doc : docText || note.content`），
     * 不需要调用方再判 `view`。
     */
    if (!panelContent.value) panelContent.value = currentText()
    attachOutlineTracking()
  },
  { flush: 'post' },
)

/*
 * 实例重建后补挂 —— **必须 watch 响应式的 `viewSeq`，不能 watch `view`**：
 * `view` 是普通变量（非 ref），`watch(() => view, ...)` 建立不起依赖、回调永不触发，
 * 是个静默失效的空 watch。`buildEditor` 结尾已同步补挂一次，这里兜住其余重建路径。
 */
watch(viewSeq, () => {
  if (!outlineVisible.value) return
  outlineListening = false
  attachOutlineTracking()
})

onBeforeUnmount(() => {
  detachOutlineTracking()
  disconnectPreviewOutline()
})

/*
 * ── 预览态的大纲高亮：`IntersectionObserver` ──
 *
 * 预览态下 DOM 里**有** `<h1>`–`<h6>`，于是完全不需要滚动监听：
 * IntersectionObserver 由浏览器在合成线程上判定相交，只在"阈值被跨越"时回调
 * 一次，**不占用主线程轮询**（4.14.1 的"零滚动监听"）。
 *
 * 编辑态不能用它 —— 那时预览组件未挂载、DOM 里没有标题节点，故编辑态仍走
 * 上面的 rAF + posAtCoords。两种形态各有最省的办法，不强行统一。
 */
let previewObserver: IntersectionObserver | null = null
/** 当前相交的标题（按文档序取第一个）。 */
const visibleHeads = new Set<HTMLElement>()

/*
 * 【M3 第 4 批 · 性能 · 第四轮】标题 → 文档序下标的映射。
 *
 * 原实现在每个 IO 回调里做两件 O(n) 的事：
 *   ① `for (const h of heads)` 从头扫到"第一个可见的标题"；
 *   ② `heads.indexOf(picked)` 再扫一遍。
 *
 * `heads` 是全文所有标题，长文可达数百个。而 IO 的判定带（`rootMargin` 收窄到
 * 顶部 15%）里同时可见的标题通常只有 **1–3 个** —— 也就是说，滚到第 400 个
 * 章节时，为了找出"这 1–3 个里最靠前的那个"，回调每次都要扫 400 个节点。
 * 快速滚动时 IO 回调是每帧级别的，O(n) 的就变成了每帧几百次比较。
 *
 * 改为**遍历可见集合**（1–3 个）而不是遍历全部标题：下标由本 Map 直接给出，
 * 于是每次回调是 O(可见数) 而不是 O(标题数)。
 */
let headIndex: Map<HTMLElement, number> = new Map()

function disconnectPreviewOutline(): void {
  if (previewObserver) {
    previewObserver.disconnect()
    previewObserver = null
  }
  visibleHeads.clear()
  headIndex.clear()
}

/*
 * 退化为"按序配对"时用的大纲快照。
 *
 * 【M3 第 4 批 · 性能 · 第二轮】**只构建一次并缓存**，不在每次回调里重算。
 *
 * 原实现在 `headingToLine` 的退化分支里直接调 `buildOutline(contentRef.value)`
 * —— 那是**全文逐行扫描 + 每行一次正则**。而 IntersectionObserver 的回调在
 * 快速滚动时会**每个标题进入/离开判定带**各触发一次，于是长文快速滚动时
 * 等价于"每秒几十次全文解析"，这是本条链路里最贵的一处浪费。
 *
 * 缓存随"预览标题集重建"一起失效即可（那时才可能不一致）。
 */
let fallbackOutline: ReturnType<typeof buildOutline> | null = null

/** 标题 → 大纲条目行号。优先用 `data-line`（5.6 已要求标题带它），退化为按序配对。 */
function headingToLine(el: HTMLElement, index: number, total: number): number | null {
  const dl = el.getAttribute('data-line')
  if (dl) {
    const n = Number.parseInt(dl, 10)
    if (Number.isFinite(n) && n > 0) return n
  }
  // 退化：预览里的第 i 个标题 ↔ 大纲的第 i 项。数量不一致时这一映射不成立，
  // 宁可不高亮也不要高亮错（高亮错比不高亮更容易被当成 bug）。
  fallbackOutline ??= buildOutline(contentRef.value)
  if (fallbackOutline.length !== total) return null
  return fallbackOutline[index]?.line ?? null
}

function connectPreviewOutline(): void {
  disconnectPreviewOutline()
  // 标题集要重建 → 老的"按序配对"快照随之作废。
  fallbackOutline = null
  if (mode.value !== 'preview') return
  const root = bodyEl.value
  if (!root || typeof IntersectionObserver === 'undefined') return

  const heads = Array.from(
    root.querySelectorAll<HTMLElement>('h1, h2, h3, h4, h5, h6'),
  )
  if (heads.length === 0) return
  headIndex = new Map(heads.map((h, i) => [h, i]))

  previewObserver = new IntersectionObserver(
    (entries) => {
      for (const e of entries) {
        const el = e.target as HTMLElement
        if (e.isIntersecting) visibleHeads.add(el)
        else visibleHeads.delete(el)
      }
      /*
       * 取文档序最靠前的那个可见标题 = 当前所在章节。
       *
       * 遍历 `visibleHeads`（通常 1–3 个）而不是 `heads`（全文标题数），
       * 下标由 `headIndex` 直接给出 —— 见 `headIndex` 处的说明。
       * `visibleHeads` 为空（停在两个标题之间）时**保持上一个值**：
       * 归零会让高亮在滚动中反复闪没，比不动更糟。
       */
      let picked: HTMLElement | null = null
      let pickedIdx = -1
      for (const h of visibleHeads) {
        const i = headIndex.get(h)
        if (i === undefined) continue
        if (pickedIdx === -1 || i < pickedIdx) {
          picked = h
          pickedIdx = i
        }
      }
      if (!picked) return
      const ln = headingToLine(picked, pickedIdx, heads.length)
      if (ln !== null) activeLine.value = ln
    },
    {
      root,
      // 只看顶部一条窄带：谁进入这条带，谁就是"当前章节"。
      rootMargin: '-8px 0px -85% 0px',
      threshold: 0,
    },
  )
  for (const h of heads) previewObserver.observe(h)
}

// 预览态的标题节点随正文 / 形态变化而重建，观察器要跟着重建。
watch(
  [() => mode.value, () => contentRef.value, () => outlineVisible.value],
  () => {
    if (!outlineVisible.value) {
      disconnectPreviewOutline()
      return
    }
    if (mode.value === 'preview') connectPreviewOutline()
    else disconnectPreviewOutline()
  },
  { flush: 'post' },
)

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
  [() => uid.value, () => route.query.line],
  async ([n, ln], [o, ol]) => {
    if (n === o && ln === ol) return
    if (n !== o) {
      // 拆分提示是**针对某一篇**的：换篇后它还挂着会指向一篇用户已经离开的笔记。
      splitNotice.value = null
      // 与 onBeforeUnmount 同一口径：先把旧篇这一拍 flush 掉再换篇。
      if (timer !== null) {
        clearTimeout(timer)
        timer = null
        if (dirty.value && !readOnly.value) await doSave(false)
      }
      // load() 内部会：灌正文（view 存在时直接 dispatch）、重置 metadata 基准、
      // 重排统计、检查草稿、消费搜索跳转高亮。
      await load()
    }
    /*
     * 【新建即编辑 · 换篇分支】编辑器已被 KeepAlive 缓存、组件不会重新挂载时，
     * "初始值消费"那条路径走不到（mode 还是上一次的值）。这里补上：
     * 带 `?mode=edit` 进来就切到编辑态（watch(mode) 负责重建编辑器）。
     */
    if (n !== o && route.query.mode === NEW_NOTE_EDIT_QUERY) {
      setMode('edit')
      consumeEditIntent()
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
  <div class="editor" :class="{ 'editor-focus': focusMode }">
    <!-- 4.4.2.1 标题栏 -->
    <header class="titlebar">
      <!--
        4.4.4：抽屉入口（汉堡）。**只在 ≤ 1080px 出现**（见下方媒体查询）。
        与列表页那一枚是同一个入口的两个实例：≤ 1080px 时两栏同屏，各自都要
        能唤出侧边栏；≥ 840px 时两栏都在，两枚按钮同时可见是**正确**的。
      -->
      <button
        class="ed-burger"
        type="button"
        aria-label="打开侧边栏"
        title="侧边栏"
        @click="openSidebar"
      >
        <PanelLeft :size="20" />
      </button>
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
      <span v-if="!readOnly && mode === 'preview'" class="ro">预览中（只读）</span>
      <span class="grow" />
      <!-- 4.4.2.1：收藏 / 置顶两个图标开关，当前态高亮 -->
      <button
        class="flag"
        type="button"
        :class="{ on: isPinned }"
        :aria-pressed="isPinned"
        aria-label="置顶"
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
        class="flag"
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
        class="flag"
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
    </header>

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
      <template v-for="b in MAIN_BUTTONS" :key="b.kind === 'drop' ? b.menu : b.name">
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
          <component :is="b.icon" :size="20" />
        </button>
        <!--
          标题下拉（第七轮）：仍然是第 5 个按钮位，点开才有 H1–H4。
          菜单里的每一项自己也用 @mousedown.prevent —— 浮层里的按钮与工具栏
          按钮一样会把焦点抢走，光标同样回不去。
        -->
        <div v-else-if="b.menu === 'heading'" class="tb-drop">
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
            <component :is="b.icon" :size="20" />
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
              <component :is="hb.icon" :size="20" />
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
          <Ellipsis :size="20" />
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
            <component :is="b.icon" :size="20" />
            <span>{{ b.label }}</span>
          </button>
        </div>
      </div>

      <span class="grow" />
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
        <Save :size="20" />
      </button>
      <button
        class="tb"
        type="button"
        :class="{ active: mode === 'edit' }"
        aria-label="编辑"
        title="编辑"
        @click="setMode('edit')"
      >
        <Pencil :size="20" />
      </button>
      <button
        class="tb"
        type="button"
        :class="{ active: mode === 'preview' }"
        aria-label="预览"
        title="预览"
        @click="setMode('preview')"
      >
        <Eye :size="20" />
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
        <Columns2 :size="20" />
      </button>
      <!--
        阅读宽度切换（默认窄栏居中，可切全屏）。图标表示"点下去的动作"：
        当前是窄栏 → 显示放大（去全屏）；当前全屏 → 显示缩小（回窄栏）。
        编辑态看不到预览、双栏态预览本就铺满，故这两种态禁用并说明原因。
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
        :disabled="mode !== 'preview' || !narrowAvailable"
        :aria-label="previewNarrow ? '全屏预览' : '舒适宽度预览'"
        :title="widthToggleTitle"
        @click="previewWide = !previewWide"
      >
        <Maximize2 v-if="previewNarrow" :size="20" />
        <Minimize2 v-else :size="20" />
      </button>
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
        `mainEl`：正文容器的宽度是"阅读宽度"判定的唯一依据
        （理由见 script 里的 `contentWidth`）。它不含右侧面板 —— 面板在
        ≥ 1440px 时是流内的 flex 项，容器宽度自己就被面板压掉了。
      -->
      <div ref="mainEl" class="body-main">
        <div v-if="loading" class="ph">加载中…</div>
        <div v-else-if="loadErr" class="ph err">加载失败：{{ loadErr }}</div>
        <NotePreview
          v-else-if="mode === 'preview'"
          :content="contentRef"
          :image-sizes="imageSizes"
          :disabled="readOnly"
          :narrow="previewNarrow"
          :attachment-mimes="attachmentMimes"
          @toggle-task="onToggleTask"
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
        <div v-else ref="host" class="cm-host" />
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
        <div class="dock" role="toolbar" aria-label="右侧面板">
          <button
            class="dock-btn"
            :class="{ 'dock-on': panel === 'info' }"
            type="button"
            aria-label="大纲与信息面板（悬停预览，点击固定）"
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
            title="属性面板 —— 悬停预览，点击固定"
            @mouseenter="peekPanel = 'property'"
            @focus="peekPanel = 'property'"
            @click="togglePanelOf('property')"
          >
            <SlidersHorizontal :size="16" />
          </button>
        </div>

        <aside
          v-if="activePanel !== null"
          class="panel"
          :class="{ 'panel-pinned': panel !== null }"
          :aria-label="activePanel === 'property' ? '属性面板' : '信息面板'"
        >
        <button
          class="panel-close"
          type="button"
          aria-label="关闭面板"
          title="关闭面板"
          @click="closePanel"
        >
          <X :size="18" />
        </button>

        <PropertyPanel
          v-if="activePanel === 'property'"
          :uid="uid"
          :folder-id="note?.folderId ?? null"
          :tags="note?.tags ?? []"
          :metadata="metadataObj"
          :version="note?.version ?? 0"
          :created-at="note?.createdAt ?? ''"
          :updated-at="note?.updatedAt ?? ''"
          :char-count="stats.chars"
          :read-only="readOnly"
          @metadata="onMetadata"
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
          @goto-line="gotoLine"
          @open-note="openNote"
          @error="onPanelError"
        />
        </aside>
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
        <span class="ver">v{{ note?.version ?? 0 }}</span>
      </span>
    </footer>

    <div v-if="draftPrompt" class="draft-bar" role="status">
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
.editor {
  display: flex;
  flex-direction: column;
  height: 100%;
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
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  border-bottom: 1px solid var(--c-border);
  padding: 0 12px;
}
/*
 * 4.4.4：抽屉入口（汉堡）。桌面（> 1080px）侧边栏常驻，按钮隐藏 ——
 * 显隐是纯表现的事，交给 CSS 就不需要把视口宽度搬进 JS 并监听 resize。
 */
.ed-burger {
  /* 【移动优先】基础态可见：小屏抽屉入口是刚需，≥1080px 才隐藏（见下方断点）。 */
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex: 0 0 auto;
  width: 28px;
  height: 28px;
  border: 1px solid transparent;
  background: transparent;
  color: var(--c-muted);
  border-radius: 4px;
  cursor: pointer;
  padding: 0;
}
.ed-burger:hover {
  color: var(--c-text);
  border-color: var(--c-border);
}
/*
 * 【M3 第 4 批 · 移动优先】汉堡按钮：**基础态可见**，≥ 1080px（侧边栏常驻）才隐藏。
 * 与 NoteListView 的 .list-burger 同一口径。
 */
@media (min-width: 1081px) {
  /*
   * 【M3 第 4 批 · 审查修正】1081 而非 1080：1080px 属 Tablet Landscape
   * （4.2 / 4.4.4），那时侧边栏仍是抽屉，汉堡入口不能消失。
   * 与 AppShell 的三栏断点、编辑器的 isDesktop 判定同口径。
   */
  .ed-burger {
    display: none;
  }
}
/*
 * 标题输入框：**必须有一条可见边框**（UI-1）。
 *
 * 曾做成 `border: none; background: transparent` 的"无框输入"，只有聚焦时
 * 才有虚线 outline —— 用户看到的是"屏幕上一条不知道能不能点的文字"，
 * 可编辑性完全没有视觉提示。行业惯例（Notion / 语雀 / 各 CMS）都是给输入框
 * 一条常驻描边，聚焦时再强调。
 */
.title-input {
  flex: 1;
  min-width: 0;
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
  background: var(--c-surface);
  color: var(--c-text);
  font-size: 16px;
  padding: var(--sp-2) var(--sp-3);
  outline: none;
  transition: border-color var(--transition);
}
.title-input:focus {
  border-color: var(--c-accent);
}
.title-input:read-only {
  /* 回收站只读态（编辑 / 分屏上下文下）：边框仍在（可编辑性提示不该消失），颜色降一档。 */
  color: var(--c-muted);
  border-style: dashed;
}
/*
 * 预览态的标题：静态文本，**不是输入框**（行业标准：阅读视图标题不可编辑）。
 *
 * 视觉与编辑态标题对齐（同字号、同占位），但无边框、无背景、不可聚焦——
 * 预览态整个都不是编辑上下文，留一个能点的输入框只会让用户以为可以改标题。
 * <h1> 语义同时服务读屏与文档大纲。
 */
.title-text {
  flex: 1;
  min-width: 0;
  margin: 0;
  padding: var(--sp-2) var(--sp-3);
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
/* 返回按钮：图标形态，与工具栏按钮同规格（28px / 20px 图标）。 */
.back {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex: 0 0 auto;
  width: 28px;
  height: 28px;
  border: 1px solid transparent;
  background: transparent;
  color: var(--c-muted);
  border-radius: 4px;
  cursor: pointer;
}
.back:hover {
  color: var(--c-text);
  border-color: var(--c-border);
}
.ro {
  color: var(--c-warning);
  font-size: 12px;
}
.ver {
  color: var(--c-muted);
  font-size: 12px;
}
.flag {
  display: inline-flex;
  align-items: center;
  border: 1px solid transparent;
  background: transparent;
  color: var(--c-muted);
  border-radius: 4px;
  padding: 4px;
  cursor: pointer;
}
.flag.on {
  color: var(--c-accent);
  border-color: var(--c-accent);
}
.flag:disabled {
  opacity: 0.5;
  cursor: not-allowed;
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
  width: 100%;
  transform-origin: left center;
  transform: scaleX(0);
  transition: transform 0.2s ease-out;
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
  border-radius: var(--radius-sm, 8px);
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

.toolbar {
  height: 40px;
  display: flex;
  align-items: center;
  gap: 4px;
  border-bottom: 1px solid var(--c-border);
  padding: 0 12px;
  position: relative;
}
/*
 * 【响应式修正】极简档（容器 < 480px）把间距也收一档。
 *
 * 只减集合不够：390px 视口里 11 个按钮按 4px 间距要 372px，加上 24px 内边距
 * 已经贴近 390px 的上限，任何一档按钮尺寸变动都会重新溢出。间距 4→2、
 * 内边距 12→8 之后同样的按钮只占 344px，留出 46px 余量。
 * 按钮**不缩小**（仍是 28px）：触控目标再小就够不着了，宁可让间距让步。
 */
.toolbar-phone {
  gap: 2px;
  padding: 0 8px;
}
.tb {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 28px;
  height: 28px;
  border: 1px solid transparent;
  background: transparent;
  color: var(--c-muted);
  border-radius: 4px;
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
  top: calc(100% + 4px);
  right: 0;
  z-index: 30;
  display: flex;
  flex-direction: column;
  background: var(--c-surface);
  border: 1px solid var(--c-border);
  border-radius: 4px;
  padding: 4px;
  min-width: 140px;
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
  gap: 8px;
  border: none;
  background: transparent;
  color: var(--c-text);
  padding: 6px 8px;
  border-radius: 4px;
  cursor: pointer;
  font-size: 13px;
}
.tb-menu-item:hover {
  background: var(--c-bg);
}
.degrade {
  margin: 0;
  padding: 6px 12px;
  font-size: 12px;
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
  min-height: 28px;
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
   * 【M3 第 4 批 · UI 修复】正文区用**表面色**（白）铺底，与外围的页面底色
   * （浅灰）划分开。
   *
   * 编辑框去掉自己的卡片背景之后，"写作区"的边界要由**这一层**承担 ——
   * 否则正文与工具栏、状态栏之间没有任何视觉分界，正文像是浮在灰底上。
   * 这也让"侧栏 / 列表 = 浅灰，写作区 = 白"成为稳定的层次规则，
   * 与 Apple Notes / Bear 的"导航灰、纸张白"同一做法。
   */
  background: var(--c-surface);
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
 * 停靠条：默认态的唯一可见物 —— 一小竖条 + 两个图标（大纲 / 属性）。
 */
.dock {
  /* 【二次审查】基础态（移动端）**隐藏**：移动端无 hover，停靠条失去"悬停预览"语义，
   * 且会白占横向空间；打开抽屉走工具栏按钮。≥ 841px 才由断点显示。 */
  display: none;
  flex: 0 0 28px;
  flex-direction: column;
  align-items: center;
  gap: var(--sp-2);
  padding: var(--sp-2) 0;
  background: var(--c-surface);
  border-left: 1px solid var(--c-border);
}
.dock-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 24px;
  height: 24px;
  padding: 0;
  color: var(--c-muted);
  background: transparent;
  border: none;
  border-radius: var(--radius-sm);
}
.dock-btn:hover {
  color: var(--c-text);
  background: var(--c-hover);
}
/* 固定态的图标要能看出来"这一个开着" —— 否则两个图标长得一样，
 * 用户不知道点哪个能关掉当前面板。 */
.dock-btn.dock-on {
  color: var(--c-on-accent);
  background: var(--c-accent);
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
  transform: translateY(100%);
  transition: transform 180ms ease;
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
/* 4.13：尊重系统"减少动效"设置 —— 位移是前庭不适的主要来源，必须关掉。 */
@media (prefers-reduced-motion: reduce) {
  .panel {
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
    width: 28px;
  }
  /*
   * 展开态宽度 = 停靠条 + 面板。
   * **必须放在本断点内**：它是 `.panel-zone` 的更高特异性覆写（0,2,0 > 0,1,0），
   * 若留在基础态（移动端）规则里，移动端打开抽屉也会把它撑成 348px。
   */
  .panel-zone.zone-open {
    width: 348px;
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
.panel-close {
  position: absolute;
  top: var(--sp-2);
  right: var(--sp-2);
  z-index: 1;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 28px;
  height: 28px;
  color: var(--c-muted);
  background: transparent;
  border: 1px solid transparent;
  border-radius: var(--radius-sm);
}
.panel-close:hover {
  color: var(--c-text);
  border-color: var(--c-border);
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
.cm-host {
  max-width: var(--content-max-width);
  margin: 0 auto;
  border: 0;
  border-radius: 0;
  background: transparent;
  overflow: hidden;
  /* 上 24px 是与工具栏的呼吸间距；左右 16px + 内容列 800px 的既有口径。 */
  padding: var(--sp-6) var(--sp-4) var(--sp-8);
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
.cm-host.split-cm {
  max-width: none;
  margin: 0;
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
.statusbar {
  height: 28px;
  display: flex;
  align-items: center;
  justify-content: space-between;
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
  font-size: 12px;
  color: var(--c-muted);
  overflow: hidden;
  white-space: nowrap;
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
  border-radius: 4px;
  padding: 1px 8px;
  cursor: pointer;
  font-size: 12px;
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
  color: #1a1a1a;
  font-size: 13px;
}
.dbtn {
  border: 1px solid currentColor;
  background: transparent;
  color: inherit;
  border-radius: 4px;
  padding: 2px 10px;
  cursor: pointer;
  font-size: 12px;
}
.dbtn.primary {
  background: #1a1a1a;
  color: var(--c-warning);
}
.st {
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
