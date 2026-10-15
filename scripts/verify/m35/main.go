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
	ver := int(numOf(nd["version"]))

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
	ver = int(numOf(dataOf(mustGet(f, "/api/notes/"+uid))["version"]))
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
	check(strings.Contains(spCode, "FilterChip") && strings.Contains(lvCode, "FilterChip"),
		"J3 search panel and list share the same FilterChip component (4.10)",
		"FilterChip not used in both")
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
	// 互斥必须是**结构性**的：面板容器里只有一个 `v-if="panel === 'property'"`
	// 与一个 `v-else`（信息面板），不存在两个独立的开关变量。若出现 infoOpen /
	// propertyOpen 这类双布尔量，就退回了"记得关另一个"的约定。
	check(strings.Contains(evCode, "togglePanelOf") &&
		strings.Contains(evCode, `v-if="panel === 'property'"`) &&
		strings.Contains(evCode, "v-else") &&
		!strings.Contains(evCode, "infoOpen") && !strings.Contains(evCode, "propertyOpen"),
		"J11 two panels mutually exclusive via single state var (4.4.3.2)",
		"mutual exclusion not structural")
	check(strings.Contains(stripComments(ps), "current === kind ? null : kind"),
		"J11b togglePanel makes exclusion structural (single value cannot hold two)",
		"togglePanel not a single-value toggle")
	check(strings.Contains(ps, "PANEL_WIDTH_PX = 320") && strings.Contains(ps, "PANEL_SQUEEZE_MIN_PX = 1440"),
		"J12 panel width 320px / squeeze at 1440px as spec constants (state/panel.ts)",
		"constants missing")
	evStyle := stripComments(readFile(filepath.Join(root, "web/src/views/NoteEditorView.vue")))
	panelBlk := cssBlock(evStyle, ".panel")
	check(strings.Contains(panelBlk, "position: absolute") && strings.Contains(panelBlk, "width: 320px"),
		"J13 panel defaults to overlay (position:absolute), body width untouched (4.4.2.5)",
		"overlay rule missing")
	// 钉**媒体查询块的内容**（position: static），不是文件里有没有这串查询串 ——
	// 删掉块里的 position: static 会让面板永远浮在正文上，文件里查询串还在。
	mq := mediaBlock(evStyle, "@media (min-width: 1440px)")
	check(mq != "" && strings.Contains(mq, ".panel") && strings.Contains(mq, "position: static"),
		"J14 same single .panel rule for both panels, squeeze via media query (4.4.3.2)",
		"squeeze media query missing or does not set position: static")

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
}
