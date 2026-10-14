// 4.4.2.2 工具栏命令。
//
// 方案书硬性要求：**按钮只复用已定义的命令，不新增渲染逻辑**；且"进更多下拉"
// 的只有图片与表格两项（使用频率显著低于前 12 个）。故这里是纯文本变换，
// 不碰渲染管线、不引入 markdown 序列化库 —— 改的是源码行本身。
//
// 实现要点：所有命令都作用于 `EditorView` 的**当前选区**，空选区时插入占位并
// 把占位选中（否则用户点了加粗还得手动把占位删掉，等于没做）。
//
// 【第七轮】行级命令（标题 / 列表 / 任务）此前**只 dispatch 了 changes，
// 没有显式给 selection**：
//
//   ① 光标在行首时（最典型的用法：空行上点"无序列表"），CM6 的默认映射把
//      它留在插入内容**之前** —— `- ` 插进去了，光标却在 `- ` 左边。屏幕上
//      看不出光标跟着走，用户只能手动按右方向键（用户实测：「出现 - 后，
//      光标按理应该停在 - 的右边空一格，结果光标仍然回到之前的位置」）。
//   ② 有序列表给每一行插的都是字面常量 `1. `，三行同显 1./1./1.
//      （用户实测：「点击有序列表，三行变成了都是 1. 的序号」）。
//
// 本版把三个行级命令统一到 `applyLineEdits`：**位移与新光标都自己算**，
// 不再依赖 CM6 的默认映射（默认映射只对"光标在行末"恰好正确，所以前几轮的
// 回归测试全绿却没修到 —— 牢笼没覆盖行首）。

import { EditorSelection, type Line } from '@codemirror/state'
import type { EditorView } from '@codemirror/view'

/**
 * 4.4.2.2 的 17 个命令。
 *
 * 标题由单一 `heading` 扩为 `heading1..4`：4.4.2.2 规定常驻**恰好 12 个按钮**、
 * "更多"下拉**恰好 2 项**，所以多出来的三档既不能占第 13 个按钮位、也不能塞进
 * "更多"；工具栏的标题按钮改为**下拉**（仍是那一个按钮位），展开后有 4 档。
 */
export type CommandName =
  | 'bold'
  | 'italic'
  | 'strike'
  | 'highlight'
  | 'heading1'
  | 'heading2'
  | 'heading3'
  | 'heading4'
  | 'bullet'
  | 'ordered'
  | 'task'
  | 'quote'
  | 'inlineCode'
  | 'codeBlock'
  | 'link'
  | 'image'
  | 'table'

/**
 * 行内包裹：`**粗体**` / `*斜体*` / `~~删除线~~` / `==高亮==` / `` `行内代码` ``。
 *
 * 取消包裹的判定同时看**两侧**：只判一侧会把 `**a**` 变成 `****a**`，
 * 而用户看到的是"又加了一层"，反复点击越叠越多。
 */
export function toggleWrap(view: EditorView, marker: string): void {
  const { state } = view
  view.dispatch(
    state.changeByRange((range) => {
      const before = state.sliceDoc(Math.max(0, range.from - marker.length), range.from)
      const after = state.sliceDoc(range.to, Math.min(state.doc.length, range.to + marker.length))
      if (before === marker && after === marker) {
        return {
          changes: [
            { from: range.from - marker.length, to: range.from },
            { from: range.to, to: range.to + marker.length },
          ],
          range: EditorSelection.range(range.from - marker.length, range.to - marker.length),
        }
      }
      if (range.from === range.to) {
        const ph = '文本'
        return {
          changes: { from: range.from, insert: marker + ph + marker },
          range: EditorSelection.range(
            range.from + marker.length,
            range.from + marker.length + ph.length,
          ),
        }
      }
      return {
        changes: [
          { from: range.from, insert: marker },
          { from: range.to, insert: marker },
        ],
        range: EditorSelection.range(range.from + marker.length, range.to + marker.length),
      }
    }),
  )
  view.focus()
}

// ── 行级变换的统一出口 ────────────────────────────────────────────────

/**
 * 一条"行前缀替换"：`[from, to)` → `insert`，其中 `from` 恒为该行行首。
 *
 * 标题 / 列表 / 任务三个命令都只改**行首标记**，正文原样保留。此前标题是
 * 整行替换（`{from: l.from, to: l.to}`），代价除了光标之外还有一个：`#abc`
 * 这种漏写空格的写法会被 `#{1,6}\s+` 漏匹配，点了 H2 变成 `## #abc`。
 */
