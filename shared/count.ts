// 12 章：字数统计规则的**口径真源**（5.8.3）。前后端必须给出同一个数字，
// 否则写作统计与列表摘要会不一致。
//
// 规则：
//   - CJK 字符（含标点）逐个计数；
//   - 连续 ASCII 字母/数字序列按"词"计数（与主流笔记软件一致）；
//   - 其余符号与空白不计入。
//
// 偏移量与 5.4.3.1 的 matches 一致，按**码点**计。

const CJK = /[\u3400-\u4dbf\u4e00-\u9fff\uf900-\ufaff\u3040-\u30ff\uac00-\ud7af]/
const WORD_CHAR = /[0-9A-Za-z'’-]/

export function countWords(text: string): number {
  let count = 0
  let inWord = false
  for (const ch of text) {
    if (CJK.test(ch)) {
      if (inWord) {
        count++
        inWord = false
      }
      count++
      continue
    }
    if (WORD_CHAR.test(ch)) {
      inWord = true
      continue
    }
    if (inWord) {
      count++
      inWord = false
    }
  }
  if (inWord) count++
  return count
}
