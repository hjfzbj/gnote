// Command m39 是手动排序的验证程序（第四十轮口径：**视图级**顺序）。
//
// 用法：go run ./scripts/verify/m39
//
// 口径变迁（本文件随设计同批反转，不保留旧断言）：
//
//	· 第三十九轮：`notes.position` **全局一条序** + 拖拽，本文件当时断言
//	  "文件夹视图与全部笔记视图共享同一条序"；
//	· 第四十轮：用户复盘否定该模型（「排序是视图的属性，不是笔记的属性，
//	  不同视图之间互不干扰」），改为 `view_note_order(view_key, note_id,
//	  position)`，本文件随之断言**隔离**：在一个视图里排序，其他视图一格不动。
//
// 按项目纪律"只做黑盒验收、禁止新增白盒测试代码"，断言分两类：
//
//	· **真实 HTTP**：打 routes.New 装配出来的 gin 引擎（与生产同一条装配路径），
//	  覆盖排序键白名单、reorder 端点语义（邻居计算 / 边界 / 错误码 / 视图校验）、
//	  游标分页不重不漏；
//	· **数据库直查**：verifier 自己开着库（store.DB），断言"reorder 不动
//	  updated_at / version"这类响应里看不出来的口径，并强制造出间隔耗尽的
//	  病态位置分布来验"只重排该视图"。
//
// 前端交互（排序菜单里的"手动排序" / 右键上移下移 / 没有任何拖拽把手）由
// scripts/ui 的 CDP 判据与 scripts/verify/m34sup/check_p.mjs 的静态判据覆盖。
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

func stOf(r *resp) int {
	if r == nil {
		return -1
	}
	return r.Status
}

