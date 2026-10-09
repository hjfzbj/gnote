package db

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// 本文件承载 **8.2 WAL 维护**中与"节奏"有关的那一半：空闲期定期 TRUNCATE。
// 另一半（备份前 TRUNCATE）由 5.12.1 在备份流程里调用 CheckpointTruncate。
//
// 与 connection.go 分开的理由：那边的主题是"连接怎么打开"（8.1），
// 这边是"打开的库在什么节奏上被折叠"（8.2），两件事互不依赖。

const (
	// idleCheckpointInterval 即 8.2 的"空闲 30 min"。
	idleCheckpointInterval = 30 * time.Minute

	// idleCheckpointRetry 是上一次 TRUNCATE 未能完成（busy != 0，此刻有并发读写）
	// 时的重试间隔。取 5 min 而不是等满 30 min：busy 只说明"这一刻不空闲"，
	// 单用户软件往往几分钟后就空闲了，等满一轮会让 WAL 白白多膨胀一段时间。
	idleCheckpointRetry = 5 * time.Minute
)

// CheckpointTruncate 执行 PRAGMA wal_checkpoint(TRUNCATE)（8.2）。
//
// 用途有二：① 备份前折叠 WAL，使备份文件自包含（5.12.1）；② 空闲期的定期 TRUNCATE，
// 防止 WAL 长期膨胀。返回值含义见 8.1 的 concurrency 烟囱：busy=0 表示成功完成。
//
// **busy != 0 该不该当失败，由调用方按场景决定**：备份前（5.12.1）必须视为失败并
// 中止备份（否则备份文件不自包含）；空闲期（startIdleCheckpoint）只是"再等一会儿"。
func CheckpointTruncate(ctx context.Context, d *sql.DB) error {
	var busy, log, checkpointed int
	if err := d.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").
		Scan(&busy, &log, &checkpointed); err != nil {
		return fmt.Errorf("wal_checkpoint(TRUNCATE) 失败: %w", err)
	}
	if busy != 0 {
		return fmt.Errorf("wal_checkpoint(TRUNCATE) 未完成: busy=%d log=%d checkpointed=%d",
			busy, log, checkpointed)
	}
	return nil
}

// startIdleCheckpoint 启动 8.2 要求的"空闲 30 min 执行 wal_checkpoint(TRUNCATE)"。
//
// **为什么必须有这个常驻循环**：`wal_autocheckpoint = 1000` 只把 WAL 的内容
// **回写**主库文件，并**不复位** `-wal` 文件本身 —— 它到达过的高水位会一直占着磁盘。
// 长时间运行且持续写入时 `-wal` 会一路增长，实际占用远超 9.1 预估的"库文件约
// 600–700 MB"，这正是 8.2 把"定期 TRUNCATE"列为必做项的原因。
//
// **为什么不等 11.4 的后台任务框架**：8.2 属于 M1.1 的实现范围（15.4），
// 而它只依赖"时间"这一种触发条件 —— 无队列、无进度、无用户可见的取消语义。
// 提前落地可以让 M2 起的每个阶段都跑在"WAL 不膨胀"的前提下，而不是等到
// M2.11 备份功能就绪才第一次折叠 WAL。
//
// **为什么不用主池 DB，而是另开一条瞬时连接**：主池是 `SetMaxOpenConns(1)`（8.1），
// TRUNCATE 拿不全锁时会按 `busy_timeout = 5000` 等待最多 5 s，期间 HTTP 请求全部
// 排队 —— 恰好违背 8.1"HTTP 请求始终有一条专属连接"的设计。因此这里采用 8.1 为
// **导出**规定的同一种写法：开一个独立单连接、用完即关。它既不占主池的连接，
// 也不排在 taskDB 的后台任务队列后面。
func (s *Store) startIdleCheckpoint() {
	if s.dbPath == "" {
		return // 没有库路径就无法开独立连接，宁可不动（见 OpenWithMigrations 的唯一调用点）
	}
	s.stopCh = make(chan struct{})
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.idleCheckpointLoop()
	}()
}

// stopIdleCheckpoint 停止循环并**等待其退出**，由 Close 调用。
//
// 幂等：未启动过（stopCh == nil）时直接返回，因此 Close 可以被安全调用多次，
// 也适用于 OpenWithMigrations 在启动循环之前就失败的那个分支。
func (s *Store) stopIdleCheckpoint() {
	if s.stopCh == nil {
		return
	}
	close(s.stopCh)
	s.wg.Wait()
	s.stopCh = nil
}

// idleCheckpointLoop 按 idleCheckpointInterval 触发，失败则按 idleCheckpointRetry 重试。
func (s *Store) idleCheckpointLoop() {
	next := idleCheckpointInterval
	timer := time.NewTimer(next)
	defer timer.Stop()

	for {
		select {
		case <-s.stopCh:
			return
		case <-timer.C:
			if s.truncateOnce() {
				next = idleCheckpointInterval
			} else {
				next = idleCheckpointRetry
			}
			timer.Reset(next)
		}
	}
}

// truncateOnce 执行一次空闲 TRUNCATE，返回是否成功完成。
//
// **失败一律静默**：busy != 0 是**预期内**的情形（此刻不空闲），不是故障；
// 在写操作频繁的白天打 ERROR 会让日志刷屏，反而淹没真问题。
// 真出问题时的可见性由 9.7 的 `GET /api/health`（库大小 / WAL 大小）承担。
func (s *Store) truncateOnce() bool {
	// 用 Background：本循环不属于任何请求，请求 ctx 被取消不应波及它。
	ctx := context.Background()

	d, err := openOne(DSN(s.dbPath))
	if err != nil {
		return false
	}
	defer func() { _ = d.Close() }()

	return CheckpointTruncate(ctx, d) == nil
}
