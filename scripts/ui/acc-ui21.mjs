// 第二十七轮判据（acc-ui21）：**手机单列档的第三栏**与**第一栏导航语义**。
//
// 两条主线：
//   A. 单列档（< 600px）：九个管理视图在手机上此前完全不可见 ——
//      `.shell-main` 恒为 display:none（判定只认 `/note/`），屏幕被列表占满。
//      现口径：`mainOpen` = 编辑器 ∨ 九个视图路由。
//   B. 第一栏：回收站高亮改为路由真源；在视图路由上点"全部/收藏/归档/收件箱"
//      要退出视图（否则侧栏说 A、第三栏还是 B）；每日笔记作为"动作"不设持久高亮。
//
// 运行（需 18080 在服且二进制内嵌本轮 dist）：
//   node scripts/ui/acc-ui21.mjs [--url=...] [--pw=...]
import { launch, sleep, arg } from './cdp.mjs'

const BASE = arg('url', 'http://127.0.0.1:18080')
const PW = arg('pw', 'ui-pass-1234')
const DESK_W = 1600
const PHONE_W = 390
const PHONE_H = 844

const results = []
function step(name, ok, detail = '') {
  results.push({ name, ok })
  console.log(`${ok ? 'PASS' : 'FAIL'}  ${name}${detail ? '  [' + detail + ']' : ''}`)
}

// ── 登录 ────────────────────────────────────────────────────────────────
const lr = await fetch(BASE + '/api/auth/login', {
  method: 'POST',
  headers: { 'Content-Type': 'application/json', 'X-Notes-Client': '1' },
  body: JSON.stringify({ password: PW }),
})
const COOKIE = (lr.headers.get('set-cookie') ?? '').match(/auth_token=([^;]+)/)?.[1] ?? ''
if (!COOKIE) {
  console.log('FAIL 登录失败（用 --pw= 指定密码）')
  process.exit(1)
}
const H = { 'Content-Type': 'application/json', 'X-Notes-Client': '1', Cookie: 'auth_token=' + COOKIE }
const api = async (method, path, body) => {
  const r = await fetch(BASE + path, { method, headers: H, body: body ? JSON.stringify(body) : undefined })
  const t = await r.text()
  let j = null
  try {
    j = JSON.parse(t)
  } catch {
    /* 非 JSON 忽略 */
  }
  return { status: r.status, json: j }
}

// 清场基线：只删"本轮新建"的测试笔记（标题 [ 前缀，或本轮首次点开时由
// 服务端建的空日记）。基线之外的既有数据一律不动。
const before = await api('GET', '/api/notes?limit=200')
const beforeUids = new Set((before.json?.data ?? []).map((r) => r.uid))
{
  const mine = (before.json?.data ?? []).filter(
    (r) => typeof r.title === 'string' && r.title.startsWith('['),
  )
  console.log(`  清场：上一轮遗留测试笔记 ${mine.length} 篇`)
  for (const r of mine) {
    await api('PUT', `/api/notes/${r.uid}/trash`)
    await api('DELETE', `/api/notes/${r.uid}/permanent`)
  }
}

// ── CDP ────────────────────────────────────────────────────────────────
const cdp = await launch({ url: BASE, cookie: COOKIE, port: 9561, width: DESK_W, height: 900 })
const evalJs = (s) => cdp.evalJs(s)
const go = async (path, wait = 2400) => {
  await cdp.send('Page.navigate', { url: BASE + path })
  await sleep(wait)
}
/** 三栏可见性 + 视口宽（手机档判定"显示哪一栏"的唯一依据）。 */
const shellState = () =>
  evalJs(`(function(){
    function st(sel){
      var e = document.querySelector(sel)
      if (!e) return 'missing'
      var cs = getComputedStyle(e)
      if (cs.display === 'none') return 'none'
      var r = e.getBoundingClientRect()
      return cs.display + ' ' + Math.round(r.width) + 'x' + Math.round(r.height) + ' @' + Math.round(r.left)
    }
    var sh = document.querySelector('.shell')
    return {
      vw: window.innerWidth,
      cls: sh ? sh.className : '',
      mid: st('.shell-mid'),
      main: st('.shell-main'),
      mtb: st('.mtb'),
      docW: document.documentElement.scrollWidth,
    }
  })()`)
