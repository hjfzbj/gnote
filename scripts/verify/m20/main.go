// Command m20 是 M2.0（认证骨架）+ M2.1（文件夹与模板）的**黑盒**验证程序。
//
// 用法：go run ./scripts/verify/m20
//
// **黑盒的含义**：只通过 HTTP 打真实的 gin 引擎（routes.New 装配出来的那个），
// 用 net/http/httptest 起一个真实监听的服务，发真实请求、校验真实响应。
// 不直接调 services 的内部函数做断言，也不新增任何 _test.go（项目纪律）。
//
// 覆盖：
// A 组：5.1 / 6.1 五个认证端点 + 5.17.2 探活
// B 组：5.15.1 七个文件夹端点（含 B12：名字中的空格保留）
// C 组：5.15.3 四个模板端点（含四份内置模板、C9：删除后不复活）
// D 组：3.2 错误码：UNAUTHENTICATED / TOKEN_VERSION_MISMATCH / RATE_LIMITED / INVALID_ARGUMENT / NOT_FOUND
// E 组：审查修正回归 —— 重启复用 JWT 密钥（F1）/ 静态资源缓存头（F8）/ 伪造 X-Forwarded-For 仍受限流（F2）
//
// 退出码 0 = 全部通过；非 0 = 有不符合期望的项（会打印 ✗ 行）。
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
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

var failed int

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "验证程序自身出错:", err)
		os.Exit(2)
	}
	if failed > 0 {
		fmt.Printf("\n结论：M2.0/M2.1 未通过 —— %d 项不符合期望\n", failed)
		os.Exit(1)
	}
	fmt.Println("\n结论：M2.0/M2.1 通过 —— 认证、探活、文件夹、模板全部符合方案书")
}

func run() error {
	ctx := context.Background()
	dir, err := os.MkdirTemp("", "gnote-m20-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }()

	store, err := db.OpenWithMigrations(ctx, dir)
	if err != nil {
		return err
	}
	defer func() { _ = store.Close() }()

	if err := services.EnsureBuiltinTemplates(ctx, store.DB, services.NowISO()); err != nil {
		return err
	}
	// 收件箱系统文件夹（5.2 + 7.4 标注"(M2.1)"）。
	//
	// 【本轮修复】原先只在 cmd/server/main.go 里调用，验证程序漏了这一步，
	// 于是 B0b 拿到空树而失败，且 B0c/B0d 因被 `if inboxID > 0` 包住而**静默跳过**。
	// 验证程序必须复刻真实启动序列，否则测的不是产品行为。
	if _, err := services.EnsureInboxFolder(ctx, store.DB, services.NowISO()); err != nil {
		return err
	}

	// 【审查修正 F1 的验证】**不硬编码密钥**，改为走真实的 config.Load：
	// 第一次调用生成并落盘，第二次调用模拟"重启"，两者必须拿到同一把密钥。
	//
	// 副作用提示：config.Load 会在**可执行文件所在目录**生成 notes-server.env
	// （11.4.2 的首次启动行为）。用 `go run` 时那是 go 的临时构建目录，无害。
	cfgA, err := config.Load("", dir)
	if err != nil {
		return err
	}
	cfgB, err := config.Load("", dir) // 模拟重启
	if err != nil {
		return err
	}

	// 11.1 的 SPA 回退需要一个 fs.FS。这里放两份文件：
	//   index.html          —— 入口（应 no-cache）
	//   assets/app-abc.js   —— 模拟 Vite 的哈希文件名产物（应 immutable，见 11.1）
	// 用内存 FS 避免依赖 web/dist，同时让 NoRoute 分支可被真实触达（D1、E2 会用到）。
	dist := fstest.MapFS{
		"index.html":        &fstest.MapFile{Data: []byte("<html>index</html>")},
		"assets/app-abc.js": &fstest.MapFile{Data: []byte("console.log(1)")},
	}
	engine := routes.New(routes.Deps{DB: store.DB, Secret: cfgA.JWTSecret, Cfg: cfgA, Dist: dist})
	srv := httptest.NewServer(engine)
	defer srv.Close()

	// 客户端**不自动跟随重定向**，且自带 CSRF 头（5.1.1）。
	// 超时给到 30s：5.1 规定 bcrypt cost 12（不可降），慢机器上一次 setup 可能接近
	// 数秒。放宽超时只是避免**无谓的抖动**，不会把真失败判成通过 —— 真挂起时仍会
	// 超时并打印 ✗（Setup 曾因事务内误用主池而自死锁，正是这样暴露的）。
	c := &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}

	fmt.Println("=== A. 5.1 / 6.1 认证端点 + 5.17.2 探活 ===")
	// 登录端点按 IP 限流 5 次/分钟（5.1），因此**整个程序只登录必要的次数**，
	// 后续各部分复用同一个 token —— 否则限流会在 B/C/D 之前就把登录打光。
	tok := partA(c, srv.URL)

	fmt.Println("\n=== B. 5.15.1 文件夹端点 ===")
	partB(c, srv.URL, tok)

	fmt.Println("\n=== C. 5.15.3 模板端点 ===")
	partC(c, srv.URL, tok, store)

	fmt.Println("\n=== D. 3.2 错误码 ===")
	partD(c, srv.URL, tok)

	fmt.Println("\n=== E. 重启 / 缓存 / 限流加固（审查修正的回归）===")
	partE(c, srv.URL, tok, cfgA, cfgB, store, dist)

	return nil
}

