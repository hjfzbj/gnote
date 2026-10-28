// 第二十四轮 · 用户实测的 4 个问题的正式判据（acc-ui18）。
//
// 四个问题一条主线：**都是"写了但没接上"**——
//   #1/#2 打开笔记时"灌正文"被当成了用户改动 → 自动保存 → 并发双发撞 409 →
//         草稿清不掉 → 每次进入都问"是否恢复草稿"，且此后任何笔记都提示未保存；
//         换篇/关闭标签时 doSave 拿路由上的**新 uid** 当目标，把旧正文写到邻居身上。
//   #3   标签条缺右键菜单（关闭右侧/左侧/其它/全部），批量关闭只能逐条点 ×。
//   #4   每日笔记：空页进预览（看不到东西）、标题为空（列表里认不出是哪篇）。
//
// 判据全集：
//   A. 模板式新建（有正文 + ?mode=edit）：打开即"已保存"、打开不发 PUT、
//      键入后只发 1 次 PUT 且 200、关闭标签无额外 PUT/409、邻居版本不动、
//      再进入无草稿提示、后续新建不再"未保存"
//   B. 直接新建（空正文）：同 A 的关键几步（用户 #2 的原话路径）
//   C. 草稿裁决只问一次：注入陈旧草稿 → 问一次 → 丢弃 → 再进不再问
//   D. 标签右键菜单：6 项、关闭右侧/左侧/全部、单条时只留两项、固定切换
//   E. 每日笔记：同日幂等、标题=日期、正文空→编辑态、有内容→预览态、
//      打开的是"今天"那篇（不是昨天）
//   F. 每日笔记「昨天 / 明天」：导航按钮只在每日笔记上出现、点到前一天那篇
//
// 运行（需 18080 已在服且二进制内嵌本轮 dist）：
//   node scripts/ui/acc-ui18.mjs [--url=...] [--pw=...]
import { readFileSync } from 'node:fs'
import { launch, sleep, arg } from './cdp.mjs'

const BASE = arg('url', 'http://127.0.0.1:18080')
const PW = arg('pw', 'ui-pass-1234')

const results = []
let skipped = 0
function step(name, ok, detail = '') {
  results.push({ name, ok })
  console.log(`${ok ? 'PASS' : 'FAIL'}  ${name}${detail ? '  [' + detail + ']' : ''}`)
}
function skip(name, why) {
  skipped += 1
  console.log(`SKIP  ${name}  [${why}]`)
}

// ── 登录 + 造数据 ───────────────────────────────────────────────────────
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
const mk = async (title, content) => {
  const r = await api('POST', '/api/notes', { title, content })
  return r.json?.data?.uid ?? r.json?.uid ?? null
}
const getNote = async (uid) => (await api('GET', '/api/notes/' + uid)).json?.data ?? null

// 清场：只删 `[` 前缀的测试数据（与 acc-ui17 同口径，不碰非测试数据）。
const listed = await api('GET', '/api/notes?limit=200')
const rows = listed.json?.data ?? []
const mine = rows.filter((r) => typeof r.title === 'string' && r.title.startsWith('['))
console.log(`  清场：共 ${rows.length} 篇，其中测试数据 ${mine.length} 篇`)
for (const r of mine) {
  await api('PUT', `/api/notes/${r.uid}/trash`)
  await api('DELETE', `/api/notes/${r.uid}/permanent`)
}