/** 视图根元素几何（left/top/width/height）。 */
const rectOf = async (sel) =>
  evalJs(`(function(){
    var e = document.querySelector('${sel}'); if(!e) return null
    var r = e.getBoundingClientRect()
    return { l: Math.round(r.left), t: Math.round(r.top), w: Math.round(r.width), h: Math.round(r.height), r: Math.round(r.right) }
  })()`)
const textOf = async (sel) =>
  evalJs(`(function(){ var e = document.querySelector('${sel}'); return e ? (e.textContent||'').trim() : null })()`)
const count = async (sel) => (await evalJs(`document.querySelectorAll('${sel}').length`)) ?? -1
const pathOf = () => evalJs('location.pathname + location.search')
/** 点侧栏项：取 `.side-text` 子元素文本（侧栏节点 textContent 尾部挂着计数）。 */
const clickSide = async (text) =>
  evalJs(`(function(){
    var els = document.querySelectorAll('.side-item, .side-node')
    for (var i = 0; i < els.length; i++) {
      var sp = els[i].querySelector('.side-text')
      var t = (sp ? sp.textContent : els[i].textContent || '').trim()
      if (t === '${text}') { els[i].scrollIntoView({block:'nearest'}); els[i].click(); return true }
    }
    return false
  })()`)
/** 当前侧栏高亮项的文本（无则 ''）。 */
const sideActive = () =>
  evalJs(`(function(){
    var e = document.querySelector('.side-active')
    if (!e) return ''
    var sp = e.querySelector('.side-text')
    return (sp ? sp.textContent : e.textContent || '').trim()
  })()`)
/** 底部导航当前位置（mtb-on 的文本 + aria-current 个数）。 */
const tabState = () =>
  evalJs(`(function(){
    var on = document.querySelector('.mtb .mtb-btn.mtb-on')
    var txt = on ? (on.querySelector('.mtb-txt') ? on.querySelector('.mtb-txt').textContent.trim() : '') : ''
    return { on: txt, current: document.querySelectorAll('.mtb-btn[aria-current="page"]').length }
  })()`)
/** 元素中心点（视口坐标）；找不到返回 null。 */
const centerOf = async (sel) => {
  const r = await rectOf(sel)
  if (!r || r.w === 0 || r.h === 0) return null
  return { x: r.l + Math.round(r.w / 2), y: r.t + Math.round(r.h / 2) }
}
/** 真实鼠标点击（ Teleport 到 body 的菜单用 el.click() 派发不到时走这条）。 */
const mouseClick = async (x, y) => {
  await cdp.send('Input.dispatchMouseEvent', { type: 'mouseMoved', x, y })
  await cdp.send('Input.dispatchMouseEvent', { type: 'mousePressed', x, y, button: 'left', buttons: 1, clickCount: 1 })
  await cdp.send('Input.dispatchMouseEvent', { type: 'mouseReleased', x, y, button: 'left', buttons: 0, clickCount: 1 })
}

// ═══ A. 手机单列档：九个视图必须可见 ═══════════════════════════════════
console.log('\n── A. 手机 390px：九个管理视图可见 ──')
await cdp.setViewport(PHONE_W, PHONE_H)
await sleep(300)

const VIEWS = [
  ['/tasks', '.tasks', '任务'],
  ['/calendar', '.cal', '日历'],
  ['/graph', '.graph', '图谱'],
  ['/trash', '.trash', '回收站'],
  ['/tags', '.tags', '标签管理'],
  ['/templates', '.tpl', '模板管理'],
  ['/attachments', '.att', '附件管理'],
  ['/transfer', '.tr', '导入导出'],
]

