package services

// 第二十轮 · 未使用附件（P1）。
//
// 缺口：`attachments.note_id` 只表示"上传时绑定过"（设计 5.2.2 的引用判据表
// 已明确它不能单独作为"仍被引用"的依据）。用户在正文里把一张图删掉之后：
//
//   - 行仍挂着 note_id     ⇒ 不满足补记条件 `note_id IS NULL`；
//   - orphaned_at 仍是 NULL ⇒ 不满足删除条件 `orphaned_at < cutoff`。
//
// 于是它既不进待清理队列、也永不被删除 —— 磁盘只增不减。
//
// 本文件钉住三件事（第二十六轮更新判据）：
//  1. 补标只命中"现行正文 / 封面零引用"的行；**历史版本引用不挡补标** ——
//     旧口径把它也算进"在用"，于是用户删掉正文里的图后，保存动作留下的旧版本
//     会让这张图永远挂着 note_id、永远不进队列、界面还写"已被笔记引用"。
//     版本引用只阻止物理删除，见 filterOrphanVictims。
//  2. 补标之后，宽限期一过，零引用的行真的会被删掉（缝隙被堵上）；
//  3. 反向：正文重新引用时（保存 / 回滚）立刻把它从队列里拉回来。

import (
	"context"
	"database/sql"
	"testing"

	"notes/internal/db"
)

