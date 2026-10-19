// Command m33 是第 3 批（M3.3 编辑器与保存链路，含 5.17 离线与保存可靠性）
// 的黑盒验证程序。
//
// 用法：go run ./scripts/verify/m33
//
// 按项目纪律"只做黑盒验收、禁止新增白盒测试代码"，断言分两类：
//
//	· **真实 HTTP**：打 routes.New 装配出来的 gin 引擎（与生产同一条装配路径）；
//	· **独立读取源码**：前端没有可被 Go import 的形态，只能读源文件判定约定。
//
// 源码级判定每条都在注释里写明**它防的是什么**——读源码做断言最容易退化成
// "字符串在不在"，那样改坏实现也能通过（本批前面几轮已多次踩到，见报告）。
// 因此凡"存在性"判据一律跑在**剥离注释后**的文本上。
//
// **无法自动化、已标注为手工项**（见 docs/M3.3_验证步骤.md）：
// 真实断网下的探活退避、浏览器原生 beforeunload 对话框、QuotaExceededError
// 的真实触发、草稿在页面重开后的恢复交互。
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
	"regexp"
	"strconv"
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
	fmt.Println("结论：M3.3 通过 —— 离线新建 / 探活 / 冲突载荷 / 保存链路约定 全部符合方案书")
}

// ── 断言工具 ─────────────────────────────────────────────────────────

func check(ok bool, name, detail string) {
	total++
	if ok {
		fmt.Printf("  %-62s OK\n", name)
		return
	}
	failed++
	fmt.Printf("  %-62s ✗ %s\n", name, detail)
}

func readFile(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(b)
}

// stripComments 去掉 /* */、// 与 HTML 注释。
//
// 本批多轮教训：注释里常完整复述修复方案（"暂无文件夹""先落草稿"等），
// 未剥离时"存在性/不存在性"判据会被注释满足 —— 实现改坏照样绿。
func stripComments(s string) string {
	s = regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(s, "")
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
	dir, err := os.MkdirTemp("", "gnote-m33-*")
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
	if r, err := do(c, http.MethodPost, srv.URL+"/api/auth/setup", `{"password":"m33-pass"}`, ""); err != nil {
		return err
	} else if r.Status != 201 && r.Status != 409 {
		return fmt.Errorf("setup 失败: status=%d", r.Status)
	}
	lr, err := do(c, http.MethodPost, srv.URL+"/api/auth/login", `{"password":"m33-pass"}`, "")
	if err != nil {
		return err
	}
	if lr.Cookie == "" {
		return fmt.Errorf("登录未拿到 Cookie")
	}
	f := &fixture{c: c, base: srv.URL, tok: lr.Cookie, db: store.DB}

	partA(f)
	partB(root)
	partC(root)
	partD(root)
	partE(root)
	partF(root)
	partG(root)
	partH(root)
	fmt.Println("\n=== I. 编辑器增强与内置图床（5.13 / 5.10.2：第 15 章审查补录入 M3.3）===")
	partI(root)
	partN(root)
	partS(root)
	partW(root)
	return nil
}

// partA 后端契约（真实 HTTP）。
func partA(f *fixture) {
	fmt.Println("\n=== A. 保存链路后端契约（5.17.2 / 5.17.3 / 3.1）===")

	// 5.17.2：GET /api/ping → 204，是判定"已恢复"的唯一依据。
	pr, err := fget(f, "/api/ping")
	if err != nil || pr == nil {
		check(false, "A1 GET /api/ping（5.17.2 探活端点）", fmt.Sprintf("err=%v", err))
	} else {
		check(pr.Status == 204, "A1 GET /api/ping → 204（5.17.2）", fmt.Sprintf("status=%d", pr.Status))
	}

	// 5.17.3 离线新建：POST /api/notes 携带客户端预生成的 uid。
	const goodUID = "AAAAAAAAAAAAAAAAAAAAAA" // 22 字符 base64url
	cr, err := fpost(f, "/api/notes", fmt.Sprintf(
		`{"title":"离线新建","content":"正文","uid":%q}`, goodUID))
	if err != nil || cr == nil {
		check(false, "A2 携带 uid 新建 → 201", fmt.Sprintf("err=%v", err))
	} else {
		check(cr.Status == 201, "A2 携带 uid 新建 → 201（5.17.3 离线新建）",
			fmt.Sprintf("status=%d", cr.Status))
		d := dataOf(cr.Body)
		got, _ := d["uid"].(string)
		check(got == goodUID, "A2 服务端沿用客户端提交的 uid",
			fmt.Sprintf("want=%s got=%s", goodUID, got))
	}

	// 格式不符 → 400 INVALID_ARGUMENT。
	br, err := fpost(f, "/api/notes", `{"title":"x","content":"","uid":"bad!!"}`)
	if err != nil || br == nil {
		check(false, "A3 非法 uid → 400", fmt.Sprintf("err=%v", err))
	} else {
		check(br.Status == 400 && errCode(br.Body) == "INVALID_ARGUMENT",
			"A3 非法 uid → 400 INVALID_ARGUMENT",
			fmt.Sprintf("status=%d code=%s", br.Status, errCode(br.Body)))
	}

	// 已存在 → 409 UID_EXISTS（客户端重新生成后重试一次即可）。
	xr, err := fpost(f, "/api/notes", fmt.Sprintf(
		`{"title":"dup","content":"","uid":%q}`, goodUID))
	if err != nil || xr == nil {
		check(false, "A4 重复 uid → 409", fmt.Sprintf("err=%v", err))
	} else {
		check(xr.Status == 409 && errCode(xr.Body) == "UID_EXISTS",
			"A4 重复 uid → 409 UID_EXISTS（5.17.3）",
			fmt.Sprintf("status=%d code=%s", xr.Status, errCode(xr.Body)))
	}

	// 6.2：GET 响应必须含 deletedAt（前端据此判定只读态，4.10）。
	gr, err := fget(f, "/api/notes/"+goodUID)
	if err != nil || gr == nil {
		check(false, "A5 GET 单篇含 deletedAt", fmt.Sprintf("err=%v", err))
	} else {
		d := dataOf(gr.Body)
		_, has := d["deletedAt"]
		check(has, "A5 GET 单篇响应含 deletedAt（4.10 只读态判据）",
			fmt.Sprintf("keys=%v", keysOf(d)))
	}

	// 3.1：并发 PUT → 409 且响应携带 server 段（冲突弹窗需要两版正文）。
	nr, err := fpost(f, "/api/notes", `{"title":"冲突用例","content":"v1"}`)
	if err != nil || nr == nil || nr.Status != 201 {
		check(false, "A6 夹具：创建冲突用例", fmt.Sprintf("status=%d", st(nr)))
	} else {
		nd := dataOf(nr.Body)
		cuid, _ := nd["uid"].(string)
		ver := numOf(nd["version"])
		// 第一次 PUT 成功（推进到 ver+1）。
		p1, err := fput(f, "/api/notes/"+cuid,
			fmt.Sprintf(`{"title":"冲突用例","content":"v2","version":%d}`, int(ver)))
		if err != nil || p1 == nil || p1.Status != 200 {
			check(false, "A6 首次 PUT → 200", fmt.Sprintf("status=%d", st(p1)))
		} else {
			// 第二次用**旧 version** 提交，应命中乐观锁返回 409。
			p2, err := fput(f, "/api/notes/"+cuid,
				fmt.Sprintf(`{"title":"冲突用例","content":"v3","version":%d}`, int(ver)))
			if err != nil || p2 == nil {
				check(false, "A7 旧 version 再次 PUT → 409", fmt.Sprintf("err=%v", err))
			} else {
				check(p2.Status == 409 && errCode(p2.Body) == "VERSION_CONFLICT",
					"A7 过期 version → 409 VERSION_CONFLICT（5.2 乐观锁）",
					fmt.Sprintf("status=%d code=%s", p2.Status, errCode(p2.Body)))
				var env struct {
					Server struct {
						Version float64 `json:"version"`
						Content string  `json:"content"`
					} `json:"server"`
				}
				_ = json.Unmarshal(p2.Body, &env)
				check(env.Server.Content != "" && env.Server.Version > 0,
					"A8 409 响应携带 server 段（3.1 冲突弹窗依赖它）",
					fmt.Sprintf("server=%+v", env.Server))
			}
		}
	}

	// 4.10：回收站笔记的 deletedAt 非空。
	tr, err := fpost(f, "/api/notes", `{"title":"待删除","content":"x"}`)
	if err != nil || tr == nil || tr.Status != 201 {
		check(false, "A9 夹具：创建待删除笔记", fmt.Sprintf("status=%d", st(tr)))
	} else {
		td := dataOf(tr.Body)
		duid, _ := td["uid"].(string)
		_, _ = fput(f, "/api/notes/"+duid+"/trash", "")
		dr, err := fget(f, "/api/notes/"+duid)
		if err != nil || dr == nil {
			check(false, "A9 回收站笔记 deletedAt 非空", fmt.Sprintf("err=%v", err))
		} else {
			d := dataOf(dr.Body)
			v := d["deletedAt"]
			check(v != nil, "A9 回收站笔记 deletedAt 非空（4.10 只读态）",
				fmt.Sprintf("deletedAt=%v", v))
		}
	}

	// 5.17.8 验收 C⑫：PRAGMA synchronous 读回值为 2（FULL），不是 1。
	var syncVal int
	if err := f.db.QueryRow(`PRAGMA synchronous`).Scan(&syncVal); err != nil {
		check(false, "A10 PRAGMA synchronous = 2（FULL，8.2）", fmt.Sprintf("err=%v", err))
	} else {
		check(syncVal == 2, "A10 PRAGMA synchronous = 2（FULL，8.2）",
			fmt.Sprintf("got=%d", syncVal))
	}
}

func st(r *resp) int {
	if r == nil {
		return 0
	}
	return r.Status
}

func numOf(v interface{}) float64 {
	if f, ok := v.(float64); ok {
		return f
	}
	return 0
}

