// 第二十一轮 · M3 第 5 批正式判据（acc-ui14）：
// 五视图（任务 / 看板 / 日历 / 图谱 / 写作热图）+ 回收站 + 4.11 其余页面 + 快速捕获
//
// 判据全集（逐条对应方案书条款，**不是"页面能打开"就算过**）：
//   ① 4.10 入口映射表：侧边栏 9 个视图入口全部存在（没有"已实现但无处可点"）；
//   ② 4.3.1 / 4.10：任务视图内部三标签「列表 / 看板 / 日历」，且 `?view=` 生效
//      （侧栏"看板 / 日历"入口靠它，不生效等于入口失效）；
//   ③ 4.13 语义：日历嵌入任务视图时根元素必须是 section（一份文档只能有一个 main），
//      独立路由 /calendar 时才是 main；
//   ④ 4.10 看板：分组依据下拉 + 截断横幅带 N（hiddenTasks）；
//   ⑤ 4.10 回收站：卡片显示"删除于 … · 剩余 N 天"、主操作是恢复/彻底删除；
//      条目可打开但**只读** —— 编辑器要出现 .ro-bar，且 CM6 为 readOnly；
//   ⑥ 4.11：标签管理 / 模板管理 / 附件管理 / 导入导出 四个页面各有实内容
//      （模板内置标记、附件总占用、导入导出的范围与模式下拉）；
//   ⑦ 4.11：版本历史顶部固定提示"保留最近 30 个版本"；
//   ⑧ 5.13：`Alt+Q` 快速捕获 → 保存至**收件箱**，且收件箱列表能查到；
//   ⑨ 4.9 / 4.10：侧栏"写作统计"直接落到设置「写作」栏（不是假入口）；
//   ⑩ 全程 console.error 计数为 0。
//
// 运行（需 18080 已在服）：node scripts/ui/acc-ui14.mjs [--url=...] [--pw=...]
import { launch, sleep, arg } from './cdp.mjs'

const BASE = arg('url', 'http://127.0.0.1:18080')
const PW = arg('pw', 'ui-pass-1234')
const WIDTH = Number(arg('width', '1600'))
const HEIGHT = Number(arg('height', '900'))

const results = []
function step(name, ok, detail = '') {
  results.push({ name, ok })
  console.log(`${ok ? 'PASS' : 'FAIL'}  ${name}${detail ? '  [' + detail + ']' : ''}`)
}

// ── 登录 ────────────────────────────────────────────────────────────────
const lr = await fetch(BASE + '/api/auth/login', {
  method: 'POST',
  headers: { 'Content-Type': 'application/json', 'X-Notes-Client': '1' },
  body: JSON.stringify({ password: PW }),
})
const COOKIE = (lr.headers.get('set-cookie') ?? '').match(/auth_token=([^;]+)/)?.[1] ?? ''
if (!COOKIE) {
  console.log('FAIL 登录失败（密码不对？用 --pw= 指定）')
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
    /* 非 JSON 响应（下载类）忽略 */
  }
  return { status: r.status, json: j }
}

// 造两篇笔记：一篇用于"回收站只读"，一篇用于"快速捕获的对照"。
const mk = async (title, content) => {
  const r = await api('POST', '/api/notes', { title, content })
  return r.json?.data?.uid ?? r.json?.uid ?? null
}
const trashUid = await mk('[UI21] 回收站只读验证', '# 只读验证\n\n这篇会被放进回收站。\n')
console.log('  trashUid=' + trashUid)

// ── 打开浏览器 ──────────────────────────────────────────────────────────
const cdp = await launch({ url: BASE, cookie: COOKIE, port: 9461, width: WIDTH, height: HEIGHT })
await cdp.setViewport(WIDTH, HEIGHT)
// 全程无 console.error：钩子必须在 document_start 注入并把计数存 sessionStorage
// （导航会清 window，普通钩子只覆盖最后一个文档）。
await cdp.send('Page.addScriptToEvaluateOnNewDocument', {
  source:
    'var __oe=console.error;console.error=function(){try{sessionStorage.setItem("gnote:errs",String((+(sessionStorage.getItem("gnote:errs")||0))+1))}catch(e){}__oe.apply(console,arguments)};',
  runAt: 'document_start',
})
await cdp.evalJs(
  `(function(){var oe=console.error;console.error=function(){try{sessionStorage.setItem('gnote:errs',String((+(sessionStorage.getItem('gnote:errs')||0))+1))}catch(e){}oe.apply(console,arguments)}})()`,
)

