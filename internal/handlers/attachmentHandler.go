package handlers

import (
	"database/sql"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"

	"github.com/gin-gonic/gin"

	"notes/internal/apierr"
	"notes/internal/services"
	"notes/internal/util"
)

// uploadSlots 是上传并发上限（5.10.3：默认 3，与前端队列一致）。
//
// 超过上限的第 4 个起**排队等待**（chan 阻塞），不返回 429：上传是用户显式
// 发起的操作，排队比报错更符合预期。
var uploadSlots = make(chan struct{}, 3)

// AttachmentHandler 是 5.10 / 6.5 的附件端点。
//
// 它比其它 handler 多一个 dataDir：附件的物理文件落在 {DATA_DIR}/uploads 下，
// 而 services 层不持有配置（配置只在 cmd/server 与 routes 里装配）。
type AttachmentHandler struct {
	db      *sql.DB
	dataDir string
}

// NewAttachmentHandler 构造处理器。
func NewAttachmentHandler(d *sql.DB, dataDir string) *AttachmentHandler {
	return &AttachmentHandler{db: d, dataDir: dataDir}
}

// Upload 是 POST /api/attachments（multipart 流式落盘）。
//
// **`noteUid` 走 query 而不是 form 字段**：multipart 是单向流，`noteUid` 字段
// 若排在文件段之后，流式读取时根本还没读到它 —— 用 query 可保证顺序无关。
//
// 一次请求只接受一个文件段：出现第二个时返回 400，而不是静默丢弃（静默丢弃
// 会让前端以为两张图都传成功了，实际只落了一盘）。
func (h *AttachmentHandler) Upload(c *gin.Context) {
	noteUID := c.Query("noteUid")
	if noteUID == "" {
		WriteError(c, apierr.New(apierr.InvalidArgument, "缺少 noteUid"))
		return
	}
	mr, err := c.Request.MultipartReader()
	if err != nil {
		WriteError(c, apierr.New(apierr.InvalidArgument, "请求必须是 multipart/form-data"))
		return
	}

	uploadSlots <- struct{}{}
	defer func() { <-uploadSlots }()

	now := services.NowISO()
	var (
		out     *services.Attachment
		gotFile bool
	)
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			WriteError(c, apierr.New(apierr.InvalidArgument, "解析 multipart 失败"))
			return
		}
		if part.FormName() != "file" {
			// 非文件段（客户端若仍用 form 字段传 noteUid，这里兜底收集）。
			if part.FormName() == "noteUid" && noteUID == "" {
				b, _ := io.ReadAll(io.LimitReader(part, 128))
				noteUID = string(b)
			}
			_ = part.Close()
			continue
		}
		if gotFile {
			_ = part.Close()
			WriteError(c, apierr.New(apierr.InvalidArgument, "每次请求只能上传一个文件"))
			return
		}
		gotFile = true
		a, err := services.Upload(c.Request.Context(), h.db, services.UploadParams{
			DataDir:  h.dataDir,
			NoteUID:  noteUID,
			Filename: part.FileName(),
			Src:      part,
			SizeHint: c.Request.ContentLength,
			Now:      now,
		})
		_ = part.Close()
		if err != nil {
			WriteError(c, err)
			return
		}
		out = a
	}
	if out == nil {
		WriteError(c, apierr.New(apierr.InvalidArgument, "缺少文件字段 file"))
		return
	}
	WriteCreated(c, out)
}

// List 是 GET /api/attachments（游标分页，6.5）。
func (h *AttachmentHandler) List(c *gin.Context) {
	limit, ae := services.ParseLimit(c.Query("limit"))
	if ae != nil {
		WriteError(c, ae)
		return
	}
	p := services.ListAttachmentsParams{
		Cursor: c.Query("cursor"),
		Limit:  limit,
		// `noteUid` = 上传时绑定过哪篇（来源）；`referencedBy` = 本篇正文 / 封面
		// 真的在用它（引用）。两者**不可互换**：属性面板与预览区要的是后者。
		NoteUID:      c.Query("noteUid"),
		ReferencedBy: c.Query("referencedBy"),
	}
	switch c.Query("orphaned") {
	case "true":
		t := true
		p.Orphaned = &t
	case "false":
		f := false
		p.Orphaned = &f
	case "":
		// 不传 = 全部
	default:
		WriteError(c, apierr.New(apierr.InvalidArgument, "orphaned 只能是 true 或 false"))
		return
	}
	items, cursor, err := services.ListAttachments(c.Request.Context(), h.db, p)
	if err != nil {
		WriteError(c, err)
		return
	}
	c.JSON(http.StatusOK, apierr.NewListBody(items, cursor))
}

