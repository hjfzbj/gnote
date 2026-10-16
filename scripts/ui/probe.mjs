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
      maxW: cs.maxWidth, display: cs.display,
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
  for (const m of rows) {
    if (m.missing) continue
    if (m.innerOverflow) {
      fails.push(`${m.sel} 内容比盒子宽：scrollWidth=${m.sw} > clientWidth=${m.cw}（${m.overflowX}）`)
    }
    if (m.sel.startsWith('.shell-') && m.right > page.innerWidth + 1) {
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

/** 点一个按钮（按 title 或 aria-label 匹配），返回是否点中。 */
async function clickByLabel(cdp, label) {
  return cdp.evalJs(
    `(function () {
       var els = Array.from(document.querySelectorAll('button'));
       var hit = els.find(function (b) {
         return (b.getAttribute('aria-label') || '') === ${JSON.stringify(label)}
             || (b.getAttribute('title') || '') === ${JSON.stringify(label)};
       });
       if (!hit) return false;
       hit.click();
       return true;
     })()`,
  )
}

async function main() {
  const cdp = await launch({ url: URL_, cookie: COOKIE, width: 1600, height: 900 })
  try {
    await flowEditor({ evalJs: cdp.evalJs, sleep })

    for (const w of WIDTHS) {
      await cdp.setViewport(w)
      await measure(cdp, `第${WIDTHS.indexOf(w) + 1}档 w=${w}`)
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
  } finally {
    cdp.close()
  }
}

main().catch((e) => {
  console.error('probe 失败: ' + (e?.stack ?? e))
  process.exit(1)
})
