package handlers

import (
	"database/sql"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"notes/internal/apierr"
	"notes/internal/services"
)

// VersionHandler 是 5.9 / 6.5 的版本历史端点。
type VersionHandler struct {
	db *sql.DB
}

// NewVersionHandler 构造处理器。
func NewVersionHandler(d *sql.DB) *VersionHandler { return &VersionHandler{db: d} }

// noteID 把路径上的 uid 解析成自增 id（版本表以 note_id 关联）。
func (h *VersionHandler) noteID(c *gin.Context) (int64, bool) {
	n, err := services.GetNote(c.Request.Context(), h.db, c.Param("uid"))
	if err != nil {
		WriteError(c, err)
		return 0, false
	}
	return n.ID, true
}

// List 是 GET /api/notes/:uid/versions（游标分页，不含正文）。
func (h *VersionHandler) List(c *gin.Context) {
	noteID, ok := h.noteID(c)
	if !ok {
		return
	}
	limit, ae := services.ParseLimit(c.Query("limit"))
	if ae != nil {
		WriteError(c, ae)
		return
	}
	items, cursor, err := services.ListVersions(c.Request.Context(), h.db, noteID, limit, c.Query("cursor"))
	if err != nil {
		WriteError(c, err)
		return
	}
	c.JSON(http.StatusOK, apierr.NewListBody(items, cursor))
}

// Get 是 GET /api/notes/:uid/versions/:vid（含解压后正文）。
func (h *VersionHandler) Get(c *gin.Context) {
	noteID, ok := h.noteID(c)
	if !ok {
		return
	}
	vid, ok := ParseID(c, "vid")
	if !ok {
		return
	}
	v, err := services.GetVersion(c.Request.Context(), h.db, noteID, vid)
	if err != nil {
		WriteError(c, err)
		return
	}
	WriteData(c, v)
}

// Diff 是 GET /api/notes/:uid/versions/:vid/diff?against=（返回两段全文）。
func (h *VersionHandler) Diff(c *gin.Context) {
	noteID, ok := h.noteID(c)
	if !ok {
		return
	}
	vid, ok := ParseID(c, "vid")
	if !ok {
		return
	}
	against := int64(0) // 0 = 对比当前版本（5.9.1 的默认）
	if raw := c.Query("against"); raw != "" {
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || n <= 0 {
			WriteError(c, apierr.New(apierr.InvalidArgument, "against 必须是正整数"))
			return
		}
		against = n
	}
	d, err := services.DiffVersions(c.Request.Context(), h.db, noteID, vid, against)
	if err != nil {
		WriteError(c, err)
		return
	}
	WriteData(c, d)
}

// Restore 是 POST /api/notes/:uid/restore/:vid（回滚，**也走乐观锁**）。
func (h *VersionHandler) Restore(c *gin.Context) {
	noteID, ok := h.noteID(c)
	if !ok {
		return
	}
	vid, ok := ParseID(c, "vid")
	if !ok {
		return
	}
	var req struct {
		Version int `json:"version"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		WriteError(c, apierr.New(apierr.InvalidArgument, "请求体格式错误"))
		return
	}
	n, conflict, err := services.RestoreVersion(c.Request.Context(), h.db, noteID, vid, req.Version, services.NowISO())
	if err != nil {
		if conflict != nil {
			WriteConflict(c, apierr.VersionConflict, "笔记已在其他设备被修改", conflict)
			return
		}
		WriteError(c, err)
		return
	}
	WriteData(c, n)
}
