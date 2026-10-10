package handlers

import (
	"database/sql"
	"net/http"

	"github.com/gin-gonic/gin"

	"notes/internal/apierr"
	"notes/internal/services"
)

// TagHandler 是 5.15.2 的标签端点。
type TagHandler struct {
	db *sql.DB
}

// NewTagHandler 构造处理器。
func NewTagHandler(d *sql.DB) *TagHandler { return &TagHandler{db: d} }

// List 是 GET /api/tags（含 noteCount，支持 ?q= 前缀补全 ≤ 20 条）。
func (h *TagHandler) List(c *gin.Context) {
	tags, err := services.ListTags(c.Request.Context(), h.db, c.Query("q"))
	if err != nil {
		WriteError(c, err)
		return
	}
	c.JSON(http.StatusOK, apierr.NewListBody(tags, nil))
}

// Create 是 POST /api/tags。name 有 UNIQUE 约束，冲突返回 409。
func (h *TagHandler) Create(c *gin.Context) {
	var req struct {
		Name  string `json:"name"`
		Color string `json:"color"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		WriteError(c, apierr.New(apierr.InvalidArgument, "请求体格式错误"))
		return
	}
	t, err := services.CreateTag(c.Request.Context(), h.db, req.Name, req.Color, services.NowISO())
	if err != nil {
		WriteError(c, err)
		return
	}
	WriteCreated(c, t)
}

// Update 是 PUT /api/tags/:id（改名 / 改色）。
func (h *TagHandler) Update(c *gin.Context) {
	id, ok := ParseID(c, "id")
	if !ok {
		return
	}
	var req struct {
		Name  string  `json:"name"`
		Color *string `json:"color"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		WriteError(c, apierr.New(apierr.InvalidArgument, "请求体格式错误"))
		return
	}
	t, err := services.UpdateTag(c.Request.Context(), h.db, id, req.Name, req.Color)
	if err != nil {
		WriteError(c, err)
		return
	}
	WriteData(c, t)
}

// Delete 是 DELETE /api/tags/:id（级联删除 note_tags，**不删除笔记**）。
func (h *TagHandler) Delete(c *gin.Context) {
	id, ok := ParseID(c, "id")
	if !ok {
		return
	}
	if err := services.DeleteTag(c.Request.Context(), h.db, id); err != nil {
		WriteError(c, err)
		return
	}
	WriteNoContent(c)
}