func keysOf(m map[string]interface{}) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// partB 前端约定（读源码）。
func partB(root string) {
	fmt.Println("\n=== B. 保存链路前端约定（5.17）===")

	read := func(rel string) (string, string) {
		raw := readFile(filepath.Join(root, rel))
		return raw, stripComments(raw)
	}

	outboxRaw, outboxCode := read("web/src/sync/outbox.ts")
	saveRaw, saveCode := read("web/src/sync/save.ts")
	connRaw, connCode := read("web/src/sync/connection.ts")
	lifeRaw, lifeCode := read("web/src/sync/lifecycle.ts")
	_, appCode := read("web/src/App.vue")
	_, editorCode := read("web/src/views/NoteEditorView.vue")
	conflictRaw, _ := read("web/src/components/ConflictDialog.vue")

	check(outboxCode != "", "B0 web/src/sync/outbox.ts 存在（5.17.3 队列 + 5.17.4 草稿）", "缺失")
	check(lifeCode != "", "B0 web/src/sync/lifecycle.ts 存在（5.17.5 三道拦截）", "缺失")

	// 5.17.1：navigator.onLine 不得单独作为离线判据。
	// 判据：全文不得出现 "if (navigator.onLine" / "return navigator.onLine" 这类
	// 直接把它当结论的写法。本实现只在 online/offline 事件里作加速信号。
	badOnLine := regexp.MustCompile(`(if\s*\(\s*!?\s*navigator\.onLine|return\s+navigator\.onLine)`)
	check(!badOnLine.MatchString(connCode) && !badOnLine.MatchString(saveCode),
		"B1 navigator.onLine 未被单独用作离线判据（5.17.1）",
		"存在直接以 navigator.onLine 作为结论的分支")

	// 5.17.2：离线态的解除依据是 GET /api/ping。
	check(strings.Contains(connCode, `api.get('/api/ping')`),
		"B2 离线态由 GET /api/ping 解除（5.17.2 唯一依据）",
		"探活未走 /api/ping")

	// 5.17.2：退避含 ±20% 抖动（多标签/多设备同时恢复时会打出一片请求）。
	check(strings.Contains(connCode, "0.8") && strings.Contains(connCode, "0.4"),
		"B3 探活退避含 ±20% 抖动（5.17.2）", "未见抖动实现")

	// 5.17.4：草稿写入位于 fetch 之前。
	// 判据钉住"实现所在函数体"内的顺序：先 enqueue（内含 writeDraft）再 putOnce。
	//
	// 注意实现不在 save() 里：save() 只是互斥薄包装（登记在途 Promise 后转调
	// saveItem），函数体内既无 enqueue 也无 putOnce。
	//
	// 三处坑，都踩过：
	//   1. 函数名猜成 "export async function save(" —— 实际**没有** async，
	//      Index 返回 -1 后静默回退全文查找，命中 putOnce 的函数定义（在文件
	//      前部），把正确实现判红。
	//   2. 不可用 strings.Index(saveCode, "putOnce(")——定义在调用之前。
	//   3. 也不可以只在 enqueue 之后找 putOnce——那样"enqueue 之前还发了一次
	//      请求"的写法也能通过，而它恰恰是本条要防的。
	// 正确做法：按优先级定位实现所在的函数体再比较；**定位失败必须报红**，
	// 不得静默回退全文（那会重蹈坑 1）。
	saveBody := ""
	saveWhich := ""
	for _, sig := range []string{
		"async function saveItem(",
		"export async function save(",
		"export function save(",
	} {
		if k := strings.Index(saveCode, sig); k >= 0 {
			rest := saveCode[k:]
			if e := strings.Index(rest, "\nexport "); e > 0 {
				rest = rest[:e]
			}
			saveBody = rest
			saveWhich = strings.TrimSuffix(sig, "(")
			break
		}
	}
	if saveBody == "" {
		check(false, "B4 草稿落盘在请求之前（5.17.4 写入顺序）",
			"未能定位 save/saveItem 函数体（禁止回退全文查找，见坑 1）")
	} else {
		iEnqueue := strings.Index(saveBody, "outbox.enqueue(")
		iPut := strings.Index(saveBody, "putOnce(")
		check(iEnqueue >= 0 && iPut > iEnqueue,
			"B4 草稿落盘在请求之前（5.17.4 写入顺序）",
			fmt.Sprintf("%s 函数体内 enqueue@%d putOnce@%d", saveWhich, iEnqueue, iPut))
	}

	// 5.17.3：出队在 200 之后，且随后删草稿。
	iAdvance := strings.Index(saveCode, "outbox.advanceBase(")
	iDequeue := strings.Index(saveCode, "outbox.dequeue(")
	check(iAdvance >= 0 && iDequeue > iAdvance,
		"B5 成功后再出队并删草稿（顺序不可颠倒，5.17.3）",
		fmt.Sprintf("advanceBase@%d dequeue@%d", iAdvance, iDequeue))

	// 5.17.3：基准推进必须同时写 version / content / title。
	check(strings.Contains(outboxCode, "it.baseVersion = version") &&
		strings.Contains(outboxCode, "it.baseContent = content") &&
		strings.Contains(outboxCode, "it.baseTitle = title"),
		"B6 基准推进同步 version+baseContent+baseTitle（5.17.3）",
		"缺其中一项会导致 409 或三方比较失去基准")

	// 5.17.3：outbox 快照含 baseContent / baseTitle / isNew。
	check(strings.Contains(outboxRaw, "baseContent: string") &&
		strings.Contains(outboxRaw, "baseTitle: string") &&
		strings.Contains(outboxRaw, "isNew: boolean"),
		"B7 outbox 快照含 baseContent/baseTitle/isNew（5.17.3）", "字段缺失")

	// 5.17.3：三方比较——不得"拿到新 version 就直接 PUT"。
	// 判据：resolveAndPut 内必须同时出现 sameLocal 与 sameBase 两个比较分支。
	check(strings.Contains(saveCode, "sameLocal") && strings.Contains(saveCode, "sameBase"),
		"B8 flush 走三方比较（禁止拿新 version 直接 PUT，5.17.3）",
		"未见三方比较分支")

	// 5.17.5：keepalive + CSRF 头，且未用 sendBeacon。
	check(strings.Contains(lifeCode, "keepalive: true") || strings.Contains(saveCode, "keepalive: true"),
		"B9 最后一次 flush 用 fetch(keepalive:true)（5.17.5）", "未见 keepalive")
	check(strings.Contains(saveRaw, `'X-Notes-Client': '1'`) ||
		strings.Contains(saveRaw, `"X-Notes-Client": "1"`),
		"B9 keepalive 请求带 X-Notes-Client（5.1：sendBeacon 无法带自定义头）",
		"缺 CSRF 头")
	check(!strings.Contains(stripComments(lifeRaw), "sendBeacon") &&
		!strings.Contains(saveCode, "sendBeacon"),
		"B10 未使用 navigator.sendBeacon（5.17.5 明令禁止）", "出现了 sendBeacon")

	// 5.17.5：未使用 unload 事件（会破坏 bfcache 且移动端常不触发）。
	check(!regexp.MustCompile(`addEventListener\(\s*['"]unload['"]`).MatchString(lifeCode),
		"B11 未注册 unload 事件（5.17.5：会破坏 bfcache）", "出现了 unload 监听")

	// 5.17.5：beforeunload 脏时注册、保存后移除（动态注册）。
	check(strings.Contains(lifeCode, "addEventListener('beforeunload'") &&
		strings.Contains(lifeCode, "removeEventListener('beforeunload'"),
		"B12 beforeunload 动态注册/移除（5.17.5）", "未见成对注册与移除")

	// 5.17.5：三道拦截在应用根级注册（不在编辑器组件内）。
	check(strings.Contains(appCode, "installLifecycle()"),
		"B13 三道拦截在应用根级注册（App.vue，5.17.5）",
		"未在根组件注册——会漏掉「离开编辑器后关页面」这条路径")

	// 5.17.4：草稿恢复判定不得含时间戳比较。
	// 判据：不得出现拿**草稿侧** updatedAt 与**服务端侧** updatedAt 的大小比较
	// （时钟漂移会让该条件恒不成立 → 恢复提示永不出现 → 兜底形同虚设）。
	//
	// 注意区分：outbox 内部"本地快照之间"的比较（同 uid 取最新一份、LRU 淘汰）
	// 是必要实现，比较双方都属于快照自身。宽泛地禁止一切 `updatedAt <op> updatedAt`
	// 会把这些正确代码一并判红，必须按变量名区分两侧。
	// 判据：出现时间戳大小比较时，只要表达式里带服务端侧标识（note/server/res/
	// sv/data/remote），就是"草稿 vs 服务端"的互比，违规。
	//
	// 为什么不用"两侧变量名都属本地快照"的白名单法：右侧常写成 note.value.updatedAt
	// 这类多层访问，`(\w+)\.updatedAt` 抓不到第二层，变异会漏网（已实测）。
	tsCmp := regexp.MustCompile(`\w+\.updatedAt\s*(?:[<>]=?)\s*[^\n]*?updatedAt`)
	serverSide := regexp.MustCompile(`\b(note|server|res|sv|data|remote)\b`)
	badCmp := ""
	for _, src := range []string{editorCode, outboxCode} {
		for _, m := range tsCmp.FindAllString(src, -1) {
			if serverSide.MatchString(m) {
				badCmp += " | " + m
			}
		}
	}
	check(badCmp == "",
		"B14 草稿恢复判定不含时间戳比较（5.17.4）",
		"存在草稿与服务端的时间戳互比"+badCmp)

	// 3.1：冲突弹窗三个出口，"另存为副本"调用 POST /api/notes。
	check(strings.Contains(conflictRaw, "另存为副本") &&
		regexp.MustCompile(`api\.post\(\s*'/api/notes'`).MatchString(conflictRaw),
		"B15 冲突弹窗含「另存为副本」且走 POST /api/notes（3.1）",
		"缺该出口——它是唯一能保住本地内容不被永久丢弃的分支")

	// 4.4.2.4：保存状态六态齐全。
	for _, st := range []string{"'synced'", "'saving'", "'dirty'", "'deferred'", "'conflict'", "'error'"} {
		check(strings.Contains(connRaw, st), "B16 syncState 含 "+st+"（4.4.2.4 六态）", "缺失")
	}

}

/**
 * C 组：本轮审查修复项的回归断言（均为源码级，黑盒不可达）。
 *
 * 判据一律跑在**剥离注释后**的文本上——本文件多处注释复述了修复方案，
 * 不剥离的话"字符串在注释里、实现被改坏"也能通过。
 */
func partC(root string) {
	fmt.Println()
	fmt.Println("=== C. 审查修复回归（源码级，黑盒不可达）===")

	ob := stripComments(readFile(filepath.Join(root, "web/src/sync/outbox.ts")))
	sv := stripComments(readFile(filepath.Join(root, "web/src/sync/save.ts")))
	ev := stripComments(readFile(filepath.Join(root, "web/src/views/NoteEditorView.vue")))
	cn := stripComments(readFile(filepath.Join(root, "web/src/sync/connection.ts")))
	av := stripComments(readFile(filepath.Join(root, "web/src/App.vue")))

	// R1：草稿必须持久化 isNew，否则离线新建恢复后被误判"已删除"并丢弃。
	check(strings.Contains(ob, "isNew?: boolean"),
		"C1 草稿结构含 isNew 字段（5.17.3 离线新建的恢复依据）", "")
	check(strings.Contains(ob, "isNew: rec.isNew === true"),
		"C2 scanDrafts 读回 isNew（不得硬编码 false）", "")
	check(strings.Contains(ob, "isNew: it.isNew"),
		"C3 writeDraft 持久化 isNew", "")

	// R2：暂缓态下 keepalive 请求注定失败且浪费配额。
	check(strings.Contains(sv, "status().state === 'deferred'") && strings.Contains(sv, "if (deferred) continue"),
		"C4 flushOnHide 暂缓态只落草稿、不发请求（5.17.5）", "")

	// R3：两处注册会互相覆盖，离开编辑器后冲突弹窗失效。
	check(strings.Contains(sv, "export function setSaveHandlers(h: SaveHandlers): SaveHandlers"),
		"C5 setSaveHandlers 返回上一组处理器（便于交还）", "")
	check(strings.Contains(ev, "save.setSaveHandlers(prevHandlers)"),
		"C5b 编辑器卸载时交还处理器", "")

	// R4：切换笔记/离开编辑器必须 flush 这一拍。
	//
	// 形参随 4.4.2.1 的"手动 / 自动"分流改为显式 `false`（自动保存路径），
	// 故判据带实参；只钉 `void doSave()` 会与实际调用对不上而恒红。
	check(strings.Contains(ev, "if (dirty.value && !readOnly.value) void doSave(false)"),
		"C6 卸载时 flush 待执行的这一拍（1153 切换笔记立即 flush）", "")

	// R5：GET 404 且本地有草稿 = 离线新建，必须给恢复入口。
	check(strings.Contains(ev, "checkOrphanDraft()"),
		"C7 load 失败（404）时检查草稿（5.13 / 5.17.3）", "")
	//
	// 判据不钉 `isNew: true }` 这种连排版一起钉的写法：本批给 draftPrompt 加了
	// title 字段后对象改成多行，原判据立刻**假红**（代码是对的，判据过时）。
	// 要钉的是语义——孤儿草稿必须标记新建，否则恢复时会对一篇从未创建过的笔记
	// 发 PUT（只能拿到 404），而不是走 POST 携带原 uid。
	check(strings.Contains(ev, "isNew: true,"),
		"C7b 孤儿草稿标记为新建态", "")

	// R6：两次失败原因可能不同，须用第二次的错误归类。
	check(strings.Contains(sv, "const r2 = reasonOf(e2)"),
		"C8 重试后用第二次的错误归类 reason（5.17.1）", "")

	// ── 第 3 批补充（15.4 / 5652）：欢迎引导 WelcomeGuide.vue ──
	// 5652 明文：M3.2 阶段无"新建笔记"入口，空状态只能占位，**由本批以
	// WelcomeGuide.vue 收口**。缺了它会出现"两边都以为对方做了"而落空。
	wgPath := filepath.Join(root, "web/src/components/WelcomeGuide.vue")
	wg := stripComments(readFile(wgPath))
	lv := stripComments(readFile(filepath.Join(root, "web/src/views/NoteListView.vue")))

	_, statErr := os.Stat(wgPath)
	check(statErr == nil,
		"C9 第 3 批补充：WelcomeGuide.vue 存在（15.4 / 5652 由本批收口）", "")
	// 空状态必须是引导而非占位文案：靠 showWelcome 判定，且只在 ALL 筛选下。
	check(strings.Contains(lv, "<WelcomeGuide") && strings.Contains(lv, "showWelcome"),
		"C9a 列表空状态接入欢迎引导（4.10 表格：首次使用 → 欢迎引导）", "")
	check(strings.Contains(lv, "filter.value === ListFilter.ALL") &&
		strings.Contains(lv, "showWelcome = computed"),
		"C9b 引导只在全部筛选下出现（筛选无结果 ≠ 首次使用）", "")
	// 5.13 要求"不依赖后端新增字段"：判定只用列表总数，不得新增偏好/标记位。
	check(!strings.Contains(wg, "preferences") && !strings.Contains(wg, "/api/preferences"),
		"C9c 欢迎引导不依赖后端新增字段（5.13 明文要求）", "")
	// 5.17.3：离线创建失败必须落 isNew=true 的草稿，不得静默丢弃。
	//
	// 【入口统一后改钉列表】三处新建入口收成中间栏顶部那一枚之后，离线兜底
	// 随入口迁到 `NoteListView.createNoteInScope` —— 入口搬走而兜底没跟走，
	// 就等于把离线新建能力一起删了。判据必须跟着实现走，否则它钉的是一个
	// 已经没有入口的死文件（删掉 WelcomeGuide 里的兜底照样绿 = 假绿）。
	check(strings.Contains(lv, "isNew: true"),
		"C9d 离线新建失败落 isNew=true 草稿（5.17.0 原则 3 绝不静默丢弃；入口统一后由列表唯一入口承担）", "")

	// 4.12 全局规范：空状态「一律包含：一句说明 + 一个主操作按钮 +（可选）一句提示」。
	// 修复前筛选无结果只有一行 <p>，缺主操作按钮 —— 这是收口空状态时连带发现的。
	// 判据跑在剥离注释后的文本上，且钉住"空状态块内有 button"这个结构，
	// 只查 button 字样的话会被页面上其它按钮满足。
	check(regexp.MustCompile(`(?s)v-else-if="emptyText".*?<button`).MatchString(lv),
		"C10 筛选无结果态含主操作按钮（4.12 空状态规范）", "")
	// 主操作必须真的回到全部筛选，而不是一个装饰性按钮。
	check(strings.Contains(lv, "setFilter(ListFilter.ALL)"),
		"C10a 空状态主操作按钮回到全部筛选（4.10「试试清空筛选」）", "")

	// ---- 以下为编辑器四项交互缺陷的回归断言（黑盒不可达，仅源码级）----

	// 默认进入应为预览态。钉住 ref 的初值字面量，只查 "preview" 字样会被
	// 模板里的按钮文案满足。
	//
	// 【本轮变更】模式由二态扩为三态（补 4.4.2.3 的分屏），故判据同时钉住
	// 三态类型与默认初值 —— 只钉 'preview' 的话，"把分屏删掉退回二态"
	// 也能通过，本批补的分屏就白补了。
	check(strings.Contains(ev, "type Mode = 'edit' | 'preview' | 'split'") &&
		strings.Contains(ev, "ref<Mode>('preview')"),
		"C11 默认进入为预览模式，且模式含分屏三态（4.4.2.3）", "")

	// 预览→编辑正文消失：宿主 div 被 v-else 卸载而 view 未重建。
	// 必须同时有销毁与重建两侧，缺一侧都不算修好。
	check(strings.Contains(ev, "watch(mode,") &&
		strings.Contains(ev, "destroyEditor()") &&
		strings.Contains(ev, "buildEditor()"),
		"C12 模式切换会销毁并重建编辑器（切回编辑正文不丢）", "")

	// 预览态是只读上下文：标题与保存入口都必须拦住。
	//
	// 【M3.3 第五轮改写】预览态的标题**不再是输入框**——用户实测反馈"预览模式
	// 标题框可以被聚焦，且聚焦后外面有一层虚线"，而行业标准（Obsidian / Notion /
	// Bear 的阅读视图）标题均为静态文本，与"预览态正文编辑区不出现"同一口径。
	// 故 input 改为 v-if="mode !== 'preview'"，预览态渲染 <h1 class="title-text">；
	// 保存按钮的禁用条件不变。判据从"钉 readonly 表达式"改为"钉静态标题 + 禁用"。
	check(strings.Contains(ev, `<h1 v-else class="title-text">`) &&
		strings.Contains(ev, `v-if="mode !== 'preview'"`) &&
		strings.Contains(ev, `:readonly="readOnly"`) &&
		strings.Contains(ev, `:disabled="readOnly || mode === 'preview'"`),
		"C13 预览态标题是静态文本而非输入框，保存按钮仍禁用（预览态不是编辑上下文）", "")

	// 「动不动跳冲突」根因：用 note.version + 1 猜测新版本号，而该值是加载
	// 时的快照、从未被服务端响应更新 → 第二次保存必然 409。
	check(strings.Contains(ev, "outbox.confirmedVersion(uid.value)") &&
		!strings.Contains(ev, "?? 0) + 1"),
		"C14 版本号取服务端确认值（禁止用快照 +1 猜测）", "")

	// 只有 Ctrl+S 与防抖时，用户点向别处那一刻的改动会丢。
	check(strings.Contains(ev, "domEventHandlers") && strings.Contains(ev, "blur:"),
		"C15 编辑器失焦即保存", "")

	// —— 以下为第四轮（离线黄条 / 假冲突 / 状态栏被挤出）的回归 ——

	// 离线期间每敲一个字都 setState('dirty')，会把 deferred 打回 dirty：
	// 黄条（可见判据 = deferred/error）随之消失，告警一闪一闪。
	check(strings.Contains(ev, "markDirty()") && !strings.Contains(ev, "setState('dirty')"),
		"C16 击键用 markDirty 标记脏（不得用 setState('dirty') 覆盖暂缓态）", "")
	check(strings.Contains(cn, "export function markDirty()") &&
		strings.Contains(cn, "cur.state === 'deferred' || cur.state === 'error' || cur.state === 'conflict'"),
		"C17 markDirty 不覆盖 deferred/error/conflict（黄条必须常驻）", "")

	// 连接状态条是在流内的横幅，与 height:100% 的视图并列会超出视口，
	// 把编辑器底部状态栏挤出可视区 —— 表现为"黄条一出现状态栏就空白"。
	check(strings.Contains(av, `class="app-main"`) &&
		strings.Contains(av, ".app-main") &&
		strings.Contains(av, "flex: 1 1 auto") &&
		strings.Contains(av, "min-height: 0"),
		"C18 视图区为 flex 剩余高度（连接条出现时状态栏不被挤出视口）", "")

	// 探活恢复后的 flush 由连接层驱动，成功后不通知编辑器 → 编辑器仍持旧
	// version → 下一次自动保存 409 → 单机编辑却弹"内容已在其它设备编辑"。
	check(strings.Count(ev, "adoptBaseline()") >= 2 && strings.Contains(ev, "outbox.confirmedVersion(uid.value)"),
		"C19 编辑器跟进服务端确认版本（flush 成功后基准同步）", "")

	// flush 与 save 并发会用同一 baseVersion 各发一次 PUT，第二个必 409。
	check(strings.Contains(sv, "let flushing: Promise<boolean> | null = null") &&
		strings.Contains(sv, "if (flushing) return flushing") &&
		strings.Contains(sv, "if (savingNow) await savingNow"),
		"C20 flush/save 并发互斥（禁止同一 version 并发 PUT）", "")

	// 「已保存」必须淡出，否则与「未保存」无从区分（手动 2 判据）。
	check(strings.Contains(ev, "syncedFlash") &&
		strings.Contains(ev, "stDim") &&
		strings.Contains(ev, ".st.dim") &&
		strings.Contains(ev, "}, 2000)"),
		"C21 「已保存」2 s 后淡出（「未保存」常驻不淡出）", "")
}

