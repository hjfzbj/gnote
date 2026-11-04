// 第七十四轮 · 专项判据（acc-ui39）：**卡片视图 / 属性面板 / 版本历史**。
//
// 用户原话（三条）：
//   ① "当展示方式为卡片时，我觉得样式太平庸，不美观，看看专业的笔记软件这个笔记
//      呈现为卡片时是怎么做的，与行业标准对齐。"
//   ② "全面优化下笔记的属性面板的布局和样式，太丑……特别是属性面板中的标签，如果
//      标签很多，直接平铺在属性面板是否合理？"
//   ③ "选择左侧某一个版本后，右侧点击双栏按钮，切换为双栏，但是我再次选择左侧其它
//      版本，双栏按钮又回到单栏按钮，这个体验很差。"
//
// 三处都是"界面说成功"的高危区，判据因此都不止看 DOM：
//   · 卡片：徽章压住封面下沿是**几何**断言（bottom 必须跨过封面下边界）。只查
//     "元素存在"一律假绿 —— 一个被 `overflow:hidden` 裁掉的徽章同样"存在"。
//   · 属性面板：加/删标签、加/删别名都**回读 API**（写失败时界面照样乐观更新，
//     只看 DOM 会把"没保存"读成"成功"）。
//   · 版本历史：用户报的是"状态被重置"，根因是换版本时表格被 `v-if` 卸载。判据用
//     20ms 轮询记录 `.dt-wrap` **有没有消失过**，而不是切换完再看一眼双栏还在不在
//     （后者在"碰巧没卸载"时也会绿）。
//
// 前置：服务在跑（`ACC_PORT`，默认 18081），库里至少有一篇带封面的笔记、一篇标签数
// 远少于全库的笔记、一篇有多个版本的笔记（`tmp/r74-seed2.mjs` 造的库满足）。
// 用法：node scripts/ui/acc-ui39.mjs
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

// ── 登录 ───────────────────────────────────────────────────────────────
const lr = await fetch(BASE + '/api/auth/login', {
  method: 'POST',
  headers: { 'Content-Type': 'application/json', 'X-Notes-Client': '1' },
  body: JSON.stringify({ password: PW }),
})
const COOKIE = (lr.headers.get('set-cookie') ?? '').match(/auth_token=([^;]+)/)?.[1] ?? ''
if (!COOKIE) {
  console.log('FAIL 登录失败（密码不是 ' + PW + '？）')
  process.exit(1)
}
const AUTH = { Cookie: 'auth_token=' + COOKIE, 'X-Notes-Client': '1' }
async function api(path, init = {}) {
  const r = await fetch(BASE + path, {
    method: init.method ?? 'GET',
    headers: { ...AUTH, 'Content-Type': 'application/json' },
    body: init.body ? JSON.stringify(init.body) : undefined,
  })
  const j = await r.json().catch(() => null)
  return { status: r.status, json: j, data: j?.data ?? j }
}
const getTagNames = async (uid) => ((await api('/api/notes/' + uid)).data?.tags ?? []).map((t) => t.name)
async function getAliases(uid) {
  const n = (await api('/api/notes/' + uid)).data
  let a = n?.aliases
  if (a == null && n?.metadata) {
    try {
      const m = typeof n.metadata === 'string' ? JSON.parse(n.metadata) : n.metadata
      a = m?.aliases
    } catch {
      a = null
    }
  }
  return Array.isArray(a) ? a : []
}

// ── 数据前置：从库里挑，不写死标题（判据不许假设前置数据）────────────────
const listRes = await api('/api/notes?limit=100')
const notes = Array.isArray(listRes.data) ? listRes.data : []
if (!notes.length) {
  console.log('FAIL 库里没有笔记，先跑 tmp/r74-seed2.mjs 造数据')
  process.exit(1)
}
const allTags = ((await api('/api/tags')).data ?? []).length
const coverNote = notes.find((n) => n.cover)

// 「图标压在封面下沿」这条要验的是**封面 + 图标都有**的卡片。干净库里带封面的
// 那篇不一定配了 emoji（第七十六轮实测：一篇都没有 ⇒ badgeCard 为 null、两条判据
// 假红）。判据不许假设前置数据 ⇒ 自己给这篇封面笔记补一个图标，结束时还原。
let coverMetaBefore = null
if (coverNote?.uid) {
  const full = (await api('/api/notes/' + coverNote.uid)).data
  let md = full?.metadata ?? {}
  if (typeof md === 'string') {
    try {
      md = JSON.parse(md || '{}')
    } catch {
      md = {}
    }
  }
  if (!md || typeof md !== 'object') md = {}
  if (!md.icon) {
    coverMetaBefore = md
    await api('/api/notes/' + coverNote.uid, {
      method: 'PUT',
      body: {
        title: full.title,
        content: full.content,
        metadata: { ...md, icon: '📌' },
        version: full.version,
      },
    })
  }
}

// 标签相关判据要"全库标签远多于本篇"：候选层才滚得起来、才演示得了筛选，也才
// 验得了"只画本篇的 chips"。干净库里只有 1 个标签 ⇒ 候选为空、`opts=0`、连
// "加一个"都没得加（第七十六轮实测）。判据不许假设前置数据 ⇒ 自己造 48 个，
// 用完删掉。
const tagFixture = []
if (((await api('/api/tags')).data ?? []).length < 40) {
  for (let i = 1; i <= 48; i++) {
    const r = await api('/api/tags', { method: 'POST', body: { name: '标签' + String(i).padStart(2, '0') } })
    if (r.data?.id) tagFixture.push(r.data.id)
  }
}
const tagsNow = (await api('/api/tags')).data ?? []
// 一篇笔记挂 4 个：保持"本篇 4 / 全库 48"的比例（与第七十四轮的库同量级）
const tagHost = notes.find((n) => !n.cover) ?? notes[0]
if (tagHost && tagsNow.length > 4) {
  const pick = tagsNow.slice(0, 4)
  await api('/api/notes/' + tagHost.uid + '/tags', {
    method: 'PUT',
    body: { tagIds: pick.map((t) => t.id) },
  })
  tagHost.tags = pick.map((t) => ({ id: t.id, name: t.name }))
}

