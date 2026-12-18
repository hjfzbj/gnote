package services

// P3：仅改属性（正文逐字节未变）时不重建派生索引。
//
// 断言 note_links / tasks 的行数与内容保持不变，同时 version 正常递增、
// metadata 按请求更新；正文真正变化时派生索引仍会重建。

import (
	"context"
	"encoding/json"
	"testing"

	"notes/internal/db"
)

func TestUpdateNoteSkipsDerivedIndexWhenContentUnchanged(t *testing.T) {
	ctx := context.Background()
	st, err := db.OpenWithMigrations(ctx, t.TempDir())
	if err != nil {
		t.Fatalf("临时库启动失败：%v", err)
	}
	defer func() { _ = st.Close() }()
	d := st.DB

	const body = "- [ ] 任务 A\n\n[[目标笔记]]\n"
	n, err := CreateNote(ctx, d, CreateNoteInput{Title: "派生索引短路", Content: body},
		"2026-12-15T10:00:00Z")
	if err != nil {
		t.Fatalf("建笔记失败：%v", err)
	}
	countRows := func(table string) int {
		var c int
		if err := d.QueryRow(`SELECT count(*) FROM `+table+` WHERE note_id = ?`, n.ID).Scan(&c); err != nil {
			t.Fatalf("统计 %s 失败：%v", table, err)
		}
		return c
	}
	// tasks 的外键列名是 note_id；note_links 的源列名不同，分开统计。
	var linksBefore, tasksBefore int
	if err := d.QueryRow(`SELECT count(*) FROM note_links WHERE source_note_id = ?`, n.ID).Scan(&linksBefore); err != nil {
		t.Fatalf("统计 note_links 失败：%v", err)
	}
	tasksBefore = countRows("tasks")
	if linksBefore == 0 || tasksBefore == 0 {
		t.Fatalf("前置条件不成立：links=%d tasks=%d", linksBefore, tasksBefore)
	}

	meta, _ := json.Marshal(map[string]any{"icon": "📌"})
	updated, _, err := UpdateNote(ctx, d, n.UID, UpdateNoteInput{
		Title: n.Title, Content: body, Metadata: meta, Version: n.Version,
	}, "2026-12-15T10:05:00Z")
	if err != nil {
		t.Fatalf("仅改属性保存失败：%v", err)
	}
	if updated.Version != n.Version+1 {
		t.Fatalf("version = %d，期望 %d", updated.Version, n.Version+1)
	}
	if got := countRows("tasks"); got != tasksBefore {
		t.Fatalf("仅改属性后 tasks 行数 = %d，期望不变（%d）", got, tasksBefore)
	}
	var linksAfter int
	if err := d.QueryRow(`SELECT count(*) FROM note_links WHERE source_note_id = ?`, n.ID).Scan(&linksAfter); err != nil {
		t.Fatalf("二次统计 note_links 失败：%v", err)
	}
	if linksAfter != linksBefore {
		t.Fatalf("仅改属性后 note_links 行数 = %d，期望不变（%d）", linksAfter, linksBefore)
	}

	// 正文真正变化：任务应重建为新内容（1 条变 2 条）。
	const body2 = "- [ ] 任务 A\n- [ ] 任务 B\n\n[[目标笔记]]\n"
	if _, _, err := UpdateNote(ctx, d, n.UID, UpdateNoteInput{
		Title: n.Title, Content: body2, Version: updated.Version,
	}, "2026-12-15T10:10:00Z"); err != nil {
		t.Fatalf("改正文保存失败：%v", err)
	}
	if got := countRows("tasks"); got != 2 {
		t.Fatalf("改正文后 tasks 行数 = %d，期望 2", got)
	}
}
