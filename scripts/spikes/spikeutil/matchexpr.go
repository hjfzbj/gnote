package spikeutil

import (
	"strings"

	"notes/internal/db/bigram"
)

// ⚠️ 本文件是 **M0 烟囱的一次性实现**，其中第 7 条是 **M0 修正前的旧写法，已作废**。
//
// 生产实现是 `internal/services/searchService.go` 的 `BuildMatchExpr`，
// 它按 5.4.4 的【M0 实测修正】把引号短语在 Go 侧展开为相邻 bigram 的 AND；
// 而本文件仍把短语原样交给 FTS5 原生短语查询 —— 该写法在 CJK 上会退化为 AND
// （实测 `"笔记软件"` 与 `"软件笔记"` 都命中第 1 名，见 5.4.4）。
//
// 保留旧写法的唯一理由：`cjk-recall` 是 M0 的一次性烟囱（15.3 / 2.4），
// 将来升级 SQLite 驱动时要能**原样重跑**并复现 20/20。它的 20 组用例**不含引号短语**，
// 因此两种写法结果相同，保留不影响 M0 结论。
//
// **严禁把本文件复制到生产代码**（M1.2 已完成生产实现，照抄会把修正退回原样）。

// BuildMatchExpr 把用户输入的查询串改写成 FTS5 MATCH 表达式。
//
// 规则逐条对应 **5.4.4**（顺序不可调换，尤其第 0 条必须在第 1 条之前）：
//
//  0. 引号检测：成对的 "..." 整体摘出交给 FTS5 原生短语查询（第 7 条）；
//     不成对的孤立引号当普通标点丢弃，**不得原样传给 FTS5**（否则是非法语法 → 400）。
//  1. 剩余部分切成**交替的 ASCII 段与 CJK 段**（CJK 判定与 5.4.1 一致）。
//  2. CJK 段长度 = 1：直接用该字作 token。
//  3. CJK 段长度 = 2：直接用该 2 字 bigram，保持 AND（单 token，AND/OR 等价）。
//  4. CJK 段长度 ≥ 3：生成全部 bigram，用 **OR** 组合成 (b1 OR b2 OR ...)。
//  5. ASCII 段：按 unicode61 规则切词（只留 [A-Za-z0-9] 连续序列），词间保持 AND。
//  6. 各组之间用 AND 连接：(笔记 OR 记软 OR 软件) AND go。
//  7. 双引号短语交 FTS5 原生短语查询，不参与 1–6 的分段与 OR/AND 改写；
//     "原样"专指**不做分词改写**，不豁免字符转义。
//
// 为什么 ≥3 字要用 OR：FTS5 相邻 token 默认 AND，而正文里 `笔记 软件`（含空格）
// 与 `软件笔记`（逆序）都产生不出 `记软` 这个 bigram，AND 必然漏检。改为 OR 后
// 精度由 bm25 兜住——完整出现 `笔记软件` 的文档命中 3 个 token 排在最前（见 5.4.4）。
func BuildMatchExpr(query string) string {
	// 第 0 条：先摘出成对引号的短语段，剩下的才参与分段。
	rest, phrases := extractPhrases(query)

	groups := make([]string, 0, 4)

	// 第 7 条：短语段原样（只做转义）交给 FTS5 原生短语查询。
	for _, p := range phrases {
		if p != "" {
			groups = append(groups, quoteFTS5(p))
		}
	}

	// 第 1 条：切段。
	for _, seg := range splitSegments(rest) {
		switch {
		case seg.cjk:
			n := len(seg.runes)
			switch {
			case n <= 0:
				// 空段，跳过
			case n <= 2:
				// 第 2 / 3 条：长度 1 用单字，长度 2 用该 bigram，都是单 token。
				groups = append(groups, quoteFTS5(string(seg.runes)))
			default:
				// 第 4 条：长度 ≥ 3 → 全部 bigram 用 OR 组合。
				// 注意 bigram 数是 n-1（`笔记软件` → 笔记/记软/软件）。
				bigrams := make([]string, 0, n-1)
				for i := 0; i+1 < n; i++ {
					bigrams = append(bigrams, quoteFTS5(string(seg.runes[i:i+2])))
				}
				groups = append(groups, "("+strings.Join(bigrams, " OR ")+")")
			}
		default:
			// 第 5 条：ASCII 段按 unicode61 切词，词间 AND。
			for _, w := range asciiWords(seg.text) {
				groups = append(groups, quoteFTS5(w))
			}
		}
	}

	if len(groups) == 0 {
		return ""
	}
	// 第 6 条：组间 AND。
	return strings.Join(groups, " AND ")
}

// extractPhrases 摘出成对双引号包裹的短语，返回剩余串与短语列表。
// 孤立引号直接丢弃（5.4.4 第 0 条）。
func extractPhrases(q string) (rest string, phrases []string) {
	runes := []rune(q)
	var sb strings.Builder
	sb.Grow(len(q))
	for i := 0; i < len(runes); {
		if runes[i] != '"' {
			sb.WriteRune(runes[i])
			i++
			continue
		}
		j := i + 1
		for j < len(runes) && runes[j] != '"' {
			j++
		}
		if j < len(runes) {
			phrases = append(phrases, string(runes[i+1:j]))
			i = j + 1
			continue
		}
		// 不成对：丢弃这个引号，剩余内容走正常分段。
		i++
	}
	return sb.String(), phrases
}

type segment struct {
	text  string
	runes []rune
	cjk   bool
}

// splitSegments 把查询串切成交替的 CJK 段与 ASCII 段，其余字符（标点 / 空白）丢弃。
func splitSegments(s string) []segment {
	runes := []rune(s)
	var out []segment
	for i := 0; i < len(runes); {
		class := bigram.RuneClass(runes[i])
		if class == bigram.ClassOther {
			i++
			continue
		}
		j := i
		for j < len(runes) && bigram.RuneClass(runes[j]) == class {
			j++
		}
		out = append(out, segment{
			text:  string(runes[i:j]),
			runes: runes[i:j],
			cjk:   class == bigram.ClassCJK,
		})
		i = j
	}
	return out
}

// asciiWords 按 unicode61 的规则从 ASCII 段中取词：只保留 [A-Za-z0-9] 的连续序列并转小写。
// 不能直接 strings.Fields —— 它不处理标点，会把 "FTS5," 整个当一个词，
// 与 tokenizer 的切分结果（fts5）对不上。
func asciiWords(s string) []string {
	var out []string
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			out = append(out, strings.ToLower(string(cur)))
			cur = cur[:0]
		}
	}
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			cur = append(cur, r)
			continue
		}
		flush()
	}
	flush()
	return out
}

// quoteFTS5 把 token 包成 FTS5 字符串字面量。
//
// 一律加双引号是**必要的**，不是风格选择：查询串里可能出现 FTS5 的保留字符
// （`*` `(` `)` `:` `^` `-` `NEAR` 等），不加引号会被解析成运算符并报语法错误。
// 字面量内部的双引号按 FTS5 规则写成两个双引号。
func quoteFTS5(s string) string {
	return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
}
