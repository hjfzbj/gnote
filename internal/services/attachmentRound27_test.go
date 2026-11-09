package services

// 第二十七轮：附件"添加 / 删除"行为对标的最后一处口径分歧。
//
// `GET /api/attachments?noteUid=` 过滤的是 `attachments.note_id`，即**上传时
// 绑定过哪篇笔记**。属性面板的「本篇附件（N）」和预览区 PDF 内联所需的
// uid→MIME 映射都拿它当"本篇的附件"，于是跨笔记引用（把 `![](...)` 复制到
// 另一篇）时：
//   * 引用方那一篇显示"本篇还没有附件" —— 正文里明明有图；
//   * 该 PDF 拿不到 MIME，被降级成普通链接、不内联预览。
//
// 修法不是改 `noteUid` 的语义（老验收脚本与"打开来源笔记"都依赖它），而是
// 新增 `referencedBy`：走 `noteRefsAttachmentExpr`（正文 + 封面），与删除守卫、
// 待清理队列同源。本文件钉住两条语义**互不串味**。

import (
	"context"
	"database/sql"
	"testing"
)

// listBy 取某个查询口径下列出的附件 uid 集合。
func listBy(t *testing.T, ctx context.Context, d *sql.DB, p ListAttachmentsParams) map[string]bool {
	t.Helper()
	p.Limit = 200
	items, _, err := ListAttachments(ctx, d, p)
	if err != nil {
		t.Fatalf("列附件失败：%v", err)
	}
	out := make(map[string]bool, len(items))
	for _, a := range items {
		out[a.UID] = true
	}
	return out
}

// TestReferencedByIsNotUploadSource 钉住两种口径的差别：
// 附件在 A 上传、被 B 的正文引用 ⇒ referencedBy=B 命中、noteUid=B 不命中。
func TestReferencedByIsNotUploadSource(t *testing.T) {
	ctx, d := newCoverTestDB(t)
	const (
		owner = "noteR27Owner000000001"
		user  = "noteR27User0000000001"
		att   = "attR27CrossNote000001"
	)
	withImg := "![pic.png](/api/attachments/" + att + "/content)"
	ownerID := seedNote(t, d, owner, "第一篇上传并引用了图："+withImg, "{}")
	seedAttachment(t, d, ownerID, att)
	// B 篇正文直接引用（复制 markdown 就成立的路径）。
	seedNote(t, d, user, "第二篇贴了同一张："+withImg, "{}")

	byRef := listBy(t, ctx, d, ListAttachmentsParams{ReferencedBy: user})
	if !byRef[att] {
		t.Fatal("引用方那一篇的「本篇附件」里没有这张图（界面会说\"本篇还没有附件\"）")
	}
	bySource := listBy(t, ctx, d, ListAttachmentsParams{NoteUID: user})
	if bySource[att] {
		t.Fatal("noteUid 应只过滤上传来源，不该把别的笔记上传的图算进来")
	}
	// 来源口径必须保持原样：A 篇仍然能按 noteUid 找到它。
	if !listBy(t, ctx, d, ListAttachmentsParams{NoteUID: owner})[att] {
		t.Fatal("noteUid 的来源语义被改坏了：A 篇按上传来源反而找不到")
	}
	// 引用口径下 A 篇也在用（正文还没删）。
	if !listBy(t, ctx, d, ListAttachmentsParams{ReferencedBy: owner})[att] {
		t.Fatal("A 篇正文仍在引用，referencedBy=A 应命中")
	}
}

// TestReferencedByExcludesReleasedImage 反证：删掉引用后不能再列出（否则又是
// "界面说在用"）。同时钉住 noteUid 也已被清空 —— 两条口径都不该回退。
func TestReferencedByExcludesReleasedImage(t *testing.T) {
	ctx, d := newCoverTestDB(t)
	const (
		noteUID = "noteR27Release0000001"
		att     = "attR27Release00000001"
	)
	withImg := "![pic.png](/api/attachments/" + att + "/content)"
	noteID := seedNote(t, d, noteUID, withImg, "{}")
	seedAttachment(t, d, noteID, att)

	putContent(t, ctx, d, noteUID, "标题", "", "2026-11-06T22:00:00Z")

	if listBy(t, ctx, d, ListAttachmentsParams{ReferencedBy: noteUID})[att] {
		t.Fatal("已解除引用，referencedBy 仍列出这张图")
	}
	if listBy(t, ctx, d, ListAttachmentsParams{NoteUID: noteUID})[att] {
		t.Fatal("已解除引用，note_id 应为 NULL，noteUid 过滤不该再返回它")
	}
}

// TestReferencedByHonoursCover 封面也是引用：只在 metadata.cover 里出现的图，
// 属性面板必须列在「本篇附件」里（与删除守卫同源的直接推论）。
func TestReferencedByHonoursCover(t *testing.T) {
	ctx, d := newCoverTestDB(t)
	const (
		noteUID = "noteR27Cover000000001"
		att     = "attR27Cover0000000001"
	)
	meta := `{"cover":"` + att + `"}`
	noteID := seedNote(t, d, noteUID, "正文里没有这张图。", meta)
	seedAttachment(t, d, noteID, att)

	if !listBy(t, ctx, d, ListAttachmentsParams{ReferencedBy: noteUID})[att] {
		t.Fatal("只作封面的附件没有列进本篇附件（谓词漏了 metadata.cover）")
	}
}

// TestReferencedByExcludesOtherNotes 反证：别的笔记的附件不会串到本篇。
func TestReferencedByExcludesOtherNotes(t *testing.T) {
	ctx, d := newCoverTestDB(t)
	const (
		noteUID = "noteR27Isolate0000001"
		other   = "noteR27Other0000000001"
		att     = "attR27Isolate00000001"
	)
	withImg := "![pic.png](/api/attachments/" + att + "/content)"
	seedNote(t, d, noteUID, "本篇没有图。", "{}")
	otherID := seedNote(t, d, other, withImg, "{}")
	seedAttachment(t, d, otherID, att)

	if listBy(t, ctx, d, ListAttachmentsParams{ReferencedBy: noteUID})[att] {
		t.Fatal("别的笔记引用的附件串进了本篇")
	}
}
