package db

// 5.12.3 完整性校验：「备份不校验等于没有备份」。
//
// SQLite 文件可以"复制成功"但内容已坏；只有打开它跑一遍检查才知道。
// 本包提供两处入口：
//   - QuickCheck：对**正在使用的库**跑 `PRAGMA quick_check`（启动自检，5.12.3 表第 1 行）；
//   - VerifyBackupCopy：对**备份副本**跑 `quick_check` + `foreign_key_check`
//     （5.12.3 表第 2 行，标记成功与轮换的前置条件）。

import (
	"context"
	"database/sql"
	"fmt"
)

// QuickCheck 对库执行 `PRAGMA quick_check`，返回其原始结果串（正常为 "ok"）。
//
// 为什么启动用 `quick_check` 而不是完整的 `integrity_check`：后者会逐行校验所有
// 内容与索引的一致性，在 1 万篇 × 5 KB 的库上耗时可能达数秒到数十秒，而启动是
// 每次开机都要走的路径。目标是"别在坏库上继续写"，`quick_check` 已足够达成；
// 深度检查交给备份后的副本（那里有充足时间，且不影响启动）。
func QuickCheck(ctx context.Context, d *sql.DB) (string, error) {
	var result string
	if err := d.QueryRowContext(ctx, "PRAGMA quick_check").Scan(&result); err != nil {
		return "", fmt.Errorf("执行 quick_check 失败: %w", err)
	}
	return result, nil
}

// SchemaVersionOf 读一个**离线**数据库文件的 user_version。
//
// 用途：`notes-server restore` 在替换数据库**之前**判断这份归档来自哪个版本。
// 本程序只允许升序（Migrate 对 `current > target` 直接拒绝启动），所以若把一份
// 更新版本的归档换进去，服务下次启动会失败，而那时用户的旧库已经被改名了 ——
// 必须在替换前就问清楚。
//
// 用与校验同一个 openForVerify：只读、不改写被检查的文件。
func SchemaVersionOf(path string) (int, error) {
	d, err := openForVerify(path)
	if err != nil {
		return 0, fmt.Errorf("打开数据库失败: %w", err)
	}
	defer func() { _ = d.Close() }()
	var v int
	if err := d.QueryRow("PRAGMA user_version").Scan(&v); err != nil {
		return 0, fmt.Errorf("读取 schema 版本失败: %w", err)
	}
	return v, nil
}

// VerifyBackupCopy 对备份副本执行 5.12.3 要求的**两项**检查，全部通过才返回 nil。
//
// 两个都要跑：`quick_check` 只查结构与索引一致性，**不检测外键违规**；
// `foreign_key_check` 查的是另一回事。
//
// 用 openForVerify 打开而不是 openOne：副本必须保持 VACUUM INTO 产出的原样，
// 校验动作不得改写被校验物（verify must not mutate）。
func VerifyBackupCopy(ctx context.Context, copyPath string) error {
	d, err := openForVerify(copyPath)
	if err != nil {
		return fmt.Errorf("打开备份副本失败: %w", err)
	}
	defer func() { _ = d.Close() }()

	var result string
	if err := d.QueryRowContext(ctx, "PRAGMA quick_check").Scan(&result); err != nil {
		return fmt.Errorf("对备份副本执行 quick_check 失败: %w", err)
	}
	if result != "ok" {
		return fmt.Errorf("备份副本 quick_check = %q", result)
	}

	rows, err := d.QueryContext(ctx, "PRAGMA foreign_key_check")
	if err != nil {
		return fmt.Errorf("对备份副本执行 foreign_key_check 失败: %w", err)
	}
	defer func() { _ = rows.Close() }()
	n := 0
	for rows.Next() {
		n++
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("遍历 foreign_key_check 结果失败: %w", err)
	}
	if n > 0 {
		return fmt.Errorf("备份副本 foreign_key_check 报出 %d 行违规", n)
	}
	return nil
}
