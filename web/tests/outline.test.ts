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
import { buildOutline } from '../src/editor/outline'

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
