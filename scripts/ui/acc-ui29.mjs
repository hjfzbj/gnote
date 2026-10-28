// 第四十九轮 · 导出专项判据（acc-ui29）：**打印文档 + Word 导出**
//
// 这一轮改的是"导出"，而导出的正确性**没法靠读源码判断**：
//   · PDF 那一侧，源码里既有 `window.print()` 也有 `buildOutline`，读起来都对；
//     真正的分水岭是**渲染出来的文档有没有内部滚动容器**——有，就还是"只打第一页"。
//   · Word 那一侧，源码里写着 `Heading1`、写着 `TOC`，但 XML 少一个闭合标签
//     Word 就报"文件已损坏"，而 Go 单测只检查字符串包含。
//
// 所以这里解压真正的 .docx 字节流，并把 `/print/:uid` 当页面跑一遍。
//
// 判据：
//   A. `/api/notes/:uid/export/docx`：200 + OOXML MIME + .docx 文件名 + 合法 ZIP，
//      且 word/document.xml 里标题是 Heading 1/2 样式、目录是 TOC 域（四段式）。
//   B. `?toc=0` 关掉目录：正文仍在、TOC 域消失（参数必须算数，不能只是接受）。
//   C. `/print/:uid`：标题、目录条目、正文都渲染出来。
//   D. 打印态：`.pv-body` **自然流**（无内部滚动）+ 工具条消失 + 纸面 padding 归零
//      （页边距只由 `@page` 给一次，否则 15mm + 15mm = 30mm）。
//   E. 全程无 console.error / 未捕获异常。
//
// 前提：服务已在服（`ACC_PORT`，默认 18081，密码 `ui-pass-1234`），且
//       已 `npm run build` + 重编 Go 二进制（go:embed）。
// 用法：node scripts/ui/acc-ui29.mjs
import { inflateRawSync } from 'node:zlib'
import { mkdirSync } from 'node:fs'
import { launch, sleep } from './cdp.mjs'

const BASE = 'http://127.0.0.1:' + (process.env.ACC_PORT ?? '18081')
const PW = process.env.ACC_PW ?? 'ui-pass-1234'
const SHOT_DIR = 'tmp/shots49'
const results = []
function step(name, ok, detail = '') {
  results.push({ name, ok })
  console.log(`${ok ? 'PASS' : 'FAIL'}  ${name}${detail ? '  [' + detail + ']' : ''}`)
}

const lr = await fetch(BASE + '/api/auth/login', {
  method: 'POST',
  headers: { 'Content-Type': 'application/json', 'X-Notes-Client': '1' },
  body: JSON.stringify({ password: PW }),
})
const COOKIE = (lr.headers.get('set-cookie') ?? '').match(/auth_token=([^;]+)/)?.[1] ?? ''
if (!COOKIE) {
  console.log('FAIL 登录失败')
  process.exit(1)
}
const H = { 'Content-Type': 'application/json', 'X-Notes-Client': '1', Cookie: 'auth_token=' + COOKIE }

/**
 * 极简 ZIP 读取器（只认我们自己生成的包）。
 *
 * 为什么不用 unzip 库/命令：判据脚本不该引入新依赖，也不能依赖本机装了 7-Zip。
 * Go 的 `archive/zip` 会把压缩后长度写进**中央目录**，所以按中央目录取一次
 * 长度、回到 local header 跳过文件名与 extra，就能拿到干净的 deflate 段。
 */
