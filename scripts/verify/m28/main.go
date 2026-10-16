// Command m28 是 M2.8（附件与图床 → 5.10）+ M2.8 附带的 5.14（图片尺寸控制）
// 的**黑盒**验证程序。
//
// 用法：go run ./scripts/verify/m28
//
// **黑盒的含义**：只通过 HTTP 打真实的 gin 引擎（routes.New 装配出来的那个），
// 用 net/http/httptest 起一个真实监听的服务，发真实请求、校验真实响应。
// 不新增任何 _test.go（项目纪律）。
//
// 两处**例外**（均在输出里显式标注，不冒充黑盒）：
//  1. DISK_FULL（507）：真实磁盘余量无法在黑盒里被操纵，故把 services.DiskFreeBytes
//     替换成固定返回值。**HTTP 路径、预检分支与错误码映射仍是真实的**。
//  2. 孤儿清理的定时任务（E 组）：它**没有 HTTP 端点**，只能直接调用
//     services.PruneOrphanAttachments。其 HTTP 可见的部分（补记后进入待清理队列、
//     清理后文件消失）在 D 组用真实请求覆盖。
//
// 覆盖：
// A 组：上传与白名单（5.10.1 / 5.10.3）
// B 组：读取、鉴权与 Range（5.10 / 第 10 章）
// C 组：列表与过滤（6.5）
// D 组：删除 / 孤儿队列 / 恢复 / 清理（5.2.2 / 5.10）
// E 组：孤儿清理任务语义（5.10）
// F 组：复制时的附件链接与 imageSizes 重写（5.2 / 5.14）
// H 组：M3.4 渲染管线里两条"只写了没落地"的**前端**条款（纯源码形态检查，
//
//	由 docs/M2.8_验证步骤.md 第 6 节跟踪，故判据落在本脚本）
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
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing/fstest"
	"time"

	"notes/internal/config"
	"notes/internal/db"
	"notes/internal/routes"
	"notes/internal/services"
	"notes/internal/util"

	_ "time/tzdata"
)

var (
	failed int
	total  int
)

// ampleDisk / noDisk 是磁盘余量查询的替身。
//
// 【为什么不全程用真实实现】5.10.3 的预检要求"可用空间 > 文件大小 + 256 MB"，
// 于是**每一次上传**都要求跑测试的机器有 300 MB 以上空闲 —— 这会把"机器磁盘快满了"
// 变成一次与被测代码无关的测试失败。真实余量在黑盒里也无从操纵（不可能为了跑一条
// 断言去填满一个分区）。故默认替身为"充足"，507 分支在 A17 用"为 0"的替身触发，
// 真实实现在 A18 单独冒烟。HTTP 路径、预检分支与错误码映射始终是真实的。
func ampleDisk(string) (uint64, error) { return 1 << 40, nil }
func noDisk(string) (uint64, error)    { return 0, nil }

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
	fmt.Println("结论：M2.8 通过 —— 附件上传 / 白名单 / 鉴权读取 / 孤儿队列 / 恢复清理 / 复制重写 全部符合方案书")
}

type fixture struct {
	c    *http.Client
	base string
	tok  string
	db   *sql.DB
	dir  string
}

func run() error {
	dir, err := os.MkdirTemp("", "gnote-m28-*")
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
	f, closeFn, err := serveOn(store.DB, cfg, dist)
	if err != nil {
		return err
	}
	defer closeFn()
	f.dir = dir
	services.DiskFreeBytes = ampleDisk

	fmt.Println("=== A. 上传与白名单（5.10.1 / 5.10.3）===")
	partA(f)
	fmt.Println("\n=== B. 读取、鉴权与 Range（5.10 / 第 10 章）===")
	partB(f)
	fmt.Println("\n=== C. 列表与过滤（6.5）===")
	partC(f)
	fmt.Println("\n=== D. 删除 / 孤儿队列 / 恢复 / 清理（5.2.2 / 5.10）===")
	partD(f)
	fmt.Println("\n=== E. 孤儿清理任务语义（5.10）—— 无 HTTP 端点，直接调用 ===")
	partE(f)
	fmt.Println("\n=== F. 复制时的附件链接与 imageSizes 重写（5.2 / 5.14）===")
	partF(f)
	fmt.Println("\n=== G. 待清理队列的分页上限（9.3 第 3 条）—— 夹具直接插库 ===")
	partG(f)

	// H 组不依赖 HTTP 夹具：它是**源码形态**检查（渲染产物无法用 HTTP 断言），
	// 只需要仓库根目录。
	root, err := repoRoot()
	if err != nil {
		return err
	}
	fmt.Println("\n=== H. M3.4 渲染管线的前端条款（5.3.1 / 5.10.1）—— 源码判据 ===")
	partH(root)
	return nil
}

// ── 源码读取辅助（H 组用；语义与 m35 / m33 的同名助手一致）─────────────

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

func readFile(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(b)
}

// stripComments 去掉 // 与 HTML 注释。
//
// 注释里常完整复述修复方案（"下载 PDF""allow-scripts" 等字样都会出现在注释里），
// 未剥离时"存在性"判据会被注释满足 —— 实现改坏照样绿。
//
// **刻意不剥 `/* */`**：m33 曾踩过 —— `.vue` 模板里的 `accept="image/*"` 含 `/*`，
// 非贪婪的 `(?s)/\*.*?\*/` 会从它一路吃到下一个 `*/`，把中间一大段真实模板
// 误判为注释（判据假红）。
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

// partH：【第六轮代码审查补录】M3.4 渲染管线里两条"只写了没落地"的前端条款。
//
// 二者都由 docs/M2.8_验证步骤.md 第 6 节跟踪（该节登记的是"M3.4 前端项"），
// 故判据落在本脚本。它们是纯源码形态检查（渲染产物无法用 HTTP 断言）。
func partH(root string) {
	anchor := stripComments(readFile(filepath.Join(root, "web/src/markdown/anchor.ts")))
	att := stripComments(readFile(filepath.Join(root, "web/src/markdown/attachment.ts")))
	pv := stripComments(readFile(filepath.Join(root, "web/src/components/NotePreview.vue")))
	ev := stripComments(readFile(filepath.Join(root, "web/src/views/NoteEditorView.vue")))

	// 5.3.1：内部锚点链接 `[文本](#标题id)` 必须由前端拦截并平滑滚动，
	// **不得交给 Vue Router**（hash 变化会被当成路由变化 → 页面重置 / 404）。
	check(strings.Contains(anchor, "attachInternalAnchor") && strings.Contains(pv, "attachInternalAnchor"),
		"H1 内部锚点链接由前端拦截（5.3.1：不得交给 Vue Router）",
		"不拦截时点击 #id 会被路由当成页面切换")
	check(strings.Contains(anchor, "scrollIntoView") && strings.Contains(anchor, "preventDefault"),
		"H2 拦截后平滑滚动到目标 id（5.3.1）",
		"")
	// 5.6：锚点滚动与编辑器 ?anchor= 共用同一个实现，不得各写一份。
	check(strings.Contains(anchor, "export function scrollToAnchor") &&
		strings.Contains(ev, "markdown/anchor'"),
		"H3 编辑器 ?anchor= 与预览区内部锚点共用同一个滚动函数（5.6）",
		"两处各写一份会让点大纲和点正文链接滚到不同位置")

	// 5.10.1：PDF 附件用同源 iframe + sandbox 预览，外加常驻"下载 PDF"按钮。
	check(strings.Contains(att, "allow-same-origin"),
		"H4 PDF 预览用 iframe + sandbox=allow-same-origin（5.10.1）",
		"")
	check(!strings.Contains(att, "allow-scripts"),
		"H5 sandbox 不加 allow-scripts（5.10.1：阻止 PDF 内嵌 JS）",
		"加了 allow-scripts 等于放行 PDF 内嵌脚本")
	check(strings.Contains(att, "下载 PDF"),
		"H6 PDF 预览带常驻下载 PDF 保底按钮（5.10.1 / 4.11）",
		"浏览器无内置查看器时 iframe 空白，没有保底入口就等于看不了")
	check(!strings.Contains(att, "pdfjs"),
		"H7 未引入 pdfjs-dist（5.10.1：明确不用，与 9.6 首屏目标冲突）",
		"")
}

