// 第七十轮 · `[[` / `[` 笔记链接补全的**浏览器运行时**验收（acc-ui34）。
//
// 用户连续两轮报同一件事且非常失望：「输入一个 [ 会智能提示，再打一个 [ 变成
// [[ 智能提示就没了」「上个会话提出的，但没有解决」。静态判据（P272）与单测
// （completion-links.test.ts）全绿过但功能坏 —— 本轮起，凡是"界面说成功"的
// 补全行为，验收必须在真实浏览器里敲键看浮层，不能只信源码判据。
//
// 根因（读 @codemirror/autocomplete 源码确认，两层）：
//   ① validFor 命中 ⇒ 不重查 source，拿旧候选按 doc.slice(from,to) 就地模糊
//      过滤；旧 validFor 容得下 `[`，第二个 `[` 让过滤词变成 `[` ⇒ 候选全灭；
//   ② wiki 分支 from 在 `[[` 之前 ⇒ 过滤词自带 `[[`，新候选也留不下。
// 修法：from 落在开括号之后 + 不给 validFor（每次按键重查）+ filter:false。
//
// 判据（全部钉**可见结果**，不钉内部实现）：
//   A1  打 `[`       → 补全浮层出现且有候选
//   A2  再打 `[`     → 浮层**仍在**且有候选（用户报的核心缺陷）
//   A3  继续 `项`    → 候选跟着刷新（服务端检索，部分文字继续提示）
//   A4  Enter 采纳   → 文档里合成 `[[标题]]`（wiki 主语法）
//   B1  单 `[` Enter → 文档里合成 `[标题](/note/<uid>)`（显式指针，与 wiki 共存）
//   C1  `- [ ]` 任务清单逐字输入**不**被劫持（无浮层）
//   C2  `![` 图片 alt **不**触发
//
// 运行（需 18080 已在服且二进制内嵌最新 dist）：
//   node scripts/ui/acc-ui34.mjs [--url=...] [--pw=...]
import { launch, sleep, arg } from './cdp.mjs'

const BASE = arg('url', 'http://127.0.0.1:18080')
const PW = arg('pw', 'ui-pass-1234')

const results = []
function step(name, ok, detail = '') {
  results.push({ name, ok })
  console.log(`${ok ? 'PASS' : 'FAIL'}  ${name}${detail ? '  [' + detail + ']' : ''}`)
}

// ── 登录 + 造数据 ───────────────────────────────────────────────────────
const lr = await fetch(BASE + '/api/auth/login', {
  method: 'POST',
  headers: { 'Content-Type': 'application/json', 'X-Notes-Client': '1' },
  body: JSON.stringify({ password: PW }),
})
const COOKIE = (lr.headers.get('set-cookie') ?? '').match(/auth_token=([^;]+)/)?.[1] ?? ''
if (!COOKIE) {
  console.log('FAIL 登录失败（先 setup / 用 --pw= 指定密码）')
  process.exit(1)
}
const H = { 'Content-Type': 'application/json', 'X-Notes-Client': '1', Cookie: 'auth_token=' + COOKIE }
const api = async (method, path, body) => {
  const r = await fetch(BASE + path, {
    method,
    headers: H,
    body: body ? JSON.stringify(body) : undefined,
  })
  let j = null
  try {
    j = JSON.parse(await r.text())
  } catch {
    /* 非 JSON 忽略 */
  }
  return { status: r.status, json: j }
}
const mk = async (title, content) =>
  (await api('POST', '/api/notes', { title, content })).json?.data?.uid ?? null

// 标题**不带方括号**：带括号的标题（如 `[UI34] 靶场`）插入后文档会是
// `[[UI34] 靶场](/note/…)`，行为正确但会让 `[^\]]+` 判据假红（第七十轮实测踩过）。
const uid = await mk('UI34 补全靶场', '# 靶场\n\n')
if (!uid) {
  console.log('FAIL 造笔记失败')
  process.exit(1)
}
// 候选库里要有前缀命中的标题（服务端 suggest 靠真实库检索）
await mk('项目周报', 'x')
await mk('项目计划', 'x')
await mk('读书笔记', 'x')

// ── 打开编辑器 ─────────────────────────────────────────────────────────
const cdp = await launch({ url: `${BASE}/note/${uid}?mode=edit`, cookie: COOKIE })
await cdp.setViewport(1440, 900)
await sleep(2200)

const ev = (expr) => cdp.evalJs(expr)

// 等 CM 编辑器就绪
let ok = false
for (let i = 0; i < 30; i += 1) {
  if (await ev(`!!document.querySelector('.cm-content')`)) {
    ok = true
    break
  }
  await sleep(300)
}
step('前置：编辑器就绪（.cm-content 出现）', ok)
if (!ok) {
  cdp.close()
  process.exit(1)
}

/** 点进编辑区并把光标放到末尾。 */
async function focusEditor() {
  const box = await ev(`(function(){
    var e = document.querySelector('.cm-content');
    if (!e) return null;
    var r = e.getBoundingClientRect();
    return { x: Math.round(r.left + 40), y: Math.round(r.top + r.height - 12) };
  })()`)
  if (!box) return false
  for (const type of ['mousePressed', 'mouseReleased']) {
    await cdp.send('Input.dispatchMouseEvent', { type, x: box.x, y: box.y, button: 'left', clickCount: 1 })
  }
  await sleep(250)
  return true
}

