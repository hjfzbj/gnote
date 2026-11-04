// 第七十二轮 · 专项判据（acc-ui36）：**改归属之后，同屏的三处都要动**。
//
// 用户报的两条，是同一件事的两个缺口：
//   A. "打开一篇笔记，点击第三栏顶部的 ...，选择移动到文件夹后，第一栏的文件夹
//      下面的对应数量统计没有及时刷新，必须刷新网页。另外笔记标题左边的归属也
//      没有同步更新。"
//   B. "如果通过第二栏顶部的选择按钮，然后移动，移动后第一栏文件夹下面对应的
//      会有数量同步，但是当前打开的笔记标题左边的归属也是没同步。"
//
// 拆开看：同一次"移动"，三处消费方 —— 左栏文件夹篇数、第三栏标题左侧面包屑、
// 第二栏列表 —— 分别由两条事件驱动：
//   · `gnote:notes-changed` → 左栏重拉两棵树（篇数）
//   · `gnote:note-props`    → 第二栏就地更新 + 编辑器更新面包屑
// 缺口 A 的路径一个都没发；缺口 B 的路径只发了前者。所以判据必须**分路径**验，
// 只验"某条路径好了"会漏掉另一条（这正是上一轮漏掉的那一半）。
//
// 判据（真浏览器 + 真接口，不读源码）：
//   1. ⋯ 菜单移动 → 面包屑变成目标文件夹（DOM）
//   2. ⋯ 菜单移动 → 左栏目标文件夹篇数 +1、源文件夹 -1（DOM，**不刷新页面**）
//   3. 上面两条与服务端 `GET /api/folders/tree` 的真值一致（DOM 自证不算）
//   4. 第二栏"多选 → 移动" → 面包屑同样跟着变（缺口 B）
//   5. 看板"分组依据"里出现**用户自定义属性**（`GET /api/notes/property-keys`），
//      且选了它之后服务端真的按这个键分组
//   6. 全程无 console.error
//
// 前提：服务已在服（`ACC_PORT`，默认 18081），且 `npm run build` 已重编进二进制。
// 用法：node scripts/ui/acc-ui36.mjs
import { launch, sleep, arg } from './cdp.mjs'

const BASE = arg('url', 'http://127.0.0.1:' + (process.env.ACC_PORT ?? '18081'))
const PW = 'ui-pass-1234'
const WIDTH = 1600
const HEIGHT = 900

const results = []
function step(name, ok, detail = '') {
  results.push({ name, ok })
  console.log(`${ok ? 'PASS' : 'FAIL'}  ${name}${detail ? '  [' + detail + ']' : ''}`)
}

// ── 登录 ──────────────────────────────────────────────────────────────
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
const api = async (method, path, body) => {
  const r = await fetch(BASE + path, { method, headers: H, body: body ? JSON.stringify(body) : undefined })
  let json = null
  try {
    json = JSON.parse(await r.text())
  } catch {
    /* 204 / 非 JSON 忽略 */
  }
  return { status: r.status, json }
}

// ── 造数据 ────────────────────────────────────────────────────────────
// 文件夹名带时间戳：重复跑不撞名，左栏按名字定位也不会命中上一轮的残留。
const stamp = String(Date.now()).slice(-6)
const SRC = `UI72 源 ${stamp}`
const DST = `UI72 目标 ${stamp}`

async function mkFolder(name) {
  const r = await api('POST', '/api/folders', { name })
  const id = r.json?.data?.id
  if (!id) {
    console.log('FAIL 建文件夹失败：' + JSON.stringify(r.json))
    process.exit(1)
  }
  return id
}
const srcId = await mkFolder(SRC)
const dstId = await mkFolder(DST)

const title = `UI72 移动判据 ${stamp}`
// 正文里必须**真的有任务行**：看板统计的是 `- [ ]` 复选框行，而不是笔记本身。
// 没有任务行的笔记在看板里一条都不出现，用它验分组会得到"groups=[]"的假红。
const body = '# 移动判据\n\n- [ ] 任务一\n- [ ] 任务二\n'
const created = await api('POST', '/api/notes', { title, content: body })
const uid = created.json?.data?.uid
if (!uid) {
  console.log('FAIL 建笔记失败：' + JSON.stringify(created.json))
  process.exit(1)
}
const moveNote = (fid) => api('PUT', `/api/notes/${uid}/move`, { folderId: fid })
if ((await moveNote(srcId)).status >= 300) {
  console.log('FAIL 前置移动失败')
  process.exit(1)
}

