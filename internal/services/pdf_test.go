package services

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/go-pdf/fpdf"
)

// newPDFTestDoc 造一个只用于度量的 pdfDoc（注册了系统字体）。
//
// 字体是宿主相关的，找不到就跳过 —— 单测不应该因为"这台机器没装中文字体"而红。
func newPDFTestDoc(t *testing.T) *pdfDoc {
	t.Helper()
	set, err := LoadPDFFonts(t.TempDir())
	if err != nil {
		t.Skipf("宿主没有中文字体，跳过排版单测：%v", err)
	}
	pdf := fpdf.New("P", "mm", "A4", "")
	pdf.SetMargins(pdfMarginL, pdfMarginT, pdfMarginR)
	pdf.SetAutoPageBreak(true, pdfMarginB)
	pdf.AddUTF8FontFromBytes("cjk", "", set.Regular)
	pdf.AddUTF8FontFromBytes("cjk", "B", set.Regular)
	pdf.AddPage()
	return &pdfDoc{
		pdf:       pdf,
		textColor: [3]int{38, 36, 32},
		muted:     [3]int{110, 104, 92},
		rule:      [3]int{214, 208, 194},
		codeBg:    [3]int{244, 241, 234},
		tableHead: [3]int{240, 237, 229},
	}
}

// TestWrapGlyphsKeepsWithinWidth 是断行的核心判据：**每一行都不能超过版心宽**。
//
// 这是"中文能不能导出 PDF"的分水岭 —— 库的 MultiCell 按空格断词，中文整段没有
// 空格会被当成一个超长单词直接冲出页面右边。本轮自己实现断行就是为了这条。
func TestWrapGlyphsKeepsWithinWidth(t *testing.T) {
	d := newPDFTestDoc(t)
	text := strings.Repeat("这是一段用于验证中文断行的较长文字，包含标点与 English words。", 6)
	glyphs := make([]pdfGlyph, 0, len(text))
	for _, r := range text {
		glyphs = append(glyphs, pdfGlyph{ch: r, st: pdfStyle{}})
	}
	maxW := pdfPageW - pdfMarginL - pdfMarginR
	lines := d.wrapGlyphs(glyphs, pdfBodySize, maxW)
	if len(lines) < 2 {
		t.Fatalf("长段落没有断行：lines=%d", len(lines))
	}
	for i, line := range lines {
		w := 0.0
		for _, g := range line {
			w += d.glyphWidth(g, pdfBodySize)
		}
		// 留 0.5mm 容差：断行时最后一个字符是"刚好放得下"的量级判断。
		if w > maxW+0.5 {
			t.Fatalf("第 %d 行超宽：%.2fmm > %.2fmm", i, w, maxW)
		}
	}
}

// TestWrapGlyphsAvoidsLeadingPunctuation 验证"避头尾"：句读不能落在行首。
func TestWrapGlyphsAvoidsLeadingPunctuation(t *testing.T) {
	d := newPDFTestDoc(t)
	// 构造一段"句号恰好落在断点处"的文本：不断重复同一种长度，总有一次命中。
	text := strings.Repeat("一二三四五六七八九十。", 12)
	glyphs := make([]pdfGlyph, 0, len(text))
	for _, r := range text {
		glyphs = append(glyphs, pdfGlyph{ch: r, st: pdfStyle{}})
	}
	maxW := 40.0
	lines := d.wrapGlyphs(glyphs, pdfBodySize, maxW)
	for i, line := range lines {
		if len(line) == 0 {
			t.Fatalf("第 %d 行为空行", i)
		}
		first := line[0].ch
		if strings.ContainsRune(noBreakHead, first) {
			t.Fatalf("第 %d 行以禁则标点 %q 开头", i, first)
		}
	}
}

// TestBuildNotePDFProducesRealPDF 端到端：各种块都进得去，产物是真 PDF。
func TestBuildNotePDFProducesRealPDF(t *testing.T) {
	if _, err := LoadPDFFonts(t.TempDir()); err != nil {
		t.Skipf("宿主没有中文字体，跳过 PDF 端到端单测：%v", err)
	}
	content := strings.Join([]string{
		"# 一级标题",
		"",
		"这是一段正文，里面带着 **粗体**、`行内代码` 与一个[链接](https://example.com)。",
		"",
		"## 二级标题",
		"",
		"- 无序项一",
		"- 无序项二",
		"",
		"1. 有序项一",
		"2. 有序项二",
		"",
		"> 引用块的一句话。",
		"",
		"```go",
		"func main() { fmt.Println(\"你好\") }",
		"```",
		"",
		"| 列 A | 列 B |",
		"| --- | --- |",
		"| 值 1 | 值 2 |",
		"",
		"---",
		"",
		"![图片](attachment://missing.png)",
	}, "\n")
	data, err := BuildNotePDF(DocxNote{
		Title:     "PDF 导出单测",
		Content:   content,
		CreatedAt: "2026-10-30T10:00:00Z",
		UpdatedAt: "2026-10-30T11:00:00Z",
		Folder:    "测试 / 子目录",
		Tags:      []string{"标签一", "标签二"},
	}, PdfOptions{DataDir: t.TempDir()})
	if err != nil {
		t.Fatalf("生成失败：%v", err)
	}
	if !bytes.HasPrefix(data, []byte("%PDF-")) {
		t.Fatalf("产物不是 PDF：%q", data[:min(16, len(data))])
	}
	if !bytes.Contains(data, []byte("/Type /Page")) {
		t.Fatal("产物里没有页面对象")
	}
	// 一张缺失的图片必须降级成文字提示，而不是让整篇导不出来。
	if len(data) < 1000 {
		t.Fatalf("产物过小（%d 字节），很可能什么都没画", len(data))
	}
}

