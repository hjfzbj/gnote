package services

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// 第三方语法的导入期转换（5.11.6）。
//
// 这些转换**只在导入时执行一次**，转换后库内正文为纯 GFM。
// `cleanup=off` 是**降级模式不是等价模式**：它会把 [[wiki]]、行内 #tag、%%注释%%
// 原样写进 notes.content，使库内正文不再保证纯 GFM，故报告必须显式警告。

// ── Frontmatter ──────────────────────────────────────────────────────

// frontmatter 是剥离出来的 Frontmatter 解析结果。
type frontmatter struct {
	Title    string
	Aliases  []string
	Tags     []string
	Icon     string
	Custom   map[string]string
	RawBlock string // 原始整段（含 ---），用于报告与调试
}

var fmBlockRe = regexp.MustCompile(`(?s)\A---\r?\n(.*?)\r?\n---[ \t]*\r?\n?`)

// splitFrontmatter 剥离正文开头的 YAML Frontmatter。
//
// **不引入 YAML 依赖**：方案书 5.11.3.4 明确"不引入新依赖"，而 Frontmatter 在本
// 系统里只需要覆盖 Obsidian / Typora / Joplin 导出的**扁平**形态
// （`key: value` 与 `[a, b]` / 逐行 `- a` 列表）。引入 gopkg.in/yaml.v3 会为
// 一个几十行的解析器拉进一整个依赖树，且要联网 tidy —— 收益远不抵成本。
// 不支持的形态（嵌套 map、锚点）按**未知键原样收进 metadata.custom**，不报错、
// 不丢数据，这与"导入期尽力而为"的定位一致。
func splitFrontmatter(content string) (fm *frontmatter, rest string) {
	loc := fmBlockRe.FindStringSubmatchIndex(content)
	if loc == nil {
		return nil, content
	}
	block := content[loc[2]:loc[3]]
	// **严格判定：不是 YAML 形态就不当 frontmatter。**
	//
	// 【第四十二轮】fmBlockRe 原来只要求"开头 ---、中间任意、再见 ---"，
	// 于是一篇以 Markdown 分隔线开头的笔记：
	//
	//	---
	//	这是引言
	//	---
	//	# 标题
	//
	// 会被整段当成 frontmatter 剥掉 —— 「这是引言」既没进正文、也没进
	// metadata.custom（那行不匹配 kvRe，在下面的循环里被 continue 丢掉），
	// 是**静默丢正文**。用户口径"正文一个字都不能少"，这属于最不可接受的
	// 失败形态（报告全绿、内容消失）。
	//
	// 行业口径一致：Obsidian / Typora / Jekyll 都在 YAML 解析失败时把整段
	// 当普通正文，原文照留。本系统不引 YAML 依赖，用"形态判定"达成同样的
	// 保守性：宁可多留几行 ---（可渲染成分隔线），也不能吃掉一个字。
	if !looksLikeYAML(block) {
		return nil, content
	}
	rest = content[loc[1]:]
	fm = &frontmatter{RawBlock: content[loc[0]:loc[1]], Custom: map[string]string{}}

	lines := strings.Split(block, "\n")
	key := ""
	for _, ln := range lines {
		trimmed := strings.TrimRight(ln, "\r")
		if strings.TrimSpace(trimmed) == "" {
			continue
		}
		// 列表续行：`  - 值`
		if m := listItemRe.FindStringSubmatch(trimmed); m != nil && key != "" {
			v := unquote(m[1])
			appendFMValue(fm, key, v)
			continue
		}
		m := kvRe.FindStringSubmatch(trimmed)
		if m == nil {
			continue
		}
		key = strings.TrimSpace(m[1])
		val := strings.TrimSpace(m[2])
		if val == "" {
			continue // 值在后续的行列表里
		}
		if strings.HasPrefix(val, "[") {
			for _, v := range splitInlineList(val) {
				appendFMValue(fm, key, v)
			}
			continue
		}
		appendFMValue(fm, key, unquote(val))
	}
	return fm, rest
}

var kvRe = regexp.MustCompile(`^([A-Za-z0-9_\-\.]+)\s*:\s*(.*)$`)
var listItemRe = regexp.MustCompile(`^\s*-\s+(.*)$`)
var fmCommentRe = regexp.MustCompile(`^\s*#`)

