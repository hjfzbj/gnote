// 第七十三轮 · 专项判据（acc-ui37）：**附件跟着笔记走完一生**。
//
// 用户问的是"一篇笔记删除后，它对应的图片 / 附件怎么清理"。这件事分成五段，
// 每一段的**正确结果都不一样**，任何一段想当然都会造成另一种事故：
//
//   ① 笔记移入回收站（软删）→ 附件**必须还能用**：笔记还能恢复，图不能先没了。
//   ② 笔记彻底删除 / 清空回收站 → 附件进**待清理队列**（`orphaned_at`），
//      但**物理文件不删**：30 天宽限，用户可以从队列里恢复关联。
//   ③ 宽限期内附件内容端点仍返回 200 —— 否则"可恢复"是句空话。
//   ④ 删除仍被正文 / 封面引用的附件 → 服务端 409 `ATTACHMENT_IN_USE`，
//      带 `?force=1` 才照办（用户知情后的选择），前端收到 409 弹二次确认。
//   ⑤ 立即清理之后 → 内容 404、磁盘文件消失，且**只清孤儿**：
//      活着的附件一个都不许动。
//
// 判据全部走真接口 + 真浏览器，且**服务端状态回读**为准（DOM 自证不算）。
//
// 前置：服务在跑（`ACC_PORT`，默认 18081）、`npm run build` 已重编进二进制、
//      **DATA_DIR 必须是可随便清的临时目录**（本脚本会真的执行"立即清理"）。
// 用法：node scripts/ui/acc-ui37.mjs [--data=<DATA_DIR>]
//      `--data` 提供时额外校验物理文件（更硬的判据）；不提供则只验内容端点 404。
import { existsSync, readdirSync, statSync } from 'node:fs'
import { join } from 'node:path'
import { launch, sleep, arg } from './cdp.mjs'

const BASE = arg('url', 'http://127.0.0.1:' + (process.env.ACC_PORT ?? '18081'))
const DATA_DIR = arg('data', process.env.ACC_DATA ?? '')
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
  const text = await r.text()
  let json = null
  try {
    json = JSON.parse(text)
  } catch {
    /* 204 / 非 JSON 忽略 */
  }
  return { status: r.status, json, text }
}

const stamp = String(Date.now()).slice(-6)

// ── 造一张"内容各不相同"的 1x1 PNG ─────────────────────────────────────
//
// 服务端**按 sha256 去重**（同一个文件上传两次会复用同一行）。若三轮都传同一份
// 字节，"上传 3 个附件"的断言会得到 count+1 —— 假红。故每次在 IEND 之后追加一段
// 唯一注释：`http.DetectContentType` 只看前 512 字节、`image.DecodeConfig` 只读
// 文件头，两者都不受影响，而 sha256 各个不同。
const PNG_1X1 = Buffer.from(
  'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNkYAAAAAYAAjCB0C8AAAAASUVORK5CYII=',
  'base64',
)
function makePng(tag) {
  return Buffer.concat([PNG_1X1, Buffer.from(`\n#${tag}-${stamp}\n`, 'latin1')])
}

async function upload(noteUid, filename, buf) {
  const fd = new FormData()
  fd.append('file', new Blob([buf], { type: 'image/png' }), filename)
  const r = await fetch(BASE + '/api/attachments?noteUid=' + encodeURIComponent(noteUid), {
    method: 'POST',
    headers: { Cookie: 'auth_token=' + COOKIE, 'X-Notes-Client': '1' },
    body: fd,
  })
  const text = await r.text()
  let json = null
  try {
    json = JSON.parse(text)
  } catch {
    /* ignore */
  }
  return { status: r.status, json, text }
}

async function mkNote(title, content) {
  const r = await api('POST', '/api/notes', { title, content })
  const uid = r.json?.data?.uid
  if (!uid) {
    console.log('FAIL 建笔记失败：' + JSON.stringify(r.json))
    process.exit(1)
  }
  return uid
}

async function putContent(uid, title, content) {
  const got = await api('GET', `/api/notes/${uid}`)
  const ver = got.json?.data?.version
  return api('PUT', `/api/notes/${uid}`, { title, content, version: ver })
}

const stats = async () => (await api('GET', '/api/attachments/stats')).json?.data ?? null
const orphans = async () => (await api('GET', '/api/attachments/orphans?limit=200')).json?.data ?? null
const contentStatus = async (uid) => (await api('GET', `/api/attachments/${uid}/content`)).status

