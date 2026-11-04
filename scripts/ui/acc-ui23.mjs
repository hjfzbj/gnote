// 第三十一轮 · 专项判据（acc-ui23）：**长文大纲跳转一次到位** + **折叠时窄宽笔记区左移**。
//
// 来历（用户实测两问）：
//   ① 编辑态点大纲跳转有残影 / 抖屏 / 偶发要点两次；长文上下滚滚动条偶尔颤一下。
//      根因链：CM6 `measureTextSize` 只认纯 ASCII 行 ⇒ 中文长文高度模型系统性
//      低估约 1.6 倍 ⇒ `onScroll` 里同步 `view.measure()` 把视口摆进错误垫片
//      ⇒ 空白帧 + 多帧弹跳 + 偶发校正不完；内容盒总高一帧内摆动 ⇒ 滚动条颤。
//      修法：4000–20000 行长文排延迟精确化（循环 printing 全量测量至总高收敛），
//      收敛后 `pinContentHeight` 才写 `max-height` 封顶；跳转前未精确化则预精确化；
//      行数陡增或"视口外大字符变更"作废封顶资格（防裁正文）。
//   ② 第一 / 二栏折叠时，窄宽模式下笔记区如何动。用户算法：始终舒适宽（800），
//      达不到则全屏；达到则左移，使右缘贴信息面板左缘，最多贴死第三栏左缘。
//      本轮实证 + 修了两处：预留值与停靠区同源（原写死 348，实际已是 356 ⇒
//      折叠 / 沉浸态面板盖住正文右缘 8px）；左移补 160ms 过渡与画布平移同步
//      （原来是裸 margin-left，折叠瞬间先瞬跳 Δml 再随画布滑 —— 进沉浸模式
//      实测瞬跳 +452px、文本列闪出屏幕右缘 212px）。
//
// 判据（全部几何实测，不靠源码字符串）：
//   A 组长文跳转（14002 行，1600×900）：
//    1. 延迟精确化生效：`.cm-content` 出现 max-height（封顶资格的唯一来源）
//    2. 模型收敛：两次间隔测量总高一致
//    3. 首跳一次到位：scrollTop 写入 ≤2 次，下一 rAF 目标行 off=0
//    4. 首跳无空白帧：下一 rAF 视口内无 >2000px 垫片
//    5. 二次跳转零成本：仍 ≤2 次写入、off=0、无空白帧
//    6. 尾部可达：滚到底后末行在视口内（封顶不裁正文）
//    7. 视口外大变更立即作废封顶（max-height 清掉，不裁新内容）
//    8. 静默后重新精确化：max-height 恢复且总高收敛
//    9. 重精确化后无裁剪：滚到底 total ≤ maxH+16
//   B 组折叠左移（同笔记，1600 / 1300 / 1800 三档）：
//   10. 全展开 + 面板开：宽 = 800 舒适宽、贴死左边（钳制态，面板浮盖 —— 规范明许）
//   11. 折叠左栏 + 面板开：右缘与面板左缘重合（≤1px）
//   12. 沉浸 + 面板开：右缘与面板左缘重合（≤1px）
//   13. 面板开合不移动笔记区（常量预留，anti-jitter）
//   14. 窄宽各态间正文列宽恒 800（内容不重折行）
//   15. 折叠动画无瞬跳：状态切换后首个变化帧位移 ≤40px
//   16. 沉浸进入无瞬跳：同上（修复前实测 +452px）
//   17. 1300 档舒适宽达不到 ⇒ 笔记区取满可见宽（全屏语义）
//   18. 1800 档达到且有余 ⇒ 右缘贴面板左缘（≤1px）且宽恒 800
//   19. 全程无 console.error
//
// 前提：服务已在 18080 在服（DATA_DIR/PORT/COOKIE_SECURE 环境变量起的那只）。
// 用法：node scripts/ui/acc-ui23.mjs
import { launch, sleep } from './cdp.mjs'

