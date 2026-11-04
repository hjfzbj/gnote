package services

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"image"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	// 只为注册解码器：`image.DecodeConfig` 依赖 init 里注册的格式。
	// 不引入第三方库 —— 这三种覆盖了本站 MIME 白名单里**全部**可解码的位图
	// （WebP / AVIF 标准库没有解码器，那两个格式跳过尺寸校验，靠字节上限兜底）。
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"

	"notes/internal/apierr"
	"notes/internal/db"
	"notes/internal/util"
)

// 附件与图床（5.10）+ 孤儿清理（5.10 / 5.2.2）。
//
// 磁盘文件是**库外状态**：本包负责让两者一致 —— 库里有行则文件在，
// 最后一行删除则文件删除（按 sha256 去重，故"最后一行"= 无其他行引用同一
// sha256）。任何一处只删一半都会留下磁盘垃圾或 404 链接。

// MaxUploadBytes 是单文件上限（5.10：50 MB）。
const MaxUploadBytes = 50 << 20

// MaxImageSide 是单边像素上限（第六十八轮）。
//
// 为什么字节上限不够：一张 50 MB 以内的 PNG 可以声明 30000×30000，解码后
// 需要 3.6 GB 内存 —— 浏览器的 <img> 会静默显示不出来，服务端一旦解码就是
// OOM（这就是 "decompression bomb"）。12000 远超任何真实用途（4K 截图
// 3840×2160、A3 扫描 3508×4961），拦的是畸形输入，不是正常照片。
const MaxImageSide = 12000

// imageBounds 从文件头读出宽高。
//
// 只喂前 512 字节：PNG / JPEG / GIF 的尺寸都在头部，`DecodeConfig` 只解析头，
// 不解码像素，因此这一步的内存与 CPU 都可忽略。
// 返回 ok=false 表示"格式不认识 / 头部不完整"——此时放行，交给流式写入与
// 字节上限兜底，不能因为读不出尺寸就拒绝上传。
func imageBounds(head []byte) (w, h int, ok bool) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(head))
	if err != nil {
		return 0, 0, false
	}
	return cfg.Width, cfg.Height, true
}

// diskReserveBytes 是磁盘预检给 SQLite 与 WAL 留的余量（5.10.3：256 MB）。
//
// SQLite 在磁盘写满时会**损坏数据库**，而个人部署往往不会监控磁盘，
// 故宁可提前拒绝一次上传，也不能让库写坏。
const diskReserveBytes = 256 << 20

// DiskFreeBytes 是磁盘余量查询的实现，**默认指向 util.FreeBytes**。
//
// 它不是"测试后门"而是依赖注入缝：真实的磁盘余量无法在黑盒验证里被操纵
// （不可能为了跑一条断言去填满一个分区），而 507 DISK_FULL 又必须有一条
// 黑盒用例覆盖（3.2 的验收要求每个错误码至少被触发一次）。验证程序把它替换成
// 返回固定值的函数，HTTP 路径、预检逻辑与错误码映射仍是**真实**的。
var DiskFreeBytes = util.FreeBytes

// Attachment 是 6.5 的附件响应体。
//
// **必须含 noteUid**（所属笔记 uid；未绑定时为 null）：属性面板的"本篇附件列表"
// 依赖它做本地过滤（4.4.2.5 / 5.10）。这是响应字段契约，不是可选装饰。
type Attachment struct {
	UID        string  `json:"uid"`
	NoteUID    *string `json:"noteUid"`
	Filename   string  `json:"filename"`
	MimeType   string  `json:"mimeType"`
	Size       int64   `json:"size"`
	Sha256     string  `json:"sha256"`
	CreatedAt  string  `json:"createdAt"`
	OrphanedAt *string `json:"orphanedAt"`
}

// attachRow 是库内一行（含不对外暴露的 id 与 filepath）。
type attachRow struct {
	ID         int64
	UID        string
	NoteID     sql.NullInt64
	Filename   string
	Filepath   string
	Mime       string
	Size       int64
	Sha        string
	CreatedAt  string
	OrphanedAt sql.NullString
}

func (r attachRow) toDTO(noteUID *string) *Attachment {
	var o *string
	if r.OrphanedAt.Valid {
		v := r.OrphanedAt.String
		o = &v
	}
	return &Attachment{
		UID:        r.UID,
		NoteUID:    noteUID,
		Filename:   r.Filename,
		MimeType:   r.Mime,
		Size:       r.Size,
		Sha256:     r.Sha,
		CreatedAt:  r.CreatedAt,
		OrphanedAt: o,
	}
}

