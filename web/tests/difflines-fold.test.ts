// `foldSame`（第六十二轮）：未改动行折叠的边界。
//
// 钉的是**形状与语义**，不是某个具体数字恰好等于多少：
//   · 改动前后各留 context 行（默认 3，与 `git diff -U3` / GitHub 同值）；
//   · 首段 / 尾段只留一侧（开头之前、结尾之后没有改动行需要陪衬）；
//   · 展开所有折叠条必须**逐行还原**原 rows（折叠不能吞内容、不能重排）；
//   · 只藏 1 行时不折叠（一条"展开 1 行"比那一行本身还高）。
import { describe, expect, it } from 'vitest'
import {
  FOLD_CONTEXT,
  foldSame,
  alignSplit,
  foldSplit,
  type DiffRow,
  type DisplayRow,
  type FoldRow,
  type SplitLine,
} from '../src/markdown/difflines'

/** 造一行：`s` = same，`a` = add，`d` = del。 */
function row(kind: 'same' | 'add' | 'del', text: string, oldNo: number | null, newNo: number | null): DiffRow {
  return { kind, text, oldNo, newNo }
}

/** 造 n 行 same。 */
function sames(n: number, prefix = 'l'): DiffRow[] {
  return Array.from({ length: n }, (_, i) => row('same', `${prefix}${i + 1}`, i + 1, i + 1))
}

function folds(rows: DisplayRow[]): FoldRow[] {
  return rows.filter((r): r is FoldRow => r.kind === 'fold')
}

/** 把显示序列展开回原始行序（判据：必须与原 rows 完全一致）。 */
function flatten(display: DisplayRow[], source: DiffRow[]): DiffRow[] {
  const out: DiffRow[] = []
  for (const d of display) {
    if (d.kind === 'fold') out.push(...source.slice(d.from, d.from + d.count))
    else out.push(d)
  }
  return out
}

describe('foldSame 折叠未改动行', () => {
  it('整篇没有改动时折叠成一条，且计数等于总行数', () => {
    const rows = sames(200)
    const out = foldSame(rows)
    expect(out).toHaveLength(1)
    const [f] = folds(out)
    expect(f.from).toBe(0)
    expect(f.count).toBe(200)
  })

  it('改动在中间时，前后各留 3 行上下文', () => {
    // 20 行 same → 1 行 add → 20 行 same
    const rows: DiffRow[] = [
      ...sames(20),
      row('add', '新增的一行', null, 21),
      ...sames(20, 'm'),
    ]
    const out = foldSame(rows)
    // 期望：fold(17) + 3 same + add + 3 same + fold(17)
    const fs = folds(out)
    expect(fs).toHaveLength(2)
    expect(fs[0]).toEqual({ kind: 'fold', from: 0, count: 17 })
    expect(fs[1]).toEqual({ kind: 'fold', from: 24, count: 17 })
    // 紧邻改动的那 3 行必须是真的留在外面（不是折叠条）
    const idxAdd = out.findIndex((d) => d.kind === 'add')
    expect(out.slice(idxAdd - FOLD_CONTEXT, idxAdd).every((d) => d.kind === 'same')).toBe(true)
  })

  it('中间只隔 1–2 行时不折叠（否则横条比内容还高）', () => {
    const rows: DiffRow[] = [
      row('del', 'a', 1, null),
      ...sames(2, 'gap'),
      row('add', 'b', null, 1),
    ]
    const out = foldSame(rows)
    expect(folds(out)).toHaveLength(0)
    expect(out).toHaveLength(4)
  })

  it('开头的未改动段只留尾侧 3 行（前面没有改动行可陪衬）', () => {
    const rows: DiffRow[] = [...sames(30), row('add', 'x', null, 31)]
    const out = foldSame(rows)
    const fs = folds(out)
    expect(fs).toHaveLength(1)
    expect(fs[0]).toEqual({ kind: 'fold', from: 0, count: 27 })
    // 折叠条之后紧跟 3 行 same，再是 add
    expect(out[out.length - 2].kind).toBe('same')
    expect(out[out.length - 1].kind).toBe('add')
  })

  it('结尾的未改动段只留首侧 3 行', () => {
    const rows: DiffRow[] = [row('del', 'gone', 1, null), ...sames(30)]
    const out = foldSame(rows)
    const fs = folds(out)
    expect(fs).toHaveLength(1)
    // del 之后留 3 行，其余 27 行折叠
    expect(fs[0].from).toBe(4)
    expect(fs[0].count).toBe(27)
  })

  it('展开所有折叠条后逐行还原原 rows（不得吞内容或重排）', () => {
    const rows: DiffRow[] = [
      ...sames(12),
      row('del', 'old', 13, null),
      row('add', 'new', null, 13),
      ...sames(40, 'mid'),
      row('add', 'tail-add', null, 54),
      ...sames(9, 'end'),
    ]
    const out = foldSame(rows)
    expect(flatten(out, rows)).toEqual(rows)
    // 折叠确实发生了（否则这条用例证明不了什么）
    expect(folds(out).length).toBeGreaterThan(0)
  })

  it('context 可调：0 表示只留改动行', () => {
    const rows: DiffRow[] = [...sames(10), row('add', 'x', null, 11), ...sames(10, 'z')]
    const out = foldSame(rows, 0)
    expect(out.map((d) => d.kind)).toEqual(['fold', 'add', 'fold'])
  })
})