/** 逐字插入（CDP insertText，走真实 input 事件，CM 会当用户输入开补全）。 */
async function typeText(text) {
  for (const ch of text) {
    await cdp.send('Input.insertText', { text: ch })
    await sleep(140)
  }
}

/** 按一次键。 */
async function press(key, code, vk) {
  await cdp.send('Input.dispatchKeyEvent', { type: 'rawKeyDown', key, code, windowsVirtualKeyCode: vk })
  await cdp.send('Input.dispatchKeyEvent', { type: 'keyUp', key, code, windowsVirtualKeyCode: vk })
}

/** 清空文档（Ctrl+A + Delete）并回到编辑态末尾。 */
async function clearDoc() {
  await focusEditor()
  await cdp.send('Input.dispatchKeyEvent', {
    type: 'rawKeyDown', key: 'a', code: 'KeyA', modifiers: 2, windowsVirtualKeyCode: 65,
  })
  await cdp.send('Input.dispatchKeyEvent', {
    type: 'keyUp', key: 'a', code: 'KeyA', modifiers: 2, windowsVirtualKeyCode: 65,
  })
  await sleep(120)
  await press('Delete', 'Delete', 46)
  await sleep(200)
}

/** 浮层状态：可见浮层的候选标签（空数组 = 没浮层或没候选）。 */
const tooltip = () =>
  ev(`(function(){
    var ts = Array.from(document.querySelectorAll('.cm-tooltip-autocomplete'));
    for (var i = 0; i < ts.length; i++) {
      var r = ts[i].getBoundingClientRect();
      if (r.width <= 0 || r.height <= 0) continue;
      var lis = Array.from(ts[i].querySelectorAll('li'));
      return lis.map(function (li) { return (li.textContent || '').trim(); });
    }
    return [];
  })()`)

/** 文档全文（cmTile.view 是应用挂在 cm-content 上的 CM 入口）。 */
const docText = () =>
  ev(`(function(){
    var e = document.querySelector('.cm-content');
    return e && e.cmTile && e.cmTile.view ? e.cmTile.view.state.doc.toString() : null;
  })()`)

// ════════════════════════════════════════════════════════════════════════
// A. `[` → `[[` → 部分文字：浮层必须一路不掉（用户报的核心缺陷）
// ════════════════════════════════════════════════════════════════════════
await clearDoc()
await focusEditor()
await typeText('[')
await sleep(500)
const t1 = await tooltip()
step('A1 打 `[` → 补全浮层出现且有候选', t1.length > 0, `候选=${JSON.stringify(t1)}`)

await typeText('[')
await sleep(500)
const t2 = await tooltip()
step('A2 再打 `[`（成 `[[`）→ 浮层仍在且有候选（核心缺陷）', t2.length > 0, `候选=${JSON.stringify(t2)}`)

await typeText('项')
await sleep(600)
const t3 = await tooltip()
const t3HasProject = t3.some((s) => s.includes('项目'))
step('A3 继续输入 `项` → 候选跟着刷新且含“项目”类标题（服务端检索）',
  t3.length > 0 && t3HasProject, `候选=${JSON.stringify(t3)}`)

await press('Enter', 'Enter', 13)
await sleep(400)
const d4 = (await docText()) ?? ''
step('A4 Enter 采纳 → 文档合成 `[[标题]]`（wiki 主语法）',
  /\[\[[^\]]+\]\]/.test(d4), `doc=${JSON.stringify(d4)}`)

// ════════════════════════════════════════════════════════════════════════
// B. 单 `[` 产物：`[标题](/note/<uid>)`（与 wiki 共存的显式指针）
// ════════════════════════════════════════════════════════════════════════
await clearDoc()
await focusEditor()
await typeText('[项')
await sleep(600)
const t5 = await tooltip()
step('B0 单 `[` + 查询词 → 浮层出现', t5.length > 0, `候选=${JSON.stringify(t5)}`)
await press('Enter', 'Enter', 13)
await sleep(400)
const d5 = (await docText()) ?? ''
step('B1 单 `[` Enter → 合成 `[标题](/note/<uid>)`（显式稳定指针，旧语法共存）',
  /\[[^\]]+\]\(\/note\/[^)]+\)/.test(d5), `doc=${JSON.stringify(d5)}`)

// ════════════════════════════════════════════════════════════════════════
// C. 误触发防护
// ════════════════════════════════════════════════════════════════════════
await clearDoc()
await focusEditor()
await typeText('- [ ]')
await sleep(500)
const t6 = await tooltip()
step('C1 `- [ ]` 任务清单逐字输入不被劫持（无浮层）', t6.length === 0, `候选=${JSON.stringify(t6)}`)

await clearDoc()
await focusEditor()
await typeText('![')
await sleep(500)
const t7 = await tooltip()
step('C2 `![` 图片 alt 不触发补全', t7.length === 0, `候选=${JSON.stringify(t7)}`)

// 附带：控制台无新增错误
const errs = await ev(`(window.__errs || []).slice(-5)`)
step('C3 页面无未捕获错误', !errs || errs.length === 0, JSON.stringify(errs))

// ── 汇总 ───────────────────────────────────────────────────────────────
const fail = results.filter((r) => !r.ok)
console.log(`\n===== acc-ui34: ${results.length - fail.length}/${results.length} 通过 =====`)
cdp.close()
process.exit(fail.length ? 1 : 0)
