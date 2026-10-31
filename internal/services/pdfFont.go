package services

// PDF 导出的**字体供给**。
//
// 拆成单独一层的原因：PDF 里的中文必须**嵌入字形**（标准 14 字体只有西文，
// 用它渲染中文只会得到空白或乱码）。能嵌的字体只能来自运行环境 —— 把字体文件
// 塞进仓库不现实（思源/Noto 的简体中文单字重就 8–10 MB），所以这里做的是
// "在宿主上找一份可用的中文字体"，找不到时给出**可执行的**错误而不是默默出豆腐块。
//
// 支持两种文件形态：
//   - `.ttf` / `.otf`（TrueType 轮廓）：直接读；
//   - `.ttc`（字体集合，macOS / Linux 上中文几乎是这种）：取出其中第 0 个字体，
//     重组成独立 sfnt 再交给 PDF 库（`sfntFromCollection`）。
//
// 查找顺序：`GNOTE_PDF_FONT` → `{DATA_DIR}/fonts/*` → 各平台常见路径。
// 环境变量排第一，是为了让"系统字体都不合适"的用户有一条确定的出路。

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// pdfFontSet 是一次字体探测的结果。
type pdfFontSet struct {
	// Regular 是正文用的字体字节（TrueType 轮廓的 sfnt）。
	Regular []byte
	// Bold 是粗体字节，系统没有独立粗体时为 nil（此时标题靠字号与颜色区分）。
	Bold []byte
	// Source 是命中的文件路径，用于错误提示与日志。
	Source string
	// BoldSource 是粗体的来源路径（仅日志用，可为空）。
	BoldSource string
}

// pdfFontCache 按 DATA_DIR 缓存探测结果：一次探测要读 10 MB 级的文件，
// 而导出是低频操作 —— 不缓存会让每次导出都多花几十毫秒的 IO。
var pdfFontCache sync.Map // map[string]*pdfFontSet

// 常见中文字体路径，按"观感优先级"排列（黑体系在做 PDF 时比宋体更清晰）。
// 每一项都是**单文件**或可提取的 TTC；不存在的会直接跳过。
var (
	pdfFontCandidatesWindows = []string{
		`C:\Windows\Fonts\simhei.ttf`,  // 黑体
		`C:\Windows\Fonts\Deng.ttf`,    // 等线
		`C:\Windows\Fonts\simkai.ttf`,  // 楷体
		`C:\Windows\Fonts\simfang.ttf`, // 仿宋
		`C:\Windows\Fonts\msyh.ttc`,    // 微软雅黑（TTC）
		`C:\Windows\Fonts\simsun.ttc`,  // 宋体（TTC）
	}
	pdfFontCandidatesDarwin = []string{
		`/System/Library/Fonts/PingFang.ttc`,
		`/System/Library/Fonts/Supplemental/Songti.ttc`,
		`/System/Library/Fonts/Hiragino Sans GB.ttc`,
	}
	pdfFontCandidatesLinux = []string{
		`/usr/share/fonts/opentype/noto/NotoSansCJK-Regular.ttc`,
		`/usr/share/fonts/opentype/noto/NotoSerifCJK-Regular.ttc`,
		`/usr/share/fonts/truetype/noto/NotoSansCJK-Regular.ttc`,
		`/usr/share/fonts/noto-cjk/NotoSansCJK-Regular.ttc`,
		`/usr/share/fonts/truetype/wqy/wqy-zenhei.ttc`,
		`/usr/share/fonts/truetype/wqy/wqy-microhei.ttc`,
		`/usr/share/fonts/truetype/arphic/uming.ttc`,
	}
	// 粗体候选：只有独立字重才用得上；找不到就退回 Regular。
	pdfBoldCandidates = []string{
		`C:\Windows\Fonts\Dengb.ttf`,
		`C:\Windows\Fonts\msyhbd.ttc`,
		`/usr/share/fonts/opentype/noto/NotoSansCJK-Bold.ttc`,
	}
)

// LoadPDFFonts 探测并加载 PDF 用的中文字体。结果按 dataDir 缓存。
//
// 返回的 error 是**给用户看的**（handler 会原样放进 501 的 message）：
// 它要回答"为什么导不出 PDF"以及"该怎么办"，而不是只报一个 open: no such file。
func LoadPDFFonts(dataDir string) (*pdfFontSet, error) {
	if v, ok := pdfFontCache.Load(dataDir); ok {
		if f, ok := v.(*pdfFontSet); ok {
			return f, nil
		}
	}
	cands := pdfFontSearchOrder(dataDir)
	var regular []byte
	var source string
	for _, p := range cands {
		b, err := readFontFile(p)
		if err != nil || len(b) == 0 {
			continue
		}
		regular, source = b, p
		break
	}
	if len(regular) == 0 {
		return nil, &pdfFontMissingError{tried: cands}
	}
	set := &pdfFontSet{Regular: regular, Source: source}
	for _, p := range pdfBoldCandidates {
		b, err := readFontFile(p)
		if err != nil || len(b) == 0 {
			continue
		}
		set.Bold, set.BoldSource = b, p
		break
	}
	pdfFontCache.Store(dataDir, set)
	return set, nil
}

