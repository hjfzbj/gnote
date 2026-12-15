package services

// 5.15.4 每日笔记。
//
// 三条约束（方案书原文）：
//  1. daily_notes.date 是 PRIMARY KEY → 一天最多一条映射，由**数据库约束**保证
//     而非应用层判断。日期归属 preferences.timezone（与 5.8.1 的统计口径同源），
//     不用浏览器时区 —— 否则跨时区设备在同一时刻会算出两个不同 date，出现
//     "一天两篇"或日期错乱。用户修改时区后**不重写历史记录**（历史日期是当时的
//     事实），仅在"今日笔记"入口按新时区计算；
//  2. 新建的每日笔记**正文为空字符串**，系统不往正文里预填任何内容（不写日期
//     标题行、不套模板、不写占位符）—— 正文纯净性原则的直接推论；
//     **标题取该日期**：标题是记录的**标识**而非正文（5.15.4 第 2 条已按此
//     口径细化）。行业口径（Obsidian / Logseq / Roam / Notion 的日记）一律以
//     日期为日记标题，否则列表与标签条里全是"未命名笔记"，用户认不出哪篇是
//     今天、也搜不到它。
//  3. 导航：侧边栏"今日笔记"入口 + 视图顶部"昨天 / 明天"按钮（±1 天）。

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"time"

	"notes/internal/apierr"
	"notes/internal/db"
)

// DailyNoteItem 是 GET /api/daily-notes?from=&to= 的一行（日历视图按月查询）。
type DailyNoteItem struct {
	Date      string `json:"date"`
	UID       string `json:"uid"`
	Title     string `json:"title"`
	WordCount int    `json:"wordCount"`
	UpdatedAt string `json:"updatedAt"`
}

// DailyNoteResult 是"获取/创建"类端点的结果。
type DailyNoteResult struct {
	Note    *Note
	Created bool // true = 本次新建（201）；false = 命中已有映射（200）
}

// ── 获取 / 创建 ──────────────────────────────────────────────────────

// GetOrCreateDailyNote 按日期获取或创建每日笔记（5.15.4）。
//
// 语义：**已存在有效映射 → 200 + 现有 note（幂等，不新建）；不存在 → 201 + 新 note**。
//
// "有效映射"的判定必须先看 deleted_at：daily_notes 的映射是 ON DELETE CASCADE 到
// notes.id 的，但**软删除不会触发它** —— 映射仍在，指向的笔记却在回收站里。
// 此时视为无有效映射，清除该行并新建一篇（返回 201）。**不返回回收站里的那篇**：
// 用户点"今日笔记"期待的是可写的今日页，给它一个只读的回收站条目毫无意义，
// 且会让人以为今日笔记被删了。
func GetOrCreateDailyNote(ctx context.Context, d *sql.DB, date, now string) (*DailyNoteResult, error) {
	if !validDailyDate(date) {
		return nil, apierr.New(apierr.InvalidArgument, "日期必须是合法的 YYYY-MM-DD")
	}
	var out *DailyNoteResult
	err := db.WithWriteTx(ctx, d, func(conn *sql.Conn) error {
		var noteID int64
		err := conn.QueryRowContext(ctx,
			`SELECT note_id FROM daily_notes WHERE date = ?`, date).Scan(&noteID)
		if errors.Is(err, sql.ErrNoRows) {
			return createDailyNote(ctx, conn, date, now, &out)
		}
		if err != nil {
			return err
		}
		var deleted sql.NullString
		if err := conn.QueryRowContext(ctx,
			`SELECT deleted_at FROM notes WHERE id = ?`, noteID).Scan(&deleted); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				// 映射悬空（理论上被 CASCADE 兜住，这里是防御）
				_, _ = conn.ExecContext(ctx, `DELETE FROM daily_notes WHERE date = ?`, date)
				return createDailyNote(ctx, conn, date, now, &out)
			}
			return err
		}
		if deleted.Valid {
			// 映射指向回收站里的笔记：清掉映射，重新建一篇（201）
			if _, err := conn.ExecContext(ctx,
				`DELETE FROM daily_notes WHERE date = ?`, date); err != nil {
				return err
			}
			return createDailyNote(ctx, conn, date, now, &out)
		}
		n, err := GetNoteByIDTx(ctx, conn, noteID)
		if err != nil {
			return err
		}
		out = &DailyNoteResult{Note: n, Created: false}
		return nil
	})
	if err != nil {
		return nil, err
	}
	// B4：每日笔记由定时 / 用户触发的**新建**走的是裸 INSERT，绕过了 UpdateNote 的
	// 提交后链路。不补这几步会出现：
	//   · 新建的今日笔记在搜索缓存里不可见（最长 30 s，或直到下一次写入）；
	//   · `[[2026-12-15]]` 解析不到当天笔记（标题索引缺项）；
	//   · 图谱缓存仍停留在"这天没有笔记"的旧视图；
	//   · 今日统计少一次新建编辑，热图当天空白。
	if out.Created && out.Note != nil {
		n := out.Note
		UpdateMentionIndex(n.ID, n.UID, n.Title,
			aliasesFromMetadata(string(n.Metadata)), n.UpdatedAt)
		ClearGraphCache()
		InvalidateSearchCache()
	}
	return out, nil
}

