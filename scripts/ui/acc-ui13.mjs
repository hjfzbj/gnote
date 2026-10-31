// 第二十轮 · 正式判据（acc-ui13）：六套主题体系 + 设置窗体 + 跟随系统
//
// 判据全集（对应用户本轮四项要求）：
//   ① 审查主题切换是否符合行业标准 —— 设置窗体形态（左分类导航 + 右 Pane、
//      即时生效无保存栏、右上角关闭、Esc/遮罩关闭、焦点陷阱外不测但焦点归还必测）、
//      主题入口从第一栏循环按钮归入设置按钮（侧栏不得再有"主题"按钮）；
//   ② 六套主题（3 浅 paper/graphite/sand + 3 深 graphite-dark/midnight/espresso）
//      逐套实测：data-theme、dark 族标记、--c-bg/--c-text/--c-accent 计算值、
//      meta theme-color、卡片 aria-pressed 唯一性；
//   ③ 跟随系统三偏好模型：跟随开关、"浅色时使用/深色时使用"pair、OS 深浅
//      **实时**切换（无需刷新）、pair 即时生效、关跟随时保留当前呈现（GitHub 口径）；
//   ④ 持久化与迁移：显式选择跨刷新首屏即生效（MutationObserver 抓
//      data-theme 首次赋值 + readyState=loading，证内联脚本先于首帧）、
//      服务端为跨设备真源（刷新后以服务端为准）、localStorage 旧值
//      （light/dark）兼容、服务端枚举拒绝旧值、迁移 004 的默认值补齐。
//   另：深色族下 Shiki 代码块仍取暗色变量（:root.dark 族分流）；全程无 console.error。
//
// 运行：node scripts/ui/acc-ui13.mjs（需 18080 已在服）
import { launch, sleep } from './cdp.mjs'

const BASE = 'http://127.0.0.1:18080'
const PW = 'ui-pass-1234'
const WIDTH = 1600
const HEIGHT = 900

const results = []
function step(name, ok, detail = '') {
  results.push({ name, ok })
  console.log(`${ok ? 'PASS' : 'FAIL'}  ${name}${detail ? '  [' + detail + ']' : ''}`)
}

// ── 六套主题的期望值（与 web/src/styles/tokens.css 逐值对齐）──────────────
// 【第六十五轮】paper 三值随纸白重排更新（正文 / 强调 / 底色都换了，判据必须
// 同批改 —— 否则本轮不改这条脚本，它就一直红着没人看）。
const EXPECT = {
  paper: { bg: '#f7f5f0', text: '#33312c', accent: '#0f62b0', dark: false },
  graphite: { bg: '#ffffff', text: '#1f2328', accent: '#0969da', dark: false },
  sand: { bg: '#f6f1e7', text: '#38352d', accent: '#c0392b', dark: false },
  'graphite-dark': { bg: '#191919', text: '#e9e9e9', accent: '#3b95e8', dark: true },
  midnight: { bg: '#0d1117', text: '#e6edf3', accent: '#4493f8', dark: true },
  espresso: { bg: '#211e1a', text: '#e5dfd5', accent: '#e8a33d', dark: true },
}

// Chrome 对自定义属性的计算值会把可缩短的 6 位 hex 序列化成 3 位
// （graphite 的 --c-bg: #ffffff 实测返回 #fff）—— 同一颜色，判据侧规范化。
const normHex = (h) => (typeof h === 'string' && h.length === 4 ? '#' + h[1] + h[1] + h[2] + h[2] + h[3] + h[3] : h)

// ── 登录 + 造一篇带代码块的笔记（代码块放开头：验证 Shiki 族分流）──────────
const lr = await fetch(BASE + '/api/auth/login', {
  method: 'POST',
  headers: { 'Content-Type': 'application/json', 'X-Notes-Client': '1' },
  body: JSON.stringify({ password: PW }),
})
const COOKIE = (lr.headers.get('set-cookie') ?? '').match(/auth_token=([^;]+)/)?.[1] ?? ''
if (!COOKIE) { console.log('FAIL 登录失败'); process.exit(1) }
const H = { 'Content-Type': 'application/json', 'X-Notes-Client': '1', Cookie: 'auth_token=' + COOKIE }

