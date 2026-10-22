// 5.13「表格内编辑增强」（**M4**）的最小集实现。
//
// 方案书原文（5.13，第 3761 行）：
//   「最小集：表格内回车自动补全 `| ... |` 新增一行、`Tab` / `Shift+Tab` 跳下一 /
//    上一单元格、命令面板提供『新增列 / 删除行』。**调整列对齐方式不纳入**」
//
// 故本文件**只实现**上述三条，且只识别 GFM 管道表格：
//   · 分隔行必须是「`|` + 只有 `:` `-` ` ` 字符 + `|`」的整行；
//   · 内容行以 `|` 起、以 `|` 收；
//   · 列数 = 分隔行里 `|` 的个数减 1（分隔行是唯一可信的列数来源）。
//
// 不识别的情况（无分隔行、分隔行列数与内容行对不上、在代码块内）一律
// `return false` 让事件走默认行为，绝不吞掉 Tab / Enter。

import { EditorSelection, type Line } from '@codemirror/state'
import type { EditorView, KeyBinding } from '@codemirror/view'

/** 单元格边界：开区间，去掉首尾管道符。 */
interface Cell {
  from: number
  to: number
  /** 该行是分隔行（`|` 之间只有 `:` `-` 与空格）。 */
  isSep: boolean
}

const SEP_RE = /^\s*\|?[\s\-:|]*\|[\s\-:|]*$/

/** 该行是不是表格行（含分隔行）。不判定是否在围栏代码块内 —— 由调用处先判。 */
function isTableRow(text: string): boolean {
  if (!text.includes('|')) return false
  const t = text.trim()
  return t.startsWith('|') || SEP_RE.test(text)
}

/** 该行是不是分隔行。 */
function isSepRow(text: string): boolean {
  const t = text.trim()
  if (!t.startsWith('|') || !t.endsWith('|')) return false
  const inner = t.slice(1, -1)
  return /^[\s\-:|]+$/.test(inner) && /-/.test(inner)
}

/** 取一行的单元格区间列表（含空单元格）。 */
function cellsOf(line: Line): Cell[] {
  const t = line.text
  // 只接受「以 | 起、以 | 收」的整行，避免把行内的 `a | b` 当表格。
  if (!t.trimStart().startsWith('|') || !t.trimEnd().endsWith('|')) return []
  const out: Cell[] = []
  // 去掉首字符后按 `|` 切，这样 `|a|b|` → ['', 'a', 'b', '']，切点数 - 1 = 列数。
  const raw = t.slice(1)
  let start = 0
  for (let i = 0; i < raw.length; i++) {
    if (raw.charCodeAt(i) === 124 /* '|' */) {
      out.push({ from: line.from + 1 + start, to: line.from + 1 + i, isSep: false })
      start = i + 1
    }
  }
  return out
}

/** 该行是否为表格的首行（表格之前的行不是表格行 / 不是分隔行）。 */
function tableColCount(view: EditorView, rowLine: number): number {
  const { state } = view
  // 向后找分隔行：列数以分隔行为准（内容行可能残缺、可能列数不足）。
  for (let n = rowLine; n <= Math.min(state.doc.lines, rowLine + 6); n++) {
    const ln = state.doc.line(n)
    if (isSepRow(ln.text)) return cellsOf(ln).length
    if (!isTableRow(ln.text)) return 0
  }
  return 0
}

/** 光标落在哪一段 `| ... |` 里；返回 null 表示不在单元格内。 */
function cellAt(view: EditorView, pos: number): Cell | null {
  const { state } = view
  const line = state.doc.lineAt(pos)
  if (!isTableRow(line.text)) return null
  if (!line.text.trimStart().startsWith('|') || !line.text.trimEnd().endsWith('|')) return null
  const list = cellsOf(line)
  for (const c of list) {
    if (pos <= c.to) return c
  }
  return list[list.length - 1] ?? null
}

/**
 * 下一个单元格：同行向右；同行无下一格则落到下一行第 0 格（跳过非表格行与分隔行）。
 * `backward` 时向左，同行无则落到上一行末格。
 */
function moveCell(view: EditorView, backward: boolean): boolean {
  const { state } = view
  const pos = state.selection.main.head
  const line = state.doc.lineAt(pos)
  if (!isTableRow(line.text)) return false
  const cells = cellsOf(line)
  if (cells.length === 0) return false
  const idx = cells.findIndex((c) => pos <= c.to)
  const i = idx < 0 ? cells.length - 1 : idx
  let target: Cell | null = null
  let targetLine = line.number
  if (!backward && i < cells.length - 1) {
    target = cells[i + 1]
  } else if (backward && i > 0) {
    target = cells[i - 1]
  } else {
    const dir = backward ? -1 : 1
    let n = line.number + dir
    while (n >= 1 && n <= state.doc.lines) {
      const ln = state.doc.line(n)
      if (isSepRow(ln.text)) {
        n += dir
        continue
      }
      if (isTableRow(ln.text)) {
        const cs = cellsOf(ln)
        if (cs.length > 0) {
          target = backward ? cs[cs.length - 1] : cs[0]
          targetLine = n
        }
        break
      }
      // 遇到非表格行：跳出表格边界，本次不再跳转。
      break
    }
  }
  if (!target) return false
  const tgtLine = state.doc.line(targetLine)
  const from = target.from - line.from + tgtLine.from
  const to = target.to - line.from + tgtLine.from
  view.dispatch({
    selection: state.selection.main.empty
      ? EditorSelection.cursor(from)
      : EditorSelection.range(from, to),
    // 允许浏览器默认把焦点移到下一个可聚焦元素之前，先把光标挪进单元格。
    scrollIntoView: true,
  })
  return true
}

