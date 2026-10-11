// Command m210 是第 6 批（M2.10 图谱 + M2.11 备份）的黑盒验证程序。
//
// 用法：go run ./scripts/verify/m210
//
// 它不是 *_test.go：按项目纪律"只做黑盒验收、禁止新增白盒测试代码"，
// 全部断言都通过真实 HTTP 请求或对产物的独立检查完成。
package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ncruces/go-sqlite3"
	"github.com/ncruces/go-sqlite3/driver"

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
	fmt.Println("结论：M2.10/M2.11 通过 —— 图谱中心化子图 / 备份目录快照 / 校验 / 列表删除 全部符合方案书")
}

type fixture struct {
	c    *http.Client
	base string
	tok  string
	db   *sql.DB
	dir  string
}

func run() error {
	dir, err := os.MkdirTemp("", "gnote-m210-*")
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
	dist := mapFS{}
	f, closeFn, err := serveOn(store.DB, cfg, dist)
	if err != nil {
		return err
	}
	defer closeFn()
	f.dir = dir

	fmt.Println("=== A. 关系图谱（5.5.4 中心化子图 + 硬上限）===")
	partA(f)
	fmt.Println("\n=== B. 备份（5.12 目录级快照 / 校验 / 列表 / 删除）===")
	partB(f)
	fmt.Println("\n=== C. 批量操作后的图谱缓存失效（5.5.4 清空策略）===")
	partC(f)
	return nil
}

// mapFS 是最小化的前端产物，只为让 //go:embed 的替代路径可用。
type mapFS struct{}

func (mapFS) Open(name string) (fs.File, error) {
	if name == "index.html" {
		return os.Open(os.DevNull)
	}
	return nil, fs.ErrNotExist
}

func serveOn(d *sql.DB, cfg *config.Config, dist fs.FS) (*fixture, func(), error) {
	engine := routes.New(routes.Deps{DB: d, Secret: cfg.JWTSecret, Cfg: cfg, Dist: dist})
	srv := httptest.NewServer(engine)
	c := &http.Client{Timeout: 120 * time.Second}
	if r, err := post(c, srv.URL+"/api/auth/setup", `{"password":"m210-pass"}`, ""); err != nil {
		srv.Close()
		return nil, nil, err
	} else if r.Status != 201 && r.Status != 409 {
		srv.Close()
		return nil, nil, fmt.Errorf("setup 失败: status=%d", r.Status)
	}
	lr, err := post(c, srv.URL+"/api/auth/login", `{"password":"m210-pass"}`, "")
	if err != nil {
		srv.Close()
		return nil, nil, err
	}
	if lr.Cookie == "" {
		srv.Close()
		return nil, nil, fmt.Errorf("登录未拿到 Cookie")
	}
	return &fixture{c: c, base: srv.URL, tok: lr.Cookie, db: d}, func() { srv.Close() }, nil
}

// ── 请求辅助 ──────────────────────────────────────────────────────────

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

func post(c *http.Client, u, body, cookie string) (*resp, error) {
	return do(c, http.MethodPost, u, body, cookie)
}

func get(c *http.Client, u, cookie string) (*resp, error) {
	return do(c, http.MethodGet, u, "", cookie)
}

func fget(f *fixture, path string) (*resp, error) { return get(f.c, f.base+path, f.tok) }
func fpost(f *fixture, path, body string) (*resp, error) {
	return post(f.c, f.base+path, body, f.tok)
}

func fdel(f *fixture, path string) (*resp, error) {
	return do(f.c, http.MethodDelete, f.base+path, "", f.tok)
}

func fput(f *fixture, path, body string) (*resp, error) {
	return do(f.c, http.MethodPut, f.base+path, body, f.tok)
}

func check(ok bool, label, detail string) {
	total++
	if ok {
		fmt.Printf("  %-56s OK\n", label)
		return
	}
	failed++
	fmt.Printf("  ✗ %-54s %s\n", label, detail)
}

func statusOf(r *resp) int {
	if r == nil {
		return 0
	}
	return r.Status
}

