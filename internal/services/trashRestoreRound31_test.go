package services

// 第 31 轮 · 回收站「删除 → 恢复」全位置矩阵。
//
// 用户诉求：那个"删除笔记不记录原文件夹、恢复时乱放"的 bug 性质严重，要求
// 把**任何位置**的删除/恢复都验一遍（收件箱、归档、嵌套文件夹、批量、每日笔记…），
// 彻底收尾。
//
// 本轮实测暴露的真缺陷（每条都有对应的正向 + 反向断言）：
//
//	B31-1 批量软删不记 `trashed_folder_path` —— 单篇删能回原位、多选删全落未归类；
//	B31-2 批量恢复是一条裸 UPDATE —— 不重建文件夹、不清残留路径列，
//	      而残留列会在下一次删除时被 COALESCE 复活成"陈年原位置"；
//	B31-3 批量软删 / 恢复不维护倒排表 —— `[[` 补全里已删笔记仍然在列（内存态，
//	      重启才自愈，所以能持续几天）；
//	B31-4 每日笔记删除后映射被 GetOrCreate 清掉 —— 恢复回来日历上那天仍是空的。
//
// 判据一律**回读数据库真实状态**，不看函数返回值：旧实现在这四条上同样"成功返回"。

import (
	"database/sql"
	"strings"
	"testing"
)

const r31Now = "2026-11-10T09:00:00Z"

// notePathOf 沿 parent_id 逐级向上还原一篇笔记的完整文件夹路径。
// 返回 nil 表示"无归属"（folder_id IS NULL，即收件箱里"未归入"的那部分）。
func notePathOf(t *testing.T, d *sql.DB, uid string) []string {
	t.Helper()
	var fid sql.NullInt64
	if err := d.QueryRow(`SELECT folder_id FROM notes WHERE uid = ?`, uid).Scan(&fid); err != nil {
		t.Fatalf("读回 folder_id 失败：%v", err)
	}
	if !fid.Valid {
		return nil
	}
	var segs []string
	id := fid.Int64
	for i := 0; i < 32; i++ { // 防御环状数据：最多 32 层
		var name string
		var parent sql.NullInt64
		if err := d.QueryRow(`SELECT name, parent_id FROM folders WHERE id = ?`, id).
			Scan(&name, &parent); err != nil {
			t.Fatalf("读回文件夹失败：%v", err)
		}
		segs = append([]string{name}, segs...)
		if !parent.Valid {
			return segs
		}
		id = parent.Int64
	}
	t.Fatalf("文件夹层级超过 32 层，疑似环状数据")
	return nil
}

func mustPath(t *testing.T, got []string, want ...string) {
	t.Helper()
	if strings.Join(got, "/") != strings.Join(want, "/") {
		t.Fatalf("恢复后位置 = %v，期望 %v", got, want)
	}
}

func noteStateOf(t *testing.T, d *sql.DB, uid string) (deleted, archived, favorite, pinned bool) {
	t.Helper()
	var del sql.NullString
	var a, f, p int
	if err := d.QueryRow(
		`SELECT deleted_at, is_archived, is_favorite, is_pinned FROM notes WHERE uid = ?`, uid).
		Scan(&del, &a, &f, &p); err != nil {
		t.Fatalf("读回笔记状态失败：%v", err)
	}
	return del.Valid, a != 0, f != 0, p != 0
}

func setNoteFlags(t *testing.T, d *sql.DB, uid string, archived, favorite, pinned int) {
	t.Helper()
	if _, err := d.Exec(
		`UPDATE notes SET is_archived = ?, is_favorite = ?, is_pinned = ? WHERE uid = ?`,
		archived, favorite, pinned, uid); err != nil {
		t.Fatalf("设置状态失败：%v", err)
	}
}

