package services

import (
	"bytes"
	"compress/zlib"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"strings"
	"time"

	"notes/internal/apierr"
	"notes/internal/db"
)

// 版本历史（5.9）的 services 层实现。
//
// 三条关键口径：
//  1. 版本在**每次改动之前**插入**旧**内容 —— 否则"回滚"回不到改动前的状态；
//  2. 去重窗口默认 15 分钟：同一笔记窗口内的连续编辑只记录首个版本；
//  3. 保留策略是**双上限取交集**：最近 30 天 ∩ 单篇最近 30 个版本（默认值，可在
//     设置里改）。数量上限通常先触发，故 UI 只承诺"保留最近 N 个版本 · 最长 D 天"，
//     **不得承诺"30 天内的任意版本都可回滚"**。
//
// 【第 32 轮 · 补齐两条安全语义】
//   · `recordVersion` 的 `force` 必须连 `history_enabled` 一起绕开：5.9 写的是
//     "回滚前**强制**把当前内容插入历史"，"强制"不能被一个省磁盘的开关关掉；
//   · 正文与标题都没变的保存不记快照：保存端点也承载"只改属性"，而快照里没有
//     metadata，那种行恢复不出任何东西，只会挤掉"单篇最近 N 版"的名额。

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

// ── 附件引用索引（第十七轮 · 数据安全）────────────────────────────────

// attachRefPrefix 是附件内容 URL 的前缀（与 coverService.go 的 coverPathPrefix 同源）。
const attachRefPrefix = "/api/attachments/"

// attachScheme 是正文里另一种附件链接形态：`attachment://<uid>`。
//
// 导出侧（exportService.AttachmentUIDFromURL）明确认这种形态，注释写的是
// "导入时归一化出的内部形态" —— 也就是说**存量库里可能真的有正文是这么写的**。
// 引用索引只认 `/api/attachments/` 的话，这种正文的版本快照会存成空串，
// 清理任务据此判定"历史版本不引用它" → 物理删除 → 用户恢复旧版本时图已没了。
// 两种形态都扫，代价只是一次额外的子串查找。
const attachScheme = "attachment://"

// attachRefPrefixes 是正文里全部附件链接前缀（顺序无关，取最早出现的那个）。
var attachRefPrefixes = []string{attachRefPrefix, attachScheme}

// isAttachUIDByte 判定字符是否属于附件 uid（base64url：A-Z a-z 0-9 - _）。
//
// 只接受这个字符集、而不是"遇到分隔符才停"，是为了不把正文里紧跟在 URL 后面的
// 中文标点、括号、引号混进 uid，也避免把 `![](/api/attachments//content)` 这类
// 畸形写法抽出一个空串。
func isAttachUIDByte(c byte) bool {
	switch {
	case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		return true
	case c == '-' || c == '_':
		return true
	}
	return false
}

// minAttachUIDLen 是"看起来像 uid"的最短长度。
//
// 真实 uid 是 16 字节随机数的 base64url（22 字符，见 1.3）。这里只做**下限**校验：
// 历史导出包里可能带更短的 uid，宁可多保护几个字节，也不要因为长度规则变化而漏掉
// 一个真实引用（漏掉的后果是物理删除、不可恢复）。
const minAttachUIDLen = 8