func serveOn(d *sql.DB, cfg *config.Config, dist fstest.MapFS) (*fixture, func(), error) {
	engine := routes.New(routes.Deps{DB: d, Secret: cfg.JWTSecret, Cfg: cfg, Dist: dist})
	srv := httptest.NewServer(engine)
	c := &http.Client{Timeout: 120 * time.Second}
	if r, err := post(c, srv.URL+"/api/auth/setup", `{"password":"m28-pass"}`, ""); err != nil {
		srv.Close()
		return nil, nil, err
	} else if r.Status != 201 && r.Status != 409 {
		srv.Close()
		return nil, nil, fmt.Errorf("setup 失败: status=%d", r.Status)
	}
	lr, err := post(c, srv.URL+"/api/auth/login", `{"password":"m28-pass"}`, "")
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

// fgetRaw 发一个带登录 Cookie 的 GET，用于需要读原始字节的用例
// （fget 系的其他辅助会把 body 当 JSON 解析，这里必须拿原字节）。
func fgetRaw(f *fixture, path string) (*resp, error) {
	req, err := http.NewRequest(http.MethodGet, f.base+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Cookie", "auth_token="+f.tok)
	return send(f.c, req)
}

// fdel 发 DELETE（带 CSRF 头，见 do）。
func fdel(f *fixture, path string) (*resp, error) {
	return do(f.c, http.MethodDelete, f.base+path, "", f.tok)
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

func codeOf(b []byte) string {
	var v struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal(b, &v)
	return v.Error.Code
}

func statusOf(r *resp) int {
	if r == nil {
		return 0
	}
	return r.Status
}

// ── 上传辅助（multipart）────────────────────────────────────────────

// uploadBytes 以完整字节流上传（小文件）。
//
// partContentType 是**客户端声明**的类型：5.10.1 明确"不信任客户端 Content-Type"，
// 故 A 组会故意传错它来证明服务端只看魔数。
func uploadBytes(f *fixture, noteUID, filename, partContentType string, data []byte) (*resp, error) {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	h := make(textproto.MIMEHeader)
	h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="file"; filename=%q`, filename))
	if partContentType != "" {
		h.Set("Content-Type", partContentType)
	}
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
	return sendMultipart(f, noteUID, &buf, mw.FormDataContentType())
}

// uploadSized 以流式方式上传 size 字节（大文件用，避免把 50 MB 全放内存）。
func uploadSized(f *fixture, noteUID, filename string, size int64) (*resp, error) {
	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	go func() {
		part, err := mw.CreateFormFile("file", filename)
		if err != nil {
			_ = pw.CloseWithError(err)
			return
		}
		chunk := bytes.Repeat([]byte("A"), 1<<20)
		var written int64
		for written < size {
			n := int64(len(chunk))
			if size-written < n {
				n = size - written
			}
			wn, err := part.Write(chunk[:n])
			if err != nil {
				_ = pw.CloseWithError(err)
				return
			}
			written += int64(wn)
		}
		if err := mw.Close(); err != nil {
			_ = pw.CloseWithError(err)
			return
		}
		_ = pw.Close()
	}()
	return sendMultipart(f, noteUID, pr, mw.FormDataContentType())
}

func sendMultipart(f *fixture, noteUID string, body io.Reader, contentType string) (*resp, error) {
	u := f.base + "/api/attachments?noteUid=" + url.QueryEscape(noteUID)
	req, err := http.NewRequest(http.MethodPost, u, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Cookie", "auth_token="+f.tok)
	req.Header.Set("X-Notes-Client", "1")
	return send(f.c, req)
}

// ── 夹具辅助 ──────────────────────────────────────────────────────────

type noteDTO struct {
	UID      string          `json:"uid"`
	Title    string          `json:"title"`
	Content  string          `json:"content"`
	Version  int             `json:"version"`
	Metadata json.RawMessage `json:"metadata"`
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

func newNote(f *fixture, title, content string) *noteDTO {
	r, err := fpost(f, "/api/notes", fmt.Sprintf(`{"title":%q,"content":%q}`, title, content))
	if err != nil || r.Status != 201 {
		check(false, "夹具：新建笔记 "+title, fmt.Sprintf("status=%v err=%v", statusOf(r), err))
		return nil
	}
	n := noteOf(bodyOf(r))
	if n == nil {
		check(false, "夹具：解析新建笔记 "+title, string(bodyOf(r)))
	}
	return n
}

type attDTO struct {
	UID        string  `json:"uid"`
	NoteUID    *string `json:"noteUid"`
	Filename   string  `json:"filename"`
	MimeType   string  `json:"mimeType"`
	Size       int64   `json:"size"`
	Sha256     string  `json:"sha256"`
	CreatedAt  string  `json:"createdAt"`
	OrphanedAt *string `json:"orphanedAt"`
}

func attOf(b []byte) *attDTO {
	var v struct {
		Data attDTO `json:"data"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return nil
	}
	return &v.Data
}

type attList struct {
	Data   []*attDTO `json:"data"`
	Cursor *string   `json:"cursor"`
}

func attListOf(b []byte) *attList {
	var v attList
	if err := json.Unmarshal(b, &v); err != nil {
		return nil
	}
	return &v
}

type orphanQueue struct {
	Data struct {
		Count      int       `json:"count"`
		TotalBytes int64     `json:"totalBytes"`
		Truncated  bool      `json:"truncated"`
		Items      []*attDTO `json:"items"`
	} `json:"data"`
}

func orphanQueueOf(b []byte) *orphanQueue {
	var v orphanQueue
	if err := json.Unmarshal(b, &v); err != nil {
		return nil
	}
	return &v
}

// countFiles 统计 uploads 下的物理文件数（去重验证用）。
func countFiles(dir string) int {
	n := 0
	_ = filepath.Walk(filepath.Join(dir, "uploads"), func(_ string, info os.FileInfo, err error) error {
		if err == nil && info != nil && !info.IsDir() {
			n++
		}
		return nil
	})
	return n
}

// ── 测试素材：带正确魔数的最小文件 ────────────────────────────────────

func pngBytes() []byte {
	return append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 64)...)
}

func jpegBytes() []byte {
	return append([]byte("\xFF\xD8\xFF\xE0"), make([]byte, 64)...)
}

func gifBytes() []byte {
	return append([]byte("GIF89a"), make([]byte, 64)...)
}

func webpBytes() []byte {
	b := make([]byte, 0, 64)
	b = append(b, 'R', 'I', 'F', 'F')
	b = append(b, 0, 0, 0, 0)
	b = append(b, 'W', 'E', 'B', 'P')
	b = append(b, 'V', 'P', '8', ' ')
	return append(b, make([]byte, 32)...)
}

func avifBytes() []byte {
	b := make([]byte, 0, 64)
	b = append(b, 0, 0, 0, 0) // box size（不对内容做校验，占位即可）
	b = append(b, 'f', 't', 'y', 'p')
	b = append(b, 'a', 'v', 'i', 'f') // major brand
	b = append(b, 0, 0, 0, 0)         // minor version
	b = append(b, 'a', 'v', 'i', 'f', 'm', 'i', 'f', '1', 'm', 'i', 'a', 'f')
	return append(b, make([]byte, 32)...)
}

