package services

// 删除文件夹 → 回收站 → 恢复的整条链（第八十轮）。
//
// 背景：删除文件夹一直是**不对称**的 —— 子文件夹被物理删掉，笔记进回收站，
// 恢复后落在"未归类"。确认框却写着"可恢复"，用户合理地以为整棵树都能回来。
//
// 本测试钉的是**修正后的契约**：
//  1. 删除时把每篇笔记所属文件夹的**完整路径**记进 `trashed_folder_path`；
//  2. 恢复时按路径逐级查找、缺哪级补哪级，把笔记挂回原位；
//  3. 补建是幂等的 —— 连续恢复同一目录下的两篇笔记，不能建出两个同名文件夹。
//
// 判据全部回读数据库真实状态，不看函数返回值：旧实现同样"成功返回"，但
// `folder_id` 是 NULL、路径也没人记。

import (
	"context"
	"database/sql"
	"testing"

	"notes/internal/db"
)

const fldTestNow = "2026-11-03T10:00:00Z"

func newFolderTestDB(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()
	ctx := context.Background()
	st, err := db.OpenWithMigrations(ctx, t.TempDir())
	if err != nil {
		t.Fatalf("临时库启动失败：%v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return ctx, st.DB
}

// mkFolder 建一个文件夹，返回 id。
func mkFolder(t *testing.T, d *sql.DB, name string, parent *int64) int64 {
	t.Helper()
	res, err := d.Exec(
		`INSERT INTO folders(name, parent_id, is_system, sort_order, created_at)
		 VALUES(?, ?, 0, 0, ?)`, name, parent, fldTestNow)
	if err != nil {
		t.Fatalf("建文件夹失败：%v", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		t.Fatalf("读回文件夹 id 失败：%v", err)
	}
	return id
}

// mkNoteIn 在指定文件夹里建一篇笔记，返回 uid。
func mkNoteIn(t *testing.T, d *sql.DB, uid string, folderID int64) {
	t.Helper()
	if _, err := d.Exec(
		`INSERT INTO notes(uid, title, content, aliases, metadata, folder_id, created_at, updated_at)
		 VALUES(?, ?, '', '', '{}', ?, ?, ?)`,
		uid, "在文件夹里", folderID, fldTestNow, fldTestNow); err != nil {
		t.Fatalf("建笔记失败：%v", err)
	}
}

// folderOf 读一篇笔记的 folder_id 与 trashed_folder_path。
func folderOf(t *testing.T, d *sql.DB, uid string) (sql.NullInt64, sql.NullString, sql.NullString) {
	t.Helper()
	var fid sql.NullInt64
	var deleted, path sql.NullString
	if err := d.QueryRow(
		`SELECT folder_id, deleted_at, trashed_folder_path FROM notes WHERE uid = ?`, uid).
		Scan(&fid, &deleted, &path); err != nil {
		t.Fatalf("读回笔记失败：%v", err)
	}
	return fid, deleted, path
}

// countFoldersNamed 数某名字下、挂指定父级的文件夹个数（建重了就会 > 1）。
func countFoldersNamed(t *testing.T, d *sql.DB, name string, parent sql.NullInt64) int {
	t.Helper()
	var n int
	var err error
	if parent.Valid {
		err = d.QueryRow(`SELECT count(*) FROM folders WHERE name = ? AND parent_id = ?`,
			name, parent.Int64).Scan(&n)
	} else {
		err = d.QueryRow(`SELECT count(*) FROM folders WHERE name = ? AND parent_id IS NULL`,
			name).Scan(&n)
	}
	if err != nil {
		t.Fatalf("数文件夹失败：%v", err)
	}
	return n
}

func TestDeleteFolderRecordsPathAndRestoreRebuildsIt(t *testing.T) {
	ctx, d := newFolderTestDB(t)

	a := mkFolder(t, d, "工作", nil)
	b := mkFolder(t, d, "项目A", &a)
	mkNoteIn(t, d, "note-in-a", a)
	mkNoteIn(t, d, "note-in-b", b)

	// ① 预检：确认框里的两个数字必须来自这里。
	info, err := FolderDeleteInfoOf(ctx, d, a)
	if err != nil {
		t.Fatalf("预检失败：%v", err)
	}
	if info.Folders != 2 || info.Notes != 2 {
		t.Fatalf("预检结果 = folders:%d notes:%d，期望 2 / 2", info.Folders, info.Notes)
	}
	if len(info.FolderNames) != 1 || info.FolderNames[0] != "项目A" {
		t.Fatalf("子文件夹名 = %v，期望 [项目A]", info.FolderNames)
	}

	// ② 删除：文件夹物理删除，笔记进回收站并记下原路径。
	if err := DeleteFolder(ctx, d, a, fldTestNow); err != nil {
		t.Fatalf("删除文件夹失败：%v", err)
	}
	if n := countFoldersNamed(t, d, "工作", sql.NullInt64{}); n != 0 {
		t.Fatalf("删除后「工作」仍有 %d 个，期望 0", n)
	}
	fid, del, path := folderOf(t, d, "note-in-a")
	if !del.Valid {
		t.Fatal("A 下的笔记没有进回收站")
	}
	if fid.Valid {
		t.Fatal("进回收站后 folder_id 仍非空")
	}
	if path.String != `["工作"]` {
		t.Fatalf("A 下笔记的原路径 = %s，期望 [\"工作\"]", path.String)
	}
	_, _, pathB := folderOf(t, d, "note-in-b")
	if pathB.String != `["工作","项目A"]` {
		t.Fatalf("B 下笔记的原路径 = %s，期望 [\"工作\",\"项目A\"]", pathB.String)
	}

	// ③ 恢复子层那篇：两级文件夹都要被补建出来。
	if err := RestoreNote(ctx, d, "note-in-b"); err != nil {
		t.Fatalf("恢复 note-in-b 失败：%v", err)
	}
	root := countFoldersNamed(t, d, "工作", sql.NullInt64{})
	if root != 1 {
		t.Fatalf("恢复后顶层「工作」个数 = %d，期望 1", root)
	}
	var aID int64
	if err := d.QueryRow(`SELECT id FROM folders WHERE name = '工作' AND parent_id IS NULL`).
		Scan(&aID); err != nil {
		t.Fatalf("读回新建的「工作」失败：%v", err)
	}
	mid := sql.NullInt64{Int64: aID, Valid: true}
	if n := countFoldersNamed(t, d, "项目A", mid); n != 1 {
		t.Fatalf("恢复后「工作/项目A」个数 = %d，期望 1", n)
	}
	var bID int64
	if err := d.QueryRow(`SELECT id FROM folders WHERE name = '项目A' AND parent_id = ?`, aID).
		Scan(&bID); err != nil {
		t.Fatalf("读回新建的「项目A」失败：%v", err)
	}
	fidB, delB, pathB2 := folderOf(t, d, "note-in-b")
	if delB.Valid {
		t.Fatal("恢复后 deleted_at 仍非空")
	}
	if !fidB.Valid || fidB.Int64 != bID {
		t.Fatalf("恢复后 folder_id = %v，期望 %d", fidB, bID)
	}
	if pathB2.Valid {
		t.Fatal("恢复后 trashed_folder_path 应被清空，否则二次删除会记错路径")
	}

	// ④ 再恢复同目录的另一篇：**复用**刚建好的「工作」，不能建出第二个。
	if err := RestoreNote(ctx, d, "note-in-a"); err != nil {
		t.Fatalf("恢复 note-in-a 失败：%v", err)
	}
	if n := countFoldersNamed(t, d, "工作", sql.NullInt64{}); n != 1 {
		t.Fatalf("恢复两篇后顶层「工作」个数 = %d，期望仍为 1（补建必须幂等）", n)
	}
	fidA, delA, _ := folderOf(t, d, "note-in-a")
	if delA.Valid || !fidA.Valid || fidA.Int64 != aID {
		t.Fatalf("note-in-a 的归属 = %v（deleted=%v），期望挂回 %d", fidA, delA.Valid, aID)
	}
}

// TestDeleteEmptyFolderLeavesNothingToRestore 钉住"空文件夹删除不可恢复"这一点。
//
// 这不是缺陷，是刻意的取舍（见 011 迁移）：把 folders 整棵树改成软删除，要动
// tree / path / 搜索 / 统计全部查询的过滤条件，代价远高于"重建一个空文件夹"。
// 但既然确认框里写了"不可恢复"，就必须真的是这个行为 —— 而不是某天悄悄变成
// 了"删了但还在库里"。
func TestDeleteEmptyFolderLeavesNothingToRestore(t *testing.T) {
	ctx, d := newFolderTestDB(t)
	id := mkFolder(t, d, "空目录", nil)

	info, err := FolderDeleteInfoOf(ctx, d, id)
	if err != nil {
		t.Fatalf("预检失败：%v", err)
	}
	if info.Folders != 1 || info.Notes != 0 {
		t.Fatalf("空文件夹预检 = folders:%d notes:%d，期望 1 / 0", info.Folders, info.Notes)
	}
	if err := DeleteFolder(ctx, d, id, fldTestNow); err != nil {
		t.Fatalf("删除空文件夹失败：%v", err)
	}
	var n int
	if err := d.QueryRow(`SELECT count(*) FROM folders WHERE id = ?`, id).Scan(&n); err != nil {
		t.Fatalf("查询失败：%v", err)
	}
	if n != 0 {
		t.Fatal("空文件夹删除后仍在库里")
	}
}

// TestDeleteFolderKeepsAlreadyTrashedNotesAlone 钉住"二次删除不覆盖原路径"。
//
// 场景：先在回收站里有一篇笔记（用户直接删的、带自己的 folder_id），
// 然后删除它原来所在的文件夹。那篇笔记的 folder_id 已经是 NULL，不在本次
// 影响的集合里 —— 它的 `trashed_folder_path` 不能被顺手写成这个文件夹的路径，
// 否则恢复时会被挪到一个它从来没待过的地方。
func TestDeleteFolderKeepsAlreadyTrashedNotesAlone(t *testing.T) {
	ctx, d := newFolderTestDB(t)
	f := mkFolder(t, d, "稍后删", nil)
	mkNoteIn(t, d, "note-trash-first", f)

	// 用户先单独把笔记删掉（此时 folder_id 仍指向 f，deleted_at 非空）。
	if _, err := d.Exec(`UPDATE notes SET deleted_at = ? WHERE uid = 'note-trash-first'`, fldTestNow); err != nil {
		t.Fatalf("预备软删失败：%v", err)
	}
	if err := DeleteFolder(ctx, d, f, fldTestNow); err != nil {
		t.Fatalf("删除文件夹失败：%v", err)
	}
	_, del, path := folderOf(t, d, "note-trash-first")
	if !del.Valid {
		t.Fatal("先删的笔记被错误地恢复了")
	}
	if path.Valid && path.String != "" {
		t.Fatalf("先删的笔记被写上了原路径 %s，它本不该被这次删除影响", path.String)
	}
}
