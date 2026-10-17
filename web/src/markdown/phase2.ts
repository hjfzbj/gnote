// 5.3.1 阶段二：挂载后的异步增强（Shiki / Mermaid / KaTeX / 图片尺寸）。
//
// 设计要点：**阶段一已经把结构与文字渲染完整**，本阶段只是渐进增强。
// 因此这里任何一步失败都必须**降级而不抛**——懒加载失败、语法错误、
// 网络中断都不允许让正文消失或整页报错（4.12 错误边界）。

import type { ShikiTransformer } from 'shiki/core'
import { getHighlighter } from './shiki'
// 【审查修正 M3.2-R7】transformers 原本直接 `import('@shikijs/transformers')`，
// 绕过了 lazy.ts —— 而 lazy.ts 里已经定义了 loadShikiTransformers 却无人调用。
// 统一走 lazy.ts：懒加载入口只有一处，vite.config 的分片规则才好对齐（2.3）。
import { loadMermaid, loadKaTeX, loadShikiTransformers } from './lazy'

/** 5.14：图片显示尺寸对应的 class。 */
type ImageSize = 'small' | 'medium' | 'full'

const SIZE_CLASS: Record<ImageSize, string> = {
  small: 'img-small',
  medium: 'img-medium',
  full: 'img-full',
}

export interface EnhanceOptions {
  /** 快速输入时取消上一次未完成的异步阶段（5.3.1 渲染时机约束）。 */
  signal?: AbortSignal
  /** 5.14：metadata.imageSizes，键为附件 uid。 */
  imageSizes?: Record<string, ImageSize>
}

function aborted(signal?: AbortSignal): boolean {
  return signal?.aborted === true
}

/** 阶段二：代码块高亮。失败时保留阶段一的纯文本块（可读，只是没有颜色）。 */
async function highlightCode(container: HTMLElement, signal?: AbortSignal): Promise<void> {
  const nodes = Array.from(container.querySelectorAll<HTMLElement>('[data-shiki-lang]'))
  if (nodes.length === 0) return

  // 【审查修正 M3.2-R13】此前写作 `mod.transformerLineNumbers` —— 该导出
  // **不存在**。@shikijs/transformers 的实际导出是 `transformerRenderLineNumber`
  // （旧名 transformerLineNumbers 已移除，见 @shikijs/transformers 的
  // index.d.mts:235）。
  //
  // 后果不是编译失败，而是**静默失效**：`mod.transformerLineNumbers` 求值为
  // undefined，于是下面的 transformers 恒为空数组，行号 transformer 从未生效 ——
  // 界面上表现为"代码块没有行号"，不报任何错，极难定位。
  //
  // 沙箱抓不到它：@shikijs/transformers 的类型声明在沙箱装不上，该表达式退化
  // 为 any，tsc 看不见；只有本地 npm ci 装齐类型后才会暴露（本地报 TS2551）。
  // 这是"沙箱豁免 TS2307"这一设计的固有盲区，凡引用第三方 API 名称的代码，
  // 其 API 名都必须逐个核对真实导出，不能凭印象写。
  let makeLineNumbers: (() => ShikiTransformer) | undefined
  try {
    // 行号是 5.3.1 要求的可选增强，加载失败不影响高亮本身。
    const mod = await loadShikiTransformers()
    makeLineNumbers = mod.transformerRenderLineNumber
  } catch {
    makeLineNumbers = undefined
  }
  if (aborted(signal)) return

  const hl = await getHighlighter()
  if (aborted(signal)) return

  /*
   * 【M3 第 4 批 · 性能】**双主题一次生成**，切换主题时零成本。
   *
   * 原实现按当前主题二选一生成**单份**内联色值，于是每次切主题都必须把页面上
   * 所有代码块重新 `codeToHtml` 一遍 —— 长文里那是几十次正则引擎调用，切换会
   * 明显卡顿，且切完之前代码块配色与界面不一致。
   *
   * `defaultColor: false` 让 Shiki 输出 `--shiki-light` / `--shiki-dark` 两组
   * **CSS 变量**（而不是写死一个 `color`），由 markdown.css 里两条规则按主题
   * 取值。于是切主题是**纯 CSS 变量切换**，不碰 DOM、不重排、不重绘。
   *
   * 两份主题早已随 highlighter 一起加载（shiki.ts 的 themes 数组），不增加
   * 任何产物体积 —— 这是本方案成立的前提。
   */
  const shikiThemes = { light: 'github-light', dark: 'github-dark' }

  for (const pre of nodes) {
    if (aborted(signal)) return
    const lang = pre.getAttribute('data-shiki-lang') || 'plaintext'
    // 原始文本必须在**高亮前**取：高亮会替换 innerHTML，之后 textContent 会混入
    // 行号 transformer 的产物。
    const code = pre.textContent ?? ''

    let html: string | null = null
    const transformers: ShikiTransformer[] = makeLineNumbers ? [makeLineNumbers()] : []
    try {
      html = hl.codeToHtml(code, { lang, themes: shikiThemes, defaultColor: false, transformers })
    } catch {
      // 【审查修正 M3.2-R6】5.3.2 明确要求"未知语言 → plaintext 兜底"。
      // 此前 catch 后什么都不做，块就停在纯文本；虽然视觉接近，但那是"没高亮"
      // 而不是"按 plaintext 高亮"，且用户无从区分"语言不支持"与"高亮失败"。
      // 这里显式降级到 plaintext，失败才保留纯文本。
      try {
        html = hl.codeToHtml(code, { lang: 'plaintext', themes: shikiThemes, defaultColor: false, transformers })
      } catch {
        html = null
      }
    }
    if (!html) continue // 彻底失败：不改变 DOM，阶段一的文本仍在。

    // 只替换 <pre> 自身的内容，外层 .code-block 与复制按钮不受影响。
    const frag = document.createElement('div')
    frag.innerHTML = html
    const rendered = frag.querySelector('pre')
    if (!rendered) continue

    // 保留 data-line（5.6 同步滚动 / 5.3.1 任务定位依赖它）。
    const line = pre.getAttribute('data-line')
    if (line) rendered.setAttribute('data-line', line)
    // 【审查修正 M3.2-R9】必须把 data-shiki-lang 透传给替换后的节点。
    // 此前替换后该属性丢失，于是第二次 enhance（例如主题切换后重跑）再也
    // 查不到这些块 —— 表现为"切了主题，旧代码块颜色不跟着变"，且不报错。
    if (pre.hasAttribute('data-shiki-lang')) {
      rendered.setAttribute('data-shiki-lang', pre.getAttribute('data-shiki-lang') as string)
    }
    pre.replaceWith(rendered)
  }
}