func pdfBytes() []byte {
	return append([]byte("%PDF-1.7\n"), make([]byte, 64)...)
}

func txtBytes() []byte { return []byte("hello attachment\n") }

// pngUnique 生成一份内容唯一的 PNG（用于需要"独占一个物理文件"的用例）。
func pngUnique(seed string) []byte {
	return append([]byte("\x89PNG\r\n\x1a\n"), []byte(seed)...)
}

func svgBytes() []byte {
	return []byte(`<?xml version="1.0"?><svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`)
}

func binBytes() []byte {
	return []byte{0x00, 0x01, 0x02, 0x03, 0x04, 0x7f, 0x45, 0x4c, 0x46, 0x02, 0x01, 0x01}
}

// ── A 组：上传与白名单 ────────────────────────────────────────────────

func partA(f *fixture) {
	n := newNote(f, "附件宿主", "正文")
	if n == nil {
		return
	}

	// A1 PNG
	r, err := uploadBytes(f, n.UID, "a.png", "image/png", pngBytes())
	a := attOf(bodyOf(r))
	check(err == nil && r.Status == 201 && a != nil && a.MimeType == "image/png",
		"A1 PNG 上传 → 201 且 mimeType=image/png",
		fmt.Sprintf("status=%d body=%s", statusOf(r), trim(bodyOf(r))))
	if a == nil {
		return
	}
	check(a.UID != "" && a.NoteUID != nil && *a.NoteUID == n.UID && a.Sha256 != "" &&
		a.Size == int64(len(pngBytes())) && a.CreatedAt != "" && a.OrphanedAt == nil,
		"A2 响应字段完整（uid/noteUid/sha256/size/createdAt/orphanedAt=null）",
		fmt.Sprintf("%+v", *a))

	// 落盘路径必须是 {DATA_DIR}/uploads/<yyyy>/<mm>/<uid>.<ext>
	want := filepath.Join(f.dir, "uploads", a.CreatedAt[:4], a.CreatedAt[5:7], a.UID+".png")
	_, statErr := os.Stat(want)
	check(statErr == nil, "A3 落盘路径 = {DATA_DIR}/uploads/<yyyy>/<mm>/<uid>.<ext>", want)

	// A4–A9 白名单逐个类型
	cases := []struct {
		label string
		name  string
		ctype string
		data  []byte
		want  string
	}{
		{"A4 JPEG", "b.jpg", "image/jpeg", jpegBytes(), "image/jpeg"},
		{"A5 GIF", "c.gif", "image/gif", gifBytes(), "image/gif"},
		{"A6 WebP", "d.webp", "image/webp", webpBytes(), "image/webp"},
		{"A7 AVIF", "e.avif", "image/avif", avifBytes(), "image/avif"},
		{"A8 PDF", "f.pdf", "application/pdf", pdfBytes(), "application/pdf"},
		{"A9 TXT", "g.txt", "text/plain", txtBytes(), "text/plain"},
	}
	for _, c := range cases {
		rr, err := uploadBytes(f, n.UID, c.name, c.ctype, c.data)
		aa := attOf(bodyOf(rr))
		check(err == nil && rr.Status == 201 && aa != nil && aa.MimeType == c.want,
			c.label+" 白名单类型 "+c.want+" → 201",
			fmt.Sprintf("status=%d mime=%v body=%s", statusOf(rr), mimeOf(aa), trim(bodyOf(rr))))
	}

	// A10 SVG 必须被拒（存储型 XSS）
	rSvg, err := uploadBytes(f, n.UID, "x.svg", "image/svg+xml", svgBytes())
	check(err == nil && rSvg.Status == 400 && codeOf(bodyOf(rSvg)) == "MIME_NOT_ALLOWED",
		"A10 SVG → 400 MIME_NOT_ALLOWED（5.10.1 不接受通配）",
		fmt.Sprintf("status=%d code=%s", statusOf(rSvg), codeOf(bodyOf(rSvg))))

	// A11 未知二进制
	rBin, err := uploadBytes(f, n.UID, "y.bin", "application/octet-stream", binBytes())
	check(err == nil && rBin.Status == 400 && codeOf(bodyOf(rBin)) == "MIME_NOT_ALLOWED",
		"A11 未知二进制 → 400 MIME_NOT_ALLOWED",
		fmt.Sprintf("status=%d code=%s", statusOf(rBin), codeOf(bodyOf(rBin))))

	// A12 魔数优先于客户端声明的 Content-Type
	rLie, err := uploadBytes(f, n.UID, "z.txt", "text/plain", pngBytes())
	lie := attOf(bodyOf(rLie))
	check(err == nil && rLie.Status == 201 && lie != nil && lie.MimeType == "image/png",
		"A12 客户端谎报 Content-Type → 仍按魔数判为 image/png",
		fmt.Sprintf("status=%d mime=%v", statusOf(rLie), mimeOf(lie)))

	// A13 超 50 MB → 400 FILE_TOO_LARGE
	beforeBig := countFiles(f.dir)
	rBig, err := uploadSized(f, n.UID, "big.bin", (50<<20)+1)
	check(err == nil && rBig.Status == 400 && codeOf(bodyOf(rBig)) == "FILE_TOO_LARGE",
		"A13 超过 50 MB → 400 FILE_TOO_LARGE",
		fmt.Sprintf("status=%d code=%s", statusOf(rBig), codeOf(bodyOf(rBig))))
	// 超限后必须删掉半成品，不留 .part
	check(countFiles(f.dir) == beforeBig, "A14 超限后无 .part 残留（物理文件数不变）",
		fmt.Sprintf("before=%d after=%d", beforeBig, countFiles(f.dir)))

	// A15 sha256 去重：同一内容再传一次 → 新行、同 sha256、物理文件不增加
	before := countFiles(f.dir)
	rDup, err := uploadBytes(f, n.UID, "a-copy.png", "image/png", pngBytes())
	dup := attOf(bodyOf(rDup))
	check(err == nil && rDup.Status == 201 && dup != nil && dup.UID != a.UID &&
		dup.Sha256 == a.Sha256,
		"A15 重复上传 → 新行 + 相同 sha256（去重命中）",
		fmt.Sprintf("status=%d uid=%v sha=%v", statusOf(rDup), uidOf(dup), shaOf(dup)))
	check(countFiles(f.dir) == before, "A16 去重后物理文件数不变",
		fmt.Sprintf("before=%d after=%d", before, countFiles(f.dir)))

	// A17 磁盘不足 → 507 DISK_FULL（磁盘余量替身设为 0，HTTP 路径仍真实）
	services.DiskFreeBytes = noDisk
	rFull, err := uploadBytes(f, n.UID, "full.png", "image/png", pngBytes())
	services.DiskFreeBytes = ampleDisk
	check(err == nil && rFull.Status == 507 && codeOf(bodyOf(rFull)) == "DISK_FULL",
		"A17 磁盘余量不足 → 507 DISK_FULL（磁盘查询已替换）",
		fmt.Sprintf("status=%d code=%s", statusOf(rFull), codeOf(bodyOf(rFull))))

	// A18 真实磁盘余量查询可用（平台实现的冒烟检查，不经过替身）
	free, ferr := util.FreeBytes(f.dir)
	check(ferr == nil && free > 0, "A18 util.FreeBytes 真实调用返回正值",
		fmt.Sprintf("free=%d err=%v", free, ferr))

	// A19 缺少 noteUid → 400
	rNoNote, err := uploadBytes(f, "", "n.png", "image/png", pngBytes())
	check(err == nil && rNoNote.Status == 400,
		"A19 缺少 noteUid → 400", fmt.Sprintf("status=%d", statusOf(rNoNote)))

	// A20 未登录上传 → 401
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	pw, _ := mw.CreateFormFile("file", "anon.png")
	_, _ = pw.Write(pngBytes())
	_ = mw.Close()
	req, _ := http.NewRequest(http.MethodPost, f.base+"/api/attachments?noteUid="+n.UID, &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("X-Notes-Client", "1")
	rAnon, err := send(f.c, req)
	check(err == nil && rAnon.Status == 401, "A20 未登录上传 → 401",
		fmt.Sprintf("status=%d", statusOf(rAnon)))

	// A21 缺 CSRF 头 → 403
	buf.Reset()
	mw2 := multipart.NewWriter(&buf)
	pw2, _ := mw2.CreateFormFile("file", "csrf.png")
	_, _ = pw2.Write(pngBytes())
	_ = mw2.Close()
	req2, _ := http.NewRequest(http.MethodPost, f.base+"/api/attachments?noteUid="+n.UID, &buf)
	req2.Header.Set("Content-Type", mw2.FormDataContentType())
	req2.Header.Set("Cookie", "auth_token="+f.tok)
	rCsrf, err := send(f.c, req2)
	// 同时断言 status 与 code：只断言 403 的话，万一将来中间件换了错误码
	// （例如仍返回 401 但 HTTP 码被改写）这条就抓不到。
	check(err == nil && rCsrf.Status == 403 && codeOf(bodyOf(rCsrf)) == "FORBIDDEN",
		"A21 缺 X-Notes-Client 头 → 403 FORBIDDEN（CSRF，不得是 401）",
		fmt.Sprintf("status=%d code=%s", statusOf(rCsrf), codeOf(bodyOf(rCsrf))))

	// A22 空文件 → 400（M2.8-D4：不拦会被 DetectContentType 判成 text/plain 而接受）
	rEmpty, err := uploadBytes(f, n.UID, "empty.png", "application/octet-stream", nil)
	check(err == nil && rEmpty.Status == 400 && codeOf(bodyOf(rEmpty)) == "MIME_NOT_ALLOWED",
		"A22 空文件 → 400 MIME_NOT_ALLOWED（不得当成 text/plain 接受）",
		fmt.Sprintf("status=%d code=%s", statusOf(rEmpty), codeOf(bodyOf(rEmpty))))

	// A23 大文件（> 512 B）回读字节一致 —— 专门盯"头部未补写导致文件被截断
	// 512 字节"这一缺陷（M2.8-D5）。小于 512 B 的夹具**测不出**这个问题，
	// 因为截断后内容为空，而 size 字段仍显示正确值。
	payload := append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte("Z"), 4096)...)
	rKeep, err := uploadBytes(f, n.UID, "keep.png", "image/png", payload)
	keep := attOf(bodyOf(rKeep))
	if err != nil || keep == nil || rKeep.Status != 201 {
		check(false, "A23 夹具：上传 4104 字节文件", fmt.Sprintf("status=%v", statusOf(rKeep)))
	} else {
		gotK, err2 := fgetRaw(f, "/api/attachments/"+keep.UID+"/content")
		check(err2 == nil && gotK.Status == 200 && keep.Size == int64(len(payload)) &&
			bytes.Equal(bodyOf(gotK), payload),
			"A23 大文件回读字节完全一致（size 与内容都对，无 512 字节截断）",
			fmt.Sprintf("status=%d size=%d want=%d got=%d", statusOf(gotK),
				keep.Size, len(payload), len(bodyOf(gotK))))
	}
}

