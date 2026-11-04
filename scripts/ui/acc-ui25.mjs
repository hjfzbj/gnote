// 第三十三轮 · 专项判据（acc-ui25）：**编辑态大纲跳转的方向性对称**
//
// 来历（用户实测原话）：
//   "编辑态下，大纲条目依次从下往上点击时，无问题……但是如若大纲条目从上往下
//    点击，跳转时有明显的正文抖动，残影问题。"
// 根因（代码级定位）：
//   向下跳时目标在下 ⇒ 首写紧跟 CM6 视口切换，内容盒在中间态瞬时塌陷 ⇒
//   ① 浏览器把 scrollTop 钳回新 max；② CM6 粘底拽移（scroll.scrollTop =
//      scroll.scrollHeight）。两者都**改变 scrollTop 但不是用户干的**，而
//      settle 的旧闸门是"scrollTop 偏离上一拍写入 > 1px 就中止"⇒ 第一拍就收手，
//      校正永不发生（表现为抖动、残影、偶尔要点两次）。向上跳时 scrollTop 变小、
//      离底部远，两条机制都不触发，所以"从下往上点"干净。
//   修法：闸门改**用户输入驱动**（pointerdown/wheel/touchstart/keydown 发生才中止），
//   并把首写钳制检测改为**读回**（引擎钳制也能被发现，放行三屏闸门）。
//
// 判据（全部几何/采样实测）：
//   1. 从上往下依次点 5 条：每次下一 rAF 目标行 off=0
//   2. 从下往上依次点 5 条：同上
//   3. 两个方向的落点**静置后漂移** ≤ 2px（抖动/残影的量化代理）
//   4. 单次跳转的 scrollTop 写入 ≤ 4 次（收敛而非反复弹跳）
//   5. 全程无 console.error
//
// 前提：服务已在服（`ACC_PORT`，默认 18081）
// 用法：node scripts/ui/acc-ui25.mjs
import { launch, sleep } from './cdp.mjs'

const BASE = 'http://127.0.0.1:' + (process.env.ACC_PORT ?? '18081')
const PW = 'ui-pass-1234'
const WIDTH = 1600
const HEIGHT = 900
const CHAPTERS = 600 // ≈ 4200 行，落在 WARMUP_MAX_LINES(4000) 之上 ⇒ 走延迟精确化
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

function makeDoc(chapters) {
  const para =
    '这是用来制造滚动的段落。为了让这一行足够长，这里刻意写得很长，长到在 800px 宽的正文列里会折行两三行，' +
    '从而让 CM6 的行高估算与实际渲染高度产生偏差，检验高度模型是否收敛、跳转是否一次到位。'
  const out = ['# 方向性对称探针', '']
  for (let i = 1; i <= chapters; i += 1) {
    out.push(`## 第 ${i} 章探针`, '')
    for (let k = 0; k < 6; k += 1) out.push(`${para}（第 ${i} 章第 ${k} 段）`, '')
  }
  return out.join('\n')
}

const created = await fetch(BASE + '/api/notes', {
  method: 'POST',
  headers: H,
  body: JSON.stringify({ title: '[UI32] 跳转方向性 ' + Date.now(), content: makeDoc(CHAPTERS) }),
}).then((r) => r.json())
const uid = created?.data?.uid ?? created?.uid
console.log('  uid=' + uid)

const cdp = await launch({ url: BASE, cookie: COOKIE, port: 9464, width: WIDTH, height: HEIGHT, hideScrollbars: false })
await cdp.setViewport(WIDTH, HEIGHT)
const ev = (s) => cdp.evalJs(s)
await cdp.send('Page.navigate', { url: BASE + '/note/' + uid })
await ev(
  `window.__errs = []; (function(){ var oe = console.error; console.error = function(){ window.__errs.push(Array.prototype.slice.call(arguments).map(String).join(' ')); oe.apply(console, arguments) } })()`,
)
await sleep(2600)

async function clickPlain(sel) {
  const r = await ev(
    "(function(){var e=document.querySelector(" + JSON.stringify(sel) + ");if(!e)return null;var b=e.getBoundingClientRect();if(b.width===0||b.height===0)return null;return {x:b.left+b.width/2,y:b.top+b.height/2}})()",
  )
  if (!r) return false
  await cdp.send('Input.dispatchMouseEvent', { type: 'mousePressed', x: r.x, y: r.y, button: 'left', clickCount: 1 })
  await cdp.send('Input.dispatchMouseEvent', { type: 'mouseReleased', x: r.x, y: r.y, button: 'left', clickCount: 1 })
  return true
}
async function clickOutline(line) {
  const sel = '.ip-ol[data-line="' + line + '"]'
  await ev("(function(){var e=document.querySelector(" + JSON.stringify(sel) + ");if(e)e.scrollIntoView({block:'center'});return 1})()")
  await sleep(150)
  return clickPlain(sel)
}

