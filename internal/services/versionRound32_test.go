package services

// 第 32 轮 · 历史版本（5.9）的两条安全语义。
//
// 本轮实测暴露的两个真缺陷，都是"界面承诺了、后端没做到"：
//
//  1. **正文与标题都没变的保存也占一个版本名额**。保存端点同时承载"改正文"和
//     "改属性"两种意图（封面 / 标签 / 别名 / 收藏都会带着未变的 title+content
//     走一次 PUT），而快照里**只有 title + content**（没有 metadata）—— 这种保存
//     落下的是一条与上一版逐字节相同的快照，恢复不出任何东西，却实打实吃掉
//     "单篇最近 N 版"里的一个名额。反复换封面 30 次就能把正文的真实历史挤光。
//
//  2. **`history_enabled=false` 时"恢复"不再留快照**，于是恢复变成永久不可撤销。
//     而对话框在按钮旁边写着"恢复前会自动把当前内容存入版本历史"。5.9 原文是
//     "回滚前**强制**把当前内容插入历史"—— "强制"不能被一个省磁盘的开关关掉。
//     开关只管"普通编辑的自动快照"，不管安全网。

import (
	"database/sql"
	"testing"

	"notes/internal/db"
)

// latestVersionID 取某篇笔记最新一版（id 最大）的 id 与解压后正文。
func latestVersionID(t *testing.T, d *sql.DB, noteID int64) (int64, string) {
	t.Helper()
	var id int64
	var blob []byte
	err := d.QueryRow(
		`SELECT id, content FROM note_versions WHERE note_id = ? ORDER BY id DESC LIMIT 1`,
		noteID).Scan(&id, &blob)
	if err == sql.ErrNoRows {
		return 0, ""
	}
	if err != nil {
		t.Fatalf("读最新版本失败：%v", err)
	}
	body, err := decompress(blob)
	if err != nil {
		t.Fatalf("解压版本失败：%v", err)
	}
	return id, body
}

// TestNoOpSaveDoesNotRecordVersion 钉住"只改属性不占版本名额"。
//
// 前置必须把去重窗口置 0：否则第二次保存本来就会被窗口吞掉，测试会在"窗口生效"
// 和"无变化跳过"两种原因下同时通过 —— 那就是一条永远绿的假判据。
func TestNoOpSaveDoesNotRecordVersion(t *testing.T) {
	ctx, d := newCoverTestDB(t)
	uid := "noteNoopSave00000001"
	id := seedNote(t, d, uid, "原正文", "{}")
	setNumPref(t, d, "history_dedup_minutes", "0")

	// ① 真改正文 → 记一版（旧正文）
	n, _, err := UpdateNote(ctx, d, uid, UpdateNoteInput{
		Title: "封面测试", Content: "新正文", Version: 1,
	}, now1())
	if err != nil {
		t.Fatalf("第一次保存失败：%v", err)
	}
	if got := countVersions(t, d, id); got != 1 {
		t.Fatalf("改正文后应有 1 版，实际 %d", got)
	}

	// ② 正文与标题都不变，只改 metadata → **不记新版**
	n2, _, err := UpdateNote(ctx, d, uid, UpdateNoteInput{
		Title: "封面测试", Content: "新正文",
		Metadata: []byte(`{"colour":"blue"}`), Version: n.Version,
	}, now2())
	if err != nil {
		t.Fatalf("第二次保存（只改属性）失败：%v", err)
	}
	if got := countVersions(t, d, id); got != 1 {
		t.Fatalf("只改属性不得新增版本，实际 %d 版（这正是把真实历史挤光的来源）", got)
	}
	if n2.Version != n.Version+1 {
		t.Fatalf("只改属性仍应推进乐观锁版本号：%d → %d", n.Version, n2.Version)
	}

	// ③ 再真改一次 → 恢复到正常记账（证明②不是把后续记录也关掉了）
	if _, _, err := UpdateNote(ctx, d, uid, UpdateNoteInput{
		Title: "封面测试", Content: "第三版正文", Version: n2.Version,
	}, now3()); err != nil {
		t.Fatalf("第三次保存失败：%v", err)
	}
	if got := countVersions(t, d, id); got != 2 {
		t.Fatalf("真改正文后应累计 2 版，实际 %d", got)
	}
	if _, body := latestVersionID(t, d, id); body != "新正文" {
		t.Fatalf("最新一版应是保存前的正文「新正文」，实际 %q", body)
	}
}

