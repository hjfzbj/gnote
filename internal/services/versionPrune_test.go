package services

// 第十九轮 · 版本裁剪的**全局**路径（5.9「清理：定时任务，启动时 + 每 24 h」）。
//
// 此前的裁剪只挂在保存 / 恢复路径上（`pruneVersions`，按篇调用）。于是长期不编辑
// 的笔记永远等不到下一次保存，它的版本行也就永远不会过期：用户把
// `history_retain_days` 从 90 改成 7，那篇半年前的笔记仍留着几十个版本。
//
// 本测试钉住两件事：
//  1. 两个上限（天数 / 单篇数量）都会在**没有任何保存动作**的情况下生效；
//  2. 保留的是"最近 N 个"，而不是任意 N 个 —— 删错方向等于把可回滚点删掉、
//     留下最旧的版本，用户点"恢复"会得到最老的内容。

import (
	"database/sql"
	"fmt"
	"testing"
)

// insertVersion 直接插一条版本行（绕过 recordVersion 的去重与偏好判定，
// 便于构造"很久以前"的时间点）。
func insertVersion(t *testing.T, d *sql.DB, noteID int64, body, at string) int64 {
	t.Helper()
	blob, err := compress(body)
	if err != nil {
		t.Fatalf("压缩版本正文失败：%v", err)
	}
	r, err := d.Exec(
		`INSERT INTO note_versions(note_id, title, content, size, created_at, attach_refs)
		 VALUES (?, '标题', ?, ?, ?, '')`, noteID, blob, len(body), at)
	if err != nil {
		t.Fatalf("插入版本失败：%v", err)
	}
	id, err := r.LastInsertId()
	if err != nil {
		t.Fatalf("读版本 id 失败：%v", err)
	}
	return id
}

// countVersions 数某篇笔记剩下的版本条数。
func countVersions(t *testing.T, d *sql.DB, noteID int64) int {
	t.Helper()
	var n int
	if err := d.QueryRow(`SELECT COUNT(*) FROM note_versions WHERE note_id = ?`, noteID).Scan(&n); err != nil {
		t.Fatalf("数版本失败：%v", err)
	}
	return n
}

// TestPruneAllVersionsAppliesBothCaps 是 P2 的核心：不经过任何保存动作，
// 两个上限也要在全局任务里生效，且保留最近的那批。
func TestPruneAllVersionsAppliesBothCaps(t *testing.T) {
	ctx, d := newCoverTestDB(t)

	// A —— 超量：35 个"今天"的版本，只触发数量上限（默认 30）。
	hot := seedNote(t, d, "notePruneHot00000001", "正文", "{}")
	var lastID int64
	for i := 0; i < 35; i++ {
		lastID = insertVersion(t, d, hot, fmt.Sprintf("第 %d 版", i), "2026-10-30T09:00:00Z")
	}

	// B —— 过期：一条 200 天前的 + 一条今天的，只触发时间上限（默认 30 天）。
	old := seedNote(t, d, "notePruneOld00000001", "正文", "{}")
	insertVersion(t, d, old, "很久以前", "2026-01-01T00:00:00Z")
	keepOld := insertVersion(t, d, old, "今天", "2026-10-30T09:00:00Z")

	// C —— 对照：两条上限都不触发，一行都不该动。
	fresh := seedNote(t, d, "notePruneFresh000001", "正文", "{}")
	freshVer := insertVersion(t, d, fresh, "仅一版", "2026-10-30T09:00:00Z")

	res, err := PruneAllVersions(ctx, d, coverTestNow)
	if err != nil {
		t.Fatalf("全局裁剪失败：%v", err)
	}
	if res.ByAge != 1 || res.ByMax != 5 {
		t.Fatalf("裁剪统计不对：按天 %d（期望 1）、按量 %d（期望 5）", res.ByAge, res.ByMax)
	}

	if n := countVersions(t, d, hot); n != 30 {
		t.Fatalf("超量笔记剩 %d 条版本，期望 30", n)
	}
	// 保留的必须是**最近**的 30 条：最小 id 应等于 lastID-29。
	var minID int64
	if err := d.QueryRow(`SELECT MIN(id) FROM note_versions WHERE note_id = ?`, hot).
		Scan(&minID); err != nil {
		t.Fatalf("读最小版本 id 失败：%v", err)
	}
	if minID != lastID-29 {
		t.Fatalf("保留的不是最近 30 版：最小 id=%d，期望 %d（删错方向会把可回滚点删掉）",
			minID, lastID-29)
	}

	if n := countVersions(t, d, old); n != 1 {
		t.Fatalf("过期笔记剩 %d 条版本，期望 1", n)
	}
	var onlyID int64
	if err := d.QueryRow(`SELECT id FROM note_versions WHERE note_id = ?`, old).
		Scan(&onlyID); err != nil {
		t.Fatalf("读版本 id 失败：%v", err)
	}
	if onlyID != keepOld {
		t.Fatalf("过期笔记保留的是 id=%d（旧版），期望 %d（今天那条）", onlyID, keepOld)
	}

	if n := countVersions(t, d, fresh); n != 1 {
		t.Fatalf("未超限的笔记被动了：剩 %d 条", n)
	}
	var freshKept int64
	if err := d.QueryRow(`SELECT id FROM note_versions WHERE note_id = ?`, fresh).
		Scan(&freshKept); err != nil {
		t.Fatalf("读版本 id 失败：%v", err)
	}
	if freshKept != freshVer {
		t.Fatalf("未超限笔记的版本被换掉了：id=%d，期望 %d", freshKept, freshVer)
	}
}

