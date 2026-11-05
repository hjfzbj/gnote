// 第四十七轮 · 专项判据（acc-ui28）：**沉浸把手 / 右侧停靠浮标 / 设置窗体定高 / 平板固定侧栏**
//
// 来历：第四十七轮用户报了六件事，其中四件是"外观与响应式"，静态判据（check_p
// P194–P198）只能钉源码里的形态，**实际渲染出来的几何必须实跑**：
//   ① 沉浸把手的形态、位置、hover 是否只提亮；
//   ② 右侧停靠条收起态：容器透明 + 右缘浮标贴边，且不再吞掉正文最后那几十像素的点击；
//   ③ 设置窗体切左侧分类时**高度恒定**（原来跟着内容跳）；
//   ④ 平板横屏（840–1080）的「固定侧边栏」入口存在且点了真生效。
//
// 判据（全部 DOM 实测，不读源码）：
//   A. 停靠区：`.dock` 透明 / 无左边框 / pointer-events:none；图标组在**右上角**、
//      组容器**无底无影无圆角**、单枚按钮圆角 ≤ 8px；hover 单枚出浅底且触发预览。
//   B. 沉浸把手：常态是 ≤8px 的整圈小圆角半透明竖线（无玻璃、**无箭头**、抓手点不显形、
//      伪元素已删）、左缘齐平、垂直居中；hover 后**收成圆**（宽高相等、圆角=半径）、
//      向右让开、玻璃面 + 发丝环 + 强调色辉光、抓手点浮现。
//   C. 设置窗体：连点**全部分类**（第六十一轮删「数据」后为 8，判据只要求 ≥6 且
//      动态遍历，不写死数字），高度集合**只有一个值**，且宽度只有 780 档。
//   D. 1024（平板横屏）：汉堡开抽屉 → `.side-pin` 可见 → 点击 → 侧栏常驻（x=0）、
//      遮罩消失、主区仍占满余宽；1440（桌面）该按钮不可见。
//   E. 375（手机）：停靠条隐藏、无横向滚动、汉堡可开抽屉。
//   F. 全程无 console.error / 未捕获异常。
//
// 前提：服务已在服（`ACC_PORT`，默认 18081，密码 `ui-pass-1234`），且 `npm run build`
//       已重编进二进制（go:embed）。
// 用法：node scripts/ui/acc-ui28.mjs
import { launch, sleep } from './cdp.mjs'

const BASE = 'http://127.0.0.1:' + (process.env.ACC_PORT ?? '18081')
const PW = process.env.ACC_PW ?? 'ui-pass-1234'
const WIDTH = 1440
const HEIGHT = 900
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
if (!COOKIE) {
  console.log('FAIL 登录失败')
  process.exit(1)
}
const H = { 'Content-Type': 'application/json', 'X-Notes-Client': '1', Cookie: 'auth_token=' + COOKIE }

// ── 造一篇够长的笔记（有正文才量得到停靠条与正文的层级关系）──────────────
let uid = ''
{
  const list = await fetch(BASE + '/api/notes?limit=1', { headers: H }).then((r) => r.json())
  const arr = list.data ?? list.items ?? []
  if (arr.length > 0) {
    uid = arr[0].uid
  } else {
    const body = Array.from({ length: 24 }, (_, k) => `正文行 ${k} —— 观察左右两缘的浮层位置。`).join('\n\n')
    const r = await fetch(BASE + '/api/notes', {
      method: 'POST',
      headers: H,
      body: JSON.stringify({ title: 'UI47 判据样张', content: '# UI47 判据样张\n\n' + body }),
    }).then((x) => x.json())
    uid = (r.data ?? r).uid ?? ''
  }
}
if (!uid) {
  console.log('FAIL 造数据失败')
  process.exit(1)
}

const HOOK = `
  window.__errs = [];
  var _ce = console.error;
  console.error = function () { try { window.__errs.push(Array.prototype.map.call(arguments, String).join(' ')) } catch (e) {}; return _ce.apply(this, arguments) };
  window.addEventListener('error', function (e) { window.__errs.push('WINERR: ' + (e.message || '')) });
  window.addEventListener('unhandledrejection', function (e) { window.__errs.push('REJ: ' + String(e.reason)) });
`