/** 阶段二：Mermaid。懒加载失败时降级为"源码 + 一行提示"。 */
async function renderMermaid(container: HTMLElement, signal?: AbortSignal): Promise<void> {
  const nodes = Array.from(container.querySelectorAll<HTMLElement>('.mermaid'))
  if (nodes.length === 0) return

  try {
    const mod = await loadMermaid()
    if (aborted(signal)) return
    const mermaid = (mod as { default?: unknown }).default ?? mod
    const run = (mermaid as { run: (o: unknown) => Promise<unknown> }).run
    // suppressErrors: true —— 语法错误显示红框，不整页崩溃（5.3.3）。
    await run({ nodes, suppressErrors: true })
  } catch {
    for (const n of nodes) {
      const tip = document.createElement('div')
      tip.className = 'mermaid-fallback-tip'
      tip.textContent = '流程图渲染失败，已显示源码'
      n.parentElement?.insertBefore(tip, n)
    }
  }
}

/**
 * 阶段二：KaTeX 回填。
 *
 * @vscode/markdown-it-katex 在多数版本下会**直接产出 katex 标记**（基线
 * web/tests/markdown.test.ts 就是按"包含 katex"断言的）。本函数因此只处理
 * "带 data-expr 的占位节点"，已渲染的则跳过 —— 两种形态都能正常工作，
 * 不需要在两个地方重复渲染。
 */
async function renderMath(container: HTMLElement, signal?: AbortSignal): Promise<void> {
  const nodes = Array.from(
    container.querySelectorAll<HTMLElement>('.katex-inline[data-expr], .katex-block[data-expr]'),
  )
  if (nodes.length === 0) return

  try {
    const mod = await loadKaTeX()
    if (aborted(signal)) return
    const katex = (mod as { default?: unknown }).default ?? mod
    const renderToString = (katex as { renderToString: (e: string, o: unknown) => string })
      .renderToString

    for (const n of nodes) {
      const expr = n.getAttribute('data-expr') ?? ''
      const block = n.classList.contains('katex-block')
      try {
        n.innerHTML = renderToString(expr, { displayMode: block, throwOnError: false })
      } catch {
        // 公式语法错误：显示原始表达式 + 红色标记，不影响同页其他公式（5.3.5）。
        n.textContent = expr
        n.classList.add('katex-error')
      }
    }
  } catch {
    for (const n of nodes) {
      n.textContent = n.getAttribute('data-expr') ?? ''
      n.classList.add('katex-error')
    }
  }
}

/**
 * 图片后处理：按 metadata.imageSizes 追加尺寸 class（5.14）。
 *
 * 导出是为了**就地改档**：改尺寸不改变正文，重渲染产出的 HTML 与旧值逐字节
 * 相同，`watch(html)` 不会触发、阶段二也不会重跑 —— 于是"右键改尺寸"在界面上
 * 毫无变化。尺寸变化这条路径必须直接对**现有 DOM** 打 class，而不是等重渲染。
 *
 * 先移除三档再按当前档位加：就地改档时旧 class 仍在 DOM 上，只 add 会残留
 * 两个档位（`img-small img-medium`），CSS 谁赢取决于源码顺序而不是用户选择。
 */
export function applyImageSizes(
  container: HTMLElement | null,
  sizes?: Record<string, ImageSize>,
): void {
  if (!container) return
  const imgs = Array.from(container.querySelectorAll<HTMLImageElement>('img'))
  for (const img of imgs) {
    img.classList.remove(SIZE_CLASS.small, SIZE_CLASS.medium, SIZE_CLASS.full)
    if (!sizes) continue
    // imageSizes 的键是附件 uid；附件 URL 形如 /api/attachments/<uid>/content。
    const m = /\/api\/attachments\/([^/]+)\/content/.exec(img.getAttribute('src') ?? '')
    if (!m) continue
    const size = sizes[m[1]]
    if (!size) continue
    img.classList.add(SIZE_CLASS[size])
  }
}

/**
 * 阶段二入口。
 *
 * 三步之间都检查 signal：快速输入时上一次的异步阶段必须能被取消，
 * 否则多个渲染任务堆积，后完成的会覆盖先完成的（正文与高亮错位）。
 */
export async function enhance(container: HTMLElement, opts: EnhanceOptions = {}): Promise<void> {
  applyImageSizes(container, opts.imageSizes)
  await highlightCode(container, opts.signal)
  await renderMermaid(container, opts.signal)
  await renderMath(container, opts.signal)
}
