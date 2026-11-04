// 第九轮 UI 验收：布局性能（纯平移）、信息面板、图标按钮、菜单 hover、
// 列表刷新不闪骨架屏、模式区分、大纲识别。
//
// 【第二十六轮更新】四处判据滞后于**既有设计决策**，已按现行设计改写
// （依据都写在源码注释里，不是为刷绿而改）：
//   ① 正文列"折叠/沉浸后居中" → **居左**：第十二轮起按 Bear / Obsidian /
//      Notion 口径改为"正文跟着左缘走"（AppShell.vue `.body-main` 处注释），
//      左缘 = 可见区左缘 + max(0, 可见宽 − 面板预留 − 舒适宽)，两个令牌现读；
//   ② 宽度切换按钮名 `全屏预览/舒适宽度预览` → `切换为全屏宽度/切换为舒适宽度`
//      （NoteEditorView widthToggleTitle），原正则永远命不中（恒 SKIP）；
//   ③ 顶部图标按钮 28×28×3 → `--tap-min`（桌面 36）× 4（第四颗"从模板新建"
//      是后轮加的；36px 是第 5 批 §9 已知偏差 1 记录的桌面档令牌值）；
//   ④ 子菜单展开的 hover 触发点 `.list-menu-parent` → `.list-menu-group`
//      （M3 第 4 批级联菜单修复：mouseenter 绑在组上，且不冒泡，
//      派发在子元素上永远不触发）。
//
// 用法：
//   node scripts/ui/acc-ui9.mjs --url=http://127.0.0.1:18080 --cookie=<token> [--width=1280]
//
// 说明：脚本自己造一篇带标题的笔记并在结束前删掉（见 cleanup），
// 不会在列表里留下脏数据（残留会把列表首卡顶掉，让后续探针假红）。
import { arg, launch, sleep } from './cdp.mjs'

const URL_ = arg('url', 'http://127.0.0.1:18080')
const COOKIE = arg('cookie', '')
const W = Number(arg('width', '1280'))
const H = Number(arg('height', '800'))

const results = []
let skipped = 0
function step(name, ok, detail = '') {
  results.push({ name, ok, detail })
  console.log(`${ok ? 'PASS' : 'FAIL'}  ${name}${detail ? '  [' + detail + ']' : ''}`)
}
// 依赖数据/视口前提的判据：前提不成立时区分不出实现好坏，明确 SKIP 而不是假绿/假红。
function skip(name, reason) {
  skipped += 1
  console.log(`SKIP  ${name}  [${reason}]`)
}

const HDR = {
  'Content-Type': 'application/json',
  'X-Notes-Client': '1',
  Cookie: `auth_token=${COOKIE}`,
}

async function api(method, path, body) {
  const r = await fetch(URL_ + path, {
    method,
    headers: HDR,
    body: body === undefined ? undefined : JSON.stringify(body),
  })
  const text = await r.text()
  let json = null
  try {
    json = text ? JSON.parse(text) : null
  } catch {
    json = null
  }
  return { status: r.status, json }
}

const createdUids = []

