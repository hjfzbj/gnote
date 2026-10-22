package handlers

// 9.7 运行期自检：GET /api/health。
//
// 定位：这是**给自己看的仪表盘**，不是给用户看的功能页。它唯一的价值是让
// "数据库在悄悄变坏 / 备份在悄悄失败"这两件事在**事前**可见 ——
// 只存"最近备份时间"而不存"是否成功"，等于把最关键的失败信号藏起来。

import (
	"database/sql"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"notes/internal/apierr"
	"notes/internal/config"
	"notes/internal/db"
	"notes/internal/services"
)

// HealthHandler 提供 GET /api/health。
type HealthHandler struct {
	db  *sql.DB
	cfg *config.Config
}

// NewHealthHandler 构造处理器。
func NewHealthHandler(d *sql.DB, cfg *config.Config) *HealthHandler {
	return &HealthHandler{db: d, cfg: cfg}
}

// HealthBody 是 GET /api/health 的响应体（9.7）。
//
// 字段命名与 9.7 逐条对应，不做"更好看"的重命名 —— 自检接口的字段名
// 就是要能被方案书逐条对照，改名会让下次审查无从核对。
type HealthBody struct {
	NoteCount    int64  `json:"noteCount"`    // 笔记总数（不含回收站）
	DBBytes      int64  `json:"dbBytes"`      // 数据库主文件字节数
	WalBytes     int64  `json:"walBytes"`     // WAL + SHM 合计字节数
	LastBackupAt string `json:"lastBackupAt"` // 最近一次**成功**备份的时间（RFC3339；从未备份为空串）
	LastBackupOk bool   `json:"lastBackupOk"` // 最近一次备份是否校验通过
	SlowQueries  int64  `json:"slowQueries"`  // 累计慢查询条数（> 100 ms）
}

// Health 是 GET /api/health（9.7）。
//
// 每项都**单独失败降级为空值**而不是整体报错：自检接口自己挂掉是最坏的
// 结果 —— 用户本来就因为怀疑有问题才来看它。
func (h *HealthHandler) Health(c *gin.Context) {
	var body HealthBody

	// 笔记总数：回收站里的不算（用户对"我有多少笔记"的认知是未删除的）。
	// 用 `deleted_at IS NULL` 与列表口径保持一致。
	_ = h.db.QueryRowContext(c.Request.Context(),
		`SELECT COUNT(*) FROM notes WHERE deleted_at IS NULL`).Scan(&body.NoteCount)

	// 库文件与 WAL 大小。
	body.DBBytes, body.WalBytes = db.FileSizes(db.DBPathOf(h.cfg.DataDir))

	// 最近一次**成功**备份（5.12 + 9.7）。
	//
	// LastSuccessfulBackup 只认校验通过的备份，因此"存在"即代表 ok；
	// 若目录里只有校验失败的残留，它会返回 false，此时 lastBackupOk 为 false
	// 而 lastBackupAt 为空 —— 这正是"备份已静默失败三个月"要暴露的信号。
	if dir := services.ResolveBackupDir(c.Request.Context(), h.db, h.cfg.DataDir); dir != "" {
		if t, ok := services.LastSuccessfulBackup(dir); ok {
			body.LastBackupOk = true
			body.LastBackupAt = t.UTC().Format(time.RFC3339)
		}
	}

	body.SlowQueries = db.SlowQueryCount()

	c.JSON(http.StatusOK, apierr.DataBody(body))
}