const BASE = 'http://127.0.0.1:' + (process.env.ACC_PORT ?? '18080')
const PW = 'ui-pass-1234'
const WIDTH = 1600
const HEIGHT = 900
const CHAPTERS = 1000 // ≈14002 行，落在 EXACTIFY_MAX_LINES(20000) 内的长文档
const PASTE_REPEAT = 4000 // 视口外插入的巨段（无换行，≈132k 字符）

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

// 造一篇中文长文：每章 1 标题 + 6 个会折行的长段落（故意让 CM6 的行高估算失真）。
function makeDoc(chapters) {
  const para =
    '这是用来制造滚动的段落。为了让这一行足够长，这里刻意写得很长，长到在 800px 宽的正文列里会折行两三行，' +
    '从而让 CM6 的行高估算与实际渲染高度产生偏差，检验高度模型是否收敛。'
  const out = ['# 长文跳转与滚动诊断', '']
  for (let i = 1; i <= chapters; i += 1) {
    out.push('## 第 ' + i + ' 章 探针标题', '')
    for (let k = 0; k < 6; k += 1) out.push(para + '（第 ' + i + ' 章第 ' + k + ' 段）', '')
  }
  return out.join('\n')
}
const created = await fetch(BASE + '/api/notes', {
  method: 'POST',
  headers: H,
  body: JSON.stringify({ title: '[UI31] 长文跳转与折叠左移 ' + Date.now(), content: makeDoc(CHAPTERS) }),
}).then((r) => r.json())
const uid = created?.data?.uid ?? created?.uid
console.log('  uid=' + uid)

const cdp = await launch({ url: BASE, cookie: COOKIE, port: 9452, width: WIDTH, height: HEIGHT, hideScrollbars: false })
await cdp.setViewport(WIDTH, HEIGHT)
const ev = (s) => cdp.evalJs(s)
await cdp.send('Page.navigate', { url: BASE + '/note/' + uid })
// console.error 钩子（与各轮同口径：导航后立刻装）
await ev(`window.__errs = []; const __oe = console.error; console.error = function(){ window.__errs.push(Array.prototype.slice.call(arguments).map(String).join(' ')); __oe.apply(console, arguments) }`)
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
 * 打开笔记默认进**预览**，要先切编辑态才有 `.cm-scroller` / `.cm-content`。
 * Input 点击落在按钮中心，工具栏滚出可视区时会落空 ⇒ 编辑器没挂上，
 * A1 的轮询只会看到"没有 max-height"，后面 `__lab.state()` 再抛 TypeError。
 * 先保证进编辑态，进不去就把它写成一条 FAIL。
 */
async function ensureEditMode() {
  if (await ev("!!document.querySelector('.cm-content')")) return 'already'
  await clickPlain('[aria-label="编辑"]')
  for (let i = 0; i < 12; i += 1) {
    await sleep(250)
    if (await ev("!!document.querySelector('.cm-content')")) return 'input-click'
  }
  await ev(`(function(){var b=document.querySelector('[aria-label="编辑"]'); if(b) b.click(); return 1})()`)
  for (let i = 0; i < 12; i += 1) {
    await sleep(250)
    if (await ev("!!document.querySelector('.cm-content')")) return 'dom-click'
  }
  return 'failed'
}
const editMode = await ensureEditMode()
step('前置：切到编辑态（.cm-content 挂载）', editMode !== 'failed', editMode)