// createDailyNote 在事务内建一篇空白笔记并写入映射。
func createDailyNote(ctx context.Context, conn *sql.Conn, date, now string, out **DailyNoteResult) error {
	uid, err := NewUID()
	if err != nil {
		return err
	}
	// 正文为空（5.15.4 第 2 条）：不写日期标题行、不套模板、不写占位符。
	// 标题取日期本身作为标识（同上条，非正文内容）。
	//
	// 【第四十轮】不再占手动序位置：位置是视图级的，只在用户显式排序时写入。
	// 每日笔记**列表自身**不参与手动排序（SortDaily 按日期），在"全部笔记"等
	// 其他视图里则按 id 兜底排在已排序内容的后面。
	res, err := conn.ExecContext(ctx,
		`INSERT INTO notes(uid, title, content, aliases, metadata, folder_id,
		                   word_count, created_at, updated_at)
		 VALUES(?, ?, '', '', '{}', NULL, 0, ?, ?)`, uid, date, now, now)
	if err != nil {
		return err
	}
	noteID, err := res.LastInsertId()
	if err != nil {
		return err
	}
	// B4：新建也是一次编辑，必须进今日统计（与所有写正文路径同口径）。
	// 统计失败**不得回滚笔记创建**：日记本身是用户要的结果，热图少一格是次要损失。
	// 故显式忽略错误（recordDailyStat 内部是 upsert，不会留下半行）。
	_ = recordDailyStat(ctx, conn, noteID, "", "", now)
	if _, err := conn.ExecContext(ctx,
		`INSERT INTO daily_notes(date, note_id) VALUES(?, ?)`, date, noteID); err != nil {
		return err
	}
	n, err := GetNoteByIDTx(ctx, conn, noteID)
	if err != nil {
		return err
	}
	*out = &DailyNoteResult{Note: n, Created: true}
	return nil
}

// GetOrCreateToday 按**用户时区**获取或创建今日笔记（5.15.4）。
func GetOrCreateToday(ctx context.Context, d *sql.DB, now string) (*DailyNoteResult, error) {
	return GetOrCreateDailyNote(ctx, d, todayDate(ctx, d, now), now)
}

// ── 范围查询 ─────────────────────────────────────────────────────────

// monthDayRe 是"月-日"的格式（`01-31` / `12-09`）。与 dateRe 分开定义：
// 它只被"往年今天"用，语义是"一年中的第几天"，不是完整日期。
var monthDayRe = regexp.MustCompile(`^(0[1-9]|1[0-2])-(0[1-9]|[12][0-9]|3[01])$`)

