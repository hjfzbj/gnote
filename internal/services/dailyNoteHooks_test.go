package services

// B4：每日笔记新建必须与普通保存同口径 —— 记今日统计、进索引、失效搜索/图谱缓存。

import (
	"context"
	"testing"

	"notes/internal/db"
)

func TestCreateDailyNoteHooks(t *testing.T) {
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

	res, err := GetOrCreateDailyNote(ctx, d, date, now)
	if err != nil {
		t.Fatalf("创建每日笔记失败：%v", err)
	}
	if !res.Created || res.Note == nil {
		t.Fatalf("期望本次新建并返回笔记，实际 %+v", res)
	}

	// ① 搜索缓存已失效：同一条查询立刻能看到它。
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
}