// pdfFontSearchOrder 汇总查找顺序：环境变量 → 数据目录 → 平台常见路径。
func pdfFontSearchOrder(dataDir string) []string {
	out := make([]string, 0, 16)
	if v := strings.TrimSpace(os.Getenv("GNOTE_PDF_FONT")); v != "" {
		out = append(out, v)
	}
	// `{DATA_DIR}/fonts` 下任意 ttf/otf/ttc：让用户可以"放一个文件就解决",
	// 不必记具体文件名。按名字排序保证同一目录下多次探测结果稳定。
	if dir := strings.TrimSpace(dataDir); dir != "" {
		fontDir := filepath.Join(dir, "fonts")
		if entries, err := os.ReadDir(fontDir); err == nil {
			var names []string
			for _, e := range entries {
				if e.IsDir() {
					continue
				}
				switch strings.ToLower(filepath.Ext(e.Name())) {
				case ".ttf", ".otf", ".ttc":
					names = append(names, e.Name())
				}
			}
			sort.Strings(names)
			for _, n := range names {
				out = append(out, filepath.Join(fontDir, n))
			}
		}
	}
	out = append(out, pdfFontCandidatesWindows...)
	out = append(out, pdfFontCandidatesDarwin...)
	out = append(out, pdfFontCandidatesLinux...)
	return out
}

// readFontFile 读取字体文件，TTC 会被展开成其中第一个字体的独立 sfnt。
func readFontFile(path string) ([]byte, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(raw) >= 4 && string(raw[:4]) == "ttcf" {
		return sfntFromCollection(raw, 0)
	}
	return raw, nil
}

// errNotCollection 表示传入的字节不是 TTC（调用方应原样使用）。
var errNotCollection = &pdfErr{msg: "不是 TTC 字体集合"}

type pdfErr struct{ msg string }

func (e *pdfErr) Error() string { return e.msg }

// sfntFromCollection 从 TTC（TrueType Collection）里取出第 index 个字体重组为独立 TTF。
//
// 结构（OpenType 规范）：
//
//	'TTCF' | version(4) | numFonts(4) | offset[numFonts](4 each) | ...
//
// 每个 offset 指向一个**标准 sfnt offset table**，但表目录里各表的 offset
// 是**相对整个 TTC 文件起点**的。所以不能整段截取，必须按表重新搬运并改写 offset。
//
// 只搬表数据本身：`head` 表里的校验和在本场景无人校验（PDF 解析器只读
// cmap / glyf / loca / hmtx / head / hhea / maxp），故不重算。
func sfntFromCollection(data []byte, index int) ([]byte, error) {
	if len(data) < 12 || string(data[:4]) != "ttcf" {
		return nil, errNotCollection
	}
	numFonts := binary.BigEndian.Uint32(data[8:12])
	if numFonts == 0 || uint32(index) >= numFonts {
		return nil, &pdfErr{msg: "TTC 里没有该序号的字体"}
	}
	headPos := 12 + 4*index
	if headPos+4 > len(data) {
		return nil, &pdfErr{msg: "TTC 头被截断"}
	}
	base := int(binary.BigEndian.Uint32(data[headPos : headPos+4]))
	if base < 0 || base+12 > len(data) {
		return nil, &pdfErr{msg: "TTC 内的字体偏移越界"}
	}
	numTables := int(binary.BigEndian.Uint16(data[base+4 : base+6]))
	if numTables <= 0 || base+12+16*numTables > len(data) {
		return nil, &pdfErr{msg: "TTC 内的表目录越界"}
	}

	out := make([]byte, 12+16*numTables, 12+16*numTables+len(data)/2)
	copy(out[:12], data[base:base+12])
	cursor := 12 + 16*numTables
	for i := 0; i < numTables; i++ {
		src := base + 12 + 16*i
		off := int(binary.BigEndian.Uint32(data[src+8 : src+12]))
		length := int(binary.BigEndian.Uint32(data[src+12 : src+16]))
		if off < 0 || length < 0 || off+length > len(data) {
			return nil, &pdfErr{msg: "TTC 内的表数据越界"}
		}
		dst := 12 + 16*i
		copy(out[dst:dst+4], data[src:src+4])     // tag
		copy(out[dst+4:dst+8], data[src+4:src+8]) // checkSum（不重算）
		binary.BigEndian.PutUint32(out[dst+8:dst+12], uint32(cursor))
		binary.BigEndian.PutUint32(out[dst+12:dst+16], uint32(length))
		out = append(out, data[off:off+length]...)
		cursor += length
		// 每张表按 4 字节对齐（规范要求，某些解析器会读对齐后的位置）。
		for len(out)%4 != 0 {
			out = append(out, 0)
			cursor++
		}
	}
	return out, nil
}

// pdfFontMissingError 在宿主上找不到任何中文字体时返回。
//
// 单独成类型的理由：handler 要用它区分"服务端没准备好"（501 + 可操作提示）
// 与"这篇笔记导不出来"（500）。把排查路径写进 message，用户照做即可。
type pdfFontMissingError struct{ tried []string }

func (e *pdfFontMissingError) Error() string {
	var b strings.Builder
	b.WriteString("服务器上没有可用的中文字体，无法生成 PDF。")
	b.WriteString("解决办法（任选一条）：① 把任意中文字体文件（.ttf/.otf/.ttc）放进数据目录下的 fonts/ 子目录；")
	b.WriteString("② 用环境变量 GNOTE_PDF_FONT 指定字体文件的绝对路径。")
	if len(e.tried) > 0 {
		b.WriteString("（已尝试：")
		b.WriteString(strings.Join(e.tried, "、"))
		b.WriteString("）")
	}
	return b.String()
}