func bodyOf(r *resp) []byte {
	if r == nil {
		return nil
	}
	return r.Body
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

func trim(s string) string {
	if len(s) > 160 {
		return s[:160] + "…"
	}
	return s
}

// ── 笔记 / 附件辅助 ───────────────────────────────────────────────────

type noteDTO struct {
	UID     string `json:"uid"`
	Title   string `json:"title"`
	Version int    `json:"version"`
}

func noteOf(b []byte) *noteDTO {
	var v struct {
		Data *noteDTO `json:"data"`
	}
	_ = json.Unmarshal(b, &v)
	if v.Data == nil {
		var v2 struct {
			Data noteDTO `json:"data"`
		}
		_ = json.Unmarshal(b, &v2)
		return &v2.Data
	}
	return v.Data
}

// newNote 建一篇笔记。夹具失败必须**记一条失败**，不能静默返回 nil 后跳过断言。
func newNote(f *fixture, title, content string) *noteDTO {
	r, err := fpost(f, "/api/notes", fmt.Sprintf(`{"title":%q,"content":%q}`, title, content))
	n := noteOf(bodyOf(r))
	if err != nil || statusOf(r) != 201 || n == nil || n.UID == "" {
		check(false, "夹具：新建笔记 "+title,
			fmt.Sprintf("err=%v status=%d body=%s", err, statusOf(r), trim(string(bodyOf(r)))))
		return nil
	}
	return n
}

// updateNote 更新正文（乐观锁：带 version）。
func updateNote(f *fixture, n *noteDTO, content string) *noteDTO {
	r, err := fput(f, "/api/notes/"+n.UID,
		fmt.Sprintf(`{"content":%q,"version":%d}`, content, n.Version))
	up := noteOf(bodyOf(r))
	if err != nil || statusOf(r) != 200 || up == nil {
		check(false, "夹具：更新笔记 "+n.Title,
			fmt.Sprintf("err=%v status=%d body=%s", err, statusOf(r), trim(string(bodyOf(r)))))
		return nil
	}
	return up
}

func pngBytes() []byte {
	return append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte("P"), 64)...)
}

