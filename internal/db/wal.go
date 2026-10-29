package db

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/ncruces/go-sqlite3"
	"github.com/ncruces/go-sqlite3/driver"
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

	// walCheckpointTick 是 WAL 维护循环的**检查**周期，不是 checkpoint 周期。
	//
	// checkpoint 实际多久做一次由下面两个阈值决定。1 s 只决定"多久看一眼攒够没有"：
	// 空转时它只做一次原子读，连 PRAGMA 都不发。
	walCheckpointTick = 1 * time.Second

	// walCheckpointMaxTx 是触发一次 checkpoint 所需的**写事务笔数**。
	//
	// 取 32 是照着原来 `wal_autocheckpoint = 1000`（≈ 4 MB 页）折的：真实的单篇
	// 保存连 FTS 同步与索引更新在内约写 100+ 页，32 笔 ≈ 3–4 MB，与旧阈值同量级。
	//
	// **为什么必须按"攒够"来、而不能按"每秒一次"来**（第 58 轮实测教训）：
	// 一版实现是"每 1 s 无条件 checkpoint"。在本机（数据盘是 5400 rpm 机械盘，
	// 单次 fsync ≈ 110 ms）上压力实测，它反而比 `autocheckpoint = 1000` 更差
	// （p95 128.2 vs 115.8 ms）—— 因为按时间做会把 4 MB 一次的 checkpoint 拆成
	// 每 2 MB 一次，**fsync 次数翻倍**，而那些 fsync 与写事务抢的是同一块盘。
	// 正确的不变量是：**checkpoint 的总 fsync 次数不得高于旧阈值下的次数**，
	// 只把它的位置从请求路径挪到后台。
	walCheckpointMaxTx = 32

	// walCheckpointMaxIdle 是"攒不够也必须做一次"的上限。
	//
	// 没有它，一个每天只写两三笔的场景会让 WAL 无限期留着几帧未回写；而
	// `-wal` 不回写就不能被 TRUNCATE 复用，9.1 的磁盘预估会失真。
	// 60 s 也保证了口径一致的边界：任何时刻 WAL 里未回写的量不超过
	// ~1 分钟（或 32 笔）的写入量。
	walCheckpointMaxIdle = 60 * time.Second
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