// 【第六十三轮】双栏（split）对齐与折叠：与 GitHub Split 视图同口径。
describe('alignSplit 双栏对齐', () => {
  it('删除块与新增块按行配对，多出的一侧留空', () => {
    const rows: DiffRow[] = [
      row('same', 'keep', 1, 1),
      row('del', 'old1', 2, null),
      row('del', 'old2', 3, null),
      row('add', 'new1', null, 2),
      row('same', 'tail', 4, 3),
    ]
    const lines = alignSplit(rows)
    expect(lines).toHaveLength(4)
    expect(lines[0].left.text).toBe('keep')
    expect(lines[0].right.text).toBe('keep')
    expect(lines[1].left.text).toBe('old1')
    expect(lines[1].right.text).toBe('new1')
    expect(lines[2].left.text).toBe('old2')
    expect(lines[2].right.kind).toBe('blank')
  })

  it('新增多于删除时左列留空', () => {
    const rows: DiffRow[] = [
      row('del', 'a', 1, null),
      row('add', 'b', null, 1),
      row('add', 'c', null, 2),
    ]
    const lines = alignSplit(rows)
    expect(lines).toHaveLength(2)
    expect(lines[1].left.kind).toBe('blank')
    expect(lines[1].right.text).toBe('c')
  })

  it('mark 行内区间随配对行分别落到左右单元格', () => {
    const rows: DiffRow[] = [
      row('del', 'hello world', 1, null),
      row('add', 'hello brave world', null, 1),
    ]
    rows[0].mark = [6, 11]
    rows[1].mark = [6, 12]
    const lines = alignSplit(rows)
    expect(lines[0].left.mark).toEqual([6, 11])
    expect(lines[0].right.mark).toEqual([6, 12])
  })
})

describe('foldSplit 双栏折叠', () => {
  it('连续未改动行折叠成一条，展开后逐行还原', () => {
    const rows: DiffRow[] = [
      ...sames(20),
      row('add', 'new', null, 21),
      ...sames(20, 'm'),
    ]
    const lines = alignSplit(rows)
    const out = foldSplit(lines)
    const back: SplitLine[] = []
    for (const d of out) {
      if ('kind' in d && d.kind === 'fold') back.push(...lines.slice(d.from, d.from + d.count))
      else back.push(d as SplitLine)
    }
    expect(back).toEqual(lines)
    expect(out.filter((d) => 'kind' in d && d.kind === 'fold').length).toBeGreaterThan(0)
  })
})