const tagNotes = notes.filter((n) => (n.tags ?? []).length > 0)
const manyTags = [...tagNotes].sort((a, b) => (b.tags?.length ?? 0) - (a.tags?.length ?? 0))[0]
const fewTags = [...tagNotes].sort((a, b) => (a.tags?.length ?? 0) - (b.tags?.length ?? 0))[0]
const longTitle = [...notes].sort((a, b) => (b.title?.length ?? 0) - (a.title?.length ?? 0))[0]
// 「有多个版本的那篇」**不从这里挑**：干净库里每一篇的 version 都是 1，按 version
// 排序只会拿到一篇恰好改过一次的笔记，版本表仍然是空的（第七十六轮实测 versions=1）。
// 前置在 C 节里现造，见那里的注释。

// 徽章要验就得有置顶的卡片：自己造一个确定的前置（结束时还原）
const pinWasSet = !!longTitle.isPinned
if (!pinWasSet) await api('/api/notes/' + longTitle.uid + '/pin', { method: 'PUT', body: { value: true } })
// 卡片视图 = 本轮要验的形态
await api('/api/preferences', { method: 'PUT', body: { list_view_mode: 'card' } })

const cdp = await launch({ url: BASE, cookie: COOKIE, port: 9472, width: WIDTH, height: HEIGHT })
await cdp.setViewport(WIDTH, HEIGHT)
const ev = (s) => cdp.evalJs(s)

await cdp.send('Page.navigate', { url: BASE + '/' })
await sleep(2800)
await ev(
  `window.__errs = []; (function(){ var oe = console.error; console.error = function(){ window.__errs.push(Array.prototype.slice.call(arguments).map(String).join(' ')); oe.apply(console, arguments) } })()`,
)

async function clickAt(x, y) {
  await cdp.send('Input.dispatchMouseEvent', { type: 'mouseMoved', x, y })
  await cdp.send('Input.dispatchMouseEvent', { type: 'mousePressed', x, y, button: 'left', clickCount: 1 })
  await cdp.send('Input.dispatchMouseEvent', { type: 'mouseReleased', x, y, button: 'left', clickCount: 1 })
}
/** 找**可见**元素（同一 aria-label 常有零尺寸副本 ⇒ 必须过滤 w>0&&h>0）。 */
async function center(sel, text = '') {
  return ev(`(function(){
    var l = Array.prototype.slice.call(document.querySelectorAll(${JSON.stringify(sel)}));
    var f = l.filter(function(e){
      var r = e.getBoundingClientRect();
      if (!(r.width > 0 && r.height > 0)) return false;
      ${
        text
          ? `var t = (e.textContent || '').replace(/\\s+/g, '');
             if (t.indexOf(${JSON.stringify(text.replace(/\s+/g, ''))}) < 0) return false;`
          : ''
      }
      return true;
    });
    if (!f.length) return null;
    f[0].scrollIntoView({ block: 'center' });
    var r = f[0].getBoundingClientRect();
    return { x: r.left + r.width / 2, y: r.top + r.height / 2 };
  })()`)
}
async function clickSel(sel, text = '') {
  const p = await center(sel, text)
  if (!p) return false
  await sleep(160)
  const p2 = (await center(sel, text)) ?? p
  await clickAt(p2.x, p2.y)
  return true
}
/** 在输入框里真敲字（`Input.insertText` 会派发 input 事件，v-model 才吃得到）。 */
async function typeInto(sel, text) {
  if (!(await clickSel(sel))) return false
  await sleep(180)
  await cdp.send('Input.insertText', { text })
  await sleep(320)
  return true
}
async function pressEnter() {
  await cdp.send('Input.dispatchKeyEvent', { type: 'keyDown', key: 'Enter', windowsVirtualKeyCode: 13 })
  await cdp.send('Input.dispatchKeyEvent', { type: 'keyUp', key: 'Enter', windowsVirtualKeyCode: 13 })
  await sleep(700)
}

// ══════════════════════════════════════════════════════════════════════
// A. 卡片视图：封面下沿的图标徽章 / 两行标题 / 状态用图标 / 标签带色点
// ══════════════════════════════════════════════════════════════════════
const cardCount = await ev("document.querySelectorAll('.card.card-card').length")
const listCount = await ev("document.querySelectorAll('.card-list').length")
step('前置：展示方式是卡片（`.card.card-card` 存在，且没有 `.card-list`）',
  cardCount >= 1 && listCount === 0, `card=${cardCount} list=${listCount}`)

const coverGeo = await ev(`(function(){
  var cards = Array.prototype.slice.call(document.querySelectorAll('.card.card-card'));
  var rows = [];
  for (var i = 0; i < cards.length; i++) {
    var box = cards[i].querySelector('.card-cover-box');
    if (!box) continue;
    var img = box.querySelector('img.card-cover');
    var ico = box.querySelector('.card-cover-icon');
    var b = box.getBoundingClientRect();
    var im = img ? img.getBoundingClientRect() : null;
    var ic = ico ? ico.getBoundingClientRect() : null;
    rows.push({
      nw: img ? img.naturalWidth : -1,
      imgW: im ? Math.round(im.width) : 0, imgH: im ? Math.round(im.height) : 0,
      boxBottom: Math.round(b.bottom), boxH: Math.round(b.height),
      ico: ic ? { top: Math.round(ic.top), bottom: Math.round(ic.bottom), w: Math.round(ic.width), h: Math.round(ic.height) } : null,
      ratio: im && im.height ? Math.round((im.width / im.height) * 100) / 100 : 0
    });
  }
  // 有封面的卡片不一定有图标（库里两篇封面笔记只有一篇配了 emoji）⇒ 分开挑：
  // "封面渲染"用任意一篇，"徽章压边"必须用**封面 + 图标都有**的那篇。
  var withIcon = rows.filter(function(r){ return r.ico });
  var bigIcon = withIcon.filter(function(r){ return r.nw > 100 })[0];
  return {
    anyCover: rows.length > 0,
    cover: rows.filter(function(r){ return r.nw > 100 })[0] || rows[0] || null,
    badge: bigIcon || withIcon[0] || null
  };
})()`)
const coverOnly = coverGeo.cover
const badgeCard = coverGeo.badge
step('卡片封面真渲染出图像（`naturalWidth > 0`，不是 img 存在但静默 404）',
  !!coverOnly && coverOnly.imgW > 40 && coverOnly.imgH > 20 && coverOnly.nw > 0,
  coverOnly ? JSON.stringify({ nw: coverOnly.nw, imgW: coverOnly.imgW, imgH: coverOnly.imgH }) : '没有封面卡片')
