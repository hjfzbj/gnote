package services

// Word（.docx）导出的 OOXML 组装层：手写，不引第三方库。
//
// 为什么手写：docx 就是一个 ZIP + 几份 XML。引入 docx 生成库会为"导出单篇笔记"
// 这种固定形态的文档带进一套通用抽象与几百 KB 依赖，而这里真正要做的映射只有
// 十几条（标题→Heading 样式、代码→等宽底纹段落、表格→tbl…）。手写还有一个好处：
// 输出是稳定可断言的，判据能直接查 XML 结构而不是查库的行为。
//
// **关键设计**：标题一律映射到 Word 的内置 `Heading 1–6` 样式（同时带
// `w:outlineLvl`）。这不是为了好看 —— Word 的"导航窗格"与"大纲视图"认的就是
// 这两个东西。网上大量 Markdown→Word 转换器把标题做成"加粗大字"：看着像标题，
// 导航窗格里却空空一片，等于把大纲丢了。

import (
	"archive/zip"
	"bytes"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// A4 与版心（单位 twip：1/20 pt）。A4 = 11906 × 16838。
const (
	docxPageW   = 11906
	docxPageH   = 16838
	docxMargin  = 1418    // 2.5 cm
	docxMaxImgW = 5760720 // 16 cm（版心宽度）
)

// DocxOptions 是导出选项。
type DocxOptions struct {
	// IncludeTOC 在正文前插入 Word 目录域（`TOC \o "1-3"`）。
	//
	// 与"标题用 Heading 样式"是**两件不同的事**：前者是文档里的一页静态目录，
	// 后者决定导航窗格/大纲视图里有没有结构。用户要的"同时导出大纲"两者都算，
	// 故默认都给。
	IncludeTOC bool
	// ResolveImage 把正文里的图片链接解析为本地绝对路径。
	//
	// 返回 false（或本字段为 nil）时降级为可点击的链接文本 —— **不静默丢图**，
	// 用户至少能看到"这里原本有一张图"以及它的地址。
	ResolveImage func(url string) (path string, ok bool)
}

// DocxNote 是待导出的一篇笔记。
type DocxNote struct {
	Title     string
	Content   string
	CreatedAt string
	UpdatedAt string
	Folder    string
	Tags      []string
}

// BuildNoteDOCX 生成 .docx 字节。
func BuildNoteDOCX(n DocxNote, opt DocxOptions) ([]byte, error) {
	d := newDocxBuilder(opt)
	d.title = n.Title

	// ── 文档头：标题 + 元信息 ────────────────────────────────────
	d.paragraph("Title", "", []inl{{Kind: inText, Text: orDefault(n.Title, "无标题")}})
	if meta := docxMetaLine(n); meta != "" {
		d.paragraph("Meta", "", []inl{{Kind: inText, Text: meta}})
	}

	blocks := parseMarkdownBlocks(n.Content)

	// ── 目录（可选）────────────────────────────────────────────
	if opt.IncludeTOC && countHeadings(blocks) >= 2 {
		d.paragraph("TocHead", "", []inl{{Kind: inText, Text: "目录"}})
		d.toc()
		d.hr()
	}

	for _, b := range blocks {
		switch b.Kind {
		case mdHeading:
			lvl := b.Level
			if lvl < 1 {
				lvl = 1
			}
			if lvl > 6 {
				lvl = 6
			}
			d.paragraph("Heading"+strconv.Itoa(lvl), "", parseInline(strings.Join(b.Lines, " ")))
		case mdPara:
			text := joinParagraphLines(b.Lines)
			if strings.TrimSpace(text) == "" {
				continue
			}
			d.paragraph("", "", parseInline(text))
		case mdQuote:
			d.quote(b.Lines)
		case mdCode:
			d.code(b.Lines)
		case mdList:
			d.listItem(b)
		case mdTable:
			d.table(b.Rows)
		case mdHR:
			d.hr()
		}
	}

	// Word 要求正文以段落收尾；以表格结尾时缺它会直接打不开。
	d.paragraph("", "", nil)

	return d.zip()
}

// ── 段落构造 ─────────────────────────────────────────────────────────

type docxRel struct {
	ID     string
	Type   string
	Target string
	Mode   string
}

type docxMedia struct {
	Name  string // 包内路径，如 "word/media/image1.png"
	Bytes []byte
}

// runStyle 是一个 run 的附加格式（**只放 OOXML 用得到的少数几项**）。
//
// 不用字符串拼 `w:rPr` 的原因是顺序：`w:rPr` 是 sequence 不是 all，元素放错位置
// Word 会报"文档已损坏"。把顺序固定在生成函数里，调用方就不可能拼错。
type runStyle struct {
	mono bool   // 等宽（行内代码 / 代码块）
	link bool   // 超链接字符样式
	fill string // 底纹色（行内代码）
}

type docxBuilder struct {
	opt     DocxOptions
	title   string
	body    strings.Builder
	rels    []docxRel
	nextRel int
	media   []docxMedia
	docPrID int
}

func newDocxBuilder(opt DocxOptions) *docxBuilder {
	d := &docxBuilder{opt: opt, nextRel: 1}
	// 固定顺序：styles / settings / numbering（document.xml.rels 的前三个 rId）。
	d.addRel("styles", "styles.xml", "")
	d.addRel("settings", "settings.xml", "")
	d.addRel("numbering", "numbering.xml", "")
	return d
}

func (d *docxBuilder) addRel(kind, target, mode string) string {
	id := "rId" + strconv.Itoa(d.nextRel)
	d.nextRel++
	d.rels = append(d.rels, docxRel{
		ID:     id,
		Type:   "http://schemas.openxmlformats.org/officeDocument/2006/relationships/" + kind,
		Target: target,
		Mode:   mode,
	})
	return id
}

// paragraph 输出一个段落。style 为空 = Normal。
func (d *docxBuilder) paragraph(style, pPrExtra string, runs []inl) {
	pPr := paragraphProps(style) + pPrExtra
	var b strings.Builder
	b.WriteString("<w:p>")
	if pPr != "" {
		b.WriteString("<w:pPr>" + pPr + "</w:pPr>")
	}
	b.WriteString(d.runsXML(runs))
	b.WriteString("</w:p>")
	d.body.WriteString(b.String())
}

func paragraphProps(style string) string {
	switch style {
	case "":
		return ""
	case "Title", "TocHead", "Quote", "CodeBlock", "Meta", "TableText", "TocText":
		return `<w:pStyle w:val="` + style + `"/>`
	}
	if strings.HasPrefix(style, "Heading") {
		return `<w:pStyle w:val="` + style + `"/><w:keepNext/>`
	}
	return ""
}

// runsXML 把行内片段转成 `w:r` 序列。
func (d *docxBuilder) runsXML(runs []inl) string {
	var b strings.Builder
	for _, r := range runs {
		switch r.Kind {
		case inImage:
			b.WriteString(d.imageRun(r))
		case inLink:
			b.WriteString(d.linkRun(r))
		case inCode:
			b.WriteString(renderRun(r, runStyle{mono: true, fill: "F2F1EF"}))
		default:
			b.WriteString(renderRun(r, runStyle{}))
		}
	}
	return b.String()
}

// renderRun 输出一个文本 run，格式按 **CT_RPr 的 schema 顺序** 写入。
func renderRun(r inl, st runStyle) string {
	if r.Text == "" {
		return ""
	}
	var p strings.Builder
	if st.link {
		p.WriteString(`<w:rStyle w:val="Hyperlink"/>`)
	}
	if st.mono {
		p.WriteString(`<w:rFonts w:ascii="Consolas" w:hAnsi="Consolas" w:eastAsia="Microsoft YaHei"/>`)
	}
	if r.Bold {
		p.WriteString("<w:b/><w:bCs/>")
	}
	if r.Italic {
		p.WriteString("<w:i/><w:iCs/>")
	}
	if r.Strike {
		p.WriteString("<w:strike/>")
	}
	if r.Mark {
		p.WriteString(`<w:highlight w:val="yellow"/>`)
	}
	if st.fill != "" {
		p.WriteString(`<w:shd w:val="clear" w:color="auto" w:fill="` + st.fill + `"/>`)
	}
	return "<w:r><w:rPr>" + p.String() + `</w:rPr><w:t xml:space="preserve">` +
		xmlEscape(r.Text) + "</w:t></w:r>"
}

func (d *docxBuilder) linkRun(r inl) string {
	if r.URL == "" {
		return renderRun(r, runStyle{})
	}
	id := d.addRel("hyperlink", r.URL, "External")
	label := orDefault(r.Text, r.URL)
	inner := renderRun(inl{Kind: inText, Text: label, Bold: r.Bold, Italic: r.Italic}, runStyle{link: true})
	return `<w:hyperlink r:id="` + id + `" w:history="1">` + inner + `</w:hyperlink>`
}

func (d *docxBuilder) imageRun(r inl) string {
	if d.opt.ResolveImage == nil {
		return renderRun(inl{Kind: inText, Text: "[图片] " + r.URL}, runStyle{})
	}
	path, ok := d.opt.ResolveImage(r.URL)
	if !ok {
		return d.linkRun(inl{Kind: inLink, Text: orDefault(r.Text, "图片") + "（未嵌入）", URL: r.URL})
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return renderRun(inl{Kind: inText, Text: "[图片缺失] " + orDefault(r.Text, r.URL)}, runStyle{})
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return d.linkRun(inl{Kind: inLink, Text: orDefault(r.Text, "图片") + "（无法读取）", URL: r.URL})
	}
	ext := ""
	switch format {
	case "png":
		ext = "png"
	case "jpeg":
		ext = "jpg"
	case "gif":
		ext = "gif"
	default:
		// Word 对 webp / avif / svg 的支持随版本而异，不冒险。
		return d.linkRun(inl{Kind: inLink, Text: orDefault(r.Text, "图片") + "（" + format + " 未嵌入）", URL: r.URL})
	}

	name := fmt.Sprintf("image%d.%s", len(d.media)+1, ext)
	d.media = append(d.media, docxMedia{Name: "word/media/" + name, Bytes: raw})
	rid := d.addRel("image", "media/"+name, "")

	// 96 DPI → EMU（1 px = 9525 EMU），超过版心宽度时等比缩放。
	cx := cfg.Width * 9525
	cy := cfg.Height * 9525
	if cx > docxMaxImgW {
		cy = cy * docxMaxImgW / cx
		cx = docxMaxImgW
	}
	d.docPrID++
	id := strconv.Itoa(d.docPrID)

	return `<w:r><w:drawing><wp:inline distT="0" distB="0" distL="0" distR="0">` +
		`<wp:extent cx="` + strconv.Itoa(cx) + `" cy="` + strconv.Itoa(cy) + `"/>` +
		`<wp:effectExtent l="0" t="0" r="0" b="0"/>` +
		`<wp:docPr id="` + id + `" name="Picture ` + id + `"/>` +
		`<wp:cNvGraphicFramePr><a:graphicFrameLocks noChangeAspect="1"/></wp:cNvGraphicFramePr>` +
		`<a:graphic><a:graphicData uri="http://schemas.openxmlformats.org/drawingml/2006/picture">` +
		`<pic:pic><pic:nvPicPr><pic:cNvPr id="` + id + `" name="` + name + `"/><pic:cNvPicPr/></pic:nvPicPr>` +
		`<pic:blipFill><a:blip r:embed="` + rid + `"/><a:stretch><a:fillRect/></a:stretch></pic:blipFill>` +
		`<pic:spPr><a:xfrm><a:off x="0" y="0"/><a:ext cx="` + strconv.Itoa(cx) + `" cy="` + strconv.Itoa(cy) + `"/></a:xfrm>` +
		`<a:prstGeom prst="rect"><a:avLst/></a:prstGeom></pic:spPr></pic:pic>` +
		`</a:graphicData></a:graphic></wp:inline></w:drawing></w:r>`
}

// ── 各类块 ───────────────────────────────────────────────────────────

func (d *docxBuilder) quote(lines []string) {
	text := joinParagraphLines(lines)
	if strings.TrimSpace(text) == "" {
		return
	}
	// GitHub alerts 的 `[!NOTE]` 标记：转成加粗前缀，不把标记原样印出来。
	var runs []inl
	if strings.HasPrefix(text, "[!") {
		if end := strings.IndexByte(text, ']'); end > 2 {
			runs = append(runs, inl{Kind: inText, Text: strings.ToUpper(text[2:end]) + "：", Bold: true})
			text = strings.TrimSpace(text[end+1:])
		}
	}
	runs = append(runs, parseInline(text)...)
	// 左边线 + 缩进：引用在 Word 里没有对应语义，靠版式表达（与屏幕上的引用块同构）。
	d.paragraph("Quote",
		`<w:pBdr><w:left w:val="single" w:sz="12" w:space="8" w:color="D8D6D2"/></w:pBdr>`,
		runs)
}

func (d *docxBuilder) code(lines []string) {
	var b strings.Builder
	for i, ln := range lines {
		if i > 0 {
			b.WriteString(`<w:br/>`)
		}
		b.WriteString(`<w:t xml:space="preserve">` + xmlEscape(ln) + `</w:t>`)
	}
	if b.Len() == 0 {
		b.WriteString(`<w:t xml:space="preserve"> </w:t>`)
	}
	body := `<w:r><w:rPr><w:rFonts w:ascii="Consolas" w:hAnsi="Consolas" w:eastAsia="Microsoft YaHei"/>` +
		`<w:sz w:val="19"/><w:szCs w:val="19"/></w:rPr>` + b.String() + `</w:r>`
	d.body.WriteString(`<w:p><w:pPr><w:pStyle w:val="CodeBlock"/></w:pPr>` + body + `</w:p>`)
}

func (d *docxBuilder) listItem(b mdBlock) {
	text := strings.Join(b.Lines, " ")
	// 任务列表：`- [ ]` / `- [x]` → 前缀符号（Word 没有原生任务列表语义）
	lower := strings.ToLower(text)
	if strings.HasPrefix(lower, "[ ] ") {
		text = "☐ " + text[4:]
	} else if strings.HasPrefix(lower, "[x] ") {
		text = "☑ " + text[4:]
	}
	numID := "1"
	if b.Ordered {
		numID = "2"
	}
	lvl := b.Level
	if lvl < 0 {
		lvl = 0
	}
	if lvl > 8 {
		lvl = 8
	}
	extra := `<w:numPr><w:ilvl w:val="` + strconv.Itoa(lvl) + `"/><w:numId w:val="` + numID + `"/></w:numPr>`
	d.paragraph("", extra, parseInline(text))
}

func (d *docxBuilder) table(rows [][]string) {
	if len(rows) == 0 {
		return
	}
	cols := 0
	for _, r := range rows {
		if len(r) > cols {
			cols = len(r)
		}
	}
	if cols == 0 {
		return
	}

	var b strings.Builder
	b.WriteString(`<w:tbl><w:tblPr><w:tblStyle w:val="TableGrid"/><w:tblW w:w="5000" w:type="pct"/><w:tblBorders>`)
	for _, side := range []string{"top", "left", "bottom", "right", "insideH", "insideV"} {
		b.WriteString(`<w:` + side + ` w:val="single" w:sz="4" w:space="0" w:color="D6D4D0"/>`)
	}
	b.WriteString(`</w:tblBorders><w:tblLayout w:type="autofit"/></w:tblPr><w:tblGrid>`)
	for i := 0; i < cols; i++ {
		b.WriteString(`<w:gridCol w:w="` + strconv.Itoa((docxPageW-2*docxMargin)/cols) + `"/>`)
	}
	b.WriteString(`</w:tblGrid>`)

	for ri, row := range rows {
		b.WriteString(`<w:tr>`)
		for ci := 0; ci < cols; ci++ {
			cell := ""
			if ci < len(row) {
				cell = row[ci]
			}
			b.WriteString(`<w:tc><w:tcPr><w:tcW w:w="0" w:type="auto"/>`)
			if ri == 0 {
				b.WriteString(`<w:shd w:val="clear" w:color="auto" w:fill="F4F3F1"/>`)
			}
			b.WriteString(`</w:tcPr>`)
			runs := parseInline(cell)
			if ri == 0 {
				for i := range runs {
					runs[i].Bold = true
				}
			}
			b.WriteString(`<w:p><w:pPr><w:pStyle w:val="TableText"/></w:pPr>` + d.runsXML(runs) + `</w:p>`)
			b.WriteString(`</w:tc>`)
		}
		b.WriteString(`</w:tr>`)
	}
	b.WriteString(`</w:tbl>`)
	d.body.WriteString(b.String())
}

func (d *docxBuilder) hr() {
	d.body.WriteString(`<w:p><w:pPr><w:pBdr><w:bottom w:val="single" w:sz="6" w:space="1" w:color="E2E0DC"/></w:pBdr></w:pPr></w:p>`)
}

// toc 插入 Word 目录域。
//
// `fldChar begin → instrText → separate → 占位文本 → end` 是域的**四段式**：
// 少了 `separate` 与占位文本，Word 打开后会显示一片空白（域还没算出来）。
// settings.xml 的 `w:updateFields` 会让 Word 打开时询问是否更新域 —— 用户点"是"
// 就能看到真目录；不点也至少有占位文案，不会像坏文档。
func (d *docxBuilder) toc() {
	d.body.WriteString(`<w:p><w:pPr><w:pStyle w:val="TocText"/></w:pPr>` +
		`<w:r><w:fldChar w:fldCharType="begin" w:dirty="true"/></w:r>` +
		`<w:r><w:instrText xml:space="preserve"> TOC \o "1-3" \h \z \u </w:instrText></w:r>` +
		`<w:r><w:fldChar w:fldCharType="separate"/></w:r>` +
		`<w:r><w:t>（目录会在 Word 里「更新域」后生成；打开时按提示选“是”即可）</w:t></w:r>` +
		`<w:r><w:fldChar w:fldCharType="end"/></w:r></w:p>`)
}

// ── ZIP 封装 ─────────────────────────────────────────────────────────

func (d *docxBuilder) zip() ([]byte, error) {
	doc := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
		`<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"` +
		` xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"` +
		` xmlns:wp="http://schemas.openxmlformats.org/drawingml/2006/wordprocessingDrawing"` +
		` xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main"` +
		` xmlns:pic="http://schemas.openxmlformats.org/drawingml/2006/picture">` +
		`<w:body>` + d.body.String() +
		`<w:sectPr><w:pgSz w:w="` + strconv.Itoa(docxPageW) + `" w:h="` + strconv.Itoa(docxPageH) + `"/>` +
		`<w:pgMar w:top="` + strconv.Itoa(docxMargin) + `" w:right="` + strconv.Itoa(docxMargin) + `"` +
		` w:bottom="` + strconv.Itoa(docxMargin) + `" w:left="` + strconv.Itoa(docxMargin) + `"` +
		` w:header="708" w:footer="708" w:gutter="0"/></w:sectPr></w:body></w:document>`

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	add := func(name, content string) error {
		w, err := zw.Create(name)
		if err != nil {
			return err
		}
		_, err = w.Write([]byte(content))
		return err
	}

	// [Content_Types].xml 必须覆盖**每一个**扩展名，漏一个 Word 就打不开。
	overrides := ""
	if len(d.media) > 0 {
		var png, jpg, gif bool
		for _, m := range d.media {
			switch strings.ToLower(filepath.Ext(m.Name)) {
			case ".png":
				png = true
			case ".jpg", ".jpeg":
				jpg = true
			case ".gif":
				gif = true
			}
		}
		if png {
			overrides += `<Default Extension="png" ContentType="image/png"/>`
		}
		if jpg {
			overrides += `<Default Extension="jpg" ContentType="image/jpeg"/>`
		}
		if gif {
			overrides += `<Default Extension="gif" ContentType="image/gif"/>`
		}
	}
	contentTypes := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
		`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
		`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
		`<Default Extension="xml" ContentType="application/xml"/>` + overrides +
		`<Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/>` +
		`<Override PartName="/word/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.styles+xml"/>` +
		`<Override PartName="/word/settings.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.settings+xml"/>` +
		`<Override PartName="/word/numbering.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.numbering+xml"/>` +
		`<Override PartName="/docProps/core.xml" ContentType="application/vnd.openxmlformats-package.core-properties+xml"/>` +
		`</Types>`

	rootRels := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
		`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
		`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/>` +
		`<Relationship Id="rId2" Type="http://schemas.openxmlformats.org/package/2006/relationships/metadata/core-properties" Target="docProps/core.xml"/>` +
		`</Relationships>`

	var relsXML strings.Builder
	relsXML.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
		`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">`)
	for _, r := range d.rels {
		relsXML.WriteString(`<Relationship Id="` + r.ID + `" Type="` + r.Type + `" Target="` + xmlEscape(r.Target) + `"`)
		if r.Mode != "" {
			relsXML.WriteString(` TargetMode="` + r.Mode + `"`)
		}
		relsXML.WriteString(`/>`)
	}
	relsXML.WriteString(`</Relationships>`)

	core := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
		`<cp:coreProperties xmlns:cp="http://schemas.openxmlformats.org/package/2006/metadata/core-properties"` +
		` xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:dcterms="http://purl.org/dc/terms/"` +
		` xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance">` +
		`<dc:title>` + xmlEscape(orDefault(d.title, "无标题")) + `</dc:title>` +
		`<dc:creator>notes</dc:creator>` +
		`</cp:coreProperties>`

	parts := []struct{ name, content string }{
		{"[Content_Types].xml", contentTypes},
		{"_rels/.rels", rootRels},
		{"word/document.xml", doc},
		{"word/styles.xml", docxStyles},
		{"word/settings.xml", docxSettings},
		{"word/numbering.xml", docxNumberingXML()},
		{"word/_rels/document.xml.rels", relsXML.String()},
		{"docProps/core.xml", core},
	}
	for _, p := range parts {
		if err := add(p.name, p.content); err != nil {
			return nil, err
		}
	}
	for _, m := range d.media {
		w, err := zw.Create(m.Name)
		if err != nil {
			return nil, err
		}
		if _, err := w.Write(m.Bytes); err != nil {
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// ── 杂项 ─────────────────────────────────────────────────────────────

// joinParagraphLines 把段落内的多行按 Markdown 语义合成一行。
//
// 普通换行在 Markdown 里是**空格**（软换行），行尾两个空格或反斜杠才是硬换行。
// 这里统一按软换行处理：Word 段落里塞 `<w:br/>` 会让"一段话"在编辑时被切碎，
// 反而更难改，而导出文档的第一诉求是**可继续编辑**。
func joinParagraphLines(lines []string) string {
	parts := make([]string, 0, len(lines))
	for _, ln := range lines {
		parts = append(parts, strings.TrimSpace(ln))
	}
	return strings.TrimSpace(strings.Join(parts, " "))
}

func countHeadings(blocks []mdBlock) int {
	n := 0
	for _, b := range blocks {
		if b.Kind == mdHeading {
			n++
		}
	}
	return n
}

func docxMetaLine(n DocxNote) string {
	parts := []string{}
	if n.Folder != "" {
		parts = append(parts, n.Folder)
	}
	if len(n.Tags) > 0 {
		parts = append(parts, strings.Join(n.Tags, "、"))
	}
	if n.UpdatedAt != "" {
		parts = append(parts, "更新于 "+fmtDate(n.UpdatedAt))
	}
	return strings.Join(parts, " · ")
}

// fmtDate 把 RFC3339 截成 `YYYY-MM-DD HH:MM`（文档元信息不需要秒与时区）。
func fmtDate(iso string) string {
	if len(iso) >= 16 && strings.Contains(iso, "T") {
		return strings.Replace(iso[:16], "T", " ", 1)
	}
	return iso
}

func orDefault(s, def string) string {
	if strings.TrimSpace(s) == "" {
		return def
	}
	return s
}

// xmlEscape 转义 XML 特殊字符，并**剔除非法控制字符**。
//
// 除 \t \n \r 与 0x20 以上之外的控制字符在 XML 1.0 里根本不合法，写进 docx 会让
// Word 报"文件已损坏"。从 PDF / 网页里粘进正文的文本里这类字符并不罕见。
func xmlEscape(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 16)
	for _, r := range s {
		switch r {
		case '&':
			b.WriteString("&amp;")
		case '<':
			b.WriteString("&lt;")
		case '>':
			b.WriteString("&gt;")
		case '"':
			b.WriteString("&quot;")
		case '\t', '\n', '\r':
			b.WriteByte(' ')
		default:
			if r < 0x20 || r == 0x7f {
				continue
			}
			b.WriteRune(r)
		}
	}
	return b.String()
}
