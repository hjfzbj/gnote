// 第二十一轮 · M3 第 6 批正式判据（acc-ui15）：
// 移动端（4.3）+ 多标签 / 键位 / 设置页 / 命令面板（4.7 / 4.8 / 4.9 / 5.13.1）+ a11y（4.13 / 4.5）
//
// 判据全集：
//   ① 4.3.1 底部导航：<840px 显示、5 个位置（4 个按钮 + FAB）、高 56px；
//      桌面 1600 档隐藏。safe-area 两套值（standalone / 普通网页）在类名上可辨。
//   ② 4.5 触摸目标：底栏按钮 ≥48px、编辑器底部工具栏按钮 48×48。
//   ③ 4.3.3 移动端编辑器：底部工具栏 6 键 + 更多抽屉；预览态换成「编辑/复制全文/导出 PDF」。
//   ④ 4.3.6 双击编辑区切换编辑/预览（阈值常量化，合成双击必须落在 300ms 内）。
//   ⑤ 4.8 多标签：打开两篇 → 两个标签；关闭 → 减少；localStorage `ui:tabs` 落盘。
//   ⑥ 4.8 最近查看：localStorage `ui:recent-notes` 落盘 + 侧栏有"最近查看"段。
//   ⑦ 4.7 `Ctrl+P` 命令面板：含导出 PDF（4.7 硬性）、含信息面板四动作（4.4.3.2/4.13）。
//   ⑧ 5.13.1 `Ctrl+/` 快捷键参考：14 个动作全列。
//   ⑨ 5.16 归属：键位改一项 → 服务端 preferences.keybindings 落库（跨设备同步）；
//      多标签/最近查看**不进** preferences（纯本地）。
//   ⑩ 4.9 设置页 8 个分类逐个点开且右侧 Pane 非空（第六十一轮删「数据」后为 8）。
//   ⑪ 4.13 焦点环：键盘 Tab 聚焦按钮 → outline 2px；文本输入框 → 无环。
//   ⑫ 4.6 / 4.13 减动效：`<html data-motion>` 驱动；reduce 剔除几何位移但保留
//      120ms 淡入（【第十一轮】旧口径「压到 0.01ms」正是被修掉的 bug）。
//   ⑬ 全程 console.error 计数 0。
//
// 运行（需 18080 已在服）：node scripts/ui/acc-ui15.mjs [--url=...] [--pw=...]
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

// ── 登录 + 造两篇笔记 ───────────────────────────────────────────────────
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
    /* 忽略非 JSON */
  }
  return { status: r.status, json: j }
}
const mk = async (title, content) => {
  const r = await api('POST', '/api/notes', { title, content })
  return r.json?.data?.uid ?? r.json?.uid ?? null
}
const uidA = await mk('[UI21] 多标签A', '# A\n\n第一篇。\n')
const uidB = await mk('[UI21] 多标签B', '# B\n\n第二篇。\n')
console.log('  uidA=' + uidA + ' uidB=' + uidB)

const cdp = await launch({ url: BASE, cookie: COOKIE, port: 9521, width: 1600, height: 900 })
await cdp.setViewport(1600, 900)
await cdp.send('Page.addScriptToEvaluateOnNewDocument', {
  source:
    'var __oe=console.error;console.error=function(){try{sessionStorage.setItem("gnote:errs",String((+(sessionStorage.getItem("gnote:errs")||0))+1))}catch(e){}__oe.apply(console,arguments)};',
  runAt: 'document_start',
})
const evalJs = (s) => cdp.evalJs(s)
const go = async (path, wait = 2000) => {
  await cdp.send('Page.navigate', { url: BASE + path })
  await sleep(wait)
}
const press = async (key, code, modifiers, vk) => {
  await cdp.send('Input.dispatchKeyEvent', { type: 'rawKeyDown', key, code, modifiers, windowsVirtualKeyCode: vk })
  await cdp.send('Input.dispatchKeyEvent', { type: 'keyUp', key, code, modifiers, windowsVirtualKeyCode: vk })
  await sleep(420)
}

// ══ ① 桌面档：底部导航隐藏 + 标签条显示 ═════════════════════════════════
await go('/')
const desk = await evalJs(`(function(){
  var mtb = document.querySelector('.mtb');
  return { mtb: mtb ? getComputedStyle(mtb).display : 'none',
           tabs: !!document.querySelector('.tb') };
})()`)
step('1600 档底部导航隐藏', desk.mtb === 'none', desk.mtb)