step('封面是 16:9 横幅（卡片封面是横条，不是方形缩略图）',
  !!coverOnly && Math.abs(coverOnly.ratio - 16 / 9) <= 0.12, `ratio=${coverOnly?.ratio}`)
step('图标是**压在封面下沿**的徽章（bottom 跨过封面下边界，不是浮在封面内部）',
  !!(badgeCard?.ico && badgeCard.ico.top < badgeCard.boxBottom && badgeCard.ico.bottom > badgeCard.boxBottom),
  badgeCard?.ico
    ? `ico=${badgeCard.ico.top}..${badgeCard.ico.bottom} boxBottom=${badgeCard.boxBottom}`
    : '没有任何"封面 + 图标"的卡片')
step('徽章有实体尺寸且是正圆（不是被裁成一条线）',
  !!(badgeCard?.ico && badgeCard.ico.w >= 20 && badgeCard.ico.w === badgeCard.ico.h),
  badgeCard?.ico ? `${badgeCard.ico.w}x${badgeCard.ico.h}` : '-')

const titleGeo = await ev(`(function(){
  var cards = Array.prototype.slice.call(document.querySelectorAll('.card.card-card'));
  var best = null;
  for (var i = 0; i < cards.length; i++) {
    var t = cards[i].querySelector('.card-title');
    if (!t) continue;
    var cs = getComputedStyle(t);
    var r = t.getBoundingClientRect();
    var row = { len: (t.textContent || '').trim().length, h: Math.round(r.height),
                clamp: cs.webkitLineClamp, ws: cs.whiteSpace, lh: parseFloat(cs.lineHeight) || 0 };
    if (!best || row.len > best.len) best = row;
  }
  return best;
})()`)
step('卡片标题允许多行（`white-space: normal`，不是被 `nowrap` 切成半句话）',
  !!titleGeo && titleGeo.ws === 'normal', titleGeo ? `ws=${titleGeo.ws}` : '-')
step('卡片标题最多两行（`-webkit-line-clamp: 2`）',
  !!titleGeo && String(titleGeo.clamp) === '2', titleGeo ? `clamp=${titleGeo.clamp}` : '-')
step('最长标题占到两行、且高度不超过两行',
  !!titleGeo && titleGeo.lh > 0 && titleGeo.h <= titleGeo.lh * 2 + 2 && titleGeo.h > titleGeo.lh,
  titleGeo ? `h=${titleGeo.h} lh=${titleGeo.lh} len=${titleGeo.len}` : '-')

const badgeGeo = await ev(`(function(){
  var b = document.querySelector('.card-badge[data-kind="pinned"]');
  if (!b) return { found: false, kinds: Array.prototype.map.call(document.querySelectorAll('.card-badge'), function(e){ return e.getAttribute('data-kind') }) };
  var r = b.getBoundingClientRect();
  return {
    found: true,
    svg: !!b.querySelector('svg'),
    text: (b.textContent || '').trim(),
    label: b.getAttribute('aria-label') || '',
    w: Math.round(r.width), h: Math.round(r.height)
  };
})()`)
step('置顶状态渲染出来了（前置：列表里有一篇置顶）', badgeGeo.found, JSON.stringify(badgeGeo.kinds ?? []))
step('状态徽标用**图标**不用文字（`<svg>` 且没有可见文本）',
  badgeGeo.found && badgeGeo.svg && badgeGeo.text === '',
  `svg=${badgeGeo.svg} text=${JSON.stringify(badgeGeo.text)}`)
step('图标化不丢无障碍名称（`aria-label` 仍在）',
  badgeGeo.found && badgeGeo.label.length > 0, `aria-label=${badgeGeo.label}`)

const tagGeo = await ev(`(function(){
  var dots = Array.prototype.slice.call(document.querySelectorAll('.card.card-card .card-tag-dot'));
  var chips = Array.prototype.slice.call(document.querySelectorAll('.card.card-card .card-tag'));
  var colors = dots.map(function(d){ return getComputedStyle(d).backgroundColor });
  return {
    dots: dots.length, chips: chips.length,
    transparent: colors.filter(function(c){ return !c || c === 'transparent' || c === 'rgba(0, 0, 0, 0)' }).length,
    sample: colors.slice(0, 3)
  };
})()`)
step('卡片标签带用户色色点（色值来自标签本身，不是统一灰点）',
  tagGeo.dots > 0 && tagGeo.transparent === 0,
  `dots=${tagGeo.dots} transparent=${tagGeo.transparent} ${JSON.stringify(tagGeo.sample)}`)

// 元信息行：时间恒在本行首部，折行的是标签组（第七十四轮的 flex 分行陷阱）
const metaGeo = await ev(`(function(){
  var cards = Array.prototype.slice.call(document.querySelectorAll('.card.card-card'));
  for (var i = 0; i < cards.length; i++) {
    var t = cards[i].querySelector('.card-time');
    var g = cards[i].querySelector('.card-tags');
    if (!t || !g) continue;
    var tr = t.getBoundingClientRect(), gr = g.getBoundingClientRect();
    var card = cards[i].getBoundingClientRect();
    return {
      found: true,
      sameLine: Math.abs(tr.top - gr.top) <= 3,
      timeFirst: tr.left < gr.left,
      timeInside: tr.bottom <= card.bottom + 1,
      timeText: (t.textContent || '').trim()
    };
  }
  return { found: false };
})()`)
step('时间与标签同处一行时，时间在标签**左侧**（先时间后标签）',
  !!metaGeo.found && metaGeo.sameLine && metaGeo.timeFirst, JSON.stringify(metaGeo))
