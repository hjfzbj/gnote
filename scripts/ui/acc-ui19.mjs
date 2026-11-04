// 第二十五轮 · 用户实测 8 个问题的正式判据（acc-ui19）。
//
// 八个问题一条主线：**九个第三栏视图是"固定画布"上的外来户** —— 视图根
// 没有按 `.shell-main` 的画布补偿收敛宽度，右缘整体落在视口外（1600 视口
// 下 right=2160）。用户看到的"没有管理功能 / 没有删除添加 / 超出屏幕"
// 大多是按钮在屏幕外，不是没实现。
//
// 判据全集：
//   A. 布局总因：九个视图右缘 ≤ 视口（展开 + 折叠侧栏两态；附 1280 档抽测）
//   B. 问题 1：任务/看板视图无顶部三标签，标题正确，侧栏入口仍在
//   C. 问题 6：收藏/归档切换 + 侧栏高亮 + 空态文案/提示 + 无新建按钮
//      + 空态无按钮 + 有内容时正常显示 + 选择按钮保留
//   D. 问题 7：空标签空态无"创建笔记"按钮，顶部创建按钮存在且提示建在该标签下
//   E. 问题 8：多选态跨导航退出（按钮回到非按下、选择行消失）
//   F. 问题 2：模板管理（布局 + 新建/编辑/删除 + 用此模板新建跳编辑态）
//   G. 问题 4：标签管理（布局 + 查看笔记 + 新建 + 改名保关联 + 删除级联
//      + 409 撞名走合并）
//   H. 问题 5：附件管理（布局 + 打开引用笔记 + 恢复关联模态 fixed 全视口 + Esc）
//   I. 问题 3：导入导出（布局 + 文件按钮有样式 + input 约束在 + 点击开选择器）
//
// 运行（需 18080 已在服且二进制内嵌本轮 dist）：
//   node scripts/ui/acc-ui19.mjs [--url=...] [--pw=...]
import { launch, sleep, arg } from './cdp.mjs'

const BASE = arg('url', 'http://127.0.0.1:18080')
const PW = arg('pw', 'ui-pass-1234')
const VW = 1600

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

// ── 登录 + 造数据前置 ───────────────────────────────────────────────────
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
const mk = async (title, content = '正文') => {
  const r = await api('POST', '/api/notes', { title, content })
  return r.json?.data?.uid ?? r.json?.uid ?? null
}

// 清场：只删 [ 前缀的测试数据（不碰非测试数据）。
{
  const listed = await api('GET', '/api/notes?limit=200')
  const rows = listed.json?.data ?? []
  const mine = rows.filter((r) => typeof r.title === 'string' && r.title.startsWith('['))
  console.log(`  清场：笔记 ${mine.length} 篇`)
  for (const r of mine) {
    await api('PUT', `/api/notes/${r.uid}/trash`)
    await api('DELETE', `/api/notes/${r.uid}/permanent`)
  }
  const tl = await api('GET', '/api/tags')
  const tgs = ((tl.json?.data ?? tl.json) ?? []).filter((t) => typeof t.name === 'string' && t.name.startsWith('['))
  console.log(`  清场：标签 ${tgs.length} 个`)
  for (const t of tgs) await api('DELETE', `/api/tags/${t.id}`)
  await api('DELETE', '/api/attachments/orphans')
}

// ── CDP ────────────────────────────────────────────────────────────────
const cdp = await launch({ url: BASE, cookie: COOKIE, port: 9541, width: VW, height: 900 })
await cdp.setViewport(VW, 900)
const evalJs = (s) => cdp.evalJs(s)
const go = async (path, wait = 2600) => {
  await cdp.send('Page.navigate', { url: BASE + path })
  await sleep(wait)
}
const rightOf = async (sel) =>
  evalJs(`(function(){ var e = document.querySelector('${sel}'); if(!e) return null; return Math.round(e.getBoundingClientRect().right) })()`)
const rectOf = async (sel) =>
  evalJs(`(function(){ var e = document.querySelector('${sel}'); if(!e) return null; var r = e.getBoundingClientRect(); return [Math.round(r.left),Math.round(r.top),Math.round(r.width),Math.round(r.height)] })()`)
const count = async (sel) => (await evalJs(`document.querySelectorAll('${sel}').length`)) ?? -1
const textOf = async (sel) =>
  evalJs(`(function(){ var e = document.querySelector('${sel}'); return e ? (e.textContent||'').trim() : null })()`)