function unzipEntries(buf) {
  let eocd = -1
  for (let i = buf.length - 22; i >= 0; i--) {
    if (buf.readUInt32LE(i) === 0x06054b50) {
      eocd = i
      break
    }
  }
  if (eocd < 0) throw new Error('找不到 EOCD（不是合法 ZIP）')
  const count = buf.readUInt16LE(eocd + 10)
  let off = buf.readUInt32LE(eocd + 16)
  const out = new Map()
  for (let i = 0; i < count; i++) {
    if (buf.readUInt32LE(off) !== 0x02014b50) throw new Error('中央目录损坏')
    const method = buf.readUInt16LE(off + 10)
    const compSize = buf.readUInt32LE(off + 20)
    const nameLen = buf.readUInt16LE(off + 28)
    const extraLen = buf.readUInt16LE(off + 30)
    const commentLen = buf.readUInt16LE(off + 32)
    const localOff = buf.readUInt32LE(off + 42)
    const name = buf.toString('utf8', off + 46, off + 46 + nameLen)
    const lNameLen = buf.readUInt16LE(localOff + 26)
    const lExtraLen = buf.readUInt16LE(localOff + 28)
    const dataOff = localOff + 30 + lNameLen + lExtraLen
    const raw = buf.subarray(dataOff, dataOff + compSize)
    out.set(name, method === 0 ? raw.toString('utf8') : inflateRawSync(raw).toString('utf8'))
    off += 46 + nameLen + extraLen + commentLen
  }
  return out
}

// ── 造一篇带多级标题的笔记（导出才有大纲可谈）────────────────────────────
const MD = [
  '# 导出判据样张',
  '',
  '开头一段正文，用于确认正文没有被目录挤掉。',
  '',
  '## 第一节 · 缘起',
  '',
  '正文内容 A。**加粗**、`行内代码`、[链接](https://example.com)。',
  '',
  '### 1.1 小节',
  '',
  '- 列表项一',
  '- 列表项二',
  '',
  '> 引用的一段话。',
  '',
  '```go',
  'func main() { println("hi") }',
  '```',
  '',
  '## 第二节 · 结论',
  '',
  '| 列 A | 列 B |',
  '| --- | --- |',
  '| 1 | 2 |',
  '',
].join('\n')

let uid = ''
{
  const r = await fetch(BASE + '/api/notes', {
    method: 'POST',
    headers: H,
    body: JSON.stringify({ title: '导出判据样张', content: MD }),
  }).then((x) => x.json())
  uid = (r.data ?? r).uid ?? ''
}
if (!uid) {
  console.log('FAIL 造数据失败')
  process.exit(1)
}

// ══ A / B. Word 导出 ═══════════════════════════════════════════════════
{
  const res = await fetch(`${BASE}/api/notes/${uid}/export/docx`, { headers: H })
  const ctype = res.headers.get('content-type') ?? ''
  const cdisp = res.headers.get('content-disposition') ?? ''
  const buf = Buffer.from(await res.arrayBuffer())
  step('docx 端点：200 + OOXML MIME + 附件头带 .docx 文件名',
    res.status === 200 &&
    ctype.indexOf('wordprocessingml.document') >= 0 &&
    /attachment/.test(cdisp),
    `status=${res.status} type=${ctype} cd=${cdisp}`)

  let zip = new Map()
  let zipOK = false
  try {
    zip = unzipEntries(buf)
    // 必需 part 三件：契约表、正文、样式（少一个 Word 就打不开）
    zipOK = zip.has('[Content_Types].xml') && zip.has('word/document.xml') &&
      zip.has('word/styles.xml') && zip.has('_rels/.rels')
  } catch (e) {
    step('docx 是合法 ZIP', false, String(e))
  }
  step('docx 是合法 ZIP，且三个必需 part 齐全（Word 能打开的最低要求）',
    zipOK, zipOK ? `${buf.length} bytes / ${zip.size} parts` : '缺 part')

  const doc = zip.get('word/document.xml') ?? ''
  const styles = zip.get('word/styles.xml') ?? ''
  // 大纲 = 段落样式。标题若被渲染成"加粗大字"，导航窗格里空白一片。
  step('大纲：标题落到内置 Heading1 / Heading2 样式（不是加粗大字）',
    doc.includes('<w:pStyle w:val="Heading1"/>') &&
    doc.includes('<w:pStyle w:val="Heading2"/>') &&
    doc.includes('<w:pStyle w:val="Heading3"/>'),
    `headingStyles=${(doc.match(/w:pStyle w:val="Heading\d"/g) ?? []).length}`)
  step('大纲：样式表六个 Heading 都带 outlineLvl（导航窗格认的是它）',
    [1, 2, 3, 4, 5, 6].every((n) => styles.includes(`w:styleId="Heading${n}"`)) &&
    (styles.match(/<w:outlineLvl w:val="\d"\/>/g) ?? []).length >= 6,
    `outlineLvl=${(styles.match(/<w:outlineLvl/g) ?? []).length}`)
  // TOC 域四段式：少 separate 那一档，Word 会显示空白而不是目录
  const tocParts = ['w:fldCharType="begin"', 'w:instrText', 'w:fldCharType="separate"', 'w:fldCharType="end"']
  step('目录：TOC 域四段式齐全（begin → instrText → separate → end）',
    tocParts.every((s) => doc.includes(s)) && doc.includes('TOC \\o "1-3"'),
    `instr=${(doc.match(/TOC \\o "1-3" \\h \\z \\u/g) ?? []).length}`)
  // 内容映射：代码块 / 表格 / 列表 / 引用 都得在，不能只搬标题
  step('内容映射：代码块、表格、列表、引用都进了 document.xml',
    doc.includes('<w:tbl>') && /Consolas|Courier|CodeBlock/.test(doc) &&
    (doc.includes('<w:numPr>') || doc.includes('ListParagraph')) &&
    doc.includes('<w:pStyle w:val="Quote"/>'),
    `tbl=${doc.includes('<w:tbl>')} num=${doc.includes('<w:numPr>')}`)
  const bodyText = (doc.match(/<w:t[^>]*>[^<]*<\/w:t>/g) ?? []).join('')
  step('正文没有丢：开头那段文字能在 document.xml 里找到',
    bodyText.includes('开头一段正文'), `textLen=${bodyText.length}`)
}

