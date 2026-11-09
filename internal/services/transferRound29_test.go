package services

// 第 29 轮 · 导入导出专项：把实测暴露的四个真缺陷钉成纯函数单测。
//
// 覆盖：portable 导出不得改写代码区示例、metadata 标签颜色不得丢、
// assetPolicy=local 绝不联网、noteUid 为空的归档附件不得被整条跳过。

import (
	"strings"
	"testing"
)

func TestRewriteAttachLinksSkipsCodeSpans(t *testing.T) {
	const uidA, uidB = "AAAAAAAAAAAAAAAAAAAAAA", "BBBBBBBBBBBBBBBBBBBBBB"
	content := "![真图片](/api/attachments/" + uidA + "/content)\n\n" +
		"```txt\n这是代码示例，不是链接：/api/attachments/" + uidA + "/content\n```\n\n" +
		"行内示例 `/api/attachments/" + uidA + "/content` 也不该改。\n\n" +
		"![内部形态](attachment://" + uidB + ")\n"
	got := rewriteAttachLinks(content, map[string]string{uidA: "png", uidB: "pdf"})
	for _, want := range []string{
		"![真图片](../attachments/" + uidA + ".png)",
		"这是代码示例，不是链接：/api/attachments/" + uidA + "/content",
		"行内示例 `/api/attachments/" + uidA + "/content` 也不该改。",
		"![内部形态](../attachments/" + uidB + ".pdf)",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("期望保留/改写为 %q，实际：\n%s", want, got)
		}
	}
	if !strings.Contains(got, "```txt\n这是代码示例") {
		t.Fatalf("代码块围栏本身被破坏：\n%s", got)
	}
	if strings.Contains(got, ".png/content") {
		t.Fatalf("真链接仍残留 /content 尾巴：\n%s", got)
	}
}

func TestRewriteAttachLinksStillRewritesPlainBody(t *testing.T) {
	const uid = "CCCCCCCCCCCCCCCCCCCCCC"
	in := "# T\n\n![x](/api/attachments/" + uid + "/content \"标题\")\n\n" +
		"[y](attachment://" + uid + ")\n"
	got := rewriteAttachLinks(in, map[string]string{uid: "png"})
	if !strings.Contains(got, "../attachments/"+uid+".png \"标题\"") ||
		strings.Contains(got, "/api/attachments/") || strings.Contains(got, "attachment://") {
		t.Fatalf("无代码区时两种链接形态必须全部改写：\n%s", got)
	}
}

func TestRewriteAttachLinksSkipsBareText(t *testing.T) {
	const uid = "DDDDDDDDDDDDDDDDDDDDDD"
	// 裸文本里的两种形态都不是链接：改了就回不来（回导没有任何语法能还原），
	// 而真正的 ![]() / <img src> 必须照常改写。与导入侧共用扫描器的意义在此。
	in := "示例见 /api/attachments/" + uid + "/content，也可以写 attachment://" + uid + "。\n\n" +
		"![真图片](/api/attachments/" + uid + "/content)\n\n" +
		"<img src=\"/api/attachments/" + uid + "/content\" alt=\"html\">\n"
	got := rewriteAttachLinks(in, map[string]string{uid: "png"})
	for _, want := range []string{
		"示例见 /api/attachments/" + uid + "/content，也可以写 attachment://" + uid + "。",
		"![真图片](../attachments/" + uid + ".png)",
		"<img src=\"../attachments/" + uid + ".png\" alt=\"html\">",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("期望 %q，实际：\n%s", want, got)
		}
	}
	if strings.Count(got, "../attachments/") != 2 {
		t.Fatalf("裸文本被误改写，替换次数应为 2：\n%s", got)
	}
}

func TestScanRefDefURLsOnlyLinkDefinitions(t *testing.T) {
	const body = "[pic]: /api/attachments/UIDAAAA/content \"标题\"\n" +
		"[doc]: <../attachments/UIDBBBB.pdf>\n" +
		"```txt\n[bad]: /api/attachments/UIDCCCC/content\n```\n" +
		"裸文本 [nope]: /api/attachments/UIDDDDD/content 不算定义\n"
	urls := scanRefDefURLs(body)
	if len(urls) != 2 {
		t.Fatalf("应只找到 2 条定义（代码区与裸文本排除），实际 %d：%#v", len(urls), urls)
	}
	if urls[0].url != "/api/attachments/UIDAAAA/content" ||
		body[urls[0].start:urls[0].end] != urls[0].url {
		t.Fatalf("普通定义偏移/URL 不对：%#v", urls[0])
	}
	if urls[1].url != "../attachments/UIDBBBB.pdf" ||
		body[urls[1].start:urls[1].end] != urls[1].url {
		t.Fatalf("尖括号定义的偏移应落在 <> 内部：%#v", urls[1])
	}
}

func TestRewriteAttachLinksRewritesRefDefs(t *testing.T) {
	const uid = "EEEEEEEEEEEEEEEEEEEEEE"
	in := "![图][pic]\n\n[pic]: /api/attachments/" + uid + "/content \"标题\"\n\n" +
		"```txt\n[bad]: /api/attachments/" + uid + "/content\n```\n"
	got := rewriteAttachLinks(in, map[string]string{uid: "png"})
	if !strings.Contains(got, "[pic]: ../attachments/"+uid+".png \"标题\"") {
		t.Fatalf("参考式定义未改写，portable 包会裂图：\n%s", got)
	}
	if strings.Contains(got, "[bad]: ../attachments/") {
		t.Fatalf("代码块里的定义被改写：\n%s", got)
	}
}

