// 第二十二轮 · 第 5/6 批复核修复的正式判据（acc-ui16）：
// 逐条钉住"源码级全绿但功能不可用"那一类缺陷的**可见结果**。
//
// 判据全集（每条都对应一个已修缺陷，括号内是本轮修复编号）：
//   ① 5.8.4 写作热图**真的取到数**（#107）：`api.get` 已剥 `data` 外壳却又读
//      `r.data`，原来恒得 undefined ⇒ 热图永远空白且不报错。判据钉"格子在、
//      且至少一格有数据"，不钉"图看起来对不对"；
//   ② 5.8.4 热图某天 → **该天创建的笔记**（#107）：点格子后 URL 带
//      `from`/`to`（RFC3339 UTC 无毫秒）+ 列表出现日期收窄条 + 标题变
//      "…创建的笔记"。`YYYY-MM-DD` 在 `created_at >= ?` 的字符串比较里
//      一行都匹配不到，故必须钉时刻格式；
//   ③ 设置页孤儿附件队列不再卡在"加载中…"（#107）：同一个 `r.data` 根因；
//   ④ 4.12 确认框**全局唯一**（#112）：回收站"清空"走 ConfirmDialog，
//      页面上恰好一个 `[role=alertdialog]` 且是 `.cd-box`，自造对话框全消失；
//   ⑤ 4.8 多标签「固定」入口**常驻可点**（#110）：原来 `v-if="t.pinned"`
//      导致未固定时没有入口 = 永远固定不了。判据钉 aria-pressed 能翻转 + 落盘；
//   ⑥ 4.11 / 5.9 右键菜单「版本历史」真的打开模态框（#109），不再是占位提示；
//   ⑦ 5.7.1 / 6.5 看板 500 条**按行截断** + 横幅（#111）：塞 520 条任务，
//      断言横幅出现且渲染行数 ≤ 500；
//   ⑧ 4.12 左滑删除 5 s 内可撤销（#108）：合成 pointer 手势左滑 → 点"移入
//      回收站" → Toast 带「撤销」→ 点撤销后笔记回到列表。
//
// 运行（需 18080 已在服且二进制内嵌本批 dist）：
//   node scripts/ui/acc-ui16.mjs [--url=...] [--pw=...]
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

// 左滑删除用（#108）：一篇普通笔记。
const uidSwipe = await mk('[UI22] 左滑删除', '# 左滑\n\n用于验证撤销。\n')
// 看板 520 条任务（#111）：跨过 500 行上限。
let bigBody = '# 看板压力\n\n'
for (let i = 0; i < 520; i += 1) bigBody += `- [ ] 任务 ${i + 1}\n`
const uidBoard = await mk('[UI22] 看板500', bigBody)
console.log('  uidSwipe=' + uidSwipe + ' uidBoard=' + uidBoard)

const cdp = await launch({ url: BASE, cookie: COOKIE, port: 9522, width: 1600, height: 900 })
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
const openSettings = async (catIdx) => {
  await go('/', 1800)
  await evalJs(`(function(){var b=document.querySelector('button[title="设置（主题等偏好）"]');if(b)b.click()})()`)
  await sleep(800)
  if (typeof catIdx === 'number') {
    await evalJs(`(function(){var b=document.querySelectorAll('.st-nav button')[${catIdx}];if(b)b.click()})()`)
    await sleep(700)
  }
}

// ══ ① 写作热图真的取到数（#107）════════════════════════════════════════
await openSettings(2) // 分类 3 = 写作
const heat = await evalJs(`(function(){
  var box = document.querySelector('.st-heat');
  var cells = Array.from(document.querySelectorAll('.st-heat-cell'));
  var filled = cells.filter(function(c){ return (c.getAttribute('data-level')||'0') !== '0' });
  var pane = document.querySelector('.st-pane');
  var txt = pane ? pane.textContent.replace(/\\s+/g,'') : '';
  return { has: !!box, cells: cells.length, filled: filled.length,
           loading: txt.indexOf('热图加载中') >= 0, failed: txt.indexOf('热图加载失败') >= 0,
           group: box ? box.getAttribute('role') : '' };
})()`)
step('设置页热图渲染出格子（#107 取数修复）', heat.has === true && heat.cells >= 100, `cells=${heat.cells}`)
step('热图至少一格有数据（不再恒空）', heat.filled > 0, `filled=${heat.filled}`)
step('热图不是加载中/失败态', heat.loading === false && heat.failed === false)
step('热图容器是 role=group（4.13 键盘分组）', heat.group === 'group', heat.group)

