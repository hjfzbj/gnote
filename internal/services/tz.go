package services

// 5.8.1 时区口径统一。
//
// `daily_notes.date`、"今日写作字数"、备份"低峰时段"全部依赖时区。若 updated_at
// 存 UTC 而用户按东八区使用，晚上 8 点后的编辑会被算到"明天"。
//
// 统一约定（方案书原文）：
//   - 存储：所有时间戳以 UTC 存为 TEXT（ISO8601，...Z），由 Go 写入前统一 UTC()；
//   - 用户时区：preferences.timezone（IANA 名，默认 Asia/Shanghai）；
//   - SQL 一律用**范围查询**而非日期函数，以命中索引。

import (
	"context"
	"time"
)

// DefaultTimezone 是 preferences.timezone 缺失时的回退值（5.16 / 7.4 同为 'Asia/Shanghai'）。
const DefaultTimezone = "Asia/Shanghai"

// userLocation 读取 preferences.timezone 并加载为 *time.Location。
//
// **永不以 error 形式向上抛**：时区是偏好，不是业务约束。配了一个不存在的时区名
// 就让保存笔记失败，是把可降级的配置当成硬依赖。回退顺序为
// preferences.timezone → Asia/Shanghai → time.UTC。
func userLocation(ctx context.Context, q queryRower) *time.Location {
	name := prefString(ctx, q, "timezone", DefaultTimezone)
	if loc, err := time.LoadLocation(name); err == nil {
		return loc
	}
	if loc, err := time.LoadLocation(DefaultTimezone); err == nil {
		return loc
	}
	// 走到这里说明连 tzdata 都没编进来（缺 _ "time/tzdata"）。
	// 退到 UTC 而不是让保存失败：日期会偏，但功能不中断。
	return time.UTC
}

// UserLocation 是 userLocation 的导出包装，供 internal/jobs 等包按用户时区
// 计算"今天是哪天、现在几点"（5.10 的 04:00 清理窗口、5.12 的 03:00 备份窗口）。
//
// 参数类型 queryRower 未导出，但调用方只需传入满足它的值（如 *sql.DB）即可，
// 不必能写出这个类型名 —— 这与标准库里大量"接受未导出接口"的写法一致。
func UserLocation(ctx context.Context, q queryRower) *time.Location {
	return userLocation(ctx, q)
}

// dayWindow 返回 t 在 loc 下的日期串与"当天"的 [start, end) 两个 **UTC** 时间点。
//
// start / end 一律以 RFC3339 UTC 输出，可直接绑进 SQL 的范围比较
// （`updated_at >= ? AND updated_at < ?`），命中 idx_notes_updated。
func dayWindow(loc *time.Location, t time.Time) (date, start, end string) {
	lt := t.In(loc)
	y, m, d := lt.Date()
	date = lt.Format("2006-01-02")
	s := time.Date(y, m, d, 0, 0, 0, 0, loc)
	e := s.AddDate(0, 0, 1)
	start = s.UTC().Format(time.RFC3339)
	end = e.UTC().Format(time.RFC3339)
	return
}

// parseTS 解析服务内部的时间戳串；非法时退回"当前 UTC 时刻"。
//
// 各 service 收到的 now 一律是 services.NowISO() 产出的 RFC3339 串，解析失败只可能
// 来自将来的调用方改动。宁可用一个确定的"现在"，也不要让统计出现空日期。
func parseTS(s string) time.Time {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t
	}
	return time.Now().UTC()
}

// todayDate 返回用户时区下的"今天"（YYYY-MM-DD），供每日笔记与统计共用。
func todayDate(ctx context.Context, q queryRower, now string) string {
	date, _, _ := dayWindow(userLocation(ctx, q), parseTS(now))
	return date
}
