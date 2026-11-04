// 第六十八轮 · 界面行为判据（acc-ui33）
//
// 服务端链路已由 acc-ui32-api.mjs 覆盖；这一支只测**必须看见才算数**的五件事，
// 全部来自用户原话：
//
//   S1 上传了封面，第二栏卡片里要**真的显示出图**（`naturalWidth > 0`，
//      不是"DOM 里有个 img" —— 双层 URL 前缀的旧 bug 正是 img 存在但静默 404）
//   S2 预览态属性面板可改（【第六十九轮反转】原判据是"预览态只读"，该决策已被
//      用户本人推翻：行业惯例 Notion / Obsidian 阅读态允许改属性，只读只剩回收站）
//   S3 切到编辑态后同一批控件恢复可写（防止"为了只读而永久禁用"的假修）
//   S4 改笔记本后面包屑跟着变（不刷新页面）
//   S5 看板只有一列时**铺满**容器宽（不是一根 260px 窄柱贴左）
//   S6 预览态点站内链接走路由跳转，不整页刷新（整页刷新就丢阅读位置）
//
// 【第七十四轮】补两条测试卫生：
//   ① 封面只在**卡片**视图渲染 ⇒ S1 必须自己把展示方式钉到卡片。继承上一个脚本
//      留下的 `list_view_mode='list'` 时，`img.card-cover` 一个都不存在，S1 会
//      以 `[null]` 假红（判据不许假设前置状态）。
//   ② S2 反转成当前口径（见上）。
//
// 用法：node scripts/ui/acc-ui33.mjs [--dump]
import { launch, sleep } from './cdp.mjs'

const BASE = (process.env.ACC_URL ?? 'http://127.0.0.1:18081').replace(/\/$/, '')
const PW = process.env.ACC_PW ?? 'ui-pass-1234'
const DUMP = process.argv.includes('--dump')
const results = []
function step(name, ok, detail = '') {
  results.push({ name, ok })
  console.log(`${ok ? 'PASS' : 'FAIL'}  ${name}${detail ? '  [' + detail + ']' : ''}`)
}

// ── 准备数据（走 API，界面只用来"看"）────────────────────────────────
const login = await fetch(BASE + '/api/auth/login', {
  method: 'POST',
  headers: { 'Content-Type': 'application/json', 'X-Notes-Client': '1' },
  body: JSON.stringify({ password: PW }),
})
const COOKIE = (login.headers.get('set-cookie') ?? '').match(/auth_token=([^;]+)/)?.[1] ?? ''
if (!COOKIE) {
  console.log('FAIL  登录失败（先跑 scripts/ui/seed.mjs）')
  process.exit(1)
}
const H = { 'Content-Type': 'application/json', 'X-Notes-Client': '1', Cookie: `auth_token=${COOKIE}` }
async function api(method, path, body) {
  const res = await fetch(BASE + path, {
    method,
    headers: H,
    body: body === undefined ? undefined : JSON.stringify(body),
  })
  const json = await res.json().catch(() => null)
  if (!res.ok) throw new Error(`${method} ${path} -> ${res.status} ${JSON.stringify(json).slice(0, 160)}`)
  return json?.data ?? json
}

const stamp = Date.now().toString(36)
const folderA = await api('POST', '/api/folders', { name: '甲组' + stamp })
const folderB = await api('POST', '/api/folders', { name: '乙组' + stamp })

const coverNote = await api('POST', '/api/notes', {
  title: '封面判据' + stamp,
  content: '# 封面判据\n\n这篇有封面。',
  folderId: folderA.id,
})

// 上传一张 1×1 PNG 并设为封面（存 uid —— 与服务端口径一致）
const PNG = Buffer.from(
  'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==',
  'base64',
)
const fd = new FormData()
fd.append('file', new Blob([PNG], { type: 'image/png' }), 'cover.png')
const upRes = await fetch(`${BASE}/api/attachments?noteUid=${coverNote.uid}`, {
  method: 'POST',
  headers: { 'X-Notes-Client': '1', Cookie: `auth_token=${COOKIE}` },
  body: fd,
})
const att = (await upRes.json())?.data
if (!att?.uid) {
  console.log('FAIL  封面上传失败')
  process.exit(1)
}
await api('PUT', `/api/notes/${coverNote.uid}`, {
  title: coverNote.title,
  content: coverNote.content,
  metadata: { cover: att.uid },
  version: coverNote.version,
})

// 封面只在卡片视图渲染 ⇒ 自己把展示方式钉住，别继承上一个脚本留下的偏好
await api('PUT', '/api/preferences', { list_view_mode: 'card' })

