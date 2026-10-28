// Command m35 是第 4 批（M3.5 属性与信息面板 + M3.6 搜索面板）的验证程序。
//
// 用法：go run ./scripts/verify/m35
//
// 按项目纪律"只做黑盒验收、禁止新增白盒测试代码"，断言分两类：
//
//	· **真实 HTTP**：打 routes.New 装配出来的 gin 引擎（与生产同一条装配路径）；
//	· **独立读取源码**：前端没有可被 Go import 的形态，只能读源文件判定约定。
//
// 源码级判定每条都在注释里写明**它防的是什么**——读源码做断言最容易退化成
// "字符串在不在"，那样改坏实现也能通过。故凡"存在性 / 不存在性"判据一律跑在
// **剥离注释后**的文本上。
//
// **无法自动化、已标注为手工项**（见 docs/M3.5_验证步骤.md）：面板的挤压 / 覆盖
// 视觉表现、思维导图的实际渲染效果、emoji 选择器的可用性、焦点归还的体感。
package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing/fstest"
	"time"

	"notes/internal/config"
	"notes/internal/db"
	"notes/internal/routes"
	"notes/internal/services"
)

var (
	total  int
	failed int
)

// partL：【第七轮代码审查补录】5.6 大纲的第三项要求。
//
// 5.6 的大纲面板是三件事：① 从渲染结果提取 h1–h6；② 点击条目平滑滚动；
// ③ **监听编辑器滚动，当前滚动位置对应的大纲条目高亮（100 ms 节流）**。
// 前两件已落地，第三件完全没有 —— 编辑器没有把"现在看到第几行"告诉面板。
func partL(root string) {
	ev := stripComments(readFile(filepath.Join(root, "web/src/views/NoteEditorView.vue")))
	ip := stripComments(readFile(filepath.Join(root, "web/src/components/InfoPanel.vue")))

	// 【第十一轮 · 判据换锚】回调函数由 `onEditorScroll` 改名为 `onOutlineScroll`
	// —— 它现在同时服务编辑态与预览态（预览态监听 `.np-body`），"Editor" 这个名字
	// 会误导后来者以为它只管编辑态。判定的是"监听滚动"这件事本身，故只换函数名。
	check(strings.Contains(ev, "onOutlineScroll") && strings.Contains(ev, "addEventListener('scroll'"),
		"J29 编辑器监听滚动以驱动大纲高亮（5.6）",
		"不监听则大纲永远不知道当前在哪一章")
	// J30：滚动回调 **rAF 合并 + scrollTop 早退闸**（4.14.1，方案书 1066 行明文）。
	//
	// 【M3 第 4 批 · 性能】5.6 原文写的是"100 ms 节流"，4.14.1（条目 21 / 25）
	// 将其精确化：`requestAnimationFrame` 合并，**不用 setTimeout 节流** ——
	// 后者与帧不对齐，一帧内可能算多次、也可能跨帧漂移。另配两道闸：
	// ① `scrollTop` 没变就早退（惯性滚动下大多数帧行号没变）；
	// ② 面板不可见时监听**根本不挂**（outlineVisible → attach/detach）。
	// 旧判据钉 `ACTIVE_LINE_THROTTLE_MS = 100`，随 4.14.1 作废。
	check(strings.Contains(ev, "requestAnimationFrame") && strings.Contains(ev, "cancelAnimationFrame") &&
		strings.Contains(ev, "lastOutlineScrollTop") &&
		strings.Contains(ev, "attachOutlineTracking") && strings.Contains(ev, "detachOutlineTracking") &&
		strings.Contains(ev, "outlineVisible") && !strings.Contains(ev, "ACTIVE_LINE_THROTTLE_MS"),
		"J30 滚动回调 rAF 合并 + scrollTop 早退闸 + 面板不可见不监听（4.14.1）",
		"仍用 setTimeout 节流或监听常驻：与帧不对齐、面板没开也在烧 CPU")
	check(strings.Contains(ev, ":active-line=") && strings.Contains(ev, "activeLine") && strings.Contains(ip, "activeLine"),
		"J31 当前行号传给信息面板，面板据此高亮（5.6）",
		"没有载体则高亮无从实现")
	check(strings.Contains(ip, "activeOutlineIndex") && strings.Contains(ip, "is-active"),
		"J32 大纲当前项有高亮样式（5.6）",
		"")
	check(strings.Contains(ip, "aria-current"),
		"J33 大纲当前项带 aria-current（4.13 可达性）",
		"读屏用户无法得知当前在哪一章")
}

// partM：【第八轮代码审查补录】5.11 导出 PDF 依赖的打印样式表。
//
// 5.11 明写导出 PDF 是 `window.print()` **+ `@media print` 样式表**：隐藏侧边栏 /
// 工具栏 / 编辑器，只保留预览区；`@page` 设页边距；表格与代码块 `break-inside: avoid`。
// 此前 `window.print()` 已在"更多"菜单里，但**全项目没有任何 @media print 规则** ——
// 5.3.5 的 M 验收"打印对话框样式正确（依赖 print.css）"从未成立。
func partM(root string) {
	pc := stripComments(readFile(filepath.Join(root, "web/src/styles/print.css")))
	mt := stripComments(readFile(filepath.Join(root, "web/src/main.ts")))
	ev := stripComments(readFile(filepath.Join(root, "web/src/views/NoteEditorView.vue")))

	check(strings.Contains(mt, "styles/print.css"),
		"M1 print.css 已被引入（5.11：导出 PDF 依赖它）",
		"不引入则打印出来是整个应用界面")
	check(strings.Contains(pc, "@media print") && strings.Contains(pc, "@page"),
		"M2 有 @media print 与 @page 页边距（5.11）",
		"")
	check(strings.Contains(pc, ".shell-side") && strings.Contains(pc, ".toolbar") && strings.Contains(pc, ".cm-host"),
		"M3 打印时隐藏侧边栏 / 工具栏 / 编辑器（5.11：只保留预览区）",
		"")
	check(strings.Contains(pc, "break-inside: avoid"),
		"M4 表格与代码块 break-inside: avoid（5.11 明文）",
		"被拦腰截断分居两页是最难读的排版")
	// 编辑态下预览组件未渲染，直接 print 会得到一页空白。
	check(strings.Contains(ev, "mode.value !== 'preview'") || strings.Contains(ev, `mode.value != "preview"`),
		"M5 导出 PDF 前确保处于预览态（否则打印出空白页）",
		"print.css 只保留预览区，编辑态没有预览 DOM")
	// 判据查 package.json 而不是 print.css 的文本：注释里提到这些库的名字是
	// 正常的（要说明为什么不用），按文本匹配会被自己的注释判失败。
	pkg := stripComments(readFile(filepath.Join(root, "web/package.json")))
	check(!strings.Contains(pkg, "jspdf") && !strings.Contains(pkg, "html2canvas") && !strings.Contains(pkg, "puppeteer"),
		"M6 未引入 jsPDF / html2canvas / Puppeteer（5.11 明确排除）",
		"")

	// ── 5.11：单篇下载 .md 的文件名必须是 <uid>.md ──────────────────────
	//
	// 【第九轮代码审查修正】此前按**标题**拼文件名，与 5.11 / 5.11.1 两处明文
	// 冲突。决策：改代码（理由见 sync/backup.ts 的注释）。
	bk := stripComments(readFile(filepath.Join(root, "web/src/sync/backup.ts")))
	check(strings.Contains(bk, "uid: string") && strings.Contains(bk, "p.uid"),
		"M7 单篇下载 .md 的文件名用 <uid>（5.11 / 5.11.1）",
		"与导出包的 notes/<uid>.md 同名，回导行为才一致")
	check(!strings.Contains(bk, `replace(/[\\/:*?"<>|]/g, '_')`),
		"M8 不再按标题拼文件名（5.11：标题可能为空 / 重复 / 含非法字符）",
		"两条同名笔记下载下来会互相覆盖")
}

func main() {
	if err := run(); err != nil {
		fmt.Println("运行失败:", err)
		os.Exit(1)
	}
	if failed > 0 {
		fmt.Printf("\n共 %d 条判定，%d 条不符合期望\n", total, failed)
		os.Exit(1)
	}
	fmt.Printf("\n共 %d 条判定，0 条失败\n", total)
	fmt.Println("结论：M3.5 / M3.6 通过 —— 属性面板 / 信息面板 / 搜索面板 全部符合方案书")
}

// ── 断言工具 ─────────────────────────────────────────────────────────

func check(ok bool, name, detail string) {
	total++
	if ok {
		fmt.Printf("  %-64s OK\n", name)
		return
	}
	failed++
	fmt.Printf("  %-64s ✗ %s\n", name, detail)
}

func readFile(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(b)
}

// stripComments 去掉 // 与 HTML 注释。
//
// 注释里常完整复述修复方案（"无结果""当前文件夹"等文案都会出现在注释里），
// 未剥离时"存在性"判据会被注释满足 —— 实现改坏照样绿。
//
// **刻意不剥 `/* */`**：m33 曾踩过——`.vue` 模板里的 `accept="image/*"` 含 `/*`，
// 非贪婪的 `(?s)/\*.*?\*/` 会从它一路吃到下一个 `*/`，把中间一大段真实模板
// 吞掉（本批 PropertyPanel 的封面 `<input accept="image/*">` 正是这个触发点）。
// 本批的 `.vue` 全用 `//` 与 `<!-- -->` 注释，没有 `/* */` 块注释，剥 `//` 已足够。
func stripComments(s string) string {
	s = regexp.MustCompile(`(?s)<!--.*?-->`).ReplaceAllString(s, "")
	var b strings.Builder
	for _, ln := range strings.Split(s, "\n") {
		if i := strings.Index(ln, "//"); i >= 0 {
			ln = ln[:i]
		}
		b.WriteString(ln)
		b.WriteString("\n")
	}
	return b.String()
}

func dataOf(body []byte) map[string]interface{} {
	var env struct {
		Data map[string]interface{} `json:"data"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		return nil
	}
	return env.Data
}

func listOf(body []byte) []map[string]interface{} {
	var env struct {
		Data []map[string]interface{} `json:"data"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		return nil
	}
	return env.Data
}

