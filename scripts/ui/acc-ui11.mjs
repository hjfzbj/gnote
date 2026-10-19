// 第十一轮验收：大纲**实时高亮**（编辑态 + 预览态）必须真的跟着正文滚动走。
// 第十六轮扩：**分屏（双栏）模式** + warm-up 的 scrollHeight 恒定 / 一次到底。
//
// 判据（几何实测，不靠源码字符串）：
//   1. 预览态：滚动正文 → `.ip-ol.is-active` 的下标**单调不减**，且从 0 走到末尾附近；
//   2. 编辑态：同上；
//   3. 分屏态：同上（高亮跟随**编辑栏**滚动，故滚 `.cm-scroller`）；
//   4. 编辑侧（edit/split）：静置时 scrollHeight 恒定；滚轮连续滚动能到底
//      （治"滚动条颤抖 / 滚不到底"三因：CM6 懒测量 + baseTheme 迟到 +
//      block-gap 垫片滞后导致内容瞬时塌陷被浏览器钳制，见 NoteEditorView 的
//      warm-up、`.cm-scroller` 钉定与 pinContentHeight 注释。程序化一步到底
//      会被 CM6 粘底机制在视口切换中间态 clamp，属库级限制，判据层 SKIP）；
//   5. 高亮样式：只要前景色（激活 `--c-accent`、空闲 `--c-outline`，对比度
//      ≥ 4.5:1），无位移 / 背景 / inset 阴影 / 圆角 / 字重变化；
//   6. 全程无 console.error。
//
// 为什么必须实跑：`view.scrollDOM` / `.body` 这类"以为的滚动容器"与真正的滚动
// 容器不一致时，源码级判据全绿而功能完全失效（第十一轮实测正是如此）。
//
// 用法：node scripts/ui/acc-ui11.mjs --url=http://127.0.0.1:18080 --pw=ui-pass-1234

import { launch, sleep } from './cdp.mjs'

const arg = (k, d) => {
  const hit = process.argv.find((a) => a.startsWith(`--${k}=`))
  return hit ? hit.slice(k.length + 3) : d
}
const BASE = arg('url', 'http://127.0.0.1:18080')
const PW = arg('pw', 'ui-pass-1234')
const WIDTH = Number(arg('width', '1280'))
const HEIGHT = Number(arg('height', '900'))
const PORT = Number(arg('port', '9333'))

const results = []
function step(name, ok, detail = '') {
  results.push({ name, ok })
  console.log(`${ok ? 'PASS' : 'FAIL'}  ${name}${detail ? '  [' + detail + ']' : ''}`)
}

// ── 登录 ──────────────────────────────────────────────────────────────
const lr = await fetch(BASE + '/api/auth/login', {
  method: 'POST',
  headers: { 'Content-Type': 'application/json', 'X-Notes-Client': '1' },
  body: JSON.stringify({ password: PW }),
})
const setCookie = lr.headers.get('set-cookie') ?? ''
const COOKIE = (setCookie.match(/auth_token=([^;]+)/) ?? [])[1] ?? ''
if (!COOKIE) {
  console.log('FAIL  登录失败，拿不到 auth_token')
  process.exit(1)
}
const H = {
  'Content-Type': 'application/json',
  'X-Notes-Client': '1',
  Cookie: 'auth_token=' + COOKIE,
}

// ── 造一篇长文：8 个标题 + 每个下面 20 行填充 ─────────────────────────
const HEADS = ['第一章 引子', '第二章 背景', '第三章 方法', '第四章 实验', '第五章 结果', '第六章 讨论', '第七章 相关工作', '第八章 结论']
let content = ''
for (const h of HEADS) {
  content += `# ${h}\n\n`
  for (let i = 1; i <= 20; i += 1) content += `这是 ${h} 的第 ${i} 行正文，用于把章节之间拉开距离。\n`
  content += '\n'
}
const created = await fetch(BASE + '/api/notes', {
  method: 'POST',
  headers: H,
  body: JSON.stringify({ title: '[UI11] 大纲实时高亮', content }),
}).then((r) => r.json())
const uid = created?.data?.uid ?? created?.uid
console.log(`  造笔记 uid=${uid}`)

