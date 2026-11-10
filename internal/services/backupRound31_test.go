package services

// 第 31 轮 · 备份健壮性 + 迁移自愈。
//
// 两条真缺陷：
//
//	B31-4 备份轮换把"失败目录"与"好备份"一视同仁 —— 磁盘满导致连续失败 N 次后，
//	      下一次轮换会按时间删掉仅存的好备份，用户以为"保留 7 份"其实一份能用的
//	      都没有。这直接违反 5.12 的"一次失败不得让用户失去已有的东西"。
//
//	B31-5 `attachments.filepath` 存的是绝对路径 —— 换机器 / 换挂载点后库内每条
//	      路径都指向旧位置：附件内容端点全部 404（界面是"图片全裂"，其余一切正常），
//	      磁盘对账的基线校验也会整轮放弃（清理任务永久跳过、磁盘只增不减且不报错）。
//	      修复是启动时的**幂等重定位**（RebaseAttachmentPaths）。

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// mkBackupDir 造一个备份目录：verified 决定 manifest 里写什么。
func mkBackupDir(t *testing.T, root, name string, verified bool, mt time.Time) string {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("建备份目录失败：%v", err)
	}
	if err := writeManifest(dir, name, Manifest{
		CreatedAt:  mt.UTC().Format(time.RFC3339),
		Verified:   verified,
		AppVersion: "test",
	}); err != nil {
		t.Fatalf("写 manifest 失败：%v", err)
	}
	if err := os.Chtimes(dir, mt, mt); err != nil {
		t.Fatalf("改目录时间失败：%v", err)
	}
	return dir
}

func existsDir(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

// TestRotateNeverEvictsGoodBackupForFailedOnes 是 B31-4 的正反判据：
// 失败目录不能挤掉好备份，且失败现场只保留最新 1 份。
func TestRotateNeverEvictsGoodBackupForFailedOnes(t *testing.T) {
	root := t.TempDir()
	base := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)

	// 3 份好备份（越来越新）
	good1 := mkBackupDir(t, root, "backup-20261101-000000", true, base)
	good2 := mkBackupDir(t, root, "backup-20261102-000000", true, base.Add(24*time.Hour))
	good3 := mkBackupDir(t, root, "backup-20261103-000000", true, base.Add(48*time.Hour))
	// 4 份失败目录（都比好备份新：磁盘满期间连续失败）
	bad := make([]string, 0, 4)
	for i := 0; i < 4; i++ {
		bad = append(bad, mkBackupDir(t, root,
			"backup-2026110"+string(rune('4'+i))+"-000000", false,
			base.Add(time.Duration(72+i*24)*time.Hour)))
	}

	// retain = 3：三份好备份全部保留（即便失败目录更新）
	if err := rotate(root, 3); err != nil {
		t.Fatalf("轮换失败：%v", err)
	}
	for _, p := range []string{good1, good2, good3} {
		if !existsDir(p) {
			t.Fatalf("好备份被失败目录挤掉了：%s", filepath.Base(p))
		}
	}
	// 失败现场只留最新的那一份
	if !existsDir(bad[3]) {
		t.Fatalf("最新的失败现场应保留（供用户排查）")
	}
	for _, p := range bad[:3] {
		if existsDir(p) {
			t.Fatalf("多余的失败目录应被淘汰：%s", filepath.Base(p))
		}
	}

	// retain = 1：只留最新的好备份，失败现场仍然只留 1 份（不占名额）
	if err := rotate(root, 1); err != nil {
		t.Fatalf("轮换失败：%v", err)
	}
	if !existsDir(good3) {
		t.Fatalf("retain=1 时应保留最新的好备份")
	}
	if existsDir(good1) || existsDir(good2) {
		t.Fatalf("retain=1 时旧的好备份应被淘汰")
	}
	if !existsDir(bad[3]) {
		t.Fatalf("失败现场不应被 retain 名额影响")
	}
}

// TestRotateKeepsOneFailedDirWhenNoGoodBackup 反向：从没成功过时，
// 也必须留一份现场，而不是把目录清空（用户至少要能看到"最近一次失败")。
func TestRotateKeepsOneFailedDirWhenNoGoodBackup(t *testing.T) {
	root := t.TempDir()
	base := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	var dirs []string
	for i := 0; i < 3; i++ {
		dirs = append(dirs, mkBackupDir(t, root,
			"backup-2026110"+string(rune('1'+i))+"-000000", false,
			base.Add(time.Duration(i*24)*time.Hour)))
	}
	if err := rotate(root, 7); err != nil {
		t.Fatalf("轮换失败：%v", err)
	}
	if !existsDir(dirs[2]) {
		t.Fatalf("应保留最新的失败现场")
	}
	if existsDir(dirs[0]) || existsDir(dirs[1]) {
		t.Fatalf("只应保留 1 份失败现场")
	}
}

// ── 附件路径重定位 ────────────────────────────────────────────────────

func insertAttachmentRow(t *testing.T, d *sql.DB, uid, path string) {
	t.Helper()
	if _, err := d.Exec(
		`INSERT INTO attachments(uid, note_id, filename, filepath, mime_type, size, sha256, created_at)
		 VALUES(?, NULL, ?, ?, 'image/png', 3, ?, ?)`,
		uid, uid+".png", path, "sha-"+uid, "2026-11-10T00:00:00Z"); err != nil {
		t.Fatalf("建附件行失败：%v", err)
	}
}

