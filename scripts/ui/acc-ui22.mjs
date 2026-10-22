// 第二十八轮判据（acc-ui22）：**第三栏空态居中** + **预览只读标签无底色** +
// **模板管理的删除入口**。
//
// 三处都是用户实测报出来的，且都能在"源码级全绿"下存在：
//   A. `.empty`（编辑器空态）的包含块是 `.shell-main` 本身（固定画布，从没
//      收敛过），width:100% 拿到的是**整盒宽** ⇒ 文字中心偏右 rail/2。
//      第二十五轮把"空态宽度改回 100%"时，把七个视图空态（包含块=已收敛的
//      视图根）与 `.empty`（包含块=未收敛的 `.shell-main`）混成了一条规则。
//   B. `「预览中（只读）」` 原先垫了一块 `--c-surface` 底 —— 纸白主题下
//      surface 比标题栏底更白，一眼看到一块补丁。
//   C. 模板管理的删除按钮原先 `v-if="!active.isBuiltin"`，而列表默认选中
//      第一项、排序是 `is_builtin DESC` ⇒ 一进页面看到的永远是**没有删除
//      按钮的内置模板**（后端其实允许删，见 templateService 的 F6 注释）。
//
// 运行（需 18080 在服且二进制内嵌本轮 dist）：
//   node scripts/ui/acc-ui22.mjs [--url=...] [--pw=...]
import { launch, sleep, arg } from './cdp.mjs'

const BASE = arg('url', 'http://127.0.0.1:18080')
const PW = arg('pw', 'ui-pass-1234')

const results = []
function step(name, ok, detail = '') {
  results.push({ name, ok })
  console.log(`${ok ? 'PASS' : 'FAIL'}  ${name}${detail ? '  [' + detail + ']' : ''}`)
}
function skip(name, why) {
  results.push({ name, ok: true, skipped: true })
  console.log(`SKIP  ${name}  [${why}]`)
}

// ── 登录 ────────────────────────────────────────────────────────────────
const lr = await fetch(BASE + '/api/auth/login', {
  method: 'POST',
  headers: { 'Content-Type': 'application/json', 'X-Notes-Client': '1' },
  body: JSON.stringify({ password: PW }),
})
const COOKIE = (lr.headers.get('set-cookie') ?? '').match(/auth_token=([^;]+)/)?.[1] ?? ''
if (!COOKIE) {
  console.log('FAIL 登录失败（用 --pw= 指定密码）')
  process.exit(1)
}
const H = { 'Content-Type': 'application/json', 'X-Notes-Client': '1', Cookie: 'auth_token=' + COOKIE }
const api = async (method, path, body) => {
  const r = await fetch(BASE + path, { method, headers: H, body: body ? JSON.stringify(body) : undefined })
  const t = await r.text()
  let j = null
  try {
    j = JSON.parse(t)
  } catch {
    /* 非 JSON 忽略 */
  }
  return { status: r.status, json: j }
}

// 清场：只删本轮 `[UI28]` 前缀的遗留（别的数据一律不动）
{
  const b = await api('GET', '/api/notes?limit=200')
  const mine = (b.json?.data ?? []).filter((r) => typeof r.title === 'string' && r.title.startsWith('[UI28]'))
  for (const r of mine) {
    await api('PUT', `/api/notes/${r.uid}/trash`)
    await api('DELETE', `/api/notes/${r.uid}/permanent`)
  }
  if (mine.length) console.log(`  清场：删掉上一轮遗留 ${mine.length} 篇 [UI28] 笔记`)
}

const cdp = await launch({ url: BASE, cookie: COOKIE, port: 9562, width: 1600, height: 900 })
const evalJs = (s) => cdp.evalJs(s)
const go = async (path, wait = 2400) => {
  await cdp.send('Page.navigate', { url: BASE + path })
  await sleep(wait)
}
const count = async (sel) => (await evalJs(`document.querySelectorAll('${sel}').length`)) ?? -1
const textOf = async (sel) =>
  evalJs(`(function(){ var e=document.querySelector('${sel}'); return e ? (e.textContent||'').trim() : null })()`)