// ── 网络事件收集（谁被 PUT、返回什么）────────────────────────────────────
let NET = []
const reqs = new Map()
const onEvent = (m) => {
  if (m.method === 'Network.requestWillBeSent') {
    const p = m.params
    if (/\/api\//.test(p.request.url)) {
      reqs.set(p.requestId, p.request.method + ' ' + p.request.url.replace(BASE, ''))
    }
  } else if (m.method === 'Network.responseReceived') {
    const p = m.params
    const key = reqs.get(p.requestId)
    if (key && /\/api\//.test(p.response.url)) NET.push(p.response.status + ' ' + key)
  } else if (m.method === 'Network.loadingFailed') {
    const key = reqs.get(m.params.requestId)
    if (key) NET.push('FAILED ' + key)
  }
}
/** 某篇笔记的 PUT 记录（status + path）。 */
const putsOf = (uid) => NET.filter((n) => n.indexOf('PUT ') >= 0 && n.indexOf('/api/notes/' + uid) >= 0)
/** 自某一标记之后新增的某篇笔记 PUT 记录（NET 是累积的，跨阶段比较必须切片）。 */
const putsSince = (mark, uid) =>
  NET.slice(mark).filter((n) => n.indexOf('PUT ') >= 0 && n.indexOf('/api/notes/' + uid) >= 0)
/** 自某一标记之后新增的 409（冲突）记录。 */
const conflictsSince = (mark) => NET.slice(mark).filter((n) => n.startsWith('409 '))

const cdp = await launch({ url: BASE, cookie: COOKIE, port: 9540, width: 1600, height: 900, onEvent })
await cdp.setViewport(1600, 900)
const evalJs = (s) => cdp.evalJs(s)
const go = async (path, wait = 2400) => {
  NET = []
  await cdp.send('Page.navigate', { url: BASE + path })
  await sleep(wait)
}
const pathOf = () => evalJs('location.pathname')
const stText = () =>
  evalJs(`(function(){ var e = document.querySelector('.st'); return e ? (e.textContent||'').trim() : null })()`)
const draftBar = () => evalJs(`!!document.querySelector('.draft-bar')`)
const draftKeys = () =>
  evalJs(`(function(){
    var out = [];
    for (var i = 0; i < localStorage.length; i++) {
      var k = localStorage.key(i);
      if (k && k.indexOf('draft:') === 0) out.push(k);
    }
    return out;
  })()`)
/** 清空标签条（ localStorage 的 ui:tabs ），使后续打开的次序确定。 */
const resetTabs = async () => {
  await evalJs(`localStorage.removeItem('ui:tabs')`)
  await go('/', 1000)
}
/**
 * 真实鼠标事件点击（合成 click 在新插入节点上可能不派发）。
 *
 * 三种定位方式（按优先级）：
 *   byAriaPrefix —— aria-label 以此开头（日历日格、翻月按钮这类只有图标的）；
 *   byText       —— textContent 包含此串（侧边栏「每日笔记」）；
 *   sel          —— 选择器本身。
 */
async function mouseClick(sel, byText, byAriaPrefix) {
  const box = await evalJs(`(function(){
    var e = null;
    if (${JSON.stringify(byAriaPrefix ?? null)} !== null) {
      var els = Array.from(document.querySelectorAll(${JSON.stringify(sel)}));
      e = els.filter(function(x){ return (x.getAttribute('aria-label') || '').indexOf(${JSON.stringify(byAriaPrefix)}) === 0 })[0] || null;
    } else if (${JSON.stringify(byText ?? null)} !== null) {
      var els2 = Array.from(document.querySelectorAll(${JSON.stringify(sel)}));
      e = els2.filter(function(x){ return (x.textContent||'').trim().indexOf(${JSON.stringify(byText)}) >= 0 })[0] || null;
    } else {
      e = document.querySelector(${JSON.stringify(sel)});
    }
    if (!e) return null;
    var r = e.getBoundingClientRect();
    if (r.width === 0 && r.height === 0) return null;
    return { x: Math.round(r.left + r.width / 2), y: Math.round(r.top + r.height / 2) };
  })()`)
  if (!box) return false
  for (const type of ['mousePressed', 'mouseReleased']) {
    await cdp.send('Input.dispatchMouseEvent', { type, x: box.x, y: box.y, button: 'left', clickCount: 1 })
  }
  return true
}
/** 右键：派发合成 contextmenu（与 acc-m35-b / acc-ui16 同口径）。 */
async function rightClick(sel, byText) {
  return evalJs(`(function(){
    var e = null;
    if (${JSON.stringify(byText ?? null)} !== null) {
      var els = Array.from(document.querySelectorAll(${JSON.stringify(sel)}));
      e = els.filter(function(x){ return (x.textContent||'').trim().indexOf(${JSON.stringify(byText)}) >= 0 })[0] || null;
    } else {
      e = document.querySelector(${JSON.stringify(sel)});
    }
    if (!e) return false;
    var r = e.getBoundingClientRect();
    e.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true,
      clientX: Math.round(r.left + r.width / 2), clientY: Math.round(r.top + r.height / 2) }));
    return true;
  })()`)
}
const menuItems = () =>
  evalJs(`(function(){
    var items = Array.from(document.querySelectorAll('.ctx .ctx-item'));
    return items.map(function(b){ return (b.textContent||'').trim(); });
  })()`)
const tabTexts = () =>
  evalJs(`(function(){
    return Array.from(document.querySelectorAll('.tb-text')).map(function(e){ return (e.textContent||'').trim(); });
  })()`)
/** 在编辑区末尾键入（点进去再逐字插入）。 */
async function typeAtEnd(chars) {
  const box = await evalJs(`(function(){
    var e = document.querySelector('.cm-content');
    if (!e) return null;
    var r = e.getBoundingClientRect();
    return { x: Math.round(r.left + 40), y: Math.round(r.top + r.height - 12) };
  })()`)
  if (!box) return false
  for (const type of ['mousePressed', 'mouseReleased']) {
    await cdp.send('Input.dispatchMouseEvent', { type, x: box.x, y: box.y, button: 'left', clickCount: 1 })
  }
  await sleep(300)
  for (const ch of chars) {
    await cdp.send('Input.insertText', { text: ch })
    await sleep(110)
  }
  return true
}

// ════════════════════════════════════════════════════════════════════════
// A. 模板式新建：有正文 + ?mode=edit（用户 #1 的原话路径）
// ════════════════════════════════════════════════════════════════════════
const uidN = await mk('[UI24] 邻居', '# 邻居\n\n左边这篇不该被改动。\n')
const uidT = await mk('[UI24] 模板体', '# 日志\n\n日期：2026-10-21\n')
const vN0 = (await getNote(uidN))?.version ?? -1
console.log('  N=' + uidN + ' T=' + uidT)

await resetTabs()
await go('/note/' + uidN, 2200)
await go('/note/' + uidT + '?mode=edit', 2600)
NET = [] // 只统计"打开之后"的请求

// A1 打开即已保存（用户 #1："底部没有提示未保存，已保存"）
await sleep(900)
const stOpen = await stText()
step('模板式打开后状态栏显示"已保存"（#1）', stOpen === '已保存', `st="${stOpen}"`)

// A2 打开本身不发保存请求（灌正文不是用户改动）
await sleep(1200)
const putsOpen = putsOf(uidT)
step('打开笔记不产生任何 PUT（#1 根因：灌正文不当成改动）', putsOpen.length === 0, putsOpen.join(' | '))

// A3 键入 → 恰好一次 PUT 且 200 → 已保存
const typed = await typeAtEnd(['今', '天', '写', '了', '一', '点'])
await sleep(2800)
const markTyped = NET.length // 之后的比较只切片（NET 累积，不清空）
const putsTyped = putsOf(uidT)
step('键入后对本篇恰好 1 次 PUT 且全部 200（#1）', putsTyped.length === 1 && putsTyped.every((p) => p.startsWith('200')), putsTyped.join(' | '))
const stTyped = await stText()
step('键入落库后状态栏显示"已保存"（#1）', stTyped === '已保存', `st="${stTyped}"`)

// A4 关闭当前标签：无额外 PUT、无 409、正文切到邻居
await evalJs(`(function(){
  var items = document.querySelectorAll('.tb-item');
  var cur = null;
  for (var i = 0; i < items.length; i++) { if (items[i].classList.contains('is-on')) cur = items[i]; }
  var x = cur ? cur.querySelector('.tb-x') : null;
  if (x) x.click();
})()`)
await sleep(2200)
const afterClose = await pathOf()
const putsClose = putsSince(markTyped, uidT)
step('关闭当前标签 → 正文切到左邻（#1）', afterClose === '/note/' + uidN, afterClose)
step('关闭标签不产生额外 PUT（#1：不得把旧正文再存一次）', putsClose.length === 0, putsClose.join(' | '))
step('全程无 409 冲突（#1：草稿死循环的入口）', conflictsSince(0).length === 0, conflictsSince(0).join(' | '))

// A5 服务端真相：本篇正文没被清空、邻居没被误存
const tNow = await getNote(uidT)
const nNow = await getNote(uidN)
step(
  '关闭标签后本篇正文=键入后的内容（没被清空，#1）',
  typeof tNow?.content === 'string' && tNow.content.includes('今天写了一点') && tNow.content.includes('日期：2026-10-21'),
  JSON.stringify(tNow?.content ?? null),
)
step('邻居笔记版本未变（没被误存，#1）', nNow?.version === vN0, `v=${nNow?.version} v0=${vN0}`)

// A6 再进入：无草稿提示、无草稿残留、不发请求
await go('/note/' + uidT, 2600)
await sleep(600)
const bar = await draftBar()
const keys = await draftKeys()
const putsRe = putsOf(uidT)
step('再次进入不弹"是否恢复草稿"（#1 恶性循环）', bar === false, `bar=${bar}`)
step('localStorage 无草稿残留（#1）', keys.filter((k) => k.includes(uidT)).length === 0, keys.join(' | '))
step('再次进入不发 PUT（#1）', putsRe.length === 0, putsRe.join(' | '))

// A7 后续新建其它笔记不再一直"未保存"
const uidM = await mk('[UI24] 后续篇', '# 后续\n')
await go('/note/' + uidM + '?mode=edit', 2600)
await sleep(900)
const stM = await stText()
const keysM = await draftKeys()
step(
  '后续新建的笔记打开后不是"未保存"（#1：一直提示未保存）',
  stM !== null && stM.indexOf('未保存') < 0,
  `st="${stM}"`,
)
step('后续新建的笔记也没有草稿残留（#1）', keysM.filter((k) => k.includes(uidM)).length === 0, keysM.join(' | '))

// ════════════════════════════════════════════════════════════════════════
// B. 直接新建（空正文）—— 用户 #2 的原话路径
// ════════════════════════════════════════════════════════════════════════
const uidE = await mk('[UI24] 空体', '')
await resetTabs()
await go('/note/' + uidE + '?mode=edit', 2600)
NET = []
await sleep(900)
const stEOpen = await stText()
step('空笔记打开后状态栏显示"已保存"（#2）', stEOpen === '已保存', `st="${stEOpen}"`)
await typeAtEnd(['第', '一', '次', '写', '入'])
await sleep(2800)
const markE = NET.length
const putsE = putsOf(uidE)
step('空笔记键入后恰好 1 次 PUT 且 200（#2）', putsE.length === 1 && putsE.every((p) => p.startsWith('200')), putsE.join(' | '))
await evalJs(`(function(){
  var items = document.querySelectorAll('.tb-item');
  var cur = null;
  for (var i = 0; i < items.length; i++) { if (items[i].classList.contains('is-on')) cur = items[i]; }
  var x = cur ? cur.querySelector('.tb-x') : null;
  if (x) x.click();
})()`)
await sleep(2200)
const putsEClose = putsSince(markE, uidE)
step('关闭标签无额外 PUT（#2）', putsEClose.length === 0, putsEClose.join(' | '))
step('全程无 409（#2）', conflictsSince(0).length === 0, conflictsSince(0).join(' | '))
await go('/note/' + uidE, 2600)
await sleep(600)
step('再次进入不弹草稿提示（#2 恶性循环）', (await draftBar()) === false)
const eNow = await getNote(uidE)
step('空笔记的键入内容已落库（#2）', typeof eNow?.content === 'string' && eNow.content.includes('第一次写入'), JSON.stringify(eNow?.content ?? null))

// ════════════════════════════════════════════════════════════════════════
// C. 草稿裁决只问一次（#1："不管是丢弃草稿，还是保留草稿，后续始终循环提示"）
// ════════════════════════════════════════════════════════════════════════
const uidW = await mk('[UI24] 草稿篇', '# 草稿\n\n服务端正文。\n')
const wVer = (await getNote(uidW))?.version ?? 1
// 注入一份"陈旧草稿"：内容与服务端不同 → 进入时应问一次。
await go('/note/' + uidW, 2400)
await evalJs(`(function(){
  var cid = sessionStorage.getItem('gnote:clientId') || '';
  var rec = { uid: ${JSON.stringify(uidW)}, title: '[UI24] 草稿篇', content: '草稿里的另一份内容。',
              baseVersion: ${wVer}, updatedAt: Date.now(), clientId: cid };
  localStorage.setItem('draft:' + cid + ':' + ${JSON.stringify(uidW)}, JSON.stringify(rec));
  return true;
})()`)
await go('/note/' + uidW, 2600)
await sleep(600)
const barW1 = await draftBar()
step('有陈旧草稿时进入会问一次（前提）', barW1 === true, `bar=${barW1}`)
if (barW1) {
  await mouseClick('.draft-bar .dbtn', '丢弃草稿')
  await sleep(800)
  step('点"丢弃草稿"后提示条消失', (await draftBar()) === false)
  step('丢弃后草稿键被清掉（含其它标签页写的）', (await draftKeys()).filter((k) => k.includes(uidW)).length === 0)
}
await go('/note/' + uidN, 1600)
await go('/note/' + uidW, 2400)
await sleep(600)
step('裁决过一次后再进入不再问（#1 死循环）', (await draftBar()) === false)

// ════════════════════════════════════════════════════════════════════════
// D. 标签右键菜单（#3）
// ════════════════════════════════════════════════════════════════════════
const uidA = await mk('[UI24] A', '# A\n')
const uidB = await mk('[UI24] B', '# B\n')
const uidC = await mk('[UI24] C', '# C\n')
const openThree = async () => {
  await resetTabs()
  await go('/note/' + uidA, 2000)
  await go('/note/' + uidB, 2000)
  await go('/note/' + uidC, 2000)
}

await openThree()
// 【第四十五轮】标签条上**不许**再有常驻的「关闭其它」按钮。
//
// 它原来挂在标签条最右（`margin-left: auto`）。删掉的理由是三条实测：行业里
// 没有这个形态（Chrome / VS Code / Obsidian 都在右键菜单）、它在
// `overflow-x: auto` 的容器里标签越多越点不到、紧邻当前标签的 × 误触代价大。
// 这条是**反向断言**（3 个标签时也不许出现），防止下轮"顺手加回来"。
const othersBtn = await evalJs("document.querySelectorAll('.tb-others').length")
step('标签条没有常驻「关闭其它」（3 个标签时也不出现）', othersBtn === 0, `count=${othersBtn}`)
await rightClick('.tb-item', '[UI24] B')
await sleep(500)
const items6 = await menuItems()
step(
  '右键标签给出完整菜单（#3）',
  JSON.stringify(items6) === JSON.stringify(['关闭', '关闭其它', '关闭右侧标签', '关闭左侧标签', '全部关闭', '固定标签']),
  items6.join('/'),
)
await mouseClick('.ctx .ctx-item', '关闭右侧标签')
await sleep(1600)
const textsAfterRight = await tabTexts()
step(
  '关闭右侧标签 → 右侧的被关掉、当前落到被右键那条（#3）',
  (await pathOf()) === '/note/' + uidB && textsAfterRight.length === 2 && textsAfterRight.indexOf('[UI24] C') < 0,
  `${await pathOf()} [${textsAfterRight.join(',')}]`,
)

await openThree()
await rightClick('.tb-item', '[UI24] B')
await sleep(400)
await mouseClick('.ctx .ctx-item', '关闭左侧标签')
await sleep(1600)
const textsAfterLeft = await tabTexts()
step(
  '关闭左侧标签 → 左侧的被关掉、当前不动（#3）',
  (await pathOf()) === '/note/' + uidC && textsAfterLeft.length === 2 && textsAfterLeft.indexOf('[UI24] A') < 0,
  `${await pathOf()} [${textsAfterLeft.join(',')}]`,
)

await openThree()
await rightClick('.tb-item', '[UI24] B')
await sleep(400)
await mouseClick('.ctx .ctx-item', '全部关闭')
await sleep(1600)
step(
  '全部关闭 → 回空态且标签条消失（#3）',
  (await pathOf()) === '/' && (await evalJs(`!document.querySelector('.tb')`)) === true,
  await pathOf(),
)

await resetTabs()
await go('/note/' + uidA, 2000)
await rightClick('.tb-item', '[UI24] A')
await sleep(400)
const itemsSingle = await menuItems()
step(
  '只有一条标签时右键只给"关闭 / 固定标签"（#3：不给出点了没反应的入口）',
  JSON.stringify(itemsSingle) === JSON.stringify(['关闭', '固定标签']),
  itemsSingle.join('/'),
)
await mouseClick('.ctx .ctx-item', '固定标签')
await sleep(600)
const pinState = await evalJs(`(function(){
  var items = document.querySelectorAll('.tb-item');
  var it = items[0];
  var pin = it ? it.querySelector('.tb-pin') : null;
  var x = it ? it.querySelector('.tb-x') : null;
  return { pinned: pin ? pin.getAttribute('aria-pressed') : null, hasX: !!x };
})()`)
step(
  '固定后 × 消失、aria-pressed=true（#3）',
  pinState.pinned === 'true' && pinState.hasX === false,
  JSON.stringify(pinState),
)

// ════════════════════════════════════════════════════════════════════════
// E. 每日笔记（#4）
// ════════════════════════════════════════════════════════════════════════
// 日期辅助：判据跑在与服务端同一时区（默认 Asia/Shanghai）的机器上，本地日期
// 即用户时区的"今天"。UTC 运算避免跨月/夏令时边界把日期算歪。
const dayStr = (dt = new Date()) =>
  `${dt.getFullYear()}-${String(dt.getMonth() + 1).padStart(2, '0')}-${String(dt.getDate()).padStart(2, '0')}`
const shiftDay = (s, n) => {
  const [yy, mm, dd] = s.split('-').map(Number)
  const t = new Date(Date.UTC(yy, mm - 1, dd + n))
  return `${t.getUTCFullYear()}-${String(t.getUTCMonth() + 1).padStart(2, '0')}-${String(t.getUTCDate()).padStart(2, '0')}`
}
const rT1 = await api('POST', '/api/daily-notes/today')
const rT2 = await api('POST', '/api/daily-notes/today')
const today = rT1.json?.data ?? null
step('每日笔记同日幂等（连点不建第二篇，#4）', !!today?.uid && today.uid === (rT2.json?.data?.uid ?? null), `uid=${today?.uid}`)
/*
 * "新建契约"（标题=日期 / 正文为空 / daily_notes.date 一致）必须落在一条
 * **真正新建**的笔记上。库里的"今天"可能早就存在（旧二进制或历轮判据留下的：
 * 标题为空、还有正文），幂等语义保证 POST 原样返回那一篇 —— 拿它验"新建"
 * 就是假绿（第一轮 4 条 FAIL 全出于此）。故：本次返回 201（新建）就直接用；
 * 返回 200（已存在）就改用一个必然没建过的日期（明天）来验新建契约，
 * "今天"本身只留给幂等与按钮跳转两条判据。不动旧数据。
 */
const fresh =
  rT1.status === 201 ? today : (await api('POST', '/api/daily-notes/' + shiftDay(dayStr(), 1))).json?.data ?? null
console.log(`  每日笔记：uid=${today?.uid} 本次新建=${rT1.status === 201}；新建契约样本 uid=${fresh?.uid}`)
step(
  '新建每日笔记的标题=日期（#4：列表里认得出是哪篇）',
  typeof fresh?.title === 'string' && /^\d{4}-\d{2}-\d{2}$/.test(fresh.title),
  `title="${fresh?.title}"`,
)
step('新建每日笔记正文为空（#4：不预填内容）', fresh?.content === '', JSON.stringify(fresh?.content ?? null))
// 标题与日期一致要有映射佐证：范围查询里这一天的 date 就是标题。
const range = await api('GET', `/api/daily-notes?from=${fresh?.title}&to=${fresh?.title}`)
const rangeRows = range.json?.data ?? []
step(
  '标题与 daily_notes 的 date 一致（#4）',
  Array.isArray(rangeRows) && rangeRows.some((x) => x.date === fresh?.title && x.uid === fresh?.uid),
  JSON.stringify(rangeRows.map((x) => x.date)),
)
// 跨天：相对**本机今天**（= 后端 todayDate 的口径：同一时区、同一时刻）往前
// 一天，必须是另一篇（不是同一篇换日期）。
//
// 不能用 fresh.title 减一天：fresh 是"明天"那篇（今天已存在时的替补样本），
// 从它减一天得到的是"今天"自己 —— 第一轮 42/43 那条 FAIL 正出于此：判据拿
// "今天"的 uid 去比「前一天」按钮的落点，而按钮翻的是 10-21 → 10-20。
const prev = shiftDay(dayStr(), -1)
const next = shiftDay(dayStr(), 1)
const rPrev = await api('POST', '/api/daily-notes/' + prev)
const uidPrev = rPrev.json?.data?.uid ?? null
const rNext = await api('POST', '/api/daily-notes/' + next)
const uidNext = rNext.json?.data?.uid ?? null
step('前一天端点可建出另一篇（#4：跨天不是同一篇）', !!uidPrev && uidPrev !== today?.uid, `d=${prev} uid=${uidPrev}`)
step('后一天端点可建出另一篇（#4：跨天不是同一篇）', !!uidNext && uidNext !== today?.uid, `d=${next} uid=${uidNext}`)

// UI：点侧边栏「每日笔记」→ 落到今天那篇；空页进编辑态、有内容进预览态。
await resetTabs()
await go('/', 1800)
const clickedToday = await mouseClick('.side-item', '每日笔记')
await sleep(2000)
const pToday = await pathOf()
const qToday = await evalJs('location.search')
const hasEditor = await evalJs(`!!document.querySelector('.cm-content')`)
if (!clickedToday) {
  skip('每日笔记 UI', '没找到侧边栏「每日笔记」入口')
} else {
  step('点每日笔记 → 落到今天那篇（#4：不是昨天/别的日子）', pToday === '/note/' + today.uid, pToday)
  if ((today.content ?? '').trim() === '') {
    step(
      '空正文的每日笔记直接进编辑态（#4：空页给光标）',
      // 【第二十五轮回归修正】钉**渲染态**（cm-content 在 = 编辑态给到光标），
      // 不再钉 URL 含 mode=edit：`?mode=edit` 是一次性意图，编辑器挂载即
      // 消费掉（consumeEditIntent 的"消费后即清"设计）—— URL 干净正是该
      // 设计的预期结果，不是失效。第一轮把 URL 残留当判据，与设计冲突。
      hasEditor === true && qToday.indexOf('mode=edit') < 0,
      `cm=${hasEditor} q="${qToday}"`,
    )
  } else {
    step(
      '有正文的每日笔记进预览态（#4：不是空页就不抢光标）',
      hasEditor === false && qToday.indexOf('mode=edit') < 0,
      `cm=${hasEditor} q="${qToday}"`,
    )
    // 空页路径不能因为"今天恰好有内容"就跳过：改走**日历点明天**（同一个
    // dailyNoteTarget 行业口径的真实入口，且明天那篇刚建、一定是空的）。
    await go('/calendar', 1800)
    await sleep(400)
    const tomorrow = shiftDay(dayStr(), 1)
    let clickedCell = await mouseClick('.cal-cell', null, tomorrow)
    if (!clickedCell) {
      // 明天在邻月：翻到下个月再找（月视图会渲染少量邻月填充格，但不保证）。
      await mouseClick('.cal-nav', null, '下个月')
      await sleep(700)
      clickedCell = await mouseClick('.cal-cell', null, tomorrow)
    }
    await sleep(2200)
    if (!clickedCell) {
      skip('空页进编辑态（日历入口）', '日历里没找到明天的格子（可能在邻月）')
    } else {
      const pCal = await pathOf()
      const hasEditor2 = await evalJs(`!!document.querySelector('.cm-content')`)
      step(
        '日历点空页日期 → 进编辑态（#4：空页给光标）',
        pCal === '/note/' + fresh.uid && hasEditor2 === true,
        `${pCal} cm=${hasEditor2}`,
      )
    }
  }
}

// UI：有内容 → 预览态；且从别的日期点回来仍落在今天。
// 上面已按"今天有没有内容"分叉验过预览/编辑，这里只补"切换走再回来"的落点。
//
// 【第二十五轮回归修正】先给 today **写入正文**（乐观锁带 version）：这条
// 验的是"有内容 → 预览态"，而今天在新库里是刚建的空篇 —— 数据前提不成立
// 时，它验到的是空篇分支，期望永远对不上（与第一轮"拿空篇验有内容"同根因）。
{
  const cur = (await api('GET', `/api/notes/${today.uid}`)).json?.data
  await api('PUT', `/api/notes/${today.uid}`, {
    content: '第二十四轮回归：有内容的每日笔记',
    version: cur?.version ?? 1,
  })
}
await go('/note/' + (fresh?.uid ?? ''), 2000)
const clickedToday2 = await mouseClick('.side-item', '每日笔记')
await sleep(2000)
const pToday2 = await pathOf()
const hasEditor2 = await evalJs(`!!document.querySelector('.cm-content')`)
const q2 = await evalJs('location.search')
if (!clickedToday2) {
  skip('每日笔记 UI（有内容）', '没找到侧边栏「每日笔记」入口')
} else {
  step('有内容后点每日笔记仍落到今天那篇（#4：同日幂等）', pToday2 === '/note/' + today.uid, pToday2)
  step('有内容的每日笔记进预览态（#4：第一诉求是看）', hasEditor2 === false && q2.indexOf('mode=edit') < 0, `cm=${hasEditor2} q="${q2}"`)
}

/*
 * 【第二十五轮新增】**同篇重复打开**：已在预览态打开每日笔记、且正文为空时，
 * 再点侧栏「每日笔记」→ 应切到编辑态（uid 没变，只有 query 多出 mode=edit）。
 *
 * 这是本轮修的真缺陷：编辑器被 KeepAlive 缓存后，`watch([uid, line])` 对
 * "同篇 + query 变化"整体早退，"空页给光标"的意图被吞 —— 模式不切、URL 还
 * 残留 mode=edit，用户要手动刷新才生效。修复：watch 源加 route.query.mode，
 * 同篇也走意图消费。
 */
{
  const cur = (await api('GET', `/api/notes/${today.uid}`)).json?.data
  await api('PUT', `/api/notes/${today.uid}`, { content: '', version: cur?.version ?? 1 })
  await go('/note/' + today.uid, 2200)
  await mouseClick('.side-item', '每日笔记')
  await sleep(2200)
  const pRep = await pathOf()
  const cmRep = await evalJs(`!!document.querySelector('.cm-content')`)
  const qRep = await evalJs('location.search')
  step(
    '同篇再点每日笔记（空正文）→ 切编辑态且 URL 不残留 mode=edit',
    pRep === '/note/' + today.uid && cmRep === true && qRep.indexOf('mode=edit') < 0,
    `${pRep} cm=${cmRep} q="${qRep}"`,
  )
}

// ══ F. 每日笔记的「昨天 / 明天」（5.15.4 第 3 条，本轮补齐的既有缺口）═════
await resetTabs()
await go('/note/' + today.uid, 2400)
const navBtns = await evalJs(`(function(){
  var nav = document.querySelector('.daily-nav');
  if (!nav) return null;
  return Array.from(nav.querySelectorAll('button')).map(function(b){ return b.getAttribute('aria-label') || ''; });
})()`)
step(
  '每日笔记标题栏出现「昨天 / 明天」两个按钮（5.15.4 第 3 条）',
  Array.isArray(navBtns) && navBtns.length === 2 && navBtns[0].indexOf('前一天') === 0 && navBtns[1].indexOf('后一天') === 0,
  JSON.stringify(navBtns),
)
if (Array.isArray(navBtns) && navBtns.length === 2) {
  // 两条按钮判据各自**先复位到 today 那篇**：翻页是相对"当前这篇"的，
  // 连着点会以前一次的落点为新基准（点了前一天再点后一天，回到的是今天，
  // 不是明天）—— 这是正确行为，判据不能把两次点击串成一条链。
  // 期望日期 = 本机今天 ± 1（与前端 dailyDate ← daily_notes.date ← 后端
  // todayDate 同口径；第一轮误用"明天"的样本减一天，得到"今天"自己）。
  await mouseClick('.daily-nav-btn', null, '后一天')
  await sleep(2400)
  step('点「后一天」→ 落到后一天的每日笔记（5.15.4 第 3 条）', (await pathOf()) === '/note/' + uidNext, await pathOf())
  await go('/note/' + today.uid, 2200)
  await mouseClick('.daily-nav-btn', null, '前一天')
  await sleep(2400)
  step('点「前一天」→ 落到前一天的每日笔记（5.15.4 第 3 条）', (await pathOf()) === '/note/' + uidPrev, await pathOf())
  // 普通笔记不得出现导航按钮（它不是每日笔记，没有"前一天"可去）。
  await go('/note/' + uidT, 2200)
  const navOnPlain = await evalJs(`!!document.querySelector('.daily-nav')`)
  step('普通笔记标题栏没有「昨天 / 明天」', navOnPlain === false, `nav=${navOnPlain}`)
} else {
  skip('昨天 / 明天导航', '标题栏没有 .daily-nav')
}

// ── 汇总 ────────────────────────────────────────────────────────────────
const pass = results.filter((r) => r.ok).length
console.log(`\n第二十四轮判据：${pass}/${results.length} 通过（SKIP ${skipped}）`)
if (results.some((r) => !r.ok)) {
  console.log('FAIL 项：')
  for (const r of results.filter((x) => !x.ok)) console.log('  - ' + r.name)
}
// 判据自身的一条静态复核：剥注释后确认 P 组同源纪律仍然成立（本文件不含实现代码，略）。
void readFileSync
cdp.close()
process.exit(results.some((r) => !r.ok) ? 1 : 0)
