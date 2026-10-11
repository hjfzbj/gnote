// Package util 放跨层复用的小工具：MIME 统一判定（5.10.1）与磁盘余量查询（5.10.3）。
//
// 单独成包的原因：这两件事都被**多处**调用且必须口径一致 ——
// MIME 判定被上传（5.10.3）、导入下载（5.11.3.1）、data: URI（5.11.3.2）共用；
// 磁盘余量被上传预检（5.10.3）与备份复制（5.12.2）共用。放进 services 会让
// 将来的导入 / 备份包反向依赖 services，形成环。
package util

import (
	"mime"
	"net/http"
	"strings"
)

// 上传白名单（5.10.1）。
//
// **不接受通配**：`image/*` 会覆盖 `image/svg+xml`，而 SVG 可内嵌 `<script>`，
// 同源下可读取全部笔记，构成存储型 XSS。故显式枚举，mime → 落盘扩展名。
var mimeWhitelist = map[string]string{
	"image/png":       "png",
	"image/jpeg":      "jpg",
	"image/gif":       "gif",
	"image/webp":      "webp",
	"image/avif":      "avif",
	"application/pdf": "pdf",
	"text/plain":      "txt",
}

// AllowedMIME 判定嗅探结果是否在白名单内（5.10.1）。
func AllowedMIME(m string) bool {
	_, ok := mimeWhitelist[m]
	return ok
}

// ExtForMIME 返回该 MIME 对应的落盘扩展名（不含点）。
//
// 落盘文件名用附件 uid + 这里返回的扩展名，**不用用户文件名**（5.10：避免路径
// 穿越与重名）。扩展名只由服务端判定的 MIME 决定，与客户端传来的任何东西无关。
func ExtForMIME(m string) string {
	if ext, ok := mimeWhitelist[m]; ok {
		return ext
	}
	return "bin"
}

// SniffMIME 判定一段数据的 MIME（5.10.1 的**唯一**判定入口）。
//
// 全项目只准调用这一个函数，**不得直接调 net/http.DetectContentType**：
// 后者不识别 AVIF（返回 application/octet-stream），直接调用会把白名单内的
// image/avif 全部误拒。本函数在其之上补一段 AVIF 识别。
//
// 入参应当是文件**头部**（上传时取前 512 字节）；不足 512 字节的文件传实际长度即可，
// 传空切片返回 application/octet-stream（未知类型，必然被白名单拒绝）。
func SniffMIME(head []byte) string {
	if isAVIF(head) {
		return "image/avif"
	}
	raw := http.DetectContentType(head)
	// DetectContentType 对文本类会带上 "; charset=utf-8" 之类的参数
	// （例如 text/plain; charset=utf-8），白名单比对必须先把参数剥掉，
	// 否则白名单里的 text/plain 永远匹配不上 —— 表现是"纯文本上传全部被拒"。
	m, _, err := mime.ParseMediaType(raw)
	if err != nil {
		m = raw
		if i := strings.IndexByte(raw, ';'); i >= 0 {
			m = strings.TrimSpace(raw[:i])
		}
	}
	// 【审查修正 M2.8-D2｜WebP 兜底识别】5.10.1 把 image/webp 列进白名单，
	// 但只写了 AVIF 的补充识别。net/http.DetectContentType 是否识别 WebP 取决于
	// Go 版本的内置嗅探表，**方案书没有把它写死**，于是"WebP 能不能上传"变成了
	// 一个随工具链版本漂移的行为 —— 白名单里列的格式被拒，是功能性缺陷而非安全加固。
	// 这里补一段**仅在 DetectContentType 判不出（octet-stream）时**才生效的
	// RIFF/WEBP 识别：签名 RIFF????WEBPVP 是 WebP 独有的、无歧义的，
	// 不会把其它格式误判进来。方案书 5.10.1 已同步补记这条兜底。
	if m == "application/octet-stream" && isWebP(head) {
		return "image/webp"
	}
	return m
}

// isWebP 按 RIFF 容器 + "WEBPVP" 标识判定 WebP（见 SniffMIME 的 M2.8-D2）。
func isWebP(head []byte) bool {
	return len(head) >= 16 &&
		string(head[0:4]) == "RIFF" && string(head[8:12]) == "WEBP" &&
		(string(head[12:16]) == "VP8 " || string(head[12:16]) == "VP8L" ||
			string(head[12:16]) == "VP8X")
}

// isAVIF 按 ISO BMFF 的 ftyp box 判定 AVIF（5.10.1 写死的规则）。
//
// 盒结构：[size:4][type:4 == "ftyp"][major brand:4][minor version:4][compatible brands:4*]
// 判定：major brand ∈ {avif, avis}，或兼容 brand 列表含 avif / mif1。
func isAVIF(head []byte) bool {
	if len(head) < 12 || string(head[4:8]) != "ftyp" {
		return false
	}
	switch string(head[8:12]) {
	case "avif", "avis":
		return true
	}
	// 兼容 brand 列表从偏移 16 起，每项 4 字节，直到头部结束。
	for i := 16; i+4 <= len(head); i += 4 {
		switch string(head[i : i+4]) {
		case "avif", "mif1":
			return true
		}
	}
	return false
}
