// 布局探针：在真实 Chrome 里量元素盒模型，输出可读表格。
//
// 为什么不能只看截图：截图要靠人眼估像素，"左内边距差 4px""右侧溢出 3px"
// 这类问题在缩略图里根本看不出来。盒模型是数字，能直接判。
//
// 用法：
//   node scripts/ui/probe.mjs --cookie=<auth_token> \
//     [--widths=1600,1280,1080,900,760,600,390] [--url=http://127.0.0.1:18080]
//
// 判据（FAIL 行即问题）：
//   · 横向溢出：任一问量元素的 scrollWidth > clientWidth + 1，或
//     document.scrollWidth > innerWidth（整页出现横向滚动条）；
//   · 三栏越界：.shell-side/.shell-mid/.shell-main 任一的 right > innerWidth + 1；
//   · 内容贴边：.list-body / .list-bar 的计算 padding-left < 8px。

import { arg, launch, sleep } from './cdp.mjs'
import flowEditor from './flow-editor.mjs'

const URL_ = arg('url', 'http://127.0.0.1:18080')
const COOKIE = arg('cookie', '')
const WIDTHS = arg('widths', '1600,1280,1080,900,760,600,390')
  .split(',')
  .map((s) => Number(s.trim()))
  .filter((n) => Number.isFinite(n) && n > 0)

// 每次量布局都要问的元素。sel 为空串表示文档本身。
const PROBES = [
  '',
  '.shell',
  '.shell-side',
  '.shell-mid',
  '.shell-main',
  '.side',
  '.side-head',
  '.side-collapse',
  '.list',
  '.list-bar',
  '.list-burger',
  '.list-bar-row',
  '.list-body',
  '.card',
  '.titlebar',
  '.toolbar',
  '.tb',
  '.body',
  '.body-main',
  '.cm-host',
  '.np-body',
  '.np-body.narrow',
  '.statusbar',
]

// 量一个元素的盒模型 + 是否横向溢出。元素不存在时返回 null（不报错）。
const MEASURE_FN = `(function () {
  var sels = ${JSON.stringify(PROBES)};
  var out = [];
  for (var i = 0; i < sels.length; i++) {
    var el = sels[i] === '' ? document.documentElement : document.querySelector(sels[i]);
    if (!el) { out.push({ sel: sels[i] || '(doc)', missing: true }); continue; }
    var r = el.getBoundingClientRect();
    var cs = getComputedStyle(el);
    out.push({
      sel: sels[i] || '(doc)',
      x: Math.round(r.x), w: Math.round(r.width),
      right: Math.round(r.right),
      cw: el.clientWidth, sw: el.scrollWidth,
      padL: cs.paddingLeft, padR: cs.paddingRight,
      maxW: cs.maxWidth, display: cs.display, pos: cs.position,
      overflowX: cs.overflowX,
      // 元素自身内容是否比盒子宽（= 被裁掉 / 溢出）
      innerOverflow: el.scrollWidth > el.clientWidth + 1
    });
  }
  return out;
})()`

/** 页面级横向溢出：整页能否左右滚。 */
const PAGE_OVERFLOW_FN = `(function () {
  var d = document.documentElement;
  return { innerWidth: window.innerWidth, scrollWidth: d.scrollWidth, clientWidth: d.clientWidth };
})()`

function fmt(m) {
  if (m.missing) return '  -- 缺失 --'
  const pad = `${m.padL}/${m.padR}`
  return `x=${String(m.x).padStart(5)} w=${String(m.w).padStart(5)} right=${String(m.right).padStart(5)} 内边距=${pad.padEnd(11)} 盒子=${String(m.cw).padStart(5)} 内容=${String(m.sw).padStart(5)}${m.innerOverflow ? '  ⚠内容溢出' : ''}`
}

