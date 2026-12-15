package services

// B6：409 冲突载荷必须带服务端 updated_at（前端冲突弹窗要展示"对方何时改的"）。

import (
	"testing"
	"time"
)

// assertUpdatedAt 断言载荷带非空且可解析的 RFC3339 时间（3.1 契约）。
func assertUpdatedAt(t *testing.T, got, want string) {
	t.Helper()
	if got == "" {
		t.Fatalf("冲突载荷 updatedAt 为空")
	}
	if got != want {
		t.Fatalf("冲突载荷 updatedAt = %q，期望 %q", got, want)
	}
	if _, err := time.Parse(time.RFC3339, got); err != nil {
		t.Fatalf("冲突载荷 updatedAt 不是 RFC3339：%q（%v）", got, err)
	}
}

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
		assertUpdatedAt(t, c.UpdatedAt, n.UpdatedAt)
	})

	t.Run("SetTaskStatus", func(t *testing.T) {
		_, c, _, err := SetTaskStatus(ctx, d, n.UID, TaskStatusInput{
			LineNo: 1, AnchorHash: "x", Status: 1, Version: n.Version + 5,
		}, "2026-12-15T10:05:00Z")
		if c == nil || err == nil {
			t.Fatalf("期望版本冲突，实际 conflict=%v err=%v", c, err)
		}
		assertUpdatedAt(t, c.UpdatedAt, n.UpdatedAt)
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
		assertUpdatedAt(t, c.UpdatedAt, n.UpdatedAt)
	})

	t.Run("MergeNotes", func(t *testing.T) {
		src, err := CreateNote(ctx, d, CreateNoteInput{
			Title: "合并源", Content: "源正文",
		}, "2026-12-15T10:00:00Z")
		if err != nil {
			t.Fatalf("建源笔记失败：%v", err)
		}
		tgt, err := CreateNote(ctx, d, CreateNoteInput{
			Title: "合并目标", Content: "目标正文",
		}, "2026-12-15T10:00:00Z")
		if err != nil {
			t.Fatalf("建目标笔记失败：%v", err)
		}
		_, mc, err := MergeNotes(ctx, d, MergeInput{
			SourceUID: src.UID, SourceVersion: src.Version + 5,
			TargetUID: tgt.UID, TargetVersion: tgt.Version,
		}, "2026-12-15T10:05:00Z")
		if mc == nil || err == nil {
			t.Fatalf("期望合并冲突，实际 conflict=%v err=%v", mc, err)
		}
		if mc.Source == nil || mc.Target == nil {
			t.Fatalf("合并冲突必须同时带 source/target：%+v", mc)
		}
		assertUpdatedAt(t, mc.Source.UpdatedAt, src.UpdatedAt)
		assertUpdatedAt(t, mc.Target.UpdatedAt, tgt.UpdatedAt)
	})
}
