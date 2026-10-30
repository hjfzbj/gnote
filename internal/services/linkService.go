package services

// 5.5 双向链接与知识网络：链接解析、note_links 维护、反链 / 出链查询。
//
// 链接与"未链接提及"必须分表（5.5.1）：若混入同一张表，反链面板会把"只是提到了名字"
// 的笔记当成"链接了这篇"，属知识网络的核心正确性问题。本文件只管 note_links，
// 提及见 mentionService.go。

import (
	"context"
	"database/sql"
	"regexp"
	"strings"

	"notes/internal/apierr"
)

// linkRe 是 5.5.3 规定的内部链接正则（标准 Markdown 链接 + /note/<uid>）。
var linkRe = regexp.MustCompile(`\[([^\]]*)\]\(/note/([A-Za-z0-9_-]{16,32})\)`)

var (
	fenceRe  = regexp.MustCompile("(?s)```.*?```")
	inlineRe = regexp.MustCompile("`[^`\n]*`")
)

// blankOut 把一段文本替换为等长空白但**保留换行**。
//
// 剔除代码块时不能简单删除：那会让后续内容的行号整体前移，source_line 与
// 5.5.1 唯一约束中的行号同时对不上。用等长空白替换可让行号与字符偏移保持不变。
func blankOut(s string) string {
	b := []byte(s)
	for i := range b {
		if b[i] != '\n' && b[i] != '\r' {
			b[i] = ' '
		}
	}
	return string(b)
}

// stripCode 剔除围栏代码块与行内代码（5.5.3 第 2 条）。
func stripCode(content string) string {
	out := fenceRe.ReplaceAllStringFunc(content, blankOut)
	return inlineRe.ReplaceAllStringFunc(out, blankOut)
}

// lineOf 返回 offset 所在的行号（1 起）。
func lineOf(content string, offset int) int {
	if offset > len(content) {
		offset = len(content)
	}
	return strings.Count(content[:offset], "\n") + 1
}

// ── 链接表维护（5.5.1）───────────────────────────────────────────────

// RebuildLinks 在保存事务内重建某篇笔记的 note_links（"先删后插"）。
//
// 必须用 conn 而不是 d：本函数运行在 WithWriteTx 的 BEGIN IMMEDIATE 之内。
func RebuildLinks(ctx context.Context, conn *sql.Conn, noteID int64, content, now string) error {
	if _, err := conn.ExecContext(ctx,
		`DELETE FROM note_links WHERE source_note_id = ?`, noteID); err != nil {
		return err
	}
	return InsertLinks(ctx, conn, noteID, content, now)
}

// InsertLinks 只插入不删除，供导入期批量写入使用。
func InsertLinks(ctx context.Context, conn *sql.Conn, noteID int64, content, now string) error {
	scan := stripCode(content)
	for _, m := range linkRe.FindAllStringSubmatchIndex(scan, -1) {
		title := scan[m[2]:m[3]]
		uid := scan[m[4]:m[5]]
		var targetID sql.NullInt64
		err := conn.QueryRowContext(ctx, `SELECT id FROM notes WHERE uid = ?`, uid).Scan(&targetID)
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		// 自链接不写入（5.5.3 末条）
		if targetID.Valid && targetID.Int64 == noteID {
			continue
		}
		// target_note_id 为 NULL 即悬空链接：uid 仍记录，供目标创建后回填。
		if _, err := conn.ExecContext(ctx,
			`INSERT OR IGNORE INTO note_links(source_note_id, target_note_id, target_uid,
			                                  target_title, source_line, created_at)
			 VALUES(?, ?, ?, ?, ?, ?)`,
			noteID, targetID, uid, title, lineOf(content, m[0]), now); err != nil {
			return err
		}
	}
	return nil
}

// BackfillByUID 目标笔记创建 / 导入后按 uid 回填 target_note_id（5.5.3 主路径）。
func BackfillByUID(ctx context.Context, conn *sql.Conn, noteID int64, uid string) error {
	_, err := conn.ExecContext(ctx,
		`UPDATE note_links SET target_note_id = ?, target_title = COALESCE(
			(SELECT title FROM notes WHERE id = ?), target_title)
		  WHERE target_uid = ? AND target_note_id IS NULL`, noteID, noteID, uid)
	return err
}