const cdp = await launch({ url: BASE, cookie: COOKIE, port: PORT })
await cdp.setViewport(WIDTH, HEIGHT)

async function openNote(mode) {
  const url = mode === 'edit' ? `${BASE}/note/${uid}?mode=edit` : `${BASE}/note/${uid}`
  await cdp.send('Page.navigate', { url })
  await cdp.evalJs(`window.__errs = []; const __oe = console.error; console.error = function(){ window.__errs.push(Array.prototype.slice.call(arguments).map(String).join(' ')); __oe.apply(console, arguments) }`)
  for (let i = 0; i < 60; i += 1) {
    if (await cdp.evalJs('!!document.querySelector(".np-body, .cm-host")')) break
    await sleep(250)
  }
  await sleep(700)
  /*
   * 分屏：`?mode=split` URL 参数**不生效**（第十一轮实测），必须点工具栏的
   * "分屏"按钮（`aria-label="分屏"` → `setMode('split')`）。
   * setMode 会重建编辑器（NoteEditorView 113 行注释），故等 `.split` 与其
   * 中的 `.cm-scroller` 都出现再继续，否则后续量到的是旧实例。
   */
  if (mode === 'split') {
    await cdp.evalJs(`(function(){
      var b = Array.from(document.querySelectorAll('button')).filter(function(x){ return x.getAttribute('aria-label') === '分屏' })[0];
      if (b) b.click();
    })()`)
    for (let i = 0; i < 40; i += 1) {
      if (await cdp.evalJs('!!document.querySelector(".split .cm-scroller")')) break
      await sleep(200)
    }
    await sleep(600)
  }
  /*
   * 打开信息面板 —— **必须点完再确认**。
   *
   * `panel` 的初值来自 localStorage（4.4.2.5 持久化），上一次跑留下的 'info'
   * 会让这一次点击变成"收起"。故点一次后若 `.panel` 不在，再点一次。
   */
  await cdp.evalJs(`(function(){
    var b = Array.from(document.querySelectorAll('.dock-btn')).filter(function(x){ return /大纲/.test(x.getAttribute('aria-label')||'') })[0];
    if (b) b.click();
  })()`)
  await sleep(600)
  await cdp.evalJs(`(function(){
    if (document.querySelector('.panel')) return;
    var b = Array.from(document.querySelectorAll('.dock-btn')).filter(function(x){ return /大纲/.test(x.getAttribute('aria-label')||'') })[0];
    if (b) b.click();
  })()`)
  await sleep(900)
  const diag = await cdp.evalJs(`(function(){
    return {
      panel: !!document.querySelector('.panel'),
      ip: !!document.querySelector('.ip'),
      items: document.querySelectorAll('.ip-item').length,
      empty: (document.querySelector('.ip-empty')||{}).textContent || null,
      cmLines: document.querySelectorAll('.cm-line').length,
      tab: (document.querySelector('.ip-tab-on')||{}).textContent || null,
    };
  })()`)
  console.log(`  面板诊断（${mode}）：` + JSON.stringify(diag))
}

/** 找出真正会滚的那个容器（scrollHeight 明显大于 clientHeight 且能写 scrollTop）。 */
async function findScroller() {
  return cdp.evalJs(`(function(){
    var sels = ['.np-body', '.body-main', '.cm-scroller', '.body', '.cm-host'];
    var out = [];
    for (var s of sels) {
      var e = document.querySelector(s);
      if (!e) { out.push({sel:s, missing:true}); continue; }
      var before = e.scrollTop;
      e.scrollTop = 120;
      var after = e.scrollTop;
      e.scrollTop = before;
      out.push({ sel: s, ch: e.clientHeight, sh: e.scrollHeight, movable: after !== before || e.scrollHeight - e.clientHeight > 40 });
    }
    return out;
  })()`)
}

