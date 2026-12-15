package handlers

// D6：单篇 DOCX/PDF 的图片入口只认服务端登记为 png/jpeg/gif 的附件。

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"notes/internal/db"
)

func TestResolveEmbeddableImageNarrowsByRegisteredMIME(t *testing.T) {
	ctx := context.Background()
	st, err := db.OpenWithMigrations(ctx, t.TempDir())
	if err != nil {
		t.Fatalf("临时库启动失败：%v", err)
	}
	defer func() { _ = st.Close() }()
	d := st.DB
	h := NewExportHandler(d, t.TempDir())

	writeFile := func(name string) string {
		p := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(p, []byte("not-a-real-image"), 0o600); err != nil {
			t.Fatalf("写临时文件失败：%v", err)
		}
		return p
	}
	insert := func(uid, path, mime string) {
		if _, err := d.Exec(
			`INSERT INTO attachments(uid, note_id, filename, filepath, mime_type, size, sha256, created_at)
			 VALUES(?, NULL, ?, ?, ?, 1, ?, ?)`,
			uid, "x", path, mime, uid, "2026-12-15T10:00:00Z"); err != nil {
			t.Fatalf("插入附件失败：%v", err)
		}
	}
	u := func(n int) string { return "d6img" + string(rune('a'+n)) + "0000000000000000" }

	pngUID, octetUID, webpUID, missingUID := u(0), u(1), u(2), u(3)
	insert(pngUID, writeFile("a.png"), "image/png")
	insert(octetUID, writeFile("b.png"), "application/octet-stream")
	insert(webpUID, writeFile("c.webp"), "image/webp")
	insert(missingUID, filepath.Join(t.TempDir(), "nope.png"), "image/png")

	cases := []struct {
		name string
		uid  string
		want bool
	}{
		{"png 正常嵌入", pngUID, true},
		{"octet-stream 但内容像 PNG → 不嵌入", octetUID, false},
		{"webp 走降级文案", webpUID, false},
		{"文件缺失 → 降级", missingUID, false},
	}
	for _, tc := range cases {
		path, ok := h.resolveEmbeddableImage(ctx, "/api/attachments/"+tc.uid+"/content")
		if ok != tc.want {
			t.Fatalf("%s：ok=%v，期望 %v（path=%q）", tc.name, ok, tc.want, path)
		}
	}
}