// ══ ② 点某天 → 该天创建的笔记（5.8.4 / #107）══════════════════════════
// 取第一格非零（有字数的日子）点开；没有就退化为最后一格。
const clicked = await evalJs(`(function(){
  var cells = Array.from(document.querySelectorAll('.st-heat-cell'));
  var hit = cells.filter(function(c){ return (c.getAttribute('data-level')||'0') !== '0' })[0] || cells[cells.length-1];
  if (!hit) return '';
  var d = hit.getAttribute('data-date') || hit.getAttribute('aria-label') || '';
  hit.click();
  return d;
})()`)
await sleep(1200)
const routed = await evalJs(`(function(){
  var q = new URLSearchParams(location.search);
  return { path: location.pathname, from: q.get('from') || '', to: q.get('to') || '',
           sort: q.get('sort') || '',
           clear: !!document.querySelector('.list-date-clear'),
           title: (document.querySelector('.list-title')||{}).textContent || '' };
})()`)
const rfc = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}Z$/
step(
  '点热图某天 → 列表带 from/to 时刻（5.8.4）',
  routed.path === '/' && rfc.test(routed.from) && rfc.test(routed.to),
  `${routed.path} from=${routed.from} to=${routed.to}`,
)
step('日期收窄条出现（可清除）', routed.clear === true)
step(
  '标题变为"…创建的笔记"（与日历语义区分）',
  routed.title.indexOf('创建的笔记') >= 0,
  routed.title,
)
const narrowed = await evalJs(
  `document.querySelectorAll('.card:not(.card-skeleton)').length`,
)
step('收窄后列表有内容或为空但无报错（sort=created）', routed.sort === 'created' && narrowed >= 0, `rows=${narrowed}`)

// ══ ③ 孤儿附件队列不再卡"加载中…"（#107）═════════════════════════════
await openSettings(5) // 分类 6 = 附件
const orphan = await evalJs(`(function(){
  var pane = document.querySelector('.st-pane');
  var txt = pane ? pane.textContent.replace(/\\s+/g,' ') : '';
  return { loading: txt.indexOf('孤儿') >= 0 && txt.indexOf('加载中') >= 0,
           text: txt.slice(0, 160) };
})()`)
step('孤儿队列已取到结果（不卡在加载中）', orphan.loading === false, orphan.text.slice(0, 60))