// TestPDFPageBreakResumesAtTopMargin 钉住一处**系统性**排版缺陷（第六十五轮）。
//
// go-pdf/fpdf 的 `AddPage()` 是"先复位游标到上边距，再调 header"，于是 header
// 结束时留下的 Y 就成了新一页的起始 Y。原来的 header 最后一步是画发丝线（不改
// Y），Y 停在 `SetXY(…, 12)` 的 12mm 上 —— 结果是**每次换页后的第一块内容都画在
// 12mm 处，压在页眉上**（实测 tmp/sample65.pdf 第 2 页：首行表格与页眉重叠）。
//
// 判据只看一条几何事实：换页后游标必须落在上边距，不能落在页眉带里。
func TestPDFPageBreakResumesAtTopMargin(t *testing.T) {
	d := newPDFTestDoc(t)
	d.title = "页眉标题"
	d.pdf.SetHeaderFunc(d.header)
	d.pdf.SetFooterFunc(d.footer)
	d.pdf.AddPage() // 第 2 页：header 会真的画一遍

	d.pdf.SetY(297 - pdfMarginB - 2)
	d.ensureRoom(30) // 放不下 ⇒ 换到第 3 页

	if got := d.pdf.PageNo(); got != 3 {
		t.Fatalf("期望换到第 3 页，实际第 %d 页", got)
	}
	if got := d.pdf.GetY(); got < pdfMarginT-0.01 {
		t.Fatalf("换页后游标停在 %.2fmm，低于上边距 %.2fmm（会压住页眉）", got, pdfMarginT)
	}
}

// TestPDFTableKeepsHeaderWithFirstRow 钉住"表头不许单独留在页底"。
//
// 场景：页底只够放表头、不够放"表头 + 首行"。此时正确行为是**整张表推到下一页**
// （表头与首行同页），错误行为是表头单独留在页底、数据全在下一页 —— 读者看到的
// 是一张"从中间开始"的表。
//
// 判据用几何：表头与首行同页时，表格画完的游标 = 上边距 + 表头高 + 首行高 + 表后
// 间距；表头留在上一页时游标会少掉一个表头高。差值 ≈ 一行正文，量得出来。
func TestPDFTableKeepsHeaderWithFirstRow(t *testing.T) {
	d := newPDFTestDoc(t)
	size := pdfBodySize - 0.5
	lineH := lineHeight(size)
	rowH := lineH + 1.4

	// 页底只剩 8mm：表头(≈rowH)放得下，表头+首行放不下。
	d.pdf.SetY(297 - pdfMarginB - 8)
	pageBefore := d.pdf.PageNo()
	d.table([][]string{{"甲", "乙"}, {"1", "2"}})

	if d.pdf.PageNo() == pageBefore {
		t.Fatalf("预期换页，实际仍停在第 %d 页", pageBefore)
	}
	want := pdfMarginT + 2*rowH + 2.2
	if got := d.pdf.GetY(); got < want-0.6 || got > want+0.6 {
		t.Fatalf("表格落位不对：游标 %.2fmm，期望 %.2fmm（表头 %.2f + 首行 %.2f + 表后间距）",
			got, want, rowH, rowH)
	}
}

// TestSFNTFromCollectionExtractsRealFont 验证 TTC 拆包：拆出来的字节必须能被
// PDF 库当成合法字体加载（这是 Linux / macOS 上中文导出的唯一路径）。
func TestSFNTFromCollectionExtractsRealFont(t *testing.T) {
	var ttc []byte
	for _, p := range pdfFontCandidatesWindows {
		if !strings.HasSuffix(strings.ToLower(p), ".ttc") {
			continue
		}
		raw, err := os.ReadFile(p)
		if err == nil && len(raw) > 0 {
			ttc = raw
			break
		}
	}
	if len(ttc) == 0 {
		t.Skip("宿主没有 TTC 字体，跳过拆包单测")
	}
	single, err := sfntFromCollection(ttc, 0)
	if err != nil {
		t.Fatalf("拆包失败：%v", err)
	}
	if len(single) < len(ttc)/10 {
		t.Fatalf("拆出来的字体过小：%d（原 %d）", len(single), len(ttc))
	}
	pdf := fpdf.New("P", "mm", "A4", "")
	pdf.AddUTF8FontFromBytes("cjk", "", single)
	pdf.AddPage()
	pdf.SetFont("cjk", "", 12)
	pdf.CellFormat(100, 8, "中文测试", "", 1, "L", false, 0, "")
	var buf bytes.Buffer
	if err := pdf.Output(&buf); err != nil {
		t.Fatalf("拆包后的字体无法用于生成 PDF：%v", err)
	}
}