const geo = []
for (const [path, rootSel, label] of VIEWS) {
  await go(path, 2600)
  const s = await shellState()
  const rc = await rectOf(rootSel)
  geo.push({ path, rc, docW: s.docW })
  const mainOk = s.main.startsWith('flex') && Math.abs(parseInt(s.main.split(' ')[1], 10) - PHONE_W) <= 1
  const midHidden = s.mid === 'none'
  step(
    `A 手机 ${path}：第三栏占满屏（${label}）`,
    mainOk && midHidden,
    `main=${s.main} mid=${s.mid}`,
  )
  step(
    `A 手机 ${path}：视图根 ${rootSel} 存在且宽=${PHONE_W}`,
    rc !== null && Math.abs(rc.w - PHONE_W) <= 1 && rc.l >= -1,
    rc ? `w=${rc.w} l=${rc.l} r=${rc.r}` : 'null',
  )
}

const badRight = geo.filter((g) => !g.rc || g.rc.r > PHONE_W + 1)
step(
  'A 手机：八个视图根右缘均 ≤ 视口',
  badRight.length === 0,
  badRight.map((g) => `${g.path} r=${g.rc ? g.rc.r : 'null'}`).join(' | ') || 'all ok',
)
const badOverflow = geo.filter((g) => g.docW > PHONE_W + 1)
step(
  'A 手机：八个视图无横向溢出（docScrollWidth ≤ 390）',
  badOverflow.length === 0,
  badOverflow.map((g) => `${g.path} docW=${g.docW}`).join(' | ') || 'all ok',
)

// 笔记页在手机档仍走第三栏（回归：原先唯一被支持的那条路径）。
await go('/')
const sList = await shellState()
step('A 手机 /：显示第二栏（列表），第三栏隐藏', sList.mid.startsWith('flex') && sList.main === 'none', `mid=${sList.mid} main=${sList.main}`)

// 底部导航不得遮挡第三栏底部（.app-main 预留在 390 档生效）。
await go('/tags', 2600)
const mtbGeom = await evalJs(`(function(){
  var m = document.querySelector('.mtb'); var main = document.querySelector('.shell-main')
  if (!m || !main) return null
  var mr = m.getBoundingClientRect(); var ar = main.getBoundingClientRect()
  return { mtbTop: Math.round(mr.top), mainBottom: Math.round(ar.bottom), vh: window.innerHeight }
})()`)
step(
  'A 手机：第三栏底边在底栏之上（不被遮挡）',
  mtbGeom !== null && mtbGeom.mainBottom <= mtbGeom.mtbTop + 1,
  JSON.stringify(mtbGeom),
)

// 平板竖屏档（600–840）**仍是双栏**：新加的高特异性规则不能把第二栏吃掉。
await cdp.setViewport(768, 1024)
await sleep(300)
await go('/tags', 2600)
const tablet = await shellState()
step(
  'A 平板 768：双栏并存（第二栏 + 第三栏都可见）',
  tablet.mid.startsWith('flex') && tablet.main.startsWith('flex'),
  `mid=${tablet.mid} main=${tablet.main}`,
)
await cdp.setViewport(PHONE_W, PHONE_H)
await sleep(300)

// ═══ B. 手机底部导航：当前位置 + 回列表 + 抽屉 ═════════════════════════
console.log('\n── B. 手机底栏：当前位置 ──')
await go('/')
const tbList = await tabState()
step('B 手机 /：「列表」高亮且 aria-current=page', tbList.on === '列表' && tbList.current === 1, JSON.stringify(tbList))

await go('/tasks', 2600)
const tbTasks = await tabState()
step('B 手机 /tasks：「任务」高亮', tbTasks.on === '任务' && tbTasks.current === 1, JSON.stringify(tbTasks))

await go('/tags', 2600)
const tbView = await tabState()
step('B 手机 /tags：抽屉目的地不假装高亮（无 mtb-on）', tbView.on === '' && tbView.current === 0, JSON.stringify(tbView))