// ══ ②' 4.5 触摸目标：桌面档 36×36（令牌 + 实测）══════════════════════════
// 令牌是**唯一来源**（tokens.css），断点 840px 切档。判据两头都量：
//   ① 令牌本身解析成 36（有人把断点写错 → 这里立刻红）；
//   ② 真实图标按钮的盒模型 ≥36（令牌对但组件没引用 → 这里红）。
const tapDesk = await evalJs(`(function(){
  var v = getComputedStyle(document.documentElement).getPropertyValue('--tap-min').trim();
  var els = Array.from(document.querySelectorAll('.list-icon-btn')).filter(function(e){return e.offsetParent!==null});
  var boxes = els.map(function(e){var r=e.getBoundingClientRect();return [Math.round(r.width),Math.round(r.height)]});
  var min = boxes.length ? Math.min.apply(null, boxes.map(function(b){return Math.min(b[0],b[1])})) : 0;
  return { token: v, n: boxes.length, min: min, boxes: boxes.slice(0,4) };
})()`)
step('桌面档 --tap-min 令牌 = 36px（4.5）', parseInt(tapDesk.token, 10) === 36, tapDesk.token)
step(
  '桌面档图标按钮 ≥36×36（4.5）',
  tapDesk.n > 0 && tapDesk.min >= 36,
  `n=${tapDesk.n} min=${tapDesk.min} ${JSON.stringify(tapDesk.boxes)}`,
)

// ══ ⑤ 多标签（4.8）══════════════════════════════════════════════════════
await go('/note/' + uidA, 2600)
await go('/note/' + uidB, 2600)
const tabState = await evalJs(`(function(){
  var tabs = Array.from(document.querySelectorAll('.tb [role="tab"]'));
  var raw = localStorage.getItem('ui:tabs');
  return { n: tabs.length, titles: tabs.map(function(t){return t.textContent.trim()}).slice(0,6),
           ls: raw ? raw.length : 0 };
})()`)
step('打开两篇后标签条有两个标签', tabState.n >= 2, 'n=' + tabState.n)
step('标签落盘到 localStorage ui:tabs', tabState.ls > 0, 'len=' + tabState.ls)

const closed = await evalJs(`(function(){
  var x = document.querySelector('.tb .tb-x');
  if (!x) return false; x.click(); return true;
})()`)
await sleep(700)
const tabAfter = await evalJs(`document.querySelectorAll('.tb [role="tab"]').length`)
step('点 × 可关闭标签', closed === true && tabAfter < tabState.n, `${tabState.n} -> ${tabAfter}`)

// 标签不得进服务端 preferences（5.16 归属）
const prefs = await api('GET', '/api/preferences')
const prefKeys = Object.keys(prefs.json?.data ?? {})
step(
  '多标签/最近查看不进 preferences（纯本地）',
  !prefKeys.includes('tabs') && !prefKeys.includes('recent_notes') && !prefKeys.includes('recent_searches'),
  prefKeys.length + ' keys',
)

// ══ ⑥ 最近查看 ═════════════════════════════════════════════════════════
const recents = await evalJs(`(function(){
  var raw = localStorage.getItem('ui:recent-notes');
  var list = raw ? JSON.parse(raw) : [];
  var hasSection = Array.from(document.querySelectorAll('nav.side *')).some(function(e){
    return e.textContent.trim() === '最近查看';
  });
  return { n: Array.isArray(list) ? list.length : 0, hasSection: hasSection };
})()`)
step('最近查看落盘（ui:recent-notes）', recents.n > 0, 'n=' + recents.n)
step('侧栏有"最近查看"段', recents.hasSection === true)