step('时间没有掉到第二行（标签放不下时折的是标签）',
  !!metaGeo.found && metaGeo.sameLine && metaGeo.timeInside,
  JSON.stringify({ sameLine: metaGeo.sameLine, timeText: metaGeo.timeText }))

// 悬停：描边转强调 + 浮起一档阴影（不做位移）
const hoverPos = await ev(`(function(){
  var c = document.querySelector('.card.card-card');
  if (!c) return null;
  var r = c.getBoundingClientRect();
  return { x: Math.round(r.left + r.width / 2), y: Math.round(r.top + r.height / 2) };
})()`)
if (hoverPos) {
  await cdp.send('Input.dispatchMouseEvent', { type: 'mouseMoved', x: 2, y: 2 })
  await sleep(260)
  const before = await ev(
    `(function(){var c=document.querySelector('.card.card-card');var s=getComputedStyle(c);return {b:s.borderTopColor,s:s.boxShadow}})()`,
  )
  await cdp.send('Input.dispatchMouseEvent', { type: 'mouseMoved', x: hoverPos.x, y: hoverPos.y })
  await sleep(320)
  const after = await ev(
    `(function(){var c=document.querySelector('.card.card-card');var s=getComputedStyle(c);return {b:s.borderTopColor,s:s.boxShadow}})()`,
  )
  step('悬停时描边转强调色（"这张能点"的反馈）', before.b !== after.b, `${before.b} → ${after.b}`)
  step('悬停时浮起一档阴影（不改位移，列表不抖）', before.s !== after.s, 'shadow 变化')
} else {
  step('悬停反馈', false, '列表里没有卡片')
}

// 列表态：标签外壳一起隐藏（只隐藏 chip 会留下空 flex item 吃掉 gap）
const menuOpen = () => ev("!!document.querySelector('.list-menu-parent')")
/**
 * 切展示方式：**不许假设"点一下就会开"**。
 *
 * ⋯ 菜单是开关式的：选完子项后菜单是否收起由实现决定，照着"点设置 → 点展示方式
 * → 点目标"再走一遍时，第一下可能把还开着的菜单关掉，后面两下全部落空 —— 表现
 * 就是"切过去了但切不回来"（本轮第一次跑正是这样：list=33）。
 */
async function setViewMode(label, expectSel) {
  for (let i = 0; i < 3; i += 1) {
    if (!(await menuOpen())) {
      await clickSel('[aria-label="列表设置"]')
      await sleep(450)
    }
    if (await menuOpen()) {
      await clickSel('.list-menu-parent', '展示方式')
      await sleep(400)
      await clickSel('.list-menu-sub', label)
      await sleep(900)
    }
    if ((await ev(`document.querySelectorAll('${expectSel}').length`)) > 0) return true
  }
  return false
}

step('切到列表视图（⋯ → 展示方式 → 列表）', await setViewMode('列表', '.card.card-list'))
const listGeo = await ev(`(function(){
  var cards = document.querySelectorAll('.card.card-list');
  if (!cards.length) return { cards: 0 };
  // 找一张**有标签的**卡（没标签的卡 .card-tags 被 v-if 移除，不是 CSS 隐藏）
  for (var i = 0; i < cards.length; i++) {
    var tw = cards[i].querySelector('.card-tags');
    if (!tw) continue;
    return {
      cards: cards.length,
      wrapDisplay: getComputedStyle(tw).display,
      chipDisplay: (function(){ var c = tw.querySelector('.card-tag'); return c ? getComputedStyle(c).display : 'absent' })()
    };
  }
  return { cards: cards.length, wrapDisplay: 'no-tag-card', chipDisplay: 'no-tag-card' };
})()`)
step('列表视图确实切过去了（`.card.card-list`）', listGeo.cards > 0, `cards=${listGeo.cards}`)
step('列表态标签**外壳**也隐藏（不是只藏内层 chip、留个空壳吃 gap）',
  listGeo.wrapDisplay === 'none' || listGeo.wrapDisplay === 'no-tag-card',
  `wrap=${listGeo.wrapDisplay} chip=${listGeo.chipDisplay}`)

await setViewMode('卡片', '.card.card-card')
// 还原也要验：留在列表态会把"封面不显示"这类前提带进下一个脚本（acc-ui33 S1 就这么红过）
step('切回卡片视图（不把展示方式留在列表态）',
  (await ev("document.querySelectorAll('.card.card-card').length")) > 0,
  `list=${await ev("document.querySelectorAll('.card-list').length")}`)

// ══════════════════════════════════════════════════════════════════════
// B. 属性面板：标签两层（本篇 chips + 按需候选）/ 别名 chips / 封面按钮
// ══════════════════════════════════════════════════════════════════════
async function openPanel(uid) {
  await cdp.send('Page.navigate', { url: BASE + '/note/' + uid })
  await sleep(2400)
  // 抽屉的开关状态是**记住的**：已经开着就不要再点一次（再点一次等于关掉，
  // 后续所有 `.pp-*` 断言会集体"找不到元素" —— 本轮第一次跑就踩了这个）
  if (await ev("!!document.querySelector('.pp')")) return true
  const ok = await clickSel('[aria-label="属性面板"]')
  await sleep(800)
  return ok && (await ev("!!document.querySelector('.pp')"))
}

step('打开属性面板（抽屉）', await openPanel(fewTags.uid), fewTags.uid)
const tagShapes = await ev(`(function(){
  var pp = document.querySelector('.pp');
  if (!pp) return { pp: false };
  return {
    pp: true,
    chips: pp.querySelectorAll('.pp-tag').length,
    removes: pp.querySelectorAll('.pp-tag-x').length,
    add: pp.querySelectorAll('.pp-tags .pp-add').length,
    picker: pp.querySelectorAll('.pp-picker').length,
    pickerOpts: pp.querySelectorAll('.pp-opt').length
  };
})()`)
step('标签区只画**本篇**的标签（不是把全库标签平铺一片）',
  // 全库数量要现读：本脚本在开头自己造过标签，`allTags` 是造之前的快照
  tagShapes.chips === (fewTags.tags?.length ?? -1) && tagShapes.chips < tagsNow.length,
  `chips=${tagShapes.chips} 本篇=${fewTags.tags?.length} 全库=${tagsNow.length}`)
