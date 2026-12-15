package services

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"
	"sync"
	"syscall"
	"time"

	"notes/internal/util"
)

// 正文资源的下载 / 解码 / 落盘（5.11.3）。
//
// **SSRF 是本文件第一优先级**：导入会拿着用户正文里的 URL 去发请求，这是全系统
// 唯一一处"服务端主动访问用户可控地址"的地方。个人部署的笔记软件往往跑在家用
// NAS 或内网里，`http://192.168.1.1/...`、`http://169.254.169.254/latest/meta-data/`
// 这类请求一旦放行就是完整的 SSRF。

const (
	// maxRedirects 最多 3 跳（5.11.3.1）。
	maxRedirects = 3
	// downloadTimeout 整体 15 s；连接 5 s 由 safeDial 单独控制。
	downloadTimeout = 15 * time.Second
	// maxDataURIBytes data: URI 上限 10 MB（5.11.3.2）。
	maxDataURIBytes = 10 << 20
	// assetWorkers 全局并发信号量（5.11.3.1）。
	assetWorkers = 8
)

// assetUA 是下载用的 User-Agent。
//
// 不带本系统 Cookie 是硬要求：5.11.3.1 明确"不携带本系统 Cookie"，
// 否则一个指向本站的 URL 会带着用户自己的会话去请求，鉴权外的资源也能被拖走。
const assetUA = "Mozilla/5.0 (compatible; notes-importer/1.0)"

// errBlockedHost 表示命中 SSRF 黑名单。保留原链接并记入报告，不重试。
var errBlockedHost = errors.New("目标地址不在允许的公网范围内")

// ── SSRF 防护 ────────────────────────────────────────────────────────

// isBlockedIP 判定 IP 是否属于必须拒绝的网段（5.11.3.1）。
func isBlockedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if ip.IsLoopback() || ip.IsUnspecified() || !ip.IsGlobalUnicast() {
		return true
	}
	if v4 := ip.To4(); v4 != nil {
		switch {
		case v4[0] == 10:
			return true // 10/8
		case v4[0] == 172 && v4[1] >= 16 && v4[1] <= 31:
			return true // 172.16/12
		case v4[0] == 192 && v4[1] == 168:
			return true // 192.168/16
		case v4[0] == 169 && v4[1] == 254:
			return true // 169.254/16，含 169.254.169.254 元数据地址
		case v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127:
			return true // 100.64/10，运营商级 NAT
		case v4[0] >= 224:
			return true // 组播 / 保留
		}
		return false
	}
	// IPv6：链路本地 fe80::/10、唯一本地 fc00::/7
	if ip[0] == 0xfe && (ip[1]&0xc0) == 0x80 {
		return true
	}
	if (ip[0] & 0xfe) == 0xfc {
		return true
	}
	return false
}

// checkURL 校验 URL 的 scheme 与端口（5.11.3.1 的 scheme 白名单）。
//
// **每一跳都要重新校验**：只在首跳校验的话，`http://evil → file:///etc/passwd`
// 这类重定向就能绕过。
func checkURL(u *url.URL) error {
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
	default:
		return fmt.Errorf("不允许的协议: %s", u.Scheme)
	}
	port := u.Port()
	if port != "" && port != "80" && port != "443" {
		return fmt.Errorf("不允许的端口: %s", port)
	}
	return nil
}

// safeDial 是带 SSRF 校验的拨号器。
//
// 两道校验缺一不可：
//  1. 拨号**前**解析 DNS 并逐个拒绝 —— 让绝大多数恶意请求在建立连接前就失败；
//  2. 拨号**后**用 Control 钩子复验对端 IP —— 防 DNS rebinding：
//     校验时解析到的 IP 与真正连接时的 IP 可能不是同一个。
func safeDial(ctx context.Context, network, addr string) (net.Conn, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, errBlockedHost
	}
	if ip := net.ParseIP(host); ip != nil {
		if isBlockedIP(ip) {
			return nil, errBlockedHost
		}
	} else {
		ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil {
			return nil, fmt.Errorf("解析 %s 失败: %w", host, err)
		}
		if len(ips) == 0 {
			return nil, errBlockedHost
		}
		for _, ia := range ips {
			if isBlockedIP(ia.IP) {
				return nil, errBlockedHost
			}
		}
	}
	d := &net.Dialer{Timeout: 5 * time.Second, Control: controlCheckIP}
	return d.DialContext(ctx, network, addr)
}

// controlCheckIP 在连接建立后复验对端 IP（防 DNS rebinding）。
func controlCheckIP(network, address string, c syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return errBlockedHost
	}
	ip := net.ParseIP(host)
	if isBlockedIP(ip) {
		return errBlockedHost
	}
	return nil
}

