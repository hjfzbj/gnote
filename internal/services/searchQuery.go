package services

// 5.4.3 搜索查询 + 5.4.3.1 收窄与摘要 + 6.4 专用响应契约。
//
// 查询串预处理在 searchService.go 的 BuildMatchExpr（5.4.4），本文件只负责
// 把它组装成 MATCH 表达式、执行、并把 snippet() 的结果转成"纯文本 + 偏移量"。

import (
	"context"
	"database/sql"
	"strings"
	"time"

	"notes/internal/apierr"
	"notes/internal/db"
)

// SearchMaxOffset 是 3.3 给搜索端点的 offset 硬上限。
const SearchMaxOffset = 1000

// SearchTotalCap 是 total 的统计上限（3.3：精确统计要扫完整个候选集，是性能悬崖）。
const SearchTotalCap = 1000

// SearchParams 是 GET /api/search 的入参。
type SearchParams struct {
	Q        string
	Scope    string // full（默认）| title
	FolderID *int64
	TagID    *int64
	Offset   int
	Limit    int
}

// SearchMatch 是匹配区间（**码点**偏移，相对 excerpt 本身，5.4.3.1）。
type SearchMatch struct {
	Start int `json:"start"`
	End   int `json:"end"`
}

// SearchItem 是搜索结果的一项。
type SearchItem struct {
	UID        string        `json:"uid"`
	Title      string        `json:"title"`
	Excerpt    string        `json:"excerpt"`
	Matches    []SearchMatch `json:"matches"`
	Score      float64       `json:"score"`
	IsArchived bool          `json:"isArchived"`
}

// SearchResult 是 6.4 的专用响应体（**没有 cursor**）。
type SearchResult struct {
	Data    []SearchItem `json:"data"`
	Total   int          `json:"total"`
	HasMore bool         `json:"hasMore"`
}

// Search 执行全文检索。
func Search(ctx context.Context, d *sql.DB, p SearchParams) (*SearchResult, error) {
	// 9.7 运行期自检：搜索是 9.2 明列的热路径，整段计一次时（含 count 与 list 两趟）。
	defer db.NoteSlowQuery(time.Now(), "search", "SEARCH "+p.Q)
	if p.FolderID != nil && p.TagID != nil {
		return nil, apierr.New(apierr.InvalidArgument, "folderId 与 tagId 不可同时传入")
	}
	if p.Offset < 0 || p.Offset > SearchMaxOffset {
		return nil, apierr.New(apierr.InvalidArgument, "offset 必须在 0–1000 之间")
	}
	// 【第 30 轮】单字 CJK 走有界 LIKE 回退，见 searchSingleCJK.go 顶部的因果链说明：
	// 索引侧只对"孤立单字"产单字 token，单字 MATCH 会静默漏检几乎全部文档。
	// 这里必须在 BuildMatchExpr 之前分流 —— 生成了 `"笔"` 这样的表达式再去判，
	// 就只能在"空结果"和"改表达式"之间二选一，而 FTS5 无法表达这个语义。
	if r, ok := singleCJKQuery(p.Q); ok {
		return searchSingleCJK(ctx, d, p, r)
	}
	expr := BuildMatchExpr(p.Q)
	// 【审查修正 M1.2-F7】纯标点 / 空白 → 空表达式。此时**不发起查询、不返回 400**，
	// 直接返回空结果集：用户只是敲了几个标点，报 400 会让他以为系统坏了。
	if expr == "" {
		return &SearchResult{Data: []SearchItem{}, Total: 0, HasMore: false}, nil
	}
	if p.Scope == "title" {
		// 列过滤（5.4.3）：title 与 aliases 两列
		expr = "{title aliases} : " + expr
	}

	where := ` FROM notes_fts JOIN notes n ON n.id = notes_fts.rowid
		  WHERE notes_fts MATCH ? AND n.deleted_at IS NULL`
	// 注意：这里**没有** is_archived = 0 —— 搜索是**全库检索**，归档笔记要出现并带
	// "已归档"徽标（4.10）。与列表（5.2.1 恒带 is_archived=0）、任务（5.7.1 一律排除）
	// 是三套刻意不同的口径，不要"顺手统一"。
	args := []interface{}{expr}
	if p.FolderID != nil {
		where += ` AND n.folder_id = ?`
		args = append(args, *p.FolderID)
	}
	if p.TagID != nil {
		// EXISTS 走 note_tags 主键 (note_id, tag_id) 精确定位，比二级索引更快（5.4.3.1）
		where += ` AND EXISTS (SELECT 1 FROM note_tags WHERE note_id = n.id AND tag_id = ?)`
		args = append(args, *p.TagID)
	}

	// total 必须施加**同一套过滤**（5.4.3.1 第 1 条硬约束），且最多统计到 1000。
	//
	// 注意 append 的别名陷阱：args 的 cap 可能大于 len，连续两次 append(args, ...)
	// 会写进同一块底层数组。这里显式复制，避免第二次 append 改写第一次的参数。
	total := 0
	totalArgs := append(append([]interface{}{}, args...), SearchTotalCap+1) //nolint:gocritic
	row := d.QueryRowContext(ctx,
		`SELECT count(*) FROM (SELECT n.id`+where+` LIMIT ?)`, totalArgs...)
	if err := row.Scan(&total); err != nil {
		return nil, matchErr(err)
	}
	hasMore := total > SearchTotalCap
	if hasMore {
		total = SearchTotalCap
	}

	// P6：缓存完整有序结果集，翻页从同一份序列切片（等价于 search_after 的稳定性）。
	cacheKey := searchCacheKey(p)
	items, ok := getSearchCache(cacheKey)
	if !ok {
		listArgs := append(append([]interface{}{}, args...), searchCacheMaxRows) //nolint:gocritic
		rows, err := d.QueryContext(ctx,
			`SELECT n.uid, n.title, n.is_archived,
			        snippet(notes_fts, 1, '<mark>', '</mark>', '…', 64) AS excerpt,
			        bm25(notes_fts, 10.0, 1.0, 5.0)                    AS score`+where+`
			 ORDER BY score, n.id
			 LIMIT ?`, listArgs...)
		if err != nil {
			return nil, matchErr(err)
		}
		defer func() { _ = rows.Close() }()

		items = []SearchItem{}
		for rows.Next() {
			var uid, title, raw string
			var score float64
			var arch int
			if err := rows.Scan(&uid, &title, &arch, &raw, &score); err != nil {
				return nil, err
			}
			excerpt, matches := stripMarks(raw)
			items = append(items, SearchItem{
				UID: uid, Title: title, Excerpt: excerpt, Matches: matches,
				Score: score, IsArchived: arch != 0,
			})
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		putSearchCache(cacheKey, items)
	}
	// 无论命中与否、offset 是否为 0，一律在同一份序列上切片。
	out := sliceSearchItems(items, p.Offset, p.Limit)
	return &SearchResult{Data: out, Total: total, HasMore: hasMore}, nil
}

// matchErr 把 MATCH 表达式的语法错误转成 400（5.4.3："构造出的 MATCH 表达式若仍非法，
// 返回 400 而非 500"），其余错误原样上抛（统一由 apierr 收敛成 500 且不回显细节）。
//
// 匹配串放宽到多种形态：ncruces 是 WASM 版 SQLite，其错误文本形态不保证与 C 版一致，
// 只匹配 "fts5" 一种会在换驱动/换版本后静默退化成 500（与 M2.2-F4 同源的教训）。
func matchErr(err error) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	for _, k := range []string{
		"fts5", "syntax error", "unterminated string", "malformed MATCH",
		"no such column", "unable to use function",
	} {
		if strings.Contains(msg, k) {
			return apierr.New(apierr.InvalidArgument, "查询语法无法解析")
		}
	}
	return err
}

