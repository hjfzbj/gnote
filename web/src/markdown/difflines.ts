// 5.9.1 版本对比：两段全文 → 行级 diff 行。
//
// 契约（5.9.1）：端点返回**两个版本的完整内容**，diff 在**前端**计算。
// `diff` 包走 2.3 的懒加载分组（`loadDiff`），不进首屏主包。
//
// 为什么自己拼行号：`diffLines` 的 part 只有 `value`（可能跨多行），而双栏
// 对比要显示"旧文件行号 / 新文件行号"两列，必须在拆行时逐行计数。

import { loadDiff } from './lazy'

/** 对比的一行。`kind` 决定渲染样式（同 / 增 / 删）。 */
export interface DiffRow {
  kind: 'same' | 'add' | 'del'
  text: string
  /** 旧文行号（新增行没有）。 */
  oldNo: number | null
  /** 新文行号（删除行没有）。 */
  newNo: number | null
  /**
   * 【第五十轮】行内差异区间 `[start, end)`（字符下标）。
   *
   * 只有"成对的删/增行"才有 —— 见下方 `pairMarks`。缺省表示整行都是新内容
   * （或整行相同），渲染方按整行着色。
   */
  mark?: [number, number]
}

/**
 * 行级 diff（懒加载 `diff` 包）+ 行内差异标注。
 *
 * 尾部空行不计入对比：`"a\n"` 与 `"a"` 是同一段文本的两种序列化形式，
 * 不计这个差异能让"只差一个换行"的两个版本显示为完全相同。
 */
export async function diffRows(oldText: string, newText: string): Promise<DiffRow[]> {
  const { diffLines } = await loadDiff()
  const parts = diffLines(oldText.replace(/\n$/, ''), newText.replace(/\n$/, ''))
  const rows: DiffRow[] = []
  let oldNo = 0
  let newNo = 0
  for (const p of parts) {
    const lines = p.value.split('\n')
    // part.value 以换行结尾时 split 会多出一个空串，去掉它（保持行号连续）。
    if (lines.length > 0 && lines[lines.length - 1] === '') lines.pop()
    for (const line of lines) {
      if (p.added) {
        newNo += 1
        rows.push({ kind: 'add', text: line, oldNo: null, newNo })
      } else if (p.removed) {
        oldNo += 1
        rows.push({ kind: 'del', text: line, oldNo, newNo: null })
      } else {
        oldNo += 1
        newNo += 1
        rows.push({ kind: 'same', text: line, oldNo, newNo })
      }
    }
  }
  pairMarks(rows)
  return rows
}

/**
 * 给"成对的删 / 增行"算**行内差异区间**。
 *
 * 【为什么必须做】行级着色只能说"这一行变了"，说不清"改了哪几个字"。改一个标点
 * 也会把整行涂红再涂绿 —— 这正是用户说的"比对格式感觉不对"的实质：**信息量不足**，
 * 读一屏 diff 等于逐行重读全文。行业口径（GitHub / VS Code / Obsidian / Google
 * Docs / Confluence）一律是"行级定位 + 行内高亮"两层，缺了第二层就只剩重读。
 *
 * 做法（成本与效果的最优解）：
 *   · 只在 diffLines 给出的**相邻删段 → 增段**里按行号一一配对（`i` ↔ `i`）。
 *     行级 diff 已经把"删了 3 行、加了 2 行"分好组了，组内顺序即对应关系，
 *     不必再跑一次行间相似度匹配；
 *   · 配对后取两行的**公共前缀 + 公共后缀**，中间那段就是真正改动的位置。
 *     这是 Myers 在字符级的退化形式，但对"改几个字"这个规模恰好够用，
 *     且 O(行长) 一次扫描、无回溯、无最坏情况；
 *   · 前缀 + 后缀盖满较短的一行时（说明只是"整行插入/删除"），不标区间 ——
 *     整行着色本来就是对的答案，硬标一个空区间反而会让中间那段变成灰的。
 */
function pairMarks(rows: DiffRow[]): void {
  let i = 0
  while (i < rows.length) {
    if (rows[i].kind !== 'del') {
      i += 1
      continue
    }
    let dEnd = i
    while (dEnd < rows.length && rows[dEnd].kind === 'del') dEnd += 1
    let aEnd = dEnd
    while (aEnd < rows.length && rows[aEnd].kind === 'add') aEnd += 1
    const pairs = Math.min(dEnd - i, aEnd - dEnd)
    for (let k = 0; k < pairs; k += 1) {
      const d = rows[i + k]
      const a = rows[dEnd + k]
      const [ds, de, as, ae] = changedSpan(d.text, a.text)
      d.mark = [ds, de]
      a.mark = [as, ae]
    }
    i = aEnd
  }
}

