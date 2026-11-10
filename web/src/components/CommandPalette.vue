<script setup lang="ts">
// 5.13 命令面板（`Ctrl+P` 模态框）+ 4.4.3.2 的四个可搜索动作（M3.10 第 6 批）。
//
// 4.7 的连带后果在本组件里收口：**`Ctrl+P` 从浏览器手里抢走了打印**，
// 故"导出 PDF"**必须**是本面板里的一个可搜索动作（4.11 / 4.7 双重明文）。
// 少了它，`window.print()` 在键盘路径上就彻底不可达了。
//
// 四个可搜索动作（4.4.3.2 原文："显示大纲 / 显示反向链接"等）是信息面板的
// **键盘可达路径**：面板本体只有鼠标悬停 / 点停靠条两条入口，读屏与纯键盘
// 用户靠这四条才能到达大纲、出链、反链、导图。它们通过 `gnote:command`
// 事件交给编辑器页执行（编辑器持有面板状态，本面板不持有 —— 否则一个模态框
// 要去改另一个组件的面板状态，耦合方向是错的）。
//
// 与搜索面板（`Ctrl+K`）的分工必须写清，否则两个模态框会互相越界：
//   · `Ctrl+K` **只搜笔记**（全文 / 标题，带筛选 chip）；
//   · `Ctrl+P` **主要执行命令**，顺带按标题找笔记以便"打开某篇"这个动作。
// 本面板不带筛选 chip、不做全文检索，这是刻意的收窄 —— 命令面板里出现
// "在当前文件夹内搜索"的选项，用户就得分清两个几乎一样的框。

import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { Clock, CornerDownLeft, FileText, Search } from '@lucide/vue'
import { api } from '../api/client'
import { logoutNow } from '../state/session'
import { prettyCombo } from '../composables/useKeybindings'
import { type RecentNote, recentNotes, recentSearches } from '../state/recents'
import type { SearchItem, SearchResult } from '@shared/types'

const props = defineProps<{ open: boolean }>()
const emit = defineEmits<{ (e: 'close'): void }>()

const router = useRouter()

/** 一条可执行的条目：命令或笔记，两者在同一列表里排序。 */
interface Row {
  kind: 'command' | 'note'
  id: string
  text: string
  hint: string
  /** 命令的键位（笔记行没有）。 */
  combo: string
  /** 匹配得分，只用于排序（见 `scoreOf`）。 */
  score: number
  /** 上下文不可用（需要先打开一篇笔记），渲染为灰态。 */
  off?: boolean
}

/** 命令定义。`combo` 只用于展示，真正派发由全局键位体系负责。 */
interface Command {
  id: string
  text: string
  hint: string
  combo?: string
  /** 需要一篇已打开的笔记才可用（编辑器类命令）。 */
  needsNote?: boolean
  /**
   * 【第五十五轮】别名（英文 / 常见同义词），只参与**匹配**、不显示。
   *
   * VS Code 的 Quick Open 把命令 id（`workbench.action.files.save`）一起拿去匹配，
   * Obsidian 支持命令别名，Alfred / Raycast 的 workflow 都必须声明 keywords ——
   * 中文界面里用户很多时候记的是英文动词（"export"/"pdf"/"task"），
   * 只按中文标题做子串匹配会让这些词全部落空。
   *
   * `xinjian` 这类拼音串是刻意的：不引拼音库（首屏体积），只给最高频的一条
   * 手工别名，验证"别名参与匹配"这条机制本身可用。
   */
  keys?: string[]
}

