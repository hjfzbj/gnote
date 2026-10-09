package spikeutil

import (
	"fmt"
	"os"
	"sort"
	"time"
)

// Checker 收集烟囱测试的断言结果，退出码即凭证（2.5）。
type Checker struct {
	name    string
	total   int
	failed  []string
	started time.Time
}

func NewChecker(name string) *Checker {
	return &Checker{name: name, started: time.Now()}
}

// Check 记录一条断言。
func (c *Checker) Check(name string, ok bool, detail string) {
	c.total++
	if ok {
		fmt.Printf("  PASS  %s\n", name)
		return
	}
	c.failed = append(c.failed, fmt.Sprintf("%s: %s", name, detail))
	fmt.Printf("  FAIL  %s -- %s\n", name, detail)
}

// ExitCode 打印汇总并返回进程退出码：全部通过为 0，否则为 1。
func (c *Checker) ExitCode() int {
	passed := c.total - len(c.failed)
	fmt.Printf("\n%s  PASS: %d / %d  (%.1fs)\n", c.name, passed, c.total, time.Since(c.started).Seconds())
	if len(c.failed) == 0 {
		return 0
	}
	fmt.Println("失败项：")
	for _, f := range c.failed {
		fmt.Println("  - " + f)
	}
	return 1
}

// Done 打印汇总并按结果退出进程。
func (c *Checker) Done() {
	os.Exit(c.ExitCode())
}

// P95 返回耗时的 95 分位（毫秒）。输入为空时返回 0。
func P95(samples []time.Duration) float64 {
	if len(samples) == 0 {
		return 0
	}
	s := make([]time.Duration, len(samples))
	copy(s, samples)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	idx := (len(s)-1)*95/100 + 0
	return float64(s[idx]) / float64(time.Millisecond)
}