const content = '# 主题联调正文\n\n```js\nconst a = 1\nconsole.log(a)\n```\n\n第二段正文，用于把代码块顶上首屏。\n'
const created = await fetch(BASE + '/api/notes', {
  method: 'POST', headers: H, body: JSON.stringify({ title: '[UI20] 六套主题与设置窗体', content }),
}).then((r) => r.json())
const uid = created?.data?.uid ?? created?.uid
console.log('  uid=' + uid)

const cdp = await launch({ url: BASE, cookie: COOKIE, port: 9452, width: WIDTH, height: HEIGHT })
await cdp.setViewport(WIDTH, HEIGHT)
await cdp.send('Page.navigate', { url: BASE + '/note/' + uid })
// FOUC 探针（document_start 注册，对后续每个新文档生效）：
//   ① MutationObserver 抓 `data-theme` 的**首次赋值**及当时的 readyState ——
//      index.html 的内联脚本在 <head> 同步执行（readyState=loading，首帧之前），
//      Vue 的 apply 要晚到模块启动；首值 + loading 即"首屏不闪"的证据。
//      （document_start 时 documentElement 可能尚未出生，故先观察 document 的
//      childList，html 一出现就转观察它的 data-theme 属性并立即抓当前值。）
//   ② console.error 计数累加进 sessionStorage —— 导航会清掉 window，普通
//      钩子只能覆盖最后一个文档（第十九轮 acc-ui12 踩过）。
await cdp.send('Page.addScriptToEvaluateOnNewDocument', {
  source: [
    'window.__errs = [];',
    'window.__firstTheme = null;',
    "window.__firstReady = '';",
    'function __grab(){ if (window.__firstTheme !== null) return; var de = document.documentElement; if (de) { var v = de.getAttribute("data-theme"); if (v) { window.__firstTheme = v; window.__firstReady = document.readyState; } } }',
    'var __mo2 = new MutationObserver(function(muts){ for (var i = 0; i < muts.length; i++) { if (muts[i].attributeName === "data-theme") __grab(); } });',
    'var __mo = new MutationObserver(function(){ var de = document.documentElement; if (de && !window.__firstTheme) { __mo2.observe(de, { attributes: true, attributeFilter: ["data-theme"] }); __grab(); } });',
    '__mo.observe(document, { childList: true });',
    'var __oe = console.error;',
    'console.error = function(){ window.__errs.push(Array.prototype.slice.call(arguments).map(String).join(" ")); try { sessionStorage.setItem("gnote:errs", String((+(sessionStorage.getItem("gnote:errs") || 0)) + 1)); } catch (e) {} __oe.apply(console, arguments); };',
  ].join('\n'),
  runAt: 'document_start',
})
// 首个文档（launch 时那次导航）没有上面的探针，用 evalJs 补挂同款钩子。
await cdp.evalJs(`window.__errs = []; const __oe = console.error; console.error = function(){ window.__errs.push(Array.prototype.slice.call(arguments).map(String).join(' ')); try { sessionStorage.setItem('gnote:errs', String((+(sessionStorage.getItem('gnote:errs') || 0)) + 1)); } catch (e) {} __oe.apply(console, arguments) }`)
await sleep(2500)

// ── 工具函数 ────────────────────────────────────────────────────────────
const themeState = () => cdp.evalJs(`(function(){
  var root = document.documentElement;
  var cs = getComputedStyle(root);
  return { attr: root.getAttribute('data-theme'), dark: root.classList.contains('dark'),
           text: cs.getPropertyValue('--c-text').trim(), bg: cs.getPropertyValue('--c-bg').trim(),
           accent: cs.getPropertyValue('--c-accent').trim(),
           meta: (document.querySelector('meta[name="theme-color"]')||{}).content || '' };
})()`)

const findBtn = (expr) => cdp.evalJs(`(function(){
  var b = ${expr};
  if (!b) return null;
  var r = b.getBoundingClientRect();
  return { x: Math.round(r.left + r.width / 2), y: Math.round(r.top + r.height / 2) };
})()`)

async function realClick(expr) {
  const p = await findBtn(expr)
  if (!p) return false
  await cdp.send('Input.dispatchMouseEvent', { type: 'mousePressed', x: p.x, y: p.y, button: 'left', clickCount: 1 })
  await cdp.send('Input.dispatchMouseEvent', { type: 'mouseReleased', x: p.x, y: p.y, button: 'left', clickCount: 1 })
  return true
}