// TestRestoreKeepsSnapshotWhenHistoryDisabled 钉住安全网：开关只关自动快照。
func TestRestoreKeepsSnapshotWhenHistoryDisabled(t *testing.T) {
	ctx, d := newCoverTestDB(t)
	uid := "noteRestoreOff0000001"
	id := seedNote(t, d, uid, "原始正文", "{}")
	setNumPref(t, d, "history_dedup_minutes", "0")

	if _, _, err := UpdateNote(ctx, d, uid, UpdateNoteInput{
		Title: "封面测试", Content: "第二版", Version: 1,
	}, now1()); err != nil {
		t.Fatalf("第一次保存失败：%v", err)
	}
	target, _ := latestVersionID(t, d, id) // 「原始正文」那一版

	// 关掉自动快照
	setNumPref(t, d, "history_enabled", "false")

	// 关闭状态下再改一次：不记版本（证明开关确实在起作用）
	n, _, err := UpdateNote(ctx, d, uid, UpdateNoteInput{
		Title: "封面测试", Content: "关闭开关后的正文", Version: 2,
	}, now2())
	if err != nil {
		t.Fatalf("关闭开关后保存失败：%v", err)
	}
	if got := countVersions(t, d, id); got != 1 {
		t.Fatalf("关闭开关后不得新增版本，实际 %d", got)
	}

	// 恢复：**必须**留一版，否则这一步不可撤销
	restored, _, err := RestoreVersion(ctx, d, id, target, n.Version, now3())
	if err != nil {
		t.Fatalf("恢复失败：%v", err)
	}
	if restored.Content != "原始正文" {
		t.Fatalf("恢复后正文应是「原始正文」，实际 %q", restored.Content)
	}
	if got := countVersions(t, d, id); got != 2 {
		t.Fatalf("恢复必须留下「恢复前」那一版（关闭开关也一样），实际 %d 版", got)
	}
	if _, body := latestVersionID(t, d, id); body != "关闭开关后的正文" {
		t.Fatalf("恢复前的内容没有被记进历史，最新一版是 %q", body)
	}

	// 再恢复回来 → 字面回到恢复前，证明"恢复"确实可撤销
	preID, _ := latestVersionID(t, d, id)
	back, _, err := RestoreVersion(ctx, d, id, preID, restored.Version, now4())
	if err != nil {
		t.Fatalf("再次恢复失败：%v", err)
	}
	if back.Content != "关闭开关后的正文" {
		t.Fatalf("恢复应可撤销，期望回到「关闭开关后的正文」，实际 %q", back.Content)
	}
}

// TestForcedSnapshotIgnoresHistorySwitch 是上一条的底层规则（合并也走 force）。
func TestForcedSnapshotIgnoresHistorySwitch(t *testing.T) {
	ctx, d := newCoverTestDB(t)
	id := seedNote(t, d, "noteForceSnap00000001", "正文", "{}")
	setNumPref(t, d, "history_enabled", "false")

	if err := db.WithWriteTx(ctx, d, func(conn *sql.Conn) error {
		return recordVersion(ctx, conn, id, "标题", "破坏性操作前的正文", now1(), true)
	}); err != nil {
		t.Fatalf("强制快照失败：%v", err)
	}
	if got := countVersions(t, d, id); got != 1 {
		t.Fatalf("force 必须绕开 history_enabled，实际 %d 版", got)
	}

	// 对照：force=false 时同一个开关仍然生效（否则上面的结论没有意义）
	if err := db.WithWriteTx(ctx, d, func(conn *sql.Conn) error {
		return recordVersion(ctx, conn, id, "标题", "普通编辑的正文", now2(), false)
	}); err != nil {
		t.Fatalf("普通快照失败：%v", err)
	}
	if got := countVersions(t, d, id); got != 1 {
		t.Fatalf("普通快照仍应被开关拦下，实际 %d 版", got)
	}
}

// now1..now4 是同一"天"内递增的时间戳：都远超默认 15 分钟去重窗口，
// 需要时把窗口置 0 也不会因字符串相等而互相干扰。
func now1() string { return "2026-10-30T10:00:00Z" }
func now2() string { return "2026-10-30T11:00:00Z" }
func now3() string { return "2026-10-30T12:00:00Z" }
func now4() string { return "2026-10-30T13:00:00Z" }
