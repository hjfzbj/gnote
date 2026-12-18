package handlers

import (
	"context"
	"database/sql"
	"os"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"notes/internal/apierr"
	"notes/internal/services"
	"notes/internal/util"
)

// ExportHandler 是 5.11 的导出端点。
type ExportHandler struct {
	db      *sql.DB
	dataDir string
}

// NewExportHandler 构造导出 handler。
func NewExportHandler(d *sql.DB, dataDir string) *ExportHandler {
	return &ExportHandler{db: d, dataDir: dataDir}
}

// resolveEmbeddableImage 决定单篇 DOCX / PDF 导出时是否嵌入一张附件图（D6）。
//
// 入口按**服务端登记的 MIME** 收窄到下层真能嵌入的三种：PNG / JPEG / GIF。
// webp / avif / pdf / txt 本来就会走 docxBuilder / pdfDoc 的降级文案，
// 放行只会白读一次文件。`attachments.mime_type` 是上传时 `util.SniffMIME`
// 的判定结果（不是客户端声称值），与落盘扩展名天然一致。
//
// 查询不到或文件缺失统一返回 ("", false)，由下层既有降级文案兜底：
// 不丢正文、不返回 500。两处导出共用本函数，避免 DOCX / PDF 口径分裂。
func (h *ExportHandler) resolveEmbeddableImage(ctx context.Context, url string) (string, bool) {
	aid := services.AttachmentUIDFromURL(url)
	if aid == "" {
		return "", false
	}
	var path string
	if err := h.db.QueryRowContext(ctx,
		`SELECT filepath FROM attachments
		  WHERE uid = ? AND mime_type IN ('image/png','image/jpeg','image/gif')`,
		aid).Scan(&path); err != nil {
		return "", false
	}
	if _, err := os.Stat(path); err != nil {
		return "", false
	}
	return path, true
}

