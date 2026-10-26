package handlers

// 5.15.4 每日笔记的 HTTP 层（6.3）。

import (
	"database/sql"
	"net/http"

	"github.com/gin-gonic/gin"

	"notes/internal/apierr"
	"notes/internal/services"
)

// DailyNoteHandler 是每日笔记的三个端点。
type DailyNoteHandler struct {
	db *sql.DB
}

// NewDailyNoteHandler 构造处理器。
func NewDailyNoteHandler(d *sql.DB) *DailyNoteHandler { return &DailyNoteHandler{db: d} }

// Today 是 POST /api/daily-notes/today（5.15.4）。
//
// **已存在 → 200 + 现有 note；新建 → 201 + 新 note**。前端据状态码区分
// 「新建了一篇」与「打开了已有的一篇」—— 这两个语义在 UI 上表现不同
// （新建的要直接进入编辑态，打开的要展示内容）。
func (h *DailyNoteHandler) Today(c *gin.Context) {
	res, err := services.GetOrCreateToday(c.Request.Context(), h.db, services.NowISO())
	if err != nil {
		WriteError(c, err)
		return
	}
	if res.Created {
		WriteCreated(c, res.Note)
		return
	}
	WriteData(c, res.Note)
}

// ByDate 是 POST /api/daily-notes/:date（5.15.4）。
//
// 这是"昨天 / 明天"按钮与日历点击某天**唯一可用的端点**，语义与 today 完全一致。
func (h *DailyNoteHandler) ByDate(c *gin.Context) {
	res, err := services.GetOrCreateDailyNote(c.Request.Context(), h.db,
		c.Param("date"), services.NowISO())
	if err != nil {
		WriteError(c, err)
		return
	}
	if res.Created {
		WriteCreated(c, res.Note)
		return
	}
	WriteData(c, res.Note)
}

// Range 是 GET /api/daily-notes?from=&to=（日历视图按月查询，5.8.4）。
//
// 范围有界（≤ 366 天）且天然按日期有序，故**不走游标分页**，直接返回数组。
func (h *DailyNoteHandler) Range(c *gin.Context) {
	items, err := services.ListDailyNotes(c.Request.Context(), h.db,
		c.Query("from"), c.Query("to"))
	if err != nil {
		WriteError(c, err)
		return
	}
	c.JSON(http.StatusOK, apierr.NewListBody(items, nil))
}

// OnThisDay 是 GET /api/daily-notes/on-this-day?md=MM-DD（5.15 每日笔记的回顾）。
//
// 【第四十一轮】"往年今天"：同月同日的日记，**跨年**。返回本年那条是故意的
// —— 服务层只回答"这一天有哪些日记"，"本年那条要不要显示"是展示决策，
// 由前端做（列表顶部已经有"今天"了，再在回顾条里重复一次是噪音）。
//
// 与 Range 同样不走游标分页：命中的行数 = 有日记的年数（通常个位数）。
func (h *DailyNoteHandler) OnThisDay(c *gin.Context) {
	items, err := services.ListDailyNotesOnMonthDay(c.Request.Context(), h.db, c.Query("md"))
	if err != nil {
		WriteError(c, err)
		return
	}
	c.JSON(http.StatusOK, apierr.NewListBody(items, nil))
}