/**
 * 两个字符串的"改动区间"：`[旧行起点, 旧行终点, 新行起点, 新行终点)`。
 *
 * 公共前缀 / 后缀在两侧完全一致，所以起点相同；**终点必须按各自的长度算** ——
 * 用较短那一行的长度当上界会把"插入"整段吃掉：
 *   `"hello world"` → `"hello brave world"` 的前缀是 6、后缀是 5（"world"），
 *   若终点都取 `min(11,17) − 5 = 6`，两侧就都成了空区间，新增的 `brave ` 一个字
 *   都不会高亮 —— 而"只加了一个词"恰恰是最该被高亮的场景。
 */
function changedSpan(a: string, b: string): [number, number, number, number] {
  const max = Math.min(a.length, b.length)
  let p = 0
  while (p < max && a[p] === b[p]) p += 1
  let s = 0
  while (s < max - p && a[a.length - 1 - s] === b[b.length - 1 - s]) s += 1
  return [p, a.length - s, p, b.length - s]
}

// ── 【第六十二轮】未改动行的折叠 ────────────────────────────────────────
//
// 用户原话："比对是会显示全文内容，当文档很长时加载很慢，能否像 git 那样，只显示
// 差异的部分。"
//
// 上一轮的 diff 已经是**行级 + 行内**两层（见 pairMarks），但它把**未改动的行也
// 全部渲染**：一篇 3000 行的文档改了两行，就要往 DOM 里塞 3000 个 `<tr>`，
// 滚动条细得要用心找，用户还得自己翻过 2998 行才知道改在哪。
//
// 行业口径相当统一（GitHub / GitLab / VS Code / Git 的 `diff -U3`）：
//   · 改动行前后各留 **3 行上下文**（`-U3` 是 Git 的默认值，也是 GitHub 网页端
//     的默认值）—— 少于此数看不出改动发生在什么位置，多于此数就是"读全文"；
//   · 中间那段连续的未改动行**折叠成一条**「展开 N 行」，点开才填进 DOM。
//     这不是"藏起来"，因为折叠条本身带行数，用户随时知道跳过了多少。
//
// 首段与尾段只留**一侧**上下文：开头之前、结尾之后已经没有改动行需要陪衬，
// 再留 3 行只是白白占三行。整篇相同（没有任何改动）时整段折叠成一条 —— 那正是
// "这两个版本没区别"最省地方的表达。

/** 折叠条：`count` 行未改动内容，起点是 `rows` 里的下标 `from`。 */
export interface FoldRow {
  kind: 'fold'
  from: number
  count: number
}

/** 渲染单元：要么是一行 diff，要么是一条折叠条。 */
export type DisplayRow = DiffRow | FoldRow

/** 上下文行数，与 `git diff -U3` / GitHub 网页端同值。 */
export const FOLD_CONTEXT = 3

/**
 * 把连续的 `same` 行折叠成折叠条。
 *
 * 纯函数、无副作用：同一份 `rows` 永远得到同一份结果，便于单测与"展开某一条后
 * 再算一次"（组件层只维护"哪些折叠条被展开"，不重建 diff）。
 */
export function foldSame(rows: DiffRow[], context = FOLD_CONTEXT): DisplayRow[] {
  const out: DisplayRow[] = []
  let i = 0
  while (i < rows.length) {
    if (rows[i].kind !== 'same') {
      out.push(rows[i])
      i += 1
      continue
    }
    let j = i
    while (j < rows.length && rows[j].kind === 'same') j += 1
    const len = j - i
    // 首段没有"前一处改动"，尾段没有"后一处改动"（见上方注释）。
    const head = i === 0 ? 0 : context
    const tail = j === rows.length ? 0 : context
    const hide = len - head - tail
    // 只藏 1 行时不折叠：一条"展开 1 行"的横条比那一行本身还高，
    // 折了反而更长，且会让 diff 的视觉节奏碎掉。
    if (hide < 2) {
      for (let k = i; k < j; k += 1) out.push(rows[k])
    } else {
      for (let k = i; k < i + head; k += 1) out.push(rows[k])
      out.push({ kind: 'fold', from: i + head, count: hide })
      for (let k = j - tail; k < j; k += 1) out.push(rows[k])
    }
    i = j
  }
  return out
}

