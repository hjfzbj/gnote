// 【已退役 · 第二十五轮】本判据的②（主题）部分期望 `data-theme=light/dark`
// 二值口径，停留在第十九轮之前；现行口径是六套主题 + `data-theme` 只写具体
// id（paper/graphite/sand/graphite-dark/midnight/espresso，system 是设置不是
// 主题）。主题的现行判据是 **acc-ui13**（31 条，含 OS scheme 实时切换、pair
// 贯通、FOUC、枚举与迁移），本文件的②段已被它完整覆盖；③（大纲高亮）的
// 现行判据是 **acc-ui11**（三模式高亮推进/单调/到底 + 分屏档滚编辑栏），
// 本文件③段亦被它覆盖；①（分屏同步滚动）已抽成专项判据 **acc-ui20**
// （编辑→预览连续跟随、两端对齐、预览→编辑跟随、无乒乓）。故整份退役、
// 不再纳入回归。保留文件只为留档，不要再跑、不要据它的 FAIL 判断产品状态。
//
// 第十九轮 · 正式判据（acc-ui12）：三项需求的功能实测
//   ① 分屏同步滚动重写（源映射插值）：编辑→预览连续跟随、两端对齐、
//      预览→编辑连续跟随、无乒乓
//   ② 主题架构重构：三态循环（浅/深/跟随系统）、跟随系统实时响应 OS 切换
//      （无需刷新）、显式主题不受 OS 影响、Shiki 双主题变量在深色态仍生效
//   ③ 大纲高亮回归（分屏态）
// 运行：node scripts/ui/acc-ui12.mjs（需 18080 已在服）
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

const lr = await fetch(BASE + '/api/auth/login', {
  method: 'POST',
  headers: { 'Content-Type': 'application/json', 'X-Notes-Client': '1' },
  body: JSON.stringify({ password: PW }),
})
const COOKIE = (lr.headers.get('set-cookie') ?? '').match(/auth_token=([^;]+)/)?.[1] ?? ''
if (!COOKIE) { console.log('FAIL 登录失败'); process.exit(1) }
const H = { 'Content-Type': 'application/json', 'X-Notes-Client': '1', Cookie: 'auth_token=' + COOKIE }

const HEADS = ['第一章 引子', '第二章 背景', '第三章 方法', '第四章 实验', '第五章 结果', '第六章 讨论', '第七章 相关工作', '第八章 结论']
let content = ''
for (const h of HEADS) {
  content += '# ' + h + '\n\n'
  for (let i = 1; i <= 20; i += 1) content += '这是 ' + h + ' 的第 ' + i + ' 行正文，用于把章节之间拉开距离。\n'
  content += '\n'
}
// 带一个代码块：验证深色态下 Shiki 双主题变量仍生效（第十九轮删了 @meida 复制块）。
content += '# 第九章 代码示例\n\n```js\nconst a = 1\nconsole.log(a)\n```\n'
const created = await fetch(BASE + '/api/notes', {
  method: 'POST', headers: H, body: JSON.stringify({ title: '[UI19] 分屏同步与主题', content }),
}).then((r) => r.json())
const uid = created?.data?.uid ?? created?.uid
console.log('  uid=' + uid)

const cdp = await launch({ url: BASE, cookie: COOKIE, port: 9450, width: WIDTH, height: HEIGHT, hideScrollbars: false })
await cdp.setViewport(WIDTH, HEIGHT)
await cdp.send('Page.navigate', { url: BASE + '/note/' + uid })
await cdp.evalJs(`window.__errs = []; const __oe = console.error; console.error = function(){ window.__errs.push(Array.prototype.slice.call(arguments).map(String).join(' ')); __oe.apply(console, arguments) }`)
await sleep(2500)

// 进分屏
await cdp.evalJs(`(function(){
  var b = Array.from(document.querySelectorAll('button')).filter(function(x){ return x.getAttribute('aria-label') === '分屏' })[0];
  if (b) b.click();
})()`)
for (let i = 0; i < 40; i++) {
  if (await cdp.evalJs('!!document.querySelector(".split .cm-scroller") && document.querySelectorAll(".split .np-body [data-line]").length > 0')) break
  await sleep(200)
}
await sleep(1200)

