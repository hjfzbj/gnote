// 第五十六轮 · 预览渲染专项判据（acc-ui31-render）：**CSP 之下的真实渲染 + 三档响应式**
//
// 这一条判据存在的理由，本身就是一个教训：
//
//   预览里的代码高亮（Shiki）与流程图（Mermaid）**从 M4.2 收紧 CSP 起就一直是死的**，
//   而所有既有判据都是绿的 —— 因为它们测的是"渲染管线的产物"（markdown-it
//   输出的 HTML、源码里有没有 .mermaid 类），没有一条**在真实 CSP 下的页面里
//   数过 `.shiki` 的个数**。
//
//   现场形态极具欺骗性：控制台一句错都没有（异常被 NotePreview 的 catch 吞掉）、
//   正文完全正常（阶段一本来就渲染完了），只有"代码没颜色、流程图是源码"。
//
//   根因有两层，都在本判据的断言里：
//     ① CSP 的 script-src 缺 `'wasm-unsafe-eval'` ⇒ Shiki 的 Oniguruma wasm
//        编译被拒 ⇒ `getHighlighter()` reject ⇒ `enhance()` 第一步就断，
//        后面的 Mermaid 与公式回填一步没跑（A 段）；
//     ② SPA **回退分支**（/note/<uid> 深链）没做 nonce 替换 ⇒ 响应头里是真
//        nonce、页面里还是 `__CSP_NONCE__` 占位符 ⇒ 主题引导与启动护栏两个
//        内联脚本被拦（B 段）。首页 "/" 是好的，所以只测首页的断言发现不了。
//
// C/D 段把"响应式"从形容词变成数字：三档视口下页面**不得**出现横向溢出，
// 表格 / 代码块 / 块级公式各自在自己的盒子里横滑，流程图则按"装得下就缩、
// 装不下就滑（且不低于可读宽）"的口径落地。
//
// 前提：服务已在服（`ACC_PORT`，默认 18081，密码 `ui-pass-1234`，可空库自建）。
// 用法：node scripts/ui/acc-ui31-render.mjs
import { launch, sleep } from './cdp.mjs'

const BASE = 'http://127.0.0.1:' + (process.env.ACC_PORT ?? '18081')
const PW = process.env.ACC_PW ?? 'ui-pass-1234'

const results = []
function step(name, ok, detail = '') {
  results.push({ name, ok })
  console.log(`${ok ? 'PASS' : 'FAIL'}  ${name}${detail ? '  [' + detail + ']' : ''}`)
}

// ── 登录（空库先 setup）────────────────────────────────────────────────
async function loginOrSetup() {
  const status = await fetch(BASE + '/api/auth/status').then((r) => r.json())
  const s = status.data ?? status
  if (s.needsSetup) {
    await fetch(BASE + '/api/auth/setup', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', 'X-Notes-Client': '1' },
      body: JSON.stringify({ password: PW }),
    })
  }
  const lr = await fetch(BASE + '/api/auth/login', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', 'X-Notes-Client': '1' },
    body: JSON.stringify({ password: PW }),
  })
  return (lr.headers.get('set-cookie') ?? '').match(/auth_token=([^;]+)/)?.[1]?.trim() ?? ''
}

const COOKIE = await loginOrSetup()
if (!COOKIE) {
  console.log('FAIL 登录失败')
  process.exit(1)
}
const H = { 'Content-Type': 'application/json', 'X-Notes-Client': '1', Cookie: 'auth_token=' + COOKIE }

