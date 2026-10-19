// 第十轮验收：大纲不再空白 + 「预览中（只读）」/「已保存」居中于可见区。
//
// 判据（几何实测，不靠源码字符串）：
//   1. 信息面板的大纲渲染出条目（≥3 条），且面板内没有 console.error；
//   2. `.ro` 的中心 == 可见区中心（全展开 / 折叠左栏 / 沉浸 三种状态都要成立）；
//   3. `.st` 的中心 == 可见区中心（同上三种状态）；
//
// 可见区 = [盒子左缘, 视口右缘]（4.14.4 固定画布：盒子右缘那一截在屏幕外）。
// 折叠只改 transform，故三种状态下"标签中心 − 可见区中心"都应为 0（±2px）。
//
// 用法：node scripts/ui/acc-ui10.mjs --url=http://127.0.0.1:18080 --cookie=<token> --width=1280

import { launch, sleep } from './cdp.mjs'

const arg = (k, d) => {
  const hit = process.argv.find((a) => a.startsWith(`--${k}=`))
  return hit ? hit.slice(k.length + 3) : d
}
const BASE = arg('url', 'http://127.0.0.1:18080')
const COOKIE = arg('cookie', '')
const WIDTH = Number(arg('width', '1280'))
const HEIGHT = Number(arg('height', '900'))

const results = []
function step(name, ok, detail = '') {
  results.push({ name, ok })
  console.log(`${ok ? 'PASS' : 'FAIL'}  ${name}${detail ? '  [' + detail + ']' : ''}`)
}

// ── 造一篇带标题的笔记 ────────────────────────────────────────────────
const H = { 'Content-Type': 'application/json', 'X-Notes-Client': '1', Cookie: 'auth_token=' + COOKIE }
const created = await fetch(BASE + '/api/notes', {
  method: 'POST',
  headers: H,
  body: JSON.stringify({
    title: '[UI10] 大纲与居中验收',
    content: '# H1 一级标题\n\n正文一段。\n\n## H2 二级标题\n\n正文二段。\n\n### H3 三级标题\n\n正文三段。\n',
  }),
}).then((r) => r.json())
const uid = created?.data?.uid ?? created?.uid
console.log(`  造笔记 uid=${uid}`)

const cdp = await launch({ url: BASE, cookie: COOKIE })
await cdp.send('Runtime.enable')
await cdp.send('Emulation.setDeviceMetricsOverride', { width: WIDTH, height: HEIGHT, deviceScaleFactor: 1, mobile: false })

await cdp.send('Page.navigate', { url: `${BASE}/note/${uid}` })
/*
 * 钩子必须在**导航之后**注入：页面一换，上一轮的 `window.__errs` 与被打过补丁的
 * console.error 都没了（第一版把它写在 navigate 之前，读回来是 undefined）。
 *
 * 生产构建下 Vue 的 logError 不 rethrow，`.vue` 里的 ReferenceError 只进
 * console.error —— 这是唯一能抓到"组件被渲染成 <!---->"的办法。
 */
await cdp.evalJs(`window.__errs = []; const __oe = console.error; console.error = function(){ window.__errs.push(Array.prototype.slice.call(arguments).map(String).join(' ')); __oe.apply(console, arguments) }`)
for (let i = 0; i < 60; i += 1) {
  if (await cdp.evalJs('!!document.querySelector(".np-body, .cm-host")')) break
  await sleep(250)
}
await sleep(800)

// ── 1. 大纲 ───────────────────────────────────────────────────────────
await cdp.evalJs(`(function(){
  var b = Array.from(document.querySelectorAll('.dock-btn')).filter(function(x){ return /大纲/.test(x.getAttribute('aria-label')||'') })[0];
  if (b) b.click();
})()`)
await sleep(900)
const ol = await cdp.evalJs(`(function(){
  return {
    items: document.querySelectorAll('.ip-item').length,
    texts: Array.from(document.querySelectorAll('.ip-ol .ip-tx')).map(function(e){ return e.textContent }),
    empty: (document.querySelector('.ip-empty')||{}).textContent || null,
    hasIp: !!document.querySelector('.ip'),
  }
})()`)
step('信息面板渲染出 InfoPanel（.ip 存在）', ol.hasIp, `hasIp=${ol.hasIp}`)
step('大纲至少 3 条标题', ol.items >= 3, JSON.stringify(ol.texts))

