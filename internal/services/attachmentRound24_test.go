package services

// 第二十四轮：附件管理**全场景**回归。
//
// 这一批不是"审代码时想到的边界"，而是用户实际会走的路径：新建笔记时加图、
// 从笔记里删图、删掉带图笔记、导入、合并、复制、恢复版本、封面替换。
// 每条都回读数据库真实状态（尤其 force_deleted_at / note_id / content / 附件行），
// 不看接口返回码，也不看函数有没有报错 —— 附件事故从来不抛错。

import (
	"database/sql"
	"strings"
	"testing"

	"notes/internal/db"
)

// forcedAt 回读"用户显式删除"意图列（空串 = NULL）。
func forcedAt(t *testing.T, d *sql.DB, uid string) string {
	t.Helper()
	var v sql.NullString
	if err := d.QueryRow(`SELECT force_deleted_at FROM attachments WHERE uid = ?`, uid).Scan(&v); err != nil {
		t.Fatalf("读 force_deleted_at 失败：%v", err)
	}
	return v.String
}

// seedNoteWithAttachment 建一篇笔记 + 一张挂在它名下的附件，返回 note id 与正文里的 URL。
func seedNoteWithAttachment(t *testing.T, d *sql.DB, noteUID, attUID, body string) int64 {
	t.Helper()
	id := seedNote(t, d, noteUID, body, "{}")
	seedAttachment(t, d, id, attUID)
	return id
}

// ── 1. 用户确认删除之后，"改个标题再保存"不能把队列条目偷偷拉回来 ──────

// TestForcedDeleteSurvivesUnrelatedSave 钉住第二十三轮遗留的第二个入口。
//
// 用户在附件管理页对一张**正文仍在引用**的图点了删除、看过 409 文案并确认
// （force）。此时正文没改，之后任何一次保存（哪怕只改标题）都会走
// rebindOrphanAttachments —— 它对整篇 content 做匹配，看到 uid 还在就把行拉回
// 正常轨道。界面上"已在待清理队列"的条目凭空消失，磁盘一点没变：与第 23 轮
// 修掉的 GC 复查是同一个"静默违背显式意图"，只是从另一条路进来。
//
// 正确的口径是**只拉回本次新增的引用**：旧正文里已经有的引用不算"重新引用"。
func TestForcedDeleteSurvivesUnrelatedSave(t *testing.T) {
	ctx, d := newCoverTestDB(t)
	const noteUID, attUID = "noteFDSave000000001", "attFDSave00000000001"
	body := "![](/api/attachments/" + attUID + "/content)"
	id := seedNoteWithAttachment(t, d, noteUID, attUID, body)

	if err := MarkOrphanForced(ctx, d, attUID, coverTestNow); err != nil {
		t.Fatalf("用户确认删除失败：%v", err)
	}
	if orp, _ := orphanedAt(t, d, attUID); orp == "" {
		t.Fatal("前置条件不成立：附件没进待清理队列")
	}

	// 模拟一次"正文与 metadata 都没变"的保存（改标题 / 改标签 / 自动保存）。
	err := db.WithWriteTx(ctx, d, func(conn *sql.Conn) error {
		return rebindOrphanAttachments(ctx, conn, id, body, "{}", body, "{}")
	})
	if err != nil {
		t.Fatalf("保存失败：%v", err)
	}
	if orp, noteID := orphanedAt(t, d, attUID); orp == "" || noteID != nil {
		t.Fatalf("仅改标题的保存把用户确认删除的附件拉回了正常轨道：orphaned=%q note=%v",
			orp, noteID)
	}
	if forcedAt(t, d, attUID) == "" {
		t.Fatal("显式删除意图被无关联的保存清掉了")
	}
}

// ── 2. 真正"重新引用"要能拉回，并且把旧的删除意图作废 ─────────────────

// TestRebindOnNewReferenceClearsForcedIntent 是上一条的反向面：不能一刀切地
// "force 行永远不许 rebind" —— 用户 force 删除后又把图插回正文、或从历史版本
// 恢复出这段引用，此刻正文是他刚写下的，图必须回到正常轨道且 force 失效。
// 否则清理时跳过复查，30 天后用户刚写下的正文会裂图。
func TestRebindOnNewReferenceClearsForcedIntent(t *testing.T) {
	ctx, d := newCoverTestDB(t)
	const noteUID, attUID = "noteFDRebind00000001", "attFDRebind000000001"
	oldBody := "这张图已经删了。"
	id := seedNoteWithAttachment(t, d, noteUID, attUID, oldBody)

	if err := MarkOrphanForced(ctx, d, attUID, coverTestNow); err != nil {
		t.Fatalf("用户确认删除失败：%v", err)
	}
	newBody := "重新贴回来：![](/api/attachments/" + attUID + "/content)"
	err := db.WithWriteTx(ctx, d, func(conn *sql.Conn) error {
		return rebindOrphanAttachments(ctx, conn, id, newBody, "{}", oldBody, "{}")
	})
	if err != nil {
		t.Fatalf("保存失败：%v", err)
	}
	if orp, noteID := orphanedAt(t, d, attUID); orp != "" || noteID == nil || *noteID != id {
		t.Fatalf("新增引用没有把附件拉回：orphaned=%q note=%v 期望 %d", orp, noteID, id)
	}
	if f := forcedAt(t, d, attUID); f != "" {
		t.Fatalf("重新引用后旧的删除意图仍生效（force=%q）—— 30 天后会被跳过复查直接删", f)
	}
}