func TestCollectResourcesIncludesRefDefs(t *testing.T) {
	n := &pendingNote{
		path: "notes/a.md",
		body: "![图][pic]\n\n[pic]: ../attachments/R29REF.png\n\n" +
			"[web]: https://example.com/page.png\n",
	}
	res := collectResources([]*pendingNote{n}, nil, "plain")
	if len(res) != 1 || res[0].url != "../attachments/R29REF.png" {
		t.Fatalf("只应收集包内资源定义，实际 %#v", res)
	}
	if n.body[res[0].urlStart:res[0].urlEnd] != res[0].url {
		t.Fatalf("URL 偏移错位会导致回写改坏正文：%d-%d", res[0].urlStart, res[0].urlEnd)
	}
}

func TestRewriteBodyAttachmentLinksOnlyLinkSegments(t *testing.T) {
	const oldUID, newUID = "FFFFFFFFFFFFFFFFFFFFFF", "GGGGGGGGGGGGGGGGGGGGGG"
	idMap := map[string]string{oldUID: newUID}
	in := "![真图片](/api/attachments/" + oldUID + "/content)\n" +
		"[内部形态](attachment://" + oldUID + ")\n" +
		"<img src=\"/api/attachments/" + oldUID + "/content\">\n" +
		"[pic]: /api/attachments/" + oldUID + "/content\n\n" +
		"```txt\n代码示例：/api/attachments/" + oldUID + "/content\n```\n\n" +
		"裸文本 attachment://" + oldUID + " 不该被改号。\n"
	got := rewriteBodyAttachmentLinks(in, idMap)
	if strings.Count(got, "/api/attachments/"+newUID+"/content") != 3 ||
		strings.Count(got, "attachment://"+newUID) != 1 {
		t.Fatalf("4 处真实链接 URL 段必须全部改号：\n%s", got)
	}
	if !strings.Contains(got, "代码示例：/api/attachments/"+oldUID+"/content") ||
		!strings.Contains(got, "裸文本 attachment://"+oldUID+" 不该被改号。") {
		t.Fatalf("代码区 / 裸文本被改号，正文不再等价：\n%s", got)
	}
}

func TestRewriteAttachmentLinksPrefersLongerUID(t *testing.T) {
	// 短 uid 是长 uid 的前缀时，先替短的会把长的改坏。
	idMap := map[string]string{"abc": "NEW1", "abcdef": "NEW2"}
	got := rewriteAttachmentLinks("attachment://abcdef 与 attachment://abc", idMap)
	if got != "attachment://NEW2 与 attachment://NEW1" {
		t.Fatalf("uid 前缀冲突处理不当：%q", got)
	}
}

func TestBuildExportMetaKeepsTagColor(t *testing.T) {
	notes := []exportNoteRow{{ID: 1, UID: "u1", Title: "t", Metadata: `{}`}}
	tagsOf := map[int64][]ExportTagMeta{
		1: {{Name: "教程", Color: "#3b82f6"}, {Name: "参考", Color: ""}},
	}
	m, err := buildExportMeta(notes, tagsOf, nil, nil, map[int64]string{})
	if err != nil {
		t.Fatalf("buildExportMeta: %v", err)
	}
	if len(m.Tags) != 2 {
		t.Fatalf("tags 数量 = %d，期望 2", len(m.Tags))
	}
	colors := map[string]string{}
	for _, x := range m.Tags {
		colors[x.Name] = x.Color
	}
	if colors["教程"] != "#3b82f6" {
		t.Fatalf("标签颜色丢失：%#v", m.Tags)
	}
	if len(m.Notes[0].Tags) != 2 || m.Notes[0].Tags[0] != "教程" {
		t.Fatalf("notes[].tags 被改坏：%#v", m.Notes[0].Tags)
	}
}

func TestCollectRemoteURLsRespectsPolicy(t *testing.T) {
	const httpURL = "https://example.com/a.png"
	const dataURL = "data:image/png;base64,AAAA"
	res := []resource{
		{kind: resHTTP, url: httpURL},
		{kind: resData, url: dataURL},
		{kind: resRelative, url: "img/a.png"},
	}
	for _, policy := range []string{"local", "keep"} {
		got := collectRemoteURLs(res, policy)
		if len(got) != 1 || got[0] != dataURL {
			t.Fatalf("policy=%s 不得联网，实际 remote=%v", policy, got)
		}
	}
	got := collectRemoteURLs(res, "import")
	if len(got) != 2 || got[0] != httpURL || got[1] != dataURL {
		t.Fatalf("policy=import 应下载外链与 data URI，实际 remote=%v", got)
	}
}

func TestAttachmentOwnerUIDAllowsEmptyNoteUID(t *testing.T) {
	// 导出侧为「跨笔记引用、归属在包外」的附件留空 noteUid；迁到新库时
	// 这些文件必须落库，绝不能因为 resolveMapped("")==false 被整条跳过。
	got, ok := attachmentOwnerUID("", nil, "NEWNOTE")
	if !ok || got != "NEWNOTE" {
		t.Fatalf("空 noteUid 应回落到本次导入的笔记，实际 (%q,%v)", got, ok)
	}
	got, ok = attachmentOwnerUID("OLDUID", map[string]string{"OLDUID": "NEWUID"}, "NEWNOTE")
	if !ok || got != "NEWUID" {
		t.Fatalf("uid 冲突应走映射表，实际 (%q,%v)", got, ok)
	}
	got, ok = attachmentOwnerUID("PLAINUID", map[string]string{}, "NEWNOTE")
	if !ok || got != "PLAINUID" {
		t.Fatalf("无冲突应沿用原 uid，实际 (%q,%v)", got, ok)
	}
	if _, ok := attachmentOwnerUID("", nil, ""); ok {
		t.Fatal("没有任何可归属笔记时不应静默落盘")
	}
}