func errCode(body []byte) string {
	var env struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		return ""
	}
	return env.Error.Code
}

func numOf(v interface{}) float64 {
	switch t := v.(type) {
	case float64:
		return t
	case int:
		return float64(t)
	}
	return 0
}

func keysOf(m map[string]interface{}) []string {
	out := []string{}
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func st(r *resp) int {
	if r == nil {
		return -1
	}
	return r.Status
}

// ── 夹具 ─────────────────────────────────────────────────────────────

type fixture struct {
	c    *http.Client
	base string
	tok  string
	db   *sql.DB
}

type resp struct {
	Status int
	Body   []byte
	Header http.Header
	Cookie string
}

func do(c *http.Client, method, u, body, cookie string) (*resp, error) {
	var r io.Reader
	if body != "" {
		r = bytes.NewBufferString(body)
	}
	req, err := http.NewRequest(method, u, r)
	if err != nil {
		return nil, err
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if cookie != "" {
		req.Header.Set("Cookie", "auth_token="+cookie)
	}
	if method != http.MethodGet && method != http.MethodHead {
		req.Header.Set("X-Notes-Client", "1")
	}
	return send(c, req)
}

func send(c *http.Client, req *http.Request) (*resp, error) {
	res, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = res.Body.Close() }()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, err
	}
	out := &resp{Status: res.StatusCode, Body: b, Header: res.Header}
	for _, ck := range res.Cookies() {
		if ck.Name == "auth_token" {
			out.Cookie = ck.Value
			break
		}
	}
	return out, nil
}

func fget(f *fixture, path string) (*resp, error) {
	return do(f.c, http.MethodGet, f.base+path, "", f.tok)
}

func fpost(f *fixture, path, body string) (*resp, error) {
	return do(f.c, http.MethodPost, f.base+path, body, f.tok)
}

func fput(f *fixture, path, body string) (*resp, error) {
	return do(f.c, http.MethodPut, f.base+path, body, f.tok)
}

// uploadFile 走 multipart 打 POST /api/attachments（5.10）。
//
// 属性面板的"本篇附件列表"必须走**服务端过滤**（4.4.2.5 明文禁止前端本地过滤），
// 这条能力只有真实上传两个附件才能验证 —— 用假数据断言等于没测。
func uploadFile(c *http.Client, base, cookie, noteUID, name string) (*resp, error) {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	fw, err := w.CreateFormFile("file", name)
	if err != nil {
		return nil, err
	}
	if _, err := fw.Write([]byte("fake-image-bytes-" + name)); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	u := fmt.Sprintf("%s/api/attachments?noteUid=%s", base, noteUID)
	req, err := http.NewRequest(http.MethodPost, u, &buf)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", w.FormDataContentType())
	req.Header.Set("X-Notes-Client", "1")
	req.Header.Set("Cookie", "auth_token="+cookie)
	return send(c, req)
}

func repoRoot() (string, error) {
	wd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for i := 0; i < 6; i++ {
		if _, err := os.Stat(filepath.Join(wd, "go.mod")); err == nil {
			return wd, nil
		}
		wd = filepath.Dir(wd)
	}
	return "", fmt.Errorf("未找到仓库根目录")
}

// ── 运行 ─────────────────────────────────────────────────────────────

func run() error {
	dir, err := os.MkdirTemp("", "gnote-m35-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }()

	root, err := repoRoot()
	if err != nil {
		return err
	}

	ctx := context.Background()
	store, err := db.OpenWithMigrations(ctx, dir)
	if err != nil {
		return err
	}
	defer func() { _ = store.Close() }()

	now := services.NowISO()
	if err := services.EnsureBuiltinTemplates(ctx, store.DB, now); err != nil {
		return err
	}
	if _, err := services.EnsureInboxFolder(ctx, store.DB, now); err != nil {
		return err
	}
	if err := services.RebuildMentionIndex(ctx, store.DB); err != nil {
		return err
	}

	cfg, err := config.Load("", dir)
	if err != nil {
		return err
	}

	dist := fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("<html></html>")}}
	engine := routes.New(routes.Deps{DB: store.DB, Secret: cfg.JWTSecret, Cfg: cfg, Dist: dist})
	srv := httptest.NewServer(engine)
	defer srv.Close()

	c := &http.Client{Timeout: 120 * time.Second}
	if r, err := do(c, http.MethodPost, srv.URL+"/api/auth/setup", `{"password":"m35-pass"}`, ""); err != nil {
		return err
	} else if r.Status != 201 && r.Status != 409 {
		return fmt.Errorf("setup 失败: status=%d", r.Status)
	}
	lr, err := do(c, http.MethodPost, srv.URL+"/api/auth/login", `{"password":"m35-pass"}`, "")
	if err != nil {
		return err
	}
	if lr.Cookie == "" {
		return fmt.Errorf("登录未拿到 Cookie")
	}
	f := &fixture{c: c, base: srv.URL, tok: lr.Cookie, db: store.DB}

	partA(f)
	partB(f)
	partJ(root)
	fmt.Println("\n=== K. 右键菜单与图片尺寸（4.4.3.1 / 5.14：第 15 章审查补录入 M3.5）===")
	partK(root)
	partL(root)
	partM(root)
	partP(root)
	partR(root)
	return nil
}

// ── A 组：搜索面板消费的后端契约（5.4.3.1 / 6.4，真实 HTTP）─────────────

func partA(f *fixture) {
	fmt.Println("\n=== A. 搜索收窄与摘要契约（5.4.3.1 / 6.4，真实 HTTP）===")

	// 夹具：一个文件夹 + 一个标签 + 三篇笔记（两篇在文件夹内、其中一篇带标签）。
	fr, err := fpost(f, "/api/folders", `{"name":"m35-work"}`)
	if err != nil || fr == nil || fr.Status != 201 {
		check(false, "A1 fixture: create folder", fmt.Sprintf("status=%d", st(fr)))
		return
	}
	folderID := int64(numOf(dataOf(fr.Body)["id"]))

	tr, err := fpost(f, "/api/tags", `{"name":"m35-weekly"}`)
	if err != nil || tr == nil || tr.Status != 201 {
		check(false, "A2 fixture: create tag", fmt.Sprintf("status=%d", st(tr)))
		return
	}
	tagID := int64(numOf(dataOf(tr.Body)["id"]))

	mk := func(title, content string, folder int64) map[string]interface{} {
		body := fmt.Sprintf(`{"title":%q,"content":%q}`, title, content)
		if folder > 0 {
			body = fmt.Sprintf(`{"title":%q,"content":%q,"folderId":%d}`, title, content, folder)
		}
		r, err := fpost(f, "/api/notes", body)
		if err != nil || r == nil || r.Status != 201 {
			check(false, "A3 fixture: create note", fmt.Sprintf("status=%d", st(r)))
			return nil
		}
		return dataOf(r.Body)
	}

	inA := mk("jia-work-note", "search panel narrowing discussion", folderID)
	inB := mk("yi-work-note", "property panel endpoint discussion", folderID)
	outC := mk("bing-life-note", "something else discussion", 0)

	if inA == nil || inB == nil || outC == nil {
		return
	}
	uidA, _ := inA["uid"].(string)

	// 给甲篇打标签。
	if r, err := fput(f, "/api/notes/"+uidA+"/tags",
		fmt.Sprintf(`{"tagIds":[%d]}`, tagID)); err != nil || r == nil || r.Status != 204 {
		check(false, "A4 PUT /api/notes/:uid/tags -> 204", fmt.Sprintf("status=%d", st(r)))
	} else {
		check(true, "A4 PUT /api/notes/:uid/tags -> 204 (5.2, no version)", "")
	}

	// 5.4.3.1：folderId 收窄 —— **total 必须施加同一套过滤**（硬约束第 1 条）。
	sr, err := fget(f, fmt.Sprintf("/api/search?q=discussion&folderId=%d&limit=50", folderID))
	if err != nil || sr == nil {
		check(false, "A5 search with folderId", fmt.Sprintf("err=%v", err))
	} else {
		var out struct {
			Data    []map[string]interface{} `json:"data"`
			Total   int                      `json:"total"`
			HasMore bool                     `json:"hasMore"`
		}
		_ = json.Unmarshal(sr.Body, &out)
		titles := []string{}
		for _, it := range out.Data {
			if t, ok := it["title"].(string); ok {
				titles = append(titles, t)
			}
		}
		leaked := false
		for _, t := range titles {
			if strings.Contains(t, "bing-life-note") {
				leaked = true
			}
		}
		check(!leaked && len(titles) == 2,
			"A5 folderId narrow: notes outside folder excluded (5.4.3.1)",
			fmt.Sprintf("titles=%v status=%d", titles, sr.Status))
		check(out.Total == len(titles),
			"A6 total applies the same filter (5.4.3.1 hard rule 1)",
			fmt.Sprintf("total=%d len=%d", out.Total, len(titles)))
	}

	// tagId 收窄：只剩甲篇。
	tr2, err := fget(f, fmt.Sprintf("/api/search?q=discussion&tagId=%d&limit=50", tagID))
	if err != nil || tr2 == nil {
		check(false, "A7 search with tagId", fmt.Sprintf("err=%v", err))
	} else {
		var out struct {
			Data  []map[string]interface{} `json:"data"`
			Total int                      `json:"total"`
		}
		_ = json.Unmarshal(tr2.Body, &out)
		check(len(out.Data) == 1 && out.Total == 1,
			"A7 tagId narrow: only the tagged note (5.4.3.1)",
			fmt.Sprintf("n=%d total=%d status=%d", len(out.Data), out.Total, tr2.Status))
	}

	// 6.4：folderId 与 tagId **不可同时传** → 400。
	br, err := fget(f, fmt.Sprintf("/api/search?q=discussion&folderId=%d&tagId=%d", folderID, tagID))
	if err != nil || br == nil {
		check(false, "A8 folderId+tagId -> 400", fmt.Sprintf("err=%v", err))
	} else {
		check(br.Status == 400 && errCode(br.Body) == "INVALID_ARGUMENT",
			"A8 folderId and tagId cannot both be sent -> 400 (6.4)",
			fmt.Sprintf("status=%d code=%s", br.Status, errCode(br.Body)))
	}

	// 3.3：offset 上限 1000。
	or, err := fget(f, "/api/search?q=discussion&offset=1001")
	if err != nil || or == nil {
		check(false, "A9 offset>1000 -> 400", fmt.Sprintf("err=%v", err))
	} else {
		check(or.Status == 400 && errCode(or.Body) == "INVALID_ARGUMENT",
			"A9 offset above 1000 -> 400 (3.3)",
			fmt.Sprintf("status=%d code=%s", or.Status, errCode(or.Body)))
	}

	// 5.4.3.1 P0：**excerpt 不得含任何 HTML 标记**，且 matches 落在 excerpt 内。
	gr, err := fget(f, "/api/search?q=discussion&limit=50")
	if err != nil || gr == nil {
		check(false, "A10 global search", fmt.Sprintf("err=%v", err))
	} else {
		var out struct {
			Data []struct {
				Excerpt string `json:"excerpt"`
				Matches []struct {
					Start int `json:"start"`
					End   int `json:"end"`
				} `json:"matches"`
			} `json:"data"`
		}
		_ = json.Unmarshal(gr.Body, &out)
		dirty := ""
		badRange := ""
		for _, it := range out.Data {
			if strings.Contains(it.Excerpt, "<mark>") || strings.Contains(it.Excerpt, "</mark>") ||
				strings.Contains(it.Excerpt, "<") {
				dirty = it.Excerpt
			}
			runes := []rune(it.Excerpt)
			for _, m := range it.Matches {
				if m.Start < 0 || m.End > len(runes) || m.End <= m.Start {
					badRange = fmt.Sprintf("[%d,%d] len=%d", m.Start, m.End, len(runes))
				}
			}
		}
		check(len(out.Data) == 3 && dirty == "",
			"A10 excerpt is plain text, no <mark> or any tag (5.4.3.1 P0)",
			fmt.Sprintf("n=%d dirty=%q", len(out.Data), dirty))
		check(badRange == "",
			"A11 matches are codepoint ranges inside excerpt (5.4.3.1)", badRange)
	}
}