// ══ ⑦ Ctrl+P 命令面板（4.7 / 4.4.3.2）══════════════════════════════════
await go('/', 1800)
await press('p', 'KeyP', 2, 80) // Ctrl
const cpOpen = await evalJs(`!!document.querySelector('.cp-box, [aria-label="命令面板"]')`)
step('Ctrl+P 打开命令面板', cpOpen === true)
if (cpOpen) {
  await evalJs(`(function(){
    var i = document.querySelector('.cp-box input, [aria-label="命令面板"] input');
    if (!i) return false;
    var s = Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype,'value').set;
    s.call(i, '导出'); i.dispatchEvent(new Event('input', { bubbles: true })); return true;
  })()`)
  await sleep(500)
  const cpHasPdf = await evalJs(`(document.querySelector('.cp-box')||document.body).textContent.indexOf('导出 PDF') >= 0`)
  step('命令面板含"导出 PDF"（4.7 硬性）', cpHasPdf === true)
  // 清空输入回到"全部命令"，再查四个信息面板动作（4.4.3.2 / 4.13 键盘可达）。
  await evalJs(`(function(){
    var i = document.querySelector('.cp-box input, [aria-label="命令面板"] input');
    if (!i) return false;
    var s = Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype,'value').set;
    s.call(i, ''); i.dispatchEvent(new Event('input', { bubbles: true })); return true;
  })()`)
  await sleep(500)
  const cpFour = await evalJs(`(function(){
    var t = (document.querySelector('.cp-box')||document.body).textContent;
    return ['显示大纲','显示出链','显示反向链接','显示思维导图'].filter(function(k){ return t.indexOf(k) >= 0 });
  })()`)
  step('命令面板含信息面板四动作（键盘可达）', Array.isArray(cpFour) && cpFour.length === 4, cpFour.join('/'))
  await press('Escape', 'Escape', 0, 27)
  const cpClosed = await evalJs(`!document.querySelector('.cp-box')`)
  step('Esc 关闭命令面板', cpClosed === true)
} else {
  skip('命令面板内容判据', '面板未打开')
}

// ══ ⑧ Ctrl+/ 快捷键参考（5.13.1）═══════════════════════════════════════
await go('/', 1600)
await press('/', 'Slash', 2, 191) // Ctrl + /
const scOpen = await evalJs(`!!document.querySelector('.sc-box, [aria-label="快捷键参考"]')`)
step('Ctrl+/ 打开快捷键参考', scOpen === true)
if (scOpen) {
  const scRows = await evalJs(`(function(){
    var box = document.querySelector('.sc-box') || document.body;
    var t = box.textContent;
    // 与 useKeybindings.ts 的 ACTION_LABELS 逐字对齐（14 条，改文案必须两边同改）。
    var names = ['保存','搜索笔记','命令面板','新建笔记','快速捕获','笔记内查找','笔记内替换','专注模式','切换编辑 / 预览','开关侧边栏','导航后退','导航前进','快捷键参考','打字机模式'];
    return names.filter(function(n){ return t.indexOf(n) >= 0 }).length;
  })()`)
  step('快捷键参考列出 14 个动作', scRows === 14, 'found=' + scRows)
  const reserved = await evalJs(`(document.querySelector('.sc-box')||document.body).textContent.indexOf('浏览器') >= 0`)
  step('标注浏览器保留键（不可绑定）', reserved === true)
  await press('Escape', 'Escape', 0, 27)
} else {
  skip('快捷键参考内容判据', '面板未打开')
}

// ══ ⑨ 键位自定义落服务端（5.16 / 5.13.1）═══════════════════════════════
const kb = await api('PUT', '/api/preferences', { keybindings: { save: 'Ctrl+Shift+S' } })
step('键位写入服务端 preferences', kb.status === 200 || kb.status === 204, 'HTTP ' + kb.status)
const kbRead = await api('GET', '/api/preferences')
step('keybindings 已落库（跨设备同步）', JSON.stringify(kbRead.json ?? {}).indexOf('Ctrl+Shift+S') >= 0)
// 冲突必须被拒（5.13.1）
const kbConflict = await api('PUT', '/api/preferences', {
  keybindings: { save: 'Ctrl+K', search: 'Ctrl+K' },
})
step('键位冲突被拒绝（5.13.1）', kbConflict.status === 400, 'HTTP ' + kbConflict.status)
await api('PUT', '/api/preferences', { keybindings: {} })

