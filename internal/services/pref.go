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
