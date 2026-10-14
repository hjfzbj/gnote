// 手动 10a 的回归：工具栏命令执行后，**选区必须跟着文档映射**，而不是回到行首。
//
// 用户实测：点 H2 / 有序 / 无序列表后，光标回到一行的开头。根因有两半：
//
//   ① DOM 侧：mousedown 的默认动作把焦点移到按钮上，编辑器失焦后 CM6 不再
//      同步 DOM 选区，程序化 dispatch 的选区映射落不到屏幕上。修法是工具栏
//      按钮加 `@mousedown.prevent`（由 m33 的静态断言钉住）。
//   ② 状态侧：选区映射本身。CM6 会把选区自动映射过 changes，但**命令自己
//      必须把该设的选区设上**（占位符选中、URL 光标等），否则映射得再好也
//      是从一个错误的起点开始映射。
//
// 本文件钉第 ② 半：用真实 EditorState + 一个只实现 state/dispatch/focus 的
// 假 view 跑 runCommand（无 DOM 也能跑，项目不引入 jsdom）。判据是
// **"光标停在内容之后，不在行首"**——正是用户报的那个现象。

import { describe, expect, it } from 'vitest'
import { EditorSelection, EditorState } from '@codemirror/state'
import type { EditorView } from '@codemirror/view'
import { runCommand } from '../src/editor/commands'

/**
 * 最小 view：runCommand 只用 state / dispatch / focus 三样。
 *
 * 形参类型注意（本版 @codemirror/state）：`EditorSelection.single()` 直接返回
 * `EditorSelection`，可原样传给 `EditorState.create`；而 `EditorSelection.range()`
 * 返回的是单个 `SelectionRange`，**必须** `EditorSelection.create([...])` 包一层，
 * 否则既是类型错误也会在运行时把 selection.main 弄成畸形对象。
 */
function makeView(doc: string, sel: EditorSelection): EditorView {
  let state = EditorState.create({ doc, selection: sel })
  const view = {
    get state() {
      return state
    },
    dispatch(spec: Parameters<EditorView['dispatch']>[0]) {
      state = state.update(spec).state
    },
    focus() {},
  }
  return view as unknown as EditorView
}

/** 光标所在行的行首偏移与行长，用于断言"停在内容之后"。 */
function caret(v: EditorView): { head: number; lineFrom: number; lineLen: number; lineNo: number } {
  const sel = v.state.selection.main
  const line = v.state.doc.lineAt(sel.head)
  return { head: sel.head, lineFrom: line.from, lineLen: line.length, lineNo: line.number }
}

describe('手动 10a：行级命令后光标停在内容之后（不回行首）', () => {
  // 两行中文，光标放在第二行末尾。
  const doc = '第一行\n第二行'
  const atEndOfLine2 = EditorSelection.single(doc.indexOf('第二行') + 3)

  const cases: Array<[string, string]> = [
    // 标题命令按级别拆分（heading1..4）：4.4.2.2 的按钮位仍是 1 个，级别由下拉选。
    ['heading2', '## 第二行'],
    ['bullet', '- 第二行'],
    ['ordered', '1. 第二行'],
    ['quote', '> 第二行'],
    ['task', '- [ ] 第二行'],
  ]

  for (const [name, wantLine] of cases) {
    it(`${name}：光标仍在第二行末尾`, () => {
      const v = makeView(doc, atEndOfLine2)
      runCommand(v, name as Parameters<typeof runCommand>[1])
      const c = caret(v)
      expect(v.state.doc.toString()).toContain(`\n${wantLine}`)
      expect(c.lineNo).toBe(2)
      // 关键判据：光标在该行内容之后，且不在行首。
      expect(c.head - c.lineFrom).toBe(c.lineLen)
      expect(c.head).not.toBe(c.lineFrom)
    })
  }

  it('heading 在行首插前缀，光标按插入长度平移（不跑丢）', () => {
    const v = makeView('hello world', EditorSelection.single(11))
    runCommand(v, 'heading2')
    expect(v.state.doc.toString()).toBe('## hello world')
    expect(v.state.selection.main.head).toBe(14) // 11 + 3
  })
})