// looksLikeYAML 判断 `---` 之间的区块是否真是 YAML 键值形态。
//
// 判定规则（宽松但不含糊）：非空行必须全部落在
//   - `key: value` / `key:`（值在下面的缩进列表里）
//   - 列表项 `- x`
//   - 缩进行（嵌套 map、多行字符串 `|` `>` 的续行）
//   - YAML 注释 `# …`
//
// 且**至少有一行是 `key: value`** —— 只有列表项或只有注释的区块不当
// frontmatter（否则一篇以列表开头的笔记会被吞掉表头）。
//
// 键名限定 `[A-Za-z0-9_\-.]`：中文正文里"注意: 这里"这种行因此不会被误认成
// 键值对，正是我们想要的保守方向。
func looksLikeYAML(block string) bool {
	hasKV := false
	for _, ln := range strings.Split(block, "\n") {
		t := strings.TrimRight(ln, "\r")
		if strings.TrimSpace(t) == "" {
			continue
		}
		if fmCommentRe.MatchString(t) {
			continue
		}
		if t[0] == ' ' || t[0] == '\t' {
			continue
		}
		if kvRe.MatchString(t) {
			hasKV = true
			continue
		}
		return false
	}
	return hasKV
}

func appendFMValue(fm *frontmatter, key, v string) {
	if v == "" {
		return
	}
	switch strings.ToLower(key) {
	case "title":
		if fm.Title == "" {
			fm.Title = v
		}
	case "aliases", "alias":
		fm.Aliases = append(fm.Aliases, v)
	case "tags", "tag":
		// 空格分隔的形态（Obsidian 的 `tags: 读书 待整理`）一并支持。
		fm.Tags = append(fm.Tags, splitSpacedTags(v)...)
	case "icon":
		if fm.Icon == "" {
			fm.Icon = v
		}
	default:
		fm.Custom[key] = v
	}
}

func splitInlineList(s string) []string {
	s = strings.TrimPrefix(strings.TrimSpace(s), "[")
	s = strings.TrimSuffix(s, "]")
	out := []string{}
	for _, part := range strings.Split(s, ",") {
		v := unquote(strings.TrimSpace(part))
		if v != "" {
			out = append(out, v)
		}
	}
	return out
}

// splitSpacedTags 处理 `tags: 读书 待整理` 这类空格分隔形态。
//
// 只在这一处按空格切：**行内** `#tag` 提取绝不能这么做，否则会把正文里的
// 正常中文句子切成一堆标签。
func splitSpacedTags(s string) []string {
	out := []string{}
	for _, part := range strings.FieldsFunc(s, func(r rune) bool {
		return r == ' ' || r == '\t' || r == ','
	}) {
		v := strings.TrimPrefix(strings.TrimSpace(part), "#")
		if v != "" {
			out = append(out, v)
		}
	}
	return out
}

func unquote(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 {
		if s[0] == '"' && s[len(s)-1] == '"' {
			return s[1 : len(s)-1]
		}
		if s[0] == '\'' && s[len(s)-1] == '\'' {
			return s[1 : len(s)-1]
		}
	}
	return s
}

// ── Wiki 链接与嵌入（5.11.6）─────────────────────────────────────────

var (
	// 形如 ![[x]]、![[x|显示]]、![[x#^块id]]
	embedRe = regexp.MustCompile(`!\[\[([^\]\n|#]+)(?:#\^?[^\]\n|]*)?(?:\|([^\]\n]*))?\]\]`)
	// 形如 [[x]]、[[x|显示]]、[[x#标题]]
	//
	// **不能用 `(?<!!)` 排除嵌入**：Go 的 RE2 不支持后向断言，编译会直接失败。
	// 也不需要 —— 嵌入在上一趟已被全部改写掉（转成 ![]( ) 或 [[x]]），
	// 走到这里时正文里已不存在 `![[`。
	wikiRe = regexp.MustCompile(`\[\[([^\]\n|#]+)(?:#[^\]\n|]*)?(?:\|([^\]\n]*))?\]\]`)
)

// embedExts 判定 `![[x]]` 里的 x 是不是**文件**而不是笔记名。
var embedExts = map[string]bool{
	"png": true, "jpg": true, "jpeg": true, "gif": true, "webp": true,
	"avif": true, "svg": true, "bmp": true, "ico": true, "tiff": true,
	"pdf": true, "txt": true, "md": false, "zip": true, "mp4": true,
	"mp3": true, "doc": true, "docx": true, "xls": true, "xlsx": true,
	"ppt": true, "pptx": true,
}

