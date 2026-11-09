// 5.10.2 图床能力（内置私有图床）：粘贴 / 拖放 / 富文本粘贴自动上传。
//
// 【方案书第 15 章审查补录 · M3.3 第 3 批】5.10 整节此前只归了 **M2.8（后端）**，
// 而 5.10.2 的图床能力**全部发生在前端编辑器里**（paste / drop 事件、
// 占位符替换、HTML→Markdown 转换），没有任何 M3 子阶段认领它。结果是后端
// `POST /api/attachments` 早已可用，编辑器却只能手敲 `![](...)`。
// 粘贴上传是编辑器装上正文的必经之路，故随编辑器本体补入 M3.3。
//
// 三条硬约束（5.10.2）：
//
//   1. **不接入第三方图床**（14.3）：上传后写入正文的仍是标准 GFM 图片语法
//      `![alt](/api/attachments/<uid>/content)`；
//   2. **并发队列最多 3 个**：一次粘贴 20 张图不能打满请求；
//   3. **先插占位再替换**：`![图片上传中…]()` —— 上传中用户看得到"有东西在动"，
//      失败则移除占位并 toast，**绝不静默丢内容**。

/** 5.10.2：同时最多 3 个上传。 */
const MAX_CONCURRENT = 3
/** 占位符：上传中先插它，成功后原地替换 src。 */
const PLACEHOLDER = '![图片上传中…]()'
/** 【第二十五轮】非图片附件的占位文案：不能把 PDF 说成"图片上传中"。 */
export const FILE_PLACEHOLDER = '[文件上传中…]()'

interface AttachmentDTO {
  uid: string
  noteUid: string | null
  filename: string
  mimeType: string
  size: number
}

let active = 0
const waiting: (() => void)[] = []

function acquire(): Promise<void> {
  if (active < MAX_CONCURRENT) {
    active++
    return Promise.resolve()
  }
  return new Promise((r) => waiting.push(() => {
    active++
    r()
  }))
}

function release(): void {
  active--
  const next = waiting.shift()
  if (next) next()
}

/** 图片按 GFM 图片语法插入，其余（PDF / 文本）按链接语法插入（5.10.2）。 */
export function markupFor(a: AttachmentDTO, fallbackName: string): string {
  const url = `/api/attachments/${a.uid}/content`
  const name = a.filename || fallbackName
  if (a.mimeType.startsWith('image/')) return `![${name}](${url})`
  return `[${name}](${url})`
}

/**
 * 【第二十五轮】工具栏「插入图片 / 插入附件」的原生 file input `accept`。
 *
 * 与服务端 MIME 白名单（`internal/util/mime.go`）**同源且逐项列出**，不写 `image/*`：
 * 通配会把 `image/svg+xml` 也放进来，而 SVG 可内嵌脚本、服务端必然拒绝 ——
 * 让用户先选到再被拒，比一开始就不给选更糟（4.12：失败必须可预期）。
 * 同时列扩展名，覆盖部分浏览器对 `file.type` 为空的本地文件。
 */
export const IMAGE_ACCEPT = [
  'image/png',
  'image/jpeg',
  'image/gif',
  'image/webp',
  'image/avif',
  '.png',
  '.jpg',
  '.jpeg',
  '.gif',
  '.webp',
  '.avif',
].join(',')

/** 附件入口 = 图片 + PDF + 纯文本（服务端白名单的三类）。 */
export const FILE_ACCEPT = [IMAGE_ACCEPT, 'application/pdf', 'text/plain', '.pdf', '.txt'].join(',')

const IMAGE_EXT = /\.(png|jpe?g|gif|webp|avif)$/i

/**
 * `file.type` 为空时按扩展名认（某些系统对本地文件不给 MIME）。
 * 图片入口的兜底过滤与占位文案共用这一个判定，避免两处口径漂移。
 */
export function isImageFile(f: { type: string; name?: string }): boolean {
  return f.type.startsWith('image/') || (f.type === '' && IMAGE_EXT.test(f.name ?? ''))
}

/**
 * 图片入口的兜底过滤：浏览器允许用户在文件对话框里把 accept 切成「所有文件」。
 * 非图片交给「插入附件」，不在图片入口里悄悄当链接插入。
 */
export function filterPickedFiles<T extends { type: string; name?: string }>(
  files: T[],
  kind: 'image' | 'file',
): T[] {
  if (kind === 'file') return files
  return files.filter(isImageFile)
}

/** 按文件类型给上传中的占位文案：PDF / 文本不该显示"图片上传中"。 */
export function placeholderFor(f: { type: string; name?: string }): string {
  return isImageFile(f) ? PLACEHOLDER : FILE_PLACEHOLDER
}

/**
 * 上传单个文件。
 *
 * **不走 `api.post`**：那是 `application/json`，而 5.10.3 明令后端用
 * `MultipartReader` 流式落盘，前端必须发真正的 `multipart/form-data`。
 * CSRF 头（5.1.1 的 `X-Notes-Client`）仍需手工带上，否则会被中间件拒。
 */
export async function uploadFile(file: File, noteUid: string): Promise<AttachmentDTO> {
  await acquire()
  try {
    const form = new FormData()
    form.append('file', file)
    const res = await fetch(`/api/attachments?noteUid=${encodeURIComponent(noteUid)}`, {
      method: 'POST',
      headers: { 'X-Notes-Client': '1' },
      credentials: 'same-origin',
      body: form,
    })
    if (!res.ok) {
      let msg = `上传失败（HTTP ${res.status}）`
      try {
        const j = (await res.json()) as { error?: { message?: string } }
        if (j.error?.message) msg = j.error.message
      } catch {
        // 非 JSON 响应（代理错误页）：保留状态码文案。
      }
      throw new Error(msg)
    }
    const j = (await res.json()) as { data?: AttachmentDTO }
    if (!j.data?.uid) throw new Error('上传响应缺少 uid')
    return j.data
  } finally {
    release()
  }
}

