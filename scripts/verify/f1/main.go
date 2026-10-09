// Command f1 —— F1 修复项的黑盒验证（docs/M1.0_M1.1_验证步骤.md 第 3.1 节）。
//
// 用法（Windows PowerShell 与 Linux bash 完全相同）：
//
//	go run ./scripts/verify/f1
//
// 验证什么：方案书 5.4.1 规定 `笔记软件` 只应切成 笔记 / 记软 / 软件 三个 bigram。
// 修复前代码会在每个 CJK 段末尾多输出一个单字（…软件 + 件），而该单字与本段 bigram
// **共享 position** —— FTS5 规定同 position 的 token 互为同义词，于是「件」被声明成
// 「笔记 / 记软 / 软件」的同义词，搜「软件」会误召回任何含孤立「件」的文档
// （硬件 / 文件 / 条件 / 组件 ……），中文里误召回量很大。
//
// 因此本程序刻意插入一条**只含孤立「件」**的噪音文档：修复后搜「软件」只应命中 1 条，
// 修复前会命中 2 条。
//
// 本程序是黑盒的：只调用 internal/db 的导出入口，不触碰任何内部实现。
package main

import (
	"context"
	"fmt"
	"log"
	"os"

	"notes/internal/db"
)

// 期望命中数：四个查询都只能命中目标文档，不能命中噪音文档。
var queries = []struct {
	match string
	want  int
	note  string
}{
	{"笔记", 1, ""},
	{"记软", 1, ""},
	{"软件", 1, "关键：噪音文档不得被召回（修复前这里是 2）"},
	{"笔记软件", 1, ""},
}

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	ctx := context.Background()
	dir := "tmp/f1data"

	// 每次运行先清掉旧数据，保证结果可复现（tmp/ 已被 .gitignore 忽略）。
	if err := os.RemoveAll(dir); err != nil {
		return err
	}

	st, err := db.OpenWithMigrations(ctx, dir)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()

	const ins = `INSERT INTO notes(uid, title, content, aliases, metadata, created_at, updated_at)
	             VALUES(?, ?, ?, ?, ?, ?, ?)`

	docs := []struct{ uid, title, content string }{
		{"uid-f1-0001", "笔记软件", "这是一篇关于笔记软件的测试文档"},
		{"uid-f1-0002", "硬件清单", "这份 件 清单里列着硬件与配件的型号。"},
	}
	for _, d := range docs {
		if _, err := st.DB.ExecContext(ctx, ins,
			d.uid, d.title, d.content, "", "{}",
			"2026-10-09T00:00:00Z", "2026-10-09T00:00:00Z"); err != nil {
			return err
		}
	}

	fmt.Println("查询命中数（期望全部为 1）：")
	bad := 0
	for _, q := range queries {
		var n int
		if err := st.DB.QueryRowContext(ctx,
			"SELECT count(*) FROM notes_fts WHERE notes_fts MATCH ?", q.match).Scan(&n); err != nil {
			return fmt.Errorf("查询 %q 失败: %w", q.match, err)
		}
		status := "OK"
		if n != q.want {
			status = "不符合期望"
			bad++
		}
		if q.note != "" {
			fmt.Printf("  MATCH %-10s -> %d  (期望 %d)  %s   %s\n", q.match, n, q.want, status, q.note)
		} else {
			fmt.Printf("  MATCH %-10s -> %d  (期望 %d)  %s\n", q.match, n, q.want, status)
		}
	}

	if bad > 0 {
		return fmt.Errorf("F1 未通过：%d 项命中数与期望不符", bad)
	}
	fmt.Println()
	fmt.Println("结论：F1 通过 —— 四项命中数全部为 1，只含孤立「件」的噪音文档未被误召回")
	fmt.Println("（验证数据留在 " + dir + "，可整目录删除）")
	return nil
}