/**
 * D 组：本轮补齐项的回归断言（均为源码级，黑盒不可达）。
 *
 * 背景：方案书 4.4.2 全节（含工具栏 12 按钮、分屏三态）、5.17.4 的 quota
 * 备份出口、5.13.1 的 `save` 键位、5.17.0 的预览区任务勾选、4.4.2.1 的收藏 /
 * 置顶，此前均**未落地**。本组把它们钉住，防止后续批次改动时悄悄回退。
 *
 * 判据一律跑在**剥离注释后**的文本上（理由同 C 组）。
 */
func partD(root string) {
	fmt.Println()
	fmt.Println("=== D. 本轮补齐项（4.4.2 / 5.17.4 / 5.13.1，源码级）===")

	ev := stripComments(readFile(filepath.Join(root, "web/src/views/NoteEditorView.vue")))
	sv := stripComments(readFile(filepath.Join(root, "web/src/sync/save.ts")))
	cn := stripComments(readFile(filepath.Join(root, "web/src/sync/connection.ts")))
	cb := stripComments(readFile(filepath.Join(root, "web/src/components/ConnectionBar.vue")))
	pv := stripComments(readFile(filepath.Join(root, "web/src/components/NotePreview.vue")))
	cmd := stripComments(readFile(filepath.Join(root, "web/src/editor/commands.ts")))
	ts := stripComments(readFile(filepath.Join(root, "web/src/ui/toast.ts")))
	bk := stripComments(readFile(filepath.Join(root, "web/src/sync/backup.ts")))
	pj := readFile(filepath.Join(root, "web/package.json"))

	// ── 4.4.2.2 工具栏 12 常驻 + 2 更多 ──
	//
	// 逐个钉 `case '<name>':` 而不是只数数组长度：长度对了但顺序或命令名写错
	// 照样绿，而 4.4.2.2 连顺序都写死了。
	//
	// 【第七轮】标题这一档由单一 `heading` 拆成 `heading1..heading4`（理由见
	// NoteEditorView 的 HEADING_BUTTONS 注释：常驻按钮数与"更多"项数都被方案书
	// 钉死，多出来的三档只能挂在同一个按钮位的下拉里）。占位的仍是 1 个按钮位。
	missing := ""
	for _, n := range []string{
		"bold", "italic", "strike", "highlight", "heading1",
		"heading2", "heading3", "heading4", "bullet",
		"ordered", "task", "quote", "inlineCode", "codeBlock", "link",
	} {
		if !strings.Contains(cmd, "case '"+n+"':") {
			missing += " " + n
		}
	}
	check(missing == "" && strings.Contains(ev, "MAIN_BUTTONS") && strings.Contains(ev, "MORE_BUTTONS"),
		"D1 工具栏 12 个常驻命令齐备（4.4.2.2）", "缺:"+missing)
	check(strings.Contains(cmd, "case 'image':") && strings.Contains(cmd, "case 'table':") &&
		strings.Contains(ev, "openMenu"),
		"D2 图片 / 表格进「更多」下拉（4.4.2.2）", "")

	// ── 第七轮（I 组）：标题四档 / 行级命令选区 / 有序编号 ───────────────
	//
	// 沿用每轮一个字母的惯例：F=第三轮、G=第四轮、H=第五六轮，本轮是 I。
	check(strings.Contains(ev, "HEADING_BUTTONS") && strings.Contains(ev, "kind: 'drop'") &&
		strings.Contains(ev, "openMenu"),
		"I1 标题仍是 1 个按钮位，H1–H4 走下拉（4.4.2.2 的 12 个不得变）", "")
	// 钉的是**实现手段**而不是现象：三个行级命令都必须自己显式给 selection，
	// 不能只 dispatch changes 了事。
	check(strings.Contains(cmd, "applyLineEdits(view, lines, edits)") &&
		strings.Contains(cmd, "selection: range.empty ? EditorSelection.cursor(from)"),
		"I2 行级命令显式计算新光标（不依赖 CM6 默认映射）", "")
	check(strings.Count(cmd, "applyLineEdits(") >= 4,
		"I3 标题 / 列表 / 任务全部经 applyLineEdits 出口", "")
	check(strings.Contains(cmd, "function toggleOrdered(") &&
		strings.Contains(cmd, "make: (i, indent) => `${indent}${start + i}. `"),
		"I4 有序列表逐行递增编号（不是每行插 1. ）", "")

	// ── 第七轮：性能（用户明确要求"性能优先"）──────────────────────────
	//
	// 钉的是**每次击键都要跑一遍**的热点路径，而不是一次性开销。
	check(strings.Contains(ev, "function syncPreview()") &&
		strings.Contains(ev, "if (mode.value === 'split') contentRef.value = currentText()"),
		"I5 非分屏时不做每击键一次的全量 toString（预览副本只在分屏被消费）", "")
	check(strings.Contains(ev, "statsTimer") &&
		strings.Contains(ev, "stats.value = { chars: charCount(t), words: wordCount(t) }"),
		"I6 字符 / 词数走 ref + 200ms 防抖（响应式 computed 会被永久缓存）", "")
	// querySelectorAll('[data-line]') 只允许剩一处：在 snapshotLineNodes 里随渲染
	// 刷新。**注意源码里带泛型实参** `querySelectorAll<HTMLElement>(` —— 按不带
	// 泛型的字面量去数会数出 0，判据恒红而实现其实是对的（同类坑见 0.6 节）。
	check(strings.Contains(ev, "snapshotLineNodes") &&
		strings.Count(ev, "querySelectorAll<HTMLElement>('[data-line]')") == 1,
		"I7 同步滚动读快照，不是每帧 querySelectorAll", "")
	check(strings.Contains(ev, "window.addEventListener('pointermove', onDividerMove)") &&
		strings.Contains(ev, "window.removeEventListener('pointermove', onDividerMove)"),
		"I8 pointermove 只在拖分隔条期间挂载", "")
	check(strings.Contains(cn, "if (cur.state === 'dirty') return"),
		"I9 markDirty 在已脏时不重复广播（省掉每击键一次的全订阅者重渲染）", "")

	// ── 4.4.2.3 分屏 ──
	check(strings.Contains(ev, "SPLIT_MIN_VIEWPORT_PX = 1440") &&
		strings.Contains(ev, "SPLIT_MIN_PANE_PX = 420"),
		"D3 分屏门槛：视口 ≥1440px、每栏 ≥420px（4.4.2.3）", "")
	check(strings.Contains(ev, "SPLIT_MIN_RATIO = 0.3") && strings.Contains(ev, "SPLIT_MAX_RATIO = 0.7"),
		"D4 分隔条拖动范围 30%–70%（4.4.2.3）", "")
	check(strings.Contains(ev, "if (m === 'split' && !splitAvailable.value)") &&
		strings.Contains(ev, "degradeNotice.value =") &&
		strings.Contains(ev, `class="degrade"`),
		"D5 宽度不足时不进分屏且降级**对用户可见**（4.4.2.3）", "")
	check(strings.Contains(ev, "editorScrolled") && strings.Contains(ev, "previewScrolled") &&
		strings.Contains(ev, "data-line"),
		"D6 分屏同步滚动按 data-line 双向映射（5.6 / 4.4.2.3）", "")

	// ── 4.4.2.1 / 4.4.2.4 自动保存的暂停与冲突分流 ──
	check(strings.Contains(ev, "applyAutoPause") &&
		strings.Contains(ev, "s.state === 'deferred' || s.state === 'error' || s.state === 'conflict'"),
		"D7 暂缓 / 错误 / 冲突态停止自动保存定时器（4.4.2.4）", "")
	check(strings.Contains(sv, "async function handleConflict(p: ConflictPayload, manual: boolean)") &&
		strings.Contains(sv, "if (manual)"),
		"D8 冲突呈现区分手动与自动（4.4.2.1）", "")
	check(strings.Contains(ev, "openConflict()") && strings.Contains(sv, "export function pendingConflict()"),
		"D9 自动保存 409 只留提示、点击才弹窗（4.4.2.1）", "")

	// ── 5.17.4 quota 与备份出口 ──
	check(strings.Contains(sv, "setState('error', 'quota')"),
		"D10 草稿写不进 → error(quota)，不得误报 disk_full（5.17.4）", "")
	check(strings.Contains(cn, "| 'quota'"), "D11 DeferReason 含 quota（4.4.2.4）", "")
	check(strings.Contains(cb, "复制正文") && strings.Contains(cb, "下载 .md") &&
		strings.Contains(cb, "copyContent") && strings.Contains(cb, "downloadMarkdown"),
		"D12 连接条在兜底失效时给出两个备份出口（4.12 / 5.17.4）", "")
	check(strings.Contains(ev, "onCopyBody") && strings.Contains(ev, "onDownloadBody") &&
		strings.Contains(ev, "showBackup"),
		"D13 状态栏 error 态同样给出两个备份出口（4.4.2.4）", "")
	check(strings.Contains(bk, "export function setBackupProvider") &&
		strings.Contains(ev, "setBackupProvider("),
		"D14 备份出口的正文由编辑器提供方注册（连接条拿不到正文）", "")

	// ── 5.13.1 save 键位 + 5.17.2 暂缓态反馈 ──
	check(strings.Contains(ev, "function onKeydown(e: KeyboardEvent)") &&
		strings.Contains(ev, "e.ctrlKey || e.metaKey") &&
		strings.Contains(ev, "onSaveShortcut"),
		"D15 Ctrl+S 保存键位已实现（5.13.1）", "")
	check(strings.Contains(ev, "await probeNow()") &&
		strings.Contains(ev, "仍无法连接，改动已保存在本地"),
		"D16 暂缓态按 Ctrl+S 立即探活且给明确答复（5.17.2）", "")

	// ── 5.17.0 预览区任务勾选 / 4.10 只读 disabled ──
	check(strings.Contains(ev, "onToggleTask") && strings.Contains(pv, "toggle-task") &&
		strings.Contains(pv, "data-line"),
		"D17 预览区任务勾选按 data-line 改正文并走保存（5.17.0）", "")
	check(strings.Contains(pv, "b.disabled = !!props.disabled"),
		"D18 只读态任务 checkbox 渲染为 disabled（4.10 / 手动 7）", "")

	// ── 4.4.2.1 收藏 / 置顶 ──
	check(strings.Contains(ev, "toggleFlag('pin')") && strings.Contains(ev, "toggleFlag('favorite')"),
		"D19 标题栏收藏 / 置顶两个图标开关（4.4.2.1）", "")

	// ── 5.17.2 探活 401 ──
	check(strings.Contains(cn, "status === 401") && strings.Contains(cn, "'auth_expired'") &&
		strings.Contains(cn, "onAuthExpired"),
		"D20 探活 401 走 auth_expired（先落草稿再跳登录，5.17.2）", "")

	// ── 4.12 Toast 全局规范 ──
	check(strings.Contains(ts, "MAX_VISIBLE = 2") &&
		strings.Contains(ts, "INFO_MS = 3000") &&
		strings.Contains(ts, "ERROR_MS = 5000"),
		"D21 Toast 最多 2 条堆叠、失败态 5 s（4.12）", "")

	// ── 依赖：废弃组件禁止再用 ──
	//
	// `lucide-vue-next` 已被作者标记为 deprecated（npm 提示改用 @lucide/vue）。
	// 判据同时钉"新包在"与"旧包不在"——只钉前者，旧包残留也会绿。
	check(strings.Contains(pj, "@lucide/vue") && !strings.Contains(pj, "lucide-vue-next"),
		"D22 图标库为 @lucide/vue，废弃的 lucide-vue-next 已移除", "")
	check(strings.Contains(ev, "from '@lucide/vue'"),
		"D23 编辑器从 @lucide/vue 引入图标", "")
}

