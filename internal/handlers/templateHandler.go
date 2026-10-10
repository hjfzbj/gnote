package handlers

import (
	"database/sql"

	"github.com/gin-gonic/gin"

	"notes/internal/apierr"
	"notes/internal/services"
)

// TemplateHandler 持有 5.15.3 的四个模板端点。
//
// 模板的**应用**（读取 → 变量替换 → 新建笔记）在前端完成（5.2.4 明确"替换时机：用户
// 选择模板新建笔记时，前端立即替换"），后端只存纯 GFM 原文。
type TemplateHandler struct {
	db *sql.DB
}

// NewTemplateHandler 构造模板 handler。
func NewTemplateHandler(db *sql.DB) *TemplateHandler { return &TemplateHandler{db: db} }

// List 是 GET /api/templates。
func (h *TemplateHandler) List(c *gin.Context) {
	list, err := services.ListTemplates(c.Request.Context(), h.db)
	if err != nil {
		WriteError(c, err)
		return
	}
	WriteData(c, list)
}

// Create 是 POST /api/templates：{ name, content }，正文必须是纯 GFM。
func (h *TemplateHandler) Create(c *gin.Context) {
	var req struct {
		Name    string `json:"name"`
		Content string `json:"content"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		WriteError(c, apierr.New(apierr.InvalidArgument, "请求体格式错误"))
		return
	}
	id, err := services.CreateTemplate(c.Request.Context(), h.db, req.Name, req.Content, services.NowISO())
	if err != nil {
		WriteError(c, err)
		return
	}
	WriteCreated(c, gin.H{"id": id})
}

// Update 是 PUT /api/templates/:id。
func (h *TemplateHandler) Update(c *gin.Context) {
	id, ok := ParseID(c, "id")
	if !ok {
		return
	}
	var req struct {
		Name    string `json:"name"`
		Content string `json:"content"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		WriteError(c, apierr.New(apierr.InvalidArgument, "请求体格式错误"))
		return
	}
	if err := services.UpdateTemplate(c.Request.Context(), h.db, id, req.Name, req.Content); err != nil {
		WriteError(c, err)
		return
	}
	WriteNoContent(c)
}

// Delete 是 DELETE /api/templates/:id。
func (h *TemplateHandler) Delete(c *gin.Context) {
	id, ok := ParseID(c, "id")
	if !ok {
		return
	}
	if err := services.DeleteTemplate(c.Request.Context(), h.db, id); err != nil {
		WriteError(c, err)
		return
	}
	WriteNoContent(c)
}
