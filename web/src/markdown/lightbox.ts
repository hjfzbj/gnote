// 5.3.1 预览区图片点击放大（lightbox）。
//
// 约 50 行，**不引入 lightbox 库**（2.2 的依赖表已足够长）。
// 复用 4.12 的模态框规范：Esc 关闭、点击遮罩关闭、焦点进入并在关闭后归还触发元素。
//
// **为什么必须有**：5.14 允许把图片显示尺寸设为 small / medium，用户既然能把图
// 缩小显示，就必须有一条看原图的路径，否则 small 档位是死胡同。

const OPEN_CLASS = 'lightbox-open'
let active: { overlay: HTMLElement; trigger: HTMLElement } | null = null

function close(): void {
  if (!active) return
  const { overlay, trigger } = active
  active = null
  overlay.remove()
  document.removeEventListener('keydown', onKey)
  document.documentElement.classList.remove(OPEN_CLASS)
  // 焦点归还触发元素（4.12）：否则关闭后焦点丢失，键盘用户被扔回文档开头。
  trigger.focus()
}

function onKey(e: KeyboardEvent): void {
  if (e.key === 'Escape') {
    e.preventDefault()
    close()
  }
}

function open(src: string, alt: string, trigger: HTMLElement): void {
  if (active) close()

  const overlay = document.createElement('div')
  overlay.className = 'lightbox'
  overlay.setAttribute('role', 'dialog')
  overlay.setAttribute('aria-modal', 'true')
  overlay.setAttribute('aria-label', alt || '图片预览')

  const img = document.createElement('img')
  img.src = src
  img.alt = alt

  const closeBtn = document.createElement('button')
  closeBtn.type = 'button'
  closeBtn.className = 'lightbox-close'
  closeBtn.setAttribute('aria-label', '关闭')
  closeBtn.textContent = '×'

  overlay.append(img, closeBtn)
  // 点击遮罩关闭，但点击图片本身不关闭。
  overlay.addEventListener('click', (e) => {
    if (e.target === overlay || e.target === closeBtn) close()
  })
  closeBtn.addEventListener('click', close)

  document.body.append(overlay)
  document.addEventListener('keydown', onKey)
  document.documentElement.classList.add(OPEN_CLASS)
  active = { overlay, trigger }
  closeBtn.focus()
}

/**
 * 给容器内的图片挂上点击放大。
 *
 * 用**事件委托**而不是逐图绑定：预览区每次渲染都会重建 DOM，逐图绑定会在
 * 重渲染后失效，而委托挂在容器上只需绑定一次。
 */
export function attachLightbox(container: HTMLElement): () => void {
  function onClick(e: MouseEvent): void {
    const target = e.target as HTMLElement | null
    if (!target || target.tagName !== 'IMG') return
    const img = target as HTMLImageElement
    e.preventDefault()
    open(img.currentSrc || img.src, img.alt, img)
  }

  container.addEventListener('click', onClick)
  return () => container.removeEventListener('click', onClick)
}

/** 供测试与路由切换时调用（离开页面必须关掉遮罩，否则会盖住新页面）。 */
export function closeLightbox(): void {
  close()
}
