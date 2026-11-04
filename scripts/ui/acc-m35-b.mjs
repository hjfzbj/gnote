// M3.5 验收 · CDP 脚本 B：右键菜单 / 多选 / 图片尺寸与放大（第 6 节手动 12 / 13 / 14）
import { arg, launch, sleep } from './cdp.mjs'

const URL_ = arg('url', 'http://127.0.0.1:18080')
const COOKIE = arg('cookie', '')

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
const MENU_JS = `(function () {
  return Array.from(document.querySelectorAll('.ctx-item')).map(function (i) {
    return i.textContent.trim().split('\\n')[0].trim();
  });
})()`
async function ctxMenu(cdp, selector, nth = 0) {
  await cdp.evalJs(`(function () {
    var els = Array.from(document.querySelectorAll('${selector}'));
    var el = els[${nth}];
    if (!el) return;
    var r = el.getBoundingClientRect();
    el.dispatchEvent(new MouseEvent('contextmenu', {
      bubbles: true, cancelable: true,
      clientX: Math.round(r.left + 12), clientY: Math.round(r.top + 8),
    }));
  })()`)
  await sleep(500)
  return (await cdp.evalJs(MENU_JS)) || []
}
async function closeMenu(cdp) {
  await cdp.evalJs(`(function () {
    var m = document.querySelector('.ctx');
    if (m && m.parentElement) {
      document.dispatchEvent(new MouseEvent('mousedown', { bubbles: true }));
    }
    document.body.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
  })()`)
  await sleep(300)
}

