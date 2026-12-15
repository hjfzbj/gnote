package services

// P2：wiki 标题索引与 SQL 口径的等价性。
//
// 覆盖：标题命中优先于别名（即使别名那条更新）、同名取最近更新、别名含空格的多词
// 短语、增量登记与摘除、索引未构建时回落 SQL 的开关不被误置。

import (
	"context"
	"testing"
)

// preserveIndexGlobals 快照并还原包级标题/提及索引。
// 重建过索引的用例（导入全流程、每日笔记挂钩）必须调用，否则会把其它用例
// 逼出"索引未构建 → 回落 SQL"的路径，产生与改动无关的连锁失败。
func preserveIndexGlobals(t *testing.T) {
	t.Helper()
	titleMu.Lock()
	prevIndex, prevKeys, prevBuilt := titleIndex, titleKeys, titleBuilt
	titleMu.Unlock()
	mentionMu.Lock()
	prevMentionIndex, prevMentionKeys := mentionIndex, mentionKeys
	mentionMu.Unlock()
	t.Cleanup(func() {
		titleMu.Lock()
		titleIndex, titleKeys, titleBuilt = prevIndex, prevKeys, prevBuilt
		titleMu.Unlock()
		mentionMu.Lock()
		mentionIndex, mentionKeys = prevMentionIndex, prevMentionKeys
		mentionMu.Unlock()
	})
}

func TestTitleIndexLookupSemantics(t *testing.T) {
	preserveIndexGlobals(t)

	replaceTitleIndex([]titleSeed{
		{ID: 1, UID: "uid-1", Title: "Foo", UpdatedAt: "2026-01-01T00:00:00Z"},
		// 别名命中，但更新时间更晚：仍必须排在标题命中之后。
		{ID: 2, UID: "uid-2", Title: "Other", Aliases: "Foo", UpdatedAt: "2027-01-01T00:00:00Z"},
		// 同名笔记：取 updated_at 更晚的这篇。
		{ID: 3, UID: "uid-3", Title: "Foo", UpdatedAt: "2026-06-01T00:00:00Z"},
		{ID: 4, UID: "uid-4", Title: "Multi", Aliases: "two words", UpdatedAt: "2026-01-01T00:00:00Z"},
	})

	ctx := context.Background()
	cases := []struct {
		q    string
		want int64
	}{
		{"Foo", 3},
		{"  foo  ", 3}, // lower(trim())
		{"Other", 2},
		{"two words", 4},
		{"two", 4},
		{"words", 4},
		{"不存在", 0},
	}
	for _, tc := range cases {
		id, uid, err := lookupNoteByTitle(ctx, nil, tc.q)
		if err != nil {
			t.Fatalf("查询 %q 失败：%v", tc.q, err)
		}
		if id != tc.want {
			t.Fatalf("查询 %q = (%d,%q)，期望 id=%d", tc.q, id, uid, tc.want)
		}
	}

	// 增量登记：新同名笔记更新更晚 → 命中它。
	updateTitleIndex(5, "uid-5", "Foo", "", "2028-01-01T00:00:00Z")
	if id, _, _ := lookupNoteByTitle(ctx, nil, "Foo"); id != 5 {
		t.Fatalf("增量更新后 Foo = %d，期望 5", id)
	}
	// 摘除后回到 3（而不是别名那条 2）。
	dropTitleIndex(5)
	if id, _, _ := lookupNoteByTitle(ctx, nil, "Foo"); id != 3 {
		t.Fatalf("摘除后 Foo = %d，期望 3", id)
	}
}
