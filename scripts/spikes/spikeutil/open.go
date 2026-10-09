// Package spikeutil 提供 M0 烟囱测试（2.5）共用的 SQLite 打开、PRAGMA 断言、
// 写事务封装与结果统计。
//
// 本文件是第八章 8.1 / 8.1.1 / 8.3 设计的直接实现，M1.1 阶段将整体迁入
// internal/db/connection.go，届时 scripts/spikes/ 作为一次性验证目录退出。
package spikeutil

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"

	"github.com/ncruces/go-sqlite3"
	"github.com/ncruces/go-sqlite3/driver"
	"github.com/ncruces/go-sqlite3/ext/fts5"
)

// PRAGMA 期望值。8.1.1 要求显式执行并断言；8.2 明确 synchronous 必须是 FULL
// （不是 NORMAL）——数据不丢失优先于写入性能，故与 8.2 保持一致。
const (
	wantJournalMode = "wal"
	wantForeignKeys = "1"
	// synchronous: SQLite 读回整型（2 = FULL），少数构建读回字符串，两者都接受。
	wantSynchronous       = "2"
	wantBusyTimeout       = "5000"
	wantWalAutoCheckpoint = "1000"
)

// pragmaStatements 是在 initConn 中显式执行的 PRAGMA 清单（8.1.1）。
// 一律不用 DSN 下划线参数：ncruces 与 mattn 的语义不同，照搬会静默失效。
var pragmaStatements = []string{
	"PRAGMA journal_mode = WAL",
	"PRAGMA foreign_keys = ON",
	"PRAGMA synchronous = FULL",
	"PRAGMA busy_timeout = 5000",
	"PRAGMA wal_autocheckpoint = 1000",
}

// InitConn 是 driver.Open 的 per-connection 初始化回调（8.1 的 initConn）。
//
// 它做两件事，且顺序不可换：
//  1. 注册 FTS5 扩展与 cjk_bigram 分词器——注册是连接级的，只在这里可靠（8.3）；
//  2. 显式执行 PRAGMA——DSN 参数不可依赖（8.1.1）。
func InitConn(c *sqlite3.Conn) error {
	if err := fts5.RegisterCustom(c, func(api *fts5.API) error {
		return api.CreateTokenizer(TokenizerName, func(arg []string) (fts5.Tokenizer, error) {
			return bigramTokenizer{}, nil
		})
	}); err != nil {
		return fmt.Errorf("fts5 扩展注册失败: %w", err)
	}
	return applyPragmasConn(c)
}

// InitConnNoTokenizer 是 InitConn 的对照版本：只执行 PRAGMA，不注册分词器。
//
// 用途：烟囱测试用它证明"分词器注册确实是连接级的"——缺了注册的同一条连接上
// MATCH 查询必然报 no such tokenizer，从而反证 InitConn 的注册路径有效。
func InitConnNoTokenizer(c *sqlite3.Conn) error {
	if err := fts5.Register(c); err != nil {
		return fmt.Errorf("fts5 扩展注册失败: %w", err)
	}
	return applyPragmasConn(c)
}

func applyPragmasConn(c *sqlite3.Conn) error {
	for _, st := range pragmaStatements {
		if err := c.Exec(st); err != nil {
			return fmt.Errorf("%s: %w", st, err)
		}
	}
	return nil
}

// OpenOne 打开一个单连接池（8.1 的 openOne），并在返回前完成连接级断言。
//
// 必须用 driver.Open(dsn, init) 而非 sql.Open("sqlite3", dsn)：后者的 connector
// init 回调为 nil，没有任何机制能在连接建立时注册分词器（8.1 / 8.3）。
func OpenOne(dbPath string) (*sql.DB, error) {
	return openWith(dbPath, InitConn)
}

// OpenOneNoTokenizer 用 InitConnNoTokenizer 打开单连接池，仅用于对照实验。
func OpenOneNoTokenizer(dbPath string) (*sql.DB, error) {
	return openWith(dbPath, InitConnNoTokenizer)
}

