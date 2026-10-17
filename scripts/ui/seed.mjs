// UI 验收用的种子数据：建账号 → 登录 → 造文件夹与三篇互相链接的笔记。
//
// 单独成一个脚本，而不是塞进截图流程里，是为了让"造数据"与"看渲染"解耦：
// 数据只需造一次，之后反复截图不必重造（服务与数据目录常驻即可）。
//
// 用法：
//   node scripts/ui/seed.mjs --url=http://127.0.0.1:18080 --password=ui-pass-1234
//
// 输出：把登录拿到的 auth_token 打到 stdout 最后一行（供 shots.mjs --cookie 使用）。

import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { dirname, resolve } from 'node:path'

function arg(name, fallback) {
  const hit = process.argv.slice(2).find((a) => a.startsWith(`--${name}=`))
  return hit ? hit.slice(name.length + 3) : fallback
}

const HERE = dirname(fileURLToPath(import.meta.url))
const BASE = arg('url', 'http://127.0.0.1:18080').replace(/\/$/, '')
const PASSWORD = arg('password', 'ui-pass-1234')

// 5.1.1：非 GET/HEAD 必须带 CSRF 头，否则 403。
const WRITE_HEADERS = { 'Content-Type': 'application/json', 'X-Notes-Client': '1' }

// 【必须解包】后端统一返回 {data:...}（12 章）。不解包会把整个信封当成实体，
// 取 .uid 得到 undefined，后续 PUT 打到 /api/notes/undefined —— 404 且不报明显错。
function unwrap(json) {
  return json?.data ?? json
}

async function post(path, body, cookie = '') {
  const res = await fetch(BASE + path, {
    method: 'POST',
    headers: { ...WRITE_HEADERS, ...(cookie ? { Cookie: `auth_token=${cookie}` } : {}) },
    body: JSON.stringify(body),
  })
  const text = await res.text()
  if (!res.ok) throw new Error(`POST ${path} -> ${res.status}: ${text.slice(0, 200)}`)
  return unwrap(JSON.parse(text))
}

async function put(path, body, cookie) {
  const res = await fetch(BASE + path, {
    method: 'PUT',
    headers: { ...WRITE_HEADERS, Cookie: `auth_token=${cookie}` },
    body: JSON.stringify(body),
  })
  const text = await res.text()
  if (!res.ok) throw new Error(`PUT ${path} -> ${res.status}: ${text.slice(0, 200)}`)
  return unwrap(JSON.parse(text))
}

async function getJson(path, cookie = '') {
  const res = await fetch(BASE + path, {
    headers: cookie ? { Cookie: `auth_token=${cookie}` } : {},
  })
  if (!res.ok) throw new Error(`GET ${path} -> ${res.status}`)
  return unwrap(await res.json())
}

async function upload(path, form, cookie) {
  const res = await fetch(BASE + path, {
    method: 'POST',
    // 注意：**不能**带 WRITE_HEADERS 里的 Content-Type —— multipart 的
    // boundary 由 fetch 自动生成，手写 json 头会让服务端解析失败。
    headers: { 'X-Notes-Client': '1', Cookie: `auth_token=${cookie}` },
    body: form,
  })
  const text = await res.text()
  if (!res.ok) throw new Error(`POST ${path} -> ${res.status}: ${text.slice(0, 200)}`)
  return unwrap(JSON.parse(text))
}

function cookieOf(res) {
  // Node 的 fetch 不暴露 HttpOnly Cookie 到 headers.get('set-cookie')，
  // 但 getSetCookie() 能拿到；这里直接按名字取值。
  const raw = res.headers.getSetCookie?.() ?? []
  for (const c of raw) {
    const m = /auth_token=([^;]+)/.exec(c)
    if (m) return m[1]
  }
  return ''
}

const NOTE_B = `# 会议纪要

这是一篇用来验收**阅读宽度**与**信息面板**的种子笔记。

## 待办

- [x] 确认分屏比例拖拽
- [ ] 检查窄屏下工具栏是否折叠
- [ ] 走一遍响应式断点

## 代码块

` +
  '```go\n' +
  'func main() {\n' +
  '\tfmt.Println("hello")\n' +
  '}\n' +
  '```\n\n' +
  `> 引用块：用来验证排版间距。

| 列一 | 列二 |
| --- | --- |
| A | B |
`

const NOTE_A = `# 项目周报

## 概述

本周完成三栏布局的响应式改造。这是一段刻意写长的正文，用来在截图里观察
舒适阅读宽度是否生效、窄栏是否居中、以及长段落换行后的行高与段间距。

响应式断点是三个：桌面三栏、平板双栏、手机单列。缩窄浏览器窗口时，
工具栏应当自动折叠进「更多」下拉，而不是把按钮挤到容器外面被截断。

## 链接

- 见 [会议纪要](/note/UID_B)
- 悬空链接示例：[尚未创建的笔记](/note/00000000-0000-0000-0000-000000000000)

## 任务

- [ ] 补充移动端抽屉形态
- [x] 修掉折叠按钮的空白

正文继续铺开，用于测量容器宽度下的排版表现。左侧不应贴边，右侧也不应溢出屏幕外。
`

const NOTE_C = `# 灵感速记

一行短笔记。短内容最容易暴露 flex item 默认 fit-content 的问题：
容器会缩到内容宽度，而不是撑满设定的宽度。
`