// setNumPref 写一条数值偏好（测试内自用）。
func setNumPref(t *testing.T, d *sql.DB, key, value string) {
	t.Helper()
	if _, err := d.Exec(
		`INSERT INTO preferences(key, value) VALUES(?, ?)
		 ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value); err != nil {
		t.Fatalf("写偏好 %s 失败：%v", key, err)
	}
}

// markUnused 在事务内跑一次补标，返回标记条数。
func markUnused(t *testing.T, ctx context.Context, d *sql.DB, now string) int {
	t.Helper()
	var marked int
	if err := db.WithWriteTx(ctx, d, func(conn *sql.Conn) error {
		var e error
		marked, e = MarkUnusedAttachments(ctx, conn, now, 100)
		return e
	}); err != nil {
		t.Fatalf("未使用附件补标失败：%v", err)
	}
	return marked
}

// TestMarkUnusedAttachmentsMarksOnlyUnreferenced 钉住判据的四个方向：
// 正文引用、封面引用算"在用"；历史版本引用**只挡物理删除，不挡进队列**；
// 刚上传不到 24 h 的行必须原样留着 —— 那是还没插进正文的图。
func TestMarkUnusedAttachmentsMarksOnlyUnreferenced(t *testing.T) {
	ctx, d := newCoverTestDB(t)

	const (
		inUse       = "attUnusedInUse0000001" // 正文引用
		gone        = "attUnusedGone00000001" // 现行零引用 ⇒ 该被标
		coverOnly   = "attUnusedCover0000001" // 只被 metadata.cover 引用
		versionOnly = "attUnusedVer000000001" // 只被历史版本引用 ⇒ 也要进队列
		fresh       = "attUnusedFresh0000001" // 零引用，但刚上传（宽限期内）
	)
	noteID := seedNote(t, d, "noteUnusedScan000001",
		"正文里只有这张：![a](/api/attachments/"+inUse+"/content)",
		`{"cover":"`+coverOnly+`"}`)
	for _, uid := range []string{inUse, gone, coverOnly, versionOnly, fresh} {
		seedAttachment(t, d, noteID, uid)
	}
	// 除 fresh 之外全部改成"很久以前上传"，跳过 24 h 宽限。
	if _, err := d.Exec(
		`UPDATE attachments SET created_at = '2026-09-01T00:00:00Z' WHERE uid IN (?, ?, ?, ?)`,
		inUse, gone, coverOnly, versionOnly); err != nil {
		t.Fatalf("改创建时间失败：%v", err)
	}
	vid := insertVersion(t, d, noteID, "历史版本里还有那张图", "2026-09-01T00:00:00Z")
	if _, err := d.Exec(`UPDATE note_versions SET attach_refs = ? WHERE id = ?`,
		" "+versionOnly+" ", vid); err != nil {
		t.Fatalf("写版本附件引用失败：%v", err)
	}

	// gone（零引用）与 versionOnly（仅历史版本引用）都应进队列；后者不进队列
	// 就是第二十六轮修掉的"删了图片却永远看不见"缺陷。
	if n := markUnused(t, ctx, d, coverTestNow); n != 2 {
		t.Fatalf("补标了 %d 条，期望恰好 2 条（%s 与 %s）", n, gone, versionOnly)
	}

	for _, uid := range []string{inUse, coverOnly, fresh} {
		if orp, _ := orphanedAt(t, d, uid); orp != "" {
			t.Fatalf("%s 仍在使用（正文 / 封面 / 宽限期内），不应进待清理队列，实际 orphaned_at=%s", uid, orp)
		}
	}
	for _, uid := range []string{gone, versionOnly} {
		orp, nid := orphanedAt(t, d, uid)
		if orp == "" {
			t.Fatalf("%s 现行零引用，应被补标进待清理队列", uid)
		}
		if nid != nil {
			t.Fatalf("%s 已脱离笔记，note_id 应为 NULL，实际仍指向 %d", uid, *nid)
		}
	}
	// 仅历史版本引用的行进了队列，但**绝不能被物理删除**：恢复旧版本会裂图。
	// filterOrphanVictims 必须把它留在队列里（held），而不是重绑清标记。
	if err := db.WithWriteTx(ctx, d, func(conn *sql.Conn) error {
		var victim attachRow
		if err := conn.QueryRowContext(ctx,
			`SELECT `+attachmentCols+` FROM attachments a WHERE a.uid = ?`, versionOnly).
			Scan(&victim.ID, &victim.UID, &victim.NoteID, &victim.Filename, &victim.Filepath,
				&victim.Mime, &victim.Size, &victim.Sha, &victim.CreatedAt,
				&victim.OrphanedAt, &victim.ForceDeletedAt); err != nil {
			return err
		}
		deletable, held, e := filterOrphanVictims(ctx, conn, []attachRow{victim})
		if e != nil {
			return e
		}
		if len(deletable) != 0 || held != 1 {
			t.Fatalf("仅历史版本引用的行必须保留在队列：deletable=%d held=%d（期望 0/1）",
				len(deletable), held)
		}
		return nil
	}); err != nil {
		t.Fatalf("复查失败：%v", err)
	}
	if orp, _ := orphanedAt(t, d, versionOnly); orp == "" {
		t.Fatalf("版本保护把队列标记清掉了：条目静默消失、磁盘没变")
	}
}

// TestPruneOrphanAttachmentsEventuallyReclaimsUnused 是端到端：缝隙被堵上之后，
// 宽限期一过文件真的会被回收 —— 而不是"标了永远不删"。
func TestPruneOrphanAttachmentsEventuallyReclaimsUnused(t *testing.T) {
	ctx, d := newCoverTestDB(t)
	setNumPref(t, d, "attachment_retain_days", "7")

	const att = "attUnusedReclaim00001"
	noteID := seedNote(t, d, "noteUnusedReclaim001", "正文里已经删掉这张图。", "{}")
	seedAttachment(t, d, noteID, att)
	if _, err := d.Exec(
		`UPDATE attachments SET created_at = '2026-09-01T00:00:00Z' WHERE uid = ?`, att); err != nil {
		t.Fatalf("改创建时间失败：%v", err)
	}

	// 第一轮：只补标，绝不删（orphaned_at = now，离 7 天 cutoff 还远）。
	res, err := PruneOrphanAttachments(ctx, d, coverTestNow)
	if err != nil {
		t.Fatalf("孤儿清理失败：%v", err)
	}
	if res.Marked != 1 || res.Deleted != 0 {
		t.Fatalf("第一轮应只补标不删：Marked=%d（期望 1）Deleted=%d（期望 0）",
			res.Marked, res.Deleted)
	}

	// 把脱离时间挪到 10 天前，模拟宽限期已过。
	if _, err := d.Exec(
		`UPDATE attachments SET orphaned_at = '2026-10-20T04:00:00Z' WHERE uid = ?`, att); err != nil {
		t.Fatalf("改脱离时间失败：%v", err)
	}
	res2, err := PruneOrphanAttachments(ctx, d, coverTestNow)
	if err != nil {
		t.Fatalf("第二轮清理失败：%v", err)
	}
	if res2.Deleted != 1 {
		t.Fatalf("宽限期过后未回收：Deleted=%d（期望 1）", res2.Deleted)
	}
	var left int
	if err := d.QueryRow(`SELECT COUNT(*) FROM attachments WHERE uid = ?`, att).Scan(&left); err != nil {
		t.Fatalf("回查失败：%v", err)
	}
	if left != 0 {
		t.Fatalf("附件行仍在（%d 条）", left)
	}
}

// TestUpdateNoteRebindsAttachmentBackFromQueue 是反向自愈：用户在正文里删了图
// 又加回来（或补插刚上传的附件），保存后就该离开待清理队列 —— 否则附件管理里
// 那张图还在倒计时，30 天后被删，而它明明就在正文里。
func TestUpdateNoteRebindsAttachmentBackFromQueue(t *testing.T) {
	ctx, d := newCoverTestDB(t)

	const att = "attUnusedRebind000001"
	const noteUID = "noteUnusedRebind0001"
	noteID := seedNote(t, d, noteUID, "正文里暂时没有图。", "{}")
	seedAttachment(t, d, noteID, att)
	// 模拟：上一轮补标（或用户手动删过）已经把它送进队列。
	if _, err := d.Exec(
		`UPDATE attachments SET note_id = NULL, orphaned_at = '2026-10-20T04:00:00Z' WHERE uid = ?`,
		att); err != nil {
		t.Fatalf("构造待清理行失败：%v", err)
	}

	var version int
	if err := d.QueryRow(`SELECT version FROM notes WHERE uid = ?`, noteUID).Scan(&version); err != nil {
		t.Fatalf("读版本号失败：%v", err)
	}
	if _, _, err := UpdateNote(ctx, d, noteUID, UpdateNoteInput{
		Title:   "标题",
		Content: "![a](/api/attachments/" + att + "/content)",
		Version: version,
	}, coverTestNow); err != nil {
		t.Fatalf("保存失败：%v", err)
	}

	orp, nid := orphanedAt(t, d, att)
	if orp != "" {
		t.Fatalf("正文重新引用后仍在待清理队列（orphaned_at=%s）", orp)
	}
	if nid == nil || *nid != noteID {
		t.Fatalf("正文重新引用后 note_id 未重绑：%v", nid)
	}
}

// TestVersionRefsPendingStillMarksButNeverDeletes（第二十六轮反转判据）。
//
// 旧实现把 `versionRefsPending` 同时当成"补标闸门"和"删除闸门"：只要有一条
// 存量版本行没回填 attach_refs，整轮补标就被跳过。可"现行正文/封面有没有引用"
// 根本不需要版本索引 —— 结果是用户删完图，队列里什么也没有，界面还写
// "已被笔记引用"。现在：补标照做，**物理删除**仍由 filterOrphanVictims 保守跳过。
func TestVersionRefsPendingStillMarksButNeverDeletes(t *testing.T) {
	ctx, d := newCoverTestDB(t)

	const att = "attUnusedPending00001"
	noteID := seedNote(t, d, "noteUnusedPending001", "正文里没有图。", "{}")
	seedAttachment(t, d, noteID, att)
	if _, err := d.Exec(
		`UPDATE attachments SET created_at = '2026-09-01T00:00:00Z' WHERE uid = ?`, att); err != nil {
		t.Fatalf("改创建时间失败：%v", err)
	}
	// 一条 attach_refs 为 NULL 的存量版本行（migration 013 之前写入的形态）。
	vid := insertVersion(t, d, noteID, "存量版本", "2026-09-01T00:00:00Z")
	if _, err := d.Exec(`UPDATE note_versions SET attach_refs = NULL WHERE id = ?`, vid); err != nil {
		t.Fatalf("构造未回填版本行失败：%v", err)
	}

	if n := markUnused(t, ctx, d, coverTestNow); n != 1 {
		t.Fatalf("现行零引用是确定的，回填未完成也应补标 1 条，实际 %d 条", n)
	}
	if orp, _ := orphanedAt(t, d, att); orp == "" {
		t.Fatalf("%s 应进待清理队列（只是暂时不能物理删除）", att)
	}
	// 删除闸门没松：未回填时一律不删，且不许把队列标记清掉。
	if err := db.WithWriteTx(ctx, d, func(conn *sql.Conn) error {
		var victim attachRow
		if err := conn.QueryRowContext(ctx,
			`SELECT `+attachmentCols+` FROM attachments a WHERE a.uid = ?`, att).
			Scan(&victim.ID, &victim.UID, &victim.NoteID, &victim.Filename, &victim.Filepath,
				&victim.Mime, &victim.Size, &victim.Sha, &victim.CreatedAt,
				&victim.OrphanedAt, &victim.ForceDeletedAt); err != nil {
			return err
		}
		deletable, held, e := filterOrphanVictims(ctx, conn, []attachRow{victim})
		if e != nil {
			return e
		}
		if len(deletable) != 0 || held != 1 {
			t.Fatalf("回填未完成时必须整批保留：deletable=%d held=%d（期望 0/1）",
				len(deletable), held)
		}
		return nil
	}); err != nil {
		t.Fatalf("复查失败：%v", err)
	}
	if orp, _ := orphanedAt(t, d, att); orp == "" {
		t.Fatalf("保守跳过删除时把队列标记也清了：条目静默消失")
	}
}