/*
 * 打开笔记默认进**预览**（第六十九轮的决策），要先切编辑态才有 `.cm-scroller`。
 * `Input.dispatchMouseEvent` 打在按钮中心，工具栏若滚出可视区就落空 —— 于是
 * 编辑器从未挂上，HOOK 返回 0，`__lab` 不存在，后面的 `lines()` 直接抛
 * "Cannot read properties of undefined" 把整份脚本打断。补一次 DOM 点击兜底，
 * 并把"有没有进编辑态"写成判据，失败时看得见原因。
 */
async function ensureEditMode() {
  if (await ev("!!document.querySelector('.cm-scroller')")) return 'already'
  await clickPlain('[aria-label="编辑"]')
  for (let i = 0; i < 12; i += 1) {
    await sleep(250)
    if (await ev("!!document.querySelector('.cm-scroller')")) return 'input-click'
  }
  await ev(`(function(){var b=document.querySelector('[aria-label="编辑"]'); if(b) b.click(); return 1})()`)
  for (let i = 0; i < 12; i += 1) {
    await sleep(250)
    if (await ev("!!document.querySelector('.cm-scroller')")) return 'dom-click'
  }
  return 'failed'
}
const editMode = await ensureEditMode()
step('前置：切到编辑态（.cm-scroller 挂载）', editMode !== 'failed', editMode)
if (editMode === 'failed') {
  console.log('诊断：' + JSON.stringify(await ev(`(function(){
    return { cmHost:!!document.querySelector('.cm-host'), np:!!document.querySelector('.np-body'),
             editBtn:!!document.querySelector('[aria-label="编辑"]'), url:location.pathname } })()`)))
}

// 仪器：scrollTop 写入钩子（原型级，必须 defineProperty）+ 目标行偏移
const HOOK = `(function(){
  var sc=document.querySelector('.cm-scroller');
  if(!sc) return 0;
  window.__lab={
    v:function(){return document.querySelector('.cm-content').cmTile.view},
    sc:sc,
    writes:[],
    off:function(pos){var v=this.v(),want=v.state.doc.lineAt(pos).number;
      var ls=v.contentDOM.querySelectorAll('.cm-line');
      for(var i=0;i<ls.length;i++){var el=ls[i];try{
        if(v.state.doc.lineAt(v.posAtDOM(el,0)).number===want)
          return Math.round(el.getBoundingClientRect().top-sc.getBoundingClientRect().top);
      }catch(e){}}
      return null;},
    st:function(){return Math.round(sc.scrollTop)},
    lines:function(){return this.v().state.doc.lines}
  };
  var d=Object.getOwnPropertyDescriptor(Element.prototype,'scrollTop');
  Object.defineProperty(Element.prototype,'scrollTop',{configurable:true,
    get:function(){return d.get.call(this)},
    set:function(x){ d.set.call(this,x);
      if(this.classList&&this.classList.contains('cm-scroller')&&window.__lab)
        window.__lab.writes.push({t:Math.round(performance.now()),v:Math.round(d.get.call(this))});
    }});
  return 1;
})()`
const ERRS = `window.__errs = []; (function(){ var oe = console.error; console.error = function(){ window.__errs.push(Array.prototype.slice.call(arguments).map(String).join(' ')); oe.apply(console, arguments) } })()`
await ev(HOOK)

const lines = await ev('(function(){return window.__lab.lines()})()')
console.log('  行数=' + lines)

// 等延迟精确化（900ms 延迟 + 700ms 静默 + 全量测量）跑完
let maxH = ''
for (let i = 0; i < 40; i += 1) {
  maxH = await ev("(function(){var c=document.querySelector('.cm-content');return c?c.style.maxHeight:''})()")
  if (maxH) break
  await sleep(300)
}
step('前置：长文精确化完成（max-height 出现）', !!maxH, 'maxH=' + maxH)

await clickPlain('[aria-label="信息面板"]')
await sleep(400)
const ol = await ev(
  "Array.prototype.map.call(document.querySelectorAll('.ip-ol[data-line]'),function(b){return +b.getAttribute('data-line')})",
)
if (!ol || ol.length < 12) {
  console.log('FAIL 大纲条目不足: ' + (ol ? ol.length : 'null'))
  process.exit(1)
}