const setOsScheme = async (v) => {
  await cdp.send('Emulation.setEmulatedMedia', { features: [{ name: 'prefers-color-scheme', value: v }] })
  await sleep(350)
}

const dialogOpen = () => cdp.evalJs('!!document.querySelector(".st-box")')

// ── ① 设置窗体：入口归位 + 开合 + 焦点 ─────────────────────────────────
const hasSettingsEntry = await cdp.evalJs(`(function(){
  var b = document.querySelector('button[title="设置（主题等偏好）"]');
  return !!b;
})()`)
step('设置窗体：第一栏存在设置按钮（主题入口已并入）', hasSettingsEntry === true)

const hasThemeCycleBtn = await cdp.evalJs(`(function(){
  return Array.from(document.querySelectorAll('button')).some(function(x){
    return (x.getAttribute('aria-label')||'').indexOf('主题') >= 0 && x.closest('.side');
  });
})()`)
step('设置窗体：侧栏不再有独立主题循环按钮', hasThemeCycleBtn === false)

const okOpen = await realClick(`document.querySelector('button[title="设置（主题等偏好）"]')`)
for (let i = 0; i < 20 && !(await dialogOpen()); i += 1) await sleep(150)
let ts = await themeState()
step('设置窗体：点击设置按钮弹出对话框（role=dialog + aria-modal + 开关 + 卡片）',
  okOpen && (await dialogOpen()) && ts.attr === 'paper',
  JSON.stringify(ts))

const dlgShape = await cdp.evalJs(`(function(){
  var d = document.querySelector('.st-box');
  if (!d) return null;
  return { role: d.getAttribute('role'), modal: d.getAttribute('aria-modal'),
           label: d.getAttribute('aria-label'),
           hasNav: !!d.querySelector('.st-nav'), hasPane: !!d.querySelector('.st-pane'),
           hasClose: !!d.querySelector('.st-close'),
           cards: d.querySelectorAll('.tc-card').length,
           sw: !!d.querySelector('.st-switch') };
})()`)
step('设置窗体：布局三件套（左分类导航 + 右 Pane + 右上角关闭，无保存栏）',
  !!dlgShape && dlgShape.role === 'dialog' && dlgShape.modal === 'true' && dlgShape.hasNav && dlgShape.hasPane && dlgShape.hasClose && dlgShape.cards === 6 && dlgShape.sw,
  JSON.stringify(dlgShape))

const focusedSwitch = await cdp.evalJs('document.activeElement ? document.activeElement.className : ""')
step('设置窗体：默认焦点落在主控件（跟随系统开关，4.12）', focusedSwitch === 'st-switch', focusedSwitch)

// Esc 关闭（真实按键事件）
await cdp.send('Input.dispatchKeyEvent', { type: 'keyDown', key: 'Escape', code: 'Escape', windowsVirtualKeyCode: 27, nativeVirtualKeyCode: 27 })
await cdp.send('Input.dispatchKeyEvent', { type: 'keyUp', key: 'Escape', code: 'Escape', windowsVirtualKeyCode: 27, nativeVirtualKeyCode: 27 })
await sleep(300)
step('设置窗体：Esc 可关闭', !(await dialogOpen()))

const focusAfterEsc = await cdp.evalJs('document.activeElement ? (document.activeElement.getAttribute("title") || document.activeElement.className) : ""')
step('设置窗体：关闭后焦点归还打开它的设置按钮', focusAfterEsc === '设置（主题等偏好）', String(focusAfterEsc))

// 重开 → 点遮罩关闭
await realClick(`document.querySelector('button[title="设置（主题等偏好）"]')`)
for (let i = 0; i < 20 && !(await dialogOpen()); i += 1) await sleep(150)
await cdp.send('Input.dispatchMouseEvent', { type: 'mousePressed', x: 8, y: 8, button: 'left', clickCount: 1 })
await cdp.send('Input.dispatchMouseEvent', { type: 'mouseReleased', x: 8, y: 8, button: 'left', clickCount: 1 })
await sleep(300)
step('设置窗体：点遮罩可关闭', !(await dialogOpen()))