const attachmentCols = `a.id, a.uid, a.note_id, a.filename, a.filepath, a.mime_type,
	a.size, a.sha256, a.created_at, a.orphaned_at`

// ── 上传 ─────────────────────────────────────────────────────────────

// UploadParams 是一次上传的全部输入。
type UploadParams struct {
	DataDir  string    // {DATA_DIR}， uploads 的上级
	NoteUID  string    // 绑定的笔记 uid（**必填**，见 Upload 注释）
	Filename string    // 用户原始文件名，仅展示
	Src      io.Reader // multipart part，流式读取
	SizeHint int64     // 请求体大小上界，用于磁盘预检；<= 0 时按 50 MB 计
	Now      string
	// WantedUID 期望沿用的 uid（导出包回导时用）。
	//
	// **仅当该 uid 未被占用时**才采用，占用了就退回自动生成 ——
	// 5.11.2 的附件 uid 冲突规则正是"已被本地占用时一律新建行（新 uid）"。
	// 这样"导出 → 导入"在干净库上能做到正文**逐字节一致**（验收 B②），
	// 而在重复导入的场景下又能避开 note_id 二义与误删。
	WantedUID string
}

// Upload 流式落盘并建行（5.10.3）。
//
// **不用 c.FormFile()**：它把整文件读进内存（或先落临时文件再交出句柄），
// 多文件并发时造成内存尖峰。这里单次读取、一次落盘，sha256 与写盘用
// io.MultiWriter 合并，避免二次读盘。
//
// `NoteUID` **必填**：5.10.2 最后一条要求"上传成功后 note_id 立即绑定当前笔记，
// 避免成为孤儿"。把它设为必填是唯一能保证这一点的做法 —— 允许空值的话，
// 一次漏传就会产出一个"一出生就是孤儿"的行，等 30 天后被清理任务删掉文件，
// 而用户此时才在正文里发现图片 404。
func Upload(ctx context.Context, d *sql.DB, p UploadParams) (*Attachment, error) {
	if p.NoteUID == "" {
		return nil, apierr.New(apierr.InvalidArgument, "缺少 noteUid")
	}
	uid := p.WantedUID
	if uid != "" {
		var taken int
		if err := d.QueryRowContext(ctx,
			`SELECT count(*) FROM attachments WHERE uid = ?`, uid).Scan(&taken); err != nil || taken > 0 {
			uid = "" // 已被占用（或查询失败）→ 退回自动生成，不复用已有行
		}
	}
	if uid == "" {
		var err error
		uid, err = NewUID()
		if err != nil {
			return nil, err
		}
	}

	// ── 1) 读前 512 字节：嗅探魔数（**落盘前**完成，脏数据不落盘）────
	head := make([]byte, 512)
	n, err := io.ReadFull(p.Src, head)
	// 文件小于 512 字节时 io.ReadFull 返回 ErrUnexpectedEOF，head[:n] 仍有效，属正常；
	// 空文件返回 EOF，n==0，按未知类型处理。其它错误才是真失败。
	if err != nil && err != io.ErrUnexpectedEOF && err != io.EOF {
		return nil, apierr.New(apierr.InvalidArgument, "读取文件头失败")
	}
	if n == 0 {
		// 空文件：5.10.3 明确"空文件返回 EOF，n==0，按未知类型处理"。
		// 必须显式拦 —— net/http.DetectContentType 对空输入返回 text/plain
		// （空串是合法 UTF-8 且不匹配任何签名），不拦的话空文件会被当成
		// 白名单内的纯文本接受，产出一个 size=0 的附件行。
		return nil, apierr.New(apierr.MimeNotAllowed, "空文件不允许上传")
	}
	mimeType := util.SniffMIME(head[:n])
	if !util.AllowedMIME(mimeType) {
		// 排空剩余字节：不排空会让同一 multipart 连接的后续读取错位。
		_, _ = io.Copy(io.Discard, p.Src)
		return nil, apierr.New(apierr.MimeNotAllowed,
			"不支持的文件类型 "+mimeType+"：本站只接受图片（PNG/JPEG/GIF/WebP/AVIF）、PDF 与纯文本")
	}

	// ── 1b) 位图尺寸校验（第六十八轮）───────────────────────────────
	// 只对能解码的位图生效；读不出尺寸（WebP / AVIF / 头部异常）时放行。
	if strings.HasPrefix(mimeType, "image/") {
		if w, h, ok := imageBounds(head[:n]); ok && (w > MaxImageSide || h > MaxImageSide) {
			_, _ = io.Copy(io.Discard, p.Src)
			return nil, apierr.New(apierr.InvalidArgument,
				fmt.Sprintf("图片尺寸过大（%d×%d 像素），单边不得超过 %d 像素", w, h, MaxImageSide))
		}
	}

	// ── 2) 磁盘预检（5.10.3）─────────────────────────────────────────
	// 流式读取拿不到精确文件大小，用请求体大小上界（Content-Length）代替；
	// 拿不到上界就按 50 MB 硬上限算，两者都是**保守**方向。
	hint := p.SizeHint
	if hint <= 0 {
		hint = MaxUploadBytes
	}
	if err := checkFreeSpace(p.DataDir, hint); err != nil {
		_, _ = io.Copy(io.Discard, p.Src)
		return nil, err
	}

	uploads := filepath.Join(p.DataDir, "uploads")
	dir := filepath.Join(uploads, dateDirOf(p.Now))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	finalPath := filepath.Join(dir, uid+"."+util.ExtForMIME(mimeType))
	tmpPath := finalPath + ".part"

	// ── 3) 边读边算 sha256 边落盘，超过 50 MB 立即中止 ─────────────────
	dst, err := os.Create(tmpPath)
	if err != nil {
		return nil, err
	}
	h := sha256.New()
	w := io.MultiWriter(dst, h)

	// **头部必须先补写进文件**：head 是已经从 part 里读走的前 512 字节，
	// 只喂给 h（算 sha256）而不写进 dst 的话，每个文件都会**被截断 512 字节**
	// —— 图片打不开、PDF 校验失败，而响应里的 size 却是对的，极难排查。
	if n > 0 {
		if _, err := w.Write(head[:n]); err != nil {
			_ = dst.Close()
			_ = os.Remove(tmpPath)
			return nil, err
		}
	}

	// 再读 max+1 字节：读满说明"至少还有第 max+1 个字节"，即超限。
	// io.CopyN 在**读满 n 字节**时返回 err == nil，在数据提前读完时返回 io.EOF
	// —— 两者都是正常结束，只有其它错误才是真失败。
	written, cerr := io.CopyN(w, p.Src, MaxUploadBytes+1)
	if cerr != nil && cerr != io.EOF {
		_ = dst.Close()
		_ = os.Remove(tmpPath)
		return nil, cerr
	}
	// 超限判定必须按**总字节数**（头部 + 后续），只比 written 会让
	// "总长恰好 50 MB + 1"这类边界文件漏过 —— CopyN 在这种情况下返回 EOF 而非 nil。
	total := int64(n) + written
	if total > MaxUploadBytes {
		// 关闭、删除半成品，并**排空 part 的剩余字节** —— 不排空会让
		// 这个 multipart 连接的后续读取错位（同一请求里的下一个文件读到脏数据）。
		_ = dst.Close()
		_ = os.Remove(tmpPath)
		_, _ = io.Copy(io.Discard, p.Src)
		return nil, apierr.New(apierr.FileTooLarge, "单个文件不得超过 50 MB")
	}
	// 先 Sync 再 Close：断电时避免产生"大小对但内容空"的半截文件。
	if err := dst.Sync(); err != nil {
		_ = dst.Close()
		_ = os.Remove(tmpPath)
		return nil, err
	}
	if err := dst.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return nil, err
	}
	sum := hex.EncodeToString(h.Sum(nil))

	// ── 4) 去重 + 建行（事务内只做数据库操作，文件 IO 已在事务外完成）──
	var out *Attachment
	err = db.WithWriteTx(ctx, d, func(conn *sql.Conn) error {
		var noteID int64
		if err := conn.QueryRowContext(ctx,
			`SELECT id FROM notes WHERE uid = ?`, p.NoteUID).Scan(&noteID); err != nil {
			if err == sql.ErrNoRows {
				return apierr.New(apierr.NotFound, "笔记不存在")
			}
			return err
		}
		// 命中去重：**只新建行并指向已有物理文件**，新写的临时文件直接删除。
		var existing string
		err := conn.QueryRowContext(ctx,
			`SELECT filepath FROM attachments WHERE sha256 = ? LIMIT 1`, sum).Scan(&existing)
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		path := finalPath
		if existing != "" {
			path = existing
			_ = os.Remove(tmpPath)
		} else if err := os.Rename(tmpPath, finalPath); err != nil {
			return err
		}
		/*
		 * 第六十八轮：**同一篇笔记 + 同一份内容 = 同一行**。
		 *
		 * 用户实测："移除封面后重新上传同一张图，附件里会存两次。"旧的 sha256
		 * 去重只去掉了**磁盘文件**（filepath 复用），数据库仍每次 INSERT 一行，
		 * 于是附件列表里出现两条一模一样的记录，占用统计也算两遍。
		 *
		 * 去重范围限定在**同一篇笔记**内，不是全库：
		 *   · 全库复用在"删除某篇笔记的附件"时会牵动别人的行（note_id 只有一个）；
		 *   · 同一篇内复用则与"引用计数"天然一致 —— 这行的生命周期就绑在这篇上。
		 * 导入路径（WantedUID 非空）跳过：导出包回导要求 uid 逐字节保持，
		 * 合并到已有行会让正文里的 `attachments/<uid>` 指向另一条记录。
		 */
		if p.WantedUID == "" {
			var exUID, exName, exMime, exPath, exCreated string
			var exSize int64
			err := conn.QueryRowContext(ctx,
				`SELECT uid, filename, mime_type, filepath, size, created_at
				   FROM attachments WHERE note_id = ? AND sha256 = ? ORDER BY id LIMIT 1`,
				noteID, sum).Scan(&exUID, &exName, &exMime, &exPath, &exSize, &exCreated)
			if err == nil {
				// 临时文件已在上面按 sha256 命中删掉；这里只回已有行。
				noteUID := p.NoteUID
				out = (&attachRow{
					UID: exUID, Filename: exName, Filepath: exPath,
					Mime: exMime, Size: exSize, Sha: sum, CreatedAt: exCreated,
				}).toDTO(&noteUID)
				return nil
			}
			if err != sql.ErrNoRows {
				return err
			}
		}
		res, err := conn.ExecContext(ctx,
			`INSERT INTO attachments(uid, note_id, filename, filepath, mime_type,
			                         size, sha256, created_at)
			 VALUES(?, ?, ?, ?, ?, ?, ?, ?)`,
			uid, noteID, cleanFilename(p.Filename), path, mimeType, total, sum, p.Now)
		if err != nil {
			return err
		}
		id, err := res.LastInsertId()
		if err != nil {
			return err
		}
		noteUID := p.NoteUID
		out = (&attachRow{
			ID: id, UID: uid, Filename: cleanFilename(p.Filename), Filepath: path,
			Mime: mimeType, Size: total, Sha: sum, CreatedAt: p.Now,
		}).toDTO(&noteUID)
		return nil
	})
	if err != nil {
		// 事务失败时临时文件可能还在（去重/改名都没走到），清掉避免留垃圾。
		_ = os.Remove(tmpPath)
		return nil, err
	}
	return out, nil
}