// ───────────────────────────────────────────────────────────────────────────
// 5.10.2 富文本粘贴：HTML → Markdown 的最小转换
//
// 方案书明令**不引入 turndown**：只需要 GFM 子集，且第三方库自带的白名单与
// 转义策略会和 5.3 的两阶段渲染管线打架。故自研，转换范围严格按下表，不扩大：
//
//   支持：h1–h6 / p / br / ul / ol / li（嵌套只留一层）/ strong / b / em / i
//         / del / s / a[href] / img[src] / pre / code / blockquote
//   剥离：script / style / iframe / form 及全部 on* 属性；class / id / data-*
//         / style 一律丢弃
//   不支持：表格 / 脚注 / 定义列表退化为纯文本（保留文字，丢结构）
//
// 任何异常 → 整体降级为 text/plain（调用方负责），**不得静默丢内容**。
// ───────────────────────────────────────────────────────────────────────────

const DROP_TAGS = new Set(['SCRIPT', 'STYLE', 'IFRAME', 'FORM', 'NOSCRIPT'])

function convertList(ul: Element, ordered: boolean): string {
  const items = Array.from(ul.children)
    .filter((n) => n.tagName === 'LI')
    .map((li, i) => {
      // 嵌套列表只保留一层：更深层级平铺为同级（5.10.2 明文）。
      const inner = Array.from(li.childNodes)
        .filter((n) => !(n as Element).tagName || !['UL', 'OL'].includes((n as Element).tagName))
        .map((n) => inline(n))
        .join('')
        .trim()
      return `${ordered ? `${i + 1}. ` : '- '}${inner}`
    })
  return items.join('\n')
}

function inline(node: Node): string {
  if (node.nodeType === Node.TEXT_NODE) return node.textContent ?? ''
  const el = node as Element
  if (DROP_TAGS.has(el.tagName)) return ''
  switch (el.tagName) {
    case 'STRONG':
    case 'B':
      return `**${children(el)}**`
    case 'EM':
    case 'I':
      return `*${children(el)}*`
    case 'DEL':
    case 'S':
      return `~~${children(el)}~~`
    case 'CODE':
      return `\`${el.textContent ?? ''}\``
    case 'A': {
      const href = el.getAttribute('href') ?? ''
      const text = children(el).trim() || href
      return href ? `[${text}](${href})` : text
    }
    case 'IMG': {
      const src = el.getAttribute('src') ?? ''
      const alt = el.getAttribute('alt') ?? ''
      return src ? `![${alt}](${src})` : ''
    }
    case 'BR':
      return '\n'
    default:
      return children(el)
  }
}

function children(el: Element): string {
  return Array.from(el.childNodes).map((n) => inline(n)).join('')
}

function block(el: Element): string {
  const tag = el.tagName
  if (DROP_TAGS.has(tag)) return ''
  switch (tag) {
    case 'H1':
      return `# ${children(el).trim()}`
    case 'H2':
      return `## ${children(el).trim()}`
    case 'H3':
      return `### ${children(el).trim()}`
    case 'H4':
      return `#### ${children(el).trim()}`
    case 'H5':
      return `##### ${children(el).trim()}`
    case 'H6':
      return `###### ${children(el).trim()}`
    case 'P':
      return children(el).trim()
    case 'UL':
      return convertList(el, false)
    case 'OL':
      return convertList(el, true)
    case 'PRE':
      return `\`\`\`\n${el.textContent ?? ''}\n\`\`\``
    case 'BLOCKQUOTE':
      return children(el)
        .trim()
        .split('\n')
        .map((l) => `> ${l}`)
        .join('\n')
    // 表格 / 脚注 / 定义列表等：退化为纯文本（保留文字，丢结构）。
    default:
      return children(el).trim()
  }
}

/**
 * HTML → Markdown。
 *
 * @returns 转换结果；**任何异常返回 null**，由调用方降级为 text/plain。
 */
export function htmlToMarkdown(html: string): string | null {
  try {
    const doc = new DOMParser().parseFromString(html, 'text/html')
    // 先摘掉必须剥离的节点（含 on* 属性一并消失）。
    doc.body.querySelectorAll('script,style,iframe,form,noscript').forEach((n) => n.remove())
    doc.body.querySelectorAll('*').forEach((n) => {
      ['class', 'id', 'style'].forEach((a) => n.removeAttribute(a))
      Array.from(n.attributes)
        .filter((a) => a.name.startsWith('data-') || a.name.startsWith('on'))
        .forEach((a) => n.removeAttribute(a.name))
    })
    const out = Array.from(doc.body.children)
      .map((el) => block(el))
      .filter((s) => s !== '')
      .join('\n\n')
    return out.trim() || null
  } catch {
    return null
  }
}

/**
 * 从富文本里抽出外链图片地址（5.10.2：外链走下载流程转本地附件）。
 *
 * 只返回 `http(s)` 开头的远程地址 —— `data:` URI 体量不可控，且方案书把它
 * 归到"包内导入 / data URI"另一条路径，不在粘贴路径处理。
 */
export function remoteImages(html: string): string[] {
  try {
    const doc = new DOMParser().parseFromString(html, 'text/html')
    return Array.from(doc.body.querySelectorAll('img'))
      .map((n) => n.getAttribute('src') ?? '')
      .filter((s) => /^https?:\/\//i.test(s))
  } catch {
    return []
  }
}

export { PLACEHOLDER }