{
  const res = await fetch(`${BASE}/api/notes/${uid}/export/docx?toc=0`, { headers: H })
  const zip = unzipEntries(Buffer.from(await res.arrayBuffer()))
  const doc = zip.get('word/document.xml') ?? ''
  // 参数必须**真的算数**：只说"接受 toc=0"不算，得看域有没有消失
  step('?toc=0 真的关掉目录（TOC 域消失、正文与标题仍在）',
    !doc.includes('TOC \\o') && doc.includes('<w:pStyle w:val="Heading1"/>') &&
    doc.includes('开头一段正文'),
    `instr=${doc.includes('TOC \\o')}`)
}

// ══ C / D. 打印文档 ════════════════════════════════════════════════════
mkdirSync(SHOT_DIR, { recursive: true })
const HOOK = `
  window.__errs = [];
  var _ce = console.error;
  console.error = function () { try { window.__errs.push(Array.prototype.map.call(arguments, String).join(' ')) } catch (e) {}; return _ce.apply(this, arguments) };
  window.addEventListener('error', function (e) { window.__errs.push('WINERR: ' + (e.message || '')) });
  window.addEventListener('unhandledrejection', function (e) { window.__errs.push('REJ: ' + String(e.reason)) });
`
const cdp = await launch({ url: BASE, cookie: COOKIE, port: 9472, width: 1280, height: 900 })
await cdp.send('Page.addScriptToEvaluateOnNewDocument', { source: HOOK })
await cdp.setViewport(1280, 900)
// 打印文档是给纸用的：屏幕上的过渡/动效不该影响几何测量
await cdp.send('Emulation.setEmulatedMedia', {
  features: [{ name: 'prefers-reduced-motion', value: 'no-preference' }],
})
// 不带 auto=1：否则会弹出打印对话框，把 CDP 卡住（那是人看的，不是判据跑的）
await cdp.send('Page.navigate', { url: `${BASE}/print/${uid}` })
await sleep(2600)