// ── B 组：读取、鉴权与 Range ──────────────────────────────────────────

func partB(f *fixture) {
	n := newNote(f, "读取宿主", "正文")
	if n == nil {
		return
	}
	// **err 必须断言，不能靠 `_` 丢掉**：上传这一步失败时后面所有 B 组断言
	// 都失去意义，而"夹具失败"与"被测功能失败"在报告里必须能区分开。
	// 这也是 15.5 的 golangci-lint 0 issues 门禁（ineffassign）要求的效果 ——
	// 赋了值却不读，本身就是"这里少了一次校验"的信号。
	r, err := uploadBytes(f, n.UID, "p.png", "image/png", pngBytes())
	a := attOf(bodyOf(r))
	if err != nil || a == nil {
		check(false, "B 组夹具：上传附件",
			fmt.Sprintf("err=%v status=%d body=%s", err, statusOf(r), trim(bodyOf(r))))
		return
	}

	// B1 已登录可取回，内容与 Content-Type 正确
	req, _ := http.NewRequest(http.MethodGet,
		f.base+"/api/attachments/"+a.UID+"/content", nil)
	req.Header.Set("Cookie", "auth_token="+f.tok)
	got, err := send(f.c, req)
	check(err == nil && got.Status == 200 &&
		bytes.Equal(bodyOf(got), pngBytes()) &&
		headerOf(got, "Content-Type") == "image/png",
		"B1 已登录读取 → 200，字节一致且 Content-Type 正确",
		fmt.Sprintf("status=%d ct=%s len=%d", statusOf(got),
			headerOf(got, "Content-Type"), len(bodyOf(got))))

	// B2 未登录 → 401（不暴露静态目录）
	req2, _ := http.NewRequest(http.MethodGet,
		f.base+"/api/attachments/"+a.UID+"/content", nil)
	anon, err := send(f.c, req2)
	check(err == nil && anon.Status == 401, "B2 未登录读取 → 401（附件无静态目录）",
		fmt.Sprintf("status=%d", statusOf(anon)))

	// B3 不存在的 uid → 404
	r404, err := fget(f, "/api/attachments/does-not-exist/content")
	check(err == nil && r404.Status == 404 && codeOf(bodyOf(r404)) == "NOT_FOUND",
		"B3 不存在的 uid → 404 NOT_FOUND",
		fmt.Sprintf("status=%d code=%s", statusOf(r404), codeOf(bodyOf(r404))))

	// B4 text/plain 强制 attachment
	rTxt, err := uploadBytes(f, n.UID, "t.txt", "text/plain", txtBytes())
	txt := attOf(bodyOf(rTxt))
	if err != nil || txt == nil {
		check(false, "B4 夹具：上传 text/plain",
			fmt.Sprintf("err=%v status=%d body=%s", err, statusOf(rTxt), trim(bodyOf(rTxt))))
		return
	}
	reqT, _ := http.NewRequest(http.MethodGet,
		f.base+"/api/attachments/"+txt.UID+"/content", nil)
	reqT.Header.Set("Cookie", "auth_token="+f.tok)
	gotT, err := send(f.c, reqT)
	cd := ""
	if gotT != nil {
		cd = headerOf(gotT, "Content-Disposition")
	}
	check(err == nil && gotT.Status == 200 && strings.HasPrefix(cd, "attachment"),
		"B4 text/plain → Content-Disposition: attachment",
		fmt.Sprintf("status=%d cd=%q", statusOf(gotT), cd))

	// B5 ?download=1 → attachment
	reqD, _ := http.NewRequest(http.MethodGet,
		f.base+"/api/attachments/"+a.UID+"/content?download=1", nil)
	reqD.Header.Set("Cookie", "auth_token="+f.tok)
	gotD, err := send(f.c, reqD)
	cdD := ""
	if gotD != nil {
		cdD = headerOf(gotD, "Content-Disposition")
	}
	check(err == nil && gotD.Status == 200 && strings.HasPrefix(cdD, "attachment"),
		"B5 ?download=1 → Content-Disposition: attachment",
		fmt.Sprintf("status=%d cd=%q", statusOf(gotD), cdD))

	// B6 Range 请求 → 206 + Content-Range
	reqR, _ := http.NewRequest(http.MethodGet,
		f.base+"/api/attachments/"+a.UID+"/content", nil)
	reqR.Header.Set("Cookie", "auth_token="+f.tok)
	reqR.Header.Set("Range", "bytes=0-9")
	gotR, err := send(f.c, reqR)
	check(err == nil && gotR.Status == 206 && len(bodyOf(gotR)) == 10 &&
		strings.Contains(headerOf(gotR, "Content-Range"), "bytes 0-9"),
		"B6 Range: bytes=0-9 → 206 + Content-Range",
		fmt.Sprintf("status=%d len=%d cr=%q", statusOf(gotR), len(bodyOf(gotR)),
			headerOf(gotR, "Content-Range")))

	// B7 nosniff（防浏览器二次嗅探把文本当 HTML）
	check(got != nil && headerOf(got, "X-Content-Type-Options") == "nosniff",
		"B7 响应带 X-Content-Type-Options: nosniff",
		fmt.Sprintf("%q", headerOf(got, "X-Content-Type-Options")))

	// B8 文件名清洗：上传带路径分隔符的名字，Content-Disposition 不得含分隔符
	rBad, err := uploadBytes(f, n.UID, `../../evil"x.png`, "image/png", pngBytes())
	bad := attOf(bodyOf(rBad))
	if err != nil || bad == nil {
		check(false, "B8 夹具：上传带路径分隔符的文件名",
			fmt.Sprintf("err=%v status=%d body=%s", err, statusOf(rBad), trim(bodyOf(rBad))))
		return
	}
	reqB, _ := http.NewRequest(http.MethodGet,
		f.base+"/api/attachments/"+bad.UID+"/content?download=1", nil)
	reqB.Header.Set("Cookie", "auth_token="+f.tok)
	gotB, err := send(f.c, reqB)
	cdB := ""
	if gotB != nil {
		cdB = headerOf(gotB, "Content-Disposition")
	}
	check(err == nil && gotB.Status == 200 && !strings.Contains(cdB, "..") &&
		!strings.Contains(cdB, "/"),
		"B8 恶意文件名被清洗（Content-Disposition 无路径分隔符）",
		fmt.Sprintf("cd=%q", cdB))
}