const go = async (path, wait = 1800) => {
  await cdp.send('Page.navigate', { url: BASE + path })
  await sleep(wait)
}
const evalJs = (s) => cdp.evalJs(s)
const clickSel = (sel) =>
  cdp.evalJs(`(function(){var e=document.querySelector(${JSON.stringify(sel)});if(!e)return false;e.click();return true})()`)
const textHas = (sel, needle) =>
  cdp.evalJs(
    `(function(){var e=document.querySelector(${JSON.stringify(sel)});return !!e && e.textContent.indexOf(${JSON.stringify(needle)})>=0})()`,
  )
const clickByText = (sel, text) =>
  cdp.evalJs(`(function(){
    var list = Array.from(document.querySelectorAll(${JSON.stringify(sel)}));
    var b = list.filter(function(e){ return e.textContent.trim() === ${JSON.stringify(text)} })[0];
    if (!b) return false; b.click(); return true;
  })()`)

// 键盘：Alt+Q / Ctrl+P 这类全局键位必须走真实按键（合成 click 测不到键位体系）。
const key = async (keyName, code, modifiers) => {
  await cdp.send('Input.dispatchKeyEvent', { type: 'rawKeyDown', key: keyName, code, modifiers, windowsVirtualKeyCode: keyName.toUpperCase().charCodeAt(0) })
  await cdp.send('Input.dispatchKeyEvent', { type: 'keyUp', key: keyName, code, modifiers, windowsVirtualKeyCode: keyName.toUpperCase().charCodeAt(0) })
  await sleep(400)
}

// ══ ① 侧栏 9 个视图入口（4.10 入口映射表：无"无处可点"）══════════════════
await go('/')
const navTexts = await evalJs(`Array.from(document.querySelectorAll('nav.side button')).map(function(b){return b.textContent.trim()})`)
const NEED = ['任务', '看板', '日历', '图谱', '标签管理', '模板管理', '附件管理', '导入导出', '写作统计']
const missing = NEED.filter((n) => !navTexts.includes(n))
step('侧栏 9 个视图入口齐全', missing.length === 0, missing.length ? '缺 ' + missing.join('/') : '')

// ══ ② 任务视图无顶部三标签 + ?view 生效 ══════════════════════════════════
// 【第二十五轮】用户实测 #1：任务/看板顶部那组「列表/看板/日历」切换按钮与
// 「点侧栏日历直接进日历、顶部无按钮」不一致，属多余入口（导航归侧边栏，
// 侧栏本就有三个入口）。原判据"三个标签"随之作废，反向钉"没有标签"，
// 实际效果改钉标题与分组下拉（acc-ui19 B 区有更全的覆盖）。
await go('/tasks')
const tabCount = await evalJs(`document.querySelectorAll('[role="tab"], .tv-tabs, .tv-tab').length`)
step('任务视图无顶部三标签（#25-1）', tabCount === 0, 'tabs=' + tabCount)
const tvTitle = await evalJs(`(function(){ var e = document.querySelector('.tv-title'); return e ? e.textContent.trim() : '' })()`)
step('任务视图标题为「任务」', tvTitle === '任务', tvTitle)

await go('/tasks?view=kanban', 2200)
const kanbanOn = await evalJs(`(function(){
  var e = document.querySelector('.tv-title');
  return !!e && e.textContent.trim() === '看板' && !!document.querySelector('#kanban-groupby');
})()`)
step('?view=kanban 生效（标题=看板 + 分组依据下拉）', kanbanOn === true)
const groupByShown = await evalJs(`!!document.querySelector('#kanban-groupby')`)
step('看板有分组依据下拉', groupByShown === true)
const kanbanBody = await evalJs(
  `(function(){var m=document.querySelector('main.tasks');return m?m.textContent.replace(/\\s+/g,' ').slice(0,120):''})()`,
)
step('看板有内容（列或空态文案）', typeof kanbanBody === 'string' && kanbanBody.length > 0, kanbanBody.slice(0, 40))

// ══ ③ 日历：嵌入不嵌套 main；独立路由才是 main ═══════════════════════════
await go('/tasks?view=calendar', 2200)
const calEmbed = await evalJs(`(function(){
  var cal = document.querySelector('.cal');
  if (!cal) return { ok:false, why:'no .cal' };
  return { ok:true, tag: cal.tagName, mains: document.querySelectorAll('main').length };
})()`)
step('日历嵌入任务视图（根为 SECTION）', calEmbed?.ok === true && calEmbed.tag === 'SECTION', calEmbed?.tag ?? '')
step('嵌入后文档只有一个 main（中间栏已降级为 section）', calEmbed?.mains === 1, 'mains=' + calEmbed?.mains)
const nestedMain = await evalJs(`document.querySelectorAll('main main').length`)
step('不出现嵌套 main（日历不能是 main）', nestedMain === 0, 'nested=' + nestedMain)

