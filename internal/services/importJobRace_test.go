package services

// B1：导入任务副本读取的并发安全回归。
//
// 原实现只在 importJobs 查表时持读锁，随后的结构体 / 切片复制都在锁外，
// 与后台 run 的 setStatus / setProgress / warn 并发时会被 go test -race 命中。
// 本用例让写入侧持续改写、读取侧持续调用 GetImportJob，靠 -race 判定。

import (
	"sync"
	"testing"
)

func TestGetImportJobConcurrentSnapshot(t *testing.T) {
	job := &ImportJob{
		ID:       "imp-race-test",
		Status:   ImportQueued,
		Progress: ImportProgress{Phase: ImportQueued},
		doneCh:   make(chan struct{}),
	}
	importMu.Lock()
	importJobs[job.ID] = job
	importMu.Unlock()
	t.Cleanup(func() {
		importMu.Lock()
		delete(importJobs, job.ID)
		importMu.Unlock()
	})

	var wg sync.WaitGroup
	stop := make(chan struct{})

	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			job.setStatus(ImportImporting)
			job.setProgress(i, 1000)
			job.warn("并发告警")
			job.setStatus(ImportQueued)
		}
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 2000; i++ {
			cp, ae := GetImportJob(job.ID)
			if ae != nil {
				t.Errorf("任务存在时不应返回错误：%v", ae)
				return
			}
			if cp == nil || cp.ID != job.ID {
				t.Errorf("返回的副本不完整：%+v", cp)
				return
			}
			// 副本不得与内部对象共享 Warnings 底层数组。
			if len(cp.Warnings) > 0 {
				cp.Warnings[0] = "mutated"
			}
		}
		close(stop)
	}()

	wg.Wait()
}