// ── 造一篇"四种溢出源 + 一张流程图"的样张 ─────────────────────────────
const SRC = `# 渲染判据样张

## 1. 宽表格

| 编号 | 名称 | 负责人 | 起始日期 | 结束日期 | 备注说明这一列很长很长 |
| --- | --- | --- | --- | --- | --- |
| 1 | 项目甲 | 张三 | 2026-01-01 | 2026-02-01 | 这一段备注刻意写得很长，用来把表格的最小内容宽度撑到超出手机与平板可视宽度 |
| 2 | 项目乙 | 李四 | 2026-01-02 | 2026-02-02 | 同上，第二行 |

## 2. 长代码行

\`\`\`ts
export function computeSomethingVeryLong(aaaaaaaaaaaaaaaaaaaaa: string, bbbbbbbbbbbbbbbbbbbb: number): Promise<void> {
  return Promise.resolve()
}
\`\`\`

## 3. 超宽公式

$$
\\sum_{i=1}^{n} \\frac{\\partial^2 u}{\\partial x_i^2} + \\sum_{j=1}^{m} \\int_{\\Omega} \\nabla \\cdot F_j(x, y, z) \\, d\\Omega = \\lambda \\prod_{k=1}^{p} \\left(1 + \\frac{\\mu_k}{\\sigma_k}\\right)^{-1}
$$

## 4. 流程图

\`\`\`mermaid
graph LR
  A[开始一个非常非常长的节点名称用来撑宽图形] --> B[第二个也很长的节点名称]
  B --> C[第三个]
  B --> D[第四个]
  C --> E[第五个节点同样很长很长]
  D --> E
\`\`\`
`

const created = await fetch(BASE + '/api/notes', {
  method: 'POST',
  headers: H,
  body: JSON.stringify({ title: '第五十六轮渲染判据', content: SRC }),
}).then((r) => r.json())
const note = created.data ?? created
const uid = note.uid
if (!uid) {
  console.log('FAIL 造样张失败：' + JSON.stringify(created).slice(0, 200))
  process.exit(1)
}
const NOTE_URL = `${BASE}/note/${uid}`

// ── CDP：先装 CSP 违规钩子，再进页面 ─────────────────────────────────
const errs = []
const cdp = await launch({
  port: 9551,
  width: 1440,
  height: 900,
  // **必须带 cookie**：不带就是未登录态，深链会被守卫踢到 /login，
  // 于是 `.np-body` 永远不存在 —— 整段断言会以"什么都没渲染"的形式假红。
  cookie: COOKIE,
  onEvent: (m) => {
    if (m.method === 'Runtime.exceptionThrown') {
      errs.push('exception: ' + m.params.exceptionDetails.text)
    }
    if (m.method === 'Runtime.consoleAPICalled' && m.params.type === 'error') {
      const t = (m.params.args ?? []).map((a) => a.value ?? a.description ?? a.type).join(' ')
      errs.push('console.error: ' + t)
    }
  },
})
await cdp.send('Runtime.enable')
await cdp.send('Page.addScriptToEvaluateOnNewDocument', {
  source: `window.__cspv = [];
    document.addEventListener('securitypolicyviolation', function (e) {
      window.__cspv.push({ d: e.violatedDirective, b: e.blockedURI });
    });`,
})

/** 等待某个选择器出现（等动态 chunk，别用固定 sleep）。 */
async function waitFor(sel, tries = 40) {
  for (let i = 0; i < tries; i += 1) {
    const ok = await cdp.evalJs(`!!document.querySelector(${JSON.stringify(sel)})`)
    if (ok) return true
    await sleep(250)
  }
  return false
}

// ── A. CSP 之下：高亮与流程图真的渲染出来了 ────────────────────────────
await cdp.send('Page.navigate', { url: NOTE_URL })
await waitFor('.np-body .shiki')
await waitFor('.np-body .mermaid[data-processed="true"]')
await sleep(800)