func uploadBytes(f *fixture, noteUID, filename string, data []byte) (*resp, error) {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	h := make(textproto.MIMEHeader)
	h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="file"; filename=%q`, filename))
	h.Set("Content-Type", "image/png")
	part, err := mw.CreatePart(h)
	if err != nil {
		return nil, err
	}
	if _, err := part.Write(data); err != nil {
		return nil, err
	}
	if err := mw.Close(); err != nil {
		return nil, err
	}
	req, err := http.NewRequest(http.MethodPost,
		f.base+"/api/attachments?noteUid="+noteUID, &buf)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Cookie", "auth_token="+f.tok)
	req.Header.Set("X-Notes-Client", "1")
	return send(f.c, req)
}

// ── A 组：关系图谱（5.5.4）────────────────────────────────────────────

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

func graphOf(b []byte) *graphResp {
	var v graphResp
	if err := json.Unmarshal(b, &v); err != nil {
		return nil
	}
	return &v
}

func partA(f *fixture) {
	// 链：n1 → n2 → n3 → n4（链接语法是标准 GFM 的 /note/<uid>）
	n4 := newNote(f, "图谱末端", "末端正文")
	n3 := newNote(f, "图谱三号", "链接 [到四号](/note/"+uidOfNote(n4)+")")
	n2 := newNote(f, "图谱二号", "链接 [到三号](/note/"+uidOfNote(n3)+")")
	n1 := newNote(f, "图谱中心", "初始无链接")
	if n1 == nil || n2 == nil || n3 == nil || n4 == nil {
		return
	}

	// A1 初始：中心无出链 → 只有自己
	g := graphOf(bodyOf(mustGet(f, "/api/graph?center="+n1.UID+"&depth=2")))
	check(g != nil && len(g.Data.Nodes) == 1 && g.Data.Nodes[0].UID == n1.UID,
		"A1 无链接时图谱只有中心节点", fmt.Sprintf("nodes=%d", lenOf(g)))

	// A2 保存后新增链接 → 缓存被清空，图谱立即反映（5.5.4 缓存清空策略：保存必须清空）
	updateNote(f, n1, "链接 [到二号](/note/"+n2.UID+")")
	g2 := graphOf(bodyOf(mustGet(f, "/api/graph?center="+n1.UID+"&depth=2")))
	check(g2 != nil && len(g2.Data.Nodes) == 3 && len(g2.Data.Edges) == 2,
		"A2 保存后缓存失效：depth=2 拿到 3 节点 2 边",
		fmt.Sprintf("nodes=%d edges=%d", lenOf(g2), len(g2.Data.Edges)))

	// A3 depth=1 → 只有 2 节点
	g3 := graphOf(bodyOf(mustGet(f, "/api/graph?center="+n1.UID+"&depth=1")))
	check(g3 != nil && len(g3.Data.Nodes) == 2, "A3 depth=1 → 2 节点",
		fmt.Sprintf("nodes=%d", lenOf(g3)))

	// A4 depth 越界 → 400
	for _, d := range []string{"0", "4", "abc"} {
		r, _ := fget(f, "/api/graph?center="+n1.UID+"&depth="+d)
		check(statusOf(r) == 400, "A4 depth="+d+" → 400（上限 1–3）",
			fmt.Sprintf("status=%d", statusOf(r)))
	}

	// A5 limit=2 → 节点截断且 truncated=true（5.5.4 第 3 条）
	g5 := graphOf(bodyOf(mustGet(f, "/api/graph?center="+n1.UID+"&depth=3&limit=2")))
	check(g5 != nil && len(g5.Data.Nodes) <= 2 && g5.Data.Truncated,
		"A5 limit=2 → 节点截断且 truncated=true",
		fmt.Sprintf("nodes=%d truncated=%v", lenOf(g5), g5 != nil && g5.Data.Truncated))

	// A6 节点一律用 uid（22 字符），不得把整数 id 暴露出去
	okUID := g2 != nil
	if okUID {
		for _, nd := range g2.Data.Nodes {
			if len(nd.UID) != 22 || strings.ContainsAny(nd.UID, "+/=") {
				okUID = false
			}
		}
	}
	check(okUID, "A6 节点字段是 uid（22 字符 base64url），非整数 id",
		fmt.Sprintf("nodes=%d", lenOf(g2)))

	// A6b 入链必须进图（审查修正 M2.10-C1）
	//
	// 反向扩散曾因"先交换方向再按 b 扩散"而**永远扩散不出节点**，
	// 图谱实际只有出链。它藏得住，正是因为上面这条语料是**纯出链**链
	// （n1→n2→n3），反向有没有都不影响 A2。
	// 这条断言专盯入链：以 n3 为中心，必须能反向找到 n2（以及 n1，depth=2）。
	gIn := graphOf(bodyOf(mustGet(f, "/api/graph?center="+n3.UID+"&depth=1")))
	hasN2 := false
	if gIn != nil {
		for _, nd := range gIn.Data.Nodes {
			if nd.UID == n2.UID {
				hasN2 = true
			}
		}
	}
	check(hasN2, "A6b 入链方向：以 n3 为中心能反向找到 n2（双向 BFS，非只走出链）",
		fmt.Sprintf("nodes=%d hasN2=%v", lenOf(gIn), hasN2))

	// A7 软删除的笔记不得出现在图谱（5.5.4 第 5 步：deleted_at IS NULL 不可省）
	// 契约是 **204**（方案书 6.5：`PUT /api/notes/:uid/trash` → 204），
	// 初版这里写成 200 是**测试自身写错**，不是服务端错。
	rTrash, _ := fput(f, "/api/notes/"+n3.UID+"/trash", "")
	if statusOf(rTrash) != 204 {
		check(false, "A7 夹具：移入回收站", fmt.Sprintf("status=%d（契约 204）", statusOf(rTrash)))
	} else {
		g7 := graphOf(bodyOf(mustGet(f, "/api/graph?center="+n1.UID+"&depth=3")))
		hasN3 := false
		if g7 != nil {
			for _, nd := range g7.Data.Nodes {
				if nd.UID == n3.UID {
					hasN3 = true
				}
			}
		}
		check(!hasN3, "A7 软删除的笔记不出现在图谱（不得成为唯一能看见已删笔记的入口）",
			fmt.Sprintf("hasN3=%v nodes=%d", hasN3, lenOf(g7)))
	}
	_, _ = fput(f, "/api/notes/"+n3.UID+"/restore", "")

	// A8 归档笔记照常显示且 isArchived=true（5.5.4：归档不在此过滤）
	rArch, _ := fput(f, "/api/notes/"+n2.UID+"/archive", `{"value":true}`)
	if statusOf(rArch) != 200 {
		check(false, "A8 夹具：归档", fmt.Sprintf("status=%d", statusOf(rArch)))
	} else {
		g8 := graphOf(bodyOf(mustGet(f, "/api/graph?center="+n1.UID+"&depth=2")))
		found, arch := false, false
		if g8 != nil {
			for _, nd := range g8.Data.Nodes {
				if nd.UID == n2.UID {
					found, arch = true, nd.IsArchived
				}
			}
		}
		check(found && arch, "A8 归档笔记照常显示且 isArchived=true",
			fmt.Sprintf("found=%v isArchived=%v", found, arch))
	}

	// A9 mode=all → 全图，且不含归档 / 软删
	g9 := graphOf(bodyOf(mustGet(f, "/api/graph?mode=all&depth=1")))
	clean := g9 != nil && len(g9.Data.Nodes) > 0
	if clean {
		for _, nd := range g9.Data.Nodes {
			if nd.IsArchived {
				clean = false
			}
		}
	}
	check(clean, "A9 mode=all → 全图只含未归档且未删除的笔记",
		fmt.Sprintf("nodes=%d", lenOf(g9)))

	// A10 center 为空 → 取最近编辑的笔记
	g10 := graphOf(bodyOf(mustGet(f, "/api/graph")))
	check(g10 != nil && len(g10.Data.Nodes) >= 1, "A10 center 为空 → 取最近编辑的笔记为中心",
		fmt.Sprintf("nodes=%d", lenOf(g10)))

	// A11 center 不存在 → 404
	r404, _ := fget(f, "/api/graph?center=nonexistent-uid-0000")
	check(statusOf(r404) == 404 && codeOf(bodyOf(r404)) == "NOT_FOUND",
		"A11 center 不存在 → 404 NOT_FOUND",
		fmt.Sprintf("status=%d code=%s", statusOf(r404), codeOf(bodyOf(r404))))

	// A12 未登录 → 401
	req, _ := http.NewRequest(http.MethodGet, f.base+"/api/graph?center="+n1.UID, nil)
	rAnon, err := send(f.c, req)
	check(err == nil && statusOf(rAnon) == 401, "A12 未登录读图谱 → 401",
		fmt.Sprintf("status=%d", statusOf(rAnon)))

	// A13 缺 CSRF 头 → 403（GET 不需要 CSRF，故这条用 POST 之外的方式不可行；
	//     图谱是 GET，缺头应仍 200 —— 这里断言"GET 不需要 CSRF 头"）
	check(statusOf(mustGet(f, "/api/graph?center="+n1.UID)) == 200,
		"A13 GET 不需要 CSRF 头 → 200", "")
}

func uidOfNote(n *noteDTO) string {
	if n == nil {
		return ""
	}
	return n.UID
}

func lenOf(g *graphResp) int {
	if g == nil {
		return -1
	}
	return len(g.Data.Nodes)
}

func mustGet(f *fixture, path string) *resp {
	r, err := fget(f, path)
	if err != nil {
		return &resp{}
	}
	return r
}

// ── B 组：备份（5.12）─────────────────────────────────────────────────

func partB(f *fixture) {
	ctx := context.Background()
	backupDir := services.ResolveBackupDir(ctx, f.db, f.dir)

	// 夹具：一篇带附件的笔记（5.12.2 要求备份含 uploads/）
	n := newNote(f, "备份宿主", "正文")
	if n == nil {
		return
	}
	rUp, errUp := uploadBytes(f, n.UID, "b.png", pngBytes())
	if errUp != nil || statusOf(rUp) != 201 {
		check(false, "B 组夹具：上传附件",
			fmt.Sprintf("err=%v status=%d body=%s", errUp, statusOf(rUp), trim(string(bodyOf(rUp)))))
		return
	}

	// B1 POST /api/backup → 202 + jobId
	rB, err := fpost(f, "/api/backup", "")
	jobID := jobIDOf(bodyOf(rB))
	check(err == nil && statusOf(rB) == 202 && jobID != "",
		"B1 POST /api/backup → 202 + jobId",
		fmt.Sprintf("status=%d body=%s", statusOf(rB), trim(string(bodyOf(rB)))))
	if jobID == "" {
		return
	}

	// B2 GET /api/backup/:jobId 可轮询到终态，且 percent 恒为 null
	st, ok := pollJob(f, jobID)
	check(ok, "B2 GET /api/backup/:jobId 轮询到终态（done）",
		fmt.Sprintf("status=%q err=%q", st.Status, st.Error))
	check(st.Status == "done" && st.Percent == nil,
		"B3 percent 恒为 null（VACUUM INTO 无中间进度）",
		fmt.Sprintf("status=%q percent=%v", st.Status, st.Percent))

	// B4 备份目录含 notes.db + uploads/ + manifest.json
	entry := latestBackup(backupDir)
	if entry == "" {
		check(false, "B4 备份目录应存在", backupDir)
		return
	}
	full := filepath.Join(backupDir, entry)
	_, eDB := os.Stat(filepath.Join(full, db.DBFileName))
	_, eUp := os.Stat(filepath.Join(full, "uploads"))
	_, eMan := os.Stat(filepath.Join(full, "manifest.json"))
	check(eDB == nil && eUp == nil && eMan == nil,
		"B4 备份目录含 notes.db + uploads/ + manifest.json（5.12.2）",
		fmt.Sprintf("db=%v uploads=%v manifest=%v", eDB, eUp, eMan))

	// B5 对副本独立执行 PRAGMA quick_check（不复用服务端的校验函数）
	//
	// 这里**自己打开副本**跑 PRAGMA，而不是调用 db.VerifyBackupCopy：
	// 用被测代码自带的校验函数去验它自己，等于没验。
	res, verr := quickCheckCopy(filepath.Join(full, db.DBFileName))
	check(verr == nil && res == "ok", "B5 副本独立 quick_check → ok（5.12.3）",
		fmt.Sprintf("res=%q err=%v", res, verr))

	// B6 manifest 字段齐全且 verified=true
	m, mOK := readManifest(full)
	check(mOK && m.Verified && m.NoteCount > 0 && m.AttachmentCount > 0 &&
		m.DBSize > 0 && m.CreatedAt != "" && m.SQLiteVersion != "" && m.AppVersion != "",
		"B6 manifest 字段齐全且 verified=true（含 noteCount / dbSize / attachmentCount）",
		fmt.Sprintf("verified=%v notes=%d atts=%d size=%d ver=%q app=%q",
			m.Verified, m.NoteCount, m.AttachmentCount, m.DBSize, m.SQLiteVersion, m.AppVersion))

	// B7 备份里的附件文件确实存在
	attFiles := countFiles(filepath.Join(full, "uploads"))
	check(attFiles > 0, "B7 备份含附件文件（ uploads/ 非空）",
		fmt.Sprintf("files=%d", attFiles))

	// B8 列表 GET /api/backups → 含该项且 verified=true
	lst := listBackups(f)
	found := false
	for _, b := range lst {
		if b.Name == entry {
			found = b.Verified && b.DBSize > 0 && b.NoteCount > 0
		}
	}
	check(found, "B8 GET /api/backups → 含该备份且 verified=true、dbSize>0",
		fmt.Sprintf("n=%d want=%s", len(lst), entry))

	// B9 并发保护：持排他锁让第一次备份卡在 VACUUM INTO（busy_timeout 5 s 窗口），
	//    期间第二次请求必须 409 BACKUP_IN_PROGRESS
	//
	// 为什么要这么绕：备份在空库上是毫秒级的，直接连发两次请求会"两次都成功"，
	// 断言就变成随机失败。用排他锁把第一次备份钉在 5 s 的等待窗口里，
	// 409 才是**确定性**可观测的。
	hold, herr := driver.Open("file:"+filepath.ToSlash(filepath.Join(f.dir, db.DBFileName)),
		func(c *sqlite3.Conn) error { return nil })
	if herr != nil {
		check(false, "B9 夹具：打开第二连接", herr.Error())
	} else {
		if _, e2 := hold.ExecContext(ctx, "BEGIN EXCLUSIVE"); e2 != nil {
			check(false, "B9 夹具：BEGIN EXCLUSIVE", e2.Error())
		} else {
			first, _ := fpost(f, "/api/backup", "")
			firstID := jobIDOf(bodyOf(first))
			second, _ := fpost(f, "/api/backup", "")
			check(statusOf(second) == 409 && codeOf(bodyOf(second)) == "BACKUP_IN_PROGRESS",
				"B9 并发触发 → 409 BACKUP_IN_PROGRESS",
				fmt.Sprintf("first=%d second=%d code=%s", statusOf(first), statusOf(second),
					codeOf(bodyOf(second))))
			_, _ = hold.ExecContext(ctx, "ROLLBACK")
			// 【审查修正 M2.10-D1｜B9 必须等第一个备份跑完】
			//
			// 原本拿到 409 就往下走，把一个**仍在执行**的备份丢在后台。
			// B11 紧接着发两次备份，两次都撞 409 → 一次都没成功 → 轮换压根没执行
			// → 目录数仍是 2。上一轮它能过只是碰巧前面那个已经跑完，
			// 这是典型的**有时红有时绿**。
			if firstID != "" {
				if _, ok2 := pollJob(f, firstID); !ok2 {
					check(false, "B9 收尾：等待被阻塞的备份到终态", "超时")
				}
			}
		}
		_ = hold.Close()
	}

	// B10 任务 id 不存在 → 404
	rMissing, _ := fget(f, "/api/backup/no-such-job")
	check(statusOf(rMissing) == 404 && codeOf(bodyOf(rMissing)) == "NOT_FOUND",
		"B10 不存在的 jobId → 404 NOT_FOUND",
		fmt.Sprintf("status=%d code=%s", statusOf(rMissing), codeOf(bodyOf(rMissing))))

	// B11 轮换：backup_retain_count=1 → 再备份一次后只剩 1 个目录
	if rp, _ := fput(f, "/api/preferences", `{"backup_retain_count":1}`); statusOf(rp) != 200 {
		check(false, "B11 夹具：设置 backup_retain_count=1", fmt.Sprintf("status=%d", statusOf(rp)))
	} else {
		// 【审查修正 M2.10-D1】先断言"两次备份都真的成功了"，再断言目录数。
		// 原写法只比对目录数：备份全撞 409 时，目录数是 2 且**没有任何一次轮换**
		// —— 报出来的失败信息（"n=2"）完全指不向真正的成因。
		ok1 := waitBackup(f)
		ok2 := waitBackup(f)
		lst2 := listBackups(f)
		check(ok1 && ok2, "B11 夹具：两次备份均成功完成（否则轮换未执行，下面的条数无意义）",
			fmt.Sprintf("ok1=%v ok2=%v", ok1, ok2))
		check(ok1 && ok2 && len(lst2) == 1,
			"B11 backup_retain_count=1 → 轮换后只剩 1 个备份目录",
			fmt.Sprintf("n=%d ok1=%v ok2=%v", len(lst2), ok1, ok2))
		_, _ = fput(f, "/api/preferences", `{"backup_retain_count":7}`)
	}

	// B12 删除备份：合法名 → 204 且目录消失；再删 → 404
	lst3 := listBackups(f)
	if len(lst3) == 0 {
		check(false, "B12 夹具：应存在可删除的备份", "empty")
	} else {
		name := lst3[0].Name
		rDel, _ := fdel(f, "/api/backups/"+name)
		_, still := os.Stat(filepath.Join(backupDir, name))
		check(statusOf(rDel) == 204 && os.IsNotExist(still),
			"B12 DELETE /api/backups/:name → 204 且目录消失",
			fmt.Sprintf("status=%d exists=%v", statusOf(rDel), still == nil))
		rAgain, _ := fdel(f, "/api/backups/"+name)
		check(statusOf(rAgain) == 404, "B13 删除不存在的备份 → 404",
			fmt.Sprintf("status=%d", statusOf(rAgain)))
	}

	// B14 目录名白名单：含 .. 与分隔符一律 400（5.12.1 路径穿越）
	for _, bad := range []string{"..", "..%2Fdata", "a/b", "backup-../../evil"} {
		rBad, _ := fdel(f, "/api/backups/"+bad)
		check(statusOf(rBad) == 400 || statusOf(rBad) == 404,
			"B14 非法备份名 → 400/404（不得删除到备份目录之外） name="+bad,
			fmt.Sprintf("status=%d", statusOf(rBad)))
	}

	// B15 未登录 → 401
	req, _ := http.NewRequest(http.MethodPost, f.base+"/api/backup", nil)
	rAnon, err := send(f.c, req)
	check(err == nil && statusOf(rAnon) == 401, "B15 未登录触发备份 → 401",
		fmt.Sprintf("status=%d", statusOf(rAnon)))

	// B16 缺 CSRF 头 → 403
	req2, _ := http.NewRequest(http.MethodPost, f.base+"/api/backup", nil)
	req2.Header.Set("Cookie", "auth_token="+f.tok)
	rCsrf, err := send(f.c, req2)
	check(err == nil && statusOf(rCsrf) == 403 && codeOf(bodyOf(rCsrf)) == "FORBIDDEN",
		"B16 缺 X-Notes-Client 头 → 403 FORBIDDEN",
		fmt.Sprintf("status=%d code=%s", statusOf(rCsrf), codeOf(bodyOf(rCsrf))))
}

// ── 备份辅助 ──────────────────────────────────────────────────────────

func jobIDOf(b []byte) string {
	var v struct {
		Data struct {
			JobID string `json:"jobId"`
		} `json:"data"`
	}
	_ = json.Unmarshal(b, &v)
	return v.Data.JobID
}

func jobStatus(f *fixture, id string) (*services.BackupJob, *resp) {
	r, err := fget(f, "/api/backup/"+id)
	if err != nil {
		return nil, nil
	}
	var v struct {
		Data services.BackupJob `json:"data"`
	}
	_ = json.Unmarshal(bodyOf(r), &v)
	return &v.Data, r
}

func pollJob(f *fixture, id string) (*services.BackupJob, bool) {
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		j, _ := jobStatus(f, id)
		if j != nil && j.Status != services.BackupRunning {
			return j, true
		}
		time.Sleep(100 * time.Millisecond)
	}
	j, _ := jobStatus(f, id)
	return j, false
}

// waitBackup 触发一次备份并等到终态，返回是否成功。
//
// 【审查修正 M2.10-D1】409 时**重试**而不是直接放弃：前一个备份可能还在跑
// （B9 故意留过一个），此时 409 是**正确行为**，不是失败。给一个宽松的截止时限，
// 超时仍未成功才判失败 —— 这样既不会把正常的并发保护误报成缺陷，
// 也不会把"备份真的卡死"（backupRunning 永远不复位）掩盖过去。
func waitBackup(f *fixture) bool {
	deadline := time.Now().Add(60 * time.Second)
	for {
		r, _ := fpost(f, "/api/backup", "")
		id := jobIDOf(bodyOf(r))
		if id != "" {
			j, ok := pollJob(f, id)
			return ok && j != nil && j.Status == services.BackupDone
		}
		if codeOf(bodyOf(r)) != "BACKUP_IN_PROGRESS" {
			return false // 非 409 的失败（如 401/403）不必重试
		}
		if !time.Now().Before(deadline) {
			return false
		}
		time.Sleep(200 * time.Millisecond)
	}
}

type backupInfo struct {
	Name            string `json:"name"`
	CreatedAt       string `json:"createdAt"`
	NoteCount       int    `json:"noteCount"`
	AttachmentCount int    `json:"attachmentCount"`
	Verified        bool   `json:"verified"`
	DBSize          int64  `json:"dbSize"`
}

func listBackups(f *fixture) []backupInfo {
	r, err := fget(f, "/api/backups")
	if err != nil {
		return nil
	}
	var v struct {
		Data []backupInfo `json:"data"`
	}
	_ = json.Unmarshal(bodyOf(r), &v)
	return v.Data
}

func latestBackup(dir string) string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	best := ""
	for _, e := range entries {
		if e.IsDir() && e.Name() > best {
			best = e.Name()
		}
	}
	return best
}

// readManifest 直接读备份目录里的 manifest.json（不经服务端，避免"自己验自己"）。
func readManifest(dir string) (services.Manifest, bool) {
	b, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return services.Manifest{}, false
	}
	var m services.Manifest
	if err := json.Unmarshal(b, &m); err != nil {
		return services.Manifest{}, false
	}
	return m, true
}

// quickCheckCopy 独立打开备份副本执行 PRAGMA quick_check。
//
// 不用 db.VerifyBackupCopy：那是被测代码自带的校验函数，用它验自己等于没验。
func quickCheckCopy(path string) (string, error) {
	d, err := driver.Open("file:"+filepath.ToSlash(path),
		func(c *sqlite3.Conn) error { return nil })
	if err != nil {
		return "", err
	}
	defer func() { _ = d.Close() }()
	var res string
	if err := d.QueryRowContext(context.Background(), "PRAGMA quick_check").Scan(&res); err != nil {
		return "", err
	}
	return res, nil
}

func countFiles(dir string) int {
	n := 0
	_ = filepath.WalkDir(dir, func(p string, de os.DirEntry, err error) error {
		if err == nil && !de.IsDir() {
			n++
		}
		return nil
	})
	return n
}

// ── C 组：批量软删 / 恢复必须清图谱缓存（审查修正 M2.10-B2）──────────────
//
// 为什么单独成组：单篇 TrashNote / RestoreNote 的清缓存已被 A7 间接覆盖
// （A7 断言软删后节点消失，若不清缓存那条就会挂）。但批量的 `trash` / `restore`
// 走的是 BatchNotes 另一条代码路径，A7 覆盖不到 —— 它漏清时 A 组**全绿**，
// 这正是缺陷能藏住的原因。
func partC(f *fixture) {
	hub := newNote(f, "批量缓存中心", "中心正文")
	target := newNote(f, "批量缓存目标", "链接 [到中心](/note/"+uidOfNote(hub)+")")
	victim := newNote(f, "批量缓存待删", "链接 [到中心](/note/"+uidOfNote(hub)+")")
	if hub == nil || target == nil || victim == nil {
		return
	}

	// C1 夹具前提：先查一次，让图谱缓存里有 hub 的子图（否则"清没清"无从对比）
	g0 := graphOf(bodyOf(mustGet(f, "/api/graph?center="+hub.UID+"&depth=2")))
	if g0 == nil {
		check(false, "C1 夹具：首次查询图谱", "解析失败")
		return
	}
	hadVictim := false
	for _, nd := range g0.Data.Nodes {
		if nd.UID == victim.UID {
			hadVictim = true
		}
	}
	check(hadVictim, "C1 批量删除前，victim 在图谱上（夹具前提）",
		fmt.Sprintf("nodes=%d", lenOf(g0)))

	// C2 批量软删 → 图谱立即不再含 victim（缓存必须被清空）
	rB, err := fpost(f, "/api/notes/batch",
		fmt.Sprintf(`{"action":"trash","uids":[%q]}`, victim.UID))
	if err != nil || statusOf(rB) != 200 {
		check(false, "C2 夹具：批量软删", fmt.Sprintf("status=%d err=%v", statusOf(rB), err))
		return
	}
	g1 := graphOf(bodyOf(mustGet(f, "/api/graph?center="+hub.UID+"&depth=2")))
	stillThere := false
	if g1 != nil {
		for _, nd := range g1.Data.Nodes {
			if nd.UID == victim.UID {
				stillThere = true
			}
		}
	}
	check(!stillThere,
		"C2 批量软删后图谱立即不含该节点（缓存已清空，5.5.4 表格）",
		fmt.Sprintf("stillThere=%v nodes=%d", stillThere, lenOf(g1)))

	// C3 批量恢复 → 图谱立即恢复该节点
	rR, err := fpost(f, "/api/notes/batch",
		fmt.Sprintf(`{"action":"restore","uids":[%q]}`, victim.UID))
	if err != nil || statusOf(rR) != 200 {
		check(false, "C3 夹具：批量恢复", fmt.Sprintf("status=%d err=%v", statusOf(rR), err))
		return
	}
	g2 := graphOf(bodyOf(mustGet(f, "/api/graph?center="+hub.UID+"&depth=2")))
	back := false
	if g2 != nil {
		for _, nd := range g2.Data.Nodes {
			if nd.UID == victim.UID {
				back = true
			}
		}
	}
	check(back, "C3 批量恢复后图谱立即恢复该节点（缓存已清空）",
		fmt.Sprintf("back=%v nodes=%d", back, lenOf(g2)))

	// C4 反例：批量归档**不得**因缓存被清而丢失归档节点
	//     （5.5.4 明确归档不清缓存，且归档节点照常显示）
	_, _ = fpost(f, "/api/notes/batch", fmt.Sprintf(`{"action":"archive","uids":[%q]}`, target.UID))
	g3 := graphOf(bodyOf(mustGet(f, "/api/graph?center="+hub.UID+"&depth=2")))
	// 【审查修正 M2.10-D2】诊断拆成两维：原写法把"节点不在图谱"与
	// "节点在但 isArchived 未刷新"混成一个 false，二者成因完全不同
	// （前者是被误剔除，后者是缓存未失效），混在一起只能靠猜。
	found4, arch4 := false, false
	if g3 != nil {
		for _, nd := range g3.Data.Nodes {
			if nd.UID == target.UID {
				found4, arch4 = true, nd.IsArchived
			}
		}
	}
	check(found4, "C4a 批量归档后该节点**仍在**图谱（归档不剔除节点）",
		fmt.Sprintf("found=%v nodes=%d", found4, lenOf(g3)))
	check(found4 && arch4, "C4b 批量归档后该节点 isArchived=true（缓存已失效）",
		fmt.Sprintf("found=%v isArchived=%v", found4, arch4))

	// C4c 反向钉死"只改了指定的那一篇"（审查修正 M2.10-C4 的直接回归）
	//
	// 原缺陷是**实参错位**：归档的是 `id = v`（0 或 1）那条，而不是传入的 uid。
	// C4a/C4b 只能说明"目标归档了"，说明不了"没误伤别人" —— 若将来又写错位，
	// 且碰巧 id=1 就是 target，C4a/C4b 会全绿。这条断言盯住中心节点 hub
	// **不得**被连带归档，正是"改错了对象"的判据。
	hubArchived := false
	if g3 != nil {
		for _, nd := range g3.Data.Nodes {
			if nd.UID == hub.UID {
				hubArchived = nd.IsArchived
			}
		}
	}
	check(!hubArchived, "C4c 批量归档未误伤其它笔记（hub 仍为未归档）",
		fmt.Sprintf("hubArchived=%v", hubArchived))
}
