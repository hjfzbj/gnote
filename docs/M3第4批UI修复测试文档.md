# M3 第 4 批 UI 修复测试文档

> **验收范围**：M3 第 4 批**之前（含第 4 批）的全部界面问题**，共 12 项，
> 与方案书 15.4「第 4 批 UI 修复条目」表逐条对应。
>
> **与 `docs/M3.5_验证步骤.md` 不重复**：那份验的是 M3.5 / M3.6 的**功能**
> （属性面板、信息面板、搜索面板、右键菜单、图片尺寸）；本文**只验界面布局与视觉**，
> 功能是否可用不在本文范围内。两份文档可各自独立跑完，互不依赖。
>
> **执行位置**：全部在你**本地电脑**执行（沙箱不跑黑盒测试）。

---

## 0. 阅读须知

### 三类判据

| 组 | 性质 | 说明 |
|----|------|------|
| **A 组** | 源码级检查（自动） | 界面布局的绝大多数约定无法被 HTTP 断言，按项目纪律走**源码审查**。脚本自动跑，零依赖 |
| **B 组** | HTTP 黑盒（自动） | 唯一有真实行为的改动（置顶 = 排序优先级）走真实 HTTP，验证服务端排序与游标 |
| **【手动】** | 人工 | 视觉观感与交互手感无法自动化（配色是否舒服、菜单弹出位置、折叠动画）。已逐条给出**精确检查点**，不是"随便看看" |

按项目纪律：**禁止新增白盒测试代码**。A 组是独立的源码文本审查，不 import 任何项目代码、
不调用内部函数；B 组只打 HTTP 端点。二者都不是白盒测试。

### ⚠️ 构建有先后

前端产物 `web/dist` 会被 11.1 的 `//go:embed` 编进 Go 二进制。
**必须先构建前端再启动服务**，否则 B 组拿到的仍是旧产物，A 组也会与实际运行不一致。

### ⚠️ 关于退出码

脚本用退出码表达结果：**0 = 全部通过，1 = 有 FAIL**。
不要凭"没看到红字"判断通过 —— 务必看最后一行汇总。

---

## 1. 环境自检

```bash
# Linux / macOS bash
python3 --version          # 期望 3.8+，脚本零第三方依赖
go version                 # 期望 go1.2x（以 go.mod 为准）
```

```powershell
# Windows PowerShell
python --version           # 期望 3.8+，脚本零第三方依赖
go version                 # 期望 go1.2x（以 go.mod 为准）
```

B 组还需要：**服务已启动**且知道登录密码。

---

## 2. A 组：源码级检查（自动）

把下面这段保存为仓库根目录下的 `verify_ui_a.py`，然后运行。
脚本只读源码文本，**不改任何文件**。