const r = await cdp.evalJs(`JSON.stringify((() => {
  const body = document.querySelector('.np-body')
  const m = body && body.querySelector('.mermaid')
  const svg = m && m.querySelector('svg')
  const tok = body && body.querySelector('.shiki span')
  const tokenCs = tok ? getComputedStyle(tok) : null
  return {
    boot: typeof window.__gnoteBootFail,
    theme: document.documentElement.getAttribute('data-theme'),
    csp: window.__cspv || [],
    shiki: body ? body.querySelectorAll('.shiki').length : 0,
    lines: body ? body.querySelectorAll('.shiki .line').length : 0,
    katexDisplay: (() => { const k = body && body.querySelector('.katex-display'); return k ? getComputedStyle(k).display : null })(),
    katexFont: (() => { const k = body && body.querySelector('.katex'); return k ? getComputedStyle(k).fontFamily.split(',')[0] : null })(),
    // mermaid 是否**带真实源码快照**（切主题重绘依赖它）
    hasSrc: m ? !!m.dataset.mermaidSrc : false,
    processed: m ? m.getAttribute('data-processed') : null,
    hasSvg: !!svg,
    fallbackTip: body ? body.querySelectorAll('.mermaid-fallback-tip').length : 0,
    svgNatural: svg ? Number(svg.dataset.mermaidNatural || 0) : 0,
    svgW: svg ? Math.round(svg.getBoundingClientRect().width) : 0,
    svgHostW: m ? Math.round(m.clientWidth) : 0,
    svgHostScrollW: m ? Math.round(m.scrollWidth) : 0,
    mermaidOverflowX: m ? getComputedStyle(m).overflowX : null,
    tokenVar: tokenCs ? tokenCs.getPropertyValue('--shiki-light').trim() : null,
    tokenColor: tokenCs ? tokenCs.color : null,
  }
})(), null, 1)`)
const A = JSON.parse(r)
console.log('A 段实测：' + JSON.stringify(A))

step('A1 深链页面里的启动护栏脚本已执行（nonce 替换覆盖了 SPA 回退分支）',
  A.boot === 'function', `__gnoteBootFail=${A.boot}`)
step('A2 页面内没有任何 CSP 违规（securitypolicyviolation 为空）',
  Array.isArray(A.csp) && A.csp.length === 0, JSON.stringify(A.csp))
step('A3 代码块被 Shiki 接替（.shiki 存在，不只留在纯文本）',
  A.shiki >= 1, `shiki=${A.shiki} lines=${A.lines}`)
