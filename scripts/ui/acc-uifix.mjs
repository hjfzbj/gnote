// 用户报的 4 组 UI 问题的验收脚本（修复后实跑）
//  ① 折叠态：图标可见 + 折叠按钮可点（恢复）
//  ② 沉浸（只留笔记栏）按钮可达
//  ③「⋯」菜单能弹出且可点
//  ④ 新建：默认进编辑态 + 列表立刻显示 + 全应用只有一处新建入口
//
// 【第二十六轮更新】两处判据滞后于既有设计：
//   · 新建按钮 28px → `--tap-min`（桌面 36，tokens.css 的 min-width:840 档），
//     判据改为现读令牌（第 5 批 §9 已知偏差 1 记录的桌面档值）；
//   · 「选择」**文字按钮**（`.list-btn`，28px 高 + 圆角 + 边框）已被图标按钮
//     `.list-select-toggle` 取代（`.list-btn` 整个类已从代码库消失）—— 判据
//     改为钉现行元素：存在 + `--tap-min` 规格 + aria-pressed 可切换
//     （与 acc-ui9「多选按钮切换图标 + 状态」、acc-ui19 C 组同一契约）。
import { arg, launch, sleep } from './cdp.mjs'

const URL_ = arg('url', 'http://127.0.0.1:18080')
const COOKIE = arg('cookie', '')
const EMPTY_URL = arg('empty', 'http://127.0.0.1:18081')
const EMPTY_COOKIE = arg('emptyCookie', '')

let pass = 0
const fails = []
function step(name, ok, detail) {
  if (ok) {
    pass += 1
    console.log('  PASS ' + name + (detail ? ' — ' + detail : ''))
  } else {
    fails.push(name + (detail ? ' — ' + detail : ''))
    console.log('  FAIL ' + name + (detail ? ' — ' + detail : ''))
  }
}

async function waitFor(cdp, expr, n = 30, ms = 300) {
  for (let i = 0; i < n; i += 1) {
    if (await cdp.evalJs(expr)) return true
    await sleep(ms)
  }
  return false
}

const HOOK = `
  window.__errs = [];
  var _ce = console.error;
  console.error = function () { try { window.__errs.push(Array.prototype.map.call(arguments, String).join(' ')) } catch (e) {}; return _ce.apply(this, arguments) };
  window.addEventListener('error', function (e) { window.__errs.push('WINERR: ' + (e.message || '') + ' @ ' + ((e.error && e.error.stack) || '').slice(0, 300)) });
  window.addEventListener('unhandledrejection', function (e) { window.__errs.push('REJ: ' + String((e.reason && e.reason.stack) || e.reason)) });
`

async function mkCdp(url, cookie) {
  const cdp = await launch({ url, cookie })
  await cdp.setViewport(1600, 900)
  await cdp.send('Page.addScriptToEvaluateOnNewDocument', { source: HOOK })
  await cdp.send('Page.navigate', { url })
  await sleep(1500)
  return cdp
}

