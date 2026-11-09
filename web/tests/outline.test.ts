// 4.4.3.2 信息面板「大纲」标签的回归测试。
//
// 被测对象是纯函数 `buildOutline`（web/src/editor/outline.ts），不是 Vue 组件：
// 面板能不能渲染由人工走查覆盖，而"哪些行算标题"是**纯字符串判定**，用组件测
// 反而测不到（要先把 CodeMirror 与预览都挂起来）。
//
// 这里的每一条都对应一个真实的错误后果，不是凑数：
//   · 围栏内的 `#` 被当成标题 → Python / Shell 注释混进大纲；
//   · 行号 0-based → 点大纲跳到上一行（与 data-line 的 1-based 基准错位）；
//   · 尾部闭合的 `#` 没剥 → 大纲里出现 "标题 ###"，用户以为标题就叫这个名字。

import { describe, expect, it } from 'vitest'
import { buildOutline, resolveOutlineTargetLine } from '../src/editor/outline'

describe('大纲抽取：ATX 标题', () => {
  it('抽取一到六级标题，行号 1-based', () => {
    const md = ['# 一级', '', '正文', '', '## 二级', '', '###### 六级'].join('\n')
    expect(buildOutline(md)).toEqual([
      { level: 1, text: '一级', line: 1 },
      { level: 2, text: '二级', line: 5 },
      { level: 6, text: '六级', line: 7 },
    ])
  })

  it('剥掉尾部闭合的 #（ATX 闭合形式）', () => {
    expect(buildOutline('## 标题 ###')).toEqual([{ level: 2, text: '标题', line: 1 }])
  })

  it('七级 # 不是标题（ATX 上限六级）', () => {
    expect(buildOutline('####### 七级')).toEqual([])
  })

  it('# 后没有空格不是标题（CommonMark 规定）', () => {
    // 这一条同时是话题标签（#标签）的防线：本方案不用行内标签（1.2），
    // 但用户从别处粘贴来的文本里很可能有，不能让它变成标题。
    expect(buildOutline('#标签')).toEqual([])
  })

  it('行首缩进 ≤ 3 空格仍算标题', () => {
    expect(buildOutline('   ### 缩进标题')).toEqual([{ level: 3, text: '缩进标题', line: 1 }])
  })

  it('空标题（只有 #）也进大纲，文本为空', () => {
    expect(buildOutline('#')).toEqual([{ level: 1, text: '', line: 1 }])
  })
})

describe('大纲抽取：代码块内的 # 不算标题', () => {
  it('围栏代码块（```）内的 # 注释被跳过', () => {
    const md = ['# 真标题', '', '```python', '# 这是注释', 'x = 1', '```', '', '## 另一个标题'].join('\n')
    expect(buildOutline(md)).toEqual([
      { level: 1, text: '真标题', line: 1 },
      { level: 2, text: '另一个标题', line: 8 },
    ])
  })

  it('~~~ 围栏同样生效，且语言信息串不影响闭合判定', () => {
    const md = ['~~~sh', '# comment', '~~~', '# 标题'].join('\n')
    expect(buildOutline(md)).toEqual([{ level: 1, text: '标题', line: 4 }])
  })

  it('缩进的围栏（最多 3 空格）也识别', () => {
    const md = ['  ```', '  # 注释', '  ```', '# 标题'].join('\n')
    expect(buildOutline(md)).toEqual([{ level: 1, text: '标题', line: 4 }])
  })

  it('围栏未闭合时，其后所有 # 都按围栏内处理（不越界成标题）', () => {
    // 宁可漏，不可错：未闭合的围栏下继续当正文处理，不会把一整段脚本
    // 变成几十条假标题。
    const md = ['```', '# 注释', '# 还是注释'].join('\n')
    expect(buildOutline(md)).toEqual([])
  })
})

// 第二十八轮 CDP 实测缺陷：200ms 节流窗口内大段改正文后点大纲，条目携带
// 旧行号；按「最近的同名标题」猜位置会跳到错误章节。这里钉死稳定序号口径。
describe('大纲点击：按出现序号解析当前行号', () => {
  const dup = ['## 重复章节', '正文', '## 重复章节', '正文', '## 重复章节', '正文'].join('\n')

  it('同名标题按 occurrence 精确命中第 1 / 2 / 3 个', () => {
    expect(resolveOutlineTargetLine(dup, '重复章节', 0, 1)).toBe(1)
    expect(resolveOutlineTargetLine(dup, '重复章节', 1, 3)).toBe(3)
    expect(resolveOutlineTargetLine(dup, '重复章节', 2, 5)).toBe(5)
  })

  it('在开头插入 100 行后，旧行号仍不能把第 3 个解析成第 1 个', () => {
    const shifted = Array.from({ length: 100 }, (_, i) => `插入 ${i}`).join('\n') + '\n' + dup
    // 旧实现的「离 staleLine 最近」会命中 101 行（第 1 个），正确值是 105（第 3 个）。
    expect(resolveOutlineTargetLine(shifted, '重复章节', 2, 5)).toBe(105)
    expect(resolveOutlineTargetLine(shifted, '重复章节', 1, 3)).toBe(103)
  })

  it('围栏代码块里的同名 # 不参与计数（与 buildOutline 同源）', () => {
    const md = ['## 目标', '```python', '# 目标', '```', '## 目标'].join('\n')
    expect(resolveOutlineTargetLine(md, '目标', 1, 5)).toBe(5)
    expect(resolveOutlineTargetLine(md, '目标', 0, 1)).toBe(1)
  })

  it('标题已被删除/改名时退回旧行号，不抛异常', () => {
    expect(resolveOutlineTargetLine('# 别的标题', '重复章节', 2, 5)).toBe(5)
    expect(resolveOutlineTargetLine('', '重复章节', 2, 5)).toBe(5)
  })

  it('缺 text / occurrence 非法时一律用旧行号（?line= 跳转路径）', () => {
    expect(resolveOutlineTargetLine(dup, '', 2, 7)).toBe(7)
    expect(resolveOutlineTargetLine(dup, '重复章节', -1, 7)).toBe(7)
    expect(resolveOutlineTargetLine(dup, '重复章节', Number.NaN, 7)).toBe(7)
  })

  it('闭合 # 与 CRLF 的文本归一化与大纲一致', () => {
    const md = '# 章节 ##\r\n正文\r\n# 章节 ##\r\n'
    expect(resolveOutlineTargetLine(md, '章节', 1, 1)).toBe(3)
  })
})

describe('大纲抽取：边界', () => {
  it('空文档返回空数组（不是 [{}]）', () => {
    expect(buildOutline('')).toEqual([])
  })

  it('整篇无标题返回空数组', () => {
    expect(buildOutline('第一段\n第二段')).toEqual([])
  })

  it('CRLF 换行的正文也能正确取行（\\r 不进标题文本）', () => {
    const md = '# 标题\r\n正文\r\n'
    const out = buildOutline(md)
    expect(out).toHaveLength(1)
    expect(out[0].text).toBe('标题')
    expect(out[0].line).toBe(1)
  })
})