async function measure(cdp, label) {
  const rows = await cdp.evalJs(MEASURE_FN)
  const page = await cdp.evalJs(PAGE_OVERFLOW_FN)
  const fails = []

  if (page.scrollWidth > page.innerWidth + 1) {
    fails.push(`整页横向溢出：scrollWidth=${page.scrollWidth} > innerWidth=${page.innerWidth}`)
  }
  /*
   * ≥1440px 的 4.14.4「浮层 + 平移」设计：`.shell-main` 改为 position:absolute、
   * 盒子宽 = 100% − 24px，再被 --rail-shift 平移到轨道右缘。它的盒子**故意**
   * 比可见区宽（富余那段藏在左右栏浮层底下），由 `.shell` 的 overflow:hidden
   * 裁掉 —— 这一档下"盒子越出视口"是设计而非缺陷，真正的风险（整页出现横向
   * 滚动条）已由上面的 page 级检查覆盖。故这两项检查对该档豁免。
   */
  const overlay = rows.find((r) => r.sel === '.shell-main')?.pos === 'absolute'
  if (overlay) console.log('  （≥1440px 浮层平移档：.shell-main 盒子宽于可见区属设计，豁免越界检查）')
  for (const m of rows) {
    if (m.missing) continue
    if (m.innerOverflow && !(overlay && m.sel === '.shell')) {
      fails.push(`${m.sel} 内容比盒子宽：scrollWidth=${m.sw} > clientWidth=${m.cw}（${m.overflowX}）`)
    }
    if (m.sel.startsWith('.shell-') && !(overlay && m.sel === '.shell-main') && m.right > page.innerWidth + 1) {
      fails.push(`${m.sel} 越出视口右缘：right=${m.right} > innerWidth=${page.innerWidth}`)
    }
  }
  // 第二列内容贴边：左右内边距都小于 8px 视为贴边。
  for (const sel of ['.list-bar', '.list-body']) {
    const m = rows.find((r) => r.sel === sel)
    if (m && !m.missing && parseInt(m.padL, 10) < 8) {
      fails.push(`${sel} 左内边距不足：${m.padL}`)
    }
  }

  console.log(`\n── ${label} ── 视口 ${page.innerWidth}px`)
  for (const m of rows) {
    console.log(`  ${(m.sel || '(doc)').padEnd(16)} ${fmt(m)}`)
  }
  if (fails.length) {
    for (const f of fails) console.log(`  FAIL ${f}`)
  } else {
    console.log('  OK 无溢出 / 无越界 / 无贴边')
  }
  return fails
}

/**
 * 点一个按钮（按 title 或 aria-label 匹配），返回是否点中。
 *
 * 匹配规则是**精确相等或前缀**：折叠按钮的文案带状态后缀
 * （`折叠侧边栏（只留图标）` / `展开侧边栏（显示文字）`），精确匹配会在
 * 文案微调后静默找不到目标（探针报 FAIL 但应用是好的）。
 */
async function clickByLabel(cdp, label) {
  return cdp.evalJs(
    `(function () {
       var want = ${JSON.stringify(label)};
       var els = Array.from(document.querySelectorAll('button'));
       var hit = els.find(function (b) {
         var al = b.getAttribute('aria-label') || '';
         var ti = b.getAttribute('title') || '';
         return al === want || ti === want || al.indexOf(want) === 0 || ti.indexOf(want) === 0;
       });
       if (!hit) return false;
       hit.click();
       return true;
     })()`,
  )
}

/**
 * 按**可见文本**点一个元素（菜单项没有 aria-label，只有 span 文本）。
 * selector 限定查找范围，text 精确匹配某个后代的 textContent。
 */
async function clickByText(cdp, selector, text) {
  return cdp.evalJs(
    `(function () {
       var els = Array.from(document.querySelectorAll(${JSON.stringify(selector)}));
       var hit = els.find(function (el) {
         return el.textContent.replace(/\\s+/g, '').indexOf(${JSON.stringify(text)}) >= 0;
       });
       if (!hit) return false;
       hit.click();
       return true;
     })()`,
  )
}

/**
 * 走「列表设置」两级菜单切展示方式（卡片 / 列表）。
 *
 * 注意 `pickView` 只把二级面板收回一级（barSub=null），**不关一级菜单**
 * （barMenuOpen 保持 true）—— 所以 helper 必须幂等：菜单已开时不再点触发器
 * （再点一下会把它关掉），二级停在别的组时先点返回。
 */
async function pickView(cdp, viewText) {
  const open = await cdp.evalJs(`(function(){return !!document.querySelector('.list-menu')})()`)
  if (!open) {
    if (!(await clickByLabel(cdp, '列表设置'))) return false
    await sleep(250)
  }
  const atRoot = await cdp.evalJs(`(function(){return !!document.querySelector('.list-menu-parent')})()`)
  if (!atRoot) {
    await cdp.evalJs(`(function(){var b=document.querySelector('.list-menu-back');if(b)b.click();return !!b})()`)
    await sleep(200)
  }
  if (!(await clickByText(cdp, '.list-menu-parent', '展示方式'))) return false
  await sleep(250)
  return clickByText(cdp, '.list-menu-item', viewText)
}