const clickEl = async (sel, idx = 0) =>
  evalJs(`(function(){
    var els = document.querySelectorAll('${sel}'); var e = els[${idx}]
    if (!e) return false
    e.scrollIntoView({ block: 'nearest' }); e.click(); return true
  })()`)

await cdp.setViewport(1600, 900)

// ═══ A. 第三栏空态居中（编辑器空态，包含块 = .shell-main） ══════════════
console.log('\n── A. 第三栏空态居中 ──')

const emptyGeo = () =>
  evalJs(`(function () {
    var e = document.querySelector('.empty')
    var t = document.querySelector('.empty-text')
    var sm = document.querySelector('.shell-main')
    var sh = document.querySelector('.shell')
    if (!e || !t || !sm) return { none: true }
    var r = e.getBoundingClientRect(), tr = t.getBoundingClientRect(), sr = sm.getBoundingClientRect()
    var shift = getComputedStyle(sh).getPropertyValue('--rail-shift').trim()
    return {
      vw: window.innerWidth,
      disp: getComputedStyle(sm).display,
      box: { l: Math.round(r.left), r: Math.round(r.right), w: Math.round(r.width),
             cx: Math.round(r.left + r.width / 2), h: Math.round(r.height),
             cy: Math.round(r.top + r.height / 2) },
      txt: { cx: Math.round(tr.left + tr.width / 2), cy: Math.round(tr.top + tr.height / 2) },
      smL: Math.round(sr.left),
      shift: shift,
      docW: document.documentElement.scrollWidth
    }
  })()`)

for (const w of [1600, 1280]) {
  await cdp.setViewport(w, 900)
  await sleep(300)
  await go('/')
  const g = await emptyGeo()
  if (!g || g.none) {
    skip(`A 空态在 ${w} 档渲染`, '未渲染出 .empty（可能自动打开了笔记）')
    continue
  }
  // 可见区 = [smL, vw]：空态右缘不得越界、中心落在其中点
  const want = Math.round((g.smL + g.vw) / 2)
  const visW = g.vw - g.smL
  step(`A ${w} 档空态宽度=可见宽`, Math.abs(g.box.w - visW) <= 2, `w=${g.box.w} 可见宽=${visW} shift=${g.shift}`)
  step(`A ${w} 档空态中心=可见区中点`, Math.abs(g.box.cx - want) <= 2, `cx=${g.box.cx} want=${want}`)
  step(`A ${w} 档文字中心=可见区中点`, Math.abs(g.txt.cx - want) <= 2, `text.cx=${g.txt.cx} want=${want}`)
  step(`A ${w} 档空态右缘不越界`, g.box.r <= g.vw + 1, `r=${g.box.r} vw=${g.vw}`)
  // 垂直：空态占满剩余高度，文字落在其中位（两处都居中才算"居中"）
  step(`A ${w} 档文字垂直居中于空态盒`, Math.abs(g.txt.cy - g.box.cy) <= 2, `txt.cy=${g.txt.cy} box.cy=${g.box.cy}`)
  step(`A ${w} 档无横向溢出`, g.docW <= g.vw + 1, `docW=${g.docW} vw=${g.vw}`)
}

// ═══ B. 「预览中（只读）」无底色 + 居中 + 不与长标题交叠 ═══════════════
console.log('\n── B. 预览只读标签 ──')