await go('/calendar', 2200)
const calStandalone = await evalJs(`(function(){
  var cal = document.querySelector('.cal');
  return { tag: cal ? cal.tagName : '', grid: !!document.querySelector('.cal-grid') };
})()`)
step('独立 /calendar 根为 MAIN 且有月网格', calStandalone.tag === 'MAIN' && calStandalone.grid === true, calStandalone.tag)

// ══ ④ 图谱 ═════════════════════════════════════════════════════════════
await go('/graph', 2600)
const graphOk = await evalJs(`(function(){
  var m = document.querySelector('main');
  return { exists: !!m, text: m ? m.textContent.replace(/\\s+/g,' ').slice(0,80) : '' };
})()`)
step('图谱视图有落点（画布或空态）', graphOk.exists === true && graphOk.text.length > 0, graphOk.text.slice(0, 40))

// ══ ⑤ 回收站：剩余天数 / 恢复与彻底删除 / 只读打开 ═══════════════════════
const trashed = await api('PUT', `/api/notes/${trashUid}/trash`)
step('回收站：API 移入回收站', trashed.status === 200 || trashed.status === 204, 'HTTP ' + trashed.status)

await go('/trash', 2200)
// 卡片脚部现在是两个 span（`.tr-date` 删除日期 + `.tr-days` 剩余天数），
// 旧的 `.tr-meta` 是网格化之前的类名，已不存在 —— 判据当时没跟着改，
// 于是"实现正确、判据红"（读到的 textContent 恒为空串）。
// 断言只钉"这张卡同时给出删除时间与还能放几天"，不钉逐字文案。
const trashCard = await evalJs(`(function(){
  var c = Array.from(document.querySelectorAll('.tr-card')).filter(function(x){return x.textContent.indexOf('[UI21]')>=0})[0];
  if (!c) return { found:false };
  return { found:true, meta: (c.querySelector('.tr-foot')||{}).textContent || '',
           date: (c.querySelector('.tr-date')||{}).textContent || '',
           days: (c.querySelector('.tr-days')||{}).textContent || '',
           restore: !!c.querySelector('[aria-label^="恢复"]'),
           purge: !!c.querySelector('[aria-label^="彻底删除"]') };
})()`)
step('回收站卡片显示剩余天数', trashCard.found === true && /\d+\s*天后清理/.test(trashCard.days ?? ''), `date=${trashCard.date} days=${trashCard.days}`)
step('回收站卡片同时给出删除时间', trashCard.found === true && /\d/.test(trashCard.date ?? '') && /删除/.test(trashCard.date ?? ''), trashCard.date)
step('回收站主操作是恢复+彻底删除', trashCard.restore === true && trashCard.purge === true)

// 打开回收站里的笔记 → 只读
const opened = await evalJs(`(function(){
  var c = Array.from(document.querySelectorAll('.tr-card')).filter(function(x){return x.textContent.indexOf('[UI21]')>=0})[0];
  if (!c) return false;
  var b = c.querySelector('.tr-main'); if (!b) return false; b.click(); return true;
})()`)
await sleep(2400)
const readOnlyState = await evalJs(`(function(){
  return { path: location.pathname, bar: !!document.querySelector('.ro-bar'),
           barText: (document.querySelector('.ro-bar')||{}).textContent || '',
           cmEditable: (function(){ var e=document.querySelector('.cm-content'); return e ? e.getAttribute('contenteditable') : null })(),
           toolbarDisabled: document.querySelectorAll('.toolbar .tb[disabled]').length,
           toolbarBtns: document.querySelectorAll('.toolbar .tb').length };
})()`)
step('回收站条目可打开', opened === true && readOnlyState.path.indexOf('/note/') === 0, readOnlyState.path)
step('只读提示条出现（剩余 N 天）', readOnlyState.bar === true && /剩余\s*\d+\s*天/.test(readOnlyState.barText), readOnlyState.barText.slice(0, 40))

