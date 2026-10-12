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
func ParseExportScope(raw string) (string, *apierr.Error) {
	switch strings.TrimSpace(raw) {
	case "", "all":
		return "all", nil
	case "folder":
		return "folder", nil
	case "tag":
		return "tag", nil
	}
	return "", apierr.New(apierr.InvalidArgument, "scope 只能是 all / folder / tag")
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
	Scope   string // all / folder / tag
	ID      int64  // scope=folder 时为 folderId，scope=tag 时为 tagId
	Mode    string // archive / portable
	DataDir string // {DATA_DIR}，用于定位附件物理文件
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
	ids, err := ResolveExportNotes(ctx, d, p.Scope, p.ID)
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
	for _, n := range notes {
		body := n.Content
		if p.Mode == "portable" {
			body = rewriteAttachLinks(body, extOf)
		}
		if err := writeZipFile(zw, "notes/"+n.UID+".md", []byte(body)); err != nil {
			return nil, err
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
	}
	return nil, apierr.New(apierr.InvalidArgument, "未知 scope: "+scope)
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
	Content    string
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
	rows, err := d.QueryContext(ctx, `SELECT id, uid, title, content,
			COALESCE(metadata,'{}'), folder_id, is_pinned, is_favorite, is_archived,
			created_at, updated_at
		  FROM notes WHERE id IN (`+strings.Join(ph, ",")+`) ORDER BY id`, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var r exportNoteRow
		if err := rows.Scan(&r.ID, &r.UID, &r.Title, &r.Content, &r.Metadata,
			&r.FolderID, &r.IsPinned, &r.IsFavorite, &r.IsArchived,
			&r.CreatedAt, &r.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// loadNoteTags 返回 noteId → 标签名列表。
func loadNoteTags(ctx context.Context, d *sql.DB, ids []int64) (map[int64][]string, error) {
	out := map[int64][]string{}
	if len(ids) == 0 {
		return out, nil
	}
	ph := make([]string, len(ids))
	args := make([]interface{}, len(ids))
	for i, id := range ids {
		ph[i] = "?"
		args[i] = id
	}
	rows, err := d.QueryContext(ctx, `SELECT nt.note_id, t.name FROM note_tags nt
		JOIN tags t ON t.id = nt.tag_id
		WHERE nt.note_id IN (`+strings.Join(ph, ",")+`) ORDER BY t.name`, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var nid int64
		var name string
		if err := rows.Scan(&nid, &name); err != nil {
			return nil, err
		}
		out[nid] = append(out[nid], name)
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
	ph := make([]string, len(ids))
	args := make([]interface{}, len(ids))
	for i, id := range ids {
		ph[i] = "?"
		args[i] = id
	}
	rows, err := d.QueryContext(ctx, `SELECT a.uid, a.note_id, COALESCE(n.uid,''),
			a.filename, a.filepath, a.mime_type, a.size, a.sha256
		  FROM attachments a LEFT JOIN notes n ON n.id = a.note_id
		  WHERE a.note_id IN (`+strings.Join(ph, ",")+`)
		  ORDER BY a.id`, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var r exportAttachRow
		if err := rows.Scan(&r.UID, &r.NoteID, &r.NoteUID, &r.Filename,
			&r.Filepath, &r.Mime, &r.Size, &r.Sha); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ── metadata 组装 ────────────────────────────────────────────────────

func buildExportMeta(notes []exportNoteRow, tagsOf map[int64][]string,
	folders []ExportFolderMeta, atts []exportAttachRow,
	folderPath map[int64]string) (*ExportMeta, error) {
	usedTags := map[string]bool{}
	ns := make([]ExportNoteMeta, 0, len(notes))
	for _, n := range notes {
		tags := tagsOf[n.ID]
		if tags == nil {
			tags = []string{}
		}
		for _, t := range tags {
			usedTags[t] = true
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
	for name := range usedTags {
		tms = append(tms, ExportTagMeta{Name: name})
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

// ── portable 模式的链接重写（5.11.1）────────────────────────────────

// rewriteAttachLinks 把 `/api/attachments/<uid>/content` 重写为 `../attachments/<uid>.<ext>`。
//
// **相对基准必须上跳一级**：md 在包内的 notes/ 子目录，附件在包根的 attachments/。
// 写成 `attachments/...`（不上跳）的话，Typora / Obsidian 会到 `notes/attachments/`
// 去找，图片**必然全部失效** —— portable 模式的核心卖点直接落空。
func rewriteAttachLinks(content string, extOf map[string]string) string {
	scan := stripCode(content)
	if !strings.Contains(scan, "/api/attachments/") {
		return content
	}
	var b strings.Builder
	rest := content
	for {
		i := strings.Index(rest, "/api/attachments/")
		if i < 0 {
			b.WriteString(rest)
			break
		}
		b.WriteString(rest[:i])
		tail := rest[i+len("/api/attachments/"):]
		end := strings.IndexAny(tail, "/\"')> \t\r\n")
		if end < 0 {
			// 结尾没有分隔符：原样保留（不是标准的附件链接形态，宁可不改）
			b.WriteString(rest[i:])
			break
		}
		uid := tail[:end]
		if isUIDLike(uid) {
			ext := extOf[uid]
			if ext == "" {
				ext = "bin"
			}
			b.WriteString("../attachments/" + uid + "." + ext)
			rest = tail[end:]
			continue
		}
		b.WriteString(rest[i : i+len("/api/attachments/")])
		rest = tail
	}
	return b.String()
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
`