// ── B 组：属性面板 / 信息面板消费的后端契约（4.4.2.5 / 5.6，真实 HTTP）────

func partB(f *fixture) {
	fmt.Println("\n=== B. Property / info panel backend contract (4.4.2.5 / 5.6 / 5.10) ===")

	nr, err := fpost(f, "/api/notes", `{"title":"m35-target","content":"line one\nline two"}`)
	if err != nil || nr == nil || nr.Status != 201 {
		check(false, "B1 fixture: create target note", fmt.Sprintf("status=%d", st(nr)))
		return
	}
	nd := dataOf(nr.Body)
	uid, _ := nd["uid"].(string)
	// 注意：此处**不要**缓存 version —— 乐观锁的 version 必须在 PUT 之前**重新读**，
	// 中间任何一次写（如 B11 的 PUT）都会把它推高，用旧值必然 409。见下方 B8 的 `ver =`。

	// 5.5.3：内部链接是标准 Markdown 形态 `[文字](/note/<uid>)`，不是 `[[标题]]`。
	sr2, err := fpost(f, "/api/notes", fmt.Sprintf(
		`{"title":"m35-source","content":"prev\nlink to [m35-target](/note/%s) here\nnext"}`, uid))
	if err != nil || sr2 == nil || sr2.Status != 201 {
		check(false, "B2 fixture: create source note", fmt.Sprintf("status=%d", st(sr2)))
		return
	}
	srcUID, _ := dataOf(sr2.Body)["uid"].(string)

	// 5.6 反链：含来源与命中行号。
	br, err := fget(f, "/api/notes/"+uid+"/backlinks")
	if err != nil || br == nil {
		check(false, "B3 GET backlinks", fmt.Sprintf("err=%v", err))
	} else {
		var env struct {
			Data []struct {
				UID      string `json:"uid"`
				Contexts []struct {
					Line    int    `json:"line"`
					Snippet string `json:"snippet"`
				} `json:"contexts"`
			} `json:"data"`
		}
		_ = json.Unmarshal(br.Body, &env)
		ok := len(env.Data) == 1 && env.Data[0].UID == srcUID &&
			len(env.Data[0].Contexts) == 1 && env.Data[0].Contexts[0].Line == 2
		check(ok,
			"B3 backlinks carry source uid + hit line (5.5.1 / 5.6)",
			fmt.Sprintf("data=%v status=%d", env.Data, br.Status))
	}

	// 5.6 出链。
	or, err := fget(f, "/api/notes/"+srcUID+"/outgoing-links")
	if err != nil || or == nil {
		check(false, "B4 GET outgoing-links", fmt.Sprintf("err=%v", err))
	} else {
		var env struct {
			Data []struct {
				UID        string `json:"uid"`
				IsDangling bool   `json:"isDangling"`
			} `json:"data"`
		}
		_ = json.Unmarshal(or.Body, &env)
		ok := len(env.Data) == 1 && env.Data[0].UID == uid && !env.Data[0].IsDangling
		check(ok,
			"B4 outgoing link points to target and is not dangling (5.6)",
			fmt.Sprintf("links=%v status=%d", env.Data, or.Status))
	}

	// 1179：目标被软删除后，反链面板整体为空。
	if r, err := fput(f, "/api/notes/"+uid+"/trash", ""); err != nil || r == nil || r.Status != 204 {
		check(false, "B5 fixture: soft delete target", fmt.Sprintf("status=%d", st(r)))
	} else {
		br2, err := fget(f, "/api/notes/"+uid+"/backlinks")
		if err != nil || br2 == nil {
			check(false, "B6 trashed note backlinks empty", fmt.Sprintf("err=%v", err))
		} else {
			refs := listOf(br2.Body)
			check(len(refs) == 0,
				"B6 target in trash -> backlinks empty (spec 1179)",
				fmt.Sprintf("n=%d status=%d", len(refs), br2.Status))
		}
		if r2, err := fput(f, "/api/notes/"+uid+"/restore", ""); err != nil || r2 == nil || r2.Status != 204 {
			check(false, "B7 fixture: restore target", fmt.Sprintf("status=%d", st(r2)))
		} else {
			check(true, "B7 restore makes it editable again (4.10)", "")
		}
	}

	// 4.4.2.5：metadata 走 PUT /api/notes/:uid + 乐观锁。
	// version 在此**现读**（不能复用建笔记时的值）：B7 的 restore 已经把它推高了。
	ver := int(numOf(dataOf(mustGet(f, "/api/notes/"+uid))["version"]))
	meta := `{"icon":"note-emoji","cover":"/api/attachments/x/content","aliases":["weekly"],"status":"doing"}`
	mr, err := fput(f, "/api/notes/"+uid, fmt.Sprintf(
		`{"title":"m35-target","content":"line one\nline two","metadata":%s,"version":%d}`, meta, ver))
	if err != nil || mr == nil {
		check(false, "B8 PUT with metadata", fmt.Sprintf("err=%v", err))
	} else {
		check(mr.Status == 200, "B8 metadata goes through PUT /api/notes/:uid (4.4.2.5)",
			fmt.Sprintf("status=%d", mr.Status))
		raw, _ := json.Marshal(dataOf(mustGet(f, "/api/notes/"+uid))["metadata"])
		var g struct {
			Icon    string   `json:"icon"`
			Aliases []string `json:"aliases"`
			Status  string   `json:"status"`
		}
		_ = json.Unmarshal(raw, &g)
		check(g.Icon == "note-emoji" && g.Status == "doing" && len(g.Aliases) == 1 && g.Aliases[0] == "weekly",
			"B9 icon / aliases / custom props persisted",
			fmt.Sprintf("meta=%s", string(raw)))

		ar, err := fget(f, "/api/search?q=weekly&limit=50")
		if err != nil || ar == nil {
			check(false, "B10 alias searchable", fmt.Sprintf("err=%v", err))
		} else {
			var out struct {
				Data []struct {
					UID string `json:"uid"`
				} `json:"data"`
			}
			_ = json.Unmarshal(ar.Body, &out)
			hit := false
			for _, it := range out.Data {
				if it.UID == uid {
					hit = true
				}
			}
			check(hit, "B10 aliases take part in full-text search (5.4 aliases column)",
				fmt.Sprintf("n=%d", len(out.Data)))
		}
	}

	// 关键回归：**不带 metadata 的 PUT 不得把已有 metadata 清空**。
	//
	// 前端每次自动保存都会带 metadata；若某条路径漏了它，后端会把它写成 `{}`
	// —— 用户改个正文，封面与别名全没了，且不报任何错。
	curVer := int(numOf(dataOf(mustGet(f, "/api/notes/"+uid))["version"]))
	pr, err := fput(f, "/api/notes/"+uid, fmt.Sprintf(
		`{"title":"m35-target-2","content":"line one\nline two","version":%d}`, curVer))
	if err != nil || pr == nil || pr.Status != 200 {
		check(false, "B11 PUT without metadata -> 200", fmt.Sprintf("status=%d", st(pr)))
	} else {
		raw, _ := json.Marshal(dataOf(mustGet(f, "/api/notes/"+uid))["metadata"])
		check(strings.Contains(string(raw), "weekly") && strings.Contains(string(raw), "note-emoji"),
			"B11 PUT without metadata keeps existing metadata (no silent wipe)",
			fmt.Sprintf("meta=%s", string(raw)))
	}

	// PUT /api/notes/:uid/move（不带 version）。
	if fr, err := fpost(f, "/api/folders", `{"name":"m35-dest"}`); err == nil && fr != nil && fr.Status == 201 {
		fid := int64(numOf(dataOf(fr.Body)["id"]))
		mvr, err := fput(f, "/api/notes/"+uid+"/move", fmt.Sprintf(`{"folderId":%d}`, fid))
		if err != nil || mvr == nil {
			check(false, "B12 PUT /api/notes/:uid/move", fmt.Sprintf("err=%v", err))
		} else {
			check(mvr.Status == 200, "B12 folder via PUT /api/notes/:uid/move (4.4.2.5, no version)",
				fmt.Sprintf("status=%d", mvr.Status))
			got := int64(numOf(dataOf(mvr.Body)["folderId"]))
			check(got == fid, "B12 move response carries updated folderId",
				fmt.Sprintf("want=%d got=%d", fid, got))
		}
	}

	// 4.4.2.5：本篇附件列表**服务端过滤**（禁止前端本地过滤）。
	other, err := fpost(f, "/api/notes", `{"title":"m35-other","content":""}`)
	if err != nil || other == nil || other.Status != 201 {
		check(false, "B13 fixture: create another note", fmt.Sprintf("status=%d", st(other)))
		return
	}
	otherUID, _ := dataOf(other.Body)["uid"].(string)

	u1, err := uploadFile(f.c, f.base, f.tok, uid, "a.png")
	if err != nil || u1 == nil {
		check(false, "B14 fixture: upload attachment", fmt.Sprintf("err=%v status=%d", err, st(u1)))
	} else {
		check(u1.Status == 201, "B14 upload attachment -> 201 (5.10)", fmt.Sprintf("status=%d", u1.Status))
	}
	if u2, err := uploadFile(f.c, f.base, f.tok, otherUID, "b.png"); err == nil && u2 != nil && u2.Status != 201 {
		check(false, "B15 fixture: upload to other note", fmt.Sprintf("status=%d", u2.Status))
	}

	ar, err := fget(f, fmt.Sprintf("/api/attachments?noteUid=%s&limit=50", uid))
	if err != nil || ar == nil {
		check(false, "B16 GET /api/attachments?noteUid=", fmt.Sprintf("err=%v", err))
	} else {
		items := listOf(ar.Body)
		onlyMine := true
		for _, it := range items {
			nu, ok := it["noteUid"].(string)
			if !ok || nu != uid {
				onlyMine = false
			}
		}
		check(len(items) == 1 && onlyMine,
			"B16 attachments filtered by noteUid **server-side** (4.4.2.5)",
			fmt.Sprintf("n=%d onlyMine=%v", len(items), onlyMine))
		hasField := len(items) > 0 && func() bool {
			_, ok := items[0]["noteUid"]
			return ok
		}()
		check(hasField, "B17 attachment items carry noteUid field (4.4.2.5 / 5.10)",
			fmt.Sprintf("keys=%v", func() []string {
				if len(items) == 0 {
					return nil
				}
				return keysOf(items[0])
			}()))
	}
}

