package services

// B7：高亮标记改用哨兵字符，正文里的 <mark> 必须原样保留。
//
// 旧实现用 `<mark>`/`</mark>` 作为 snippet 标记，用户正文里真有这两个标签时会被
// 当作高亮标记剥掉，并生成一段"并不存在的命中"——前端按偏移量涂色就会涂错位置。

import (
	"strings"
	"testing"
)

func TestSearchExcerptKeepsLiteralMarkTags(t *testing.T) {
	ctx, d := newCoverTestDB(t)
	const body = `<mark>用户原文</mark> 搜索关键词正文`
	if _, err := CreateNote(ctx, d, CreateNoteInput{Title: "哨兵标记", Content: body},
		"2026-12-15T10:00:00Z"); err != nil {
		t.Fatalf("建笔记失败：%v", err)
	}

	r, err := Search(ctx, d, SearchParams{Q: "搜索关键词正文", Limit: 10})
	if err != nil {
		t.Fatalf("搜索失败：%v", err)
	}
	if len(r.Data) != 1 {
		t.Fatalf("命中 %d 条，期望 1", len(r.Data))
	}
	ex := r.Data[0].Excerpt
	if !strings.Contains(ex, "<mark>用户原文</mark>") {
		t.Fatalf("用户正文里的 <mark> 被剥掉了：%q", ex)
	}
	runes := []rune(ex)
	for _, m := range r.Data[0].Matches {
		if m.Start < 0 || m.End > len(runes) || m.Start >= m.End {
			t.Fatalf("非法命中区间 [%d,%d)（excerpt 长度 %d）", m.Start, m.End, len(runes))
		}
		hit := string(runes[m.Start:m.End])
		if strings.ContainsAny(hit, "<>") {
			t.Fatalf("命中区间指向了用户标签而非查询词：%q", hit)
		}
	}
}
