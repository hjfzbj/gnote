// Command m39 是第三十九轮（手动排序：全局任意列表可拖）的验证程序。
//
// 用法：go run ./scripts/verify/m39
//
// 按项目纪律"只做黑盒验收、禁止新增白盒测试代码"，断言分两类：
//
//	· **真实 HTTP**：打 routes.New 装配出来的 gin 引擎（与生产同一条装配路径），
//	  覆盖排序键白名单、reorder 端点语义（邻居计算 / 边界 / 重排 / 错误码）、
//	  游标分页不重不漏、置顶前置、过滤视图共享全局序；
//	· **数据库直查**：verifier 自己开着库（store.DB），可以断言"reorder 不动
//	  updated_at / version"这类响应里看不出来的口径，以及强制造出间隔耗尽的
//	  病态 position 分布来验局部重排。
//
// 前端交互（拖拽把手 / 排序菜单"手动排序" / 右键上移下移）由 scripts/ui 的
// CDP 判据与 scripts/verify/m34sup/check_p.mjs 的静态判据覆盖，不在这里重复。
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
	"path/filepath"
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

func check(ok bool, name, detail string) {
	total++
	if ok {
		fmt.Printf("  %-64s OK\n", name)
		return
	}
	failed++
	fmt.Printf("  %-64s ✗ %s\n", name, detail)
}

// ── 断言工具 ─────────────────────────────────────────────────────────

func readFile(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(b)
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
	fmt.Println("结论：第三十九轮手动排序通过（HTTP 契约 + 拖拽语义 + 重排 + 分页）")
}

func run() error {
	dir, err := os.MkdirTemp("", "gnote-m39-*")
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
	if r, err := do(c, http.MethodPost, srv.URL+"/api/auth/setup", `{"password":"m39-pass"}`, ""); err != nil {
		return err
	} else if r.Status != 201 && r.Status != 409 {
		return fmt.Errorf("setup 失败: status=%d", r.Status)
	}
	lr, err := do(c, http.MethodPost, srv.URL+"/api/auth/login", `{"password":"m39-pass"}`, "")
	if err != nil {
		return err
	}
	if lr.Cookie == "" {
		return fmt.Errorf("登录未拿到 Cookie")
	}
	f := &fixture{c: c, base: srv.URL, tok: lr.Cookie, db: store.DB}

	partA(f)
	partB(f)
	partC(f)
	partD(f)
	partE(f)
	partF(ctx, store.DB)
	return nil
}

// mkNote 建一篇笔记并返回 uid。folder 为 0 表示不带收窄。
func mkNote(f *fixture, title string, folder int64) string {
	body := fmt.Sprintf(`{"title":%q,"content":"manual sort body"}`, title)
	if folder > 0 {
		body = fmt.Sprintf(`{"title":%q,"content":"manual sort body","folderId":%d}`, title, folder)
	}
	r, err := fpost(f, "/api/notes", body)
	if err != nil || r == nil || r.Status != 201 {
		check(false, "fixture: create note "+title, fmt.Sprintf("status=%d", stOf(r)))
		return ""
	}
	uid, _ := dataOf(r.Body)["uid"].(string)
	return uid
}

func stOf(r *resp) int {
	if r == nil {
		return -1
	}
	return r.Status
}

// manualOrder 取一页手动序的 uid 序列。
func manualOrder(f *fixture, extra string) []string {
	r, err := fget(f, "/api/notes?sort=manual&limit=200"+extra)
	if err != nil || r == nil || r.Status != 200 {
		check(false, "GET ?sort=manual", fmt.Sprintf("status=%d", stOf(r)))
		return nil
	}
	out := []string{}
	for _, it := range listOf(r.Body) {
		if uid, ok := it["uid"].(string); ok {
			out = append(out, uid)
		}
	}
	return out
}

// relOrder 从整表顺序里抽出指定 uid 们的相对次序（各 part 的语料是累积的，
// 断言必须只看自己那几篇的相对位置，不能用绝对下标）。
func relOrder(order []string, uids ...string) []string {
	set := map[string]bool{}
	for _, u := range uids {
		set[u] = true
	}
	out := []string{}
	for _, u := range order {
		if set[u] {
			out = append(out, u)
		}
	}
	return out
}