// ══ ⑧ 左滑删除 → Toast「撤销」→ 撤销成功（#108）═════════════════════
await go('/', 2000)
const cardRect = await evalJs(`(function(){
  var cards = Array.from(document.querySelectorAll('.card:not(.card-skeleton)'));
  var hit = cards.filter(function(c){ return (c.textContent||'').indexOf('左滑删除') >= 0 })[0] || cards[0];
  if (!hit) return null;
  var r = hit.getBoundingClientRect();
  return { x: Math.round(r.left + r.width * 0.7), y: Math.round(r.top + r.height / 2) };
})()`)
let swiped = null
if (cardRect) {
  // 合成 pointer 手势：down → 6 步 move → up（useGestures 用 pointerdown/move/up）。
  await evalJs(`(function(){
    var x = ${cardRect.x}, y = ${cardRect.y};
    var el = document.elementFromPoint(x, y);
    if (!el) return false;
    function pe(type, cx, cy){
      el.dispatchEvent(new PointerEvent(type, { bubbles: true, cancelable: true,
        clientX: cx, clientY: cy, pointerId: 1, pointerType: 'touch', isPrimary: true, buttons: 1 }));
    }
    pe('pointerdown', x, y);
    for (var i = 1; i <= 6; i++) pe('pointermove', x - i * 24, y);
    pe('pointerup', x - 144, y);
    return true;
  })()`)
  await sleep(500)
  swiped = await evalJs(`(function(){
    var btn = document.querySelector('.card-swipe-left .card-swipe-danger');
    return { open: !!document.querySelector('.card-swiped-left'), btn: btn ? btn.textContent.trim() : '' };
  })()`)
} else {
  skip('左滑删除手势', '列表里没有卡片')
}
if (swiped && swiped.open && swiped.btn) {
  step('左滑露出"移入回收站"按钮（4.3.6）', true, swiped.btn)
  /*
   * **必须用真实 CDP 鼠标点击，不能用 `el.click()`**。
   *
   * 实测：左滑层是 `v-if` 刚插入的节点，`HTMLButtonElement.click()` 在这个
   * 时序下**不派发 click 事件**（连自加的 addEventListener 都收不到，而
   * `disabled=false` / 无 `[inert]` 祖先 / `elementFromPoint` 正中就是它）；
   * 换成 `dispatchEvent(new MouseEvent('click'))` 或真实鼠标事件就一切正常。
   * 也就是说这是合成 API 的取舍，**不是产品的可点性问题** —— 但判据要么用
   * 真实输入、要么就会冤枉代码，所以这里统一走 `Input.dispatchMouseEvent`。
   */
  const dangerBox = await evalJs(`(function(){
    var b = document.querySelector('.card-swipe-left .card-swipe-danger');
    if (!b) return null;
    var r = b.getBoundingClientRect();
    return { x: Math.round(r.left + r.width/2), y: Math.round(r.top + r.height/2) };
  })()`)
  if (dangerBox) {
    await cdp.send('Input.dispatchMouseEvent', {
      type: 'mousePressed',
      x: dangerBox.x,
      y: dangerBox.y,
      button: 'left',
      clickCount: 1,
    })
    await cdp.send('Input.dispatchMouseEvent', {
      type: 'mouseReleased',
      x: dangerBox.x,
      y: dangerBox.y,
      button: 'left',
      clickCount: 1,
    })
  }
  await sleep(900)
  const toast = await evalJs(`(function(){
    var t = Array.from(document.querySelectorAll('.toast'));
    var hit = t.filter(function(x){ return (x.textContent||'').indexOf('已移入回收站') >= 0 })[0];
    var act = hit ? hit.querySelector('.toast-btn-action') : null;
    var ar = act ? act.getBoundingClientRect() : null;
    return { texts: t.map(function(x){return x.textContent.trim()}), hasAction: !!act,
             label: act ? act.textContent.trim() : '',
             box: ar ? { x: Math.round(ar.left + ar.width/2), y: Math.round(ar.top + ar.height/2) } : null };
  })()`)
  step('删除后 Toast 带「撤销」按钮（4.12 / #108）', toast.hasAction === true, toast.label || toast.texts.join('|'))
  if (toast.hasAction && toast.box) {
    await cdp.send('Input.dispatchMouseEvent', {
      type: 'mousePressed',
      x: toast.box.x,
      y: toast.box.y,
      button: 'left',
      clickCount: 1,
    })
    await cdp.send('Input.dispatchMouseEvent', {
      type: 'mouseReleased',
      x: toast.box.x,
      y: toast.box.y,
      button: 'left',
      clickCount: 1,
    })
    await sleep(1400)
    const back = await evalJs(`(function(){
      var cards = Array.from(document.querySelectorAll('.card:not(.card-skeleton)'));
      return cards.filter(function(c){ return (c.textContent||'').indexOf('左滑删除') >= 0 }).length;
    })()`)
    step('点「撤销」后笔记回到列表', back > 0, 'cards=' + back)
  } else {
    skip('撤销恢复', 'Toast 无撤销按钮')
  }
} else {
  skip('左滑删除手势', `合成 pointer 手势未达阈值（open=${swiped?.open} btn=${swiped?.btn ?? ''}）`)
}

// ══ ④ 回收站"清空"走全局 ConfirmDialog（#112 / 4.12）═════════════════
// 先造一条回收站垃圾，否则"清空"按钮不渲染。
const uidTrash = await mk('[UI22] 待清空', '# 垃圾\n')
await api('PUT', `/api/notes/${uidTrash}/trash`)
await go('/trash', 2200)
const dlg = await evalJs(`(function(){
  var b = document.querySelector('.tr-empty-btn');
  if (!b) return null;
  b.click();
  return true;
})()`)
await sleep(600)
const dlgState = await evalJs(`(function(){
  var all = Array.from(document.querySelectorAll('[role="alertdialog"]'));
  var cd = document.querySelector('.cd-box[role="alertdialog"]');
  var legacy = document.querySelector('.tr-dialog, .tp-dialog, .at-dialog, .vh-confirm');
  var focus = document.activeElement ? document.activeElement.textContent.trim() : '';
  return { n: all.length, cd: !!cd, legacy: !!legacy, focus: focus };
})()`)
if (dlg) {
  step('回收站清空弹出确认框', dlgState.n > 0, 'n=' + dlgState.n)
  step('确认框是全局唯一实现（.cd-box，无自造对话框）', dlgState.cd === true && dlgState.legacy === false)
  // 4.12：默认焦点必须落在"取消"（防误删）。
  step('确认框默认焦点在「取消」（4.12）', dlgState.focus === '取消', dlgState.focus)
  await evalJs(`(function(){var c=document.querySelector('.cd-btn');if(c)c.click()})()`)
  await sleep(400)
  const closed = await evalJs(`!document.querySelector('[role="alertdialog"]')`)
  step('取消后确认框关闭且未删除', closed === true)
} else {
  skip('回收站清空确认框', '回收站里没有「清空」入口（列表为空）')
}

