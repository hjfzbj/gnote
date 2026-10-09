// Command tokenizer 验证 2.5 的 P0 赌注「FTS5 自定义 tokenizer 注册」。
//
// 覆盖 8.3 的验收要求：
//   - 建池后连续查询 FTS 成功（20 次）；
//   - 强制新建第二条连接后同样成功；
//   - 同时覆盖 db 与 taskDB 两个池（只测主池会漏掉导入路径的失败）；
//   - 关闭并重新打开一个池（强制重连）后仍然可用。
//
// 另加一条反证：不带分词器注册的连接上，同一条 MATCH 查询必然失败，
// 以此证明上面的成功确实来自 initConn 的注册，而不是碰巧。
package main

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"sync"

	"notes/scripts/spikes/spikeutil"
)

func main() {
	os.Exit(run())
}

func run() int {
	c := spikeutil.NewChecker("2.5/FTS5-tokenizer")

	dbPath, cleanup, err := spikeutil.TempDB("notes-spike-tokenizer-")
	if err != nil {
		fmt.Println("无法创建临时目录:", err)
		return 1
	}
	defer cleanup()

	ctx := context.Background()

	// 建库与主池
	db, err := spikeutil.OpenOne(dbPath)
	if err != nil {
		c.Check("打开主池", false, err.Error())
		return c.ExitCode()
	}
	defer db.Close()

	if err := spikeutil.ApplyMinimalSchema(ctx, db); err != nil {
		c.Check("建立最小模式（tokenize=cjk_bigram）", false, err.Error())
		return c.ExitCode()
	}
	c.Check("建立最小模式（tokenize=cjk_bigram）", true, "")

	// 任务池：与主池共享同一个数据库文件，走各自的单连接（8.1）
	taskDB, err := spikeutil.OpenOne(dbPath)
	if err != nil {
		c.Check("打开任务池", false, err.Error())
		return c.ExitCode()
	}
	defer taskDB.Close()

	// 写入一篇中文语料，稍后验证分词确实生效（不只是"查询不报错"）
	if err := spikeutil.WithWriteTx(ctx, db, func(conn *sql.Conn) error {
		_, err := conn.ExecContext(ctx,
			`INSERT INTO notes(uid, title, content) VALUES (?, ?, ?)`,
			"uid-0001", "笔记软件", "这是一篇关于笔记软件的测试文档 Go language 混合排版。")
		return err
	}); err != nil {
		c.Check("写入中文语料", false, err.Error())
		return c.ExitCode()
	}

	// (1) 两个池各连续 20 次 MATCH 查询
	for name, d := range map[string]*sql.DB{"db": db, "taskDB": taskDB} {
		fail := ""
		for i := 0; i < 20; i++ {
			if err := spikeutil.FTSProbe(d); err != nil {
				fail = fmt.Sprintf("第 %d 次: %v", i+1, err)
				break
			}
		}
		c.Check(name+" 连续 20 次 MATCH 查询", fail == "", fail)
	}

	// (2) 中文分词确实生效：5.4.1 要求 笔记软件 → 笔记 / 记软 / 软件 全部进索引。
	//    这一组是 M0 的关键判据——不带 TOKEN_COLOCATED 时只有最后两个 token 进索引，
	//    且**不报任何错**，integrity-check 也照常通过，只能靠逐条查词发现。
	for _, q := range []string{"笔记", "软件", "记软", "文档", "测试", "试文", "这是", "一篇"} {
		var n int
		err := db.QueryRow(`SELECT count(*) FROM notes_fts WHERE notes_fts MATCH ?`, q).Scan(&n)
		c.Check("逐字 bigram 全部进索引：查询 "+q+" 命中 1 篇", err == nil && n == 1,
			fmt.Sprintf("n=%d err=%v", n, err))
	}

	// (2b) ASCII 段输出小写原形，大小写不敏感
	var nASCII int
	err = db.QueryRow(`SELECT count(*) FROM notes_fts WHERE notes_fts MATCH ?`, "go").Scan(&nASCII)
	c.Check("ASCII 大小写不敏感（Go → go）", err == nil && nASCII == 1,
		fmt.Sprintf("n=%d err=%v", nASCII, err))

	// (2c) 记录 CJK 短语查询的实际行为（5.4.4 第 7 条依赖它，见 bigram.go 的说明）
	var nPhrase int
	errPhrase := db.QueryRow(`SELECT count(*) FROM notes_fts WHERE notes_fts MATCH ?`, `"笔记软件"`).Scan(&nPhrase)
	fmt.Printf("        [观察] CJK 双引号短语 \"笔记软件\" -> n=%d err=%v", nPhrase, errPhrase)
	fmt.Printf("（bigram 共享 position，原生短语查询不表达相邻同序）\n")

	// (3) 强制新建第二条连接：两个池都放宽到 2 条连接并并发查询
	db.SetMaxOpenConns(2)
	taskDB.SetMaxOpenConns(2)
	for name, d := range map[string]*sql.DB{"db": db, "taskDB": taskDB} {
		var wg sync.WaitGroup
		errs := make([]string, 4)
		for i := 0; i < 4; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				if err := spikeutil.FTSProbe(d); err != nil {
					errs[i] = err.Error()
				}
			}(i)
		}
		wg.Wait()
		c.Check(name+" 新建第二条连接后 MATCH 成功", strings.Join(nonEmpty(errs), "; ") == "",
			strings.Join(nonEmpty(errs), "; "))
	}
	db.SetMaxOpenConns(1)
	taskDB.SetMaxOpenConns(1)

	// (4) 强制重连：关闭任务池再重新打开，分词器必须仍然可用
	if err := taskDB.Close(); err != nil {
		c.Check("关闭任务池", false, err.Error())
		return c.ExitCode()
	}
	taskDB2, err := spikeutil.OpenOne(dbPath)
	if err != nil {
		c.Check("重开任务池", false, err.Error())
		return c.ExitCode()
	}
	defer taskDB2.Close()
	c.Check("重开后 taskDB MATCH 成功", spikeutil.FTSProbe(taskDB2) == nil,
		fmt.Sprint(spikeutil.FTSProbe(taskDB2)))
	var n int
	err = taskDB2.QueryRow(`SELECT count(*) FROM notes_fts WHERE notes_fts MATCH ?`, "笔记").Scan(&n)
	c.Check("重开后 taskDB 中文查询命中", err == nil && n == 1, fmt.Sprintf("n=%d err=%v", n, err))

	// (5) 反证：不注册分词器的连接上，同一条查询必然报 no such tokenizer
	plain, err := spikeutil.OpenOneNoTokenizer(dbPath)
	if err != nil {
		c.Check("打开对照池（不注册分词器）", false, err.Error())
		return c.ExitCode()
	}
	defer plain.Close()
	err = spikeutil.FTSProbe(plain)
	c.Check("对照：未注册分词器的连接 MATCH 失败", err != nil, fmt.Sprintf("err=%v", err))
	fmt.Printf("        对照错误：%v\n", err)

	return c.ExitCode()
}

func nonEmpty(s []string) []string {
	var out []string
	for _, v := range s {
		if v != "" {
			out = append(out, v)
		}
	}
	return out
}
