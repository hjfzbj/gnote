// Command json-func 验证 2.5「SQLite JSON 函数可用」：
// 看板 metadata 分组依赖 json_type / json_extract，需 SQLite ≥ 3.38（5.7.1）。
package main

import (
	"fmt"
	"os"

	"notes/scripts/spikes/spikeutil"
)

func main() {
	os.Exit(run())
}

func run() int {
	c := spikeutil.NewChecker("2.5/JSON-functions")

	dbPath, cleanup, err := spikeutil.TempDB("notes-spike-json-")
	if err != nil {
		fmt.Println("无法创建临时目录:", err)
		return 1
	}
	defer cleanup()

	db, err := spikeutil.OpenOne(dbPath)
	if err != nil {
		c.Check("打开数据库", false, err.Error())
		return c.ExitCode()
	}
	defer db.Close()

	var ver string
	if err := db.QueryRow(`SELECT sqlite_version()`).Scan(&ver); err != nil {
		c.Check("读取 sqlite_version", false, err.Error())
		return c.ExitCode()
	}
	fmt.Printf("        sqlite_version = %s\n", ver)

	var t string
	err = db.QueryRow(`SELECT json_type('{"a":[1]}', '$.a')`).Scan(&t)
	c.Check("json_type 返回 array", err == nil && t == "array", fmt.Sprintf("got=%q err=%v", t, err))

	var v string
	err = db.QueryRow(`SELECT json_extract('{"status":"doing"}', '$.status')`).Scan(&v)
	c.Check("json_extract 可取分组键", err == nil && v == "doing", fmt.Sprintf("got=%q err=%v", v, err))

	// json_each 是 5.4.2 触发器抽取 aliases 的依赖
	var n int
	err = db.QueryRow(`SELECT count(*) FROM json_each('{"aliases":["a","b","c"]}', '$.aliases')`).Scan(&n)
	c.Check("json_each 可用（触发器抽取别名依赖它）", err == nil && n == 3, fmt.Sprintf("n=%d err=%v", n, err))

	return c.ExitCode()
}