// ── C 组：列表与过滤 ──────────────────────────────────────────────────

func partC(f *fixture) {
	n1 := newNote(f, "列表宿主1", "正文1")
	n2 := newNote(f, "列表宿主2", "正文2")
	if n1 == nil || n2 == nil {
		return
	}
	// 三份内容各不相同（sha256 不同），避免去重把列表条目合并掉
	for i, n := range []*noteDTO{n1, n1, n2} {
		r, err := uploadBytes(f, n.UID, fmt.Sprintf("l%d.png", i), "image/png",
			append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{byte('a' + i)}, 8)...))
		if err != nil || r.Status != 201 || attOf(bodyOf(r)) == nil {
			check(false, "C 组夹具：上传", fmt.Sprintf("status=%v body=%s", statusOf(r), trim(bodyOf(r))))
			return
		}
	}

	// C1 列表每项必须含 noteUid
	rAll, err := fget(f, "/api/attachments?limit=50")
	all := attListOf(bodyOf(rAll))
	hasNoteUID := all != nil && len(all.Data) > 0
	if hasNoteUID {
		for _, it := range all.Data {
			if it.NoteUID == nil {
				hasNoteUID = false
			}
		}
	}
	check(err == nil && rAll.Status == 200 && hasNoteUID,
		"C1 列表每项均含 noteUid（4.4.2.5 依赖它过滤）",
		fmt.Sprintf("status=%d n=%d", statusOf(rAll), lenOf(all)))

	// C2 按 noteUid 过滤
	rN1, err := fget(f, "/api/attachments?noteUid="+n1.UID)
	l1 := attListOf(bodyOf(rN1))
	ok := err == nil && rN1.Status == 200 && l1 != nil && len(l1.Data) == 2
	if ok {
		for _, it := range l1.Data {
			if it.NoteUID == nil || *it.NoteUID != n1.UID {
				ok = false
			}
		}
	}
	check(ok, "C2 noteUid= 过滤 → 只返回本篇（2 条）",
		fmt.Sprintf("status=%d n=%d", statusOf(rN1), lenOf(l1)))

	// C3 orphaned=false 与 true
	rNo, err := fget(f, "/api/attachments?orphaned=true")
	lo := attListOf(bodyOf(rNo))
	check(err == nil && rNo.Status == 200 && lo != nil && len(lo.Data) == 0,
		"C3 orphaned=true → 当前无待清理项",
		fmt.Sprintf("status=%d n=%d", statusOf(rNo), lenOf(lo)))

	rBad, err := fget(f, "/api/attachments?orphaned=maybe")
	check(err == nil && rBad.Status == 400, "C4 orphaned=非法值 → 400",
		fmt.Sprintf("status=%d", statusOf(rBad)))

	// C5 游标分页 limit=1 不重不漏，末页 cursor 为 null
	//
	// 【审查修正 M2.8-C5】判据改为"分页结果与全量列表**逐 uid 相等**"，
	// 不再只比对页数与条数：原判据（pages==2 && uniq==2）在游标锚点 off-by-one
	// 时确实是 1 页 1 条，能报红；但换成"条数够、内容少一条"的错法就会漏过。
	// 直接和全量集合求差，任何"重 / 漏"都无处可藏。
	want := map[string]bool{}
	if l1 != nil {
		for _, it := range l1.Data {
			want[it.UID] = true
		}
	}
	seen := map[string]bool{}
	dup := false
	cursor := ""
	pages := 0
	lastCursorNil := false
	for {
		q := "/api/attachments?noteUid=" + n1.UID + "&limit=1"
		if cursor != "" {
			q += "&cursor=" + url.QueryEscape(cursor)
		}
		rp, err := fget(f, q)
		if err != nil {
			break
		}
		lp := attListOf(bodyOf(rp))
		if lp == nil || len(lp.Data) == 0 {
			break
		}
		pages++
		for _, it := range lp.Data {
			if seen[it.UID] {
				dup = true
			}
			seen[it.UID] = true
		}
		if lp.Cursor == nil {
			lastCursorNil = true
			break
		}
		cursor = *lp.Cursor
		if pages > 10 {
			break
		}
	}
	sameSet := len(seen) == len(want)
	for u := range want {
		if !seen[u] {
			sameSet = false
		}
	}
	// 末页 cursor 必须为 null，否则前端会一直翻到空页
	check(sameSet && !dup && lastCursorNil,
		"C5 游标分页 limit=1 → 取全且与全量列表一致（不重不漏，末页 cursor=null）",
		fmt.Sprintf("pages=%d uniq=%d want=%d dup=%v lastCursorNil=%v",
			pages, len(seen), len(want), dup, lastCursorNil))

	// C6 limit 上限
	rLim, err := fget(f, "/api/attachments?limit=201")
	check(err == nil && rLim.Status == 400, "C6 limit=201 → 400（3.3 硬上限 200）",
		fmt.Sprintf("status=%d", statusOf(rLim)))
}

// ── D 组：删除 / 孤儿队列 / 恢复 / 清理 ───────────────────────────────

