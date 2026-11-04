package services

// 导入健壮性矩阵（第六十轮收尾）。
//
// 用户口径：导入是「整个笔记软件的核心」，普通导入必须少改原文、第三方来源规则
// 必须准确、正文一个字都不能丢、报告不能"报全绿"。这一层把导入里所有**纯函数**
// 的边界钉死 —— 它们决定"搬进来的正文是否原样、链接是否落空、路径是否逃逸"，
// 比黑盒 HTTP 判据更稳定、更快、更全。

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// buildZip 把一组文本条目打成内存 ZIP。用于 buildPendingFromZip / loadImportSource。
func buildZip(t *testing.T, entries map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip.Create(%q): %v", name, err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatalf("zip 写入 %q: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip.Close: %v", err)
	}
	return buf.Bytes()
}

func zipReader(t *testing.T, data []byte) *zip.Reader {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatalf("zip.NewReader: %v", err)
	}
	return zr
}

// ── 文件名口径 ───────────────────────────────────────────────────────

func TestImportMarkdownExtRecognition(t *testing.T) {
	cases := []struct {
		name string
		want bool
	}{
		{"a.md", true}, {"a.markdown", true}, {"a.mdown", true}, {"a.mkd", true},
		{"a.MD", true}, {"a.Markdown", true},
		{"a.txt", false}, {"a.png", false}, {"a", false}, {".md", true},
	}
	for _, c := range cases {
		if got := isMarkdownName(c.name); got != c.want {
			t.Errorf("isMarkdownName(%q) = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestImportTrimMarkdownExt(t *testing.T) {
	cases := map[string]string{
		"a.md":        "a",
		"a.markdown":  "a",
		"a.mdown":     "a",
		"a.mkd":       "a",
		"a.MD":        "a",
		"日记.MARKDOWN": "日记",
		"a.txt":       "a.txt",
		"noext":       "noext",
	}
	for in, want := range cases {
		if got := trimMarkdownExt(in); got != want {
			t.Errorf("trimMarkdownExt(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestImportStripBOM(t *testing.T) {
	if got := stripBOM("\ufeff# 标题"); got != "# 标题" {
		t.Errorf("头部 BOM 没剥掉：%q", got)
	}
	if got := stripBOM("# 无BOM"); got != "# 无BOM" {
		t.Errorf("误伤无 BOM：%q", got)
	}
	// BOM 只该出现在文件头部：中间出现的一律保留（那是正文内容）。
	if got := stripBOM("a\ufeffb"); got != "a\ufeffb" {
		t.Errorf("正文中间的 BOM 被误删：%q", got)
	}
}

// ── 路径穿越防护 ─────────────────────────────────────────────────────

func TestImportSafeZipName(t *testing.T) {
	ok := map[string]string{
		"notes/a.md":                 "notes/a.md",
		"a/b/c.md":                   "a/b/c.md",
		`dir\sub\x.md`:               "dir/sub/x.md",      // Windows 反斜杠归一
		"notes/../attachments/x.png": "attachments/x.png", // portable 模式的合法上跳
	}
	bad := []string{
		"", "../evil", "../../evil", "/abs/path", "C:/evil", "C:evil",
		`..\..\evil`, `\abs`,
	}
	for in, want := range ok {
		got, err := safeZipName(in)
		if err != nil {
			t.Errorf("safeZipName(%q) 误拒：%v", in, err)
			continue
		}
		if got != want {
			t.Errorf("safeZipName(%q) = %q, want %q", in, got, want)
		}
	}
	for _, in := range bad {
		if _, err := safeZipName(in); err == nil {
			t.Errorf("safeZipName(%q) 应拒绝却放行", in)
		}
	}
}

func TestImportResolveRelative(t *testing.T) {
	cases := []struct {
		base, rel string
		want      string
		wantErr   bool
	}{
		{"notes", "../attachments/x.png", "attachments/x.png", false}, // 合法上跳
		{"notes", "a/b.png", "notes/a/b.png", false},
		{"", "a.png", "a.png", false},
		{"notes", `..\x.png`, "x.png", false}, // 反斜杠归一
		{"notes", "../../evil", "", true},     // 逃逸出包根
		{"notes", "/abs", "", true},
	}
	for _, c := range cases {
		got, err := resolveRelative(c.base, c.rel)
		if c.wantErr {
			if err == nil {
				t.Errorf("resolveRelative(%q,%q) 应拒绝却返回 %q", c.base, c.rel, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("resolveRelative(%q,%q) 误拒：%v", c.base, c.rel, err)
			continue
		}
		if got != c.want {
			t.Errorf("resolveRelative(%q,%q) = %q, want %q", c.base, c.rel, got, c.want)
		}
	}
}

// ── Frontmatter：不丢正文、不误伤分隔线 ──────────────────────────────

func TestImportSplitFrontmatter(t *testing.T) {
	// 合法 YAML：标题 / 标签 / 别名都进结构化字段，正文剥掉。
	content := "---\ntitle: 我的笔记\ntags: [读书, 待办]\naliases:\n  - 别名1\n  - 别名2\n---\n# 正文\n\n内容\n"
	fm, rest := splitFrontmatter(content)
	if fm == nil {
		t.Fatal("合法 frontmatter 没解析出来")
	}
	if fm.Title != "我的笔记" {
		t.Errorf("title = %q", fm.Title)
	}
	if len(fm.Tags) != 2 || fm.Tags[0] != "读书" || fm.Tags[1] != "待办" {
		t.Errorf("tags = %v", fm.Tags)
	}
	if len(fm.Aliases) != 2 || fm.Aliases[0] != "别名1" {
		t.Errorf("aliases = %v", fm.Aliases)
	}
	if !strings.HasPrefix(rest, "# 正文") {
		t.Errorf("rest 应从正文开始：%q", rest)
	}

	// Markdown 分隔线形态**不是** frontmatter：必须原样保留，一个字都不能少。
	sep := "---\n这是引言\n---\n# 标题\n"
	fm2, rest2 := splitFrontmatter(sep)
	if fm2 != nil {
		t.Errorf("分隔线被误判成 frontmatter：%+v", fm2)
	}
	if rest2 != sep {
		t.Errorf("分隔线笔记被改动：%q", rest2)
	}

	// 空内容
	if fm3, rest3 := splitFrontmatter(""); fm3 != nil || rest3 != "" {
		t.Errorf("空内容异常：fm=%v rest=%q", fm3, rest3)
	}
}

// ── 标题抽取 ─────────────────────────────────────────────────────────

func TestImportTitleFromBody(t *testing.T) {
	cases := map[string]string{
		"# 标题\n\n正文":      "标题",
		"# 多  空格  标题\n正文": "多 空格 标题",
		"## 二级标题":         "", // 只认 H1
		"":                "",
	}
	for in, want := range cases {
		if got := titleFromBody(in); got != want {
			t.Errorf("titleFromBody(%q) = %q, want %q", in, got, want)
		}
	}

	// 扫描窗口是 30 行：超出窗口的 H1 不算（防正文中部的标题被当笔记标题）。
	longDoc := strings.Repeat("正文行\n", 35) + "# 中部标题\n"
	if got := titleFromBody(longDoc); got != "" {
		t.Errorf("超窗口的 H1 不该当标题：%q", got)
	}
}

// ── 散装 .md：BOM / CRLF / 空文件 / frontmatter ──────────────────────

func TestImportBuildPendingLoose(t *testing.T) {
	mt := time.Date(2026, 10, 28, 12, 0, 0, 0, time.UTC)

	// BOM + H1：BOM 剥掉、标题取 H1、正文保留 H1 行。
	n := buildPendingLoose("日记.md", "\ufeff# 我的日记\r\n\r\n正文\r\n", mt, false)
	if n.title != "我的日记" {
		t.Errorf("title = %q", n.title)
	}
	if n.body != "# 我的日记\r\n\r\n正文\r\n" {
		t.Errorf("body 没剥 BOM 或丢了 CRLF：%q", n.body)
	}

	// 空文件：标题退回文件名主干，正文为空。
	n2 := buildPendingLoose("空.md", "", mt, false)
	if n2.title != "空" {
		t.Errorf("空文件标题 = %q", n2.title)
	}
	if n2.body != "" {
		t.Errorf("空文件 body = %q", n2.body)
	}

	// frontmatter title 优先于 H1，正文（剥离后）从 H1 开始。
	withFM := "---\ntitle: FM标题\n---\n# 正文标题\n\n内容\n"
	n3 := buildPendingLoose("x.md", withFM, mt, false)
	if n3.title != "FM标题" {
		t.Errorf("frontmatter title = %q", n3.title)
	}
	if !strings.HasPrefix(n3.body, "# 正文标题") {
		t.Errorf("剥离 frontmatter 后 body 从 %q 开始", n3.body)
	}
	// frontmatter 原文留档，可无损还原（RawBlock 含分隔线与结尾换行）。
	if fmRaw, _ := n3.meta["frontmatterRaw"].(string); !strings.Contains(fmRaw, "title: FM标题") {
		t.Errorf("frontmatterRaw 丢失：%v", n3.meta["frontmatterRaw"])
	}

	// keepFM：正文一个字不动（含 frontmatter 段）。
	n4 := buildPendingLoose("x.md", withFM, mt, true)
	if n4.body != withFM {
		t.Errorf("keepFM 应保留 frontmatter：%q", n4.body)
	}
}

// ── ZIP 单篇：metadata 还原 + .markdown 标题 ─────────────────────────

func TestImportBuildPendingFromZip(t *testing.T) {
	meta := map[string]ExportNoteMeta{
		"abc": {
			UID: "abc", Title: "包内标题", Folder: "工作/周报",
			Tags: []string{"导出"}, IsPinned: true, IsFavorite: true,
			CreatedAt: "2026-10-01T00:00:00Z", UpdatedAt: "2026-10-02T00:00:00Z",
		},
	}

	// 标题优先级：metadata.title（自导出包的标题字段，权威）> H1 > 文件名。
	// 自导出包里 notes.title 与正文 H1 可以不同（手动改名、frontmatter 标题），
	// 往返必须还原 notes.title，故 metadata.title 赢过正文里的 H1。
	zr := zipReader(t, buildZip(t, map[string]string{
		"notes/abc.md": "# 正文标题\n\n内容\n",
	}))
	pn, err := buildPendingFromZip(zr, "notes/abc.md", meta, false)
	if err != nil {
		t.Fatalf("buildPendingFromZip: %v", err)
	}
	if pn.title != "包内标题" {
		t.Errorf("metadata.title 应优先于 H1：title = %q", pn.title)
	}
	if pn.srcUID != "abc" {
		t.Errorf("srcUID = %q（应复用包内 uid）", pn.srcUID)
	}
	if pn.folder != "工作/周报" || !pn.isPinned || !pn.isFav {
		t.Errorf("metadata 结构没还原：folder=%q pinned=%v fav=%v", pn.folder, pn.isPinned, pn.isFav)
	}
	if pn.created != "2026-10-01T00:00:00Z" {
		t.Errorf("created = %q", pn.created)
	}

	// 无 H1 无 frontmatter 时用 metadata.title。
	zr2 := zipReader(t, buildZip(t, map[string]string{"notes/abc.md": "只有正文\n"}))
	pn2, err := buildPendingFromZip(zr2, "notes/abc.md", meta, false)
	if err != nil {
		t.Fatalf("buildPendingFromZip2: %v", err)
	}
	if pn2.title != "包内标题" {
		t.Errorf("无 H1 应回退 metadata.title：%q", pn2.title)
	}

	// .markdown 扩展名的包内文件：标题不能带扩展名（否则 [[标题]] 解析键错位）。
	zr3 := zipReader(t, buildZip(t, map[string]string{"notes/日记.markdown": "正文无标题\n"}))
	pn3, err := buildPendingFromZip(zr3, "notes/日记.markdown", nil, false)
	if err != nil {
		t.Fatalf("buildPendingFromZip3: %v", err)
	}
	if pn3.title != "日记" {
		t.Errorf(".markdown 标题带扩展名：%q", pn3.title)
	}
}

// ── Wiki 转换（cleanup=on）──────────────────────────────────────────

func TestImportConvertWiki(t *testing.T) {
	// 【第六十九轮】`[[标题]]` 是本系统主语（原生 wiki 链接），导入**不再转换**；
	// 只有 `![[嵌入]]` 走导入期转换（文件嵌入 → `![]()`，笔记/块引用 → 降级为 `[[标题]]`）。
	cases := []struct{ in, want string }{
		{"看 [[笔记A]] 这里", "看 [[笔记A]] 这里"},
		{"[[笔记A|显示文本]]", "[[笔记A|显示文本]]"},
		{"[[不存在]]", "[[不存在]]"},                  // 原生保留，悬空与否交给渲染期回填
		{"![[img.png]]", "![img.png](img.png)"}, // 文件嵌入 → 相对路径
		{"![[笔记A]]", "[[笔记A]]"},                 // 笔记嵌入 → 降级成原生 wiki 链接
		{"![[笔记A#^块id]]", "[[笔记A]]"},            // 块引用 → 笔记级 wiki 链接
	}
	for _, c := range cases {
		got, _ := convertWiki(c.in, true)
		if got != c.want {
			t.Errorf("convertWiki(%q) = %q, want %q", c.in, got, c.want)
		}
	}

	// cleanup=false：一个字都不动。
	if got, used := convertWiki("![[img.png]]", false); got != "![[img.png]]" || used != 0 {
		t.Errorf("cleanup=false 应原样返回：%q used=%d", got, used)
	}
	// 代码块里的 ![[ 不转换（stripCode 先剔除）。
	if got, _ := convertWiki("```\n![[img.png]]\n```", true); !strings.Contains(got, "![[img.png]]") {
		t.Errorf("代码块里的嵌入不该被转换：%q", got)
	}
	// 普通 [[标题]] 即使 cleanup=true 也一字不动。
	if got, used := convertWiki("[[笔记A]]", true); got != "[[笔记A]]" || used != 0 {
		t.Errorf("普通 wiki 链接不应转换：%q used=%d", got, used)
	}
}

func TestCountWikiSyntax(t *testing.T) {
	// 只计 ![[嵌入]]，不计 [[标题]]。
	if got := countWikiSyntax("[[笔记A]] 与 ![[img.png]] 与 [[笔记B|别名]]"); got != 1 {
		t.Errorf("countWikiSyntax = %d, want 1", got)
	}
	// 代码块里的 ![[ 不计。
	if got := countWikiSyntax("```\n![[img.png]]\n```"); got != 0 {
		t.Errorf("代码块里的嵌入不应计数：%d", got)
	}
}

// ── 行内 #tag 识别（默认不识别，识别也不动正文）─────────────────────

func TestImportCollectInlineTags(t *testing.T) {
	// 行首合法标签
	tags := collectInlineTags("#读书 笔记内容")
	if len(tags) != 1 || tags[0] != "读书" {
		t.Errorf("行首标签 = %v", tags)
	}

	// 中文编号引用 `#1：…` 不是标签
	if got := collectInlineTags("这是 #1：原实现 的问题"); len(got) != 0 {
		t.Errorf("编号引用被误判成标签：%v", got)
	}

	// 锚点链接 `[章节](#章节)` 不是标签
	if got := collectInlineTags("[章节](#章节)"); len(got) != 0 {
		t.Errorf("锚点被误判成标签：%v", got)
	}

	// 纯数字不是标签
	if got := collectInlineTags("#2024"); len(got) != 0 {
		t.Errorf("纯数字被误判成标签：%v", got)
	}

	// 代码块里的 # 不扫描
	if got := collectInlineTags("```\n#code\n```"); len(got) != 0 {
		t.Errorf("代码块里的 # 被扫描：%v", got)
	}
}

// ── 来源链接归一化（Joplin / Notion）────────────────────────────────

func TestImportNormalizeAssetPath(t *testing.T) {
	cases := []struct{ in, source, want string }{
		{":/abc123.png", "joplin", "resources/abc123.png"},
		{"Untitled%20Page/img.png", "notion", "Untitled Page/img.png"},
		{"./a/b.png", "plain", "a/b.png"},
		{"a.png?v=2", "plain", "a.png"},
		{"a.png#frag", "plain", "a.png"},
	}
	for _, c := range cases {
		if got := normalizeAssetPath(c.in, c.source); got != c.want {
			t.Errorf("normalizeAssetPath(%q,%q) = %q, want %q", c.in, c.source, got, c.want)
		}
	}
}

// ── 编码归一（第七十轮：GBK/UTF-16 的 .md 不能乱码入库）────────────────

func TestImportDecodeText(t *testing.T) {
	// 合法 UTF-8：一字节不动（含中文）。
	if got := decodeText([]byte("中文 UTF-8 正文")); got != "中文 UTF-8 正文" {
		t.Errorf("UTF-8 原样失败：%q", got)
	}
	// GBK 编码的「中文」（D6 D0 CE C4）→ UTF-8。
	gbk := []byte{0xD6, 0xD0, 0xCE, 0xC4}
	if got := decodeText(gbk); got != "中文" {
		t.Errorf("GBK 归一失败：%q（% x）", got, got)
	}
	// UTF-16 LE 带 BOM：FF FE + 'H' 00 'i' 00。
	u16 := []byte{0xFF, 0xFE, 'H', 0x00, 'i', 0x00}
	if got := decodeText(u16); got != "Hi" {
		t.Errorf("UTF-16LE 归一失败：%q", got)
	}
	// UTF-8 BOM 前缀仍是合法 UTF-8 ⇒ 原样返回（剥 BOM 是 stripBOM 的事）。
	withBOM := append([]byte{0xEF, 0xBB, 0xBF}, []byte("标题")...)
	if got := decodeText(withBOM); got != "\ufeff标题" {
		t.Errorf("UTF-8 BOM 应原样交给 stripBOM：%q", got)
	}
}

// ── 资源三级回落（第七十轮：Obsidian 的 ![[img.png]] 全库按名解析）──────

func TestImportOpenByBase(t *testing.T) {
	// ZIP：attachments/ 下唯一 img.png ⇒ 按基名命中。
	zdata := buildZip(t, map[string]string{
		"笔记.md":               "x",
		"attachments/img.png": "PNG",
	})
	src := &importSource{zr: zipReader(t, zdata)}
	rc, _, err := src.openByBase("img.png")
	if err != nil {
		t.Fatalf("唯一基名应命中：%v", err)
	}
	buf := make([]byte, 3)
	_, _ = rc.Read(buf)
	_ = rc.Close()
	if string(buf) != "PNG" {
		t.Errorf("打开内容错：%q", buf)
	}

	// 歧义：两个目录同名 ⇒ 不猜，报"无法确定"。
	zdata2 := buildZip(t, map[string]string{
		"a/img.png": "1",
		"b/img.png": "2",
	})
	src2 := &importSource{zr: zipReader(t, zdata2)}
	if _, _, err := src2.openByBase("img.png"); err == nil ||
		!strings.Contains(err.Error(), "无法确定") {
		t.Errorf("同名多义应拒绝并说明：%v", err)
	}

	// 缺失：报"未找到该资源"（含两种可能的措辞）。
	src3 := &importSource{zr: zipReader(t, zdata)}
	if _, _, err := src3.openByBase("nope.png"); err == nil ||
		!strings.Contains(err.Error(), "未找到该资源") {
		t.Errorf("缺失应报未找到：%v", err)
	}
}

// ── URL 扫描与分类 ───────────────────────────────────────────────────

func TestImportScanMarkdownURLs(t *testing.T) {
	urls := scanMarkdownURLs("![x](a.png) 和 [链接](https://e.com/a.pdf)")
	if len(urls) != 2 {
		t.Fatalf("URL 数 = %d", len(urls))
	}
	if !urls[0].embedded || urls[1].embedded {
		t.Errorf("嵌入判定错：%v %v", urls[0].embedded, urls[1].embedded)
	}
	if urls[0].url != "a.png" || urls[1].url != "https://e.com/a.pdf" {
		t.Errorf("URL 提取错：%q %q", urls[0].url, urls[1].url)
	}

	// 代码块里的链接不扫描
	if got := scanMarkdownURLs("```\n![x](a.png)\n```"); len(got) != 0 {
		t.Errorf("代码块里的链接被扫描：%v", got)
	}

	// 尖括号形态 <url>
	angles := scanMarkdownURLs("[x](<a b.png>)")
	if len(angles) != 1 || angles[0].url != "a b.png" {
		t.Errorf("尖括号 URL 提取错：%v", angles)
	}
}

func TestImportClassifyURL(t *testing.T) {
	cases := map[string]resKind{
		"data:image/png;base64,xx":   resData,
		"https://x/a.png":            resHTTP,
		"/api/attachments/x/content": resInternal,
		"a.png":                      resRelative,
		"C:/x.png":                   resAbsolute,
		"/abs/x.png":                 resAbsolute,
		"#anchor":                    resOther,
		"mailto:a@b.c":               resOther,
	}
	for in, want := range cases {
		if got := classifyURL(in); got != want {
			t.Errorf("classifyURL(%q) = %v, want %v", in, got, want)
		}
	}
}

// ── loadImportSource：ZIP+散装同传、坏 metadata、读失败 ──────────────

func TestImportLoadSourceZipPlusLoose(t *testing.T) {
	dir := t.TempDir()

	zipPath := filepath.Join(dir, "pkg.zip")
	if err := os.WriteFile(zipPath, buildZip(t, map[string]string{
		"metadata.json": "{ this is not json",
		"notes/a.md":    "# A\n\n正文A\n",
	}), 0o644); err != nil {
		t.Fatalf("写 zip: %v", err)
	}
	loosePath := filepath.Join(dir, "b.md")
	if err := os.WriteFile(loosePath, []byte("# B\n\n正文B\n"), 0o644); err != nil {
		t.Fatalf("写散装: %v", err)
	}

	src, err := loadImportSource(ImportParams{
		Files: []ImportFileRef{
			{Name: "pkg.zip", Path: zipPath},
			{Name: "b.md", Path: loosePath},
		},
	})
	if err != nil {
		t.Fatalf("loadImportSource: %v", err)
	}
	defer src.Close()

	// ZIP 里的 a + 散装的 b 都要登记（原实现 return src 早退，散装全丢）。
	if len(src.notes) != 2 {
		t.Fatalf("笔记数 = %d，期望 2（ZIP + 散装同传）", len(src.notes))
	}
	if src.metaBroken != true {
		t.Errorf("坏 metadata.json 没置 metaBroken")
	}
}

func TestImportLoadSourceUnreadable(t *testing.T) {
	dir := t.TempDir()
	// 散装 .md 的磁盘路径不存在：读失败必须记入 unreadable（不许静默少一篇）。
	src, err := loadImportSource(ImportParams{
		Files: []ImportFileRef{
			{Name: "ghost.md", Path: filepath.Join(dir, "不存在.md")},
			{Name: "ok.md", Path: writeTestFile(t, dir, "ok.md", "# OK\n\n正文\n")},
		},
	})
	if err != nil {
		t.Fatalf("loadImportSource: %v", err)
	}
	defer src.Close()
	if len(src.notes) != 1 {
		t.Fatalf("可读笔记数 = %d，期望 1", len(src.notes))
	}
	if len(src.unreadable) != 1 || src.unreadable[0] != "ghost.md" {
		t.Errorf("unreadable = %v，期望 [ghost.md]", src.unreadable)
	}
}

func TestImportLoadSourceRejectsNonMarkdown(t *testing.T) {
	dir := t.TempDir()
	_, err := loadImportSource(ImportParams{
		Files: []ImportFileRef{
			{Name: "note.txt", Path: writeTestFile(t, dir, "note.txt", "纯文本")},
		},
	})
	if err == nil {
		t.Fatal("只有非 Markdown 文件时应当报「没有可导入的 .md」")
	}
}

func writeTestFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatalf("写 %s: %v", name, err)
	}
	return p
}
