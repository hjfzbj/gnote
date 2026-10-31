// 第六十八轮 · 服务端链路判据（acc-ui32-api）
//
// 这一支不碰浏览器：封面三件事 + PDF 书签 + 双链索引全是**服务端事实**，
// 用 HTTP 直接读回真实状态比截图可信得多 —— 用户报的"附件没移除""存了两份"
// 恰恰是"界面显示成功、库里没变"这一类，只能回读接口。
//
// 判据：
//   A. 封面上传两次（同图同篇）→ 同一个 uid、附件列表只有 1 条、磁盘 1 个文件
//   B. `metadata.cover` 存的是 **uid**（不是整条路径 —— 那是卡片不显示的根因）
//   C. `DELETE /api/notes/:uid/cover` → metadata 里没有 cover，且附件进入孤儿队列
//   D. 正文里仍引用该图时，移除封面**不**释放附件（判错代价不对称）
//   E. 移除后再传同一张图 → 只有 1 条有效附件（旧的已孤儿，不算重复）
//   F. 声明 20000×20000 的 PNG 被 400 拒绝，且库里不留行
//   G. 导出 PDF 带 `/Outlines` 与 `/PageMode /UseOutlines`
//   H. `[标题](/note/<uid>)` 真的进索引：出链 / 反链都能查到
//
// 用法：node scripts/ui/acc-ui32-api.mjs（默认 http://127.0.0.1:18081，密码 ui-pass-1234）
import { crc32 } from 'node:zlib'

const BASE = (process.env.ACC_URL ?? 'http://127.0.0.1:18081').replace(/\/$/, '')
const PW = process.env.ACC_PW ?? 'ui-pass-1234'
const results = []
function step(name, ok, detail = '') {
  results.push({ name, ok })
  console.log(`${ok ? 'PASS' : 'FAIL'}  ${name}${detail ? '  [' + detail + ']' : ''}`)
}

const login = await fetch(BASE + '/api/auth/login', {
  method: 'POST',
  headers: { 'Content-Type': 'application/json', 'X-Notes-Client': '1' },
  body: JSON.stringify({ password: PW }),
})
const COOKIE = (login.headers.get('set-cookie') ?? '').match(/auth_token=([^;]+)/)?.[1] ?? ''
if (!COOKIE) {
  console.log('FAIL  登录失败（先跑 scripts/ui/seed.mjs 初始化密码）')
  process.exit(1)
}
const H = { 'Content-Type': 'application/json', 'X-Notes-Client': '1', Cookie: `auth_token=${COOKIE}` }

async function api(method, path, body, headers = H) {
  const res = await fetch(BASE + path, {
    method,
    headers,
    body: body === undefined ? undefined : typeof body === 'string' ? body : JSON.stringify(body),
  })
  const text = await res.text()
  let json = null
  try {
    json = JSON.parse(text)
  } catch {
    /* 非 JSON（PDF 字节流）时留 null */
  }
  return { status: res.status, json, text, buf: Buffer.from(text, 'utf8'), res }
}
const data = (r) => r.json?.data ?? r.json ?? null

// ── 测试用素材 ────────────────────────────────────────────────────────
/** 一张真的 2×2 PNG（标准库不可能手写，这里用最小可用的构造方式）。 */
function tinyPng() {
  // 1×1 红色 PNG 的固定字节（IHDR/IDAT/IEND 全部带正确 CRC），免去引入图片库
  return Buffer.from(
    'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==',
    'base64',
  )
}

/** 造"声明 w×h、实际只有表头"的 PNG：解压炸弹的形态。 */
function hugePng(w, h) {
  const ihdr = Buffer.alloc(13)
  ihdr.writeUInt32BE(w, 0)
  ihdr.writeUInt32BE(h, 4)
  ihdr[8] = 8
  ihdr[9] = 2
  const chunk = Buffer.concat([Buffer.from('IHDR'), ihdr])
  const len = Buffer.alloc(4)
  len.writeUInt32BE(13, 0)
  const crc = Buffer.alloc(4)
  crc.writeUInt32BE(crc32(chunk) >>> 0, 0)
  return Buffer.concat([
    Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]),
    len,
    chunk,
    crc,
  ])
}