/** 服务端真值（判据的唯一依据）：某个文件夹的篇数。 */
async function serverFolderCount(id) {
  const r = await api('GET', '/api/folders/tree')
  let hit = null
  const walk = (ns) => {
    for (const n of ns ?? []) {
      if (n.id === id) hit = n.noteCount ?? 0
      if (Array.isArray(n.children)) walk(n.children)
    }
  }
  walk(r.json?.data ?? [])
  return hit
}

// ── 起浏览器 ──────────────────────────────────────────────────────────
const cdp = await launch({ url: BASE, cookie: COOKIE, port: 9469, width: WIDTH, height: HEIGHT })
await cdp.setViewport(WIDTH, HEIGHT)
const ev = (s) => cdp.evalJs(s)
const ERRS = `window.__errs = []; (function(){ var oe = console.error; console.error = function(){ window.__errs.push(Array.prototype.slice.call(arguments).map(String).join(' ')); oe.apply(console, arguments) } })()`
await cdp.send('Page.navigate', { url: BASE + '/note/' + uid })
await ev(ERRS)
await sleep(2600)

/** 真实指针点击（`el.click()` 对刚插入的节点不可靠，菜单项尤其）。 */
async function clickAt(x, y) {
  await cdp.send('Input.dispatchMouseEvent', { type: 'mouseMoved', x, y })
  await cdp.send('Input.dispatchMouseEvent', { type: 'mousePressed', x, y, button: 'left', clickCount: 1 })
  await cdp.send('Input.dispatchMouseEvent', { type: 'mouseReleased', x, y, button: 'left', clickCount: 1 })
}

/**
 * 找**可见**元素的中心点。
 *
 * `document.querySelector` 常命中零尺寸的隐藏副本（同一个 aria-label 在标题栏
 * 与底栏各有一份），点它等于什么都没点 —— 必须按 `width>0 && height>0` 过滤。
 */
async function center(sel, text = '') {
  return ev(`(function(){
    var l = Array.prototype.slice.call(document.querySelectorAll(${JSON.stringify(sel)}));
    var f = l.filter(function(e){
      var r = e.getBoundingClientRect();
      if (!(r.width > 0 && r.height > 0)) return false;
      ${
        text
          ? `var t = (e.textContent || '').replace(/\\s+/g, '');
             if (t.indexOf(${JSON.stringify(text.replace(/\s+/g, ''))}) < 0) return false;`
          : ''
      }
      return true;
    });
    if (!f.length) return null;
    var r = f[0].getBoundingClientRect();
    return { x: r.left + r.width / 2, y: r.top + r.height / 2 };
  })()`)
}

async function clickSel(sel, text = '') {
  const p = await center(sel, text)
  if (!p) return false
  await clickAt(p.x, p.y)
  return true
}

/** 左栏某个文件夹节点的篇数（读不到返回 null）。 */
const sideCount = (name) =>
  ev(`(function(){
    var rows = Array.prototype.slice.call(document.querySelectorAll('.side-item.side-node'));
    var r = rows.filter(function(x){
      var t = x.querySelector('.side-text');
      return t && (t.textContent || '').trim() === ${JSON.stringify(name)};
    })[0];
    if (!r) return null;
    var c = r.querySelector('.side-count');
    return c ? (parseInt((c.textContent || '').replace(/[^0-9]/g, ''), 10) || 0) : null;
  })()`)

/** 标题左侧面包屑的完整文本（无面包屑时为空串）。 */
const crumbs = () =>
  ev(`(function(){
    var n = document.querySelector('.crumbs');
    if (!n) return '';
    return Array.prototype.map.call(n.querySelectorAll('.crumb'), function(b){
      return (b.textContent || '').trim();
    }).join('/');
  })()`)