step('每个标签 chip 自带移除按钮（× 属于 chip，不属于候选）',
  tagShapes.removes >= tagShapes.chips && tagShapes.chips > 0,
  `chips=${tagShapes.chips} x=${tagShapes.removes}`)
step('候选层**默认收起**（面板高度不随全库标签数增长）',
  tagShapes.picker === 0 && tagShapes.pickerOpts === 0,
  `picker=${tagShapes.picker} opts=${tagShapes.pickerOpts}`)
step('有一个「＋ 添加标签」入口（候选按需展开）', tagShapes.add === 1, `add=${tagShapes.add}`)

// 展开候选 → 搜索 → 选一个本篇还没有的标签 → 回读 API
const beforeNames = await getTagNames(fewTags.uid)
const targetName = [...(await (async () => ((await api('/api/tags')).data ?? []).map((t) => t.name))())]
  .filter((n) => !beforeNames.includes(n))[0]

step('点「＋ 添加标签」展开候选层', await clickSel('.pp-tags .pp-add'))
await sleep(600)
const pickerGeo = await ev(`(function(){
  var p = document.querySelector('.pp-picker');
  var i = document.querySelector('.pp-picker-input');
  var opts = document.querySelectorAll('.pp-opt');
  if (!p) return { open: false };
  return {
    open: true,
    focused: !!i && document.activeElement === i,
    opts: opts.length,
    hasDone: !!document.querySelector('.pp-picker-done'),
    listScrollable: (function(){
      var l = document.querySelector('.pp-picker-list');
      if (!l) return false;
      var cs = getComputedStyle(l);
      return cs.maxHeight !== 'none' || cs.overflowY === 'auto';
    })()
  };
})()`)
step('候选层展开，且输入框自动获得焦点（打开就能搜）',
  pickerGeo.open && pickerGeo.focused, JSON.stringify({ focused: pickerGeo.focused }))
step('候选层有自己的滚动上限（标签再多也不把面板顶长）',
  pickerGeo.listScrollable, `opts=${pickerGeo.opts}`)

if (targetName) {
  const q = targetName.slice(0, 1)
  step(`在候选层搜索「${q}」`, await typeInto('.pp-picker-input', q))
  const filtered = await ev(`(function(){
    var names = Array.prototype.map.call(document.querySelectorAll('.pp-opt:not(.pp-opt-new) .pp-opt-name'), function(e){ return (e.textContent||'').trim() });
    var q = ${JSON.stringify(q)}.toLowerCase();
    // 过滤是**大小写不敏感**的（用户搜 tag 不该关心大小写）⇒ 判据也必须不敏感，
    // 否则遇到 url 这种小写标签会假红
    return { count: names.length, allMatch: names.every(function(n){ return n.toLowerCase().indexOf(q) >= 0 }), first: names[0] || '' };
  })()`)
  step('候选按搜索词过滤（不是把全库都列出来）',
    filtered.count > 0 && filtered.allMatch, JSON.stringify(filtered))
  step('点第一个候选（加标签）', await clickSel('.pp-opt:not(.pp-opt-new)'))
  await sleep(900)
  const afterNames = await getTagNames(fewTags.uid)
  step('**回读 API**：标签真存进去了', afterNames.length === beforeNames.length + 1,
    `${beforeNames.length} → ${afterNames.length}`)
  const addedName = filtered.first
  const chipNow = await ev(`(function(){
    var tags = Array.prototype.slice.call(document.querySelectorAll('.pp-tag'));
    return tags.map(function(t){ return (t.querySelector('.pp-tag-name')||{}).textContent || '' });
  })()`)
  step('面板 chips 同步多了这一枚', chipNow.length === afterNames.length,
    `chips=${chipNow.length} api=${afterNames.length}`)

  // 用 chip 上的 × 移除，验证"移除"这条路径也回读
  const removed = await ev(`(function(){
    var tags = Array.prototype.slice.call(document.querySelectorAll('.pp-tag'));
    for (var i = 0; i < tags.length; i++) {
      var n = (tags[i].querySelector('.pp-tag-name') || {}).textContent || '';
      if (n.trim() !== ${JSON.stringify(String(addedName).trim())}) continue;
      var x = tags[i].querySelector('.pp-tag-x');
      if (!x) return null;
      var r = x.getBoundingClientRect();
      return { x: r.left + r.width / 2, y: r.top + r.height / 2 };
    }
    return null;
  })()`)
  if (removed) {
    await clickAt(removed.x, removed.y)
    await sleep(900)
    const finalNames = await getTagNames(fewTags.uid)
    step('点 chip 上的 × 能移除：**回读 API** 也少了一个',
      finalNames.length === beforeNames.length, `${afterNames.length} → ${finalNames.length}`)
  } else {
    step('点 chip 上的 × 能移除', false, '没找到那一枚 chip 的 ×')
  }
} else {
  step('标签候选里有可加的标签', false, '本篇已经占满全库标签，没法验"加一个"')
}

// 别名：chips + 回车提交（旧实现是一行逗号分隔的文本框）
await clickSel('.pp-picker-done')
await sleep(300)
const aliasBefore = await getAliases(fewTags.uid)
const aliasProbe = 'r74验收别名'
step('别名输入框存在（chips + 输入位）', await typeInto('.pp-chip-input', aliasProbe))
await pressEnter()
// `metadata` 的落库走编辑器的自动保存（不是即时 PUT）⇒ 等它真写下去再回读，
// 否则读到的是"提交前"的旧值，会被误判成"没保存"。
await sleep(2400)
const aliasAfter = await getAliases(fewTags.uid)
step('**回读 API**：别名真存进去了',
  aliasAfter.includes(aliasProbe), JSON.stringify(aliasAfter))