let uid = (await api('GET', '/api/notes?limit=1')).json?.data?.[0]?.uid
let created = null
if (!uid) {
  const c = await api('POST', '/api/notes', { title: '[UI28] 预览标签用', content: '# 第一章\n\n正文一段。\n' })
  uid = c.json?.data?.uid ?? c.json?.uid
  created = uid
  console.log('  库里没有笔记 → 造了一篇 [UI28]（结束时删除）')
}
if (!uid) {
  skip('B 预览态标签', '无法准备一篇笔记')
} else {
  await cdp.setViewport(1600, 900)
  await go('/note/' + uid, 2800)
  const ro = await evalJs(`(function () {
    var el = document.querySelector('.ro')
    var tb = document.querySelector('.titlebar')
    var sm = document.querySelector('.shell-main')
    var sh = document.querySelector('.shell')
    if (!el || !tb || !sm) return { none: true }
    var r = el.getBoundingClientRect(), sr = sm.getBoundingClientRect()
    var cs = getComputedStyle(el)
    return {
      vw: window.innerWidth,
      text: (el.textContent || '').trim(),
      bg: cs.backgroundColor,
      bgImage: cs.backgroundImage,
      padding: cs.padding,
      cx: Math.round(r.left + r.width / 2),
      smL: Math.round(sr.left),
      shift: getComputedStyle(sh).getPropertyValue('--rail-shift').trim(),
      mode: !!document.querySelector('.cm-content') ? 'edit' : 'preview'
    }
  })()`)
  if (!ro || ro.none) {
    skip('B 预览态标签', '未渲染 .ro（未停在预览态）')
  } else {
    step('B 停在预览态（有只读标签）', ro.mode === 'preview', `mode=${ro.mode} text=${ro.text}`)
    step('B 标签无背景色', ro.bg === 'rgba(0, 0, 0, 0)' || ro.bg === 'transparent', `bg=${ro.bg}`)
    step('B 标签无背景图', ro.bgImage === 'none', `bgImage=${ro.bgImage}`)
    step('B 标签无内边距（没有"底板"余地）', ro.padding === '0px', `padding=${ro.padding}`)
    const want = Math.round((ro.smL + ro.vw) / 2)
    step('B 标签居中于可见区', Math.abs(ro.cx - want) <= 2, `cx=${ro.cx} want=${want} shift=${ro.shift}`)

    // 长标题：临时把 h1 换成长串（只改 DOM 文本，不碰数据），标签不得压住标题
    await evalJs(`(function () {
      var tt = document.querySelector('.title-text')
      if (tt) tt.textContent = '这是一个非常非常长的笔记标题用于验证限宽'.repeat(4)
    })()`)
    await sleep(300)
    const ov = await evalJs(`(function () {
      var tt = document.querySelector('.title-text'), ro = document.querySelector('.ro')
      if (!tt || !ro) return { none: true }
      var a = tt.getBoundingClientRect(), b = ro.getBoundingClientRect()
      return { titleRight: Math.round(a.right), roLeft: Math.round(b.left),
               gap: Math.round(b.left - a.right) }
    })()`)
    step('B 长标题不与标签交叠', !!ov && !ov.none && ov.gap >= 0, JSON.stringify(ov))
  }
}

// ═══ C. 模板管理：内置模板也有删除入口 ═════════════════════════════════
console.log('\n── C. 模板管理删除入口 ──')