const snap = () => cdp.evalJs(`(function(){
  var sc = document.querySelector('.split .cm-scroller');
  var pv = document.querySelector('.split .np-body');
  if (!sc || !pv) return null;
  return { st: Math.round(sc.scrollTop), sh: sc.scrollHeight, ch: sc.clientHeight,
           pv: Math.round(pv.scrollTop), pvsh: pv.scrollHeight, pvch: pv.clientHeight,
           nodes: pv.querySelectorAll('[data-line]').length };
})()`)

const geo = await cdp.evalJs(`(function(){
  var sc = document.querySelector('.split .cm-scroller');
  var r = sc.getBoundingClientRect();
  var p = document.querySelector('.split .np-body').getBoundingClientRect();
  return { ex: Math.round(r.left + r.width / 2), ey: Math.round(r.top + r.height / 2),
           px: Math.round(p.left + p.width / 2), py: Math.round(p.top + p.height / 2) };
})()`)

// ── ① 编辑区滚轮 → 预览区连续跟随 ──────────────────────────────────────
// 滚到**真正的底部**（编辑器 max 可达 7000+，240/格需要 ~35 格），沿途记录。
const pvTrail = []
for (let i = 0; i < 40; i++) {
  await cdp.send('Input.dispatchMouseEvent', { type: 'mouseWheel', x: geo.ex, y: geo.ey, deltaX: 0, deltaY: 240 })
  await sleep(90)
  const s = await snap()
  if (s) pvTrail.push({ st: s.st, pv: s.pv, sh: s.sh, ch: s.ch, pvsh: s.pvsh, pvch: s.pvch })
  if (s && s.st >= s.sh - s.ch - 40) break
}
const stValues = pvTrail.map((x) => x.st)
const pvValues = pvTrail.map((x) => x.pv)
const moved = pvValues.filter((v, i) => i === 0 || v !== pvValues[i - 1]).length
const last1 = pvTrail[pvTrail.length - 1]
step('分屏：编辑区滚动时预览区持续跟随（非阶跃）',
  stValues[stValues.length - 1] > 1000 && moved >= Math.floor(pvTrail.length * 0.6),
  `editor ${stValues[0]}→${stValues[stValues.length - 1]}，预览变化次数=${moved}/${pvTrail.length}，pv=${pvValues.slice(0, 8).join(',')}…`)
step('分屏：两端对齐——编辑滚到底时预览也到底',
  !!last1 && last1.st >= last1.sh - last1.ch - 60 && last1.pv >= last1.pvsh - last1.pvch - 60,
  `editor ${last1?.st}/${last1?.sh - last1?.ch}  预览 ${last1?.pv}/${last1?.pvsh - last1?.pvch}`)

// 回顶部再验证反向
await cdp.evalJs(`(function(){ document.querySelector('.split .cm-scroller').scrollTop = 0; document.querySelector('.split .np-body').scrollTop = 0 })()`)
await sleep(400)
// ── ② 预览区滚轮 → 编辑区跟随 ──────────────────────────────────────────
const stTrail = []
for (let i = 0; i < 12; i++) {
  await cdp.send('Input.dispatchMouseEvent', { type: 'mouseWheel', x: geo.px, y: geo.py, deltaX: 0, deltaY: 240 })
  await sleep(110)
  const s = await snap()
  stTrail.push(s ? { st: s.st, pv: s.pv } : null)
}
const sVals = stTrail.map((x) => x.st)
const pVals = stTrail.map((x) => x.pv)
const sMoved = sVals.filter((v, i) => i === 0 || v !== sVals[i - 1]).length
step('分屏：预览区滚动时编辑区持续跟随',
  pVals[pVals.length - 1] > 800 && sMoved >= 8,
  `预览 ${pVals[0]}→${pVals[pVals.length - 1]}，编辑变化次数=${sMoved}/12，st=${sVals.join(',')}`)

// 乒乓检查：静置后两边都不应再自己动
await cdp.evalJs(`(function(){ var a = document.querySelector('.split .cm-scroller').scrollTop; var b = document.querySelector('.split .np-body').scrollTop; window.__ping = {a:a,b:b,n:0}; var sc = document.querySelector('.split .cm-scroller'), pv = document.querySelector('.split .np-body'); function rec(){ if (Math.abs(sc.scrollTop-window.__ping.a)>2 || Math.abs(pv.scrollTop-window.__ping.b)>2) window.__ping.n++; } sc.addEventListener('scroll', rec); pv.addEventListener('scroll', rec); })()`)
await sleep(1000)
const ping = await cdp.evalJs('window.__ping ? window.__ping.n : -1')
step('分屏：无乒乓（静置 1s 后两侧位置不再互相拉扯）', ping === 0, `位置漂移事件=${ping}`)