// ── 【第六十三轮】双栏（split / side-by-side）对齐 ──────────────────────
//
// 用户提问："当前渲染和专业的文件差异比对工具的两栏式不一样，是否符合行业标准？"
//
// 评审结论：当前单栏（unified / inline）**就是** git diff 的原生格式，也是
// GitHub 网页端 commit / PR 的默认视图；两栏（split / side-by-side）是同一份
// diff 的等价呈现，专业工具（Beyond Compare / Meld / WinMerge）与 GitHub 的
// 齿轮菜单都**两种都给、让用户切换**。两者都符合标准，差别只在场景：单栏适合
// 窄面板、长文分散改动、贴进文档；两栏适合逐行对照。
//
// 因此默认保持单栏（已验收通过，按用户授权锁定），另补一个切换。对齐规则与
// GitHub split 一致：连续删除块与新增块按行号一一配对，多出的一侧留空；
// 未改动行两侧都显示。折叠规则沿用 -U3（改动前后各 context 行）。

export type SplitCellKind = 'same' | 'add' | 'del' | 'blank'
export interface SplitCell {
  kind: SplitCellKind
  text: string
  oldNo: number | null
  newNo: number | null
  mark?: [number, number]
}
export interface SplitLine {
  left: SplitCell
  right: SplitCell
}

function cellOf(r: DiffRow): SplitCell {
  return { kind: r.kind, text: r.text, oldNo: r.oldNo, newNo: r.newNo, mark: r.mark }
}
function blankCell(): SplitCell {
  return { kind: 'blank', text: '', oldNo: null, newNo: null }
}

/** 行级 diff → 左右对齐的双栏行序列。 */
export function alignSplit(rows: DiffRow[]): SplitLine[] {
  const out: SplitLine[] = []
  let i = 0
  while (i < rows.length) {
    if (rows[i].kind === 'same') {
      const c = cellOf(rows[i])
      out.push({ left: c, right: { ...c } })
      i += 1
      continue
    }
    // 一段删除 + 紧随的一段新增，按行配对；多出来的一侧留空（GitHub split 口径）。
    let dEnd = i
    while (dEnd < rows.length && rows[dEnd].kind === 'del') dEnd += 1
    let aEnd = dEnd
    while (aEnd < rows.length && rows[aEnd].kind === 'add') aEnd += 1
    const dels = rows.slice(i, dEnd)
    const adds = rows.slice(dEnd, aEnd)
    const pairs = Math.min(dels.length, adds.length)
    for (let k = 0; k < pairs; k += 1) {
      out.push({ left: cellOf(dels[k]), right: cellOf(adds[k]) })
    }
    for (let k = pairs; k < dels.length; k += 1) {
      out.push({ left: cellOf(dels[k]), right: blankCell() })
    }
    for (let k = pairs; k < adds.length; k += 1) {
      out.push({ left: blankCell(), right: cellOf(adds[k]) })
    }
    i = aEnd
  }
  return out
}

/** 双栏序列的未改动行折叠（规则与 foldSame 一致：改动前后各 context 行）。 */
export function foldSplit(lines: SplitLine[], context = FOLD_CONTEXT): (SplitLine | FoldRow)[] {
  const out: (SplitLine | FoldRow)[] = []
  let i = 0
  const isSame = (l: SplitLine): boolean => l.left.kind === 'same' && l.right.kind === 'same'
  while (i < lines.length) {
    if (!isSame(lines[i])) {
      out.push(lines[i])
      i += 1
      continue
    }
    let j = i
    while (j < lines.length && isSame(lines[j])) j += 1
    const len = j - i
    const head = i === 0 ? 0 : context
    const tail = j === lines.length ? 0 : context
    const hide = len - head - tail
    if (hide < 2) {
      for (let k = i; k < j; k += 1) out.push(lines[k])
    } else {
      for (let k = i; k < i + head; k += 1) out.push(lines[k])
      out.push({ kind: 'fold', from: i + head, count: hide })
      for (let k = j - tail; k < j; k += 1) out.push(lines[k])
    }
    i = j
  }
  return out
}