func mustGet(f *fixture, path string) []byte {
	r, err := fget(f, path)
	if err != nil || r == nil {
		return nil
	}
	return r.Body
}

// templateOf 返回 .vue 的 <template>…</template> 段（不含标签本身）。
func templateOf(s string) string {
	i := strings.Index(s, "<template>")
	if i < 0 {
		return ""
	}
	j := strings.Index(s[i:], "</template>")
	if j < 0 {
		return s[i:]
	}
	return s[i : i+j]
}

// cssBlock 返回某选择器对应规则块的文本（取第一个匹配，够用）。
func cssBlock(src, selector string) string {
	k := strings.Index(src, selector+" {")
	if k < 0 {
		return ""
	}
	rest := src[k+len(selector)+2:]
	if e := strings.Index(rest, "}"); e >= 0 {
		return rest[:e]
	}
	return rest
}

// mediaBlock 返回某个 @media 规则块的文本（取第一个匹配，按花括号深度配对）。
//
// 为什么不能只 strings.Contains 查询串：J14 最初只断言"文件里存在
// `@media (min-width: 1440px)`"，结果把媒体查询块里的 `position: static`
// 删掉照样全绿 —— 判据必须钉在**块内容**上，不是文件里有没有这串字。
func mediaBlock(src, query string) string {
	k := strings.Index(src, query)
	if k < 0 {
		return ""
	}
	rest := src[k:]
	if i := strings.Index(rest, "{"); i >= 0 {
		rest = rest[i+1:]
		depth := 1
		for j := 0; j < len(rest); j++ {
			switch rest[j] {
			case '{':
				depth++
			case '}':
				depth--
				if depth == 0 {
					return rest[:j]
				}
			}
		}
	}
	return rest
}

// ── J 组：前端源码约定（黑盒不可达，剥离注释后判定）───────────────────

