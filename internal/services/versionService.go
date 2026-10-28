package services

import (
	"bytes"
	"compress/zlib"
	"context"
	"database/sql"
	"io"
	"time"

	"notes/internal/apierr"
	"notes/internal/db"
)

// 版本历史（5.9）的 services 层实现。
//
// 三条关键口径：
//  1. 版本在**每次改动之前**插入**旧**内容 —— 否则"回滚"回不到改动前的状态；
//  2. 去重窗口默认 15 分钟：同一笔记窗口内的连续编辑只记录首个版本；
//  3. 保留策略是**双上限取交集**：最近 30 天 ∩ 单篇最近 30 个版本。
//     数量上限通常先触发，故 UI 文案统一写"保留最近 30 个版本"，
//     **不得承诺"30 天内的任意版本都可回滚"**。

// versionDiffTruncateBytes 是 5.9.1 的单侧截断阈值（500 KB）。
const versionDiffTruncateBytes = 500 * 1024

// VersionItem 是版本列表项（5.9：列表**不含正文**）。
type VersionItem struct {
	ID        int64  `json:"id"`
	Title     string `json:"title"`
	Size      int    `json:"size"`
	CreatedAt string `json:"createdAt"`
}

// VersionDetail 是单版本（含解压后的正文）。
type VersionDetail struct {
	VersionID int64  `json:"versionId"`
	Title     string `json:"title"`
	Content   string `json:"content"`
	CreatedAt string `json:"createdAt"`
	Truncated bool   `json:"truncated"`
}

// DiffSide 是 5.9.1 的对比单侧（完整正文 + 截断标记）。
type DiffSide struct {
	VersionID int64  `json:"versionId"`
	Title     string `json:"title"`
	Content   string `json:"content"`
	CreatedAt string `json:"createdAt"`
	Truncated bool   `json:"truncated"`
}

// DiffResult 是 diff 端点的 data（5.9.1：返回**两段全文**，前端计算 diffLines）。
type DiffResult struct {
	Base      DiffSide `json:"base"`
	CompareTo DiffSide `json:"compareTo"`
}

// ── 压缩 ─────────────────────────────────────────────────────────────