// ── 仪器：scrollTop 写入钩子 + 目标行偏移 + 空白帧 + 几何 ──────────────────
// 原型级钩子必须用 Object.defineProperty：scrollTop 是 Element.prototype 上的
// 访问器属性，直接赋值会以 this=Element.prototype 触发原生 setter 抛
// Illegal invocation（第三十一轮实测）。
await ev(`(function(){
  var sc=document.querySelector('.cm-scroller');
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
    blank:function(){
      var v=this.v(),c=v.contentDOM,sc=this.sc,sr=sc.getBoundingClientRect();
      for(var i=0;i<c.children.length;i++){var k=c.children[i];
        var r=k.getBoundingClientRect();
        if(r.height>2000 && r.bottom>sr.top && r.top<sr.bottom) return Math.round(r.height);
      }
      return 0;},
    state:function(){var v=this.v(),c=v.contentDOM;
      return {minH:c.style.minHeight,maxH:c.style.maxHeight,
        sh:Math.round(this.sc.scrollHeight),st:Math.round(this.sc.scrollTop),
        total:Math.round(v.viewState.contentHeight/v.viewState.scaleY),lines:v.state.doc.lines};},
    lastLineInView:function(){var v=this.v(),n=v.state.doc.lines-1;
      var els=v.contentDOM.querySelectorAll('.cm-line');
      for(var i=els.length-1;i>=0;i--){var el=els[i];try{
        if(v.state.doc.lineAt(v.posAtDOM(el,0)).number===n){
          var r=el.getBoundingClientRect(),sr=this.sc.getBoundingClientRect();
          return {inView:r.bottom>sr.top&&r.top<sr.bottom,
            bottomGap:Math.round(r.bottom-sr.bottom),vh:Math.round(sr.height)};}}catch(e){}}
      return null;},
    geo:function(){
      var q=function(s){return document.querySelector(s)};
      var rect=function(el){if(!el)return null;var b=el.getBoundingClientRect();return {l:Math.round(b.left),r:Math.round(b.right),w:Math.round(b.width)}};
      var shell=q('.shell'),sm=q('.shell-main'),bm=q('.body-main'),pz=q('.panel-zone'),cm=q('.cm-host');
      var cs=bm?getComputedStyle(bm):null;
      return {rail:shell?getComputedStyle(shell).getPropertyValue('--rail-shift').trim():'',
        bm:rect(bm),pz:rect(pz),cm:rect(cm),
        ml:cs?cs.marginLeft:'',grow:cs?cs.flexGrow:'',
        overlap:(bm&&pz)?Math.round(bm.getBoundingClientRect().right-pz.getBoundingClientRect().left):null};}
  };
  var d=Object.getOwnPropertyDescriptor(Element.prototype,'scrollTop');
  Object.defineProperty(Element.prototype,'scrollTop',{configurable:true,
    get:function(){return d.get.call(this)},
    set:function(x){
      d.set.call(this,x);
      if(this.classList&&this.classList.contains('cm-scroller')&&window.__lab)
        window.__lab.writes.push({t:Math.round(performance.now()),v:Math.round(d.get.call(this))});
    }});
  return 1;
})()`)

// ── A 组：长文跳转 ────────────────────────────────────────────────────────
// 等延迟精确化跑完（900ms 延迟 + 700ms 静默 + 测量），轮询 max-height 出现
let maxH = ''
let sawCm = false
for (let i = 0; i < 40; i++) {
  const probe = await ev(
    "(function(){var c=document.querySelector('.cm-content');return {mh:c?c.style.maxHeight:'', cm:!!c, host:!!document.querySelector('.cm-host'), np:!!document.querySelector('.np-body'), editing:!!document.querySelector('.tb-save')}})()",
  )
  if (probe?.cm) sawCm = true
  maxH = probe?.mh ?? ''
  if (maxH) break
  if (i === 39) {
    // 空 maxH 有两种成因：①编辑器在但没拿到封顶资格；②编辑器根本没挂上（预览态）。
    // 二者的处理完全不同，所以把当时的 DOM 形态打出来。
    console.log('  诊断（A1 轮询结束）: ' + JSON.stringify(probe))
  }
  await sleep(300)
}
step('A1 延迟精确化生效：长文封顶资格被授予（max-height 出现）', !!maxH, `maxH=${maxH} 编辑器已挂载=${sawCm}`)

// 取状态一律走这个包装：`.cm-content` 不在（预览态/编辑器没挂上）时
// `__lab.state()` 会抛 TypeError 把整份脚本打断，于是后面十几条判据
// 全部不执行、报告里只剩一个"崩了"。让它返回 null，失败落在判据里。
const labState = () => ev('(function(){try{return window.__lab.state()}catch(e){return null}})()')
const st1 = await labState()
await sleep(2200)
const st2 = await labState()
step('A2 模型收敛：两次间隔测量总高一致',
  !!st1 && !!st2 && Math.abs(st1.total - st2.total) < 2 && st1.lines > 10000,
  `lines=${st1.lines} total ${st1.total}→${st2.total}`)

