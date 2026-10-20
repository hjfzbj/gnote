// scripts/verify/m34sup/check_p.mjs
import { readFileSync } from 'node:fs'

const ROOT = process.cwd()
function read(rel) {
  try { return readFileSync(`${ROOT}/${rel}`, 'utf8') } catch { return null }
}
/** 期望 s 中"存在"needle。 */
function has(rel, needle) { const s = read(rel); return s !== null && s.includes(needle) }
/** 期望 s 中"不存在"needle（旧写法已清除）。 */
function hasnt(rel, needle) { const s = read(rel); return s !== null && !s.includes(needle) }

const ED = 'web/src/views/NoteEditorView.vue'
const SHELL = 'web/src/components/AppShell.vue'
const SIDE = 'web/src/components/SidebarNav.vue'
const LIST = 'web/src/views/NoteListView.vue'
const IP = 'web/src/components/InfoPanel.vue'
const TOK = 'web/src/styles/tokens.css'
/** 取某条 CSS 规则的块体（从选择器到其后第一个顶格 `}`）。 */
function block(rel, sel) {
  const s = read(rel)
  if (!s) return ''
  const i = s.indexOf(sel)
  if (i < 0) return ''
  const j = s.indexOf('\n}', i)
  return j < 0 ? s.slice(i) : s.slice(i, j + 2)
}
const IDX = 'web/index.html'
const THEME = 'web/src/theme.ts'

