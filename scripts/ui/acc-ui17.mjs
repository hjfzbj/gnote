// 第二十三轮 · 用户实测反馈的 8 个问题的正式判据（acc-ui17）。
//
// 这一轮的问题有一个共同点：**都不是"没写"，而是"写了但没接上 / 接错了地方"** ——
// 关闭标签只改数组不改路由、删除笔记只重拉列表不让出编辑区、404 被当成离线、
// 空态按"盒子"而不是"可见区"居中。源码级判据与类型检查对这类问题一律全绿，
// 只有真跑能看见。
//
// 判据全集：
//   ① 关闭当前标签 → 正文**跟着切走**（右邻优先，无右邻取左邻）（#1）
//   ② 关闭非当前标签 → 正文**不动**（#1 的另一半）
//   ③ 关闭最后一个标签 → 回空态（#1）
//   ④ 切到任务等非笔记视图 → **笔记标签条消失**（#6）
//   ⑤ 删除当前打开的笔记 → 编辑区让出（不再停在已删除的笔记上）（#2）
//   ⑤b 回收站笔记按链接打开 → 停在**只读态**（4.10），不得弹走（#2）
//   ⑤c 彻底删除的笔记按链接打开 → 自动离开，不停在幻影内容上（#2 兜底）
//   ⑥ 第三栏空态在**可见区内**居中（#7，量真渲染出来的那个空态）
//   ⑥b 任务空态不含任何按钮（#7，静态判——库里有任务就永远不是空态）
//   ⑦ 列表栏空态 / 欢迎引导**垂直居中**（#7）
//   ⑧ 每日笔记：第二次点击仍能打开（#3）
//   ⑨ 移动到… 的目标 = 文件夹树，且含「不归入文件夹」（#5，双向移动）
//   ⑩ 侧边栏「任务」图标 ≠ 列表栏「多选」图标（#4）
//
// 运行（需 18080 已在服且二进制内嵌本轮 dist）：
//   node scripts/ui/acc-ui17.mjs [--url=...] [--pw=...]
import { readFileSync } from 'node:fs'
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

// ── 登录 + 造数据 ───────────────────────────────────────────────────────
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
    /* 非 JSON 忽略 */
  }
  return { status: r.status, json: j }
}
const mk = async (title, content) => {
  const r = await api('POST', '/api/notes', { title, content })
  return r.json?.data?.uid ?? r.json?.uid ?? null
}

// ── 清场：本库是测试库，历史脚本造的笔记都带 `[` 前缀 ──────────────────
// 任务视图是**全局**的（跨笔记汇总），只要库里还有一条 `- [ ]` 就不是空态，
// 判据无从下手。故先把历史测试数据清掉；**只删 `[` 开头的**，遇到其它笔记
// 就不动它（宁可 SKIP 也不碰不属于测试的数据）。
const listed = await api('GET', '/api/notes?limit=200')
const rows = listed.json?.data ?? []
const mine = rows.filter((r) => typeof r.title === 'string' && r.title.startsWith('['))
const others = rows.length - mine.length
console.log(`  清场：共 ${rows.length} 篇，其中测试数据 ${mine.length} 篇（其它 ${others} 篇保留）`)
for (const r of mine) {
  await api('PUT', `/api/notes/${r.uid}/trash`)
  await api('DELETE', `/api/notes/${r.uid}/permanent`)
}

// 三篇用于标签切换的笔记：A B C，按 A→B→C 的顺序打开，标签顺序即 [A,B,C]。
const uidA = await mk('[UI23] A', '# A\n\n甲。\n')
const uidB = await mk('[UI23] B', '# B\n\n乙。\n')
const uidC = await mk('[UI23] C', '# C\n\n丙。\n')
console.log('  A=' + uidA + ' B=' + uidB + ' C=' + uidC)