func partJ(root string) {
	fmt.Println("\n=== J. Frontend source contracts (5.4.3.1 / 4.4.2.5 / 4.4.3.2 / 4.10) ===")

	ev := readFile(filepath.Join(root, "web/src/views/NoteEditorView.vue"))
	pp := readFile(filepath.Join(root, "web/src/components/PropertyPanel.vue"))
	ip := readFile(filepath.Join(root, "web/src/components/InfoPanel.vue"))
	sp := readFile(filepath.Join(root, "web/src/components/SearchPanel.vue"))
	lv := readFile(filepath.Join(root, "web/src/views/NoteListView.vue"))
	ap := readFile(filepath.Join(root, "web/src/App.vue"))
	ps := readFile(filepath.Join(root, "web/src/state/panel.ts"))
	ol := readFile(filepath.Join(root, "web/src/editor/outline.ts"))
	hl := readFile(filepath.Join(root, "web/src/search/highlight.ts"))
	pg := readFile(filepath.Join(root, "web/src/search/paging.ts"))
	sv := readFile(filepath.Join(root, "web/src/sync/save.ts"))
	ob := readFile(filepath.Join(root, "web/src/sync/outbox.ts"))

	spCode := stripComments(sp)
	ppCode := stripComments(pp)
	ipCode := stripComments(ip)
	evCode := stripComments(ev)
	apCode := stripComments(ap)
	lvCode := stripComments(lv)
	svCode := stripComments(sv)
	obCode := stripComments(ob)
	pgCode := stripComments(pg)

	// ── 5.4.3.1 P0：前端不得对搜索结果使用 v-html ──
	//
	// `v-html` 是**模板指令**，只可能出现在 <template> 里。脚本注释里复述"不得用
	// v-html"是**正确的实现说明**，不该被判红 —— 故这条只查模板区（并剥掉模板里
	// 的 HTML 注释）。
	spTpl := stripComments(templateOf(sp))
	check(!strings.Contains(spTpl, "v-html"),
		"J1 SearchPanel template never uses v-html (5.4.3.1 P0 XSS)",
		"v-html found in SearchPanel template")
	check(strings.Contains(spCode, "splitHighlight") && strings.Contains(spCode, "sp-hl"),
		"J2 excerpt highlight via splitHighlight + <span class=hl> (pure text)",
		"missing splitHighlight or .sp-hl")

	// ── 4.10：筛选 chip 复用同一套，且互斥 ──
	//
	// 【M3 第 4 批】原判据要求搜索面板与中间栏列表**都用** FilterChip（4.10
	// "组件与中间栏的筛选器复用同一套"）。第 4 批条目 1 / 方案书 v69 4.4.1 把
	// 中间栏顶部的四枚筛选 chip **整排删除**（与左栏"快速访问"逐项重复，同一组
	// 导航出现两次会被判成"筛选失效"），列表不再有 chip —— "复用"失去第二方，
	// 该判据随条目 1 作废。
	// 现行口径：搜索面板的两枚**收窄** chip（当前文件夹 / 当前标签，4.10 明文）
	// 仍走 FilterChip，且必须 **import** —— 模板用了却没 import 会被 Vue 生产
	// 构建静默降级为原生自定义元素，功能全失且无任何报错（m31 F35 同款坑）。
	// 反向钉一条：列表不得再把 FilterChip 用回来（条目 1 的回归守卫）。
	check(strings.Contains(spCode, "import FilterChip from './FilterChip.vue'") &&
		strings.Count(spCode, "<FilterChip") >= 2 &&
		!strings.Contains(lvCode, "FilterChip"),
		"J3 搜索面板两枚收窄 chip 走 FilterChip 且已 import；列表不再有 chip（4.10 / 条目 1）",
		"FilterChip 未 import 会被静默降级为原生自定义元素；或收窄 chip 不足两枚；或列表又把 chip 用回来了")
	check(strings.Contains(spCode, "tagOn.value = false") && strings.Contains(spCode, "folderOn.value = false"),
		"J4 narrowing chips are mutually exclusive (6.4: folderId/tagId cannot both be set)",
		"mutual-exclusion toggle missing")
	// 提示必须**挂在 hasMore 上**，不是无条件渲染：3 条结果也弹"结果过多"
	// 是误导。文案逐字对齐 4.10。
	// 判据钉在横幅元素本身（`v-if` 与 `class="sp-warn"` 同一标签）：列表尾部的
	// 结束语模板也含同一串 `v-if="hasMore"`，只查裸字符串会被"碰巧满足"
	// （变异删掉横幅的 v-if 时判据仍绿）。
	check(strings.Contains(spCode, `<p v-if="hasMore" class="sp-warn"`) &&
		strings.Contains(spCode, "仅显示前 1000 条"),
		"J5 total-cap banner shows when hasMore (3.3)",
		"banner text missing or not bound to hasMore")

	// ── 4.10：Ctrl+K 全局入口 ──
	check(strings.Contains(apCode, "onShortcut") && strings.Contains(apCode, "preventDefault") &&
		strings.Contains(apCode, "SearchPanel"),
		"J6 Ctrl+K opens search panel globally, preventDefault (4.10 / 5.13.1)",
		"Ctrl+K handler or SearchPanel mount missing in App.vue")

	// ── 4.4.2.5：属性面板六组字段 + 端点归属 ──
	missingFields := ""
	for _, kw := range []string{"标签", "笔记本", "图标", "封面", "别名", "自定义属性"} {
		if !strings.Contains(ppCode, kw) {
			missingFields += " " + kw
		}
	}
	check(missingFields == "", "J7 property panel has all six field groups (4.4.2.5)",
		"missing:"+missingFields)
	check(strings.Contains(ppCode, "/tags") && strings.Contains(ppCode, "/move") &&
		!strings.Contains(ppCode, "/api/notes/${props.uid}`, {"),
		"J8 tags via /tags, folder via /move; panel never PUTs note itself (4.4.2.5)",
		"endpoint routing wrong")
	check(strings.Contains(ppCode, "emit('metadata'"),
		"J9 metadata changes are emitted upward (single optimistic-lock path)",
		"panel PUTs metadata itself or no emit")
	check(strings.Contains(ppCode, "noteUid=") && strings.Contains(ppCode, "limit="),
		"J10 attachment list filtered server-side via noteUid query (4.4.2.5)",
		"noteUid/limit query missing")

	// ── 4.4.3.2 / 4.4.2.5：两面板互斥 + 同一套折叠 / 布局规则 ──
	//
	// 互斥必须是**结构性**的：面板容器里只有一个 `v-if="… === 'property'"`
	// 与一个 `v-else`（信息面板），不存在两个独立的开关变量。若出现 infoOpen /
	// propertyOpen 这类双布尔量，就退回了"记得关另一个"的约定。
	//
	// 【M3 第 4 批】判定式从 `panel === 'property'` 改为 `activePanel === 'property'`：
	// 第 4 批把"悬停预览（peekPanel）"与"点击固定（panel）"分成两个状态，
	// 实际显示的面板 = `activePanel = panel ?? peekPanel`（见 togglePanelOf 附近）。
	// 互斥性不变：`panel` 仍是单值（J11b 钉 togglePanel 的单值切换），
	// peekPanel 同理单值 —— 两个单值合成一个显示值，结构性互斥没有被削弱。
	check(strings.Contains(evCode, "togglePanelOf") &&
		strings.Contains(evCode, `v-if="activePanel === 'property'"`) &&
		strings.Contains(evCode, "v-else") &&
		!strings.Contains(evCode, "infoOpen") && !strings.Contains(evCode, "propertyOpen"),
		"J11 two panels mutually exclusive via single state var (4.4.3.2)",
		"mutual exclusion not structural")
	check(strings.Contains(stripComments(ps), "current === kind ? null : kind"),
		"J11b togglePanel makes exclusion structural (single value cannot hold two)",
		"togglePanel not a single-value toggle")
	// ── 4.4.2.5：面板宽度 320px；**挤压式已作废**（第九轮）───────────────
	//
	// 原判据还钉了 `PANEL_SQUEEZE_MIN_PX = 1440`（宽屏挤压分界）。第九轮实测后
	// 挤压式整体删除：开合面板会让正文列宽度真的变化（1600 下 1576 → 1228，
	// 一次完整重排），且折叠左/中栏后 `.panel-zone` 的 `right: 0` 落在"宽盒子"
	// 右缘，面板被推到屏幕外（用户报的"折叠后信息面板再也不出现"）。
	// 现口径：**任何宽度下都是覆盖 + 平移**，故分界常量必须**不再导出** ——
	// 留一个没人读的 1440 只会让后来者以为挤压式还在（判据第二半钉这个回归）。
	// 钉 `export const` 而不是裸名字：panel.ts 的**退役说明**里必须能写出这个
	// 名字（否则注释都不能提它，等于把结论从源码里抹掉）。
	check(strings.Contains(ps, "PANEL_WIDTH_PX = 320") &&
		!strings.Contains(ps, "export const PANEL_SQUEEZE_MIN_PX"),
		"J12 panel width 320px as spec constant; squeeze threshold retired (state/panel.ts)",
		"320px constant missing, or squeeze threshold still exported (overlay-only since round 9)")
	evStyle := stripComments(readFile(filepath.Join(root, "web/src/views/NoteEditorView.vue")))
	// J13：面板默认**覆盖式**（或窄屏底部抽屉），正文宽度不受影响（4.4.2.5 / 4.14.1）。
	//
	// 【M3 第 4 批 · 移动优先】形态随断点分层，旧判据（`.panel` 基础块 =
	// position:absolute + width:320px）是桌面优先口径，随改造作废：
	//   · 基础态（≤840）：**底部抽屉** —— `.panel` = position:fixed + bottom:0
	//     （移动端行业标准形态，4.4.2.5 原文"移动端为底部抽屉"）；
	//   · ≥841px：右侧停靠区内的覆盖层 —— `.panel-zone` 基础态 position:absolute、
	//     宽 28px（只占停靠条），面板 relative + translateX(100%) 滑出区外，
	//     展开时 zone 宽 348px（= 28 停靠条 + 320 面板）。
	// 两条都满足"不碰正文宽度"；320px 现由 zone-open 的 348px 在 841 断点给出。
	// 【第四十四轮 · 判据去字面值】原判据钉 `width: 348px`（= 28px 停靠条 + 320px
	// 面板）。M3 第 4 批把停靠条统一到触摸目标 `--tap-min`（48px）后，这里改写成
	// `calc(320px + var(--tap-min))`（= 368），判据仍在找"348px"这个字符串 ——
	// 长期假红，而它守的实质（面板覆盖、不挤正文）一点没变。
	//
	// 改为钉**构成**：展开宽必须等于"面板 320 + 停靠条（触摸目标）"，与 AppShell 的
	// `--panel-reserve` 同源。两处若各写一个数，窄宽下正文左移量就和面板左缘对不上。
	zoneBlk := cssBlock(evStyle, ".panel-zone")
	panelBlk := cssBlock(evStyle, ".panel")
	check(strings.Contains(zoneBlk, "position: absolute") &&
		strings.Contains(panelBlk, "position: fixed") && strings.Contains(panelBlk, "bottom: 0") &&
		strings.Contains(evStyle, ".panel-zone.zone-open {") &&
		strings.Contains(evStyle, "width: calc(320px + var(--tap-min))"),
		"J13 面板默认覆盖式 / 底部抽屉，正文宽度不受影响（4.4.2.5 / 条目 34/35）",
		"覆盖式或底部抽屉未落地：面板会盖住正文或挤窄正文")
	// J14：桌面档（≥1081px）**固定画布 + 纯平移**（4.14.4 / 条目 59 / 72）。
	//
	// 【第九轮】原判据钉的是"≥1440px 挤压式"（把 `.panel-zone` 拽进流内、正文
	// 随之收窄）。该形态有两个硬伤，已整体删除：
	//   ① 开合面板让正文列宽度真的变化（1600 下 1576 → 1228）—— 一次完整重排，
	//      长文下可感知地卡一下；
	//   ② 折叠左/中栏后 `.panel-zone` 的 `right: 0` 落在"宽盒子"右缘，面板被推到
	//      屏幕外 —— 用户报的"折叠两栏后信息面板再也不出现"。
	//
	// 新口径（钉**块内容**，不是文件里有没有那串查询串）：
	//   · 三栏宽度首屏按视口一次定死，折叠只改 `--rail-shift`（transform）；
	//   · 正文列恒宽 `--note-base`，折叠只做居中补偿平移 → 零布局；
	//   · 面板停靠区反向平移，贴住**可见区**右缘 → 永不掉出屏幕；
	//   · 全仓不得复活 ≥1440 的挤压块（回归守卫）。
	shCode := stripComments(readFile(filepath.Join(root, "web/src/components/AppShell.vue")))
	desk := mediaBlock(shCode, "@media (min-width: 1081px)")
	// 【第十三轮】同 m31 W1：不钉 `--rail-shift-max` 写在哪（它已移到基础态
	// `.shell` 上），改钉"桌面档三栏绝对定位定宽 + 第三栏平移"这件事本身。
	check(strings.Contains(desk, ".shell-side") && strings.Contains(desk, "position: absolute") &&
		strings.Contains(desk, ".shell-mid") && strings.Contains(desk, "width: 320px") &&
		strings.Contains(desk, "transform: translateX(var(--rail-shift, 0px))") &&
		strings.Contains(desk, "width: 100%") &&
		strings.Contains(desk,
			"width: min(var(--content-max-width), calc(100% - var(--rail-shift, 0px))"),
		"J14 桌面档固定画布：第三栏盒子定死、正文列 = min(舒适宽度, 可见宽) 且居左（4.14.4）",
		"1081 块里缺盒子定宽 / 平移 / 正文列宽度 —— 折叠会退回 flex 重排")
	check(strings.Contains(desk, ".panel-zone") &&
		strings.Contains(desk, "transform: translateX(calc(-1 * var(--rail-shift, 0px)))"),
		"J14b 面板停靠区反向平移贴可见区右缘（折叠后不推出屏幕）",
		"缺 .panel-zone 反向平移：折叠两栏后面板 left 落在盒子右缘之外（屏幕外）")
	check(!strings.Contains(evStyle, "@media (min-width: 1440px)") &&
		!strings.Contains(shCode, "@media (min-width: 1440px)"),
		"J14c 挤压式不再复活：不得出现 ≥1440px 的面板入流块（4.4.2.5 现口径为恒覆盖）",
		"≥1440px 挤压块又回来了 —— 正文列会随面板开合重排")

	// ── 4.4.3.2：信息面板四标签 + 导图阈值按字节 + 大纲跳过围栏 ──
	missingTabs := ""
	for _, kw := range []string{"大纲", "出链", "反向链接", "思维导图"} {
		if !strings.Contains(ipCode, kw) {
			missingTabs += " " + kw
		}
	}
	check(missingTabs == "", "J15 info panel has four tabs (4.4.3.2)",
		"missing:"+missingTabs)
	check(strings.Contains(ipCode, "TextEncoder") && strings.Contains(ipCode, "confirm") &&
		strings.Contains(ipCode, "50 * 1024"),
		"J16 mindmap >50KB confirm is byte-based (5.6 / 9.5)",
		"byte check or confirm missing")
	check(strings.Contains(stripComments(ol), "FENCE_RE") && strings.Contains(stripComments(ol), "continue"),
		"J17 outline skips fenced code blocks (4.4.3.2)",
		"fence skip missing in outline.ts")

	// ── 5.4：跳转后关键词高亮复用 @codemirror/search ──
	check(strings.Contains(evCode, "setSearchQuery") && strings.Contains(evCode, "findNext") &&
		strings.Contains(evCode, "cmSearch()"),
		"J18 jump-to-note highlight reuses @codemirror/search (setSearchQuery+findNext, 5.4)",
		"search extension or setSearchQuery missing")
	check(strings.Contains(stripComments(hl), "Array.from") && strings.Contains(stripComments(hl), "codepoint") ||
		strings.Contains(stripComments(hl), "Array.from(excerpt)"),
		"J19 highlight splits by codepoint (not UTF-16 code unit, 5.4.3.1)",
		"codepoint splitting missing")

	// ── 4.4.2.5：metadata 随正文同一把乐观锁提交 ──
	check(strings.Contains(svCode, "metadata: it.metadata") && strings.Contains(obCode, "metadata?: Record<string, unknown>"),
		"J20 metadata rides the same PUT as content (single optimistic lock, 4.4.2.5)",
		"metadata missing from save/outbox path")
	check(!regexp.MustCompile(`\.chip\s*[,{]`).MatchString(lvCode),
		"J21 list no longer owns a private .chip style (single source in FilterChip, 4.10)",
		".chip style still duplicated in NoteListView")

	// ── 第 4 批复审新增：本批修过的缺陷逐个钉住**实现手段** ──
	//
	// 共同点：旧实现都能跑通 happy path，问题只在特定输入下显形（空结果翻页 /
	// 点反链不刷新 / 改属性丢键 / 本地态被自己 emit 重置）。钉现象等于没钉，
	// 故每条都钉在"换了写法就会红"的结构上。
	check(strings.Contains(evCode, "() => uid.value") && strings.Contains(evCode, "() => route.query.line") &&
		strings.Contains(evCode, "await load()"),
		"J22 note-to-note jump reloads the editor (router reuses the instance)",
		"no uid/line watch: /note/A -> /note/B keeps rendering A")
	check(strings.Contains(evCode, "applyLineJump") && strings.Contains(evCode, "route.query.line") &&
		strings.Contains(ipCode, "emit('open-note', b.uid, c.line)"),
		"J23 5.6 jump protocol: backlink context opens the source note at ?line=",
		"line jump or backlink line passing missing")
	check(strings.Contains(spCode, "hasMorePages") && strings.Contains(pgCode, "if (s.hasMore)") &&
		strings.Contains(pgCode, "s.offset + SEARCH_PAGE_SIZE < s.total") &&
		strings.Contains(pgCode, "SEARCH_MAX_OFFSET"),
		"J24 load-more is decided by total, not the offset cap alone (6.4)",
		"paging logic missing or still offset-only")
	check(strings.Contains(spCode, "无结果") && strings.Contains(spCode, "新建") &&
		strings.Contains(spCode, "createWithTitle") && strings.Contains(spCode, "api.post<{ uid: string }>('/api/notes'"),
		"J25 empty state: no-result + reason + create-with-title entry (4.10)",
		"empty state incomplete")
	check(strings.Contains(spCode, "body.style.overflow") && strings.Contains(spCode, "Escape") &&
		strings.Contains(spCode, "prevFocus") && strings.Contains(spCode, "@click.self"),
		"J26 modal contract: lock scroll / Esc / mask click / focus restore (4.12)",
		"modal behaviour incomplete")
	check(strings.Contains(spCode, "offset.value = 0") && strings.Contains(spCode, "resetAndSearch"),
		"J27 switching a narrowing chip resets offset and re-fetches (4.10)",
		"offset not reset on chip switch")
	check(strings.Contains(ppCode, "lastEmittedMeta"),
		"J28 property panel skips re-deriving local state from its own emit",
		"reference guard missing: empty rows vanish and list re-sorts on blur")
	check(!strings.Contains(ipCode, "width: 320px") && !strings.Contains(ppCode, "width: 320px") &&
		!strings.Contains(ipCode, "position: absolute") && !strings.Contains(ppCode, "position: absolute"),
		"J14b neither panel writes its own layout: one shared .panel rule (4.4.3.2)",
		"a panel duplicated its own overlay/squeeze rules")
	// 【M3.5 复验补录】6.4 的搜索响应是专用契约 { data, total, hasMore }（无 cursor、
	// 不经 WriteData 包装，searchHandler 直接 c.JSON(200, res)）。api.get 默认只解包
	// json.data——调用处少传 full: true 时，前端拿到的"响应体"其实是 items 数组，
	// r.total 恒 undefined，表现为**搜任何词都显示无结果**。CDP 实测抓到此 P0。
	check(strings.Contains(spCode, "/api/search?${params.toString()}") && strings.Contains(spCode, "{ full: true }"),
		"J34 search request must pass full:true — flat {data,total,hasMore} contract (6.4)",
		"without full:true api.get unwraps json.data, total is lost, every query shows no result")
}