// ── 请求辅助 ──────────────────────────────────────────────────────────

type resp struct {
	Status int
	Body   []byte
	Cookie string
	Header http.Header
}

// do 发一个请求。withClientHeader 控制是否带 X-Notes-Client（CSRF 头）。
func do(c *http.Client, method, url, body, cookie string, withClientHeader bool) (*resp, error) {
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
	if withClientHeader {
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
	out := &resp{Status: res.StatusCode, Body: b, Header: res.Header}
	for _, ck := range res.Cookies() {
		if ck.Name == "auth_token" {
			out.Cookie = ck.Value
			break
		}
	}
	return out, nil
}

func post(c *http.Client, url, body, cookie string) (*resp, error) {
	return do(c, http.MethodPost, url, body, cookie, true)
}

func get(c *http.Client, url, cookie string) (*resp, error) {
	return do(c, http.MethodGet, url, "", cookie, true)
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

// codeOf 从响应体取出 error.code。
func codeOf(b []byte) string {
	var v struct {
		Error *struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal(b, &v)
	if v.Error == nil {
		return ""
	}
	return v.Error.Code
}

func login(c *http.Client, base, password string) string {
	r, err := post(c, base+"/api/auth/login", fmt.Sprintf(`{"password":%q}`, password), "")
	if err != nil || r.Status != http.StatusOK {
		return ""
	}
	return r.Cookie
}

// ── A. 认证 ───────────────────────────────────────────────────────────

// partA 跑 5.1 / 6.1 的五个端点与 5.17.2 探活，返回改密后重新登录拿到的 token，
// 供 B / C / D 复用（登录端点限流 5 次/分钟，不能反复登录）。
func partA(c *http.Client, base string) string {
	// A1 首次设置模式：status 返回 needsSetup=true
	r, err := get(c, base+"/api/auth/status", "")
	if err != nil {
		check(false, "A1 status 可访问", err.Error())
		return ""
	}
	var st struct {
		Data struct {
			Authenticated bool `json:"authenticated"`
			NeedsSetup    bool `json:"needsSetup"`
		} `json:"data"`
	}
	_ = json.Unmarshal(r.Body, &st)
	check(r.Status == 200 && st.Data.NeedsSetup && !st.Data.Authenticated,
		"A1 首次设置模式 needsSetup=true", fmt.Sprintf("status=%d body=%s", r.Status, r.Body))

	// A2 setup 成功 → 201
	r, err = post(c, base+"/api/auth/setup", `{"password":"first-pass"}`, "")
	if err != nil {
		check(false, "A2 setup", err.Error())
		return ""
	}
	// 若这里超时或 500，**先查是不是事务内误用了主池**：WithWriteTx 闭包内只能用
	// conn，用 d 会自死锁（两池 MaxOpenConns=1），表现为请求挂起后返回 500。
	check(r.Status == 201, "A2 setup → 201（6.1）",
		fmt.Sprintf("status=%d %s —— 若超时/500，查 WithWriteTx 闭包内是否用了 d 而非 conn", r.Status, r.Body))

	// A3 setup 再次调用 → 409（端点永久关闭，11.4.2 的安全边界）
	r, _ = post(c, base+"/api/auth/setup", `{"password":"another"}`, "")
	check(r.Status == 409, "A3 setup 二次调用 → 409（永久关闭）",
		fmt.Sprintf("status=%d code=%s", r.Status, codeOf(r.Body)))

	// A4 无 Cookie 访问业务端点 → 401 UNAUTHENTICATED（5.1 验收 B①）
	r, _ = get(c, base+"/api/folders/tree", "")
	check(r.Status == 401 && codeOf(r.Body) == "UNAUTHENTICATED",
		"A4 无 Cookie → 401 UNAUTHENTICATED", fmt.Sprintf("status=%d code=%s", r.Status, codeOf(r.Body)))

	// A5 错误密码 → 401
	r, _ = post(c, base+"/api/auth/login", `{"password":"wrong"}`, "")
	check(r.Status == 401, "A5 错误密码 → 401", fmt.Sprintf("status=%d", r.Status))

	// A6+A7 正确密码 → 200 + Set-Cookie，且 Cookie 属性符合 5.1.1。
	// 合并成一次登录：登录端点限流 5 次/分钟，不能为看响应头再打一次。
	r, err = post(c, base+"/api/auth/login", `{"password":"first-pass"}`, "")
	if err != nil {
		check(false, "A6 登录", err.Error())
		return ""
	}
	tok := r.Cookie
	check(r.Status == 200 && tok != "", "A6 登录后拿到 Cookie", fmt.Sprintf("status=%d", r.Status))

	var httpOnly, sameSite bool
	for _, line := range r.Header.Values("Set-Cookie") {
		if !strings.Contains(line, "auth_token=") {
			continue
		}
		low := strings.ToLower(line)
		httpOnly = httpOnly || strings.Contains(low, "httponly")
		sameSite = sameSite || strings.Contains(low, "samesite=strict")
	}
	check(httpOnly, "A7a Cookie httpOnly（5.1.1）", "Set-Cookie 缺 HttpOnly")
	check(sameSite, "A7b Cookie SameSite=Strict（5.1.1 CSRF 第一道）", "Set-Cookie 缺 SameSite=Strict")

	// A8 带 Cookie 访问业务端点 → 200
	r, _ = get(c, base+"/api/folders/tree", tok)
	check(r.Status == 200, "A8 带 Cookie → 200", fmt.Sprintf("status=%d", r.Status))

	// A9 5.17.2 探活：只校验签名与 exp → 204 且 no-store
	r, _ = get(c, base+"/api/ping", tok)
	check(r.Status == 204 && strings.Contains(r.Header.Get("Cache-Control"), "no-store"),
		"A9 ping → 204 + Cache-Control: no-store",
		fmt.Sprintf("status=%d cc=%q", r.Status, r.Header.Get("Cache-Control")))

	// A10 ping 无 Cookie → 401（探活仍需有效会话）
	r, _ = get(c, base+"/api/ping", "")
	check(r.Status == 401, "A10 ping 无 Cookie → 401", fmt.Sprintf("status=%d", r.Status))

	// A11 改密 → 204，且**旧 token 立即失效**（401 TOKEN_VERSION_MISMATCH，5.1 验收 B④）
	r, _ = post(c, base+"/api/auth/change-password",
		`{"oldPassword":"first-pass","newPassword":"second-pass"}`, tok)
	check(r.Status == 204, "A11a 改密 → 204", fmt.Sprintf("status=%d", r.Status))

	r, _ = get(c, base+"/api/folders/tree", tok)
	check(r.Status == 401 && codeOf(r.Body) == "TOKEN_VERSION_MISMATCH",
		"A11b 改密后旧 token → 401 TOKEN_VERSION_MISMATCH",
		fmt.Sprintf("status=%d code=%s", r.Status, codeOf(r.Body)))

	// A12 新密码可登录（第 2 次登录）
	tok2 := login(c, base, "second-pass")
	check(tok2 != "", "A12 新密码可登录", "登录失败")

	// A13 登出 → 204，且**不**递增 token_version（5.1：只有改密才让所有设备下线）
	r, _ = post(c, base+"/api/auth/logout", "", tok2)
	check(r.Status == 204, "A13a 登出 → 204", fmt.Sprintf("status=%d", r.Status))
	r, _ = get(c, base+"/api/folders/tree", tok2)
	check(r.Status == 200, "A13b 登出不使 token 失效（老 Cookie 仍可用）",
		fmt.Sprintf("status=%d —— 5.1 规定只有改密才让所有设备下线", r.Status))

	// A14 CSRF：非 GET/HEAD 缺 X-Notes-Client → 403（5.1.1 第二道）
	//
	// 【审查修正 M2.8-A21】原断言 401，随行为契约改为 403：方案书 5.1.1 正文写
	// "缺失返回 401"，而 10 章验收 B① 写"→ 403"，按行业标准与验收条款取 403
	// （理由见 internal/middleware/middleware.go 的 CSRF）。
	// 这条断言是**唯一**受影响的历史用例：它是 m20（M2.0 批次）里对同一中间件的断言，
	// 行为改了就必须同步改，否则回归必挂。
	r2, err := do(c, http.MethodPost, base+"/api/auth/login", `{"password":"second-pass"}`, "", false)
	if err != nil {
		check(false, "A14 CSRF 头缺失", err.Error())
	} else {
		check(r2.Status == 403 && codeOf(r2.Body) == "FORBIDDEN",
			"A14 非 GET 缺 X-Notes-Client → 403 FORBIDDEN",
			fmt.Sprintf("status=%d code=%s", r2.Status, codeOf(r2.Body)))
	}

	// A15 GET 不需要 CSRF 头（中间件只拦非 GET/HEAD）
	r2, _ = do(c, http.MethodGet, base+"/api/auth/status", "", "", false)
	check(r2.Status == 200, "A15 GET 不需要 CSRF 头 → 200", fmt.Sprintf("status=%d", r2.Status))

	return tok2
}

// ── B. 文件夹 ─────────────────────────────────────────────────────────

func partB(c *http.Client, base, tok string) {
	if tok == "" {
		check(false, "B0 复用 partA 的 token", "token 为空，跳过 B 组")
		return
	}

	// B0b 收件箱系统文件夹（5.2 + 7.4）：存在且 is_system=true
	r0, _ := get(c, base+"/api/folders/tree", tok)
	var inboxID int64
	var tb struct {
		Data []struct {
			ID       int64  `json:"id"`
			Name     string `json:"name"`
			IsSystem bool   `json:"isSystem"`
		} `json:"data"`
	}
	_ = json.Unmarshal(r0.Body, &tb)
	for _, n := range tb.Data {
		if n.IsSystem {
			inboxID = n.ID
		}
	}
	check(inboxID > 0, "B0b 收件箱系统文件夹存在（isSystem=true）", string(r0.Body))

	// B0c 收件箱不可删除、不可重命名（5.2：系统文件夹）
	//
	// 【本轮修复】这两项原先被 `if inboxID > 0` 包住：B0b 一失败它们就**整块消失**，
	// 既不打印 OK 也不打印 ✗ —— 这正是"静默跳过"的陷阱（看起来只错了 1 项，实际 3 项）。
	// 现在无条件执行：拿不到 inboxID 时明确报 ✗ 并说明是 B0b 的连带，绝不当作通过。
	if inboxID == 0 {
		check(false, "B0c 删除收件箱 → 400", "因 B0b 未拿到收件箱 id 而无法执行（不作通过）")
		check(false, "B0d 重命名收件箱 → 400", "因 B0b 未拿到收件箱 id 而无法执行（不作通过）")
	} else {
		rr, _ := do(c, http.MethodDelete, base+fmt.Sprintf("/api/folders/%d", inboxID), "", tok, true)
		check(rr.Status == 400, "B0c 删除收件箱 → 400", fmt.Sprintf("status=%d", rr.Status))
		rr, _ = do(c, http.MethodPut, base+fmt.Sprintf("/api/folders/%d", inboxID),
			`{"name":"换个名"}`, tok, true)
		check(rr.Status == 400, "B0d 重命名收件箱 → 400", fmt.Sprintf("status=%d", rr.Status))
	}

	// B1 创建根文件夹
	r, err := post(c, base+"/api/folders", `{"name":"工作"}`, tok)
	if err != nil {
		check(false, "B1 创建文件夹", err.Error())
		return
	}
	var created struct {
		Data struct {
			ID int64 `json:"id"`
		} `json:"data"`
	}
	_ = json.Unmarshal(r.Body, &created)
	root := created.Data.ID
	check(r.Status == 201 && root > 0, "B1 创建文件夹 → 201 + id", fmt.Sprintf("status=%d body=%s", r.Status, r.Body))

	// B2 创建子文件夹
	r, _ = post(c, base+"/api/folders", fmt.Sprintf(`{"name":"会议","parentId":%d}`, root), tok)
	var child struct {
		Data struct {
			ID int64 `json:"id"`
		} `json:"data"`
	}
	_ = json.Unmarshal(r.Body, &child)
	sub := child.Data.ID
	check(r.Status == 201 && sub > 0, "B2 创建子文件夹 → 201", fmt.Sprintf("status=%d", r.Status))

	// B3 树形列表包含两级关系
	r, _ = get(c, base+"/api/folders/tree", tok)
	var tree struct {
		Data []struct {
			ID        int64  `json:"id"`
			Name      string `json:"name"`
			NoteCount int    `json:"noteCount"`
			IsSystem  bool   `json:"isSystem"`
			Children  []struct {
				ID   int64  `json:"id"`
				Name string `json:"name"`
			} `json:"children"`
		} `json:"data"`
	}
	_ = json.Unmarshal(r.Body, &tree)
	found := false
	hasChild := false
	for _, n := range tree.Data {
		if n.ID == root {
			found = true
			for _, ch := range n.Children {
				if ch.ID == sub {
					hasChild = true
				}
			}
		}
	}
	check(found && hasChild, "B3 树含父子关系", fmt.Sprintf("body=%s", r.Body))
	// children 必须是数组（不能是 null），否则前端渲染会崩。
	check(strings.Contains(string(r.Body), `"children":[]`) ||
		strings.Contains(string(r.Body), `"children":[{`),
		"B3b children 是数组而非 null", string(r.Body))

	// B4 路径（面包屑）：子 → 根
	r, _ = get(c, base+fmt.Sprintf("/api/folders/%d/path", sub), tok)
	var path struct {
		Data []struct {
			ID int64 `json:"id"`
		} `json:"data"`
	}
	_ = json.Unmarshal(r.Body, &path)
	orderOK := len(path.Data) == 2 && path.Data[0].ID == root && path.Data[1].ID == sub
	check(r.Status == 200 && orderOK, "B4 path 顺序为 根→子", fmt.Sprintf("status=%d body=%s", r.Status, r.Body))

	// B5 重命名
	r, _ = do(c, http.MethodPut, base+fmt.Sprintf("/api/folders/%d", sub), `{"name":"周会"}`, tok, true)
	check(r.Status == 204, "B5 重命名 → 204", fmt.Sprintf("status=%d", r.Status))
	r, _ = get(c, base+"/api/folders/tree", tok)
	check(strings.Contains(string(r.Body), "周会"), "B5b 重命名生效", string(r.Body))

	// B6 移动到自身子树 → 400（成环检测）
	r, _ = do(c, http.MethodPut, base+fmt.Sprintf("/api/folders/%d/move", root),
		fmt.Sprintf(`{"parentId":%d}`, sub), tok, true)
	check(r.Status == 400 && codeOf(r.Body) == "INVALID_ARGUMENT",
		"B6 移动到自身子树 → 400", fmt.Sprintf("status=%d code=%s", r.Status, codeOf(r.Body)))

	// B7 移动到根（parentId=null）→ 204
	r, _ = do(c, http.MethodPut, base+fmt.Sprintf("/api/folders/%d/move", sub), `{"parentId":null}`, tok, true)
	check(r.Status == 204, "B7 移动到根 → 204", fmt.Sprintf("status=%d", r.Status))

	// B8 重排：把 sub 放到 root 之前
	r, _ = do(c, http.MethodPut, base+fmt.Sprintf("/api/folders/%d/reorder", sub),
		fmt.Sprintf(`{"beforeId":%d}`, root), tok, true)
	check(r.Status == 204, "B8 重排 → 204", fmt.Sprintf("status=%d", r.Status))
	r, _ = get(c, base+"/api/folders/tree", tok)
	var tree2 struct {
		Data []struct {
			ID int64 `json:"id"`
		} `json:"data"`
	}
	_ = json.Unmarshal(r.Body, &tree2)
	// 树里还有收件箱系统文件夹（5.2），因此不能断言 sub 排在第一位，
	// 只断言 **sub 排在 root 之前**（这才是 beforeId 的语义）。
	posSub, posRoot := -1, -1
	for i, n := range tree2.Data {
		if n.ID == sub {
			posSub = i
		}
		if n.ID == root {
			posRoot = i
		}
	}
	check(posSub >= 0 && posRoot >= 0 && posSub < posRoot,
		"B8b 重排后 sub 排在 root 之前", fmt.Sprintf("sub@%d root@%d body=%s", posSub, posRoot, r.Body))

	// B9 不存在的文件夹 → 404
	r, _ = get(c, base+"/api/folders/999999/path", tok)
	check(r.Status == 404 && codeOf(r.Body) == "NOT_FOUND",
		"B9 不存在的文件夹 → 404", fmt.Sprintf("status=%d code=%s", r.Status, codeOf(r.Body)))

	// B10 非法 id → 400
	r, _ = get(c, base+"/api/folders/abc/path", tok)
	check(r.Status == 400 && codeOf(r.Body) == "INVALID_ARGUMENT",
		"B10 非法 id → 400", fmt.Sprintf("status=%d code=%s", r.Status, codeOf(r.Body)))

	// B12 【审查修正 F5】名字内部的空格必须保留（不能只保留 trim 后的首尾清理）
	r, _ = post(c, base+"/api/folders", `{"name":"我的 模板"}`, tok)
	check(r.Status == 201, "B12a 创建含空格的文件夹 → 201", fmt.Sprintf("status=%d", r.Status))
	r, _ = get(c, base+"/api/folders/tree", tok)
	check(strings.Contains(string(r.Body), "我的 模板"),
		"B12b 名字中的空格被保留（非 TrimSpace 之外的删除）", string(r.Body))

	// B11 删除：子文件夹移入回收站的笔记语义（本批无笔记，只验删除本身）
	r, _ = do(c, http.MethodDelete, base+fmt.Sprintf("/api/folders/%d", root), "", tok, true)
	check(r.Status == 204, "B11 删除根文件夹 → 204", fmt.Sprintf("status=%d", r.Status))
	r, _ = get(c, base+"/api/folders/tree", tok)
	var tree3 struct {
		Data []struct {
			ID int64 `json:"id"`
		} `json:"data"`
	}
	_ = json.Unmarshal(r.Body, &tree3)
	gone := true
	for _, n := range tree3.Data {
		if n.ID == root {
			gone = false
		}
	}
	check(gone, "B11b 删除后不再出现在树里（子文件夹被 CASCADE）", string(r.Body))
}

// ── C. 模板 ───────────────────────────────────────────────────────────

func partC(c *http.Client, base, tok string, store *db.Store) {
	if tok == "" {
		check(false, "C0 复用 partA 的 token", "token 为空，跳过 C 组")
		return
	}

	// C1 四份内置模板存在
	r, err := get(c, base+"/api/templates", tok)
	if err != nil {
		check(false, "C1 模板列表", err.Error())
		return
	}
	var list struct {
		Data []struct {
			ID        int64  `json:"id"`
			Name      string `json:"name"`
			IsBuiltin bool   `json:"isBuiltin"`
			Content   string `json:"content"`
		} `json:"data"`
	}
	_ = json.Unmarshal(r.Body, &list)
	want := map[string]bool{"空白": false, "会议记录": false, "读书笔记": false, "每日复盘": false}
	for _, t := range list.Data {
		if _, ok := want[t.Name]; ok {
			want[t.Name] = true
		}
	}
	all := true
	for k, v := range want {
		if !v {
			all = false
			fmt.Printf("       缺少内置模板：%s\n", k)
		}
	}
	check(r.Status == 200 && all && len(list.Data) == 4,
		"C1 四份内置模板齐全（5.15.3）", fmt.Sprintf("status=%d 共%d份", r.Status, len(list.Data)))

	// C2 内置模板是纯 GFM：不含 frontmatter / 自定义容器
	nonGFM := false
	for _, t := range list.Data {
		if strings.HasPrefix(strings.TrimSpace(t.Content), "---") {
			nonGFM = true
		}
		if strings.Contains(t.Content, ":::") {
			nonGFM = true
		}
	}
	check(!nonGFM, "C2 内置模板不含非 GFM 语法", "发现 frontmatter(---) 或 ::: 容器")

	// C3 创建模板 → 201
	r, _ = post(c, base+"/api/templates", `{"name":"我的模板","content":"# hi"}`, tok)
	var tc struct {
		Data struct {
			ID int64 `json:"id"`
		} `json:"data"`
	}
	_ = json.Unmarshal(r.Body, &tc)
	check(r.Status == 201 && tc.Data.ID > 0, "C3 创建模板 → 201", fmt.Sprintf("status=%d", r.Status))

	// C4 修改模板 → 204
	r, _ = do(c, http.MethodPut, base+fmt.Sprintf("/api/templates/%d", tc.Data.ID),
		`{"name":"我的模板2","content":"# hi2"}`, tok, true)
	check(r.Status == 204, "C4 修改模板 → 204", fmt.Sprintf("status=%d", r.Status))

	// C5 列表含修改后的名字
	r, _ = get(c, base+"/api/templates", tok)
	check(strings.Contains(string(r.Body), "我的模板2"), "C5 修改生效", string(r.Body))

	// C6 删除 → 204
	r, _ = do(c, http.MethodDelete, base+fmt.Sprintf("/api/templates/%d", tc.Data.ID), "", tok, true)
	check(r.Status == 204, "C6 删除模板 → 204", fmt.Sprintf("status=%d", r.Status))

	// C7 删除不存在的 → 404
	r, _ = do(c, http.MethodDelete, base+"/api/templates/999999", "", tok, true)
	check(r.Status == 404, "C7 删除不存在模板 → 404", fmt.Sprintf("status=%d", r.Status))

	// C9 【审查修正 F6】删掉一份内置模板后，重新种子化**不得**让它复活
	r, _ = get(c, base+"/api/templates", tok)
	var lb struct {
		Data []struct {
			ID        int64  `json:"id"`
			Name      string `json:"name"`
			IsBuiltin bool   `json:"isBuiltin"`
		} `json:"data"`
	}
	_ = json.Unmarshal(r.Body, &lb)
	var delID int64
	var delName string
	for _, t := range lb.Data {
		if t.IsBuiltin && t.Name == "空白" {
			delID, delName = t.ID, t.Name
		}
	}
	if delID == 0 {
		check(false, "C9 找到内置模板「空白」", string(r.Body))
	} else {
		rr, _ := do(c, http.MethodDelete, base+fmt.Sprintf("/api/templates/%d", delID), "", tok, true)
		check(rr.Status == 204, "C9a 删除内置模板 → 204", fmt.Sprintf("status=%d", rr.Status))

		// 模拟"重启后再次种子化"（main 启动时就是这么调的）。
		if err := services.EnsureBuiltinTemplates(context.Background(), store.DB, services.NowISO()); err != nil {
			check(false, "C9b 重新种子化", err.Error())
		} else {
			r2, _ := get(c, base+"/api/templates", tok)
			check(!strings.Contains(string(r2.Body), fmt.Sprintf(`"name":%q`, delName)),
				"C9b 重新种子化后已删除的内置模板**不复活**（F6）", string(r2.Body))
		}
	}

	// C8 空名称 → 400
	r, _ = post(c, base+"/api/templates", `{"name":"  ","content":"x"}`, tok)
	check(r.Status == 400 && codeOf(r.Body) == "INVALID_ARGUMENT",
		"C8 空白名称 → 400", fmt.Sprintf("status=%d code=%s", r.Status, codeOf(r.Body)))
}

// ── D. 错误码与边界 ───────────────────────────────────────────────────

func partD(c *http.Client, base, tok string) {
	// D1 未知 /api/ 路径 → 404 且是 JSON（11.1：**不**回退成 SPA 的 index.html，
	// 否则前端 fetch 拿到 HTML 后 JSON 解析失败，排查成本极高）
	r, err := get(c, base+"/api/nope", "")
	if err != nil {
		check(false, "D1 未知接口", err.Error())
		return
	}
	isJSON := strings.HasPrefix(strings.TrimSpace(string(r.Body)), "{")
	check(r.Status == 404 && isJSON,
		"D1 未知 /api/ 路径 → 404 JSON（不回退 HTML）",
		fmt.Sprintf("status=%d body=%.60s", r.Status, r.Body))

	// D2 登录限流：连打错误密码直到出现 429（5.1：5 次/分钟）
	//
	// 这一组**故意放在最后**：连续失败达 10 次后会进入加倍退避（1 分钟起），
	// 之后的登录请求都会被拒。B / C / D 的其余用例都不再登录，故不受影响。
	var limited *resp
	seq := []int{}
	for i := 0; i < 15 && limited == nil; i++ {
		rr, err2 := post(c, base+"/api/auth/login", `{"password":"definitely-wrong"}`, "")
		if err2 != nil {
			check(false, "D2 登录限流", err2.Error())
			break
		}
		seq = append(seq, rr.Status)
		if rr.Status == 429 {
			limited = rr
		}
	}
	if limited == nil {
		check(false, "D2 连续失败登录触发 429 RATE_LIMITED", fmt.Sprintf("状态码序列=%v", seq))
	} else {
		check(true, "D2 连续失败登录触发 429 RATE_LIMITED", "")
		// D3 只在确实拿到 429 时才有意义；不做"没触发就当通过"的分支。
		check(limited.Header.Get("Retry-After") != "",
			"D3 429 响应带 Retry-After", "429 缺 Retry-After 头")
	}

	// D4 请求体非法 JSON → 400 INVALID_ARGUMENT
	r2, _ := post(c, base+"/api/folders", `{"name":`, tok)
	check(r2.Status == 400 && codeOf(r2.Body) == "INVALID_ARGUMENT",
		"D4 非法 JSON → 400 INVALID_ARGUMENT", fmt.Sprintf("status=%d code=%s", r2.Status, codeOf(r2.Body)))

	// D5 文件夹名为空 → 400
	r2, _ = post(c, base+"/api/folders", `{"name":""}`, tok)
	check(r2.Status == 400, "D5 空文件夹名 → 400", fmt.Sprintf("status=%d", r2.Status))

	// D6 父文件夹不存在 → 404 NOT_FOUND
	r2, _ = post(c, base+"/api/folders", `{"name":"x","parentId":999999}`, tok)
	check(r2.Status == 404 && codeOf(r2.Body) == "NOT_FOUND",
		"D6 父文件夹不存在 → 404", fmt.Sprintf("status=%d code=%s", r2.Status, codeOf(r2.Body)))

	// D7 重排未提供锚点 → 400（beforeId / afterId 必须且只能提供一个）
	// 【本轮修复】原先硬编码 /folders/1：收件箱初始化后 id=1 就是**系统文件夹**，
	// 打过去会因"系统文件夹不可操作"返回 400 —— 与本用例要验的"缺锚点参数"无关，
	// 是**假通过**。改为现建一个普通文件夹再重排，命中真正的参数校验分支。
	var d7 struct {
		Data struct {
			ID int64 `json:"id"`
		} `json:"data"`
	}
	rc, _ := post(c, base+"/api/folders", `{"name":"D7锚点校验"}`, tok)
	_ = json.Unmarshal(rc.Body, &d7)
	if d7.Data.ID == 0 {
		check(false, "D7 重排缺少 beforeId/afterId → 400", "无法创建用于校验的文件夹，跳过（不作通过）")
	} else {
		r2, _ := do(c, http.MethodPut, base+fmt.Sprintf("/api/folders/%d/reorder", d7.Data.ID), `{}`, tok, true)
		check(r2.Status == 400, "D7 重排缺少 beforeId/afterId → 400", fmt.Sprintf("status=%d", r2.Status))
	}
}

// ── E. 审查修正项的回归 ───────────────────────────────────────────────

// partE 覆盖本轮审查发现并修复的项，其中 E1 / E3 是**端到端**验证：
// 不读内部字段，只看第二个进程实例上的 HTTP 表现。
func partE(c *http.Client, base, tok string,
	cfgA, cfgB *config.Config, store *db.Store, dist fs.FS) {

	// E1 【审查修正 F1】重启后必须复用同一把 JWT 密钥 ——
	// 否则每次重启所有 token 失效、用户都要重新登录。
	//
	// 做法：用第二次 config.Load 拿到的密钥（cfgB）起一个"重启后的服务"，
	// 拿第一个服务的 token 去打它 —— 仍应 200。
	engine2 := routes.New(routes.Deps{
		DB: store.DB, Secret: cfgB.JWTSecret, Cfg: cfgB, Dist: dist,
	})
	srv2 := httptest.NewServer(engine2)
	defer srv2.Close()

	check(cfgA.JWTSecret != "" && cfgA.JWTSecret == cfgB.JWTSecret,
		"E1a 两次 config.Load 拿到同一把密钥", "密钥为空或两次不一致")

	r, _ := get(c, srv2.URL+"/api/folders/tree", tok)
	check(r.Status == 200,
		"E1b 重启后旧 token 仍然有效（端到端）",
		fmt.Sprintf("status=%d —— 若 401，说明重启换了密钥（F1 回归）", r.Status))

	// E2 【审查修正 F8】11.1 的缓存头
	rr, _ := do(c, http.MethodGet, base+"/assets/app-abc.js", "", "", false)
	cc := rr.Header.Get("Cache-Control")
	check(rr.Status == 200 && strings.Contains(cc, "immutable"),
		"E2a 哈希静态资源 → Cache-Control 含 immutable（11.1）",
		fmt.Sprintf("status=%d cc=%q", rr.Status, cc))

	// 注意：不能直接 GET /index.html —— Go 的 http.ServeFile 对以 "/index.html"
	// 结尾的请求会 **301 重定向到 "./"**（标准库行为，非本项目逻辑）。
	// 故这里请求 "/"，由 serveSPA 映射为 index.html 后返回 200。
	rr, _ = do(c, http.MethodGet, base+"/", "", "", false)
	cc = rr.Header.Get("Cache-Control")
	check(rr.Status == 200 && strings.Contains(cc, "no-cache"),
		"E2b index.html（经 / 访问）→ no-cache（11.1）", fmt.Sprintf("status=%d cc=%q", rr.Status, cc))

	// E3 【审查修正 F2】伪造 X-Forwarded-For **不能**绕过登录限流。
	//
	// 若服务信任代理头，换一个 IP 就会拿到全新的限流器 → 这里会返回 401（口令错）
	// 而不是 429；不信任则仍是同一个真实 IP → 429。
	req, _ := http.NewRequest(http.MethodPost, base+"/api/auth/login",
		strings.NewReader(`{"password":"definitely-wrong"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Notes-Client", "1")
	req.Header.Set("X-Forwarded-For", "203.0.113.77")
	res, err := c.Do(req)
	if err != nil {
		check(false, "E3 伪造 X-Forwarded-For", err.Error())
	} else {
		defer func() { _ = res.Body.Close() }()
		check(res.StatusCode == 429,
			"E3 伪造 X-Forwarded-For 仍是 429（限流未被绕过）",
			fmt.Sprintf("status=%d —— 401 说明 ClientIP 被伪造头欺骗（F2 回归）", res.StatusCode))
	}
}
