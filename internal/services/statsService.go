package services

// 5.8.2 写作目标统计 / 5.8.4 写作热图。
//
// 关键：**不要按 `SUM(LENGTH(content)) WHERE DATE(updated_at)=today` 统计**。
// 那得到的是"今日修改笔记的**当前**总字数"，改一个字也会把整篇 5000 字计入，
// 进度条严重失真。本文件实现 5.8.2 的 `daily_stats` 增量统计。

import (
	"context"
	"database/sql"
	"regexp"
	"time"

	"notes/internal/apierr"
	"notes/internal/db"
)

// ── 增量统计（保存事务内）────────────────────────────────────────────

// recordDailyStat 在保存事务内增量更新 daily_stats（5.8.2）。
//
// 口径（方案书原文）：
//   - delta = LENGTH(new.content) - LENGTH(old.content)，按 **Unicode 码点**统计；
//   - words_added += MAX(0, delta)（**只累计正增量**，删除内容不倒扣目标进度）；
//   - edits += 1；
//   - 当日首次修改该笔记时 notes_touched += 1。
//
// 计数范围是**整篇正文的码点数**，包含代码块与链接 URL，不做任何剔除 ——
// 口径越简单越不会在前后端产生分歧。
//
// 新建笔记时 oldContent 传空串，delta 即全篇码点数（创建是一次保存）。
func recordDailyStat(ctx context.Context, conn *sql.Conn, noteID int64, oldContent, newContent, now string) error {
	date := todayDate(ctx, conn, now)

	delta := codePoints(newContent) - codePoints(oldContent)
	if delta < 0 {
		delta = 0
	}

	// notes_touched 的"当日首次"判定**必须有据**：daily_stats 只存当天汇总值
	// （无 note 维度），进程重启后内存信息丢失，会退化为"每次保存都 +1"
	// （重复计数）或"完全不统计"。故用 daily_touched_notes 落库判定。
	res, err := conn.ExecContext(ctx,
		`INSERT OR IGNORE INTO daily_touched_notes(date, note_id) VALUES(?, ?)`, date, noteID)
	if err != nil {
		return err
	}
	touched := 0
	if n, err := res.RowsAffected(); err == nil && n == 1 {
		touched = 1
	}

	_, err = conn.ExecContext(ctx,
		`INSERT INTO daily_stats(date, words_added, notes_touched, edits)
		      VALUES(?, ?, ?, 1)
		 ON CONFLICT(date) DO UPDATE SET
		      words_added   = words_added   + excluded.words_added,
		      notes_touched = notes_touched + excluded.notes_touched,
		      edits         = edits         + 1`,
		date, delta, touched)
	return err
}

// ── 读取（O(1) / O(当月天数)）────────────────────────────────────────

// DailyStatItem 是热图的一天（5.8.4）。
type DailyStatItem struct {
	Date         string `json:"date"`
	WordsAdded   int    `json:"wordsAdded"`
	NotesTouched int    `json:"notesTouched"`
	Edits        int    `json:"edits"`
}

// TodayStats 是 GET /api/stats/today 的响应（6.5：读 daily_stats，O(1)）。
//
// wordsAdded 的口径是"今日新增码点数"，与编辑器内的"全文字符数"是**两个不同
// 指标**，UI 必须分开显示并各自标注（5.8.2 / 5.8.3）。
type TodayStats struct {
	Date         string  `json:"date"`
	WordsAdded   int     `json:"wordsAdded"`
	NotesTouched int     `json:"notesTouched"`
	Edits        int     `json:"edits"`
	Goal         int     `json:"goal"`
	Progress     float64 `json:"progress"`
}

// dateRe 是 daily_notes.date / daily_stats.date 的格式（YYYY-MM-DD）。
var dateRe = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

// maxDailyRangeDays 是"按日期范围查询"类端点的单次上界（9.3 禁止清单第 3 条
// "禁止列表/搜索/任务端点无分页或无上限"）。
//
// 【审查修正 M2.6-R6】热图端点原本完全没有上界，`from=0000-01-01&to=9999-12-31`
// 会一次性把 daily_stats 全表拉出来；而日历端点（ListDailyNotes）早有 366 天上限。
// 两个端点共用同一个常量：日历与热图一次只查一个月，366 天（含闰年）是"整年视图"
// 的合理上界，写成两处常量必然一处改一处忘。
const maxDailyRangeDays = 366