// TestPruneAllVersionsIgnoresHistoryDisabled 钉住一个容易搞反的语义：
// `history_enabled=false` 的意思是"不再记录新版本"，**不是**"冻结已有版本"。
// 若借它跳过裁剪，"关闭版本历史"反而变成永久占用磁盘。
func TestPruneAllVersionsIgnoresHistoryDisabled(t *testing.T) {
	ctx, d := newCoverTestDB(t)
	if _, err := d.Exec(
		`INSERT INTO preferences(key, value) VALUES('history_enabled', 'false')
		 ON CONFLICT(key) DO UPDATE SET value = excluded.value`); err != nil {
		t.Fatalf("写偏好失败：%v", err)
	}

	noteID := seedNote(t, d, "notePruneDisabled001", "正文", "{}")
	insertVersion(t, d, noteID, "很久以前", "2026-01-01T00:00:00Z")

	res, err := PruneAllVersions(ctx, d, coverTestNow)
	if err != nil {
		t.Fatalf("全局裁剪失败：%v", err)
	}
	if res.ByAge != 1 {
		t.Fatalf("关闭版本历史后过期行未被裁剪：ByAge=%d", res.ByAge)
	}
	if n := countVersions(t, d, noteID); n != 0 {
		t.Fatalf("过期版本仍剩 %d 条", n)
	}
}

// TestAttachmentRetainDecoupledFromTrash 是 P1：附件宽限期严格按
// `attachment_retain_days`，**不**与 `trash_retain_days` 取较大值（5.2.2 明文"解耦"）。
//
// 构造：附件保留 7 天、回收站 90 天，某附件在 10 天前脱离笔记且零引用。
//   - 按 7 天：cutoff = 10-23，orphaned_at(10-20) 已过 → 删；
//   - 取 max(90)：cutoff = 08-01，orphaned_at 未过 → 不删（用户设了 7 天却不生效）。
//
// 安全前提由 filterOrphanVictims 保证（删前复查全库正文 + metadata + 版本快照引用），
// 与本测试要钉的"窗口长度"是两件事。
func TestAttachmentRetainDecoupledFromTrash(t *testing.T) {
	ctx, d := newCoverTestDB(t)
	for k, v := range map[string]string{
		"attachment_retain_days": "7",
		"trash_retain_days":      "90",
	} {
		if _, err := d.Exec(
			`INSERT INTO preferences(key, value) VALUES(?, ?)
			 ON CONFLICT(key) DO UPDATE SET value = excluded.value`, k, v); err != nil {
			t.Fatalf("写偏好 %s 失败：%v", k, err)
		}
	}

	const att = "attRetainDecoupled001"
	noteID := seedNote(t, d, "noteRetainDecoupled001", "正文里没有这张图。", "{}")
	seedAttachment(t, d, noteID, att)
	// 10 天前脱离笔记，且没有任何笔记 / 版本引用它。
	if _, err := d.Exec(
		`UPDATE attachments SET note_id = NULL, orphaned_at = '2026-10-20T04:00:00Z' WHERE uid = ?`,
		att); err != nil {
		t.Fatalf("构造脱离附件失败：%v", err)
	}

	res, err := PruneOrphanAttachments(ctx, d, coverTestNow)
	if err != nil {
		t.Fatalf("孤儿清理失败：%v", err)
	}
	if res.Deleted != 1 {
		t.Fatalf("附件保留期没按 attachment_retain_days 生效：Deleted=%d（期望 1）；"+
			"若为 0 说明仍在与 trash_retain_days 取较大值", res.Deleted)
	}
}
