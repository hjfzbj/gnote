// 第四十九轮 · 版本历史专项判据（acc-ui30）：**弹窗不被裁切 + 恢复后正文同步**
//
// 用户报的两件事：
//   ① "点击某一篇笔记的历史版本，弹出的窗体在桌面端布局不对，右侧被屏幕截掉了。"
//   ② "顺便审查下历史版本的逻辑是否正确，它符合行业标准吗？"
//
// ① 的根因不在宽度：`.vh-mask` 是 `position: fixed; inset: 0`，但它的祖先
//    `.shell-main` 上有 `contain: paint` —— containment 会让这个盒子成为
//    **固定定位后代的包含块**，并把溢出部分裁掉。于是"铺满视口"变成"铺满
//    `.shell-main`"，弹窗按它的宽度居中，右半边直接被截。z-index 怎么调都没用，
//    唯一的解是 `<Teleport to="body">`。**源码里看不出来**，必须实跑量几何。
//
// ② 的结论落到一条可执行的判据上：**恢复之后，编辑器里的正文必须立刻变成恢复的
//    那一版**。旧实现只 emit 了 `close`：对话框自己刷新了列表与 diff，编辑器毫不知情，
//    接着一次保存还会把旧正文 + 过期 baseVersion 写回去 ⇒ 409。行业口径
//    （Notion / Google Docs / Confluence）都是"恢复后视图立即切到恢复结果"。
//
// 判据：
//   A. Teleport 生效：`.vh-mask` 的父节点就是 `body`。
//   B. 弹窗四边都在视口内（不留 8px 的被裁风险），宽度 = min(960, vw − 48)
//      （第七十四轮从 880 提到 960：双栏每半栏 300 → 340px）。
//   C. 遮罩铺满视口（不是铺满第三栏）。
//   D. 恢复链路：选版本 → 恢复此版本 → 二次确认 → **编辑器正文变成该版本内容**。
//   E. 全程无 console.error / 未捕获异常。
//
// 前提：服务已在服（`ACC_PORT`，默认 18081，密码 `ui-pass-1234`）。
// 用法：node scripts/ui/acc-ui30.mjs
import { launch, sleep } from './cdp.mjs'

const BASE = 'http://127.0.0.1:' + (process.env.ACC_PORT ?? '18081')
const PW = process.env.ACC_PW ?? 'ui-pass-1234'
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

// ── 造一篇"有历史"的笔记 ───────────────────────────────────────────────
// 版本快照是在**改动前**记录旧内容的，所以：写 AAA → 再写 BBB ⇒ 历史里有 AAA。
//
// PUT 必须带 `version`（5.9 的乐观锁，字段名就叫 `version`，不是 `baseVersion`）：
// 不带会被 409 挡掉，正文没变、版本也就不会产生 —— 这一步踩空了，后面整条
// "恢复"链路测的就全是假的。
const OLD = '原始内容-AAA'
const NEW = '改动后-BBB'
const created = await fetch(BASE + '/api/notes', {
  method: 'POST',
  headers: H,
  body: JSON.stringify({ title: '版本判据样张', content: `# 版本判据\n\n${OLD}。` }),
}).then((r) => r.json())
const cNote = created.data ?? created
const uid = cNote.uid
if (!uid) {
  console.log('FAIL 造数据失败')
  process.exit(1)
}
const putRes = await fetch(`${BASE}/api/notes/${uid}`, {
  method: 'PUT',
  headers: H,
  body: JSON.stringify({
    title: '版本判据样张',
    content: `# 版本判据\n\n${NEW}。`,
    version: cNote.version ?? 1,
  }),
})
step('前置：改动写入成功（带 baseVersion 过乐观锁，不是 409）',
  putRes.status === 200, `status=${putRes.status}`)
const vlist = await fetch(`${BASE}/api/notes/${uid}/versions?limit=10`, { headers: H }).then((r) => r.json())
const versions = vlist.data ?? []
step('前置：改动前的内容已进历史（版本快照在写入前记录）',
  versions.length >= 1, `versions=${versions.length}`)