await go('/templates', 2600)
const tpl0 = await evalJs(`(function () {
  var items = Array.from(document.querySelectorAll('.tp-item'))
  var acts = Array.from(document.querySelectorAll('.tp-detail .tp-acts .tp-btn')).map(function (b) {
    var r = b.getBoundingClientRect()
    return { text: (b.textContent || '').trim(), vis: r.width > 0 && r.height > 0, title: b.getAttribute('title') }
  })
  var on = items.filter(function (b) { return b.classList.contains('on') })[0]
  return {
    n: items.length,
    activeName: on ? ((on.querySelector('.tp-item-name') || {}).textContent || '').trim() : null,
    activeBuiltin: on ? !!on.querySelector('.tp-badge') : null,
    title: (function () { var e = document.querySelector('.tp-title'); return e ? (e.textContent || '').trim() : null })(),
    acts: acts
  }
})()`)
if (!tpl0 || tpl0.n === 0) {
  skip('C 模板删除入口', '模板列表为空（无法判定）')
} else {
  console.log(`  默认选中：${tpl0.activeName}（内置=${tpl0.activeBuiltin}）动作区=${JSON.stringify(tpl0.acts.map((a) => a.text))}`)
  const del = (tpl0.acts ?? []).find((a) => a.text === '删除')
  step('C 详情区有删除按钮（不论是否内置）', !!del && del.vis, JSON.stringify(tpl0.acts))
  if (tpl0.activeBuiltin) {
    step('C 内置模板的删除按钮给出后果提示', !!del && /不会.*自动重建|不会在重启/.test(del.title ?? ''), String(del?.title))
  } else {
    skip('C 内置模板删除按钮提示', '默认选中的是自定义模板')
  }

  // 点删除 → 确认框（内置也只验证"弹框 + 取消"，绝不真删内置数据）
  const before = tpl0.n
  await clickEl('.tp-detail .tp-acts .tp-btn.danger')
  await sleep(400)
  const cd = await evalJs(`(function () {
    var box = document.querySelector('.cd-box')
    if (!box) return { n: 0 }
    return {
      n: 1,
      title: (function () { var e = document.querySelector('.cd-title'); return e ? (e.textContent || '').trim() : '' })(),
      detail: (function () { var e = document.querySelector('.cd-detail'); return e ? (e.textContent || '').trim() : '' })(),
      danger: !!document.querySelector('.cd-btn.is-danger'),
      focus: document.activeElement ? (document.activeElement.textContent || '').trim() : ''
    }
  })()`)
  step('C 删除弹全局确认框', cd.n === 1, JSON.stringify(cd))
  step('C 确认框主按钮为危险色', cd.danger === true)
  step('C 默认焦点在「取消」', cd.focus === '取消', `focus=${cd.focus}`)
  if (tpl0.activeBuiltin) {
    step('C 内置模板确认文案写明不自动重建', /不会.*(自动)?重建/.test(cd.detail ?? ''), cd.detail)
  }
  await clickEl('.cd-btn', 0) // 取消
  await sleep(500)
  const afterCancel = await evalJs(`(function () {
    var items = document.querySelectorAll('.tp-item')
    return { cd: document.querySelectorAll('.cd-box').length, n: items.length }
  })()`)
  step('C 取消后确认框关闭', afterCancel.cd === 0, JSON.stringify(afterCancel))
  step('C 取消后模板仍在（未误删）', afterCancel.n === before, `before=${before} after=${afterCancel.n}`)

  // 新建 → 自动选中刚建的那份（本轮新行为）→ 删除它（自清场）
  await clickEl('.tp-new')
  await sleep(400)
  await evalJs(`(function () {
    var e = document.querySelector('.tp-detail .tp-field input')
    if (!e) return false
    var setter = Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value').set
    setter.call(e, '[UI28 模板]')
    e.dispatchEvent(new Event('input', { bubbles: true }))
    return true
  })()`)
  await clickEl('.tp-detail .tp-acts .tp-btn.primary')
  await sleep(1600)
  const afterCreate = await evalJs(`(function () {
    var names = Array.from(document.querySelectorAll('.tp-item .tp-item-name')).map(function (e) { return (e.textContent || '').trim() })
    var title = document.querySelector('.tp-title')
    return {
      names: names,
      title: title ? (title.textContent || '').trim() : null,
      hasDel: !!document.querySelector('.tp-detail .tp-acts .tp-btn.danger')
    }
  })()`)
  step('C 新建模板出现在列表', (afterCreate.names ?? []).indexOf('[UI28 模板]') >= 0, JSON.stringify(afterCreate.names))
  step('C 新建后自动选中新模板', (afterCreate.title ?? '').indexOf('[UI28 模板]') >= 0, String(afterCreate.title))
  step('C 自定义模板有删除按钮', afterCreate.hasDel === true)

  // 真删自建模板（自清场）
  await clickEl('.tp-detail .tp-acts .tp-btn.danger')
  await sleep(400)
  await clickEl('.cd-btn.is-danger')
  await sleep(1800)
  const afterDel = await evalJs(`(function () {
    return Array.from(document.querySelectorAll('.tp-item .tp-item-name')).map(function (e) { return (e.textContent || '').trim() })
  })()`)
  step('C 确认后自建模板被删除（自清场）', (afterDel ?? []).indexOf('[UI28 模板]') < 0, JSON.stringify(afterDel))
}

// 清场：本轮造的笔记
if (created) {
  await api('PUT', `/api/notes/${created}/trash`)
  await api('DELETE', `/api/notes/${created}/permanent`)
  console.log('  清场：[UI28] 笔记已删除')
}

await cdp.close()

const fail = results.filter((r) => !r.ok).length
const skipped = results.filter((r) => r.skipped).length
console.log(`\n${results.length - fail - skipped}/${results.length - skipped} 通过` + (skipped ? `（SKIP ${skipped}）` : '') + (fail ? `  FAIL ${fail}` : ''))
process.exit(fail ? 1 : 0)
