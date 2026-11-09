package services

// 第二十六轮：用户实测「在编辑模式把图片的 markdown 语法整段删掉 → 保存」之后，
// 附件管理既没进待清理队列，也仍写着"已被笔记引用"，属性面板还列着这张图。
//
// 根因不是 GC 写错，而是**保存链路只有"重新引用 → 拉回"，没有"移除引用 → 释放"**：
// 反向动作完全依赖次日 04:00 的 MarkUnusedAttachments（24 h 宽限 + 旧版本闸门），
// 于是用户当天甚至永远都看不到状态变化。本文件钉住修复后的即时语义，并逐条
// 反向证伪「只改标题」「别的笔记还在用」「仅历史版本引用」三种不该误标的情形。

import (
	"context"
	"database/sql"
	"testing"
)

// listRefs 取单个附件在附件管理列表里的"现行引用"标记与来源笔记。
func listRefs(t *testing.T, ctx context.Context, d *sql.DB, uid string) (bool, *string) {
	t.Helper()
	items, _, err := ListAttachments(ctx, d, ListAttachmentsParams{Limit: 200})
	if err != nil {
		t.Fatalf("列附件失败：%v", err)
	}
	for _, a := range items {
		if a.UID == uid {
			return a.Referenced, a.NoteUID
		}
	}
	t.Fatalf("附件 %s 不在列表里", uid)
	return false, nil
}

// putContent 模拟编辑器自动保存（乐观锁版本一并回读）。
func putContent(t *testing.T, ctx context.Context, d *sql.DB, noteUID, title, content, now string) {
	t.Helper()
	var version int
	if err := d.QueryRow(`SELECT version FROM notes WHERE uid = ?`, noteUID).Scan(&version); err != nil {
		t.Fatalf("读版本失败：%v", err)
	}
	if _, _, err := UpdateNote(ctx, d, noteUID, UpdateNoteInput{
		Title: title, Content: content, Version: version,
	}, now); err != nil {
		t.Fatalf("保存失败：%v", err)
	}
}

// TestDeleteImageMarkdownEntersQueueImmediately 是用户实测路径的最小复现。
func TestDeleteImageMarkdownEntersQueueImmediately(t *testing.T) {
	ctx, d := newCoverTestDB(t)
	const (
		noteUID = "noteR26DeleteImg00001"
		att     = "attR26DeleteImg000001"
	)
	withImg := "![pic.png](/api/attachments/" + att + "/content)"
	noteID := seedNote(t, d, noteUID, withImg, "{}")
	seedAttachment(t, d, noteID, att)

	if ref, _ := listRefs(t, ctx, d, att); !ref {
		t.Fatal("前置条件不成立：图片在正文里时 referenced 应为 true")
	}

	putContent(t, ctx, d, noteUID, "标题", "", "2026-11-06T21:00:00Z")

	orp, nid := orphanedAt(t, d, att)
	if orp == "" {
		t.Fatal("删掉图片 markdown 并保存后，附件没有立刻进待清理队列")
	}
	if nid != nil {
		t.Fatalf("已脱离，note_id 应为 NULL（否则属性面板仍列出），实际 %d", *nid)
	}
	if ref, noteUIDPtr := listRefs(t, ctx, d, att); ref || noteUIDPtr != nil {
		t.Fatalf("列表仍把它说成在用：referenced=%v noteUid=%v", ref, noteUIDPtr)
	}
	q, err := ListOrphans(ctx, d, 200)
	if err != nil {
		t.Fatalf("读待清理队列失败：%v", err)
	}
	if q.Count != 1 || len(q.Items) != 1 || q.Items[0].UID != att {
		t.Fatalf("待清理队列里没有这张图：count=%d items=%d", q.Count, len(q.Items))
	}
	// 属性面板的"本篇附件"按**实际引用**（referencedBy）过滤，不该再列出。
	panel, _, err := ListAttachments(ctx, d, ListAttachmentsParams{Limit: 200, ReferencedBy: noteUID})
	if err != nil {
		t.Fatalf("按笔记列附件失败：%v", err)
	}
	for _, a := range panel {
		if a.UID == att {
			t.Fatal("属性面板仍在列出已删除引用的图片")
		}
	}
}