// partE：手动 5 / 手动 6 暴露的四个缺陷（5.17.3 / 5.17.4）。
//
// 它们全都不是"功能没写"，而是"写了但在关键分支上没生效"——人工点浏览器能发现，
// 但复现一次要停服务、关标签、重启、再进页面，无法作为回归手段。因此这里做
// 源码级钉死，web/tests/draft-restore.test.ts 做行为级覆盖，两者互补：
// 静态断言钉"代码形态"，单元测试钉"运行时结果"。
func partE(root string) {
	fmt.Println()
	fmt.Println("=== E. 草稿恢复链路（手动 5 / 6 暴露的缺陷，源码级）===")

	ev := stripComments(readFile(filepath.Join(root, "web/src/views/NoteEditorView.vue")))
	sv := stripComments(readFile(filepath.Join(root, "web/src/sync/save.ts")))
	ob := stripComments(readFile(filepath.Join(root, "web/src/sync/outbox.ts")))

	// ── 缺陷 1：恢复的内容压根没进编辑器 ──
	//
	// 原实现是 `if (view) view.dispatch(...)`，而默认视图模式是 preview（4.4.2.3），
	// 此时编辑器宿主 div 未渲染、view 为 null —— 内容既不进编辑区也不进预览副本。
	// 必须走 setContentText，它在 view 缺失时也要更新 docText 与 contentRef。
	check(strings.Contains(ev, "setContentText(d.content)"),
		"E1 恢复草稿用 setContentText 写入（不得只在 view 存在时 dispatch）", "")
	check(strings.Contains(ev, "docText = text") && strings.Contains(ev, "contentRef.value = text"),
		"E2 setContentText 同时维护编辑镜像与预览副本（view 为 null 时也要更新）", "")

	// ── 缺陷 2：恢复直接 PUT，绕过 5.17.3 三方比较 ──
	//
	// 三个现象里的后两个（一恢复就弹冲突、之后每次打开都提示）都源于此：
	// 直接 PUT 撞 409 → 队列不清 → 草稿留着 → 下次打开又问一遍。
	check(strings.Contains(sv, "enqueueOnly?: boolean"),
		"E3 save 提供 enqueueOnly（只入队落草稿，不发请求）", "")
	check(strings.Contains(ev, "{ enqueueOnly: true }") && strings.Contains(ev, "await save.flush()"),
		"E4 恢复走「入队 → flush（三方比较）」，不得直接 PUT（5.17.3）", "")

	// ── 缺陷 3：暂缓态下继续输入，草稿不更新 ──
	//
	// 5.17.2 停的是发请求，不是停落盘。少了这条，草稿冻结在"进入暂缓那一刻"，
	// 用户恢复出来的正是已保存过的那份。
	check(strings.Contains(ob, "export function updateContent"),
		"E5 outbox 提供 updateContent（推进已有快照并落草稿）", "")
	check(strings.Contains(ev, "outbox.updateContent(uid.value, title.value, currentText())"),
		"E6 自动保存暂停期间继续输入仍要落草稿（5.17.0 的 RPO = 0）", "")
	check(strings.Contains(ob, "if (!it) return false"),
		"E7 updateContent 不得凭空入队（否则黄条与 beforeunload 误报）", "")

	// ── 缺陷 4：三方比较的基准判定 ──
	//
	// 草稿不持久化 baseContent（5.17.4 的 value 结构只含 baseVersion）。若拿空
	// 基准做 content 比较，每次恢复都会掉进"有别的写入"分支 → 恒弹冲突；若拿
	// 本次 GET 的内容填基准，则恒成立 → 静默覆盖他设备的改动（1.0 红线）。
	// 只剩 version 判定是安全的：version 单调递增，与我基准一致即证明期间无写入。
	check(strings.Contains(ob, "fromDraft?: boolean") && strings.Contains(ob, "fromDraft: true"),
		"E8 草稿来源的快照带 fromDraft 标记（5.17.4 不持久化 baseContent）", "")
	check(strings.Contains(sv, "it.fromDraft") && strings.Contains(sv, "sv.version === it.baseVersion"),
		"E9 草稿来源的三方比较改用 version 判定期间是否有人改过", "")

	// ── 恢复成功后的收口 ──
	//
	// flush 平时由连接层的探活循环驱动（成功后由 tick 广播 synced、编辑器随即
	// 跟进基准）；主动调用时没有那次广播，不补就会在下一次自动保存撞假 409。
	check(strings.Contains(ev, "adoptBaseline()") &&
		strings.Contains(ev, "if (ok && outbox.size() === 0) setState('synced')"),
		"E10 主动 flush 后必须跟进基准并置 synced（否则下一次保存假 409）", "")

	// ── 行为级回归存在性 ──
	//
	// 静态断言管不到"运行时到底有没有弹冲突"，必须有对应的单元测试兜住。
	dt := readFile(filepath.Join(root, "web/tests/draft-restore.test.ts"))
	check(strings.Contains(dt, "RPO = 0") &&
		strings.Contains(dt, "不再循环提示") &&
		strings.Contains(dt, "绝不") &&
		strings.Contains(dt, "歧义成功"),
		"E11 草稿恢复有行为级回归测试（暂缓输入 / 恢复成功 / 他设备改过 / 歧义成功）", "")

	// ── 冲突裁决的收口（实机测试暴露的死循环）────────────────────────────
	//
	// 用户实测：同一台电脑开两个窗口编辑同一篇，后保存者弹冲突；随后无论选
	// "放弃我的修改"还是"丢弃草稿"，下次进入笔记仍会提示恢复草稿 / 仍提示版本
	// 冲突。根因是裁决只改了编辑器内容，**没有收口同步状态** —— 队列快照、草稿、
	// 悬空载荷全都留在原地，于是 flush 继续撞同一把乐观锁、checkDraft 继续扫到草稿。
	cd := stripComments(readFile(filepath.Join(root, "web/src/components/ConflictDialog.vue")))
	check(strings.Contains(sv, "export function settleConflict") &&
		strings.Contains(sv, "outbox.purgeDraft(uid)") &&
		strings.Contains(sv, "clearPendingConflict()"),
		"E12 save 提供 settleConflict（清快照 + 清草稿 + 清悬空载荷）", "")
	check(strings.Contains(sv, "export function restorePendingConflict"),
		"E13 save 提供 restorePendingConflict（Esc 关闭后载荷要能还回去）", "")
	check(strings.Contains(ev, "save.settleConflict(uid.value)") &&
		strings.Contains(ev, "setContentText(p.serverContent)"),
		"E14 放弃我的修改 / 另存为副本：先收口，再用 setContentText 采用服务端内容", "")
	check(strings.Contains(ev, "function onConflictDismiss") &&
		strings.Contains(ev, "save.restorePendingConflict(p)") &&
		strings.Contains(ev, "@close=\"onConflictDismiss\""),
		"E15 冲突弹窗可 Esc 关闭，且关闭后状态栏仍能重新打开它（4.12）", "")
	check(strings.Contains(cd, "emit('close')") && strings.Contains(cd, "e.key === 'Escape'"),
		"E16 冲突弹窗响应 Esc（4.12 模态框规范）", "")
	check(strings.Contains(ev, "function discardDraft") &&
		strings.Contains(ev, "save.settleConflict(uid.value)") &&
		strings.Contains(ev, "if (status.value.state === 'conflict' && outbox.size() === 0) setState('synced')"),
		"E17 丢弃草稿必须一并清冲突态（否则状态栏一直显示'版本冲突·点击解决'且点了没反应）", "")
	check(strings.Contains(ob, "if (rest.slice(sep + 1) === uid) dead.push(k)"),
		"E18 purgeDraft 清掉所有 clientId 的草稿键（scanDrafts 看的是并集，只删自己那份会复活）", "")

	// ── 界面：保存与返回改用图标 ──
	check(strings.Contains(ev, "<Save :size=\"20\" />") &&
		strings.Contains(ev, "title=\"保存（Ctrl+S）\"") &&
		!strings.Contains(ev, "tb-hint"),
		"E19 保存按钮用 Save 图标，快捷键只进 title（不再占工具栏文字）", "")
	check(strings.Contains(ev, "<ArrowLeft :size=\"20\" />") &&
		strings.Contains(ev, "aria-label=\"返回首页\""),
		"E20 返回按钮用 ArrowLeft 图标", "")
	check(strings.Contains(readFile(filepath.Join(root, "web/tests/editor-icons.test.ts")), "lucide-save") &&
		strings.Contains(readFile(filepath.Join(root, "web/tests/editor-icons.test.ts")), "lucide-arrow-left"),
		"E21 纯图标按钮有渲染契约测试（图标没渲染时不报错、只是按钮看不见）", "")
}

