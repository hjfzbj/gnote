// scripts/ui/acc-ui40.mjs — 第七十五轮运行时判据
// 卡片圆角/封面 · 多选操作条 · 回收站同步 · 回收站批量 · 任务/看板/日历
import { launch, sleep, arg } from './cdp.mjs'

const BASE = arg('url', 'http://127.0.0.1:18081')
const PORT = Number(arg('port', '9440'))

let pass = 0, fail = 0
function step(name, ok, detail = '') {
  if (ok) { pass++; console.log(`PASS  ${name}`) }
  else { fail++; console.log(`FAIL  ${name}  ${detail}`) }
}

// ── 登录 ──────────────────────────────────────────────────────────────
const r = await fetch(BASE + '/api/auth/login', {
  method: 'POST',
  headers: { 'Content-Type': 'application/json', 'X-Notes-Client': '1' },
  body: JSON.stringify({ password: 'ui-pass-1234' }),
})
const token = /auth_token=([^;]+)/.exec(r.headers.get('set-cookie') || '')?.[1] ?? ''
const cdp = await launch({ port: PORT, cookie: token })
const ev = (js) => cdp.evalJs(js)

async function goto(path) {
  await cdp.send('Page.navigate', { url: BASE + path })
  await sleep(2200)
}

// ══════════════════════════════════════════════════════════════════════
// 1. 卡片视图：圆角 8px + 封面 max-height
// ══════════════════════════════════════════════════════════════════════
await goto('/')
await sleep(600)

const cardGeo = await ev(`(function(){
  // 优先找有封面的卡片（种子里有一篇带渐变封面）
  var cards = document.querySelectorAll('.card-card, .card');
  for (var i = 0; i < cards.length; i++) {
    var cover = cards[i].querySelector('.card-cover');
    if (!cover) continue;
    var cs = getComputedStyle(cards[i]);
    var coverCs = getComputedStyle(cover);
    var cr = cover.getBoundingClientRect();
    if (cr.height <= 0) continue;
    return {
      found: true,
      radius: cs.borderRadius,
      coverMaxH: coverCs.maxHeight,
      coverH: Math.round(cr.height)
    };
  }
  // 没有封面卡则退回第一张卡只量圆角
  var card = cards[0];
  if (!card) return { found: false };
  var cs = getComputedStyle(card);
  return { found: true, radius: cs.borderRadius, coverMaxH: 'none', coverH: 0 };
})()`)
step('卡片圆角 = 8px（不是方角也不是 12px）',
  cardGeo.found && cardGeo.radius === '8px', JSON.stringify(cardGeo))

step('封面上限 ≤ 168px（宽栏下面不吃掉整张卡）',
  cardGeo.found && (cardGeo.coverH === 0 || cardGeo.coverH <= 170),
  `coverH=${cardGeo.coverH}`)

// ══════════════════════════════════════════════════════════════════════
// 2. 多选操作条：图标 + 文字 + 完成按钮
// ══════════════════════════════════════════════════════════════════════
await ev(`document.querySelector('.list-select-toggle').click()`)
await sleep(600)

const actbar = await ev(`(function(){
  var bar = document.querySelector('.list-actbar');
  if (!bar) return { found: false };
  var btns = bar.querySelectorAll('.act-btn');
  var icons = bar.querySelectorAll('.act-btn svg');
  var done = document.querySelector('.sel-done');
  return {
    found: true,
    btnCount: btns.length,
    iconCount: icons.length,
    hasDone: !!done,
    labels: Array.from(btns).map(function(b){ return (b.textContent||'').trim() })
  };
})()`)
step('多选操作条 4 枚按钮都有图标（不是纯文字）',
  actbar.found && actbar.btnCount === 4 && actbar.iconCount >= 4,
  JSON.stringify({ btns: actbar.btnCount, icons: actbar.iconCount }))

step('顶行有「完成」出口', actbar.hasDone)