// TestTrashRestoreEveryPosition 是主矩阵：五种"位置"× 删除 → 删掉文件夹 → 恢复。
//
// 每种位置都先**自证前提**（笔记真的在回收站、原文件夹真的没了），再断言恢复后的
// 实际路径 —— 否则"恢复成功但落在未归类"会被误判成通过。
func TestTrashRestoreEveryPosition(t *testing.T) {
	ctx, d := newFolderTestDB(t)

	inboxID := mkFolder(t, d, "收件箱", nil) // 真实项目里是 is_system=1 的键控文件夹
	if _, err := d.Exec(`UPDATE folders SET is_system = 1, key = 'inbox' WHERE id = ?`, inboxID); err != nil {
		t.Fatalf("标记系统文件夹失败：%v", err)
	}
	root := mkFolder(t, d, "工作", nil)
	lv2 := mkFolder(t, d, "项目A", &root)
	lv3 := mkFolder(t, d, "合同", &lv2)
	other := mkFolder(t, d, "Archive-2025", nil)

	cases := []struct {
		name     string
		uid      string
		folder   *int64
		wantPath []string
	}{
		{"收件箱-未归入（folder_id 为空）", "r31-inbox-null-000001", nil, nil},
		{"收件箱-系统文件夹", "r31-inbox-sys-0000002", &inboxID, []string{"收件箱"}},
		{"根级普通文件夹", "r31-root-00000000003", &other, []string{"Archive-2025"}},
		{"两层嵌套", "r31-nest2-0000000004", &lv2, []string{"工作", "项目A"}},
		{"三层嵌套", "r31-nest3-0000000005", &lv3, []string{"工作", "项目A", "合同"}},
	}
	for _, c := range cases {
		if c.folder != nil {
			mkNoteIn(t, d, c.uid, *c.folder)
		} else if _, err := d.Exec(
			`INSERT INTO notes(uid, title, content, aliases, metadata, folder_id, created_at, updated_at)
			 VALUES(?, ?, '', '', '{}', NULL, ?, ?)`, c.uid, c.uid, r31Now, r31Now); err != nil {
			t.Fatalf("建笔记失败：%v", err)
		}
	}

	for _, c := range cases {
		if err := TrashNote(ctx, d, c.uid, r31Now); err != nil {
			t.Fatalf("%s：软删失败：%v", c.name, err)
		}
		// 自证前提：真的进了回收站
		if del, _, _, _ := noteStateOf(t, d, c.uid); !del {
			t.Fatalf("%s：软删后 deleted_at 仍为空，前提不成立", c.name)
		}
	}

	// 删掉整棵「工作」树与 Archive-2025：这一步才会把 folder_id 抹成 NULL，
	// 让恢复**只能**靠 trashed_folder_path（收件箱是系统文件夹，不可删）。
	if err := DeleteFolder(ctx, d, root, r31Now); err != nil {
		t.Fatalf("删除文件夹「工作」失败：%v", err)
	}
	if err := DeleteFolder(ctx, d, other, r31Now); err != nil {
		t.Fatalf("删除文件夹「Archive-2025」失败：%v", err)
	}
	// 自证前提：原文件夹真的没了（否则后面的断言可能靠 folder_id 侥幸通过）
	for _, name := range []string{"工作", "项目A", "合同", "Archive-2025"} {
		if n := countFoldersNamed(t, d, name, sql.NullInt64{}); n != 0 {
			t.Fatalf("前提不成立：文件夹 %q 仍然存在 %d 个", name, n)
		}
	}

	for _, c := range cases {
		if err := RestoreNote(ctx, d, c.uid); err != nil {
			t.Fatalf("%s：恢复失败：%v", c.name, err)
		}
		if del, _, _, _ := noteStateOf(t, d, c.uid); del {
			t.Fatalf("%s：恢复后 deleted_at 仍非空", c.name)
		}
		mustPath(t, notePathOf(t, d, c.uid), c.wantPath...)
	}

	// 反向断言：两次恢复同一篇必须 404（不能静默成功，否则界面那句"已恢复"是谎话）
	if err := RestoreNote(ctx, d, cases[3].uid); err == nil {
		t.Fatalf("重复恢复必须报错")
	}
	// 反向断言：恢复后路径列必须清空，否则下一次删除会复活陈年原位置
	var leftover sql.NullString
	if err := d.QueryRow(`SELECT trashed_folder_path FROM notes WHERE uid = ?`, cases[3].uid).
		Scan(&leftover); err != nil {
		t.Fatalf("读回路径列失败：%v", err)
	}
	if leftover.Valid && leftover.String != "" {
		t.Fatalf("恢复后 trashed_folder_path 应清空，实际 = %q", leftover.String)
	}
}

