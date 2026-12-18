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
	cases := []struct {
		name  string
		body  string
		query string
		keep  []string
	}{
		{
			name:  "成对标签",
			body:  `<mark>用户原文</mark> markcaseone`,
			query: "markcaseone",
			keep:  []string{"<mark>用户原文</mark>"},
		},
		{
			name:  "孤立闭标签",
			body:  `正文 </mark> markcasetwo`,
			query: "markcasetwo",
			keep:  []string{"</mark>"},
		},
		{
			name:  "未闭合开标签",
			body:  `未闭合 <mark> markcasethree`,
			query: "markcasethree",
			keep:  []string{"<mark>"},
		},
		{
			name:  "嵌套标签",
			body:  `<mark>外<mark>内</mark>外</mark> markcasefour`,
			query: "markcasefour",
			keep:  []string{"<mark>外<mark>内</mark>外</mark>"},
		},
		{
			name:  "正常命中",
			body:  `正常片段 markcasefive 结尾`,
			query: "markcasefive",
			keep:  nil,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := CreateNote(ctx, d, CreateNoteInput{Title: tc.name, Content: tc.body},
				"2026-12-15T10:00:00Z"); err != nil {
				t.Fatalf("建笔记失败：%v", err)
			}
			r, err := Search(ctx, d, SearchParams{Q: tc.query, Limit: 10})
			if err != nil {
				t.Fatalf("搜索失败：%v", err)
			}
			if len(r.Data) != 1 {
				t.Fatalf("命中 %d 条，期望 1", len(r.Data))
			}
			ex := r.Data[0].Excerpt
			for _, want := range tc.keep {
				if !strings.Contains(ex, want) {
					t.Fatalf("用户正文里的 %q 被剥掉了：%q", want, ex)
				}
			}
			runes := []rune(ex)
			if len(r.Data[0].Matches) == 0 {
				t.Fatalf("正常命中必须有高亮区间：%q", ex)
			}
			for _, m := range r.Data[0].Matches {
				if m.Start < 0 || m.End > len(runes) || m.Start >= m.End {
					t.Fatalf("非法命中区间 [%d,%d)（excerpt 长度 %d）", m.Start, m.End, len(runes))
				}
				hit := string(runes[m.Start:m.End])
				if strings.ContainsAny(hit, "<>") {
					t.Fatalf("命中区间指向了用户标签而非查询词：%q", hit)
				}
			}
		})
	}
}