const cdp = await launch({ url: URL_, cookie: COOKIE })
try {
  await cdp.send('Emulation.setDeviceMetricsOverride', {
    width: W,
    height: H,
    deviceScaleFactor: 1,
    mobile: false,
  })
  await cdp.send('Page.navigate', { url: URL_ })
  for (let i = 0; i < 60; i += 1) {
    if (await cdp.evalJs('document.querySelectorAll(".card").length >= 3')) break
    await sleep(250)
  }
  await sleep(500)

  const rect = `(function (sel) { var el = document.querySelector(sel); if (!el) return null;
    var b = el.getBoundingClientRect(); return { l: Math.round(b.left), r: Math.round(b.right),
      w: Math.round(b.width), t: Math.round(b.top) } })`

  // ── ① 三栏几何：折叠只平移，正文列跟着左缘走 ──────────────────────────
  const geo = async () => {
    const d = await cdp.evalJs(`(function () {
      var r = ${rect};
      var main = r('.shell-main'), body = r('.body-main'), zone = r('.panel-zone'), panel = r('.panel')
      var side = r('.shell-side'), dock = r('.dock')
      var cls = document.querySelector('.shell').className
      return { vw: innerWidth, cls: cls, main: main, body: body, zone: zone, panel: panel,
        side: side, dock: dock,
        panelText: document.querySelector('.ip-list') ? document.querySelectorAll('.ip-item').length : -1 }
    })()`)
    return d
  }

  // 先打开一篇已有笔记（点标题走 router-link）
  await cdp.evalJs(`(function () {
    document.querySelector('.list-body .card:not(.card-skeleton) .card-title').click()
  })()`)
  for (let i = 0; i < 40; i += 1) {
    if (await cdp.evalJs('!!document.querySelector(".np-body, .cm-host")')) break
    await sleep(250)
  }
  await sleep(600)

  const g0 = await geo()
  step('打开已有笔记默认进入预览（.np-body 在、.cm-host 不在）',
    await cdp.evalJs('!!document.querySelector(".np-body") && !document.querySelector(".cm-host")'))

  /*
   * ①b 铺满态（全屏预览）：正文宽度必须等于**可见宽**（= .body-main 宽），
   * 且不能被 800px 钳住。
   *
   * 这条是实测撞出来的真 bug：原实现写 `max-width: var(--note-visible)`，而
   * `--note-visible` 的值含 `100%` —— 自定义属性里的百分比在**使用处**的包含块
   * 上解析，用在 `.np-body` 上时包含块已是 `.body-main`（1040），再减 536 得
   * 504，铺满比窄栏（800）还窄。源码级判据很难表达这件事，只能量。
   *
   * 前提：`narrowAvailable` 要求容器宽于 800px（窄栏与铺满才长得不一样），
   * 否则按钮 disabled —— 1280 下容器 720，此时只能 SKIP。
   */
  const wideToggle = await cdp.evalJs(`(function () {
    /* 标签随当前态变：窄栏时是"切换为全屏宽度"，已是铺满时是"切换为舒适宽度" —— 两个都要认，
       否则容器窄于此阈值时按钮标签不同、探针会误报"按钮不存在"。 */
    var b = Array.from(document.querySelectorAll('button')).filter(function (x) {
      return /切换为全屏宽度|切换为舒适宽度/.test(x.getAttribute('aria-label') || '')
    })[0]
    if (!b) return 'none'
    if (b.disabled) return 'disabled'
    if (b.getAttribute('aria-label') === '切换为舒适宽度') return 'already-wide'
    b.click(); return 'ok'
  })()`)
  if (wideToggle === 'ok' || wideToggle === 'already-wide') {
    await sleep(600)
    const wide = await cdp.evalJs(`(function () {
      var n = document.querySelector('.np-body'), m = document.querySelector('.body-main')
      if (!n || !m) return null
      return { w: Math.round(n.getBoundingClientRect().width),
        main: Math.round(m.getBoundingClientRect().width),
        narrow: n.classList.contains('narrow') }
    })()`)
    step('铺满态正文宽度 = 可见宽（不被 800 钳住、也不被百分比二次扣减）',
      !!wide && wide.narrow === false && wide.w === wide.main,
      wide ? `np=${wide.w} 正文列=${wide.main} narrow=${wide.narrow}` : 'null')
    // 切回窄栏，后面的判据按默认态继续
    await cdp.evalJs(`(function () {
      var b = Array.from(document.querySelectorAll('button')).filter(function (x) {
        return /切换为舒适宽度/.test(x.getAttribute('aria-label') || '')
      })[0]
      if (b) b.click()
    })()`)
    await sleep(500)
  } else {
    skip('铺满态正文宽度 = 可见宽', `阅读宽度按钮不可用（${wideToggle}）：本视口容器不宽于 800px，窄栏与铺满同形`)
  }

  // 打开信息面板（工具栏按钮）
  const openPanel = await cdp.evalJs(`(function () {
    var b = Array.from(document.querySelectorAll('button')).filter(function (x) {
      return /信息面板/.test((x.getAttribute('aria-label') || '') + (x.getAttribute('title') || ''))
    })[0]
    if (!b) return 'none'
    b.click(); return 'ok'
  })()`)
  await sleep(700)
  const g1 = await geo()
  step('信息面板在可视区内（未折叠）', !!g1.panel && g1.panel.l >= 0 && g1.panel.r <= g1.vw + 1,
    g1.panel ? `l=${g1.panel.l} r=${g1.panel.r} vw=${g1.vw}` : 'no-panel')
  step('打开面板不改变正文列宽度（覆盖式，不挤压）', g1.body.w === g0.body.w,
    `${g0.body.w} → ${g1.body.w}`)
  /*
   * 面板右缘贴的是**右侧停靠栏（.dock，36px）的左缘**，不是视口右缘 —— 停靠栏
   * 常驻在最右，抽屉在它左侧滑出。旧判据写死"离视口右缘 ≤24"，停靠栏一出现
   * 就恒红（36 > 24），而产品其实是对的。
   */
  step('面板贴住右侧停靠栏（不压住 dock、不越出视口）',
    !!g1.panel && g1.panel.r <= g1.vw + 1 &&
      (!g1.dock || Math.abs(g1.panel.r - g1.dock.l) <= 2),
    g1.panel ? `panel.r=${g1.panel.r} dock.l=${g1.dock ? g1.dock.l : '-'} vw=${g1.vw}` : '')

  /*
   * 正文列"居左"的现行口径：**贴着第三栏（.shell-main）左缘**。
   * 第十二轮起 Bear / Obsidian / Notion 折叠侧栏后正文跟着左缘走。
   *
   * 这里不再用令牌反推公式：`--panel-reserve` 的值是 `calc(320px + 36px)`，
   * 旧判据对它做 `parseFloat` 得 NaN ⇒ 期望值恒错（永远是红的，也就没人看）。
   * 直接量 `.body-main` 与 `.shell-main` 的左缘差值，令牌怎么改都不会假红。
   *
   * 宽度也不再钉"折叠前后完全相等"：正文宽 = min(可用宽, 阅读宽度上限)，
   * 1280 视口下展开态可用宽 720（< 上限 800），折叠侧栏后自然涨到 800 ——
   * 行业（Obsidian 的 readable line length）就是"放宽到上限为止"，
   * 钉相等等于禁止侧栏释放空间。改成钉"不会更窄 + 不超过上限"。
   */
  const comfort = await cdp.evalJs(
    `parseFloat(getComputedStyle(document.documentElement).getPropertyValue('--content-max-width')) || 0`,
  )

  // 折叠左栏
  await cdp.evalJs(`(function () {
    var b = Array.from(document.querySelectorAll('button')).filter(function (x) {
      return /折叠侧边栏（只留图标）/.test(x.getAttribute('aria-label') || '')
    })[0]
    if (b) b.click()
  })()`)
  await sleep(700)
  const g2 = await geo()
  step('折叠左栏：第三栏盒子宽度不变', g2.main.w === g1.main.w, `${g1.main.w} → ${g2.main.w}`)
  step('折叠左栏：正文列不变窄（释放的空间只会让它变宽）', g2.body.w >= g1.body.w,
    `${g1.body.w} → ${g2.body.w}`)
  step(`折叠左栏：正文列宽不超过阅读宽度上限（--content-max-width=${comfort}）`,
    g2.body.w <= comfort + 1, `body=${g2.body.w} 上限=${comfort}`)
  step('折叠左栏：正文列居左（左缘 = 第三栏左缘）', Math.abs(g2.body.l - g2.main.l) <= 2,
    `body.l=${g2.body.l} main.l=${g2.main.l}`)
  step('折叠左栏：信息面板仍在可视区', !!g2.panel && g2.panel.l >= 0 && g2.panel.r <= g2.vw + 1,
    g2.panel ? `l=${g2.panel.l} r=${g2.panel.r}` : 'no-panel')

  // 沉浸模式（折叠两栏）
  await cdp.evalJs(`(function () {
    var b = Array.from(document.querySelectorAll('button')).filter(function (x) {
      return /沉浸模式/.test(x.getAttribute('aria-label') || '')
    })[0]
    if (b) b.click()
  })()`)
  await sleep(700)
  const g3 = await geo()
  step('沉浸模式：第三栏盒子宽度不变', g3.main.w === g1.main.w, `${g1.main.w} → ${g3.main.w}`)
  step('沉浸模式：正文列不变窄', g3.body.w >= g1.body.w, `${g1.body.w} → ${g3.body.w}`)
  step('沉浸模式：正文列宽不超过阅读宽度上限', g3.body.w <= comfort + 1, `body=${g3.body.w} 上限=${comfort}`)
  /*
   * 沉浸态第三栏左缘是 0（侧栏变成 24px 悬浮轨），正文列还有一段左侧留白，
   * 所以"贴 main 左缘"这条在沉浸档不成立。沉浸档要钉的形态是**跟着左移**：
   * 左缘必须比常态更靠左（居中的话 l 不会变）。
   */
  step('沉浸模式：正文列跟着左移（左缘比常态更靠左）', g3.body.l < g1.body.l,
    `常态 l=${g1.body.l} → 沉浸 l=${g3.body.l}（main.l=${g3.main.l}）`)
  step('沉浸模式：信息面板仍在可视区', !!g3.panel && g3.panel.l >= 0 && g3.panel.r <= g3.vw + 1,
    g3.panel ? `l=${g3.panel.l} r=${g3.panel.r}` : 'no-panel')

  // 退出沉浸 + 展开左栏，恢复常态
  await cdp.evalJs(`(function () {
    var rail = document.querySelector('.shell-rail'); if (rail) rail.click()
  })()`)
  await sleep(500)
  // 注意：折叠态下按钮的 aria-label 会变成"展开侧边栏"，按"折叠…"匹配会点空，
  // 于是侧栏一直停在 56px —— 后面读文件夹树就会读到空（假红）。按状态取按钮。
  await cdp.evalJs(`(function () {
    var shell = document.querySelector('.shell')
    if (!shell.classList.contains('shell-collapsed')) return
    var b = Array.from(document.querySelectorAll('button')).filter(function (x) {
      return /展开侧边栏/.test(x.getAttribute('aria-label') || '')
    })[0]
    if (b) b.click()
  })()`)
  await sleep(600)

  // ── ② 列表刷新不闪骨架屏 ────────────────────────────────────────
  // 点左栏"收藏"，在 800ms 内每 40ms 采一次骨架块与"加载中"行
  await cdp.evalJs(`(function () {
    var b = Array.from(document.querySelectorAll('.side-item')).filter(function (x) {
      return (x.textContent || '').trim().indexOf('收藏') === 0
    })[0]
    if (b) b.click()
  })()`)
  let maxSkeleton = 0
  let sawLoading = false
  for (let i = 0; i < 20; i += 1) {
    const s = await cdp.evalJs(
      'document.querySelectorAll(".card-skeleton").length + (document.querySelector(".list-loading") ? 100 : 0)',
    )
    if (s >= 100) sawLoading = true
    maxSkeleton = Math.max(maxSkeleton, s % 100)
    await sleep(40)
  }
  step('切筛选不出现骨架屏（旧内容留存，原子替换）', maxSkeleton === 0, `峰值 ${maxSkeleton} 个`)
  step('切筛选不插入"加载中…"行（不撑高列表）', !sawLoading)

  // 回全部笔记
  await cdp.evalJs(`(function () {
    var b = Array.from(document.querySelectorAll('.side-item')).filter(function (x) {
      return (x.textContent || '').trim().indexOf('全部笔记') === 0
    })[0]
    if (b) b.click()
  })()`)
  await sleep(800)

  // ── ③ 图标按钮统一规格（--tap-min） ──────────────────────────────
  // 规格唯一来源是 `--tap-min`（基础 48，`min-width:840px` 档降 36，见 tokens.css
  // 与第 5 批 §9 已知偏差 1）：桌面档量到 36 是**设计值**，不是退步。
  //
  // 第七十七轮：新建与「从模板新建」合并成**分体按钮**，尾段 `.list-new-caret`
  // 宽度是 `--tap-min / 2`，**故意不挂 `.list-icon-btn`**（它不是独立工具，
  // 而是新建这一控件的尾段）。故这里只对 `.list-icon-btn` 断言"同规格"。
  const tapMin = await cdp.evalJs(
    `parseFloat(getComputedStyle(document.documentElement).getPropertyValue('--tap-min')) || 0`,
  )
  const btns = await cdp.evalJs(`(function () {
    return Array.from(document.querySelectorAll('.list-bar-row .list-icon-btn')).map(function (b) {
      var cs = getComputedStyle(b)
      return { cls: b.className, bg: cs.backgroundColor, border: cs.borderTopWidth,
        w: Math.round(b.getBoundingClientRect().width), h: Math.round(b.getBoundingClientRect().height),
        label: b.getAttribute('aria-label') || '' }
    })
  })()`)
  step(`顶部图标按钮同规格无背景（--tap-min=${tapMin} / 透明底 / 无边框）`,
    btns.length >= 2 &&
      btns.every((b) => b.bg === 'rgba(0, 0, 0, 0)' && b.border === '0px' && b.w === tapMin && b.h === tapMin),
    JSON.stringify(btns.map((b) => `${b.w}x${b.h}|${b.bg}|${b.border}|${b.label}`)))
  /*
   * 数量不再钉 4：第四十一轮把「新建 / 从模板新建」改成**只在容器档渲染**
   * （`noCreateEntry`），全部笔记档只剩 多选 + 列表设置 两颗。钉 4 会把这套
   * 设计判成回归，而真正的回归是"同规格 / 无背景 / 无边框"被破坏。
   */
  step('聚合视图（全部笔记）不渲染「新建」入口（创建属于容器）',
    !btns.some((b) => /新建/.test(b.label)),
    btns.map((b) => b.label).join(' | '))

  const iconBefore = await cdp.evalJs(
    `(document.querySelector('.list-select-toggle svg') || {}).outerHTML || ''`,
  )
  await cdp.evalJs(`document.querySelector('.list-select-toggle').click()`)
  await sleep(300)
  const selState = await cdp.evalJs(`(function () {
    var b = document.querySelector('.list-select-toggle')
    return { pressed: b.getAttribute('aria-pressed'), svg: (b.querySelector('svg') || {}).outerHTML || '' }
  })()`)
  step('多选按钮切换图标 + 状态', selState.pressed === 'true' && selState.svg !== iconBefore)
  await cdp.evalJs(`document.querySelector('.list-select-toggle').click()`)
  await sleep(300)

  // ── ④ 菜单：hover 展开二级 ──────────────────────────────────────
  await cdp.evalJs(`document.querySelector('.list-menu-btn').click()`)
  await sleep(300)
  const parents = await cdp.evalJs(`document.querySelectorAll('.list-menu .list-menu-parent').length`)
  step('菜单一级有两组', parents === 2, `${parents}`)
  // 用 mouseenter 模拟悬停（CDP 的 Input.dispatchMouseEvent 需要坐标，直接派发事件更稳）
  // ⚠️ 派发目标是 **`.list-menu-group`（组）**，不是 `.list-menu-parent`（父项按钮）：
  // M3 第 4 批改级联菜单后 `@mouseenter` 绑在组上，且 mouseenter 不冒泡 ——
  // 派发在子元素上永远不触发（第二十六轮修的判据滞后）。
  await cdp.evalJs(`(function () {
    var p = document.querySelector('.list-menu .list-menu-group')
    p.dispatchEvent(new MouseEvent('mouseenter', { bubbles: false }))
  })()`)
  await sleep(300)
  const subCount = await cdp.evalJs(`document.querySelectorAll('.list-menu .list-menu-sub').length`)
  step('悬停一级项自动展开二级选项', subCount > 0, `${subCount} 项`)
  await cdp.evalJs(`document.querySelector('.list-menu-btn').click()`)
  await sleep(200)

  // ── ⑤ 大纲识别标题 ─────────────────────────────────────────────
  // 造一篇带三级标题的笔记（脚本末尾会删）。
  // uid 必须是 **22 字符 base64url**（1.3 规格，后端强校验），
  // 随手写成 `ui9-<时间戳>` 会 400，后面每一步都会连带失败。
  const now = Date.now()
  const uid = Buffer.from(
    (() => {
      const b = new Uint8Array(16)
      for (let i = 0; i < 16; i += 1) b[i] = (now + i * 37) & 0xff
      return b
    })(),
  ).toString('base64url')
  const content = '# 一级标题\n\n正文段落。\n\n## 二级标题\n\n- 列表项\n\n### 三级标题\n\n结尾。\n'
  const mk = await api('POST', '/api/notes', { uid, title: `[UI9] 大纲验收`, content })
  console.log(`  造笔记: ${mk.status}`)
  if (mk.status === 200 || mk.status === 201) createdUids.push(uid)
  await sleep(300)

  /*
   * 让列表重新拉一次。
   *
   * 这一篇是**用 API 造的**，列表并不知道它存在；而当前筛选本来就是
   * "全部笔记"，再点一次 `setFilter` 是空操作（值没变 → 不触发 reload）。
   * 故先切到"收藏"再切回来，强迫 reload。真实用户没有这条路径
   * （列表里新建时会自己 reload）。
   */
  const clickQuick = (label) =>
    cdp.evalJs(`(function () {
      var x = Array.from(document.querySelectorAll('.side-item')).filter(function (e) {
        return (e.textContent || '').trim().indexOf('${label}') === 0
      })[0]
      if (x) x.click()
    })()`)
  await clickQuick('收藏')
  await sleep(500)
  await clickQuick('全部笔记')
  await sleep(1000)

  /*
   * 打开刚造的那篇：**必须走应用内的 router-link 点击**，不能用
   * `history.pushState` + popstate。后者写进去的 state 没有 Vue Router 的
   * 内部字段（`current` / `position` …），路由器之后每次 push 都会错乱 ——
   * 实测表现为"点新建/点卡片都不跳转"，看起来像功能坏了，其实是探针把
   * 路由状态踩坏了。（真实用户没有这条路径。）
   */
  const openOk = await cdp.evalJs(`(function () {
    var a = document.querySelector('.list-body .card[data-uid="${uid}"] .card-title')
    if (!a) return 'no-card'
    a.click(); return 'ok'
  })()`)
  console.log(`  打开带标题笔记: ${openOk}`)
  for (let i = 0; i < 40; i += 1) {
    if (await cdp.evalJs('!!document.querySelector(".np-body, .cm-host")')) break
    await sleep(200)
  }
  await sleep(700)
  const outline = await cdp.evalJs(`(function () {
    var items = Array.from(document.querySelectorAll('.ip-item')).map(function (e) {
      return (e.textContent || '').trim()
    })
    return { n: items.length, items: items, empty: document.querySelector('.ip-empty') ? document.querySelector('.ip-empty').textContent.trim() : null }
  })()`)
  step('大纲能识别到标题（≥3 条）', outline.n >= 3, `n=${outline.n} ${JSON.stringify(outline.items)}`)
  step('大纲不显示"还没有标题"', outline.empty === null, outline.empty || '')

  // ── ⑥ 新建 → 编辑态；打开已有 → 预览态 ─────────────────────────
  /*
   * 【第四十一轮】起"创建属于容器，不属于聚合视图"：`noCreateEntry` 为真时
   * （全部笔记 / 收藏 / 归档等聚合档，或带收窄）新建与「从模板新建」都不渲染 ——
   * 旧判据直接在"全部笔记"上点 `.list-new`，取到 null 后 `null.click()` 把整份
   * 脚本打断（后面的 ⑥~⑧ 全部没跑，报告却看着像"这几项没问题"）。
   * 先切到容器（收件箱），再点新建。
   */
  await cdp.evalJs(`(function () {
    var b = Array.from(document.querySelectorAll('.side-item')).filter(function (x) {
      return (x.textContent || '').trim().indexOf('收件箱') === 0
    })[0]
    if (b) b.click()
  })()`)
  await sleep(1200)
  const newBtnState = await cdp.evalJs(`(function () {
    var b = document.querySelector('.list-new')
    return b ? 'ok' : 'missing'
  })()`)
  step('切到容器（收件箱）后出现「新建」入口', newBtnState === 'ok', newBtnState)

  const uidBeforeNew = await cdp.evalJs(`location.pathname.split('/').pop() || ''`)
  await cdp.evalJs(`(function () { var b = document.querySelector('.list-new'); if (b) b.click() })()`)
  /*
   * 必须等 **URL 变成新 uid**，不能等"编辑器出现"—— 点击前编辑器就已经在
   * （上一篇还在），那个条件立刻成立，接着往下走会和"新建→跳转"抢跑：
   * 探针点了别的卡片，随后 createNoteInScope 里的 router.push 才落地，
   * 把它覆盖掉（表现为"点了新建没反应"、"点另一篇却进了编辑态"）。
   */
  for (let i = 0; i < 30; i += 1) {
    const cur = await cdp.evalJs(`location.pathname.split('/').pop() || ''`)
    if (cur !== uidBeforeNew && cur !== '') break
    await sleep(200)
  }
  // 跳到新笔记后还要等编辑器建好（mode=edit → buildEditor 在 nextTick 后）
  for (let i = 0; i < 20; i += 1) {
    if (await cdp.evalJs('!!document.querySelector(".cm-host, .np-body")')) break
    await sleep(200)
  }
  await sleep(400)
  const afterNew = await cdp.evalJs(`(function () {
    return { cm: !!document.querySelector('.cm-host'), np: !!document.querySelector('.np-body'),
      url: location.pathname + location.search, uid: location.pathname.split('/').pop() || '' }
  })()`)
  step('新建后确实跳到了新笔记', afterNew.uid !== uidBeforeNew && afterNew.uid !== '',
    `${uidBeforeNew} → ${afterNew.uid}`)
  const newUid = (afterNew.url.match(/\/note\/([^?]+)/) || [])[1]
  if (newUid && !createdUids.includes(newUid)) createdUids.push(newUid)
  step('新建笔记直接进入编辑态', afterNew.cm === true && afterNew.np === false,
    `cm=${afterNew.cm} np=${afterNew.np} url=${afterNew.url}`)
  step('新建后 ?mode=edit 已被消费（地址栏不残留）', !/mode=edit/.test(afterNew.url), afterNew.url)

  // 点另一篇已有笔记 → 必须回预览（必须换 uid，否则走不到"换篇"分支）
  const otherClicked = await cdp.evalJs(`(function () {
    var cur = location.pathname.split('/').pop()
    var cards = Array.from(document.querySelectorAll('.list-body .card[data-uid]'))
    var other = cards.filter(function (c) { return c.getAttribute('data-uid') !== cur })[0]
    if (!other) return 'no-other:' + cards.length
    other.querySelector('.card-title').click()
    return 'ok:' + other.getAttribute('data-uid')
  })()`)
  console.log(`  点另一篇: ${otherClicked}`)
  for (let i = 0; i < 20; i += 1) {
    if (await cdp.evalJs('!!document.querySelector(".cm-host, .np-body")')) break
    await sleep(200)
  }
  await sleep(400)
  const afterOpen = await cdp.evalJs(`(function () {
    return { cm: !!document.querySelector('.cm-host'), np: !!document.querySelector('.np-body'),
      url: location.pathname }
  })()`)
  step('点已有笔记回到预览态（不继承编辑态）', afterOpen.np === true && afterOpen.cm === false,
    `cm=${afterOpen.cm} np=${afterOpen.np} url=${afterOpen.url}`)

  // ── ⑦ 文件夹计数：数据变更后左栏自动刷新 ────────────────────────
  const folderName = `[UI9] 计数验收 ${String(now).slice(-6)}`
  const mkFolder = await api('POST', '/api/folders', { name: folderName })
  const newFolderId =
    (mkFolder.json && mkFolder.json.data && mkFolder.json.data.id) ||
    (mkFolder.json && mkFolder.json.id) ||
    null
  console.log(`  造文件夹: ${mkFolder.status} id=${newFolderId} body=${JSON.stringify(mkFolder.json).slice(0, 120)}`)
  // 移一篇笔记进新文件夹，然后广播"数据变了"（UI 里由属性面板 / 列表页发出）
  const listOne = await api('GET', '/api/notes?limit=1')
  const anyUid = listOne.json && listOne.json.data && listOne.json.data[0] ? listOne.json.data[0].uid : null
  let movedUid = null
  if (newFolderId && anyUid) {
    const mv = await api('PUT', `/api/notes/${anyUid}/move`, { folderId: newFolderId })
    console.log(`  移动笔记: ${mv.status}`)
    if (mv.status === 200) movedUid = anyUid
  }
  await cdp.evalJs(`window.dispatchEvent(new CustomEvent('gnote:notes-changed'))`)
  await sleep(900)
  const treeCount = await cdp.evalJs(`(function () {
    var rows = Array.from(document.querySelectorAll('.side-tree .side-node')).map(function (n) {
      return { name: (n.querySelector('.side-text') || {}).textContent || '',
        count: (n.querySelector('.side-count') || {}).textContent || '' }
    })
    return rows
  })()`)
  const mine = treeCount.find((r) => r.name.includes('[UI9] 计数验收'))
  step('新建文件夹后左栏出现且计数随移入更新为 1', !!mine && Number(mine.count) === 1,
    JSON.stringify(mine || treeCount))

  // 清场：把笔记移回、删文件夹、删临时笔记
  if (movedUid) await api('PUT', `/api/notes/${movedUid}/move`, { folderId: null })
  if (newFolderId) await api('DELETE', `/api/folders/${newFolderId}`)
  for (const u of createdUids) await api('DELETE', `/api/notes/${u}/permanent`)
  await cdp.evalJs(`window.dispatchEvent(new CustomEvent('gnote:notes-changed'))`)
} finally {
  const fails = results.filter((r) => !r.ok)
  console.log(`\nVERIFY_UI9 ${results.length - fails.length}/${results.length} 通过${skipped ? `（${skipped} 条因前提不成立 SKIP）` : ''}`)
  if (fails.length) console.log('FAILED: ' + fails.map((f) => f.name).join(' | '))
  await cdp.close?.()
  process.exitCode = fails.length ? 1 : 0
}