func partD(f *fixture) {
	n := newNote(f, "孤儿宿主", "正文")
	if n == nil {
		return
	}
	r, err := uploadBytes(f, n.UID, "o.png", "image/png", pngBytes())
	a := attOf(bodyOf(r))
	if err != nil || a == nil {
		check(false, "D 组夹具：上传附件",
			fmt.Sprintf("err=%v status=%d body=%s", err, statusOf(r), trim(bodyOf(r))))
		return
	}
	// D1 删除 → 204，且**只标记不删文件**（30 天宽限期，5.2.2）
	rDel, err := fdel(f, "/api/attachments/"+a.UID)
	rGet, _ := fget(f, "/api/attachments/"+a.UID+"/content?download=1")
	check(err == nil && rDel.Status == 204 && statusOf(rGet) == 200,
		"D1 删除附件 → 204（仅标记待清理，文件仍在）",
		fmt.Sprintf("del=%d content=%d", statusOf(rDel), statusOf(rGet)))

	// D2 待清理项：orphanedAt 非空、noteUid 为 null
	rOne, err := fget(f, "/api/attachments?orphaned=true")
	lo := attListOf(bodyOf(rOne))
	okD2 := err == nil && lo != nil && len(lo.Data) == 1 && lo.Data[0].OrphanedAt != nil &&
		lo.Data[0].NoteUID == nil && lo.Data[0].UID == a.UID
	check(okD2, "D2 待清理项：orphanedAt 非空、noteUid 为 null",
		fmt.Sprintf("status=%d n=%d", statusOf(rOne), lenOf(lo)))

	// D2b 重复删除**不得**重置 orphaned_at（M2.8-R6）
	//
	// 若每次删除都把 orphaned_at 写成当前时间，反复删除同一个孤儿就能把 30 天
	// 保留期无限续期，清理任务永远删不掉它 —— 磁盘照样只增不减。
	if lo != nil && len(lo.Data) == 1 && lo.Data[0].OrphanedAt != nil {
		firstAt := *lo.Data[0].OrphanedAt
		rDelAgain, _ := fdel(f, "/api/attachments/"+a.UID)
		rOne2, _ := fget(f, "/api/attachments?orphaned=true")
		lo2 := attListOf(bodyOf(rOne2))
		after := ""
		if lo2 != nil && len(lo2.Data) == 1 && lo2.Data[0].OrphanedAt != nil {
			after = *lo2.Data[0].OrphanedAt
		}
		check(statusOf(rDelAgain) == 204 && after != "" && after == firstAt,
			"D2b 重复删除不重置 orphaned_at（保留期不被续期）",
			fmt.Sprintf("del=%d first=%q after=%q", statusOf(rDelAgain), firstAt, after))
	} else {
		check(false, "D2b 夹具：未取到待清理项", fmt.Sprintf("n=%d", lenOf(lo)))
	}

	// D3 GET /orphans 的 count / totalBytes（设置页"预计释放空间"）
	rQ, err := fget(f, "/api/attachments/orphans")
	q := orphanQueueOf(bodyOf(rQ))
	check(err == nil && rQ.Status == 200 && q != nil && q.Data.Count == 1 &&
		q.Data.TotalBytes == a.Size,
		"D3 GET /orphans → count=1 且 totalBytes 等于文件大小",
		fmt.Sprintf("status=%d count=%d bytes=%d", statusOf(rQ),
			countOf(q), bytesOf(q)))

	// D4 一键恢复 → orphanedAt 清空、重新绑定笔记
	rRes, err := fpost(f, "/api/attachments/"+a.UID+"/restore",
		fmt.Sprintf(`{"noteUid":%q}`, n.UID))
	ra := attOf(bodyOf(rRes))
	check(err == nil && rRes.Status == 200 && ra != nil && ra.OrphanedAt == nil &&
		ra.NoteUID != nil && *ra.NoteUID == n.UID,
		"D4 一键恢复 → orphanedAt 清空且重新绑定笔记",
		fmt.Sprintf("status=%d body=%s", statusOf(rRes), trim(bodyOf(rRes))))

	// D5 恢复到不存在的笔记 → 404（先让它回到待清理队列）
	rDel2, err := fdel(f, "/api/attachments/"+a.UID)
	rBad, err2 := fpost(f, "/api/attachments/"+a.UID+"/restore", `{"noteUid":"nope"}`)
	check(err == nil && err2 == nil && statusOf(rDel2) == 204 && statusOf(rBad) == 404,
		"D5 恢复到不存在的笔记 → 404",
		fmt.Sprintf("del=%d restore=%d", statusOf(rDel2), statusOf(rBad)))
	// 还原：清掉这一条，避免污染 D6 之后的计数
	_, _ = do(f.c, http.MethodDelete, f.base+"/api/attachments/orphans", "", f.tok)

	// D6 sha256 共享：清掉一个引用后，物理文件必须保留（还有别的行引用）
	nA := newNote(f, "共享A", "正文")
	nB := newNote(f, "共享B", "正文")
	if nA == nil || nB == nil {
		return
	}
	// 用**独一份**的内容：pngBytes() 在 A/B 组已被上传多次，共享它的 sha256
	// 会让"最后一个引用删除后文件被回收"永远不成立。
	shared := pngUnique("D6-shared-payload")
	rA, _ := uploadBytes(f, nA.UID, "s1.png", "image/png", shared)
	rB, _ := uploadBytes(f, nB.UID, "s2.png", "image/png", shared)
	aA, aB := attOf(bodyOf(rA)), attOf(bodyOf(rB))
	if aA == nil || aB == nil {
		check(false, "D6 夹具：两次上传", "上传失败")
		return
	}
	pathShared := filepath.Join(f.dir, "uploads", aA.CreatedAt[:4], aA.CreatedAt[5:7],
		aA.UID+".png")
	check(aA.Sha256 == aB.Sha256 && aA.UID != aB.UID,
		"D6 夹具：两次上传命中 sha256 去重（新行 + 同 sha）",
		fmt.Sprintf("shaA=%s shaB=%s", aA.Sha256, aB.Sha256))
	_, _ = fdel(f, "/api/attachments/"+aA.UID)
	_, _ = do(f.c, http.MethodDelete, f.base+"/api/attachments/orphans", "", f.tok)
	if _, statErr := os.Stat(pathShared); statErr == nil {
		check(true, "D7 仍有其它行引用同一 sha256 → 物理文件保留", pathShared)
	} else {
		check(false, "D7 共享 sha256 的物理文件被误删（5.10：删除前须确认无引用）",
			pathShared)
	}
	// D8 最后一个引用也删掉 → 物理文件被回收
	_, _ = fdel(f, "/api/attachments/"+aB.UID)
	_, _ = do(f.c, http.MethodDelete, f.base+"/api/attachments/orphans", "", f.tok)
	_, statGone := os.Stat(pathShared)
	check(os.IsNotExist(statGone), "D8 最后一个引用删除后物理文件被回收",
		fmt.Sprintf("stat=%v", statGone))

	// D9 彻底删除笔记 → 其附件进入待清理队列（5.2.2）
	n3 := newNote(f, "永久删除宿主", "正文")
	if n3 == nil {
		return
	}
	// 夹具失败必须**记一条失败**而不是静默跳过：上传没成功时 `a3 == nil`，
	// 若只写成 `if a3 != nil { …断言… }`，这条断言会从报告里凭空消失，
	// 表现与"通过"无异 —— 这正是"虚假 pass"最常见的成因。
	r3, err3 := uploadBytes(f, n3.UID, "p3.png", "image/png", pngUnique("D9-p3"))
	a3 := attOf(bodyOf(r3))
	if err3 != nil || a3 == nil {
		check(false, "D9 夹具：上传附件",
			fmt.Sprintf("err=%v status=%d", err3, statusOf(r3)))
		return
	}
	_, _ = do(f.c, http.MethodDelete,
		f.base+"/api/notes/"+n3.UID+"/permanent", "", f.tok)
	rQ2, _ := fget(f, "/api/attachments/orphans")
	q2 := orphanQueueOf(bodyOf(rQ2))
	found := false
	if q2 != nil {
		for _, it := range q2.Data.Items {
			if it.UID == a3.UID {
				found = true
			}
		}
	}
	check(found, "D9 彻底删除笔记 → 其附件进入待清理队列",
		fmt.Sprintf("count=%d", countOf(q2)))

	// D10 DELETE /orphans 立即清理**全部**待清理项（不等 30 天，见 M2.8-D1）。
	// 队列里此时是 D9 留下的 a3（a 早在 D5 的清理中就被删行了，不再复用它）。
	rQBefore, _ := fget(f, "/api/attachments/orphans")
	qBefore := orphanQueueOf(bodyOf(rQBefore))
	before := countFiles(f.dir)
	rPurge, err := do(f.c, http.MethodDelete, f.base+"/api/attachments/orphans", "", f.tok)
	var purged struct {
		Data struct {
			Deleted    int   `json:"deleted"`
			FreedBytes int64 `json:"freedBytes"`
		} `json:"data"`
	}
	_ = json.Unmarshal(bodyOf(rPurge), &purged)
	rQ3, _ := fget(f, "/api/attachments/orphans")
	q3 := orphanQueueOf(bodyOf(rQ3))
	check(err == nil && rPurge.Status == 200 && countOf(qBefore) > 0 &&
		purged.Data.Deleted == countOf(qBefore) && countOf(q3) == 0,
		"D10 DELETE /orphans → 立即清空队列，deleted 等于清理前的队列长度",
		fmt.Sprintf("status=%d before=%d deleted=%d after=%d", statusOf(rPurge),
			countOf(qBefore), purged.Data.Deleted, countOf(q3)))
	check(countFiles(f.dir) < before, "D11 清理后物理文件数减少",
		fmt.Sprintf("before=%d after=%d", before, countFiles(f.dir)))

	// D12 已清理的附件再取 → 404
	rGone, _ := fget(f, "/api/attachments/"+a.UID+"/content")
	check(statusOf(rGone) == 404, "D12 已清理附件再次读取 → 404",
		fmt.Sprintf("status=%d", statusOf(rGone)))
}

