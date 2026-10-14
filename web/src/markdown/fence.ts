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

/*
 * 复制按钮的图标：lucide `copy`（默认态）与 `check`（成功态）。
 *
 * 【M3.3 第三轮 UI 修正】按钮原来是文字"复制"，用户明确要求"不要有文字，
 * 做成符合行业标准的复制按钮图标"（GitHub / Notion / 语雀的代码块复制
 * 按钮都是纯图标 + hover 显形）。
 *
 * 为什么**内联手写 SVG** 而不是用 @lucide/vue 组件：fence 的产物是
 * markdown-it 的**同步 HTML 字符串**，经 v-html 注入文档，Vue 组件形态
 * 到不了那里。下面的路径与 node_modules/@lucide/vue@1.56.0 的
 * dist/esm/icons/{copy,check}.mjs 逐一对应，保证与工具栏图标同源
 * （图标语义随包升级漂移时，两边一起换）。
 */
const COPY_ICON_SVG =
  '<svg class="code-copy-ico" viewBox="0 0 24 24" width="16" height="16" fill="none" ' +
  'stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" ' +
  'aria-hidden="true"><rect width="14" height="14" x="8" y="8" rx="2" ry="2"/>' +
  '<path d="M4 16c-1.1 0-2-.9-2-2V4c0-1.1.9-2 2-2h10c1.1 0 2 .9 2 2"/></svg>'
const CHECK_ICON_SVG =
  '<svg class="code-copy-ico" viewBox="0 0 24 24" width="16" height="16" fill="none" ' +
  'stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" ' +
  'aria-hidden="true"><path d="M20 6 9 17l-5-5"/></svg>'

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
    //
    // 【M3.3 第三轮 UI 修正】按钮改为**纯图标**（内联 SVG，见上方常量），
    // 文字语义由 aria-label/title 承载；另配一个视觉隐藏的 live region
    // 播报"已复制/复制失败"——图标按钮没有文字，读屏用户否则得不到任何
    // 反馈（4.13 动态反馈）。
    const langAttr = lang ? ` ${SHIKI_ATTR}="${escapeHtml(lang)}"` : ''
    return (
      `<div class="code-block" data-code="${escapeHtml(code)}">` +
      `<button class="code-copy" type="button" aria-label="复制代码" title="复制代码">` +
      COPY_ICON_SVG +
      `</button>` +
      `<span class="code-copy-live" role="status" aria-live="polite"></span>` +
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
 * 【M3.3 第三轮 UI 修正】反馈方式随图标化改写：原实现改按钮的 textContent
 * （"复制"→"已复制"），图标按钮里没有文字可改 —— 改成换图标（copy→check）、
 * 改 title、并写一份视觉隐藏的 live region 供读屏。1.5 s 后全部复位。
 * 连续点击的复位定时器按按钮去重（WeakMap），避免前一次的定时器把后一次
 * 的图标提前换回去。
 *
 * @returns 解绑函数，离开页面时必须调用，否则重复挂载会叠加监听。
 */
export function attachCodeCopy(container: HTMLElement): () => void {
  // 每个按钮一条在途定时器；元素被移除后由 GC 回收，不会泄漏。
  const timers = new WeakMap<HTMLElement, number>()

  function reset(btn: HTMLElement): void {
    const cur = btn.querySelector<HTMLElement>('.code-copy-ico')
    if (cur) cur.outerHTML = COPY_ICON_SVG
    btn.classList.remove('is-copied')
    btn.title = '复制代码'
    const live = btn.closest<HTMLElement>('.code-block')?.querySelector<HTMLElement>('.code-copy-live')
    if (live) live.textContent = ''
  }

  function onClick(e: MouseEvent): void {
    const target = e.target as HTMLElement | null
    if (!target) return
    const btn = target.closest<HTMLElement>('.code-copy')
    if (!btn) return
    const block = btn.closest<HTMLElement>('.code-block')
    if (!block) return

    // 取 data-code（阶段一留存的原始文本），**不是** <pre>.textContent。
    const code = block.dataset.code ?? ''
    // 状态播报位：图标按钮没有文字，结果只能从这里出去（aria-live）。
    const live = block.querySelector<HTMLElement>('.code-copy-live')
    const prev = timers.get(btn)
    if (prev !== undefined) window.clearTimeout(prev)

    void copyText(code).then((ok) => {
      // 成功才换对勾；失败保持原图标，只把状态写进 title 与 live region
      // （失败时图标不变，避免用户以为"没点中"又点一次）。
      if (ok) {
        const ico = btn.querySelector<HTMLElement>('.code-copy-ico')
        if (ico) ico.outerHTML = CHECK_ICON_SVG
      }
      btn.classList.toggle('is-copied', ok)
      btn.title = ok ? '已复制' : '复制失败'
      if (live) live.textContent = ok ? '已复制' : '复制失败'
      timers.set(
        btn,
        window.setTimeout(() => {
          timers.delete(btn)
          reset(btn)
        }, 1500),
      )
    })
  }

  container.addEventListener('click', onClick)
  return () => container.removeEventListener('click', onClick)
}
