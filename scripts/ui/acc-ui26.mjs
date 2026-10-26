// 第四十轮 · 专项判据（acc-ui26）：**手动排序（视图级）**
//
// 来历：第三十八轮用户问"列表里能不能把某篇上移/下移"，第三十九轮做成
// `notes.position` **全局一条序 + 全列表拖拽**；第四十轮用户复盘后否定该模型：
// 「排序是视图的属性，不是笔记的属性，不同视图之间互不干扰」，并要求"不能引入
// 极度复杂"。于是：**存储改视图级 + 交互只留菜单上移/下移，拖拽整条移除**。
//
// 本判据随设计同批反转（不保留旧断言：留着就是验一个已删除的实现）：
//   · 旧：每张卡有把手、真拖一次、落点线画在半边、ghost 跟随；
//   · 新：**没有任何拖拽入口**（把手 / ghost 元素数为 0），排序只走右键菜单，
//     且**在一个视图里排序不影响另一个视图**（本判据的核心）。
//
// 判据（全部 DOM / 接口实测）：
//   1. 排序菜单里能切到"手动排序"，提示语与真实交互一致（上移/下移，不写拖动）
//   2. 切到 manual：卡片上**没有**拖拽把手、DOM 里**没有** ghost
//   3. 文件夹视图内：五篇里只有该文件夹的四篇，相对次序 = 创建序
//   4. 右键菜单有「上移一位 / 下移一位」，点了真的动（DOM + 接口双确认）
//   5. **视图隔离**：在文件夹视图排完，切到"全部笔记"—— 该视图存储的次序
//      与排序前逐字相同，且按它**自己**的排序键（第四十一轮起按视图记忆）渲染
//   6. 切回文件夹视图，刚排的顺序还在（持久化 + 视图分片）
//   7. 置顶仍前置；段界处再上移给提示、次序不变
//   8. 排序不动 updated_at / version（位置不是内容变更）
//   9. 切回"修改时间"：菜单里没有这两项（同一判据，不是两套逻辑）
//  10. 全程无 console.error
//
// 前提：服务已在服（`ACC_PORT`，默认 18081；DATA_DIR/PORT/COOKIE_SECURE/
//       ADMIN_INITIAL_PASSWORD 起的那只），且 `npm run build` 已重编进二进制。
// 用法：node scripts/ui/acc-ui26.mjs
import { launch, sleep } from './cdp.mjs'

const BASE = 'http://127.0.0.1:' + (process.env.ACC_PORT ?? '18081')
const PW = 'ui-pass-1234'
const WIDTH = 1600
const HEIGHT = 900
const TAG = '[UI40]'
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
const un = (r) => r?.data ?? r
const hardDelete = (uid) =>
  fetch(`${BASE}/api/notes/${uid}/permanent`, { method: 'DELETE', headers: H }).catch(() => {})

// ── 造数据：一个文件夹里的四篇（A..D，创建序）+ 文件夹外的一篇 E ────────────
const fr = un(
  await fetch(BASE + '/api/folders', {
    method: 'POST',
    headers: H,
    body: JSON.stringify({ name: `${TAG} 判据夹` }),
  }).then((r) => r.json()),
)
const FID = fr.id
const uids = []
const snap0 = {}
for (let i = 1; i <= 4; i += 1) {
  const c = un(
    await fetch(BASE + '/api/notes', {
      method: 'POST',
      headers: H,
      body: JSON.stringify({ title: `${TAG} 序-${i}`, content: `视图级排序判据 ${i}`, folderId: FID }),
    }).then((r) => r.json()),
  )
  uids.push(c.uid)
  const full = un(await fetch(`${BASE}/api/notes/${c.uid}`, { headers: H }).then((r) => r.json()))
  snap0[c.uid] = { updatedAt: full.updatedAt, version: full.version }
}
// E 在收件箱（folder_id=NULL）：用来证明"文件夹视图只含该文件夹"
const eNote = un(
  await fetch(BASE + '/api/notes', {
    method: 'POST',
    headers: H,
    body: JSON.stringify({ title: `${TAG} 夹外`, content: '不属于判据夹' }),
  }).then((r) => r.json()),
)
const [A, B, C, D] = uids
// A 置顶：置顶仍前置 + 段界提示都要用到
await fetch(`${BASE}/api/notes/${A}/pin`, { method: 'PUT', headers: H, body: JSON.stringify({}) })
console.log(`  folder=${FID} uids=${uids.join(',')} outside=${eNote.uid}`)