const COMMANDS: Command[] = [
  { id: 'note.new', text: '新建笔记', hint: '在当前文件夹下新建', combo: 'Alt+N', keys: ['new', 'create', 'xinjian'] },
  { id: 'capture', text: '快速捕获', hint: '极简输入框，保存至收件箱', combo: 'Alt+Q', keys: ['capture', 'quick', 'inbox'] },
  { id: 'search', text: '搜索笔记', hint: '按标题或全文搜索', combo: 'Ctrl+K', keys: ['find', 'search'] },
  /*
   * ── 【第五十五轮】快速访问六项与「写作统计」────
   *
   * 命令面板的行业定义是"**应用全部能力的可搜索清单**"（VS Code 的 Command
   * Palette 收录了菜单里的每一条命令；Obsidian 的 `Ctrl+P` 与侧栏 ribbon 等价）。
   * 而本面板此前**缺了侧边栏的前半段**：每日笔记 / 收件箱 / 收藏 / 归档 / 写作
   * 统计都不在里面。后果不是"少几个入口"，而是**面板给出的能力清单是错的**：
   * 用户搜"今天"、搜"收藏"都搜不到，会判定这两件事做不到。
   *
   * 它们与 `view.*` 的区别只是目标不同（筛选当前列表 vs 换到另一个视图），
   * 在命令面板里属于同一类，故都挂在 `navigate` 上，由外壳统一执行
   * （`onNavigate` 已持有"收件箱文件夹 id 解析 / 今日笔记幂等创建 / 统计落设置"
   * 这些逻辑，面板不该复制第二份）。
   */
  { id: 'quick.today', text: '每日笔记（今天）', hint: '打开今天那一篇，不存在则创建', keys: ['daily', 'today', 'journal'] },
  { id: 'quick.inbox', text: '收件箱', hint: '还没归入任何文件夹的笔记', keys: ['inbox'] },
  { id: 'quick.all', text: '全部笔记', hint: '清除筛选，回到全部', keys: ['all', 'home'] },
  { id: 'quick.favorite', text: '收藏', hint: '查看已收藏的笔记', keys: ['favorite', 'star'] },
  { id: 'quick.archived', text: '归档', hint: '查看已归档的笔记', keys: ['archive'] },
  { id: 'view.tasks', text: '打开任务视图', hint: '全部待办', keys: ['todo', 'task'] },
  { id: 'view.kanban', text: '打开看板', hint: '按分组分列', keys: ['kanban', 'board'] },
  { id: 'view.calendar', text: '打开日历', hint: '按月的每日笔记', keys: ['calendar'] },
  { id: 'view.graph', text: '打开关系图谱', hint: '笔记间的链接', keys: ['graph', 'network'] },
  { id: 'view.trash', text: '打开回收站', hint: 'N 天后自动清理', keys: ['trash', 'bin'] },
  { id: 'view.tags', text: '标签管理', hint: '重命名 / 改色 / 删除', keys: ['tag'] },
  { id: 'view.templates', text: '模板管理', hint: '新建 / 编辑模板', keys: ['template'] },
  { id: 'view.attachments', text: '附件管理', hint: '占用空间与待清理队列', keys: ['attachment', 'file'] },
  { id: 'view.transfer', text: '导入 / 导出', hint: 'ZIP / Markdown', keys: ['import', 'export', 'zip'] },
  { id: 'view.stats', text: '写作统计', hint: '目标进度与写作热图', keys: ['stats', 'heatmap', 'goal'] },
  { id: 'settings', text: '打开设置', hint: '主题、快捷键、备份等', keys: ['settings', 'preference', 'theme'] },
  // ── 4.4.3.2 四个可搜索动作（信息面板的键盘可达路径）──
  { id: 'info.outline', text: '显示大纲', hint: '本篇的标题结构', needsNote: true, keys: ['outline', 'toc'] },
  { id: 'info.outgoing', text: '显示出链', hint: '本篇链接到哪些笔记', needsNote: true, keys: ['outgoing', 'link'] },
  { id: 'info.backlinks', text: '显示反向链接', hint: '哪些笔记链接到本篇', needsNote: true, keys: ['backlink'] },
  // 提示文案里**不准写**该渲染库的字面名：首屏闸门是纯文本正则扫描首屏闭包，
  // 这个字符串会被内联进首屏 chunk 而误判成"整包被打进首屏"（与 GraphView
  // 里 cytoscape 那次同源）。功能不受影响，故只改措辞。
  { id: 'info.mindmap', text: '显示思维导图', hint: '导图渲染', needsNote: true, keys: ['mindmap', 'map'] },
  // ── 编辑器命令 ──
  { id: 'editor.preview', text: '切换编辑 / 预览', hint: '两态互换', combo: 'Ctrl+Shift+M', needsNote: true, keys: ['preview'] },
  { id: 'editor.focus', text: '专注模式', hint: '隐藏工具栏与状态栏', combo: 'Alt+Z', needsNote: true, keys: ['focus', 'zen'] },
  { id: 'editor.typewriter', text: '打字机模式', hint: '光标行保持居中', combo: 'Alt+Shift+Z', needsNote: true, keys: ['typewriter'] },
  // ── 4.7：命令面板必须提供"导出 PDF"，否则打印路径被 Ctrl+P 吃掉后无路可走 ──
  // 【第六十五轮】产物改为服务端排版的真 PDF（不再弹打印对话框）——
  // hint 同步改掉，否则面板里还写着 `window.print()`，与实际行为不符。
  { id: 'editor.exportPdf', text: '导出 PDF', hint: 'A4 版式，随笔记内容排版', needsNote: true, keys: ['pdf', 'print'] },
  /*
   * 【第五十五轮】两个"保真导出"动作（5.17.4）此前**只**出现在两处兜底 UI 里：
   * 编辑器状态栏的 error 态、顶部连接条的 quota 态 —— 都是"出问题了才出现"的
   * 按钮。于是功能可用但不可主动使用：想复制正文去别处粘贴，正常状态下无处可点。
   * 命令面板正是这类"低频但该有"的动作的行业归属（VS Code 的 Copy 类命令、
   * Obsidian 的 Copy note 同此）。
   */
  { id: 'note.copy', text: '复制正文', hint: '把 Markdown 原文复制到剪贴板', needsNote: true, keys: ['copy'] },
  { id: 'note.download', text: '下载 Markdown', hint: '保存为 <uid>.md', needsNote: true, keys: ['download', 'md', 'export'] },
  /*
   * 【第五十八轮】局部图谱入口（4.10「桌面入口 + 移动入口，无已实现但无处可点」）。
   *
   * 后端 `GET /api/graph?center=&depth=2` 一直可用，但前端 `view.graph` 只跳全图，
   * 于是"以某篇为中心看关联"这条能力没有任何入口 —— 而它恰恰是图谱最常用的用法
   * （Obsidian 的 Open local graph、Logseq 的节点视图都是这个位置）。
   *
   * 为什么放命令面板而不是给笔记页加一颗常驻按钮：这是低频动作，常驻会挤占标题栏；
   * 命令面板正是"低频但该有"的行业归属（与 note.copy / note.download 同一判断）。
   *
   * `keys` 刻意不与 `view.graph` 共用 `graph`：两条都命中时用户分不清哪条是全图，
   * 用 `local` / `neighbor` 让"想看本篇关系"的人有更准的词。
   */
  { id: 'note.graph', text: '在关系图谱中查看本篇', hint: '只看这篇及其两跳以内的关联', needsNote: true, keys: ['localgraph', 'local', 'neighbor'] },
  /*
   * ── 5.13「表格内编辑增强」：命令面板提供「新增列 / 删除行」──
   *
   * 方案书 3750 行明文要求入口就在命令面板，这是两条命令的**权威入口**。
   *
   * 【第三轮 · 桌面入口缺失】此前只有移动端底部抽屉能点到，桌面端无处可触 ——
   * 违反 4.10「桌面入口 + 移动入口，无『已实现但无处可点』」。
   *
   * **为什么不做成"常驻按钮"而是命令面板条目**（行业对照）：
   *   · Notion / Google Docs / Typora / VS Code 都不把表格**结构**命令放进主
   *     工具栏 —— 它们在右键菜单或命令面板里，只在表格上下文中出现；
   *   · Obsidian 的 Advanced Tables 走命令面板常驻，非表格上下文时执行会给
   *     一条通知而不是静默失败；
   *   · 本项目 4.4.2.2 已把"更多"下拉钉死为图片 / 表格两项，塞进上下文相关
   *     的结构命令会在非表格时变成一排死按钮。
   * 故取"命令面板常驻 + 上下文感知反馈"：常驻保证可发现性与键盘可达，
   * 光标不在表格内时由编辑器页回一条 Toast（见 NoteEditorView）。
   */
  { id: 'editor.tableAddColumn', text: '表格：新增列', hint: '光标需位于表格单元格内', needsNote: true, keys: ['table', 'column'] },
  { id: 'editor.tableRemoveRow', text: '表格：删除行', hint: '光标需位于表格单元格内', needsNote: true, keys: ['table', 'row'] },
  { id: 'security.password', text: '修改密码', hint: '会下线所有设备', keys: ['password', 'security'] },
  /* 【第 31 轮】登出从"只有脚手架页可达"变成常驻命令：命令面板是键盘党的
     唯一入口，缺了它就得"设置 → 安全 → 退出登录"点三次。 */
  { id: 'security.logout', text: '退出登录', hint: '清除本机登录状态，其它设备不受影响', keys: ['logout', 'signout', '退出', '登出'] },
  { id: 'shortcuts', text: '快捷键参考', hint: '查看与自定义键位', combo: 'Ctrl+/', keys: ['keybinding', 'shortcut'] },
]

