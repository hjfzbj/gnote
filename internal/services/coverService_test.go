package services

// 封面（`metadata.cover`）的服务端回归测试（第六十八轮）。
//
// 这里覆盖的是**一条链**，而不是三个孤立函数 —— 用户报的三件事本来就是同一件事
// 的三个阶段：
//
//  1. 卡片不显示封面（口径不一致，前端那条在 web/tests/cover-uid.test.ts）
//  2. 点"移除"后附件仍然占用（没人去释放）
//  3. 重传同一张图存了两份（上传不去重）
//
// 判据全部回读数据库真实状态：`metadata` 里还有没有 cover 键、附件行的
// `orphaned_at` 有没有被写上、`note_id` 有没有断开。只看接口返回 200 是没用的
// —— 旧实现的"移除"返回的也是 200，附件却一条都没动。

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"notes/internal/apierr"
	"notes/internal/db"
)

// newCoverTestDB 起一个跑过全部迁移的临时库（与真实启动路径同一个入口）。
func newCoverTestDB(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()
	ctx := context.Background()
	st, err := db.OpenWithMigrations(ctx, t.TempDir())
	if err != nil {
		t.Fatalf("临时库启动失败：%v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return ctx, st.DB
}

const coverTestNow = "2026-10-30T10:00:00Z"

// seedNote 插一篇笔记，返回其整数 id。
func seedNote(t *testing.T, d *sql.DB, uid, content, metadata string) int64 {
	t.Helper()
	if _, err := d.Exec(
		`INSERT INTO notes (uid, title, content, aliases, metadata, created_at, updated_at)
		 VALUES (?, ?, ?, '', ?, ?, ?)`,
		uid, "封面测试", content, metadata, coverTestNow, coverTestNow); err != nil {
		t.Fatalf("插入笔记失败：%v", err)
	}
	var id int64
	if err := d.QueryRow(`SELECT id FROM notes WHERE uid = ?`, uid).Scan(&id); err != nil {
		t.Fatalf("读回 note id 失败：%v", err)
	}
	return id
}

// seedAttachment 给笔记挂一个附件。
func seedAttachment(t *testing.T, d *sql.DB, noteID int64, uid string) {
	t.Helper()
	if _, err := d.Exec(
		`INSERT INTO attachments (uid, note_id, filename, filepath, mime_type, size, sha256, created_at)
		 VALUES (?, ?, 'cover.png', 'ab/cd', 'image/png', 1024, 'deadbeef', ?)`,
		uid, noteID, coverTestNow); err != nil {
		t.Fatalf("插入附件失败：%v", err)
	}
}

// readMeta 回读笔记的 metadata 原文。
func readMeta(t *testing.T, d *sql.DB, uid string) string {
	t.Helper()
	var meta string
	if err := d.QueryRow(`SELECT metadata FROM notes WHERE uid = ?`, uid).Scan(&meta); err != nil {
		t.Fatalf("读 metadata 失败：%v", err)
	}
	return meta
}

// orphanedAt 回读附件的孤儿标记（未标记返回空串）与 note_id（断开返回 nil）。
func orphanedAt(t *testing.T, d *sql.DB, uid string) (string, *int64) {
	t.Helper()
	var orp sql.NullString
	var noteID sql.NullInt64
	if err := d.QueryRow(
		`SELECT orphaned_at, note_id FROM attachments WHERE uid = ?`, uid).
		Scan(&orp, &noteID); err != nil {
		t.Fatalf("读附件失败：%v", err)
	}
	if noteID.Valid {
		v := noteID.Int64
		return orp.String, &v
	}
	return orp.String, nil
}

// TestAttachmentUIDFromCover 钉住"两种形态都认、可疑值一律不认"。
//
// 最后一条最重要：拿不准时返回空 ⇒ 调用方只清 metadata、**不动附件表**。
// 宁可多留一行附件（有孤儿清理兜底），也不能拿猜出来的串去删别人的附件。
func TestAttachmentUIDFromCover(t *testing.T) {
	cases := []struct{ in, want string }{
		{"AbCdEf0123456789", "AbCdEf0123456789"},
		{"/api/attachments/AbCdEf0123456789/content", "AbCdEf0123456789"},
		{"  /api/attachments/AbC/content?x=1  ", "AbC"},
		{"https://example.com/api/attachments/AbC/content", "AbC"},
		{"", ""},
		{"   ", ""},
		{"https://example.com/a.png", ""}, // 外链：不是附件
		{"folder/other", ""},              // 有路径分隔但不在附件前缀下：不认
	}
	for _, c := range cases {
		if got := AttachmentUIDFromCover(c.in); got != c.want {
			t.Errorf("AttachmentUIDFromCover(%q) = %q，期望 %q", c.in, got, c.want)
		}
	}
}

// TestRemoveNoteCoverReleasesAttachment 是用户报的第 2 件事的正解：
// 封面移除后，附件必须真的被释放（进孤儿队列），而不只是界面上消失。
func TestRemoveNoteCoverReleasesAttachment(t *testing.T) {
	ctx, d := newCoverTestDB(t)
	const noteUID, attUID = "noteCoverOne0000000001", "attCoverOne00000000001"
	id := seedNote(t, d, noteUID, "正文里没有引用这张图。",
		`{"cover":"`+attUID+`","icon":"📕"}`)
	seedAttachment(t, d, id, attUID)

	if _, err := RemoveNoteCover(ctx, d, noteUID, coverTestNow); err != nil {
		t.Fatalf("移除封面失败：%v", err)
	}

	meta := readMeta(t, d, noteUID)
	if strings.Contains(meta, "cover") {
		t.Fatalf("metadata 里还留着 cover：%s", meta)
	}
	// 其它键必须原样保留 —— "改封面把图标弄丢了"是同一类事故。
	if !strings.Contains(meta, "icon") {
		t.Fatalf("移除封面时把别的属性一起删了：%s", meta)
	}
	orp, noteID := orphanedAt(t, d, attUID)
	if orp == "" || noteID != nil {
		t.Fatalf("附件没有被释放：orphaned_at=%q note_id=%v", orp, noteID)
	}
}

// TestRemoveNoteCoverKeepsAttachmentUsedByContent 是"判错代价不对称"的那一侧：
// 正文里还在显示这张图，就**不许**释放附件，否则正文里的图立刻 404。
func TestRemoveNoteCoverKeepsAttachmentUsedByContent(t *testing.T) {
	ctx, d := newCoverTestDB(t)
	const noteUID, attUID = "noteCoverTwo0000000001", "attCoverTwo00000000001"
	body := "封面同一张图也放在正文里：\n\n![图](attachment://" + attUID + ")\n"
	id := seedNote(t, d, noteUID, body, `{"cover":"`+attUID+`"}`)
	seedAttachment(t, d, id, attUID)

	if _, err := RemoveNoteCover(ctx, d, noteUID, coverTestNow); err != nil {
		t.Fatalf("移除封面失败：%v", err)
	}
	if meta := readMeta(t, d, noteUID); strings.Contains(meta, "cover") {
		t.Fatalf("metadata 里还留着 cover：%s", meta)
	}
	orp, noteID := orphanedAt(t, d, attUID)
	if orp != "" || noteID == nil {
		t.Fatalf("正文仍在引用该图，附件却被释放了：orphaned_at=%q note_id=%v", orp, noteID)
	}
}

// TestRemoveNoteCoverIdempotentAndLegacyPath 覆盖两件事：
//   - 历史数据（cover 存整条路径）也能正确释放；
//   - 连点两次不报错（幂等），用户不该看到红字。
func TestRemoveNoteCoverIdempotentAndLegacyPath(t *testing.T) {
	ctx, d := newCoverTestDB(t)
	const noteUID, attUID = "noteCoverThree000000001", "attCoverThree0000000001"
	id := seedNote(t, d, noteUID, "",
		`{"cover":"/api/attachments/`+attUID+`/content"}`)
	seedAttachment(t, d, id, attUID)

	if _, err := RemoveNoteCover(ctx, d, noteUID, coverTestNow); err != nil {
		t.Fatalf("历史写法移除失败：%v", err)
	}
	orp, _ := orphanedAt(t, d, attUID)
	if orp == "" {
		t.Fatal("历史写法（整条路径）没能解析出 uid，附件没被释放")
	}

	// 第二次：没有 cover 键了，必须仍然成功。
	if _, err := RemoveNoteCover(ctx, d, noteUID, coverTestNow); err != nil {
		t.Fatalf("重复移除应当幂等，实际报错：%v", err)
	}
}

// TestRemoveNoteCoverRejectsMissingNote 不存在 / 已删除的笔记必须明确报错，
// 不能静默成功 —— 静默成功会让前端以为"已移除"，重开会发现封面还在。
func TestRemoveNoteCoverRejectsMissingNote(t *testing.T) {
	ctx, d := newCoverTestDB(t)
	if _, err := RemoveNoteCover(ctx, d, "noSuchNote00000000001", coverTestNow); err == nil {
		t.Fatal("不存在的笔记应当报错")
	} else if e, ok := err.(*apierr.Error); !ok || e.Code != apierr.NotFound {
		t.Fatalf("期望 NotFound，实际 %v", err)
	}

	const noteUID = "noteCoverDeleted00000001"
	id := seedNote(t, d, noteUID, "", `{"cover":"attX"}`)
	if _, err := d.Exec(`UPDATE notes SET deleted_at = ? WHERE id = ?`, coverTestNow, id); err != nil {
		t.Fatalf("标记删除失败：%v", err)
	}
	if _, err := RemoveNoteCover(ctx, d, noteUID, coverTestNow); err == nil {
		t.Fatal("回收站里的笔记应当拒绝改属性")
	}
}
