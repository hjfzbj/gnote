// 第三十三轮 · 专项判据（acc-ui24）：**预览态长文的大纲同步与跳转成本**
//
// 来历（用户实测两问）：
//   · 预览模式下正文滚动，大纲不同步高亮，且很卡；点击大纲条目跳转也很卡。
// 根因（CDP 探针 tmp/cv-probe 实证）：
//   ① `content-visibility:auto` + `contain-intrinsic-size:auto 88px` 让未布局块
//      的 rect 高度恰为 88px，占位总高比真值低 48% —— **占位块之后的顶边全错**；
//      旧实现缓存"全部标题顶边"再二分，瞬移后系统性选错章节（实测 86 章 vs 真值 45 章）。
//   ② 旧跳转在容器上加 `.jump-measure` = 全文强制布局，首次 163–183ms，
//      每次点击都付 —— 这就是"跳转也很卡"。
//   修法：
//   · 同步改为「已布局前缀 + 二分」：只在前缀内取真值顶边，前缀外不猜（安全降级），
//     并排一次孔洞修补（滚动停下 250ms 后补强制）。
//   · 跳转改「区间强制」：只布局 [前缀终点 .. 目标 + 一屏]，前缀内零成本。
//   · 摘类必须延迟两帧（同帧摘会让 remembered 高度不提交 ⇒ 布局塌陷 ⇒
//     滚动锚定把视口搬到错误位置，实测总高 261169→141583、st 247873→129616）。
//
// 判据（全部 DOM 实测）：
//   1. 首跳落点：目标标题贴视口顶（|top| ≤ 2）
//   2. 首跳后高亮 = 目标条目
//   3. 二次跳（回到上方，区间已布局）同步成本 < 20ms  ← 修前每次 ~163ms
//   4. 二次跳落点与高亮正确
//   5. 渐进滚动 5 档，高亮与"阅读线上方最近标题"一致（≥4 档）
//   6. 向下瞬移到未布局区（90%），700ms 内高亮自愈到真值
//   7. 全程无 console.error
//
// 前提：服务已在服（`ACC_PORT` 指定端口，默认 18081；DATA_DIR/PORT/COOKIE_SECURE 起的那只）
// 用法：node scripts/ui/acc-ui24.mjs
import { launch, sleep } from './cdp.mjs'

const BASE = 'http://127.0.0.1:' + (process.env.ACC_PORT ?? '18081')
const PW = 'ui-pass-1234'
const WIDTH = 1600
const HEIGHT = 900
const CHAPTERS = 400
const results = []
function step(name, ok, detail = '') {
  results.push({ name, ok })
  console.log(`${ok ? 'PASS' : 'FAIL'}  ${name}${detail ? '  [' + detail + ']' : ''}`)
}
const j = (v) => JSON.stringify(v)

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

/** 造一篇"块多、标题多、长段落"的中文长文（占位 regime 的代表）。 */
function makeDoc(chapters) {
  const para =
    '这是用来制造滚动的段落。为了让这一行足够长，这里刻意写得很长，长到在 800px 宽的正文列里会折行两三行，' +
    '从而让未布局块的 88px 占位与实际渲染高度产生巨大偏差，用来检验预览态大纲同步是否还能选对章节。'
  const out = ['# 预览态长文探针', '']
  for (let i = 1; i <= chapters; i += 1) {
    out.push(`## 第 ${i} 章探针`, '')
    for (let k = 0; k < 4; k += 1) out.push(`${para}（第 ${i} 章第 ${k} 段）`, '')
  }
  return out.join('\n')
}

const created = await fetch(BASE + '/api/notes', {
  method: 'POST',
  headers: H,
  body: JSON.stringify({ title: '[UI32] 预览态长文大纲 ' + Date.now(), content: makeDoc(CHAPTERS) }),
}).then((r) => r.json())
const uid = created?.data?.uid ?? created?.uid
console.log('  uid=' + uid)

const cdp = await launch({ url: BASE, cookie: COOKIE, port: 9462, width: WIDTH, height: HEIGHT })
await cdp.setViewport(WIDTH, HEIGHT)
await cdp.send('Page.navigate', { url: `${BASE}/note/${uid}` })
await cdp.evalJs(
  `window.__errs = []; (function(){ var oe = console.error; console.error = function(){ window.__errs.push(Array.prototype.slice.call(arguments).map(String).join(' ')); oe.apply(console, arguments) } })()`,
)
for (let i = 0; i < 60; i += 1) {
  if (await cdp.evalJs('!!document.querySelector(".np-body")')) break
  await sleep(250)
}
await sleep(900)

// 打开信息面板（`panel` 初值来自 localStorage，可能已开 ⇒ 点一次后确认，不在再点）
for (let k = 0; k < 2; k += 1) {
  await cdp.evalJs(`(function(){
    if (document.querySelector('.ip')) return;
    var b = Array.from(document.querySelectorAll('.dock-btn')).filter(function(x){ return /大纲/.test(x.getAttribute('aria-label')||'') })[0];
    if (b) b.click();
  })()`)
  await sleep(700)
}
const diag = await cdp.evalJs(`(function(){
  return {
    items: document.querySelectorAll('.ip-ol').length,
    blocks: (document.querySelector('.np-body')||{children:[]}).children.length,
    sh: (document.querySelector('.np-body')||{}).scrollHeight,
  };
})()`)
console.log('  诊断（预览态）: ' + j(diag))
step('预览态大纲渲染出全部标题', diag.items >= CHAPTERS, `items=${diag.items}/${CHAPTERS}`)