/** 量当前列表第一张卡片的形态（卡片态 vs 列表态）。 */
const CARD_FN = `(function(){
  var card = document.querySelector('.card');
  if (!card) return null;
  var cs = getComputedStyle(card);
  var r = card.getBoundingClientRect();
  var ex = card.querySelector('.card-excerpt');
  var exCs = ex ? getComputedStyle(ex) : null;
  var cover = card.querySelector('.card-cover');
  var cr = cover ? cover.getBoundingClientRect() : null;
  var title = card.querySelector('.card-title');
  var tr = title ? title.getBoundingClientRect() : null;
  return {
    mode: card.getAttribute('data-mode'),
    flex: cs.flexDirection,
    bg: cs.backgroundColor,
    bdTop: cs.borderTopWidth, bdLeft: cs.borderLeftWidth,
    bdBottom: cs.borderBottomWidth, bdRight: cs.borderRightWidth,
    radius: cs.borderTopLeftRadius,
    h: Math.round(r.height), w: Math.round(r.width),
    excerptDisplay: exCs ? exCs.display : null,
    excerptClamp: exCs ? (exCs.webkitLineClamp || exCs.lineClamp) : null,
    coverBox: cr ? Math.round(cr.width) + 'x' + Math.round(cr.height) : null,
    titleW: tr ? Math.round(tr.width) : null,
    titleText: title ? title.textContent.trim() : ''
  };
})()`

