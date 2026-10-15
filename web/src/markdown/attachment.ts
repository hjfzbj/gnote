// 5.10.1：PDF 附件的预览 —— 同源 `<iframe>` + `sandbox`，由浏览器内置查看器渲染。
//
// **不引入 pdfjs-dist**（5.10.1 明写，且给了三条理由：体积与 9.6 的首屏目标冲突、
// 复杂度是"小项目"级别、本项目只需附件预览不需要自定义渲染 / 文本层 / 打印控制）。
//
// 【第六轮代码审查补录】本节此前完全未落地：正文里的 PDF 附件只是一个普通
// markdown 链接，点一下要么整页跳走、要么触发下载 —— 而 5.10.1 要求的是**内联预览**
// 外加一个常驻的"下载 PDF"保底按钮（4.11 也重申了这一点）。

/** 附件内容的 URL 形如 `/api/attachments/<uid>/content`。 */
const ATTACH_RE = /\/api\/attachments\/([^/]+)\/content/

/**
 * 把 PDF 附件链接替换为内联预览块（iframe + 下载按钮）。
 *
 * `mimes` 是 uid → MIME 的映射，由调用方从 `GET /api/attachments?noteUid=` 取来。
 * **不在此处自行发请求**：预览区每次渲染都会调用本函数（防抖后仍有多次），
 * 逐链接发请求会在长文里放大成几十个请求。
 *
 * 拿不到 MIME 的链接**原样保留**（降级为普通链接），不做猜测 —— 把非 PDF
 * 包进 iframe 会呈现一个空白框，比一个可点的链接更糟。
 */
export function applyAttachmentPreview(
  container: HTMLElement,
  mimes: Record<string, string>,
): void {
  const links = container.querySelectorAll<HTMLAnchorElement>('a[href*="/api/attachments/"]')
  for (const a of Array.from(links)) {
    const m = ATTACH_RE.exec(a.getAttribute('href') ?? '')
    if (!m) continue
    const uid = m[1]
    if (mimes[uid] !== 'application/pdf') continue
    // 图片语法 `![](...)` 渲染的是 <img> 不是 <a>，故这里只会命中"链接语法"的
    // PDF —— 与 5.10.2「拖放：图片插入 ![](url)，PDF / 文本插入 [文件名](url)」一致。
    replaceWithPdfViewer(a, uid)
  }
}

function replaceWithPdfViewer(a: HTMLAnchorElement, uid: string): void {
  const src = a.getAttribute('href') ?? ''
  const label = a.textContent?.trim() || 'PDF 附件'

  const figure = document.createElement('div')
  figure.className = 'pdf-viewer'
  figure.dataset.attachUid = uid

  // `sandbox="allow-same-origin"` **不加 `allow-scripts`**（5.10.1 表格）：
  // 留同源是为了让查看器能发 Range 请求并带 Cookie（附件端点需要鉴权）；
  // 不给脚本权限则 PDF 内嵌的 JavaScript 无法执行 —— 这正是用 sandbox 的目的。
  const frame = document.createElement('iframe')
  frame.className = 'pdf-viewer-frame'
  frame.src = src
  frame.setAttribute('sandbox', 'allow-same-origin')
  frame.title = label

  // 保底：浏览器无内置 PDF 查看器时 iframe 会空白或直接触发下载，
  // 5.10.1 要求按钮**常驻**、不做特性探测。
  const bar = document.createElement('div')
  bar.className = 'pdf-viewer-bar'
  const btn = document.createElement('a')
  btn.className = 'pdf-viewer-btn'
  btn.href = src
  btn.textContent = '下载 PDF'
  btn.setAttribute('download', '')
  btn.setAttribute('rel', 'noopener')
  bar.append(btn)

  figure.append(bar, frame)
  a.replaceWith(figure)
}
