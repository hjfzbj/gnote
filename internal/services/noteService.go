package services

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"notes/internal/apierr"
	"notes/internal/db"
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
	// TagPrefix 是 5.15.2 层级标签的子树命中：命中该标签**及其全部子标签**
	// （`工作` → `工作` + `工作/会议` + `工作/会议/周会` …）。
	// 与 TagID 互斥（同时传时二者为 AND，前端不会这么做）。
	TagPrefix string
	Filter    string
	From      string
	To        string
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
	// 9.7 运行期自检：列表是 9.2 明列的热路径（1 万行列表面 P95 < 50 ms），整段计一次时。
	// `ListSort` 是**命名**字符串类型（`type ListSort string`），与无类型常量
	// 相加的结果是 `ListSort` 而非 `string`，不能直接传给 `stmt string` 形参
	// （两个都是命名类型，不满足"至少一个非命名"的可赋值条件）。显式转换。
	defer db.NoteSlowQuery(time.Now(), "notes/list", "LIST notes sort="+string(p.Sort))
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
	if p.TagPrefix != "" {
		/*
		 * 【M3 第 4 批 · UI 修复】层级标签的**子树命中**（5.15.2）。
		 *
		 * 原实现只能按 `tag_id` 精确匹配，于是点父标签只出直接挂在该标签下的
		 * 笔记，子标签（`工作/会议`）下的笔记一条都不出现 —— 用户点"工作"却
		 * 看不到任何会议笔记，会直接判定"按标签归类没做对"。
		 *
		 * 按 5.15.2 的口径用前缀命中整棵子树：`name = ?`（父标签自身也是个标签时
		 * 它自己挂的笔记也要算）`OR name LIKE '<前缀>/%'`。
		 *
		 * 用 `ESCAPE '\'` 并对前缀中的 `%` `_` `\` 做转义：标签名是用户输入，
		 * 不转义的话名为 `100%` 的标签会把 `%` 当通配符，命中范围失真。
		 * 成本：标签总量 ≤ 500，`tags.name` 上有 UNIQUE 索引，可忽略。
		 */
		esc := likeEscape(p.TagPrefix)
		where = append(where,
			`EXISTS (SELECT 1 FROM note_tags nt JOIN tags t ON t.id = nt.tag_id
                 WHERE nt.note_id = notes.id AND (t.name = ? OR t.name LIKE ? ESCAPE '\'))`)
		args = append(args, p.TagPrefix, esc+"/%")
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
		// 【M3 第 4 批 · UI 修复】游标条件整体包一层 is_pinned 比较。
		//
		// ORDER BY 的前置键是 `is_pinned DESC`，游标的第一元素（cur[0]）就是
		// 上一页最后一条的 is_pinned。比较方向**固定为 `<`**（置顶段恒降序：
		// 从 1 走到 0 才是"往后翻"），**不随 `order=asc` 反转** —— 升序只是把
		// 内层排序键翻过来，置顶仍在最前。
		//
		// 内层两键比较沿用既有实现（5.2.1：sort=title 必须用展开式 OR，
		// 不得用行值比较 —— SQLite 对 `(a COLLATE X, b) > (?, ?)` 的 COLLATE
		// 绑定支持不明确）。内层参数从 cur[1] 起取。
		inner := ""
		var innerArgs []interface{}
		if p.Sort == SortTitle {
			inner = fmt.Sprintf("( %s %s ? OR (%s = ? AND id %s ?) )",
				sortColumn(p.Sort), op, sortColumn(p.Sort), op)
			innerArgs = []interface{}{cur[1], cur[1], cur[2]}
		} else {
			inner = fmt.Sprintf("(%s, id) %s (?, ?)", sortColumn(p.Sort), op)
			innerArgs = []interface{}{cur[1], cur[2]}
		}
		where = append(where, fmt.Sprintf(
			"( is_pinned < ? OR (is_pinned = ? AND %s) )", inner))
		// 占位符按出现顺序绑定：先 is_pinned（比较位与相等位各一次），再内层。
		args = append(args, cur[0], cur[0])
		args = append(args, innerArgs...)
	}

	dir := "DESC"
	if !p.Desc {
		dir = "ASC"
	}
	/*
	 * 【M3 第 4 批 · UI 修复】ORDER BY 前置 `is_pinned DESC`。
	 *
	 * 置顶 = "在当前列表内固定排最前"，这是**排序优先级**而非筛选维度：
	 *   · 用户选了"按修改时间"或"按标题"，置顶的仍然在最前 —— 这是"钉住"
	 *     这个词本身的语义，也是 Bear / Joplin / Apple Notes 的共同行为；
	 *   · 它**不随 `order` 反转**：升序时置顶若跑到最后，置顶就失去意义。
	 *
	 * 置顶因此与"收藏"彻底分工：收藏是**集合**（侧边栏入口，列出所有收藏），
	 * 置顶是**位置**（没有独立入口，只表现为排最前 + 卡片徽标）。二者不重复。
	 */
	q := fmt.Sprintf(`SELECT id, uid, title,
       substr(content, 1, 200)  AS excerpt,
       is_pinned, is_favorite, is_archived,
       json_extract(metadata, '$.icon')  AS icon,
       json_extract(metadata, '$.cover') AS cover,
       folder_id, created_at, updated_at, version
FROM notes
WHERE %s
ORDER BY is_pinned DESC, %s %s, id %s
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
		// 【M3 第 4 批 · UI 修复】游标首元素补 `is_pinned`：必须与 ORDER BY
		// 的排序键一一对应、顺序一致（3.3），ORDER BY 已前置 is_pinned DESC。
		pinVal := 0
		if last.IsPinned {
			pinVal = 1
		}
		var curVals []interface{}
		switch p.Sort {
		case SortCreated:
			curVals = []interface{}{pinVal, last.CreatedAt, last.ID}
		case SortTitle:
			curVals = []interface{}{pinVal, last.Title, last.ID}
		default:
			curVals = []interface{}{pinVal, last.UpdatedAt, last.ID}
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
