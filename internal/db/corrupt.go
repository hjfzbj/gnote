package db

// 5.12.3 最后一行：运行期损坏的兜底。
//
// 任何 SQL 返回 SQLITE_CORRUPT / SQLITE_NOTADB 时，**立即停止写入**并置服务为
// 只读降级态，HTTP 层返回 503。**绝不在损坏库上重试写入** —— 在坏库上继续写会把
// 损坏范围扩大到原本完好的页，而"损坏"这件事本身已不可挽回，能做的只有止血。

import (
	"strings"
	"sync/atomic"
)

// corruptFlag 是全局只读降级标记（0 = 正常，1 = 已损坏）。
var corruptFlag int32

// MarkCorrupt 置服务为只读降级态（幂等）。
func MarkCorrupt() { atomic.StoreInt32(&corruptFlag, 1) }

// IsCorrupted 报告服务是否已处于只读降级态。
func IsCorrupted() bool { return atomic.LoadInt32(&corruptFlag) != 0 }

// IsCorruptErr 判断一个 SQL 错误是否为"库损坏"信号。
//
// 两种判据并行：
//  1. 驱动错误暴露 `Code() int` 时按 SQLite 错误码判定（精确）：
//     SQLITE_CORRUPT = 11、SQLITE_NOTADB = 26；
//  2. 否则退回错误消息子串匹配（兜底）。
//
// 用接口断言而不是具体类型，**不依赖驱动的导出符号**：换驱动或驱动改签名都不会
// 编译失败，只是退化到第 2 条。这类"宁可放宽也不要崩"的判定正适合放在错误处理上。
func IsCorruptErr(err error) bool {
	if err == nil {
		return false
	}
	if ec, ok := err.(interface{ Code() int }); ok {
		switch ec.Code() {
		case 11, 26: // SQLITE_CORRUPT / SQLITE_NOTADB
			return true
		}
	}
	msg := err.Error()
	return strings.Contains(msg, "SQLITE_CORRUPT") ||
		strings.Contains(msg, "SQLITE_NOTADB") ||
		strings.Contains(msg, "database disk image is malformed") ||
		strings.Contains(msg, "file is not a database")
}
