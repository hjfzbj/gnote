// Package services 放业务层逻辑。M1 阶段只有全文检索的查询串构造（5.4.4），
// 其余 service 随 M2 各功能小节落地。
package services

import (
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"notes/internal/db/bigram"
)

// ── 搜索有界缓存（P6）────────────────────────────────────────────────
//
// 搜索端点仍是 `LIMIT/OFFSET`（3.3 的既定取舍），而 BM25 分数与排序会随
// FTS 索引内容变化：翻页期间只要有命中列的写入，OFFSET 分页就可能重复或漏项。
// 这里缓存**一次查询的完整有序结果集**（最多 1200 条 = offset 上限 1000 +
// limit 上限 200），翻页从同一份序列切片，等价于 search_after 的稳定性；
// `offset` 参数与 `{data,total,hasMore}` 响应形状均不变。
//
// 边界（必须明确）：缓存只保证**两次失效事件之间**的翻页稳定。写路径调用
// InvalidateSearchCache 后，下一次请求等价于重新发起搜索（用新候选集重新排序），
// 与旧序列之间允许出现一条重复或漏 —— 这是"写入后结果本就该更新"的既定折衷。
const (
	searchCacheKeep    = 32
	searchCacheTTL     = 30 * time.Second
	searchCacheMaxRows = SearchMaxOffset + 200
)

type searchEntry struct {
	items  []SearchItem
	expire time.Time
}

var (
	searchMu         sync.RWMutex
	searchCache      = map[string]*searchEntry{}
	searchCacheOrder []string
)

// searchCacheKey 生成缓存键。folderId / tagId 的 nil 与 0 必须可区分，
// 否则"根目录"与"无标签"会撞同一份缓存。
func searchCacheKey(p SearchParams) string {
	var b strings.Builder
	b.WriteString(p.Q)
	b.WriteByte('|')
	b.WriteString(p.Scope)
	if p.FolderID == nil {
		b.WriteString("|f:nil")
	} else {
		b.WriteString("|f:")
		b.WriteString(strconv.FormatInt(*p.FolderID, 10))
	}
	if p.TagID == nil {
		b.WriteString("|t:nil")
	} else {
		b.WriteString("|t:")
		b.WriteString(strconv.FormatInt(*p.TagID, 10))
	}
	b.WriteString("|l:")
	b.WriteString(strconv.Itoa(p.Limit))
	return b.String()
}

func getSearchCache(key string) ([]SearchItem, bool) {
	now := time.Now()
	searchMu.RLock()
	e, ok := searchCache[key]
	searchMu.RUnlock()
	if !ok {
		return nil, false
	}
	if now.After(e.expire) {
		searchMu.Lock()
		delete(searchCache, key)
		searchMu.Unlock()
		return nil, false
	}
	return e.items, true
}

func putSearchCache(key string, items []SearchItem) {
	searchMu.Lock()
	defer searchMu.Unlock()
	if _, ok := searchCache[key]; !ok {
		searchCacheOrder = append(searchCacheOrder, key)
	}
	searchCache[key] = &searchEntry{items: items, expire: time.Now().Add(searchCacheTTL)}
	for len(searchCacheOrder) > searchCacheKeep {
		old := searchCacheOrder[0]
		searchCacheOrder = searchCacheOrder[1:]
		if old != key {
			delete(searchCache, old)
		}
	}
}

// InvalidateSearchCache 清空搜索缓存。
//
// 必须在所有改变 notes 可见字段或搜索过滤维度的写路径提交后调用：
// 新建 / 保存 / 软删除 / 恢复 / 合并 / 批量操作 / 每日笔记新建（B4）/
// 归档状态 / 移动文件夹 / 增删标签 / 导入完成 / 任务勾选 / 版本回滚 / 移除封面。
// 置顶与收藏不在搜索响应里，无需专门失效（TTL 兜底）。
func InvalidateSearchCache() {
	searchMu.Lock()
	searchCache = map[string]*searchEntry{}
	searchCacheOrder = nil
	searchMu.Unlock()
}