async function main() {
  const cdp = await launch({ url: URL_, cookie: COOKIE, width: 1600, height: 900 })
  try {
    await flowEditor({ evalJs: cdp.evalJs, sleep })

    for (const w of WIDTHS) {
      await cdp.setViewport(w)
      await measure(cdp, `第${WIDTHS.indexOf(w) + 1}档 w=${w}`)
    }

    // ── 专项六：断点形态（方案书 4.2 断点表，D3 / D8 / D9）─────────────
    //
    // 权威口径是**方案书 4.2**（528–529 行）：<600 单列、600–1080 双栏
    //（列表 + 编辑器同屏）、≥1081 三栏（侧边栏常驻）。
    // 注意：验收文档 D3 里"768px 单列"那条是**过期文案**（第 46 条修复前的
    // 描述），4.2 明写 600–840 为双栏，D8 与条目 46 才是现行口径。
    console.log('\n===== 专项六：断点形态（方案书 4.2）=====')
    const SHAPE_FN = `(function(){
      function vis(sel){var el=document.querySelector(sel);if(!el)return null;var cs=getComputedStyle(el);if(cs.display==='none')return false;var r=el.getBoundingClientRect();return r.width>=1&&r.height>=1}
      function box(sel){var el=document.querySelector(sel);if(!el)return null;var r=el.getBoundingClientRect();return {x:Math.round(r.x),w:Math.round(r.width),right:Math.round(r.right)}}
      var sb=box('.shell-side');
      return {
        inner:window.innerWidth,
        sideX:sb?sb.x:null, sideW:sb?sb.w:null,
        mid:vis('.shell-mid'),
        main:vis('.shell-main'),
        burger:vis('.list-burger'),
        edBurger:vis('.ed-burger'),
        page:document.documentElement.scrollWidth
      }
    })()`
    for (const w of [375, 600, 744, 840, 1024, 1080, 1081, 1440]) {
      await cdp.setViewport(w)
      await sleep(250)
      const s = await cdp.evalJs(SHAPE_FN)
      const bad = []
      if (s.page > s.inner + 1) bad.push(`整页横向溢出 scrollWidth=${s.page}>innerWidth=${s.inner}`)
      const drawer = s.sideX !== null && s.sideX < -1
      const resident = s.sideX !== null && s.sideX >= -1
      if (w < 600) {
        if (!s.main) bad.push('单列档应可见编辑器')
        if (s.mid) bad.push('单列档不应列表与编辑器同屏')
        if (!drawer) bad.push(`侧边栏应为抽屉（sideX=${s.sideX}）`)
        // 单列档中栏被隐藏，抽屉入口落到编辑器标题栏的 .ed-burger（方案书 4.2）
        if (!(s.burger || s.edBurger)) bad.push('单列档应有汉堡入口')
      } else if (w < 1081) {
        if (!s.mid || !s.main) bad.push(`双栏档应列表与编辑器同屏（mid=${s.mid} main=${s.main}）`)
        if (!drawer) bad.push(`双栏档侧边栏应为抽屉（sideX=${s.sideX}）`)
        if (!s.burger) bad.push('双栏档应有汉堡入口')
      } else {
        if (!resident) bad.push(`≥1081 侧边栏应常驻（sideX=${s.sideX}）`)
        if (!s.mid || !s.main) bad.push('三栏档应三列齐全')
        if (s.burger) bad.push('≥1081 汉堡应隐藏')
        if (s.edBurger) bad.push('≥1081 标题栏汉堡应隐藏')
      }
      const shape = w < 600 ? '单列' : w < 1081 ? '双栏' : '三栏'
      console.log(`  w=${String(w).padStart(5)} ${shape}  sideX=${s.sideX} mid=${s.mid} main=${s.main} burger=${s.burger} edBurger=${s.edBurger} → ${bad.length ? 'FAIL ' + bad.join('；') : 'OK'}`)
    }

    // ── 专项一：侧边栏折叠 / 展开 ──────────────────────────────────────
    await cdp.setViewport(1600)
    console.log('\n===== 专项一：侧边栏折叠 =====')
    const before = await cdp.evalJs(
      `(function(){var r=document.querySelector('.shell-side').getBoundingClientRect();var b=document.querySelector('.list-bar').getBoundingClientRect();return {sideW:Math.round(r.width),listX:Math.round(b.x),listPadL:getComputedStyle(document.querySelector('.list-body')).paddingLeft}})()`,
    )
    console.log('  折叠前：' + JSON.stringify(before))
    if (!(await clickByLabel(cdp, '折叠侧边栏'))) console.log('  FAIL 找不到「折叠侧边栏」按钮')
    await sleep(350)
    const after = await cdp.evalJs(
      `(function(){var r=document.querySelector('.shell-side').getBoundingClientRect();var b=document.querySelector('.list-bar').getBoundingClientRect();var btn=document.querySelector('.side-collapse');var br=btn?btn.getBoundingClientRect():null;var sr=document.querySelector('.shell-side').getBoundingClientRect();return {sideW:Math.round(r.width),listX:Math.round(b.x),listPadL:getComputedStyle(document.querySelector('.list-body')).paddingLeft,btnX:br?Math.round(br.x):null,btnW:br?Math.round(br.width):null,btnRight:br?Math.round(br.right):null,sideRight:Math.round(sr.right)}})()`,
    )
    console.log('  折叠后：' + JSON.stringify(after))
    if (after.btnRight > after.sideRight + 1) {
      console.log(`  FAIL 折叠按钮超出侧边栏右缘：btnRight=${after.btnRight} > sideRight=${after.sideRight}`)
    } else {
      console.log('  OK 折叠按钮在侧边栏内')
    }
    if (parseInt(after.listPadL, 10) < 8) console.log(`  FAIL 折叠后第二列左内边距不足：${after.listPadL}`)
    if (after.btnX !== null && before.listX !== after.listX) {
      console.log(`  INFO 第二列左缘随折叠从 ${before.listX} 移到 ${after.listX}（侧边栏变窄，属预期）`)
    }
    await clickByLabel(cdp, '展开侧边栏')
    await sleep(350)

    // ── 专项二：阅读宽度按钮 ──────────────────────────────────────────
    console.log('\n===== 专项二：阅读宽度按钮（预览态）=====')
    if (!(await clickByLabel(cdp, '预览'))) {
      console.log('  FAIL 找不到「预览」模式按钮')
    }
    await sleep(900)
    const narrowBefore = await cdp.evalJs(
      `(function(){var n=document.querySelector('.np-body');if(!n)return null;var r=n.getBoundingClientRect();return {x:Math.round(r.x),w:Math.round(r.width),right:Math.round(r.right),maxW:getComputedStyle(n).maxWidth,cls:n.className,page:document.documentElement.scrollWidth,inner:window.innerWidth}})()`,
    )
    console.log('  窄栏（默认）：' + JSON.stringify(narrowBefore))
    if (!(await clickByLabel(cdp, '切换为全屏预览'))) {
      console.log('  FAIL 找不到「切换为全屏预览」按钮')
    }
    await sleep(500)
    const wideAfter = await cdp.evalJs(
      `(function(){var n=document.querySelector('.np-body');if(!n)return null;var r=n.getBoundingClientRect();return {x:Math.round(r.x),w:Math.round(r.width),right:Math.round(r.right),maxW:getComputedStyle(n).maxWidth,cls:n.className,page:document.documentElement.scrollWidth,inner:window.innerWidth}})()`,
    )
    console.log('  全屏（展开后）：' + JSON.stringify(wideAfter))
    if (wideAfter) {
      if (wideAfter.page > wideAfter.inner + 1) {
        console.log(`  FAIL 全屏预览导致整页横向溢出：scrollWidth=${wideAfter.page} > innerWidth=${wideAfter.inner}`)
      } else if (wideAfter.right > wideAfter.inner + 1) {
        console.log(`  FAIL 全屏预览右缘越出视口：right=${wideAfter.right} > innerWidth=${wideAfter.inner}`)
      } else if (wideAfter.w <= (narrowBefore?.w ?? 0)) {
        console.log(`  FAIL 展开后没有变宽：${wideAfter.w} <= ${narrowBefore?.w}`)
      } else {
        console.log('  OK 展开变宽且不溢出')
      }
    }
    // 再收回去，确认可逆
    if (await clickByLabel(cdp, '切换为舒适宽度预览')) {
      await sleep(500)
      const back = await cdp.evalJs(
        `(function(){var n=document.querySelector('.np-body');var r=n.getBoundingClientRect();return {w:Math.round(r.width),cls:n.className}})()`,
      )
      console.log('  收起后：' + JSON.stringify(back))
    }

    // ── 专项三：抽屉入口（≤ 1080px）────────────────────────────────────
    console.log('\n===== 专项三：窄屏抽屉入口 =====')
    await cdp.setViewport(900)
    const burger = await cdp.evalJs(
      `(function(){var b=document.querySelector('.list-burger');if(!b)return null;var cs=getComputedStyle(b);return {display:cs.display,w:Math.round(b.getBoundingClientRect().width)}})()`,
    )
    console.log('  900px 汉堡按钮：' + JSON.stringify(burger))
    if (!burger || burger.display === 'none') {
      console.log('  FAIL 900px 下汉堡按钮不可见（抽屉没有入口）')
    } else if (await clickByLabel(cdp, '打开侧边栏')) {
      await sleep(500)
      const drawer = await cdp.evalJs(
        `(function(){var s=document.querySelector('.shell-side');var m=document.querySelector('.shell-mask');var sr=s.getBoundingClientRect();return {drawerX:Math.round(sr.x),drawerW:Math.round(sr.width),drawerRight:Math.round(sr.right),mask:!!m,inner:window.innerWidth,page:document.documentElement.scrollWidth}})()`,
      )
      console.log('  抽屉打开：' + JSON.stringify(drawer))
      if (drawer.drawerRight > drawer.inner + 1) {
        console.log(`  FAIL 抽屉右缘越出视口：${drawer.drawerRight} > ${drawer.inner}`)
      } else if (drawer.page > drawer.inner + 1) {
        console.log(`  FAIL 抽屉打开后整页横向溢出：${drawer.page} > ${drawer.inner}`)
      } else {
        console.log('  OK 抽屉在视口内且不撑出滚动条')
      }
    } else {
      console.log('  FAIL 汉堡按钮点了没反应（gnote:open-sidebar 没接上）')
    }

    // ── 专项四：工具栏在窄容器是否溢出 ────────────────────────────────
    console.log('\n===== 专项四：工具栏自适应 =====')
    for (const w of [1080, 900, 760, 600, 390]) {
      await cdp.setViewport(w)
      const tb = await cdp.evalJs(
        `(function(){var t=document.querySelector('.toolbar');if(!t)return null;var r=t.getBoundingClientRect();var vis=Array.from(t.querySelectorAll('button')).filter(function(b){return b.offsetParent!==null});var last=vis[vis.length-1];var lr=last?last.getBoundingClientRect():null;return {w:Math.round(r.width),sw:t.scrollWidth,cw:t.clientWidth,btns:vis.length,lastRight:lr?Math.round(lr.right):null,overflow:t.scrollWidth>t.clientWidth+1}})()`,
      )
      const verdict = tb?.overflow ? 'FAIL 工具栏内容溢出' : 'OK'
      console.log(`  w=${String(w).padStart(5)} 工具栏宽=${tb?.w} 内容=${tb?.sw} 盒子=${tb?.cw} 可见按钮=${tb?.btns} 最后按钮右缘=${tb?.lastRight} → ${verdict}`)
    }

    // ── 专项五：≤840px 右侧面板为底部抽屉（4.4.2.5"移动端为底部抽屉"）──
    //
    // 原实现窄屏下是右侧覆盖层：390px 手机上 320px 面板盖掉正文 82%，
    // 只剩 70px 缝。方案书对移动端面板形态的原文是底部抽屉。
    console.log('\n===== 专项五：窄屏面板底部抽屉 =====')
    await cdp.setViewport(390)
    // D4：移动端右缘不应有 28px 停靠条（.dock 隐藏），面板入口走工具栏按钮。
    const dock = await cdp.evalJs(
      `(function(){var d=document.querySelector('.dock');if(!d)return null;var cs=getComputedStyle(d);return {display:cs.display,w:Math.round(d.getBoundingClientRect().width)}})()`,
    )
    console.log('  390px 停靠条 .dock：' + JSON.stringify(dock))
    if (!dock || dock.display === 'none') {
      console.log('  OK 移动端无右侧停靠条（D4）')
    } else {
      console.log(`  FAIL 移动端仍显示停靠条：display=${dock.display} w=${dock.w}（D4：白占 7.5% 横向宽度）`)
    }
    if (await clickByLabel(cdp, '属性面板')) {
      await sleep(500)
      const panel = await cdp.evalJs(
        `(function(){var p=document.querySelector('.panel');if(!p)return null;var cs=getComputedStyle(p);var r=p.getBoundingClientRect();var pp=document.querySelector('.pp');return {pos:cs.position,w:Math.round(r.width),x:Math.round(r.x),bottom:Math.round(r.bottom),maxH:cs.maxH||cs.maxHeight,inner:window.innerWidth,ih:window.innerHeight,page:document.documentElement.scrollWidth,ppH:pp?Math.round(pp.getBoundingClientRect().height):null,ppScroll:pp?pp.scrollHeight>pp.clientHeight+1:null}})()`,
      )
      console.log('  390px 面板：' + JSON.stringify(panel))
      if (!panel) {
        console.log('  FAIL 面板没打开（属性面板按钮点了没反应）')
      } else if (panel.pos !== 'fixed') {
        console.log(`  FAIL 面板不是 fixed 定位：${panel.pos}（≤840px 应为底部抽屉，不是右侧覆盖层）`)
      } else if (panel.x < -1 || panel.x + panel.w > panel.inner + 1) {
        console.log(`  FAIL 抽屉横向越出视口：x=${panel.x} w=${panel.w} inner=${panel.inner}`)
      } else if (Math.abs(panel.bottom - panel.ih) > 1) {
        console.log(`  FAIL 抽屉底缘没贴视口底：bottom=${panel.bottom} ≠ innerHeight=${panel.ih}`)
      } else if (panel.page > panel.inner + 1) {
        console.log(`  FAIL 抽屉打开后整页横向溢出：scrollWidth=${panel.page} > innerWidth=${panel.inner}`)
      } else {
        console.log('  OK 底部抽屉贴底、不越界、不撑出滚动条')
      }
    } else {
      console.log('  FAIL 找不到「属性面板」按钮')
    }

    // ── 专项七：卡片 / 列表视图结构差异（D5 / D6 / 手动 3）─────────────
    //
    // D5 是本批最关键的回归：用户报"卡片和列表样式完全一致"，上一轮没修干净。
    // 判据钉**结构**（flex 方向 / 卡片框 / 摘要行数 / 封面），不钉现象——
    // "看起来不一样"没法自动化，"column vs row + 有无边框 + 2 行 vs 1 行"可以。
    console.log('\n===== 专项七：卡片与列表视图（D5 / D6）=====')
    // 回列表页：点侧边栏「全部笔记」（QUICK 第三项）。
    await cdp.setViewport(1600)
    if (!(await clickByText(cdp, '.side-item', '全部笔记'))) {
      console.log('  FAIL 找不到侧边栏「全部笔记」入口，无法回列表页')
    }
    await sleep(700)
    for (let i = 0; i < 20; i += 1) {
      if (await cdp.evalJs("!!document.querySelector('.card')")) break
      await sleep(300)
    }

    const VIEW_WIDTHS = [1600, 900]
    const views = {}
    for (const w of VIEW_WIDTHS) {
      await cdp.setViewport(w)
      await sleep(400)
      for (const view of ['卡片', '列表']) {
        if (!(await pickView(cdp, view))) {
          console.log(`  FAIL w=${w} 切不到「${view}」视图（菜单没打开或选项不存在）`)
          continue
        }
        await sleep(500)
        const m = await cdp.evalJs(CARD_FN)
        views[`${w}-${view}`] = m
        console.log(`  w=${String(w).padStart(5)} ${view}态：` + JSON.stringify(m))
      }
    }
    const c1600 = views['1600-卡片']
    const l1600 = views['1600-列表']
    const c900 = views['900-卡片']
    const l900 = views['900-列表']
    const bad = []
    if (c1600 && l1600) {
      // 卡片态：竖排 + 有卡片框（四边有边框或可见背景）+ 摘要两行 + 有封面。
      if (c1600.flex !== 'column') bad.push(`卡片态应竖排（flex-direction=column），实为 ${c1600.flex}`)
      if (c1600.bg === 'rgba(0, 0, 0, 0)' && c1600.bdTop === '0px') {
        bad.push('卡片态没有卡片框（无背景且无边框）——退化成列表态')
      }
      if (c1600.excerptClamp !== '2') bad.push(`卡片态摘要应两行截断，实为 line-clamp=${c1600.excerptClamp}`)
      if (!c1600.coverBox) bad.push('卡片态没有封面横幅（.card-cover 缺失，种子笔记应带封面）')
      // 列表态：横排单行 + 无卡片框 + 只有底部分隔线。
      if (l1600.flex !== 'row') bad.push(`列表态应横排（flex-direction=row），实为 ${l1600.flex}`)
      if (l1600.bdTop !== '0px' || l1600.bdLeft !== '0px' || l1600.bdRight !== '0px') {
        bad.push(`列表态不应有卡片框（上/左/右边框应为 0），实为 ${l1600.bdTop}/${l1600.bdLeft}/${l1600.bdRight}`)
      }
      if (l1600.bdBottom === '0px') bad.push('列表态应有底部分隔线')
      if (l1600.coverBox) bad.push('列表态不应显示封面横幅（封面仅卡片视图，4.3.2）')
      // 两者必须"明显不同"：高度与 flex 方向都得不一样。
      if (c1600.h <= l1600.h) bad.push(`卡片态应比列表态高，实为 ${c1600.h} <= ${l1600.h}`)
      if (c1600.flex === l1600.flex) bad.push('卡片态与列表态 flex 方向相同 = 没做出结构差异')
    } else {
      bad.push('1600px 有一种视图没量到（菜单交互失败）')
    }
    // D5 第三句：平板宽度（840–1080px）下卡片同样显示得出来。
    if (c900 && l900) {
      if (c900.flex !== 'column' || !c900.coverBox) {
        bad.push(`900px 卡片态异常：flex=${c900.flex} cover=${c900.coverBox}`)
      }
      if (l900.flex !== 'row') bad.push(`900px 列表态应横排，实为 ${l900.flex}`)
      if (c900.h <= l900.h) bad.push(`900px 卡片态应比列表态高，实为 ${c900.h} <= ${l900.h}`)
    } else {
      bad.push('900px 有一种视图没量到（菜单交互失败）')
    }
    // D6：窄栏列表态标题不被 meta 挤没（标题要有可读宽度）。
    if (l900 && l900.titleW < 80) bad.push(`900px 列表态标题被挤到 ${l900.titleW}px（D6：标题应完整可读）`)
    console.log(bad.length ? bad.map((b) => '  FAIL ' + b).join('\n') : '  OK 卡片/列表结构差异成立（1600 与 900 两档）')

    // D6 后半：多选态底部操作条四个按钮不溢出、不重叠。
    await cdp.setViewport(900)
    await sleep(300)
    if (await clickByText(cdp, '.list-btn', '选择')) {
      await sleep(500)
      const actbar = await cdp.evalJs(
        `(function(){
           var bar = document.querySelector('.list-actbar');
           if (!bar) return null;
           var br = bar.getBoundingClientRect();
           var btns = Array.from(bar.querySelectorAll('.act-btn'));
           var rects = btns.map(function(b){var r=b.getBoundingClientRect();return {t:b.textContent.trim(),x:Math.round(r.x),w:Math.round(r.width),right:Math.round(r.right)}});
           var overlap = false;
           for (var i=1;i<rects.length;i++){ if (rects[i].x < rects[i-1].right - 1) overlap = true; }
           return {n:btns.length, sw:bar.scrollWidth, cw:bar.clientWidth, bw:Math.round(br.width), rects:rects, overlap:overlap};
         })()`,
      )
      console.log('  900px 多选操作条：' + JSON.stringify(actbar))
      const abBad = []
      if (!actbar || actbar.n < 4) abBad.push(`操作条按钮不足 4 个：${actbar?.n}`)
      if (actbar && actbar.sw > actbar.cw + 1) abBad.push(`操作条内容溢出：scrollWidth=${actbar.sw} > clientWidth=${actbar.cw}`)
      if (actbar && actbar.overlap) abBad.push('操作条按钮互相重叠')
      console.log(abBad.length ? abBad.map((b) => '  FAIL ' + b).join('\n') : '  OK 多选操作条四按钮不溢出不重叠（D6）')
      await clickByText(cdp, '.list-btn', '完成')
      await sleep(300)
    } else {
      console.log('  FAIL 找不到「选择」按钮，无法验多选操作条')
    }

    // ── 专项八：宽表格横向滚动（D9：条目 45）──────────────────────────
    //
    // 表格自身是滚动容器（display:block + overflow-x:auto + max-width:100%），
    // 外层 overflow:hidden 不能再把右边几列裁掉。判据：
    //   ① 机制在（display:block + overflow-x:auto）；
    //   ② 窄屏下内容确实比容器宽（否则没什么可滚）；
    //   ③ 滚到最右后最后一列的右缘在可视区内（"能滚到"）；
    //   ④ 整页不出横向滚动条（表格不把页面撑宽）。
    console.log('\n===== 专项八：宽表格横向滚动（D9）=====')
    await cdp.setViewport(1600)
    if (!(await clickByText(cdp, '.card-title', '宽表格验收'))) {
      console.log('  FAIL 找不到「宽表格验收」笔记卡片')
    }
    await sleep(1000)
    for (let i = 0; i < 20; i += 1) {
      if (await cdp.evalJs("!!(document.querySelector('.titlebar') && document.querySelector('.cm-host, .np-body'))")) break
      await sleep(300)
    }
    if (!(await clickByLabel(cdp, '预览'))) {
      console.log('  FAIL 找不到「预览」模式按钮')
    }
    await sleep(900)
    const TABLE_FN = `(function(){
      var t = document.querySelector('.markdown-body table');
      if (!t) return null;
      var cs = getComputedStyle(t);
      var r = t.getBoundingClientRect();
      var cells = Array.from(t.querySelectorAll('th,td'));
      var last = cells[cells.length-1];
      var lr = last ? last.getBoundingClientRect() : null;
      return {
        display: cs.display, overflowX: cs.overflowX,
        sw: t.scrollWidth, cw: t.clientWidth,
        w: Math.round(r.width), right: Math.round(r.right),
        cols: t.querySelectorAll('th').length,
        lastCell: last ? last.textContent.trim() : '',
        lastRight: lr ? Math.round(lr.right) : null,
        page: document.documentElement.scrollWidth,
        inner: window.innerWidth
      };
    })()`
    for (const w of [1600, 390]) {
      await cdp.setViewport(w)
      await sleep(400)
      const m = await cdp.evalJs(TABLE_FN)
      if (!m) {
        console.log(`  w=${String(w).padStart(5)} FAIL 预览里没有表格（宽表格笔记没打开或没进预览态）`)
        continue
      }
      // 滚到最右，量最后一列是否可达。
      const reach = await cdp.evalJs(
        `(function(){
           var t = document.querySelector('.markdown-body table');
           if (!t) return null;
           t.scrollLeft = t.scrollWidth;
           var cells = Array.from(t.querySelectorAll('th,td'));
           var last = cells[cells.length-1].getBoundingClientRect();
           var r = t.getBoundingClientRect();
           return {lastRight: Math.round(last.right), boxRight: Math.round(r.right), scrollLeft: Math.round(t.scrollLeft)};
         })()`,
      )
      const wBad = []
      if (m.display !== 'block') wBad.push(`表格display应为block（自带滚动），实为 ${m.display}`)
      if (m.overflowX !== 'auto' && m.overflowX !== 'scroll') wBad.push(`表格overflow-x应为auto，实为 ${m.overflowX}`)
      if (m.cols < 6) wBad.push(`表格列数应 ≥6（D9），实为 ${m.cols}`)
      if (m.page > m.inner + 1) wBad.push(`整页被表格撑出横向滚动：scrollWidth=${m.page} > innerWidth=${m.inner}`)
      if (m.sw > m.cw + 1) {
        // 内容更宽 → 必须能滚到最后一列
        if (!reach || reach.lastRight > reach.boxRight + 1) {
          wBad.push(`滚到最右后最后一列仍不可达：lastRight=${reach?.lastRight} > boxRight=${reach?.boxRight}`)
        }
      }
      console.log(
        `  w=${String(w).padStart(5)} 列数=${m.cols} 容器=${m.cw} 内容=${m.sw} 末列「${m.lastCell}」可达=${reach?.lastRight}≤${reach?.boxRight} → ${wBad.length ? 'FAIL ' + wBad.join('；') : 'OK'}`,
      )
    }
  } finally {
    cdp.close()
  }
}

main().catch((e) => {
  console.error('probe 失败: ' + (e?.stack ?? e))
  process.exit(1)
})
