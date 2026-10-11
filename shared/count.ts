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

/**
 * 字符数 = Unicode **码点**数，与 5.8.3 的后端口径一致：
 * 后端是 SQLite 的 `LENGTH()`（对 TEXT 返回码点数）/ Go 的 `utf8.RuneCountInString`
 * （internal/services/noteService.go 的 codePoints），前端是 `[...str].length`。
 *
 * 【审查修正 M2.6-R9】本文件是 12 章定的字数统计口径真源，但原先只有 countWords，
 * 5.8.3 的"字符数"没有真源 —— 前后端各自写一份，改口径时必然漂移。此处补齐。
 *
 * 注意：**不要用 str.length**。JS 的 .length 数的是 UTF-16 码元，emoji 与部分
 * 扩展区汉字会算成 2，与后端差一倍。
 */
export function countChars(text: string): number {
  // [...text] 按码点迭代（走字符串迭代器，不是 UTF-16 索引）
  return [...text].length
}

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
