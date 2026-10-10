// Command m22 是 M2.2（笔记 CRUD 与并发）+ M2.3（版本历史）+ M2.7（标签）的
// **黑盒**验证程序。
//
// 用法：go run ./scripts/verify/m22
//
// **黑盒的含义**：只通过 HTTP 打真实的 gin 引擎（routes.New 装配出来的那个），
// 用 net/http/httptest 起一个真实监听的服务，发真实请求、校验真实响应。
// 不新增任何 _test.go（项目纪律）。
//
// 唯一的两处"非 HTTP"操作是**夹具准备**，不是断言：一是与 cmd/server/main.go
// 相同的启动序列（建模板 / 建收件箱）；二是把 history_dedup_minutes 改成 0，
// 用于验证"15 分钟去重窗口"的另一侧。
//
// 覆盖：
// A 组：创建 / 读取 / 客户端预生成 uid（5.17.3）
// B 组：游标分页（3.3）、排序白名单、摘要清洗（5.2.1）
// C 组：乐观锁并发（3.1）
// D 组：回收站（5.2.2）
// E 组：开关 / 标签 / 移动（5.15.2）
// F 组：版本历史（5.9）
// G 组：合并 / 批量 / 复制（5.2）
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
	"os"
	"strings"
	"sync"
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
		fmt.Printf("\n结论：M2.2/M2.3/M2.7 未通过 —— %d 项不符合期望\n", failed)
		os.Exit(1)
	}
	fmt.Println("\n结论：M2.2/M2.3/M2.7 通过 —— 笔记 CRUD / 并发 / 回收站 / 版本历史 / 标签 全部符合方案书")
}

// fixture 是各组共用的上下文。
type fixture struct {
	c    *http.Client
	base string
	tok  string
	db   *sql.DB
}

func run() error {
	dir, err := os.MkdirTemp("", "gnote-m22-*")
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

	// 与 cmd/server/main.go 相同的启动序列
	if err := services.EnsureBuiltinTemplates(ctx, store.DB, services.NowISO()); err != nil {
		return err
	}
	if _, err := services.EnsureInboxFolder(ctx, store.DB, services.NowISO()); err != nil {
		return err
	}

	cfg, err := config.Load("", dir)
	if err != nil {
		return err
	}
	// Dist 用一份最小内存 FS：本程序只打 /api/*，但不给会让 NoRoute 的 SPA 分支
	// 拿到 nil 而在意外路径上 panic。
	dist := fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("<html></html>")}}
	engine := routes.New(routes.Deps{DB: store.DB, Secret: cfg.JWTSecret, Cfg: cfg, Dist: dist})
	srv := httptest.NewServer(engine)
	defer srv.Close()

	c := &http.Client{Timeout: 30 * time.Second}
	base := srv.URL

	if r, err := post(c, base+"/api/auth/setup", `{"password":"m22-pass"}`, ""); err != nil {
		return err
	} else if r.Status != 201 {
		return fmt.Errorf("setup 失败: status=%d", r.Status)
	}
	lr, err := post(c, base+"/api/auth/login", `{"password":"m22-pass"}`, "")
	if err != nil {
		return err
	}
	tok := lr.Cookie
	if tok == "" {
		return fmt.Errorf("登录未拿到 Cookie")
	}

	a := &fixture{c: c, base: base, tok: tok, db: store.DB}

	fmt.Println("=== A. 创建 / 读取 / 客户端预生成 uid ===")
	partA(a)
	fmt.Println("\n=== B. 游标分页与列表（3.3 / 5.2.1）===")
	partB(a)
	fmt.Println("\n=== C. 乐观锁并发（3.1）===")
	partC(a)
	fmt.Println("\n=== D. 回收站（5.2.2）===")
	partD(a)
	fmt.Println("\n=== E. 开关 / 标签 / 移动（5.15.2）===")
	partE(a)
	fmt.Println("\n=== F. 版本历史（5.9）===")
	partF(a)
	fmt.Println("\n=== G. 合并 / 批量 / 复制（5.2）===")
	partG(a)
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
	// 非 GET/HEAD 一律带 CSRF 头（5.1）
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