const attrOf = async (sel, attr) =>
  evalJs(`(function(){ var e = document.querySelector('${sel}'); return e ? e.getAttribute('${attr}') : null })()`)
const clickEl = async (sel, idx = 0) =>
  evalJs(`(function(){ var els = document.querySelectorAll('${sel}'); var el = els[${idx}]; if(!el) return false; el.scrollIntoView({block:'nearest'}); el.click(); return true })()`)
/** 点侧栏项（快速访问/视图是 button.side-item，标签节点是 div.side-node）。
 *  取 `.side-text` 子元素的文本做匹配 —— 侧栏节点的 textContent 尾部还挂着
 *  笔记数（如 "[空标签甲]0"），精确匹配整个 textContent 会永远点不中。 */
const clickSide = async (text) =>
  evalJs(`(function(){
    var els = document.querySelectorAll('.side-item, .side-node');
    for (var i = 0; i < els.length; i++) {
      var sp = els[i].querySelector('.side-text');
      var t = (sp ? sp.textContent : els[i].textContent || '').trim();
      if (t === '${text}') { els[i].scrollIntoView({block:'nearest'}); els[i].click(); return true }
    }
    return false
  })()`)
const setInput = async (sel, val) =>
  evalJs(`(function(){
    var el = document.querySelector('${sel}'); if (!el) return false;
    el.focus(); el.value = '${val}';
    el.dispatchEvent(new Event('input', { bubbles: true }));
    return el.value === '${val}';
  })()`)
const pressEsc = () =>
  evalJs(`document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true })); true`)

// ═══ A. 布局总因：九视图右缘 ≤ 视口 ═══════════════════════════════════
console.log('\n── A. 布局：九视图右缘 ──')
const VIEW_MAP = [
  ['/tasks', '.tasks'],
  ['/tasks?view=kanban', '.tasks'],
  ['/calendar', '.cal'],
  ['/graph', '.graph'],
  ['/trash', '.trash'],
  ['/tags', '.tags'],
  ['/templates', '.tpl'],
  ['/attachments', '.att'],
  ['/transfer', '.tr'],
]
for (const [path, sel] of VIEW_MAP) {
  await go(path)
  const r = await rightOf(sel)
  step(`A 布局 ${path}（${sel}）右缘≤视口`, r !== null && r <= VW + 1, `right=${r}`)
}
// 折叠侧栏后（画布补偿量变小，视图根应变宽且仍不超屏）。
await go('/tags')
await clickEl('.side-collapse')
await sleep(600)
const rc = await rightOf('.tags')
step('A 布局 /tags 折叠侧栏后右缘≤视口', rc !== null && rc <= VW + 1, `right=${rc}`)
const collapsed = await attrOf('.side', 'class')
step('A 侧栏确实进入折叠态', (collapsed ?? '').indexOf('side-collapsed') >= 0, collapsed)
await clickEl('.side-collapse')
await sleep(600)
// 1280 档抽测（>1081 画布门槛，媒体查询生效）。
await cdp.setViewport(1280, 800)
await go('/tags')
const r1280 = await rightOf('.tags')
step('A 布局 1280 档 /tags 右缘≤视口', r1280 !== null && r1280 <= 1281, `right=${r1280}`)
await cdp.setViewport(VW, 900)

// ═══ B. 问题 1：任务/看板无冗余三标签 ═════════════════════════════════
console.log('\n── B. 任务/看板视图 ──')
await go('/tasks')
step('B /tasks 无 .tv-tabs', (await count('.tv-tabs')) === 0)
step('B /tasks 无 .tv-tab', (await count('.tv-tab')) === 0)
const bt1 = await textOf('.tv-title')
step('B /tasks 标题为「任务」', bt1 === '任务', String(bt1))
await go('/tasks?view=kanban')
const bt2 = await textOf('.tv-title')
step('B 看板标题为「看板」', bt2 === '看板', String(bt2))
const sideTexts = await evalJs(`(function(){
  var out = [];
  var els = document.querySelectorAll('.side-item');
  for (var i = 0; i < els.length; i++) out.push((els[i].textContent||'').trim());
  return out;
})()`)
const navOk = ['任务', '看板', '日历'].every((t) => (sideTexts ?? []).indexOf(t) >= 0)
step('B 侧栏仍有任务/看板/日历入口（导航不丢）', navOk, JSON.stringify(sideTexts))