/** 在 PickerDialog 里选一条（按可见文本包含匹配）并确认。 */
async function pickOption(text) {
  // 用 JS 原生 click() 代替坐标点击：picker 是 Teleport 到 body 的模态，
  // 坐标点击在 headless 下可能被遮罩层拦截。元素 click() 直接触发 Vue @click。
  const ok = await ev(`(function(){
    var items = document.querySelectorAll('.pick-item');
    for (var i = 0; i < items.length; i++) {
      var t = items[i].querySelector('.pick-text');
      if (t && (t.textContent||'').indexOf(${JSON.stringify(text)}) >= 0) {
        items[i].click();
        return true;
      }
    }
    return false;
  })()`)
  if (!ok) return false
  await sleep(300)
  const confirmed = await ev(`(function(){
    var b = document.querySelector('.pick-primary');
    if (!b || b.disabled) return false;
    b.click();
    return true;
  })()`)
  await sleep(900)
  return confirmed
}

// ── 1 ⋯ 菜单移动（缺口 A）─────────────────────────────────────────────
const s0src = await serverFolderCount(srcId)
const s0dst = await serverFolderCount(dstId)
step(
  '前置：笔记在源文件夹（服务端 1 / 0）',
  s0src === 1 && s0dst === 0,
  `src=${s0src} dst=${s0dst}`,
)
const c0 = await crumbs()
step('前置：面包屑显示源文件夹', c0 === SRC, `crumbs=${c0}`)
const leftSrc0 = await sideCount(SRC)
const leftDst0 = await sideCount(DST)
step(
  '前置：左栏篇数与服务端一致（源 1 / 目标 0）',
  leftSrc0 === 1 && leftDst0 === 0,
  `src=${leftSrc0} dst=${leftDst0}`,
)

step('点开第三栏顶部「⋯」', await clickSel('[aria-label="更多"]'))
await sleep(400)
step('选「移动到…」', await clickSel('.ctx-item', '移动到'))
await sleep(1500)
step('在文件夹选择框里选目标文件夹并确认', await pickOption(DST))
await sleep(1400)

const c1 = await crumbs()
step('缺口 A①：标题左侧归属立刻变成目标文件夹（不刷新页面）', c1 === DST, `crumbs=${c1}`)
const leftSrc1 = await sideCount(SRC)
const leftDst1 = await sideCount(DST)
step(
  '缺口 A②：左栏篇数立刻跟着变（源 1→0，目标 0→1）',
  leftSrc1 === 0 && leftDst1 === 1,
  `src=${leftSrc1} dst=${leftDst1}`,
)
const s1src = await serverFolderCount(srcId)
const s1dst = await serverFolderCount(dstId)
step(
  '上述两条与服务端真值一致（DOM 自证不算）',
  s1src === 0 && s1dst === 1,
  `src=${s1src} dst=${s1dst}`,
)

// ── 2 第二栏批量移动（缺口 B）─────────────────────────────────────────
//
// 先把笔记移回源文件夹并**整页重载**，让页面状态与服务端一致（否则这一节会
// 继承上一节的脏状态，"面包屑没变"可能只是因为它本来就是目标的）。
if ((await moveNote(srcId)).status >= 300) {
  console.log('FAIL 还原归属失败')
  process.exit(1)
}
await cdp.send('Page.navigate', { url: BASE + '/note/' + uid })
await sleep(2600)
const c2 = await crumbs()
step('前置：重载后面包屑回到源文件夹', c2 === SRC, `crumbs=${c2}`)

step('第二栏点「多选」', await clickSel('[aria-label="多选"]'))
await sleep(400)
// 先把这张卡片滚进视口再点：`Input.dispatchMouseEvent` 用的是**视口坐标**，
// 目标在视口外时那次点击会落到别处（或什么也不点），而 rect 仍然非零 ——
// 又是一种"看上去点了、其实没点"的假绿。
await ev(
  `(function(){var c=document.querySelector('.card[data-uid="${uid}"]');if(c)c.scrollIntoView({block:'center'})})()`,
)
await sleep(280)
// 多选模式下**裸点卡片不会选中**（裸点是"打开笔记"这条主路径，见 NoteCard 的
// `onCardClick`），真正的入口是卡片上那枚 checkbox。按它的 aria-label 定位。
step(
  '勾选当前这篇',
  await clickSel(`[aria-label="选择 ${title}"]`),
)
await sleep(500)
const selectedText = await ev(
  "(function(){var e=document.querySelector('.list-count');return e?(e.textContent||'').trim():null})()",
)
step('已选计数显示 1 篇', selectedText === '已选 1 篇', `selrow=${JSON.stringify(selectedText)}`)
step('点批量操作条的「移动」', await clickSel('.list-actbar .act-btn', '移动'))
await sleep(1200)
const pickedOk = await pickOption(DST)
const pickerState = await ev(
  "(function(){var d=document.querySelector('.pick');return d?{open:true,n:d.querySelectorAll('.pick-item').length}:{open:false}})()",
)
step('选目标文件夹并确认', pickedOk, `picker=${JSON.stringify(pickerState)}`)
await sleep(1400)

