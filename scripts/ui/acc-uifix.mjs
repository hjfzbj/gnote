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
      /*
       * 【第四十四轮】折叠态必须**同时**留着「折叠」与「沉浸」两枚按钮。
       * 旧实现把沉浸按钮设成 display:none，用户报的原话是"把第一栏折叠后，
       * 必须先展开第一栏，才能点沉浸模式按钮"。
       * 这里量两件事：① 命中测试能点到（没有被裁掉 / 没被别的元素盖住）；
       * ② 与折叠按钮**不重叠**（56px 图标条里竖排，并排会溢出后被裁掉一半）。
       */
      var z = document.querySelector('.side-collapse-focus');
      var zr = z ? z.getBoundingClientRect() : null;
      var zHit = zr ? document.elementFromPoint(Math.round(zr.left + zr.width / 2), Math.round(zr.top + zr.height / 2)) : null;
      return {
        sideWidth: Math.round(document.querySelector('.shell-side').getBoundingClientRect().width),
        navWidth: Math.round(document.querySelector('.side').getBoundingClientRect().width),
        svgTotal: svgs.length,
        svgVisible: visible,
        collapseBtnClickable: !!(cbHit && (cbHit === cb || cb.contains(cbHit))),
        collapseBtnLeft: Math.round(cbr.left),
        zenExists: !!z,
        zenVisible: !!zr && zr.width > 0 && zr.height > 0,
        zenClickable: !!(zHit && (zHit === z || z.contains(zHit))),
        zenOverlapsCollapse: !!zr && zr.top < cbr.bottom - 1 && cbr.top < zr.bottom - 1,
        zenLabel: z ? z.getAttribute('aria-label') : null,
      };
    })()`)
    console.log('  ' + JSON.stringify(fold))
    step('折叠态：图标全部落在可见区', fold.svgTotal > 0 && fold.svgVisible === fold.svgTotal,
      `${fold.svgVisible}/${fold.svgTotal} 可见，nav 宽 ${fold.navWidth}`)
    step('折叠态：折叠按钮可点（能恢复）', fold.collapseBtnClickable, `按钮 left=${fold.collapseBtnLeft}`)
    step('折叠态：沉浸按钮仍在且可点（不必先展开第一栏）',
      fold.zenExists && fold.zenVisible && fold.zenClickable && !fold.zenOverlapsCollapse,
      `visible=${fold.zenVisible} clickable=${fold.zenClickable} overlap=${fold.zenOverlapsCollapse} label=${fold.zenLabel}`)

    /*
     * 【第四十六轮】折叠态两枚按钮必须**同形**：不许给「沉浸」单独上一层底。
     *
     * 第四十四轮给过 `.side-collapsed .side-collapse-focus { background: var(--c-surface) }`，
     * 理由是"没有文字时靠有没有底区分主次"。实测效果相反：侧栏底是 `--c-surface-2`
     * （paper #ebeae8），白底（#ffffff）在上面是**比周围更亮**的一块方块，读起来像
     * "这个按钮被选中了"，用户原话是"有个白色背景和其它的不协调"。
     *
     * 这里必须比**底色与前景色两者**：只比底色会把"底色相同但图标一深一浅"判绿，
     * 而图标色差同样来自那条被删的规则家族（它会带上 `color`）。
     */
    const sameLook = await cdp.evalJs(`(function () {
      /* 【第四十七轮】第四十七轮给侧栏标题行加了第三枚按钮（.side-pin，只在
         840–1080 显示）。这里数的是**折叠态真正并排的那两枚**，必须按可见性过滤：
         直接数 .side-head .side-collapse 会在 1600 视口数到 3（第三枚是
         display:none），n===2 就假红。 */
      var a = Array.prototype.filter.call(
        document.querySelectorAll('.side-head .side-collapse'),
        function (x) { return x.offsetParent !== null && getComputedStyle(x).display !== 'none' },
      );
      if (a.length < 2) return { n: a.length };
      var s1 = getComputedStyle(a[0]), s2 = getComputedStyle(a[1]);
      return {
        n: a.length,
        bg1: s1.backgroundColor, bg2: s2.backgroundColor,
        c1: s1.color, c2: s2.color,
      };
    })()`)
    step('折叠态：两枚按钮同形（无单独底色 / 无色差）',
      sameLook.n === 2 && sameLook.bg1 === sameLook.bg2 && sameLook.c1 === sameLook.c2,
      JSON.stringify(sameLook))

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

    /*
     * 恢复把手的形态（第五十轮 · 第七版）：**实色线 → 玻璃胶囊 → 张成玻璃球**。
     *
     * 被否掉的四版都不许回来：
     *   · 第四十四轮"4px 竖线 + hover 长页签"——常态色用 --c-border，与 surface
     *     几乎同色（用户："太淡，客户体验不好"）；
     *   · 第四十六轮"1px 描边 + 透明底窄矩形"——描边只能表达边界；
     *   · 第四十七轮"常驻玻璃耳"——常态就是一块浅色面，静止时它是屏幕里最亮的一块；
     *   · 第四十八 / 四十九轮"竖线 → 狭长页签 + 圆头 + 光缝 + 扫光"——尺寸一轮轮
     *     加大，用户仍不满意：**问题在形状，不在尺寸**。
     *
     * 第六版换成圆形抓手，用户没有否形状，否的是"不够玻璃、不够炫"。第七版因此
     * **只重做材质与光**：常态 8×44 玻璃胶囊（radial 受光 + linear 明暗差双层渐变
     * + backdrop-filter），hover 张成 44×44 玻璃球，再叠三段光（旋转锥形弧光 /
     * 呼吸辉光 / 内底反光）。两段动画常态 paused，hover 才 running。
     */
    /*
     * 量「常态」之前要定两件事：**被测环境**与**指针位置**。
     *
     * ① 环境：本机无头 Chrome 实测 `(prefers-reduced-motion: reduce)` 为 **true**
     *    （Windows「动画效果」关）。而 reduced-motion 段里那句 `animation: none`
     *    是**简写**，会把 `animation-play-state` 一并重置回初始值 `running` ——
     *    于是断言读到 `before=0/running`，看起来像"常态在跑动画"。
     *    这不是样式错，是**判据环境盲**（acc-ui28 里已经踩过一次，那里显式钉了
     *    no-preference，本脚本当时漏了）。测动效前必须显式声明环境。
     * ② 指针：上一步刚点过沉浸按钮，指针还停在它附近 —— 而恢复条出现的位置正好在
     *    那一带，不移开读到的是 hover 态。
     */
    await cdp.send('Emulation.setEmulatedMedia', {
      features: [{ name: 'prefers-reduced-motion', value: 'no-preference' }],
    })
    await cdp.send('Input.dispatchMouseEvent', { type: 'mouseMoved', x: 800, y: 300 })
    await sleep(420)
    const railRest = await cdp.evalJs(`(function () {
      var p = document.querySelector('.shell-rail-tab');
      if (!p) return { exists: false };
      var c = getComputedStyle(p), b = p.getBoundingClientRect();
      var ico = p.querySelector('svg');
      var ics = ico ? getComputedStyle(ico) : null;
      var pb = getComputedStyle(p, '::before'), pa = getComputedStyle(p, '::after');
      return {
        exists: true, w: Math.round(b.width), h: Math.round(b.height),
        left: Math.round(b.left), cy: Math.round(b.top + b.height / 2),
        bgImage: c.backgroundImage, bgColor: c.backgroundColor, bw: c.borderTopWidth,
        // 第十轮：恒定 34px + clip-path 只露 6px，宽度不再是布局动画的输入。
        clip: c.clipPath || '', tp: c.transitionProperty || '',
        rTL: parseFloat(c.borderTopLeftRadius), rTR: parseFloat(c.borderTopRightRadius),
        bf: c.backdropFilter || c.webkitBackdropFilter || 'none',
        hasSvg: !!ico, icoCls: ico ? (ico.getAttribute('class') || '') : '',
        icoOp: ics ? ics.opacity : '-',
        beforeContent: pb.content, afterContent: pa.content,
        vh: window.innerHeight,
      };
    })()`)
    /*
     * 【第十轮 · 性能改写】把手从 6↔34 的 `width` 过渡改成**恒定 34px +
     * clip-path 只露 6px**：视觉不变，但不再逐帧重排（P194 / P318 同口径）。
     * 减法仍然成立：无模糊、无渐变、无伪元素；再加一条反向断言 ——
     * 过渡清单里不许出现任何布局属性，否则等于把重排又请回来。
     */
    step('沉浸把手常态：恒定 34×48 页签 + clip-path 只露 6px（无布局属性过渡）',
      railRest.exists && railRest.w === 34 && railRest.h === 48 &&
      railRest.bw === '0px' && railRest.rTL === 0 && railRest.rTR === 10 &&
      /^inset\(/.test(railRest.clip) && /28px/.test(railRest.clip) &&
      !/\b(width|height|margin|padding|top|left|right|bottom|border-radius|all)\b/.test(railRest.tp),
      JSON.stringify(railRest).slice(0, 340))
    step('沉浸把手常态：无玻璃、无渐变、无光（减法版）',
      (railRest.bf === 'none' || railRest.bf === '') &&
      railRest.bgImage === 'none' &&
      railRest.beforeContent === 'none' && railRest.afterContent === 'none',
      `bf=${railRest.bf} img=${railRest.bgImage} before=${railRest.beforeContent} after=${railRest.afterContent}`)
    step('沉浸把手常态：PanelLeftOpen 在但透明（无三点、无抓手点）',
      railRest.hasSvg && /lucide-panel-left-open/.test(railRest.icoCls) && railRest.icoOp === '0',
      `cls=${railRest.icoCls} op=${railRest.icoOp}`)
    step('沉浸把手：停在左侧中部',
      railRest.left <= 4 && Math.abs(railRest.cy - railRest.vh / 2) <= 3,
      `left=${railRest.left} cy=${railRest.cy} vh=${railRest.vh}`)

    await cdp.send('Input.dispatchMouseEvent', { type: 'mouseMoved', x: 10, y: railRest.cy })
    await sleep(620)
    const railHover = await cdp.evalJs(`(function () {
      var p = document.querySelector('.shell-rail-tab');
      var c = getComputedStyle(p), b = p.getBoundingClientRect();
      var ico = p.querySelector('svg');
      var ics = ico ? getComputedStyle(ico) : null;
      /*
       * 圆角必须**折成像素**再判形状。
       *
       * getComputedStyle 对百分比圆角原样返回 "50%"，parseFloat 得 50，拿去和
       * 短边比必然假红。百分比圆角的像素值 = 比例 × 短边。
       * 注意：这段在模板字符串里，注释中**不能出现反引号**（会提前闭合）。
       */
      var rv = c.borderTopRightRadius;
      var rPx = rv.indexOf('%') >= 0
        ? (parseFloat(rv) / 100) * Math.min(b.width, b.height)
        : parseFloat(rv);
      return {
        w: Math.round(b.width), h: Math.round(b.height), left: Math.round(b.left),
        bgColor: c.backgroundColor, bgImage: c.backgroundImage,
        rTL: parseFloat(c.borderTopLeftRadius), rPx: rPx, rRaw: rv,
        bf: c.backdropFilter || c.webkitBackdropFilter || 'none',
        shadow: c.boxShadow || '',
        hasSvg: !!ico, icoCls: ico ? (ico.getAttribute('class') || '') : '',
        icoOp: ics ? ics.opacity : '-',
      };
    })()`)
    /*
     * 【第五十三轮】hover = **34×48 页签** + PanelLeftOpen 浮现。
     * 形状判定：右缘圆角小于短边的一半（等于一半就是正圆 = FAB 语汇，已被否），
     * 左缘必须保持 0（贴边，不是浮起的胶囊）。
     */
    step('沉浸把手 hover：长成 34×48 页签（贴边，不从中间张开）',
      railHover.w === 34 && railHover.h === 48 && railHover.left === 0 &&
      railHover.rTL === 0 && railHover.rPx >= 8 && railHover.rPx <= 12 &&
      railHover.rPx < Math.min(railHover.w, railHover.h) / 2 - 2,
      JSON.stringify(railHover).slice(0, 260))
    step('沉浸把手 hover：浅底 + 发丝环 + PanelLeftOpen 浮现（无玻璃/无光）',
      railHover.bgColor !== railRest.bgColor && railHover.bgImage === 'none' &&
      (railHover.bf === 'none' || railHover.bf === '') &&
      // getComputedStyle 会把 boxShadow 规范化成「颜色 偏移 inset」的顺序，
      // 按字面量钉必然假红 —— 改判"有一条 inset 环 + 至少两层颜色"。
      (railHover.shadow.match(/inset/g) ?? []).length >= 1 &&
      (railHover.shadow.match(/rgba?\(|color\(/g) ?? []).length >= 2 &&
      railHover.hasSvg && /lucide-panel-left-open/.test(railHover.icoCls) &&
      railHover.icoOp === '1',
      JSON.stringify({ bf: railHover.bf, ico: railHover.icoCls, op: railHover.icoOp, bg: railHover.bgColor }))
    await cdp.send('Input.dispatchMouseEvent', { type: 'mouseMoved', x: 800, y: 300 })
    await sleep(200)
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

    // ④ 创建入口的**归属**
    //
    // 【第四十四轮 · 判据随设计反转】旧判据是"全应用只有一处 .list-new"。第四十一轮
    // 定稿"创建属于容器，不属于聚合视图"之后，默认落在「全部笔记」（无收窄）时
    // `.list-new` 的数量是 **0** 而不是 1 —— 判据过期，长期假红。
    //
    // 现在钉的是两件事，缺一不可：
    //   ① 全部笔记（无收窄）→ 0 枚（聚合视图不给创建：在这里新建等于让系统替你
    //      选一个容器）；
    //   ② 收件箱（容器）    → 恰好 1 枚，且是纯图标 + --tap-min 规格。
    // 只测 ② 会把"两处都有"判绿；只测 ① 会把"哪都没有"判绿。
    const clickSide = async (text) =>
      cdp.evalJs(`(function(){
        var els = document.querySelectorAll('.side-item, .side-node');
        for (var i = 0; i < els.length; i++) {
          var sp = els[i].querySelector('.side-text');
          var t = (sp ? sp.textContent : els[i].textContent || '').trim();
          if (t === '${text}') { els[i].scrollIntoView({ block: 'nearest' }); els[i].click(); return true }
        }
        return false
      })()`)
    const countNew = () => cdp.evalJs(`document.querySelectorAll('.list-new').length`)

    await clickSide('全部笔记')
    await sleep(900)
    const inAll = await countNew()
    step('全部笔记（无收窄）：不给创建入口（创建属于容器，不属于聚合视图）',
      inAll === 0, `list-new=${inAll}`)

    const clickedInbox = await clickSide('收件箱')
    await sleep(900)
    const inInbox = await countNew()
    step('收件箱（容器）：恰好一枚创建入口', clickedInbox === true && inInbox === 1,
      `clicked=${clickedInbox} list-new=${inInbox}`)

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

    // ⑤ 级联菜单口径（第四十四轮用户报的第一条：菜单被读成"下拉式"）
    //
    // 必须用**真实鼠标移动**（Input.dispatchMouseEvent）：`mouseenter` 不冒泡，
    // 合成事件派发到子元素落不到 Vue 绑在 `.list-menu-group` 容器上的 @mouseenter ——
    // 探针会看到空的子菜单，误判成"没实现"。
    //
    // 三项各指一个病因：
    //   ① 子菜单浮在父项**右侧**且与父项顶端对齐（不是"在下面展开"）；
    //   ② 父项箭头**不旋转**（旧实现的 rotate(90deg) 把「›」转成「⌄」，与①矛盾）；
    //   ③ 移到**同级项**（收件箱里才有「导入到此…」）时子菜单**收起** —— 否则它一直
    //      悬在那两个同级项头上，用户就会把同级项读成子项。
    //
    // 菜单可能还开着（③ 里的 Escape 只对聚焦元素生效，而合成 click 不产生 mousedown、
    // 触发不了"点外面关闭"）—— 开着的状态下再点一次会把它关掉。先看再点。
    const menuAlreadyOpen = await cdp.evalJs(`!!document.querySelector('.list-menu')`)
    if (!menuAlreadyOpen) {
      await cdp.evalJs(`(function () { var b = document.querySelector('.list-menu-btn'); if (b) b.click(); })()`)
      await sleep(600)
    }
    const centerOf = async (selText) =>
      cdp.evalJs(`(function () {
        var els = document.querySelectorAll('.list-menu-item');
        for (var i = 0; i < els.length; i++) {
          var t = (els[i].querySelector('.mi-text') || els[i]).textContent.trim();
          if (t.indexOf('${selText}') === 0) {
            var r = els[i].getBoundingClientRect();
            return { x: Math.round(r.left + r.width / 2), y: Math.round(r.top + r.height / 2) };
          }
        }
        return null;
      })()`)
    const hoverView = await centerOf('展示方式')
    if (hoverView) {
      await cdp.send('Input.dispatchMouseEvent', { type: 'mouseMoved', x: hoverView.x, y: hoverView.y, button: 'none' })
      await sleep(500)
    }
    const cascade = await cdp.evalJs(`(function () {
      var els = document.querySelectorAll('.list-menu-parent');
      var p = null;
      for (var i = 0; i < els.length; i++) {
        if ((els[i].textContent || '').indexOf('展示方式') >= 0) { p = els[i]; break }
      }
      if (!p) return { ok: false };
      var svg = p.querySelector('svg');
      var caret = svg ? getComputedStyle(svg).transform : 'none';
      var sub = document.querySelector('.list-submenu');
      var pr = p.getBoundingClientRect();
      var sr = sub ? sub.getBoundingClientRect() : null;
      return {
        ok: true,
        caret: caret,
        open: p.className.indexOf('list-menu-parent-open') >= 0,
        subDx: sr ? Math.round(sr.left - pr.right) : null,
        subDy: sr ? Math.round(sr.top - pr.top) : null,
      };
    })()`)
    console.log('  级联: ' + JSON.stringify(cascade))
    step('「⋯」级联：子菜单浮在父项右侧、与父项顶端对齐（不是向下展开）',
      cascade.ok && cascade.subDx >= -1 && cascade.subDx <= 8 && Math.abs(cascade.subDy) <= 2,
      `left-parentRight=${cascade.subDx} top-parentTop=${cascade.subDy}`)
    step('「⋯」级联：展开只换底色，父项箭头不旋转（恒指子菜单方向）',
      cascade.ok && cascade.open && cascade.caret === 'none', `transform=${cascade.caret}`)
    const hoverImport = await centerOf('导入到此')
    let siblingOk = false
    let siblingDetail = 'menu item 缺失'
    if (hoverImport) {
      await cdp.send('Input.dispatchMouseEvent', { type: 'mouseMoved', x: hoverImport.x, y: hoverImport.y, button: 'none' })
      await sleep(500)
      const after = await cdp.evalJs(`(function () {
        var open = document.querySelectorAll('.list-menu-parent-open').length;
        var subs = document.querySelectorAll('.list-submenu').length;
        return { open: open, subs: subs };
      })()`)
      siblingOk = after.subs === 0 && after.open === 0
      siblingDetail = JSON.stringify(after)
    }
    step('「⋯」级联：移到同级项（导入到此…）即收起子菜单', siblingOk, siblingDetail)
    await cdp.evalJs(`document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))`)
    await sleep(400)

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
      var d = document.querySelector('.welcome-desc');
      return {
        cards: document.querySelectorAll('.card').length,
        listNew: document.querySelectorAll('.list-new').length,
        welcomeBtn: document.querySelectorAll('.welcome-btn').length,
        welcome: !!document.querySelector('.welcome'),
        welcomeText: d ? d.textContent.replace(/\\s+/g, '') : '',
        loggedIn: location.pathname !== '/login',
      };
    })()`)
    console.log('  空库（清掉 ' + cleared + ' 篇后）: ' + JSON.stringify(before))
    step('空库：已登录（不是停在 /login）', before.loggedIn)
    step('空库：列表 0 条', before.cards === 0)
    // 空库首屏落在「全部笔记 + 无收窄」= 聚合视图 → 按第四十一轮口径**不给**创建入口。
    // 这一条与下面"收件箱给一枚"必须成对：只测一边会把"两处都有"或"哪都没有"判绿。
    step('空库 + 全部笔记（无收窄）：0 枚创建入口（创建属于容器，不属于聚合视图）',
      before.listNew === 0, `list-new=${before.listNew}`)
    // 欢迎引导的指路文案必须指向**真实存在**的控件。旧文案是"点击列表顶部的「+」"
    // —— 而聚合视图（空库首屏所在的那个）恰恰没有那一枚 +，一句指向空气的指路。
    // 新文案先指向侧栏「收件箱」（那是容器，一步可达），再说那里的「+」。
    // 所以判据钉两件事：① 必须出现「收件箱」；② 旧的孤立指路句必须消失。
    step('空库：欢迎文案先指向侧栏「收件箱」，不再孤立地指聚合视图里不存在的「+」',
      before.welcome && before.welcomeText.includes('收件箱') &&
        !before.welcomeText.includes('点击列表顶部的「+」'),
      before.welcomeText.slice(0, 60))

    // 空库的真正创建路径在**容器**上：侧栏「收件箱」。
    const gotoInbox = await cdp.evalJs(`(function(){
      var els = document.querySelectorAll('.side-item, .side-node');
      for (var i = 0; i < els.length; i++) {
        var sp = els[i].querySelector('.side-text');
        var t = (sp ? sp.textContent : els[i].textContent || '').trim();
        if (t === '收件箱') { els[i].scrollIntoView({ block: 'nearest' }); els[i].click(); return true }
      }
      return false
    })()`)
    await sleep(1200)
    const inboxEntries = await cdp.evalJs(`document.querySelectorAll('.list-new').length`)
    step('空库：走侧栏「收件箱」后出现创建入口', gotoInbox === true && inboxEntries === 1,
      `clicked=${gotoInbox} list-new=${inboxEntries}`)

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
