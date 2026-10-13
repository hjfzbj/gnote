package services

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"notes/internal/apierr"
)

// 本文件是 5.2（笔记核心功能）的 services 层实现。
//
// 覆盖 M2.2：笔记 CRUD、游标分页列表（5.2.1 / 3.3）、回收站（5.2.2）、
// 乐观锁并发（3.1）、复制 / 合并 / 批量操作。

// ── 数据结构 ─────────────────────────────────────────────────────────

// TagRef 是笔记上挂载的标签的轻量引用（列表与详情共用）。
type TagRef struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Color string `json:"color,omitempty"`
}

// NoteListItem 是 5.2.1 的**四份模板统一字段**。
//
// 只取 metadata 的 icon / cover 两个 key，不返回整个 metadata —— 一页 50 条
// 全部回传会显著放大响应体，而卡片只需要这两项。
type NoteListItem struct {
	ID         int64    `json:"id"`
	UID        string   `json:"uid"`
	Title      string   `json:"title"`
	Excerpt    string   `json:"excerpt"`
	IsPinned   bool     `json:"isPinned"`
	IsFavorite bool     `json:"isFavorite"`
	IsArchived bool     `json:"isArchived"`
	Icon       *string  `json:"icon"`
	Cover      *string  `json:"cover"`
	FolderID   *int64   `json:"folderId"`
	CreatedAt  string   `json:"createdAt"`
	UpdatedAt  string   `json:"updatedAt"`
	Version    int      `json:"version"`
	Tags       []TagRef `json:"tags"`
}

// Note 是单篇笔记的完整形态。
//
// **DeletedAt 必须出现在响应里**（6.2）：回收站中的笔记为非空，`null` 表示不在
// 回收站，前端据此判定只读态（4.10），不另加状态字段。
type Note struct {
	ID         int64           `json:"id"`
	UID        string          `json:"uid"`
	Title      string          `json:"title"`
	Content    string          `json:"content"`
	Metadata   json.RawMessage `json:"metadata"`
	FolderID   *int64          `json:"folderId"`
	IsPinned   bool            `json:"isPinned"`
	IsFavorite bool            `json:"isFavorite"`
	IsArchived bool            `json:"isArchived"`
	DeletedAt  *string         `json:"deletedAt"`
	Version    int             `json:"version"`
	WordCount  int             `json:"wordCount"`
	CreatedAt  string          `json:"createdAt"`
	UpdatedAt  string          `json:"updatedAt"`
	Tags       []TagRef        `json:"tags"`
}

// TrashItem 是回收站列表项（5.2.2）。
//
// 5.2.1 明文要求：**回收站列表走的也是同一套字段定义**（"四份模板之外的其他列表
// 端点同样需要……筛选不改变 SELECT 列表 —— 否则会出现'在全部笔记里能看到封面，
// 在回收站里看不到'的不一致"）。因此这里**嵌入 NoteListItem**，不另起一套精简字段。
//
// 在此之上再补 6.2 要求的三个字段，缺一不可：DeletedAt、RemainingDays、
// TrashRetainDays。前端靠它们渲染卡片上的"删除时间 + 剩余天数"（4.10）。
type TrashItem struct {
	NoteListItem
	DeletedAt       string `json:"deletedAt"`
	RemainingDays   int    `json:"remainingDays"`
	TrashRetainDays int    `json:"trashRetainDays"`
}

// ListParams 是 GET /api/notes 的查询参数（6.2）。
type ListParams struct {
	Cursor   string
	Limit    int
	Sort     ListSort
	Desc     bool
	FolderID *int64
	TagID    *int64
	Filter   string
	From     string
	To       string
}

// ── 5.2.1 摘要清洗 ───────────────────────────────────────────────────