/** 在磁盘上找这个附件的物理文件（`{DATA_DIR}/uploads/<日期>/<uid>.<ext>`）。 */
function findOnDisk(uid) {
  if (!DATA_DIR) return null
  const root = join(DATA_DIR, 'uploads')
  if (!existsSync(root)) return 'NO_UPLOADS_DIR'
  const stack = [root]
  while (stack.length) {
    const dir = stack.pop()
    for (const name of readdirSync(dir)) {
      const p = join(dir, name)
      const st = statSync(p)
      if (st.isDirectory()) stack.push(p)
      else if (name.startsWith(uid + '.')) return p
    }
  }
  return null
}

// ── 基线 ──────────────────────────────────────────────────────────────
const st0 = await stats()
const or0 = await orphans()
step(
  '前置：`GET /api/attachments/stats` 可用（全量计数 + 占用 + 孤儿数）',
  !!st0 &&
    typeof st0.count === 'number' &&
    typeof st0.totalBytes === 'number' &&
    typeof st0.orphanCount === 'number',
  JSON.stringify(st0),
)
step(
  '前置：stats 的孤儿数与待清理队列同口径（同一个数）',
  st0 && or0 && st0.orphanCount === or0.count,
  `stats=${st0?.orphanCount} queue=${or0?.count}`,
)

// ── ① 两个附件，只有一个写进正文 ───────────────────────────────────────
const N1 = await mkNote(`UI73 正文引用 ${stamp}`, '# 引用判据\n')
const up1 = await upload(N1, `ui73-ref-${stamp}.png`, makePng('ref'))
const a1 = up1.json?.data?.uid
step(
  '上传附件（multipart 流式）成功，MIME 按内容嗅探为 image/png',
  up1.status === 201 && !!a1 && up1.json?.data?.mimeType === 'image/png',
  `status=${up1.status} mime=${up1.json?.data?.mimeType}`,
)
const up2 = await upload(N1, `ui73-loose-${stamp}.png`, makePng('loose'))
const a2 = up2.json?.data?.uid
step('上传第二个附件（内容不同，不会被 sha256 去重合并）', up2.status === 201 && !!a2 && a2 !== a1, `a2=${a2}`)

const st1 = await stats()
step(
  '`/stats` 的计数与占用同步增加（**不是**按第一页求和）',
  st1?.count === (st0?.count ?? 0) + 2 && st1.totalBytes > (st0?.totalBytes ?? 0),
  `count ${st0?.count}→${st1?.count}`,
)

// 只把 a1 写进正文，a2 保持"上传了但没插进正文"。
const put1 = await putContent(N1, `UI73 正文引用 ${stamp}`, `# 引用判据\n\n![图](/api/attachments/${a1}/content)\n`)
step('前置：笔记正文里写入 a1 的引用', put1.status < 300, `status=${put1.status}`)

// ── ② 删除守卫：被引用的拦、没被引用的放行 ─────────────────────────────
const del1 = await api('DELETE', `/api/attachments/${a1}`)
const code1 = del1.json?.error?.code
const msg1 = del1.json?.error?.message ?? ''
step(
  '正文仍引用 → 409 ATTACHMENT_IN_USE（不是静默删掉）',
  del1.status === 409 && code1 === 'ATTACHMENT_IN_USE',
  `status=${del1.status} code=${code1}`,
)
step(
  '409 的文案说明"被几篇正文引用 + 删了会怎样"（用户能判断后果）',
  /正文引用/.test(msg1) && /显示不出来/.test(msg1) && /30\s*天/.test(msg1),
  msg1.slice(0, 80),
)
const a1AfterBlocked = (await api('GET', `/api/attachments/${a1}/content`)).status
step('被拦下的那次 DELETE 没有副作用（附件仍可读取）', a1AfterBlocked === 200, `content=${a1AfterBlocked}`)

const del2 = await api('DELETE', `/api/attachments/${a2}`)
step(
  '没被正文引用的附件不拦（守卫看正文/封面，不看 noteUid —— 否则是误报）',
  del2.status === 204,
  `status=${del2.status}`,
)
const orA = await orphans()
step(
  '它进了待清理队列，物理文件**还在**（30 天宽限内可恢复）',
  (orA?.count ?? 0) === (or0?.count ?? 0) + 1 && (await contentStatus(a2)) === 200,
  `queue=${orA?.count} content=${await contentStatus(a2)}`,
)

