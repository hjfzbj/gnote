package services

// P5：看板按 6.5 的既定契约保持"服务端不按行数 LIMIT"。
// 该用例锁定 totalTasks / truncated / hiddenTasks 三者的口径，防止后续误加
// LIMIT 500 把"行数截断"错算进 hiddenTasks。

import (
	"testing"
)

func TestKanbanKeepsContractWithoutRowLimit(t *testing.T) {
	ctx, d := newCoverTestDB(t)
	const now = "2026-12-15T10:00:00Z"

	tag1, err := CreateTag(ctx, d, "看板组一", "", now)
	if err != nil {
		t.Fatalf("建标签一失败：%v", err)
	}
	tag2, err := CreateTag(ctx, d, "看板组二", "", now)
	if err != nil {
		t.Fatalf("建标签二失败：%v", err)
	}

	a, err := CreateNote(ctx, d, CreateNoteInput{
		Title: "看板甲", Content: "- [ ] 任务一\n- [ ] 任务二\n",
	}, now)
	if err != nil {
		t.Fatalf("建笔记甲失败：%v", err)
	}
	b, err := CreateNote(ctx, d, CreateNoteInput{
		Title: "看板乙", Content: "- [ ] 任务三\n",
	}, now)
	if err != nil {
		t.Fatalf("建笔记乙失败：%v", err)
	}
	if err := SetNoteTags(ctx, d, a.ID, []int64{tag1.ID}); err != nil {
		t.Fatalf("给甲贴标签失败：%v", err)
	}
	if err := SetNoteTags(ctx, d, b.ID, []int64{tag2.ID}); err != nil {
		t.Fatalf("给乙贴标签失败：%v", err)
	}

	res, err := Kanban(ctx, d, KanbanParams{GroupBy: "tag", LimitGroups: 1})
	if err != nil {
		t.Fatalf("看板查询失败：%v", err)
	}
	if res.TotalTasks != 3 {
		t.Fatalf("totalTasks = %d，期望 3（服务端不得按行数截断）", res.TotalTasks)
	}
	if !res.Truncated || res.TotalGroups != 2 {
		t.Fatalf("truncated=%v totalGroups=%d，期望 true/2", res.Truncated, res.TotalGroups)
	}
	// inGroups 只数本次响应里出现的去重任务：2 条；hidden 应为 3-2=1，
	// 而不是 totalTasks - Σ每列任务数（多标签归属会重复计数）。
	if res.HiddenTasks != 1 {
		t.Fatalf("hiddenTasks = %d，期望 1", res.HiddenTasks)
	}
	if len(res.Groups) != 2 || res.Groups[1].Key != nil {
		t.Fatalf("分组应为 1 个标签组 + 未分类列，实际 %+v", res.Groups)
	}
}
