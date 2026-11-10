// Command notes-server —— 原生部署的单体服务（11.4.1：唯一部署形态）。
//
// 启动流程严格按 11.4.2 的"首次启动统一行为"：**全程不退出、不启动失败**。
// 用户下载解压后直接双击，即使目录只读、密钥无处落盘，也要能进 /setup 完成初始化。
//
// 业务逻辑一律不在本文件展开：配置在 internal/config，路由在 internal/routes，
// 业务在 internal/services，HTTP 编排在 internal/handlers。
package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"notes/internal/apierr"
	"notes/internal/config"
	"notes/internal/db"
	"notes/internal/jobs"
	"notes/internal/routes"
	"notes/internal/services"
	"notes/internal/util"
	"notes/web"

	// 11.2.4：Windows 没有 /usr/share/zoneinfo，缺此包 time.LoadLocation 会失败，
	// 日历与写作统计全部错乱。统一 embed（约 +450 KB）让二进制在任意平台自洽。
	_ "time/tzdata"
)

// autoBackup 是 5.12 的自动备份判定，由调度器每 30 min 调一次。
//
// 判定条件（方案书"调度口径"第 2 条）**两个同时满足**才真正执行：
//
//	① 距上次成功备份 ≥ backup_interval_hours；
//	② 当前时刻落在用户时区的低峰窗口内（03:00–03:59，由 InWindow 保证）。
//
// 第 3 条"启动时补一次"由调度器的 Start(force) 覆盖：force 时忽略窗口，
// 但**本函数仍校验间隔** —— 否则每次开机都会无谓地备份一次。
// 反过来也成立：服务只在白天运行时永远等不到 03:00，靠启动补备份兜底，
// 这是方案书明确接受的行为（备份频率实际等于开机频率）。
func autoBackup(ctx context.Context, d *sql.DB, cfg *config.Config) error {
	// 【第五十九轮】兜底默认值从 true 改为 **false**（用户要求"程序默认不备份"）。
	//
	// 这一行和 003 / 008 两条迁移是**两处不同的来源**，必须一起改：迁移管"库里的
	// 默认行"，这里管"读不到该键时怎么办"（键被删、老库未应用迁移、读失败）。
	// 只改迁移不改这里，"默认不备份"在最该生效的异常路径上不成立 ——
	// 而 jobs.Start 的首次 force tick 会忽略 03:00 窗口，代价是"一启动就备份一份"。
	if !services.PrefBool(ctx, d, "backup_enabled", false) {
		return nil
	}
	dir := services.ResolveBackupDir(ctx, d, cfg.DataDir)
	last, ok := services.LastSuccessfulBackup(dir)
	interval := services.PrefInt(ctx, d, "backup_interval_hours", 24)
	if ok {
		elapsed := time.Since(last)
		if elapsed < time.Duration(interval)*time.Hour {
			return nil // 间隔未到
		}
	}
	env := services.BackupEnv{DataDir: cfg.DataDir, BackupDir: dir}
	_, ae := services.StartBackup(ctx, d, env, services.NowISO())
	if ae != nil {
		// 已在执行中不算错误（手动备份撞上自动备份是正常情形）
		if ae.Code == apierr.BackupInProgress {
			return nil
		}
		return ae
	}
	log.Printf("已触发自动备份（上次成功备份距今超过 %d 小时）", interval)
	return nil
}