func sameSeq(a []string, b ...string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func indexOf(list []string, uid string) int {
	for i, v := range list {
		if v == uid {
			return i
		}
	}
	return -1
}

// ── A 组：排序键白名单与方向强制 ──────────────────────────────────────

func partA(f *fixture) {
	fmt.Println("\n=== A. sort=manual 白名单与方向强制（6.2 / 3.3）===")

	// A1：manual 进白名单；白名单外仍 400。
	r, err := fget(f, "/api/notes?sort=manual&limit=5")
	check(err == nil && r != nil && r.Status == 200,
		"A1 sort=manual 被接受（200）", fmt.Sprintf("status=%d", stOf(r)))
	r2, _ := fget(f, "/api/notes?sort=position&limit=5")
	check(r2 != nil && r2.Status == 400 && errCode(r2.Body) == "UNKNOWN_FIELD",
		"A2 sort=position 仍 400 UNKNOWN_FIELD（白名单外）", fmt.Sprintf("status=%d", stOf(r2)))

	// A3：manual 忽略 order=desc（方向唯一：position 升序）。
	a := mkNote(f, "m39-a1", 0)
	b := mkNote(f, "m39-a2", 0)
	cc := mkNote(f, "m39-a3", 0)
	if a == "" || b == "" || cc == "" {
		return
	}
	asc := manualOrder(f, "")
	r3, _ := fget(f, "/api/notes?sort=manual&order=desc&limit=200")
	withDesc := []string{}
	for _, it := range listOf(bodyOf(r3)) {
		if uid, ok := it["uid"].(string); ok {
			withDesc = append(withDesc, uid)
		}
	}
	check(fmt.Sprint(asc) == fmt.Sprint(withDesc),
		"A3 sort=manual 忽略 order=desc（方向唯一）",
		fmt.Sprintf("asc=%v desc=%v", asc, withDesc))
	// 顺带断言默认顺序就是 position 升序（按创建顺序）。
	check(indexOf(asc, a) < indexOf(asc, b) && indexOf(asc, b) < indexOf(asc, cc),
		"A4 空库创建顺序即 position 升序", fmt.Sprintf("order=%v", asc))
}

func bodyOf(r *resp) []byte {
	if r == nil {
		return nil
	}
	return r.Body
}

// ── B 组：reorder 端点语义 ───────────────────────────────────────────

func partB(f *fixture) {
	fmt.Println("\n=== B. PUT /api/notes/:uid/reorder 邻居语义 ===")

	a := mkNote(f, "m39-b1", 0)
	b := mkNote(f, "m39-b2", 0)
	cc := mkNote(f, "m39-b3", 0)
	if a == "" || b == "" || cc == "" {
		return
	}

	// B1：把第三篇拖到最前（只给 next = 第一篇）。
	r, err := fput(f, "/api/notes/"+cc+"/reorder", fmt.Sprintf(`{"nextUid":%q}`, a))
	check(err == nil && r != nil && r.Status == 200,
		"B1 reorder(next=首篇) -> 200", fmt.Sprintf("status=%d", stOf(r)))
	order := manualOrder(f, "")
	check(sameSeq(relOrder(order, a, b, cc), cc, a, b),
		"B2 拖到最前后相对顺序为 C,A,B", fmt.Sprintf("order=%v", order))

	// B3：拖到末尾（只给 prev = 现在最后一篇 B）。
	r, _ = fput(f, "/api/notes/"+cc+"/reorder", fmt.Sprintf(`{"prevUid":%q}`, b))
	check(r != nil && r.Status == 200, "B3 reorder(prev=末篇) -> 200", fmt.Sprintf("status=%d", stOf(r)))
	order = manualOrder(f, "")
	check(sameSeq(relOrder(order, a, b, cc), a, b, cc),
		"B4 拖到末尾后相对顺序回到 A,B,C", fmt.Sprintf("order=%v", order))

	// B5：插到中间（prev=A, next=C）—— B 已在那里，幂等。
	r, _ = fput(f, "/api/notes/"+b+"/reorder", fmt.Sprintf(`{"prevUid":%q,"nextUid":%q}`, a, cc))
	check(r != nil && r.Status == 200, "B5 reorder(prev=A,next=C) -> 200", fmt.Sprintf("status=%d", stOf(r)))
	order = manualOrder(f, "")
	check(sameSeq(relOrder(order, a, b, cc), a, b, cc),
		"B6 A 与 C 之间插入 B（位置未变，幂等）", fmt.Sprintf("order=%v", order))
	// 真正换序：把 A 插到 B 与 C 之间。
	r, _ = fput(f, "/api/notes/"+a+"/reorder", fmt.Sprintf(`{"prevUid":%q,"nextUid":%q}`, b, cc))
	order = manualOrder(f, "")
	check(sameSeq(relOrder(order, a, b, cc), b, a, cc),
		"B7 A 插到 B,C 之间 -> B,A,C", fmt.Sprintf("order=%v", order))

	// B8：prev/next 是自己 -> 400。
	r, _ = fput(f, "/api/notes/"+a+"/reorder", fmt.Sprintf(`{"prevUid":%q}`, a))
	check(r != nil && r.Status == 400 && errCode(r.Body) == "INVALID_ARGUMENT",
		"B8 prevUid 是自己 -> 400", fmt.Sprintf("status=%d code=%s", stOf(r), errCode(bodyOf(r))))
	r, _ = fput(f, "/api/notes/"+a+"/reorder", fmt.Sprintf(`{"nextUid":%q}`, a))
	check(r != nil && r.Status == 400 && errCode(r.Body) == "INVALID_ARGUMENT",
		"B9 nextUid 是自己 -> 400", fmt.Sprintf("status=%d code=%s", stOf(r), errCode(bodyOf(r))))

	// B10：邻居不存在 -> 404。
	r, _ = fput(f, "/api/notes/"+a+"/reorder", `{"prevUid":"no-such-uid-0000000000"}`)
	check(r != nil && r.Status == 404 && errCode(r.Body) == "NOT_FOUND",
		"B10 prevUid 不存在 -> 404", fmt.Sprintf("status=%d code=%s", stOf(r), errCode(bodyOf(r))))

	// B11：被拖的笔记不存在 -> 404。
	r, _ = fput(f, "/api/notes/no-such-uid-0000000000/reorder", `{"nextUid":"x"}`)
	check(r != nil && r.Status == 404 && errCode(r.Body) == "NOT_FOUND",
		"B11 uid 不存在 -> 404", fmt.Sprintf("status=%d code=%s", stOf(r), errCode(bodyOf(r))))

	// B12：prev 排在 next 之后 -> 400。
	r, _ = fput(f, "/api/notes/"+a+"/reorder", fmt.Sprintf(`{"prevUid":%q,"nextUid":%q}`, cc, b))
	check(r != nil && r.Status == 400 && errCode(r.Body) == "INVALID_ARGUMENT",
		"B12 prev 排在 next 之后 -> 400", fmt.Sprintf("status=%d code=%s", stOf(r), errCode(bodyOf(r))))

	// B13：reorder 不动 updated_at / version（位置不是内容变更）。
	before, _ := fget(f, "/api/notes/"+a)
	bd := dataOf(bodyOf(before))
	oldUpdated, _ := bd["updatedAt"].(string)
	oldVersion := int(numOf(bd["version"]))
	r, _ = fput(f, "/api/notes/"+a+"/reorder", fmt.Sprintf(`{"prevUid":%q,"nextUid":%q}`, b, cc))
	after, _ := fget(f, "/api/notes/"+a)
	ad := dataOf(bodyOf(after))
	newUpdated, _ := ad["updatedAt"].(string)
	newVersion := int(numOf(ad["version"]))
	check(r != nil && r.Status == 200 && oldUpdated == newUpdated && oldVersion == newVersion,
		"B13 reorder 不动 updated_at / version",
		fmt.Sprintf("updated %s->%s version %d->%d", oldUpdated, newUpdated, oldVersion, newVersion))

	// B14：两个邻居都不给（列表只有一篇）-> 200 空操作。
	solo := mkNote(f, "m39-solo", 0)
	r, _ = fput(f, "/api/notes/"+solo+"/reorder", `{}`)
	check(r != nil && r.Status == 200, "B14 无邻居 -> 200 空操作", fmt.Sprintf("status=%d", stOf(r)))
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

// ── C 组：置顶前置 / 新建落尾 / 复制落尾 ─────────────────────────────

func partC(f *fixture) {
	fmt.Println("\n=== C. 置顶仍前置；新建 / 复制 / 每日笔记落尾 ===")

	a := mkNote(f, "m39-c1", 0)
	b := mkNote(f, "m39-c2", 0)
	cc := mkNote(f, "m39-c3", 0)
	if a == "" || b == "" || cc == "" {
		return
	}
	// C1：置顶中间那篇 —— 手动序里它仍排最前（设计书 1673–1686）。
	r, _ := fput(f, "/api/notes/"+b+"/pin", `{"value":true}`)
	check(r != nil && r.Status == 200, "C1 pin 200", fmt.Sprintf("status=%d", stOf(r)))
	order := manualOrder(f, "")
	check(indexOf(order, b) == 0,
		"C2 置顶篇在手动序里仍排最前", fmt.Sprintf("order=%v", order))

	// C3：新笔记落手动序末尾（不插队）。
	d := mkNote(f, "m39-c4", 0)
	order = manualOrder(f, "")
	check(indexOf(order, d) == len(order)-1,
		"C3 新建笔记落手动序末尾", fmt.Sprintf("order=%v", order))

	// C4：复制同样落尾。
	r, _ = fpost(f, "/api/notes/"+a+"/duplicate", `{}`)
	check(r != nil && r.Status == 201, "C4 duplicate 201", fmt.Sprintf("status=%d", stOf(r)))
	dupUID, _ := dataOf(bodyOf(r))["uid"].(string)
	order = manualOrder(f, "")
	check(indexOf(order, dupUID) == len(order)-1,
		"C5 复制笔记落手动序末尾", fmt.Sprintf("order=%v", order))

	// C6：每日笔记拿得到 position（在"全部笔记"里出现），且每日列表仍按日期。
	r, _ = fpost(f, "/api/daily-notes/2026-05-05", `{}`)
	check(r != nil && (r.Status == 201 || r.Status == 200), "C6 建每日笔记", fmt.Sprintf("status=%d", stOf(r)))
	dnUID, _ := dataOf(bodyOf(r))["uid"].(string)
	order = manualOrder(f, "")
	check(indexOf(order, dnUID) >= 0, "C7 每日笔记出现在全部笔记（手动序有位置）", "")
	// 每日列表强制 sort=daily：即便客户端传 sort=manual 也按日期。
	r, _ = fget(f, "/api/notes?daily=1&sort=manual&limit=200")
	check(r != nil && r.Status == 200, "C8 daily=1&sort=manual 仍 200（服务端强制 daily）",
		fmt.Sprintf("status=%d", stOf(r)))
}

// ── D 组：过滤视图共享全局序 ─────────────────────────────────────────

func partD(f *fixture) {
	fmt.Println("\n=== D. 文件夹 / 标签视图共享同一条全局序 ===")

	// 建一个文件夹，里面三篇。
	fr, err := fpost(f, "/api/folders", `{"name":"m39-folder"}`)
	if err != nil || fr == nil || fr.Status != 201 {
		check(false, "D0 fixture: create folder", fmt.Sprintf("status=%d", stOf(fr)))
		return
	}
	folderID := int64(numOf(dataOf(bodyOf(fr))["id"]))
	x := mkNote(f, "m39-d1", folderID)
	y := mkNote(f, "m39-d2", folderID)
	z := mkNote(f, "m39-d3", folderID)
	if x == "" || y == "" || z == "" {
		return
	}
	// D1：文件夹视图默认顺序 = 全局序（创建顺序）。
	folderOrder := func() []string {
		r, _ := fget(f, fmt.Sprintf("/api/notes?sort=manual&folderId=%d&limit=200", folderID))
		out := []string{}
		for _, it := range listOf(bodyOf(r)) {
			if uid, ok := it["uid"].(string); ok {
				out = append(out, uid)
			}
		}
		return out
	}
	fo := folderOrder()
	check(len(fo) == 3 && indexOf(fo, x) == 0 && indexOf(fo, y) == 1 && indexOf(fo, z) == 2,
		"D1 文件夹视图默认 = 全局序", fmt.Sprintf("order=%v", fo))

	// D2：在文件夹视图里把第三篇拖到最前，全局序随之改变。
	r, _ := fput(f, "/api/notes/"+z+"/reorder", fmt.Sprintf(`{"nextUid":%q}`, x))
	check(r != nil && r.Status == 200, "D2 文件夹视图内拖拽 -> 200", fmt.Sprintf("status=%d", stOf(r)))
	fo = folderOrder()
	check(indexOf(fo, z) == 0 && indexOf(fo, x) == 1 && indexOf(fo, y) == 2,
		"D3 文件夹视图顺序变为 Z,X,Y", fmt.Sprintf("order=%v", fo))
	// 全部笔记视图里同样看到这个相对顺序（全局一条序）。
	all := manualOrder(f, "")
	check(indexOf(all, z) < indexOf(all, x) && indexOf(all, x) < indexOf(all, y),
		"D4 全部笔记视图看到同一相对顺序（全局序）", "")

	// D5：标签视图同理（一篇带标签即可）。
	tr, err := fpost(f, "/api/tags", `{"name":"m39-tag"}`)
	if err != nil || tr == nil || tr.Status != 201 {
		check(false, "D5 fixture: create tag", fmt.Sprintf("status=%d", stOf(tr)))
		return
	}
	tagID := int64(numOf(dataOf(bodyOf(tr))["id"]))
	r, _ = fput(f, "/api/notes/"+y+"/tags", fmt.Sprintf(`{"tagIds":[%d]}`, tagID))
	check(r != nil && r.Status == 204, "D6 打标签 204", fmt.Sprintf("status=%d", stOf(r)))
	r, _ = fget(f, fmt.Sprintf("/api/notes?sort=manual&tagId=%d&limit=200", tagID))
	tagOrder := []string{}
	for _, it := range listOf(bodyOf(r)) {
		if uid, ok := it["uid"].(string); ok {
			tagOrder = append(tagOrder, uid)
		}
	}
	check(len(tagOrder) == 1 && tagOrder[0] == y,
		"D7 标签视图只出带标签的那篇（共享全局序）", fmt.Sprintf("order=%v", tagOrder))
}

// ── E 组：间隔耗尽的局部重排（病态 position 直插数据库）────────────────

func partE(f *fixture) {
	fmt.Println("\n=== E. 间隔耗尽 -> 窗口局部重排 ===")

	p := mkNote(f, "m39-e-prev", 0)
	n := mkNote(f, "m39-e-next", 0)
	m := mkNote(f, "m39-e-mid", 0)
	if p == "" || n == "" || m == "" {
		return
	}
	// 把 prev / next 的 position 改成相邻值（差 1 < 2），间隔耗尽。
	if _, err := f.db.Exec(`UPDATE notes SET position = 5000 WHERE uid = ?`, p); err != nil {
		check(false, "E0 fixture: 直插 position", err.Error())
		return
	}
	if _, err := f.db.Exec(`UPDATE notes SET position = 5001 WHERE uid = ?`, n); err != nil {
		check(false, "E0 fixture: 直插 position(next)", err.Error())
		return
	}
	// 再塞两篇紧挨窗口外的（5020、5030）：全表重排会一起发号，它们的相对顺序
	// 必须保持不变（曾用"局部重排 + 窗口扩大"实现，就是在这两条上翻的车 ——
	// 窗外行被悄悄挤到后面，用户只是拖一篇却连带改变了第三篇的位置）。
	w1 := mkNote(f, "m39-e-w1", 0)
	w2 := mkNote(f, "m39-e-w2", 0)
	if _, err := f.db.Exec(`UPDATE notes SET position = 5020 WHERE uid = ?`, w1); err != nil {
		return
	}
	if _, err := f.db.Exec(`UPDATE notes SET position = 5030 WHERE uid = ?`, w2); err != nil {
		return
	}

	// 拖 m 到 p 与 n 之间：差 1，必须走重排。
	r, err := fput(f, "/api/notes/"+m+"/reorder", fmt.Sprintf(`{"prevUid":%q,"nextUid":%q}`, p, n))
	check(err == nil && r != nil && r.Status == 200,
		"E1 相邻间隔拖拽 -> 200", fmt.Sprintf("status=%d", stOf(r)))
	order := manualOrder(f, "")
	check(indexOf(order, p) < indexOf(order, m) && indexOf(order, m) < indexOf(order, n),
		"E2 重排后 m 落在 p 与 n 之间", fmt.Sprintf("order=%v", order))
	// 重排后 p 与 n 的间隔必须回到 >= 1000（全表拉回步长）。
	var pp, nn int64
	_ = f.db.QueryRow(`SELECT position FROM notes WHERE uid = ?`, p).Scan(&pp)
	_ = f.db.QueryRow(`SELECT position FROM notes WHERE uid = ?`, n).Scan(&nn)
	check(nn-pp >= 1000, "E3 重排把间隔拉回 1000 步长", fmt.Sprintf("prev=%d next=%d", pp, nn))
	// 窗口外的两篇不被重排波及（相对顺序仍在 m 之后）。
	check(indexOf(order, w1) > indexOf(order, n) && indexOf(order, w2) > indexOf(order, w1),
		"E4 窗口外笔记顺序不受影响（全表发号保持相对次序）", fmt.Sprintf("order=%v", order))
	// E5：全表不变量 —— 重排发号后间隔回到 1000，随后中点插入把**原来那一对**
	// 间隔对折成两段 500（插入点左一段、右一段）。所以正确断言是：最小间隔
	// >= 500，且 < 1000 的间隔恰好 2 段（都在插入点两侧）。
	rows, err := f.db.Query(`SELECT position FROM notes ORDER BY position, id`)
	if err != nil {
		check(false, "E5 读全表 position", err.Error())
		return
	}
	pos := []int64{}
	for rows.Next() {
		var v int64
		if err := rows.Scan(&v); err != nil {
			break
		}
		pos = append(pos, v)
	}
	_ = rows.Close()
	minGap := int64(1) << 62
	halved := 0
	for i := 1; i < len(pos); i++ {
		g := pos[i] - pos[i-1]
		if g < minGap {
			minGap = g
		}
		if g < 1000 {
			halved++
		}
	}
	check(len(pos) > 5 && minGap >= 500 && halved == 2,
		"E5 全表间隔：插入点两侧对折（>=500），其余 >= 1000",
		fmt.Sprintf("rows=%d minGap=%d halved=%d", len(pos), minGap, halved))
}

// ── F 组：游标分页 + 查询计划 ─────────────────────────────────────────

func partF(ctx context.Context, d *sql.DB) {
	fmt.Println("\n=== F. 游标分页不重不漏 + 手动序查询计划 ===")

	// 造 120 篇（够翻 5 页 limit=25）。
	base := time.Now().UTC()
	for i := 0; i < 120; i++ {
		ts := base.Add(time.Duration(i) * time.Second).Format("2006-01-02T15:04:05Z")
		if _, err := d.Exec(
			`INSERT INTO notes(uid, title, content, aliases, metadata, position, word_count, created_at, updated_at)
			 VALUES(?, ?, 'paged body', '', '{}', ?, 0, ?, ?)`,
			fmt.Sprintf("m39-page-%03d-uid", i), fmt.Sprintf("m39-page-%03d", i),
			int64((i+1)*1000), ts, ts); err != nil {
			check(false, "F0 fixture: 批量插页语料", err.Error())
			return
		}
	}

	// 直接驱动 services.ListNotes —— 与 HTTP 端点同一条代码路径
	// （handlers.List 只是薄封装），且能拿到游标做翻页。
	seen := []string{}
	p := services.ListParams{Sort: services.SortManual, Limit: 25, Desc: false}
	pages := 0
	for {
		items, next, err := services.ListNotes(ctx, d, p)
		if err != nil {
			check(false, "F1 ListNotes(sort=manual) 翻页", err.Error())
			return
		}
		pages++
		for _, it := range items {
			seen = append(seen, it.UID)
		}
		if next == nil || pages > 20 {
			break
		}
		p.Cursor = *next
	}
	uniq := map[string]bool{}
	for _, u := range seen {
		uniq[u] = true
	}
	check(len(seen) == len(uniq) && len(seen) >= 120,
		"F2 手动序翻页不重不漏", fmt.Sprintf("pages=%d rows=%d uniq=%d", pages, len(seen), len(uniq)))

	// F3：手动序列表的查询计划 —— 必须走 idx_notes_manual 且无临时排序。
	// EXPLAIN QUERY PLAN 返回四列（id/parent/notused/detail），逐列扫。
	var planID, planParent, planNotUsed int
	var plan string
	row := d.QueryRowContext(ctx, `EXPLAIN QUERY PLAN
		SELECT id, uid, title, is_pinned, position FROM notes
		WHERE deleted_at IS NULL AND is_archived = 0
		ORDER BY is_pinned DESC, position, id LIMIT 51`)
	if err := row.Scan(&planID, &planParent, &planNotUsed, &plan); err != nil {
		check(false, "F3 EXPLAIN QUERY PLAN", err.Error())
		return
	}
	check(strings.Contains(plan, "idx_notes_manual") && !strings.Contains(plan, "TEMP B-TREE"),
		"F4 手动序命中 idx_notes_manual 且零临时排序", plan)
}