const HOOK = `
  window.__errs = [];
  var _ce = console.error;
  console.error = function () { try { window.__errs.push(Array.prototype.map.call(arguments, String).join(' ')) } catch (e) {}; return _ce.apply(this, arguments) };
  window.addEventListener('error', function (e) { window.__errs.push('WINERR: ' + (e.message || '')) });
  window.addEventListener('unhandledrejection', function (e) { window.__errs.push('REJ: ' + String(e.reason)) });
`
const cdp = await launch({ url: BASE, cookie: COOKIE, port: 9476, width: 1280, height: 800 })
await cdp.send('Page.addScriptToEvaluateOnNewDocument', { source: HOOK })
await cdp.setViewport(1280, 800)
await cdp.send('Page.navigate', { url: `${BASE}/note/${uid}` })
await sleep(2600)

const move = (x, y) =>
  cdp.send('Input.dispatchMouseEvent', { type: 'mouseMoved', x, y, button: 'none', buttons: 0 })
const clickAt = async (x, y) => {
  await cdp.send('Input.dispatchMouseEvent', { type: 'mousePressed', x, y, button: 'left', clickCount: 1 })
  await cdp.send('Input.dispatchMouseEvent', { type: 'mouseReleased', x, y, button: 'left', clickCount: 1 })
}
/** 按可见文案点一个元素（`el.click()` 对新挂载节点不派发，必须走真实鼠标事件）。 */
async function clickText(sel, text) {
  const pos = await cdp.evalJs(`(function () {
    var list = Array.prototype.slice.call(document.querySelectorAll(${JSON.stringify(sel)}));
    var hit = list.filter(function (e) {
      return (e.textContent || '').trim().indexOf(${JSON.stringify(text)}) >= 0;
    }).filter(function (e) {
      var r = e.getBoundingClientRect();
      return r.width > 0 && r.height > 0;
    })[0];
    if (!hit) return null;
    var r = hit.getBoundingClientRect();
    return { x: Math.round(r.left + r.width / 2), y: Math.round(r.top + r.height / 2) };
  })()`)
  if (!pos) return false
  await clickAt(pos.x, pos.y)
  return true
}

// ── 打开版本历史 ───────────────────────────────────────────────────────
const moreBtn = await cdp.evalJs(`(function () {
  var b = document.querySelector('[aria-label="更多"][aria-expanded]');
  if (!b) return null;
  var r = b.getBoundingClientRect();
  return { x: Math.round(r.left + r.width / 2), y: Math.round(r.top + r.height / 2) };
})()`)
if (moreBtn) {
  await clickAt(moreBtn.x, moreBtn.y)
  await sleep(500)
}
// 菜单项是 `[role="menu"]` 里的 button（不是 `.ed-more` —— 那是移动端 sheet 的样式）
const opened = await clickText('[role="menu"] button', '版本历史')
await sleep(1200)

const geo = await cdp.evalJs(`(function () {
  var mask = document.querySelector('.vh-mask');
  var dlg = document.querySelector('.vh-dialog');
  if (!mask || !dlg) return { exists: false };
  var m = mask.getBoundingClientRect(), d = dlg.getBoundingClientRect();
  return {
    exists: true,
    maskParent: mask.parentElement ? mask.parentElement.tagName : 'none',
    maskW: Math.round(m.width), maskH: Math.round(m.height),
    left: Math.round(d.left), right: Math.round(d.right),
    top: Math.round(d.top), bottom: Math.round(d.bottom),
    w: Math.round(d.width), h: Math.round(d.height),
    vw: window.innerWidth, vh: window.innerHeight,
    items: document.querySelectorAll('.vh-item').length,
    // 固定定位若仍以 .shell-main 为包含块，mask 会明显小于视口
    fixed: getComputedStyle(mask).position,
  };
})()`)
step('第 ① 项：版本历史弹窗能打开（列表有条目）',
  geo.exists && geo.items >= 1, geo.exists ? `items=${geo.items}` : '未打开')
