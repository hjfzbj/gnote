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
const IDX = 'web/index.html'
const THEME = 'web/src/theme.ts'

const checks = [
  // ── 主题系统（19 / 23）──────────────────────────────────────────────
  ['P1  主题模块存在',            has(THEME, 'data-theme')],
  ['P2  color-scheme 同步',       has(THEME, 'colorScheme') || has(TOK, 'color-scheme')],
  ['P3  深色变量块',              has(TOK, "data-theme='dark'")],
  ['P4  首屏免闪白内联脚本',      has(IDX, 'data-theme')],
  ['P5  theme-color 不再写死',    hasnt(IDX, 'name="theme-color" content="#ffffff"')],
  ['P6  Shiki 双主题一次生成',    has('web/src/markdown/phase2.ts', 'defaultColor: false')],
  ['P6b Shiki 变量按主题取值',     has('web/src/styles/markdown.css', '--shiki-')],
  ['P7  强调色上的文字色变量',    has(TOK, '--c-on-accent') && has(TOK, '--c-on-danger')],

  // ── 界面性能（20 / 21 / 22 / 25–30 / 37）─────────────────────────────
  ['P8  面板只动 transform',      has(ED, 'translateX(100%)')],
  ['P9  面板不挤压（绝对定位）',  has(ED, '.panel-zone {')],
  ['P10 大纲用 lineBlockAtHeight 取行号', has(ED, 'view.lineBlockAtHeight(rect.top - view.documentTop)')],
  ['P11 高亮二分查找',            has(IP, '(lo + hi) >> 1')],
  ['P12 大纲快照缓存',            has(ED, 'fallbackOutline ??=')],
  ['P13 panelContent 按需更新',   has(ED, 'if (outlineVisible.value) panelContent.value = t')],
  // 第九轮：去掉 `&& view` 这个守卫 —— `view` 只在**编辑态**存在，预览态下
  // 编辑器已销毁（destroyEditor）、`view` 为 null，补写永远不执行 →
  // 打开一篇有标题的笔记（默认预览）点开大纲，看到的是"这篇笔记还没有标题"。
  // `currentText()` 自带兜底（view ? doc : docText || note.content），不需要调用方判 view。
  ['P14 打开面板补内容',
    has(ED, 'if (!panelContent.value) panelContent.value = currentText()')],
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
  ['P30 watch viewSeq',           has(ED, 'watch(viewSeq')],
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
  ['P48 IO 用索引映射',           has(ED, 'let headIndex: Map<HTMLElement, number>') &&
                                  has(ED, 'new Map(heads.map((h, i) => [h, i]))')],
  ['P49 拖拽缓存矩形',            has(ED, 'dragRect') && has(ED, 'dragRaf')],
  ['P50 拖拽不再每事件读几何',    hasnt(ED, 'function onDividerMove(e: PointerEvent): void {\n  if (!dragging.value || !bodyEl.value) return')],

  // ── 第五轮：大纲正确性 / 长文重排 / 遮挡（54–60）──────────────────────
  ['P51 大纲不再用 viewport',     hasnt(ED, 'const vpFrom = view.viewport.from')],
  ['P52 大纲用 lineBlockAtHeight', has(ED, 'view.lineBlockAtHeight(rect.top - view.documentTop)')],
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
                                 has(SHELL, '--note-base: calc(100% - var(--rail-shift-max))') &&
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
  ['P65 主题镜象持久化',        has('web/src/theme.ts', 'function readMirror') &&
                                  has('web/src/theme.ts', 'function writeMirror')],
  ['P66 主题值白名单校验',      has('web/src/theme.ts', 'function isTheme')],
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
