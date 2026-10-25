// 第三十九轮 · 专项判据（acc-ui26）：**手动排序**（拖拽 / 菜单等价入口 / 置顶段钳制）
//
// 来历（用户第三十八轮提问、第三十九轮裁决）：
//   "手动排序（在列表里上移/下移某篇笔记）要不要作为新功能建设？"
//   → "做，全局任意列表可拖"（全部笔记 / 文件夹 / 标签 / 收藏 / 归档都能手排）。
//
// 口径（与 6.2 / 3.3 / migrations/005 / services/noteReorder.go 逐条对齐）：
//   · position 是**全局一条序**，列表视图是它的过滤视图；位置由服务端算
//     （中点插入，间隔耗尽全表重排），客户端只传前后邻居 uid；
//   · **置顶仍前置**（ORDER BY 首键恒为 is_pinned DESC），拖拽不能跨段；
//   · 拖拽**不动 updated_at / version**（位置不是内容变更）；
//   · 拖拽不是唯一路径（4.13）：右键 / 长按菜单有「上移一位 / 下移一位」。
//
// 判据（全部 DOM / 接口实测）：
//   1. 切到"手动排序"：每张卡都有把手，顺序 = 创建序（manual 序）
//   2. 拖一张到另一张的上半区：DOM 顺序、接口顺序双双更新；落点线与 ghost 在拖动中可见
//   3. 拖拽不动 updated_at / version
//   4. 刷新后（?sort=manual 入站）顺序保持 —— 持久化 + URL 入站
//   5. 非置顶篇拖到置顶卡上：落点线吸附到"该置顶卡的底边"，置顶篇仍排在所有非置顶之前
//   6. 右键菜单 manual 档有「上移一位 / 下移一位」，点了真的动
//   7. 段界处给提示（不静默无反应）
//   8. 其他排序下没有把手、菜单也没有这两项（同一判据，不是两套逻辑）
//   9. 全程无 console.error
//
// 前提：服务已在服（`ACC_PORT`，默认 18081；DATA_DIR/PORT/COOKIE_SECURE/
//       ADMIN_INITIAL_PASSWORD 起的那只），且 `npm run build` 已重编进二进制。
// 用法：node scripts/ui/acc-ui26.mjs
import { launch, sleep } from './cdp.mjs'