// ═══ C. 问题 6：收藏/归档 ═════════════════════════════════════════════
console.log('\n── C. 收藏 / 归档 ──')
await clickSide('收藏')
await sleep(1400)
const ct1 = await textOf('.list-title')
step('C 点收藏：标题切为「收藏」', ct1 === '收藏', String(ct1))
const ce1 = await textOf('.list-empty-text')
step('C 收藏空态文案', ce1 === '还没有收藏的笔记', String(ce1))
const ceh = await textOf('.list-empty-hint')
step('C 收藏空态有产生方式提示', (ceh ?? '').indexOf('星标') >= 0, String(ceh))
step('C 收藏空态无按钮（.list-empty-btn）', (await count('.list-empty-btn')) === 0)
const cact = await textOf('.side-active')
step('C 侧栏收藏项高亮', cact === '收藏', String(cact))

await clickSide('归档')
await sleep(1400)
const ct2 = await textOf('.list-title')
step('C 点归档：标题切为「归档」', ct2 === '归档', String(ct2))
const ce2 = await textOf('.list-empty-text')
step('C 归档空态文案', ce2 === '还没有归档的笔记', String(ce2))

// 造一篇收藏笔记 → 有内容时应正常显示，且无新建/从模板按钮。
const favUid = await mk('[收藏甲]', '收藏内容')
await api('PUT', `/api/notes/${favUid}/favorite`, { value: true })
await clickSide('收藏')
await sleep(1400)
const cardsFav = await count('.card[data-uid]')
step('C 收藏有内容时显示该笔记', cardsFav === 1, `cards=${cardsFav}`)
step('C 收藏视图无新建按钮（.list-new）', (await count('.list-new')) === 0)
// 【第七十七轮】「从模板新建」已并入新建分体按钮的尾段（.list-new-caret），
// 与 .list-new 同进退，故这里改钉尾段 —— 否则这条断言会永远为真（选择器消失）。
step('C 收藏视图无新建的变体尾段（.list-new-caret）', (await count('.list-new-caret')) === 0)
step('C 收藏视图选择按钮保留', (await count('.list-select-toggle')) === 1)

// ═══ D. 问题 7：空标签空态无按钮 ══════════════════════════════════════
console.log('\n── D. 空标签空态 ──')
// 走 UI 路径建（管理页新建 → 保存）：建完侧栏应能看见并点中该标签 ——
// 这同时验证"管理页的变更侧栏会刷新"（gnote:notes-changed 通路）。
await go('/tags')
await clickEl('.tg-new')
await sleep(700)
await setInput('.tg-dialog .tg-field input', '[空标签甲]')
await clickEl('.tg-dialog .tg-btn.primary')
await sleep(2200)
const sideHas = await evalJs(`(function(){
  var els = document.querySelectorAll('.side-node .side-text');
  for (var i = 0; i < els.length; i++) if ((els[i].textContent||'').trim() === '[空标签甲]') return true
  return false
})()`)
step('D 管理页新建后侧栏出现该标签', sideHas === true)
const clickedEmpty = await clickSide('[空标签甲]')
step('D 侧栏能点到空标签', clickedEmpty === true)
await sleep(1400)
const dt1 = await textOf('.list-title')
step('D 点空标签：标题=标签名', dt1 === '[空标签甲]', String(dt1))
const de1 = await textOf('.list-empty-text')
step('D 空标签空态文案', de1 === '这个标签下还没有笔记', String(de1))
step('D 空标签空态无创建笔记按钮', (await count('.list-empty-btn')) === 0)
step('D 空标签顶部创建按钮存在', (await count('.list-new')) === 1)
const dnh = await attrOf('.list-new', 'title')
step('D 创建按钮提示建在该标签下', (dnh ?? '').indexOf('[空标签甲]') >= 0, String(dnh))

