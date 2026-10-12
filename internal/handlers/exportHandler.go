package handlers

import (
	"database/sql"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"notes/internal/apierr"
	"notes/internal/services"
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
	if scope != "all" {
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
	ids, err := services.ResolveExportNotes(c.Request.Context(), h.db, scope, id)
	if err != nil {
		WriteError(c, err)
		return
	}
	if len(ids) > services.MaxExportNotes {
		WriteError(c, apierr.New(apierr.InvalidArgument,
			"单次导出篇数超过上限，请按文件夹分批"))
		return
	}

	// 文件名用**用户时区**的日期（与 5.8.1、5.12 的备份命名同源）。
	name := "notes-export-" + time.Now().Format("20060102") + ".zip"
	c.Header("Content-Type", "application/zip")
	c.Header("Content-Disposition", `attachment; filename="`+name+`"`)
	c.Header("Cache-Control", "no-store")

	if _, err := services.WriteExportIDs(c.Request.Context(), h.db, c.Writer,
		services.ExportParams{Scope: scope, ID: id, Mode: mode, DataDir: h.dataDir}, ids); err != nil {
		// 头已发出，无法再改状态码：只能记日志。这正是上面"先解析再设头"的原因。
		// c.Error 的返回值是它自己的 *gin.Error，丢弃它是 gin 的惯用法，
		// 但 errcheck 要求显式丢弃，写成 `_ =` 表明"我知道它有返回值"。
		_ = c.Error(err)
	}
}
