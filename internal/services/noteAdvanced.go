package services

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"notes/internal/apierr"
	"notes/internal/db"
)

// 笔记重组与批量：复制 / 合并 / 批量操作（5.2）。

// rewriteAttachmentLinks 把正文 / metadata 里的附件链接按 idMap 改写成新 uid。
//
// 【第二十四轮】两种形态都认：
//
//   - `/api/attachments/<uid>/content`：当前写法；
//   - `attachment://<uid>`：导出 / 导入侧承认的存量形态
//     （版本引用索引 extractAttachRefs 也是两种都抽，见 versionService.go）。
//
// 只认这两种带形态的写法，不对裸 uid 做全局替换：正文里 uid 也可能只是一段
// 普通文本，误改会破坏用户内容。裸 uid 出现在 metadata.cover / imageSizes 键里，
// 由 rewriteCoverUID / rewriteImageSizeKeys / remapImportMetadata 按 key 精确处理。
//
// 复制、合并、导入的链接重写必须共用这一个出口 —— 第 16 轮修过"合并后源笔记
// 附件没迁走"的延迟数据丢失，若这三处各拼一份字符串，新增一种链接形态时
// 必然又漏一处。
func rewriteAttachmentLinks(text string, idMap map[string]string) string {
	if len(idMap) == 0 {
		return text
	}
	// 长 uid 先替换：否则 `attachment://abc` 会把 `attachment://abcdef` 的前缀
	// 改掉，留下 `attachment://<新uid>def` 这种既不是链接又不是原文的字符串。
	keys := make([]string, 0, len(idMap))
	for old := range idMap {
		keys = append(keys, old)
	}
	sort.Slice(keys, func(i, j int) bool { return len(keys[i]) > len(keys[j]) })
	for _, old := range keys {
		neu := idMap[old]
		if old == "" || neu == "" || old == neu {
			continue
		}
		text = strings.ReplaceAll(text,
			"/api/attachments/"+old+"/content",
			"/api/attachments/"+neu+"/content")
		text = strings.ReplaceAll(text, attachScheme+old, attachScheme+neu)
	}
	return text
}

// rewriteBodyAttachmentLinks 是**正文专用**的改号出口（第 29 轮）。
//
// 方案书 5.11.3 明确"只替换 URL，语法形态一律不动"：代码块里的示例 URL、
// 行内代码、以及"示例见 attachment://<uid>"这类裸文本都属于用户正文，改了
// 就再也还原不回来。旧实现在复制 / 合并 / 导入三处直接全文 ReplaceAll，
// 于是 portable 包回导时连代码块示例都被换号（W4b 实测打脸）。
//
// 与导出侧 rewriteAttachLinks、导入侧 collectResources 共用同一套 URL 段扫描器
// （Markdown / HTML / GFM 参考式定义），改号本身仍委托给唯一底层出口
// rewriteAttachmentLinks —— 两种链接形态只在这一处定义，新增形态不会漏改。
func rewriteBodyAttachmentLinks(body string, idMap map[string]string) string {
	if len(idMap) == 0 {
		return body
	}
	spans := append(scanMarkdownURLs(body), scanHTMLURLs(body)...)
	spans = append(spans, scanRefDefURLs(body)...)
	if len(spans) == 0 {
		return body
	}
	sort.SliceStable(spans, func(i, j int) bool { return spans[i].start < spans[j].start })
	var b strings.Builder
	last := 0
	for _, u := range spans {
		if u.start < last || u.start >= u.end || u.end > len(body) {
			continue // 重叠段：前一段已消费，跳过避免回写错位
		}
		b.WriteString(body[last:u.start])
		b.WriteString(rewriteAttachmentLinks(body[u.start:u.end], idMap))
		last = u.end
	}
	b.WriteString(body[last:])
	return b.String()
}

// ── 复制 ─────────────────────────────────────────────────────────────

