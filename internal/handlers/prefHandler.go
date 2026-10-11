package handlers

// 5.16 偏好读写的 HTTP 层（6.5 的 GET/PUT /api/preferences）。

import (
	"database/sql"
	"encoding/json"

	"github.com/gin-gonic/gin"

	"notes/internal/apierr"
	"notes/internal/services"
)

// PrefHandler 是偏好端点。
type PrefHandler struct {
	db *sql.DB
}

// NewPrefHandler 构造处理器。
func NewPrefHandler(d *sql.DB) *PrefHandler { return &PrefHandler{db: d} }

// Get 是 GET /api/preferences。
//
// 只下发 5.16 白名单内的 **18 个** key。库里还有 `inbox_folder_id`、
// `daily_stats_retain_days` 等未列入该表的内部项，**不下发给客户端**
// （`inbox_folder_id` 是系统值，5.16 明写不可通过 API 修改）。
func (h *PrefHandler) Get(c *gin.Context) {
	prefs, err := services.GetPreferences(c.Request.Context(), h.db)
	if err != nil {
		WriteError(c, err)
		return
	}
	WriteData(c, prefs)
}

// Update 是 PUT /api/preferences。
//
// 白名单外的 key 一律 400 INVALID_ARGUMENT（5.16："不接受任意 key 写入"）。
// 校验全部通过后才写库，任何一项非法即整体拒绝，不留"写了一半"的中间态。
//
// 返回更新后的**完整**偏好（与 6.2 开关端点的"200 + 更新后的对象"一致），
// 前端据此整体刷新本地缓存，不必自己合并。
func (h *PrefHandler) Update(c *gin.Context) {
	var raw map[string]json.RawMessage
	if err := c.ShouldBindJSON(&raw); err != nil {
		WriteError(c, apierr.New(apierr.InvalidArgument, "请求体必须是 JSON 对象"))
		return
	}
	prefs, err := services.UpdatePreferences(c.Request.Context(), h.db, raw)
	if err != nil {
		WriteError(c, err)
		return
	}
	WriteData(c, prefs)
}
