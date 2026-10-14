// 手动 13 的行为级回归：预览区任务勾选（5.17.0 / 5.3.1）。
//
// 用户实测的现象是"预览模式下点 checkbox，正文源码不变"。根因有**两半**，
// 本组用例各钉一半，再有一条把两侧咬合在一起：
//
//   ① 读取侧（lines.ts）：`data-line` 只打在了 `<li>` 上。原实现在顶层
//      `state.tokens` 里判 `checkbox_input`，而该 token 是 **inline 的
//      children** —— 那个分支是死代码，行号从未打到 checkbox 上。
//      NotePreview 取不到行号 → 当 0 丢弃 → 勾选静默失效。
//   ② 变换侧（taskline.ts）：行号 → 改正文。行号错一位就"勾 A 变 B"且不报错。
//
// 为什么不放组件里测（@vue/test-utils + jsdom）：本项目不引入 jsdom
// （见 draft-restore.test.ts 的说明），而勾选链路可以完整拆成"渲染出行号"
// 与"按行号改正文"两个纯函数环节，拆开测比挂组件更稳。两侧的**接缝**
// （渲染出的行号必须能在源码里定位到同一行）由最后一条 round-trip 用例钉住。

import { describe, expect, it } from 'vitest'
import { render } from '../src/markdown/pipeline'
import { toggleTaskLine } from '../src/editor/taskline'

/** 与 NotePreview 的查询口径一致：任务项 input。 */
const INPUT_RE = /<input[^>]*\bdata-line="(\d+)"[^>]*>/g
/** 任务项所在列表项。 */
const LI_RE = /<li class="task-list-item"[^>]*\bdata-line="(\d+)"/g

function nums(html: string, re: RegExp): number[] {
  return [...html.matchAll(re)].map((m) => Number(m[1]))
}

const DOC = ['- [ ] 甲', '- [x] 乙', '', '普通段落', '', '1. [ ] 有序任务'].join('\n')

describe('手动 13 读取侧：任务行号（lines.ts 的 data-line）', () => {
  const html = render(DOC)

  it('任务 <li> 带 data-line（1-based）', () => {
    expect(nums(html, LI_RE)).toEqual([1, 2, 6])
  })

  it('任务 <input> 同样带 data-line —— 死代码分支修复前它一个都没有', () => {
    // 这是手动 13 的直接根因：修复前 INPUT_RE 匹配结果为 []，
    // NotePreview.lineOf 读自身属性得到 null → 0 → 勾选被静默丢弃。
    expect(nums(html, INPUT_RE)).toEqual([1, 2, 6])
  })

  it('<li> 与 <input> 的行号逐一相等（点哪个勾选都改同一行）', () => {
    expect(nums(html, INPUT_RE)).toEqual(nums(html, LI_RE))
  })

  it('checkbox 不渲染 disabled 属性（5.3.1：禁用 input 不派发 click）', () => {
    expect(html).not.toMatch(/<input[^>]*\bdisabled\b/)
  })

  it('空行也占行号：第三个任务在第 6 行而不是第 3 行', () => {
    // 行号与源码行严格对应，少算一行就会"勾甲变乙"。
    expect(html).toContain('data-line="4"') // 普通段落
    expect(html).toContain('data-line="6"') // 有序任务
  })
})

describe('手动 13 变换侧：按行号取反勾选状态（taskline.ts）', () => {
  it('勾第 1 行：[ ] → [x]，且不动其它行', () => {
    expect(toggleTaskLine(DOC, 1)).toBe(
      ['- [x] 甲', '- [x] 乙', '', '普通段落', '', '1. [ ] 有序任务'].join('\n'),
    )
  })

  it('再勾第 1 行：[x] → [ ]（幂等可取反）', () => {
    const once = toggleTaskLine(DOC, 1)
    expect(toggleTaskLine(once, 1)).toBe(DOC)
  })

  it('勾已完成的第 2 行：[x] → [ ]', () => {
    expect(toggleTaskLine(DOC, 2)).toBe(
      ['- [ ] 甲', '- [ ] 乙', '', '普通段落', '', '1. [ ] 有序任务'].join('\n'),
    )
  })

  it('有序列表任务行同样可勾选', () => {
    expect(toggleTaskLine(DOC, 6)).toBe(
      ['- [ ] 甲', '- [x] 乙', '', '普通段落', '', '1. [x] 有序任务'].join('\n'),
    )
  })

  it('缩进的嵌套任务行保留缩进', () => {
    const nested = ['- 外层', '  - [ ] 内层', '', '- [x] 另一项'].join('\n')
    expect(toggleTaskLine(nested, 2)).toBe(
      ['- 外层', '  - [x] 内层', '', '- [x] 另一项'].join('\n'),
    )
  })

  it('非任务行原样返回（普通段落点不到勾选框，但行号可能指到它）', () => {
    expect(toggleTaskLine(DOC, 4)).toBe(DOC)
  })

  it('行号越界 / 为 0 / 为负 / 非整数都原样返回', () => {
    expect(toggleTaskLine(DOC, 99)).toBe(DOC)
    expect(toggleTaskLine(DOC, 0)).toBe(DOC)
    expect(toggleTaskLine(DOC, -1)).toBe(DOC)
    expect(toggleTaskLine(DOC, 1.5)).toBe(DOC)
  })

  it('没有复选框的普通列表行不算任务行', () => {
    const plain = '- 只是列表\n- [ ] 才是任务'
    expect(toggleTaskLine(plain, 1)).toBe(plain)
    expect(toggleTaskLine(plain, 2)).toBe('- 只是列表\n- [x] 才是任务')
  })
})

describe('手动 13 接缝：渲染出的行号必须能在源码里定位到同一行', () => {
  const html = render(DOC)

  it('每个 data-line 指向的源码行都是任务行，且勾选后只改那一行', () => {
    for (const line of nums(html, INPUT_RE)) {
      const src = DOC.split('\n')
      const before = src[line - 1]!
      expect(before).toMatch(/^\s*(?:[-*+]|\d{1,9}[.)])\s+\[[ xX]\]/) // 指向的确实是任务行
      const after = toggleTaskLine(DOC, line)!.split('\n')[line - 1]!
      expect(after).not.toBe(before) // 该行勾选状态变了
      // 除该行外逐字不变 —— "勾甲变乙"这类串行由这条钉死。
      for (let i = 0; i < src.length; i++) {
        if (i !== line - 1) expect(toggleTaskLine(DOC, line)!.split('\n')[i]).toBe(src[i])
      }
    }
  })
})