// ── ② 跟随系统：默认开启（服务端 theme=system）+ pair 结构 ───────────────
await realClick(`document.querySelector('button[title="设置（主题等偏好）"]')`)
for (let i = 0; i < 20 && !(await dialogOpen()); i += 1) await sleep(150)
const swState = await cdp.evalJs(`(function(){
  var sw = document.querySelector('.st-switch');
  var h4s = Array.from(document.querySelectorAll('.st-h4')).map(function(x){ return x.textContent.trim() });
  return { checked: sw.getAttribute('aria-checked'), h4s: h4s,
           groups: document.querySelectorAll('.st-group').length,
           sub: (document.querySelector('.st-sub')||{}).textContent || '' };
})()`)
step('跟随系统：默认开启（服务端 theme=system）+ 浅色/深色各选一套的 pair 结构',
  !!swState && swState.checked === 'true' && swState.groups === 2 &&
  swState.h4s.indexOf('浅色时使用') >= 0 && swState.h4s.indexOf('深色时使用') >= 0 &&
  swState.sub.indexOf('跟随系统') >= 0,
  JSON.stringify(swState))

// ── ③ OS 深浅实时切换（跟随系统态，无需刷新）────────────────────────────
await setOsScheme('dark')
ts = await themeState()
step('跟随系统：OS 切深色 → 界面实时变深（data-theme=graphite-dark，无需刷新）',
  ts.attr === 'graphite-dark' && ts.dark && ts.bg === '#191919', JSON.stringify(ts))

await setOsScheme('light')
ts = await themeState()
step('跟随系统：OS 切回浅色 → 界面实时变浅（theme_light=paper）',
  ts.attr === 'paper' && !ts.dark && ts.bg === '#f7f5f0', JSON.stringify(ts))

// pair 即时生效：跟随系统开着，OS 深色时点"深色时使用·午夜蓝"
await setOsScheme('dark')
await cdp.evalJs(`(function(){
  var b = Array.from(document.querySelectorAll('.tc-card')).filter(function(x){ return x.getAttribute('aria-label') === '深色主题：午夜蓝' })[0];
  if (b) b.click();
})()`)
await sleep(350)
ts = await themeState()
step('跟随系统：pair 即时生效 —— OS 深色时把"深色时使用"改成午夜蓝',
  ts.attr === 'midnight' && ts.bg === '#0d1117', JSON.stringify(ts))

// OS 浅色时应仍取 theme_light=paper（改 pair 的深色侧不影响浅色侧）
await setOsScheme('light')
ts = await themeState()
step('跟随系统：pair 两侧独立 —— 深色侧改午夜蓝不影响浅色侧（仍 paper）',
  ts.attr === 'paper', JSON.stringify(ts))

// 浅色侧改暖沙：OS 浅色下立即生效
await cdp.evalJs(`(function(){
  var b = Array.from(document.querySelectorAll('.tc-card')).filter(function(x){ return x.getAttribute('aria-label') === '浅色主题：暖沙' })[0];
  if (b) b.click();
})()`)
await sleep(350)
ts = await themeState()
step('跟随系统：pair 即时生效 —— OS 浅色时把"浅色时使用"改成暖沙',
  ts.attr === 'sand' && ts.bg === '#f6f1e7', JSON.stringify(ts))

// 关跟随：保留当前正在呈现的暖沙（GitHub 口径，不发生视觉跳变）
await cdp.evalJs(`(function(){ var sw = document.querySelector('.st-switch'); if (sw) sw.click(); })()`)
await sleep(350)
ts = await themeState()
const swOff = await cdp.evalJs(`(function(){
  var sw = document.querySelector('.st-switch');
  var h4s = Array.from(document.querySelectorAll('.st-h4')).map(function(x){ return x.textContent.trim() });
  return { checked: sw ? sw.getAttribute('aria-checked') : null, h4s: h4s,
           pressed: Array.from(document.querySelectorAll('.tc-card')).filter(function(x){ return x.getAttribute('aria-pressed') === 'true' }).map(function(x){ return x.getAttribute('aria-label') }) };
})()`)
step('跟随系统：关闭时保留当前呈现主题（暖沙，不跳变）+ 转为显式六选一',
  ts.attr === 'sand' && swOff.checked === 'false' && swOff.h4s.indexOf('浅色') >= 0 && swOff.h4s.indexOf('深色') >= 0 && swOff.pressed.length === 1 && swOff.pressed[0] === '浅色主题：暖沙',
  JSON.stringify(ts) + ' ' + JSON.stringify(swOff))

