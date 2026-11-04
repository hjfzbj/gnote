package handlers

// 5.12 备份端点的 HTTP 层（6.5）：
//
//	POST /api/backup         → 202 + jobId（并发 → 409 BACKUP_IN_PROGRESS）
//	GET  /api/backup/:jobId  → { status, percent, error? }
//	GET  /api/backups        → 备份目录列表（含 verified）
//	DELETE /api/backups/:name → 204

import (
	"database/sql"
	"log"
	"net/http"

	"github.com/gin-gonic/gin"

	"notes/internal/apierr"
	"notes/internal/config"
	"notes/internal/services"
)

// BackupHandler 是备份端点。
type BackupHandler struct {
	db  *sql.DB
	cfg *config.Config
}

// NewBackupHandler 构造处理器。
func NewBackupHandler(d *sql.DB, cfg *config.Config) *BackupHandler {
	return &BackupHandler{db: d, cfg: cfg}
}

// Create 是 POST /api/backup。
//
// 202 而不是 200：备份是长任务（1 万篇库上 `VACUUM INTO` 是秒级），同步返回会让
// 请求挂住并被代理超时切断。202 + jobId + 轮询（6.5 的 GET /api/backup/:jobId）
// 是长任务的通行做法。
func (h *BackupHandler) Create(c *gin.Context) {
	ctx := c.Request.Context()
	env := services.BackupEnv{
		DataDir:   h.cfg.DataDir,
		BackupDir: services.ResolveBackupDir(ctx, h.db, h.cfg.DataDir),
	}
	id, ae := services.StartBackup(ctx, h.db, env, services.NowISO())
	if ae != nil {
		WriteError(c, ae)
		return
	}
	c.JSON(http.StatusAccepted, gin.H{"data": gin.H{"jobId": id}})
}

// Status 是 GET /api/backup/:jobId。
func (h *BackupHandler) Status(c *gin.Context) {
	job, ae := services.GetBackupJob(c.Param("jobId"))
	if ae != nil {
		WriteError(c, ae)
		return
	}
	WriteData(c, job)
}

// List 是 GET /api/backups。
func (h *BackupHandler) List(c *gin.Context) {
	dir := services.ResolveBackupDir(c.Request.Context(), h.db, h.cfg.DataDir)
	list, err := services.ListBackups(dir)
	if err != nil {
		WriteError(c, err)
		return
	}
	WriteData(c, list)
}

// Archive 是 GET /api/backups/:name/archive：把整份备份打包下载（第八十轮）。
//
// 为什么单独一个端点而不是"让用户自己去 backups 目录拷"：见
// services.WriteBackupArchive 的注释 —— 本产品的部署形态是双击单个二进制、
// 用浏览器操作，很多用户没有命令行通道，"有备份"与"能带走"是两件事。
//
// 先校验再写响应头：名字不合法 / 目录不存在必须还能返回 400 / 404。
// 一旦开始写 zip 就不能再改状态码了。
func (h *BackupHandler) Archive(c *gin.Context) {
	dir := services.ResolveBackupDir(c.Request.Context(), h.db, h.cfg.DataDir)
	name := c.Param("name")
	full, ae := services.ArchivableBackupDir(dir, name)
	if ae != nil {
		WriteError(c, ae)
		return
	}
	c.Header("Content-Type", "application/zip")
	// 名字已过白名单（`backup-[A-Za-z0-9._-]{1,64}`），不含引号与斜杠，
	// 直接拼进 header 没有注入风险。
	c.Header("Content-Disposition", `attachment; filename="`+name+`.zip"`)
	c.Header("Cache-Control", "no-store")
	if err := services.WriteBackupArchive(full, c.Writer); err != nil {
		// 响应体已经流出去一部分，改不了状态码；只能把原因留在日志里，
		// 用户那边会得到一个可打开但可能缺末尾文件的 zip（比静默截断好排查）。
		log.Printf("WARN: 打包备份 %s 时中断: %v", name, err)
		return
	}
}

// Delete 是 DELETE /api/backups/:name。
//
// 目录名白名单校验在 service 层（5.12.1），这里不重复实现 —— 校验规则只有一处，
// 否则两处规则迟早漂移。
func (h *BackupHandler) Delete(c *gin.Context) {
	dir := services.ResolveBackupDir(c.Request.Context(), h.db, h.cfg.DataDir)
	if ae := services.DeleteBackup(dir, c.Param("name")); ae != nil {
		// 删除失败一律 400 是不合适的：备份不存在是 404，
		// 名字不合白名单才是 400。这里按错误码本身区分。
		if ae.Code == apierr.NotFound {
			WriteError(c, ae)
			return
		}
		WriteError(c, ae)
		return
	}
	WriteNoContent(c)
}
