package services

// B4：每日笔记新建必须与普通保存同口径 —— 记今日统计、进索引、失效搜索/图谱缓存。

import (
	"context"
	"testing"

	"notes/internal/db"
)

func TestCreateDailyNoteHooks(t *testing.T) {
	// 提及/标题索引是包级全局状态，本测试会重建它们；结束时必须还原，
	// 否则会污染同包其它用例（例如 linkService_test 依赖回落 SQL 的路径）。
	preserveIndexGlobals(t)

	ctx := context.Background()
	st, err := db.OpenWithMigrations(ctx, t.TempDir())
	if err != nil {
		t.Fatalf("临时库启动失败：%v", err)
	}
	defer func() { _ = st.Close() }()
	d := st.DB
	InvalidateSearchCache()
	t.Cleanup(InvalidateSearchCache)

	const date = "2026-12-15"
	const now = "2026-12-15T10:00:00+08:00"

	// 先制造一份"今天还没笔记"的空缓存。
	q := SearchParams{Q: date, Limit: 20}
	if r, err := Search(ctx, d, q); err != nil || r.Total != 0 {
		t.Fatalf("前置搜索 total=%d err=%v，期望 0", resultTotal(r), err)
	}

	// 先建好索引：验证新建分支确实把日期 key 增量登记进提及/标题索引，
	// 而不是靠"重建一次"掩盖漏挂。
	if err := RebuildMentionIndex(ctx, d); err != nil {
		t.Fatalf("重建索引失败：%v", err)
	}

	res, err := GetOrCreateDailyNote(ctx, d, date, now)
	if err != nil {
		t.Fatalf("创建每日笔记失败：%v", err)
	}
	if !res.Created || res.Note == nil {
		t.Fatalf("期望本次新建并返回笔记，实际 %+v", res)
	}

	// ① 提及索引与标题索引都必须含日期 key（P2/B4 的互补点）。
	foundMention := false
	for _, ref := range lookupMention(date) {
		if ref.ID == res.Note.ID {
			foundMention = true
			break
		}
	}
	if !foundMention {
		t.Fatalf("每日笔记未登记进提及索引：key=%q", date)
	}
	if id, _, ok := lookupTitleInIndex(titleLookupKey(date)); !ok || id != res.Note.ID {
		t.Fatalf("每日笔记未登记进标题索引：id=%d ok=%v，期望 %d", id, ok, res.Note.ID)
	}

	// ② 搜索缓存已失效：同一条查询立刻能看到它。
	r, err := Search(ctx, d, q)
	if err != nil || r.Total != 1 || len(r.Data) != 1 || r.Data[0].UID != res.Note.UID {
		t.Fatalf("每日笔记未进入搜索：total=%d err=%v", resultTotal(r), err)
	}

	// ② 今日统计：一次编辑、一篇触达、0 新增字数。
	var words, touched, edits int
	if err := d.QueryRow(
		`SELECT words_added, notes_touched, edits FROM daily_stats WHERE date = ?`, date).
		Scan(&words, &touched, &edits); err != nil {
		t.Fatalf("读取今日统计失败：%v", err)
	}
	if words != 0 || touched != 1 || edits != 1 {
		t.Fatalf("今日统计 = words:%d touched:%d edits:%d，期望 0/1/1", words, touched, edits)
	}

	// ③ 幂等：再次获取不新建，也不再累计统计。
	again, err := GetOrCreateDailyNote(ctx, d, date, now)
	if err != nil {
		t.Fatalf("再次获取失败：%v", err)
	}
	if again.Created {
		t.Fatalf("同一天第二次获取不应新建")
	}
	if err := d.QueryRow(
		`SELECT edits FROM daily_stats WHERE date = ?`, date).Scan(&edits); err != nil {
		t.Fatalf("二次读取统计失败：%v", err)
	}
	if edits != 1 {
		t.Fatalf("二次获取把统计累加到 %d，期望 1", edits)
	}

	// ④ 模拟重启后的全量重建：日期仍同时存在于两份索引。
	if err := RebuildMentionIndex(ctx, d); err != nil {
		t.Fatalf("重启重建失败：%v", err)
	}
	if id, _, ok := lookupTitleInIndex(titleLookupKey(date)); !ok || id != res.Note.ID {
		t.Fatalf("重建后标题索引丢失每日笔记：id=%d ok=%v", id, ok)
	}
	found := false
	for _, ref := range lookupMention(date) {
		if ref.ID == res.Note.ID {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("重建后提及索引丢失每日笔记")
	}
}
