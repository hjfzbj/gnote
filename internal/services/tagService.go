package services

import (
	"context"
	"database/sql"
	"strings"

	"notes/internal/apierr"
	"notes/internal/db"
)

// 标签（5.15.2）的 services 层实现。
//
// **层级标签是纯前端表达**：tags.name 存完整字符串（如 `工作/会议`），后端不解析
// `/`；筛选父标签时按前缀 `LIKE '工作/%'` 命中整棵子树。**重命名父标签不自动改
// 子标签** —— 级联改写会把"改个名字"变成影响 N 条数据的批量写操作，收益不抵风险。

// Tag 是标签及其关联笔记数。
type Tag struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Color     string `json:"color"`
	NoteCount int    `json:"noteCount"`
}

// tagMaxAutocomplete 是 5.15.2 的自动补全上限（≤ 20 条）。
const tagMaxAutocomplete = 20

// likeEscape 转义 LIKE 的通配符，避免前缀里含 % / _ 时命中错行。
//
// 不转义的表现很隐蔽：用户输入 `_` 当标签前缀时会匹配**任意单字符**，
// 补全列表出现一堆看似无关的结果。
func likeEscape(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}

// ListTags 标签列表；q 非空时按前缀补全并返回至多 20 条。
//
// noteCount 只统计**未软删除**的笔记 —— 回收站里的笔记不该让标签看起来还有内容。
func ListTags(ctx context.Context, d *sql.DB, q string) ([]Tag, error) {
	var rows *sql.Rows
	var err error
	// P7：LEFT JOIN + GROUP BY 一次算出全部标签的笔记数。
	// 旧的相关标量子查询会对每个标签扫一遍 note_tags ⋈ notes；标签数量
	// 与自动补全无关时（全量列表）成本是 O(标签数 × 关联行数)。
	// LIMIT 仍作用在分组之后，补全最多 20 条的口径不变。
	sel := `SELECT t.id, t.name, COALESCE(t.color, ''), count(n.id) AS note_count
	          FROM tags t
	          LEFT JOIN note_tags nt ON nt.tag_id = t.id
	          LEFT JOIN notes n ON n.id = nt.note_id AND n.deleted_at IS NULL`
	if q != "" {
		rows, err = d.QueryContext(ctx, sel+` WHERE t.name LIKE ? ESCAPE '\'
	          GROUP BY t.id, t.name, t.color
	          ORDER BY t.name LIMIT ?`, likeEscape(q)+"%", tagMaxAutocomplete)
	} else {
		rows, err = d.QueryContext(ctx, sel+`
	          GROUP BY t.id, t.name, t.color
	          ORDER BY t.name`)
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []Tag{}
	for rows.Next() {
		var t Tag
		if err := rows.Scan(&t.ID, &t.Name, &t.Color, &t.NoteCount); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// CreateTag 新建标签。name 有 UNIQUE 约束，冲突返回 409。
func CreateTag(ctx context.Context, d *sql.DB, name, color, now string) (*Tag, error) {
	if strings.TrimSpace(name) == "" {
		return nil, apierr.New(apierr.InvalidArgument, "标签名不能为空")
	}
	var id int64
	err := db.WithWriteTx(ctx, d, func(conn *sql.Conn) error {
		// 显式预检（理由同 CreateNote：不依赖驱动的 UNIQUE 报错文本）
		var dup int
		if err := conn.QueryRowContext(ctx,
			`SELECT count(*) FROM tags WHERE name = ?`, name).Scan(&dup); err != nil {
			return err
		}
		if dup > 0 {
			return apierr.New(apierr.AlreadyExists, "标签名已存在")
		}
		res, err := conn.ExecContext(ctx,
			`INSERT INTO tags(name, color, created_at) VALUES(?, ?, ?)`, name, color, now)
		if err != nil {
			if strings.Contains(err.Error(), "UNIQUE") {
				return apierr.New(apierr.AlreadyExists, "标签名已存在")
			}
			return err
		}
		id, err = res.LastInsertId()
		return err
	})
	if err != nil {
		return nil, err
	}
	return &Tag{ID: id, Name: name, Color: color}, nil
}

// UpdateTag 改名 / 改色。
//
// **不级联改写子标签**（5.15.2）：`工作/会议` 的父标签改成 `职场` 后，子标签
// 仍是 `工作/会议`。改名后如需归拢，由用户手动改子标签。
func UpdateTag(ctx context.Context, d *sql.DB, id int64, name string, color *string) (*Tag, error) {
	if strings.TrimSpace(name) == "" {
		return nil, apierr.New(apierr.InvalidArgument, "标签名不能为空")
	}
	err := db.WithWriteTx(ctx, d, func(conn *sql.Conn) error {
		var dup int
		if err := conn.QueryRowContext(ctx,
			`SELECT count(*) FROM tags WHERE name = ? AND id <> ?`, name, id).Scan(&dup); err != nil {
			return err
		}
		if dup > 0 {
			return apierr.New(apierr.AlreadyExists, "标签名已存在")
		}
		res, err := conn.ExecContext(ctx,
			`UPDATE tags SET name = ?, color = COALESCE(?, color) WHERE id = ?`, name, color, id)
		if err != nil {
			if strings.Contains(err.Error(), "UNIQUE") {
				return apierr.New(apierr.AlreadyExists, "标签名已存在")
			}
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return apierr.New(apierr.NotFound, "标签不存在")
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &Tag{ID: id, Name: name}, nil
}

// DeleteTag 删除标签：级联删除 note_tags 关联行，**不删除笔记**。
func DeleteTag(ctx context.Context, d *sql.DB, id int64) error {
	return db.WithWriteTx(ctx, d, func(conn *sql.Conn) error {
		res, err := conn.ExecContext(ctx, `DELETE FROM tags WHERE id = ?`, id)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return apierr.New(apierr.NotFound, "标签不存在")
		}
		return nil
	})
}