// ── ③ 大纲高亮回归（分屏态滚编辑栏） ───────────────────────────────────
await cdp.evalJs(`(function(){ document.querySelector('.split .cm-scroller').scrollTop = 0; document.querySelector('.split .np-body').scrollTop = 0 })()`)
await sleep(300)
await cdp.evalJs(`(function(){ var b = Array.from(document.querySelectorAll('.dock-btn')).filter(function(x){ return x.getAttribute('aria-label') && x.getAttribute('aria-label').indexOf('大纲') >= 0 })[0]; if (b) b.click(); })()`)
await sleep(500)
const idxTrail = []
for (let i = 0; i < 30; i++) {
  await cdp.send('Input.dispatchMouseEvent', { type: 'mouseWheel', x: geo.ex, y: geo.ey, deltaX: 0, deltaY: 400 })
  await sleep(110)
  const s = await snap()
  const idx = await cdp.evalJs(`(function(){
    var items = Array.from(document.querySelectorAll('.ip-ol'));
    var i = items.findIndex(function(x){ return x.classList.contains('is-active') });
    return i;
  })()`)
  idxTrail.push(idx)
  if (s && s.st >= s.sh - s.ch - 40) break
}
const mono = idxTrail.every((v, i) => i === 0 || v >= idxTrail[i - 1])
step('大纲回归：分屏态高亮随编辑栏滚动单调不减且能到末章',
  mono && idxTrail[idxTrail.length - 1] >= 7,
  `下标序列=${idxTrail.join(',')}`)

// ── ④ 主题三态 ────────────────────────────────────────────────────────
// 先把设置**确定性重置**为 light：localStorage 每次是全新 profile，而服务端
// 偏好可能被上一轮写过 —— 不重置的话 cycle 序列整体偏移，测的就不是预期态。
await fetch(BASE + '/api/preferences', {
  method: 'PUT', headers: H, body: JSON.stringify({ theme: 'light' }),
})
await cdp.send('Page.navigate', { url: BASE + '/note/' + uid })
await sleep(2200)
// 重导航会清掉 window：console 钩子要重挂（否则最后一项恒为 -1）。
await cdp.evalJs(`window.__errs = []; const __oe2 = console.error; console.error = function(){ window.__errs.push(Array.prototype.slice.call(arguments).map(String).join(' ')); __oe2.apply(console, arguments) }`)
const themeState = () => cdp.evalJs(`(function(){
  var root = document.documentElement;
  var cs = getComputedStyle(root);
  return { attr: root.getAttribute('data-theme'), dark: root.classList.contains('dark'),
           text: cs.getPropertyValue('--c-text').trim(), bg: cs.getPropertyValue('--c-bg').trim(),
           meta: (document.querySelector('meta[name="theme-color"]')||{}).content || '' };
})()`)

// 通过界面按钮循环：浅 → 深 → 跟随系统
const cycleBtn = () => cdp.evalJs(`(function(){
  var b = Array.from(document.querySelectorAll('button')).filter(function(x){ return (x.getAttribute('aria-label')||'').indexOf('主题') >= 0 })[0];
  if (b) b.click();
  return true;
})()`)

let ts = await themeState()
step('主题：重置后为浅色态 data-theme=light', ts.attr === 'light', JSON.stringify(ts))

await cycleBtn(); await sleep(300)
ts = await themeState()
step('主题：浅 → 深（data-theme=dark + 令牌反转 + meta 变色）',
  ts.attr === 'dark' && ts.dark && ts.text === '#e8e8e8' && ts.bg === '#1a1a1a' && ts.meta === '#1a1a1a',
  JSON.stringify(ts))

await cycleBtn(); await sleep(300)
ts = await themeState()
step('主题：深 → 跟随系统（OS 浅色 → data-theme=light）',
  ts.attr === 'light' && ts.text === '#1a1a1a', JSON.stringify(ts))

// 系统切深色：跟随系统应实时变（不刷新）
await cdp.send('Emulation.setEmulatedMedia', { features: [{ name: 'prefers-color-scheme', value: 'dark' }] })
await sleep(500)
ts = await themeState()
step('主题：跟随系统态下 OS 切深色 → 界面实时变深（无需刷新）',
  ts.attr === 'dark' && ts.text === '#e8e8e8' && ts.bg === '#1a1a1a',
  JSON.stringify(ts))

