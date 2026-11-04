// 第七十三轮 · 专项判据（acc-ui38）：**选择态提示的寿命**。
//
// 用户原话："第二栏点击选择后，这是没有选择任何笔记，就点击移动，会提示'请先勾选
// 笔记，再执行批量操作'，然后这是点击完成按钮，'请先勾选笔记，再执行批量操作'
// 仍然残留，点击完成应当关闭一些与选择有关的状态，包括提示信息。"
//
// 这条缺陷有两个容易"看起来修好了"的假象：
//   ① 只把提示从 `errorText` 挪到 `selectError`，但退出路径的清空写在
//      `exitSelectMode()` 的 early return **之后** —— "没勾选就点移动 → 点完成"
//      恰好走的就是那条 early return，提示照旧残留。
//   ② 只清提示、不清选择态本身 —— 操作条还在，用户以为还在多选态。
// 判据因此必须**分路径**验，并且以"提示彻底从 DOM 上消失"为准（不是空字符串）。
//
// 另钉两件反向的事：
//   · 没有选中时点"移动"**不许发** `POST /api/notes/batch`（发出去就是真删/真移动）；
//   · 选中集一变（用户把该勾的勾上了），旧提示**立刻作废**，不能继续否定已做对的动作。
//
// 前置：服务在跑（`ACC_PORT`，默认 18081）、库里有 ≥1 篇笔记与 ≥1 个文件夹。
// 用法：node scripts/ui/acc-ui38.mjs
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

const cdp = await launch({ url: BASE, cookie: COOKIE, port: 9471, width: WIDTH, height: HEIGHT })
await cdp.setViewport(WIDTH, HEIGHT)
const ev = (s) => cdp.evalJs(s)

/*
 * fetch 钩子必须在**导航之前**注入。
 *
 * 这条判据要证明"没勾选就点移动"没有真的发批量请求 —— 只看界面提示不够：
 * 提示对了但请求也发出去了，是更糟的结果（数据已经被移动了）。
 */
await cdp.send('Page.addScriptToEvaluateOnNewDocument', {
  source: `
    window.__batch = 0;
    var _f = window.fetch;
    window.fetch = function (input, init) {
      try {
        var u = typeof input === 'string' ? input : (input && input.url) || '';
        var m = (init && init.method) || (input && input.method) || 'GET';
        if (u.indexOf('/api/notes/batch') >= 0 && m.toUpperCase() === 'POST') window.__batch++;
      } catch (e) {}
      return _f.apply(this, arguments);
    };
  `,
})
await cdp.send('Page.navigate', { url: BASE + '/' })
await sleep(2600)
await ev(`window.__errs = []; (function(){ var oe = console.error; console.error = function(){ window.__errs.push(Array.prototype.slice.call(arguments).map(String).join(' ')); oe.apply(console, arguments) } })()`)

async function clickAt(x, y) {
  await cdp.send('Input.dispatchMouseEvent', { type: 'mouseMoved', x, y })
  await cdp.send('Input.dispatchMouseEvent', { type: 'mousePressed', x, y, button: 'left', clickCount: 1 })
  await cdp.send('Input.dispatchMouseEvent', { type: 'mouseReleased', x, y, button: 'left', clickCount: 1 })
}

/**
 * 找**可见**元素（或其内部按钮）的中心点。
 *
 * 同一个 aria-label 在标题栏与底栏各有一份，`querySelector` 常命中零尺寸的隐藏
 * 副本 —— 点它等于什么都没点，而 rect 仍然非零（假绿的标准制造法）。
 */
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

/** 提示文案：`null` 表示 DOM 上**没有**这条提示（与"空字符串"是两件事）。 */
const errText = () =>
  ev(`(function(){var e=document.querySelector('.list-error');return e?(e.textContent||'').trim():null})()`)
const actbarOpen = () => ev("!!document.querySelector('.list-actbar')")
const selCount = () =>
  ev(`(function(){var e=document.querySelector('.list-count');return e?(e.textContent||'').trim():null})()`)