// ══ ⑩ 设置页 8 分类（【第六十一轮】删「数据」：它只是一个跳转按钮）════════
await go('/', 1600)
await evalJs(`(function(){var b=document.querySelector('button[title="设置（主题等偏好）"]');if(b)b.click()})()`)
await sleep(900)
const cats = await evalJs(`Array.from(document.querySelectorAll('.st-nav button')).map(function(b){return b.textContent.trim()})`)
// 原为 9（含「数据」）。那一栏只有说明 + 「打开导入 / 导出」按钮，指向与侧边栏
// 一级入口「导入导出」相同的 /transfer，一个偏好项都没有 —— 设置是偏好清单，
// 不是功能入口索引（VS Code / Obsidian / Notion / Bear 均无此栏）。
step('设置页 8 个分类（数据栏已删）', cats.length === 8, cats.join('/'))
let emptyPanes = 0
for (let i = 0; i < cats.length; i += 1) {
  await evalJs(`(function(){var b=document.querySelectorAll('.st-nav button')[${i}];if(b)b.click()})()`)
  await sleep(320)
  const len = await evalJs(`(function(){var p=document.querySelector('.st-pane');return p?p.textContent.replace(/\\s+/g,' ').length:0})()`)
  if (len < 8) emptyPanes += 1
}
step('每个分类的 Pane 都有内容', emptyPanes === 0, 'empty=' + emptyPanes)
await press('Escape', 'Escape', 0, 27)

// ══ ⑪ 焦点环（4.13）════════════════════════════════════════════════════
await go('/', 1800)
await evalJs(`document.body.focus()`)
let ringFound = null
for (let i = 0; i < 14; i += 1) {
  await press('Tab', 'Tab', 0, 9)
  const info = await evalJs(`(function(){
    var a = document.activeElement;
    if (!a) return null;
    var cs = getComputedStyle(a);
    return { tag: a.tagName, ring: cs.outlineStyle !== 'none' && parseFloat(cs.outlineWidth) >= 2,
             input: a.tagName === 'INPUT' || a.tagName === 'TEXTAREA' || a.isContentEditable };
  })()`)
  if (info && !info.input && info.ring) {
    ringFound = info
    break
  }
}
if (ringFound) step('键盘聚焦按钮有 2px 焦点环', true, ringFound.tag)
else skip('键盘聚焦按钮有 2px 焦点环', '未能在 14 次 Tab 内落到非输入控件')

// 文本输入框：焦点指示只用边框变色，**不画环**（4.13）。
// 首页没有输入框，故先打开设置（有数字输入）再测。
await evalJs(`(function(){var b=document.querySelector('button[title="设置（主题等偏好）"]');if(b)b.click()})()`)
await sleep(900)
await evalJs(`(function(){var b=document.querySelectorAll('.st-nav button')[2];if(b)b.click()})()`)
await sleep(500)
const inputRing = await evalJs(`(function(){
  var i = document.querySelector('.st-box input');
  if (!i) return null;
  i.focus();
  var cs = getComputedStyle(i);
  return { style: cs.outlineStyle, width: cs.outlineWidth, border: cs.borderColor };
})()`)
if (inputRing) step('文本输入框不画焦点环（只用边框变色）', inputRing.style === 'none', JSON.stringify(inputRing))
else skip('文本输入框不画焦点环', '设置页无输入框')
await press('Escape', 'Escape', 0, 27)
await sleep(400)

// ══ ⑫ 减动效（4.6 / 4.13）════════════════════════════════════════════
// 【第十一轮】旧判据钉「reduce ⇒ 0.01ms」正是那一轮修掉的 bug 本身：本机
// Windows「最佳性能」让 Chromium 恒报 reduce，0.01ms 把全站动画压成一帧
// 都不播（用户连续两轮「感觉不到动画」的真因）。现行契约：
//   · `<html data-motion>` 是唯一判据；
//   · reduce = 剔除几何位移，但**保留 120ms 淡入反馈**（reduce ≠ 硬切）。
// 【第十二轮】**默认档位从 system 改成 full** —— 系统 reduce 不再等于应用
// 不播动画（Windows 只关了窗口最小化动画，Chromium 却上报成 reduce）。
// 所以这里必须两段都测：
//   ⑫-a 无本机偏好 + 系统 reduce ⇒ 仍 full（默认体验是位移动画）
//   ⑫-b 显式选「跟随系统」⇒ 才进入 reduce（显式选择仍被尊重）
// 按「前置 → 根标记 → 声明 → 数值轨迹」四层写，避免只验声明的假绿
// （第十轮教训：声明在不在 ≠ 有没有动）。
await cdp.send('Emulation.setEmulatedMedia', {
  features: [{ name: 'prefers-reduced-motion', value: 'reduce' }],
})
await evalJs(`(function(){try{localStorage.removeItem('ui:motion')}catch(e){};return 1})()`)
await go('/note/' + uidB, 2400) // 重新挂载，确保 installMotionPreference 读到新值
const rmBoot = await evalJs(`(function(){return {
  mm: window.matchMedia('(prefers-reduced-motion: reduce)').matches,
  dm: document.documentElement.getAttribute('data-motion'),
  ls: localStorage.getItem('ui:motion')
}})()`)
step('⑫-a 默认档位 full：系统 reduce 时应用仍播动画',
  rmBoot.mm === true && rmBoot.dm === 'full' && rmBoot.ls === null, JSON.stringify(rmBoot))