// Content 是 GET /api/attachments/:uid/content（鉴权后返回，支持 Range / download）。
//
// 核心约束（第 10 章）：**不暴露静态目录**，所有附件经此端点鉴权后返回。
// 该端点挂在 Auth 中间件之下，故未登录直接请求会得到 401。
func (h *AttachmentHandler) Content(c *gin.Context) {
	a, path, err := services.GetAttachmentFile(c.Request.Context(), h.db, c.Param("uid"))
	if err != nil {
		WriteError(c, err)
		return
	}
	f, err := os.Open(path)
	if err != nil {
		// 库里有行但磁盘文件没了：属数据不一致，如实报 404 而不是 500，
		// 让前端能给出"附件已丢失"的明确提示。
		WriteError(c, apierr.New(apierr.NotFound, "附件文件已丢失"))
		return
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		WriteError(c, apierr.New(apierr.NotFound, "附件文件已丢失"))
		return
	}

	// text/plain 强制 attachment（5.10.1）：内联渲染纯文本会被当作 HTML 的同源
	// 上下文解析，是存储型 XSS 的温床。
	kind := "inline"
	if a.MimeType == "text/plain" || c.Query("download") == "1" {
		kind = "attachment"
	}
	w := c.Writer
	w.Header().Set("Content-Type", a.MimeType)
	w.Header().Set("Content-Disposition", util.ContentDisposition(kind, a.Filename))
	// 不让浏览器按内容再嗅探一次（否则 text/plain 可能被判定成 HTML）
	w.Header().Set("X-Content-Type-Options", "nosniff")
	// 附件按 uid 命名、内容不可变，可安全缓存；用 private 避免被共享缓存留存。
	w.Header().Set("Cache-Control", "private, max-age=3600")
	// ServeContent 负责 Range（206 + Content-Range）、If-Modified-Since 与 HEAD。
	http.ServeContent(w, c.Request, a.Filename, st.ModTime(), f)
}

// Stats 是 GET /api/attachments/stats（第七十三轮）。
//
// 列表端点是游标分页的，前端拿不到"全库一共多少附件、一共多大"；附件页头部
// 原来用已加载页求和，数字**必然偏小**（300 个附件显示成"共 200 个"）。这个
// 端点把计数与体积做成全量聚合，与孤儿队列的 count/totalBytes 同一口径。
func (h *AttachmentHandler) Stats(c *gin.Context) {
	st, err := services.GetAttachmentStats(c.Request.Context(), h.db)
	if err != nil {
		WriteError(c, err)
		return
	}
	WriteData(c, st)
}

// Delete 是 DELETE /api/attachments/:uid → 标记待清理（不删物理文件）。
//
// 仍绑定笔记的附件**不禁止删除**（5.10：用户可能确实要回收空间），但必须让用户
// **知情**。第七十三轮补上服务端判定：
//
//	默认：附件仍被 N 篇笔记的正文 / 封面引用 → 409 ATTACHMENT_IN_USE，
//	      前端据此弹二次确认（"这些位置会显示不出来"）；
//	?force=1：确认过了，照旧标记待清理。
//
// 为什么判定放在服务端而不是前端：前端只知道"noteUid 非空"（= 上传时绑定过），
// 并不知道**正文里是否还写着这段 URL**、也不知道有没有别的笔记拿它当封面。
// 只看 noteUid 会把"上传了但没插进正文"的图也拦下来（误报），而漏掉"正文还在
// 引用、但 note_id 已被标为空"的真冲突。与 RemoveNoteCover 用的是同一个谓词
// （`instr(content, uid)`），两处不能各写一套。
func (h *AttachmentHandler) Delete(c *gin.Context) {
	uid := c.Param("uid")
	force := c.Query("force") == "1" || c.Query("force") == "true"
	if !force {
		refs, err := services.CountAttachmentRefs(c.Request.Context(), h.db, uid)
		if err != nil {
			WriteError(c, err)
			return
		}
		if refs.Total() > 0 {
			WriteError(c, apierr.New(apierr.AttachmentInUse, inUseMessage(refs)))
			return
		}
	}
	// 【第二十四轮】只有 `?force=1`（用户看过 409 文案后确认）才签发
	// "清理时跳过引用复查"的许可证。零引用时的普通删除同样是用户点的按钮，
	// 但没有冲突确认，保留复查安全网：万一 30 天内引用以导入 / 合并的方式
	// 重新出现，复查仍能把这张图救回来（零引用时复查不影响正常清理）。
	mark := services.MarkOrphan
	if force {
		mark = services.MarkOrphanForced
	}
	if err := mark(c.Request.Context(), h.db, uid, services.NowISO()); err != nil {
		WriteError(c, err)
		return
	}
	WriteNoContent(c)
}

