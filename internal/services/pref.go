package services

import (
	"context"
	"strconv"
)

// 本文件是 preferences 的**读取侧**辅助（7.4）。
//
// 只做读取，不做写入 —— 写入走 M2.x 的 /api/preferences 端点与 key 白名单
// （5.16），本批次尚未提供该端点，故这里只消费 003_preferences.sql 写入的默认值。
//
// **容错是刻意的**：单个 key 缺失或值非法时回退到传入的默认值，而不是让整次
// 保存失败。preferences 是"偏好"，不是"业务约束"——因为 trashed 天数读不出来
// 就拒绝保存笔记，是把可降级的配置当成了硬依赖。

// prefString 读取字符串型偏好；缺失或出错时回退 def。
func prefString(ctx context.Context, q queryRower, key, def string) string {
	var v string
	err := q.QueryRowContext(ctx,
		`SELECT value FROM preferences WHERE key = ?`, key).Scan(&v)
	if err != nil {
		return def
	}
	return v
}

// PrefInt / PrefBool 是 prefInt / prefBool 的导出包装，供 services 之外的调用方
// （cmd/server 的自动备份判定、internal/jobs）读取数值型偏好。
//
// 参数类型 queryRower 未导出，但调用方只需传入满足它的值（如 *sql.DB）即可，
// 不必能写出这个类型名 —— 这与标准库里大量"接受未导出接口"的写法一致。
func PrefInt(ctx context.Context, q queryRower, key string, def int) int {
	return prefInt(ctx, q, key, def)
}

func PrefBool(ctx context.Context, q queryRower, key string, def bool) bool {
	return prefBool(ctx, q, key, def)
}

// prefInt 读取整数型偏好；缺失、空串或非法数字时回退 def。
func prefInt(ctx context.Context, q queryRower, key string, def int) int {
	raw := prefString(ctx, q, key, "")
	if raw == "" {
		return def
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return def
	}
	return n
}

// prefBool 读取布尔型偏好；缺失或非法时回退 def。
func prefBool(ctx context.Context, q queryRower, key string, def bool) bool {
	raw := prefString(ctx, q, key, "")
	if raw == "" {
		return def
	}
	b, err := strconv.ParseBool(raw)
	if err != nil {
		return def
	}
	return b
}