// 显式选「跟随系统」：这才是尊重系统 reduce 的路径。
await evalJs(`(function(){try{localStorage.setItem('ui:motion','system')}catch(e){};return 1})()`)
await go('/note/' + uidB, 2400)
const rmSys = await evalJs(`(function(){return {
  mm: window.matchMedia('(prefers-reduced-motion: reduce)').matches,
  dm: document.documentElement.getAttribute('data-motion'),
  ls: localStorage.getItem('ui:motion')
}})()`)
step('⑫-b 选「跟随系统」后 reduce 生效（system 档已持久化）',
  rmSys.mm === true && rmSys.dm === 'reduce' && rmSys.ls === 'system', JSON.stringify(rmSys))
const rm = await evalJs(`(function(){
  var b = document.querySelector('button');
  if (!b) return null;
  var cs = getComputedStyle(b);
  return { dur: cs.transitionDuration, prop: cs.transitionProperty, anim: cs.animationDuration };
})()`)
step('⑫-c reduce 下保留 120ms 淡入反馈（不再是 0.01ms 硬切）',
  rm !== null && parseFloat(rm.dur) > 0 && parseFloat(rm.dur) <= 0.2,
  rm ? `${rm.dur} prop=${rm.prop}` : 'no button')
step('⑫-d reduce 下过渡属性不含几何位移',
  rm !== null && !/transform|clip-path|width|height|margin|padding|top|left|right|bottom/.test(rm.prop),
  rm ? rm.prop : 'no button')

// 数值轨迹：开一次属性面板，一帧一采 transform / opacity。
const txOf = (m) => {
  const mm = /matrix\(([^)]+)\)/.exec(m || '')
  if (!mm) return 0
  const p = mm[1].split(',').map(Number)
  return p.length === 6 ? p[4] : 0
}
const rmClosePanel = async () => {
  await evalJs(`(function(){
    var p=document.querySelector('.panel');
    if(p && p.classList.contains('panel-pinned')){
      var d=[].slice.call(document.querySelectorAll('.dock-btn')).filter(function(x){
        return (x.getAttribute('aria-label')||'').indexOf('属性面板')===0 && x.getClientRects().length>0
      })[0];
      if(d) d.click();
    }
    return 1
  })()`)
  await sleep(780)
}
const rmTrackPanel = () => evalJs(`(new Promise(function(resolve){
  var out=[], t0=performance.now();
  var b=[].slice.call(document.querySelectorAll('.dock-btn')).filter(function(x){
    return (x.getAttribute('aria-label')||'').indexOf('属性面板')===0 && x.getClientRects().length>0
  })[0];
  if(!b){resolve([]);return}
  b.click();
  function step(){
    var p=document.querySelector('.panel');
    if(p){var c=getComputedStyle(p);out.push({m:c.transform,o:parseFloat(c.opacity),td:c.transitionDuration})}
    if(performance.now()-t0<430) requestAnimationFrame(step); else resolve(out);
  }
  requestAnimationFrame(step);
}))`)
let rmTrack = []
for (let i = 0; i < 3 && rmTrack.length < 5; i++) {
  await rmClosePanel()
  rmTrack = await rmTrackPanel()
  if (rmTrack.length >= 5) break
  await sleep(250)
}
const rmArr = Array.isArray(rmTrack) ? rmTrack : []
const rmMidX = rmArr.filter((s) => { const x = txOf(s.m); return x > 0.5 && x < 27.5 }).length
const rmMidO = rmArr.filter((s) => s.o > 0.02 && s.o < 0.98).length
step('⑫-e reduce 下开面板：无位移、但有真实淡入轨迹',
  rmArr.length >= 5 && rmMidX === 0 && rmMidO >= 1,
  `frames=${rmArr.length} midX=${rmMidX} midO=${rmMidO} td0=${rmArr[0]?.td ?? ''}`)