// ═══ E. 问题 8：多选态跨导航退出 ══════════════════════════════════════
console.log('\n── E. 多选态跨导航 ──')
await mk('[多选1]', 'x')
await mk('[多选2]', 'y')
await clickSide('全部笔记')
await sleep(1400)
await clickEl('.list-select-toggle')
await sleep(700)
const pressedBefore = await attrOf('.list-select-toggle', 'aria-pressed')
step('E 进入多选：按钮按下', pressedBefore === 'true', String(pressedBefore))
await clickEl('.card[data-uid] .card-check input', 0)
await sleep(700)
const selCount = await textOf('.list-count')
step('E 选中一篇后有计数', (selCount ?? '').indexOf('已选 1 篇') >= 0, String(selCount))
await clickSide('收藏')
await sleep(1400)
const pressedAfter = await attrOf('.list-select-toggle', 'aria-pressed')
step('E 跨导航后按钮回到非按下', pressedAfter === 'false', String(pressedAfter))
step('E 跨导航后选择行消失', (await count('.list-selrow')) === 0)

// ═══ F. 问题 2：模板管理 ══════════════════════════════════════════════
console.log('\n── F. 模板管理 ──')
await go('/templates')
const rf = await rightOf('.tpl')
step('F 布局右缘≤视口', rf !== null && rf <= VW + 1, `right=${rf}`)
// 新建
await clickEl('.tp-new')
await sleep(600)
const formShown = await count('.tp-detail .tp-field input')
step('F 新建表单出现', formShown === 1, `inputs=${formShown}`)
await setInput('.tp-detail .tp-field input', '[模板甲]')
await clickEl('.tp-detail .tp-btn.primary')
await sleep(1200)
const tplNames = await evalJs(`(function(){
  var out = [];
  var els = document.querySelectorAll('.tp-item-name');
  for (var i = 0; i < els.length; i++) out.push((els[i].textContent||'').trim());
  return out;
})()`)
step('F 新建模板成功（列表出现）', (tplNames ?? []).indexOf('[模板甲]') >= 0, JSON.stringify(tplNames))
// 选中它 → 三个动作按钮（用此模板新建 / 编辑 / 删除）
await evalJs(`(function(){
  var els = document.querySelectorAll('.tp-item');
  for (var i = 0; i < els.length; i++) {
    if ((els[i].textContent||'').indexOf('[模板甲]') >= 0) { els[i].click(); return true }
  }
  return false
})()`)
await sleep(700)
const actBtns = await evalJs(`(function(){
  var out = [];
  var els = document.querySelectorAll('.tp-detail .tp-acts .tp-btn');
  for (var i = 0; i < els.length; i++) out.push((els[i].textContent||'').trim());
  return out;
})()`)
step('F 详情区三个动作按钮', JSON.stringify(actBtns) === JSON.stringify(['用此模板新建', '编辑', '删除']), JSON.stringify(actBtns))
// 用此模板新建 → 走外壳转发进编辑态
await clickEl('.tp-detail .tp-acts .tp-btn.primary', 0)
await sleep(2200)
const fPath = await evalJs('location.pathname')
step('F 用此模板新建进入编辑态', (fPath ?? '').indexOf('/note/') === 0, String(fPath))
// 删除（真删自建模板）
await go('/templates')
await evalJs(`(function(){
  var els = document.querySelectorAll('.tp-item');
  for (var i = 0; i < els.length; i++) {
    if ((els[i].textContent||'').indexOf('[模板甲]') >= 0) { els[i].click(); return true }
  }
  return false
})()`)
await sleep(700)
await clickEl('.tp-detail .tp-acts .tp-btn.danger', 0)
await sleep(700)
const cdBox = await count('.cd-box')
step('F 删除弹确认框', cdBox === 1)
if (cdBox === 1) {
  await clickEl('.cd-btn.is-danger', 0)
  await sleep(1200)
  const tplNames2 = await evalJs(`(function(){
    var out = [];
    var els = document.querySelectorAll('.tp-item-name');
    for (var i = 0; i < els.length; i++) out.push((els[i].textContent||'').trim());
    return out;
  })()`)
  step('F 确认后模板被删除', (tplNames2 ?? []).indexOf('[模板甲]') < 0, JSON.stringify(tplNames2))
}

// ═══ G. 问题 4：标签管理 ══════════════════════════════════════════════
console.log('\n── G. 标签管理 ──')
await go('/tags')
const rg = await rightOf('.tags')
step('G 布局右缘≤视口', rg !== null && rg <= VW + 1, `right=${rg}`)
// 每行三个按钮
const rowBtns = await evalJs(`(function(){
  var row = document.querySelector('.tg-row');
  if (!row) return null;
  var out = [];
  var els = row.querySelectorAll('.tg-act');
  for (var i = 0; i < els.length; i++) out.push((els[i].textContent||'').trim());
  return out;
})()`)
step('G 标签行三个动作按钮', JSON.stringify(rowBtns) === JSON.stringify(['查看笔记', '编辑', '删除']), JSON.stringify(rowBtns))

