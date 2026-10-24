// 第二十六轮 · 专项判据（acc-ui20）：**分屏同步滚动**（源映射插值）。
//
// 来历：第十九轮 acc-ui12 的 ①段。acc-ui12 已于第二十五轮整份退役
// （②主题被 acc-ui13 完整覆盖、③大纲被 acc-ui11 覆盖），但 ①段
// （编辑→预览连续跟随、两端对齐、预览→编辑连续跟随、无乒乓）
// 在 acc-ui11/acc-ui13 里**都没有对应判据** —— acc-ui11 的分屏档测的是
// 大纲高亮跟随编辑栏滚动 + warm-up scrollHeight 恒定，是另一条链路。
// 为避免覆盖空洞，把 ①段原样抽成独立判据（acc-ui20），随回归跑。
//
// 判据（几何实测，滚轮驱动，不靠源码字符串）：
//   1. 编辑区滚轮滚动 → 预览区持续跟随（非阶跃，变化次数 ≥60% 采样）
//   2. 两端对齐 —— 编辑滚到底时预览也到底（两端各留 60px 容差）
//   3. 预览区滚轮滚动 → 编辑区持续跟随
//   4. 无乒乓 —— 静置 1s 后两侧位置不再互相拉扯
//   5. 全程无 console.error
//
// 前提：分屏要求视口 ≥ 1440px（NoteEditorView 的 splitAvailable），
// 故本判据固定 1600×900；`?mode=split` URL 参数不生效（第十一轮实测），
// 必须点工具栏 aria-label="分屏" 按钮。
//
// 用法：node scripts/ui/acc-ui20.mjs（端口取 `ACC_PORT`，默认 18080）
import { launch, sleep } from './cdp.mjs'

const BASE = 'http://127.0.0.1:' + (process.env.ACC_PORT ?? '18080')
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

// 造一篇长文：8 章 × 20 行，编辑器 scrollHeight 可达 7000+，足以拉开两端映射差。
const HEADS = ['第一章 引子', '第二章 背景', '第三章 方法', '第四章 实验', '第五章 结果', '第六章 讨论', '第七章 相关工作', '第八章 结论']
let content = ''
for (const h of HEADS) {
  content += '# ' + h + '\n\n'
  for (let i = 1; i <= 20; i += 1) content += '这是 ' + h + ' 的第 ' + i + ' 行正文，用于把章节之间拉开距离。\n'
  content += '\n'
}
const created = await fetch(BASE + '/api/notes', {
  method: 'POST', headers: H, body: JSON.stringify({ title: '[UI26] 分屏同步滚动', content }),
}).then((r) => r.json())
const uid = created?.data?.uid ?? created?.uid
console.log('  uid=' + uid)

const cdp = await launch({ url: BASE, cookie: COOKIE, port: 9451, width: WIDTH, height: HEIGHT, hideScrollbars: false })
await cdp.setViewport(WIDTH, HEIGHT)
await cdp.send('Page.navigate', { url: BASE + '/note/' + uid })
await cdp.evalJs(`window.__errs = []; const __oe = console.error; console.error = function(){ window.__errs.push(Array.prototype.slice.call(arguments).map(String).join(' ')); __oe.apply(console, arguments) }`)
await sleep(2500)

// 进分屏（点工具栏按钮，URL 参数不生效）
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

const errs = await cdp.evalJs('window.__errs ? window.__errs.length : -1')
step('全程无 console.error', errs === 0, `errs=${errs}`)

const pass = results.filter((r) => r.ok).length
console.log(`\n合计：${pass}/${results.length} 通过`)
// 自清场（判据纪律：造数据的脚本末尾必须自清场）。
// 注意：DELETE /api/notes/:uid **不是合法端点**（只有 /trash 软删除与
// /permanent 彻底删除）—— 直发 DELETE 会 404、笔记留在库里。
await fetch(BASE + '/api/notes/' + uid + '/trash', { method: 'PUT', headers: H })
await fetch(BASE + '/api/notes/' + uid + '/permanent', { method: 'DELETE', headers: H })
await cdp.close()
process.exit(results.every((r) => r.ok) ? 0 : 1)