// Heatmap 按月聚合写作热图（5.8.4）。
//
// 数据源**固定为 daily_stats**（不是 notes）：按月范围查询，命中 daily_stats.date
// 主键索引，O(当月天数)，与笔记总数无关。禁止用 `GROUP BY DATE(updated_at)` 现算
// （全表扫描）。无记录的日子由前端补 0。
func Heatmap(ctx context.Context, d *sql.DB, from, to string) ([]DailyStatItem, error) {
	if !dateRe.MatchString(from) || !dateRe.MatchString(to) {
		return nil, apierr.New(apierr.InvalidArgument, "from / to 必须是 YYYY-MM-DD")
	}
	if from > to {
		return nil, apierr.New(apierr.InvalidArgument, "from 不得晚于 to")
	}
	// 【审查修正 M2.6-R6】范围上界（9.3 第 3 条）。与 ListDailyNotes 的 366 天同口径。
	if n := daysOfRange(from, to); n > maxDailyRangeDays {
		return nil, apierr.New(apierr.InvalidArgument,
			"单次查询范围不得超过 366 天")
	}
	rows, err := d.QueryContext(ctx,
		`SELECT date, words_added, notes_touched, edits
		   FROM daily_stats WHERE date >= ? AND date <= ? ORDER BY date ASC`, from, to)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []DailyStatItem{}
	for rows.Next() {
		var it DailyStatItem
		if err := rows.Scan(&it.Date, &it.WordsAdded, &it.NotesTouched, &it.Edits); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// Today 返回今日写作目标进度（O(1)）。
//
// 进度 = words_added / daily_word_goal；goal 为 0（不设目标）时 progress 恒为 0，
// 不做除零，也不返回 NaN —— NaN 序列化成 JSON 会让前端 JSON.parse 直接失败。
func Today(ctx context.Context, d *sql.DB, now string) (*TodayStats, error) {
	date := todayDate(ctx, d, now)
	out := &TodayStats{Date: date}
	err := d.QueryRowContext(ctx,
		`SELECT words_added, notes_touched, edits
		   FROM daily_stats WHERE date = ?`, date).
		Scan(&out.WordsAdded, &out.NotesTouched, &out.Edits)
	if err == sql.ErrNoRows {
		// 今天还没写过：返回全 0，而不是 404。前端要的是"进度 0"，
		// 404 会让它以为接口坏了。
		out.WordsAdded, out.NotesTouched, out.Edits = 0, 0, 0
	} else if err != nil {
		return nil, err
	}
	out.Goal = prefInt(ctx, d, "daily_word_goal", 0)
	if out.Goal > 0 {
		out.Progress = float64(out.WordsAdded) / float64(out.Goal)
	}
	return out, nil
}

// ── 清理 ─────────────────────────────────────────────────────────────

// PruneDailyStats 按 daily_stats_retain_days 清理 daily_stats 与 daily_touched_notes
// （5.8.2 C 级验收："该表与 daily_stats 一同按 daily_stats_retain_days 清理"）。
//
// 两张表必须一起清：只清 daily_stats 会让 daily_touched_notes 无限增长；
// 只清 daily_touched_notes 则会让"当日首次"判定复活（隔天又 +1）。
func PruneDailyStats(ctx context.Context, d *sql.DB, now string) (int64, error) {
	days := prefInt(ctx, d, "daily_stats_retain_days", 365)
	// 【审查修正 M2.6-R12】cutoff 必须按**用户时区**的"今天"回推，不能按 UTC。
	//
	// daily_stats.date 是用户时区的日期（7.3 / 5.8.1），而原实现直接对 UTC 时间戳
	// 做 AddDate(-days) 再取日期 —— 它算的是"UTC 今天往前推"，与库里那些
	// "东八区今天"写下的日期差着时区偏移，极端时区（UTC+14 / UTC-11）下会早清或
	// 晚清一天。清理早一天就是**静默丢掉一天统计**（不可恢复），晚一天只是多留一天，
	// 两者不对称，故必须与写入侧同口径：先取用户时区的今天，再回推天数。
	today := todayDate(ctx, d, now)
	base, err := time.Parse("2006-01-02", today)
	if err != nil {
		return 0, err
	}
	cutoff := base.AddDate(0, 0, -days).Format("2006-01-02")
	var n int64
	err = db.WithWriteTx(ctx, d, func(conn *sql.Conn) error {
		if _, err := conn.ExecContext(ctx,
			`DELETE FROM daily_touched_notes WHERE date < ?`, cutoff); err != nil {
			return err
		}
		res, err := conn.ExecContext(ctx,
			`DELETE FROM daily_stats WHERE date < ?`, cutoff)
		if err != nil {
			return err
		}
		n, err = res.RowsAffected()
		return err
	})
	return n, err
}

// 注：清理的**调度**（5.8.2 说"定时任务"）与 5.9 版本历史清理的调度同属一个尚未
// 落地的能力，本批只提供 PruneDailyStats 并在启动时调用一次（cmd/server）。
// 两处调度统一收口时一并处理，本批不引入后台 ticker —— 免得与 8.1 的单写连接池
// 抢锁，也让"清理到底跑了没"变成可观测的行为。