// 【M3 第 4 批 · D9】七列宽表格：min-content 远大于正文容器宽，用来验
// "表格自身可横向滚动、右边几列能滚到"（方案书条目 45）。列内容刻意写长，
// 保证 min-content 超过任何合理容器宽度。
const NOTE_WIDE = `# 宽表格验收

下面是一张**七列**宽表格，用来验证正文里的表格可以横向滚动。

| 列一 | 列二 | 列三 | 列四 | 列五 | 列六 | 列七 |
| --- | --- | --- | --- | --- | --- | --- |
| 第一行第一列 | 第一行第二列 | 第一行第三列 | 第一行第四列 | 第一行第五列 | 第一行第六列 | 第一行第七列 |
| 第二行第一列 | 第二行第二列 | 第二行第三列 | 第二行第四列 | 第二行第五列 | 第二行第六列 | 第二行第七列 |
| 第三行第一列 | 第三行第二列 | 第三行第三列 | 第三行第四列 | 第三行第五列 | 第三行第六列 | 第三行第七列 |

表格之后还有一段正文，确认滚到底后能回来。
`

async function main() {
  // ① 建账号（已存在则 409，忽略）
  const setupRes = await fetch(BASE + '/api/auth/setup', {
    method: 'POST',
    headers: WRITE_HEADERS,
    body: JSON.stringify({ password: PASSWORD }),
  })
  if (![201, 409].includes(setupRes.status)) {
    throw new Error(`setup -> ${setupRes.status}: ${(await setupRes.text()).slice(0, 200)}`)
  }

  // ② 登录拿 Cookie
  const loginRes = await fetch(BASE + '/api/auth/login', {
    method: 'POST',
    headers: WRITE_HEADERS,
    body: JSON.stringify({ password: PASSWORD }),
  })
  if (!loginRes.ok) throw new Error(`login -> ${loginRes.status}`)
  const cookie = cookieOf(loginRes)
  if (!cookie) throw new Error('登录未拿到 auth_token（可能被 HttpOnly 隐藏）')

  // ③ 文件夹：让侧边栏有东西可折叠。
  // Create 只回 id（数字），不是对象 —— 直接用返回值当 folderId 会传 undefined，
  // 笔记会静默落到根目录。
  //
  // 幂等：先拉全树按名复用，避免重复执行 seed 时堆出一模一样的文件夹
  // （服务与数据目录常驻，seed 会被反复跑）。
  const folderId = {}
  const flat = (nodes, out = []) => {
    for (const n of nodes ?? []) {
      out.push(n)
      flat(n.children, out)
    }
    return out
  }
  const existing = flat(await getJson('/api/folders/tree', cookie))
  for (const name of ['工作', '灵感']) {
    const hit = existing.find((n) => n.name === name)
    if (hit) {
      folderId[name] = hit.id
      continue
    }
    const r = await post('/api/folders', { name }, cookie)
    folderId[name] = typeof r === 'object' ? (r.id ?? r.uid) : r
    if (!folderId[name]) throw new Error(`建文件夹「${name}」未拿到 id`)
  }

  // ④ 笔记：先建 B（被 A 引用），再建 A
  const b = await post('/api/notes', { title: '会议纪要', content: NOTE_B, folderId: folderId['工作'] }, cookie)
  const a = await post(
    '/api/notes',
    { title: '项目周报', content: NOTE_A.replace('UID_B', b.uid), folderId: folderId['工作'] },
    cookie,
  )
  const c = await post('/api/notes', { title: '灵感速记', content: NOTE_C, folderId: folderId['灵感'] }, cookie)
  const wide = await post('/api/notes', { title: '宽表格验收', content: NOTE_WIDE, folderId: folderId['工作'] }, cookie)

  // ⑤ 封面笔记（D5：卡片视图的封面横幅）：先建笔记 → 上传图片附件 →
  //    PUT metadata.cover 指向附件内容端点（4.3.2：封面 16:9，仅卡片视图）。
  const coverNote = await post('/api/notes', { title: '封面卡片验收', content: '# 封面卡片验收\n\n这篇笔记带封面图。', folderId: folderId['灵感'] }, cookie)
  const png = readFileSync(resolve(HERE, '../../web/public/icons/192.png'))
  const form = new FormData()
  form.append('file', new Blob([png], { type: 'image/png' }), 'cover.png')
  const att = await upload(`/api/attachments?noteUid=${encodeURIComponent(coverNote.uid)}`, form, cookie)
  const coverFull = await getJson(`/api/notes/${coverNote.uid}`, cookie)
  await put(
    `/api/notes/${coverNote.uid}`,
    {
      title: '封面卡片验收',
      content: '# 封面卡片验收\n\n这篇笔记带封面图。',
      metadata: { cover: `/api/attachments/${att.uid}/content` },
      version: coverFull.version,
    },
    cookie,
  )

  // ⑤ 让 B 反向链回 A（验证反链上下文）。PUT 需带乐观锁 version。
  const bFull = await (await fetch(`${BASE}/api/notes/${b.uid}`, {
    headers: { Cookie: `auth_token=${cookie}` },
  })).json()
  const bData = unwrap(bFull)
  await put(
    `/api/notes/${b.uid}`,
    {
      title: '会议纪要',
      content: NOTE_B + `\n\n## 关联\n\n见 [项目周报](/note/${a.uid})\n`,
      version: bData.version,
    },
    cookie,
  )

  console.error(
    `seed 完成：folders=工作/灵感 notes=${a.uid.slice(0, 8)}/${b.uid.slice(0, 8)}/${c.uid.slice(0, 8)}/${wide.uid.slice(0, 8)}/${coverNote.uid.slice(0, 8)}`,
  )
  // stdout 只给 Cookie，方便 `node seed.mjs` 直接喂给 shots --cookie
  console.log(cookie)
}

main().catch((e) => {
  console.error('seed 失败: ' + (e?.stack ?? e))
  process.exit(1)
})
