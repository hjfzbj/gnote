package services

// P11：导出正文按批读取，不把全部正文常驻内存。
//
// 用一个跨过 500 篇批次边界的语料，断言 ZIP 内 notes/<uid>.md 逐字节等于库内
// content、条目数与 NoteCount 一致 —— 这是导出链路最硬的口径（README:173）。

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"
	"testing"

	"notes/internal/db"
)

func TestWriteExportBatchesBodies(t *testing.T) {
	ctx := context.Background()
	st, err := db.OpenWithMigrations(ctx, t.TempDir())
	if err != nil {
		t.Fatalf("临时库启动失败：%v", err)
	}
	defer func() { _ = st.Close() }()
	d := st.DB

	const total = 505 // 跨过 500 篇批次边界
	ids := make([]int64, 0, total)
	want := make(map[string]string, total)
	for i := 0; i < total; i++ {
		body := fmt.Sprintf("第 %03d 篇正文\n\n- [ ] 任务 %03d\n", i, i)
		n, err := CreateNote(ctx, d, CreateNoteInput{
			Title: fmt.Sprintf("批量导出 %03d", i), Content: body,
		}, "2026-12-15T10:00:00Z")
		if err != nil {
			t.Fatalf("建第 %d 篇失败：%v", i, err)
		}
		ids = append(ids, n.ID)
		want[n.UID] = body
	}

	var buf bytes.Buffer
	res, err := WriteExportIDs(ctx, d, &buf, ExportParams{Mode: "archive"}, ids)
	if err != nil {
		t.Fatalf("导出失败：%v", err)
	}
	if res.NoteCount != total {
		t.Fatalf("NoteCount = %d，期望 %d", res.NoteCount, total)
	}

	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatalf("读取 ZIP 失败：%v", err)
	}
	seen := 0
	for _, f := range zr.File {
		if !strings.HasPrefix(f.Name, "notes/") {
			continue
		}
		uid := strings.TrimSuffix(strings.TrimPrefix(f.Name, "notes/"), ".md")
		rc, err := f.Open()
		if err != nil {
			t.Fatalf("打开 %s 失败：%v", f.Name, err)
		}
		got, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			t.Fatalf("读取 %s 失败：%v", f.Name, err)
		}
		if string(got) != want[uid] {
			t.Fatalf("%s 正文不等于库内 content\n got=%q\nwant=%q", f.Name, got, want[uid])
		}
		seen++
	}
	if seen != total {
		t.Fatalf("ZIP 内 notes 条目 = %d，期望 %d", seen, total)
	}
}