async function outlineItems() {
  return cdp.evalJs(`(function(){
    return Array.from(document.querySelectorAll('.ip-ol')).map(function(e, i){
      return { i: i, text: (e.querySelector('.ip-tx')||{}).textContent || '', active: e.classList.contains('is-active') };
    });
  })()`)
}

async function activeIndex() {
  return cdp.evalJs(`(function(){
    var a = document.querySelector('.ip-ol.is-active');
    if (!a) return -1;
    var all = Array.from(document.querySelectorAll('.ip-ol'));
    return all.indexOf(a);
  })()`)
}

/** 按最大滚动量的比例滚，返回 [比例, 高亮下标] 序列。preferred 非空时优先用它。 */
async function sweep(preferred) {
  const info = await cdp.evalJs(`(function(){
    var sels = ${JSON.stringify(preferred ? [preferred, '.np-body', '.body-main', '.cm-scroller', '.body'] : ['.np-body', '.body-main', '.cm-scroller', '.body'])};
    for (var s of sels) {
      var e = document.querySelector(s);
      if (e && e.scrollHeight - e.clientHeight > 40) return { sel: s, max: e.scrollHeight - e.clientHeight };
    }
    return null;
  })()`)
  if (!info) return { sel: null, seq: [] }
  const seq = []
  const fracs = [0, 0.15, 0.3, 0.45, 0.6, 0.75, 0.9, 1]
  /*
   * 每档**设两次**：CM6 对未测量的行块用估算高度，第一次设到"当时的底部"后它会
   * 边测边改 `scrollHeight`，于是人又不在底部了。真实用户是连续滚的（会自然收敛），
   * 脚本必须同样收敛，否则量到的是"距底 150px"这个中间态。
   */
  for (const f of fracs) {
    for (let k = 0; k < 2; k += 1) {
      await cdp.evalJs(`(function(){
        var e = document.querySelector('${info.sel}');
        e.scrollTop = Math.round((e.scrollHeight - e.clientHeight) * ${f});
        e.dispatchEvent(new Event('scroll'));
      })()`)
      await sleep(240)
    }
    seq.push([f, await activeIndex()])
  }
  return { sel: info.sel, seq, max: info.max }
}