// extractAttachRefs 从正文里抽出所有附件 uid，返回 `" uid1 uid2 "` 形态的串。
//
// 为什么两端都留空格：清理前的复查用 `instr(attach_refs, ' uid ')` 做**整词**匹配。
// 直接 `instr(attach_refs, uid)` 会让 uid A 命中 uid B 的子串（22 字符的 base64url
// 里出现 8 字符的重合并不罕见），那种误判的代价是"该删的没删"，虽然方向安全，
// 但会让孤儿永远清不掉；加上定界符后两侧都精确。
//
// 去重是必须的：同一张图在正文里出现十次，没必要存十遍。
//
// 【第二十一轮】两种链接形态都要抽：`/api/attachments/<uid>/content` 与
// `attachment://<uid>`（后者是导出 / 导入侧承认的存量形态，见 attachScheme）。
func extractAttachRefs(content string) string {
	if !strings.Contains(content, attachRefPrefix) && !strings.Contains(content, attachScheme) {
		return ""
	}
	var b strings.Builder
	seen := make(map[string]struct{}, 8)
	for i := 0; i < len(content); {
		// 取"最早出现的那个前缀"：两种形态可以混排在同一段正文里。
		hit, plen := -1, 0
		for _, p := range attachRefPrefixes {
			if j := strings.Index(content[i:], p); j >= 0 && (hit < 0 || j < hit) {
				hit, plen = j, len(p)
			}
		}
		if hit < 0 {
			break
		}
		start := i + hit + plen
		end := start
		for end < len(content) && isAttachUIDByte(content[end]) {
			end++
		}
		uid := content[start:end]
		i = end
		if len(uid) < minAttachUIDLen {
			continue
		}
		if _, ok := seen[uid]; ok {
			continue
		}
		seen[uid] = struct{}{}
		b.WriteByte(' ')
		b.WriteString(uid)
	}
	if b.Len() == 0 {
		return ""
	}
	b.WriteByte(' ')
	return b.String()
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
	// 【第 32 轮 · 修真实缺陷】force 必须连 `history_enabled` 一起绕开。
	//
	// 5.9 原文是"回滚前**强制**把当前内容插入历史"。"强制"如果被一个"省磁盘"的
	// 开关关掉，恢复就变成**永久不可撤销**的操作 —— 而对话框在"恢复此版本"按钮
	// 旁边正写着"恢复前会自动把当前内容存入版本历史"。那是界面在替后端撒谎，
	// 而且撒谎的时机恰是用户最需要反悔的时候。
	//
	// 开关的语义必须收窄成一句话：**它只关掉"普通编辑的自动快照"**，不关安全网。
	// 恢复（restore）与合并（merge）都是用户此刻主动发起的破坏性动作，各留一版
	// 的代价可以忽略，而丢掉的信任补不回来。这与 Obsidian 的取舍一致：它的
	// file recovery 关闭后确实不再快照，但它**没有**"恢复前自动留一版"这条承诺；
	// 本项目既然写了，就必须做到。
	if !force && !prefBool(ctx, conn, "history_enabled", true) {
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
	// 【第十七轮】同时记下这一版正文引用的附件 uid（migration 013）。
	// 附件清理任务看不到 zlib 压缩的 BLOB，只能靠这一列判断"历史版本还在用它"。
	// 空串表示"这一版确实没有附件引用"，与 NULL（存量未回填）语义不同。
	_, err = conn.ExecContext(ctx,
		`INSERT INTO note_versions(note_id, title, content, size, created_at, attach_refs)
		 VALUES(?, ?, ?, ?, ?, ?)`, noteID, title, blob, len(content), now, extractAttachRefs(content))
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

// PruneVersionsResult 是全局版本裁剪（5.9「清理：定时任务，启动时 + 每 24 h」）
// 的统计。两种上限分别计数，日志里能看清是哪条策略生效。
type PruneVersionsResult struct {
	ByAge int // 按 history_retain_days 过期而删掉的行数
	ByMax int // 按 history_max_versions 超量而删掉的行数
}

// PruneAllVersions 对**全库**执行一次 5.9 的双上限裁剪（∩：最近 N 天 ∩ 单篇最近 M 版）。
//
// 【第十九轮 · P2】为什么必须有这个全局任务 —— `pruneVersions` 只在**保存 / 恢复**
// 时按篇调用，于是长期不编辑的笔记再也没有保存动作，它的版本行永远不会过期：
// 用户把 `history_retain_days` 从 90 改成 7，那篇半年前的笔记仍留着几十个版本，
// 磁盘只增不减。这不是"可选的优化"，方案书两处都明确要求它存在：
//
//   - 5.9 的「清理 | 定时任务 | 启动时 + 每 24 h」；
//   - 5.12 的后台任务清单（导入、备份、FTS 重建、孤儿附件清理、**版本裁剪**、回收站清理）。
//
// 而且 `002_indexes.sql` 里 `idx_versions_time` 的注释就写着"版本历史的**全局**
// 时间清理（跨笔记按 created_at 扫描）"—— 索引早就为这条路径建好了，只是任务一直没写。
//
// 顺序与 5.2.2 的 PruneTrash → 孤儿附件清理同理：调度器把本任务排在孤儿附件清理
// **之前**，让"被裁掉的版本"失去的那部分附件引用能在同一轮里被 GC 看到。
func PruneAllVersions(ctx context.Context, d *sql.DB, now string) (*PruneVersionsResult, error) {
	res := &PruneVersionsResult{}
	// `history_enabled=false` 也照常裁剪：这个开关的语义是"不再记录新版本"，
	// 不是"冻结已有版本"。若借它跳过裁剪，"关闭版本历史"反而变成永久占用磁盘，
	// 与 5.9 的保留策略语义相反。
	days := prefInt(ctx, d, "history_retain_days", 30)
	maxN := prefInt(ctx, d, "history_max_versions", 30)

	// cutoff 口径与 pruneVersions 完全一致（同一偏好、同一 UTC 截断），
	// 否则同一篇笔记在"保存时裁"和"定时裁"之间会出现两种不同的边界。
	var cutoff string
	if days > 0 {
		if t, err := time.Parse(time.RFC3339, now); err == nil {
			cutoff = t.AddDate(0, 0, -days).UTC().Format("2006-01-02T15:04:05Z")
		}
	}

	err := db.WithWriteTx(ctx, d, func(conn *sql.Conn) error {
		// ① 按天：一条全库 DELETE，走 idx_versions_time。
		if cutoff != "" {
			r, err := conn.ExecContext(ctx,
				`DELETE FROM note_versions WHERE created_at < ?`, cutoff)
			if err != nil {
				return err
			}
			if n, err := r.RowsAffected(); err == nil {
				res.ByAge = int(n)
			}
		}
		// ② 按数量：先找出**确实超限**的笔记再逐篇裁。
		//
		// 不用 `ROW_NUMBER() OVER (PARTITION BY note_id)` 一把删：那会给全表每一行
		// 都算一次行号，只为删掉极少数超额行；而"超限笔记"通常只有极少数几篇
		// （活跃笔记在保存时就已经被 pruneVersions 裁到 maxN 以内）。
		if maxN <= 0 {
			return nil
		}
		rows, err := conn.QueryContext(ctx,
			`SELECT note_id FROM note_versions GROUP BY note_id HAVING COUNT(*) > ?`, maxN)
		if err != nil {
			return err
		}
		var over []int64
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				_ = rows.Close()
				return err
			}
			over = append(over, id)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		// 必须先 Close 再在同一条连接上发 DELETE（单连接上未读完的游标会挡住写）。
		_ = rows.Close()
		for _, noteID := range over {
			r, err := conn.ExecContext(ctx,
				`DELETE FROM note_versions WHERE note_id = ?
				  AND id NOT IN (SELECT id FROM note_versions WHERE note_id = ?
				                 ORDER BY id DESC LIMIT ?)`,
				noteID, noteID, maxN)
			if err != nil {
				return err
			}
			if n, err := r.RowsAffected(); err == nil {
				res.ByMax += int(n)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return res, nil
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
	// 【第二十六轮】回滚同样可能把正文里的图片引用整段抹掉（恢复到更早的无图版本）。
	// 与 UpdateNote 对称，提交后也要即时释放这些附件，否则它们会一直挂在 note_id 上。
	var oldContent string
	err := db.WithWriteTx(ctx, d, func(conn *sql.Conn) error {
		// 【第 30 轮 · B4】4.10 回收站只读：版本回滚会改正文 / 标题 / version
		// 并制造一条新历史，与只读约定直接冲突。此前只有 UpdateNote 拦了，
		// 这条链路（POST /api/notes/:uid/restore/:vid）完全敞开。
		if err := requireEditableID(ctx, conn, noteID); err != nil {
			return err
		}
		var curTitle, curContent, curUID, curMeta, curUpdated string
		var curVersion int
		err := conn.QueryRowContext(ctx,
			`SELECT uid, title, content, metadata, version, COALESCE(updated_at,'')
			   FROM notes WHERE id = ?`, noteID).
			Scan(&curUID, &curTitle, &curContent, &curMeta, &curVersion, &curUpdated)
		if err == sql.ErrNoRows {
			return apierr.New(apierr.NotFound, "笔记不存在")
		}
		if err != nil {
			return err
		}
		if curVersion != version {
			conflict = newConflictPayload(curUID, curVersion, curTitle, curContent, curUpdated)
			return apierr.New(apierr.VersionConflict, "笔记已在其他设备被修改")
		}
		oldContent = curContent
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
		// 【第十七轮 · A8】回滚后把 metadata 与回滚后的正文对齐：imageSizes 里
		// 正文已不再引用的 uid 键、以及 cover 指向已失效附件的引用都要清掉，
		// 否则封面 / 尺寸会与正文里的附件 uid 对不上。只做减法，不改正文、
		// 不删任何附件行；与下面的 CAS 写在同一条 UPDATE 里，version 仍只 +1。
		alignedMeta, err := alignRestoredMetadata(ctx, conn, curMeta, target)
		if err != nil {
			return err
		}
		// 与 5.2 同一套写法：单条原子 CAS，RowsAffected==0 → 409
		res, err := conn.ExecContext(ctx,
			`UPDATE notes SET title = ?, content = ?, metadata = ?, word_count = ?,
			        version = version + 1, updated_at = ?
			  WHERE id = ? AND version = ?`,
			vTitle, target, alignedMeta, codePoints(target), now, noteID, version)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			conflict = newConflictPayload(curUID, curVersion, curTitle, curContent, curUpdated)
			return apierr.New(apierr.VersionConflict, "笔记已在其他设备被修改")
		}
		// 正文被回滚改写 → 三个派生索引必须重建（与 UpdateNote 同一口径）。
		// tasks 尤其不能漏：少这一句，回滚后的任务会停留在回滚前的状态。
		if err := RebuildLinks(ctx, conn, noteID, target, now); err != nil {
			return err
		}
		// 【第十七轮】回滚后正文里重新出现的附件，若已在待清理队列里，就地拉回
		// （幂等）：否则用户看到的是一篇"图片已进入 30 天倒计时"的笔记 —— 明明
		// 恢复了版本，图却还会在某天突然消失。清 orphaned_at 即可，不动物理文件。
		// 【第二十轮】统一走 rebindOrphanAttachments（与 UpdateNote 同一出口），
		// 谓词从"只解析正文"扩到正文 + metadata，覆盖 cover / imageSizes 的引用。
		if err := rebindOrphanAttachments(ctx, conn, noteID,
			target, alignedMeta, curContent, curMeta); err != nil {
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
	ReleaseRemovedBodyAttachments(ctx, d, oldContent, n.Content, now)
	// P6：回滚改了 title/content，搜索候选集与摘要必须按新正文重算。
	InvalidateSearchCache()
	return n, nil, nil
}

// alignRestoredMetadata 回滚后把 metadata 与回滚后的正文对齐（第十七轮 · A8）。
//
// 只做减法：① imageSizes 以附件 uid 为键，删掉回滚后正文不再引用的键；
// ② cover 指向的附件在 attachments 表中已不存在或已 orphaned 时清掉 cover，
// 避免展示裂图。用 map[string]any 读写保证未知字段不丢失；不改正文、
// 不删任何附件行，解析失败一律原样返回。
func alignRestoredMetadata(ctx context.Context, conn *sql.Conn, meta, content string) (string, error) {
	var m map[string]interface{}
	if err := json.Unmarshal([]byte(meta), &m); err != nil || m == nil {
		return meta, nil
	}
	changed := false
	if obj, ok := m["imageSizes"].(map[string]interface{}); ok {
		for k := range obj {
			// 与 CountAttachmentRefs 同源：instr(content, uid) 命中即算仍被引用。
			if !strings.Contains(content, k) {
				delete(obj, k)
				changed = true
			}
		}
		if len(obj) == 0 {
			delete(m, "imageSizes")
			changed = true
		}
	}
	if s, ok := m["cover"].(string); ok && s != "" {
		cuid := AttachmentUIDFromCover(s)
		if cuid != "" {
			var live int
			if err := conn.QueryRowContext(ctx,
				`SELECT COUNT(*) FROM attachments WHERE uid = ? AND orphaned_at IS NULL`,
				cuid).Scan(&live); err != nil {
				return meta, err
			}
			if live == 0 {
				delete(m, "cover")
				changed = true
			}
		}
	}
	if !changed {
		return meta, nil
	}
	out, err := json.Marshal(m)
	if err != nil {
		return meta, err
	}
	return string(out), nil
}
