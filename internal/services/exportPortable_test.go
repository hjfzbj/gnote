package services

// D5：portable 包只改链接 URL，代码块示例原样保留；README 说明该边界。

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"notes/internal/db"
)

func TestPortableExportKeepsCodeBlockAndDocumentsIt(t *testing.T) {
	ctx := context.Background()
	st, err := db.OpenWithMigrations(ctx, t.TempDir())
	if err != nil {
		t.Fatalf("临时库启动失败：%v", err)
	}
	defer func() { _ = st.Close() }()
	d := st.DB

	uid := fmt.Sprintf("d5portable%012d", 1) // 22 字符
	body := "![图](/api/attachments/" + uid + "/content)\n\n" +
		"```md\n示例 /api/attachments/" + uid + "/content\n```\n"
	n, err := CreateNote(ctx, d, CreateNoteInput{Title: "portable 边界", Content: body},
		"2026-12-15T10:00:00Z")
	if err != nil {
		t.Fatalf("建笔记失败：%v", err)
	}
	imgPath := filepath.Join(t.TempDir(), "img.png")
	if err := os.WriteFile(imgPath, []byte("fake-png"), 0o600); err != nil {
		t.Fatalf("写附件失败：%v", err)
	}
	if _, err := d.Exec(
		`INSERT INTO attachments(uid, note_id, filename, filepath, mime_type, size, sha256, created_at)
		 VALUES(?, ?, 'img.png', ?, 'image/png', 8, ?, ?)`,
		uid, n.ID, imgPath, uid, coverTestNow); err != nil {
		t.Fatalf("插入附件失败：%v", err)
	}

	var buf bytes.Buffer
	if _, err := WriteExportIDs(ctx, d, &buf, ExportParams{Mode: "portable"}, []int64{n.ID}); err != nil {
		t.Fatalf("portable 导出失败：%v", err)
	}
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatalf("读取 ZIP 失败：%v", err)
	}
	var noteBody, readme string
	for _, f := range zr.File {
		switch f.Name {
		case "notes/" + n.UID + ".md":
			rc, _ := f.Open()
			b, _ := io.ReadAll(rc)
			_ = rc.Close()
			noteBody = string(b)
		case "README.txt":
			rc, _ := f.Open()
			b, _ := io.ReadAll(rc)
			_ = rc.Close()
			readme = string(b)
		}
	}
	if !strings.Contains(noteBody, "../attachments/"+uid+".png") {
		t.Fatalf("链接未被改写为包内相对路径：\n%s", noteBody)
	}
	if !strings.Contains(noteBody, "示例 /api/attachments/"+uid+"/content") {
		t.Fatalf("代码块示例被误改：\n%s", noteBody)
	}
	if !strings.Contains(readme, "是示例文本，不是链接") {
		t.Fatalf("README 缺少示例文本说明：\n%s", readme)
	}
}
