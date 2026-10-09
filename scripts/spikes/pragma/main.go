// Command pragma 验证 2.5「DSN 参数语义」与 8.1.1：
//
//  1. 五项 PRAGMA 必须显式执行并断言（journal_mode=wal、foreign_keys=1、
//     synchronous=FULL、busy_timeout=5000、wal_autocheckpoint=1000）；
//  2. 写入后 -wal 文件真实存在——只证明"模式切换成功"，8.1 的双池并发是
//     WASM SQLite 的另一块多米诺，由 concurrency 烟囱单独验；
//  3. 反例对照：sql.Open（无 init 回调）拿到的 busy_timeout 不是 5000，
//     证明 PRAGMA 生效来自 initConn 而非驱动默认或 DSN 参数。
package main

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"

	"notes/scripts/spikes/spikeutil"

	_ "github.com/ncruces/go-sqlite3/driver"
)

func main() {
	os.Exit(run())
}

func run() int {
	c := spikeutil.NewChecker("2.5/DSN-PRAGMA")

	dbPath, cleanup, err := spikeutil.TempDB("notes-spike-pragma-")
	if err != nil {
		fmt.Println("无法创建临时目录:", err)
		return 1
	}
	defer cleanup()

	ctx := context.Background()

	// 1) 正常路径：driver.Open + InitConn
	db, err := spikeutil.OpenOne(dbPath)
	if err != nil {
		c.Check("InitConn 打开并断言 PRAGMA", false, err.Error())
		return c.ExitCode()
	}
	defer db.Close()
	c.Check("InitConn 打开并断言 PRAGMA", true, "")

	for _, p := range []string{"journal_mode", "foreign_keys", "synchronous", "busy_timeout", "wal_autocheckpoint"} {
		got, err := spikeutil.Pragma(db, p)
		c.Check("PRAGMA "+p, err == nil, fmt.Sprintf("got=%q err=%v", got, err))
		fmt.Printf("        %s = %s\n", p, got)
	}

	// 2) 写入后 WAL 真实生效：只证明"模式切换成功"，不证明双池锁协调正确
	//    （后者由 concurrency 烟囱负责，见 2.5 的 P0 项）。
	if _, err := db.Exec(`CREATE TABLE t(v TEXT)`); err != nil {
		c.Check("建表", false, err.Error())
		return c.ExitCode()
	}
	err = spikeutil.WithWriteTx(ctx, db, func(conn *sql.Conn) error {
		_, err := conn.ExecContext(ctx, `INSERT INTO t(v) VALUES ('x')`)
		return err
	})
	c.Check("BEGIN IMMEDIATE 写入事务可用", err == nil, fmt.Sprint(err))

	walPath := dbPath + "-wal"
	info, statErr := os.Stat(walPath)
	c.Check("写入后 -wal 文件存在（WAL 真实生效）", statErr == nil && info.Size() > 0,
		fmt.Sprintf("stat=%v err=%v", info, statErr))

	// 3) 反例：不带 init 回调的连接（sql.Open，即 8.1 明令禁止的那条路径）
	//
	// busy_timeout 对照可以直接用同一个库文件：它是连接级设置，不落盘。
	// journal_mode 不行——WAL 是**持久化**在数据库文件里的（同一个文件只需设置一次，
	// 之后所有连接读回都是 wal），在同文件上对照会得到假阳性。因此 journal_mode 与
	// foreign_keys 的对照必须另开一个从未设过 WAL 的新库文件。
	plain, err := sql.Open("sqlite3", spikeutil.DSN(dbPath))
	if err != nil {
		c.Check("反例连接可打开", false, err.Error())
		return c.ExitCode()
	}
	defer plain.Close()
	plain.SetMaxOpenConns(1)

	gotBT, err := spikeutil.Pragma(plain, "busy_timeout")
	c.Check("对照：无 init 回调时 busy_timeout ≠ 5000", err == nil && gotBT != "5000",
		fmt.Sprintf("got=%q err=%v", gotBT, err))
	fmt.Printf("        对照连接 busy_timeout = %s（8.1：不传 init 回调时驱动默认 1 分钟）\n", gotBT)

	freshPath, freshCleanup, err := spikeutil.TempDB("notes-spike-pragma-ctl-")
	if err != nil {
		c.Check("创建对照库", false, err.Error())
		return c.ExitCode()
	}
	defer freshCleanup()

	fresh, err := sql.Open("sqlite3", spikeutil.DSN(freshPath))
	if err != nil {
		c.Check("对照连接可打开", false, err.Error())
		return c.ExitCode()
	}
	defer fresh.Close()
	fresh.SetMaxOpenConns(1)

	gotJM, err := spikeutil.Pragma(fresh, "journal_mode")
	c.Check("对照：新库无 init 回调时 journal_mode ≠ wal", err == nil && gotJM != "wal",
		fmt.Sprintf("got=%q err=%v", gotJM, err))
	fmt.Printf("        对照新库 journal_mode = %s（WAL 持久化，故必须用新库对照）\n", gotJM)

	// foreign_keys 在本驱动里**不是**有效的对照项：ncruces 的 WASM 构建把它编译为
	// 默认 ON（SQLITE_DEFAULT_FOREIGN_KEYS），因此不设也是 1，无法区分"显式设了"与
	// "碰巧是默认值"。这里只记录观测值，不作为判据——真正有判别力的是上面两项
	// （busy_timeout 60000 vs 5000、journal_mode delete vs wal）。
	gotFK, err := spikeutil.Pragma(fresh, "foreign_keys")
	if err != nil {
		c.Check("读回对照库 foreign_keys", false, err.Error())
	}
	fmt.Printf("        对照新库 foreign_keys = %s（本 WASM 构建默认 ON，非有效对照项）\n", gotFK)

	// 4) 临时目录确实落在系统临时区（不污染仓库）
	c.Check("数据库位于系统临时目录", filepath.Dir(dbPath) != ".", filepath.Dir(dbPath))

	return c.ExitCode()
}