// ListDailyNotes 按月范围查询每日笔记映射（5.15.4 / 5.8.4 日历视图）。
//
// 命中 daily_notes.date 主键的范围扫描，与笔记总数无关。
// 只返回**未软删除**的笔记：日历上出现一条回收站里的每日笔记没有任何意义。
func ListDailyNotes(ctx context.Context, d *sql.DB, from, to string) ([]DailyNoteItem, error) {
	if !dateRe.MatchString(from) || !dateRe.MatchString(to) {
		return nil, apierr.New(apierr.InvalidArgument, "from / to 必须是 YYYY-MM-DD")
	}
	if from > to {
		return nil, apierr.New(apierr.InvalidArgument, "from 不得晚于 to")
	}
	// 上限 366 天（maxDailyRangeDays，与热图端点共用，见 M2.6-R6）：
	// 日历一次只查一个月，这里只是防御"传了 100 年"的误用。
	if n := daysOfRange(from, to); n > maxDailyRangeDays {
		return nil, apierr.New(apierr.InvalidArgument, "单次查询范围不得超过 366 天")
	}
	rows, err := d.QueryContext(ctx,
		`SELECT dn.date, n.uid, n.title, n.word_count, n.updated_at
		   FROM daily_notes dn JOIN notes n ON n.id = dn.note_id
		  WHERE dn.date >= ? AND dn.date <= ? AND n.deleted_at IS NULL
		  ORDER BY dn.date ASC`, from, to)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []DailyNoteItem{}
	for rows.Next() {
		var it DailyNoteItem
		if err := rows.Scan(&it.Date, &it.UID, &it.Title, &it.WordCount, &it.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// ListDailyNotesOnMonthDay 是"往年今天"（On This Day）的数据源：**同月同日**的
// 每日笔记（前端再把本年那条剔掉 —— 它就是列表顶部的"今天"）。
//
// 【第四十一轮】行业口径：每日笔记的回顾机制不是"把全部日记再列一遍"，而是
// "把往年的同一天推到你面前"。Day One 的 On This Day 就是这一条；没有它，
// 日记列表只是一个按日期倒序的流水账，越写越没人翻。
//
// 为什么必须单独一个查询：列表端点（`GET /api/notes?daily=1`）按 `daily_notes.date`
// 倒序**游标分页**，往年同一天的那条笔记在几千行之外 —— 前端不可能靠已加载的
// 那一页找到它。
//
// 为什么是全表扫描也接受：`substr(date, 6, 5) = ?` 用不上主键索引，但
// `daily_notes` 一天最多一行（主键约束），一年 365 行，十年 3650 行；
// 为它加一列生成列 + 索引要动迁移与**全部写入路径**，收益（几千行 → 十几行）
// 与代价完全不成比例。这与"热图/日历限 366 天"是同一套取舍：小表直扫。
func ListDailyNotesOnMonthDay(ctx context.Context, d *sql.DB, md string) ([]DailyNoteItem, error) {
	if !monthDayRe.MatchString(md) {
		return nil, apierr.New(apierr.InvalidArgument, "md 必须是 MM-DD")
	}
	rows, err := d.QueryContext(ctx,
		`SELECT dn.date, n.uid, n.title, n.word_count, n.updated_at
		   FROM daily_notes dn JOIN notes n ON n.id = dn.note_id
		  WHERE substr(dn.date, 6, 5) = ? AND n.deleted_at IS NULL
		  ORDER BY dn.date DESC`, md)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []DailyNoteItem{}
	for rows.Next() {
		var it DailyNoteItem
		if err := rows.Scan(&it.Date, &it.UID, &it.Title, &it.WordCount, &it.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// ── 辅助 ─────────────────────────────────────────────────────────────
// validDailyDate 校验 YYYY-MM-DD 且是真实存在的日期（排除 2026-02-30）。
func validDailyDate(s string) bool {
	if !dateRe.MatchString(s) {
		return false
	}
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		return false
	}
	return t.Format("2006-01-02") == s
}

// daysOfRange 计算 inclusive 范围内的天数（解析失败时返回 0）。
func daysOfRange(from, to string) int {
	a, err1 := time.Parse("2006-01-02", from)
	b, err2 := time.Parse("2006-01-02", to)
	if err1 != nil || err2 != nil {
		return 0
	}
	return int(b.Sub(a).Hours()/24) + 1
}

// GetNoteByIDTx 在事务连接上按 id 读一篇完整笔记（含标签）。
//
// 与 GetNoteByID 的区别只是接收 *sql.Conn —— 每日笔记的创建/读取都在事务内，
// 用 *sql.DB 会自死锁（单写连接池，见 8.1 与 queryRower 的注释）。
func GetNoteByIDTx(ctx context.Context, conn *sql.Conn, id int64) (*Note, error) {
	var n Note
	var meta string
	var folderID sql.NullInt64
	var deleted sql.NullString
	var pinned, fav, arch int
	err := conn.QueryRowContext(ctx,
		`SELECT n.id, n.uid, n.title, n.content, n.metadata, n.folder_id,
		        n.is_pinned, n.is_favorite, n.is_archived, n.deleted_at,
		        n.version, n.word_count, n.created_at, n.updated_at
		   FROM notes n WHERE n.id = ?`, id).
		Scan(&n.ID, &n.UID, &n.Title, &n.Content, &meta, &folderID,
			&pinned, &fav, &arch, &deleted, &n.Version, &n.WordCount,
			&n.CreatedAt, &n.UpdatedAt)
	if err == sql.ErrNoRows {
		return nil, apierr.New(apierr.NotFound, "笔记不存在")
	}
	if err != nil {
		return nil, err
	}
	n.IsPinned, n.IsFavorite, n.IsArchived = pinned != 0, fav != 0, arch != 0
	if folderID.Valid {
		v := folderID.Int64
		n.FolderID = &v
	}
	if deleted.Valid {
		v := deleted.String
		n.DeletedAt = &v
	}
	n.Metadata = json.RawMessage(meta)
	if len(n.Metadata) == 0 {
		n.Metadata = json.RawMessage(`{}`)
	}
	n.Tags = []TagRef{}
	rows, err := conn.QueryContext(ctx,
		`SELECT t.id, t.name, COALESCE(t.color, '') FROM note_tags nt
		   JOIN tags t ON t.id = nt.tag_id WHERE nt.note_id = ? ORDER BY t.name`, id)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var tr TagRef
		if err := rows.Scan(&tr.ID, &tr.Name, &tr.Color); err != nil {
			return nil, err
		}
		n.Tags = append(n.Tags, tr)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return &n, nil
}
