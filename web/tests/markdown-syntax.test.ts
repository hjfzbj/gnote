// 第 1 章「正文纯净性」的**语法矩阵**判据（第五十七轮）。
//
// 为什么单独成文件，而不是塞进 markdown.test.ts：那个文件钉的是 2.5 的
// **插件赌注**（哪个包能不能用），本文件钉的是 1.2 的两张表 ——
//   · 「例外语法清单」七项**必须生效**（Mermaid / 公式 / 脚注 / Emoji /
//     ==高亮== / GitHub 警示块 / [[标题]] Wiki 链接）；
//   · 「明确不使用的正文约定」七项**必须降级为纯文本**（不报错、不崩版）。
// 前者缺一项 = 功能没做完；后者多一项 = 正文纯净性被破坏。
//
// 另补 GFM 本体：方案书说「正文遵循 GFM 标准」，那表格对齐、删除线、自动
// 链接、硬换行、嵌套列表这些也得逐条钉住 —— 只钉插件不钉语法，等于只验
// 了"包装上了"，没验"内容对不对"。

import { describe, expect, it } from 'vitest'
import { render, renderWithMath } from '../src/markdown/pipeline'

/** 去掉标签后的纯文本，用于判断「是否降级为纯文本」。 */
function textOf(html: string): string {
  return html.replace(/<[^>]+>/g, '')
}

describe('GFM 本体（1.2「正文遵循 GFM 标准」）', () => {
  it('表格 + 列对齐', () => {
    const html = render('| 左 | 中 | 右 |\n|:--|:--:|--:|\n| 1 | 2 | 3 |')
    // 不能钉 `<table>`：lines.ts 会给块级元素补 data-line（5.6 同步滚动依赖）
    expect(html).toContain('<table')
    expect(html).toContain('<th')
    // markdown-it 把对齐写成列上的 text-align
    expect(html).toMatch(/text-align:\s*left/)
    expect(html).toMatch(/text-align:\s*center/)
    expect(html).toMatch(/text-align:\s*right/)
  })

  it('删除线 ~~x~~ → <s>', () => {
    expect(render('~~删除~~')).toContain('<s>删除</s>')
  })

  it('裸 URL 自动成链（linkify）', () => {
    const html = render('见 https://example.com/a 一页')
    expect(html).toMatch(/<a[^>]+href="https:\/\/example\.com\/a"/)
  })

  it('裸邮箱自动成链', () => {
    expect(render('联系 me@example.com')).toMatch(/href="mailto:me@example\.com"/)
  })

  it('行内代码 / 围栏代码 / 缩进代码三种形态', () => {
    expect(render('`code`')).toContain('<code>code</code>')
    expect(render('```\nx\n```')).toContain('class="code-block"')
    expect(render('    indented')).toMatch(/<pre[^>]*><code>indented/)
  })

  it('硬换行：行尾两个空格 → <br>（breaks:false 不等于吞掉硬换行）', () => {
    expect(render('第一行  \n第二行')).toContain('<br>')
  })

  it('软换行保持为空格（GFM 的 .md 语义，不是 GitHub 评论区的语义）', () => {
    const html = render('第一行\n第二行')
    expect(html).not.toContain('<br>')
    expect(textOf(html)).toContain('第一行\n第二行')
  })

  it('嵌套列表与有序列表起始序号', () => {
    const html = render('3. 三\n4. 四\n   - 子项')
    expect(html).toContain('start="3"')
    expect(html).toContain('<ul>')
  })

  it('引用块与分隔线', () => {
    expect(render('> 引用')).toContain('<blockquote')
    expect(render('---')).toContain('<hr')
  })

  it('图片与链接', () => {
    expect(render('![图](/api/attachments/abc/content)')).toMatch(/<img[^>]+src="\/api\/attachments\/abc\/content"/)
    expect(render('[文字](/note/V1StGXR8_Z5jdHi6B-myT)')).toMatch(/href="\/note\/V1StGXR8_Z5jdHi6B-myT"/)
  })

  it('反斜杠转义（GFM 与 CommonMark 同）', () => {
    expect(render('\\*不是斜体\\*')).not.toContain('<em>')
  })
})

