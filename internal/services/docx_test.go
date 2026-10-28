package services

// Word 导出的结构判据。
//
// 这一层能自动化的只有**结构**：XML 是否良构、包内目录是否齐全、标题有没有真的
// 映射到内置 Heading 样式、目录域是不是四段式。是否"打开后好看"必须人眼看 Word，
// 但结构错一处 Word 就直接报"文件已损坏"—— 那些恰恰都能在这里钉住。

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"io"
	"strings"
	"testing"
)

const docxSample = `# 项目周报

本周完成了**导出**功能，涉及 ` + "`PDF`" + ` 与 Word 两条链路。

## 进展

- 排版：[打印样式](https://example.com/print)
- 结构：Heading 映射
  - 二级缩进
- [ ] 未完成的待办
- [x] 已完成的待办

## 代码

` + "```go" + `
func main() {
	fmt.Println("hi")
}
` + "```" + `

> [!NOTE]
> 引用块会转成带左边线的段落。

| 项 | 状态 |
| --- | --- |
| PDF | 完成 |
| Word | 完成 |

---

结尾段落。
`

func buildSampleDOCX(t *testing.T) map[string][]byte {
	t.Helper()
	data, err := BuildNoteDOCX(DocxNote{
		Title:     "项目周报",
		Content:   docxSample,
		UpdatedAt: "2026-10-27T11:22:33Z",
		Folder:    "工作/周报",
		Tags:      []string{"导出", "M3"},
	}, DocxOptions{IncludeTOC: true})
	if err != nil {
		t.Fatalf("BuildNoteDOCX: %v", err)
	}
	if len(data) < 1024 {
		t.Fatalf("docx 太小：%d 字节", len(data))
	}

	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatalf("产物不是合法 ZIP：%v", err)
	}
	files := map[string][]byte{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatalf("打开 %s: %v", f.Name, err)
		}
		b, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			t.Fatalf("读取 %s: %v", f.Name, err)
		}
		files[f.Name] = b
	}
	return files
}

func TestDOCXPartsAreWellFormed(t *testing.T) {
	files := buildSampleDOCX(t)
	required := []string{
		"[Content_Types].xml",
		"_rels/.rels",
		"word/document.xml",
		"word/styles.xml",
		"word/settings.xml",
		"word/numbering.xml",
		"word/_rels/document.xml.rels",
		"docProps/core.xml",
	}
	for _, name := range required {
		if _, ok := files[name]; !ok {
			t.Fatalf("缺部件 %s", name)
		}
	}
	// 每个 XML 都必须良构：一处未转义的 & 就足以让 Word 拒绝打开整个文件。
	for name, body := range files {
		if !strings.HasSuffix(name, ".xml") && !strings.HasSuffix(name, ".rels") {
			continue
		}
		dec := xml.NewDecoder(bytes.NewReader(body))
		for {
			_, err := dec.Token()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatalf("%s 不是良构 XML：%v", name, err)
			}
		}
	}
}

func TestDOCXHeadingStylesCarryOutline(t *testing.T) {
	files := buildSampleDOCX(t)
	doc := string(files["word/document.xml"])

	// 「同时导出大纲」的实现基础：标题必须是 Heading 1/2 样式，不是加粗大字。
	if !strings.Contains(doc, `<w:pStyle w:val="Heading1"/>`) {
		t.Fatal("没有 Heading1 段落")
	}
	if !strings.Contains(doc, `<w:pStyle w:val="Heading2"/>`) {
		t.Fatal("没有 Heading2 段落")
	}
	// 样式表里 Heading 必须带 outlineLvl —— 导航窗格/大纲视图认的是它。
	styles := string(files["word/styles.xml"])
	if !strings.Contains(styles, `w:name w:val="heading 1"`) {
		t.Fatal("Heading1 的内置名丢了（必须是 “heading 1”）")
	}
	if strings.Count(styles, "<w:outlineLvl") < 6 {
		t.Fatalf("outlineLvl 少于 6 处：%d", strings.Count(styles, "<w:outlineLvl"))
	}
}

func TestDOCXTOCFieldIsFourPart(t *testing.T) {
	files := buildSampleDOCX(t)
	doc := string(files["word/document.xml"])
	// 域的四段式：begin → instrText → separate → end。少 separate 会显示空白。
	for _, want := range []string{
		`w:fldCharType="begin"`,
		`w:instrText`,
		`TOC \o "1-3" \h \z \u`,
		`w:fldCharType="separate"`,
		`w:fldCharType="end"`,
	} {
		if !strings.Contains(doc, want) {
			t.Fatalf("目录域缺片段：%s", want)
		}
	}
	// 打开时自动更新域，否则用户看到的是一句占位文案。
	if !strings.Contains(string(files["word/settings.xml"]), "<w:updateFields") {
		t.Fatal("settings.xml 缺 updateFields")
	}
}