func openWith(dbPath string, init func(*sqlite3.Conn) error) (*sql.DB, error) {
	d, err := driver.Open(DSN(dbPath), init)
	if err != nil {
		return nil, err
	}
	d.SetMaxOpenConns(1)
	d.SetMaxIdleConns(1)
	d.SetConnMaxLifetime(0)
	if err := AssertPragmas(d); err != nil {
		_ = d.Close()
		return nil, err
	}
	return d, nil
}

// DSN 只给文件路径，不附加任何下划线参数（8.1.1）。
func DSN(dbPath string) string {
	return "file:" + filepath.ToSlash(dbPath)
}

// AssertPragmas 通过 *sql.DB 读回 PRAGMA 并断言（8.1.1 的 assertPragmas）。
//
// busy_timeout 必须断言：driver.Open 不传 init 回调时默认 60 s、传了之后默认 0，
// 两种都不是设计要求的 5 s，不断言则 8.1 的 503 DB_BUSY 整套设计会静默变质。
func AssertPragmas(d *sql.DB) error {
	checks := []struct {
		pragma string
		want   []string
	}{
		{"journal_mode", []string{wantJournalMode}},
		{"foreign_keys", []string{wantForeignKeys}},
		{"synchronous", []string{wantSynchronous, "FULL", "full"}},
		{"busy_timeout", []string{wantBusyTimeout}},
		{"wal_autocheckpoint", []string{wantWalAutoCheckpoint}},
	}
	for _, ck := range checks {
		got, err := Pragma(d, ck.pragma)
		if err != nil {
			return fmt.Errorf("读回 PRAGMA %s 失败: %w", ck.pragma, err)
		}
		ok := false
		for _, w := range ck.want {
			if got == w {
				ok = true
				break
			}
		}
		if !ok {
			return fmt.Errorf("PRAGMA %s = %q, want %v", ck.pragma, got, ck.want)
		}
	}
	return nil
}

// Pragma 读回单个 PRAGMA 的字符串表示。
func Pragma(d *sql.DB, name string) (string, error) {
	var v any
	if err := d.QueryRow("PRAGMA " + name).Scan(&v); err != nil {
		return "", err
	}
	return fmt.Sprint(v), nil
}

// WithWriteTx 在一个专用连接上执行 BEGIN IMMEDIATE 事务（8.1）。
//
// 三条强制约束：
//  1. fn 收到的是 *sql.Conn，内部所有语句必须用它，不得回头用 d；
//  2. 必须有 panic 保护——手动 BEGIN 后 database/sql 不感知事务，panic 不回滚
//     会让连接归还后事务悬挂，单连接池后续所有 SQL 全部卡死；
//  3. COMMIT 失败也必须显式 ROLLBACK。
func WithWriteTx(ctx context.Context, d *sql.DB, fn func(*sql.Conn) error) error {
	conn, err := d.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close() // 注册在先，故最后执行；panic 恢复的 defer 后注册、先执行

	if _, err = conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return err
	}

	defer func() {
		if p := recover(); p != nil {
			_, _ = conn.ExecContext(context.Background(), "ROLLBACK")
			panic(p) // 保留原始 panic
		}
	}()

	if err = fn(conn); err != nil {
		_, _ = conn.ExecContext(context.Background(), "ROLLBACK")
		return err
	}

	if _, cerr := conn.ExecContext(ctx, "COMMIT"); cerr != nil {
		_, _ = conn.ExecContext(context.Background(), "ROLLBACK")
		return cerr
	}
	return nil
}

// TempDB 建立一次性临时数据库目录，返回 dbPath 与清理函数。
func TempDB(prefix string) (string, func(), error) {
	dir, err := os.MkdirTemp("", prefix)
	if err != nil {
		return "", nil, err
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	return filepath.Join(dir, "notes.db"), cleanup, nil
}