// 建两个标签（API，快）；G-UI 新建另测一次。
const tagA = await api('POST', '/api/tags', { name: '[标签A]', color: '#3b82f6' })
const tagB = await api('POST', '/api/tags', { name: '[标签B]', color: '#10b981' })
const tagAId = tagA.json?.data?.id ?? tagA.json?.id ?? null
const tagBId = tagB.json?.data?.id ?? tagB.json?.id ?? null
// 一篇笔记打上 [标签B]（验证改名保关联与合并迁移）。
const noteB = await mk('[标签笔记B]', '内容B')
await api('PUT', `/api/notes/${noteB}/tags`, { tagIds: [tagBId] })

// UI 新建一次（[标签C]，随后在合并/删除流程外单删）。
await clickEl('.tg-new')
await sleep(700)
await setInput('.tg-dialog .tg-field input', '[标签C]')
await clickEl('.tg-dialog .tg-btn.primary')
// save() 内部是 closeEditor + await load()：收集必须等 load 落地，
// 否则读到的是加载前的旧列表（复测实测 1200ms 不够、2200ms 稳）。
await sleep(2200)
const gNames = await evalJs(`(function(){
  var out = [];
  var els = document.querySelectorAll('.tg-name');
  for (var i = 0; i < els.length; i++) out.push((els[i].textContent||'').trim());
  return out;
})()`)
step('G UI 新建标签成功', (gNames ?? []).indexOf('[标签C]') >= 0, JSON.stringify(gNames))

// 查看笔记：点 [标签B] 行的"查看笔记" → 中间栏标题=标签名
await evalJs(`(function(){
  var rows = document.querySelectorAll('.tg-row');
  for (var i = 0; i < rows.length; i++) {
    var nm = rows[i].querySelector('.tg-name');
    if (nm && (nm.textContent||'').trim() === '[标签B]') {
      var btns = rows[i].querySelectorAll('.tg-act');
      for (var j = 0; j < btns.length; j++) {
        if ((btns[j].textContent||'').trim() === '查看笔记') { btns[j].scrollIntoView({block:'nearest'}); btns[j].click(); return true }
      }
    }
  }
  return false
})()`)
await sleep(1500)
const gView = await textOf('.list-title')
step('G 查看笔记：中间栏切到该标签', gView === '[标签B]', String(gView))

// 改名保关联：编辑 [标签B] → [标签B-改]
await go('/tags')
await evalJs(`(function(){
  var rows = document.querySelectorAll('.tg-row');
  for (var i = 0; i < rows.length; i++) {
    var nm = rows[i].querySelector('.tg-name');
    if (nm && (nm.textContent||'').trim() === '[标签B]') {
      var btns = rows[i].querySelectorAll('.tg-act');
      for (var j = 0; j < btns.length; j++) {
        if ((btns[j].textContent||'').trim() === '编辑') { btns[j].scrollIntoView({block:'nearest'}); btns[j].click(); return true }
      }
    }
  }
  return false
})()`)
await sleep(700)
await setInput('.tg-dialog .tg-field input', '[标签B-改]')
await clickEl('.tg-dialog .tg-btn.primary')
await sleep(2000)
const renamed = await evalJs(`(function(){
  var out = [];
  var els = document.querySelectorAll('.tg-name');
  for (var i = 0; i < els.length; i++) out.push((els[i].textContent||'').trim());
  return out;
})()`)
step('G 改名成功（列表更新）', (renamed ?? []).indexOf('[标签B-改]') >= 0 && (renamed ?? []).indexOf('[标签B]') < 0, JSON.stringify(renamed))
const byTag = await api('GET', `/api/notes?tagId=${tagBId}&limit=200`)
const hitRows = (byTag.json?.data ?? []).filter((r) => r.uid === noteB)
step('G 改名后笔记关联保留（按 tagId 仍命中）', hitRows.length === 1, `hit=${hitRows.length}`)