describe('【第七轮】行级命令后光标落在标记之后（停在行首也算）', () => {
  // 用户实测："出现 - 后，光标应该停在 - 的右边空一格，结果光标仍然回到
  // 之前的位置，也就是 - 的左边"。
  //
  // 根因：三个行级命令只 dispatch 了 changes，**没有显式给 selection**。
  // 光标在行首时它会恰好落在插入点的位置上，CM6 的默认映射把它留在
  // 插入内容**之前** —— 于是 `- ` 插进去了，光标却在 `- ` 左边。
  // 前一轮的牢笼只覆盖了"光标在行末"的情形（此时默认映射恰好等于期望值），
  // **没有覆盖行首**，所以全绿却没修到。

  const cases: Array<[string, string, number]> = [
    ['bullet', '- ', 2],
    ['ordered', '1. ', 3],
    ['quote', '> ', 2],
    ['heading2', '## ', 3],
    ['task', '- [ ] ', 6],
  ]

  for (const [name, wantPrefix, wantHead] of cases) {
    it(`${name}：空处点击后光标在标记之后（不是之前）`, () => {
      const v = makeView('', EditorSelection.single(0))
      runCommand(v, name as Parameters<typeof runCommand>[1])
      expect(v.state.doc.toString()).toBe(wantPrefix)
      // 关键判据：head == 新前缀长度，即紧贴标记右侧，而不是 0（标记左侧）。
      expect(v.state.selection.main.head).toBe(wantHead)
    })
  }

  it('光标在已有文字的行首：加列表后光标仍在文字之前、标记之后', () => {
    const v = makeView('abc', EditorSelection.single(0))
    runCommand(v, 'bullet')
    expect(v.state.doc.toString()).toBe('- abc')
    expect(v.state.selection.main.head).toBe(2)
  })

  it('光标在行中：相对列位不被吞掉（对齐的是行，不是绝对偏移）', () => {
    const v = makeView('abcdef', EditorSelection.single(3))
    runCommand(v, 'bullet')
    expect(v.state.doc.toString()).toBe('- abcdef')
    expect(v.state.selection.main.head).toBe(5) // 3 + '- '.length
  })

  it('取消（第二次点击）：光标跟着回到行首，不越界', () => {
    const v = makeView('- abc', EditorSelection.single(5))
    runCommand(v, 'bullet')
    expect(v.state.doc.toString()).toBe('abc')
    expect(v.state.selection.main.head).toBe(3) // 5 - '- '.length
  })
})

describe('【第七轮】有序列表必须连续编号（1. 2. 3.）', () => {
  it('三行选中 → 1./2./3.，不是三个 1.', () => {
    const v = makeView('a\nb\nc', EditorSelection.create([EditorSelection.range(0, 5)]))
    runCommand(v, 'ordered')
    expect(v.state.doc.toString()).toBe('1. a\n2. b\n3. c')
  })

  it('沿用首行已有的起始序号（不强行从 1 开始）', () => {
    const v = makeView('5. a\nb', EditorSelection.create([EditorSelection.range(0, 6)]))
    runCommand(v, 'ordered')
    expect(v.state.doc.toString()).toBe('5. a\n6. b')
  })

  it('已是 1./2./3. 再点有序 → 整段取消（回到纯文本）', () => {
    const v = makeView('1. a\n2. b', EditorSelection.create([EditorSelection.range(0, 9)]))
    runCommand(v, 'ordered')
    expect(v.state.doc.toString()).toBe('a\nb')
  })

  it('无序 → 有序是"换标记"，不是先删再加（保留正文）', () => {
    const v = makeView('- a\n- b', EditorSelection.create([EditorSelection.range(0, 7)]))
    runCommand(v, 'ordered')
    expect(v.state.doc.toString()).toBe('1. a\n2. b')
  })

  it('编号后光标停在最后一行内容的行首之后（可接着输入）', () => {
    const v = makeView('a\nb', EditorSelection.create([EditorSelection.range(0, 3)]))
    runCommand(v, 'ordered')
    expect(v.state.doc.toString()).toBe('1. a\n2. b')
    expect(v.state.selection.main.head).toBe(9) // '1. a\n2. b'.length
  })
})

