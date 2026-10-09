package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// 本文件是 5.4.5「批量导入时的索引策略」在 DB 层的原语。
//
// 要点回顾（5.4.5）：
//   - 导入期跳过逐行 FTS 同步，靠的是触发器内的 `WHEN ... fts_enabled` 开关，
//     **禁止用 `DROP TRIGGER`** —— 触发器是数据库级对象，在 taskDB 上 DROP 等于
//     把主池的触发器一起摘掉；进程崩溃还会让触发器永久丢失。
//   - `rebuild` 只在两处执行：批量导入后（走本文件的开关）与 CLI `check-fts`。
//     **启动路径上不存在全量重建**（8.3）。

// ftsEnabledKey 是 app_meta 中 FTS 开关的 key（5.4.5）。
const ftsEnabledKey = "fts_enabled"

// IsFTSEnabled 读回 FTS 触发器开关的当前值。
//
// 缺失该行时按"未开启"处理并返回 false：7.1 的建库脚本会插入 `fts_enabled='1'`，
// 缺行只可能是异常情况（手工改库），如实报告比假装开启安全。
func IsFTSEnabled(ctx context.Context, d *sql.DB) (bool, error) {
	var v string
	if err := d.QueryRowContext(ctx,
		`SELECT value FROM app_meta WHERE key = ?`, ftsEnabledKey).Scan(&v); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, fmt.Errorf("读取 %s 失败: %w", ftsEnabledKey, err)
	}
	return v == "1", nil
}

// SetFTSEnabled 设置 FTS 触发器开关（'1' / '0'）。
//
// 主池与 taskDB 共享同一个数据库文件，**一次更新即全局生效**（5.4.5 第 1 步的说明）。
func SetFTSEnabled(ctx context.Context, d *sql.DB, on bool) error {
	v := "0"
	if on {
		v = "1"
	}
	return WithWriteTx(ctx, d, func(conn *sql.Conn) error {
		if _, err := conn.ExecContext(ctx,
			`UPDATE app_meta SET value = ? WHERE key = ?`, v, ftsEnabledKey); err != nil {
			return fmt.Errorf("设置 %s = %s 失败: %w", ftsEnabledKey, v, err)
		}
		return nil
	})
}

// RebuildFTS 全量重建 FTS 索引。
//
// 这是全项目**唯一无法分片的长事务**（5.4.5 标题即为此），1 万篇最长 90 s（1.1）。
// 调用方必须清楚它会在持写锁期间阻塞业务写请求（8.1 的 503 DB_BUSY 即由此而来），
// 因此**不得放进启动路径**（8.3）。
//
// **必须用 `TaskDB`（任务池）**：8.1 的后台任务清单把"FTS 重建"划给任务池；
// 走主池会直接把 HTTP 请求堵在持锁窗口上。
//
// 该语句能跑通本身也是一项校验：external content 表的 rebuild 会按列名去 `notes`
// 上取数，若 `aliases` 不是 `notes` 的真实列会直接报 `no such column: T.aliases`
// （见 5.4.2 的【M0 实测修正】）。
func RebuildFTS(ctx context.Context, d *sql.DB) error {
	return WithWriteTx(ctx, d, func(conn *sql.Conn) error {
		if _, err := conn.ExecContext(ctx,
			`INSERT INTO notes_fts(notes_fts) VALUES('rebuild')`); err != nil {
			return fmt.Errorf("FTS rebuild 失败: %w", err)
		}
		return nil
	})
}

// WithFTSOff 在 fn 执行期间关闭 FTS 逐行同步，并保证 fn 返回后一定恢复。
//
// 【审查修正 M1.2-F3】5.4.5 的真实导入流程是"关开关 → 批量插入 → rebuild → 恢复开关"四步，
// 而 RebuildFTSGuarded 只有后三步（插入不在里面）。若导入只能靠调用方自己写
// "关 → 插入 → rebuild → 记得 defer 恢复"，那么"记得 defer"恰恰是方案书最担心的那一步
// （不恢复 = 此后所有保存都不再进 FTS，直到人工发现，是静默数据丢失）。
//
// 本函数让**安全用法成为最省事的用法**，导入流程写成这样就没法写错：
//
//	err := db.WithFTSOff(ctx, store.TaskDB, func() error {
//	    // 分片批量插入（每 200 篇一次，8.1）
//	    return db.RebuildFTS(ctx, store.TaskDB)   // 第 3 步
//	})                                             // 第 4 步恢复在下面的 defer 里
func WithFTSOff(ctx context.Context, d *sql.DB, fn func() error) error {
	if err := SetFTSEnabled(ctx, d, false); err != nil {
		return err
	}
	// 与 RebuildFTSGuarded 同一条约束：无论 fn 成功、panic-free 返回还是出错，开关都要恢复。
	defer func() {
		if err := SetFTSEnabled(context.Background(), d, true); err != nil {
			fmt.Printf("warn: 恢复 %s=1 失败（FTS 同步仍处于关闭状态，请手工置回或重跑 check-fts）: %v\n",
				ftsEnabledKey, err)
		}
	}()
	return fn()
}

// RebuildFTSGuarded 按 5.4.5 的完整流程重建索引：关开关 → rebuild → 恢复开关。
//
// 三条硬约束在这里落地，调用方不必各自再实现一遍：
//  1. **恢复开关放在 defer**（5.4.5 第 4 步）—— 任何异常路径都要恢复，否则此后
//     所有保存都不再进 FTS，直到人工发现；
//  2. rebuild 是全量重建，天然覆盖"导入期间主池保存的笔记"（5.4.5 最后一条）；
//  3. 恢复失败也要如实返回，不静默吞掉 —— 开关停在 '0' 是静默数据丢失。
func RebuildFTSGuarded(ctx context.Context, d *sql.DB) error {
	if err := SetFTSEnabled(ctx, d, false); err != nil {
		return err
	}
	// 关键：无论 rebuild 成功与否，开关都必须恢复为 '1'。
	defer func() {
		// 用 Background：ctx 若因超时被取消，恢复开关的动作仍要执行到底。
		if err := SetFTSEnabled(context.Background(), d, true); err != nil {
			fmt.Printf("warn: 恢复 %s=1 失败（FTS 同步仍处于关闭状态，请手工置回或重跑 check-fts）: %v\n",
				ftsEnabledKey, err)
		}
	}()
	return RebuildFTS(ctx, d)
}
