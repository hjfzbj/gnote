// 5.17.0 / 5.3.1：预览区任务勾选的**源码行变换**。
//
// 为什么单独成文件而不写在组件里：勾选链路是"行号 → 改正文 → 保存"三步，
// 其中行号来自 lines.ts 打的 data-line（1-based，与后端 taskService 的
// LineNo 同一口径）。行号只要错一位，勾 A 变 B 且**不报任何错** —— 这是
// 最难自查的一类错，必须有行为级回归兜住（见 web/tests/preview-task-toggle.test.ts）。
//
// 与 commands.ts 的 toggleTask 是两回事，不要合并：
//   · toggleTask 作用于**编辑器选区**（用户正在编辑的行）；
//   · 本函数作用于**渲染区的 data-line**（阅读模式点 checkbox）。
// 两者的判定规则也不同：toggleTask 有三态（无 → 未勾选 → 已勾选），本函数
// 遇到非任务行必须**原样返回**（渲染区点到的不是勾选框，什么都不做）。

/** 任务行：列表前缀 + `[ ]` / `[x]`。与后端 taskService 的判定同口径。 */
const TASK_LINE_RE = /^(\s*(?:[-*+]|\d{1,9}[.)])\s+\[)([ xX])(\])/

/**
 * 把第 line 行（**1-based**）的任务勾选状态取反，返回新的全文。
 *
 * 不是任务行、行号越界或行号非法时**原样返回**（调用方据此判断"有没有真的
 * 改动"，避免为一次无效点击发保存请求）。
 */
export function toggleTaskLine(text: string, line: number): string {
  if (!Number.isInteger(line) || line < 1) return text
  const lines = text.split('\n')
  const idx = line - 1
  if (idx >= lines.length) return text
  const m = TASK_LINE_RE.exec(lines[idx]!)
  if (!m) return text
  //
  // 只替换 `[ ]` 这一段，`]` 之后的正文原样拼回 —— 曾在这里把整行替换成三个
  // 捕获组，勾选后任务文字整行消失（本文件的回归测试第一条就抓着它）。
  //
  lines[idx] = m[1] + (m[2] === ' ' ? 'x' : ' ') + m[3] + lines[idx]!.slice(m[0].length)
  return lines.join('\n')
}