const c3 = await crumbs()
step(
  '缺口 B：第二栏移动后，第三栏标题左侧归属同样立刻更新',
  c3 === DST,
  `crumbs=${c3}`,
)
const leftDst2 = await sideCount(DST)
step('缺口 B：左栏篇数也在（这条本来就好，防止回归）', leftDst2 === 1, `dst=${leftDst2}`)

// ── 3 看板"分组依据"里的自定义属性 ────────────────────────────────────
//
// 属性面板能加任意 key-value，服务端 `meta:<任意名>` 也早就支持，但下拉里只
// 写死了 status / priority —— 第三个键填了等于没填。这一轮补了服务端清单。
const got = await api('GET', `/api/notes/${uid}`)
const ver = got.json?.data?.version
const meta = { ...(got.json?.data?.metadata ?? {}), rating: 'high' }
const put = await api('PUT', `/api/notes/${uid}`, {
  title,
  content: body,
  metadata: meta,
  version: ver,
})
step('前置：给笔记写入自定义属性 rating=high', put.status < 300, `status=${put.status}`)

const keys = await api('GET', '/api/notes/property-keys')
const keyNames = (keys.json?.data?.keys ?? []).map((k) => k.name)
step(
  '服务端属性清单包含 rating（扫的是全库 metadata，不是当前页）',
  keyNames.includes('rating'),
  `keys=${JSON.stringify(keyNames.slice(0, 8))}`,
)
step(
  '属性清单排除系统槽位（icon / cover / aliases / imageSizes）',
  !keyNames.some((n) => ['icon', 'cover', 'aliases', 'imageSizes', 'mergedInto'].includes(n)),
  `keys=${JSON.stringify(keyNames.slice(0, 8))}`,
)

await cdp.send('Page.navigate', { url: BASE + '/tasks?view=kanban' })
await sleep(2600)
const opt = await ev(`(function(){
  var s = document.getElementById('kanban-groupby');
  if (!s) return null;
  var o = s.querySelector('option[value="meta:rating"]');
  if (!o) return { found: false };
  var g = o.parentNode;
  return { found: true, group: (g.tagName === 'OPTGROUP') ? (g.getAttribute('label') || '') : '', text: (o.textContent || '').trim() };
})()`)
step(
  '看板「分组依据」里出现自定义属性 rating（在同一组里，不是混进内置项）',
  opt?.found === true && opt.group.indexOf('自定义') >= 0,
  JSON.stringify(opt),
)

// 端到端：选它之后服务端真的按这个键分组（不是只在下拉里长得像）。
//
// ⚠️ 看板的响应是**平铺对象** `{groups, truncated, hiddenTasks}` —— 没有 `data`
// 外壳（6.5 明文"无 cursor / data 包裹"）。按 `json.data.groups` 读会恒得空数组，
// 然后这条判据在功能完全正常时也会红（TasksView 里同一个坑已修过一次）。
const kb = await api('GET', '/api/tasks?view=kanban&groupBy=meta%3Arating')
const groups = kb.json?.groups ?? []
const high = groups.find((g) => String(g.key) === 'high')
step(
  '选中 meta:rating 后服务端真的分了「high」这一列',
  kb.status < 300 && !!high && high.tasks.length >= 1,
  `status=${kb.status} groups=${JSON.stringify(groups.map((g) => g.key))}`,
)

const errs = await ev('window.__errs || []')
step('全程无 console.error', Array.isArray(errs) && errs.length === 0, JSON.stringify(errs).slice(0, 300))

await cdp.close()

const fail = results.filter((r) => !r.ok).length
console.log(`\n移动同步 + 自定义属性分组（第七十二轮）：${results.length - fail}/${results.length} 通过`)
process.exit(fail === 0 ? 0 : 1)
