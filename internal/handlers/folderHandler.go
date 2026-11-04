package handlers

import (
	"database/sql"

	"github.com/gin-gonic/gin"

	"notes/internal/apierr"
	"notes/internal/services"
)

// FolderHandler 持有 5.15.1 的七个文件夹端点。
type FolderHandler struct {
	db *sql.DB
}

// NewFolderHandler 构造文件夹 handler。
func NewFolderHandler(db *sql.DB) *FolderHandler { return &FolderHandler{db: db} }

// Tree 是 GET /api/folders/tree：一次返回全树（个人场景 ≤ 数百，无需分页）。
func (h *FolderHandler) Tree(c *gin.Context) {
	tree, err := services.ListFolders(c.Request.Context(), h.db)
	if err != nil {
		WriteError(c, err)
		return
	}
	WriteData(c, tree)
}

// Create 是 POST /api/folders：{ name, parentId }。
func (h *FolderHandler) Create(c *gin.Context) {
	var req struct {
		Name     string `json:"name"`
		ParentID *int64 `json:"parentId"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		WriteError(c, apierr.New(apierr.InvalidArgument, "请求体格式错误"))
		return
	}
	id, err := services.CreateFolder(c.Request.Context(), h.db, req.Name, req.ParentID, services.NowISO())
	if err != nil {
		WriteError(c, err)
		return
	}
	WriteCreated(c, gin.H{"id": id})
}

// Update 是 PUT /api/folders/:id：重命名。
func (h *FolderHandler) Update(c *gin.Context) {
	id, ok := ParseID(c, "id")
	if !ok {
		return
	}
	var req struct {
		Name string `json:"name"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		WriteError(c, apierr.New(apierr.InvalidArgument, "请求体格式错误"))
		return
	}
	if err := services.RenameFolder(c.Request.Context(), h.db, id, req.Name); err != nil {
		WriteError(c, err)
		return
	}
	WriteNoContent(c)
}

// Move 是 PUT /api/folders/:id/move：{ parentId }，校验不能移动到自身子树。
func (h *FolderHandler) Move(c *gin.Context) {
	id, ok := ParseID(c, "id")
	if !ok {
		return
	}
	var req struct {
		ParentID *int64 `json:"parentId"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		WriteError(c, apierr.New(apierr.InvalidArgument, "请求体格式错误"))
		return
	}
	if err := services.MoveFolder(c.Request.Context(), h.db, id, req.ParentID); err != nil {
		WriteError(c, err)
		return
	}
	WriteNoContent(c)
}

// Reorder 是 PUT /api/folders/:id/reorder：{ beforeId } 或 { afterId }，二选一。
func (h *FolderHandler) Reorder(c *gin.Context) {
	id, ok := ParseID(c, "id")
	if !ok {
		return
	}
	var req struct {
		BeforeID *int64 `json:"beforeId"`
		AfterID  *int64 `json:"afterId"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		WriteError(c, apierr.New(apierr.InvalidArgument, "请求体格式错误"))
		return
	}
	if err := services.ReorderFolder(c.Request.Context(), h.db, id, req.BeforeID, req.AfterID); err != nil {
		WriteError(c, err)
		return
	}
	WriteNoContent(c)
}

// Delete 是 DELETE /api/folders/:id：子文件夹递归删除，其中的笔记移入回收站。
func (h *FolderHandler) Delete(c *gin.Context) {
	id, ok := ParseID(c, "id")
	if !ok {
		return
	}
	if err := services.DeleteFolder(c.Request.Context(), h.db, id, services.NowISO()); err != nil {
		WriteError(c, err)
		return
	}
	WriteNoContent(c)
}

// DeleteInfo 是 GET /api/folders/:id/delete-info：删除前的影响范围预检。
//
// 存在的理由见 services.FolderDeleteInfoOf 的注释：4.12 要求删除类确认
// "写明实际后果"，而"后果"包含两个数字（子文件夹数、笔记数），前端算不出来 ——
// 它只有当前这一层的 children，且笔记数是懒加载的。
func (h *FolderHandler) DeleteInfo(c *gin.Context) {
	id, ok := ParseID(c, "id")
	if !ok {
		return
	}
	info, err := services.FolderDeleteInfoOf(c.Request.Context(), h.db, id)
	if err != nil {
		WriteError(c, err)
		return
	}
	WriteData(c, info)
}

// Path 是 GET /api/folders/:id/path：递归 CTE 一次查询返回根到当前的路径。
func (h *FolderHandler) Path(c *gin.Context) {
	id, ok := ParseID(c, "id")
	if !ok {
		return
	}
	path, err := services.FolderPath(c.Request.Context(), h.db, id)
	if err != nil {
		WriteError(c, err)
		return
	}
	WriteData(c, path)
}