await clickPlain('[aria-label="信息面板"]')
await sleep(500)
const ol = await ev("Array.prototype.map.call(document.querySelectorAll('.ip-ol[data-line]'),function(b){return +b.getAttribute('data-line')})")
if (!ol || ol.length < 4) { console.log('FAIL 大纲条目不足'); process.exit(1) }
const t1 = ol[Math.floor(ol.length * 0.7)]
const t2 = ol[Math.floor(ol.length * 0.35)]

await ev('(function(){window.__lab.writes=[];return 1})()')
const c0 = Date.now()
await clickOutline(t1)
const dt = Date.now() - c0
const j1 = await ev('(function(){return {writes:window.__lab.writes.length,st:Math.round(window.__lab.sc.scrollTop)}})()')
const f1 = await ev(`(function(){var L=window.__lab,v=L.v();
  return new Promise(function(res){requestAnimationFrame(function(){
    res({off:L.off(v.state.doc.line(${t1}).from),blank:L.blank()})})})})()`)
step('A3 首跳一次到位：scrollTop 写入 ≤2 次且下一 rAF 目标行 off=0',
  j1.writes <= 2 && f1.off === 0, `line=${t1} click=${dt}ms writes=${j1.writes} off=${f1.off}`)
step('A4 首跳无空白帧（视口内无巨型垫片）', f1.blank === 0, `blank=${f1.blank}`)

await ev('(function(){window.__lab.writes=[];return 1})()')
await clickOutline(t2)
const j2 = await ev('(function(){return {writes:window.__lab.writes.length}})()')
const f2 = await ev(`(function(){var L=window.__lab,v=L.v();
  return new Promise(function(res){requestAnimationFrame(function(){
    res({off:L.off(v.state.doc.line(${t2}).from),blank:L.blank()})})})})()`)
step('A5 二次跳转零成本：仍 ≤2 次写入、off=0、无空白帧',
  j2.writes <= 2 && f2.off === 0 && f2.blank === 0, `line=${t2} writes=${j2.writes} off=${f2.off} blank=${f2.blank}`)

// 尾部可达：滚到底，末行必须可见（max-height 封顶若偏小会裁掉文末）
await ev("(function(){var s=window.__lab.sc;s.scrollTop=s.scrollHeight;return 1})()")
await sleep(900)
const tail = await ev('(function(){return window.__lab.lastLineInView()})()')
step('A6 尾部可达：滚到底后末行在视口内（封顶不裁正文）',
  !!tail && tail.inView, `lastLine=${JSON.stringify(tail)}`)

// 视口外大变更：滚回顶部，在文末插一大段无换行文本（重做 / 程序插入的最坏情况）
await ev("(function(){window.__lab.sc.scrollTop=0;return 1})()")
await sleep(300)
await ev(`(function(){
  var v=window.__lab.v(), doc=v.state.doc;
  var s=''; for(var i=0;i<${PASTE_REPEAT};i++) s+='这是一段没有换行的粘贴内容，用来模拟重做或程序插入在视口外新增的高度。';
  v.dispatch({changes:{from:doc.length,insert:s}});
  return 1;
})()`)
await sleep(300)
const justAfter = (await labState())?.maxH ?? ''
step('A7 视口外大变更立即作废封顶（max-height 清掉，不可能裁新内容）', justAfter === '', 'maxH=' + JSON.stringify(justAfter))

let restored = ''
for (let i = 0; i < 40; i++) {
  restored = await ev("(function(){var c=document.querySelector('.cm-content');return c?c.style.maxHeight:''})()")
  if (restored) break
  await sleep(300)
}
const st3 = await labState()
step('A8 静默后重新精确化：max-height 恢复且总高收敛',
  !!restored && st3.total > st2.total, `maxH=${restored} total ${st2.total}→${st3.total}`)