// ── ④ 六套主题逐套实测（显式态）────────────────────────────────────────
for (const id of ['paper', 'graphite', 'sand', 'graphite-dark', 'midnight', 'espresso']) {
  const CN = { paper: '纸白', graphite: '石墨', sand: '暖沙', 'graphite-dark': '石墨黑', midnight: '午夜蓝', espresso: '深咖' }
  const sel = (EXPECT[id].dark ? '深色主题：' : '浅色主题：') + CN[id]
  await cdp.evalJs(`(function(){
    var b = Array.from(document.querySelectorAll('.tc-card')).filter(function(x){ return x.getAttribute('aria-label') === '${sel}' })[0];
    if (b) b.click();
  })()`)
  await sleep(320)
  ts = await themeState()
  const pressed = await cdp.evalJs(`(function(){
    return Array.from(document.querySelectorAll('.tc-card')).filter(function(x){ return x.getAttribute('aria-pressed') === 'true' }).map(function(x){ return x.getAttribute('aria-label') });
  })()`)
  const e = EXPECT[id]
  step(`主题 ${id}：data-theme/dark 族/三令牌/meta 全部正确`,
    ts.attr === id && ts.dark === e.dark && normHex(ts.bg) === e.bg && normHex(ts.text) === e.text && normHex(ts.accent) === e.accent && ts.meta === e.bg && pressed.length === 1 && pressed[0] === sel,
    JSON.stringify(ts))
}

// Shiki 族分流：midnight（深色族）下代码块仍取暗色变量（:root.dark 规则）
await cdp.evalJs(`(function(){
  var b = Array.from(document.querySelectorAll('.tc-card')).filter(function(x){ return x.getAttribute('aria-label') === '深色主题：午夜蓝' })[0];
  if (b) b.click();
})()`)
await sleep(400)
const shiki = await cdp.evalJs(`(function(){
  var pre = document.querySelector('.shiki');
  if (!pre) return null;
  var cs = getComputedStyle(pre);
  return { bg: cs.backgroundColor, dark: document.documentElement.classList.contains('dark') };
})()`)
step('Shiki 族分流：深色族主题下代码块计算底色为暗色（非白）',
  !!shiki && shiki.dark && shiki.bg !== 'rgba(0, 0, 0, 0)' && shiki.bg !== 'rgb(255, 255, 255)',
  JSON.stringify(shiki))

// ── ⑤ 持久化：显式主题跨刷新首屏即生效（FOUC 内联脚本）─────────────────
// 先关掉设置窗体，选 espresso 作为显式主题
await cdp.evalJs(`(function(){ var c = document.querySelector('.st-close'); if (c) c.click(); })()`)
await sleep(250)
await realClick(`document.querySelector('button[title="设置（主题等偏好）"]')`)
for (let i = 0; i < 20 && !(await dialogOpen()); i += 1) await sleep(150)
await cdp.evalJs(`(function(){
  var b = Array.from(document.querySelectorAll('.tc-card')).filter(function(x){ return x.getAttribute('aria-label') === '深色主题：深咖' })[0];
  if (b) b.click();
})()`)
await sleep(400)
await cdp.evalJs(`(function(){ var c = document.querySelector('.st-close'); if (c) c.click(); })()`)
await sleep(300)

const mirrors = await cdp.evalJs(`(function(){
  return { theme: localStorage.getItem('ui:theme'), light: localStorage.getItem('ui:theme-light'), dark: localStorage.getItem('ui:theme-dark') };
})()`)
step('持久化：显式主题写入三个 localStorage 镜象 key（ui:theme / ui:theme-light / ui:theme-dark）',
  mirrors.theme === 'espresso', JSON.stringify(mirrors))

await cdp.send('Page.navigate', { url: BASE + '/note/' + uid })
await sleep(300)
const firstEspresso = await cdp.evalJs('window.__firstTheme')
const firstReady = await cdp.evalJs('window.__firstReady')
step('持久化：刷新后首屏（解析期 readyState=loading，Vue 启动前）即 espresso —— 无 FOUC',
  firstEspresso === 'espresso' && firstReady === 'loading', 'firstTheme=' + firstEspresso + ' ready=' + firstReady)
await sleep(2200)
ts = await themeState()
step('持久化：应用启动后仍为 espresso（镜象与服务端一致）', ts.attr === 'espresso', JSON.stringify(ts))

