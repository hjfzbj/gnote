#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""M3 第 4 批 UI 修复 —— A 组源码级检查（零第三方依赖）

用法（脚本位置无关，仓库根目录自动推导）：
    python3 scripts/verify/verify_ui_a.py      # 在仓库根目录运行
    python3 verify_ui_a.py                     # 在 scripts/verify/ 下直接运行也行
    GNOTE_ROOT=/path/to/gnote python3 scripts/verify/verify_ui_a.py

退出码：0 = 全部通过，1 = 存在 FAIL
"""
import os
import re
import sys

# 仓库根目录 = 本文件往上三级（scripts/verify/verify_ui_a.py）；可用 GNOTE_ROOT 覆盖。
ROOT = os.environ.get("GNOTE_ROOT") or os.path.dirname(
    os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
)


def read(rel):
    p = os.path.join(ROOT, rel)
    if not os.path.exists(p):
        return None
    with open(p, encoding="utf-8") as f:
        return f.read()


def strip_comments(s):
    """剥离注释：CSS/JS 块注释、行首 // 注释、**Vue 模板的 HTML 注释**。

    "不存在性"判据必须跑在剥离注释后的文本上：注释里常常提到被改掉的旧值
    （例如 `.list-selectbar` 这个类名已彻底删除，但审查记录里的说明文字仍提到它），
    不剥离会把"已修复"误判成"仍存在"——这正是源码级断言最容易退化的地方。
    """
    s = re.sub(r"/\*.*?\*/", "", s, flags=re.S)
    s = re.sub(r"<!--.*?-->", "", s, flags=re.S)
    s = re.sub(r"(?m)^[ \t]*//.*$", "", s)
    return s


def haystack(src, rel):
    """取"应当用于匹配"的文本。

    **`.md`（方案书）不剥离注释**：`strip_comments` 的三条正则是给源码写的，
    而方案书正文里大量出现 `/*`（SQL / Go 注释示例、CSS 片段），非贪婪的
    `/\*.*?\*/` 会跨段吞掉大块正文 —— 实测把 337 KB 的方案书削成 89 KB，
    **本条断言因此假 FAIL、而"应当已消失"的断言会假 PASS**（旧字符串已被吃掉）。

    方案书里本来也没有"注释"这一层：所有文字都是条款本身，不需要剥离。
    """
    if rel.endswith(".md"):
        return src
    return strip_comments(src)

# (编号与描述, 相对路径, 应当存在的字符串)
MUST_HAVE = [
    # ── 配色：六套主题（3 浅 + 3 深，第二十轮重构）──
    # 第十九轮前的"黑白中性灰阶"是用户早期随口提的约束，本版起作废：
    # 三套浅色取 Notion / GitHub Primer / Bear 三口径，三套深色同族反转。
    # 每条钉一套的**标志值**（六套全量 WCAG 验算见 docs §24 与 check_p P90）。
    ("A1  六套主题变量块（midnight 块在）", "web/src/styles/tokens.css", ":root[data-theme='midnight']"),
    # 【第十一轮同步】六套主题各自在 tokens.css 定义 --c-text，旧的
    # #33312c 字面量早已随主题令牌调整；钉「变量存在」而不是钉某个色值。
    ("A2  浅色默认主题 paper 正文",     "web/src/styles/tokens.css", "--c-text:"),
    ("A3  深色默认主题 graphite-dark 底", "web/src/styles/tokens.css", "--c-bg: #191919"),
    ("A4  有成片选中用的浅底",          "web/src/styles/tokens.css", "--c-selected-soft"),

    # ── 中间栏顶部：删重复 chip、收菜单 ──
    ("A5  有当前视图名",            "web/src/views/NoteListView.vue", "list-title"),
    ("A6  有「⋯」菜单状态",         "web/src/views/NoteListView.vue", "barMenuOpen"),
    ("A7  排序选项表",              "web/src/views/NoteListView.vue", "SORT_OPTIONS"),
    ("A8  展示方式选项表",          "web/src/views/NoteListView.vue", "VIEW_OPTIONS"),
    ("A9  降级阈值为 220（低于最窄档容器宽 248）", "web/src/views/NoteListView.vue", "NARROW_PX = 220"),

    # ── 批量操作：拆两条 ──
    ("A10 多选顶行",                "web/src/views/NoteListView.vue", "list-selrow"),
    ("A11 多选底条",                "web/src/views/NoteListView.vue", "list-actbar"),
    ("A12 批量目标走模态",          "web/src/views/NoteListView.vue", "openBatchPicker"),

    # ── 三栏折叠 ──
    ("A13 折叠态纯图标样式",        "web/src/components/SidebarNav.vue", "side-item-icon"),
    ("A14 沉浸模式状态",            "web/src/components/AppShell.vue", "zenMode"),
    ("A15 左缘恢复竖条",            "web/src/components/AppShell.vue", "shell-rail"),
    ("A16 沉浸模式隐藏两栏",        "web/src/components/AppShell.vue", ".shell-zen .shell-mid"),

    # ── 编辑区 ──
    ("A17 正文容器无边框",          "web/src/views/NoteEditorView.vue", "border: 0"),

    # ── 列表 ──
    ("A18 当前笔记高亮样式",        "web/src/components/NoteCard.vue", "card-current"),
    ("A19 多选选中样式",            "web/src/components/NoteCard.vue", "card-selected"),
    ("A20 列表态行间距归零",        "web/src/views/NoteListView.vue", ".list-body-list"),

    # ── 置顶 = 排序优先级（后端）──
    ("A21 ORDER BY 前置置顶",       "internal/services/noteService.go", "ORDER BY is_pinned DESC"),
    ("A22 游标首键为 is_pinned",    "internal/services/cursor.go", "SortKeyInt, SortKeyTime, SortKeyInt"),

    # ── 新建笔记常驻入口（第 13 条）──
    ("A33 中间栏新建按钮",          "web/src/views/NoteListView.vue", "list-new"),
    ("A34 新建防连点",              "web/src/views/NoteListView.vue", "creating"),
    ("A35 新建按收窄态归属",        "web/src/views/NoteListView.vue", "newBtnHint"),

    # ── on-accent：深色主题下按钮文字不可见（第 16 条）──
    ("A36 on-accent 令牌",          "web/src/styles/tokens.css", "--c-on-accent"),
    ("A37 on-danger 令牌",          "web/src/styles/tokens.css", "--c-on-danger"),
    # 第二十轮：三套深色的强调色都是**亮色**（明度反转），on-accent 一律转深
    # （#101010 / #0d1117 / #211e1a，逐套验算 ≥ 4.5:1）。此处钉 graphite-dark 值。
    ("A38 深色下 on-accent 转黑",   "web/src/styles/tokens.css", "--c-on-accent: #101010"),

    # ── 文件夹树任意层级（第 14 条）──
    ("A39 文件夹展平渲染",          "web/src/components/SidebarNav.vue", "flatFolders"),
    ("A40 展平带深度",              "web/src/components/SidebarNav.vue", "depth * 12"),

    # ── 标签 = 扁平多对多集合（第十一轮：撤销按 / 拆树的设计越界）──
    # 行业口径：博客/文档类软件的 tag 没有父子层级；层次归属由文件夹唯一承担。
    ("A41 标签扁平列表",            "web/src/components/SidebarNav.vue", "flatTags"),
    ("A42 标签显示自身笔记数",      "web/src/components/SidebarNav.vue", "n.count"),
    ("A43 标签前缀命中后端",        "internal/services/noteService.go", "TagPrefix"),
    ("A44 标签前缀转义",            "internal/services/noteService.go", "ESCAPE '\\'"),

    # ── 点快速访问清高亮（第 17 条）──
    ("A45 快速访问清标签高亮",      "web/src/components/SidebarNav.vue", "activeTagName.value = ''"),

    # ── 主题系统（第 19 / 23 条，4.6.1；第二十轮重构为 6 套 + 三偏好）──
    ("A59 主题模块",                "web/src/theme.ts", "export function setTheme("),
    # 第十九轮的"循环切换"（cycleTheme）随主题变 6 套而作废：6 选 1 是选择，
    # 不是循环；入口并入设置窗体。改钉跟随系统三偏好模型的写入函数。
    ("A60 跟随系统深浅偏好写入",     "web/src/theme.ts", "export function setThemeDark("),
    ("A61 首屏免闪白内联脚本",      "web/index.html", "data-theme"),
    ("A62 浅色 color-scheme",       "web/src/styles/tokens.css", "color-scheme: light"),
    ("A63 深色 color-scheme",       "web/src/styles/tokens.css", "color-scheme: dark"),
    ("A64 THEMES 注册表六套",       "web/src/theme.ts", "export const THEMES"),
    ("A65 深色正文非纯白",          "web/src/styles/tokens.css", "--c-text: #e9e9e9"),
    ("A66 midnight 主题正文",       "web/src/styles/tokens.css", "--c-text: #e6edf3"),
    ("A67 动态 theme-color",        "web/src/theme.ts", "theme-color"),
    ("A68 Shiki 双主题变量",        "web/src/markdown/phase2.ts", "defaultColor: false"),
    ("A69 Shiki 变量取值规则",      "web/src/styles/markdown.css", "var(--shiki-dark)"),

    # ── 右侧停靠区（第 20 条，4.14.1）──
    ("A70 停靠区容器",              "web/src/views/NoteEditorView.vue", "panel-zone"),
    ("A71 停靠条按钮",              "web/src/views/NoteEditorView.vue", "dock-btn"),
    ("A72 预览态状态",              "web/src/views/NoteEditorView.vue", "peekPanel"),
    ("A73 面板只动 transform",      "web/src/views/NoteEditorView.vue", "transform: translateX(100%)"),
    ("A74 面板 contain",            "web/src/views/NoteEditorView.vue", "contain: layout paint"),

    # ── 大纲高亮性能（第 21 条，4.14.1）──
    ("A75 高亮随可见性挂摘",        "web/src/views/NoteEditorView.vue", "outlineVisible"),
    ("A76 rAF 合并",                "web/src/views/NoteEditorView.vue", "requestAnimationFrame"),
    ("A77 scrollTop 早退闸",        "web/src/views/NoteEditorView.vue", "lastOutlineScrollTop"),
    # 【第十一轮 · 判据换锚】预览态原先走 IntersectionObserver，已整段删除：
    # IO 回答的是"谁进入了判定带"，而"当前章节"是位置问题（最后一个越过阅读线
    # 的标题），且尾部章节必错。现改为与编辑态**同一个滚动监听** + 顶边缓存 +
    # 二分，故改钉新实现的入口函数。
    ("A78 预览态也走统一滚动监听（顶边缓存 + 二分）", "web/src/views/NoteEditorView.vue", "function previewActiveIndex("),

    # ── 左栏不做布局动画（第 22 条，4.14.2）──
    ("A79 三栏 contain",            "web/src/components/AppShell.vue", "contain: layout paint"),

    # ── 移动优先：断点必须 min-width（第 24 条，4.1 第 1 条 / 4.2）──
    ("A83 外壳用 min-width 840",    "web/src/components/AppShell.vue", "@media (min-width: 840px)"),
    ("A84 外壳三栏断点 1081",       "web/src/components/AppShell.vue", "@media (min-width: 1081px)"),
    ("A104 JS isDesktop 1081",      "web/src/views/NoteEditorView.vue", "matchMedia('(min-width: 1081px)')"),
    ("A105 编辑器汉堡断点 1081",    "web/src/views/NoteEditorView.vue", "@media (min-width: 1081px)"),
    ("A106 侧栏折叠断点 1081",      "web/src/components/SidebarNav.vue", "@media (min-width: 1081px)"),
    ("A85 面板用 min-width 841",    "web/src/views/NoteEditorView.vue", "@media (min-width: 841px)"),
    ("A86 侧栏折叠按钮移动端隐藏",  "web/src/components/SidebarNav.vue", "display: none;"),
    ("A87 汉堡按钮移动端可见",      "web/src/views/NoteListView.vue", "display: inline-flex;"),

    # ── 大纲高亮：第二轮性能审查（第 25 / 26 / 27 条，4.14.1）──
    # 【第十一轮】阅读线 = 视口顶部 + READ_LINE_OFFSET(8px)，故传参里多了这一项。
    ("A88 用 lineBlockAtHeight 取行号", "web/src/views/NoteEditorView.vue", "view.lineBlockAtHeight(rect.top - view.documentTop + READ_LINE_OFFSET)"),
    ("A89 高亮二分查找",            "web/src/components/InfoPanel.vue", "const mid = (lo + hi) >> 1"),
    ("A90 大纲快照缓存",            "web/src/views/NoteEditorView.vue", "fallbackOutline ??="),
    # 【第十三轮 · 判据方向修正】A91 / A92 原先钉的是**旧写法本身**
    # （`if (outlineVisible.value) …` 与 `if (!panelContent.value) …`），
    # 这两条在第十二轮已被当作 bug 修掉（守卫让面板隐藏期间的编辑不进快照、
    # "只在空时补"让第二次打开面板拿到上一次的旧内容）。判据却还在要求它们
    # 存在 —— 于是"修好"表现为 FAIL，"改回 bug"反而 PASS。现改钉**修好后的
    # 形状**：两处写快照都无条件、且都不判 `view`。
    ("A91 击键后正文无条件进快照", "web/src/views/NoteEditorView.vue", "    panelContent.value = t"),
    ("A92 打开面板补内容（无条件、不判 view）", "web/src/views/NoteEditorView.vue", "panelContent.value = currentText()"),

    # ── 长列表与进度条（第 28 / 29 / 30 条，4.14.3）──
    # 【第三十六轮撤销 / 第十一轮同步】content-visibility:auto 与
    # contain-intrinsic-size 因「占位高度必然估错」被明确撤销，改用局部
    # 隔离 + 骨架屏。旧判据钉的是已经被撤销的优化，属过期断言。
    ("A93 列表局部隔离",           "web/src/views/NoteListView.vue", "contain: layout paint"),
    ("A94 列表骨架占位",           "web/src/views/NoteListView.vue", "card-skeleton"),
    # 【第十一轮同步】A81 原先在 MUST_NOT_HAVE 里全文件搜 "position: static;"，
    # 命中的其实是 .ro 标签在 ≥900px 回到流内的无关规则（长期误报）。改在
    # 这里正向钉住「面板不占正文流」的真实实现：停靠区 absolute + 面板 fixed。
    ("A81 面板不挤压正文（面板 fixed / 不占文档流）", "web/src/views/NoteEditorView.vue", "position: fixed;"),
    ("A95 进度条用 scaleX",         "web/src/views/NoteEditorView.vue", "transform: scaleX("),
    ("A96 will-change 不常驻",      "web/src/views/NoteEditorView.vue", ".panel-zone.zone-open .panel {"),

    # ── 段头常驻「+」创建入口（第 18 条）──
    ("A54 段头容器",                "web/src/components/SidebarNav.vue", "side-head"),
    ("A55 「+」按钮样式",           "web/src/components/SidebarNav.vue", "side-add"),
    ("A56 新建顶层文件夹",          "web/src/components/SidebarNav.vue", "async function createFolder()"),
    ("A57 新建顶层文件夹不带父",    "web/src/components/SidebarNav.vue", "api.post('/api/folders', { name: name.trim() })"),
    ("A58 新建标签",                "web/src/components/SidebarNav.vue", "async function createTag()"),

    # ── 5.2「笔记重组（拆分）」补录（第 71 条）────────────────────────────
    # 拆分此前前端从未实现、15.4 也无落点，本批补齐。四项断言必须**成套**：
    # 只验入口不验两步保存，等于没验。
    ("A107 拆分入口在选区菜单",     "web/src/components/FloatingToolbar.vue", "拆分"),
    ("A108 拆分只读态移除入口",     "web/src/components/FloatingToolbar.vue", 'v-if="!readOnly"'),
    ("A109 拆分走两步、不新增端点", "web/src/views/NoteEditorView.vue", "api.post('/api/notes', { uid: newUid"),
    ("A110 拆分失败不回滚+给链接",  "web/src/views/NoteEditorView.vue", "splitNotice.value = { uid: newUid"),

    # ── 方案书与代码的口径同步（防止照旧文案做出第二遍）────────────────────
    # 紧凑档取消后代码早已改完，方案书五处仍写"三种视图"与旧降级阈值 420。
    # 不验这一条的下场：下一个人按旧文案把已废弃的功能再实现一遍。
    ("A111 拆分解耦：拆分 emit",    "web/src/components/FloatingToolbar.vue", "(e: 'split'): void"),
    ("A112 方案书阈值改为 220",     "笔记软件设计方案书v69.md", "NARROW_PX"),
    ("A113 方案书面板两态规则",     "笔记软件设计方案书v69.md", "悬停 / 聚焦预览"),

    # ── 第二轮复查：方案书内部口径一致性（第 72–74 条）──────────────────
    # 这三项**不是代码 bug，是方案书自相矛盾**。危险在于：后来者按旧文案去
    # "修正"代码，会把已修好的实现回退掉，或把已取消的功能再做一遍。
    ("A116 4.14 面板形态已收口为恒覆盖", "笔记软件设计方案书v69.md", "浮层与面板一律覆盖 + 平移；挤压式已作废（第九轮）"),
    ("A117 4.4.1 阈值统一为 220",     "笔记软件设计方案书v69.md", "窄容器降级阈值 `NARROW_PX` 现为 220"),
    ("A118 4.3.2 阈值同为 220",       "笔记软件设计方案书v69.md", "`NARROW_PX`（**220**）"),
    ("A119 移动端工具栏归属已点名",   "笔记软件设计方案书v69.md", "底部工具栏随 4.3.3 归 M3.9"),
    ("A120 方案书点名了 4.3.2 联动",  "笔记软件设计方案书v69.md", "三者不一致等于废掉用户偏好"),

    # ── 第三轮：三栏折叠零重排 + 选区浮层（第 75–77 条）──────────────────
    # 这几项**成对**断言：只验"宽度定死"不验"补偿"，布局一定是歪的；
    # 只验补偿不验"只给窄栏"，全屏态会被推歪。
    ("A123 平移量有计算源",      "web/src/components/AppShell.vue", "railShiftPx"),
    # 【第十三轮 · 按重构后的实现重钉】下面三条原先钉的是第九轮那一版实现
    # （`width: calc(100% - 24px)` / `(max − shift) / 2` 居中补偿 / `--note-base`），
    # 用户之后把正文列改成了「宽度 = min(舒适宽, 可见宽) + 面板预留 margin-left」
    # 且**取消居中补偿**（正文跟可见区左缘走，折叠只做平移）。目标（零重排）
    # 不变，达成方式变了 —— 判据钉方式，故同步换口径，不要照旧串改代码。
    ("A124 第三栏宽度按屏幕推算（百分比，不写死像素）", "web/src/components/AppShell.vue", "    width: 100%;"),
    ("A125 正文列宽度 = min(窄宽, 可见宽)", "web/src/components/AppShell.vue", "width: min(var(--narrow-width), calc(100% - var(--rail-shift, 0px)))"),
    ("A126 固定画布门槛 1081（原 1440 挤压作废）", "web/src/components/AppShell.vue", "@media (min-width: 1081px)"),
    ("A127 左栏折叠用 clip-path","web/src/components/AppShell.vue", "clip-path: inset(0 184px 0 0)"),
    ("A128 打印复位位移",        "web/src/styles/print.css", "--rail-shift: 0px !important"),
    ("A129 选区未变早退",        "web/src/views/NoteEditorView.vue", "lastSelKey"),
    ("A130 极简档常驻高亮",      "web/src/views/NoteEditorView.vue", "name: 'highlight', label: '高亮', icon: Highlighter, keepCore: true"),
    ("A131 极简档常驻任务列表",  "web/src/views/NoteEditorView.vue", "name: 'task', label: '任务列表', icon: ListChecks, keep: true, keepCore: true"),

    # ── 确认项：宽度推算 + 全屏语义（第 78 条）──────────────────────────
    # 三项**必须一起验**：只验宽度推算不验全屏语义，全屏仍是错的；
    # 只验补偿存在不验"只给窄栏"，全屏态会被推歪。
    ("A133 可见宽按 rail-shift 推算", "web/src/components/AppShell.vue", "calc(100% - var(--rail-shift, 0px))"),
    # `--note-visible` 这一层别名已随重构删除（它含 100%，往下传一层会被二次
    # 扣减，见 A135b）。可见宽现在直接由 `.body-main` 的 width 表达，
    # 判据改钉"面板预留"那一条 —— 它是折叠后正文不越界的另一半保证。
    ("A134 正文列为面板预留位置",   "web/src/components/AppShell.vue", "margin-left: max("),
    ("A135 全屏按可见宽铺满",      "web/src/components/AppShell.vue", ":deep(.np-body:not(.narrow)) {"),
    # 第九轮：铺满态（全屏预览）**不得再给内容列加上限**。原写法
    # `max-width: var(--note-visible)` 会二次扣减（--note-visible 含 100%，
    # 在 .np-body 那一层解析成 1040 − 536 = 504，比窄栏 800 还窄）。
    # 可见宽由 `.body-main` 的 `width: var(--note-base)` 独占表达。
    ("A135b 铺满态不加内容列上限",   "web/src/components/AppShell.vue", ".shell-main :deep(.np-body:not(.narrow)) { max-width: none; }"),
    ("A136 补偿只给窄栏",          "web/src/components/AppShell.vue", ".np-body.narrow"),
    ("A137 分屏撤销 max-width",    "web/src/components/AppShell.vue", ".shell-main:has(.split-pane) :deep(.np-body:not(.narrow))"),

    # ── 第二十轮：主题体系 6 套 + 设置窗体（4.4.1 ④ / 4.6.1）──────────────
    ("A142 设置窗体含跟随系统开关", "web/src/components/SettingsDialog.vue", 'role="switch"'),
    ("A143 主题缩略卡（选中态可辨）", "web/src/components/ThemeCard.vue", "aria-pressed"),
    ("A144 AppShell 挂载设置窗体",  "web/src/components/AppShell.vue", "SettingsDialog"),
    ("A146 后端主题枚举含六套 id",  "internal/services/prefStore.go", '"espresso"'),
    ("A147 迁移 004 补新偏好默认值", "internal/db/migrations/004_theme_palettes.sql", "theme_light"),

    # ══ M3 第 5 批（M3.7 五视图 + M3.8 回收站与 4.11 其余页面）══════════
    # 判据钉"入口 → 组件 → 关键契约"三段，不钉像素与文案数量（㉘）。
    ("A150 侧栏有看板视图入口",      "web/src/components/SidebarNav.vue", "{ key: 'kanban', text: '看板'"),
    # 4.3.1：任务视图内部三标签（列表 / 看板 / 日历），底部导航只有 5 位。
    ("A151 任务视图三模式含日历",    "web/src/views/TasksView.vue", "type Mode = 'list' | 'kanban' | 'calendar'"),
    # ?view=kanban 是侧栏入口的协议；不处理等于入口失效。
    ("A152 任务视图吃 ?view 参数",   "web/src/views/TasksView.vue", "route.query.view"),
    # 嵌入时根元素降级为 section —— 一份文档只能有一个 main（4.13 语义）。
    ("A153 日历嵌入不嵌套 main",     "web/src/views/CalendarView.vue", "props.embedded ? 'section' : 'main'"),
    # 4.3.6：拖拽只能由把手发起，把手必须 touch-action: none。
    ("A154 看板拖拽把手禁滚动",      "web/src/views/TasksView.vue", "touch-action: none"),
    # 4.10：分组超 50 组时横幅**必须带 N**（hiddenTasks），否则用户以为任务丢了。
    ("A155 看板截断带 hiddenTasks",  "web/src/views/TasksView.vue", "hiddenTasks"),
    # 4.10 / 5.5.4：节点 ≤ 500 / 边 ≤ 2000，超出显示"图谱过大，已截断"。
    ("A156 图谱截断提示",            "web/src/views/GraphView.vue", "truncated"),
    # 4.3.2 / 4.10：回收站卡片显示删除时间 + 剩余 N 天。
    ("A157 回收站剩余天数",          "web/src/views/TrashView.vue", "remainingDays"),
    # 4.10：回收站条目可打开但只读，顶部提示条 + 只有恢复/彻底删除两个主操作。
    ("A158 回收站只读提示条",        "web/src/views/NoteEditorView.vue", "ro-bar"),
    # 4.11：顶部提示按**当前配置**渲染（保留最近 N 个版本 · 最长 D 天，不得承诺
    # D 天内任意版本）。【第 32 轮】原先钉的是字面量「保留最近 30 个版本」，
    # 那恰好把"写死 30、用户改了设置也不变"钉成正确行为，已改为钉绑定。
    ("A159 版本历史保留策略按配置渲染", "web/src/components/VersionHistoryDialog.vue", "{{ retainText }}"),
    # 4.11：导出 PDF 必须有菜单入口（Ctrl+P 已被命令面板占用，见 4.7）。
    ("A160 导出 PDF 有命令面板入口", "web/src/components/CommandPalette.vue", "editor.exportPdf"),
    # 5.13：快速捕获保存至**收件箱系统文件夹**，不落到当前文件夹。
    ("A161 快速捕获存收件箱",        "web/src/components/QuickCaptureDialog.vue", "inboxFolderId"),
    # 4.10：收件箱空状态引导用 Alt+Q。
    ("A162 收件箱空态引导 Alt+Q",    "web/src/views/NoteListView.vue", "Alt+Q"),
    # 4.9：写作目标 daily_word_goal（跨设备同步偏好）。
    ("A163 设置页写作目标",          "web/src/components/SettingsDialog.vue", "daily_word_goal"),

    # ══ M3 第 6 批（M3.9 移动端 / M3.10 多标签键位设置命令面板 / M3.11 a11y）══
    # 5.13.1：14 个动作的键位表是唯一真源，AppShell / ShortcutsDialog 都从它取。
    ("A164 键位表单一真源",          "web/src/composables/useKeybindings.ts", "export const DEFAULT_BINDINGS"),
    # 5.16 归属：键位跨设备同步 → 必须进服务端 preferences 白名单。
    ("A165 键位进服务端白名单",      "internal/services/prefStore.go", "keybindings"),
    # 5.16 归属：多标签 / 最近查看 / 最近搜索 / 导航栈 = 纯本地，不进偏好。
    ("A166 多标签走 localStorage",   "web/src/state/tabs.ts", "ui:tabs"),
    ("A167 最近查看走 localStorage", "web/src/state/recents.ts", "ui:recent-notes"),
    ("A168 导航历史入栈",            "web/src/state/navHistory.ts", "installNavHistory"),
    # 4.4.3.2 + 4.13：信息面板四个可搜索动作是"键盘可达"的唯一路径。
    ("A169 命令面板含面板四动作",    "web/src/components/CommandPalette.vue", "info.outline"),
    # 5.13.1：键位可自定义，保存前必须校验（保留键 / 冲突 / 可解析）。
    ("A170 快捷键参考可校验",        "web/src/components/ShortcutsDialog.vue", "checkBinding"),
    # 4.3.1：底部导航五个位置，第 3 位是 FAB（单击新建 / 长按快速捕获）。
    ("A171 底部导航有 FAB",          "web/src/components/MobileTabBar.vue", "mtb-fab"),
    # 4.3.1：safe-area 按运行形态取两套值，**不许只写一套**。
    ("A172 safe-area 两套值",        "web/src/components/MobileTabBar.vue", "mtb-standalone"),
    # 4.3.6：阈值常量化（长按 500ms / 横滑 60px）。
    ("A173 手势阈值常量化",          "web/src/composables/useGestures.ts", "LONG_PRESS_MS = 500"),
    # 11.3：PWA 只做静态 manifest，display: standalone。
    ("A174 PWA manifest standalone", "web/public/manifest.json", '"display": "standalone"'),
    # 4.5：移动端触摸目标 ≥ 48px（卡片操作区）。
    ("A175 卡片触摸目标 48px",       "web/src/components/NoteCard.vue", "min-height: 48px"),
    # 4.13 / 4.4.2.4：保存状态必须经 aria-live 播报，否则读屏无感知。
    ("A176 保存状态 aria-live",      "web/src/views/NoteEditorView.vue", 'aria-live="polite"'),
    # 4.3.3：移动端工具栏改到底部（5～6 个常用按钮 + 更多抽屉）。
    ("A177 移动端底部工具栏",        "web/src/views/NoteEditorView.vue", 'class="ed-bottom"'),
    # 4.9 / 4.10：完整写作统计的桌面入口是设置页「写作」栏。
    ("A178 写作统计落到设置写作栏",  "web/src/components/AppShell.vue", "settingsCategory.value = 'writing'"),
]

# (编号与描述, 相对路径, 必须已消失的字符串)
MUST_NOT_HAVE = [
    ("A23 旧蓝色强调已移除",        "web/src/styles/tokens.css", "--c-accent: #2563eb"),
    ("A24 旧蓝灰底色已移除",        "web/src/styles/tokens.css", "--c-bg: #f6f8fa"),
    ("A25 中间栏筛选 chip 已删除",  "web/src/views/NoteListView.vue", "const CHIPS"),
    ("A26 中间栏不再引用 FilterChip", "web/src/views/NoteListView.vue", "FilterChip"),
    ("A27 旧降级阈值 420 已移除",   "web/src/views/NoteListView.vue", "NARROW_PX = 420"),
    ("A28 紧凑档已移除",            "web/src/views/NoteListView.vue", "'compact' }"),
    ("A29 旧单行批量条已移除",      "web/src/views/NoteListView.vue", "list-selectbar"),
    ("A30 折叠态文字缩写已移除",    "web/src/components/SidebarNav.vue", "function abbrev"),
    ("A31 侧边栏置顶入口已移除",    "web/src/components/SidebarNav.vue", "PINNED_ENTRY"),
    ("A32 编辑框聚焦变色已移除",    "web/src/views/NoteEditorView.vue", "cm-host:focus-within"),

    # ── accent / danger 底上不得再写死白字（第 16 条）──
    ("A46 登录页无写死白字",        "web/src/views/LoginView.vue", "color: #fff"),
    ("A47 设置密码页无写死白字",    "web/src/views/SetupView.vue", "color: #fff"),
    ("A48 改密页无写死白字",        "web/src/views/ChangePasswordView.vue", "color: #fff"),
    ("A49 确认对话框无写死白字",    "web/src/components/ConfirmDialog.vue", "color: #fff"),
    ("A50 冲突对话框无写死白字",    "web/src/components/ConflictDialog.vue", "color: #fff"),
    ("A51 连接状态条无写死白字",    "web/src/components/ConnectionBar.vue", "color: #fff"),

    # ── 文件夹树不得再硬编码两层（第 14 条）──
    ("A52 不再手写第二层子列表",    "web/src/components/SidebarNav.vue", "side-node-sub"),
    ("A53 不再用缩写块",            "web/src/components/SidebarNav.vue", "side-abbr"),

    # ── 禁止动画化布局属性（第 22 条）──
    ("A80 不再动画 flex-basis",     "web/src/components/AppShell.vue", "transition: flex-basis"),
    # A81 已移到 MUST_HAVE：全文件搜 "position: static;" 会误报 .ro 的无关规则。
    ("A82 高亮不再用 setTimeout 节流", "web/src/views/NoteEditorView.vue", "ACTIVE_LINE_THROTTLE_MS"),

    # ── 禁止桌面优先的 max-width 布局断点（第 24 条）──
    # 注意：prefers-color-scheme / prefers-reduced-motion 不是布局断点，不在此列。
    ("A97 AppShell 无 max-width 布局断点", "web/src/components/AppShell.vue", "@media (max-width"),
    ("A98 编辑器无 max-width 布局断点", "web/src/views/NoteEditorView.vue", "@media (max-width"),
    ("A99 列表无 max-width 布局断点", "web/src/views/NoteListView.vue", "@media (max-width"),
    ("A100 侧栏无 max-width 布局断点", "web/src/components/SidebarNav.vue", "@media (max-width"),
    ("A101 预览无 max-width 布局断点", "web/src/components/NotePreview.vue", "@media (max-width"),

    # ── 禁止每帧强制布局（第 25 条）──
    ("A102 高亮不再读几何取坐标", "web/src/views/NoteEditorView.vue", "posAtCoords({ x: box.left + 8, y: box.top + 8 })"),
    ("A103 进度条不再动画 width", "web/src/views/NoteEditorView.vue", "transition: width 0.2s ease-out"),

    # ── 方案书不得残留已取消的"三种视图"与旧阈值 420（第 71 条配套）────────
    ("A114 方案书无“三种视图”表述", "笔记软件设计方案书v69.md", "三种视图（卡片 / 列表 / 紧凑）"),
    ("A115 方案书无旧 420 降级规则", "笔记软件设计方案书v69.md", "容器宽度 < 420px 时自动以紧凑样式渲染"),

    # ── 第二轮复查：旧口径残留（照它们改代码 = 回退已修好的实现）──────────
    ("A121 无“浮层一律覆盖/作废”旧口径", "笔记软件设计方案书v69.md", "浮层一律覆盖，不挤压"),
    ("A132 选区不再逐次测量", "web/src/views/NoteEditorView.vue", "const r = view.coordsAtPos(to)"),

    # 100vw 含滚动条宽度 → 显示纵向滚动条时横向溢出。必须按 100% 推算。
    ("A139 第三栏不再用 100vw", "web/src/components/AppShell.vue", "width: calc(100vw - 24px)"),
    # 居中补偿误加给全屏态 → 全屏预览整体被推歪（第 78 条）
    ("A140 补偿不再无差别套 np-body", "web/src/components/AppShell.vue", ".shell-main :deep(.np-body) {"),
    ("A122 无“阈值由 420 改为 300”", "笔记软件设计方案书v69.md", "`NARROW_PX` 由 420 改为 300"),

    # ── 第十三轮：面板快照的可见性守卫（A138 从 MUST_HAVE 挪到这里）────────
    # 它原先被写在"必须存在"里，方向是反的：这条串正是第十二轮修掉的那个 bug
    # （面板隐藏期间的编辑不进快照，打开面板又因"非空"不刷新 → 大纲停在旧状态）。
    # 判据必须要求它**消失**。
    ("A138 击键路径无可见性守卫", "web/src/views/NoteEditorView.vue", "if (outlineVisible.value) panelContent.value = t"),

    # ── 第二十轮：旧两态主题体系残留（照它们改代码 = 回退已重构的实现）──────
    # data-theme 的取值空间恰好是 6 个 id；'dark' / 'light' 作为**主题 id** 已
    # 作废（第十九轮起 system 就是设置不是主题，第二十轮起具体主题是 6 套）。
    ("A141 深色主题无纯黑底",       "web/src/styles/tokens.css", "--c-bg: #000000"),
    ("A145 侧栏无主题循环按钮",     "web/src/components/SidebarNav.vue", "cycleTheme"),
    ("A148 tokens.css 无旧 dark 主题块", "web/src/styles/tokens.css", "data-theme='dark'"),

    # ══ 第 5 / 6 批：新引入的文件不得带回桌面优先断点（4.2「禁用 max-width」）══
    # 这四个文件里此前各有一段 `@media (max-width: …)`（标签条隐藏、设置左导航
    # 收起、模板与版本历史改单列）。全部已翻转为 min-width 基础态写法，
    # 判据要求**再也回不去**（注释里提到旧写法不算 —— strip_comments 会剥掉）。
    ("A179 标签条无 max-width 断点",     "web/src/components/TabBar.vue", "@media (max-width"),
    ("A180 模板页无 max-width 断点",     "web/src/views/TemplatesView.vue", "@media (max-width"),
    ("A181 版本历史无 max-width 断点",   "web/src/components/VersionHistoryDialog.vue", "@media (max-width"),
    ("A182 设置窗体无 max-width 断点",   "web/src/components/SettingsDialog.vue", "@media (max-width"),
    ("A183 移动底栏无 max-width 断点",   "web/src/components/MobileTabBar.vue", "@media (max-width"),
    ("A184 任务视图无 max-width 断点",   "web/src/views/TasksView.vue", "@media (max-width"),
    ("A185 日历视图无 max-width 断点",   "web/src/views/CalendarView.vue", "@media (max-width"),

    # 4.13「缩放」：页面在浏览器 200% 缩放下不丢内容，**不依赖 user-scalable=no**。
    # 写死禁缩放等于剥夺低视力用户的放大能力，是 iOS Safari 明确无视、Lighthouse
    # 直接扣分的反模式。
    ("A186 视口不禁用缩放",           "web/index.html", "user-scalable=no"),
    ("A187 视口不锁最大缩放",         "web/index.html", "maximum-scale=1"),
]



def main():
    fail = 0

    print("── 应当存在 ──")
    for name, rel, needle in MUST_HAVE:
        src = read(rel)
        if src is None:
            print(f"FAIL  {name}  （文件不存在：{rel}）")
            fail += 1
            continue
        ok = needle in haystack(src, rel)
        print(f"{'PASS' if ok else 'FAIL'}  {name}")
        if not ok:
            print(f"        期望在 {rel} 找到：{needle!r}")
            fail += 1

    print("\n── 应当已消失 ──")
    for name, rel, needle in MUST_NOT_HAVE:
        src = read(rel)
        if src is None:
            print(f"FAIL  {name}  （文件不存在：{rel}）")
            fail += 1
            continue
        ok = needle not in haystack(src, rel)
        print(f"{'PASS' if ok else 'FAIL'}  {name}")
        if not ok:
            print(f"        {rel} 中仍存在：{needle!r}")
            fail += 1

    total = len(MUST_HAVE) + len(MUST_NOT_HAVE)
    print(f"\nA 组：{total - fail}/{total} 通过")
    return 1 if fail else 0


if __name__ == "__main__":
    sys.exit(main())
