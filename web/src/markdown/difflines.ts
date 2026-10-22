// 5.9.1 版本对比：两段全文 → 行级 diff 行。
//
// 契约（5.9.1）：端点返回**两个版本的完整内容**，diff 在**前端**计算。
// `diff` 包走 2.3 的懒加载分组（`loadDiff`），不进首屏主包。
//
// 为什么自己拼行号：`diffLines` 的 part 只有 `value`（可能跨多行），而双栏
// 对比要显示"旧文件行号 / 新文件行号"两列，必须在拆行时逐行计数。

import { loadDiff } from './lazy'

/** 双栏对比的一行。`kind` 决定渲染样式（同 / 增 / 删）。 */
export interface DiffRow {
  kind: 'same' | 'add' | 'del'
  text: string
  /** 旧文行号（新增行没有）。 */
  oldNo: number | null
  /** 新文行号（删除行没有）。 */
  newNo: number | null
}

/**
 * 行级 diff（懒加载 `diff` 包）。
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
  return rows
}