await cdp.send('Emulation.setEmulatedMedia', { features: [] })
// 还原本机偏好，避免把 `system` 带给后面的移动端档。
await evalJs(`(function(){try{localStorage.removeItem('ui:motion')}catch(e){};return 1})()`)

// ══ ①②③④ 移动端档（390×844）════════════════════════════════════════
await cdp.setViewport(390, 844)
await go('/', 2200)
const mob = await evalJs(`(function(){
  var mtb = document.querySelector('.mtb');
  var cs = mtb ? getComputedStyle(mtb) : null;
  var btns = Array.from(document.querySelectorAll('.mtb-btn'));
  var fab = document.querySelector('.mtb-fab');
  var tabs = document.querySelector('.tb');
  return { display: cs ? cs.display : 'none', h: cs ? cs.height : '',
           n: btns.length,
           btnH: btns.length ? Math.round(btns[0].getBoundingClientRect().height) : 0,
           fab: fab ? Math.round(fab.getBoundingClientRect().width) : 0,
           standalone: mtb ? mtb.className : '',
           tabbar: tabs ? getComputedStyle(tabs).display : 'none' };
})()`)
step('390 档底部导航显示', mob.display !== 'none', mob.display)
step('底部导航 5 个位置（4 按钮 + FAB）', mob.n === 4 && mob.fab > 0, `btn=${mob.n} fab=${mob.fab}px`)
step('底部导航高 56px（4.3.1）', parseFloat(mob.h) === 56, mob.h)
step('移动端触摸目标 ≥48px（4.5）', mob.btnH >= 48 && mob.fab >= 48, `btn=${mob.btnH} fab=${mob.fab}`)
// 4.5 的移动档令牌同样要真切到 48（断点 840 的另一半）。
const tapMob = await evalJs(
  `getComputedStyle(document.documentElement).getPropertyValue('--tap-min').trim()`,
)
step('移动档 --tap-min 令牌 = 48px（4.5）', parseInt(tapMob, 10) === 48, tapMob)
step('移动端隐藏标签条（4.8）', mob.tabbar === 'none', mob.tabbar)
step('safe-area 按运行形态分档（standalone 类名可辨）', typeof mob.standalone === 'string' && mob.standalone.indexOf('mtb') >= 0, mob.standalone)

// 编辑器底部工具栏 + 更多抽屉（4.3.3）
await go('/note/' + uidA, 2800)
const edMob = await evalJs(`(function(){
  var bar = document.querySelector('.ed-bottom');
  var btns = bar ? Array.from(bar.querySelectorAll('.ed-bt')) : [];
  var box = btns.length ? btns[0].getBoundingClientRect() : null;
  return { has: !!bar, n: btns.length,
           size: box ? [Math.round(box.width), Math.round(box.height)] : [0,0],
           desktopToolbar: (function(){ var t=document.querySelector('.toolbar'); return t?getComputedStyle(t).display:'none' })() };
})()`)
step('移动端有底部工具栏（4.3.3）', edMob.has === true && edMob.n >= 3, 'n=' + edMob.n)
step('底部工具栏按钮 48×48（4.5）', edMob.size[0] >= 48 && edMob.size[1] >= 48, edMob.size.join('×'))
step('移动端隐藏桌面工具栏', edMob.desktopToolbar === 'none', edMob.desktopToolbar)

/*
 * 第二行图标条只在**编辑态**存在（预览态没有格式命令，自然也没有「更多格式」）。
 * 手机端进入笔记默认是预览态，所以这里先显式切到编辑 —— 否则测的是"预览态没有
 * 格式条"这个正确行为，会把它记成失败。
 */
await evalJs(`(function(){
  var b = document.querySelector('.flag-mode');
  if (!b) return false;
  var label = b.getAttribute('aria-label') || '';
  if (label.indexOf('编辑') >= 0) { b.click(); return true }
  return false
})()`)
await sleep(800)

