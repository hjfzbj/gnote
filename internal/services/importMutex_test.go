package services

// B2：导入互斥与任务淘汰的回归。
//
// ① 已有非终态任务时，第二次 StartImport 必须返回 IMPORT_IN_PROGRESS（409）；
// ② trimImportJobs 只淘汰终态任务，绝不能让正在跑的任务被移出表。

import (
	"context"
	"fmt"
	"testing"

	"notes/internal/apierr"
)

func withCleanImportJobs(t *testing.T) {
	t.Helper()
	importMu.Lock()
	prevJobs, prevSeq := importJobs, importSeq
	importJobs = map[string]*ImportJob{}
	importSeq = 0
	importMu.Unlock()
	t.Cleanup(func() {
		importMu.Lock()
		importJobs, importSeq = prevJobs, prevSeq
		importMu.Unlock()
	})
}

func TestStartImportRejectsConcurrent(t *testing.T) {
	withCleanImportJobs(t)
	importMu.Lock()
	importJobs["imp-running"] = &ImportJob{
		ID: "imp-running", Status: ImportImporting, Progress: ImportProgress{Phase: ImportImporting},
	}
	importMu.Unlock()

	id, ae := StartImport(context.Background(), nil, ImportParams{})
	if ae == nil {
		t.Fatalf("已有导入在运行时仍启动了第二个任务：id=%q", id)
	}
	if ae.Code != apierr.ImportInProgress {
		t.Fatalf("错误码 = %q，期望 %q", ae.Code, apierr.ImportInProgress)
	}
	if ae.Status() != 409 {
		t.Fatalf("IMPORT_IN_PROGRESS 的 HTTP 状态 = %d，期望 409", ae.Status())
	}
}

func TestTrimImportJobsKeepsRunning(t *testing.T) {
	withCleanImportJobs(t)
	importMu.Lock()
	// 25 个任务：最旧的 10 个是终态，其余非终态（含 1 个最旧的运行中任务）。
	for i := 0; i < 25; i++ {
		st := ImportDone
		if i == 0 || i >= 15 {
			st = ImportImporting
		}
		id := fmt.Sprintf("imp-%d", i+1)
		importJobs[id] = &ImportJob{ID: id, Status: st, seq: int64(i + 1)}
	}
	trimImportJobs()
	if len(importJobs) > importJobKeep {
		t.Fatalf("淘汰后任务数 = %d，期望 ≤ %d", len(importJobs), importJobKeep)
	}
	if _, ok := importJobs["imp-1"]; !ok {
		t.Fatalf("非终态的最旧任务 imp-1 被错误淘汰（轮询会 404）")
	}
	if _, ok := importJobs["imp-15"]; !ok {
		t.Fatalf("非终态任务 imp-15 被错误淘汰")
	}
	importMu.Unlock()
}
