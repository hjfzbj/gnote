// Command f3 —— F3 修复项的黑盒验证（docs/M1.0_M1.1_验证步骤.md 第 3.3 节）。
//
// 用法（Windows PowerShell 与 Linux bash 完全相同）：
//
//	go run ./scripts/verify/f3
//
// 验证什么：方案书 5.12.1 要求备份是 `VACUUM INTO` 的产出 —— **自包含、无 -wal/-shm 依赖**，
// 也就是 delete（rollback）模式。而校验副本时若用常规连接打开，initConn 里的
// `PRAGMA journal_mode = WAL` 会**持久化写进副本文件头**，等于"校验"这个动作把备份改掉了。
// 备份是不可变物：校验不得改变被校验物。
//
// 判据：SQLite 官方文件格式规范 —— 文件头 offset 18/19（写/读版本号）：
// rollback 模式为 1，WAL 模式为 2。
// 期望：副本 = 1,1；主库 = 2,2（两者不同才证明副本没被污染）。
//
// 为什么要先造一个"旧版本库"：方案书 8.4 规定迁移前的自动备份**只在 user_version > 0 时**
// 执行（空库首次建库不备份）。所以先只应用 001 造出 user_version=1 的库，再正常升级，
// 才会产出备份副本。
//
// 本程序是黑盒的：只调用 internal/db 的导出入口，不触碰任何内部实现。
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"

	"notes/internal/db"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	ctx := context.Background()
	dir := "tmp/f3data"

	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}

	migs, err := db.LoadMigrations()
	if err != nil {
		return err
	}
	if len(migs) < 2 {
		return fmt.Errorf("迁移脚本只有 %d 个，无法造出旧版本库", len(migs))
	}

	// 第一步：只应用 001，造出 user_version=1 的旧库（此时不产生备份）。
	st1, err := db.Open(filepath.Join(dir, db.DBFileName))
	if err != nil {
		return err
	}
	if err := db.Migrate(ctx, st1.DB, filepath.Join(dir, db.BackupsDirName), migs[:1]); err != nil {
		_ = st1.Close()
		return err
	}
	if err := st1.Close(); err != nil {
		return err
	}

	// 第二步：走正常启动入口升级到最新版 —— 此时 user_version=1 > 0，先备份再迁移。
	st2, err := db.OpenWithMigrations(ctx, dir)
	if err != nil {
		return err
	}
	if err := st2.Close(); err != nil {
		return err
	}

	backups := filepath.Join(dir, db.BackupsDirName)
	entries, err := os.ReadDir(backups)
	if err != nil {
		return fmt.Errorf("读取备份目录失败: %w", err)
	}
	if len(entries) == 0 {
		return fmt.Errorf("备份目录为空：说明没有触发迁移前备份（user_version 是否 > 0？）")
	}

	bad := 0
	for _, e := range entries {
		fmt.Println("  备份目录:", e.Name())
		for _, n := range []string{db.DBFileName, db.DBFileName + "-wal", db.DBFileName + "-shm"} {
			if _, err := os.Stat(filepath.Join(backups, e.Name(), n)); err == nil {
				fmt.Println("    存在:", n)
			}
		}
		hdr, err := readHeader(filepath.Join(backups, e.Name(), db.DBFileName))
		if err != nil {
			return err
		}
		ok := hdr.write == 1 && hdr.read == 1
		if !ok {
			bad++
		}
		fmt.Printf("    副本文件头 write=%d read=%d -> %s  %s\n",
			hdr.write, hdr.read, hdr.name(), verdict(ok))
	}

	// 对照组：主库必须是 WAL(2,2)，与副本的 delete(1,1) 形成对比。
	hdr, err := readHeader(filepath.Join(dir, db.DBFileName))
	if err != nil {
		return err
	}
	ok := hdr.write == 2 && hdr.read == 2
	if !ok {
		bad++
	}
	fmt.Printf("  主库文件头   write=%d read=%d -> %s  %s\n",
		hdr.write, hdr.read, hdr.name(), verdict(ok))

	if bad > 0 {
		return fmt.Errorf("F3 未通过：%d 处文件头与期望不符（副本应为 delete/1,1，主库应为 wal/2,2）", bad)
	}
	fmt.Println()
	fmt.Println("结论：F3 通过 —— 副本保持 delete 模式未被校验动作改写，主库仍为 WAL")
	fmt.Println("（验证数据留在 " + dir + "，可整目录删除）")
	return nil
}

// header 是 SQLite 文件头中判定 journal 模式的两个字节。
type header struct {
	write byte // offset 18：文件格式写版本
	read  byte // offset 19：文件格式读版本
}

func (h header) name() string {
	switch {
	case h.write == 2 && h.read == 2:
		return "wal"
	case h.write == 1 && h.read == 1:
		return "delete"
	default:
		return fmt.Sprintf("未知(%d,%d)", h.write, h.read)
	}
}

func readHeader(path string) (header, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return header{}, err
	}
	if len(b) < 20 {
		return header{}, fmt.Errorf("%s 不是有效的 SQLite 文件（长度 %d < 20）", path, len(b))
	}
	return header{write: b[18], read: b[19]}, nil
}

func verdict(ok bool) string {
	if ok {
		return "OK"
	}
	return "不符合期望"
}
