// Command m24 是 M2.4（链接与提及）+ M2.5（搜索）的**黑盒**验证程序。
//
// 用法：go run ./scripts/verify/m24
//
// **黑盒的含义**：只通过 HTTP 打真实的 gin 引擎（routes.New 装配出来的那个），
// 用 net/http/httptest 起一个真实监听的服务，发真实请求、校验真实响应。
// 不新增任何 _test.go（项目纪律）。
//
// 唯一的"非 HTTP"操作是夹具准备（与 cmd/server/main.go 相同的启动序列）：
// 建模板、建收件箱、**全量构建提及倒排表**。这不是断言，是让服务处于与生产一致的状态。
//
// 覆盖：
// A 组：搜索端点（5.4.3 / 5.4.3.1 / 6.4）
// B 组：链接解析与表维护（5.5.1 / 5.5.3 / 5.6）
// C 组：未链接提及（5.5.2）
// D 组：关系图谱（5.5.4）
//
// 退出码 0 = 全部通过；非 0 = 有不符合期望的项（会打印 ✗ 行）。
package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing/fstest"
	"time"

	"notes/internal/config"
	"notes/internal/db"
	"notes/internal/routes"
	"notes/internal/services"
)

var failed int

func main() {
	if err := run(); err != nil {
		fmt.Println("运行失败:", err)
		os.Exit(1)
	}
	if failed > 0 {
		fmt.Printf("\n结论：M2.4/M2.5 未通过 —— %d 项不符合期望\n", failed)
		os.Exit(1)
	}
	fmt.Println("\n结论：M2.4/M2.5 通过 —— 搜索契约 / 摘要 XSS 防线 / 链接表 / 提及 / 图谱 全部符合方案书")
}

type fixture struct {
	c    *http.Client
	base string
	tok  string
	db   *sql.DB
}

func run() error {
	dir, err := os.MkdirTemp("", "gnote-m24-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }()

	ctx := context.Background()
	store, err := db.OpenWithMigrations(ctx, dir)
	if err != nil {
		return err
	}
	defer func() { _ = store.Close() }()

	// 与 cmd/server/main.go 相同的启动序列（含倒排表全量构建，5.5.2）
	if err := services.EnsureBuiltinTemplates(ctx, store.DB, services.NowISO()); err != nil {
		return err
	}
	if _, err := services.EnsureInboxFolder(ctx, store.DB, services.NowISO()); err != nil {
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

	c := &http.Client{Timeout: 30 * time.Second}
	base := srv.URL
	if r, err := post(c, base+"/api/auth/setup", `{"password":"m24-pass"}`, ""); err != nil {
		return err
	} else if r.Status != 201 {
		return fmt.Errorf("setup 失败: status=%d", r.Status)
	}
	lr, err := post(c, base+"/api/auth/login", `{"password":"m24-pass"}`, "")
	if err != nil {
		return err
	}
	tok := lr.Cookie
	if tok == "" {
		return fmt.Errorf("登录未拿到 Cookie")
	}
	f := &fixture{c: c, base: base, tok: tok, db: store.DB}

	fmt.Println("=== A. 搜索端点（5.4.3 / 5.4.3.1 / 6.4）===")
	partA(f)
	fmt.Println("\n=== B. 链接解析与表维护（5.5.1 / 5.5.3 / 5.6）===")
	partB(f)
	fmt.Println("\n=== C. 未链接提及（5.5.2）===")
	partC(f)
	fmt.Println("\n=== D. 关系图谱（5.5.4）===")
	partD(f)
	return nil
}

// ── 请求辅助 ──────────────────────────────────────────────────────────

type resp struct {
	Status int
	Body   []byte
	Cookie string
}

func do(c *http.Client, method, url, body, cookie string) (*resp, error) {
	var r io.Reader
	if body != "" {
		r = bytes.NewBufferString(body)
	}
	req, err := http.NewRequest(method, url, r)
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
	res, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = res.Body.Close() }()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, err
	}
	out := &resp{Status: res.StatusCode, Body: b}
	for _, ck := range res.Cookies() {
		if ck.Name == "auth_token" {
			out.Cookie = ck.Value
			break
		}
	}
	return out, nil
}