const q = ref('')
const hits = ref<SearchItem[]>([])
const searching = ref(false)
const cursor = ref(0)
const inputEl = ref<HTMLInputElement | null>(null)
const boxEl = ref<HTMLElement | null>(null)

/** 当前是否在笔记页（决定编辑器类命令是否可执行）。 */
const inNote = computed(() => router.currentRoute.value.path.startsWith('/note/'))

const term0 = computed(() => q.value.trim().toLowerCase())

/**
 * 【第五十五轮】匹配打分（0 = 不匹配时返回 null）。
 *
 * 旧的实现是**纯子串**：`text.includes(term) || hint.includes(term)`。
 * 它有一个明显的失效面：用户打"每日"能搜到「每日笔记（今天）」，打"笔记"
 * 能搜到，但打"rqbz"或者"今天笔"就什么也搜不到 —— 而命令面板的行业口径
 * 是**模糊**匹配（VS Code 的 Quick Open、Obsidian、Raycast、Alfred 全部如此），
 * 因为它的使用场景就是"记不清确切名字，边打边收窄"。
 *
 * 打分档位（数值只是排序依据，不参与任何展示）：
 *   · 1000 `前缀命中`  —— 打"设置"命中「设置…」这类，最符合意图；
 *   · 700  子串命中    —— 越靠前越高（`- i`）；
 *   · 400  子序列命中  —— "今日笔"命中「每日**笔**记（**今日**…）」这种跨字匹配，
 *                        按间隔惩罚（间隔越大越不相关）。
 * 长度项（`- h.length * 0.1`）的作用是"短标题优先"：「复制正文」比
 * 「把 Markdown 原文复制到剪贴板」更像是用户在找的东西。
 */