const cdp = await launch({ url: BASE, cookie: COOKIE, port: 9524, width: 1600, height: 900 })
await cdp.setViewport(1600, 900)
const evalJs = (s) => cdp.evalJs(s)
const go = async (path, wait = 2200) => {
  await cdp.send('Page.navigate', { url: BASE + path })
  await sleep(wait)
}
/** 用**真实鼠标事件**点击某个元素中心（`el.click()` 在新插入节点上可能不派发）。 */
async function clickAt(sel) {
  const box = await evalJs(`(function(){
    var e = document.querySelector(${JSON.stringify(sel)});
    if (!e) return null;
    var r = e.getBoundingClientRect();
    return { x: Math.round(r.left + r.width / 2), y: Math.round(r.top + r.height / 2) };
  })()`)
  if (!box) return false
  for (const type of ['mousePressed', 'mouseReleased']) {
    await cdp.send('Input.dispatchMouseEvent', { type, x: box.x, y: box.y, button: 'left', clickCount: 1 })
  }
  return true
}
const pathOf = () => evalJs('location.pathname')

// ══ ① 关闭**当前**标签 → 正文跟着切到右邻 ══════════════════════════════
await go('/note/' + uidA, 2400)
await go('/note/' + uidB, 2400)
await go('/note/' + uidC, 2400)
// 当前是 C（最后一个）：关它应落到左邻 B。
const tabsBefore = await evalJs(`document.querySelectorAll('.tb [role="tab"]').length`)
step('三篇都打开了标签条有 3 条', tabsBefore === 3, 'n=' + tabsBefore)
// 关当前（C）：标签条上第 3 项的 ×。
await evalJs(`(function(){
  var items = document.querySelectorAll('.tb-item');
  var last = items[items.length - 1];
  var x = last ? last.querySelector('.tb-x') : null;
  if (x) x.click();
})()`)
await sleep(1400)
const afterCloseC = await pathOf()
step(
  '关闭当前标签（末位）→ 正文切到左邻（#1）',
  afterCloseC === '/note/' + uidB,
  afterCloseC,
)

// ══ ② 关闭**非当前**标签 → 正文不动 ═══════════════════════════════════
// 当前是 B；标签条现在是 [A, B]。关掉 A（非当前）。
await evalJs(`(function(){
  var items = document.querySelectorAll('.tb-item');
  var first = items[0];
  var x = first ? first.querySelector('.tb-x') : null;
  if (x) x.click();
})()`)
await sleep(1200)
const afterCloseA = await pathOf()
step('关闭非当前标签 → 正文不动（#1）', afterCloseA === '/note/' + uidB, afterCloseA)

// ══ ③ 关闭最后一个标签 → 回空态 ═══════════════════════════════════════
await evalJs(`(function(){
  var items = document.querySelectorAll('.tb-item');
  var last = items[items.length - 1];
  var x = last ? last.querySelector('.tb-x') : null;
  if (x) x.click();
})()`)
await sleep(1400)
const afterLast = await pathOf()
const tbGone = await evalJs(`!document.querySelector('.tb')`)
step('关闭最后一个标签 → 回空态（#1）', afterLast === '/', afterLast)
step('没有标签时标签条不渲染', tbGone === true)

// ══ ④ 切到任务视图 → 笔记标签条消失（#6）═══════════════════════════════
await go('/note/' + uidA, 2400)
const tbOnNote = await evalJs(`!!document.querySelector('.tb')`)
await go('/tasks', 2600)
const tbOnTasks = await evalJs(`!!document.querySelector('.tb')`)
step('笔记页有标签条', tbOnNote === true)
step('切到任务视图后标签条不出现（#6）', tbOnTasks === false, 'tb=' + String(tbOnTasks))