// partF：实机测试第三轮（手动 8 / 10a / 10b / 13 + 三项界面问题）的回归断言。
//
// 共同点与 E 组一致：**不是功能没写，而是写了没生效或形态不对**——
// 手动 8 的守卫跳转、手动 13 的死代码分支，人工点一次就能发现，但复现要停服务、
// 关标签、重启，无法作为回归手段，故源码级钉死 + 行为级测试双保险。
//
// 行为级测试（新增两个文件，共 28 个用例）：
//
//	· web/tests/preview-task-toggle.test.ts  —— 手动 13：行号的渲染侧
//	  （li 与 input 都带 data-line）与变换侧（按行号取反勾选），含一条
//	  round-trip 用例把两侧咬合。
//	· web/tests/toolbar-selection.test.ts   —— 手动 10a 的状态侧：命令执行后
//	  选区跟着文档映射，光标停在内容之后而非行首。
func partF(root string) {
	fmt.Println()
	fmt.Println("=== F. 第三轮实机测试（手动 8/10/13 + 界面项，源码级）===")

	rt := stripComments(readFile(filepath.Join(root, "web/src/router/index.ts")))
	ln := stripComments(readFile(filepath.Join(root, "web/src/markdown/lines.ts")))
	pv := stripComments(readFile(filepath.Join(root, "web/src/components/NotePreview.vue")))
	ev := stripComments(readFile(filepath.Join(root, "web/src/views/NoteEditorView.vue")))
	tl := stripComments(readFile(filepath.Join(root, "web/src/editor/taskline.ts")))
	cmd := stripComments(readFile(filepath.Join(root, "web/src/editor/commands.ts")))
	// 【第十二轮】F9g 要读列表页：改名必须**立刻**同步到第二栏（同屏两个标题
	// 会被判定"没保存上"）。注意变量作用域 —— 放在 partD 里 partF 看不到
	// （曾因此 `declared and not used` + `undefined` 同时报出）。
	lv2 := stripComments(readFile(filepath.Join(root, "web/src/views/NoteListView.vue")))

	// ── 手动 8：离线创建首篇被守卫送去登录页 ──
	//
	// 停服后点"创建第一篇笔记"：WelcomeGuide 已按 5.17.3 落 isNew 草稿并推
	// /note/<uid>，守卫的 status 请求却因网络失败把用户扔去 /login ——
	// "服务没起来"被伪装成"需要登录"，草稿恢复入口被这道跳转吞掉。
	// 判据：catch 块里只有 401 才跳 /login，其余一律 return true。
	catchBody := ""
	if k := strings.Index(rt, "} catch (e) {"); k >= 0 {
		rest := rt[k:]
		// 锚点取**代码**（if (st.needsSetup)），不取注释——本文件判据跑在剥离
		// 注释后的文本上，注释里的"规则 1"字样已被抹掉。
		if e := strings.Index(rest, "if (st.needsSetup)"); e > 0 {
			catchBody = rest[:e]
		}
	}
	check(catchBody != "" && strings.Contains(catchBody, "e.status === 401") &&
		strings.Contains(catchBody, "return true"),
		"F1 status 失败只在 401 跳登录，网络层失败放行（手动 8）",
		"离线用户必须能进到编辑器页走 checkOrphanDraft")
	check(!strings.Contains(rt, "err: 'status'"),
		"F1b 移除 err=status 跳转（离线 ≠ 需要登录，手动 8）",
		"该跳转会让用户反复输密码却毫无进展")

	// ── 手动 13（读取侧）：checkbox 的 data-line 死代码分支 ──
	//
	// `checkbox_input` 是 **inline 的 children**，不在 state.tokens 里；
	// 原实现只在顶层循环判它，分支永不执行 → data-line 从未打到 checkbox 上
	// → lineOf 读自身属性得 0 → 勾选被静默丢弃。
	// 判据必须同时钉 children 遍历与 checkbox_input，只钉后者会被旧死代码满足。
	check(strings.Contains(ln, "token.children") && strings.Contains(ln, "checkbox_input"),
		"F2 lines.ts 遍历 inline.children 给 checkbox 打 data-line（手动 13 根因）",
		"只在顶层判 checkbox_input 是死代码")
	check(strings.Contains(pv, "closest('[data-line]')"),
		"F3 行号读取向上找 [data-line] 祖先（input 自身不一定带）",
		"只读自身属性会取到 null → 0 → 静默丢弃")

	// ── 手动 13（变换侧）：勾选改正文抽成纯函数，可行为测试 ──
	check(strings.Contains(tl, "export function toggleTaskLine") &&
		strings.Contains(ev, "toggleTaskLine(cur, line)"),
		"F4 预览勾选走 toggleTaskLine 纯函数（组件只做接线）",
		"内联在组件里的变换无法做行为级回归")

	// ── 手动 10a：工具栏命令后光标回行首 ──
	//
	// mousedown 默认动作把焦点移到按钮 → 编辑器失焦 → CM6 不再同步 DOM 选区
	// → 程序化 dispatch 的选区映射落不到屏幕。拦住默认动作即保住焦点。
	// 阈值取 3：12 个常驻按钮（一个 v-for）、"更多"里的两项（一个 v-for）、
	// 保存按钮——这三个都是"点击即跑编辑器命令"的入口。
	nPrevent := strings.Count(ev, "@mousedown.prevent")
	check(nPrevent >= 3,
		"F5 命令类工具栏按钮 @mousedown.prevent 保住编辑器焦点（手动 10a）",
		fmt.Sprintf("当前只有 %d 处", nPrevent))
	// 状态侧：每个命令都要把焦点交还编辑器（否则映射再准，用户也看不到光标在动）。
	//
	// 【第七轮】这条判据曾是 `view.focus()` 的**绝对数量** ≥ 8，而三个行级命令
	// 收敛到 applyLineEdits 之后只剩 6 处 —— 它先红了，可每一个出口其实都交还了
	// 数量从来不是这条判据的意图，**每个出口都交还焦点**才是。故改为逐个检查
	// 顶层函数体（委托型除外），漏一个就报出函数名。
	focusN := strings.Count(cmd, "view.focus()")
	bodies := strings.Split(cmd, "\nfunction ")
	var noFocus []string
	for i := 1; i < len(bodies); i++ {
		name := strings.TrimSpace(bodies[i])
		if j := strings.Index(name, "("); j > 0 {
			name = name[:j]
		}
		// 委托型：自己不 dispatch，焦点由它调用的出口交还。
		switch name {
		case "selectedLines", "levelOf", "toggleBlocks", "runCommand", "insertLink", "insertImage":
			continue
		}
		if !strings.Contains(bodies[i], "view.focus()") {
			noFocus = append(noFocus, name)
		}
	}
	check(focusN >= 6 && len(noFocus) == 0,
		"F5b 命令执行后 focus 归还编辑器且选区显式设置（手动 10a 状态侧）",
		fmt.Sprintf("未交还焦点:%v", noFocus))

	// ── 手动 10b："更多"图标 ──
	//
	// 曾复用 MORE_BUTTONS[0]（图片图标），用户以为点是插图片。
	// 行业标准是横向三点（lucide 1.56 起 MoreHorizontal 更名 Ellipsis）。
	check(strings.Contains(ev, "<Ellipsis :size=\"20\" />") &&
		!strings.Contains(ev, "MORE_BUTTONS[0]!.icon"),
		"F6 “更多”用横向三点图标，不再复用图片图标（手动 10b）", "")

	// ── UI-1：标题输入框与正文编辑区的边框 ──────────────────────────
	//
	// 【第十二轮 · 定稿】**编辑态标题没有任何框**。
	//
	// 行业口径（Notion / Bear / Obsidian / Apple Notes / 语雀 / Gutenberg）：
	// 标题是"一段可以直接改的文字"，编辑态与预览态长得一模一样，差别由光标承担。
	// 三版实现依次被实测否掉：常驻实线（把标题读成输入框）→ 聚焦虚线（不符合
	// 行业标准）→ 紧贴文字的虚线（本质仍是框）。判据因此**反向**：钉"没有可见框"。
	ti := cssBlock(ev, ".title-input")
	cm := cssBlock(ev, ".cm-host")
	check(strings.Contains(ti, "border: 1px solid transparent") &&
		strings.Contains(ti, "outline: none") &&
		strings.Contains(ti, "background: transparent") &&
		!strings.Contains(ti, "dashed") &&
		!strings.Contains(ev, ".title-input:hover") &&
		!strings.Contains(ev, ".title-input:focus"),
		"F7 编辑态标题无任何可见框（transparent 占位 + outline:none，无虚线、无 hover/focus 规则）",
		"给标题画框=表单语汇不是笔记语汇；常驻描边/聚焦虚线/紧贴虚线三版均已被实测否掉")
	// 标题框宽度**跟随内容增长**并按断点封顶（用户要求"确认一个最大宽度"）。
	//
	// 【第十二轮】最大宽度改为**正文内容列的净宽 768px**（舒适宽度 800 − 左右各 16），
	// 且必须是**固定 px**：百分比会让标题框在折叠 / 窗口变化时改变宽度 ——
	// 那是实测到的"标题栏抖动"的来源之一。
	check(strings.Contains(ev, `:size="titleSize"`) &&
		strings.Contains(ev, "max-width: 768px"),
		"F7c 标题框宽度跟随内容增长，最大宽度 = 正文列净宽 768px（固定 px，不用百分比）",
		"用百分比（如 min(480px,46%)）会让标题框随折叠变宽 → 标题栏抖动；写死 flex:1 则长标题挤走右侧按钮")
	check(strings.Contains(cm, "border: 0") && strings.Contains(cm, "border-radius: 0"),
		"F7b 正文编辑区无框无圆角（4.6 / 条目 8：焦点交给 CM6 光标 + 状态栏）",
		"编辑区仍带外框线或圆角：用户明确要求去掉（CM6 自身不画框，写了才会有）")

	// ── UI-2：版本号去重 ──
	verN := strings.Count(ev, `class="ver"`)
	check(verN == 1,
		"F8 版本号只在状态栏出现一处（UI-2）",
		fmt.Sprintf("class=\"ver\" 出现 %d 处", verN))

	// ── UI-3：预览舒适宽度 + 全屏切换 + 最小宽度自动处理 ──
	check(strings.Contains(pv, "--content-max-width") &&
		strings.Contains(pv, "margin: 0 auto") &&
		strings.Contains(pv, ".np-body.narrow"),
		"F9 预览默认舒适宽度居中（4.6：编辑与预览共用同一上限）",
		"贴边铺满会让长行串行率显著上升")
	// 【判据随实现手段更新：视口 → 容器宽度】
	//
	// 原判据钉 `viewportWidth.value > PREVIEW_COMFORT_PX`。三栏布局下阅读
	// 容器（.body-main）远窄于视口：1200px 视口实测容器仅 640px。按视口判定
	// 会永远落在"窄栏可用"区间，而容器本来就不足 800px、max-width 恒不生效
	// —— 用户点"全屏 / 舒适宽度"切换毫无变化（用户报的"第三列宽度控制彻底
	// 乱套"）。按容器判定才落在方案书原文的理由上："窄栏此时没有意义"——
	// 容器 ≤ 舒适宽度时窄栏确实没有意义，自动全屏。
	//
	// 实现手段是 ResizeObserver 观察 .body-main（contentWidth ref）：不是
	// window.resize（拖动窗口每帧回调），也不是一次性 clientWidth（拉窗口
	// 不更新）。分屏可用性仍按视口判定（splitAvailable，方案书 4.4.2.3
	// "反推视口需 ≥ 1440px"），与阅读宽度各走各的口径。
	//
	// 钉带 `return` 的比较串而不是裸串：裸串在 narrowAvailable 里还有一份，
	// 只删 previewNarrow 里的会假绿（判据必须钉到元素本身）。
	check(strings.Contains(ev, "PREVIEW_COMFORT_PX =") &&
		strings.Contains(ev, "return availableWidth.value > PREVIEW_COMFORT_PX") &&
		strings.Contains(ev, `:narrow="contentNarrow"`) &&
		strings.Contains(ev, "boxWidth.value - railShiftPx.value"),
		"F9b 可用宽度不足时自动铺满，否则按用户选择给舒适宽度（UI-3）",
		"判定基准必须是'盒子宽 − rail-shift'（可用宽），不是 .body-main 实测宽 —— 后者被 min(800, 可用宽) 夹住，折叠腾出的宽度永远量不到")
	// 【M3 第 4 批 · UI 修复】宽度缩放按钮**编辑态同样生效**。
	// 旧实现 `mode !== 'preview'` 即禁用，而 4.6 明写"编辑与预览共用 800px"——
	// 编辑态正文同样是 800px 列，却没有按钮让它铺满，两态的宽度约束不对称。
	// 唯一不生效的是双栏模式（两栏按比例平分可用宽，没有"居中窄栏"这一档）。
	check(strings.Contains(ev, `:disabled="mode === 'split' || !narrowAvailable"`) &&
		strings.Contains(ev, `:class="{ wide: !contentNarrow }"`),
		"F9e 宽度缩放按钮编辑态同样生效（双栏模式除外），编辑卡片挂铺满态标记",
		"写成 mode !== 'preview' 就把按钮退回预览态专属，编辑态无法铺满")
	check(strings.Contains(ev, "<Maximize2") && strings.Contains(ev, "<Minimize2") &&
		strings.Contains(ev, "previewWide = !previewWide"),
		"F9c 提供全屏 / 窄栏切换按钮（UI-3）", "")
	check(strings.Contains(ev, "if (mode.value === 'split') return false"),
		"F9d 双栏模式下预览按栏宽铺满（不套内容列上限，与分屏兼容）",
		"分屏再套上限只会更挤，还会与分隔条拖动互相打架")

	// ── 【第十二轮】F9g：改名立刻同步第二栏 ───────────────────────────
	//
	// 列表就在标题栏旁边：标题改了而列表不变，同一屏上同一个名字出现两个值 ——
	// 用户只会判定"没保存上"。必须走共享 ref 改内存里那一条，**不得**靠 reload
	// （reload 会清掉滚动位置与多选状态，为一个标题付这个代价不值得）。
	check(strings.Contains(ev, "publishNoteTitle(uid.value, t)") &&
		strings.Contains(lv2, "noteTitlePatch()") &&
		strings.Contains(lv2, "n.title = p.title"),
		"F9g 改名立刻同步列表 / 卡片（共享 ref 改内存，不 reload）",
		"缺这条：改名后第二栏要等下次 reload 才变，同屏出现两个不同的标题")

	// ── 【第十二轮】F9h：工具栏居中 + 类别间竖线 ──────────────────────
	check(strings.Contains(ev, `class="tb-row"`) &&
		strings.Contains(ev, "justify-content: center") &&
		strings.Contains(ev, "showSep(bi)") &&
		strings.Contains(ev, "MAIN_SEP_AT"),
		"F9h 工具栏整排居中，类别之间用竖线分组（两侧都可见才画线）",
		"12 个同形图标连成一排只能靠位置记忆；只判【自己可见】会画出悬空竖线")

	// ── 【第十一轮】F9f：换篇不得卸载 CM6 宿主 ─────────────────────────
	//
	// `v-if="loading"` 会在换篇时把 `.cm-host` 摘掉再重建一个**新的空 div**，
	// 而 CM6 的 `view` 只在 mode 变化时 destroy —— 于是它持有的 DOM 已被移出
	// 文档，界面表现为"标题能改、正文点不动"，且**不报任何错**（典型的静默失效）。
	// 判据钉"首次才显示加载态"这个唯一正确的写法。
	check(strings.Contains(ev, `v-if="loading && !note"`),
		"F9f 加载态只在首次显示（`loading && !note`），换篇不卸载编辑器宿主",
		"写成 v-if=\"loading\" 会让换篇后 CM6 与新的空 div 脱钩 —— 正文不可编辑且不报错")

	// ── 行为级回归测试的存在性 ──
	//
	// 静态断言证明不了"运行时勾选真的改了正文"，必须有单元测试兜住。
	tt := readFile(filepath.Join(root, "web/tests/preview-task-toggle.test.ts"))
	ts := readFile(filepath.Join(root, "web/tests/toolbar-selection.test.ts"))
	check(strings.Contains(tt, "手动 13") && strings.Contains(tt, "toggleTaskLine") &&
		strings.Contains(tt, "INPUT_RE"),
		"F10 手动 13 有行为级回归（行号渲染侧 + 变换侧 + 接缝）", "")
	check(strings.Contains(ts, "手动 10a") && strings.Contains(ts, "runCommand") &&
		strings.Contains(ts, "lineFrom"),
		"F10b 手动 10a 有行为级回归（命令后选区映射，光标不回行首）", "")
}