// checkFreeSpace 5.10.3 的磁盘预检：可用空间 > 文件大小 + 256 MB。
func checkFreeSpace(dataDir string, size int64) error {
	// DATA_DIR 可能尚不存在（首次上传），取最近的已存在上级目录查询所在分区。
	dir := dataDir
	for {
		if _, err := os.Stat(dir); err == nil {
			break
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	free, err := DiskFreeBytes(dir)
	if err != nil {
		// 查不到余量时**放行**而不是拒绝：这是可用性取舍 —— 预检是"尽力而为"的
		// 保护，不能因为一个平台 API 不支持就让上传功能整体不可用。
		return nil
	}
	if int64(free) <= size+diskReserveBytes {
		return apierr.New(apierr.DiskFull, "磁盘空间不足，请清理附件或备份后再上传")
	}
	return nil
}

// dateDirOf 取 <yyyy>/<mm>（5.10 的存储路径规则）。
func dateDirOf(now string) string {
	if len(now) >= 7 {
		return filepath.Join(now[:4], now[5:7])
	}
	return filepath.Join("0000", "00")
}

// cleanFilename 把用户文件名收敛成**仅用于展示**的安全串。
//
// filename 列只作展示，但会被写进 Content-Disposition 响应头 —— 未清洗的
// 路径分隔符与换行会让它变成响应头注入。保留扩展名等可读信息，只去掉危险字符。
func cleanFilename(name string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	if i := strings.LastIndexByte(name, '/'); i >= 0 {
		name = name[i+1:]
	}
	var b strings.Builder
	for _, r := range name {
		switch {
		case r < 0x20, r == 0x7f, r == '"', r == '\'':
			b.WriteRune('_')
		default:
			b.WriteRune(r)
		}
	}
	out := strings.TrimSpace(b.String())
	if out == "" {
		return "attachment"
	}
	// 长度上限：文件名只是展示用，超长既无意义也会撑大响应头。
	if len([]rune(out)) > 200 {
		out = string([]rune(out)[:200])
	}
	return out
}

// ── 读取 ─────────────────────────────────────────────────────────────

// GetAttachmentFile 按 uid 取附件行与**磁盘绝对路径**。
//
// 分开返回是因为 filepath 属服务端内部信息，**不得进响应体**（第 10 章：
// 不暴露服务器目录结构）。
func GetAttachmentFile(ctx context.Context, d *sql.DB, uid string) (*Attachment, string, error) {
	var r attachRow
	var noteUID sql.NullString
	err := d.QueryRowContext(ctx,
		`SELECT `+attachmentCols+`, n.uid
		   FROM attachments a LEFT JOIN notes n ON n.id = a.note_id
		  WHERE a.uid = ?`, uid).
		Scan(&r.ID, &r.UID, &r.NoteID, &r.Filename, &r.Filepath, &r.Mime, &r.Size,
			&r.Sha, &r.CreatedAt, &r.OrphanedAt, &noteUID)
	if err == sql.ErrNoRows {
		return nil, "", apierr.New(apierr.NotFound, "附件不存在")
	}
	if err != nil {
		return nil, "", err
	}
	var nu *string
	if noteUID.Valid {
		v := noteUID.String
		nu = &v
	}
	return r.toDTO(nu), r.Filepath, nil
}

// ── 列表（游标分页，3.3）──────────────────────────────────────────────

// ListAttachmentsParams 是 GET /api/attachments 的查询条件。
type ListAttachmentsParams struct {
	Cursor string
	Limit  int
	// Orphaned: nil = 全部；true = 只列待清理；false = 只列未脱离的。
	Orphaned *bool
	NoteUID  string
}

// ListAttachments 游标分页列出附件（6.5）。
func ListAttachments(ctx context.Context, d *sql.DB, p ListAttachmentsParams) ([]*Attachment, *string, error) {
	spec := SortSpec{Keys: []SortKey{SortKeyTime, SortKeyInt}, Desc: true}
	vals, ae := DecodeCursor(p.Cursor, spec)
	if ae != nil {
		return nil, nil, ae
	}
	var where []string
	var args []interface{}
	if vals != nil {
		where = append(where, `(a.created_at < ? OR (a.created_at = ? AND a.id < ?))`)
		args = append(args, vals[0], vals[0], vals[1])
	}
	if p.Orphaned != nil {
		if *p.Orphaned {
			where = append(where, `a.orphaned_at IS NOT NULL`)
		} else {
			where = append(where, `a.orphaned_at IS NULL`)
		}
	}
	if p.NoteUID != "" {
		where = append(where, `n.uid = ?`)
		args = append(args, p.NoteUID)
	}
	q := `SELECT ` + attachmentCols + `, n.uid
	        FROM attachments a LEFT JOIN notes n ON n.id = a.note_id`
	if len(where) > 0 {
		q += ` WHERE ` + strings.Join(where, " AND ")
	}
	q += ` ORDER BY a.created_at DESC, a.id DESC LIMIT ?`
	args = append(args, p.Limit+1)

	rows, err := d.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = rows.Close() }()

	// 【审查修正 M2.8-C5｜游标必须取"本页最后一条"】
	//
	// 原实现在 `len(out) == limit` 时把**多取的那一条**记成游标锚点并 break，
	// 于是游标指向的是"下一条"而不是"本页最后一条" —— 下页的 WHERE
	// (`created_at < ? OR (= AND id < ?)`) 会把这条**直接跳过**，它永远不会
	// 出现在任何一页里。这是游标分页最典型的 off-by-one：**静默丢数据**，
	// 且响应看起来完全正常（200、条数对、末页 cursor 为 null）。
	//
	// 正确口径与本项目其余四处一致（noteService / taskService / versionService /
	// noteWrite）：**先把 limit+1 条全部读完**，截断到 limit，游标取
	// `items[limit-1]`（本页最后一条）。多取的那条只用来判定 hasMore。
	type scanned struct {
		r       attachRow
		noteUID sql.NullString
	}
	got := make([]scanned, 0, p.Limit+1)
	for rows.Next() {
		var sc scanned
		if err := rows.Scan(&sc.r.ID, &sc.r.UID, &sc.r.NoteID, &sc.r.Filename, &sc.r.Filepath,
			&sc.r.Mime, &sc.r.Size, &sc.r.Sha, &sc.r.CreatedAt, &sc.r.OrphanedAt,
			&sc.noteUID); err != nil {
			return nil, nil, err
		}
		got = append(got, sc)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}

	var cursor *string
	if len(got) > p.Limit {
		last := got[p.Limit-1].r
		c, err := EncodeCursor([]interface{}{last.CreatedAt, last.ID})
		if err != nil {
			return nil, nil, err
		}
		cursor = &c
		got = got[:p.Limit]
	}

	out := make([]*Attachment, 0, len(got))
	for _, sc := range got {
		var nu *string
		if sc.noteUID.Valid {
			v := sc.noteUID.String
			nu = &v
		}
		out = append(out, sc.r.toDTO(nu))
	}
	return out, cursor, nil
}

// ── 删除 / 恢复 / 清理 ────────────────────────────────────────────────

// AttachmentStats 是 GET /api/attachments/stats 的响应（第七十三轮）。
//
// 为什么必须由服务端给：列表端点是**游标分页**的，前端手里只有已加载的那几页。
// 附件页头部原来写"共 N 个附件，总占用 X"，两个数字都是"已加载页的求和" ——
// 有 300 个附件时它显示"共 200 个"，用户据此判断"要不要清理"是被误导的。
// 与孤儿队列的 `count` / `totalBytes` 同一条理由（M2.8-R2）：**计数与体积必须
// 全量聚合，不能随分页变小**。
type AttachmentStats struct {
	Count      int   `json:"count"`
	TotalBytes int64 `json:"totalBytes"`
	// 其中待清理的部分单列：头部同时要说"待清理 M 个"，两个数字来自同一时刻。
	OrphanCount int   `json:"orphanCount"`
	OrphanBytes int64 `json:"orphanBytes"`
}

// GetAttachmentStats 全量统计附件数量与占用（一次扫描，两处聚合）。
func GetAttachmentStats(ctx context.Context, d *sql.DB) (*AttachmentStats, error) {
	var out AttachmentStats
	err := d.QueryRowContext(ctx,
		`SELECT COUNT(*), COALESCE(SUM(size), 0),
		        COALESCE(SUM(CASE WHEN orphaned_at IS NOT NULL THEN 1 ELSE 0 END), 0),
		        COALESCE(SUM(CASE WHEN orphaned_at IS NOT NULL THEN size ELSE 0 END), 0)
		   FROM attachments`).
		Scan(&out.Count, &out.TotalBytes, &out.OrphanCount, &out.OrphanBytes)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// AttachmentRefs 是"这个附件还被哪些地方引用"的只读统计（第七十三轮）。
//
// 两处引用形态不同，必须分开数：
//   - **正文**：内容里出现 `/api/attachments/<uid>/content`（`instr` 命中 uid 即算，
//     uid 是随机串，误命中概率可忽略）；
//   - **封面**：`metadata.cover` 存的是附件 uid（见 AttachmentUIDFromCover），
//     所以 `instr(metadata, uid)` 即可。
//
// 统计**包含回收站里的笔记**：回收站里的笔记随时可能被恢复，此时它的图片必须
// 还在（5.2.2 的"回收站笔记的附件保持可用"）。只数未删除的笔记会给出一个
// "看起来没被引用"的假结论。
type AttachmentRefs struct {
	Notes  int `json:"notes"`
	Covers int `json:"covers"`
}

// Total 是总引用处数（0 表示可以安全地移入待清理队列）。
func (r AttachmentRefs) Total() int { return r.Notes + r.Covers }

// CountAttachmentRefs 统计某个附件仍被多少篇笔记引用（正文 / 封面分开）。
func CountAttachmentRefs(ctx context.Context, d *sql.DB, uid string) (AttachmentRefs, error) {
	var r AttachmentRefs
	if uid == "" {
		return r, nil
	}
	err := d.QueryRowContext(ctx,
		`SELECT (SELECT COUNT(*) FROM notes WHERE instr(content, ?) > 0),
		        (SELECT COUNT(*) FROM notes WHERE metadata IS NOT NULL AND instr(metadata, ?) > 0)`,
		uid, uid).Scan(&r.Notes, &r.Covers)
	if err != nil {
		return r, err
	}
	return r, nil
}

// MarkOrphan 删除附件 = 标记待清理（6.5 / 5.2.2）。
//
// 不立即删物理文件：附件可能只是误删，30 天宽限期内可从"待清理队列"一键恢复。
// 彻底删除笔记路径上的附件同样走这里（noteWrite 已调用等价逻辑）。
//
// 【审查修正 M2.8-R6｜不得重置脱离时间】`orphaned_at` 用 COALESCE 保留**首次**
// 脱离的时刻。若每次删除都写成 now，则"反复删除同一个孤儿"会把 30 天保留期
// 无限续期 —— 清理任务永远删不掉它，磁盘照样只增不减，而这恰恰是 5.10 设立
// 保留期要解决的问题。DELETE 语义上幂等（重复删仍返回 204），但保留期必须有起点。
func MarkOrphan(ctx context.Context, d *sql.DB, uid, now string) error {
	return db.WithWriteTx(ctx, d, func(conn *sql.Conn) error {
		res, err := conn.ExecContext(ctx,
			`UPDATE attachments
			    SET note_id = NULL, orphaned_at = COALESCE(orphaned_at, ?)
			  WHERE uid = ?`, now, uid)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return apierr.New(apierr.NotFound, "附件不存在")
		}
		return nil
	})
}

// RestoreAttachment 一键恢复关联（5.2.2）：清 orphaned_at 并绑定笔记。
func RestoreAttachment(ctx context.Context, d *sql.DB, uid, noteUID string) (*Attachment, error) {
	err := db.WithWriteTx(ctx, d, func(conn *sql.Conn) error {
		var noteID int64
		if err := conn.QueryRowContext(ctx,
			`SELECT id FROM notes WHERE uid = ?`, noteUID).Scan(&noteID); err != nil {
			if err == sql.ErrNoRows {
				return apierr.New(apierr.NotFound, "笔记不存在")
			}
			return err
		}
		res, err := conn.ExecContext(ctx,
			`UPDATE attachments SET note_id = ?, orphaned_at = NULL
			  WHERE uid = ? AND orphaned_at IS NOT NULL`, noteID, uid)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return apierr.New(apierr.NotFound, "附件不存在或不在待清理队列中")
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	// UPDATE 拿不到 size / sha256 等字段，重新读一次返回完整对象。
	full, _, err := GetAttachmentFile(ctx, d, uid)
	if err != nil {
		return nil, err
	}
	return full, nil
}

// OrphanQueue 是 GET /api/attachments/orphans 的响应（5.10）。
//
// TotalBytes 供设置页显示"预计释放空间"—— 清理前必须先让用户看见代价。
//
// 【审查修正 M2.8-R2｜队列必须有上限】9.3 禁止清单第 3 条禁止"列表端点无分页或
// 无上限"，而原实现一次性返回**全部**待清理行 —— 攒了几千个孤儿时这一个响应
// 就能把设置页拖垮。`Items` 按 `limit` 截断，`Truncated` 明确告知前端"还有"；
// **`Count` 与 `TotalBytes` 仍是全量聚合**，否则"预计释放空间"会随分页变小，
// 用户据此判断要不要清理就被误导了。
type OrphanQueue struct {
	Count      int           `json:"count"`
	TotalBytes int64         `json:"totalBytes"`
	Truncated  bool          `json:"truncated"`
	Items      []*Attachment `json:"items"`
}

// ListOrphans 列出待清理队列（items 至多 limit 条，count / totalBytes 为全量）。
func ListOrphans(ctx context.Context, d *sql.DB, limit int) (*OrphanQueue, error) {
	rows, err := d.QueryContext(ctx,
		`SELECT `+attachmentCols+`, n.uid
		   FROM attachments a LEFT JOIN notes n ON n.id = a.note_id
		  WHERE a.orphaned_at IS NOT NULL
		  ORDER BY a.orphaned_at DESC, a.id DESC`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	q := &OrphanQueue{Items: []*Attachment{}}
	for rows.Next() {
		var r attachRow
		var noteUID sql.NullString
		if err := rows.Scan(&r.ID, &r.UID, &r.NoteID, &r.Filename, &r.Filepath, &r.Mime,
			&r.Size, &r.Sha, &r.CreatedAt, &r.OrphanedAt, &noteUID); err != nil {
			return nil, err
		}
		// 计数与体积**必须遍历全部行**，不能因为 items 够了就 break ——
		// totalBytes 是"预计释放空间"，截断它等于给用户一个错的决策依据。
		q.Count++
		q.TotalBytes += r.Size
		if len(q.Items) >= limit {
			q.Truncated = true
			continue
		}
		var nu *string
		if noteUID.Valid {
			v := noteUID.String
			nu = &v
		}
		q.Items = append(q.Items, r.toDTO(nu))
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return q, nil
}

// PurgeResult 是一次清理的结果（DELETE /api/attachments/orphans 与定时任务共用）。
type PurgeResult struct {
	Deleted int   `json:"deleted"`
	Freed   int64 `json:"freedBytes"`
	Marked  int   `json:"marked"`
}

// PurgeOrphans 立即清理**全部**待清理附件（6.5 的 DELETE /api/attachments/orphans）。
//
// 【审查修正 M2.8-D1｜手动清理的语义】方案书 5.10 表把该端点写作"立即清理"，
// 而定时任务只删"orphaned_at 早于 attachment_retain_days"的行。这里判定
// **手动端点清全部、定时任务尊重保留期**：端点清的是 `GET /api/attachments/orphans`
// 列出的那个队列，两个端点必须同口径 —— 否则用户点"立即清理"什么都没发生，
// 而他在列表里明明看见那些条目。30 天保留期的本意是防误删（对**自动**行为），
// 用户显式点按钮时不适用。
func PurgeOrphans(ctx context.Context, d *sql.DB) (*PurgeResult, error) {
	var victims []attachRow
	err := db.WithWriteTx(ctx, d, func(conn *sql.Conn) error {
		rows, err := conn.QueryContext(ctx,
			`SELECT `+attachmentCols+` FROM attachments a WHERE a.orphaned_at IS NOT NULL`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var r attachRow
			if err := rows.Scan(&r.ID, &r.UID, &r.NoteID, &r.Filename, &r.Filepath, &r.Mime,
				&r.Size, &r.Sha, &r.CreatedAt, &r.OrphanedAt); err != nil {
				_ = rows.Close()
				return err
			}
			victims = append(victims, r)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		_ = rows.Close()
		if len(victims) == 0 {
			return nil
		}
		_, err = conn.ExecContext(ctx, `DELETE FROM attachments WHERE orphaned_at IS NOT NULL`)
		return err
	})
	if err != nil {
		return nil, err
	}
	res := &PurgeResult{}
	for _, v := range victims {
		freed, err := removeIfUnreferenced(ctx, d, v.Sha, v.Filepath)
		if err != nil {
			continue // 单个文件删不掉不应让整批结果失败
		}
		res.Deleted++
		res.Freed += freed
	}
	return res, nil
}

// PruneOrphanAttachments 是 5.10 的孤儿清理**定时任务**语义，启动时调用一次。
//
// 步骤严格按 5.10：
//
//	① 先补记：把 `note_id IS NULL AND orphaned_at IS NULL` 的行统一设为
//	   `orphaned_at = now()`（兜底 ON DELETE SET NULL 造成的漏标）；
//	② 再删除 `orphaned_at < now() - attachment_retain_days` 的行与磁盘文件
//	   （删除前确认无其他行引用同一 sha256）。
//
// 调度（每天 04:00 用户时区）与 5.8.2 / 5.9 的两处清理同属一个尚未落地的能力，
// 统一收口时一并处理；本批只在启动时调用一次，与 PruneDailyStats 同口径。
func PruneOrphanAttachments(ctx context.Context, d *sql.DB, now string) (*PurgeResult, error) {
	days := prefInt(ctx, d, "attachment_retain_days", 30)
	today := todayDate(ctx, d, now)
	base, err := time.Parse("2006-01-02", today)
	if err != nil {
		return nil, err
	}
	cutoff := base.AddDate(0, 0, -days).Format("2006-01-02") + "T00:00:00Z"

	res := &PurgeResult{}
	var victims []attachRow
	err = db.WithWriteTx(ctx, d, func(conn *sql.Conn) error {
		// ① 补记
		m, err := conn.ExecContext(ctx,
			`UPDATE attachments SET orphaned_at = ?
			  WHERE note_id IS NULL AND orphaned_at IS NULL`, now)
		if err != nil {
			return err
		}
		n, err := m.RowsAffected()
		if err != nil {
			return err
		}
		res.Marked = int(n)

		rows, err := conn.QueryContext(ctx,
			`SELECT `+attachmentCols+` FROM attachments a WHERE a.orphaned_at < ?`, cutoff)
		if err != nil {
			return err
		}
		for rows.Next() {
			var r attachRow
			if err := rows.Scan(&r.ID, &r.UID, &r.NoteID, &r.Filename, &r.Filepath, &r.Mime,
				&r.Size, &r.Sha, &r.CreatedAt, &r.OrphanedAt); err != nil {
				_ = rows.Close()
				return err
			}
			victims = append(victims, r)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		_ = rows.Close()
		if len(victims) == 0 {
			return nil
		}
		_, err = conn.ExecContext(ctx,
			`DELETE FROM attachments WHERE orphaned_at < ?`, cutoff)
		return err
	})
	if err != nil {
		return nil, err
	}
	for _, v := range victims {
		freed, err := removeIfUnreferenced(ctx, d, v.Sha, v.Filepath)
		if err != nil {
			continue
		}
		res.Deleted++
		res.Freed += freed
	}
	return res, nil
}

// removeIfUnreferenced 无其他行引用同一 sha256 时才删物理文件（5.10）。
//
// 返回释放的字节数（已删）或 0（仍有引用 / 文件已不在）。
func removeIfUnreferenced(ctx context.Context, d *sql.DB, sha, path string) (int64, error) {
	var n int
	if err := d.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM attachments WHERE sha256 = ?`, sha).Scan(&n); err != nil {
		return 0, err
	}
	if n > 0 {
		return 0, nil // sha256 去重：物理文件仍被别的行引用
	}
	st, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return 0, err
	}
	return st.Size(), nil
}