const cdp = await launch({ url: BASE, cookie: COOKIE, port: 9470, width: WIDTH, height: HEIGHT })
await cdp.send('Page.addScriptToEvaluateOnNewDocument', { source: HOOK })
await cdp.setViewport(WIDTH, HEIGHT)
/*
 * 【第四十九轮】显式把 `prefers-reduced-motion` 钉成 no-preference。
 *
 * 本机（无头 Chrome + Windows「动画效果」关）实测 `(prefers-reduced-motion: reduce)`
 * 为 **true** —— 于是扫光那条降级规则正确生效（`animation: none`），而"扫光出现"
 * 的断言就必然假红。这不是样式错，是**断言环境盲**：判据必须自己声明被测环境，
 * 否则同一份代码在不同机器上一红一绿。
 *
 * 后面 B 段末尾再用 `reduce` 反向测一次降级，把两种偏好都覆盖到。
 */
await cdp.send('Emulation.setEmulatedMedia', {
  features: [{ name: 'prefers-reduced-motion', value: 'no-preference' }],
})
await sleep(1600)

const move = (x, y) =>
  cdp.send('Input.dispatchMouseEvent', { type: 'mouseMoved', x, y, button: 'none', buttons: 0 })
const clickAt = async (x, y) => {
  await cdp.send('Input.dispatchMouseEvent', { type: 'mousePressed', x, y, button: 'left', clickCount: 1 })
  await cdp.send('Input.dispatchMouseEvent', { type: 'mouseReleased', x, y, button: 'left', clickCount: 1 })
}

// ══ A. 右侧停靠区（收起态）════════════════════════════════════════════
//
// 【第四十八轮】断言全部反转：从"贴右缘的玻璃浮标 + 垂直居中"改成
// **右上角的无容器图标组**。旧断言（pill 贴右缘、左圆右平、玻璃面 + inset 环）
// 钉的是已被删掉的形态，必须同批反转 —— 否则判据会逼着代码退回上一版。
await cdp.send('Page.navigate', { url: `${BASE}/note/${uid}` })
await sleep(2400)
await move(700, 600)
await sleep(400)

const dock = await cdp.evalJs(`(function () {
  var d = document.querySelector('.dock'), p = document.querySelector('.dock-pill');
  var b0 = document.querySelector('.dock-btn');
  if (!d || !p || !b0) return { exists: false };
  var dc = getComputedStyle(d), pc = getComputedStyle(p), bc = getComputedStyle(b0);
  var db = d.getBoundingClientRect(), pb = p.getBoundingClientRect();
  var bb = b0.getBoundingClientRect();
  return {
    exists: true,
    dockBg: dc.backgroundColor, dockBorderLeft: dc.borderLeftWidth, dockPE: dc.pointerEvents,
    dockTop: Math.round(db.top), dockW: Math.round(db.width),
    pillW: Math.round(pb.width), pillH: Math.round(pb.height),
    pillTop: Math.round(pb.top), pillRight: Math.round(pb.right),
    vw: window.innerWidth, vh: window.innerHeight,
    pillBg: pc.backgroundColor, pillShadow: pc.boxShadow || '',
    pillR: parseFloat(pc.borderTopLeftRadius) || 0,
    pillPE: pc.pointerEvents,
    btnW: Math.round(bb.width), btnLeft: Math.round(bb.left),
    btnR: parseFloat(bc.borderTopLeftRadius) || 0,
    btnPE: bc.pointerEvents,
  };
})()`)
step('停靠区容器是透明的（不再是"面板没收干净的边"）',
  dock.exists && (dock.dockBg === 'rgba(0, 0, 0, 0)' || dock.dockBg === 'transparent') &&
  dock.dockBorderLeft === '0px',
  `bg=${dock.dockBg} borderLeft=${dock.dockBorderLeft}`)