// ── ③ force 放行 + 恢复关联 ────────────────────────────────────────────
const del3 = await api('DELETE', `/api/attachments/${a1}?force=1`)
step('`?force=1` 越过引用检查（用户知情后的选择）', del3.status === 204, `status=${del3.status}`)
const orB = await orphans()
step(
  '它同样落在待清理队列里，`orphanedAt` 非空',
  (orB?.items ?? []).some((x) => x.uid === a1 && !!x.orphanedAt),
  `queue=${orB?.count}`,
)
const rest = await api('POST', `/api/attachments/${a1}/restore`, { noteUid: N1 })
const restRow = (await api('GET', '/api/attachments?limit=200')).json?.data?.find((x) => x.uid === a1)
step(
  '恢复关联（5.2.2）后回到"已被笔记引用"，不再是待清理',
  rest.status < 300 && !!restRow && restRow.orphanedAt === null && restRow.noteUid === N1,
  `status=${rest.status} orphanedAt=${JSON.stringify(restRow?.orphanedAt)}`,
)

// ── ④ 笔记的一生：软删 → 彻底删除 ─────────────────────────────────────
const N2 = await mkNote(`UI73 生命周期 ${stamp}`, '# 待写入\n')
const up3 = await upload(N2, `ui73-life-${stamp}.png`, makePng('life'))
const a3 = up3.json?.data?.uid
await putContent(N2, `UI73 生命周期 ${stamp}`, `# 生命周期\n\n![图](/api/attachments/${a3}/content)\n`)
step('前置：第二个笔记 + 它自己的附件', !!a3 && up3.status === 201, `a3=${a3}`)

const orphanBeforeTrash = (await orphans())?.count ?? 0
const tr = await api('PUT', `/api/notes/${N2}/trash`)
const liveAfterTrash = (await api('GET', '/api/attachments?limit=200')).json?.data?.find((x) => x.uid === a3)
step(
  '笔记移入回收站（软删）→ 附件**仍是活的**（笔记还能恢复，图不能先没了）',
  tr.status < 300 && !!liveAfterTrash && liveAfterTrash.orphanedAt === null,
  `trash=${tr.status} orphanedAt=${JSON.stringify(liveAfterTrash?.orphanedAt)}`,
)
step(
  '软删不进待清理队列（数量不变）',
  ((await orphans())?.count ?? 0) === orphanBeforeTrash,
  `before=${orphanBeforeTrash} after=${(await orphans())?.count}`,
)
step('回收站里的笔记，其附件内容仍返回 200', (await contentStatus(a3)) === 200)

const perm = await api('DELETE', `/api/notes/${N2}/permanent`)
const orphanRow = ((await orphans())?.items ?? []).find((x) => x.uid === a3)
step(
  '彻底删除 → 附件进待清理队列，`noteUid` 置空、`orphanedAt` 写入',
  perm.status < 300 && !!orphanRow &&
    (await api('GET', '/api/attachments?limit=200')).json?.data?.find((x) => x.uid === a3)?.noteUid === null,
  `perm=${perm.status} inQueue=${!!orphanRow}`,
)
step(
  '宽限期内内容端点仍 200（否则"可恢复"是空话）',
  (await contentStatus(a3)) === 200,
)
const diskBeforePurge = findOnDisk(a3)
step(
  '宽限期内磁盘文件仍在（没收走）',
  DATA_DIR ? typeof diskBeforePurge === 'string' && !diskBeforePurge.startsWith('NO_') : true,
  DATA_DIR ? String(diskBeforePurge) : '（未传 --data，跳过磁盘判据）',
)

// ── ⑤ 立即清理：只清孤儿 ──────────────────────────────────────────────
const purge = await api('DELETE', '/api/attachments/orphans')
step(
  '立即清理返回真实结果（deleted / freedBytes 来自实际删除）',
  purge.status < 300 && (purge.json?.data?.deleted ?? 0) >= 2 && (purge.json?.data?.freedBytes ?? 0) > 0,
  JSON.stringify(purge.json?.data),
)
step('清理后待清理队列归零', ((await orphans())?.count ?? 0) === 0)
step('被清理的附件内容 404（库行与物理文件都没了）', (await contentStatus(a2)) === 404 && (await contentStatus(a3)) === 404)
step('**活着的附件没被误删**（恢复关联的那一个仍 200）', (await contentStatus(a1)) === 200)
const diskAfter = findOnDisk(a3)
step(
  '物理文件真的消失（磁盘上已无 `<uid>.*`）',
  DATA_DIR ? diskAfter === null : true,
  DATA_DIR ? String(diskAfter) : '（未传 --data，跳过磁盘判据）',
)

