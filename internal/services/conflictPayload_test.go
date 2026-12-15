package services

// B6：409 冲突载荷必须带服务端 updated_at（前端冲突弹窗要展示"对方何时改的"）。

import (
	"testing"
)

func TestConflictPayloadCarriesUpdatedAt(t *testing.T) {
	ctx, d := newCoverTestDB(t)

	n, err := CreateNote(ctx, d, CreateNoteInput{
		Title: "冲突时间", Content: "- [ ] 任务\n正文",
	}, "2026-12-15T10:00:00Z")
	if err != nil {
		t.Fatalf("建笔记失败：%v", err)
	}
	// 再成功保存一次：既推进 version / updated_at，也留下可回滚的历史版本。
	n, _, err = UpdateNote(ctx, d, n.UID, UpdateNoteInput{
		Title: n.Title, Content: "- [ ] 任务\n正文 v2", Version: n.Version,
	}, "2026-12-15T10:01:00Z")
	if err != nil {
		t.Fatalf("二次保存失败：%v", err)
	}
	if n.UpdatedAt == "" {
		t.Fatalf("前置条件不成立：笔记 updated_at 为空")
	}

	t.Run("UpdateNote", func(t *testing.T) {
		_, c, err := UpdateNote(ctx, d, n.UID, UpdateNoteInput{
			Title: n.Title, Content: n.Content, Version: n.Version + 5,
		}, "2026-12-15T10:05:00Z")
		if c == nil || err == nil {
			t.Fatalf("期望版本冲突，实际 conflict=%v err=%v", c, err)
		}
		if c.UpdatedAt != n.UpdatedAt {
			t.Fatalf("冲突载荷 updatedAt = %q，期望 %q", c.UpdatedAt, n.UpdatedAt)
		}
	})

	t.Run("SetTaskStatus", func(t *testing.T) {
		_, c, _, err := SetTaskStatus(ctx, d, n.UID, TaskStatusInput{
			LineNo: 1, AnchorHash: "x", Status: 1, Version: n.Version + 5,
		}, "2026-12-15T10:05:00Z")
		if c == nil || err == nil {
			t.Fatalf("期望版本冲突，实际 conflict=%v err=%v", c, err)
		}
		if c.UpdatedAt != n.UpdatedAt {
			t.Fatalf("冲突载荷 updatedAt = %q，期望 %q", c.UpdatedAt, n.UpdatedAt)
		}
	})

	t.Run("RestoreVersion", func(t *testing.T) {
		var vid int64
		if err := d.QueryRow(
			`SELECT id FROM note_versions WHERE note_id = ? ORDER BY id DESC LIMIT 1`, n.ID).
			Scan(&vid); err != nil {
			t.Fatalf("没有可回滚的历史版本：%v", err)
		}
		_, c, err := RestoreVersion(ctx, d, n.ID, vid, n.Version+5, "2026-12-15T10:05:00Z")
		if c == nil || err == nil {
			t.Fatalf("期望版本冲突，实际 conflict=%v err=%v", c, err)
		}
		if c.UpdatedAt != n.UpdatedAt {
			t.Fatalf("冲突载荷 updatedAt = %q，期望 %q", c.UpdatedAt, n.UpdatedAt)
		}
	})
}
