package db

// 9.7 运行期自检：慢查询日志与容量阈值。
//
// 定位：这是**运行期自检**的支撑件，不是性能分析器。它只回答两个问题：
//   ① 有没有超过 100 ms 的 SQL（有则打印脱敏后的语句与耗时）；
//   ② 累计有多少条（供 GET /api/health 暴露）。
//
// **覆盖范围（重要，避免误判为"全量 SQL 拦截"）**：本项目的 SQLite 驱动
// （ncruces/go-sqlite3）未在 database/sql 层暴露语句级 trace 钩子，要拦截
// **每一条** SQL 就得改掉全部调用点，收益与侵入性不成比例。故按 9.2 的
// "热路径复杂度清单"挂钩：搜索、列表、保存、导入、备份这些真正会慢的路径
// 各自调一次 NoteSlowQuery。非热路径的偶发慢查询不会被计入 —— 这是**已知边界**，
// 不是缺陷：9.7 的判据是"慢查询计数"这一运行期信号，热路径覆盖已足以让
// "数据库在悄悄变慢"这件事在 /api/health 里可见。

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"time"
)

// 9.7 的阈值：> 100 ms 记一条。
const SlowQueryThreshold = 100 * time.Millisecond

// 9.1 的容量阈值：常态约 600–700 MB，3 GB 为异常（留 4 倍余量）。
const (
	WarnDBBytes   = 3 << 30 // 3 GB
	WarnNoteCount = 50000
)

var slowCount int64 // 原子计数，供 /api/health 读取

// 脱敏：把字面量替换成 ?，避免把笔记正文与用户数据打进日志。
//
// 只做保守的三类替换（字符串 / 数字 / NULL），不试图解析 SQL 语法 ——
// 解析出错反而会把原文漏出去，那比不脱敏更糟。
var (
	reStringLit = regexp.MustCompile(`'(?:[^']|'')*'`)
	reNumberLit = regexp.MustCompile(`\b\d+(?:\.\d+)?\b`)
)

// NoteSlowQuery 记录一次查询耗时。超过阈值时打印（脱敏）并递增计数。
//
// 用法固定为 `defer db.NoteSlowQuery(time.Now(), "search/list", query)` ——
// 传起始时间而非耗时，调用点不必自己算减法。
func NoteSlowQuery(start time.Time, scope, stmt string) {
	d := time.Since(start)
	if d <= SlowQueryThreshold {
		return
	}
	atomic.AddInt64(&slowCount, 1)
	log.Printf("[slow-query] %s 耗时 %s: %s", scope, d.Round(time.Millisecond), sanitizeSQL(stmt))
}

// SlowQueryCount 返回累计慢查询条数（9.7）。
func SlowQueryCount() int64 { return atomic.LoadInt64(&slowCount) }

// sanitizeSQL 把 SQL 里的字面量替换为 `?`，只保留结构。
func sanitizeSQL(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	s = reStringLit.ReplaceAllString(s, "?")
	s = reNumberLit.ReplaceAllString(s, "?")
	// 超长语句截断：日志里保留足够定位的结构即可，不必打全。
	const max = 300
	if len(s) > max {
		s = s[:max] + "…（已截断）"
	}
	return s
}

// FileSizes 返回数据库主文件与 WAL / SHM 的字节数（9.7）。
//
// 文件不存在时返回 0 —— WAL 在刚 checkpoint 后可能不存在，这是正常态，
// 不应当成错误。
func FileSizes(dbPath string) (dbBytes int64, walBytes int64) {
	if fi, err := os.Stat(dbPath); err == nil {
		dbBytes = fi.Size()
	}
	for _, ext := range []string{"-wal", "-shm"} {
		if fi, err := os.Stat(dbPath + ext); err == nil {
			walBytes += fi.Size()
		}
	}
	return dbBytes, walBytes
}

// DBPathOf 由数据目录推出数据库文件路径，避免各处手写拼接。
func DBPathOf(dataDir string) string { return filepath.Join(dataDir, "notes.db") }

// CapacityWarning 检查是否越过 9.1 的容量阈值，返回应打印的告警文本。
//
// 两个阈值各自独立判定（库大但笔记少、或笔记多但库小，都要提示），
// 未越界返回空串。告警是**提示不是阻断** —— 越界仍可正常使用，
// 只是提醒用户该归档或备份了。
func CapacityWarning(dbBytes int64, noteCount int64) string {
	var b strings.Builder
	if dbBytes > WarnDBBytes {
		fmt.Fprintf(&b, "数据库文件 %.2f GB 已超过 9.1 的异常阈值 3 GB；", float64(dbBytes)/(1<<30))
	}
	if noteCount > WarnNoteCount {
		fmt.Fprintf(&b, "笔记数 %d 已超过 9.1 的异常阈值 50000；", noteCount)
	}
	if b.Len() == 0 {
		return ""
	}
	return b.String() + "（9.1 常态约 600–700 MB，留 4 倍余量；越界不阻断运行，建议归档旧笔记并做一次备份，见 5.12）"
}
