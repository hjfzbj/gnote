// scripts/verify/m34sup/check_p.mjs
import { readFileSync, readdirSync, statSync } from 'node:fs'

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
  /*
   * 【第三十六轮 · 判据反转】原先断言列表**必须**有 `content-visibility: auto`。
   *
   * 撤销理由（实测，与第三十四轮预览态同源）：占位高度 `contain-intrinsic-size:
   * auto 96px` 与真实行高（列表态 64 / 带封面卡片 180）必然不符 ⇒ 换筛选 /
   * 文件夹 / 标签时整块 items 替换，新卡片先按 96px 铺一遍、进视口再校正，
   * 一屏之内二次跳动（"第二栏刷新有残影"）；同时滚动锚定会反向调整 scrollTop。
   *
   * 判据改为**禁止回潮**：任何行首的 `content-visibility` 都算违规。
   * 用行首锚定而不是 `hasnt` —— 本文件与组件注释里都引用了这个属性名，
   * `includes` 会被自己的注释打掉（P14 / P87b 的同一条教训）。
   */
  ['P15 列表不用 content-visibility（高度语义必须真实）',
    !/^\s*content-visibility:/m.test(read(LIST) || '') &&
      has(LIST, 'contain: layout paint')],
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
  /*
   * 【第三十六轮】判据反转。原期望是"预览块用 `content-visibility: auto` 跳过
   * 渲染"，那是第三十四轮之前的实现；第三十四轮实测出它的三个致命副作用后
   * **已把整条规则撤掉**（markdown.css 顶部有完整复盘）：
   *   ① 占位 88px 与真实块高不符 ⇒ 总高系统性低估 27–48%，其后所有顶边皆错；
   *   ② 每次跳转翻转类 ⇒ 布局回塌 ⇒ 总高缩水 ⇒ 滚动锚定搬视口 = 用户报的抖动；
   *   ③ 两帧后的延迟校正落在 +1202ms ⇒ "跳完一秒又动一下"。
   * 现在预览几何是全文一次性真实布局，因此这条判据必须断言**没有**该属性。
   */
  ['P53 预览块不跳过渲染（几何必须真实）', (() => {
    const s = read('web/src/styles/markdown.css') || ''
    // 只认行首的真实声明，避开注释里出现的同名字样（注释行首是 ` * `）
    return !/^\s*content-visibility:\s*auto/m.test(s)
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
  // 【第四十一轮 · 判据换锚】列表改为 `listRows` 统一渲染（每日笔记要按月分组，
  // 卡片不能再直接 `v-for="n in items"`），别名由 `n.` 变成 `row.note.`。
  ['P69 当前高亮 prop 已传递',  has(LIST, ':current="row.note.uid === currentUid"')],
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

  // ══ M3 第 5 批（五视图 / 回收站 / 4.11 其余页面 / 快速捕获）═════════════
  // 任务视图三模式：4.3.1 的底部导航只有 5 位，"日历"只能作为任务视图的标签。
  ['P97 任务视图三模式',        has('web/src/views/TasksView.vue', "'list' | 'kanban' | 'calendar'")],
  ['P98 任务视图吃 ?view 参数',  has('web/src/views/TasksView.vue', 'route.query.view')],
  // 一份文档只能有一个 main（4.13 语义）→ 嵌入时根元素降级为 section。
  ['P99 日历嵌入不嵌套 main',    has('web/src/views/CalendarView.vue', "props.embedded ? 'section' : 'main'")],
  // 4.3.6：看板拖拽只由把手发起，把手 touch-action: none，卡片本体保持 auto。
  ['P100 看板把手禁滚动',        (() => {
    const s = read('web/src/views/TasksView.vue') || ''
    const i = s.indexOf('.tv-grip {')
    if (i < 0) return false
    return s.slice(i, s.indexOf('}', i)).includes('touch-action: none')
  })()],
  // 4.10：看板两条截断提示并存，且分组截断**必须带 N**（hiddenTasks）。
  ['P101 看板两条截断提示',      has('web/src/views/TasksView.vue', 'hiddenTasks') &&
                                  has('web/src/views/TasksView.vue', 'uniqueTaskCount > 500')],
  // 4.10：图谱节点 ≤ 500 / 边 ≤ 2000，超出顶部提示"已截断"。
  ['P102 图谱截断提示',          has('web/src/views/GraphView.vue', 'truncated')],
  // 4.10：回收站条目可打开但只读（deleted_at 非空 → 只读），且有剩余天数。
  ['P103 回收站剩余天数',        has('web/src/views/TrashView.vue', 'remainingDays')],
  ['P104 回收站只读提示条',      has(ED, 'ro-bar')],
  // 4.10 硬性：只读态**不得启动自动保存**，否则回收站笔记被无意义地刷新版本。
  ['P105 只读不触发自动保存',    has(ED, 'readOnly') && read(ED).includes('if (readOnly')],
  // 4.11：版本历史顶部固定提示 + 恢复二次确认。
  ['P106 版本历史 30 版本提示',  has('web/src/components/VersionHistoryDialog.vue', '保留最近 30 个版本')],
  // 4.11 + 4.7：导出 PDF 必须有菜单/命令入口（Ctrl+P 已被命令面板占用）。
  ['P107 导出 PDF 双入口',       has('web/src/components/CommandPalette.vue', 'editor.exportPdf') &&
                                  has(ED, "onMoreSelect('pdf')")],
  // 4.11：四粒度导出 —— archive / portable / 单篇 .md / 导入。
  ['P108 导入导出四种粒度',      (() => {
    const s = read('web/src/views/TransferView.vue') || ''
    return s.includes('value="archive"') && s.includes('value="portable"') &&
      s.includes('value="tag"') && s.includes('value="folder"')
  })()],
  // 4.11：导入 indexing 阶段必须有明文提示（期间编辑暂缓保存）。
  ['P109 indexing 阶段提示',     has('web/src/views/TransferView.vue', '正在建立全文索引，期间编辑将暂缓保存')],
  // 5.13：快速捕获落收件箱系统文件夹。
  ['P110 快速捕获存收件箱',      has('web/src/components/QuickCaptureDialog.vue', 'inboxFolderId')],
  // 4.10：收件箱空态引导 Alt+Q。
  ['P111 收件箱空态引导',        has(LIST, 'Alt+Q')],
  // 4.9 / 4.10：写作统计的桌面入口 = 设置页「写作」栏（迷你热图在侧栏）。
  ['P112 写作统计落设置',        has(SHELL, "settingsCategory.value = 'writing'")],

  // ══ M3 第 6 批（多标签 / 键位 / 命令面板 / 移动端 / a11y）════════════════
  // 5.13.1：14 个动作逐个在表内（数量对不上 = 有动作漏配）。
  ['P113 键位表 14 个动作',      (() => {
    const s = read('web/src/composables/useKeybindings.ts') || ''
    const i = s.indexOf('export const DEFAULT_BINDINGS')
    if (i < 0) return false
    const body = s.slice(i, s.indexOf('\n}', i))
    return (body.match(/^\s{2}\w+:/gm) || []).length === 14
  })()],
  // 裸键劫持：无修饰键的单独字母/数字不可绑（否则输入框里打字就触发命令）。
  ['P114 裸键不可绑定',          has('web/src/composables/useKeybindings.ts',
    'if (!combo.ctrl && !combo.alt && !combo.meta) return null')],
  // 键位串顺序必须固定：前端存库、后端校验、冲突比对三处要拼出同一个串。
  ['P115 修饰键顺序固定',        (() => {
    const s = read('web/src/composables/useKeybindings.ts') || ''
    const i = s.indexOf('function modsOf')
    if (i < 0) return false
    const body = s.slice(i, s.indexOf('\n}', i))
    const a = body.indexOf("parts.push('Ctrl')")
    const b = body.indexOf("parts.push('Shift')")
    const c = body.indexOf("parts.push('Alt')")
    return a > 0 && a < b && b < c
  })()],
  ['P116 浏览器保留键表',        has('web/src/composables/useKeybindings.ts', 'RESERVED_COMBOS') &&
                                  has('web/src/composables/useKeybindings.ts', "'Ctrl+T'")],
  // 5.13.1 冲突在保存时拒绝：后端也校验一次（前端绕过时仍被拦）。
  ['P117 后端拒绝键位冲突',      has('internal/services/prefStore.go', '同时绑定了')],
  // 5.16 归属：本地态走 localStorage，**不进 preferences**。
  ['P118 多标签纯本地',          has('web/src/state/tabs.ts', 'ui:tabs')],
  ['P119 最近查看纯本地',        has('web/src/state/recents.ts', 'ui:recent-notes')],
  ['P120 最近搜索纯本地',        has('web/src/state/recents.ts', 'ui:recent-searches')],
  ['P121 导航栈入栈',            has('web/src/state/navHistory.ts', 'afterEach')],
  // 4.4.3.2 + 4.13：面板四动作是信息面板的键盘可达路径，缺一即键盘用户不可达。
  ['P122 命令面板四动作齐全',    (() => {
    const s = read('web/src/components/CommandPalette.vue') || ''
    return ['info.outline', 'info.outgoing', 'info.backlinks', 'info.mindmap'].every((x) => s.includes(x))
  })()],
  // 4.9：设置页 9 个分类（外观/编辑器/写作/历史/备份/附件/快捷键/安全/数据）。
  ['P123 设置页九分类',          (() => {
    const s = read('web/src/components/SettingsDialog.vue') || ''
    const i = s.indexOf('const CATEGORIES')
    if (i < 0) return false
    // 注意从 `= [` 起切：类型标注 `{ id: string; label: string }[]` 里也有 `]`，
    // 直接用 indexOf(']') 会在类型处截断，数出 0 个分类（假 FAIL）。
    const eq = s.indexOf('= [', i)
    if (eq < 0) return false
    const body = s.slice(eq, s.indexOf(']', eq))
    return (body.match(/\{ id: '/g) || []).length === 9
  })()],
  // 4.9：即时生效无保存栏（改一项写一项）。
  ['P124 设置即时生效',          has('web/src/components/SettingsDialog.vue', 'async function putPref')],
  // 4.3.1：底部导航五位置 + FAB（单击新建 / 长按快速捕获）。
  ['P125 底部导航五位置',        (() => {
    const s = read('web/src/components/MobileTabBar.vue') || ''
    return (s.match(/class="mtb-btn"/g) || []).length === 4 && s.includes('class="mtb-fab"')
  })()],
  // 4.3.1：safe-area 两套值（standalone / 普通网页），不许只写一套。
  ['P126 safe-area 两套值',      has('web/src/components/MobileTabBar.vue', 'mtb-standalone') &&
                                  has('web/src/components/MobileTabBar.vue', 'env(safe-area-inset-bottom')],
  // 4.3.1：长按要有视觉反馈（放大）+ 触觉反馈。
  ['P127 FAB 长按反馈',          has('web/src/components/MobileTabBar.vue', 'fab-press') &&
                                  has('web/src/components/MobileTabBar.vue', 'vibrate')],
  // 4.3.4：闲置自动隐藏、任意交互唤醒（只走 transform，不重排）。
  ['P128 沉浸态自动隐藏',        has('web/src/components/MobileTabBar.vue', 'mtb-hidden') &&
                                  has('web/src/components/MobileTabBar.vue', 'IDLE_MS')],
  // 4.3.6：阈值常量化，且拖拽类 touch-action: none。
  ['P129 手势阈值常量化',        (() => {
    const s = read('web/src/composables/useGestures.ts') || ''
    return ['SWIPE_PX = 60', 'LONG_PRESS_MS = 500', 'EDGE_PX = 24', 'PULL_PX = 60', 'DOUBLE_TAP_MS = 300']
      .every((x) => s.includes(x))
  })()],
  // 4.3.6：手势不是唯一路径 → 编辑器要有"更多"抽屉（右抽屉的菜单等价入口）。
  ['P130 手势有菜单等价入口',    has(ED, 'gnote:right-drawer') && has(ED, 'aria-label="更多格式与信息面板"')],
  // 4.3.3：移动端预览态底部工具栏是「编辑 / 复制全文 / 导出 PDF」三键。
  ['P131 预览态三键',            has(ED, 'MOBILE_PREVIEW')],
  // 4.13：保存状态 aria-live 播报。
  ['P132 保存状态 aria-live',    has(ED, 'aria-live="polite"')],
  // 4.13：prefers-reduced-motion 关位移与缩放。
  ['P133 reduced-motion 响应',   has(TOK, '@media (prefers-reduced-motion: reduce)')],
  // 4.13：文本输入不画环（Chrome 对文本输入"任何聚焦方式都匹配 focus-visible"）。
  ['P134 文本输入不画焦点环',    has(TOK, 'input:focus-visible') && has(TOK, '[contenteditable]:focus-visible')],
  // 11.3：PWA 三个标签（manifest / apple-touch-icon / theme-color）。
  ['P135 PWA 三标签',            has(IDX, 'rel="manifest"') &&
                                  has(IDX, 'rel="apple-touch-icon"') &&
                                  has(IDX, 'name="theme-color"')],
  ['P136 manifest standalone',   has('web/public/manifest.json', '"display": "standalone"')],
  // 4.5：移动端触摸目标 48px（底部工具栏按钮 / 卡片操作 / 底栏）。
  // 4.5：触摸目标。**第二十二轮改口径**：尺寸不再散落在各组件里写死，
  // 唯一来源是 tokens.css 的 `--tap-min`（基础态 48 = 移动档，`min-width: 840px`
  // 降 36 = 桌面档）。故判据从"某文件里有 48px 字面量"改成"令牌两档都在 +
  // 组件确实引用令牌 + 编辑器里不再残留 28px 的图标按钮宽度"。
  // 只判字面量会**奖励硬编码**：把尺寸搬进令牌后旧判据反而红，那不是缺陷。
  ['P137 触摸目标 48px', has(ED, 'flex: 0 0 var(--tap-min)') &&
                        has('web/src/styles/tokens.css', '--tap-min: 48px') &&
                        has('web/src/styles/tokens.css', '--tap-min: 36px') &&
                        !has(ED, 'width: 28px') &&
                        has('web/src/components/NoteCard.vue', 'min-height: 48px')],
  // ── 5.2 / 3.3：`api.get` 的壳约定（第二十二轮全量把守）───────────────
  //
  // `request()` 在非 `full` 路径上 **已经** `return json.data`，所以
  // `api.get<{ data?: X }>` / `api.get<{ items?: X }>` 再读 `r.data` / `r.items`
  // 恒得 `undefined` —— 类型断言骗得过 `vue-tsc`，源码级逐条判据也看不出来，
  // 表现是"面板永远空 / 永远提示没有可选项 / 一律降级渲染"且**不报错**。
  // 本轮已实测踩到 6 处（设置页热图、设置页孤儿队列、附件页恢复关联搜索、
  // 看板分组、编辑器「合并至…」、正文附件 MIME），故做成**全量**把守：
  // 新文件再写这种形状直接判红。列表类请用 `api.getList`（返回 {data,cursor}），
  // 平铺响应请用 `api.get(..., { full: true })`。
  ['P139 api.get 不得再读 data/items 壳', (() => {
    const files = []
    const walk = (d) => {
      for (const name of readdirSync(`${ROOT}/${d}`)) {
        if (name === 'node_modules' || name === 'dist') continue
        const rel = `${d}/${name}`
        if (statSync(`${ROOT}/${rel}`).isDirectory()) walk(rel)
        else if (/\.(ts|vue)$/.test(name)) files.push(rel)
      }
    }
    walk('web/src')
    const bad = []
    for (const f of files) {
      const s = read(f) || ''
      // 剥注释：注释里引用旧写法（说明为什么禁）不算违规。
      const stripped = s.replace(/\/\*[\s\S]*?\*\//g, '').replace(/<!--[\s\S]*?-->/g, '')
        .replace(/(^|\s)\/\/[^\n]*/g, '$1')
      if (/api\.get<\{[^}]*\b(data|items)\??\s*:/.test(stripped)) bad.push(f)
    }
    if (bad.length) console.log('    P139 违规文件：' + bad.join(', '))
    return bad.length === 0
  })()],
  // 4.6：canvas / 绘图 API **不解析 CSS 变量** —— 把 `'var(--c-accent)'` 交给
  // cytoscape 会被当非法值丢掉、回落默认黑（"图谱节点全黑"且不报错）。
  // 必须 `getComputedStyle().getPropertyValue()` 取已解析的具体颜色，并在
  // 已解析主题变化时重建样式表（否则切主题后画布不重绘）。
  // 判据只禁**JS 字符串字面量**形式的 `'var(--c-…`，CSS 里的 `var(--c-…)`
  // 是正确写法、不能一起禁。
  //
  // 【判据修正】"不含"必须**先剥注释**再判：上面这段注释本身就要引用
  // `'var(--c-accent)'` 来说明为什么禁它，用裸 `hasnt` 会被自己的注释打掉
  // （实测就是这么红的）。口径与 P138 / P139 完全一致。
  ['P140 图谱画布取计算值（4.6）', (() => {
    const s = read('web/src/views/GraphView.vue')
    if (s === null) return false
    const stripped = s.replace(/\/\*[\s\S]*?\*\//g, '').replace(/<!--[\s\S]*?-->/g, '')
      .replace(/(^|\s)\/\/[^\n]*/g, '$1')
    return stripped.includes('getPropertyValue') &&
      stripped.includes('getComputedStyle') &&
      stripped.includes('resolvedTheme') &&
      !stripped.includes("'var(--c-") &&
      !stripped.includes('"var(--c-')
  })()],
  // 4.2：**禁用 max-width 布局断点**（全量把守：新文件也不许带回来）。
  ['P138 全局无 max-width 断点', (() => {
    const files = [
      'web/src/components/AppShell.vue', 'web/src/views/NoteEditorView.vue',
      'web/src/views/NoteListView.vue', 'web/src/components/SidebarNav.vue',
      'web/src/components/NotePreview.vue', 'web/src/components/TabBar.vue',
      'web/src/components/MobileTabBar.vue', 'web/src/components/SettingsDialog.vue',
      'web/src/components/VersionHistoryDialog.vue', 'web/src/components/CommandPalette.vue',
      'web/src/components/ShortcutsDialog.vue', 'web/src/components/QuickCaptureDialog.vue',
      'web/src/components/TemplatePickerDialog.vue', 'web/src/views/TasksView.vue',
      'web/src/views/CalendarView.vue', 'web/src/views/GraphView.vue',
      'web/src/views/TrashView.vue', 'web/src/views/TagsView.vue',
      'web/src/views/TemplatesView.vue', 'web/src/views/AttachmentsView.vue',
      'web/src/views/TransferView.vue', 'web/src/components/WritingStatsPanel.vue',
    ]
    return files.every((f) => {
      const s = read(f)
      if (s === null) return false
      // 剥掉 CSS 块注释与行注释后再判（注释里引用旧写法不算违规）。
      const stripped = s.replace(/\/\*[\s\S]*?\*\//g, '').replace(/<!--[\s\S]*?-->/g, '')
      return !stripped.includes('@media (max-width')
    })
  })()],

  // ── 第三十六轮：界面优化 8 项里可静态判定的部分 ──────────────────────
  // 收件箱语义（第 7 项）：系统文件夹 = "所有尚未归入其他笔记本的笔记"
  // （Evernote 默认笔记本 / Bear Notes 同口径）。普通新建的笔记 folder_id
  // 为 NULL，若只查 `folder_id = ?` 则收件箱永远是空的。
  ['P141 收件箱含未归入笔记本的笔记', (() => {
    const s = read('internal/services/noteService.go')
    if (s === null) return false
    return s.includes('SELECT is_system FROM folders WHERE id = ?') &&
      s.includes('(folder_id = ? OR folder_id IS NULL)')
  })()],
  // 第 7 项那个"点文件夹/标签第二栏说笔记为空"的真因：筛选与收窄**叠加**。
  // 界面上没有任何地方显示"你还筛着归档"，用户只看到空列表。换上下文必须归零。
  ['P142 换文件夹/标签时智能筛选归零', (() => {
    const s = read('web/src/views/NoteListView.vue')
    if (s === null) return false
    // 必须**先剥注释**再判：这个函数的注释里正引用着"归档 ∩ 标签"的例子。
    // 也不用"找函数尾 `\n}`"的切法 —— `setScope(next: {...})` 的签名自带花括号，
    // 切出来的片段会缺尾；固定窗口更稳。
    const stripped = s.replace(/\/\*[\s\S]*?\*\//g, '').replace(/<!--[\s\S]*?-->/g, '')
      .replace(/(^|\s)\/\/[^\n]*/g, '$1')
    const i = stripped.indexOf('function setScope')
    if (i < 0) return false
    return stripped.slice(i, i + 3000).includes('filter.value = ListFilter.ALL')
  })()],
  // 第 6 项：九个管理视图占第三栏时，第二栏继续停在旧列表 ⇒ 屏上两个"当前内容"。
  // 行业口径（Obsidian Graph view / Evernote 回收站）：管理视图是整块内容，
  // 第二栏默认收起；"标签管理 → 查看笔记"用 forceMid 临时展开。
  ['P143 管理视图收起第二栏（forceMid 例外）', (() => {
    const s = read('web/src/components/AppShell.vue')
    if (s === null) return false
    const stripped = s.replace(/\/\*[\s\S]*?\*\//g, '').replace(/<!--[\s\S]*?-->/g, '')
    return stripped.includes("'shell-view': viewOpen") &&
      stripped.includes('forceMid') &&
      stripped.includes('.shell-view .shell-mid')
  })()],
  // 第 2 项：下拉框的"内框线"来自 Windows/Blink 对**未 appearance:none** 的原生
  // select 沿内缘画 outline（`outline-offset` 对替换元素不生效）。外观必须收归
  // 全局 `.field-select` 一处，否则又会像这轮之前那样"三份实现里只有一份做了"。
  // `TransferView` 是唯一例外：它用独立 `.tr-chevron` 元素画箭头，因此不能挂
  // `.field-select`（会画出第二个箭头），但其 `.tr-select` 自带 appearance:none。
  ['P144 下拉框统一走 .field-select', (() => {
    const tok = read('web/src/styles/tokens.css') || ''
    if (!/\.field-select\s*\{[\s\S]{0,800}?appearance:\s*none/.test(tok)) return false
    const files = [
      'web/src/components/SettingsDialog.vue',
      'web/src/components/PropertyPanel.vue',
      'web/src/views/TasksView.vue',
    ]
    return files.every((f) => {
      const s = read(f)
      if (s === null) return false
      // 剥注释：PropertyPanel 的函数注释里写着"原生 `<select>` 无法表达层级"，
      // 裸匹配会把那句注释当成一个没挂 class 的标签（判据剥注释已复发 4 次）。
      const stripped = s.replace(/\/\*[\s\S]*?\*\//g, '').replace(/<!--[\s\S]*?-->/g, '')
      const tags = stripped.match(/<select\b[\s\S]*?>/g) || []
      return tags.length > 0 && tags.every((t) => t.includes('field-select'))
    })
  })()],
  // 第 4 项：第三栏标题栏右侧那排 `.flag` 原本 hover 无任何反馈（透明的按钮，
  // 用户不知道能点）。要求 hover 走令牌而不是写死色值，浅深两族自动适配。
  ['P145 标题栏 .flag 有 hover 态', (() => {
    const s = read('web/src/views/NoteEditorView.vue')
    if (s === null) return false
    const i = s.indexOf('.flag:hover')
    if (i < 0) return false
    const body = s.slice(i, s.indexOf('}', i))
    return body.includes('var(--c-hover)') && body.includes('var(--c-text)')
  })()],

  // ── 第三十七轮 ────────────────────────────────────────────────────────
  //
  // P146 守的是 index.html 里那份**首屏内联关键色**（消除冷加载 CLS 0.328）。
  // 它是 tokens.css 的镜像而不是第二真源：六个主题的六项底色必须逐个相等，
  // 任一处手工改动漂移即 FAIL。归一化 `#fff` → `#ffffff`，否则合法等价写法
  // 会假红（与判据里 #ffffff 被序列化成 #fff 是同一类坑）。
  ['P146 首屏内联关键色与 tokens.css 一致', (() => {
    const tok = read('web/src/styles/tokens.css')
    const html = read('web/index.html')
    if (tok === null || html === null) return false
    const KEYS = ['--c-bg', '--c-surface', '--c-surface-2', '--c-text', '--c-muted', '--c-border']
    const norm = (v) => {
      const s = String(v).trim().toLowerCase()
      const m = /^#([0-9a-f]{3})$/.exec(s)
      return m ? '#' + m[1].split('').map((c) => c + c).join('') : s
    }
    const pick = (src, start, key) => {
      const i = src.indexOf(key + ':', start)
      if (i < 0) return null
      const j = src.indexOf(';', i)
      if (j < 0) return null
      return norm(src.slice(i + key.length + 1, j))
    }
    const heads = [
      ':root {',
      ":root[data-theme='graphite']",
      ":root[data-theme='sand']",
      ":root[data-theme='graphite-dark']",
      ":root[data-theme='midnight']",
      ":root[data-theme='espresso']",
    ]
    return heads.every((h) => {
      const ti = tok.indexOf(h)
      const hi = html.indexOf(h)
      if (ti < 0 || hi < 0) return false
      return KEYS.every((k) => {
        const a = pick(tok, ti, k)
        const b = pick(html, hi, k)
        return a !== null && a === b
      })
    })
  })()],

  // P147 每日笔记是**列表上下文**（侧栏「今日笔记」不再是纯动作）：
  // 后端要认 `daily=1`，前端要把它拼进查询、并有 setDaily 出口。
  ['P147 每日笔记有列表上下文（daily=1）', (() => {
    const svc = read('internal/services/noteService.go')
    const h = read('internal/handlers/noteHandler.go')
    const lv = read('web/src/views/NoteListView.vue')
    const app = read('web/src/components/AppShell.vue')
    if (svc === null || h === null || lv === null || app === null) return false
    if (!/Daily\s+bool/.test(svc)) return false
    if (!svc.includes('FROM daily_notes')) return false
    if (!h.includes('daily') || !h.includes('== "1"')) return false
    if (!lv.includes('const dailyMode = ref(false)')) return false
    if (!lv.includes("p.set('daily', '1')")) return false
    if (!lv.includes('function setDaily(')) return false
    return app.includes('setDaily(true)')
  })()],

  // P148 移动弹窗：①候选集在打开前现拉（左栏新建的子文件夹必须立刻可选）；
  // ②不再是每行一个原生单选圆点（剥注释后判，文件头注释里写着这个标签）。
  ['P148 移动弹窗无单选圆点且候选集现拉', (() => {
    const pd = read('web/src/components/PickerDialog.vue')
    const lv = read('web/src/views/NoteListView.vue')
    if (pd === null || lv === null) return false
    const stripped = pd
      .replace(/\/\*[\s\S]*?\*\//g, '')
      .replace(/<!--[\s\S]*?-->/g, '')
      // 还要剥 `//` 行注释：文件头那段"原实现每行前面是一枚原生 type=radio"
      // 正是 `//` 注释（注释里写到被禁的东西，也是"判据剥注释"第 5 次复发）。
      .replace(/^\s*\/\/.*$/gm, '')
    if (/type="radio"/.test(stripped)) return false
    if (!stripped.includes('role="listbox"')) return false
    // 每次打开清空选中：跨次保留会让"合并至…"默认落在上一次的目标上。
    if (!/watch\(\s*\(\)\s*=>\s*props\.open[\s\S]{0,400}?picked\.value = null/.test(stripped)) return false
    return /async function openBatchPicker/.test(lv) && /await refreshBatchTargets\(\)/.test(lv)
  })()],

  // P149 导入导出（第二栏恒收起的单栏视图）内容居左，与其它视图的视觉起点一致。
  ['P149 导入导出单栏居左', (() => {
    const s = read('web/src/views/TransferView.vue')
    if (s === null) return false
    const i = s.indexOf('.tr {')
    if (i < 0) return false
    const body = s.slice(i, s.indexOf('}', i))
    return body.includes('align-items: stretch') && !body.includes('align-items: center')
  })()],
  // ═══ 第三十八轮：今日笔记定位 + 新建默认归属 + 每日列表按日期排 ═══════════
  ['P150 无文件夹上下文的新建笔记落收件箱', (() => {
    const v = read('web/src/views/NoteListView.vue')
    if (v === null) return false
    // 唯一的落点解析函数：先当前文件夹，否则收件箱 id（state/inbox.ts）。
    if (!/async function createFolderTarget/.test(v)) return false
    if (!v.includes('return inboxFolderId()')) return false
    // 两个创建入口都必须走它（普通新建 + 从模板新建）。
    if (!/createNoteInScope[\s\S]{0,1200}?await createFolderTarget\(\)/.test(v)) return false
    if (!/createFromTemplate[\s\S]{0,900}?await createFolderTarget\(\)/.test(v)) return false
    return true
  })()],
  ['P151 收件箱视图排除每日笔记', (() => {
    const s = read('internal/services/noteService.go')
    if (s === null) return false
    // 系统文件夹分支里，放宽之后必须紧跟一条 NOT EXISTS（daily_notes）。
    const i = s.indexOf('(folder_id = ? OR folder_id IS NULL)')
    if (i < 0) return false
    const body = s.slice(i, i + 700)
    return body.includes('NOT EXISTS (SELECT 1 FROM daily_notes dn WHERE dn.note_id = notes.id)')
  })()],
  ['P152 每日笔记列表强制按日期排序', (() => {
    const cur = read('internal/services/cursor.go')
    const ns = read('internal/services/noteService.go')
    if (cur === null || ns === null) return false
    if (!/SortDaily ListSort = "daily"/.test(cur)) return false
    if (!/case SortDaily:/.test(cur)) return false
    // 服务端在 daily=1 时改写 p.Sort（游标规格与 ORDER BY 同源）。
    if (!/if p\.Daily \{\s*p\.Sort = SortDaily\s*\}/.test(ns)) return false
    if (!/sortColumn[\s\S]{0,400}?return "dn\.date"/.test(ns)) return false
    // JOIN 与多取一列。
    if (!ns.includes('JOIN daily_notes dn ON dn.note_id = notes.id')) return false
    if (!ns.includes('dn.date AS daily_date')) return false
    return true
  })()],
  ['P153 每日列表卡片显示映射日期', (() => {
    const card = read('web/src/components/NoteCard.vue')
    const list = read('web/src/views/NoteListView.vue')
    const types = read('shared/types.ts')
    if (card === null || list === null || types === null) return false
    if (!/dailyDate\?: string/.test(card)) return false
    if (!/showDailyDate/.test(card)) return false
    // 【第四十一轮 · 判据换锚】渲染行的别名由 `n.` 变成 `row.note.`
    if (!list.includes(':daily-date="dailyMode ? row.note.dailyDate')) return false
    return /dailyDate\?: string/.test(types)
  })()],
  ['P154 移动目标含「回到收件箱」（NULL 的可见名字）', (() => {
    const v = read('web/src/views/NoteListView.vue')
    if (v === null) return false
    return v.includes("text: '不归入文件夹（回到收件箱）'")
  })()],
]

// ══ 第四十轮：手动排序改为**视图级**（顺序是视图的属性，不是笔记的属性）═════
//
// 口径变迁与判据同批反转（上一轮 P155–P164 断言的是"全局一条序 + 拖拽"，
// 全部作废、不保留 —— 留着就是断言一个已被删除的实现）：
//   · 第三十九轮：`notes.position` 全局一条序，任何列表都能拖；
//   · 第四十轮用户裁定：**按容器 / 视图排序，不同视图之间互不干扰**；
//     交互只保留菜单「上移一位 / 下移一位」，整套拖拽移除。
//
// 判据一律**剥注释**（P148 的教训：文件头注释里写着被期望的写法，剥不干净
// 就是假绿；Vue 模板的 HTML 注释比代码还长，同样要剥）。
const S39 = (s) =>
  s === null
    ? null
    : s
        .replace(/\/\*[\s\S]*?\*\//g, '')
        .replace(/<!--[\s\S]*?-->/g, '')
        .replace(/^\s*\/\/.*$/gm, '')
const V39 = (rel) => S39(read(rel))
/** SQL 文件的注释是 `--` 行注释，同样要剥（迁移里的大段注释会念出被禁的写法）。 */
const V39sql = (rel) => {
  const s = read(rel)
  return s === null ? null : s.replace(/^\s*--.*$/gm, '')
}

checks.push(
  ['P155 排序选项：manual 首位、无方向、提示语与真实交互一致', (() => {
    const v = V39(LIST)
    if (v === null) return false
    // ① 类型白名单与选项表第一项
    if (!/type SortKey = 'updated' \| 'created' \| 'title' \| 'manual'/.test(v)) return false
    if (!/const SORT_OPTIONS: SortOption\[\] = \[\s*\{\s*key: 'manual',\s*text: '手动排序/.test(v)) return false
    // ② 提示语必须点明**怎么调**，且与现在的交互逐字对应：拖拽已移除，
    //    文案里若还写"拖动卡片"就是在给用户指路一个不存在的控件
    if (v.includes('拖动卡片')) return false
    if (!v.includes('手动排序（上移 / 下移调整）')) return false
    // ③ manual 没有方向：order 归一 asc（tick 判断只此一个答案）
    if (!v.includes("sortOrder.value = o.order ?? 'asc'")) return false
    // ④ query 不传 order（传了服务端也强制忽略，但 URL 不该留一个可猜的维度）
    if (!v.includes("sortKey.value !== 'manual' && sortOrder.value !== 'desc'")) return false
    // ⑤ URL 入站（刷新 / 分享后仍停在手动排序）
    return /s === 'updated' \|\| s === 'created' \|\| s === 'title' \|\| s === 'manual'/.test(v)
  })()],

  ['P156 拖拽已整条移除（反向判据：不许回潮）', (() => {
    const c = V39('web/src/components/NoteCard.vue')
    const v = V39(LIST)
    if (c === null || v === null) return false
    // 卡片侧：三个 prop / 两个落点线类 / 把手 / 拖拽中态全都要消失
    for (const gone of [
      'dragHandle',
      'dropSide',
      'dragging?: boolean',
      'card-drop-top',
      'card-drop-bottom',
      'card-dragging',
      'card-grip',
      'drag-start',
      'GripVertical',
    ]) {
      if (c.includes(gone)) return false
    }
    // 列表侧：状态机 / ghost / 全局禁用选区的类 / 指针监听全都要消失。
    // 注意 `elementFromPoint` **不在**清单里：M3.9 的滑动手势（cardUidAt）本来
    // 就靠它做命中测试，那是与拖拽无关的另一套逻辑，禁掉就是误伤。
    for (const gone of [
      'dragUid',
      'dropSide',
      'dragPos',
      'dragTitle',
      'card-drag-ghost',
      'gnote-list-dragging',
      'onCardDragStart',
      'onDragMove',
      'detachDrag',
    ]) {
      if (v.includes(gone)) return false
    }
    return true
  })()],

  ['P157 菜单入口的唯一判据（手动排序 + 非每日笔记）', (() => {
    const v = V39(LIST)
    if (v === null) return false
    // 一条 computed，一处消费（menuItems）；卡片不再需要任何排序 prop
    if (!/const manualSortable = computed\(\(\) => sortKey\.value === 'manual' && !dailyMode\.value\)/.test(v)) {
      return false
    }
    if (!/\.\.\.\(manualSortable\.value[\s\S]{0,300}?move-up/.test(v)) return false
    // 段界处给提示而不是静默（点了没反应会被当成功能坏了）
    return v.includes("notify(current?.isPinned ? '置顶段内已在最前' : '已经是当前段的最前一项')")
  })()],

  ['P158 邻居只在同一置顶段内取（段界给提示）', (() => {
    const v = V39(LIST)
    if (v === null) return false
    // 段界由 pinnedCount / sectionBounds 算，置顶段是数组前缀（ORDER BY 首键）
    if (!/function pinnedCount\(\)/.test(v)) return false
    if (!/function sectionBounds\(/.test(v)) return false
    if (!v.includes('items.value[i].isPinned ? { lo: 0, hi: pc }')) return false
    // stepPlan：目标下标越出本段即为 null（调用方据此给提示）
    if (!v.includes('function stepPlan(uid: string, dir: -1 | 1): MovePlan | null')) return false
    if (!v.includes('if (t < lo || t >= hi) return null')) return false
    // 段界处只给一个邻居（插到本段最前 / 最后）
    return v.includes('prev: t > lo ? arr[t - 1].uid : null') && v.includes('next: t + 1 < hi ? arr[t + 1].uid : null')
  })()],

  ['P159 reorder 契约：邻居 uid + 视图身份参数', (() => {
    const r = read('internal/routes/router.go')
    const h = V39('internal/handlers/noteHandler.go')
    const s = V39('internal/services/viewOrder.go')
    const v = V39(LIST)
    if (r === null || h === null || s === null || v === null) return false
    if (!r.includes('notes.PUT("/:uid/reorder", noteH.Reorder)')) return false
    // 服务端入参两个可选 uid；客户端 body 用同样的键名
    if (!/PrevUID \*string .json:"prevUid"/.test(s)) return false
    if (!/NextUID \*string .json:"nextUid"/.test(s)) return false
    if (!h.includes('services.ReorderNoteInView')) return false
    // **视图身份必须随请求走**：不带收窄参数时服务端推出 view_key=all，
    // 在文件夹里点"上移"就改到全部笔记的顺序上去了 —— 视图隔离的命门。
    if (!/function buildQuery\(\): URLSearchParams/.test(v)) return false
    if (!v.includes('api.put(`/api/notes/${uid}/reorder?${q.toString()}`, body)')) return false
    // 只带视图身份：limit / sort / order 与位置无关，不发（发了就是噪音）
    if (!v.includes("q.delete('limit')") || !v.includes("q.delete('sort')")) return false
    // 邻居缺省时不传键（只 prev = 插到末尾；只 next = 插到最前）
    if (!v.includes('if (plan.prev) body.prevUid = plan.prev')) return false
    return v.includes('if (plan.next) body.nextUid = plan.next')
  })()],

  ['P160 视图级存储：view_note_order 建表 + 废弃 notes.position', (() => {
    const m = V39sql('internal/db/migrations/006_view_note_order.sql')
    const s = V39('internal/services/noteService.go')
    const t = V39('internal/db/migrate_test.go')
    if (m === null || s === null || t === null) return false
    // ① 顺序按视图分片存：主键 (view_key, note_id)
    if (!/CREATE TABLE IF NOT EXISTS view_note_order/.test(m)) return false
    if (!m.includes('PRIMARY KEY (view_key, note_id)')) return false
    // ② 笔记彻底删除时顺序行自动消失（比"记得清理"更不易漏）
    if (!m.includes('ON DELETE CASCADE')) return false
    // ③ 顺序不再是笔记的属性：列必须删掉，否则会诱导后来的实现继续用它
    if (!/ALTER TABLE notes DROP COLUMN position/.test(m)) return false
    // ④ 列表侧：manual 分支 LEFT JOIN 顺序表，排序列用同一表达式
    if (!s.includes('LEFT JOIN view_note_order vno ON vno.note_id = notes.id AND vno.view_key = ?')) return false
    if (!s.includes('return manualPosExpr')) return false
    if (!s.includes('args = append([]interface{}{p.ViewKey}, args...)')) return false
    // ⑤ 迁移测试的清单里两者都要在（漏登记就是"建了但没人验"）
    return t.includes('"view_note_order"') && t.includes('"idx_vno_key_pos"')
  })()],

  ['P161 视图键由收窄条件推导，与 WHERE 同源', (() => {
    const s = V39('internal/services/viewOrder.go')
    const n = V39('internal/services/noteService.go')
    const h = V39('internal/handlers/noteHandler.go')
    if (s === null || n === null || h === null) return false
    if (!/func DeriveViewKey\(p ListParams\) string/.test(s)) return false
    // 每个收窄维度都必须反映进 view_key，否则两个不同可见集合会共用一份顺序
    for (const needle of ['"tag:"', '"tagp:"', '"folder:"', '"f:"']) {
      if (!s.includes(needle)) return false
    }
    // 每日笔记视图不支持手动排序（顺序即日期）
    if (!s.includes('当前视图不支持手动排序')) return false
    // 邻居校验复用**同一套** WHERE：抽成 buildWhere，两处只有一处真相
    if (!/func \(p ListParams\) buildWhere\(/.test(n)) return false
    if (!s.includes('p.buildWhere(ctx, d)')) return false
    // 推导发生在参数解析里（客户端不传 view_key，服务端说了算）
    return h.includes('p.ViewKey = services.DeriveViewKey(p)')
  })()],

  ['P162 position 字段：语义是视图内位置', (() => {
    const t = V39('shared/types.ts')
    const s = V39('internal/services/noteService.go')
    if (t === null || s === null) return false
    if (!/position\?: number/.test(t)) return false
    // 只在 manual 模式 SELECT / 下发（omitempty，保四份模板字段集不变）
    if (!/Position int64 .json:"position,omitempty"/.test(s)) return false
    if (!/else if p\.Sort == SortManual/.test(s)) return false
    if (!s.includes('&it.Position')) return false
    // 注释里必须写明"视图内"与 view_key，否则下一个读代码的人会以为是全局序。
    // 这一条**故意读未剥注释的原文**：断言的对象就是注释本身（其余判据必须剥，
    // 否则注释能替代码"作证"）。
    const raw = read('shared/types.ts')
    return raw !== null && raw.includes('视图内') && raw.includes('view_key')
  })()],

  ['P163 乐观移动 + 失败回滚', (() => {
    const v = V39(LIST)
    if (v === null) return false
    // 成功：本地 splice 重排，不 reload（reload 会清滚动位置与多选态）
    if (!v.includes('const [moved] = arr.splice(i, 1)')) return false
    if (!v.includes('const at = plan.index > i ? plan.index - 1 : plan.index')) return false
    if (!v.includes('arr.splice(at, 0, moved)')) return false
    // 失败：明确告知 + 回滚到服务端真值
    if (!v.includes("notify(errText(e, '调整顺序失败'))")) return false
    return /catch \(e\) \{[\s\S]{0,300}?reload\(\)/.test(v)
  })()],

  ['P164 重排只动该视图；跨视图邻居被拒', (() => {
    const s = V39('internal/services/viewOrder.go')
    if (s === null) return false
    // ① 间隔耗尽只重排**本视图**（视图级模型的核心收益：成本随视图大小而非库大小）
    if (!/func renumberView\(ctx context\.Context, conn \*sql\.Conn, viewKey string\) error/.test(s)) {
      return false
    }
    if (!s.includes('WHERE vno.view_key = ?')) return false
    // ② 邻居必须属于当前视图（拿别处的 uid 当邻居 = 插到一个用户看不见的位置）
    if (!s.includes('邻居笔记不存在或不在当前列表中')) return false
    if (!s.includes('笔记不存在或不在当前列表中')) return false
    // ③ 位置只写顺序表：不 UPDATE notes（不动 updated_at / version）
    if (!s.includes('INSERT INTO view_note_order(view_key, note_id, position) VALUES(?, ?, ?)')) return false
    return s.includes('ON CONFLICT(view_key, note_id) DO UPDATE SET position = excluded.position')
  })()],
)

// ── 第四十一轮：导入（落点 / 标题 / 标签）+ 创建入口 + 排序按视图记忆 ────
//
// 这一组全部是"用户实测报上来的"体验问题，每一条都钉住**行为口径**而不是
// 某个实现细节，避免下一轮重构成另一种写法时判据假红。
checks.push(
  // 聚合视图不给创建入口。旧口径是"收藏 / 归档两档不给"，用户指出
  // "全部笔记第二栏不该有创建按钮" —— 判定改成"有没有容器上下文"。
  ['P165 创建入口只属于容器：全部笔记（无收窄）不给新建 / 从模板', (() => {
    const v = V39(LIST)
    if (v === null) return false
    if (!/const noCreateEntry = computed\(/.test(v)) return false
    // 两枚按钮都由 noCreateEntry 判显隐
    const hits = v.match(/v-if="!noCreateEntry"/g) || []
    if (hits.length !== 2) return false
    // 旧的 isSmartFilter 判显隐必须消失（否则"全部笔记"仍有按钮）
    if (/v-if="!isSmartFilter"/.test(v)) return false
    // 判定要素：无文件夹收窄 / 无标签收窄 / 全部筛选 / 无日期区间
    return v.includes('scope.value.folderId === null') &&
      v.includes('scope.value.tagId === null') &&
      v.includes('dateRangeLabel.value === \'\'')
  })()],

  // 排序键**按视图分别记忆**（行业：Notion 的 Sort 属于 view settings；
  // Apple Notes 每个文件夹可单独覆盖全局排序）。此前的排序键是内存单份，
  // 在「工作」选手动、切「全部」再切回会丢。
  ['P166 排序键按视图记忆（写入 localStorage，视图变了才重读）', (() => {
    const v = V39(LIST)
    if (v === null) return false
    if (!v.includes('gnote.sort.byView')) return false
    if (!v.includes('function applySortIfViewChanged')) return false
    if (!v.includes('lastSortView')) return false
    // 必须在 reload 的第一件事里调用，且早于 buildQuery —— 否则首帧用的是
    // 上一个视图的排序键（写存储失败时表现为"点了没反应"）。
    if (!/function reload\(\): void \{\s*applySortIfViewChanged\(\)/.test(v)) return false
    // 视图键必须与后端 view_key 同构（folder: / tag: / tagp: / all）
    return v.includes("'tagp:'") || v.includes('`tagp:')
  })()],

  // 列表页的「导入到此…」：落点语义是**容器**，标签视图不给
  // （导入的笔记没有标签，落进去就"消失"，与收藏/归档不给创建入口同理）。
  ['P167 「导入到此…」只在容器上下文出现，且显式带落点与开关', (() => {
    const v = V39(LIST)
    if (v === null) return false
    if (!v.includes('importHereFolderId !== null')) return false
    if (!/const importHereFolderId = computed/.test(v)) return false
    // 参数必须显式写死默认口径：不猜正文标签
    return v.includes("inlineTags: 'off'") && v.includes('folderId: String(folderId)')
  })()],

  // 导入页：文件选择要给"清单"而不是计数（浏览器不给绝对路径是安全限制，
  // 但相对路径 + 体积 + 可移除是能给且更有用的信息）。
  ['P168 导入页：文件清单 + 选文件夹 + 落点选择器 + 行内标签默认关', (() => {
    const tv = V39('web/src/views/TransferView.vue')
    if (tv === null) return false
    if (!tv.includes('tr-filelist')) return false
    if (!tv.includes('webkitdirectory')) return false
    // 默认值：不提取正文 #tag（用户实测 34 个垃圾标签）
    if (!/const inlineTags = ref\(false\)/.test(tv)) return false
    // 落点：默认收件箱（空串 = 包内无归属时落顶层），可显式选文件夹
    if (!/const targetFolder = ref\(''\)/.test(tv)) return false
    return tv.includes("qs.set('folderId'")
  })()],

  // 服务端：包内归属优先、显式落点兜底（保证导出→导回等价往返）
  ['P169 导入落点：包内归属优先，散装才用用户选定位置', (() => {
    const s = V39('internal/services/importService.go')
    if (s === null) return false
    if (!s.includes('TargetFolderID *int64')) return false
    if (!s.includes('InlineTags bool')) return false
    // 兜底必须发生在 ensureFolderPath 之后（先认包内的目录结构）
    return /if fid == nil && target != nil \{\s*fid = target/.test(s)
  })()],

  // 每日笔记的回顾结构：按月分组（可折叠）+ 往年今天。
  ['P170 每日笔记：按月分组 + 往年今天（卡片仍为 list-body 直接子节点）', (() => {
    const v = V39(LIST)
    if (v === null) return false
    if (!v.includes('const listRows = computed<DailyListRow[]>')) return false
    if (!/v-for="row in listRows"/.test(v)) return false
    // 反向：卡片不许再直接 v-for 整个 items（那会绕过分组）
    if (/v-for="n in items"/.test(v)) return false
    if (!v.includes('onThisDayRows')) return false
    if (!v.includes('daily-otd')) return false
    // 打平而非包 wrapper：`.list-body > .card` 这类直接子节点规则不能被破坏
    return !/class="daily-group"/.test(v)
  })()],

  ['P171 往年今天端点：MM-DD 窄查询 + 只认未删除', (() => {
    if (!has('internal/routes/router.go', 'daily.GET("/on-this-day"')) return false
    const s = V39('internal/services/dailyNoteService.go')
    if (s === null) return false
    if (!s.includes('func ListDailyNotesOnMonthDay')) return false
    if (!s.includes('substr(dn.date, 6, 5) = ?')) return false
    if (!s.includes('monthDayRe.MatchString(md)')) return false
    return s.includes('n.deleted_at IS NULL')
  })()],

  // ── 第四十二轮：默认最简 + 附加操作全部显式勾选 ──────────────────────
  //
  // 用户口径："最简单的导入就是把笔记正文原封不动地搬进来。然后其它附加的
  // 额外操作（识别图片、下载外链、建标签）都应该提供选项。"
  // 三条缺省值就是这条口径的落点，任何一条被改回去都必须在这里红。
  ['P172 服务端缺省 = 最简（不转语法 / 不联网 / 不猜标签）', (() => {
    const s = V39('internal/services/importService.go')
    if (s === null) return false
    const cut = (from, to) => {
      const i = s.indexOf(from)
      const j = i < 0 ? -1 : s.indexOf(to, i + from.length)
      return i >= 0 && j > i ? s.slice(i, j) : ''
    }
    const cl = cut('func ParseCleanup', 'func ParseInlineTags')
    const ap = cut('func ParseAssetPolicy', 'func ParseCleanup')
    const it = cut('func ParseInlineTags', 'func ParseTargetFolderID')
    if (!cl || !ap || !it) return false
    if (!/case "", "off":\s*return false, nil/.test(cl)) return false
    if (!/case "", "local":\s*return "local", nil/.test(ap)) return false
    if (!/case "", "off":\s*return false, nil/.test(it)) return false
    // 反向：缺省绝不能还是"转换开 / 下载外链"
    if (/case "", "on":\s*return true, nil/.test(cl)) return false
    return !/case "", "import":\s*return "import", nil/.test(ap)
  })()],

  // 正文一个字都不能少：勾选行内标签识别也只建标签，不动正文。
  ['P173 行内标签只建标签、不改正文（旧的删正文实现必须消失）', (() => {
    const c = V39('internal/services/importConvert.go')
    const s = V39('internal/services/importService.go')
    if (c === null || s === null) return false
    if (!c.includes('func collectInlineTags(content string) []string')) return false
    if (c.includes('func extractInlineTags(')) return false
    if (!/n\.tags = append\(n\.tags, collectInlineTags\(body\)\.\.\.\)/.test(s)) return false
    // 反向：识别不能被 cleanup 的提前 return 连带跳过（否则勾了个寂寞）
    return !/if !p\.Cleanup \{\s*wikiUsed \+= countWikiSyntax\(body\)\s*continue/.test(s)
  })()],

  // 不是 YAML 就不当 frontmatter —— 否则"--- 引言 ---"开头的正文会被整段吞掉。
  ['P174 Frontmatter 严格判定：不是 YAML 就不剥（不吞正文）', (() => {
    const c = V39('internal/services/importConvert.go')
    if (c === null) return false
    if (!c.includes('func looksLikeYAML(block string) bool')) return false
    return /if !looksLikeYAML\(block\) \{\s*return nil, content/.test(c)
  })()],

  ['P175 导入页选项为勾选式、缺省最简，且报告回显本次生效的选项', (() => {
    const tv = V39('web/src/views/TransferView.vue')
    if (tv === null) return false
    if (!/const assetPolicy = ref<AssetPolicy>\('local'\)/.test(tv)) return false
    if (!/const cleanup = ref\(false\)/.test(tv)) return false
    if (!/const inlineTags = ref\(false\)/.test(tv)) return false
    if (!tv.includes('v-model="assetPolicy"')) return false
    if (!/type="radio"/.test(tv)) return false
    if (!/v-model="inlineTags" type="checkbox"/.test(tv)) return false
    if (!/v-model="cleanup" type="checkbox"/.test(tv)) return false
    // 反向：三项不许再做成下拉（"开启/关闭"藏进菜单是"看不懂"的一半原因）
    if (/<option value="import">/.test(tv)) return false
    if (/<option :value="true">开启/.test(tv)) return false
    // 异步任务：报告必须回显服务端快照，而不是读页面上的 ref
    return tv.includes('job.options') && tv.includes('assetPolicyLabel')
  })()],

  ['P176 assetPolicy=keep 连包内 attachments 都不落盘（选了必须算数）', (() => {
    const s = V39('internal/services/importService.go')
    if (s === null) return false
    if (!/if p\.AssetPolicy == "keep" \{\s*assetStats\.KeptOriginal \+= len\(src\.attachments\)/.test(s)) {
      return false
    }
    return /if p\.AssetPolicy == "keep" \{\s*break\s*\}/.test(s)
  })()],
)

let fail = 0
for (const [name, ok] of checks) {
  console.log(`${ok ? 'PASS' : 'FAIL'}  ${name}`)
  if (!ok) fail++
}
console.log(`\nP 组：${checks.length - fail}/${checks.length} 通过`)
process.exit(fail === 0 ? 0 : 1)