// partK 桌面端右键菜单（4.4.3.1）与预览区图片尺寸（5.14）。
//
// 【第 15 章审查补录】4.4.3.1 明文"桌面端**必须有**等价入口，否则复制、合并、
// 移动、彻底删除、版本历史这些只有菜单里才有的操作在桌面端无路可走"，但它
// **此前未被 15.4 任何子阶段认领** —— 与之同属 4.4.3 的信息面板归了 M3.5，
// 右键菜单却整节落空。现随同批补入。
//
// 5.14 同理：尺寸是**前端渲染类**（`metadata.imageSizes[attachmentUid]` → 追加
// `img-*` class），管线早就会追加 class，但样式表没有对应规则、也没有写入入口，
// 于是"改尺寸"在界面上毫无变化。
func partK(root string) {
	ev := stripComments(readFile(filepath.Join(root, "web/src/views/NoteEditorView.vue")))
	lv := stripComments(readFile(filepath.Join(root, "web/src/views/NoteListView.vue")))
	ctx := stripComments(readFile(filepath.Join(root, "web/src/components/ContextMenu.vue")))
	pk := stripComments(readFile(filepath.Join(root, "web/src/components/PickerDialog.vue")))
	md := stripComments(readFile(filepath.Join(root, "web/src/styles/markdown.css")))

	// ── 4.4.3.1：菜单九项，与方案书表格逐条对齐 ──
	for _, k := range []string{"打开", "复制副本", "合并至", "移动到", "置顶", "收藏", "归档", "移入回收站", "版本历史"} {
		if !strings.Contains(ev, k) && !strings.Contains(lv, k) {
			check(false, "K1 笔记列表项右键菜单九项齐全（4.4.3.1）", "缺少 "+k)
			return
		}
	}
	check(true, "K1 笔记列表项右键菜单九项齐全（4.4.3.1）", "")

	// ── 菜单不得含业务分支：内容由宿主给，组件只回抛 key ──
	check(strings.Contains(lv, "ContextMenu") && strings.Contains(lv, "menuItems") &&
		strings.Contains(lv, "onMenuSelect"),
		"K2 菜单内容由列表页提供、组件只回抛 key（4.4.3.1 复用同一组件）",
		"菜单写死在某个组件里：文件夹树/标签/图片三处挂载点无法复用")

	// ── "合并至…"与"移动到…"必须能选目标，不能点了没反应 ──
	check(strings.Contains(lv, "PickerDialog") && strings.Contains(lv, "pickerKind"),
		"K3 需要选目标的动作走模态选择（4.4.3.1）",
		"右键子菜单有'移动鼠标跨过兄弟项即关闭'的老问题，且无法承载长列表")
	check(strings.Contains(lv, "/api/notes/merge") && strings.Contains(lv, "sourceVersion") &&
		strings.Contains(lv, "targetVersion"),
		"K4 合并两端都带 version（5.2：任一侧落后即 409）",
		"不带 version 的合并会静默覆盖")
	check(strings.Contains(lv, "/api/notes/${uid}/move") && strings.Contains(lv, "folderId"),
		"K5 移动走 PUT /notes/:uid/move（4.4.2.5：不带 version）",
		"移动塞进正文 PUT 会与乐观锁冲突")

	// ── 置顶/收藏是取反语义，body 为空 ──
	check(strings.Contains(lv, "/pin") && strings.Contains(lv, "/favorite") && strings.Contains(lv, "{}"),
		"K6 置顶/收藏不带 version、空 body 即取反（5.2）",
		"带 version 会制造无意义的 409")

	// ── 4.4.3.1：编辑器选区复用 5.13 的快捷操作菜单，不另写一套 ──
	check(strings.Contains(ev, "contextmenu:") && strings.Contains(ev, "selForced"),
		"K7 编辑器选区右键复用选区浮层（4.4.3.1）",
		"另写一套菜单会让两处按钮行为分叉")

	// ── 5.14：预览区图片右键 → 三档尺寸 ──
	check(strings.Contains(ev, "onPreviewContextMenu") && strings.Contains(ev, "IMG_SIZE_ITEMS"),
		"K8 预览区图片右键给出三档尺寸（4.4.3.1 末行 + 5.14）",
		"入口缺失：imageSizes 永远写不进去")
	check(strings.Contains(ev, "imageSizes") && strings.Contains(ev, "metadataObj.value"),
		"K9 尺寸写入 metadata 的唯一本地真源（4.4.2.5：随正文同一把锁）",
		"另发 PUT 会与自动保存争用 version，必然 409")
	check(strings.Contains(md, "img-small") && strings.Contains(md, "img-medium") &&
		strings.Contains(md, "img-full"),
		"K10 三档 class 有对应 CSS 规则（5.14：尺寸由 CSS 决定）",
		"class 无人消费：改了尺寸界面毫无变化")

	// ── 组件自律：贴边翻转 + Esc 关闭 ──
	check(strings.Contains(ctx, "window.innerWidth") && strings.Contains(ctx, "offsetWidth"),
		"K11 菜单贴边翻转，不被视口裁掉（4.4.3.1）",
		"贴边弹出看不全，等于没有")
	check(strings.Contains(ctx, "Escape") && strings.Contains(ctx, "mousedown"),
		"K12 Esc 与点击外部都能关闭（4.12 模态框规范）",
		"关不掉会挡住后续操作")
	check(strings.Contains(pk, "pick-btn") || strings.Contains(pk, "取消"),
		"K13 目标选择必须有取消出口（4.12：合并不可逆）",
		"没有出口的对话框等于把用户锁死在一次误操作里")

	// ── 4.4.3.1 另两行：文件夹树节点 / 标签的右键菜单 ──
	//
	// 这两行的菜单表与"笔记列表项"在同一张表里，此前同样无人认领；它们的
	// 挂载点（左栏文件夹树与标签）随 4.4.1 补入 M3.1，菜单本身随本批补入。
	side := stripComments(readFile(filepath.Join(root, "web/src/components/SidebarNav.vue")))
	for _, k := range []string{"新建子文件夹", "重命名", "移动到", "上移", "下移", "删除"} {
		if !strings.Contains(side, k) {
			check(false, "K14 文件夹树节点右键菜单六项齐全（4.4.3.1）", "缺少 "+k)
			return
		}
	}
	check(true, "K14 文件夹树节点右键菜单六项齐全（4.4.3.1）", "")
	check(strings.Contains(side, "改色"),
		"K15 标签右键菜单：重命名 / 改色 / 删除（4.4.3.1）",
		"改色缺失")
	// 删除必须说明影响面（4.12），且系统文件夹拒绝删改（5.15.1）。
	//
	// 【第十轮修正】原判据钉的是 `window.confirm` 这一**实现手段**，改用 4.12 的
	// 全局确认对话框后它自然失败 —— 但语义（"删除前确认且说明去向"）仍成立。
	// 判据必须钉**语义**而非实现细节，否则每次重构确认框都要改判据，
	// 而真正的回归（确认被整个删掉）反而没人盯。
	check(strings.Contains(side, "移入回收站") && strings.Contains(side, "confirmPayload"),
		"K16 删除前确认框说明影响面（4.12 / 4.11：其中笔记移入回收站）",
		"无确认或文案未说明去向：静默删除属于数据事故")
	check(strings.Contains(side, "isSystem") && strings.Contains(side, "系统文件夹不可"),
		"K17 系统文件夹拒绝重命名 / 移动 / 删除（5.15.1）",
		"未拦系统文件夹")
	// 移动到…不能成环（5.15.1 递归 CTE 检测）。
	check(strings.Contains(side, "descendantsOf") && strings.Contains(side, "自身子树"),
		"K18 移动到…排除自身子树（5.15.1：不能移动到自身子树）",
		"不排除会把整个子树挂到自己下面")
	check(strings.Contains(side, "beforeId") && strings.Contains(side, "afterId"),
		"K19 上移 / 下移走 reorder 的 beforeId / afterId（5.15.1）",
		"重排语义不符")

	// ── 【第二轮审查补录】5.14 预览区图片放大（lightbox）──
	//
	// 5.14 的验收 M 是"预览区点击图片能放大看原图"，4.12 也把它列进全局模态框
	// 清单。第一轮只做了右键改尺寸，lightbox 漏了 —— 而"点击图片放大"是图片
	// 最直觉的交互，缺它用户会以为看不了全貌。
	// 【第三轮修正】lightbox 的真源是 `markdown/lightbox.ts`（5.3.1 就已交付），
	// 第二轮误判为缺失并另加了一个 Vue 组件，结果是**一次点击弹两个遮罩**。
	// 现改为钉住真源，并反向钉住"不得再挂第二份"。
	lb := stripComments(readFile(filepath.Join(root, "web/src/markdown/lightbox.ts")))
	pv := stripComments(readFile(filepath.Join(root, "web/src/components/NotePreview.vue")))
	check(strings.Contains(pv, "attachLightbox") && strings.Contains(lb, "export function attachLightbox"),
		"K20 lightbox 由 markdown/lightbox.ts 提供并挂到预览容器（5.3.1 / 5.14）",
		"未挂 attachLightbox：点图片没反应")
	check(strings.Contains(lb, "addEventListener('click'") && strings.Contains(lb, "IMG"),
		"K21 用事件委托命中图片（v-html 内容不受 Vue 管理，逐图绑定会失效）",
		"")
	check(strings.Contains(lb, "Escape") && strings.Contains(lb, "trigger.focus"),
		"K22 Esc 关闭 + 焦点归还触发元素（4.12 模态框规范）",
		"缺焦点归还：键盘用户被扔回文档开头")
	check(strings.Contains(lb, "e.target === overlay"),
		"K23 点遮罩关闭、点图片本身不关闭（5.14）",
		"点图片也关会让放大毫无意义")
	check(!strings.Contains(pv, "open-image"),
		"K23b 预览容器**不得**再挂第二份 click 处理（防一次点击弹两个遮罩）",
		"重复挂载：第二轮曾误加过一层，点一次弹两层")

	// ── 【第二轮审查补录】4.4.3.1 编辑器选区的「复制 / 剪贴」──
	//
	// 真源是选区浮层 `FloatingToolbar.vue`（5.13 快捷操作菜单），不是编辑器视图：
	// 取选区文本要 `state.sliceDoc`，只有浮层持有 view 引用。
	ft := stripComments(readFile(filepath.Join(root, "web/src/components/FloatingToolbar.vue")))
	check(strings.Contains(ft, "copySelection") && strings.Contains(ft, "cutSelection"),
		"K24 编辑器选区菜单含复制 / 剪贴（4.4.3.1）",
		"右键菜单里没有复制，是桌面端最容易被立刻发现的缺失")
	// 【第五十轮】复制从「直接调 `navigator.clipboard`」改成「走共享的 `copyText`」。
	//
	// 原口径钉 `clipboard.writeText` 是**错的**：`navigator.clipboard` 在非安全上下文
	// （`http://192.168.x.x` 这类局域网明文地址）下**整个对象不存在**，把它写成唯一
	// 路径，手机上一点复制就抛 TypeError（真机白屏报的是同源的
	// `crypto.randomUUID is not a function`）。现在浮动层与代码块按钮共用
	// `web/src/ui/clipboard.ts` 的降级链：clipboard → `execCommand('copy')`。
	//
	// 判据因此改成钉「**走共享降级链** + 取的是选区文本」，而不是钉某个具体 API ——
	// 钉 API 名字反而会把正确的降级写法判成违规。
	cbt := stripComments(readFile(filepath.Join(root, "web/src/ui/clipboard.ts")))
	check(strings.Contains(ft, "copyText") && strings.Contains(ft, "sliceDoc") &&
		strings.Contains(ft, "../ui/clipboard") &&
		strings.Contains(cbt, "navigator.clipboard") && strings.Contains(cbt, `execCommand('copy')`),
		"K25 复制走共享降级链（clipboard → execCommand）、取的是选区文本（4.4.3.1）",
		"取全文会误伤正文；只走 navigator.clipboard 在局域网 HTTP（非安全上下文）下直接失效")

	// ── 【第二轮审查补录】4.4.3.1 桌面端多选 ──
	nc := stripComments(readFile(filepath.Join(root, "web/src/components/NoteCard.vue")))
	check(strings.Contains(nc, "ctrlKey") && strings.Contains(nc, "metaKey") &&
		strings.Contains(nc, "shiftKey"),
		"K26 桌面端 Ctrl/Cmd + 点击、Shift + 点击（4.4.3.1）",
		"只支持'先点选择按钮'：桌面端键鼠多选无路可走")
	check(strings.Contains(lv, "onMultiSelect") && strings.Contains(lv, "anchorUid"),
		"K27 Shift 区间选择：锚点与渲染顺序都在列表页（4.4.3.1）",
		"无锚点则区间选择无从计算")
	check(strings.Contains(lv, "MAX_SELECT"),
		"K28 多选受 200 上限约束且截断要提示（5.2 批量接口）",
		"不设上限会被服务端 400 拒绝")

	// ── 【M3.5 验收实跑补录】两个"源码看着对、运行期静默失效"的坑 ──
	//
	// ① `defineEmits<...>()` 不接收返回值时，脚本里再写 `emit(...)` 是**未声明
	//    标识符**：tsc 不覆盖 .vue、Vite 不做类型检查，构建与 typecheck 全绿，
	//    运行期一点击就 ReferenceError，整条多选路径静默失效（实测：Ctrl+点
	//    两张卡片一张都选不中）。判据钉"声明"本身，不钉调用点。
	check(regexp.MustCompile(`(?m)^\s*const\s+emit\s*=\s*defineEmits`).MatchString(nc),
		"K29 NoteCard 必须接收 defineEmits 的返回值（脚本侧 emit 未声明则多选全挂）",
		"defineEmits 没有赋值给 emit：脚本里 emit(...) 是未声明标识符，构建全绿但运行期 ReferenceError")

	// ② 图片尺寸 class 是阶段二增强追加到 DOM 上的，不watch imageSizes 就永远
	//    不会重跑 —— 右键改尺寸在界面上毫无变化（4.4.3.1 手动判据 1 明文禁止）。
	npv := stripComments(readFile(filepath.Join(root, "web/src/components/NotePreview.vue")))
	npWatch := regexp.MustCompile(`(?s)watch\(\s*\(\)\s*=>\s*props\.imageSizes`).MatchString(npv)
	check(npWatch,
		"K30 预览必须 watch imageSizes：尺寸 class 由增强阶段追加，DOM 不重建则改了看不见（5.14）",
		"只 watch content：改完尺寸界面毫无变化，与'菜单有了但图没变'同一失效形态")

	// 光 watch 还不够：改尺寸**不改变正文**，重渲染产出的 HTML 与旧值逐字节相同，
	// `watch(html)` 不会触发、阶段二不重跑 —— 所以必须是"就地打 class"，
	// 且打之前先清掉旧档（只 add 会残留两个档位，谁生效取决于 CSS 源码顺序）。
	ph2 := stripComments(readFile(filepath.Join(root, "web/src/markdown/phase2.ts")))
	check(strings.Contains(ph2, "export function applyImageSizes") &&
		strings.Contains(npv, "applyImageSizes(el.value") &&
		strings.Contains(ph2, "classList.remove("),
		"K31 改档走就地打 class（不靠重渲染）+ 打前先清旧档（5.14）",
		"只 add 不 remove 会残留两个档位；靠 renderNow 则因 HTML 未变而永不触发")
}