const cdp = await launch({ url: URL_, cookie: COOKIE, width: 1280, height: 900 })
try {
  await cdp.send('Page.navigate', { url: URL_ })
  await waitFor(cdp, 'document.querySelectorAll(".card").length >= 3')

  // ── 手动 12.1：列表卡片右键九项（4.4.3.1）─────────────────────────
  console.log('\n== 手动 12.1：列表卡片右键九项 ==')
  let items = await ctxMenu(cdp, '.card-main')
  const need9 = ['打开', '复制副本', '合并至', '移动到', '置顶', '收藏', '归档', '移入回收站', '版本历史']
  const miss9 = need9.filter((t) => !items.some((i) => i.indexOf(t) >= 0))
  step('手动12 卡片右键九项齐全', miss9.length === 0, `实际 ${items.length} 项${miss9.length ? ' 缺=' + miss9.join('/') : ''}`)
  await closeMenu(cdp)

  // ── 手动 12.2：文件夹节点右键六项 ─────────────────────────────────
  console.log('\n== 手动 12.2：文件夹节点右键六项 ==')
  const folderSel = '.side-tree .side-node, .side-node'
  items = await ctxMenu(cdp, '.side-tree .side-node')
  if (items.length === 0) items = await ctxMenu(cdp, '.side-node')
  const need6 = ['新建子文件夹', '重命名', '移动到', '上移', '下移', '删除']
  const miss6 = need6.filter((t) => !items.some((i) => i.indexOf(t) >= 0))
  step('手动12 文件夹右键六项齐全', miss6.length === 0, `实际 ${items.length} 项${miss6.length ? ' 缺=' + miss6.join('/') : ''}`)
  await closeMenu(cdp)

  // ── 手动 12.3：标签右键三项 ───────────────────────────────────────
  // 注意：种子不建标签，现存的标签树顶层是**虚拟分组节点**（id === null，
  // 按设计不弹菜单 —— 分组不是实体，重命名/删除无从谈起）。故先造一个真实标签。
  console.log('\n== 手动 12.3：标签右键三项 ==')
  const tagMade = await cdp.evalJs(`(async function () {
    var r = await fetch('/api/tags', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', 'X-Notes-Client': '1' },
      body: JSON.stringify({ name: 'ACC-标签验收' }),
    });
    return r.ok || r.status === 409;
  })()`)
  step('前置 造真实标签「ACC-标签验收」', !!tagMade, tagMade ? '已创建' : 'POST /api/tags 失败')
  await cdp.send('Page.navigate', { url: URL_ })
  await waitFor(cdp, 'document.querySelectorAll(".card").length >= 1')
  await sleep(600)
  const tagCount = await cdp.evalJs(`(function () {
    return Array.from(document.querySelectorAll('.side-node')).filter(function (n) { return !!n.querySelector('.side-dot'); }).length;
  })()`)
  const tagItems = await cdp.evalJs(`(function () {
    var tag = Array.from(document.querySelectorAll('.side-node')).find(function (n) {
      return !!n.querySelector('.side-dot') && n.textContent.indexOf('ACC-标签验收') >= 0;
    });
    if (!tag) return 0;
    var r = tag.getBoundingClientRect();
    tag.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: Math.round(r.left + 12), clientY: Math.round(r.top + 8) }));
    return 1;
  })()`)
  await sleep(600)
  items = tagItems ? (await cdp.evalJs(MENU_JS)) || [] : []
  const need3 = ['重命名', '改色', '删除']
  const miss3 = need3.filter((t) => !items.some((i) => i.indexOf(t) >= 0))
  step('手动12 标签右键三项齐全', tagItems === 1 && miss3.length === 0,
    `标签节点 ${tagCount} 个，菜单 ${items.length} 项${miss3.length ? ' 缺=' + miss3.join('/') : ''}`)
  await closeMenu(cdp)

  // ── 手动 13：桌面端多选 ───────────────────────────────────────────
  console.log('\n== 手动 13：桌面端多选 ==')
  const before = await cdp.evalJs('location.pathname')
  // 修饰键点击的监听在 .card-main 上（NoteCard.onCardClick），裸跳转走
  // .card-title 的 router-link —— 两条路径分别测，合成事件从 .card-title 冒泡即可。
  await cdp.evalJs(`(function () {
    var ts = Array.from(document.querySelectorAll('.card-title'));
    [0, 1].forEach(function (i) {
      ts[i].dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true, ctrlKey: true }));
    });
  })()`)
  await sleep(700)
  const sel2 = await cdp.evalJs("document.querySelectorAll('.card-selected').length")
  const path2 = await cdp.evalJs('location.pathname')
  step('手动13 Ctrl+点：两张选中且未跳转', sel2 === 2 && path2 === before, `选中=${sel2} path=${path2}`)
  const bar = await cdp.evalJs("!!document.querySelector('.list-actbar')")
  step('手动13 多选后出现批量操作条', bar, bar ? '.list-actbar 已渲染' : '未渲染')

  await cdp.evalJs(`(function () {
    var ts = Array.from(document.querySelectorAll('.card-title'));
    // 判据不许假设前置数据：库里不足 6 篇时退回最后一篇（干净 seed 只有 5 篇，
    // 写死 ts[5] 会 TypeError 直接崩，后面的判据全跑不到）
    var i = Math.min(5, ts.length - 1);
    if (i < 2 || !ts[i]) return;
    ts[i].dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true, shiftKey: true }));
  })()`)
  await sleep(700)
  const selN = await cdp.evalJs("document.querySelectorAll('.card-selected').length")
  step('手动13 Shift+点：区间选中（>2 张）', selN > 2, `选中=${selN}`)

  // 裸点击：照常跳转（走 router-link，不带修饰键）
  await cdp.evalJs(`(function () {
    var ts = Array.from(document.querySelectorAll('.card-title'));
    ts[0].click();
  })()`)
  await sleep(1200)
  const path3 = await cdp.evalJs('location.pathname')
  step('手动13 裸点击照常跳进笔记', /^\/note\//.test(path3), `path=${path3}`)

  // ── 手动 12.4：编辑器选区菜单（格式六项 + 复制/剪贴）──────────────
  console.log('\n== 手动 12.4：编辑器选区菜单 ==')
  const inNote = await waitFor(cdp, "!!document.querySelector('.np-body, .cm-host')", 30, 300)
  if (!inNote) {
    step('手动12 进入笔记（前置）', false, '未进入笔记页，后续选区菜单跳过')
  } else {
  await cdp.evalJs(`(function () {
    var b = document.querySelector('button[aria-label="编辑"]');
    if (b) b.click();
  })()`)
  const hasCm = await waitFor(cdp, "!!document.querySelector('.cm-content')", 30, 300)
  await sleep(900)
  if (hasCm) {
    await cdp.evalJs(`(function () {
      var el = document.querySelector('.cm-content');
      el.focus();
      var line = el.querySelector('.cm-line');
      if (!line || !line.firstChild) return;
      var r = document.createRange();
      r.setStart(line.firstChild, 0);
      r.setEnd(line.firstChild, Math.min(6, (line.firstChild.textContent || '').length));
      var s = window.getSelection();
      s.removeAllRanges();
      s.addRange(r);
      el.dispatchEvent(new Event('selectionchange', { bubbles: true }));
    })()`)
  }
  const ft = hasCm ? await waitFor(cdp, "!!document.querySelector('.ft')", 20, 300) : null
  // 六项格式按钮是**图标/短标**（B / I / H / 🔗 / <> / H2），语义在 title 上
  const ftBtns = ft ? (await cdp.evalJs(`(function () {
    return Array.from(document.querySelectorAll('.ft .ft-btn')).map(function (b) {
      return (b.getAttribute('title') || '') + '|' + b.textContent.trim();
    });
  })()`)) || [] : []
  const needFmt = ['加粗', '斜体', '高亮', '链接', '代码', '标题']
  const missFmt = needFmt.filter((t) => !ftBtns.some((b) => b.indexOf(t) >= 0))
  const hasCopy = ftBtns.some((b) => b.indexOf('复制') >= 0)
  const hasCut = ftBtns.some((b) => b.indexOf('剪贴') >= 0)
  step('手动12 编辑器选区菜单：格式六项', ftBtns.length > 0 && missFmt.length === 0,
    `按钮=${ftBtns.join('/')}${missFmt.length ? ' 缺=' + missFmt.join('/') : ''}`)
  step('手动12 编辑器选区菜单：含复制/剪贴', hasCopy && hasCut, `复制=${hasCopy} 剪贴=${hasCut}`)
  }

  // ── 手动 14：预览区图片尺寸与放大 ─────────────────────────────────
  console.log('\n== 手动 14：预览区图片尺寸与放大 ==')
  // 造一篇正文含附件图片的笔记
  const made = await cdp.evalJs(`(async function () {
    var c = document.createElement('canvas');
    c.width = 400; c.height = 200;
    var g = c.getContext('2d');
    g.fillStyle = '#888'; g.fillRect(0, 0, 400, 200);
    var blob = await new Promise(function (res) { c.toBlob(res, 'image/png'); });
    var r0 = await fetch('/api/notes', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', 'X-Notes-Client': '1' },
      body: JSON.stringify({ title: 'ACC-图片验收', content: '# 图片验收\\n\\n占位。' }),
    });
    if (!r0.ok) return null;
    var n = (await r0.json()).data || (await r0.json());
    var uid = n.uid || n.data.uid;
    var form = new FormData();
    form.append('file', blob, 'acc.png');
    var r1 = await fetch('/api/attachments?noteUid=' + encodeURIComponent(uid), {
      method: 'POST', headers: { 'X-Notes-Client': '1' }, body: form,
    });
    if (!r1.ok) return null;
    var att = (await r1.json()).data || (await r1.json());
    var auid = att.uid;
    var full = await (await fetch('/api/notes/' + uid, { headers: { 'X-Notes-Client': '1' } })).json();
    var cur = full.data || full;
    var r2 = await fetch('/api/notes/' + uid, {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json', 'X-Notes-Client': '1' },
      body: JSON.stringify({
        title: 'ACC-图片验收',
        content: '# 图片验收\\n\\n![验收图](/api/attachments/' + auid + '/content)\\n',
        version: cur.version,
      }),
    });
    return r2.ok ? uid : null;
  })()`)
  if (!made) {
    step('手动14 造图片笔记', false, 'POST /api/attachments 或 PUT 失败')
  } else {
    await cdp.evalJs(`(function () {
      history.pushState({}, '', '/note/${made}');
      window.dispatchEvent(new PopStateEvent('popstate', { state: history.state }));
    })()`)
    await waitFor(cdp, "!!document.querySelector('.np-body, .cm-host')")
    // 上一步把视图切成了编辑态（组件复用会保留 mode），这里显式回到预览态
    await cdp.evalJs(`(function () {
      var b = document.querySelector('button[aria-label="预览"]');
      if (b) b.click();
    })()`)
    const hasImg = await waitFor(cdp, "!!document.querySelector('.np-body img')", 30, 300)
    if (!hasImg) {
      const dump = await cdp.evalJs(`(function () {
        var b = document.querySelector('.np-body');
        return b ? b.innerHTML.slice(0, 400) : 'NO_NP_BODY';
      })()`)
      step('手动14 预览区渲染出附件图片', false, dump)
    } else {
    await sleep(800)
    const w0 = await cdp.evalJs("Math.round(document.querySelector('.np-body img').getBoundingClientRect().width)")
    // 右键图片 → 三档菜单
    await cdp.evalJs(`(function () {
      var img = document.querySelector('.np-body img');
      var r = img.getBoundingClientRect();
      img.dispatchEvent(new MouseEvent('contextmenu', {
        bubbles: true, cancelable: true,
        clientX: Math.round(r.left + 10), clientY: Math.round(r.top + 10),
      }));
    })()`)
    await sleep(500)
    const imgItems = (await cdp.evalJs(MENU_JS)) || []
    const missImg = ['显示尺寸：小', '显示尺寸：中', '显示尺寸：原图'].filter((t) => !imgItems.some((i) => i.indexOf(t) >= 0))
    step('手动14 预览图片右键：三档尺寸菜单', missImg.length === 0, `${imgItems.join('/')}${missImg.length ? ' 缺=' + missImg.join('/') : ''}`)

    // 选「小」→ 图片真的变小
    await cdp.evalJs(`(function () {
      var b = Array.from(document.querySelectorAll('.ctx-item')).find(function (i) { return i.textContent.indexOf('显示尺寸：小') >= 0; });
      if (b) b.click();
    })()`)
    await sleep(1200)
    const w1 = await cdp.evalJs("Math.round(document.querySelector('.np-body img').getBoundingClientRect().width)")
    const cls1 = await cdp.evalJs("document.querySelector('.np-body img').className")
    step('手动14 选「小」后图片真的变小', w1 > 0 && w1 < w0, `${w0} -> ${w1} class=${cls1}`)

    // 点图片 → lightbox（只弹一个）
    await cdp.evalJs("document.querySelector('.np-body img').click()")
    await sleep(700)
    const lb = await cdp.evalJs(`(function () {
      return {
        n: document.querySelectorAll('.lightbox').length,
        lock: document.documentElement.classList.contains('lightbox-open'),
      };
    })()`)
    step('手动14 点图片弹出 lightbox 且只一个', lb.n === 1, `数量=${lb.n}`)
    step('手动14 lightbox 打开时锁滚动', lb.lock, `html.lightbox-open=${lb.lock}`)
    // 点遮罩关闭
    await cdp.evalJs(`(function () {
      var o = document.querySelector('.lightbox');
      var r = o.getBoundingClientRect();
      o.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true, clientX: 8, clientY: 8 }));
    })()`)
    await sleep(600)
    const lb2 = await cdp.evalJs("document.querySelectorAll('.lightbox').length")
    step('手动14 点遮罩关闭 lightbox', lb2 === 0, `剩余=${lb2}`)
    // 再开 → Esc 关闭
    await cdp.evalJs("document.querySelector('.np-body img').click()")
    await sleep(600)
    await cdp.evalJs("document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))")
    await sleep(600)
    const lb3 = await cdp.evalJs("document.querySelectorAll('.lightbox').length")
    step('手动14 Esc 关闭 lightbox', lb3 === 0, `剩余=${lb3}`)

    // 清场
    await cdp.evalJs(`(async function () {
      var r = await fetch('/api/notes?limit=200', { headers: { 'X-Notes-Client': '1' } });
      var j = await r.json();
      var hit = (j.data || []).filter(function (n) { return (n.title || '') === 'ACC-图片验收'; });
      for (var i = 0; i < hit.length; i++) {
        await fetch('/api/notes/' + encodeURIComponent(hit[i].uid) + '/permanent', {
          method: 'DELETE', headers: { 'X-Notes-Client': '1' },
        });
      }
      return hit.length;
    })()`)
    }
  }

  // ── 清场：自建标签必须删 ──────────────────────────────────────────
  // 不删的后果实测过：挂在笔记上的标签 chip 会撑宽 .card-meta，把列表项标题
  // 从 80px 挤到 63px，让后续跑的 probe.mjs 专项七 D6 假红（看着像布局回归，
  // 实为验收数据污染）。
  const tagClean = await cdp.evalJs(`(async function () {
    var r = await fetch('/api/tags', { headers: { 'X-Notes-Client': '1' } });
    var j = await r.json();
    var hit = (j.data || []).filter(function (t) {
      var n = t.name || '';
      return n.indexOf('[UI-TEST]') === 0 || n.indexOf('ACC-') === 0;
    });
    var n = 0;
    for (var i = 0; i < hit.length; i++) {
      var d = await fetch('/api/tags/' + hit[i].id, { method: 'DELETE', headers: { 'X-Notes-Client': '1' } });
      if (d.ok) n++;
    }
    return { total: (j.data || []).length, removed: n };
  })()`)
  console.log('  清场（自建标签）: ' + JSON.stringify(tagClean))
} finally {
  cdp.close()
}
console.log(`\nSCRIPT_B: pass=${pass} fail=${fail}${fail ? ' FAILED=' + fails.join(' | ') : ''}`)
process.exit(fail === 0 ? 0 : 1)
