package services

// 附件上传的两条服务端判据（第六十八轮）。
//
// 起因是用户实测的一条反问："我重新上传同样的封面图片，附件里会存两次。请问这对吗？"
// 不对。但病根不在封面，而在上传本身：旧的 sha256 去重只复用了**磁盘文件**
// （`filepath`），数据库照样每次 INSERT 一行 —— 于是附件列表里两条一模一样的
// 记录、占用统计算两遍、删掉其中一条另一条变成"文件还在但行没了"的孤儿。
//
// 另一条是"图片上传没有尺寸要求吗"：50 MB 的 PNG 可以声明 30000×30000，
// 解码要几 GB 内存。服务端必须先看头部再决定收不收。

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"notes/internal/apierr"
)

// tinyPNG 返回一张真的 1×1 PNG（走标准库编码器，不是伪造头部）。
func tinyPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	img.Set(0, 0, color.RGBA{R: 200, G: 60, B: 40, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("生成测试 PNG 失败：%v", err)
	}
	return buf.Bytes()
}

// hugePNGHeader 造一个"声明 20000×20000、实际只有 33 字节"的 PNG 头部。
//
// 这正是解压炸弹的形态：压缩率极高的小文件，解码后是一张 3.6 GB 的位图。
// 必须带正确的 CRC —— Go 的 png 解码器会校验 IHDR 的 CRC，CRC 错的样本会被
// 当成"读不出尺寸"从而**放行**，那样这条判据就成了假绿。
func hugePNGHeader(t *testing.T, w, h uint32) []byte {
	t.Helper()
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:4], w)
	binary.BigEndian.PutUint32(ihdr[4:8], h)
	ihdr[8] = 8 // bit depth
	ihdr[9] = 2 // color type: truecolor
	ihdr[10] = 0
	ihdr[11] = 0
	ihdr[12] = 0

	out := make([]byte, 0, 33)
	out = append(out, 0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a)
	var ln [4]byte
	binary.BigEndian.PutUint32(ln[:], uint32(len(ihdr)))
	out = append(out, ln[:]...)
	chunk := append([]byte("IHDR"), ihdr...)
	out = append(out, chunk...)
	binary.BigEndian.PutUint32(ln[:], crc32.ChecksumIEEE(chunk))
	out = append(out, ln[:]...)
	return out
}

// countFiles 数 uploads 目录下的真实文件数（不含 .part 半成品）。
func countFiles(t *testing.T, dataDir string) int {
	t.Helper()
	n := 0
	root := filepath.Join(dataDir, "uploads")
	_ = filepath.Walk(root, func(_ string, info os.FileInfo, err error) error {
		if err != nil || info == nil || info.IsDir() {
			return nil
		}
		if !strings.HasSuffix(info.Name(), ".part") {
			n++
		}
		return nil
	})
	return n
}

// countAttachmentRows 数某篇笔记名下的附件行数。
func countAttachmentRows(t *testing.T, d *sql.DB, noteUID string) int {
	t.Helper()
	var n int
	if err := d.QueryRow(
		`SELECT count(*) FROM attachments a JOIN notes n ON n.id = a.note_id WHERE n.uid = ?`,
		noteUID).Scan(&n); err != nil {
		t.Fatalf("统计附件行失败：%v", err)
	}
	return n
}

func uploadOnce(ctx context.Context, d *sql.DB, dataDir, noteUID, filename string, body []byte) (*Attachment, error) {
	return Upload(ctx, d, UploadParams{
		DataDir:  dataDir,
		NoteUID:  noteUID,
		Filename: filename,
		Src:      bytes.NewReader(body),
		SizeHint: int64(len(body)),
		Now:      coverTestNow,
	})
}

// TestUploadDedupesSameNoteSameContent 是"重传同一张图存了两次"的正解：
// 同一篇笔记里同内容的上传必须回同一行、同一 uid、只有一份物理文件。
func TestUploadDedupesSameNoteSameContent(t *testing.T) {
	ctx, d := newCoverTestDB(t)
	dataDir := t.TempDir()
	const noteUID = "noteUploadDedup00000001"
	seedNote(t, d, noteUID, "", "{}")

	body := tinyPNG(t)
	first, err := uploadOnce(ctx, d, dataDir, noteUID, "封面.png", body)
	if err != nil {
		t.Fatalf("首次上传失败：%v", err)
	}
	second, err := uploadOnce(ctx, d, dataDir, noteUID, "封面.png", body)
	if err != nil {
		t.Fatalf("二次上传失败：%v", err)
	}

	if first.UID != second.UID {
		t.Fatalf("同一篇里同内容的上传产生了两个 uid：%q / %q", first.UID, second.UID)
	}
	if got := countAttachmentRows(t, d, noteUID); got != 1 {
		t.Fatalf("附件行数为 %d，期望 1（同内容不该新增行）", got)
	}
	if got := countFiles(t, dataDir); got != 1 {
		t.Fatalf("磁盘上有 %d 个文件，期望 1", got)
	}
}