for (const mode of ['preview', 'edit', 'split']) {
  /*
   * 分屏的**前提是视口 ≥ 1440px**（NoteEditorView 的 splitAvailable：
   * `SPLIT_MIN_VIEWPORT_PX`）。小于它时点"分屏"按钮会自动降级为单栏 +
   * 常驻降级提示条（4.4.2.3 要求降级必须可见），此时 DOM 里没有 `.split`，
   * 测到的其实是"单栏 + 提示条"—— 那不是分屏。故 < 1440 档 SKIP 整个
   * split 模式（判据纪律：前提不成立时 SKIP + 打印缺的前提），
   * 分屏验收请在 --width=1600 档跑。
   */
  if (mode === 'split' && WIDTH < 1440) {
    console.log(`SKIP  split：视口 ${WIDTH}px < 1440px，分屏结构上不可用（splitAvailable 自动降级为单栏），请在 --width=1600 档验收`)
    continue
  }
  await openNote(mode)
  const items = await outlineItems()
  step(`${mode}：大纲渲染出 8 条标题`, items.length === 8, `items=${items.length}`)
  const scr = await findScroller()
  console.log(`  滚动容器探测（${mode}）：` + JSON.stringify(scr))
  /*
   * 分屏态高亮跟随的是**编辑栏**滚动（`pickOutlineScroller` 在 split 走
   * `view.scrollDOM`），故必须滚 `.cm-scroller`；滚预览栏量到的是另一条
   * 链路（分屏同步滚动），不是大纲高亮。
   */
  const { sel, seq, max } = await sweep(mode === 'split' ? '.cm-scroller' : null)
  console.log(`  滚动序列（${mode}，容器 ${sel}）：` + JSON.stringify(seq))

  const idxs = seq.map((s) => s[1])
  const seen = idxs.filter((v) => v >= 0)
  const distinct = new Set(seen).size
  const monotonic = idxs.every((v, i) => i === 0 || v === -1 || idxs[i - 1] === -1 || v >= idxs[i - 1])
  step(`${mode}：滚动时大纲有高亮项`, seen.length >= 6, `seen=${JSON.stringify(idxs)}`)
  step(`${mode}：高亮随滚动推进（≥4 个不同下标）`, distinct >= 4, `distinct=${distinct}`)
  step(`${mode}：高亮下标单调不减`, monotonic, `seq=${JSON.stringify(idxs)}`)
  step(`${mode}：滚到底部时高亮到靠后的章节`, (idxs[idxs.length - 1] ?? -1) >= 5, `last=${idxs[idxs.length - 1]}`)

  /*
   * 【抖动】滚到一半后**静置** 1 秒，反复采样 scrollTop。
   * 用户实测的"滚动条颤抖 / 整屏抖动"就是有东西在没人操作时反复写 scrollTop
   * （或反复改变内容高度）。静置下 scrollTop 必须一动不动。
   */
  await cdp.evalJs(`(function(){
    var e = document.querySelector('${sel}');
    e.scrollTop = Math.round(${max} * 0.5);
  })()`)
  await sleep(400)
  const samples = []
  for (let i = 0; i < 6; i += 1) {
    samples.push(await cdp.evalJs(`document.querySelector('${sel}').scrollTop`))
    await sleep(160)
  }
  const jitter = Math.max(...samples) - Math.min(...samples)
  step(`${mode}：静置 1s 内 scrollTop 无自发抖动`, jitter <= 1, `samples=${JSON.stringify(samples)}`)

  /*
   * 【第十六轮 · warm-up 的核心判据】只对编辑侧（edit / split）断言：
   *   A. 静置时 scrollHeight **恒定** —— 总高不再被修正 ⇒ thumb 不缩放
   *      （"滚动条颤抖"的直接体感）；
   *   B. 滚轮连续滚动能到底 —— 真实用户的主路径（CM6 逐帧小步切换视口，
   *      不触发大跳转的中间态）。
   * 预览态不测：`.markdown-body > *` 的 `content-visibility: auto` +
   * `contain-intrinsic-size: auto 88px` 会让屏幕外块首次进入视口时从占位
   * 高度换成真实高度，这是浏览器行为、且是本批有意为之的性能优化
   * （markdown.css 46-49 行），不属于 CM6 懒测量问题。
   *
   * 【已知库级限制 · SKIP 不判定】程序化一步到底（`scrollTop = scrollHeight`
   * 大跳转、PageDown 连打）会被 CM6 的粘底机制在视口切换中间态 clamp
   * （实测：写入 3430 生效后被拉回 1214；根因是 measure 循环
   * `scroll.scrollTop = scroll.scrollHeight` 读到 DOM 重建的半塌中间态，
   * view/dist 8264-8277）。该贴底值只存在约 6ms，且"CM6 拽离底部"与
   * "用户主动上滚"在 scroll 事件层观测不可区分，强行补偿会误伤用户意图，
   * 故本项目不修、记录于此。用户主路径（滚轮连续滚、Ctrl+End、慢拖 thumb）
   * 实测均能到底。
   */
  if (mode !== 'preview') {
    const shSamples = []
    for (let i = 0; i < 8; i += 1) {
      shSamples.push(
        await cdp.evalJs(`(function(){ var e = document.querySelector('${sel}'); return e ? e.scrollHeight : -1 })()`),
      )
      await sleep(120)
    }
    const shDistinct = new Set(shSamples).size
    step(`${mode}：静置时 scrollHeight 恒定（thumb 不缩放）`, shDistinct === 1, `sh=${JSON.stringify(shSamples)}`)

    // 滚轮连续滚动到底（真实用户主路径）。次数按 max 动态算 + 10 次余量：
    // split 下编辑栏窄、折行多，max 可达 7000+（1600 视口实测 7013），写死
    // 20 次不够；且距底约 10% 时进入 CM6/Chrome 合成振荡（实测 +34/−234/−464
    // 反复，见 NoteEditorView 滚动注释的"已知库级限制"），会吃掉约 6 次有效
    // 滚动，故留余量。坐标取 `.cm-host` 中心：split 下两栏比例由 splitRatio
    // 决定，写死 x 会打空。
    const wheelPt = await cdp.evalJs(`(function(){
      var e = document.querySelector('.cm-host');
      if (!e) return null;
      var r = e.getBoundingClientRect();
      return { x: Math.round(r.left + r.width / 2), y: Math.round(r.top + r.height / 2) };
    })()`)
    await cdp.evalJs(`(function(){ var e = document.querySelector('${sel}'); if (e) e.scrollTop = 0 })()`)
    await sleep(400)
    const maxNow = await cdp.evalJs(`(function(){ var e = document.querySelector('${sel}'); return e ? e.scrollHeight - e.clientHeight : 0 })()`)
    const wheelCount = Math.ceil(maxNow / 240) + 10
    for (let i = 0; i < wheelCount; i += 1) {
      await cdp.send('Input.dispatchMouseEvent', {
        type: 'mouseWheel',
        x: wheelPt?.x ?? WIDTH / 2,
        y: wheelPt?.y ?? HEIGHT / 2,
        deltaX: 0,
        deltaY: 240,
      })
      await sleep(80)
    }
    await sleep(900)
    const wb = await cdp.evalJs(`(function(){ var e = document.querySelector('${sel}'); return e ? { st: e.scrollTop, max: e.scrollHeight - e.clientHeight, sh: e.scrollHeight } : null })()`)
    step(
      `${mode}：滚轮连续滚动能到底（主路径）`,
      !!wb && wb.st >= wb.max - 4,
      `st=${wb?.st} max=${wb?.max} sh=${wb?.sh} wheel=${wheelCount}`,
    )
    // 滚到底后高亮必须落在最后一章（split 下程序化跳转会被 CM6 粘底机制
    // clamp，故这里用滚轮路径验证高亮链路本身能到末尾）。
    const tailIdx = await activeIndex()
    step(`${mode}：滚到底后高亮到最后一章`, tailIdx === 7, `idx=${tailIdx}`)
  }

  /*
   * 【样式】第十七轮用户定稿：**只要前景色**（激活项 `--c-accent`、空闲项
   * `--c-outline`），位移 / 背景色 / inset 阴影全部取消 —— 位移会被误读成
   * 层级（大纲靠缩进表达 H1/H2/H3），背景与阴影都是整行重绘，而高亮是滚动
   * 中的高频事件。
   * 配色判据是**对比度**而不是"某个色值"或 naive 亮度差：`--c-muted` 时代
   * 激活/空闲只有 3.4:1（浅）/ 2.1:1（深），用户实测"几乎区分不出来"；
   * 第十七轮按行业 TOC 口径（Bear / VS Code 大纲 / VitePress：激活 = 全强度
   * 文字色，空闲 = 明显更暗的次级灰）新增 `--c-outline` 令牌，判据升级为
   * WCAG 相对亮度对比度 **≥ 4.5:1**（对称公式，深色主题下激活更亮也成立）。
   */
  const st = await cdp.evalJs(`(function(){
    var act = document.querySelector('.ip-ol.is-active');
    if (!act) return null;
    var others = Array.from(document.querySelectorAll('.ip-ol')).filter(function(x){ return !x.classList.contains('is-active') });
    var c = getComputedStyle(act), o = others.length ? getComputedStyle(others[0]) : null;
    // 零反斜杠解析：模板字符串里 \d \( 会被 JS 当成无效转义而吃掉反斜杠，
    // 曾导致正则变成 /rgba?((d+), (d+), (d+)/ 而 SyntaxError（第十六轮实测）。
    // gamma 校正的 WCAG 相对亮度：旧判据的 0.2126R+0.7152G+0.0722B 是近似式，
    // 暗部被严重高估，#6e6e6e vs #1a1a1a 会算出接近 10:1 的假绿（实际 3.4:1）。
    function relLum(rgb){
      var p = (rgb || '').replace(/[a-z()]/gi, '').split(',');
      if (p.length < 3) return -1;
      function ch(v){ v = (+v) / 255; return v <= 0.03928 ? v / 12.92 : Math.pow((v + 0.055) / 1.055, 2.4) }
      return 0.2126 * ch(p[0]) + 0.7152 * ch(p[1]) + 0.0722 * ch(p[2]);
    }
    var la = relLum(c.color), lo = o ? relLum(o.color) : -1;
    var contrast = -1;
    if (la >= 0 && lo >= 0) {
      var hi = Math.max(la, lo), low = Math.min(la, lo);
      contrast = (hi + 0.05) / (low + 0.05);
    }
    return {
      bg: c.backgroundColor, shadow: c.boxShadow, tf: c.transform,
      radius: c.borderRadius, color: c.color, weight: c.fontWeight,
      otherColor: o ? o.color : null, contrast: contrast
    };
  })()`)
  if (!st) {
    step(`${mode}：取到高亮项用于样式判定`, false, 'is-active 缺失')
  } else {
    step(`${mode}：高亮无背景色`, st.bg === 'rgba(0, 0, 0, 0)' || st.bg === 'transparent', `bg=${st.bg}`)
    step(`${mode}：高亮无 inset 阴影（左边框）`, st.shadow === 'none', `shadow=${st.shadow}`)
    step(`${mode}：高亮无位移（位移会被误读成层级）`, !st.tf || st.tf === 'none', `transform=${st.tf}`)
    step(`${mode}：大纲条目无圆角`, st.radius === '0px', `radius=${st.radius}`)
    step(`${mode}：高亮不改字重（字重会触发重排）`, st.weight === '400' || st.weight === 'normal', `weight=${st.weight}`)
    step(`${mode}：激活项前景色与未激活项不同`, !!st.otherColor && st.color !== st.otherColor, `active=${st.color} other=${st.otherColor}`)
    step(
      `${mode}：激活/空闲前景色对比度 ≥ 4.5:1（行业 TOC 口径）`,
      st.contrast >= 4.5,
      `active=${st.color} other=${st.otherColor} contrast=${st.contrast >= 0 ? st.contrast.toFixed(2) : 'N/A'}`,
    )
  }

  /*
   * 【渲染量】编辑态必须**只渲染可视区**，不能整篇铺开。
   * 此前 CM6 是自动高度（容器永不滚），viewport = 整篇 ⇒ 全文每一行都进了 DOM；
   * 长文下这就是"每敲一个字重排整篇"的根源。
   */
  if (mode !== 'preview') {
    const lines = await cdp.evalJs('document.querySelectorAll(".cm-line").length')
    step(`${mode}：只渲染可视区（渲染行数 < 全文行数 178）`, lines > 0 && lines < 120, `cmLines=${lines}`)
  }
}

const captured = await cdp.evalJs(`(window.__errs || []).slice(0, 5)`)
step('全流程无 console.error', captured.length === 0, JSON.stringify(captured))

// ── 清场 ──────────────────────────────────────────────────────────────
await fetch(`${BASE}/api/notes/${uid}/permanent`, { method: 'DELETE', headers: H }).catch(() => {})
console.log(`  已清理 ${uid}`)

const fails = results.filter((r) => !r.ok)
console.log(`\nVERIFY_UI11 ${results.length - fails.length}/${results.length} 通过（视口 ${WIDTH}）`)
if (fails.length) console.log('FAILED: ' + fails.map((f) => f.name).join(' | '))
await cdp.close?.()
process.exitCode = fails.length ? 1 : 0