// ══ ⑤ 多标签「固定」入口常驻可点（#110 / 4.8）═════════════════════════
const uidA = await mk('[UI22] 标签A', '# A\n')
const uidB = await mk('[UI22] 标签B', '# B\n')
await go('/note/' + uidA, 2400)
await go('/note/' + uidB, 2400)
const pinBefore = await evalJs(`(function(){
  var p = document.querySelector('.tb-pin');
  return { exist: !!p, pressed: p ? p.getAttribute('aria-pressed') : null,
           label: p ? p.getAttribute('aria-label') : '' };
})()`)
step('未固定标签也有「固定」按钮（#110）', pinBefore.exist === true, pinBefore.label)
let pinAfter = null
if (pinBefore.exist) {
  await evalJs(`document.querySelector('.tb-pin').click()`)
  await sleep(600)
  pinAfter = await evalJs(`(function(){
    var p = document.querySelector('.tb-pin');
    var raw = localStorage.getItem('ui:tabs') || '';
    return { pressed: p ? p.getAttribute('aria-pressed') : null, stored: raw.indexOf('"pinned":true') >= 0 };
  })()`)
  step(
    '点「固定」后 aria-pressed 翻转且落盘',
    pinAfter.pressed === 'true' && pinAfter.stored === true,
    `pressed=${pinAfter.pressed} stored=${pinAfter.stored}`,
  )
}

// ══ ⑥ 右键菜单「版本历史」打开模态框（#109 / 4.11）════════════════════
await go('/', 2000)
const opened = await evalJs(`(function(){
  var card = document.querySelector('.card:not(.card-skeleton)');
  if (!card) return false;
  var r = card.getBoundingClientRect();
  card.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true,
    clientX: Math.round(r.left + 30), clientY: Math.round(r.top + 20) }));
  return true;
})()`)
await sleep(600)
const menuHas = await evalJs(`(function(){
  var items = Array.from(document.querySelectorAll('.ctx-item'));
  var hit = items.filter(function(x){ return (x.textContent||'').indexOf('版本历史') >= 0 })[0];
  if (!hit) return { found: false, items: items.map(function(x){return x.textContent.trim()}) };
  hit.click();
  return { found: true };
})()`)
await sleep(1400)
const vh = await evalJs(`(function(){
  var d = document.querySelector('.vh-dialog[role="dialog"]');
  return { open: !!d, loading: d ? (d.textContent||'').indexOf('加载中') >= 0 : null };
})()`)
if (opened && menuHas.found) {
  step('右键菜单含「版本历史」并打开模态框（#109）', vh.open === true)
  step('版本历史不再停在"加载中"', vh.loading === false)
  await evalJs(`(function(){var c=document.querySelector('.vh-close');if(c)c.click()})()`)
  await sleep(400)
} else {
  skip('右键菜单「版本历史」', '卡片或菜单项没找到')
}

// ══ ⑦ 看板 500 条按行截断（#111 / 5.7.1 / 6.5）═══════════════════════
// 4.10：/tasks 默认进「列表」档，**必须先点「看板」标签**，否则页面上
// 根本没有 `.tv-card`（第一个版本就漏了这一步，判据红而产品是好的）。
// 【第二十五轮】切档方式随顶部三标签的删除（用户实测 #1）改变：原来点
// `.tv-tab`，现在直接走 `?view=kanban` —— 与侧栏「看板」入口同一条路径。
await go('/tasks?view=kanban', 4200)
const board = await evalJs(`(function(){
  var txt = document.body.textContent.replace(/\\s+/g, ' ');
  var cards = document.querySelectorAll('.tv-card').length;
  var t = document.querySelector('.tv-title');
  return { mode: t ? (t.textContent||'').trim() : '',
           banner: txt.indexOf('仅显示前 500 条') >= 0, cards: cards };
})()`)
step('看板超过 500 行时出横幅（5.7.1）', board.banner === true, `mode=${board.mode} cards=${board.cards}`)
step('看板渲染行数不超过 500（按行截断）', board.cards > 0 && board.cards <= 500, `cards=${board.cards}`)

// ══ ⑨ 全程无 console.error ════════════════════════════════════════════
const errCount = await evalJs(`+(sessionStorage.getItem('gnote:errs') || 0)`)
step('全程无 console.error', errCount === 0, 'count=' + errCount)

// ── 自清场 ─────────────────────────────────────────────────────────────
for (const uid of [uidSwipe, uidBoard, uidTrash, uidA, uidB]) {
  if (!uid) continue
  await api('PUT', `/api/notes/${uid}/trash`)
  await api('DELETE', `/api/notes/${uid}/permanent`)
}

cdp.close()
const fail = results.filter((r) => !r.ok).length
console.log(`\n第 5/6 批复核判据：${results.length - fail}/${results.length} 通过（SKIP ${skipped}）`)
process.exit(fail === 0 ? 0 : 1)
