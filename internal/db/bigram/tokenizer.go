// Package bigram 实现 5.4.1 定义的 FTS5 自定义分词器 cjk_bigram，
// 并提供它在单条连接上的注册入口（8.3）。
//
// 注册是**连接级**的：只对连接池对象注册一次是不够的，后续新建的连接不会有
// 该分词器，FTS 查询会报 `no such tokenizer: cjk_bigram`。因此 Register 必须
// 且只能在 driver.Open 的 per-connection init 回调里被调用（8.1 的 initConn）。
package bigram

import (
	"fmt"
	"strings"

	"github.com/ncruces/go-sqlite3"
	"github.com/ncruces/go-sqlite3/ext/fts5"
)

// Name 是 001_init.sql 里 notes_fts 的 tokenize= 选项写成的值（7.1 / 8.3）。
const Name = "cjk_bigram"

// Register 在单条连接上注册 fts5 扩展与 cjk_bigram 分词器。
//
// 【M0 实测修正】v0.35.4 没有 Register(c, name, tokenizer) 这三参形式；
// 真实入口是 RegisterCustom + CreateTokenizer（8.3 已按此回填）。
func Register(c *sqlite3.Conn) error {
	if err := fts5.RegisterCustom(c, func(api *fts5.API) error {
		return api.CreateTokenizer(Name, func(arg []string) (fts5.Tokenizer, error) {
			return tokenizer{}, nil
		})
	}); err != nil {
		return fmt.Errorf("注册 %s 分词器失败: %w", Name, err)
	}
	return nil
}

// RegisterFTSExtension 只注册 fts5 扩展本身，不注册 cjk_bigram。
//
// 仅用于对照实验（M0 烟囱 scripts/spikes/tokenizer 用它反证"注册确实是连接级的"）：
// 少了 Register 的同一样连接上，MATCH 查询必然报 no such tokenizer。
// 生产代码一律用 Register。
func RegisterFTSExtension(c *sqlite3.Conn) error {
	if err := fts5.Register(c); err != nil {
		return fmt.Errorf("fts5 扩展注册失败: %w", err)
	}
	return nil
}

// tokenizer 实现 fts5.Tokenizer。
//
// 【M0 实测修正】v0.35.4 的接口不是 Open/Close/Next 三方法，
// 而是单一方法 Tokenize(flags, text, locale, emit)。
type tokenizer struct{}