// TestUploadSameContentDifferentNotesSharesFile 钉住去重范围：**只限同一篇笔记**。
//
// 不同笔记里各放一张一样的图，必须各有一行（note_id 只有一个，共享行会让
// "删掉 A 篇的附件"连带把 B 篇的图弄坏），但物理文件可以共享。
func TestUploadSameContentDifferentNotesSharesFile(t *testing.T) {
	ctx, d := newCoverTestDB(t)
	dataDir := t.TempDir()
	const noteA, noteB = "noteUploadShareA0000001", "noteUploadShareB0000001"
	seedNote(t, d, noteA, "", "{}")
	seedNote(t, d, noteB, "", "{}")

	body := tinyPNG(t)
	a, err := uploadOnce(ctx, d, dataDir, noteA, "a.png", body)
	if err != nil {
		t.Fatalf("A 上传失败：%v", err)
	}
	b, err := uploadOnce(ctx, d, dataDir, noteB, "b.png", body)
	if err != nil {
		t.Fatalf("B 上传失败：%v", err)
	}

	if a.UID == b.UID {
		t.Fatalf("跨笔记复用同一行会破坏引用关系：两篇笔记拿到同一个 uid %q", a.UID)
	}
	if countAttachmentRows(t, d, noteA) != 1 || countAttachmentRows(t, d, noteB) != 1 {
		t.Fatal("两篇笔记应各有一行附件")
	}
	if got := countFiles(t, dataDir); got != 1 {
		t.Fatalf("同内容的物理文件应复用，实际磁盘上有 %d 个文件", got)
	}
}

// TestUploadRejectsOversizedImage 解压炸弹必须在落库**之前**被拦下：
// 库里不留行、磁盘上不留文件。
func TestUploadRejectsOversizedImage(t *testing.T) {
	ctx, d := newCoverTestDB(t)
	dataDir := t.TempDir()
	const noteUID = "noteUploadBomb000000001"
	seedNote(t, d, noteUID, "", "{}")

	body := hugePNGHeader(t, 20000, 20000)
	_, err := uploadOnce(ctx, d, dataDir, noteUID, "bomb.png", body)
	if err == nil {
		t.Fatal("声明 20000×20000 的图片应当被拒绝")
	}
	e, ok := err.(*apierr.Error)
	if !ok || e.Code != apierr.InvalidArgument {
		t.Fatalf("期望 InvalidArgument，实际 %v", err)
	}
	// 报错信息要带上具体尺寸：只说"图片过大"用户不知道该缩小到多少。
	if !strings.Contains(e.Message, "20000") || !strings.Contains(e.Message, "12000") {
		t.Fatalf("错误信息缺少尺寸口径：%q", e.Message)
	}
	if got := countAttachmentRows(t, d, noteUID); got != 0 {
		t.Fatalf("被拒绝的上传留下了 %d 行附件", got)
	}
	if got := countFiles(t, dataDir); got != 0 {
		t.Fatalf("被拒绝的上传在磁盘上留下了 %d 个文件", got)
	}
}

// TestUploadAcceptsImageAtLimit 边界：正好等于上限要放行（判据是 `>` 而不是 `>=`）。
func TestUploadAcceptsImageAtLimit(t *testing.T) {
	ctx, d := newCoverTestDB(t)
	dataDir := t.TempDir()
	const noteUID = "noteUploadLimit000000001"
	seedNote(t, d, noteUID, "", "{}")

	body := hugePNGHeader(t, MaxImageSide, MaxImageSide)
	if _, err := uploadOnce(ctx, d, dataDir, noteUID, "edge.png", body); err != nil {
		t.Fatalf("单边恰好 %d 像素的图片应当被接受：%v", MaxImageSide, err)
	}
}