// ── 前置 ──────────────────────────────────────────────────────────────
const cards = await ev("document.querySelectorAll('.card').length")
step('前置：列表有卡片可操作', cards >= 1, `cards=${cards}`)
step('前置：初始没有选择态提示', (await errText()) === null)
step('点「多选」进入选择态', await clickSel('[aria-label="多选"]'))
await sleep(500)
step('选择态：底部出现批量操作条，已选 0 篇', (await actbarOpen()) && (await selCount()) === '已选 0 篇', `sel=${await selCount()}`)

// ── 1 没勾选就点「移动」 ───────────────────────────────────────────────
step('点操作条的「移动」', await clickSel('.list-actbar .act-btn', '移动'))
await sleep(600)
const e1 = await errText()
step('出现提示「请先勾选笔记，再执行批量操作」', e1 === '请先勾选笔记，再执行批量操作', JSON.stringify(e1))
step(
  '**没有**发出批量请求（没有选中就不该动数据）',
  (await ev('window.__batch || 0')) === 0,
  `batch=${await ev('window.__batch || 0')}`,
)
step('也没有弹出目标选择框', !(await ev("!!document.querySelector('.pick')")))

// ── 2 点「完成」退出：提示必须消失（用户报的那条路径）────────────────────
step('点标题栏的「退出多选」（完成）', await clickSel('[aria-label="退出多选"]'))
await sleep(600)
step('退出后：批量操作条消失', !(await actbarOpen()))
const e2 = await errText()
step(
  '退出后：**提示也从 DOM 上消失**（不是留着空壳）',
  e2 === null,
  JSON.stringify(e2),
)

// ── 3 再进来：不许有残留 ───────────────────────────────────────────────
step('再次点「多选」', await clickSel('[aria-label="多选"]'))
await sleep(500)
step('重进选择态：没有任何残留提示', (await errText()) === null, JSON.stringify(await errText()))

// ── 4 选中集一变，旧提示立刻作废 ───────────────────────────────────────
step('再点一次「移动」制造提示', await clickSel('.list-actbar .act-btn', '移动'))
await sleep(500)
step('提示已出现（前置）', (await errText()) !== null, JSON.stringify(await errText()))
const firstTitle = await ev(
  "(function(){var c=document.querySelector('.card');var t=c&&c.querySelector('.card-title');return t?(t.textContent||'').trim():''})()",
)
step(
  `勾选第一篇（${firstTitle}）`,
  await clickSel(`[aria-label="选择 ${firstTitle}"]`),
)
await sleep(600)
step('勾选后：旧提示立刻作废（不能继续否定已经做对的动作）', (await errText()) === null, JSON.stringify(await errText()))
step('勾选后：已选计数变成 1 篇', (await selCount()) === '已选 1 篇', JSON.stringify(await selCount()))

// ── 5 另一条退出路径：导航切换 ─────────────────────────────────────────
//
// 第二十五轮立的规矩：切换列表上下文（换文件夹 / 换视图）即退出多选。提示同理。
step('再制造一次提示（先取消勾选再点移动）', await clickSel(`[aria-label="选择 ${firstTitle}"]`))
await sleep(400)
step('点「移动」（此时已 0 篇）', await clickSel('.list-actbar .act-btn', '移动'))
await sleep(500)
step('提示又出现（前置）', (await errText()) !== null, JSON.stringify(await errText()))
step('点左栏的「收件箱」切换视图', await clickSel('.side-item', '收件箱'))
await sleep(1400)
const e3 = await errText()
step(
  '导航切换（第二条退出路径）同样清掉提示',
  e3 === null && !(await actbarOpen()),
  `err=${JSON.stringify(e3)} actbar=${await actbarOpen()}`,
)

const errs = await ev('window.__errs || []')
step('全程无 console.error', Array.isArray(errs) && errs.length === 0, JSON.stringify(errs).slice(0, 300))

await cdp.close()

const fail = results.filter((r) => !r.ok).length
console.log(`\n选择态提示的生命周期（第七十三轮）：${results.length - fail}/${results.length} 通过`)
process.exit(fail === 0 ? 0 : 1)