describe('【第七轮】标题四档（H1–H4）', () => {
  it('四个级别各输出对应数量的 #', () => {
    const levels: Array<[string, number]> = [
      ['heading1', 1],
      ['heading2', 2],
      ['heading3', 3],
      ['heading4', 4],
    ]
    for (const [name, n] of levels) {
      const v = makeView('abc', EditorSelection.single(0))
      runCommand(v, name as Parameters<typeof runCommand>[1])
      const want = '#'.repeat(n)
      expect(v.state.doc.toString()).toBe(`${want} abc`)
      expect(v.state.selection.main.head).toBe(want.length + 1)
    }
  })

  it('已是同一级别再点 → 取消（切回正文）', () => {
    const v = makeView('## abc', EditorSelection.single(3))
    runCommand(v, 'heading2')
    expect(v.state.doc.toString()).toBe('abc')
  })

  it('换档：H2 → H4 直接改前缀，不叠两层 #', () => {
    const v = makeView('## abc', EditorSelection.single(3))
    runCommand(v, 'heading4')
    expect(v.state.doc.toString()).toBe('#### abc')
  })

  it('#abc（漏写空格）也会被规范成 # abc，且不重复插入 #', () => {
    const v = makeView('#abc', EditorSelection.single(4))
    runCommand(v, 'heading1')
    expect(v.state.doc.toString()).toBe('# abc')
  })
})

describe('手动 10a：行内命令的选区契约', () => {
  it('加粗已有选区：选区映射到包裹后的文字上', () => {
    const v = makeView('hello world', EditorSelection.create([EditorSelection.range(0, 5)]))
    runCommand(v, 'bold')
    expect(v.state.doc.toString()).toBe('**hello** world')
    expect(v.state.sliceDoc(v.state.selection.main.from, v.state.selection.main.to)).toBe('hello')
  })

  it('加粗空选区：插入占位并选中占位（光标不在行首）', () => {
    const v = makeView('hello world', EditorSelection.single(5))
    runCommand(v, 'bold')
    const sel = v.state.selection.main
    expect(v.state.doc.toString()).toBe('hello**文本** world')
    expect(v.state.sliceDoc(sel.from, sel.to)).toBe('文本')
  })

  it('行内代码同样处理占位', () => {
    const v = makeView('', EditorSelection.single(0))
    runCommand(v, 'inlineCode')
    const sel = v.state.selection.main
    expect(v.state.doc.toString()).toBe('`文本`')
    expect(v.state.sliceDoc(sel.from, sel.to)).toBe('文本')
  })

  it('链接空选区：选中描述占位，等用户改', () => {
    const v = makeView('abc', EditorSelection.single(3))
    runCommand(v, 'link')
    const sel = v.state.selection.main
    expect(v.state.doc.toString()).toBe('abc[链接文字](https://)')
    expect(v.state.sliceDoc(sel.from, sel.to)).toBe('链接文字')
  })

  it('链接有选区：URL 占位被选中，直接打字即可替换', () => {
    const v = makeView('abc', EditorSelection.create([EditorSelection.range(0, 3)]))
    runCommand(v, 'link')
    const sel = v.state.selection.main
    expect(v.state.doc.toString()).toBe('[abc](https://)')
    expect(v.state.sliceDoc(sel.from, sel.to)).toBe('https://')
  })

  it('图片比链接多一个感叹号', () => {
    const v = makeView('', EditorSelection.single(0))
    runCommand(v, 'image')
    expect(v.state.doc.toString()).toBe('![图片描述](https://)')
  })

  it('代码块：选中语言标识，便于直接改', () => {
    const v = makeView('abc', EditorSelection.single(3))
    runCommand(v, 'codeBlock')
    const sel = v.state.selection.main
    expect(v.state.doc.toString()).toBe('```txt\nabc\n```\n')
    expect(v.state.sliceDoc(sel.from, sel.to)).toBe('txt')
  })

  it('表格：模板插在光标所在行之后，光标进第一格', () => {
    const v = makeView('abc', EditorSelection.single(3))
    runCommand(v, 'table')
    expect(v.state.doc.toString()).toBe('abc\n| 列 1 | 列 2 |\n| --- | --- |\n|  |  |\n')
    expect(v.state.selection.main.head).toBe(4) // 'abc\n' 之后
  })
})
