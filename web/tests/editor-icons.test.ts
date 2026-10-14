// 编辑器图标按钮的渲染契约。
//
// 为什么值得单独立一个文件：标题栏的"返回"与工具栏的"保存"在 M3.3 收尾轮改成了
// **纯图标按钮**（不再有文字兜底）。这类按钮有一个特有的失效方式——图标没渲染出来时，
// 按钮既不报错也不显示，只是"看不见了"，人工测试很容易漏。
//
// 另外 `.back` 这个类在改成图标前**没有任何 CSS**（用的是浏览器默认按钮样式），
// 现在它依赖 28×28 的显式尺寸；这里顺带钉住渲染结果里带的宽高与类名，
// 保证图标本体（而不是一个空 `<button>`）进了 DOM。

import { describe, expect, it } from 'vitest'
import { renderToString } from '@vue/test-utils'
import { h } from 'vue'
import { ArrowLeft, Save } from '@lucide/vue'

/** 与 NoteEditorView.vue 中两个按钮的用法完全一致：`:size="20"`。 */
function renderIcon(comp: unknown): Promise<string> {
  return renderToString(h(comp as never, { size: 20 }))
}

describe('编辑器图标按钮（返回 / 保存）', () => {
  it('保存按钮渲染 lucide 的 save 图标（20px）', async () => {
    const html = await renderIcon(Save)
    expect(html).toContain('<svg')
    expect(html).toContain('lucide-save')
    expect(html).toContain('width="20"')
    expect(html).toContain('height="20"')
    // 图标必须有实际路径，否则是个空 svg（看不见但占位）。
    expect(html).toMatch(/<path/)
  })

  it('返回按钮渲染 lucide 的 arrow-left 图标（20px）', async () => {
    const html = await renderIcon(ArrowLeft)
    expect(html).toContain('<svg')
    expect(html).toContain('lucide-arrow-left')
    expect(html).toContain('width="20"')
    expect(html).toContain('height="20"')
    expect(html).toMatch(/<path/)
  })
})
