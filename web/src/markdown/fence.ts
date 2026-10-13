// 5.3.1 阶段一的 fence renderer：输出**占位**，高亮交给阶段二（Shiki 异步）。
//
// 为什么不直接用 @shikijs/markdown-it：它依赖异步初始化的 highlighter，
// 与 markdown-it 的同步 render() 及两阶段管线互斥（5.3.2 已明令禁止）。

/**
 * markdown-it 的最小结构（只声明本文件用到的部分）。
 *
 * 为什么不 `import type MarkdownIt from 'markdown-it'`：markdown-it 的类型由
 * 独立的 `@types/markdown-it` 提供，**装与不装的结果不同** ——
 *   · 装了 → 默认导出被推断为值，`md: MarkdownIt` 报 TS2749
 *            （refers to a value, but is being used as a type here）；
 *   · 不装 → 模块解析失败，类型退化为 any，同样可能挂。
 * 本批本地 `npm run typecheck` 就是在这个点上报错的（fence.ts / lines.ts 各 2 条）。
 * 这里显式声明最小结构，两种环境都能通过，且不随第三方声明的版本漂移。
 *
 * 形参取 `unknown` 再于内部断言（而非直接写 `md: MdLike`）：md.use(plugin) 要求
 * plugin 的形参能接受 MarkdownIt 实例，unknown 是最宽上界，天然满足逆变；写成
 * 具体接口的话，一旦实例类型与本结构有出入，会在**调用处**报错。
 */
interface MdToken {
  info?: string
  content: string
  map: [number, number] | null
}

interface MdLike {
  renderer: { rules: Record<string, (tokens: MdToken[], idx: number) => string> }
}

/** mermaid 代码块不做高亮，输出源码交给阶段二的 mermaid.run()。 */
export const MERMAID_CLASS = 'mermaid'

/** 阶段二据此识别需要高亮的块。 */
export const SHIKI_ATTR = 'data-shiki-lang'

function escapeHtml(s: string): string {
  return s
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
}

/**
 * 自研 fence renderer。
 *
 * 三个产出要点（每一条都对应一个真实的坑）：
 *
 * 1. **原始文本必须留在 textContent 里**。复制按钮取 `textContent` 而不是
 *    innerHTML——高亮产物含大量 `<span>`，复制会得到碎片（5.3.1 表格原文）。
 * 2. **源码行号 `data-line`** 由 lines.ts 统一打，这里透传即可；不重复计算。
 * 3. **mermaid 单独分支**：高亮器不认识 mermaid 语法，交给它会输出垃圾。
 */
export function fenceRenderer(mdInstance: unknown): void {
  const md = mdInstance as MdLike
  md.renderer.rules.fence = (tokens, idx): string => {
    const token = tokens[idx]
    const info = (token.info || '').trim()
    const lang = info.split(/\s+/)[0] || ''
    const code = token.content
    const line = token.map ? String(token.map[0] + 1) : ''
    const lineAttr = line ? ` data-line="${line}"` : ''

    // mermaid：保留源码，不做高亮（5.3.3 步骤 1）。
    if (lang.toLowerCase() === 'mermaid') {
      return `<pre class="${MERMAID_CLASS}"${lineAttr}>${escapeHtml(code)}</pre>\n`
    }

    // 其余语言：占位 + 外层包裹（复制按钮挂在外层 div 上）。
    //
    // 复制按钮**不能**放进 <pre> 内：阶段二会用 Shiki 的产物整体替换 <pre> 的
    // innerHTML，按钮会随之消失。挂在外层 div 上则不受替换影响。
    //
    // 【审查修正 M3.2-R8】原始文本**另存一份到 data-code**。
    // 不能等复制时再取 <pre>.textContent：阶段二替换后，textContent 已是高亮产物，
    // 一旦开了 transformerLineNumbers，复制出来的每行前面都会带行号。
    // 5.3.1 要求的恰恰是"阶段一保留的原始文本"，故在阶段一就地留存。
    const langAttr = lang ? ` ${SHIKI_ATTR}="${escapeHtml(lang)}"` : ''
    return (
      `<div class="code-block" data-code="${escapeHtml(code)}">` +
      `<button class="code-copy" type="button" aria-label="复制代码">复制</button>` +
      `<pre${langAttr}${lineAttr}><code>${escapeHtml(code)}</code></pre>` +
      `</div>\n`
    )
  }
}

/**
 * 复制文本：优先 `navigator.clipboard.writeText`，失败降级 `execCommand('copy')`。
 *
 * 【审查修正 M3.2-R8】本函数此前**完全缺失** —— fence 只输出了 `<button class="code-copy">`
 * 这段静态 HTML，没有任何 JS 绑定它，用户点"复制"毫无反应，且不报任何错。
 * 而原 B4 断言只检查源码里出现 `code-block` / `code-copy` 两个字符串，
 * 字符串在、功能不在，断言照样绿 —— 这是最典型的"虚假 pass"，必须补齐。
 *
 * 两条降级路径（5.3.1 表格原文）：
 *   · `navigator.clipboard` 在非安全上下文（http 局域网访问）下不可用；
 *   · 老浏览器没有 clipboard API，需 `document.execCommand('copy')` 兜底。
 */
export async function copyText(text: string): Promise<boolean> {
  if (!text) return false
  try {
    if (navigator.clipboard?.writeText) {
      await navigator.clipboard.writeText(text)
      return true
    }
  } catch {
    // 落到下面的 execCommand 兜底。
  }
  try {
    const ta = document.createElement('textarea')
    ta.value = text
    // 必须可见且不可被滚动走，否则部分浏览器选不中。
    ta.setAttribute('readonly', '')
    ta.style.position = 'fixed'
    ta.style.top = '-1000px'
    ta.style.opacity = '0'
    document.body.append(ta)
    ta.select()
    const ok = document.execCommand('copy')
    ta.remove()
    return ok
  } catch {
    return false
  }
}

/**
 * 给容器内的复制按钮挂上点击处理（**事件委托**，与 lightbox 同构）。
 *
 * 用委托而不是逐按钮绑定：预览区每次渲染都会重建 DOM，逐按钮绑定会在重渲染后
 * 失效，而委托挂在容器上只需绑定一次。
 *
 * @returns 解绑函数，离开页面时必须调用，否则重复挂载会叠加监听。
 */
export function attachCodeCopy(container: HTMLElement): () => void {
  function onClick(e: MouseEvent): void {
    const target = e.target as HTMLElement | null
    if (!target) return
    const btn = target.closest<HTMLElement>('.code-copy')
    if (!btn) return
    const block = btn.closest<HTMLElement>('.code-block')
    if (!block) return

    // 取 data-code（阶段一留存的原始文本），**不是** <pre>.textContent。
    const code = block.dataset.code ?? ''
    const label = btn.textContent ?? ''
    void copyText(code).then((ok) => {
      btn.textContent = ok ? '已复制' : '复制失败'
      window.setTimeout(() => {
        btn.textContent = label
      }, 1500)
    })
  }

  container.addEventListener('click', onClick)
  return () => container.removeEventListener('click', onClick)
}