// 从标签管理点「列表」回列表
await evalJs(`(function(){
  var bs = document.querySelectorAll('.mtb-btn')
  for (var i = 0; i < bs.length; i++) {
    if ((bs[i].getAttribute('aria-label') || '') === '笔记列表') { bs[i].click(); return true }
  }
  return false
})()`)
await sleep(1800)
const backList = await shellState()
const backPath = await pathOf()
step(
  'B 手机：视图页点「列表」→ 回到 / 且第二栏重新占满',
  backPath === '/' && backList.mid.startsWith('flex') && backList.main === 'none',
  `path=${backPath} mid=${backList.mid} main=${backList.main}`,
)

// 抽屉：手机档唯一的导航入口，必须在视图页也能打开
await go('/tags', 2600)
/*
 * 底栏按钮的无障碍名后来补了目的地说明（"菜单" → "菜单（侧边栏）"）——
 * 精确等值匹配就此点空，抽屉永远不开，判据却只报"抽屉打不开"，
 * 看起来像产品坏了。按前缀匹配，名字再补充说明也不受影响。
 */
const menuHit = await evalJs(`(function(){
  var bs = document.querySelectorAll('.mtb-btn')
  for (var i = 0; i < bs.length; i++) {
    if (/^菜单/.test(bs[i].getAttribute('aria-label') || '')) { bs[i].click(); return bs[i].getAttribute('aria-label') }
  }
  return ''
})()`)
await sleep(900)
const drawer = await evalJs(`(function(){
  var sh = document.querySelector('.shell'); var side = document.querySelector('.shell-side')
  if (!side) return null
  var r = side.getBoundingClientRect()
  return { cls: sh ? sh.className : '', left: Math.round(r.left), w: Math.round(r.width),
           mask: !!document.querySelector('.shell-mask, [class*=shell-mask]') }
})()`)
step(
  'B 手机 /tags：底栏「菜单」能打开抽屉（含遮罩）',
  drawer !== null && drawer.cls.indexOf('shell-drawer') >= 0 && drawer.left >= -1 && drawer.mask,
  `btn=${menuHit} ` + JSON.stringify(drawer),
)

// ═══ C. 桌面档：布局与底栏回归 ═════════════════════════════════════════
console.log('\n── C. 桌面 1600px 回归 ──')
await cdp.setViewport(DESK_W, 900)
await sleep(300)
const deskGeo = []
for (const [path, rootSel] of [
  ['/tasks', '.tasks'],
  ['/tags', '.tags'],
  ['/templates', '.tpl'],
  ['/transfer', '.tr'],
]) {
  await go(path, 2600)
  const rc = await rectOf(rootSel)
  deskGeo.push({ path, rc })
}
const deskBad = deskGeo.filter((g) => !g.rc || g.rc.r > DESK_W + 1)
step(
  'C 桌面：抽测四视图右缘 ≤ 1600',
  deskBad.length === 0,
  deskBad.map((g) => `${g.path} r=${g.rc ? g.rc.r : 'null'}`).join(' | ') || 'all ok',
)
const deskMtb = await evalJs(`getComputedStyle(document.querySelector('.mtb')).display`)
step('C 桌面：底部导航隐藏（≥840px）', deskMtb === 'none', String(deskMtb))

// ═══ D. 第一栏语义：视图上点筛选要退出视图 ═════════════════════════════
console.log('\n── D. 第一栏：退出视图 / 高亮真源 ──')
await go('/trash', 2600)
const trashActive = await sideActive()
step('D /trash：侧栏高亮「回收站」（路由推导）', trashActive === '回收站', String(trashActive))

// 刷新（直接导航）后仍高亮 —— 点击态做不到这一点
await go('/trash', 2600)
step('D /trash：刷新后高亮仍在（不是点击态残留）', (await sideActive()) === '回收站')