// ── ⑥ 界面：头部数字来自 /stats，409 走二次确认 ───────────────────────
const N3 = await mkNote(`UI73 界面判据 ${stamp}`, '# 界面\n')
const F4 = `ui73-ui-${stamp}.png`
const up4 = await upload(N3, F4, makePng('ui'))
const a4 = up4.json?.data?.uid
await putContent(N3, `UI73 界面判据 ${stamp}`, `# 界面\n\n![图](/api/attachments/${a4}/content)\n`)

const stUI = await stats()
const cdp = await launch({ url: BASE, cookie: COOKIE, port: 9470, width: WIDTH, height: HEIGHT })
await cdp.setViewport(WIDTH, HEIGHT)
const ev = (s) => cdp.evalJs(s)
const ERRS = `window.__errs = []; (function(){ var oe = console.error; console.error = function(){ window.__errs.push(Array.prototype.slice.call(arguments).map(String).join(' ')); oe.apply(console, arguments) } })()`
await ev(ERRS)
await cdp.send('Page.navigate', { url: BASE + '/attachments' })
await sleep(2600)
await ev(ERRS)

const total = await ev(
  "(function(){var e=document.querySelector('.at-total');return e?(e.textContent||'').replace(/\\s+/g,' ').trim():null})()",
)
step(
  '附件页头部数字来自 `/stats`（"共 N 个" = 全库，不是第一页条数）',
  !!total && total.includes(`共 ${stUI.count} 个附件`),
  `head=${JSON.stringify(total)} want=共 ${stUI.count} 个附件`,
)

/** 真实指针点击（`el.click()` 对刚插入的节点不可靠）。 */
async function clickAt(x, y) {
  await cdp.send('Input.dispatchMouseEvent', { type: 'mouseMoved', x, y })
  await cdp.send('Input.dispatchMouseEvent', { type: 'mousePressed', x, y, button: 'left', clickCount: 1 })
  await cdp.send('Input.dispatchMouseEvent', { type: 'mouseReleased', x, y, button: 'left', clickCount: 1 })
}

/**
 * 点「全部附件」里某一行上的某个按钮。
 *
 * 必须先把行滚进视口再量坐标 —— `Input.dispatchMouseEvent` 用的是**视口坐标**，
 * 行在视口外时那次点击会落到别处，而 rect 仍然非零（"看上去点了、其实没点"）。
 */
async function clickRowAct(filename, actText) {
  const p = await ev(`(function(){
    var sec = document.querySelector('.at-section[aria-label="全部附件"]');
    if (!sec) return null;
    var rows = Array.prototype.slice.call(sec.querySelectorAll('.at-row'));
    var row = rows.filter(function(r){
      var n = r.querySelector('.at-name');
      return n && (n.textContent || '').trim() === ${JSON.stringify(filename)};
    })[0];
    if (!row) return null;
    row.scrollIntoView({ block: 'center' });
    var btns = Array.prototype.slice.call(row.querySelectorAll('.at-act'));
    var b = btns.filter(function(x){ return (x.textContent||'').trim() === ${JSON.stringify(actText)} })[0];
    if (!b) return null;
    var r = b.getBoundingClientRect();
    if (!(r.width > 0 && r.height > 0)) return null;
    return { x: r.left + r.width / 2, y: r.top + r.height / 2 };
  })()`)
  if (!p) return false
  await sleep(260)
  // 滚动落定后坐标可能已变，重新量一次（`scrollIntoView` 与量取之间隔了一帧）。
  const p2 = await ev(`(function(){
    var sec = document.querySelector('.at-section[aria-label="全部附件"]');
    if (!sec) return null;
    var row = Array.prototype.slice.call(sec.querySelectorAll('.at-row')).filter(function(r){
      var n = r.querySelector('.at-name');
      return n && (n.textContent || '').trim() === ${JSON.stringify(filename)};
    })[0];
    if (!row) return null;
    var b = Array.prototype.slice.call(row.querySelectorAll('.at-act')).filter(function(x){
      return (x.textContent||'').trim() === ${JSON.stringify(actText)};
    })[0];
    if (!b) return null;
    var r = b.getBoundingClientRect();
    if (!(r.width > 0 && r.height > 0)) return null;
    return { x: r.left + r.width / 2, y: r.top + r.height / 2 };
  })()`)
  const t = p2 ?? p
  await clickAt(t.x, t.y)
  return true
}

