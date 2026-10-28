package services

// Word 导出用的 Markdown 解析（**只覆盖导出需要的子集**）。
//
// 为什么不引入 goldmark：本项目当前 go.mod 里没有任何 Markdown 解析器，而导出
// 需要的只是一个**块级骨架 + 行内强调**（标题 / 段落 / 列表 / 引用 / 代码 / 表格 /
// 分割线 + 粗斜删码链图）。引入一个完整的 CommonMark 实现会连带引入十几个传递依赖，
// 而它的渲染目标是 HTML，中间还得再写一层 HTML→OOXML —— 两步都是信息损耗点。
// 反过来直接从 token 走 docx，语义映射是**一对一**的，代码量也更小。
//
// 明确**不支持**（漏掉时不报错，按纯文本降级，用户看到原文而不是空白）：
//   · 数学公式（$...$ / $$...$$）：Word 需要 OMML，降级成原文；
//   · footnotes / 自定义容器：按普通段落处理；
//   · 内嵌 HTML：markdown-it 侧本来就 `html: false`，这里同样不认。

import "strings"

type mdBlockKind int

const (
	mdPara mdBlockKind = iota
	mdHeading
	mdCode
	mdQuote
	mdList
	mdTable
	mdHR
)

// mdBlock 是解析后的一个块。
type mdBlock struct {
	Kind    mdBlockKind
	Level   int        // 标题层级 1–6；列表缩进层级 0–8
	Ordered bool       // 列表是否有序
	Lines   []string   // 段落 / 引用 / 代码 / 列表项的原始行
	Rows    [][]string // 表格行（首行为表头）
}

// parseMarkdownBlocks 把正文切成块。**逐块独立**，不建 AST —— 导出只需要顺序。
func parseMarkdownBlocks(src string) []mdBlock {
	src = strings.ReplaceAll(src, "\r\n", "\n")
	src = strings.ReplaceAll(src, "\r", "\n")
	lines := strings.Split(src, "\n")

	out := make([]mdBlock, 0, len(lines)/3+1)
	for i := 0; i < len(lines); {
		raw := lines[i]
		t := strings.TrimSpace(raw)

		if t == "" {
			i++
			continue
		}

		// ── 围栏代码块 ──────────────────────────────────────────
		if strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") {
			fence := t[:3]
			i++
			code := []string{}
			for i < len(lines) && !strings.HasPrefix(strings.TrimSpace(lines[i]), fence) {
				code = append(code, lines[i])
				i++
			}
			if i < len(lines) {
				i++ // 收尾围栏
			}
			out = append(out, mdBlock{Kind: mdCode, Lines: code})
			continue
		}

		// ── ATX 标题 ───────────────────────────────────────────
		if lvl, text, ok := atxHeading(t); ok {
			out = append(out, mdBlock{Kind: mdHeading, Level: lvl, Lines: []string{text}})
			i++
			continue
		}

		// ── 分割线 ─────────────────────────────────────────────
		if isHR(t) {
			out = append(out, mdBlock{Kind: mdHR})
			i++
			continue
		}

		// ── 表格（GFM）─────────────────────────────────────────
		if strings.HasPrefix(t, "|") && i+1 < len(lines) && isTableSep(strings.TrimSpace(lines[i+1])) {
			rows := [][]string{splitTableRow(t)}
			i += 2
			for i < len(lines) {
				row := strings.TrimSpace(lines[i])
				if !strings.HasPrefix(row, "|") {
					break
				}
				rows = append(rows, splitTableRow(row))
				i++
			}
			out = append(out, mdBlock{Kind: mdTable, Rows: rows})
			continue
		}

		// ── 引用（含 GitHub alerts 的 [!NOTE] 首行）──────────────
		if strings.HasPrefix(t, ">") {
			q := []string{}
			for i < len(lines) {
				qt := strings.TrimSpace(lines[i])
				if !strings.HasPrefix(qt, ">") {
					break
				}
				q = append(q, strings.TrimSpace(strings.TrimPrefix(qt, ">")))
				i++
			}
			out = append(out, mdBlock{Kind: mdQuote, Lines: q})
			continue
		}

		// ── 列表项（每项一块，字符缩进折算层级）──────────────────
		if lv, ordered, text, ok := listItem(raw); ok {
			out = append(out, mdBlock{Kind: mdList, Level: lv, Ordered: ordered, Lines: []string{text}})
			i++
			continue
		}

		// ── 段落：吞到下一个块起始或空行为止 ──────────────────────
		p := []string{}
		for i < len(lines) {
			pt := strings.TrimSpace(lines[i])
			if pt == "" || startsBlock(lines[i]) {
				break
			}
			p = append(p, strings.TrimRight(lines[i], " \t"))
			i++
		}
		if len(p) == 0 { // 兜底：不认识的行也要吞掉，否则死循环
			p = append(p, strings.TrimRight(lines[i], " \t"))
			i++
		}
		out = append(out, mdBlock{Kind: mdPara, Lines: p})
	}
	return out
}