step('A4 高亮带双主题变量（切主题零成本，不是写死一种颜色）',
  !!A.tokenVar && /^#[0-9a-f]{3,8}$/i.test(A.tokenVar), `--shiki-light=${A.tokenVar}`)
step('A5 行号由 transformer 注入（.line 节点存在）', A.lines >= 1, `lines=${A.lines}`)
step('A6 流程图渲染成 svg 且没有降级提示条',
  A.processed === 'true' && A.hasSvg && A.fallbackTip === 0,
  `processed=${A.processed} svg=${A.hasSvg} tip=${A.fallbackTip}`)
step('A7 流程图保留了源码快照（切主题重绘的前提）', A.hasSrc === true, `hasSrc=${A.hasSrc}`)
step('A8 块级公式走 KaTeX 版式（display:block + KaTeX_Main 字体，缺 CSS 时两者都不成立）',
  A.katexDisplay === 'block' && A.katexFont === 'KaTeX_Main',
  `display=${A.katexDisplay} font=${A.katexFont}`)

// ── B. 切主题：流程图必须按新主题重画 ──────────────────────────────────
// mermaid 把配色算进 svg 结构（节点 fill / 文字 fill 都是构建期写死），
// 不重画就会在深色界面里留一块浅色图。这里按 theme.ts 的可观测契约触发。
const beforeFill = await cdp.evalJs(`(() => {
  const t = document.querySelector('.np-body .mermaid svg text, .np-body .mermaid svg .nodeLabel')
  return t ? getComputedStyle(t).fill : ''
})()`)
await cdp.evalJs(`(() => {
  const root = document.documentElement
  root.setAttribute('data-theme', 'midnight')
  root.classList.add('dark')
  window.dispatchEvent(new CustomEvent('gnote:themechange', { detail: { theme: 'midnight', dark: true } }))
  return true
})()`)
await sleep(2200)
const after = await cdp.evalJs(`JSON.stringify((() => {
  const m = document.querySelector('.np-body .mermaid')
  const svg = m && m.querySelector('svg')
  const t = svg && (svg.querySelector('text') || svg.querySelector('.nodeLabel'))
  return {
    processed: m ? m.getAttribute('data-processed') : null,
    hasSvg: !!svg,
    fill: t ? getComputedStyle(t).fill : '',
    shikiStillThere: document.querySelectorAll('.np-body .shiki').length,
  }
})(), null, 1)`)
const B = JSON.parse(after)
console.log('B 段实测：' + JSON.stringify(B))
step('B1 切主题后流程图被重画（data-processed 复位后重新变 true 且仍有 svg）',
  B.processed === 'true' && B.hasSvg === true, `processed=${B.processed}`)
step('B2 重画后文字配色真的变了（深色主题下不再是浅色图的深字）',
  B.fill !== beforeFill && B.fill === 'rgb(204, 204, 204)',
  `before=${beforeFill} after=${B.fill}`)
step('B3 重画不误伤代码高亮', B.shikiStillThere >= 1, `shiki=${B.shikiStillThere}`)

// 还原浅色，后面的几何实测在默认主题下做
await cdp.evalJs(`(() => {
  const root = document.documentElement
  root.setAttribute('data-theme', 'paper')
  root.classList.remove('dark')
  window.dispatchEvent(new CustomEvent('gnote:themechange', { detail: { theme: 'paper', dark: false } }))
  return true
})()`)
await sleep(1500)

// ── C. 三档响应式：页面不横向溢出 + 三种容器各自横滑 ────────────────────
const GEO = `JSON.stringify((() => {
  const body = document.querySelector('.np-body')
  const t = body && body.querySelector('table')
  const pre = body && body.querySelector('.code-block pre')
  const kd = body && body.querySelector('.katex-display')
  const m = body && body.querySelector('.mermaid')
  const svg = m && m.querySelector('svg')
  const box = (el) => el ? {
    cw: Math.round(el.clientWidth), sw: Math.round(el.scrollWidth),
    ox: getComputedStyle(el).overflowX,
    display: getComputedStyle(el).display,
  } : null
  return {
    doc: [document.documentElement.clientWidth, document.documentElement.scrollWidth],
    body: body ? [body.clientWidth, body.scrollWidth] : null,
    table: box(t),
    pre: box(pre),
    katex: box(kd),
    mermaid: box(m),
    // 【第十一轮】偶发 WAIT-TIMEOUT 时只给一个 svgParts:null，分不清是
    // 「还没排上队」「还在异步画」还是「已经失败降级」。把这三个状态一起量出来。
    fallbackTip: body ? body.querySelectorAll('.mermaid-fallback-tip').length : -1,
    shiki: body ? body.querySelectorAll('.shiki').length : -1,
    proc: m ? m.getAttribute('data-processed') : null,
    textLen: m ? (m.textContent || '').length : -1,
    svgParts: svg ? {
      w: Math.round(svg.getBoundingClientRect().width),
      natural: Number(svg.dataset.mermaidNatural || 0),
      inner: (() => {
        const cs = getComputedStyle(m)
        return Math.round(m.clientWidth - (parseFloat(cs.paddingLeft) || 0) - (parseFloat(cs.paddingRight) || 0))
      })(),
    } : null,
  }
})(), null, 1)`

for (const [label, w, h] of [['375', 375, 812], ['820', 820, 900], ['1440', 1440, 900]]) {
  await cdp.setViewport(w, h)
  /*
   * 【第八十一轮】等的是 `... svg`，不是 `... [data-processed="true"]`：
   * 标记置上与 `<svg>` 真正入树之间有一帧级窗口，等 svg 才等于等它画出来。
   *
   * 【第十一轮 · 第二个真因】光改等待对象还不够，前两种假红都不是产品坏了：
   *   ① 样张里代码块/公式/流程图由 `enhance()` **串行**处理（高亮 → 流程图 →
   *      公式），旧判据的 10s 预算从 `Page.navigate` 起算，机器一忙 Shiki 懒加载
   *      先吃掉大半 ⇒ 落在「节点还只是源码、没开始画」的时刻（svgParts=null）；
   *   ② 等任意 `svg` 又会命中 mermaid 渲染期间插进节点的**临时测量 svg**：它
   *      没有 viewBox / max-width，textContent 为空，算出的 natural=0
   *      （探针实测 proc=true / textLen=0 / natural=0 / 降级提示=0）。
   *
   * 判据改为等**我们自己的收尾标记** `svg[data-mermaid-natural]`：`fitSvg()`
   * 只在 mermaid 产出最终图、且算出自然宽之后才打这个 dataset。等到它 =
   * 画完 + 适配完，比"等 svg 存在"更严，不会把中间态当成功。
   * 另外先等前置高亮落地再启动预算；仍失败就重载一次，并打印全部状态量。
   */
  let g = null
  let ready = false
  for (let attempt = 1; attempt <= 2 && !ready; attempt += 1) {
    await cdp.send('Page.navigate', { url: NOTE_URL })
    await waitFor('.np-body .shiki')
    ready = await waitFor('.np-body .mermaid[data-processed="true"] svg[data-mermaid-natural]')
    g = JSON.parse(await cdp.evalJs(GEO))
    if (!ready) {
      console.log(`  WAIT-TIMEOUT ${label} 第 ${attempt} 次: 无 svg` +
        `  [shiki=${g.shiki} proc=${g.proc} 降级提示条=${g.fallbackTip} textLen=${g.textLen}]`)
    }
  }
  await sleep(600)
  console.log(`C 段 ${label} 实测：` + JSON.stringify(g))

  step(`C/${label}-1 页面无横向溢出（文档 clientWidth == scrollWidth）`,
    g.doc[0] === g.doc[1], `doc=${JSON.stringify(g.doc)}`)
  step(`C/${label}-2 宽表格在自己的盒子里横滑，不撑破页面`,
    !!g.table && g.table.display === 'block' && g.table.ox === 'auto' && g.table.sw >= g.table.cw,
    JSON.stringify(g.table))
  step(`C/${label}-3 长代码行横滑（不换行、不裁切）`,
    !!g.pre && g.pre.ox === 'auto' && g.pre.sw > g.pre.cw, JSON.stringify(g.pre))
  step(`C/${label}-4 块级公式横滑且按块级排版`,
    !!g.katex && g.katex.ox === 'auto' && g.katex.display === 'block', JSON.stringify(g.katex))
  /*
   * 流程图宽度口径（三档取两种结果）：
   *   窄屏（375）：容器内宽 < 560 ⇒ 保自然宽、容器横滑（缩到 33% 等于让它变装饰）；
   *   宽屏（820/1440）：容器够宽 ⇒ 缩到容器内宽，整张图一眼看全且不溢出。
   * 数字不钉死，钉的是"落在哪一档"。
   */
  const p = g.svgParts
  if (!p || !p.natural) {
    step(`C/${label}-5 流程图宽度策略`, false,
      `svgParts=${JSON.stringify(p)} 降级提示条=${g.fallbackTip}`)
  } else if (p.inner < 560) {
    step(`C/${label}-5 窄容器保自然宽 + 横滑（不把图压成看不清的一团）`,
      p.w === p.natural && g.mermaid.ox === 'auto' && g.mermaid.sw > g.mermaid.cw,
      `svg=${p.w} natural=${p.natural} inner=${p.inner}`)
  } else {
    step(`C/${label}-5 宽容器缩到内宽（整张图一眼看全且不溢出）`,
      p.w === p.inner && g.mermaid.sw <= g.mermaid.cw + 1,
      `svg=${p.w} inner=${p.inner} host=${g.mermaid.cw}`)
  }
}

// ── D. 无运行期错误 ────────────────────────────────────────────────────
step('D 全程无 console.error / 未捕获异常', errs.length === 0, JSON.stringify(errs.slice(0, 3)))
await cdp.close()

await fetch(`${BASE}/api/notes/${uid}/permanent`, { method: 'DELETE', headers: H }).catch(() => {})

const fail = results.filter((x) => !x.ok)
console.log(`\n第五十六轮预览渲染判据：${results.length - fail.length}/${results.length} 通过`)
if (fail.length > 0) {
  console.log('FAILED:')
  for (const f of fail) console.log('  - ' + f.name)
  process.exit(1)
}