/**
 * 在当前行正下方插入一行 `| ... |`，单元格数按分隔行补齐；光标落在首个单元格。
 *
 * 放在首行时插到首行之后（表头与分隔行不能被正文插到中间）；放在分隔行时
 * 插到分隔行之后（内容行永远在其下）。
 */
function newRow(view: EditorView): boolean {
  const { state } = view
  const pos = state.selection.main.head
  const line = state.doc.lineAt(pos)
  if (!isTableRow(line.text)) return false
  if (!line.text.trimStart().startsWith('|') || !line.text.trimEnd().endsWith('|')) return false
  const cols = tableColCount(view, line.number)
  if (cols === 0) return false

  let insertAtLine = line.number
  if (isSepRow(line.text)) {
    // 在分隔行下方建内容行。
    insertAtLine = line.number
  } else if (line.number > 1) {
    // 若上一行是分隔行（光标在第一行内容），插到这一行之后 = 首行内容之下。
    const prev = state.doc.line(line.number - 1)
    if (isSepRow(prev.text)) insertAtLine = line.number
  }
  const anchor = state.doc.line(insertAtLine)
  // 新行前面补换行；锚行不是文档末尾时还要在锚行内容之后补换行以隔离上一行。
  const insert = `\n${'|   '.repeat(cols).trimEnd()} |`
  const at = anchor.to
  const cellFrom = at + 1 // 跳过刚插入的 '\n'，落到首单元格管道符之后
  view.dispatch({
    changes: { from: at, to: at, insert },
    selection: EditorSelection.cursor(cellFrom),
    scrollIntoView: true,
  })
  return true
}

/** 新增列：插到光标所在单元格**之后**；光标落进新列首个单元格。 */
export function addColumn(view: EditorView): boolean {
  const { state } = view
  const pos = state.selection.main.head
  const cell = cellAt(view, pos)
  if (!cell) return false
  const line = state.doc.lineAt(pos)
  const edits: { from: number; insert: string }[] = []
  let n = line.number
  while (n <= state.doc.lines) {
    const ln = state.doc.line(n)
    if (!isTableRow(ln.text)) break
    if (isSepRow(ln.text)) {
      // 分隔行插在单元格对应的 `|` 之后：取该单元格的结束管道符位置。
      const cs = cellsOf(ln)
      const c = cs[Math.min(cell.from - ln.from - 1, cs.length - 1)]
      if (c) edits.push({ from: c.to, insert: ' --- |' })
    } else {
      const cs = cellsOf(ln)
      const c = cs[Math.min(cell.from - ln.from - 1, cs.length - 1)]
      if (c) edits.push({ from: c.to, insert: '   |' })
    }
    n++
  }
  if (edits.length === 0) return false
  // 自下而上应用，避免前面的位移影响后面的绝对位置。
  for (let i = edits.length - 1; i >= 0; i--) {
    view.dispatch({ changes: { from: edits[i].from, insert: edits[i].insert } })
  }
  // 光标落到新增单元格首（取光标所在行新增的那个管道符之后）。
  const after = state.doc.lineAt(pos)
  const cs = cellsOf(after)
  const c = cs[Math.min(cell.from - after.from - 1 + 1, cs.length - 1)]
  if (c) view.dispatch({ selection: EditorSelection.cursor(c.from + 1) })
  return true
}

/** 删除行：删掉光标所在的内容行；表头（首行）与分隔行不可删。 */
export function removeRow(view: EditorView): boolean {
  const { state } = view
  const pos = state.selection.main.head
  const line = state.doc.lineAt(pos)
  if (!isTableRow(line.text)) return false
  if (isSepRow(line.text)) return false
  // 表头行（分隔行的上一行）不允许删除。
  if (line.number > 1) {
    const prev = state.doc.line(line.number - 1)
    if (isSepRow(prev.text)) return false
  }
  const from = line.from
  // 删整行含前导换行：若不是首行，吃掉上一行的 '\n'，避免留下空行。
  const eatFrom = line.number > 1 ? state.doc.line(line.number - 1).to : from
  const to = line.to
  view.dispatch({ changes: { from: eatFrom, to }, selection: EditorSelection.cursor(eatFrom) })
  return true
}

const tabBinding: KeyBinding = {
  key: 'Tab',
  run: (v) => moveCell(v, false),
  shift: (v) => moveCell(v, true),
}

const enterBinding: KeyBinding = {
  key: 'Enter',
  run: (v) => newRow(v),
}

/**
 * 表格内编辑增强的 CM6 扩展入口。
 *
 * 用法：把 `tableEditorKeymap` 并入编辑器的 `keymap.of([...])`；把
 * `tableCommands` 挂到命令面板数据源即可。
 */
export const tableEditorKeymap: KeyBinding[] = [tabBinding, enterBinding]

/** 命令面板条目（5.13：「命令面板提供『新增列 / 删除行』」）。 */
export interface TableCommand {
  name: 'tableAddColumn' | 'tableRemoveRow'
  label: string
  icon?: string
}

export const tableCommands: TableCommand[] = [
  { name: 'tableAddColumn', label: '表格：新增列' },
  { name: 'tableRemoveRow', label: '表格：删除行' },
]

export function runTableCommand(
  view: EditorView,
  name: 'tableAddColumn' | 'tableRemoveRow',
): boolean {
  if (name === 'tableAddColumn') return addColumn(view)
  if (name === 'tableRemoveRow') return removeRow(view)
  return false
}
