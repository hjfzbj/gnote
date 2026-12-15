package services

import (
	"archive/zip"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"notes/internal/apierr"
	"notes/internal/util"
)

// 导出（5.11 / 5.11.1 / 5.11.0）。
//
// 导出是**只读**操作：不持写锁、不阻塞编辑（3.3）。因此它走同步流式 ZIP ——
// 不落临时文件、无 jobId、无进度。代价是大数据量时浏览器下载框没有进度条、
// 失败只能整体重试；个人场景下全量导出是低频操作，不为此引入任务队列。

// MaxExportNotes 是单次导出的笔记上限（3.3 / 5.11.0）。
//
// **不得写成 5000 或 10000**：9.1 的 "10,000" 是**常态容量**不是上限，
// 把上限设成它会让"全量导出"在设计容量内就被拒绝，与功能名称自相矛盾。
const MaxExportNotes = 50000

// ── 参数解析 ─────────────────────────────────────────────────────────

// ParseExportScope 解析 scope（5.11.0）。空串按 all 处理。
//
// 【第四十三轮】新增四个视图级 scope，理由：导出的**粒度必须与列表页能看到的
// 范围同构**。此前只有 all / folder / tag，于是"导出收件箱""导出已归档"
// 这两件列表页一秒钟就能筛出来的事，用户只能先全部导出再自己挑 ——
// 行业里 Apple Notes / Joplin 的导出范围都直接跟着侧栏视图走。
//
//	· `inbox`    收件箱（`is_system` 文件夹 + `folder_id IS NULL`，排除每日笔记）
//	· `archived` 已归档
//	· `favorite` 收藏（口径同列表：`is_archived = 0` 才进收藏）
//	· `ids`      多选批量（`ids=1,2,3`），供列表页「选择 → 导出所选」
func ParseExportScope(raw string) (string, *apierr.Error) {
	switch strings.TrimSpace(raw) {
	case "", "all":
		return "all", nil
	case "folder":
		return "folder", nil
	case "tag":
		return "tag", nil
	case "inbox":
		return "inbox", nil
	case "archived":
		return "archived", nil
	case "favorite":
		return "favorite", nil
	case "ids":
		return "ids", nil
	case "daily":
		return "daily", nil
	case "folders":
		// 【第四十三轮】多个文件夹批量导出（`folderIds=1,2`）。
		//
		// 用户口径："可以是一个文件夹，可以是多个文件夹，也就是可以批量选择导出"。
		// 每个文件夹各自**递归包含子孙**（与单文件夹口径一致），合并去重 ——
		// 选了父又选子不会导出两遍。
		return "folders", nil
	}
	return "", apierr.New(apierr.InvalidArgument,
		"scope 只能是 all / folder / tag / inbox / archived / favorite / daily / folders / ids")
}

// ParseExportIDs 解析 `ids=1,2,3`（scope=ids 时使用）。
//
// 空串、全非法、超过上限一律 400 —— "导出一个空包"与"参数写错了"在用户看来
// 是两件事，静默返回空 ZIP 会让人以为数据没了。
func ParseExportIDs(raw string) ([]int64, *apierr.Error) {
	out, ae := parseIDList(raw, "ids", "笔记 id")
	if ae != nil {
		return nil, ae
	}
	return out, nil
}

// ParseExportFolderIDs 解析 `folderIds=1,2`（scope=folders 时使用）。
func ParseExportFolderIDs(raw string) ([]int64, *apierr.Error) {
	out, ae := parseIDList(raw, "folderIds", "文件夹 id")
	if ae != nil {
		return nil, ae
	}
	if len(out) > maxExportFolders {
		return nil, apierr.New(apierr.InvalidArgument,
			fmt.Sprintf("单次最多选择 %d 个文件夹", maxExportFolders))
	}
	return out, nil
}

// maxExportFolders 防止一次勾上千个文件夹（每条都要递归子树）。
const maxExportFolders = 500