describe('1.2 例外语法清单（七项必须生效）', () => {
  it('① Mermaid：围栏交给阶段二，源码原样保留、不进 Shiki', () => {
    const html = render('```mermaid\ngraph LR\n  A --> B\n```')
    expect(html).toContain('class="mermaid"')
    expect(html).toContain('graph LR')
    // 关键：不能带 data-shiki-lang，否则阶段二会把它当代码高亮，输出垃圾
    expect(html).not.toContain('data-shiki-lang')
  })

  it('② 数学公式：行内 $...$ 产出 katex 结构', async () => {
    const html = await renderWithMath('质能方程 $E=mc^2$')
    expect(html).toContain('class="katex"')
    expect(html).toContain('katex-html')
  })

  it('② 数学公式：块级 $$...$$ 产出 katex-display（横滑规则的挂载点）', async () => {
    const html = await renderWithMath('$$\n\\sum_{i=1}^{n} i\n$$')
    expect(html).toContain('katex-display')
  })

  it('② 数学公式：多行环境 aligned 不被拆散', async () => {
    const html = await renderWithMath('$$\n\\begin{aligned}\na &= b \\\\\nc &= d\n\\end{aligned}\n$$')
    expect(html).toContain('katex-display')
    expect(html).not.toContain('katex-error')
  })

  it('② 数学公式：非法表达式降级而不抛（throwOnError:false）', async () => {
    const html = await renderWithMath('$\\frac{1}{$')
    expect(html).toContain('katex')
  })

  it('③ 脚注：正文引用 + 底部定义', () => {
    const html = render('正文[^1]\n\n[^1]: 脚注内容')
    expect(html).toContain('footnote-ref')
    expect(html).toContain('footnote-backref')
  })

  it('④ Emoji：:smile: 与 :+1:', () => {
    expect(render(':smile:')).toContain('😄')
    expect(render(':+1:')).toContain('👍')
  })

  it('⑤ 高亮：==text== → <mark>', () => {
    expect(render('这是 ==高亮== 文本')).toContain('<mark>高亮</mark>')
  })

  it('⑥ GitHub 警示块：五种类型各自成型且带标题', () => {
    for (const t of ['NOTE', 'TIP', 'IMPORTANT', 'WARNING', 'CAUTION']) {
      const html = render(`> [!${t}]\n> 内容`)
      expect(html).toContain(`markdown-alert-${t.toLowerCase()}`)
      expect(html).toContain('markdown-alert-title')
      expect(html).toContain('内容')
    }
  })

  it('⑦ Wiki 链接：[[标题]] → 占位 <a data-wiki-title>（href 由 resolve 回填）', () => {
    const html = render('见 [[某篇笔记]]')
    expect(html).toContain('<a class="wiki-link" data-wiki-title="某篇笔记">某篇笔记</a>')
  })

  it('⑦ Wiki 链接：[[标题|显示文字]] 显示别名、用标题解析', () => {
    const html = render('见 [[某篇笔记|别名]]')
    expect(html).toContain('data-wiki-title="某篇笔记"')
    expect(html).toContain('>别名</a>')
  })

  it('⑦ Wiki 链接：跨行 / 内嵌方括号等非法形态降级为纯文本', () => {
    expect(render('[[某篇\n笔记]]')).not.toContain('wiki-link')
    expect(render('[[a[b]]')).not.toContain('wiki-link')
    expect(render('[[]]')).not.toContain('wiki-link')
  })
})

describe('1.2 明确不使用的正文约定（七项必须降级为纯文本）', () => {
  it('① 不使用 #行内标签 —— 行内 #tag 不得被特殊处理', () => {
    const html = render('这是 #标签 不是标题')
    expect(html).not.toContain('<h1')
    expect(textOf(html)).toContain('#标签')
  })

  it('② 不使用 Frontmatter —— YAML 头按普通文本/分隔线处理，不解析成元数据', () => {
    const html = render('---\ntitle: 标题\ntags: [a]\n---\n正文')
    // 出现 <hr> 是 CommonMark 对 `---` 的正常解释；要紧的是没有元数据表格之类
    expect(html).not.toContain('<table')
    expect(textOf(html)).toContain('title: 标题')
  })

  it('③ 不使用上下标 ~text~ / ^text^', () => {
    expect(render('H~2~O')).not.toContain('<sub>')
    expect(render('x^2^')).not.toContain('<sup>')
  })

  it('④ 不使用容器/折叠块 :::', () => {
    const html = render('::: note\n内容\n:::')
    expect(html).not.toContain('<div class="note"')
    expect(textOf(html)).toContain(':::')
  })

  it('⑤ 不使用插入文本 ++text++ 与注释 %%text%%', () => {
    expect(render('++插入++')).not.toContain('<ins>')
    const html = render('%%注释%%')
    expect(textOf(html)).toContain('%%注释%%')
  })

  it('⑥ 不使用定义列表', () => {
    const html = render('术语\n: 定义')
    expect(html).not.toContain('<dl>')
    expect(html).toContain('<p')
  })

  it('⑦ 不使用图片尺寸语法 —— 整段按纯文本，不产出 <img>', () => {
    /*
     * `![alt](/x.png =100x200)` 在 CommonMark 里**不是图片**：destination 里不能
     * 出现空格，`=100x200` 也不是合法的 title 定界形式，于是整段退回纯文本。
     * 这正是「不使用图片尺寸语法」想要的结果 —— 尺寸由 metadata + CSS 类控制
     * （5.14），正文里写 `=WxH` 只会被当普通字符，不会被误当成可执行属性。
     * Obsidian 认这个写法，GitHub 不认；本项目向 GFM 看齐。
     */
    const html = render('![alt](/x.png =100x200)')
    expect(html).not.toContain('<img')
    expect(textOf(html)).toContain('=100x200')
  })
})

