// Package db 负责 SQLite 的打开、PRAGMA 断言（8.1 / 8.1.1）、写事务封装（8.1）
// 与迁移管理（8.4）。HTTP 层与 service 层一律通过本包取到连接池，不自行打开数据库。
package db

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"

	"github.com/ncruces/go-sqlite3"
	"github.com/ncruces/go-sqlite3/driver"

	"notes/internal/db/bigram"
)

// pragmaStatements 是在 initConn 中显式执行的 PRAGMA 清单（8.1.1）。
//
// 一律不用 DSN 下划线参数：ncruces 与 mattn 的参数语义不同，照搬会静默失效。
//
// synchronous = FULL 按 8.2 的要求取值（**不是** 8.1.1 示例里写的 NORMAL）：
// 8.2 明确"数据不丢失是本项目的第一优先级"，NORMAL 在 WAL 下提交时不 fsync，
// 断电会丢掉最近若干已返回 200 的保存。此处以 8.2 为准。
var pragmaStatements = []string{
	"PRAGMA journal_mode = WAL",
	"PRAGMA foreign_keys = ON",
	"PRAGMA synchronous = FULL",
	"PRAGMA busy_timeout = 5000",
	"PRAGMA wal_autocheckpoint = 1000",
}

// PRAGMA 期望值（8.1.1 的 assertPragmas）。
const (
	wantJournalMode       = "wal"
	wantSynchronous       = "2" // SQLite 对 synchronous 读回整型，2 = FULL
	wantForeignKeys       = "1"
	wantBusyTimeout       = "5000"
	wantWalAutoCheckpoint = "1000"
)

// Store 持有 8.1 要求的两个连接池。
//
// 两者各自单连接，**写操作天然串行**，因此池内永不出现 SQLITE_BUSY（无需重试），
// 这也让"分词器注册"（连接级，8.3）变成一次性、可断言的事情。
type Store struct {
	DB     *sql.DB // 主池：HTTP 请求
	TaskDB *sql.DB // 任务池：导入 / 备份 / 清理 / FTS 重建 / 版本裁剪（8.1 后台任务清单）
}

// Close 关闭两个池。
//
// 两个都必须关：8.2 明确"漏掉任务池会丢事务"——Close 会触发最后的 checkpoint。
func (s *Store) Close() error {
	firstErr := s.TaskDB.Close()
	if err := s.DB.Close(); err != nil && firstErr == nil {
		firstErr = err
	}
	return firstErr
}

// Open 打开数据目录下的 notes.db 并返回双池（8.1）。
//
// 注意：本函数**不执行迁移**。带迁移的完整启动入口见 OpenWithMigrations（8.4）。
func Open(dbPath string) (*Store, error) {
	dsn := DSN(dbPath)
	mainDB, err := openOne(dsn)
	if err != nil {
		return nil, fmt.Errorf("主池打开失败: %w", err)
	}
	taskDB, err := openOne(dsn)
	if err != nil {
		_ = mainDB.Close()
		return nil, fmt.Errorf("任务池打开失败: %w", err)
	}
	return &Store{DB: mainDB, TaskDB: taskDB}, nil
}

// DSN 只给文件路径，不附加任何下划线参数（8.1.1）。
func DSN(dbPath string) string {
	return "file:" + filepath.ToSlash(dbPath)
}

// initConn 是 driver.Open 的 per-connection 初始化回调（8.1 的 initConn）。
//
// 它做两件事，且顺序不可换：
//  1. 注册 FTS5 扩展与 cjk_bigram 分词器——注册是连接级的，只在这里可靠（8.3）；
//  2. 显式执行 PRAGMA——DSN 参数不可依赖（8.1.1）。
func initConn(c *sqlite3.Conn) error {
	if err := bigram.Register(c); err != nil {
		return err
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

// openOne 打开一个单连接池（8.1 的 openOne），并在返回前完成连接级断言。
//
// 必须用 driver.Open(dsn, init) 而非 sql.Open("sqlite3", dsn)：后者的 connector
// init 回调为 nil，没有任何机制能在连接建立时注册分词器（8.1 / 8.3）。
func openOne(dsn string) (*sql.DB, error) {
	d, err := driver.Open(dsn, initConn)
	if err != nil {
		return nil, err
	}
	d.SetMaxOpenConns(1)
	d.SetMaxIdleConns(1)
	d.SetConnMaxLifetime(0)
	if err := assertPragmas(d); err != nil {
		_ = d.Close()
		return nil, err
	}
	return d, nil
}

// assertPragmas 通过 *sql.DB 读回 PRAGMA 并断言（8.1.1 的 assertPragmas）。
//
// busy_timeout 必须断言：driver.Open 不传 init 回调时默认 60 s、传了之后默认 0，
// 两种都不是设计要求的 5 s，不断言则 8.1 的"503 DB_BUSY"整套设计会静默变质。
func assertPragmas(d *sql.DB) error {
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
		got, err := pragmaValue(d, ck.pragma)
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

// CheckpointTruncate 执行 PRAGMA wal_checkpoint(TRUNCATE)（8.2）。
//
// 用途有二：① 备份前折叠 WAL，使备份文件自包含（5.12.1）；② 空闲期的定期 TRUNCATE，
// 防止 WAL 长期膨胀。返回值含义见 8.1 的 concurrency 烟囱：busy=0 表示成功完成。
func CheckpointTruncate(ctx context.Context, d *sql.DB) error {
	var busy, log, checkpointed int
	if err := d.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").
		Scan(&busy, &log, &checkpointed); err != nil {
		return fmt.Errorf("wal_checkpoint(TRUNCATE) 失败: %w", err)
	}
	if busy != 0 {
		return fmt.Errorf("wal_checkpoint(TRUNCATE) 未完成: busy=%d log=%d checkpointed=%d", busy, log, checkpointed)
	}
	return nil
}

// pragmaValue 读回单个 PRAGMA 的字符串表示。
func pragmaValue(d *sql.DB, name string) (string, error) {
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
//  3. COMMIT 失败也必须显式 ROLLBACK（磁盘满、checkpoint 失败等）。
func WithWriteTx(ctx context.Context, d *sql.DB, fn func(*sql.Conn) error) error {
	conn, err := d.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }() // 注册在先，故最后执行；panic 恢复的 defer 后注册、先执行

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