// importHTTPClient 是下载专用客户端。
//
// **必须 Proxy: nil**：一旦走了代理，请求的实际目标变成代理服务器，
// 上面所有的 IP 校验就全都落空了。个人部署场景不需要代理。
var importHTTPClient = &http.Client{
	Transport: &http.Transport{
		DialContext:         safeDial,
		Proxy:               nil,
		TLSHandshakeTimeout: 5 * time.Second,
	},
	Timeout: downloadTimeout,
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= maxRedirects {
			return errors.New("重定向超过 3 跳")
		}
		return checkURL(req.URL)
	},
}

// ── 外链下载（5.11.3.1）──────────────────────────────────────────────

// fetchExternal 下载一个外链到临时文件，返回临时路径与实际字节数。
//
// 类型校验在**落盘后**由魔数判定（必须先有字节才能判），但超过 50 MB 会在
// 边下载边计数时立即中止，不会把 1 GB 的文件写完。
func fetchExternal(ctx context.Context, tmpDir, rawURL, referer string) (string, int64, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", 0, fmt.Errorf("URL 解析失败")
	}
	if err := checkURL(u); err != nil {
		return "", 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", 0, err
	}
	req.Header.Set("User-Agent", assetUA)
	if referer != "" {
		req.Header.Set("Referer", referer)
	}
	resp, err := importHTTPClient.Do(req)
	if err != nil {
		return "", 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return "", 0, fmt.Errorf("HTTP %d（资源需要登录）", resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		return "", 0, fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	f, err := os.CreateTemp(tmpDir, "dl-")
	if err != nil {
		return "", 0, err
	}
	tmp := f.Name()
	// 读 max+1：读满即超限，立即中止并删除半成品。
	written, cerr := io.CopyN(f, resp.Body, MaxUploadBytes+1)
	if cerr != nil && cerr != io.EOF {
		_ = f.Close()
		_ = os.Remove(tmp)
		return "", 0, cerr
	}
	if written > MaxUploadBytes {
		_ = f.Close()
		_ = os.Remove(tmp)
		return "", 0, fmt.Errorf("资源超过 %d MB", MaxUploadBytes>>20)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return "", 0, err
	}
	// 魔数校验：与声明的 Content-Type 无关，一律以实际字节为准。
	if err := sniffFileAllowed(tmp); err != nil {
		_ = os.Remove(tmp)
		return "", 0, err
	}
	return tmp, written, nil
}

// sniffFileAllowed 读前 512 字节做魔数判定，不在白名单则返回错误。
func sniffFileAllowed(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	head := make([]byte, 512)
	n, err := io.ReadFull(f, head)
	if err != nil && err != io.ErrUnexpectedEOF && err != io.EOF {
		return err
	}
	if n == 0 {
		return fmt.Errorf("空文件")
	}
	mime := util.SniffMIME(head[:n])
	if !util.AllowedMIME(mime) {
		return fmt.Errorf("不支持的类型: %s", mime)
	}
	return nil
}

// ── data: URI 解码（5.11.3.2）────────────────────────────────────────

// decodeDataURI 解码 `data:<mime>;base64,<payload>` 或 URL 编码形式。
//
// 上限 10 MB：正文里塞一个 100 MB 的 base64 图片是常见的事，解码它会在导入时
// 打爆内存。超限保留原样（报告里记为失败）。
func decodeDataURI(tmpDir, raw string) (string, int64, error) {
	rest := strings.TrimPrefix(raw, "data:")
	comma := strings.Index(rest, ",")
	if comma < 0 {
		return "", 0, errors.New("data URI 缺少分隔符")
	}
	meta := rest[:comma]
	payload := rest[comma+1:]
	if !strings.Contains(meta, "base64") {
		// 非 base64 的 data URI：按 percent-decoding 处理
		u, err := url.PathUnescape(payload)
		if err != nil {
			return "", 0, errors.New("data URI 解码失败")
		}
		return writeTemp(tmpDir, []byte(u))
	}
	// 允许被 percent-encode 过的 base64 体
	if strings.Contains(payload, "%") {
		var err error
		payload, err = url.PathUnescape(payload)
		if err != nil {
			return "", 0, errors.New("data URI 解码失败")
		}
	}
	raw2, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		raw2, err = base64.RawStdEncoding.DecodeString(payload)
		if err != nil {
			return "", 0, errors.New("data URI base64 解码失败")
		}
	}
	if int64(len(raw2)) > maxDataURIBytes {
		return "", 0, fmt.Errorf("data URI 超过 %d MB", maxDataURIBytes>>20)
	}
	return writeTemp(tmpDir, raw2)
}

