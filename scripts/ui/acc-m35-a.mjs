// M3.5 验收 · CDP 脚本 A：面板与搜索类手动项（docs/M3.5_验证步骤.md 第 6 节）
// 覆盖：手动 1（属性六组）/ 2（只读区+附件）/ 3（三条端点归属）/ 4（行宽）
//       / 5（信息四标签）/ 6（互斥）/ 7（>50KB 二次确认）/ 8（Ctrl+K）
//       / 9（收窄 chip）/ 11（空状态三要素）+ 10 的 hasMore 动态逻辑（部分）
import { arg, launch, sleep } from './cdp.mjs'

const URL_ = arg('url', 'http://127.0.0.1:18080')
const COOKIE = arg('cookie', '')
const W = 1280

let pass = 0
let fail = 0
let skipped = 0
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
/*
 * SKIP 与 FAIL 必须分开。
 *
 * 有的判据依赖**数据前提**（需要一个已存在的标签 / 一个笔记数少于列表上限的
 * 文件夹）。数据目录不同（干净的种子库 vs 被历史脚本堆了几十篇的验收库）
 * 时，前提不成立 —— 此时判据**区分不出实现好坏**，报红是假红、报绿是假绿。
 * 明确 SKIP 并打印缺的前提，比让后来人对着一条红 X 猜半天要诚实得多。
 */