// 服务端为跨设备真源：服务端改 midnight，本地镜象仍是 espresso → 刷新首屏用
// 镜象（espresso），启动后被服务端改写为 midnight。
await fetch(BASE + '/api/preferences', {
  method: 'PUT', headers: H, body: JSON.stringify({ theme: 'midnight' }),
})
await cdp.send('Page.navigate', { url: BASE + '/note/' + uid })
await sleep(300)
const firstAfterServer = await cdp.evalJs('window.__firstTheme')
await sleep(2500)
ts = await themeState()
step('持久化：服务端为真源 —— 首屏用镜象（espresso），启动后同步为服务端的 midnight',
  firstAfterServer === 'espresso' && ts.attr === 'midnight',
  `first=${firstAfterServer} final=${ts.attr}`)

// 迁移兼容：localStorage 旧值 'dark' → 首屏 graphite-dark（第十九轮前的值）
await cdp.evalJs(`(function(){ localStorage.setItem('ui:theme', 'dark'); })()`)
await cdp.send('Page.navigate', { url: BASE + '/note/' + uid })
await sleep(300)
const firstLegacy = await cdp.evalJs('window.__firstTheme')
step('迁移兼容：localStorage 旧值 dark → 首屏映射为 graphite-dark',
  firstLegacy === 'graphite-dark', 'firstTheme=' + firstLegacy)

// 服务端枚举：七个合法值全收、旧值 light 被拒（迁移 004 已把库内旧值改写，
// 此后旧值不得再能写入 —— 否则 data-theme 会落到没有变量块的 id 上）
const enumHits = []
for (const v of ['paper', 'graphite', 'sand', 'graphite-dark', 'midnight', 'espresso', 'system']) {
  const r = await fetch(BASE + '/api/preferences', { method: 'PUT', headers: H, body: JSON.stringify({ theme: v }) })
  enumHits.push(v + '=' + r.status)
}
const rOld = await fetch(BASE + '/api/preferences', { method: 'PUT', headers: H, body: JSON.stringify({ theme: 'light' }) })
const rPair = await fetch(BASE + '/api/preferences', { method: 'PUT', headers: H, body: JSON.stringify({ theme_light: 'sand', theme_dark: 'midnight' }) })
step('服务端枚举：7 个合法值全部 200；旧值 light 被拒（400）；pair 可写',
  enumHits.every((h) => h.endsWith('=200')) && rOld.status === 400 && rPair.status === 200,
  enumHits.join(' ') + ' light=' + rOld.status + ' pair=' + rPair.status)

// pair 经服务端刷新后生效：跟随系统 + OS 浅色 → sand
await cdp.evalJs(`(function(){ localStorage.setItem('ui:theme', 'system'); })()`)
await setOsScheme('light')
await cdp.send('Page.navigate', { url: BASE + '/note/' + uid })
await sleep(2600)
ts = await themeState()
step('服务端 pair 贯通：跟随系统 + OS 浅色 → theme_light=sand（跨设备同步生效）',
  ts.attr === 'sand' && ts.bg === '#f6f1e7', JSON.stringify(ts))
await setOsScheme('dark')
await sleep(400)
ts = await themeState()
step('服务端 pair 贯通：跟随系统 + OS 深色 → theme_dark=midnight',
  ts.attr === 'midnight' && ts.bg === '#0d1117', JSON.stringify(ts))
await setOsScheme('light')

// 跨文档累加值（sessionStorage）+ 当前文档计数。首屏前的错误也会被
// document_start 钩子计入 sessionStorage。
const errs = await cdp.evalJs(`(+(sessionStorage.getItem('gnote:errs') || 0)) + (window.__errs ? window.__errs.length : 0)`)
step('全程无 console.error', errs === 0, 'errs=' + errs)

const pass = results.filter((r) => r.ok).length
console.log(`\n合计：${pass}/${results.length} 通过`)

// 自清场（判据纪律㉠：造数据的脚本末尾必须自清场）
await fetch(BASE + '/api/preferences', {
  method: 'PUT', headers: H, body: JSON.stringify({ theme: 'system', theme_light: 'paper', theme_dark: 'graphite-dark' }),
})
await fetch(BASE + '/api/notes/' + uid, { method: 'DELETE', headers: H })
await cdp.close()
process.exit(results.every((r) => r.ok) ? 0 : 1)