// 双链：源 → 目标
const target = await api('POST', '/api/notes', { title: '目标笔记' + stamp, content: '我是目标。' })
const source = await api('POST', '/api/notes', {
  title: '链接源' + stamp,
  content: `正文里链到 [${target.title}](/note/${target.uid}) 。`,
})

// 看板：三个标签各带一条任务 ⇒ 三列；只留一个标签的库用「未分类」验证一列铺满
for (const name of ['甲标签' + stamp, '乙标签' + stamp, '丙标签' + stamp]) {
  const tag = await api('POST', '/api/tags', { name })
  const n = await api('POST', '/api/notes', {
    title: '任务笔记' + name,
    content: `- [ ] ${name} 的任务`,
  })
  await api('PUT', `/api/notes/${n.uid}/tags`, { tags: [tag.name] })
}

const browser = await launch({
  port: 9341,
  cookie: COOKIE,
  url: BASE + '/folder/' + folderA.id,
  width: 1440,
  height: 900,
})
await browser.setViewport(1440, 900)
await sleep(1200)

async function evalJs(js) {
  return browser.evalJs(js)
}

/** 轮询等待条件成立（最多 ms 毫秒）。 */
async function waitFor(expr, ms = 6000) {
  const t0 = Date.now()
  while (Date.now() - t0 < ms) {
    try {
      if (await evalJs(expr)) return true
    } catch {
      /* 页面还没就绪 */
    }
    await sleep(150)
  }
  return false
}

/**
 * 按选择器点击**第一个可见**的匹配元素。
 *
 * 为什么不能只取 `querySelector`：同一页面上 aria-label 会重复（工具栏的
 * `[aria-label="编辑"]` 与某个隐藏的 `.flag-mode` 元素都叫这个名字），而隐藏的
 * 那个零尺寸、坐标在 (0,0)，点上去什么都不会发生 —— 判据会以"点了没反应"的
 * 形态假红，且看不出原因。
 */
async function clickSelector(sel) {
  const rect = await evalJs(`(() => {
    for (const el of document.querySelectorAll(${JSON.stringify(sel)})) {
      const r = el.getBoundingClientRect()
      if (r.width > 0 && r.height > 0) {
        return { x: r.left + r.width / 2, y: r.top + r.height / 2, w: r.width, h: r.height }
      }
    }
    return null
  })()`)
  if (!rect || rect.w === 0) return false
  for (const type of ['mousePressed', 'mouseReleased']) {
    await browser.send('Input.dispatchMouseEvent', {
      type,
      x: rect.x,
      y: rect.y,
      button: 'left',
      clickCount: 1,
    })
  }
  return true
}

if (DUMP) {
  console.log('URL:', await evalJs('location.pathname'))
  console.log(
    'cards:',
    await evalJs(`Array.from(document.querySelectorAll('.list-body .card')).slice(0,3).map(e=>e.className)`) ,
  )
  console.log('covers:', await evalJs(`document.querySelectorAll('img.card-cover').length`))
  console.log('panel inputs:', await evalJs(`document.querySelectorAll('.pp-input,.pp-select,.pp-textarea,.pp-file').length`))
}

// ── S1：卡片封面真的显示出图 ──────────────────────────────────────────
const coverOk = await waitFor(`document.querySelectorAll('.list-body img.card-cover').length > 0`)
const coverInfo = await evalJs(`(() => {
  const img = document.querySelector('.list-body img.card-cover')
  if (!img) return null
  return { src: img.getAttribute('src'), nw: img.naturalWidth, complete: img.complete }
})()`)
step(
  'S1 卡片封面真的加载出来（naturalWidth > 0，URL 只有一个 /api/attachments/ 前缀）',
  coverOk &&
    !!coverInfo &&
    coverInfo.nw > 0 &&
    coverInfo.src.split('/api/attachments/').length === 2,
  JSON.stringify(coverInfo),
)

// ── S2/S3：预览态只读，编辑态可写 ─────────────────────────────────────
// 直接进这篇的 /note 页（默认进预览 —— 4.4.2.3 的口径），再点开属性面板。
// 注意面板是**抽屉**，入口是工具栏上的 `[aria-label="属性面板"]`：不点开就量
// 不到任何 `.pp-*`，"控件数 0"会被误读成"只读生效"（假绿）。
await browser.send('Page.navigate', { url: BASE + '/note/' + coverNote.uid })
await sleep(2200)
await clickSelector('[aria-label="属性面板"]')
await waitFor(`document.querySelectorAll('.pp-input,.pp-select,.pp-textarea,.pp-file').length > 0`)
await sleep(400)

