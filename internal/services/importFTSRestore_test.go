package services

// B2：导入失败（含 panic 出口）后 fts_enabled 必须回到 1。
// panic 本身由 StartImport 的 recover + run 的 defer 双保险覆盖；这里用
// 确定性的"畸形 ZIP"验证失败出口确实恢复开关，避免两次导入后全局 FTS 停摆。

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"notes/internal/db"
)

func TestFailedImportRestoresFTS(t *testing.T) {
	// 失败出口也会走到全量重建索引，避免污染同包其它用例。
	preserveIndexGlobals(t)

	ctx, d := newCoverTestDB(t)
	tempDir := t.TempDir()
	bad := filepath.Join(tempDir, "bad.zip")
	if err := os.WriteFile(bad, []byte("this is not a zip"), 0o600); err != nil {
		t.Fatalf("写畸形包失败：%v", err)
	}

	id, ae := StartImport(ctx, d, ImportParams{
		DataDir: t.TempDir(), TempDir: tempDir,
		Files: []ImportFileRef{{Name: "bad.zip", Path: bad}},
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
	var status string
	for time.Now().Before(deadline) {
		j, ae := GetImportJob(id)
		if ae != nil {
			t.Fatalf("读取任务失败：%v", ae)
		}
		if importTerminal(j.Status) {
			status = j.Status
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if status != ImportFailed {
		t.Fatalf("畸形包导入状态 = %q，期望 failed", status)
	}
	on, err := db.IsFTSEnabled(ctx, d)
	if err != nil {
		t.Fatalf("读取 fts_enabled 失败：%v", err)
	}
	if !on {
		t.Fatalf("导入失败后 fts_enabled 仍为 0（后续笔记将搜不到）")
	}
}
