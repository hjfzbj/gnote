// 第七十一轮 · 专项判据（acc-ui35）：**管理视图"激活即重取"**（KeepAlive 缓存
// 不许把页面上显示的统计冻在打开那一刻）。
//
// 用户报的原话：
//   "第一栏先点击某个标签按钮，第二栏变为该标签的视图，然后给笔记加标签，此时
//    第一栏点击标签管理，对应的标签统计不同步；但只要点击一下全部笔记，再回去
//    点标签管理，就会同步刷新。"
//
// 根因不在后端（`GET /api/tags` 每次都按 `note_tags` 重算 noteCount），而在**页面
// 根本没重新取数**：`.shell-main` 用 `<KeepAlive :max="2">` 缓存路由视图（为了保住
// 未保存的草稿、滚动位置与光标），于是"回到标签管理"只是**重新激活**、不是重新
// 挂载 ⇒ `onMounted` 不再跑 ⇒ 篇数停在上次拉取的结果。而"绕一圈就好"正是缓存被
// 挤出去、真的重新挂载了的证据（`:max="2"` 只留两份）。
//
// 修法：`composables/useViewRefresh.ts`（onMounted 首次 + onActivated 后续，跳过
// 第一次 activation 防首屏双请求），五个管理视图全部接入（标签 / 模板 / 附件 /
// 回收站 / 任务）；标签管理另外订阅 `gnote:notes-changed`（在本页上做批量打标时
// 不必离开页面）。
//
// 判据（真浏览器 + 真接口，不读源码）：
//   1. 标签管理页显示的篇数 == `GET /api/tags` 的 noteCount
//   2. 页面先在服（缓存住）→ 在**别处**改标签归属（刻意不派发前端事件，模拟
//      "数据变了但页面不知道"）→ 切走再切回 ⇒ 篇数已更新
//   3. 第 2 条必须**走缓存命中路径**：用一个挂在 DOM 节点上的探针证明"还是同一个
//      节点"（重新挂载会换节点、探针消失）。否则可能因为"恰好被挤出去、真挂载了"
//      而假绿 —— 那验的是 `onMounted`，不是本轮修的那条路径。
//   4. 不离开页面、只收到 `gnote:notes-changed` 也要重取（订阅那条修法）
//   5. 同一个 composable 的另一处用法（模板管理）同样激活即重取
//   6. 全程无 console.error
//
// 前提：服务已在服（`ACC_PORT`，默认 18081），且 `npm run build` 已重编进二进制。
// 用法：node scripts/ui/acc-ui35.mjs
import { launch, sleep, arg } from './cdp.mjs'

const BASE = arg('url', 'http://127.0.0.1:' + (process.env.ACC_PORT ?? '18081'))
const PW = 'ui-pass-1234'
const WIDTH = 1600
const HEIGHT = 900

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
const COOKIE = (lr.headers.get('set-cookie') ?? '').match(/auth_token=([^;]+)/)?.[1] ?? ''
if (!COOKIE) {
  console.log('FAIL 登录失败')
  process.exit(1)
}
const H = { 'Content-Type': 'application/json', 'X-Notes-Client': '1', Cookie: 'auth_token=' + COOKIE }
const api = async (method, path, body) => {
  const r = await fetch(BASE + path, { method, headers: H, body: body ? JSON.stringify(body) : undefined })
  let json = null
  try {
    json = JSON.parse(await r.text())
  } catch {
    /* 204 / 非 JSON 忽略 */
  }
  return { status: r.status, json }
}

// ── 造数据 ────────────────────────────────────────────────────────────
// 标签名带时间戳后缀：重复跑不会撞名，篇数断言也不会被上一轮的残留污染。
const stamp = String(Date.now()).slice(-6)
const tagName = `UI71 计数 ${stamp}`
const created = await api('POST', '/api/tags', { name: tagName, color: '#3b82f6' })
const tagId = created.json?.data?.id
if (!tagId) {
  console.log('FAIL 建标签失败：' + JSON.stringify(created.json))
  process.exit(1)
}
const mk = async (title) =>
  (await api('POST', '/api/notes', { title, content: `第七十一轮判据 · ${title}` })).json?.data?.uid ?? null
const noteA = await mk(`${tagName} A`)
const noteB = await mk(`${tagName} B`)
if (!noteA || !noteB) {
  console.log('FAIL 造笔记失败')
  process.exit(1)
}
/** 把 A 打上标签 ⇒ 期望 1 篇。 */
if ((await api('PUT', `/api/notes/${noteA}/tags`, { tagIds: [tagId] })).status >= 300) {
  console.log('FAIL 给 A 打标签失败')
  process.exit(1)
}

/** 服务端真值（判据侧的唯一依据，不拿 DOM 自证）。 */
async function serverCount() {
  const r = await api('GET', '/api/tags')
  const t = (r.json?.data ?? []).find((x) => x.name === tagName)
  return t ? (t.noteCount ?? 0) : -1
}
const s0 = await serverCount()
if (s0 !== 1) {
  console.log('FAIL 前置条件不成立：服务端篇数应为 1，实际 ' + s0)
  process.exit(1)
}