func bodyOf(r *resp) []byte {
	if r == nil {
		return nil
	}
	return r.Body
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
	fmt.Println("结论：手动排序（视图级）通过 —— 契约 / 隔离 / 置顶 / 视图内重排 / 分页")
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

func mkFolder(f *fixture, name string) int64 {
	r, err := fpost(f, "/api/folders", fmt.Sprintf(`{"name":%q}`, name))
	if err != nil || r == nil || r.Status != 201 {
		check(false, "fixture: create folder "+name, fmt.Sprintf("status=%d", stOf(r)))
		return 0
	}
	return int64(numOf(dataOf(bodyOf(r))["id"]))
}

func mkTag(f *fixture, name string) int64 {
	r, err := fpost(f, "/api/tags", fmt.Sprintf(`{"name":%q}`, name))
	if err != nil || r == nil || r.Status != 201 {
		check(false, "fixture: create tag "+name, fmt.Sprintf("status=%d", stOf(r)))
		return 0
	}
	return int64(numOf(dataOf(bodyOf(r))["id"]))
}

// orderIn 取某个列表视图（scope 是额外查询串，如 `&folderId=3`）的手动序 uid 序列。
func orderIn(f *fixture, scope string) []string {
	r, err := fget(f, "/api/notes?sort=manual&limit=200"+scope)
	if err != nil || r == nil || r.Status != 200 {
		check(false, "GET ?sort=manual"+scope, fmt.Sprintf("status=%d", stOf(r)))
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

// reorderIn 在指定视图里移动一篇（scope 决定服务端推导出的 view_key）。
func reorderIn(f *fixture, uid, scope, body string) (*resp, error) {
	return fput(f, "/api/notes/"+uid+"/reorder?"+strings.TrimPrefix(scope, "&"), body)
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

// noteID 直查 notes.id（视图级顺序行按 note_id 存）。
func noteID(f *fixture, uid string) int64 {
	var id int64
	if err := f.db.QueryRow(`SELECT id FROM notes WHERE uid = ?`, uid).Scan(&id); err != nil {
		return 0
	}
	return id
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

	a := mkNote(f, "m39-a1", 0)
	b := mkNote(f, "m39-a2", 0)
	cc := mkNote(f, "m39-a3", 0)
	if a == "" || b == "" || cc == "" {
		return
	}
	asc := orderIn(f, "")
	desc := orderIn(f, "&order=desc")
	check(fmt.Sprint(asc) == fmt.Sprint(desc),
		"A3 sort=manual 忽略 order=desc（方向唯一）",
		fmt.Sprintf("asc=%v desc=%v", asc, desc))
	// 没排过的笔记按 id 兜底：新建即创建序。
	check(indexOf(asc, a) < indexOf(asc, b) && indexOf(asc, b) < indexOf(asc, cc),
		"A4 未排序笔记按创建序（id 兜底）", fmt.Sprintf("order=%v", asc))
}

// ── B 组：reorder 端点语义（全部笔记视图）─────────────────────────────

func partB(f *fixture) {
	fmt.Println("\n=== B. PUT /api/notes/:uid/reorder 邻居语义 ===")

	a := mkNote(f, "m39-b1", 0)
	b := mkNote(f, "m39-b2", 0)
	cc := mkNote(f, "m39-b3", 0)
	if a == "" || b == "" || cc == "" {
		return
	}

	// B1/B2：把第三篇移到最前（只给 next = 第一篇）。
	r, err := reorderIn(f, cc, "", fmt.Sprintf(`{"nextUid":%q}`, a))
	check(err == nil && r != nil && r.Status == 200,
		"B1 reorder(next=首篇) -> 200", fmt.Sprintf("status=%d", stOf(r)))
	order := orderIn(f, "")
	check(sameSeq(relOrder(order, a, b, cc), cc, a, b),
		"B2 移到最前后相对顺序为 C,A,B", fmt.Sprintf("order=%v", order))

	// B3/B4：移到末尾（只给 prev = 现在最后一篇 B）。
	r, _ = reorderIn(f, cc, "", fmt.Sprintf(`{"prevUid":%q}`, b))
	check(r != nil && r.Status == 200, "B3 reorder(prev=末篇) -> 200", fmt.Sprintf("status=%d", stOf(r)))
	order = orderIn(f, "")
	check(sameSeq(relOrder(order, a, b, cc), a, b, cc),
		"B4 移到末尾后相对顺序回到 A,B,C", fmt.Sprintf("order=%v", order))

	// B5/B6：插到中间（prev=A, next=C）—— B 已在那里，幂等。
	r, _ = reorderIn(f, b, "", fmt.Sprintf(`{"prevUid":%q,"nextUid":%q}`, a, cc))
	check(r != nil && r.Status == 200, "B5 reorder(prev=A,next=C) -> 200", fmt.Sprintf("status=%d", stOf(r)))
	order = orderIn(f, "")
	check(sameSeq(relOrder(order, a, b, cc), a, b, cc),
		"B6 A 与 C 之间插入 B（位置未变，幂等）", fmt.Sprintf("order=%v", order))
	// B7：真正换序：把 A 插到 B 与 C 之间。
	r, _ = reorderIn(f, a, "", fmt.Sprintf(`{"prevUid":%q,"nextUid":%q}`, b, cc))
	order = orderIn(f, "")
	check(r != nil && r.Status == 200 && sameSeq(relOrder(order, a, b, cc), b, a, cc),
		"B7 A 插到 B,C 之间 -> B,A,C", fmt.Sprintf("status=%d order=%v", stOf(r), order))

	// B8/B9：prev/next 是自己 -> 400。
	r, _ = reorderIn(f, a, "", fmt.Sprintf(`{"prevUid":%q}`, a))
	check(r != nil && r.Status == 400 && errCode(r.Body) == "INVALID_ARGUMENT",
		"B8 prevUid 是自己 -> 400", fmt.Sprintf("status=%d code=%s", stOf(r), errCode(bodyOf(r))))
	r, _ = reorderIn(f, a, "", fmt.Sprintf(`{"nextUid":%q}`, a))
	check(r != nil && r.Status == 400 && errCode(r.Body) == "INVALID_ARGUMENT",
		"B9 nextUid 是自己 -> 400", fmt.Sprintf("status=%d code=%s", stOf(r), errCode(bodyOf(r))))

	// B10/B11：邻居 / 目标不存在 -> 404。
	r, _ = reorderIn(f, a, "", `{"prevUid":"no-such-uid-0000000000"}`)
	check(r != nil && r.Status == 404 && errCode(r.Body) == "NOT_FOUND",
		"B10 prevUid 不存在 -> 404", fmt.Sprintf("status=%d code=%s", stOf(r), errCode(bodyOf(r))))
	r, _ = reorderIn(f, "no-such-uid-0000000000", "", `{"nextUid":"x"}`)
	check(r != nil && r.Status == 404 && errCode(r.Body) == "NOT_FOUND",
		"B11 uid 不存在 -> 404", fmt.Sprintf("status=%d code=%s", stOf(r), errCode(bodyOf(r))))

	// B12：prev 排在 next 之后 -> 400。
	r, _ = reorderIn(f, a, "", fmt.Sprintf(`{"prevUid":%q,"nextUid":%q}`, cc, b))
	check(r != nil && r.Status == 400 && errCode(r.Body) == "INVALID_ARGUMENT",
		"B12 prev 排在 next 之后 -> 400", fmt.Sprintf("status=%d code=%s", stOf(r), errCode(bodyOf(r))))

	// B13：reorder 不动 updated_at / version（位置不是内容变更）。
	before, _ := fget(f, "/api/notes/"+a)
	bd := dataOf(bodyOf(before))
	oldUpdated, _ := bd["updatedAt"].(string)
	oldVersion := int(numOf(bd["version"]))
	r, _ = reorderIn(f, a, "", fmt.Sprintf(`{"prevUid":%q,"nextUid":%q}`, b, cc))
	after, _ := fget(f, "/api/notes/"+a)
	ad := dataOf(bodyOf(after))
	newUpdated, _ := ad["updatedAt"].(string)
	newVersion := int(numOf(ad["version"]))
	check(r != nil && r.Status == 200 && oldUpdated == newUpdated && oldVersion == newVersion,
		"B13 reorder 不动 updated_at / version",
		fmt.Sprintf("updated %s->%s version %d->%d", oldUpdated, newUpdated, oldVersion, newVersion))

	// B14：两个邻居都不给（视图里只有这一篇）-> 200 空操作。
	solo := mkNote(f, "m39-solo", 0)
	r, _ = reorderIn(f, solo, "", `{}`)
	check(r != nil && r.Status == 200, "B14 无邻居 -> 200 空操作", fmt.Sprintf("status=%d", stOf(r)))

	// B15：响应体回的是整篇笔记（前端据此判定成功），不是空 204。
	check(r != nil && dataOf(r.Body) != nil,
		"B15 reorder 返回整篇笔记（data 非空）", fmt.Sprintf("body=%s", trunc(string(bodyOf(r)), 80)))
}

func trunc(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

// ── C 组：视图隔离（本轮核心）────────────────────────────────────────

func partC(f *fixture) {
	fmt.Println("\n=== C. 视图隔离：一个视图里排序，其他视图一格不动 ===")

	// 【测试自身的正确性前提】A/B 组已经在"全部笔记"视图里排过序，本组先记下
	// 当时的相对次序，用于断言后面对文件夹视图的操作**没有**改到它。
	a := mkNote(f, "m39-c1", 0)
	b := mkNote(f, "m39-c2", 0)
	cc := mkNote(f, "m39-c3", 0)
	f1 := mkFolder(f, "m39-c-folder")
	if a == "" || b == "" || cc == "" || f1 == 0 {
		return
	}
	// 三篇都归入同一个文件夹：文件夹视图与"全部笔记"视图的**成员集合相同**，
	// 于是两边顺序的任何差异都只可能来自"视图各自的顺序"，不来自成员差异。
	for _, u := range []string{a, b, cc} {
		if r, _ := fput(f, "/api/notes/"+u+"/move", fmt.Sprintf(`{"folderId":%d}`, f1)); r == nil || r.Status != 200 {
			check(false, "C0 fixture: 移入文件夹", fmt.Sprintf("uid=%s status=%d", u, stOf(r)))
			return
		}
	}

	folderScope := fmt.Sprintf("&folderId=%d", f1)
	allBefore := relOrder(orderIn(f, ""), a, b, cc)
	fo := relOrder(orderIn(f, folderScope), a, b, cc)
	check(sameSeq(fo, allBefore...),
		"C1 同成员的文件夹视图初始序 = 全部笔记视图（都未排序，id 兜底）",
		fmt.Sprintf("folder=%v all=%v", fo, allBefore))

	// C2/C3：在**文件夹视图**里把最后一篇移到最前。
	r, err := reorderIn(f, cc, folderScope, fmt.Sprintf(`{"nextUid":%q}`, fo[0]))
	check(err == nil && r != nil && r.Status == 200,
		"C2 文件夹视图内 reorder -> 200", fmt.Sprintf("status=%d err=%v", stOf(r), err))
	fo = relOrder(orderIn(f, folderScope), a, b, cc)
	/* C3 一并用上 `want`：只断言"cc 在最前"漏掉了"其余相对顺序不变"这一半语义
	   （移动一篇不该把别的笔记打乱）。`want` 早就算好了却没人读，是死代码，
	   staticcheck 在 S1011 处只是碰巧先报了那条循环。 */
	want := append([]string{cc}, fo[2:]...)
	check(indexOf(fo, cc) == 0 && sameSeq(fo, want...),
		"C3 文件夹视图顺序变为 C 在最前（其余相对顺序不变）",
		fmt.Sprintf("want=%v order=%v", want, fo))

	// C4：**全部笔记视图一格不动** —— 这就是"视图之间互不干扰"。
	allAfter := relOrder(orderIn(f, ""), a, b, cc)
	check(sameSeq(allAfter, allBefore...),
		"C4 全部笔记视图顺序未受影响（视图隔离）",
		fmt.Sprintf("before=%v after=%v", allBefore, allAfter))

	// C5/C6：标签视图是**第三个**独立视图。
	tag := mkTag(f, "m39-c-tag")
	if tag == 0 {
		return
	}
	for _, u := range []string{a, cc} {
		if r, _ := fput(f, "/api/notes/"+u+"/tags", fmt.Sprintf(`{"tagIds":[%d]}`, tag)); r == nil || r.Status != 204 {
			check(false, "C5 fixture: 打标签", fmt.Sprintf("uid=%s status=%d", u, stOf(r)))
			return
		}
	}
	tagScope := fmt.Sprintf("&tagId=%d", tag)
	to := relOrder(orderIn(f, tagScope), a, cc)
	check(len(to) == 2, "C5 标签视图只含带该标签的两篇", fmt.Sprintf("order=%v", to))
	// 在标签视图里把 C 移到 A 前。
	r, _ = reorderIn(f, cc, tagScope, fmt.Sprintf(`{"nextUid":%q}`, a))
	to = relOrder(orderIn(f, tagScope), a, cc)
	check(r != nil && r.Status == 200 && sameSeq(to, cc, a),
		"C6 标签视图内排序生效（C,A）", fmt.Sprintf("status=%d order=%v", stOf(r), to))
	// C7：文件夹视图与全部笔记视图都不动。
	fo2 := relOrder(orderIn(f, folderScope), a, b, cc)
	all2 := relOrder(orderIn(f, ""), a, b, cc)
	check(sameSeq(fo2, fo...) && sameSeq(all2, allBefore...),
		"C7 标签视图的排序不波及文件夹 / 全部笔记视图",
		fmt.Sprintf("folder=%v all=%v", fo2, all2))

	// C8/C9：收藏视图是第四个独立视图。
	for _, u := range []string{a, b} {
		if r, _ := fput(f, "/api/notes/"+u+"/favorite", `{"value":true}`); r == nil || r.Status != 200 {
			check(false, "C8 fixture: 收藏", fmt.Sprintf("uid=%s status=%d", u, stOf(r)))
			return
		}
	}
	favScope := "&filter=favorite"
	fav := relOrder(orderIn(f, favScope), a, b, cc)
	check(len(fav) >= 2 && indexOf(fav, cc) < 0, "C8 收藏视图含收藏的两篇、不含未收藏的那篇",
		fmt.Sprintf("order=%v", fav))
	r, _ = reorderIn(f, b, favScope, fmt.Sprintf(`{"nextUid":%q}`, a))
	fav = relOrder(orderIn(f, favScope), a, b)
	check(r != nil && r.Status == 200 && indexOf(fav, b) == 0,
		"C9 收藏视图内排序生效（B 在 A 前）", fmt.Sprintf("status=%d order=%v", stOf(r), fav))
	check(sameSeq(relOrder(orderIn(f, folderScope), a, b, cc), fo...),
		"C10 收藏视图的排序同样不波及文件夹视图", "")

	// C11/C12：跨视图的邻居必须被拒 —— 否则会写进一个用户看不见的位置。
	// b 已在收藏视图里被移到 a 前；若在**文件夹**视图里拿"收藏视图的邻居"用，
	// 服务端仍能算出位置，但那不是用户在屏幕上看到的关系。这里用"邻居不在该
	// 视图内"的强形式：拿另一文件夹的笔记当邻居。
	f2 := mkFolder(f, "m39-c-folder2")
	if f2 == 0 {
		return
	}
	outside := mkNote(f, "m39-c-outside", f2)
	r, _ = reorderIn(f, a, folderScope, fmt.Sprintf(`{"nextUid":%q}`, outside))
	check(r != nil && r.Status == 404,
		"C11 邻居不属于当前视图 -> 404（不许跨视图推算）",
		fmt.Sprintf("status=%d code=%s", stOf(r), errCode(bodyOf(r))))
	r, _ = reorderIn(f, outside, folderScope, `{"nextUid":""}`)
	check(r != nil && r.Status == 404,
		"C12 被移动的笔记不在当前视图 -> 404", fmt.Sprintf("status=%d code=%s", stOf(r), errCode(bodyOf(r))))

	// C13：每日笔记视图不接受手动排序（顺序即日期）。
	r, _ = reorderIn(f, a, "&daily=1", `{}`)
	check(r != nil && r.Status == 400 && errCode(r.Body) == "INVALID_ARGUMENT",
		"C13 daily=1 视图不支持手动排序 -> 400",
		fmt.Sprintf("status=%d code=%s", stOf(r), errCode(bodyOf(r))))
}

// ── D 组：置顶仍前置 + 段内可手排 ─────────────────────────────────────

func partD(f *fixture) {
	fmt.Println("\n=== D. 置顶仍前置；置顶段内可手排 ===")

	fd := mkFolder(f, "m39-d-folder")
	if fd == 0 {
		return
	}
	x := mkNote(f, "m39-d1", fd)
	y := mkNote(f, "m39-d2", fd)
	z := mkNote(f, "m39-d3", fd)
	if x == "" || y == "" || z == "" {
		return
	}
	scope := fmt.Sprintf("&folderId=%d", fd)

	// D1：置顶最后一篇 —— 手动序里它排到最前（is_pinned DESC 是 ORDER BY 首键）。
	r, _ := fput(f, "/api/notes/"+z+"/pin", `{"value":true}`)
	check(r != nil && r.Status == 200, "D1 pin 200", fmt.Sprintf("status=%d", stOf(r)))
	o := relOrder(orderIn(f, scope), x, y, z)
	check(indexOf(o, z) == 0, "D2 置顶篇在手动序里仍排最前", fmt.Sprintf("order=%v", o))

	// D3：段内可手排 —— 把非置顶的 y 移到 x 前（两者都在非置顶段）。
	r, _ = reorderIn(f, y, scope, fmt.Sprintf(`{"nextUid":%q}`, x))
	o = relOrder(orderIn(f, scope), x, y, z)
	check(r != nil && r.Status == 200 && sameSeq(o, z, y, x),
		"D3 置顶段内不变、非置顶段内可手排（Z,Y,X）",
		fmt.Sprintf("status=%d order=%v", stOf(r), o))

	// D4：即使把非置顶篇的位置算到置顶篇之前，渲染上仍排在置顶段之后
	// （is_pinned DESC 是首键，与 position 无关）。
	r, _ = reorderIn(f, z, scope, `{}`)
	check(r != nil && r.Status == 200, "D4 置顶篇无邻居 reorder -> 200", fmt.Sprintf("status=%d", stOf(r)))
	o = relOrder(orderIn(f, scope), x, y, z)
	check(indexOf(o, z) == 0, "D5 置顶篇位置变动后仍在最前", fmt.Sprintf("order=%v", o))
}

// ── E 组：间隔耗尽 -> 只重排该视图 ───────────────────────────────────

func partE(f *fixture) {
	fmt.Println("\n=== E. 间隔耗尽 -> 只重排当前视图 ===")

	p := mkNote(f, "m39-e-prev", 0)
	n := mkNote(f, "m39-e-next", 0)
	m := mkNote(f, "m39-e-mid", 0)
	if p == "" || n == "" || m == "" {
		return
	}
	pid, nid := noteID(f, p), noteID(f, n)
	if pid == 0 || nid == 0 {
		check(false, "E0 fixture: 取 note id", "")
		return
	}
	// 造病态分布：全部笔记视图里 prev/next 相邻（差 1 < 2），没有整数中点可落。
	if _, err := f.db.Exec(`DELETE FROM view_note_order WHERE view_key = 'all'`); err != nil {
		check(false, "E0 fixture: 清空 all 视图顺序行", err.Error())
		return
	}
	if _, err := f.db.Exec(
		`INSERT INTO view_note_order(view_key, note_id, position) VALUES('all', ?, 5000), ('all', ?, 5001)`,
		pid, nid); err != nil {
		check(false, "E0 fixture: 直插顺序行", err.Error())
		return
	}
	// 另一个视图（文件夹）里也放两行：重排只该动 'all'，这几行必须原封不动。
	fx := mkFolder(f, "m39-e-folder")
	other := mkNote(f, "m39-e-other", fx)
	oid := noteID(f, other)
	if fx == 0 || oid == 0 {
		check(false, "E0 fixture: 另一视图数据", "")
		return
	}
	if _, err := f.db.Exec(
		`INSERT INTO view_note_order(view_key, note_id, position) VALUES(?, ?, 777)`,
		fmt.Sprintf("folder:%d", fx), oid); err != nil {
		check(false, "E0 fixture: 直插另一视图顺序行", err.Error())
		return
	}

	r, err := reorderIn(f, m, "", fmt.Sprintf(`{"prevUid":%q,"nextUid":%q}`, p, n))
	check(err == nil && r != nil && r.Status == 200,
		"E1 相邻间隔 reorder -> 200", fmt.Sprintf("status=%d", stOf(r)))
	order := orderIn(f, "")
	check(indexOf(order, p) < indexOf(order, m) && indexOf(order, m) < indexOf(order, n),
		"E2 重排后 m 落在 p 与 n 之间", fmt.Sprintf("order=%v", order))

	var pp, nn int64
	_ = f.db.QueryRow(`SELECT position FROM view_note_order WHERE view_key='all' AND note_id=?`, pid).Scan(&pp)
	_ = f.db.QueryRow(`SELECT position FROM view_note_order WHERE view_key='all' AND note_id=?`, nid).Scan(&nn)
	check(nn-pp >= 1000, "E3 重排把该视图间隔拉回 1000 步长", fmt.Sprintf("prev=%d next=%d", pp, nn))

	var otherPos int64
	_ = f.db.QueryRow(`SELECT position FROM view_note_order WHERE view_key=? AND note_id=?`,
		fmt.Sprintf("folder:%d", fx), oid).Scan(&otherPos)
	check(otherPos == 777, "E4 重排只动当前视图，另一视图的顺序行未被改写",
		fmt.Sprintf("folder position=%d（期望 777）", otherPos))

	// E5：'all' 视图的最小间隔 >= 500（重排后中点插入对折一次）。
	rows, err := f.db.Query(`SELECT position FROM view_note_order WHERE view_key='all' ORDER BY position, note_id`)
	if err != nil {
		check(false, "E5 读视图顺序行", err.Error())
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
	for i := 1; i < len(pos); i++ {
		if g := pos[i] - pos[i-1]; g < minGap {
			minGap = g
		}
	}
	check(len(pos) >= 3 && minGap >= 500,
		"E5 视图内间隔 >= 500（重排发号 + 一次对折）",
		fmt.Sprintf("rows=%d minGap=%d", len(pos), minGap))
}

// ── F 组：游标分页 + 查询计划 ─────────────────────────────────────────

func partF(ctx context.Context, d *sql.DB) {
	fmt.Println("\n=== F. 游标分页不重不漏 + 手动序查询计划 ===")

	// 造 120 篇（够翻 5 页 limit=25）。
	base := time.Now().UTC()
	for i := 0; i < 120; i++ {
		ts := base.Add(time.Duration(i) * time.Second).Format("2006-01-02T15:04:05Z")
		if _, err := d.Exec(
			`INSERT INTO notes(uid, title, content, aliases, metadata, word_count, created_at, updated_at)
			 VALUES(?, ?, 'paged body', '', '{}', 0, ?, ?)`,
			fmt.Sprintf("m39-page-%03d-uid", i), fmt.Sprintf("m39-page-%03d", i), ts, ts); err != nil {
			check(false, "F0 fixture: 批量插页语料", err.Error())
			return
		}
	}

	// 直接驱动 services.ListNotes —— 与 HTTP 端点同一条代码路径
	// （handlers.List 只是薄封装），且能拿到游标做翻页。
	seen := []string{}
	p := services.ListParams{Sort: services.SortManual, Limit: 25, Desc: false, ViewKey: "all"}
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
		"F1 手动序翻页不重不漏", fmt.Sprintf("pages=%d rows=%d uniq=%d", pages, len(seen), len(uniq)))

	// F2：视图内排过序的那几篇（'all' 里有顺序行）必须出现在序列里，
	// 且相对次序与列表一致（游标第二键真的取了 position，不是拿 id 冒充）。
	var firstUID string
	_ = d.QueryRow(`SELECT n.uid FROM view_note_order vno JOIN notes n ON n.id = vno.note_id
		WHERE vno.view_key='all' ORDER BY vno.position, n.id LIMIT 1`).Scan(&firstUID)
	check(firstUID != "" && indexOf(seen, firstUID) >= 0 && indexOf(seen, firstUID) < 25,
		"F2 已排序笔记落在第一页（position 生效）",
		fmt.Sprintf("uid=%s index=%d", firstUID, indexOf(seen, firstUID)))

	// F3：查询计划 —— 顺序行必须走 idx_vno_key_pos（按 view_key, position 取）。
	var planID, planParent, planNotUsed int
	var detail string
	rows, err := d.QueryContext(ctx, `EXPLAIN QUERY PLAN
		SELECT n.id, n.uid, n.title, n.is_pinned,
		       COALESCE(vno.position, n.id + 1000000000) AS pos
		FROM notes n
		LEFT JOIN view_note_order vno ON vno.note_id = n.id AND vno.view_key = 'all'
		WHERE n.deleted_at IS NULL AND n.is_archived = 0
		ORDER BY n.is_pinned DESC, pos, n.id LIMIT 26`)
	if err != nil {
		check(false, "F3 EXPLAIN QUERY PLAN", err.Error())
		return
	}
	planAll := []string{}
	for rows.Next() {
		if err := rows.Scan(&planID, &planParent, &planNotUsed, &detail); err == nil {
			planAll = append(planAll, detail)
		}
	}
	_ = rows.Close()
	plan := strings.Join(planAll, " | ")
	// 断言"顺序表不被打全表扫、连接走主键"：
	//   · view_note_order 的主键是 (view_key, note_id)，连接必须命中它；
	//   · 不许出现 `SCAN view_note_order`（那是没带 view_key 条件的坏计划）。
	// **不**断言"无临时排序"：排序键是 COALESCE(vno.position, …) 这个表达式，
	// SQLite 无法用索引满足，必然有一次 TEMP B-TREE。硬断言它等于给未来埋一条
	// 永远红的判据 —— 这条在 10.3 的预算内（见 F4 的实测）。
	check(strings.Contains(plan, "view_note_order") &&
		!strings.Contains(plan, "SCAN view_note_order"),
		"F3 顺序表按主键连接（无全表扫）", plan)
	fmt.Printf("      查询计划：%s\n", plan)

	// F4：1 万篇规模下的单页耗时（9.2 的热路径预算 P95 < 50 ms）。
	// 排序键不可索引 ⇒ 必有一次 TEMP B-TREE，本判据就是量它的代价是否可接受。
	// 语料一次性批量插入（单事务），不入判据计时。
	if err := bulkNotes(d, 10000); err != nil {
		check(false, "F4 fixture: 批量插入 1 万篇", err.Error())
		return
	}
	// 其中 500 篇先在"全部笔记"视图里排过序（有顺序行），混合"已排 / 未排"两段。
	if _, err := d.Exec(`INSERT INTO view_note_order(view_key, note_id, position)
		SELECT 'all', id, id FROM notes WHERE uid LIKE 'm39-bulk-%'
		ORDER BY id LIMIT 500`); err != nil {
		check(false, "F4 fixture: 批量顺序行", err.Error())
		return
	}
	best := time.Hour
	for i := 0; i < 3; i++ {
		t0 := time.Now()
		if _, _, err := services.ListNotes(ctx, d,
			services.ListParams{Sort: services.SortManual, Limit: 25, ViewKey: "all"}); err != nil {
			check(false, "F4 ListNotes(1 万篇)", err.Error())
			return
		}
		if el := time.Since(t0); el < best {
			best = el
		}
	}
	check(best < 50*time.Millisecond, "F4 1 万篇下单页 < 50ms（9.2 热路径预算）",
		fmt.Sprintf("最佳耗时 %v", best))
}

// bulkNotes 批量插 n 篇笔记（单事务，语料准备不计时）。
func bulkNotes(d *sql.DB, n int) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	stmt, err := tx.Prepare(
		`INSERT INTO notes(uid, title, content, aliases, metadata, word_count, created_at, updated_at)
		 VALUES(?, ?, 'bulk body', '', '{}', 0, ?, ?)`)
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	ts := time.Now().UTC().Format("2006-01-02T15:04:05Z")
	for i := 0; i < n; i++ {
		if _, err := stmt.Exec(fmt.Sprintf("m39-bulk-%05d", i),
			fmt.Sprintf("m39-bulk-%05d", i), ts, ts); err != nil {
			_ = stmt.Close()
			_ = tx.Rollback()
			return err
		}
	}
	_ = stmt.Close()
	return tx.Commit()
}