// TestSFNTFromCollectionRejectsGarbage 非法输入必须报错，不能返回半截字节。
func TestSFNTFromCollectionRejectsGarbage(t *testing.T) {
	if _, err := sfntFromCollection([]byte("not a font at all"), 0); err == nil {
		t.Fatal("非 TTC 输入应当报错")
	}
	// 头部合法但表目录越界：构造一个只声明了 9999 张表的最小 TTC 头。
	buf := make([]byte, 16)
	copy(buf, "ttcf")
	buf[11] = 1  // numFonts = 1
	buf[15] = 12 // offset = 12（刚好指向自身）
	if _, err := sfntFromCollection(buf, 0); err == nil {
		t.Fatal("表目录越界时应当报错")
	}
}

// TestBuildNotePDFIncludesBookmarks 钉住"导出的 PDF 必须带大纲（书签）"（第六十八轮）。
//
// 判据钉在产物字节上，不看我们自己的计数器：`Bookmark` 是 fpdf 的能力，写文件时
// 才会把 `/Outlines` 与 `/PageMode /UseOutlines` 落进目录字典 —— 只调用而没生成，
// 说明参数用错了（比如 level 越界导致条目被丢弃），这正是最容易静默失败的地方。
//
// 标题结构刻意做成 **H1 → H3 → H2 跳级**：fpdf 的 `putbookmarks` 用 `lru[level-1]`
// 找父节点，跳级会挂错父节点或断链，而断链的 PDF 打开后大纲是空的 —— 那种"看起来
// 生成了"的失败必须被这条判据拦下。
func TestBuildNotePDFIncludesBookmarks(t *testing.T) {
	if _, err := LoadPDFFonts(t.TempDir()); err != nil {
		t.Skipf("宿主没有中文字体，跳过 PDF 书签单测：%v", err)
	}
	content := strings.Join([]string{
		"# 第一章",
		"",
		"正文一。",
		"",
		"### 跳到三级",
		"",
		"正文二。",
		"",
		"## 回到二级",
		"",
		"正文三。",
	}, "\n")
	data, err := BuildNotePDF(DocxNote{
		Title:     "书签单测",
		Content:   content,
		CreatedAt: "2026-10-30T10:00:00Z",
		UpdatedAt: "2026-10-30T11:00:00Z",
	}, PdfOptions{DataDir: t.TempDir()})
	if err != nil {
		t.Fatalf("生成失败：%v", err)
	}
	if !bytes.Contains(data, []byte("/Outlines")) {
		t.Fatal("产物里没有 /Outlines：书签没有生成")
	}
	// 阅读器据此把侧栏默认切到大纲；缺了它用户要自己点开。
	if !bytes.Contains(data, []byte("/UseOutlines")) {
		t.Fatal("产物里没有 /PageMode /UseOutlines：打开时不会显示大纲")
	}
	// 文档标题 + 3 个标题 = 4 条书签（标题本身放在 cover 里，见 pdfBuilder.cover）。
	if got := bytes.Count(data, []byte("/Title")); got < 4 {
		t.Fatalf("书签条目只有 %d 条，期望至少 4 条（文档标题 + 3 个章节）", got)
	}
}

// TestBookmarkClampsSkippedLevels 验证层级钳制：跳级必须降一级，首条必须是顶层。
//
// 这一条是纯状态判据（不需要字体），因为"层级算错"是本函数唯一的出错方式 ——
// 画字、换页都与它无关，出错的后果全在 fpdf 的父节点查找里。
func TestBookmarkClampsSkippedLevels(t *testing.T) {
	d := &pdfDoc{pdf: fpdf.New("P", "mm", "A4", "")}
	d.pdf.AddPage()

	// 首条即使是 H3，也必须落在顶层：`lru[level-1]` 在 level=2 时没有父节点。
	d.bookmark("第一条（H3）", 3)
	if d.bmLevel != 0 {
		t.Fatalf("首条书签层级被钳到 %d，期望 0", d.bmLevel)
	}
	// H5 紧跟在顶层之后：只能深一层，否则父节点取错。
	d.bookmark("第二条（H5）", 5)
	if d.bmLevel != 1 {
		t.Fatalf("跳级书签层级为 %d，期望 1（最多比上一条深一层）", d.bmLevel)
	}
	// 回退不受限制。
	d.bookmark("第三条（H1）", 1)
	if d.bmLevel != 0 {
		t.Fatalf("回退书签层级为 %d，期望 0", d.bmLevel)
	}
	if d.bmCount != 3 {
		t.Fatalf("书签计数为 %d，期望 3", d.bmCount)
	}
	// 空标题不进大纲（标题行可能是纯空白）。
	d.bookmark("   ", 2)
	if d.bmCount != 3 {
		t.Fatalf("空标题也进了大纲：计数 %d", d.bmCount)
	}
}