// cssBlock 取 `.selector { ... }` 这一段的正文（到第一个右花括号为止）。
// 用于 UI-1 的边框断言：只判"文件里出现过 border"会被工具栏等其它规则满足，
// 必须钉在具体选择器的块内。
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

// partG 第四轮实机测试：用户复测后报的 4 个界面问题（浏览器实测复现 + 修复）。
//
//  1. 全屏预览没有左右内边距，文字直接贴边；
//  2. 双栏模式编辑栏被预览栏挤到 272px（1600px 视口），预览栏侧边距仅 16px；
//  3. 窄模式正文 688px 偏窄，不达行业标准的舒适阅读宽度；
//  4. 代码块复制按钮是文字，要求做成行业标准的图标按钮。
func partG(root string) {
	fmt.Println()
	fmt.Println("=== G. 第四轮实机测试（界面细节：边距 / 栏宽 / 阅读宽度 / 复制按钮，源码级）===")

	pv := stripComments(readFile(filepath.Join(root, "web/src/components/NotePreview.vue")))
	ev := stripComments(readFile(filepath.Join(root, "web/src/views/NoteEditorView.vue")))
	fn := stripComments(readFile(filepath.Join(root, "web/src/markdown/fence.ts")))
	tk := stripComments(readFile(filepath.Join(root, "web/src/styles/tokens.css")))
	mc := stripComments(readFile(filepath.Join(root, "web/src/styles/markdown.css")))

	// ── 问题 1：全屏预览没有左右内边距（文字贴屏幕边缘）──
	//
	// 浏览器实测（1920px 视口、全屏预览）：.np-body 的 padL/padR = 0、
	// 段落左右各 0px。根因是铺满态（非 .narrow）**根本没有 padding 规则**，
	// 只有 .narrow 有。判据钉在 .np-body 的**基础块**里（.np-body.narrow
	// 满足不了它，两条规则在文件里是两个独立块）。
	//
	// 【M3 第 4 批 · 移动优先】数值随断点分层：基础态（小屏）侧向 **16px**
	// （`--sp-4`），≥600px 才放宽到 **32px**（`--sp-8`）—— 验收文档条目 67
	// 明文"断言基础态 16px、≥600px 才放宽到 32px"。旧判据要求基础块直接写
	// 32px，那是桌面优先的口径；现在 32px 在 `min-width: 600px` 的断点块里。
	// 纵向恒 24px（--sp-6）不变。
	nb := cssBlock(pv, ".np-body")
	check(strings.Contains(nb, "padding: var(--sp-6) var(--sp-4)") &&
		regexp.MustCompile(`(?s)min-width:\s*600px[^{}]*\{[^}]*var\(--sp-8\)`).MatchString(pv),
		"G1 铺满态预览有侧向内边距：基础态 16px、≥600px 放宽到 32px（问题 1 / 条目 67）",
		"铺满态无侧向内边距，或未按移动优先分层（基础态应 16px，32px 在断点里）")
	// 反向：基础块不能出现把内边距顶掉的写法。
	check(!strings.Contains(nb, "max-width: none") && !strings.Contains(nb, "padding: 0"),
		"G1b 铺满态不写 max-width:none / padding:0（老坑：分屏豁免泄漏成全局默认）", "")

	// ── 问题 2a：分屏编辑栏被预览栏挤压 ──
	//
	// 浏览器实测（1600px 视口、两段长文）：编辑栏 272px、预览栏 1324px。
	// 根因：预览栏 `flex: 1 1 auto`（基准 = 内容 max-content）+ 编辑栏
	// `flex-basis: 50%`，长段落不断行时基准达数万 px，两栏一起 shrink，
	// 编辑栏被按比例压垮。修法：两栏基准归零、grow 各占一份，内容再也
	// 影响不了栏宽。
	check(strings.Contains(ev, "flexGrow: splitRatio") &&
		strings.Contains(ev, "flexGrow: 1 - splitRatio") &&
		strings.Contains(ev, "flexBasis: 0"),
		"G2 分屏两栏基准归零、按分隔条比例 grow（编辑栏不再被内容挤压，问题 2a）",
		"flex-basis:auto/50% 会让栏宽被预览内容 max-content 绑架")
	sp := cssBlock(ev, ".split-preview")
	check(!strings.Contains(sp, "flex: 1 1 auto") && !strings.Contains(sp, "padding: 0 16px"),
		"G2b 预览栏不写 flex 简写与自带 padding（宽度由内联比例驱动）",
		"flex 简写会覆盖内联 grow；与 .np-body 双份 padding 会把正文挤成 48px 边距")
	check(strings.Contains(ev, "SPLIT_DIVIDER_PX") &&
		strings.Contains(ev, "w - SPLIT_DIVIDER_PX"),
		"G2c 栏宽判定先扣分隔条占位（420px 降级边界不差 2px）", "")

	// ── 问题 3：窄模式阅读宽度 ──
	//
	// 排版学行长区间 45–75 字符（Bringhurst）；中文按字宽 = 字号折算，
	// 16px 下 800px 令牌去掉两侧 32px 内边距 = 768px ≈ 48 个中文字符，
	// 正落区间中段，与 Notion / Typora / 语雀的默认阅读列同集群
	// （700–800px）。原 720px 的正文只有 688px，用户实测偏窄。
	//
	// 真正的不变量是**阈值与令牌同值**：阈值小于令牌时，视口落在两者之间
	// 会出现"窄栏已满却仍居中"的怪状态。故两条一起判，任改一条即红。
	tokRe := regexp.MustCompile(`--content-max-width:\s*(\d+)px`)
	cfRe := regexp.MustCompile(`PREVIEW_COMFORT_PX = (\d+)`)
	tm, cm := tokRe.FindStringSubmatch(tk), cfRe.FindStringSubmatch(ev)
	same := tm != nil && cm != nil && tm[1] == cm[1]
	wide := false
	if same {
		if n, err := strconv.Atoi(tm[1]); err == nil && n >= 800 {
			wide = true
		}
	}
	check(same && wide,
		"G3 内容列令牌 = 自动全屏阈值 且 ≥ 800px（窄模式正文 ≈48 个中文字符，问题 3）",
		fmt.Sprintf("token=%v comfort=%v；两值必须相等且 ≥800", tokOf(tm), tokOf(cm)))

	// ── 问题 4：复制按钮图标化 ──
	check(strings.Contains(fn, "code-copy-ico") &&
		strings.Contains(fn, `<rect width="14" height="14" x="8" y="8" rx="2" ry="2"/>`) &&
		!strings.Contains(fn, ">复制</button>"),
		"G4 复制按钮是 lucide copy 图标而非文字（问题 4）",
		"文字按钮不符合行业惯例（GitHub / Notion / 语雀均为纯图标 + hover 显形）")
	check(strings.Contains(fn, "code-copy-live") && strings.Contains(fn, "CHECK_ICON_SVG"),
		"G4b 成功态换对勾 + live region 播报（图标按钮的文字反馈出路）",
		"图标按钮没有文字，不配播报位读屏用户得不到任何结果")
	cb := cssBlock(mc, ".markdown-body .code-copy")
	check(strings.Contains(cb, "width: 28px") && strings.Contains(cb, "height: 28px"),
		"G4c 按钮样式为 28×28 图标按钮（不再是文字按钮的内边距）", "")

	// ── 行为级回归的存在性 ──
	//
	// 图标化的判据跑在真实渲染产物上（render() → fenceRenderer），
	// 而不是源码字符串：这份 HTML 经 v-html 直接进文档。
	fcb := readFile(filepath.Join(root, "web/tests/fence-copy-button.test.ts"))
	check(strings.Contains(fcb, "code-copy-ico") && strings.Contains(fcb, "lucide copy") &&
		strings.Contains(fcb, "aria-live"),
		"G5 复制按钮图标化有渲染产物级回归（剥掉 SVG 后不剩文字）", "")
}

