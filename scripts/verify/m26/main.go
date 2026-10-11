// Command m26 是 M2.6（任务与看板 → 5.7）+ M2.9（每日笔记与统计 → 5.8 / 5.15.4）
// 的**黑盒**验证程序。
//
// 用法：go run ./scripts/verify/m26
//
// **黑盒的含义**：只通过 HTTP 打真实的 gin 引擎（routes.New 装配出来的那个），
// 用 net/http/httptest 起一个真实监听的服务，发真实请求、校验真实响应。
// 不新增任何 _test.go（项目纪律）。
//
// 唯一的"非 HTTP"操作是**夹具准备**：E4 的热图需要过去几天的数据，而 daily_stats
// 只能由"今天"的保存写入，故直接 INSERT 两行历史数据。这不是断言，是让服务处于
// 与生产一致的状态。
//
// 覆盖：
// A 组：任务解析与增量维护（5.7.1）
// B 组：看板分组两种模式（5.7.1 / 6.5）
// C 组：拖拽改状态（5.7.2）
// D 组：每日笔记（5.15.4）
// E 组：写作统计（5.8.2 / 5.8.4）
// F 组：偏好白名单（5.16）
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
	"testing/fstest"
	"time"

	"notes/internal/config"
	"notes/internal/db"
	"notes/internal/routes"
	"notes/internal/services"

	// 11.2.4：services 现在用 time.LoadLocation 解析用户时区，Windows 没有
	// /usr/share/zoneinfo，缺此包 E 组的时区断言会全部退化成 UTC。
	_ "time/tzdata"
)

var failed int

func main() {
	if err := run(); err != nil {
		fmt.Println("运行失败:", err)
		os.Exit(1)
	}
	if failed > 0 {
		fmt.Printf("\n结论：M2.6/M2.9 未通过 —— %d 项不符合期望\n", failed)
		os.Exit(1)
	}
	fmt.Println("\n结论：M2.6/M2.9 通过 —— 任务解析 / 看板分组 / 拖拽定位 / 每日笔记 / 写作统计 / 偏好白名单 全部符合方案书")
}

type fixture struct {
	c    *http.Client
	base string
	tok  string
	db   *sql.DB
	dir  string
	dist fstest.MapFS
}

func run() error {
	dir, err := os.MkdirTemp("", "gnote-m26-*")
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
	f, closeFn, err := serveOn(store.DB, cfg, dist)
	if err != nil {
		return err
	}
	defer closeFn()
	f.dir = dir // E2b 的"重启服务"要复用同一个数据目录

	fmt.Println("=== A. 任务解析与增量维护（5.7.1）===")
	partA(f)
	fmt.Println("\n=== B. 看板分组（5.7.1 / 6.5）===")
	partB(f)
	fmt.Println("\n=== C. 拖拽改状态（5.7.2）===")
	partC(f)
	fmt.Println("\n=== D. 每日笔记（5.15.4）===")
	partD(f)
	fmt.Println("\n=== E. 写作统计（5.8.2 / 5.8.4）===")
	partE(f)
	fmt.Println("\n=== F. 偏好白名单（5.16）===")
	partF(f)
	fmt.Println("\n=== G. 查询计划（5.7.1 的 C 级验收项）===")
	partG(f)
	return nil
}