interface LineEdit {
  from: number
  to: number
  insert: string
}

/** `changes` 与 `selection` 一起算出来了，调用方不必再关心 CM6 怎么映射。 */
function applyLineEdits(view: EditorView, lines: Line[], edits: LineEdit[]): void {
  const { state } = view
  const range = state.selection.main

  // 每行的位移表。`base` / `after` 分别是该行**之前** / **之后**的累计位移，
  // `newPrefixTo` 是新标记的终点（光标在标记区间内时就落在这里）。
  interface Row {
    lineFrom: number
    lineTo: number
    prefixTo: number
    base: number
    after: number
    newPrefixTo: number
  }
  const rows: Row[] = []
  let off = 0
  for (let i = 0; i < edits.length; i++) {
    const line = lines[i]
    const newLen = edits[i].insert.length
    rows.push({
      lineFrom: line.from,
      lineTo: line.to,
      prefixTo: edits[i].to,
      base: off,
      after: off + newLen - (edits[i].to - edits[i].from),
      newPrefixTo: line.from + off + newLen,
    })
    off = rows[rows.length - 1].after
  }

  /**
   * 位置映射（三条规则，行为可预测、可单测）：
   *
   *   · 落在旧标记区间内（含"光标就在行首"）→ 挪到**新标记之后**。这条就是
   *     用户要的"光标停在 `- ` 右边"；由于 `p == prefixTo` 两种算法同值，
   *     整个映射是单调不减的，选区不会前后颠倒。
   *   · 落在旧标记之后（正文或行末）        → 按本行净位移平移，相对列位不变；
   *   · 落在这些行之外                      → 按总位移平移。
   */
  const map = (p: number): number => {
    for (const r of rows) {
      if (p < r.lineFrom) return p + r.base
      if (p < r.prefixTo) return r.newPrefixTo
      if (p <= r.lineTo) return p + r.after
    }
    return p + off
  }

  const from = map(range.from)
  view.dispatch({
    changes: edits,
    selection: range.empty ? EditorSelection.cursor(from) : EditorSelection.range(from, map(range.to)),
  })
  view.focus()
}

/** 取选区覆盖到的所有行（空选区即光标所在行）。 */
function selectedLines(view: EditorView): Line[] {
  const { state } = view
  const range = state.selection.main
  const a = state.doc.lineAt(range.from).number
  const b = state.doc.lineAt(range.to).number
  const out: Line[] = []
  for (let n = a; n <= b; n++) out.push(state.doc.line(n))
  return out
}

/**
 * 列表 / 引用前缀（含缩进）。命中长度就是"要被换掉的那一段"，后面的正文
 * 一个字都不动 —— 换标记（`- ` → `1. `）因此不会碰正文。
 */
const RE_LIST_PREFIX = /^([ \t]*)(?:[-*+]|\d{1,9}[.)])[ \t]+/
const RE_BULLET_PREFIX = /^([ \t]*)[-*+][ \t]+/
const RE_ORDERED_PREFIX = /^([ \t]*)\d{1,9}[.)][ \t]+/
const RE_QUOTE_PREFIX = /^([ \t]*)>[ \t]*/

interface BlockSpec {
  /** 命中 = 该行**已经是这种块**（点第二次的语义由此判定为"取消"）。 */
  own: RegExp
  /** 命中 = 该行有可复用的前缀。列表之间互相**换标记**，不叠加、不先删。 */
  any: RegExp
  /** 生成第 i 行的新标记（`indent` 是旧前缀的缩进，缺省为空）。 */
  make: (i: number, indent: string) => string
}

function toggleBlocks(view: EditorView, spec: BlockSpec): void {
  const lines = selectedLines(view)
  const old = lines.map((l) => spec.any.exec(l.text)?.[0] ?? '')
  const allOwn = lines.every((l) => spec.own.test(l.text))
  const edits: LineEdit[] = lines.map((l, i) => ({
    from: l.from,
    to: l.from + old[i].length,
    insert: allOwn ? '' : spec.make(i, spec.any.exec(lines[i].text)?.[1] ?? ''),
  }))
  applyLineEdits(view, lines, edits)
}

/**
 * 标题：在行首加 / 去 `#`。
 *
 * 已是该级别时**再次点击即取消**（切回正文）—— 否则用户想把标题改回正文
 * 只能手动删 `#`，而工具栏里并没有"正文"这一档。
 */
