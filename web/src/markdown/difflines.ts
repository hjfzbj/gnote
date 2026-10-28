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