// inUseMessage 把引用处数写成**用户能判断后果**的一句话。
//
// 分处数而不是合并成"被引用 N 处"：正文引用意味着"打开笔记会看到裂图"，
// 封面引用意味着"卡片封面变成空白"，历史版本引用意味着"恢复旧版本时会裂图"
// —— 三种后果不同，用户要据此决定删不删。
//
// 【第二十三轮】补上"历史版本"：清理阶段会按版本引用保留附件，若 409 不提它，
// 用户删完会发现队列里那条凭空消失（还没真删），既看不懂也删不掉。
func inUseMessage(r services.AttachmentRefs) string {
	var where []string
	if r.Notes > 0 {
		where = append(where, fmt.Sprintf("%d 篇笔记的正文引用", r.Notes))
	}
	if r.Covers > 0 {
		where = append(where, fmt.Sprintf("%d 处封面引用", r.Covers))
	}
	if r.Versions > 0 {
		where = append(where, fmt.Sprintf("%d 篇笔记的历史版本引用", r.Versions))
	}
	return fmt.Sprintf("该附件仍被 %s；删除后这些位置将显示不出来（30 天内可从待清理队列恢复）",
		strings.Join(where, "、"))
}

// Restore 是 POST /api/attachments/:uid/restore（5.2.2 一键恢复关联）。
func (h *AttachmentHandler) Restore(c *gin.Context) {
	var req struct {
		NoteUID string `json:"noteUid"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		WriteError(c, apierr.New(apierr.InvalidArgument, "请求体格式错误"))
		return
	}
	if req.NoteUID == "" {
		WriteError(c, apierr.New(apierr.InvalidArgument, "缺少 noteUid"))
		return
	}
	a, err := services.RestoreAttachment(c.Request.Context(), h.db, c.Param("uid"), req.NoteUID, services.NowISO())
	if err != nil {
		WriteError(c, err)
		return
	}
	WriteData(c, a)
}

// ListOrphans 是 GET /api/attachments/orphans（待清理队列，设置页可见）。
//
// 【审查修正 M2.8-R2】接受 `limit`（默认 50，≤ 200，与 3.3 一致）。
// `items` 受它截断，`count` / `totalBytes` 始终是**全量**聚合。
func (h *AttachmentHandler) ListOrphans(c *gin.Context) {
	limit, ae := services.ParseLimit(c.Query("limit"))
	if ae != nil {
		WriteError(c, ae)
		return
	}
	q, err := services.ListOrphans(c.Request.Context(), h.db, limit)
	if err != nil {
		WriteError(c, err)
		return
	}
	WriteData(c, q)
}

// PurgeOrphans 是 DELETE /api/attachments/orphans（立即清理）。
//
// 返回的是**实际结果**而非固定值：deleted / freedBytes 来自真实的删除动作，
// 便于前端显示"已释放 X MB"。
//
// 【第二十七轮】`skipped` 必须透传：`filterOrphanVictims` 会把「现行零引用、
// 但历史版本仍引用」的行保留在待清理队列，前端靠 `r.skipped` 才能说出
// "N 个仍被历史版本引用，已保留在待清理队列"。此前这里手工拼 map 只写了
// deleted / freedBytes，service 与 UI 都改了、HTTP 层却截断 —— 单测与静态
// 判据全绿，用户点「立即清理」看到的仍是"已清理 0 个"且条目莫名其妙还在。
// 响应契约与 PurgeResult 保持同源，别再手写第二份字段清单。
func (h *AttachmentHandler) PurgeOrphans(c *gin.Context) {
	res, err := services.PurgeOrphans(c.Request.Context(), h.db)
	if err != nil {
		WriteError(c, err)
		return
	}
	WriteData(c, res)
}