// 删除级联：删 [标签A] → 确认框 → 确认 → 标签消失、笔记不受影响
const noteA = await mk('[标签笔记A]', '内容A')
await api('PUT', `/api/notes/${noteA}/tags`, { tagIds: [tagAId] })
await evalJs(`(function(){
  var rows = document.querySelectorAll('.tg-row');
  for (var i = 0; i < rows.length; i++) {
    var nm = rows[i].querySelector('.tg-name');
    if (nm && (nm.textContent||'').trim() === '[标签A]') {
      var btns = rows[i].querySelectorAll('.tg-act');
      for (var j = 0; j < btns.length; j++) {
        if ((btns[j].textContent||'').trim() === '删除') { btns[j].scrollIntoView({block:'nearest'}); btns[j].click(); return true }
      }
    }
  }
  return false
})()`)
await sleep(700)
const gCd = await count('.cd-box')
step('G 删除弹确认框（写明只移除关联）', gCd === 1, `boxes=${gCd}`)
if (gCd === 1) {
  const gDetail = await textOf('.cd-detail')
  step('G 删除确认文案含"笔记本身不受影响"', (gDetail ?? '').indexOf('笔记本身不受影响') >= 0, String(gDetail))
  await clickEl('.cd-btn.is-danger', 0)
  await sleep(2000)
  const afterDel = await evalJs(`(function(){
    var out = [];
    var els = document.querySelectorAll('.tg-name');
    for (var i = 0; i < els.length; i++) out.push((els[i].textContent||'').trim());
    return out;
  })()`)
  step('G 确认后标签被删除', (afterDel ?? []).indexOf('[标签A]') < 0, JSON.stringify(afterDel))
  const noteStill = await api('GET', `/api/notes/${noteA}`)
  step('G 删除标签后笔记仍在', noteStill.status === 200, `status=${noteStill.status}`)
}

// 409 撞名 → 合并：把 [标签B-改] 改名成 [标签A]（A 已删，重建一个供撞名）
await api('POST', '/api/tags', { name: '[标签A]', color: '#3b82f6' })
await go('/tags')
await evalJs(`(function(){
  var rows = document.querySelectorAll('.tg-row');
  for (var i = 0; i < rows.length; i++) {
    var nm = rows[i].querySelector('.tg-name');
    if (nm && (nm.textContent||'').trim() === '[标签B-改]') {
      var btns = rows[i].querySelectorAll('.tg-act');
      for (var j = 0; j < btns.length; j++) {
        if ((btns[j].textContent||'').trim() === '编辑') { btns[j].scrollIntoView({block:'nearest'}); btns[j].click(); return true }
      }
    }
  }
  return false
})()`)
await sleep(700)
await setInput('.tg-dialog .tg-field input', '[标签A]')
await clickEl('.tg-dialog .tg-btn.primary')
await sleep(900)
const mCd = await count('.cd-box')
step('G 撞名弹合并确认框', mCd === 1, `boxes=${mCd}`)
if (mCd === 1) {
  const mDetail = await textOf('.cd-detail')
  const mTitle = await textOf('.cd-title')
  step('G 合并确认文案含两边标签名', (mTitle ?? '').indexOf('[标签A]') >= 0 && (mTitle ?? '').indexOf('[标签B-改]') >= 0, String(mTitle))
  await clickEl('.cd-btn.is-danger', 0)
  // 合并是"拉全量 uid → 分批 addTag → 删源标签"三段，比普通保存重。
  await sleep(2600)
  const afterMerge = await evalJs(`(function(){
    var out = [];
    var els = document.querySelectorAll('.tg-name');
    for (var i = 0; i < els.length; i++) out.push((els[i].textContent||'').trim());
    return out;
  })()`)
  step('G 合并后源标签消失', (afterMerge ?? []).indexOf('[标签B-改]') < 0, JSON.stringify(afterMerge))
  const noteB2 = await api('GET', `/api/notes/${noteB}`)
  const tagsOf = (noteB2.json?.data?.tags ?? []).map((t) => t.name)
  step('G 合并后笔记改挂目标标签', (tagsOf ?? []).indexOf('[标签A]') >= 0 && (tagsOf ?? []).indexOf('[标签B-改]') < 0, JSON.stringify(tagsOf))
}