await clickSide('全部笔记')
await sleep(1800)
const afterAll = await pathOf()
const afterAllShell = await shellState()
const afterAllTitle = await textOf('.list-title')
const trashLeft = await count('.trash')
step(
  'D /trash 点「全部笔记」→ 退出视图（路由回 /）',
  afterAll === '/' && trashLeft === 0,
  `path=${afterAll} .trash=${trashLeft}`,
)
step(
  'D 退出视图后第二栏恢复、第三栏回空态、标题=全部笔记',
  /*
   * ⚠️ 这里**不能**断言 `.shell-main` 为 none：桌面档三栏并存，第三栏恒为
   * flex（首跑就是这样假红了一条）。正确的断言是"第三栏里不再是回收站、
   * 而是空态视图"——`.empty` 是 EmptyView 的根节点。
   */
  afterAllShell.mid.startsWith('flex') &&
    (await count('.empty')) > 0 &&
    afterAllTitle === '全部笔记',
  `mid=${afterAllShell.mid} empty=${await count('.empty')} title=${afterAllTitle}`,
)
step('D 高亮落在「全部笔记」', (await sideActive()) === '全部笔记', String(await sideActive()))

await go('/tags', 2600)
await clickSide('收藏')
await sleep(1800)
step(
  'D /tags 点「收藏」→ 同样退出视图且标题=收藏',
  (await pathOf()) === '/' && (await textOf('.list-title')) === '收藏',
  `path=${await pathOf()} title=${await textOf('.list-title')}`,
)

// 视图项高亮仍由路由推导（不被上一轮的筛选态高亮顶掉）
await clickSide('任务')
await sleep(2200)
step(
  'D 点「任务」→ 高亮「任务」，收藏不再高亮',
  (await pathOf()) === '/tasks' && (await sideActive()) === '任务',
  `path=${await pathOf()} active=${await sideActive()}`,
)

// ═══ E. 每日笔记：幂等 + 有位置高亮 + 提示可发现 ═════════════════════════
console.log('\n── E. 每日笔记 ──')
await go('/', 2400)
const todayTip = await evalJs(`(function(){
  var els = document.querySelectorAll('.side-item')
  for (var i = 0; i < els.length; i++) {
    var sp = els[i].querySelector('.side-text')
    if (sp && sp.textContent.trim() === '每日笔记') return els[i].getAttribute('title') || ''
  }
  return ''
})()`)
step(
  'E 每日笔记的 title 说明"首次点击自动创建"',
  typeof todayTip === 'string' && todayTip.indexOf('自动创建') >= 0,
  String(todayTip),
)

await clickSide('每日笔记')
await sleep(2600)
const p1 = await pathOf()
step('E 点每日笔记 → 落到 /note/<uid>', /^\/note\/[A-Za-z0-9_-]+/.test(p1 ?? ''), String(p1))
const uid1 = (p1 ?? '').split('?')[0].split('/').pop()
/*
 * 【第三十七轮 · 口径反转】原断言是"打开后侧栏无持久高亮（它是动作，不是位置）"。
 *
 * 反转理由：每日笔记**现在有列表上下文** —— 点它之后第二栏显示的是"每日笔记"
 * 这一批（每天一条，当前那篇在列表里高亮），侧栏该项就是"我在哪"的答案。
 * 行业对照（Craft 的 Daily Notes 侧栏项）会亮；不亮则六个导航项没有一项能
 * 回答当前位置，正是用户报的"点了之后不知道自己在哪"。
 *
 * 断言同时钉住"位置"的两半：侧栏亮 + 第二栏标题是「每日笔记」。
 */
step(
  'E 每日笔记打开后侧栏高亮「每日笔记」（它是位置，不再只是动作）',
  (await sideActive()) === '每日笔记',
  String(await sideActive()),
)
const listTitleAfterToday = await evalJs(`(function(){
  var e = document.querySelector('.list-title') || document.querySelector('.list-head') || document.querySelector('.list-bar h1') || document.querySelector('.list-bar h2')
  return e ? e.textContent.trim() : ''
})()`)
step(
  'E 第二栏随之切到「每日笔记」列表（不再停在原来的全部笔记）',
  listTitleAfterToday === '每日笔记',
  String(listTitleAfterToday),
)

