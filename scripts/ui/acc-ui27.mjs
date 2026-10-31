// 第四十一轮 · 专项判据（acc-ui27）：**导入体验 / 创建入口 / 排序按视图记忆 /
// 每日笔记的回顾结构**
//
// 来历：第四十一轮用户实测报了六件事，其中四件在界面上、可用 DOM 直接钉住：
//   ① "选择文件后只提示选了 1 个文件，连文件名都不显示" → 导入页要有**清单**
//      （相对路径 + 体积 + 可移除），且"导入到哪儿"要在主按钮上写清；
//   ② "全部笔记点击后，第二栏不要有创建按钮" → 聚合视图不给新建 / 从模板；
//   ③ "排序是不是基于视图？不同视图各不冲突" → 排序键**按视图记忆**
//      （「工作」里选手动、切「全部」再切回，「工作」仍是手动）；
//   ④ "每日笔记第二栏平铺全部合理吗" → 按月分组（可折叠）+ 顶部「往年今天」。
//
// 判据（全部 DOM / 接口实测，不读源码）：
//   1. 进入每日笔记：出现月分组标题，且分组数 = 不同月份数
//   2. 点月标题 → 该月卡片收起；再点 → 恢复（折叠是可见的、可逆的）
//   3. 顶部出现「往年今天」，含**往年**那一条（同年那条不重复出现）
//   4. 点往年今天的一条 → 真的跳到那篇笔记
//   5. 全部笔记：没有「新建」「从模板」（`.list-new` / `.list-tpl` 均为 0）
//   6. 文件夹视图：这两枚按钮**都在**（创建属于容器）
//   7. 排序记忆：文件夹里选「手动排序」→ 切「全部笔记」（仍是默认）→ 切回
//      文件夹（**还是手动排序**）
//   8. 导入页：有「导入到」选择器且默认收件箱、主按钮文案点明落点；
//      有选文件夹入口与文件清单容器
//   9. 全程无 console.error
//
// 前提：服务已在服（`ACC_PORT`，默认 18081；DATA_DIR/PORT/COOKIE_SECURE/
//       ADMIN_INITIAL_PASSWORD 起的那只），且 `npm run build` 已重编进二进制。
// 用法：node scripts/ui/acc-ui27.mjs
import { launch, sleep } from './cdp.mjs'
import { mkdirSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'

const BASE = 'http://127.0.0.1:' + (process.env.ACC_PORT ?? '18081')
const PW = 'ui-pass-1234'
const WIDTH = 1600
const HEIGHT = 900
const TAG = '[UI41]'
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
const un = (r) => r?.data ?? r

// ── 造数据 ────────────────────────────────────────────────────────────
// ① 每日笔记：今天 / 去年同一天 / 两个更早的月份 —— 覆盖"月分组"与"往年今天"。
const todayNote = un(
  await fetch(BASE + '/api/daily-notes/today', { method: 'POST', headers: H }).then((r) => r.json()),
)
const TODAY = String(todayNote.title || '').trim() // 每日笔记的标题就是日期
if (!/^\d{4}-\d{2}-\d{2}$/.test(TODAY)) {
  console.log('FAIL 取不到今天日期，title=' + JSON.stringify(todayNote.title))
  process.exit(1)
}
const [YY, MM, DD] = TODAY.split('-')
const PREV_YEAR_DATE = `${Number(YY) - 1}-${MM}-${DD}`
async function makeDaily(date, body) {
  const r = await fetch(`${BASE}/api/daily-notes/${date}`, { method: 'POST', headers: H })
  const n = un(await r.json())
  if (n?.uid) {
    await fetch(`${BASE}/api/notes/${n.uid}`, {
      method: 'PUT',
      headers: H,
      body: JSON.stringify({ title: `${TAG} 日记 ${date}`, content: body, version: n.version }),
    })
  }
  return n
}
const prevYearNote = await makeDaily(PREV_YEAR_DATE, '去年的今天：判据数据')
// 两个更早的月份（用固定的"今天的月初减 1 个月"，避免跨年边界造出未来日期）
const mPrev1 = new Date(Date.UTC(Number(YY), Number(MM) - 2, 12))
const mPrev2 = new Date(Date.UTC(Number(YY), Number(MM) - 3, 5))
const p2 = (n) => String(n).padStart(2, '0')
for (const d of [mPrev1, mPrev2]) {
  await makeDaily(
    `${d.getUTCFullYear()}-${p2(d.getUTCMonth() + 1)}-${p2(d.getUTCDate())}`,
    '更早月份的日记，用于月分组',
  )
}

// 【第六十四轮】再铺 20 篇本月日记：光靠上面 4 篇，第二栏根本撑不出滚动条，
// 而本轮要钉的正是**滚动时吸顶标题有没有漏缝**（见下面 2b 节）。
// 只造**本年**的：`onThisDayRows()` 本来就剔除本年，不会污染"往年今天"那两条断言。
for (let day = 1; day <= 20; day += 1) {
  await makeDaily(`${YY}-${MM}-${p2(day)}`, `本月的日记 ${day} 号，用于把列表撑出滚动条`)
}

// ② 文件夹 + 两篇（创建入口与排序记忆都要用）
const folder = un(
  await fetch(BASE + '/api/folders', {
    method: 'POST',
    headers: H,
    body: JSON.stringify({ name: `${TAG} 判据夹` }),
  }).then((r) => r.json()),
)
for (let i = 1; i <= 2; i += 1) {
  await fetch(BASE + '/api/notes', {
    method: 'POST',
    headers: H,
    body: JSON.stringify({ title: `${TAG} 夹内-${i}`, content: `容器内笔记 ${i}`, folderId: folder.id }),
  })
}

// ── 起浏览器 ──────────────────────────────────────────────────────────
const cdp = await launch({ url: BASE, cookie: COOKIE, port: 9467, width: WIDTH, height: HEIGHT })
await cdp.setViewport(WIDTH, HEIGHT)
const ev = (s) => cdp.evalJs(s)
const ERRS = `window.__errs = []; (function(){ var oe = console.error; console.error = function(){ window.__errs.push(Array.prototype.slice.call(arguments).map(String).join(' ')); oe.apply(console, arguments) } })()`
await cdp.send('Page.navigate', { url: BASE + '/' })
await ev(ERRS)
await sleep(2200)

async function clickPlain(sel) {
  const r = await ev(
    "(function(){var e=document.querySelector(" +
      JSON.stringify(sel) +
      ");if(!e)return null;var b=e.getBoundingClientRect();if(b.width===0||b.height===0)return null;return {x:b.left+b.width/2,y:b.top+b.height/2}})()",
  )
  if (!r) return false
  await cdp.send('Input.dispatchMouseEvent', { type: 'mousePressed', x: r.x, y: r.y, button: 'left', clickCount: 1 })
  await cdp.send('Input.dispatchMouseEvent', { type: 'mouseReleased', x: r.x, y: r.y, button: 'left', clickCount: 1 })
  return true
}

/** 点左栏某一行（文件夹节点 / 导航项）。用 `click()`：该位置有覆盖层。 */
async function clickSideLink(text) {
  const ok = await ev(
    `(function(){var l=Array.from(document.querySelectorAll('.side-node, .side-item'));
      var h=l.filter(function(x){var t=x.querySelector('.side-text');
        return t && (t.textContent||'').trim()===${JSON.stringify(text)}})[0];
      if(!h)return false;h.click();return true})()`,
  )
  await sleep(1100)
  return ok === true
}

// 【第四十四轮】数**可见**卡片，不是数 DOM 里的卡片。
//
// 该轮把月分组的折叠从"从数组里剔掉这些行"改成"保留 DOM、加一个 display:none 的
// 类"（理由：旧实现折叠一次要销毁/重建该月全部卡片，三年的日记连续点几个月份
// 标题会明显卡）。于是 `querySelectorAll('.card').length` 折叠前后**不变** ——
// 旧断言会假红，而"收起"真正该验的是**看不见了**（`offsetParent === null` 即
// 自身或祖先 display:none），这比数节点更贴近用户看到的东西。
const cardCount = () =>
  ev(
    "Array.prototype.filter.call(document.querySelectorAll('.card:not(.card-skeleton)')," +
      'function(e){return e.offsetParent !== null}).length',
  )

const monthLabels = () =>
  ev(
    "Array.prototype.map.call(document.querySelectorAll('.daily-month .daily-month-label'),function(e){return (e.textContent||'').trim()})",
  )

/**
 * 月份标题里的**年份前缀**（跨年时才有，第六十五轮）。
 *
 * 第六十四轮曾把年份做成**第二层折叠标题**（`.daily-year`），用户实测后否掉：
 * 两个可点区域管同一片内容，用户要在"该点哪一个"上停一下。现行口径是
 * **标题自带年份** —— Apple Notes「2026年10月」/ Google Photos「October 2026」
 * 同款，重复的"10 月"靠前缀消歧，而不是靠一层父级。
 */
const yearPrefixes = () =>
  ev(
    "Array.prototype.map.call(document.querySelectorAll('.daily-month .daily-month-year'),function(e){return (e.textContent||'').trim()})",
  )

/**
 * 读当前排序菜单里**打勾**的那一项。
 *
 * 二级菜单用 hover 打开（父项同时挂 @focus 与 @click，程序化点击净效果为零）。
 * 读完按 Esc 收起，避免菜单盖住列表影响后续点击。
 *
 * 返回 `null` = 菜单没读到（**判据侧必须当失败**）：把它当"不等于手动排序"
 * 会让"菜单根本没打开"这种真 bug 变成假绿。
 */
async function checkedSort() {
  for (let attempt = 0; attempt < 2; attempt += 1) {
    if (!(await clickPlain('[aria-label="列表设置"]'))) return null
    await sleep(320)
    const parent = await ev(
      "(function(){var g=Array.from(document.querySelectorAll('.list-menu-parent'));" +
        "var h=g.filter(function(x){return (x.textContent||'').indexOf('排序方式')>=0})[0];" +
        "if(!h)return false;var b=h.getBoundingClientRect();return {x:b.left+b.width/2,y:b.top+b.height/2}})()",
    )
    if (parent) {
      await cdp.send('Input.dispatchMouseEvent', { type: 'mouseMoved', x: parent.x, y: parent.y, buttons: 0 })
      await sleep(360)
      const cur = await ev(
        "(function(){var g=Array.from(document.querySelectorAll('.list-menu-sub[aria-checked=\"true\"]'));" +
          "var h=g[0];if(!h)return null;return (h.querySelector('.mi-text')||h).textContent.trim()})()",
      )
      await ev("window.dispatchEvent(new KeyboardEvent('keydown',{key:'Escape'}))")
      await sleep(250)
      if (cur) return cur
    } else {
      // 菜单本来开着 ⇒ 这一下把它关掉了；关掉后再开一次。
      await sleep(250)
    }
  }
  return null
}

/** 切到某个排序项（悬停展开 + 点选项 + Esc 收起）。 */
async function pickSort(text) {
  if (!(await clickPlain('[aria-label="列表设置"]'))) return false
  await sleep(300)
  const parent = await ev(
    "(function(){var g=Array.from(document.querySelectorAll('.list-menu-parent'));" +
      "var h=g.filter(function(x){return (x.textContent||'').indexOf('排序方式')>=0})[0];" +
      "if(!h)return false;var b=h.getBoundingClientRect();return {x:b.left+b.width/2,y:b.top+b.height/2}})()",
  )
  if (!parent) return false
  await cdp.send('Input.dispatchMouseEvent', { type: 'mouseMoved', x: parent.x, y: parent.y, buttons: 0 })
  await sleep(350)
  const item = await ev(
    "(function(){var g=Array.from(document.querySelectorAll('.list-menu-sub'));" +
      "var h=g.filter(function(x){return (x.textContent||'').indexOf(" +
      JSON.stringify(text) +
      ")>=0})[0];if(!h)return false;var b=h.getBoundingClientRect();return {x:b.left+b.width/2,y:b.top+b.height/2}})()",
  )
  if (!item) return false
  await cdp.send('Input.dispatchMouseEvent', { type: 'mousePressed', x: item.x, y: item.y, button: 'left', clickCount: 1 })
  await cdp.send('Input.dispatchMouseEvent', { type: 'mouseReleased', x: item.x, y: item.y, button: 'left', clickCount: 1 })
  await sleep(400)
  await ev("window.dispatchEvent(new KeyboardEvent('keydown',{key:'Escape'}))")
  await sleep(300)
  return true
}

// ── 1–2 每日笔记：月分组 + 折叠 ───────────────────────────────────────
step('进入每日笔记上下文', await clickSideLink('每日笔记'))
await sleep(1400)

const labels = (await monthLabels()) ?? []
const yprefix = (await yearPrefixes()) ?? []
// 判据需要的月份：今年本月 / 去年同月 / 前两个更早的月 —— 至少 3 个不同月份
step('月分组标题已渲染（≥3 个月）', labels.length >= 3, `labels=${JSON.stringify(labels)}`)
// 【第六十五轮】回顾只有**一层折叠**（月）。跨年时的"月份重复"由标题里的
// 年份前缀解决 —— 种子数据跨了年（今年本月 + 去年同月），故每个月份标题都
// 必须带前缀，且**每一条都带**（列表随时可能从中间被滚到，只在换年时写一次
// 会让中途滚入的视口读不出年份）。
step(
  '只有一层折叠：DOM 里不存在独立的年标题',
  (await ev("document.querySelectorAll('.daily-year').length")) === 0,
)
step(
  '跨年时每个月份标题都自带「YYYY 年」前缀',
  yprefix.length === labels.length && yprefix.every((t) => /^\d{4} 年$/.test(t)),
  `prefix=${JSON.stringify(yprefix)} labels=${JSON.stringify(labels)}`,
)
// 前缀是"限定语"、月份是"内容"：靠字重差建立层次，行内读得出来。
const prefixWeight = await ev(
  "(function(){var e=document.querySelector('.daily-month-year');if(!e)return null;" +
    "var m=document.querySelector('.daily-month-label');if(!m)return null;" +
    'return {y:getComputedStyle(e).fontWeight, m:getComputedStyle(m).fontWeight}})()',
)
step(
  '年份前缀与月份标题有字重差（层次在标题内部表达）',
  prefixWeight !== null && Number(prefixWeight.y) < Number(prefixWeight.m),
  JSON.stringify(prefixWeight),
)
step(
  '月份标题文案为「M 月」（年份在前缀里，不混进月份文案）',
  labels.length > 0 && labels.every((t) => /^\d{1,2} 月$/.test(t)),
  `labels=${JSON.stringify(labels)}`,
)

const before = await cardCount()
const firstMonthCount = await ev(
  "parseInt((document.querySelector('.daily-month .daily-month-count')||{}).textContent||'0',10)",
)
const clicked = await ev(
  "(function(){var b=document.querySelector('.daily-month');if(!b)return false;b.click();return true})()",
)
await sleep(500)
const afterCollapse = await cardCount()
step(
  '点月标题 → 该月卡片收起',
  clicked === true && afterCollapse === before - firstMonthCount && firstMonthCount > 0,
  `before=${before} after=${afterCollapse} monthCount=${firstMonthCount}`,
)
await ev("(function(){var b=document.querySelector('.daily-month');if(b)b.click()})()")
await sleep(500)
const afterExpand = await cardCount()
step('再点一次 → 展开恢复（折叠可逆）', afterExpand === before, `before=${before} after=${afterExpand}`)

// ── 2b【第六十四轮 / 第六十五轮】吸顶分组标题**上方不许漏出卡片** ─────────
//
// 用户报的原话："滚动条向下滚动，列表向上移动会超出折叠按钮的上边"。
//
// 根因是 `position: sticky` 的**钳制规则**：吸顶元素被限制在自己的**包含块**
// （`.list-body` 的 content box）之内，而 `.list-body` 原本带 `padding: 12px 16px`
// —— 于是标题吸在 padding 下沿而不是容器顶边，标题上方那条 12px 的缝里会持续
// 穿过正在滚动的卡片。
//
// 判据取**几何**而不是截图比对，且只验"吸顶生效后"的位置（scrollTop = 0 时
// 标题本来就该在 first-child 的 12px margin 之下）。第六十五轮删掉年层后只剩
// 一条吸顶带：月标题顶边 == 滚动容器顶边（0 缝）。
const stuck = await ev(`(function(){
  var body = document.querySelector('.list-body');
  if(!body) return null;
  body.scrollTop = 240;
  var b = body.getBoundingClientRect();
  var months = Array.prototype.map.call(document.querySelectorAll('.daily-month'), function(e){
    return { top: e.getBoundingClientRect().top };
  });
  return { scrollTop: body.scrollTop, bodyTop: b.top, months: months };
})()`)
const bodyTop = stuck?.bodyTop ?? NaN
// 吸顶的那一枚 = 顶边最接近容器顶边的那一枚（滚到中途，被顶出去的那些 top 更小）
const monthGap = Math.min(...(stuck?.months ?? []).map((m) => Math.abs(m.top - bodyTop)))
step(
  '列表确实可滚动（前置条件，否则本节后面两条无意义）',
  (stuck?.scrollTop ?? 0) > 0,
  `scrollTop=${stuck?.scrollTop}`,
)
step(
  '吸顶的月标题顶边与滚动容器顶边**齐平**（标题上方无漏缝）',
  Number.isFinite(monthGap) && monthGap <= 1,
  `gap=${monthGap} bodyTop=${bodyTop} monthTops=${JSON.stringify((stuck?.months ?? []).map((m) => m.top))}`,
)
// 反向补一条：滚动中不许有卡片画在吸顶带**上方**（漏缝的可见形态）。
const aboveBand = await ev(`(function(){
  var body = document.querySelector('.list-body');
  if(!body) return null;
  var b = body.getBoundingClientRect();
  var band = document.querySelector('.daily-month');
  if(!band) return null;
  var bandTop = band.getBoundingClientRect().top;
  var cards = Array.prototype.filter.call(document.querySelectorAll('.card:not(.card-skeleton)'), function(e){
    if (e.offsetParent === null) return false;
    var r = e.getBoundingClientRect();
    // 卡片与滚动容器上沿相交、且顶边高于吸顶带顶边 => 从缝里穿出来了
    return r.bottom > b.top + 1 && r.top < bandTop - 1;
  });
  return cards.length;
})()`)
step('滚动中没有卡片穿到吸顶带上方', aboveBand === 0, `count=${aboveBand}`)
// 反向补一条：把滚动条归零，避免影响后面几节的点击（点击依赖元素在视口内）。
await ev("(function(){var b=document.querySelector('.list-body');if(b)b.scrollTop=0})()")
await sleep(300)

// ── 3–4 往年今天 ──────────────────────────────────────────────────────
const otdText = await ev("(document.querySelector('.daily-otd')||{}).textContent||''")
step('顶部出现「往年今天」区块', otdText.includes('往年今天'), otdText.slice(0, 80))
const prevYear = PREV_YEAR_DATE.slice(0, 4)
step(
  `往年今天含往年那一条（${prevYear}）`,
  otdText.includes(prevYear) && otdText.includes(`${TAG} 日记 ${PREV_YEAR_DATE}`),
  otdText.slice(0, 120),
)
step(
  '今年那条不在回顾条里重复出现（它已在列表顶部）',
  !otdText.includes(`${TAG} 日记 ${TODAY}`),
  otdText.slice(0, 120),
)
const otdClicked = await ev(
  "(function(){var b=document.querySelector('.daily-otd-item');if(!b)return false;b.click();return true})()",
)
await sleep(1200)
const pathNow = await ev('location.pathname')
step(
  '点往年今天的一条 → 跳到那篇笔记',
  otdClicked === true && prevYearNote?.uid && pathNow === `/note/${prevYearNote.uid}`,
  `path=${pathNow} want=/note/${prevYearNote?.uid}`,
)

// ── 5–6 创建入口只属于容器 ────────────────────────────────────────────
step('切到「全部笔记」', await clickSideLink('全部笔记'))
await sleep(900)
const allNew = await ev("document.querySelectorAll('.list-new').length")
const allTpl = await ev("document.querySelectorAll('.list-tpl').length")
step('全部笔记：没有「新建」按钮', allNew === 0, `list-new=${allNew}`)
step('全部笔记：没有「从模板」按钮', allTpl === 0, `list-tpl=${allTpl}`)

step('切到文件夹视图', await clickSideLink(`${TAG} 判据夹`))
await sleep(900)
const dirNew = await ev("document.querySelectorAll('.list-new').length")
const dirTpl = await ev("document.querySelectorAll('.list-tpl').length")
step('文件夹视图：「新建」按钮在（创建属于容器）', dirNew === 1, `list-new=${dirNew}`)
step('文件夹视图：「从模板」按钮在', dirTpl === 1, `list-tpl=${dirTpl}`)

// ── 7 排序键按视图记忆 ────────────────────────────────────────────────
// 选项文案本身带交互说明（「手动排序（上移 / 下移调整）」），故按**前缀**判，
// 不按全等 —— 文案改一个字不该让核心判据变红。
const isManual = (t) => typeof t === 'string' && t.startsWith('手动排序')

step('文件夹里切到「手动排序」', await pickSort('手动排序'))
const inFolder = await checkedSort()
step('文件夹里的排序键是「手动排序」', isManual(inFolder), `checked=${inFolder}`)

step('切回「全部笔记」', await clickSideLink('全部笔记'))
await sleep(900)
const inAll = await checkedSort()
step(
  '全部笔记的排序键**不受影响**（仍是默认的修改时间）',
  typeof inAll === 'string' && inAll !== '' && !isManual(inAll),
  `checked=${inAll}`,
)

step('再切回文件夹', await clickSideLink(`${TAG} 判据夹`))
await sleep(900)
const backFolder = await checkedSort()
step(
  '切回文件夹：排序键**还记得**上一次的选择（手动排序）',
  isManual(backFolder),
  `checked=${backFolder}`,
)

// ── 8 导入页 ─────────────────────────────────────────────────────────
await cdp.send('Page.navigate', { url: BASE + '/transfer' })
await sleep(1800)
const transfer = await ev(`(function(){
  var field = Array.prototype.filter.call(document.querySelectorAll('.tr-field'), function(f){
    var l = f.querySelector('.tr-label'); return l && l.textContent.trim() === '导入到';
  })[0];
  var sel = field ? field.querySelector('select') : null;
  var radios = Array.prototype.slice.call(document.querySelectorAll('.tr-opt input[type=radio]'));
  var boxes = Array.prototype.slice.call(document.querySelectorAll('.tr-opt input[type=checkbox]'));
  return {
    fileInputs: document.querySelectorAll('input[type=file]').length,
    dirInputs: document.querySelectorAll('input[type=file][webkitdirectory]').length,
    targetValue: sel ? sel.value : null,
    firstOption: sel && sel.options[0] ? sel.options[0].textContent.trim() : null,
    submit: (document.querySelector('.tr-btn.primary')||{}).textContent || '',
    // 第四十二轮：三项附加处理从下拉改成"单选卡 + 复选卡"。
    // 只数**导入卡片内**的下拉 —— 导出区还有范围 / 打包模式两个。
    selects: document.querySelectorAll('[aria-labelledby="tr-import-h"] .tr-select').length,
    radioCount: radios.length,
    radioChecked: radios.filter(function(r){return r.checked}).map(function(r){return r.value}),
    boxCount: boxes.length,
    boxChecked: boxes.filter(function(b){return b.checked}).length,
    legends: Array.prototype.map.call(document.querySelectorAll('.tr-legend'), function(e){return e.textContent.trim()}),
    multiple: Array.prototype.some.call(document.querySelectorAll('input[type=file]'), function(i){return i.multiple}),
    // 第四十三轮：来源卡（互斥单选）+ 导出范围档数
    sourceCount: document.querySelectorAll('.tr-source').length,
    sourceLabels: Array.prototype.map.call(document.querySelectorAll('.tr-source-title'), function(e){return e.textContent.trim()}),
    sourceChecked: (document.querySelector('.tr-source.is-on .tr-source-title')||{}).textContent || '',
    exportOptions: Array.prototype.map.call(
      document.querySelectorAll('[aria-labelledby="tr-export-h"] select'),
      function(s){ return s.options.length }
    ),
  };
})()`)
step('导入页有文件选择与「选择文件夹」两个入口', transfer.fileInputs >= 2 && transfer.dirInputs >= 1,
  `files=${transfer.fileInputs} dirs=${transfer.dirInputs}`)
step('文件选择支持多选（清单的前提）', transfer.multiple === true, `multiple=${transfer.multiple}`)
step('「导入到」选择器默认收件箱', transfer.targetValue === '' && (transfer.firstOption ?? '').includes('收件箱'),
  `value=${JSON.stringify(transfer.targetValue)} first=${transfer.firstOption}`)
step('主按钮文案点明落点', transfer.submit.includes('导入到收件箱'), transfer.submit.trim())
// 第四十二轮：只剩「导入到」一个下拉；资源三档是 radio，附加处理是 checkbox。
step('只有「导入到」一个下拉（其余不再是开关藏进菜单）', transfer.selects === 1, `selects=${transfer.selects}`)
step('资源处理是三档单选', transfer.radioCount === 3, `radios=${transfer.radioCount} checked=${JSON.stringify(transfer.radioChecked)}`)
step('资源处理默认「只收录随包 / 随选的本地资源」', transfer.radioChecked.length === 1 && transfer.radioChecked[0] === 'local',
  JSON.stringify(transfer.radioChecked))
// 第四十三轮：三项附加处理（#标签 / 语法转换 / frontmatter keep），默认全不勾。
step('附加处理是勾选框且**默认都不勾**', transfer.boxCount === 3 && transfer.boxChecked === 0,
  `boxes=${transfer.boxCount} checked=${transfer.boxChecked}`)
step('三组选项各有分组标题（来源 / 资源处理 / 附加处理）',
  (transfer.legends ?? []).includes('从哪儿导入') &&
  (transfer.legends ?? []).includes('资源处理') &&
  (transfer.legends ?? []).some((x) => String(x).includes('附加处理')),
  JSON.stringify(transfer.legends))
// 第四十三轮：来源卡 —— 用户要的是"先把从哪个软件导入占上位、每个来源有专门逻辑"。
step('四张来源卡齐备（普通 / Obsidian / Joplin / Notion）',
  transfer.sourceCount === 4 &&
  ['普通导入', 'Obsidian', 'Joplin', 'Notion'].every((x) => transfer.sourceLabels.includes(x)),
  JSON.stringify(transfer.sourceLabels))
step('默认来源是「普通导入」（不预设任何第三方口径）', transfer.sourceChecked === '普通导入', transfer.sourceChecked)
step('导出范围至少 8 档（全部 / 收件箱 / 归档 / 收藏 / 每日 / 单夹 / 多夹 / 标签 / 手选）',
  (transfer.exportOptions?.[0] ?? 0) >= 8, JSON.stringify(transfer.exportOptions))

// ── 8b 真的选一个文件：清单要出现**文件名 + 体积**（用户报的核心体验问题）──
//
// 走 CDP 的 `DOM.setFileInputFiles`：它会像真实选择一样填 input.files 并派发
// input / change，于是能验到"选了文件之后界面上到底显示了什么"。比读源码
// 强得多 —— 用户报的就是"只显示选了 1 个文件"，这条只有真选一次才看得见。
const PICK_DIR = 'tmp/ui41-pick'
// 夹具自己造（不让判据依赖某个预先存在的文件）：内容是纯 GFM，41 字节，
// 足以让"文件名 + 体积"两样都显示出来。
mkdirSync(join(process.cwd(), PICK_DIR), { recursive: true })
const PICK_FILE = join(process.cwd(), PICK_DIR, '示例笔记.md')
writeFileSync(PICK_FILE, '# 示例笔记\n\n导入清单判据用。\n', 'utf8')
await cdp.send('DOM.enable', {})
const docNode = await cdp.send('DOM.getDocument', { depth: -1 })
const pick = await cdp.send('DOM.querySelector', {
  nodeId: docNode.root.nodeId,
  selector: 'input[type=file]:not([webkitdirectory])',
})
if (!pick?.nodeId) {
  step('找到文件选择 input', false, 'querySelector 未命中')
} else {
  await cdp.send('DOM.setFileInputFiles', { files: [PICK_FILE], nodeId: pick.nodeId })
  await sleep(700)
  const list = await ev(`(function(){
    var ul = document.querySelector('.tr-filelist');
    if(!ul) return null;
    return {
      items: ul.querySelectorAll('.tr-fileitem').length,
      text: (ul.textContent||'').replace(/\\s+/g,' ').trim(),
      hasRemove: ul.querySelectorAll('.tr-fdel').length,
    };
  })()`)
  step('选了文件 → 出现文件清单（不是只有一个计数）', list !== null && list.items === 1,
    JSON.stringify(list))
  step('清单里显示文件名与体积', !!list && list.text.includes('示例笔记.md') && /\d/.test(list.text),
    list ? list.text.slice(0, 80) : 'null')
  step('清单每项可移除', !!list && list.hasRemove === 1, list ? `fdel=${list.hasRemove}` : 'null')
}

// ── 9 真的跑完一次导入：**页面不能白、必须有提示** ─────────────────────
//
// 【第四十三轮】用户实测报的原话是"导入完成后没有提示，直接对应的第三栏变白，
// 但实际发现导入已经成功"。根因是 `GetImportJob` 用 `append([]T(nil), 空集合…)`
// 复制失败清单：空切片变成 nil，JSON 编码成 `null`，模板里的
// `job.assets.failed.length` 抛 TypeError → Vue 渲染中断 → 整页空白。
//
// 这条判据只有**真的提交并等到终态**才看得见（前面几节都停在"选了文件"）。
if (pick?.nodeId) {
  // **先滚到按钮**：导入面板很长，主按钮在视口下方 1700px 处；
  // 直接按 rect 派发鼠标事件会点在视口外（实测踩过：什么都发生不了）。
  await ev(
    "(function(){var b=document.querySelector('[aria-labelledby=\"tr-import-h\"] .tr-btn.primary');" +
      "if(!b)return false;b.scrollIntoView({block:'center'});return true})()",
  )
  await sleep(400)
  const clicked = await clickPlain('[aria-labelledby="tr-import-h"] .tr-btn.primary')
  if (!clicked) {
    step('点「开始导入」', false, '按钮未命中')
  } else {
    // 等终态：报告区出现「导入结果」或出现"导入失败"。
    let done = false
    for (let i = 0; i < 40; i += 1) {
      await sleep(500)
      done = await ev(
        "(function(){var t=document.body.textContent||'';return t.indexOf('导入结果')>=0||t.indexOf('导入失败')>=0})()",
      )
      if (done) break
    }
    step('导入在 20 秒内到达终态', done === true, `done=${done}`)
    const after = await ev(`(function(){
      var cards = document.querySelectorAll('.tr-card').length;
      var report = document.querySelector('.tr-report');
      var toast = Array.prototype.map.call(document.querySelectorAll('.toast-text'), function(e){return (e.textContent||'').trim()});
      var bodyLen = (document.body.textContent||'').length;
      return {
        cards: cards,
        hasReport: !!report,
        reportText: report ? (report.textContent||'').replace(/\\s+/g,' ').trim().slice(0, 120) : '',
        toasts: toast,
        bodyLen: bodyLen,
      };
    })()`)
    // 白屏的最硬指标：卡片没了、正文长度塌了。
    step('导入完成后页面没白（导入 / 导出两张卡片仍在）', after.cards >= 2, `cards=${after.cards}`)
    step('导入完成后有结果报告', after.hasReport === true, after.reportText)
    step(
      '导入完成有 toast 提示（不再"什么都没说"）',
      (after.toasts ?? []).some((t) => String(t).includes('导入完成')),
      JSON.stringify(after.toasts),
    )
    step('报告写明落点', after.reportText.includes('落点'), after.reportText)
  }
}

const errs = await ev('window.__errs || []')
step('全程无 console.error', Array.isArray(errs) && errs.length === 0, JSON.stringify(errs).slice(0, 300))

await cdp.close()

const fail = results.filter((r) => !r.ok).length
console.log(`\n导入专项（第 41–42 轮）：${results.length - fail}/${results.length} 通过`)
process.exit(fail === 0 ? 0 : 1)