/** 只取自己那几篇的相对次序（库里可能有别人的数据，绝对下标必假红）。 */
function relOrder(all, mine) {
  const idx = new Map(mine.map((u, i) => [u, i]))
  return all.filter((u) => idx.has(u)).map((u) => idx.get(u))
}
const expectOrder = (got, want) => j(got) === j(want)

/** 取某个视图的接口顺序（scope 决定 view_key；sort 默认 manual）。 */
async function apiOrder(scope = '', sort = 'manual') {
  const all = []
  for (let cur = null, guard = 0; guard < 8; guard += 1) {
    const q = new URLSearchParams({ sort, limit: '200' })
    if (scope) for (const [k, v] of Object.entries(scope)) q.set(k, String(v))
    if (cur) q.set('cursor', cur)
    const r = await fetch(`${BASE}/api/notes?${q}`, { headers: H }).then((x) => x.json())
    all.push(...(r?.data ?? []).map((n) => n.uid))
    cur = r?.cursor ?? null
    if (!cur || all.length >= 200) break
  }
  return all
}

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
 * 点左栏某一行（文件夹节点 / 导航项），按可见文本匹配。
 *
 * 用 **JS `click()`** 而不是合成鼠标事件：实测该位置上有别的节点盖着
 * （`elementFromPoint` 返回的是外层 `SECTION`，不是行本身），合成鼠标点击
 * 会打在覆盖层上、行永远收不到 —— 表现为"点了文件夹，列表却还在全部笔记"。
 * 这些行是**已存在**的静态节点（不是插入中的节点），`click()` 会正常派发
 * Vue 的 @click（第三十九轮踩过的"新插入节点 click 不生效"是另一回事）。
 */
async function clickSideLink(text) {
  const ok = await ev(
    `(function(){var l=Array.from(document.querySelectorAll('.side-node, .side-item'));
      var h=l.filter(function(x){var t=x.querySelector('.side-text');
        return t && (t.textContent||'').trim()===${JSON.stringify(text)}})[0];
      if(!h)return false;h.click();return true})()`,
  )
  await sleep(1000)
  return ok === true
}