await ev("(function(){var s=window.__lab.sc;s.scrollTop=s.scrollHeight;return 1})()")
await sleep(1000)
const st4 = await labState()
const maxHpx = parseFloat((st4.maxH || '0').replace('px', ''))
step('A9 重精确化后无裁剪：滚到底 total ≤ maxH+16',
  maxHpx > 0 && st4.total <= maxHpx + 16, `total=${st4.total} maxH=${st4.maxH}`)

// ── B 组：折叠左移 ────────────────────────────────────────────────────────
const G = () => ev('(function(){return window.__lab.geo()})()')
const gExp = await G()
step('B1 全展开+面板开：宽=800 舒适宽、贴死左边（钳制态，面板浮盖属规范明许）',
  gExp.bm.w === 800 && gExp.ml === '0px' && gExp.overlap > 100,
  `bm=${gExp.bm.l}..${gExp.bm.r} ml=${gExp.ml} overlap=${gExp.overlap}`)

// 面板开合不移动（常量预留 anti-jitter）：记录 → 关 → 比 → 开
await clickPlain('[aria-label="信息面板"]')
await sleep(600)
const gClosed = await G()
await clickPlain('[aria-label="信息面板"]')
await sleep(600)
const gReopened = await G()
step('B2 面板开合不移动笔记区（常量预留，开合不跳）',
  gClosed.bm.l === gExp.bm.l && gReopened.bm.l === gExp.bm.l,
  `closed.l=${gClosed.bm.l} reopened.l=${gReopened.bm.l}`)

await clickPlain('[aria-label="折叠侧边栏（只留图标）"]')
await sleep(600)
const gCol = await G()
step('B3 折叠左栏+面板开：笔记区右缘与面板左缘重合（≤1px）',
  gCol.bm.w === 800 && Math.abs(gCol.overlap) <= 1,
  `bm=${gCol.bm.l}..${gCol.bm.r} pz.l=${gCol.pz.l} overlap=${gCol.overlap} ml=${gCol.ml}`)

await clickPlain('[aria-label="展开侧边栏（显示文字）"]')
await sleep(600)
/*
 * 按**前缀**找按钮：沉浸模式的无障碍名从"只显示笔记"改成了"只显示内容区"，
 * 精确等值匹配会点空 ⇒ 状态没切、几何断言却照常跑，报出来像"面板压住正文"。
 * 这类"名字补了说明"的改动不该让判据失效。
 */
async function clickByLabel(reSource) {
  const hit = await ev(`(function(){
    var re = new RegExp(${JSON.stringify(reSource)})
    var b = Array.from(document.querySelectorAll('button')).filter(function (x) {
      return re.test(x.getAttribute('aria-label') || '')
    })[0]
    if (!b) return ''
    b.click(); return b.getAttribute('aria-label')
  })()`)
  await sleep(600)
  return hit
}
const zenLabel = await clickByLabel('沉浸模式')
step('B0 沉浸模式可进入（按前缀匹配无障碍名）', /沉浸/.test(zenLabel), `label=${zenLabel}`)
const gZen = await G()
step('B4 沉浸+面板开：笔记区右缘与面板左缘重合（≤1px）',
  gZen.bm.w === 800 && Math.abs(gZen.overlap) <= 1,
  `bm=${gZen.bm.l}..${gZen.bm.r} pz.l=${gZen.pz.l} overlap=${gZen.overlap}`)

step('B5 窄宽各态正文列宽恒 800（折叠不重折行、不重排内容）',
  gExp.cm.w === 800 && gCol.cm.w === 800 && gZen.cm.w === 800,
  `cmHost.w=${gExp.cm.w}/${gCol.cm.w}/${gZen.cm.w} grow=${gExp.grow}`)

await clickPlain('[aria-label="退出沉浸模式，恢复侧边栏与列表"]')
await sleep(600)

