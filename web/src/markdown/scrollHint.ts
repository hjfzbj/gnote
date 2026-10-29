// 可横向滚动的块「看得出能滑」（第 58 轮）。
//
// ## 解决的是什么
//
// 表格与代码块是靠 `overflow-x: auto` 硬滑的（见 markdown.css 里
// `display: block` + `width: max-content` 那段）。但**不是所有平台都有常驻滚动条**：
// 用户看到的是"右边被切掉了"，而不是"右边还有内容可以滑过去"。
// 375px 实测：一个 8 列的表格在屏上看起来就是"最后一列缺了半截"。
// 1440px 桌面同样中招 —— 超宽代码块在 Windows 11（默认「自动隐藏滚动条」）与
// macOS（overlay 滚动条）上一样看不见任何可滑线索。
//
// ## 为什么是"打状态位 + CSS 画"，而不是在这里直接写样式
//
// 可滚状态有三个值（还能往右 / 两边都有 / 已经到头），且**随滚动与容器宽度变化**。
// 把它们写进 `data-scroll-x` 属性、视觉交给 CSS，好处是：
//   · 主题切换、断点变化都不需要重新计算；
//   · 提示的"长相"完全是样式层的事，这里只负责陈述事实。
//
// ## 为什么按"滚动条占不占位"分工，而不是按媒体查询分工
//
// 上一版用 `@media (hover: none)` 区分触屏 / 桌面。两个问题：
//   · **猜错平台**。macOS 的桌面 Chrome/Safari 默认是 overlay 滚动条 + 精确指针，
//     Windows 11 的「自动隐藏滚动条」同理 —— 按 `hover` 分，这两类用户拿不到
//     任何提示，而那正是最需要提示的场合；
//   · **判据不可验证**。CDP 无法模拟 `hover: none`（`Emulation.setEmulatedMedia`
//     传 hover/pointer 参数被接受但媒体查询不变，device metrics 的 `mobile: true`
//     也不行），于是那条规则只能靠读源码断言"看起来写了"，等于没验。
//
// 改成**量渲染结果**：滚动条若真的占位，`offsetHeight - clientHeight` 会比上下
// 边框之和多出一个滚动条厚度；不占位则恰好等于边框之和。这个差值在任何引擎、
// 任何「自定义滚动条 / 原生滚动条」组合下都直接反映用户所见，不需要枚举平台。
// 于是两套提示的分工是**同一句话**：占位就给滚动条，不占位就给渐隐。
//
// ## 为什么必须"事件委托"而不是逐个元素绑定
//
// 一次渲染可能有几十个表格/代码块，逐个 addEventListener 在每次预览重渲染时
// 都会留下一批待回收的监听。这里只在**容器**上挂一个 scroll 捕获监听
// （scroll 不冒泡，但捕获阶段能拿到后代元素的事件），配合一个 ResizeObserver。

/**
 * 需要"可横滑提示"的块。
 *
 * 四个选择器与 markdown.css 里给了 `overflow-x: auto` 的四处一一对应：
 * 表格自身、代码块的 `<pre>`、Mermaid 容器、块级公式。
 * 漏掉任何一个都会出现"某类块滑不动却也不提示"的不一致。
 */
const TARGETS = 'table, .code-block > pre, pre.mermaid, .katex-display'

/**
 * 这块内容的滚动条是否**真的占掉了内容区**（占位 = classic，不占 = overlay）。
 *
 * 判据只有一条：`offsetHeight - clientHeight` 减去上下边框。横向滚动条若占位，
 * `clientHeight` 会把它那一条厚度扣掉；overlay 滚动条浮在内容之上，不扣。
 *
 * 为什么不用 `navigator.platform` / `scrollbar-width` 的计算值猜：那两者都描述
 * "声明了什么"，而用户看到的是"浏览器最后画了什么"—— 例如定义了
 * `::-webkit-scrollbar` 之后，某些原本 overlay 的平台会切回占位模式，声明侧
 * 完全看不出来。**量结果不猜平台**。
 *
 * 只在**溢出时**调用（不溢出就没有滚动条可量），且结果回写到元素属性上，
 * 所以每个元素一生只量一次，滚动过程中零额外开销。
 */
function scrollbarTakesSpace(el: HTMLElement): boolean {
  const cs = getComputedStyle(el)
  const borders = (parseFloat(cs.borderTopWidth) || 0) + (parseFloat(cs.borderBottomWidth) || 0)
  // ≥4 而不是 >0：一是容忍亚像素（7.5px 的 thin 滚动条），二是表格的
  // `border-collapse: collapse` 让单元格边框可能渗进元素自身，留一点余量。
  return el.offsetHeight - el.clientHeight - borders >= 4
}