func filepathOf(t *testing.T, d *sql.DB, uid string) string {
	t.Helper()
	var p string
	if err := d.QueryRow(`SELECT filepath FROM attachments WHERE uid = ?`, uid).Scan(&p); err != nil {
		t.Fatalf("读回 filepath 失败：%v", err)
	}
	return p
}

// TestRebaseAttachmentPathsOnDataDirMove 是 B31-5 的核心判据：
// 数据目录搬走后，启动自愈应把每条路径对到**新**位置，且不碰对不上的行。
func TestRebaseAttachmentPathsOnDataDirMove(t *testing.T) {
	ctx, d := newFolderTestDB(t)
	oldDir := t.TempDir()
	newDir := t.TempDir()
	rel := filepath.Join("2026", "11", "pic.png")

	// 新位置有文件；旧位置不存在（模拟"换机器"）
	if err := os.MkdirAll(filepath.Join(newDir, "uploads", "2026", "11"), 0o755); err != nil {
		t.Fatalf("建新 uploads 失败：%v", err)
	}
	if err := os.WriteFile(filepath.Join(newDir, "uploads", rel), []byte("png"), 0o644); err != nil {
		t.Fatalf("写文件失败：%v", err)
	}

	// ① 旧根路径的行 → 应重定位
	oldAbs := filepath.Join(oldDir, "uploads", rel)
	insertAttachmentRow(t, d, "r31-rebase-moved-001", oldAbs)
	// ② 目标位置没有对应文件的行 → 必须原样保留（不指空气）
	missing := filepath.Join(oldDir, "uploads", "2026", "11", "gone.png")
	insertAttachmentRow(t, d, "r31-rebase-missing-02", missing)
	// ③ 已经对的行 → 不动
	already := filepath.Join(newDir, "uploads", rel)
	insertAttachmentRow(t, d, "r31-rebase-already-03", already)
	// ④ 不含 uploads 段的路径 → 不猜
	weird := filepath.Join(oldDir, "elsewhere", "x.png")
	insertAttachmentRow(t, d, "r31-rebase-weird-004", weird)

	n, err := RebaseAttachmentPaths(ctx, d, newDir)
	if err != nil {
		t.Fatalf("重定位失败：%v", err)
	}
	if n != 1 {
		t.Fatalf("应只改写 1 条，实际 %d 条", n)
	}
	if got := filepathOf(t, d, "r31-rebase-moved-001"); got != already {
		t.Fatalf("旧根路径未重定位：%q，期望 %q", got, already)
	}
	if got := filepathOf(t, d, "r31-rebase-missing-02"); got != missing {
		t.Fatalf("目标不存在的行不得改写：%q", got)
	}
	if got := filepathOf(t, d, "r31-rebase-already-03"); got != already {
		t.Fatalf("已正确的行被无谓改写：%q", got)
	}
	if got := filepathOf(t, d, "r31-rebase-weird-004"); got != weird {
		t.Fatalf("不含 uploads 段的路径不得改写：%q", got)
	}

	// 幂等：再跑一次不应再有改动
	if n2, err := RebaseAttachmentPaths(ctx, d, newDir); err != nil || n2 != 0 {
		t.Fatalf("重定位必须幂等：第二次 n=%d err=%v", n2, err)
	}
}

// TestRebaseUnblocksOrphanSweep 钉住"迁移后磁盘对账永久跳过"这个连带后果：
// 重定位之前 SweepOrphanFiles 会因为基线不一致直接放弃；重定位之后必须恢复工作。
func TestRebaseUnblocksOrphanSweep(t *testing.T) {
	ctx, d := newFolderTestDB(t)
	oldDir := t.TempDir()
	newDir := t.TempDir()
	rel := filepath.Join("2026", "11", "keep.png")
	if err := os.MkdirAll(filepath.Join(newDir, "uploads", "2026", "11"), 0o755); err != nil {
		t.Fatalf("建目录失败：%v", err)
	}
	keep := filepath.Join(newDir, "uploads", rel)
	if err := os.WriteFile(keep, []byte("png"), 0o644); err != nil {
		t.Fatalf("写文件失败：%v", err)
	}
	// 一个超过宽限期的孤儿文件
	orphan := filepath.Join(newDir, "uploads", "2026", "11", "orphan.png")
	if err := os.WriteFile(orphan, []byte("png"), 0o644); err != nil {
		t.Fatalf("写孤儿失败：%v", err)
	}
	old := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(orphan, old, old); err != nil {
		t.Fatalf("改时间失败：%v", err)
	}
	insertAttachmentRow(t, d, "r31-sweep-000000001", filepath.Join(oldDir, "uploads", rel))

	// 重定位之前：安全阀拦下，整轮放弃（这正是迁移后的真实表现）
	if _, err := SweepOrphanFiles(ctx, d, newDir); err == nil {
		t.Fatalf("前提不成立：基线不一致时对账应被拦下")
	}
	if _, err := os.Stat(orphan); err != nil {
		t.Fatalf("前提不成立：被拦下时不该删任何文件")
	}

	if _, err := RebaseAttachmentPaths(ctx, d, newDir); err != nil {
		t.Fatalf("重定位失败：%v", err)
	}
	res, err := SweepOrphanFiles(ctx, d, newDir)
	if err != nil {
		t.Fatalf("重定位后对账应恢复工作，实际报错：%v", err)
	}
	if res.Deleted != 1 {
		t.Fatalf("应清掉 1 个孤儿，实际 %d", res.Deleted)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatalf("被引用的附件不得删除：%v", err)
	}
	if _, err := os.Stat(orphan); err == nil {
		t.Fatalf("孤儿文件应被删除")
	}
}
