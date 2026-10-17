// M3.5 【手动 10】搜索上限横幅（3.3）· 独立 CDP 验证
// 判据：命中 >1000（SearchTotalCap）时结果区顶部显示"结果过多，仅显示前 1000 条"横幅；
//      再往下不再加载（J24：由 total 决定，不是只看 offset 上限）。
// 数据准备：造 1010 篇标题含「上限测试词」的笔记，scope=title 命中 → total=1010 > 1000。
import { arg, launch, sleep } from './cdp.mjs'

const URL_ = arg('url', 'http://127.0.0.1:18080')
const COOKIE = arg('cookie', '')
const KW = '上限测试词'
const PREFIX = 'ACC-上限词-'
const NEED = 1010

let pass = 0
let fail = 0
const fails = []
function step(name, ok, detail) {
  if (ok) {
    pass += 1
    console.log(`  PASS ${name}${detail ? ' — ' + detail : ''}`)
  } else {
    fail += 1
    fails.push(name)
    console.log(`  FAIL ${name}${detail ? ' — ' + detail : ''}`)
  }
}
async function waitFor(cdp, js, tries = 40, gap = 250) {
  for (let i = 0; i < tries; i += 1) {
    let v = null
    try {
      v = await cdp.evalJs(js)
    } catch {
      v = null
    }
    if (v) return v
    await sleep(gap)
  }
  return null
}

const cdp = await launch({ url: URL_, cookie: COOKIE, width: 1280, height: 900 })
try {
  await cdp.send('Page.navigate', { url: URL_ })
  await waitFor(cdp, 'document.querySelectorAll(".card").length >= 1')

  // 清理残留（上一轮可能造过）
  const cleanAll = async () => {
    let removed = 0
    for (let k = 0; k < 30; k += 1) {
      const r = await cdp.evalJs(`(async function () {
        var res = await fetch('/api/notes?limit=200', { headers: { 'X-Notes-Client': '1' } });
        var j = await res.json();
        var list = (j.data || []).filter(function (n) { return (n.title || '').indexOf('${PREFIX}') === 0; });
        if (list.length === 0) return 0;
        for (var i = 0; i < list.length; i++) {
          await fetch('/api/notes/' + encodeURIComponent(list[i].uid) + '/permanent', {
            method: 'DELETE', headers: { 'X-Notes-Client': '1' },
          });
        }
        return list.length;
      })()`)
      removed += Number(r) || 0
      if (!r) break
    }
    return removed
  }

  const t0 = Date.now()
  console.log('清理残留...')
  console.log('  已清理 ' + (await cleanAll()) + ' 篇')

  // 造 1010 篇
  const existing = await cdp.evalJs(`(async function () {
    var res = await fetch('/api/search?q=' + encodeURIComponent('${KW}') + '&scope=title&offset=0&limit=1', { headers: { 'X-Notes-Client': '1' } });
    var j = await res.json();
    return j.total || 0;
  })()`)
  console.log('现有命中 total=' + existing)
  let made = 0
  const batches = Math.ceil((NEED - Number(existing)) / 100)
  for (let b = 0; b < batches; b += 1) {
    const n = await cdp.evalJs(`(async function () {
      var ok = 0;
      for (var i = 0; i < 100; i++) {
        var r = await fetch('/api/notes', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json', 'X-Notes-Client': '1' },
          body: JSON.stringify({ title: '${PREFIX}' + (${b} * 100 + i), content: '${KW} 正文 ' + (${b} * 100 + i) }),
        });
        if (r.ok) ok++;
      }
      return ok;
    })()`)
    made += Number(n) || 0
    console.log('  批次 ' + (b + 1) + '/' + batches + ' 造 ' + n + ' 篇（累计 ' + made + '，用时 ' + ((Date.now() - t0) / 1000).toFixed(1) + 's）')
  }

  // 打开搜索并输入
  await cdp.send('Page.navigate', { url: URL_ })
  await waitFor(cdp, 'document.querySelectorAll(".card").length >= 1')
  await cdp.evalJs(`window.dispatchEvent(new KeyboardEvent('keydown', { key: 'k', ctrlKey: true, bubbles: true }))`)
  await waitFor(cdp, "!!document.querySelector('.sp-input')")
  await cdp.evalJs(`(function () {
    var i = document.querySelector('.sp-input');
    i.value = '${KW}';
    i.dispatchEvent(new Event('input', { bubbles: true }));
  })()`)
  await waitFor(cdp, "document.querySelectorAll('.sp-item').length > 0", 40, 300)
  await sleep(600)

  const s1 = await cdp.evalJs(`(function () {
    var w = document.querySelector('.sp-warn');
    return {
      warn: !!w,
      warnText: w ? w.textContent.trim() : '',
      total: (document.querySelector('.sp-total') || {}).textContent || '',
      items: document.querySelectorAll('.sp-item').length,
    };
  })()`)
  step('手动10 命中>1000 时显示上限横幅', s1.warn && /1000/.test(s1.warnText), JSON.stringify(s1))
  step('手动10 横幅文案含「前 1000 条 / 收窄」', /仅显示前 1000 条/.test(s1.warnText) && /收窄/.test(s1.warnText), s1.warnText)

  // 一直翻到底
  let clicks = 0
  for (let i = 0; i < 30; i += 1) {
    const more = await cdp.evalJs("!!document.querySelector('.sp-more')")
    if (!more) break
    await cdp.evalJs("document.querySelector('.sp-more').click()")
    clicks += 1
    await sleep(400)
  }
  const s2 = await cdp.evalJs(`(function () {
    return {
      items: document.querySelectorAll('.sp-item').length,
      more: !!document.querySelector('.sp-more'),
      end: (document.querySelector('.sp-end') || {}).textContent || '',
      warn: !!document.querySelector('.sp-warn'),
    };
  })()`)
  step('手动10 翻到底后不再加载（sp-more 消失）', !s2.more, `点击 ${clicks} 次，items=${s2.items}`)
  step('手动10 结束文案区分硬上限（含「上限 1000」）', /上限 1000/.test(s2.end), s2.end.trim())
  step('手动10 到底后 items 恰为 1000（total 被钳到 cap）', s2.items === 1000, `items=${s2.items}`)

  // 清场
  const rm = await cleanAll()
  console.log('清场删除 ' + rm + ' 篇，总用时 ' + ((Date.now() - t0) / 1000).toFixed(1) + 's')
} finally {
  cdp.close()
}
console.log(`\nHASMORE: pass=${pass} fail=${fail}${fail ? ' FAILED=' + fails.join(' | ') : ''}`)
process.exit(fail === 0 ? 0 : 1)
