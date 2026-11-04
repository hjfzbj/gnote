// Command m212 是第 7 批（M2.12 导入导出）的黑盒验证程序。
//
// 用法：go run ./scripts/verify/m212
//
// 它不是 *_test.go：按项目纪律"只做黑盒验收、禁止新增白盒测试代码"，
// 全部断言都通过真实 HTTP 请求或对产物的独立检查完成。
package main

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"net/url"
	"notes/internal/config"
	"notes/internal/db"
	"notes/internal/routes"
	"notes/internal/services"
	"os"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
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
	fmt.Println("结论：M2.12 通过 —— 导出包结构 / 往返等价 / 资源导入 / 任务状态机 全部符合方案书")
}

type fixture struct {
	c    *http.Client
	base string
	tok  string
	db   *sql.DB
	dir  string
}

func run() error {
	dir, err := os.MkdirTemp("", "gnote-m212-*")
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

	fmt.Println("=== A. 导出（5.11.0 / 5.11.1）===")
	partA(f)
	fmt.Println("\n=== B. 导出包回导：uid 不变、正文逐字节一致（5.11.2 / 验收 B②）===")
	partB(f)
	fmt.Println("\n=== C. 散装 .md 与第三方语法转换（5.11.6）===")
	partC(f)
	fmt.Println("\n=== D. 资源导入策略与 SSRF 防护（5.11.3 / 5.11.3.1）===")
	partD(f)
	fmt.Println("\n=== E. 任务状态机与取消（5.11.3.5 / 6.5）===")
	partE(f)
	fmt.Println("\n=== F. 索引重建与规模上限（5.11.5 / 3.3）===")
	partF(f)
	fmt.Println("\n=== G. 来源软件 / 正文改写边界 / 导出粒度（第四十三轮）===")
	partG(f)
	fmt.Println("\n=== H. SPA 回退的 HTTP 语义（第四十四轮）===")
	partH(f)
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
	if r, err := post(c, srv.URL+"/api/auth/setup", `{"password":"m212-pass"}`, ""); err != nil {
		srv.Close()
		return nil, nil, err
	} else if r.Status != 201 && r.Status != 409 {
		srv.Close()
		return nil, nil, fmt.Errorf("setup 失败: status=%d", r.Status)
	}
	lr, err := post(c, srv.URL+"/api/auth/login", `{"password":"m212-pass"}`, "")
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

// updateNote 更新正文（乐观锁：带 version）。
//
// **必须同时带上 title**：`PUT /api/notes/:uid` 是**全量覆盖式**
// （方案书 6.5 写接口表，`Title` 为 string、未提供即空串）。只发 content
// 会把 title 清空 —— 后续导出 / 导入的"标题往返"断言会全部落空，
// 而报错信息只显示 `title=`，指不向真正的原因。
func updateNote(f *fixture, n *noteDTO, content string) *noteDTO {
	r, err := fput(f, "/api/notes/"+n.UID,
		fmt.Sprintf(`{"title":%q,"content":%q,"version":%d}`, n.Title, content, n.Version))
	up := noteOf(bodyOf(r))
	if err != nil || statusOf(r) != 200 || up == nil {
		check(false, "夹具：更新笔记 "+n.Title,
			fmt.Sprintf("err=%v status=%d body=%s", err, statusOf(r), trim(string(bodyOf(r)))))
		return nil
	}
	// 自检：全量覆盖式语义下，忘了带 title 会把它清空。
	// 不在这里挡住的话，下游只看到 `title=` 这样的空值，极难定位。
	if n.Title != "" && up.Title != n.Title {
		check(false, "夹具：更新后 title 未被清空（全量覆盖必须带上 title）",
			fmt.Sprintf("want=%s got=%s", n.Title, up.Title))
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

// ── ZIP 辅助 ──────────────────────────────────────────────────────────

func buildZip(entries map[string][]byte) []byte {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	names := make([]string, 0, len(entries))
	for k := range entries {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, n := range names {
		w, err := zw.Create(n)
		if err != nil {
			continue
		}
		_, _ = w.Write(entries[n])
	}
	_ = zw.Close()
	return buf.Bytes()
}

func openZip(b []byte) *zip.Reader {
	zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		return nil
	}
	return zr
}

func zipHas(zr *zip.Reader, name string) bool {
	if zr == nil {
		return false
	}
	for _, f := range zr.File {
		if f.Name == name {
			return true
		}
	}
	return false
}

func zipRead(zr *zip.Reader, name string) ([]byte, bool) {
	if zr == nil {
		return nil, false
	}
	for _, f := range zr.File {
		if f.Name != name {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return nil, false
		}
		b, err := io.ReadAll(rc)
		_ = rc.Close()
		return b, err == nil
	}
	return nil, false
}

// ── 上传辅助 ──────────────────────────────────────────────────────────

type uploadPart struct {
	field    string
	filename string
	data     []byte
}

// postFiles 发一个 multipart 请求（可带多个文件段与文本段）。
//
// 字段名不写死：导入端点按 form.File 全量遍历，测试也不该绑定某一个名字。
func postFiles(f *fixture, path, query string, fields map[string]string,
	parts []uploadPart) (*resp, error) {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	keys := make([]string, 0, len(fields))
	for k := range fields {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		_ = mw.WriteField(k, fields[k])
	}
	for _, p := range parts {
		h := make(textproto.MIMEHeader)
		h.Set("Content-Disposition",
			fmt.Sprintf(`form-data; name=%q; filename=%q`, p.field, p.filename))
		h.Set("Content-Type", "application/octet-stream")
		w, err := mw.CreatePart(h)
		if err != nil {
			return nil, err
		}
		if _, err := w.Write(p.data); err != nil {
			return nil, err
		}
	}
	if err := mw.Close(); err != nil {
		return nil, err
	}
	u := f.base + path
	if query != "" {
		u += "?" + query
	}
	req, err := http.NewRequest(http.MethodPost, u, &buf)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Cookie", "auth_token="+f.tok)
	req.Header.Set("X-Notes-Client", "1")
	return send(f.c, req)
}

// ── 导入任务轮询 ──────────────────────────────────────────────────────

// pngStub 是"看起来像 PNG"的最小字节序列。
//
// Upload 的魔数白名单只认文件头，而 C9 验的是"同时上传的附带文件被当成资源
// 落盘并改写链接"，不是解码图片本身，故给到 IHDR 之前即可。
var pngStub = []byte{
	0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a,
	0x00, 0x00, 0x00, 0x0d, 'I', 'H', 'D', 'R',
	0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
	0x08, 0x06, 0x00, 0x00, 0x00, 0x1f, 0x15, 0xc4, 0x89,
}

type importNotes struct {
	Total   int `json:"total"`
	Created int `json:"created"`
	Skipped int `json:"skipped"`
}

type importAssetFail struct {
	Note   string `json:"note"`
	URL    string `json:"url"`
	Reason string `json:"reason"`
}

type importAssets struct {
	Total           int               `json:"total"`
	Downloaded      int               `json:"downloaded"`
	FromPackage     int               `json:"fromPackage"`
	FromDataUri     int               `json:"fromDataUri"`
	Deduped         int               `json:"deduped"`
	KeptOriginal    int               `json:"keptOriginal"`
	SkippedExternal int               `json:"skippedExternal"`
	Failed          []importAssetFail `json:"failed"`
}

type importJobDTO struct {
	ID       string `json:"id"`
	Status   string `json:"status"`
	Error    string `json:"error"`
	Progress struct {
		Phase   string `json:"phase"`
		Current *int   `json:"current"`
		Total   *int   `json:"total"`
		Percent *int   `json:"percent"`
	} `json:"progress"`
	Notes        *importNotes  `json:"notes"`
	Assets       *importAssets `json:"assets"`
	Options      *importOpts   `json:"options"`
	UIDConflicts int           `json:"uidConflicts"`
	Warnings     []string      `json:"warnings"`
}

// importOpts 是报告里回显的"本次生效选项"（第四十二轮 / 第四十三轮加 source）。
type importOpts struct {
	Source      string `json:"source"`
	AssetPolicy string `json:"assetPolicy"`
	Cleanup     bool   `json:"cleanup"`
	InlineTags  bool   `json:"inlineTags"`
	FolderID    *int64 `json:"folderId"`
}

func jobOf(b []byte) *importJobDTO {
	var v struct {
		Data *importJobDTO `json:"data"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return nil
	}
	return v.Data
}

func importTerminal(s string) bool {
	return s == "done" || s == "failed" || s == "cancelled"
}

// pollImport 轮询到终态，返回最后一个状态。
func pollImport(f *fixture, jobID string) *importJobDTO {
	deadline := time.Now().Add(120 * time.Second)
	var last *importJobDTO
	for {
		r, err := fget(f, "/api/import/"+jobID)
		if err != nil {
			return last
		}
		j := jobOf(bodyOf(r))
		if j == nil {
			return last
		}
		last = j
		if importTerminal(j.Status) {
			return last
		}
		if !time.Now().Before(deadline) {
			return last
		}
		time.Sleep(150 * time.Millisecond)
	}
}

// importZip 上传一个 ZIP 并等到终态。
func importZip(f *fixture, data []byte, query string) (*importJobDTO, bool) {
	r, err := postFiles(f, "/api/import", query, nil,
		[]uploadPart{{field: "file", filename: "notes-export.zip", data: data}})
	if err != nil {
		check(false, "夹具：上传导入包", err.Error())
		return nil, false
	}
	if statusOf(r) != 202 {
		check(false, "夹具：上传导入包 → 202", fmt.Sprintf("status=%d body=%s",
			statusOf(r), trim(string(bodyOf(r)))))
		return nil, false
	}
	var created struct {
		Data struct {
			JobID string `json:"jobId"`
		} `json:"data"`
	}
	_ = json.Unmarshal(bodyOf(r), &created)
	if created.Data.JobID == "" {
		check(false, "夹具：拿到 jobId", trim(string(bodyOf(r))))
		return nil, false
	}
	j := pollImport(f, created.Data.JobID)
	if j == nil {
		check(false, "夹具：轮询导入任务", "无响应")
		return nil, false
	}
	return j, true
}

// importLoose 上传若干散装 .md 并等到终态。
func importLoose(f *fixture, files map[string]string, query string) (*importJobDTO, bool) {
	parts := make([]uploadPart, 0, len(files))
	names := make([]string, 0, len(files))
	for k := range files {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, n := range names {
		parts = append(parts, uploadPart{field: "file", filename: n, data: []byte(files[n])})
	}
	r, err := postFiles(f, "/api/import", query, nil, parts)
	if err != nil || statusOf(r) != 202 {
		check(false, "夹具：上传散装 .md → 202", fmt.Sprintf("err=%v status=%d", err, statusOf(r)))
		return nil, false
	}
	var created struct {
		Data struct {
			JobID string `json:"jobId"`
		} `json:"data"`
	}
	_ = json.Unmarshal(bodyOf(r), &created)
	if created.Data.JobID == "" {
		check(false, "夹具：拿到 jobId", trim(string(bodyOf(r))))
		return nil, false
	}
	j := pollImport(f, created.Data.JobID)
	if j == nil {
		check(false, "夹具：轮询导入任务", "无响应")
		return nil, false
	}
	return j, true
}

// importLooseRaw 上传任意 parts 并等到终态。
//
// 与 importLoose 的区别只有一个：内容按 []byte 给（散装导入可以**同时**带图片
// 等二进制资源，见第四十轮的 C9）。分成两个函数而不是给 importLoose 加参数，
// 是为了不动既有用例的调用点。
func importLooseRaw(f *fixture, parts []uploadPart, query string) (*importJobDTO, bool) {
	r, err := postFiles(f, "/api/import", query, nil, parts)
	if err != nil || statusOf(r) != 202 {
		check(false, "夹具：上传散装文件 → 202", fmt.Sprintf("err=%v status=%d", err, statusOf(r)))
		return nil, false
	}
	var created struct {
		Data struct {
			JobID string `json:"jobId"`
		} `json:"data"`
	}
	_ = json.Unmarshal(bodyOf(r), &created)
	if created.Data.JobID == "" {
		check(false, "夹具：拿到 jobId", trim(string(bodyOf(r))))
		return nil, false
	}
	j := pollImport(f, created.Data.JobID)
	if j == nil {
		check(false, "夹具：轮询导入任务", "无响应")
		return nil, false
	}
	return j, true
}

// ── 夹具辅助 ──────────────────────────────────────────────────────────

func createFolder(f *fixture, name string, parentID *int64) *int64 {
	body := fmt.Sprintf(`{"name":%q`, name)
	if parentID != nil {
		body += fmt.Sprintf(`,"parentId":%d`, *parentID)
	}
	body += `}`
	r, err := fpost(f, "/api/folders", body)
	if err != nil || statusOf(r) != 201 {
		check(false, "夹具：新建文件夹 "+name,
			fmt.Sprintf("err=%v status=%d body=%s", err, statusOf(r), trim(string(bodyOf(r)))))
		return nil
	}
	var v struct {
		Data struct {
			ID int64 `json:"id"`
		} `json:"data"`
	}
	_ = json.Unmarshal(bodyOf(r), &v)
	if v.Data.ID == 0 {
		check(false, "夹具：新建文件夹返回 id "+name, trim(string(bodyOf(r))))
		return nil
	}
	id := v.Data.ID
	return &id
}

func newNoteIn(f *fixture, title, content string, folderID *int64) *noteDTO {
	body := fmt.Sprintf(`{"title":%q,"content":%q`, title, content)
	if folderID != nil {
		body += fmt.Sprintf(`,"folderId":%d`, *folderID)
	}
	body += `}`
	r, err := fpost(f, "/api/notes", body)
	n := noteOf(bodyOf(r))
	if err != nil || statusOf(r) != 201 || n == nil || n.UID == "" {
		check(false, "夹具：新建笔记 "+title,
			fmt.Sprintf("err=%v status=%d body=%s", err, statusOf(r), trim(string(bodyOf(r)))))
		return nil
	}
	return n
}

func createTag(f *fixture, name string) *int64 {
	r, err := fpost(f, "/api/tags", fmt.Sprintf(`{"name":%q,"color":"#3b82f6"}`, name))
	if err != nil || statusOf(r) != 201 {
		check(false, "夹具：新建标签 "+name,
			fmt.Sprintf("err=%v status=%d body=%s", err, statusOf(r), trim(string(bodyOf(r)))))
		return nil
	}
	var v struct {
		Data struct {
			ID int64 `json:"id"`
		} `json:"data"`
	}
	_ = json.Unmarshal(bodyOf(r), &v)
	if v.Data.ID == 0 {
		check(false, "夹具：新建标签返回 id "+name, trim(string(bodyOf(r))))
		return nil
	}
	id := v.Data.ID
	return &id
}

// attachTag 给笔记打标签（6.5 PUT /api/notes/:uid/tags → **204**）。
//
// 契约见方案书 6.5 写接口表：`PUT /api/notes/:uid/tags` → 204
// （m22 的 E6 也按 204 断言）。写成 200 会让夹具在成功时报错。
func attachTag(f *fixture, noteUID string, tagID int64) bool {
	r, err := fput(f, "/api/notes/"+noteUID+"/tags",
		fmt.Sprintf(`{"tagIds":[%d]}`, tagID))
	if err != nil || statusOf(r) != 204 {
		check(false, "夹具：给笔记打标签",
			fmt.Sprintf("err=%v status=%d body=%s", err, statusOf(r), trim(string(bodyOf(r)))))
		return false
	}
	return true
}

func archiveNote(f *fixture, uid string) bool {
	r, err := fput(f, "/api/notes/"+uid+"/archive", `{"value":true}`)
	if err != nil || statusOf(r) != 200 {
		check(false, "夹具：归档笔记",
			fmt.Sprintf("err=%v status=%d body=%s", err, statusOf(r), trim(string(bodyOf(r)))))
		return false
	}
	return true
}

func trashNote(f *fixture, uid string) bool {
	r, err := fput(f, "/api/notes/"+uid+"/trash", "")
	// 契约是 **204**（方案书 6.5）
	if err != nil || statusOf(r) != 204 {
		check(false, "夹具：移入回收站（契约 204）",
			fmt.Sprintf("err=%v status=%d body=%s", err, statusOf(r), trim(string(bodyOf(r)))))
		return false
	}
	return true
}

func getNote(f *fixture, uid string) map[string]interface{} {
	r, err := fget(f, "/api/notes/"+uid)
	if err != nil || statusOf(r) != 200 {
		return nil
	}
	var v struct {
		Data map[string]interface{} `json:"data"`
	}
	if err := json.Unmarshal(bodyOf(r), &v); err != nil {
		return nil
	}
	return v.Data
}

func listNotesAll(f *fixture) []string {
	r, err := fget(f, "/api/notes?limit=200")
	if err != nil || statusOf(r) != 200 {
		return nil
	}
	var v struct {
		Data []struct {
			UID string `json:"uid"`
		} `json:"data"`
	}
	if err := json.Unmarshal(bodyOf(r), &v); err != nil {
		return nil
	}
	out := []string{}
	for _, n := range v.Data {
		out = append(out, n.UID)
	}
	return out
}

func dataURIPNG() string {
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngBytes())
}

// ── A. 导出 ───────────────────────────────────────────────────────────

type metaNote struct {
	UID        string   `json:"uid"`
	File       string   `json:"file"`
	Title      string   `json:"title"`
	Folder     string   `json:"folder"`
	Tags       []string `json:"tags"`
	IsArchived bool     `json:"isArchived"`
	CreatedAt  string   `json:"createdAt"`
	UpdatedAt  string   `json:"updatedAt"`
}

type metaJSON struct {
	Version    int        `json:"version"`
	App        string     `json:"app"`
	ExportedAt string     `json:"exportedAt"`
	Notes      []metaNote `json:"notes"`
	Folders    []struct {
		Name   string  `json:"name"`
		Path   string  `json:"path"`
		Parent *string `json:"parent"`
	} `json:"folders"`
	Tags []struct {
		Name  string `json:"name"`
		Color string `json:"color"`
	} `json:"tags"`
	Attachments []struct {
		UID      string `json:"uid"`
		File     string `json:"file"`
		Filename string `json:"filename"`
		MimeType string `json:"mimeType"`
		Size     int64  `json:"size"`
		Sha256   string `json:"sha256"`
		NoteUID  string `json:"noteUid"`
	} `json:"attachments"`
}

func metaOf(b []byte) *metaJSON {
	var m metaJSON
	if err := json.Unmarshal(b, &m); err != nil {
		return nil
	}
	return &m
}

func attUIDOf(b []byte) string {
	var v struct {
		Data struct {
			UID string `json:"uid"`
		} `json:"data"`
	}
	_ = json.Unmarshal(b, &v)
	return v.Data.UID
}

// exported 保存 partA 的夹具产物，供 partB 复用。
type exported struct {
	folderID int64
	noteUID  string
	content  string
	title    string
	attUID   string
	tagName  string
	zipData  []byte
}

var partAOut *exported

func partA(f *fixture) {
	root := createFolder(f, "导出根", nil)
	child := createFolder(f, "子层", root)
	nRoot := newNoteIn(f, "根笔记", "根笔记正文", nil)
	nA := newNoteIn(f, "A笔记", "A 正文", root)
	nB := newNoteIn(f, "B笔记", "B 正文", child)
	nTrash := newNoteIn(f, "回收站笔记", "不该被导出", root)
	nArch := newNoteIn(f, "归档笔记", "归档也要导出", root)
	if root == nil || child == nil || nRoot == nil || nA == nil || nB == nil ||
		nTrash == nil || nArch == nil {
		return
	}
	tag := createTag(f, "导出标签")
	if tag == nil {
		return
	}
	if !attachTag(f, nA.UID, *tag) {
		return
	}
	if !trashNote(f, nTrash.UID) {
		return
	}
	if !archiveNote(f, nArch.UID) {
		return
	}

	// 上传附件并把链接写进正文
	up, err := uploadBytes(f, nA.UID, "封面.png", pngBytes())
	if err != nil || statusOf(up) != 201 {
		check(false, "A0 夹具：上传附件 → 201", fmt.Sprintf("err=%v status=%d", err, statusOf(up)))
		return
	}
	attUID := attUIDOf(bodyOf(up))
	if attUID == "" {
		check(false, "A0 夹具：拿到附件 uid", trim(string(bodyOf(up))))
		return
	}
	want := "A 正文 紫水晶标记\n\n![封面](/api/attachments/" + attUID + "/content)"
	updated := updateNote(f, nA, want)
	if updated == nil {
		return
	}
	nA = updated

	out := &exported{folderID: *root, noteUID: nA.UID, content: want,
		title: "A笔记", attUID: attUID, tagName: "导出标签"}
	partAOut = out

	// A1 全量导出
	r, err := fget(f, "/api/export?scope=all")
	if err != nil || statusOf(r) != 200 {
		check(false, "A1 GET /api/export?scope=all → 200", fmt.Sprintf("err=%v status=%d", err, statusOf(r)))
		return
	}
	check(strings.HasPrefix(r.Header.Get("Content-Type"), "application/zip"),
		"A1 响应 Content-Type 为 application/zip", r.Header.Get("Content-Type"))
	zr := openZip(bodyOf(r))
	if zr == nil {
		check(false, "A1 响应体是合法 ZIP", "解析失败")
		return
	}
	out.zipData = bodyOf(r)

	// A2 包内结构（5.11.1 目录树）
	check(zipHas(zr, "metadata.json") && zipHas(zr, "README.txt"),
		"A2 包内含 metadata.json 与 README.txt", "")
	hasNotes, hasAtts := false, false
	for _, e := range zr.File {
		if strings.HasPrefix(e.Name, "notes/") && strings.HasSuffix(e.Name, ".md") {
			hasNotes = true
		}
		if strings.HasPrefix(e.Name, "attachments/") {
			hasAtts = true
		}
	}
	check(hasNotes && hasAtts, "A2 包内含 notes/*.md 与 attachments/", "")

	// A3 metadata.json 字段（5.11.1 schema）
	mb, ok := zipRead(zr, "metadata.json")
	if !ok {
		check(false, "A3 读取 metadata.json", "失败")
		return
	}
	m := metaOf(mb)
	if m == nil {
		check(false, "A3 metadata.json 可解析", trim(string(mb)))
		return
	}
	check(m.Version == 1 && m.App == "notes" && m.ExportedAt != "",
		"A3 version=1 / app=notes / exportedAt 非空",
		fmt.Sprintf("version=%d app=%s exportedAt=%s", m.Version, m.App, m.ExportedAt))
	uids := map[string]*metaNote{}
	for i := range m.Notes {
		uids[m.Notes[i].UID] = &m.Notes[i]
	}
	_, okA := uids[nA.UID]
	check(okA, "A3 metadata.notes 含目标笔记且 file 指向 notes/<uid>.md",
		fmt.Sprintf("uid=%s", nA.UID))
	if okA {
		mn := uids[nA.UID]
		check(mn.File == "notes/"+nA.UID+".md" && mn.Title == "A笔记" &&
			mn.Folder == "导出根" && mn.CreatedAt != "" && mn.UpdatedAt != "",
			"A3 笔记项含 file/title/folder/createdAt/updatedAt",
			fmt.Sprintf("file=%s title=%s folder=%s", mn.File, mn.Title, mn.Folder))
		hasTag := false
		for _, t := range mn.Tags {
			if t == "导出标签" {
				hasTag = true
			}
		}
		check(hasTag, "A3 笔记项含标签名", fmt.Sprintf("tags=%v", mn.Tags))
	}
	check(len(m.Attachments) >= 1, "A3 metadata.attachments 非空",
		fmt.Sprintf("n=%d", len(m.Attachments)))

	// A4 archive 模式：正文严格等于 content
	cb, ok := zipRead(zr, "notes/"+nA.UID+".md")
	check(ok && string(cb) == want,
		"A4 notes/<uid>.md 内容严格等于 notes.content（archive 模式不改写）",
		fmt.Sprintf("ok=%v len=%d want=%d", ok, len(cb), len(want)))

	// A5 排除回收站
	_, hasTrash := uids[nTrash.UID]
	check(!hasTrash && !zipHas(zr, "notes/"+nTrash.UID+".md"),
		"A5 回收站笔记不在导出包内（deleted_at IS NULL）", "")

	// A6 包含归档且保留标记
	mnArch, okArch := uids[nArch.UID]
	check(okArch && mnArch.IsArchived,
		"A6 归档笔记被导出且 isArchived=true（默认包含归档）",
		fmt.Sprintf("found=%v", okArch))

	// A7 scope=folder 递归含子孙
	r2, err := fget(f, fmt.Sprintf("/api/export?scope=folder&id=%d", *root))
	if err != nil || statusOf(r2) != 200 {
		check(false, "A7 按文件夹导出 → 200", fmt.Sprintf("err=%v status=%d", err, statusOf(r2)))
	} else {
		zr2 := openZip(bodyOf(r2))
		m2 := metaOf(mustRead(zr2, "metadata.json"))
		if m2 == nil {
			check(false, "A7 解析 metadata.json", "失败")
		} else {
			got := map[string]bool{}
			for _, n := range m2.Notes {
				got[n.UID] = true
			}
			check(got[nA.UID] && got[nB.UID] && !got[nRoot.UID],
				"A7 folder 递归含子孙、不含文件夹外的笔记",
				fmt.Sprintf("A=%v B=%v root=%v", got[nA.UID], got[nB.UID], got[nRoot.UID]))
		}
	}

	// A8 scope=tag
	r3, err := fget(f, fmt.Sprintf("/api/export?scope=tag&id=%d", *tag))
	if err != nil || statusOf(r3) != 200 {
		check(false, "A8 按标签导出 → 200", fmt.Sprintf("err=%v status=%d", err, statusOf(r3)))
	} else {
		m3 := metaOf(mustRead(openZip(bodyOf(r3)), "metadata.json"))
		if m3 == nil {
			check(false, "A8 解析 metadata.json", "失败")
		} else {
			only := len(m3.Notes) == 1 && m3.Notes[0].UID == nA.UID
			check(only, "A8 tag 导出只含打了该标签的笔记",
				fmt.Sprintf("n=%d", len(m3.Notes)))
		}
	}

	// A9 portable 模式：附件链接重写为 ../attachments/<uid>.<ext>
	r4, err := fget(f, fmt.Sprintf("/api/export?scope=folder&id=%d&mode=portable", *root))
	if err != nil || statusOf(r4) != 200 {
		check(false, "A9 portable 导出 → 200", fmt.Sprintf("err=%v status=%d", err, statusOf(r4)))
	} else {
		pb := mustRead(openZip(bodyOf(r4)), "notes/"+nA.UID+".md")
		check(strings.Contains(string(pb), "../attachments/"+attUID+"."),
			"A9 portable 把附件链接重写为 ../attachments/<uid>.<ext>（必须上跳一级）",
			trim(string(pb)))
		check(!strings.Contains(string(pb), "/api/attachments/"),
			"A9 portable 包内不再残留 /api/attachments/ 链接", trim(string(pb)))
	}

	// A10 附件文件确实在包内
	foundAtt := false
	for _, e := range zr.File {
		if strings.HasPrefix(e.Name, "attachments/"+attUID+".") {
			foundAtt = true
		}
	}
	check(foundAtt, "A10 附件已打包进 attachments/", "")

	// A11–A15 参数与鉴权
	r5, _ := fget(f, "/api/export?scope=folder&id=999999")
	check(statusOf(r5) == 404 && codeOf(bodyOf(r5)) == "NOT_FOUND",
		"A11 不存在的文件夹 → 404 NOT_FOUND",
		fmt.Sprintf("status=%d code=%s", statusOf(r5), codeOf(bodyOf(r5))))
	r6, _ := fget(f, "/api/export?scope=bad")
	check(statusOf(r6) == 400 && codeOf(bodyOf(r6)) == "INVALID_ARGUMENT",
		"A12 非法 scope → 400 INVALID_ARGUMENT",
		fmt.Sprintf("status=%d code=%s", statusOf(r6), codeOf(bodyOf(r6))))
	r7, _ := fget(f, "/api/export?scope=all&mode=bad")
	check(statusOf(r7) == 400 && codeOf(bodyOf(r7)) == "INVALID_ARGUMENT",
		"A13 非法 mode → 400 INVALID_ARGUMENT",
		fmt.Sprintf("status=%d code=%s", statusOf(r7), codeOf(bodyOf(r7))))
	r8, _ := fget(f, "/api/export?scope=folder")
	check(statusOf(r8) == 400, "A15 scope=folder 缺 id → 400",
		fmt.Sprintf("status=%d", statusOf(r8)))

	r9, err := get(f.c, f.base+"/api/export?scope=all", "")
	if err != nil || statusOf(r9) != 401 {
		check(false, "A14 未登录导出 → 401", fmt.Sprintf("err=%v status=%d", err, statusOf(r9)))
	} else {
		check(true, "A14 未登录导出 → 401", "")
	}
}

func mustRead(zr *zip.Reader, name string) []byte {
	b, ok := zipRead(zr, name)
	if !ok {
		return nil
	}
	return b
}

// ── B. 导出包回导：uid 不变、正文逐字节一致（验收 B②）─────────────────

func partB(f *fixture) {
	if partAOut == nil || len(partAOut.zipData) == 0 {
		check(false, "B0 夹具：partA 产物可用", "缺失")
		return
	}
	out := partAOut

	// 为了让"沿用包内 uid"这条规则真正被验证，必须先把原笔记**彻底删除**：
	// 否则 uid 已被本地占用 → 按 5.11.2 会生成新 uid，测的就不是这条规则。
	rDel, err := fdel(f, "/api/notes/"+out.noteUID+"/permanent")
	if err != nil || statusOf(rDel) != 204 {
		check(false, "B0 夹具：彻底删除原笔记（契约 204）",
			fmt.Sprintf("err=%v status=%d body=%s", err, statusOf(rDel), trim(string(bodyOf(rDel)))))
		return
	}
	// 附件被标记孤儿；立即清理掉，让附件 uid 也处于"未被占用"状态。
	if rp, err := fdel(f, "/api/attachments/orphans"); err != nil || statusOf(rp) != 200 {
		check(false, "B0 夹具：清空待清理队列", fmt.Sprintf("err=%v status=%d", err, statusOf(rp)))
		return
	}

	j, ok := importZip(f, out.zipData, "")
	if !ok {
		return
	}
	check(j.Status == "done",
		"B1 导入任务终态为 done", fmt.Sprintf("status=%s err=%s", j.Status, j.Error))
	if j.Notes == nil {
		check(false, "B2 报告含 notes 统计", "notes 为 null")
	} else {
		check(j.Notes.Total >= 1 && j.Notes.Created >= 1,
			"B2 报告 notes.total/created 与导入篇数一致",
			fmt.Sprintf("total=%d created=%d skipped=%d", j.Notes.Total, j.Notes.Created, j.Notes.Skipped))
	}

	// B3 uid 不变
	got := getNote(f, out.noteUID)
	check(got != nil, "B3 沿用包内 uid（该 uid 重新可查）", "查询失败")
	if got == nil {
		return
	}
	// B4 正文逐字节一致
	content, _ := got["content"].(string)
	check(content == out.content,
		"B4 正文逐字节一致（导出→导入往返等价）",
		fmt.Sprintf("got=%d want=%d", len(content), len(out.content)))
	// B5 标题与标签恢复
	title, _ := got["title"].(string)
	check(title == out.title, "B5 标题由 metadata.json 恢复", fmt.Sprintf("title=%s", title))
	tags, _ := got["tags"].([]interface{})
	hasTag := false
	for _, t := range tags {
		if tm, ok := t.(map[string]interface{}); ok {
			if nm, _ := tm["name"].(string); nm == out.tagName {
				hasTag = true
			}
		}
	}
	check(hasTag, "B5 标签由 metadata.json 恢复", fmt.Sprintf("tags=%v", tags))
	// B6 附件链接仍可用（uid 复用 → 正文里的链接不需要改）
	ra, err := fget(f, "/api/attachments/"+out.attUID+"/content")
	check(err == nil && statusOf(ra) == 200,
		"B6 正文里的附件链接在导入后依然可用（附件 uid 沿用）",
		fmt.Sprintf("err=%v status=%d", err, statusOf(ra)))
	// B7 时间戳保留（5.11.2：不得覆盖为导入时间）
	created, _ := got["createdAt"].(string)
	m := metaOf(mustRead(openZip(out.zipData), "metadata.json"))
	wantCreated := ""
	if m != nil {
		for _, n := range m.Notes {
			if n.UID == out.noteUID {
				wantCreated = n.CreatedAt
			}
		}
	}
	check(wantCreated != "" && created == wantCreated,
		"B7 createdAt 原样保留（不覆盖为导入时间）",
		fmt.Sprintf("got=%s want=%s", created, wantCreated))
	// B8 FTS 已重建：搜索能命中导入的正文
	rs, err := fget(f, "/api/search?q="+url.QueryEscape("A 正文"))
	if err != nil || statusOf(rs) != 200 {
		check(false, "B8 导入后全文索引可用（5.11.5 rebuild）",
			fmt.Sprintf("err=%v status=%d", err, statusOf(rs)))
	} else {
		var sv struct {
			Data []struct {
				UID string `json:"uid"`
			} `json:"data"`
		}
		_ = json.Unmarshal(bodyOf(rs), &sv)
		hit := false
		for _, it := range sv.Data {
			if it.UID == out.noteUID {
				hit = true
			}
		}
		check(hit, "B8 导入后搜索能命中该篇（FTS 已重建）",
			fmt.Sprintf("n=%d", len(sv.Data)))
	}

	// B9 portable 包回导：`../attachments/<uid>.<ext>` 必须能被解析（5.11.1 ↔ 5.11.3.3）
	//
	// 5.11.1 明文写了"导入侧无需改动：5.11.3.3 的附件路径解析已覆盖 `../` 形态"。
	// 若 5.11.3.3 按字面实现成"含 `..` 一律拒绝"，本系统自己导出的 portable 包
	// 就回不了导 —— 图片全部退化成"包内未找到"。这条断言直接钉住这个往返。
	pz := buildZip(map[string][]byte{
		"notes/port.md":     []byte("portable 回导\n\n![图](../attachments/p.png)\n"),
		"attachments/p.png": pngBytes(),
	})
	j9, ok9 := importZip(f, pz, "")
	if !ok9 {
		return
	}
	if j9.Assets == nil {
		check(false, "B9 portable 包回导：报告含 assets 统计", "assets 为 null")
	} else {
		check(j9.Assets.FromPackage >= 1 && j9.Assets.KeptOriginal == 0,
			"B9 ../attachments/x.png 被按相对路径导入（不得因含 .. 被拒）",
			fmt.Sprintf("fromPackage=%d keptOriginal=%d failed=%v",
				j9.Assets.FromPackage, j9.Assets.KeptOriginal, j9.Assets.Failed))
	}
	// 正文里的相对链接必须已被改写成可用的本系统链接
	portUID := ""
	for _, uid := range listNotesAll(f) {
		if n := getNote(f, uid); n != nil {
			if c, _ := n["content"].(string); strings.Contains(c, "portable 回导") {
				portUID = uid
			}
		}
	}
	if portUID == "" {
		check(false, "B9 portable 包回导：找到导入的笔记", "未找到")
	} else {
		c, _ := getNote(f, portUID)["content"].(string)
		check(!strings.Contains(c, "../attachments/") &&
			strings.Contains(c, "/api/attachments/"),
			"B9 正文中的 ../ 相对链接被改写为 /api/attachments/<uid>/content",
			trim(c))
	}

	// B10 真正的目录穿越仍必须被拒绝（不能为了放行 ../ 而放开逃逸）
	ez := buildZip(map[string][]byte{
		"notes/evil.md": []byte("穿越\n\n![x](../../../../etc/hosts)\n"),
	})
	j10, ok10 := importZip(f, ez, "")
	if !ok10 {
		return
	}
	if j10.Assets == nil {
		check(false, "B10 目录穿越：报告含 assets 统计", "assets 为 null")
	} else {
		check(j10.Assets.FromPackage == 0 && j10.Assets.KeptOriginal >= 1,
			"B10 越出包内目录的 ../../ 相对路径仍被拒绝（防穿越）",
			fmt.Sprintf("fromPackage=%d keptOriginal=%d",
				j10.Assets.FromPackage, j10.Assets.KeptOriginal))
	}
}

// ── C. 散装 .md 与第三方语法转换（5.11.6）─────────────────────────────

func partC(f *fixture) {
	// C1 Frontmatter → title / tags / aliases；[[wiki]] 原样保留为原生链接
	//
	// 【第四十一轮 · 判据反转】行内 `#tag` **默认不再提取**（`inlineTags` 缺省 off）。
	// 旧断言（"从正文移除并进 tags 表"）已被设计删除，必须同批反转 —— 留着就是
	// 拿断言钉死一个不存在的行为。反转后的口径：
	//   · 正文里的 `#行内标签` **原样保留**（用户实测：中文技术文档里的 `#1：`、
	//     `#17/`、`#3）` 被当标签抽走并删字，一次导入建了 34 个垃圾标签）；
	//   · 标签只认**元数据**（frontmatter `tags:` / metadata.json）；
	//   · 开关打开（`inlineTags=on`）时旧行为才恢复，见 C3c。
	files := map[string]string{
		"甲.md": "---\ntitle: 甲标题\naliases: [甲别名]\ntags: [来自前置]\nicon: 📘\n---\n\n甲正文\n\n见 [[乙标题]] 与 #行内标签 结束\n",
		"乙.md": "# 乙标题\n\n乙正文\n",
	}
	// 【第四十二轮】必须显式 `cleanup=on`：缺省已改为 **off**（不转换）。
	// 这一组测的是"转换**开**的时候对不对"，所以要把开关打开再测；
	// 缺省口径另由 C14 钉住。
	j, ok := importLoose(f, files, "cleanup=on")
	if !ok {
		return
	}
	check(j.Status == "done", "C1 散装 .md 导入 → done",
		fmt.Sprintf("status=%s err=%s", j.Status, j.Error))

	var jia, yi string
	for _, uid := range listNotesAll(f) {
		n := getNote(f, uid)
		if n == nil {
			continue
		}
		if t, _ := n["title"].(string); t == "甲标题" {
			jia = uid
		}
		if t, _ := n["title"].(string); t == "乙标题" || t == "乙" {
			yi = uid
		}
	}
	check(jia != "", "C1 Frontmatter 的 title → notes.title", "未找到")
	check(yi != "", "C2 标题提取：文件名 → 正文首行 # 标题 → 未命名", "未找到 乙")

	if jia != "" {
		n := getNote(f, jia)
		content, _ := n["content"].(string)
		// Frontmatter 必须被剥离
		check(!strings.Contains(content, "---\ntitle:") && !strings.Contains(content, "aliases:"),
			"C1 Frontmatter 整段被剥离（不留在正文）", trim(content))
		// 【第四十一轮反转】行内 #tag **留在正文里**（不提取 ⇒ 不删字）
		check(strings.Contains(content, "#行内标签"),
			"C3 行内 #tag 原样保留在正文（默认不提取，不删字）", trim(content))
		tags, _ := n["tags"].([]interface{})
		names := map[string]bool{}
		for _, t := range tags {
			if tm, ok := t.(map[string]interface{}); ok {
				if nm, _ := tm["name"].(string); nm != "" {
					names[nm] = true
				}
			}
		}
		check(names["来自前置"] && !names["行内标签"],
			"C3 只认元数据：Frontmatter tags 进表、行内 #tag 不进表",
			fmt.Sprintf("tags=%v", names))
		// C3b 标签名必须是**合法 UTF-8**。
		//
		// 曾经的 bug：行内标签扫描按字节遍历 + rune(b) 判断，等于把 UTF-8 字节
		// 按 Latin-1 解释 —— 汉字"内"的 0x85、"标"的 0xA0 被当成空白，
		// 标签被拦腰截断成 "行\xe5\x86"。默认关闭行内提取后，这条断言仍钉住
		// "落库的标签名不得损坏"这个本质特征（此处来源是 frontmatter）。
		allValid := true
		for nm := range names {
			if !utf8.ValidString(nm) || strings.ContainsRune(nm, '\uFFFD') {
				allValid = false
			}
		}
		check(allValid && len(names) == 1,
			"C3b 落库标签名均为合法 UTF-8（不得被字节级扫描截断）",
			fmt.Sprintf("tags=%v", names))

		// wiki 链接（第六十九轮起 [[标题]] 是主语，cleanup=on 也不转换）
		if yi != "" {
			check(strings.Contains(content, "[[乙标题]]"),
				"C2 [[wiki]] 命中标题 → 原样保留为原生链接（不再转 /note/<uid>）", trim(content))
			check(!strings.Contains(content, "/note/"+yi),
				"C2 原生 wiki 链接不写成 /note/<uid>", trim(content))
		}
	}

	// C4 ![[img.png]] → 相对路径附件导入（5.11.3.3）
	zdata := buildZip(map[string][]byte{
		"notes/丙.md":    []byte("丙正文\n\n![[pic.png]]\n"),
		"notes/pic.png": pngBytes(),
	})
	j4, ok := importZip(f, zdata, "cleanup=on")
	if !ok {
		return
	}
	check(j4.Status == "done", "C4 含嵌入图片的 ZIP 导入 → done",
		fmt.Sprintf("status=%s err=%s", j4.Status, j4.Error))
	if j4.Assets != nil {
		check(j4.Assets.FromPackage >= 1,
			"C4 ![[pic.png]] 按包内相对路径导入为附件（fromPackage≥1）",
			fmt.Sprintf("fromPackage=%d failed=%v", j4.Assets.FromPackage, j4.Assets.Failed))
	} else {
		check(false, "C4 报告含 assets 统计", "assets 为 null")
	}

	// C5 data: URI 解码（5.11.3.2）
	zdata2 := buildZip(map[string][]byte{
		"notes/丁.md": []byte("丁正文\n\n![x](" + dataURIPNG() + ")\n"),
	})
	j5, ok := importZip(f, zdata2, "")
	if !ok {
		return
	}
	if j5.Assets == nil {
		check(false, "C5 data: URI 解码为附件", "assets 为 null")
	} else {
		check(j5.Assets.FromDataUri >= 1,
			"C5 data: URI 解码落盘为附件（fromDataUri≥1）",
			fmt.Sprintf("fromDataUri=%d failed=%v", j5.Assets.FromDataUri, j5.Assets.Failed))
	}

	// C6 cleanup=off 是降级模式：`[[标题]]` 原生保留（不转换、也不警告）、
	// `![[嵌入]]` 原样保留但必须显式警告（第六十九轮起 wiki 链接已是主语）。
	files6 := map[string]string{
		"戊.md": "戊正文 [[未命中]] 与 ![[img.png]] 保留\n",
	}
	j6, ok := importLoose(f, files6, "cleanup=off")
	if !ok {
		return
	}
	warned := false
	for _, w := range j6.Warnings {
		if strings.Contains(w, "![[") {
			warned = true
		}
	}
	check(warned, "C6 cleanup=off 时报告对 ![[嵌入]] 显式警告（5.11.6 强制性要求）",
		fmt.Sprintf("warnings=%v", j6.Warnings))
	var wu string
	for _, uid := range listNotesAll(f) {
		n := getNote(f, uid)
		if n == nil {
			continue
		}
		if t, _ := n["title"].(string); t == "戊" {
			wu = uid
		}
	}
	if wu != "" {
		c6, _ := getNote(f, wu)["content"].(string)
		check(strings.Contains(c6, "[[未命中]]"),
			"C6 cleanup=off 时 [[wiki]] 原样保留（原生链接）", trim(c6))
		check(strings.Contains(c6, "![[img.png]]"),
			"C6 cleanup=off 时 ![[嵌入]] 原样保留（降级模式）", trim(c6))
	}

	// C7 锚点链接不得被行内 #tag 提取破坏（5.11.6 的提取范围）
	//
	// `[章节](#章节)` 里的 `#章节` 是**锚点**不是标签。若把半角 `(` 算作
	// "标签可以紧跟的字符"，提取器会把它抽成标签并从正文里删掉，链接退化成
	// `[章节]()` —— 正文被静默破坏，而导入报告一片绿。
	files7 := map[string]string{
		"锚.md": "锚点测试\n\n见 [目录](#目录) 与 [外节](#外节)\n\n普通标签 #真标签 结束\n",
	}
	// 【第四十二轮】这一组的目的是"识别**范围**正确"，所以必须把开关打开
	// （缺省 off 时根本不扫正文，锚点当然安全 —— 那是结构性安全，测不出范围）。
	// 打开后要求：正文**一个字都不少**、锚点不进 tags、真标签进 tags。
	j7, ok := importLoose(f, files7, "inlineTags=on")
	if !ok {
		return
	}
	check(j7.Status == "done", "C7 锚点链接导入 → done",
		fmt.Sprintf("status=%s err=%s", j7.Status, j7.Error))
	anchorUID := ""
	for _, uid := range listNotesAll(f) {
		if n := getNote(f, uid); n != nil {
			if c, _ := n["content"].(string); strings.Contains(c, "锚点测试") {
				anchorUID = uid
			}
		}
	}
	if anchorUID == "" {
		check(false, "C7 找到锚点测试笔记", "未找到")
	} else {
		n7 := getNote(f, anchorUID)
		c7, _ := n7["content"].(string)
		check(strings.Contains(c7, "[目录](#目录)") && strings.Contains(c7, "[外节](#外节)"),
			"C7 [文本](#锚点) 的锚点不被当标签删除（链接完好）", trim(c7))
		// 【第四十二轮】即使开了识别，正文也**不改动** —— 识别是附加动作，
		// 不是拿正文做筹码。这条断言钉住"勾了也不会少字"。
		check(strings.Contains(c7, "#真标签"),
			"C7 inlineTags=on 时正文里的 #真标签 仍原样保留（只建标签、不改正文）", trim(c7))
		tags7, _ := n7["tags"].([]interface{})
		badTag := false
		for _, t := range tags7 {
			if tm, ok := t.(map[string]interface{}); ok {
				if nm, _ := tm["name"].(string); nm == "目录" || nm == "外节" {
					badTag = true
				}
			}
		}
		goodTag := false
		for _, t := range tags7 {
			if tm, ok := t.(map[string]interface{}); ok {
				if nm, _ := tm["name"].(string); nm == "真标签" {
					goodTag = true
				}
			}
		}
		check(!badTag && goodTag,
			"C7 inlineTags=on：真标签进表、锚点不进表（识别范围正确）",
			fmt.Sprintf("tags=%v", tags7))
	}

	// C8 ![[笔记名#^块id]] 降级为笔记级原生链接（5.11.6 表格第 4 行）
	files8 := map[string]string{
		"块甲.md": "块甲正文\n",
		"块乙.md": "块乙正文\n\n引用 ![[块甲#^abc123]] 结束\n",
	}
	j8, ok := importLoose(f, files8, "cleanup=on")
	if !ok {
		return
	}
	check(j8.Status == "done", "C8 块引用导入 → done",
		fmt.Sprintf("status=%s err=%s", j8.Status, j8.Error))
	var jiaUID, yiUID string
	for _, uid := range listNotesAll(f) {
		if n := getNote(f, uid); n != nil {
			if c, _ := n["content"].(string); strings.Contains(c, "块甲正文") {
				jiaUID = uid
			}
			if c, _ := n["content"].(string); strings.Contains(c, "块乙正文") {
				yiUID = uid
			}
		}
	}
	if jiaUID == "" || yiUID == "" {
		check(false, "C8 找到块甲 / 块乙 两篇", fmt.Sprintf("甲=%q 乙=%q", jiaUID, yiUID))
	} else {
		c8, _ := getNote(f, yiUID)["content"].(string)
		check(strings.Contains(c8, "[[块甲]]"),
			"C8 ![[块甲#^abc123]] 降级为指向块甲的 wiki 链接",
			trim(c8))
		check(!strings.Contains(c8, "^abc123"),
			"C8 块 id 不残留在正文里", trim(c8))
	}

	// C9 散装 .md **同时上传的图片**必须被导入并改写正文链接（第四十轮）
	//
	// 此前非 .md 的上传物被**静默忽略**：用户把 `note.md` 与图片一起选中上传，
	// 正文里的 `![x](pics/a.png)` 全部退化成"包内未找到"，而用户不知道自己少做
	// 了什么。现在的口径与 ZIP 包内资源完全一致（同一套落盘 / 去重 / 改写），
	// 且**按基名回落**（浏览器给的文件名不带目录，正文里的引用常带目录前缀）。
	files9 := []uploadPart{
		{field: "file", filename: "散装图.md",
			data: []byte("散装图片测试\n\n![图](pics/a.png)\n\n![缺](missing.png)\n")},
		{field: "file", filename: "pics/a.png", data: pngStub},
	}
	j9, ok9 := importLooseRaw(f, files9, "")
	if !ok9 {
		return
	}
	check(j9.Status == "done", "C9 散装 .md 带图片导入 → done",
		fmt.Sprintf("status=%s err=%s", j9.Status, j9.Error))
	var looseUID string
	var seen []string
	for _, uid := range listNotesAll(f) {
		if n := getNote(f, uid); n != nil {
			t, _ := n["title"].(string)
			seen = append(seen, t)
			if c, _ := n["content"].(string); strings.Contains(c, "散装图片测试") {
				looseUID = uid
			}
		}
	}
	if looseUID == "" {
		check(false, "C9 找到散装图笔记",
			fmt.Sprintf("扫了 %d 篇（%v）notes=%+v warnings=%v",
				len(seen), seen, j9.Notes, j9.Warnings))
	} else {
		c9, _ := getNote(f, looseUID)["content"].(string)
		check(strings.Contains(c9, "/api/attachments/") && !strings.Contains(c9, "pics/a.png"),
			"C9 同时上传的图片被导入为附件、正文链接改写为本系统地址", trim(c9))
		check(strings.Contains(c9, "missing.png"),
			"C9 没上传的引用原样保留（不静默删除、不伪造成功）", trim(c9))
	}
	if j9.Assets == nil {
		check(false, "C9 导入报告含资源统计", "assets 为空")
	} else {
		check(j9.Assets.FromPackage >= 1,
			"C9 导入报告把附带图片计入 fromPackage",
			fmt.Sprintf("fromPackage=%d failed=%d", j9.Assets.FromPackage, len(j9.Assets.Failed)))
		missingReported := false
		for _, fl := range j9.Assets.Failed {
			if strings.Contains(fl.URL, "missing.png") {
				missingReported = true
			}
		}
		check(missingReported, "C9 未找到的资源进失败清单（报告里说得清）",
			fmt.Sprintf("failed=%v", j9.Assets.Failed))
	}

	// ── C10【第四十一/四十二轮】行内标签开关：缺省不识别，on 时只建标签 ──
	//
	// 用户实测："导入笔记还创建一堆标签" —— 正文里的 `#1：原实现…`、`#17/`、
	// `#3）` 被当标签抽走，一次导入建了 34 个垃圾标签**且正文缺字**。故默认 off，
	// 但**能力不能凭空消失**（方案书 5.11.6 表达过"行内标签可提取"），故留开关。
	//
	// 【第四十二轮】开关打开后的行为也改了：旧实现会把命中的 token **从正文删掉**，
	// 现在只建标签、正文一字不改。口径是"正文一个字都不能少"——识别是附加动作。
	files10 := map[string]string{
		"开.md": "开关测试\n\n正文里有 #中文标签 与 #二号标签 两个\n",
	}
	j10, ok10 := importLoose(f, files10, "inlineTags=on")
	if !ok10 {
		return
	}
	check(j10.Status == "done", "C10 inlineTags=on 导入 → done",
		fmt.Sprintf("status=%s err=%s", j10.Status, j10.Error))
	onUID := ""
	for _, uid := range listNotesAll(f) {
		if n := getNote(f, uid); n != nil {
			if c, _ := n["content"].(string); strings.Contains(c, "开关测试") {
				onUID = uid
			}
		}
	}
	if onUID == "" {
		check(false, "C10 找到开关测试笔记", fmt.Sprintf("notes=%+v warnings=%v", j10.Notes, j10.Warnings))
	} else {
		n10 := getNote(f, onUID)
		c10, _ := n10["content"].(string)
		check(strings.Contains(c10, "#中文标签"),
			"C10 inlineTags=on → 正文一字不改（只建标签，不再拿正文当筹码）", trim(c10))
		names10 := map[string]bool{}
		tags10, _ := n10["tags"].([]interface{})
		for _, t := range tags10 {
			if tm, ok := t.(map[string]interface{}); ok {
				if nm, _ := tm["name"].(string); nm != "" {
					names10[nm] = true
				}
			}
		}
		valid10 := true
		for nm := range names10 {
			if !utf8.ValidString(nm) || strings.ContainsRune(nm, '\uFFFD') {
				valid10 = false
			}
		}
		check(names10["中文标签"] && names10["二号标签"] && valid10,
			"C10 inlineTags=on → 提取出的标签名合法且完整", fmt.Sprintf("tags=%v", names10))
	}

	// C10b 开关取值必须严格（空 / off → false，on → true，其它 400）：
	// 宽松解析会让 `inlineTags=maybe` 静默变成 true —— 那等于默认值又回到了 on。
	badR, errB := postFiles(f, "/api/import", "inlineTags=maybe", nil,
		[]uploadPart{{field: "file", filename: "y.md", data: []byte("y")}})
	if errB != nil {
		check(false, "C10b inlineTags 非法值 → 400", fmt.Sprintf("err=%v", errB))
	} else {
		check(statusOf(badR) == 400, "C10b inlineTags 非法值 → 400",
			fmt.Sprintf("status=%d body=%s", statusOf(badR), trim(string(bodyOf(badR)))))
	}

	// ── C11【第四十一轮】导入落点 folderId ────────────────────────────────
	//
	// 行业口径（Apple Notes：先在侧栏选文件夹再 File → Import；Joplin：导入到
	// **当前选中笔记本**）：落点是**用户显式选的**，不是"永远进收件箱"。
	// 用户实测"点开始导入，并没有提示导入到哪里"就是这么来的。
	folderID := createFolder(f, "落点测试夹", nil)
	if folderID != nil {
		files11 := map[string]string{"落点.md": "落点测试\n\n正文\n"}
		j11, ok11 := importLoose(f, files11, fmt.Sprintf("folderId=%d", *folderID))
		if !ok11 {
			return
		}
		check(j11.Status == "done", "C11 带 folderId 导入 → done",
			fmt.Sprintf("status=%s err=%s", j11.Status, j11.Error))
		gotID := int64(-1)
		for _, uid := range listNotesAll(f) {
			n := getNote(f, uid)
			if n == nil {
				continue
			}
			if c, _ := n["content"].(string); strings.Contains(c, "落点测试") {
				if fid, ok := n["folderId"].(float64); ok {
					gotID = int64(fid)
				}
			}
		}
		check(gotID == *folderID, "C11 散装 .md 落到显式选定的文件夹",
			fmt.Sprintf("want=%d got=%d", *folderID, gotID))

		// 不存在的文件夹必须 404：静默落到收件箱会让用户以为"导入到某文件夹"生效了。
		r11, err11 := postFiles(f, "/api/import", "folderId=99999999", nil,
			[]uploadPart{{field: "file", filename: "z.md", data: []byte("z")}})
		if err11 != nil {
			check(false, "C11 不存在的 folderId → 404", fmt.Sprintf("err=%v", err11))
		} else {
			check(statusOf(r11) == 404, "C11 不存在的 folderId → 404",
				fmt.Sprintf("status=%d body=%s", statusOf(r11), trim(string(bodyOf(r11)))))
		}
	}

	// ── C12【第四十一轮】标题提取的三个真实坑 ─────────────────────────────
	//
	// ① BOM：带 UTF-8 BOM 的文件首字符是 U+FEFF，`(?m)^#\s+` 的行首锚点匹配不上
	//    "BOM + # 标题" ⇒ 标题退化成文件名（用户报的"标题是乱取的"之一）。
	// ② 只认**开头**的一级标题：全文找第一个 H1 会被正文中部的小标题抢走。
	files12 := map[string]string{
		"bom.md": "\ufeff# BOM 标题\n\n正文\n",
		"中部.md":  "第一行不是标题\n\n" + strings.Repeat("填充行\n", 40) + "\n# 中部小标题\n",
	}
	j12, ok12 := importLoose(f, files12, "")
	if !ok12 {
		return
	}
	check(j12.Status == "done", "C12 BOM / 长前置导入 → done",
		fmt.Sprintf("status=%s err=%s", j12.Status, j12.Error))
	titles12 := map[string]bool{}
	for _, uid := range listNotesAll(f) {
		if n := getNote(f, uid); n != nil {
			if t, _ := n["title"].(string); t != "" {
				titles12[t] = true
			}
		}
	}
	check(titles12["BOM 标题"], "C12 BOM 不阻断开头的 H1 取标题（否则退化成文件名）",
		fmt.Sprintf("titles=%v", titles12))
	check(titles12["中部"], "C12 正文中部（30 行外）的 H1 不抢标题（回落文件名）",
		fmt.Sprintf("titles=%v", titles12))
	check(!titles12["中部小标题"], "C12 中部小标题没有被当成标题",
		fmt.Sprintf("titles=%v", titles12))

	// ── C13【第四十二轮】不是 YAML 就不当 frontmatter（正文一个字都不能少）──
	//
	// 原来的正则只要求"开头 ---、中间任意、再见 ---"，于是：
	//
	//	---
	//	这是引言，不是 frontmatter
	//	---
	//	# 真标题
	//
	// 会被整段剥掉 ——「这是引言」既不在正文里、也没进 metadata.custom（那行
	// 不匹配 key: value，在解析循环里被丢弃）。报告全绿、内容消失，属于最不
	// 可接受的失败形态。行业口径一致：Obsidian / Typora / Jekyll 在 YAML
	// 解析失败时都把整段当普通正文。
	files13 := map[string]string{
		"分隔线.md": "---\n这是引言，不是 frontmatter\n---\n\n# 真标题\n\n正文\n",
	}
	j13, ok13 := importLoose(f, files13, "")
	if !ok13 {
		return
	}
	var c13 string
	for _, uid := range listNotesAll(f) {
		if n := getNote(f, uid); n != nil {
			if c, _ := n["content"].(string); strings.Contains(c, "这是引言") {
				c13 = c
			}
		}
	}
	check(c13 != "", "C13 非 YAML 的 --- 区块不被当 frontmatter 剥掉（正文没被吞）",
		fmt.Sprintf("notes=%+v warnings=%v", j13.Notes, j13.Warnings))
	check(strings.Contains(c13, "# 真标题") && strings.Contains(c13, "正文"),
		"C13 那一段原文完整保留（含分隔线后的标题行与正文）", trim(c13))

	// ── C14【第四十二轮】缺省 = 最简：三项附加处理一个都不做 ────────────────
	//
	// 口径（用户原话）："最简单的导入就是把笔记正文原封不动地搬进来。然后其它
	// 附加的额外操作，都应该提供选项。"
	//
	// 既要看报告回显的 options（服务端认知），也要看**正文实际长什么样**
	// （只看 options 会假绿：字段填对、行为没跟上照样绿）。
	files14 := map[string]string{
		"缺省.md": "缺省测试\n\n遗留 [[未建笔记]] 与 #可能的标签\n\n![外](http://127.0.0.1/a.png)\n",
	}
	j14, ok14 := importLoose(f, files14, "")
	if !ok14 {
		return
	}
	if j14.Options == nil {
		check(false, "C14 报告回显本次生效的选项", "options 为 null")
	} else {
		check(j14.Options.AssetPolicy == "local" && !j14.Options.Cleanup && !j14.Options.InlineTags,
			"C14 缺省选项 = 只收本地资源 / 不转语法 / 不认正文标签",
			fmt.Sprintf("options=%+v", *j14.Options))
	}
	var c14 string
	for _, uid := range listNotesAll(f) {
		if n := getNote(f, uid); n != nil {
			if c, _ := n["content"].(string); strings.Contains(c, "缺省测试") {
				c14 = c
			}
		}
	}
	check(strings.Contains(c14, "[[未建笔记]]"),
		"C14 缺省不转语法：[[wiki]] 原样留在正文（原生链接，不丢语法）", trim(c14))
	check(strings.Contains(c14, "#可能的标签"),
		"C14 缺省不认标签：正文 #标签 原样保留", trim(c14))
	check(strings.Contains(c14, "http://127.0.0.1/a.png"),
		"C14 缺省不改写外链地址", trim(c14))
	if j14.Assets != nil {
		check(j14.Assets.Downloaded == 0,
			"C14 缺省不联网：外链一张都没下载",
			fmt.Sprintf("downloaded=%d keptOriginal=%d", j14.Assets.Downloaded, j14.Assets.KeptOriginal))
	} else {
		check(false, "C14 报告含 assets 统计", "assets 为 null")
	}
}

// ── D. 资源导入策略与 SSRF 防护（5.11.3 / 5.11.3.1）──────────────────

func partD(f *fixture) {
	// D1 默认 import：外链 127.0.0.1 必须被 SSRF 拦下（保留原链接 + 记入报告）
	files := map[string]string{
		"ssrf.md": "SSRF 测试\n\n![回环](http://127.0.0.1/x.png)\n" +
			"![元数据](http://169.254.169.254/latest/meta-data/iam/x.png)\n" +
			"![私有](http://192.168.1.1/x.png)\n" +
			"![文件协议](file:///etc/passwd)\n" +
			"![绝对路径](/Users/me/a.png)\n" +
			"![ftp](ftp://example.com/y.png)\n",
	}
	// 【第四十二轮】必须显式 `assetPolicy=import`：缺省已改为 **local**
	// （不联网）。缺省下外链根本不进入下载流程，`downloaded==0` 会变成
	// "没尝试"而不是"被拦下" —— 那样的断言是**假绿**，测不出 SSRF 是否生效。
	j, ok := importLoose(f, files, "assetPolicy=import")
	if !ok {
		return
	}
	if j.Assets == nil {
		check(false, "D1 报告含 assets 统计", "assets 为 null")
		return
	}
	check(j.Assets.Downloaded == 0,
		"D1 回环 / 私有 / 元数据地址一律未被下载（SSRF 防护）",
		fmt.Sprintf("downloaded=%d", j.Assets.Downloaded))
	check(j.Assets.KeptOriginal >= 4,
		"D1 不可达/被拒的资源保留原链接（keptOriginal≥4）",
		fmt.Sprintf("keptOriginal=%d", j.Assets.KeptOriginal))
	reasons := map[string]string{}
	for _, fl := range j.Assets.Failed {
		reasons[fl.URL] = fl.Reason
	}
	_, r1 := reasons["http://127.0.0.1/x.png"]
	_, r2 := reasons["http://169.254.169.254/latest/meta-data/iam/x.png"]
	_, r3 := reasons["http://192.168.1.1/x.png"]
	check(r1 && r2 && r3,
		"D1 三个被拦地址都进了失败清单（含原因）",
		fmt.Sprintf("failed=%v", j.Assets.Failed))
	// ftp:// 属于"其他 scheme，不处理"，不应计入任何统计
	for _, fl := range j.Assets.Failed {
		if strings.HasPrefix(fl.URL, "ftp://") {
			check(false, "D1 ftp:// 等其他 scheme 不处理（不计入失败清单）", fl.URL)
		}
	}

	// D2 assetPolicy=local：外链保持不动，data: 仍导入
	files2 := map[string]string{
		"local.md": "本地策略\n\n![外](http://127.0.0.1/x.png)\n\n![内](" + dataURIPNG() + ")\n",
	}
	j2, ok := importLoose(f, files2, "assetPolicy=local")
	if !ok {
		return
	}
	if j2.Assets == nil {
		check(false, "D2 报告含 assets 统计", "assets 为 null")
	} else {
		check(j2.Assets.Downloaded == 0 && j2.Assets.FromDataUri >= 1,
			"D2 local：只导入 data:，外链保持不动",
			fmt.Sprintf("downloaded=%d fromDataUri=%d", j2.Assets.Downloaded, j2.Assets.FromDataUri))
	}

	// D3 assetPolicy=keep：一律不导入
	files3 := map[string]string{
		"keep.md": "保留策略\n\n![内](" + dataURIPNG() + ")\n",
	}
	j3, ok := importLoose(f, files3, "assetPolicy=keep")
	if !ok {
		return
	}
	if j3.Assets == nil {
		check(false, "D3 报告含 assets 统计", "assets 为 null")
	} else {
		check(j3.Assets.FromDataUri == 0 && j3.Assets.Downloaded == 0 &&
			j3.Assets.FromPackage == 0,
			"D3 keep：一律不导入，正文原样",
			fmt.Sprintf("data=%d dl=%d pkg=%d", j3.Assets.FromDataUri,
				j3.Assets.Downloaded, j3.Assets.FromPackage))
	}

	// D4 非法 assetPolicy / cleanup → 400
	rd, _ := postFiles(f, "/api/import", "assetPolicy=bogus", nil,
		[]uploadPart{{field: "file", filename: "x.md", data: []byte("x")}})
	check(statusOf(rd) == 400 && codeOf(bodyOf(rd)) == "INVALID_ARGUMENT",
		"D4 非法 assetPolicy → 400 INVALID_ARGUMENT",
		fmt.Sprintf("status=%d code=%s", statusOf(rd), codeOf(bodyOf(rd))))
	rd2, _ := postFiles(f, "/api/import", "cleanup=bogus", nil,
		[]uploadPart{{field: "file", filename: "x.md", data: []byte("x")}})
	check(statusOf(rd2) == 400 && codeOf(bodyOf(rd2)) == "INVALID_ARGUMENT",
		"D4 非法 cleanup → 400 INVALID_ARGUMENT",
		fmt.Sprintf("status=%d code=%s", statusOf(rd2), codeOf(bodyOf(rd2))))

	// D5 空上传 → 400
	rd3, _ := postFiles(f, "/api/import", "", nil, nil)
	check(statusOf(rd3) == 400,
		"D5 没有上传任何文件 → 400", fmt.Sprintf("status=%d", statusOf(rd3)))

	// ── D6【第四十二轮】keep 必须连**包内 attachments** 都不落盘 ──────────
	//
	// 原来第一趟处理包内 attachments 的循环不受 assetPolicy 约束：用户选
	// 「什么都不动」，附件照样落盘、正文照样被改写成 /api/attachments/…
	// 选项名与行为相反 —— "选了不算数"比"看不懂选项"更严重。
	meta6 := `{"app":"notes","version":"1","exportedAt":"2024-01-01T00:00:00Z",` +
		`"notes":[{"uid":"keepn1","title":"keepatt 正文","folder":"","tags":[]}],` +
		`"attachments":[{"uid":"keepa1","file":"attachments/keepa1.png","filename":"p.png",` +
		`"mimeType":"image/png","size":68,"noteUid":"keepn1"}]}`
	zdata6 := buildZip(map[string][]byte{
		"metadata.json":          []byte(meta6),
		"notes/keepn1.md":        []byte("keepatt 正文\n\n![p](attachments/keepa1.png)\n"),
		"attachments/keepa1.png": pngBytes(),
	})
	j6, ok6 := importZip(f, zdata6, "assetPolicy=keep")
	if !ok6 {
		return
	}
	if j6.Assets == nil {
		check(false, "D6 报告含 assets 统计", "assets 为 null")
	} else {
		check(j6.Assets.FromPackage == 0 && j6.Assets.Downloaded == 0,
			"D6 keep：包内附件也不落盘（选的档位必须算数）",
			fmt.Sprintf("pkg=%d dl=%d data=%d", j6.Assets.FromPackage,
				j6.Assets.Downloaded, j6.Assets.FromDataUri))
	}
	var c6 string
	for _, uid := range listNotesAll(f) {
		if n := getNote(f, uid); n != nil {
			if c, _ := n["content"].(string); strings.Contains(c, "keepatt 正文") {
				c6 = c
			}
		}
	}
	check(strings.Contains(c6, "attachments/keepa1.png"),
		"D6 keep：正文链接保持原样（不改写成 /api/attachments/）", trim(c6))

	// ── D7【第四十二轮】.markdown / .mdown 同样按笔记导入 ─────────────────
	//
	// 原来只认 `.md`：`.markdown` / `.mdown` 被归入"非笔记文件"——散装时被
	// 登记成资源、正文根本没进库，用户看到的是"导入成功但笔记没多"。
	files7d := map[string]string{
		"扩展名.markdown": "# 扩展名标题\n\n正文\n",
		"老写法.mdown":    "老写法\n\n正文\n",
	}
	j7d, ok7d := importLoose(f, files7d, "")
	if !ok7d {
		return
	}
	if j7d.Notes == nil {
		check(false, "D7 报告含 notes 统计", "notes 为 null")
	} else {
		check(j7d.Notes.Total == 2 && j7d.Notes.Created == 2,
			"D7 .markdown / .mdown 都按笔记导入（不再当成资源）",
			fmt.Sprintf("total=%d created=%d status=%s err=%s",
				j7d.Notes.Total, j7d.Notes.Created, j7d.Status, j7d.Error))
	}
	var hasExt bool
	for _, uid := range listNotesAll(f) {
		if n := getNote(f, uid); n != nil {
			if t, _ := n["title"].(string); t == "扩展名标题" {
				hasExt = true
			}
		}
	}
	check(hasExt, "D7 .markdown 的正文 H1 仍能取到标题", fmt.Sprintf("notes=%+v", j7d.Notes))
}

// ── E. 任务状态机与取消（5.11.3.5 / 6.5）─────────────────────────────

func partE(f *fixture) {
	// E1 不存在的 jobId → 404 JOB_NOT_FOUND（5.11.3.5：进程重启后的行为）
	r1, err := fget(f, "/api/import/no-such-job")
	check(err == nil && statusOf(r1) == 404 && codeOf(bodyOf(r1)) == "JOB_NOT_FOUND",
		"E1 不存在的 jobId → 404 JOB_NOT_FOUND",
		fmt.Sprintf("err=%v status=%d code=%s", err, statusOf(r1), codeOf(bodyOf(r1))))

	// E2 已终态再取消 → 409 JOB_NOT_CANCELLABLE
	z := buildZip(map[string][]byte{"notes/单篇.md": []byte("单篇正文")})
	rStart, err := postFiles(f, "/api/import", "", nil,
		[]uploadPart{{field: "file", filename: "one.zip", data: z}})
	if err != nil || statusOf(rStart) != 202 {
		check(false, "E2 夹具：启动一个导入 → 202", fmt.Sprintf("err=%v status=%d", err, statusOf(rStart)))
		return
	}
	var got struct {
		Data struct {
			JobID string `json:"jobId"`
		} `json:"data"`
	}
	_ = json.Unmarshal(bodyOf(rStart), &got)
	if got.Data.JobID == "" {
		check(false, "E2 夹具：拿到 jobId", trim(string(bodyOf(rStart))))
		return
	}
	first := pollImport(f, got.Data.JobID)
	if first == nil {
		check(false, "E2 夹具：轮询到终态", "无响应")
		return
	}
	check(first.Status == "done", "E2 单篇导入 → done",
		fmt.Sprintf("status=%s err=%s", first.Status, first.Error))
	rc, err := fdel(f, "/api/import/"+got.Data.JobID)
	check(err == nil && statusOf(rc) == 409 && codeOf(bodyOf(rc)) == "JOB_NOT_CANCELLABLE",
		"E2 已终态调用 DELETE → 409 JOB_NOT_CANCELLABLE（6.5）",
		fmt.Sprintf("err=%v status=%d code=%s", err, statusOf(rc), codeOf(bodyOf(rc))))

	// E3 取消一个仍在跑的大导入 → 204；随后轮询到终态
	big := map[string][]byte{}
	for i := 0; i < 1200; i++ {
		big[fmt.Sprintf("notes/n%04d.md", i)] = []byte(fmt.Sprintf("第 %d 篇正文\n", i))
	}
	rBig, err := postFiles(f, "/api/import", "", nil,
		[]uploadPart{{field: "file", filename: "big.zip", data: buildZip(big)}})
	if err != nil || statusOf(rBig) != 202 {
		check(false, "E3 夹具：启动大导入 → 202", fmt.Sprintf("err=%v status=%d", err, statusOf(rBig)))
		return
	}
	var gotBig struct {
		Data struct {
			JobID string `json:"jobId"`
		} `json:"data"`
	}
	_ = json.Unmarshal(bodyOf(rBig), &gotBig)
	if gotBig.Data.JobID == "" {
		check(false, "E3 夹具：拿到 jobId", trim(string(bodyOf(rBig))))
		return
	}
	// 拿到 202 后立刻取消：大包解析 + 1200 次建笔记需要数秒，
	// 这个窗口足够让取消请求落在非终态上。
	rc2, err := fdel(f, "/api/import/"+gotBig.Data.JobID)
	accepted := err == nil && statusOf(rc2) == 204
	check(accepted || (err == nil && statusOf(rc2) == 409),
		"E3 取消非终态任务 → 204（若已抢先完成则 409，两者都合法）",
		fmt.Sprintf("err=%v status=%d body=%s", err, statusOf(rc2), trim(string(bodyOf(rc2)))))
	big2 := pollImport(f, gotBig.Data.JobID)
	if big2 == nil {
		check(false, "E4 轮询到终态", "无响应")
		return
	}
	check(importTerminal(big2.Status),
		"E4 取消后最终进入终态", fmt.Sprintf("status=%s", big2.Status))
	if big2.Status == "cancelled" {
		check(big2.Error == "",
			"E4 cancelled 与 failed 的区别：error 字段为空（5.11.3.5）",
			fmt.Sprintf("error=%s", big2.Error))
		check(big2.Notes != nil,
			"E4 取消不回滚：报告仍列出实际写入数量", "notes 为 null")
	} else {
		// 抢先完成也是合法结果：此时必须 created == total
		check(big2.Notes != nil && big2.Notes.Created == big2.Notes.Total,
			"E4 若抢先完成，则 created == total",
			fmt.Sprintf("notes=%+v", big2.Notes))
	}

	// E5 未登录 → 401
	r5, err := get(f.c, f.base+"/api/import/"+got.Data.JobID, "")
	check(err == nil && statusOf(r5) == 401,
		"E5 未登录查询任务 → 401", fmt.Sprintf("err=%v status=%d", err, statusOf(r5)))
	r6, err := do(f.c, http.MethodPost, f.base+"/api/import", "", "")
	check(err == nil && statusOf(r6) == 401,
		"E5 未登录导入 → 401", fmt.Sprintf("err=%v status=%d", err, statusOf(r6)))
}

// ── F. 索引重建与规模上限（5.11.5 / 3.3）─────────────────────────────

func partF(f *fixture) {
	// F1 导入后 FTS 开关已恢复（用"新建笔记能被搜到"来验证开关不是停在 0）
	uid := "F1TOKEN"
	z := buildZip(map[string][]byte{
		"notes/" + uid + ".md": []byte("# 索引标记\n\n蓝宝石索引标记 正文\n"),
	})
	j, ok := importZip(f, z, "")
	if !ok {
		return
	}
	check(j.Status == "done", "F1 导入 → done", fmt.Sprintf("status=%s err=%s", j.Status, j.Error))
	r, err := fget(f, "/api/search?q="+url.QueryEscape("蓝宝石"))
	if err != nil || statusOf(r) != 200 {
		check(false, "F1 导入后搜索可用（fts_enabled 已恢复为 1）",
			fmt.Sprintf("err=%v status=%d", err, statusOf(r)))
	} else {
		var sv struct {
			Data []struct {
				UID string `json:"uid"`
			} `json:"data"`
		}
		_ = json.Unmarshal(bodyOf(r), &sv)
		check(len(sv.Data) >= 1, "F1 导入内容可被搜索命中（rebuild 已执行）",
			fmt.Sprintf("n=%d", len(sv.Data)))
	}
	// F2 导入后**新建**的笔记也能被搜到 —— 证明触发器重新生效（开关确实恢复了）
	nn := newNoteIn(f, "F2新建", "绿松石新建标记 正文", nil)
	if nn != nil {
		r2, err := fget(f, "/api/search?q="+url.QueryEscape("绿松石"))
		if err != nil || statusOf(r2) != 200 {
			check(false, "F2 导入后新建笔记也能被搜到（触发器恢复）",
				fmt.Sprintf("err=%v status=%d", err, statusOf(r2)))
		} else {
			var sv2 struct {
				Data []struct {
					UID string `json:"uid"`
				} `json:"data"`
			}
			_ = json.Unmarshal(bodyOf(r2), &sv2)
			hit := false
			for _, it := range sv2.Data {
				if it.UID == nn.UID {
					hit = true
				}
			}
			check(hit, "F2 导入后新建笔记可被搜到（fts_enabled 已恢复，非停留在 0）",
				fmt.Sprintf("n=%d", len(sv2.Data)))
		}
	}

	// F3 单次导入文件数上限（3.3 硬上限 2000）
	over := map[string][]byte{}
	for i := 0; i < 2001; i++ {
		over[fmt.Sprintf("notes/o%04d.md", i)] = []byte("x")
	}
	j3, ok := importZip(f, buildZip(over), "")
	if !ok {
		return
	}
	check(j3.Status == "failed" && strings.Contains(j3.Error, "2000"),
		"F3 超过 2000 个文件 → failed 且说明分批（3.3 硬上限）",
		fmt.Sprintf("status=%s err=%s", j3.Status, j3.Error))
}

// ── G. 第四十三轮：来源软件 / 正文改写边界 / 导出粒度 ─────────────────

// exportMeta 拉一次导出包并解出 metadata.json（顺带返回 HTTP 状态）。
//
// 返回 status：200 正常；400/404 直接回传；-1 压缩包损坏；-2 缺 metadata.json。
func exportMeta(f *fixture, query string) (*metaJSON, int) {
	r, err := fget(f, "/api/export?"+query)
	if err != nil {
		return nil, 0
	}
	st := statusOf(r)
	if st != 200 {
		return nil, st
	}
	zr := openZip(bodyOf(r))
	if zr == nil {
		return nil, -1
	}
	b, ok := zipRead(zr, "metadata.json")
	if !ok {
		return nil, -2
	}
	return metaOf(b), st
}

func metaHasUID(m *metaJSON, uid string) bool {
	for _, n := range m.Notes {
		if n.UID == uid {
			return true
		}
	}
	return false
}

// noteIDOf 用列表接口把 uid 换成数值 id（导出参数要 id）。
func noteIDOf(f *fixture, uid string) int64 {
	r, err := fget(f, "/api/notes?limit=200")
	if err != nil || statusOf(r) != 200 {
		return 0
	}
	var v struct {
		Data []struct {
			ID  int64  `json:"id"`
			UID string `json:"uid"`
		} `json:"data"`
	}
	_ = json.Unmarshal(bodyOf(r), &v)
	for _, n := range v.Data {
		if n.UID == uid {
			return n.ID
		}
	}
	return 0
}

func partG(f *fixture) {
	// ── G0 空失败清单必须序列化成 `[]`，不能是 `null` ──────────────────
	//
	// 这是用户实测"导入完成后第三栏变白"的根因：`GetImportJob` 若用
	// `append([]T(nil), 空集合…)` 复制，结果仍是 nil → JSON `null` →
	// 前端 `assets.failed.length` 抛 TypeError → Vue 整页渲染中断。
	// 前端已加兜底，但**服务端的契约也不能留这个洞**（任何客户端都会踩）。
	j0, ok0 := importLoose(f, map[string]string{"g0.md": "# G0\n\n纯文本，无资源\n"}, "")
	if !ok0 {
		return
	}
	if r0, err := fget(f, "/api/import/"+j0.ID); err == nil {
		raw := string(bodyOf(r0))
		check(strings.Contains(raw, `"failed":[]`) && !strings.Contains(raw, `"failed":null`),
			"G0 无失败资源时 assets.failed 是 [] 而不是 null（null 会让前端整页崩）",
			raw)
	}

	// ── G1 参数白名单：来源与 frontmatter 都只认列出的值 ────────────────
	//
	// 前端每加一个来源就对应一段真实归一化逻辑；后端放行任意字符串会让
	// "选了但它不认识"变成静默的普通导入 —— 用户以为专门适配生效了。
	r1, _ := postFiles(f, "/api/import", "source=foobar", nil,
		[]uploadPart{{field: "files", filename: "a.md", data: []byte("# 甲\n")}})
	check(statusOf(r1) == 400, "G1 未知 source → 400",
		fmt.Sprintf("status=%d", statusOf(r1)))
	r2, _ := postFiles(f, "/api/import", "frontmatter=maybe", nil,
		[]uploadPart{{field: "files", filename: "a.md", data: []byte("# 甲\n")}})
	check(statusOf(r2) == 400, "G1 未知 frontmatter → 400",
		fmt.Sprintf("status=%d", statusOf(r2)))

	// ── G2 普通超链接不是资源 ──────────────────────────────────────────
	//
	// 用户口径："除了处理资源文件会改正文，其余一律不改"。`[参考](https://…)`
	// 是正文里的超链接，把它下载成附件并改写 URL 属于改错东西 —— 链接会从
	// "能点的网页"变成一个 PDF/文件。只有 `![]()` 嵌入与指向包内资源文件的
	// 链接（.pdf/.mp3/…）才算资源。
	linkBody := "链接测试\n\n请看 [参考文档](https://example.com/page) 与 ![真图](https://example.com/a.png)\n"
	j2, ok := importLoose(f, map[string]string{"链接.md": linkBody}, "assetPolicy=import")
	if !ok {
		return
	}
	var linkUID string
	for _, uid := range listNotesAll(f) {
		if n := getNote(f, uid); n != nil {
			if c, _ := n["content"].(string); strings.Contains(c, "链接测试") {
				linkUID = uid
			}
		}
	}
	if linkUID == "" {
		check(false, "G2 找到链接测试笔记", fmt.Sprintf("notes=%+v", j2.Notes))
	} else {
		c, _ := getNote(f, linkUID)["content"].(string)
		check(strings.Contains(c, "https://example.com/page"),
			"G2 普通超链接原样保留（不被下载成附件、URL 不被改写）", trim(c))
		// 嵌入的那张是**外链图片**，`assetPolicy=import` 下会真的去抓；抓不到
		// 就保留原地址并进失败清单。这里只钉"它确实被当成资源处理了" ——
		// 是否抓到取决于网络，不是这条判据要管的事（SSRF/超时在 D 组）。
		hitEmbed := false
		if j2.Assets != nil {
			for _, fl := range j2.Assets.Failed {
				if fl.URL == "https://example.com/a.png" {
					hitEmbed = true
				}
			}
		}
		check(hitEmbed || !strings.Contains(c, "https://example.com/a.png"),
			"G2 嵌入图片（![]）仍按策略处理（外链失败则保留原地址并进失败清单）",
			fmt.Sprintf("content=%s failed=%+v", trim(c), j2.Assets))
	}
	if j2.Assets == nil {
		check(false, "G2 报告含 assets 统计", "assets 为 null")
	} else {
		// 只有 1 个嵌入资源参与处理；普通链接不该进 total。
		check(j2.Assets.Total == 1,
			"G2 资源计数只算嵌入/资源文件，普通超链接不参与",
			fmt.Sprintf("total=%d failed=%v", j2.Assets.Total, j2.Assets.Failed))
	}

	// ── G3 Joplin 的 :/<id>.png → 包内 resources/<id>.png ──────────────
	//
	// 这是"选来源"唯一真正必须做的事：Joplin 的 Markdown 导出把附件放在
	// resources/ 并把正文写成 `:/<32位id>.png`，不归一化就**每个附件都找不到**。
	joplinZip := buildZip(map[string][]byte{
		"joplin.md":         []byte("Joplin 测试\n\n![图](:/abc.png)\n"),
		"resources/abc.png": pngStub,
	})
	j3, ok := importZip(f, joplinZip, "source=joplin")
	if !ok {
		return
	}
	if j3.Assets == nil || j3.Assets.FromPackage != 1 {
		check(false, "G3 Joplin 的 :/id 链接映射到 resources/ 并落盘",
			fmt.Sprintf("assets=%+v", j3.Assets))
	} else {
		check(true, "G3 Joplin 的 :/id 链接映射到 resources/ 并落盘",
			fmt.Sprintf("fromPackage=%d", j3.Assets.FromPackage))
	}

	// ── G6 Notion 的 %20 编码路径 → 解码后命中包内文件（第七十轮）──────
	//
	// Notion 导出把图片放在「Untitled Page/」这类带空格的目录下，正文引用写成
	// `Untitled%20Page/img.png`（URL 编码）。不解码就**每一个附件都找不到**。
	notionZip := buildZip(map[string][]byte{
		"notion.md":             []byte("Notion 测试\n\n![图](Untitled%20Page/img.png)\n"),
		"Untitled Page/img.png": pngStub,
	})
	j6, ok := importZip(f, notionZip, "source=notion")
	if !ok {
		return
	}
	if j6.Assets == nil || j6.Assets.FromPackage != 1 {
		check(false, "G6 Notion 的 %20 路径解码后命中包内文件并落盘",
			fmt.Sprintf("assets=%+v", j6.Assets))
	} else {
		check(true, "G6 Notion 的 %20 路径解码后命中包内文件并落盘",
			fmt.Sprintf("fromPackage=%d", j6.Assets.FromPackage))
	}

	// ── G7 Obsidian 的 ![[img.png]] 全库按基名解析（第七十轮）──────────
	//
	// Obsidian 的附件通常集中在 attachments/ 子目录，正文写 `![[img.png]]`
	// （不带路径，全库按文件名解析）。原实现只按"笔记目录 + 相对路径"精确
	// 匹配 ⇒ 图片全部落空、正文链接一个都改写不了。断言三件事：
	//   ① 图片被收录（三级回落的唯一基名命中）；
	//   ② 正文 `![[img.png]]` 已被转成 `![]()` 并改写为本系统附件地址；
	//   ③ 同名多义时**不猜**（回落后仍找不到 ⇒ 失败清单，不张冠李戴）。
	obsZip := buildZip(map[string][]byte{
		"obs.md":              []byte("Obsidian 测试\n\n![[img.png]]\n"),
		"attachments/img.png": pngStub,
		"obs2.md":             []byte("Obsidian 歧义\n\n![[dup.png]]\n"),
		"otherA/dup.png":      pngStub,
		"otherB/dup.png":      pngStub,
	})
	// 前端 Obsidian 预设 = { cleanup: true, assetPolicy: 'local' }，
	// 这里按真实用户流传 `cleanup=on`（off 时 `![[img.png]]` 不转、不本地化，
	// 是 C6 钉住的降级模式，不在本判据范围）。
	j7, ok := importZip(f, obsZip, "source=obsidian&cleanup=on")
	if !ok {
		return
	}
	if j7.Assets == nil {
		check(false, "G7 报告含 assets 统计", "assets 为 null")
	} else {
		check(j7.Assets.FromPackage >= 1,
			"G7 Obsidian 的 ![[img.png]] 按基名命中 attachments/ 下的文件",
			fmt.Sprintf("fromPackage=%d failed=%v", j7.Assets.FromPackage, j7.Assets.Failed))
		ambig := false
		for _, fl := range j7.Assets.Failed {
			if strings.Contains(fl.URL, "dup.png") && strings.Contains(fl.Reason, "无法确定") {
				ambig = true
			}
		}
		check(ambig, "G7 同名多义不猜：失败清单写明「无法确定」",
			fmt.Sprintf("failed=%v", j7.Assets.Failed))
	}
	var obsUID string
	for _, uid := range listNotesAll(f) {
		if n := getNote(f, uid); n != nil {
			if c, _ := n["content"].(string); strings.Contains(c, "Obsidian 测试") {
				obsUID = uid
			}
		}
	}
	if obsUID == "" {
		check(false, "G7 找到 Obsidian 测试笔记", fmt.Sprintf("notes=%+v", j7.Notes))
	} else {
		c7, _ := getNote(f, obsUID)["content"].(string)
		check(strings.Contains(c7, "/api/attachments/") && !strings.Contains(c7, "img.png]]"),
			"G7 正文 ![[img.png]] 被转换并改写为本系统附件地址", trim(c7))
	}

	// ── G4 frontmatter：剥离但原文留档；keep 时正文不动 ────────────────
	//
	// 键名用 ASCII：`looksLikeYAML` 只认 `[A-Za-z0-9_\-.]` 开头的键（中文键
	// `作者: 某人` 不被识别 → 整段按正文保留）。这是**刻意的保守方向**：
	// 正文里的"注意: 这里"不该被当成 YAML 吃掉。
	fm := "---\ntitle: FM 标题\ntags: [甲元数据标签]\nauthor: 某人\n---\n\n正文内容\n"
	j4, ok := importLoose(f, map[string]string{"fm.md": fm}, "")
	if !ok {
		return
	}
	var fmUID string
	for _, uid := range listNotesAll(f) {
		if n := getNote(f, uid); n != nil {
			if t, _ := n["title"].(string); t == "FM 标题" {
				fmUID = uid
			}
		}
	}
	if fmUID == "" {
		check(false, "G4 frontmatter 的 title 进 notes.title", fmt.Sprintf("notes=%+v", j4.Notes))
	} else {
		n := getNote(f, fmUID)
		c, _ := n["content"].(string)
		check(!strings.Contains(c, "---\ntitle:"),
			"G4 默认（strip）：YAML 段从正文移走", trim(c))
		raw := ""
		if md, ok := n["metadata"].(map[string]interface{}); ok {
			raw, _ = md["frontmatterRaw"].(string)
		}
		check(strings.Contains(raw, "author: 某人") && strings.Contains(raw, "title: FM 标题"),
			"G4 默认（strip）：整段 YAML 原文进 metadata.frontmatterRaw（一个字都不丢）",
			fmt.Sprintf("raw=%q meta=%v", raw, n["metadata"]))
	}

	// keep：正文一个字不动，但那几行会作为普通文本显示在正文里。
	j5, ok := importLoose(f, map[string]string{"fmkeep.md": fm}, "frontmatter=keep")
	if !ok {
		return
	}
	var keepUID string
	for _, uid := range listNotesAll(f) {
		if n := getNote(f, uid); n != nil {
			if c, _ := n["content"].(string); strings.Contains(c, "正文内容") &&
				strings.Contains(c, "author: 某人") {
				keepUID = uid
			}
		}
	}
	if keepUID == "" {
		check(false, "G4 frontmatter=keep 时正文保留 YAML 段",
			fmt.Sprintf("notes=%+v", j5.Notes))
	} else {
		check(true, "G4 frontmatter=keep 时正文保留 YAML 段（原样搬运）", keepUID)
	}

	// ── G5 导出粒度：范围必须与列表页能看到的视图同构 ──────────────────
	noFolder := newNoteIn(f, "G5 无归属", "x", nil)
	fa := createFolder(f, "G5 甲", nil)
	var sub *int64
	if fa != nil {
		sub = createFolder(f, "G5 子", fa)
	}
	inA := newNoteIn(f, "G5 甲中", "x", fa)
	var inSub *noteDTO
	if sub != nil {
		inSub = newNoteIn(f, "G5 子中", "x", sub)
	}
	arch := newNoteIn(f, "G5 归档", "x", nil)
	if arch != nil {
		archiveNote(f, arch.UID)
	}
	fav := newNoteIn(f, "G5 收藏", "x", nil)
	if fav != nil {
		_, _ = fput(f, "/api/notes/"+fav.UID+"/favorite", `{"value":true}`)
	}
	if noFolder == nil || inA == nil {
		return
	}

	// inbox：含"未归入"那篇（这是收件箱里最多的一类），不含归档与别处的笔记
	if m, st := exportMeta(f, "scope=inbox"); st != 200 || m == nil {
		check(false, "G5 scope=inbox 导出成功", fmt.Sprintf("status=%d", st))
	} else {
		check(metaHasUID(m, noFolder.UID) && !metaHasUID(m, inA.UID) &&
			(arch == nil || !metaHasUID(m, arch.UID)),
			"G5 inbox 范围 = 未归档 + 未归入（与列表口径一致）",
			fmt.Sprintf("n=%d hasNoFolder=%v hasInA=%v",
				len(m.Notes), metaHasUID(m, noFolder.UID), metaHasUID(m, inA.UID)))
	}
	// ids：只含点名的两篇
	idA, idB := noteIDOf(f, noFolder.UID), noteIDOf(f, inA.UID)
	if idA > 0 && idB > 0 {
		q := fmt.Sprintf("scope=ids&ids=%d,%d", idA, idB)
		if m, st := exportMeta(f, q); st != 200 || m == nil {
			check(false, "G5 scope=ids 导出成功", fmt.Sprintf("status=%d", st))
		} else {
			check(len(m.Notes) == 2 && metaHasUID(m, noFolder.UID) && metaHasUID(m, inA.UID),
				"G5 ids 范围只导出点名的那两篇", fmt.Sprintf("n=%d", len(m.Notes)))
		}
	}
	// folders：两个文件夹（含子文件夹）合并，且不重复
	if fa != nil && sub != nil {
		q := fmt.Sprintf("scope=folders&folderIds=%d,%d", *fa, *sub)
		if m, st := exportMeta(f, q); st != 200 || m == nil {
			check(false, "G5 scope=folders 导出成功", fmt.Sprintf("status=%d", st))
		} else {
			dup := false
			seen := map[string]bool{}
			for _, n := range m.Notes {
				if seen[n.UID] {
					dup = true
				}
				seen[n.UID] = true
			}
			check(!dup && inSub != nil && metaHasUID(m, inSub.UID) && metaHasUID(m, inA.UID),
				"G5 多文件夹导出：各自递归子文件夹、父与子同选不重复",
				fmt.Sprintf("n=%d dup=%v", len(m.Notes), dup))
		}
	}
	// archived / favorite / daily 三档至少能出包
	if arch != nil {
		if m, st := exportMeta(f, "scope=archived"); st != 200 || m == nil {
			check(false, "G5 scope=archived 导出成功", fmt.Sprintf("status=%d", st))
		} else {
			check(metaHasUID(m, arch.UID),
				"G5 archived 范围包含已归档笔记", fmt.Sprintf("n=%d", len(m.Notes)))
		}
	}
	if fav != nil {
		if m, st := exportMeta(f, "scope=favorite"); st != 200 || m == nil {
			check(false, "G5 scope=favorite 导出成功", fmt.Sprintf("status=%d", st))
		} else {
			check(metaHasUID(m, fav.UID),
				"G5 favorite 范围包含收藏笔记", fmt.Sprintf("n=%d", len(m.Notes)))
		}
	}
	// 参数错误必须 400/404，不能给空包
	if _, st := exportMeta(f, "scope=ids"); st != 400 {
		check(false, "G5 scope=ids 缺 ids → 400", fmt.Sprintf("status=%d", st))
	} else {
		check(true, "G5 scope=ids 缺 ids → 400", "status=400")
	}
	if _, st := exportMeta(f, "scope=folders&folderIds=999999"); st != 404 {
		check(false, "G5 不存在的文件夹 → 404（不给空包）", fmt.Sprintf("status=%d", st))
	} else {
		check(true, "G5 不存在的文件夹 → 404（不给空包）", "status=404")
	}
	if _, st := exportMeta(f, "scope=nope"); st != 400 {
		check(false, "G5 未知 scope → 400", fmt.Sprintf("status=%d", st))
	} else {
		check(true, "G5 未知 scope → 400", "status=400")
	}
}

// partH SPA 回退的 HTTP 语义（第四十四轮）。
//
// 起因是实跑抓到的一条控制台报错："Failed to load resource: 404"。追下去发现
// **整个站点**（`/` 与所有深链）都是以 404 状态码返回 index.html 的：Gin 的
// `NoRoute` 在调用处理器**之前**就把状态码设成了 404，处理器写 body 并不会改回来。
// 浏览器不看状态码决定要不要解析 body，所以界面上一点都看不出来 —— 代价全在
// 外部：反代 / 监控 / 预渲染把它记成 404，控制台里那条假报错又会淹掉真报错。
//
// 这里钉三条**互斥**的语义，缺一条都会让另一条失守：
//
//	· 前端路由路径 → 200（回退是"由前端解释"，不是"资源不存在"）；
//	· 真实静态文件 → 200 + immutable（Vite 产物带内容哈希）；
//	· `/api` 前缀 → 404 + JSON（绝不能回退成 HTML，否则前端拿 HTML 去解析 JSON）。
func partH(f *fixture) {
	type probe struct {
		path   string
		label  string
		detail string
	}
	cases := []probe{
		{"/", "H1 根路径 → 200（不是 404）", "直接访问首页必须是成功响应"},
		{"/note/abc123", "H2 深链 /note/<uid> → 200（SPA 回退）", "刷新深链拿到 404 会被反代 / 监控记成资源不存在"},
		{"/tags", "H3 视图路由 /tags → 200", "九个视图路由都要能直接访问"},
	}
	for _, cs := range cases {
		r, err := do(f.c, http.MethodGet, f.base+cs.path, "", f.tok)
		if err != nil || r == nil {
			check(false, cs.label, "请求失败")
			continue
		}
		check(r.Status == 200, cs.label, fmt.Sprintf("%s；实测 status=%d", cs.detail, r.Status))
	}
	// 入口页必须 no-cache（它是唯一没有内容哈希的入口）。
	if r, err := do(f.c, http.MethodGet, f.base+"/", "", f.tok); err == nil && r != nil {
		check(r.Header.Get("Cache-Control") == "no-cache",
			"H4 入口页 Cache-Control = no-cache", "实测 "+r.Header.Get("Cache-Control"))
	} else {
		check(false, "H4 入口页 Cache-Control = no-cache", "请求失败")
	}
	// `/api` 必须 404 + JSON：回退成 HTML 的话前端 fetch 会在 JSON.parse 处炸，
	// 报错位置离真正的原因（路径写错）很远，是最难排查的一类失效。
	if r, err := do(f.c, http.MethodGet, f.base+"/api/nope", "", f.tok); err == nil && r != nil {
		ct := r.Header.Get("Content-Type")
		ok := r.Status == 404 && strings.Contains(ct, "application/json") &&
			!strings.Contains(string(r.Body), "<div id=\"app\">")
		check(ok, "H5 /api 未知路径 → 404 + JSON（不得回退成 HTML）",
			fmt.Sprintf("status=%d content-type=%s", r.Status, ct))
	} else {
		check(false, "H5 /api 未知路径 → 404 + JSON（不得回退成 HTML）", "请求失败")
	}
	// 未知静态路径（如旧版本的 chunk）→ 200 + index.html：前端会重新加载入口，
	// 而不是让用户对着一个 404 页面。
	if r, err := do(f.c, http.MethodGet, f.base+"/assets/does-not-exist.js", "", f.tok); err == nil && r != nil {
		check(r.Status == 200, "H6 未知静态路径 → 200（回退入口页，不是 404）",
			fmt.Sprintf("status=%d", r.Status))
	} else {
		check(false, "H6 未知静态路径 → 200（回退入口页，不是 404）", "请求失败")
	}

	/*
	 * 【第四十五轮】导出下载的双路由（用户实测"下载不下来"）。
	 *
	 * 迅雷的"高级集成"在系统网络层按「GET + 第一段路径 = export」把
	 * `/api/export` 拦成 204 空响应（`statusText` 就是它自己的名字），然后自己
	 * 去下那个包 —— 用户看到的是"另存为里叫 export.txt / 提示无法从网站上提取
	 * 文件 / 同时弹出迅雷"，而服务端日志里那次请求是 200 + 完整 ZIP。
	 *
	 * 实测还发现第二层：换路径不够。同一条新路径返回 404 JSON 时照常放行，
	 * 返回 200 + ZIP 时被拦 —— 它认的是**响应像不像下载**（zip MIME +
	 * `Content-Disposition: attachment`）。所以浏览器通道不声明自己是下载。
	 *
	 * 两条断言必须成对：浏览器通道**不打**下载头，契约路由**必须打**。
	 * 只断言其中一条，另一条被改坏时没人知道（要么用户下不了，要么脚本拿不到名字）。
	 */
	if r, err := do(f.c, http.MethodGet, f.base+"/api/exports/download?scope=all", "", f.tok); err == nil && r != nil {
		ct := r.Header.Get("Content-Type")
		cd := r.Header.Get("Content-Disposition")
		isZip := len(r.Body) > 2 && r.Body[0] == 'P' && r.Body[1] == 'K'
		check(r.Status == 200 && isZip && strings.Contains(ct, "vnd.gnote.export") && cd == "",
			"H7 浏览器导出通道 → 200 + ZIP，且不带任何下载声明（绕开下载器嗅探）",
			fmt.Sprintf("status=%d content-type=%q disposition=%q bytes=%d", r.Status, ct, cd, len(r.Body)))
	} else {
		check(false, "H7 浏览器导出通道 → 200 + ZIP，且不带任何下载声明", "请求失败")
	}
	if r, err := do(f.c, http.MethodGet, f.base+"/api/export?scope=all", "", f.tok); err == nil && r != nil {
		ct := r.Header.Get("Content-Type")
		cd := r.Header.Get("Content-Disposition")
		isZip := len(r.Body) > 2 && r.Body[0] == 'P' && r.Body[1] == 'K'
		check(r.Status == 200 && isZip &&
			strings.Contains(ct, "application/zip") &&
			strings.Contains(cd, "attachment") && strings.Contains(cd, ".zip"),
			"H8 契约路由 /api/export 仍发标准头（脚本 / 第三方不受影响）",
			fmt.Sprintf("status=%d content-type=%q disposition=%q", r.Status, ct, cd))
	} else {
		check(false, "H8 契约路由 /api/export 仍发标准头", "请求失败")
	}
}