// ── 起浏览器 ──────────────────────────────────────────────────────────
const cdp = await launch({ url: BASE, cookie: COOKIE, port: 9468, width: WIDTH, height: HEIGHT })
await cdp.setViewport(WIDTH, HEIGHT)
const ev = (s) => cdp.evalJs(s)
const ERRS = `window.__errs = []; (function(){ var oe = console.error; console.error = function(){ window.__errs.push(Array.prototype.slice.call(arguments).map(String).join(' ')); oe.apply(console, arguments) } })()`
await cdp.send('Page.navigate', { url: BASE + '/' })
await ev(ERRS)
await sleep(2400)

/** 点左栏某一行（导航项 / 文件夹节点），按 `.side-text` 文案定位。 */
async function clickSide(text) {
  const ok = await ev(
    `(function(){var l=Array.prototype.slice.call(document.querySelectorAll('.side-node, .side-item'));
      var h=l.filter(function(x){var t=x.querySelector('.side-text');
        return t && (t.textContent||'').trim()===${JSON.stringify(text)}})[0];
      if(!h)return false;h.click();return true})()`,
  )
  await sleep(1200)
  return ok === true
}

/** 读标签管理页上**本判据这条标签**的篇数（别的行不参与）。 */
const readTagCount = () =>
  ev(
    `(function(){var rows=Array.prototype.slice.call(document.querySelectorAll('.tg-row'));
      var r=rows.filter(function(x){var n=x.querySelector('.tg-name');
        return n && (n.textContent||'').trim()===${JSON.stringify(tagName)}})[0];
      if(!r)return null;
      var c=r.querySelector('.tg-count');
      return c ? (parseInt((c.textContent||'').replace(/[^0-9]/g,''),10)||0) : null})()`,
  )

// ── 1 打开标签管理：篇数 == 服务端 ────────────────────────────────────
step('进入「标签管理」', await clickSide('标签管理'))
const c1 = await readTagCount()
step('标签管理：篇数与服务端一致（1 篇）', c1 === 1 && s0 === 1, `dom=${c1} server=${s0}`)

// 探针：同一个 DOM 节点 ⇒ 没重新挂载 ⇒ 后面那条验的是 onActivated。
await ev(
  "(function(){var m=document.querySelector('.tags[aria-label=\"标签管理\"]');if(m)m.__ui71=1})()",
)

// ── 2 在别处改数据（页面不知道），切走再切回 ──────────────────────────
step('切到「全部笔记」', await clickSide('全部笔记'))
// 刻意**不**派发 `gnote:notes-changed`：这一条要验的正是"页面切回来时会自己重取"。
const addB = await api('PUT', `/api/notes/${noteB}/tags`, { tagIds: [tagId] })
const s1 = await serverCount()
step('服务端篇数已变成 2（前置条件）', addB.status < 300 && s1 === 2, `server=${s1}`)

step('切回「标签管理」', await clickSide('标签管理'))
const c2 = await readTagCount()
const probe = await ev(
  "(function(){var m=document.querySelector('.tags[aria-label=\"标签管理\"]');return m?(m.__ui71===1):null})()",
)
step(
  '激活即重取：篇数从 1 变成 2（不再停在打开那一刻）',
  c2 === 2 && s1 === 2,
  `dom=${c2} server=${s1}`,
)
step(
  '上述刷新走的是**缓存命中**路径（同一 DOM 节点，onMounted 没重跑）',
  probe === true,
  `probe=${probe}（false/null ⇒ 视图被真挂载了，这条判据失义）`,
)

// ── 3 不离开页面：收到 notes-changed 也要重取 ─────────────────────────
const removeB = await api('PUT', `/api/notes/${noteB}/tags`, { tagIds: [] })
const s2 = await serverCount()
step('服务端篇数回到 1（前置条件）', removeB.status < 300 && s2 === 1, `server=${s2}`)
await ev("window.dispatchEvent(new CustomEvent('gnote:notes-changed'))")
await sleep(1000)
const c3 = await readTagCount()
step('停留在标签管理页时也会跟着 notes-changed 重取（1 篇）', c3 === 1, `dom=${c3} server=${s2}`)

// ── 4 同一个 composable 的另一处用法：模板管理 ────────────────────────
//
// 只验标签这一处的话，"修好了"可能只是 TagsView 被单独打了补丁。模板管理是
// **同一份 composable** 的另一个调用点，条目数是它的"统计"等价物。
step('进入「模板管理」', await clickSide('模板管理'))
const t1 = await ev("document.querySelectorAll('.tp-item').length")
step('切到「全部笔记」', await clickSide('全部笔记'))
const tpl = await api('POST', '/api/templates', { name: `UI71 模板 ${stamp}`, content: '# 模板\n' })
step('服务端新建了一条模板（前置条件）', tpl.status < 300, `status=${tpl.status}`)
step('切回「模板管理」', await clickSide('模板管理'))
const t2 = await ev("document.querySelectorAll('.tp-item').length")
step(
  '模板管理同样激活即重取（条目数 +1）',
  typeof t1 === 'number' && t1 > 0 && t2 === t1 + 1,
  `${t1} → ${t2}`,
)

const errs = await ev('window.__errs || []')
step('全程无 console.error', Array.isArray(errs) && errs.length === 0, JSON.stringify(errs).slice(0, 300))

await cdp.close()

const fail = results.filter((r) => !r.ok).length
console.log(`\n管理视图激活即重取（第七十一轮）：${results.length - fail}/${results.length} 通过`)
process.exit(fail === 0 ? 0 : 1)