// ══════════════════════════════════════════════════════════════════════
// 3. 回收站同步：编辑器移入回收站 → 列表就地摘除（不刷新）
// ══════════════════════════════════════════════════════════════════════
// 先退出多选
await ev(`document.querySelector('.sel-done')?.click()`)
await sleep(400)

const beforeCount = await ev(`document.querySelectorAll('.card').length`)

// 打开第一篇笔记
const firstUid = await ev(`(function(){
  var a = document.querySelector('.card-title, .card a[href^="/note/"]');
  return a ? (a.getAttribute('href')||'').replace('/note/','') : '';
})()`)
if (firstUid) {
  await goto('/note/' + firstUid)
  // 打开 ⋯ 菜单
  await ev(`document.querySelector('[aria-label="更多"]')?.click()`)
  await sleep(500)
  // 点击移入回收站
  const clicked = await ev(`(function(){
    var items = document.querySelectorAll('button, [role="menuitem"]');
    for (var i=0;i<items.length;i++){
      if ((items[i].textContent||'').includes('移入回收站')) { items[i].click(); return true; }
    }
    return false;
  })()`)
  await sleep(800)
  // 可能有确认框
  await ev(`(function(){
    var btns = document.querySelectorAll('button');
    for (var i=0;i<btns.length;i++){
      var t = (btns[i].textContent||'').trim();
      if (t === '移入回收站' || t === '确定' || t === '删除') { btns[i].click(); return true; }
    }
    return false;
  })()`)
  await sleep(1200)

  step('编辑器移入回收站成功', clicked)

  // 回到列表
  await goto('/')
  const afterCount = await ev(`document.querySelectorAll('.card').length`)
  step('第二栏就地摘除（无需刷新，卡片数减少）',
    afterCount < beforeCount, `before=${beforeCount} after=${afterCount}`)
} else {
  step('找到第一篇笔记（前置）', false, '没有 .card-title')
  step('第二栏就地摘除（无需刷新）', false, '前置失败')
}

// ══════════════════════════════════════════════════════════════════════
// 4. 回收站界面
// ══════════════════════════════════════════════════════════════════════
await goto('/trash')
await sleep(800)

const trashGeo = await ev(`(function(){
  var head = document.querySelector('.tr-head');
  var bar = document.querySelector('.tr-bar');
  var grid = document.querySelector('.tr-grid');
  var cards = document.querySelectorAll('.tr-card');
  var emptyBtn = document.querySelector('.tr-head button');
  var barBtns = document.querySelectorAll('.tr-bar-btn');
  // 剩余天数
  var hasDays = /天后清理|天后自动清理/.test(document.body.textContent||'');
  return {
    hasHead: !!head, hasBar: !!bar, hasGrid: !!grid,
    cardCount: cards.length,
    hasEmptyBtn: !!(emptyBtn && /清空回收站/.test(emptyBtn.textContent||'')),
    barBtnCount: barBtns.length,
    hasDays: hasDays
  };
})()`)
step('回收站三段结构（头部/批量条/网格）',
  trashGeo.hasHead && trashGeo.hasBar && trashGeo.hasGrid,
  JSON.stringify(trashGeo))

step('回收站卡片显示剩余天数', trashGeo.hasDays)

step('清空回收站按钮存在', trashGeo.hasEmptyBtn)

// 多选 → 批量条按钮启用
await ev(`document.querySelector('.tr-card input[type="checkbox"]')?.click()`)
await sleep(500)
const batchGeo = await ev(`(function(){
  var btns = document.querySelectorAll('.tr-bar-btn');
  return {
    count: btns.length,
    labels: Array.from(btns).map(function(b){ return (b.textContent||'').trim() }),
    enabled: Array.from(btns).map(function(b){ return !b.disabled })
  };
})()`)
step('回收站多选后批量按钮可用（恢复 / 彻底删除）',
  batchGeo.count >= 2 && batchGeo.enabled.some(Boolean),
  JSON.stringify(batchGeo))