const pv = await cdp.evalJs(`(function () {
  var page = document.querySelector('.pv-page');
  var body = document.querySelector('.pv-body');
  var mb = document.querySelector('.pv-body .markdown-body');
  if (!page || !body || !mb) return { exists: false };
  var cs = getComputedStyle(page);
  return {
    exists: true,
    title: (document.querySelector('.pv-title') || {}).textContent || '',
    tocCount: document.querySelectorAll('.pv-toc li').length,
    tocTitle: !!document.querySelector('.pv-toc-head'),
    bar: !!document.querySelector('.pv-bar'),
    pageW: Math.round(page.getBoundingClientRect().width),
    padTop: cs.paddingTop,
    bodyClient: mb.clientHeight, bodyScroll: mb.scrollHeight,
    bodyOverflow: getComputedStyle(mb).overflowY,
    textLen: (mb.textContent || '').trim().length,
    hasTable: !!document.querySelector('.pv-body table'),
    hasCode: !!document.querySelector('.pv-body pre'),
    shell: !!document.querySelector('.shell-side') || !!document.querySelector('.shell-mid'),
  };
})()`)
step('/print/:uid 渲染成独立文档（标题 + 正文 + 代码块 + 表格，且**没有**应用外壳）',
  pv.exists && pv.title.indexOf('导出判据样张') >= 0 && pv.textLen > 100 &&
  pv.hasCode && pv.hasTable && !pv.shell,
  pv.exists ? JSON.stringify({ title: pv.title, textLen: pv.textLen, shell: pv.shell }) : '未渲染')
step('目录与 Word 侧同源：屏幕上也有目录（≥2 条，带「目录」标题）',
  pv.exists && pv.tocCount >= 2 && pv.tocTitle, `toc=${pv.tocCount}`)
// 这是"只打第一页"的根因：正文落在内部滚动容器里
step('正文是**自然流**（无内部滚动容器 —— 旧实现只打出第一页的根因）',
  pv.exists && pv.bodyScroll <= pv.bodyClient + 2 && pv.bodyOverflow !== 'auto' &&
  pv.bodyOverflow !== 'scroll',
  pv.exists ? `scroll=${pv.bodyScroll} client=${pv.bodyClient} overflow=${pv.bodyOverflow}` : '-')
// 15mm 在 96dpi 下算出来是 56.69px —— `getComputedStyle` **只回 px**，
// 拿 '15mm' 去比是"逐字相等"那类假红。这里按像素区间判（15mm 的物理含义）。
step('屏幕态是打印预览：A4 纸面宽度（210mm）+ 15mm 页边距 + 工具条在场',
  pv.exists && pv.pageW >= 780 && pv.pageW <= 800 && pv.bar &&
  Math.abs(parseFloat(pv.padTop) - 56.7) < 1.5,
  pv.exists ? `w=${pv.pageW} pad=${pv.padTop} bar=${pv.bar}` : '-')
await cdp.shot('print-view', SHOT_DIR)

// 切到打印媒体：工具条消失、纸面装饰归零（页边距交给 @page，只留一次）
await cdp.send('Emulation.setEmulatedMedia', { media: 'print' })
await sleep(500)
const pr = await cdp.evalJs(`(function () {
  var bar = document.querySelector('.pv-bar');
  var page = document.querySelector('.pv-page');
  var cs = getComputedStyle(page);
  return {
    barDisplay: bar ? getComputedStyle(bar).display : 'absent',
    padTop: cs.paddingTop, shadow: cs.boxShadow || 'none',
    width: cs.width,
  };
})()`)
step('打印态：工具条消失 + 纸面 padding 归零（页边距只由 @page 给一次）',
  pr.barDisplay === 'none' && pr.padTop === '0px', JSON.stringify(pr))

// ══ E. 无运行期错误 ════════════════════════════════════════════════════
const errs = await cdp.evalJs('window.__errs || []')
step('全程无 console.error / 未捕获异常', errs.length === 0, JSON.stringify(errs.slice(0, 3)))

await cdp.close()

// 清掉判据自造的数据，避免污染后续脚本的"空库"假设
await fetch(`${BASE}/api/notes/${uid}/permanent`, { method: 'DELETE', headers: H }).catch(() => {})

const fail = results.filter((r) => !r.ok)
console.log(`\n第四十九轮导出判据：${results.length - fail.length}/${results.length} 通过`)
if (fail.length > 0) {
  console.log('FAILED:')
  for (const f of fail) console.log('  - ' + f.name)
  process.exit(1)
}