async function upload(noteUid, buf, filename = 'cover.png') {
  const fd = new FormData()
  fd.append('file', new Blob([buf], { type: 'image/png' }), filename)
  const res = await fetch(`${BASE}/api/attachments?noteUid=${encodeURIComponent(noteUid)}`, {
    method: 'POST',
    headers: { 'X-Notes-Client': '1', Cookie: `auth_token=${COOKIE}` },
    body: fd,
  })
  const json = await res.json().catch(() => null)
  return { status: res.status, data: json?.data ?? null, error: json?.error ?? null }
}

async function newNote(title, content) {
  const r = await api('POST', '/api/notes', { title, content })
  if (r.status >= 300) throw new Error(`建笔记失败 ${r.status}: ${r.text.slice(0, 200)}`)
  return data(r)
}

const stamp = Date.now().toString(36)

// ── A/B：封面上传去重 + 存 uid ─────────────────────────────────────────
const n1 = await newNote('封面判据·甲' + stamp, '只有正文，没有图片引用。')
const png = tinyPng()
const up1 = await upload(n1.uid, png)
const up2 = await upload(n1.uid, png, 'cover-again.png')
step(
  'A1 同一篇里同内容上传两次 → 同一个 uid（不再存两份）',
  !!up1.data && !!up2.data && up1.data.uid === up2.data.uid,
  `${up1.data?.uid} / ${up2.data?.uid}`,
)

const list1 = data(await api('GET', `/api/attachments?noteUid=${n1.uid}`))
const rows1 = list1?.items ?? list1 ?? []
step(
  'A2 该笔记名下只有 1 条附件行（旧实现是 2 条）',
  Array.isArray(rows1) && rows1.length === 1,
  `rows=${Array.isArray(rows1) ? rows1.length : 'n/a'}`,
)

// 把封面写成 **uid**（与前端一致），并回读确认服务端原样保存
const cov = up1.data.uid
const put = await api('PUT', `/api/notes/${n1.uid}`, {
  title: n1.title,
  content: n1.content,
  metadata: { cover: cov },
  version: n1.version,
})
const got1 = data(await api('GET', `/api/notes/${n1.uid}`))
step(
  'B1 `metadata.cover` 存的是 uid（整条路径会让卡片拼出双层前缀 → 404）',
  put.status === 200 && got1?.metadata?.cover === cov,
  `cover=${JSON.stringify(got1?.metadata?.cover)}`,
)

// ── C：移除封面 → metadata 清空 + 附件进孤儿队列 ───────────────────────
const del = await api('DELETE', `/api/notes/${n1.uid}/cover`)
const got2 = data(await api('GET', `/api/notes/${n1.uid}`))
step(
  'C1 移除封面后 metadata 里没有 cover 键',
  del.status === 200 && got2 && !('cover' in (got2.metadata ?? {})),
  `metadata=${JSON.stringify(got2?.metadata ?? {})}`,
)

const orph = data(await api('GET', '/api/attachments?orphaned=true&limit=50'))
const orphRows = orph?.items ?? orph ?? []
const isOrphan = Array.isArray(orphRows) && orphRows.some((a) => a.uid === cov)
step('C2 该附件真的被释放（进孤儿队列，不再是"仍占用"）', isOrphan, `orphans=${orphRows.length}`)

// 幂等：连点两次不该报错
const del2 = await api('DELETE', `/api/notes/${n1.uid}/cover`)
step('C3 重复移除幂等（返回 200，不是红字）', del2.status === 200, `status=${del2.status}`)

// ── D：正文仍引用时不释放附件 ─────────────────────────────────────────
const n2 = await newNote('封面判据·乙' + stamp, '')
const up3 = await upload(n2.uid, png)
const cov2 = up3.data.uid
const body2 = `# 同一张图\n\n正文里也放了它：\n\n![图](attachment://${cov2})\n`
const put2 = await api('PUT', `/api/notes/${n2.uid}`, {
  title: n2.title,
  content: body2,
  metadata: { cover: cov2 },
  version: n2.version,
})
await api('DELETE', `/api/notes/${n2.uid}/cover`)
const stillThere = data(await api('GET', `/api/attachments?noteUid=${n2.uid}`))
const stillRows = stillThere?.items ?? stillThere ?? []
step(
  'D1 正文仍引用该图 ⇒ 移除封面**不**释放附件（否则正文图 404）',
  put2.status === 200 && Array.isArray(stillRows) && stillRows.length === 1,
  `rows=${Array.isArray(stillRows) ? stillRows.length : 'n/a'}`,
)