// ── 3. 系统自动产生的孤儿不能冒充"用户确认过的删除" ───────────────────

// TestCoverReleaseIsNotAForcedDelete 钉住 force_deleted_at 的作用域。
//
// 第 23 轮把"用户看过 409 文案并确认"这个意图存进 force_deleted_at，
// 清理时据此跳过引用复查。但 MarkOrphan 同时被两个**没有任何确认弹窗**的系统
// 动作调用：移除封面、替换封面。它们自己写着"判错代价不对称 / 复查是安全网"，
// 一旦带上 force 就等于把安全网关掉 —— 30 天内若引用以别的方式重新出现
// （导入、合并、直接改正文），这张图会被直接删掉。
func TestCoverReleaseIsNotAForcedDelete(t *testing.T) {
	ctx, d := newCoverTestDB(t)
	const noteUID, attUID = "noteCoverFD00000001", "attCoverFD0000000001"
	id := seedNote(t, d, noteUID, "", `{"cover":"`+attUID+`"}`)
	seedAttachment(t, d, id, attUID)

	if _, err := RemoveNoteCover(ctx, d, noteUID, coverTestNow); err != nil {
		t.Fatalf("移除封面失败：%v", err)
	}
	if orp, _ := orphanedAt(t, d, attUID); orp == "" {
		t.Fatal("前置条件不成立：移除封面后附件没进待清理队列")
	}
	if f := forcedAt(t, d, attUID); f != "" {
		t.Fatalf("移除封面（系统自动标记）被写成了用户确认删除：force=%q，清理将跳过引用复查", f)
	}

	// 替换封面同样属于系统动作。
	const note2, att2 = "noteCoverSwap0000001", "attCoverSwap00000001"
	id2 := seedNote(t, d, note2, "", `{"cover":"`+att2+`"}`)
	seedAttachment(t, d, id2, att2)
	// ReleaseReplacedCover 在 UpdateNote **提交后**才跑：此刻库里的 cover
	// 已经是新值，旧附件在全库零引用。测试必须还原这个时序，否则旧封面
	// 仍算"在用"，函数会保守地不动（那也是正确行为）。
	newMeta := `{"cover":"anotherAttUid000001"}`
	if _, err := d.Exec(`UPDATE notes SET metadata = ? WHERE uid = ?`, newMeta, note2); err != nil {
		t.Fatalf("模拟封面已替换失败：%v", err)
	}
	ReleaseReplacedCover(ctx, d, `{"cover":"`+att2+`"}`, newMeta, coverTestNow)
	if orp, _ := orphanedAt(t, d, att2); orp == "" {
		t.Fatal("前置条件不成立：替换封面后旧附件没进待清理队列")
	}
	if f := forcedAt(t, d, att2); f != "" {
		t.Fatalf("替换封面（系统自动标记）被写成了用户确认删除：force=%q", f)
	}
}

// ── 4. 未使用补标也是系统动作，不能继承残留的 force ───────────────────

// TestMarkUnusedClearsForcedIntent：force 是"本次队列条目"的意图，
// 行一旦被拉回正常轨道就该清掉；即便因为某些路径残留了，系统补标重新把它
// 送进队列时也必须清 —— 否则这条系统孤儿会跳过复查。
func TestMarkUnusedClearsForcedIntent(t *testing.T) {
	ctx, d := newCoverTestDB(t)
	const noteUID, attUID = "noteUnusedFD00000001", "attUnusedFD0000000001"
	_ = ctx
	id := seedNoteWithAttachment(t, d, noteUID, attUID, "正文里没有这张图。")
	if _, err := d.Exec(
		`UPDATE attachments SET force_deleted_at = ?, created_at = ? WHERE uid = ?`,
		coverTestNow, "2026-01-01T00:00:00Z", attUID); err != nil {
		t.Fatalf("造残留 force 行失败：%v", err)
	}
	if n := runMarkUnused(t, d, coverTestNow); n != 1 {
		t.Fatalf("前置条件不成立：未使用附件没被补标（n=%d）", n)
	}
	if orp, _ := orphanedAt(t, d, attUID); orp == "" {
		t.Fatal("补标后仍在正常轨道")
	}
	_ = id
	if f := forcedAt(t, d, attUID); f != "" {
		t.Fatalf("系统补标继承了旧的删除意图（force=%q）—— 这条孤儿清理时不会复查引用", f)
	}
}

// ── 5/6. 复制与合并必须改写两种附件链接形态 ────────────────────────────