/** 点一条，量下一 rAF 的 off、写入次数、以及 400ms 后是否漂移。 */
async function jump(line) {
  await ev('(function(){window.__lab.writes=[];return 1})()')
  const clicked = await clickOutline(line)
  if (!clicked) return { clicked: false }
  const f = await ev(`(function(){var L=window.__lab,v=L.v();
    return new Promise(function(res){requestAnimationFrame(function(){requestAnimationFrame(function(){
      res({off:L.off(v.state.doc.line(${line}).from),st:L.st(),writes:L.writes.length});
    })})})})()`)
  const s1 = await ev('(function(){return window.__lab.st()})()')
  await sleep(420)
  const s2 = await ev('(function(){return window.__lab.st()})()')
  await sleep(220)
  const s3 = await ev('(function(){return window.__lab.st()})()')
  return { clicked: true, off: f.off, writes: f.writes, drift: Math.max(Math.abs(s2 - s1), Math.abs(s3 - s1)) }
}

// ── 1/3/4：从上往下依次点（用户报的问题方向）────────────────────────────
const down = []
for (const frac of [0.08, 0.22, 0.36, 0.5, 0.64, 0.78]) {
  const ln = ol[Math.max(0, Math.min(ol.length - 1, Math.round(ol.length * frac)))]
  const r = await jump(ln)
  down.push({ line: ln, ...r })
}
const downOk = down.filter((r) => r.clicked && r.off === 0).length
const downDrift = Math.max(...down.map((r) => r.drift ?? 0))
const downWrites = Math.max(...down.map((r) => r.writes ?? 99))
step('从上往下依次点击：每次落点 off=0', downOk === down.length, j(down.map((r) => ({ l: r.line, off: r.off, w: r.writes }))))
step('从上往下：落点静置后不漂移（≤2px）', downDrift <= 2, `drift=${downDrift}px`)
step('从上往下：单次跳转写入 ≤4 次（收敛不弹跳）', downWrites <= 4, `writes=${downWrites}`)

// ── 2/3/4：从下往上依次点（用户说没问题的方向，作为对照）─────────────────
const up = []
for (const frac of [0.7, 0.55, 0.4, 0.25, 0.1]) {
  const ln = ol[Math.max(0, Math.min(ol.length - 1, Math.round(ol.length * frac)))]
  const r = await jump(ln)
  up.push({ line: ln, ...r })
}
const upOk = up.filter((r) => r.clicked && r.off === 0).length
const upDrift = Math.max(...up.map((r) => r.drift ?? 0))
step('从下往上依次点击：每次落点 off=0', upOk === up.length, j(up.map((r) => ({ l: r.line, off: r.off }))))
step('从下往上：落点静置后不漂移（≤2px）', upDrift <= 2, `drift=${upDrift}px`)

// ── 6：**冷启动首跳**（延迟精确化 900ms 还没到点就点条目）─────────────────
// 这是用户真实操作的时序：打开笔记 → 直接在大纲里点一条 → 正文应该一次到位。
const errsWarm = JSON.parse(await ev('JSON.stringify(window.__errs)'))
await cdp.send('Page.navigate', { url: `${BASE}/note/${uid}?mode=edit` })
for (let i = 0; i < 60; i += 1) {
  if (await ev('!!document.querySelector(".cm-scroller")')) break
  await sleep(60)
}
await ev(ERRS)
await ev(HOOK)
await sleep(150)
const olCold = await ev(
  "Array.prototype.map.call(document.querySelectorAll('.ip-ol[data-line]'),function(b){return +b.getAttribute('data-line')})",
)
let cold = { clicked: false }
if (olCold && olCold.length > 2) {
  const ln = olCold[Math.round(olCold.length * 0.75)]
  cold = await jump(ln)
} 
step('冷启动首跳（先点大纲、后精确化）：落点 off=0 且不漂移', cold.clicked && cold.off === 0 && cold.drift <= 2, j(cold))

// ── 5：无 console.error ─────────────────────────────────────────────────
const errsCold = JSON.parse(await ev('JSON.stringify(window.__errs)'))
const errsAll = errsWarm.concat(errsCold)
step('全程无 console.error', errsAll.length === 0, j(errsAll))

await fetch(`${BASE}/api/notes/${uid}/permanent`, { method: 'DELETE', headers: H }).catch(() => {})
const pass = results.filter((r) => r.ok).length
console.log(`\nVERIFY_UI25 ${pass}/${results.length} 通过（视口 ${WIDTH}）`)

// 必须显式 close：chrome 子进程句柄会拉住 node 事件循环，少了这句回归脚本会卡死。
cdp.close()