func TestDOCXBlocksMapped(t *testing.T) {
	files := buildSampleDOCX(t)
	doc := string(files["word/document.xml"])

	cases := []struct{ name, marker string }{
		{"代码块", `<w:pStyle w:val="CodeBlock"/>`},
		{"表格", "<w:tbl>"},
		{"列表编号", `<w:numId w:val="1"/>`},
		{"超链接", "<w:hyperlink r:id="},
		{"引用", `<w:pStyle w:val="Quote"/>`},
		{"任务复选框", "☑"},
		{"分割线", `<w:bottom w:val="single"`},
	}
	for _, c := range cases {
		if !strings.Contains(doc, c.marker) {
			t.Fatalf("%s 没有映射到文档：缺 %s", c.name, c.marker)
		}
	}
	// 有序列表在示例里没有，但编号定义必须**始终**在包里 —— 否则一旦正文出现
	// 有序列表，Word 会引用一个不存在的 numId 并报文档损坏。
	num := string(files["word/numbering.xml"])
	if !strings.Contains(num, `<w:num w:numId="2">`) {
		t.Fatal("numbering.xml 缺有序列表定义 numId=2")
	}
	if strings.Count(num, "<w:lvl ") != 18 {
		t.Fatalf("编号层级数 = %d，期望 18（两套 × 九级）", strings.Count(num, "<w:lvl "))
	}
	// 转义必须真的发生（示例里有 `fmt.Println("hi")` 这类内容，含引号与括号）
	if strings.Contains(doc, `fmt.Println("hi")`) {
		t.Fatal("代码内容没有做 XML 转义")
	}
	// 反例：Markdown 的标记不该漏进正文
	if strings.Contains(doc, "```") {
		t.Fatal("围栏标记漏进了文档")
	}
}

func TestParseMarkdownBlocks(t *testing.T) {
	blocks := parseMarkdownBlocks(docxSample)
	kinds := map[mdBlockKind]int{}
	for _, b := range blocks {
		kinds[b.Kind]++
	}
	if kinds[mdHeading] != 3 {
		t.Fatalf("标题数 = %d，期望 3", kinds[mdHeading])
	}
	if kinds[mdTable] != 1 {
		t.Fatalf("表格数 = %d，期望 1", kinds[mdTable])
	}
	if kinds[mdCode] != 1 {
		t.Fatalf("代码块数 = %d，期望 1", kinds[mdCode])
	}
	if kinds[mdList] < 4 {
		t.Fatalf("列表项 = %d，期望 ≥4", kinds[mdList])
	}
	// 段落里不该出现 `#` 标题行或 ``` 围栏
	for _, b := range blocks {
		if b.Kind != mdPara {
			continue
		}
		line := strings.Join(b.Lines, " ")
		if strings.HasPrefix(line, "#") || strings.Contains(line, "```") {
			t.Fatalf("块切分把标记漏进了段落：%q", line)
		}
	}
}

func TestParseInlineEmphasis(t *testing.T) {
	runs := parseInline("a **b** c `d` [e](https://x.y) ![f](p.png) ~~g~~ ==h==")
	var bold, code, link, img, strike, mark int
	for _, r := range runs {
		switch {
		case r.Kind == inCode:
			code++
		case r.Kind == inLink:
			link++
		case r.Kind == inImage:
			img++
		case r.Strike:
			strike++
		case r.Mark:
			mark++
		case r.Bold:
			bold++
		}
	}
	if bold != 1 || code != 1 || link != 1 || img != 1 || strike != 1 || mark != 1 {
		t.Fatalf("行内解析错误：bold=%d code=%d link=%d img=%d strike=%d mark=%d",
			bold, code, link, img, strike, mark)
	}
}

func TestSafeExportFileName(t *testing.T) {
	cases := map[string]string{
		"正常标题":     "正常标题",
		"a/b:c*d?": "a_b_c_d_",
		"  尾部点.  ": "尾部点",
		"":         "note",
		"   ":      "note",
	}
	for in, want := range cases {
		if got := SafeExportFileName(in); got != want {
			t.Fatalf("SafeExportFileName(%q) = %q，期望 %q", in, got, want)
		}
	}
}

func TestAttachmentUIDFromURL(t *testing.T) {
	cases := map[string]string{
		"/api/attachments/AbC_123/content": "AbC_123",
		"/api/attachments/AbC_123":         "AbC_123",
		"attachment://xyz-9":               "xyz-9",
		"https://example.com/a.png":        "",
		"":                                 "",
	}
	for in, want := range cases {
		if got := AttachmentUIDFromURL(in); got != want {
			t.Fatalf("AttachmentUIDFromURL(%q) = %q，期望 %q", in, got, want)
		}
	}
}