// resetPassword 实现 `reset-password <newPassword>` 子命令（5.1）。
//
// 不校验旧密码（场景就是忘了密码），但**同样递增 token_version**、同样走迁移与
// 启动自检，因此不会把一个坏库写得更坏。
func resetPassword(args []string) error {
	if len(args) != 1 || args[0] == "" {
		return errors.New("用法: reset-password <newPassword>")
	}
	ctx := context.Background()

	// 配置仍需按 11.4.2 的分层解析（DATA_DIR 可能来自配置文件）。
	// 这里不传 CLI 覆盖：子命令只接受一个位置参数。
	cfg, err := config.Load("", "")
	if err != nil {
		return err
	}
	store, err := db.OpenWithMigrations(ctx, cfg.DataDir)
	if err != nil {
		return fmt.Errorf("打开数据库失败: %w", err)
	}
	defer func() { _ = store.Close() }()

	if err := services.ForceResetPassword(ctx, store.DB, args[0], services.NowISO()); err != nil {
		if errors.Is(err, services.ErrNotInitialized) {
			return errors.New("尚未设置密码：请先启动服务并通过 /setup 设置，或设置 ADMIN_INITIAL_PASSWORD")
		}
		return err
	}
	fmt.Println("密码已重置，token_version 已递增（所有设备需重新登录）")
	return nil
}

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	// 5.1 / 11.4.2 的 **CLI 子命令**：`reset-password <newPassword>`。
	//
	// 必须**先于 flag.Parse() 处理**：`reset-password xxx` 不是 flag，
	// 交给 flag 解析会报 "flag provided but not defined" 并打印用法后退出。
	//
	// 该子命令连接数据库更新 password_hash 与 token_version 后**直接退出，
	// 不启动 HTTP 服务**（5.1 明文）。11.2.3：文件名带平台后缀，故这里按
	// `./notes-server-<GOOS>-<GOARCH> reset-password <newPassword>` 调用。
	if len(os.Args) > 1 && os.Args[1] == "reset-password" {
		return resetPassword(os.Args[2:])
	}

	// 【第八十轮】`restore --from <归档>`：停服状态下从备份归档还原数据目录。
	//
	// 同样必须先于 flag.Parse()：`restore --from x.zip` 里的 `--from` 不能
	// 交给顶层 flag 解析（那里没有这个 flag）。返回错误即代表**没有改动任何数据**
	// 或以回滚副本的形式留了现场，所以直接退出即可，不启动 HTTP 服务。
	if len(os.Args) > 1 && os.Args[1] == "restore" {
		return restoreCommand(os.Args[2:])
	}

	// 11.4.2：CLI 参数优先级最高（临时调试、一次性覆盖）。
	cliPort := flag.String("port", "", "监听端口（覆盖配置文件与环境变量）")
	cliDataDir := flag.String("data-dir", "", "数据目录（覆盖配置文件与环境变量）")
	flag.Parse()

	// 配置分层：CLI > 环境变量 > notes-server.env > 内置默认值。
	cfg, err := config.Load(*cliPort, *cliDataDir)
	if err != nil {
		return err
	}

	ctx := context.Background()

	// 打印实际生效的数据目录。
	//
	// 【审查修正 M3.2-R19】11.4.2 规定 `./data` 以**可执行文件所在目录**为基准。
	// 这对"解压后双击 exe"是正确且必要的（数据就在 exe 旁边），但对 `go run`
	// 开发模式是反直觉的：Go 把二进制编译到**临时目录**，于是 `./data` 落在
	// `AppData\Local\Temp\go-build...\`，**每次 go run 都是一个新的临时目录**
	// —— 现象是"重启后又要重设密码、笔记全没了"，极易被误判成数据损坏或代码 bug。
	//
	// 打印一行即可让该行为自解释，成本近乎为零。行业惯例也是启动时回显关键配置。
	log.Printf("数据目录 DATA_DIR = %s", cfg.DataDir)

	// 5.12.5：`DATA_DIR` 不得位于网络文件系统。
	//
	// **【审查修正 M2.11-B1｜检测必须在建库之前】** 原先这段放在
	// `OpenWithMigrations` **之后**：那一刻数据库文件、迁移、乃至迁移前的备份
	// 目录都已经在网络盘上落了地。等检测报出来，用户改到本地磁盘后，
	// 网络盘上仍留着一个用 WAL 写过的库（正是本节要防止的东西），
	// 而迁移前备份也会写到网络盘。阻断的意义是"别在这上面落第一个字节"，
	// 放到建库之后就只剩"打印一句话"了。
	//
	// SQLite 官方明确说明 WAL 模式不适用于网络文件系统：`-shm` 依赖的共享内存与
	// POSIX 建议锁在 NFS / SMB 上语义不可靠，可能直接导致数据库损坏。
	//
	// 检测本身失败（平台不支持 / 系统调用出错）→ **只打 WARN 不阻断**：宁可漏过
	// 一次，也不能因为一个探测把用户的服务卡在启动不了的状态。
	if netFS, err := util.OnNetworkFS(cfg.DataDir); err != nil {
		log.Printf("WARN: 无法检测 DATA_DIR 是否为网络文件系统（继续启动）: %v", err)
	} else if netFS {
		return fmt.Errorf("DATA_DIR（%s）位于网络文件系统：SQLite WAL 在此类文件系统上可能损坏数据库。"+
			"请改到本地磁盘，或改用块存储（iSCSI / FC）挂载", cfg.DataDir)
	}

	// 打开数据库并执行迁移（8.4）+ 启动自检（8.3，含分词器注册与 FTS 触发器检查）。
	store, err := db.OpenWithMigrations(ctx, cfg.DataDir)
	if err != nil {
		return fmt.Errorf("打开数据库失败: %w", err)
	}
	defer func() { _ = store.Close() }()

	// 5.12.3：启动时执行 `PRAGMA quick_check`，非 ok 即**启动失败**。
	//
	// 不得带病启动：在坏库上继续写入会把损坏范围扩大到原本完好的页。
	// 用 quick_check 而非 integrity_check：后者在 1 万篇库上耗时数秒到数十秒，
	// 而启动是每次开机都要走的路径；目标是"别在坏库上继续写"，quick_check 足够。
	if res, err := db.QuickCheck(ctx, store.DB); err != nil {
		return fmt.Errorf("启动自检（quick_check）失败: %w", err)
	} else if res != "ok" {
		return fmt.Errorf("数据库文件已损坏（quick_check=%q）。请从 backups/ 恢复（见 5.12.4）："+
			"先整个复制一份 DATA_DIR 留作取证，再用 backup-<时间戳>/notes.db 替换 notes.db，"+
			"并删除 -wal 与 -shm 后重启。数据目录：%s", res, cfg.DataDir)
	}

	// 9.7 运行期自检：容量告警（库 > 3 GB 或笔记 > 50,000）。
	//
	// 只打印、不阻断 —— 越界仍能正常使用，只是提醒该归档与备份了。
	// 放在 quick_check 之后、业务初始化之前：库若已损坏，前面已经 return，
	// 不会走到这里去读一个坏库的统计。
	var noteCount int64
	if err := store.DB.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM notes WHERE deleted_at IS NULL`).Scan(&noteCount); err == nil {
		dbBytes, _ := db.FileSizes(db.DBPathOf(cfg.DataDir))
		if w := db.CapacityWarning(dbBytes, noteCount); w != "" {
			log.Printf("[capacity] %s", w)
		}
	}

	// 5.15.3：四份内置模板在首次启动写入（按 name 判重，幂等）。
	now := services.NowISO()
	if err := services.EnsureBuiltinTemplates(ctx, store.DB, now); err != nil {
		return fmt.Errorf("写入内置模板失败: %w", err)
	}

	// 5.2 + 7.4：收件箱系统文件夹（M2.1），并把 id 写进 preferences.inbox_folder_id。
	if _, err := services.EnsureInboxFolder(ctx, store.DB, now); err != nil {
		return fmt.Errorf("创建收件箱系统文件夹失败: %w", err)
	}

	// 【第 31 轮 · 迁移自愈】把 `attachments.filepath` 对齐到**本次**的 DATA_DIR。
	//
	// 这一列存的是绝对路径。换机器 / 换挂载点之后（`D:\data` → `/srv/gnote/data`），
	// 库里每条路径都指向旧位置：内容端点直接 os.Open 旧路径 ⇒ **全部附件 404**
	// （界面是"图片全裂"，而标题正文搜索都正常，极难判断病因）；磁盘对账的
	// 基线校验也会因此整轮放弃 ⇒ 清理任务永久跳过、磁盘只增不减且不报错。
	//
	// `restore --from` 与"拷走整个数据目录"都是逐字节搬库，不会碰这一列，所以
	// 这在迁移场景里是**必然**发生的。放在这里（迁移之后、定时任务之前）：
	// 越早越好，而且必须在任何一次磁盘对账之前完成，否则首轮对账会误判。
	//
	// 失败**不阻断启动**：这只是"让路径更好"的自愈动作，磁盘上文件还在，
	// 用户至少能打开应用；阻断启动反而把"图片裂了"升级成"服务起不来"。
	if n, err := services.RebaseAttachmentPaths(ctx, store.DB, cfg.DataDir); err != nil {
		log.Printf("WARN: 附件路径重定位失败（继续启动，附件可能暂时无法访问）: %v", err)
	} else if n > 0 {
		log.Printf("附件路径已重定位到当前数据目录：%d 条（数据目录移动过）", n)
	}

	// ── 定时任务（internal/jobs：备份、清理、版本裁剪）───────────────────
	//
	// 【审查修正 M2.8-R1】5.10 要求孤儿清理"执行者固定为定时任务，每天 04:00
	// （用户时区）一次"，原实现只在启动时跑一次 —— 长期不重启的服务永远不清理，
	// 磁盘只增不减。这里按方案书目录树预留的 internal/jobs 落地调度宿主，
	// 并把 5.8.2 的每日统计清理（方案书同为"启动时 + 每 24 h"）一并注册，
	// 避免两个清理各起一个 ticker、让 04:00 与 03:00 的错峰无从落实。
	//
	// 后台清理走 **TaskDB**（8.1 把"清理"划入任务池），不与 HTTP 请求争主池连接。
	// Start 同步跑一轮（等同 5.12 的"启动时补一次"），再起 30 min 判定循环。
	sched := jobs.New(
		func(c context.Context) *time.Location { return services.UserLocation(c, store.TaskDB) },
		// 【第十九轮 · P2】版本历史裁剪（5.9「启动时 + 每 24 h」，5.12 任务清单亦列）。
		//
		// 此前**只有**保存 / 恢复时的按篇裁剪（`pruneVersions`），长期不编辑的笔记
		// 再也等不到保存动作 ⇒ 版本行永不过期，`history_retain_days` 调小也不生效。
		//
		// 排在整组清理的最前面：被裁掉的版本会带走一部分"附件仍被历史版本引用"的
		// 保护，紧随其后的孤儿附件清理（同一轮 30 min 判定内未必重跑，但下次 04:00
		// 会）才能看到这批失去引用的附件。与 PruneTrash → 孤儿清理 是同一条约束。
		&jobs.DailyJob{
			Name: "版本历史裁剪（5.9，04:00）",
			Hour: 4,
			Run: func(c context.Context) error {
				res, err := services.PruneAllVersions(c, store.TaskDB, services.NowISO())
				if err != nil {
					return err
				}
				if res.ByAge > 0 || res.ByMax > 0 {
					log.Printf("版本裁剪：过期 %d 条、超量 %d 条", res.ByAge, res.ByMax)
				}
				return nil
			},
		},
		// 【第六十五轮 · 补缺】回收站到期清理。**必须排在孤儿附件清理之前**：
		// 它会给"超过保留期"的笔记打上 `orphaned_at`（然后把笔记删掉），
		// 紧接着跑的附件清理才可能在同一轮里看到这批新孤儿。顺序反了不会出错
		// （孤儿有 30 天缓冲），但会让每批附件的释放晚一天。
		//
		// 这个任务此前只写在方案书 5.2.2 与回收站界面的文案里（"剩余 N 天自动
		// 清理"），**代码里不存在** —— 删掉的笔记其实永远不会被清走。
		&jobs.DailyJob{
			Name: "回收站到期清理（5.2.2，04:00）",
			Hour: 4,
			Run: func(c context.Context) error {
				n, err := services.PruneTrash(c, store.TaskDB, services.NowISO())
				if err != nil {
					return err
				}
				if n > 0 {
					log.Printf("已清理 %d 篇超过保留期的回收站笔记", n)
				}
				return nil
			},
		},
		&jobs.DailyJob{
			Name: "孤儿附件清理（5.10，04:00）",
			Hour: 4,
			Run: func(c context.Context) error {
				res, err := services.PruneOrphanAttachments(c, store.TaskDB, services.NowISO())
				if err != nil {
					return err
				}
				if res.Deleted > 0 || res.Marked > 0 {
					log.Printf("已清理 %d 个孤儿附件（释放 %d 字节），补记 %d 条漏标",
						res.Deleted, res.Freed, res.Marked)
				}
				/*
				 * 【第十七轮 · A10】磁盘对账：删掉 uploads/ 下"库里没有任何行
				 * 指向它"的物理文件。
				 *
				 * 库内删行已经有 removeIfUnreferenced 兜底（失败还会把行补回），
				 * 但反过来"盘上有文件、库里没行"没有任何任务会扫到 —— 上传中途
				 * 崩溃、进程被强杀、早期实现的遗留都会留下永久垃圾，用户看到的
				 * 是"占用越来越大、附件列表里却找不到"。
				 *
				 * 放在清理之后：同一轮里刚被删的行对应的文件应该已经不在，
				 * 即使还在也会被这次对账顺带扫掉（有 24h 宽限期兜底）。
				 */
				sw, serr := services.SweepOrphanFiles(c, store.TaskDB, cfg.DataDir)
				if serr != nil {
					// 不升级为任务失败：路径基线不符时宁可跳过（见函数内的安全阀）。
					log.Printf("WARN: 磁盘孤儿文件对账未执行: %v", serr)
				} else if sw.Deleted > 0 {
					log.Printf("已清理 %d 个无库内记录的磁盘文件（释放 %d 字节，跳过 %d 个宽限期内文件）",
						sw.Deleted, sw.Freed, sw.Skipped)
				}
				return nil
			},
		},
		&jobs.DailyJob{
			Name: "每日统计清理（5.8.2）",
			Hour: 4,
			Run: func(c context.Context) error {
				n, err := services.PruneDailyStats(c, store.TaskDB, services.NowISO())
				if err != nil {
					return err
				}
				if n > 0 {
					log.Printf("已清理 %d 条过期每日统计", n)
				}
				return nil
			},
		},
		&jobs.DailyJob{
			// 5.12 自动备份：与 04:00 的清理错开（方案书要求"与备份 03:00 错开"）。
			Name: "自动备份（5.12，03:00 低峰）",
			// 窗口是**恰好** 03:00–03:59，不是"已过 03:00"—— 后者会把 04:00 之后
			// 的每一次判定都算进窗口，与"低峰时段"的本意不符。
			InWindow: func(t time.Time) bool { return t.Hour() == 3 },
			Run: func(c context.Context) error {
				return autoBackup(c, store.DB, cfg)
			},
		},
	)
	sched.Start(ctx)
	defer sched.Stop()

	// 5.5.2：内存倒排表在**启动时一次性全量加载**（1 万篇约 1.5 万个 key，< 5 MB）。
	// 之后由单篇保存路径增量维护；导入完成后必须再调一次 RebuildMentionIndex（5.5.3）。
	if err := services.RebuildMentionIndex(ctx, store.DB); err != nil {
		return fmt.Errorf("构建提及倒排表失败: %w", err)
	}

	// 11.4.2：ADMIN_INITIAL_PASSWORD 非空且库中无 password_hash → 直接用它初始化，
	// 跳过 /setup（供自动化部署与 CI）。
	if cfg.AdminInitialPassword != "" {
		st, err := services.LoadUserState(ctx, store.DB)
		if err != nil {
			return err
		}
		if !st.Initialized {
			if err := services.Setup(ctx, store.DB, cfg.AdminInitialPassword, now); err != nil {
				return fmt.Errorf("按 ADMIN_INITIAL_PASSWORD 初始化失败: %w", err)
			}
			log.Println("已按 ADMIN_INITIAL_PASSWORD 设置初始密码，跳过 /setup")
		}
	}

	// 进入首次设置模式时不退出，只提示（11.4.2 第 4 步）。
	st, err := services.LoadUserState(ctx, store.DB)
	if err != nil {
		return err
	}
	if !st.Initialized {
		log.Println("尚未设置密码：访问任意页面将重定向到 /setup")
	}
	if !cfg.CookieSecure {
		log.Println("WARN: COOKIE_SECURE=false —— 仅应在本机 / 局域网 HTTP 部署时使用")
	}

	engine := routes.New(routes.Deps{
		DB:     store.DB,
		Secret: cfg.JWTSecret,
		Cfg:    cfg,
		Dist:   web.Dist(),
	})

	// 优雅退出：收到 SIGINT/SIGTERM 后给在途请求 5 秒收尾，再关闭数据库。
	// 这是自托管软件的基本礼貌 —— 直接杀进程会让"正在保存"的请求写到一半。
	//
	// 超时（ReadTimeout / WriteTimeout / IdleTimeout）在 M4.4 统一收口（第 10 章），
	// 此处不设，避免与后续的安全加固重复定义。
	srv := &http.Server{Addr: cfg.Addr(), Handler: engine}
	errCh := make(chan error, 1)
	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
			return
		}
		errCh <- nil
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)

	select {
	case err := <-errCh:
		if err != nil {
			return fmt.Errorf("监听 %s 失败: %w", cfg.Addr(), err)
		}
	case sig := <-stop:
		log.Printf("收到信号 %v，正在优雅退出…", sig)
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			log.Printf("WARN: 关闭 HTTP 服务时出错: %v", err)
		}
	}

	log.Printf("notes-server 已停止")
	return nil
}