// Export 是 GET /api/export?scope=&id=&mode=（6.5）。
//
// **同步流式**：不落临时文件、无 jobId、无进度（3.3）。导出是只读操作，
// 不持写锁、不阻塞编辑。
func (h *ExportHandler) Export(c *gin.Context) {
	scope, ae := services.ParseExportScope(c.Query("scope"))
	if ae != nil {
		WriteError(c, ae)
		return
	}
	mode, ae := services.ParseExportMode(c.Query("mode"))
	if ae != nil {
		WriteError(c, ae)
		return
	}
	var id int64
	var ids []int64
	var folderIDs []int64
	if scope == "ids" {
		// 【第四十三轮】多选批量：`GET /api/export?scope=ids&ids=1,2,3`。
		// 列表页的「选择 → 导出所选」与导出页的"手选笔记"都走这条。
		v, ae := services.ParseExportIDs(c.Query("ids"))
		if ae != nil {
			WriteError(c, ae)
			return
		}
		ids = v
	} else if scope == "folders" {
		// 多文件夹批量：`scope=folders&folderIds=1,2`（各自递归子文件夹）。
		v, ae := services.ParseExportFolderIDs(c.Query("folderIds"))
		if ae != nil {
			WriteError(c, ae)
			return
		}
		folderIDs = v
	} else if scope != "all" && scope != "inbox" && scope != "archived" &&
		scope != "favorite" && scope != "daily" {
		raw := c.Query("id")
		if raw == "" {
			WriteError(c, apierr.New(apierr.InvalidArgument, "scope="+scope+" 时必须提供 id"))
			return
		}
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v <= 0 {
			WriteError(c, apierr.New(apierr.InvalidArgument, "id 必须是正整数"))
			return
		}
		id = v
	}

	// **先解析范围再设响应头**：HTTP 一旦开始写 body，状态码就无法再改，
	// 之后才发现"范围不存在 / 超过 50000 篇"就只能返回一个截断的坏压缩包。
	var resolved []int64
	var err error
	switch scope {
	case "ids":
		resolved, err = services.ResolveExportNotesByIDs(c.Request.Context(), h.db, ids)
	case "folders":
		resolved, err = services.ResolveExportFolders(c.Request.Context(), h.db, folderIDs)
	default:
		resolved, err = services.ResolveExportNotes(c.Request.Context(), h.db, scope, id)
	}
	if err != nil {
		WriteError(c, err)
		return
	}
	if (scope == "ids" || scope == "folders") && len(resolved) == 0 {
		// 选中的东西全没了 / 全空：说清楚，而不是给一个 0 字节的包。
		WriteError(c, apierr.New(apierr.NotFound, "所选范围内没有可导出的笔记"))
		return
	}
	if len(resolved) > services.MaxExportNotes {
		WriteError(c, apierr.New(apierr.InvalidArgument,
			"单次导出篇数超过上限，请按文件夹分批"))
		return
	}

	// 文件名用**用户时区**的日期（与 5.8.1、5.12 的备份命名同源）。
	name := "notes-export-" + time.Now().Format("20060102") + ".zip"
	/*
	 * 【第四十五轮】两条路由的头**刻意不同**。
	 *
	 * 迅雷的"高级集成"在系统网络层拦截下载：实测同一台机器上，
	 * `GET /api/exports/download` 返回 404 JSON 时**照常放行**，返回 200 + ZIP
	 * 时**直接改成 204 空响应**（`statusText` 写成
	 * `Intercepted by the Xunlei Advanced Integration`）。也就是说它认的不是
	 * 路径，是**响应长得像不像一个下载**：`Content-Type: application/zip` +
	 * `Content-Disposition: attachment` 就是它要的信号。
	 *
	 * 于是：
	 *   · `/api/export`（方案书 6.5 的契约，给脚本 / 第三方用）保持标准头不变；
	 *   · `/api/exports/download`（**浏览器唯一使用**的那条）不声明自己是下载：
	 *     私有 MIME + 不发 `Content-Disposition`。文件名由前端 `a.download`
	 *     给定（`notes-export-YYYYMMDD.zip`），存储结果完全一样，
	 *     但下载器没有可下手的地方。
	 *
	 * 这不是"为了绕拦截器而牺牲正确性"：HTTP 上导出包的 MIME 本来就该是
	 * `application/zip`，但把它写在**浏览器不读的那条路由**上，对脚本用户
	 * 没有任何损失，对浏览器用户则是"能下下来"与"下不下来"的区别。
	 */
	if c.FullPath() == "/api/exports/download" {
		c.Header("Content-Type", "application/vnd.gnote.export")
	} else {
		c.Header("Content-Type", "application/zip")
		c.Header("Content-Disposition", util.ContentDisposition("attachment", name))
	}
	c.Header("Cache-Control", "no-store")

	if _, err := services.WriteExportIDs(c.Request.Context(), h.db, c.Writer,
		services.ExportParams{Scope: scope, ID: id, IDs: ids, Mode: mode, DataDir: h.dataDir}, resolved); err != nil { // 头已发出，无法再改状态码：只能记日志。这正是上面"先解析再设头"的原因。
		// c.Error 的返回值是它自己的 *gin.Error，丢弃它是 gin 的惯用法，
		// 但 errcheck 要求显式丢弃，写成 `_ =` 表明"我知道它有返回值"。
		_ = c.Error(err)
	}
}

// docxContentType 是 .docx 的标准 MIME。
const docxContentType = "application/vnd.openxmlformats-officedocument.wordprocessingml.document"