// partP：【第十轮代码审查补录】4.12 确认对话框 + 4.10 只读态的"彻底删除"。
//
// 4.12 把确认对话框列为**全局唯一**的反馈组件（"以下组件是全局唯一的，任何
// 页面不得自造"），C 项又明写"页面不得各写一套"。此前项目没有这个组件，
// 破坏性操作只能用原生 `window.confirm` —— 而 4.12 的三条要求（说明后果、
// 主按钮危险色、默认焦点落在取消）原生 confirm **一条都做不到**。
//
// 同时 4.10 明写回收站只读态"操作区只保留**恢复**与**彻底删除**两个按钮"，
// 此前只有"恢复"一个。
func partP(root string) {
	cd := stripComments(readFile(filepath.Join(root, "web/src/components/ConfirmDialog.vue")))
	ev := stripComments(readFile(filepath.Join(root, "web/src/views/NoteEditorView.vue")))

	check(strings.Contains(cd, "alertdialog") && strings.Contains(cd, "aria-modal"),
		"P1 确认对话框是语义化的 alertdialog（4.12 / 4.13）",
		"")
	check(strings.Contains(cd, "is-danger"),
		"P2 主按钮为危险色（4.12 明文）",
		"原生 confirm 无法表达危险色")
	// 4.12：默认焦点落在"取消"。
	check(strings.Contains(cd, "cancelEl") && strings.Contains(cd, "cancelEl.value?.focus()"),
		"P3 默认焦点落在取消（4.12 明文：破坏性操作）",
		"默认焦点落在危险按钮上，回车即不可撤销")
	check(strings.Contains(cd, "document.body.style.overflow = 'hidden'"),
		"P4 打开时锁滚动（4.12 模态框通用要求）",
		"")
	check(strings.Contains(cd, "prevFocus.focus()") || strings.Contains(cd, "prevFocus?.focus()"),
		"P5 关闭后归还焦点（4.13：模态框焦点不逃逸）",
		"")

	// 4.10：只读态操作区必须有两个按钮（恢复 + 彻底删除）。
	check(strings.Contains(ev, "restoreNote") && strings.Contains(ev, "askPurge"),
		"P6 只读态操作区含恢复**与**彻底删除两个按钮（4.10）",
		"只读态下无法永久删除，只能回列表页找入口")
	check(strings.Contains(ev, "/permanent") && strings.Contains(ev, "此操作不可恢复"),
		"P7 彻底删除走 /permanent 且二次确认写明不可恢复（4.12 / 4.3.2）",
		"")

	// 4.12 C：全局统一，页面不得各写一套。
	for _, f := range []string{
		"web/src/components/SidebarNav.vue",
		"web/src/components/InfoPanel.vue",
		"web/src/views/NoteListView.vue",
		"web/src/views/NoteEditorView.vue",
	} {
		src := stripComments(readFile(filepath.Join(root, f)))
		check(strings.Contains(src, "ConfirmDialog"),
			"P8 确认对话框全局复用："+f+"（4.12 C：页面不得各写一套）",
			"")
	}
	// 原生 confirm 不得再出现在业务调用处（注释里提到它是正常的）。
	sn := stripComments(readFile(filepath.Join(root, "web/src/components/SidebarNav.vue")))
	nl := stripComments(readFile(filepath.Join(root, "web/src/views/NoteListView.vue")))
	ip := stripComments(readFile(filepath.Join(root, "web/src/components/InfoPanel.vue")))
	check(!strings.Contains(sn, "window.confirm") && !strings.Contains(nl, "window.confirm") && !strings.Contains(ip, "window.confirm"),
		"P9 业务调用处不再使用原生 confirm（4.12：全局统一）",
		"原生 confirm 阻塞主线程且文案/焦点/配色不可控")

	// 4.12：模态框"打开时锁滚动"是四条通用要求之一。此前只有搜索面板做了，
	// 冲突弹窗与目标选择框都只有焦点管理、没有锁滚动。
	for _, f := range []string{
		"web/src/components/ConflictDialog.vue",
		"web/src/components/PickerDialog.vue",
		"web/src/components/SearchPanel.vue",
		"web/src/components/ConfirmDialog.vue",
	} {
		src := stripComments(readFile(filepath.Join(root, f)))
		check(strings.Contains(src, "document.body.style.overflow"),
			"P10 模态框打开时锁滚动："+f+"（4.12）",
			"背景仍可滚动会让弹窗与背景错位")
	}
}