func writeTemp(tmpDir string, body []byte) (string, int64, error) {
	f, err := os.CreateTemp(tmpDir, "du-")
	if err != nil {
		return "", 0, err
	}
	tmp := f.Name()
	if _, err := f.Write(body); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return "", 0, err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return "", 0, err
	}
	// 声明的 MIME 只是提示：**以魔数为准**；仍不符白名单则保留原样。
	if err := sniffFileAllowed(tmp); err != nil {
		_ = os.Remove(tmp)
		return "", 0, err
	}
	return tmp, int64(len(body)), nil
}

// ── 并发下载编排 ─────────────────────────────────────────────────────

// assetResult 是一个资源的下载结果。
type assetResult struct {
	Key  string // 去重键（原始 URL / data URI 前 64 字符）
	Path string // 临时文件路径
	Size int64
	Err  error
}

// downloadAll 并发下载一批外链 / data URI，带全局信号量与去重。
func downloadAll(ctx context.Context, tmpDir string, urls []string) map[string]assetResult {
	out := map[string]assetResult{}
	var mu sync.Mutex
	sem := make(chan struct{}, assetWorkers)
	var wg sync.WaitGroup

	// 去重：同一 URL 只下一次（5.11.3.1）。
	seen := map[string]bool{}
	uniq := make([]string, 0, len(urls))
	for _, u := range urls {
		key := dedupKey(u)
		if seen[key] {
			continue
		}
		seen[key] = true
		uniq = append(uniq, u)
	}

	for _, u := range uniq {
		wg.Add(1)
		go func(raw string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			var path string
			var size int64
			var err error
			if strings.HasPrefix(raw, "data:") {
				path, size, err = decodeDataURI(tmpDir, raw)
			} else {
				path, size, err = fetchExternal(ctx, tmpDir, raw, "")
			}
			mu.Lock()
			out[raw] = assetResult{Key: dedupKey(raw), Path: path, Size: size, Err: err}
			mu.Unlock()
		}(u)
	}
	wg.Wait()
	return out
}

// dedupKey 是下载去重键（B10）。
//
// 旧实现取 URL / data URI 前 64 字符。data URI 的形态是
// `data:image/png;base64,<payload>` —— 同类型图片的前 64 字符完全相同，于是
// 一批 data URI 会被误判成同一张：只解码第一张，其余在 `got` 里查不到，
// 落盘阶段报「读取解码结果失败」，正文改写失败。
//
// 改为整串 SHA-256：长度固定、无前缀碰撞，也不让 map key 膨胀到几十 MB。
func dedupKey(u string) string {
	sum := sha256.Sum256([]byte(u))
	return hex.EncodeToString(sum[:])
}

// ── 相对路径解析（5.11.3.3）──────────────────────────────────────────

// resolveRelative 以 md 文件在包内的目录为基准解析相对路径。
//
// **先拼接、再规范化、最后判断是否越出包内目录**（防目录穿越）。
//
// 判定顺序不能颠倒：先单独 `Clean(rel)` 再判 `..` 前缀，会把
// `notes/a.md` 里的 `../attachments/x.png` 也拒掉 —— 而它拼接后是
// `attachments/x.png`，**根本没越出包内**。5.11.1 的 portable 模式正是把
// 附件链接写成 `../attachments/<uid>.<ext>`，且该节明文写了"导入侧无需改动：
// 5.11.3.3 的附件路径解析已覆盖 `../` 形态"。照字面实现 5.11.3.3 的
// "路径含 `..` 的一律拒绝"，会让**本系统自己导出的 portable 包回不了导**
// （图片全部退化成"包内未找到"），与 5.11.1 直接冲突。
//
// 行业通行做法（OWASP Path Traversal 防护）也是"join 后校验是否仍在基目录内"，
// 而不是禁止 `..` 这个字符序列 —— 后者既会误伤合法相对路径，又挡不住
// 符号链接等其它逃逸手段。
func resolveRelative(baseDir, rel string) (string, error) {
	rel = strings.TrimSpace(rel)
	if rel == "" {
		return "", errors.New("空路径")
	}
	if strings.Contains(rel, "\\") {
		rel = strings.ReplaceAll(rel, "\\", "/")
	}
	if rel == "/" || strings.HasPrefix(rel, "/") {
		return "", errors.New("路径不允许越出包内目录")
	}
	var joined string
	if baseDir == "" || baseDir == "." {
		joined = rel
	} else {
		joined = baseDir + "/" + rel
	}
	clean := path.Clean(joined)
	// 规范化后仍以 `..` 开头 = 真实逃逸出包内目录 → 拒绝。
	if clean == ".." || strings.HasPrefix(clean, "../") || clean == "/" {
		return "", errors.New("路径不允许越出包内目录")
	}
	return clean, nil
}

// baseName 取文件名部分，用于附件的展示名。
func baseName(p string) string {
	i := strings.LastIndex(p, "/")
	if i >= 0 {
		return p[i+1:]
	}
	return p
}