const aliasChips = await ev(
  `Array.prototype.map.call(document.querySelectorAll('.pp-chip'), function(c){ return (c.querySelector('.pp-chip-name')||{}).textContent || '' })`,
)
step('别名以 chip 呈现（不是逗号串）', aliasChips.includes(aliasProbe), JSON.stringify(aliasChips))
// 还原：删掉这条别名
const aliasDel = await ev(`(function(){
  var chips = Array.prototype.slice.call(document.querySelectorAll('.pp-chip'));
  for (var i = 0; i < chips.length; i++) {
    var n = (chips[i].querySelector('.pp-chip-name') || {}).textContent || '';
    if (n.trim() !== ${JSON.stringify(aliasProbe)}) continue;
    var x = chips[i].querySelector('.pp-tag-x');
    if (!x) return null;
    var r = x.getBoundingClientRect();
    return { x: r.left + r.width / 2, y: r.top + r.height / 2 };
  }
  return null;
})()`)
if (aliasDel) {
  await clickAt(aliasDel.x, aliasDel.y)
  // 同 addAlias：落库靠编辑器自动保存，等它写完再回读
  await sleep(2600)
}
step('别名也能用 chip 上的 × 移除（还原现场）',
  !(await getAliases(fewTags.uid)).includes(aliasProbe), aliasBefore.length + ' 原有')

// 封面：原生 input 退出视觉层，自绘按钮触发
const coverUI = await ev(`(function(){
  var f = document.querySelector('.pp-file');
  if (!f) return { file: false };
  var cs = getComputedStyle(f);
  var btns = Array.prototype.slice.call(document.querySelectorAll('.pp-btn'));
  var b = btns.filter(function(e){ var r = e.getBoundingClientRect(); return r.width > 0 && r.height > 0 })[0];
  return {
    file: true,
    opacity: cs.opacity, w: cs.width, h: cs.height,
    pointer: cs.pointerEvents,
    tabIndex: f.tabIndex,
    btn: b ? (b.textContent || '').trim() : null,
    btnW: b ? Math.round(b.getBoundingClientRect().width) : 0
  };
})()`)
step('原生 `<input type="file">` 视觉上不可见（opacity 0 + 1px）',
  coverUI.file && coverUI.opacity === '0' && coverUI.w === '1px' && coverUI.h === '1px',
  JSON.stringify({ o: coverUI.opacity, w: coverUI.w, h: coverUI.h }))
step('原生控件也不吃点击、不进 Tab 序列（pointer-events:none + tabindex -1）',
  coverUI.file && coverUI.pointer === 'none' && coverUI.tabIndex === -1,
  `pe=${coverUI.pointer} tab=${coverUI.tabIndex}`)
step('有一个自绘的封面按钮承担动作（文案是"上传封面/更换封面"，不是 UA 的"选择文件"）',
  !!coverUI.btn && /封面/.test(coverUI.btn) && coverUI.btnW > 40, JSON.stringify(coverUI.btn))

// 图标候选默认收起（面板密度）
await openPanel(coverNote?.uid ?? fewTags.uid)
const iconGeo = await ev(`(function(){
  var cur = document.querySelector('.pp-icon-cur');
  return { cur: !!cur, emoji: document.querySelectorAll('.pp-emoji').length };
})()`)
step('图标候选网格默认收起（面板不被 24 枚 emoji 撑长）',
  iconGeo.cur && iconGeo.emoji === 0, JSON.stringify(iconGeo))
await clickSel('.pp-icon-cur')
await sleep(500)
const iconOpen = await ev("document.querySelectorAll('.pp-emoji-btn').length")
step('点当前图标才展开候选网格', iconOpen > 0, `emoji=${iconOpen}`)

// 标签很多时：chips 数 = 本篇标签数，候选仍收起
await openPanel(manyTags.uid)
const manyGeo = await ev(`(function(){
  var pp = document.querySelector('.pp');
  if (!pp) return { pp: false };
  return {
    pp: true,
    chips: pp.querySelectorAll('.pp-tag').length,
    picker: pp.querySelectorAll('.pp-picker').length,
    scrollH: Math.round(pp.scrollHeight),
    clientH: Math.round(pp.clientHeight)
  };
})()`)
step(`标签很多的那篇（${manyTags.tags?.length} 个）：chips 数 = 本篇标签数，候选仍是收起`,
  manyGeo.pp && manyGeo.chips === (manyTags.tags?.length ?? -1) && manyGeo.picker === 0,
  `chips=${manyGeo.chips} picker=${manyGeo.picker} h=${manyGeo.scrollH}/${manyGeo.clientH}`)

// ══════════════════════════════════════════════════════════════════════
// C. 版本历史：分段控件 / 双栏状态由宿主持有（换版本不重置）/ diffstat
// ══════════════════════════════════════════════════════════════════════
//
// 【第七十六轮 · 修假红】前置原来靠"挑库里 version 最大的那篇"，可干净库里每篇
// version 都是 1、`note_versions` 是空的 ⇒ 版本历史弹窗里只有一条"当前版本"，
// 后面"换一个版本看双栏不被打回"的两条前置判据必然红。**判据不许假设前置数据**
// （见 MEMORY 验收方法论），所以这里自己造：
//
//	· `recordVersion` 有 15 分钟去重窗口（"连续敲字不刷屏"，
//	  internal/services/versionService.go:126）⇒ 连续两次 PUT 只会留一版；
//	· 于是临时把 `history_dedup_minutes` 设 0，新建一篇再改两遍正文（每次 PUT
//	  记的是**改动前**的内容）⇒ 稳定得到 2 条历史版本；结束后把偏好改回去。
const prefBefore = (await api('/api/preferences')).data
const VERSION_TITLE = 'ACC 版本历史前置'
const vSeed = (await api('/api/notes', {
  method: 'POST',
  body: { title: VERSION_TITLE, content: '第 0 稿\n\n版本历史判据的种子笔记。' },
})).data
const versioned = vSeed
if (vSeed?.uid) {
  await api('/api/preferences', { method: 'PUT', body: { history_dedup_minutes: 0 } })
  let cur = vSeed
  for (let i = 1; i <= 2; i++) {
    const r = await api('/api/notes/' + vSeed.uid, {
      method: 'PUT',
      body: {
        title: VERSION_TITLE,
        content:
          '第 ' + i + ' 稿\n\n' +
          Array.from({ length: i }, (_, k) => '第 ' + (k + 1) + ' 次修改追加的一段。').join('\n'),
        version: cur.version,
      },
    })
    if (r.data) cur = r.data
  }
  await api('/api/preferences', {
    method: 'PUT',
    body: { history_dedup_minutes: prefBefore?.history_dedup_minutes ?? 15 },
  })
}
const vers = vSeed?.uid
  ? ((await api('/api/notes/' + vSeed.uid + '/versions')).data ?? []).length
  : 0