describe('常见陷阱（写错不会报错、只会悄悄变形的那几类）', () => {
  it('金额里的 $ 不得被当成公式定界符', async () => {
    // 行业口径（Obsidian / Typora / GitHub）：开定界符后紧跟空白即不是公式。
    // 少了这条，一篇写预算的笔记会整段变成 KaTeX 报错红字。
    const html = await renderWithMath('预算 $5 与 $10 之间，合计 $15。')
    expect(html).not.toContain('class="katex')
    expect(textOf(html)).toContain('$5')
  })

  it('行内代码里的 $ 不当公式', async () => {
    const html = await renderWithMath('写 `$x$` 表示变量')
    expect(html).toContain('<code>$x$</code>')
    expect(html).not.toContain('class="katex')
  })

  it('转义的 \\$ 保持字面', async () => {
    const html = await renderWithMath('价格 \\$5')
    expect(html).not.toContain('class="katex')
    expect(textOf(html)).toContain('$5')
  })

  it('表格单元格内转义的竖线 \\| 不分列', () => {
    const html = render('| a \\| b | c |\n|---|---|\n| 1 | 2 |')
    expect(html.match(/<td/g)?.length).toBe(2)
    expect(textOf(html)).toContain('a | b')
  })

  it('同一脚注被引用两次：两处引用都成立', () => {
    const html = render('甲[^n] 乙[^n]\n\n[^n]: 注释')
    expect(html.match(/footnote-ref/g)?.length).toBe(2)
    expect(html).toContain('注释')
  })

  it('警示块内可嵌列表与代码块', () => {
    const html = render('> [!NOTE]\n>\n> - 列表项\n>\n> ```js\n> let a = 1\n> ```')
    expect(html).toContain('markdown-alert-note')
    expect(html).toContain('<li')
    expect(html).toContain('let a = 1')
  })

  it('中文紧邻强调标记（CJK 不做词边界）', () => {
    expect(render('这是**加粗**，紧跟标点')).toContain('<strong>加粗</strong>')
    expect(render('这是*斜体*文字')).toContain('<em>斜体</em>')
  })

  it('块级公式夹在正文中间不吞掉前后段落', async () => {
    const html = await renderWithMath('前文\n\n$$\na=b\n$$\n\n后文')
    expect(html).toContain('katex-display')
    expect(textOf(html)).toContain('前文')
    expect(textOf(html)).toContain('后文')
  })

  it('表格里的行内代码含竖线：按 GFM 口径仍分列（须写 \\| 转义）', () => {
    // GFM 规定表格里 `|` 一律是分隔符，**代码跨度也不例外** —— 这是 GFM 与
    // 直觉最不符的一处，GitHub 同样如此。判据钉住"3 列"，是为了防止哪天有人
    // 给它加一条"代码优先"的自研规则，那会让同一段正文在导出到 GitHub 后分列
    // 结果不一致（违反 1.2「转换前后始终是纯 GFM」）。
    const html = render('| `a|b` | x |\n|---|---|---|\n| 1 | 2 | 3 |')
    // 数 `<th ` 而不是 `<th`：`<thead>` 也以 `<th` 开头
    expect(html.match(/<th[ >]/g)?.length).toBe(3)
  })
})

describe('未知语言 / 非法语法不破坏版面（1.2 共同约束）', () => {
  it('未知语言的围栏仍产出可复制的代码块', () => {
    const html = render('```not-a-lang\nx = 1\n```')
    expect(html).toContain('class="code-block"')
    expect(html).toContain('data-shiki-lang="not-a-lang"')
    // data-code 带尾部换行（围栏内容原样保留），故只钉前缀
    expect(html).toContain('data-code="x = 1')
  })

  it('未闭合的围栏不吞掉后文（CommonMark 会一直含到文末，但不能崩）', () => {
    const html = render('```js\nconsole.log(1)')
    expect(html).toContain('class="code-block"')
    expect(html).toContain('console.log(1)')
  })

  it('畸形表格回退为段落', () => {
    const html = render('| a | b\n| 1 |')
    expect(html).not.toContain('<table')
    expect(html).toContain('<p')
  })
})
