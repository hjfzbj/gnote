// 5.3 Markdown 渲染管线（两阶段）。M0 阶段先落地"能被烟囱测试验证"的部分：
// markdown-it 及其插件的组装与 ESM 兼容性（2.5 的赌注 #4 / #5 / #6）。
//
// 第十章：html 必须为 false（XSS 防线），这是硬要求，不是可选项。

import MarkdownIt from 'markdown-it'
import footnote from 'markdown-it-footnote'
// markdown-it-emoji v3 起仅 ESM 且**没有 default 导出**，只有 bare / light / full
// 三个具名预设（2.2 已提示"v3 起仅 ESM，需确认构建链支持"，此处进一步确认：
// 不仅构建链要支持 ESM，导入方式也必须用具名导入，否则 Rolldown 直接报
// MISSING_EXPORT 且错误信息不指向导入写法）。
import { full as emoji } from 'markdown-it-emoji'
import mark from 'markdown-it-mark'
import alerts from 'markdown-it-github-alerts'
import { tasklist } from '@mdit/plugin-tasklist'
import anchor from 'markdown-it-anchor'

export interface PipelineOptions {
  /** 5.6 大纲跳转依赖标题锚点 id。 */
  headingAnchors?: boolean
}

// markdown-it 15 的默认导出是值（构造签名），不再同时导出同名类型。
export type MarkdownInstance = InstanceType<typeof MarkdownIt>

export function createMarkdown(options: PipelineOptions = {}): MarkdownInstance {
  const md = new MarkdownIt({
    html: false, // 第 10 章：渲染侧 XSS 防线
    linkify: true,
    typographer: false,
    breaks: false,
  })

  md.use(footnote)
  md.use(emoji)
  md.use(mark) // ==高亮==
  md.use(alerts) // > [!NOTE] 五种警示块
  md.use(tasklist) // - [ ] 任务列表

  if (options.headingAnchors !== false) {
    md.use(anchor) // 默认即为"只生成 id，不插 permalink 链接"
  }

  return md
}

// 数学公式插件 @vscode/markdown-it-katex 在 2.3 的**懒加载清单**里，
// 因此这里绝不能顶层静态 import —— 一旦静态引入，KaTeX 所在的 chunk 会被
// Rolldown 提升为入口的静态依赖并写进 index.html 的 modulepreload，
// 首屏立刻多出 ~77 KB gzip（2.5 的 Vite 烟囱实测结论）。
async function mathPlugin() {
  const mod = await import('@vscode/markdown-it-katex')
  return mod.default
}

/** 启用数学公式识别（只识别 $...$ / $$...$$，渲染由懒加载的 KaTeX 负责）。 */
export async function enableMath(md: MarkdownInstance): Promise<void> {
  md.use(await mathPlugin())
}

export function render(markdown: string, options?: PipelineOptions): string {
  return createMarkdown(options).render(markdown)
}

/** 带数学公式的渲染。走异步是因为插件本身按需加载（2.3）。 */
export async function renderWithMath(
  markdown: string,
  options?: PipelineOptions,
): Promise<string> {
  const md = createMarkdown(options)
  await enableMath(md)
  return md.render(markdown)
}