step('停靠区不吞点击（容器 none、按钮 auto，正文右缘可选）',
  dock.exists && dock.dockPE === 'none' && dock.pillPE === 'none' && dock.btnPE === 'auto',
  `dock=${dock.dockPE} pill=${dock.pillPE} btn=${dock.btnPE}`)
step('图标组在**右上角**（视图上部三分之一内、离窗缘留缝，不是右缘垂直居中）',
  dock.exists && dock.pillTop >= 8 && dock.pillTop <= dock.vh * 0.3 &&
  dock.pillRight <= dock.vw - 4 && dock.pillRight >= dock.vw - 20,
  `top=${dock.pillTop}/${dock.vh} right=${dock.pillRight}/${dock.vw} h=${dock.pillH}`)
step('按钮组**无容器**（无底、无影、无圆角 —— 静止时不多一块面）',
  dock.exists && (dock.pillBg === 'rgba(0, 0, 0, 0)' || dock.pillBg === 'transparent') &&
  (dock.pillShadow === 'none' || dock.pillShadow === '') && dock.pillR === 0,
  `bg=${dock.pillBg} shadow=${dock.pillShadow.slice(0, 20)} r=${dock.pillR}`)
step('单枚按钮是**小圆角**（≤ 8px，不是正圆/胶囊）',
  dock.exists && dock.btnR > 0 && dock.btnR <= 8,
  `r=${dock.btnR} w=${dock.btnW}`)

{
  const bx = dock.pillRight - Math.round(dock.btnW / 2)
  const by = await cdp.evalJs(`(function () {
    var b = document.querySelector('.dock-btn').getBoundingClientRect();
    return Math.round(b.top + b.height / 2);
  })()`)
  await move(bx, by)
  await sleep(500)
  const hov = await cdp.evalJs(`(function () {
    var b = document.querySelector('.dock-btn'), c = getComputedStyle(b), r = b.getBoundingClientRect();
    return { bg: c.backgroundColor, color: c.color,
             w: Math.round(r.width), h: Math.round(r.height), left: Math.round(r.left),
             open: document.querySelector('.panel-zone').className.indexOf('zone-open') >= 0 };
  })()`)
  step('单枚按钮 hover：出浅底 + 变深，且触发悬停预览（尺寸不变）',
    hov.bg !== 'rgba(0, 0, 0, 0)' && hov.w === dock.btnW && hov.open,
    JSON.stringify(hov))
  // 这条是第四十八轮的修复点：面板展开后入口**原地不动**。
  // 旧实现把 `.dock` 放在 flex 流里，zone 一宽（36 → 356）按钮组就被推左 320px，
  // 而展开正是由"hover 按钮"触发的 ⇒ 鼠标停在按钮上的一瞬间按钮自己跑了。
  step('面板展开后图标组**原地不动**（入口不随面板漂移）',
    hov.left === dock.btnLeft, `before=${dock.btnLeft} after=${hov.left}`)
  await move(700, 600)
  await sleep(500)
}

