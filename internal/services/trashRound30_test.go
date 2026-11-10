package services

// 第 30 轮 · 收藏 / 归档 / 回收站专项。
//
// 钉住四个真缺陷，全部回读数据库真实状态，不看函数返回值：
//   ① 4.10「回收站只读」此前只有 UpdateNote / task-status 内联了判断，
//      其余写端点全可绕过（前端 readOnly 只是 UI 拦截）；
//   ② 用户直接删除的笔记不记 trashed_folder_path，之后删文件夹会让
//      ON DELETE SET NULL 抹掉 folder_id ⇒ 恢复时静默落到"未归类"；
//   ③ 清空确认框用「已加载的一页」冒充总数，与 EmptyTrash 实际删除数不符；
//   ④ PruneTrash 的 cutoff 用日历零点，与 remainingDays 的绝对秒数口径
//      不同源，界面显示「0 天后清理」时可能当天没删（或提前删）。

import (
	"database/sql"
	"strings"
	"testing"
	"time"
)

const r30Now = "2026-11-09T12:00:00Z"

func r30Note(t *testing.T, d *sql.DB, uid string, folderID *int64) int64 {
	t.Helper()
	res, err := d.Exec(
		`INSERT INTO notes(uid, title, content, aliases, metadata, folder_id, created_at, updated_at)
		 VALUES(?, ?, '', '', '{}', ?, ?, ?)`,
		uid, uid, folderID, r30Now, r30Now)
	if err != nil {
		t.Fatalf("建笔记失败：%v", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		t.Fatalf("读回笔记 id 失败：%v", err)
	}
	return id
}

func r30DeletedNote(t *testing.T, d *sql.DB, uid, deletedAt string) {
	t.Helper()
	if _, err := d.Exec(
		`INSERT INTO notes(uid, title, content, aliases, metadata, folder_id,
		                   deleted_at, created_at, updated_at)
		 VALUES(?, ?, '', '', '{}', NULL, ?, ?, ?)`,
		uid, uid, deletedAt, r30Now, r30Now); err != nil {
		t.Fatalf("建回收站笔记失败：%v", err)
	}
}

func r30Exists(t *testing.T, d *sql.DB, uid string) bool {
	t.Helper()
	var n int
	if err := d.QueryRow(`SELECT count(*) FROM notes WHERE uid = ?`, uid).Scan(&n); err != nil {
		t.Fatalf("回读笔记失败：%v", err)
	}
	return n > 0
}

// TestTrashReadOnlyGuardRejectsEveryWrite 是 ① 的正反向判据：
// 回收站笔记的每个写入口都必须被拒，活动笔记必须照常可写。
func TestTrashReadOnlyGuardRejectsEveryWrite(t *testing.T) {
	ctx, d := newFolderTestDB(t)
	const liveUID = "r30-live-00000000001"
	const trashUID = "r30-trash-0000000002"
	liveID := r30Note(t, d, liveUID, nil)
	trashID := r30Note(t, d, trashUID, nil)
	if err := TrashNote(ctx, d, trashUID, r30Now); err != nil {
		t.Fatalf("软删失败：%v", err)
	}

	yes := true
	cases := []struct {
		name string
		run  func() error
	}{
		{"SetFlag favorite", func() error {
			_, e := SetFlag(ctx, d, trashUID, "is_favorite", &yes, r30Now)
			return e
		}},
		{"SetFlag archive", func() error {
			_, e := SetFlag(ctx, d, trashUID, "is_archived", &yes, r30Now)
			return e
		}},
		{"SetFlag pin", func() error {
			_, e := SetFlag(ctx, d, trashUID, "is_pinned", &yes, r30Now)
			return e
		}},
		{"MoveNote", func() error {
			_, e := MoveNote(ctx, d, trashUID, nil, r30Now)
			return e
		}},
		{"SetNoteTags", func() error {
			return SetNoteTags(ctx, d, trashID, []int64{})
		}},
		{"Batch archive", func() error {
			_, e := BatchNotes(ctx, d, BatchInput{UIDs: []string{trashUID}, Action: "archive"}, r30Now)
			return e
		}},
		{"Batch move", func() error {
			_, e := BatchNotes(ctx, d, BatchInput{UIDs: []string{trashUID}, Action: "move"}, r30Now)
			return e
		}},
		{"RestoreVersion", func() error {
			_, _, e := RestoreVersion(ctx, d, trashID, 999999, 1, r30Now)
			return e
		}},
		{"DuplicateNote", func() error {
			_, e := DuplicateNote(ctx, d, trashUID, r30Now)
			return e
		}},
		{"MergeNotes 源", func() error {
			_, _, e := MergeNotes(ctx, d, MergeInput{
				SourceUID: trashUID, SourceVersion: 1,
				TargetUID: liveUID, TargetVersion: 1,
			}, r30Now)
			return e
		}},
		{"MergeNotes 目标", func() error {
			_, _, e := MergeNotes(ctx, d, MergeInput{
				SourceUID: liveUID, SourceVersion: 1,
				TargetUID: trashUID, TargetVersion: 1,
			}, r30Now)
			return e
		}},
	}
	for _, c := range cases {
		e := c.run()
		if e == nil {
			t.Errorf("%s 未拒绝对回收站笔记的写入", c.name)
			continue
		}
		if !strings.Contains(e.Error(), "回收站") {
			t.Errorf("%s 报了别的错（守卫没生效）：%v", c.name, e)
		}
	}

	// 反向：守卫不能误伤活动笔记，也不能误伤以 deleted_at 为条件的三个动作。
	if _, e := SetFlag(ctx, d, liveUID, "is_favorite", &yes, r30Now); e != nil {
		t.Fatalf("活动笔记被误伤：%v", e)
	}
	if _, e := BatchNotes(ctx, d, BatchInput{UIDs: []string{trashUID}, Action: "trash"}, r30Now); e != nil {
		t.Fatalf("重复 trash 应幂等成功：%v", e)
	}
	if _, e := BatchNotes(ctx, d, BatchInput{UIDs: []string{trashUID}, Action: "restore"}, r30Now); e != nil {
		t.Fatalf("restore 应放行：%v", e)
	}
	// restore 之后重新软删，保证下面的状态回读仍在回收站语境下。
	if err := TrashNote(ctx, d, trashUID, r30Now); err != nil {
		t.Fatalf("重新软删失败：%v", err)
	}

	var fav, arch, pin, ver int
	var del sql.NullString
	if err := d.QueryRow(
		`SELECT is_favorite, is_archived, is_pinned, version, deleted_at FROM notes WHERE id = ?`,
		trashID).Scan(&fav, &arch, &pin, &ver, &del); err != nil {
		t.Fatalf("回读回收站笔记失败：%v", err)
	}
	if fav != 0 || arch != 0 || pin != 0 || ver != 1 || !del.Valid {
		t.Fatalf("回收站笔记状态被绕过守卫改掉了：fav=%d arch=%d pin=%d ver=%d deleted=%v",
			fav, arch, pin, ver, del)
	}
	if liveID == trashID {
		t.Fatal("测试夹具 id 撞车")
	}
}

// TestTrashNoteKeepsFolderPathAcrossFolderDeletion 钉住 ②：
// "用户直接删笔记 → 再删文件夹 → 恢复" 必须回到原文件夹。
func TestTrashNoteKeepsFolderPathAcrossFolderDeletion(t *testing.T) {
	ctx, d := newFolderTestDB(t)
	root := mkFolder(t, d, "工作", nil)
	child := mkFolder(t, d, "项目A", &root)
	const uid = "r30-path-000000000001"
	mkNoteIn(t, d, uid, child)

	if err := TrashNote(ctx, d, uid, r30Now); err != nil {
		t.Fatalf("软删失败：%v", err)
	}
	_, _, path := folderOf(t, d, uid)
	if !path.Valid || !strings.Contains(path.String, "工作") ||
		!strings.Contains(path.String, "项目A") {
		t.Fatalf("软删时没有记录原文件夹路径：%v", path)
	}

	if err := DeleteFolder(ctx, d, root, r30Now); err != nil {
		t.Fatalf("删文件夹失败：%v", err)
	}
	fid, _, path2 := folderOf(t, d, uid)
	if fid.Valid {
		t.Fatal("删文件夹后 folder_id 应被外键置空")
	}
	if !path2.Valid || path2.String != path.String {
		t.Fatalf("原路径不该被抹掉：%v → %v", path, path2)
	}

	if err := RestoreNote(ctx, d, uid); err != nil {
		t.Fatalf("恢复失败：%v", err)
	}
	fid2, deleted, _ := folderOf(t, d, uid)
	if deleted.Valid {
		t.Fatal("恢复后仍在回收站")
	}
	if !fid2.Valid {
		t.Fatal("恢复后没有挂回原文件夹")
	}
	var name string
	if err := d.QueryRow(`SELECT name FROM folders WHERE id = ?`, fid2.Int64).Scan(&name); err != nil {
		t.Fatalf("读回文件夹失败：%v", err)
	}
	if name != "项目A" {
		t.Fatalf("挂错了文件夹：%s", name)
	}
}

// TestCountTrashEqualsEmptyTrashDeleted 钉住 ③：确认框数字必须等于真正会删的行数。
func TestCountTrashEqualsEmptyTrashDeleted(t *testing.T) {
	ctx, d := newFolderTestDB(t)
	for _, u := range []string{"r30-c-a", "r30-c-b", "r30-c-c"} {
		r30Note(t, d, u, nil)
	}
	for _, u := range []string{"r30-c-a", "r30-c-b"} {
		if err := TrashNote(ctx, d, u, r30Now); err != nil {
			t.Fatalf("软删失败：%v", err)
		}
	}
	n, err := CountTrash(ctx, d)
	if err != nil {
		t.Fatalf("CountTrash 失败：%v", err)
	}
	if n != 2 {
		t.Fatalf("总数应为 2，实际 %d", n)
	}
	deleted, err := EmptyTrash(ctx, d, r30Now)
	if err != nil {
		t.Fatalf("EmptyTrash 失败：%v", err)
	}
	if deleted != n {
		t.Fatalf("确认框数字 %d 与实际删除数 %d 不一致", n, deleted)
	}
	n2, err := CountTrash(ctx, d)
	if err != nil || n2 != 0 {
		t.Fatalf("清空后总数应为 0：n=%d err=%v", n2, err)
	}
	if r30Exists(t, d, "r30-c-c") == false {
		t.Fatal("活动笔记被误删")
	}
}

// TestPruneTrashCutoffMatchesRemainingDays 钉住 ④：
// remainingDays == 0 的笔记必须被清掉，>0 的必须留下。
// 「30 天 + 1 小时」这条是旧日历零点写法漏删的典型边界。
func TestPruneTrashCutoffMatchesRemainingDays(t *testing.T) {
	ctx, d := newFolderTestDB(t)
	now := time.Now().UTC()
	nowISO := now.Format(time.RFC3339)
	old := now.Add(-31 * 24 * time.Hour).Format(time.RFC3339)
	boundary := now.Add(-30*24*time.Hour - time.Hour).Format(time.RFC3339)
	fresh := now.Add(-29 * 24 * time.Hour).Format(time.RFC3339)
	r30DeletedNote(t, d, "r30-p-old", old)
	r30DeletedNote(t, d, "r30-p-boundary", boundary)
	r30DeletedNote(t, d, "r30-p-fresh", fresh)

	if remainingDays(old, 30) != 0 || remainingDays(boundary, 30) != 0 {
		t.Fatal("前提不成立：两条超期笔记的 remainingDays 应为 0")
	}
	if remainingDays(fresh, 30) == 0 {
		t.Fatal("前提不成立：29 天前的笔记不该显示 0 天")
	}

	n, err := PruneTrash(ctx, d, nowISO)
	if err != nil {
		t.Fatalf("PruneTrash 失败：%v", err)
	}
	if n != 2 {
		t.Fatalf("应清理 2 篇，实际 %d", n)
	}
	if r30Exists(t, d, "r30-p-old") || r30Exists(t, d, "r30-p-boundary") {
		t.Fatal("remainingDays=0 的笔记没有被清理（cutoff 与界面口径不一致）")
	}
	if !r30Exists(t, d, "r30-p-fresh") {
		t.Fatal("还在保留期内的笔记被提前清理")
	}
}