// DuplicateNote 复制一篇笔记（5.2）。
//
// 四类引用分别处理：
//  1. 正文中的 `/note/<uid>` **笔记链接**保持原样 —— 副本是独立副本，不复制出链关系；
//  2. 正文中的 `/api/attachments/<uid>/content` **附件链接**改写为新附件 uid；
//  3. `metadata.cover` 同样改写；
//  4. **`metadata.imageSizes` 的键必须同步重写**（旧附件 uid → 新附件 uid），
//     否则 5.2.3 以 uid 为键的尺寸偏好在副本里全部失效。
//
// 原笔记的附件**逐条新建 attachments 行**（新 uid、note_id 指向副本、
// filepath 指向同一物理文件），物理文件因 sha256 去重不额外占空间。
func DuplicateNote(ctx context.Context, d *sql.DB, uid, now string) (*Note, error) {
	var newID int64
	err := db.WithWriteTx(ctx, d, func(conn *sql.Conn) error {
		var src struct {
			ID       int64
			Title    string
			Content  string
			Metadata string
			FolderID sql.NullInt64
		}
		err := conn.QueryRowContext(ctx,
			`SELECT id, title, content, metadata, folder_id FROM notes WHERE uid = ?`, uid).
			Scan(&src.ID, &src.Title, &src.Content, &src.Metadata, &src.FolderID)
		if err == sql.ErrNoRows {
			return apierr.New(apierr.NotFound, "笔记不存在")
		}
		if err != nil {
			return err
		}
		// 【第 30 轮】4.10 回收站只读：复制虽不改源笔记，但仍不允许把一篇
		// 只读笔记变成新的可编辑副本（绕过只读约定的等价路径）。
		if err := requireEditableID(ctx, conn, src.ID); err != nil {
			return err
		}

		// 附件复制：新建行指向副本，物理文件共用（sha256 去重）
		var atts []attachmentRow
		rows, err := conn.QueryContext(ctx,
			`SELECT uid, filename, filepath, mime_type, size, sha256
			   FROM attachments WHERE note_id = ? AND orphaned_at IS NULL`, src.ID)
		if err != nil {
			return err
		}
		for rows.Next() {
			var a attachmentRow
			if err := rows.Scan(&a.UID, &a.Filename, &a.Filepath, &a.Mime, &a.Size, &a.Sha); err != nil {
				_ = rows.Close()
				return err
			}
			atts = append(atts, a)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		_ = rows.Close()

		newUID, err := NewUID()
		if err != nil {
			return err
		}
		// 【第四十轮】副本同样不占位置：手动序是视图级的，位置只在用户显式排序时写入。
		// 【第十六轮】标题后缀用带括号的「（副本）」：与中文文档软件（WPS /
		// 腾讯文档 / 飞书文档）的副本命名一致。原来直接拼 `+ "副本"` 会让
		// 英文标题变成 "Meeting notes副本"（中英粘连），且"副本"两字贴着原名
		// 时容易被读成原标题的一部分。
		res, err := conn.ExecContext(ctx,
			`INSERT INTO notes(uid, title, content, aliases, metadata, folder_id,
		                   word_count, created_at, updated_at)
		 VALUES(?, ?, ?, '', ?, ?, ?, ?, ?)`,
			newUID, src.Title+"（副本）", src.Content, src.Metadata, src.FolderID,
			codePoints(src.Content), now, now)
		if err != nil {
			return err
		}
		newID, err = res.LastInsertId()
		if err != nil {
			return err
		}

		content := src.Content
		meta := src.Metadata
		idMap := make(map[string]string, len(atts))
		for _, a := range atts {
			nu, err := NewUID()
			if err != nil {
				return err
			}
			if _, err := conn.ExecContext(ctx,
				`INSERT INTO attachments(uid, note_id, filename, filepath, mime_type,
				                         size, sha256, created_at)
				 VALUES(?, ?, ?, ?, ?, ?, ?, ?)`,
				nu, newID, a.Filename, a.Filepath, a.Mime, a.Size, a.Sha, now); err != nil {
				return err
			}
			idMap[a.UID] = nu
		}

		if len(atts) > 0 {
			// 【第二十四轮】两种链接形态一起改（原来只改 /api/attachments/…）
			content = rewriteBodyAttachmentLinks(content, idMap)
			// metadata 是结构化 JSON，不是 Markdown；这里仍走全文形态改号，
			// 裸 uid 的 cover / imageSizes 键另由下面两个函数按 key 精确处理。
			meta = rewriteAttachmentLinks(meta, idMap)
			// imageSizes 以**附件 uid 为键**，键必须同步重写（5.2）
			meta = rewriteImageSizeKeys(meta, idMap)
			// 【第十七轮 · A6】metadata.cover 存的是**裸 uid**（不含 URL 前缀），
			// 上面针对 URL 的 strings.ReplaceAll 够不到它；不改的话副本封面仍指向
			// 源笔记的附件行，源笔记被彻底删除 → markOrphaned → 30 天后副本封面裂图。
			meta = rewriteCoverUID(meta, idMap)
			// 【第十七轮 · A7】写 content/metadata 的 UPDATE 统一递增 version
			// （前端三方比较负责自动合并仅 metadata 不同的情形）。
			if _, err := conn.ExecContext(ctx,
				`UPDATE notes SET content = ?, metadata = ?, version = version + 1, updated_at = ? WHERE id = ?`,
				content, meta, now, newID); err != nil {
				return err
			}
		}

		// 标签关联一并复制（note_tags 是 (note_id, tag_id) 复合主键）
		_, err = conn.ExecContext(ctx,
			`INSERT OR IGNORE INTO note_tags(note_id, tag_id)
			  SELECT ?, tag_id FROM note_tags WHERE note_id = ?`, newID, src.ID)
		if err != nil {
			return err
		}
		// 5.7.1：tasks 是正文的**派生索引**，副本带着同样的正文就必须有同样的任务。
		// 这与 note_links 不同 —— 后者是关系数据，"副本不复制出链关系"是刻意的；
		// tasks 不重建的话，副本的任务会在任务视图里凭空消失。
		if err := RebuildTasks(ctx, conn, newID, content, now); err != nil {
			return err
		}
		// 5.8.2：复制是一次新建，delta = 全篇码点数。
		return recordDailyStat(ctx, conn, newID, "", content, now)
	})
	if err != nil {
		return nil, err
	}
	n, err := GetNoteByID(ctx, d, newID)
	if err != nil {
		return nil, err
	}
	// 副本是绕过 CreateNote 的直接 INSERT：必须补登记内存索引，否则副本标题在
	// 重启前无法被 `[[标题]]` 解析、也进不了提及面板；搜索缓存同样要失效。
	UpdateMentionIndex(n.ID, n.UID, n.Title, aliasesFromMetadata(string(n.Metadata)), n.UpdatedAt)
	ClearGraphCache()
	InvalidateSearchCache()
	return n, nil
}

// attachmentRow 是复制时需要逐条重建的附件行。
type attachmentRow struct {
	UID      string
	Filename string
	Filepath string
	Mime     string
	Size     int
	Sha      string
}

// rewriteImageSizeKeys 把 metadata.imageSizes 的旧附件 uid 键改写成新 uid。
//
// 5.2 明确要求"**imageSizes 的键必须同步重写**"，否则 5.2.3 以 uid 为键的尺寸
// 偏好在副本里全部失效 —— 表现是副本里的图片全部回到默认尺寸，用户以为是 bug。
//
// 只改键、不改值；解析失败时原样返回（metadata 非法不应让复制整笔失败）。
func rewriteImageSizeKeys(meta string, idMap map[string]string) string {
	if len(idMap) == 0 {
		return meta
	}
	var m map[string]interface{}
	if err := json.Unmarshal([]byte(meta), &m); err != nil || m == nil {
		return meta
	}
	raw, ok := m["imageSizes"]
	if !ok {
		return meta
	}
	obj, ok := raw.(map[string]interface{})
	if !ok {
		return meta
	}
	next := make(map[string]interface{}, len(obj))
	changed := false
	for k, v := range obj {
		if nu, exists := idMap[k]; exists {
			next[nu] = v
			changed = true
			continue
		}
		next[k] = v
	}
	if !changed {
		return meta
	}
	m["imageSizes"] = next
	out, err := json.Marshal(m)
	if err != nil {
		return meta
	}
	return string(out)
}

// rewriteCoverUID 把 metadata.cover 的裸附件 uid 按 idMap 改写成新 uid
// （第十七轮 · A6）。
//
// cover 是**字符串标量**而不是对象键：它存的是附件 uid（见 coverService.go 开头），
// 不含 `/api/attachments/.../content` 前缀，所以 DuplicateNote 里针对 URL 的
// strings.ReplaceAll 改不到它。副本若沿用源 uid，源笔记彻底删除后封面会裂图。
// 兼容历史整条路径写法（AttachmentUIDFromCover 提取 uid），只替换 cover 值里的
// 旧 uid、保持其原有形态；解析失败或 idMap 未命中一律原样返回，未知字段不丢失。
func rewriteCoverUID(meta string, idMap map[string]string) string {
	if len(idMap) == 0 {
		return meta
	}
	var m map[string]interface{}
	if err := json.Unmarshal([]byte(meta), &m); err != nil || m == nil {
		return meta
	}
	s, ok := m["cover"].(string)
	if !ok || s == "" {
		return meta
	}
	old := AttachmentUIDFromCover(s)
	nu, exists := idMap[old]
	if !exists {
		return meta
	}
	m["cover"] = strings.ReplaceAll(s, old, nu)
	out, err := json.Marshal(m)
	if err != nil {
		return meta
	}
	return string(out)
}

// mergeImageSizes 把源笔记 metadata 里以**旧附件 uid** 为键的图片尺寸偏好，
// 按 idMap 换成**新 uid** 后并入目标笔记的 metadata（第十六轮）。
//
// 合并只搬正文与附件，源笔记的 metadata 其余字段（封面、mergedInto 等）属于
// "这篇笔记的身份"，不跟过去；唯独 imageSizes 是**正文里那张图**的显示参数，
// 键却是附件 uid —— 不迁就会在合并后全部失效（与 DuplicateNote 的
// rewriteImageSizeKeys 完全同因）。目标已有同名键时以目标的设置为准。
//
// 解析失败一律原样返回：metadata 非法不应让一次不可逆的合并整笔失败。
func mergeImageSizes(targetMeta, sourceMeta string, idMap map[string]string) string {
	if len(idMap) == 0 {
		return targetMeta
	}
	var sm map[string]interface{}
	if json.Unmarshal([]byte(sourceMeta), &sm) != nil || sm == nil {
		return targetMeta
	}
	src, ok := sm["imageSizes"].(map[string]interface{})
	if !ok || len(src) == 0 {
		return targetMeta
	}
	var tm map[string]interface{}
	if json.Unmarshal([]byte(targetMeta), &tm) != nil || tm == nil {
		tm = map[string]interface{}{}
	}
	dst, _ := tm["imageSizes"].(map[string]interface{})
	if dst == nil {
		dst = map[string]interface{}{}
	}
	changed := false
	for oldUID, v := range src {
		if nu, exists := idMap[oldUID]; exists {
			if _, taken := dst[nu]; !taken {
				dst[nu] = v
				changed = true
			}
		}
	}
	if !changed {
		return targetMeta
	}
	tm["imageSizes"] = dst
	out, err := json.Marshal(tm)
	if err != nil {
		return targetMeta
	}
	return string(out)
}

// ── 合并 ─────────────────────────────────────────────────────────────

// MergeInput 是 POST /api/notes/merge 的请求体（6.2）。
type MergeInput struct {
	SourceUID     string
	SourceVersion int
	TargetUID     string
	TargetVersion int
}

// MergeConflict 是合并冲突时随 409 回传的**两篇**服务端最新内容（3.1 / 5.2）。
type MergeConflict struct {
	Source *ConflictPayload `json:"source"`
	Target *ConflictPayload `json:"target"`
}

// MergeNotes 把 source 并入 target（5.2）。
//
// **两侧 version 都校验**：只校验 target 时，设备 A 编辑了 source、设备 B 编辑了
// target，合并会把 A 的最新内容静默并入 B 且 A 完全不知情 —— 这正是 1.0 明令
// 禁止的"最后写入直接覆盖"。
//
// 单事务内完成：① 校验两侧乐观锁；② 拼正文；③ source.metadata.mergedInto 指向
// target；④ source 软删除进回收站；⑤ target 记一个版本。
//
// **不改其他笔记的正文** —— 指向 source 的链接按悬空处理，不自动重定向。
func MergeNotes(ctx context.Context, d *sql.DB, in MergeInput, now string) (*Note, *MergeConflict, error) {
	var conflict *MergeConflict
	var targetID, sourceID int64
	err := db.WithWriteTx(ctx, d, func(conn *sql.Conn) error {
		type row struct {
			ID       int64
			Title    string
			Content  string
			Metadata string
			Version  int
			Updated  string
		}
		load := func(u string) (*row, error) {
			var r row
			err := conn.QueryRowContext(ctx,
				`SELECT id, title, content, metadata, version, updated_at FROM notes WHERE uid = ?`, u).
				Scan(&r.ID, &r.Title, &r.Content, &r.Metadata, &r.Version, &r.Updated)
			if err == sql.ErrNoRows {
				return nil, apierr.New(apierr.NotFound, "笔记不存在: "+u)
			}
			if err != nil {
				return nil, err
			}
			return &r, nil
		}
		src, err := load(in.SourceUID)
		if err != nil {
			return err
		}
		tgt, err := load(in.TargetUID)
		if err != nil {
			return err
		}
		if src.ID == tgt.ID {
			return apierr.New(apierr.InvalidArgument, "不能把笔记合并到自身")
		}
		// 【第 30 轮 · B3】4.10 回收站只读。此前合并既不过滤 deleted_at，
		// 还会把**已在回收站的源笔记**的 deleted_at 覆盖成 now（等于重置/延长
		// 30 天保留期，界面剩余天数与清理 cutoff 一起被改写）。源与目标都必须是
		// 活动笔记；合并产生的软删仍由本函数末尾那条 UPDATE 负责。
		if err := requireEditableID(ctx, conn, src.ID); err != nil {
			return err
		}
		if err := requireEditableID(ctx, conn, tgt.ID); err != nil {
			return err
		}
		if src.Version != in.SourceVersion || tgt.Version != in.TargetVersion {
			conflict = &MergeConflict{
				Source: &ConflictPayload{UID: in.SourceUID, Version: src.Version,
					Title: src.Title, Content: src.Content, UpdatedAt: src.Updated},
				Target: &ConflictPayload{UID: in.TargetUID, Version: tgt.Version,
					Title: tgt.Title, Content: tgt.Content, UpdatedAt: tgt.Updated},
			}
			return apierr.New(apierr.VersionConflict, "笔记已在其他设备被修改")
		}
		// 合并前先把 target 的当前内容入历史，让合并可回滚。
		// `force=true`：合并是不可逆操作（source 随后进回收站），这一版必须留下，
		// 不能被 15 分钟去重窗口吞掉（理由见 recordVersion 的注释）。
		if err := recordVersion(ctx, conn, tgt.ID, tgt.Title, tgt.Content, now, true); err != nil {
			return err
		}
		/*
		 * 【第十六轮 · 修延迟发作的数据丢失】源笔记的附件必须**随正文一起并入目标**。
		 *
		 * 根因：正文只是字符串拼接（`tgt.Content + "\n\n" + src.Content`），但
		 * attachments 行的 `note_id` 仍指向 source。source 随后软删进回收站；
		 * 用户清空回收站 / 回收站满 30 天自动清理时，markOrphaned() 会把这些行
		 * 置成 `note_id = NULL, orphaned_at = now`，宽限期一过物理文件被删 ——
		 * **目标笔记里所有来自源笔记的图片变成死链**。合并当场看不出问题，
		 * 属于最难被发现的一类数据丢失。
		 *
		 * 做法与 DuplicateNote 同口径：新 uid 的新行指向同一 sha256 物理文件
		 * （磁盘零增长），拼接进目标的正文链接同步改写；源笔记保留自己的行，
		 * 万一从回收站恢复仍是一篇自洽的笔记。
		 */
		srcPart := src.Content
		var srcAtts []attachmentRow
		attRows, err := conn.QueryContext(ctx,
			`SELECT uid, filename, filepath, mime_type, size, sha256
			   FROM attachments WHERE note_id = ? AND orphaned_at IS NULL`, src.ID)
		if err != nil {
			return err
		}
		for attRows.Next() {
			var a attachmentRow
			if err := attRows.Scan(&a.UID, &a.Filename, &a.Filepath, &a.Mime, &a.Size, &a.Sha); err != nil {
				_ = attRows.Close()
				return err
			}
			srcAtts = append(srcAtts, a)
		}
		if err := attRows.Err(); err != nil {
			_ = attRows.Close()
			return err
		}
		_ = attRows.Close()

		attIdMap := make(map[string]string, len(srcAtts))
		for _, a := range srcAtts {
			nu, err := NewUID()
			if err != nil {
				return err
			}
			if _, err := conn.ExecContext(ctx,
				`INSERT INTO attachments(uid, note_id, filename, filepath, mime_type,
				                         size, sha256, created_at)
				 VALUES(?, ?, ?, ?, ?, ?, ?, ?)`,
				nu, tgt.ID, a.Filename, a.Filepath, a.Mime, a.Size, a.Sha, now); err != nil {
				return err
			}
			attIdMap[a.UID] = nu
		}
		// 【第二十四轮】同 DuplicateNote：两种链接形态一起改，缺一种就会在
		// 源笔记彻底删除 30 天后留下目标笔记里的死链。
		srcPart = rewriteBodyAttachmentLinks(srcPart, attIdMap)
		// imageSizes 以附件 uid 为键，也要跟着迁过去（与 rewriteImageSizeKeys 同因）。
		mergedMeta := mergeImageSizes(tgt.Metadata, src.Metadata, attIdMap)

		merged := tgt.Content + "\n\n" + srcPart
		if _, err := conn.ExecContext(ctx,
			`UPDATE notes SET content = ?, metadata = ?, word_count = ?, version = version + 1, updated_at = ?
			  WHERE id = ?`, merged, mergedMeta, codePoints(merged), now, tgt.ID); err != nil {
			return err
		}
		if err := pruneVersions(ctx, conn, tgt.ID, now); err != nil {
			return err
		}
		/*
		 * 【第十七轮 · A12】标签并集继承。
		 *
		 * 标签是 SQLite 里的元数据（1.2 明确"不使用行内 #tag"），不属于正文，
		 * 因此"合并"这件事对它的正确处理不是什么都不做：源笔记随后进回收站，
		 * 用户在列表里再也看不到它的分类；目标不继承的话，合并等于把分类信息
		 * 一起埋了（30 天后彻底删除就真的没了）。
		 *
		 * 口径：**并集 + 去重**（INSERT OR IGNORE 依赖 note_tags 的复合主键），
		 * 源笔记的 note_tags **保持不动** —— 它仍可从回收站恢复，恢复后必须还是
		 * 原来那篇自洽的笔记。反过来这里若去删源标签，恢复出来的笔记就缺标签。
		 *
		 * 注意正文**不插分隔标记**：1.2 把合并正文写死为
		 * `target.content += "\n\n" + source.content`，插 `---` 之类属于
		 * "五个明确列举环节之外的正文改写"，且会让 `archive` 导出与库内不一致。
		 */
		if _, err := conn.ExecContext(ctx,
			`INSERT OR IGNORE INTO note_tags(note_id, tag_id)
			  SELECT ?, tag_id FROM note_tags WHERE note_id = ?`, tgt.ID, src.ID); err != nil {
			return err
		}
		// source：写 mergedInto 后软删除
		var m map[string]interface{}
		if err := json.Unmarshal([]byte(src.Metadata), &m); err != nil || m == nil {
			m = map[string]interface{}{}
		}
		m["mergedInto"] = in.TargetUID
		newMeta, err := json.Marshal(m)
		if err != nil {
			return err
		}
		if _, err := conn.ExecContext(ctx,
			// 【第十七轮 · A7】旁路 metadata 写统一递增 version（前端三方比较负责
			// 自动合并仅 metadata 不同的情形）；deleted_at 是软删状态，仍带 updated_at。
			`UPDATE notes SET metadata = ?, deleted_at = ?, version = version + 1, updated_at = ? WHERE id = ?`,
			string(newMeta), now, now, src.ID); err != nil {
			return err
		}
		// 步骤⑥：重建两篇的 note_links / note_mentions / tasks（5.2）。
		// FTS 由触发器自动同步，无需手工。
		if err := RebuildLinks(ctx, conn, tgt.ID, merged, now); err != nil {
			return err
		}
		if err := RebuildTasks(ctx, conn, tgt.ID, merged, now); err != nil {
			return err
		}
		if err := recordDailyStat(ctx, conn, tgt.ID, tgt.Content, merged, now); err != nil {
			return err
		}
		hitsT, truncT := scanMentions(merged, tgt.ID)
		if err := WriteMentions(ctx, conn, tgt.ID, hitsT, now); err != nil {
			return err
		}
		// 【审查修正 M2.4-F3】合并后正文超 200 KB 同样要标记（5.5.2"不静默丢失"）。
		if truncT {
			nm, err := SetMentionTruncated(mergedMeta, true)
			if err != nil {
				return err
			}
			// 【第十七轮 · A7】旁路 metadata 写统一递增 version（前端三方比较负责
			// 自动合并仅 metadata 不同的情形）；最终 version 由 GetNoteByID 重读回传。
			if _, err := conn.ExecContext(ctx,
				`UPDATE notes SET metadata = ?, version = version + 1, updated_at = ? WHERE id = ?`,
				nm, now, tgt.ID); err != nil {
				return err
			}
		}
		if err := RebuildLinks(ctx, conn, src.ID, src.Content, now); err != nil {
			return err
		}
		hitsS, _ := scanMentions(src.Content, src.ID)
		if err := WriteMentions(ctx, conn, src.ID, hitsS, now); err != nil {
			return err
		}
		// source 正文未变（只是被软删除），重建是为了让 tasks 与正文保持一致；
		// 不记日常统计 —— 软删除不是一次编辑。
		if err := RebuildTasks(ctx, conn, src.ID, src.Content, now); err != nil {
			return err
		}
		targetID = tgt.ID
		sourceID = src.ID
		return nil
	})
	if err != nil {
		return nil, conflict, err
	}
	// source 已软删除 → 从倒排表摘掉；图谱缓存整体清空（5.5.4 的"合并"行）
	DropMentionIndex(sourceID)
	ClearGraphCache()
	InvalidateSearchCache()
	n, err := GetNoteByID(ctx, d, targetID)
	if err != nil {
		return nil, nil, err
	}
	// target 正文已变（拼接），倒排表的 key 未变但保持同步更新一次，成本可忽略
	UpdateMentionIndex(targetID, n.UID, n.Title, aliasesFromMetadata(string(n.Metadata)), n.UpdatedAt)
	return n, nil, nil
}

// ── 批量 ─────────────────────────────────────────────────────────────

// BatchInput 是 POST /api/notes/batch 的请求体（6.2）。
type BatchInput struct {
	UIDs     []string
	Action   string
	FolderID *int64
	TagID    *int64
}

// BatchFailure 描述单条失败原因。
type BatchFailure struct {
	UID    string `json:"uid"`
	Reason string `json:"reason"`
}

// BatchResult 是批量操作的响应。
//
// **failed 恒为空**：批量是**单事务**、全成功或全失败（5.2），失败一律是整体
// 4xx/5xx。保留该字段仅为与未来可能的"部分成功"模式兼容，前端**不得**依赖它
// 做逐条提示。
type BatchResult struct {
	Succeeded int            `json:"succeeded"`
	Failed    []BatchFailure `json:"failed"`
}

// batchMax 是 3.3 的硬上限。
const batchMax = 200

// BatchNotes 批量操作（5.2）。
//
// 三条硬约束：单次 ≤ 200；**单事务**全成功或全失败；**不更新 updated_at**
// （避免整批笔记被顶到列表最前，也避免触发大量版本历史）。
func BatchNotes(ctx context.Context, d *sql.DB, in BatchInput, now string) (*BatchResult, error) {
	if len(in.UIDs) == 0 {
		return nil, apierr.New(apierr.InvalidArgument, "uids 不能为空")
	}
	if len(in.UIDs) > batchMax {
		return nil, apierr.New(apierr.InvalidArgument,
			fmt.Sprintf("单次批量操作不得超过 %d 条（3.3）", batchMax))
	}
	res := &BatchResult{Failed: []BatchFailure{}}
	var affected int64
	/*
	 * `purge`（回收站批量彻底删除）要拿**实际被删掉的那批 id**：事务提交后
	 * 得逐条摘掉倒排表索引（与 DeletePermanent 同一收尾），而 `RowsAffected`
	 * 只给数量。所以在事务里先查出"传入 uid ∩ 确实在回收站"的交集。
	 */
	var purgedIDs []int64
	/*
	 * 【第 31 轮】批量软删 / 恢复要拿**实际改变了状态的那批 id**，理由同上：
	 * 提交后要逐条维护倒排表（软删 DropMentionIndex、恢复 UpdateMentionIndex），
	 * 而 `RowsAffected` 只给数量。此处两个切片分别是两条支路的"真的动了"集合。
	 */
	var trashedIDs []int64
	var restoredIDs []int64
	err := db.WithWriteTx(ctx, d, func(conn *sql.Conn) error {
		ids := make([]int64, 0, len(in.UIDs))
		for _, u := range in.UIDs {
			var id int64
			if err := conn.QueryRowContext(ctx,
				`SELECT id FROM notes WHERE uid = ?`, u).Scan(&id); err != nil {
				if err == sql.ErrNoRows {
					return apierr.New(apierr.NotFound, "笔记不存在: "+u)
				}
				return err
			}
			ids = append(ids, id)
		}
		// 【第 30 轮 · B2】4.10 回收站只读。trash / restore / purge 这三个动作
		// 本身就以 deleted_at 为 SQL 条件（重复 trash、混入活动笔记都只是幂等
		// 忽略），无需守卫；其余动作（归档 / 取消归档 / 移动 / 加标签 / 去标签）
		// 一条 deleted_at 判断都没有，此前能静默改掉回收站笔记，恢复后凭空多出
		// 状态或分类。整批一次 COUNT，保持"全成功或全失败"的事务语义。
		if in.Action != "trash" && in.Action != "restore" && in.Action != "purge" {
			if err := requireAllEditable(ctx, conn, ids); err != nil {
				return err
			}
		}
		switch in.Action {
		case "trash":
			/*
			 * 【第 31 轮 · 修 B31-1】批量软删必须与单篇 `TrashNote` 记同样两列。
			 *
			 * 此前这里是一条裸的 `UPDATE notes SET deleted_at = ?`：
			 *   · `trashed_folder_path` 没写 ⇒ 多选删除的笔记恢复后全部落到
			 *     "未归类"（单篇删除却能回去），用户看到的是"同样点删除，
			 *     有的能回原位有的不能"；
			 *   · `trashed_daily_date` 没写 ⇒ 批量删掉的每日笔记恢复后从日历上
			 *     永久消失。
			 * 而多选删除恰恰是"清理一批"的主力路径，比单篇更常用。
			 *
			 * 先查"真的还在活动状态"的那批 id（已进回收站的不重复计入），
			 * 与 purge 分支同一手法。
			 */
			rows, err := conn.QueryContext(ctx, fmt.Sprintf(
				`SELECT id FROM notes WHERE id IN (%s) AND deleted_at IS NULL`,
				placeholders(len(ids))), toArgs(ids)...)
			if err != nil {
				return err
			}
			for rows.Next() {
				var id int64
				if err := rows.Scan(&id); err != nil {
					_ = rows.Close()
					return err
				}
				trashedIDs = append(trashedIDs, id)
			}
			if err := rows.Err(); err != nil {
				_ = rows.Close()
				return err
			}
			_ = rows.Close()
			if len(trashedIDs) == 0 {
				// 全都已经在回收站里：不是错误，就是空操作（幂等重试会走到这里）。
				break
			}
			rs, err := conn.ExecContext(ctx, trashOriginSQL()+fmt.Sprintf(
				`id IN (%s) AND deleted_at IS NULL`, placeholders(len(trashedIDs))),
				append([]interface{}{now}, toArgs(trashedIDs)...)...)
			if err != nil {
				return err
			}
			// 用实际影响行数而非入参数：已进回收站的笔记不会被重复计入，
			// 否则 succeeded 会虚高（前端据此提示"N 篇已删除"）。
			affected, err = rs.RowsAffected()
			if err != nil {
				return err
			}
		case "restore":
			/*
			 * 【第 31 轮 · 修 B31-2】批量恢复必须逐篇走 `restoreOneNoteTx`。
			 *
			 * 此前是一条 `UPDATE notes SET deleted_at = NULL`：不重建原文件夹、
			 * 也不清 `trashed_folder_path` / `trashed_daily_date`。后果有三层：
			 *   ① 多选恢复的笔记全部落到"未归类"（单篇恢复能回原位）；
			 *   ② 残留的路径列会被下一次 `COALESCE` 当成"原位置"复活 ——
			 *      用户把笔记移到收件箱后再删，恢复时却飞回几年前那个文件夹；
			 *   ③ 每日笔记从日历上永久消失。
			 *
			 * 逐篇处理是可接受的代价：批量上限 200 条（3.3），且只有真正需要
			 * 重建文件夹的那几篇才会多出几条 SQL（`restoreOneNoteTx` 内部按需）。
			 */
			rows, err := conn.QueryContext(ctx, fmt.Sprintf(
				`SELECT id FROM notes WHERE id IN (%s) AND deleted_at IS NOT NULL`,
				placeholders(len(ids))), toArgs(ids)...)
			if err != nil {
				return err
			}
			for rows.Next() {
				var id int64
				if err := rows.Scan(&id); err != nil {
					_ = rows.Close()
					return err
				}
				restoredIDs = append(restoredIDs, id)
			}
			if err := rows.Err(); err != nil {
				_ = rows.Close()
				return err
			}
			_ = rows.Close()
			if len(restoredIDs) == 0 {
				break
			}
			for _, id := range restoredIDs {
				ok, rerr := restoreOneNoteTx(ctx, conn, id)
				if rerr != nil {
					return rerr
				}
				if ok {
					affected++
				}
			}
		case "archive", "unarchive":
			v := 1
			if in.Action == "unarchive" {
				v = 0
			}
			// 【审查修正 M2.10-C4｜实参顺序错位：批量归档改的是**别的笔记**】
			//
			// 占位符顺序是 `SET ?` → `IN (?)` → `<> ?`，而原实参写成
			// `append([]interface{}{v, v}, toArgs(ids)...)` = [v, v, id...]，
			// 于是 `IN` 绑成了 v（0 或 1）、`<>` 绑成了笔记 id ——
			// 批量归档实际改的是 **id = v 的那条笔记**（通常是库里最早的某篇），
			// 用户勾选的那批**纹丝不动**。
			//
			// 比"没生效"更糟的是它**静默**：返回 200、succeeded 还可能是 1
			// （确实改到了另一行），前端提示"N 篇已归档"，用户看到的却是一篇
			// 无关笔记被归档、自己选的没变 —— 且已不可撤销地污染了别人的状态。
			//
			// 正确顺序必须是 [v, ids..., v]：SET / IN / <> 各就各位。
			// 同文件其余分支（trash / restore / move / removeTag）顺序都对，
			// 只有这一处错位。
			args := append([]interface{}{v}, toArgs(ids)...)
			rs, err := conn.ExecContext(ctx, fmt.Sprintf(
				`UPDATE notes SET is_archived = ? WHERE id IN (%s) AND is_archived <> ?`,
				placeholders(len(ids))), append(args, v)...)
			if err != nil {
				return err
			}
			affected, err = rs.RowsAffected()
			if err != nil {
				return err
			}
		case "purge":
			/*
			 * 回收站的**批量彻底删除**（第七十五轮）。
			 *
			 * 为什么要有它：回收站是"批量处置"的典型场景（清掉一周里删错的一批），
			 * 而此前只有 `DELETE /api/notes/:uid/permanent` 一条一条删，以及
			 * `DELETE /api/notes/trash` 全清 —— 用户要么点 N 次、要么把不想删的
			 * 也一起清掉。行业口径（Google Drive 回收站、Apple 照片「最近删除」、
			 * Notion 垃圾箱）都支持"选中若干 → 永久删除"。
			 *
			 * 三条约束与单篇 `DeletePermanent` 严格一致（少一条就是两套语义）：
			 *   ① 只删**在回收站里的**（`deleted_at IS NOT NULL`）—— 传入一个
			 *      活动笔记的 uid 必须是无操作，绝不能借这个端点绕过回收站；
			 *   ② 被删笔记的附件先 `markOrphaned` 进待清理队列（不是立刻物理删）；
			 *   ③ 提交后逐条 `DropMentionIndex` + 一次 `ClearGraphCache`。
			 */
			rows, err := conn.QueryContext(ctx, fmt.Sprintf(
				`SELECT id FROM notes WHERE id IN (%s) AND deleted_at IS NOT NULL`,
				placeholders(len(ids))), toArgs(ids)...)
			if err != nil {
				return err
			}
			for rows.Next() {
				var id int64
				if err := rows.Scan(&id); err != nil {
					_ = rows.Close()
					return err
				}
				purgedIDs = append(purgedIDs, id)
			}
			if err := rows.Err(); err != nil {
				_ = rows.Close()
				return err
			}
			_ = rows.Close()
			if len(purgedIDs) == 0 {
				// 一条都不在回收站：不是错误，就是空操作（幂等重试会走到这里）。
				break
			}
			if err := markOrphaned(ctx, conn, purgedIDs, now); err != nil {
				return err
			}
			if _, err := conn.ExecContext(ctx, fmt.Sprintf(
				`DELETE FROM notes WHERE id IN (%s) AND deleted_at IS NOT NULL`,
				placeholders(len(purgedIDs))), toArgs(purgedIDs)...); err != nil {
				return err
			}
			affected = int64(len(purgedIDs))
		case "move":
			if in.FolderID == nil {
				return apierr.New(apierr.InvalidArgument, "move 必须提供 folderId")
			}
			var n int
			if err := conn.QueryRowContext(ctx,
				`SELECT count(*) FROM folders WHERE id = ?`, *in.FolderID).Scan(&n); err != nil {
				return err
			}
			if n == 0 {
				return apierr.New(apierr.NotFound, "文件夹不存在")
			}
			rs, err := conn.ExecContext(ctx, fmt.Sprintf(
				`UPDATE notes SET folder_id = ? WHERE id IN (%s)`,
				placeholders(len(ids))), append([]interface{}{*in.FolderID}, toArgs(ids)...)...)
			if err != nil {
				return err
			}
			affected, err = rs.RowsAffected()
			if err != nil {
				return err
			}
		case "addTag", "removeTag":
			if in.TagID == nil {
				return apierr.New(apierr.InvalidArgument, in.Action+" 必须提供 tagId")
			}
			var n int
			if err := conn.QueryRowContext(ctx,
				`SELECT count(*) FROM tags WHERE id = ?`, *in.TagID).Scan(&n); err != nil {
				return err
			}
			if n == 0 {
				return apierr.New(apierr.NotFound, "标签不存在")
			}
			if in.Action == "addTag" {
				for _, id := range ids {
					rs, err := conn.ExecContext(ctx,
						`INSERT OR IGNORE INTO note_tags(note_id, tag_id) VALUES(?, ?)`,
						id, *in.TagID)
					if err != nil {
						return err
					}
					n, err := rs.RowsAffected()
					if err != nil {
						return err
					}
					affected += n // 已打过该标签的不重复计入（INSERT OR IGNORE 返回 0）
				}
			} else {
				rs, err := conn.ExecContext(ctx, fmt.Sprintf(
					`DELETE FROM note_tags WHERE tag_id = ? AND note_id IN (%s)`,
					placeholders(len(ids))),
					append([]interface{}{*in.TagID}, toArgs(ids)...)...)
				if err != nil {
					return err
				}
				affected, err = rs.RowsAffected()
				if err != nil {
					return err
				}
			}
		default:
			return apierr.New(apierr.InvalidArgument, "未知 action: "+in.Action)
		}
		res.Succeeded = int(affected)
		return nil
	})
	if err != nil {
		return nil, err
	}
	// 【审查修正 M2.10-B2｜批量软删 / 恢复必须清图谱缓存】
	//
	// 单篇的 TrashNote / RestoreNote 都清了（noteWrite.go），但批量的
	// `trash` / `restore` 分支漏了 —— 它们改的是**同一批** `deleted_at`，
	// 而 5.5.4 第 5 步正是靠 `deleted_at IS NULL` 过滤节点的。漏清的后果是：
	// 批量删掉一批笔记后，图谱上这批节点**仍然在**，而列表、搜索、反链里都已经
	// 看不见它们 —— 又一处"只有图谱能看见已删笔记"，与该条注释要防的现象同源。
	//
	// archive / unarchive 也清：5.5.4 表格写的是"不清空"，理由是"节点集不变"，
	// 但 `isArchived` 就在节点载荷里，不清会让该字段长期停留在旧值（见
	// noteWrite.SetFlag 的 M2.10-C2 说明）。表格本身也写了"清空也不算错"。
	// move / addTag / removeTag **不清**：与图谱无关。
	// 只在**确实影响到了行**时清，空操作不清（缓存重建有成本）。
	// 【第 31 轮 · 修 B31-3】批量软删 / 恢复必须与单篇一样维护倒排表。
	//
	// 单篇 TrashNote 摘 key、RestoreNote 重新登记 key，批量两条支路此前只清了
	// 图谱缓存：结果 `[[` 补全与"未链接的提及"里，**批量删掉的笔记仍然在列**，
	// 点进去 404。倒排表是内存结构，重启才会自愈，所以这种不一致能持续几天。
	if len(trashedIDs) > 0 {
		for _, id := range trashedIDs {
			DropMentionIndex(id)
		}
	}
	if len(restoredIDs) > 0 {
		for _, id := range restoredIDs {
			var uid, title, aliases, updatedAt string
			if e := d.QueryRowContext(ctx,
				`SELECT uid, title, aliases, COALESCE(updated_at, '') FROM notes WHERE id = ?`, id).
				Scan(&uid, &title, &aliases, &updatedAt); e == nil {
				UpdateMentionIndex(id, uid, title, aliases, updatedAt)
			}
		}
	}
	if res.Succeeded > 0 && (in.Action == "trash" || in.Action == "restore" ||
		in.Action == "archive" || in.Action == "unarchive") {
		ClearGraphCache()
	}
	/*
	 * `purge` 的收尾与单篇 `DeletePermanent` 逐条对齐：行已经没了，但内存里的
	 * 两个派生产物还留着 key —— 不清的话，「未链接的提及」会继续列出这些已经
	 * 彻底不存在的笔记（点进去 404），图谱节点也会挂到缓存过期为止。
	 */
	if len(purgedIDs) > 0 {
		for _, id := range purgedIDs {
			DropMentionIndex(id)
		}
		ClearGraphCache()
	}
	// P6：批量删除 / 恢复 / 归档 / 移动 / 打标签都会改变搜索候选集或过滤维度。
	if res.Succeeded > 0 {
		InvalidateSearchCache()
	}
	return res, nil
}
