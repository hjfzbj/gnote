// 5.3.1 阶段二：挂载后的异步增强（Shiki / Mermaid / KaTeX / 图片尺寸）。
//
// 设计要点：**阶段一已经把结构与文字渲染完整**，本阶段只是渐进增强。
// 因此这里任何一步失败都必须**降级而不抛**——懒加载失败、语法错误、
// 网络中断都不允许让正文消失或整页报错（4.12 错误边界）。

import type { ShikiTransformer } from 'shiki/core'
import { THEME_CHANGE_EVENT } from '../theme'
import { getHighlighter } from './shiki'
import { transformerColorContrast } from './contrast'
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

  /*
   * 【第 30 轮 · 主题死角】github 两套配色里本来就有低于 WCAG AA 的 token 色
   * （浅色族常量色 #e36209 在 #ffffff 上 3.49:1、深色族注释色 #6a737d 在
   * #24292e 上 3.05:1）。它们不在 tokens.css 的令牌体系内，静态判据看不见，
   * 只有把页面渲染出来量真实前景/背景才会暴露。
   *
   * 校正器只微调**不达标的那些**，达标颜色原样返回，因此视觉上几乎没有变化，
   * 但整套高亮从此满足 AA。放在 transformers 里而不是事后遍历 DOM：这里
   * 每个 token 只算一次，且与行号 transformer 同一批产物，不会二次改动 DOM。
   */
  const contrast = transformerColorContrast(hl, shikiThemes)

  for (const pre of nodes) {
    if (aborted(signal)) return
    const lang = pre.getAttribute('data-shiki-lang') || 'plaintext'
    // 原始文本必须在**高亮前**取：高亮会替换 innerHTML，之后 textContent 会混入
    // 行号 transformer 的产物。
    const code = pre.textContent ?? ''

    let html: string | null = null
    const transformers: ShikiTransformer[] = [
      ...(makeLineNumbers ? [makeLineNumbers()] : []),
      contrast,
    ]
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

/* ── Mermaid（第五十六轮补齐配置与响应式）───────────────────────────────
 *
 * 这一块在第五十六轮之前是**从未真正生效过**的：CSP 缺 `'wasm-unsafe-eval'`
 * 让前面的 Shiki 一步抛错，`enhance()` 整条链断在那里（详见 csp.go 与 enhance
 * 的注释）。也就是说下面这些配置此前既没被验证过、也没被谁看见过 —— 接上之后
 * 才暴露出三个"默认值不适合本项目"的问题，一并在这里处理：
 *
 * ① **主题**：mermaid 默认 `theme: 'default'`（浅色）。本应用有六个主题、其中
 *    三个是深色，深色界面里浮出一块白底流程图，比不渲染更刺眼。故按当前
 *    `.dark` 类选 `'dark'` / `'default'`；
 * ② **字体**：默认 `trebuchet ms, verdana, arial` —— 图里的中文会掉到系统回退
 *    字体，与正文完全不是一套字形。改为与 tokens.css 同一份字体栈；
 * ③ **响应式**：默认 `useMaxWidth: true` 会把图**等比缩小到容器宽**。375px 的
 *    手机上，一张 900px 宽的流程图被压到 343px ≈ 38%，字高从 16px 掉到 6px，
 *    整张图变成一团灰。本项目对表格与代码块的口径是"**能滑就不裁**"，流程图
 *    照同一口径：保留自然宽，容器横滑（`pre.mermaid` 已经有 `overflow-x:auto`）。
 *
 * 这三个默认值没有一个会报错，全都是"渲染成功但观感错"，所以只看"有没有
 * svg"的判据一条都发现不了。
 */

/** 把 `"900px"` 这类行内样式解析成数字；`"100%"` 之类返回 0（不能当像素用）。 */
function pxOf(raw: string | null | undefined): number {
  const m = /^([\d.]+)px$/.exec((raw ?? '').trim())
  return m ? Number(m[1]) : 0
}

/**
 * 按容器宽度决定 svg 的实际宽（"能滑就不裁"的具体口径）。
 *
 * 三档判据，取第一条成立的：
 *
 *   · 自然宽 ≤ 容器内宽 → **就用自然宽**（不放大；把一张 300px 的图画到 800px
 *     只会让线条变粗、留白变大，信息量没变）；
 *   · 容器本身够宽（≥ 560px，桌面/平板横屏）→ **缩到容器宽**，此时缩放比
 *     最坏也就 560/自然宽，字仍然读得清，换来"整张图一眼看全"；
 *   · 容器太窄（手机竖屏）→ **保自然宽，横向滚动**。缩到 343px 时 1030px 的
 *     流程图只剩 33%，字高从 16px 掉到 5px —— 那不是"适配"，是把它变成装饰。
 *
 * 560 这个数不是拍脑袋：mermaid 默认字号 16px，缩到 560/1030 ≈ 54% 时字高
 * 约 8.6px，已是正文可读下限（--fs-12 为 12px）；再小就只能靠滑。
 */
const MERMAID_FIT_FLOOR = 560

function fitSvg(svg: Element | null): void {
  if (!svg) return
  const el = svg as SVGSVGElement
  const host = el.parentElement
  if (!host) return

  // 自然宽只算一次，之后跟着节点走：容器宽会随窗口变，自然宽不会。
  let natural = Number(el.dataset.mermaidNatural ?? 0)
  if (!natural) {
    natural = pxOf(el.style.maxWidth) || el.viewBox?.baseVal?.width || 0
    if (!natural) return
    el.dataset.mermaidNatural = String(natural)
  }

  const cs = getComputedStyle(host)
  const inner =
    host.clientWidth - (parseFloat(cs.paddingLeft) || 0) - (parseFloat(cs.paddingRight) || 0)
  if (!Number.isFinite(inner) || inner <= 0) return

  const width =
    natural <= inner ? natural : inner >= MERMAID_FIT_FLOOR ? inner : natural

  // mermaid 写的是 `width="100%"` + `max-width:<自然宽>px`，撤掉上限才能按我们
  // 算出的宽度落地。
  el.style.maxWidth = 'none'
  el.style.width = `${Math.round(width)}px`
  // 高度交给 viewBox + preserveAspectRatio：mermaid 可能同时写了 px 高，
  // 留着它会在改宽之后把图拉变形（宽变了高没变）。
  el.removeAttribute('height')
  el.style.height = 'auto'
}

/** 窗口尺寸变化时重算所有已渲染 svg 的宽度（只改样式，不重画图）。 */
function refitAllMermaid(): void {
  for (const svg of Array.from(document.querySelectorAll('.mermaid svg'))) fitSvg(svg)
}

let refitPending = false
if (typeof window !== 'undefined') {
  window.addEventListener('resize', () => {
    if (refitPending) return
    refitPending = true
    requestAnimationFrame(() => {
      refitPending = false
      refitAllMermaid()
    })
  })
}

/** 读取当前主题下的 mermaid 全局配置。 */
function mermaidConfig(): Record<string, unknown> {
  const dark = document.documentElement.classList.contains('dark')
  return {
    startOnLoad: false,
    // 笔记正文来自用户输入，图上文字一律按纯文本处理（不解析 HTML 标签）。
    securityLevel: 'strict',
    theme: dark ? 'dark' : 'default',
    fontFamily:
      '-apple-system, "Segoe UI", "PingFang SC", "Microsoft YaHei", sans-serif',
  }
}

/** 真正跑渲染：节点已收集好，初次渲染与"切主题重渲染"共用这一段。 */
async function runMermaid(nodes: HTMLElement[], signal?: AbortSignal): Promise<void> {
  if (nodes.length === 0) return

  try {
    const mod = await loadMermaid()
    if (aborted(signal)) return
    const mermaid = (mod as { default?: unknown }).default ?? mod
    const api = mermaid as {
      initialize?: (o: unknown) => void
      run: (o: unknown) => Promise<unknown>
    }
    // initialize 是全局设置，每次渲染前重设一遍 —— 期间可能切过主题。
    api.initialize?.(mermaidConfig())
    /*
     * 源码快照：切主题必须按**源码**重画，而渲染后节点的 textContent 已经是
     * svg 标记（拿它再渲染一次等于把 svg 当流程图语法喂进去）。快照只写一次，
     * 正文变了 Vue 会重建节点，自然带上新源码。
     */
    for (const n of nodes) {
      if (!n.dataset.mermaidSrc) n.dataset.mermaidSrc = n.textContent ?? ''
    }
    // suppressErrors: true —— 语法错误显示红框，不整页崩溃（5.3.3）。
    await api.run({ nodes, suppressErrors: true })
    /*
     * 【第八十一轮】"标了 processed 却没有 svg" 必须当成**没渲染**处理。
     *
     * mermaid 的 `run()` 是 `node.dataset.processed = 'true'` 之后才异步产出
     * svg 的；`suppressErrors` 会把 run 内部抛的错一并吞掉 —— 于是在慢机器上
     * （或上一轮渲染还没落地就被又一次 run 追上）会出现一个**永久空框**：
     * 没有图、没有降级提示、后续重画还会因为 processed 存在而被跳过。
     * 全量回归里表现为 acc-ui31-render 的「流程图宽度不变」偶发 FAIL，
     * 而且每次挂在不同断点（本例 820 / 1440 各出现过）—— 正是竞态的样子。
     *
     * 处置：撤掉标记、还原源码、**重试一次**；仍失败就走降级提示，
     * 让用户看见"为什么没有图"，而不是一个猜不出原因的空白。
     */
    const missing = () => nodes.filter((n) => !n.querySelector('svg'))
    if (missing().length > 0) {
      for (const n of missing()) {
        n.removeAttribute('data-processed')
        n.textContent = n.dataset.mermaidSrc ?? ''
      }
      await api.run({ nodes: missing(), suppressErrors: true })
    }
    for (const n of nodes) fitSvg(n.querySelector('svg'))
    if (missing().length > 0) throw new Error('mermaid 未产出 svg')
  } catch {
    for (const n of nodes) {
      if (n.parentElement?.querySelector('.mermaid-fallback-tip')) continue
      const tip = document.createElement('div')
      tip.className = 'mermaid-fallback-tip'
      tip.textContent = '流程图渲染失败，已显示源码'
      n.parentElement?.insertBefore(tip, n)
    }
  }
}

/** 阶段二：Mermaid。懒加载失败时降级为"源码 + 一行提示"。 */
async function renderMermaid(container: HTMLElement, signal?: AbortSignal): Promise<void> {
  await runMermaid(Array.from(container.querySelectorAll<HTMLElement>('.mermaid')), signal)
}

/**
 * 切主题后重画所有流程图（由下面的全局监听调用）。
 *
 * 为什么必须重画而不是"用 CSS 变量换色"：mermaid 把配色**算进 svg 的结构里**
 * （节点 fill、连线 stroke、文字 fill 都是行内属性/内联样式），不是 CSS 变量。
 * 切主题后不重画，深色界面里就留着一块浅色图。
 *
 * 找节点用 `document` 全量查询而不是登记表：预览可能同时存在于编辑器分屏、
 * 只读页、列表页摘要三处，登记表还要管卸载，反而更容易漏。
 */
export async function rerenderMermaid(): Promise<void> {
  const nodes = Array.from(document.querySelectorAll<HTMLElement>('.mermaid[data-mermaid-src]'))
  if (nodes.length === 0) return
  for (const n of nodes) {
    // mermaid 用 data-processed 记住"已处理"，不撤掉就不会重画。
    n.removeAttribute('data-processed')
    n.textContent = n.dataset.mermaidSrc ?? ''
  }
  await step('流程图（主题切换重绘）', () => runMermaid(nodes))
}

// 主题事件由 theme.ts 广播（detail: { theme, dark }）。放在模块层是因为
// 预览有多处消费方（NotePreview / NoteStubView），逐个挂监听会漏掉其中一个。
if (typeof window !== 'undefined') {
  window.addEventListener(THEME_CHANGE_EVENT, () => {
    void rerenderMermaid()
  })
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
 * 阶段二每一步的**独立执行壳**（第五十六轮）。
 *
 * 为什么必须有它：`enhance` 原先是三行裸 `await`，各步骤内部虽有 try/catch，
 * 但**步骤之外的失败**（例如 `getHighlighter()` 的 promise reject）会直接掀掉
 * 整个 `enhance` —— 后面的 Mermaid 与公式回填一行都跑不到，而 NotePreview 的
 * 外层 catch 又把异常吞了，于是界面上"三件事一起没生效，控制台一句错都没有"。
 *
 * 真实触发条件就发生过一次：CSP 缺 `'wasm-unsafe-eval'` 时 Shiki 的 wasm 引擎
 * 编译被拦，正是这个形态。修复在 `internal/middleware/csp.go`，但**壳子留在
 * 这里**：任何一步的失败都不该连坐其他步，这是两阶段管线的结构性要求。
 *
 * 留一条 `console.warn`：静默降级是给用户看的（正文照常），但完全无声会让
 * 排查者只能靠猜。warn 级别不污染错误计数，也不弹任何 UI。
 */
async function step(label: string, fn: () => Promise<void>): Promise<void> {
  try {
    await fn()
  } catch (err) {
    console.warn(`[preview] ${label}增强失败，已降级：`, err)
  }
}

/**
 * 阶段二入口。
 *
 * 三步之间都检查 signal：快速输入时上一次的异步阶段必须能被取消，
 * 否则多个渲染任务堆积，后完成的会覆盖先完成的（正文与高亮错位）。
 */
export async function enhance(container: HTMLElement, opts: EnhanceOptions = {}): Promise<void> {
  // 图片尺寸是纯 class 追加，同步且不会失败，不必套壳。
  applyImageSizes(container, opts.imageSizes)
  await step('代码高亮', () => highlightCode(container, opts.signal))
  await step('流程图', () => renderMermaid(container, opts.signal))
  await step('公式', () => renderMath(container, opts.signal))
}
