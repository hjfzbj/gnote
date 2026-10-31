package services

// PDF 导出：把一篇笔记渲染成**真正的 PDF 文件**（矢量文字、可选中、可搜索、
// 分页、页眉页脚页码），基于 `github.com/go-pdf/fpdf`。
//
// 【第六十五轮 · 为什么不是"调浏览器打印"】
//
// 上一版的"导出 PDF"是打开 `/print/:uid` 再调 `window.print()`。它有三个绕不过去的
// 毛病，而且都不是能靠调样式解决的：
//   ① 产物是**用户自己在打印对话框里另存的**，不是程序给的 —— 中途取消、选错打印机、
//      选"纵向/横向"都由用户当时的操作决定，两次导出可能得到两种版式；
//   ② 无法在服务端生成（没有客户端就导不出），也没有办法批量导；
//   ③ 打印对话框里的页边距、页眉页脚是浏览器的，程序管不着。
//
// 行业事实（Obsidian / Typora / Notion / VS Code 的 Markdown PDF 插件）一致：
// **它们不是"打印"，而是把文档交给一个 PDF 渲染器**。桌面端能那么做是因为它们
// 自带 Chromium（Electron），可以直接调 `printToPDF` 而不弹对话框；纯 Web 应用
// 没有这个能力，于是落到两条路：服务端跑无头 Chromium，或在服务端直接排版。
// 本项目选自后者 —— 它不需要额外装一个几百 MB 的浏览器，部署形态不变。
//
// 【排版为什么自己写而不直接用库的自动换行】
// fpdf 的 `MultiCell` 按**空格**断词，中文整段没有空格 ⇒ 会被当成一个"超长单词"。
// 中文排版还要求"避头尾"（句号、逗号、右括号不能出现在行首），这是库不会做的。
// 故这里自己测量 + 断行（`wrapGlyphs`），库只负责画。
//
// 与 Word 导出（docxBuilder）共用同一份块级解析（`parseMarkdownBlocks` /
// `parseInline`）：同一篇笔记的两种产物在"哪些是标题、哪些是代码"上必须一致，
// 各写一套解析器迟早分叉。

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/go-pdf/fpdf"
)

// A4 与版心（单位 mm）。左右各 20mm ⇒ 版心 170mm，10.5pt 中文约 45 字/行。
const (
	pdfPageW    = 210.0
	pdfMarginL  = 20.0
	pdfMarginR  = 20.0
	pdfMarginT  = 24.0
	pdfMarginB  = 20.0
	pdfBodySize = 10.5
	// pdfLineFactor 是行距系数：中文正文 1.7–1.8（无空格分词，需要比西文松）。
	pdfLineFactor = 1.75
)

// pdfAlign 是段落对齐方式。中文长文一律左对齐：两端对齐要靠拉伸字间距实现，
// 中文拉伸会破坏"一个字一个字"的节奏感（报纸排版才那么做）。
type pdfAlign int

const (
	pdfAlignLeft pdfAlign = iota
	pdfAlignCenter
)

// pdfStyle 是一个字符片段的呈现样式（行内片段最多叠加这四项）。
type pdfStyle struct {
	bold  bool
	mono  bool
	link  bool
	fill  bool // 行内代码的浅底
	color [3]int
}

// pdfGlyph 是排版的最小单位：一个字符 + 它的样式。
//
// 断行必须按字符粒度做，否则中文无法在任意两字之间断开。
type pdfGlyph struct {
	ch rune
	st pdfStyle
}

// pdfDoc 是一次导出的排版上下文。
type pdfDoc struct {
	pdf   *fpdf.Fpdf
	opt   PdfOptions
	title string
	// textColor 是正文颜色（深灰而不是纯黑：纸上纯黑对比过强，长文易疲劳）。
	textColor [3]int
	muted     [3]int
	rule      [3]int
	codeBg    [3]int
	tableHead [3]int
	// pageNo 由 fpdf 管理；这里只记住"本页是否还没画过内容"。
	imgSeq int
	// listSeq 是有序列表的序号（`mdBlock` 不带序号，见 `block` 的说明）。
	listSeq int
	// 书签（PDF 大纲）的层级状态，见 bookmark()。
	bmLevel int
	bmCount int
}

// PdfOptions 是 PDF 导出的选项（与 DocxOptions 同构，但各自独立演进）。
type PdfOptions struct {
	// DataDir 是数据目录：字体探测会先看它下面的 `fonts/`。
	//
	// 由调用方传入而不是在这里读环境变量 —— 同一进程里 `DATA_DIR` 的唯一
	// 真源是配置（11.4），导出路径上再读一次环境变量等于制造第二个真源
	// （测试里改配置而环境变量没改时会莫名读不到字体）。
	DataDir string
	// ResolveImage 把正文里的图片地址解析成本地绝对路径。
	// 返回 false 时降级为一行可点击的地址文字 —— 不静默丢图。
	ResolveImage func(url string) (path string, ok bool)
}