// ═══ H. 问题 5：附件管理 ══════════════════════════════════════════════
console.log('\n── H. 附件管理 ──')
await go('/attachments')
const rh = await rightOf('.att')
step('H 布局右缘≤视口', rh !== null && rh <= VW + 1, `right=${rh}`)
step('H 有待清理队列区', (await count('.at-section')) >= 2, `sections=${await count('.at-section')}`)
// 上传一个 1x1 PNG 关联到 [收藏甲]，再造一个孤儿（DELETE 断链）。
const PNG = Buffer.from(
  '89504e470d0a1a0a0000000d49484452000000010000000108060000001f15c4890000000a49444154789c63000100000500010d0a2db40000000049454e44ae426082',
  'hex',
)
{
  const fd = new FormData()
  fd.append('file', new Blob([PNG], { type: 'image/png' }), 'diagram.png')
  const up = await fetch(BASE + '/api/attachments?noteUid=' + favUid, {
    method: 'POST',
    headers: { 'X-Notes-Client': '1', Cookie: 'auth_token=' + COOKIE },
    body: fd,
  })
  const j = await up.json().catch(() => null)
  const attUid = j?.data?.uid ?? j?.uid ?? null
  step('H 上传附件成功', up.status === 200 || up.status === 201, `status=${up.status}`)
  await go('/attachments')
  const attNames = await evalJs(`(function(){
    var out = [];
    var els = document.querySelectorAll('.at-name');
    for (var i = 0; i < els.length; i++) out.push((els[i].textContent||'').trim());
    return out;
  })()`)
  step('H 全部附件区显示该附件', (attNames ?? []).indexOf('diagram.png') >= 0, JSON.stringify(attNames))
  const openIdx = await evalJs(`(function(){
    var rows = document.querySelectorAll('.at-section:last-child .at-row');
    for (var i = 0; i < rows.length; i++) {
      var nm = rows[i].querySelector('.at-name');
      if (nm && (nm.textContent||'').trim() === 'diagram.png') {
        var btns = rows[i].querySelectorAll('.at-act');
        for (var j = 0; j < btns.length; j++) {
          if ((btns[j].textContent||'').trim() === '打开') return j
        }
      }
    }
    return -1
  })()`)
  step('H 引用中的附件有「打开」按钮', openIdx >= 0, `idx=${openIdx}`)
  if (openIdx >= 0) {
    await evalJs(`(function(){
      var rows = document.querySelectorAll('.at-section:last-child .at-row');
      for (var i = 0; i < rows.length; i++) {
        var nm = rows[i].querySelector('.at-name');
        if (nm && (nm.textContent||'').trim() === 'diagram.png') {
          var btns = rows[i].querySelectorAll('.at-act');
          for (var j = 0; j < btns.length; j++) {
            if ((btns[j].textContent||'').trim() === '打开') { btns[j].scrollIntoView({block:'nearest'}); btns[j].click(); return true }
          }
        }
      }
      return false
    })()`)
    await sleep(2000)
    const hPath = await evalJs('location.pathname')
    step('H 打开跳到引用笔记', (hPath ?? '').indexOf('/note/') === 0, String(hPath))
  }
  // 断链 → 待清理队列 → 恢复关联模态（fixed 全视口 + Esc 关）。
  if (attUid) {
    /*
     * 【第七十三轮】必须带 `?force=1`。
     *
     * 服务端给 `DELETE /api/attachments/:uid` 加了引用守卫：附件仍被某篇的正文 /
     * 封面引用时回 409 `ATTACHMENT_IN_USE`（那条守卫由 acc-ui37 专门验）。
     * 这里的目的只是**造一个孤儿**去验界面的待清理队列与恢复模态，不需要被拦，
     * 故显式确认后果后放行。
     */
    await api('DELETE', `/api/attachments/${attUid}?force=1`)
    await go('/attachments')
    await sleep(600)
    // 第一个 .at-section 就是待清理队列（不能写 :first-child —— 父元素第一个
    // 子节点是 header.at-head，那个伪类永远命不中 .at-section）。
    await clickEl('.at-section .at-act', 0)
    await sleep(800)
    const maskRect = await rectOf('.at-mask')
    step('H 恢复关联遮罩覆盖整个视口', maskRect !== null && maskRect[0] === 0 && maskRect[1] === 0 && maskRect[2] === VW && maskRect[3] === 900, JSON.stringify(maskRect))
    const focused = await evalJs(`(function(){ var e = document.activeElement; return e ? (e.className || e.tagName) : null })()`)
    step('H 恢复关联打开后焦点进输入框', (focused ?? '').indexOf('at-search') >= 0, String(focused))
    await pressEsc()
    await sleep(600)
    step('H Esc 关闭恢复关联模态', (await count('.at-mask')) === 0)
  }
}