func compress(s string) ([]byte, error) {
	var buf bytes.Buffer
	w := zlib.NewWriter(&buf)
	if _, err := w.Write([]byte(s)); err != nil {
		_ = w.Close()
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func decompress(b []byte) (string, error) {
	r, err := zlib.NewReader(bytes.NewReader(b))
	if err != nil {
		return string(b), nil
	}
	defer func() { _ = r.Close() }()
	out, err := io.ReadAll(r)
	if err != nil {
		return "", err
	}
	return string(out), nil
}

// truncateUTF8 按字节上限截断，并保证不切碎一个 rune。
func truncateUTF8(s string, n int) (string, bool) {
	if len(s) <= n {
		return s, false
	}
	cut := n
	// 回退到最近的 UTF-8 起始字节
	for cut > 0 && s[cut]&0xC0 == 0x80 {
		cut--
	}
	return s[:cut], true
}

// ── 记录与裁剪 ───────────────────────────────────────────────────────

// recordVersion 在改动**之前**记录旧内容。
//
// 必须在事务内调用，且传的是 conn（WithWriteTx 闭包内禁止用池，见该函数注释）。
//
// 【第四十九轮 · 修真实缺陷】新增 `force`：**破坏性操作必须无视去重窗口**。
//
// 去重窗口（默认 15 分钟）的语义是"连续敲字不刷屏"，它服务的是**可反复重做**的
// 普通编辑 —— 少记一版最多是粒度粗一点。但有一条硬语义被它破坏了：
//
//	· 恢复历史版本（RestoreVersion）
//	· 合并笔记（MergeNotes）
//
// 这两个操作的整条安全性都建立在"动手前那一版已经在历史里"—— 上面的注释写得很
// 明白（"否则回滚本身成为不可撤销的操作"），可它调的就是同一个 recordVersion。
// 于是：用户在 15 分钟内先编辑一次（记了一版）、再点"恢复此版本" ⇒ 去重命中 ⇒
// **恢复前的正文没有被记录** ⇒ 这次恢复永久不可撤销，而那正是用户最需要撤销的
// 一步（恢复往往是"我发现点错了"之后才发现的）。
//
// 行业内所有带版本历史的编辑器（Notion / Google Docs / Obsidian 的 file recovery）
// 都把 restore 单独记为一次**必留**的快照，不参与节流。`force` 就是这条规则。
func recordVersion(ctx context.Context, conn *sql.Conn, noteID int64, title, content, now string, force bool) error {
	if !prefBool(ctx, conn, "history_enabled", true) {
		return nil
	}
	dedupMin := prefInt(ctx, conn, "history_dedup_minutes", 15)
	if !force && dedupMin > 0 {
		var last string
		err := conn.QueryRowContext(ctx,
			`SELECT created_at FROM note_versions WHERE note_id = ? ORDER BY id DESC LIMIT 1`,
			noteID).Scan(&last)
		if err == nil {
			lt, e1 := time.Parse(time.RFC3339, last)
			nt, e2 := time.Parse(time.RFC3339, now)
			if e1 == nil && e2 == nil && nt.Sub(lt) < time.Duration(dedupMin)*time.Minute {
				return nil // 窗口内，只保留首个版本
			}
		} else if err != sql.ErrNoRows {
			return err
		}
	}
	blob, err := compress(content)
	if err != nil {
		return err
	}
	_, err = conn.ExecContext(ctx,
		`INSERT INTO note_versions(note_id, title, content, size, created_at)
		 VALUES(?, ?, ?, ?, ?)`, noteID, title, blob, len(content), now)
	return err
}

// pruneVersions 按"30 天 ∩ 30 个版本"裁剪（5.9）。
func pruneVersions(ctx context.Context, conn *sql.Conn, noteID int64, now string) error {
	maxN := prefInt(ctx, conn, "history_max_versions", 30)
	days := prefInt(ctx, conn, "history_retain_days", 30)
	if maxN > 0 {
		if _, err := conn.ExecContext(ctx,
			`DELETE FROM note_versions WHERE note_id = ?
			  AND id NOT IN (SELECT id FROM note_versions WHERE note_id = ?
			                 ORDER BY id DESC LIMIT ?)`,
			noteID, noteID, maxN); err != nil {
			return err
		}
	}
	if days > 0 {
		if t, err := time.Parse(time.RFC3339, now); err == nil {
			cut := t.AddDate(0, 0, -days).UTC().Format("2006-01-02T15:04:05Z")
			if _, err := conn.ExecContext(ctx,
				`DELETE FROM note_versions WHERE note_id = ? AND created_at < ?`,
				noteID, cut); err != nil {
				return err
			}
		}
	}
	return nil
}

// ── 查询 ─────────────────────────────────────────────────────────────

// ListVersions 版本列表（游标分页，不含正文）。排序键 [created_at, id]（3.3）。
func ListVersions(ctx context.Context, d *sql.DB, noteID int64, limit int, cursor string) ([]VersionItem, *string, error) {
	spec := SortSpec{Keys: []SortKey{SortKeyTime, SortKeyInt}}
	cur, ae := DecodeCursor(cursor, spec)
	if ae != nil {
		return nil, nil, ae
	}
	q := `SELECT id, title, size, created_at FROM note_versions WHERE note_id = ?`
	args := []interface{}{noteID}
	if len(cur) > 0 {
		q += ` AND (created_at, id) < (?, ?)`
		args = append(args, cur[0], cur[1])
	}
	q += ` ORDER BY created_at DESC, id DESC LIMIT ?`
	args = append(args, limit+1)

	rows, err := d.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = rows.Close() }()
	items := []VersionItem{}
	for rows.Next() {
		var v VersionItem
		if err := rows.Scan(&v.ID, &v.Title, &v.Size, &v.CreatedAt); err != nil {
			return nil, nil, err
		}
		items = append(items, v)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	var next *string
	if len(items) > limit {
		items = items[:limit]
		last := items[len(items)-1]
		c, err := EncodeCursor([]interface{}{last.CreatedAt, last.ID})
		if err != nil {
			return nil, nil, err
		}
		next = &c
	}
	return items, next, nil
}

// GetVersion 取单个版本（含解压后的正文）。
func GetVersion(ctx context.Context, d *sql.DB, noteID, vid int64) (*VersionDetail, error) {
	var v VersionDetail
	var blob []byte
	err := d.QueryRowContext(ctx,
		`SELECT id, title, content, created_at FROM note_versions
		  WHERE id = ? AND note_id = ?`, vid, noteID).
		Scan(&v.VersionID, &v.Title, &blob, &v.CreatedAt)
	if err == sql.ErrNoRows {
		return nil, apierr.New(apierr.NotFound, "版本不存在")
	}
	if err != nil {
		return nil, err
	}
	s, err := decompress(blob)
	if err != nil {
		return nil, err
	}
	v.Content, v.Truncated = truncateUTF8(s, versionDiffTruncateBytes)
	return &v, nil
}

// loadVersionSide 读取一侧对比内容（vid <= 0 表示取**当前**版本）。
func loadVersionSide(ctx context.Context, d *sql.DB, noteID, vid int64) (*DiffSide, error) {
	if vid > 0 {
		v, err := GetVersion(ctx, d, noteID, vid)
		if err != nil {
			return nil, err
		}
		return &DiffSide{VersionID: v.VersionID, Title: v.Title,
			Content: v.Content, CreatedAt: v.CreatedAt, Truncated: v.Truncated}, nil
	}
	var side DiffSide
	err := d.QueryRowContext(ctx,
		`SELECT n.version, n.title, n.content, n.updated_at
		   FROM notes n WHERE n.id = ?`, noteID).
		Scan(&side.VersionID, &side.Title, &side.Content, &side.CreatedAt)
	if err == sql.ErrNoRows {
		return nil, apierr.New(apierr.NotFound, "笔记不存在")
	}
	if err != nil {
		return nil, err
	}
	side.Content, side.Truncated = truncateUTF8(side.Content, versionDiffTruncateBytes)
	return &side, nil
}

// DiffVersions 返回两段全文（5.9.1）。against <= 0 时对比当前版本。
func DiffVersions(ctx context.Context, d *sql.DB, noteID, vid, against int64) (*DiffResult, error) {
	base, err := loadVersionSide(ctx, d, noteID, vid)
	if err != nil {
		return nil, err
	}
	cmp, err := loadVersionSide(ctx, d, noteID, against)
	if err != nil {
		return nil, err
	}
	return &DiffResult{Base: *base, CompareTo: *cmp}, nil
}

// RestoreVersion 回滚到指定版本。
//
// **回滚也走乐观锁**（5.9 的 C 级验收）：version 不匹配返回 409 并携带服务端
// 最新内容，否则回滚会把期间的他人编辑静默覆盖（1.0 红线）。
//
// 回滚**前**先把当前内容插入历史 —— 否则回滚本身成为不可撤销的操作。
//
// 返回 (*Note, 冲突载荷, error)：冲突时前者为 nil。
func RestoreVersion(ctx context.Context, d *sql.DB, noteID, vid int64, version int, now string) (*Note, *ConflictPayload, error) {
	var conflict *ConflictPayload
	err := db.WithWriteTx(ctx, d, func(conn *sql.Conn) error {
		var curTitle, curContent, curUID string
		var curVersion int
		err := conn.QueryRowContext(ctx,
			`SELECT uid, title, content, version FROM notes WHERE id = ?`, noteID).
			Scan(&curUID, &curTitle, &curContent, &curVersion)
		if err == sql.ErrNoRows {
			return apierr.New(apierr.NotFound, "笔记不存在")
		}
		if err != nil {
			return err
		}
		if curVersion != version {
			conflict = &ConflictPayload{
				UID: curUID, Version: curVersion, Title: curTitle, Content: curContent,
			}
			return apierr.New(apierr.VersionConflict, "笔记已在其他设备被修改")
		}
		var vTitle string
		var blob []byte
		err = conn.QueryRowContext(ctx,
			`SELECT title, content FROM note_versions WHERE id = ? AND note_id = ?`,
			vid, noteID).Scan(&vTitle, &blob)
		if err == sql.ErrNoRows {
			return apierr.New(apierr.NotFound, "版本不存在")
		}
		if err != nil {
			return err
		}
		target, err := decompress(blob)
		if err != nil {
			return err
		}
		// 恢复**必须**无条件入历史（`force=true`）：这是"恢复本身可撤销"的唯一凭据，
		// 不参与 15 分钟去重窗口（理由见 recordVersion 的注释）。
		if err := recordVersion(ctx, conn, noteID, curTitle, curContent, now, true); err != nil {
			return err
		}
		// 与 5.2 同一套写法：单条原子 CAS，RowsAffected==0 → 409
		res, err := conn.ExecContext(ctx,
			`UPDATE notes SET title = ?, content = ?, word_count = ?,
			        version = version + 1, updated_at = ?
			  WHERE id = ? AND version = ?`,
			vTitle, target, codePoints(target), now, noteID, version)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			conflict = &ConflictPayload{UID: curUID, Version: curVersion,
				Title: curTitle, Content: curContent}
			return apierr.New(apierr.VersionConflict, "笔记已在其他设备被修改")
		}
		// 正文被回滚改写 → 三个派生索引必须重建（与 UpdateNote 同一口径）。
		// tasks 尤其不能漏：少这一句，回滚后的任务会停留在回滚前的状态。
		if err := RebuildLinks(ctx, conn, noteID, target, now); err != nil {
			return err
		}
		if err := RebuildTasks(ctx, conn, noteID, target, now); err != nil {
			return err
		}
		if err := recordDailyStat(ctx, conn, noteID, curContent, target, now); err != nil {
			return err
		}
		return pruneVersions(ctx, conn, noteID, now)
	})
	if err != nil {
		return nil, conflict, err
	}
	n, err := GetNoteByID(ctx, d, noteID)
	if err != nil {
		return nil, nil, err
	}
	return n, nil, nil
}