func post(c *http.Client, url, body, cookie string) (*resp, error) {
	return do(c, http.MethodPost, url, body, cookie)
}

func get(c *http.Client, url, cookie string) (*resp, error) {
	return do(c, http.MethodGet, url, "", cookie)
}

func put(c *http.Client, url, body, cookie string) (*resp, error) {
	return do(c, http.MethodPut, url, body, cookie)
}

func fget(f *fixture, path string) (*resp, error) {
	return get(f.c, f.base+path, f.tok)
}

func fpost(f *fixture, path, body string) (*resp, error) {
	return post(f.c, f.base+path, body, f.tok)
}

func fput(f *fixture, path, body string) (*resp, error) {
	return put(f.c, f.base+path, body, f.tok)
}

func check(ok bool, label, detail string) {
	if ok {
		fmt.Printf("  %-52s OK\n", label)
		return
	}
	failed++
	fmt.Printf("  ✗ %-50s %s\n", label, detail)
}

func codeOf(b []byte) string {
	var v struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal(b, &v)
	return v.Error.Code
}

type noteDTO struct {
	UID     string `json:"uid"`
	Title   string `json:"title"`
	Content string `json:"content"`
	Version int    `json:"version"`
}

func noteOf(b []byte) *noteDTO {
	var v struct {
		Data noteDTO `json:"data"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return nil
	}
	return &v.Data
}

// newNote 创建一篇笔记并返回它。
func newNote(f *fixture, title, content string) *noteDTO {
	r, err := fpost(f, "/api/notes", mustJSON(map[string]string{
		"title": title, "content": content,
	}))
	if err != nil || r.Status != 201 {
		return nil
	}
	return noteOf(r.Body)
}

func mustJSON(m map[string]string) string {
	b, _ := json.Marshal(m)
	return string(b)
}

// saveNote 走乐观锁保存正文。
func saveNote(f *fixture, n *noteDTO, content string) bool {
	r, err := fput(f, "/api/notes/"+n.UID, fmt.Sprintf(
		`{"title":%q,"content":%q,"version":%d}`, n.Title, content, n.Version))
	if err != nil || r.Status != 200 {
		return false
	}
	updated := noteOf(r.Body)
	if updated != nil {
		n.Version = updated.Version
	}
	return true
}

// ── A 组：搜索 ────────────────────────────────────────────────────────

type searchItem struct {
	UID     string `json:"uid"`
	Title   string `json:"title"`
	Excerpt string `json:"excerpt"`
	Matches []struct {
		Start int `json:"start"`
		End   int `json:"end"`
	} `json:"matches"`
	Score      float64 `json:"score"`
	IsArchived bool    `json:"isArchived"`
}

type searchResp struct {
	Data    []searchItem `json:"data"`
	Total   int          `json:"total"`
	HasMore bool         `json:"hasMore"`
}

// searchQ 只带 q（自动转义），searchRaw 用于需要附加 folderId/tagId/offset 的用例。
func searchQ(f *fixture, q string) (*resp, *searchResp) {
	return searchRaw(f, "q="+url.QueryEscape(q))
}

func searchRaw(f *fixture, qs string) (*resp, *searchResp) {
	r, err := fget(f, "/api/search?"+qs)
	if err != nil {
		return nil, nil
	}
	var sr searchResp
	_ = json.Unmarshal(r.Body, &sr)
	return r, &sr
}

func partA(f *fixture) {
	// 造数据
	primary := newNote(f, "笔记软件设计", "这是一篇关于笔记软件的正文，讨论设计与实现。")
	other := newNote(f, "随笔", "今天天气不错。")
	if primary == nil || other == nil {
		check(false, "A0 夹具：造两篇笔记", "创建失败")
		return
	}

	// A1 命中与 BM25 排序
	r, sr := searchQ(f, "笔记软件")
	hit := len(sr.Data) > 0 && sr.Data[0].UID == primary.UID
	check(hit && r.Status == 200, "A1 命中且目标排第一（BM25）",
		fmt.Sprintf("status=%d 首条=%v", r.Status, firstUID(sr)))

	// A2 专用契约：有 total/hasMore，**没有 cursor**（6.4）
	hasTotal := strings.Contains(string(r.Body), `"total"`)
	hasMore := strings.Contains(string(r.Body), `"hasMore"`)
	hasCursor := strings.Contains(string(r.Body), `"cursor"`)
	check(hasTotal && hasMore && !hasCursor,
		"A2 响应含 total/hasMore 且**无 cursor**（6.4 专用契约）",
		fmt.Sprintf("total=%v hasMore=%v cursor=%v", hasTotal, hasMore, hasCursor))

	// A3 摘要 XSS 防线：excerpt 不含任何 HTML 标记，matches 可被 slice 正确切出
	clean := true
	sliced := false
	for _, it := range sr.Data {
		if strings.Contains(it.Excerpt, "<mark>") || strings.Contains(it.Excerpt, "</mark>") {
			clean = false
		}
		runes := []rune(it.Excerpt)
		for _, m := range it.Matches {
			if m.Start < 0 || m.End > len(runes) || m.Start >= m.End {
				clean = false
				continue
			}
			if string(runes[m.Start:m.End]) != "" {
				sliced = true
			}
		}
	}
	check(clean && sliced, "A3 excerpt 无 <mark>、matches 可 slice 出高亮（5.4.3.1）",
		fmt.Sprintf("clean=%v sliced=%v", clean, sliced))

	// A4 不排除归档笔记（与列表 / 任务口径不同，5.4.3）
	arch := newNote(f, "归档的笔记软件", "归档内容。")
	if arch != nil {
		// 开关端点返回 **200 + 更新后的笔记**（架构约 3.1：PUT 修改资源返回新状态，
		// 客户端免于再发一次 GET）。第 2 批 m22 的 B7/E1/E2/E3 已按 200 断言并通过，
		// 此处必须与之一致，不能写成 204。
		if r2, _ := fput(f, "/api/notes/"+arch.UID+"/archive", `{"value":true}`); r2.Status == 200 {
			_, sr2 := searchQ(f, "笔记软件")
			found := false
			for _, it := range sr2.Data {
				if it.UID == arch.UID && it.IsArchived {
					found = true
				}
			}
			check(found, "A4 搜索**不排除**归档笔记且带 isArchived（5.4.3）",
				fmt.Sprintf("命中数=%d", len(sr2.Data)))
		} else {
			check(false, "A4 前置：归档", fmt.Sprintf("archive 未返回 200，status=%d", r2.Status))
		}
	}

	// A5 排除回收站
	gone := newNote(f, "待删除的笔记软件", "删除内容。")
	if gone != nil {
		if r2, _ := fput(f, "/api/notes/"+gone.UID+"/trash", ""); r2.Status == 204 {
			_, sr2 := searchQ(f, "笔记软件")
			still := false
			for _, it := range sr2.Data {
				if it.UID == gone.UID {
					still = true
				}
			}
			check(!still, "A5 回收站笔记不出现在搜索结果", fmt.Sprintf("命中数=%d", len(sr2.Data)))
		} else {
			check(false, "A5 前置：移入回收站", "trash 未返回 204")
		}
	}

	// A6 folderId 收窄
	if r2, _ := fpost(f, "/api/folders", `{"name":"搜索收窄夹"}`); r2.Status == 201 {
		var fr struct {
			Data struct {
				ID int64 `json:"id"`
			} `json:"data"`
		}
		_ = json.Unmarshal(r2.Body, &fr)
		in := newNote(f, "夹内的笔记软件", "夹内。")
		if in != nil {
			if r3, _ := fput(f, "/api/notes/"+in.UID+"/move",
				fmt.Sprintf(`{"folderId":%d}`, fr.Data.ID)); r3.Status == 200 {
				r4, sr4 := searchQ(f, "笔记软件")
				r5, sr5 := searchRaw(f, "q="+url.QueryEscape("笔记软件")+"&folderId="+fmt.Sprint(fr.Data.ID))
				check(r4.Status == 200 && r5.Status == 200 && len(sr5.Data) == 1 &&
					len(sr5.Data) < len(sr4.Data),
					"A6 folderId 收窄生效（5.4.3.1）",
					fmt.Sprintf("全局=%d 收窄=%d", len(sr4.Data), len(sr5.Data)))
			} else {
				check(false, "A6 前置：移动文件夹", fmt.Sprintf("move 未返回 200，status=%d", r3.Status))
			}
		}
	}

	// A7 tagId 收窄
	if r2, _ := fpost(f, "/api/tags", `{"name":"搜索收窄签"}`); r2.Status == 201 {
		var tr struct {
			Data struct {
				ID int64 `json:"id"`
			} `json:"data"`
		}
		_ = json.Unmarshal(r2.Body, &tr)
		tagged := newNote(f, "带签的笔记软件", "带签。")
		if tagged != nil {
			if r3, _ := fput(f, "/api/notes/"+tagged.UID+"/tags",
				fmt.Sprintf(`{"tagIds":[%d]}`, tr.Data.ID)); r3.Status == 204 {
				_, sr5 := searchRaw(f, "q="+url.QueryEscape("笔记软件")+"&tagId="+fmt.Sprint(tr.Data.ID))
				check(len(sr5.Data) == 1, "A7 tagId 收窄生效（5.4.3.1）",
					fmt.Sprintf("命中=%d", len(sr5.Data)))
			} else {
				check(false, "A7 前置：打标", "tags 未返回 204")
			}
		}
	}

	// A8 同时传 folderId + tagId → 400
	r8, _ := fget(f, "/api/search?q=x&folderId=1&tagId=1")
	check(r8.Status == 400 && codeOf(r8.Body) == "INVALID_ARGUMENT",
		"A8 folderId 与 tagId 同时传 → 400 INVALID_ARGUMENT",
		fmt.Sprintf("status=%d code=%s", r8.Status, codeOf(r8.Body)))

	// A9 offset > 1000 → 400
	r9, _ := fget(f, "/api/search?q=x&offset=1001")
	check(r9.Status == 400, "A9 offset 超 1000 → 400（3.3）",
		fmt.Sprintf("status=%d", r9.Status))

	// A10 scope=title：只匹配标题 / 别名
	tOnly := newNote(f, "上海游记", "正文里没有那个城市名。")
	cOnly := newNote(f, "无关标题", "正文提到上海这个城市。")
	_ = cOnly
	if tOnly != nil {
		_, srT := searchRaw(f, "q="+url.QueryEscape("上海")+"&scope=title")
		_, srF := searchQ(f, "上海")
		onlyTitle := true
		for _, it := range srT.Data {
			if it.UID != tOnly.UID {
				onlyTitle = false
			}
		}
		check(onlyTitle && len(srT.Data) >= 1 && len(srF.Data) >= 2,
			"A10 scope=title 只匹配标题/别名（5.4.3 列过滤）",
			fmt.Sprintf("title命中=%d full命中=%d", len(srT.Data), len(srF.Data)))
	}

	// A11 纯标点 → 空结果集 200，**不是 400**（【审查修正 M1.2-F7】）
	r11, sr11 := searchQ(f, "!!!")
	check(r11.Status == 200 && sr11.Total == 0 && len(sr11.Data) == 0,
		"A11 纯标点 → 200 空结果集（不是 400）",
		fmt.Sprintf("status=%d total=%d", r11.Status, sr11.Total))

	// A12 翻页不重不漏（ORDER BY score, n.id）
	seen := map[string]bool{}
	dup := false
	total := 0
	for off := 0; off < 40; off += 2 {
		r12, _ := fget(f, "/api/search?q=笔记软件&limit=2&offset="+fmt.Sprint(off))
		var sr12 searchResp
		_ = json.Unmarshal(r12.Body, &sr12)
		if len(sr12.Data) == 0 {
			break
		}
		for _, it := range sr12.Data {
			if seen[it.UID] {
				dup = true
			}
			seen[it.UID] = true
			total++
		}
	}
	check(!dup && total >= 3, "A12 翻页不重不漏（ORDER BY score, n.id）",
		fmt.Sprintf("去重后=%d 重复=%v", total, dup))

	// A13 中文短语召回
	//
	// 判据是**召回**（目标出现在结果集里），不是"必须排第一"。A1 时只有两篇笔记，
	// primary 排第一；到 A13 时 A 组又造了多篇同样含"笔记软件"的笔记
	// （归档 / 夹内 / 带标签各一篇），BM25 的长度归一化会让**更短**的文档排到前面 ——
	// 这是 BM25 的正确行为，与 5.4.4 的验收口径（M0 烟囱："目标文档进前 20"）一致。
	// 强求长文档排第一是在要求一个 BM25 不提供的性质，会造出假失败。
	_, sr13 := searchQ(f, "笔记软件")
	rank := -1
	for i, it := range sr13.Data {
		if it.UID == primary.UID {
			rank = i + 1
			break
		}
	}
	check(rank > 0, "A13 中文短语召回（5.4.4）",
		fmt.Sprintf("名次=%d 命中=%d", rank, len(sr13.Data)))
}

func firstUID(sr *searchResp) string {
	if len(sr.Data) == 0 {
		return "(空)"
	}
	return sr.Data[0].UID
}

// ── B 组：链接 ────────────────────────────────────────────────────────

type outLink struct {
	UID        string `json:"uid"`
	Title      string `json:"title"`
	Line       int    `json:"line"`
	IsDangling bool   `json:"isDangling"`
}

type backRef struct {
	UID      string `json:"uid"`
	Title    string `json:"title"`
	Contexts []struct {
		Line    int    `json:"line"`
		Snippet string `json:"snippet"`
	} `json:"contexts"`
}

func outgoing(f *fixture, uid string) []outLink {
	r, _ := fget(f, "/api/notes/"+uid+"/outgoing-links")
	var v struct {
		Data []outLink `json:"data"`
	}
	_ = json.Unmarshal(r.Body, &v)
	return v.Data
}

func backlinks(f *fixture, uid string) []backRef {
	r, _ := fget(f, "/api/notes/"+uid+"/backlinks")
	var v struct {
		Data []backRef `json:"data"`
	}
	_ = json.Unmarshal(r.Body, &v)
	return v.Data
}

func partB(f *fixture) {
	target := newNote(f, "链接目标", "目标正文。")
	if target == nil {
		check(false, "B0 夹具：创建目标笔记", "创建失败")
		return
	}
	// B1 保存含链接 → 出链可见
	src := newNote(f, "链接源",
		fmt.Sprintf("正文一行\n参见 [链接目标](/note/%s) 的说明\n结尾", target.UID))
	if src == nil {
		check(false, "B1 夹具：创建源笔记", "创建失败")
		return
	}
	has := false
	for _, l := range outgoing(f, src.UID) {
		if l.UID == target.UID && !l.IsDangling {
			has = true
		}
	}
	check(has, "B1 出链解析并写入 note_links（5.5.1）", fmt.Sprintf("出链=%d", len(outgoing(f, src.UID))))

	// B2 反链可见且带上下文行（±1 行）
	bl := backlinks(f, target.UID)
	found := false
	ctxOK := false
	for _, b := range bl {
		if b.UID == src.UID {
			found = true
			for _, c := range b.Contexts {
				if strings.Contains(c.Snippet, "链接目标") {
					ctxOK = true
				}
			}
		}
	}
	check(found && ctxOK, "B2 反链含来源与上下文行（5.5.1）",
		fmt.Sprintf("反链=%d 上下文命中=%v", len(bl), ctxOK))

	// B3 同一链接在两行出现 → 两行都保留（source_line 必须在 UNIQUE 内）
	src2 := newNote(f, "两行链接",
		fmt.Sprintf("第一次 [T](/note/%s)\n中间行\n第二次 [T](/note/%s)", target.UID, target.UID))
	if src2 != nil {
		multi := false
		for _, b := range backlinks(f, target.UID) {
			if b.UID == src2.UID && len(b.Contexts) >= 2 {
				multi = true
			}
		}
		check(multi, "B3 同链接多行各记一条（source_line 在约束内，5.5.1 P0）",
			fmt.Sprintf("contexts=%d", countCtx(backlinks(f, target.UID), src2.UID)))
	}

	// B4 代码块中的链接不被解析
	src3 := newNote(f, "代码块链接",
		fmt.Sprintf("普通行\n```\n示例代码 [T](/note/%s)\n```\n", target.UID))
	if src3 != nil {
		none := true
		for _, l := range outgoing(f, src3.UID) {
			if l.UID == target.UID {
				none = false
			}
		}
		check(none, "B4 代码块内的链接不被解析（5.5.3）", fmt.Sprintf("出链=%d", len(outgoing(f, src3.UID))))
	}

	// B5 悬空链接
	ghost := "aaaaaaaaaaaaaaaaaaaaaa"
	src4 := newNote(f, "悬空链接", fmt.Sprintf("指向 [不存在](/note/%s)", ghost))
	if src4 != nil {
		dangling := false
		for _, l := range outgoing(f, src4.UID) {
			if l.IsDangling {
				dangling = true
			}
		}
		check(dangling, "B5 悬空链接 isDangling=true（5.5.1）",
			fmt.Sprintf("出链=%d", len(outgoing(f, src4.UID))))
	}

	// B6 后创建目标 → uid 回填
	// 先拿到一个还不存在的 uid（用悬空那条），再以该 uid 创建笔记
	if src4 != nil {
		// 用客户端预生成 uid 创建（5.17.3）
		r, _ := fpost(f, "/api/notes",
			fmt.Sprintf(`{"uid":%q,"title":"后到的目标","content":"x"}`, ghost))
		if r.Status == 201 {
			resolved := true
			for _, l := range outgoing(f, src4.UID) {
				if l.IsDangling {
					resolved = false
				}
			}
			check(resolved, "B6 目标创建后按 uid 回填（5.5.3）",
				fmt.Sprintf("仍悬空=%v", !resolved))
		} else {
			check(false, "B6 前置：以指定 uid 创建", fmt.Sprintf("status=%d", r.Status))
		}
	}

	// B7 自链接不写入
	self := newNote(f, "自链接", "x")
	if self != nil {
		if saveNote(f, self, fmt.Sprintf("[自己](/note/%s)", self.UID)) {
			none := len(outgoing(f, self.UID)) == 0
			check(none, "B7 自链接不写入（5.5.3）", fmt.Sprintf("出链=%d", len(outgoing(f, self.UID))))
		} else {
			check(false, "B7 前置：保存", "保存失败")
		}
	}

	// B8 目标软删除 → 逻辑悬空，不出现在出链 / 反链 / 图谱
	victim := newNote(f, "将被删除的目标", "x")
	watcher := newNote(f, "观察者", "x")
	if victim != nil && watcher != nil {
		if saveNote(f, watcher, fmt.Sprintf("看 [V](/note/%s)", victim.UID)) {
			before := false
			for _, l := range outgoing(f, watcher.UID) {
				if l.UID == victim.UID {
					before = true
				}
			}
			if r, _ := fput(f, "/api/notes/"+victim.UID+"/trash", ""); r.Status == 204 {
				afterOut := false
				for _, l := range outgoing(f, watcher.UID) {
					if l.UID == victim.UID {
						afterOut = true
					}
				}
				afterBack := false
				for _, b := range backlinks(f, victim.UID) {
					if b.UID == watcher.UID {
						afterBack = true
					}
				}
				// 以**观察者**为中心：本条验的是"被软删除的 victim 不得出现在图谱里"。
				// 若拿 victim 自身当 center，删掉的只是中心节点本身，
				// 而 victim 的邻居（watcher）仍会被 BFS 收进来 —— 那样断言
				// "watcher 不在图中"必然失败，测的却是另一件事。
				rg, _ := fget(f, "/api/graph?center="+watcher.UID+"&depth=2")
				inGraph := strings.Contains(string(rg.Body), victim.UID)
				check(before && !afterOut && !afterBack && !inGraph,
					"B8 软删除目标按逻辑悬空处理（出链/反链/图谱均不出现）",
					fmt.Sprintf("前=%v 后出链=%v 后反链=%v 在图=%v",
						before, afterOut, afterBack, inGraph))
			} else {
				check(false, "B8 前置：软删除", "trash 未返回 204")
			}
		} else {
			check(false, "B8 前置：观察者保存", "保存失败")
		}
	}
}

func countCtx(refs []backRef, uid string) int {
	for _, b := range refs {
		if b.UID == uid {
			return len(b.Contexts)
		}
	}
	return 0
}

// ── C 组：提及 ────────────────────────────────────────────────────────

type mentionRef struct {
	UID        string `json:"uid"`
	Title      string `json:"title"`
	Matched    string `json:"matchedText"`
	SourceLine int    `json:"sourceLine"`
}

func mentions(f *fixture, uid string) ([]mentionRef, []mentionRef) {
	r, _ := fget(f, "/api/notes/"+uid+"/mentions")
	var v struct {
		Data struct {
			Outgoing []mentionRef `json:"outgoing"`
			Incoming []mentionRef `json:"incoming"`
		} `json:"data"`
	}
	_ = json.Unmarshal(r.Body, &v)
	return v.Data.Outgoing, v.Data.Incoming
}

func partC(f *fixture) {
	city := newNote(f, "北京", "北京的正文也提到北京。")
	if city == nil {
		check(false, "C0 夹具：创建被提及笔记", "创建失败")
		return
	}
	// 倒排表在保存后增量更新（city 自身也被登记）
	visitor := newNote(f, "游记", "我去过北京，很好玩。")
	if visitor == nil {
		check(false, "C1 夹具：创建提及方", "创建失败")
		return
	}
	out, _ := mentions(f, visitor.UID)
	found := false
	for _, m := range out {
		if m.UID == city.UID {
			found = true
		}
	}
	check(found, "C1 正文含他篇标题 → 写入 note_mentions（5.5.2）",
		fmt.Sprintf("outgoing=%d", len(out)))

	// C2 排除自身
	selfOut, _ := mentions(f, city.UID)
	self := false
	for _, m := range selfOut {
		if m.UID == city.UID {
			self = true
		}
	}
	check(!self, "C2 提及排除笔记自身（5.5.2）", fmt.Sprintf("outgoing=%d", len(selfOut)))

	// C3 双向
	_, in := mentions(f, city.UID)
	inc := false
	for _, m := range in {
		if m.UID == visitor.UID {
			inc = true
		}
	}
	check(inc, "C3 提及双向可见（incoming）", fmt.Sprintf("incoming=%d", len(in)))

	// C5 定向回填（5.5.2 末段）：先有历史笔记提到该词，之后才创建标题为该词的笔记。
	//
	// 顺序很关键：**先**建 mentioner（此时"西湖"还不在倒排表里，扫不出提及），
	// **再**建标题为"西湖"的笔记 —— 只有定向回填生效，mentioner 才会补上提及。
	// 若顺序颠倒，"西湖"已是 key，直接扫本篇就能命中，测的就不是定向回填了（假通过）。
	mentioner := newNote(f, "游记二", "我去过西湖，很美。")
	if mentioner != nil {
		_, inBefore := mentions(f, mentioner.UID)
		noneBefore := true
		for _, m := range inBefore {
			_ = m
		}
		west := newNote(f, "西湖", "西湖的正文。")
		if west != nil {
			_, inWest := mentions(f, west.UID)
			backfilled := false
			for _, m := range inWest {
				if m.UID == mentioner.UID {
					backfilled = true
				}
			}
			_ = noneBefore
			check(backfilled, "C5 定向回填：历史笔记的提及被补上（5.5.2）",
				fmt.Sprintf("incoming=%d", len(inWest)))
		} else {
			check(false, "C5 前置：创建被提及笔记", "创建失败")
		}
	}

	// C4 噪声词抑制：> MentionNoiseThreshold 篇同名标题 → 不产生提及
	for i := 0; i < services.MentionNoiseThreshold+1; i++ {
		_ = newNote(f, "会议", fmt.Sprintf("第 %d 篇", i))
	}
	noisy := newNote(f, "噪声测试", "今天开了会议。")
	if noisy != nil {
		o2, _ := mentions(f, noisy.UID)
		suppressed := true
		for _, m := range o2 {
			if m.Matched == "会议" {
				suppressed = false
			}
		}
		check(suppressed, "C4 高频噪声词被抑制（5.5.2）", fmt.Sprintf("outgoing=%d", len(o2)))
	}
}

// ── D 组：图谱 ────────────────────────────────────────────────────────

type graphResp struct {
	Data struct {
		Nodes []struct {
			UID        string `json:"uid"`
			Title      string `json:"title"`
			IsArchived bool   `json:"isArchived"`
			Degree     int    `json:"degree"`
		} `json:"nodes"`
		Edges []struct {
			Source string `json:"source"`
			Target string `json:"target"`
			Type   string `json:"type"`
		} `json:"edges"`
		Truncated bool `json:"truncated"`
	} `json:"data"`
}

func graph(f *fixture, q string) (*resp, *graphResp) {
	r, err := fget(f, "/api/graph?"+q)
	if err != nil {
		return nil, nil
	}
	var g graphResp
	_ = json.Unmarshal(r.Body, &g)
	return r, &g
}

func partD(f *fixture) {
	a := newNote(f, "图A", "x")
	b := newNote(f, "图B", "x")
	c := newNote(f, "图C", "x")
	if a == nil || b == nil || c == nil {
		check(false, "D0 夹具：创建三篇", "创建失败")
		return
	}
	if !saveNote(f, a, fmt.Sprintf("[B](/note/%s)", b.UID)) ||
		!saveNote(f, b, fmt.Sprintf("[C](/note/%s)", c.UID)) {
		check(false, "D0 夹具：建立 A→B→C", "保存失败")
		return
	}

	// D1 BFS 深度 2 拿到三个节点
	_, g := graph(f, "center="+a.UID+"&depth=2")
	hasA, hasB, hasC := false, false, false
	for _, n := range g.Data.Nodes {
		switch n.UID {
		case a.UID:
			hasA = true
		case b.UID:
			hasB = true
		case c.UID:
			hasC = true
		}
	}
	check(hasA && hasB && hasC && len(g.Data.Edges) >= 2,
		"D1 BFS 深度 2 取到 A/B/C 与两条边（5.5.4）",
		fmt.Sprintf("节点=%d 边=%d", len(g.Data.Nodes), len(g.Data.Edges)))

	// D2 limit 上限
	r2, g2 := graph(f, "center="+a.UID+"&depth=2&limit=1")
	check(r2.Status == 200 && len(g2.Data.Nodes) <= 1,
		"D2 limit 约束生效（≤500，5.5.4）", fmt.Sprintf("节点=%d", len(g2.Data.Nodes)))

	// D3 depth 非法 → 400
	r3, _ := fget(f, "/api/graph?center="+a.UID+"&depth=9")
	check(r3.Status == 400, "D3 depth 超 1–3 → 400（5.5.4）", fmt.Sprintf("status=%d", r3.Status))

	// D5 mode=all：全图模式，且**不含归档 / 回收站**节点（5.5.4）
	archNode := newNote(f, "图归档", "x")
	if archNode != nil {
		if r, _ := fput(f, "/api/notes/"+archNode.UID+"/archive", `{"value":true}`); r.Status == 200 {
			_, ga := graph(f, "mode=all&limit=500")
			hasArch := false
			for _, n := range ga.Data.Nodes {
				if n.UID == archNode.UID {
					hasArch = true
				}
			}
			check(!hasArch && len(ga.Data.Nodes) >= 4,
				"D5 mode=all 排除归档且仍受节点上限（5.5.4）",
				fmt.Sprintf("节点=%d 含归档=%v", len(ga.Data.Nodes), hasArch))
		} else {
			check(false, "D5 前置：归档", fmt.Sprintf("archive 未返回 200，status=%d", r.Status))
		}
	}

	// D4 缓存：新增一条边后图谱结果必须变化（保存必须清空整个缓存）。
	// 用 depth=3 —— D 是 A 的第 3 跳（A→B→C→D），depth=2 时它本就不在结果里，
	// 那样断言"节点数变了"会永远不成立（假失败）。
	_, g3 := graph(f, "center="+a.UID+"&depth=3")
	before := len(g3.Data.Nodes)
	d := newNote(f, "图D", "x")
	if d != nil && saveNote(f, c, fmt.Sprintf("[D](/note/%s)", d.UID)) {
		_, g4 := graph(f, "center="+a.UID+"&depth=3")
		changed := len(g4.Data.Nodes) != before
		check(changed, "D4 保存后图谱缓存被清空（5.5.4 表格）",
			fmt.Sprintf("前=%d 后=%d", before, len(g4.Data.Nodes)))
	} else {
		check(false, "D4 前置：新增 D 与边", "失败")
	}
}