// Tokenize 按 5.4.1 的规则切词：
//   - CJK（统一汉字、扩展 A–F、假名、谚文）→ 逐字 bigram；**只有孤立单字（整段
//     长度为 1）才独立成词**，段长 ≥ 2 一律只产 bigram —— 段末尾**不再**补单字，
//     否则该单字会与同段 bigram 共享 position 而变成它们的"同义词"（见下方 F1）；
//   - ASCII / 数字 → 按词切分并输出小写原形（保证大小写不敏感）；
//   - 其余字符（标点、空白）→ 丢弃。
//
// start / end 必须是**字节**偏移，否则 snippet() 会错位。
//
// **重叠 token 必须带 TOKEN_COLOCATED**（M0 烟囱实测结论，见 2.5 与 5.4.1）：
// FTS5 的 xToken 回调要求后续 token 的字节区间不与前一个重叠；逐字 bigram 天然重叠，
// 不带该 flag 时 FTS5 会**静默丢弃**除最后两个以外的全部 token（不报任何错，
// integrity-check 也照常通过），表现为"索引建好了、中文一搜就漏"。
// 带上 TOKEN_COLOCATED 后重叠 token 共享同一个 position，全部进入索引。
// 代价：同段内的 CJK bigram 共享 position，因此 CJK 上的 FTS5 原生短语查询
// （5.4.4 第 7 条的双引号精确短语）不再表达"相邻同序"，见该条的处理约定。
func (tokenizer) Tokenize(_ fts5.TokenizeFlag, text, _ string, emit fts5.TokenCallback) error {
	if text == "" {
		return nil
	}

	runes := []rune(text)
	n := len(runes)
	if n == 0 {
		return nil
	}

	// 字节偏移表：byteOff[i] 是第 i 个 rune 的起始字节下标。
	byteOff := make([]int, n+1)
	for i := 0; i < n; i++ {
		byteOff[i+1] = byteOff[i] + runeLen(runes[i])
	}

	for i := 0; i < n; {
		class := RuneClass(runes[i])
		if class == ClassOther {
			i++
			continue
		}
		j := i
		for j < n && RuneClass(runes[j]) == class {
			j++
		}

		switch class {
		case ClassCJK:
			// 逐字 bigram：笔记软件 → 笔记 / 记软 / 软件。
			//
			// 【审查修正 F1】只有**整段长度为 1** 的 CJK 段（前后都是非 CJK 的孤立汉字）
			// 才输出单字 token；段长 ≥ 2 时**只输出 bigram**，不再补一个末字单字。
			//
			// 原实现把 x == j-1 误当成"末字不足两个"，于是每段末尾都多出一个单字
			// （笔记软件 → 笔记/记软/软件/**件**），且与前面所有 bigram 共享同一 position
			// （末字也带 TOKEN_COLOCATED）。按 FTS5 的语义，
			// **同 position 的多个 token 互为同义词**（官方文档：any xToken with
			// FTS5_TOKEN_COLOCATED "is considered to supply a synonym for the previous
			// token"）—— 这等于向索引声明「件」是「笔记 / 记软 / 软件」的同义词。
			//
			// 后果是**精度损失**（不是召回损失，此处与最初的判断不同，已核实更正）：
			// 搜「软件」时，任何含孤立「件」或以「件」收尾的 CJK 段的文档都会被召回
			// （硬件 / 文件 / 条件 / 组件 ……），中文里这类误召回量很大。
			// 附带代价还有：每段多一个 token 使索引膨胀，且该 token 参与
			// BM25 的词频与长度归一化，使长短语的排序分数被系统性压低。
			//
			// 与 5.4.1 明文一致（"笔记软件 → 笔记、记软、软件"），也与业界通行做法一致
			// （Lucene CJKBigramFilter、MySQL ngram parser 均为"段长 ≥2 只产 bigram"）。
			//
			// 区间彼此重叠，故除首个 token 外一律带 TOKEN_COLOCATED。
			if j-i == 1 {
				if err := emit(0, string(runes[i:i+1]), byteOff[i], byteOff[i+1]); err != nil {
					return err
				}
			} else {
				for x := i; x+1 < j; x++ {
					flags := fts5.TokenFlag(0)
					if x > i {
						flags = fts5.TOKEN_COLOCATED
					}
					if err := emit(flags, string(runes[x:x+2]), byteOff[x], byteOff[x+2]); err != nil {
						return err
					}
				}
			}
		case ClassASCII:
			// ASCII 段内不重叠，正常递增 position，无需 COLOCATED。
			tok := strings.ToLower(string(runes[i:j]))
			if err := emit(0, tok, byteOff[i], byteOff[j]); err != nil {
				return err
			}
		}
		i = j
	}
	return nil
}

// Class 描述单个 rune 在分词时的类别。
//
// 索引侧（Tokenize）与查询侧（5.4.4 的查询串分段）必须共用同一套判定：
// 两侧规则一旦不一致，就会出现"索引里有、查不出来"的漏召回，且没有任何报错。
type Class int

const (
	ClassOther Class = iota // 标点、空白等，不产生 token
	ClassCJK                // CJK 文字 → 逐字 bigram
	ClassASCII              // 字母 / 数字 → 成词
)

// RuneClass 返回 r 的类别，判定范围与 5.4.1 一致。
func RuneClass(r rune) Class {
	switch {
	case isCJK(r):
		return ClassCJK
	case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9'):
		return ClassASCII
	default:
		return ClassOther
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
