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
import { lineNumbers } from './lines'
import { fenceRenderer } from './fence'
import { wikiLinkPlugin } from './wiki'
import { getStrictBreaks } from '../state/typography'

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
    /*
     * 【第六十三轮】严格换行（对标 Obsidian Editor 的 "Strict line breaks"）。
     * Markdown 规范默认忽略单个换行（渲染为空格），需行尾两空格或空行才换行；
     * 开启后单个换行即 `<br>`。默认值由 typography.ts 的本地镜像首屏同步给出，
     * 改设置会派发事件触发重新渲染（见 NoteEditorView 的监听）。
     */
    breaks: getStrictBreaks(),
  })

  md.use(footnote)
  md.use(emoji)
  md.use(mark) // ==高亮==
  md.use(alerts) // > [!NOTE] 五种警示块

  // 【M3.4】任务列表必须**可点击**（5.3.1 表格），插件默认 `disabled: true`。
  // 只把 CSS 的 pointer-events 打开是不够的 —— 禁用的 input 不会派发 click，
  // 预览区勾选会静默失效。必须在渲染层去掉 disabled 属性。
  md.use(tasklist, { disabled: false })

  // 自研 fence renderer：输出占位，高亮在阶段二（5.3.1 / 5.3.2）。
  fenceRenderer(md)

  // 第六十九轮：`[[标题]]` / `[[标题|显示]]` → 占位 `<a data-wiki-title>`，
  // href 由 `wikiLink.ts` 异步解析回填（见该文件顶部说明）。
  wikiLinkPlugin(md)

  // 行号插件放在最后：它要给 checkbox_input 打 data-line，而 checkbox 是
  // tasklist 在 core 阶段才插入的 token（见 lines.ts 的顺序说明）。
  lineNumbers(md)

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

  /*
   * 【审查修正 M3.2-R29】原实现只取 `mod.default`，而实测**每篇笔记都报
   * "公式插件加载失败"** —— 说明取到的不是函数。
   *
   * 该包是 CJS（`module.exports = fn`）。不同打包器 / interop 配置下，动态
   * import 的形态可能是 `{ default: fn }`，也可能整个模块对象就是 fn 本身。
   * 只认 `default` 时后者会拿到 undefined，`md.use(undefined)` 抛错。
   *
   * 修复：两种形态都认，并**显式校验是函数** —— 不是函数就抛带真实类型的错，
   * 而不是让 `md.use` 抛一句无信息量的错。
   */
  /*
   * 【审查修正 M3.2-R34】上一版只解一层 default，实测**仍然每篇都降级**。
   * 只解一层不够：该包由 TS 编译为 CJS（exports.default = fn 且带 __esModule），
   * 再经打包器 interop 后，动态 import 的结果可能是
   *   fn  /  { default: fn }  /  { default: { default: fn } }
   * 三种形态之一，取决于 optimizeDeps 是否介入、以及是否经过二次 interop。
   *
   * 故改为**逐层剥 default**（最多 3 层，防止 pathological 循环），每层都记录
   * 观察到的形态，失败时把所有层级信息打进错误消息 —— 否则只剩一句"加载失败"，
   * 只能靠猜。
   */
  const seen: string[] = []
  let cur: unknown = mod
  for (let i = 0; i < 3; i++) {
    seen.push(typeof cur)
    if (typeof cur === 'function') return cur as Parameters<MarkdownInstance['use']>[0]
    if (cur && typeof cur === 'object' && 'default' in (cur as object)) {
      cur = (cur as { default: unknown }).default
      continue
    }
    break
  }
  const keys = cur && typeof cur === 'object' ? Object.keys(cur as object).join(',') : '-'
  throw new Error(
    `公式插件导出形态不符：逐层类型=[${seen.join(' → ')}]，keys=${keys}，` +
      `模块=${typeof mod}`,
  )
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
