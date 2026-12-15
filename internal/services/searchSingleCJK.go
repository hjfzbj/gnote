package services

// 【第 30 轮 · 单字 CJK 查询的有界回退】
//
// 起因是一次真实实测：5000 篇规模下搜「笔」命中 0 篇，而每篇标题都含「笔」。
//
// 根因是**索引侧与查询侧的口径断裂**：
//   - 5.4.1 的分词规则是"段长 ≥ 2 只产 bigram，只有整段长度为 1 时才把单字独立成词"
//     （`笔记软件` → 笔记/记软/软件，**没有**单字 token）；
//   - 5.4.4 第 2 条却要求"长度 1 的 CJK 段直接用该字作为 token"。
// 于是单字 MATCH 只能命中"该字在正文里恰好孤立成段"的极少数文档，其余全部漏检，
// 且**没有任何报错** —— 用户看到的是"搜不到"，而不是"不支持"。
//
// 为什么不在索引侧补 unigram：FTS5 要求 token 按起始字节偏移递增，逐字 bigram 的区间
// 天然交错，任何插入其间的单字 token 都与前一个 token 重叠 ⇒ 必须带 TOKEN_COLOCATED
// ⇒ 与前面所有 bigram **共享 position** ⇒ FTS5 语义上它们互为同义词。这正是 5.4.1
// 的 F1 修正要避免的事故（会把「件」变成「笔记」的同义词，搜「软件」召回一堆硬件/文件）。
// 用独立的 unigram 索引表可以绕开，但要多一张 FTS 表 + 一套同步触发器，与"轻量、
// 单库、不引入重型组件"的定位不符。
//
// 因此选择**有界回退**：只有"恰好一个 CJK 字"这一种查询形态走 LIKE 扫描，
// 其余全部仍走 FTS5。代价只在这一种形态上发生，收益是 1 字查询不再静默返回空。
// 排序退化为"最近更新优先"（LIKE 没有相关性分数），这是该形态下唯一诚实的选择。

import (
	"context"
	"database/sql"
	"strings"

	"notes/internal/db/bigram"
)

// singleCJKWindow 是单字回退摘要的单侧窗口（码点）。总长 ≤ 65 码点，
// 与 FTS snippet(..., 64) 的观感量级一致，避免两种路径的摘要长度差一个数量级。
const singleCJKWindow = 32

// singleCJKQuery 判断查询串是否"恰好一个 CJK 字"。
//
// 成对引号会被剥掉：用户输入 "猫" 与 猫 是同一意图 —— 5.4.4 第 0 条把成对引号
// 摘出后仍要分词，单字短语退化成单字查询是合理语义，不该因此掉进 FTS 的空结果。
func singleCJKQuery(q string) (rune, bool) {
	s := strings.TrimSpace(q)
	for len(s) >= 2 {
		first, last := s[0], s[len(s)-1]
		if (first == '"' && last == '"') || (first == '\'' && last == '\'') {
			s = strings.TrimSpace(s[1 : len(s)-1])
			continue
		}
		break
	}
	rs := []rune(s)
	if len(rs) != 1 {
		return 0, false
	}
	if bigram.RuneClass(rs[0]) != bigram.ClassCJK {
		return 0, false
	}
	return rs[0], true
}

// likeEscape 转义 LIKE 的通配符。单字 CJK 本身不会命中这些字符，
// 但转义是入口处的硬约束：将来放宽判定条件时不会突然出现"搜 % 返回全库"。
// 实现复用 tagService.go 的同名函数（前缀补全已在用），不重复造第二份。