function scoreOf(hay: string, term: string): number | null {
  if (!hay) return null
  const h = hay.toLowerCase()
  const i = h.indexOf(term)
  if (i === 0) return 1000 - h.length * 0.1
  if (i > 0) return 700 - i - h.length * 0.1
  let from = 0
  let gaps = 0
  let last = -1
  for (const ch of term) {
    const at = h.indexOf(ch, from)
    if (at < 0) return null
    if (last >= 0) gaps += at - last - 1
    last = at
    from = at + 1
  }
  return Math.max(50, 400 - gaps * 4 - h.length * 0.1)
}

/** 命令得分：标题 / 提示 / 别名三者取最高。 */
function commandScore(c: Command, term: string): number | null {
  let best: number | null = null
  for (const s of [c.text, c.hint, ...(c.keys ?? [])]) {
    const v = scoreOf(s, term)
    if (v !== null && (best === null || v > best)) best = v
  }
  return best
}

/** 笔记得分：标题为主；摘录命中要降权（正文里出现关键词远不如标题命中）。 */
function noteScore(title: string, excerpt: string, term: string): number | null {
  const t = scoreOf(title, term)
  const e = scoreOf(excerpt, term)
  const s = Math.max(t ?? -Infinity, e === null ? -Infinity : e - 260)
  return Number.isFinite(s) ? s : null
}

/** 命令行。`+25` 是"同分时命令先于笔记"的权重（与 VS Code 的分组偏好同口径）。 */
const commandRows = computed<Row[]>(() => {
  const term = term0.value
  const out: Row[] = []
  for (const c of COMMANDS) {
    const s = term ? commandScore(c, term) : 0
    if (s === null) continue
    out.push({
      kind: 'command' as const,
      id: c.id,
      text: c.text,
      hint: c.hint,
      combo: c.combo ?? '',
      score: s + 25,
      /*
       * 上下文不可用的命令**标灰但保留在列表里**（VS Code 的做法）：
       * 直接隐藏会让"有这条命令"这件事不可发现；标灰 + 执行时给一句
       * "先打开一篇笔记"（见 run）既保留了可达性，也解释了原因。
       */
      off: c.needsNote === true && !inNote.value,
    })
  }
  return out.sort((a, b) => b.score - a.score)
})

