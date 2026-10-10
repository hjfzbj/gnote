package handlers

// 6.4 搜索端点（GET /api/search）。

import (
	"database/sql"
	"strconv"

	"github.com/gin-gonic/gin"

	"notes/internal/apierr"
	"notes/internal/services"
)

// SearchHandler 是搜索与图谱端点。
type SearchHandler struct {
	db *sql.DB
}

// NewSearchHandler 构造处理器。
func NewSearchHandler(d *sql.DB) *SearchHandler { return &SearchHandler{db: d} }

// Search 是 GET /api/search。
//
// 响应是 6.4 的**专用契约** `{ data, total, hasMore }`，**没有 cursor** ——
// 搜索是 3.3 中唯一走 LIMIT/OFFSET 的端点（BM25 无单调游标）。
func (h *SearchHandler) Search(c *gin.Context) {
	scope := c.DefaultQuery("scope", "full")
	if scope != "full" && scope != "title" {
		WriteError(c, apierr.New(apierr.InvalidArgument, "scope 必须是 full 或 title"))
		return
	}
	limit, ae := services.ParseLimit(c.Query("limit"))
	if ae != nil {
		WriteError(c, ae)
		return
	}
	offset := 0
	if v := c.Query("offset"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			WriteError(c, apierr.New(apierr.InvalidArgument, "offset 必须是非负整数"))
			return
		}
		offset = n
	}
	p := services.SearchParams{
		Q: c.Query("q"), Scope: scope, Offset: offset, Limit: limit,
	}
	if v := c.Query("folderId"); v != "" {
		id, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			WriteError(c, apierr.New(apierr.InvalidArgument, "folderId 必须是整数"))
			return
		}
		p.FolderID = &id
	}
	if v := c.Query("tagId"); v != "" {
		id, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			WriteError(c, apierr.New(apierr.InvalidArgument, "tagId 必须是整数"))
			return
		}
		p.TagID = &id
	}
	res, err := services.Search(c.Request.Context(), h.db, p)
	if err != nil {
		WriteError(c, err)
		return
	}
	c.JSON(200, res)
}