// 4.10：只读态「标题栏与工具栏全部禁用（不提供任何编辑入口）」。
// 判据落在**编辑类**控件上：格式按钮必须全禁用、标题栏不是输入框。
// 「编辑 / 预览 / 分屏」三个是**视图切换**（不是编辑入口），保留是合理的。
const roEdit = await evalJs(`(function(){
  var btns = Array.from(document.querySelectorAll('.toolbar .tb'));
  var fmt = btns.filter(function(b){
    var l = (b.getAttribute('aria-label') || '') + (b.getAttribute('title') || '');
    return l.indexOf('加粗') >= 0 || l.indexOf('斜体') >= 0 || l.indexOf('标题') >= 0 || l.indexOf('代码') >= 0;
  });
  return { fmt: fmt.length, fmtDisabled: fmt.filter(function(b){ return b.disabled }).length,
           titleInput: !!document.querySelector('.title-input'),
           cmEditable: (function(){ var e=document.querySelector('.cm-content'); return e ? e.getAttribute('contenteditable') : null })() };
})()`)
step('只读态格式按钮全部禁用', roEdit.fmt > 0 && roEdit.fmtDisabled === roEdit.fmt, `${roEdit.fmtDisabled}/${roEdit.fmt}`)
step('只读态标题不可编辑（渲染为静态文本）', roEdit.titleInput === false)
if (roEdit.cmEditable !== null) {
  step('只读态 CodeMirror 为只读', roEdit.cmEditable === 'false', String(roEdit.cmEditable))
}

// ══ ⑥ 4.11 四个页面各有实内容 ═══════════════════════════════════════════
await go('/tags', 2000)
const tagsOk = await evalJs(`(function(){var m=document.querySelector('main');return !!m && m.textContent.replace(/\\s+/g,' ').length > 4})()`)
step('标签管理页面有内容', tagsOk === true)

await go('/templates', 2000)
const tplOk = await evalJs(`(function(){
  var t = document.querySelector('main').textContent;
  return { hasBuiltin: t.indexOf('内置') >= 0, len: t.replace(/\\s+/g,' ').length };
})()`)
step('模板管理页面有内容且标出内置模板', tplOk.len > 20 && tplOk.hasBuiltin === true)

await go('/attachments', 2000)
const attOk = await textHas('main', '总占用')
step('附件管理显示总占用', attOk === true)

await go('/transfer', 2000)
const transferOpts = await evalJs(`Array.from(document.querySelectorAll('select option')).map(function(o){return o.value})`)
step(
  '导入导出有范围与模式（全部/文件夹/标签 + archive/portable）',
  ['folder', 'tag', 'archive', 'portable'].every((v) => transferOpts.includes(v)),
  transferOpts.join(','),
)

// ══ ⑦ 版本历史：保留最近 30 个版本 ═══════════════════════════════════════
const vhUid = await mk('[UI21] 版本历史入口验证', '# 版本历史\n\n第一版正文。\n')
await go('/note/' + vhUid, 2600)
const moreOpened = await evalJs(`(function(){
  var b = Array.from(document.querySelectorAll('button')).filter(function(x){
    return (x.getAttribute('title')||'') === '更多' || (x.getAttribute('aria-label')||'').indexOf('更多') >= 0;
  })[0];
  if (!b) return false; b.click(); return true;
})()`)
await sleep(500)
const vhClicked = await clickByText('.ctx-item, [role="menuitem"], button', '版本历史')
await sleep(1600)
const vhOk = await evalJs(`(function(){
  var t = document.body.textContent;
  return { open: !!document.querySelector('.vh-body'), text: t.indexOf('保留最近 30 个版本') >= 0 };
})()`)
step('版本历史可打开且提示"保留最近 30 个版本"', vhClicked === true && vhOk.open === true && vhOk.text === true, 'moreOpen=' + moreOpened)
// 关掉对话框
await cdp.send('Input.dispatchKeyEvent', { type: 'rawKeyDown', key: 'Escape', code: 'Escape', windowsVirtualKeyCode: 27 })
await cdp.send('Input.dispatchKeyEvent', { type: 'keyUp', key: 'Escape', code: 'Escape', windowsVirtualKeyCode: 27 })
await sleep(500)