// ══ B. 沉浸把手（第九版：贴边页签）═══════════════════════════════════
//
// 【第五十三轮】用户："那个沉浸模式下左侧悬停和 hover 样式，现在越改越离谱，
// 当前样式全部重来，重搞……要求符合侧边栏标准，符合行业标准，hover 是可以是
// 退出沉浸模式的图标，确保语义正确。"
//
// 前八版一路做加法（渐变 → 玻璃 → 锥形弧光 → 呼吸辉光 → 内底反光），
// 而行业里这个位置就是**一条边**：VS Code 的 sash、Obsidian/Notion hover 才浮出
// 的小方钮、JetBrains 的 `StripeButton`。第九版的判据因此改成"减法"：
//
//   常态 = 恒定 34×48 页签被 `clip-path: inset(0 28px 0 0)` 裁成只露 6px
//          （第十轮起：宽度不再被动画，避免逐帧重排），无模糊/渐变/伪元素；
//   hover = 同一张页签放开裁剪到 inset(0 0 0 0)，surface 底、发丝环 + 浅影，
//           `PanelLeftOpen` 图标淡入；
//   反向 = 玻璃（backdrop-filter）、弧光（conic）、辉光（::before/::after）、
//           正圆（50%）、旧类名（shell-rail-pill / grip）全部不许出现。
{
  const zen = await cdp.evalJs(`(function () {
    var b = document.querySelector('.side-head .side-collapse-focus');
    if (!b) return null;
    var r = b.getBoundingClientRect();
    return { x: Math.round(r.left + r.width / 2), y: Math.round(r.top + r.height / 2) };
  })()`)
  if (zen) {
    await clickAt(zen.x, zen.y)
    await sleep(1000)
  }
  await move(900, 700)
  await sleep(500)
  const rail = await cdp.evalJs(`(function () {
    var t = document.querySelector('.shell-rail-tab');
    if (!t) return { exists: false };
    var c = getComputedStyle(t), b = t.getBoundingClientRect();
    var ico = t.querySelector('svg');
    var ics = ico ? getComputedStyle(ico) : null;
    var bf = getComputedStyle(t, '::before'), af = getComputedStyle(t, '::after');
    return {
      exists: true, zen: document.querySelector('.shell').className.indexOf('shell-zen') >= 0,
      w: Math.round(b.width), h: Math.round(b.height), left: Math.round(b.left),
      cy: Math.round(b.top + b.height / 2), vh: window.innerHeight,
      bgImage: c.backgroundImage, bgColor: c.backgroundColor,
      rTL: parseFloat(c.borderTopLeftRadius) || 0,
      rTR: parseFloat(c.borderTopRightRadius) || 0,
      bw: c.borderTopWidth,
      // 第十轮：常态不再靠 width:6px，而是 34px 页签被 clip-path 裁到只露 6px。
      clip: c.clipPath || '', tp: c.transitionProperty || '',
      bf: c.backdropFilter || 'none', shadow: c.boxShadow || '',
      hasSvg: !!ico, icoCls: ico ? (ico.getAttribute('class') || '') : '', icoOp: ics ? ics.opacity : '-',
      beforeContent: bf.content, afterContent: af.content,
      hasPill: !!document.querySelector('.shell-rail-pill'),
      hasGrip: !!document.querySelector('.shell-rail-grip'),
    };
  })()`)
  /*
   * 【第十轮 · 性能改写】常态与 hover 是**同一张 34×48 页签**：宽度恒定，
   * 靠 `clip-path: inset(0 28px 0 0)` 只露出左边 6px。原来的
   * `width: 6px ↔ 34px` 是布局属性过渡，hover 一次就逐帧重排
   * （CDP 实测折叠第一栏 16 次 layout，修后 1~2 次）。
   * 反向断言：过渡清单里不许再出现布局属性，防止"顺手改回去"。
   */
  step('沉浸把手常态：恒定 34×48 页签 + clip-path 只露 6px（无布局属性过渡）',
    rail.exists && rail.zen && rail.w === 34 && rail.h === 48 && rail.left === 0 &&
    rail.rTL === 0 && rail.rTR === 10 && rail.bw === '0px' &&
    /^inset\(/.test(rail.clip) && /28px/.test(rail.clip) &&
    !/\b(width|height|margin|padding|top|left|right|bottom|border-radius|all)\b/.test(rail.tp),
    JSON.stringify(rail).slice(0, 360))
  step('沉浸把手常态：没有玻璃、没有渐变、没有光（减法版）',
    rail.exists && (rail.bf === 'none' || rail.bf === '') &&
    rail.bgImage === 'none' &&
    rail.beforeContent === 'none' && rail.afterContent === 'none' &&
    !rail.hasPill && !rail.hasGrip,
    `bf=${rail.bf} img=${rail.bgImage} before=${rail.beforeContent} after=${rail.afterContent}`)
  step('沉浸把手常态：图标在（PanelLeftOpen）但不可见',
    rail.hasSvg && /lucide-panel-left-open/.test(rail.icoCls) && rail.icoOp === '0',
    `cls=${rail.icoCls} op=${rail.icoOp}`)
  step('沉浸把手常态：停在左侧中部', Math.abs(rail.cy - rail.vh / 2) <= 3,
    `cy=${rail.cy}/${rail.vh}`)
  await move(10, rail.cy)
  await sleep(500)
  const rh = await cdp.evalJs(`(function () {
    var t = document.querySelector('.shell-rail-tab');
    var c = getComputedStyle(t), b = t.getBoundingClientRect();
    var ico = t.querySelector('svg');
    var ics = ico ? getComputedStyle(ico) : null;
    // 百分比圆角 getComputedStyle 原样返回 "50%"，parseFloat 得 50 —— 拿去和
    // 短边比必然假红。折成像素：比例 × 短边。这段在模板字符串里，注释不能含反引号。
    var rv = c.borderTopRightRadius;
    var rPx = rv.indexOf('%') >= 0
      ? (parseFloat(rv) / 100) * Math.min(b.width, b.height)
      : (parseFloat(rv) || 0);
    return { w: Math.round(b.width), h: Math.round(b.height), left: Math.round(b.left),
             rRaw: rv, rPx: rPx,
             bgColor: c.backgroundColor, bgImage: c.backgroundImage,
             bf: c.backdropFilter || 'none', shadow: c.boxShadow || '',
             icoCls: ico ? (ico.getAttribute('class') || '') : '',
             icoOp: ics ? ics.opacity : '-',
             transition: c.transitionDuration };
  })()`)
  step('沉浸把手 hover：长成 34×48 页签（宽度从右往左长，不从中间张开）',
    rh.w === 34 && rh.h === 48 && rh.left === 0,
    `w=${rh.w} h=${rh.h} left=${rh.left}`)
  step('沉浸把手 hover：右缘圆角 10（不是正圆，圆 = FAB 语汇）',
    rh.rPx >= 8 && rh.rPx <= 12 && rh.rPx < Math.min(rh.w, rh.h) / 2 - 2,
    `r=${rh.rRaw} → ${rh.rPx}px`)
  step('沉浸把手 hover：浅底 + 发丝环 + 浅影（无玻璃、无渐变）',
    rh.bgColor !== rail.bgColor && rh.bgImage === 'none' &&
    (rh.bf === 'none' || rh.bf === '') &&
    rh.shadow.indexOf('inset') >= 0 && (rh.shadow.match(/rgba?\(|color\(/g) ?? []).length >= 2,
    JSON.stringify({ rest: rail.bgColor, hover: rh.bgColor, bf: rh.bf, shadow: rh.shadow.slice(0, 140) }))
  step('沉浸把手 hover：PanelLeftOpen 图标浮现',
    /lucide-panel-left-open/.test(rh.icoCls) && rh.icoOp === '1',
    `cls=${rh.icoCls} op=${rh.icoOp}`)
  /*
   * 反向：reduce 态下，形变**不做过渡**。
   *
   * 【第十一轮同步】旧口径钉「每条时长 ≤ 0.1ms（0.01ms 有效为零）」，那正是
   * 本轮修掉的 bug：reduce 把全站过渡压成一帧都不播。现行 reduce 契约是
   * 「剔除几何位移 + 保留 120ms 淡入」，所以判据改为钉**过渡属性白名单**：
   * 几何属性（transform / clip-path / width…）不得参与过渡，时长落在
   * 100–200ms 的淡入档；同时形状本身（宽度）与常态一致。
   *
   * 【第十二轮】**直接翻根标记，不再依赖"系统 reduce ⇒ 应用 reduce"**。
   * 默认档位已改成 full（见 web/src/state/motion.ts 文件头：Windows 把
   * 「最佳性能」的窗口动画开关上报成 prefers-reduced-motion）。偏好解析
   * （系统 reduce / 用户三档选择 → data-motion）由 acc-ui15 的 ⑫-a/⑫-b
   * 覆盖；这一条要验的是**CSS 守卫本身**，两件事分开测，互不牵连。
   */
  await cdp.evalJs(`document.documentElement.setAttribute('data-motion','reduce')`)
  await sleep(320)
  const rhReduce = await cdp.evalJs(`(function () {
    var t = document.querySelector('.shell-rail-tab');
    if (!t) return { none: true };
    var c = getComputedStyle(t);
    // 前置条件写进判据：根标记必须真的是 reduce（否则下面读到的还是 full
    // 态样式，判据会静默假绿）。
    return { dur: c.transitionDuration, prop: c.transitionProperty,
             dm: document.documentElement.getAttribute('data-motion'),
             w: Math.round(t.getBoundingClientRect().width) };
  })()`)
  step('沉浸把手：reduce 态下不做形变过渡（但形状不变，且保留淡入）',
    rhReduce.none !== true && rhReduce.dm === 'reduce' &&
    !/transform|clip-path|width|height|margin|padding|top|left|right|bottom|all/.test(String(rhReduce.prop)) &&
    String(rhReduce.dur).split(',').every((d) => parseFloat(d) > 0 && parseFloat(d) <= 0.2) &&
    rhReduce.w === rh.w,
    JSON.stringify(rhReduce).slice(0, 200))
  await cdp.send('Emulation.setEmulatedMedia', {
    features: [{ name: 'prefers-reduced-motion', value: 'no-preference' }],
  })
  await cdp.evalJs(`document.documentElement.setAttribute('data-motion','full')`)
  await sleep(220)
  await clickAt(10, rail.cy)
  await sleep(800)
  const off = await cdp.evalJs(`document.querySelector('.shell').className.indexOf('shell-zen') < 0`)
  step('沉浸把手：点一下能退出沉浸', off)
}

// ══ C. 设置窗体：切分类高度恒定 ═══════════════════════════════════════
{
  const btn = await cdp.evalJs(`(function () {
    var b = Array.prototype.filter.call(
      document.querySelectorAll('.side-item, .side a, .side button'),
      function (x) { return (x.textContent || '').trim() === '设置'; },
    )[0];
    if (!b) return null;
    var r = b.getBoundingClientRect();
    return { x: Math.round(r.left + r.width / 2), y: Math.round(r.top + r.height / 2) };
  })()`)
  if (btn) {
    await clickAt(btn.x, btn.y)
    await sleep(900)
  }
  const box = await cdp.evalJs(`(function () {
    var box = document.querySelector('.st-box');
    if (!box) return { exists: false };
    var nav = Array.prototype.slice.call(document.querySelectorAll('.st-nav-item'));
    var hs = [], ws = [];
    for (var i = 0; i < nav.length; i++) {
      nav[i].click();
      var r = box.getBoundingClientRect();
      hs.push(Math.round(r.height)); ws.push(Math.round(r.width));
    }
    var uniq = function (a) { return a.filter(function (v, i) { return a.indexOf(v) === i }) };
    return { exists: true, count: nav.length, heights: uniq(hs), widths: uniq(ws) };
  })()`)
  step('设置窗体：切遍全部分类，窗体高度只有一个值（不再随内容跳）',
    box.exists && box.count >= 6 && box.heights.length === 1 && box.heights[0] > 400,
    JSON.stringify(box))
  step('设置窗体：宽度同样恒定', box.exists && box.widths.length === 1, JSON.stringify(box.widths))
  await cdp.send('Input.dispatchKeyEvent', { type: 'keyDown', key: 'Escape', code: 'Escape', windowsVirtualKeyCode: 27 })
  await cdp.send('Input.dispatchKeyEvent', { type: 'keyUp', key: 'Escape', code: 'Escape', windowsVirtualKeyCode: 27 })
  await sleep(600)
}

// ══ D. 平板横屏：固定侧边栏入口 ═══════════════════════════════════════
await cdp.setViewport(1024, 768)
await sleep(900)
{
  const burger = await cdp.evalJs(`(function () {
    var b = document.querySelector('.ed-burger') || document.querySelector('.list-burger');
    if (!b) return null;
    var r = b.getBoundingClientRect(), c = getComputedStyle(b);
    if (c.display === 'none' || r.width === 0) return null;
    return { x: Math.round(r.left + r.width / 2), y: Math.round(r.top + r.height / 2) };
  })()`)
  if (burger) {
    await clickAt(burger.x, burger.y)
    await sleep(700)
  }
  const pin = await cdp.evalJs(`(function () {
    var p = document.querySelector('.side-pin');
    if (!p) return { exists: false };
    var r = p.getBoundingClientRect(), c = getComputedStyle(p);
    return { exists: true, visible: c.display !== 'none' && r.width > 0,
             x: Math.round(r.left + r.width / 2), y: Math.round(r.top + r.height / 2) };
  })()`)
  step('1024 平板横屏：抽屉里有「固定侧边栏」入口（此前只有读取没有写入）',
    !!burger && pin.exists && pin.visible, JSON.stringify(pin))
  if (pin.exists && pin.visible) {
    await clickAt(pin.x, pin.y)
    await sleep(800)
  }
  const after = await cdp.evalJs(`(function () {
    var s = document.querySelector('.shell'), side = document.querySelector('.shell-side');
    var r = side.getBoundingClientRect();
    return { pinned: s.className.indexOf('shell-pinned') >= 0,
             sideX: Math.round(r.left), sideW: Math.round(r.width),
             mask: !!document.querySelector('.shell-mask') };
  })()`)
  step('1024：点了固定 → 侧栏常驻占位（x=0、有宽度、遮罩消失）',
    after.pinned && after.sideX === 0 && after.sideW >= 200 && !after.mask,
    JSON.stringify(after))
  // 固定后主区仍然占满余宽（不横向溢出）
  const overflow = await cdp.evalJs(`(function () {
    return { hScroll: document.documentElement.scrollWidth > window.innerWidth + 1,
             mainW: Math.round(document.querySelector('.shell-main').getBoundingClientRect().width),
             vw: window.innerWidth };
  })()`)
  step('1024：固定侧栏后没有横向滚动',
    !overflow.hScroll && overflow.mainW <= overflow.vw,
    JSON.stringify(overflow))
}

// 桌面档该按钮必须消失（固定与否由桌面自己的常驻规则决定）
await cdp.setViewport(1440, 900)
await sleep(900)
{
  const pinDesk = await cdp.evalJs(`(function () {
    var p = document.querySelector('.side-pin');
    if (!p) return { exists: false };
    var r = p.getBoundingClientRect(), c = getComputedStyle(p);
    return { exists: true, visible: c.display !== 'none' && r.width > 0 };
  })()`)
  step('1440 桌面：不再显示「固定侧边栏」（桌面本就常驻）',
    !pinDesk.exists || !pinDesk.visible, JSON.stringify(pinDesk))
}

// ══ E. 手机档：停靠条隐藏、无横向滚动 ═════════════════════════════════
await cdp.setViewport(375, 812)
await sleep(900)
{
  const m = await cdp.evalJs(`(function () {
    var d = document.querySelector('.dock');
    return { dockDisplay: d ? getComputedStyle(d).display : 'absent',
             hScroll: document.documentElement.scrollWidth > window.innerWidth + 1,
             vw: window.innerWidth };
  })()`)
  step('375：停靠条隐藏（移动端无 hover，不白占 7.5% 宽度）',
    (m.dockDisplay === 'none' || m.dockDisplay === 'absent') && !m.hScroll,
    JSON.stringify(m))
}

// ══ F. 全程无运行期错误 ═══════════════════════════════════════════════
const errs = await cdp.evalJs('window.__errs || []')
step('全程无 console.error / 未捕获异常', errs.length === 0, JSON.stringify(errs.slice(0, 3)))

await cdp.close()

const fail = results.filter((r) => !r.ok)
console.log(`\n第四十七轮判据：${results.length - fail.length}/${results.length} 通过`)
if (fail.length > 0) {
  console.log('FAILED:')
  for (const f of fail) console.log('  - ' + f.name)
  process.exit(1)
}