// sliceSearchItems 按 offset/limit 切片。越界按 Go 语义截到末条，空切片返回 []。
func sliceSearchItems(items []SearchItem, offset, limit int) []SearchItem {
	if offset >= len(items) {
		return []SearchItem{}
	}
	end := offset + limit
	if end > len(items) {
		end = len(items)
	}
	return items[offset:end]
}

// BuildMatchExpr 把用户输入的查询串改写成 FTS5 MATCH 表达式。
//
// 规则逐条对应 **5.4.4**，顺序不可调换 —— 尤其第 0 条（引号检测）必须在第 1 条
// （分段）之前，否则引号会被当标点丢弃、第 7 条永远不生效。
//
//  0. 引号检测：成对的 "..." 整体摘出（第 7 条）；不成对的孤立引号当普通标点
//     丢弃，**不得原样传给 FTS5**（那是非法语法，用户看到 400 无法理解）。
//  1. 剩余部分切成交替的 ASCII 段与 CJK 段（CJK 判定范围与 5.4.1 一致）。
//  2. CJK 段长度 = 1：直接用该字作 token。
//  3. CJK 段长度 = 2：直接用该 2 字 bigram，保持 AND（单 token，AND/OR 等价）。
//  4. CJK 段长度 ≥ 3：生成全部 bigram，用 **OR** 组合成 (b1 OR b2 OR ...)。
//  5. ASCII 段：按 unicode61 规则切词（只留 [A-Za-z0-9] 连续序列），词间 AND。
//  6. 各组之间用 AND 连接：(笔记 OR 记软 OR 软件) AND go。
//  7. 双引号短语按下方【M0 实测修正】执行 —— **不是**交给 FTS5 原生短语查询。
//
// 为什么 ≥3 字要用 OR：FTS5 相邻 token 默认 AND，而正文里 `笔记 软件`（含空格）
// 与 `软件笔记`（逆序）都产生不出 `记软` 这个 bigram，AND 必然漏检。改为 OR 后
// 精度由 bm25 兜住 —— 完整出现 `笔记软件` 的文档命中 3 个 token 排在最前（5.4.4）。
//
// 【M0 实测修正｜第 7 条】方案书原写"引号短语原样交给 FTS5 原生短语查询"，
// 实测在 CJK 上**不成立**：5.4.1 的逐字 bigram 天然重叠 → 按 5.4.1 硬约束必须带
// `TOKEN_COLOCATED`（否则静默丢弃）→ 同段 bigram **共享同一个 position**
// → FTS5 原生短语查询退化为 AND（实测 `"笔记软件"` 与 `"软件笔记"` 都命中第 1 名）。
// 因此这里在 Go 侧把引号短语按**相邻 bigram 展开为 AND**：
//
//	"笔记软件" → ("笔记" AND "记软" AND "软件")
//
// 这样既保留"精确短语"的收紧语义（要求全部相邻 bigram 都在，比 OR 严格），
// 又不依赖 FTS5 的 position 语义。
//
// **ASCII 段不受此修正影响**：ASCII token 不带 TOKEN_COLOCATED，position 是真实的，
// 原生短语查询在 ASCII 上语义正确，故 ASCII 段仍以整段作为一个字面量（含空格时为
// 真正的短语）。把修正误用到 ASCII 上会平白丢掉"相邻"这一约束。
//
// 命名：方案书 5.4.4 写作小写 `buildMatchExpr`（service 内部函数）。此处**导出**，
// 原因是项目纪律"只做黑盒验收、禁止新增 `_test.go`"，验证程序在
// `scripts/verify/`（另一个包）中，只能调用导出符号。函数语义与方案书一致。
func BuildMatchExpr(query string) string {
	// 第 0 条：先摘出成对引号的短语段，剩下的才参与分段。
	rest, phrases := extractPhrases(query)

	groups := make([]string, 0, 4)

	// 第 7 条：短语段按 M0 修正展开为相邻 bigram 的 AND（而非原生短语查询）。
	for _, p := range phrases {
		if g := phraseGroup(p); g != "" {
			groups = append(groups, g)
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

// phraseGroup 把一个引号短语展开为 AND 组合（5.4.4 第 7 条的 M0 修正实现）。
//
// 逐段处理，**CJK 与 ASCII 两条路径不同**，差异是刻意的：
//
//   - **CJK 段**：长度 = 1 → 该单字；长度 ≥ 2 → 全部相邻 bigram，用 **AND** 连接
//     —— AND 才是"精确短语"该有的收紧语义（OR 会退化成"含任意一个 bigram"）。
//     这正是【M0 实测修正】要求的改写。
//   - **ASCII 段**：连内部空白一起收成一个字面量，交给 **FTS5 原生短语查询**。
//     原因：M0 修正的成因是"逐字 bigram 带 TOKEN_COLOCATED → 同段共享 position"，
//     **这个成因只存在于 CJK**；ASCII token 不带 COLOCATED、position 是真实的，
//     原生短语查询在 ASCII 上语义正确。把修正误用到 ASCII 上会平白丢掉"相邻"约束。
//
// 多段时整体加括号：FTS5 的优先级是 NOT > AND > OR，不加括号遇到 OR 组会错乱。
func phraseGroup(phrase string) string {
	runes := []rune(phrase)
	var parts []string
	for i := 0; i < len(runes); {
		switch bigram.RuneClass(runes[i]) {
		case bigram.ClassCJK:
			j := i
			for j < len(runes) && bigram.RuneClass(runes[j]) == bigram.ClassCJK {
				j++
			}
			n := j - i
			switch {
			case n == 1:
				parts = append(parts, quoteFTS5(string(runes[i:i+1])))
			case n >= 2:
				// 相邻 bigram 全部要求出现（AND）。
				for x := i; x+1 < j; x++ {
					parts = append(parts, quoteFTS5(string(runes[x:x+2])))
				}
			}
			i = j
		case bigram.ClassASCII:
			// 连内部空白一起收，使 "hello world" 成为一个原生短语字面量。
			j := i
			for j < len(runes) &&
				(bigram.RuneClass(runes[j]) == bigram.ClassASCII || unicode.IsSpace(runes[j])) {
				j++
			}
			if w := strings.TrimSpace(string(runes[i:j])); w != "" {
				parts = append(parts, quoteFTS5(w))
			}
			i = j
		default:
			i++
		}
	}
	switch len(parts) {
	case 0:
		return ""
	case 1:
		return parts[0]
	default:
		return "(" + strings.Join(parts, " AND ") + ")"
	}
}

// extractPhrases 摘出成对双引号包裹的短语，返回剩余串与短语列表。
// 孤立引号直接丢弃（5.4.4 第 0 条）。
func extractPhrases(q string) (rest string, phrases []string) {
	runes := []rune(q)
	var sb strings.Builder
	sb.Grow(len(q))
	for i := 0; i < len(runes); {
		if runes[i] != '"' {
			_, _ = sb.WriteRune(runes[i]) // errcheck：显式忽略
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
//
// 【审查修正 M1.2-F5】原注释（从 M0 烟囱继承）写着"不能用 strings.Fields，它会把 `FTS5,`
// 整个当一个词"—— 那个语境在本代码路径下**不成立**：入参来自 splitSegments，
// 已经是纯 ASCII 段，标点在切段时就被丢弃了，这里根本见不到带标点的输入。
// 保留错误的理由只会误导后来者以为此处还需处理标点。
//
// 此处真正的要点是**与分词器对齐**：分词器（5.4.1）把整个 ASCII 段作为一个 token 并转小写，
// 因此查询侧也必须整段成词 + 转小写，否则两侧切分粒度不同会漏检。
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