// NoteDOCX 是 GET /api/notes/:uid/export/docx?toc=0|1。
//
// 与 `/api/export`（整包 ZIP）刻意分开：
//   - 作用域不同：这里是**单篇**、给人读的文档，那里是整库迁移用的归档包；
//   - 体积不同：单篇几百 KB，直接一次写完即可，不需要流式；
//   - 失败语义不同：整包导出一旦开始写就不能改状态码，而单篇可以先构建好
//     字节再一次性 `c.Data` —— 出错时能老老实实返回 404 / 500 JSON。
//
// 路径第一段是 `notes` 不是 `export`，故不会撞上迅雷那条"GET + 首段 export"
// 的拦截规则（见 router.go 里 /api/exports/download 的注释）。
func (h *ExportHandler) NoteDOCX(c *gin.Context) {
	ctx := c.Request.Context()
	uid := c.Param("uid")
	n, err := services.GetNote(ctx, h.db, uid)
	if err != nil {
		WriteError(c, err)
		return
	}

	tags := make([]string, 0, len(n.Tags))
	for _, t := range n.Tags {
		tags = append(tags, t.Name)
	}

	data, err := services.BuildNoteDOCX(services.DocxNote{
		Title:     n.Title,
		Content:   n.Content,
		CreatedAt: n.CreatedAt,
		UpdatedAt: n.UpdatedAt,
		Folder:    services.FolderPathOf(ctx, h.db, n.FolderID),
		Tags:      tags,
	}, services.DocxOptions{
		// 默认带大纲：用户口径是"导出时同时导出大纲"，默认不给等于没做。
		// `?toc=0` 可关掉（有些用户只想拿一份干净正文）。
		IncludeTOC: c.Query("toc") != "0",
		ResolveImage: func(url string) (string, bool) {
			return h.resolveEmbeddableImage(ctx, url)
		},
	})
	if err != nil {
		WriteError(c, apierr.New(apierr.Internal, "生成 Word 失败："+err.Error()))
		return
	}

	name := services.SafeExportFileName(n.Title) + ".docx"
	c.Header("Content-Type", docxContentType)
	c.Header("Content-Disposition", util.ContentDisposition("attachment", name))
	c.Header("Cache-Control", "no-store")
	c.Data(200, docxContentType, data)
}

// pdfContentType 是 PDF 的 MIME。
const pdfContentType = "application/pdf"

// NotePDF 是 GET /api/notes/:uid/export/pdf。
//
// 【第六十五轮】新增端点。上一版"导出 PDF"是打开打印页再 `window.print()`：
// 产物由用户在打印对话框里另存，版式取决于他当时的选择，服务端也无法批量导。
// 现在由服务端排版成真 PDF（矢量文字、可选中、可搜索、带页码与页眉），
// 前端拿到的就是一个文件 —— 与 Word 导出同一条链路（fetch → Blob → `<a download>`）。
//
// 失败分两类，语义不同：
//   - 宿主没有中文字体 → `pdfFontMissingError`，返回 500 但 message 里带
//     "怎么办"（放字体到 DATA_DIR/fonts 或用 GNOTE_PDF_FONT 指定）。这不是
//     "这篇笔记有问题"，而是部署缺一件东西，用户照提示做一次即可；
//   - 其余 → 普通 500（渲染失败）。
func (h *ExportHandler) NotePDF(c *gin.Context) {
	ctx := c.Request.Context()
	uid := c.Param("uid")
	n, err := services.GetNote(ctx, h.db, uid)
	if err != nil {
		WriteError(c, err)
		return
	}

	tags := make([]string, 0, len(n.Tags))
	for _, t := range n.Tags {
		tags = append(tags, t.Name)
	}

	data, err := services.BuildNotePDF(services.DocxNote{
		Title:     n.Title,
		Content:   n.Content,
		CreatedAt: n.CreatedAt,
		UpdatedAt: n.UpdatedAt,
		Folder:    services.FolderPathOf(ctx, h.db, n.FolderID),
		Tags:      tags,
	}, services.PdfOptions{
		DataDir: h.dataDir,
		ResolveImage: func(url string) (string, bool) {
			return h.resolveEmbeddableImage(ctx, url)
		},
	})
	if err != nil {
		// 字体缺失的 message 已经是"给用户看的句子"（含解决步骤），原样透出。
		WriteError(c, apierr.New(apierr.Internal, err.Error()))
		return
	}

	name := services.SafeExportFileName(n.Title) + ".pdf"
	c.Header("Content-Type", pdfContentType)
	c.Header("Content-Disposition", util.ContentDisposition("attachment", name))
	c.Header("Cache-Control", "no-store")
	c.Data(200, pdfContentType, data)
}
