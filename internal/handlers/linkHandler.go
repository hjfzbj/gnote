package handlers

// 5.5 / 5.6 的链接、提及与图谱端点（6.4）。

import (
	"database/sql"
	"strconv"

	"github.com/gin-gonic/gin"

	"notes/internal/apierr"
	"notes/internal/services"
)

// LinkHandler 是链接 / 提及 / 图谱端点。
type LinkHandler struct {
	db *sql.DB
}

// NewLinkHandler 构造处理器。
func NewLinkHandler(d *sql.DB) *LinkHandler { return &LinkHandler{db: d} }

// Backlinks 是 GET /api/notes/:uid/backlinks（含上下文行 ±1 行）。
func (h *LinkHandler) Backlinks(c *gin.Context) {
	items, err := services.Backlinks(c.Request.Context(), h.db, c.Param("uid"))
	if err != nil {
		WriteError(c, err)
		return
	}
	WriteData(c, items)
}

// OutgoingLinks 是 GET /api/notes/:uid/outgoing-links（出链 + 悬空链接，区分展示）。
func (h *LinkHandler) OutgoingLinks(c *gin.Context) {
	items, err := services.OutgoingLinks(c.Request.Context(), h.db, c.Param("uid"))
	if err != nil {
		WriteError(c, err)
		return
	}
	WriteData(c, items)
}

// Mentions 是 GET /api/notes/:uid/mentions（未链接提及，双向）。
func (h *LinkHandler) Mentions(c *gin.Context) {
	res, err := services.Mentions(c.Request.Context(), h.db, c.Param("uid"))
	if err != nil {
		WriteError(c, err)
		return
	}
	WriteData(c, res)
}

// Graph 是 GET /api/graph?center=&depth=&limit=&mode=。
func (h *LinkHandler) Graph(c *gin.Context) {
	depth := 2
	if v := c.Query("depth"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			WriteError(c, apierr.New(apierr.InvalidArgument, "depth 必须是整数"))
			return
		}
		depth = n
	}
	limit := services.GraphMaxNodes
	if v := c.Query("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			WriteError(c, apierr.New(apierr.InvalidArgument, "limit 必须是正整数"))
			return
		}
		limit = n
	}
	res, err := services.Graph(c.Request.Context(), h.db, c.Query("center"),
		depth, limit, c.Query("mode") == "all")
	if err != nil {
		WriteError(c, err)
		return
	}
	WriteData(c, res)
}