// TestRestoreAfterFolderRecreatedReusesIt：删文件夹 → 用户手工重建同名文件夹 →
// 恢复时应复用那一层，而不是再建一个同名副本。
func TestRestoreAfterFolderRecreatedReusesIt(t *testing.T) {
	ctx, d := newFolderTestDB(t)
	a := mkFolder(t, d, "工作", nil)
	b := mkFolder(t, d, "项目A", &a)
	mkNoteIn(t, d, "r31-reuse-0000000001", b)

	if err := TrashNote(ctx, d, "r31-reuse-0000000001", r31Now); err != nil {
		t.Fatalf("软删失败：%v", err)
	}
	if err := DeleteFolder(ctx, d, a, r31Now); err != nil {
		t.Fatalf("删文件夹失败：%v", err)
	}
	// 用户手工重建同一条路径
	a2 := mkFolder(t, d, "工作", nil)
	b2 := mkFolder(t, d, "项目A", &a2)

	if err := RestoreNote(ctx, d, "r31-reuse-0000000001"); err != nil {
		t.Fatalf("恢复失败：%v", err)
	}
	mustPath(t, notePathOf(t, d, "r31-reuse-0000000001"), "工作", "项目A")
	if n := countFoldersNamed(t, d, "工作", sql.NullInt64{}); n != 1 {
		t.Fatalf("「工作」应只有 1 个，实际 %d 个（重复建树）", n)
	}
	// 恢复必须复用用户手工重建的那一层，而不是在它旁边再建一个同名副本。
	if n := countFoldersNamed(t, d, "项目A", sql.NullInt64{Int64: a2, Valid: true}); n != 1 {
		t.Fatalf("「项目A」应挂在重建的「工作」下且只有 1 个，实际 %d 个", n)
	}
	var noteFolder sql.NullInt64
	if err := d.QueryRow(`SELECT folder_id FROM notes WHERE uid = ?`, "r31-reuse-0000000001").
		Scan(&noteFolder); err != nil {
		t.Fatalf("读回 folder_id 失败：%v", err)
	}
	if !noteFolder.Valid || noteFolder.Int64 != b2 {
		t.Fatalf("应挂回复建的那个「项目A」(id=%d)，实际 %v", b2, noteFolder)
	}
}

