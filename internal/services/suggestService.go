package services

// 5.13 链接补全的**服务端检索**与 wiki 链接的标题解析（第六十九轮）。
//
// 【为什么补全必须走服务端】
// 之前的实现是「打开笔记时拉一页标题（limit=50）缓存起来，本地 contains 过滤」。
// 这在"笔记很多"时是**静默失效**：第 51 篇之后的笔记永远不出现在候选里，用户
// 打了全名也搜不到，且界面不会给出任何提示 —— 表现就是"这个功能有时候好用
// 有时候不好用"。补全的对象是**全库**，不是"最近那 50 篇"，口径必须对。
//
// 【为什么不做全量子序列匹配】
// 真正的模糊匹配（"项报" → "项目周报"）需要把全库标题读进内存。SQLite 没有
// 子序列算子，硬做只能全表扫描 + Go 侧打分，每敲一个键一次 —— 在几千篇时
// 是几十毫秒的低频抖动，在几万篇时直接卡顿。这里的取舍：
//   · SQL 侧用 `instr` 做**子串**命中（覆盖绝大多数输入）；
//   · 不足上限时补入"最近更新"作为候选池（给前端的子序列打分留出空间）；
//   · 前端的排序与过滤是纯内存的，不额外发请求。

import (
	"context"
	"database/sql"
	"strings"
)

// SuggestItem 是 `[[` 补全的一条候选。
type SuggestItem struct {
	UID   string `json:"uid"`
	Title string `json:"title"`
}

const (
	suggestDefaultLimit = 20
	suggestMaxLimit     = 50
	// resolveMaxTitles 是单次标题解析的上限。一篇文档里超过 200 个 wiki 链接
	// 已经很反常；设上限是为了让端点在异常输入下仍是线性开销。
	resolveMaxTitles = 200
)

// SuggestNotes 为链接补全提供候选（GET /api/notes/suggest）。
//
// q 为空时返回"最近更新"（刚打开补全框、还没输入时的默认候选，与 Obsidian
// 的 `[[` 空输入行为一致）。
func SuggestNotes(ctx context.Context, d *sql.DB, q string, limit int) ([]SuggestItem, error) {
	if limit <= 0 {
		limit = suggestDefaultLimit
	}
	if limit > suggestMaxLimit {
		limit = suggestMaxLimit
	}
	out := make([]SuggestItem, 0, limit)
	seen := make(map[string]bool, limit)
	add := func(uid, title string) bool {
		if uid == "" || seen[uid] || len(out) >= limit {
			return false
		}
		seen[uid] = true
		out = append(out, SuggestItem{UID: uid, Title: title})
		return true
	}

	q = strings.TrimSpace(q)
	if q != "" {
		// `lower` 在 SQLite 里只对 ASCII 生效 —— 中文本来就没有大小写，不影响；
		// 英文标题的大小写不敏感匹配靠它。aliases 是空格分隔的拼串（不是 JSON），
		// 用前后空格包裹后 instr 才是"整词命中"，否则 `go` 会命中 `django`。
		lq := strings.ToLower(q)
		rows, err := d.QueryContext(ctx,
			`SELECT uid, title FROM notes
			  WHERE deleted_at IS NULL
			    AND (instr(lower(title), ?) > 0
			         OR instr(' ' || lower(aliases) || ' ', ' ' || ? || ' ') > 0)
			  ORDER BY CASE
			             WHEN substr(lower(trim(title)), 1, length(?)) = ? THEN 0
			             WHEN instr(lower(title), ?) > 0 THEN 1
			             ELSE 2
			           END,
			           updated_at DESC, id
			  LIMIT ?`, lq, lq, lq, lq, lq, limit)
		if err != nil {
			return nil, err
		}
		if err := collectSuggest(rows, add); err != nil {
			return nil, err
		}
	}

	// 补足"最近更新"：既是空查询的默认候选，也是**子序列跳字匹配**的候选池
	// （服务端只做子串，跳字交给前端打分 —— 见文件头注释）。
	if len(out) < limit {
		rows, err := d.QueryContext(ctx,
			`SELECT uid, title FROM notes
			  WHERE deleted_at IS NULL
			  ORDER BY is_pinned DESC, updated_at DESC, id
			  LIMIT ?`, limit)
		if err != nil {
			return nil, err
		}
		if err := collectSuggest(rows, add); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// collectSuggest 把结果集灌进 add（add 自己负责去重与截断）。
func collectSuggest(rows *sql.Rows, add func(uid, title string) bool) error {
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var uid, title string
		if err := rows.Scan(&uid, &title); err != nil {
			return err
		}
		add(uid, title)
	}
	return rows.Err()
}

// ResolveTitles 把一批标题解析成 uid（POST /api/notes/resolve-titles）。
//
// 服务对象是**预览渲染**：正文里写的是 `[[标题]]`，而 DOM 里的 `<a>` 需要
// `/note/<uid>`。渲染发生在浏览器，它没有全库标题表，只能问服务端。
//
// 返回值只包含**解析成功**的条目（未命中的不出现在 map 里）—— 调用方据此把
// 悬空链接画成虚线块，而不是伪造一个指向 404 的 href。
func ResolveTitles(ctx context.Context, d *sql.DB, titles []string) (map[string]string, error) {
	out := make(map[string]string, len(titles))
	if len(titles) > resolveMaxTitles {
		titles = titles[:resolveMaxTitles]
	}
	for _, t := range titles {
		t = strings.TrimSpace(t)
		if t == "" {
			continue
		}
		if _, ok := out[t]; ok {
			continue
		}
		_, uid, err := lookupNoteByTitle(ctx, d, t)
		if err != nil {
			return nil, err
		}
		if uid != "" {
			out[t] = uid
		}
	}
	return out, nil
}
