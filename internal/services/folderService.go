package services

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"notes/internal/apierr"
	"notes/internal/db"
)

// Folder 是 5.15.1 的文件夹视图对象。
//
// 管理对象一律用自增 id，不设 uid（7.3 的"uid 与 id 的分工"）：
// uid 是给笔记用的，因为离线新建要在客户端预生成；文件夹只在登录后由服务端创建。
type Folder struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	ParentID  *int64 `json:"parentId"`
	SortOrder int    `json:"sortOrder"`
	NoteCount int    `json:"noteCount"`
	IsSystem  bool   `json:"isSystem"`
}

// FolderNode 是树的节点（5.15.1：一次返回全树，个人场景 ≤ 数百，无需分页）。
type FolderNode struct {
	Folder
	Children []FolderNode `json:"children"`
}

// ListFolders 返回全树。
//
// 一次查询取全部行再内存建树，而不是逐层递归查询：文件夹总量 ≤ 1000，
// 递归查询会产生 N+1（9.3 明令禁止）。
func ListFolders(ctx context.Context, d *sql.DB) ([]FolderNode, error) {
	rows, err := d.QueryContext(ctx, `
SELECT f.id, f.name, f.parent_id, f.is_system, f.sort_order,
       (SELECT count(*) FROM notes n WHERE n.folder_id = f.id AND n.deleted_at IS NULL) AS note_count
FROM folders f
ORDER BY f.sort_order ASC, f.id ASC`)
	if err != nil {
		return nil, fmt.Errorf("查询文件夹失败: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var all []Folder
	for rows.Next() {
		var f Folder
		var isSystem int
		if err := rows.Scan(&f.ID, &f.Name, &f.ParentID, &isSystem, &f.SortOrder, &f.NoteCount); err != nil {
			return nil, err
		}
		f.IsSystem = isSystem != 0
		all = append(all, f)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return buildTree(all), nil
}

// buildTree 把扁平列表组装成树。父节点缺失的行（孤儿）一律挂到根层，
// 保证"一次返回全树"不会因为某行数据异常而丢节点。
func buildTree(all []Folder) []FolderNode {
	byParent := make(map[int64][]Folder)
	var roots []Folder
	ids := make(map[int64]bool, len(all))
	for _, f := range all {
		ids[f.ID] = true
	}
	for _, f := range all {
		if f.ParentID == nil || !ids[*f.ParentID] {
			roots = append(roots, f)
			continue
		}
		byParent[*f.ParentID] = append(byParent[*f.ParentID], f)
	}
	var attach func(f Folder) FolderNode
	attach = func(f Folder) FolderNode {
		node := FolderNode{Folder: f, Children: []FolderNode{}}
		for _, c := range byParent[f.ID] {
			node.Children = append(node.Children, attach(c))
		}
		return node
	}
	out := make([]FolderNode, 0, len(roots))
	for _, r := range roots {
		out = append(out, attach(r))
	}
	return out
}

// CreateFolder 创建文件夹，返回新 id。
func CreateFolder(ctx context.Context, d *sql.DB, name string, parentID *int64, now string) (int64, error) {
	name = trimName(name)
	if name == "" {
		return 0, apierr.New(apierr.InvalidArgument, "文件夹名称不能为空")
	}
	var id int64
	err := db.WithWriteTx(ctx, d, func(conn *sql.Conn) error {
		if parentID != nil {
			ok, err := folderExists(ctx, conn, *parentID)
			if err != nil {
				return err
			}
			if !ok {
				return apierr.New(apierr.NotFound, "父文件夹不存在")
			}
		}
		var sortOrder int
		if err := conn.QueryRowContext(ctx,
			`SELECT COALESCE(max(sort_order) + 1, 0) FROM folders
			 WHERE parent_id IS ?`, parentID).Scan(&sortOrder); err != nil {
			return err
		}
		res, err := conn.ExecContext(ctx,
			`INSERT INTO folders(name, parent_id, is_system, sort_order, created_at)
			 VALUES(?, ?, 0, ?, ?)`, name, parentID, sortOrder, now)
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

// RenameFolder 重命名。系统文件夹（is_system=1，如收件箱）拒绝重命名，返回 400。
func RenameFolder(ctx context.Context, d *sql.DB, id int64, name string) error {
	name = trimName(name)
	if name == "" {
		return apierr.New(apierr.InvalidArgument, "文件夹名称不能为空")
	}
	return db.WithWriteTx(ctx, d, func(conn *sql.Conn) error {
		f, err := loadFolder(ctx, conn, id)
		if err != nil {
			return err
		}
		if f.IsSystem {
			return apierr.New(apierr.InvalidArgument, "系统文件夹不可重命名")
		}
		_, err = conn.ExecContext(ctx, `UPDATE folders SET name = ? WHERE id = ?`, name, id)
		return err
	})
}

// MoveFolder 移动文件夹。**校验不能移动到自身子树**（递归 CTE 检测环）。
func MoveFolder(ctx context.Context, d *sql.DB, id int64, parentID *int64) error {
	return db.WithWriteTx(ctx, d, func(conn *sql.Conn) error {
		if parentID != nil {
			if *parentID == id {
				return apierr.New(apierr.InvalidArgument, "不能移动到自身")
			}
			// 递归 CTE：从目标父节点一路向上走，若碰到 id 说明 id 是它的祖先 → 成环。
			var hit int
			err := conn.QueryRowContext(ctx, `
WITH RECURSIVE up(id, parent_id) AS (
    SELECT id, parent_id FROM folders WHERE id = ?
    UNION ALL
    SELECT f.id, f.parent_id FROM folders f JOIN up ON f.id = up.parent_id
)
SELECT count(*) FROM up WHERE id = ?`, *parentID, id).Scan(&hit)
			if err != nil {
				return err
			}
			if hit > 0 {
				return apierr.New(apierr.InvalidArgument, "不能移动到自身子树")
			}
		}
		f, err := loadFolder(ctx, conn, id)
		if err != nil {
			return err
		}
		if f.IsSystem {
			return apierr.New(apierr.InvalidArgument, "系统文件夹不可移动")
		}
		_, err = conn.ExecContext(ctx, `UPDATE folders SET parent_id = ? WHERE id = ?`, parentID, id)
		return err
	})
}

// ReorderFolder 同级重排。
//
// 服务端在一个事务内对该父节点下的**全部子节点**重排 sort_order（按新顺序连续重编号 0,1,2…）。
// 文件夹总量 ≤ 1000，单次重排 < 1 ms，**不需要间隙法或分数排名**（5.15.1）。
func ReorderFolder(ctx context.Context, d *sql.DB, id int64, beforeID, afterID *int64) error {
	if (beforeID == nil) == (afterID == nil) {
		return apierr.New(apierr.InvalidArgument, "beforeId 与 afterId 必须且只能提供一个")
	}
	return db.WithWriteTx(ctx, d, func(conn *sql.Conn) error {
		f, err := loadFolder(ctx, conn, id)
		if err != nil {
			return err
		}
		// 取该父节点下的当前兄弟（按现有顺序）。
		rows, err := conn.QueryContext(ctx,
			`SELECT id FROM folders WHERE parent_id IS ? ORDER BY sort_order ASC, id ASC`, f.ParentID)
		if err != nil {
			return err
		}
		var ids []int64
		for rows.Next() {
			var sid int64
			if err := rows.Scan(&sid); err != nil {
				_ = rows.Close()
				return err
			}
			ids = append(ids, sid)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		_ = rows.Close()

		// 把 id 从原位置摘出，再插到锚点前/后。
		var next []int64
		for _, sid := range ids {
			if sid == id {
				continue
			}
			next = append(next, sid)
		}
		anchor := beforeID
		after := false
		if anchor == nil {
			anchor = afterID
			after = true
		}
		pos := -1
		for i, sid := range next {
			if sid == *anchor {
				pos = i
				break
			}
		}
		if pos < 0 {
			return apierr.New(apierr.NotFound, "锚点文件夹不在同一层级")
		}
		if after {
			pos++
		}
		next = append(next[:pos], append([]int64{id}, next[pos:]...)...)

		st, err := conn.PrepareContext(ctx, `UPDATE folders SET sort_order = ? WHERE id = ?`)
		if err != nil {
			return err
		}
		defer func() { _ = st.Close() }()
		for i, sid := range next {
			if _, err := st.ExecContext(ctx, i, sid); err != nil {
				return err
			}
		}
		return nil
	})
}

// DeleteFolder 删除文件夹。
//
// 子文件夹递归删除由 parent_id 的 ON DELETE CASCADE 完成；其中的笔记**移入回收站**：
// 应用层先 UPDATE notes SET deleted_at=now(), folder_id=NULL WHERE folder_id IN (本文件夹及全部子孙 id)，
// 再删除文件夹。回收站内的笔记不保留文件夹归属（数据模型不设"原文件夹"字段）。
func DeleteFolder(ctx context.Context, d *sql.DB, id int64, now string) error {
	return db.WithWriteTx(ctx, d, func(conn *sql.Conn) error {
		f, err := loadFolder(ctx, conn, id)
		if err != nil {
			return err
		}
		if f.IsSystem {
			return apierr.New(apierr.InvalidArgument, "系统文件夹不可删除")
		}
		// 递归 CTE 取本文件夹及全部子孙 id。
		rows, err := conn.QueryContext(ctx, `
WITH RECURSIVE down(id) AS (
    SELECT id FROM folders WHERE id = ?
    UNION ALL
    SELECT f.id FROM folders f JOIN down ON f.parent_id = down.id
)
SELECT id FROM down`, id)
		if err != nil {
			return err
		}
		var ids []int64
		for rows.Next() {
			var cid int64
			if err := rows.Scan(&cid); err != nil {
				_ = rows.Close()
				return err
			}
			ids = append(ids, cid)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		_ = rows.Close()

		// 批量 UPDATE：占位符个数 = 子孙数（≤ 1000），不是 N 次单条更新（避免 N+1）。
		if len(ids) > 0 {
			ph := make([]string, 0, len(ids))
			args := make([]interface{}, 0, len(ids)+1)
			args = append(args, now)
			for _, cid := range ids {
				ph = append(ph, "?")
				args = append(args, cid)
			}
			q := `UPDATE notes SET deleted_at = ?, folder_id = NULL WHERE folder_id IN (` +
				joinPlaceholders(ph) + `) AND deleted_at IS NULL`
			if _, err := conn.ExecContext(ctx, q, args...); err != nil {
				return err
			}
		}
		// 再删文件夹：CASCADE 负责子孙。
		_, err = conn.ExecContext(ctx, `DELETE FROM folders WHERE id = ?`, id)
		return err
	})
}

// EnsureInboxFolder 首次启动创建 `key='inbox'` 的**系统文件夹**，并把它的 id
// 写入 `preferences.inbox_folder_id`（5.2 的收件箱 + 7.4 的默认值表说明）。
//
// 收件箱是系统文件夹（`is_system=1`）：**不可删除、不可重命名、不出现在笔记本列表中**。
// "不出现在笔记本列表中"由**前端按 isSystem 字段过滤**实现 —— 因此 5.15.1 的
// tree 响应才必须带 isSystem 一列；若后端直接过滤掉，该字段就没有存在意义了。
//
// 幂等：按 key 判重，已存在则只确保 preferences 里记了它的 id。
func EnsureInboxFolder(ctx context.Context, d *sql.DB, now string) (int64, error) {
	const inboxKey = "inbox"
	var id int64
	err := db.WithWriteTx(ctx, d, func(conn *sql.Conn) error {
		err := conn.QueryRowContext(ctx,
			`SELECT id FROM folders WHERE key = ?`, inboxKey).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			res, err2 := conn.ExecContext(ctx,
				`INSERT INTO folders(name, parent_id, is_system, key, sort_order, created_at)
				 VALUES('收件箱', NULL, 1, ?, 0, ?)`, inboxKey, now)
			if err2 != nil {
				return err2
			}
			id, err2 = res.LastInsertId()
			if err2 != nil {
				return err2
			}
		} else if err != nil {
			return err
		}
		// 写入 / 刷新 preferences.inbox_folder_id。
		_, err = conn.ExecContext(ctx,
			`INSERT INTO preferences(key, value) VALUES('inbox_folder_id', ?)
			 ON CONFLICT(key) DO UPDATE SET value = excluded.value`, strconv.FormatInt(id, 10))
		return err
	})
	if err != nil {
		return 0, err
	}
	return id, nil
}

// FolderPath 递归 CTE 一次查询返回根到当前的路径（面包屑用）。
func FolderPath(ctx context.Context, d *sql.DB, id int64) ([]Folder, error) {
	rows, err := d.QueryContext(ctx, `
WITH RECURSIVE up(id, name, parent_id, is_system, sort_order, depth) AS (
    SELECT id, name, parent_id, is_system, sort_order, 0 FROM folders WHERE id = ?
    UNION ALL
    SELECT f.id, f.name, f.parent_id, f.is_system, f.sort_order, up.depth + 1
    FROM folders f JOIN up ON f.id = up.parent_id
)
SELECT id, name, parent_id, is_system, sort_order FROM up ORDER BY depth DESC`, id)
	if err != nil {
		return nil, fmt.Errorf("查询文件夹路径失败: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Folder
	for rows.Next() {
		var f Folder
		var isSystem int
		if err := rows.Scan(&f.ID, &f.Name, &f.ParentID, &isSystem, &f.SortOrder); err != nil {
			return nil, err
		}
		f.IsSystem = isSystem != 0
		out = append(out, f)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, apierr.New(apierr.NotFound, "文件夹不存在")
	}
	return out, nil
}

// loadFolder 读取单行文件夹。
func loadFolder(ctx context.Context, conn *sql.Conn, id int64) (*Folder, error) {
	var f Folder
	var isSystem int
	err := conn.QueryRowContext(ctx,
		`SELECT id, name, parent_id, is_system, sort_order FROM folders WHERE id = ?`, id).
		Scan(&f.ID, &f.Name, &f.ParentID, &isSystem, &f.SortOrder)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apierr.New(apierr.NotFound, "文件夹不存在")
	}
	if err != nil {
		return nil, err
	}
	f.IsSystem = isSystem != 0
	return &f, nil
}

func folderExists(ctx context.Context, conn *sql.Conn, id int64) (bool, error) {
	var n int
	if err := conn.QueryRowContext(ctx,
		`SELECT count(*) FROM folders WHERE id = ?`, id).Scan(&n); err != nil {
		return false, err
	}
	return n > 0, nil
}

// trimName 只去掉**首尾**空白。
//
// 【审查修正 F5】原实现遍历删掉了名字里**所有**空白（"我的 模板" → "我的模板"）。
// 文件夹名 / 模板名中间的空格是合法内容，方案书没有任何"去内部空白"的要求，
// 正确行为就是 strings.TrimSpace。
func trimName(s string) string {
	return strings.TrimSpace(s)
}

func joinPlaceholders(ph []string) string {
	out := ""
	for i, p := range ph {
		if i > 0 {
			out += ","
		}
		out += p
	}
	return out
}
