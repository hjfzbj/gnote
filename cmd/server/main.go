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
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"notes/internal/config"
	"notes/internal/db"
	"notes/internal/jobs"
	"notes/internal/routes"
	"notes/internal/services"
	"notes/web"

	// 11.2.4：Windows 没有 /usr/share/zoneinfo，缺此包 time.LoadLocation 会失败，
	// 日历与写作统计全部错乱。统一 embed（约 +450 KB）让二进制在任意平台自洽。
	_ "time/tzdata"
)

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

	// 打开数据库并执行迁移（8.4）+ 启动自检（8.3，含分词器注册与 FTS 触发器检查）。
	store, err := db.OpenWithMigrations(ctx, cfg.DataDir)
	if err != nil {
		return fmt.Errorf("打开数据库失败: %w", err)
	}
	defer func() { _ = store.Close() }()

	// 5.15.3：四份内置模板在首次启动写入（按 name 判重，幂等）。
	now := services.NowISO()
	if err := services.EnsureBuiltinTemplates(ctx, store.DB, now); err != nil {
		return fmt.Errorf("写入内置模板失败: %w", err)
	}

	// 5.2 + 7.4：收件箱系统文件夹（M2.1），并把 id 写进 preferences.inbox_folder_id。
	if _, err := services.EnsureInboxFolder(ctx, store.DB, now); err != nil {
		return fmt.Errorf("创建收件箱系统文件夹失败: %w", err)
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