/** 无输入时补上"最近查看"（4.8：它是命令面板空态的标准内容）。 */
const recentRows = computed<Row[]>(() => {
  if (q.value.trim()) return []
  return recentNotes.value.slice(0, 8).map((n: RecentNote) => ({
    kind: 'note' as const,
    id: `note:${n.uid}`,
    text: n.title || '未命名笔记',
    hint: '最近查看',
    combo: '',
    score: 0,
  }))
})

const noteRows = computed<Row[]>(() => {
  const term = term0.value
  return hits.value
    .map((h) => ({
      kind: 'note' as const,
      id: `note:${h.uid}`,
      text: h.title || '未命名笔记',
      hint: h.excerpt ?? '',
      combo: '',
      score: term ? (noteScore(h.title ?? '', h.excerpt ?? '', term) ?? 0) : 0,
    }))
    .sort((a, b) => b.score - a.score)
})

/**
 * 【第五十五轮】分组渲染。
 *
 * 行业做法（VS Code / Obsidian / Linear / Raycast）都是**带段头的分组列表**，
 * 而不是把命令与笔记混在一串里靠灰色小字猜类型：段头让"这是命令"与
 * "这是笔记"在扫视时就分开，而 `hint` 那一列是逐行的补充说明，替代不了分组。
 *
 * `start` 是**该组第一行在扁平列表里的下标** —— 方向键与 Enter 用的仍是
 * 单一扁平 `cursor`（一个列表只有一个焦点位置），只是渲染时分行。
 */
interface Group {
  label: string
  rows: Row[]
  start: number
}
const groups = computed<Group[]>(() => {
  const out: Group[] = []
  let n = 0
  const push = (label: string, rows: Row[]): void => {
    if (rows.length === 0) return
    out.push({ label, rows, start: n })
    n += rows.length
  }
  push('命令', commandRows.value)
  push(term0.value ? '笔记' : '最近查看', term0.value ? noteRows.value : recentRows.value)
  return out
})

const all = computed<Row[]>(() => groups.value.flatMap((g) => g.rows))

watch(all, () => {
  if (cursor.value >= all.value.length) cursor.value = Math.max(0, all.value.length - 1)
})

/**
 * 方向键移动后把当前行滚进可视区。
 *
 * 面板最多能装约 10 行，而命令已有 30 条 —— 不做这一条时，按 ↓ 越过屏幕底部
 * 之后高亮就在可视区之外移动：用户只看到"高亮消失了"，回车执行的是看不见的
 * 那一行。`block: 'nearest'` 只在必要时滚动，不会每次都把当前行拽到顶部。
 */
watch(cursor, async () => {
  await nextTick()
  const el = boxEl.value?.querySelector<HTMLElement>('.cp-item.is-cursor')
  if (el && typeof el.scrollIntoView === 'function') el.scrollIntoView({ block: 'nearest' })
})

// ── 笔记搜索（按标题，200 ms 防抖，最多 8 条）───────────────────────────
let seq = 0
let timer: number | null = null

function schedule(): void {
  if (timer !== null) clearTimeout(timer)
  timer = window.setTimeout(() => {
    timer = null
    void runSearch()
  }, 200)
}

async function runSearch(): Promise<void> {
  const term = q.value.trim()
  if (!term) {
    hits.value = []
    searching.value = false
    return
  }
  const mine = ++seq
  searching.value = true
  try {
    const p = new URLSearchParams({ q: term, scope: 'title', offset: '0', limit: '8' })
    const r = await api.get<SearchResult>(`/api/search?${p.toString()}`, { full: true })
    if (mine !== seq) return
    hits.value = r.data ?? []
  } catch (e) {
    if (mine !== seq) return
    // 搜索失败不该让命令列表也消失：静默降级为"只有命令"。
    hits.value = []
    void e
  } finally {
    if (mine === seq) searching.value = false
  }
}

watch(q, () => {
  cursor.value = 0
  schedule()
})

// ── 模态框通用行为（4.12 / 4.13）──────────────────────────────────────
let prevFocus: HTMLElement | null = null
let prevOverflow = ''