// partR：【第十二轮代码审查补录】端点路径 / 设计令牌 / 入口落点。
//
// 前十一轮查的是"某个功能有没有做"，本轮查的是"**它连的对不对**"——
// 功能在、代码在，但接到了错误的地方。这三类都不会让功能"消失"，只会让它
// 悄悄做错事或做不出来，是最难被正向用例发现的一类。
func partR(root string) {
	shell := stripComments(readFile(filepath.Join(root, "web/src/components/AppShell.vue")))
	side := stripComments(readFile(filepath.Join(root, "web/src/components/SidebarNav.vue")))
	tk := stripComments(readFile(filepath.Join(root, "web/src/styles/tokens.css")))

	// ── 6.3 / 4.10：每日笔记端点 —— 它**不在 /api/notes 组下** ──────────
	check(strings.Contains(shell, "'/api/daily-notes/today'"),
		"R1 每日笔记走 /api/daily-notes/today（6.3 / 4.10 明文）",
		"写成 /api/notes/daily-notes/today 会 404：daily 是与 notes 平级的路由组")
	check(!strings.Contains(shell, "/api/notes/daily-notes"),
		"R2 不再有 /api/notes/daily-notes/… 的错写路径",
		"")

	// ── 4.4.1 ④：底部"设置"不得默默执行别的动作 ────────────────────────
	check(strings.Contains(side, "'settings'"),
		"R3 底部设置项发 settings 而不是 all（4.4.1 ④）",
		"此前点设置实际是把列表筛选重置为全部，用户以为进设置页")
	check(strings.Contains(shell, "settings") && strings.Contains(shell, "设置页"),
		"R4 设置页未落地前给出明确去向提示", "")

	// ── 4.6：设计令牌必须**先定义后引用**（不得靠 var() 兜底值蒙混）────────
	check(strings.Contains(tk, "--c-hover:") && strings.Contains(tk, "--c-surface-2:"),
		"R5 --c-hover 与 --c-surface-2 已在令牌里定义（4.6）",
		"未定义时 var() 落到 --c-border：悬停变成一条实打实的中灰，观感像被选中")
	// 三处主题块都要有（浅色 / 深色 / 跟随系统），否则跟随系统下又变成兜底值。
	check(strings.Count(tk, "--c-hover:") >= 3 && strings.Count(tk, "--c-surface-2:") >= 3,
		"R6 两个新令牌在三个主题块里都有值（浅色 / 深色 / 跟随系统）",
		"只补一个主题块会让跟随系统模式回落到兜底值")

	// ── 4.6 字号阶梯：12 / 14 / 16 / 18 / 20 / 24，没有 13px ────────────
	ev := stripComments(readFile(filepath.Join(root, "web/src/views/NoteEditorView.vue")))
	nl := stripComments(readFile(filepath.Join(root, "web/src/views/NoteListView.vue")))
	check(!strings.Contains(ev, "--fs-13") && !strings.Contains(nl, "--fs-13"),
		"R7 不再引用字号阶梯外的 --fs-13（4.6：阶梯为 12/14/16/18/20/24）",
		"")

	// ── 通用守卫：所有 var(--x) 引用的令牌都必须有定义 ──────────────────
	//
	// R5/R6 是逐条钉住已踩的坑，这条做**全量扫描**，与 Q9（类名 → CSS）
	// 同一思路：下次再引用一个不存在的令牌，跑脚本就过不去。
	//
	// 【M3 第 4 批】定义收集范围从"仅 tokens.css"扩到"**各组件自己的
	// <style> 块**"：4.14.4 浮层档引入了组件级自定义属性
	// （`--rail-shift` 由 JS computed 经 `:style` 内联设置、CSS 里另有 0px
	// 基准值；`--note-visible` 在同媒体块内定义并供后代引用）——
	// 这类"定义随组件走"的属性是合法形态，不强行塞进全局 tokens.css。
	// 判据的牙仍在：引用一个**任何地方都没定义**的令牌照样红。
	// 两遍扫描（先收全部定义、再查引用）避免文件顺序造成的前向引用假红。
	scanFiles := []string{
		"web/src/App.vue",
		"web/src/components/AppShell.vue",
		"web/src/components/SidebarNav.vue",
		"web/src/components/ContextMenu.vue",
		"web/src/components/FloatingToolbar.vue",
		"web/src/components/PickerDialog.vue",
		"web/src/components/InfoPanel.vue",
		"web/src/components/PropertyPanel.vue",
		"web/src/components/SearchPanel.vue",
		"web/src/components/NoteCard.vue",
		"web/src/views/NoteEditorView.vue",
		"web/src/views/NoteListView.vue",
	}
	defined := map[string]bool{}
	for _, m := range regexp.MustCompile(`(?m)^\s*(--[\w-]+)\s*:`).FindAllStringSubmatch(tk, -1) {
		defined[m[1]] = true
	}
	for _, f := range scanFiles {
		for _, m := range regexp.MustCompile(`(?s)<style[^>]*>(.*?)</style>`).FindAllStringSubmatch(readFile(filepath.Join(root, f)), -1) {
			for _, d := range regexp.MustCompile(`(?m)^\s*(--[\w-]+)\s*:`).FindAllStringSubmatch(m[1], -1) {
				defined[d[1]] = true
			}
		}
	}
	orphans := []string{}
	for _, f := range scanFiles {
		for _, m := range regexp.MustCompile(`(?s)<style[^>]*>(.*?)</style>`).FindAllStringSubmatch(readFile(filepath.Join(root, f)), -1) {
			for _, v := range regexp.MustCompile(`var\((--[\w-]+)`).FindAllStringSubmatch(m[1], -1) {
				if !defined[v[1]] {
					orphans = append(orphans, f+":"+v[1])
				}
			}
		}
	}
	check(len(orphans) == 0,
		"R8 引用的设计令牌全部已定义（未定义清单："+strings.Join(orphans, ", ")+"）",
		"未定义的 var() 会落到兜底值或直接失效，4.6 要求令牌单一事实来源")
}