// serveOn 在给定 DB 上起一个真实监听的 HTTP 服务并完成登录。
func serveOn(d *sql.DB, cfg *config.Config, dist fstest.MapFS) (*fixture, func(), error) {
	engine := routes.New(routes.Deps{DB: d, Secret: cfg.JWTSecret, Cfg: cfg, Dist: dist})
	srv := httptest.NewServer(engine)
	c := &http.Client{Timeout: 30 * time.Second}
	// 409 = 已初始化（E2b 的"重启服务"复用同一个数据目录，必然走到这一支）。
	// 此时库里已有密码，直接登录即可。
	if r, err := post(c, srv.URL+"/api/auth/setup", `{"password":"m26-pass"}`, ""); err != nil {
		srv.Close()
		return nil, nil, err
	} else if r.Status != 201 && r.Status != 409 {
		srv.Close()
		return nil, nil, fmt.Errorf("setup 失败: status=%d", r.Status)
	}
	lr, err := post(c, srv.URL+"/api/auth/login", `{"password":"m26-pass"}`, "")
	if err != nil {
		srv.Close()
		return nil, nil, err
	}
	if lr.Cookie == "" {
		srv.Close()
		return nil, nil, fmt.Errorf("登录未拿到 Cookie")
	}
	return &fixture{c: c, base: srv.URL, tok: lr.Cookie, db: d, dist: dist},
		func() { srv.Close() }, nil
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

func fget(f *fixture, path string) (*resp, error)        { return get(f.c, f.base+path, f.tok) }
func fpost(f *fixture, path, body string) (*resp, error) { return post(f.c, f.base+path, body, f.tok) }
func fput(f *fixture, path, body string) (*resp, error)  { return put(f.c, f.base+path, body, f.tok) }

func check(ok bool, label, detail string) {
	if ok {
		fmt.Printf("  %-54s OK\n", label)
		return
	}
	failed++
	fmt.Printf("  ✗ %-52s %s\n", label, detail)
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

// ── 夹具辅助 ──────────────────────────────────────────────────────────

type noteDTO struct {
	UID       string          `json:"uid"`
	Title     string          `json:"title"`
	Content   string          `json:"content"`
	Version   int             `json:"version"`
	Metadata  json.RawMessage `json:"metadata"`
	IsArchive bool            `json:"isArchived"`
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

// newNote 创建一篇笔记；失败时 **报 ✗ 并返回 nil**，绝不静默继续。
func newNote(f *fixture, title, content string) *noteDTO {
	r, err := fpost(f, "/api/notes", fmt.Sprintf(`{"title":%q,"content":%q}`, title, content))
	if err != nil || r.Status != 201 {
		check(false, "夹具：新建笔记 "+title, fmt.Sprintf("status=%v err=%v", statusOf(r), err))
		return nil
	}
	n := noteOf(r.Body)
	if n == nil {
		check(false, "夹具：解析新建笔记 "+title, string(r.Body))
	}
	return n
}

// newNoteWithMeta 创建一篇带 metadata 的笔记。
//
// 必须"先建后改"：**POST /api/notes 不接受 metadata 字段**（6.2 的 CreateNoteInput
// 只有 title / content / folderId / templateId / uid），_metadata 由 PUT 写入。
func newNoteWithMeta(f *fixture, title, content, meta string) *noteDTO {
	n := newNote(f, title, content)
	if n == nil {
		return nil
	}
	r, err := fput(f, "/api/notes/"+n.UID, fmt.Sprintf(
		`{"title":%q,"content":%q,"metadata":%s,"version":%d}`, title, content, meta, n.Version))
	if err != nil || r.Status != 200 {
		check(false, "夹具：写入 metadata "+title, fmt.Sprintf("status=%v err=%v", statusOf(r), err))
		return nil
	}
	out := noteOf(r.Body)
	if out != nil {
		n.Version = out.Version
	}
	return n
}

// moveTo 把笔记移进指定文件夹（本验证用文件夹隔离各场景，
// 否则"全局任务"会让精确计数断言互相污染）。
func moveTo(f *fixture, n *noteDTO, folderID int64) bool {
	if n == nil || folderID == 0 {
		return false
	}
	r, err := fput(f, "/api/notes/"+n.UID+"/move", fmt.Sprintf(`{"folderId":%d}`, folderID))
	if err != nil || r.Status != 200 {
		check(false, "夹具：移动笔记到隔离文件夹", fmt.Sprintf("status=%v err=%v", statusOf(r), err))
		return false
	}
	return true
}

func statusOf(r *resp) int {
	if r == nil {
		return 0
	}
	return r.Status
}

// saveNote 走乐观锁保存正文，成功后刷新本地 version。
func saveNote(f *fixture, n *noteDTO, content string) bool {
	r, err := fput(f, "/api/notes/"+n.UID, fmt.Sprintf(
		`{"title":%q,"content":%q,"version":%d}`, n.Title, content, n.Version))
	if err != nil || r.Status != 200 {
		return false
	}
	updated := noteOf(r.Body)
	if updated != nil {
		n.Version = updated.Version
		n.Content = content
	}
	return true
}

func newTag(f *fixture, name string) int64 {
	r, err := fpost(f, "/api/tags", fmt.Sprintf(`{"name":%q}`, name))
	if err != nil || r.Status != 201 {
		check(false, "夹具：新建标签 "+name, fmt.Sprintf("status=%v err=%v", statusOf(r), err))
		return 0
	}
	var v struct {
		Data struct {
			ID int64 `json:"id"`
		} `json:"data"`
	}
	_ = json.Unmarshal(r.Body, &v)
	return v.Data.ID
}

func setTags(f *fixture, uid string, ids ...int64) bool {
	arr := make([]string, len(ids))
	for i, id := range ids {
		arr[i] = fmt.Sprintf("%d", id)
	}
	body := fmt.Sprintf(`{"tagIds":[%s]}`, joinComma(arr))
	r, err := fput(f, "/api/notes/"+uid+"/tags", body)
	return err == nil && r.Status == 204
}

func newFolder(f *fixture, name string) int64 {
	r, err := fpost(f, "/api/folders", fmt.Sprintf(`{"name":%q}`, name))
	if err != nil || r.Status != 201 {
		check(false, "夹具：新建文件夹 "+name, fmt.Sprintf("status=%v err=%v", statusOf(r), err))
		return 0
	}
	var v struct {
		Data struct {
			ID int64 `json:"id"`
		} `json:"data"`
	}
	_ = json.Unmarshal(r.Body, &v)
	return v.Data.ID
}

func joinComma(in []string) string {
	out := ""
	for i, v := range in {
		if i > 0 {
			out += ","
		}
		out += v
	}
	return out
}

// ── 响应结构 ──────────────────────────────────────────────────────────

type taskItem struct {
	NoteUID    string `json:"noteUid"`
	NoteTitle  string `json:"noteTitle"`
	Text       string `json:"text"`
	Status     int    `json:"status"`
	LineNo     int    `json:"lineNo"`
	AnchorHash string `json:"anchorHash"`
}

type taskListResp struct {
	Data   []taskItem `json:"data"`
	Cursor *string    `json:"cursor"`
}

type kanbanColumn struct {
	Key   *string    `json:"key"`
	Label string     `json:"label"`
	Color *string    `json:"color"`
	Tasks []taskItem `json:"tasks"`
}

type kanbanResp struct {
	Groups      []kanbanColumn `json:"groups"`
	Truncated   bool           `json:"truncated"`
	TotalGroups int            `json:"totalGroups"`
	TotalTasks  int            `json:"totalTasks"`
	HiddenTasks int            `json:"hiddenTasks"`
}

func tasksOf(f *fixture, query string) (*taskListResp, *resp) {
	r, err := fget(f, "/api/tasks"+query)
	if err != nil {
		check(false, "请求 /api/tasks"+query, err.Error())
		return nil, nil
	}
	if r.Status != 200 {
		return nil, r
	}
	var out taskListResp
	if err := json.Unmarshal(r.Body, &out); err != nil {
		check(false, "解析 /api/tasks 响应", err.Error())
		return nil, r
	}
	return &out, r
}

func kanbanOf(f *fixture, query string) (*kanbanResp, *resp) {
	r, err := fget(f, "/api/tasks?view=kanban"+query)
	if err != nil {
		check(false, "请求看板 "+query, err.Error())
		return nil, nil
	}
	if r.Status != 200 {
		return nil, r
	}
	var out kanbanResp
	if err := json.Unmarshal(r.Body, &out); err != nil {
		check(false, "解析看板响应", err.Error())
		return nil, r
	}
	return &out, r
}

// ── A 组：任务解析与增量维护（5.7.1）──────────────────────────────────

func partA(f *fixture) {
	// A1：无序列表三种符号 + 有序列表两种写法，全部被提取
	n := newNote(f, "A-任务解析", ""+
		"- [ ] 任务一\n"+
		"* [ ] 任务二\n"+
		"+ [ ] 任务三\n"+
		"1. [ ] 任务四\n"+
		"2) [ ] 任务五\n")
	if n == nil {
		return
	}
	out, r := tasksOf(f, "?status=open")
	if out == nil {
		check(false, "A1 列表符覆盖", fmt.Sprintf("status=%v body=%s", statusOf(r), bodyOf(r)))
		return
	}
	got := textsOf(tasksOfNote(out.Data, n.UID))
	check(len(got) == 5, "A1 列表符覆盖（-/*/+/1./1) 共 5 条）",
		fmt.Sprintf("实得 %d: %v", len(got), got))

	// A2：代码块内的任务行**不提取**（正确行为）
	n2 := newNote(f, "A-代码块", ""+
		"- [ ] 真任务\n"+
		"```\n- [ ] 假任务\n```\n"+
		"行内 `- [ ] 也是假的` 不提取\n")
	if n2 != nil {
		out2, _ := tasksOf(f, "?status=open")
		has := map[string]bool{}
		for _, it := range out2.Data {
			if it.NoteUID == n2.UID {
				has[it.Text] = true
			}
		}
		check(has["真任务"] && !has["假任务"],
			"A2 代码块内的任务行不提取", fmt.Sprintf("命中=%v", has))
	}

	// A3：缩进任务行 —— text 不含缩进与列表符，line_no 为原始行号
	n3 := newNote(f, "A-缩进", "标题\n  - [ ] 缩进任务\n")
	if n3 != nil {
		out3, _ := tasksOf(f, "?status=open")
		for _, it := range out3.Data {
			if it.NoteUID == n3.UID {
				check(it.Text == "缩进任务" && it.LineNo == 2,
					"A3 缩进任务行：text 去缩进、line_no 取原始行号",
					fmt.Sprintf("text=%q lineNo=%d", it.Text, it.LineNo))
				break
			}
		}
	}

	// A4：[x] / [X] → status=1
	n4 := newNote(f, "A-完成态", "- [x] 已完成一\n- [X] 已完成二\n- [ ] 未完成\n")
	if n4 != nil {
		o, _ := tasksOf(f, "?status=done")
		cnt := 0
		for _, it := range o.Data {
			if it.NoteUID == n4.UID {
				cnt++
			}
		}
		check(cnt == 2, "A4 [x]/[X] 记为已完成", fmt.Sprintf("done=%d", cnt))
	}

	// A5：表格单元格内的 checkbox 不提取
	n5 := newNote(f, "A-表格", "| 列 | 列2 |\n|---|---|\n| [ ] 单元格 | x |\n")
	if n5 != nil {
		o, _ := tasksOf(f, "")
		cnt := 0
		for _, it := range o.Data {
			if it.NoteUID == n5.UID {
				cnt++
			}
		}
		check(cnt == 0, "A5 表格单元格内的 checkbox 不提取", fmt.Sprintf("命中=%d", cnt))
	}

	// A6：删除正文中的任务行 → tasks 相应消失（先删后插）
	if n != nil {
		if !saveNote(f, n, "- [ ] 任务一\n") {
			check(false, "A6 前置：保存笔记", "PUT 未返回 200")
			return
		}
		o, _ := tasksOf(f, "?status=open")
		cnt := 0
		for _, it := range o.Data {
			if it.NoteUID == n.UID {
				cnt++
			}
		}
		check(cnt == 1, "A6 删除任务行后 tasks 同步减少", fmt.Sprintf("剩余=%d", cnt))
	}

	// A7：归档笔记的任务一律不出现
	n7 := newNote(f, "A-归档", "- [ ] 归档任务\n")
	if n7 != nil {
		r7, _ := fput(f, "/api/notes/"+n7.UID+"/archive", `{"value":true}`)
		if r7.Status != 200 {
			check(false, "A7 前置：归档", fmt.Sprintf("status=%d", r7.Status))
		} else {
			o, _ := tasksOf(f, "")
			found := false
			for _, it := range o.Data {
				if it.NoteUID == n7.UID {
					found = true
				}
			}
			check(!found, "A7 归档笔记的任务一律排除（5.7 表格）", fmt.Sprintf("出现=%v", found))
		}
	}

	// A8：回收站笔记的任务不出现
	n8 := newNote(f, "A-回收站", "- [ ] 回收站任务\n")
	if n8 != nil {
		r8, _ := fput(f, "/api/notes/"+n8.UID+"/trash", `{}`)
		if r8.Status != 204 {
			check(false, "A8 前置：软删除", fmt.Sprintf("status=%d", r8.Status))
		} else {
			o, _ := tasksOf(f, "")
			found := false
			for _, it := range o.Data {
				if it.NoteUID == n8.UID {
					found = true
				}
			}
			check(!found, "A8 回收站笔记的任务不出现", fmt.Sprintf("出现=%v", found))
		}
	}

	// A9：status 过滤
	o, _ := tasksOf(f, "?status=done")
	allDone := true
	for _, it := range o.Data {
		if it.Status != 1 {
			allDone = false
		}
	}
	check(allDone && len(o.Data) > 0, "A9 status=done 只返回已完成",
		fmt.Sprintf("n=%d allDone=%v", len(o.Data), allDone))

	// A10：tagId / folderId 收窄
	tid := newTag(f, "A组标签")
	n10 := newNote(f, "A-收窄", "- [ ] 收窄任务\n")
	if n10 != nil && tid != 0 {
		if !setTags(f, n10.UID, tid) {
			check(false, "A10 前置：绑定标签", "SetTags 未返回 204")
		} else {
			o10, _ := tasksOf(f, fmt.Sprintf("?tagId=%d", tid))
			check(len(o10.Data) == 1 && o10.Data[0].NoteUID == n10.UID,
				"A10 tagId 收窄", fmt.Sprintf("n=%d", len(o10.Data)))
		}
	}
	fid := newFolder(f, "A组文件夹")
	if n10 != nil && fid != 0 {
		r10, _ := fput(f, "/api/notes/"+n10.UID+"/move", fmt.Sprintf(`{"folderId":%d}`, fid))
		if r10.Status != 200 {
			check(false, "A10 前置：移动文件夹", fmt.Sprintf("status=%d", r10.Status))
		} else {
			o10, _ := tasksOf(f, fmt.Sprintf("?folderId=%d", fid))
			check(len(o10.Data) == 1 && o10.Data[0].NoteUID == n10.UID,
				"A10 folderId 收窄", fmt.Sprintf("n=%d", len(o10.Data)))
		}
	}

	// A11：游标分页不重不漏（limit=1 逐页翻完）
	//
	// 用 folderId 把这篇单独隔离：排序键是 (updated_at, note_id, line_no)，
	// 全局翻页会把别的笔记的行混进来，页数断言就没有意义了。
	np := newNote(f, "A-分页", "- [ ] p1\n- [ ] p2\n- [ ] p3\n- [ ] p4\n- [ ] p5\n")
	fp := newFolder(f, "A组分页")
	if np != nil && fp != 0 && moveTo(f, np, fp) {
		seen := map[string]bool{}
		pages := 0
		dup := 0
		cursor := ""
		for i := 0; i < 20; i++ {
			q := fmt.Sprintf("?status=open&limit=1&folderId=%d", fp)
			if cursor != "" {
				q += "&cursor=" + cursor
			}
			o, rp := tasksOf(f, q)
			if o == nil {
				check(false, "A11 分页请求失败", fmt.Sprintf("status=%v body=%s", statusOf(rp), bodyOf(rp)))
				break
			}
			for _, it := range o.Data {
				if seen[it.Text] {
					dup++
				}
				seen[it.Text] = true
			}
			pages++
			if o.Cursor == nil || *o.Cursor == "" {
				break
			}
			cursor = *o.Cursor
		}
		check(len(seen) == 5 && dup == 0 && pages == 5,
			"A11 游标分页：5 条任务不重不漏（limit=1）",
			fmt.Sprintf("去重后=%d 重复=%d 页数=%d", len(seen), dup, pages))
	}
}

func textsOf(in []taskItem) []string {
	out := make([]string, 0, len(in))
	for _, it := range in {
		out = append(out, it.Text)
	}
	return out
}

// tasksOfNote 只留某篇笔记的任务行（A 组多数断言是"单篇"口径，
// 全局任务集会随后续夹具增长而污染断言）。
func tasksOfNote(in []taskItem, uid string) []taskItem {
	out := make([]taskItem, 0, len(in))
	for _, it := range in {
		if it.NoteUID == uid {
			out = append(out, it)
		}
	}
	return out
}

func bodyOf(r *resp) string {
	if r == nil {
		return ""
	}
	return string(r.Body)
}

// ── B 组：看板分组（5.7.1 / 6.5）──────────────────────────────────────

func partB(f *fixture) {
	// 每个场景独占一个文件夹并在查询里带 folderId：看板是"全部任务的视图"，
	// 不隔离的话 B1 的 3 条任务会被 B3 的 6 条污染，精确计数断言全部失真。

	// ── B1 / B4 / B10：标签分组的多归属与去重计数 ───────────────────
	fm := newFolder(f, "B组多标签")
	tA := newTag(f, "KB-multi-a")
	tB := newTag(f, "KB-multi-b")
	nm := newNote(f, "B-多标签", "- [ ] m1\n- [ ] m2\n- [ ] m3\n")
	if nm != nil && tA != 0 && tB != 0 && moveTo(f, nm, fm) {
		if !setTags(f, nm.UID, tA, tB) {
			check(false, "B1 前置：绑定两个标签", "SetTags 未返回 204")
		} else {
			k, r := kanbanOf(f, fmt.Sprintf("&groupBy=tag&folderId=%d", fm))
			if k == nil {
				check(false, "B1 看板请求", fmt.Sprintf("status=%v body=%s", statusOf(r), bodyOf(r)))
			} else {
				cntA, cntB := 0, 0
				for _, g := range k.Groups {
					if g.Key != nil && *g.Key == "KB-multi-a" {
						cntA = len(g.Tasks)
					}
					if g.Key != nil && *g.Key == "KB-multi-b" {
						cntB = len(g.Tasks)
					}
				}
				check(cntA == 3 && cntB == 3,
					"B1 多标签任务在每个标签列各出现一次",
					fmt.Sprintf("a=%d b=%d", cntA, cntB))
				check(k.TotalTasks == 3,
					"B10 totalTasks 按去重任务数统计（不按列累加）",
					fmt.Sprintf("totalTasks=%d（列累加会是 6）", k.TotalTasks))
				check(k.HiddenTasks == 0,
					"B4 hiddenTasks 在多归属下不为负（未截断时为 0）",
					fmt.Sprintf("hiddenTasks=%d", k.HiddenTasks))
			}
		}
	}

	// ── B2 / B3：未分类列恒存在且置于最右；列序按任务数降序 ──────────
	fo := newFolder(f, "B组列序")
	t1 := newTag(f, "KB-ord-a")
	t2 := newTag(f, "KB-ord-b")
	t3 := newTag(f, "KB-ord-c")
	n1 := newNote(f, "B-序1", "- [ ] a1\n- [ ] a2\n- [ ] a3\n")
	n2 := newNote(f, "B-序2", "- [ ] b1\n- [ ] b2\n")
	n3 := newNote(f, "B-序3", "- [ ] c1\n")
	if n1 != nil && n2 != nil && n3 != nil &&
		moveTo(f, n1, fo) && moveTo(f, n2, fo) && moveTo(f, n3, fo) {
		ok := setTags(f, n1.UID, t1) && setTags(f, n2.UID, t2) && setTags(f, n3.UID, t3)
		if !ok {
			check(false, "B3 前置：绑定标签", "SetTags 未返回 204")
		} else {
			k, r := kanbanOf(f, fmt.Sprintf("&groupBy=tag&folderId=%d", fo))
			if k == nil {
				check(false, "B3 看板请求", fmt.Sprintf("status=%v body=%s", statusOf(r), bodyOf(r)))
			} else {
				keyAt := func(i int) string {
					if i >= len(k.Groups) || k.Groups[i].Key == nil {
						return "<null>"
					}
					return *k.Groups[i].Key
				}
				check(keyAt(0) == "KB-ord-a" && keyAt(1) == "KB-ord-b" && keyAt(2) == "KB-ord-c",
					"B3 列顺序按组内任务数降序（3/2/1）",
					fmt.Sprintf("实得 %s / %s / %s / %s", keyAt(0), keyAt(1), keyAt(2), keyAt(3)))
				last := k.Groups[len(k.Groups)-1]
				check(last.Key == nil && last.Label == "未分类",
					"B2 未分类列恒存在且置于最右（key=null）",
					fmt.Sprintf("末列 key=%v label=%s", last.Key, last.Label))
			}
		}
	}

	// ── B5 / B6 / B7：metadata 属性分组 ─────────────────────────────
	//
	// 四篇笔记都带 pri，只有第 3 篇是数组、第 4 篇缺失 —— 这两种都要归入未分类。
	// 第 1 篇额外带 status=doing，供"按 status 分组"的断言使用。
	fmeta := newFolder(f, "B组meta")
	nMeta1 := newNoteWithMeta(f, "B-meta-doing", "- [ ] t1\n",
		`{"status":"doing","pri":"high"}`)
	nMeta2 := newNoteWithMeta(f, "B-meta-num", "- [ ] t2\n", `{"pri":5}`)
	nMeta3 := newNoteWithMeta(f, "B-meta-arr", "- [ ] t3\n", `{"pri":["a","b"]}`)
	nMeta4 := newNoteWithMeta(f, "B-meta-none", "- [ ] t4\n", `{}`)
	allMeta := []*noteDTO{nMeta1, nMeta2, nMeta3, nMeta4}
	movedAll := true
	for _, nn := range allMeta {
		if nn == nil {
			movedAll = false
			continue
		}
		if !moveTo(f, nn, fmeta) {
			movedAll = false
		}
	}
	if !movedAll {
		check(false, "B5 夹具：带 metadata 的笔记", "创建或移动失败")
	} else {
		k, r := kanbanOf(f, fmt.Sprintf("&groupBy=meta:pri&folderId=%d", fmeta))
		if k == nil {
			check(false, "B5 看板请求(meta)", fmt.Sprintf("status=%v body=%s", statusOf(r), bodyOf(r)))
		} else {
			hasKey := func(want string) bool {
				for _, g := range k.Groups {
					if g.Key != nil && *g.Key == want {
						return true
					}
				}
				return false
			}
			check(hasKey("5") && hasKey("high"),
				"B5 数值属性以字符串返回（key=\"5\"、key=\"high\"）",
				fmt.Sprintf("groups=%v", keyList(k.Groups)))
			untagged := 0
			for _, g := range k.Groups {
				if g.Key == nil {
					untagged = len(g.Tasks)
				}
			}
			// t3（数组值）与 t4（缺失）都应归入未分类
			check(untagged == 2,
				"B6/B7 数组值与缺失属性均归入未分类（IS NULL 恒拼）",
				fmt.Sprintf("未分类任务数=%d（应为 2）groups=%v", untagged, keyList(k.Groups)))
		}
		k2, r2 := kanbanOf(f, fmt.Sprintf("&groupBy=meta:status&folderId=%d", fmeta))
		if k2 == nil {
			check(false, "B5 看板请求(meta:status)",
				fmt.Sprintf("status=%v body=%s", statusOf(r2), bodyOf(r2)))
		} else {
			found := false
			for _, g := range k2.Groups {
				if g.Key != nil && *g.Key == "doing" {
					found = true
				}
			}
			check(found, "B5 按 metadata.status 分组",
				fmt.Sprintf("groups=%v", keyList(k2.Groups)))
		}
	}

	// ── B8：limitGroups 截断 → truncated / hiddenTasks ──────────────
	// 造 4 个分组、共 7 条任务，limitGroups=2 → 前两组覆盖 5 条，hidden = 2。
	fid := newFolder(f, "B组截断")
	tg1 := newTag(f, "KB-cut-a")
	tg2 := newTag(f, "KB-cut-b")
	tg3 := newTag(f, "KB-cut-c")
	tg4 := newTag(f, "KB-cut-d")
	nc1 := newNote(f, "B-切1", "- [ ] x1\n- [ ] x2\n- [ ] x3\n")
	nc2 := newNote(f, "B-切2", "- [ ] x4\n- [ ] x5\n")
	nc3 := newNote(f, "B-切3", "- [ ] x6\n")
	nc4 := newNote(f, "B-切4", "- [ ] x7\n")
	cutOK := nc1 != nil && nc2 != nil && nc3 != nil && nc4 != nil && fid != 0
	if cutOK {
		for _, nn := range []*noteDTO{nc1, nc2, nc3, nc4} {
			if !moveTo(f, nn, fid) {
				cutOK = false
			}
		}
	}
	if cutOK {
		ok := setTags(f, nc1.UID, tg1) && setTags(f, nc2.UID, tg2) &&
			setTags(f, nc3.UID, tg3) && setTags(f, nc4.UID, tg4)
		if !ok {
			check(false, "B8 前置：绑定标签", "SetTags 未返回 204")
		} else {
			k, r := kanbanOf(f, fmt.Sprintf("&groupBy=tag&limitGroups=2&folderId=%d", fid))
			if k == nil {
				check(false, "B8 看板请求", fmt.Sprintf("status=%v body=%s", statusOf(r), bodyOf(r)))
			} else {
				check(k.Truncated && k.TotalGroups == 4 && len(k.Groups) == 3,
					"B8 组数超限：truncated=true、totalGroups=4、渲染 2+未分类",
					fmt.Sprintf("truncated=%v totalGroups=%d cols=%d",
						k.Truncated, k.TotalGroups, len(k.Groups)))
				check(k.TotalTasks == 7 && k.HiddenTasks == 2,
					"B8 hiddenTasks = totalTasks − 进组的去重任务数（7−5=2）",
					fmt.Sprintf("totalTasks=%d hiddenTasks=%d", k.TotalTasks, k.HiddenTasks))
			}
		}
	}

	// ── B9 / B11：参数校验 ──────────────────────────────────────────
	rBad, _ := fget(f, "/api/tasks?view=kanban&groupBy=meta:bad-name")
	check(rBad.Status == 400 && codeOf(rBad.Body) == "INVALID_ARGUMENT",
		"B9 属性名非法（连字符）→ 400", fmt.Sprintf("status=%d code=%s", rBad.Status, codeOf(rBad.Body)))

	rBad2, _ := fget(f, "/api/tasks?view=kanban&limitGroups=51")
	check(rBad2.Status == 400, "B11 limitGroups > 50 → 400",
		fmt.Sprintf("status=%d", rBad2.Status))

	rBad3, _ := fget(f, "/api/tasks?status=maybe")
	check(rBad3.Status == 400, "B11 status 非法 → 400",
		fmt.Sprintf("status=%d", rBad3.Status))

	// ── B12：groupBy 缺省时回落库内 preferences.kanban_group_by（M2.6-R4）──
	//
	// 判别力来自 B5 那批夹具：它们**没有标签**，按 tag 分组会全部落进"未分类"；
	// 只有真的按 meta:pri 分组才会出现 key="high" / key="5"。因此这条断言若服务端
	// 把缺省值硬编码成 tag，必然红。
	if fmeta != 0 {
		rGB, _ := fput(f, "/api/preferences", `{"kanban_group_by":"meta:pri"}`)
		if rGB.Status != 200 {
			check(false, "B12 前置：写入 kanban_group_by",
				fmt.Sprintf("status=%d body=%s", rGB.Status, rGB.Body))
		} else {
			k, r := kanbanOf(f, fmt.Sprintf("&folderId=%d", fmeta))
			if k == nil {
				check(false, "B12 看板请求（不传 groupBy）",
					fmt.Sprintf("status=%v body=%s", statusOf(r), bodyOf(r)))
			} else {
				hasHigh := false
				for _, g := range k.Groups {
					if g.Key != nil && *g.Key == "high" {
						hasHigh = true
					}
				}
				check(hasHigh, "B12 groupBy 缺省 → 回落库内 preferences.kanban_group_by",
					fmt.Sprintf("groups=%v", keyList(k.Groups)))
			}
		}
		// 还原，避免影响后续组
		_, _ = fput(f, "/api/preferences", `{"kanban_group_by":"tag"}`)
	}

	// ── B13：view 取值白名单（M2.6-R7）──
	//
	// 原实现对任何非 "kanban" 的 view 静默按列表模式处理；拼写错误（view=kanba）
	// 会返回列表结构的数据而响应体看不出异常，前端按看板渲染即错乱。
	rView, _ := fget(f, "/api/tasks?view=kanba")
	check(rView.Status == 400 && codeOf(rView.Body) == "INVALID_ARGUMENT",
		"B13 view 取值非法 → 400 INVALID_ARGUMENT",
		fmt.Sprintf("status=%d code=%s", rView.Status, codeOf(rView.Body)))
	rView2, _ := fget(f, "/api/tasks?view=list")
	check(rView2.Status == 200, "B13 view=list 走列表模式 → 200",
		fmt.Sprintf("status=%d", rView2.Status))
}

func keyList(in []kanbanColumn) []string {
	out := make([]string, 0, len(in))
	for _, g := range in {
		if g.Key == nil {
			out = append(out, "<null>")
			continue
		}
		out = append(out, *g.Key)
	}
	return out
}

// ── C 组：拖拽改状态（5.7.2）──────────────────────────────────────────

func partC(f *fixture) {
	nc := newNote(f, "C-拖拽", "前言\n- [ ] 买菜\n- [ ] 看书\n")
	if nc == nil {
		return
	}
	o, _ := tasksOf(f, "?status=open")
	var target *taskItem
	for i := range o.Data {
		if o.Data[i].NoteUID == nc.UID && o.Data[i].Text == "买菜" {
			target = &o.Data[i]
			break
		}
	}
	if target == nil {
		check(false, "C 夹具：取到目标任务行", "未找到")
		return
	}

	// C1：正常改状态 → 200 + version 递增，正文被改写
	r, err := fput(f, "/api/notes/"+nc.UID+"/task-status", fmt.Sprintf(
		`{"lineNo":%d,"anchorHash":%q,"status":1,"version":%d}`,
		target.LineNo, target.AnchorHash, nc.Version))
	if err != nil {
		check(false, "C1 请求", err.Error())
		return
	}
	var ts struct {
		Data struct {
			Version   int    `json:"version"`
			UpdatedAt string `json:"updatedAt"`
		} `json:"data"`
	}
	if r.Status == 200 {
		_ = json.Unmarshal(r.Body, &ts)
		check(r.Status == 200 && ts.Data.Version == nc.Version+1,
			"C1 拖拽改状态 → 200 + version 递增",
			fmt.Sprintf("status=%d version %d→%d", r.Status, nc.Version, ts.Data.Version))
		nc.Version = ts.Data.Version
		gr, _ := fget(f, "/api/notes/"+nc.UID)
		body := ""
		if gr.Status == 200 {
			var v struct {
				Data struct {
					Content string `json:"content"`
				} `json:"data"`
			}
			_ = json.Unmarshal(gr.Body, &v)
			body = v.Data.Content
		}
		check(contains(body, "- [x] 买菜") && contains(body, "- [ ] 看书"),
			"C1 正文被改写且只动目标行", fmt.Sprintf("content=%q", body))
	} else {
		check(false, "C1 拖拽改状态 → 200", fmt.Sprintf("status=%d body=%s", r.Status, r.Body))
	}

	// C5：改完后再拉列表，状态已更新
	o2, _ := tasksOf(f, "?status=done")
	found := false
	for _, it := range o2.Data {
		if it.NoteUID == nc.UID && it.Text == "买菜" {
			found = true
		}
	}
	check(found, "C5 任务状态在列表中已更新", fmt.Sprintf("found=%v", found))

	// C2：行号漂移（在他处插入一行）但 anchor_hash 未变 → 第 2 级重定位成功
	cur := nc.Content
	drifted := "- [ ] 买菜\n" + cur // 在开头插一行，原文行号整体 +1
	if !saveNote(f, nc, drifted) {
		check(false, "C2 前置：制造行号漂移", "保存失败")
	} else {
		o3, _ := tasksOf(f, "?status=open")
		var old *taskItem
		for i := range o3.Data {
			if o3.Data[i].NoteUID == nc.UID && o3.Data[i].Text == "看书" {
				old = &o3.Data[i]
				break
			}
		}
		if old == nil {
			check(false, "C2 夹具：取到漂移后的任务行", "未找到")
		} else {
			// 故意传**漂移前**的行号（old.LineNo - 1），anchor_hash 是对的
			r2, _ := fput(f, "/api/notes/"+nc.UID+"/task-status", fmt.Sprintf(
				`{"lineNo":%d,"anchorHash":%q,"status":1,"version":%d}`,
				old.LineNo-1, old.AnchorHash, nc.Version))
			check(r2.Status == 200,
				"C2 行号漂移但内容未变 → 按 anchor_hash 重定位成功",
				fmt.Sprintf("status=%d body=%s", r2.Status, r2.Body))
			if r2.Status == 200 {
				var t2 struct {
					Data struct {
						Version int `json:"version"`
					} `json:"data"`
				}
				_ = json.Unmarshal(r2.Body, &t2)
				nc.Version = t2.Data.Version
			}
		}
	}

	// C3：anchor_hash 对不上 → 409 TASK_LINE_MOVED + server.tasks
	r3, _ := fput(f, "/api/notes/"+nc.UID+"/task-status", fmt.Sprintf(
		`{"lineNo":1,"anchorHash":"deadbeef","status":1,"version":%d}`, nc.Version))
	var moved struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
		Server struct {
			Tasks []taskItem `json:"tasks"`
		} `json:"server"`
	}
	_ = json.Unmarshal(r3.Body, &moved)
	check(r3.Status == 409 && moved.Error.Code == "TASK_LINE_MOVED" && len(moved.Server.Tasks) > 0,
		"C3 定位不到 → 409 TASK_LINE_MOVED + 当前任务列表",
		fmt.Sprintf("status=%d code=%s tasks=%d", r3.Status, moved.Error.Code, len(moved.Server.Tasks)))

	// C4：version 不匹配 → 409 VERSION_CONFLICT + server
	r4, _ := fput(f, "/api/notes/"+nc.UID+"/task-status",
		`{"lineNo":1,"anchorHash":"deadbeef","status":1,"version":99999}`)
	check(r4.Status == 409 && codeOf(r4.Body) == "VERSION_CONFLICT",
		"C4 乐观锁冲突 → 409 VERSION_CONFLICT",
		fmt.Sprintf("status=%d code=%s", r4.Status, codeOf(r4.Body)))

	// C6：参数校验
	r5, _ := fput(f, "/api/notes/"+nc.UID+"/task-status",
		fmt.Sprintf(`{"lineNo":0,"anchorHash":"x","status":1,"version":%d}`, nc.Version))
	check(r5.Status == 400, "C6 lineNo=0 → 400", fmt.Sprintf("status=%d", r5.Status))
	r6, _ := fput(f, "/api/notes/"+nc.UID+"/task-status",
		fmt.Sprintf(`{"lineNo":1,"anchorHash":"x","status":7,"version":%d}`, nc.Version))
	check(r6.Status == 400, "C6 status=7 → 400", fmt.Sprintf("status=%d", r6.Status))
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

// ── D 组：每日笔记（5.15.4）───────────────────────────────────────────

func partD(f *fixture) {
	// D1：首次 201，再次 200 且是同一篇
	r1, _ := fpost(f, "/api/daily-notes/today", "")
	n1 := noteOf(r1.Body)
	if r1.Status != 201 || n1 == nil {
		check(false, "D1 首次 POST /today → 201", fmt.Sprintf("status=%d body=%s", r1.Status, r1.Body))
		return
	}
	check(true, "D1 首次 POST /daily-notes/today → 201", "")
	r2, _ := fpost(f, "/api/daily-notes/today", "")
	n2 := noteOf(r2.Body)
	check(r2.Status == 200 && n2 != nil && n2.UID == n1.UID,
		"D1 再次 POST /today → 200 且同一篇（幂等）",
		fmt.Sprintf("status=%d sameUID=%v", r2.Status, n2 != nil && n2.UID == n1.UID))

	// D3：新建的每日笔记正文与标题均为空
	check(n1 != nil && n1.Content == "" && n1.Title == "",
		"D3 新建的每日笔记正文与标题均为空（不预填）",
		fmt.Sprintf("title=%q content=%q", n1.Title, n1.Content))

	// D2：指定日期，已存在 200 / 不存在 201
	day := "2020-03-05"
	r3, _ := fpost(f, "/api/daily-notes/"+day, "")
	n3 := noteOf(r3.Body)
	check(r3.Status == 201 && n3 != nil,
		"D2 POST /:date 不存在 → 201", fmt.Sprintf("status=%d", r3.Status))
	r4, _ := fpost(f, "/api/daily-notes/"+day, "")
	n4 := noteOf(r4.Body)
	check(r4.Status == 200 && n4 != nil && n3 != nil && n4.UID == n3.UID,
		"D2 POST /:date 已存在 → 200 且同一篇",
		fmt.Sprintf("status=%d sameUID=%v", r4.Status, n4 != nil && n3 != nil && n4.UID == n3.UID))

	// D4：日期非法 → 400
	r5, _ := fpost(f, "/api/daily-notes/2020-02-30", "")
	check(r5.Status == 400, "D4 日期不合法（2 月 30 日）→ 400",
		fmt.Sprintf("status=%d", r5.Status))
	r5b, _ := fpost(f, "/api/daily-notes/not-a-date", "")
	check(r5b.Status == 400, "D4 日期格式非法 → 400", fmt.Sprintf("status=%d", r5b.Status))

	// D5：映射指向的笔记进回收站 → 再次 POST 返回 201 且是新的一篇
	//     （不返回回收站里那篇）
	if n3 != nil {
		// PUT /:uid/trash 返回 **204**（6.2 已由 m22 固化），不是 200。
		rt, _ := fput(f, "/api/notes/"+n3.UID+"/trash", `{}`)
		if rt.Status != 204 {
			check(false, "D5 前置：软删除每日笔记", fmt.Sprintf("status=%d", rt.Status))
		} else {
			r6, _ := fpost(f, "/api/daily-notes/"+day, "")
			n6 := noteOf(r6.Body)
			check(r6.Status == 201 && n6 != nil && n6.UID != n3.UID,
				"D5 映射指向回收站笔记 → 201 且新建（不返回回收站那篇）",
				fmt.Sprintf("status=%d sameUID=%v", r6.Status, n6 != nil && n6.UID == n3.UID))
		}
	}

	// D6：范围查询
	r7, _ := fget(f, "/api/daily-notes?from=2020-03-01&to=2020-03-31")
	if r7.Status != 200 {
		check(false, "D6 范围查询", fmt.Sprintf("status=%d body=%s", r7.Status, r7.Body))
	} else {
		var out struct {
			Data []struct {
				Date string `json:"date"`
				UID  string `json:"uid"`
			} `json:"data"`
		}
		_ = json.Unmarshal(r7.Body, &out)
		hit := false
		for _, it := range out.Data {
			if it.Date == day {
				hit = true
			}
		}
		check(hit, "D6 GET /daily-notes?from=&to= 命中该日期",
			fmt.Sprintf("n=%d", len(out.Data)))
	}

	// D7：from/to 非法 → 400
	r8, _ := fget(f, "/api/daily-notes?from=20200301&to=2020-03-31")
	check(r8.Status == 400, "D7 from 格式非法 → 400", fmt.Sprintf("status=%d", r8.Status))
	r9, _ := fget(f, "/api/daily-notes?from=2020-03-31&to=2020-03-01")
	check(r9.Status == 400, "D7 from 晚于 to → 400", fmt.Sprintf("status=%d", r9.Status))
}

// ── E 组：写作统计（5.8.2 / 5.8.4）────────────────────────────────────

type todayResp struct {
	Data struct {
		Date         string  `json:"date"`
		WordsAdded   int     `json:"wordsAdded"`
		NotesTouched int     `json:"notesTouched"`
		Edits        int     `json:"edits"`
		Goal         int     `json:"goal"`
		Progress     float64 `json:"progress"`
	} `json:"data"`
}

func todayOf(f *fixture) *todayResp {
	r, err := fget(f, "/api/stats/today")
	if err != nil || r.Status != 200 {
		check(false, "请求 /api/stats/today", fmt.Sprintf("status=%v err=%v", statusOf(r), err))
		return nil
	}
	var out todayResp
	_ = json.Unmarshal(r.Body, &out)
	return &out
}

func partE(f *fixture) {
	base := todayOf(f)
	if base == nil {
		return
	}

	// E1：words_added 只累计正增量，删除内容不倒扣
	ne := newNote(f, "E-统计", "aaaa")
	if ne == nil {
		return
	}
	after1 := todayOf(f)
	check(after1.Data.WordsAdded == base.Data.WordsAdded+4,
		"E1 新建计入全篇码点数（+4）",
		fmt.Sprintf("%d → %d", base.Data.WordsAdded, after1.Data.WordsAdded))

	if !saveNote(f, ne, "aaaaaa") {
		check(false, "E1 前置：保存", "PUT 未返回 200")
		return
	}
	after2 := todayOf(f)
	check(after2.Data.WordsAdded == after1.Data.WordsAdded+2,
		"E1 增量 +2（6−4）",
		fmt.Sprintf("%d → %d", after1.Data.WordsAdded, after2.Data.WordsAdded))

	if !saveNote(f, ne, "aa") {
		check(false, "E1 前置：保存（缩短）", "PUT 未返回 200")
		return
	}
	after3 := todayOf(f)
	check(after3.Data.WordsAdded == after2.Data.WordsAdded,
		"E1 删除内容不倒扣（words_added 不变）",
		fmt.Sprintf("%d → %d", after2.Data.WordsAdded, after3.Data.WordsAdded))

	// E2：notes_touched 同日重复修改同一笔记只计一次
	check(after3.Data.NotesTouched == after1.Data.NotesTouched,
		"E2 同日重复修改同一笔记只计一次",
		fmt.Sprintf("%d → %d", after1.Data.NotesTouched, after3.Data.NotesTouched))

	// E3：edits 每次保存 +1
	check(after3.Data.Edits == base.Data.Edits+3,
		"E3 edits 每次保存 +1（新建 + 两次修改）",
		fmt.Sprintf("%d → %d", base.Data.Edits, after3.Data.Edits))

	// E2b：**重启进程后**再改同一笔记，notes_touched 仍不重复计数。
	//      这条是 5.8.2 验收 B②的原文要求，只在同一进程里测等于没测 ——
	//      判定靠 daily_touched_notes 表而非内存，重启才能证明。
	f2, close2, err := reopen(f)
	if err != nil {
		check(false, "E2b 重启服务", err.Error())
	} else {
		defer close2()
		before := todayOf(f2)
		// 用新进程再改一次同一篇
		r, err := fget(f2, "/api/notes/"+ne.UID)
		if err != nil || r.Status != 200 {
			check(false, "E2b 读取笔记", fmt.Sprintf("status=%v", statusOf(r)))
		} else {
			cur := noteOf(r.Body)
			if cur == nil {
				check(false, "E2b 解析笔记", string(r.Body))
			} else {
				rPut, _ := fput(f2, "/api/notes/"+ne.UID, fmt.Sprintf(
					`{"title":%q,"content":%q,"version":%d}`, cur.Title, "aabb", cur.Version))
				if rPut.Status != 200 {
					check(false, "E2b 重启后保存", fmt.Sprintf("status=%d", rPut.Status))
				} else {
					after := todayOf(f2)
					check(after.Data.NotesTouched == before.Data.NotesTouched,
						"E2b 重启进程后再改同一笔记仍不重复计数",
						fmt.Sprintf("重启前=%d 重启后=%d",
							before.Data.NotesTouched, after.Data.NotesTouched))
				}
			}
		}
	}

	// E4：热图按月聚合（夹具：直接写两行历史 daily_stats）
	ctx := context.Background()
	for _, d := range []string{"2020-01-02", "2020-01-05"} {
		if _, err := f.db.ExecContext(ctx,
			`INSERT OR REPLACE INTO daily_stats(date, words_added, notes_touched, edits)
			 VALUES(?, 111, 2, 3)`, d); err != nil {
			check(false, "E4 夹具：写入历史统计", err.Error())
			return
		}
	}
	r, _ := fget(f, "/api/stats/heatmap?from=2020-01-01&to=2020-01-31")
	if r.Status != 200 {
		check(false, "E4 热图请求", fmt.Sprintf("status=%d body=%s", r.Status, r.Body))
	} else {
		var out struct {
			Data []struct {
				Date         string `json:"date"`
				WordsAdded   int    `json:"wordsAdded"`
				NotesTouched int    `json:"notesTouched"`
			} `json:"data"`
		}
		_ = json.Unmarshal(r.Body, &out)
		hit := map[string]int{}
		for _, it := range out.Data {
			hit[it.Date] = it.WordsAdded
		}
		check(len(out.Data) == 2 && hit["2020-01-02"] == 111 && hit["2020-01-05"] == 111,
			"E4 热图按月聚合（数据源固定为 daily_stats）",
			fmt.Sprintf("n=%d hit=%v", len(out.Data), hit))
	}
	rOut, _ := fget(f, "/api/stats/heatmap?from=2020-01-01&to=2020-01-03")
	if rOut.Status == 200 {
		var out struct {
			Data []struct {
				Date string `json:"date"`
			} `json:"data"`
		}
		_ = json.Unmarshal(rOut.Body, &out)
		check(len(out.Data) == 1 && out.Data[0].Date == "2020-01-02",
			"E4 热图按范围裁剪", fmt.Sprintf("n=%d", len(out.Data)))
	}
	rBad, _ := fget(f, "/api/stats/heatmap?from=x&to=2020-01-31")
	check(rBad.Status == 400, "E4 热图 from 非法 → 400", fmt.Sprintf("status=%d", rBad.Status))

	// E5：写作目标进度
	rGoal, _ := fput(f, "/api/preferences", `{"daily_word_goal":1000}`)
	if rGoal.Status != 200 {
		check(false, "E5 前置：设置写作目标", fmt.Sprintf("status=%d body=%s", rGoal.Status, rGoal.Body))
	} else {
		st := todayOf(f)
		want := float64(st.Data.WordsAdded) / 1000.0
		check(st.Data.Goal == 1000 && approx(st.Data.Progress, want),
			"E5 目标进度 = words_added / daily_word_goal",
			fmt.Sprintf("goal=%d progress=%v want=%v", st.Data.Goal, st.Data.Progress, want))
	}

	// E6：时区口径（5.8.1）—— UTC+14 与 UTC-11 相差 25 小时，任意时刻日期必不同
	rTz1, _ := fput(f, "/api/preferences", `{"timezone":"Pacific/Kiritimati"}`)
	d1 := ""
	if rTz1.Status == 200 {
		d1 = todayOf(f).Data.Date
	}
	rTz2, _ := fput(f, "/api/preferences", `{"timezone":"Pacific/Midway"}`)
	d2 := ""
	if rTz2.Status == 200 {
		d2 = todayOf(f).Data.Date
	}
	check(d1 != "" && d2 != "" && d1 != d2,
		"E6 时区口径：UTC+14 与 UTC-11 算出的日期不同",
		fmt.Sprintf("kiritimati=%s midway=%s", d1, d2))

	// E7：非法时区 → 400
	rTzBad, _ := fput(f, "/api/preferences", `{"timezone":"Not/AZone"}`)
	check(rTzBad.Status == 400, "E7 非法时区 → 400", fmt.Sprintf("status=%d", rTzBad.Status))
	// 还原，避免影响后续
	_, _ = fput(f, "/api/preferences", `{"timezone":"Asia/Shanghai"}`)

	// E8：热图范围上界（M2.6-R6 / 9.3 禁止清单第 3 条）
	// 与 GET /api/daily-notes 的 366 天同口径；没有上界时 from=0000-01-01 会把
	// daily_stats 全表拉出来。
	rWide, _ := fget(f, "/api/stats/heatmap?from=2019-01-01&to=2021-01-01")
	check(rWide.Status == 400, "E8 热图范围超过 366 天 → 400",
		fmt.Sprintf("status=%d", rWide.Status))
}

func approx(a, b float64) bool {
	d := a - b
	if d < 0 {
		d = -d
	}
	return d < 1e-9
}

// reopen 在**同一数据目录**上重新起一个服务，模拟进程重启。
//
// 这是 E2b 的关键：内存状态（若实现依赖内存）会随之清空，而库里的
// daily_touched_notes 不会。JWT 密钥文件在同一个数据目录里，故沿用原 token。
func reopen(f *fixture) (*fixture, func(), error) {
	ctx := context.Background()
	store, err := db.OpenWithMigrations(ctx, f.dir)
	if err != nil {
		return nil, nil, err
	}
	cfg, err := config.Load("", f.dir)
	if err != nil {
		_ = store.Close()
		return nil, nil, err
	}
	nf, closeFn, err := serveOn(store.DB, cfg, f.dist)
	if err != nil {
		_ = store.Close()
		return nil, nil, err
	}
	nf.dir = f.dir
	return nf, func() { closeFn(); _ = store.Close() }, nil
}

// ── F 组：偏好白名单（5.16）───────────────────────────────────────────

func partF(f *fixture) {
	// F1：只下发白名单内 key，不含运维参数
	r, _ := fget(f, "/api/preferences")
	if r.Status != 200 {
		check(false, "F1 读取偏好", fmt.Sprintf("status=%d", r.Status))
		return
	}
	var out struct {
		Data map[string]interface{} `json:"data"`
	}
	_ = json.Unmarshal(r.Body, &out)
	// F1：GET 必须下发 5.16 那张表的**全部 16 项**，且不得下发白名单外的内部项。
	// 【审查修正 M2.6-F4】初版断言写成"不含 backup_dir"，那是把初版 10 项白名单的
	// 实现当成标准来断言 —— 5.16 的表里 backup_dir 就在白名单内，缺它属于实现漏项，
	// 断言反而把漏项固化成了"期望"。此处按 5.16 全表 16 项断言。
	want := []string{
		"theme", "list_view_mode", "kanban_group_by", "keybindings",
		"typewriter_mode", "editor_font_size", "daily_word_goal", "timezone",
		"history_enabled", "history_retain_days", "history_max_versions",
		"history_dedup_minutes", "trash_retain_days", "attachment_retain_days",
		"backup_enabled", "backup_interval_hours", "backup_retain_count", "backup_dir",
	}
	var missing []string
	for _, k := range want {
		if _, ok := out.Data[k]; !ok {
			missing = append(missing, k)
		}
	}
	check(len(missing) == 0, "F1 下发 5.16 白名单全部 18 项",
		fmt.Sprintf("缺 %v（实际 %d 项）", missing, len(out.Data)))
	_, hasInbox := out.Data["inbox_folder_id"]
	_, hasStatsRetain := out.Data["daily_stats_retain_days"]
	check(!hasInbox && !hasStatsRetain,
		"F1 不下发白名单外的内部项（inbox_folder_id 等）",
		fmt.Sprintf("hasInbox=%v hasStatsRetain=%v", hasInbox, hasStatsRetain))

	// F2：白名单内写入成功
	r2, _ := fput(f, "/api/preferences", `{"theme":"dark","editor_font_size":18}`)
	if r2.Status != 200 {
		check(false, "F2 写入偏好", fmt.Sprintf("status=%d body=%s", r2.Status, r2.Body))
	} else {
		var v struct {
			Data map[string]interface{} `json:"data"`
		}
		_ = json.Unmarshal(r2.Body, &v)
		check(v.Data["theme"] == "dark" && v.Data["editor_font_size"] == float64(18),
			"F2 白名单内写入成功且类型化返回",
			fmt.Sprintf("theme=%v fontSize=%v", v.Data["theme"], v.Data["editor_font_size"]))
	}

	// F3：白名单外 → 400
	//
	// 【审查修正 M2.6-F4】初版用 `{"backup_dir":"/tmp/evil"}` 当"白名单外"的样例，
	// 而 5.16 的表里 backup_dir **在白名单内** —— 那个断言是在拿实现的漏项当标准，
	// 补齐白名单后它必然翻绿为红。改用 5.16 明写"不可通过 API 修改"的
	// `inbox_folder_id`，以及一个纯造的 key。
	r3, _ := fput(f, "/api/preferences", `{"inbox_folder_id":1}`)
	check(r3.Status == 400 && codeOf(r3.Body) == "INVALID_ARGUMENT",
		"F3 白名单外 key（inbox_folder_id）→ 400 INVALID_ARGUMENT",
		fmt.Sprintf("status=%d code=%s", r3.Status, codeOf(r3.Body)))
	r3b, _ := fput(f, "/api/preferences", `{"totally_made_up":"x"}`)
	check(r3b.Status == 400, "F3 白名单外 key（任意 key）→ 400",
		fmt.Sprintf("status=%d", r3b.Status))

	// F4：非法枚举值 → 400
	r4, _ := fput(f, "/api/preferences", `{"theme":"neon"}`)
	check(r4.Status == 400, "F4 非法枚举值 → 400", fmt.Sprintf("status=%d", r4.Status))

	// F5：keybindings 未知动作名 → 400
	r5, _ := fput(f, "/api/preferences", `{"keybindings":{"teleport":"Ctrl+T"}}`)
	check(r5.Status == 400, "F5 未知快捷键动作名 → 400", fmt.Sprintf("status=%d", r5.Status))

	// F6：键位冲突 → 400（5.13.1"保存时校验并拒绝"）
	r6, _ := fput(f, "/api/preferences",
		`{"keybindings":{"save":"Ctrl+S","search":"Ctrl+S"}}`)
	check(r6.Status == 400, "F6 键位冲突 → 400", fmt.Sprintf("status=%d", r6.Status))

	// F6b：合法 keybindings → 200
	r6b, _ := fput(f, "/api/preferences",
		`{"keybindings":{"save":"Ctrl+S","search":"Ctrl+K"}}`)
	check(r6b.Status == 200, "F6b 合法快捷键 → 200", fmt.Sprintf("status=%d body=%s", r6b.Status, r6b.Body))

	// F7：数值越界 → 400
	r7, _ := fput(f, "/api/preferences", `{"daily_word_goal":200000}`)
	check(r7.Status == 400, "F7 daily_word_goal 越界 → 400", fmt.Sprintf("status=%d", r7.Status))
	r8, _ := fput(f, "/api/preferences", `{"history_retain_days":0}`)
	check(r8.Status == 400, "F7 history_retain_days=0 → 400", fmt.Sprintf("status=%d", r8.Status))

	// F8：kanban_group_by 校验（5.16 与 6.5 同源）
	r9, _ := fput(f, "/api/preferences", `{"kanban_group_by":"meta:bad-name"}`)
	check(r9.Status == 400, "F8 kanban_group_by 非法属性名 → 400", fmt.Sprintf("status=%d", r9.Status))
	r10, _ := fput(f, "/api/preferences", `{"kanban_group_by":"meta:priority"}`)
	check(r10.Status == 200, "F8 kanban_group_by=meta:priority → 200", fmt.Sprintf("status=%d", r10.Status))
	_, _ = fput(f, "/api/preferences", `{"kanban_group_by":"tag"}`)

	// F9：5.16 白名单**全部 18 项**都可写（M2.6-F4 补齐的那 8 项必须真的能写，
	// 否则"补齐"只是把 key 放进 map、校验器没接上，仍然是个假象）
	for _, kv := range []string{
		`{"history_max_versions":50}`, `{"history_dedup_minutes":15}`,
		`{"trash_retain_days":30}`, `{"attachment_retain_days":30}`,
		`{"backup_enabled":true}`, `{"backup_interval_hours":24}`,
		`{"backup_retain_count":7}`, `{"backup_dir":"{DATA_DIR}/backups"}`,
	} {
		rr, _ := fput(f, "/api/preferences", kv)
		check(rr.Status == 200, "F9 白名单项可写 "+kv,
			fmt.Sprintf("status=%d body=%s", rr.Status, rr.Body))
	}

	// F10：backup_dir 的路径白名单（5.12.1 + M2.6-F5）
	// `{DATA_DIR}/../evil` 经 Clean 变成 `evil` —— 一个**相对路径**，备份会静默
	// 落到进程 cwd 下。字面规则"Clean 后不含 .."拦不住它，靠"必须绝对或以
	// {DATA_DIR} 开头"这条拦。
	r11, _ := fput(f, "/api/preferences", `{"backup_dir":"{DATA_DIR}/../evil"}`)
	check(r11.Status == 400, "F10 backup_dir 穿越成相对路径 → 400", fmt.Sprintf("status=%d", r11.Status))
	r11b, _ := fput(f, "/api/preferences", `{"backup_dir":"a/../../b"}`)
	check(r11b.Status == 400, "F10 backup_dir 残留 .. 段 → 400", fmt.Sprintf("status=%d", r11b.Status))
	// `..hidden` 是**合法**的目录名，不是 `..` 段，不能被 substring 判断误杀
	r12, _ := fput(f, "/api/preferences", `{"backup_dir":"{DATA_DIR}/..hidden"}`)
	check(r12.Status == 200, "F10 backup_dir 的 ..hidden 是合法目录名 → 200",
		fmt.Sprintf("status=%d body=%s", r12.Status, r12.Body))
	// 越界
	r13, _ := fput(f, "/api/preferences", `{"history_max_versions":201}`)
	check(r13.Status == 400, "F11 数值越界（history_max_versions=201）→ 400", fmt.Sprintf("status=%d", r13.Status))
}

// ── G 组：查询计划（5.7.1「M2 必须 EXPLAIN QUERY PLAN 验证」）──────────
//
// 这一组是**黑盒测不出来**的：HTTP 响应里看不出驱动表是 notes 还是 tasks，也看不出
// 有没有临时排序。5.7.1 原文：驱动表应为 notes（按 idx_notes_updated 扫描）再回
// tasks；**二选一，不得两条索引并存靠优化器猜**。
// 因此本组直接读执行计划，并**把计划全文打印出来留档**（不是只判真假）。
//
// 三个"不允许虚假 pass"的设计点：
//  1. SQL 来源：调 services.TaskListSQL 取**生产那条**，不在这里另抄一份 —— 另抄必然
//     漂移，一旦漂移测的就不是实际执行的查询；
//  2. 语料规模：本组在**独立临时库**上现造 2,000 篇 × 3 条任务再 EXPLAIN。
//     不能拿 A–F 组那个十几篇的夹具库来判计划 —— SQLite 在没有 sqlite_stat1 时按
//     默认估计选计划，小库上的选择与生产规模下的选择不是一回事（实测确实不同）；
//  3. 断言钉住**索引名**而不只是"用了某个索引"，这样"两条索引并存"一发生就会红。
func partG(f *fixture) {
	ctx := context.Background()

	dir, err := os.MkdirTemp("", "gnote-m26-plan-*")
	if err != nil {
		check(false, "G0 建立计划用临时目录", err.Error())
		return
	}
	defer func() { _ = os.RemoveAll(dir) }()
	store, err := db.OpenWithMigrations(ctx, dir)
	if err != nil {
		check(false, "G0 打开计划用库", err.Error())
		return
	}
	defer func() { _ = store.Close() }()
	if err := seedTaskCorpus(ctx, store); err != nil {
		check(false, "G0 造计划用语料", err.Error())
		return
	}

	// 游标必须是合法值：TaskListSQL 内部会解码，非法游标会直接报错而测不到计划。
	cur, err := services.EncodeCursor([]interface{}{"2026-03-01T00:00:00Z", int64(1500), int64(1)})
	if err != nil {
		check(false, "G0 构造游标", err.Error())
		return
	}
	open := 0
	fid, tid := int64(1), int64(1)
	cases := []struct {
		name string
		p    services.TaskListParams
	}{
		{"首页·无过滤", services.TaskListParams{Limit: 200}},
		{"首页·status=open", services.TaskListParams{Status: &open, Limit: 200}},
		{"游标页·无过滤", services.TaskListParams{Limit: 200, Cursor: cur}},
		{"游标页·status=open", services.TaskListParams{Status: &open, Limit: 200, Cursor: cur}},
		{"首页·folder 筛选", services.TaskListParams{FolderID: &fid, Limit: 200}},
		{"首页·tag 筛选", services.TaskListParams{TagID: &tid, Limit: 200}},
	}

	for _, cs := range cases {
		q, args, ae := services.TaskListSQL(cs.p)
		if ae != nil {
			check(false, "G0 "+cs.name+" 取生产 SQL", ae.Message)
			continue
		}
		lines, err := planLines(ctx, store.DB, q, args...)
		if err != nil {
			check(false, "G0 "+cs.name+" EXPLAIN QUERY PLAN", err.Error())
			continue
		}
		plan := strings.Join(lines, " ｜ ")
		up := strings.ToUpper(plan)
		fmt.Printf("    ── %s\n", cs.name)
		for _, l := range lines {
			fmt.Printf("       %s\n", l)
		}
		// G1：不得临时排序（把整个连接结果排序会直接吃掉 1.1 的 P95 预算）
		check(!strings.Contains(up, "TEMP B-TREE"),
			"G1 "+cs.name+"：无临时排序", plan)
		// G2：驱动表是 notes，不是 tasks（"SCAN T" 同时覆盖 "SCAN t" 与 "SCAN tasks"）
		check(!strings.Contains(up, "SCAN T") &&
			(strings.Contains(up, "SEARCH N USING") || strings.Contains(up, "SCAN N USING")),
			"G2 "+cs.name+"：驱动表是 notes（tasks 未被全表扫描）", plan)
		// G3：钉住索引名 —— 只要 idx_tasks_status 复活、或优化器改挑别的索引，这里就红
		check(strings.Contains(up, "SEARCH T USING INDEX IDX_TASKS_NOTE_LINE"),
			"G3 "+cs.name+"：tasks 经 idx_tasks_note_line 回表", plan)
		// G4：notes 侧走有序索引（idx_notes_updated / idx_notes_folder），且不能是裸 SCAN
		check(strings.Contains(up, "IDX_NOTES_UPDATED") || strings.Contains(up, "IDX_NOTES_FOLDER"),
			"G4 "+cs.name+"：notes 命中 idx_notes_updated / idx_notes_folder", plan)
	}

	// G5：5.7.1「不得两条索引并存靠优化器猜」—— 旧的两条 tasks 索引必须已不存在
	var dup int
	if err := store.DB.QueryRowContext(ctx,
		`SELECT count(*) FROM sqlite_master WHERE type='index'
		   AND name IN ('idx_tasks_status','idx_tasks_note')`).Scan(&dup); err != nil {
		check(false, "G5 检查冗余 tasks 索引", err.Error())
	} else {
		check(dup == 0, "G5 tasks 上不存在被取代的旧索引（二选一）",
			fmt.Sprintf("残留 %d 条", dup))
	}
}

// seedTaskCorpus 造 2,000 篇 × 3 条任务的语料。
//
// 直接 INSERT 而不是走"保存笔记→解析任务"的完整路径：本组只关心优化器在**真实行数
// 量级**下选什么计划，行数来自哪里不影响计划。走完整路径要多花几十秒且毫无收益。
func seedTaskCorpus(ctx context.Context, store *db.Store) error {
	const (
		noteN  = 2000
		taskN  = 3
		nowISO = "2026-10-10T00:00:00Z"
	)
	return db.WithWriteTx(ctx, store.TaskDB, func(conn *sql.Conn) error {
		ns, err := conn.PrepareContext(ctx,
			`INSERT INTO notes(uid, title, content, aliases, metadata, created_at, updated_at)
			 VALUES(?,?,?,?,?,?,?)`)
		if err != nil {
			return err
		}
		defer func() { _ = ns.Close() }()
		ts, err := conn.PrepareContext(ctx,
			`INSERT INTO tasks(note_id, line_no, text, status, anchor_hash, updated_at)
			 VALUES(?,?,?,?,?,?)`)
		if err != nil {
			return err
		}
		defer func() { _ = ts.Close() }()
		base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		for i := 0; i < noteN; i++ {
			upd := base.Add(time.Duration(i) * time.Minute).Format("2006-01-02T15:04:05Z")
			res, err := ns.ExecContext(ctx, fmt.Sprintf("plan-uid-%06d", i), "t", "x", "", "{}", upd, upd)
			if err != nil {
				return err
			}
			id, err := res.LastInsertId()
			if err != nil {
				return err
			}
			for k := 0; k < taskN; k++ {
				if _, err := ts.ExecContext(ctx, id, k+1,
					fmt.Sprintf("task-%d-%d", i, k), k%2,
					fmt.Sprintf("h%06d", i*10+k), nowISO); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// planLines 跑 EXPLAIN QUERY PLAN 并取 detail 列。
func planLines(ctx context.Context, d *sql.DB, q string, args ...interface{}) ([]string, error) {
	rows, err := d.QueryContext(ctx, "EXPLAIN QUERY PLAN "+q, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var id, parent, notUsed int64
		var detail string
		if err := rows.Scan(&id, &parent, &notUsed, &detail); err != nil {
			return nil, err
		}
		out = append(out, detail)
	}
	return out, rows.Err()
}
