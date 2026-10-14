// 第三轮 UI 修正：代码块复制按钮必须是**图标按钮**（不要文字）。
//
// 用户实测原话："修正下代码块右上角的复制按钮，不要有文字，也做成符合行业
// 标准的复制按钮图标。"根因在 fence.ts 的阶段一产物：按钮里写死了"复制"
// 两个字，且成功反馈靠改 textContent。
//
// 判据全部跑在**真实渲染产物**上（render() → fenceRenderer），而不是源码
// 字符串：这份 HTML 经 v-html 直接进文档，文字/图标就是用户看到的东西。
// 与 toolbar-selection.test.ts 同一思路——不引 jsdom，用纯函数环节 + 产物
// 断言。点击后的换图标/播报逻辑没有 DOM 可用，由 m33 的源码级判据兜底。

import { describe, expect, it } from 'vitest'
import { render } from '../src/markdown/pipeline'

const DOC = '```go\nfunc main() {}\n```'

describe('第三轮 UI：复制按钮图标化', () => {
  const html = render(DOC)

  it('按钮存在且挂在外层 .code-block 上（阶段二替换 <pre> 不影响它）', () => {
    // M3.2-R8：按钮在 <pre> 内会被 Shiki 产物整体替换掉。
    expect(html).toMatch(/<div class="code-block"[^>]*>/)
    expect(html).toMatch(/<button class="code-copy"[^>]*>/)
  })

  it('按钮里是 SVG 图标，剥掉图标后不剩任何文字', () => {
    // 直接根因判据：修复前按钮 innerHTML 是"复制"两个汉字。
    const m = html.match(/<button class="code-copy"[^>]*>([\s\S]*?)<\/button>/)
    expect(m).not.toBeNull()
    const inner = m![1] ?? ''
    expect(inner).toMatch(/^<svg[\s\S]*<\/svg>$/)
    expect(inner.replace(/<svg[\s\S]*?<\/svg>/g, '').trim()).toBe('')
  })

  it('图标是 lucide copy 的标准路径（与工具栏图标同源）', () => {
    // 路径与 node_modules/@lucide/vue@1.56.0 的 icons/copy.mjs 逐一对应，
    // 两侧一起随包升级，不会出现"工具栏是新的、代码块是旧的"。
    expect(html).toContain('<rect width="14" height="14" x="8" y="8" rx="2" ry="2"/>')
    expect(html).toContain('d="M4 16c-1.1 0-2-.9-2-2V4c0-1.1.9-2 2-2h10c1.1 0 2 .9 2 2"')
  })

  it('图标带 code-copy-ico 类（fence.ts 与 markdown.css 的挂钩点）', () => {
    // 换图标（copy→check）靠这个类定位 DOM；CSS 也靠它布局。
    // 少这个类，成功态换图标与样式会同时静默失效。
    expect(html).toContain('class="code-copy-ico"')
  })

  it('无障碍语义不丢：aria-label + 状态播报位', () => {
    // 图标按钮没有文字，语义全靠 aria-label；复制结果靠 live region（4.13）。
    expect(html).toMatch(/<button class="code-copy"[^>]*aria-label="复制代码"/)
    expect(html).toMatch(/<span class="code-copy-live"[^>]*aria-live="polite"/)
  })

  it('原始文本仍留在 data-code（复制取它，不是高亮后的 textContent）', () => {
    // M3.2-R8 的判据不能因图标化丢失：复制出来必须带行号污染前的原文。
    expect(html).toContain('data-code="func main() {}')
  })

  it('mermaid 块没有复制按钮（该分支不走 .code-block 包装）', () => {
    const mm = render('```mermaid\ngraph TD\n```')
    expect(mm).toContain('class="mermaid"')
    expect(mm).not.toContain('code-copy')
  })
})