// TestBatchTrashAndRestoreKeepPosition 钉 B31-1 / B31-2：
// 多选删除 → 删文件夹 → 多选恢复，必须回到原位。
//
// 修前：批量 trash 是裸 UPDATE（不写路径）⇒ 恢复后 folder_id 为 NULL ⇒ 未归类。
func TestBatchTrashAndRestoreKeepPosition(t *testing.T) {
	ctx, d := newFolderTestDB(t)
	a := mkFolder(t, d, "工作", nil)
	b := mkFolder(t, d, "项目A", &a)
	const u1, u2 = "r31-batch-000000001", "r31-batch-000000002"
	mkNoteIn(t, d, u1, b)
	mkNoteIn(t, d, u2, a)

	if _, err := BatchNotes(ctx, d, BatchInput{UIDs: []string{u1, u2}, Action: "trash"}, r31Now); err != nil {
		t.Fatalf("批量软删失败：%v", err)
	}
	// 关键断言：批量软删也必须记下原路径（修前这里是 NULL）
	var p1, p2 sql.NullString
	if err := d.QueryRow(`SELECT trashed_folder_path FROM notes WHERE uid = ?`, u1).Scan(&p1); err != nil {
		t.Fatalf("读回失败：%v", err)
	}
	if err := d.QueryRow(`SELECT trashed_folder_path FROM notes WHERE uid = ?`, u2).Scan(&p2); err != nil {
		t.Fatalf("读回失败：%v", err)
	}
	if p1.String != `["工作","项目A"]` {
		t.Fatalf("批量软删未记原路径：u1 = %q，期望 [\"工作\",\"项目A\"]", p1.String)
	}
	if p2.String != `["工作"]` {
		t.Fatalf("批量软删未记原路径：u2 = %q，期望 [\"工作\"]", p2.String)
	}

	if err := DeleteFolder(ctx, d, a, r31Now); err != nil {
		t.Fatalf("删文件夹失败：%v", err)
	}
	if _, err := BatchNotes(ctx, d, BatchInput{UIDs: []string{u1, u2}, Action: "restore"}, r31Now); err != nil {
		t.Fatalf("批量恢复失败：%v", err)
	}
	mustPath(t, notePathOf(t, d, u1), "工作", "项目A")
	mustPath(t, notePathOf(t, d, u2), "工作")

	// 反向断言：批量恢复必须清空残留路径列
	for _, u := range []string{u1, u2} {
		var leftover sql.NullString
		if err := d.QueryRow(`SELECT trashed_folder_path FROM notes WHERE uid = ?`, u).
			Scan(&leftover); err != nil {
			t.Fatalf("读回失败：%v", err)
		}
		if leftover.Valid && leftover.String != "" {
			t.Fatalf("%s 恢复后 trashed_folder_path 应清空，实际 %q", u, leftover.String)
		}
	}
}

// TestRestoreThenMoveToInboxThenTrashAgain 钉 B31-2 的"陈年原位置复活"：
// 笔记恢复后用户把它移到收件箱，再删一次 —— 恢复必须回到收件箱，
// 而不是被上一次残留的路径拽回旧文件夹。
func TestRestoreThenMoveToInboxThenTrashAgain(t *testing.T) {
	ctx, d := newFolderTestDB(t)
	a := mkFolder(t, d, "工作", nil)
	b := mkFolder(t, d, "项目A", &a)
	const uid = "r31-stale-000000001"
	mkNoteIn(t, d, uid, b)

	if err := TrashNote(ctx, d, uid, r31Now); err != nil {
		t.Fatalf("软删失败：%v", err)
	}
	if err := RestoreNote(ctx, d, uid); err != nil {
		t.Fatalf("恢复失败：%v", err)
	}
	mustPath(t, notePathOf(t, d, uid), "工作", "项目A")

	// 用户主动移到收件箱（folder_id = NULL）
	if _, err := MoveNote(ctx, d, uid, nil, r31Now); err != nil {
		t.Fatalf("移到收件箱失败：%v", err)
	}
	if err := TrashNote(ctx, d, uid, r31Now); err != nil {
		t.Fatalf("二次软删失败：%v", err)
	}
	if err := RestoreNote(ctx, d, uid); err != nil {
		t.Fatalf("二次恢复失败：%v", err)
	}
	mustPath(t, notePathOf(t, d, uid)) // 期望 nil = 收件箱未归入
}

// TestArchivedAndFlaggedNoteKeepsStateAcrossTrash 钉"归档 / 收藏 / 置顶的笔记
// 删除再恢复，状态与位置都要原样回来"。行业口径：回收站是**暂停**，不是重置。
func TestArchivedAndFlaggedNoteKeepsStateAcrossTrash(t *testing.T) {
	ctx, d := newFolderTestDB(t)
	a := mkFolder(t, d, "工作", nil)
	b := mkFolder(t, d, "项目A", &a)
	const uid = "r31-flags-000000001"
	mkNoteIn(t, d, uid, b)
	setNoteFlags(t, d, uid, 1, 1, 1) // 已归档 + 收藏 + 置顶

	if err := TrashNote(ctx, d, uid, r31Now); err != nil {
		t.Fatalf("软删失败：%v", err)
	}
	if err := DeleteFolder(ctx, d, a, r31Now); err != nil {
		t.Fatalf("删文件夹失败：%v", err)
	}
	if err := RestoreNote(ctx, d, uid); err != nil {
		t.Fatalf("恢复失败：%v", err)
	}
	del, arch, fav, pin := noteStateOf(t, d, uid)
	if del || !arch || !fav || !pin {
		t.Fatalf("恢复后状态 = deleted:%v archived:%v favorite:%v pinned:%v，期望 false/true/true/true",
			del, arch, fav, pin)
	}
	mustPath(t, notePathOf(t, d, uid), "工作", "项目A")
}