// ── E 组：孤儿清理任务语义（无 HTTP 端点，直接调用）────────────────────

func partE(f *fixture) {
	ctx := context.Background()
	now := services.NowISO()

	// E1 补记：note_id IS NULL 且 orphaned_at IS NULL 的行被统一标记
	if _, err := f.db.ExecContext(ctx,
		`INSERT INTO attachments(uid, note_id, filename, filepath, mime_type, size,
		                         sha256, created_at)
		 VALUES('orphan-unmarked', NULL, 'x.png', 'x.png', 'image/png', 10, 'deadbeef', ?)`, now); err != nil {
		check(false, "E 组夹具：插入未标记的孤儿行", err.Error())
		return
	}
	pr, err := services.PruneOrphanAttachments(ctx, f.db, services.NowISO())
	if err != nil {
		check(false, "E 组：PruneOrphanAttachments", err.Error())
		return
	}
	var marked sql.NullString
	err = f.db.QueryRowContext(ctx,
		`SELECT orphaned_at FROM attachments WHERE uid = 'orphan-unmarked'`).Scan(&marked)
	check(err == nil && marked.Valid, "E1 补记：note_id IS NULL 的漏标行被标记 orphaned_at",
		fmt.Sprintf("orphaned_at=%v err=%v", marked, err))
	check(pr != nil && pr.Marked >= 1, "E2 补记数量返回在 Marked 字段",
		fmt.Sprintf("marked=%d", markedOf(pr)))

	// E3 保留期：orphaned_at 为 31 天前 → 被清理
	old := time.Now().UTC().AddDate(0, 0, -31).Format("2006-01-02T15:04:05Z")
	if _, err := f.db.ExecContext(ctx,
		`INSERT INTO attachments(uid, note_id, filename, filepath, mime_type, size,
		                         sha256, orphaned_at, created_at)
		 VALUES('orphan-old', NULL, 'old.png', 'old.png', 'image/png', 10, 'sha-old', ?, ?)`,
		old, old); err != nil {
		check(false, "E 组夹具：插入过期孤儿行", err.Error())
		return
	}
	// E4 保留期内：1 天前 → 保留
	recent := time.Now().UTC().AddDate(0, 0, -1).Format("2006-01-02T15:04:05Z")
	if _, err := f.db.ExecContext(ctx,
		`INSERT INTO attachments(uid, note_id, filename, filepath, mime_type, size,
		                         sha256, orphaned_at, created_at)
		 VALUES('orphan-new', NULL, 'new.png', 'new.png', 'image/png', 10, 'sha-new', ?, ?)`,
		recent, recent); err != nil {
		check(false, "E 组夹具：插入未过期孤儿行", err.Error())
		return
	}
	pr2, err := services.PruneOrphanAttachments(ctx, f.db, services.NowISO())
	if err != nil {
		check(false, "E 组：PruneOrphanAttachments（保留期）", err.Error())
		return
	}
	var oldLeft, newLeft int
	_ = f.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM attachments WHERE uid = 'orphan-old'`).Scan(&oldLeft)
	_ = f.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM attachments WHERE uid = 'orphan-new'`).Scan(&newLeft)
	check(oldLeft == 0, "E3 超过 attachment_retain_days（31 天）的孤儿被清理",
		fmt.Sprintf("剩余=%d deleted=%d", oldLeft, deletedOf(pr2)))
	check(newLeft == 1, "E4 保留期内（1 天）的孤儿被保留",
		fmt.Sprintf("剩余=%d", newLeft))

	// E5 attachment_retain_days 可配置：设为 1 天后，2 天前的孤儿被清理
	if rp, err := fputRaw(f, "/api/preferences", `{"attachment_retain_days":1}`); err != nil || rp.Status != 200 {
		check(false, "E 组夹具：设置 attachment_retain_days=1", fmt.Sprintf("status=%v", statusOf(rp)))
		return
	}
	two := time.Now().UTC().AddDate(0, 0, -2).Format("2006-01-02T15:04:05Z")
	_, _ = f.db.ExecContext(ctx,
		`UPDATE attachments SET orphaned_at = ? WHERE uid = 'orphan-new'`, two)
	_, err = services.PruneOrphanAttachments(ctx, f.db, services.NowISO())
	var left2 int
	_ = f.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM attachments WHERE uid = 'orphan-new'`).Scan(&left2)
	check(err == nil && left2 == 0, "E5 attachment_retain_days=1 时 2 天前的孤儿被清理",
		fmt.Sprintf("剩余=%d err=%v", left2, err))
	_, _ = fputRaw(f, "/api/preferences", `{"attachment_retain_days":30}`)
}

// ── F 组：复制时的附件链接与 imageSizes 重写 ──────────────────────────

func partF(f *fixture) {
	n := newNote(f, "复制宿主", "正文待替换")
	if n == nil {
		return
	}
	r, err := uploadBytes(f, n.UID, "dup.png", "image/png", pngBytes())
	a := attOf(bodyOf(r))
	if err != nil || a == nil {
		check(false, "F 组夹具：上传附件",
			fmt.Sprintf("err=%v status=%d body=%s", err, statusOf(r), trim(bodyOf(r))))
		return
	}
	content := "![图](/api/attachments/" + a.UID + "/content)"
	meta := fmt.Sprintf(
		`{"cover":"/api/attachments/%s/content","imageSizes":{%q:"medium"}}`,
		a.UID, a.UID)
	rUpd, err := fputRaw(f, "/api/notes/"+n.UID, fmt.Sprintf(
		`{"title":%q,"content":%q,"metadata":%s,"version":%d}`,
		n.Title, content, meta, n.Version))
	upd := noteOf(bodyOf(rUpd))
	if upd == nil {
		check(false, "F 组夹具：写入 metadata", trim(bodyOf(rUpd)))
		return
	}
	_ = err

	rDup, err := fpost(f, "/api/notes/"+n.UID+"/duplicate", "")
	dup := noteOf(bodyOf(rDup))
	if err != nil || dup == nil {
		check(false, "F 组夹具：复制笔记", fmt.Sprintf("status=%v", statusOf(rDup)))
		return
	}

	// F1 正文里的附件链接改写为新 uid
	check(!strings.Contains(dup.Content, "/api/attachments/"+a.UID+"/content") &&
		strings.Contains(dup.Content, "/api/attachments/") &&
		strings.Contains(dup.Content, "/content"),
		"F1 复制后正文的附件链接改写为新 uid",
		trim([]byte(dup.Content)))

	// F2 imageSizes 的键按新 uid 重写（5.14 的 B 级验收）
	newUID := extractUID(dup.Content)
	var m struct {
		ImageSizes map[string]string `json:"imageSizes"`
		Cover      string            `json:"cover"`
	}
	_ = json.Unmarshal(dup.Metadata, &m)
	_, hasOld := m.ImageSizes[a.UID]
	valNew, hasNew := m.ImageSizes[newUID]
	check(!hasOld && hasNew && valNew == "medium",
		"F2 imageSizes 的键按新附件 uid 重写（值不变）",
		fmt.Sprintf("old=%v new=%v map=%v", hasOld, hasNew, m.ImageSizes))

	// F3 cover 同步改写
	check(newUID != "" && strings.Contains(m.Cover, newUID) &&
		!strings.Contains(m.Cover, a.UID),
		"F3 metadata.cover 同步改写为新 uid",
		fmt.Sprintf("cover=%s newUID=%s", m.Cover, newUID))

	// F4 副本的附件是新行（新 uid），sha256 相同 → 物理文件共用
	rList, err := fget(f, "/api/attachments?noteUid="+dup.UID)
	l := attListOf(bodyOf(rList))
	okF4 := err == nil && l != nil && len(l.Data) == 1 && l.Data[0].UID != a.UID &&
		l.Data[0].Sha256 == a.Sha256
	check(okF4, "F4 副本的附件是新建行（新 uid）+ 相同 sha256（物理文件共用）",
		fmt.Sprintf("status=%d n=%d", statusOf(rList), lenOf(l)))
}

// ── G 组：待清理队列的分页上限（9.3 禁止清单第 3 条）──────────────────

func partG(f *fixture) {
	ctx := context.Background()
	now := services.NowISO()

	// 夹具：直接插 3 条孤儿行（没有"造孤儿"的 HTTP 端点，同 E 组口径）。
	for i := 0; i < 3; i++ {
		uid := fmt.Sprintf("orphan-page-%d", i)
		if _, err := f.db.ExecContext(ctx,
			`INSERT OR REPLACE INTO attachments(uid, note_id, filename, filepath,
			                                   mime_type, size, sha256, orphaned_at, created_at)
			 VALUES(?, NULL, ?, ?, 'image/png', 10, ?, ?, ?)`,
			uid, uid+".png", uid+".png", "sha-"+uid, now, now); err != nil {
			check(false, "G 组夹具：插入孤儿行", err.Error())
			return
		}
	}

	// G1 limit=2 → items 截断、truncated=true、count 仍是全量
	r2, err := fget(f, "/api/attachments/orphans?limit=2")
	q2 := orphanQueueOf(bodyOf(r2))
	check(err == nil && statusOf(r2) == 200 && q2 != nil &&
		len(itemsOf(q2)) == 2 && q2.Data.Truncated && q2.Data.Count >= 3,
		"G1 ?limit=2 → items 截断为 2、truncated=true、count 为全量",
		fmt.Sprintf("status=%d items=%d truncated=%v count=%d", statusOf(r2),
			len(itemsOf(q2)), q2 != nil && q2.Data.Truncated, countOf(q2)))

	// G2 count / totalBytes 必须与 limit 无关（否则"预计释放空间"会被分页带偏）
	rAll, err := fget(f, "/api/attachments/orphans?limit=200")
	qAll := orphanQueueOf(bodyOf(rAll))
	check(err == nil && qAll != nil && countOf(qAll) == countOf(q2) &&
		bytesOf(qAll) == bytesOf(q2) && !qAll.Data.Truncated,
		"G2 count / totalBytes 与 limit 无关（全量聚合）",
		fmt.Sprintf("count(%d,%d) bytes(%d,%d) trunc200=%v",
			countOf(q2), countOf(qAll), bytesOf(q2), bytesOf(qAll),
			qAll != nil && qAll.Data.Truncated))

	// G3 limit=201 → 400（3.3 硬上限 200）
	rBad, err := fget(f, "/api/attachments/orphans?limit=201")
	check(err == nil && statusOf(rBad) == 400, "G3 limit=201 → 400（3.3 硬上限 200）",
		fmt.Sprintf("status=%d", statusOf(rBad)))

	// 收尾：清掉夹具，不污染后续（本组是最后一组，仍显式清理以保持一致）
	_, _ = do(f.c, http.MethodDelete, f.base+"/api/attachments/orphans", "", f.tok)
}

func fputRaw(f *fixture, path, body string) (*resp, error) {
	req, err := http.NewRequest(http.MethodPut, f.base+path, bytes.NewBufferString(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Cookie", "auth_token="+f.tok)
	req.Header.Set("X-Notes-Client", "1")
	return send(f.c, req)
}

// ── 小工具 ────────────────────────────────────────────────────────────

func trim(b []byte) string {
	s := string(b)
	if len(s) > 160 {
		return s[:160] + "…"
	}
	return s
}

func mimeOf(a *attDTO) string {
	if a == nil {
		return "<nil>"
	}
	return a.MimeType
}

func uidOf(a *attDTO) string {
	if a == nil {
		return "<nil>"
	}
	return a.UID
}

func shaOf(a *attDTO) string {
	if a == nil {
		return "<nil>"
	}
	return a.Sha256
}

func lenOf(l *attList) int {
	if l == nil {
		return -1
	}
	return len(l.Data)
}

func itemsOf(q *orphanQueue) []*attDTO {
	if q == nil {
		return nil
	}
	return q.Data.Items
}

func countOf(q *orphanQueue) int {
	if q == nil {
		return -1
	}
	return q.Data.Count
}

func bytesOf(q *orphanQueue) int64 {
	if q == nil {
		return -1
	}
	return q.Data.TotalBytes
}

func markedOf(p *services.PurgeResult) int {
	if p == nil {
		return -1
	}
	return p.Marked
}

func deletedOf(p *services.PurgeResult) int {
	if p == nil {
		return -1
	}
	return p.Deleted
}

// bodyOf 让"请求本身失败（r 为 nil）"时也能安全取 body。
//
// 断言的参数在调用前求值，直接写 r.Body 会在网络异常时 panic 而不是打印一条 ✗
// —— panic 会把整个验证程序带走，剩下几百条断言一条都跑不到。
func bodyOf(r *resp) []byte {
	if r == nil {
		return nil
	}
	return r.Body
}

// headerOf 取响应头；nil 响应返回 ""（断言的失败信息里也要能安全调用它）。
func headerOf(r *resp, k string) string {
	if r == nil {
		return ""
	}
	return r.Header.Get(k)
}

// extractUID 从正文里抽出 /api/attachments/<uid>/content 的 uid。
func extractUID(s string) string {
	const p = "/api/attachments/"
	i := strings.Index(s, p)
	if i < 0 {
		return ""
	}
	rest := s[i+len(p):]
	j := strings.Index(rest, "/content")
	if j < 0 {
		return ""
	}
	return rest[:j]
}
