package spikeutil

import (
	"strings"

	"github.com/ncruces/go-sqlite3/ext/fts5"
)

// TokenizerName 是建表时 tokenize= 使用的分词器名（5.4.1 / 8.3）。
const TokenizerName = "cjk_bigram"

// bigramTokenizer 实现 fts5.Tokenizer（5.4.1 的分词规则）。
//
// 注意 v0.35.4 的接口与旧版不同：不是 Open/Close/Next 三方法，
// 而是单一方法 Tokenize(flags, text, locale, xToken)。
type bigramTokenizer struct{}

// Tokenize 按 5.4.1 的规则切词：
//   - CJK（统一汉字、扩展 A–F、假名、谚文）→ 逐字 bigram，单字独立成词；
//   - ASCII / 数字 → 按词切分并输出小写原形（保证大小写不敏感）；
//   - 其余字符（标点、空白）→ 丢弃。
//
// start / end 必须是**字节**偏移，否则 snippet() 会错位。
//
// **重叠 token 必须带 TOKEN_COLOCATED**（M0 烟囱实测结论，见 2.5）：
// FTS5 的 xToken 要求后续 token 的字节区间不与前一个重叠；逐字 bigram 天然重叠，
// 不带该 flag 时 FTS5 会**静默丢弃**除最后两个以外的全部 token（不报任何错，
// integrity-check 也照常通过），表现为"索引建好了、中文一搜就漏"。
// 带上 TOKEN_COLOCATED 后重叠 token 共享同一个 position，全部进入索引。
// 代价：同段内的 CJK bigram 共享 position，因此 CJK 上的 FTS5 原生短语查询
// （5.4.4 第 7 条的双引号精确短语）不再表达"相邻同序"，见该条的处理约定。
func (bigramTokenizer) Tokenize(_ fts5.TokenizeFlag, text, _ string, emit fts5.TokenCallback) error {
	if text == "" {
		return nil
	}

	runes := []rune(text)
	n := len(runes)
	if n == 0 {
		return nil
	}

	// 字节偏移表：off[i] 是第 i 个 rune 的起始字节下标。
	off := make([]int, n+1)
	for i := 0; i < n; i++ {
		off[i+1] = off[i] + runeLen(runes[i])
	}

	for i := 0; i < n; {
		kind := runeKind(runes[i])
		if kind == kindOther {
			i++
			continue
		}
		j := i
		for j < n && runeKind(runes[j]) == kind {
			j++
		}

		switch kind {
		case kindCJK:
			// 逐字 bigram：笔记软件 → 笔记 / 记软 / 软件；末字不足两个时单字成词。
			// 区间彼此重叠，故除首个 token 外一律带 TOKEN_COLOCATED。
			for x := i; x < j; x++ {
				flags := fts5.TokenFlag(0)
				if x > i {
					flags = fts5.TOKEN_COLOCATED
				}
				if x+1 < j {
					tok := string(runes[x : x+2])
					if err := emit(flags, tok, off[x], off[x+2]); err != nil {
						return err
					}
				} else {
					tok := string(runes[x : x+1])
					if err := emit(flags, tok, off[x], off[x+1]); err != nil {
						return err
					}
				}
			}
		case kindASCII:
			// ASCII 段内不重叠，正常递增 position，无需 COLOCATED。
			tok := strings.ToLower(string(runes[i:j]))
			if err := emit(0, tok, off[i], off[j]); err != nil {
				return err
			}
		}
		i = j
	}
	return nil
}

type runeClass int

const (
	kindOther runeClass = iota
	kindCJK
	kindASCII
)

func runeKind(r rune) runeClass {
	switch {
	case isCJK(r):
		return kindCJK
	case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9'):
		return kindASCII
	default:
		return kindOther
	}
}

// isCJK 的判定范围与 5.4.1 一致：CJK 统一汉字、扩展 A–F、假名、谚文。
func isCJK(r rune) bool {
	switch {
	case r >= 0x3400 && r <= 0x4DBF: // 扩展 A
		return true
	case r >= 0x4E00 && r <= 0x9FFF: // 基本区
		return true
	case r >= 0xF900 && r <= 0xFAFF: // 兼容汉字
		return true
	case r >= 0x3040 && r <= 0x30FF: // 假名
		return true
	case r >= 0xAC00 && r <= 0xD7AF: // 谚文音节
		return true
	case r >= 0x20000 && r <= 0x2FA1F: // 扩展 B–F 与兼容扩展
		return true
	}
	return false
}

func runeLen(r rune) int {
	switch {
	case r < 0x80:
		return 1
	case r < 0x800:
		return 2
	case r < 0x10000:
		return 3
	default:
		return 4
	}
}
