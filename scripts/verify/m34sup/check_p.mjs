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
/** 【第六十七轮】属性面板：本轮四处修复里有两处落在它身上。 */
const PP = 'web/src/components/PropertyPanel.vue'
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
    // paper 的身份靠 :root 里的正文色钉住。
    //
    // 【第七十一轮】正文色回到 #37352f：paper 改为锚定 Notion 浅色（它的正文
    // 就是 #37352f），第六十五轮那版手调暖纸（#33312c）连同"与 sand 几乎同色"
    // 的问题一起被替换。判据钉的仍是"这一块就是 paper"这个事实，标志值随设计走
    // —— 换了值不同批改判据，就是永远假红。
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
  ['P33 列表两行式（标题/时间一行、摘要一行），右列右对齐且标签不显示', (() => {
    // 第六十九轮把列表重做成"两行两列"（Obsidian / Notion / Apple Notes 口径），
    // 旧的"标题|摘要|时间 横向挤一行"正是用户说"丑"的根因。判据钉 grid 结构：
    // 左列吃剩余宽、右列右对齐，标签在列表态不显示（密度优先）。
    const s = read('web/src/components/NoteCard.vue') || ''
    const i = s.indexOf('.card-list .card-main {')
    if (i < 0) return false
    const body = s.slice(i, s.indexOf('}', i))
    if (!/grid-template-columns:\s*minmax\(0, 1fr\)\s+auto/.test(body)) return false
    if (!body.includes('grid-template-areas:')) return false
    if (!/head meta/.test(body) || !/excerpt meta/.test(body)) return false
    const mi = s.indexOf('.card-list .card-meta {')
    if (mi < 0) return false
    const mbody = s.slice(mi, s.indexOf('}', mi))
    if (!/grid-area:\s*meta/.test(mbody) || !/justify-self:\s*end/.test(mbody)) return false
    // 列表态不显示标签（变长内容会让右列逐行参差，行业里默认关）
    const ti = s.indexOf('.card-list .card-tag {')
    if (ti < 0) return false
    return /display:\s*none/.test(s.slice(ti, s.indexOf('}', ti)))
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
                                 has(SHELL, 'width: min(var(--narrow-width), calc(100% - var(--rail-shift, 0px)))') &&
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
  /*
   * 【第十一轮】P78 语义反转：标签 = **扁平的多对多集合**，不分层级。
   *
   * 旧判据钉的是 `toggleTagExpand`（标签树折叠）。用户实测指出「标签没有
   * 层级，却配了折叠全部 / 展开全部」是语义错误；后端 `tags.name` 也从来
   * 只存完整字符串、不解析 `/`。现在反向钉死：扁平列表 + 限量渲染，
   * 且不许再出现拆树 / 标签展开折叠 / 标签区 role="tree"。
   */
  ['P78 标签为扁平列表（无层级树 / 无展开折叠）', (() => {
    const s = (read(SIDE) || '')
      .replace(/\/\*[\s\S]*?\*\//g, '')
      .replace(/<!--[\s\S]*?-->/g, '')
    if (!s.includes('interface FlatTag')) return false
    if (!s.includes('const flatTags = computed<FlatTag[]>')) return false
    if (!/TAG_COLLAPSED_LIMIT\s*=\s*8/.test(s)) return false
    // 反向：不许按 / 拆树，也不许保留任何标签展开/折叠入口
    if (/\.name\.split\('\/'\)/.test(s)) return false
    if (/toggleTagExpand|expandAllTags|collapseAllTags|tagExpanded|openBulkMenu\('tag'/.test(s)) return false
    if (/role="tree" aria-label="标签树"/.test(s)) return false
    return s.includes('role="list" aria-label="标签"')
  })()],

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
  // 4.11：版本历史顶部保留策略提示 + 恢复二次确认。
  //
  // 【第 32 轮 · 同批反转】原来这条钉的是**字面量**「保留最近 30 个版本」——
  // 它恰好把"写死 30"这个缺陷钉成了正确行为。用户可以在设置里把上限改成 200、
  // 去重改成 0，那句提示却不动，属于"界面描述一个不存在的配置"。
  // 现在钉的是**绑定关系**：模板渲染 `retainText`，且该 computed 读三个真实偏好。
  ['P106 版本历史保留策略提示按配置渲染（不写死 30）', (() => {
    const p = 'web/src/components/VersionHistoryDialog.vue'
    if (!has(p, '{{ retainText }}')) return false
    if (!hasntCode(p, '保留最近 30 个版本')) return false
    const s = read(p) || ''
    return s.includes('/api/preferences') &&
      s.includes('history_max_versions') &&
      s.includes('history_retain_days') &&
      s.includes('history_dedup_minutes')
  })()],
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
  ['P123 设置页九分类（数据栏已删，预览版新增「关于」）', (() => {
    const s = read('web/src/components/SettingsDialog.vue') || ''
    const i = s.indexOf('const CATEGORIES')
    if (i < 0) return false
    // 注意从 `= [` 起切：类型标注 `{ id: string; label: string }[]` 里也有 `]`，
    // 直接用 indexOf(']') 会在类型处截断，数出 0 个分类（假 FAIL）。
    const eq = s.indexOf('= [', i)
    if (eq < 0) return false
    const body = s.slice(eq, s.indexOf(']', eq))
    // 【第 30 轮】预览版发布新增「关于」分类（展示 /api/version 的版本号），
    // 8 → 9。这条判据真正要守的是「数据栏已删且不许回潮」，不是一个永恒数字。
    const n = (body.match(/\{ id: '/g) || []).length
    return n === 9 && body.includes("{ id: 'about'") && !body.includes("{ id: 'data'")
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
    // 【第四十一轮 · 判据换锚】渲染行的别名由 `n.` 变成 `row.note.`；
    // 【第七十一轮 · 换回去】按月分组删除后，模板重新直接 `v-for="n in items"`。
    if (!list.includes(':daily-date="dailyMode ? n.dailyDate')) return false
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
    // 【第七十七轮】两枚并列图标按钮合成**一枚分体按钮**（M3 split button），
    // 故 `v-if="!noCreateEntry"` 只该有一处（守卫外层容器），主段与尾段都在里面。
    // 同批反转：旧口径"有 2 处 v-if"判红，新增"分体结构存在"判红。
    const hits = v.match(/v-if="!noCreateEntry"/g) || []
    if (hits.length !== 1) return false
    if (!v.includes('class="list-new-split"')) return false
    if (!v.includes('class="list-icon-btn list-new"')) return false
    if (!v.includes('class="list-new-caret"')) return false
    // 反向：并列的「从模板」按钮不许回来（那不是合并）
    if (/class="list-icon-btn list-tpl"/.test(v)) return false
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
  ['P170 每日笔记：平铺时间线 + 往年今天（与「全部笔记」同构）', (() => {
    const v = V39(LIST)
    if (v === null) return false
    // ① 卡片直接 v-for items，不再经过 listRows 分组（同构 = 同一段渲染代码）
    if (!/v-for="n in items"/.test(v)) return false
    if (v.includes('const listRows = computed')) return false
    // ② 往年今天仍在（Day One "On This Day" 口径，这是每日笔记真正的"回顾"）
    if (!v.includes('onThisDayRows')) return false
    if (!v.includes('daily-otd')) return false
    // ③ 反向：月标题 / 折叠这一层必须整体消失（模板与计算属性都不许留）
    return !/daily-month/.test(v) && !/collapsedMonths/.test(v)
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

  // 折叠某个分组：**保留卡片 DOM，只打 hidden**。
  //
  // 旧实现 `if (collapsed) continue` = 折叠时销毁该月全部卡片、展开时重建。三年的
  // 日记（1000+ 篇）连续点几个月标题，每次都要新建/销毁上千个组件实例，还会让
  // 图片重新解码。改成数组稳定 + `display:none` 后，Vue 只做一次 class patch。
  //
  // 【第六十五轮】分组回到**月一层**（第六十四轮的年 → 月两级已被用户否掉，
  // 见 P254 / P256）。不变式与第六十四轮之前完全一致：折叠只打 `hidden`，
  // 不增删行；但 `hidden` 的唯一来源改回"该月的 key 在 `collapsedMonths` 里"，
  // 故 `hiddenByYear` / `monthCollapsed` / `.list-row-hidden` 三串都已不存在
  // —— 留着就是断言一个被替换掉的实现（P155–P164 同批作废的同一处理方式）。
  //
  // 断言要**成对**：只断言"有 hidden 字段"不够 —— 必须同时确认旧的 `continue`
  // 剔行已经不在了，否则两套逻辑并存（数组仍在变长变短）等于没修。
  // 【第七十一轮 · 反向判据】"月标题 + 折叠"这一层被整体删除，本判据改成
  // **不许回潮**：模板按钮、折叠状态、hidden 类、行类型、CSS 全都不许留。
  //
  // 为什么不再要求"保留 DOM 只打 hidden"：那套优化是为折叠服务的（折叠 = 收起
  // 一个月的卡片，销毁 DOM 会连滚动位置与多选状态一起丢）。折叠本身没了，
  // `hidden` 行也就无从谈起 —— 留着它反而是"折叠还在"的证据。
  ['P186 每日笔记折叠层已整体移除（反向判据：不许回潮）', (() => {
    const v = V39(LIST)
    if (v === null) return false
    if (/daily-month/.test(v)) return false
    if (/collapsedMonths|toggleMonth/.test(v)) return false
    if (/list-card-hidden/.test(v)) return false
    if (/DailyListRow/.test(v)) return false
    if (/if \(collapsed\)\s*continue/.test(v)) return false
    // 正向：平铺渲染 + 卡片自带日期，两者缺一不可（否则"删干净"会变成"没接上"）
    return /v-for="n in items"/.test(v) && /:daily-date="dailyMode \? n\.dailyDate/.test(v)
  })()],

  // 【第七十一轮 · 反转】每日笔记的回顾结构从"按月分组 + 折叠"改成**平铺时间线**
  // （行业口径见 NoteListView 顶部注释：Obsidian / Logseq / Roam 都不折叠，
  // Day One 只提供 On This Day）。本判据钉三件事：
  //   ① 反向：`collapsedYears` / `toggleYear` / `.daily-year` / `--daily-year-h`
  //      与整套月折叠机制都不许留（防两套并存、防悄悄回潮）；
  //   ② 滚动容器恢复常规纵向内边距 —— 第六十四轮把它归零是为了吸顶标题不漏缝，
  //      现在**没有任何吸顶元素**，再用"padding 归零 + 首尾 margin 补位"只是让
  //      同一件事有两处真源；
  //   ③ 往日今天仍在（那是每日笔记真正的回顾能力）。
  //
  // 几何断言由 `acc-ui27` 在真实浏览器里量（卡片平铺、无月标题、往年今天可点）。
  ['P254 每日笔记：无吸顶/折叠层，列表容器恢复常规内边距', (() => {
    const v = V39(LIST)
    if (v === null) return false
    // ① 反向：折叠 / 吸顶那一层的任何残留都算失败
    if (v.includes('collapsedYears')) return false
    if (v.includes('toggleYear')) return false
    if (/--daily-year-h/.test(v)) return false
    if (/\.daily-year/.test(v)) return false
    if (/\.daily-month/.test(v)) return false
    // ② 滚动容器恢复常规 padding（用 `block()` 取规则块体：块内注释很长，
    //    「选择器后 N 字符内必须出现」这种窗口断言会因注释变长而假红）
    const body = block(LIST, '\n.list-body {')
    if (!/padding: var\(--sp-3\) var\(--sp-4\);/.test(body)) return false
    if (/padding: 0 var\(--sp-4\);/.test(body)) return false
    // ③ 往年今天仍在
    return v.includes('daily-otd')
  })()],

  // 【第七十一轮】用户真正担心过的问题：**跨年后月份标题会重复**。
  //
  // 第六十五轮的办法是"只在跨年时加年份"（`multiYear`，被推翻：游标分页会在滚到
  // 底时改写**已渲染**的标题），第六十六轮改成"标题恒带年份"。第七十一轮更进一步
  // —— **把分组标题整个删掉**：日期改由卡片自己带（`daily-date`），于是"哪一年"
  // 由每一张卡片回答，不再存在"标题需要跨年判定"这个问题。
  // 判据因此要钉的是：分组机制的痕迹（multiYear / yearLabel / collapsed）全无，
  // 且卡片确实拿到日期。
  ['P256 每日笔记：日期由卡片自带（不再有按窗口改写的分组标题）', (() => {
    const v = V39(LIST)
    if (v === null) return false
    if (/multiYear/.test(v)) return false
    if (/yearLabel/.test(v)) return false
    if (/collapsed/.test(v)) return false
    // 卡片通过 `daily-date` 拿到映射日期（只在这一栏传，其他视图传空串）
    return /:daily-date="dailyMode \? n\.dailyDate \?\? '' : ''"/.test(v)
  })()],

  // 【第六十四轮】图谱"点了就是几个点、看不出有什么用" + "当前笔记恒灰点不了"。
  //
  // 两条都是**可发现性**缺陷，判据必须钉住成因而不是现象：
  //   · 中心只取自 URL ⇒ 从侧栏进图谱时 `centerUid` 恒为空 ⇒ 按钮永远 disabled。
  //     修法是补"最近查看"这个缺省来源（Obsidian 的 Local graph 随当前活动笔记）。
  //   · 没有悬停高亮 ⇒ 一屏几十个节点时"这条线连到谁"根本追不出来，图就退化成
  //     一堆点。这是图谱的主要读法，必须存在。
  ['P255 图谱：当前笔记有可用的中心 + 悬停高亮邻域 + 顶部说清在看什么', (() => {
    const g = V39('web/src/views/GraphView.vue')
    if (g === null) return false
    // ① 中心不再只认 URL：URL 的 focus 优先，回退到最近查看
    if (!/const focusFromUrl = typeof route\.query\.focus/.test(g)) return false
    if (!/recentNotes\.value\[0\]\?\.uid/.test(g)) return false
    if (/^const centerUid = typeof route\.query\.focus/m.test(g)) return false
    // ② 悬停高亮邻域：整体压暗 + 邻域提亮，且用 rAF 合并连发
    if (!/mouseover', 'node'/.test(g)) return false
    if (!/closedNeighborhood\(\)/.test(g)) return false
    if (!/scheduleHover/.test(g)) return false
    // ③ 顶部统计：规模与稀疏度（孤立数兼作待整理指标）
    if (!/statIsolated/.test(g)) return false
    if (!/悬停看关联 · 点击打开/.test(g)) return false
    // ④ 「隐藏孤立」是查看开关不是范围切换：过滤发生在渲染层，后端契约不变
    return /if \(hideIsolated\.value && \(n\.degree \?\? 0\) === 0\) continue/.test(g)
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
    // 【第十七轮】沉浸按钮多了 side-zen 类（抽屉档常驻入口）。形态判据按前缀
    // 匹配，不把类名顺序钉死；同时确认这条"所有档位常驻"的规则确实存在。
    if (!/class="side-collapse side-collapse-focus(?:\s+[\w-]+)*"/.test(sd)) return false
    if (!/\.side-head \.side-zen \{/.test(sd)) return false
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
    // 【第十七轮】沉浸按钮多了 side-zen 类（抽屉档常驻入口）。形态判据按前缀
    // 匹配，不把类名顺序钉死；同时确认这条"所有档位常驻"的规则确实存在。
    if (!/class="side-collapse side-collapse-focus(?:\s+[\w-]+)*"/.test(sd)) return false
    if (!/\.side-head \.side-zen \{/.test(sd)) return false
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
  //   ② 【第十轮 · 性能改写】常态与 hover 是**同一张 34×48 页签**，差别
  //      只在 `clip-path: inset(0 28px 0 0)` ↔ `inset(0 0 0 0)`：视觉上仍是
  //      "常态只露 6px 的竖条、hover 长出带图标的浅底方块"，但宽度不再被
  //      动画。原 6↔34 的 `width` 过渡是布局属性，hover 一次就逐帧重排
  //      （CDP A/B/C 实测 LayoutCount 16 → 2）。两个 inset 缺一不可：
  //      `none ↔ inset()` 按 css-masking-1 取离散值，会瞬跳。
  //      右缘圆角 10。**不许圆角 50%**（圆 = FAB 语汇，第 52 轮已被否）。
  //   ③ 反向钉死：`backdrop-filter`（玻璃）、`conic-gradient` / `@property
  //      --rail-spin`（弧光）、`::before` / `::after`（辉光）、`gnote-rail-*`
  //      keyframes、`rail-sheen`、`shell-rail-pill` / `shell-rail-grip` 类名 ——
  //      全部不许回来；外加"过渡清单里不许出现布局属性"（全站见 P318）。
  //      少一条判断，下一轮就会"顺手加回来"。
  ['P194 沉浸把手=恒定宽度 clip-path 页签（PanelLeftOpen；无布局属性过渡/玻璃/弧光/辉光）', (() => {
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

    // ③ 常态：宽度**恒定 34px**，靠 `clip-path` 只露出左边 6px。
    //    【第十轮 · 性能审查】淘汰 `width: 6px ↔ 34px` 的布局属性过渡：
    //    hover 一次就逐帧重排（CDP A/B/C 实测 LayoutCount 16 → 2）。
    //    现在两端都写 `inset()`（可插值、只重绘），宽高圆角一次定死。
    //    两个 inset 缺一不可：`none ↔ inset()` 按 css-masking-1 取离散值。
    const ti = sh.indexOf('\n.shell-rail-tab {')
    if (ti < 0) return false
    const tab = sh.slice(ti, sh.indexOf('\n}', ti))
    if (!/width:\s*34px/.test(tab)) return false
    if (!/height:\s*48px/.test(tab)) return false
    if (!/border-radius:\s*0 10px 10px 0/.test(tab)) return false
    if (!/clip-path:\s*inset\(0 28px 0 0\)/.test(tab)) return false
    if (!/background:\s*color-mix\(in srgb, var\(--c-muted\) 30%/.test(tab)) return false
    const transAt = tab.indexOf('transition:')
    if (transAt < 0) return false
    // 反向护栏：过渡清单里一个布局属性都不许有；`clip-path` 必须在列。
    const trans = tab.slice(transAt)
    if (/\b(width|height|margin|padding|top|left|right|bottom|border-radius)\b/.test(trans)) return false
    if (!/clip-path/.test(trans)) return false
    // 反向：本体上不许有模糊 / 渐变
    if (/backdrop-filter/.test(tab)) return false
    if (/gradient/.test(tab)) return false

    // ④ hover：只把裁剪放开到全宽（绘制层），盒模型一个字节不改
    const hIdx = sh.indexOf('.shell-rail:hover .shell-rail-tab,')
    if (hIdx < 0) return false
    const hover = sh.slice(hIdx, sh.indexOf('\n}', hIdx))
    if (!/clip-path:\s*inset\(0 0 0 0\)/.test(hover)) return false
    if (!/background:\s*var\(--c-surface\)/.test(hover)) return false
    if (!/inset 0 0 0 1px var\(--c-border\)/.test(hover)) return false
    // 【第 30 轮】阴影已收口到 --shadow-* 令牌（深色族由 :root.dark 覆盖）。
    // 判据跟着形态走：要求用令牌，而不是要求把 rgba 写死在 hover 块里。
    if (!/var\(--shadow-1\)/.test(hover)) return false
    // 反向：hover 终态不许再改宽度 / 圆角（那会把布局属性带回过渡链）
    if (/\b(width|border-radius)\s*:/.test(hover)) return false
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
  ['P205 移动端状态行：预览中 / 编辑中 / 保存态 / 字数', (() => {
    const ed = V39(ED)
    if (ed === null) return false
    if (!/class="ed-meta"/.test(ed)) return false
    /*
     * 【第七十轮】状态行文案随第六十八→六十九轮回退一起反转：预览态**不再**
     * 标"只读"（行业口径：预览只改变正文形态，属性照常可编辑），只标模式。
     * 反向钉死旧文案不回归 —— "预览 · 只读"是那一轮误判的化石。
     */
    if (!/预览中/.test(ed) || !/编辑中/.test(ed)) return false
    if (/预览 · 只读/.test(ed)) return false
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
    // 纯色 alpha 填充（合成器一次全屏 blend，最便宜）。第七十七轮起颜色收口到
    // `--scrim-soft` 令牌：全站遮罩色只在 tokens.css 定义一处，这里钉"读令牌"，
    // 反向钉"不许再出现写死的百分比"。
    if (!/background:\s*var\(--scrim-soft/.test(mask)) return false
    if (/background:\s*rgb\(0 0 0/.test(mask)) return false
    // 反向：全屏模糊是移动端抽屉卡顿的头号原因，行业一律不用
    if (/backdrop-filter/.test(mask)) return false
    if (/filter:\s*blur/.test(mask)) return false
    // 几何与层级：必须是 fixed 全屏浮层，且由独立一档的 --z-scrim 控制
    // （旧写法 `calc(--z-drawer - 1)` 与底栏同值，同值只按 DOM 顺序决胜负）。
    if (!/position:\s*fixed/.test(mask)) return false
    if (!/z-index:\s*var\(--z-scrim/.test(mask)) return false
    if (/calc\(var\(--z-drawer/.test(mask)) return false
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
   * ☆ Markdown 语法矩阵：1.2 的「例外语法清单」七项 + 「明确不使用」七项。
   *
   * 这两张表是第 1 章的硬约定：前者缺一项 = 功能没做完；后者多一项 =
   * 正文纯净性被破坏。判据落在单测上，而不是源码 grep —— 源码里写着
   * `md.use(mark)` 并不代表 `==x==` 真有输出。
   */
  ['P231 语法矩阵判据存在且覆盖七项例外 + 七项禁令', (() => {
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

  ['P239 折叠只在"侧栏占位档"生效（桌面 ∨ 平板横屏 fixed）+ 回桌面收抽屉', (() => {
    const s = V39('web/src/components/AppShell.vue')
    if (s === null) return false
    // 【第十七轮】判据从"只在桌面档"改成"只在侧栏确实占位的档位"。
    // CSS 在 840–1080px 且 pinned 时同样显示折叠按钮并提供 56px flex-basis 规则；
    // 旧判据把"点了折叠只改 localStorage、恢复宽度才渲染"的假功能钉成了规范。
    // 现在按钮可见性与状态判据必须同源：sidebarDocked。
    if (!/const sidebarDocked = computed\(/.test(s)) return false
    if (!/desktopNow\.value \|\| \(tabletLandscapeNow\.value && pinned\.value\)/.test(s)) return false
    if (!/const collapsedNow = computed\(\(\) => collapsed\.value && sidebarDocked\.value\)/.test(s)) return false
    if (!/:collapsed="collapsedNow"/.test(s)) return false
    if (!/'shell-collapsed': collapsedNow/.test(s)) return false
    // 反向：不许再把裸 collapsed 传给导航（那正是"抽屉里只剩图标"的来源）
    if (/:collapsed="collapsed"/.test(s)) return false
    // 反向：抽屉档（<840px 或未 fixed 的平板）绝不能因 collapsed 偏好而折叠
    if (!/tabletLandscapeNow\.value = window\.matchMedia\(/.test(s)) return false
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
   * 【第十三轮】窄宽宽度**新增独立设置**（editor_narrow_width，640–960）。
   *
   * 设置里删掉四档不是"功能变少"，是"同一件事不再有两个真源"：原来设置写
   * `--content-max-width`，按钮却按硬编码 800 判断是否窄栏，两者能同时成立
   * 且互相拆台。判据盯的是"只剩一条链路"，不是某个档位值。
   *
   * 第十三轮新增：窄宽宽度（editor_narrow_width）是**独立偏好**，控制窄宽模式
   * 下正文列有多宽（--narrow-width），由设置窗体调整。工具栏按钮仍写
   * editor_line_width（当前模式：窄宽值或 100%），两者分工不同。
   */
  ['P243 行宽单入口：设置无档位，工具栏按钮写同一偏好并持久化', (() => {
    const rawSet = read('web/src/components/SettingsDialog.vue')
    const ed = V39(ED)
    const ty = read('web/src/state/typography.ts')
    const pref = read('internal/services/prefStore.go')
    if (!rawSet || ed === null || !ty || !pref) return false
    const set = rawSet.replace(/<!--[\s\S]*?-->/g, '').replace(/\/\*[\s\S]*?\*\//g, '')
    if (set.includes("putPref('editor_line_width'")) return false
    if (/const LINE_WIDTHS = \[/.test(set)) return false
    // 按钮：写同一个偏好 + 走同一写入点 + 初值来自本地镜像（不再写死 false）
    if (!/editor_line_width: next/.test(ed)) return false
    if (!ed.includes('applyLineWidth(next)')) return false
    if (/const previewWide = ref\(false\)/.test(ed)) return false
    if (!/ref\(initialLineWidth\(\) === '100%'\)/.test(ed)) return false
    // 阈值改用 narrowWidth ref（初始值来自 initialNarrowWidth，不再硬编码 800）
    if (!/const narrowWidth = ref\(initialNarrowWidth\(\)\)/.test(ed)) return false
    if (!ed.includes('syncNarrowWidth')) return false
    // 窄宽宽度设置：设置窗体有 putPref('editor_narrow_width') + prefStore 有白名单
    if (!set.includes("putPref('editor_narrow_width'")) return false
    if (!pref.includes('"editor_narrow_width"')) return false
    // typography 导出窄宽常量与写入点
    return ty.includes('export const NARROW_WIDTH_MIN') && ty.includes('export function initialNarrowWidth')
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
  ['P248 diff 单栏为默认、双栏可切换，且视图模式由**宿主**持有（换版本不重置）', (() => {
    const dt = read('web/src/components/DiffTable.vue')
    const vh = read('web/src/components/VersionHistoryDialog.vue')
    const cf = read('web/src/components/ConflictDialog.vue')
    const df = read('web/src/markdown/difflines.ts')
    if (!dt || !vh || !cf || !df) return false
    if (!/export function alignSplit/.test(df) || !/export function foldSplit/.test(df)) return false
    /*
     * 【第七十四轮 · 判据反转】原来钉的是 `const mode = ref<DiffMode>('unified')`
     * —— 即"模式是本组件的局部状态"。那恰恰是缺陷本身：换一个版本时
     * `diffLoading` 会走 `v-if` 分支把 `DiffTable` 卸载，局部状态随之归零，
     * 用户切好的双栏在"点下一个版本"的瞬间被打回单栏。
     *
     * 现在钉的是**状态归属**：默认单栏 + `defineModel`（宿主可接管）+ 对话框
     * 自己持有 `diffMode` 并 `v-model:mode` 绑定 + **加载中不得卸载表格**。
     * 反向那条最关键：只要还有 `v-if="diffLoading"` 包着表格，缺陷就会复活。
     */
    if (!/const mode = defineModel<DiffMode>\('mode', \{ default: 'unified' \}\)/.test(dt)) return false
    if (!dt.includes("'split'")) return false
    // 表头不得写死在组件里（写死会让另一个场景读到错的名字）
    if (!/leftLabel/.test(dt) || !/rightLabel/.test(dt)) return false
    if (!vh.includes(':left-label=') || !vh.includes(':right-label=')) return false
    if (!/const diffMode = ref<'unified' \| 'split'>\('unified'\)/.test(vh)) return false
    if (!/v-model:mode="diffMode"/.test(vh)) return false
    if (/v-if="diffLoading"/.test(vh)) return false
    // 加载态下沉到表格内部：工具栏（模式开关）始终在
    if (!/:loading="diffLoading"/.test(vh) || !/dt-loading/.test(dt)) return false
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

  /*
   * 【第六十六轮】用户报"⋯ → 导出 ▸ 子菜单被屏幕截断，hover 上去什么都没有"。
   *
   * 根因不是翻转判定，是**裁剪**：`.ctx` 为"菜单比视口高时能滚"设了
   * `max-height + overflow-y: auto`，而按规范**一个轴不是 visible 时另一轴会被
   * 计算成 auto** —— 于是绝对定位的子菜单作为它的后代，整个落在 padding box 之外，
   * 一个像素都不显示。加多少翻转判定都救不回来（越界判定的前提是先能看见）。
   *
   * 修法（与 Radix / floating-ui 同路）：滚动只留给内层 `.ctx-body`，子菜单升级为
   * 它的**兄弟**并 `position: fixed`，坐标由锚点行的 `getBoundingClientRect()` 实算。
   * 判据钉这套机制，不钉像素。
   */
  ['P257 ⋯ 子菜单不被滚动容器裁剪（父级不滚、子级 fixed + 实算坐标）', (() => {
    const CM = 'web/src/components/ContextMenu.vue'
    const cm = read(CM)
    if (!cm) return false
    // 断言的对象是**规则本身**，注释里出现这些词不算数，先剥掉
    const strip = (s) => s.replace(/\/\*[\s\S]*?\*\//g, '')
    const ctx = strip(block(CM, '\n.ctx {'))
    // ① 根因必须消失：`.ctx` 自己既不是滚动容器，也没有高度上限
    if (/overflow/.test(ctx)) return false
    if (/max-height/.test(ctx)) return false
    // ② 滚动与高度上限搬到内层
    const body = strip(block(CM, '\n.ctx-body {'))
    if (!/overflow-y: auto/.test(body)) return false
    if (!/max-height/.test(body)) return false
    // ③ 子菜单：fixed + 实算坐标；不许再用相对父级的 `left: 100%`
    const sub = strip(block(CM, '\n.ctx-sub {'))
    if (!/position: fixed/.test(sub)) return false
    if (/left: 100%/.test(sub)) return false
    if (!/r\.right \+ GAP/.test(cm)) return false
    if (!/subAnchor/.test(cm)) return false
    // ④ 父菜单滚动时子菜单坐标失效，必须收起
    return /@scroll\.passive="closeSub"/.test(cm) && /function closeSub/.test(cm)
  })()],

  /*
   * 【第六十六轮】看板拖拽两个缺陷（实测发现，都是"看起来能用"的那种）：
   *   ① **状态被取反**：`onDragUp` 造了一个 `{ ...d.task, status: target }` 传进去，
   *      而 `toggleTask` 内部又算 `t.status === 0 ? 1 : 0` ⇒ "拖到已完成"发出的是
   *      `status: 0`。服务端幂等回 200、toast 照弹「已完成」，卡片纹丝不动 ——
   *      拖拽从来没生效过，且没有任何报错。
   *   ② **跨列拖放是假动作**：列 = 分组维度（标签），可改的只有状态；拖进别的列
   *      会真的改状态，然后卡片跳回自己那一列。分组维度不可写时不接受拖放。
   */
  ['P258 看板拖拽：目标状态显式传入、只在本列内成立', (() => {
    const tv = read('web/src/views/TasksView.vue')
    if (!tv) return false
    // 反向断言先剥注释：本轮的解释性注释里就写着那行旧写法
    const code = tv.replace(/\/\*[\s\S]*?\*\//g, '')
    // ① 拖拽只传**原任务 + 显式目标**
    if (!/await toggleTask\(d\.task, target === 1 \? 1 : 0\)/.test(code)) return false
    // ② 传"改过 status 的副本"这条路径不许回来（就是它导致取反）
    if (/\{ \.\.\.d\.task, status: target \}/.test(code)) return false
    // ③ toggleTask 接受显式目标，写回原对象
    if (!/const target: 0 \| 1 = next \?\? \(t\.status === 0 \? 1 : 0\)/.test(code)) return false
    if (!/status: target,/.test(code)) return false
    if (!/\bt\.status = target\b/.test(code)) return false
    // ④ 放置区只认本列（`d.col` 是 pointerdown 时记下的起始列）
    if (!/closest\('\.tv-col'\) === d\.col/.test(code)) return false
    return /const col = /.test(code) && /\.closest\('\.tv-col'\) \?\? null/.test(code)
  })()],

  /*
   * 【第六十六轮】状态栏「字符 · 词」两件事：
   *   ① 口径错：`[\p{L}\p{N}]+` 把一整段中文算 1 个词（"今天天气不错" = 1）；
   *      MS Word / WPS 的「字数」是 CJK 一字一词。
   *   ② 实现慢：三种写法实测 80 万字符 —— 单条正则 48ms、exec 逐字 + replace
   *      129ms、码点单趟 11.7ms。慢在"正则扫全串"和"建等长临时串"上。
   */
  ['P259 状态栏字数：CJK 逐字 + 单趟码点扫描（无逐字 exec、无临时串）', (() => {
    const ed = read('web/src/views/NoteEditorView.vue')
    if (!ed) return false
    if (!/function scanText\(s: string\): \{ chars: number; words: number \}/.test(ed)) return false
    if (!/stats\.value = scanText\(t\)/.test(ed)) return false
    const code = ed.replace(/\/\*[\s\S]*?\*\//g, '')
    // 反向：逐字 exec 与"把 CJK 换成空格建临时串"都不许回来
    if (/CJK_RE\.exec/.test(code)) return false
    if (/s\.replace\(CJK_RE/.test(code)) return false
    // CJK 区间判定 + 非 CJK 的字母数字兜底（\p{L}\p{N} 只逐字问一次）
    if (!/cp >= 0x4e00 && cp <= 0x9fff/.test(code)) return false
    if (!/WORD_ONE_RE\.test/.test(code)) return false
    // 连续西文串只记一次（否则 "hello" = 5 词）
    return /if \(!inRun\) \{/.test(code)
  })()],

  // ── 第六十七轮：工具栏浮层 / 属性面板与第二栏联动 / 封面文件按钮 ────────
  /*
   * 【第六十七轮 · 最值钱的一条】"看起来什么都没发生"是**浮层类**缺陷的默认形态。
   *
   * 工具栏「⋯」从上线起就没生效过：`.tb-menu` 有 168×84 的真实宽高、z-index:30、
   * DOM 齐全，但 `document.elementFromPoint(菜单中心)` 命中的是 `.cm-line`。
   * 根因不是 z-index 数值不够，是**层叠上下文**：AppShell 为右缘 rail 补偿给
   * `.tb-row` 加了 `transform`，而 `transform !== none` 会创建层叠上下文 ⇒
   * 菜单的 z-index 只在 `.tb-row` 内部成立，对外整体退化成 `auto`，被 DOM 在后的
   * `.cm-editor` 盖住。跟第六十六轮导出子菜单的 `overflow` 是同一家族：
   * **浮层能不能被看见取决于祖先，而不是它自己的 z-index**。
   *
   * 所以修法是给 `.toolbar` 自己建立层叠上下文（`position: relative` +
   * `z-index`），让 z-index 的比较发生在 `.toolbar` 与 `.cm-editor` 这一层。
   * 判据钉的正是这两个声明 —— 删掉任一条，菜单会重新被盖住，而单测/构建全绿。
   */
  ['P260 工具栏「⋯」浮层：`.toolbar` 自建层叠上下文（position+z-index，非 only .tb-menu 的 z-index）', (() => {
    const tb = block('web/src/views/NoteEditorView.vue', '.toolbar {')
    if (!tb) return false
    if (!/position:\s*relative/.test(tb)) return false
    if (!/z-index:\s*20/.test(tb)) return false
    // 菜单自己的 z-index 还在（同一层叠上下文内部仍要压过工具栏内的相邻元素）
    const menu = block('web/src/views/NoteEditorView.vue', '.tb-menu {')
    return /z-index:\s*30/.test(menu)
  })()],

  /*
   * 属性面板改的元数据（图标 / 封面 / 别名…）**既不显示在正文也不显示在标题**，
   * 而 `adoptBaseline()` 只看正文与标题 ⇒ 它把 `dirty` 抹回 false ⇒ 1.5s 自动
   * 保存定时器照常触发，但 `doSave` 见 `dirty === false` 早退 ⇒ **这一发永远
   * 发不出去**。表现就是"清除图标点了没反应、刷新页面图标还在"。
   * 基线快照必须带上 metadata 的规范化键（排序后 JSON），否则漏掉一整类改动。
   */
  ['P261 保存基线含 metadata：`adoptBaseline` 同时比对正文 / 标题 / metaKey', (() => {
    const ed = read('web/src/views/NoteEditorView.vue')
    if (!ed) return false
    const code = ed.replace(/\/\*[\s\S]*?\*\//g, '')
    // 快照类型带 meta 字段
    if (!/let lastSubmitted:\s*\{[^}]*meta:\s*string/.test(code)) return false
    // 两个入口都算得出来
    if (!/function currentMetaKey\(\): string/.test(code)) return false
    if (!/function metaKeyOf\(/.test(code)) return false
    // doSaveOnce 里的 sent 快照带 meta，成功后比对的三个条件齐全
    if (!/const sent = \{ content: currentText\(\), title: title\.value, meta: metaKeyOf\(sentMeta\) \}/.test(code)) return false
    if (!/currentMetaKey\(\) === sent\.meta/.test(code)) return false
    // 真正抹 dirty 的那一处（adoptBaseline）也要带
    const i = code.indexOf('function adoptBaseline(')
    if (i < 0) return false
    const body = code.slice(i, i + 900)
    return /currentMetaKey\(\) === lastSubmitted\.meta/.test(body)
  })()],

  /*
   * `savingInFlight = run.finally(() => { if (savingInFlight === run) … })`——
   * 比较的是「原 promise」与「`.finally()` 的产物」，两个对象恒不相等 ⇒ 一旦
   * 赋值就**永久残留**。为 null 之后 `doSave` 才会新建飞行；残留时它在
   * "已有飞行"分支里合并请求，第二次 PUT 就被静默并掉了（正是"清除图标只
   * 清掉面板选中态、服务端不变"的直接成因）。
   *
   * 正解：把 `.finally()` 的产物先存进变量，闭包里比较它自己。
   */
  ['P262 `savingInFlight` 自清：闭包比较的是 `tracked` 而不是原始 promise', (() => {
    const ed = read('web/src/views/NoteEditorView.vue')
    if (!ed) return false
    const code = ed.replace(/\/\*[\s\S]*?\*\//g, '')
    if (!/let tracked: Promise<void>/.test(code)) return false
    if (!/if \(savingInFlight === tracked\) savingInFlight = null/.test(code)) return false
    // 反向：比较原始 promise 的旧写法不许回来
    return !/savingInFlight === run/.test(code)
  })()],

  /*
   * 第二栏是「某个集合的投影」：集合变了而投影不动，用户只会认为操作没生效并
   * 重复操作。用户报的就是这件事 —— 改笔记本 / 标签 / 图标后"必须刷新页面"。
   *
   * 两类事件分开：`gnote:notes-changed`（左栏计数脏了，接收方合并 120ms 重拉
   * 两棵树）与 `gnote:note-props`（**这一篇的哪一面变了**，第二栏就地改）。
   * 载荷是判别联合 `meta | folder | tags`，三种代价不同：meta 零请求、
   * folder/tags 能判定则零请求、判不准才问服务端一次。
   *
   * 【真缺陷】`stillInScope` 的标签分支曾写成 `if (d.kind !== 'folder') return true` ——
   * 与本意「除 folder 外一律不管」正好反过来，把 `kind === 'tags'` 的载荷本身
   * 也挡在门外 ⇒ 标签视图里摘掉当前标签永远返回 true，卡片不移除。
   * 这一类"守卫条件写反"任何类型检查都发现不了（`true` 是合法返回值），
   * 只能靠判据钉住那个常量。
   */
  ['P263 属性变更广播 `gnote:note-props`（判别联合）+ 第二栏三态就地更新，且标签分支守卫不写反', (() => {
    const ed = read('web/src/views/NoteEditorView.vue')
    const list = read('web/src/views/NoteListView.vue')
    if (!ed || !list) return false
    if (!/new CustomEvent\('gnote:note-props'/.test(ed)) return false
    // 三种 kind 的发送点齐（meta 在保存成功后、folder / tags 在各自端点回调里）
    if (!/notifyNoteProps\(\{ uid: target, kind: 'meta'/.test(ed)) return false
    if (!/notifyNoteProps\(\{ uid: uid\.value, kind: 'folder', folderId \}\)/.test(ed)) return false
    if (!/notifyNoteProps\(\{ uid: uid\.value, kind: 'tags', tags:/.test(ed)) return false
    // 列表侧：订阅 + 退订成对（只 add 不 remove = 离开视图后仍收到广播）
    if (!/addEventListener\('gnote:note-props', onNoteProps\)/.test(list)) return false
    if (!/removeEventListener\('gnote:note-props', onNoteProps\)/.test(list)) return false
    // 三态函数
    if (!/function stillInScope\(d: NotePropsDetail\): boolean \| null/.test(list)) return false
    // 标签分支的守卫必须是 'tags'（写反成 'folder' 就是本轮那个 bug：
    // `if (d.kind !== 'folder') return true` 会把 tags 载荷本身挡在门外）
    const gi = list.indexOf("if (d.kind !== 'tags') return true")
    if (gi < 0) return false
    const seg = list.slice(gi, gi + 900)
    // 空标签集是确定性情形，不许退化成 null 去问服务端
    return /if \(ids\.size === 0\) return false/.test(seg)
  })()],

  /*
   * 封面「选择文件」的终局形态：**原生控件退出视觉层**。
   *
   * 【第七十四轮反转】上一版钉的是 `::file-selector-button` 的样式（当时的理由
   * 是对的：那个灰块由伪元素画，只给外层 input 设 border 完全无效）。但修好之后
   * 界面上仍留着一块不受控的东西 —— input 自带的那句「未选择任何文件」是 **UA
   * 文案**，不跟主题、不能本地化、和旁边自绘的按钮不是一个世界。
   *
   * 行业口径（Notion / Craft / Obsidian）都是一个按钮触发、选完立刻看到预览：
   * 反馈由缩略图承担，比一行文件名更好。故 input **视觉与键盘序列双隐藏**
   * （`opacity:0` + `pointer-events:none` + `tabindex="-1"`，键盘可达性交给自绘
   * 按钮），脚本里 `pickCover()` 去点它。反向钉死旧形态不许回来。
   */
  ['P264 封面：原生 file input 退出视觉层，由自绘按钮触发', (() => {
    const s = read(PP)
    if (!s) return false
    const tpl = s.replace(/<!--[\s\S]*?-->/g, '')
    if (!/class="pp-file"/.test(tpl)) return false
    // 键盘序列也得退出去，否则 Tab 会先停在一个看不见的控件上
    if (!/class="pp-file"[\s\S]{0,220}tabindex="-1"/.test(tpl)) return false
    const outer = block(PP, '.pp-file {')
    if (!outer) return false
    if (!/opacity:\s*0/.test(outer)) return false
    if (!/pointer-events:\s*none/.test(outer)) return false
    if (!/width:\s*1px/.test(outer) || !/height:\s*1px/.test(outer)) return false
    // 触发按钮：自绘 + 绑定 pickCover
    if (!/class="pp-btn"[\s\S]{0,220}@click="pickCover"/.test(tpl)) return false
    // 脚本侧：pickCover 真去点那枚 input（不是只改了文案）
    const pi = s.indexOf('function pickCover()')
    if (pi < 0) return false
    if (!/fileInput\.value\?\.click\(\)/.test(s.slice(pi, pi + 260))) return false
    // 反向：旧形态（把样式写在伪元素上）不许回来
    return hasntCode(PP, '::file-selector-button')
  })()],

  // ── 第六十八轮：预览只读 / 面包屑 / 封面四处 / 看板 / PDF 书签 / 双链 ────
  /*
   * 用户原话："笔记预览模式下，是只读的，不允许执行属性面板的修改操作。"
   *
   * 旧代码的只读口径只有一条来源：`readOnly`（回收站）。预览模式下属性面板
   * 全部可编辑 —— 改一个图标就会把只读视图里的笔记保存掉，而用户此时**以为**
   * 自己在看书。
   *
   * 判据钉的是"模式参与判定"这个事实，而不是某个具体按钮的 disabled：
   * 只要 `panelReadOnly` 的表达式里少了 `mode === 'preview'`，这一整类就回来了。
   */
  /*
   * 【第六十九轮修订】预览态**恢复可改属性** —— 用户上一轮"预览只读"的决策被
   * 本人否决：行业惯例（Notion / Obsidian 阅读态）允许改属性，属性面板在预览态
   * 与编辑态同权。故 `panelReadOnly` 只由 `readOnly`（回收站）决定，`mode` 不再
   * 参与。只读文案只剩"回收站"一种来源。
   *
   * 【第七十轮审计】"可编辑→只读→可编辑"两次往返留下的冗余已清：
   * `readOnlyHint` prop 链（双来源时期"文案由持有上下文的一方给"）已删除，
   * 文案固定写在 PropertyPanel 里。反向钉死它不回归 —— 来源唯一后
   * prop 化文案是纯冗余（传的永远是同一个常量）。
   */
  ['P265 预览态属性面板可改（只读仅回收站），`mode` 不参与只读判定', (() => {
    const ed = read(ED)
    const pp = read('web/src/components/PropertyPanel.vue')
    if (!ed || !pp) return false
    // mode 不得参与只读：预览态必须可改属性（行业口径）
    if (!/const panelReadOnly = computed\(\(\) => readOnly\.value\)/.test(ed)) {
      return false
    }
    // 必须真的接到属性面板上（算了不用 = 什么也没发生）
    if (!/:read-only="panelReadOnly"/.test(ed)) return false
    // 只读文案只剩回收站一种来源
    if (!/此笔记在回收站中，属性只读/.test(pp)) return false
    if (/预览中为只读/.test(ed) || /预览中为只读/.test(pp)) return false
    // 冗余不回归：readOnlyHint prop 链（双只读来源的残迹）不得复活。
    // 断言钉**代码形态**而非裸词 —— 注释里合法地提到这个旧 prop 名（审计说明），
    // 裸词匹配会把注释也判进去（与 P272 同类假红，第七十轮实测）。
    if (/readOnlyHint\??\s*:/.test(ed) || /readOnlyHint\??\s*:/.test(pp)) return false
    if (/:read-only-hint=/.test(ed) || /props\.readOnlyHint/.test(pp)) return false
    return true
  })()],

  /*
   * 用户原话："改完笔记本，第二栏同步了，但标题左边的归属没变，必须刷新网页。"
   *
   * `crumbs` 只在换篇时 `loadCrumbs()` 拉一次；`onFolderChanged` 是移动成功的
   * 回调，它此前只广播了「左栏计数脏了」，没人重拉路径 ⇒ 面包屑停在旧文件夹上。
   */
  ['P266 移动笔记后重拉面包屑（`onFolderChanged` 内调 `loadCrumbs`）', (() => {
    const ed = read(ED)
    if (!ed) return false
    const i = ed.indexOf('function onFolderChanged(')
    if (i < 0) return false
    const body = ed.slice(i, ed.indexOf('\n}', i))
    if (!/void loadCrumbs\(\)/.test(body)) return false
    // 不 await：装饰性信息不能拖住移动的成功反馈
    return !/await loadCrumbs\(\)/.test(body)
  })()],

  /*
   * 封面口径 —— 本轮"上传了封面但卡片不显示"的根因。
   *
   * 属性面板存的是**整条路径** `/api/attachments/<uid>/content`，卡片却按
   * "cover 就是 uid" 拼 URL ⇒ `/api/attachments//api/attachments/<uid>/content/content`，
   * 必然 404，而 `<img>` 静默空白、控制台一个字都没有。
   *
   * 现在只有一个解析口径（`metadata/cover.ts`），两侧都调它；写入侧存 uid。
   */
  ['P267 封面口径唯一：存 uid、两侧都走 `coverUrl()`，历史整条路径也能读', (() => {
    const cov = read('web/src/metadata/cover.ts')
    const pp = read(PP)
    const card = read('web/src/components/NoteCard.vue')
    if (!cov || !pp || !card) return false
    if (!/export function coverUid/.test(cov) || !/export function coverUrl/.test(cov)) return false
    // 历史形态兼容：解析器必须认 `/api/attachments/` 这个前缀
    if (!cov.includes("const ATTACHMENT_PREFIX = '/api/attachments/'")) return false
    // 两侧都用同一口径
    if (!/import \{ coverUid, coverUrl \} from '\.\.\/metadata\/cover'/.test(pp)) return false
    if (!/coverUrl\(coverRaw\.value\)/.test(pp)) return false
    if (!/from '\.\.\/metadata\/cover'/.test(card)) return false
    if (!/coverUrl\(props\.note\.cover\)/.test(card)) return false
    // 写入侧存 uid（存路径就是本轮的 bug 源头）
    if (!/next\['cover'\] = json\.data\.uid/.test(pp)) return false
    // 反向：卡片里不许再有手拼 URL
    const cardCode = card.replace(/\/\*[\s\S]*?\*\//g, '').replace(/<!--[\s\S]*?-->/g, '')
    return !/`\/api\/attachments\/\$\{/.test(cardCode)
  })()],

  /*
   * 用户原话："点移除后属性和列表都移除了，但附件没移除、依然占用。"
   *
   * 必须做成**一个端点**：判"正文里是否还引用这张图"只有服务端能判（前端拿到
   * 的是可能未保存的正文）。两件事分头请求会停在"封面没了附件还在"或更糟的
   * "附件没了正文 404"。
   */
  ['P268 移除封面走 `DELETE /api/notes/:uid/cover`，服务端判正文后才释放附件', (() => {
    const rt = read('internal/routes/router.go')
    const h = read('internal/handlers/noteHandler.go')
    const svc = read('internal/services/coverService.go')
    if (!rt || !h || !svc) return false
    if (!rt.includes('notes.DELETE("/:uid/cover", noteH.RemoveCover)')) return false
    if (!/func \(h \*NoteHandler\) RemoveCover/.test(h)) return false
    if (!/func RemoveNoteCover/.test(svc)) return false
    // 释放附件必须挂在"全库都不再引用该 uid"这个判定之后。
    // 【第十七轮 · A3/A7】谓词从"本笔记 content"升级为全库 content + metadata 判定
    // （只查本笔记会误删别的笔记仍在用的图），且旁路 metadata 写必须递增 version，
    // 否则跨设备会被 PUT 静默覆盖。
    // 【第二十六轮】统一改用「现行正文 / 封面」谓词：历史版本引用只阻止物理
    // 删除（filterOrphanVictims），不该让"封面已移除"的附件永远挂着 note_id、
    // 界面还写"已被笔记引用"。反向钉死旧的含版本总数函数不得回来。
    if (!/currentAttachmentRefNote\(ctx, d, coverUID\)/.test(svc)) return false
    if (!/id == 0/.test(svc)) return false
    const bareSvc = svc.replace(/\/\*[\s\S]*?\*\//g, '').replace(/^\s*\/\/.*$/gm, '')
    if (/CountAttachmentRefsWithVersions/.test(bareSvc)) return false
    if (!/MarkOrphan\(ctx, d, coverUID, now\)/.test(svc)) return false
    if (!/version = version \+ 1/.test(svc)) return false
    // 幂等：没有 cover 键时直接返回，不报错（连点两次不该看到红字）
    if (!/if !has \{\s*\n\s*return nil/.test(svc)) return false
    // 前端移除按钮走这个端点，而不是本地删 metadata
    const pp = read(PP)
    return !!pp && /api\.del<\{ metadata\?: Record<string, unknown> \}>\(`\/api\/notes\/\$\{props\.uid\}\/cover`\)/.test(pp)
  })()],

  /*
   * 用户原话："重新上传同样的封面图片，附件里会存两次。请问这对吗？"—— 不对。
   *
   * 旧的 sha256 去重只复用了**磁盘文件**，数据库照样每次 INSERT 一行。去重范围
   * 必须限定**同一篇笔记**（全库复用会在删附件时牵动别人的 note_id），且导入
   * 路径（WantedUID 非空）要跳过。
   */
  ['P269 同篇同内容的上传复用同一行（导入路径跳过），磁盘文件共享', (() => {
    const svc = read('internal/services/attachmentService.go')
    if (!svc) return false
    if (!/FROM attachments WHERE note_id = \? AND sha256 = \? ORDER BY id LIMIT 1/.test(svc)) return false
    // 导入路径必须跳过（否则正文里的 attachments/<uid> 会指向另一条记录）
    if (!/if p\.WantedUID == "" \{/.test(svc)) return false
    return /noteUID := p\.NoteUID/.test(svc)
  })()],

  /*
   * 用户原话："这个图片上传没有尺寸要求吗？"
   *
   * 50 MB 以内的 PNG 可以声明 30000×30000，解码要 3.6 GB ⇒ 服务端 OOM、
   * 浏览器静默不显示。`image.DecodeConfig` 只解析头部（512 字节足够）。
   *
   * 行业口径一致是"按显示尺寸留余量"（Notion 1500 / Twitter 1200 /
   * WordPress 2560），本项目取 1600 压缩、12000 硬上限；前半段在浏览器做
   * （canvas 能解 WebP/AVIF，服务端标准库不能）。
   */
  ['P270 封面尺寸：前端压到 1600 + 服务端 12000 硬上限（解压炸弹）', (() => {
    const svc = read('internal/services/attachmentService.go')
    const pp = read(PP)
    if (!svc || !pp) return false
    if (!/const MaxImageSide = 12000/.test(svc)) return false
    if (!/image\.DecodeConfig\(bytes\.NewReader\(head\)\)/.test(svc)) return false
    // 三个解码器只为 DecodeConfig 注册（WebP/AVIF 读不出就放行）
    for (const d of ['image/gif', 'image/jpeg', 'image/png']) {
      if (!svc.includes(`_ "${d}"`)) return false
    }
    if (!/w > MaxImageSide \|\| h > MaxImageSide/.test(svc)) return false
    // 前端：先压再传 + 提示里写清口径
    if (!/const COVER_MAX_SIDE = 1600/.test(pp)) return false
    if (!/const COVER_HARD_SIDE = 12000/.test(pp)) return false
    if (!/async function shrinkCover\(/.test(pp)) return false
    return /createImageBitmap\(/.test(pp) && /单边不超过/.test(pp)
  })()],

  /*
   * 用户原话：导出的 PDF "没有带书签，效果和商业的文档类软件相差了点"。
   *
   * `go-pdf/fpdf` **本身支持**大纲（`Bookmark` + 写文件时自动生成 `/Outlines`
   * 与 `/PageMode /UseOutlines`），我们此前一次都没调用过 —— 不是库的能力边界，
   * 是遗漏。层级必须钳住跳级：`putbookmarks` 用 `lru[level-1]` 找父节点。
   */
  ['P271 导出 PDF 带大纲（`Bookmark` 逐级下降，产物真有 /Outlines）', (() => {
    const b = read('internal/services/pdfBuilder.go')
    const t = read('internal/services/pdf_test.go')
    if (!b || !t) return false
    if (!/func \(d \*pdfDoc\) bookmark\(text string, lvl int\)/.test(b)) return false
    if (!/d\.pdf\.Bookmark\(text, level, d\.pdf\.GetY\(\)\)/.test(b)) return false
    // 跳级钳制 + 首条强制顶层
    if (!/if level > d\.bmLevel\+1 \{/.test(b)) return false
    if (!/if d\.bmCount == 0 \|\| level < 0 \{/.test(b)) return false
    // 标题与文档标题都要进大纲
    if (!/d\.bookmark\(text, lvl\)/.test(b)) return false
    if (!/d\.bookmark\(d\.title, 1\)/.test(b)) return false
    // 判据要钉产物字节，而不是"我们调用过"
    return t.includes('/Outlines') && t.includes('/UseOutlines')
  })()],

  /*
   * 用户原话："方案书说是 `[笔记标题](/note/<uid>)`，但 uid 怎么获得？"
   * 以及"打一个 `[` 有提示，打两个 `[[` 什么提示框都没有"（第六十九轮合并
   * source 后**依然没好**）。
   *
   * 第七十轮定位到真正根因（读 @codemirror/autocomplete 源码）：
   *   · validFor 命中 ⇒ 不重查 source，而是拿旧候选按 doc.slice(from,to) 就地
   *     模糊过滤 —— 旧 validFor `^\[{0,2}` 容得下 `[`，过滤词变成 `[` ⇒ 候选全灭；
   *   · wiki 分支 from 落在 `[[` 之前 ⇒ 过滤词自带 `[[`，新候选也留不下。
   * 修法：from 落在开括号**之后**（apply 只写闭括号一侧）+ **不给 validFor**
   * （每次按键重查服务端，满足"部分文字继续检索"）+ `filter: false`（候选是
   * 服务端检索排序的产物，不再让 CM 二次模糊过滤误杀别名命中）。
   */
  ['P272 `[[`/`[` 共用同一补全源：from 过括号后、无 validFor、filter:false、走服务端检索', (() => {
    const cRaw = read('web/src/editor/completion.ts')
    if (!cRaw) return false
    // 反向断言必须先剥注释：文件头注释里**引用**了旧写法
    // （`旧实现的 validFor: /^\[{0,2}…$/`）作为根因说明，不剥就会假红。
    const c = cRaw.replace(/\/\/[^\n]*/g, '')
    // 同一个 source 内部按方括号个数分支，不再有独立的 wikiSource
    if (/const wikiSource: CompletionSource/.test(c)) return false
    if (!/const linkSource: CompletionSource = \(ctx: CompletionContext\) =>/.test(c)) return false
    // 匹配 `[[` 与 `[`（1~2 个方括号）
    if (!c.includes('/\\[{1,2}([^\\[\\]|\\n]{0,60})$')) return false
    if (!/const wiki = m\.text\.startsWith\('\[\['\)/.test(c)) return false
    // 产物：wiki 插 标题]]（与留下的 `[[` 合成 [[标题]]），显式插 标题](/note/<uid>)
    if (!c.includes('apply: wiki ? `${it.title}]]` : `${it.title}](/note/${it.uid})`')) return false
    // 死因判据（反向钉死）：旧 validFor 容得下 `[`，第二个 `[` 让旧候选被 `[` 滤光
    if (c.includes('validFor: /^\\[{0,2}')) return false
    // from 必须落在开括号之后（过滤/替换范围不含方括号）+ 不做 CM 二次过滤
    if (!c.includes('const from = m.from + open')) return false
    if (!/filter: false/.test(c)) return false
    // 服务端检索（不再拉最近 50 篇本地过滤）
    if (!/const url = `\/api\/notes\/suggest\?limit=/.test(c)) return false
    if (!/export function scoreTitle\(title: string, q: string\): number/.test(c)) return false
    // 顺序：slash、mention、link
    return /return \[slashSource, mentionSource, linkSource\]/.test(c)
  })()],

  /*
   * 双链要能在笔记间"穿行"。站内 `<a href="/note/uid">` 若交给浏览器，就是
   * **整页刷新**：白屏一闪、阅读位置丢失、面板状态归零 —— 每次穿行都刷页面，
   * 双链就等于没法用。预览态必须拦下来走路由。
   */
  ['P273 预览态站内链接走路由跳转（挂载 / 卸载成对，不整页刷新）', (() => {
    const a = read('web/src/markdown/anchor.ts')
    const pv = read('web/src/components/NotePreview.vue')
    if (!a || !pv) return false
    if (!/export function attachInternalNoteLinks\(/.test(a)) return false
    if (!/if \(!href\.startsWith\('\/note\/'\)\) return/.test(a)) return false
    if (!/e\.preventDefault\(\)/.test(a)) return false
    if (!pv.includes("import { attachInternalAnchor, attachInternalNoteLinks }")) return false
    if (!/detachNoteLinks = attachInternalNoteLinks\(root, openNoteByUid, onWikiMissing\)/.test(pv)) return false
    // 挂载与卸载必须成对（只 add 不 remove 会随组件销毁留下监听器）
    if (!/detachNoteLinks\?\.\(\)/.test(pv)) return false
    return /void router\.push\(`\/note\/\$\{uid\}`\)/.test(pv)
  })()],

  /*
   * 用户原话："看板只使用了一个窄列，右侧大片区域空白。"
   *
   * 根因不是布局算错，是列宽被写死：`flex: 0 0 260px` 让 260px 成为**固定宽度**
   * 而不是最小舒适宽度，一列时就是一根窄柱贴左。改成 `flex: 1 1 260px` 后
   * 一列铺满、多列按比例分（Trello / Notion 同款）。
   *
   * 另一半是"任务与看板是什么关系"：它们是同一批数据的两种视图，界面上必须
   * 说出来；而只有「未分类」一列是**分组为空**时的正确行为（Notion board 同样
   * 只有 "No value"），缺的是一句解释。
   */
  ['P274 看板列宽等分（flex: 1 1 0 + min-width 240px）+ 说明「两种视图」+ 单列提示', (() => {
    const tv = read('web/src/views/TasksView.vue')
    if (!tv) return false
    const col = block('web/src/views/TasksView.vue', '.tv-col {')
    if (!col) return false
    /*
     * 【第七十六轮】基准从 `260px` 改为 `0`。
     *
     * `flex: 1 1 260px` 的基准是**内容偏好宽度**：于是同一块板上内容多的列分到
     * 277px、只有两张卡的列只剩 203px，一行列宽参差。行业口径（Trello / Notion /
     * Linear）一致是**等宽列** —— 基准设 0，剩余空间纯均分，可读下限由
     * `min-width` 兜住。判据随设计同批反转：旧的两个写法都进反向断言。
     */
    if (!/flex:\s*1 1 0;/.test(col)) return false
    if (!/min-width:\s*240px/.test(col)) return false
    // 反向：固定宽与"按内容加权"两种旧写法都不许回来（先剥注释）
    const code = tv.replace(/\/\*[\s\S]*?\*\//g, '')
    if (/flex:\s*0 0 260px/.test(code)) return false
    if (/flex:\s*1 1 260px/.test(code)) return false
    // 两种视图的关系要写在界面上
    if (!/const singleUntagged = computed/.test(code)) return false
    const tpl = tv.replace(/<!--[\s\S]*?-->/g, '')
    if (!/class="tv-sub"/.test(tpl)) return false
    return /v-if="singleUntagged"/.test(tpl) && /tv-banner-soft/.test(tpl)
  })()],

  /*
   * 第六十九轮 · 双链对齐行业标准：`[[标题]]` 成为主语（Obsidian / Roam /
   * Logseq / Bear / Notion / Typora / Joplin 的通行语法）。服务端要能解析、
   * 按标题/别名解析成 uid、悬空留占位、改名跟随改写引用。
   */
  ['P275 服务端 wiki 链接：解析 + 占位 uid 恒存 + 改名跟随 + 按标题回填', (() => {
    const svc = read('internal/services/linkService.go')
    if (!svc) return false
    // 解析 `[[标题]]` / `[[标题|显示]]`
    if (!/var noteWikiRe = regexp\.MustCompile\(/.test(svc)) return false
    // 占位 uid：已解析也不覆盖，解析结果只落 target_note_id（改名跟随的前提）
    if (!/uid := wikiPlaceholderUID\(title\)/.test(svc)) return false
    if (/uid = targetUID/.test(svc)) return false
    // 改名跟随 + 按标题回填
    if (!/func RewriteWikiLinks\(ctx context\.Context, conn \*sql\.Conn, noteID int64, oldTitle, newTitle, now string\) error/.test(svc)) return false
    if (!/func BackfillByTitle\(ctx context\.Context, conn \*sql\.Conn, noteID int64, title string\) error/.test(svc)) return false
    if (!/func replaceWikiTitle\(content, oldTitle, newTitle string\) string/.test(svc)) return false
    // 改名只认 target_uid LIKE 'wiki:%'（显式链接带真 uid，不受牵连）
    if (!svc.includes('target_uid LIKE ?')) return false
    return svc.includes('wikiUIDPrefix+"%"')
  })()],

  /*
   * 补全必须走服务端（全库检索），预览渲染需要批量把标题解析成 uid。
   * 两个端点缺一不可：前者修"第 51 篇之后搜不到"，后者是"渲染是同步的、
   * 标题→uid 只有服务端知道"的解法。
   */
  ['P276 `suggest` + `resolve-titles` 端点：补全全库检索、渲染批量解析标题', (() => {
    const svc = read('internal/services/suggestService.go')
    const h = read('internal/handlers/noteHandler.go')
    const rt = read('internal/routes/router.go')
    if (!svc || !h || !rt) return false
    if (!/func SuggestNotes\(ctx context\.Context, d \*sql\.DB, q string, limit int\)/.test(svc)) return false
    if (!/func ResolveTitles\(ctx context\.Context, d \*sql\.DB, titles \[\]string\)/.test(svc)) return false
    // 别名整词命中（`go` 不得命中 `django`）
    if (!svc.includes("instr(' ' || lower(aliases) || ' ', ' ' || ? || ' ')")) return false
    if (!/func \(h \*NoteHandler\) Suggest\(/.test(h)) return false
    if (!/func \(h \*NoteHandler\) ResolveTitles\(/.test(h)) return false
    if (!rt.includes('notes.GET("/suggest", noteH.Suggest)')) return false
    return rt.includes('notes.POST("/resolve-titles", noteH.ResolveTitles)')
  })()],

  /*
   * 前端渲染：markdown-it 出占位 `<a data-wiki-title>`，hydrate 批量回填 href；
   * 编辑器里给 `[[ ]]` 着色（Obsidian / Logseq 实时预览同款）。
   */
  ['P277 前端 wiki 渲染：inline 规则 + hydrate 批量回填 + 编辑器着色', (() => {
    const w = read('web/src/markdown/wiki.ts')
    const wl = read('web/src/markdown/wikiLink.ts')
    const pl = read('web/src/markdown/pipeline.ts')
    const wh = read('web/src/editor/wikiHighlight.ts')
    const ed = read(ED)
    if (!w || !wl || !pl || !wh || !ed) return false
    if (!/export function wikiLinkPlugin\(md: MarkdownInstance\)/.test(w)) return false
    if (!/md\.inline\.ruler\.before\('link', WIKI_TOKEN, wikiRule\)/.test(w)) return false
    if (!w.includes('data-wiki-title=')) return false
    if (!/export async function hydrateWikiLinks\(root: HTMLElement\)/.test(wl)) return false
    if (!wl.includes("'/api/notes/resolve-titles'")) return false
    // 渲染管线与编辑器都挂上了
    if (!pl.includes('wikiLinkPlugin(md)')) return false
    if (!/export function wikiHighlight\(\): Extension/.test(wh)) return false
    return /wikiHighlight\(\)/.test(ed)
  })()],

  /*
   * 封面删除后本篇附件统计必须即时刷新 —— 用户报的"删除封面后必须刷新网页"。
   * 移除路径服务端可能**不**释放附件（正文仍引用），前端猜不出，重拉才是真相。
   */
  ['P278 移除封面后重拉本篇附件列表（不再靠刷新页面）', (() => {
    const pp = read(PP)
    if (!pp) return false
    const i = pp.indexOf('async function clearCover')
    if (i < 0) return false
    const body = pp.slice(i, pp.indexOf('\n  }', i) < 0 ? i + 900 : pp.indexOf('\n}', i))
    return /void loadRefs\(\)/.test(body) && /api\.del<\{ metadata\?: Record<string, unknown> \}>\(`\/api\/notes\/\$\{props\.uid\}\/cover`\)/.test(body)
  })()],

  /*
   * 预览态 `[[标题]]` 解析后要能点（走路由），悬空的要有提示（虚线 + 说明），
   * 而不是"点了毫无反应"被读成功能坏了。
   */
  ['P279 预览态 hydrate 回填 wiki href + 悬空链接可解释', (() => {
    const pv = read('web/src/components/NotePreview.vue')
    const a = read('web/src/markdown/anchor.ts')
    if (!pv || !a) return false
    if (!pv.includes('void hydrateWikiLinks(root)')) return false
    if (!/function onWikiMissing\(title: string\)/.test(pv)) return false
    // 悬空链接：点击被接住，给出说明而不是静默
    if (!a.includes("closest?.('a.wiki-missing')")) return false
    if (!/onMissing\?\.\(/.test(a)) return false
    return pv.includes("detachNoteLinks = attachInternalNoteLinks(root, openNoteByUid, onWikiMissing)")
  })()],

  // 【第七十一轮 · 真缺陷】第一栏「标签管理」的篇数不随打标签实时变化。
  //
  // 用户的描述里藏着根因线索："点一下全部笔记再回来就好了"。右侧主区用
  // `<KeepAlive :max="2">` 缓存路由视图（保留草稿 / 滚动 / 光标），回到同一视图
  // **不会重新挂载** —— 只有 `onMounted` 取数的页面就永远停在上一次的结果上；
  // 而"绕一圈"会把缓存挤掉，再回来是真挂载，于是看起来"绕一下才同步"。
  //
  // 判据钉两件事：① 五个管理视图都走 `useViewRefresh`（它同时挂 onMounted 与
  // onActivated）；② 反向 —— 标签管理不许再把 `onMounted(load)` 当作唯一入口。
  ['P280 管理视图激活即重取（KeepAlive 缓存不许让数据停在打开时）', (() => {
    const comp = read('web/src/composables/useViewRefresh.ts')
    if (comp === null) return false
    if (!/onActivated\(/.test(comp)) return false
    if (!/onMounted\(/.test(comp)) return false
    for (const v of ['TagsView', 'TemplatesView', 'AttachmentsView', 'TrashView', 'TasksView']) {
      const s = read(`web/src/views/${v}.vue`)
      if (s === null) return false
      if (!/useViewRefresh\(/.test(s)) return false
    }
    const tags = read('web/src/views/TagsView.vue') || ''
    if (/onMounted\(\(\) => \{\s*void load\(\)/.test(tags)) return false
    // 标签管理还要订阅数据变更：本页可见时，第二栏的批量打标也要让篇数动
    if (!tags.includes("addEventListener('gnote:notes-changed'")) return false
    return /useViewRefresh\(\(reason\) => load\(reason === 'activate'\)\)/.test(tags)
  })()],

  // 【第七十一轮 · 真缺陷】六套主题里有五套的 `--c-hover` 是**实色**，其中
  // sand / midnight / espresso 与 `--c-surface-2` **完全同值**（比值 1.00）：
  // 侧栏行、列表行悬停时屏幕上没有任何变化。paper 早就是半透明（压在任一表面
  // 都是同幅度加深），但没推广到其余五套。
  //
  // 判据只钉**结构性成因**（半透明 + 不与表面同值 + active 比 hover 重），
  // 不钉具体色值 —— 具体比值由 `tmp/c71-theme-audit.mjs` 逐对实算把关。
  ['P281 六套主题：hover/active 为半透明且不得与次级表面同值', (() => {
    const sels = [
      '\n:root {',
      ":root[data-theme='graphite'] {",
      ":root[data-theme='sand'] {",
      ":root[data-theme='graphite-dark'] {",
      ":root[data-theme='midnight'] {",
      ":root[data-theme='espresso'] {",
    ]
    for (const sel of sels) {
      // 先剥注释：块内的说明文字里出现 `--c-hover` 字样会被裸词匹配误判
      const b = block(TOK, sel).replace(/\/\*[\s\S]*?\*\//g, '')
      if (!b) return false
      const val = (name) => (b.match(new RegExp(`--c-${name}:\\s*([^;]+);`)) ?? [])[1]?.trim() ?? ''
      const hover = val('hover')
      const active = val('active')
      const s2 = val('surface-2')
      if (!s2) return false
      // ① 必须半透明：实色只能对着某一个表面调，换到 surface-2 上就失效
      if (!/^rgb\([^)]*\/\s*[\d.]+%\)$/.test(hover)) return false
      if (!/^rgb\([^)]*\/\s*[\d.]+%\)$/.test(active)) return false
      // ② 反向：不许与次级表面同值（历史上三套完全相等 ⇒ 悬停无反馈）
      if (hover === s2 || active === s2) return false
      // ③ active 必须比 hover 更重（透明度更大），否则"当前位置"和"指针在这"分不出
      const alpha = (v) => Number((v.match(/\/\s*([\d.]+)%/) ?? [])[1] ?? 0)
      if (!(alpha(active) > alpha(hover))) return false
    }
    return true
  })()],

  /*
   * 【第七十二轮 · 真缺陷】把一篇笔记"移动到另一个文件夹"之后，**第一栏的文件夹
   * 篇数**与**第三栏标题左边的归属**都停在旧值上，必须刷新整页。
   *
   * 用户补了一条极有价值的对照实验：从第二栏勾选后批量移动，第一栏的篇数**会**
   * 变（因为列表的 `reload()` 里顺手广播了 `gnote:notes-changed`），但标题归属
   * 仍然不变。两条路径各缺一半 —— 说明问题从来不是"服务端没存"，而是**通知没发**：
   *
   *   · 编辑器 ⋯ 菜单的"移动到…"（`onEdPick`）只 `load()` + `loadCrumbs()`，
   *     一个事件都不发 ⇒ 左栏篇数、第二栏列表都不动；
   *   · 第二栏的移动只发 `gnote:notes-changed`（只有左栏在听）⇒ 编辑器不知道
   *     自己正在显示的那篇换了文件夹。
   *
   * 所以判据不是"某处加了 dispatch"，而是**三条路径都收口到同一个出口**，且
   * 编辑器**双向**都能同步（自己改 → 通知别人；别人改 → 自己收到）。反向那条
   * （不许再出现"loadCrumbs 之后直接 return"）是关键：只加正向，下次仍会漏。
   */
  ['P282 移动笔记：三条路径都收口到 onFolderChanged，编辑器双向同步归属', (() => {
    const ed = read('web/src/views/NoteEditorView.vue')
    const lv = read('web/src/views/NoteListView.vue')
    if (!ed || !lv) return false

    // ① 编辑器 ⋯ 菜单的移动分支：必须调用 onFolderChanged（不再自己拼一套）
    const pickAt = ed.indexOf('async function onEdPick(')
    if (pickAt < 0) return false
    const pick = ed.slice(pickAt)
    const brAt = pick.indexOf("if (edPickerKind.value === 'move')")
    if (brAt < 0) return false
    const branch = pick.slice(brAt, pick.indexOf('\n    }', brAt))
    if (!branch.includes('onFolderChanged(folderId)')) return false
    // 反向：不许回到"只重拉自己"的旧写法（那时面包屑靠 loadCrumbs 单独修过一次，
    // 看着像对的，但左栏与第二栏完全没通知）
    if (/await loadCrumbs\(\)/.test(branch)) return false

    // ② onFolderChanged 三件事齐全：面包屑 + 左栏计数 + 第二栏就地更新
    const ofcAt = ed.indexOf('function onFolderChanged(')
    if (ofcAt < 0) return false
    const ofc = ed.slice(ofcAt, ed.indexOf('\n}', ofcAt))
    if (!ofc.includes('void loadCrumbs()')) return false
    if (!ofc.includes('notifyNotesChanged()')) return false
    if (!ofc.includes("kind: 'folder'")) return false

    // ③ 编辑器要能收到"别处改了归属"（第二栏批量 / 右键移动）
    if (!ed.includes("addEventListener('gnote:note-props', onExternalNoteProps)")) return false
    if (!ed.includes("removeEventListener('gnote:note-props', onExternalNoteProps)")) return false
    if (!/function onExternalNoteProps\(/.test(ed)) return false
    // 幂等守卫：自己发的广播会立刻回到自己，值没变就不许重拉
    if (!/\(note\.value\.folderId \?\? null\) === next/.test(ed)) return false

    // ④ 第二栏两条移动路径都要发事件（批量 / 单篇）
    if (!lv.includes('function notifyNoteProps(')) return false
    if (!lv.includes("notifyNoteProps({ uid: u, kind: 'folder', folderId })")) return false
    if (!lv.includes("notifyNoteProps({ uid, kind: 'folder', folderId })")) return false

    // ⑤ 反向：编辑器的监听必须挂在生命周期上并在卸载时摘掉（否则 KeepAlive
    //    多次进入会叠加监听器，一次移动触发 N 次重拉）
    return /onMounted\(\(\) => window\.addEventListener\('gnote:note-props'/.test(ed)
  })()],

  /*
   * 【第七十二轮】属性面板的"自定义属性"能加任意键，服务端的 `meta:<任意名>`
   * 分组也早就支持 —— 但看板"分组依据"下拉里写死了 status / priority 两项，
   * 第三个键在整个应用里**没有任何消费方**（填了等于扔进黑洞）。这一轮补上
   * "候选由数据决定"的清单端点。
   *
   * 判据钉四件事：① 清单来自全库扫描（`json_each`）且排除系统槽位；② 路由
   * 必须是**静态段排在 `/:uid` 之前**（否则 gin 把它当 uid）；③ 下拉真的渲染
   * 这一组；④ 属性名校验接受 Unicode —— 否则中文键列出来了也点不动，等于没修。
   */
  ['P283 看板分组：自定义属性候选由全库扫描得出，不是写死的两项', (() => {
    const svc = read('internal/services/propertyKeys.go')
    if (svc === null) return false
    if (!svc.includes('json_each(n.metadata)')) return false
    if (!svc.includes('reservedMetadataKeys')) return false
    // 列出来的键必须真的能当分组依据（否则"选了 400"比"不列"更糟）
    if (!svc.includes('groupableKeyRe.MatchString(k.Name)')) return false
    // 非标量值排除
    if (!svc.includes("je.type IN ('text','integer','real','true','false')")) return false

    const r = read('internal/routes/router.go') || ''
    const at = r.indexOf('notes.GET("/property-keys"')
    const uidAt = r.indexOf('notes.GET("/:uid", noteH.Get)')
    if (at < 0 || uidAt < 0 || at > uidAt) return false

    const tv = read('web/src/views/TasksView.vue')
    if (tv === null) return false
    if (!tv.includes("'/api/notes/property-keys'")) return false
    if (!tv.includes('v-for="k in extraPropKeys"')) return false
    // 反向：固定两项之后直接闭合 select = 又回到写死清单
    if (/<option value="meta:priority">metadata\.priority<\/option>\s*<\/select>/.test(tv)) return false

    // 属性名白名单必须接受 Unicode 字母（含中文）与连字符，仍拒绝 . ' 空格
    const ts = read('internal/services/taskService.go') || ''
    return ts.includes('`^[\\p{L}\\p{N}_-]{1,32}$`')
  })()],
  // ── 第七十三轮：搜索面板 / 多选提示 / 附件守卫 / 标签默认色 ─────────
  //
  // 本轮的共同形态是**"界面说成功了，但其实少了半条路"**：
  //   · 搜索面板能搜、能点，但键盘用户按 ↑↓ 毫无反应（少了一半使用方式）；
  //   · 多选态的提示在退出多选后还挂着（看起来像"连退出都没成功"）；
  //   · 删掉一个正文还在用的附件，服务端一声不响（正文图片当场 404）。
  // 三条都只有"真按一遍 / 真删一次"才会暴露，故判据钉的是**成因**。
  ['P284 搜索面板：结果列表是 listbox，↑↓/Enter 可键盘操作', (() => {
    const sp = read('web/src/components/SearchPanel.vue')
    if (sp === null) return false
    for (const n of [
      'role="combobox"',
      'aria-activedescendant',
      '@keydown.down.prevent="moveCursor(1)"',
      '@keydown.up.prevent="moveCursor(-1)"',
      'role="listbox"',
      'role="option"',
      ':aria-selected',
      'class="sp-foot"',
      'class="sp-idle"',
    ]) {
      if (!sp.includes(n)) return false
    }
    // 5.4.3.1 P0：结果永远不许拼 HTML。
    // **只看模板段、且先剥 HTML 注释**：注释里有两处写着"全程不碰 v-html"，
    // 整文件 includes 会打到自己的说明上（"反向断言先剥注释"的同一条教训）。
    const tpl = sp.slice(sp.indexOf('<template>'), sp.indexOf('</template>')).replace(/<!--[\s\S]*?-->/g, '')
    if (/\bv-html\b/.test(tpl)) return false
    // 范围切换是**分段控件**（两个选项同时摊开），不是描述当前状态的单按钮
    if (!sp.includes('data-scope="title"') || !sp.includes('data-scope="full"')) return false
    // 反向：旧形态是"一个 .sp-scope 按钮，文案随状态变" —— 那让用户必须点一下
    // 才知道另一半是什么（选错范围 → 0 条结果，且看不出是自己选错了）。
    return !/{{ scope === 'title' \? '仅标题' : '全文' }}/.test(sp)
  })()],
  ['P285 多选：选择态提示与列表错误分开，退出多选即清', (() => {
    const s = read(LIST)
    if (s === null) return false
    if (!s.includes('const selectError = ref(')) return false
    if (!s.includes('const inlineError = computed(() => errorText.value || selectError.value)')) return false
    // 展示位只认 inlineError（两源合一），模板里不许再直接渲染 errorText
    if (!s.includes('{{ inlineError }}')) return false
    // 退出多选的两条入口都必须清：图标按钮（toggleSelectMode）与导航切换
    // （exitSelectMode）。只清一条 = 另一条路径上提示照样残留。
    const exitFn = block(LIST, 'function exitSelectMode')
    const toggleFn = block(LIST, 'function toggleSelectMode')
    if (!exitFn.includes("selectError.value = ''")) return false
    if (!toggleFn.includes("selectError.value = ''")) return false
    // 反向：选择类提示不许再写进 errorText（写了就会活到下次加载）
    return !s.includes("errorText.value = '请先勾选笔记")
  })()],
  ['P286 附件删除：仍被正文/封面引用时 409，带 force 才放行', (() => {
    const h = read('internal/handlers/attachmentHandler.go')
    if (h === null) return false
    if (!h.includes('services.CountAttachmentRefs')) return false
    if (!h.includes('apierr.AttachmentInUse')) return false
    if (!h.includes('c.Query("force")')) return false
    // 错误码必须进 409 那一档（不进 status 映射 = 500，前端拿不到 409 分支）
    const err = read('internal/apierr/apierr.go') || ''
    if (!err.includes('AttachmentInUse = "ATTACHMENT_IN_USE"')) return false
    if (!/JobNotCancellable, AttachmentInUse:/.test(err)) return false
    const svc = read('internal/services/attachmentService.go') || ''
    if (!svc.includes('func CountAttachmentRefs')) return false
    // 谓词必须与封面移除同源：正文按 instr(content)、封面按 `$.cover` 取值。
    // 只数"note_id 还绑着"会漏掉正文仍在引用的行（那正是会 404 的情形）；
    // 而按整段 metadata 做 instr 又会把 imageSizes 的键当成"用作封面"（误报 409）。
    if (!svc.includes('instr(content, ?) > 0')) return false
    if (!svc.includes('noteCoverExpr("notes")')) return false
    if (!svc.includes('json_extract(CASE WHEN json_valid(')) return false
    // 前端收到 409 要弹二次确认，并用 force=1 重发 —— 直接吞掉就白拦了
    const view = read('web/src/views/AttachmentsView.vue') || ''
    return view.includes('e.status === 409') && view.includes('?force=1')
  })()],
  ['P287 附件管理：总数与占用取全量统计，列表可翻页', (() => {
    const h = read('internal/handlers/attachmentHandler.go') || ''
    if (!h.includes('func (h *AttachmentHandler) Stats')) return false
    const svc = read('internal/services/attachmentService.go') || ''
    if (!svc.includes('func GetAttachmentStats')) return false
    if (!svc.includes('COALESCE(SUM(size), 0)')) return false
    // 静态段必须排在 /:uid 之前（否则 gin 把它当 uid，或直接 panic）
    const r = read('internal/routes/router.go') || ''
    const at = r.indexOf('atts.GET("/stats"')
    const uidAt = r.indexOf('atts.GET("/:uid/content"')
    if (at < 0 || uidAt < 0 || at > uidAt) return false

    const v = read('web/src/views/AttachmentsView.vue') || ''
    if (!v.includes("'/api/attachments/stats'")) return false
    if (!v.includes('allCursor') || !v.includes('async function loadMore')) return false
    // 反向：头部不许再把"已加载页"当全库总数（附件 >200 个时这是在说谎）
    if (/共 \{\{ all\.length \}\} 个附件/.test(v)) return false
    const t = read('shared/types.ts') || ''
    return t.includes('export interface AttachmentStats')
  })()],
  ['P288 标签：侧栏「+」与管理页共用一套默认色', (() => {
    const p = read('web/src/tags/palette.ts')
    if (p === null) return false
    if (!p.includes('export const PRESET_TAG_COLORS')) return false
    if (!p.includes('export const DEFAULT_TAG_COLOR')) return false
    const tv = read('web/src/views/TagsView.vue') || ''
    if (tv.includes("const PRESET_COLORS = [\n  '#3b82f6'")) return false // 色板不许再各存一份
    if (!tv.includes('DEFAULT_TAG_COLOR')) return false
    const side = read(SIDE) || ''
    if (!side.includes('DEFAULT_TAG_COLOR')) return false
    // 反向：写死的默认色必须消失（两处各写一个 = 同一动作两种结果）
    return !side.includes("color: '#8a8a8a'")
  })()],

  // ═══════════════════════════════════════════════════════════════════
  // 第七十五轮：卡片圆角与封面 · 多选操作条 · 回收站同步与重做 · 任务/看板/日历
  // ═══════════════════════════════════════════════════════════════════

  /*
   * 卡片圆角：行业口径是 **8px 一档**（Notion 画廊 6px / Apple Notes 8px /
   * Bear 8px）。方角（0）在浅色底上读作"表格单元格"，12px 以上读作"玩具"。
   * 封面不能锁死 16:9 全高 —— 栏宽 420px 时封面 236px，比正文区还高。
   */
  ['P289 卡片圆角 8px、封面 16:9 但有 max-height 封顶', (() => {
    const NC = 'web/src/components/NoteCard.vue'
    const cardBlk = block(NC, '.card {')
    if (!cardBlk) return false
    if (!/border-radius:\s*var\(--radius-md\)/.test(cardBlk)) return false
    const cover = block(NC, '.card-cover {')
    if (!cover) return false
    if (!/aspect-ratio:\s*16 \/ 9/.test(cover)) return false
    return /max-height:\s*\d+px/.test(cover)
  })()],

  /*
   * 多选操作条：四个纯文字描边按钮 → 图标 + 文字工具条。
   * 图标承担"扫一眼识别"，文字承担"确认"；删除的危险色只染图标不整块变红。
   */
  ['P290 多选操作条：图标 + 文字（不是四个纯文字按钮）', (() => {
    const s = read(LIST)
    if (!s) return false
    if (!s.includes('<FolderInput :size="18"')) return false
    if (!s.includes('<Tag :size="18"')) return false
    if (!s.includes('<Archive :size="18"')) return false
    if (!s.includes('<Trash2 :size="18"')) return false
    const btnCss = block(LIST, '.act-btn {')
    if (!/display:\s*flex/.test(btnCss)) return false
    return s.includes('class="sel-done"')
  })()],

  /*
   * 编辑器移入回收站后第二栏不更新：根因是 note-props 判别联合缺 trash 分支。
   * `kind:'trash'` 从编辑器广播，列表就地摘除该条（不 reload、不动滚动位置）。
   */
  ['P291 note-props 增加 kind:\'trash\'（编辑器→列表就地摘除）', (() => {
    const ed = read(ED)
    if (!ed) return false
    if (!ed.includes("kind: 'meta' | 'folder' | 'tags' | 'trash'")) return false
    if (!ed.includes("kind: 'trash'")) return false
    const lv = read(LIST)
    if (!lv) return false
    if (!lv.includes("kind: 'meta' | 'folder' | 'tags' | 'trash'")) return false
    return lv.includes("d.kind === 'trash'")
  })()],

  /*
   * 回收站批量彻底删除：后端 batch 增加 purge 动作（对齐单篇 DeletePermanent），
   * 前端回收站多选后可批量恢复 / 批量彻底删除。
   */
  ['P292 回收站批量：purge 动作 + 恢复/彻底删除按钮', (() => {
    const svc = read('internal/services/noteAdvanced.go')
    if (!svc) return false
    if (!svc.includes('case "purge":')) return false
    const tv = read('web/src/views/TrashView.vue')
    if (!tv) return false
    if (!tv.includes("action: 'purge'")) return false
    return tv.includes('恢复') && tv.includes('彻底删除')
  })()],

  /*
   * 回收站界面三段：头部（标题+计数+保留期+清空）/ 批量条 / 卡片网格。
   * 卡片必须带"剩余天数"（不是只显示删除日期）。
   */
  ['P293 回收站：头部 + 批量条 + 卡片网格 + 保留期', (() => {
    const tv = read('web/src/views/TrashView.vue')
    if (!tv) return false
    if (!tv.includes('class="tr-head"')) return false
    if (!tv.includes('class="tr-bar"')) return false
    if (!tv.includes('class="tr-grid"')) return false
    if (!tv.includes('class="tr-card"')) return false
    if (!tv.includes('清空回收站')) return false
    return /天后清理|天后自动清理/.test(tv)
  })()],

  /*
   * 任务视图：状态筛选是连体分段控件（三个 aria-pressed 互斥），
   * 任务行有来源笔记与跳转箭头。
   */
  ['P294 任务视图：分段控件 + 行结构（勾选/标题/来源/箭头）', (() => {
    const tv = read('web/src/views/TasksView.vue')
    if (!tv) return false
    if (!tv.includes(":aria-pressed=\"statusFilter === 'open'\"")) return false
    if (!tv.includes(":aria-pressed=\"statusFilter === 'done'\"")) return false
    if (!tv.includes(":aria-pressed=\"statusFilter === 'all'\"")) return false
    if (!tv.includes('class="tv-row"')) return false
    return tv.includes('class="tv-go"')
  })()],

  /*
   * 日历：今天按钮（回到本月）+ 月份统计副标题 + 今天用实心圆点（不是整格描边）。
   */
  ['P295 日历：今天按钮 + 月份统计 + 今天圆点', (() => {
    const cv = read('web/src/views/CalendarView.vue')
    if (!cv) return false
    if (!cv.includes('class="cal-today"')) return false
    if (!cv.includes('monthStats')) return false
    // 今天标记：日期数字上画实心圆点（.cal-cell.today .cal-day 背景变 accent）
    return cv.includes('.cal-cell.today .cal-day')
  })()],

  /*
   * 看板卡片：拖拽把手悬停才显形（不是常驻）；卡片结构是勾选圆 + 标题。
   * 常驻把手在每张卡上画一个 ≡ 图标，16 张卡 = 16 个噪音点。
   */
  ['P296 看板卡片：拖拽把手悬停显形 + 勾选圆在左', (() => {
    const tv = read('web/src/views/TasksView.vue')
    if (!tv) return false
    if (!tv.includes('.tv-card:hover .tv-grip')) return false
    return tv.includes('class="tv-card-act"')
  })()],

  /*
   * ── 第七十六轮：属性面板的候选层必须是**浮层**（不参与宿主布局）──────
   *
   * 用户报的现象链：
   *   ① "点击添加标签后，弹出的标签列表框会不会使得属性面板重排重绘"；
   *   ② "标签很多以后，下拉框是不是会很长，把属性面板撑爆"；
   *   ③ "点击清除按钮，重新出现 + 按钮，然后图标面板没有收起来，再点 +，
   *      这时图标面板反而收起来了"。
   *
   * ①② 是同一件事：候选层原来是面板内的**内联块**（实测展开把 `.pp` 的
   * scrollHeight 从 877 抬到 1146，下面五节整体位移 270px+）。③ 是浮层状态与
   * 图标状态脱钩（选中/清除都不收，于是"再点 + 等于按了一次开关"）。
   *
   * 判据钉的是**结构**而不是数字：内联块不许回来、浮层必须 Teleport + fixed、
   * 关闭只能发生在 `setIcon` 这一个出口上。
   */
  ['P297 属性面板：标签/图标候选层是 Teleport + fixed 浮层（不再内联撑高面板）', (() => {
    const pp = read('web/src/components/PropertyPanel.vue')
    const pop = read('web/src/components/PanelPopover.vue')
    if (!pp || !pop) return false
    // 浮层组件本身：必须真的搬出宿主（.pp 是滚动容器、.shell-main 有 contain: paint）
    if (!/<Teleport\s+to="body">/.test(pop)) return false
    if (!/position:\s*fixed/.test(pop)) return false
    // 定位必须由锚点 rect 实算，且纵向能上翻（下方放不下时）
    if (!/getBoundingClientRect\(\)/.test(pop)) return false
    if (!/roomBelow/.test(pop) || !/roomAbove/.test(pop)) return false
    // 点外部与 Esc 是浮层的必备出口
    if (!/pointerdown/.test(pop) || !/Escape/.test(pop)) return false
    // 两处候选层都走它
    if (!pp.includes('<PanelPopover')) return false
    if (!/:open="tagPicker"/.test(pp) || !/:open="iconPicker"/.test(pp)) return false
    if (!pp.includes(':anchor="tagAnchor"') || !pp.includes(':anchor="iconAnchor"')) return false
    // 反向：内联展开的旧结构不许回来（先剥注释）
    const code = pp.replace(/\/\*[\s\S]*?\*\//g, '').replace(/<!--[\s\S]*?-->/g, '')
    if (/<div v-if="tagPicker" class="pp-picker">/.test(code)) return false
    if (/<div v-if="iconPicker" class="pp-emoji">/.test(code)) return false
    // 触发按钮必须常驻：它同时是浮层锚点，随展开而消失会让浮层停在旧坐标
    if (/v-if="!tagPicker"/.test(code)) return false
    return /ref="tagBtn"/.test(code) && /ref="iconBtn"/.test(code)
  })()],

  /*
   * 图标是**单选**：选完即收。「清除」也是"选中无"，同样收。
   * 关闭写在 `setIcon` 唯一出口上 —— 三条路径（选一枚 / 选同一枚 / 清除）
   * 各自写一遍必漏一处，这正是用户报的"清除后网格不收、再点 + 反而收起"。
   */
  ['P298 图标：选中/清除后浮层自动关闭（关闭只在 setIcon 出口）', (() => {
    const pp = stripComments('web/src/components/PropertyPanel.vue')
    if (!pp) return false
    const fn = block('web/src/components/PropertyPanel.vue', 'function setIcon(')
    if (!fn) return false
    if (!/iconPicker\.value = false/.test(fn)) return false
    // 反向：旧的"点一下取反"开关写法不许回来
    if (/iconPicker = !iconPicker/.test(pp)) return false
    // 清除必须走同一个出口（否则又分叉出一条不关浮层的路径）
    return /@click="setIcon\(''\)"/.test(pp)
  })()],

  /*
   * "标签很多"的两个兜底：候选上限 + 计数说明（用户要知道"是不是还有没显示的"）。
   * 上限本身是语义而不是省性能：超过三屏之后没人滚动着找，应该打字。
   */
  ['P299 标签候选：上限常量 + 计数说明 + 「完成」出口', (() => {
    const pp = read('web/src/components/PropertyPanel.vue')
    if (!pp) return false
    if (!/TAG_CANDIDATE_LIMIT\s*=\s*\d+/.test(pp)) return false
    if (!/out\.length >= TAG_CANDIDATE_LIMIT/.test(pp)) return false
    if (!pp.includes('pp-picker-count')) return false
    if (!pp.includes('pp-picker-done')) return false
    // 索引化：每次按键对全部标签重复 toLowerCase 是"标签多就卡"的真实来源
    return /tagIndex = computed/.test(pp) && /tagAvailableCount = computed/.test(pp)
  })()],

  /*
   * 日历必须能**跳到任意年份**（用户原话："比如要选择 2021 年，是没法跳的"）。
   * 口径：标题可点 + 两级网格（月份 / 年份），不是"逐月翻 59 次"。
   */
  ['P300 日历：标题可点 + 年月两级网格（任意年份两次点击可达）', (() => {
    const cv = read('web/src/views/CalendarView.vue')
    if (!cv) return false
    if (!cv.includes('class="cal-h1-btn"')) return false
    if (!cv.includes('class="cal-pick"')) return false
    if (!/pickerStep/.test(cv)) return false
    if (!/function chooseYear\(/.test(cv) || !/function chooseMonth\(/.test(cv)) return false
    // 年份窗口以当前年为第 6 格：往前 5 年必须直接可点（2021 之于 2026）
    if (!/yearBase\.value = ymYear\.value - 5/.test(cv)) return false
    // 二级网格是 12 年一屏
    if (!/YEARS_PER_PAGE\s*=\s*12/.test(cv)) return false
    // 反向：标题不许退回不可点的纯文本
    const tpl = cv.replace(/<!--[\s\S]*?-->/g, '')
    return !/<h1 class="cal-h1">\{\{ monthLabel \}\}<\/h1>/.test(tpl)
  })()],

  /*
   * 42 个圆角卡片 ≠ 日历。
   * 上一版每格 1px 描边 + 8px 圆角，铺满屏幕读作"卡片网格"；行业口径
   * （Apple / Google / Outlook / Notion Calendar）都是**一张带内部分隔线的表**。
   */
  ['P301 日历：连续网格（gap 0 / 格子无圆角 / 只有右下线）', (() => {
    const grid = block('web/src/views/CalendarView.vue', '.cal-grid {')
    const cell = block('web/src/views/CalendarView.vue', '.cal-cell {')
    if (!grid || !cell) return false
    if (!/gap:\s*0;/.test(grid)) return false
    if (!/border-right:\s*1px solid var\(--cal-line\)/.test(cell)) return false
    if (!/border-bottom:\s*1px solid var\(--cal-line\)/.test(cell)) return false
    if (!/border-radius:\s*0;/.test(cell)) return false
    // 反向：整格描边的旧写法不许回来
    return !/border:\s*1px solid color-mix/.test(cell)
  })()],

  /*
   * 看板：列高由内容决定（不撑满视口）+ 单层滚动 + 空提示无虚线框 + 分组不靠描边。
   *
   * 三个都是"看起来能用"级别的缺陷：四列拉满整屏、一列两个滚动条、八个虚线框。
   * 修法记在 `.tv-board` 的注释里 —— 两条"让列齐平"的路都试过并且都失败
   * （`stretch` + 容器 grow ⇒ 回到撑满；`stretch` + 容器不 grow ⇒ basis 与列高
   * 互为依赖，浏览器按撑满解析）。正解是**列高随内容 + 底色压到 32% 且不描边**：
   * 参差在 32% 的底色下几乎不可见，而"空列不撑满"这条保住了。
   */
  ['P302 看板：列高随内容 + 单层滚动 + 空提示无虚线框 + 分组不靠描边', (() => {
    const tv = read('web/src/views/TasksView.vue')
    if (!tv) return false
    const board = block('web/src/views/TasksView.vue', '.tv-board {')
    if (!board) return false
    if (!/align-items:\s*flex-start/.test(board)) return false
    // 反向只看 `.tv-board` 这一块：`flex-start` 在 `.tv-row` 里是正确写法。
    if (/align-items:\s*stretch/.test(board)) return false
    const zone = block('web/src/views/TasksView.vue', '.tv-zone {')
    if (!zone) return false
    if (/overflow-y:\s*auto/.test(zone)) return false
    const hint = block('web/src/views/TasksView.vue', '.tv-zone-hint {')
    if (!hint) return false
    if (/border:\s*1px dashed/.test(hint)) return false
    const col = block('web/src/views/TasksView.vue', '.tv-col {')
    if (!col) return false
    // 分组暗示 = 32% 底色；描边会让"容器"与"卡片"同权
    if (!/background:\s*color-mix\(in srgb, var\(--c-surface-2\) 32%, transparent\)/.test(col)) return false
    return !/border:\s*1px solid var\(--c-border\)/.test(col)
  })()],

  /*
   * ── 第七十七轮：移动端抽屉层次 ────────────────────────────────────────
   *
   * 用户原话："点击底下的菜单，左边弹出来窗体层次不对，它应当是最高，结果它在
   * 底下一排菜单的下面一层。"
   *
   * 两个成因都不能少改一个：
   *   ① 几何 —— 抽屉是 `.shell` 内的 absolute，而 `.app-main.has-tabbar` 有
   *      56px 下内边距，抽屉下缘永远停在底栏上沿；
   *   ② 层级 —— 遮罩与底栏都写成 `calc(--z-drawer - 1)` = 99，同值只按 DOM
   *      顺序决胜负，而底栏渲染在 AppShell 之后。
   */
  ['P303 层级阶梯：底栏 90 < 遮罩 95 < 抽屉 100（不再借用 calc 表达式）', (() => {
    const tok = read(TOK)
    if (!tok) return false
    const num = (n) => {
      const m = tok.match(new RegExp('--' + n + ':\\s*(\\d+)'))
      return m ? Number(m[1]) : NaN
    }
    const tabbar = num('z-tabbar')
    const scrim = num('z-scrim')
    const drawer = num('z-drawer')
    if (!(tabbar < scrim && scrim < drawer)) return false
    const shell = V39(SHELL) || ''
    const bar = V39('web/src/components/MobileTabBar.vue') || ''
    // 底栏占独立一档
    if (!/z-index:\s*var\(--z-tabbar/.test(bar)) return false
    // 抽屉与遮罩各占一档
    if (!/z-index:\s*var\(--z-drawer/.test(shell)) return false
    if (!/z-index:\s*var\(--z-scrim/.test(shell)) return false
    // 反向：谁都不许再"借抽屉-1"（那个表达式让胜负取决于 DOM 顺序）
    if (/z-index:\s*calc\(var\(--z-drawer/.test(shell)) return false
    return !/z-index:\s*calc\(var\(--z-drawer/.test(bar)
  })()],

  ['P304 移动端抽屉：fixed 全屏（不被底栏内边距截短）', (() => {
    const side = block(SHELL, '.shell-side {')
    if (!side) return false
    // 用"行首声明"匹配而不是裸串：这块的注释里就写着 `position: absolute` 的
    // 来龙去脉，裸串会把注释判成声明（反向断言会因此假红）。
    if (!/^\s*position:\s*fixed;/m.test(side)) return false
    if (!/^\s*top:\s*0;/m.test(side)) return false
    if (!/^\s*bottom:\s*0;/m.test(side)) return false
    // 反向：绝对的旧写法不许回来（它会被 .shell 的内容盒裁在底栏之上）
    return !/^\s*position:\s*absolute;/m.test(side)
  })()],

  /*
   * 分体按钮：主段直接建空白、尾段弹菜单（新建空白 / 从模板）。
   * 用户要的是"合为一个按钮 + 下拉菜单"，行业正解是 M3 split button ——
   * 最高频的动作不许多付一次点击，变体挂在尾段的三角上。
   */
  ['P305 新建=分体按钮：主段建空白 + 尾段弹菜单（两条动作写全）', (() => {
    const v = V39(LIST) || ''
    if (!v.includes('class="list-new-split"')) return false
    if (!v.includes('aria-haspopup="menu"')) return false
    if (!v.includes('role="menuitem"')) return false
    if (!/新建空白笔记/.test(v) || !/从模板新建/.test(v)) return false
    if (!/function toggleCreateMenu\(/.test(v)) return false
    if (!/function onCreateFromTemplate\(/.test(v)) return false
    // 关闭必须是开关语义（再点收起），不能只开不收
    if (!/if \(createMenuOpen\.value\) \{\s*createMenuOpen\.value = false/.test(v)) return false
    const wrap = block(LIST, '.list-new-split {')
    if (!wrap || !/display:\s*inline-flex/.test(wrap)) return false
    const caret = block(LIST, '.list-new-caret {')
    if (!caret) return false
    // 半宽 + 只有外侧圆角 + 发丝分隔线（间距会让它重新读成两颗按钮）
    if (!/width:\s*calc\(var\(--tap-min\) \/ 2\)/.test(caret)) return false
    if (!/border-radius:\s*0 var\(--radius-sm\) var\(--radius-sm\) 0/.test(caret)) return false
    return /box-shadow:\s*inset 1px 0 0 var\(--c-border\)/.test(caret)
  })()],

  ['P306 标题栏置顶 / 收藏有 hover 提示（且随状态改写）', (() => {
    const ed = V39(ED) || ''
    if (!ed.includes(`:title="isPinned ? '取消置顶' : '置顶（固定到列表顶部）'"`)) return false
    return ed.includes(`:title="isFavorite ? '取消收藏' : '收藏'"`)
  })()],

  /*
   * 遮罩色收口：全站模态遮罩只读 `--scrim`，不再各写 rgba(0,0,0,.45/.35)。
   * 上一轮之前 13 个组件里有三种写法（45% / 35% / rgba 字面量），
   * 同一屏弹出两个对话框会看到两种暗度。
   */
  ['P307 模态遮罩色收口到 --scrim（各组件不再写死 rgba）', (() => {
    const files = [
      'web/src/App.vue',
      'web/src/components/ConfirmDialog.vue',
      'web/src/components/CommandPalette.vue',
      'web/src/components/ConflictDialog.vue',
      'web/src/components/PickerDialog.vue',
      'web/src/components/SettingsDialog.vue',
      'web/src/components/ShortcutsDialog.vue',
      'web/src/components/SearchPanel.vue',
      'web/src/components/QuickCaptureDialog.vue',
      'web/src/components/TemplatePickerDialog.vue',
      'web/src/components/VersionHistoryDialog.vue',
      'web/src/views/TagsView.vue',
      'web/src/views/AttachmentsView.vue',
    ]
    for (const f of files) {
      const s = V39(f)
      if (s === null) return false
      if (!s.includes('var(--scrim')) return false
      if (/background:\s*rgba\(0, 0, 0, 0?\.(45|35)\)/.test(s)) return false
    }
    return true
  })()],

  /*
   * 导入导出：拖放区是文件导入这一步的行业形态（Obsidian / Joplin / Notion
   * 的导入页都是"拖进来或点选"）。同时清掉列表批量遮罩上那层 1px 模糊 ——
   * 看不清、却要每帧重采样整栏底图。
   */
  ['P308 导入导出：拖放接收区 + 分区图标 + 操作栏分隔线；列表遮罩无模糊', (() => {
    const tv = V39('web/src/views/TransferView.vue') || ''
    if (!tv.includes('class="tr-drop"')) return false
    if (!/function onDrop\(ev: DragEvent\)/.test(tv)) return false
    // dragDepth 计数：dragleave 会在每个子元素上各触发一次，布尔量会闪
    if (!/dragDepth/.test(tv)) return false
    if (!tv.includes('class="tr-card-ico"')) return false
    const acts = block('web/src/views/TransferView.vue', '.tr-actions {')
    if (!acts || !/border-top:\s*1px solid var\(--c-border\)/.test(acts)) return false
    const mask = block(LIST, '.list-mask {')
    if (!mask) return false
    return !/backdrop-filter/.test(mask)
  })()],

  /*
   * ── 【第七十八轮】动效与"激活态不许改字重" ──────────────────────────
   *
   * 两条都是**可回归的形态判据**，不是审美：
   *   · 动效令牌：三处时长与两条曲线必须存在，否则各组件又会各写一套；
   *   · 导航激活前景色：六套主题各一档 —— 少一套就有主题在 `--c-nav-active-fg`
   *     上回落成强调色，而强调色压激活底实测只有 3.2–4.1（不达 4.5）。
   */
  ['P309 动效令牌 + 六套导航激活前景色齐备', (() => {
    const t = read('web/src/styles/tokens.css') || ''
    for (const k of ['--dur-fast: 120ms', '--dur-base: 180ms', '--dur-slow: 240ms', '--ease-standard:', '--ease-exit:']) {
      if (!t.includes(k)) return false
    }
    return (t.match(/--c-nav-active-fg:/g) || []).length === 6
  })()],

  /*
   * 共享动效文件：遮罩淡入 + 抽屉/面板滑入，且必须带减动效守卫。
   * 少那条守卫，前庭敏感用户会被每次开合的位移影响到。
   */
  ['P310 共享浮层动效文件落位（含减动效守卫）', (() => {
    if (!has('web/src/main.ts', "import './styles/motion.css'")) return false
    const m = read('web/src/styles/motion.css') || ''
    if (!m.includes('.scrim-enter-active')) return false
    if (!m.includes('.sheet-enter-active')) return false
    if (!m.includes('.sheet-leave-active')) return false
    return /prefers-reduced-motion:\s*reduce/.test(m)
  })()],

  /*
   * 右侧面板进出场。三条一起才成立：
   *   ① 用了 `<Transition>`（纯 CSS 过渡在 v-if 上是不生效的 —— 元素插入那一刻
   *      两条规则同时存在，浏览器直接算成终态，观感仍是"直接出现"）；
   *   ② 退场期间**内容还在**（`lastPanelKind`），否则用户看到一块空壳往下滑；
   *   ③ 子面板的判定不许再直接读 `activePanel`（那一置 null 就卸了）。
   */
  ['P311 右侧面板进出场：Transition + 退场保留内容 + 减动效', (() => {
    const ed = V39('web/src/views/NoteEditorView.vue') || ''
    if (!ed.includes('<Transition name="sheet">')) return false
    if (!ed.includes('<Transition name="scrim">')) return false
    if (!/const lastPanelKind = ref/.test(ed)) return false
    if (ed.includes(`v-if="activePanel === 'property'"`)) return false
    if (!ed.includes(`v-if="lastPanelKind === 'property'"`)) return false
    return /prefers-reduced-motion:\s*reduce[\s\S]{0,200}\.panel\.sheet-enter-active/.test(ed)
  })()],

  /*
   * 悬停预览态**一交互就固定**。
   *
   * 这是本轮修的真缺陷：预览态只有 hover 一条生命线，而面板内的候选浮层
   * （Teleport 到 body）与原生文件选择框都会把焦点带出容器 ⇒ `focusout` 判据
   * 立刻把面板卸掉 ⇒ "点了添加标签/添加封面，面板一收，什么也没发生"。
   */
  ['P312 悬停预览态一经交互即固定（别再靠 focusout 兜浮层）', (() => {
    const ed = V39('web/src/views/NoteEditorView.vue') || ''
    if (!/function pinPeekedPanel\(\): void/.test(ed)) return false
    if (!/@pointerdown="pinPeekedPanel"/.test(ed)) return false
    if (!/@focusin="pinPeekedPanel"/.test(ed)) return false
    // 固定必须是"落成真固定态"，不能只是压住 peek（否则移开又没了）
    if (!/panel\.value = kind/.test(ed)) return false
    return /writePanelState\(kind\)/.test(ed)
  })()],

  /*
   * 激活态**不许改字重**。字重会改字形步进 ⇒ 行内每一项重新量宽 ⇒ 真实重排；
   * 侧栏是左侧对齐 + 省略号 + 右侧计数，一次加粗会让整行文字跳一下。
   * 底色给"位置"，前景色给"当前"，两条通道都不靠字重。
   */
  ['P313 侧栏激活项：底色 + 前景色，不改字重', (() => {
    const b = block('web/src/components/SidebarNav.vue', '.side-active {')
    if (!b) return false
    if (/font-weight/.test(b)) return false
    if (!/background:\s*var\(--c-active/.test(b)) return false
    return /color:\s*var\(--c-nav-active-fg/.test(b)
  })()],

  /* 同一条纪律落到设置窗体的导航与分段控件上。 */
  ['P314 设置：导航项与档位控件的选中态不靠字重', (() => {
    const nav = block('web/src/components/SettingsDialog.vue', '.st-nav-item.is-active {')
    const seg = block('web/src/components/SettingsDialog.vue', '.st-seg-btn.is-on {')
    if (!nav || !seg) return false
    if (/font-weight/.test(nav) || /font-weight/.test(seg)) return false
    return nav.includes('--c-nav-active-fg') && seg.includes('--c-nav-active-fg')
  })()],

  /*
   * 写作统计：**先给结论数字，再给明细热图**。
   * 并且三个数字必须复用已取回的热图数组 —— 这一段里出现 `api.get` 就说明
   * 又发了一次请求（这一栏原本只有热图那一次）。
   */
  ['P315 写作统计：结论数字在热图之前，且不新增请求', (() => {
    const s = V39('web/src/components/SettingsDialog.vue') || ''
    for (const k of ['const wordsToday', 'const streakDays', 'const bestDay', 'class="st-stats"']) {
      if (!s.includes(k)) return false
    }
    const i = s.indexOf('const wordsToday')
    const j = s.indexOf('const streakDays')
    if (i < 0 || j < 0) return false
    return !/api\.get/.test(s.slice(i, j + 500))
  })()],

  /*
   * 管理视图的列表形态：**一张卡片 + 发丝线分行**，不再是 N 张描边小卡。
   * 反向断言（行上不许有完整 `border:`）是必要的 —— 只加不删，旧写法留着
   * 依旧是"每行一圈框"。
   */
  ['P316 标签 / 附件列表改为单卡片 + 发丝线分行', (() => {
    const tgList = block('web/src/views/TagsView.vue', '.tg-list {')
    if (!tgList || !/border:\s*1px solid var\(--c-border\)/.test(tgList)) return false
    const tgRow = block('web/src/views/TagsView.vue', '.tg-row {')
    if (!tgRow) return false
    if (/border:\s*1px solid var\(--c-border\)/.test(tgRow)) return false
    if (!/border-top:\s*1px solid var\(--c-border\)/.test(tgRow)) return false
    const atRow = block('web/src/views/AttachmentsView.vue', '.at-row {')
    if (!atRow) return false
    if (/border:\s*1px solid var\(--c-border\)/.test(atRow)) return false
    return /border-top:\s*1px solid var\(--c-border\)/.test(atRow)
  })()],

  /*
   * 文案守卫：三份管理视图的行内按钮**按 textContent 精确匹配**（5 个 acc
   * 脚本据此点按）。加图标安全（SVG 没有文本节点），改字就会全红。
   */
  ['P317 管理视图按 textContent 匹配的文案未变', (() => {
    const need = [
      ['web/src/views/TagsView.vue', ['查看笔记', '编辑', '删除']],
      ['web/src/views/AttachmentsView.vue', ['恢复关联', '打开', '移入待清理']],
      ['web/src/views/TemplatesView.vue', ['用此模板新建', '删除']],
    ]
    for (const [f, list] of need) {
      const s = V39(f)
      if (s === null) return false
      for (const k of list) if (!s.includes(k)) return false
    }
    return true
  })()],

  /*
   * 【第十轮 · 动画性能护栏】CDP `Performance.getMetrics` A/B/C 实测：
   * 现状折叠第一栏产生 16 次 LayoutCount（LayoutDuration ≈ 40ms），
   * 禁掉布局属性过渡后降到 2 次；根因是 `margin-left` / `width` /
   * `border-radius` 逐帧变化。颜色类属性、clip-path(inset) 只重绘，
   * transform / opacity 走合成层，都允许；布局状态一律一次提交。
   *
   * 全量递归扫描（不写死文件清单，新组件自动纳入）；先剥注释，否则
   * "为什么禁掉它"的说明会把反向断言打到自己。`out.length > 20` 防
   * 空列表假绿 —— 扫描没跑就通过等于没有判据。
   */
  ['P318 过渡清单不含布局属性（动画不逐帧重排）', (() => {
    const out = []
    const walk = (dir) => {
      for (const ent of readdirSync(`${ROOT}/${dir}`)) {
        const rel = `${dir}/${ent}`
        if (statSync(`${ROOT}/${rel}`).isDirectory()) walk(rel)
        else if (/\.(vue|css|ts)$/.test(ent)) out.push(rel)
      }
    }
    walk('web/src')
    const layoutProp = /\b(?:all|width|height|margin(?:-[\w-]+)?|padding(?:-[\w-]+)?|top|left|right|bottom|border-radius|font-size|font-weight|flex-basis)\b/
    for (const f of out) {
      const s = S39(read(f))
      if (s === null) return false
      // `(?<![\w-])` 排除自定义属性 `--transition: 200ms`（那是时长变量）。
      const decls = s.match(/(?<![\w-])transition(?:-property)?\s*:\s*[^;}]*/g) || []
      for (const d of decls) if (layoutProp.test(d)) return false
    }
    return out.length > 20
  })()],

  /*
   * 【第十轮】Esc 必须逐层关闭：最上层的 PanelPopover 先消费，第二次才轮到
   * 属性/信息面板。`onImmersiveKey` 是 window capture 且会 stopPropagation，
   * 不让路就会把浮层的 Esc 吃掉（实测：面板消失、`.pop` 还在、焦点丢 body）。
   * 判据先剥注释，且要求让路判断写在 Escape 守卫之后、任何 stopPropagation
   * 之前 —— 放错位置同样等于没有判据。
   */
  ['P319 Esc 逐层关闭：面板 capture 给浮层让路', (() => {
    const s = V39(ED)
    if (s === null) return false
    const i = s.indexOf('function onImmersiveKey(')
    if (i < 0) return false
    const body = s.slice(i, s.indexOf('\n}', i))
    const escAt = body.indexOf("e.key !== 'Escape'")
    const popAt = body.indexOf("document.querySelector('.pop')")
    const stopAt = body.indexOf('e.stopPropagation()')
    if (escAt < 0 || popAt < escAt) return false
    if (stopAt >= 0 && popAt > stopAt) return false
    return /if \(document\.querySelector\('\.pop'\)\) return/.test(body)
  })()],

  /*
   * 【第十四轮】激活态不靠字重（P313/P314 的纪律补齐全站）。
   * 字重改字形步进 ⇒ 行内每一项重新量宽 ⇒ 真实重排；分段控件/网格/列表
   * 的选中态只允许换底色与前景色。
   */
  ['P320 分段/网格/列表选中态不靠字重', (() => {
    const targets = [
      ['web/src/components/SearchPanel.vue', '.sp-seg.on {'],
      ['web/src/views/TasksView.vue', '.tv-filter button.on {'],
      ['web/src/views/CalendarView.vue', '.cal-pick-cell.on {'],
      ['web/src/components/TemplatePickerDialog.vue', '.tp-item.on {'],
    ]
    for (const [f, anchor] of targets) {
      // 反向断言先剥注释（块内注释里出现 "font-weight" 是说明文字，不是声明）。
      const b = block(f, anchor).replace(/\/\*[\s\S]*?\*\//g, '')
      if (!b || /font-weight/.test(b)) return false
    }
    return true
  })()],

  /*
   * 【第十四轮】transition 简写里**时长/缓动各用各的令牌**。
   * `opacity 120ms var(--transition)` 这类写法会展开成 `120ms 200ms` ——
   * 第二个时间值被解析成 delay（实测：图标淡入凭空晚 200ms）。全站不得
   * 出现"时间值 + var(--transition)"的组合；两处历史落点钉正向形态。
   */
  ['P321 过渡时长后不得再跟 var(--transition)', (() => {
    const files = [
      'web/src/components/AppShell.vue',
      'web/src/views/NoteEditorView.vue',
      'web/src/components/FilterChip.vue',
    ]
    for (const f of files) {
      const s = read(f)
      if (!s) return false
      // 剥注释后扫 transition 简写：时间值后第二个位置不得是 var(--transition)
      const bare = s.replace(/\/\*[\s\S]*?\*\//g, '').replace(/<!--[\s\S]*?-->/g, '')
      if (/transition:[^;{}]*\b\d+m?s\s+var\(--transition/.test(bare)) return false
    }
    const sh = read('web/src/components/AppShell.vue') || ''
    const ed = read('web/src/views/NoteEditorView.vue') || ''
    return sh.includes('transition: opacity var(--dur-fast, 120ms) var(--ease-standard, ease)') &&
      ed.includes('transition: opacity var(--dur-slow, 240ms) var(--ease-standard, ease)')
  })()],

  /*
   * 【第十四轮】跨 1081px 断点不许播折叠动画 + 拖拽跟随层纯 transform。
   * ① resize 期间全局挂起过渡（`win-resizing`），打标必须**同步**于 resize
   *    处理器（晚一拍就拦不住触发过渡的那次样式重算）；
   * ② 看板拖拽跟随层带 --shadow-2，定位走 translate3d，不得回到 left/top
   *    逐帧重排（"动画元素叠加会重复栅格化的大阴影"正是性能准则点名项）。
   */
  ['P322 resize 挂起过渡 + 拖拽跟随层纯 transform', (() => {
    const mo = read('web/src/styles/motion.css') || ''
    if (!mo.includes('html.win-resizing')) return false
    if (!/html\.win-resizing \*[^}]*transition:\s*none\s*!important/.test(mo.replace(/\/\*[\s\S]*?\*\//g, ''))) return false
    const sh = read('web/src/components/AppShell.vue') || ''
    const i = sh.indexOf('function onViewportResize(')
    if (i < 0) return false
    const body = sh.slice(i, sh.indexOf('\n}', i))
    const addAt = body.indexOf("classList.add('win-resizing')")
    const rafAt = body.indexOf('requestAnimationFrame')
    if (addAt < 0 || rafAt < 0 || addAt > rafAt) return false
    if (!body.includes("classList.remove('win-resizing')")) return false
    const tv = read('web/src/views/TasksView.vue') || ''
    if (!tv.includes('translate3d(${dragging.x}px')) return false
    return !/:style="\{[^}]*left:\s*dragging\.x/.test(tv)
  })()],

  /*
   * 【第十六轮】选区快捷菜单对齐行业：删除线（Notion / Word / Google Docs /
   * Typora 选区菜单的共同项）、Cut 的正确中文「剪切」、被自定义右键菜单屏蔽后
   * 必须补回的「粘贴」，以及两处真实缺陷：
   *   · 旧 `watch(visible)` 里的 `void el.value?.offsetWidth` 只是读 DOM，
   *     没写响应式状态 ⇒ computed 永不重算，定位一直用兜底 220px（浮层右侧被裁）；
   *   · 一行近 480px 在手机上不做限宽/换行，后半组按钮看不见。
   * 反向断言一律先剥注释（本轮注释里引用了旧写法作为反例）。
   */
  ['P323 选区菜单行业项 + 真实尺寸测量 + 窄屏可见', (() => {
    const f = 'web/src/components/FloatingToolbar.vue'
    const s = read(f)
    if (!s) return false
    const bare = s.replace(/\/\*[\s\S]*?\*\//g, '').replace(/<!--[\s\S]*?-->/g, '')
    if (!bare.includes("name: 'strike'") || !bare.includes('Strikethrough')) return false
    if (!bare.includes('>剪切<') || bare.includes('>剪贴<')) return false
    if (!bare.includes('const canPaste =') || !bare.includes('readText()')) return false
    if (!bare.includes('boxW.value = node.offsetWidth') || !bare.includes('boxH.value = node.offsetHeight')) return false
    if (bare.includes('void el.value?.offsetWidth')) return false
    if (!bare.includes('max-width: calc(100vw - 16px)') || !bare.includes('flex-wrap: wrap')) return false
    // P55 钉的垂直夹取不能被改坏
    return bare.includes('window.innerHeight - height - 8')
  })()],

  /*
   * 【第十六轮】合并的延迟数据丢失：正文拼过去了、attachments 行的 note_id
   * 还指向源笔记；源被彻底删除后行被标孤儿、宽限期过物理文件被删 ⇒ 目标
   * 笔记里的图片全变死链。必须给目标建新行并改写正文链接。
   */
  ['P324 合并迁移附件与图片尺寸键 + 副本标题带括号', (() => {
    const f = 'internal/services/noteAdvanced.go'
    const s = read(f)
    if (!s) return false
    const bare = s.replace(/\/\*[\s\S]*?\*\//g, '').replace(/\/\/[^\n]*/g, '')
    const i = bare.indexOf('func MergeNotes(')
    if (i < 0) return false
    const body = bare.slice(i, bare.indexOf('func ', i + 20))
    if (!body.includes('attIdMap[a.UID] = nu')) return false
    // 【第二十四轮】链接改写收敛到共用出口：只认 /api/attachments/ 时，
    // 存量 attachment://<uid> 形态在合并 / 复制 / 导入后仍指向源笔记附件。
    if (!body.includes('rewriteBodyAttachmentLinks(srcPart, attIdMap)')) return false
    const ri = bare.indexOf('func rewriteAttachmentLinks(')
    if (ri < 0) return false
    const rbody = bare.slice(ri, bare.indexOf('\nfunc ', ri + 10))
    if (!/strings\.ReplaceAll\(text,\s*"\/api\/attachments\/"/.test(rbody)) return false
    if (!/attachScheme\+old/.test(rbody) || !/attachScheme\+neu/.test(rbody)) return false
    if (!body.includes('mergeImageSizes(tgt.Metadata, src.Metadata, attIdMap)')) return false
    if (!bare.includes('func mergeImageSizes(')) return false
    return bare.includes('src.Title+"（副本）"')
  })()],

  /*
   * 【第十六轮】版本历史补两个"后端早已实现、前端完全没有入口"的能力：
   * 单版本全文（恢复前预览，Notion / Google Docs 口径）与任意两版本对比
   * （5.9.1 `?against=`）。顺带钉死死 CSS 不再回来。
   */
  ['P325 版本历史全文视图 + 任意两版本对比 + 死 CSS 清理', (() => {
    const f = 'web/src/components/VersionHistoryDialog.vue'
    const s = read(f)
    if (!s) return false
    const bare = s.replace(/\/\*[\s\S]*?\*\//g, '').replace(/<!--[\s\S]*?-->/g, '')
    if (!bare.includes("viewMode = ref<'diff' | 'full'>('diff')")) return false
    if (!bare.includes('/versions/${vid}`')) return false
    if (!bare.includes('function setAgainst(') || !bare.includes('function clearAgainst(')) return false
    if (!bare.includes('@click="setAgainst(v)"')) return false
    if (!bare.includes('class="vh-full-text"') || !bare.includes('copyFullText()')) return false
    if (/\.vh-confirm\b|\.vh-mask\.inner/.test(bare)) return false
    /* 既有回归契约：页脚恰好两枚按钮 + 保留期文案由配置渲染。
     * 【第 32 轮】后半句原来钉的是字面量「保留最近 30 个版本」—— 那恰好把
     * "写死 30、改设置不生效"钉成了正确行为。改为钉绑定（见 P106）。 */
    return bare.includes('{{ retainText }}') && bare.includes('恢复此版本')
  })()],

  /*
   * 【第十六轮】「合并至…」候选原来硬编码 ?limit=20，库里第 21 篇之后的目标
   * 永远选不到（PickerDialog 的搜索只过滤已传入的选项）。改为 cursor 分页拉全。
   */
  ['P326 合并目标用游标分页取全量，不再只给 20 条', (() => {
    const s = read('web/src/views/NoteEditorView.vue')
    const lv = read('web/src/views/NoteListView.vue')
    const opt = read('web/src/api/noteOptions.ts')
    if (!s || !lv || !opt) return false
    const bare = s.replace(/\/\*[\s\S]*?\*\//g, '').replace(/<!--[\s\S]*?-->/g, '')
    if (bare.includes('/api/notes?limit=20')) return false
    /*
     * 【第十七轮】分页实现抽到 api/noteOptions.ts，两处菜单共用：
     *  · 编辑器（⋯ 菜单）
     *  · 第二栏单篇右键菜单 —— 它此前只取 `items.value`（当前视图已加载项），
     *    大库里目标不在视图中就永远选不到，与"合并至"的语义直接矛盾。
     */
    if (!opt.includes("limit: '200'")) return false
    if (!opt.includes("qs.set('cursor', cur)")) return false
    if (!opt.includes('all.push(...chunk)')) return false
    // 双闸门：游标不前进 / 空页必须停（防异常 cursor 死循环）
    if (!/if \(!next \|\| chunk\.length === 0 \|\| next === cur\) break/.test(opt)) return false
    if (!/import \{ fetchAllNoteOptions \} from '\.\.\/api\/noteOptions'/.test(bare)) return false
    const i = bare.indexOf("case 'merge': {")
    if (i < 0) return false
    const body = bare.slice(i, bare.indexOf("case 'move'", i))
    if (!body.includes('await fetchAllNoteOptions()')) return false
    // 第二栏同理：不许再拿 items.value 当合并候选。
    // 反向断言必须先剥注释 —— 说明文字里出现 `items.value` 会变成假红。
    const li = lv.indexOf("case 'merge': {")
    if (li < 0) return false
    const lbody = lv.slice(li, lv.indexOf("case 'move'", li))
      .replace(/\/\*[\s\S]*?\*\//g, '').replace(/\/\/[^\n]*/g, '')
    if (lbody.includes('items.value')) return false
    return lbody.includes('await fetchAllNoteOptions()')
  })()],

  /* ═══ 第十七轮：响应式折叠 / 沉浸入口 / 数据安全 ═══════════════════════ */

  ['P327 平板/抽屉档沉浸入口常驻（不与折叠按钮共用隐藏基础态）', (() => {
    const sd = read(SIDE)
    if (!sd) return false
    if (!/class="side-collapse side-collapse-focus side-zen"/.test(sd)) return false
    // 基础态就 inline-flex，且不依赖任何 min-width 断点
    return /\.side-head \.side-zen \{\s*\n\s*display:\s*inline-flex;/.test(sd)
  })()],

  ['P328 容量淘汰绝不删未落库草稿（只移出内存队列）', (() => {
    const ob = read('web/src/sync/outbox.ts')
    if (!ob) return false
    const bare = ob.replace(/\/\*[\s\S]*?\*\//g, '').replace(/\/\/[^\n]*/g, '')
    // 512 KiB 的"预估超限就不写草稿"硬拒绝必须消失
    if (/MAX_ITEM_BYTES/.test(bare)) return false
    const i = bare.indexOf('function evictOldest(')
    if (i < 0) return false
    const body = bare.slice(i, bare.indexOf('\n}', i))
    if (/removeItem/.test(body)) return false
    return /pruneStaleDraftsFor/.test(bare) && /dequeueIfUnchanged/.test(bare)
  })()],

  ['P329 「已保存」锚定服务端确认：时间戳 + 使用 save() 返回值', (() => {
    const ed = read(ED)
    if (!ed) return false
    if (!/const saved = await save\.save\(/.test(ed)) return false
    if (!/if \(saved && !it\)/.test(ed)) return false
    if (!/lastSavedAt\.value = Date\.now\(\)/.test(ed)) return false
    if (!/fmtSavedClock\(lastSavedAt\.value\)/.test(ed)) return false
    if (!/:title="statusHint"/.test(ed)) return false
    return /服务端已确认写入/.test(ed)
  })()],

  ['P330 导入后台任务 panic 兜底 + FTS 开关 defer 恢复 + 解压上限', (() => {
    const s = read('internal/services/importService.go')
    if (!s) return false
    if (!/recover\(\)/.test(s) || !/debug\.Stack\(\)/.test(s)) return false
    if (!/SetFTSEnabled\(ctx, d, true\)/.test(s)) return false
    if (!/maxImportEntryBytes/.test(s) || !/maxImportZipEntries/.test(s)) return false
    if (!/readLimitedEntry/.test(s)) return false
    const j = s.indexOf('ftsOff := false')
    return j > 0 && /defer func\(\) \{[\s\S]{0,500}?ftsOff/.test(s.slice(j))
  })()],

  ['P331 附件清理删前复查全库引用，删笔记不误标共享附件', (() => {
    const a = read('internal/services/attachmentService.go')
    const n = read('internal/services/noteWrite.go')
    if (!a || !n) return false
    if (!/func filterOrphanVictims/.test(a)) return false
    if (!/func reinsertOrphanAttachment/.test(a)) return false
    if (!/trash_retain_days/.test(a)) return false
    const i = n.indexOf('func markOrphaned(')
    if (i < 0) return false
    const body = n.slice(i, n.indexOf('\n}', i))
    // 【第二十一轮】引用谓词收口到 noteRefsAttachmentExpr：正文 + **封面**。
    // 原来这里断言的是裸 `instr(metadata`，那会把 imageSizes 的键也当成引用。
    return /id NOT IN/.test(body) && /noteRefsAttachmentExpr\("notes", "\?"\)/.test(body) &&
      !/instr\(metadata/.test(body)
  })()],

  ['P332 冲突「放弃我的修改」先留副本，建不出来就不丢弃', (() => {
    const ed = read(ED)
    if (!ed) return false
    const i = ed.indexOf("if (action === 'theirs')")
    if (i < 0) return false
    const body = ed.slice(i, ed.indexOf('save.settleConflict', i))
    return /api\.post\('\/api\/notes'/.test(body) && /conflict\.value = p/.test(body)
  })()],

  ['P333 旁路 metadata 写统一递增 version（防跨设备静默覆盖）', (() => {
    for (const f of [
      'internal/services/coverService.go',
      'internal/services/noteAdvanced.go',
      'internal/services/taskService.go',
      // 【第二十四轮】导入流水线此前漏了：后台任务第一趟就把笔记写进库，
      // 后面改写正文 / metadata 却不递增 version ⇒ 客户端拿旧 version
      // 一次 PUT 就把资源本地化的结果静默覆盖。
      'internal/services/importService.go',
    ]) {
      const s = read(f)
      if (!s || !/version = version \+ 1/.test(s)) return false
    }
    const im = read('internal/services/importService.go')
    // 三处旁路写（资源改写 / 链接重写 / metadata 重映射）一处都不能漏。
    if ((im.match(/UPDATE notes SET[^\n]*version = version \+ 1/g) || []).length < 3) return false
    return true
  })()],

  /* ═══ 第十七轮（续）：版本快照引用 / 磁盘对账 / 封面回收 / 合并语义 ═══════ */

  /*
   * 用户报的"已知差异"里最危险的一条：版本快照的正文是 zlib 压缩的 BLOB，
   * 清理任务只看 notes.content / notes.metadata ⇒ 恢复历史版本后图片裂图，
   * 且物理文件已不可恢复。判据要钉住三件事：写入时建索引、清理前查版本、
   * 恢复版本时把已进队列的附件拉回来。
   */
  ['P334 版本快照参与附件引用判定（历史版本仍引用 ⇒ 不删物理文件）', (() => {
    const mig = read('internal/db/migrations/013_version_attach_refs.sql')
    const v = read('internal/services/versionService.go')
    const a = read('internal/services/attachmentService.go')
    if (!mig || !v || !a) return false
    if (!/ALTER TABLE note_versions ADD COLUMN attach_refs TEXT/.test(mig)) return false
    if (!/func extractAttachRefs/.test(v)) return false
    if (!/extractAttachRefs\(content\)/.test(v)) return false
    if (!/func versionRefNote/.test(a)) return false
    if (!/FROM note_versions WHERE instr\(attach_refs, \?\) > 0/.test(a)) return false
    if (!/func versionRefsPending/.test(a)) return false
    const i = a.indexOf('func filterOrphanVictims(')
    if (i < 0) return false
    const body = a.slice(i, a.indexOf('\nfunc ', i + 10))
    if (!/versionRefNote\(ctx, conn, v\.UID\)/.test(body)) return false
    if (!/versionRefsPending\(ctx, conn\)/.test(body)) return false
    // 恢复历史版本 → 正文里重新出现的附件必须离开待清理队列。
    // 第二十轮起统一走 rebindOrphanAttachments（正文 + metadata 同一出口，
    // 与保存路径共用），不再在回滚里自写一份逐条 UPDATE。
    // 【第二十四轮】回滚必须把"保存前"的正文 / metadata 一起传进去：
    // rebind 只拉回**本次新增**的引用，否则用户刚确认删除的图会被一次
    // 无关保存偷偷拉回队列外。
    return /rebindOrphanAttachments\(ctx, conn, noteID,\s*target, alignedMeta, curContent, curMeta\)/.test(v)
  })()],

  /*
   * 「无磁盘孤儿文件对账 GC」：库内删行有 removeIfUnreferenced 兜底，但反方向
   * （盘上有文件、库里没行）此前没有任何任务会扫到 —— 上传中途崩溃即永久垃圾。
   */
  ['P335 磁盘孤儿文件对账（uploads 下无库内记录的旧文件可回收，且有安全阀）', (() => {
    const a = read('internal/services/attachmentService.go')
    const m = read('cmd/server/main.go')
    if (!a || !m) return false
    if (!/func SweepOrphanFiles/.test(a)) return false
    if (!/orphanFileGrace = 24 \* time\.Hour/.test(a)) return false
    if (!/filepath\.Walk\(uploads/.test(a)) return false
    // 安全阀：库内 filepath 必须**全部**在当前 uploads 下才允许按"库里没有"删文件。
    // 只判"一条都不在"会漏掉混合路径写法（相对 + 绝对启动）——那种情况会把相对
    // 写法的行当成孤儿，删掉仍在用的附件。
    if (!/under < len\(known\)/.test(a)) return false
    const i = m.indexOf('孤儿附件清理')
    if (i < 0) return false
    const body = m.slice(i, m.indexOf('每日统计清理', i))
    return /SweepOrphanFiles\(c, store\.TaskDB, cfg\.DataDir\)/.test(body)
  })()],

  /*
   * 「封面更换后旧附件延迟到笔记彻底删除才回收」：旧行一直挂在 note_id 上，
   * 既不进 GC 也删不掉，用户反复换封面就只增不减（5.10 明令要避免）。
   */
  ['P336 替换封面后旧附件进待清理队列（零引用时）', (() => {
    const c = read('internal/services/coverService.go')
    const n = read('internal/services/noteWrite.go')
    if (!c || !n) return false
    if (!/func ReleaseReplacedCover/.test(c)) return false
    // 【第二十六轮】与 ReleaseRemovedBodyAttachments 同源：现行零引用即可进队列。
    if (!/currentAttachmentRefNote\(ctx, d, oldUID\)/.test(c)) return false
    const bareC = c.replace(/\/\*[\s\S]*?\*\//g, '').replace(/^\s*\/\/.*$/gm, '')
    if (/CountAttachmentRefsWithVersions/.test(bareC)) return false
    const i = n.indexOf('func UpdateNote(')
    if (i < 0) return false
    const body = n.slice(i, n.indexOf('// ── 回收站', i))
    if (!/ReleaseReplacedCover\(ctx, d, oldMeta, string\(n\.Metadata\), now\)/.test(body)) return false
    // 必须在提交之后调用（标记 orphan 是另一笔写事务，失败不该回滚保存）
    return body.indexOf('ReleaseReplacedCover') > body.indexOf('committed = true')
  })()],

  /*
   * 「合并未合并源标签」：标签是 SQLite 元数据、不是正文，合并时目标必须继承
   * 源的标签集合（并集去重），否则源进回收站后分类信息等于被埋掉。
   * 「合并未插分隔标记」**不是缺陷**：1.2 把合并正文写死为
   * `content += "\n\n" + source.content`，插 `---` 属于额外的正文改写。
   */
  ['P337 合并继承源标签（并集去重），正文不插分隔标记', (() => {
    const s = read('internal/services/noteAdvanced.go')
    if (!s) return false
    const i = s.indexOf('func MergeNotes(')
    if (i < 0) return false
    const body = s.slice(i, s.indexOf('\nfunc ', i + 10))
    if (!/INSERT OR IGNORE INTO note_tags\(note_id, tag_id\)\s+SELECT \?, tag_id FROM note_tags WHERE note_id = \?/.test(body)) {
      return false
    }
    const bare = body.replace(/\/\*[\s\S]*?\*\//g, '')
    if (!/tgt\.Content \+ "\\n\\n" \+ srcPart/.test(bare)) return false
    // 反向：拼接里不许出现分隔标记
    return !/---/.test(bare)
  })()],
  ['P338 版本裁剪是全局定时任务（5.9 / 5.12），不是只在保存时按篇', (() => {
    // 5.9「清理 | 定时任务 | 启动时 + 每 24 h」+ 5.12 后台任务清单都列了版本裁剪。
    // 只挂在保存路径上时，长期不编辑的笔记版本永不过期（history_retain_days 调小也不生效）。
    const vs = read('internal/services/versionService.go')
    if (!vs) return false
    const i = vs.indexOf('func PruneAllVersions(')
    if (i < 0) return false
    const body = vs.slice(i, vs.indexOf('\nfunc ', i + 10))
    // 按天：全库一条 DELETE（不能带 note_id 条件，否则又变回按篇）
    if (!/DELETE FROM note_versions WHERE created_at < \?/.test(body)) return false
    // 按量：先找出确实超限的笔记，再逐篇裁到最近 maxN 条
    if (!/HAVING COUNT\(\*\) > \?/.test(body)) return false
    if (!/ORDER BY id DESC LIMIT \?/.test(body)) return false
    // 两个上限都必须从偏好读，且与 pruneVersions 同源 key
    if (!/history_retain_days/.test(body) || !/history_max_versions/.test(body)) return false

    const main = read('cmd/server/main.go')
    if (!main) return false
    if (!/services\.PruneAllVersions\(c, store\.TaskDB/.test(main)) return false
    const ai = main.indexOf('Name: "版本历史裁剪')
    if (ai < 0) return false
    // 必须排在孤儿附件清理之前：被裁掉的版本会带走附件的"版本引用"保护，
    // 同一轮里让 GC 看到这批失去引用的附件。顺序反了不会出错，但会白等一天。
    const gi = main.indexOf('Name: "孤儿附件清理')
    if (gi < 0 || ai > gi) return false
    return /Hour: 4/.test(main.slice(ai, gi))
  })()],
  ['P339 附件宽限期与回收站解耦（5.2.2），不取两者较大值', (() => {
    const svc = read('internal/services/attachmentService.go')
    if (!svc) return false
    const i = svc.indexOf('func PruneOrphanAttachments(')
    if (i < 0) return false
    const body = svc.slice(i, svc.indexOf('\nfunc ', i + 10))
    if (!/days := prefInt\(ctx, d, "attachment_retain_days", 30\)/.test(body)) return false
    // 反向断言前先剥注释：本轮的解释性注释里就写着 trash_retain_days。
    const bare = body.replace(/\/\*[\s\S]*?\*\//g, '').replace(/^\s*\/\/.*$/gm, '')
    return !/trash_retain_days/.test(bare)
  })()],
  ['P340 未使用附件补标只看现行引用（版本引用不挡进队列，只挡物理删除）', (() => {
    const svc = read('internal/services/attachmentService.go')
    if (!svc) return false
    const i = svc.indexOf('func MarkUnusedAttachments(')
    if (i < 0) return false
    const body = svc.slice(i, svc.indexOf('\nfunc ', i + 10))
    const bare = body.replace(/\/\*[\s\S]*?\*\//g, '').replace(/^\s*\/\/.*$/gm, '')
    // 目标恰好是"note_id 还挂着、orphaned_at 还是 NULL"的缝隙
    if (!/a\.note_id IS NOT NULL/.test(body) || !/a\.orphaned_at IS NULL/.test(body)) return false
    // 被显式保留的（恢复关联写入 kept_at）不在此列，否则恢复动作第二天就失效
    if (!/a\.kept_at IS NULL/.test(body)) return false
    // 引用谓词必须与删除守卫同源：正文 + **封面**（少一处就会出现"在用却被标"）
    if (!/noteRefsAttachmentExpr\("n", "a\.uid"\)/.test(body)) return false
    // 宽限：新上传还没插进正文的图不能被判成未使用
    if (!/unusedAttachGrace/.test(body)) return false
    // 【第二十六轮】旧口径把历史版本引用也当成"在用" ⇒ 用户删掉正文里的图后，
    // 保存动作留下的旧版本会让这张图永远不进队列。剥注释后不许出现版本闸门。
    if (/note_versions/.test(bare) || /versionRefsPending/.test(bare)) return false
    // 必须真的挂在定时任务上，否则是死代码
    const pi = svc.indexOf('func PruneOrphanAttachments(')
    if (pi < 0) return false
    const pbody = svc.slice(pi, svc.indexOf('\nfunc ', pi + 10))
    return /MarkUnusedAttachments\(ctx, conn, now, \d+\)/.test(pbody)
  })()],
  ['P341 重新被引用即拉回队列：保存与版本回滚共用同一出口', (() => {
    const svc = read('internal/services/attachmentService.go')
    if (!svc) return false
    const i = svc.indexOf('func rebindOrphanAttachments(')
    if (i < 0) return false
    const body = svc.slice(i, svc.indexOf('\nfunc ', i + 10))
    if (!/SET note_id = \?, orphaned_at = NULL/.test(body)) return false
    if (!/orphaned_at IS NOT NULL/.test(body)) return false
    if (!/instr\(\?, uid\) > 0/.test(body)) return false
    // 【第二十四轮】两处调用都必须把"保存前"的正文 / metadata 一起传进去。
    const nw = read('internal/services/noteWrite.go')
    if (!nw || !/rebindOrphanAttachments\(ctx, conn, id,\s*in\.Content, meta, curContent, curMeta\)/.test(nw)) return false
    const vs = read('internal/services/versionService.go')
    if (!vs || !/rebindOrphanAttachments\(ctx, conn, noteID,\s*target, alignedMeta, curContent, curMeta\)/.test(vs)) return false
    // 反向：回滚路径不许再自写一份逐条 UPDATE（两处口径正是老毛病）
    const vi = vs.indexOf('func RestoreVersion(')
    if (vi < 0) return false
    const vbody = vs.slice(vi, vs.indexOf('\nfunc ', vi + 10))
    return !/UPDATE attachments SET note_id = \?, orphaned_at = NULL/.test(vbody)
  })()],

  /* ═══ 第二十一轮：附件生命周期（引用口径 / 保留意图 / 上传自愈 / 对账安全阀）════ */

  /*
   * metadata 里除了 cover 还有 imageSizes（以附件 uid 为键的尺寸档位）。
   * 用 instr(整段 metadata) 判引用会让"正文删了图、尺寸键还在"的附件**永久**既进不了
   * 待清理队列也不会被删 —— 磁盘只增不减。判据钉住：只有 cover 算引用，且四处调用点
   * 共用同一个谓词函数（不能各写一套）。
   */
  ['P342 附件引用只认正文 + 封面，imageSizes 不算引用（否则永久漏删）', (() => {
    const svc = read('internal/services/attachmentService.go')
    if (!svc) return false
    if (!/func noteCoverExpr\(/.test(svc)) return false
    // 取 cover 必须走 json_extract + json_valid（坏 JSON 不能让整条 SQL 报错）
    if (!/json_extract\(CASE WHEN json_valid\(/.test(svc)) return false
    if (!/\$\.cover/.test(svc)) return false
    if (!/func noteRefsAttachmentExpr\(/.test(svc)) return false
    // 三处判定共用谓词
    if (!/noteCoverExpr\("notes"\)/.test(svc)) return false
    if (!/noteRefsAttachmentExpr\("notes", "\?"\)/.test(svc)) return false
    if (!/noteRefsAttachmentExpr\("n", "a\.uid"\)/.test(svc)) return false
    // 反向：不许再出现对整段 metadata 的 instr（注释里提到不算，先剥注释）
    const bare = svc.replace(/\/\*[\s\S]*?\*\//g, '').replace(/^\s*\/\/.*$/gm, '')
    return !/instr\([\w.]*metadata/.test(bare)
  })()],

  ['P343 「恢复关联」写入 kept_at，未使用补标不再把它推回队列', (() => {
    const mig = read('internal/db/migrations/014_attachment_kept.sql')
    if (!mig || !/ADD COLUMN kept_at TEXT/.test(mig)) return false
    const svc = read('internal/services/attachmentService.go')
    if (!svc) return false
    // 恢复关联：清 orphaned_at + 写 kept_at
    const ri = svc.indexOf('func RestoreAttachment(')
    if (ri < 0) return false
    const rbody = svc.slice(ri, svc.indexOf('\nfunc ', ri + 10))
    if (!/SET note_id = \?, orphaned_at = NULL, kept_at = \?/.test(rbody)) return false
    // 未使用补标必须跳过被显式保留的行
    const mi = svc.indexOf('func MarkUnusedAttachments(')
    if (mi < 0) return false
    const mbody = svc.slice(mi, svc.indexOf('\nfunc ', mi + 10))
    if (!/a\.kept_at IS NULL/.test(mbody)) return false
    // 显式删除 → 保留意图失效（第二十四轮起两个入口共用 markOrphanWithIntent）
    const oi = svc.indexOf('func markOrphanWithIntent(')
    if (oi < 0) return false
    const obody = svc.slice(oi, svc.indexOf('\nfunc ', oi + 10))
    if (!/kept_at = NULL/.test(obody)) return false
    if (!/func MarkOrphan\(/.test(svc) || !/func MarkOrphanForced\(/.test(svc)) return false
    // 笔记被彻底删除 → 同样清掉（保留的依据已不存在）
    const nw = read('internal/services/noteWrite.go')
    if (!nw) return false
    const ni = nw.indexOf('func markOrphaned(')
    if (ni < 0) return false
    const nbody = nw.slice(ni, nw.indexOf('\n}', ni))
    return /kept_at = NULL/.test(nbody)
  })()],

  /*
   * 上传时的 sha256 去重只说明"库里有行"，不代表**盘上文件还在**（手工删过 uploads /
   * 数据目录搬过）。照旧复用那条悬空路径，新附件一出生就 404 —— 而"重新上传同一张图"
   * 恰恰应该修好它。判据：复用前必须确认文件存在，否则改用自己的新文件并纠正存量行。
   */
  ['P344 上传去重先确认文件真的在，否则自愈（新附件不能一出生就 404）', (() => {
    const svc = read('internal/services/attachmentService.go')
    if (!svc) return false
    if (!/func fileExists\(/.test(svc)) return false
    const ui = svc.indexOf('func Upload(')
    if (ui < 0) return false
    const body = svc.slice(ui, svc.indexOf('\n// checkFreeSpace', ui))
    if (!/case fileExists\(existing\):/.test(body)) return false
    if (!/UPDATE attachments SET filepath = \? WHERE sha256 = \?/.test(body)) return false
    // 事务失败要撤掉本次 rename 出来的文件，但**不能**删去重复用到的别人文件
    if (!/if renamed \{/.test(body)) return false
    return /os\.Remove\(finalPath\)/.test(body)
  })()],

  ['P345 磁盘对账基线：库里路径必须**全部**在当前 uploads 下才允许删', (() => {
    const svc = read('internal/services/attachmentService.go')
    if (!svc) return false
    const i = svc.indexOf('func SweepOrphanFiles(')
    if (i < 0) return false
    const body = svc.slice(i, svc.indexOf('\nfunc ', i + 10))
    // 原来只判 under == 0；路径形态不一致时会误删"看起来不在这棵树下"的行
    if (/under == 0/.test(body)) return false
    return /under < len\(known\)/.test(body)
  })()],

  ['P347 磁盘对账两侧路径都先归一成绝对路径（否则安全阀会永久拦住对账）', (() => {
    const svc = read('internal/services/attachmentService.go')
    if (!svc) return false
    // absKey 必须真的解析绝对路径，而不是只做 Clean
    const ai = svc.indexOf('func absKey(')
    if (ai < 0) return false
    const absBody = svc.slice(ai, svc.indexOf('\nfunc ', ai + 10))
    if (!/filepath\.Abs\(/.test(absBody)) return false
    const i = svc.indexOf('func SweepOrphanFiles(')
    if (i < 0) return false
    const body = svc.slice(i, svc.indexOf('\nfunc ', i + 10))
    // 库里路径、uploads 基线、Walk 出来的路径三处都要走同一个归一函数：
    // 混着用 pathKey 会让"相对 vs 绝对"重新变成两棵树，安全阀每轮都拦下，
    // 结果是**永远不删**（磁盘只增不减），且没有任何报错提示用户。
    if (/k := pathKey\(p\)/.test(body)) return false
    if (/pathKey\(uploads\)/.test(body)) return false
    if (!/absKey\(p\)/.test(body)) return false
    if (!/absKey\(uploads\)/.test(body)) return false
    return /known\[absKey\(path\)\]/.test(body)
  })()],

  ['P348 复用同类去重行时也要纠正悬空 filepath（不能只修自愈那一支）', (() => {
    const svc = read('internal/services/attachmentService.go')
    if (!svc) return false
    const ui = svc.indexOf('func Upload(')
    if (ui < 0) return false
    const body = svc.slice(ui, svc.indexOf('\n// checkFreeSpace', ui))
    // 同 sha256 的另一行文件是好的 ⇒ 走"复用"分支，自愈分支不执行；
    // 此时本篇那行的 filepath 仍可能是悬空的（上传 200、取图 404）。
    if (!/!fileExists\(exPath\) && fileExists\(path\)/.test(body)) return false
    return /UPDATE attachments SET filepath = \? WHERE uid = \?/.test(body)
  })()],

  ['P346 版本引用索引同时认 /api/attachments/ 与 attachment:// 两种形态', (() => {
    const vs = read('internal/services/versionService.go')
    if (!vs) return false
    if (!/const attachScheme = "attachment:\/\/"/.test(vs)) return false
    if (!/attachRefPrefixes = \[\]string\{attachRefPrefix, attachScheme\}/.test(vs)) return false
    const i = vs.indexOf('func extractAttachRefs(')
    if (i < 0) return false
    const body = vs.slice(i, vs.indexOf('\nfunc ', i + 10))
    return /range attachRefPrefixes/.test(body)
  })()],

  ['P349 硬删笔记的版本引用查询：占位符顺序必须与 SQL 文本一致', (() => {
    const nw = read('internal/services/noteWrite.go')
    if (!nw) return false
    const i = nw.indexOf('func markOrphaned(')
    if (i < 0) return false
    // **先剥注释**：上面的说明里逐字引用了错误写法，不剥就会把"解释"当成
    // "还在用旧写法"，判据必然假红（第 17 轮 P304 同一坑）。
    const body = nw
      .slice(i, nw.indexOf('\nfunc ', i + 10))
      .replace(/^[\t ]*\/\/.*$/gm, '')
    // 第 23 轮的真缺陷：SQL 写成 instr(...) 在前、NOT IN 在后，而参数是先 ids
    // 后 uid 串 —— 两个占位符错位。SQLite 把被删笔记的数字 id 当文本做子串
    // 匹配，于是"某个历史版本的 attach_refs 里恰好含这个数字字符"的**无关
    // 笔记**被当成引用者，附件被重绑到它名下；真正引用它的笔记被跳过。
    // 这种错误不报错、不进日志，只能靠"文本顺序与参数顺序同源"钉住。
    if (/WHERE instr\(attach_refs, \?\) > 0 AND note_id NOT IN/.test(body)) return false
    if (!/WHERE note_id NOT IN \(%s\) AND instr\(attach_refs, \?\) > 0/.test(body)) return false
    // 参数仍必须是 [ids…, " uid "]，与上面的文本同序。
    return /append\(toArgs\(ids\), " "\+c\.uid\+" "\)/.test(body)
  })()],

  ['P350 用户显式删除写入 force_deleted_at（并清掉 kept_at 的对立意图）', (() => {
    const svc = read('internal/services/attachmentService.go')
    if (!svc) return false
    const i = svc.indexOf('func markOrphanWithIntent(')
    if (i < 0) return false
    const body = svc.slice(i, svc.indexOf('\nfunc ', i + 10))
    if (!/force_deleted_at = \?/.test(body)) return false
    if (!/if forced \{/.test(body) || !/forceVal = now/.test(body)) return false
    // 两个意图不能同时存在：用户删了就不该还带着"我要留着"。
    return /kept_at = NULL/.test(body)
  })()],

  ['P351 清理时对用户显式删除的行跳过复查（否则队列条目静默消失但磁盘没变）', (() => {
    const svc = read('internal/services/attachmentService.go')
    if (!svc) return false
    const i = svc.indexOf('func filterOrphanVictims(')
    if (i < 0) return false
    const body = svc.slice(i, svc.indexOf('\nfunc ', i + 10)).replace(/^[\t ]*\/\/.*$/gm, '')
    if (!/v\.ForceDeletedAt\.Valid \{/.test(body)) return false
    // 跳过必须发生在"查引用"之前，否则等于没跳过。
    const a = body.indexOf('v.ForceDeletedAt.Valid')
    const b = body.indexOf('versionRefNote(ctx, conn, v.UID)')
    return a >= 0 && b >= 0 && a < b
  })()],

  ['P352 CountAttachmentRefs 的 Total 含历史版本（否则 409 不告知版本引用）', (() => {
    const svc = read('internal/services/attachmentService.go')
    if (!svc) return false
    if (!/func \(r AttachmentRefs\) Total\(\) int \{ return r\.Notes \+ r\.Covers \+ r\.Versions \}/.test(svc)) {
      return false
    }
    const i = svc.indexOf('func CountAttachmentRefs(')
    if (i < 0) return false
    const body = svc.slice(i, svc.indexOf('\nfunc ', i + 10))
    if (!/note_versions/.test(body)) return false
    // 版本匹配必须是 " uid "（两端定界），裸 uid 会把 uid A 误判成 uid B
    return /" "\+uid\+" "/.test(body) || /, " "\+uid\+" "\)/.test(body)
  })()],

  ['P353 409 文案把"历史版本"也算进引用（用户才能判断后果）', (() => {
    const h = read('internal/handlers/attachmentHandler.go')
    if (!h) return false
    const i = h.indexOf('func inUseMessage(')
    if (i < 0) return false
    const body = h.slice(i, h.indexOf('\nfunc ', i + 10)).replace(/^[\t ]*\/\/.*$/gm, '')
    return /r\.Versions/.test(body) && /历史版本/.test(body)
  })()],

  /*
   * 【第二十四轮】四类真实缺陷的静态钉子。这里每一条都同时带**反向断言**：
   * 旧写法（整篇匹配 / 无条件 force / 只认一种链接形态）一旦回来就红。
   */
  ['P354 重新引用只认「本次新增」（不能把用户确认删除的图拉回队列外）', (() => {
    const a = read('internal/services/attachmentService.go')
    const w = read('internal/services/noteWrite.go')
    if (!a || !w) return false
    const i = a.indexOf('func rebindOrphanAttachments(')
    if (i < 0) return false
    const body = a.slice(i, a.indexOf('\nfunc ', i + 10)).replace(/^[\t ]*\/\/.*$/gm, '')
    if (!/oldContent, oldMeta string/.test(body)) return false
    if (!/AND instr\(\?, uid\) = 0/.test(body)) return false
    if (!/force_deleted_at = NULL/.test(body)) return false
    // 旧写法：整篇新正文匹配，不比较保存前的状态。
    if (/AND \(instr\(\?, uid\) > 0 OR instr\(\?, uid\) > 0\)/.test(body)) return false
    return /rebindOrphanAttachments\(ctx, conn, id,\s*in\.Content, meta, curContent, curMeta\)/.test(w)
  })()],

  ['P355 系统标记一律清掉 force（只有 409 确认才有权跳过复查）', (() => {
    const a = read('internal/services/attachmentService.go')
    const w = read('internal/services/noteWrite.go')
    const h = read('internal/handlers/attachmentHandler.go')
    if (!a || !w || !h) return false
    const part = (s, name) => {
      const i = s.indexOf('func ' + name + '(')
      if (i < 0) return ''
      return s.slice(i, s.indexOf('\nfunc ', i + 10))
    }
    for (const fn of ['MarkUnusedAttachments', 'PruneOrphanAttachments', 'filterOrphanVictims']) {
      if (!/force_deleted_at = NULL/.test(part(a, fn))) return false
    }
    const mo = part(w, 'markOrphaned')
    if ((mo.match(/force_deleted_at = NULL/g) || []).length < 2) return false
    // 系统入口必须走 forced=false，用户入口走 forced=true。
    if (!/MarkOrphan\([\s\S]{0,400}?markOrphanWithIntent\(ctx, d, uid, now, false\)/.test(a)) return false
    if (!/MarkOrphanForced\([\s\S]{0,300}?markOrphanWithIntent\(ctx, d, uid, now, true\)/.test(a)) return false
    if (!/if force \{\s*mark = services\.MarkOrphanForced/.test(h)) return false
    // 旧写法：无条件下发用户显式删除意图。
    const di = h.indexOf('func (h *AttachmentHandler) Delete(')
    const dbody = h.slice(di, h.indexOf('\nfunc ', di + 10))
    return !/if err := services\.MarkOrphan\(/.test(dbody)
  })()],

  ['P356 复制 / 合并 / 导入共用两种附件链接形态的改写出口', (() => {
    const n = read('internal/services/noteAdvanced.go')
    const im = read('internal/services/importService.go')
    if (!n || !im) return false
    const part = (s, name) => {
      const i = s.indexOf('func ' + name + '(')
      if (i < 0) return ''
      return s.slice(i, s.indexOf('\nfunc ', i + 10))
    }
    const dup = part(n, 'DuplicateNote')
    // 【第 29 轮】正文改号收口到 URL 段专用出口；metadata 是结构化 JSON，
    // 仍走底层 rewriteAttachmentLinks。三处正文调用点必须**都**用新出口，
    // 漏一处就会在复制 / 合并 / 导入时改坏代码区与裸文本示例。
    if (!/rewriteBodyAttachmentLinks\(content, idMap\)/.test(dup)) return false
    if (!/rewriteAttachmentLinks\(meta, idMap\)/.test(dup)) return false
    if (!/rewriteBodyAttachmentLinks\(srcPart, attIdMap\)/.test(part(n, 'MergeNotes'))) return false
    const link = part(im, 'rewriteNoteLinks')
    if (!/rewriteBodyAttachmentLinks\(body, uidMap\)/.test(link)) return false
    const rb = part(n, 'rewriteBodyAttachmentLinks')
    if (!/scanMarkdownURLs\(body\)/.test(rb) || !/scanHTMLURLs\(body\)/.test(rb) ||
      !/scanRefDefURLs\(body\)/.test(rb) ||
      !/rewriteAttachmentLinks\(body\[u\.start:u\.end\], idMap\)/.test(rb)) return false
    // 旧写法：导入侧自己拼 /api/attachments/ 字符串，漏掉 attachment://。
    return !/ReplaceAll\(body, `\/api\/attachments\/`/.test(link)
  })()],

  ['P357 全场景功能测试必须在册（删测试 = 红）', (() => {
    const t = read('internal/services/attachmentRound24_test.go')
    if (!t) return false
    for (const name of [
      'TestForcedDeleteSurvivesUnrelatedSave',
      'TestRebindOnNewReferenceClearsForcedIntent',
      'TestCoverReleaseIsNotAForcedDelete',
      'TestMarkUnusedClearsForcedIntent',
      'TestDuplicateRewritesAttachmentSchemeLink',
      'TestMergeRewritesAttachmentSchemeLink',
      'TestVersionRefCountIsDistinctNotes',
    ]) {
      if (!t.includes('func ' + name + '(')) return false
    }
    return true
  })()],

  ['P358 历史版本引用按「篇数」统计（409 文案不低估后果）', (() => {
    const a = read('internal/services/attachmentService.go')
    if (!a) return false
    const i = a.indexOf('func CountAttachmentRefs(')
    if (i < 0) return false
    const body = a.slice(i, a.indexOf('\nfunc ', i + 10))
    // 旧写法 LIMIT 1 子查询恒返回 0/1，两篇笔记都引用时只报"1 篇"。
    if (/LIMIT 1\)\)/.test(body)) return false
    return /COUNT\(DISTINCT note_id\) FROM note_versions/.test(body)
  })()],

  ['P359 端到端验收探针在册（seed 全场景 + timing 定时任务）', (() => {
    const p = read('tmp/r24-func.mjs')
    const db = read('tmp/r24db.py')
    if (!p || !db) return false
    for (const key of ["PHASE === 'seed'", "PHASE === 'timing'",
      'D13 【本轮修复】', 'E11 【本轮修复】', 'F03 【本轮修复】',
      'B05 仅改标题', 'H05 【本轮修复】', 'T14 队列 count']) {
      if (!p.includes(key)) return false
    }
    return /CREATE|snapshot/.test(db) && /--cmd/.test(db)
  })()],

  // ── 第二十五轮：编辑器工具栏「插入本地图片 / 附件」────────────────────
  ['P360 工具栏「插入图片」必须唤起本地文件选择（不再只插 markdown 占位）', (() => {
    const s = read(ED)
    if (!s) return false
    return s.includes("name: 'pickImage', label: '插入图片'")
      && s.includes("openFilePicker(name === 'pickImage' ? 'image' : 'file')")
      && s.includes('input.click()')
      && s.includes('ref="imageFileInput"')
      && /@change="onPickedFiles\(\$event, 'image'\)"/.test(s)
      // 动作不是 CM6 命令：漏拦截会变成"点了没反应"的假按钮。
      && !s.includes("runCommand(view, 'pickImage')")
  })()],

  ['P361 「插入附件」在桌面下拉与移动第二行都在册（触屏不缺能力）', (() => {
    const s = read(ED)
    if (!s) return false
    const hits = (s.match(/name: 'pickAttachment', label: '插入附件'/g) ?? []).length
    return hits >= 2
      && s.includes('ref="attachFileInput"')
      && /@change="onPickedFiles\(\$event, 'file'\)"/.test(s)
      && s.includes('multiple')
  })()],

  ['P362 两种 accept 与服务端白名单同源，上传只复用既有 insertUploads 一条链路', (() => {
    const s = read(ED)
    const UP = 'web/src/composables/useImageUpload.ts'
    const u = read(UP)
    if (!s || !u) return false
    if (!s.includes(':accept="IMAGE_ACCEPT"') || !s.includes(':accept="FILE_ACCEPT"')) return false
    if (!u.includes('export const IMAGE_ACCEPT') || !u.includes('export const FILE_ACCEPT')) return false
    if (!u.includes('export function filterPickedFiles')) return false
    // 「反向断言先剥注释」：本轮注释里逐字写了被禁掉的 image/* 通配。
    if (!hasntCode(UP, 'image/*')) return false
    // 不许为工具栏再写第二份上传实现（paste / drop / 按钮共用一条）。
    if (((s.match(/uploadFile\(/g) ?? []).length) !== 1) return false
    return s.includes('insertUploads(picked, pos)') && s.includes('markupFor(a, file.name)')
  })()],

  ['P363 加本地能力不得删掉网络图片入口（URL 图片仍是独立命令）', (() => {
    const s = read(ED)
    const c = read('web/src/editor/commands.ts')
    const t = read('web/tests/toolbar-selection.test.ts')
    if (!s || !c || !t) return false
    return s.includes("name: 'image', label: '网络图片'")
      && c.includes("case 'image':") && c.includes('insertImage(view)')
      && t.includes('![图片描述](https://)')
  })()],

  ['P364 第 25 轮前端单测在册（accept / 兜底过滤 / markdown 三种契约）', (() => {
    const t = read('web/tests/editor-insert-file.test.ts')
    if (!t) return false
    for (const k of ['IMAGE_ACCEPT', 'FILE_ACCEPT', 'filterPickedFiles', 'markupFor',
      '![p.png](/api/attachments/']) {
      if (!t.includes(k)) return false
    }
    return true
  })()],

  ['P365 方案书 4.4.2.2 与真实点击验收探针同步在册', (() => {
    const d = read('笔记软件设计方案书v69.md')
    const p = read('tmp/r25-ui.mjs')
    if (!d || !p) return false
    return d.includes('插入附件') && d.includes('网络图片')
      && p.includes('插入图片') && p.includes('setFileInputFiles')
  })()],

  ['P366 上传占位是程序性写入（不把"上传中"存进笔记），且附件占位不冒充图片', (() => {
    const s = read(ED)
    const u = read('web/src/composables/useImageUpload.ts')
    const t = read('web/tests/editor-insert-file.test.ts')
    if (!s || !u || !t) return false
    // 占位插入与失败回滚两处都必须打 annotation；成功替换不带标记才触发落库。
    if (((s.match(/annotations: programmaticChange\.of\(true\)/g) ?? []).length) < 2) return false
    if (!s.includes('placeholderFor(file)')) return false
    return u.includes('export function placeholderFor') && u.includes('export const FILE_PLACEHOLDER')
      && t.includes('placeholderFor') && t.includes('FILE_PLACEHOLDER')
  })()],

  ['P367 慢上传不落库必须有「自证非假绿」的运行时判据', (() => {
    const p = read('tmp/r25-ui.mjs')
    if (!p) return false
    // 只断言「服务端没出现上传中」会假绿：如果延迟压根没命中，上传瞬间完成，
    // 占位早已被替换，服务端本来就不会有占位。故探针必须同时自证三件事：
    //   ① 上传请求确实被拖慢；② 检查时编辑器里仍显示占位（上传还在跑）；
    //   ③ 延迟结束后仍落库为真实附件语法（不是干脆没保存）。
    return p.includes("u.includes('/api/attachments?noteUid=')")
      && p.includes('window.__slowed')
      && p.includes('F02b') && p.includes('F02c')
      && p.includes('F03') && p.includes('F04') && p.includes('F05')
      && p.includes("!during.includes('上传中')")
  })()],

  /*
   * 【第二十六轮】用户实测："在编辑模式把图片的 markdown 语法整个删除 → 附件
   * 管理里既没进待清理、属性面板还列着、界面还说已被笔记引用"。
   * 根因：保存链路只有"重新引用 → 拉回"，没有"移除引用 → 释放"，反向动作完全
   * 押在次日 04:00 的补标上（还被 24h 宽限与旧版本闸门卡住）。
   */
  ['P368 保存 / 回滚时即时释放「本次移除」的附件引用（只认差集，不误伤在用）', (() => {
    const a = read('internal/services/attachmentService.go')
    const n = read('internal/services/noteWrite.go')
    const v = read('internal/services/versionService.go')
    if (!a || !n || !v) return false
    const part = (s, name) => {
      const k = s.indexOf('func ' + name + '(')
      if (k < 0) return ''
      return s.slice(k, s.indexOf('\nfunc ', k + 10))
    }
    const rel = part(a, 'ReleaseRemovedBodyAttachments')
    if (!rel) return false
    // 只处理"旧有 AND 新无"：对整篇新正文匹配会把仅改标题当成删除。
    if (!/removedAttachUIDs\(oldContent, newContent\)/.test(rel)) return false
    const diff = part(a, 'removedAttachUIDs')
    if (!/extractAttachRefs/.test(diff) || !/oldSet, newSet/.test(diff)) return false
    if (!/, still := newSet\[u\]; !still/.test(diff)) return false
    // 全库现行复查 + 系统标记（不许签发 force 许可证）+ 不重写用户显式意图。
    if (!/currentAttachmentRefNote\(ctx, d, uid\)/.test(rel)) return false
    if (!/orphaned_at IS NULL AND kept_at IS NULL/.test(rel)) return false
    if (!/MarkOrphan\(ctx, d, uid, now\)/.test(rel) || /MarkOrphanForced/.test(rel)) return false
    // UpdateNote：保存前正文快照必须跨提交边界带出来，且在提交后调用。
    const un = n.slice(n.indexOf('func UpdateNote('), n.indexOf('// ── 回收站'))
    if (!/var oldContent string/.test(un) || !/oldContent = curContent/.test(un)) return false
    if (!/ReleaseRemovedBodyAttachments\(ctx, d, oldContent, in\.Content, now\)/.test(un)) return false
    if (un.indexOf('ReleaseRemovedBodyAttachments') <= un.indexOf('committed = true')) return false
    // RestoreVersion 同样是一次"正文被改写"，不能只让 UpdateNote 有。
    const rv = v.slice(v.indexOf('func RestoreVersion('), v.indexOf('// alignRestoredMetadata'))
    if (!/oldContent = curContent/.test(rv)) return false
    return /ReleaseRemovedBodyAttachments\(ctx, d, oldContent, n\.Content, now\)/.test(rv)
  })()],

  ['P369 附件管理不许拿 noteUid 冒充「已被笔记引用」（服务端给真实引用状态）', (() => {
    const a = read('internal/services/attachmentService.go')
    const t = read('shared/types.ts')
    const ui = read('web/src/views/AttachmentsView.vue')
    if (!a || !t || !ui) return false
    if (!/Referenced bool `json:"referenced"`/.test(a)) return false
    const li = a.indexOf('func ListAttachments(')
    if (li < 0) return false
    const body = a.slice(li, a.indexOf('\nfunc ', li + 10))
    if (!/EXISTS\(SELECT 1 FROM notes rn WHERE/.test(body)) return false
    if (!/noteRefsAttachmentExpr\("rn", "a\.uid"\)/.test(body)) return false
    if (!/dto\.Referenced = sc\.referenced > 0/.test(body)) return false
    if (!/referenced: boolean/.test(t)) return false
    if (!/function stateLabel\(a: Attachment\)/.test(ui)) return false
    // 反向断言先剥注释：本轮注释里逐字写了被禁掉的旧文案。
    const bare = ui.replace(/\/\*[\s\S]*?\*\//g, '').replace(/<!--[\s\S]*?-->/g, '')
      .replace(/^\s*\/\/.*$/gm, '')
    if (/已被笔记引用/.test(bare)) return false
    return /stateLabel\(a\)/.test(bare)
  })()],

  ['P370 历史版本引用只挡物理删除：保留队列标记、不重绑、并回报 skipped', (() => {
    const a = read('internal/services/attachmentService.go')
    const ui = read('web/src/views/AttachmentsView.vue')
    if (!a || !ui) return false
    const i = a.indexOf('func filterOrphanVictims(')
    if (i < 0) return false
    const body = a.slice(i, a.indexOf('\nfunc ', i + 10))
    if (!/\(\[\]attachRow, int, error\)/.test(body)) return false
    if (!/curID, err := currentAttachmentRefNote/.test(body)) return false
    if (!/verID, err := versionRefNote/.test(body)) return false
    // 现行引用 ⇒ 重绑自愈；仅版本引用 ⇒ held++ 且不重绑。
    if (!/held\+\+/.test(body)) return false
    const verIdx = body.indexOf('verID, err := versionRefNote')
    const heldPart = body.slice(verIdx, body.indexOf('deletable = append', verIdx))
    if (/orphaned_at = NULL/.test(heldPart)) return false
    if (!/PurgeResult struct/.test(a) || !/Skipped int/.test(a)) return false
    if ((a.match(/res\.Skipped \+= h/g) ?? []).length < 1) return false
    return /r\.skipped/.test(ui) && /历史版本引用/.test(ui)
  })()],

  ['P371 第 26 轮单测与真实点击探针同步在册（删除图片 markdown 的用户路径）', (() => {
    const g = read('internal/services/attachmentRound26_test.go')
    const p = read('tmp/r26-ui.mjs')
    if (!g || !p) return false
    for (const k of ['TestDeleteImageMarkdownEntersQueueImmediately',
      'TestUnrelatedSaveDoesNotReleaseImage', 'TestOtherNoteStillUsesImage',
      'TestVersionRefStillEntersQueue', 'TestAttachmentSchemeAlsoReleased',
      'TestRestoreVersionReleasesRemovedImage']) {
      if (!g.includes(k)) return false
    }
    // 真实点击探针必须"回读服务端"，不许只查按钮 / DOM 文案。
    return p.includes('setFileInputFiles') && p.includes('orphans')
      && p.includes("'已被笔记引用'") && p.includes('referenced')
  })()],

  ['P372 立即清理响应必须回报 skipped：service → handler → UI 全链路同源', (() => {
    const h = read('internal/handlers/attachmentHandler.go')
    const ui = read('web/src/views/AttachmentsView.vue')
    const p = read('tmp/r27-industry.mjs')
    if (!h || !ui || !p) return false
    const i = h.indexOf('func (h *AttachmentHandler) PurgeOrphans(')
    if (i < 0) return false
    const body = h.slice(i, h.indexOf('\nfunc ', i + 10))
    // 手写 map 是第 26 轮修复静默失效的根因：service 与 UI 都改了，
    // HTTP 层只透传 deleted / freedBytes，skipped 永远到不了前端。
    // 直接透传 PurgeResult 才能保证以后加字段不会再漏一次。
    if (!/WriteData\(c, res\)/.test(body)) return false
    if (/map\[string\]interface\{\}/.test(body)) return false
    if (!/r\.skipped/.test(ui) || !/skipped: number/.test(ui)) return false
    // 端到端探针必须真的断言这个字段存在且 > 0（不是只看代码里有没有这个字）。
    return p.includes("Object.hasOwn(pr ?? {}, 'skipped')") && p.includes('S4-08')
  })()],

  ['P373 添加/删除附件的行业对照探针在册（上传≠引用、跨笔记、版本保护、不内联执行）', (() => {
    const p = read('tmp/r27-industry.mjs')
    if (!p) return false
    for (const k of ['S1-03 正文没有引用时 referenced=false',
      'S3-03 第二篇仍引用 ⇒ 不进待清理队列',
      'S4-11 内容端点仍 200 且字节一致',
      'S2-06 带 X-Content-Type-Options: nosniff',
      'S4-08 版本引用被如实回报为 skipped',
      // 「本篇附件」两种口径的运行时对照（P374 钉的是代码结构，这里钉行为）。
      'S5-03 referencedBy=B 命中这张图',
      'S5-04 noteUid=B 不命中',
      'S5-07 A 篇不再列出它']) {
      if (!p.includes(k)) return false
    }
    return p.includes('R27-INDUSTRY PASS=')
  })()],

  /*
   * 「本篇附件」≠「本篇上传过」。
   *
   * `?noteUid=` 过滤的是 `attachments.note_id`（上传来源）：解除引用会把它清空，
   * 而别的笔记把 `![](...)` 复制过去用又不会改它。拿它当"本篇附件"，引用方会
   * 看到"本篇还没有附件"（正文里明明有图），跨笔记的 PDF 也拿不到 MIME、被
   * 降级成普通链接。判据四向钉住，缺一条就会静默回退：
   *   ① 服务端有 `referencedBy`，且谓词复用 noteRefsAttachmentExpr（唯一出口）；
   *   ② 两个读端（属性面板 / 预览 MIME 映射）都改用它；
   *   ③ 反向：这两处不许再用 `noteUid=` 顶替；
   *   ④ `noteUid` 的来源语义不许被改坏（上传绑定、"打开来源笔记"仍靠它）。
   */
  ['P374 「本篇附件」按实际引用过滤（referencedBy），不拿上传来源冒充', (() => {
    const svc = read('internal/services/attachmentService.go')
    const h = read('internal/handlers/attachmentHandler.go')
    const t27 = read('internal/services/attachmentRound27_test.go')
    if (!svc || !h || !t27) return false
    if (!/ReferencedBy string/.test(svc)) return false
    const i = svc.indexOf('func ListAttachments(')
    if (i < 0) return false
    const body = svc.slice(i, svc.indexOf('\nfunc ', i + 10))
    if (!/p\.ReferencedBy != ""/.test(body)) return false
    // 引用谓词只许有一个出口；另写一套"正文 + 封面"的字符串拼接必然漂移。
    if (!/noteRefsAttachmentExpr\("rn", "a\.uid"\)/.test(body)) return false
    // 来源语义必须原样保留（P 组别处的"打开来源笔记"与老验收都依赖它）。
    if (!/p\.NoteUID != ""/.test(body)) return false
    if (!/ReferencedBy: c\.Query\("referencedBy"\)/.test(h)) return false
    // 读端：属性面板的「本篇附件（N）」。
    const lr = block('web/src/components/PropertyPanel.vue', 'async function loadRefs(')
    if (!lr || !lr.includes('referencedBy=')) return false
    if (lr.includes('noteUid=')) return false
    // 读端：预览区 PDF 内联所需的 uid→MIME 映射。
    const lm = block('web/src/views/NoteEditorView.vue', 'async function loadAttachmentMimes(')
    if (!lm || !lm.includes('referencedBy=')) return false
    if (lm.includes('noteUid=')) return false
    // 单测必须覆盖"两种口径不串味"这条主线，否则改回 noteUid 也不会变红。
    return t27.includes('TestReferencedByIsNotUploadSource')
      && t27.includes('TestReferencedByHonoursCover')
  })()],

  /*
   * 【第 28 轮 · 大纲点击】大纲快照挂在 200ms 节流上，改动正文后立刻点目录
   * 携带的是旧行号。旧实现按「离旧行号最近的同名标题」猜，重复标题会跳错章
   * （CDP 实测：开头插 100 行后点第 3 个，落到第 1 个）。改为出现序号解析。
   * 反向断言钉在**代码块**上（先剥注释），避免说明文字里引用旧写法造成假红。
   */
  ['P375 大纲点击按出现序号解析当前行号，不再用「最近同名标题」猜', (() => {
    const ol = read('web/src/editor/outline.ts')
    const ip = read(IP)
    const ed = read(ED)
    const t = read('web/tests/outline.test.ts')
    if (!ol || !ip || !ed || !t) return false
    if (!ol.includes('export function resolveOutlineTargetLine(')) return false
    const rb = block('web/src/editor/outline.ts', 'export function resolveOutlineTargetLine(')
    if (!rb.includes('buildOutline(md)') || !rb.includes('seen === occurrence')) return false
    // 面板要把稳定序号传给父级；只传 line/text/level 的旧签名必须消失。
    if (!ip.includes(':data-occ="outlineOccurrences[i]"')) return false
    if (!ip.includes("emit('goto-line', o.line, o.text, o.level, outlineOccurrences[i])")) return false
    if (!/occurrence: number\): void/.test(ip)) return false
    // 编辑态取 live doc、预览态取渲染正文；两者缺一就会有一半形态仍用旧行号。
    if (!ed.includes("import { buildOutline, resolveOutlineTargetLine }")) return false
    const rl = block(ED, 'function resolveOutlineLine(')
    if (!rl.includes('view.state.doc.toString()') || !rl.includes('contentRef.value')) return false
    if (!rl.includes('resolveOutlineTargetLine(md, text, occurrence, n)')) return false
    if (!/function gotoLine\([^)]*occurrence\?: number\)/.test(ed)) return false
    // 反向：旧的「最近距离」启发式不许还留在函数体里。
    const code = stripComments(ED)
    if (!code) return false
    const ci = code.indexOf('function resolveOutlineLine(')
    const cbody = code.slice(ci, code.indexOf('\n}', ci) + 2)
    if (cbody.includes('bestDist') || cbody.includes('Math.abs(ln - target)')) return false
    return t.includes('resolveOutlineTargetLine') && t.includes('第 3 个')
  })()],

  /*
   * 【第 28 轮 · 尺寸变化后大纲监听自愈】CDP 实测：1600→1120 后预览容器重建，
   * `outlineVisible` 真值没变 ⇒ 没有任何 watch 补挂滚动监听，三档滚动高亮恒
   * 停在第 0 项；切一次标签才恢复。修法：容器没就绪时有限次 rAF 补挂 + 在
   * resize / 预览重渲染 / 模式切换后核对容器，换了就重挂。
   */
  ['P376 大纲滚动监听可自愈：重试补挂 + resize/重渲染后核对容器', (() => {
    const ed = read(ED)
    const p = read('tmp/r28-ui.mjs')
    if (!ed || !p) return false
    const attach = block(ED, 'function attachOutlineTracking(')
    if (!attach.includes('outlineAttachTries') || !attach.includes('requestAnimationFrame')) return false
    const ensure = block(ED, 'function ensureOutlineTracking(')
    if (!ensure.includes('outlineScroller === sc')) return false
    if (!ensure.includes('detachOutlineTracking()') || !ensure.includes('attachOutlineTracking()')) return false
    const resize = block(ED, 'function doResize(')
    if (!resize.includes('ensureOutlineTracking()')) return false
    const rendered = block(ED, 'function onPreviewRendered(')
    if (!rendered.includes('ensureOutlineTracking()')) return false
    // 三处调用 + 定义处，少一处就有一条形态仍会静默失效。
    const calls = (ed.match(/ensureOutlineTracking\(\)/g) || []).length
    if (calls < 3) return false
    // 运行时判据必须同时钉住 C（尺寸变化）与 D（重复标题竞态）两条真实缺陷。
    return p.includes('VERIFY_R28_UI') && p.includes('C2 ') && p.includes('D4 ')
  })()],

  /*
   * 【第 29 轮 · 导入导出全面审查】实测暴露的六个真缺陷，逐条钉死。
   * 共同主题：改写必须只落在「链接语法的 URL 段」，元数据 / 结构 / 策略
   * 必须无损往返。判据用函数体切片，避免被注释里的旧写法假红。
   */
  ['P377 portable 导出只改链接 URL 段：代码块 / 裸文本 / 参考式定义三态正确', (() => {
    const s = read('internal/services/exportService.go')
    if (!s) return false
    const i = s.indexOf('func rewriteAttachLinks(')
    if (i < 0) return false
    const b = s.slice(i, s.indexOf('\nfunc ', i + 10)).replace(/\/\/[^\n]*/g, '')
    for (const k of ['stripCode(content)', 'allow := make([]bool, len(content))',
      'scanMarkdownURLs(content)', 'scanHTMLURLs(content)', 'scanRefDefURLs(content)',
      'inLink(abs, len(prefix))', '../attachments/']) {
      if (!b.includes(k)) return false
    }
    // 反向：不许退回「只判断在不在代码区、不判断是不是链接」的旧条件。
    return !b.includes('if inCode || !isUIDLike(uid)')
  })()],

  ['P378 正文附件 uid 改号只落在 URL 段，复制/合并/导入共用同一出口', (() => {
    const n = read('internal/services/noteAdvanced.go')
    const im = read('internal/services/importService.go')
    if (!n || !im) return false
    const part = (s, name) => {
      const i = s.indexOf('func ' + name + '(')
      if (i < 0) return ''
      return s.slice(i, s.indexOf('\nfunc ', i + 10)).replace(/\/\/[^\n]*/g, '')
    }
    const rb = part(n, 'rewriteBodyAttachmentLinks')
    if (!rb) return false
    for (const k of ['scanMarkdownURLs(body)', 'scanHTMLURLs(body)', 'scanRefDefURLs(body)',
      'rewriteAttachmentLinks(body[u.start:u.end], idMap)', 'sort.SliceStable']) {
      if (!rb.includes(k)) return false
    }
    if (!part(n, 'DuplicateNote').includes('rewriteBodyAttachmentLinks(content, idMap)')) return false
    if (!part(n, 'MergeNotes').includes('rewriteBodyAttachmentLinks(srcPart, attIdMap)')) return false
    const link = part(im, 'rewriteNoteLinks')
    if (!link.includes('rewriteBodyAttachmentLinks(body, uidMap)')) return false
    if (link.includes('rewriteAttachmentLinks(body, uidMap)')) return false
    // uid 前缀冲突：长 uid 必须先替换，否则短的会把长的改坏。
    return part(n, 'rewriteAttachmentLinks').includes('len(keys[i]) > len(keys[j])')
  })()],

  ['P379 导出 metadata 保留标签颜色与文件夹，导入侧还原空文件夹/颜色', (() => {
    const e = read('internal/services/exportService.go')
    const im = read('internal/services/importService.go')
    if (!e || !im) return false
    if (!e.includes(`SELECT nt.note_id, t.name, COALESCE(t.color, '')`)) return false
    if (!e.includes('usedTags[t.Name] = t.Color')) return false
    if (!im.includes('restoreExportStructure(ctx, d, src.exportMeta, NowISO())')) return false
    const k = im.indexOf('func restoreExportStructure(')
    const b = im.slice(k, im.indexOf('\nfunc ', k + 10))
    return b.includes('ensureFolderPath') && b.includes('UPDATE tags SET color')
  })()],

  ['P380 assetPolicy=local/keep 绝不联网下载外链', (() => {
    const s = read('internal/services/importService.go')
    if (!s) return false
    if (!s.includes('collectRemoteURLs(res, p.AssetPolicy)')) return false
    const k = s.indexOf('func collectRemoteURLs(')
    const b = s.slice(k, s.indexOf('\nfunc ', k + 10)).replace(/\/\/[^\n]*/g, '')
    if (!b.includes('case resData:') || !b.includes('if policy == "import"')) return false
    // 反向：不许把所有资源（含 resHTTP）原样交给 downloadAll。
    if (s.includes('downloadAll(ctx, p.TempDir, res)')) return false
    const t = read('internal/services/transferRound29_test.go')
    return !!t && t.includes('TestCollectRemoteURLsRespectsPolicy')
  })()],

  ['P381 空 noteUid 的跨笔记引用附件必须落库，报告总数守恒', (() => {
    const s = read('internal/services/importService.go')
    if (!s) return false
    for (const k of ['func attachmentOwnerUID(', 'fallbackNoteUID',
      'attachmentOwnerUID(am.NoteUID, uidMap, fallbackNoteUID)',
      'assetStats.Total = len(res) + len(src.attachments)']) {
      if (!s.includes(k)) return false
    }
    const t = read('internal/services/transferRound29_test.go')
    return !!t && t.includes('TestAttachmentOwnerUIDAllowsEmptyNoteUID')
  })()],

  ['P382 第 29 轮导入导出实测脚本与专项单测在册（删测试 = 红）', (() => {
    const a = read('tmp/r29-import.mjs')
    const b = read('tmp/r29-export.mjs')
    const p = read('tmp/r29-perf.mjs')
    const t = read('internal/services/transferRound29_test.go')
    if (!a || !b || !p || !t) return false
    if (!a.includes("done('R29_IMPORT')") || !b.includes("done('R29_EXPORT')")) return false
    if (!p.includes("done('R29_PERF')") || !p.includes('Q4 30 篇 600KB')) return false
    for (const k of ['TestRewriteAttachLinksSkipsCodeSpans',
      'TestRewriteAttachLinksSkipsBareText', 'TestBuildExportMetaKeepsTagColor',
      'TestCollectRemoteURLsRespectsPolicy', 'TestAttachmentOwnerUIDAllowsEmptyNoteUID',
      'TestRewriteBodyAttachmentLinksOnlyLinkSegments',
      'TestScanRefDefURLsOnlyLinkDefinitions']) {
      if (!t.includes(k)) return false
    }
    return b.includes('W6 portable') && b.includes('X3b') && b.includes('W4b portable')
  })()],

  // ── 第 30 轮：预览版发布（信息泄露 / 版本号 / 主题死角）──────────────

  ['P383 认证页零部署结构（登录/注册/改密页不暴露可执行文件名、CLI、数据目录）', (() => {
    const files = ['web/src/views/LoginView.vue', 'web/src/views/SetupView.vue',
      'web/src/views/ChangePasswordView.vue']
    const leaks = ['reset-password', 'notes-server-', 'linux-amd64', 'windows-amd64',
      '.exe', '可执行文件', '重启服务', 'DATA_DIR', 'notes.db', 'uploads/', 'JWT_SECRET']
    for (const f of files) {
      const s = read(f)
      if (!s) return false
      // 只查模板段：源码注释里允许解释这段历史，否则反向判据会假红。
      const i = s.indexOf('<template>')
      const tpl = i >= 0 ? s.slice(i) : s
      for (const k of leaks) if (tpl.includes(k)) return false
    }
    const set = read('web/src/components/SettingsDialog.vue') || ''
    const j = set.indexOf('<template>')
    const stpl = j >= 0 ? set.slice(j) : set
    return !stpl.includes('reset-password') && !stpl.includes('notes-server-') &&
      !stpl.includes('可执行文件')
  })()],

  ['P384 应用版本号单一真源（SemVer RC / 四处元数据一致 / 鉴权端点 / 关于页）', (() => {
    const v = read('internal/version/version.go')
    if (!v) return false
    const m = v.match(/var Version = "([^"]+)"/)
    if (!m) return false
    const ver = m[1]
    // 本项目只允许 X.Y.Z 或 X.Y.Z-rc.N；RC 阶段必须有预发布序号。
    if (!/^\d+\.\d+\.\d+-rc\.\d+$/.test(ver)) return false
    const pj = JSON.parse(read('web/package.json') || '{}')
    const pl = JSON.parse(read('web/package-lock.json') || '{}')
    const mf = JSON.parse(read('web/public/manifest.json') || '{}')
    if (pj.version !== ver || pl.version !== ver) return false
    if (!pl.packages || pl.packages['']?.version !== ver) return false
    if (mf.version !== ver) return false
    // 备份清单读真源，不许留第二份硬编码版本号。
    const bak = read('internal/services/backupService.go') || ''
    if (!bak.includes('var AppVersion = version.Version')) return false
    if (/AppVersion\s*=\s*"\d/.test(bak)) return false
    // 端点挂鉴权组内（顺序即证明），设置页「关于」真的读它。
    const rt = read('internal/routes/router.go') || ''
    const at = rt.indexOf('api.GET("/version", appInfoH.Info)')
    const au = rt.indexOf('api.Use(middleware.Auth')
    if (at < 0 || au < 0 || at < au) return false
    const sd = read('web/src/components/SettingsDialog.vue') || ''
    if (!(sd.includes("api.get<{ version: string") && sd.includes("'/api/version'") &&
      sd.includes("{ id: 'about'") && sd.includes('appInfo.version'))) return false
    // README 与 version.go 都要求「每次递增同步写 CHANGELOG」，文件必须真的存在，
    // 且当前版本在册 —— 否则那条规则只是一句没人执行的注释。
    const cl = read('CHANGELOG.md') || ''
    return cl.includes('Keep a Changelog') && cl.includes(`[${ver}]`)
  })()],

  ['P385 六套主题关键文字组合全部达到 WCAG 2.1 AA（4.5:1）', (() => {
    const css = read('web/src/styles/tokens.css')
    if (!css) return false
    const ids = new Set(['paper', 'graphite', 'sand', 'graphite-dark', 'midnight', 'espresso'])
    const re = /:root(?:\[data-theme='([^']+)'\])?\s*\{([^}]*)\}/g
    const blocks = []
    let m
    while ((m = re.exec(css))) {
      const id = m[1] || 'paper'
      if (!ids.has(id)) continue // 文件头注释里的示意块
      const vars = {}
      const vr = /--(c-[a-z0-9-]+)\s*:\s*([^;]+);/gi
      let x
      while ((x = vr.exec(m[2]))) vars[x[1]] = x[2].trim()
      if (Object.keys(vars).length < 10) continue // 变量很少的辅助块
      blocks.push({ id, vars })
    }
    if (blocks.length !== 6) return false
    const rgb = (s) => {
      let h = (s || '').replace(/^#/, '')
      if (/^[0-9a-f]{3}$/i.test(h)) h = h.split('').map((c) => c + c).join('')
      if (!/^[0-9a-f]{6}$/i.test(h)) return null
      return [parseInt(h.slice(0, 2), 16), parseInt(h.slice(2, 4), 16), parseInt(h.slice(4, 6), 16)]
    }
    const lum = (c) => {
      const f = (v) => { v /= 255; return v <= 0.03928 ? v / 12.92 : Math.pow((v + 0.055) / 1.055, 2.4) }
      return 0.2126 * f(c[0]) + 0.7152 * f(c[1]) + 0.0722 * f(c[2])
    }
    const ratio = (a, b) => {
      if (!a || !b) return 0
      const l1 = lum(a), l2 = lum(b)
      return (Math.max(l1, l2) + 0.05) / (Math.min(l1, l2) + 0.05)
    }
    const pairs = [
      ['c-text', 'c-bg'], ['c-text', 'c-surface'], ['c-text', 'c-surface-2'],
      ['c-muted', 'c-bg'], ['c-muted', 'c-surface'], ['c-muted', 'c-surface-2'],
      ['c-accent', 'c-surface'], ['c-on-accent', 'c-accent'],
      ['c-on-danger', 'c-danger'], ['c-on-warning', 'c-warning'],
      ['c-success', 'c-surface'], ['c-warning', 'c-surface'], ['c-danger', 'c-surface'],
      ['c-selected-text', 'c-selected'], ['c-outline', 'c-bg'],
      ['c-outline-active', 'c-bg'], ['c-nav-active-fg', 'c-bg'],
    ]
    for (const b of blocks) {
      for (const [fg, bg] of pairs) {
        if (ratio(rgb(b.vars[fg]), rgb(b.vars[bg])) < 4.5) return false
      }
    }
    return true
  })()],

  ['P386 主题死角收口：阴影/灯箱控件零硬编码 + 深色族层次覆盖', (() => {
    const css = read('web/src/styles/tokens.css') || ''
    // 叠在图片上的固定语义色，故意不用 --c-* 前缀（否则 P90 会要求六套覆盖）。
    for (const k of ['--scrim-ctrl-fg:', '--scrim-ctrl-bg:', '--scrim-ctrl-border:']) {
      if (!css.includes(k)) return false
    }
    const di = css.lastIndexOf(':root.dark {')
    if (di < 0) return false
    const dk = css.slice(di, css.indexOf('}', di))
    for (const k of ['--scrim:', '--shadow-1:', '--shadow-2:', '--shadow-3:']) {
      if (!dk.includes(k)) return false
    }
    const comps = [
      'web/src/components/CommandPalette.vue', 'web/src/components/ShortcutsDialog.vue',
      'web/src/components/MobileTabBar.vue', 'web/src/views/GraphView.vue',
      'web/src/views/NoteEditorView.vue', 'web/src/components/AppShell.vue',
      'web/src/components/SettingsDialog.vue', 'web/src/styles/markdown.css',
    ]
    for (const f of comps) {
      const s = read(f) || ''
      for (const line of s.split('\n')) {
        const t = line.trim()
        if (t.startsWith('*') || t.startsWith('//') || t.startsWith('/*')) continue
        if (!/box-shadow|background:|color:|border:/.test(line)) continue
        if (!/rgba?\(0[, ]/.test(line)) continue
        // var(--x, fallback) 是允许的防御写法；真正写死的才算死角。
        if (line.includes('var(--')) continue
        return false
      }
    }
    return true
  })()],

  ['P387 回收站只读由统一守卫收口（禁止任何写入口绕过）', (() => {
    const g = read('internal/services/noteEditGuard.go') || ''
    if (!g) return false
    // 守卫本体：错误文案必须点明「回收站」，前端才能给出可理解提示。
    if (!g.includes('回收站')) return false
    if (!/deleted_at IS NOT NULL/.test(g)) return false
    // 单条与批量两个入口都要在。
    for (const fn of ['requireEditable', 'requireAllEditable']) {
      if (!g.includes('func ' + fn)) return false
    }
    // 每个写入口都必须真的调到守卫：漏一处就是一个静默后门。
    // 注意 TrashNote **不在此列**：对已在回收站的笔记重复软删必须幂等成功，
    // 守卫会把它变成 400，属于误伤（trashRound30_test 有反向断言）。
    const guardCall = /requireEditableUID\(|requireEditableID\(|requireAllEditable\(/
    const sites = [
      ['internal/services/noteWrite.go', ['func SetFlag', 'func MoveNote', 'func SetNoteTags']],
      ['internal/services/noteAdvanced.go', ['func DuplicateNote', 'func MergeNotes', 'func BatchNotes']],
      ['internal/services/versionService.go', ['func RestoreVersion']],
    ]
    for (const [file, fns] of sites) {
      const src = read(file) || ''
      if (!src) return false
      for (const fn of fns) {
        const i = src.indexOf(fn)
        if (i < 0) return false
        // 取函数体（到下一个顶层 func 或文件尾），在里面找守卫调用。
        const rest = src.slice(i + fn.length)
        const next = rest.indexOf('\nfunc ')
        const body = next < 0 ? rest : rest.slice(0, next)
        if (!guardCall.test(body)) return false
      }
    }
    // 三个以 deleted_at 为条件的动作必须放行，不能被守卫误伤。
    const adv = read('internal/services/noteAdvanced.go') || ''
    if (!/case "trash"|case "restore"/.test(adv)) return false
    return true
  })()],

  ['P388 单字 CJK 查询有界回退（索引侧 bigram 无法表达单字）', (() => {
    const s = read('internal/services/searchSingleCJK.go') || ''
    if (!s) return false
    for (const k of ['func singleCJKQuery', 'func searchSingleCJK', 'func singleCJKExcerpt']) {
      if (!s.includes(k)) return false
    }
    // 回退必须与 FTS 路径同一套过滤语义，否则单字搜索会泄露回收站内容。
    for (const k of ['deleted_at IS NULL', 'SearchTotalCap', 'note_tags', 'is_archived']) {
      if (!s.includes(k)) return false
    }
    // 必须在 BuildMatchExpr 之前分流：生成 `"笔"` 再判已经无法补救。
    const q = read('internal/services/searchQuery.go') || ''
    const iCall = q.indexOf('singleCJKQuery(p.Q)')
    const iExpr = q.indexOf('expr := BuildMatchExpr(p.Q)')
    if (iCall < 0 || iExpr < 0 || iCall > iExpr) return false
    // 摘要仍只返回纯文本 + 偏移量，不得拼 HTML。
    if (s.includes('<mark>')) return false
    const t = read('internal/services/searchPerfRound30_test.go') || ''
    if (!t.includes('TestSearchSingleCJKRecall') || !t.includes('TestSearchPerfBaseline')) return false
    return true
  })()],

  ['P389 第三方渲染器的配色死角收口（Shiki token / mermaid 标签达到 AA）', (() => {
    // ① Shiki：github 配色自带低于 AA 的 token 色，必须在校正器里过一遍。
    const c = read('web/src/markdown/contrast.ts') || ''
    if (!c) return false
    for (const k of ['export function ensureContrast', 'export function transformerColorContrast',
      'AA_TEXT', '--shiki-light', '--shiki-dark']) {
      if (!c.includes(k)) return false
    }
    // 达标必须原样返回（恒等变换），否则等于偷偷换掉整套配色。
    if (!/if \(contrastRatio\(f, b\) >= min\) return fg/.test(c)) return false

    // ② 必须真的挂进高亮管线；写成声明但没人调用 = 静默失效。
    const p = read('web/src/markdown/phase2.ts') || ''
    if (!p.includes("from './contrast'")) return false
    if (!/transformerColorContrast\(hl, shikiThemes\)/.test(p)) return false
    // transformers 数组必须真的包含它。
    // 注意 `ShikiTransformer[]` 的类型注解里就有 `]`，按第一个 `]` 切片会切空，
    // 必须从等号之后取一段。
    const ti = p.indexOf('const transformers: ShikiTransformer[]')
    if (ti < 0) return false
    const eq = p.indexOf('=', ti)
    if (eq < 0) return false
    const tail = p.slice(eq, eq + 400)
    if (!/\bcontrast\b/.test(tail)) return false

    // ③ mermaid 连线标签：行内样式写死 #585858 / #cccccc，只能用令牌 + !important 接管。
    const css = read('web/src/styles/markdown.css') || ''
    if (!/\.labelBkg\s*\{[^}]*background-color:\s*var\(--c-surface-2\)\s*!important/.test(css)) return false
    if (!/\.edgeLabel[\s\S]{0,240}color:\s*var\(--c-text\)\s*!important/.test(css)) return false

    // ④ 校正器必须有单测钉住"两个真实色值"（防止被顺手简化掉）。
    const t = read('web/tests/contrast.test.ts') || ''
    if (!t.includes('#e36209') || !t.includes('#6a737d')) return false
    return true
  })()],
  ['P390 回收站「原位置」的记录与恢复只有一份实现（批量不得走裸 UPDATE）', (() => {
    const nw = read('internal/services/noteWrite.go') || ''
    if (!nw) return false
    // ① 记录原位置必须收成一个出口：单篇与批量共用同一段 CTE + 同一组列。
    if (!nw.includes('const trashKeepOriginCTE')) return false
    if (!nw.includes('func trashOriginSQL')) return false
    for (const col of ['trashed_folder_path', 'trashed_daily_date']) {
      if (!nw.includes(col)) return false
    }
    // ② 恢复必须收成一个函数：批量与单篇都走它，否则两条支路迟早分裂。
    if (!nw.includes('func restoreOneNoteTx')) return false
    const rn = nw.indexOf('func RestoreNote(')
    const ro = nw.indexOf('func restoreOneNoteTx(')
    if (rn < 0 || ro < 0) return false
    const rnBody = nw.slice(rn, ro)
    if (!rnBody.includes('restoreOneNoteTx(')) return false

    const adv = read('internal/services/noteAdvanced.go') || ''
    if (!adv) return false
    const ib = adv.indexOf('func BatchNotes(')
    if (ib < 0) return false
    const body = adv.slice(ib)
    // ③ 批量软删必须用同一个记录出口…
    if (!body.includes('trashOriginSQL()')) return false
    // ④ 批量恢复必须逐篇走恢复函数…
    if (!body.includes('restoreOneNoteTx(')) return false
    // ⑤ …且不得再有"一条 SQL 打天下"的旧写法（写回这两条即红）。
    if (body.includes('UPDATE notes SET deleted_at = ? WHERE id IN')) return false
    if (body.includes('UPDATE notes SET deleted_at = NULL WHERE id IN')) return false
    return true
  })()],

  ['P391 每日笔记的日期身份在删除/恢复中不丢（016 迁移 + 恢复写回映射）', (() => {
    const mig = read('internal/db/migrations/016_trashed_daily_date.sql') || ''
    if (!mig.includes('ADD COLUMN trashed_daily_date')) return false
    const nw = read('internal/services/noteWrite.go') || ''
    // 恢复时必须把映射写回去，且不能抢占已被新笔记占用的日期。
    if (!/INSERT OR IGNORE INTO daily_notes\(date, note_id\)/.test(nw)) return false
    // 清标记：不清的话下一次删除会复活陈旧日期。
    if (!/trashed_daily_date = NULL/.test(nw)) return false
    // "删文件夹"这条路径同样要记（笔记可能被用户移进文件夹）。
    const fs = read('internal/services/folderService.go') || ''
    if (!fs.includes('trashed_daily_date')) return false
    const t = read('internal/services/trashRestoreRound31_test.go') || ''
    return t.includes('TestDailyNoteRestoredToItsDate')
  })()],

  ['P392 批量软删/恢复维护提及倒排表（否则 [[ 补全里已删笔记仍在列）', (() => {
    const adv = read('internal/services/noteAdvanced.go') || ''
    const i = adv.indexOf('func BatchNotes(')
    if (i < 0) return false
    const body = adv.slice(i)
    if (!body.includes('DropMentionIndex(')) return false
    if (!body.includes('UpdateMentionIndex(')) return false
    const t = read('internal/services/trashRestoreRound31_test.go') || ''
    return t.includes('TestBatchTrashDropsMentionIndex')
  })()],

  ['P393 备份轮换不得用好备份的名额容纳失败目录', (() => {
    const s = read('internal/services/backupService.go') || ''
    const i = s.indexOf('func rotate(')
    if (i < 0) return false
    const j = s.indexOf('\nfunc ', i + 1)
    const body = j < 0 ? s.slice(i) : s.slice(i, j)
    // 必须按 verified 分流，并把失败现场单独限额。
    if (!body.includes('verified')) return false
    if (!/keptFailed/.test(body)) return false
    // 旧的"按时间删到只剩 retain 个"写法不许回来。
    if (/list\[:len\(list\)-retain\]/.test(body)) return false
    const t = read('internal/services/backupRound31_test.go') || ''
    return t.includes('TestRotateNeverEvictsGoodBackupForFailedOnes')
  })()],

  ['P394 附件绝对路径在启动时重定位到当前数据目录（迁移不裂图/对账不卡死）', (() => {
    const s = read('internal/services/attachmentService.go') || ''
    if (!s.includes('func RebaseAttachmentPaths')) return false
    if (!s.includes('func uploadsRelOf')) return false
    // 只改"目标位置真的有文件"的行：路径是定位信息，猜错等于删数据。
    if (!/if !fileExists\(want\)/.test(s)) return false
    // 必须在启动时真的调用（写成函数没人调用 = 迁移依旧裂图）。
    const m = read('cmd/server/main.go') || ''
    if (!m.includes('services.RebaseAttachmentPaths(')) return false
    const t = read('internal/services/backupRound31_test.go') || ''
    if (!t.includes('TestRebaseAttachmentPathsOnDataDirMove')) return false
    // 反向：重定位前对账被安全阀拦下、之后恢复正常，这条链路要有判据。
    return t.includes('TestRebaseUnblocksOrphanSweep')
  })()],

  ['P395 退出登录有唯一出口，且设置与命令面板都能到达', (() => {
    const s = read('web/src/state/session.ts') || ''
    if (!s) return false
    if (!s.includes("api.post('/api/auth/logout')")) return false
    // 必须整页跳转：SPA 路由丢弃不了模块作用域里的订阅与缓存。
    if (!s.includes("window.location.replace('/login')")) return false
    const sd = read('web/src/components/SettingsDialog.vue') || ''
    if (!sd.includes("from '../state/session'")) return false
    if (!sd.includes('退出登录')) return false
    const cp = read('web/src/components/CommandPalette.vue') || ''
    if (!cp.includes("id: 'security.logout'")) return false
    if (!cp.includes('logoutNow(')) return false
    return true
  })()],

  ['P396 备份/恢复/迁移在文档里可执行（含 restore 命令与 .jwt-secret 例外）', (() => {
    const rm = read('README.md') || ''
    if (!rm.includes('restore --from')) return false
    if (!rm.includes('.jwt-secret')) return false
    // 备份判据：不能只备份数据库文件（那是"图片全裂"的成因）。
    if (!rm.includes('uploads/')) return false
    // `-wal` / `-shm` 必须写明，否则用户手工还原会踩 WAL 重放。
    if (!rm.includes('-wal') || !rm.includes('-shm')) return false
    // 设置页也要能看见恢复路径，不能只写在 README 里。
    const sd = read('web/src/components/SettingsDialog.vue') || ''
    return sd.includes('restore --from')
  })()],

  /* ══ 第 32 轮：历史版本收尾（5.9 / 5.9.1）══════════════════════════════
   *
   * 这一轮把"版本历史"从数据层到界面讲的话对齐了一遍。四条判据对应四个真实缺陷：
   *   P397 关闭开关后界面仍在承诺"继续编辑会自动记录"（假话）；
   *   P398 关闭开关后"恢复前自动入历史"失效 ⇒ 恢复永久不可撤销（安全网被开关关掉）；
   *   P399 只改封面 / 标签也占一个版本名额 ⇒ 反复换封面能把真实历史挤光；
   *   P400 上面三条只靠"代码里写了"不算数，必须有单测钉住行为。
   */
  ['P397 关闭历史版本时界面不撒谎（顶部提示与空态都改口）', (() => {
    const p = 'web/src/components/VersionHistoryDialog.vue'
    const s = read(p)
    if (!s) return false
    // 关闭态必须有自己的分支，且模板用的是计算属性而不是再写一句固定文案。
    if (!s.includes('history_enabled === false')) return false
    if (!s.includes('{{ emptyText }}')) return false
    if (!s.includes('历史版本已关闭')) return false
    // 「暂无历史版本，继续编辑会自动记录」只能**出现一次**（在 emptyText 的三元里）：
    // 出现两次说明模板里还留着一句无条件的旧文案，关闭态下就是假话。
    return s.split('暂无历史版本，继续编辑会自动记录').length - 1 === 1
  })()],

  ['P398 恢复 / 合并的必留快照不受 history_enabled 开关约束', (() => {
    const vs = read('internal/services/versionService.go')
    if (!vs) return false
    const i = vs.indexOf('func recordVersion(')
    if (i < 0) return false
    const body = vs.slice(i, vs.indexOf('\nfunc ', i + 10))
    // force 必须**同时**绕开"开关"和"去重窗口"；单绕去重就是本轮修掉的那个缺陷。
    if (!/if !force && !prefBool\(ctx, conn, "history_enabled", true\)/.test(body)) return false
    if (!/if !force && dedupMin > 0/.test(body)) return false
    // 反向：不得再出现裸的开关判断（那正是"恢复不可撤销"的写法）。
    return !/\n\tif !prefBool\(ctx, conn, "history_enabled", true\) \{/.test(body)
  })()],

  ['P399 正文与标题都没变的保存不占版本名额（只改属性不落空快照）', (() => {
    const w = read('internal/services/noteWrite.go')
    if (!w) return false
    const i = w.indexOf('func UpdateNote(')
    if (i < 0) return false
    const body = w.slice(i, w.indexOf('\nfunc ', i + 10))
    const gi = body.indexOf('if in.Title != curTitle || in.Content != curContent {')
    const ri = body.indexOf('recordVersion(ctx, conn, id, curTitle, curContent, now, false)')
    // 记录调用必须落在那条 if 里（在下一条语句之前），否则等于没加守卫。
    return gi >= 0 && ri > gi && ri - gi < 400
  })()],

  ['P400 上述三条由单测钉住行为，不靠"代码里写了"', (() => {
    const t = read('internal/services/versionRound32_test.go')
    if (!t) return false
    return t.includes('func TestNoOpSaveDoesNotRecordVersion') &&
      t.includes('func TestRestoreKeepsSnapshotWhenHistoryDisabled') &&
      t.includes('func TestForcedSnapshotIgnoresHistorySwitch')
  })()],
)

let fail = 0

for (const [name, ok] of checks) {
  console.log(`${ok ? 'PASS' : 'FAIL'}  ${name}`)
  if (!ok) fail++
}
console.log(`\nP 组：${checks.length - fail}/${checks.length} 通过`)
process.exit(fail === 0 ? 0 : 1)
