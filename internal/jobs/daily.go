// Package jobs 是定时任务的宿主（目录树：internal/jobs —— 备份、清理、版本裁剪）。
//
// **为什么不各自起一个 ticker**：5.10（孤儿附件 04:00）、5.8.2（每日统计）、
// 5.12（备份 03:00 低峰）、5.2.2（回收站）四处都是"每天跑一次"的清理类任务。
// 各起一个 ticker 会让"错开时段"这条约束无从落实 —— 04:00 与 03:00 是否真的错开
// 取决于四个 goroutine 各自的启动时刻。集中到一个调度器里，时段由 Hour 字段声明，
// 顺序与错峰一目了然。
//
// **判定口径沿用 5.12 备份那套**（"周期触发 + 条件判定"），而不是"算出下一次
// 04:00 的绝对时刻再 time.Sleep"：
//
//   - 后者在用户改时区、系统休眠唤醒、时钟跳变后会算出错误的下一次；
//   - 前者每次都用**当前**用户时区算"今天"，只看两个条件（日期没跑过 + 已过整点），
//     天然自愈，且不需要持久化任何"上次执行时刻"。
package jobs

import (
	"context"
	"log"
	"sync"
	"time"
)

// tickInterval 是判定周期。
//
// 30 min 的取值理由：粒度足够细（不会把 04:00 拖到 05:00 之后），又足够粗
// （一天 48 次判定，每次只是一次 `preferences` 单行点查 + 一次日期字符串比较）。
// 真正的清理 SQL 一天只跑一次。
const tickInterval = 30 * time.Minute

// DailyJob 是一个"每天在用户时区某个整点之后执行一次"的任务。
type DailyJob struct {
	// Name 用于日志。清理任务失败往往静默，有名字才能在日志里定位。
	Name string
	// Hour 是用户时区的小时（0–23），当前时刻的小时 >= Hour 才算"已到窗口"。
	Hour int
	// InWindow 是**可选的**窗口判定，非 nil 时**取代** Hour 的判定。
	//
	// 备份需要的是"恰好落在 03:00–03:59 这一个小时"（5.12 的低峰窗口），
	// 而 Hour 的口径是"已过整点"（04:00 也算），语义更宽。给需要精确窗口的任务
	// 留一个缝，比把 Hour 改成范围更不容易误用。
	InWindow func(t time.Time) bool
	// Run 执行一次任务。返回 error 时**只记 WARN 不重试**：清理任务本身幂等，
	// 下一次日期窗口会自然补上，重试反而会在数据库繁忙时叠加压力。
	Run func(ctx context.Context) error

	// lastDate 是该任务上次成功执行时的"用户时区日期"（YYYY-MM-DD）。
	// **只由调度循环所在的 goroutine 读写**（Start 的第一轮是同步的，
	// 发生在 goroutine 启动之前），因此无需加锁。
	lastDate string
}

// Scheduler 按用户时区驱动一组 DailyJob。
type Scheduler struct {
	jobs    []*DailyJob
	locFn   func(context.Context) *time.Location
	stopCh  chan struct{}
	wg      sync.WaitGroup
	running bool
}

// New 构造调度器。locFn 每次判定时调用一次（用户可能在运行中改时区），
// 为 nil 时回退 time.Local。
func New(locFn func(context.Context) *time.Location, jobs ...*DailyJob) *Scheduler {
	return &Scheduler{jobs: jobs, locFn: locFn, stopCh: make(chan struct{})}
}

// Start 先**同步**跑一轮（忽略整点条件，语义等同 5.12 的"启动时补一次"），
// 再启动后台循环。
//
// 第一轮必须是同步的：它替代了原先写在 cmd/server 启动序列里的那几次清理，
// 若改成异步，会出现"服务已开始接受请求、清理却还在跑"的窗口，日志顺序也会错乱。
func (s *Scheduler) Start(ctx context.Context) {
	s.tick(ctx, true)
	if len(s.jobs) == 0 {
		return
	}
	s.running = true
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.loop(ctx)
	}()
}

// Stop 停止后台循环并等待其退出。可重复调用（未 Start 过时直接返回）。
func (s *Scheduler) Stop() {
	if !s.running {
		return
	}
	s.running = false
	close(s.stopCh)
	s.wg.Wait()
}

func (s *Scheduler) loop(ctx context.Context) {
	t := time.NewTicker(tickInterval)
	defer t.Stop()
	for {
		select {
		case <-s.stopCh:
			return
		case <-t.C:
			s.tick(ctx, false)
		}
	}
}

// tick 遍历全部任务，执行其中"到期的"。force 为 true 时忽略整点条件（启动时）。
// inWindow 判定某时刻是否落在该任务的窗口内（force 时不调用）。
func (j *DailyJob) inWindow(t time.Time) bool {
	if j.InWindow != nil {
		return j.InWindow(t)
	}
	return t.Hour() >= j.Hour
}

func (s *Scheduler) tick(ctx context.Context, force bool) {
	loc := s.location(ctx)
	now := time.Now().In(loc)
	today := now.Format("2006-01-02")
	for _, j := range s.jobs {
		if j == nil || j.Run == nil {
			continue
		}
		if j.lastDate == today {
			continue // 今天已经跑过
		}
		if !force && !j.inWindow(now) {
			continue // 还没到今天的窗口
		}
		if err := j.Run(ctx); err != nil {
			log.Printf("WARN: 定时任务「%s」执行失败: %v", j.Name, err)
			continue
		}
		j.lastDate = today
	}
}

// location 取当前用户时区；取不到时回退 time.Local，**永不返回 nil**
// （nil 会让 time.Time.In 直接 panic）。
func (s *Scheduler) location(ctx context.Context) *time.Location {
	if s.locFn != nil {
		if loc := s.locFn(ctx); loc != nil {
			return loc
		}
	}
	if loc, err := time.LoadLocation("Local"); err == nil && loc != nil {
		return loc
	}
	return time.UTC
}