// ══ ⑥ 任务空态：无按钮 + 可见区内居中（#7）════════════════════════════
// 任务视图是**全局**的：库里有 107 篇真实笔记，直接进 /tasks 不会是空态。
// 故用**状态筛选**收窄到一个真的没有任务的档位 —— 只读操作，不碰任何数据
// （清场只删 `[` 前缀的测试数据，见文首）。这样空态是真渲染出来的，不是靠
// 注入 DOM 假造的：居中几何量的是同一个真实盒子。
const rOpen = await api('GET', '/api/tasks?limit=1&status=open')
const rDone = await api('GET', '/api/tasks?limit=1&status=done')
const nOpen = (rOpen.json?.data ?? []).length
const nDone = (rDone.json?.data ?? []).length
const pick = nOpen === 0 ? '未完成' : nDone === 0 ? '已完成' : ''
console.log(`  任务基数：未完成 ${nOpen} / 已完成 ${nDone} → 用「${pick || '无'}」档造空态`)
const probeOnce = async () => evalJs(`(function(){
  // 第三栏的空态不止一种：任务 / 回收站 / 标签 / 编辑器空态共用同一条
  // 宽度规则（AppShell 里那串 :deep 选择器）。库里有任务时 tv-empty
  // 渲染不出来，就退到下一个**真的渲染出来了**的空态上量 —— 量的是同一条
  // 规则，证据等价；量哪个写进 detail，不藏着。
  var sel = ['.tv-empty', '.tr-empty', '.tg-empty', '.empty'];
  var e = null, used = '';
  for (var i = 0; i < sel.length; i++) {
    e = document.querySelector(sel[i]);
    if (e) { used = sel[i]; break; }
  }
  if (!e) return null;
  var r = e.getBoundingClientRect();
  var sm = document.querySelector('.shell-main');
  var side = document.querySelector('.side');
  var root = document.querySelector('.shell-main').firstElementChild;
  var rr = root ? root.getBoundingClientRect() : null;
  return {
    used: used, btn: !!e.querySelector('button'),
    center: Math.round(r.left + r.width / 2),
    left: Math.round(r.left), right: Math.round(r.right), w: Math.round(r.width),
    // 可见区 = 第三栏盒子被 rail-shift 平移后的可见部分：左缘即 rail。
    rail: Math.round(parseFloat(getComputedStyle(document.querySelector('.shell-main')).transform.split(',')[4] || '0')),
    smTransform: sm ? getComputedStyle(sm).transform : null,
    smRect: sm ? (function(){ var x = sm.getBoundingClientRect(); return [Math.round(x.left), Math.round(x.right), Math.round(x.width)] })() : null,
    sideW: side ? Math.round(side.getBoundingClientRect().width) : null,
    rootCls: root ? root.className : null,
    rootRect: rr ? [Math.round(rr.left), Math.round(rr.right), Math.round(rr.width)] : null,
    text: (e.textContent || '').trim().slice(0, 30),
  };
})()`)
// 逐个路由找**真的渲染出来了**的那个空态：/tasks（本轮主角）→ /trash →
// /tags → /（编辑器空态）。四条走同一条宽度规则，量哪个都算数。
let probeEmpty = null
let probedAt = ''
for (const rt of ['/tasks', '/trash', '/tags', '/']) {
  await go(rt, 2400)
  if (rt === '/tasks' && pick) {
    await evalJs(`(function(){
      var btns = Array.from(document.querySelectorAll('.tv-filter button'));
      var hit = btns.filter(function(b){ return (b.textContent || '').trim() === ${JSON.stringify(pick)} })[0];
      if (hit) hit.click();
    })()`)
    await sleep(1600)
  }
  const p = await probeOnce()
  if (p) {
    probeEmpty = p
    probedAt = rt
    break
  }
}
if (probeEmpty) {
  // 可见区左缘 = rail（560），右缘 = 视口宽 1600。中心应为 (560 + 1600) / 2 = 1080。
  const want = Math.round((probeEmpty.rail + 1600) / 2)
  step(
    `第三栏空态（${probeEmpty.used} @ ${probedAt}）在可见区内水平居中（#7）`,
    Math.abs(probeEmpty.center - want) <= 8,
    `center=${probeEmpty.center} want=${want} rail=${probeEmpty.rail} l=${probeEmpty.left} r=${probeEmpty.right} w=${probeEmpty.w} sideW=${probeEmpty.sideW} root=${probeEmpty.rootCls}[${probeEmpty.rootRect}] sm=${probeEmpty.smRect} "${probeEmpty.text}"`,
  )
  step(
    `第三栏空态无主操作按钮（#7，${probeEmpty.used}）`,
    probeEmpty.btn === false,
    `btn=${probeEmpty.btn}`,
  )
} else {
  skip('第三栏空态水平居中', '/tasks /trash /tags / 四个空态一个都没渲染出来')
}
/*
 * 「空态里没有主操作按钮」这条**只能静态判**：任务视图是全局汇总，库里只要
 * 还有一条任务就永远不是空态，而为了跑判据去勾选掉别人的任务是不可接受的
 * （判据不得动非测试数据）。故改为读源码 —— ⚠️ **必须剥注释**：本文件的
 * 注释里正写着"此处原有的蓝色按钮已删除"并引用了类名，不剥就会被自己的
 * 说明文字判红（这是"判据必须剥注释"第 4 次复发）。
 */