step('弹窗已 Teleport 到 body（祖先的 contain: paint 不再裁它）',
  geo.exists && geo.maskParent === 'BODY' && geo.fixed === 'fixed',
  geo.exists ? `parent=${geo.maskParent} pos=${geo.fixed}` : '-')
step('遮罩铺满**视口**（不是铺满第三栏 —— 那正是"右侧被截掉"的现场）',
  geo.exists && Math.abs(geo.maskW - geo.vw) <= 1 && Math.abs(geo.maskH - geo.vh) <= 1,
  geo.exists ? `mask=${geo.maskW}x${geo.maskH} vw/vh=${geo.vw}x${geo.vh}` : '-')
step('弹窗四边都在视口内（右侧不再被屏幕截掉）',
  geo.exists && geo.left >= 8 && geo.right <= geo.vw - 8 &&
  geo.top >= 8 && geo.bottom <= geo.vh - 8,
  geo.exists ? `L=${geo.left} R=${geo.right}/${geo.vw} T=${geo.top} B=${geo.bottom}/${geo.vh}` : '-')
step('弹窗宽度 = min(960, 视口 − 48)，且没有横向溢出',
  geo.exists && Math.abs(geo.w - Math.min(960, geo.vw - 48)) <= 1,
  geo.exists ? `w=${geo.w} 期望=${Math.min(960, geo.vw - 48)}` : '-')

// ── 恢复链路 ───────────────────────────────────────────────────────────
if (geo.exists && geo.items >= 1) {
  // 选第一条（最新的历史版本，内容 = OLD）
  await clickText('.vh-item', '')
  await sleep(900)
  const picked = await clickText('.vh-btn', '恢复此版本')
  await sleep(700)
  const confirmed = await clickText('.cd-btn.is-danger', '')
  await sleep(1600)
  // 恢复后正文必须**立刻**变成旧内容：不等刷新、不手动重载。
  // 读两个容器：编辑态是 `.cm-content`（CodeMirror），预览态是 `.np-body`
  // （markdown 渲染结果）—— 只认前者的话，默认落在预览态的笔记会假红。
  let text = ''
  for (let i = 0; i < 12; i++) {
    text = await cdp.evalJs(`(function () {
      var a = document.querySelector('.cm-content');
      var b = document.querySelector('.np-body');
      return (a ? a.textContent : '') + '\\n' + (b ? b.textContent : '');
    })()`)
    if (String(text).indexOf(OLD) >= 0) break
    await sleep(400)
  }
  step('恢复链路可走通（选中版本 → 恢复此版本 → 二次确认）', picked && confirmed,
    `pick=${picked} confirm=${confirmed}`)
  step('恢复后**编辑器正文立即同步**（旧实现只刷新对话框，编辑器留着恢复前的正文）',
    String(text).indexOf(OLD) >= 0 && String(text).indexOf(NEW) < 0,
    JSON.stringify(String(text).slice(0, 60)))
} else {
  step('恢复链路可走通（选中版本 → 恢复此版本 → 二次确认）', false, '弹窗没打开')
  step('恢复后**编辑器正文立即同步**', false, '前一步未成立')
}

// ── 无运行期错误 ───────────────────────────────────────────────────────
const errs = await cdp.evalJs('window.__errs || []')
step('全程无 console.error / 未捕获异常', errs.length === 0, JSON.stringify(errs.slice(0, 3)))
await cdp.close()

await fetch(`${BASE}/api/notes/${uid}/permanent`, { method: 'DELETE', headers: H }).catch(() => {})

const fail = results.filter((r) => !r.ok)
console.log(`\n第四十九轮版本历史判据：${results.length - fail.length}/${results.length} 通过`)
if (fail.length > 0) {
  console.log('FAILED:')
  for (const f of fail) console.log('  - ' + f.name)
  process.exit(1)
}