const roInfo = await evalJs(`(() => {
  const ro = document.querySelector('.pp-ro')
  const ctrls = Array.from(document.querySelectorAll('.pp-input,.pp-select,.pp-textarea,.pp-file'))
  return {
    hint: ro ? ro.textContent.trim() : '',
    total: ctrls.length,
    locked: ctrls.filter((e) => e.disabled || e.readOnly).length,
  }
})()`)
step(
  'S2 预览态：属性面板可改（只读只属于回收站），且没有「预览中为只读」提示',
  roInfo.total > 0 && roInfo.locked === 0 && !/预览中为只读/.test(roInfo.hint),
  JSON.stringify(roInfo),
)

// 切到编辑态：同一批控件必须恢复可写（否则就是"永久禁用"的假修）
await clickSelector('[aria-label="编辑"]')
await sleep(1000)
const editInfo = await evalJs(`(() => {
  const ctrls = Array.from(document.querySelectorAll('.pp-input,.pp-select,.pp-textarea,.pp-file'))
  return {
    total: ctrls.length,
    locked: ctrls.filter((e) => e.disabled || e.readOnly).length,
    ro: !!document.querySelector('.pp-ro'),
  }
})()`)
step(
  'S3 编辑态：同一批控件恢复可写，只读提示消失（只读只属于预览 / 回收站）',
  editInfo.total > 0 && editInfo.locked === 0 && editInfo.ro === false,
  JSON.stringify(editInfo),
)

// ── S4：改笔记本后面包屑同步 ──────────────────────────────────────────
const crumbBefore = await evalJs(`(document.querySelector('.crumbs')?.textContent ?? '').trim()`)
const moved = await evalJs(`(() => {
  const sel = document.querySelector('.pp-select.field-select')
  if (!sel) return { ok: false, why: 'no select' }
  sel.value = ${JSON.stringify(String(folderB.id))}
  sel.dispatchEvent(new Event('change', { bubbles: true }))
  return { ok: true }
})()`)
const crumbOk = await waitFor(
  `(document.querySelector('.crumbs')?.textContent ?? '').includes(${JSON.stringify('乙组' + stamp)})`,
  6000,
)
const crumbAfter = await evalJs(`(document.querySelector('.crumbs')?.textContent ?? '').trim()`)
step(
  'S4 改笔记本后面包屑跟着变（不刷新页面）',
  moved.ok && crumbOk && crumbAfter !== crumbBefore,
  `before="${crumbBefore}" after="${crumbAfter}"`,
)

// ── S5：看板一列铺满 ─────────────────────────────────────────────────
await browser.send('Page.navigate', { url: BASE + '/tasks?view=kanban' })
await sleep(2200)
const board1 = await evalJs(`(() => {
  const board = document.querySelector('.tv-board')
  const col = document.querySelector('.tv-col')
  if (!board || !col) return null
  return {
    cols: document.querySelectorAll('.tv-col').length,
    boardW: Math.round(board.getBoundingClientRect().width),
    colW: Math.round(col.getBoundingClientRect().width),
    scrollW: Math.round(board.scrollWidth),
  }
})()`)
step(
  'S5 看板列宽可分配（N 列时每列 ≈ 容器宽 / N，而不是固定 260px 贴左）',
  !!board1 &&
    board1.cols >= 1 &&
    board1.colW >= Math.floor((board1.boardW / board1.cols) * 0.8) &&
    board1.colW > 262,
  JSON.stringify(board1),
)

// ── S6：预览态站内链接走路由 ─────────────────────────────────────────
await browser.send('Page.navigate', { url: BASE + '/note/' + source.uid })
await sleep(2200)
// 埋一个标记：整页刷新会把它抹掉（这就是"阅读位置丢失"的可测形态）
await evalJs('window.__noReloadProbe = 1; true')
const opened = await clickSelector('.markdown-body a[href^="/note/"]')
await sleep(1500)
const navInfo = await evalJs(`({
  path: location.pathname,
  probe: window.__noReloadProbe ?? null,
  title: document.querySelector('h1')?.textContent?.trim() ?? '',
})`)
step(
  'S6 预览态点站内链接：URL 变了、页面没整页刷新、落到目标笔记',
  opened && navInfo.path === `/note/${target.uid}` && navInfo.probe === 1,
  JSON.stringify(navInfo),
)

browser.close()

const fail = results.filter((r) => !r.ok).length
console.log(`\n界面行为：${results.length - fail}/${results.length} 通过`)
process.exit(fail === 0 ? 0 : 1)
