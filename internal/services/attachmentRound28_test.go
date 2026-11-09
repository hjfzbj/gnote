package services

// 第 28 轮：导出/导入往返实测暴露的四个缺陷，逐条钉死。
//
//  1. portable 导出把 /api/attachments/<uid>/content 改写后**留了 /content 尾巴**，
//     产出 `../attachments/<uid>.png/content`，包内不存在该路径，回导必然失败；
//  2. portable 导出完全不认 attachment://<uid>，这类链接原样带进离线包；
//  3. 导出只按 attachments.note_id 收集附件，跨笔记引用的图片/PDF 漏打包，
//     正文却仍被改写成指向包内文件的相对链接；
//  4. 二进制文件误命名为 .md 时，GB18030 兜底把它解成控制字符写进一篇乱码笔记。

import (
	"strings"
	"testing"
)

func TestRewriteAttachLinksPortableBothForms(t *testing.T) {
	extOf := map[string]string{"uidAAA": "png", "uidBBB": "pdf"}
	in := "![a](/api/attachments/uidAAA/content)\n" +
		"![b](attachment://uidAAA)\n" +
		"[x](/api/attachments/uidBBB/content)\n" +
		"[y](attachment://uidBBB)\n"
	want := "![a](../attachments/uidAAA.png)\n" +
		"![b](../attachments/uidAAA.png)\n" +
		"[x](../attachments/uidBBB.pdf)\n" +
		"[y](../attachments/uidBBB.pdf)\n"
	got := rewriteAttachLinks(in, extOf)
	if got != want {
		t.Fatalf("portable 链接改写不符\n got = %q\nwant = %q", got, want)
	}
	if strings.Contains(got, "/content") {
		t.Fatalf("输出仍残留 /content 后缀：%q", got)
	}
	if strings.Contains(got, "attachment://") {
		t.Fatalf("输出仍残留 attachment:// 形态：%q", got)
	}
}

func TestRewriteAttachLinksLeavesUnrelatedContentAlone(t *testing.T) {
	plain := "# 标题\n\n普通段落，没有附件。\n"
	if got := rewriteAttachLinks(plain, map[string]string{}); got != plain {
		t.Fatalf("无附件正文被改写：%q", got)
	}
	// 空 uid 不该被吞掉：只保留前缀并把后面的内容原样带回。
	empty := "见 /api/attachments/ 这里没有 uid"
	if got := rewriteAttachLinks(empty, map[string]string{}); got != empty {
		t.Fatalf("空 uid 形态被改写：%q", got)
	}
	// 未知 uid 仍按扩展名兜底，但不能留 /content。
	unknown := "[x](/api/attachments/zzUNKNOWN/content)"
	got2 := rewriteAttachLinks(unknown, map[string]string{})
	if got2 != "[x](../attachments/zzUNKNOWN.bin)" {
		t.Fatalf("未知 uid 应回退 bin 且不带 /content：%q", got2)
	}
	// 两种形态混排、且同一 uid 出现多次：每次都要正确消费 /content。
	mixed := "![a](/api/attachments/uidAAA/content) 与 ![b](attachment://uidAAA) 与 [c](/api/attachments/uidAAA/content)"
	got3 := rewriteAttachLinks(mixed, map[string]string{"uidAAA": "png"})
	if strings.Count(got3, "../attachments/uidAAA.png") != 3 || strings.Contains(got3, "/content") {
		t.Fatalf("多次出现时改写不完整：%q", got3)
	}
}

func TestLoadExportAttachmentsIncludesCrossNoteReferences(t *testing.T) {
	ctx, d := newCoverTestDB(t)
	const (
		cross = "attR28Cross0000001"
		own   = "attR28Own000000001"
	)
	// 图片由 source 上传，实际被 ref 的正文引用（跨笔记引用形态）。
	srcID := seedNote(t, d, "noteR28Source000001", "", "{}")
	refID := seedNote(t, d, "noteR28Ref0000001",
		"![x](/api/attachments/"+cross+"/content)", "{}")
	seedAttachment(t, d, srcID, cross)
	seedAttachment(t, d, refID, own)

	atts, err := loadExportAttachments(ctx, d, []int64{refID})
	if err != nil {
		t.Fatalf("收集导出附件失败：%v", err)
	}
	byUID := map[string]exportAttachRow{}
	for _, a := range atts {
		byUID[a.UID] = a
	}
	if _, ok := byUID[own]; !ok {
		t.Fatal("本篇自己上传的附件没被打包")
	}
	cr, ok := byUID[cross]
	if !ok {
		t.Fatal("跨笔记引用的附件漏打包：导出包里的相对链接会指向不存在的文件")
	}
	if cr.NoteUID != "" {
		t.Fatalf("归属笔记不在导出范围时 NoteUID 应为空，实际 %q", cr.NoteUID)
	}
}

func TestLoadExportAttachmentsCoverReference(t *testing.T) {
	ctx, d := newCoverTestDB(t)
	const coverAtt = "attR28Cover00000001"
	srcID := seedNote(t, d, "noteR28CoverSrc0001", "", "{}")
	refID := seedNote(t, d, "noteR28CoverRef0001", "正文无引用",
		`{"cover":"`+coverAtt+`"}`)
	seedAttachment(t, d, srcID, coverAtt)

	atts, err := loadExportAttachments(ctx, d, []int64{refID})
	if err != nil {
		t.Fatalf("收集导出附件失败：%v", err)
	}
	found := false
	for _, a := range atts {
		if a.UID == coverAtt {
			found = true
		}
	}
	if !found {
		t.Fatal("封面引用的附件漏打包（noteRefsAttachmentExpr 应同时覆盖 cover）")
	}
}

func TestNoImportableNotesErrorExplainsBinary(t *testing.T) {
	plain := noImportableNotesError(&importSource{})
	if !strings.Contains(plain.Message, ".md") {
		t.Fatalf("空目录文案应提示没有 .md：%q", plain.Message)
	}
	withSkipped := noImportableNotesError(&importSource{unreadable: []string{"fake.md"}})
	if !strings.Contains(withSkipped.Message, "无法识别为文本") {
		t.Fatalf("二进制被跳过时应说清原因，而不是笼统说没有 .md：%q", withSkipped.Message)
	}
}

func TestDecodeTextOKRejectsBinary(t *testing.T) {
	// PNG 魔数 + 一堆非法 UTF-8 / NUL 字节：既不是 UTF-8，也没有 UTF-16 BOM，
	// GB18030 会"成功"解出一片控制字符与替换符 —— 这正是原来乱码笔记的来源。
	raw := []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A,
		0xFF, 0xFE, 0x00, 0x81, 0x7F, 0x00, 0x10}
	s, ok := decodeTextOK(raw)
	if ok {
		t.Fatalf("二进制被误判为文本：%q", s)
	}
	// 正常编码一律不受影响。
	cases := []struct {
		name string
		raw  []byte
		want string
	}{
		{"utf8", []byte("中文 UTF-8 正文"), "中文 UTF-8 正文"},
		{"gbk", []byte{0xD6, 0xD0, 0xCE, 0xC4}, "中文"},
		{"utf16le", []byte{0xFF, 0xFE, 'H', 0x00, 'i', 0x00}, "Hi"},
	}
	for _, c := range cases {
		got, sane := decodeTextOK(c.raw)
		if !sane || got != c.want {
			t.Errorf("%s: decodeTextOK = (%q,%v), want (%q,true)", c.name, got, sane, c.want)
		}
	}
	if s := decodeText([]byte("仍是 UTF-8")); s != "仍是 UTF-8" {
		t.Errorf("decodeText 兼容形态失效：%q", s)
	}
}