// TestBatchTrashDropsMentionIndex 钉 B31-3：批量软删后 `[[` 补全的倒排表里
// 不能再有这篇笔记；批量恢复后必须重新登记。
func TestBatchTrashDropsMentionIndex(t *testing.T) {
	ctx, d := newFolderTestDB(t)
	const uid, title = "r31-mention-00000001", "第三季度复盘"
	f := mkFolder(t, d, "工作", nil)
	mkNoteIn(t, d, uid, f)
	if _, err := d.Exec(`UPDATE notes SET title = ? WHERE uid = ?`, title, uid); err != nil {
		t.Fatalf("设置标题失败：%v", err)
	}
	var id int64
	if err := d.QueryRow(`SELECT id FROM notes WHERE uid = ?`, uid).Scan(&id); err != nil {
		t.Fatalf("读回 id 失败：%v", err)
	}
	UpdateMentionIndex(id, uid, title, "", coverTestNow)

	mentionMu.Lock()
	before := len(mentionIndex[title])
	mentionMu.Unlock()
	if before != 1 {
		t.Fatalf("前提不成立：倒排表里 %q 应命中 1 篇，实际 %d", title, before)
	}

	if _, err := BatchNotes(ctx, d, BatchInput{UIDs: []string{uid}, Action: "trash"}, r31Now); err != nil {
		t.Fatalf("批量软删失败：%v", err)
	}
	mentionMu.Lock()
	afterTrash := len(mentionIndex[title])
	mentionMu.Unlock()
	if afterTrash != 0 {
		t.Fatalf("批量软删后倒排表仍残留 %d 条（修前就是这个问题），期望 0", afterTrash)
	}

	if _, err := BatchNotes(ctx, d, BatchInput{UIDs: []string{uid}, Action: "restore"}, r31Now); err != nil {
		t.Fatalf("批量恢复失败：%v", err)
	}
	mentionMu.Lock()
	afterRestore := len(mentionIndex[title])
	mentionMu.Unlock()
	if afterRestore != 1 {
		t.Fatalf("批量恢复后倒排表应重新登记 1 条，实际 %d", afterRestore)
	}
}