step(`前置：现造的这篇有 ≥2 个历史版本`, vers >= 2, `versions=${vers} uid=${vSeed?.uid}`)

await cdp.send('Page.navigate', { url: BASE + '/note/' + versioned.uid })
await sleep(2400)
const moreOk = await clickSel('[aria-label="更多"]')
await sleep(520)
const vhOk = await clickSel('[role="menu"] button', '版本历史')
await sleep(1600)
step('打开版本历史', moreOk && vhOk, `more=${moreOk} item=${vhOk}`)

const vhGeo = await ev(`(function(){
  var d = document.querySelector('.vh-dialog');
  var items = document.querySelectorAll('.vh-item');
  if (!d) return { exists: false };
  var r = d.getBoundingClientRect();
  return {
    exists: true, w: Math.round(r.width), h: Math.round(r.height),
    vw: window.innerWidth, vh: window.innerHeight,
    items: items.length
  };
})()`)
step('弹窗尺寸 = min(960, vw−48) × min(680, vh−48)（双栏每半栏够宽）',
  vhGeo.exists &&
    Math.abs(vhGeo.w - Math.min(960, vhGeo.vw - 48)) <= 1 &&
    Math.abs(vhGeo.h - Math.min(680, vhGeo.vh - 48)) <= 1,
  `${vhGeo.w}x${vhGeo.h} 期望=${Math.min(960, vhGeo.vw - 48)}x${Math.min(680, vhGeo.vh - 48)}`)

// 空态：刚打开时**没有选中版本**，右栏不该是一片白
const emptyGeo = await ev(`(function(){
  var e = document.querySelector('.vh-empty');
  return { exists: !!e, hasIcon: !!(e && e.querySelector('svg')), text: e ? (e.textContent||'').trim().length : 0 };
})()`)
step('未选版本时右栏是"图标 + 一句说明"的空态（不是全白）',
  emptyGeo.exists && emptyGeo.hasIcon && emptyGeo.text > 0, JSON.stringify(emptyGeo))

// `DiffTable` 只在**选中版本后**才渲染 —— 先选第一条，再验控件形态
const firstItem = await ev(`(function(){
  var items = Array.prototype.slice.call(document.querySelectorAll('.vh-item'));
  if (!items.length) return null;
  var r = items[0].getBoundingClientRect();
  return { x: r.left + r.width / 2, y: r.top + r.height / 2 };
})()`)
step('选中第一条版本（前置：DiffTable 才会渲染）', !!firstItem && (await (async () => {
  if (!firstItem) return false
  await clickAt(firstItem.x, firstItem.y)
  await sleep(1600)
  return ev("!!document.querySelector('.dt-wrap')")
})()))

const modeGeo = await ev(`(function(){
  var btns = Array.prototype.slice.call(document.querySelectorAll('.dt-mode-btn'));
  return {
    count: btns.length,
    labels: btns.map(function(b){ return b.getAttribute('aria-label') || '' }),
    on: btns.filter(function(b){ return b.classList.contains('is-on') }).map(function(b){ return b.getAttribute('aria-label') }),
    pressed: btns.map(function(b){ return b.getAttribute('aria-pressed') }),
    gap: (function(){
      if (btns.length < 2) return null;
      var a = btns[0].getBoundingClientRect(), b = btns[1].getBoundingClientRect();
      return Math.round(b.left - a.right);
    })()
  };
})()`)
step('视图切换是**两枚一组的图标分段控件**（不是两个并排文字按钮）',
  modeGeo.count === 2 && modeGeo.labels.join('|') === '单栏对比|双栏对比',
  JSON.stringify(modeGeo.labels))
step('分段控件是连体的（两枚之间零间隙，共享一条内分隔线）',
  modeGeo.gap === 0, `gap=${modeGeo.gap}`)
step('默认单栏，且 `aria-pressed` 互斥',
  modeGeo.on.join('|') === '单栏对比' && modeGeo.pressed.join('|') === 'true|false',
  `on=${modeGeo.on} pressed=${modeGeo.pressed}`)

step('点「双栏对比」', await clickSel('[aria-label="双栏对比"]'))
await sleep(700)
const splitGeo = await ev(`(function(){
  var t = document.querySelector('.dt-table.dt-split');
  var on = Array.prototype.slice.call(document.querySelectorAll('.dt-mode-btn.is-on'))
    .map(function(b){ return b.getAttribute('aria-label') });
  return { split: !!t, on: on, cols: document.querySelectorAll('.dt-split-head th').length };
})()`)
step('切到双栏：渲染出 `.dt-table.dt-split`，按钮态跟着走',
  splitGeo.split && splitGeo.on.join('|') === '双栏对比',
  `split=${splitGeo.split} on=${splitGeo.on}`)
step('双栏有左右两栏表头（不是把单栏表格换个类名）', splitGeo.cols >= 2, `th=${splitGeo.cols}`)

