package services

// P6：搜索有界缓存与失效钩子。
//
// ① 无写入时连续翻页来自同一份有序序列，不重复不漏；
// ② 新写入后下一次同查询能看到新内容（写路径已失效缓存）；
// ③ 旁路写端点（这里用 RestoreVersion）也会失效，摘要/命中按新正文重算；
// ④ 缓存条目有上限。

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"notes/internal/db"
)

func TestSearchCachePagingAndInvalidation(t *testing.T) {
	ctx := context.Background()
	st, err := db.OpenWithMigrations(ctx, t.TempDir())
	if err != nil {
		t.Fatalf("临时库启动失败：%v", err)
	}
	defer func() { _ = st.Close() }()
	d := st.DB
	InvalidateSearchCache()
	t.Cleanup(InvalidateSearchCache)

	const n = 120
	for i := 0; i < n; i++ {
		if _, err := CreateNote(ctx, d, CreateNoteInput{
			Title:   fmt.Sprintf("缓存翻页 %03d", i),
			Content: fmt.Sprintf("缓存检索关键词 第 %03d 篇", i),
		}, "2026-12-15T10:00:00Z"); err != nil {
			t.Fatalf("建第 %d 篇失败：%v", i, err)
		}
	}

	p := SearchParams{Q: "缓存检索关键词", Limit: 50}
	seen := map[string]bool{}
	for _, off := range []int{0, 50, 100} {
		p.Offset = off
		r, err := Search(ctx, d, p)
		if err != nil {
			t.Fatalf("offset=%d 搜索失败：%v", off, err)
		}
		if r.Total != n || r.HasMore {
			t.Fatalf("offset=%d total=%d hasMore=%v，期望 %d/false", off, r.Total, r.HasMore, n)
		}
		for _, it := range r.Data {
			if seen[it.UID] {
				t.Fatalf("翻页出现重复结果：%s", it.UID)
			}
			seen[it.UID] = true
		}
	}
	if len(seen) != n {
		t.Fatalf("三页合计 %d 条，期望 %d（漏结果）", len(seen), n)
	}

	// 写入后缓存必须失效：新笔记立即可见。
	added, err := CreateNote(ctx, d, CreateNoteInput{
		Title: "缓存翻页新增", Content: "缓存检索关键词 新增篇",
	}, "2026-12-15T10:00:00Z")
	if err != nil {
		t.Fatalf("新增失败：%v", err)
	}
	p.Offset = 0
	r, err := Search(ctx, d, p)
	if err != nil {
		t.Fatalf("二次搜索失败：%v", err)
	}
	if r.Total != n+1 {
		t.Fatalf("写入后 total = %d，期望 %d（缓存未失效）", r.Total, n+1)
	}
	found := false
	for _, it := range r.Data {
		if it.UID == added.UID {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("新增笔记未出现在首屏（缓存未失效）")
	}
}

func TestSearchCacheInvalidatedByVersionRestore(t *testing.T) {
	ctx := context.Background()
	st, err := db.OpenWithMigrations(ctx, t.TempDir())
	if err != nil {
		t.Fatalf("临时库启动失败：%v", err)
	}
	defer func() { _ = st.Close() }()
	d := st.DB
	InvalidateSearchCache()
	t.Cleanup(InvalidateSearchCache)

	n, err := CreateNote(ctx, d, CreateNoteInput{
		Title: "回滚检索", Content: "alphauniqueword 正文",
	}, "2026-12-15T10:00:00Z")
	if err != nil {
		t.Fatalf("建笔记失败：%v", err)
	}
	v2, _, err := UpdateNote(ctx, d, n.UID, UpdateNoteInput{
		Title: n.Title, Content: "betauniqueword 正文", Version: n.Version,
	}, "2026-12-15T10:05:00Z")
	if err != nil {
		t.Fatalf("改正文失败：%v", err)
	}

	q := SearchParams{Q: "betauniqueword", Limit: 20}
	if r, err := Search(ctx, d, q); err != nil || r.Total != 1 {
		t.Fatalf("回滚前搜索 total=%d err=%v，期望 1", resultTotal(r), err)
	}
	// 第一版快照 id。
	var vid int64
	if err := d.QueryRow(
		`SELECT id FROM note_versions WHERE note_id = ? ORDER BY id DESC LIMIT 1`, n.ID).
		Scan(&vid); err != nil {
		t.Fatalf("读取版本 id 失败：%v", err)
	}
	if _, _, err := RestoreVersion(ctx, d, n.ID, vid, v2.Version, "2026-12-15T10:10:00Z"); err != nil {
		t.Fatalf("回滚失败：%v", err)
	}
	// 缓存若不失效，这里仍会返回 1。
	if r, err := Search(ctx, d, q); err != nil || r.Total != 0 {
		t.Fatalf("回滚后旧正文仍命中：total=%d err=%v（旁路写未失效缓存）", resultTotal(r), err)
	}
	if r, err := Search(ctx, d, SearchParams{Q: "alphauniqueword", Limit: 20}); err != nil || r.Total != 1 {
		t.Fatalf("回滚后新正文未命中：total=%d err=%v", resultTotal(r), err)
	}
}

func TestSearchCacheBypassWritesAndCJK(t *testing.T) {
	ctx, d := newCoverTestDB(t)
	InvalidateSearchCache()
	t.Cleanup(InvalidateSearchCache)

	n, err := CreateNote(ctx, d, CreateNoteInput{
		Title: "旁路缓存", Content: "- [ ] p6task 正文",
	}, "2026-12-15T10:00:00Z")
	if err != nil {
		t.Fatalf("建笔记失败：%v", err)
	}
	cover := `{"cover":"/api/attachments/AAAAAAAAAAAAAAAAAAAAAA/content"}`
	n, _, err = UpdateNote(ctx, d, n.UID, UpdateNoteInput{
		Title: n.Title, Content: n.Content, Metadata: json.RawMessage(cover), Version: n.Version,
	}, "2026-12-15T10:01:00Z")
	if err != nil {
		t.Fatalf("写封面失败：%v", err)
	}

	cacheLen := func() int {
		searchMu.RLock()
		defer searchMu.RUnlock()
		return len(searchCache)
	}
	prime := func() {
		if _, err := Search(ctx, d, SearchParams{Q: "p6task", Limit: 10}); err != nil {
			t.Fatalf("预热缓存失败：%v", err)
		}
		if cacheLen() == 0 {
			t.Fatalf("缓存未被写入，后续无法证明失效")
		}
	}

	// ① SetTaskStatus 改 content（checkbox），必须失效缓存。
	var lineNo int
	var anchor string
	if err := d.QueryRow(
		`SELECT line_no, anchor_hash FROM tasks WHERE note_id = ? ORDER BY line_no LIMIT 1`, n.ID).
		Scan(&lineNo, &anchor); err != nil {
		t.Fatalf("读取任务行失败：%v", err)
	}
	prime()
	if _, c, _, err := SetTaskStatus(ctx, d, n.UID, TaskStatusInput{
		LineNo: lineNo, AnchorHash: anchor, Status: 1, Version: n.Version,
	}, "2026-12-15T10:02:00Z"); err != nil || c != nil {
		t.Fatalf("勾选任务失败：conflict=%v err=%v", c, err)
	}
	if cacheLen() != 0 {
		t.Fatalf("SetTaskStatus 后搜索缓存未失效：%d 条", cacheLen())
	}

	// ② RemoveNoteCover 改 metadata/aliases，必须失效缓存。
	prime()
	if _, err := RemoveNoteCover(ctx, d, n.UID, "2026-12-15T10:03:00Z"); err != nil {
		t.Fatalf("移除封面失败：%v", err)
	}
	if cacheLen() != 0 {
		t.Fatalf("RemoveNoteCover 后搜索缓存未失效：%d 条", cacheLen())
	}

	// ③ 单字 CJK 走 searchSingleCJK 的 LIMIT 1200 回填，offset 切片仍正确。
	for i := 0; i < 3; i++ {
		if _, err := CreateNote(ctx, d, CreateNoteInput{
			Title: fmt.Sprintf("单字回退 %d", i), Content: "猫 单字回退正文",
		}, fmt.Sprintf("2026-12-15T11:0%d:00Z", i)); err != nil {
			t.Fatalf("建单字笔记失败：%v", err)
		}
	}
	r, err := Search(ctx, d, SearchParams{Q: "猫", Limit: 1, Offset: 1})
	if err != nil {
		t.Fatalf("单字搜索失败：%v", err)
	}
	if r.Total != 3 || len(r.Data) != 1 {
		t.Fatalf("单字分页 total=%d len=%d，期望 3/1", r.Total, len(r.Data))
	}
}

func resultTotal(r *SearchResult) int {
	if r == nil {
		return -1
	}
	return r.Total
}

func TestSearchCacheBounded(t *testing.T) {
	ctx, d := newCoverTestDB(t)
	InvalidateSearchCache()
	t.Cleanup(InvalidateSearchCache)
	seedNote(t, d, "searchCacheBounded01", "缓存上限测试", "{}")
	for i := 0; i < 40; i++ {
		if _, err := Search(ctx, d, SearchParams{Q: fmt.Sprintf("缓存上限 %02d", i), Limit: 10}); err != nil {
			t.Fatalf("第 %d 次搜索失败：%v", i, err)
		}
	}
	searchMu.RLock()
	got := len(searchCache)
	searchMu.RUnlock()
	if got > searchCacheKeep {
		t.Fatalf("搜索缓存条目 = %d，超过上限 %d", got, searchCacheKeep)
	}
}