// TestDailyNoteRestoredToItsDate 钉 B31-4：每日笔记删除后恢复，必须回到那一天。
func TestDailyNoteRestoredToItsDate(t *testing.T) {
	ctx, d := newFolderTestDB(t)
	const date = "2026-11-08"

	res, err := GetOrCreateDailyNote(ctx, d, date, r31Now)
	if err != nil {
		t.Fatalf("建每日笔记失败：%v", err)
	}
	uid := res.Note.UID

	// ① 删了又恢复（中间没再点「今日笔记」）：映射还在，应当原样回到那一天。
	if err := TrashNote(ctx, d, uid, r31Now); err != nil {
		t.Fatalf("软删失败：%v", err)
	}
	var recorded sql.NullString
	if err := d.QueryRow(`SELECT trashed_daily_date FROM notes WHERE uid = ?`, uid).
		Scan(&recorded); err != nil {
		t.Fatalf("读回失败：%v", err)
	}
	if recorded.String != date {
		t.Fatalf("软删未记日期身份：%q，期望 %q", recorded.String, date)
	}
	if err := RestoreNote(ctx, d, uid); err != nil {
		t.Fatalf("恢复失败：%v", err)
	}
	again, err := GetOrCreateDailyNote(ctx, d, date, r31Now)
	if err != nil {
		t.Fatalf("再次取每日笔记失败：%v", err)
	}
	if again.Created || again.Note.UID != uid {
		t.Fatalf("恢复后那一天应当还是原笔记：created=%v uid=%s（期望 %s）",
			again.Created, again.Note.UID, uid)
	}

	// ② 删掉后**又点了一次「今日笔记」**（系统另建了一篇），再去恢复旧的那篇：
	//    不能抢占新笔记的映射，旧笔记作为普通笔记恢复即可。
	if err := TrashNote(ctx, d, uid, r31Now); err != nil {
		t.Fatalf("二次软删失败：%v", err)
	}
	recreated, err := GetOrCreateDailyNote(ctx, d, date, r31Now)
	if err != nil {
		t.Fatalf("重建每日笔记失败：%v", err)
	}
	if !recreated.Created || recreated.Note.UID == uid {
		t.Fatalf("前提不成立：期待系统另建一篇新的每日笔记")
	}
	if err := RestoreNote(ctx, d, uid); err != nil {
		t.Fatalf("恢复旧笔记失败：%v", err)
	}
	var mapped string
	if err := d.QueryRow(`SELECT note_id FROM daily_notes WHERE date = ?`, date).Scan(&mapped); err != nil {
		t.Fatalf("读回映射失败：%v", err)
	}
	var newID int64
	if err := d.QueryRow(`SELECT id FROM notes WHERE uid = ?`, recreated.Note.UID).Scan(&newID); err != nil {
		t.Fatalf("读回新笔记 id 失败：%v", err)
	}
	if mapped != itoa(newID) {
		t.Fatalf("恢复旧笔记不应抢占那一天的映射：映射指向 %s，期望新笔记 %d", mapped, newID)
	}
	if del, _, _, _ := noteStateOf(t, d, uid); del {
		t.Fatalf("旧笔记应作为普通笔记恢复")
	}
}

// TestDeleteFolderWithDailyNoteKeepsDate 钉"每日笔记被移进文件夹后再删文件夹"
// 这条更隐蔽的路径：文件路径与日期身份要同时留住。
func TestDeleteFolderWithDailyNoteKeepsDate(t *testing.T) {
	ctx, d := newFolderTestDB(t)
	const date = "2026-11-07"
	res, err := GetOrCreateDailyNote(ctx, d, date, r31Now)
	if err != nil {
		t.Fatalf("建每日笔记失败：%v", err)
	}
	uid := res.Note.UID
	f := mkFolder(t, d, "日志", nil)
	if _, err := d.Exec(`UPDATE notes SET folder_id = ? WHERE uid = ?`, f, uid); err != nil {
		t.Fatalf("移动失败：%v", err)
	}
	if err := DeleteFolder(ctx, d, f, r31Now); err != nil {
		t.Fatalf("删文件夹失败：%v", err)
	}
	if err := RestoreNote(ctx, d, uid); err != nil {
		t.Fatalf("恢复失败：%v", err)
	}
	mustPath(t, notePathOf(t, d, uid), "日志")
	var mapped string
	if err := d.QueryRow(`SELECT note_id FROM daily_notes WHERE date = ?`, date).Scan(&mapped); err != nil {
		t.Fatalf("读回映射失败：%v", err)
	}
	var id int64
	if err := d.QueryRow(`SELECT id FROM notes WHERE uid = ?`, uid).Scan(&id); err != nil {
		t.Fatalf("读回 id 失败：%v", err)
	}
	if mapped != itoa(id) {
		t.Fatalf("恢复后应重新挂回 %s 的映射，实际指向 %s", date, mapped)
	}
}

// itoa 是测试内的小工具，避免为一行转换引入 strconv 与业务代码混淆。
func itoa(n int64) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	neg := n < 0
	if neg {
		n = -n
	}
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