/** 点第 `frac` 比例处的条目，返回同步成本与条目文本（click 内联执行 ⇒ cost 含强制布局）。 */
async function clickItem(frac) {
  return cdp.evalJs(`(function(){
    var items = Array.from(document.querySelectorAll('.ip-ol'));
    var idx = Math.max(0, Math.min(items.length - 1, Math.round((items.length - 1) * ${frac})));
    var tx = items[idx].querySelector('.ip-tx');
    var txt = tx ? tx.textContent.trim() : '';
    var t0 = performance.now();
    items[idx].click();
    var cost = performance.now() - t0;
    return JSON.stringify({ idx: idx, txt: txt, cost: cost });
  })()`).then((s) => JSON.parse(s))
}

/** 目标标题的视口顶偏移 + 当前高亮条目文本 + 阅读线上方最近标题（真值）。 */
async function probe(titleText) {
  return cdp.evalJs(`(function(){
    var sc = document.querySelector('.np-body');
    var sr = sc.getBoundingClientRect();
    var want = ${JSON.stringify('')} + ${JSON.stringify(titleText)};
    var hs = Array.from(sc.querySelectorAll('h1,h2,h3,h4,h5,h6'));
    var top = null;
    for (var i = 0; i < hs.length; i++) {
      if ((hs[i].textContent || '').trim() === want) { top = hs[i].getBoundingClientRect().top - sr.top; break; }
    }
    var best = null;
    for (var k = 0; k < hs.length; k++) {
      var t = hs[k].getBoundingClientRect().top - sr.top;
      if (t <= 8) best = (hs[k].textContent || '').trim(); else break;
    }
    var a = document.querySelector('.ip-ol.is-active');
    var act = a ? ((a.querySelector('.ip-tx')||{}).textContent || '').trim() : null;
    return JSON.stringify({ targetTop: top, active: act, truth: best, st: Math.round(sc.scrollTop) });
  })()`).then((s) => JSON.parse(s))
}

// ── 1/2：首跳（从 0 强制到 70%，这一次必然要付大部分布局成本）────────────
const c1 = await clickItem(0.7)
await sleep(450)
const p1 = await probe(c1.txt)
step('首跳落点：目标标题贴视口顶', p1.targetTop !== null && Math.abs(p1.targetTop) <= 2, j(p1))
step('首跳后高亮 = 目标条目', p1.active === c1.txt, `active=${p1.active} want=${c1.txt} cost=${c1.cost.toFixed(1)}ms`)

// ── 3/4：二次跳（回到 30%，区间已布局 ⇒ 应零强制成本）────────────────────
const c2 = await clickItem(0.3)
await sleep(450)
const p2 = await probe(c2.txt)
step('二次跳（向上）同步成本 < 20ms（修前每次 ~163ms）', c2.cost < 20, `cost=${c2.cost.toFixed(1)}ms`)
step('二次跳落点 + 高亮正确', p2.targetTop !== null && Math.abs(p2.targetTop) <= 2 && p2.active === c2.txt, j(p2))

// ── 5：渐进滚动，高亮跟随（真值 = 阅读线上方最近标题）──────────────────
let ok5 = 0
const seen = []
for (let s = 1; s <= 5; s += 1) {
  await cdp.evalJs(`(function(){
    var sc = document.querySelector('.np-body');
    sc.scrollTop = sc.scrollTop + 600;
  })()`)
  await sleep(260)
  const p = await probe('__none__')
  seen.push({ active: p.active, truth: p.truth })
  if (p.active && p.active === p.truth) ok5 += 1
}
step('渐进滚动：高亮与正文一致（≥4/5 档）', ok5 >= 4, `ok=${ok5}/5 ` + j(seen))

// ── 6：向下瞬移到未布局区（90%），高亮应自愈 ─────────────────────────────
await cdp.evalJs(`(function(){
  var sc = document.querySelector('.np-body');
  sc.scrollTop = (sc.scrollHeight - sc.clientHeight) * 0.9;
})()`)
await sleep(1200)
const p6 = await probe('__none__')
step('向下瞬移后高亮自愈到真值（孔洞修补生效）', !!p6.active && p6.active === p6.truth, j(p6))

// ── 7：无 console.error ────────────────────────────────────────────────
const errs = await cdp.evalJs('JSON.stringify(window.__errs)')
step('全程无 console.error', JSON.parse(errs).length === 0, errs)

await fetch(`${BASE}/api/notes/${uid}/permanent`, { method: 'DELETE', headers: H }).catch(() => {})
const pass = results.filter((r) => r.ok).length
console.log(`\nVERIFY_UI24 ${pass}/${results.length} 通过（视口 ${WIDTH}）`)

// 必须显式 close：launch() 返回的 chrome 子进程句柄会拉住 node 事件循环，
// 少了这一句脚本跑完也不退出（回归脚本会整体卡死在本条）。
cdp.close()
