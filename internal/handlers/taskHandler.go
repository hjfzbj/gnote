package handlers

// 5.7 任务汇总视图与看板视图的 HTTP 层（6.5）。

import (
	"database/sql"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"notes/internal/apierr"
	"notes/internal/services"
)

// TaskHandler 是 GET /api/tasks 与 PUT /api/notes/:uid/task-status。
type TaskHandler struct {
	db *sql.DB
}

// NewTaskHandler 构造处理器。
func NewTaskHandler(d *sql.DB) *TaskHandler { return &TaskHandler{db: d} }

// List 是 GET /api/tasks。
//
// 两种模式共用同一端点，以 `view` 区分（6.5）：
//   - 缺省 / `view=` / `view=list` → 列表模式，游标分页，默认 200；
//   - `view=kanban`  → 看板分组模式，**不使用游标分页**（分组是聚合结果，
//     无单调游标），一次性返回。
//
// `view` 是**白名单参数**：其余取值一律 400（【审查修正 M2.6-R7】），不静默降级。
func (h *TaskHandler) List(c *gin.Context) {
	status, ae := services.ParseTaskStatus(c.Query("status"))
	if ae != nil {
		WriteError(c, ae)
		return
	}
	tagID, ae := queryInt64Ptr(c, "tagId")
	if ae != nil {
		WriteError(c, ae)
		return
	}
	folderID, ae := queryInt64Ptr(c, "folderId")
	if ae != nil {
		WriteError(c, ae)
		return
	}

	// 【审查修正 M2.6-R7】view 取值白名单："" / "list" → 列表模式，"kanban" → 看板
	// 模式，其余一律 400。
	//
	// 原实现是 `if c.Query("view") == "kanban"` 否则走列表，于是 `view=kanba` 这类
	// 拼写错误会**静默**返回列表结构的数据 —— 前端按看板渲染必然错乱，而响应体里
	// 看不出任何异常。未知枚举值必须显式拒绝，这与 3.2 对 sort / filter 的处理一致，
	// 也是 API 参数校验的行业通则（fail fast，而不是猜一个最接近的语义）。
	view := c.Query("view")
	if view != "" && view != "list" && view != "kanban" {
		WriteError(c, apierr.New(apierr.InvalidArgument, "view 只能是 list 或 kanban"))
		return
	}

	if view == "kanban" {
		// 【审查修正 M2.6-R4】未传 groupBy 时回落库内 preferences.kanban_group_by。
		groupBy, ae := services.ResolveGroupBy(c.Request.Context(), h.db, c.Query("groupBy"))
		if ae != nil {
			WriteError(c, ae)
			return
		}
		limitGroups, ae := services.ParseLimitGroups(c.Query("limitGroups"))
		if ae != nil {
			WriteError(c, ae)
			return
		}
		res, err := services.Kanban(c.Request.Context(), h.db, services.KanbanParams{
			Status: status, TagID: tagID, FolderID: folderID,
			GroupBy: groupBy, LimitGroups: limitGroups,
		})
		if err != nil {
			WriteError(c, err)
			return
		}
		// 6.5 的看板响应契约是**平铺对象**（无 cursor / data 包裹），原样输出。
		c.JSON(http.StatusOK, res)
		return
	}

	limit, ae := parseTaskLimit(c.Query("limit"))
	if ae != nil {
		WriteError(c, ae)
		return
	}
	items, cursor, err := services.ListTasks(c.Request.Context(), h.db, services.TaskListParams{
		Status: status, TagID: tagID, FolderID: folderID,
		Limit: limit, Cursor: c.Query("cursor"),
	})
	if err != nil {
		WriteError(c, err)
		return
	}
	c.JSON(http.StatusOK, apierr.NewListBody(items, cursor))
}

// parseTaskLimit 校验任务列表的 limit（5.7.1：默认 200；3.3 硬上限 200）。
func parseTaskLimit(raw string) (int, *apierr.Error) {
	if raw == "" {
		return 200, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return 0, apierr.New(apierr.InvalidArgument, "limit 必须是正整数")
	}
	if n > 200 {
		return 0, apierr.New(apierr.InvalidArgument, "limit 不得超过 200（3.3）")
	}
	return n, nil
}

// queryInt64Ptr 解析可选的整数查询参数；缺省返回 (nil, nil)，非法值 400。
func queryInt64Ptr(c *gin.Context, key string) (*int64, *apierr.Error) {
	raw := c.Query(key)
	if raw == "" {
		return nil, nil
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n <= 0 {
		return nil, apierr.New(apierr.InvalidArgument, key+" 必须是正整数")
	}
	return &n, nil
}

// SetStatus 是 PUT /api/notes/:uid/task-status（5.7.2）。
//
// 失败语义有三条，必须分清：
//  1. 乐观锁冲突 → 409 VERSION_CONFLICT + `server`（3.1，前端弹冲突对比框）；
//  2. 定位不到任务行 → 409 TASK_LINE_MOVED + `server.tasks`（前端刷新该列）；
//  3. 其余 → 由 WriteError 统一转出。
func (h *TaskHandler) SetStatus(c *gin.Context) {
	var req struct {
		LineNo     int    `json:"lineNo"`
		AnchorHash string `json:"anchorHash"`
		Status     int    `json:"status"`
		Version    int    `json:"version"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		WriteError(c, apierr.New(apierr.InvalidArgument, "请求体格式错误"))
		return
	}
	if req.LineNo < 1 {
		WriteError(c, apierr.New(apierr.InvalidArgument, "lineNo 必须大于等于 1"))
		return
	}
	if req.AnchorHash == "" {
		WriteError(c, apierr.New(apierr.InvalidArgument, "anchorHash 不能为空"))
		return
	}
	if req.Status != 0 && req.Status != 1 {
		WriteError(c, apierr.New(apierr.InvalidArgument, "status 只能是 0 或 1"))
		return
	}
	if req.Version < 1 {
		WriteError(c, apierr.New(apierr.InvalidArgument, "version 必须大于等于 1"))
		return
	}

	res, conflict, moved, err := services.SetTaskStatus(c.Request.Context(), h.db,
		c.Param("uid"), services.TaskStatusInput{
			LineNo:     req.LineNo,
			AnchorHash: req.AnchorHash,
			Status:     req.Status,
			Version:    req.Version,
		}, services.NowISO())
	if conflict != nil {
		WriteConflict(c, apierr.VersionConflict, "笔记已在其他设备被修改", conflict)
		return
	}
	if moved != nil {
		WriteConflict(c, apierr.TaskLineMoved, "任务已变化，请重试", moved)
		return
	}
	if err != nil {
		WriteError(c, err)
		return
	}
	WriteData(c, res)
}