export function toggleHeading(view: EditorView, level: number): void {
  const lv = Math.min(6, Math.max(1, level))
  const want = '#'.repeat(lv)
  const lines = selectedLines(view)
  //
  // 两个口径要分开看：
  //   · `RE_HASH_RUN` 决定**替换掉哪一段**（含后面的空格），以便补空格、换档；
  //   · `RE_REAL_LEVEL` 决定**算不算已经是某级标题** —— 必须 `#` 后接空格或行尾。
  //     `#abc` 在 CommonMark 里是普通段落（渲染出来就是字面量 `#abc`），把它当成
  //     "已经是 H1" 会让第一次点击变成删除；认作普通行文后点击 H1 得到 `# abc`，
  //     既没有丢字也没有叠出第二个 `#`。
  const run = lines.map((l) => RE_HASH_RUN.exec(l.text)?.[0] ?? '')
  const allSame = lines.every((l) => levelOf(l.text) === lv)
  applyLineEdits(
    view,
    lines,
    lines.map((l, i) => ({
      from: l.from,
      to: l.from + run[i].length,
      insert: allSame ? '' : `${want} `,
    })),
  )
}

const RE_HASH_RUN = /^#{1,6}[ \t]*/
const RE_REAL_LEVEL = /^#{1,6}(?:[ \t]+|$)/

/** 该行真正的标题级别（0 = 不是标题）。 */
function levelOf(text: string): number {
  const m = RE_REAL_LEVEL.exec(text)
  return m ? (/#{1,6}/.exec(m[0])?.[0].length ?? 0) : 0
}

/** 无序列表：`- `。已是 `- ` 再点一次即褪回纯文本。 */
export function toggleBullet(view: EditorView): void {
  toggleBlocks(view, {
    own: RE_BULLET_PREFIX,
    any: RE_LIST_PREFIX,
    make: (_i, indent) => `${indent}- `,
  })
}

/**
 * 有序列表：`1. ` `2. ` `3. ` …
 *
 * 每一行都用字面量 `1. ` 是不行的：渲染器虽然会按 CommonMark 自动重排成
 * 1/2/3，但**源码**里三行都是 `1. `，用户改顺序、插行、导出后都会和预期不符
 * （用户实测的三行同显 `1.` 即此）。故逐行递增编号。
 *
 * 起始号**沿用首行已有编号**：手写 `5.` 通常意味着"接着上一段数"，强行归 1
 * 会把用户的语义改掉。
 */
export function toggleOrdered(view: EditorView): void {
  const lines = selectedLines(view)
  const first = RE_ORDERED_PREFIX.exec(lines[0].text)
  const start = first ? Number(/\d{1,9}/.exec(first[0])?.[0] ?? '1') : 1
  toggleBlocks(view, {
    own: RE_ORDERED_PREFIX,
    any: RE_LIST_PREFIX,
    make: (i, indent) => `${indent}${start + i}. `,
  })
}

/**
 * 引用：`> `。
 *
 * `any` 只认引用自身而不是列表前缀：引用套列表（`- > q`）是有意义的嵌套，
 * 点了引用就把 `- ` 吃掉会丢结构。列表之间则相反 —— 换标记才符合预期。
 */
export function toggleQuote(view: EditorView): void {
  toggleBlocks(view, {
    own: RE_QUOTE_PREFIX,
    any: RE_QUOTE_PREFIX,
    make: (_i, indent) => `${indent}> `,
  })
}

/**
 * 任务列表：`- [ ]` ↔ `- [x]`。
 *
 * 与上面三种分开实现：任务项的三态（无 → 未勾选 → 已勾选）无法用
 * "全都有前缀就去掉"这一条规则表达 —— 那样第二次点击会把整行变回普通文本，
 * 用户的勾选直接丢失。
 */
export function toggleTask(view: EditorView): void {
  const lines = selectedLines(view)
  const re = /^(\s*)(?:[-*+]|\d{1,9}[.)])\s+\[([ xX])\]\s+/
  const allTask = lines.every((l) => re.test(l.text))
  const allDone = allTask && lines.every((l) => (re.exec(l.text)?.[2] ?? ' ') !== ' ')
  applyLineEdits(
    view,
    lines,
    lines.map((l) => {
      const m = re.exec(l.text)
      if (!m) return { from: l.from, to: l.from, insert: '- [ ] ' }
      return {
        from: l.from,
        to: l.from + m[0].length,
        insert: allDone ? `${m[1]}- [ ] ` : `${m[1]}- [x] `,
      }
    }),
  )
}

