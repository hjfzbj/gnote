package services

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"notes/internal/apierr"
	"notes/internal/db"
)

// Template 是 5.15.3 的模板对象。
type Template struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Content   string `json:"content"`
	IsBuiltin bool   `json:"isBuiltin"`
	CreatedAt string `json:"createdAt"`
}

// builtins 是首次启动写入的四份内置模板（5.15.3）。
//
// **必须是纯 GFM**：不含任何非 GFM 语法（不用 frontmatter、不用自定义容器），
// 否则模板渲染管线（5.3）会产出与正文不一致的结果。
//
// 变量只有 5.2.4 定义的四个：`{{date}}` / `{{time}}` / `{{title}}` / `{{folder}}`，
// 替换由**前端**在选择模板后立即完成（替换只发生一次，不持久化模板来源关系到正文）。
var builtins = []struct{ name, content string }{
	{"空白", ""},
	{"会议记录", `# {{title}}

- 日期：{{date}} {{time}}
- 参会：
- 议题：

## 结论

## 待办

- [ ] `},
	{"读书笔记", `# {{title}}

- 作者：
- 记录日期：{{date}}
- 分类：{{folder}}

## 摘录

> 

## 我的想法

`},
	{"每日复盘", `# {{date}} 复盘

## 今日完成

- [ ] 

## 遇到的问题

## 明日计划

- [ ] 
`},
}

// EnsureBuiltinTemplates 在首次启动时写入四份内置模板。
//
// 【审查修正 F6】种子化的条件是"**templates 表为空**"，不是"按 name 逐份判重"。
//
// 原实现按 name 判重，于是用户删掉「空白」后下一次启动它又回来了 ——
// 用户视角就是"删不掉"，比为此引入一张"已删除内置模板"黑名单表更糟。
// 改成按整表判空后：删掉 1～3 份 → 表非空 → 不再复活；只有用户主动清空
// （一份都不剩）才重新种子化，此时"零模板"确实需要兜底。零新增表、零新增列。
//
// templates.name 上没有 UNIQUE 约束（见 7.1），故不能用 INSERT OR IGNORE 取巧。
func EnsureBuiltinTemplates(ctx context.Context, d *sql.DB, now string) error {
	return db.WithWriteTx(ctx, d, func(conn *sql.Conn) error {
		var total int
		if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM templates`).Scan(&total); err != nil {
			return err
		}
		if total > 0 {
			return nil // 用户已改动过模板集合，不再种子化
		}
		for _, b := range builtins {
			if _, err := conn.ExecContext(ctx,
				`INSERT INTO templates(name, content, is_builtin, created_at)
				 VALUES(?, ?, 1, ?)`, b.name, b.content, now); err != nil {
				return err
			}
		}
		return nil
	})
}

// ListTemplates 返回全部模板。
func ListTemplates(ctx context.Context, d *sql.DB) ([]Template, error) {
	rows, err := d.QueryContext(ctx,
		`SELECT id, name, content, is_builtin, created_at FROM templates ORDER BY is_builtin DESC, id ASC`)
	if err != nil {
		return nil, fmt.Errorf("查询模板失败: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := []Template{}
	for rows.Next() {
		var t Template
		var isBuiltin int
		if err := rows.Scan(&t.ID, &t.Name, &t.Content, &isBuiltin, &t.CreatedAt); err != nil {
			return nil, err
		}
		t.IsBuiltin = isBuiltin != 0
		out = append(out, t)
	}
	return out, rows.Err()
}

// CreateTemplate 创建模板，返回新 id。正文必须是纯 GFM（5.15.3）。
func CreateTemplate(ctx context.Context, d *sql.DB, name, content, now string) (int64, error) {
	name = trimName(name)
	if name == "" {
		return 0, apierr.New(apierr.InvalidArgument, "模板名称不能为空")
	}
	var id int64
	err := db.WithWriteTx(ctx, d, func(conn *sql.Conn) error {
		res, err := conn.ExecContext(ctx,
			`INSERT INTO templates(name, content, is_builtin, created_at) VALUES(?, ?, 0, ?)`,
			name, content, now)
		if err != nil {
			return err
		}
		id, err = res.LastInsertId()
		return err
	})
	if err != nil {
		return 0, err
	}
	return id, nil
}

// UpdateTemplate 修改模板名与正文。
func UpdateTemplate(ctx context.Context, d *sql.DB, id int64, name, content string) error {
	if name != "" {
		name = trimName(name)
		if name == "" {
			return apierr.New(apierr.InvalidArgument, "模板名称不能为空")
		}
	}
	return db.WithWriteTx(ctx, d, func(conn *sql.Conn) error {
		if name == "" {
			// 只改正文。
			_, err := conn.ExecContext(ctx, `UPDATE templates SET content = ? WHERE id = ?`, content, id)
			return err
		}
		_, err := conn.ExecContext(ctx,
			`UPDATE templates SET name = ?, content = ? WHERE id = ?`, name, content, id)
		return err
	})
}

// DeleteTemplate 删除模板。
//
// 内置模板**同样允许删除**：5.15.3 的 CRUD 表未排除它们，`is_builtin` 只标记来源。
// 删除后**不会复活**（EnsureBuiltinTemplates 只在整表为空时种子化，见该函数注释）。
func DeleteTemplate(ctx context.Context, d *sql.DB, id int64) error {
	return db.WithWriteTx(ctx, d, func(conn *sql.Conn) error {
		res, err := conn.ExecContext(ctx, `DELETE FROM templates WHERE id = ?`, id)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return apierr.New(apierr.NotFound, "模板不存在")
		}
		return nil
	})
}

// LoadTemplate 读取单个模板。
func LoadTemplate(ctx context.Context, d *sql.DB, id int64) (*Template, error) {
	var t Template
	var isBuiltin int
	err := d.QueryRowContext(ctx,
		`SELECT id, name, content, is_builtin, created_at FROM templates WHERE id = ?`, id).
		Scan(&t.ID, &t.Name, &t.Content, &isBuiltin, &t.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apierr.New(apierr.NotFound, "模板不存在")
	}
	if err != nil {
		return nil, err
	}
	t.IsBuiltin = isBuiltin != 0
	return &t, nil
}
