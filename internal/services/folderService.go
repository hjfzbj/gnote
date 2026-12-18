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
	// P7：用 LEFT JOIN + GROUP BY 一次算出所有计数。
	//
	// 旧实现是相关标量子查询 `(SELECT count(*) ... WHERE n.folder_id = f.id)`：
	// 文件夹树一次返回全量，N 个文件夹就是 N 次 notes 扫描（SQLite 对每个 f.id
	// 都要走一遍）。个人库文件夹可达数百，这直接落在"一次返回全树"的路径上。
	rows, err := d.QueryContext(ctx, `
SELECT f.id, f.name, f.parent_id, f.is_system, f.sort_order, count(n.id) AS note_count
FROM folders f
LEFT JOIN notes n ON n.folder_id = f.id AND n.deleted_at IS NULL
GROUP BY f.id, f.name, f.parent_id, f.is_system, f.sort_order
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

// ── 删除（第八十轮：不再丢"原位置"）──────────────────────────────────

// FolderDeleteInfo 是"删除这个文件夹会发生什么"的**预检结果**。
//
// 存在的理由：原来的确认框只说"《X》下还有 N 个子文件夹与其中的笔记"——
// 只有子文件夹数、没有笔记数，用户无从判断影响范围；而文案里的"笔记移入
// 回收站（可恢复）"又让人以为整棵树都能回来（子文件夹其实是被物理删掉的）。
// 4.12 要求删除类确认"写明实际后果"，那就得先能算出后果。
//
// 预检只读，不改任何状态，故可随菜单展开时随时调用。
type FolderDeleteInfo struct {
	// Folders 含**自身**在内的整棵子树节点数（1 表示没有子文件夹）。
	Folders int `json:"folders"`
	// Notes 是这棵子树里**未在回收站**的笔记数（已在回收站的不会被二次影响）。
	Notes int `json:"notes"`
	// FolderNames 是被连带删除的子文件夹名（最多 3 个，供文案举例）。
	FolderNames []string `json:"folderNames"`
}

// FolderDeleteInfoOf 统计删除该文件夹的影响范围。
func FolderDeleteInfoOf(ctx context.Context, d *sql.DB, id int64) (FolderDeleteInfo, error) {
	var out FolderDeleteInfo
	// 只读路径：直接查 is_system，不复用 `loadFolder`（它要的是 *sql.Conn，
	// 为一次两列查询去开一个独占连接不值得）。
	var isSystem int
	switch err := d.QueryRowContext(ctx,
		`SELECT is_system FROM folders WHERE id = ?`, id).Scan(&isSystem); {
	case err == sql.ErrNoRows:
		return out, apierr.New(apierr.NotFound, "文件夹不存在")
	case err != nil:
		return out, err
	}
	if isSystem != 0 {
		return out, apierr.New(apierr.InvalidArgument, "系统文件夹不可删除")
	}
	cntErr := d.QueryRowContext(ctx, `
WITH RECURSIVE down(id) AS (
    SELECT id FROM folders WHERE id = ?
    UNION ALL
    SELECT f.id FROM folders f JOIN down ON f.parent_id = down.id
)
SELECT (SELECT count(*) FROM down),
       (SELECT count(*) FROM notes n WHERE n.folder_id IN (SELECT id FROM down)
          AND n.deleted_at IS NULL)`, id).Scan(&out.Folders, &out.Notes)
	if cntErr != nil {
		return out, fmt.Errorf("统计删除范围失败: %w", cntErr)
	}
	// 子文件夹名（不含自身）：让确认文案能说"《工作》《项目A》等 3 个"，
	// 而不是只给一个数字。
	rows, qerr := d.QueryContext(ctx, `
WITH RECURSIVE down(id) AS (
    SELECT id FROM folders WHERE id = ?
    UNION ALL
    SELECT f.id FROM folders f JOIN down ON f.parent_id = down.id
)
SELECT name FROM folders WHERE id IN (SELECT id FROM down) AND id <> ?
ORDER BY sort_order ASC, id ASC LIMIT 3`, id, id)
	if qerr == nil {
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var n string
			if rows.Scan(&n) == nil {
				out.FolderNames = append(out.FolderNames, n)
			}
		}
		_ = rows.Err()
	}
	if out.FolderNames == nil {
		out.FolderNames = []string{}
	}
	return out, nil
}

// DeleteFolder 删除文件夹。
//
// 子文件夹递归删除由 parent_id 的 ON DELETE CASCADE 完成；其中的笔记**移入回收站**。
//
// 【第八十轮 · 修正】**删除前把笔记原来的位置记进 `trashed_folder_path`**。
//
// 此前的做法是 `SET folder_id = NULL`，恢复后笔记落在"未归类"—— 而文件夹与
// 它的层级已经被物理删掉了，用户要找回一篇笔记得手工重建整条路径。
// 确认框却写着"可恢复"，承诺与后果不一致（详见 011 迁移的注释）。
//
// 现在：用一次递归 CTE 算出**全表路径**（`json_array` 逐级追加），把每篇受影响
// 笔记所属文件夹的路径写进 `trashed_folder_path`（形如 `["工作","项目A"]`）。
// 恢复时由 `RestoreNote` 逐级查找 / 补建，把笔记挂回原位。
//
// 空文件夹仍然不可恢复 —— 这是刻意的取舍：重建一个空文件夹的成本近乎为零，
// 不值得为它把 folders 整棵树改成软删除（那要动 tree / path / 搜索 / 统计
// 全部查询的过滤条件）。
func DeleteFolder(ctx context.Context, d *sql.DB, id int64, now string) error {
	var trashedNoteIDs []int64
	err := db.WithWriteTx(ctx, d, func(conn *sql.Conn) error {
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
		//
		// `tree` 是全表路径（从根逐级 `json_insert(..., '$[#]', name)` 追加）。
		// 只把 **folder_id 仍指向本子树** 的笔记收进回收站：已经在回收站里的
		// 笔记 folder_id 为 NULL，本来就不受影响，也不该覆盖它自己的原路径。
		if len(ids) > 0 {
			ph := make([]string, 0, len(ids))
			args := make([]interface{}, 0, len(ids)+1)
			args = append(args, now)
			for _, cid := range ids {
				ph = append(ph, "?")
				args = append(args, cid)
			}
			// 先记下将被移入回收站的笔记 id：提交后要按这些 id 摘掉内存索引
			// （标题索引 / 提及索引不会因 SQL UPDATE 自动更新）。
			nrows, err := conn.QueryContext(ctx,
				`SELECT id FROM notes WHERE folder_id IN (`+joinPlaceholders(ph)+`)
				   AND deleted_at IS NULL`, toArgs(ids)...)
			if err != nil {
				return err
			}
			for nrows.Next() {
				var nid int64
				if err := nrows.Scan(&nid); err != nil {
					_ = nrows.Close()
					return err
				}
				trashedNoteIDs = append(trashedNoteIDs, nid)
			}
			if err := nrows.Err(); err != nil {
				_ = nrows.Close()
				return err
			}
			_ = nrows.Close()
			q := `
WITH RECURSIVE tree(id, path) AS (
    SELECT id, json_array(name) FROM folders WHERE parent_id IS NULL
    UNION ALL
    SELECT f.id, json_insert(tree.path, '$[#]', f.name)
    FROM folders f JOIN tree ON f.parent_id = tree.id
)
UPDATE notes
SET deleted_at          = ?,
    trashed_folder_path = (SELECT path FROM tree WHERE tree.id = notes.folder_id),
    /* 【第 31 轮】每日笔记被移进文件夹后再删文件夹，同样要留住日期身份，
       否则恢复后它从那一天的日历上永久消失（见 016 迁移）。 */
    trashed_daily_date  = COALESCE(
        (SELECT date FROM daily_notes WHERE note_id = notes.id),
        trashed_daily_date),
    folder_id           = NULL
WHERE folder_id IN (` + joinPlaceholders(ph) + `) AND deleted_at IS NULL`
			if _, err := conn.ExecContext(ctx, q, args...); err != nil {
				return err
			}
		}
		// 再删文件夹：CASCADE 负责子孙。
		_, err = conn.ExecContext(ctx, `DELETE FROM folders WHERE id = ?`, id)
		return err
	})
	if err != nil {
		return err
	}
	// 文件夹删除把笔记移入回收站 —— 与 TrashNote 同一口径维护内存索引与缓存。
	for _, nid := range trashedNoteIDs {
		DropMentionIndex(nid)
	}
	if len(trashedNoteIDs) > 0 {
		ClearGraphCache()
		InvalidateSearchCache()
	}
	return nil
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