// startMaintenance 启动 8.2 要求的两条常驻 WAL 维护循环。
//
// 【第 58 轮】由 startIdleCheckpoint 升级为两条循环，二者职责不同、**不可互相替代**：
//
//	① walCheckpointLoop（1 s 检查 / 攒够 32 笔才做）：`PRAGMA wal_checkpoint(RESTART)`，
//	   把 WAL 内容回写主库**并重置 WAL 头部**，让写者回到文件开头复用空间 ——
//	   这就是"接替 SQLite 的 wal_autocheckpoint"。它存在的前提是
//	   takeOverCheckpointing 已把 `wal_autocheckpoint` 置 0。
//	② idleCheckpointLoop（30 min）：`PRAGMA wal_checkpoint(TRUNCATE)`，把 `-wal`
//	   **文件本身截断**。RESTART 只重置头部、保留文件长度（下次写入可直接复用），
//	   真正把磁盘占用降下来只能靠 TRUNCATE。
//
// **为什么必须有常驻循环**：`wal_autocheckpoint` 只把 WAL 内容回写主库文件，并
// **不复位** `-wal` 文件本身 —— 它到达过的高水位会一直占着磁盘。长时间运行且持续
// 写入时 `-wal` 会一路增长，实际占用远超 9.1 预估的"库文件约 600–700 MB"，
// 这正是 8.2 把"定期 TRUNCATE"列为必做项的原因。
//
// **为什么不等 11.4 的后台任务框架**：8.2 属于 M1.1 的实现范围（15.4），
// 而它只依赖"时间"这一种触发条件 —— 无队列、无进度、无用户可见的取消语义。
// 提前落地可以让 M2 起的每个阶段都跑在"WAL 不膨胀"的前提下，而不是等到
// M2.11 备份功能就绪才第一次折叠 WAL。
//
// **为什么不用主池 DB，而是另开独立连接**：主池是 `SetMaxOpenConns(1)`（8.1），
// 任何一条维护语句只要拿到它，期间 HTTP 请求就全部排队 —— 恰好违背 8.1
// "HTTP 请求始终有一条专属连接"的设计。因此这里采用 8.1 为**导出**规定的同一种
// 写法：开独立单连接、不占主池、也不排在 taskDB 的后台任务队列后面。
// 两条循环都"用时才开、用完即关"：walCheckpointLoop 空转时只做一次原子读，
// 连连接都不开，所以现开现关的开销只在真正 checkpoint 的那一刻付出。
func (s *Store) startMaintenance() {
	if s.dbPath == "" {
		return // 没有库路径就无法开独立连接，宁可不动（见 OpenWithMigrations 的唯一调用点）
	}
	s.stopCh = make(chan struct{})
	s.wg.Add(2)
	go func() {
		defer s.wg.Done()
		s.walCheckpointLoop()
	}()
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

// ─────────────────────────────────────────────────────────────────────────────
// 第 58 轮：应用侧 checkpoint 调度（1.1「单篇保存 P95 < 120 ms」）
// ─────────────────────────────────────────────────────────────────────────────

// takeOverCheckpointing 把 WAL checkpoint 的调度权从 SQLite 的**提交路径**收归应用。
//
// ## 为什么必须接管
//
// `wal_autocheckpoint = 1000` 的语义是"**在某次提交即将返回前**，若 WAL 已积满
// 1000 页（4 MB），就在这条连接的上下文里顺手做一次 checkpoint"。也就是说它是
// **落在请求路径上**的：那一笔保存的 HTTP 响应必须等 4 MB 回写 + fsync 做完。
//
// 第 57 轮在 1 万篇语料上连打 60 次保存的实测：`saves_正文only` P95 = **528 ms**，
// 而 60 次里只有 4 次尖峰（331 / 485 / 400 / 458 ms），每一次都精确对应 `-wal`
// 从 4 MB 水位回落的下一跳 —— 即 autocheckpoint 触发的那一笔。去掉这 4 笔后，
// 其余 56 笔的 P95 在 60 ms 量级（`synchronous = FULL` 下单笔 fsync 的地板）。
//
// 也就是说：**尖峰不是逻辑缺陷，是调度位置错了**。同一个 checkpoint 放到后台，
// 成本一分不少，但用户感觉不到。
//
// ## 为什么这是业界标准做法，而不是本项目的偏方
//
// SQLite 官方文档 *Write-Ahead Logging* 的 "Application-Initiated Checkpointing"
// 一节明确给出这条路径：应用若对延迟敏感，应当关闭自动 checkpoint，改为在**自己
// 选定的时机**执行 `PRAGMA wal_checkpoint`。本项目就是把"自己选定的时机"定为
// "攒够 32 笔写事务（≈ 4 MB，与原阈值同量级）、且不等任何请求"。
//
// 官方示例用的是 PASSIVE，本项目用 RESTART —— 差别只在"回写完成后要不要把 WAL
// 头部重置、让文件空间可复用"，见 walCheckpointOnce 的注释。延迟性质两者相同
// （都不等待 reader），RESTART 额外解决了 `-wal` 只增不减的问题。
//
// 与另外三个选项的对照（这也是 1.1 该条只能这样解的原因）：
//
//	(a) 调大 wal_autocheckpoint（如 20000）：尖峰**频率**降低，但每次的**幅度**
//	    按比例放大（80 MB 一次性回写），仍在请求路径上。这是稀释，不是解决。
//	(c) 降 synchronous = NORMAL：单笔降到 ~12 ms，但 WAL 下提交不 fsync，
//	    断电会丢掉最近若干笔已返回 200 的保存 —— 与 8.2「数据不丢失是第一优先级」
//	    直接冲突，用户已在第 58 轮明确否决。
//	(d) 完全关掉且不做后台 checkpoint：WAL 无限增长，最终一次性折叠时更慢。
//	    方案书 9.6 已有一条实测记录（关闭 autocheckpoint → 3535 ms）证明这个极端
//	    比现状更差。**注意那条记录测的是"导入 2000 篇的最大阻塞"且"关掉后无任何
//	    后台 checkpoint"，与本节方案不是同一件事**，引用时不可混淆。
//
// ## 为什么只对两个池做、而 pragmaStatements 里仍留着 1000
//
// `pragmaStatements` 是**连接初始化契约**（8.1.1），openOne 的 assertPragmas 断言
// 的是"连接刚建立时"的状态，那个 1000 现在充当**安全兜底**：万一某条连接因故障
// 被 database/sql 丢弃重建（`SetConnMaxLifetime(0)` 下正常不会发生），新连接回到
// 自动 checkpoint，最坏退化成第 57 轮的现状，而**不会**退化成"永远不 checkpoint、
// WAL 无限膨胀"。裸入口 Open（烟囱 / 一次性任务）不调本函数，也正需要这份兜底。
func (s *Store) takeOverCheckpointing() error {
	for _, p := range []struct {
		name string
		d    *sql.DB
	}{
		{"主池", s.DB},
		{"任务池", s.TaskDB},
	} {
		if _, err := p.d.Exec("PRAGMA wal_autocheckpoint = 0"); err != nil {
			return fmt.Errorf("%s 关闭自动 checkpoint 失败: %w", p.name, err)
		}
		got, err := pragmaValue(p.d, "wal_autocheckpoint")
		if err != nil {
			return fmt.Errorf("%s 读回 wal_autocheckpoint 失败: %w", p.name, err)
		}
		if got != "0" {
			return fmt.Errorf("%s 的 wal_autocheckpoint = %q，期望 0", p.name, got)
		}
	}
	return nil
}

// walCheckpointLoop 按 walCheckpointTick 检查积压，攒够才执行一次 checkpoint。
//
// **为什么是 RESTART 而不是 FULL / TRUNCATE**：RESTART 与 PASSIVE 一样**从不等待**
// reader —— 拿不到锁就立即返回 busy != 0，能回写多少回写多少；区别是它在回写完成后
// 会把 WAL 头部重置，写者于是能回到文件开头复用空间（PASSIVE 永远不重置，实测
// 400 笔连续保存让 `-wal` 一路涨到 40.4 MB）。FULL 会等待所有 reader 结束，与 8.1 的
// "HTTP 请求始终有一条专属连接"相冲突；TRUNCATE 相当于 RESTART 加一次文件截断，
// 截断的职责已由 idleCheckpointLoop 承担，不必在这里重复做。
//
// **连接"用时才开、用完即关"**：空转时循环只做一次原子读、根本不碰数据库，
// 所以现开现关的开销只在真正 checkpoint 的那一刻付出（一次 open ≈ 几十微秒，
// 相对一次 checkpoint 的毫秒级 I/O 可忽略）；也避免长期占着一条库连接。
//
// **连接坏了就丢掉重建**：本循环的唯一退出条件是 stopCh。任何一次 SQL 错误都只
// 丢弃本次连接、不退出 —— 一次瞬时 I/O 错误不该让 WAL 从此不再被折叠。
func (s *Store) walCheckpointLoop() {
	ticker := time.NewTicker(walCheckpointTick)
	defer ticker.Stop()

	lastSeq := txSeq.Load()
	lastAt := time.Now()

	for {
		select {
		case <-s.stopCh:
			return
		case <-ticker.C:
			// dirty = 上次 checkpoint 之后新提交的写事务笔数。
			cur := txSeq.Load()
			dirty := cur - lastSeq
			if dirty == 0 {
				continue // 没有新写入：连连接都不开
			}
			// 攒够 32 笔，或者已经等了 60 s —— 两个条件满足其一才动手。
			if dirty < walCheckpointMaxTx && time.Since(lastAt) < walCheckpointMaxIdle {
				continue
			}
			d, err := openPlain(s.dbPath)
			if err != nil {
				continue // 下一跳再试，不做日志（与 truncateOnce 同一纪律）
			}
			err = walCheckpointOnce(d)
			_ = d.Close() // 用完立刻放掉连接，不留在 WAL 上占着
			if err != nil {
				continue // 不推进 lastSeq：下次重试同一批
			}
			// 只在**成功**之后推进基线：失败时保持原值，下一跳会重试。
			lastSeq = cur
			lastAt = time.Now()
		}
	}
}

// walCheckpointOnce 执行一次 `PRAGMA wal_checkpoint(RESTART)`，返回值是
// (busy, log, checkpointed)。
//
// ## 为什么是 RESTART 而不是 PASSIVE（第 58 轮实测）
//
// PASSIVE 只把帧回写到主库，**从不重置 WAL 头部** —— 写者仍从 `mxFrame` 之后追加，
// `-wal` 文件只增不减。实测：400 笔连续保存让 `-wal` 从 0 涨到 40.4 MB，期间
// 无论回写多少次都不复用。SQLite 里只有 `RESTART` / `TRUNCATE` 两档在回写完成后
// 会把 `mxFrame` 归零（`walRestartHdr`），写者才回到文件头部复用空间。
//
// 选 RESTART 而不是 TRUNCATE 的理由：TRUNCATE 要多做一次文件截断（把文件缩到 0，
// 下次写入再扩），对已回写的数据是重复劳动；而且把文件缩到 0 会让下一次写入立刻
// 触发一次文件扩展。RESTART 只重置头部、保留文件长度，正好是"能复用"就够。
// 文件真正缩小的职责归 idleCheckpointLoop 的 30 min TRUNCATE（9.1 的磁盘预估）。
//
// ## 为什么它不会阻塞写事务
//
// RESTART 需要"此刻没有 reader 在读旧帧"。本连接不设 busy_timeout（openPlain 不执行
// PRAGMA，驱动默认 0），**拿不到就立即返回 busy=1**，绝不会像 FULL 那样等满 5 s。
// busy != 0 时本次仍完成了能做的回写，只是没重置头部 —— 下一次再试即可。
//
// 三个返回值的含义：
//   - busy != 0：此刻有活跃 reader，本次未完成重置 —— **正常情形**，不是错误；
//   - log == 0：WAL 为空，SQLite 立即返回、不做 fsync；
//   - log == checkpointed：已全部回写。
//
// 只有 SQL 本身失败（连接被关、库文件不可读）才返回 error。
func walCheckpointOnce(d *sql.DB) error {
	var busy, log, checkpointed int
	return d.QueryRow("PRAGMA wal_checkpoint(RESTART)").Scan(&busy, &log, &checkpointed)
}

// openPlain 开一条**不执行任何初始化**的辅助连接，供 WAL 维护使用。
//
// 与 openOne 的区别：不注册 FTS5 / cjk_bigram 分词器、不执行 pragmaStatements。
// 理由有二：
//   - WAL 维护不碰 FTS，注册分词器是纯粹的浪费；
//   - `PRAGMA journal_mode = WAL` 会把模式**写进数据库文件头**。对已经打开的库它
//     是空操作，但"维护连接也不该有写文件头的可能"是更稳的约束。
//
// 与 connection.go 的 openForVerify 刻意保持两份实现而不是抽公共函数：那个函数的
// 契约是"不得改变被校验的备份副本"（5.12.3），语义边界完全不同，
// 合并成一个函数会让后来者无法判断改动会影响哪一边。
func openPlain(dbPath string) (*sql.DB, error) {
	d, err := driver.Open(DSN(dbPath), func(*sqlite3.Conn) error { return nil })
	if err != nil {
		return nil, err
	}
	d.SetMaxOpenConns(1)
	d.SetMaxIdleConns(1)
	d.SetConnMaxLifetime(0)
	return d, nil
}