await go('/', 2400)
await clickSide('每日笔记')
await sleep(2600)
const p2 = await pathOf()
const uid2 = (p2 ?? '').split('?')[0].split('/').pop()
step('E 再点一次 → 仍是同一篇（幂等，不重复创建）', uid1 === uid2 && !!uid2, `${uid1} vs ${uid2}`)

const todayEditable = await count('.cm-content')
step('E 每日笔记空页直接进编辑态（有编辑器）', todayEditable > 0, `cm=${todayEditable}`)

/*
 * 【第三十八轮】每日笔记列表的两条新口径：
 *   ① 按**日期**倒序（身份即日期；补写旧日记不许跳到最前）；
 *   ② 「⋯」菜单里**没有排序方式**（只有一种正确顺序，给改不动的控件等于撒谎）。
 *
 * 造三篇不同日期的日记再点「每日笔记」：不造数据的话，库里可能只有今天一篇，
 * "倒序"永远成立，断言就是空的。日期取**过去**的固定值，与"今天"共同构成
 * 一个可检验的序列（今天那篇由入口自动创建，排在最前）。
 */
for (const d of ['2026-05-04', '2026-05-09', '2026-05-14']) {
  const mk = await api('POST', `/api/daily-notes/${d}`)
  if (mk.status !== 200 && mk.status !== 201) {
    console.log(`  造每日笔记 ${d} 失败: ${mk.status}`)
  }
}
await go('/', 2400)
await clickSide('每日笔记')
await sleep(2600)
const dailyDates = await evalJs(`(function(){
  var cards = document.querySelectorAll('.list-body .card, .list-body .lv-row')
  var out = []
  for (var i = 0; i < cards.length; i++) {
    var t = cards[i].querySelector('.card-title, .lv-title')
    var s = t ? (t.textContent || '').trim() : ''
    if (/^\\d{4}-\\d{2}-\\d{2}$/.test(s)) out.push(s)
  }
  return out
})()`)
const nonIncreasing = dailyDates.every((v, i) => i === 0 || dailyDates[i - 1] >= v)
step(
  'E 每日笔记列表按日期倒序（补写旧日记不跳最前）',
  nonIncreasing && dailyDates.length >= 4,
  JSON.stringify(dailyDates),
)
// ⋯ 菜单里不应出现「排序方式」
{
  const pos = await centerOf('.list-menu-btn')
  if (pos) {
    await mouseClick(pos.x, pos.y)
    await sleep(400)
    const hasSort = await evalJs(`(function(){
      var items = document.querySelectorAll('.list-menu-item')
      for (var i = 0; i < items.length; i++) {
        if ((items[i].textContent || '').trim() === '排序方式') return true
      }
      return false
    })()`)
    step('E 每日笔记下「⋯」不显示排序方式（顺序唯一，不给改不动的控件）', hasSort === false, String(hasSort))
    await mouseClick(800, 500)
    await sleep(200)
  }
}

// ── 清场：只删本轮新建的测试数据 ──────────────────────────────────────
{
  const after = await api('GET', '/api/notes?limit=200')
  const fresh = (after.json?.data ?? []).filter((r) => !beforeUids.has(r.uid))
  const junk = fresh.filter(
    (r) =>
      (typeof r.title === 'string' && r.title.startsWith('[')) ||
      // 本轮点"每日笔记"时由服务端建的空日记（正文为空、标题是日期）
      ((r.content ?? '') === '' && /^\d{4}-\d{2}-\d{2}$/.test(r.title ?? '')),
  )
  console.log(`  清场：本轮新建 ${fresh.length} 篇，删除其中测试数据 ${junk.length} 篇`)
  for (const r of junk) {
    await api('PUT', `/api/notes/${r.uid}/trash`)
    await api('DELETE', `/api/notes/${r.uid}/permanent`)
  }
}

await cdp.close()
const passed = results.filter((r) => r.ok).length
console.log(`\n合计：${passed}/${results.length} 通过`)
process.exit(passed === results.length ? 0 : 1)