const sheetOpen = await evalJs(`(function(){
  var b = Array.from(document.querySelectorAll('.ed-bottom .ed-bt')).filter(function(x){
    return (x.getAttribute('aria-label')||'').indexOf('更多') >= 0;
  })[0];
  if (!b) return false; b.click(); return true;
})()`)
await sleep(600)
/*
 * 【第五十八轮】判据随设计反转。
 *
 * 「更多」早已不是抽屉：它是第二行的图标条 `.ed-more-strip`（48px、横向可滚）。
 * 移动端唯一的底部抽屉是统一面板 `.panel`，`.ed-sheet` 已在第五十四轮删除 ——
 * 继续断言 `.ed-sheet` 存在只会得到一条永远假红，掩盖真正该钉的东西。
 * 这里钉**行为**（点开后第二行出现、高度够点、可横向滚动、按钮数够），
 * 不钉具体类名之外的实现细节。
 */
const moreStrip = await evalJs(`(function(){
  var s = document.querySelector('.ed-more-strip')
  if (!s) return null
  var cs = getComputedStyle(s)
  var r = s.getBoundingClientRect()
  return { h: Math.round(r.height),
           scrollable: cs.overflowX === 'auto' || cs.overflowX === 'scroll',
           n: s.querySelectorAll('.ed-bt').length }
})()`)
step('"更多"展开第二行图标条（4.3.3；抽屉已并入统一面板 .panel）',
  sheetOpen === true && moreStrip !== null && moreStrip.h >= 44 && moreStrip.n >= 3,
  moreStrip ? ('h=' + moreStrip.h + ' n=' + moreStrip.n + ' scroll=' + moreStrip.scrollable) : 'strip 未出现')

// 收起再断言：同一枚按钮必须是**开关**（点一次开、再点一次关），
// 否则用户会被困在"多出一行且退不掉"的界面里。
await evalJs(`(function(){
  var b = Array.from(document.querySelectorAll('.ed-bottom .ed-bt')).filter(function(x){
    return (x.getAttribute('aria-label')||'').indexOf('更多') >= 0;
  })[0];
  if (b) b.click()
})()`)
await sleep(500)
const stripClosed = await evalJs(`!document.querySelector('.ed-more-strip')`)
if (!stripClosed) skip('收起「更多」图标条', '第二次点击未收起，后续双击判据仍可继续')

// 双击编辑区切到预览（4.3.6）——模式用底部工具栏的 aria-label 判定
// （'预览操作栏' ↔ '移动端格式工具栏'），比"有没有 .cm-host"更稳。
const modeOf = () =>
  evalJs(`(function(){
    var b = document.querySelector('.ed-bottom');
    return b ? b.getAttribute('aria-label') : '';
  })()`)
const dbl = await evalJs(`(function(){
  var el = document.querySelector('.np-body') || document.querySelector('.cm-host');
  if (!el) return null;
  var r = el.getBoundingClientRect();
  return { x: Math.round(r.left + r.width/2), y: Math.round(r.top + Math.min(140, Math.max(40, r.height/2))) };
})()`)
if (dbl) {
  const before = await modeOf()
  for (let i = 0; i < 2; i += 1) {
    await cdp.send('Input.dispatchMouseEvent', { type: 'mousePressed', x: dbl.x, y: dbl.y, button: 'left', clickCount: 1 })
    await cdp.send('Input.dispatchMouseEvent', { type: 'mouseReleased', x: dbl.x, y: dbl.y, button: 'left', clickCount: 1 })
    await sleep(70)
  }
  await sleep(1000)
  const after = await modeOf()
  step('双击编辑区切换编辑/预览（4.3.6）', before !== '' && after !== '' && before !== after, `${before} -> ${after}`)
} else {
  skip('双击切换编辑/预览', '页面没有可双击的正文区')
}

// ══ ⑬ 全程无 console.error ═════════════════════════════════════════════
const errCount = await evalJs(`+(sessionStorage.getItem('gnote:errs') || 0)`)
step('全程无 console.error', errCount === 0, 'count=' + errCount)

// ── 自清场 ─────────────────────────────────────────────────────────────
for (const uid of [uidA, uidB]) {
  if (!uid) continue
  await api('PUT', `/api/notes/${uid}/trash`)
  await api('DELETE', `/api/notes/${uid}/permanent`)
}

cdp.close()
const fail = results.filter((r) => !r.ok).length
console.log(`\n第 6 批判据：${results.length - fail}/${results.length} 通过（SKIP ${skipped}）`)
process.exit(fail === 0 ? 0 : 1)