// startsBlock 判断一行是否是某个块的起始（段落收集的停机条件）。
func startsBlock(line string) bool {
	t := strings.TrimSpace(line)
	if strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") {
		return true
	}
	if strings.HasPrefix(t, ">") || strings.HasPrefix(t, "|") {
		return true
	}
	if _, _, ok := atxHeading(t); ok {
		return true
	}
	if isHR(t) {
		return true
	}
	_, _, _, ok := listItem(line)
	return ok
}

// atxHeading 解析 `## 标题`；`#` 后必须是空格，`#hashtag` 不是标题。
func atxHeading(t string) (int, string, bool) {
	n := 0
	for n < len(t) && t[n] == '#' {
		n++
	}
	if n == 0 || n > 6 || n >= len(t) || t[n] != ' ' {
		return 0, "", false
	}
	text := strings.TrimSpace(t[n+1:])
	// 收尾的可选 `###`
	text = strings.TrimSpace(strings.TrimRight(text, "#"))
	return n, text, true
}

func isHR(t string) bool {
	if len(t) < 3 {
		return false
	}
	var ch byte
	cnt := 0
	for i := 0; i < len(t); i++ {
		c := t[i]
		if c == ' ' || c == '\t' {
			continue
		}
		if c != '-' && c != '*' && c != '_' {
			return false
		}
		if ch == 0 {
			ch = c
		} else if c != ch {
			return false
		}
		cnt++
	}
	return cnt >= 3
}

func isTableSep(t string) bool {
	if !strings.Contains(t, "-") {
		return false
	}
	for _, c := range splitTableRow(t) {
		c = strings.TrimSpace(strings.Trim(c, ":"))
		if c == "" {
			// `|---|` 的中间列可能是空的，非法但不致命
			continue
		}
		for i := 0; i < len(c); i++ {
			if c[i] != '-' {
				return false
			}
		}
	}
	return true
}

func splitTableRow(t string) []string {
	t = strings.TrimSpace(t)
	t = strings.TrimPrefix(t, "|")
	t = strings.TrimSuffix(t, "|")
	parts := strings.Split(t, "|")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
		// 单元格里转义的竖线还原
		parts[i] = strings.ReplaceAll(parts[i], `\|`, "|")
	}
	return parts
}

// listItem 解析列表项：返回（层级, 是否有序, 内容, 是否列表项）。
//
// 层级按**前导空格数 / 2** 折算（制表符记一级）—— 与 markdown-it 的
// "每 2 个空格一档"一致；直接数空格当层级会让常见缩进（2/4 空格）差出一级。
func listItem(line string) (int, bool, string, bool) {
	indent := 0
	i := 0
	for i < len(line) {
		if line[i] == ' ' {
			indent++
			i++
			continue
		}
		if line[i] == '\t' {
			indent += 2
			i++
			continue
		}
		break
	}
	rest := line[i:]
	if rest == "" {
		return 0, false, "", false
	}
	level := indent / 2
	if level > 8 {
		level = 8
	}

	// 无序：- * +
	if c := rest[0]; c == '-' || c == '*' || c == '+' {
		if len(rest) > 1 && rest[1] == ' ' {
			return level, false, strings.TrimSpace(rest[2:]), true
		}
		return 0, false, "", false
	}

	// 有序：1. / 1)
	j := 0
	for j < len(rest) && rest[j] >= '0' && rest[j] <= '9' {
		j++
	}
	if j > 0 && j < len(rest) && (rest[j] == '.' || rest[j] == ')') &&
		j+1 < len(rest) && rest[j+1] == ' ' {
		return level, true, strings.TrimSpace(rest[j+2:]), true
	}
	return 0, false, "", false
}

// ── 行内 ─────────────────────────────────────────────────────────────

type inlKind int

const (
	inText inlKind = iota
	inCode
	inLink
	inImage
)

// inl 是行内片段。强调用布尔位承载，可叠加（`**粗 _斜_**`）。
type inl struct {
	Kind   inlKind
	Text   string
	URL    string
	Bold   bool
	Italic bool
	Strike bool
	Mark   bool
}