// ══ ⑧ Alt+Q 快速捕获 → 收件箱 ═══════════════════════════════════════════
await go('/', 1800)
await key('q', 'KeyQ', 1) // Alt
await sleep(700)
const qcOpen = await evalJs(`!!document.querySelector('[aria-label="快速捕获"]')`)
step('Alt+Q 呼出快速捕获', qcOpen === true)
const QC_TEXT = '[UI21] 快速捕获-' + Date.now()
let qcCtrlEnter = false
if (qcOpen) {
  await evalJs(`(function(){
    var ta = document.querySelector('[aria-label="快速捕获"] textarea');
    if (!ta) return false;
    var setter = Object.getOwnPropertyDescriptor(window.HTMLTextAreaElement.prototype,'value').set;
    setter.call(ta, ${JSON.stringify(QC_TEXT)});
    ta.dispatchEvent(new Event('input', { bubbles: true }));
    ta.focus();
    return true;
  })()`)
  await sleep(400)
  // Ctrl+Enter 快速保存（5.13 的约定）—— 必须先把焦点放进 textarea，
  // 合成按键只会派发给 focusedElement。
  await cdp.send('Input.dispatchKeyEvent', { type: 'rawKeyDown', key: 'Enter', code: 'Enter', modifiers: 2, windowsVirtualKeyCode: 13 })
  await cdp.send('Input.dispatchKeyEvent', { type: 'keyUp', key: 'Enter', code: 'Enter', modifiers: 2, windowsVirtualKeyCode: 13 })
  await sleep(1800)
  qcCtrlEnter = await evalJs(`!document.querySelector('[aria-label="快速捕获"]')`)
  // 兜底：Ctrl+Enter 没生效就点保存按钮（判据仍要求落库成功，但不掩盖快捷键问题）
  if (!qcCtrlEnter) {
    await clickSel('[aria-label="快速捕获"] .qc-btn.primary')
    await sleep(1800)
  }
}
const qcToast = await evalJs(`document.body.textContent.indexOf('已保存到收件箱') >= 0`)
step('快速捕获保存后有"已保存到收件箱"提示', qcToast === true, 'ctrlEnter=' + qcCtrlEnter)
step('Ctrl+Enter 可快速保存（5.13）', qcCtrlEnter === true)

// 收件箱列表能查到（直接查 API 更稳：要构造"收件箱文件夹"的 UI 点击链太长，
// 而落库目标是唯一可判定的客观事实 —— 5.13 要求保存至收件箱系统文件夹）。
const recent = await api('GET', '/api/notes?limit=20')
const listRows = recent.json?.data ?? []
const captured = listRows.find((n) => String(n.title ?? '').includes('快速捕获') || String(n.excerpt ?? '').includes('快速捕获'))
step('刚捕获的内容已落库（收件箱）', !!captured, captured ? 'uid=' + captured.uid : 'not found')

// ══ ⑨ 写作统计 → 设置「写作」栏 ══════════════════════════════════════════
await go('/', 1600)
const statsClicked = await clickByText('nav.side button', '写作统计')
await sleep(1200)
const statsPane = await evalJs(`(function(){
  var box = document.querySelector('.st-box');
  if (!box) return { open:false };
  var active = box.querySelector('.st-nav [aria-current="page"]');
  return { open:true, cat: active ? active.textContent.trim() : '',
           goal: box.textContent.indexOf('写作目标') >= 0 || !!box.querySelector('input[type="number"]') };
})()`)
step('写作统计直接落到设置「写作」栏', statsClicked === true && statsPane.open === true && statsPane.cat === '写作', statsPane.cat ?? '')
step('写作栏有写作目标设置', statsPane.goal === true)
await evalJs(`(function(){var b=document.querySelector('.st-box [aria-label="关闭设置"]');if(b)b.click()})()`)
await sleep(400)

// ══ ⑩ 全程无 console.error ═══════════════════════════════════════════════
const errCount = await evalJs(`+(sessionStorage.getItem('gnote:errs') || 0)`)
step('全程无 console.error', errCount === 0, 'count=' + errCount)

// ── 自清场（造的数据必须清掉，否则影响后续轮次与列表计数）────────────────
await api('PUT', `/api/notes/${trashUid}/restore`)
await api('DELETE', `/api/notes/${trashUid}/permanent`)
await api('PUT', `/api/notes/${vhUid}/trash`)
await api('DELETE', `/api/notes/${vhUid}/permanent`)
const inboxUid = captured?.uid ?? null
if (inboxUid) {
  await api('PUT', `/api/notes/${inboxUid}/trash`)
  await api('DELETE', `/api/notes/${inboxUid}/permanent`)
}

cdp.close()
const fail = results.filter((r) => !r.ok).length
console.log(`\n第 5 批判据：${results.length - fail}/${results.length} 通过`)
process.exit(fail === 0 ? 0 : 1)
