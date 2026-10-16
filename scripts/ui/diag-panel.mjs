// 一次性诊断：窄屏下面板为什么没走底部抽屉。
// 查 matchMedia 两种语法、面板元素的 data-v 属性、以及样式表里命中的规则。
import { arg, launch, sleep } from './cdp.mjs'

const URL_ = arg('url', 'http://127.0.0.1:18080')
const COOKIE = arg('cookie', '')
const NOTE = arg('note', '')

const cdp = await launch({ url: NOTE ? URL_ + '/note/' + NOTE : URL_, cookie: COOKIE, width: 1600 })
try {
  await sleep(1200)
  await cdp.setViewport(390)
  await sleep(600)
  const mq = await cdp.evalJs(`(function(){
    return JSON.stringify({
      rangeSyntax: matchMedia('(width<=840px)').matches,
      legacySyntax: matchMedia('(max-width: 840px)').matches,
      w1080: matchMedia('(width<=1080px)').matches,
      innerWidth: window.innerWidth,
      docWidth: document.documentElement.clientWidth
    });
  })()`)
  console.log('matchMedia @390: ' + mq)

  // 打开属性面板
  const clicked = await cdp.evalJs(`(function(){
    var els = Array.from(document.querySelectorAll('button'));
    var hit = els.find(function(b){ return (b.getAttribute('aria-label')||'') === '属性面板'; });
    if (!hit) return false;
    hit.click();
    return true;
  })()`)
  console.log('clicked 属性面板: ' + clicked)
  await sleep(600)

  const info = await cdp.evalJs(`(function(){
    var p = document.querySelector('.panel');
    if (!p) return 'NO PANEL';
    var cs = getComputedStyle(p);
    // 找出所有命中的 .panel 规则（按样式表倒序查）
    var hits = [];
    var sheets = Array.from(document.styleSheets);
    for (var i = 0; i < sheets.length; i++) {
      var rules;
      try { rules = sheets[i].cssRules; } catch (e) { continue; }
      for (var j = 0; j < rules.length; j++) {
        var r = rules[j];
        if (r.type === CSSRule.MEDIA_RULE) {
          var inner = Array.from(r.cssRules);
          for (var k = 0; k < inner.length; k++) {
            if (inner[k].selectorText && inner[k].selectorText.indexOf('.panel') >= 0) {
              hits.push({ kind: 'media', cond: r.conditionText, sel: inner[k].selectorText, pos: inner[k].style.position, maxH: inner[k].style.maxHeight });
            }
          }
        } else if (r.selectorText && r.selectorText.indexOf('.panel') >= 0 && r.selectorText.indexOf('-close') < 0) {
          hits.push({ kind: 'plain', sel: r.selectorText, pos: r.style.position });
        }
      }
    }
    return JSON.stringify({
      attrs: Array.from(p.attributes).map(function(a){ return a.name + '=' + a.value; }),
      computedPos: cs.position, computedMaxH: cs.maxHeight,
      rect: (function(){ var r = p.getBoundingClientRect(); return { x: Math.round(r.x), w: Math.round(r.width), bottom: Math.round(r.bottom) }; })(),
      hits: hits
    }, null, 1);
  })()`)
  console.log('panel info: ' + info)
} finally {
  cdp.close()
}