// ═══ I. 问题 3：导入导出 ══════════════════════════════════════════════
console.log('\n── I. 导入 / 导出 ──')
await go('/transfer')
const ri = await rightOf('.tr')
step('I 布局右缘≤视口', ri !== null && ri <= VW + 1, `right=${ri}`)
const btnStyle = await evalJs(`(function(){
  var e = document.querySelector('.tr-btn'); if (!e) return null;
  var s = getComputedStyle(e);
  return { bg: s.backgroundColor, bw: s.borderTopWidth, bc: s.borderTopColor, h: Math.round(e.getBoundingClientRect().height) }
})()`)
step('I 选择文件按钮有样式（有背景/边框/高度）',
  btnStyle !== null && btnStyle.bg !== 'rgba(0, 0, 0, 0)' && btnStyle.bg !== 'transparent' && parseInt(btnStyle.bw, 10) >= 1 && btnStyle.h >= 32,
  JSON.stringify(btnStyle))
// 【第四十 / 四十一轮 · 判据换锚】accept 不再逐字等于 `.zip,.md`：
// 第四十轮起支持"散装 .md 与图片一起上传"（正文里的 ![](pics/a.png) 才能落地），
// 故 accept 必然放宽到图片/文档。判据钉**约束仍在**（.zip 与 .md 都在白名单里），
// 而不是钉某一份具体清单 —— 后者每次扩类型都要改判据。
const acc = await attrOf('input[type="file"]', 'accept')
const mult = await attrOf('input[type="file"]', 'multiple')
step('I 隐藏 input 保留 accept 约束（含 .zip 与 .md）',
  typeof acc === 'string' && acc.includes('.zip') && acc.includes('.md'), String(acc))
step('I 隐藏 input 保留 multiple', mult !== null, String(mult))
// 点击按钮 → 隐藏 input。
//
// 不测 Page.fileChooserOpened：headless + programmatic click 不派发该事件
// （复测三种点法均无事件），那是 CDP 环境限制、不是产品行为。改钉**接上了**
// 这一契约：spy 包住 input.click，按钮点一次 → input.click 必被调一次。
const forwarded = await evalJs(`(function(){
  var i = document.querySelector('input[type="file"]');
  if (!i) return false;
  window.__fc = 0;
  var orig = i.click.bind(i);
  i.click = function(){ window.__fc++; orig(); };
  return true;
})()`)
await clickEl('.tr-btn', 0)
await sleep(900)
const fcCount = await evalJs('window.__fc')
step('I 点选择文件按钮转发到隐藏 input', forwarded === true && fcCount === 1, `forwarded=${fcCount}`)
step('I 导出区有导出 ZIP 按钮', (await count('.tr-card:last-child .tr-btn.primary')) === 1)
step('I 导出区有范围/模式下拉', (await count('.tr-card:last-child select')) >= 2, `selects=${await count('.tr-card:last-child select')}`)

// ═══ 末尾自清场 ═══════════════════════════════════════════════════════
console.log('\n── 清场 ──')
{
  const listed = await api('GET', '/api/notes?limit=200')
  const rows = listed.json?.data ?? []
  const mine = rows.filter((r) => typeof r.title === 'string' && r.title.startsWith('['))
  for (const r of mine) {
    await api('PUT', `/api/notes/${r.uid}/trash`)
    await api('DELETE', `/api/notes/${r.uid}/permanent`)
  }
  const tl = await api('GET', '/api/tags')
  const tgs = ((tl.json?.data ?? tl.json) ?? []).filter((t) => typeof t.name === 'string' && t.name.startsWith('['))
  for (const t of tgs) await api('DELETE', `/api/tags/${t.id}`)
  await api('DELETE', '/api/attachments/orphans')
  console.log(`  已清理测试笔记 ${mine.length} 篇、测试标签 ${tgs.length} 个`)
}

cdp.close()
const fails = results.filter((r) => !r.ok)
console.log(`\n合计 ${results.length} 步：PASS ${results.length - fails.length}，FAIL ${fails.length}，SKIP ${skipped}`)
if (fails.length > 0) {
  console.log('失败项：')
  for (const f of fails) console.log('  - ' + f.name)
}
process.exit(fails.length > 0 ? 1 : 0)