const checks = [
  // ── 主题系统（19 / 23）──────────────────────────────────────────────
  ['P1  主题模块存在',            has(THEME, 'data-theme')],
  ['P2  color-scheme 同步',       has(THEME, 'colorScheme') || has(TOK, 'color-scheme')],
  ['P3  六套主题变量块', (() => {
    // 第二十轮：:root = paper（浅色默认，无属性选择器），其余五套各一个属性块。
    // paper 的身份靠 :root 里的正文色钉住（它的标志值 #37352f）。
    const s = read(TOK)
    if (!s) return false
    return ["data-theme='graphite'", "data-theme='sand'", "data-theme='graphite-dark'",
      "data-theme='midnight'", "data-theme='espresso'"].every((x) => s.includes(x)) &&
      s.includes('--c-text: #37352f')
  })()],
  ['P4  首屏免闪白内联脚本',      has(IDX, 'data-theme')],
  ['P5  theme-color 不再写死',    hasnt(IDX, 'name="theme-color" content="#ffffff"')],
  ['P6  Shiki 双主题一次生成',    has('web/src/markdown/phase2.ts', 'defaultColor: false')],
  ['P6b Shiki 变量按主题取值',     has('web/src/styles/markdown.css', '--shiki-')],
  ['P7  强调色上的文字色变量',    has(TOK, '--c-on-accent') && has(TOK, '--c-on-danger')],

  // ── 界面性能（20 / 21 / 22 / 25–30 / 37）─────────────────────────────
  ['P8  面板只动 transform',      has(ED, 'translateX(100%)')],
  ['P9  面板不挤压（绝对定位）',  has(ED, '.panel-zone {')],
  // 【第十一轮 · 判据换锚】阅读线 = 视口顶部 + READ_LINE_OFFSET(8px)，
  // 传参里多了这一项（旧锚点钉的是没有偏移量的写法）。
  ['P10 大纲用 lineBlockAtHeight 取行号', has(ED, 'view.lineBlockAtHeight(rect.top - view.documentTop + READ_LINE_OFFSET)')],
  ['P11 高亮二分查找',            has(IP, '(lo + hi) >> 1')],
  ['P12 大纲快照缓存',            has(ED, 'fallbackOutline ??=')],
  ['P13 panelContent 按需更新',   has(ED, 'if (outlineVisible.value) panelContent.value = t')],
  // 第九轮：去掉 `&& view` 这个守卫 —— `view` 只在**编辑态**存在，预览态下
  // 编辑器已销毁（destroyEditor）、`view` 为 null，补写永远不执行 →
  // 打开一篇有标题的笔记（默认预览）点开大纲，看到的是"这篇笔记还没有标题"。
  // `currentText()` 自带兜底（view ? doc : docText || note.content），不需要调用方判 view。
  //
  // 【第十二轮】再去掉 `if (!panelContent.value)` —— **只在空时才补**，于是第二次
  // 及以后打开面板拿到的是上一次快照：面板隐藏期间敲的 H2 / H3 全丢，大纲停在
  // "只有 H1"。打开面板是低频动作，无条件刷一次（一次 doc.toString()）完全值得。
  //
  // 反向那条用**行首锚定**的正则：注释里也要引用这个旧写法说明为什么删掉它，
  // 用 `includes` 判"不含"会被自己的注释打掉。
  // 【第十三轮】大纲：行高 28px（行业区间 26–30），且外层 padding 必须归零
  //（旧值外层 4 + 内层 4 相乘 → 行高约 38px，一屏少看三成条目）。
  ['P86 大纲条目行高 28px',
    has(IP, 'padding: 4px 8px') && block(IP, '.ip-item,').includes('padding: 0;')],
// 【第十一轮 · 用户定稿 · 判据换锚】高亮样式**只要前景色一样**。
// 去掉的几样各有明确代价（用户原话："不要背景色和左边框那没必要，会有性能损失"）：
//   · `background` —— 整行重绘；高亮是滚动中的高频事件，底色意味着每换一次
//     章节就要重画一整行的像素，而前景色只重画字形；
//   · `box-shadow: inset`（左边框）—— 同一量级的重绘，且圆角跟着 border-radius
//     走，视觉上是一颗圆头短棒（用户实测"圆角太大"）；
//   · `font-weight` —— 字重改变文字宽度 ⇒ 改变 flex 行内每个子项的尺寸 ⇒
//     **每次章节切换重排一整条**，是三者里最贵的一条。
// 【第十八轮 · 用户定稿 · 四换锚】墨黑 vs 中灰只差一个明度轴，第十七轮拉到
// 5.0:1 后用户复测仍"辨识度不够"。激活项改**链接蓝** `--c-outline-active`
// （行业主流口径：GitHub / VitePress / MDN 的 outline 激活项都是链接蓝 ——
// 色相差是比明度差更快的识别通道）。这是 4.6"彩色配额 = 一处（danger）"
// 纪律的定向放宽：激活蓝与 danger 同属**功能色**（表达状态而非装饰），
// 小面积文字专用，收口时删令牌 + 改回 `--c-accent` 即可。
// 现在高亮**只有前景色**：激活项取 `--c-outline-active`，非激活项取
// `--c-outline`。位移有没有回来由 P87b 行首锚定全局把守。
// 几何实测（激活/空闲两色对面板底色均 **对比度 ≥ 4.5:1**、无背景/阴影/圆角/
// 字重）在 acc-ui11。
['P87 大纲高亮只要前景色（位移已取消）',
  (() => {
    const b = block(IP, '.ip-ol.is-active')
    // 空闲项规则用**整段文本**做锚，不能 `block(IP, '.ip-ol {')`：文件注释里
    // 引用过旧写法 `.ip-ol { padding: 4px }`，indexOf 会先命中注释（实测）。
    // `.ip-ol {` 后紧跟换行 + 两个空格 + color，只有真规则长这样。
    return b.includes('color: var(--c-outline-active)') &&
      has(IP, '.ip-ol {\n  color: var(--c-outline);') &&
      !b.includes('transform') &&
      !b.includes('background') &&
      !b.includes('box-shadow') &&
      !b.includes('font-weight')
  })()],
// 【第二十轮】6 套主题（:root 默认块 + 5 个属性块），故两个大纲令牌各恰好
// 定义 6 次。写成 === 6 而不是 ≥7：多出来的那一份就是"又抄了一套"，正是
// 本册要防的漂移（第十九轮前的教训：tokens.css 与 markdown.css 各藏一份）。
['P89 大纲令牌每主题恰好一份定义',
  (() => {
    const s = read(TOK) || ''
    return (s.match(/--c-outline:/g) || []).length === 6 &&
      (s.match(/--c-outline-active:/g) || []).length === 6
  })()],
// 【第十九轮 → 第二十轮演进】主题架构护栏（用户原话："前期架构没有搭好，
// 后期不方便新增主题，那就麻烦大了"）。两条硬约束，保证"新增主题 = 加一个
// 变量块 + 注册表加一条 + 后端枚举加一个值"：
//   ① 槽位完整性 —— **每个主题块**必须覆盖 :root 里的**每一个 --c-* 槽位**。
//      漏一项，该主题下就有一处继承错值，且不报错（只能肉眼逐页找）；
//   ② 单一定义 —— 不得再用 prefers-color-scheme 媒体查询把整套令牌抄第二遍
//      （第十九轮前的教训：tokens.css 与 markdown.css 各藏一份深色，改一处漏
//      一处，没有任何机制兜得住）。system 由 theme.ts 解析后写进 data-theme。
['P90 主题槽位完整性（每个主题块覆盖全部 --c-* 槽位）',
  (() => {
    const s = read(TOK)
    if (!s) return false
    const cut = (sel) => {
      const i = s.indexOf(sel)
      if (i < 0) return ''
      const j = s.indexOf('\n}', i)
      return j < 0 ? s.slice(i) : s.slice(i, j)
    }
    const slots = (text) => new Set((text.match(/--c-[a-z0-9-]+:/g) || []).map((x) => x.slice(0, -1)))
    const rootSlots = slots(cut('\n:root {'))
    if (rootSlots.size === 0) return false
    // :root 自身即 paper（默认浅色）的块；其余五套各一个属性块，逐块校验。
    const SEL = [":root[data-theme='graphite'] {", ":root[data-theme='sand'] {",
      ":root[data-theme='graphite-dark'] {", ":root[data-theme='midnight'] {",
      ":root[data-theme='espresso'] {"]
    for (const sel of SEL) {
      const b = cut(sel)
      const bs = slots(b)
      if (bs.size === 0) return false
      for (const k of rootSlots) if (!bs.has(k)) return false
      // color-scheme 也是槽位（原生滚动条 / select / 日期选择器跟随它）。
      if (!b.includes('color-scheme:')) return false
    }
    return true
  })()],
['P91 system 只做设置不做主题（CSS 无第二份令牌）',
  hasnt(TOK, '@media (prefers-color-scheme') &&
  hasnt('web/src/styles/markdown.css', '@media (prefers-color-scheme') &&
  // theme.ts：注册表 + 运行时解析 + data-theme 只写解析后的具体主题。
  has(THEME, 'export const THEMES') &&
  has(THEME, 'function resolveSetting') &&
  has(THEME, "root.setAttribute('data-theme', id)") &&
  // 首屏内联脚本同口径（FOUC 防护不能落在另一套逻辑上）：7 态设置
  // （6 个主题 id + system）必须逐个出现在 index.html —— 漏一个该主题
  // 首屏就走兜底分支；三个镜象 key 同理。
  ['paper', 'graphite', 'sand', 'graphite-dark', 'midnight', 'espresso', 'system']
    .every((v) => has(IDX, `'${v}'`)) &&
  has(IDX, 'ui:theme-light') && has(IDX, 'ui:theme-dark')],
// 【第二十轮】注册表六套 + 三偏好模型（VS Code preferredLight/Dark 同款）：
// theme（6 id + system）/ theme_light（3 浅）/ theme_dark（3 深）。
['P92 THEMES 注册表六套且元信息完整',
  (() => {
    const s = read(THEME)
    if (!s) return false
    const ids = ['paper', 'graphite', 'sand', 'graphite-dark', 'midnight', 'espresso']
    // 每套一条：id 为键（带连字符的 id 在对象字面量里带引号）+ label + themeColor
    // + preview 五色。themeColor / preview 各恰好 6 处（preview 的锚点带引号，
    // 避开 Record 类型声明里那行 `preview: { bg: string; … }`）。
    return ids.every((id) => s.includes(`${id}: {`) || s.includes(`'${id}': {`)) &&
      (s.match(/label: '/g) || []).length === 6 &&
      (s.match(/themeColor: '/g) || []).length === 6 &&
      (s.match(/preview: \{ bg: '/g) || []).length === 6
  })()],
// 【第二十轮】跟随系统 = 三偏好：前端 theme.ts 有 theme_light / theme_dark，
// 后端 prefStore 白名单与迁移 004 同步（漏一处：跟随系统在服务端存不进去，
// 换设备后偏好丢失）。
['P93 跟随系统三偏好贯通前后端',
  has(THEME, 'theme_light') && has(THEME, 'theme_dark') &&
  has('internal/services/prefStore.go', '"theme_light"') &&
  has('internal/services/prefStore.go', '"theme_dark"') &&
  has('internal/db/migrations/004_theme_palettes.sql', 'theme_light') &&
  has('internal/db/migrations/004_theme_palettes.sql', "'graphite-dark'")],
// 【第二十轮】设置窗体落地（4.4.1 ④ / 4.6.1）：左分类导航 + 跟随系统开关 +
// 主题缩略卡，AppShell 持有开合并挂载；第一栏的循环切换按钮已并入
// （cycleTheme 随之删除 —— 6 选 1 是选择，不是循环）。
['P94 设置窗体落地（主题选择在内）',
  has('web/src/components/SettingsDialog.vue', 'class="st-switch"') &&
  has('web/src/components/SettingsDialog.vue', 'role="switch"') &&
  has('web/src/components/SettingsDialog.vue', 'ThemeCard') &&
  has('web/src/components/ThemeCard.vue', 'aria-pressed') &&
  has(SHELL, 'SettingsDialog') && has(SHELL, 'settingsOpen') &&
  hasnt(SIDE, 'cycleTheme')],
// 【第二十轮】主题预览色与 tokens.css 不漂移：注册表 preview 的每个 hex 都
// 必须出现在 tokens.css 里。漂移的后果不是报错，是"用户按预览卡选了主题，
// 实际界面长得不一样"（图文不符），且没有任何机制能自然兜住。
['P95 主题预览色与 tokens.css 一致',
  (() => {
    const s = read(THEME); const t = read(TOK)
    if (!s || !t) return false
    // 逐套取 preview 的五个 hex（label 带引号，避开 Record 类型声明那行；
    // 键名后的可选引号是给 'graphite-dark' 这类带连字符 id 的 —— 对象字面量
    // 里它们写作 'graphite-dark': {，[\w-]+ 后面先吃到一个引号才是冒号）。
    const entries = [...s.matchAll(/([\w-]+)'?:\s*\{\s*label: '[^']*'[\s\S]*?preview:\s*\{([^}]*)\}/g)]
    if (entries.length !== 6) return false
    return entries.every(([, , prev]) => {
      const hexes = [...prev.matchAll(/#[0-9a-f]{6}/g)].map((m) => m[0])
      return hexes.length === 5 && hexes.every((h) => t.includes(h))
    })
  })()],
// 【第二十轮】Shiki 深色规则按**族**分流（:root.dark）：三套深色主题共用一条
// 规则，新增深色主题自动继承、无需改 CSS。若退回按 id 逐套写，三套就得三条，
// 漏一套的后果是"那套主题下代码块还是浅色"且不报错。
['P96 Shiki 深色规则按族分流',
  has('web/src/styles/markdown.css', ':root.dark .markdown-body .shiki') &&
  hasnt('web/src/styles/markdown.css', ":root[data-theme='midnight'] .markdown-body .shiki")],
// 位移全局把守。**不能**用 `hasnt(IP, 'translateX')`：InfoPanel.vue 的注释里
// 引用了旧写法 `transform: translateX(3px)` 说明为什么删掉它，`includes` 判
// "不含"会被自己的注释打掉（同 P14 的教训，故用行首锚定的正则——注释行有
// ` *   · ` 前缀，`^\s*transform` 匹配不上）。
['P87b 大纲无位移实现（行首锚定全局）', !/^\s*transform:/m.test(read(IP) || '')],
  // auto-reveal：只有高亮而没有"把高亮项带进视野"，长文档里等于没高亮
  ['P88 大纲 auto-reveal',       has(IP, 'function revealActive') && has(IP, "flush: 'post'")],
  ['P14 打开面板补内容（无条件刷新，不靠"是否为空"）',
    has(ED, 'panelContent.value = currentText()') &&
      !/^\s*if \(!panelContent\.value\)/m.test(ED)],
  ['P15 列表 content-visibility', has(LIST, 'content-visibility: auto')],
  ['P16 列表占位尺寸',            has(LIST, 'contain-intrinsic-size')],
  ['P17 进度条用 scaleX',         has(ED, 'transform: scaleX(')],
  ['P18 will-change 不常驻',      has(ED, '.panel-zone.zone-open .panel {')],
  ['P19 resize 用 rAF 合并',      has(ED, 'resizeRaf')],
  ['P20 三栏 contain',            (read(SHELL) || '').includes('contain: layout paint')],

  // ── 移动优先与断点（24 / 31 / 34 / 35）───────────────────────────────
  ['P21 外壳 840 断点',           has(SHELL, '@media (min-width: 840px)')],
  ['P22 外壳 1081 断点',          has(SHELL, '@media (min-width: 1081px)')],
  ['P23 面板 841 断点',           has(ED, '@media (min-width: 841px)')],
  ['P24 侧栏折叠 1081 断点',      has(SIDE, '@media (min-width: 1081px)')],
  ['P25 JS isDesktop 同口径',     has(ED, "matchMedia('(min-width: 1081px)')")],
  ['P26 移动端隐藏停靠条',        has(ED, '.dock {')],
  ['P27 zone-open 在断点内',      (() => {
    // 必须用带空格花括号的**完整选择器**：裸的 '.panel-zone.zone-open' 会先命中
    // 断点外的 `.panel-zone.zone-open .panel`（will-change 规则，那条本就该在外面）。
    const s = read(ED) || ''
    const i = s.indexOf('.panel-zone.zone-open {')
    const j = s.indexOf('@media (min-width: 841px)')
    return i > 0 && j > 0 && i > j
  })()],

  // ── 二次审查项（33 / 36）─────────────────────────────────────────────
  ['P28 降级阈值 220',            has(LIST, 'const NARROW_PX = 220')],
  ['P29 不再 watch 非响应式 view', hasnt(ED, 'watch(\n  () => view,')],
  // 【第十一轮 · 判据换锚】原先是单独的 `watch(viewSeq, …)`；现在滚动容器换了
  // 就要重挂，切形态（编辑/预览/分屏）同样要重挂，故依赖并进同一个 watch。
  // 仍必须 watch 响应式的 `viewSeq` 而不是 `view`：`view` 是普通变量（非 ref），
  // `watch(() => view, ...)` 建立不起依赖、回调永不触发，是个静默失效的空 watch。
  ['P30 watch viewSeq',           has(ED, 'watch([() => mode.value, viewSeq]')],
  ['P31 viewSeq 已声明',          has(ED, 'const viewSeq = ref(0)')],

  // ── 响应式溢出防御（38–40）────────────────────────────────────────────
  ['P32 批量按钮防溢出',          has(LIST, '.act-btn {') && has(LIST, 'text-overflow: ellipsis')],
  ['P33 列表 meta 可收缩',        (() => {
    // 精确取 `.card-list .card-meta { ... }` 块：不能只判"全文有 flex: none"
    // （基础态的 .card-meta 可能另有用途），必须落在这条覆写规则里。
    const s = read('web/src/components/NoteCard.vue') || ''
    const i = s.indexOf('.card-list .card-meta {')
    if (i < 0) return false
    const body = s.slice(i, s.indexOf('}', i))
    return body.includes('flex: 0 1 auto') && body.includes('overflow: hidden')
  })()],
  ['P34 菜单项防溢出',            has('web/src/components/ContextMenu.vue', '.ctx-item {') &&
                                  has('web/src/components/ContextMenu.vue', 'text-overflow: ellipsis')],

  // ── 第三轮：性能与移动端（41–44）───────────────────────────────────────
  ['P35 同步滚动用游标',          has(ED, 'function scanLineNodes') && has(ED, 'lastLineIdx')],
  ['P36 不再线性全扫',            hasnt(ED, 'for (let i = 0; i < nodes.length; i++) {\n    if (nodes[i].getBoundingClientRect().top')],
  ['P37 骨架屏用 opacity',        has(LIST, 'sk-pulse') && hasnt(LIST, 'sk-shimmer')],
  ['P38 菜单高度上限用 dvh',      has('web/src/components/ContextMenu.vue', 'max-height: calc(100dvh - 16px)')],
  ['P39 搜索面板用 dvh',          has('web/src/components/SearchPanel.vue', 'max-height: 76dvh')],

  // ── 第四轮：响应式与性能（45–53）───────────────────────────────────────
  ['P40 宽表格可横滚',            (() => {
    const s = read('web/src/styles/markdown.css') || ''
    const i = s.indexOf('.markdown-body table {')
    if (i < 0) return false
    const body = s.slice(i, s.indexOf('}', i))
    // 三属性必须同给：缺 max-width 会让小表格也按 max-content 撑开
    return ['display: block', 'width: max-content', 'max-width: 100%', 'overflow-x: auto']
      .every((k) => body.includes(k))
  })()],
  ['P41 Tablet Portrait 双栏',    has(SHELL, '@media (min-width: 600px)')],
  ['P42 汉堡 ≥1081 隐藏',         (() => {
    const s = read(LIST) || ''
    const i = s.indexOf('@media (min-width: 1081px)')
    if (i < 0) return false
    return s.slice(i, s.indexOf('}', i)).includes('.list-burger')
  })()],
  ['P43 840 档 pinned 才折叠',    has(SIDE, '.side-pinned .side-collapse')],
  ['P44 桌面折叠无条件',          (() => {
    const s = read(SIDE) || ''
    const i = s.indexOf('@media (min-width: 1081px)')
    if (i < 0) return false
    // 必须是裸的 .side-collapse（不带 .side-pinned 前缀），否则仍受 pinned 影响
    return s.slice(i, s.indexOf('}', i)).includes('.side-collapse {')
  })()],
  ['P45 zen 同时关抽屉',          has(SHELL, 'if (!zenMode.value) drawerOpen.value = false')],
  ['P46 面板用 dvh',              has(ED, 'max-height: 72dvh')],
  ['P47 导图高度受限',            has(IP, 'height: min(320px, 50dvh)')],
  // 【第十一轮 · 判据换锚】IntersectionObserver 已整段删除（IO 回答"谁进入了
  // 判定带"，而"当前章节"是位置问题，且尾部章节必错）。预览态改为与编辑态
  // **同一个滚动监听**：顶边数组缓存 + 二分，判定逻辑完全共用。
  ['P48 预览态顶边缓存 + 二分',   has(ED, 'previewTops') && has(ED, 'const mid = (lo + hi) >> 1')],
  ['P49 拖拽缓存矩形',            has(ED, 'dragRect') && has(ED, 'dragRaf')],
  ['P50 拖拽不再每事件读几何',    hasnt(ED, 'function onDividerMove(e: PointerEvent): void {\n  if (!dragging.value || !bodyEl.value) return')],

  // ── 第五轮：大纲正确性 / 长文重排 / 遮挡（54–60）──────────────────────
  ['P51 大纲不再用 viewport',     hasnt(ED, 'const vpFrom = view.viewport.from')],
  ['P52 大纲用 lineBlockAtHeight', has(ED, 'view.lineBlockAtHeight(rect.top - view.documentTop + READ_LINE_OFFSET)')],
  ['P53 预览块跳过渲染',          (() => {
    const s = read('web/src/styles/markdown.css') || ''
    const i = s.indexOf('.markdown-body > * {')
    if (i < 0) return false
    const body = s.slice(i, s.indexOf('}', i))
    return body.includes('content-visibility: auto') && body.includes('contain-intrinsic-size')
  })()],
  ['P54 打印还原渲染跳过',        has('web/src/styles/print.css', 'content-visibility: visible')],
  ['P55 悬浮工具栏垂直夹取',      has('web/src/components/FloatingToolbar.vue', 'window.innerHeight - height - 8')],
  ['P56 返回箭头按列表列判定',    has(ED, 'listColumnVisible') && has(ED, 'v-if="!listColumnVisible"')],
  ['P57 对话框高度上限',          has('web/src/components/ConfirmDialog.vue', 'max-height: calc(100dvh - 32px)')],
  // 第九轮：挤压式**作废**。宽屏挤压会随面板开合改变正文列宽度（1600 下
  // 1576 → 1228，一次完整重排），且折叠栏后 `.panel-zone` 的 right:0 落在
  // 宽盒子右缘、面板被推出屏幕。现口径：**恒覆盖 + 纯平移**，正文列宽度在
  // 视口不变时一次都不重算。判据两头钉：新机制在（固定画布 + 反向平移），
  // 旧机制不在（没有 ≥1440 挤压块）。
  ['P58 面板恒覆盖 + 平移（挤压式作废）',
                                 has(SHELL, '--rail-shift-max: 560px') &&
                                 has(SHELL, 'width: min(var(--content-max-width), calc(100% - var(--rail-shift, 0px)))') &&
                                 has(SHELL, 'transform: translateX(calc(-1 * var(--rail-shift, 0px)))') &&
                                 hasnt(ED, '@media (min-width: 1440px)') &&
                                 hasnt(SHELL, '@media (min-width: 1440px)')],
  ['P59 选择弹窗 dvh',            has('web/src/components/PickerDialog.vue', 'max-height: 70dvh')],

  // ── 反向断言：这些旧写法必须消失 ─────────────────────────────────────
  ['P60 无 max-width 布局断点',   ['web/src/components/AppShell.vue','web/src/views/NoteEditorView.vue',
                                  'web/src/views/NoteListView.vue','web/src/components/SidebarNav.vue',
                                  'web/src/components/NotePreview.vue']
                                 .every((f) => hasnt(f, '@media (max-width'))],
  ['P61 高亮不读几何取坐标',      hasnt(ED, 'posAtCoords({ x: box.left + 8, y: box.top + 8 })')],
  ['P62 进度条不动画 width',      hasnt(ED, 'transition: width 0.2s ease-out')],
  ['P63 折叠不做布局动画',        hasnt(SHELL, 'transition: flex-basis')],

  // ── 5.2 拆分：事件接线（第 71 条）—— 光有按钮没接线等于没做 ──────────────
  ['P80 编辑器接了 split 事件',   has(ED, '@split="onSplitSelection"')],
  ['P81 编辑器传了 readOnly',     has(ED, ':read-only="readOnly"')],
  ['P82 拆分提示条有样式',        has(ED, '.split-bar {')],

  // ── 第六轮：按基线 diff 逐项补齐的覆盖缺口（61–70）────────────────────
  ['P64 启动时同步服务端主题',  has('web/src/main.ts', 'syncThemeFromServer()') &&
                                  has('web/src/theme.ts', 'syncThemeFromServer')],
  ['P65 主题镜象持久化',        has('web/src/theme.ts', 'function readSettingMirror') &&
                                  has('web/src/theme.ts', 'function writeMirror')],
  ['P66 主题值白名单校验',      has('web/src/theme.ts', 'function isThemeId') &&
                                  has('web/src/theme.ts', 'function isThemeSetting')],
  ['P67 tagPrefix 解析入口',    has('internal/handlers/noteHandler.go', 'Query("tagPrefix")')],
  ['P68 游标三分支前置置顶',    (() => {
    const s = read('internal/services/cursor.go') || ''
    // sortSpecOf 的三个分支（SortCreated / SortTitle / default）首键都必须是 SortKeyInt
    return (s.match(/SortKeyInt, SortKey(?:Time|Text)/g) || []).length >= 3
  })()],
  ['P69 当前高亮 prop 已传递',  has(LIST, ':current="n.uid === currentUid"')],
  ['P70 卡片声明 current prop', has('web/src/components/NoteCard.vue', 'current?: boolean')],
  ['P71 卡片摘要两行截断',      (() => {
    const s = read('web/src/components/NoteCard.vue') || ''
    const i = s.indexOf('.card-card .card-excerpt')
    if (i < 0) return false
    return s.slice(i, s.indexOf('}', i)).includes('line-clamp: 2')
  })()],
  ['P72 列表态标题降一档',      (() => {
    const s = read('web/src/components/NoteCard.vue') || ''
    const i = s.indexOf('.card-list .card-title')
    if (i < 0) return false
    return s.slice(i, s.indexOf('}', i)).includes('--fs-14')
  })()],
  ['P73 预览 600 断点方向',     (() => {
    const s = read('web/src/components/NotePreview.vue') || ''
    const i = s.indexOf('.np-body {')
    const body = s.slice(i, s.indexOf('}', i))
    const m = s.indexOf('@media (min-width: 600px)')
    // 基础态必须是最小屏的 16px；32px 只能在 ≥600 断点里
    return body.includes('var(--sp-4)') &&
           m > 0 && s.slice(m, s.indexOf('}', s.indexOf('.np-body', m))).includes('var(--sp-8)')
  })()],
  ['P74 搜索面板基础态非 8vh',  has('web/src/components/SearchPanel.vue', 'max(var(--sp-4), 4dvh)')],
  ['P75 菜单可点外部关闭',      has(LIST, 'function onDocPointerDown')],
  ['P76 菜单可 Esc 关闭',       has(LIST, 'function onDocKeydown')],
  ['P77 面板焦点移出收起',      has(ED, 'function onZoneFocusOut')],
  ['P78 标签树可折叠',          has(SIDE, 'function toggleTagExpand')],
]

let fail = 0
for (const [name, ok] of checks) {
  console.log(`${ok ? 'PASS' : 'FAIL'}  ${name}`)
  if (!ok) fail++
}
console.log(`\nP 组：${checks.length - fail}/${checks.length} 通过`)
process.exit(fail === 0 ? 0 : 1)