// TestUnrelatedSaveDoesNotReleaseImage 反证：只改标题不该当成一次"删除引用"。
func TestUnrelatedSaveDoesNotReleaseImage(t *testing.T) {
	ctx, d := newCoverTestDB(t)
	const (
		noteUID = "noteR26TitleOnly00001"
		att     = "attR26TitleOnly000001"
	)
	withImg := "![pic.png](/api/attachments/" + att + "/content)"
	noteID := seedNote(t, d, noteUID, withImg, "{}")
	seedAttachment(t, d, noteID, att)

	putContent(t, ctx, d, noteUID, "改了标题", withImg, "2026-11-06T21:00:00Z")

	if orp, _ := orphanedAt(t, d, att); orp != "" {
		t.Fatalf("只改标题却把在用图片标成待清理：orphaned_at=%s", orp)
	}
	if ref, _ := listRefs(t, ctx, d, att); !ref {
		t.Fatal("正文仍在引用，referenced 不应变 false")
	}
}

// TestOtherNoteStillUsesImage 反证：全库复查，别的笔记还在用就不许释放。
func TestOtherNoteStillUsesImage(t *testing.T) {
	ctx, d := newCoverTestDB(t)
	const (
		noteUID = "noteR26Owner000000001"
		other   = "noteR26Other000000001"
		att     = "attR26Shared000000001"
	)
	withImg := "![pic.png](/api/attachments/" + att + "/content)"
	noteID := seedNote(t, d, noteUID, withImg, "{}")
	seedNote(t, d, other, "另一篇也贴了同一张："+withImg, "{}")
	seedAttachment(t, d, noteID, att)

	putContent(t, ctx, d, noteUID, "标题", "", "2026-11-06T21:00:00Z")

	if orp, _ := orphanedAt(t, d, att); orp != "" {
		t.Fatalf("别的笔记仍在引用却被标成待清理：orphaned_at=%s", orp)
	}
	if ref, _ := listRefs(t, ctx, d, att); !ref {
		t.Fatal("别的笔记仍在引用，referenced 应为 true")
	}
}

// TestVersionRefStillEntersQueue 是第二十六轮最容易被漏掉的分支：
// 把 history_dedup_minutes 置 0 后，删除动作会留下一条**带该 uid 的历史版本**。
// 旧口径把它算作"仍被引用" ⇒ 永远不进队列；新口径下它必须进队列（但仍不许
// 物理删除，409 文案也要继续如实报版本引用）。
func TestVersionRefStillEntersQueue(t *testing.T) {
	ctx, d := newCoverTestDB(t)
	setNumPref(t, d, "history_dedup_minutes", "0")
	const (
		noteUID = "noteR26Version0000001"
		att     = "attR26Version00000001"
	)
	withImg := "![pic.png](/api/attachments/" + att + "/content)"
	noteID := seedNote(t, d, noteUID, withImg, "{}")
	seedAttachment(t, d, noteID, att)

	putContent(t, ctx, d, noteUID, "标题", "", "2026-11-06T21:00:00Z")

	refs, err := CountAttachmentRefs(ctx, d, att)
	if err != nil {
		t.Fatalf("统计引用失败：%v", err)
	}
	if refs.Versions == 0 {
		t.Fatal("前置条件不成立：这一版没有留下历史版本引用，测不到版本闸门")
	}
	if orp, _ := orphanedAt(t, d, att); orp == "" {
		t.Fatal("仅历史版本引用时不该挡住进待清理队列")
	}
	// 物理删除仍必须被挡住，且队列标记不许被清掉。
	res, err := PurgeOrphans(ctx, d)
	if err != nil {
		t.Fatalf("立即清理失败：%v", err)
	}
	if res.Deleted != 0 || res.Skipped != 1 {
		t.Fatalf("仅历史版本引用应保留在队列：Deleted=%d Skipped=%d（期望 0/1）",
			res.Deleted, res.Skipped)
	}
	var left int
	if err := d.QueryRow(`SELECT COUNT(*) FROM attachments WHERE uid = ?`, att).Scan(&left); err != nil {
		t.Fatalf("回查失败：%v", err)
	}
	if left != 1 {
		t.Fatalf("历史版本仍在引用却被物理删掉了（恢复旧版本会裂图）：剩 %d 行", left)
	}
}