// ── ①②③：桌面 1600（≥1440，clip-path 档）────────────────────────────
console.log('===== 折叠 / 沉浸 / 菜单（1600 视口）=====')
{
  const cdp = await mkCdp(URL_, COOKIE)
  try {
    await waitFor(cdp, 'document.querySelectorAll(".card").length >= 1')

    // ① 折叠：图标可见
    await cdp.evalJs(`(function () { var b = document.querySelector('.side-collapse'); if (b) b.click(); })()`)
    await sleep(700)
    const fold = await cdp.evalJs(`(function () {
      var svgs = Array.from(document.querySelectorAll('.side-item-icon .side-ico'));
      var visible = 0;
      for (var i = 0; i < svgs.length; i++) {
        var r = svgs[i].getBoundingClientRect();
        if (r.width === 0) continue;
        var cx = Math.round(r.left + r.width / 2), cy = Math.round(r.top + r.height / 2);
        var hit = document.elementFromPoint(cx, cy);
        if (hit && (hit === svgs[i] || svgs[i].contains(hit) || (svgs[i].parentElement && svgs[i].parentElement.contains(hit)))) visible++;
      }
      var cb = document.querySelector('.side-collapse');
      var cbr = cb.getBoundingClientRect();
      var cbHit = document.elementFromPoint(Math.round(cbr.left + cbr.width / 2), Math.round(cbr.top + cbr.height / 2));
      return {
        sideWidth: Math.round(document.querySelector('.shell-side').getBoundingClientRect().width),
        navWidth: Math.round(document.querySelector('.side').getBoundingClientRect().width),
        svgTotal: svgs.length,
        svgVisible: visible,
        collapseBtnClickable: !!(cbHit && (cbHit === cb || cb.contains(cbHit))),
        collapseBtnLeft: Math.round(cbr.left),
      };
    })()`)
    console.log('  ' + JSON.stringify(fold))
    step('折叠态：图标全部落在可见区', fold.svgTotal > 0 && fold.svgVisible === fold.svgTotal,
      `${fold.svgVisible}/${fold.svgTotal} 可见，nav 宽 ${fold.navWidth}`)
    step('折叠态：折叠按钮可点（能恢复）', fold.collapseBtnClickable, `按钮 left=${fold.collapseBtnLeft}`)

    // 真点一次恢复
    await cdp.evalJs(`(function () { var b = document.querySelector('.side-collapse'); if (b) b.click(); })()`)
    await sleep(700)
    const back = await cdp.evalJs(`!!(document.querySelector('.shell').className.indexOf('shell-collapsed') < 0)`)
    step('折叠态：点一下真的恢复', back)

    // ② 沉浸按钮
    await cdp.evalJs(`(function () { var t = document.querySelector('.card-title'); if (t) t.click(); })()`)
    await waitFor(cdp, "!!document.querySelector('.np-body, .cm-host')")
    await sleep(500)
    const zenReach = await cdp.evalJs(`(function () {
      var z = document.querySelector('.side-collapse-focus');
      if (!z) return { exists: false };
      var r = z.getBoundingClientRect();
      var hit = document.elementFromPoint(Math.round(r.left + r.width / 2), Math.round(r.top + r.height / 2));
      return { exists: true, clickable: !!(hit && (hit === z || z.contains(hit))), left: Math.round(r.left) };
    })()`)
    step('沉浸按钮可达', zenReach.exists && zenReach.clickable, JSON.stringify(zenReach))
    await cdp.evalJs(`(function () { var z = document.querySelector('.side-collapse-focus'); if (z) z.click(); })()`)
    await sleep(700)
    const zenOn = await cdp.evalJs(`(function () {
      return {
        zen: document.querySelector('.shell').className.indexOf('shell-zen') >= 0,
        rail: !!document.querySelector('.shell-rail'),
        sideHidden: (function () { var s = document.querySelector('.shell-side'); return !s || getComputedStyle(s).display === 'none' || s.getBoundingClientRect().width === 0; })(),
      };
    })()`)
    step('沉浸模式：两栏收起且恢复条出现', zenOn.zen && zenOn.rail && zenOn.sideHidden, JSON.stringify(zenOn))
    // 退出沉浸
    await cdp.evalJs(`(function () { var r = document.querySelector('.shell-rail'); if (r) r.click(); })()`)
    await sleep(700)
    const zenOff = await cdp.evalJs(`document.querySelector('.shell').className.indexOf('shell-zen') < 0`)
    step('沉浸模式：恢复条可退出', zenOff)

    // ③「⋯」菜单
    await cdp.evalJs(`(function () { var b = document.querySelector('.list-menu-btn'); if (b) b.click(); })()`)
    await sleep(500)
    const menu = await cdp.evalJs(`(function () {
      var m = document.querySelector('.list-menu');
      if (!m) return { exists: false };
      var r = m.getBoundingClientRect();
      var hit = document.elementFromPoint(Math.round(r.left + r.width / 2), Math.round(r.top + r.height / 2));
      return {
        exists: true,
        inBody: m.parentElement === document.body,
        rect: [Math.round(r.left), Math.round(r.top), Math.round(r.width), Math.round(r.height)],
        visible: r.width > 0 && r.height > 0,
        hitInside: !!(hit && (hit === m || m.contains(hit))),
        items: Array.from(m.querySelectorAll('button')).map(function (x) { return x.textContent.trim().slice(0, 8) }),
      };
    })()`)
    console.log('  ' + JSON.stringify(menu))
    step('「⋯」菜单弹出且可见', menu.exists && menu.visible, JSON.stringify(menu.rect))
    step('「⋯」菜单未被裁剪（可命中）', !!menu.hitInside)
    step('「⋯」菜单已 Teleport 到 body', !!menu.inBody)
    // 点二级再关
    await cdp.evalJs(`(function () { var b = document.querySelector('.list-menu-parent'); if (b) b.click(); })()`)
    await sleep(400)
    const sub = await cdp.evalJs(`Array.from(document.querySelectorAll('.list-menu .list-menu-item')).length`)
    step('「⋯」二级子菜单可展开', sub >= 2, `子项 ${sub}`)
    await cdp.evalJs(`document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))`)
    await sleep(400)

    // ④ 新建笔记入口唯一性
    //
    // 判据**钉元素本身**（`.list-new` / `.empty-btn` / `.welcome-btn`），不钉"文案里
    // 有没有'新建'二字" —— 左栏"新建顶层文件夹 / 新建标签"的 aria-label 也带
    // "新建"，按文本筛会把导航的创建入口算进来（实测误判成 3 处）。
    const entries = await cdp.evalJs(`(function () {
      return {
        listNew: document.querySelectorAll('.list-new').length,
        emptyBtn: document.querySelectorAll('.empty-btn').length,
        welcomeBtn: document.querySelectorAll('.welcome-btn').length,
      };
    })()`)
    console.log('  新建笔记入口: ' + JSON.stringify(entries))
    step('全应用只有一处新建笔记入口（列表顶部图标按钮）',
      entries.listNew === 1 && entries.emptyBtn === 0 && entries.welcomeBtn === 0,
      JSON.stringify(entries))
    const iconOnly = await cdp.evalJs(`(function () {
      var b = document.querySelector('.list-new');
      if (!b) return null;
      var r = b.getBoundingClientRect();
      var tap = parseFloat(getComputedStyle(document.documentElement).getPropertyValue('--tap-min')) || 0;
      return { w: Math.round(r.width), h: Math.round(r.height), tap: tap, text: (b.textContent || '').trim(), al: b.getAttribute('aria-label') };
    })()`)
    step('新建按钮是纯图标（无文字、有 aria-label、--tap-min 规格）',
      iconOnly && iconOnly.text === '' && !!iconOnly.al && iconOnly.w === iconOnly.tap && iconOnly.h === iconOnly.tap,
      JSON.stringify(iconOnly))
    const selBtn = await cdp.evalJs(`(function () {
      var b = document.querySelector('.list-select-toggle');
      if (!b) return null;
      var r = b.getBoundingClientRect();
      var tap = parseFloat(getComputedStyle(document.documentElement).getPropertyValue('--tap-min')) || 0;
      return { w: Math.round(r.width), h: Math.round(r.height), tap: tap, pressed: b.getAttribute('aria-pressed') };
    })()`)
    step('「选择」入口是指标按钮（.list-select-toggle，--tap-min 规格，aria-pressed 可切换）',
      selBtn && selBtn.w === selBtn.tap && selBtn.h === selBtn.tap && (selBtn.pressed === 'true' || selBtn.pressed === 'false'),
      JSON.stringify(selBtn))

    const errs = await cdp.evalJs('window.__errs || []')
    step('无运行期错误', errs.length === 0, JSON.stringify(errs).slice(0, 200))
  } finally {
    cdp.close()
  }
}

