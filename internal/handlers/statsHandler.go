package handlers

// 5.8.4 写作热图与 5.8.2 今日写作目标的 HTTP 层（6.5）。

import (
	"database/sql"
	"net/http"

	"github.com/gin-gonic/gin"

	"notes/internal/apierr"
	"notes/internal/services"
)

// StatsHandler 是 /api/stats 下的两个端点。
type StatsHandler struct {
	db *sql.DB
}

// NewStatsHandler 构造处理器。
func NewStatsHandler(d *sql.DB) *StatsHandler { return &StatsHandler{db: d} }

// Heatmap 是 GET /api/stats/heatmap?from=&to=（5.8.4，按月聚合）。
//
// 数据源固定为 daily_stats（不是 notes），命中主键范围索引，与笔记总数无关。
// 无记录的日子由前端补 0。
func (h *StatsHandler) Heatmap(c *gin.Context) {
	items, err := services.Heatmap(c.Request.Context(), h.db, c.Query("from"), c.Query("to"))
	if err != nil {
		WriteError(c, err)
		return
	}
	c.JSON(http.StatusOK, apierr.NewListBody(items, nil))
}

// Today 是 GET /api/stats/today（6.5：读 daily_stats，O(1)）。
func (h *StatsHandler) Today(c *gin.Context) {
	st, err := services.Today(c.Request.Context(), h.db, services.NowISO())
	if err != nil {
		WriteError(c, err)
		return
	}
	WriteData(c, st)
}