var (
	reImage    = regexp.MustCompile(`!\[([^\]]*)\]\([^)]*\)`)
	reLink     = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`)
	reLeadMark = regexp.MustCompile(`^[\s>#*+\-]*`)
	reTaskBox  = regexp.MustCompile(`^\[[ xX]\]\s*`)
	reEmph     = regexp.MustCompile("[`*_]")
	reSpace    = regexp.MustCompile(`\s+`)
)

// cleanExcerpt 对 substr(content,1,200) 做一次轻量清洗（5.2.1）。
//
// 不清洗的话卡片上会直接显示 `## 标题`、`![](...)` 这类原始标记。
// 这是 O(200) 的纯字符串操作，不进数据库、不改 content。
func cleanExcerpt(s string) string {
	s = reImage.ReplaceAllString(s, "$1")
	s = reLink.ReplaceAllString(s, "$1")
	lines := strings.Split(s, "\n")
	for i, ln := range lines {
		ln = reLeadMark.ReplaceAllString(ln, "")
		ln = reTaskBox.ReplaceAllString(ln, "")
		lines[i] = ln
	}
	s = strings.Join(lines, " ")
	s = reEmph.ReplaceAllString(s, "")
	return strings.TrimSpace(reSpace.ReplaceAllString(s, " "))
}

// codePoints 返回正文的 Unicode 码点数（5.8.2：word_count 按码点统计）。
func codePoints(s string) int { return utf8.RuneCountInString(s) }

// ExcerptOf 供 ?fields=excerpt 复用同一套摘要规则（6.2 的悬停预览）。
func ExcerptOf(content string) string { return cleanExcerpt(content[:min(len(content), 200)]) }

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// ── 列表 ─────────────────────────────────────────────────────────────

// sortColumn 返回该 sort 的排序列（title 需 COLLATE NOCASE 才能命中索引）。
func sortColumn(s ListSort) string {
	switch s {
	case SortCreated:
		return "created_at"
	case SortTitle:
		return "title COLLATE NOCASE"
	default:
		return "updated_at"
	}
}

// ListNotes 返回一页笔记与下一页游标（3.3）。
//
// 多取一条判断是否还有下一页：len(items) == limit+1 时截断并把最后一条
// （即被截断的那条的前一条）作为游标。
func ListNotes(ctx context.Context, d *sql.DB, p ListParams) ([]NoteListItem, *string, error) {
	spec := sortSpecOf(p.Sort)
	cur, ae := DecodeCursor(p.Cursor, spec)
	if ae != nil {
		return nil, nil, ae
	}

	where := []string{"deleted_at IS NULL"}
	var args []interface{}
	switch p.Filter {
	case "", "all":
		where = append(where, "is_archived = 0")
	case "archived":
		where = append(where, "is_archived = 1")
	case "favorite":
		// 【审查修正 M3.2-R1】4.10 的 chip 表原文：收藏 / 置顶是"在**全部**基础上
		// 叠加 is_favorite=1 / is_pinned=1（**同样不含归档**）"。
		//
		// 此前只加 is_favorite = 1，漏了 is_archived = 0，于是"已归档 + 已收藏"的
		// 笔记会出现在收藏筛选里 —— 与 4.10 明写的"归档笔记不会出现在全部里，
		// 也不会与筛选叠加出现"直接冲突，且用户会据此以为归档失败。
		// 该缺陷不报错、分页也正常，只有"归档后仍能在收藏里看到它"才暴露。
		where = append(where, "is_archived = 0", "is_favorite = 1")
	case "pinned":
		where = append(where, "is_archived = 0", "is_pinned = 1")
	default:
		return nil, nil, apierr.New(apierr.InvalidArgument, "未知 filter: "+p.Filter)
	}
	if p.FolderID != nil {
		where = append(where, "folder_id = ?")
		args = append(args, *p.FolderID)
	}
	if p.TagID != nil {
		// 用 EXISTS 而不是 LEFT JOIN：JOIN 会让带 3 个标签的笔记占 3 行，
		// 行值游标因此重复或漏行（5.2.1 明令禁止）。
		where = append(where,
			"EXISTS (SELECT 1 FROM note_tags nt WHERE nt.note_id = notes.id AND nt.tag_id = ?)")
		args = append(args, *p.TagID)
	}
	if p.From != "" {
		where = append(where, "created_at >= ?")
		args = append(args, p.From)
	}
	if p.To != "" {
		where = append(where, "created_at <= ?")
		args = append(args, p.To)
	}
	op := "<"
	if !p.Desc {
		op = ">"
	}
	if len(cur) > 0 {
		// 5.2.1：**sort=title 必须用展开式 OR，不得用行值比较**。
		// 原文：SQLite 对 `(a COLLATE X, b) > (?, ?)` 形式的 COLLATE 绑定支持不明确，
		// 展开式 OR 语义确定、可验证。updated / created 无 COLLATE，仍用行值比较。
		if p.Sort == SortTitle {
			where = append(where,
				fmt.Sprintf("( %s %s ? OR (%s = ? AND id %s ?) )", sortColumn(p.Sort), op, sortColumn(p.Sort), op))
			args = append(args, cur[0], cur[0], cur[1])
		} else {
			where = append(where, fmt.Sprintf("(%s, id) %s (?, ?)", sortColumn(p.Sort), op))
			args = append(args, cur[0], cur[1])
		}
	}

	dir := "DESC"
	if !p.Desc {
		dir = "ASC"
	}
	q := fmt.Sprintf(`SELECT id, uid, title,
       substr(content, 1, 200)  AS excerpt,
       is_pinned, is_favorite, is_archived,
       json_extract(metadata, '$.icon')  AS icon,
       json_extract(metadata, '$.cover') AS cover,
       folder_id, created_at, updated_at, version
FROM notes
WHERE %s
ORDER BY %s %s, id %s
LIMIT ?`, strings.Join(where, " AND "), sortColumn(p.Sort), dir, dir)
	args = append(args, p.Limit+1)

	rows, err := d.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = rows.Close() }()

	items := []NoteListItem{}
	for rows.Next() {
		var it NoteListItem
		var icon, cover sql.NullString
		var folderID sql.NullInt64
		var pinned, fav, arch int
		if err := rows.Scan(&it.ID, &it.UID, &it.Title, &it.Excerpt, &pinned, &fav, &arch,
			&icon, &cover, &folderID, &it.CreatedAt, &it.UpdatedAt, &it.Version); err != nil {
			return nil, nil, err
		}
		it.IsPinned, it.IsFavorite, it.IsArchived = pinned != 0, fav != 0, arch != 0
		if icon.Valid {
			v := icon.String
			it.Icon = &v
		}
		if cover.Valid {
			v := cover.String
			it.Cover = &v
		}
		if folderID.Valid {
			v := folderID.Int64
			it.FolderID = &v
		}
		it.Excerpt = cleanExcerpt(it.Excerpt)
		it.Tags = []TagRef{}
		items = append(items, it)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}

	var next *string
	if len(items) > p.Limit {
		items = items[:p.Limit]
		last := items[len(items)-1]
		var curVals []interface{}
		switch p.Sort {
		case SortCreated:
			curVals = []interface{}{last.CreatedAt, last.ID}
		case SortTitle:
			curVals = []interface{}{last.Title, last.ID}
		default:
			curVals = []interface{}{last.UpdatedAt, last.ID}
		}
		c, err := EncodeCursor(curVals)
		if err != nil {
			return nil, nil, err
		}
		next = &c
	}

	if err := attachTags(ctx, d, items); err != nil {
		return nil, nil, err
	}
	return items, next, nil
}