// TestAttachmentSchemeAlsoReleased 覆盖第二种链接形态（导出/导入会写出的存量写法）。
func TestAttachmentSchemeAlsoReleased(t *testing.T) {
	ctx, d := newCoverTestDB(t)
	const (
		noteUID = "noteR26Scheme00000001"
		att     = "attR26Scheme000000001"
	)
	withImg := "![pic.png](attachment://" + att + ")"
	noteID := seedNote(t, d, noteUID, withImg, "{}")
	seedAttachment(t, d, noteID, att)

	putContent(t, ctx, d, noteUID, "标题", "", "2026-11-06T21:00:00Z")

	if orp, _ := orphanedAt(t, d, att); orp == "" {
		t.Fatal("attachment:// 形态的图片删掉后没有进待清理队列")
	}
}

// TestRestoreVersionReleasesRemovedImage 与 UpdateNote 对称：恢复到更早的无图
// 版本同样是一次"移除引用"，不能只靠定时任务补标。
func TestRestoreVersionReleasesRemovedImage(t *testing.T) {
	ctx, d := newCoverTestDB(t)
	const (
		noteUID = "noteR26Restore0000001"
		att     = "attR26Restore00000001"
	)
	withImg := "![pic.png](/api/attachments/" + att + "/content)"
	noteID := seedNote(t, d, noteUID, withImg, "{}")
	seedAttachment(t, d, noteID, att)

	// 手工留一版"无图正文"，再恢复到它。
	vid := insertVersion(t, d, noteID, "纯文字，没有图", "2026-09-01T00:00:00Z")
	var ver int
	if err := d.QueryRow(`SELECT version FROM notes WHERE uid = ?`, noteUID).Scan(&ver); err != nil {
		t.Fatalf("读版本失败：%v", err)
	}
	if _, _, err := RestoreVersion(ctx, d, noteID, vid, ver, "2026-11-06T21:00:00Z"); err != nil {
		t.Fatalf("恢复版本失败：%v", err)
	}
	if orp, _ := orphanedAt(t, d, att); orp == "" {
		t.Fatal("恢复无图版本后，被移除的图片没有进待清理队列")
	}
}

// TestRemovedUIDsDiffOnly 纯函数级反向证伪：差集必须"旧有 AND 新无"。
func TestRemovedUIDsDiffOnly(t *testing.T) {
	const a = "attR26AAAAAAAAAAAAA1"
	const b = "attR26BBBBBBBBBBBBB1"
	md := func(us ...string) string {
		s := ""
		for _, u := range us {
			s += "![x](/api/attachments/" + u + "/content)\n"
		}
		return s
	}
	if got := removedAttachUIDs(md(a, b), md(a)); len(got) != 1 || got[0] != b {
		t.Fatalf("只删掉 b 时应返回 [b]，实际 %v", got)
	}
	if got := removedAttachUIDs(md(a), md(a)); len(got) != 0 {
		t.Fatalf("正文没变（仅改标题）不该有移除项，实际 %v", got)
	}
	if got := removedAttachUIDs("", md(a)); len(got) != 0 {
		t.Fatalf("新增引用不该被当成移除，实际 %v", got)
	}
	if got := removedAttachUIDs(md(a, b), ""); len(got) != 2 {
		t.Fatalf("两张图全删应返回 2 项，实际 %v", got)
	}
}
