// Package db 负责 SQLite 的打开、PRAGMA 断言（8.1 / 8.1.1）、写事务封装（8.1）、
// 迁移管理（8.4，见 migrate.go）与 WAL 维护（8.2，见 wal.go）。
// HTTP 层与 service 层一律通过本包取到连接池，不自行打开数据库。
package db

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"sync"
	"sync/atomic"

	"github.com/ncruces/go-sqlite3"
	"github.com/ncruces/go-sqlite3/driver"

	"notes/internal/db/bigram"
)

// txSeq 是**已提交写事务**的累计序号（第 58 轮）。
//
// 只服务于 wal.go 的 WAL 维护循环：它拿本值与"上次 checkpoint 时的值"作差，
// 判断这段时间攒了多少笔写入。**刻意用包级变量而不是 Store 字段** ——
// WithWriteTx 是包级函数（8.1 的公开契约，签名不能为了一个计数器而改），
// 拿不到 Store。本项目是单用户单库单进程（`users` 表 `CHECK (id = 1)`），
// 全进程只有一份 WAL；即便测试里同时开着多个 Store，最坏后果也只是让某个
// pump 提前做一次 checkpoint —— 而 checkpoint 是幂等的。
var txSeq atomic.Uint64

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

	// dbPath 让 8.2 的空闲 checkpoint 能开一条瞬时独立连接（见 wal.go）。
	dbPath string

	// stopCh / wg 只属于 8.2 的空闲 checkpoint 循环，且**只由 OpenWithMigrations 启动**。
	// 裸入口 Open 不启动它：那是一个"打开就用、用完就关"的入口（烟囱、一次性任务），
	// 给它挂常驻 goroutine 意味着每个调用方都必须记得 Close，否则泄漏。
	stopCh chan struct{}
	wg     sync.WaitGroup
}

// Close 关闭两个池。
//
// 两个都必须关：8.2 明确"漏掉任务池会丢事务"——Close 会触发最后的 checkpoint。
func (s *Store) Close() error {
	// 先停循环再关池：保证 Close 返回后不再有任何语句打到已关闭的连接上。
	// 不需要额外 TRUNCATE：SQLite 在**最后一个**连接关闭时会自动 checkpoint（8.2）。
	s.stopIdleCheckpoint()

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
	return &Store{DB: mainDB, TaskDB: taskDB, dbPath: dbPath}, nil
}

// DSN 只给文件路径，不附加任何下划线参数（8.1.1）。
func DSN(dbPath string) string {
	return "file:" + filepath.ToSlash(dbPath)
}

// openForVerify 打开一个**备份副本**用于完整性校验（5.12.3），不改变副本的任何字节。
//
// 【审查修正 F3】不能用 openOne：VACUUM INTO 产出的副本 `journal_mode` 是 **delete**
// （SQLite 不把 WAL 设置写进 VACUUM INTO 的目标文件头 —— 这正是 5.12.1 所说
// "自包含、无 -wal / -shm 依赖"的成因）。而 openOne 的 initConn 会执行
// `PRAGMA journal_mode = WAL`，该设置**持久化写入数据库文件头**，等于"校验"这个
// 动作把备份副本改成了 WAL 模式，并在打开期间产生 -wal / -shm、关闭时 checkpoint 回写。
// 后果：副本不再是 5.12.1 描述的形态，mtime 与内容都变了；若校验中途崩溃还会残留
// -wal，副本不再自包含 —— 而备份的全部意义就是"能恢复"。
// **备份是不可变物：校验不得改变被校验物**（verify must not mutate）。
//
// 因此这里传一个空 init 回调：既不注册分词器（`quick_check` 用不到），
// 也不执行任何 PRAGMA（`journal_mode` 等会写文件头）。
//
// 这不违反 8.1「不要自己写精简版 openOne」那条禁令 —— 它的前提是**导出**场景需要
// 跑 FTS 查询因而依赖分词器；`PRAGMA quick_check` 既不查 FTS 表也不需要分词器。
func openForVerify(dbPath string) (*sql.DB, error) {
	d, err := driver.Open(DSN(dbPath), func(*sqlite3.Conn) error { return nil })
	if err != nil {
		return nil, err
	}
	d.SetMaxOpenConns(1)
	d.SetMaxIdleConns(1)
	d.SetConnMaxLifetime(0)
	return d, nil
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
//  1. fn 收到的是 *sql.Conn，内部所有语句**必须用它，不得回头用 d**；
//  2. 必须有 panic 保护——手动 BEGIN 后 database/sql 不感知事务，panic 不回滚
//     会让连接归还后事务悬挂，单连接池后续所有 SQL 全部卡死；
//  3. COMMIT 失败也必须显式 ROLLBACK（磁盘满、checkpoint 失败等）。
//
// ⚠ **第 1 条违反后的现象极其难查，务必记住**：两个池都是 SetMaxOpenConns(1)
// （8.1 单写者），本函数已 d.Conn() 取走唯一那条连接并 BEGIN IMMEDIATE。
// fn 内若再用 d 查询，就是向同一个已耗尽的池要连接 —— **永久等待，直到 context
// 超时**，表现为端点挂起后返回 500，日志里没有任何线索（Setup 端点曾真实踩过：
// 客户端 10s 超时 → 500，且后续各组因拿不到 token 全部连带失败）。
//
// 需要"既能跑在池上、也能跑在事务上"的查询逻辑时，照 services.queryRower 的做法
// 抽一个最小接口（QueryRowContext）注入，而不是在闭包里直接传 d。
func WithWriteTx(ctx context.Context, d *sql.DB, fn func(*sql.Conn) error) error {
	conn, err := d.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }() // 注册在先，故最后执行；panic 恢复的 defer 后注册、先执行

	// 【审查修正 M2.11-B1】所有写事务共用的入口是"检测运行期损坏"的唯一
	// 合理位置：写路径全部经过它，而逐条 SQL 加判定既不现实也必然漏。
	// 命中即置全局只读降级态，此后非 GET 请求一律 503（见 middleware.ReadOnlyGuard），
	// **不再往坏库里写一个字节**。
	if _, err = conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		if IsCorruptErr(err) {
			MarkCorrupt()
		}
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
		if IsCorruptErr(err) {
			MarkCorrupt()
		}
		return err
	}

	if _, cerr := conn.ExecContext(ctx, "COMMIT"); cerr != nil {
		_, _ = conn.ExecContext(context.Background(), "ROLLBACK")
		if IsCorruptErr(cerr) {
			MarkCorrupt()
		}
		return cerr
	}
	// 【第 58 轮】提交成功才计数：WAL 维护循环用它与"上次 checkpoint 时的序号"
	// 作差，判断"这段时间有没有新写入、攒够没攒够"。失败的事务产生不了 WAL 帧，
	// 计进去只会让 checkpoint 提前空跑一次（幂等，但没必要）。
	txSeq.Add(1)
	return nil
}