// convertWiki 处理 [[wiki]] 与 ![[嵌入]]。
//
// 返回值 usedWiki 表示本文件里出现过 wiki 语法（用于 cleanup=off 的告警计数）。
func convertWiki(content string, uidByTitle map[string]string, cleanup bool) (string, int) {
	if !cleanup {
		return content, 0
	}
	if !strings.Contains(content, "[[") {
		return content, 0
	}
	scan := stripCode(content)
	used := 0

	// ① 嵌入：`![[image.png]]` → `![image.png](image.png)`（交给 5.11.3.3 按相对路径导入）；
	//    `![[笔记名]]` / `![[笔记名#^块id]]` → 降级为 `[[笔记名]]` 的链接形态
	//    （块级引用不在支持范围内，见 14.2）。
	var out strings.Builder
	last := 0
	for _, m := range embedRe.FindAllStringSubmatchIndex(scan, -1) {
		target := scan[m[2]:m[3]]
		used++
		out.WriteString(content[last:m[0]])
		if isFileEmbed(target) {
			out.WriteString("![" + target + "](" + target + ")")
		} else {
			// 块引用 `![[笔记名#^块id]]` 必须**降级为 `[[笔记名]]`**（5.11.6 表格第 4 行）：
			// 块级引用不在支持范围内，但**笔记级链接仍然成立**。若把 `#^块id` 一起留着，
			// 后续 wiki 查找会用 "笔记名#^块id" 去匹配标题，必然落空 → 退化成纯文本
			// `笔记名#^块id`，用户看到的是一句带着乱码尾巴的死文本，而不是一个可点的链接。
			out.WriteString("[[" + stripBlockRef(target) + "]]")
		}
		last = m[1]
	}
	out.WriteString(content[last:])
	content = out.String()
	scan = stripCode(content)

	// ② 普通 wiki 链接：命中则转 [标题](/note/<uid>)，未命中转**纯文本**
	//    （不产生悬空链接 —— 悬空链接会在反链面板里显示成一条永远点不开的记录）。
	var out2 strings.Builder
	last = 0
	for _, m := range wikiRe.FindAllStringSubmatchIndex(scan, -1) {
		target := strings.TrimSpace(scan[m[2]:m[3]])
		display := ""
		if m[4] >= 0 {
			display = scan[m[4]:m[5]]
		}
		out2.WriteString(content[last:m[0]])
		if uid, ok := uidByTitle[target]; ok {
			text := display
			if text == "" {
				text = target
			}
			out2.WriteString("[" + text + "](/note/" + uid + ")")
		} else {
			text := display
			if text == "" {
				text = target
			}
			out2.WriteString(text) // 未命中 → 纯文本
		}
		last = m[1]
	}
	out2.WriteString(content[last:])
	return out2.String(), used
}

// stripBlockRef 去掉 wiki 目标里的 `#^块id` / `#标题` 部分，只留笔记名。
//
// 本系统不支持块级引用与标题锚点（14.2 / 5.11.6），降级到笔记级是唯一有意义的落点。
func stripBlockRef(target string) string {
	if i := strings.Index(target, "#"); i >= 0 {
		return strings.TrimSpace(target[:i])
	}
	return strings.TrimSpace(target)
}

func isFileEmbed(target string) bool {
	i := strings.LastIndex(target, ".")
	if i < 0 || i == len(target)-1 {
		return false
	}
	return embedExts[strings.ToLower(target[i+1:])]
}

// ── 行内 #tag（5.11.6）───────────────────────────────────────────────

