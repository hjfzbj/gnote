// 一次性诊断：把某个容器里的子元素逐个列出来（盒模型 + 类名 + 标签）。
// 用于"容器里多了个说不清的东西"这类问题 —— 比猜快得多。
//
// 用法：node scripts/ui/dump.mjs --sel=.shell-side --cookie=<token>
import { arg, launch, sleep } from './cdp.mjs'

const SEL = arg('sel', '.shell-side')
const URL_ = arg('url', 'http://127.0.0.1:18080')
const COOKIE = arg('cookie', '')

const cdp = await launch({ url: URL_, cookie: COOKIE, width: 1600 })
try {
  const out = await cdp.evalJs(
    `(function () {
       var host = document.querySelector(${JSON.stringify(SEL)});
       if (!host) return 'NO HOST';
       var kids = Array.from(host.children).map(function (c) {
         var r = c.getBoundingClientRect();
         var cs = getComputedStyle(c);
         return {
           tag: c.tagName.toLowerCase(),
           cls: String(c.className),
           x: Math.round(r.x), w: Math.round(r.width),
           display: cs.display, position: cs.position, flex: cs.flex,
           vis: cs.visibility, hidden: c.hidden,
           html: c.outerHTML.slice(0, 160)
         };
       });
       return JSON.stringify({ host: { w: Math.round(host.getBoundingClientRect().width) }, kids: kids }, null, 1);
     })()`,
  )
  console.log(out)
} finally {
  cdp.close()
}