/** 把单个块的当前横滑位置写成 `data-scroll-x`。 */
function mark(el: HTMLElement): void {
  const over = el.scrollWidth - el.clientWidth
  // +1 容忍亚像素：某些缩放下 scrollWidth 会比 clientWidth 大 0.5px。
  if (over <= 1) {
    el.setAttribute('data-scroll-x', 'none')
    /*
     * 不可滚时**撤掉 tabindex**。
     * 只在真正溢出时加，是为了不给每个表格都在 Tab 链里插一个停留点 ——
     * 一篇长笔记有十几个不溢出的表格，逐个停留会让键盘用户寸步难行。
     */
    el.removeAttribute('tabindex')
    // 同时丢掉滚动条占位判定：宽度变了之后要重新量（见下面的注释）。
    el.removeAttribute('data-scrollbar')
    return
  }
  /*
   * 键盘可达（WCAG 2.1.1「所有功能均可通过键盘操作」）。
   *
   * 一个被裁切且不可聚焦的区域，对键盘用户等于内容不存在 —— 他们没有
   * "横向拖一下"这个动作。聚焦后浏览器原生支持方向键滚动，所以只需要
   * tabindex 本身，不必自己写按键处理（自己写反而会和正文的方向键冲突）。
   *
   * **不加 `role`**：表格的隐式 role 是 `table`，覆盖成 `group` 会让屏幕阅读器
   * 不再按表格结构朗读 —— 那是用可访问性换可访问性。`<pre>` 的隐式 role 是
   * generic，加 `aria-label` 会被忽略，加 `role="group"` 又会多一层无意义的
   * 嵌套朗读，两害相权，这里统一只加 tabindex。
   */
  if (!el.hasAttribute('tabindex')) el.setAttribute('tabindex', '0')

  /*
   * 滚动条占不占位：**每个元素一生只量一次**（属性存在即已量过）。
   * 放在溢出分支里量，是因为不溢出的容器压根没有滚动条，那时量出来的
   * "不占位"是假象，会让一个之后才溢出的表格永远拿到 overlay 结论。
   */
  if (!el.hasAttribute('data-scrollbar')) {
    el.setAttribute('data-scrollbar', scrollbarTakesSpace(el) ? 'classic' : 'overlay')
  }

  if (el.scrollLeft >= over - 1) {
    el.setAttribute('data-scroll-x', 'end')
  } else if (el.scrollLeft <= 1) {
    el.setAttribute('data-scroll-x', 'start')
  } else {
    el.setAttribute('data-scroll-x', 'middle')
  }
}

/**
 * 重新计算 root 下所有可横滑块的状态。
 *
 * 需要显式调用的时机：**增强阶段跑完之后**。Shiki 把占位 `<pre>` 换成高亮结构、
 * KaTeX 把 `$$` 换成块级公式，都会改变 scrollWidth —— 而容器的 ResizeObserver
 * 看不到"子元素变宽"，只能靠这里补一刀。
 */
export function refreshScrollX(root: ParentNode | null | undefined): void {
  if (!root) return
  for (const el of Array.from(root.querySelectorAll<HTMLElement>(TARGETS))) {
    mark(el)
  }
}

/**
 * 挂上滚动/尺寸监听，返回卸载函数。
 *
 * 调用方必须在组件卸载时调用它：ResizeObserver 持有 DOM 引用，
 * 不解绑会让整个预览子树留在内存里。
 */
export function attachScrollHint(root: HTMLElement): () => void {
  const onScroll = (ev: Event): void => {
    const t = ev.target
    if (t instanceof HTMLElement && t.matches(TARGETS)) mark(t)
  }
  // capture = true：scroll 事件不冒泡，只有捕获阶段能在祖先上收到。
  root.addEventListener('scroll', onScroll, true)

  refreshScrollX(root)

  let ro: ResizeObserver | null = null
  if (typeof ResizeObserver !== 'undefined') {
    // 容器宽度变化（侧栏折叠、窗口缩放、进出分屏）必须重算：
    // 同一个表格在宽屏上不需要提示，缩到 375px 才需要。
    ro = new ResizeObserver(() => refreshScrollX(root))
    ro.observe(root)
  }

  return () => {
    root.removeEventListener('scroll', onScroll, true)
    ro?.disconnect()
    ro = null
  }
}