// ── 摘要（5.4.3.1 的 XSS 防线）───────────────────────────────────────
//
// snippet() 返回的是**带 <mark> 的原文片段，原文不做任何转义**。若原样返回前端并用
// v-html 渲染高亮，正文里写一句 <img src=x onerror=...> 就会执行 —— 这是自托管单用户
// 系统里最容易被忽视的存储型 XSS。
//
// 本项目的**唯一实现**是"服务端返回纯文本 + 偏移量"，不存在服务端拼 HTML 的第二条路径。

// stripMarks 剥掉 <mark> / </mark>，返回纯文本与相对**最终 excerpt** 的码点区间。
//
// 顺序不可颠倒：必须先剥标记、再计算区间。剥标记会改变字符位置，
// 先算区间再剥标记必然错位（5.4.3.1）。
func stripMarks(raw string) (string, []SearchMatch) {
	runes := []rune(raw)
	var b strings.Builder
	matches := []SearchMatch{}
	out := 0 // 输出码点计数
	for i := 0; i < len(runes); {
		if runes[i] == '<' && runeHasPrefix(runes, i, "<mark>") {
			i += len("<mark>")
			start := out
			// 注意：此处**不要**写成 !(A && B) 的德摩根等价式之外的形式；
			// staticcheck 的 QF1001 会要求展开为 !A || !B，两者等价但后者是惯用写法。
			for i < len(runes) && (runes[i] != '<' || !runeHasPrefix(runes, i, "</mark>")) {
				b.WriteRune(runes[i])
				out++
				i++
			}
			if out > start {
				matches = append(matches, SearchMatch{Start: start, End: out})
			}
			if i < len(runes) {
				i += len("</mark>")
			}
			continue
		}
		b.WriteRune(runes[i])
		out++
		i++
	}
	if matches == nil {
		matches = []SearchMatch{}
	}
	return b.String(), matches
}

func runeHasPrefix(runes []rune, i int, p string) bool {
	if i+len(p) > len(runes) {
		return false
	}
	for k := 0; k < len(p); k++ {
		if runes[i+k] != rune(p[k]) {
			return false
		}
	}
	return true
}