// 正文里除了 /api/attachments/<uid>/content，还存在 attachment://<uid>
// （导出 / 导入侧承认的存量形态，版本引用索引 extractAttachRefs 两种都认）。
// DuplicateNote / MergeNotes 的替换只拼了前一种 URL：副本 / 合并目标的正文
// 仍指向源笔记的附件行。源笔记进回收站后被彻底删除 → 那些行标为孤儿 →
// 30 天后物理文件消失，而副本里明明"有"这张图。与第 16 轮修的延迟数据丢失同因。

func TestDuplicateRewritesAttachmentSchemeLink(t *testing.T) {
	ctx, d := newCoverTestDB(t)
	const noteUID, attUID = "noteDupScheme0000001", "attDupScheme000000001"
	id := seedNote(t, d, noteUID,
		"![x](attachment://"+attUID+")",
		`{"imageSizes":{"`+attUID+`":"small"}}`)
	seedAttachment(t, d, id, attUID)

	copyNote, err := DuplicateNote(ctx, d, noteUID, coverTestNow)
	if err != nil {
		t.Fatalf("复制笔记失败：%v", err)
	}
	if strings.Contains(copyNote.Content, attUID) {
		t.Fatalf("副本正文仍引用源笔记的附件 uid：%s", copyNote.Content)
	}
	var newUID string
	if err := d.QueryRow(
		`SELECT uid FROM attachments WHERE note_id = (SELECT id FROM notes WHERE uid = ?)`,
		copyNote.UID).Scan(&newUID); err != nil {
		t.Fatalf("副本没有自己的附件行：%v", err)
	}
	if newUID == attUID || !strings.Contains(copyNote.Content, newUID) {
		t.Fatalf("副本正文没改写为新 uid：newUID=%q content=%q", newUID, copyNote.Content)
	}
	var meta string
	if err := d.QueryRow(`SELECT metadata FROM notes WHERE uid = ?`, copyNote.UID).Scan(&meta); err != nil {
		t.Fatalf("读副本 metadata 失败：%v", err)
	}
	if !strings.Contains(meta, newUID) || strings.Contains(meta, attUID) {
		t.Fatalf("副本 imageSizes 的键没跟着改写：%s", meta)
	}
	// 源笔记必须原封不动。
	var srcContent string
	if err := d.QueryRow(`SELECT content FROM notes WHERE uid = ?`, noteUID).Scan(&srcContent); err != nil {
		t.Fatalf("读源笔记失败：%v", err)
	}
	if !strings.Contains(srcContent, attUID) {
		t.Fatal("复制改写了源笔记正文（方案书 5.2 明令禁止）")
	}
}

// TestVersionRefCountIsDistinctNotes：409 文案要如实说"多少篇笔记的历史版本
// 仍引用"。旧实现用 `LIMIT 1` 子查询，返回值恒为 0 或 1 —— 两篇笔记的旧版本
// 都引用同一张图时只报"1 篇"，用户据此低估删除后果。
func TestVersionRefCountIsDistinctNotes(t *testing.T) {
	ctx, d := newCoverTestDB(t)
	const att = "attVerCount00000000001"
	for _, uid := range []string{"noteVerCountA0000001", "noteVerCountB0000001"} {
		id := seedNote(t, d, uid, "", "{}")
		if _, err := d.Exec(
			`INSERT INTO note_versions(note_id, title, content, size, created_at, attach_refs)
			 VALUES(?, 'v', ?, 1, ?, ?)`, id, []byte{0}, coverTestNow, " "+att+" "); err != nil {
			t.Fatalf("插入版本行失败：%v", err)
		}
	}
	refs, err := CountAttachmentRefs(ctx, d, att)
	if err != nil {
		t.Fatalf("统计引用失败：%v", err)
	}
	if refs.Versions != 2 {
		t.Fatalf("历史版本引用篇数不对：得到 %d，期望 2（文案会低估后果）", refs.Versions)
	}
}

func TestMergeRewritesAttachmentSchemeLink(t *testing.T) {
	ctx, d := newCoverTestDB(t)
	const (
		srcUID = "noteMergeScheme000001"
		tgtUID = "noteMergeTarget000001"
		attUID = "attMergeScheme00000001"
	)
	srcID := seedNote(t, d, srcUID, "![x](attachment://"+attUID+")", "{}")
	tgtID := seedNote(t, d, tgtUID, "目标正文", "{}")
	seedAttachment(t, d, srcID, attUID)

	merged, _, err := MergeNotes(ctx, d, MergeInput{
		SourceUID: srcUID, SourceVersion: 1,
		TargetUID: tgtUID, TargetVersion: 1,
	}, coverTestNow)
	if err != nil {
		t.Fatalf("合并失败：%v", err)
	}
	if strings.Contains(merged.Content, attUID) {
		t.Fatalf("合并后的正文仍引用源笔记的附件 uid：%s", merged.Content)
	}
	var newUID string
	if err := d.QueryRow(
		`SELECT uid FROM attachments WHERE note_id = ? AND uid <> ?`, tgtID, attUID).
		Scan(&newUID); err != nil {
		t.Fatalf("目标笔记没有继承附件行：%v", err)
	}
	if !strings.Contains(merged.Content, newUID) {
		t.Fatalf("合并后的正文没改写为新 uid：newUID=%q content=%q", newUID, merged.Content)
	}
}