func del(c *http.Client, url, cookie string) (*resp, error) {
	return do(c, http.MethodDelete, url, "", cookie)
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
func fdel(f *fixture, path string) (*resp, error) {
	return del(f.c, f.base+path, f.tok)
}

// check 判定并打印一行。
func check(ok bool, label, detail string) {
	if ok {
		fmt.Printf("  %-52s OK\n", label)
		return
	}
	failed++
	fmt.Printf("  ✗ %-50s %s\n", label, detail)
}

// codeOf 取响应体里的 error.code。
func codeOf(b []byte) string {
	var v struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal(b, &v)
	return v.Error.Code
}

// noteOf 解析单篇笔记。
func noteOf(b []byte) *noteDTO {
	var v struct {
		Data noteDTO `json:"data"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return nil
	}
	return &v.Data
}

// tagID 只取标签 id（5.2.1 标签是每页一次批量二次查询后按 note_id 归并）。
type tagID struct {
	ID int64 `json:"id"`
}

// trashRow 是回收站列表项（5.2.2 三项字段 + 5.2.1 公共字段）。
//
// **这里刻意不使用嵌套匿名 struct**：匿名 struct 出现在字段列表**中间**时，
// 会打断 gofmt 的列对齐分组（tabwriter 的 column block），使其后的字段需要
// 单独计算列宽 —— 本文件此前唯一的 gofmt 报错正是这样来的。提取为命名类型
// 后，整块退化为简单的"各列 max+1"，不会再写错，也更易读。
type trashRow struct {
	UID             string  `json:"uid"`
	ID              int64   `json:"id"`
	Excerpt         string  `json:"excerpt"`
	CreatedAt       string  `json:"createdAt"`
	UpdatedAt       string  `json:"updatedAt"`
	Version         int     `json:"version"`
	Tags            []tagID `json:"tags"`
	DeletedAt       string  `json:"deletedAt"`
	RemainingDays   int     `json:"remainingDays"`
	TrashRetainDays int     `json:"trashRetainDays"`
}

type noteDTO struct {
	ID         int64           `json:"id"`
	UID        string          `json:"uid"`
	Title      string          `json:"title"`
	Content    string          `json:"content"`
	Metadata   json.RawMessage `json:"metadata"`
	FolderID   *int64          `json:"folderId"`
	IsPinned   bool            `json:"isPinned"`
	IsFavorite bool            `json:"isFavorite"`
	IsArchived bool            `json:"isArchived"`
	DeletedAt  *string         `json:"deletedAt"`
	Version    int             `json:"version"`
	CreatedAt  string          `json:"createdAt"`
	UpdatedAt  string          `json:"updatedAt"`
	Tags       []struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	} `json:"tags"`
}

// listOf 解析列表响应（3.3 的 { data, cursor }）。
func listOf(b []byte) ([]noteDTO, *string) {
	var v struct {
		Data   []noteDTO `json:"data"`
		Cursor *string   `json:"cursor"`
	}
	_ = json.Unmarshal(b, &v)
	return v.Data, v.Cursor
}

// newNote 建一篇笔记并返回。
func newNote(f *fixture, title, content string) *noteDTO {
	r, err := fpost(f, "/api/notes", fmt.Sprintf(`{"title":%q,"content":%q}`, title, content))
	if err != nil {
		return nil
	}
	return noteOf(r.Body)
}

// ── A 组 ──────────────────────────────────────────────────────────────

func partA(f *fixture) {
	n := newNote(f, "第一篇", "正文一")
	check(n != nil && n.UID != "" && n.Version == 1, "A1 创建 → 201 + uid + version=1",
		fmt.Sprintf("%v", n))

	r, _ := fget(f, "/api/notes/"+n.UID)
	got := noteOf(r.Body)
	check(r.Status == 200 && got != nil && got.DeletedAt == nil,
		"A2 读取 → 200 且 deletedAt 为 null（6.2）", fmt.Sprintf("status=%d body=%s", r.Status, r.Body))

	// 客户端预生成 uid（5.17.3 离线新建依赖它）
	clientUID := "V1StGXR8_Z5jdHi6B-myT1" // 22 字符 base64url
	r, _ = fpost(f, "/api/notes",
		fmt.Sprintf(`{"title":"离线新建","content":"x","uid":%q}`, clientUID))
	cn := noteOf(r.Body)
	check(r.Status == 201 && cn != nil && cn.UID == clientUID,
		"A3 客户端预生成 uid → 201 且原样采纳", fmt.Sprintf("status=%d body=%s", r.Status, r.Body))

	r, _ = fpost(f, "/api/notes", `{"title":"bad","content":"x","uid":"abc"}`)
	check(r.Status == 400 && codeOf(r.Body) == "INVALID_ARGUMENT",
		"A4 uid 格式不符 → 400 INVALID_ARGUMENT", fmt.Sprintf("status=%d code=%s", r.Status, codeOf(r.Body)))

	r, _ = fpost(f, "/api/notes",
		fmt.Sprintf(`{"title":"dup","content":"x","uid":%q}`, clientUID))
	check(r.Status == 409 && codeOf(r.Body) == "UID_EXISTS",
		"A5 uid 已存在 → 409 UID_EXISTS", fmt.Sprintf("status=%d code=%s", r.Status, codeOf(r.Body)))

	r, _ = fget(f, "/api/notes/does-not-exist-xxxx")
	check(r.Status == 404 && codeOf(r.Body) == "NOT_FOUND",
		"A6 不存在的 uid → 404 NOT_FOUND", fmt.Sprintf("status=%d", r.Status))
}

// ── B 组 ──────────────────────────────────────────────────────────────

func partB(f *fixture) {
	// 造 5 篇用于翻页
	want := map[string]bool{}
	for i := 0; i < 5; i++ {
		n := newNote(f, fmt.Sprintf("翻页%02d", i), fmt.Sprintf("内容%02d", i))
		if n != nil {
			want[n.UID] = true
		}
	}
	check(len(want) == 5, "B0 造 5 篇笔记", fmt.Sprintf("实际 %d", len(want)))

	// limit=2 逐页翻完，收集 uid
	seen := map[string]bool{}
	dup := false
	pages := 0
	cursor := ""
	for {
		p := "/api/notes?limit=2"
		if cursor != "" {
			p += "&cursor=" + cursor
		}
		r, _ := fget(f, p)
		items, next := listOf(r.Body)
		if r.Status != 200 {
			check(false, "B1 翻页请求失败", fmt.Sprintf("status=%d", r.Status))
			break
		}
		pages++
		for _, it := range items {
			// 只统计本组造的笔记（A 组还有 2 篇）
			if want[it.UID] {
				if seen[it.UID] {
					dup = true
				}
				seen[it.UID] = true
			}
		}
		if next == nil {
			check(true, "B2 末页 cursor 为 null（3.3）", "")
			break
		}
		cursor = *next
		if pages > 20 {
			check(false, "B2 翻页未终止", "超过 20 页")
			break
		}
	}
	check(!dup, "B1 跨页不重复（行值游标）", "出现重复 uid")
	check(len(seen) == len(want), "B1 跨页不遗漏",
		fmt.Sprintf("期望 %d 实际 %d", len(want), len(seen)))

	r, _ := fget(f, "/api/notes?cursor=not-a-cursor")
	check(r.Status == 400 && codeOf(r.Body) == "INVALID_CURSOR",
		"B3 非法游标 → 400 INVALID_CURSOR", fmt.Sprintf("status=%d code=%s", r.Status, codeOf(r.Body)))

	r, _ = fget(f, "/api/notes?sort=bogus")
	check(r.Status == 400 && codeOf(r.Body) == "UNKNOWN_FIELD",
		"B4 排序字段不在白名单 → 400 UNKNOWN_FIELD",
		fmt.Sprintf("status=%d code=%s", r.Status, codeOf(r.Body)))

	r, _ = fget(f, "/api/notes?limit=201")
	check(r.Status == 400 && codeOf(r.Body) == "INVALID_ARGUMENT",
		"B5 limit=201 → 400（3.3 硬上限 200）", fmt.Sprintf("status=%d", r.Status))

	// 摘要清洗（5.2.1）：卡片上不得出现原始 Markdown 标记
	n := newNote(f, "清洗测试", "## 标题\n\n- [ ] 待办项\n\n`代码`\n\n![图](url)")
	if n == nil {
		check(false, "B6 建摘要清洗用例", "创建失败")
	} else {
		r, _ = fget(f, "/api/notes/"+n.UID+"?fields=excerpt")
		var v struct {
			Data struct {
				Excerpt string `json:"excerpt"`
			} `json:"data"`
		}
		_ = json.Unmarshal(r.Body, &v)
		e := v.Data.Excerpt
		ok := !strings.Contains(e, "##") && !strings.Contains(e, "[ ]") &&
			!strings.Contains(e, "![") && strings.Contains(e, "标题")
		check(ok, "B6 摘要已清洗 Markdown 标记（5.2.1）", fmt.Sprintf("excerpt=%q", e))
	}

	// B8 sort=title 游标：5.2.1 要求用**展开式 OR** 而非行值比较（F1 回归）
	tw := map[string]bool{}
	for i := 0; i < 5; i++ {
		n := newNote(f, fmt.Sprintf("Ztitle%02d", i), "x")
		if n != nil {
			tw[n.UID] = true
		}
	}
	tseen := []string{}
	tcursor := ""
	for page := 0; page < 20; page++ {
		pp := "/api/notes?limit=2&sort=title&order=asc"
		if tcursor != "" {
			pp += "&cursor=" + tcursor
		}
		r, _ := fget(f, pp)
		if r.Status != 200 {
			check(false, "B8 sort=title 翻页请求", fmt.Sprintf("status=%d", r.Status))
			break
		}
		items, next := listOf(r.Body)
		for _, it := range items {
			if tw[it.UID] {
				tseen = append(tseen, it.Title)
			}
		}
		if next == nil {
			break
		}
		tcursor = *next
	}
	sorted := true
	for i := 1; i < len(tseen); i++ {
		if tseen[i-1] >= tseen[i] {
			sorted = false
		}
	}
	check(len(tseen) == len(tw) && sorted, "B8 sort=title 跨页不重不漏且有序（展开式 OR 游标）",
		fmt.Sprintf("期望 %d 实际 %d 有序=%v seq=%v", len(tw), len(tseen), sorted, tseen))

	// 归档筛选
	ar := newNote(f, "归档的", "x")
	if ar != nil {
		rr, _ := fput(f, "/api/notes/"+ar.UID+"/archive", `{"value":true}`)
		check(rr.Status == 200, "B7 归档开关 → 200", fmt.Sprintf("status=%d", rr.Status))
		r, _ = fget(f, "/api/notes?filter=all")
		items, _ := listOf(r.Body)
		found := false
		for _, it := range items {
			if it.UID == ar.UID {
				found = true
			}
		}
		check(!found, "B7b filter=all 默认过滤归档笔记（5.2）", "归档笔记出现在列表里")
		r, _ = fget(f, "/api/notes?filter=archived")
		items, _ = listOf(r.Body)
		found = false
		for _, it := range items {
			if it.UID == ar.UID {
				found = true
			}
		}
		check(found, "B7c filter=archived 能查到归档笔记", "未查到")
	}
}

// ── C 组 ──────────────────────────────────────────────────────────────

func partC(f *fixture) {
	n := newNote(f, "并发", "初版")
	if n == nil {
		check(false, "C0 建并发用例", "创建失败")
		return
	}

	// 正常保存
	r, _ := fput(f, "/api/notes/"+n.UID,
		fmt.Sprintf(`{"title":"并发","content":"第二版","version":%d}`, n.Version))
	got := noteOf(r.Body)
	check(r.Status == 200 && got != nil && got.Version == n.Version+1,
		"C1 正常保存 → 200 且 version+1", fmt.Sprintf("status=%d body=%s", r.Status, r.Body))

	// 陈旧 version → 409 且携带服务端内容（3.1）
	stale := n.Version
	r, _ = fput(f, "/api/notes/"+n.UID,
		fmt.Sprintf(`{"title":"并发","content":"陈旧提交","version":%d}`, stale))
	var cf struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
		Server struct {
			UID     string `json:"uid"`
			Version int    `json:"version"`
			Content string `json:"content"`
		} `json:"server"`
	}
	_ = json.Unmarshal(r.Body, &cf)
	ok := r.Status == 409 && cf.Error.Code == "VERSION_CONFLICT" &&
		cf.Server.UID == n.UID && cf.Server.Content == "第二版"
	check(ok, "C2 陈旧 version → 409 且 server 携带最新正文（3.1）",
		fmt.Sprintf("status=%d body=%s", r.Status, r.Body))

	// 真并发：两个请求同时用同一个 version 提交
	cur := noteOf(mustBody(fget(f, "/api/notes/"+n.UID))).Version
	body := fmt.Sprintf(`{"title":"并发","content":"并发写","version":%d}`, cur)
	statuses := make([]int, 2)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			rr, err := fput(f, "/api/notes/"+n.UID, body)
			if err != nil {
				statuses[idx] = -1
				return
			}
			statuses[idx] = rr.Status
		}(i)
	}
	close(start)
	wg.Wait()

	// 单写连接池保证两个请求串行：恰好一个 200、一个 409
	ok200, ok409 := 0, 0
	for _, s := range statuses {
		if s == 200 {
			ok200++
		}
		if s == 409 {
			ok409++
		}
	}
	check(ok200 == 1 && ok409 == 1, "C3 并发 PUT：恰好一个 200、一个 409",
		fmt.Sprintf("状态码=%v", statuses))
}

func mustBody(r *resp, _ error) []byte { return r.Body }

// ── D 组 ──────────────────────────────────────────────────────────────

func partD(f *fixture) {
	n := newNote(f, "待删除", "x")
	if n == nil {
		check(false, "D0 建回收站用例", "创建失败")
		return
	}
	r, _ := fput(f, "/api/notes/"+n.UID+"/trash", "")
	check(r.Status == 204, "D1 移入回收站 → 204", fmt.Sprintf("status=%d", r.Status))

	r, _ = fget(f, "/api/notes/"+n.UID)
	got := noteOf(r.Body)
	check(got != nil && got.DeletedAt != nil, "D1b 单篇响应含非空 deletedAt（4.10 只读态）",
		string(r.Body))

	r, _ = fget(f, "/api/notes/trash")
	var tl struct {
		Data []trashRow `json:"data"`
	}
	_ = json.Unmarshal(r.Body, &tl)
	hit := false
	for _, it := range tl.Data {
		if it.UID == n.UID {
			hit = true
			// 5.2.2：刚删除 → 剩余天数 = 满额（30），且必须带 trashRetainDays
			check(it.DeletedAt != "" && it.RemainingDays == 30 && it.TrashRetainDays == 30,
				"D2 回收站项含 deletedAt/remainingDays/trashRetainDays",
				fmt.Sprintf("deletedAt=%q remaining=%d retain=%d", it.DeletedAt,
					it.RemainingDays, it.TrashRetainDays))
			// 5.2.1：回收站列表必须与四份模板同一套字段（"筛选不改变 SELECT 列表"）
			check(it.ID > 0 && it.UpdatedAt != "" && it.CreatedAt != "" && it.Version > 0 &&
				it.Excerpt != "" && it.Tags != nil,
				"D2c 回收站项含 5.2.1 公共字段（id/updatedAt/createdAt/version/excerpt/tags）",
				fmt.Sprintf("%+v", it))
		}
	}
	check(hit, "D2b 回收站列表包含该笔记", string(r.Body))

	r, _ = fput(f, "/api/notes/"+n.UID+"/restore", "")
	check(r.Status == 204, "D3 恢复 → 204", fmt.Sprintf("status=%d", r.Status))
	r, _ = fget(f, "/api/notes/"+n.UID)
	got = noteOf(r.Body)
	check(got != nil && got.DeletedAt == nil, "D3b 恢复后 deletedAt 为 null", string(r.Body))

	// 彻底删除
	// 先移入回收站（彻底删除只作用于回收站中的笔记），此步只取副作用
	if _, err := fput(f, "/api/notes/"+n.UID+"/trash", ""); err != nil {
		check(false, "D4 前置：移入回收站", err.Error())
	}
	r, _ = fdel(f, "/api/notes/"+n.UID+"/permanent")
	check(r.Status == 204, "D4 彻底删除 → 204", fmt.Sprintf("status=%d", r.Status))
	r, _ = fget(f, "/api/notes/"+n.UID)
	check(r.Status == 404, "D4b 彻底删除后 404", fmt.Sprintf("status=%d", r.Status))

	// 清空回收站：造 3 篇进回收站
	cnt := 0
	for i := 0; i < 3; i++ {
		m := newNote(f, fmt.Sprintf("清空%02d", i), "x")
		if m != nil {
			if rr, _ := fput(f, "/api/notes/"+m.UID+"/trash", ""); rr.Status == 204 {
				cnt++
			}
		}
	}
	r, _ = fdel(f, "/api/notes/trash")
	var er struct {
		Data struct {
			Deleted int `json:"deleted"`
		} `json:"data"`
	}
	_ = json.Unmarshal(r.Body, &er)
	check(r.Status == 200 && er.Data.Deleted == cnt,
		"D5 清空回收站 → {deleted:N} 且数量正确",
		fmt.Sprintf("status=%d deleted=%d 期望=%d body=%s", r.Status, er.Data.Deleted, cnt, r.Body))

	r, _ = fget(f, "/api/notes/trash")
	_ = json.Unmarshal(r.Body, &tl)
	check(len(tl.Data) == 0, "D5b 清空后回收站为空", string(r.Body))
}

// ── E 组 ──────────────────────────────────────────────────────────────

func partE(f *fixture) {
	n := newNote(f, "开关", "x")
	if n == nil {
		check(false, "E0 建开关用例", "创建失败")
		return
	}
	r, _ := fput(f, "/api/notes/"+n.UID+"/pin", `{"value":true}`)
	got := noteOf(r.Body)
	check(r.Status == 200 && got != nil && got.IsPinned, "E1 置顶 → isPinned=true", string(r.Body))

	r, _ = fput(f, "/api/notes/"+n.UID+"/pin", `{"value":false}`)
	got = noteOf(r.Body)
	check(r.Status == 200 && got != nil && !got.IsPinned,
		"E2 取消置顶（幂等设值）→ isPinned=false", string(r.Body))

	r, _ = fput(f, "/api/notes/"+n.UID+"/favorite", `{"value":true}`)
	got = noteOf(r.Body)
	check(r.Status == 200 && got != nil && got.IsFavorite, "E3 收藏 → isFavorite=true", string(r.Body))

	// 标签
	r, _ = fpost(f, "/api/tags", `{"name":"工作","color":"#ff0000"}`)
	var tag struct {
		Data struct {
			ID        int64  `json:"id"`
			Name      string `json:"name"`
			NoteCount int    `json:"noteCount"`
		} `json:"data"`
	}
	_ = json.Unmarshal(r.Body, &tag)
	check(r.Status == 201 && tag.Data.ID > 0, "E4 创建标签 → 201", string(r.Body))

	r, _ = fpost(f, "/api/tags", `{"name":"工作"}`)
	check(r.Status == 409 && codeOf(r.Body) == "ALREADY_EXISTS",
		"E5 同名标签 → 409 ALREADY_EXISTS（UNIQUE）",
		fmt.Sprintf("status=%d code=%s", r.Status, codeOf(r.Body)))

	r, _ = fput(f, fmt.Sprintf("/api/notes/%s/tags", n.UID),
		fmt.Sprintf(`{"tagIds":[%d]}`, tag.Data.ID))
	check(r.Status == 204, "E6 给笔记打标 → 204", fmt.Sprintf("status=%d", r.Status))

	r, _ = fget(f, "/api/notes/"+n.UID)
	got = noteOf(r.Body)
	check(got != nil && len(got.Tags) == 1 && got.Tags[0].Name == "工作",
		"E6b 单篇响应带标签（5.2.1 二次查询）", string(r.Body))

	r, _ = fget(f, "/api/tags")
	var tags struct {
		Data []struct {
			ID        int64  `json:"id"`
			Name      string `json:"name"`
			NoteCount int    `json:"noteCount"`
		} `json:"data"`
	}
	_ = json.Unmarshal(r.Body, &tags)
	cnt := -1
	for _, t := range tags.Data {
		if t.ID == tag.Data.ID {
			cnt = t.NoteCount
		}
	}
	check(cnt == 1, "E7 标签列表含 noteCount=1", fmt.Sprintf("noteCount=%d body=%s", cnt, r.Body))

	r, _ = fget(f, "/api/tags?q=工")
	var sub struct {
		Data []struct {
			ID int64 `json:"id"`
		} `json:"data"`
	}
	_ = json.Unmarshal(r.Body, &sub)
	check(len(sub.Data) == 1, "E8 前缀补全 ?q=工 → 1 条", string(r.Body))

	// 按标签筛选列表
	r, _ = fget(f, fmt.Sprintf("/api/notes?tagId=%d", tag.Data.ID))
	items, _ := listOf(r.Body)
	found := false
	for _, it := range items {
		if it.UID == n.UID {
			found = true
		}
	}
	check(found, "E9 tagId 筛选命中该笔记", string(r.Body))

	// 删标签：级联 note_tags，**不删笔记**
	r, _ = fdel(f, fmt.Sprintf("/api/tags/%d", tag.Data.ID))
	check(r.Status == 204, "E10 删除标签 → 204", fmt.Sprintf("status=%d", r.Status))
	r, _ = fget(f, "/api/notes/"+n.UID)
	check(r.Status == 200, "E10b 删标签不删笔记（5.15.2）", fmt.Sprintf("status=%d", r.Status))
	got = noteOf(r.Body)
	check(got != nil && len(got.Tags) == 0, "E10c 关联行已级联删除", string(r.Body))

	// 移动
	r, _ = fpost(f, "/api/folders", `{"name":"目标文件夹"}`)
	var fd struct {
		Data struct {
			ID int64 `json:"id"`
		} `json:"data"`
	}
	_ = json.Unmarshal(r.Body, &fd)
	r, _ = fput(f, "/api/notes/"+n.UID+"/move", fmt.Sprintf(`{"folderId":%d}`, fd.Data.ID))
	got = noteOf(r.Body)
	check(r.Status == 200 && got != nil && got.FolderID != nil && *got.FolderID == fd.Data.ID,
		"E11 移动笔记 → folderId 生效", string(r.Body))
}

// ── F 组 ──────────────────────────────────────────────────────────────

func partF(f *fixture) {
	n := newNote(f, "版本", "初版内容")
	if n == nil {
		check(false, "F0 建版本用例", "创建失败")
		return
	}
	// 第一次保存 → 记录"初版内容"
	r, _ := fput(f, "/api/notes/"+n.UID,
		fmt.Sprintf(`{"title":"版本","content":"第二版内容","version":%d}`, n.Version))
	check(r.Status == 200, "F1 保存成功", fmt.Sprintf("status=%d", r.Status))
	v1 := noteOf(r.Body)

	r, _ = fget(f, "/api/notes/"+n.UID+"/versions")
	var vl struct {
		Data []struct {
			ID        int64  `json:"id"`
			Title     string `json:"title"`
			Size      int    `json:"size"`
			CreatedAt string `json:"createdAt"`
			Content   string `json:"content"`
		} `json:"data"`
	}
	_ = json.Unmarshal(r.Body, &vl)
	check(len(vl.Data) == 1, "F2 保存后生成 1 个版本（5.9）",
		fmt.Sprintf("实际 %d body=%s", len(vl.Data), r.Body))
	check(len(vl.Data) == 1 && vl.Data[0].Content == "",
		"F2b 版本列表**不含正文**（5.9）", "列表里出现了 content")
	check(len(vl.Data) == 1 && vl.Data[0].Size == len("初版内容"),
		"F2c size = 解压后字节数", fmt.Sprintf("size=%v", vl.Data))

	// 15 分钟去重窗口：立刻再保存一次，版本数不变
	r, _ = fput(f, "/api/notes/"+n.UID,
		fmt.Sprintf(`{"title":"版本","content":"第三版内容","version":%d}`, v1.Version))
	check(r.Status == 200, "F3 第二次保存成功", fmt.Sprintf("status=%d", r.Status))
	v2 := noteOf(r.Body)
	r, _ = fget(f, "/api/notes/"+n.UID+"/versions")
	_ = json.Unmarshal(r.Body, &vl)
	check(len(vl.Data) == 1, "F3b 15 分钟去重窗口内不新增版本（5.9）",
		fmt.Sprintf("实际 %d", len(vl.Data)))

	// 关闭去重窗口（夹具：直接改 preferences，仅为验证另一侧）
	if _, err := f.db.Exec(`UPDATE preferences SET value = '0' WHERE key = 'history_dedup_minutes'`); err != nil {
		check(false, "F4 夹具：关闭去重窗口", err.Error())
		return
	}
	r, _ = fput(f, "/api/notes/"+n.UID,
		fmt.Sprintf(`{"title":"版本","content":"第四版内容","version":%d}`, v2.Version))
	v3 := noteOf(r.Body)
	check(r.Status == 200, "F4 第三次保存成功", fmt.Sprintf("status=%d", r.Status))
	r, _ = fget(f, "/api/notes/"+n.UID+"/versions")
	_ = json.Unmarshal(r.Body, &vl)
	check(len(vl.Data) == 2, "F4b 去重窗口为 0 时新增版本", fmt.Sprintf("实际 %d", len(vl.Data)))

	if len(vl.Data) < 2 {
		check(false, "F5 版本数量不足，后续用例无法执行（不作通过）", "")
		return
	}
	oldVID := vl.Data[1].ID // 倒序：索引 1 是更早的那个（初版内容）

	// 单版本含正文
	r, _ = fget(f, fmt.Sprintf("/api/notes/%s/versions/%d", n.UID, oldVID))
	var one struct {
		Data struct {
			VersionID int64  `json:"versionId"`
			Title     string `json:"title"`
			Content   string `json:"content"`
		} `json:"data"`
	}
	_ = json.Unmarshal(r.Body, &one)
	check(r.Status == 200 && one.Data.Content == "初版内容",
		"F5 单版本含解压后正文", fmt.Sprintf("status=%d body=%s", r.Status, r.Body))

	// diff 返回两段全文（5.9.1）
	r, _ = fget(f, fmt.Sprintf("/api/notes/%s/versions/%d/diff", n.UID, oldVID))
	var df struct {
		Data struct {
			Base struct {
				VersionID int64  `json:"versionId"`
				Content   string `json:"content"`
			} `json:"base"`
			CompareTo struct {
				VersionID int64  `json:"versionId"`
				Content   string `json:"content"`
			} `json:"compareTo"`
		} `json:"data"`
	}
	_ = json.Unmarshal(r.Body, &df)
	check(r.Status == 200 && df.Data.Base.Content == "初版内容" &&
		df.Data.CompareTo.Content == "第四版内容",
		"F6 diff 返回两段全文（base=旧, compareTo=当前）",
		fmt.Sprintf("status=%d body=%s", r.Status, r.Body))

	// 回滚走乐观锁：错误 version → 409
	r, _ = fpost(f, fmt.Sprintf("/api/notes/%s/restore/%d", n.UID, oldVID),
		fmt.Sprintf(`{"version":%d}`, v3.Version-1))
	check(r.Status == 409 && codeOf(r.Body) == "VERSION_CONFLICT",
		"F7 回滚带错误 version → 409（回滚也走乐观锁）",
		fmt.Sprintf("status=%d code=%s", r.Status, codeOf(r.Body)))

	// 正确回滚
	r, _ = fpost(f, fmt.Sprintf("/api/notes/%s/restore/%d", n.UID, oldVID),
		fmt.Sprintf(`{"version":%d}`, v3.Version))
	got := noteOf(r.Body)
	check(r.Status == 200 && got != nil && got.Content == "初版内容",
		"F8 回滚后正文回到目标版本（5.9）", fmt.Sprintf("status=%d body=%s", r.Status, r.Body))
}

// ── G 组 ──────────────────────────────────────────────────────────────

func partG(f *fixture) {
	src := newNote(f, "源笔记", "源正文")
	tgt := newNote(f, "目标笔记", "目标正文")
	if src == nil || tgt == nil {
		check(false, "G0 建合并用例", "创建失败")
		return
	}

	// 版本不符 → 409 且携带**两篇**服务端内容（3.1 / 5.2）
	r, _ := fpost(f, "/api/notes/merge", fmt.Sprintf(
		`{"sourceUid":%q,"sourceVersion":99,"targetUid":%q,"targetVersion":99}`, src.UID, tgt.UID))
	var mc struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
		Server struct {
			Source struct {
				UID     string `json:"uid"`
				Version int    `json:"version"`
				Content string `json:"content"`
			} `json:"source"`
			Target struct {
				UID     string `json:"uid"`
				Version int    `json:"version"`
				Content string `json:"content"`
			} `json:"target"`
		} `json:"server"`
	}
	_ = json.Unmarshal(r.Body, &mc)
	ok := r.Status == 409 && mc.Error.Code == "VERSION_CONFLICT" &&
		mc.Server.Source.Content == "源正文" && mc.Server.Target.Content == "目标正文"
	check(ok, "G1 合并版本不符 → 409 且携带**两篇**服务端内容",
		fmt.Sprintf("status=%d body=%s", r.Status, r.Body))

	r, _ = fpost(f, "/api/notes/merge", fmt.Sprintf(
		`{"sourceUid":%q,"sourceVersion":%d,"targetUid":%q,"targetVersion":%d}`,
		src.UID, src.Version, tgt.UID, tgt.Version))
	merged := noteOf(r.Body)
	ok = r.Status == 200 && merged != nil &&
		strings.Contains(merged.Content, "目标正文") && strings.Contains(merged.Content, "源正文")
	check(ok, "G2 合并成功 → 正文拼接", fmt.Sprintf("status=%d body=%s", r.Status, r.Body))

	r, _ = fget(f, "/api/notes/"+src.UID)
	s := noteOf(r.Body)
	check(s != nil && s.DeletedAt != nil, "G2b source 软删除进回收站", string(r.Body))
	var md struct {
		MergedInto string `json:"mergedInto"`
	}
	if s != nil {
		_ = json.Unmarshal(s.Metadata, &md)
	}
	check(md.MergedInto == tgt.UID, "G2c source.metadata.mergedInto 指向 target",
		fmt.Sprintf("mergedInto=%q", md.MergedInto))

	// 批量：addTag / 超上限
	r, _ = fpost(f, "/api/tags", `{"name":"批量标签"}`)
	var tg struct {
		Data struct {
			ID int64 `json:"id"`
		} `json:"data"`
	}
	_ = json.Unmarshal(r.Body, &tg)

	a1 := newNote(f, "批量1", "x")
	a2 := newNote(f, "批量2", "x")
	if a1 != nil && a2 != nil {
		r, _ = fpost(f, "/api/notes/batch", fmt.Sprintf(
			`{"uids":[%q,%q],"action":"addTag","tagId":%d}`, a1.UID, a2.UID, tg.Data.ID))
		var br struct {
			Data struct {
				Succeeded int `json:"succeeded"`
				Failed    []struct {
					UID string `json:"uid"`
				} `json:"failed"`
			} `json:"data"`
		}
		_ = json.Unmarshal(r.Body, &br)
		check(r.Status == 200 && br.Data.Succeeded == 2 && len(br.Data.Failed) == 0,
			"G3 批量 addTag → succeeded=2 且 failed 为空（5.2）", string(r.Body))

		// 超 200 条 → 400
		var sb strings.Builder
		sb.WriteString(`{"uids":[`)
		for i := 0; i < 201; i++ {
			if i > 0 {
				sb.WriteString(",")
			}
			fmt.Fprintf(&sb, "%q", fmt.Sprintf("u%03d", i))
		}
		sb.WriteString(`],"action":"trash"}`)
		r, _ = fpost(f, "/api/notes/batch", sb.String())
		check(r.Status == 400, "G4 批量 201 条 → 400（3.3 硬上限）",
			fmt.Sprintf("status=%d", r.Status))
	}

	// 复制
	dup := newNote(f, "待复制", "复制正文")
	if dup != nil {
		r, _ = fpost(f, fmt.Sprintf("/api/notes/%s/duplicate", dup.UID), "")
		cp := noteOf(r.Body)
		check(r.Status == 201 && cp != nil && cp.UID != dup.UID,
			"G5 复制 → 201 且生成新 uid", fmt.Sprintf("status=%d body=%s", r.Status, r.Body))
		check(cp != nil && strings.Contains(cp.Title, "副本") && cp.Content == "复制正文",
			"G5b 副本标题加“副本”后缀且正文一致（5.2）", string(r.Body))
	}
}
