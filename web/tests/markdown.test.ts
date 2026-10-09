// 2.5 的 markdown-it 插件赌注：
//   #4 @vscode/markdown-it-katex / markdown-it-anchor 与 markdown-it 15 的兼容性
//   #5 markdown-it-github-alerts 1.0.1 的五种警示块
//   #6 markdown-it 插件的 ESM 化（footnote / emoji / mark / alerts 在构建链中可用）
//
// 13 章：web/tests/ 只覆盖易回归的两块——渲染管线与交互逻辑。这里属于前者。
// 不通过时的回退路径见 2.5（自研规则）。

import { describe, expect, it } from 'vitest'
import { render, renderWithMath } from '../src/markdown/pipeline'

describe('5.3 渲染管线', () => {
  it('html 必须为 false（第 10 章 XSS 防线）', () => {
    // html:false 的行为是**转义**而不是删除：正文里的标签会被转成实体，
    // 因此文本里仍能看到 "onerror" 字样，但不再是活标签。判据是"没有未转义的标签"。
    const html = render('<img src=x onerror=alert(1)>')
    expect(html).not.toContain('<img')
    expect(html).toContain('&lt;img')
    expect(html).not.toMatch(/<[a-z]+[^>]*\son\w+=/i)
  })

  it('脚注插件可用（markdown-it-footnote，纯 ESM）', () => {
    const html = render('正文[^1]\n\n[^1]: 脚注内容')
    expect(html).toContain('footnote')
    expect(html).toContain('脚注内容')
  })

  it('emoji 插件可用（markdown-it-emoji v3，仅 ESM，具名导出 full）', () => {
    const html = render('你好 :smile:')
    expect(html).toContain('😄')
  })

  it('高亮插件可用（markdown-it-mark）', () => {
    const html = render('这是 ==高亮== 文本')
    expect(html).toContain('<mark>高亮</mark>')
  })

  it('任务列表插件可用（@mdit/plugin-tasklist）', () => {
    const html = render('- [x] 已完成\n- [ ] 未完成')
    expect(html).toContain('checkbox')
    expect(html).toContain('checked')
  })
})

describe('2.5 #5 markdown-it-github-alerts 五种警示块', () => {
  const types = ['NOTE', 'TIP', 'IMPORTANT', 'WARNING', 'CAUTION']
  for (const type of types) {
    it(`渲染 [!${type}]`, () => {
      const html = render(`> [!${type}]\n> 警示内容`)
      expect(html).toContain(`markdown-alert-${type.toLowerCase()}`)
      expect(html).toContain('警示内容')
    })
  }
})

describe('2.5 #4 markdown-it-anchor 与 KaTeX 兼容性', () => {
  it('标题生成锚点 id（5.6 大纲跳转依赖它）', () => {
    const html = render('# 一级标题\n\n## 二级标题')
    expect(html).toMatch(/<h1[^>]*id="[^"]+"/)
    expect(html).toMatch(/<h2[^>]*id="[^"]+"/)
  })

  it('行内公式被识别为 KaTeX 结构', async () => {
    const html = await renderWithMath('欧拉公式 $E=mc^2$')
    expect(html).toContain('katex')
  })

  it('块级公式被识别为 KaTeX 结构', async () => {
    const html = await renderWithMath('$$\n\\int_0^1 x^2 dx\n$$')
    expect(html).toContain('katex')
  })
})