// ── H. 第五轮实机测试（焦点环 / 预览态标题 / 阅读宽度，源码级）─────────────
func partH(root string) {
	ev := stripComments(readFile(filepath.Join(root, "web/src/views/NoteEditorView.vue")))
	tk := stripComments(readFile(filepath.Join(root, "web/src/styles/tokens.css")))
	lv := stripComments(readFile(filepath.Join(root, "web/src/views/LoginView.vue")))
	np := stripComments(readFile(filepath.Join(root, "web/src/components/NotePreview.vue")))
	mc := stripComments(readFile(filepath.Join(root, "web/src/styles/markdown.css")))

	// ── 问题 1：鼠标点击不要焦点环 ──
	//
	// 用户实测：点击笔记编辑区与登录密码框时出现"一圈虚线框，比外面的边框小"。
	// 来源是 UA 默认焦点框（Firefox / Windows Chrome 把它画在表单控件边框**内侧**、
	// 比边框小一圈的点线框），只靠 :focus-visible 在不支持它的旧浏览器上会透出来。
	// 修法：全局 :focus 先 outline:none（写在 :focus-visible **之前**，两条同特异性
	// (0,1,0)、后者赢 ⇒ 键盘聚焦仍有可见环），鼠标聚焦反馈由组件边框变色承担。
	fi := strings.Index(tk, ":focus {")
	fv := strings.Index(tk, ":focus-visible {")
	check(fi >= 0 && fv >= 0 && fi < fv && strings.Contains(tk, "outline: none"),
		"H1 全局 :focus 先关闭焦点环且写在 :focus-visible 之前（鼠标无环、键盘有环）",
		"顺序反了会把键盘焦点环一起关掉；漏了 :focus 则旧浏览器透出 UA 点线框")
	// Chrome 的 :focus-visible 启发式对文本输入是"任何聚焦方式都匹配"
	// （实测点击密码框 fv=true），只靠全局两条规则关不掉点击时的环，
	// 必须对表单控件显式特判（GitHub / Notion / VS Code 同样不画环）。
	check(strings.Contains(tk, "input:focus-visible") &&
		strings.Contains(tk, "textarea:focus-visible") &&
		strings.Contains(tk, "[contenteditable]:focus-visible") &&
		strings.Contains(tk, "outline: none"),
		"H1b 文本输入类控件不画焦点环（Chrome 点击文本输入也匹配 :focus-visible）",
		"漏了这条特判，鼠标点击输入框照样出环；焦点可见性由三处边框变色承担")
	check(strings.Contains(tk, ".cm-content:focus") && strings.Contains(tk, "outline: none"),
		"H2 CM 内容区焦点环在全局关闭（动态 DOM 不受 Vue scoped 约束）", "")
	// 【第六轮随实现改写】`.field-input` 已由各视图的 scoped 块统一提到
	// 全局 tokens.css（见 H14/H15），故这里改在全局表里断言；口径不变。
	check(strings.Contains(cssBlock(tk, ".field-input:focus"), "border-color: var(--c-accent)"),
		"H3 登录框聚焦反馈 = 边框变强调色（与标题框同一口径）",
		"表单原语已全局化，不再写在 LoginView 的 scoped 块里")
	// H4：编辑区聚焦**不再**用边框变色，也不画 focus ring。
	//
	// 【M3 第 4 批 · UI 修复】条目 8 / 4.13：CM6 的 `.cm-content` 是 contenteditable，
	// Chrome 对文本输入类的 `:focus-visible` 启发式是"任何聚焦方式都匹配"（与
	// `<input>` 同款，见 tokens.css 表单原语段的实测记录）—— 给正文加边框变色或
	// focus ring，鼠标点击照样会出现，正是用户明确反对的"点击后外面一圈颜色"。
	// 焦点可见改由两处更贴切的承担：CM6 闪烁光标（仅 `cm-focused` 时显示）+
	// 状态栏的保存状态。旧判据（断言 `.cm-host:focus-within` + border-color）
	// 是条目 8 之前的口径，现反转：该规则**不得存在**，且 `.cm-host` 规则体里
	// 不得出现 border-color。
	cmHost := cssBlock(ev, ".cm-host")
	check(!strings.Contains(ev, ".cm-host:focus-within") && !strings.Contains(cmHost, "border-color"),
		"H4 编辑区聚焦无边框变色 / focus ring（4.13 焦点可见由 CM6 光标 + 状态栏承担）",
		"又给正文加了聚焦外圈：鼠标点击也会出现，用户明确反对")
	dashedRing := regexp.MustCompile(`outline[^{};]*dashed`)
	check(!dashedRing.MatchString(ev) && !dashedRing.MatchString(tk) &&
		!dashedRing.MatchString(lv) && !dashedRing.MatchString(np) && !dashedRing.MatchString(mc),
		"H5 任何样式表都不得再出现虚线焦点框（outline 与 dashed 的组合）",
		"用户明确要求：鼠标点击输入框不要那一圈比边框小的虚线")

	// ── 问题 2：预览态标题是静态文本 ──
	// 【第十三轮】选择器必须锚在**行首**（`\n.title-text {`）。
	// 裸匹配 `.title-text {` 会先命中 `@media (min-width: 600px)` 里那条缩进的
	// `.title-input, .title-text { max-width: 768px }` —— 那一条既没有 font-weight
	// 也没有边框，判据的两个方向同时失真（缺 600 → 红；真加了边框 → 绿）。
	tt := cssBlock(ev, "\n.title-text")
	check(strings.Contains(tt, "font-weight: 600") &&
		!strings.Contains(tt, "border:") && !strings.Contains(tt, "outline"),
		"H6 预览态标题为静态文本样式：无边框、无焦点环、不可编辑",
		"留着边框或焦点环等于还是一个输入框（Obsidian / Notion 阅读视图均无）")

	// ── 问题 3：阅读宽度恒定，不随内容撑开 ──
	//
	// 用户反馈"宽度随内容，内容大了才被撑开"。浏览器实测（中文长段落 / 超长
	// 英文 URL × 编辑 / 预览 / 分屏三种模式）宽度全部恒定：编辑卡片 800px、
	// 预览文字列 768px，长词断行后 scrollWidth == clientWidth，无一处溢出。
	// "短内容时视觉窄"是 max-width 阅读列的固有表现（Notion / Bear 同理），
	// 不是容器在变。判据钉住四件事：两侧都有令牌约束、分屏豁免仍在、
	// 长词断行、布局链无 shrink-wrap。
	cmh := cssBlock(ev, ".cm-host")
	check(strings.Contains(cmh, "max-width: var(--content-max-width)") &&
		strings.Contains(cmh, "margin: 0 auto"),
		"H7 编辑区固定阅读宽度并居中（与预览同一令牌，不随内容变化）", "")
	check(strings.Contains(cssBlock(ev, ".cm-host.split-cm"), "max-width: none"),
		"H8 分屏态编辑栏仍按栏宽铺满（豁免不得被 H7 误伤）", "")
	check(strings.Contains(cssBlock(np, ".np-body.narrow"), "max-width: var(--content-max-width)"),
		"H9 预览窄栏固定阅读宽度（与编辑同一令牌）", "")
	check((strings.Contains(mc, "word-wrap: break-word") || strings.Contains(mc, "overflow-wrap")) &&
		!strings.Contains(np, "max-content") && !strings.Contains(np, "fit-content"),
		"H10 长词断行 + 布局链无 shrink-wrap（内容再也撑不开阅读列）", "")

	// ── 问题 3 补充：flex item + 交叉轴 auto margin = fit-content 盒子 ──
	//
	// 第五轮实测（短内容"你好"）：预览窄栏 64px、分屏编辑卡片 74px——两者
	// 都是 flex item 且带 `margin: 0 auto`。**交叉轴 auto margin 会把 item
	// 的交叉尺寸从"撑满容器"变成 fit-content（内容宽）**，max-width 只是
	// 上限不是目标宽度。长内容时盒子被顶到上限看不出来，短内容才暴露，
	// 表现为用户说的"宽度随内容增长，到设定宽度就停下来"。
	nbNarrow := cssBlock(np, ".np-body.narrow")
	check(strings.Contains(nbNarrow, "width: 100%"),
		"H11 预览窄栏显式 width:100%（否则 flex item + auto margin 退化成内容宽）",
		"删了它短笔记的盒子只有几十 px（实测 64px），正是'宽度随内容增长'")
	spc := cssBlock(ev, ".cm-host.split-cm")
	check(strings.Contains(spc, "margin: 0") && !strings.Contains(spc, "margin: 0 auto"),
		"H12 分屏编辑卡片清零 auto margin（撑满栏宽，不随内容塌缩）",
		"带着 auto margin 时分屏编辑卡片是内容宽，短笔记实测塌到 74px")

	// ── 第六轮问题 1：CM6 自带聚焦虚线框必须显式压掉 ──
	//
	// CM6 的 baseTheme 自带 `.cm-editor.cm-focused { outline: 1px dotted #212121 }`
	// （源码注释：给聚焦态一个可见轮廓）。它是**运行时**由 StyleModule 注入
	// <style> 的，特异性 (0,2,0) 高于全局 `:focus` 的 (0,1,0) —— 所以只写
	// 全局规则时，点击编辑区仍会有一圈虚线把内容框起来（用户第六轮再报）。
	// 判据要求：**带父级限定的选择器 + outline: none**，靠特异性而不是
	// `!important` 取胜（同等特异性时胜负取决于 CM 注入的 <style> 位置，
	// 而运行时注入顺序不受我们控制）。
	cmf := cssBlock(tk, ".cm-host .cm-editor.cm-focused")
	check(strings.Contains(tk, ".cm-host .cm-editor.cm-focused") && strings.Contains(cmf, "outline: none"),
		"H13 压掉 CM6 自带聚焦虚线框（父级限定选择器，不用 !important）",
		"CM 的基础主题是运行时注入的 (0,2,0)，全局 :focus (0,1,0) 压不过它")

	// ── 第六轮问题 2：表单原语单一事实来源 ──
	//
	// `.field-input` 被 Login / Setup / ChangePassword 三处认证视图共用，
	// 此前每个视图在自己的 scoped 块里各抄一份；本轮加聚焦反馈时只改了
	// LoginView 一份 → "登录页有蓝框、设置密码页没有"。
	// 判据钉住：定义必须在全局 tokens.css，且**任何一个视图都不得再抄一份**。
	fieldBase := cssBlock(tk, ".field-input")
	fieldFocus := cssBlock(tk, ".field-input:focus")
	check(strings.Contains(fieldBase, "display: block") && strings.Contains(fieldFocus, "border-color: var(--c-accent)"),
		"H14 表单输入框的定义与聚焦反馈落在全局（三处认证视图共用）",
		"")
	sv := stripComments(readFile(filepath.Join(root, "web/src/views/SetupView.vue")))
	cp := stripComments(readFile(filepath.Join(root, "web/src/views/ChangePasswordView.vue")))
	check(!strings.Contains(lv, ".field-input {") && !strings.Contains(sv, ".field-input {") &&
		!strings.Contains(cp, ".field-input {"),
		"H15 三处认证视图不得各自再抄一份 .field-input（防样式漂移）",
		"抄一份就必然漂移：本轮正是只改了 LoginView，设置密码页没有聚焦边框")
}

// tokOf 取正则分组的第一节，nil 时返回 "-"（判据失败时的展示用）。
func tokOf(m []string) string {
	if m == nil {
		return "-"
	}
	return m[1]
}