// searchSingleCJK 是单字 CJK 查询的唯一实现。
//
// 与 FTS 路径保持**同一套过滤语义**（5.4.3.1）：deleted_at IS NULL、可选的
// folderId / tagId、total 上限 1000、hasMore 判定、offset 硬上限（上游已校验）。
// 搜索仍**不排除归档**（4.10：归档笔记要出现并带"已归档"徽标）。
func searchSingleCJK(ctx context.Context, d *sql.DB, p SearchParams, r rune) (*SearchResult, error) {
	pat := "%" + likeEscape(string(r)) + "%"
	where := ` FROM notes n WHERE n.deleted_at IS NULL`
	args := make([]interface{}, 0, 5)
	if p.FolderID != nil {
		where += ` AND n.folder_id = ?`
		args = append(args, *p.FolderID)
	}
	if p.TagID != nil {
		where += ` AND EXISTS (SELECT 1 FROM note_tags WHERE note_id = n.id AND tag_id = ?)`
		args = append(args, *p.TagID)
	}
	if p.Scope == "title" {
		where += ` AND n.title LIKE ? ESCAPE '\'`
		args = append(args, pat)
	} else {
		where += ` AND (n.title LIKE ? ESCAPE '\' OR n.content LIKE ? ESCAPE '\')`
		args = append(args, pat, pat)
	}

	// total 与列表必须施加同一套过滤，且统计同样封顶（5.4.3.1 第 1 条）。
	total := 0
	totalArgs := append(append([]interface{}{}, args...), SearchTotalCap+1) //nolint:gocritic
	if err := d.QueryRowContext(ctx,
		`SELECT count(*) FROM (SELECT n.id`+where+` LIMIT ?)`, totalArgs...).Scan(&total); err != nil {
		return nil, err
	}
	hasMore := total > SearchTotalCap
	if hasMore {
		total = SearchTotalCap
	}

	// P6：与 FTS 主路径共用同一份有界缓存（key 含查询串，天然隔离），
	// 先缓存完整有序结果集（最多 1200 条），再按 offset/limit 切片。
	cacheKey := searchCacheKey(p)
	items, ok := getSearchCache(cacheKey)
	if !ok {
		listArgs := append(append([]interface{}{}, args...), searchCacheMaxRows) //nolint:gocritic
		rows, err := d.QueryContext(ctx,
			`SELECT n.uid, n.title, n.is_archived, n.content`+where+`
			 ORDER BY n.updated_at DESC, n.id DESC
			 LIMIT ?`, listArgs...)
		if err != nil {
			return nil, err
		}
		defer func() { _ = rows.Close() }()

		items = []SearchItem{}
		for rows.Next() {
			var uid, title, content string
			var arch int
			if err := rows.Scan(&uid, &title, &arch, &content); err != nil {
				return nil, err
			}
			excerpt, matches := singleCJKExcerpt(title, content, r)
			items = append(items, SearchItem{
				UID: uid, Title: title, Excerpt: excerpt, Matches: matches,
				// 无相关性分数：LIKE 路径没有 bm25。给 0 而不是编一个假分数，
				// 前端排序恒用服务端顺序，不会因为 0 而错乱。
				Score: 0, IsArchived: arch != 0,
			})
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		putSearchCache(cacheKey, items)
	}
	out := sliceSearchItems(items, p.Offset, p.Limit)
	return &SearchResult{Data: out, Total: total, HasMore: hasMore}, nil
}

// singleCJKExcerpt 构造"命中字附近的纯文本摘要 + 码点区间"。
//
// 与 FTS 路径同一条 XSS 纪律（5.4.3.1）：**只返回纯文本 + 偏移量**，
// 永不拼 HTML。区间是相对最终 excerpt（含省略号）的码点下标。
func singleCJKExcerpt(title, content string, r rune) (string, []SearchMatch) {
	// 正文优先；正文里没有（只在标题命中）时退到标题，避免摘要区一片空白。
	for _, src := range []string{content, title} {
		rs := []rune(src)
		at := -1
		for i, c := range rs {
			if c == r {
				at = i
				break
			}
		}
		if at < 0 {
			continue
		}
		start := at - singleCJKWindow
		if start < 0 {
			start = 0
		}
		end := at + singleCJKWindow + 1
		if end > len(rs) {
			end = len(rs)
		}

		var b strings.Builder
		off := 0
		if start > 0 {
			b.WriteString("…")
			off = 1
		}
		matches := []SearchMatch{}
		for i := start; i < end; i++ {
			if rs[i] == r {
				matches = append(matches, SearchMatch{Start: off + i - start, End: off + i - start + 1})
			}
		}
		b.WriteString(string(rs[start:end]))
		if end < len(rs) {
			b.WriteString("…")
		}
		if matches == nil {
			matches = []SearchMatch{}
		}
		return b.String(), matches
	}
	return "", []SearchMatch{}
}