func parseIDList(raw, name, what string) ([]int64, *apierr.Error) {
	parts := strings.Split(raw, ",")
	seen := make(map[int64]bool, len(parts))
	out := make([]int64, 0, len(parts))
	for _, p := range parts {
		s := strings.TrimSpace(p)
		if s == "" {
			continue
		}
		v, err := strconv.ParseInt(s, 10, 64)
		if err != nil || v <= 0 {
			return nil, apierr.New(apierr.InvalidArgument, name+" 必须是逗号分隔的"+what)
		}
		if seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	if len(out) == 0 {
		return nil, apierr.New(apierr.InvalidArgument, name+" 不能为空")
	}
	if len(out) > MaxExportNotes {
		return nil, apierr.New(apierr.InvalidArgument,
			fmt.Sprintf("单次导出不得超过 %d 项", MaxExportNotes))
	}
	return out, nil
}

// ParseExportMode 解析 mode（5.11.1）。空串按 archive 处理。
func ParseExportMode(raw string) (string, *apierr.Error) {
	switch strings.TrimSpace(raw) {
	case "", "archive":
		return "archive", nil
	case "portable":
		return "portable", nil
	}
	return "", apierr.New(apierr.InvalidArgument, "mode 只能是 archive / portable")
}

// ── metadata.json 的结构（5.11.1）──────────────────────────────────

// ExportMeta 是导出包的 metadata.json。
//
// 字段名与 5.11.1 的 schema **逐字一致** —— 导入侧按它重建文件夹路径、
// 复用 uid、恢复时间戳，任何一处改名都会让"导出再导入"的往返不再等价。
type ExportMeta struct {
	Version     int                `json:"version"`
	ExportedAt  string             `json:"exportedAt"`
	App         string             `json:"app"`
	Notes       []ExportNoteMeta   `json:"notes"`
	Folders     []ExportFolderMeta `json:"folders"`
	Tags        []ExportTagMeta    `json:"tags"`
	Attachments []ExportAttachMeta `json:"attachments"`
}

// ExportNoteMeta 是一篇笔记的元数据。
type ExportNoteMeta struct {
	UID        string          `json:"uid"`
	File       string          `json:"file"`
	Title      string          `json:"title"`
	Folder     string          `json:"folder"`
	Tags       []string        `json:"tags"`
	Metadata   json.RawMessage `json:"metadata"`
	IsPinned   bool            `json:"isPinned"`
	IsFavorite bool            `json:"isFavorite"`
	IsArchived bool            `json:"isArchived"`
	CreatedAt  string          `json:"createdAt"`
	UpdatedAt  string          `json:"updatedAt"`
}

// ExportFolderMeta 是一个文件夹。`path` 是完整路径，`parent` 是父路径（根为 null）。
type ExportFolderMeta struct {
	Name   string  `json:"name"`
	Path   string  `json:"path"`
	Parent *string `json:"parent"`
}

// ExportTagMeta 是一个标签。
type ExportTagMeta struct {
	Name  string `json:"name"`
	Color string `json:"color"`
}

// ExportAttachMeta 是一个附件。
type ExportAttachMeta struct {
	UID      string `json:"uid"`
	File     string `json:"file"`
	Filename string `json:"filename"`
	MimeType string `json:"mimeType"`
	Size     int64  `json:"size"`
	Sha256   string `json:"sha256"`
	NoteUID  string `json:"noteUid"`
}

// ── 主流程 ───────────────────────────────────────────────────────────

// ExportParams 是一次导出的全部输入。
type ExportParams struct {
	Scope   string  // all / folder / tag / inbox / archived / favorite / ids
	ID      int64   // scope=folder 时为 folderId，scope=tag 时为 tagId
	IDs     []int64 // scope=ids 时的笔记 id 列表（多选批量）
	Mode    string  // archive / portable
	DataDir string  // {DATA_DIR}，用于定位附件物理文件
}

// ExportResult 是导出的汇总（供 handler 写响应头 / 日志）。
type ExportResult struct {
	NoteCount       int
	AttachmentCount int
}

// WriteExport 流式生成导出 ZIP（5.11.1）。
//
// 写入顺序与 5.11.1 的目录树一致：metadata.json → notes/ → attachments/ → README.txt。
// 全程不落临时文件。
func WriteExport(ctx context.Context, d *sql.DB, w io.Writer, p ExportParams) (*ExportResult, error) {
	var ids []int64
	var err error
	if p.Scope == "ids" {
		ids, err = ResolveExportNotesByIDs(ctx, d, p.IDs)
	} else {
		ids, err = ResolveExportNotes(ctx, d, p.Scope, p.ID)
	}
	if err != nil {
		return nil, err
	}
	if len(ids) > MaxExportNotes {
		return nil, apierr.New(apierr.InvalidArgument,
			fmt.Sprintf("单次导出不得超过 %d 篇，请按文件夹分批", MaxExportNotes))
	}
	return WriteExportIDs(ctx, d, w, p, ids)
}

// writeExportIDs 是真正写 ZIP 的部分（范围已解析完毕）。
//
// 与 WriteExport 拆开的意义：**响应头必须在写第一个字节之前定好**。
// HTTP 一旦开始写 body，状态码就定了，之后才发现"超过 50000 篇"就只能返回一个
// 截断的坏压缩包。handler 先解析范围（可返回 400/404），再设头，最后才调这个函数。
func WriteExportIDs(ctx context.Context, d *sql.DB, w io.Writer, p ExportParams, ids []int64) (*ExportResult, error) {

	folders, folderPath, err := loadFolderPaths(ctx, d)
	if err != nil {
		return nil, err
	}
	notes, err := loadExportNotes(ctx, d, ids)
	if err != nil {
		return nil, err
	}
	tagsOf, err := loadNoteTags(ctx, d, ids)
	if err != nil {
		return nil, err
	}
	atts, err := loadExportAttachments(ctx, d, ids)
	if err != nil {
		return nil, err
	}

	// 附件 uid → 包内扩展名：portable 模式的链接重写依赖它。
	extOf := make(map[string]string, len(atts))
	for _, a := range atts {
		extOf[a.UID] = exportExtOf(a)
	}

	meta, err := buildExportMeta(notes, tagsOf, folders, atts, folderPath)
	if err != nil {
		return nil, err
	}

	zw := zip.NewWriter(w)
	// 收尾顺序不可颠倒：Close 会写中央目录，未 Close 的压缩包是坏的。
	if err := writeZipFile(zw, "metadata.json", mustJSON(meta)); err != nil {
		return nil, err
	}
	// P11：按批读取正文并写入 ZIP，不再先把全部笔记正文读进内存。
	// 50,000 篇 × 5 KB ≈ 250 MB 常驻是方案书 1.1「常驻内存 < 120 MB」的硬冲突；
	// 元数据（buildExportMeta）只读标题/文件夹/标签/时间，不读正文，故正文可以
	// 在写 notes/ 时按批取。批内顺序仍为 notes 切片的 id 序，ZIP 条目顺序不变。
	const exportBodyBatch = 500
	for start := 0; start < len(notes); start += exportBodyBatch {
		end := start + exportBodyBatch
		if end > len(notes) {
			end = len(notes)
		}
		batch := notes[start:end]
		ids := make([]int64, len(batch))
		for i, n := range batch {
			ids[i] = n.ID
		}
		bodies, err := loadExportBodies(ctx, d, ids)
		if err != nil {
			return nil, err
		}
		for _, n := range batch {
			body := bodies[n.ID]
			if p.Mode == "portable" {
				body = rewriteAttachLinks(body, extOf)
			}
			if err := writeZipFile(zw, "notes/"+n.UID+".md", []byte(body)); err != nil {
				return nil, err
			}
		}
	}
	for _, a := range atts {
		if err := writeZipAttachment(zw, a, extOf[a.UID]); err != nil {
			return nil, err
		}
	}
	if err := writeZipFile(zw, "README.txt", []byte(exportReadme)); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return &ExportResult{NoteCount: len(notes), AttachmentCount: len(atts)}, nil
}

// ── 范围解析 ─────────────────────────────────────────────────────────

// resolveExportNotes 求出本次导出的笔记 id 集合。
//
// 三种 scope 共用两条硬语义（5.11.0）：
//   - **一律排除回收站**（deleted_at IS NULL）：回收站是独立视图，导出其中的笔记无意义；
//   - **默认包含归档**并在 metadata.json 里保留 isArchived 标记：归档仍是用户的笔记，
//     静默排除会丢数据。
func ResolveExportNotes(ctx context.Context, d *sql.DB, scope string, id int64) ([]int64, error) {
	switch scope {
	case "all":
		return queryIDs(ctx, d, `SELECT id FROM notes WHERE deleted_at IS NULL ORDER BY id`)
	case "folder":
		// 文件夹 / 标签不存在 → 404，而不是"导出一个空包"。
		// 空包与"选错了范围"在用户看来完全不同，前者会让人以为数据丢了。
		var n int
		if err := d.QueryRowContext(ctx,
			`SELECT count(*) FROM folders WHERE id = ?`, id).Scan(&n); err != nil {
			return nil, err
		}
		if n == 0 {
			return nil, apierr.New(apierr.NotFound, "文件夹不存在")
		}
		// **递归包含全部子孙文件夹**：不给"只导出当前层"的选项 ——
		// 多一个开关就多一处语义分歧，且"导出这个文件夹"的直觉就是连子文件夹一起。
		all, err := loadFolderChildren(ctx, d)
		if err != nil {
			return nil, err
		}
		set := map[int64]bool{}
		var walk func(int64)
		walk = func(fid int64) {
			if set[fid] {
				return
			}
			set[fid] = true
			for _, c := range all[fid] {
				walk(c)
			}
		}
		walk(id)
		if len(set) == 0 {
			return nil, nil
		}
		ph := make([]string, 0, len(set))
		args := make([]interface{}, 0, len(set))
		for fid := range set {
			ph = append(ph, "?")
			args = append(args, fid)
		}
		return queryIDs(ctx, d, `SELECT id FROM notes WHERE deleted_at IS NULL
			AND folder_id IN (`+strings.Join(ph, ",")+`) ORDER BY id`, args...)
	case "tag":
		var n int
		if err := d.QueryRowContext(ctx,
			`SELECT count(*) FROM tags WHERE id = ?`, id).Scan(&n); err != nil {
			return nil, err
		}
		if n == 0 {
			return nil, apierr.New(apierr.NotFound, "标签不存在")
		}
		return queryIDs(ctx, d, `SELECT n.id FROM notes n
			JOIN note_tags nt ON nt.note_id = n.id
			WHERE n.deleted_at IS NULL AND nt.tag_id = ? ORDER BY n.id`, id)
	case "inbox":
		// 口径必须与列表页**逐字一致**（ListParams.buildWhere 的系统文件夹分支）：
		// `is_system` 文件夹放宽为「等于它 或 未归入」，并排除每日笔记。
		// 只放宽一处（比如忘了 NOT EXISTS）就会导出用户明确不想导的日记。
		return queryIDs(ctx, d, `SELECT notes.id FROM notes
			WHERE notes.deleted_at IS NULL AND notes.is_archived = 0
			  AND (notes.folder_id IN (SELECT id FROM folders WHERE is_system = 1)
			       OR notes.folder_id IS NULL)
			  AND NOT EXISTS (SELECT 1 FROM daily_notes dn WHERE dn.note_id = notes.id)
			ORDER BY notes.id`)
	case "archived":
		return queryIDs(ctx, d, `SELECT id FROM notes
			WHERE deleted_at IS NULL AND is_archived = 1 ORDER BY id`)
	case "favorite":
		// 与 4.10 的收藏筛选一致：**不含已归档**（归档笔记不与筛选叠加出现）。
		return queryIDs(ctx, d, `SELECT id FROM notes
			WHERE deleted_at IS NULL AND is_archived = 0 AND is_favorite = 1 ORDER BY id`)
	case "daily":
		// 每日笔记整份导出（第四十三轮）：列表页的「每日笔记」视图能整份看到，
		// 导出就该能整份拿走。JOIN 而非子查询：一天一篇，行数等于日记篇数。
		return queryIDs(ctx, d, `SELECT n.id FROM notes n
			JOIN daily_notes dn ON dn.note_id = n.id
			WHERE n.deleted_at IS NULL ORDER BY dn.date DESC`)
	}
	return nil, apierr.New(apierr.InvalidArgument, "未知 scope: "+scope)
}

// ResolveExportNotesByIDs 校验并过滤用户显式选中的笔记（scope=ids）。
// **不存在的 id 直接丢掉而不是报错**：多选后另一台设备删了一篇是很常见的，
// 为此整批失败会让用户反复重试却永远成功不了。全都不存在时返回空切片，
// 由 handler 判空后返回 400（"选中的笔记都不在了"必须说出来，不能给空包）。
func ResolveExportNotesByIDs(ctx context.Context, d *sql.DB, ids []int64) ([]int64, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	ph := make([]string, 0, len(ids))
	args := make([]interface{}, 0, len(ids))
	for _, id := range ids {
		ph = append(ph, "?")
		args = append(args, id)
	}
	return queryIDs(ctx, d, `SELECT id FROM notes WHERE deleted_at IS NULL
		AND id IN (`+strings.Join(ph, ",")+`) ORDER BY id`, args...)
}

// ResolveExportFolders 求出多个文件夹（各自递归子文件夹）下的全部笔记。
//
// 与单文件夹口径完全一致，只多一步**合并去重**：同时勾了父文件夹和它的子
// 文件夹时，不能把子文件夹里的笔记导出两遍（ZIP 里会出现两条相同 uid 的
// notes/<uid>.md —— 后一条覆盖前一条，看起来"少了几篇"）。
func ResolveExportFolders(ctx context.Context, d *sql.DB, folderIDs []int64) ([]int64, error) {
	if len(folderIDs) == 0 {
		return nil, nil
	}
	ph := make([]string, 0, len(folderIDs))
	args := make([]interface{}, 0, len(folderIDs))
	for _, id := range folderIDs {
		ph = append(ph, "?")
		args = append(args, id)
	}
	var n int
	if err := d.QueryRowContext(ctx,
		`SELECT count(*) FROM folders WHERE id IN (`+strings.Join(ph, ",")+`)`, args...).
		Scan(&n); err != nil {
		return nil, err
	}
	if n != len(folderIDs) {
		return nil, apierr.New(apierr.NotFound, "有文件夹不存在（可能已被删除）")
	}
	all, err := loadFolderChildren(ctx, d)
	if err != nil {
		return nil, err
	}
	set := map[int64]bool{}
	var walk func(int64)
	walk = func(fid int64) {
		if set[fid] {
			return
		}
		set[fid] = true
		for _, c := range all[fid] {
			walk(c)
		}
	}
	for _, id := range folderIDs {
		walk(id)
	}
	phs := make([]string, 0, len(set))
	nargs := make([]interface{}, 0, len(set))
	for fid := range set {
		phs = append(phs, "?")
		nargs = append(nargs, fid)
	}
	return queryIDs(ctx, d, `SELECT id FROM notes WHERE deleted_at IS NULL
		AND folder_id IN (`+strings.Join(phs, ",")+`) ORDER BY id`, nargs...)
}

func queryIDs(ctx context.Context, d *sql.DB, q string, args ...interface{}) ([]int64, error) {
	rows, err := d.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// loadFolderChildren 返回 父id → 子id 列表。
func loadFolderChildren(ctx context.Context, d *sql.DB) (map[int64][]int64, error) {
	rows, err := d.QueryContext(ctx, `SELECT id, parent_id FROM folders`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[int64][]int64{}
	for rows.Next() {
		var id int64
		var parent sql.NullInt64
		if err := rows.Scan(&id, &parent); err != nil {
			return nil, err
		}
		if parent.Valid {
			out[parent.Int64] = append(out[parent.Int64], id)
		}
	}
	return out, rows.Err()
}

// ── 数据装载 ─────────────────────────────────────────────────────────

type exportNoteRow struct {
	ID         int64
	UID        string
	Title      string
	Metadata   string
	FolderID   sql.NullInt64
	IsPinned   bool
	IsFavorite bool
	IsArchived bool
	CreatedAt  string
	UpdatedAt  string
}

func loadExportNotes(ctx context.Context, d *sql.DB, ids []int64) ([]exportNoteRow, error) {
	out := []exportNoteRow{}
	if len(ids) == 0 {
		return out, nil
	}
	ph := make([]string, len(ids))
	args := make([]interface{}, len(ids))
	for i, id := range ids {
		ph[i] = "?"
		args[i] = id
	}
	rows, err := d.QueryContext(ctx, `SELECT id, uid, title,
			COALESCE(metadata,'{}'), folder_id, is_pinned, is_favorite, is_archived,
			created_at, updated_at
		  FROM notes WHERE id IN (`+strings.Join(ph, ",")+`) ORDER BY id`, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var r exportNoteRow
		if err := rows.Scan(&r.ID, &r.UID, &r.Title, &r.Metadata,
			&r.FolderID, &r.IsPinned, &r.IsFavorite, &r.IsArchived,
			&r.CreatedAt, &r.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// loadExportBodies 按 id 批读取正文（P11）。
//
// 只给 WriteExportIDs 的写 ZIP 阶段使用；`ExportResult.NoteCount` 仍用
// len(notes)（元数据行数），不用 len(ids)，避免"范围解析后被删的笔记"造成
// 与实际写出篇数不一致。
func loadExportBodies(ctx context.Context, d *sql.DB, ids []int64) (map[int64]string, error) {
	out := make(map[int64]string, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	ph := make([]string, len(ids))
	args := make([]interface{}, len(ids))
	for i, id := range ids {
		ph[i] = "?"
		args[i] = id
	}
	rows, err := d.QueryContext(ctx,
		`SELECT id, content FROM notes WHERE id IN (`+strings.Join(ph, ",")+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id int64
		var body string
		if err := rows.Scan(&id, &body); err != nil {
			return nil, err
		}
		out[id] = body
	}
	return out, rows.Err()
}

// loadNoteTags 返回 noteId → 标签（名 + 颜色）列表。
//
// 【第 29 轮】颜色必须一并取出：5.11.1 的 metadata.json schema 明确
// `tags: [{ name, color }]`，而旧实现只 SELECT t.name、buildExportMeta 里
// `ExportTagMeta{Name: name}` 把 color 永远留空 —— 导出的包回导后所有标签
// 颜色丢失，且报告里看不出丢过东西。一次 JOIN 取齐，不增加查询次数。
func loadNoteTags(ctx context.Context, d *sql.DB, ids []int64) (map[int64][]ExportTagMeta, error) {
	out := map[int64][]ExportTagMeta{}
	if len(ids) == 0 {
		return out, nil
	}
	ph := make([]string, len(ids))
	args := make([]interface{}, len(ids))
	for i, id := range ids {
		ph[i] = "?"
		args[i] = id
	}
	rows, err := d.QueryContext(ctx, `SELECT nt.note_id, t.name, COALESCE(t.color, '') FROM note_tags nt
		JOIN tags t ON t.id = nt.tag_id
		WHERE nt.note_id IN (`+strings.Join(ph, ",")+`) ORDER BY t.name`, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var nid int64
		var t ExportTagMeta
		if err := rows.Scan(&nid, &t.Name, &t.Color); err != nil {
			return nil, err
		}
		out[nid] = append(out[nid], t)
	}
	return out, rows.Err()
}

// loadFolderPaths 返回全部文件夹及其完整路径。
//
// 导出**全部**文件夹而不是"仅本次导出笔记用到的"：导入侧要靠它重建树，
// 缺一层就会把 "工作/项目A" 错建成顶层的 "项目A"。
func loadFolderPaths(ctx context.Context, d *sql.DB) ([]ExportFolderMeta, map[int64]string, error) {
	rows, err := d.QueryContext(ctx, `SELECT id, name, parent_id FROM folders ORDER BY id`)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = rows.Close() }()
	type row struct {
		id     int64
		name   string
		parent sql.NullInt64
	}
	var rs []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.name, &r.parent); err != nil {
			return nil, nil, err
		}
		rs = append(rs, r)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	pathOf := map[int64]string{}
	// 多趟解析：父可能排在子之后（按 id 排序不保证父在前）。
	for len(pathOf) < len(rs) {
		progressed := false
		for _, r := range rs {
			if _, ok := pathOf[r.id]; ok {
				continue
			}
			if !r.parent.Valid {
				pathOf[r.id] = r.name
				progressed = true
				continue
			}
			if pp, ok := pathOf[r.parent.Int64]; ok {
				pathOf[r.id] = pp + "/" + r.name
				progressed = true
			}
		}
		if !progressed {
			break // 环（理论上不可能，parent_id 自引用由 5.15.1 的移动校验阻止）
		}
	}
	metas := make([]ExportFolderMeta, 0, len(rs))
	for _, r := range rs {
		m := ExportFolderMeta{Name: r.name, Path: pathOf[r.id]}
		if r.parent.Valid {
			if pp, ok := pathOf[r.parent.Int64]; ok {
				m.Parent = &pp
			}
		}
		metas = append(metas, m)
	}
	return metas, pathOf, nil
}

// exportAttachRow 是一个待导出的附件。
type exportAttachRow struct {
	UID      string
	NoteID   int64
	NoteUID  string
	Filename string
	Filepath string
	Mime     string
	Size     int64
	Sha      string
}

func loadExportAttachments(ctx context.Context, d *sql.DB, ids []int64) ([]exportAttachRow, error) {
	out := []exportAttachRow{}
	if len(ids) == 0 {
		return out, nil
	}
	idSet := make(map[int64]bool, len(ids))
	for _, id := range ids {
		idSet[id] = true
	}
	// P10：不再用 `EXISTS (... instr ...)` 相关子查询让 SQLite 对每个附件行
	// 遍历导出范围内的全部正文（O(附件数 × 导出笔记数 × 平均正文长度)）。
	// 先取全部附件行，再用 P1 的批量映射（只扫导出范围内的笔记）判断引用，
	// 最后在内存里按「归属在范围内 或 被范围内笔记引用」过滤。口径与
	// noteRefsAttachmentExpr 的裸 instr 一致（见 collectAttachmentRefs）。
	rows, err := d.QueryContext(ctx,
		`SELECT a.uid, COALESCE(a.note_id, 0), COALESCE(n.uid,''),
		        a.filename, a.filepath, a.mime_type, a.size, a.sha256
		   FROM attachments a LEFT JOIN notes n ON n.id = a.note_id
		  ORDER BY a.id`)
	if err != nil {
		return nil, err
	}
	all := []exportAttachRow{}
	uidSet := make(map[string]struct{}, 16)
	for rows.Next() {
		var r exportAttachRow
		if err := rows.Scan(&r.UID, &r.NoteID, &r.NoteUID, &r.Filename,
			&r.Filepath, &r.Mime, &r.Size, &r.Sha); err != nil {
			_ = rows.Close()
			return nil, err
		}
		all = append(all, r)
		uidSet[r.UID] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	_ = rows.Close()

	refs, _, err := collectAttachmentRefs(ctx, d, uidSet, ids)
	if err != nil {
		return nil, err
	}
	for _, r := range all {
		referenced := false
		if len(refs[r.UID]) > 0 {
			// 必须判交集而不是只看首项：首个引用者可能在导出范围外，
			// 而范围内另有一篇引用了它（漏出包会导致 portable 包裂图）。
			for _, nid := range refs[r.UID] {
				if idSet[nid] {
					referenced = true
					break
				}
			}
		}
		if !idSet[r.NoteID] && !referenced {
			continue
		}
		// 归属笔记不在导出范围时不要写外部笔记的 uid：导入侧按 NoteUID 重建归属，
		// 指向包里不存在的笔记会失败。空值表示「仅被引用，归属在包外」。
		if !idSet[r.NoteID] {
			r.NoteUID = ""
		}
		out = append(out, r)
	}
	return out, nil
}

// ── metadata 组装 ────────────────────────────────────────────────────

func buildExportMeta(notes []exportNoteRow, tagsOf map[int64][]ExportTagMeta,
	folders []ExportFolderMeta, atts []exportAttachRow,
	folderPath map[int64]string) (*ExportMeta, error) {
	usedTags := map[string]string{}
	ns := make([]ExportNoteMeta, 0, len(notes))
	for _, n := range notes {
		rowTags := tagsOf[n.ID]
		tags := make([]string, 0, len(rowTags))
		for _, t := range rowTags {
			tags = append(tags, t.Name)
			usedTags[t.Name] = t.Color
		}
		folder := ""
		if n.FolderID.Valid {
			folder = folderPath[n.FolderID.Int64]
		}
		meta := json.RawMessage(n.Metadata)
		if len(meta) == 0 {
			meta = json.RawMessage(`{}`)
		}
		ns = append(ns, ExportNoteMeta{
			UID:        n.UID,
			File:       "notes/" + n.UID + ".md",
			Title:      n.Title,
			Folder:     folder,
			Tags:       tags,
			Metadata:   meta,
			IsPinned:   n.IsPinned,
			IsFavorite: n.IsFavorite,
			IsArchived: n.IsArchived,
			CreatedAt:  n.CreatedAt,
			UpdatedAt:  n.UpdatedAt,
		})
	}
	// 只导出被用到的标签：导入侧按名字复用/新建，多导出无害但会凭空造标签。
	tms := make([]ExportTagMeta, 0, len(usedTags))
	for name, color := range usedTags {
		tms = append(tms, ExportTagMeta{Name: name, Color: color})
	}
	sortTagMetas(tms)

	ams := make([]ExportAttachMeta, 0, len(atts))
	for _, a := range atts {
		ams = append(ams, ExportAttachMeta{
			UID:      a.UID,
			File:     "attachments/" + a.UID + "." + exportExtOf(a),
			Filename: a.Filename,
			MimeType: a.Mime,
			Size:     a.Size,
			Sha256:   a.Sha,
			NoteUID:  a.NoteUID,
		})
	}
	return &ExportMeta{
		Version:     1,
		ExportedAt:  NowISO(),
		App:         "notes",
		Notes:       ns,
		Folders:     folders,
		Tags:        tms,
		Attachments: ams,
	}, nil
}

func sortTagMetas(tms []ExportTagMeta) {
	for i := 1; i < len(tms); i++ {
		for j := i; j > 0 && tms[j].Name < tms[j-1].Name; j-- {
			tms[j], tms[j-1] = tms[j-1], tms[j]
		}
	}
}

// exportExtOf 决定附件在包内的扩展名。
//
// 优先取已有物理文件的扩展名（保留用户原始格式），缺失时按 MIME 反推，
// 再不行退回 bin —— 导入侧按魔数重判类型，这里只影响包内文件名的可读性。
func exportExtOf(a exportAttachRow) string {
	if ext := strings.TrimPrefix(filepath.Ext(a.Filepath), "."); ext != "" {
		return ext
	}
	if ext := util.ExtForMIME(a.Mime); ext != "" {
		return ext
	}
	return "bin"
}

// ── ZIP 写入 ─────────────────────────────────────────────────────────

func writeZipFile(zw *zip.Writer, name string, body []byte) error {
	w, err := zw.Create(name)
	if err != nil {
		return err
	}
	_, err = w.Write(body)
	return err
}

func writeZipAttachment(zw *zip.Writer, a exportAttachRow, ext string) error {
	f, err := os.Open(a.Filepath)
	if err != nil {
		// 物理文件缺失（库外状态不一致）不应让整次导出失败：
		// 跳过该文件并在 metadata.json 里保留记录，导入时表现为"缺失资源"。
		return nil
	}
	defer func() { _ = f.Close() }()
	w, err := zw.Create("attachments/" + a.UID + "." + ext)
	if err != nil {
		return err
	}
	_, err = io.Copy(w, f)
	return err
}

func mustJSON(v interface{}) []byte {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return []byte(`{"version":1}`)
	}
	return b
}

// ── 单篇导出（PDF / Word）用的小工具 ────────────────────────────────

// FolderPathOf 返回某文件夹的完整路径（"工作/项目A"）。folderID 为 nil 或
// 找不到时返回空串 —— 导出文档的元信息里少一行路径不是错误。
func FolderPathOf(ctx context.Context, d *sql.DB, folderID *int64) string {
	if folderID == nil {
		return ""
	}
	_, pathOf, err := loadFolderPaths(ctx, d)
	if err != nil {
		return ""
	}
	return pathOf[*folderID]
}

// AttachmentUIDFromURL 从附件链接里取出 uid。
//
// 支持正文里实际会出现的两种形态：
//   - `/api/attachments/<uid>/content`（markdown-it 渲染后的图片地址）
//   - `attachment://<uid>`（导入时归一化出的内部形态）
//
// 取不到时返回空串，调用方降级成普通链接 —— **不猜**。
func AttachmentUIDFromURL(url string) string {
	const prefix = "/api/attachments/"
	if i := strings.Index(url, prefix); i >= 0 {
		tail := url[i+len(prefix):]
		end := strings.IndexAny(tail, "/?#\"' )>")
		if end < 0 {
			end = len(tail)
		}
		if uid := tail[:end]; isUIDLike(uid) {
			return uid
		}
		return ""
	}
	if strings.HasPrefix(url, "attachment://") {
		uid := strings.TrimPrefix(url, "attachment://")
		if isUIDLike(uid) {
			return uid
		}
	}
	return ""
}

// SafeExportFileName 把笔记标题转成跨平台安全的文件名（不含扩展名）。
//
// Windows 的非法字符集是 `\ / : * ? " < > |`，外加结尾的空格与点；标题里出现
// "#1 计划"、"a/b 对比" 这类内容非常常见，不清理会让浏览器把文件存成 `_`。
func SafeExportFileName(title string) string {
	t := strings.TrimSpace(title)
	if t == "" {
		return "note"
	}
	repl := func(r rune) rune {
		switch r {
		case '\\', '/', ':', '*', '?', '"', '<', '>', '|':
			return '_'
		}
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}
	t = strings.Map(repl, t)
	t = strings.TrimRight(t, " .")
	// 文件名过长会让某些文件系统直接失败（Windows 单段 255 上限，中文按 3 字节）。
	if len([]rune(t)) > 80 {
		t = string([]rune(t)[:80])
	}
	if t == "" {
		return "note"
	}
	return t
}

// ── portable 模式的链接重写（5.11.1）────────────────────────────────

// rewriteAttachLinks 把**两种**附件链接形态统一重写为 `../attachments/<uid>.<ext>`：
//
//   - `/api/attachments/<uid>/content`（编辑器插入的标准形态）
//   - `attachment://<uid>`（方案书 portable 之外的内部形态，复制/导入会产生）
//
// **相对基准必须上跳一级**：md 在包内的 notes/ 子目录，附件在包根的 attachments/。
// 写成 `attachments/...`（不上跳）的话，Typora / Obsidian 会到 `notes/attachments/`
// 去找，图片**必然全部失效** —— portable 模式的核心卖点直接落空。
//
// 【第 28 轮修复】两个实测缺陷：
//  1. 原来只截到 uid 就把 `rest` 从分隔符继续，`/content` 后缀被原样留在输出里，
//     产出 `../attachments/<uid>.png/content` —— 包内根本没有这个路径，
//     回导报告「未找到该资源」，离线打开也裂图。必须把 `/content` 一并消费。
//  2. 原来只认 `/api/attachments/`，`attachment://` 形态原样带进包里，
//     离线/回导同样失效。两种形态共用本函数，与 noteAdvanced.rewriteAttachmentLinks
//     的口径保持一致。
func rewriteAttachLinks(content string, extOf map[string]string) string {
	scan := stripCode(content)
	hasAPI := strings.Contains(scan, "/api/attachments/")
	hasScheme := strings.Contains(scan, attachScheme)
	if !hasAPI && !hasScheme {
		return content
	}
	var b strings.Builder
	rest := content
	// pos 是 rest[0] 在**原正文**中的绝对字节偏移。stripCode 是等长空白替换，
	// 因此 scan 与 content 同下标可比：命中位置在 scan 里已被抹成空格 ⇒ 它位于
	// 围栏代码块 / 行内代码内，只是一段示例文本，不是真正的附件链接。
	//
	// 【第 29 轮】旧实现只拿 stripCode 判断"整篇有没有链接"，循环却扫**原正文**，
	// 于是 ```` ```txt 里写 /api/attachments/<uid>/content ```` 这种代码示例也
	// 被改写成 ../attachments/<uid>.png。导出包的正文因此与 content 不再等价
	// （示例文本被改），回导时它既不会被资源管线识别、又指向一个已不存在的包内
	// 相对路径，用户看到的是一行坏掉的示例。导入侧 5.11.3 明确"先剔除代码块与
	// 行内代码再匹配"，导出侧必须同口径。
	// 只允许改写**链接语法里的 URL 段**，不碰正文里的裸文本。
	//
	// 复用导入侧的 scanMarkdownURLs / scanHTMLURLs（同源口径：先剔代码、只取
	// URL 段）。旧实现把正文里任何长得像附件链接的字符串都换掉，例如一句
	// "示例见 attachment://<uid>" 会被改成 "../attachments/<uid>.png" —— 它
	// 不是链接，回导时也没有任何语法能识别并还原，最终留下一行坏掉的文本。
	// 位图换 O(1) 查询，避免长文里"链接数 × 命中数"的二次扫描。
	allow := make([]bool, len(content))
	markSpan := func(s, e int) {
		if s < 0 {
			s = 0
		}
		if e > len(content) {
			e = len(content)
		}
		for i := s; i < e; i++ {
			allow[i] = true
		}
	}
	for _, u := range scanMarkdownURLs(content) {
		markSpan(u.start, u.end)
	}
	for _, u := range scanHTMLURLs(content) {
		markSpan(u.start, u.end)
	}
	// GFM 参考式定义 `[pic]: /api/attachments/<uid>/content` 同样是链接 URL 段，
	// portable 包里必须改写成 ../attachments/<uid>.<ext>，否则离线打开就裂图。
	for _, u := range scanRefDefURLs(content) {
		markSpan(u.start, u.end)
	}
	inLink := func(abs, n int) bool {
		return abs >= 0 && abs+n <= len(allow) && allow[abs] && allow[abs+n-1]
	}
	pos := 0
	for {
		iAPI, iScheme := -1, -1
		if hasAPI {
			iAPI = strings.Index(rest, "/api/attachments/")
		}
		if hasScheme {
			iScheme = strings.Index(rest, attachScheme)
		}
		i, prefix := -1, ""
		switch {
		case iAPI >= 0 && (iScheme < 0 || iAPI <= iScheme):
			i, prefix = iAPI, "/api/attachments/"
		case iScheme >= 0:
			i, prefix = iScheme, attachScheme
		default:
			b.WriteString(rest)
			return b.String()
		}
		b.WriteString(rest[:i])
		abs := pos + i
		tail := rest[i+len(prefix):]
		end := strings.IndexAny(tail, "/\"')> \t\r\n")
		uid, remain := tail, ""
		if end >= 0 {
			uid, remain = tail[:end], tail[end:]
		}
		inCode := abs+len(prefix) > len(scan) ||
			scan[abs:abs+len(prefix)] != rest[i:i+len(prefix)]
		if inCode || !inLink(abs, len(prefix)) || !isUIDLike(uid) {
			// 代码区示例 / 裸文本 / 不是标准 uid：原样保留前缀，从后面继续找，避免死循环。
			b.WriteString(rest[i : i+len(prefix)])
			rest = tail
			pos = abs + len(prefix)
			continue
		}
		ext := extOf[uid]
		if ext == "" {
			ext = "bin"
		}
		b.WriteString("../attachments/" + uid + "." + ext)
		// `/content` 是服务端内容端点的路径后缀，包内文件没有这一层。
		if prefix == "/api/attachments/" && strings.HasPrefix(remain, "/content") {
			remain = remain[len("/content"):]
		}
		rest = remain
		pos = abs + len(prefix) + (len(tail) - len(remain))
	}
}

// isUIDLike 粗筛 uid 形态（base64url），避免把路径里的其它内容当 uid。
func isUIDLike(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for _, c := range s {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' ||
			c == '-' || c == '_' {
			continue
		}
		return false
	}
	return true
}

// exportReadme 是包内的导入说明（5.11.1 目录树最后一项）。
const exportReadme = `本压缩包由 notes 导出，可直接回导本系统。

目录结构：
  metadata.json       笔记 / 文件夹 / 标签 / 附件的元数据
  notes/<uid>.md      笔记正文，内容严格等于库内的 content
  attachments/        附件文件

导入方法：
  在「导入导出」页上传本压缩包即可。系统会沿用包内记录的 uid，
  因此笔记之间的 /note/<uid> 链接在导入后依然有效。

说明：
  1. notes/<uid>.md 的内容即 notes.content，不含标题行 —— 标题是独立字段，
     记录在 metadata.json 的 title 中。
  2. 归档笔记会被一并导出，其 isArchived 标记保存在 metadata.json 中。
  3. 回收站中的笔记不包含在导出包内。
  4. 代码块示例与裸文本里的 /api/attachments/... 是示例文本，不是链接，
     包内没有对应文件，可原样保留。
`