// parseInline 把一段行内文本切成片段。
//
// 复杂度是 O(n²) 的最坏情形（每次找闭合符都从头 Index），但对象是**单行文本**，
// 且导出是低频操作 —— 换更聪明的算法不值得多 200 行代码。
func parseInline(s string) []inl {
	out := []inl{}
	var buf strings.Builder
	flush := func() {
		if buf.Len() > 0 {
			out = append(out, inl{Kind: inText, Text: buf.String()})
			buf.Reset()
		}
	}

	for i := 0; i < len(s); {
		c := s[i]

		// 反斜杠转义
		if c == '\\' && i+1 < len(s) {
			buf.WriteByte(s[i+1])
			i += 2
			continue
		}

		// 行内代码
		if c == '`' {
			if j := strings.IndexByte(s[i+1:], '`'); j >= 0 {
				flush()
				out = append(out, inl{Kind: inCode, Text: s[i+1 : i+1+j]})
				i += j + 2
				continue
			}
		}

		// 图片 ![alt](url) / 链接 [text](url)
		if c == '!' && i+1 < len(s) && s[i+1] == '[' {
			if label, url, n, ok := parseLinkish(s[i+1:]); ok {
				flush()
				out = append(out, inl{Kind: inImage, Text: label, URL: url})
				i += n + 1
				continue
			}
		}
		if c == '[' {
			if label, url, n, ok := parseLinkish(s[i:]); ok {
				flush()
				out = append(out, inl{Kind: inLink, Text: label, URL: url})
				i += n
				continue
			}
		}

		// 强调：**粗** / __粗__ / ~~删~~ / ==高亮== / *斜* / _斜_
		bold := func(x inl) inl { x.Bold = true; return x }
		strike := func(x inl) inl { x.Strike = true; return x }
		mark := func(x inl) inl { x.Mark = true; return x }
		if next, n, ok := tryEmphasis(s, i, "**", bold); ok {
			flush()
			out = append(out, next...)
			i += n
			continue
		}
		if next, n, ok := tryEmphasis(s, i, "__", bold); ok {
			flush()
			out = append(out, next...)
			i += n
			continue
		}
		if next, n, ok := tryEmphasis(s, i, "~~", strike); ok {
			flush()
			out = append(out, next...)
			i += n
			continue
		}
		if next, n, ok := tryEmphasis(s, i, "==", mark); ok {
			flush()
			out = append(out, next...)
			i += n
			continue
		}
		if c == '*' || c == '_' {
			mark := string(c)
			if j := strings.Index(s[i+1:], mark); j > 0 {
				inner := s[i+1 : i+1+j]
				// `_` 前面是字母数字时很可能是 snake_case，不当作强调
				if c == '_' && i > 0 && isWordByte(s[i-1]) {
					buf.WriteByte(c)
					i++
					continue
				}
				flush()
				for _, sub := range parseInline(inner) {
					sub.Italic = true
					out = append(out, sub)
				}
				i += j + 2
				continue
			}
		}

		buf.WriteByte(c)
		i++
	}
	flush()
	return out
}

// tryEmphasis 处理成对分隔符：命中时返回**已打好标记**的内层片段与总消耗字节数。
//
// 消耗量必须在这里算：内层一旦被结构化，原始长度就丢了。让调用方去反推是这类
// 解析器最常见的错源（少算一个字节就吃掉后面的字符）。
func tryEmphasis(s string, i int, sep string, set func(inl) inl) (out []inl, n int, ok bool) {
	if !strings.HasPrefix(s[i:], sep) {
		return nil, 0, false
	}
	rest := s[i+len(sep):]
	j := strings.Index(rest, sep)
	if j <= 0 {
		return nil, 0, false
	}
	for _, sub := range parseInline(rest[:j]) {
		out = append(out, set(sub))
	}
	return out, j + len(sep)*2, true
}

func isWordByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

// parseLinkish 解析 `[label](url "title")`，返回消费的字节数。
func parseLinkish(s string) (label, url string, n int, ok bool) {
	if len(s) == 0 || s[0] != '[' {
		return "", "", 0, false
	}
	depth := 0
	end := -1
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '[':
			depth++
		case ']':
			depth--
			if depth == 0 {
				end = i
			}
		}
		if end >= 0 {
			break
		}
	}
	if end < 0 || end+1 >= len(s) || s[end+1] != '(' {
		return "", "", 0, false
	}
	close := strings.IndexByte(s[end+2:], ')')
	if close < 0 {
		return "", "", 0, false
	}
	label = s[1:end]
	target := strings.TrimSpace(s[end+2 : end+2+close])
	// 去掉可选的标题："https://x "标题""
	if k := strings.IndexAny(target, " \t"); k > 0 {
		target = target[:k]
	}
	return label, target, end + 3 + close, true
}