/** 代码块：以 ``` 包裹选区；已是代码块则解除。 */
export function toggleCodeBlock(view: EditorView): void {
  const { state } = view
  const lines = selectedLines(view)
  const first = lines[0]
  const last = lines[lines.length - 1]
  const isFenced =
    lines.length >= 2 &&
    /^```/.test(first.text.trim()) &&
    /^```\s*$/.test(last.text.trim()) &&
    first.from !== last.from
  if (isFenced) {
    // 末行位于文档末尾时 `to + 1` 会越界（CM6 不接受超长范围），
    // 故按文档长度夹紧 —— 否则对"整个文档就是一个代码块"点击解除会直接抛错。
    const docLen = state.doc.length
    view.dispatch({
      changes: [
        { from: first.from, to: Math.min(first.to + 1, docLen), insert: '' },
        { from: last.from, to: Math.min(last.to + 1, docLen), insert: '' },
      ],
    })
    view.focus()
    return
  }
  const text = state.sliceDoc(first.from, last.to)
  const lang = 'txt'
  const insert = `\`\`\`${lang}\n${text}\n\`\`\`\n`
  view.dispatch({
    changes: { from: first.from, to: last.to, insert },
    selection: EditorSelection.range(
      first.from + 3,
      first.from + 3 + lang.length,
    ),
  })
  view.focus()
}

/**
 * 链接 / 图片：空选区插入占位并把**描述部分**选中（用户第一件事就是改它）；
 * 有选区则把它作为描述，光标落在 URL 上等待填写。
 */
export function insertLink(view: EditorView): void {
  insertBracket(view, '', '链接文字', 'https://')
}

export function insertImage(view: EditorView): void {
  insertBracket(view, '!', '图片描述', 'https://')
}

function insertBracket(view: EditorView, bang: string, desc: string, url: string): void {
  const { state } = view
  const range = state.selection.main
  const label = range.from === range.to ? desc : state.sliceDoc(range.from, range.to)
  const insert = `${bang}[${label}](${url})`
  const labelFrom = range.from + bang.length + 1
  view.dispatch({
    changes: { from: range.from, to: range.to, insert },
    // 有选区时说明描述已定，光标应落在 URL 上；空选区时选中占位描述。
    selection:
      range.from === range.to
        ? EditorSelection.range(labelFrom, labelFrom + label.length)
        : EditorSelection.range(
            range.from + bang.length + 1 + label.length + 2,
            range.from + bang.length + 1 + label.length + 2 + url.length,
          ),
  })
  view.focus()
}

/**
 * 表格：插入 2 列 × 2 行的 GFM 模板。
 *
 * 只给最小集（4.4.2.2 把表格列在"更多"里，且 5.13 明确"调整列对齐方式不纳入"），
 * 不生成复杂的对齐行变体 —— 那属于 M4 的表格编辑增强。
 */
export function insertTable(view: EditorView): void {
  const { state } = view
  const range = state.selection.main
  const tpl = '\n| 列 1 | 列 2 |\n| --- | --- |\n|  |  |\n'
  const at = state.doc.lineAt(range.to).to
  view.dispatch({
    changes: { from: at, insert: tpl },
    selection: EditorSelection.range(at + 1, at + 1),
  })
  view.focus()
}

/** 按名字执行命令。工具栏按钮只通过它调用，避免组件里散落 switch。 */
export function runCommand(view: EditorView, name: CommandName): void {
  switch (name) {
    case 'bold':
      toggleWrap(view, '**')
      break
    case 'italic':
      toggleWrap(view, '*')
      break
    case 'strike':
      toggleWrap(view, '~~')
      break
    case 'highlight':
      toggleWrap(view, '==')
      break
    case 'inlineCode':
      toggleWrap(view, '`')
      break
    case 'heading1':
      toggleHeading(view, 1)
      break
    case 'heading2':
      toggleHeading(view, 2)
      break
    case 'heading3':
      toggleHeading(view, 3)
      break
    case 'heading4':
      toggleHeading(view, 4)
      break
    case 'bullet':
      toggleBullet(view)
      break
    case 'ordered':
      toggleOrdered(view)
      break
    case 'quote':
      toggleQuote(view)
      break
    case 'task':
      toggleTask(view)
      break
    case 'codeBlock':
      toggleCodeBlock(view)
      break
    case 'link':
      insertLink(view)
      break
    case 'image':
      insertImage(view)
      break
    case 'table':
      insertTable(view)
      break
  }
}