function onKeydown(e: KeyboardEvent): void {
  if (e.key === 'Escape') {
    e.preventDefault()
    e.stopPropagation()
    emit('close')
    return
  }
  if (e.key === 'ArrowDown') {
    e.preventDefault()
    cursor.value = all.value.length ? (cursor.value + 1) % all.value.length : 0
    return
  }
  if (e.key === 'ArrowUp') {
    e.preventDefault()
    cursor.value = all.value.length ? (cursor.value - 1 + all.value.length) % all.value.length : 0
    return
  }
  if (e.key === 'Enter') {
    e.preventDefault()
    const row = all.value[cursor.value]
    if (row) void run(row)
    return
  }
  // 焦点陷阱（4.13：模态框焦点不逃逸）。单输入框场景下 Tab 只在框内循环。
  if (e.key === 'Tab' && boxEl.value) {
    const items = boxEl.value.querySelectorAll<HTMLElement>(
      'button, input, [tabindex]:not([tabindex="-1"])',
    )
    if (items.length === 0) return
    const first = items[0]
    const last = items[items.length - 1]
    if (!e.shiftKey && document.activeElement === last) {
      e.preventDefault()
      first.focus()
    } else if (e.shiftKey && document.activeElement === first) {
      e.preventDefault()
      last.focus()
    }
  }
}

watch(
  () => props.open,
  (v) => {
    if (v) {
      prevFocus = document.activeElement as HTMLElement | null
      prevOverflow = document.body.style.overflow
      document.body.style.overflow = 'hidden'
      document.addEventListener('keydown', onKeydown, true)
      q.value = ''
      hits.value = []
      cursor.value = 0
      void nextTick(() => inputEl.value?.focus())
    } else {
      document.removeEventListener('keydown', onKeydown, true)
      document.body.style.overflow = prevOverflow
      if (prevFocus && document.contains(prevFocus)) prevFocus.focus()
      prevFocus = null
    }
  },
  { immediate: true },
)

onBeforeUnmount(() => {
  document.removeEventListener('keydown', onKeydown, true)
  if (props.open) document.body.style.overflow = prevOverflow
  if (timer !== null) clearTimeout(timer)
})

// ── 执行 ──────────────────────────────────────────────────────────────

/**
 * 跨组件命令走**自定义事件**（与 `gnote:open-folder` 同一惯例）。
 *
 * 命令面板是根级模态框，它拿不到编辑器 / 外壳的实例引用；而把面板状态
 * 提升到全局只为让一个模态框能改它，会让"面板状态"多出一个写入方。
 */
function dispatch(id: string, detail?: Record<string, unknown>): void {
  window.dispatchEvent(new CustomEvent('gnote:command', { detail: { id, ...(detail ?? {}) } }))
}

async function run(row: Row): Promise<void> {
  emit('close')
  if (row.kind === 'note') {
    const uid = row.id.slice('note:'.length)
    if (uid) void router.push({ path: `/note/${uid}` })
    return
  }
  const cmd = COMMANDS.find((c) => c.id === row.id)
  if (cmd?.needsNote && !inNote.value) {
    // 4.12：不可用要给明确反馈，不能静默无反应。
    window.dispatchEvent(
      new CustomEvent('gnote:command', { detail: { id: 'toast', text: '先打开一篇笔记' } }),
    )
    return
  }
  switch (row.id) {
    /*
     * 快速访问六项 + 写作统计：**不在这里自己 push 路由**。
     *
     * 它们要做的远不止跳转：收件箱要先解析 `inbox_folder_id`、每日笔记要走
     * 幂等创建端点再切列表上下文、写作统计要落设置窗体的「写作」栏。
     * 那些逻辑都在外壳的 `onNavigate` 里（唯一真源）。面板复制一份必然漂移，
     * 故只发一条 `navigate` 命令，由外壳执行。
     */
    case 'quick.today':
    case 'quick.inbox':
    case 'quick.all':
    case 'quick.favorite':
    case 'quick.archived':
    case 'view.stats':
      dispatch('navigate', { key: row.id.slice(row.id.indexOf('.') + 1) })
      return
    case 'security.password':
      void router.push({ path: '/change-password' })
      return
    case 'security.logout':
      // 直接执行（命令面板本身就是"明确的意图"，再确认一次反而啰嗦）；
      // 失败时回一条 Toast，不整页跳转 —— 跳过去也会被守卫送回来。
      void logoutNow().catch((e: unknown) => {
        dispatch('toast', { text: e instanceof Error ? e.message : '退出登录失败，请重试' })
      })
      return
    case 'view.tasks':
      void router.push({ path: '/tasks' })
      return
    case 'view.kanban':
      void router.push({ path: '/tasks', query: { view: 'kanban' } })
      return
    case 'view.calendar':
      void router.push({ path: '/calendar' })
      return
    case 'view.graph':
      void router.push({ path: '/graph' })
      return
    case 'note.graph': {
      // `/note/:uid` 的第三段就是 uid；取不到就退回全图，不能跳到一个空中心。
      const uid = router.currentRoute.value.path.slice('/note/'.length).split('/')[0] ?? ''
      void router.push(uid ? { path: '/graph', query: { focus: uid } } : { path: '/graph' })
      return
    }
    case 'view.trash':
      void router.push({ path: '/trash' })
      return
    case 'view.tags':
      void router.push({ path: '/tags' })
      return
    case 'view.templates':
      void router.push({ path: '/templates' })
      return
    case 'view.attachments':
      void router.push({ path: '/attachments' })
      return
    case 'view.transfer':
      void router.push({ path: '/transfer' })
      return
    case 'info.outline':
      dispatch('info', { tab: 'outline' })
      return
    case 'info.outgoing':
      dispatch('info', { tab: 'outgoing' })
      return
    case 'info.backlinks':
      dispatch('info', { tab: 'backlinks' })
      return
    case 'info.mindmap':
      dispatch('info', { tab: 'mindmap' })
      return
    default:
      dispatch(row.id)
  }
}