// attachTags 是 5.2.1 的关联数据取数策略：每页**一次**批量二次查询，禁止 JOIN。
func attachTags(ctx context.Context, d *sql.DB, items []NoteListItem) error {
	if len(items) == 0 {
		return nil
	}
	ids := make([]interface{}, 0, len(items))
	idx := make(map[int64]int, len(items))
	for i, it := range items {
		ids = append(ids, it.ID)
		idx[it.ID] = i
	}
	q := fmt.Sprintf(`SELECT nt.note_id, t.id, t.name, COALESCE(t.color, '')
FROM note_tags nt JOIN tags t ON t.id = nt.tag_id
WHERE nt.note_id IN (%s)
ORDER BY t.name`, placeholders(len(ids)))
	rows, err := d.QueryContext(ctx, q, ids...)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var noteID int64
		var tr TagRef
		if err := rows.Scan(&noteID, &tr.ID, &tr.Name, &tr.Color); err != nil {
			return err
		}
		if i, ok := idx[noteID]; ok {
			items[i].Tags = append(items[i].Tags, tr)
		}
	}
	return rows.Err()
}

// placeholders 生成 "?,?,?"（批量 IN 查询用）。
func placeholders(n int) string {
	if n <= 0 {
		return ""
	}
	return strings.TrimRight(strings.Repeat("?,", n), ",")
}