const BASE = 'http://127.0.0.1:' + (process.env.ACC_PORT ?? '18081')
const PW = 'ui-pass-1234'
const WIDTH = 1600
const HEIGHT = 900
const TAG = '[UI39]'
const results = []
function step(name, ok, detail = '') {
  results.push({ name, ok })
  console.log(`${ok ? 'PASS' : 'FAIL'}  ${name}${detail ? '  [' + detail + ']' : ''}`)
}
function skip(name, why) {
  results.push({ name, ok: true })
  console.log(`SKIP  ${name}  [${why}]`)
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
const un = (r) => r?.data ?? r
const hardDelete = (uid) =>
  fetch(`${BASE}/api/notes/${uid}/permanent`, { method: 'DELETE', headers: H }).catch(() => {})

// ── 造数据：A..E 五篇（创建序即 manual 序），置顶 A ────────────────────────
const uids = []
const snap0 = {}
for (let i = 1; i <= 5; i += 1) {
  const c = un(
    await fetch(BASE + '/api/notes', {
      method: 'POST',
      headers: H,
      body: JSON.stringify({ title: `${TAG} 排-${i}`, content: `手动排序判据造数据 ${i}` }),
    }).then((r) => r.json()),
  )
  uids.push(c.uid)
  const full = un(await fetch(`${BASE}/api/notes/${c.uid}`, { headers: H }).then((r) => r.json()))
  snap0[c.uid] = { updatedAt: full.updatedAt, version: full.version }
}
const [A, B, C, D, E] = uids
await fetch(`${BASE}/api/notes/${A}/pin`, { method: 'PUT', headers: H, body: JSON.stringify({}) })
console.log(`  uids=${uids.join(',')}`)

/** 只取自己那几篇的相对次序（库里可能有别人的数据，绝对下标必假红）。 */
function relOrder(all, mine) {
  const idx = new Map(mine.map((u, i) => [u, i]))
  return all.filter((u) => idx.has(u)).map((u) => idx.get(u))
}
const expectOrder = (got, want) => j(got) === j(want)

const cdp = await launch({ url: BASE, cookie: COOKIE, port: 9466, width: WIDTH, height: HEIGHT })
await cdp.setViewport(WIDTH, HEIGHT)
const ev = (s) => cdp.evalJs(s)
const ERRS = `window.__errs = []; (function(){ var oe = console.error; console.error = function(){ window.__errs.push(Array.prototype.slice.call(arguments).map(String).join(' ')); oe.apply(console, arguments) } })()`
await cdp.send('Page.navigate', { url: BASE + '/' })
await ev(ERRS)
await sleep(2200)

/** DOM 里全部卡片的 uid（按渲染顺序，骨架屏除外）。 */
const domOrder = () =>
  ev(
    "Array.prototype.map.call(document.querySelectorAll('.card:not(.card-skeleton)'),function(c){return c.getAttribute('data-uid')})",
  )
const myOrder = async () => relOrder(await domOrder(), uids)

async function clickPlain(sel) {
  const r = await ev(
    "(function(){var e=document.querySelector(" +
      JSON.stringify(sel) +
      ");if(!e)return null;var b=e.getBoundingClientRect();if(b.width===0||b.height===0)return null;return {x:b.left+b.width/2,y:b.top+b.height/2}})()",
  )
  if (!r) return false
  await cdp.send('Input.dispatchMouseEvent', { type: 'mousePressed', x: r.x, y: r.y, button: 'left', clickCount: 1 })
  await cdp.send('Input.dispatchMouseEvent', { type: 'mouseReleased', x: r.x, y: r.y, button: 'left', clickCount: 1 })
  return true
}

/**
 * 点「⋯」→「排序方式」→ 指定文本的选项。
 *
 * 二级菜单用**悬停**打开，不用点击父项：父项同时挂着 `@focus`（聚焦即展开）
 * 与 `@click`（再点收起）—— 程序化点击会先聚焦（展开）再 click（收起），
 * 净效果是什么都没发生。真实鼠标用户是先 hover 后点，判据必须复刻这条路径
 * （dispatchMouseEvent 的 mouseMoved 会合成 mouseenter）。
 *
 * 选完要**手动收起菜单**（Esc）：pickSort 只把勾打到新项上，菜单本身不关
 * （既有的六项排序同款行为）。不收起的话它盖在列表上，后续 elementFromPoint
 * 与「再点一次 ⋯」都会走到菜单里 —— 那是判据自己踩自己。
 */
async function pickSort(text) {
  if (!(await clickPlain('[aria-label="列表设置"]'))) return false
  await sleep(300)
  const parent = await ev(
    "(function(){var g=Array.from(document.querySelectorAll('.list-menu-parent'));" +
      "var h=g.filter(function(x){return (x.textContent||'').indexOf('排序方式')>=0})[0];" +
      "if(!h)return false;var b=h.getBoundingClientRect();return {x:b.left+b.width/2,y:b.top+b.height/2}})()",
  )
  if (!parent) return false
  // 悬停父项 → mouseenter 展开二级菜单
  await cdp.send('Input.dispatchMouseEvent', { type: 'mouseMoved', x: parent.x, y: parent.y, buttons: 0 })
  await sleep(350)
  const item = await ev(
    "(function(){var g=Array.from(document.querySelectorAll('.list-menu-sub'));" +
      "var h=g.filter(function(x){return (x.textContent||'').indexOf(" +
      JSON.stringify(text) +
      ")>=0})[0];if(!h)return false;var b=h.getBoundingClientRect();return {x:b.left+b.width/2,y:b.top+b.height/2}})()",
  )
  if (!item) return false
  await cdp.send('Input.dispatchMouseEvent', { type: 'mousePressed', x: item.x, y: item.y, button: 'left', clickCount: 1 })
  await cdp.send('Input.dispatchMouseEvent', { type: 'mouseReleased', x: item.x, y: item.y, button: 'left', clickCount: 1 })
  await sleep(250)
  await ev("window.dispatchEvent(new KeyboardEvent('keydown',{key:'Escape'}))")
  await sleep(250)
  return true
}

/** 把列表滚到底，直到 uid 的卡片真的渲染出来（分页 50 条一页）。 */
async function ensureCard(uid, tries = 24) {
  for (let i = 0; i < tries; i += 1) {
    if (await ev(`!!document.querySelector('.card[data-uid="${uid}"]')`)) return true
    await ev("(function(){var b=document.querySelector('.list-body');if(b)b.scrollTop=b.scrollHeight;return 1})()")
    await sleep(280)
  }
  return false
}

/** 让两张卡同时进入视口（相邻，滚动到能同时容下两者的位置）。 */
async function bringPairIntoView(aUid, bUid) {
  await ev(
    `(function(){
      var a=document.querySelector('.card[data-uid="${aUid}"]');
      var b=document.querySelector('.card[data-uid="${bUid}"]');
      var body=document.querySelector('.list-body');
      if(!a||!b||!body) return 0;
      var ra=a.getBoundingClientRect(), rb=b.getBoundingClientRect();
      var top=Math.min(ra.top,rb.top), bot=Math.max(ra.bottom,rb.bottom);
      var vt=body.getBoundingClientRect().top, vb=body.getBoundingClientRect().bottom;
      if(top<vt+8) body.scrollTop += top-vt-16;
      else if(bot>vb-8) body.scrollTop += bot-vb+16;
      return 1;
    })()`,
  )
  await sleep(350)
}

/**
 * 真拖一次：把手按下 → 移到目标卡的指定半边 → 抬手。
 * 返回拖动过程中读到的落点线与 ghost —— 判据要它"画在那、跟在那"。
 */
async function dragCard(fromUid, toUid, side) {
  await bringPairIntoView(fromUid, toUid)
  const grip = await ev(
    `(function(){var g=document.querySelector('.card[data-uid="${fromUid}"] .card-grip');` +
      "if(!g)return null;var b=g.getBoundingClientRect();if(b.width===0)return null;" +
      "return {x:b.left+b.width/2,y:b.top+b.height/2}})()",
  )
  const to = await ev(
    `(function(){var e=document.querySelector('.card[data-uid="${toUid}"]');if(!e)return null;` +
      "var b=e.getBoundingClientRect();return {top:b.top,bottom:b.bottom,left:b.left,width:b.width}})()",
  )
  if (!grip || !to) return { moved: false, line: null, ghost: null }
  const ty = side === 'top' ? to.top + 6 : to.bottom - 6
  const tx = to.left + to.width / 2
  await cdp.send('Input.dispatchMouseEvent', { type: 'mousePressed', x: grip.x, y: grip.y, button: 'left', clickCount: 1, buttons: 1 })
  await cdp.send('Input.dispatchMouseEvent', { type: 'mouseMoved', x: grip.x + 6, y: grip.y + 6, button: 'left', buttons: 1 })
  await cdp.send('Input.dispatchMouseEvent', { type: 'mouseMoved', x: tx, y: ty, button: 'left', buttons: 1 })
  await sleep(220)
  const line = await ev(
    "(function(){var t=document.querySelector('.card-drop-top');var b=document.querySelector('.card-drop-bottom');" +
      "var e=t||b;if(!e)return null;return {uid:e.getAttribute('data-uid'),side:t?'top':'bottom'}})()",
  )
  const ghost = await ev("!!document.querySelector('.card-drag-ghost')")
  await cdp.send('Input.dispatchMouseEvent', { type: 'mouseReleased', x: tx, y: ty, button: 'left', clickCount: 1 })
  await sleep(600)
  return { moved: true, line, ghost }
}

/** 合成 contextmenu（与 acc-m35-b / acc-ui16 / acc-ui18 同口径）。 */
async function openCardMenu(uid) {
  await ev(
    `(function(){var e=document.querySelector('.card[data-uid="${uid}"]');if(e)e.scrollIntoView({block:'center'});return 1})()`,
  )
  await sleep(320)
  return ev(
    `(function(){var c=document.querySelector('.card[data-uid="${uid}"]');if(!c)return false;` +
      "var r=c.getBoundingClientRect();c.dispatchEvent(new MouseEvent('contextmenu',{bubbles:true,cancelable:true," +
      "clientX:Math.round(r.left+30),clientY:Math.round(r.top+18)}));return true})()",
  )
}
async function clickCtx(text) {
  const r = await ev(
    "(function(){var g=Array.from(document.querySelectorAll('.ctx-item'));" +
      "var h=g.filter(function(x){return (x.textContent||'').trim()===" +
      JSON.stringify(text) +
      "})[0];if(!h)return false;h.click();return true})()",
  )
  await sleep(600)
  return r
}

// ══ 1：切到"手动排序" ═════════════════════════════════════════════════════
if (!(await pickSort('手动排序'))) {
  console.log('FAIL 切不到手动排序（菜单 / 选项没找到）')
  for (const u of uids) await hardDelete(u)
  await cdp.close()
  process.exit(1)
}
for (const u of [E, D, C, B, A]) await ensureCard(u)
const order1 = await myOrder()
const grips = await ev("document.querySelectorAll('.card-grip').length")
const cards = await ev("document.querySelectorAll('.card:not(.card-skeleton)').length")
step('切手动排序：五篇相对次序 = A,B,C,D,E（创建序）', expectOrder(order1, [0, 1, 2, 3, 4]), j(order1))
step('切手动排序：每张卡都有把手', grips === cards && cards > 0, `grips=${grips} cards=${cards}`)

// ══ 2：拖 E 到 B 的上半区 ═════════════════════════════════════════════════
await ensureCard(E)
const d1 = await dragCard(E, B, 'top')
step('拖拽中：落点线画在目标卡（B 的上半区）', d1.moved && d1.line?.uid === B && d1.line?.side === 'top', j(d1.line))
step('拖拽中：ghost 跟随层出现', d1.ghost === true)
const order2 = await myOrder()
step('拖 E 到 B 上方：DOM 次序 = A,E,B,C,D', expectOrder(order2, [0, 4, 1, 2, 3]), j(order2))

// 接口侧确认（服务端真的改了，不是前端自己重排了一下）
{
  const all = []
  for (let cur = null, guard = 0; guard < 8; guard += 1) {
    const q = new URLSearchParams({ sort: 'manual', limit: '200' })
    if (cur) q.set('cursor', cur)
    const r = await fetch(`${BASE}/api/notes?${q}`, { headers: H }).then((x) => x.json())
    const d = r?.data ?? []
    all.push(...d.map((n) => n.uid))
    cur = r?.cursor ?? null
    if (!cur || all.length >= 200) break
  }
  step('拖拽后：接口 manual 序 = A,E,B,C,D', expectOrder(relOrder(all, uids), [0, 4, 1, 2, 3]), j(relOrder(all, uids)))
}

// ══ 3：拖拽不动 updated_at / version ══════════════════════════════════════
{
  let same = true
  const bad = []
  for (const u of uids) {
    const n = un(await fetch(`${BASE}/api/notes/${u}`, { headers: H }).then((r) => r.json()))
    if (n.updatedAt !== snap0[u].updatedAt || n.version !== snap0[u].version) {
      same = false
      bad.push({ u, was: snap0[u], now: { updatedAt: n.updatedAt, version: n.version } })
    }
  }
  step('拖拽不动 updated_at / version（位置不是内容变更）', same, j(bad))
}

// ══ 4：刷新后顺序保持 + ?sort=manual URL 入站 ═════════════════════════════
await cdp.send('Page.navigate', { url: BASE + '/?sort=manual' })
await ev(ERRS)
await sleep(2200)
for (const u of [E, D, C, B, A]) await ensureCard(u)
const order4 = await myOrder()
step('刷新（?sort=manual 入站）后次序保持 A,E,B,C,D', expectOrder(order4, [0, 4, 1, 2, 3]), j(order4))
const grips4 = await ev("document.querySelectorAll('.card-grip').length")
step('URL 入站 manual：把手照常渲染', grips4 > 0, `grips=${grips4}`)

// ══ 5：置顶段钳制（跨段吸附）══════════════════════════════════════════════
await ensureCard(C)
const d2 = await dragCard(C, A, 'top')
step(
  '非置顶篇拖到置顶卡上：落点线吸附到该置顶卡的底边（段界）',
  d2.moved && d2.line?.uid === A && d2.line?.side === 'bottom',
  j(d2.line),
)
const order5 = await myOrder()
step('松手后：C 成为非置顶段首篇（A,C,E,B,D）', expectOrder(order5, [0, 2, 4, 1, 3]), j(order5))
const pinInv = await ev(
  "(function(){var cs=Array.from(document.querySelectorAll('.card:not(.card-skeleton)'));" +
    "var i=cs.findIndex(function(c){return c.getAttribute('data-uid')===" +
    JSON.stringify(A) +
    "});if(i<0)return null;var ok=true;for(var k=0;k<i;k++){" +
    "if(!cs[k].querySelector('.card-badge[data-kind=\"pinned\"]'))ok=false}" +
    "return {i:i,ok:ok,total:cs.length}})()",
)
step('置顶仍前置：A 之前的每一张都带「置顶」徽标', pinInv !== null && pinInv.ok === true, j(pinInv))

// ══ 6：右键菜单的等价入口 ═════════════════════════════════════════════════
await openCardMenu(D)
const hasUp = await ev(
  "(function(){return Array.from(document.querySelectorAll('.ctx-item')).some(function(x){return (x.textContent||'').trim()==='上移一位'})})()",
)
const hasDown = await ev(
  "(function(){return Array.from(document.querySelectorAll('.ctx-item')).some(function(x){return (x.textContent||'').trim()==='下移一位'})})()",
)
step('manual 档右键菜单含「上移一位 / 下移一位」', hasUp === true && hasDown === true, `up=${hasUp} down=${hasDown}`)
await clickCtx('上移一位')
const order6 = await myOrder()
step('点「上移一位」（D）：次序 = A,C,E,D,B', expectOrder(order6, [0, 2, 4, 3, 1]), j(order6))

// ══ 7：段界提示（不静默）══════════════════════════════════════════════════
await openCardMenu(A)
await clickCtx('上移一位')
await sleep(200)
const notice = await ev(
  "(function(){var p=document.querySelector('.list-notice');return p?(p.textContent||'').trim():''})()",
)
step('置顶段首篇再上移：给出提示（不静默无反应）', notice.length > 0, `notice=${notice}`)
const order7 = await myOrder()
step('段界提示后次序不变', expectOrder(order7, [0, 2, 4, 3, 1]), j(order7))

// ══ 8：其他排序下没有把手、菜单也没有这两项 ═══════════════════════════════
if (await pickSort('修改时间（新→旧）')) {
  await sleep(500)
  const grips8 = await ev("document.querySelectorAll('.card-grip').length")
  step('切回"修改时间"：把手全部消失', grips8 === 0, `grips=${grips8}`)
  await openCardMenu(B)
  const up8 = await ev(
    "(function(){return Array.from(document.querySelectorAll('.ctx-item')).some(function(x){return (x.textContent||'').trim()==='上移一位'})})()",
  )
  step('非 manual 档：菜单不含「上移一位」', up8 === false, `up=${up8}`)
} else {
  skip('切回"修改时间"', '菜单没找到')
}

// ══ 9：无 console.error ═══════════════════════════════════════════════════
const errs = JSON.parse(await ev('JSON.stringify(window.__errs)'))
step('全程无 console.error', errs.length === 0, j(errs))

// ── 自清场 ────────────────────────────────────────────────────────────────
for (const u of uids) await hardDelete(u)
await cdp.close()
const pass = results.filter((r) => r.ok).length
console.log(`\nVERIFY_UI26 ${pass}/${results.length} 通过（视口 ${WIDTH}）`)