/**
 * 点「⋯」→「排序方式」→ 指定文本的选项。
 *
 * 二级菜单用**悬停**打开，不用点击父项：父项同时挂着 `@focus`（聚焦即展开）
 * 与 `@click`（再点收起）—— 程序化点击会先聚焦（展开）再 click（收起），
 * 净效果是什么都没发生。真实鼠标用户是先 hover 后点，判据必须复刻这条路径
 * （dispatchMouseEvent 的 mouseMoved 会合成 mouseenter）。
 *
 * 选完要**手动收起菜单**（Esc）：pickSort 只把勾打到新项上，菜单本身不关。
 * 不收起的话它盖在列表上，后续「再点一次 ⋯」会点到菜单里 —— 判据自己踩自己。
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
  await sleep(700)
  return r
}
const hasCtx = (text) =>
  ev(
    "(function(){return Array.from(document.querySelectorAll('.ctx-item')).some(function(x){return (x.textContent||'').trim()===" +
      JSON.stringify(text) +
      '})})()',
  )

// ══ 1：进入文件夹视图 + 切到手动排序 ═══════════════════════════════════════
if (!(await clickSideLink(`${TAG} 判据夹`))) {
  console.log('FAIL 左栏找不到刚建的文件夹')
  for (const u of [...uids, eNote.uid]) await hardDelete(u)
  await cdp.close()
  process.exit(1)
}
{
  // 上下文真的切过去了才继续：没切成功的话后面"视图隔离"会拿全部笔记当文件夹，
  // 断言全绿却说不出任何事（第三十九轮"假绿"教训）。
  const midTitle = await ev("(document.querySelector('.list-title')||{}).textContent")
  if (!(midTitle || '').includes(`${TAG} 判据夹`)) {
    step('左栏点文件夹后列表上下文切到该文件夹', false, `title=${midTitle}`)
    for (const u of [...uids, eNote.uid]) await hardDelete(u)
    await cdp.close()
    process.exit(1)
  }
  step('左栏点文件夹后列表上下文切到该文件夹', true, `title=${midTitle}`)
}
if (!(await pickSort('手动排序'))) {
  console.log('FAIL 切不到手动排序（菜单 / 选项没找到）')
  for (const u of [...uids, eNote.uid]) await hardDelete(u)
  await cdp.close()
  process.exit(1)
}
await sleep(600)

// ══ 2：拖拽已整条移除（把手 / ghost 都不该存在）════════════════════════════
{
  const grips = await ev("document.querySelectorAll('.card-grip').length")
  const ghosts = await ev("document.querySelectorAll('.card-drag-ghost').length")
  step('切到手动排序：卡片上没有拖拽把手', grips === 0, `grips=${grips}`)
  step('切到手动排序：DOM 里没有拖拽跟随层（ghost）', ghosts === 0, `ghosts=${ghosts}`)
}

// ══ 3：文件夹视图只含该文件夹，次序 = 创建序 ═══════════════════════════════
const order1 = await myOrder()
step('文件夹视图：四篇相对次序 = A,B,C,D（未排序 → id 兜底）', expectOrder(order1, [0, 1, 2, 3]), j(order1))
// 视图隔离的**基线**：文件夹里排序**之前**先记下"全部笔记"视图自己的次序。
// 【第四十一轮】排序键改成按视图记忆后，"全部笔记"的排序键是它自己的默认值
// （修改时间），不再是"沿用上一个视图的 manual" —— 故基线必须自己采，不能
// 拿文件夹的次序当期望（那会把新设计验成红的）。
const allBefore = relOrder(await apiOrder(), uids)
{
  const dom = await domOrder()
  step('文件夹视图只含该文件夹的笔记（夹外那篇不出现）', !dom.includes(eNote.uid), `hasE=${dom.includes(eNote.uid)}`)
}

// ══ 4：右键菜单的「上移一位」真的动（DOM + 接口双确认）════════════════════
await openCardMenu(D)
const hasUp = await hasCtx('上移一位')
const hasDown = await hasCtx('下移一位')
step('manual 档右键菜单含「上移一位 / 下移一位」', hasUp === true && hasDown === true, `up=${hasUp} down=${hasDown}`)
await clickCtx('上移一位')
const order2 = await myOrder()
step('点「上移一位」（D）：文件夹内次序 = A,B,D,C', expectOrder(order2, [0, 1, 3, 2]), j(order2))
{
  const api = relOrder(await apiOrder({ folderId: FID }), uids)
  step('接口侧确认：文件夹视图顺序 = A,B,D,C（不是前端自己重排）', expectOrder(api, [0, 1, 3, 2]), j(api))
}

// ══ 5：视图隔离 —— 切到"全部笔记"，这四篇次序一格不动 ═════════════════════
//
// 【第四十一轮 · 判据换锚】排序键改为**按视图记忆**后，"全部笔记"不再沿用
// 文件夹视图的 manual，而是用它自己的默认键（修改时间）。于是这条判据
// 拆成两个都要成立的事实：
//   ① 存储层隔离：`all` 视图的 manual 次序在文件夹排序前后**逐字相同**；
//   ② 展示层自洽：DOM 次序 = `all` 视图**自己那个排序键**下的接口次序。
// 旧写法（DOM 必须等于文件夹里的 A,B,C,D）钉的是"全局一条排序键"，已被删除。
if (!(await clickSideLink('全部笔记'))) {
  step('左栏能切回「全部笔记」', false)
} else {
  await sleep(700)
  const allAfter = relOrder(await apiOrder(), uids)
  step('视图隔离：文件夹里的排序没有改动「全部笔记」视图存储的次序',
    expectOrder(allAfter, allBefore), `before=${j(allBefore)} after=${j(allAfter)}`)
  const order3 = await myOrder()
  const want3 = relOrder(await apiOrder('', 'updated'), uids)
  step('全部笔记按**自己**的排序键渲染（修改时间），不被文件夹的 manual 带走',
    expectOrder(order3, want3), `dom=${j(order3)} api(updated)=${j(want3)}`)
  const allDom = await domOrder()
  step('全部笔记视图含夹外那篇', allDom.includes(eNote.uid), `hasE=${allDom.includes(eNote.uid)}`)
}

// ══ 6：切回文件夹视图，刚排的顺序还在 ═════════════════════════════════════
await clickSideLink(`${TAG} 判据夹`)
await sleep(800)
const order4 = await myOrder()
step('切回文件夹视图：A,B,D,C 仍在（视图分片持久化）', expectOrder(order4, [0, 1, 3, 2]), j(order4))

// ══ 7：置顶仍前置 + 段界提示 ═══════════════════════════════════════════════
{
  const pinInv = await ev(
    "(function(){var cs=Array.from(document.querySelectorAll('.card:not(.card-skeleton)'));" +
      "var i=cs.findIndex(function(c){return c.getAttribute('data-uid')===" +
      JSON.stringify(A) +
      "});if(i<0)return null;var ok=true;for(var k=0;k<i;k++){" +
      "if(!cs[k].querySelector('.card-badge[data-kind=\"pinned\"]'))ok=false}" +
      "return {i:i,ok:ok,total:cs.length}})()",
  )
  step('置顶仍前置：置顶篇排在首位', pinInv !== null && pinInv.i === 0, j(pinInv))
}
await openCardMenu(A)
await clickCtx('上移一位')
await sleep(200)
{
  const notice = await ev(
    "(function(){var p=document.querySelector('.list-notice');return p?(p.textContent||'').trim():''})()",
  )
  step('置顶段首篇再上移：给出提示（不静默无反应）', notice.length > 0, `notice=${notice}`)
  const order5 = await myOrder()
  step('段界提示后次序不变（A,B,D,C）', expectOrder(order5, [0, 1, 3, 2]), j(order5))
}

// ══ 8：排序不动 updated_at / version ═══════════════════════════════════════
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
  step('排序不动 updated_at / version（位置不是内容变更）', same, j(bad))
}

// ══ 9：切回"修改时间"：菜单里没有这两项 ═══════════════════════════════════
if (await pickSort('修改时间（新→旧）')) {
  await sleep(600)
  await openCardMenu(B)
  const up9 = await hasCtx('上移一位')
  step('切回「修改时间」：菜单里没有「上移一位」', up9 === false, `up=${up9}`)
}

// ══ 10：全程无 console.error ═══════════════════════════════════════════════
{
  const errs = await ev('window.__errs.slice(0,3)')
  step('全程无 console.error', Array.isArray(errs) && errs.length === 0, j(errs))
}

// ── 收尾：删掉造的数据 ──────────────────────────────────────────────────
for (const u of [...uids, eNote.uid]) await hardDelete(u)
await fetch(`${BASE}/api/folders/${FID}`, { method: 'DELETE', headers: H }).catch(() => {})

const pass = results.filter((r) => r.ok).length
console.log(`\nVERIFY_UI26 ${pass}/${results.length} 通过（视口 ${WIDTH}）`)
// 不 close 就会挂着：spawn 出来的 Chrome 句柄拉住事件循环，进程永不退出，
// 回归脚本卡在本条（第三十九轮踩过，代价是整轮回归卡死 19 分钟）。
await cdp.close()
process.exit(pass === results.length ? 0 : 1)