// partI 编辑器增强（5.13）与内置图床（5.10.2）。
//
// 【第 15 章审查补录】5.13 表里只有"命令面板 → M3.10""表格增强 → M4""草稿恢复 →
// M3.3"三项标了里程碑，**其余各项没有任何子阶段认领**；5.10 整节则只归了 M2.8
// （后端），而 5.10.2 的图床能力**全部发生在前端编辑器里**（paste / drop 事件、
// 占位符替换、HTML→Markdown 转换）。二者都随编辑器本体补入 M3.3（第 3 批）。
//
// 未纳入本组、明确留给后续批次的两项（方案书 15.4 已标注）：
//
//	· 快捷键自定义（5.13）→ 4.9 设置页，M3.10（第 6 批）；
//	· 写作目标（5.13）→ 5.8，M3.7（第 5 批）；
//	· 表格内编辑增强 → M4.6。
func partI(root string) {
	ev := stripComments(readFile(filepath.Join(root, "web/src/views/NoteEditorView.vue")))
	tw := stripComments(readFile(filepath.Join(root, "web/src/editor/typewriter.ts")))
	cp := stripComments(readFile(filepath.Join(root, "web/src/editor/completion.ts")))
	up := stripComments(readFile(filepath.Join(root, "web/src/composables/useImageUpload.ts")))
	ft := stripComments(readFile(filepath.Join(root, "web/src/components/FloatingToolbar.vue")))

	// ── 5.13 笔记内查找 / 替换：`Ctrl+F` / `Ctrl+H` 必须真有入口 ──
	//
	// `search()` 扩展早就挂上了（5.4 跳转高亮要用），但**没有键位就等于没实现**：
	// 用户按 Ctrl+F 走的是浏览器自己的查找。
	check(strings.Contains(ev, "Mod-f") && strings.Contains(ev, "openSearchPanel"),
		"I1 Ctrl+F 打开笔记内查找面板（5.13）",
		"缺键位或面板入口：按 Ctrl+F 会走浏览器查找")
	//
	// 【实现口径修正】`@codemirror/search` 6.x **没有** `openReplacePanel` 这个导出
	// （6.7.2 的导出清单已逐一核对；6.7.2 是最新版，无升级路径）。旧判据按
	// "存在 openReplacePanel" 断言，实现只能照抄一个不存在的名字 —— 结果
	// `tsc --noEmit` 查不出来（它不检查 .vue），要到 `npm run build` 才爆
	// `MISSING_EXPORT`，构建直接失败。
	//
	// 6.x 的 `SearchPanel` 在**非只读**状态下**始终渲染替换行**（replace 输入框 +
	// replace / replace all 两个按钮），`openSearchPanel` 打开的就是这一个面板，
	// 故 `Ctrl+H` 的正确实现 = 开同一面板 + 把焦点挪到替换输入框。
	// 判据因此钉三件事：`Mod-h` 有键位、`openSearchPanel` 被复用、焦点确实落到
	// 替换框；并反向禁止再引不存在的 `openReplacePanel`。
	check(strings.Contains(ev, "Mod-h") && strings.Contains(ev, "openSearchPanel") &&
		strings.Contains(ev, `input[name="replace"]`) && !strings.Contains(ev, "openReplacePanel"),
		"I2 Ctrl+H 打开搜索面板并聚焦替换框（5.13；CM6 6.x 无独立替换面板）",
		"替换入口缺失，或又引入了不存在的 openReplacePanel（会让 npm run build 爆 MISSING_EXPORT）")

	// ── 5.13 语法自动补全：`@` 提及 / `[` 链接 / 行首 `/` 斜杠命令 ──
	check(strings.Contains(ev, "autocompletion(") && strings.Contains(ev, "completionSources()"),
		"I3 编辑器挂上 autocompletion（5.13）",
		"补全扩展未挂")
	check(strings.Contains(cp, "slashSource") && strings.Contains(cp, "mentionSource") && strings.Contains(cp, "linkSource"),
		"I4 三个 source 各自只认自己的触发符（@ / [ / 行首 /）",
		"source 缺失：打链接会弹出提及，或反之")
	// 行首限定：正文中间打 `/` 多半是写路径或日期，不该弹命令菜单。
	check(strings.Contains(cp, "ctx.pos !== line.from + 1"),
		"I5 斜杠命令只在行首触发（5.13）",
		"未限定行首：正文中间打 / 会误弹")

	// ── 5.13 专注模式：按了 Alt+Z 必须有可见变化 ──
	check(strings.Contains(ev, "Alt-z") && strings.Contains(ev, "focusMode"),
		"I6 Alt+Z 切专注模式（5.13.1 focusMode 键位）",
		"键位缺失")
	check(strings.Contains(ev, ".editor-focus .toolbar") && strings.Contains(ev, "display: none"),
		"I7 专注模式隐藏工具栏与状态栏（4.4.2.2 明文）",
		"只切状态不隐藏：按了 Alt+Z 什么都没发生")

	// ── 5.13.2 打字机模式：Extension + 完全卸载 ──
	check(strings.Contains(tw, "coordsAtPos") && strings.Contains(tw, "scrollDOM.scrollTop"),
		"I8 打字机模式直接改 scrollDOM.scrollTop（5.13.2 第 3/4 步）",
		"改用 EditorView.scrollIntoView 会与 CM6 滚动策略打架")
	check(strings.Contains(ev, "typewriterCompartment") && strings.Contains(ev, "reconfigure"),
		"I9 关闭时完全卸载该 Extension（5.13.2）",
		"未用 Compartment：关闭后仍有一个空跑的 updateListener")
	check(strings.Contains(ev, "typewriter_mode") && strings.Contains(ev, "/api/preferences"),
		"I10 开关存 preferences.typewriter_mode（5.13.2 跨设备同步）",
		"落 localStorage 会破坏跨设备一致")

	// ── 5.13 快捷操作菜单（选区浮层）──
	check(strings.Contains(ft, "runCommand") && strings.Contains(ft, "hasSelection"),
		"I11 选区浮层复用既有命令、有选区才浮起（5.13）",
		"浮层自造命令会与工具栏行为分叉")
	check(strings.Contains(ev, "FloatingToolbar") && strings.Contains(ev, "syncSelectionRect"),
		"I12 浮动条接进编辑器（否则组件无宿主）",
		"组件存在但未挂载")

	// ── 5.10.2 内置图床：粘贴 / 拖放 / 富文本转换 ──
	check(strings.Contains(ev, "paste:") && strings.Contains(ev, "uploadFile"),
		"I13 剪贴板图片走上传（5.10.2）",
		"粘贴图片只在正文留下原始文件名，图永远不显示")
	check(strings.Contains(ev, "drop:") && strings.Contains(ev, "dataTransfer"),
		"I14 拖放文件走上传（5.10.2）",
		"拖放入口缺失")
	check(strings.Contains(up, "PLACEHOLDER") && strings.Contains(up, "图片上传中"),
		"I15 上传中先插占位，失败移除并提示（5.10.2）",
		"缺占位：上传慢时用户以为卡死；缺回滚：失败留下坏语法")
	//
	// 【判据修正】原式是 `(A && B) || C` —— `&&` 优先于 `||`，于是只要源码里出现
	// `FormData`（必然出现）整条恒真，CSRF 头那条**根本没被检查**（经典假绿）。
	// 改为三项合取：
	//   ① 走 `FormData`（后端是 MultipartReader，用 JSON 发文件会被拒）；
	//   ② 手工带 `X-Notes-Client`（5.1.1 CSRF，fetch 不会自动带）；
	//   ③ **不得**手工写 `Content-Type: multipart/form-data` —— 那样会丢掉浏览器
	//      自动生成的 boundary，后端 MultipartReader 解析失败（行业通用坑）。
	//      判据形态是"剥离注释后源码里不出现 multipart 字面量"。
	check(strings.Contains(up, "FormData") && strings.Contains(up, "X-Notes-Client") &&
		!strings.Contains(up, "multipart"),
		"I16 走 FormData（boundary 交给浏览器）+ 带 CSRF 头（5.10.3 / 5.1.1）",
		"用 JSON 发文件会被后端 multipart 解析拒绝；手工写 Content-Type 会丢 boundary")
	check(strings.Contains(up, "MAX_CONCURRENT") && strings.Contains(up, "= 3"),
		"I17 上传并发队列最多 3 个（5.10.2）",
		"并发不限：一次粘贴 20 张会打满请求")
	check(strings.Contains(up, "htmlToMarkdown") && strings.Contains(up, "DOMParser"),
		"I18 富文本粘贴走自研 HTML→Markdown（5.10.2：不引入 turndown）",
		"未转换会产生 HTML 噪声，或引入被禁止的依赖")
	check(strings.Contains(up, "script,style,iframe,form,noscript"),
		"I19 剥离 script/style/iframe/form 与 on* 属性（第 10 章 XSS 防线）",
		"剥离清单缺失：粘贴网页可注入脚本")
	check(strings.Contains(up, "/api/attachments/") && strings.Contains(up, "/content"),
		"I20 写入正文的是本系统 GFM 图片链接（5.10.2：不接第三方图床）",
		"链接形态不符")

	// ── 【第二轮审查补录】4.12 上传进度：标题栏下方的细进度条 ──
	//
	// 4.12 明文"附件上传在编辑器内以**标题栏下方的细进度条**呈现（多文件时显示
	// "3 / 8"），**不走 Toast**"。第一轮只做了占位符（"有东西在动"），缺了这条
	// 进度条 —— 一次粘 8 张图时用户不知道还要多久、也不知道有几张失败了。
	check(strings.Contains(ev, "upbar") && strings.Contains(ev, "uploadTotal") &&
		strings.Contains(ev, "uploadDone"),
		"I21 上传进度条：完成数 / 总数（4.12）",
		"缺进度条：多文件上传时进度不可见")
	check(strings.Contains(ev, "3 / 8") || (strings.Contains(ev, "{{ uploadDone }}") &&
		strings.Contains(ev, "{{ uploadTotal }}")),
		"I22 多文件时显示 \"3 / 8\" 形态（4.12）",
		"只显示个数不显示分数，或反之")
	check(strings.Contains(ev, "upbar-text") && strings.Contains(ev, "uploadTotal > 1"),
		"I23 只在多文件时显示分数（单文件时不显示 '1 / 1'）",
		"单文件也显示分数是噪声")

	// ── 【第三轮审查补录】4.4.2.1 标题栏：桌面端面包屑 + 更多（⋯）菜单 ──
	//
	// 4.4.2.1 的标题栏表格有两行此前完全没做：
	//   · "返回 / 面包屑"：桌面端要用面包屑（GET /api/folders/:id/path），
	//     此前只有移动端的返回箭头一种形态；
	//   · "更多（⋯）"：八项操作，此前在编辑器内**一项都没有入口**
	//     —— 4.4.3.1 的右键菜单只覆盖列表页。
	check(strings.Contains(ev, "crumbs") && strings.Contains(ev, "/path"),
		"I24 桌面端面包屑走 GET /api/folders/:id/path（4.4.2.1）",
		"桌面端看不到这篇笔记在哪个文件夹里")
	check(strings.Contains(ev, "isDesktop") && strings.Contains(ev, "min-width: 1081px"),
		"I25 面包屑只在桌面端（>1080px），移动端仍是返回箭头（4.2 / 4.4.2.1）",
		"两种形态并存或错位即为漏项")
	check(strings.Contains(ev, "gnote:open-folder"),
		"I26 点面包屑段跳该文件夹列表（4.4.2.1）",
		"点了没反应")
	for _, k := range []string{"复制副本", "合并至", "移动到", "归档", "导出 PDF", "下载 .md", "版本历史", "移入回收站"} {
		if !strings.Contains(ev, k) {
			check(false, "I27 标题栏更多（⋯）八项齐全（4.4.2.1）", "缺少 "+k)
			return
		}
	}
	check(true, "I27 标题栏更多（⋯）八项齐全（4.4.2.1）", "")
	check(strings.Contains(ev, "window.print()"),
		"I28 导出 PDF 走 window.print()（4.11：Ctrl+P 已被命令面板占用，必须有菜单入口）",
		"无菜单入口等于该功能在编辑器内不可达")
	check(strings.Contains(ev, "sourceVersion") && strings.Contains(ev, "targetVersion"),
		"I29 合并校验两侧乐观锁（5.2：只校验 target 会静默覆盖）",
		"缺 sourceVersion 会让设备 A 的改动被设备 B 静默并入")

	// ── 【第四轮代码审查补录】4.12 模态框焦点 + 4.13 状态播报 + 4.4.2.4 版本号 ──
	app := stripComments(readFile(filepath.Join(root, "web/src/App.vue")))
	cd := stripComments(readFile(filepath.Join(root, "web/src/components/ConflictDialog.vue")))
	pk := stripComments(readFile(filepath.Join(root, "web/src/components/PickerDialog.vue")))
	// 4.12 / 4.13：焦点进入模态框并在关闭后归还（此前三个模态全缺）。
	check(strings.Contains(cd, "focusIn") && strings.Contains(cd, "restoreFocus"),
		"I30 冲突弹窗有焦点进入与归还（4.12 / 4.13）",
		"没有焦点管理：读屏用户被扔回文档开头")
	check(strings.Contains(pk, "focusIn") && strings.Contains(pk, "restoreFocus") &&
		strings.Contains(pk, "watch("),
		"I31 目标选择框有焦点管理，且挂在 open 变化上（组件常驻挂载）",
		"挂在 onMounted 只在创建时跑一次，等于没有")
	check(strings.Contains(app, "escPrevFocus") && strings.Contains(app, "watch(escalateMsg"),
		"I32 升级告警模态有焦点进入与归还（4.12 / 4.13）",
		"")
	// 4.13 状态播报：保存状态必须经 aria-live 播报。
	// 【第五轮修正】原判据只查全文里有没有 `role="status"` / `aria-live`，
	// 而上传进度条与草稿条本来就带这两个属性 —— 保存状态区没加也能通过，
	// 是**假阳性**。改为精确匹配保存状态那个 span（.st）自身带播报。
	st := regexp.MustCompile(`(?s)<span\s+v-if="!readOnly"\s+class="st"[^>]*aria-live="polite"`).FindString(ev)
	check(st != "",
		"I33 保存状态区（.st）自身带 aria-live 播报（4.13 状态播报）",
		"只查全文有没有 aria-live 会被上传进度条蒙混过关")

	// ── 4.10 只读态（回收站笔记在编辑器里打开）──────────────────────────
	check(regexp.MustCompile(`class="st"[^>]*v-if="!readOnly"|v-if="!readOnly"[^>]*class="st"`).FindString(ev) != "" ||
		strings.Contains(ev, `v-if="!readOnly"`),
		"I35 只读态隐藏保存状态区（4.10：只读态展示保存状态是误导）",
		"只读态仍显示保存状态即该条款未落地")
	check(strings.Contains(ev, "mergedInto") && strings.Contains(ev, "ro-bar"),
		"I36 只读态顶部提示条：被合并的笔记显示去处并给跳转（4.10 / 5.2）",
		"不给跳转则合并的引导链路断裂：用户以为内容丢了")
	check(strings.Contains(ev, "trashRemaining") && strings.Contains(ev, "restoreNote"),
		"I37 只读态提示条含剩余天数与恢复按钮（4.10）",
		"")
	check(strings.Contains(ev, `if (readOnly.value) {`) && strings.Contains(ev, "MORE_ITEMS"),
		"I38 只读态过滤更多菜单，只留只读动作（4.10：不提供任何编辑入口）",
		"只读态仍列出移入回收站 / 合并即违反")
	// 4.4.2.4：状态栏右段版本号可点击跳版本历史。
	check(strings.Contains(ev, "onOpenVersions") && strings.Contains(ev, `class="ver"`),
		"I34 状态栏版本号可点击（4.4.2.4：点击跳版本历史）",
		"不可点即该条款未落地")
}

// partN：【第九轮代码审查补录】5.10.2 图床的两条约束。
//
// 二者都在 5.10.2「约束与行为」那段里，都已随 M3.3（第 3 批）的编辑器落地，
// 但实现时只做了主流程，这两条被整段漏掉。
func partN(root string) {
	ev := stripComments(readFile(filepath.Join(root, "web/src/views/NoteEditorView.vue")))

	// 5.10.2：离线 / 暂缓态下粘贴或拖放图片**必须提前拦截**，
	// 不插入占位文本、不发起上传。
	check(strings.Contains(ev, "deferredUploadToast") &&
		strings.Count(ev, "status.value.state === 'deferred'") >= 2,
		"N1 deferred 态下粘贴与拖放都提前拦截（5.10.2）",
		"事后移除占位会让用户以为图片粘贴成功过，而二进制从未被保留")
	check(strings.Contains(ev, "请恢复网络后再插入"),
		"N2 拦截时给出明确文案（5.10.2 原文口径）",
		"")
	// 5.10.2：单图 > 5 MB 时提示但允许上传（不压缩、不生成缩略图）。
	check(strings.Contains(ev, "BIG_IMAGE_BYTES") && strings.Contains(ev, "5 * 1024 * 1024"),
		"N3 单图 > 5 MB 时提示（5.10.2：提示但允许上传）",
		"大图上传耗时长且无反馈，用户会以为卡住而反复粘贴")
	check(strings.Contains(ev, "文件较大"),
		"N4 该提示是告知而非拒绝（5.10.2：允许上传）",
		"")
}

// partS：【第十三轮代码审查补录】5.17.7 的升级告警是**两个**阈值，不是一条。
//
// 5.17.7 原文："持续离线 ≥ 30 分钟，**或**累计未落库改动 ≥ 200 次"。
// 此前只实现了 30 分钟那一条 —— 高频短时离线（网络反复抖动、每敲几个字掉一次）
// 永远触发不了告警：每次掉线只有几十秒，但改动已累积几百次，风险反而比
// "安静地离线半小时"更高。
func partS(root string) {
	conn := stripComments(readFile(filepath.Join(root, "web/src/sync/connection.ts")))

	check(strings.Contains(conn, "ESCALATE_CHANGES"),
		"S2 5.17.7 第二阈值「累计未落库改动 ≥ 200 次」已实现（原文是或的关系）",
		"只实现 30 分钟那一条，高频短时离线永远触发不了告警")
	check(strings.Contains(conn, "elapsed >= ESCALATE_MS || deferredChanges >= ESCALATE_CHANGES"),
		"S3 两个阈值是「或」的关系，不是「且」",
		"写成「且」要两个条件同时满足才告警，等于把阈值提到不可替代的高度")
	check(strings.Contains(conn, "deferredChanges++"),
		"S4 未落库改动有计数点（每次进入暂缓 +1）", "")
	check(strings.Contains(conn, "deferredChanges = 0"),
		"S5 落库成功后计数清零（否则第二次离线会立刻又触发升级）",
		"")
}

// partW：【测试覆盖审查补录】5.17.5 三道拦截的**注册层级与完整性**。
//
// 5.17.5 的 C 项验收第 ⑨ 条写的是"`beforeunload` / `visibilitychange` 在
// **应用根级**注册，不在编辑器组件内"。此前脚本钉住了 beforeunload 的注册条件
// （脏时注册、保存后移除），但**整份脚本里搜不到 `visibilitychange`** ——
// 也就是说"把切后台那道拦截删掉"不会让任何判据变红。
//
// 这道拦截恰恰是最常用的一道：移动端切后台、关闭标签、跳转前**必触发**
// visibilitychange，而 beforeunload 在移动端 Safari 上根本不触发。
func partW(root string) {
	lc := stripComments(readFile(filepath.Join(root, "web/src/sync/lifecycle.ts")))
	app := stripComments(readFile(filepath.Join(root, "web/src/App.vue")))

	// ① 三道都在（visibilitychange / pagehide / beforeunload）。
	check(strings.Contains(lc, "'visibilitychange'"),
		"W1 注册 visibilitychange → hidden（5.17.5 第 ① 道，最可靠）",
		"移动端 Safari 不触发 beforeunload，少了这道等于移动端完全没拦截")
	check(strings.Contains(lc, "'pagehide'"),
		"W2 注册 pagehide 兜底（5.17.5 第 ② 道：覆盖 bfcache）",
		"")
	check(strings.Contains(lc, "'beforeunload'"),
		"W3 注册 beforeunload（5.17.5 第 ③ 道）",
		"")

	// ② 必须在**应用根级**注册，不能挂在编辑器组件里。
	// 用户可能"编辑 → 切到列表页 → 关标签"，列表页没有编辑器实例。
	check(strings.Contains(app, "installLifecycle"),
		"W4 三道拦截在应用根级安装（App.vue），不在编辑器组件内（5.17.5）",
		"挂在编辑器内时，切到列表页再关标签这道路径完全没有拦截")
	check(!strings.Contains(stripComments(readFile(filepath.Join(root,
		"web/src/views/NoteEditorView.vue"))), "addEventListener('visibilitychange'"),
		"W5 编辑器组件内不得自己注册 visibilitychange（5.17.5 明文）",
		"两处各注册一份会让切后台写两次草稿，且编辑器卸载后漏掉")

	// ③ hidden 时必须**同步**写草稿（localStorage 是同步 API，这一步必然完成）。
	check(strings.Contains(lc, "writeDraft"),
		"W6 切后台时同步落草稿（5.17.4：localStorage 是同步 API）",
		"只发网络 flush 不发草稿时，页面被杀掉就真丢了")
}