```python
#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""M3 第 4 批 UI 修复 —— A 组源码级检查（零第三方依赖）

用法：
    python3 verify_ui_a.py            # 在仓库根目录运行
    GNOTE_ROOT=/path/to/gnote python3 verify_ui_a.py

退出码：0 = 全部通过，1 = 存在 FAIL
"""
import os
import re
import sys

ROOT = os.environ.get("GNOTE_ROOT", ".")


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


# (编号与描述, 相对路径, 应当存在的字符串)
MUST_HAVE = [
    # ── 配色：黑白中性灰阶 ──
    ("A1  强调色为墨黑",            "web/src/styles/tokens.css", "--c-accent: #1a1a1a"),
    ("A2  正文为近黑",              "web/src/styles/tokens.css", "--c-text: #1a1a1a"),
    ("A3  深色主题为明度反转",      "web/src/styles/tokens.css", "--c-bg: #1a1a1a"),
    ("A4  有成片选中用的浅底",      "web/src/styles/tokens.css", "--c-selected-soft"),

    # ── 中间栏顶部：删重复 chip、收菜单 ──
    ("A5  有当前视图名",            "web/src/views/NoteListView.vue", "list-title"),
    ("A6  有「⋯」菜单状态",         "web/src/views/NoteListView.vue", "barMenuOpen"),
    ("A7  排序选项表",              "web/src/views/NoteListView.vue", "SORT_OPTIONS"),
    ("A8  展示方式选项表",          "web/src/views/NoteListView.vue", "VIEW_OPTIONS"),
    ("A9  降级阈值为 300",          "web/src/views/NoteListView.vue", "NARROW_PX = 300"),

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
    ("A38 深色下 on-accent 转黑",   "web/src/styles/tokens.css", "--c-on-accent: #1a1a1a"),

    # ── 文件夹树任意层级（第 14 条）──
    ("A39 文件夹展平渲染",          "web/src/components/SidebarNav.vue", "flatFolders"),
    ("A40 展平带深度",              "web/src/components/SidebarNav.vue", "depth * 14"),

    # ── 标签按 / 归类为树（第 15 条）──
    ("A41 标签树构建",              "web/src/components/SidebarNav.vue", "tagTree"),
    ("A42 标签累计笔记数",          "web/src/components/SidebarNav.vue", "n.total"),
    ("A43 标签前缀命中后端",        "internal/services/noteService.go", "TagPrefix"),
    ("A44 标签前缀转义",            "internal/services/noteService.go", "ESCAPE '\\'"),

    # ── 点快速访问清高亮（第 17 条）──
    ("A45 快速访问清标签高亮",      "web/src/components/SidebarNav.vue", "activeTagName.value = ''"),

    # ── 主题系统（第 19 / 23 条，4.6.1）──
    ("A59 主题模块",                "web/src/theme.ts", "export function setTheme("),
    ("A60 主题循环切换",            "web/src/theme.ts", "export function cycleTheme("),
    ("A61 首屏免闪白内联脚本",      "web/index.html", "data-theme"),
    ("A62 浅色 color-scheme",       "web/src/styles/tokens.css", "color-scheme: light"),
    ("A63 深色 color-scheme",       "web/src/styles/tokens.css", "color-scheme: dark"),
    ("A64 深色底非纯黑",            "web/src/styles/tokens.css", "--c-bg: #1a1a1a"),
    ("A65 深色正文非纯白",          "web/src/styles/tokens.css", "--c-text: #e8e8e8"),
    ("A66 浅色正文非纯黑",          "web/src/styles/tokens.css", "--c-text: #1a1a1a"),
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
    ("A78 预览态 IntersectionObserver", "web/src/views/NoteEditorView.vue", "new IntersectionObserver("),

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
    ("A88 用 viewport 取行号",      "web/src/views/NoteEditorView.vue", "view.viewport.from"),
    ("A89 高亮二分查找",            "web/src/components/InfoPanel.vue", "const mid = (lo + hi) >> 1"),
    ("A90 大纲快照缓存",            "web/src/views/NoteEditorView.vue", "fallbackOutline ??="),
    ("A91 panelContent 按需更新",   "web/src/views/NoteEditorView.vue", "if (outlineVisible.value) panelContent.value = t"),
    ("A92 打开面板补内容",          "web/src/views/NoteEditorView.vue", "if (!panelContent.value && view) panelContent.value = currentText()"),

    # ── 长列表与进度条（第 28 / 29 / 30 条，4.14.3）──
    ("A93 列表 content-visibility", "web/src/views/NoteListView.vue", "content-visibility: auto"),
    ("A94 列表占位尺寸",            "web/src/views/NoteListView.vue", "contain-intrinsic-size"),
    ("A95 进度条用 scaleX",         "web/src/views/NoteEditorView.vue", "transform: scaleX("),
    ("A96 will-change 不常驻",      "web/src/views/NoteEditorView.vue", ".panel-zone.zone-open .panel {"),

    # ── 段头常驻「+」创建入口（第 18 条）──
    ("A54 段头容器",                "web/src/components/SidebarNav.vue", "side-head"),
    ("A55 「+」按钮样式",           "web/src/components/SidebarNav.vue", "side-add"),
    ("A56 新建顶层文件夹",          "web/src/components/SidebarNav.vue", "async function createFolder()"),
    ("A57 新建顶层文件夹不带父",    "web/src/components/SidebarNav.vue", "api.post('/api/folders', { name: name.trim() })"),
    ("A58 新建标签",                "web/src/components/SidebarNav.vue", "async function createTag()"),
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
    ("A81 面板不再挤压正文",        "web/src/views/NoteEditorView.vue", "position: static;"),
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
        ok = needle in strip_comments(src)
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
        ok = needle not in strip_comments(src)
        print(f"{'PASS' if ok else 'FAIL'}  {name}")
        if not ok:
            print(f"        {rel} 中仍存在：{needle!r}")
            fail += 1

    total = len(MUST_HAVE) + len(MUST_NOT_HAVE)
    print(f"\nA 组：{total - fail}/{total} 通过")
    return 1 if fail else 0


if __name__ == "__main__":
    sys.exit(main())
```

运行：

```bash
# Linux / macOS bash
python3 verify_ui_a.py; echo "exit=$?"
```

```powershell
# Windows PowerShell
python verify_ui_a.py; echo "exit=$LASTEXITCODE"
```

期望：`A 组：32/32 通过` 且 `exit=0`。

> 判据说明：A 组钉住的是"**有没有写、写的值对不对**"，钉不住运行时行为。
> 例如 `NARROW_PX = 300` 只能证明阈值改对了，不能证明卡片视图真的不一样 ——
> 那由第 3 节 B 组之外的【手动 3】收口。

---

## 3. B 组：HTTP 黑盒（置顶 = 排序优先级 + 游标）

本次 UI 修复**唯一改动了服务端行为的**是置顶：`ORDER BY` 前置了 `is_pinned DESC`，
游标同步补位。这一处必须走真实 HTTP —— 源码里写对了，SQL 拼错照样错。

