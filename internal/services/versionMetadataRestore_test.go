package services

// D1：版本回滚只恢复 title + content，metadata 保持当前值，仅做"减法对齐"。
// 锁定两条分支：无需对齐时 metadata 逐字节不变；需要对齐时只删失效的
// imageSizes 键/cover，不丢其它属性。

import (
	"context"
	"database/sql"
	"encoding/json"
	"testing"

	"notes/internal/db"
)

type versionFixture struct {
	ctx     context.Context
	d       *sql.DB
	note    *Note
	version int64
}

// seedVersionFixture 造出：当前正文 = newContent，且历史里有一版 oldContent。
// 随后单独把 metadata 写成 meta（不改正文，不会产生新快照）。
func seedVersionFixture(t *testing.T, meta, oldContent, newContent string) *versionFixture {
	t.Helper()
	ctx := context.Background()
	st, err := db.OpenWithMigrations(ctx, t.TempDir())
	if err != nil {
		t.Fatalf("临时库启动失败：%v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	d := st.DB

	n, err := CreateNote(ctx, d, CreateNoteInput{Title: "回滚属性", Content: oldContent},
		"2026-12-15T10:00:00Z")
	if err != nil {
		t.Fatalf("建笔记失败：%v", err)
	}
	n, _, err = UpdateNote(ctx, d, n.UID, UpdateNoteInput{
		Title: n.Title, Content: newContent, Version: n.Version,
	}, "2026-12-15T10:01:00Z")
	if err != nil {
		t.Fatalf("改正文失败：%v", err)
	}
	var vid int64
	if err := d.QueryRow(
		`SELECT id FROM note_versions WHERE note_id = ? ORDER BY id DESC LIMIT 1`, n.ID).
		Scan(&vid); err != nil {
		t.Fatalf("取历史版本失败：%v", err)
	}
	n, _, err = UpdateNote(ctx, d, n.UID, UpdateNoteInput{
		Title: n.Title, Content: n.Content, Metadata: json.RawMessage(meta), Version: n.Version,
	}, "2026-12-15T10:02:00Z")
	if err != nil {
		t.Fatalf("写 metadata 失败：%v", err)
	}
	return &versionFixture{ctx: ctx, d: d, note: n, version: vid}
}

func (f *versionFixture) restore(t *testing.T) *Note {
	t.Helper()
	out, _, err := RestoreVersion(f.ctx, f.d, f.note.ID, f.version, f.note.Version,
		"2026-12-15T10:03:00Z")
	if err != nil {
		t.Fatalf("回滚失败：%v", err)
	}
	return out
}

func TestRestoreVersionKeepsMetadataByteForByteWhenNoAlignmentNeeded(t *testing.T) {
	const meta = `{"icon":"🔥","aliases":["别名"]}`
	f := seedVersionFixture(t, meta, "旧正文 alpha", "新正文 beta")

	var before int
	if err := f.d.QueryRow(`SELECT COUNT(*) FROM note_versions WHERE note_id = ?`, f.note.ID).
		Scan(&before); err != nil {
		t.Fatalf("读版本数失败：%v", err)
	}
	out := f.restore(t)
	if out.Content != "旧正文 alpha" {
		t.Fatalf("回滚后正文 = %q，期望旧正文", out.Content)
	}
	// PUT 本身会重序列化 metadata（键序变化）；"逐字节不变"应以**回滚前**的
	// 库内值为基准，而不是测试传入的原始串。
	if string(out.Metadata) != string(f.note.Metadata) {
		t.Fatalf("无需对齐时 metadata 被改写：%q，期望 %q", out.Metadata, f.note.Metadata)
	}
	if out.Version <= f.note.Version {
		t.Fatalf("回滚后 version 未递增：%d", out.Version)
	}
	var after int
	if err := f.d.QueryRow(`SELECT COUNT(*) FROM note_versions WHERE note_id = ?`, f.note.ID).
		Scan(&after); err != nil {
		t.Fatalf("读版本数失败：%v", err)
	}
	if after != before+1 {
		t.Fatalf("回滚未强制执行留版：%d → %d", before, after)
	}
}

func TestRestoreVersionAlignsImageSizesSubtractively(t *testing.T) {
	const meta = `{"icon":"📌","imageSizes":{"keepuid":"100x","dropuid":"200x"}}`
	f := seedVersionFixture(t, meta, "旧正文 alpha keepuid", "新正文 beta")

	out := f.restore(t)
	var m map[string]interface{}
	if err := json.Unmarshal(out.Metadata, &m); err != nil {
		t.Fatalf("回滚 metadata 非法：%v（%s）", err, out.Metadata)
	}
	if m["icon"] != "📌" {
		t.Fatalf("其它属性丢失：%v", m)
	}
	sizes, _ := m["imageSizes"].(map[string]interface{})
	if _, ok := sizes["keepuid"]; !ok {
		t.Fatalf("仍被正文引用的 imageSizes 键被删：%v", sizes)
	}
	if _, ok := sizes["dropuid"]; ok {
		t.Fatalf("已不再引用的 imageSizes 键未删：%v", sizes)
	}
}
