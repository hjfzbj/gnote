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
/**
 * 剥掉 CSS 块注释与 HTML 注释后再返回源码。
 *
 * 【第五十轮】反向断言（"旧写法必须消失"）**一律先剥注释**：判据要钉的是代码，
 * 而注释恰好是记录"为什么禁掉它"的地方 —— 不剥就会打到自己写的说明
 * （本轮 P60 就是这么红的：note 里写了"上一版写成 `@media (max-width: 1080px)`"）。
 * P138 / P140 / P142 早就是这个口径，P60 当时漏了，本轮补齐。
 */
function stripComments(rel) {
  const s = read(rel)
  if (s === null) return null
  return s.replace(/\/\*[\s\S]*?\*\//g, '').replace(/<!--[\s\S]*?-->/g, '')
}
/** 期望"代码里"不存在 needle（先剥注释，反向断言专用）。 */
function hasntCode(rel, needle) {
  const s = stripComments(rel)
  return s !== null && !s.includes(needle)
}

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
                                 .every((f) => hasntCode(f, '@media (max-width'))],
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
  /*
   * 4.9：设置页分类。原为 9 个（含「数据」），【第六十一轮】删掉「数据」剩 8 个：
   * 那一栏只有两句说明 + 一个「打开导入 / 导出」跳转按钮，与侧边栏的一级入口
   * 「导入导出」指向同一个 `/transfer`，**一个偏好项都没有**。设置应当是偏好
   * 清单，不是功能入口索引（VS Code / Obsidian / Notion / Bear 均无此栏）。
   */
  ['P123 设置页八分类（数据栏已删）', (() => {
    const s = read('web/src/components/SettingsDialog.vue') || ''
    const i = s.indexOf('const CATEGORIES')
    if (i < 0) return false
    // 注意从 `= [` 起切：类型标注 `{ id: string; label: string }[]` 里也有 `]`，
    // 直接用 indexOf(']') 会在类型处截断，数出 0 个分类（假 FAIL）。
    const eq = s.indexOf('= [', i)
    if (eq < 0) return false
    const body = s.slice(eq, s.indexOf(']', eq))
    return (body.match(/\{ id: '/g) || []).length === 8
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
  /*
   * 【第五十二轮 · 反转】4.3.4 沉浸：底栏**常驻**，不再定时 / 滚动自动隐藏。
   *
   * 旧判据钉的是 `mtb-hidden` 类与 `IDLE_MS` 常量（"闲置 3s 隐藏"的实现）。
   * 用户实测后明确反对："手指滚动阅读时，停下来的时候底下一排按钮会自动褪去
   * 隐藏"。文档类站点（微信读书 / Notion / Bear）的底栏是常驻的，隐藏只由用户
   * **主动**进沉浸阅读触发。故判据同批反转：那两个符号必须消失，取而代之的是
   * 编辑器页的显式沉浸开关（`immersive` / `editor-immersive` / `沉浸阅读`）。
   */
  ['P128 沉浸=显式开关（底栏常驻，无定时/滚动隐藏）',
    hasntCode('web/src/components/MobileTabBar.vue', 'mtb-hidden') &&
    hasntCode('web/src/components/MobileTabBar.vue', 'IDLE_MS') &&
    hasntCode('web/src/components/MobileTabBar.vue', "addEventListener('scroll'") &&
    has('web/src/views/NoteEditorView.vue', 'editor-immersive') &&
    has('web/src/views/NoteEditorView.vue', 'function toggleImmersive') &&
    has('web/src/views/NoteEditorView.vue', "label: '沉浸阅读'")],
  // 4.3.6：阈值常量化，且拖拽类 touch-action: none。
  ['P129 手势阈值常量化',        (() => {
    const s = read('web/src/composables/useGestures.ts') || ''
    return ['SWIPE_PX = 60', 'LONG_PRESS_MS = 500', 'EDGE_PX = 24', 'PULL_PX = 60', 'DOUBLE_TAP_MS = 300']
      .every((x) => s.includes(x))
  })()],
  // 4.3.6：手势不是唯一路径 → 编辑器要有"更多"抽屉（右抽屉的菜单等价入口）。
  //
  // 【第五十三轮】"更多"从抽屉改成**第二行图标条**之后，右抽屉（大纲/出链/反链/
  // 导图）的等价入口变成了第二行末尾那枚 `ListTree` 图标，预览态则是底栏里的
  // 同一枚。判据跟着改钉这两个入口 + `aria-controls` 的关联关系。
  ['P130 手势有菜单等价入口',    has(ED, 'gnote:right-drawer') &&
                                 has(ED, 'aria-label="大纲 / 出链 / 反向链接 / 思维导图"') &&
                                 has(ED, 'aria-controls="ed-more-strip"')],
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
  // 【第五十四轮】加"铺满宽度"一半：第三栏九个视图里只有它自己加过 max-width。
  ['P149 导入导出单栏居左且铺满', (() => {
    const s = read('web/src/views/TransferView.vue')
    if (s === null) return false
    const i = s.indexOf('.tr {')
    if (i < 0) return false
    const body = s.slice(i, s.indexOf('}', i))
    if (!body.includes('align-items: stretch')) return false
    if (body.includes('align-items: center')) return false
    // 子项块：width: 100% 必须有，max-width 上限必须没有（留 920 即与其它视图不一致）。
    const j = s.indexOf('.tr > * {')
    if (j < 0) return false
    const child = s.slice(j, s.indexOf('}', j))
    if (!/width:\s*100%/.test(child)) return false
    if (/max-width/.test(child)) return false
    return true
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
/**
 * 【第四十五轮】Go 源码专用：**先剥行注释，再剥块注释**。
 *
 * 顺序不能反。`internal/routes/router.go` 的行注释里有一句
 * "CSRF 防护面向所有非 GET/HEAD 的 `/api/` 前缀请求"，那行以 `//` 开头、
 * 中间带着一个 `/` + `*` 相邻的组合 —— 先剥块注释的话，这个组合会被当成
 * 块注释起点，一路吞到后文真正的块注释结尾，把中间几十行代码整段删掉。
 * P191 首跑就是这么假红的（`api.GET("/export", …)` 明明在文件里，剥完却没了）。
 */
const V45go = (rel) => {
  const s = read(rel)
  return s === null ? null : s.replace(/^\s*\/\/.*$/gm, '').replace(/\/\*[\s\S]*?\*\//g, '')
}/** SQL 文件的注释是 `--` 行注释，同样要剥（迁移里的大段注释会念出被禁的写法）。 */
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

  // ── 第四十三轮：来源软件 / 正文改写边界 / 导出粒度 ────────────────────
  ['P177 导入来源白名单封闭且有真实归一化（不是空壳选项）', (() => {
    const s = V39('internal/services/importService.go')
    if (s === null) return false
    if (!s.includes('func ParseImportSource')) return false
    for (const v of ['obsidian', 'joplin', 'notion']) {
      if (!s.includes(`case "${v}":`)) return false
    }
    // 归一化必须真的做两件事：joplin 前缀映射 + URL 解码
    if (!s.includes('func normalizeAssetPath')) return false
    if (!s.includes('"resources/" + strings.TrimPrefix(u, ":/")')) return false
    return s.includes('url.PathUnescape')
  })()],

  ['P178 普通超链接不算资源（只有嵌入/资源扩展名才搬）', (() => {
    const s = V39('internal/services/importService.go')
    if (s === null) return false
    if (!s.includes('func isEmbedPrefix')) return false
    if (!s.includes('func hasAssetExt')) return false
    // 非嵌入分支必须把外链挡在门外
    if (!/if !u\.embedded \{[\s\S]{0,400}?continue/.test(s)) return false
    // 策略性跳过不是失败（不许再往 failed 里塞 "assetPolicy=local"）
    return !s.includes('assetPolicy=" + p.AssetPolicy + "，外链保持不动')
  })()],

  ['P179 frontmatter 可 keep；strip 时原文进 frontmatterRaw（零信息丢失）', (() => {
    const s = V39('internal/services/importService.go')
    if (s === null) return false
    if (!s.includes('func ParseKeepFrontmatter')) return false
    if (!s.includes('case "keep":')) return false
    const raws = (s.match(/n\.meta\["frontmatterRaw"\] = fm\.RawBlock/g) || []).length
    // 两个解析入口（zip / 散装）都要留档
    return raws >= 2 && s.includes('if !keepFM {')
  })()],

  ['P180 任务副本不得用 append([]T(nil), …)（会把空数组变成 null → 前端整页崩）', (() => {
    const s = V39('internal/services/importService.go')
    if (s === null) return false
    if (!s.includes('func GetImportJob')) return false
    // 反向断言：这一写法在源为空时返回 nil，JSON 编码成 null，
    // 前端 `assets.failed.length` 抛 TypeError 直接白屏（实测过）。
    if (/append\(\[\]ImportAssetFailure\(nil\)/.test(s)) return false
    if (/append\(\[\]string\(nil\)/.test(s)) return false
    return s.includes('append([]ImportAssetFailure{}, j.Assets.Failed...)')
  })()],

  ['P181 导出范围与列表视图同构（inbox/archived/favorite/daily/folders/ids）', (() => {
    const s = V39('internal/services/exportService.go')
    if (s === null) return false
    if (!s.includes('func ParseExportIDs')) return false
    if (!s.includes('func ParseExportFolderIDs')) return false
    if (!s.includes('func ResolveExportFolders')) return false
    // inbox 口径必须与列表页同源：系统文件夹 + 未归入 + 排除每日笔记
    if (!s.includes('notes.folder_id IN (SELECT id FROM folders WHERE is_system = 1)')) return false
    if (!s.includes('NOT EXISTS (SELECT 1 FROM daily_notes dn WHERE dn.note_id = notes.id)')) {
      return false
    }
    // favorite 不含归档（与 4.10 的筛选口径一致）
    if (!/is_archived = 0 AND is_favorite = 1/.test(s)) return false
    // 多文件夹必须合并去重（父与子同选不能导两遍）
    return s.includes('set := map[int64]bool{}') && s.includes('for _, id := range folderIDs {')
  })()],

  ['P182 导入页有来源卡；导出范围覆盖 6 档 + 多选；列表页有导出入口', (() => {
    const tv = read('web/src/views/TransferView.vue')
    if (tv === null) return false
    // 来源卡四项，且标注"只做预设、不是另一套解析器"
    for (const k of ["value: 'plain'", "value: 'obsidian'", "value: 'joplin'", "value: 'notion'"]) {
      if (!tv.includes(k)) return false
    }
    if (!tv.includes('function applySource')) return false
    if (!tv.includes('const keepFrontmatter = ref(false)')) return false
    // 导出六档
    for (const v of ['inbox', 'archived', 'favorite', 'daily', 'folders', 'ids']) {
      if (!tv.includes(`value="${v}"`)) return false
    }
    // 失败清单必须走 computed 兜底（null 不该能让页面崩）。
    // **反向断言必须先剥注释**：上面那段说明里就引用了旧写法
    // `job.assets.failed.length`，裸判会打到自己（与 P138/P140 同一口径）。
    if (!tv.includes('const assetFailures = computed')) return false
    const stripped = tv
      .replace(/\/\*[\s\S]*?\*\//g, '')
      .replace(/<!--[\s\S]*?-->/g, '')
      .replace(/(^|\s)\/\/[^\n]*/g, '$1')
    if (/job\.assets\.failed\.length/.test(stripped)) return false
    // 列表页：容器里能导出，且多选态下改成"导出所选"
    const list = read('web/src/views/NoteListView.vue')
    if (list === null) return false
    if (!list.includes('function exportViewNow')) return false
    if (!list.includes('`导出所选（${selectedCount} 篇）`')) return false
    // 收件箱要用 scope=inbox，不能用 folder（口径不同：后者严格相等）
    return list.includes("qs.set('scope', 'inbox')")
  })()],
)

// ── 第四十四轮：级联菜单 / 沉浸全场景 / 月分组折叠 / 日历联动 ──────────────
//
// 用户口径原文："这个一级菜单应该向右侧展开为子菜单就行，而不是 hover 后最右边
// 的右箭头变成向下的箭头。注意，请把所有涉及到这个...按钮的多级菜单都改掉，
// 要符合行业标准。"
//
// 旧实现两个毛病叠在一起：① `.list-menu-parent-open svg { transform: rotate(90deg) }`
// 把「›」转成「⌄」，与"子菜单浮在右侧"直接矛盾；② 子菜单绝对定位覆盖了下面两个
// 同级项，而鼠标移到同级项时 `barSub` 不清空 → 子菜单一直悬在它们头上。两者合起来
// 才让用户读成"它们是展示方式的子项"。所以这里既要断言"箭头不转"，也要断言
// "移到同级项会收起" —— 只修一条仍然会被读成下拉。
checks.push(
  ['P183 ⋯ 菜单：子菜单向右级联、父项箭头不转向、移到同级项即收起', (() => {
    const v = V39(LIST)
    if (v === null) return false
    // 定位基准 = 父项容器；子菜单贴父项右缘（不是"在下方展开"）
    if (!/\.list-menu-group \{\s*position: relative;/.test(v)) return false
    if (!/\.list-submenu \{\s*position: absolute;\s*left: 100%;/.test(v)) return false
    // 反向：不许再出现"展开态旋转父项箭头"的规则（这是"下拉式"的唯一来源）
    if (/\.list-menu-parent-open[^{]*\{[^}]*rotate/.test(v)) return false
    if (/\.list-menu-parent svg[^{]*\{[^}]*rotate/.test(v)) return false
    // 正向：展开态用底色 + 字重表达，且确实写了
    if (!v.includes('.list-menu-parent-open {')) return false
    if (!v.includes('.list-menu-parent-open .mi-text')) return false
    // 移到同级项必须收起子菜单（两处都要挂：只挂一个，另一个仍然像子项）
    const m = v.match(/@mouseenter="barSub = null"/g) || []
    return m.length >= 2
  })()],

  // 收件箱是**位置**、标签是**维度**：打标签不改变位置（Apple Notes 的 Inbox、
  // Evernote 的默认笔记本同此）。但入口上只有"收件箱"三个字时，用户无从知道，
  // 所以必须有一句 hint 把这个口径说出来。
  ['P184 收件箱是位置不是分类：加标签不移位，且入口有 hint 说明', (() => {
    const v = V39(SIDE)
    if (v === null) return false
    if (!v.includes("hint: '收件箱：还没归入任何文件夹的笔记（打标签不改变位置）'")) return false
    // 服务端口径：收件箱 = 系统夹 OR folder_id IS NULL 且排除每日笔记（P141/P151 已钉）
    const s = V39('internal/services/noteService.go')
    return s === null ? false : s.includes('folder_id IS NULL')
  })()],

  // 统一叫法：「每日笔记」。第一栏叫"今日笔记"、第二栏叫"每日笔记"，同一个东西
  // 两个名字，用户会以为是两种列表（用户原话："每日笔记作为统一叫法"）。
  ['P185 命名统一：第一栏也叫「每日笔记」，用户可见文案无「今日笔记」', (() => {
    const S = V39(SIDE)
    const L = V39(LIST)
    const C = V39('web/src/views/CalendarView.vue')
    const G = V39('web/src/components/SettingsDialog.vue')
    if (S === null || L === null || C === null || G === null) return false
    if (!S.includes("text: '每日笔记',")) return false
    // 反向：剥掉注释后，任何一处可见字符串里都不许再有「今日笔记」
    // （注释里保留历史说明是允许的，S39 已剥 `//` 与 `/* */` / `<!-- -->`）
    for (const src of [S, L, C, G]) if (src.includes('今日笔记')) return false
    return true
  })()],

  // 折叠某个月：**保留卡片 DOM，只打 hidden**。
  //
  // 旧实现 `if (collapsed) continue` = 折叠时销毁该月全部卡片、展开时重建。三年的
  // 日记（1000+ 篇）连续点几个月标题，每次都要新建/销毁上千个组件实例，还会让
  // 图片重新解码。改成数组稳定 + `display:none` 后，Vue 只做一次 class patch。
  //
  // 断言要**成对**：只断言"有 hidden 字段"不够 —— 必须同时确认旧的 `continue`
  // 剔行已经不在了，否则两套逻辑并存（数组仍在变长变短）等于没修。
  ['P186 月分组折叠：保留 DOM 只打 hidden（不再销毁重建）', (() => {
    const v = V39(LIST)
    if (v === null) return false
    // ① 类型带上 hidden
    if (!/kind: 'note'; key: string; note: NoteListItem; hidden: boolean/.test(v)) return false
    // ② 折叠只写 hidden，不再 continue
    if (!v.includes('hidden: collapsed')) return false
    if (/if \(collapsed\)\s*continue/.test(v)) return false
    // ③ 模板把 hidden 落到 class 上，且该 class 是 display:none
    if (!v.includes("'list-card-hidden': row.hidden")) return false
    if (!/\.list-card-hidden \{\s*display: none;/.test(v)) return false
    // ④ 折叠状态只参与 hidden 的计算，不参与行的取舍（顺序与长度都稳定）
    return v.includes('const collapsed = collapsedMonths.value.includes(g.key)')
  })()],

  // 沉浸模式原来被 `editorOpen` 门控：没打开笔记时按了没反应、离开笔记又自动退出。
  // 用户口径："沉浸模式不只在打开一篇笔记的情况下可用，全部场景下均可用"。
  // 折叠态把它藏起来（`.side-collapse-focus { display: none }`）更是直接导致
  // "必须先展开第一栏才能点"。
  ['P187 沉浸模式脱离 editorOpen（全场景可用）+ 折叠态按钮仍在', (() => {
    const sh = V39(SHELL)
    const sd = V39(SIDE)
    if (sh === null || sd === null) return false
    // ① class 与位移都不许再被 editorOpen 门控
    if (!sh.includes("'shell-zen': zenMode,")) return false
    if (sh.includes("'shell-zen': zenMode && editorOpen")) return false
    if (sh.includes('if (zenMode.value && editorOpen.value)')) return false
    // ② 不许再有"先打开一篇笔记"的拦截提示
    if (sh.includes('先打开一篇笔记')) return false
    // ③ 折叠态必须**保留**沉浸按钮（旧的 display:none 是"先展开"的直接成因），
    //    且**不许**给它单独上底色（第四十六轮口径：图标条里两枚按钮同形），
    //    细节与反向断言的完整版见 P193。
    if (!sd.includes('class="side-collapse side-collapse-focus"')) return false
    const idxFocus = sd.indexOf('.side-collapsed .side-collapse-focus {')
    if (idxFocus >= 0) {
      const body = sd.slice(idxFocus, sd.indexOf('}', idxFocus))
      if (/display:\s*none/.test(body)) return false
      if (/background(-color)?\s*:/.test(body)) return false
    }
    // ④ 图标语义：折叠=PanelLeft*，沉浸=Maximize2/Minimize2（不再是双箭头）
    return sd.includes('PanelLeftOpen') && sd.includes('PanelLeftClose') &&
      sd.includes('Maximize2') && sd.includes('Minimize2') &&
      !sd.includes('ChevronsLeft')
  })()],

  // 日历联动三连 bug 的根因都是**上下文不同源**：
  //   ① 点某天 → 第三栏是每日笔记，第二栏却停在"全部笔记"；
  //   ② 回到侧栏点「每日笔记」不刷新（setDaily 同态直接 return）；
  //   ③ 回日历看不到刚建的那篇（KeepAlive 复用实例，dailyMap 是 onMounted 的快照）。
  ['P188 日历点日 → 第二栏切到每日笔记；同入口重复点刷新；回来重拉', (() => {
    const cal = V39('web/src/views/CalendarView.vue')
    const sh = V39(SHELL)
    const list = V39(LIST)
    if (cal === null || sh === null || list === null) return false
    // ① 点日先广播"切到每日笔记列表"，再 push 路由（顺序反了列表会被路由副作用覆盖）
    if (!cal.includes("new CustomEvent('gnote:daily-list')")) return false
    if (cal.indexOf("new CustomEvent('gnote:daily-list')") > cal.indexOf('router.push')) return false
    if (!sh.includes("addEventListener('gnote:daily-list'")) return false
    if (!sh.includes('listRef.value?.setDaily(true)')) return false
    // ② 同态也必须刷新（"同一个入口点两次 = 再取一次"）
    if (!/if \(dailyMode\.value === on\) \{\s*if \(on\) \{/.test(list)) return false
    if (!list.includes('void loadOnThisDay()')) return false
    // ③ onActivated 重拉，且用 activatedOnce 跳过首次（否则首次挂载请求两次）
    return cal.includes('onActivated') && cal.includes('activatedOnce')
  })()],
  // 【第四十四轮】首屏内联脚本必须**能解析**。
  //
  // 实跑抓到的真事故：`var IDS = [...]` 与 `var LIGHT = [...]` 被并到了同一行、
  // 中间的换行丢了 —— 整段脚本 SyntaxError，于是它存在的唯一理由（首帧之前把
  // `data-theme` 定好、避免深色用户白闪一下）**静默失效**。页面照常渲染、主题照常
  // 被启动后的异步对齐改回来，只有"闪白"回来了，控制台之外没有任何提示。
  //
  // 静态判据挡不住这种错：P4 / P91 / P146 都只查"某个字符串在不在"，`var IDS`
  // 和 `var LIGHT` 都还在，只是它们之间少了换行。所以这里真的**编译一次**
  // （`new Function` 只编译不执行）—— 这是唯一能挡住"发出去的 HTML 里有语法错误"
  // 的办法。
  ['P189 首屏内联脚本可解析（一行并两行这类静默失效必须被挡住）', (() => {
    const html = read(IDX)
    if (html === null) return false
    const m = html.match(/<script nonce="__CSP_NONCE__">([\s\S]*?)<\/script>/)
    if (!m || !m[1].trim()) return false
    try {
      new Function(m[1])
      return true
    } catch {
      return false
    }
  })()],

  // 【第四十五轮】导出下载不能再把 http 链接交给浏览器。
  //
  // 用户实测：点导出 → 另存为里是 `export.txt` → 提示"无法从网站上提取文件" →
  // 同时弹出迅雷下了一个 zip。根因是迅雷的"高级集成"在系统网络层拦截
  // `GET /api/export`，直接回 204 空响应（statusText 写着自己的名字），
  // 它自己去下那个包。旧写法 `<a href="/api/export?…" download>` 正好把一个
  // 可嗅探的链接交了出去。
  //
  // 修法有两层，判据必须**分别指向两层**（只修一层回滚另一层仍会全绿）：
  //   ① 前端：`downloadFile`（fetch → Blob → `a.download="blob:…"`），且走
  //      `/api/exports/download`（复数）；旧的 `<a href="/api/export` 必须消失；
  //   ② 后端：该路由**不声明自己是下载**（私有 MIME、不发 Content-Disposition），
  //      因为实测拦截看的是响应特征（同路径返回 404 JSON 时不拦、返回 ZIP 时拦）。
  ['P190 导出下载走 fetch→Blob，且不再把 http 链接交给系统下载器', (() => {
    const cl = V39('web/src/api/client.ts')
    const tr = V39('web/src/views/TransferView.vue')
    const list = V39(LIST)
    if (cl === null || tr === null || list === null) return false
    // ① client 提供 downloadFile：fetch → blob → createObjectURL → a.download
    if (!cl.includes('export async function downloadFile')) return false
    if (!cl.includes('URL.createObjectURL(blob)')) return false
    if (!cl.includes('a.download = name')) return false
    if (!cl.includes("credentials: 'same-origin'")) return false
    // ② 两个调用点都走它，且都用复数路径
    if (!tr.includes('await downloadFile(')) return false
    if (!list.includes('await downloadFile(')) return false
    if (!tr.includes('/api/exports/download?')) return false
    if (!list.includes('/api/exports/download?')) return false
    // ③ 旧写法彻底消失（含"空 download 属性"这个让浏览器按 URL 取名的坑）
    for (const s of [tr, list]) {
      if (s.includes('`/api/export?')) return false
      if (s.includes("a.href = `/api/export")) return false
    }
    // ④ 被拦截时要给得出人话（204 + statusText 是唯一线索）
    return cl.includes('res.status === 204') && cl.includes('res.statusText')
  })()],

  // 后端两条路由、两套头：`/api/export` 是 6.5 的契约（脚本 / 第三方），
  // `/api/exports/download` 是浏览器通道。两者指向同一个 handler —— 不许出现
  // 第二套实现（两份实现必然漂移，导出的内容就不再是同一个包）。
  //
  // 【踩坑】这条首跑假红：`api.GET("/export", …)` 明明在，剥完注释却消失了。
  // 原因是 `S39` 先剥块注释，而 `router.go` 的行注释里写着
  // "CSRF 防护面向所有非 GET/HEAD 的 **/api/\***" —— 那个 `/*` 被当成块注释
  // 起点，一路吞到后文真正的 `*/`，中间几十行代码全没了。
  // 故这里用 `V45go`：**先剥行注释，再剥块注释**（顺序不能反）。
  ['P191 后端导出双路由：契约路由发标准头，浏览器通道不伪装成下载', (() => {
    const rt = V45go('internal/routes/router.go')
    const hd = V45go('internal/handlers/exportHandler.go')
    if (rt === null || hd === null) return false
    if (!rt.includes('api.GET("/export", exportH.Export)')) return false
    if (!rt.includes('api.GET("/exports/download", exportH.Export)')) return false
    // 同一个 handler：不许出现 ExportV2 / ExportBrowser 这类第二套
    if (/func \(h \*ExportHandler\) Export[A-Z]/.test(hd)) return false
    // 浏览器通道不声明下载
    if (!hd.includes('c.FullPath() == "/api/exports/download"')) return false
    if (!hd.includes('application/vnd.gnote.export')) return false
    // 契约路由仍要发两种写法的 Content-Disposition（RFC 6266 标准做法）
    return hd.includes('util.ContentDisposition("attachment", name)')
  })()],

  // 【第四十五轮】标签条删掉常驻的「关闭其它」按钮（右键菜单已有，且更完整）。
  //
  // 三条理由都写进了 TabBar 的注释：行业里没有这个形态（Chrome / VS Code /
  // Obsidian 都在右键菜单）、它在 `overflow-x:auto` 里标签越多越点不到、
  // 紧邻当前标签的 × 误触代价不对称。**反向断言**：按钮与它的 CSS 都不许回来。
  ['P192 标签条不再有常驻「关闭其它」；右键菜单仍保留该项', (() => {
    const tb = V39('web/src/components/TabBar.vue')
    if (tb === null) return false
    if (tb.includes('class="tb-others"')) return false
    if (tb.includes('.tb-others')) return false
    // 但右键菜单项**必须**还在（删按钮不等于删功能）
    if (!tb.includes("{ key: 'others', text: '关闭其它' }")) return false
    if (!tb.includes('closeOthers(uid)')) return false
    return true
  })()],

  // 【第四十六轮】折叠态图标条里的两枚按钮**外观一致**：不许给沉浸按钮单独上底。
  //
  // 第四十四轮给过 `.side-collapsed .side-collapse-focus { background: var(--c-surface) }`，
  // 理由是"没有文字时靠有没有底区分主次"。实测效果相反：侧栏底是 `--c-surface-2`，
  // 白底在上面是一块更亮的方块，读起来像"这个按钮被选中了"，用户原话"有个白色背景
  // 和其它的不协调"。区分改由图标形状 + title 承担。
  //
  // **反向断言**：规则可以不存在；若存在，既不许 `display: none`（第四十四轮已废），
  // 也不许声明 `background`。别把它加回来。
  ['P193 折叠态沉浸按钮与折叠按钮同形：不得单独设底色、不得隐藏', (() => {
    const sd = V39(SIDE)
    if (sd === null) return false
    // ① 按钮本身必须还在模板里（折叠态不能少它）
    if (!sd.includes('class="side-collapse side-collapse-focus"')) return false
    // ② 若存在折叠态专用规则，只能是"不隐藏、不上底"的空/几何规则
    const idx = sd.indexOf('.side-collapsed .side-collapse-focus {')
    if (idx >= 0) {
      const body = sd.slice(idx, sd.indexOf('}', idx))
      if (/display:\s*none/.test(body)) return false
      if (/background(-color)?\s*:/.test(body)) return false
    }
    // ③ 两枚按钮共用同一套几何与颜色（`.side-collapse` 的底色必须是 transparent）
    const base = sd.slice(sd.indexOf('\n.side-collapse {'))
    if (base === '') return false
    const baseBody = base.slice(0, base.indexOf('}'))
    return /background:\s*transparent/.test(baseBody)
  })()],

  // 【第五十轮 · 形态第六次】沉浸把手 = **短竖线 → 圆形玻璃抓手**。
  //
  // 用户口径（逐字）："这个样式不好看，取消狭长形的右半圆角，长方形右半圆角风格
  // 舍弃，改为其它风格，看看行业中还有没有其它样式。之前历史对话中改过一款还行，
  // 就是因为悬停图标太细被我否了。"
  //
  // 这两句话把"线 → 页签"这条走了四轮的路封死了：5×64 → 20×56 → 26×64 → 24×72，
  // 每一版都更大更亮，用户每一版都不满意 —— 问题不在尺寸，在**形状**。贴边的竖长条
  // 无论多宽都读作"边框 / 导轨"；而只把线加粗两像素（另一种尝试）又没有形体。
  //
  // 因此本版**换形状语汇**：
  //   ① 常态 = 6×48 的 `--c-muted` 55% 短竖线（比上一版短、粗、少一段），圆角 3px；
  //   ② hover = **收成 40×40 的圆**（`border-radius: 50%`）并 `translateX(6px)`
  //      向正文侧让开 —— 圆是贴边临时入口的行业通行解（Notion 侧栏开合、Obsidian
  //      左缘 ribbon、YouTube 全屏退出、各家 PDF 阅读器页码浮钮），**没有一个是竖长条**；
  //      竖长条属于可拖拽分隔条（splitter），语义是拖，而这里是点；
  //   ③ 圆形里三枚 3px 抓手点（本体 + 上下各一枚 `box-shadow` 同轴画），
  //      表达"这里可以拉"、不含方向（箭头已删，方向符号在贴边按钮上是双重编码）；
  //   ④ 强调色辉光做进**投影**（向下 8px、26%），不做硬环 —— 硬环读作"彩色描边按钮"，
  //      投影才读作"这块面被主题色照亮"。
  //
  // 反向判据（重要）：`::before` 扫光、`::after` 右缘光缝、`@keyframes rail-sheen`
  // 必须**不存在**。它们是跟着"高窄页签"的形状走的，圆盘既没有长条也没有直边，
  // 留下就是纯装饰。判据必须反向钉住，否则下一轮很容易顺手加回来。
  // 【第五十三轮 · 第九版】**整条重写**，因为把手从"玻璃作品"退回成了"贴边控件"。
  //
  // 用户原话："那个沉浸模式下左侧悬停和 hover 样式，现在越改越离谱，当前样式全部
  // 重来，重搞，看看还有没有其它方案，要求符合侧边栏标准，符合行业标准，hover 是
  // 可以是退出沉浸模式的图标，确保语义正确。"
  //
  // 八版病历的共同病根：把一枚"界面结构开关"当成视觉作品在做（渐变 → 玻璃 →
  // 锥形弧光 → 呼吸辉光 → 内底反光，一路加法）。行业里这个位置什么都没有：
  // VS Code 是一条 4px 的 sash，Obsidian / Notion 是 hover 才浮出的小方钮，
  // JetBrains 的 `StripeButton` 是"常态一条浅条、hover 长出带图标的浅底方块"。
  //
  // 所以第九版守的是**减法**，判据也必须是反向的：
  //   ① 图标 = `PanelLeftOpen`（"显示左侧栏"，与 VS Code / Obsidian / JetBrains
  //      同一个动作同一个图标）。`ChevronLeft` 只说方向、`Ellipsis` 是"更多"、
  //      `X` 是"关闭当前对象"，三者都不准确。
  //   ② 常态 = 一条 6×48 的贴边竖条（`--c-muted` 30%），hover = 34×48 的页签，
  //      右缘圆角 10。**不许圆角 50%**（圆 = FAB 语汇，第 52 轮已被否）。
  //   ③ 反向钉死：`backdrop-filter`（玻璃）、`conic-gradient` / `@property
  //      --rail-spin`（弧光）、`::before` / `::after`（辉光）、`gnote-rail-*`
  //      keyframes、`rail-sheen`、`shell-rail-pill` / `shell-rail-grip` 类名 ——
  //      全部不许回来。少一条判断，下一轮就会"顺手加回来"。
  ['P194 沉浸把手=贴边页签（PanelLeftOpen 图标；无玻璃/无弧光/无辉光）', (() => {
    const sh = V39(SHELL)
    if (sh === null) return false

    // ① 图标语义：PanelLeftOpen，且左右 chevron / 三点都退出历史
    if (!/<span class="shell-rail-tab"[^>]*>\s*<PanelLeftOpen/.test(sh)) return false
    if (/<span class="shell-rail-tab"[^>]*>[\s\S]{0,200}?Chevron(Left|Right)/.test(sh)) return false
    if (/<span class="shell-rail-tab"[^>]*>[\s\S]{0,200}?Ellipsis/.test(sh)) return false
    // 类名反向：pill / grip 都是被否掉的旧形态
    if (sh.includes('shell-rail-pill')) return false
    if (sh.includes('shell-rail-grip')) return false

    // ② 命中区必须装得下 hover 终态（34 宽）
    const railIdx = sh.indexOf('\n.shell-rail {')
    if (railIdx < 0) return false
    const rail = sh.slice(railIdx, sh.indexOf('\n}', railIdx))
    const hit = Number((rail.match(/width:\s*(\d+)px/) ?? [])[1] ?? 0)
    if (!(hit >= 44)) return false
    if (!/position:\s*absolute/.test(rail)) return false
    if (!/left:\s*0/.test(rail)) return false

    // ③ 常态：贴边竖条（窄、哑色、右缘小圆角），没有任何装饰层
    const ti = sh.indexOf('\n.shell-rail-tab {')
    if (ti < 0) return false
    const tab = sh.slice(ti, sh.indexOf('\n}', ti))
    if (!/width:\s*6px/.test(tab)) return false
    if (!/height:\s*48px/.test(tab)) return false
    if (!/border-radius:\s*0 3px 3px 0/.test(tab)) return false
    if (!/background:\s*color-mix\(in srgb, var\(--c-muted\) 30%/.test(tab)) return false
    if (!/transition:/.test(tab)) return false
    // 反向：本体上不许有模糊 / 渐变
    if (/backdrop-filter/.test(tab)) return false
    if (/gradient/.test(tab)) return false

    // ④ hover：34×48 页签 + 右缘圆角 10 + surface 底 + 发丝环 + 浅影
    const hIdx = sh.indexOf('.shell-rail:hover .shell-rail-tab,')
    if (hIdx < 0) return false
    const hover = sh.slice(hIdx, sh.indexOf('\n}', hIdx))
    if (!/width:\s*34px/.test(hover)) return false
    if (!/border-radius:\s*0 10px 10px 0/.test(hover)) return false
    if (!/background:\s*var\(--c-surface\)/.test(hover)) return false
    if (!/inset 0 0 0 1px var\(--c-border\)/.test(hover)) return false
    if (!/rgb\(0 0 0 \/ \d+%\)/.test(hover)) return false
    // 反向：正圆是 FAB 语汇（第 52 轮被否），弧光/辉光一律不许
    if (/border-radius:\s*50%/.test(hover)) return false
    if (/backdrop-filter/.test(hover)) return false

    // ⑤ 图标常态隐形、hover 浮现
    const ii = sh.indexOf('\n.shell-rail-ico {')
    if (ii < 0) return false
    const ico = sh.slice(ii, sh.indexOf('\n}', ii))
    if (!/opacity:\s*0\s*;/.test(ico)) return false
    if (!/transition:/.test(ico)) return false
    const icoOn = sh.indexOf('.shell-rail:hover .shell-rail-ico,')
    if (icoOn < 0) return false
    if (!/opacity:\s*1/.test(sh.slice(icoOn, sh.indexOf('\n}', icoOn)))) return false

    // ⑥ 反向：整个外壳文件里，这四类"作品化"实现一个都不许留
    if (/conic-gradient/.test(sh)) return false
    if (/@property --rail-spin/.test(sh)) return false
    if (/gnote-rail-spin|gnote-rail-breathe|rail-sheen/.test(sh)) return false
    if (/\.shell-rail-(tab|ico)::(before|after)/.test(sh)) return false

    // ⑦ 降级：reduced-motion 下过渡归零
    const rmAt = sh.indexOf('@media (prefers-reduced-motion: reduce) {')
    if (rmAt < 0) return false
    const rm = sh.slice(rmAt)
    if (!/\.shell-rail-tab,\s*\n\s*\.shell-rail-ico\s*\{/.test(rm)) return false
    if (!/transition:\s*none/.test(rm)) return false

    // ⑧ 语义可读：aria-label / title 同时说清"显示侧边栏"与"退出沉浸"
    if (!/aria-label="[^"]*显示侧边栏/.test(sh)) return false
    if (!/title="[^"]*显示侧边栏/.test(sh)) return false
    return /aria-label="[^"]*退出沉浸/.test(sh)
  })()],

  // 【第四十七轮】图标体系：唯一来源 = `@lucide/vue`（渲染成**内联 SVG 组件**）。
  //
  // 用户口径："要求统一使用字体图标，不要用图片……整个前端站点的 UI 设计中不允许
  // 出现图片"。这里"字体图标"取其实质（矢量、随文字颜色、可缩放、不额外请求），
  // 现代前端用内联 SVG 组件实现：字体图标要多下一个字体文件、CSP 要开 `font-src`、
  // 缺字还会渲染成方框 —— 是同一目的的老实现。
  //
  // 判据守四件事：① `web/src` 除 `ui/iconMarkup.ts` 外不许出现 `<svg` 字符串；
  // ② 不许再用 `✕` / `✓` 这类**文本字符**当图标（随字体渲染，线宽圆角不受控，
  // 与 lucide 的 2px 圆头描边不是一套）；③ 唯一出口就是 `iconMarkup.ts`（代码块
  // 复制按钮的产物是 markdown-it 生成的 HTML 字符串，Vue 组件到不了那里）；
  // ④ 图标库真的在依赖里（不是某个组件里藏了一份手抄 path）。
  ['P195 图标唯一来源 lucide：web/src 无 <svg 字符串、无 ✕✓ 字符图标', (() => {
    const ICON_MARKUP = 'web/src/ui/iconMarkup.ts'
    const walk = (rel) =>
      readdirSync(`${ROOT}/${rel}`, { withFileTypes: true }).flatMap((d) =>
        d.isDirectory() ? walk(`${rel}/${d.name}`) : [`${rel}/${d.name}`],
      )
    let files
    try { files = walk('web/src') } catch { return false }
    if (!files.includes(ICON_MARKUP)) return false
    for (const f of files) {
      if (!/\.(vue|ts)$/.test(f)) continue
      const s = S39(read(f))
      if (s === null) return false
      if (f !== ICON_MARKUP && s.includes('<svg')) return false
      if (/[✕✓]/.test(s)) return false
    }
    const im = read(ICON_MARKUP)
    if (im === null) return false
    if (!im.includes('export const COPY_ICON') || !im.includes('export const CHECK_ICON')) {
      return false
    }
    if (!has('web/src/markdown/fence.ts', "from '../ui/iconMarkup'")) return false
    const pkg = read('web/package.json')
    return pkg !== null && pkg.includes('"@lucide/vue"')
  })()],

  // 【第四十八轮】右侧停靠区：**右上角 + 小圆角 + 无容器**。
  //
  // 三轮演进：
  //   · M3 第 4 批：满高、`--c-surface` 底 + `border-left` 的竖条 ⇒"像是信息面板
  //     的侧边"（面板收起后它还在，右缘永远挂着一条边）；
  //   · 第四十七轮：贴右缘的玻璃浮标 + **垂直居中** ⇒"靠右居中不合理，应当右上，
  //     且圆角太大，很丑"；
  //   · 本轮：右上角、6px 圆角、**无容器**。
  //
  // 依据：① 右上角是面板入口的行业位置（面板从右滑出、头部就在右上，入口与目标
  // 同处一个角落）；② 28px 按钮配 18px 半径（= 半宽）就是正圆，在矩形面板语汇里
  // 显卡通；③ 无容器 —— 静止时只多两枚浅灰图标，不多一块面。
  //
  // 附带守住一个隐性缺陷的修复：旧竖条把右缘 36px 的点击整条吞掉，正文最后 36px
  // 选不中 —— 现在容器与按钮组都是 `pointer-events: none`，只有按钮收回事件。
  ['P196 右侧停靠=右上角无容器图标组（无浮标面、非垂直居中、小圆角）', (() => {
    const ed = V39(ED)
    if (ed === null) return false
    const slice = (sel) => {
      const i = ed.indexOf(`\n${sel} {`)
      if (i < 0) return ''
      return ed.slice(i, ed.indexOf('\n}', i))
    }
    const dock = slice('.dock')
    if (dock === '') return false
    // ① 容器不画东西、不吞点击、贴右上 = 右上角
    if (!/background:\s*transparent/.test(dock)) return false
    if (/\bborder-left:\s*[1-9]/.test(dock)) return false
    if (!/pointer-events:\s*none/.test(dock)) return false
    if (!/position:\s*absolute/.test(dock)) return false
    if (!/top:\s*0/.test(dock) || !/right:\s*0/.test(dock)) return false
    // 反向：垂直居中（第四十七轮）已废 —— 那是抽屉把手的语汇
    if (/justify-content:\s*center/.test(dock)) return false
    // 反向：不许再是 flex 流内子项（那样面板一展开按钮组就被推左 320px，
    // 而展开正是 hover 按钮触发的 ⇒ 鼠标落到面板上、入口自己跑了）
    if (/align-self:/.test(dock)) return false
    // ② 右上角落位靠 padding-top，不许是 0（那会贴到工具栏顶）
    if (!/padding:[^;]*\b\d{2}px/.test(dock)) return false
    // ③ 按钮组容器**无形态**：没底、没影、没圆角、没玻璃
    const pill = slice('.dock-pill')
    if (pill === '') return false
    if (!/background:\s*transparent/.test(pill)) return false
    if (/box-shadow:/.test(pill)) return false
    if (/border-radius:/.test(pill)) return false
    if (/backdrop-filter/.test(pill)) return false
    // ④ 按钮自己就是控件：小圆角 + 把事件收回来
    const btn = slice('.dock-btn')
    if (btn === '') return false
    if (!/border-radius:\s*var\(--radius-xs\)/.test(btn)) return false
    if (/border-radius:\s*999px/.test(btn)) return false
    if (!/pointer-events:\s*auto/.test(btn)) return false
    // 反向：容器级 hover 已废（容器没有形体，就谈不上"容器被悬停"）
    return !ed.includes('.dock-pill:hover')
  })()],

  // 【第四十七轮】设置窗体**固定尺寸**：切左侧分类时窗体不许改变高度。
  //
  // 只有 `max-height` 时盒子是 content-sized ⇒ 每个分类按自己的内容撑出不同高度，
  // 窗体每变一次，左侧导航项就跟着上下跳一次 —— 而"切分类"是设置里最高频的操作，
  // 每次都要重新瞄准。行业口径（macOS 系统设置 / VS Code / Linear Preferences）
  // 是固定尺寸多面板容器 + 内容区内部滚动。
  ['P197 设置窗体固定尺寸：切分类不再改变窗体高度', (() => {
    const sd = V39('web/src/components/SettingsDialog.vue')
    if (sd === null) return false
    const i = sd.indexOf('\n.st-box {')
    if (i < 0) return false
    const body = sd.slice(i, sd.indexOf('\n}', i))
    // 必须给**确定的高度**（min(设计宽, 视口 − 边距)），且随视口收口
    if (!/height:\s*min\(/.test(body)) return false
    if (!/100dvh/.test(body)) return false
    // 反向：只有 max-height 的写法已废（缺 height 就还是 content-sized）
    return !/^\s*max-height:/m.test(body)
  })()],

  // 【第四十七轮 · 响应式审查】平板横屏（840–1080px）的「固定侧边栏」必须有**写入入口**。
  //
  // 4.2 / 4.4.4 写明这一档"可固定或折叠，用户选择存 localStorage"，但 `pinned`
  // 此前只有读取（`getItem === '1'`）没有写入 ⇒ 该档实际退化成"只有抽屉"，
  // iPad 横屏 1024 上常驻三栏（Apple Notes / Notion 同档行为）做不到。
  ['P198 平板横屏的固定侧边栏入口可达（此前只有读取没有写入）', (() => {
    const sd = V39(SIDE)
    const sh = V39(SHELL)
    if (sd === null || sh === null) return false
    if (!sd.includes('class="side-collapse side-pin"')) return false
    if (!/\(e: 'pin'\): void/.test(sd)) return false
    if (!sd.includes('@click="emit(\'pin\')"')) return false
    if (!sh.includes('@pin="pinSidebar"')) return false
    // 固定后必须同时收起抽屉，否则遮罩会盖在常驻侧栏上
    if (!/function pinSidebar\(\): void \{[\s\S]{0,160}?pinned\.value = true[\s\S]{0,80}?drawerOpen\.value = false/.test(sh)) {
      return false
    }
    // 断点阶梯：基础隐藏 → ≥840 显示 → ≥1081 再隐藏（全部 min-width 叠加）。
    // 三处按**顺序**定位，不能只取「第一个 @media 840 之后的第一条 pin 规则」：
    // 文件里更早还有别的 840 / 1081 块（折叠按钮那组），从那些位置起算会取到
    // 基础态那条 `display: none`，断言方向整个反过来。
    const i0 = sd.indexOf('.side-head .side-pin {')
    if (i0 < 0 || !/display: none/.test(sd.slice(i0, i0 + 60))) return false
    const m840 = sd.indexOf('@media (min-width: 840px)', i0)
    const i1 = sd.indexOf('.side-head .side-pin {', m840)
    const m1081 = sd.indexOf('@media (min-width: 1081px)', i1)
    const i2 = sd.indexOf('.side-head .side-pin {', m1081)
    if (m840 < 0 || i1 < 0 || m1081 < 0 || i2 < 0) return false
    return /display: inline-flex/.test(sd.slice(i1, i1 + 80)) &&
      /display: none/.test(sd.slice(i2, i2 + 80))
  })()],

  // 【第四十九轮】「导出 PDF」= 打开**独立的打印文档**，不是对应用界面按 Ctrl+P。
  //
  // 用户口径："就是调用的浏览器的打印功能，这我觉得很鸡肋。" 判断要落在**打印的
  // 对象**上，而不是"用不用浏览器打印引擎"—— 浏览器打印引擎是我们能拿到的最好的
  // 排版器（分页、孤行控制、中文字体都在系统里），Obsidian / Joplin 走的也是它。
  // 旧实现的硬伤是三件事，没有一件能靠调样式解决：
  //   ① 打印的是应用：`.np-body` 在屏幕上是 `overflow-y:auto` 的滚动容器，要靠
  //      一堆 `!important` 掰成文档流，漏一处就是"只打出第一页"；
  //   ② 拿不到文档级结构：标题页 / 目录在应用界面里根本不存在，只能事后拼；
  //   ③ 结果取决于此刻在哪个模式：编辑态打印是一块空（预览组件没挂载）。
  //
  // 判据四件事：① 有独立视图 + 独立路由（挂在 shell **之外**）；② 编辑器侧只做
  // 导航，**源码里不再有 `window.print`**；③ 打印前等字体与图片（否则行宽、页数、
  // 分页全是错的）；④ 目录与 Word 侧同源（`buildOutline`），不另写一套标题解析。
  ['P199 导出 PDF = 独立打印文档（/print/:uid），不再是"对应用界面 Ctrl+P"', (() => {
    const pv = V39('web/src/views/PrintView.vue')
    if (pv === null) return false
    // ① 路由：独立路径 + 具名（编辑器要有稳定的跳法，不能靠拼字符串）
    const rt = V39('web/src/router/index.ts')
    if (rt === null) return false
    if (!/path:\s*'\/print\/:uid'/.test(rt)) return false
    if (!/name:\s*'print'/.test(rt)) return false
    // ② 编辑器侧只是导航：旧的 `window.print()` 必须消失（否则两条路径并存，
    //    用户点哪个由菜单顺序决定 —— 见一次报一次）
    const ed = V39(ED)
    if (ed === null) return false
    if (ed.includes('window.print(')) return false
    const ci = ed.indexOf("case 'pdf':")
    if (ci < 0) return false
    const branch = ed.slice(ci, ed.indexOf("case 'docx':", ci))
    if (!/name:\s*'print'/.test(branch)) return false
    // 新标签页打开（导出是"顺便拿一份文件"，不该把用户从正在编辑的笔记里搬走）
    if (!/_blank/.test(branch)) return false
    // ③ 打印前必须等到"纸上画完"：字体 + 图片
    if (!/document\.fonts\.ready/.test(pv)) return false
    if (!/img\.complete/.test(pv)) return false
    if (!pv.includes('window.print()')) return false
    // ④ 目录与 Word 侧同源
    if (!/buildOutline/.test(pv)) return false
    // ⑤ 屏幕态是"打印预览"（灰底 + A4 纸面），打印态去掉工具条与纸面装饰
    if (!/width:\s*210mm/.test(pv)) return false
    if (!/@media print/.test(pv)) return false
    // ⑥ 页边距只由 `@page` 给一次：两处都留会叠加（15mm + 15mm = 30mm）
    if (!/@page\s*\{[\s\S]{0,200}?margin:\s*15mm/.test(read('web/src/styles/print.css') ?? '')) {
      return false
    }
    const printBlock = pv.slice(pv.indexOf('@media print'))
    return /\.pv-page\s*\{[^}]*padding:\s*0/.test(printBlock)
  })()],

  // 【第四十九轮】导出 Word：服务端生成**真 .docx**，且**带大纲**。
  //
  // 用户口径："最好还能导出为 word，导出时同时导出大纲。"
  //
  // "大纲"在 Word 里不是什么附属数据，它是**段落样式**的副产品：
  //   · 标题必须用内置 `Heading 1–6` 样式（`<w:pStyle w:val="Heading1"/>`）；
  //   · 样式表里必须带 `w:outlineLvl`（导航窗格 / 大纲视图认的是这个，不是字号）；
  //   · 目录页是 `TOC` **域**（四段式），Word 打开后可"更新域"重算页码 ——
  //     这也是为什么不能在前端拼一页静态目录。
  //
  // 反向也钉两条：① 不许"改扩展名"（把 HTML 存成 .docx 是行业里最常见的假货）；
  // ② 下载必须走 fetch→Blob（第四十五轮那套：直塞 `<a href>` 会撞下载器拦截，
  //    也拿不到服务端给的中文文件名）。
  ['P200 导出 Word = 服务端真 OOXML，标题映射 Heading 1–6（大纲）+ TOC 域', (() => {
    const rt = V45go('internal/routes/router.go')
    if (rt === null) return false
    if (!/notes\.GET\("\/:uid\/export\/docx"/.test(rt)) return false
    const h = V45go('internal/handlers/exportHandler.go')
    if (h === null) return false
    if (!h.includes('func (h *ExportHandler) NoteDOCX')) return false
    // ① 标准 MIME + 附件头（.docx 必须是 OOXML 的 MIME，否则 Word 会当成压缩包）
    if (!h.includes('application/vnd.openxmlformats-officedocument.wordprocessingml.document')) {
      return false
    }
    if (!/Content-Disposition/.test(h)) return false
    // ② 默认带目录，`?toc=0` 才关（"默认不给等于没做"）
    if (!/IncludeTOC:\s*c\.Query\("toc"\)\s*!=\s*"0"/.test(h)) return false
    // ③ 标题 → 内置 Heading 样式（不是加粗大字）
    const b = V45go('internal/services/docxBuilder.go')
    if (b === null) return false
    if (!/"Heading"\s*\+/.test(b)) return false
    // ④ 样式表：六个 Heading 样式齐全 + outlineLvl（导航窗格/大纲视图的依据）
    const p = V45go('internal/services/docxParts.go')
    if (p === null) return false
    for (let lv = 1; lv <= 6; lv++) {
      if (!p.includes(`w:styleId="Heading${lv}"`)) return false
      if (!p.includes(`<w:name w:val="heading ${lv}"/>`)) return false
    }
    const lvls = p.match(/<w:outlineLvl w:val="\d"\/>/g) ?? []
    if (lvls.length < 6) return false
    // ⑤ TOC 域四段式（少 separate 会显示空白）
    for (const seg of [
      'w:fldCharType="begin"',
      'w:instrText',
      'w:fldCharType="separate"',
      'w:fldCharType="end"',
    ]) {
      if (!b.includes(seg)) return false
    }
    if (!b.includes('TOC \\o "1-3"')) return false
    // ⑥ 前端：菜单项存在 + 走 downloadFile（不把地址直塞给系统下载器）
    const ed = V39(ED)
    if (ed === null) return false
    if (!/key:\s*'docx'/.test(ed)) return false
    const di = ed.indexOf("case 'docx':")
    if (di < 0) return false
    const dbr = ed.slice(di, ed.indexOf("case 'md':", di))
    if (!/downloadFile\(/.test(dbr) || !dbr.includes('/export/docx')) return false
    // ⑦ 反向：不许把 markdown 改个扩展名当 Word 交出去
    return !/\.docx['"`]\s*,\s*'text\/markdown'/.test(ed)
  })()],

  // 【第四十九轮】版本历史两件事：**弹窗要跳出裁剪**、**恢复要带乐观锁**。
  //
  // ① 用户报"桌面端布局不对，右侧被屏幕截掉了"。根因不在宽度：`.vh-mask` 是
  //    `position: fixed; inset: 0`，但祖先 `.shell-main` 上有 `contain: paint` ——
  //    containment 规范里 painter containment 会让该元素成为 fixed 后代的**包含块**
  //    并按 padding box 裁剪。于是"铺满视口"变成"铺满第三栏"，弹窗按它居中，
  //    右半边直接被截。z-index 怎么调都没用，唯一解是 `<Teleport to="body">`。
  //
  // ② 恢复接口 `POST /api/notes/:uid/restore/:vid` 与 PUT 笔记同口径**走乐观锁**，
  //    body 必须带 `{ version }`。此前这里发的是空 body ⇒ 服务端读到 `Version = 0`，
  //    每一次恢复都 409，还被界面翻译成"笔记已在其他设备被修改，请刷新后重试"——
  //    用户按提示刷新再试依然 409。这不是文案问题，是链路从来没通过。
  //
  // ③ 恢复完必须让宿主重新拉正文（`restored` 事件）。只刷对话框的话，编辑器留着
  //    恢复前的正文，下一次保存还会把旧正文连同过期版本号写回去 ⇒ 又一个 409。
  ['P201 版本历史：弹窗 Teleport 出裁剪 + 恢复带乐观锁 + 宿主重新拉正文', (() => {
    const vh = V39('web/src/components/VersionHistoryDialog.vue')
    if (vh === null) return false
    // ① 必须跳出祖先的 contain: paint
    if (!/<Teleport to="body">/.test(vh)) return false
    // ② 恢复必须带版本号：现取当前版本再提交（乐观锁的意义就是"提交时再比一次"）
    const ri = vh.indexOf('/restore/${vid}')
    if (ri < 0) return false
    const call = vh.slice(Math.max(0, ri - 120), ri + 120)
    if (!/version:\s*cur\.version/.test(call)) return false
    if (!/api\.get<\{ version: number \}>/.test(vh)) return false
    // ③ 恢复后要广播给宿主
    if (!/\(e: 'restored'\)/.test(vh)) return false
    if (!/emit\('restored'\)/.test(vh)) return false
    const ed = V39(ED)
    if (ed === null) return false
    if (!/@restored="onVersionsRestored"/.test(ed)) return false
    // 列表页同样要刷（卡片右键也能打开版本历史）
    const lv = V39('web/src/views/NoteListView.vue')
    return lv !== null && /@restored=/.test(lv)
  })()],

  /*
   * ── 【第五十二轮 · 移动端返工】六条 ────────────────────────────────────
   *
   * 用户真机实测的四条："登录页底部就有一排按钮" / "底下一排按钮点了没反应、
   * 列表始终高亮" / "阅读时停下手指底栏自己褪去、页面没有全屏" / "预览态没有
   * 只读提示、编辑态没有已保存提示"。根因是四处结构问题，判据逐条钉住。
   */
  // ① 底栏按路由显隐：登录 / 设置 / 改密 / 打印 / **笔记详情**都不渲染。
  ['P202 底栏按路由显隐（无导航上下文的页面不渲染）', (() => {
    const app = V39('web/src/App.vue')
    if (app === null) return false
    if (!/const showTabBar = computed/.test(app)) return false
    for (const p of ["p === '/login'", "p === '/setup'", "p === '/change-password'", 'p.startsWith']) {
      if (!app.includes(p)) return false
    }
    // `/note/` 必须显式排除：详情页是全屏阅读，底栏与编辑器操作栏叠起来占 156px
    if (!/p\.startsWith\('\/note\/'\)/.test(app)) return false
    // 组件接收 show，自己不再判一遍（两处判定必然漂移）
    if (!/:show="showTabBar"/.test(app)) return false
    const mtb = V39('web/src/components/MobileTabBar.vue')
    if (mtb === null) return false
    if (!/defineProps</.test(mtb) || !/v-if="show"/.test(mtb)) return false
    return true
  })()],
  // ② 底栏断点 600（4.2：Tablet Portrait 起是双栏 + 侧栏抽屉）+ 高度 56 含安全区
  ['P203 底栏断点 600 且高度 = 56 + safe-area（无浏览器工具栏估算）', (() => {
    const mtb = V39('web/src/components/MobileTabBar.vue')
    if (mtb === null) return false
    if (!/@media \(min-width: 600px\)/.test(mtb)) return false
    // 反向：≥840 的老断点不许留着（那会把平板竖屏也当手机）
    if (/@media \(min-width: 840px\)/.test(mtb)) return false
    if (!/height:\s*calc\(56px \+ env\(safe-area-inset-bottom/.test(mtb)) return false
    if (!/box-sizing:\s*border-box/.test(mtb)) return false
    // 反向：写死 +44px（"浏览器工具栏"估算值）会让 Android 白占 44px
    return !/\+\s*44px/.test(mtb)
  })()],
  // ③ App.main 的底栏留白只在底栏真的存在时生效（笔记页 / 登录页归零）
  ['P204 底栏留白按需（has-tabbar），不再无条件 100px', (() => {
    const app = V39('web/src/App.vue')
    if (app === null) return false
    if (!/\.app-main\.has-tabbar/.test(app)) return false
    if (!/padding-bottom:\s*calc\(56px \+ env\(safe-area-inset-bottom/.test(app)) return false
    // 反向：旧的 `calc(100px + env(...))` 不许回来
    return !/100px \+ env/.test(app)
  })()],
  // ④ 笔记页移动端状态行：只读/预览 + 保存态 + 字数（桌面状态栏在 <840 是 none）
  ['P205 移动端状态行：预览·只读 / 编辑中 / 保存态 / 字数', (() => {
    const ed = V39(ED)
    if (ed === null) return false
    if (!/class="ed-meta"/.test(ed)) return false
    if (!/预览 · 只读/.test(ed) || !/编辑中/.test(ed)) return false
    if (!/\{\{ statusText\(\) \}\}/.test(ed)) return false
    // 保存态必须单独一个 live region（整行挂着会把字数变化一起播报）
    if (!/class="edm-save"[\s\S]{0,160}?aria-live="polite"/.test(ed)) return false
    // **类名不许撞 `.ro`**：本文件另有一个 `.ro`（桌面只读 chip，基础态 display:none），
    // 撞上之后这个标签实测宽度 0 —— 正是"没有只读提示"的元凶
    if (/class="edm-tag ro"/.test(ed)) return false
    if (!/class="edm-tag edm-ro"/.test(ed)) return false
    // 只在 < 840 出现（桌面有完整状态栏）
    if (!/@media \(min-width: 840px\) \{\s*\.ed-meta \{\s*display: none/.test(ed)) return false
    return true
  })()],
  // ⑤ 沉浸 = 整体收 chrome，但**分两档**（第五十三轮把"阅读"与"写作"拆开）
  ['P206 沉浸收 chrome 分两档（阅读收底栏 / 专注写作留工具条）', (() => {
    const ed = V39(ED)
    if (ed === null) return false
    if (!/\.editor-immersive \.titlebar/.test(ed)) return false
    if (!/\.editor-immersive \.ed-meta/.test(ed)) return false
    if (!/\.editor-immersive \.statusbar/.test(ed)) return false
    // 阅读沉浸：整条底栏一起收（唯一出口是右上悬浮钮）
    if (!/\.editor-immersive-read \.ed-bottom-wrap/.test(ed)) return false
    // 反向：编辑沉浸不许把底栏也收掉 —— 手机上那等于"能进不能干"
    if (/\.editor-immersive \.ed-bottom/.test(ed)) return false
    // 反向：旧的"只藏工具栏"的 ed-hidden 类不许回来
    if (/ed-hidden/.test(ed)) return false
    // 两个入口：预览底栏「沉浸阅读」+ 第二行「专注写作（隐藏标题栏）」
    if (!/key: 'immerse'/.test(ed)) return false
    if (!/专注写作（隐藏标题栏）/.test(ed)) return false
    // 根节点按"是否预览"分档
    if (!/'editor-immersive-read': immersive && mode === 'preview'/.test(ed)) return false
    return /onImmersiveKey, true/.test(ed)
  })()],

  /*
   * ── 【第五十三轮】手机端三处结构返工 + 桌面沉浸把手第九版 ────────────────
   *
   * 用户五条原话（每条对应下面一条判据）：
   *   ① "顶部标题栏最左边有个侧边栏折叠按钮，这和底下的一排按钮中的菜单按钮功能
   *      是一样的，能否取消这个折叠按钮……有底部菜单驱动即可"；
   *   ② "底部菜单不具备切换，它仅能弹出侧边栏，要隐藏必须点击空白处"；
   *   ③ "侧边栏弹出后覆盖在主页上方，主页变暗，这个功能存在性能问题，请评审……
   *      看看行业标准做法是什么，怎么样性能最好"；
   *   ④ "沉浸模式毫无意义，都要手滑滚动，手一滑动就退出……预览模式下沉浸模式
   *      可以手滑动，然后要退出可以按个退出按钮"；
   *   ⑤ "编辑模式下那个更多…体验不好，弹出的窗体占了大部分屏幕，都把正文遮挡了，
   *      还怎么编辑，不能全弄成图标，然后在底下一栏滑动么"。
   */
  // ① 手机档标题栏去汉堡：底栏「菜单」是同一个动作的第二个入口，重复即占空间
  ['P207 手机档列表标题栏去汉堡（<600 隐藏，≥600 恢复）', (() => {
    const lv = V39('web/src/views/NoteListView.vue')
    if (lv === null) return false
    const i = lv.indexOf('.list-burger {')
    if (i < 0) return false
    const body = lv.slice(i, lv.indexOf('\n}', i))
    // 基础态（手机档）必须 display:none
    if (!/display:\s*none/.test(body)) return false
    // ≥600px 恢复：那时没有底栏，它是**唯一**入口
    if (!/@media \(min-width: 600px\) \{\s*\.list-burger \{\s*display: inline-flex/.test(lv)) {
      return false
    }
    // 反向：不许用 max-width 写（本项目断点只用 min-width）
    return !/@media \(max-width: 59\dpx\)/.test(lv)
  })()],

  // ② 底栏「菜单」= 开关（读写共享状态，不再单向发事件）
  ['P208 底栏菜单是开关（共享 drawer ref，aria-expanded 同步）', (() => {
    const mtb = V39('web/src/components/MobileTabBar.vue')
    if (mtb === null) return false
    if (!/from '\.\.\/state\/drawer'/.test(mtb)) return false
    if (!/toggleDrawer\(\)/.test(mtb)) return false
    // 通用性：按钮要能反映"当前开着"（读屏通道）
    if (!/:aria-expanded="drawerOpen"/.test(mtb)) return false
    if (!/aria-controls="gnote-sidebar"/.test(mtb)) return false
    // 反向：只发 open 事件的旧写法不许回来（连点两次净效果仍为"开着"）
    if (/dispatchEvent\(new Event\('gnote:open-sidebar'\)\)/.test(mtb)) return false
    // 外壳侧：状态必须是共享 ref，且 aside 有 id 供 aria-controls 指向
    const sh = V39(SHELL)
    if (sh === null) return false
    if (!/drawerOpen as shellDrawerOpen/.test(sh)) return false
    return /<aside id="gnote-sidebar"/.test(sh)
  })()],

  // ③ 抽屉遮罩：纯色 + 无模糊 + 吃掉手势（性能最好的那一档）
  ['P209 抽屉遮罩纯色、无 backdrop-filter、touch-action:none', (() => {
    const sh = V39(SHELL)
    if (sh === null) return false
    const i = sh.indexOf('\n.shell-mask {')
    if (i < 0) return false
    const mask = sh.slice(i, sh.indexOf('\n}', i))
    // 纯色 alpha 填充（合成器一次全屏 blend，最便宜）
    if (!/background:\s*rgb\(0 0 0 \/ 3\d%\)/.test(mask)) return false
    // 反向：全屏模糊是移动端抽屉卡顿的头号原因，行业一律不用
    if (/backdrop-filter/.test(mask)) return false
    if (/filter:\s*blur/.test(mask)) return false
    // 手势不穿透：否则手指在遮罩上滑会把底下的列表一起带着滚
    return /touch-action:\s*none/.test(mask)
  })()],

  // ④ 沉浸退出只有"按钮"一条路：正文点击不再退出（触屏上 pointerdown = 滚动第一步）
  ['P210 沉浸退出只走按钮（禁正文 pointerdown 退出）', (() => {
    const ed = V39(ED)
    if (ed === null) return false
    // 悬浮退出钮：常驻、可读文字、与入口图标成对
    if (!/class="ed-exit"/.test(ed)) return false
    if (!/ed-exit-txt[^>]*>退出</.test(ed)) return false
    if (!/Minimize2/.test(ed)) return false
    // 反向：`onWakeChrome` 与 `@pointerdown="onWakeChrome"` 都不许回来
    if (/onWakeChrome/.test(ed)) return false
    if (/@pointerdown="onWakeChrome"/.test(ed)) return false
    // 反向：第三版那种"几秒闲置自动隐藏 chrome"的计时器不许回来
    if (/CHROME_IDLE_MS|armChromeHide/.test(ed)) return false
    return true
  })()],

  // ⑤ 编辑态「更多」= 第二行图标条（不遮正文），不再是 72dvh 的文字网格抽屉
  ['P211 「更多」= 第二行图标条（矮一行、不遮正文）', (() => {
    const ed = V39(ED)
    if (ed === null) return false
    if (!/class="ed-more-strip"/.test(ed)) return false
    if (!/id="ed-more-strip"/.test(ed)) return false
    // ⋯ 的语义改为"展开第二行"
    if (!/@click="moreStripOpen = !moreStripOpen"/.test(ed)) return false
    // 反向：旧的文字按钮抽屉整组不许回来
    if (/sheet === 'more'/.test(ed)) return false
    if (/ed-sheet-grid/.test(ed)) return false
    if (/ed-more-wide/.test(ed)) return false
    // 第二行高 48（一行，横向滚动而不是换行）
    const i = ed.indexOf('\n.ed-more-strip {')
    if (i < 0) return false
    const strip = ed.slice(i, ed.indexOf('\n}', i))
    if (!/height:\s*48px/.test(strip)) return false
    if (!/overflow-x:\s*auto/.test(strip)) return false
    return !/flex-wrap:\s*wrap/.test(strip)
  })()],

  // ⑥ 第二行的按钮必须是图标（lucide SVG）+ 48px 触摸下限
  ['P212 第二行按钮全为 lucide 图标，且 ≥48px', (() => {
    const ed = V39(ED)
    if (ed === null) return false
    // MOBILE_MORE 每项都带 icon 字段
    const i = ed.indexOf('const MOBILE_MORE:')
    if (i < 0) return false
    // 每一项都必须带 `icon`（`MOBILE_MORE` 现在是一条图标条，没有文字位置）
    const tbl = ed.slice(i, ed.indexOf('\n]', i))
    const explicit = (tbl.match(/\{ name: '[^']+',\s*label: '[^']*',\s*icon: /g) ?? []).length
    if (!(explicit >= 11)) return false
    // 表格命令是 map 出来的，两个 table 动作各给一个图标（不能都用一个）
    if (!/icon:\s*c\.name === 'tableAddColumn' \? Columns3 : Rows3/.test(tbl)) return false
    // 模板里渲染的是 <component :is="c.icon">
    if (!/v-for="c in MOBILE_MORE"[\s\S]{0,400}?<component :is="c\.icon"/.test(ed)) return false
    // 触摸下限走令牌
    return /--tap-min/.test(ed)
  })()],

  // ═══ 第五十四轮：六条实测反馈 ═════════════════════════════════════════════

  /*
   * ① 【第六十一轮 · 反转】笔记页的汉堡**整组删除**（原 P213 钉的是
   *    "<600 无 / ≥600 有 / ≥1081 收"三段显隐）。
   *
   * 为什么删：它的可见区间恰好是 600–1080px，而这一档**列表栏与编辑器并排**，
   * 列表栏自己的 `.list-burger` 就在同一条水平线上 8px 处 —— 同一屏两个同义按钮
   * （用户实测原话："显示笔记正文的那一栏顶部左侧有个侧边栏展开按钮，而显示
   * 全部笔记列表的那一栏顶部左侧也有侧边栏折叠按钮，是否重复了？"）。
   *
   * 判据方向随之反转：从"三段显隐顺序正确"改为"文件里既没有这枚按钮、
   * 也没有它的样式规则"，并且**反向守住入口没丢** —— `.list-burger`
   * 必须仍在（600–1080px 的唯一入口，见 P207）。
   *
   * 只删模板不删 CSS 会留下三条永远匹配不到元素的死规则；只删 CSS 不删模板
   * 会让按钮变成无样式裸按钮。两条一起判，才能真正钉住"删干净"。
   */
  ['P213 笔记页不再有第二个侧栏汉堡（模板与样式同删，入口仍在列表栏）', (() => {
    const ed = V39(ED)
    const lv = V39(LIST)
    if (ed === null || lv === null) return false
    if (/class="ed-burger"/.test(ed)) return false
    if (/\.ed-burger/.test(ed)) return false
    if (/function openSidebar\(/.test(ed)) return false
    // 入口没丢：列表栏的汉堡还在，且仍是"<600 无 / ≥600 有"。
    return /class="list-burger"/.test(lv) && /\.list-burger \{/.test(lv)
  })()],

  // ② 底栏「列表」键：不在首页→跳首页；已在首页→回到列表顶部（iOS HIG / Material 3）
  ['P214 底栏「列表」键第二次点击 = 回到列表顶部', (() => {
    const tb = V39('web/src/components/MobileTabBar.vue')
    const lv = V39(LIST)
    if (tb === null || lv === null) return false
    const gi = tb.indexOf('function goList()')
    if (gi < 0) return false
    const gbody = tb.slice(gi, tb.indexOf('\n}', gi))
    if (!/gnote:list-top/.test(gbody)) return false
    // 反向：不许退回"已在首页就什么都不做"
    if (/if \(route\.path !== '\/'\) \{\s*void router\.push/.test(gbody) && !/return/.test(gbody)) {
      return false
    }
    // 列表侧：注册 + 注销 + 真滚动 + 尊重减少动效
    if (!/addEventListener\('gnote:list-top', scrollListToTop\)/.test(lv)) return false
    if (!/removeEventListener\('gnote:list-top', scrollListToTop\)/.test(lv)) return false
    const i = lv.indexOf('function scrollListToTop')
    if (i < 0) return false
    const body = lv.slice(i, lv.indexOf('\n}', i))
    if (!/scrollTo\(\{\s*top: 0/.test(body)) return false
    return /prefers-reduced-motion/.test(body)
  })()],

  /*
   * ③ ⋯ 一级菜单**一次点击**就展开二级。
   *
   * 病根是父项同时挂 `@focus`（展开）与 `@click`（切换）：触屏一次点按
   * `pointerdown → focus → click`，focus 先置上、click 立刻切回 null，净效果为零。
   * 故钉三条：父项挂 pointerdown 守卫、focus/click 走函数、**不许再直接写状态**。
   */
  ['P215 ⋯ 一级菜单一次点击即展开二级（触屏不再点两下）', (() => {
    const v = V39(LIST)
    if (v === null) return false
    const parents = v.match(/class="list-menu-item list-menu-parent"[\s\S]{0,460}?>/g) ?? []
    if (parents.length < 2) return false
    for (const p of parents) {
      if (!/@pointerdown="onSubmenuParentDown"/.test(p)) return false
      if (!/@focus="onSubmenuParentFocus\('(?:sort|view)'\)"/.test(p)) return false
      if (!/@click="onSubmenuParentClick\('(?:sort|view)'\)"/.test(p)) return false
      if (/@focus="barSub = /.test(p)) return false
      if (/@click="barSub = barSub === /.test(p)) return false
    }
    const i = v.indexOf('function onSubmenuParentFocus')
    if (i < 0) return false
    const body = v.slice(i, v.indexOf('\n}', i))
    return /if \(submenuByPointer\) return/.test(body)
  })()],

  // ④ 移动端「已保存」与桌面同一真源：synced 且淡出窗口已过 → opacity 0（保留占位）
  ['P216 移动端「已保存」2s 后淡出（复用 stDim）', (() => {
    const ed = V39(ED)
    if (ed === null) return false
    if (!ed.includes("'is-dim': stDim")) return false
    const i = ed.indexOf('\n.edm-save.is-dim {')
    if (i < 0) return false
    const body = ed.slice(i, ed.indexOf('}', i))
    if (!/opacity:\s*0\b/.test(body)) return false
    // 反向：不许用 display:none 隐藏（会让右侧字数横向跳一下）
    if (/display:\s*none/.test(body)) return false
    // 过渡存在，且 reduced-motion 下关掉
    return /@media \(prefers-reduced-motion: reduce\) \{[\s\S]{0,120}\.edm-save \{/.test(ed)
  })()],

  /*
   * ⑤ 移动端**只有一个底部抽屉**：`.ed-sheet` 整组删除，容器统一成 `.panel`。
   *
   * 用户报的"从 ⋯ 打开的面板没有关闭按钮"就是两块板并存造成的 —— 只要还留着
   * 第二个容器，两套关闭逻辑迟早又分叉。故这里是**整组反向断言**：类名、状态
   * 变量、`sheet.value` 一个都不许留。
   */
  ['P217 移动端只有一个底部抽屉（.ed-sheet 整组删除 + 遮罩/抓手）', (() => {
    const ed = V39(ED)
    if (ed === null) return false
    if (/ed-sheet/.test(ed)) return false
    if (/const sheet = ref/.test(ed)) return false
    if (/sheet\.value/.test(ed)) return false
    // 遮罩：点空白即关
    if (!/class="panel-mask" @click="closePanel"/.test(ed)) return false
    // 抓手：down / move / up 三个指针事件都要接（少一个 = 手势做不完）
    if (!/class="panel-grab"/.test(ed)) return false
    for (const ev of ['onPanelGrabDown', 'onPanelGrabMove', 'onPanelGrabUp']) {
      if (!ed.includes(`@pointerdown="${ev}"`) && !ed.includes(`@pointermove="${ev}"`) &&
          !ed.includes(`@pointerup="${ev}"`) && !ed.includes(`@pointercancel="${ev}"`)) {
        return false
      }
    }
    // 阈值 + 位移只向下
    const i = ed.indexOf('function onPanelGrabUp')
    if (i < 0) return false
    const body = ed.slice(i, ed.indexOf('\n}', i))
    if (!/PANEL_CLOSE_DY/.test(body)) return false
    // 拖拽中必须关掉过渡（否则手指与面板差半拍）
    return /\.panel\.is-dragging \{[^}]*transition:\s*none/.test(ed)
  })()],

  // ⑥ 窄屏标题栏有「预览 / 编辑」切换：图标成对、动作是 setMode、≥900 隐藏
  ['P218 窄屏标题栏有预览/编辑切换（与 .flag-opt 正好相反的显隐）', (() => {
    const ed = V39(ED)
    if (ed === null) return false
    if (!/class="flag flag-mode"/.test(ed)) return false
    if (!ed.includes("@click=\"setMode(readOnly ? 'preview' : mode === 'preview' ? 'edit' : 'preview')\"")) return false
    if (!/<Pencil v-if="mode === 'preview'"/.test(ed)) return false
    if (!/<Eye v-else/.test(ed)) return false
    // 只读态（回收站 / 版本快照）也要有回预览的出口：v-if 不能只是 mode 判断
    if (!/v-if="!readOnly \|\| mode === 'edit'"/.test(ed)) return false
    // 基础显示、≥840 隐藏（≥840 由 `.toolbar` 的三段按钮接管，任何一档只有一个入口）
    const blocks = (ed.match(/\.flag-mode \{[^}]*\}/g) ?? []).map(
      (b) => (b.match(/display:\s*([a-z-]+)/) ?? [])[1] ?? '',
    )
    if (blocks.length !== 2) return false
    if (!(blocks[0] === 'inline-flex' && blocks[1] === 'none')) return false
    // 断点必须与底栏（.ed-bottom-wrap）的收起线对齐：840–899 曾同时存在三处入口
    const bp = ed.match(/@media \(min-width: (\d+)px\) \{\s*\.flag-mode \{\s*display: none/)
    return !!bp && Number(bp[1]) === 840
  })()],

  // ⑥ 面板三条入口同源：预览底栏 / 右缘滑动 / ⋯ 菜单都走 togglePanelOf，Esc 也能关
  ['P219 面板入口同源 + Esc 关闭', (() => {
    const ed = V39(ED)
    if (ed === null) return false
    const i = ed.indexOf('function onRightDrawer')
    if (i < 0) return false
    const body = ed.slice(i, ed.indexOf('\n}', i))
    if (!/togglePanelOf\('info'\)/.test(body)) return false
    // ⋯ 菜单的 info 分支同样不再自己写状态
    const j = ed.indexOf("case 'info': {")
    if (j < 0) return false
    const br = ed.slice(j, j + 700)
    if (/sheet\.value/.test(br)) return false
    if (!/togglePanelOf\('info'\)/.test(br)) return false
    // Esc 是第三个出口
    const k = ed.indexOf('function onImmersiveKey')
    if (k < 0) return false
    const esc = ed.slice(k, ed.indexOf('\n}', k))
    return /closePanel\(\)/.test(esc)
  })()],

  // ═══ 第五十五轮：四条实测反馈 ═════════════════════════════════════════════

  /*
   * ① 手机端设置曾有**八个分类不可达**：`.st-nav` 基础态 `display: none`，
   *    只有 `@media (min-width: 561px)` 恢复，而窄屏没有任何替代入口 ⇒
   *    `activeCategory` 恒为 `'appearance'`，用户只看到主题。
   *
   * 转正后钉四件事：
   *   · 基础态**必须**是可见的 `display: flex`（反向：不许再出现 `display: none`）；
   *   · 基础态 `flex-direction: row`（横向 chip 条），≥561px 转 `column`；
   *   · 各项都来自同一个 `CATEGORIES`（不新增第二套导航数组）；
   *   · 命中高度走 `--tap-min`（4.5）。
   */
  ['P220 手机端设置分类导航可见（横滑 chip 条，不再是 display:none）', (() => {
    const s = read('web/src/components/SettingsDialog.vue')
    if (s === null) return false
    const i = s.indexOf('\n.st-nav {')
    if (i < 0) return false
    const navBase = s.slice(i, s.indexOf('\n}', i))
    if (!/display:\s*flex/.test(navBase)) return false
    if (/display:\s*none/.test(navBase)) return false
    if (!/flex-direction:\s*row/.test(navBase)) return false
    if (!/overflow-x:\s*auto/.test(navBase)) return false
    // 宽屏转竖排（且在媒体查询里）
    const mi = s.indexOf('@media (min-width: 561px)')
    if (mi < 0) return false
    const media = s.slice(mi, mi + 900)
    if (!/flex-direction:\s*column/.test(media)) return false
    // 各项同一份数据源（【第六十一轮】删「数据」后为 8 项）
    const ci = s.indexOf('const CATEGORIES')
    if (ci < 0) return false
    const tbl = s.slice(ci, s.indexOf('\n]', ci))
    const n = (tbl.match(/\{ id: '[a-z]+', label: '[^']+' \}/g) ?? []).length
    if (n < 8) return false
    // 命中高度走令牌（在 .st-nav-item 上，不在容器上）
    const item = s.slice(s.indexOf('\n.st-nav-item {'), s.indexOf('\n}', s.indexOf('\n.st-nav-item {')))
    return /min-height:\s*var\(--tap-min\)/.test(item)
  })()],

  /*
   * ② 桌面端**没有可见的搜索入口**（只有 `Ctrl+K`）。按 Notion / Obsidian /
   *    Linear 的口径补在侧边栏顶部，且**只在 ≥600px** 出现 —— 手机底栏已有
   *    「搜索」，两处都摆就是第五十三轮刚删掉的那类重复入口。
   */
  ['P221 桌面侧栏顶部有搜索行（手机档隐藏，复用命令总线）', (() => {
    const s = V39(SIDE)
    if (s === null) return false
    if (!/class="side-item side-search"/.test(s) && !/side-item side-search/.test(s)) return false
    if (!/aria-label="`搜索笔记，快捷键 \$\{searchCombo\}`"/.test(s) &&
        !/搜索笔记，快捷键/.test(s)) return false
    if (!/gnote:command[\s\S]{0,80}id: 'search'/.test(s)) return false
    if (!/bindingFor\('search'\)/.test(s)) return false
    // 基础态隐藏 + ≥600 恢复（只写 min-width，禁 max-width 反推）
    if (!/\.side-item\.side-search \{[^}]*display:\s*none/.test(s)) return false
    if (!/@media \(min-width: 600px\) \{\s*\.side-item\.side-search \{\s*display:\s*flex/.test(s)) return false
    if (/\.side-search[\s\S]{0,80}@media \(max-width/.test(s)) return false
    // 排在「快速访问」标题之前
    const a = s.indexOf('side-search')
    const b = s.indexOf('快速访问', a)
    return b > a
  })()],

  /*
   * ③ 命令面板对标行业标准（VS Code / Obsidian / Linear / Raycast）：
   *    · 模糊匹配分三档（前缀 / 子串 / 子序列）并按分数排序，不再纯 includes；
   *    · 命令集补全：快速访问六项 + 写作统计 + 两个保真导出 + 改密码；
   *    · 分组段头（命令 / 笔记 / 最近查看）；
   *    · 上下文不可用的命令标灰但保留（`is-off` + aria-disabled）；
   *    · combobox + `aria-activedescendant`（WAI-ARIA 1.2）。
   */
  ['P222 命令面板：模糊匹配 + 命令集完整 + 分组 + 灰态 + combobox 语义', (() => {
    const s = read('web/src/components/CommandPalette.vue')
    if (s === null) return false
    // 三档打分
    if (!/function scoreOf\(/.test(s)) return false
    if (!/if \(i === 0\) return 1000/.test(s)) return false
    if (!/if \(i > 0\) return 700/.test(s)) return false
    if (!/return Math\.max\(50, 400/.test(s)) return false
    if (/c\.text\.toLowerCase\(\)\.includes\(term\)/.test(s)) return false
    // 别名参与匹配
    if (!/keys\?: string\[\]/.test(s)) return false
    if (!/\.\.\.\(c\.keys \?\? \[\]\)/.test(s)) return false
    // 命令集完整
    for (const id of [
      'quick.today', 'quick.inbox', 'quick.all', 'quick.favorite', 'quick.archived',
      'view.stats', 'note.copy', 'note.download', 'security.password',
    ]) {
      if (!s.includes(`id: '${id}'`)) return false
    }
    // 分组 + 顺序索引
    if (!/const groups = computed/.test(s)) return false
    if (!/push\('命令', commandRows\.value\)/.test(s)) return false
    // 灰态
    if (!/is-off/.test(s)) return false
    if (!/aria-disabled/.test(s)) return false
    // combobox 语义
    if (!/role="combobox"/.test(s)) return false
    if (!/aria-activedescendant/.test(s)) return false
    if (!/aria-controls="cp-list"/.test(s)) return false
    return /id="cp-list"/.test(s)
  })()],

  /*
   * ②' 命令总线要能执行「快速访问」类命令：AppShell 收 `navigate` 并转给
   *     `onNavigate`（收件箱文件夹解析 / 今日幂等创建 / 统计落设置都在那里）。
   */
  ['P223 navigate 命令转给 onNavigate（快速访问类命令的唯一执行者）', (() => {
    const s = read(SHELL)
    if (s === null) return false
    if (!/case 'navigate'/.test(s)) return false
    const i = s.indexOf("case 'navigate'")
    const seg = s.slice(i, i + 320)
    return /onNavigate\(key\)/.test(seg)
  })()],

  /*
   * ④ Markdown 预览的响应式与"成熟组件"完整性。
   *
   * 本轮实测发现两个真缺陷：
   *   · **KaTeX 样式表从未被加载**（全仓无引用，产物 CSS 里没有 `KaTeX_Main`），
   *     公式"结构对、排版全错"，且 `.katex-display` 仍是行内 span ⇒ 375px 下
   *     把整个预览区撑出 39px 横向滚动；
   *   · 一块超宽公式没有横向滚动容器，会顶破正文列。
   * 判据钉的是"样式表必须被静态引到"以及"三处溢出容器各自可横滑"。
   */
  ['P224 KaTeX 样式表被引入，且公式/表格/代码块各自可横滑', (() => {
    const lazy = read('web/src/markdown/lazy.ts')
    if (lazy === null) return false
    if (!/^import 'katex\/dist\/katex\.min\.css'$/m.test(lazy)) return false
    // 反向：不许退回到"只动态 import CSS"（本构建链不会注入，实测无效）
    if (/import\('katex\/dist\/katex\.min\.css'\)/.test(lazy)) return false
    const css = read('web/src/styles/markdown.css')
    if (css === null) return false
    const kd = block('web/src/styles/markdown.css', '.markdown-body .katex-display {')
    if (!/overflow-x:\s*auto/.test(kd)) return false
    const tb = block('web/src/styles/markdown.css', '.markdown-body table {')
    if (!/display:\s*block/.test(tb) || !/overflow-x:\s*auto/.test(tb)) return false
    if (!/max-width:\s*100%/.test(tb)) return false
    const cb = block('web/src/styles/markdown.css', '.markdown-body .code-block pre {')
    if (!/overflow-x:\s*auto/.test(cb)) return false
    // 长串不许撑破正文列
    return /word-wrap:\s*break-word|overflow-wrap:\s*break-word/.test(css)
  })()],

  // ═══ 第五十六轮：预览渲染在 CSP 之下真的生效（高亮 / 流程图）════════════

  /*
   * ① Shiki 的 Oniguruma 引擎是 **WebAssembly**。CSP 的 script-src 若既没有
   *    `'unsafe-eval'` 也没有 `'wasm-unsafe-eval'`，wasm 编译会被直接拒绝 ⇒
   *    `createHighlighterCore` reject ⇒ `enhance()` 第一步就断，后面的 Mermaid
   *    与公式回填一步没跑。症状极具欺骗性：代码没颜色、流程图是源码，
   *    而控制台**一句错都没有**（异常被外层 catch 吞掉）、正文完全正常。
   *
   *    `'wasm-unsafe-eval'` 是这条链上正确的口子：只放开 wasm 编译，JS 的
   *    eval / new Function 仍然被禁 —— 后者才是第 10 章真正在意的东西。
   */
  ['P225 CSP 放开 wasm 编译（wasm-unsafe-eval），但仍禁 JS eval', (() => {
    const raw = read('internal/middleware/csp.go')
    if (raw === null) return false
    // 反向断言前先剥 Go 注释：文件头正好在解释"为什么不启用 'unsafe-eval'"。
    const code = raw
      .replace(/\/\*[\s\S]*?\*\//g, '')
      .split('\n')
      .map((l) => l.replace(/\/\/.*$/, ''))
      .join('\n')
    if (!/script-src 'self' 'nonce-" \+ nonce \+ "' 'wasm-unsafe-eval'"/.test(code)) return false
    // 反证：`'wasm-unsafe-eval'` 的引号开头是 wasm，不含子串 `'unsafe-eval'`，
    // 故这条能精确钉住"没有把 JS 动态求值一起放开"。
    return !/'unsafe-eval'/.test(code)
  })()],

  /*
   * ② `enhance()` 过去是三行裸 `await`：任何一步在**自身 try/catch 之外**失败
   *    （`getHighlighter()` 的 promise reject 正是如此）就会掀掉整条链，而
   *    NotePreview 的外层 catch 又把异常吞了 —— 三件事一起静默失效。
   *    修法是把每一步套进独立执行壳，并留一条 warn（完全无声正是排查困难的直接原因）。
   */
  ['P226 阶段二三步互不连坐（各自套 step 壳，失败留 warn）', (() => {
    const s = read('web/src/markdown/phase2.ts')
    if (s === null) return false
    const i = s.indexOf('export async function enhance(')
    if (i < 0) return false
    const body = s.slice(i, s.indexOf('\n}', i))
    for (const k of ['代码高亮', '流程图', '公式']) {
      if (!body.includes(`step('${k}'`)) return false
    }
    // 反向：enhance 里不许再出现裸 await 某一步
    if (/await (highlightCode|renderMermaid|renderMath)\(/.test(body)) return false
    const j = s.indexOf('async function step(')
    if (j < 0) return false
    const shell = s.slice(j, s.indexOf('\n}', s.indexOf('await fn()', j)))
    return /try \{/.test(shell) && /catch/.test(shell) && /console\.warn/.test(shell)
  })()],

  /*
   * ③ Mermaid 的默认值有三个不适合本项目，而且**一个都不会报错**（全是
   *    "渲染成功但观感错"）：
   *      · 默认 `theme: 'default'`（浅色）⇒ 深色界面里浮一块白底图；
   *      · 默认字体 `trebuchet ms` ⇒ 图里中文掉回退字形；
   *      · 默认 `useMaxWidth` 等比缩到容器 ⇒ 375px 下把 1006px 的图压成 33%，
   *        字高从 16px 掉到 5px（实测），整张图变成装饰。
   *
   *    这里钉住配置、三档宽度策略，以及"切主题必须重画"（mermaid 把配色写进
   *    svg 结构，不是 CSS 变量）。
   */
  ['P227 Mermaid：按主题初始化 + 可读宽度策略 + 切主题重绘', (() => {
    const s = read('web/src/markdown/phase2.ts')
    if (s === null) return false
    if (!/api\.initialize\?\.\(mermaidConfig\(\)\)/.test(s)) return false
    if (!/theme: dark \? 'dark' : 'default'/.test(s)) return false
    if (!/securityLevel: 'strict'/.test(s)) return false
    // 宽度三档：自然 / 内宽 / 保自然宽（下限 560 = 可读下限）
    if (!/MERMAID_FIT_FLOOR = 560/.test(s)) return false
    if (!/natural <= inner \? natural : inner >= MERMAID_FIT_FLOOR \? inner : natural/.test(s)) {
      return false
    }
    if (!/dataset\.mermaidNatural/.test(s)) return false
    // 切主题重绘：源码快照 + 撤 data-processed + 监听主题事件
    if (!/dataset\.mermaidSrc/.test(s)) return false
    if (!/removeAttribute\('data-processed'\)/.test(s)) return false
    if (!/THEME_CHANGE_EVENT/.test(s)) return false
    // 容器尺寸变了要重算（只改样式，不重画图）
    return /addEventListener\('resize'/.test(s)
  })()],

  /*
   * ④ SPA **回退分支**（/note/<uid> 深链、刷新笔记页）过去直接 `http.ServeFileFS`
   *    透传 index.html，**没做 nonce 替换**：响应头里是本次请求的真 nonce，
   *    页面里还是 `__CSP_NONCE__` 占位符 ⇒ 主题引导与启动护栏两个内联脚本被拦
   *    （首帧闪白回来了、白屏时那张诊断卡也不存在）。
   *
   *    首页 "/" 走的是另一条分支、一直是好的，所以"只测首页"的断言全绿 ——
   *    判据必须落在**回退分支**上，m31 的 E5/E6 再从真实 HTTP 行为上钉一遍。
   */
  ['P228 SPA 回退分支也做 nonce 替换（深链不再被 CSP 拦内联脚本）', (() => {
    const s = read('internal/routes/router.go')
    if (s === null) return false
    const i = s.indexOf('func serveSPA(')
    if (i < 0) return false
    const body = s.slice(i, s.indexOf('\nfunc ', i + 10))
    if (!/serveIndexWithNonce\(c, dist\)/.test(body)) return false
    // 反向：serveSPA 里不许再有"直接透传 index.html"的调用（剥块注释，注释在讲这条历史）
    return !/ServeFileFS\(c\.Writer, c\.Request, dist, "index\.html"\)/.test(
      body.replace(/\/\*[\s\S]*?\*\//g, ''),
    )
  })()],

  /*
   * ═══ 第五十七轮：第 1 章红线逐条核对挖出的两处真问题 ═══════════════════
   *
   * ① **列表排序键换了，索引没跟上**（1.1「列表首屏 P95 < 50 ms」被违反）
   *
   *    第三十九轮给 ORDER BY 前置了 `is_pinned DESC`（置顶恒排最前），而 002 的
   *    索引全部以 `(is_archived, deleted_at)` 开头、之后直接是排序键。多出一列
   *    之后索引不再覆盖 ORDER BY，SQLite 退化成"全表取行 + 临时 B 树排序"，
   *    LIMIT 停止条件失效。实测 1 万篇：104 ms（改造前）→ 0.77 ms（补索引后）。
   *
   *    判据钉三件事，缺一条这个 bug 就会再回来：
   *      · ORDER BY 仍然含 `is_pinned DESC`（它没被"修回去"）；
   *      · 007 里六个方向各有一条以 `is_pinned` 为第三列（等值两列之后）的索引；
   *      · 文件夹收窄换了带 is_pinned 的版本，且**没有**旧的无 is_pinned 版本残留。
   *
   *    ② **PUT 缺 version 时返回 409 而不是 400**（见 P230）
   */
  ['P229 列表排序索引覆盖 is_pinned（六方向 + 文件夹 + 收藏）', (() => {
    const svc = read('internal/services/noteService.go')
    if (svc === null) return false
    // 排序键还在（否则本判据失去意义）
    if (!/ORDER BY is_pinned DESC, %s %s, id %s/.test(svc)) return false
    const mig = read('internal/db/migrations/007_pin_order_indexes.sql')
    if (mig === null) return false
    const idx = (mig.match(/CREATE INDEX idx_notes_pin_(upd|crt|ttl)_[ad]\b/g) ?? []).length
    if (idx !== 6) return false
    // 六个方向：is_pinned DESC 之后接正/反两个方向
    for (const col of ['updated_at', 'created_at']) {
      for (const dir of ['DESC', 'ASC']) {
        if (!new RegExp(`is_pinned DESC, ${col} ${dir}\\s*,\\s*id ${dir}`).test(mig)) return false
      }
    }
    // 文件夹：替换而非并存
    if (!/DROP INDEX IF EXISTS idx_notes_folder/.test(mig)) return false
    const folder = block('internal/db/migrations/007_pin_order_indexes.sql', 'CREATE INDEX idx_notes_folder')
    if (!/is_pinned DESC/.test(folder)) return false
    // 收藏：is_favorite 必须是**等值前缀**（部分索引实测不被优化器采用）
    const fav = block('internal/db/migrations/007_pin_order_indexes.sql', 'CREATE INDEX idx_notes_fav_pin')
    return /is_favorite,\s*is_pinned DESC/.test(fav)
  })()],

  ['P230 PUT 笔记缺 version 返回 400（1.0 红线，不再伪装成 409）', (() => {
    const h = read('internal/handlers/noteHandler.go')
    if (h === null) return false
    const i = h.indexOf('func (h *NoteHandler) Update(')
    if (i < 0) return false
    const body = h.slice(i, h.indexOf('\nfunc ', i + 10))
    if (!/if req\.Version < 1 \{/.test(body)) return false
    const seg = body.slice(body.indexOf('if req.Version < 1'))
    if (!/InvalidArgument/.test(seg)) return false
    // 乐观锁本身仍在（这是"补校验"，不是"改语义"）
    return /services\.UpdateNote\(/.test(body)
  })()],

  /*
   * ☆ Markdown 语法矩阵：1.2 的「例外语法清单」六项 + 「明确不使用」八项。
   *
   * 这两张表是第 1 章的硬约定：前者缺一项 = 功能没做完；后者多一项 =
   * 正文纯净性被破坏（用户写的 `[[wiki]]` 被悄悄变链接，导出再导入就走形）。
   * 判据落在单测上，而不是源码 grep —— 源码里写着 `md.use(mark)` 并不代表
   * `==x==` 真有输出。
   */
  ['P231 语法矩阵判据存在且覆盖六项例外 + 八项禁令', (() => {
    const t = read('web/tests/markdown-syntax.test.ts')
    if (t === null) return false
    for (const k of ['mermaid', 'katex', 'footnote-ref', 'markdown-alert-', '<mark>', '😄']) {
      if (!t.includes(k)) return false
    }
    for (const k of ['<dl>', '<sub>', '<sup>', '<ins>']) {
      if (!t.includes(`not.toContain('${k}')`)) return false
    }
    return /\[\[某篇笔记\]\]/.test(t) && /title: 标题/.test(t) && /%%注释%%/.test(t)
  })()],

  /*
   * GitHub 警示块是 1.2 例外语法清单第 6 项，此前**只有一条共享样式**：
   * 左边框恒为 accent、标题零样式 ⇒ 五种类型视觉上无法区分；插件还把
   * `> [!NOTE]` 标记行留成一个空 `<p>`，在标题与正文之间撑出一整行空隙。
   * 判据钉"五类各有令牌色 + 标题字重 + 空段落折叠"，不钉具体色值。
   */
  ['P232 警示块五类各有配色 + 标题字重 + 空段落折叠', (() => {
    const css = read('web/src/styles/markdown.css')
    if (css === null) return false
    for (const t of ['note', 'tip', 'important', 'warning', 'caution']) {
      if (!new RegExp(`\\.markdown-alert-${t} \\{\\s*border-left-color:\\s*var\\(--c-`).test(css)) {
        return false
      }
    }
    const title = block('web/src/styles/markdown.css', '.markdown-body .markdown-alert-title {')
    if (!/font-weight:\s*[67]00/.test(title)) return false
    if (!/display:\s*flex/.test(title)) return false
    if (!/\.markdown-alert > p:empty \{\s*display:\s*none/.test(css)) return false
    // 反向：不许写死色值（主题切换会失效）
    return !/\.markdown-alert-(note|tip|important|warning|caution)[\s\S]{0,80}#[0-9a-f]{3,6}/.test(css)
  })()],
  ['P233 checkpoint 调度权收归应用（1.1 / 8.2）', (() => {
    const mig = read('internal/db/migrate.go')
    const wal = read('internal/db/wal.go')
    const conn = read('internal/db/connection.go')
    if (!mig || !wal || !conn) return false
    // ① 启动顺序：先接管、再起循环。反过来的话，中间那一小段时间里
    //    autocheckpoint 仍在提交路径上触发，等于给要消除的尖峰留了个窗口。
    const iTake = mig.indexOf('st.takeOverCheckpointing()')
    const iLoop = mig.indexOf('st.startMaintenance()')
    if (iTake < 0 || iLoop < 0 || iTake > iLoop) return false
    const fn = block('internal/db/wal.go', 'func (s *Store) takeOverCheckpointing() error {')
    if (!fn) return false
    // ② 两个池都要覆盖（漏掉任务池 ⇒ 导入路径仍会在请求里做 checkpoint）
    if (!fn.includes('"主池"') || !fn.includes('"任务池"')) return false
    if (!/PRAGMA wal_autocheckpoint = 0/.test(fn)) return false
    // ③ 必须读回断言：PRAGMA 是连接级设置，静默失败会让 1.1 的结论变成假象
    if (!/pragmaValue\(/.test(fn) || !/!= "0"/.test(fn)) return false
    // ④ 反向：pragmaStatements 里的 1000 必须保留，作为"连接被重建"时的安全兜底。
    //    删掉它就退化成"永远不 checkpoint、WAL 无限膨胀"。
    return conn.includes('PRAGMA wal_autocheckpoint = 1000') &&
      conn.includes('wantWalAutoCheckpoint = "1000"') &&
      wal.includes('func (s *Store) startMaintenance() {')
  })()],
  ['P234 后台 checkpoint 用 RESTART（否则 -wal 只增不减）', (() => {
    const fn = block('internal/db/wal.go', 'func walCheckpointOnce(d *sql.DB) error {')
    if (!fn) return false
    if (!fn.includes('PRAGMA wal_checkpoint(RESTART)')) return false
    // 反向：函数体里不许退回 PASSIVE —— PASSIVE 永不重置 WAL 头部，
    // 400 笔连续保存实测让 -wal 涨到 40.4 MB 且从不复用。
    return !fn.includes('wal_checkpoint(PASSIVE)')
  })()],
  ['P235 checkpoint 按积压触发，不按时间空转', (() => {
    const wal = read('internal/db/wal.go')
    const conn = read('internal/db/connection.go')
    if (!wal || !conn) return false
    // ① 两个阈值都在，且换成 0 就会变成"每秒一次"，在慢盘上反而更差（实测 128.2 vs 115.8）
    if (!/walCheckpointMaxTx\s*=\s*32/.test(wal)) return false
    if (!/walCheckpointMaxIdle\s*=\s*60 \* time\.Second/.test(wal)) return false
    const loop = block('internal/db/wal.go', 'func (s *Store) walCheckpointLoop() {')
    if (!loop) return false
    // ② 无写入时直接跳过（连连接都不开），有写入也要攒够或等满才动手
    if (!loop.includes('dirty := cur - lastSeq')) return false
    if (!/if dirty == 0 \{\s*\n\s*continue/.test(loop)) return false
    if (!loop.includes('dirty < walCheckpointMaxTx')) return false
    if (!loop.includes('lastSeq = cur')) return false
    // ③ 真正做 checkpoint 的语句必须排在阈值判断之后
    const iGuard = loop.indexOf('dirty < walCheckpointMaxTx')
    const iDo = loop.indexOf('walCheckpointOnce(')
    if (iDo < 0 || iDo < iGuard) return false
    // ④ 现开现关：不常驻连接
    if (!loop.includes('openPlain(s.dbPath)') || !loop.includes('_ = d.Close()')) return false
    // ⑤ 计数必须在 COMMIT 成功之后（失败的事务产生不了 WAL 帧）
    const iCommit = conn.indexOf('"COMMIT")')
    const iSeq = conn.indexOf('txSeq.Add(1)')
    return iCommit > 0 && iSeq > iCommit
  })()],
  ['P236 迁移版本断言从目录推导，不写死数字', (() => {
    const t = read('internal/db/migrate_test.go')
    if (!t) return false
    if (!t.includes('maxMigrationVersion(') || !t.includes('latestMigrationVersion(t)')) return false
    // 反向：加 007 那次就是漏改这个字面量，让两个用例长期假红并掩盖真问题
    return !/want 6"/.test(t) && !/!= 6 \{/.test(t)
  })()],

  /*
   * 【第 58 轮】横滑提示的分工依据。
   *
   * 上一版按 `@media (hover: none)` 分触屏 / 桌面。那张表与事实不符（macOS 桌面、
   * Win11「自动隐藏滚动条」都是 overlay 滚动条 + 精确指针，正是最需要提示的场合），
   * 而且 CDP 模拟不了 `hover: none`，那种规则只能靠读源码宣称"写了"，等于没验。
   * 现在改成**量渲染结果**（滚动条有没有从内容区扣掉厚度），于是两档都能真测。
   */
  ['P237 横滑提示按「滚动条占不占位」分工，不按 hover 媒体查询猜平台', (() => {
    const ts = read('web/src/markdown/scrollHint.ts')
    const css = read('web/src/styles/markdown.css')
    if (!ts || !css) return false
    if (!ts.includes('function scrollbarTakesSpace')) return false
    // 判据必须是"量结果"：offsetHeight - clientHeight 减去上下边框
    if (!ts.includes('el.offsetHeight - el.clientHeight - borders')) return false
    if (!ts.includes("'classic' : 'overlay'")) return false
    // 不溢出时清掉判定：宽度变化后要重新量，否则会留下"不溢出时量的 overlay"假结论
    if (!ts.includes("el.removeAttribute('data-scrollbar')")) return false
    // 三档渐隐都绑在 overlay 上（classic 那一档靠滚动条本身，不叠渐隐）
    const bound = (css.match(/\[data-scrollbar='overlay'\]\[data-scroll-x='(start|middle|end)'\]/g) ?? [])
    if (bound.length !== 3) return false
    // 反向：旧设计整块删除
    return !css.includes('@media (hover: none)')
  })()],

  /*
   * ═══ 第六十一轮：响应式三档的"档与档之间不许互相污染" ═══════════════════
   *
   * 这一组全部来自同一条实测：桌面 → 缩到平板宽 → 再放大回桌面，**第一栏坏掉**
   * 且刷新不恢复。根因不是"某条规则写错值"，而是**媒体查询少写上界**：
   * `.shell-pinned .shell-side`（特异性 0,2,0）落在 `min-width: 840px` 里，
   * 于是 ≥1081px 时它压过了桌面块的 `.shell-side`（0,1,0），把第一栏从
   * `position: absolute` 变回 `relative` —— 三栏（两栏绝对定位 + 一栏流内）
   * 当场叠成一团；而 `pinned` 在 localStorage 里，重进也回不来。
   *
   * 判据因此不钉"某条规则的值"，而是钉**三条结构性要求**：
   *   ① 平板档专属规则必须带上界（840–1080），不许外溢到桌面；
   *   ② 图标条折叠只在桌面档成立（抽屉档恒展开），否则 280px 抽屉里
   *      只剩居中图标 + 两侧大片空白；
   *   ③ 回到桌面档必须收掉抽屉遮罩（否则整屏被一层黑盖住且点不动）。
   */
  ['P238 平板档专属规则带上界（840–1080），不外溢到桌面三栏', (() => {
    const s = V39('web/src/components/AppShell.vue')
    if (s === null) return false
    // 固定侧栏那一段必须写在带上下界的媒体查询里
    if (!/@media \(min-width: 840px\) and \(max-width: 1080px\) \{/.test(s)) return false
    if (!/\.shell-pinned \.shell-side \{/.test(s)) return false
    // 反向：不许再有裸的 `@media (min-width: 840px)` —— 那正是外溢的来源
    if (/@media \(min-width: 840px\) \{/.test(s)) return false
    // 桌面块里 `.shell-side` 必须仍是绝对定位（三栏的前提）
    const desk = s.slice(s.indexOf('@media (min-width: 1081px) {'))
    return /\.shell-side \{[^}]*position: absolute/.test(desk)
  })()],

  ['P239 抽屉档恒为展开态（图标条只在桌面档成立）+ 回桌面收抽屉', (() => {
    const s = V39('web/src/components/AppShell.vue')
    if (s === null) return false
    // 折叠状态必须按"桌面档"收窄一次，而不是直接把持久化值透给导航
    if (!/const collapsedNow = computed\(\(\) => collapsed\.value && desktopNow\.value\)/.test(s)) {
      return false
    }
    if (!/:collapsed="collapsedNow"/.test(s)) return false
    if (!/'shell-collapsed': collapsedNow/.test(s)) return false
    // 反向：不许再把裸 collapsed 传给导航（那正是"抽屉里只剩图标"的来源）
    if (/:collapsed="collapsed"/.test(s)) return false
    // 回桌面档收抽屉：在 syncDesktop 里判桌面并清 drawerOpen
    const i = s.indexOf('function syncDesktop()')
    if (i < 0) return false
    const body = s.slice(i, s.indexOf('\n}', i))
    return /desktopNow\.value = desktop/.test(body) && /drawerOpen\.value = false/.test(body)
  })()],

  /*
   * ═══ 第六十一轮：排版设置必须真的接到 CSS（不许再有"假设置"）═══
   *
   * `editor_font_size` 进白名单十几轮、设置里也有按钮，但**前端从来没把它
   * 写进任何 CSS** —— 点完只有库里多了个数字。这一组钉的是"三处引用 + 一处写入"：
   * 变量定义（tokens.css）、两个消费方（CM6 编辑区、预览 .markdown-body）、
   * 以及唯一的写入点（state/typography.ts）。
   */
  ['P240 排版偏好真的落到 CSS（字号/字体/行距/行宽四条链路齐全）', (() => {
    const tokens = read('web/src/styles/tokens.css')
    const md = read('web/src/styles/markdown.css')
    const ed = V39(ED)
    const ty = read('web/src/state/typography.ts')
    if (!tokens || !md || ed === null || !ty) return false
    // ① 变量定义（默认值与后端 009 迁移一致：16px / sans / 1.7）
    if (!/--ed-font-size:\s*16px/.test(tokens)) return false
    if (!/--ed-line-height:\s*1\.7/.test(tokens)) return false
    if (!/--font-serif:/.test(tokens)) return false
    // ② 两个消费方都读同一组变量（编辑与阅读共用 = 所见即所得的前提）
    if (!/font-size: var\(--ed-font-size\)/.test(md)) return false
    if (!/font-family: var\(--ed-font-family\)/.test(ed)) return false
    if (!/line-height: var\(--ed-line-height\)/.test(ed)) return false
    // ③ 唯一写入点：setProperty 四项，且行宽用 --content-max-width
    if (!ty.includes("setProperty('--ed-font-size'")) return false
    if (!ty.includes("setProperty('--ed-font-family'")) return false
    if (!ty.includes("setProperty('--ed-line-height'")) return false
    if (!ty.includes("setProperty('--content-max-width'")) return false
    // ④ 后端白名单与迁移同批存在（否则设置能选、保存被 400）
    const pref = read('internal/services/prefStore.go')
    if (!pref) return false
    if (!pref.includes('"editor_font_family"') || !pref.includes('"editor_line_width"')) return false
    // ⑤ 存量库也要有这几行（只改 003 等于"新装有、老库没有"）
    const mig = read('internal/db/migrations/009_editor_typography.sql')
    return !!mig && mig.includes("'editor_font_family'")
  })()],

  ['P241 设置里没有"只有跳转按钮"的分类（数据栏已删）', (() => {
    const raw = read('web/src/components/SettingsDialog.vue')
    if (!raw) return false
    // 反向断言必须**先剥注释**：本轮留下的说明注释里就写着「打开导入 / 导出」，
    // 不剥会把"解释为什么删"当成"还没删"（判据自身会假红）。
    const s = raw.replace(/<!--[\s\S]*?-->/g, '').replace(/\/\*[\s\S]*?\*\//g, '')
    if (/\{ id: 'data', label:/.test(s)) return false
    return !/打开导入 \/ 导出/.test(s)
  })()],

  /*
   * 【第六十二轮】搜索与命令面板**分属两个区域**。
   *
   * 上一轮把它们排成"搜索整行 + 命令面板图标钮"的一行，用户否了："这两个既然不是
   * 一个东西，不应该放一起。" 行业口径也一致：VS Code 的搜索在活动栏、命令面板
   * 只有快捷键与「查看」菜单项；Obsidian 的放大镜在 ribbon、命令面板默认只有 Ctrl+P。
   *
   * 判据钉三件事，全部是**区域归属**而不是像素：
   *   ① 上一轮的行内方案（`.side-find` 容器 / `.side-cp` 图标钮）在模板与样式里
   *      都不得残留 —— 删了按钮却留着三条永远匹配不到元素的死规则，下一次改动
   *      最容易把它们误读成"还有这个功能"；
   *   ② 命令面板的可点入口落在 `.side-foot`（底部动作区，与「设置」同类）；
   *   ③ `.side-scroll`（内容导航区）里不得再出现 `openPalette`。
   */
  ['P242 搜索与命令面板分属两个区域（命令面板移到底部动作区）', (() => {
    const s = V39(SIDE)
    if (s === null) return false
    if (/\.side-find\b/.test(s) || /\.side-cp\b/.test(s)) return false
    if (/class="side-cp"/.test(s)) return false
    if (/side-find/.test(s)) return false
    const scroll = s.indexOf('class="side-scroll"')
    const foot = s.indexOf('class="side-foot"')
    const pal = s.indexOf('@click="openPalette"')
    if (scroll < 0 || foot < 0 || pal < 0) return false
    // 命令面板入口在底部动作区（页脚在内容区之后，点击点必须更靠后）
    if (pal < foot) return false
    // 内容导航区（滚动区到页脚之间）里没有命令面板入口
    if (s.slice(scroll, foot).includes('openPalette')) return false
    // 搜索行仍在内容区顶部，且排在「快速访问」之前
    const sea = s.indexOf('side-search')
    const quick = s.indexOf('快速访问', sea)
    return sea > scroll && quick > sea
  })()],

  /*
   * 【第六十二轮】行宽**只有一个入口**：编辑区工具栏的「宽度」按钮。
   *
   * 设置里删掉四档不是"功能变少"，是"同一件事不再有两个真源"：原来设置写
   * `--content-max-width`，按钮却按硬编码 800 判断是否窄栏，两者能同时成立
   * 且互相拆台。判据盯的是"只剩一条链路"，不是某个档位值。
   */
  ['P243 行宽单入口：设置无档位，工具栏按钮写同一偏好并持久化', (() => {
    const rawSet = read('web/src/components/SettingsDialog.vue')
    const ed = V39(ED)
    const ty = read('web/src/state/typography.ts')
    if (!rawSet || ed === null || !ty) return false
    const set = rawSet.replace(/<!--[\s\S]*?-->/g, '').replace(/\/\*[\s\S]*?\*\//g, '')
    if (set.includes("putPref('editor_line_width'")) return false
    if (/const LINE_WIDTHS = \[/.test(set)) return false
    // 按钮：写同一个偏好 + 走同一写入点 + 初值来自本地镜像（不再写死 false）
    if (!/editor_line_width: next/.test(ed)) return false
    if (!ed.includes('applyLineWidth(next)')) return false
    if (/const previewWide = ref\(false\)/.test(ed)) return false
    if (!/ref\(initialLineWidth\(\) === '100%'\)/.test(ed)) return false
    // 阈值与 typography 同源（两处各写一个 800 就是下一次漂移的起点）
    if (!/const PREVIEW_COMFORT_PX = COMFORT_WIDTH/.test(ed)) return false
    return ty.includes('export const COMFORT_WIDTH = 800') && ty.includes('export function initialLineWidth')
  })()],

  /*
   * 【第六十二轮】两个 diff 宿主共用一份渲染 + 未改动行折叠。
   *
   * 用户报的是"长文档加载很慢"，实质是**渲染**全量行而不是计算 diff。
   * 判据钉"折叠真的存在"与"两个宿主真的共用"，不钉某个具体行数。
   */
  ['P244 版本历史与冲突弹窗共用 DiffTable，未改动行折叠（git -U3 口径）', (() => {
    const dt = read('web/src/components/DiffTable.vue')
    const vh = read('web/src/components/VersionHistoryDialog.vue')
    const cf = read('web/src/components/ConflictDialog.vue')
    const df = read('web/src/markdown/difflines.ts')
    if (!dt || !vh || !cf || !df) return false
    if (!/export function foldSame/.test(df)) return false
    if (!/FOLD_CONTEXT = 3/.test(df)) return false
    if (!vh.includes("from './DiffTable.vue'")) return false
    if (!cf.includes("from './DiffTable.vue'")) return false
    // 两个宿主都不再自带表格（否则又会出现两种 diff 外观）
    if (/<table/.test(vh) || /<table/.test(cf)) return false
    // 冲突弹窗真的按 diff 方向算（左 = 服务端，右 = 我的），而不是退回两段全文
    if (!/diffRows\(p\.serverContent, p\.localContent\)/.test(cf)) return false
    return /foldSame\(props\.rows/.test(dt)
  })()],

  /*
   * 【第六十二轮】"放弃我的修改"二段式的默认焦点必须真的落过去。
   *
   * 上一版模板里写了 `ref="cancelBtn"` 却没声明这个 ref —— Vue 把它当成未匹配的
   * 字符串 ref 静默忽略，于是 4.12「破坏性确认默认焦点在取消」从来没生效过。
   */
  ['P245 冲突确认步的「取消」有真实 ref 且被聚焦（4.12）', (() => {
    const cf = read('web/src/components/ConflictDialog.vue')
    if (!cf) return false
    if (!/const cancelBtn = ref<HTMLButtonElement \| null>\(null\)/.test(cf)) return false
    if (!cf.includes('cancelBtn.value?.focus()')) return false
    if (!/watch\(confirmingDrop/.test(cf)) return false
    return /ref="cancelBtn"/.test(cf)
  })()],

  /*
   * 【第六十三轮】补充的排版 / 行为偏好必须是「四件套」。
   *
   * 只进白名单 = 假设置：读写都成功、断言全绿、屏幕一像素不动
   * （`editor_font_size` 就这样躺了十几轮）。故这里逐条钉"四处都有"。
   */
  ['P246 段落间距 / 首行缩进是四件套（白名单 + 迁移 + 默认值 + 前端写入）', (() => {
    const ps = read('internal/services/prefStore.go')
    const mig = read('internal/db/migrations/010_reading_editor_prefs.sql')
    const tk = read('web/src/styles/tokens.css')
    const ty = read('web/src/state/typography.ts')
    if (!ps || !mig || !tk || !ty) return false
    for (const k of ['editor_paragraph_spacing', 'editor_first_line_indent']) {
      if (!ps.includes(`"${k}"`)) return false
      if (!mig.includes(`('${k}'`)) return false
    }
    if (!tk.includes('--ed-para-gap') || !tk.includes('--ed-first-indent')) return false
    if (!ty.includes("'--ed-para-gap'") || !ty.includes("'--ed-first-indent'")) return false
    // 默认 0：Ulysses 官方默认也是 0（多数人靠空行分段），不给人强加额外间距。
    return /--ed-para-gap: 0em/.test(tk)
  })()],

  ['P247 严格换行 / 行号 / 拼写检查真的接到编辑器与预览（不是白名单摆设）', (() => {
    const ps = read('internal/services/prefStore.go')
    const ed = read('web/src/views/NoteEditorView.vue')
    const pv = read('web/src/components/NotePreview.vue')
    const tk = read('web/src/state/typography.ts')
    if (!ps || !ed || !pv || !tk) return false
    for (const k of ['strict_line_breaks', 'show_line_numbers', 'spellcheck']) {
      if (!ps.includes(`"${k}"`)) return false
    }
    // 行号与拼写检查都要能在不重建编辑器的情况下切换 ⇒ Compartment + reconfigure
    if (!/lineNumbersCompartment\.of\(/.test(ed)) return false
    if (!/lineNumbersCompartment\.reconfigure\(/.test(ed)) return false
    if (!/spellcheckCompartment\.reconfigure\(/.test(ed)) return false
    // 预览读同一个键（而不是自己写死 breaks）
    return /getStrictBreaks\(\)/.test(pv)
  })()],

  /*
   * 【第六十三轮】diff 的展示方式。
   *
   * 结论是「单栏为默认、另给双栏切换」：单栏是 git 原生与 GitHub 默认视图，
   * 双栏是专业比对工具（Beyond Compare / Meld）与 GitHub 齿轮菜单里的等价项。
   * 判据钉"两种都在、默认单栏、表头语义由宿主给"，不钉像素。
   */
  ['P248 diff 单栏为默认、双栏可切换，表头语义由两个宿主各自给', (() => {
    const dt = read('web/src/components/DiffTable.vue')
    const vh = read('web/src/components/VersionHistoryDialog.vue')
    const cf = read('web/src/components/ConflictDialog.vue')
    const df = read('web/src/markdown/difflines.ts')
    if (!dt || !vh || !cf || !df) return false
    if (!/export function alignSplit/.test(df) || !/export function foldSplit/.test(df)) return false
    if (!/const mode = ref<DiffMode>\('unified'\)/.test(dt)) return false
    if (!dt.includes("'split'")) return false
    // 表头不得写死在组件里（写死会让另一个场景读到错的名字）
    if (!/leftLabel/.test(dt) || !/rightLabel/.test(dt)) return false
    if (!vh.includes(':left-label=') || !vh.includes(':right-label=')) return false
    return cf.includes('left-label="服务端最新"') && cf.includes('right-label="我的修改"')
  })()],

  /*
   * 【第六十三轮】出链/反链三个真实缺陷。
   *
   *   ① `COALESCE(n.uid,'')` 把悬空链接的 uid 抹成空串 ⇒ 前端按 uid 做 key 时
   *      所有悬空项撞到同一个键（Vue 重复 key、列表错位、点击无反应）。
   *   ② 同一目标在不同行链接多次会各列一条 ⇒ 面板答不出"我连到了几篇"。
   *   ③ 悬空项仍可点 ⇒ 跳到不存在的 uid。
   */
  ['P249 出链：保留悬空 uid、按目标去重、悬空不可点', (() => {
    const svc = read('internal/services/linkService.go')
    const ip = read('web/src/components/InfoPanel.vue')
    if (!svc || !ip) return false
    if (!svc.includes('COALESCE(n.uid, nl.target_uid)')) return false
    if (!/seen := map\[string\]bool\{\}/.test(svc)) return false
    // 前端 key 必须含行号：同一目标在极端情况下仍可能多行出现
    if (!/:key="`\$\{l\.uid \|\| 'dangling'\}:\$\{l\.line\}:\$\{i\}`"/.test(ip)) return false
    return ip.includes(':disabled="l.isDangling"')
  })()],

  ['P250 反链面板含「未链接的提及」区（对标 Obsidian Unlinked mentions）', (() => {
    const ip = read('web/src/components/InfoPanel.vue')
    const sh = read('shared/types.ts')
    if (!ip || !sh) return false
    if (!/interface MentionsResult/.test(sh) && !/MentionsResult/.test(sh)) return false
    if (!ip.includes('/mentions`')) return false
    if (!ip.includes('未链接的提及')) return false
    // 提及失败不得把已取到的反链一起带没（增强区独立 try/catch）
    return /catch \{\s*unlinked\.value = \[\]/.test(ip)
  })()],

  /*
   * 【第六十三轮】图谱：节点大小按连边数映射（Obsidian 官方口径
   * "Node size correlates with the number of incoming links"）。
   * 原来一律 24px，库一大就分不出枢纽与孤儿，而发现这两类正是图谱的用途。
   */
  ['P251 图谱节点大小按 degree 映射（枢纽 / 孤儿一眼可辨）', (() => {
    const gv = read('web/src/views/GraphView.vue')
    if (!gv) return false
    if (!gv.includes('degree?: number')) return false
    return /width: 'mapData\(degree,/.test(gv) && /height: 'mapData\(degree,/.test(gv)
  })()],

  /*
   * 【第六十三轮】图谱三个"看着能用、其实读不了"的缺陷。
   *
   *   ① 布局只按圆点直径算间距，不看标签宽度 ⇒ 标题两两叠字，一个都读不完整；
   *   ② 零连边的图用 cose 没有斥力可算 ⇒ 节点被挤成一条窄带；
   *   ③ 布局按"容器过渡中的小尺寸"铺开，之后 `resize()` 只改画布不改坐标
   *      ⇒ 整张图缩在左上角，右边大片空白。
   */
  ['P253 图谱布局把标签算进占位、零连边走网格、布局结束后重新取景', (() => {
    const gv = read('web/src/views/GraphView.vue')
    if (!gv) return false
    if (!/nodeDimensionsIncludeLabels: true/.test(gv)) return false
    if (!/edgeCount === 0/.test(gv)) return false
    if (!/one\('layoutstop'/.test(gv)) return false
    // 容器变化只在"用户没自己调过视口"时重新取景
    return /userMovedView/.test(gv) && /cy\.fit\(undefined, 48\)/.test(gv)
  })()],

  /*
   * 【第六十三轮】思维导图两个真实缺陷。
   *
   *   ① 宿主 div 在 `v-else` 分支里：切到该标签时它**这一帧才创建**，
   *      `onTab()` 同步调进来时 ref 还是 null ⇒ `doRenderMindmap()` 静默早退，
   *      第一次点永远是空白 ⇒ 必须先 `await nextTick()`。
   *   ② 切走时宿主被卸载、`mm` 实例却还在 ⇒ 再切回来 `if (mm) return` 早退，
   *      同样空白 ⇒ 离开该标签就销毁实例。
   */
  ['P252 思维导图：nextTick 后取宿主、离开标签销毁实例、传真 svg 而非 div', (() => {
    const ip = read('web/src/components/InfoPanel.vue')
    if (!ip) return false
    if (!/await nextTick\(\)/.test(ip)) return false
    if (!/if \(k !== 'mindmap'\) destroyMindmap\(\)/.test(ip)) return false
    /*
     * 传 div 给 `Markmap.create` 时，markmap 会把 `<g>` 直接挂到 div 下 ——
     * `<g>` 在 SVG 之外不渲染，于是 DOM 齐全、断言全过、屏幕一片空白。
     * 必须自己建 `<svg>`。
     */
    if (!/createElementNS\('http:\/\/www\.w3\.org\/2000\/svg', 'svg'\)/.test(ip)) return false
    // 反向断言必须先剥注释：本轮的解释性注释里就写着那行旧写法。
    const code = ip.replace(/\/\*[\s\S]*?\*\//g, '').replace(/<!--[\s\S]*?-->/g, '')
    if (/as unknown as SVGElement/.test(code)) return false
    // 正文变了要重画（面板常驻，导图不能停在打开那一刻）
    return /props\.content/.test(ip) && /mmTimer/.test(ip)
  })()],
)

let fail = 0

for (const [name, ok] of checks) {
  console.log(`${ok ? 'PASS' : 'FAIL'}  ${name}`)
  if (!ok) fail++
}
console.log(`\nP 组：${checks.length - fail}/${checks.length} 通过`)
process.exit(fail === 0 ? 0 : 1)