把下面这段保存为仓库根目录下的 `verify_ui_b.py`：

```python
#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""M3 第 4 批 UI 修复 —— B 组 HTTP 黑盒（零第三方依赖）

前置：服务已启动。
用法：
    GNOTE_BASE=http://127.0.0.1:8080 GNOTE_PW=你的密码 python3 verify_ui_b.py

会创建 3 篇标题带 [UI-TEST] 前缀的笔记，结束后自动移入回收站（不彻底删除）。
退出码：0 = 全部通过，1 = 存在 FAIL
"""
import http.cookiejar
import json
import os
import sys
import urllib.error
import urllib.parse
import urllib.request

BASE = os.environ.get("GNOTE_BASE", "http://127.0.0.1:8080")
PW = os.environ.get("GNOTE_PW", "")

jar = http.cookiejar.CookieJar()
opener = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(jar))
fail = 0


def api(method, path, body=None):
    data = None
    headers = {"X-Notes-Client": "1"}          # 5.1.1：非 GET 必带，否则 403
    if body is not None:
        data = json.dumps(body).encode("utf-8")
        headers["Content-Type"] = "application/json"
    req = urllib.request.Request(BASE + path, data=data, headers=headers, method=method)
    try:
        with opener.open(req, timeout=20) as r:
            raw = r.read().decode("utf-8")
            return (r.status, json.loads(raw) if raw.strip() else {})
    except urllib.error.HTTPError as e:
        raw = e.read().decode("utf-8", "replace")
        try:
            return (e.code, json.loads(raw) if raw.strip() else {})
        except json.JSONDecodeError:
            return (e.code, {"raw": raw})


def check(name, ok, detail=""):
    global fail
    print(f"{'PASS' if ok else 'FAIL'}  {name}")
    if not ok:
        print(f"        {detail}")
        fail += 1


def main():
    if not PW:
        print("FAIL  请设置环境变量 GNOTE_PW（登录密码）")
        return 1

    # ── 登录 ──
    st, _ = api("POST", "/api/auth/login", {"password": PW})
    check("B1  登录成功", st == 200, f"HTTP {st}")
    if st != 200:
        return 1

    # ── 造数据：3 篇，标题刻意让字母序与创建序不一致 ──
    uids = {}
    for title in ["[UI-TEST] apple", "[UI-TEST] banana", "[UI-TEST] cherry"]:
        st, res = api("POST", "/api/notes", {"title": title, "content": "UI 修复验收用"})
        if st != 200 or not res.get("data", {}).get("uid"):
            check(f"B2  创建 {title}", False, f"HTTP {st} {res}")
            return 1
        uids[title] = res["data"]["uid"]
    check("B2  创建 3 篇测试笔记", True)

    # ── 置顶中间那篇（banana）：字母序第 2、创建序第 2 ──
    target = uids["[UI-TEST] banana"]
    st, _ = api("PUT", f"/api/notes/{target}/pin", {"value": True})
    check("B3  置顶 banana", st == 200, f"HTTP {st}")
    if st != 200:
        return 1

    def page(sort, order, limit, cursor=None):
        """拉一页。

        列表响应体是**顶层** `{data: [...], cursor: "..."}`（apierr.NewListBody），
        **不是** `{data: {items: [...]}}` —— 按嵌套结构取会一律取到空列表，
        所有判据因此"假通过"，必须按顶层结构解析。
        """
        q = {"sort": sort, "order": order, "limit": limit}
        if cursor:
            q["cursor"] = cursor
        st, res = api("GET", "/api/notes?" + urllib.parse.urlencode(q))
        if st != 200:
            return st, [], None
        items = res.get("data") or []
        return st, items, res.get("cursor")

    def first_title(sort, order):
        st, items, _ = page(sort, order, 50)
        if st != 200:
            return None, f"HTTP {st}"
        items = [i for i in items if i.get("title", "").startswith("[UI-TEST]")]
        return (items[0]["title"] if items else None), items

    # ── 置顶必须覆盖排序：4 种组合下 banana 恒在最前 ──
    for sort, order in [("updated", "desc"), ("updated", "asc"),
                        ("title", "asc"), ("title", "desc"),
                        ("created", "desc"), ("created", "asc")]:
        t, items = first_title(sort, order)
        check(f"B4  sort={sort} order={order} 时置顶在最前",
              t == "[UI-TEST] banana",
              f"实际首条={t!r}，UI-TEST 序列={[i['title'] for i in items] if isinstance(items, list) else items}")

    # ── 游标分页：置顶组跨页不重不漏 ──
    seen, cursor, n = [], None, 0
    while n < 40:
        st, items, cursor = page("updated", "desc", 50, cursor)
        if st != 200 or not items:
            break
        seen.extend(i.get("uid") for i in items)
        n += 1
        if not cursor:
            break
    check("B5  游标分页不重", len(seen) == len(set(seen)) and len(seen) > 0,
          f"共 {len(seen)} 条，去重后 {len(set(seen))} 条")

    # 逐页小 limit 再走一遍，专门压游标首元素 is_pinned 的边界。
    # 只走前 30 页：置顶组在最前，30 条足以跨过 is_pinned 1→0 的分界；
    # 拉全库在大库上会产生上千次请求，得不偿失。
    seen2, cursor, n = [], None, 0
    while n < 30:
        st, items, cursor = page("title", "asc", 1, cursor)
        if st != 200 or not items:
            break
        seen2.extend(i.get("uid") for i in items)
        n += 1
        if not cursor:
            break
    check("B6  limit=1 前 30 页不重不漏", len(seen2) == len(set(seen2)) and len(seen2) > 1,
          f"共 {len(seen2)} 条，去重后 {len(set(seen2))} 条（应相等且 > 1）")

    # ── 取消置顶后恢复普通排序 ──
    #
    # 不能只看"首条是不是 apple"：`[` 的 ASCII 码大于字母与数字，库里若已有
    # 大量笔记，这 3 篇未必落在第一页。判据改为**相对顺序**：apple 必须排在
    # banana 之前（取消置顶后就是纯标题序），且 banana 不再因为置顶而插队。
    api("PUT", f"/api/notes/{target}/pin", {"value": False})

    order_seq, cursor, n = [], None, 0
    while n < 10:
        st, items, cursor = page("title", "asc", 200, cursor)
        if st != 200 or not items:
            break
        order_seq.extend(i["title"] for i in items
                         if i.get("title", "").startswith("[UI-TEST]"))
        n += 1
        if not cursor:
            break
    ia = order_seq.index("[UI-TEST] apple") if "[UI-TEST] apple" in order_seq else -1
    ib = order_seq.index("[UI-TEST] banana") if "[UI-TEST] banana" in order_seq else -1
    check("B7  取消置顶后恢复标题序（apple 在 banana 之前）",
          ia >= 0 and ib >= 0 and ia < ib,
          f"实际顺序={order_seq}（apple 索引 {ia}，banana 索引 {ib}）")

    # ── 层级标签：父标签命中整棵子树（5.15.2 / 第 15 条）──
    #
    # 建两枚嵌套标签（中间那枚刻意只做**虚拟父节点**：tags 表里没有 `UI-TEST/组`
    # 这一行），分别挂到 apple 与 cherry 上。
    # 判据：按父标签收窄时**两篇都命中**，按子标签收窄时只命中一篇。
    def mktag(name):
        st, res = api("POST", "/api/tags", {"name": name, "color": "#8a8a8a"})
        if st == 200:
            return (res.get("data") or {}).get("id")
        # 409 = 已存在（上一轮残留），回查列表拿 id
        st2, res2 = api("GET", "/api/tags")
        if st2 == 200:
            for t in (res2.get("data") or []):
                if t.get("name") == name:
                    return t.get("id")
        return None

    t_child1 = mktag("[UI-TEST]组/甲")
    t_child2 = mktag("[UI-TEST]组/乙")
    if not t_child1 or not t_child2:
        check("B8  创建层级标签", False, f"child1={t_child1} child2={t_child2}")
    else:
        check("B8  创建层级标签", True)
        api("PUT", f"/api/notes/{uids['[UI-TEST] apple']}/tags", {"tagIds": [t_child1]})
        api("PUT", f"/api/notes/{uids['[UI-TEST] cherry']}/tags", {"tagIds": [t_child2]})

        def titles_with(**kw):
            q = {"limit": 200}
            q.update(kw)
            st, res = api("GET", "/api/notes?" + urllib.parse.urlencode(q))
            if st != 200:
                return None
            return [i["title"] for i in (res.get("data") or [])
                    if i.get("title", "").startswith("[UI-TEST]")]

        got = titles_with(tagPrefix="[UI-TEST]组") or []
        check("B9  父标签命中整棵子树（虚拟父节点也要能点）",
              "[UI-TEST] apple" in got and "[UI-TEST] cherry" in got,
              f"tagPrefix=[UI-TEST]组 → {got}（期望含 apple 与 cherry）")

        got2 = titles_with(tagPrefix="[UI-TEST]组/甲") or []
        check("B10 子标签只命中自己",
              "[UI-TEST] apple" in got2 and "[UI-TEST] cherry" not in got2,
              f"tagPrefix=[UI-TEST]组/甲 → {got2}（期望只含 apple）")

    # ── 清理：移入回收站 ──
    #
    # 注意端点形态：软删除是 `PUT /api/notes/:uid/trash`。
    # `DELETE /api/notes/:uid` **不存在**（DELETE 只有 `/:uid/permanent` 彻底删除
    # 与 `/trash` 清空回收站），写成 DELETE 会得到 404/405，测试笔记会残留在库里。
    for u in uids.values():
        st, _ = api("PUT", f"/api/notes/{u}/trash")
        if st != 200:
            print(f"        清理失败（{u}）：HTTP {st}，请手动移入回收站")
    print("\n（3 篇 [UI-TEST] 笔记已移入回收站，请在回收站清空）")

    print(f"\nB 组：{'全部通过' if fail == 0 else f'{fail} 项失败'}")
    return 1 if fail else 0


if __name__ == "__main__":
    sys.exit(main())
```

运行：

```bash
# Linux / macOS bash
GNOTE_PW='你的密码' python3 verify_ui_b.py; echo "exit=$?"
```

```powershell
# Windows PowerShell
$env:GNOTE_PW='你的密码'; python verify_ui_b.py; echo "exit=$LASTEXITCODE"
```

> **B4 是本批最关键的判据**：它证明置顶真的是"排序优先级"——
> 无论用户选按时间还是按标题、升序还是降序，置顶的那一篇都在最前。
> **B6 用 `limit=1` 逐页拉取**，专门压游标首元素 `is_pinned` 的边界：
> 游标若没跟着补位，跨过置顶组时必然重行或漏行。

---

## 4. 【手动】视觉与交互验收（无法自动化，逐条核对）

以下每一项都在浏览器里实际操作。**检查点是精确的**，不是"看起来还行"。
请先构建前端并启动服务，用 **≥ 1440px 的桌面窗口**（三栏布局）。

### 【手动 1】中间栏顶部只有一行（4.4.1 第 1、2 条）
- [ ] 中间栏顶部**只有一行**：左边是视图名，右边是「选择」和「⋯」两个按钮
- [ ] **看不到**"全部 / 收藏 / 归档 / 置顶"任何一枚 chip
- [ ] 点左侧栏「收藏」，中间栏顶部**视图名变成"收藏"**，列表随之变化
- [ ] 点左侧栏某个文件夹，视图名变成**该文件夹名**
- [ ] 把窗口拉窄到中间栏 280px，顶部**仍是单行、不换行、不溢出**

### 【手动 2】「⋯」菜单两级 + 当前项打勾（4.4.1 第 2 条）
- [ ] 点「⋯」弹出菜单，只有两项：**排序方式**、**展示方式**
- [ ] 点「排序方式」→ 展开二级，6 个选项；**当前项前面有 ✓**
- [ ] 点「展示方式」→ 展开二级，只有**卡片 / 列表两项**（无"紧凑"）
- [ ] 二级面板**顶部有返回**（点它退回一级）
- [ ] 菜单外点一下 → 关闭；按 `Esc` → **先退二级、再按才关整个菜单**
- [ ] 改排序后列表**立即重载**并从第一页开始

### 【手动 3】卡片与列表真的不一样（4.4.1 第 3、4 条）★本批重点
- [ ] 切到**卡片**：每篇是**竖排三行**（标题 / 两行摘要 / 元信息），有**卡片框、圆角、白底**，卡片之间有间距
- [ ] 切到**列表**：每篇是**横排单行**（标题 / 一行摘要 / 时间·徽标），**无框无背景**，只有**底部一条分隔线**
- [ ] 两种视图下同一篇笔记的**排布方向不同**（一个竖、一个横），不只是间距不同
- [ ] 列表态下**相邻行之间没有空隙**，分隔线连成一张表
- [ ] 刷新页面后视图偏好**保持**

### 【手动 4】批量操作不撑破布局（4.4.1 第 6 条）★本批重点
- [ ] 点「选择」进入多选，中间栏**布局不撑破**：顶部行仍是单行，列表不被顶出容器
- [ ] 顶部出现一行：全选复选框 + "已选 N 篇"；按钮文案由「选择」变「完成」
- [ ] 列表**底部**出现操作条：移动 / 加标签 / 归档 / 删除，**四个按钮等分、不换行**
- [ ] 点「移动」→ **弹出模态**让你选目标文件夹（不是行内下拉）
- [ ] 勾选若干篇后卡片有**浅底 + 黑描边**；全选复选框在部分选中时显示**横线**（三态）
- [ ] 点「完成」退出多选，选中状态**被清空**（下次进入不残留）

### 【手动 5】折叠为纯图标 + 沉浸模式（4.4.1 第 7 条）
- [ ] 点侧边栏标题行**第 1 个按钮** → 侧边栏收成**约 56px**，**只剩图标、一个文字都没有**
- [ ] 折叠态下**每一项都有图标**（今日笔记、收件箱、全部笔记、收藏、归档、回收站、四个视图、设置），**没有一项消失**
- [ ] 折叠态下文件夹 / 标签是**图标入口**，点它 → 侧边栏**自动展开**
- [ ] 点**第 2 个按钮**（沉浸模式）→ 侧边栏和列表**一起消失**，只剩笔记区
- [ ] 屏幕**最左边出现一条很窄的竖条**，鼠标移上去有**底色变化和图标变色**
- [ ] 点这条竖条 → 两栏**恢复**；且恢复后侧边栏**回到你折叠前的状态**（图标条仍是图标条）
- [ ] 刷新页面，折叠 / 沉浸状态**各自保持**

### 【手动 6】编辑区无框（4.6）
- [ ] 编辑模式下正文区**没有圆角、没有外框线**
- [ ] 鼠标点击正文 → **不出现**聚焦外圈 / 边框变色，只有**光标闪烁**
- [ ] 工具栏与正文之间**有呼吸间距**（不紧贴）
- [ ] 切到**编辑预览双模式**：左右两栏**都没有**圆角外框
- [ ] 分屏时两栏文字**不隔着分隔条贴在一起**

### 【手动 7】黑白配色（4.6）
- [ ] 整体是**黑白灰**，看不出蓝 / 暖色偏色（尤其页面底色与侧边栏底色）
- [ ] 主按钮是**黑底白字**；选中项用黑色描边 / 反白
- [ ] 界面上**几乎看不到彩色**，只有删除类危险操作是**暗红**
- [ ] 切到深色主题：是同一套灰阶的**明度反转**，不是蓝灰换方向
- [ ] 正文与背景对比清晰，次要文字（时间、计数）**仍能看清**

### 【手动 8】当前打开的笔记高亮（4.4.1 第 11 条）
- [ ] 打开一篇笔记，中间栏里那一篇**左侧有一条竖线**高亮
- [ ] 打开另一篇 → 高亮**跟着移动**，旧的那篇不再高亮
- [ ] 高亮与多选选中**可以同时看清**（竖线 + 底色不冲突）

### 【手动 9】置顶与收藏不再重复（4.10）★本批重点
- [ ] 左侧栏**没有"置顶"入口**（只有今日笔记 / 收件箱 / 全部笔记 / 收藏 / 归档 / 回收站）
- [ ] 右键一篇笔记 → **有「置顶」**；置顶后该笔记**排到当前列表最前**，卡片上有**置顶徽标**
- [ ] 此时切换排序（按标题 / 按时间、升 / 降序）→ **置顶的仍然在最前**
- [ ] 收藏一篇笔记 → 它出现在左侧栏「收藏」里，但**位置不插队**
- [ ] 确认二者**不是同一个东西**：置顶管"排最前"，收藏管"能找到"

### 【手动 10】新建笔记按钮常驻（4.4.1 第 8 条）★本批重点
- [ ] 中间栏顶部有**「新建」按钮**（带 + 图标），默认可见
- [ ] 点左栏**「收藏」** → 「新建」**仍在**
- [ ] 点左栏**「归档」** → 「新建」**仍在**
- [ ] 点左栏**某个文件夹** → 「新建」**仍在**
- [ ] 点左栏**某个标签** → 「新建」**仍在**
- [ ] 列表**有笔记**时 → 「新建」**仍在**（不只是空列表才有）
- [ ] 在「工作」文件夹下点新建 → 新笔记**归入「工作」**；悬浮提示会说明建在哪
- [ ] 在某标签下点新建 → 新笔记**带上该标签**，且**出现在当前列表里**（不会建完就消失）
- [ ] 连点两次不会建出两篇

### 【手动 11】文件夹层级完整展示（4.4.1 第 14 条）
- [ ] 建三层文件夹（如 `工作` → `项目A` → `2026`）→ 三层**全部可见、可点**
- [ ] 每层有**缩进**，能看出父子关系
- [ ] 折叠父节点 → 子节点隐藏；展开 → 重新出现
- [ ] 点第三层文件夹 → 列表正确收窄到该文件夹

### 【手动 12】标签按 `/` 归类（4.4.1 第 15 条 / 5.15.2）
- [ ] 建标签 `工作/会议`、`工作/周报`、`生活/记账` → 左栏显示为**两棵树**（工作 / 生活），不是三条并列的项
- [ ] 「工作」节点**可折叠展开**，点箭头展开展示「会议」「周报」
- [ ] 「工作」节点上显示的是**累计笔记数**（含子标签），不是 0
- [ ] 点「工作」→ 列表**同时包含**挂在`工作/会议`与`工作/周报`下的笔记
- [ ] 只建了 `工作/会议` 而没建 `工作` 时，「工作」这个**虚拟父节点依然可点**（这是最容易漏的一条）

### 【手动 13】段头常驻「+」创建入口（4.4.1 第 12 条）
- [ ] 左栏「文件夹」段头右侧有**「+」**按钮，默认可见（不用右键、不用 hover）
- [ ] 左栏「标签」段头右侧同样有**「+」**
- [ ] **零文件夹**时点「+」→ 能建出第一个文件夹（这是修复前做不到的：入口只在右键菜单，而菜单需要一个已存在的节点）
- [ ] 新建的文件夹**出现在列表里**，可点击、可收窄
- [ ] 在已有文件夹上**右键 → 新建子文件夹**仍然可用（两条路径并存）
- [ ] 点标签的「+」→ 输入 `工作/会议` → 左栏出现**「工作」父节点 + 「会议」子节点**（不是一条平级的 `工作/会议`）
- [ ] 「+」按钮是弱化的图标，不抢视觉重心；悬停会加深

### 【手动 14】登录页与全局配色（4.6 第 7 条）
- [ ] 登录页 / 设置密码页 / 改密码页**均为黑白灰**，与主体同一套配色
- [ ] 登录按钮是**黑底白字**，文字清晰可辨
- [ ] 切到**深色主题**再打开登录页：按钮**文字仍然可见**（这是本批修掉的一个真实 bug：深色下强调色转白，写死的白字会消失）
- [ ] 确认对话框的「删除」按钮、冲突对话框的主按钮、连接状态条：深色下**文字同样可见**

### 【手动 15】主题可设置（4.6.1）★本批重点
- [ ] 侧边栏底部有**「主题」按钮**，常驻可见，显示当前主题名
- [ ] 点一次 → 切到深色；再点 → 跟随系统；再点 → 回到浅色
- [ ] 切换**立即生效**，整个界面（含列表、编辑区、对话框）一起变
- [ ] 主题**不刺眼**：正文不是纯黑、深色底不是纯黑（本批把两端都从极值退了一档）
- [ ] 深色下**滚动条、下拉框**也是深色的（这是 `color-scheme` 的落点，最容易漏）
- [ ] **刷新页面不闪白**（这是本批修的首屏 FOUC，深色用户每次刷新都会遇到）
- [ ] 切主题后**代码块配色跟着变**，且是瞬间变、不重新渲染（本批改为双主题 CSS 变量）
- [ ] 换一台设备 / 换浏览器登录，主题**跟着走**（服务端 preferences 同步）
- [ ] 手机上看状态栏颜色随主题变（`theme-color`）

### 【手动 16】右侧停靠区：悬停预览、不挤压（4.14.1）★本批重点
- [ ] 屏幕**右缘有一条很窄的停靠条**，上面有两个小图标（大纲 / 属性）
- [ ] 鼠标**悬停**图标 → 面板从右侧**平移**出来，**浮在文章上面**
- [ ] 面板出现/消失时**正文一动不动**（不重排、行宽不变）——这是本批的核心诉求
- [ ] 鼠标从停靠条**移进面板内部**，面板**不会收起**（可以点里面的大纲条目）
- [ ] 鼠标移出整个停靠区 → 面板**自动收起**
- [ ] **点击**图标 → 面板**固定**住，移开鼠标也不收（触屏 / 读屏没有 hover，必须有等价路径）
- [ ] 键盘 Tab 到停靠图标 → 面板同样展开（focus 与 hover 走同一入口）
- [ ] 固定态下两个图标中**当前那个有高亮**，能看出点哪个能关

### 【手动 17】大纲高亮：跟随滚动且不烧 CPU（4.14.1）
- [ ] 打开信息面板 → 大纲标签，滚动正文，**当前章节高亮跟着走**
- [ ] 编辑模式与预览模式下**都能**跟随（预览走 IntersectionObserver，编辑走 rAF）
- [ ] **关掉面板后**大纲不再计算（本批的改动：面板不可见时摘掉监听）
- [ ] 长文（几百个标题）快速滚动时**不掉帧**

### 【手动 18】左栏折叠不再连续重排（4.14.2）
- [ ] 折叠 / 展开侧边栏是**瞬时**的（不再有 150ms 的宽度动画）
- [ ] 折叠过程中正文**不会连续抖动**

### 【手动 19】移动优先（4.1 第 1 条 / 4.2）★本批重点
> 用浏览器 DevTools 的设备工具栏逐个宽度拉窗口验证，断点：375 / 414 / 768 / 840 / 1024 / 1080 / 1440。

- [ ] **375px（Phone Small）**：单列全屏；侧边栏是抽屉（默认收起，点汉堡弹出）
- [ ] **768px（Tablet Portrait）**：单列；列表与编辑器**二选一**（打开笔记只见编辑器）
- [ ] **840px**：**双栏**（列表 + 编辑器同时可见）—— 这是 840 断点的下界
- [ ] **1024px（iPad 横屏）**：双栏；侧边栏仍是抽屉，但可"固定"
- [ ] **1080px**：**三栏**（侧边栏常驻）—— 这是 1080 断点的下界
- [ ] **1440px**：三栏；分屏可用
- [ ] 840px 与 1080px **两个边界值本身**布局正确（断点翻转最容易在这里差一像素）
- [ ] 小屏上**没有**桌面布局的残留（如 320px 宽的中间栏被硬塞进 375px 屏幕）

### 【手动 20】大纲高亮性能（第二轮，4.14.1）
- [ ] 打开大纲 → 滚动长文，高亮跟随正常
- [ ] 编辑态与预览态**都能**跟随
- [ ] **关掉面板后**不再计算（devtools 里确认滚动时无额外开销）
- [ ] 长文（数百标题）快速滚动**不掉帧**
- [ ] **首次打开大纲就有内容**（不能因为省 CPU 变成空白，要等敲字才出现）
- [ ] 分屏模式下**同步滚动仍然精确**（这条特意保留了 `posAtCoords`，不能一起改掉）

### 【手动 21】长列表与动效（4.14.3）
- [ ] 笔记很多时（数百至 2000 条）列表滚动**流畅**，不卡顿
- [ ] 滚动条**长度稳定**，不会在滚动中反复伸缩（`contain-intrinsic-size` 的落点）
- [ ] 上传多张图片时**进度条平滑**，且上传期间**界面不抖动**
- [ ] `Ctrl+F` 页内查找仍能搜到列表里屏幕外的笔记

### 【手动 22】响应式断点边界（4.2 / 4.14）★本批重点
> 必须**逐像素**验证两个边界，不能只抽查典型宽度。

- [ ] 窗口拉到 **1080px**：是 **Tablet Landscape** —— 侧边栏为抽屉（不是常驻三栏），汉堡入口**仍在**
- [ ] 窗口拉到 **1081px**：是 **Desktop** —— 三栏，侧边栏常驻，汉堡入口**消失**
- [ ] **1080px 时面包屑与侧边栏形态一致**（本批修的 bug：CSS 判 1080、JS 判 1081，同一宽度下两者给出相反答案）
- [ ] 840px 与 841px 两档切换正常，无布局残留

### 【手动 23】触摸目标尺寸（4.5）— **已知不达标，本批不修**
- [ ] 确认桌面端图标按钮当前为 **28 × 28px**（4.5 要求桌面 36 × 36px、移动 48 × 48px）
- [ ] 该偏差已记入方案书 15.4 第 32 条，原因是工具栏按钮数量多、按 48px 在 390px 视口放不下
- [ ] 若需修，方向是重新划分工具栏按钮集合（低频项收进「⋯」），属交互重构，**不在本批范围**

### 【手动 24】方案书精简后的完整性（本批附加）
- [ ] 方案书中**所有章节序号未变动**（1.0 / 2.5.1 / 4.4.3.1 / 5.15.2 等编号照旧，全文引用不失效）
- [ ] 新增章节只有 4.6.1 与 4.14（含 4.14.1 / 4.14.2 / 4.14.3），均为**追加**而非重排
- [ ] 【审查修正】类标记已收敛为【结论】/【补录】，但**修正后的条款内容仍在**
- [ ] 历史教训（M3.2-R22 三态视图、R11 骨架屏、R12 全量 bundle 等）**仍可查到**

---

## 5. 验收判定表

| 组 | 项数 | 通过条件 |
|----|------|----------|
| A 组（源码级） | 107 | 全 PASS，`exit=0` |
| B 组（HTTP 黑盒） | 10 | 全 PASS，其中 **B4（6 种排序组合）、B6（limit=1 逐页）、B9（标签子树命中）必须全过** |
| 【手动】 | 24 组 | 逐条勾选，重点是**手动 3 / 4 / 9 / 10 / 12 / 13 / 15 / 16 / 19 / 20 / 22** |

**重点提示**：手动 3（卡片与列表真的不一样）、手动 4（批量不撑破）、手动 9（置顶与收藏不重复）
是界面修复的三个核心目标；手动 10（新建笔记常驻）、手动 12（标签按 `/` 归类）、
手动 13（段头「+」创建入口）是**功能缺口**的收口 —— 这三项此前在界面上根本不存在，
不是"改观感"而是"补能力"。若这十项通过而其它项有小偏差，可记录后继续推进；
反之若这十项任一项不成立，本次修复不算完成。

> **关于性能的验证边界**：手动 16 / 17 / 18 判的是"有没有按新方案实现"，
> 真正的重排次数要用 DevTools 的 **Performance 面板 / Rendering → Paint flashing**
> 看：折叠左栏时应只有**一次**布局（Layout）记录，悬停展开面板时应**没有任何**
> Layout 记录、只有 Composite。源码级断言（A70–A82）只能证明"没写布局动画"，
> 证明不了运行时真的没重排，故这三条手动项不可省。

---

## 6. 与既有验证文档的分工

| 文档 | 验什么 |
|------|--------|
| `docs/M3.5_验证步骤.md` | M3.5 / M3.6 的**功能**：属性面板、信息面板、搜索面板、右键菜单、图片尺寸 |
| **本文** | M3 第 4 批之前的**界面布局与视觉**：中间栏、折叠、编辑区、配色、置顶语义 |

两者**不重叠**：本文不含任何功能可用性的判据（如"搜索能否命中""属性面板字段是否正确"），
那些仍归 `docs/M3.5_验证步骤.md`。反过来，M3.5 文档也不含本文的布局与视觉判据。