function skip(name, reason) {
  skipped += 1
  console.log(`  SKIP ${name} — ${reason}`)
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

const cdp = await launch({ url: URL_, cookie: COOKIE, width: W, height: 900 })
try {
  await cdp.send('Page.addScriptToEvaluateOnNewDocument', {
    source: `
      window.__reqs = [];
      var _fetch = window.fetch;
      window.fetch = function (input, init) {
        try {
          var url = typeof input === 'string' ? input : (input && input.url) || '';
          var m = (init && init.method) || (input && input.method) || 'GET';
          var body = init && init.body ? String(init.body).slice(0, 400) : '';
          if (url.indexOf('/api/') >= 0) window.__reqs.push({ m: m, url: url, body: body });
        } catch (e) {}
        return _fetch.apply(this, arguments);
      };
    `,
  })
  await cdp.send('Page.navigate', { url: URL_ })
  await waitFor(cdp, 'document.querySelectorAll(".card").length >= 3')

  // 自清理：上一轮脚本造的 ACC-收窄词-* 会占满列表首页（按更新时间排序），
  // 让后续"按标题定位种子笔记"失效。先彻底删除残留再开始。
  // limit 上限 200（3.3，ParseLimit 硬性规则）：必须翻页清理，不能一次拉全量
  const cleaned = await cdp.evalJs(`(async function () {
    var removed = 0, rounds = 0;
    for (var k = 0; k < 30; k++) {
      var r = await fetch('/api/notes?limit=200', { headers: { 'X-Notes-Client': '1' } });
      var j = await r.json();
      var list = j.data || [];
      var hit = list.filter(function (n) { return (n.title || '').indexOf('ACC-') === 0; });
      if (hit.length === 0) break;
      rounds++;
      for (var i = 0; i < hit.length; i++) {
        var d = await fetch('/api/notes/' + encodeURIComponent(hit[i].uid) + '/permanent', {
          method: 'DELETE', headers: { 'X-Notes-Client': '1' },
        });
        if (d.ok) removed++;
      }
    }
    return { rounds: rounds, removed: removed };
  })()`)
  console.log('== 清理残留 ' + JSON.stringify(cleaned) + ' ==')
  await cdp.send('Page.navigate', { url: URL_ })
  await waitFor(cdp, 'document.querySelectorAll(".card").length >= 3')
  console.log('== 列表就绪 ==')

  // 打开「封面卡片验收」（带附件封面图的那篇）
  const hasCover = await cdp.evalJs(`(function () {
    var els = Array.from(document.querySelectorAll('.card-title'));
    var hit = els.find(function (el) { return el.textContent.indexOf('封面卡片验收') >= 0; });
    if (hit) { hit.click(); return true; }
    return false;
  })()`)
  step('前置 种子笔记「封面卡片验收」可见', !!hasCover, hasCover ? '已打开' : '列表首页找不到，需重跑 seed')
  await waitFor(cdp, "!!document.querySelector('.np-body, .cm-host')")
  await sleep(900)

  // ── 手动 1：属性面板六组 ──────────────────────────────────────────
  console.log('\n== 手动 1：属性面板六个字段组 ==')
  await cdp.evalJs(`(function () {
    var b = document.querySelector('button[aria-label="属性面板"]');
    if (b) b.click();
  })()`)
  await waitFor(cdp, "!!document.querySelector('.pp')")
  await sleep(600)
  const secs = await cdp.evalJs(`(function () {
    return Array.from(document.querySelectorAll('.pp .pp-sec:not(.pp-meta) > .pp-h')).map(function (h) {
      return h.textContent.trim();
    });
  })()`)
  const want6 = ['标签', '笔记本', '图标', '封面', '别名', '自定义属性']
  step(
    '手动1 六组齐全',
    want6.every((t) => secs.indexOf(t) >= 0) && secs.length === 6,
    `实际=[${secs.join('/')}]`,
  )

  // ── 手动 2：只读区 + 本篇附件 ─────────────────────────────────────
  console.log('\n== 手动 2：只读区四字段 + 本篇附件 ==')
  // 附件列表是面板打开后异步拉的，等元素出现（.pp-att-item）而不是固定 sleep
  await waitFor(cdp, "!!document.querySelector('.pp-meta .pp-att-item')", 30, 300)
  const meta = await cdp.evalJs(`(function () {
    var m = document.querySelector('.pp .pp-meta');
    if (!m) return null;
    var dts = Array.from(m.querySelectorAll('dt')).map(function (d) { return d.textContent.trim(); });
    var att = m.querySelector('.pp-h2');
    return { dts: dts, attText: att ? att.textContent.trim() : null };
  })()`)
  step(
    '手动2 只读区四字段',
    !!meta && ['创建时间', '修改时间', '字符数', '当前版本'].every((t) => meta.dts.indexOf(t) >= 0),
    meta ? `dt=[${meta.dts.join('/')}]` : '无 .pp-meta',
  )
  step(
    '手动2 本篇附件列表非空（封面图）',
    !!meta && !!meta.attText && !/（0）/.test(meta.attText),
    meta ? `附件标题="${meta.attText}"` : '无',
  )

  // ── 手动 3：三条端点归属（页面内 fetch 包装记录） ─────────────────
  console.log('\n== 手动 3：三条端点归属 ==')
  await cdp.evalJs('window.__reqs = []')
  /*
   * ① 标签：**先展开候选层再选**（第七十四轮）。
   *
   * 旧判据直接点 `.pp-tags .pp-tag` —— 那时 `.pp-tag` 是"全库标签"的
   * `aria-pressed` 按钮，点一下就是增删。现在标签区分了两层：`.pp-tags` 里只画
   * **这篇已选的** chips（点 × 才是移除），候选在 `.pp-add` 展开的 `.pp-opt` 里。
   * 判据要验的语义没变（"点一下标签 → 发 PUT /tags 且不带 version"），
   * 变的只是入口，故这里跟着改到候选层，而不是把设计退回去迁就旧判据。
   */
  const tagClicked = await cdp.evalJs(`(function () {
    var add = document.querySelector('.pp-tags .pp-add');
    if (!add) return false;
    add.click();
    return true;
  })()`)
  await sleep(400)
  const tagPicked = await cdp.evalJs(`(function () {
    var o = document.querySelector('.pp-picker .pp-opt:not(.pp-opt-new)');
    if (!o) return false;
    o.click();
    return true;
  })()`)
  await sleep(800)
  // ② 文件夹：select 切一个值
  await cdp.evalJs(`(function () {
    var s = document.querySelector('.pp-select');
    if (!s) return;
    var opts = Array.from(s.options);
    var cur = opts.findIndex(function (o) { return o.selected; });
    var next = opts[(cur + 1) % opts.length];
    if (next) {
      s.value = next.value;
      s.dispatchEvent(new Event('change', { bubbles: true }));
    }
  })()`)
  await sleep(700)
  // ③ 图标：先展开候选网格，再点第一枚 emoji（第七十四轮起网格默认收起）
  //    metadata 随正文走自动保存防抖，等足 2.5s。
  await cdp.evalJs(`(function () {
    var cur = document.querySelector('.pp-icon-cur');
    if (cur) cur.click();
  })()`)
  await sleep(400)
  await cdp.evalJs(`(function () {
    var b = document.querySelector('.pp-emoji-btn');
    if (b) b.click();
  })()`)
  await sleep(2500)
  const reqs = await cdp.evalJs('window.__reqs || []')
  const tagsReq = reqs.filter((r) => /\/tags(\?|$)/.test(r.url) && r.m === 'PUT')
  const moveReq = reqs.filter((r) => /\/move(\?|$)/.test(r.url) && r.m === 'PUT')
  const noteReq = reqs.filter((r) => /\/api\/notes\/[^/]+$/.test(r.url) && r.m === 'PUT')
  // 前提：候选层里至少有一枚可选的标签（干净的数据目录可能一枚标签都没有，
  // 也可能这篇已经把全库标签都选上了）。没有候选时"选标签"根本不会发请求，
  // tagsReq=0 是实现问题还是数据问题区分不出来 —— 故明确 SKIP，不冒充 FAIL/PASS。
  if (tagClicked && tagPicked) {
    step('手动3 标签走 PUT /tags 且不带 version', tagsReq.length >= 1 && tagsReq.every((r) => !/"version"/.test(r.body)), `${tagsReq.length} 次`)
  } else {
    skip('手动3 标签走 PUT /tags 且不带 version', '标签候选层为空（.pp-picker .pp-opt 无可选项），本判据需要一枚可选的标签')
  }
  step('手动3 文件夹走 PUT /move 且不带 version', moveReq.length >= 1 && moveReq.every((r) => !/"version"/.test(r.body)), `${moveReq.length} 次`)
  step('手动3 图标走 PUT notes 且带 version', noteReq.length >= 1 && noteReq.some((r) => /"version"/.test(r.body)), `${noteReq.length} 次`)
  // ── 手动 4：面板不降低正文行宽（同视口内开关对比） ─────────────────
  console.log('\n== 手动 4：面板不降低正文行宽 ==')
  const bodyW = () => cdp.evalJs(`(function () {
    // 量 .body-main（内容列容器）而不是 .np-body——预览正文有 max-width:800
    // 钳制，1600 档下量它永远是 800，测不出挤压。
    var el = document.querySelector('.body-main') || document.querySelector('.shell-main');
    return el ? Math.round(el.getBoundingClientRect().width) : null;
  })()`)
  // 1280 档：先关面板量基准，再开面板量
  await cdp.evalJs(`(function () {
    var b = document.querySelector('button[aria-label="关闭面板"]');
    if (b) b.click();
  })()`)
  await sleep(500)
  const w1280Off = await bodyW()
  await cdp.evalJs(`(function () {
    var b = document.querySelector('button[aria-label="属性面板"]');
    if (b) b.click();
  })()`)
  await sleep(500)
  const w1280On = await bodyW()
  step('手动4 1280 覆盖式：正文宽不变', w1280Off !== null && w1280Off === w1280On, `${w1280Off} -> ${w1280On}`)
  // 1600 档：同样关→量→开→量
  await cdp.setViewport(1600)
  await sleep(400)
  await cdp.evalJs(`(function () {
    var b = document.querySelector('button[aria-label="关闭面板"]');
    if (b) b.click();
  })()`)
  await sleep(500)
  const wWideOff = await bodyW()
  await cdp.evalJs(`(function () {
    var b = document.querySelector('button[aria-label="属性面板"]');
    if (b) b.click();
  })()`)
  await sleep(500)
  const wWideOn = await bodyW()
  /*
   * 【第九轮】原判据是「≥1440 挤压式：正文收窄」。挤压式已整体作废
   * （开合面板会让正文列宽度真的变化 = 一次完整重排，1600 下实测 1576 → 1228），
   * 现口径为**任何宽度下都只走覆盖 + 平移**，故 1600 档也必须"宽度不变"。
   * 判据方向随之反转：这里断言的是**相等**，不是变小。
   */
  step('手动4 1600 也是覆盖式：正文宽不变（挤压式已作废）', wWideOff !== null && wWideOff === wWideOn, `${wWideOff} -> ${wWideOn}`)
  await cdp.setViewport(W)
  await sleep(400)

  // ── 手动 5 + 6：信息面板四标签 + 互斥 ─────────────────────────────
  console.log('\n== 手动 5+6：信息面板四标签 / 两面板互斥 ==')
  await cdp.evalJs(`(function () {
    var b = document.querySelector('button[aria-label="信息面板"]');
    if (b) b.click();
  })()`)
  await waitFor(cdp, "!!document.querySelector('.ip')")
  await sleep(600)
  const tabs = await cdp.evalJs(`(function () {
    return Array.from(document.querySelectorAll('.ip .ip-tab')).map(function (t) {
      return t.textContent.trim();
    });
  })()`)
  step('手动5 四标签齐全', ['大纲', '出链', '反向链接', '思维导图'].every((t) => tabs.indexOf(t) >= 0) && tabs.length === 4, `[${tabs.join('/')}]`)
  const panelsNow = await cdp.evalJs("document.querySelectorAll('.panel').length")
  const ppGone = await cdp.evalJs("!document.querySelector('.pp')")
  step('手动6 互斥：只剩一个面板且属性面板收起', panelsNow === 1 && ppGone, `panel数=${panelsNow}`)

  // ── 手动 7：>50KB 思维导图二次确认 ───────────────────────────────
  console.log('\n== 手动 7：>50KB 导图二次确认 ==')
  const bigUid = await cdp.evalJs(`(async function () {
    var r = await fetch('/api/notes', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', 'X-Notes-Client': '1' },
      body: JSON.stringify({ title: 'ACC-大文档导图', content: new Array(60001).join('x') }),
    });
    if (!r.ok) return null;
    var j = await r.json();
    return (j && j.data && j.data.uid) || null;
  })()`)
  if (bigUid) {
    // 应用内导航（保持钩子）：pushState + popstate；等 pathname 真的变化
    await cdp.evalJs(`(function () {
      history.pushState({}, '', '/note/${bigUid}');
      window.dispatchEvent(new PopStateEvent('popstate', { state: history.state }));
    })()`)
    const navOk = await waitFor(cdp, `location.pathname === '/note/${bigUid}'`, 30, 250)
    await waitFor(cdp, "!!document.querySelector('.np-body, .cm-host')")
    await sleep(900)
    if (!navOk) {
      step('手动7 导航到大笔记', false, 'pathname 未变化')
    } else {
    await cdp.evalJs(`(function () {
      var b = document.querySelector('button[aria-label="信息面板"]');
      if (b && !document.querySelector('.ip')) b.click();
      var tabs = Array.from(document.querySelectorAll('.ip .ip-tab'));
      var mm = tabs.find(function (t) { return t.textContent.indexOf('思维导图') >= 0; });
      if (mm) mm.click();
    })()`)
    const cd = await waitFor(cdp, "!!document.querySelector('.cd-box')", 30, 300)
    step('手动7 >50KB 弹二次确认', !!cd, cd ? 'ConfirmDialog 已弹出' : '未弹出')
    if (cd) {
      await cdp.evalJs(`(function () {
        var b = Array.from(document.querySelectorAll('.cd-box .cd-btn')).find(function (x) { return x.textContent.trim() === '取消'; });
        if (b) b.click();
      })()`)
    }
    }
  } else {
    step('手动7 造大笔记', false, 'POST /api/notes 失败')
  }

  // ── 手动 8：Ctrl+K ────────────────────────────────────────────────
  console.log('\n== 手动 8：Ctrl+K 全局搜索 ==')
  await cdp.evalJs(`window.dispatchEvent(new KeyboardEvent('keydown', { key: 'k', ctrlKey: true, bubbles: true }))`)
  const sp = await waitFor(cdp, "!!document.querySelector('.sp-input')", 20, 200)
  step('手动8 Ctrl+K 弹出搜索模态', !!sp)
  if (sp) {
    const focusOk = await cdp.evalJs(`(function () {
      var a = document.activeElement;
      return !!a && (a.classList.contains('sp-input') || a.closest('.sp-mask') !== null);
    })()`)
    step('手动8 焦点落在搜索框（preventDefault 生效）', !!focusOk)
  }

  // ── 手动 9：收窄 chip ─────────────────────────────────────────────
  console.log('\n== 手动 9：收窄 chip ==')
  const chips = await cdp.evalJs(`(function () {
    return Array.from(document.querySelectorAll('.sp-chips .chip, .sp-chips button')).map(function (c) {
      return { text: c.textContent.trim(), disabled: c.disabled === true };
    });
  })()`)
  step('手动9 结果区有文件夹/标签 chip', chips.length >= 2, JSON.stringify(chips))
  // 收窄语义的可用路径：方案书 5.4.3.1 的 folderId/tagId 收窄在后端已验（A6/A8），
  // 前端列表页由左栏文件夹/标签承担（SearchPanel 的 listContext 尚未落地，
  // 故 chip 为禁用态而非隐藏——SearchPanel 注释 51-56 的设计口径）。
  await cdp.evalJs(`window.dispatchEvent(new KeyboardEvent('keydown', { key: 'k', ctrlKey: true, bubbles: true }))`)
  await sleep(400)
  await cdp.evalJs(`(function () {
    var m = document.querySelector('.sp-mask');
    if (m) m.click();
  })()`)
  await sleep(400)
  const listAll = await cdp.evalJs("document.querySelectorAll('.card').length")
  /*
   * 收窄断言不能写成"点上文件夹后卡片数必须变少"——那是个**依赖数据**的判据：
   * 文件夹里的笔记数 ≥ 列表上限（50）时，收窄前后都是 50，实现完全正确却报红
   * （2026-10-17 实测：验收库里"工作"有 60 篇，占满首屏）。
   *
   * 改成与**该文件夹自己的计数**对账：期望卡片数 = min(文件夹计数, 列表已加载数)，
   * 既覆盖"结果变少"的原意，又在数据量大时依然成立。
   */
  const folderCount = await cdp.evalJs(`(function () {
    var hit = Array.from(document.querySelectorAll('.side-node')).find(function (r) { return /工作/.test(r.textContent); });
    if (!hit) return null;
    var c = hit.querySelector('.side-count');
    if (c) return Number((c.textContent || '').trim());
    var m = /(\\d+)\\s*$/.exec((hit.textContent || '').trim());
    return m ? Number(m[1]) : null;
  })()`)
  await cdp.evalJs(`(function () {
    var hit = Array.from(document.querySelectorAll('.side-node')).find(function (r) { return /工作/.test(r.textContent); });
    if (hit) hit.click();
  })()`)
  await sleep(900)
  const listScoped = await cdp.evalJs("document.querySelectorAll('.card').length")
  const expectScoped = folderCount === null ? null : Math.min(folderCount, listAll)
  step('手动9 列表页收窄：点文件夹后条数与该文件夹计数一致', expectScoped !== null && listScoped === expectScoped, `全部=${listAll} → 工作=${listScoped}（文件夹计数=${folderCount}，期望=${expectScoped}）`)
  // 收窄后计数一致性：列表栏标题/计数与卡片数一致（若有计数元素）
  const countOk = await cdp.evalJs(`(function () {
    var t = document.querySelector('.list-title');
    return t ? t.textContent.trim() : null;
  })()`)
  step('手动9 收窄态显示当前视图名', !!countOk, JSON.stringify(countOk))

  // ── 手动 11：空状态三要素 ─────────────────────────────────────────
  console.log('\n== 手动 11：搜索空状态三要素 ==')
  await cdp.evalJs(`(function () {
    if (!document.querySelector('.sp-input')) {
      window.dispatchEvent(new KeyboardEvent('keydown', { key: 'k', ctrlKey: true, bubbles: true }));
    }
  })()`)
  await sleep(400)
  await cdp.evalJs(`(function () {
    var i = document.querySelector('.sp-input');
    if (!i) return;
    i.value = 'zzzz-不存在的词-验收';
    i.dispatchEvent(new Event('input', { bubbles: true }));
  })()`)
  const empty = await waitFor(cdp, "!!document.querySelector('.sp-empty')", 30, 300)
  if (empty) {
    const es = await cdp.evalJs(`(function () {
      var e = document.querySelector('.sp-empty');
      return {
        t: (e.querySelector('.sp-empty-t') || {}).textContent || '',
        h: (e.querySelector('.sp-empty-h') || {}).textContent || '',
        btn: !!e.querySelector('.sp-create'),
      };
    })()`)
    step('手动11 空状态三要素（说明/原因/新建按钮）', !!es.t && !!es.h && es.btn, JSON.stringify(es))
  } else {
    step('手动11 空状态出现', false)
  }

  // ── 手动 10 的反向面：hasMore 为假时不得谎报上限 ───────────────────
  // hasMore 为真（命中 >1000）的横幅验证单独由 tmp/acc-m35-hasmore.mjs 覆盖
  // （需造 1010 篇，成本高，不宜每次都跑）。这里验 J24 注释里点名的那个反例：
  // 命中未撞上限时，结束文案必须是"已显示全部 N 条"，不能说"上限 1000"。
  console.log('\n== 手动 10（反向）：hasMore 为假时结束文案 ==')
  await cdp.evalJs(`(function () {
    if (!document.querySelector('.sp-input')) {
      window.dispatchEvent(new KeyboardEvent('keydown', { key: 'k', ctrlKey: true, bubbles: true }));
    }
  })()`)
  await sleep(400)
  await cdp.evalJs(`(function () {
    /*
     * 【第七十三轮】范围切换从"单按钮（文案描述当前状态）"改成**分段控件**
     * （标题 | 全文，当前段高亮）。判据因此从"读按钮文案"改成"点数据属性" ——
     * 分段控件里两段同时存在，靠 textContent 判断当前态会永远命中"标题"。
     */
    var b = document.querySelector('.sp-scope [data-scope="title"]');
    if (b) b.click();
  })()`)
  await sleep(300)
  /*
   * 【第七十三轮】关键词**不能写死，也不能随便截**。
   *
   * 原来硬编码 `笔记`：它只在"库里恰好有一篇标题含『笔记』的笔记"时成立。换成
   * 干净的验收库（种子只有 会议纪要 / 项目周报 / 灵感速记 / …）时命中 0 条，
   * 而 `.sp-end` 在空结果下**根本不渲染** —— 判据报红，实现却是对的（假红：
   * 判据自己假设了前置数据）。
   *
   * 改成"从真实标题里取一个**已验证可命中**的词"：直接截前 2 个字也不行 ——
   * 标题是 `ACC-大文档导图` 时截出 `AC`，两点：① 英文标题的首段是 `ACC` 一个
   * token，前缀 `AC` 不足 3 字符，FTS 前缀查询命中 0（实测 `AC`→0、`ACC`→1）；
   * ② 收窄 chip 若还开着，搜索被限定在某个文件夹里。故先用搜索端点确认候选词
   * 真的有命中，再拿它去验 UI。
   */
  const kw = await cdp.evalJs(`(async function () {
    var r = await fetch('/api/notes?limit=10', { headers: { 'X-Notes-Client': '1' } });
    var j = await r.json();
    var titles = (j.data || []).map(function (n) { return n.title || ''; }).filter(Boolean);
    for (var i = 0; i < titles.length; i++) {
      var cands = [titles[i].slice(0, 4), titles[i]];
      for (var k = 0; k < cands.length; k++) {
        var c = cands[k];
        if (!c) continue;
        var s = await fetch('/api/search?q=' + encodeURIComponent(c) + '&scope=title&limit=5', {
          headers: { 'X-Notes-Client': '1' },
        });
        var sr = await s.json();
        if ((sr.total || 0) > 0) return c;
      }
    }
    return '';
  })()`)
  if (!kw) {
    skip('手动10(反向) 未撞上限时无横幅、文案说"已显示全部"', '库里没有可用于搜出结果的笔记')
  } else {
    /*
     * 收窄 chip 必须先关掉。
     *
     * 手动9 点过侧栏的文件夹 ⇒ `listContext` 有值 ⇒ 面板打开时"当前文件夹"
     * chip 默认选中（4.10 的口径）。于是这次的搜索被限定在那一个文件夹里，
     * 关键词恰好不在其中时命中 0 条 —— `.sp-end` 在空结果下不渲染，判据假红。
     * 本条验的是"结束文案"，与收窄无关，因此把 chip 关掉再搜。
     */
    await cdp.evalJs(`(function () {
      var on = document.querySelectorAll('.sp-chips .chip-on:not(:disabled)');
      for (var i = 0; i < on.length; i++) on[i].click();
    })()`)
    await sleep(400)
    await cdp.evalJs(`(function () {
      var i = document.querySelector('.sp-input');
      i.value = ${JSON.stringify(kw)};
      i.dispatchEvent(new Event('input', { bubbles: true }));
    })()`)
    await waitFor(cdp, "!!document.querySelector('.sp-item')", 30, 300)
    await sleep(500)
    for (let i = 0; i < 30; i += 1) {
      const more = await cdp.evalJs("!!document.querySelector('.sp-more')")
      if (!more) break
      await cdp.evalJs("document.querySelector('.sp-more').click()")
      await sleep(400)
    }
    const endState = await cdp.evalJs(`(function () {
      return {
        warn: !!document.querySelector('.sp-warn'),
        end: (document.querySelector('.sp-end') || {}).textContent || '',
        total: (document.querySelector('.sp-total') || {}).textContent || '',
        items: document.querySelectorAll('.sp-item').length,
      };
    })()`)
    step('手动10(反向) 未撞上限时无横幅、文案说"已显示全部"',
      endState.items > 0 && !endState.warn &&
        /已显示全部/.test(endState.end) && !/上限 1000/.test(endState.end),
      JSON.stringify(endState) + ' kw=' + kw)
  }

  // 清场：本脚本造的「ACC-大文档导图」（>50KB）会按更新时间排到列表首位，
  // 把后续探针"首卡应有封面"的判据顶掉。前置清理管不到它（那时还没造）。
  const tail = await cdp.evalJs(`(async function () {
    var removed = 0;
    for (var k = 0; k < 10; k++) {
      var r = await fetch('/api/notes?limit=200', { headers: { 'X-Notes-Client': '1' } });
      var j = await r.json();
      var hit = (j.data || []).filter(function (n) { return (n.title || '').indexOf('ACC-') === 0; });
      if (hit.length === 0) break;
      for (var i = 0; i < hit.length; i++) {
        var d = await fetch('/api/notes/' + encodeURIComponent(hit[i].uid) + '/permanent', {
          method: 'DELETE', headers: { 'X-Notes-Client': '1' },
        });
        if (d.ok) removed++;
      }
    }
    return removed;
  })()`)
  console.log('  清场删除 ACC-* ' + tail + ' 篇')
} finally {
  cdp.close()
}
console.log(`\nSCRIPT_A: pass=${pass} fail=${fail}${skipped ? ' skip=' + skipped : ''}${fail ? ' FAILED=' + fails.join(' | ') : ''}`)
process.exit(fail === 0 ? 0 : 1)