// BackfillByTitle 按标题精确匹配回填（5.5.3 辅助路径）。
//
// 用于"先写了链接、后创建目标笔记"的场景，补的是 target_title 已写但 uid 不可知的旧链接。
func BackfillByTitle(ctx context.Context, conn *sql.Conn, noteID int64, title string) error {
	_, err := conn.ExecContext(ctx,
		`UPDATE note_links SET target_note_id = ?
		  WHERE target_note_id IS NULL AND target_title = ?`, noteID, title)
	return err
}

// ── 查询（5.6 面板）──────────────────────────────────────────────────

// BacklinkRef 是反向链接的一条来源（含上下文行）。
type BacklinkRef struct {
	UID      string        `json:"uid"`
	Title    string        `json:"title"`
	Contexts []LinkContext `json:"contexts"`
}

// LinkContext 是命中行 ±1 行的上下文（5.5.1 展示口径）。
type LinkContext struct {
	Line    int    `json:"line"`
	Snippet string `json:"snippet"`
}

// OutgoingLink 是出链面板的一项。
type OutgoingLink struct {
	UID        string `json:"uid"`
	Title      string `json:"title"`
	Line       int    `json:"line"`
	IsDangling bool   `json:"isDangling"`
}

// Backlinks 是 GET /api/notes/:uid/backlinks。
//
// 同一来源笔记可能有多行命中，需按来源去重并展示全部命中行（5.5.1）。
// 软删除的**来源**笔记不出现（与列表 / 搜索口径一致）。
//
// **目标自身被软删除时，反链面板整体为空**（1179）：出链 / 反链 / 图谱查询一律要求
// "软删除目标不出现在链表面板与图谱中"。本端点的 uid 就是目标，若它已在回收站，
// 继续返回来源列表等于让回收站里的笔记仍能通过反链面板暴露引用关系，
// 与"回收站笔记不出现在列表里"的口径冲突。软删除不是 DELETE，
// `target_note_id` 不会被 `ON DELETE SET NULL` 置空，因此必须在查询侧过滤。
func Backlinks(ctx context.Context, d *sql.DB, uid string) ([]BacklinkRef, error) {
	var id int64
	var deleted sql.NullString
	if err := d.QueryRowContext(ctx,
		`SELECT id, deleted_at FROM notes WHERE uid = ?`, uid).Scan(&id, &deleted); err != nil {
		if err == sql.ErrNoRows {
			return nil, apierr.New(apierr.NotFound, "笔记不存在")
		}
		return nil, err
	}
	if deleted.Valid {
		// 返回空集而非 null：前端直接渲染数组，null 需要额外判空。
		return []BacklinkRef{}, nil
	}
	rows, err := d.QueryContext(ctx,
		`SELECT n.id, n.uid, n.title, nl.source_line
		   FROM note_links nl JOIN notes n ON n.id = nl.source_note_id
		  WHERE nl.target_note_id = ? AND n.deleted_at IS NULL
		  ORDER BY n.updated_at DESC, nl.source_line`, id)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	type hit struct {
		uid, title string
		line       int
	}
	order := []int64{}
	byID := map[int64]*BacklinkRef{}
	hits := map[int64][]hit{}
	for rows.Next() {
		var sid int64
		var h hit
		if err := rows.Scan(&sid, &h.uid, &h.title, &h.line); err != nil {
			return nil, err
		}
		if _, ok := byID[sid]; !ok {
			byID[sid] = &BacklinkRef{UID: h.uid, Title: h.title}
			order = append(order, sid)
		}
		hits[sid] = append(hits[sid], h)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(order) == 0 {
		return []BacklinkRef{}, nil
	}
	// 上下文需要源笔记正文：一次批量取回，避免逐条查询。
	contents, err := contentsOf(ctx, d, order)
	if err != nil {
		return nil, err
	}
	out := make([]BacklinkRef, 0, len(order))
	for _, sid := range order {
		ref := byID[sid]
		lines := strings.Split(contents[sid], "\n")
		for _, h := range hits[sid] {
			lo, hi := h.line-2, h.line+1 // 命中行 ±1 行（1 起 → 0 起切片）
			if lo < 0 {
				lo = 0
			}
			if hi > len(lines) {
				hi = len(lines)
			}
			ref.Contexts = append(ref.Contexts, LinkContext{
				Line: h.line, Snippet: strings.Join(lines[lo:hi], "\n"),
			})
		}
		out = append(out, *ref)
	}
	return out, nil
}

// contentsOf 一次取回多个笔记 id 的正文。
func contentsOf(ctx context.Context, d *sql.DB, ids []int64) (map[int64]string, error) {
	out := make(map[int64]string, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	ph := make([]string, 0, len(ids))
	args := make([]interface{}, 0, len(ids))
	for _, id := range ids {
		ph = append(ph, "?")
		args = append(args, id)
	}
	rows, err := d.QueryContext(ctx,
		`SELECT id, content FROM notes WHERE id IN (`+strings.Join(ph, ",")+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id int64
		var c string
		if err := rows.Scan(&id, &c); err != nil {
			return nil, err
		}
		out[id] = c
	}
	return out, rows.Err()
}

// OutgoingLinks 是 GET /api/notes/:uid/outgoing-links。
//
// 区分展示：已解析的出链 + 悬空链接（5.6）。
// **目标被软删除的按"逻辑悬空"处理、不出现在任何一侧**（5.2 的合并口径与 5.5.4 第 5 步同源）。
func OutgoingLinks(ctx context.Context, d *sql.DB, uid string) ([]OutgoingLink, error) {
	var id int64
	if err := d.QueryRowContext(ctx, `SELECT id FROM notes WHERE uid = ?`, uid).Scan(&id); err != nil {
		if err == sql.ErrNoRows {
			return nil, apierr.New(apierr.NotFound, "笔记不存在")
		}
		return nil, err
	}
	// 【第六十三轮】悬空链接的 uid 必须保留：原写法 `COALESCE(n.uid, '')` 在目标
	// 未创建时把 uid 抹成空串 —— 前端 `v-for :key="l.uid"` 于是把**所有**悬空项
	// 都键到同一个空串上（Vue 报重复 key、列表错位），点击 `open-note('')` 也不会
	// 有任何结果。nl.target_uid 在 InsertLinks 时就已写入，这里应回落到它。
	rows, err := d.QueryContext(ctx,
		`SELECT COALESCE(n.uid, nl.target_uid), COALESCE(n.title, nl.target_title), nl.source_line,
		        CASE WHEN nl.target_note_id IS NULL THEN 1 ELSE 0 END
		   FROM note_links nl
		   LEFT JOIN notes n ON n.id = nl.target_note_id AND n.deleted_at IS NULL
		  WHERE nl.source_note_id = ?
		    AND (nl.target_note_id IS NULL OR n.id IS NOT NULL)
		  ORDER BY nl.source_line`, id)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	/*
	 * 【第六十三轮】按目标去重（行业口径：Obsidian 的 Outgoing links 面板列的是
	 * "这篇链接到了哪些笔记"，每个目标一条，而不是"链接出现了几次"）。
	 *
	 * note_links 的唯一约束是 (source, target_uid, source_line) —— 同一篇在**不同行**
	 * 链接同一目标会存入多行。不去重的话面板里同一个目标出现多次，行号还各不一样，
	 * 用户无法回答"我到底连到了几篇笔记"。保留首次出现的行（ORDER BY source_line
	 * 已排序），与"出链是目标清单"的语义一致；反链面板仍按来源展示全部命中行，
	 * 两者互不干扰。
	 */
	out := []OutgoingLink{}
	seen := map[string]bool{}
	for rows.Next() {
		var it OutgoingLink
		var dangling int
		if err := rows.Scan(&it.UID, &it.Title, &it.Line, &dangling); err != nil {
			return nil, err
		}
		it.IsDangling = dangling != 0
		key := it.UID + "\x00" + it.Title
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, it)
	}
	return out, rows.Err()
}