// ── 2. 居中：三种折叠状态 ─────────────────────────────────────────────
async function centerOf(sel) {
  return cdp.evalJs(`(function(){
    var e = document.querySelector('${sel}');
    if (!e) return null;
    var r = e.getBoundingClientRect();
    var m = document.querySelector('.shell-main');
    var mr = m ? m.getBoundingClientRect() : null;
    var visL = mr ? mr.left : 0;
    var visC = (visL + window.innerWidth) / 2;
    return { center: (r.left + r.right) / 2, visCenter: visC, visL: visL, w: r.width };
  })()`)
}

async function state() {
  return cdp.evalJs(`document.querySelector('.shell').className`)
}

async function clickToggle(labelRe) {
  return cdp.evalJs(`(function(){
    var b = Array.from(document.querySelectorAll('button')).filter(function(x){
      var a = x.getAttribute('aria-label')||''; return ${labelRe}.test(a);
    })[0];
    if (!b) return 'none';
    b.click(); return 'ok';
  })()`)
}

const S = []
async function snap(tag) {
  const ro = await centerOf('.ro')
  const st = await centerOf('.st')
  S.push({ tag, ro, st })
}

await snap('全展开')

// 折叠左栏 + 中栏（"折叠侧边栏"按钮；折叠态的 aria-label 会变，按 class 选）
const collapsed = await cdp.evalJs(`document.querySelector('.shell').classList.contains('shell-collapsed')`)
await cdp.evalJs(`(function(){
  var b = Array.from(document.querySelectorAll('button')).filter(function(x){
    var a = x.getAttribute('aria-label')||'';
    return /折叠|展开/.test(a) && /侧边栏|侧栏|边栏/.test(a);
  })[0];
  if (b) b.click();
})()`)
await sleep(700)
await snap('折叠两栏')

// 沉浸模式
await cdp.evalJs(`(function(){
  var b = Array.from(document.querySelectorAll('button')).filter(function(x){
    var a = x.getAttribute('aria-label')||'';
    return /沉浸|专注|zen/i.test(a);
  })[0];
  if (b) b.click();
})()`)
await sleep(700)
await snap('沉浸模式')

for (const s of S) {
  for (const [k, label] of [['ro', '预览中（只读）'], ['st', '保存状态']]) {
    const v = s[k]
    if (!v) {
      step(`${s.tag}：${label} 存在且居中`, false, `元素缺失（${k}）`)
      continue
    }
    const d = Math.abs(v.center - v.visCenter)
    step(`${s.tag}：${label} 居中于可见区`, d <= 2, `Δ=${d.toFixed(1)}px  center=${v.center.toFixed(0)} visCenter=${v.visCenter.toFixed(0)}`)
  }
}

const captured = await cdp.evalJs(`(window.__errs || []).slice(0, 5)`)
step('全流程无 console.error', captured.length === 0, JSON.stringify(captured))

// ── 清场 ──────────────────────────────────────────────────────────────
await fetch(`${BASE}/api/notes/${uid}/permanent`, { method: 'DELETE', headers: H }).catch(() => {})
console.log(`  已清理 ${uid}`)

const fails = results.filter((r) => !r.ok)
console.log(`\nVERIFY_UI10 ${results.length - fails.length}/${results.length} 通过（视口 ${WIDTH}）`)
if (fails.length) console.log('FAILED: ' + fails.map((f) => f.name).join(' | '))
await cdp.close?.()
process.exitCode = fails.length ? 1 : 0
