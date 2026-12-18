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
	"log"
	"os"
	"path/filepath"
	"runtime"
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
// **必须含 noteUid**（上传时绑定的笔记 uid；未绑定时为 null）：附件管理页的
// "打开来源笔记"依赖它（4.4.2.5 / 5.10）。这是响应字段契约，不是可选装饰。
//
// 注意它与"引用"是两件事：属性面板的"本篇附件列表"必须用 `referencedBy`
// 查询参数（按正文 + 封面过滤），不能拿 noteUid 顶替。
type Attachment struct {
	UID        string  `json:"uid"`
	NoteUID    *string `json:"noteUid"`
	Filename   string  `json:"filename"`
	MimeType   string  `json:"mimeType"`
	Size       int64   `json:"size"`
	Sha256     string  `json:"sha256"`
	CreatedAt  string  `json:"createdAt"`
	OrphanedAt *string `json:"orphanedAt"`
	// 【第二十六轮】Referenced 表示**现行**正文 / 封面是否仍在用这张附件。
	//
	// `noteUid` 只是"上传时绑定过哪篇笔记"（设计 5.2.2 明令不能单独当作引用
	// 依据），把它当成"已被笔记引用"显示是纯粹的状态撒谎。历史版本引用不进
	// 这个字段：它只阻止物理删除，不该让界面说"使用中"。
	Referenced bool `json:"referenced"`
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
	// ForceDeleted 非空 = 用户显式要求删除（409 确认后的 force 删除）。
	// 清理前**不再复查引用**：复查是给"可能被误标"的行用的安全网，
	// 而这类行的删除是用户知情的决定（见 migration 015）。
	ForceDeletedAt sql.NullString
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
	a.size, a.sha256, a.created_at, a.orphaned_at, a.force_deleted_at`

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
	// renamed 记录"本次是否把临时文件 rename 成了正式文件"：
	// 事务回滚时只有这种文件才是**本次产生的垃圾**，可以安全删除；
	// 命中去重复用的是别人的文件，绝不能删（那是误删别的笔记的附件）。
	renamed := false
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
		switch {
		case existing == "":
			if err := os.Rename(tmpPath, finalPath); err != nil {
				return err
			}
			renamed = true
		case fileExists(existing):
			path = existing
			_ = os.Remove(tmpPath)
		default:
			/*
			 * 【第二十一轮】库里有行、盘上没有文件（手工删过 uploads、数据目录
			 * 搬过、早期版本留下的悬空 path）。
			 *
			 * 这条 sha256 的存量行已经是裂图状态。若仍复用它的 filepath，
			 * 新上传的附件会**一出生就 404** —— 而这正是"重新上传同一张图
			 * 应该能修好"的场景。改用自己的新文件，并把同 sha256 的存量行
			 * 一并纠正到新路径：字节完全相同（按 sha256 命中），不是猜路径，
			 * 而是把同一个 blob 的悬空引用接回去（自愈）。
			 */
			if err := os.Rename(tmpPath, finalPath); err != nil {
				return err
			}
			renamed = true
			if _, err := conn.ExecContext(ctx,
				`UPDATE attachments SET filepath = ? WHERE sha256 = ?`, finalPath, sum); err != nil {
				return err
			}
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
				// 【第二十二轮】复用行自己的 filepath 也可能是悬空的：同 sha256 的
				// 另一行（别的笔记）路径是好的，于是上面走的是"复用"分支，自愈没
				// 被触发；而这篇笔记自己那行可能指向早已不存在的文件。若直接回它，
				// 新上传的附件**一出生就 404**，而上面刚确认 `path` 上有同字节的
				// 文件，就地纠正即可（同一 sha256 ⇒ 同一 blob，不是猜路径）。
				if !fileExists(exPath) && fileExists(path) {
					if _, e := conn.ExecContext(ctx,
						`UPDATE attachments SET filepath = ? WHERE uid = ?`, path, exUID); e != nil {
						return e
					}
					exPath = path
				}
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
		// 已经 rename 到正式路径的（新文件或自愈路径）随事务回滚一起作废：
		// 库里没有任何行指向它，留着只能等 24h 后的磁盘对账扫走。
		if renamed {
			_ = os.Remove(finalPath)
		}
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

// fileExists 判断路径上是否真有一个普通文件。
//
// 用于 sha256 去重：库里的 filepath 只是"应该在这里"，磁盘才是事实。
// 只用 os.Stat 的 err==nil 不够 —— 目录同名也算存在，会让去重把附件指到一个
// 目录上（打开即 500）。
func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.Mode().IsRegular()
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
			&r.Sha, &r.CreatedAt, &r.OrphanedAt, &r.ForceDeletedAt, &noteUID)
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
	// NoteUID 过滤"**上传时绑定**到这篇笔记"的行（`attachments.note_id`）。
	//
	// 【第二十六轮】它**不是**"本篇附件"的口径：解除引用会把 `note_id` 清空，
	// 而别的笔记正文里复制过去的引用又不会改 `note_id`。拿它当"本篇附件"
	// 会让属性面板在跨笔记引用时显示"本篇还没有附件" —— 与事实相反。
	NoteUID string
	// ReferencedBy 过滤"**当前确实被这篇笔记引用**"的行（正文 + 封面）。
	//
	// 属性面板的"本篇附件列表"、预览区 PDF 内联所需的 uid→MIME 映射都必须用
	// 这个口径。谓词复用 `noteRefsAttachmentExpr`（唯一出口），与删除守卫、
	// 待清理队列完全同源，不再造第二套"什么算引用"的判断。
	ReferencedBy string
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
	// 「本篇附件」= 正文或封面真的在用它，而不是"上传时绑过本篇"。
	//
	// 回收站里的笔记也照样算引用（它可恢复），与 noteRefsAttachmentExpr 的
	// 既有口径一致 —— 这里不额外加 `deleted_at IS NULL`。
	if p.ReferencedBy != "" {
		where = append(where, `EXISTS(SELECT 1 FROM notes rn WHERE rn.uid = ? AND `+
			noteRefsAttachmentExpr("rn", "a.uid")+`)`)
		args = append(args, p.ReferencedBy)
	}
	// 【第二十六轮】多带一列"现行引用"：noteUid 是上传时绑定的笔记，不是引用状态。
	// 附件管理页必须能如实区分「使用中 / 未被引用 / 待清理」，不能把"绑过"说成"在用"。
	// 谓词复用 noteRefsAttachmentExpr（正文 + 封面，唯一出口），不含历史版本。
	q := `SELECT ` + attachmentCols + `, n.uid,
	        EXISTS(SELECT 1 FROM notes rn WHERE ` + noteRefsAttachmentExpr("rn", "a.uid") + `)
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
		r          attachRow
		noteUID    sql.NullString
		referenced int
	}
	got := make([]scanned, 0, p.Limit+1)
	for rows.Next() {
		var sc scanned
		if err := rows.Scan(&sc.r.ID, &sc.r.UID, &sc.r.NoteID, &sc.r.Filename, &sc.r.Filepath,
			&sc.r.Mime, &sc.r.Size, &sc.r.Sha, &sc.r.CreatedAt, &sc.r.OrphanedAt,
			&sc.r.ForceDeletedAt, &sc.noteUID, &sc.referenced); err != nil {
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
		dto := sc.r.toDTO(nu)
		dto.Referenced = sc.referenced > 0
		out = append(out, dto)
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

// noteCoverExpr 返回"某篇笔记的封面值"这个 SQL 表达式（缺省空串）。
//
// 【第二十一轮】引用判定必须**只认 cover 这一个键**，不能对整段 metadata 做
// `instr(metadata, uid)`。原因：metadata 里还有一个 `imageSizes`，它以附件 uid
// 为**键**记录图片显示档位（5.14）；那是渲染记账，不是"还在用这张图"。
//
// 用整段匹配的后果是**永久漏删**：用户把图从正文里删掉后，`imageSizes` 里那条键
// 没人清（前端只在改尺寸时写入、从不删除），于是这篇笔记永远"引用"着它 ——
// 附件既进不了待清理队列、也永远不会被删，正是 5.10「避免磁盘只增不减」要消除的
// 状态；同时 `CountAttachmentRefs` 会把它算成"1 处用作封面"，删除时的 409 文案
// 也跟着说错（"仍被 1 篇笔记用作封面"，其实正文引用）。
//
// `json_valid` 兜底：metadata 是用户可写的自由 JSON，坏 JSON 不能让整条 SQL 报错
// （那会让清理任务整轮失败）。历史写法 `/api/attachments/<uid>/content` 里含 uid，
// 用 `instr` 仍然命中，新旧两种 cover 形态都照顾到。
func noteCoverExpr(alias string) string {
	return `COALESCE(json_extract(CASE WHEN json_valid(` + alias + `.metadata)
	                               THEN ` + alias + `.metadata ELSE '{}' END, '$.cover'), '')`
}

// noteRefsAttachmentExpr 是"这篇笔记是否引用了该附件"的**唯一** SQL 谓词。
//
// `uidExpr` 是 uid 的 SQL 写法：主查询里传 `"?"`（两处占位符各填一次 uid），
// 关联子查询里传 `"a.uid"`（直接引用外层列，不必重复传参）。所有需要判引用的
// 地方 —— 删除前的 409 守卫、孤儿复查、未使用补标、笔记硬删时的重绑 —— 必须
// 共用它，否则又是"两处口径"（同一张图在一处算引用、在另一处不算）。
func noteRefsAttachmentExpr(alias, uidExpr string) string {
	return `(instr(` + alias + `.content, ` + uidExpr + `) > 0
	         OR instr(` + noteCoverExpr(alias) + `, ` + uidExpr + `) > 0)`
}

// ── 附件引用的批量收集（P1 / P10）─────────────────────────────────────
//
// 旧实现在清理 / 导出路径上对每个附件执行 `instr` 全表扫描（`currentAttachmentRefNote`
// / `versionRefNote` / `noteRefsAttachmentExpr` 相关子查询），200 个孤儿就是 200 次
// 全表扫描；`PurgeOrphans` 还把整个循环包在 BEGIN IMMEDIATE 里，持写锁时间直接
// 与候选数 × 笔记总量成正比。
//
// 这里改成**单趟**扫描：一次读出笔记的 id/content/metadata，在 Go 侧按 uid 长度
// 逐个起始位置取滑窗与 uid 集合求交；封面同样按裸子串口径处理（等价于
// `instr(noteCoverExpr(...), uid)`）；历史版本一次读出 attach_refs 按空格分词判定。
// 语义与 `noteRefsAttachmentExpr` / `versionRefNote` 等价，只是把"N 次全表扫描"
// 降为"一次全表扫描"。

// queryQuerier 让批量收集既能跑在事务连接（*sql.Conn）上，也能跑在池（*sql.DB）上。
type queryQuerier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// refNoteChunk 是 `WHERE id IN (...)` 的分片大小。
//
// SQLite 的绑定参数有上限（不同编译选项 999 / 32766），导出范围可达 5 万篇，
// 必须分片；400 既远离上限，也不会让单条 SQL 过长。
const refNoteChunk = 400

// collectAttachmentRefs 返回两张映射：
//
//	refs    : uid → **全部**现行引用它的 note_id（正文或封面，含回收站笔记）
//	version : uid → 是否仍被任一历史版本引用
//
// noteIDs 为 nil 时扫描全部 notes（清理路径必须含回收站）；非 nil 时只扫描给定
// id（导出路径只关心导出范围）。同一个 uid 在一篇笔记里出现多次只记一次。
func collectAttachmentRefs(ctx context.Context, q queryQuerier, uidSet map[string]struct{},
	noteIDs []int64) (map[string][]int64, map[string]bool, error) {

	refs := make(map[string][]int64, len(uidSet))
	version := make(map[string]bool)
	if len(uidSet) == 0 {
		return refs, version, nil
	}

	// 按 uid 长度分组：滑窗长度必须与候选一致。实际 uid 固定 22 字符，
	// 这里保持通用（导入测试会造不同长度的 uid）；starts 用于跳过不可能
	// 成为 uid 首字节的位置。
	lengths := []int{}
	var starts [256]bool
	seenLen := map[int]bool{}
	for uid := range uidSet {
		if uid == "" || seenLen[len(uid)] {
			continue
		}
		seenLen[len(uid)] = true
		lengths = append(lengths, len(uid))
	}
	for uid := range uidSet {
		if uid != "" {
			starts[uid[0]] = true
		}
	}

	// match 对一段文本做逐位置滑窗。必须逐位置，不能只取连续 base64url 串：
	// uid 嵌在更长的连续串里时裸 `instr` 仍会命中，滑窗才能保持等价。
	// 用 uidSet 直接哈希查窗（而不是按首字节挂候选再逐个比较）：清理路径只有
	// 200 个候选，导出可能一次带上万附件；候选列表线性比较会退化成
	// O(正文长度 × 候选数)，哈希查表则始终 O(正文长度)。
	match := func(s string, into map[string]struct{}) {
		for _, l := range lengths {
			for pos := 0; pos+l <= len(s); pos++ {
				if !starts[s[pos]] {
					continue
				}
				win := s[pos : pos+l]
				if _, ok := uidSet[win]; ok {
					into[win] = struct{}{}
				}
			}
		}
	}

	scanNotes := func(rows *sql.Rows) error {
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var id int64
			var content, meta string
			if err := rows.Scan(&id, &content, &meta); err != nil {
				return err
			}
			hit := make(map[string]struct{}, 4)
			match(content, hit)
			// 封面口径与 noteCoverExpr 一致：取 metadata.cover 原串做裸子串匹配，
			// 不能换成 AttachmentUIDFromCover（它只认结构化形态，会漏判）。
			if cover := coverValue(meta); cover != "" {
				match(cover, hit)
			}
			for uid := range hit {
				refs[uid] = append(refs[uid], id)
			}
		}
		return rows.Err()
	}

	if noteIDs == nil {
		rows, err := q.QueryContext(ctx,
			`SELECT id, content, COALESCE(metadata, '') FROM notes ORDER BY id`)
		if err != nil {
			return nil, nil, err
		}
		if err := scanNotes(rows); err != nil {
			return nil, nil, err
		}
	} else {
		for start := 0; start < len(noteIDs); start += refNoteChunk {
			end := start + refNoteChunk
			if end > len(noteIDs) {
				end = len(noteIDs)
			}
			chunk := noteIDs[start:end]
			ph := make([]string, len(chunk))
			args := make([]any, len(chunk))
			for i, id := range chunk {
				ph[i] = "?"
				args[i] = id
			}
			rows, err := q.QueryContext(ctx,
				`SELECT id, content, COALESCE(metadata, '') FROM notes
				  WHERE id IN (`+strings.Join(ph, ",")+`) ORDER BY id`, args...)
			if err != nil {
				return nil, nil, err
			}
			if err := scanNotes(rows); err != nil {
				return nil, nil, err
			}
		}
	}

	rows, err := q.QueryContext(ctx,
		`SELECT attach_refs FROM note_versions WHERE attach_refs IS NOT NULL`)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, nil, err
		}
		for _, tok := range strings.Fields(raw) {
			if _, ok := uidSet[tok]; ok {
				version[tok] = true
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	return refs, version, nil
}

// uidSetOf 把 uid 列表转成集合（去空、去重）。
func uidSetOf(uids []string) map[string]struct{} {
	set := make(map[string]struct{}, len(uids))
	for _, uid := range uids {
		if uid != "" {
			set[uid] = struct{}{}
		}
	}
	return set
}

// AttachmentRefs 是"这个附件还被哪些地方引用"的只读统计（第七十三轮）。
//
// 两处引用形态不同，必须分开数：
//   - **正文**：内容里出现 `/api/attachments/<uid>/content`（`instr` 命中 uid 即算，
//     uid 是随机串，误命中概率可忽略）；
//   - **封面**：`metadata.cover` 存的是附件 uid（见 AttachmentUIDFromCover），
//     取 `$.cover` 后 `instr` 命中即算。
//
// `metadata.imageSizes` **不算引用**（见 noteCoverExpr 的注释）。
//
// 统计**包含回收站里的笔记**：回收站里的笔记随时可能被恢复，此时它的图片必须
// 还在（5.2.2 的"回收站笔记的附件保持可用"）。只数未删除的笔记会给出一个
// "看起来没被引用"的假结论。
type AttachmentRefs struct {
	Notes  int `json:"notes"`
	Covers int `json:"covers"`
	// Versions 是"历史版本快照里还留着这张图"的篇数（第二十三轮）。
	//
	// 必须计入 409 判定：否则用户在附件页删掉一张"正文已删、旧版本还有"的图时
	// 不会收到任何提示，而清理时的版本复查又会把它救回来 —— 队列里的条目消失、
	// 磁盘一点没变，用户既看不懂也删不掉。把它算进引用，409 文案才能如实说
	// "历史版本仍引用"，用户确认后（force）清理才敢真删。
	Versions int `json:"versions"`
}

// Total 是总引用处数（0 表示可以安全地移入待清理队列）。
func (r AttachmentRefs) Total() int { return r.Notes + r.Covers + r.Versions }

// CountAttachmentRefs 统计某个附件仍被多少篇笔记引用（正文 / 封面 / 历史版本分开）。
func CountAttachmentRefs(ctx context.Context, d *sql.DB, uid string) (AttachmentRefs, error) {
	var r AttachmentRefs
	if uid == "" {
		return r, nil
	}
	err := d.QueryRowContext(ctx,
		`SELECT (SELECT COUNT(*) FROM notes WHERE instr(content, ?) > 0),
		        (SELECT COUNT(*) FROM notes WHERE instr(`+noteCoverExpr("notes")+`, ?) > 0),
		        (SELECT COUNT(DISTINCT note_id) FROM note_versions
		                                WHERE instr(attach_refs, ?) > 0)`,
		uid, uid, " "+uid+" ").Scan(&r.Notes, &r.Covers, &r.Versions)
	if err != nil {
		return r, err
	}
	return r, nil
}

// 【第二十六轮】删掉 `CountAttachmentRefsWithVersions`。
//
// 它把"历史版本引用"和"现行引用"混成一个总数，被移除封面 / 替换封面用去决定
// "要不要进待清理队列"。结果是：只要旧版本里还有这张图，附件就永远挂着
// `note_id`、永远不进队列、界面还写"已被笔记引用"。版本引用只该阻止**物理
// 删除**（filterOrphanVictims），进队列的判定统一走 `currentAttachmentRefNote`；
// 409 文案仍用 `CountAttachmentRefs`（含 Versions 分项）如实告知后果。
// 保留两个语义不同的总数函数，迟早会有人再调错一个。

// MarkOrphan 删除附件 = 标记待清理（6.5 / 5.2.2）。
//
// 不立即删物理文件：附件可能只是误删，30 天宽限期内可从"待清理队列"一键恢复。
// 彻底删除笔记路径上的附件同样走这里（noteWrite 已调用等价逻辑）。
//
// 【审查修正 M2.8-R6｜不得重置脱离时间】`orphaned_at` 用 COALESCE 保留**首次**
// 脱离的时刻。若每次删除都写成 now，则"反复删除同一个孤儿"会把 30 天保留期
// 无限续期 —— 清理任务永远删不掉它，磁盘照样只增不减，而这恰恰是 5.10 设立
// 保留期要解决的问题。DELETE 语义上幂等（重复删仍返回 204），但保留期必须有起点。
// 【第二十三轮 · force_deleted_at / 第二十四轮 · 收紧作用域】
//
// `force_deleted_at` 表示"用户看过 409 文案、明知这些位置会裂图，仍然确认删除"。
// 清理时据此**跳过引用复查**（否则复查会把行重绑回来，队列条目静默消失、
// 磁盘一点没变）。这是一张"关掉安全网"的许可证，因此**只能由那条确切的
// 用户动作签发**：
//
//   - `MarkOrphanForced`：DELETE /api/attachments/:uid?force=1（409 确认后重发）；
//   - `MarkOrphan`：系统自动判定零引用后的标记（移除 / 替换封面），以及
//     未经冲突确认的普通删除 —— 它们必须保留复查这道安全网。
//
// 第 23 轮把两者混在同一个函数里，导致"移除封面"这种没有任何弹窗的动作
// 也拿到了许可证：30 天内若引用以别的方式重新出现（导入、合并），这张图
// 会被直接删掉，而 coverService 的注释还承诺着"判错代价不对称、复查兜底"。
//
// 两个入口都清 `kept_at`（与"恢复关联"相反的意图），并由 `forced` 决定
// force 列：系统标记**显式清空**残留意图，避免一条被拉回过的行带着旧的
// 许可证重新入队。
func MarkOrphan(ctx context.Context, d *sql.DB, uid, now string) error {
	return markOrphanWithIntent(ctx, d, uid, now, false)
}

// MarkOrphanForced 是"用户看过 409 文案并确认删除"的唯一入口。
func MarkOrphanForced(ctx context.Context, d *sql.DB, uid, now string) error {
	return markOrphanWithIntent(ctx, d, uid, now, true)
}

func markOrphanWithIntent(ctx context.Context, d *sql.DB, uid, now string, forced bool) error {
	return db.WithWriteTx(ctx, d, func(conn *sql.Conn) error {
		forceVal := interface{}(nil)
		if forced {
			forceVal = now
		}
		res, err := conn.ExecContext(ctx,
			`UPDATE attachments
			    SET note_id = NULL, orphaned_at = COALESCE(orphaned_at, ?),
			        kept_at = NULL, force_deleted_at = ?
			  WHERE uid = ?`, now, forceVal, uid)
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

// rebindOrphanAttachments 保存 / 回滚笔记后，把"正文或 metadata 现在引用了、
// 却还在待清理队列里"的附件就地拉回（第二十轮 · P1 的自愈方向）。
//
// 与 MarkUnusedAttachments 是一对：一边把不再被引用的送进队列，一边把重新被
// 引用的拉出来。没有这一步，用户在正文里删了图又加回来（或补插刚上传的附件），
// 附件管理里那张图仍在"待清理"、倒计时还在走 —— 明明此刻它就在正文里。
//
// 用 SQL 反向匹配而不是在 Go 里解析正文：`instr(content, uid)` 与
// CountAttachmentRefs 同一谓词，不出"两处口径"；orphaned 行通常很少
// （走部分索引 `idx_attach_orphan`），正常状态下这条 UPDATE 命中 0 行。
//
// 【第二十四轮 · 只拉回"本次新增"的引用】
//
// 旧实现对整篇新正文做匹配，无法区分"用户刚把图贴回来"和"这张图一直在
// 正文里、用户只是改了标题"。后者会把**用户刚在附件页确认删除**的行偷偷拉回
// 正常轨道（队列条目消失、磁盘没变）—— 与第 23 轮修掉的 GC 复查是同一个
// "静默违背显式意图"，只是从保存路径进来。而一刀切地"force 行永不 rebind"
// 又会让用户重新贴回的图 / 从历史版本恢复出的引用 30 天后裂图。
//
// 因此传入**保存前**的正文与 metadata，只认"新引用里有、旧引用里没有"的 uid：
// 新增引用 = 用户此刻的显式动作，旧的删除意图到此作废（同时清 force_deleted_at）。
func rebindOrphanAttachments(ctx context.Context, conn *sql.Conn, noteID int64,
	content, meta, oldContent, oldMeta string) error {
	// 只认正文与**封面**：metadata 里的 imageSizes 键不是引用（见 noteCoverExpr）。
	// 若这里对整段 metadata 做 instr，正文删掉图之后残留的尺寸键会在**每次保存**
	// 时把附件从待清理队列里拉回来 —— 与 MarkUnusedAttachments 互相抵消，
	// 结果是永远标不上、永远不删。
	cover, oldCover := coverValue(meta), coverValue(oldMeta)
	_, err := conn.ExecContext(ctx,
		`UPDATE attachments SET note_id = ?, orphaned_at = NULL, force_deleted_at = NULL
		  WHERE orphaned_at IS NOT NULL
		    AND ((instr(?, uid) > 0 AND instr(?, uid) = 0)
		      OR (instr(?, uid) > 0 AND instr(?, uid) = 0))`,
		noteID, content, oldContent, cover, oldCover)
	return err
}

// currentAttachmentRefNote 返回仍在**现行正文 / 封面**里引用该附件的笔记 id
// （0 表示没有）。
//
// 【第二十六轮】与 versionRefNote 必须分开：历史版本引用只该阻止**物理删除**
// （filterOrphanVictims），不该阻止"附件已脱离笔记"这个事实被如实呈现。
// 把两者混成一个 `CountAttachmentRefs.Total()` 会让用户删掉正文里的图片之后：
// 附件仍挂在 note_id 上、附件管理写"已被笔记引用"、待清理队列里也没有它。
func currentAttachmentRefNote(ctx context.Context, q rowQuerier, uid string) (int64, error) {
	if uid == "" {
		return 0, nil
	}
	var id int64
	err := q.QueryRowContext(ctx,
		`SELECT id FROM notes WHERE `+noteRefsAttachmentExpr("notes", "?")+` LIMIT 1`,
		uid, uid).Scan(&id)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	return id, err
}

// removedAttachUIDs 返回"保存前正文里有、保存后正文里没有"的附件 uid 集合。
//
// 与 rebindOrphanAttachments 互为反向：那边只拉回「本次新增」，这边只释放
// 「本次移除」。若对整篇新正文匹配，用户仅改标题也会被当成一次删除。
// 抽取走 extractAttachRefs：两种链接形态（/api/attachments/<uid>/content
// 与 attachment://<uid>）都认，不对裸 uid 做全局替换。
func removedAttachUIDs(oldContent, newContent string) []string {
	uidSet := func(content string) map[string]struct{} {
		m := make(map[string]struct{}, 8)
		for _, u := range strings.Fields(extractAttachRefs(content)) {
			m[u] = struct{}{}
		}
		return m
	}
	oldSet, newSet := uidSet(oldContent), uidSet(newContent)
	out := make([]string, 0, len(oldSet))
	for u := range oldSet {
		if _, still := newSet[u]; !still {
			out = append(out, u)
		}
	}
	return out
}

// ReleaseRemovedBodyAttachments 保存成功后，把「本次从正文里删掉的附件引用」
// **立刻**送进待清理队列（第二十六轮）。
//
// 为什么必须有这一步：此前只有重新引用会在保存时拉回，反向的"脱离"完全依赖
// 每日 04:00 的 MarkUnusedAttachments（还有 24 h 宽限 + 版本闸门）。用户把
// `![](/api/attachments/<uid>/content)` 整段删掉并保存后，当天乃至永远都看不到
// 这张图进队列 —— 附件行仍挂着 note_id，属性面板照旧列出，附件管理还写
// "已被笔记引用"。方案书 5.2.2 的口径是「附件一旦脱离笔记，即刻进入待清理队列」。
//
// 判定口径：只认**现行**正文 / 封面全库零引用；历史版本里还在用不妨碍进队列
// （30 天内可一键恢复，且 filterOrphanVictims 在物理删除前会保留这类行）。
// 与 ReleaseReplacedCover 共用 currentAttachmentRefNote，不写第二份谓词。
//
// 放在事务提交后：标记是另一笔写事务，失败不该回滚这次保存（最坏只是多留一行，
// 由定时任务补标兜住）。
func ReleaseRemovedBodyAttachments(ctx context.Context, d *sql.DB, oldContent, newContent, now string) {
	removed := removedAttachUIDs(oldContent, newContent)
	if len(removed) == 0 {
		return
	}
	// P1：本次删掉多个附件时，用一次批量映射替代逐个全表复查；单个 uid 仍走
	// currentAttachmentRefNote 的 LIMIT 1 短路（一次索引友好的单行查询更划算）。
	var refs map[string][]int64
	if len(removed) > 1 {
		var err error
		refs, _, err = collectAttachmentRefs(ctx, d, uidSetOf(removed), nil)
		if err != nil {
			// 复查失败保守不动：宁可多留一行，由定时任务补标兜住。
			return
		}
	}
	for _, uid := range removed {
		if len(removed) == 1 {
			// 别的笔记 / 封面还在用 ⇒ 不是"脱离"，不能标。复查失败也保守不动。
			if id, err := currentAttachmentRefNote(ctx, d, uid); err != nil || id != 0 {
				continue
			}
		} else if len(refs[uid]) > 0 {
			continue
		}
		// 已在队列、用户显式恢复过关联（kept_at）、或行不存在 ⇒ 不重写意图。
		var one int
		if err := d.QueryRowContext(ctx,
			`SELECT 1 FROM attachments WHERE uid = ? AND orphaned_at IS NULL AND kept_at IS NULL`,
			uid).Scan(&one); err != nil {
			continue
		}
		// 系统标记：显式清 force_deleted_at，保留清理前的引用复查这道安全网。
		_ = MarkOrphan(ctx, d, uid, now)
	}
}

// RestoreAttachment 一键恢复关联（5.2.2）：清 orphaned_at 并绑定笔记。
//
// 【第二十一轮】同时写 `kept_at`：这个动作是用户**显式**声明"这个文件我要留着"，
// 而绑定本身不足以表达意图 —— 正文里并没有引用它，`MarkUnusedAttachments`
// 第二天 04:00 就会以"绑着但零引用"为由把它重新标回待清理队列，
// 30 天后物理删除。用户点了"恢复关联"却在一个月后收到文件消失，属于
// **静默违背显式意图**。kept_at 非空的行不参与未使用补标，直到用户再次
// 显式删除（`MarkOrphan` 会清掉它）或所属笔记被彻底删除（`markOrphaned` 同样清）。
func RestoreAttachment(ctx context.Context, d *sql.DB, uid, noteUID, now string) (*Attachment, error) {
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
			`UPDATE attachments
			    SET note_id = ?, orphaned_at = NULL, kept_at = ?, force_deleted_at = NULL
			  WHERE uid = ? AND orphaned_at IS NOT NULL`, noteID, now, uid)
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
			&r.Size, &r.Sha, &r.CreatedAt, &r.OrphanedAt, &r.ForceDeletedAt, &noteUID); err != nil {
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
	// 【第二十六轮】Skipped 是"现行正文/封面已不引用、但历史版本仍在用"而本轮
	// 保留在待清理队列里的行数。用户点"立即清理"必须能看出这一批没被删掉，
	// 否则又变成"点了没反应、条目还在、没有任何解释"。
	Skipped int `json:"skipped"`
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
	// 【第十七轮 · A9】先把存量版本行的附件引用索引补上（migration 013 之前写入
	// 的版本行 attach_refs 是 NULL）。补不完时 filterOrphanVictims 会保守跳过，
	// 用户点"立即清理"不会删掉任何东西 —— 这比误删安全得多。
	if _, err := BackfillVersionAttachRefs(ctx, d, 200, 100, 20*time.Second); err != nil {
		return nil, err
	}
	var victims []attachRow
	var held int
	err := db.WithWriteTx(ctx, d, func(conn *sql.Conn) error {
		rows, err := conn.QueryContext(ctx,
			`SELECT `+attachmentCols+` FROM attachments a WHERE a.orphaned_at IS NOT NULL`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var r attachRow
			if err := rows.Scan(&r.ID, &r.UID, &r.NoteID, &r.Filename, &r.Filepath, &r.Mime,
				&r.Size, &r.Sha, &r.CreatedAt, &r.OrphanedAt, &r.ForceDeletedAt); err != nil {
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
		// 【第十七轮 · A1】删行前复查全库引用：force=1 删掉的附件可能仍被
		// 正文 / metadata 引用，直接删行会留下"正文仍引用但图片已删"的裂图。
		// 仍被引用的行不删、清 orphaned_at 并重新绑定到引用它的笔记。
		deletable, h, err := filterOrphanVictims(ctx, conn, victims)
		if err != nil {
			return err
		}
		held = h
		// 只删确认零引用的行（按 id 逐条，避免把复查中重绑的行一并删掉）。
		for _, v := range deletable {
			if _, err := conn.ExecContext(ctx,
				`DELETE FROM attachments WHERE id = ?`, v.ID); err != nil {
				return err
			}
		}
		victims = deletable // 事务外只对真正删掉的行做物理删除
		return nil
	})
	if err != nil {
		return nil, err
	}
	res := &PurgeResult{Skipped: held}
	for _, v := range victims {
		freed, err := removeIfUnreferenced(ctx, d, v.Sha, v.Filepath)
		if err != nil {
			// 【第十七轮 · A4】物理删除失败时把该数据库行原样补回（保留原
			// orphaned_at，下一轮 GC 按原起点重试），绝不留下"库里无行、盘上
			// 有文件"这种没有任何对账任务会再扫到的永久垃圾；补行也失败则
			// 整批返回错误，不再静默吞掉。
			if rerr := reinsertOrphanAttachment(ctx, d, v); rerr != nil {
				return nil, rerr
			}
			continue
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
//	② 再补标"未使用"：`note_id` 还在、但正文 / metadata / 历史版本三处都零引用
//	   的行（见 MarkUnusedAttachments）—— 用户把正文里的图删掉后就落在这个缝隙里；
//	③ 再删除 `orphaned_at < now() - attachment_retain_days` 的行与磁盘文件
//	   （删除前确认无其他行引用同一 sha256）。
//
// 调度（每天 04:00 用户时区）与 5.8.2 / 5.9 的两处清理同属一个尚未落地的能力，
// 统一收口时一并处理；本批只在启动时调用一次，与 PruneDailyStats 同口径。
func PruneOrphanAttachments(ctx context.Context, d *sql.DB, now string) (*PurgeResult, error) {
	// 【第十七轮 · A9】与 PurgeOrphans 同一顺序：先补版本引用索引，再清理。
	// 这里不把回填失败升级为任务失败 —— 下一轮（30 min 后）会重试，而清理本身
	// 因为有保守分支不会误删。
	if n, err := BackfillVersionAttachRefs(ctx, d, 200, 200, 30*time.Second); err != nil {
		log.Printf("WARN: 版本附件引用索引回填失败: %v", err)
	} else if n > 0 {
		log.Printf("已补建 %d 个历史版本的附件引用索引", n)
	}
	// 【第十九轮 · P1】保留期严格按 `attachment_retain_days`，**不**与
	// `trash_retain_days` 取较大值。
	//
	// 第十七轮曾在这里取 max，理由是"回收站笔记可恢复，附件不该先于它被释放"。
	// 那个理由在 A1/A2/A3 落地后已经不成立，而且与 5.2.2 的明文
	// 「宽限期固定 `attachment_retain_days`，与 `trash_retain_days` **解耦**」相违：
	//
	//   - 软删到回收站**不标记** `orphaned_at`（5.2.2），回收站笔记的附件本来就
	//     不在待清理队列里，不存在"比笔记先被释放"；
	//   - 真正可能被误标 orphan 的异常行，`filterOrphanVictims` 删前会复查
	//     全库正文 + metadata + 历史版本快照（含回收站笔记），仍被引用就重绑并
	//     清掉 `orphaned_at`。安全由**复查**保证，不靠把窗口拉长；
	//   - 取 max 的实际后果是"附件保留期设成 1 天却不生效"—— 一个与设置页
	//     承诺不符、可被用户直接感知的偏差。
	//
	// 设计上的串行关系（5.2.2 时间线）仍然成立：笔记进回收站 → trash 天后被
	// PruneTrash 物理删除并标记附件 → 再过 attachment 天物理删附件。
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
		// 补记同样是系统动作：清掉残留的显式删除意图，让复查重新生效。
		m, err := conn.ExecContext(ctx,
			`UPDATE attachments SET orphaned_at = ?, force_deleted_at = NULL
			  WHERE note_id IS NULL AND orphaned_at IS NULL`, now)
		if err != nil {
			return err
		}
		n, err := m.RowsAffected()
		if err != nil {
			return err
		}
		res.Marked = int(n)

		// ② 未使用补标（第二十轮 · P1）：见 MarkUnusedAttachments 的注释。
		// 必须在 ③ 之前 —— 本轮新标出来的行 orphaned_at = now()，离 30 天 cutoff
		// 还远，不会在同一轮被删掉。顺序在这里只是让"队列与统计"当轮就如实反映。
		if u, err := MarkUnusedAttachments(ctx, conn, now, 200); err != nil {
			return err
		} else {
			res.Marked += u
		}

		rows, err := conn.QueryContext(ctx,
			`SELECT `+attachmentCols+` FROM attachments a WHERE a.orphaned_at < ?`, cutoff)
		if err != nil {
			return err
		}
		for rows.Next() {
			var r attachRow
			if err := rows.Scan(&r.ID, &r.UID, &r.NoteID, &r.Filename, &r.Filepath, &r.Mime,
				&r.Size, &r.Sha, &r.CreatedAt, &r.OrphanedAt, &r.ForceDeletedAt); err != nil {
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
		// 【第十七轮 · A1】同 PurgeOrphans：删行前复查全库引用，仍被引用的
		// 行不删、重绑并清脱离标记。
		deletable, h, err := filterOrphanVictims(ctx, conn, victims)
		if err != nil {
			return err
		}
		res.Skipped += h
		for _, v := range deletable {
			if _, err := conn.ExecContext(ctx,
				`DELETE FROM attachments WHERE id = ?`, v.ID); err != nil {
				return err
			}
		}
		victims = deletable
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, v := range victims {
		freed, err := removeIfUnreferenced(ctx, d, v.Sha, v.Filepath)
		if err != nil {
			// 【第十七轮 · A4】同 PurgeOrphans：物理删除失败则补回行让 GC 重试。
			if rerr := reinsertOrphanAttachment(ctx, d, v); rerr != nil {
				return nil, rerr
			}
			continue
		}
		res.Deleted++
		res.Freed += freed
	}
	return res, nil
}

// unusedAttachGrace 是"刚上传、还没写进正文"的宽限窗口。
//
// 与磁盘对账的 `orphanFileGrace` 同量级、同理由 —— 一个概念只用一个数：上传后
// 编辑器把 `![](/api/attachments/<uid>/content)` 插进正文、1.5 s 防抖后才 PUT
// 到服务端；24 h 让"上传完就离开、第二天接着写"也不至于被判成未使用。
const unusedAttachGrace = 24 * time.Hour

// MarkUnusedAttachments 把"事实上已脱离笔记、但 note_id 还挂着"的附件补标进
// 待清理队列（第二十轮 · P1）。
//
// 【为什么必须有这一步】`attachments.note_id` 只表示"上传时绑定过"，设计 5.2.2
// 的引用判据表已经明确它**不能单独**作为"仍被引用"的依据。用户在正文里删掉一张
// 图之后：行仍挂着 `note_id` ⇒ 不满足 ① 的 `note_id IS NULL`；`orphaned_at` 仍是
// NULL ⇒ 不满足 ③ 的 `orphaned_at < cutoff`。于是它既不进待清理队列、也永不被
// 删除 —— 磁盘只增不减，正是 5.10「避免磁盘只增不减」要消除的状态。
//
// 【判据：只看现行引用】正文 + 封面（与 currentAttachmentRefNote 同一谓词），
// 且**不加 `deleted_at IS NULL`**：回收站笔记仍可恢复，它引用的附件必须算
// "仍被引用"。
//
// 【第二十六轮 · 去掉历史版本闸门】旧写法还要求 `note_versions.attach_refs`
// 里也没有这个 uid。可用户删掉正文里的图之后，保存动作**恰恰会留下一版带该
// 引用的旧快照**（history_dedup_minutes 过期后必然如此）⇒ 这张图永远不满足
// "三处零引用" ⇒ 既不进队列、界面还写"已被笔记引用"。版本引用只该阻止
// **物理删除**（filterOrphanVictims 已保留这类行），不该阻止"已脱离"被看见。
//
// 【为什么不需要游标】标记后 `orphaned_at` 非空，下一轮自然不再入选；单轮取前
// batch 条，攒量大时多轮推进即可，不会卡在同一批"跳过"上。
//
// 【误标的两个安全网】24 h 宽限避开"刚上传还没插进正文"；即使误标也只是进队列
// （30 天内可一键恢复），而真正删除前 filterOrphanVictims 会再复查一次，届时
// 正文已引用就重绑并清标记 —— 不会出现"在用却被删"。
func MarkUnusedAttachments(ctx context.Context, conn *sql.Conn, now string, batch int) (int, error) {
	if batch <= 0 {
		batch = 200
	}
	graceBefore := parseTS(now).Add(-unusedAttachGrace).UTC().Format("2006-01-02T15:04:05Z")
	// P1：先取候选行（不再用 NOT EXISTS 逐行全表扫描），再用一次批量映射
	// 过滤零引用候选。候选顺序仍按 a.id，与旧实现的 LIMIT batch 口径一致：
	// 只是把"SQL 里过滤"改成"内存里过滤"，避免每个候选都扫一遍 notes。
	rows, err := conn.QueryContext(ctx,
		`SELECT a.id, a.uid FROM attachments a
		  WHERE a.orphaned_at IS NULL
		    AND a.kept_at IS NULL
		    AND a.note_id IS NOT NULL
		    AND a.created_at < ?
		  ORDER BY a.id`, graceBefore)
	if err != nil {
		return 0, err
	}
	type unusedCand struct {
		id  int64
		uid string
	}
	var cands []unusedCand
	for rows.Next() {
		var c unusedCand
		if err := rows.Scan(&c.id, &c.uid); err != nil {
			_ = rows.Close()
			return 0, err
		}
		cands = append(cands, c)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return 0, err
	}
	// 必须读完并关闭游标再查 notes / 写：SQLite 单写连接上未结束的读游标会挡住后续写。
	_ = rows.Close()
	if len(cands) == 0 {
		return 0, nil
	}
	uids := make([]string, 0, len(cands))
	for _, c := range cands {
		uids = append(uids, c.uid)
	}
	refs, _, err := collectAttachmentRefs(ctx, conn, uidSetOf(uids), nil)
	if err != nil {
		return 0, err
	}
	marked := 0
	for _, c := range cands {
		if len(refs[c.uid]) > 0 {
			continue
		}
		// 【第二十四轮】系统补标不是"用户确认过的删除"：显式清掉可能残留的
		// force_deleted_at，否则这条系统孤儿会在清理时跳过引用复查。
		if _, err := conn.ExecContext(ctx,
			`UPDATE attachments SET note_id = NULL, orphaned_at = ?, force_deleted_at = NULL
			  WHERE id = ?`, now, c.id); err != nil {
			return 0, err
		}
		marked++
		if marked >= batch {
			break
		}
	}
	return marked, nil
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

// filterOrphanVictims 删行前复查附件是否仍被任何笔记的 content / metadata 引用
// （第十七轮 · A1），以及是否仍被任何**历史版本**引用（第十七轮 A9）。
//
// 谓词与 CountAttachmentRefs 同源：全库、含回收站笔记（回收站可恢复，其引用必须
// 算"仍被引用"）。**现行**正文 / 封面仍被引用的行不删：清掉 orphaned_at 并把
// note_id 重新绑定到引用它的某篇笔记；只有零引用的行才返回给调用方删除。
//
// 版本快照这一条是必须的：`note_versions.content` 是 zlib 压缩的 BLOB，
// 库内的 content 扫描看不到它。用户删掉正文里的图之后点"恢复历史版本"，
// 恢复出来的正文里那张图的 uid 还在，而物理文件已经没了 —— 裂图且不可恢复。
//
// 【第二十六轮 · 现行引用与版本引用分开判】
// 旧写法把两者混成一个 refID，只要历史版本还在用就**重绑 + 清 orphaned_at**：
// 队列里的条目静默消失、磁盘一点没变、附件管理又写回"已被笔记引用"。这既
// 违背用户刚做过的删除，也让 409 文案里"历史版本引用"这件事完全不可见。
// 新口径：现行引用 ⇒ 自愈重绑；仅历史版本引用 ⇒ **保留在待清理队列**（不删、
// 也不重绑），等版本被裁剪后下一轮自然释放；零引用 ⇒ 删。
func filterOrphanVictims(ctx context.Context, conn *sql.Conn, victims []attachRow) ([]attachRow, int, error) {
	if len(victims) == 0 {
		return nil, 0, nil
	}
	// 【第十七轮 · A9】存量版本行（migration 013 之前的）还没有 attach_refs。
	// 此时"历史版本是否引用"无法判断，宁可这一轮不删 —— 附件已经等了 30 天，
	// 再多等一天没有任何损失；反过来误删是不可恢复的。
	if pending, err := versionRefsPending(ctx, conn); err != nil {
		return nil, 0, err
	} else if pending {
		log.Printf("WARN: note_versions.attach_refs 尚未回填完成，本轮跳过附件清理")
		return nil, len(victims), nil
	}
	// P1：一次建立 uid → 现行引用笔记 / 历史版本引用映射，替代逐条
	// currentAttachmentRefNote + versionRefNote 的全表扫描。
	held := 0
	uids := make([]string, 0, len(victims))
	for _, v := range victims {
		uids = append(uids, v.UID)
	}
	refs, version, err := collectAttachmentRefs(ctx, conn, uidSetOf(uids), nil)
	if err != nil {
		return nil, held, err
	}
	var deletable []attachRow
	for _, v := range victims {
		// 【第二十三轮】用户显式删除的行**跳过复查**。
		//
		// 复查（版本 + 正文/封面）是给"可能被误标"的孤儿用的安全网：那些行由
		// 硬删笔记 / 补记产生，判错就等于误删用户的图。但 `force_deleted_at`
		// 非空意味着用户在 409 弹窗里看过"这些位置将显示不出来"并确认 ——
		// 再回头把它救回来，是**静默违背显式意图**：队列里的条目消失，
		// 用户以为删掉了，磁盘却一点没变。
		if v.ForceDeletedAt.Valid {
			deletable = append(deletable, v)
			continue
		}
		if ids := refs[v.UID]; len(ids) > 0 {
			// 现行仍被引用：重绑 + 清脱离标记，避免被定时任务 ① 补记反复标成孤儿。
			// 原 currentAttachmentRefNote 带 LIMIT 1，语义是"任取一篇引用者"。
			if _, e := conn.ExecContext(ctx,
				`UPDATE attachments SET note_id = ?, orphaned_at = NULL,
				        force_deleted_at = NULL WHERE id = ?`, ids[0], v.ID); e != nil {
				return nil, held, e
			}
			continue
		}
		if version[v.UID] {
			// 只剩历史版本在引用：不删、**也不重绑**。重绑会清掉 orphaned_at，
			// 让队列条目静默消失而磁盘没变（第 23 轮 409 文案讲的正是这个坑）。
			// 保留在队列里如实呈现，版本裁剪后下一轮即可释放。
			held++
			continue
		}
		deletable = append(deletable, v)
	}
	return deletable, held, nil
}

// rowQuerier 让同一段"查一行"的逻辑既能跑在事务连接（*sql.Conn）上，
// 也能跑在池（*sql.DB）上 —— 事务内必须用 conn（见 db.WithWriteTx 注释），
// 事务外只能用池，两处判据必须同源，否则又是一份"两处口径"。
type rowQuerier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// versionRefNote 返回仍在**历史版本**里引用该附件的笔记 id（0 表示没有）。
//
// 匹配用 `" uid "`（两端定界）而不是裸 uid：extractAttachRefs 写出的就是这种形态，
// 定界后不会把 uid A 误判成 uid B。
func versionRefNote(ctx context.Context, q rowQuerier, uid string) (int64, error) {
	if uid == "" {
		return 0, nil
	}
	var noteID int64
	err := q.QueryRowContext(ctx,
		`SELECT note_id FROM note_versions WHERE instr(attach_refs, ?) > 0 LIMIT 1`,
		" "+uid+" ").Scan(&noteID)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	return noteID, err
}

// versionRefsPending 判断是否还有未回填 attach_refs 的存量版本行。
func versionRefsPending(ctx context.Context, conn *sql.Conn) (bool, error) {
	var n int
	if err := conn.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM (SELECT 1 FROM note_versions WHERE attach_refs IS NULL LIMIT 1)`).
		Scan(&n); err != nil {
		return false, err
	}
	return n > 0, nil
}

// BackfillVersionAttachRefs 给存量版本行补建附件引用索引（migration 013）。
//
// 迁移只能加列，"解压 BLOB 抽 uid"必须在 Go 侧做，因此放在定时任务里**逐批**进行：
// 每批 batch 行、最多 maxBatches 批、整体不超过 budget，避免把 04:00 的清理窗口
// 拖长。返回本次补建的行数。
//
// 必须在 PruneOrphanAttachments 之前跑：两者同在一个每日任务里，顺序反了会让那一轮
// 清理因为"索引未建好"而空转（见 filterOrphanVictims 的保守分支）。
func BackfillVersionAttachRefs(ctx context.Context, d *sql.DB, batch, maxBatches int, budget time.Duration) (int, error) {
	if batch <= 0 {
		batch = 200
	}
	if maxBatches <= 0 {
		maxBatches = 200
	}
	deadline := time.Now().Add(budget)
	type pendingRow struct {
		id   int64
		blob []byte
	}
	total := 0
	for i := 0; i < maxBatches; i++ {
		if budget > 0 && time.Now().After(deadline) {
			break
		}
		var rows []pendingRow
		rs, err := d.QueryContext(ctx,
			`SELECT id, content FROM note_versions WHERE attach_refs IS NULL LIMIT ?`, batch)
		if err != nil {
			return total, err
		}
		for rs.Next() {
			var r pendingRow
			if err := rs.Scan(&r.id, &r.blob); err != nil {
				_ = rs.Close()
				return total, err
			}
			rows = append(rows, r)
		}
		if err := rs.Err(); err != nil {
			_ = rs.Close()
			return total, err
		}
		_ = rs.Close()
		if len(rows) == 0 {
			break
		}
		// 读完一批再写：不要在同一批里"边读游标边写同一张表"。
		for _, r := range rows {
			// 解压失败（历史坏数据）也要落一个空串，否则这一行会永远卡在
			// NULL 上、让每次清理都走保守分支 —— 那等于孤儿清理永久失效。
			text, derr := decompress(r.blob)
			if derr != nil {
				text = ""
			}
			if _, err := d.ExecContext(ctx,
				`UPDATE note_versions SET attach_refs = ? WHERE id = ?`,
				extractAttachRefs(text), r.id); err != nil {
				return total, err
			}
			total++
		}
	}
	return total, nil
}

// ── 磁盘对账（第十七轮 · A10）────────────────────────────────────────

// SweepResult 是磁盘对账的结果。
type SweepResult struct {
	Deleted int   `json:"deleted"`
	Freed   int64 `json:"freedBytes"`
	// Skipped 是落在宽限期内、本轮暂不处理的文件数（可能是正在上传的半成品）。
	Skipped int `json:"skipped"`
}

// orphanFileGrace 是磁盘对账的宽限期。
//
// 上传是"先写 `<uid>.<ext>.part` → 再 rename → 再 INSERT 行"，中间任何一步崩溃
// 都会留下"盘上有、库里没有"的文件。24 h 足以覆盖任何正常上传，也不会把用户
// 手动放进 uploads 目录的东西立刻删掉。
const orphanFileGrace = 24 * time.Hour

// pathKey 把路径归一成可比较的键（Windows 盘符与路径大小写不敏感）。
func pathKey(p string) string {
	k := filepath.Clean(p)
	if runtime.GOOS == "windows" {
		k = strings.ToLower(k)
	}
	return k
}

// absKey 在 pathKey 之上再把相对路径解析成绝对路径。
//
// 正常路径不会走到这里：`config.Load` 会把 `DATA_DIR` 按可执行文件所在目录解析成
// **绝对路径**（resolvePath），所以本服务自己写库的 `filepath` 一直是绝对的。
// 相对写法的行只来自三种存量来源：早期版本写的库、外部工具/脚本直接改过的行、
// 以及从别处导入的数据。
//
// 为什么不能不处理：这类行与 Walk 出来的绝对路径永远匹配不上，会被当成"库里没有
// 这个文件"。上一轮的修法是"只要有一条库内路径不在 uploads 前缀下就整轮放弃"，
// 挡住了误删，代价是**对账从此永远跳过** —— 盘上的垃圾一个都清不掉，正是 5.10
// 要消除的"磁盘只增不减"，只是从"删错"换成了"不删"。归一成绝对路径后两种写法
// 合流，对账恢复正常；数据目录真的被搬走那种情况（文件确实不在这里）仍由安全阀
// 挡下 —— 那里的路径本来就是绝对的，absKey 不会把它们"救"回来。
func absKey(p string) string {
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	return pathKey(p)
}

/*
RebaseAttachmentPaths 把库内 `attachments.filepath` 重新对齐到**当前** DATA_DIR。
启动时跑一次（见 cmd/server），返回改写的行数。

── 为什么必须有它（第 31 轮 · 迁移事故）────────────────────────────────

`filepath` 列存的是**绝对路径**：上传时由 `filepath.Join(p.DataDir, "uploads", …)`
算出来直接入库。这在同一台机器上没有问题，但换机器 / 换挂载点（`D:\data` →
`/srv/gnote/data`）之后，库里每一条路径都指向**旧机器的位置**：

	· 内容端点 `GetAttachmentFile` 拿这列直接 `os.Open` ⇒ **全部附件 404**
	  （界面表现为"所有图片裂了"，而标题、正文、搜索一切正常，极难判断病因）；
	· 磁盘对账 `SweepOrphanFiles` 的安全阀要求"库内路径全部落在当前 uploads 下"，
	  不一致就整轮放弃 ⇒ 迁移后**清理任务永久跳过**，磁盘只增不减且不报错。

`restore --from` 与"拷走整个数据目录"都是逐字节搬库，不会碰这一列，所以
上面两条在迁移场景里是必然发生的，不是偶发。

── 为什么是"重定位"而不是"改成相对路径" ──────────────────────────────

存相对路径是更彻底的做法，但要把**全部** 15 处消费点（os.Open / os.Remove /
os.Stat / 导出 / 备份复制）都改成 `join(dataDir, …)`，漏一处就是裂图或删错文件，
风险远大于收益。重定位只动这一列的数据，消费侧一行不改，且**幂等**：
路径已经对了就什么都不做。修好之后，磁盘对账的安全阀也会随之恢复。

判定规则（宁可不动，也不猜）：
 1. 路径里必须有 `uploads` 这一段，取**最后一次**出现之后的相对部分；
 2. 相对部分拼到当前 uploads 下**必须真的存在**才改写；
 3. 已经等于目标路径的跳过（幂等）。

任何一条不满足就保持原样 —— 路径是用户数据的定位信息，猜错等于删数据。
*/
func RebaseAttachmentPaths(ctx context.Context, d *sql.DB, dataDir string) (int, error) {
	uploads := filepath.Join(dataDir, "uploads")
	rows, err := d.QueryContext(ctx, `SELECT id, filepath FROM attachments`)
	if err != nil {
		return 0, err
	}
	type pend struct {
		id   int64
		from string
		to   string
	}
	var list []pend
	for rows.Next() {
		var id int64
		var p string
		if err := rows.Scan(&id, &p); err != nil {
			_ = rows.Close()
			return 0, err
		}
		rel, ok := uploadsRelOf(p)
		if !ok {
			continue
		}
		want := filepath.Join(uploads, rel)
		if pathKey(want) == pathKey(p) {
			continue // 已经是当前数据目录下的路径
		}
		if !fileExists(want) {
			continue // 目标位置没有这个文件：不改写，避免把行指向空气
		}
		list = append(list, pend{id: id, from: p, to: want})
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return 0, err
	}
	_ = rows.Close()
	if len(list) == 0 {
		return 0, nil
	}
	n := 0
	err = db.WithWriteTx(ctx, d, func(conn *sql.Conn) error {
		for _, it := range list {
			// 条件里带上原值：期间若被别的写入改过，本行就跳过（不覆盖新事实）。
			if _, err := conn.ExecContext(ctx,
				`UPDATE attachments SET filepath = ? WHERE id = ? AND filepath = ?`,
				it.to, it.id, it.from); err != nil {
				return err
			}
			n++
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return n, nil
}

// uploadsRelOf 取路径里**最后一次** `uploads` 段之后的相对部分。
//
// 用"路径段"判断而不是子串：`D:\data\my-uploads\x.png` 里的 `my-uploads` 不是
// 那个 uploads 目录，按子串判会把它当成上传根，进而算出错误的相对路径。
func uploadsRelOf(p string) (string, bool) {
	segs := strings.Split(filepath.ToSlash(p), "/")
	idx := -1
	for i, s := range segs {
		if strings.EqualFold(s, "uploads") {
			idx = i
		}
	}
	if idx < 0 || idx == len(segs)-1 {
		return "", false
	}
	return filepath.Join(segs[idx+1:]...), true
}

// SweepOrphanFiles 把 uploads/ 下"库里没有任何行指向它"的物理文件删掉（A10）。
//
// 为什么需要：库内删行有 removeIfUnreferenced 兜底（失败还会把行补回），但反过来
// "盘上有文件、库里没有行"没有任何任务会扫到 —— 上传中途崩溃、进程被强杀、
// 早期实现的遗留都会造成永久磁盘垃圾，用户看到的是"占用越来越大，附件列表里却
// 找不到对应项"。5.10 的"避免磁盘只增不减"正是这条要求。
//
// 三条安全阀（缺一条都可能误删真实附件）：
//  1. **路径基线校验**：库里应该全部是「当前 DATA_DIR/uploads 之下」的路径。只要
//     有一条不在（数据目录被搬走、换过机器），直接放弃本轮 —— 否则旧根路径的行
//     与本次 Walk 的路径匹配不上，会把全部文件当成孤儿删光。比较前先用 absKey
//     归一，免得"同一批文件、两种写法"把安全阀变成永久拦截（对账永远不跑）。
//  2. **24 h 宽限期**：避免与正在进行的上传竞争（.part 与刚 rename 的文件）。
//  3. **删除失败不中断**：单个文件删不掉只记日志，不影响其余；错误不冒泡成
//     任务失败（下一轮会重试）。
func SweepOrphanFiles(ctx context.Context, d *sql.DB, dataDir string) (*SweepResult, error) {
	res := &SweepResult{}
	uploads := filepath.Join(dataDir, "uploads")
	if st, err := os.Stat(uploads); err != nil || !st.IsDir() {
		return res, nil // 还没有任何附件
	}
	rows, err := d.QueryContext(ctx, `SELECT DISTINCT filepath FROM attachments`)
	if err != nil {
		return res, err
	}
	known := make(map[string]struct{}, 256)
	uploadsKey := absKey(uploads)
	under := 0
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			_ = rows.Close()
			return res, err
		}
		k := absKey(p)
		known[k] = struct{}{}
		if strings.HasPrefix(k, uploadsKey+string(os.PathSeparator)) {
			under++
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return res, err
	}
	_ = rows.Close()
	if len(known) > 0 && under < len(known) {
		// 安全阀 1：**只要有一条**库内路径不在本次扫描的 uploads 之下，就整轮放弃。
		//
		// 为什么是"全部都在"而不是"至少一条在"：真正会触发这个分支的是**数据目录
		// 被搬走 / 换机器**——库里存的是上一次写库时的绝对根路径，与本次扫描的
		// uploads 完全是两棵树。按"至少一条在"放行时，那些旧根路径的行与 Walk
		// 出来的新路径匹配不上，会被当成"库里没有这个文件"**误删** —— 而它们
		// 正被笔记引用。宁可这一轮什么都不删，也不能靠猜路径去删用户的图。
		//
		// 形态上的"同一批文件、两种写法"（相对 vs 绝对）不归这里管：那由 absKey
		// 归一 —— 否则混合形态会让安全阀**每轮都拦下**，对账永远不执行。
		return res, fmt.Errorf("磁盘对账已跳过：库内附件路径与当前数据目录 %s 的基线不一致（数据目录是否被移动 / 换过机器？）", uploads)
	}
	walkErr := filepath.Walk(uploads, func(path string, info os.FileInfo, err error) error {
		if err != nil || info == nil || info.IsDir() || !info.Mode().IsRegular() {
			return nil
		}
		if _, ok := known[absKey(path)]; ok {
			return nil
		}
		if time.Since(info.ModTime()) < orphanFileGrace {
			res.Skipped++
			return nil
		}
		size := info.Size()
		if rerr := os.Remove(path); rerr != nil {
			log.Printf("WARN: 清理孤儿文件失败 %s: %v", path, rerr)
			return nil
		}
		res.Deleted++
		res.Freed += size
		return nil
	})
	if walkErr != nil {
		return res, walkErr
	}
	return res, nil
}

// reinsertOrphanAttachment 物理删除失败时把刚删掉的行原样补回（第十七轮 · A4）。
//
// 保留原 orphaned_at（不重置脱离时间，符合 R6），下一轮 GC 会按原起点重试，
// 不会出现"库里无行、盘上有文件"这种没有任何对账任务会再扫到的永久垃圾。
func reinsertOrphanAttachment(ctx context.Context, d *sql.DB, v attachRow) error {
	_, err := d.ExecContext(ctx,
		`INSERT INTO attachments(uid, note_id, filename, filepath, mime_type,
		                         size, sha256, created_at, orphaned_at, force_deleted_at)
		 VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		v.UID, v.NoteID, v.Filename, v.Filepath, v.Mime, v.Size, v.Sha,
		v.CreatedAt, v.OrphanedAt, v.ForceDeletedAt)
	return err
}
