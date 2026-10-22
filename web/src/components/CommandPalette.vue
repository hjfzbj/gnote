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
}

/** 命令定义。`combo` 只用于展示，真正派发由全局键位体系负责。 */
interface Command {
  id: string
  text: string
  hint: string
  combo?: string
  /** 需要一篇已打开的笔记才可用（编辑器类命令）。 */
  needsNote?: boolean
}

const COMMANDS: Command[] = [
  { id: 'note.new', text: '新建笔记', hint: '在当前文件夹下新建', combo: 'Alt+N' },
  { id: 'capture', text: '快速捕获', hint: '极简输入框，保存至收件箱', combo: 'Alt+Q' },
  { id: 'search', text: '搜索笔记', hint: '按标题或全文搜索', combo: 'Ctrl+K' },
  { id: 'view.tasks', text: '打开任务视图', hint: '全部待办' },
  { id: 'view.kanban', text: '打开看板', hint: '按分组分列' },
  { id: 'view.calendar', text: '打开日历', hint: '按月的每日笔记' },
  { id: 'view.graph', text: '打开关系图谱', hint: '笔记间的链接' },
  { id: 'view.trash', text: '打开回收站', hint: 'N 天后自动清理' },
  { id: 'view.tags', text: '标签管理', hint: '重命名 / 改色 / 删除' },
  { id: 'view.templates', text: '模板管理', hint: '新建 / 编辑模板' },
  { id: 'view.attachments', text: '附件管理', hint: '占用空间与待清理队列' },
  { id: 'view.transfer', text: '导入 / 导出', hint: 'ZIP / Markdown' },
  { id: 'settings', text: '打开设置', hint: '主题、快捷键、备份等' },
  // ── 4.4.3.2 四个可搜索动作（信息面板的键盘可达路径）──
  { id: 'info.outline', text: '显示大纲', hint: '本篇的标题结构', needsNote: true },
  { id: 'info.outgoing', text: '显示出链', hint: '本篇链接到哪些笔记', needsNote: true },
  { id: 'info.backlinks', text: '显示反向链接', hint: '哪些笔记链接到本篇', needsNote: true },
  // 提示文案里**不准写**该渲染库的字面名：首屏闸门是纯文本正则扫描首屏闭包，
  // 这个字符串会被内联进首屏 chunk 而误判成"整包被打进首屏"（与 GraphView
  // 里 cytoscape 那次同源）。功能不受影响，故只改措辞。
  { id: 'info.mindmap', text: '显示思维导图', hint: '导图渲染', needsNote: true },
  // ── 编辑器命令 ──
  { id: 'editor.preview', text: '切换编辑 / 预览', hint: '两态互换', combo: 'Ctrl+Shift+M', needsNote: true },
  { id: 'editor.focus', text: '专注模式', hint: '隐藏工具栏与状态栏', combo: 'Alt+Z', needsNote: true },
  { id: 'editor.typewriter', text: '打字机模式', hint: '光标行保持居中', combo: 'Alt+Shift+Z', needsNote: true },
  // ── 4.7：命令面板必须提供"导出 PDF"，否则打印路径被 Ctrl+P 吃掉后无路可走 ──
  { id: 'editor.exportPdf', text: '导出 PDF', hint: 'window.print()', needsNote: true },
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
  { id: 'editor.tableAddColumn', text: '表格：新增列', hint: '光标需位于表格单元格内', needsNote: true },
  { id: 'editor.tableRemoveRow', text: '表格：删除行', hint: '光标需位于表格单元格内', needsNote: true },
  { id: 'shortcuts', text: '快捷键参考', hint: '查看与自定义键位', combo: 'Ctrl+/' },
]

const q = ref('')
const hits = ref<SearchItem[]>([])
const searching = ref(false)
const cursor = ref(0)
const inputEl = ref<HTMLInputElement | null>(null)
const boxEl = ref<HTMLElement | null>(null)

/** 当前是否在笔记页（决定编辑器类命令是否可执行）。 */
const inNote = computed(() => router.currentRoute.value.path.startsWith('/note/'))

const commandRows = computed<Row[]>(() => {
  const term = q.value.trim().toLowerCase()
  return COMMANDS.filter((c) => {
    if (!term) return true
    return c.text.toLowerCase().includes(term) || c.hint.toLowerCase().includes(term)
  }).map((c) => ({
    kind: 'command' as const,
    id: c.id,
    text: c.text,
    hint: c.hint,
    combo: c.combo ?? '',
  }))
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
  }))
})

const noteRows = computed<Row[]>(() =>
  hits.value.map((h) => ({
    kind: 'note' as const,
    id: `note:${h.uid}`,
    text: h.title || '未命名笔记',
    hint: h.excerpt ?? '',
    combo: '',
  })),
)

const all = computed<Row[]>(() => [...commandRows.value, ...noteRows.value, ...recentRows.value])

watch(all, () => {
  if (cursor.value >= all.value.length) cursor.value = Math.max(0, all.value.length - 1)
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
          <input
            ref="inputEl"
            v-model="q"
            class="cp-input"
            type="text"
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

        <ul class="cp-list" role="listbox" aria-label="命令与笔记">
          <li v-if="all.length === 0" class="cp-empty">没有匹配的命令或笔记</li>
          <li
            v-for="(r, i) in all"
            :key="r.id"
            class="cp-item"
            :class="{ 'is-cursor': i === cursor }"
            role="option"
            :aria-selected="i === cursor ? 'true' : 'false'"
            @mouseenter="cursor = i"
            @click="run(r)"
          >
            <FileText v-if="r.kind === 'note'" :size="15" class="cp-ico" aria-hidden="true" />
            <Clock v-else :size="15" class="cp-ico" aria-hidden="true" />
            <span class="cp-text">{{ r.text }}</span>
            <span class="cp-hint">{{ r.hint }}</span>
            <span v-if="r.combo" class="cp-kbd">{{ prettyCombo(r.combo) }}</span>
            <CornerDownLeft
              v-if="i === cursor"
              :size="14"
              class="cp-enter"
              aria-hidden="true"
            />
          </li>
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
  background: rgba(0, 0, 0, 0.45);
}
.cp-box {
  display: flex;
  flex-direction: column;
  width: min(620px, 100%);
  max-height: calc(100dvh - 16vh - 16px);
  background: var(--c-bg);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-lg);
  box-shadow: 0 12px 32px rgba(0, 0, 0, 0.28);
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
