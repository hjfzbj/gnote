// Command concurrency 验证 2.5 的 P0 赌注「WASM SQLite 跨池并发语义」（8.1）。
//
// 8.1 的整套并发设计（503 DB_BUSY、导入期间主池仍可读、双池 BEGIN IMMEDIATE）
// 全建立在"两个池实例之间锁协调正确"这个前提上，是本项目的第一块多米诺骨牌。
// 实测四项：
//
//	① 主池持写事务时任务池读不被阻塞；
//	② 双池同时写时后者等待而非报错，busy_timeout=5000 真实生效；
//	③ 长事务（模拟导入的分片写入）期间主池短写不被饿死（9.6：除 FTS 重建外 < 1 s）；
//	④ checkpoint 正常、WAL 不无限增长。
//
// 判据：四项全部符合，且不出现 SQLITE_BUSY 静默穿透为业务错误。
package main

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"notes/scripts/spikes/spikeutil"
)

func main() {
	os.Exit(run())
}

const (
	holdFor = 1500 * time.Millisecond // ① ② 中主池 / 任务池持写锁的时长
)

func run() int {
	c := spikeutil.NewChecker("2.5/WASM-cross-pool")

	dbPath, cleanup, err := spikeutil.TempDB("notes-spike-concurrency-")
	if err != nil {
		fmt.Println("无法创建临时目录:", err)
		return 1
	}
	defer cleanup()

	ctx := context.Background()

	db, err := spikeutil.OpenOne(dbPath)
	if err != nil {
		c.Check("打开主池", false, err.Error())
		return c.ExitCode()
	}
	defer db.Close()

	if err := spikeutil.ApplyMinimalSchema(ctx, db); err != nil {
		c.Check("建立最小模式", false, err.Error())
		return c.ExitCode()
	}

	taskDB, err := spikeutil.OpenOne(dbPath)
	if err != nil {
		c.Check("打开任务池", false, err.Error())
		return c.ExitCode()
	}
	defer taskDB.Close()

	var busyErrs []string
	note := func(err error) {
		if err != nil && strings.Contains(strings.ToLower(err.Error()), "busy") {
			busyErrs = append(busyErrs, err.Error())
		}
	}

	// ---------- ① 主池持写事务时任务池读不被阻塞 ----------
	{
		conn, err := db.Conn(ctx)
		if err != nil {
			c.Check("① 取主池连接", false, err.Error())
			return c.ExitCode()
		}
		if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
			c.Check("① 主池 BEGIN IMMEDIATE", false, err.Error())
			conn.Close()
			return c.ExitCode()
		}
		if _, err := conn.ExecContext(ctx, `INSERT INTO notes(uid,title,content) VALUES('u-1','a','b')`); err != nil {
			c.Check("① 主池写入", false, err.Error())
		}

		type readResult struct {
			n   int
			dur time.Duration
			err error
		}
		ch := make(chan readResult, 1)
		go func() {
			t0 := time.Now()
			var n int
			err := taskDB.QueryRow(`SELECT count(*) FROM notes`).Scan(&n)
			ch <- readResult{n: n, dur: time.Since(t0), err: err}
		}()

		time.Sleep(holdFor)
		if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
			c.Check("① 主池 COMMIT", false, err.Error())
		}
		conn.Close()

		r := <-ch
		note(r.err)
		// n 应为 0：主池那一行尚未提交，任务池读到的是 WAL 快照（未开 read uncommitted）。
		// 判据只看"有没有被阻塞"——耗时远小于持锁时长即证明 WAL 下读不阻塞写。
		c.Check("① 主池持写事务时任务池读不被阻塞",
			r.err == nil && r.n == 0 && r.dur < 500*time.Millisecond,
			fmt.Sprintf("读到 %d 行（未提交，应为 0）、耗时 %v、err=%v（阈值 < 500ms，持锁 %v）",
				r.n, r.dur, r.err, holdFor))
	}

	// ---------- ② 双池同时写：后者等待而非报错 ----------
	{
		taskDone := make(chan error, 1)
		go func() {
			taskDone <- spikeutil.WithWriteTx(ctx, taskDB, func(conn *sql.Conn) error {
				if _, err := conn.ExecContext(ctx, `INSERT INTO notes(uid,title,content) VALUES('u-2','a','b')`); err != nil {
					return err
				}
				time.Sleep(holdFor)
				return nil
			})
		}()

		time.Sleep(200 * time.Millisecond) // 确保任务池已先取到写锁

		t0 := time.Now()
		err := spikeutil.WithWriteTx(ctx, db, func(conn *sql.Conn) error {
			_, err := conn.ExecContext(ctx, `INSERT INTO notes(uid,title,content) VALUES('u-3','a','b')`)
			return err
		})
		elapsed := time.Since(t0)
		note(err)

		c.Check("② 双池同时写：主池等待后成功（未报 SQLITE_BUSY）", err == nil, fmt.Sprint(err))
		c.Check("② busy_timeout=5000 真实生效（确实等待而非立即返回）",
			elapsed > 500*time.Millisecond && elapsed < 5*time.Second,
			fmt.Sprintf("主池写等待 %v，期望落在 0.5s~5s 之间（证明等待了任务池释放锁）", elapsed))

		if err := <-taskDone; err != nil {
			c.Check("② 任务池写事务", false, err.Error())
		}
	}

	// ---------- ③ 长事务期间主池短写不被饿死 ----------
	{
		stop := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(1)
		go func() { // 任务池：模拟导入的分片写入（每批一个短事务，8.1 规定每 200 篇提交一次）
			defer wg.Done()
			for i := 0; ; i++ {
				select {
				case <-stop:
					return
				default:
				}
				err := spikeutil.WithWriteTx(ctx, taskDB, func(conn *sql.Conn) error {
					for k := 0; k < 20; k++ {
						if _, err := conn.ExecContext(ctx,
							`INSERT INTO notes(uid,title,content) VALUES(?,?,?)`,
							fmt.Sprintf("u-t-%d-%d", i, k), "t", strings.Repeat("x", 512)); err != nil {
							return err
						}
					}
					return nil
				})
				note(err)
				time.Sleep(20 * time.Millisecond)
			}
		}()

		var maxLatency time.Duration
		for i := 0; i < 20; i++ {
			t0 := time.Now()
			err := spikeutil.WithWriteTx(ctx, db, func(conn *sql.Conn) error {
				_, err := conn.ExecContext(ctx, `INSERT INTO notes(uid,title,content) VALUES(?,?,?)`,
					fmt.Sprintf("u-m-%d", i), "m", "m")
				return err
			})
			note(err)
			if err != nil {
				c.Check("③ 主池短写", false, err.Error())
				break
			}
			if d := time.Since(t0); d > maxLatency {
				maxLatency = d
			}
			time.Sleep(50 * time.Millisecond)
		}
		close(stop)
		wg.Wait()

		c.Check("③ 长事务期间主池短写不被饿死（9.6：< 1 s）",
			maxLatency < time.Second, fmt.Sprintf("主池短写最大耗时 %v", maxLatency))
	}

	// ---------- ④ checkpoint 正常、WAL 不无限增长 ----------
	{
		walPath := dbPath + "-wal"
		before := fileSize(walPath)

		var ckRes [3]int
		row := db.QueryRow(`PRAGMA wal_checkpoint(TRUNCATE)`)
		if err := row.Scan(&ckRes[0], &ckRes[1], &ckRes[2]); err != nil {
			c.Check("④ wal_checkpoint(TRUNCATE)", false, err.Error())
		} else {
			after := fileSize(walPath)
			c.Check("④ checkpoint 成功（返回 0）", ckRes[0] == 0,
				fmt.Sprintf("busy=%d log=%d checkpointed=%d", ckRes[0], ckRes[1], ckRes[2]))
			c.Check("④ WAL 被截断，不无限增长", after <= 1<<20,
				fmt.Sprintf("checkpoint 前 %d 字节 → 后 %d 字节（阈值 1 MiB）", before, after))
		}
	}

	c.Check("全程无 SQLITE_BUSY 穿透为业务错误", len(busyErrs) == 0, strings.Join(busyErrs, "; "))

	return c.ExitCode()
}

func fileSize(path string) int64 {
	st, err := os.Stat(path)
	if err != nil {
		return -1
	}
	return st.Size()
}