// 用户报的那条：换一个版本，双栏不许被打回单栏。
// 判据用 20ms 轮询记录 `.dt-wrap` **有没有消失过** —— 只"切换完再看一眼"会把
// "碰巧没卸载"读成通过，而真正的缺陷正是加载态把整张表卸载了。
await ev(`(function(){
  window.__dtProbe = { missed: 0, ticks: 0, sawLoading: 0, start: Date.now() };
  if (window.__dtTimer) clearInterval(window.__dtTimer);
  window.__dtTimer = setInterval(function(){
    if (Date.now() - window.__dtProbe.start > 6000) { clearInterval(window.__dtTimer); return }
    window.__dtProbe.ticks++;
    if (!document.querySelector('.dt-wrap')) window.__dtProbe.missed++;
    if (document.querySelector('.dt-loading')) window.__dtProbe.sawLoading++;
  }, 20);
})()`)
const picked = await ev(`(function(){
  var items = Array.prototype.slice.call(document.querySelectorAll('.vh-item'));
  if (items.length < 2) return { ok: false, n: items.length };
  var r = items[1].getBoundingClientRect();
  return { ok: true, n: items.length, x: r.left + r.width / 2, y: r.top + r.height / 2 };
})()`)
step('左侧还有别的版本可切（前置）', !!picked.ok, `items=${picked.n}`)
if (picked.ok) {
  await clickAt(picked.x, picked.y)
  await sleep(2200)
}
const afterSwitch = await ev(`(function(){
  var on = Array.prototype.slice.call(document.querySelectorAll('.dt-mode-btn.is-on'))
    .map(function(b){ return b.getAttribute('aria-label') });
  var pressed = Array.prototype.slice.call(document.querySelectorAll('.dt-mode-btn'))
    .map(function(b){ return b.getAttribute('aria-pressed') });
  return {
    split: !!document.querySelector('.dt-table.dt-split'),
    on: on, pressed: pressed,
    probe: window.__dtProbe || null
  };
})()`)
step('**选另一个版本后仍是双栏**（用户报的缺陷：不许被打回单栏）',
  afterSwitch.split && afterSwitch.on.join('|') === '双栏对比',
  `split=${afterSwitch.split} on=${afterSwitch.on}`)
step('分段控件的 `aria-pressed` 没有回退',
  afterSwitch.pressed.join('|') === 'false|true', JSON.stringify(afterSwitch.pressed))
step('切换过程中表格**没有被卸载**（工具栏一直在，只有正文区换成提示）',
  !!afterSwitch.probe && afterSwitch.probe.missed === 0,
  `missed=${afterSwitch.probe?.missed}/${afterSwitch.probe?.ticks} 见到加载态=${afterSwitch.probe?.sawLoading}`)

// diffstat：方块 + 等宽数字（不是 999px 胶囊）
const statGeo = await ev(`(function(){
  var add = document.querySelector('.vh-chip.add');
  var del = document.querySelector('.vh-chip.del');
  if (!add) return { found: false };
  var cs = getComputedStyle(add), r = add.getBoundingClientRect();
  return {
    found: true,
    addText: (add.textContent || '').trim(),
    delText: del ? (del.textContent || '').trim() : '',
    radius: parseFloat(cs.borderRadius) || 0,
    h: Math.round(r.height),
    numeric: cs.fontVariantNumeric || ''
  };
})()`)
step('改动统计是 `+N −M` 两个计数',
  !!statGeo.found && /^\+\d+$/.test(statGeo.addText) && (!statGeo.delText || /^−\d+$/.test(statGeo.delText)),
  `${statGeo.addText} ${statGeo.delText}`)
step('计数用方块底色（圆角 ≤ 6px，不是 999px 胶囊）',
  !!statGeo.found && statGeo.radius <= 6 && statGeo.h <= 24,
  `radius=${statGeo.radius} h=${statGeo.h}`)
step('计数用等宽数字（上下两个版本对比时数位对齐）',
  !!statGeo.found && /tabular-nums/.test(statGeo.numeric), statGeo.numeric)

const footGeo = await ev(`(function(){
  var hint = document.querySelector('.vh-foot-hint');
  var acts = document.querySelector('.vh-foot-acts');
  return {
    hint: hint ? (hint.textContent || '').trim() : null,
    acts: acts ? acts.querySelectorAll('button').length : 0
  };
})()`)
step('页脚先讲后果（恢复前会存一份），动作收在右侧一组',
  !!footGeo.hint && /版本历史/.test(footGeo.hint) && footGeo.acts === 2,
  JSON.stringify(footGeo))

// ── 还原前置 ───────────────────────────────────────────────────────────
if (!pinWasSet) await api('/api/notes/' + longTitle.uid + '/pin', { method: 'PUT', body: { value: false } })
// 封面笔记的图标是本脚本补的（造"封面 + 图标"的卡片）⇒ 还原成原来的 metadata
if (coverMetaBefore && coverNote?.uid) {
  const cur = (await api('/api/notes/' + coverNote.uid)).data
  await api('/api/notes/' + coverNote.uid, {
    method: 'PUT',
    body: { title: cur.title, content: cur.content, metadata: coverMetaBefore, version: cur.version },
  })
}
// 版本历史那篇是本节自己造的（标题带 `ACC ` 前缀，只用于造前置）⇒ 用完删掉，
// 否则每跑一次库里多一篇，看板/列表类判据会被累积数据影响。
if (vSeed?.uid) {
  await api('/api/notes/' + vSeed.uid + '/trash', { method: 'PUT' })
  await api('/api/notes/' + vSeed.uid + '/permanent', { method: 'DELETE' })
}
// 标签也是本脚本造的（造"标签很多"的现场）⇒ 一并删掉
for (const id of tagFixture) await api('/api/tags/' + id, { method: 'DELETE' })

const errs = await ev('window.__errs || []')
step('全程无 console.error', Array.isArray(errs) && errs.length === 0, JSON.stringify(errs).slice(0, 300))

await cdp.close()

const fail = results.filter((r) => !r.ok).length
console.log(`\n卡片视图 / 属性面板 / 版本历史（第七十四轮）：${results.length - fail}/${results.length} 通过`)
process.exit(fail === 0 ? 0 : 1)
