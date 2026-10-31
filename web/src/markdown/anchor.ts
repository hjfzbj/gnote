// 5.3.1「内部锚点链接」的前端拦截。
//
// `[文本](#标题id)` 是标准 GFM 链接，markdown-it + markdown-it-anchor 会把它
// 渲染成 `<a href="#id">`。**不拦截的话**，点击会改 `location.hash` —— 而
// Vue Router 把 hash 变化当成路由变化处理，表现为页面被重置甚至 404。
// 5.3.1 明文：前端**必须拦截**该点击并平滑滚动到对应 `id`，**不得交给 Vue Router**。

/**
 * 给容器内的内部锚点链接挂上点击拦截。
 *
 * 用**事件委托**而不是逐条绑定：预览区每次渲染都会重建 DOM（`v-html` 的内容
 * 也不受 Vue 管理），逐条绑会随节点消失而泄漏。委托在容器上挂一次即可。
 *
 * 只认 `href` **以 `#` 开头**的链接 —— 外链（http / mailto）与本应用的
 * `/note/xxx` 链接都不在本函数职责内（后者见 `attachInternalNoteLinks`）。
 */
/**
 * 滚动到标题锚点 id —— 5.6 要求"大纲与内部锚点链接复用同一套滚动函数"。
 *
 * **单一实现**：预览区的链接点击（本模块）与编辑器的 `?anchor=` 路由消费
 * （NoteEditorView）都调这一个，不得各写一份 —— 两处行为一旦漂移，
 * "点大纲"和"点正文里的链接"会滚到不同的位置。
 *
 * 返回是否命中：调用方据此决定要不要重试（渲染是异步的）。
 */
export function scrollToAnchor(id: string): boolean {
  const target = document.getElementById(id)
  if (!target) return false
  target.scrollIntoView({ behavior: 'smooth', block: 'start' })
  // 键盘 / 读屏可达：把焦点移过去，否则点了链接后阅读位置没变。
  // tabindex=-1 只为让标题可编程聚焦，不影响 Tab 顺序。
  if (!target.hasAttribute('tabindex')) target.setAttribute('tabindex', '-1')
  target.focus({ preventScroll: true })
  return true
}

export function attachInternalAnchor(container: HTMLElement): () => void {
  function onClick(e: MouseEvent): void {
    // 修饰键点击要保留浏览器的原生语义（新标签页打开等），不拦。
    if (e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) {
      return
    }
    const a = (e.target as HTMLElement | null)?.closest?.('a') as HTMLAnchorElement | null
    if (!a) return
    const href = a.getAttribute('href') ?? ''
    if (!href.startsWith('#')) return
    const id = decodeURIComponent(href.slice(1))
    if (!id) return

    const target =
      document.getElementById(id) ??
      // 标题 id 里可能有空格 / 中文，markdown-it-anchor 默认 slug 已做处理，
      // 但仍有少数字符被编码的情况，退一步按 name 属性找。
      container.querySelector<HTMLElement>(`[name="${CSS.escape(id)}"]`)
    if (!target) {
      // 目标不存在（标题被改过）时**什么都不做**，而不是跳到页首 ——
      // 静默跳页首会让用户以为链接把页面刷新了。
      return
    }
    e.preventDefault()
    // 复用 5.6 要求的共用滚动函数，不在点击路径上另写一份。
    scrollToAnchor(id)
  }

  container.addEventListener('click', onClick)
  return () => container.removeEventListener('click', onClick)
}

/**
 * 站内笔记链接（`[标题](/note/<uid>)` 与回填了 href 的 `[[标题]]`）的点击拦截。
 *
 * 不拦会怎样：`<a href="/note/xxx">` 是**整页跳转** —— 浏览器重新拉一次
 * index.html、重建整个 SPA，表现为白屏一闪、正在读的位置丢失、面板状态归零。
 * 双链正是要"在笔记之间穿行"，每次穿行都刷一次页面，这个功能就没法用。
 *
 * 与 `attachInternalAnchor` 分开的原因：那个只管 `#锚点`（滚到标题），这个要
 * **换路由**（换整篇笔记）。两件事的失败后果不同，混在一个 listener 里会让
 * "锚点没找到就静默 return"这条规则把它也带偏。
 *
 * 修饰键（Ctrl/Cmd/Shift/Alt）与中键**不拦**：那是"在新标签页打开"的原生语义，
 * 单页应用里同样应该有。
 *
 * 【第六十九轮】新增悬空 wiki 链接（`[[不存在的标题]]`）的处理：它没有 href，
 * 点上去浏览器不会有任何反应。这里接住并回调 `onMissing`，由宿主给出说明 ——
 * 静默无响应会被读成"功能坏了"。
 */
export function attachInternalNoteLinks(
  container: HTMLElement,
  open: (uid: string) => void,
  onMissing?: (title: string) => void,
): () => void {
  function onClick(e: MouseEvent): void {
    if (e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) {
      return
    }
    const target = e.target as HTMLElement | null
    const missing = target?.closest?.('a.wiki-missing') as HTMLAnchorElement | null
    if (missing) {
      e.preventDefault()
      onMissing?.(missing.getAttribute('data-wiki-title') ?? '')
      return
    }
    const a = target?.closest?.('a') as HTMLAnchorElement | null
    if (!a) return
    // 用 getAttribute 而不是 a.pathname：后者会被解析成绝对路径，判断更绕。
    const href = a.getAttribute('href') ?? ''
    if (!href.startsWith('/note/')) return
    const uid = href.slice('/note/'.length).split(/[?#]/)[0]
    if (!uid) return
    e.preventDefault()
    open(decodeURIComponent(uid))
  }
  container.addEventListener('click', onClick)
  return () => container.removeEventListener('click', onClick)
}