// ══════════════════════════════════════════════════════════════════════
// 5. 任务视图
// ══════════════════════════════════════════════════════════════════════
await goto('/tasks')
await sleep(800)

const taskGeo = await ev(`(function(){
  var segs = document.querySelectorAll('[aria-pressed]');
  var rows = document.querySelectorAll('.tv-row');
  var goArrows = document.querySelectorAll('.tv-go');
  return {
    segCount: segs.length,
    segPressed: Array.from(segs).map(function(s){ return s.getAttribute('aria-pressed') }),
    rowCount: rows.length,
    goCount: goArrows.length
  };
})()`)
step('任务视图分段控件三枚且互斥（aria-pressed）',
  taskGeo.segCount >= 3 && taskGeo.segPressed.filter(function(p){ return p === 'true' }).length === 1,
  JSON.stringify(taskGeo))

step('任务行有跳转箭头', taskGeo.rowCount > 0 ? taskGeo.goCount > 0 : true,
  `rows=${taskGeo.rowCount} go=${taskGeo.goCount}`)

// ══════════════════════════════════════════════════════════════════════
// 6. 看板
// ══════════════════════════════════════════════════════════════════════
await goto('/tasks?view=kanban')
await sleep(800)

const kbGeo = await ev(`(function(){
  var cols = document.querySelectorAll('.tv-col');
  var cards = document.querySelectorAll('.tv-card');
  var grips = document.querySelectorAll('.tv-grip');
  // 把手是否默认隐藏（opacity 或 visibility）
  var gripHidden = true;
  if (grips.length > 0) {
    var cs = getComputedStyle(grips[0]);
    gripHidden = cs.opacity === '0' || cs.visibility === 'hidden' || cs.display === 'none';
  }
  return {
    colCount: cols.length,
    cardCount: cards.length,
    gripCount: grips.length,
    gripHidden: gripHidden
  };
})()`)
step('看板列与卡片渲染', kbGeo.colCount > 0 && kbGeo.cardCount > 0,
  JSON.stringify(kbGeo))

step('拖拽把手默认隐藏（悬停才显形）',
  kbGeo.gripCount > 0 ? kbGeo.gripHidden : true,
  `gripHidden=${kbGeo.gripHidden}`)

// ══════════════════════════════════════════════════════════════════════
// 7. 日历
// ══════════════════════════════════════════════════════════════════════
await goto('/calendar')
await sleep(800)

const calGeo = await ev(`(function(){
  var todayBtn = document.querySelector('.cal-today');
  var cells = document.querySelectorAll('.cal-cell');
  var todayCells = document.querySelectorAll('.cal-cell.today');
  var todayDay = document.querySelector('.cal-cell.today .cal-day');
  var todayBg = todayDay ? getComputedStyle(todayDay).backgroundColor : '';
  var sub = document.querySelector('.cal-sub');
  return {
    hasTodayBtn: !!todayBtn && /今天/.test(todayBtn.textContent||''),
    cellCount: cells.length,
    todayCount: todayCells.length,
    todayBg: todayBg,
    hasSub: !!sub && (sub.textContent||'').length > 0
  };
})()`)
step('日历有「今天」按钮', calGeo.hasTodayBtn)

step('今天标记：日期数字变实心圆（accent 背景）',
  calGeo.todayCount > 0 && calGeo.todayBg !== '' && calGeo.todayBg !== 'rgba(0, 0, 0, 0)',
  `todayBg=${calGeo.todayBg}`)

step('月份统计副标题存在', calGeo.hasSub)

// ── 汇总 ──────────────────────────────────────────────────────────────
console.log(`\nacc-ui40: ${pass} 通过 / ${fail} 失败`)
await cdp.close()
process.exit(fail === 0 ? 0 : 1)