/** 最近搜索词：点一下直接填进输入框（4.8：搜索面板未输入时展示，此处同口径）。 */
function useWord(w: string): void {
  q.value = w
  void runSearch()
}

const searchBusy = computed(() => searching.value)
</script>

<template>
  <Teleport to="body">
    <div v-if="open" class="cp-mask" @click="emit('close')">
      <div
        ref="boxEl"
        class="cp-box"
        role="dialog"
        aria-modal="true"
        aria-label="命令面板"
        @click.stop
      >
        <div class="cp-input-row">
          <Search :size="16" class="cp-ico" aria-hidden="true" />
          <!--
            combobox + listbox 是命令面板的标准 ARIA 组合（WAI-ARIA 1.2 的
            "Select-Only Combobox"）：焦点始终留在输入框，光标位置由
            `aria-activedescendant` 指向当前项。少了它，读屏用户听到的只是
            "文本框"，移动 ↑↓ 不会有任何播报。
          -->
          <input
            ref="inputEl"
            v-model="q"
            class="cp-input"
            type="text"
            role="combobox"
            aria-expanded="true"
            aria-controls="cp-list"
            :aria-activedescendant="all.length ? `cp-row-${cursor}` : undefined"
            placeholder="输入命令或笔记标题…"
            aria-label="搜索命令或笔记"
            autocomplete="off"
            spellcheck="false"
          />
          <span v-if="searchBusy" class="cp-busy" aria-hidden="true">…</span>
        </div>

        <!-- 最近搜索词（4.8：未输入时展示，最多 10 条中的前若干） -->
        <div v-if="!q.trim() && recentSearches.length" class="cp-words">
          <span class="cp-words-label">最近搜索</span>
          <button
            v-for="w in recentSearches.slice(0, 6)"
            :key="w"
            type="button"
            class="cp-word"
            @click="useWord(w)"
          >
            {{ w }}
          </button>
        </div>

        <!-- 分组渲染：段头是 `<li role="presentation">`，不参与 listbox 的选项集合。 -->
        <ul id="cp-list" class="cp-list" role="listbox" aria-label="命令与笔记">
          <li v-if="all.length === 0" class="cp-empty">没有匹配的命令或笔记</li>
          <template v-for="g in groups" :key="g.label">
            <li class="cp-group" role="presentation">{{ g.label }}</li>
            <li
              v-for="(r, i) in g.rows"
              :id="`cp-row-${g.start + i}`"
              :key="r.id"
              class="cp-item"
              :class="{ 'is-cursor': g.start + i === cursor, 'is-off': r.off }"
              role="option"
              :aria-selected="g.start + i === cursor ? 'true' : 'false'"
              :aria-disabled="r.off ? 'true' : undefined"
              @mouseenter="cursor = g.start + i"
              @click="run(r)"
            >
              <FileText v-if="r.kind === 'note'" :size="15" class="cp-ico" aria-hidden="true" />
              <Clock v-else :size="15" class="cp-ico" aria-hidden="true" />
              <span class="cp-text">{{ r.text }}</span>
              <span class="cp-hint">{{ r.off ? '需先打开一篇笔记' : r.hint }}</span>
              <span v-if="r.combo" class="cp-kbd">{{ prettyCombo(r.combo) }}</span>
              <CornerDownLeft
                v-if="g.start + i === cursor"
                :size="14"
                class="cp-enter"
                aria-hidden="true"
              />
            </li>
          </template>
        </ul>

        <p class="cp-foot">↑↓ 选择 · Enter 执行 · Esc 关闭</p>
      </div>
    </div>
  </Teleport>