// BuildNotePDF 生成 PDF 字节。
//
// 返回 `*pdfFontMissingError` 表示**宿主缺字体**（应映射成"服务端未就绪"，
// 附可操作的排查提示）；其余错误是"这篇笔记渲染不出来"（500）。
func BuildNotePDF(n DocxNote, opt PdfOptions) ([]byte, error) {
	d, err := newNoteDoc(n, opt)
	if err != nil {
		return nil, err
	}
	for _, b := range parseMarkdownBlocks(n.Content) {
		if d.pdf.Err() {
			break
		}
		d.block(b)
	}

	var buf bytes.Buffer
	if err := d.pdf.Output(&buf); err != nil {
		return nil, err
	}
	if err := d.pdf.Error(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// newNoteDoc 建好"文档头已画完、正文待画"的排版上下文。
//
// 单独拆出来是为了**能在测试里量页几何**（`pdf_test.go` 直接驱动 pdfDoc：
// 强制换页后断言游标回到上边距、表格跨页后断言续页带表头）。只靠
// `BuildNotePDF` 拿字节，那些不变式只能靠人眼看 PDF —— 而这一轮的三处
// 缺陷（页眉压正文、表格续页丢表头、项目符号变方框）全都是人眼看出来的。
func newNoteDoc(n DocxNote, opt PdfOptions) (*pdfDoc, error) {
	fonts, err := LoadPDFFonts(opt.DataDir)
	if err != nil {
		return nil, err
	}
	pdf := fpdf.New("P", "mm", "A4", "")
	pdf.SetMargins(pdfMarginL, pdfMarginT, pdfMarginR)
	pdf.SetAutoPageBreak(true, pdfMarginB)
	pdf.AddUTF8FontFromBytes("cjk", "", fonts.Regular)
	if len(fonts.Bold) > 0 {
		pdf.AddUTF8FontFromBytes("cjk", "B", fonts.Bold)
	} else {
		// 没有独立粗体：把 regular 注册成 B。字形不会变粗，但**不会报错**，
		// 标题的重量感改由字号与颜色承担（见 headingSpec）。
		pdf.AddUTF8FontFromBytes("cjk", "B", fonts.Regular)
	}
	pdf.AliasNbPages("{nb}")

	d := &pdfDoc{
		pdf:       pdf,
		opt:       opt,
		title:     orDefault(n.Title, "无标题"),
		textColor: [3]int{38, 36, 32},
		muted:     [3]int{110, 104, 92},
		rule:      [3]int{214, 208, 194},
		codeBg:    [3]int{244, 241, 234},
		tableHead: [3]int{240, 237, 229},
	}
	pdf.SetHeaderFunc(d.header)
	pdf.SetFooterFunc(d.footer)
	pdf.AddPage()

	d.cover(n)
	return d, nil
}

// ── 页面框架 ─────────────────────────────────────────────────────────

// header 画页眉：右侧是笔记标题（8pt 灰），下方一条发丝线。
//
// 只在第 2 页起画：首页顶部就是标题本身，再放一个同名页眉是重复信息。
//
// 【第六十五轮 · 真缺陷】函数末尾**必须把游标还给上边距**。
//
// go-pdf/fpdf 的 `AddPage()` 是"先把游标复位到上边距，再调 header"，于是
// header 结束时留下的 Y **就是新一页的起始 Y**。原来这里最后一步是
// `Line(...)`（不改 Y），Y 停在 `SetXY(…, 12)` 的 12mm 上 —— 实测表现为
// **每次换页后的第一块内容画在 12mm 处，直接压在刚画好的页眉上**
// （tmp/sample65.pdf 第 2 页：首行表格与页眉"PDF 排版样例"重叠，且整张表
// 越过 24mm 的上边距）。页眉是"页边距之内的装饰"，画完必须把版面让回去。
func (d *pdfDoc) header() {
	if d.pdf.PageNo() <= 1 {
		return
	}
	d.pdf.SetFont("cjk", "", 8)
	d.pdf.SetTextColor(d.muted[0], d.muted[1], d.muted[2])
	d.pdf.SetXY(pdfMarginL, 12)
	d.pdf.CellFormat(pdfPageW-pdfMarginL-pdfMarginR, 6, d.title, "", 0, "R", false, 0, "")
	d.pdf.SetDrawColor(d.rule[0], d.rule[1], d.rule[2])
	d.pdf.SetLineWidth(0.2)
	d.pdf.Line(pdfMarginL, 18, pdfPageW-pdfMarginR, 18)
	d.pdf.SetXY(pdfMarginL, pdfMarginT)
}

// footer 画页脚：居中"第 N / 总页 页"。
func (d *pdfDoc) footer() {
	d.pdf.SetFont("cjk", "", 8)
	d.pdf.SetTextColor(d.muted[0], d.muted[1], d.muted[2])
	d.pdf.SetXY(pdfMarginL, 285)
	d.pdf.CellFormat(pdfPageW-pdfMarginL-pdfMarginR, 6,
		fmt.Sprintf("%d / {nb}", d.pdf.PageNo()), "", 0, "C", false, 0, "")
}

// cover 画文档头：标题 + 元信息行（日期 / 文件夹 / 标签）。
func (d *pdfDoc) cover(n DocxNote) {
	// 【第六十八轮】文档标题也进大纲（第一条，level 0）。
	// 一篇文章若没有 H1，光有 H2/H3 的书签会让人看不出"这份 PDF 是哪一篇"。
	d.bookmark(d.title, 1)
	d.setFont(pdfStyle{bold: true}, 20)
	d.pdf.SetTextColor(d.textColor[0], d.textColor[1], d.textColor[2])
	d.pdf.MultiCell(pdfPageW-pdfMarginL-pdfMarginR, 11, d.title, "", "L", false)
	d.pdf.Ln(1)
	if meta := docxMetaLine(n); meta != "" {
		d.setFont(pdfStyle{}, 9)
		d.pdf.SetTextColor(d.muted[0], d.muted[1], d.muted[2])
		d.pdf.MultiCell(pdfPageW-pdfMarginL-pdfMarginR, 5, meta, "", "L", false)
	}
	d.pdf.Ln(3)
	d.ruleLine()
	d.pdf.Ln(4)
}

// ruleLine 画一条横向发丝线（分隔章节 / 呼应 Markdown 的 `---`）。
func (d *pdfDoc) ruleLine() {
	y := d.pdf.GetY()
	d.pdf.SetDrawColor(d.rule[0], d.rule[1], d.rule[2])
	d.pdf.SetLineWidth(0.3)
	d.pdf.Line(pdfMarginL, y, pdfPageW-pdfMarginR, y)
	d.pdf.SetY(y + 1)
}

// ── 字体与度量 ───────────────────────────────────────────────────────

// setFont 按样式与字号切换字体。样式里的字重/等宽在这里落到字体族上。
func (d *pdfDoc) setFont(st pdfStyle, size float64) {
	style := ""
	if st.bold {
		style = "B"
	}
	d.pdf.SetFont("cjk", style, size)
}

// glyphWidth 返回一个字符在当前样式下的宽度（mm）。
func (d *pdfDoc) glyphWidth(g pdfGlyph, size float64) float64 {
	d.setFont(g.st, size)
	return d.pdf.GetStringWidth(string(g.ch))
}

// lineHeight 是"一个字号"对应的行高（mm）。
//
// pt → mm 的换算系数是 25.4/72 = 0.3528；行高再乘排版系数。
func lineHeight(size float64) float64 {
	return size * pdfLineFactor * 25.4 / 72
}

// ── 断行 ─────────────────────────────────────────────────────────────

// noBreakHead 是**不能出现在行首**的字符（中文"避头尾"规则的一半）。
//
// 只处理最常用的一批：句读与右包围标点。完整清单（含 GB/T 15834 的细分）
// 在这里没有收益 —— 排版器只需要保证"句号不会孤零零挂在行首"这个可见问题。
const noBreakHead = "，。、；：？！）】》」』”’…—～%,.;:?!)]}\"'"

// noBreakTail 是**不能出现在行尾**的字符（左包围标点）。
const noBreakTail = "（【《「『“‘([{\"'"

// wrapGlyphs 把一串字符按宽度断成若干行。
//
// 三条规则（按优先级）：
//  1. 显式换行（`\n`）一定断；
//  2. 优先断在**空格**处（西文单词不拆开）；
//  3. 无空格时按字符断（中文），并做避头尾修正：
//     · 断点处的字符是 `noBreakHead` → 把断点前移一位（把它带到下一行）；
//     · 行尾字符是 `noBreakTail` → 同样前移一位。
func (d *pdfDoc) wrapGlyphs(glyphs []pdfGlyph, size, maxW float64) [][]pdfGlyph {
	var lines [][]pdfGlyph
	start := 0
	for start < len(glyphs) {
		width := 0.0
		i := start
		lastSpace := -1
		for i < len(glyphs) {
			if glyphs[i].ch == '\n' {
				break
			}
			w := d.glyphWidth(glyphs[i], size)
			if width+w > maxW && i > start {
				break
			}
			width += w
			if glyphs[i].ch == ' ' {
				lastSpace = i
			}
			i++
		}
		// 断点修正：断点前若还有空格且当前不是"刚好到行末"，退到空格处。
		if i < len(glyphs) && glyphs[i].ch != '\n' && lastSpace >= start && lastSpace > start {
			i = lastSpace + 1
		}
		// 避头尾修正。
		if i < len(glyphs) && i > start && strings.ContainsRune(noBreakHead, glyphs[i].ch) {
			i--
		}
		if i > start && strings.ContainsRune(noBreakTail, glyphs[i-1].ch) {
			i--
		}
		if i <= start {
			// 单个字符就超过版心（极窄列 / 超大字号）：强行放一个字，
			// 否则外层循环会原地打转。
			i = start + 1
		}
		line := make([]pdfGlyph, i-start)
		copy(line, glyphs[start:i])
		lines = append(lines, line)
		start = i
		// 吃掉断点处的换行符（它本身不占一行）。
		if start < len(glyphs) && glyphs[start].ch == '\n' {
			start++
		}
	}
	if len(lines) == 0 {
		lines = [][]pdfGlyph{{}}
	}
	return lines
}

// ── 绘制 ─────────────────────────────────────────────────────────────

// drawLine 画一行字符：按样式分段输出，段内连续相同样式一次 Cell。
func (d *pdfDoc) drawLine(line []pdfGlyph, size, y, maxW float64, align pdfAlign) {
	if len(line) == 0 {
		return
	}
	total := 0.0
	for _, g := range line {
		total += d.glyphWidth(g, size)
	}
	x := pdfMarginL
	if align == pdfAlignCenter {
		x = pdfMarginL + (maxW-total)/2
	}
	h := lineHeight(size)
	for i := 0; i < len(line); {
		j := i + 1
		for j < len(line) && line[j].st == line[i].st {
			j++
		}
		seg := line[i:j]
		var b strings.Builder
		w := 0.0
		for _, g := range seg {
			b.WriteRune(g.ch)
			w += d.glyphWidth(g, size)
		}
		st := seg[0].st
		d.setFont(st, size)
		if st.fill {
			// 行内代码的浅底：比文字略高一点，左右各留 0.4mm。
			d.pdf.SetFillColor(d.codeBg[0], d.codeBg[1], d.codeBg[2])
			d.pdf.Rect(x-0.4, y-0.3, w+0.8, h*0.92, "F")
		}
		d.pdf.SetTextColor(st.color[0], st.color[1], st.color[2])
		d.pdf.SetXY(x, y)
		d.pdf.CellFormat(w, h, b.String(), "", 0, "L", false, 0, "")
		if st.link {
			d.pdf.SetDrawColor(st.color[0], st.color[1], st.color[2])
			d.pdf.SetLineWidth(0.15)
			d.pdf.Line(x, y+h*0.86, x+w, y+h*0.86)
		}
		x += w
		i = j
	}
	d.pdf.SetY(y + h)
}

// renderGlyphs 是"一段字符流"的通用绘制：先断行，再逐行画，必要时自动分页。
func (d *pdfDoc) renderGlyphs(glyphs []pdfGlyph, size float64, align pdfAlign) {
	maxW := pdfPageW - pdfMarginL - pdfMarginR
	lines := d.wrapGlyphs(glyphs, size, maxW)
	for _, line := range lines {
		h := lineHeight(size)
		if d.pdf.GetY()+h > 297-pdfMarginB {
			d.pdf.AddPage()
		}
		d.drawLine(line, size, d.pdf.GetY(), maxW, align)
	}
}

// textGlyphs 把一组行内片段摊平成字符流（换行符保留，断行时用）。
//
// 行内图片在这里降级为 `[图片] alt` 文字：块级的"独占一段的图片"由
// `block` 直接走 `image`（真嵌入），只有混在文字中间的图片才降级 ——
// 与 docx 的行为一致（不静默丢图，用户至少能看到"这里原本有一张图"）。
func textGlyphs(inls []inl, base pdfStyle) []pdfGlyph {
	var out []pdfGlyph
	appendRunes := func(s string, st pdfStyle) {
		for _, r := range s {
			out = append(out, pdfGlyph{ch: r, st: st})
		}
	}
	for _, v := range inls {
		st := base
		switch v.Kind {
		case inCode:
			st.mono = true
			st.fill = true
		case inLink:
			st.link = true
			st.color = [3]int{15, 98, 176}
		case inImage:
			appendRunes("[图片] "+orDefault(v.Text, v.URL), pdfStyle{color: [3]int{110, 104, 92}})
			continue
		}
		if v.Bold {
			st.bold = true
		}
		if v.Strike {
			st.color = [3]int{120, 114, 102}
		}
		appendRunes(v.Text, st)
	}
	return out
}

// block 渲染一个 Markdown 块。
func (d *pdfDoc) block(b mdBlock) {
	// 有序列表的序号是**顺序依赖**的：块级解析只给出"这是第几个列表项"之外的
	// 信息（`mdBlock` 不带序号），故由渲染层维护计数器，遇到非列表块即归零。
	if b.Kind != mdList {
		d.listSeq = 0
	}
	switch b.Kind {
	case mdHeading:
		d.heading(b)
	case mdPara:
		text := joinParagraphLines(b.Lines)
		if strings.TrimSpace(text) == "" {
			return
		}
		inls := parseInline(text)
		// 独占一段的图片：真嵌入，而不是当作文字里的一个记号。
		if len(inls) == 1 && inls[0].Kind == inImage {
			d.image(inls[0].URL, inls[0].Text)
			return
		}
		d.setFont(pdfStyle{}, pdfBodySize)
		d.ensureRoom(lineHeight(pdfBodySize) * 2)
		d.renderGlyphs(textGlyphs(inls, pdfStyle{color: d.textColor}), pdfBodySize, pdfAlignLeft)
		d.pdf.Ln(1.6)
	case mdQuote:
		d.quote(b.Lines)
	case mdCode:
		d.code(b.Lines)
	case mdList:
		d.listItem(b)
	case mdTable:
		d.table(b.Rows)
	case mdHR:
		d.pdf.Ln(1)
		d.ruleLine()
		d.pdf.Ln(2.4)
	}
}

// headingSpec 是标题的字号 / 前后留白。
//
// 不用"加粗"作为唯一区分手段：没有独立粗体字重的系统上，粗体是假粗 ——
// 字号与留白才是永远生效的层级信号。
var headingSpec = map[int]struct {
	size   float64
	before float64
	after  float64
}{
	1: {20, 5, 2.4},
	2: {16, 5, 2},
	3: {13.5, 4, 1.6},
	4: {12, 3.4, 1.4},
	5: {11, 3, 1.2},
	6: {10.5, 3, 1.2},
}

// heading 渲染标题。H1 强制换页（与 docx 的 Heading 1 行为对齐：
// 一级标题在长文里通常意味着"新的一章"）。
func (d *pdfDoc) heading(b mdBlock) {
	lvl := b.Level
	if lvl < 1 {
		lvl = 1
	}
	if lvl > 6 {
		lvl = 6
	}
	spec := headingSpec[lvl]
	if lvl == 1 && d.pdf.PageNo() > 1 {
		d.pdf.AddPage()
	}
	// 标题不要孤零零留在页底：至少要给它两行的高度。
	d.ensureRoom(spec.before + lineHeight(spec.size)*2)
	d.pdf.Ln(spec.before)
	text := strings.Join(b.Lines, " ")
	// 【第六十八轮】标题 = 书签。必须在**画字之前**记录 Y：fpdf 的
	// `/Dest` 用的是调用时游标，画完字游标已经跑到标题下方了。
	d.bookmark(text, lvl)
	st := pdfStyle{bold: true, color: d.textColor}
	d.renderGlyphs(textGlyphs(parseInline(text), st), spec.size, pdfAlignLeft)
	d.pdf.Ln(spec.after)
}

// bookmark 记一条 PDF 大纲（书签）。
//
// 为什么值得做：没有大纲的 PDF 在阅读器里只能靠翻页找章节 —— 这正是用户说的
// "没有带书签，效果和商业的文档类软件相差了点"。go-pdf/fpdf **本身支持**大纲
// （`Fpdf.Bookmark` + 写文件时自动生成 /Outlines 与 `/PageMode /UseOutlines`），
// 我们此前一次都没调用过，所以导出的 PDF 里一个书签都没有。这不是库的能力
// 边界，是我们的遗漏。
//
// 层级必须**逐级下降**：fpdf 的 `putbookmarks` 用 `lru[level-1]` 找父节点，
// 遇到"H1 之后直接 H3"这种跳级（正文里很常见）会取到错误的父节点，生成的树
// 要么把 H3 挂到别处，要么让 /First-/Last 链断掉。这里把层级钳到
// "最多比上一条深一层"，并强制首条为 0。
func (d *pdfDoc) bookmark(text string, lvl int) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	// 书签文字只是导航用的标签，过长会被阅读器截断，按 120 字收口。
	if r := []rune(text); len(r) > 120 {
		text = string(r[:120])
	}
	level := lvl - 1
	if level > d.bmLevel+1 {
		level = d.bmLevel + 1
	}
	if d.bmCount == 0 || level < 0 {
		level = 0
	}
	d.bmLevel = level
	d.bmCount++
	// y 传显式值而不是 -1：-1 取的是"当前游标"，而这个方法将来若被别处复用，
	// 显式取值能让调用点就近看清"书签落在哪一行"。
	d.pdf.Bookmark(text, level, d.pdf.GetY())
}

// ensureRoom 在剩余高度不足时换页。
func (d *pdfDoc) ensureRoom(need float64) {
	if d.pdf.GetY()+need > 297-pdfMarginB {
		d.pdf.AddPage()
	}
}

// quote 渲染引用块：左侧竖线 + 缩进 + 次要色。
func (d *pdfDoc) quote(lines []string) {
	text := strings.TrimSpace(strings.Join(lines, "\n"))
	if text == "" {
		return
	}
	indent := 4.0
	x := pdfMarginL
	st := pdfStyle{color: d.muted}
	glyphs := textGlyphs(parseInline(text), st)
	maxW := pdfPageW - pdfMarginL - pdfMarginR - indent
	rows := d.wrapGlyphs(glyphs, pdfBodySize, maxW)
	h := lineHeight(pdfBodySize)
	d.pdf.SetDrawColor(d.rule[0], d.rule[1], d.rule[2])
	d.pdf.SetLineWidth(0.8)
	// 先按整块高度判断能否放下，放不下就整块换页（半截引用比换页更难读）。
	// `startY` **必须在换页之后取**：换页会把 GetY() 打回上边距，取早了竖线就
	// 从上一页的行位置起画（跨页一条长斜线）。
	d.ensureRoom(float64(len(rows)) * h)
	startY := d.pdf.GetY()
	for _, line := range rows {
		d.drawLineAt(line, pdfBodySize, d.pdf.GetY(), x+indent)
	}
	d.pdf.Line(x+1.2, startY, x+1.2, d.pdf.GetY())
	d.pdf.SetY(d.pdf.GetY() + 1.6)
}

// drawLineAt 与 drawLine 相同，但起点可指定（引用块 / 列表缩进 / 表格单元格用）。
func (d *pdfDoc) drawLineAt(line []pdfGlyph, size, y, x0 float64) {
	if len(line) == 0 {
		d.pdf.SetY(y + lineHeight(size))
		return
	}
	h := lineHeight(size)
	x := x0
	for i := 0; i < len(line); {
		j := i + 1
		for j < len(line) && line[j].st == line[i].st {
			j++
		}
		seg := line[i:j]
		var b strings.Builder
		w := 0.0
		for _, g := range seg {
			b.WriteRune(g.ch)
			w += d.glyphWidth(g, size)
		}
		st := seg[0].st
		d.setFont(st, size)
		if st.fill {
			d.pdf.SetFillColor(d.codeBg[0], d.codeBg[1], d.codeBg[2])
			d.pdf.Rect(x-0.4, y-0.3, w+0.8, h*0.92, "F")
		}
		d.pdf.SetTextColor(st.color[0], st.color[1], st.color[2])
		d.pdf.SetXY(x, y)
		d.pdf.CellFormat(w, h, b.String(), "", 0, "L", false, 0, "")
		x += w
		i = j
	}
	d.pdf.SetY(y + h)
}

// code 渲染围栏代码块：浅底 + 等宽（退化时用同字体）+ 保留缩进 + 按宽度硬断。
func (d *pdfDoc) code(lines []string) {
	if len(lines) == 0 {
		return
	}
	size := pdfBodySize - 0.8
	pad := 2.4
	maxW := pdfPageW - pdfMarginL - pdfMarginR - pad*2
	var rows [][]pdfGlyph
	for _, raw := range lines {
		raw = strings.ReplaceAll(raw, "\t", "    ")
		glyphs := make([]pdfGlyph, 0, len(raw))
		for _, r := range raw {
			glyphs = append(glyphs, pdfGlyph{ch: r, st: pdfStyle{mono: true, color: d.textColor}})
		}
		rows = append(rows, d.wrapGlyphs(glyphs, size, maxW)...)
	}
	x := pdfMarginL
	boxW := pdfPageW - pdfMarginL - pdfMarginR
	for _, row := range rows {
		h := lineHeight(size)
		d.ensureRoom(h + pad)
		y := d.pdf.GetY()
		d.pdf.SetFillColor(d.codeBg[0], d.codeBg[1], d.codeBg[2])
		d.pdf.Rect(x, y-0.6, boxW, h, "F")
		d.drawLineAt(row, size, y, x+pad)
	}
	d.pdf.Ln(pad)
}

// listItem 渲染一个列表项（有序 / 无序，支持层级缩进）。
//
// 有序列表的序号由 `d.listSeq` 维护（`mdBlock` 不携带序号）；遇到无序项或
// 非列表块时归零 —— 见 `block` 开头的说明。
func (d *pdfDoc) listItem(b mdBlock) {
	depth := b.Level
	if depth < 0 {
		depth = 0
	}
	if depth > 8 {
		depth = 8
	}
	indent := 5.0 + float64(depth)*5.0
	size := pdfBodySize
	// 无序项的标记**画成矢量圆点**，不走文字。
	//
	// 起因（第六十五轮实测，tmp/sample65.pdf）：用 `•`（U+2022）时整列项目符号
	// 渲染成空心方框 —— 也就是 .notdef 缺字形。原因是嵌进 PDF 的 CJK 字体
	// （SimSun 系）里 U+2022 的字形不一定被 fpdf 的子集化正确收录，而这个
	// 字符一旦缺，用户看到的是"列表前面一串方框"，比没有标记更糟。
	// 换成任何一个文字符号都只是换一个"赌它有字形"的字符；画圆点则与字体无关。
	marker := ""
	if b.Ordered {
		d.listSeq++
		marker = strconv.Itoa(d.listSeq) + "."
	} else {
		d.listSeq = 0
	}
	text := ""
	if len(b.Lines) > 0 {
		text = strings.TrimSpace(strings.Join(b.Lines, " "))
	}
	lineH := lineHeight(size)
	var rows [][]pdfGlyph
	maxW := pdfPageW - pdfMarginL - pdfMarginR - indent
	if text != "" {
		rows = d.wrapGlyphs(textGlyphs(parseInline(text), pdfStyle{color: d.textColor}), size, maxW)
	} else {
		rows = [][]pdfGlyph{{}}
	}
	d.ensureRoom(float64(len(rows)) * lineH)
	y := d.pdf.GetY()
	// 标记单独占一格：混进正文会因为断行跑到行中间（与"序号跟正文同起一行"相反）。
	if marker != "" {
		d.setFont(pdfStyle{color: d.textColor}, size)
		d.pdf.SetTextColor(d.textColor[0], d.textColor[1], d.textColor[2])
		d.pdf.SetXY(pdfMarginL+indent-5.0, y)
		d.pdf.CellFormat(5.0, lineH, marker, "", 0, "R", false, 0, "")
	} else {
		// 圆点直径随字号走（0.9mm ≈ 10.5pt 正文的视觉重量，与 Apple Notes /
		// Bear 的列表圆点同量级），右对齐到与有序序号同一条视觉列。
		r := 0.75
		cx := pdfMarginL + indent - 2.2
		cy := y + lineH/2
		d.pdf.SetFillColor(d.textColor[0], d.textColor[1], d.textColor[2])
		d.pdf.Circle(cx, cy, r, "F")
	}
	for i, row := range rows {
		d.drawLineAt(row, size, y+float64(i)*lineH, pdfMarginL+indent)
	}
	d.pdf.SetY(y + float64(len(rows))*lineH + 0.6)
}

// table 渲染 GFM 表格：表头灰底、细网格、单元格内按宽度断行。
//
// 【第六十五轮】跨页时**重复表头**。起因是实测（tmp/sample65.pdf）：
// 一张三行的小表被分页切开后，第 2 页只剩两行数据、没有任何表头 —— 读者
// 拿到的是三列数字却不知道该列是什么。CSV/HTML 导入类工具与 Word 的
// 「标题行重复」是同一口径：表格只要跨页，续页第一件事就是重画表头。
func (d *pdfDoc) table(rows [][]string) {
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
	size := pdfBodySize - 0.5
	totalW := pdfPageW - pdfMarginL - pdfMarginR
	colW := totalW / float64(cols)
	padX := 1.6
	cellMax := colW - padX*2
	lineH := lineHeight(size)

	// layout 把一行文字断成"每列若干行"，并算出这一行的行高。
	layout := func(row []string, bold bool) (cells [][][]pdfGlyph, maxLines int) {
		cells = make([][][]pdfGlyph, cols)
		maxLines = 1
		for ci := 0; ci < cols; ci++ {
			text := ""
			if ci < len(row) {
				text = strings.TrimSpace(row[ci])
			}
			var glyphs []pdfGlyph
			for _, r := range text {
				glyphs = append(glyphs, pdfGlyph{ch: r, st: pdfStyle{bold: bold, color: d.textColor}})
			}
			cells[ci] = d.wrapGlyphs(glyphs, size, cellMax)
			if len(cells[ci]) > maxLines {
				maxLines = len(cells[ci])
			}
		}
		return cells, maxLines
	}

	// drawRow 在当前游标处画一整行（含网格），并把游标推到行下沿。
	drawRow := func(cells [][][]pdfGlyph, maxLines int, head bool) {
		rowH := float64(maxLines)*lineH + 1.4
		y := d.pdf.GetY()
		if head {
			d.pdf.SetFillColor(d.tableHead[0], d.tableHead[1], d.tableHead[2])
			d.pdf.Rect(pdfMarginL, y, totalW, rowH, "F")
		}
		d.pdf.SetDrawColor(d.rule[0], d.rule[1], d.rule[2])
		d.pdf.SetLineWidth(0.2)
		for ci := 0; ci < cols; ci++ {
			x := pdfMarginL + float64(ci)*colW
			d.pdf.Rect(x, y, colW, rowH, "D")
			for li, line := range cells[ci] {
				d.drawLineAt(line, size, y+0.7+float64(li)*lineH, x+padX)
			}
		}
		d.pdf.SetY(y + rowH)
	}

	var headCells [][][]pdfGlyph
	var headLines int
	// 先把每行断行算完（只算一次）：表头"不许单独留在页底"需要提前知道
	// **下一行**有多高，边算边画就拿不到这个数。
	type tblRow struct {
		cells [][][]pdfGlyph
		lines int
	}
	lay := make([]tblRow, len(rows))
	for ri, row := range rows {
		c, n := layout(row, ri == 0)
		lay[ri] = tblRow{cells: c, lines: n}
		if ri == 0 {
			headCells, headLines = c, n
		}
	}
	rowHOf := func(r tblRow) float64 { return float64(r.lines)*lineH + 1.4 }

	for ri := range lay {
		need := rowHOf(lay[ri])
		if ri == 0 && len(lay) > 1 {
			// 「表头与下一行同页」：否则会出现"页底孤零零一行表头、
			// 数据全在下一页"—— 那张表在读者眼里等于从中间开始。
			need += rowHOf(lay[1])
		}
		pageBefore := d.pdf.PageNo()
		d.ensureRoom(need)
		if d.pdf.PageNo() != pageBefore && ri > 0 {
			// 换了页：先把表头重画一遍，再画这一行。表头自己也占高度，
			// 若续页连"表头 + 一行"都放不下，下面这次 ensureRoom 会再翻一页。
			d.ensureRoom(rowHOf(tblRow{lines: headLines}))
			drawRow(headCells, headLines, true)
		}
		drawRow(lay[ri].cells, lay[ri].lines, ri == 0)
	}
	d.pdf.Ln(2.2)
}

// ── 图片 ─────────────────────────────────────────────────────────────

// image 把一张本地图片按版心宽等比嵌入。失败时降级为一行地址文字。
func (d *pdfDoc) image(url, alt string) {
	if d.opt.ResolveImage == nil {
		d.plainLine("[图片] " + orDefault(alt, url))
		return
	}
	path, ok := d.opt.ResolveImage(url)
	if !ok {
		d.plainLine("[图片缺失] " + orDefault(alt, url))
		return
	}
	ext := strings.ToLower(filepath.Ext(path))
	var imgType string
	switch ext {
	case ".png":
		imgType = "PNG"
	case ".jpg", ".jpeg":
		imgType = "JPG"
	case ".gif":
		imgType = "GIF"
	default:
		// fpdf 只认这几种；WebP / SVG 等降级为地址，不静默丢图。
		d.plainLine("[图片] " + orDefault(alt, url))
		return
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		d.plainLine("[图片缺失] " + orDefault(alt, url))
		return
	}
	d.imgSeq++
	name := "img" + strconv.Itoa(d.imgSeq)
	opt := fpdf.ImageOptions{ImageType: imgType, ReadDpi: true}
	info := d.pdf.RegisterImageOptionsReader(name, opt, bytes.NewReader(raw))
	if info == nil || d.pdf.Err() {
		// 注册失败时 fpdf 会把错误记进 Err()；清掉它以免整份文档报错，
		// 改以文字降级（一张图坏了不该让整篇笔记导不出）。
		d.pdf.ClearError()
		d.plainLine("[图片无法嵌入] " + orDefault(alt, url))
		return
	}
	maxW := pdfPageW - pdfMarginL - pdfMarginR
	w := info.Width()
	h := info.Height()
	if w <= 0 || h <= 0 {
		d.plainLine("[图片尺寸无效] " + orDefault(alt, url))
		return
	}
	// fpdf 的 Width/Height 单位是 pt，换算成 mm 后再等比缩放到版心宽。
	wMM := w * 25.4 / 72
	hMM := h * 25.4 / 72
	if wMM > maxW {
		hMM = hMM * maxW / wMM
		wMM = maxW
	}
	// 高度也不能超过一页可用高度，否则会被裁掉。
	if maxH := 297 - pdfMarginT - pdfMarginB; hMM > maxH {
		wMM = wMM * maxH / hMM
		hMM = maxH
	}
	d.ensureRoom(hMM + 2)
	d.pdf.ImageOptions(name, pdfMarginL+(maxW-wMM)/2, d.pdf.GetY(), wMM, hMM, false, opt, 0, "")
	d.pdf.SetY(d.pdf.GetY() + hMM + 2)
}

// plainLine 画一行次要色的小字（图片降级提示等）。
func (d *pdfDoc) plainLine(s string) {
	d.setFont(pdfStyle{}, pdfBodySize-1)
	d.pdf.SetTextColor(d.muted[0], d.muted[1], d.muted[2])
	d.ensureRoom(lineHeight(pdfBodySize) * 2)
	d.pdf.MultiCell(pdfPageW-pdfMarginL-pdfMarginR, lineHeight(pdfBodySize-1), s, "", "L", false)
	d.pdf.Ln(1)
}
