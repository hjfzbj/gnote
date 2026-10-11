package util

import (
	"fmt"
	"strings"
)

// ContentDisposition 生成 5.10 要求的 Content-Disposition 值。
//
// 同时给出两种形式，按 RFC 6266 / RFC 5987 的通行做法：
//
//	filename="ascii-fallback"        —— 给只认 ASCII 的旧客户端
//	filename*=UTF-8''<pct-encoded>   —— 给现代客户端，保留原始文件名
//
// 只写 filename*= 会让部分老浏览器回落到 URL 最后一段（丢掉原始名）；
// 只写 filename= 则中文名全部变成下划线。两个都写是行业标准写法。
func ContentDisposition(kind, filename string) string {
	var ascii strings.Builder
	for _, r := range filename {
		switch {
		case r > 0x7f, r < 0x20, r == 0x7f, r == '"', r == '\\':
			ascii.WriteRune('_')
		default:
			ascii.WriteRune(r)
		}
	}
	fallback := strings.TrimSpace(ascii.String())
	if fallback == "" {
		fallback = "attachment"
	}
	return fmt.Sprintf(`%s; filename="%s"; filename*=UTF-8''%s`,
		kind, fallback, pctEncode(filename))
}

// pctEncode 按 RFC 5987 的 attr-char 规则百分号编码（输入按 UTF-8 字节处理）。
//
// 不用 url.QueryEscape：它把空格编成 `+`，而 RFC 5987 里 `+` 就是加号本身，
// 空格必须是 %20 —— 用错会让文件名里凭空多出加号。
func pctEncode(s string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9':
			b.WriteByte(c)
		case c == '!' || c == '#' || c == '$' || c == '&' || c == '+' || c == '-' ||
			c == '.' || c == '^' || c == '_' || c == '`' || c == '|' || c == '~':
			b.WriteByte(c)
		default:
			b.WriteByte('%')
			b.WriteByte(hex[c>>4])
			b.WriteByte(hex[c&0x0f])
		}
	}
	return b.String()
}