// ── ④ 空库：新建 → 编辑态 + 列表立刻显示 ──────────────────────────────
console.log('\n===== 空库新建（18081）=====')
{
  const cdp = await mkCdp(EMPTY_URL, EMPTY_COOKIE)
  try {
    const cleared = await cdp.evalJs(`(async function () {
      var n = 0;
      for (var k = 0; k < 12; k++) {
        var r = await fetch('/api/notes?limit=200', { headers: { 'X-Notes-Client': '1' } });
        var j = await r.json();
        var list = j.data || [];
        if (list.length === 0) break;
        for (var i = 0; i < list.length; i++) {
          var d = await fetch('/api/notes/' + encodeURIComponent(list[i].uid) + '/permanent', { method: 'DELETE', headers: { 'X-Notes-Client': '1' } });
          if (d.ok) n++;
        }
      }
      return n;
    })()`)
    await cdp.send('Page.navigate', { url: EMPTY_URL })
    await sleep(2500)
    const before = await cdp.evalJs(`(function () {
      return {
        cards: document.querySelectorAll('.card').length,
        listNew: document.querySelectorAll('.list-new').length,
        emptyBtn: document.querySelectorAll('.empty-btn').length,
        welcomeBtn: document.querySelectorAll('.welcome-btn').length,
        loggedIn: location.pathname !== '/login',
      };
    })()`)
    console.log('  空库（清掉 ' + cleared + ' 篇后）: ' + JSON.stringify(before))
    step('空库：已登录（不是停在 /login）', before.loggedIn)
    step('空库：列表 0 条', before.cards === 0)
    step('空库：仍然只有一处新建笔记入口',
      before.listNew === 1 && before.emptyBtn === 0 && before.welcomeBtn === 0,
      JSON.stringify(before))

    await cdp.evalJs(`(function () { var b = document.querySelector('.list-new'); if (b) b.click(); })()`)
    await sleep(2200)
    const after = await cdp.evalJs(`(function () {
      return {
        path: location.pathname,
        query: location.search,
        editor: !!document.querySelector('.cm-host'),
        preview: !!document.querySelector('.np-body'),
        cards: document.querySelectorAll('.card').length,
        focused: !!(document.querySelector('.cm-content') && document.activeElement && document.querySelector('.cm-content').contains(document.activeElement)),
      };
    })()`)
    console.log('  ' + JSON.stringify(after))
    step('新建后进入**编辑**模式', after.editor && !after.preview, `editor=${after.editor} preview=${after.preview}`)
    step('新建后 URL 上的 mode=edit 已消费掉', !/mode=edit/.test(after.query), after.query || '(空)')
    step('新建后列表立刻显示该笔记', after.cards >= 1, `cards=${after.cards}`)

    // 再建一篇（KeepAlive 复用路径：编辑器已挂载，换篇）
    await cdp.evalJs(`(function () { var b = document.querySelector('.list-new'); if (b) b.click(); })()`)
    await sleep(2200)
    const second = await cdp.evalJs(`(function () {
      return {
        path: location.pathname,
        editor: !!document.querySelector('.cm-host'),
        preview: !!document.querySelector('.np-body'),
        cards: document.querySelectorAll('.card').length,
      };
    })()`)
    console.log('  第二篇: ' + JSON.stringify(second))
    step('已有编辑器时再新建也进编辑态（KeepAlive 换篇路径）', second.editor && !second.preview)
    step('第二篇也立刻出现在列表', second.cards >= 2, `cards=${second.cards}`)

    const errs = await cdp.evalJs('window.__errs || []')
    step('空库流程无运行期错误', errs.length === 0, JSON.stringify(errs).slice(0, 200))
  } finally {
    cdp.close()
  }
}

console.log(`\nVERIFY_UI: pass=${pass} fail=${fails.length}${fails.length ? '\nFAILED:\n- ' + fails.join('\n- ') : ''}`)
process.exit(fails.length === 0 ? 0 : 1)