// ── 动画无瞬跳（关掉 reduced-motion 让 160ms 过渡真实播放）──────────────
await cdp.send('Emulation.setEmulatedMedia', {
  features: [{ name: 'prefers-reduced-motion', value: 'no-preference' }],
})
const SAMPLER = `(function(){
  window.__anim={on:true,t0:performance.now(),s:[]};
  function sample(){
    if(!window.__anim.on)return;
    var bm=document.querySelector('.body-main');
    window.__anim.s.push({t:Math.round(performance.now()-window.__anim.t0),
      bm:bm?Math.round(bm.getBoundingClientRect().left):null});
    requestAnimationFrame(sample);
  }
  requestAnimationFrame(sample);
  return 1;
})()`
async function firstFrameDelta(btn) {
  await ev(SAMPLER)
  await sleep(120)
  await clickPlain(btn)
  await sleep(450)
  const s = await ev('(function(){window.__anim.on=false;return window.__anim.s})()')
  if (!s || s.length < 3) return { delta: 999, n: s ? s.length : 0 }
  const first = s[0].bm
  const changed = s.find((x) => x.bm !== first)
  return { delta: changed ? changed.bm - first : 0, n: s.length, first, changed: changed ? changed.bm : first }
}
const animCol = await firstFrameDelta('[aria-label="折叠侧边栏（只留图标）"]')
step('B6 折叠动画无瞬跳：切换后首个变化帧位移 ≤40px',
  Math.abs(animCol.delta) <= 40, JSON.stringify(animCol))
await clickPlain('[aria-label="展开侧边栏（显示文字）"]')
await sleep(500)
const animZen = await firstFrameDelta('[aria-label="沉浸模式：只显示笔记"]')
step('B7 沉浸进入无瞬跳：首个变化帧位移 ≤40px（修复前实测 +452px）',
  Math.abs(animZen.delta) <= 40, JSON.stringify(animZen))
await clickPlain('[aria-label="退出沉浸模式，恢复侧边栏与列表"]')
await sleep(600)

// ── 边界档：1300（舒适宽达不到）与 1800（达到且有余）────────────────────
/*
 * 量之前先把侧栏**显式**摆到展开态：B6/B7 在动画档来回切过折叠与沉浸，
 * 走到这里的折叠状态取决于前面的点击是否都命中（沉浸按钮名换代时就会变），
 * 旧判据直接把"1300 − 560"写进期望，状态一漂就报"正文列宽不对"。
 */
await ev(`(function(){
  var sh = document.querySelector('.shell')
  if (!sh || !sh.classList.contains('shell-collapsed')) return 0
  var b = document.querySelector('[aria-label="展开侧边栏（显示文字）"]')
  if (b) b.click(); return 1
})()`)
await sleep(800)
await cdp.setViewport(1300, HEIGHT)
await sleep(900)
const g1300 = await G()
const avail1300 = g1300.pz ? g1300.pz.l - g1300.bm.l : 0
step('B8 1300 档：正文列 = min(可用宽, 上限 800)，且右缘不越出面板区',
  Math.abs(g1300.bm.w - Math.min(avail1300, 800)) <= 1 && g1300.bm.r <= g1300.pz.l + 1,
  `bm=${g1300.bm.l}..${g1300.bm.r} w=${g1300.bm.w} pz.l=${g1300.pz.l} 可用≈${avail1300}`)

await cdp.setViewport(1800, HEIGHT)
await sleep(900)
const g1800 = await G()
step('B9 1800 档达到且有余 ⇒ 右缘贴面板左缘（≤1px）且宽恒 800',
  g1800.bm.w === 800 && Math.abs(g1800.overlap) <= 1,
  `bm=${g1800.bm.l}..${g1800.bm.r} pz.l=${g1800.pz.l} overlap=${g1800.overlap} ml=${g1800.ml}`)

const errs = await ev('window.__errs ? window.__errs.length : -1')
step('B10 全程无 console.error', errs === 0, `errs=${errs}`)

const pass = results.filter((r) => r.ok).length
console.log(`\n合计：${pass}/${results.length} 通过`)
// 自清场（判据纪律）。端点只有 /trash 与 /permanent —— 裸 DELETE 会 404 且留库。
await fetch(BASE + '/api/notes/' + uid + '/trash', { method: 'PUT', headers: H })
await fetch(BASE + '/api/notes/' + uid + '/permanent', { method: 'DELETE', headers: H })
await cdp.close()
process.exit(results.every((r) => r.ok) ? 0 : 1)
