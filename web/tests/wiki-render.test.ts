// `[[标题]]` 渲染的回归测试（第六十九轮）。
//
// 这一层是"双链在阅读态看不看得见"的最后一公里：服务端已经把 `[[ ]]` 解析进
// `note_links`，但**正文渲染**若不认这套语法，用户看到的就还是两对方括号。
//
// 判据钉在产物结构上（class + data 属性），不钉 href —— href 是 hydrate 阶段
// 异步回填的，渲染阶段根本没有（也不该有）。

import { describe, expect, it } from 'vitest'
import { render } from '../src/markdown/pipeline'

describe('wiki 链接渲染', () => {
  it('`[[标题]]` 产出占位锚点（class + data-wiki-title，无 href）', () => {
    const html = render('见 [[项目周报]]')
    expect(html).toContain('class="wiki-link"')
    expect(html).toContain('data-wiki-title="项目周报"')
    expect(html).toContain('>项目周报</a>')
    // href 由 hydrate 回填。渲染阶段给 href 会让"未解析"和"已解析"无法区分。
    expect(html).not.toContain('href=')
  })

  it('`[[标题|显示文字]]` 只换显示文字，解析仍按标题', () => {
    const html = render('[[项目周报|上周的周报]]')
    expect(html).toContain('data-wiki-title="项目周报"')
    expect(html).toContain('>上周的周报</a>')
  })

  it('代码块与行内代码里的 `[[ ]]` 保持原样（不是链接）', () => {
    const fenced = render('```\n[[项目周报]]\n```')
    expect(fenced).not.toContain('wiki-link')
    const inline = render('写法是 `[[标题]]`')
    expect(inline).not.toContain('wiki-link')
  })

  it('未闭合 / 跨行 / 空标题都不转换（宁可当原文，也不吞正文）', () => {
    expect(render('[[未闭合')).not.toContain('wiki-link')
    expect(render('[[跨\n行]]')).not.toContain('wiki-link')
    expect(render('[[]]')).not.toContain('wiki-link')
    expect(render('[[   ]]')).not.toContain('wiki-link')
  })

  it('普通 Markdown 链接不受影响', () => {
    const html = render('[文字](https://example.com)')
    expect(html).toContain('href="https://example.com"')
    expect(html).not.toContain('wiki-link')
  })

  it('标题里的尖括号被转义（html:false 之外的第二道防线）', () => {
    const html = render('[[<img src=x onerror=alert(1)>]]')
    expect(html).not.toContain('<img')
    expect(html).toContain('&lt;img')
  })
})