</template>

<style scoped>
.cp-mask {
  position: fixed;
  inset: 0;
  z-index: var(--z-modal, 1000);
  display: flex;
  align-items: flex-start;
  justify-content: center;
  padding: 10vh 16px 16px;
  /* 全站唯一的模态遮罩色（tokens.css）。纯 alpha，不含模糊。 */
  background: var(--scrim, rgb(0 0 0 / 45%));
}
.cp-box {
  display: flex;
  flex-direction: column;
  width: min(620px, 100%);
  max-height: calc(100dvh - 16vh - 16px);
  background: var(--c-bg);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-lg);
  box-shadow: var(--shadow-3);
  overflow: hidden;
}
.cp-input-row {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 12px 14px;
  border-bottom: 1px solid var(--c-border);
}
.cp-ico {
  flex: 0 0 auto;
  color: var(--c-muted);
}
.cp-input {
  flex: 1 1 auto;
  min-width: 0;
  border: 0;
  background: transparent;
  color: var(--c-text);
  font-size: var(--fs-14);
  outline: none;
}
.cp-busy {
  flex: 0 0 auto;
  color: var(--c-muted);
  font-size: var(--fs-12);
}
.cp-words {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
  padding: 8px 14px;
  border-bottom: 1px solid var(--c-border);
}
.cp-words-label {
  font-size: var(--fs-12);
  color: var(--c-muted);
}
.cp-word {
  border: 1px solid var(--c-border);
  background: transparent;
  color: var(--c-muted);
  border-radius: 999px;
  padding: 2px 10px;
  font-size: var(--fs-12);
  cursor: pointer;
}
.cp-word:hover {
  background: var(--c-hover);
  color: var(--c-text);
}
.cp-list {
  flex: 1 1 auto;
  min-height: 0;
  margin: 0;
  padding: 6px;
  list-style: none;
  overflow-y: auto;
  overscroll-behavior: contain;
}
.cp-empty {
  padding: 16px 10px;
  font-size: var(--fs-14);
  color: var(--c-muted);
}
/* 段头：比行更小、更淡、不可点（`role="presentation"`）。 */
.cp-group {
  padding: 8px 10px 4px;
  font-size: var(--fs-12);
  color: var(--c-muted);
  letter-spacing: 0.04em;
}
/*
 * 上下文不可用（需要先打开一篇笔记）。**不隐藏**：VS Code 对不可用命令同样
 * 保留在列表里并置灰 —— 隐藏会让"这条命令存在"这件事不可发现。
 */
.cp-item.is-off {
  opacity: 0.55;
}
.cp-item {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 8px 10px;
  border-radius: var(--radius-sm);
  cursor: pointer;
}
.cp-item.is-cursor {
  background: var(--c-selected-soft);
}
.cp-text {
  flex: 0 0 auto;
  font-size: var(--fs-14);
  color: var(--c-text);
}
.cp-hint {
  flex: 1 1 auto;
  min-width: 0;
  font-size: var(--fs-12);
  color: var(--c-muted);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.cp-kbd {
  flex: 0 0 auto;
  font-size: var(--fs-12);
  color: var(--c-muted);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-xs);
  padding: 1px 6px;
}
.cp-enter {
  flex: 0 0 auto;
  color: var(--c-muted);
}
.cp-foot {
  margin: 0;
  padding: 8px 14px;
  border-top: 1px solid var(--c-border);
  font-size: var(--fs-12);
  color: var(--c-muted);
}
</style>