// ── E：移除后再传同一张图 → 只有 1 条有效附件 ─────────────────────────
const up4 = await upload(n1.uid, png, 'cover-third.png')
const active = data(await api('GET', `/api/attachments?noteUid=${n1.uid}`))
const activeRows = active?.items ?? active ?? []
step(
  'E1 移除后重传同一张图：有效附件仍是 1 条（不是 2 条重复）',
  !!up4.data && Array.isArray(activeRows) && activeRows.length === 1,
  `rows=${Array.isArray(activeRows) ? activeRows.length : 'n/a'}`,
)

// ── F：解压炸弹 ───────────────────────────────────────────────────────
const n3 = await newNote('封面判据·炸弹' + stamp, '')
const bomb = await upload(n3.uid, hugePng(20000, 20000), 'bomb.png')
const bombRows = data(await api('GET', `/api/attachments?noteUid=${n3.uid}`))
const bombList = bombRows?.items ?? bombRows ?? []
step(
  'F1 声明 20000×20000 的 PNG 被 400 拒绝（服务端不会因解码而 OOM）',
  bomb.status === 400 && /20000/.test(bomb.error?.message ?? ''),
  `${bomb.status} ${bomb.error?.message ?? ''}`,
)
step('F2 被拒的上传不留行（不产生"幽灵附件"）', Array.isArray(bombList) && bombList.length === 0)

// ── G：PDF 书签 ───────────────────────────────────────────────────────
const n4 = await newNote(
  'PDF 判据' + stamp,
  ['# 第一章', '', '正文一。', '', '### 跳到三级', '', '正文二。', '', '## 回到二级', '', '正文三。'].join('\n'),
)
const pdfRes = await fetch(`${BASE}/api/notes/${n4.uid}/export/pdf`, {
  headers: { Cookie: `auth_token=${COOKIE}` },
})
const pdf = Buffer.from(await pdfRes.arrayBuffer())
const hasOutlines = pdf.includes(Buffer.from('/Outlines'))
const hasUseOutlines = pdf.includes(Buffer.from('/UseOutlines'))
step(
  'G1 导出的 PDF 真的带大纲（/Outlines + /PageMode /UseOutlines）',
  pdfRes.status === 200 && pdf.subarray(0, 5).toString() === '%PDF-' && hasOutlines && hasUseOutlines,
  `${pdf.length} 字节 outlines=${hasOutlines} useOutlines=${hasUseOutlines}`,
)
const titles = pdf.toString('latin1').match(/\/Title/g)?.length ?? 0
step('G2 书签条目齐全（文档标题 + 3 个章节）', titles >= 4, `/Title×${titles}`)

// ── H：双链索引 ───────────────────────────────────────────────────────
const target = await newNote('被链接的笔记' + stamp, '我是目标。')
const source = await newNote(
  '链接源' + stamp,
  `正文里链到 [${target.title}](/note/${target.uid}) 与 [悬空](/note/NotAUidAtAll000000) 。`,
)
const out = data(await api('GET', `/api/notes/${source.uid}/outgoing-links`))
const outRows = out?.items ?? out?.links ?? out ?? []
const hitOut = Array.isArray(outRows) && outRows.some((l) => l.uid === target.uid)
step(
  'H1 `[标题](/note/<uid>)` 进索引：源笔记的出链里有目标',
  hitOut,
  `out=${Array.isArray(outRows) ? outRows.length : 'n/a'}`,
)

const back = data(await api('GET', `/api/notes/${target.uid}/backlinks`))
const backRows = back?.items ?? back?.links ?? back ?? []
const hitBack = Array.isArray(backRows) && backRows.some((l) => l.uid === source.uid)
step(
  'H2 目标笔记的反链里有源笔记（双向可查）',
  hitBack,
  `back=${Array.isArray(backRows) ? backRows.length : 'n/a'}`,
)

const fail = results.filter((r) => !r.ok).length
console.log(`\n服务端链路：${results.length - fail}/${results.length} 通过`)
process.exit(fail === 0 ? 0 : 1)