// collectInlineTags 收集正文里的行内 `#tag`（**正文一个字都不改**）。
//
// 【第四十二轮反转】原实现（`extractInlineTags`）把命中的 token **从正文里删掉**
// 再建标签，理由是"本系统标签是元数据，留在正文会影响渲染"。代价被实测出来了：
// 一份中文技术文档里的 `#1：原实现…`、`#17/`、`#3）` 与标签语法同形，一次性
// 建了 34 个垃圾标签，而且表格里的编号引用**直接从正文消失** —— 用户看到的是
// "取字"，不是"样式没对上"。
//
// 新口径：识别可以，改正文不行。标签建起来，正文原样留着。这也与行业做法一致
// （Obsidian Importer 的能力叫 "move inline tags to **properties**" —— 动作是
// 搬运元数据，而不是拿正文做筹码）。残留的 `#读书` 在正文里渲染成普通文本，
// 是可接受的代价；丢字不可接受。
//
// 注：识别范围仍然严格（见下方 isTagBoundary / validTagName 的注释），
// `[章节](#章节)` 这类锚点不会被当成标签。
func collectInlineTags(content string) []string {
	scan := stripCode(content)
	if !strings.Contains(scan, "#") {
		return nil
	}
	rs := []rune(scan)
	seen := map[string]bool{}
	var tags []string

	for k := 0; k < len(rs); k++ {
		if rs[k] != '#' {
			continue
		}
		// 必须位于行首或前一个字符是空白 / 全角起首标点。
		//
		// **半角 `(` 与 `[` 绝不能放进允许集** —— 它们正好是 `](` 的括回字符，
		// 放进来的话 `[章节](#章节)` 这类**锚点链接**会被当成行内标签。
		// 只保留全角 `（` `“`，它们对应中文行文里的 `（#读书）` 这类写法。
		if k > 0 && !isTagBoundary(rs[k-1]) {
			continue
		}
		m := k + 1
		for m < len(rs) && isTagRune(rs[m]) {
			m++
		}
		name := string(rs[k+1 : m])
		if !validTagName(name) {
			continue
		}
		// 标题行 `## 标题` / `# 标题` 不是标签：# 后紧跟空白
		if m < len(rs) && (rs[m] == ' ' || rs[m] == '\t') && m == k+1 {
			continue
		}
		if !seen[name] {
			seen[name] = true
			tags = append(tags, name)
		}
		k = m - 1
	}
	return tags
}

// ── 行内 #tag 的识别边界（共用）─────────────────────────────────────
//
// 以下三条约束源自 5.11.6 与第四十一轮实测，改动前请先读注释：
// 它们决定"哪些 # 后面算标签名"，放宽任何一条都会把正文里的普通文字误判成标签。

// isTagBoundary 判断 `#` 的前一个字符是否可以起一个行内标签。
func isTagBoundary(prev rune) bool {
	switch prev {
	case ' ', '\t', '\n', '\r', '（', '“':
		return true
	}
	return false
}

func isTagRune(r rune) bool {
	switch r {
	case ' ', '\t', '\n', '\r', '#', ',', '.', ';', ':', '!', '?',
		'(', ')', '[', ']', '{', '}', '"', '\'', '<', '>', '|', '`', '\\',
		// 【第六十轮】全角标点同样是标签终止符。
		//
		// 半角那套挡得住 `#17/`（斜杠）、`#3）`（半角右括号），却挡不住
		// `#1：原实现`——第四十一轮实测的中文编号引用用的正是**全角冒号**。
		// `：` 不在排除集里，于是 `1：原实现` 被整体扫成一个标签名（含非数字
		// 字符，validTagName 放行）。补上全角标点后，`#1：` 扫到 `：` 即停，
		// 名只剩 `1`，纯数字被 validTagName 拒掉，与注释里的承诺一致。
		//
		// 注意不收 `·`：它是人名里的间隔号（哈利·波特），不是终止符。
		'：', '；', '，', '。', '！', '？', '、', '（', '）', '【', '】',
		'《', '》', '「', '」', '『', '』', '“', '”', '‘', '’', '…':
		return false
	}
	return !unicode.IsSpace(r)
}

// validTagName 要求标签至少含一个非数字字符。
//
// 纯数字 tag（`#2024`）在 Obsidian 里也不合法 —— 它与 Markdown 的其它语法
// （如 issue 引用）难以区分，且标签列表里出现一堆年份对用户没有价值。
func validTagName(s string) bool {
	// 长度按 **rune** 计而不是字节：按字节的话 64 只够 21 个汉字，
	// 会把合法的长中文标签判为非法。
	if s == "" || utf8.RuneCountInString(s) > 64 {
		return false
	}
	for _, r := range s {
		if r >= '0' && r <= '9' {
			continue
		}
		return true
	}
	return false
}

// countWikiSyntax 统计正文里 wiki 语法的出现处数。
//
// 只在 cleanup=off 时用：那种模式下我们**不转换**但必须知道有多少处，
// 否则 5.11.6 要求的"导入报告必须显式警告"永远触发不了 ——
// 转换函数不被调用，计数自然恒为 0。
//
// 按 "[[ 计数：它同时覆盖 [[wiki]] 与 ![[嵌入]]，正是"非 GFM 语法"的处数。
func countWikiSyntax(content string) int {
	scan := stripCode(content)
	return strings.Count(scan, "[[")
}