const tvSrc = readFileSync(new URL('../../web/src/views/TasksView.vue', import.meta.url), 'utf8')
const stripped = tvSrc
  .replace(/\/\*[\s\S]*?\*\//g, '')
  .replace(/<!--[\s\S]*?-->/g, '')
  .replace(/^[ \t]*\/\/.*$/gm, '')
const emptyBlocks = stripped.match(/<div[^>]*class="tv-empty"[\s\S]*?<\/div>/g) ?? []
step(
  '任务空态（列表档 + 看板档）都不含任何按钮（#7）',
  emptyBlocks.length === 2 && emptyBlocks.every((b) => !/<button/.test(b)),
  `blocks=${emptyBlocks.length} 含button=${emptyBlocks.filter((b) => /<button/.test(b)).length}`,
)
step(
  '蓝色主操作按钮的样式已随按钮一并删除（无死规则残留）',
  !/tv-primary/.test(stripped),
  '',
)

// ══ ⑦ 列表栏空态垂直居中（#7）═════════════════════════════════════════
// 收窄到"没有笔记"的筛选：点侧边栏「归档」（刚建的三篇都不在归档里）。
await go('/', 2000)
await evalJs(`(function(){
  var btns = Array.from(document.querySelectorAll('.side-item, .side button, button'));
  var hit = btns.filter(function(b){ return (b.textContent || '').trim() === '归档' })[0];
  if (hit) hit.click();
})()`)
await sleep(1600)
const listEmpty = await evalJs(`(function(){
  var e = document.querySelector('.list-empty');
  var w = document.querySelector('.welcome');
  var t = e || w;
  if (!t) return null;
  var r = t.getBoundingClientRect();
  var body = document.querySelector('.list-body').getBoundingClientRect();
  return { kind: e ? 'list-empty' : 'welcome',
           h: Math.round(r.height), bodyH: Math.round(body.height) };
})()`)
if (listEmpty) {
  step(
    '列表栏空态占满内容区（垂直居中前提，#7）',
    listEmpty.h > listEmpty.bodyH * 0.6,
    `${listEmpty.kind} h=${listEmpty.h} body=${listEmpty.bodyH}`,
  )
} else {
  skip('列表栏空态', '当前列表不是空态')
}

// ══ ⑧ 每日笔记第二次点击仍有效（#3）═══════════════════════════════════
await go('/', 1800)
const clickToday = async () => {
  const ok = await evalJs(`(function(){
    var btns = Array.from(document.querySelectorAll('.side-item, .side-quick button, .side button, button'));
    var hit = btns.filter(function(b){ return (b.textContent || '').indexOf('每日笔记') >= 0 })[0];
    if (!hit) return false;
    hit.click();
    return true;
  })()`)
  await sleep(1800)
  return ok
}
const first = await clickToday()
const p1 = await pathOf()
// 第二条路径更难：**先打开另一篇笔记**（同路由 `/note/:uid` 只换 param），
// 再点每日笔记 —— 组件被复用而非重建，最容易"点了没反应"。
await go('/note/' + uidA, 2200)
const second = await clickToday()
const p2 = await pathOf()
// 第三条路径：从非笔记视图（任务）切回来。
await go('/tasks', 1800)
const third = await clickToday()
const p3 = await pathOf()
if (!first || !second || !third) {
  skip('每日笔记二次点击', '没找到「每日笔记」入口')
} else {
  step('首次点每日笔记 → 打开一篇', p1.startsWith('/note/'), p1)
  step('从另一篇笔记切回 → 每日笔记仍打开（#3）', p2 === p1, `${p1} -> ${p2}`)
  step('从任务视图切回 → 每日笔记仍打开（#3）', p3 === p1, `${p1} -> ${p3}`)
}
// 每日笔记是幂等的：连点两次不得建出第二篇。
const dailyTwice = await api('POST', '/api/daily-notes/today')
const uidToday = dailyTwice.json?.data?.uid ?? dailyTwice.json?.uid ?? null
step('每日笔记幂等（连点不建第二篇）', uidToday === p1.slice('/note/'.length), `uid=${uidToday}`)

// ══ ⑨ 移动到… 的目标 = 文件夹树（#5）══════════════════════════════════
const folders = await api('GET', '/api/folders/tree')
const tree = folders.json?.data ?? []
const names = (tree ?? []).map((f) => f.name).join('/')
step(
  '后端返回文件夹树（#5 的数据前提）',
  Array.isArray(tree) && tree.length > 0,
  `n=${tree?.length ?? 0} [${names}]`,
)
/*
 * #5 的另一半（**能移出**文件夹）只能静态判：PickerDialog 是 Teleport 到 body
 * 的浮层，要它出现得先打开单篇右键菜单再点「移动到…」，而菜单项本身又随
 * 选中项变；为这一条把整条菜单链路走一遍，稳定性远不如直接读源码。
 * ⚠️ 剥注释：源码注释里引用了 `Number('')` 这个反例，不剥就会被它打红。
 */
const lvSrc = readFileSync(new URL('../../web/src/views/NoteListView.vue', import.meta.url), 'utf8')
const lv = lvSrc
  .replace(/\/\*[\s\S]*?\*\//g, '')
  .replace(/<!--[\s\S]*?-->/g, '')
  .replace(/^[ \t]*\/\/.*$/gm, '')
step(
  '「移动到…」的目标含「不归入文件夹」（#5，双向移动）',
  /key:\s*''/.test(lv) && /不归入文件夹/.test(lv),
  '',
)
step(
  '空 key 传 `null` 而不是 `Number(key)`（#5，0 会指向不存在的文件夹）',
  /key === '' \? null : Number\(key\)/.test(lv),
  '',
)

// ══ ⑩ 侧边栏「任务」图标 ≠ 列表栏「多选」图标（#4）═════════════════════
await go('/', 2000)
const icons = await evalJs(`(function(){
  function svgOf(el){ var s = el ? el.querySelector('svg') : null; return s ? s.innerHTML.length + ':' + (s.getAttribute('class')||'') : ''; }
  var side = Array.from(document.querySelectorAll('.side-item, .side button'))
    .filter(function(b){ return (b.textContent||'').indexOf('任务') >= 0 })[0];
  var multi = document.querySelector('.list-icon-btn[aria-label="多选"], .list-bar button[aria-pressed]');
  return { side: side ? svgOf(side) : '', multi: multi ? svgOf(multi) : '',
           sideHas: !!side, multiHas: !!multi };
})()`)
if (icons.sideHas && icons.multiHas) {
  // 图形不同即可（用 path 的 d 属性总和做指纹）。
  const fp = await evalJs(`(function(){
    function fpOf(el){ var ps = el.querySelectorAll('svg path, svg rect, svg circle, svg line, svg polyline');
      var s = ''; for (var i=0;i<ps.length;i++){ s += (ps[i].getAttribute('d')||ps[i].tagName); } return s; }
    var side = Array.from(document.querySelectorAll('.side-item, .side button'))
      .filter(function(b){ return (b.textContent||'').indexOf('任务') >= 0 })[0];
    var multi = document.querySelector('.list-icon-btn[aria-label="多选"], .list-bar button[aria-pressed]');
    return { side: fpOf(side), multi: fpOf(multi) };
  })()`)
  step('侧边栏「任务」与列表栏「多选」图标不同（#4）', fp.side !== fp.multi && fp.side !== '' && fp.multi !== '')
} else {
  skip('图标去重', `未取到图标（side=${icons.sideHas} multi=${icons.multiHas}）`)
}

// ══ ⑤ 删除当前打开的笔记 → 编辑区让出（#2）════════════════════════════
const uidD = await mk('[UI23] 待删除', '# 待删除\n\n用于验证删除后编辑区收口。\n')
await go('/note/' + uidD, 2600)
// 走**真实 UI 路径**：进多选 → 勾选这一篇 → 点操作条「删除」→ 确认对话框确认。
// 用 API 删会绕过 `leaveDeleted`，那正是本轮要钉的那一段，不能绕。
await evalJs(`(function(){
  var b = document.querySelector('.list-icon-btn[aria-label="多选"]');
  if (b) b.click();
})()`)
await sleep(600)
await evalJs(`(function(){
  var cards = Array.from(document.querySelectorAll('.card:not(.card-skeleton)'));
  var hit = cards.filter(function(c){ return (c.textContent||'').indexOf('待删除') >= 0 })[0];
  var box = hit ? hit.querySelector('.card-check input') : null;
  if (box) box.click();
})()`)
await sleep(600)
const delClicked = await evalJs(`(function(){
  var b = document.querySelector('.act-btn-danger');
  if (!b || b.disabled) return false;
  b.click();
  return true;
})()`)
await sleep(700)
// 4.12：确认对话框的默认焦点在「取消」，这里显式点确认（`.cd-btn` 是主按钮）。
await evalJs(`(function(){
  var btns = Array.from(document.querySelectorAll('.cd-box button'));
  var ok = btns.filter(function(b){ return (b.textContent||'').trim().indexOf('回收站') >= 0 })[0]
        || btns[btns.length - 1];
  if (ok) ok.click();
})()`)
await sleep(2000)
const afterDel = await pathOf()
if (delClicked) {
  step(
    '删除当前打开的笔记 → 编辑区让出（#2）',
    afterDel !== '/note/' + uidD,
    `${afterDel}`,
  )
} else {
  skip('删除后让出编辑区', '没点到批量删除按钮')
}

// ══ ⑤b 回收站笔记按链接打开 → **停在只读态**，不得弹走 ══════════════════
// ⚠️ 期望是"留下"不是"离开"：软删除的笔记 GET 仍返回 200（deletedAt 非空），
// 4.10 明文要求它可查看、只读、带恢复入口 —— 回收站视图点开一篇正是这条路。
// 判"离开"会把 4.10 的既有设计判成错的（第二十三轮第一轮就踩了这个坑）。
await go('/note/' + uidD, 2600)
const roPath = await pathOf()
const roBar = await evalJs(`(function(){
  var b = document.querySelector('.ro-bar');
  return b ? (b.textContent || '').trim() : '';
})()`)
step(
  '回收站笔记按链接打开 → 停在只读态（4.10）',
  roPath === '/note/' + uidD && roBar.indexOf('回收站') >= 0,
  `${roPath} ro-bar="${roBar.slice(0, 40)}"`,
)
// 编辑器对已删除笔记继续保存时不得陷入无限重试（4xx 不得归成离线）。
const putD = await api('PUT', `/api/notes/${uidD}`, { title: 'x', content: 'y', version: 1 })
const putCode = putD.json?.error?.code ?? ''
step(
  '删除后 PUT 返回**终态** 4xx（不得归成离线，#2 的事实前提）',
  putD.status >= 400 && putD.status < 500,
  `HTTP ${putD.status} code=${putCode}`,
)

// ══ ⑤c **彻底删除**的笔记按链接打开 → 自动离开（#2 兜底）════════════════
// 这一条才是真正的"这篇不存在"：GET 404。入口不止一个 —— 书签里的旧链接、
// 任务视图里属于已删笔记的任务、回收站清空后的浏览器历史，都会走到这里。
// 不停在幻影内容上（组件复用时 `note` 还留着上一篇的标题与正文）。
await api('DELETE', `/api/notes/${uidD}/permanent`)
const get404 = await api('GET', `/api/notes/${uidD}`)
await go('/note/' + uidD, 2600)
const afterGone = await pathOf()
step(
  '彻底删除的笔记按链接打开 → 自动离开（#2 兜底）',
  afterGone !== '/note/' + uidD,
  `GET=${get404.status} -> ${afterGone}`,
)

// ── 自清场 ─────────────────────────────────────────────────────────────
for (const uid of [uidA, uidB, uidC, uidD]) {
  if (!uid) continue
  await api('PUT', `/api/notes/${uid}/trash`)
  await api('DELETE', `/api/notes/${uid}/permanent`)
}

cdp.close()
const fail = results.filter((r) => !r.ok).length
console.log(`\n第二十三轮判据：${results.length - fail}/${results.length} 通过（SKIP ${skipped}）`)
process.exit(fail === 0 ? 0 : 1)
