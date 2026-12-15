package services

// B10 端到端：一次导入里两张"前 64 字符完全相同"的 PNG data URI，
// 必须各自落一行 attachments、正文两条链接都可用，且失败清单为空。

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func pngDataURI(t *testing.T, c color.Color) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 100, 100))
	for y := 0; y < 100; y++ {
		for x := 0; x < 100; x++ {
			img.Set(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("编码 PNG 失败：%v", err)
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
}

func TestImportSimilarDataURIsKeepsBothImages(t *testing.T) {
	// 成功导入会触发全量重建索引，避免污染同包其它用例。
	preserveIndexGlobals(t)

	a := pngDataURI(t, color.RGBA{R: 255, A: 255})
	b := pngDataURI(t, color.RGBA{B: 255, A: 255})
	if len(a) < 64 || len(b) < 64 || a[:64] != b[:64] {
		t.Fatalf("前置条件不成立：两张 PNG 的 data URI 前 64 字符应相同")
	}

	md := "# 相似图片\n\n![红](" + a + ")\n\n![蓝](" + b + ")\n"
	zipBytes := buildZip(t, map[string]string{"notes/相似图片.md": md})

	ctx := context.Background()
	_, d := newCoverTestDB(t)
	dataDir := t.TempDir()
	tempDir := t.TempDir()
	zipPath := filepath.Join(tempDir, "upload.zip")
	if err := os.WriteFile(zipPath, zipBytes, 0o600); err != nil {
		t.Fatalf("写上传包失败：%v", err)
	}

	id, ae := StartImport(ctx, d, ImportParams{
		DataDir: dataDir, TempDir: tempDir, AssetPolicy: "import",
		Files: []ImportFileRef{{Name: "upload.zip", Path: zipPath}},
	})
	if ae != nil {
		t.Fatalf("启动导入失败：%v", ae)
	}
	t.Cleanup(func() {
		importMu.Lock()
		delete(importJobs, id)
		importMu.Unlock()
	})

	deadline := time.Now().Add(10 * time.Second)
	var job *ImportJob
	for time.Now().Before(deadline) {
		j, ae := GetImportJob(id)
		if ae != nil {
			t.Fatalf("读取任务失败：%v", ae)
		}
		if importTerminal(j.Status) {
			job = j
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if job == nil {
		t.Fatalf("导入任务未在超时内结束")
	}
	if job.Status != ImportDone {
		t.Fatalf("导入状态 = %s，错误 = %s", job.Status, job.Error)
	}

	var atts int
	if err := d.QueryRow(`SELECT COUNT(*) FROM attachments`).Scan(&atts); err != nil {
		t.Fatalf("统计附件失败：%v", err)
	}
	if atts != 2 {
		t.Fatalf("附件行 = %d，期望 2（去重键碰撞导致丢图）", atts)
	}

	var content, uid string
	if err := d.QueryRow(`SELECT uid, content FROM notes WHERE deleted_at IS NULL LIMIT 1`).
		Scan(&uid, &content); err != nil {
		t.Fatalf("读取导入笔记失败：%v", err)
	}
	if strings.Contains(content, "data:image") {
		t.Fatalf("正文仍保留 data URI（未改写）：%s", content)
	}
	if n := strings.Count(content, "/api/attachments/"); n != 2 {
		t.Fatalf("正文附件链接 = %d 处，期望 2：%s", n, content)
	}
	if len(job.Assets.Failed) != 0 {
		t.Fatalf("失败清单应为空，实际 %+v", job.Assets.Failed)
	}

	rows, err := d.Query(`SELECT filepath FROM attachments ORDER BY id`)
	if err != nil {
		t.Fatalf("读取附件路径失败：%v", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			t.Fatalf("扫描附件路径失败：%v", err)
		}
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("附件文件不可读：%s（%v）", p, err)
		}
	}
	if uid == "" {
		t.Fatalf("导入笔记 uid 为空")
	}
}