// 系统切回浅色
await cdp.send('Emulation.setEmulatedMedia', { features: [{ name: 'prefers-color-scheme', value: 'light' }] })
await sleep(500)
ts = await themeState()
step('主题：跟随系统态下 OS 切回浅色 → 界面实时变浅', ts.attr === 'light' && ts.bg === '#fafafa', JSON.stringify(ts))

// 显式深色态下 OS 不应再影响界面（显式优先于系统）
await cycleBtn(); await sleep(300)   // system → light
await cycleBtn(); await sleep(300)   // light → dark
await cdp.send('Emulation.setEmulatedMedia', { features: [{ name: 'prefers-color-scheme', value: 'dark' }] })
await sleep(400)
ts = await themeState()
step('主题：显式深色不受 OS 影响', ts.attr === 'dark' && ts.dark, JSON.stringify(ts))
await cdp.send('Emulation.setEmulatedMedia', { features: [{ name: 'prefers-color-scheme', value: 'light' }] })
await sleep(300)

// 深色下 Shiki 代码块仍取暗色变量（删掉 @meida 复制块后不能失效）
//
// 【第十九轮】必须先滚进预览视口再测。`.markdown-body > *` 带
// `content-visibility: auto`（markdown.css），屏幕外的块被 Blink display-lock：
// 锁定子树里 `data-theme` 属性变更的样式失效传播不进去，`getComputedStyle`
// 返回的是锁定那一刻的旧样式 —— 实测代码块离折叠线 2513px 时切深色主题，
// 计算色停在浅色值（color=#24292e / bg=#fff），而同一元素滚入视口后
// **当即恢复深色**（#e1e4e8 / #24292e）且滚走再滚回仍正确。用户所有可见
// 路径（滚动到位、大纲跳转、打印走 print.css 的 visible 还原）拿到的都是
// 解锁态，故此判据必须测解锁态 —— 这是 Chromium 调试接口在锁定子树上的
// 既有行为，不是产品缺陷（与 CDP 投递限制同口径登记）。
await cdp.evalJs(`(function(){
  var pre = document.querySelector('.shiki');
  var cb = pre ? pre.closest('.code-block') : null;
  var pv = document.querySelector('.np-body');
  if (!cb || !pv) return;
  var r = cb.getBoundingClientRect();
  var pr = pv.getBoundingClientRect();
  pv.scrollTop += (r.top - pr.top) - 120;   // 代码块顶边到视口顶部 +120px
})()`)
await sleep(500)
const shiki = await cdp.evalJs(`(function(){
  var pre = document.querySelector('.shiki');
  if (!pre) return null;
  var cs = getComputedStyle(pre);
  var levels = [];
  var p = pre;
  while (p && levels.length < 10) {
    var c = getComputedStyle(p);
    levels.push((p.tagName || '?') + '.' + (typeof p.className === 'string' && p.className ? String(p.className).split(' ').join('.') : '-') +
      ' surface=' + c.getPropertyValue('--c-surface').trim() +
      ' shikiDarkBg=' + c.getPropertyValue('--shiki-dark-bg').trim() +
      ' shikiLightBg=' + c.getPropertyValue('--shiki-light-bg').trim() +
      ' dt=' + (p.getAttribute && p.getAttribute('data-theme')));
    p = p.parentElement;
  }
  return { attr: document.documentElement.getAttribute('data-theme'), color: cs.color, bg: cs.backgroundColor,
           levels: levels };
})()`)
step('主题：深色态代码高亮取暗色变量（Shiki 双主题机制仍生效）',
  !!shiki && shiki.attr === 'dark' && shiki.bg !== 'rgba(0, 0, 0, 0)' && shiki.bg !== 'rgb(255, 255, 255)',
  JSON.stringify(shiki))

// 恢复浅色
await cycleBtn(); await sleep(300)
const errs = await cdp.evalJs('window.__errs ? window.__errs.length : -1')
step('全程无 console.error', errs === 0, `errs=${errs}`)

const pass = results.filter((r) => r.ok).length
console.log(`\n合计：${pass}/${results.length} 通过`)
// 自清场（判据纪律：造数据的脚本末尾必须自清场，标签 chip 会撑宽卡片）
await fetch(BASE + '/api/notes/' + uid, { method: 'DELETE', headers: H })
await cdp.close()
process.exit(results.every((r) => r.ok) ? 0 : 1)