step('在「全部附件」里找到刚上传的那一行', !!(await ev(`(function(){
  var sec = document.querySelector('.at-section[aria-label="全部附件"]');
  if (!sec) return false;
  return Array.prototype.slice.call(sec.querySelectorAll('.at-name')).some(function(n){
    return (n.textContent || '').trim() === ${JSON.stringify(F4)};
  });
})()`)))
step('点这一行的「移入待清理」（正文仍引用 → 服务端会回 409）', await clickRowAct(F4, '移入待清理'))
await sleep(900)

const dlg = await ev(`(function(){
  var b = document.querySelector('.cd-box');
  if (!b) return null;
  var d = b.querySelector('.cd-detail');
  var c = b.querySelector('.cd-btn.is-danger');
  var cancel = b.querySelector('.cd-btn:not(.is-danger)');
  return {
    title: (b.querySelector('.cd-title')?.textContent || '').trim(),
    detail: (d?.textContent || '').replace(/\\s+/g, ' ').trim(),
    confirm: (c?.textContent || '').trim(),
    cancel: (cancel?.textContent || '').trim(),
    focus: (document.activeElement?.textContent || '').trim()
  };
})()`)
step(
  '收到 409 后弹的是**二次确认**，文案原样带出服务端那句后果说明',
  !!dlg && /正文引用/.test(dlg.detail) && /显示不出来/.test(dlg.detail),
  JSON.stringify(dlg)?.slice(0, 200),
)
step(
  '破坏性动作的默认焦点落在「取消」（4.12）',
  !!dlg && dlg.focus === '取消' && dlg.cancel === '取消',
  `focus=${JSON.stringify(dlg?.focus)}`,
)

// 先取消 → 附件必须还在（确认框不是走过场）。
const cancelPt = await ev(`(function(){
  var b = document.querySelector('.cd-box .cd-btn:not(.is-danger)');
  if (!b) return null;
  var r = b.getBoundingClientRect();
  return { x: r.left + r.width / 2, y: r.top + r.height / 2 };
})()`)
if (cancelPt) await clickAt(cancelPt.x, cancelPt.y)
await sleep(700)
step('点「取消」后对话框关闭，附件没有被标记（确认框不是走过场）',
  !(await ev("!!document.querySelector('.cd-box')")) && (await contentStatus(a4)) === 200)

step('再点一次「移入待清理」', await clickRowAct(F4, '移入待清理'))
await sleep(900)
const confPt = await ev(`(function(){
  var b = document.querySelector('.cd-box .cd-btn.is-danger');
  if (!b) return null;
  var r = b.getBoundingClientRect();
  return { x: r.left + r.width / 2, y: r.top + r.height / 2 };
})()`)
if (confPt) await clickAt(confPt.x, confPt.y)
await sleep(1400)
const uiQueue = await orphans()
step(
  '确认后服务端真的把它移进待清理（`force=1` 生效，DOM 自证不算）',
  (uiQueue?.items ?? []).some((x) => x.uid === a4),
  `queue=${uiQueue?.count}`,
)
const headAfter = await ev(
  "(function(){var e=document.querySelector('.at-total');return e?(e.textContent||'').replace(/\\s+/g,' ').trim():null})()",
)
step(
  '头部"待清理 N 个"跟着刷新（同一次操作不留旧数字）',
  !!headAfter && headAfter.includes(`待清理 ${uiQueue?.count} 个`),
  `head=${JSON.stringify(headAfter)}`,
)

const errs = await ev('window.__errs || []')
step('全程无 console.error', Array.isArray(errs) && errs.length === 0, JSON.stringify(errs).slice(0, 300))

await cdp.close()

// ── 收尾：清掉本脚本造出来的孤儿，别把临时库留给下一轮 ────────────────
await api('DELETE', '/api/attachments/orphans')
await api('DELETE', `/api/notes/${N1}/permanent`)
await api('DELETE', `/api/notes/${N3}/permanent`)

const fail = results.filter((r) => !r.ok).length
console.log(`\n附件生命周期 + 删除引用守卫（第七十三轮）：${results.length - fail}/${results.length} 通过`)
process.exit(fail === 0 ? 0 : 1)
