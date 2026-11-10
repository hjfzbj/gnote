// Package routes 只做路由注册，**不含任何业务逻辑**（业务逻辑在 services，
// 编排在 handlers）。本文件是路由表的总装配。
package routes

import (
	"bytes"
	"context"
	"database/sql"
	"io/fs"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"notes/internal/apierr"
	"notes/internal/config"
	"notes/internal/handlers"
	"notes/internal/middleware"
	"notes/internal/services"
)

// Deps 是路由装配所需的全部依赖。
type Deps struct {
	DB     *sql.DB
	Secret string
	Cfg    *config.Config
	Dist   fs.FS
}

// New 装配整个路由表。
//
// 中间件顺序（5.1 + 第 10 章）：
//  1. gin.Logger / Recovery —— 生产必须留 Recovery，否则单个 panic 打挂整个进程；
//  2. APIErrorHandler —— 把 handler 未捕获的错误统一转成 3.2 的响应体；
//  3. 按分组挂载 Auth（含 tv 比对）/ AuthLite（ping）/ CSRF / RateLimit（登录）。
func New(d Deps) *gin.Engine {
	r := gin.New()

	// 【审查修正 F2】**不信任任何代理**，强制 c.ClientIP() 取 RemoteAddr。
	//
	// gin 的 TrustedProxies 默认值是 0.0.0.0/0（信任一切），且 RemoteIPHeaders 含
	// X-Forwarded-For。默认情况下 c.ClientIP() 会优先取该头 —— 攻击者只要每次请求换一个
	// X-Forwarded-For 值，就能让登录限流器（5 次/分钟，按 IP 计数）认为是不同 IP，
	// **5.1 的登录限流被完全绕过**，口令可无限爆破。
	//
	// 本项目按 11.4.1 是原生运行、无反向代理，没有任何理由信任该头。
	// 传 nil 表示"不信任任何代理"，这是 gin 1.7+ 官方反复强调的加固项。
	if err := r.SetTrustedProxies(nil); err != nil {
		// SetTrustedProxies 只在传入非法 CIDR 时失败；传 nil 恒成功。
		panic("routes.New: SetTrustedProxies(nil) 失败: " + err.Error())
	}

	r.Use(gin.Logger(), gin.Recovery())

	// 第 10 章 CSP（M4.2 收紧为 nonce）。必须**早于**所有业务路由，
	// 且要在 Recovery 之后 —— panic 时 Recovery 已写好响应，再设头无意义。
	r.Use(middleware.CSP())

	authH := handlers.NewAuthHandler(d.DB, d.Secret, d.Cfg.CookieDomain, d.Cfg.CookieSecure)
	folderH := handlers.NewFolderHandler(d.DB)
	tmplH := handlers.NewTemplateHandler(d.DB)
	noteH := handlers.NewNoteHandler(d.DB)
	tagH := handlers.NewTagHandler(d.DB)
	verH := handlers.NewVersionHandler(d.DB)
	searchH := handlers.NewSearchHandler(d.DB)
	linkH := handlers.NewLinkHandler(d.DB)
	taskH := handlers.NewTaskHandler(d.DB)
	dailyH := handlers.NewDailyNoteHandler(d.DB)
	statH := handlers.NewStatsHandler(d.DB)
	prefH := handlers.NewPrefHandler(d.DB)
	// 9.7 运行期自检（M4.1）：管理员可见，挂在需鉴权的 api 组内。
	healthH := handlers.NewHealthHandler(d.DB, d.Cfg)
	attachH := handlers.NewAttachmentHandler(d.DB, d.Cfg.DataDir)
	// 5.12 备份：需要 cfg（取 DATA_DIR 与展开 backup_dir 占位符）
	backupH := handlers.NewBackupHandler(d.DB, d.Cfg)
	// 5.11 导入导出
	exportH := handlers.NewExportHandler(d.DB, d.Cfg.DataDir)
	importH := handlers.NewImportHandler(d.DB, d.Cfg.DataDir)
	// 应用版本元数据：单一真源在 internal/version，需鉴权后才可见。
	appInfoH := handlers.NewAppInfoHandler()

	// tokenVersion 供鉴权中间件比对（5.1）：tv 与库中不一致 → 401 TOKEN_VERSION_MISMATCH。
	// 每次请求读一次 users 单行表：单用户系统下这是一次主键点查，成本可忽略，
	// 且避免了在进程内缓存 token_version 带来的"改密后其他进程/其他设备不一致"问题。
	tokenVersion := func(ctx context.Context) (int, error) {
		st, err := services.LoadUserState(ctx, d.DB)
		if err != nil {
			return 0, err
		}
		if !st.Initialized {
			return 0, apierr.New(apierr.Unauthenticated, "尚未设置密码")
		}
		return st.TokenVersion, nil
	}

	// ── 免鉴权：认证端点 ──────────────────────────────────────────────
	// /api/auth/* 下的写端点**仍需 CSRF 头**：CSRF 防护面向所有非 GET/HEAD 的 /api/*，
	// 不因"尚未登录"而豁免 —— 攻击者正是趁未登录时打 /setup。
	authPub := r.Group("/api/auth")
	authPub.Use(middleware.CSRF())
	{
		authPub.GET("/status", authH.Status)
		authPub.POST("/setup", authH.Setup)
		authPub.POST("/login",
			middleware.RateLimit(handlers.LoginLimiterOf(authH)), authH.Login)
	}

	// ── 5.17.2 探活：只校验签名与 exp，不查库（AuthLite）────────────────
	r.GET("/api/ping", middleware.AuthLite(d.Secret), authH.Ping)

	// ── 需鉴权：业务端点 ──────────────────────────────────────────────
	api := r.Group("/api")
	// 5.12.3：只读降级态守卫必须**在最内层**（CSRF 之后）：损坏时应先被 503 拦下，
	// 而不是让请求先走到业务代码去碰库。
	api.Use(middleware.Auth(d.Secret, tokenVersion), middleware.CSRF(), middleware.ReadOnlyGuard())
	{
		// 应用版本号只给已登录用户看（设置 → 关于）。不放在 authPub：
		// 预览版发布后，免鉴权路径不得向匿名访问者暴露任何部署信息。
		api.GET("/version", appInfoH.Info)

		auth := api.Group("/auth")
		{
			auth.POST("/logout", authH.Logout)
			auth.POST("/change-password", authH.ChangePassword)
		}

		folders := api.Group("/folders")
		{
			folders.GET("/tree", folderH.Tree)
			folders.POST("", folderH.Create)
			folders.PUT("/:id", folderH.Update)
			folders.PUT("/:id/move", folderH.Move)
			folders.PUT("/:id/reorder", folderH.Reorder)
			folders.DELETE("/:id", folderH.Delete)
			folders.GET("/:id/path", folderH.Path)
			// 删除前的影响范围预检（第八十轮）。与 `/:id/path` 同为只读，
			// 放在同一组；`:id/delete-info` 里带连字符，不会与其它 `:id/*` 冲突。
			folders.GET("/:id/delete-info", folderH.DeleteInfo)
		}

		templates := api.Group("/templates")
		{
			templates.GET("", tmplH.List)
			templates.POST("", tmplH.Create)
			templates.PUT("/:id", tmplH.Update)
			templates.DELETE("/:id", tmplH.Delete)
		}

		// ── 5.15.2 标签 ───────────────────────────────────────────────
		tags := api.Group("/tags")
		{
			tags.GET("", tagH.List)
			tags.POST("", tagH.Create)
			tags.PUT("/:id", tagH.Update)
			tags.DELETE("/:id", tagH.Delete)
		}

		// ── 6.2 笔记 ──────────────────────────────────────────────────
		//
		// **静态路由必须排在 :uid 之前**：gin 的路由树不允许在通配子节点之后再插
		// 静态子节点（会 panic "conflicts with existing wildcard"）。
		// M2.0/M2.1 的 /api/folders/tree + /api/folders/:id/path 已是同样混排且
		// 实测正常，故这里照搬"静态优先"的顺序。
		notes := api.Group("/notes")
		{
			notes.GET("/trash", noteH.ListTrash)
			// 第 30 轮：清空确认框要拿准确总数，不能拿"已加载的一页"冒充。
			// 静态子段与 /trash 同层，仍排在 /:uid 之前。
			notes.GET("/trash/count", noteH.CountTrash)
			notes.DELETE("/trash", noteH.EmptyTrash)
			notes.POST("/batch", noteH.Batch)
			notes.POST("/merge", noteH.Merge)
			// 第六十九轮：链接补全的服务端检索 + wiki 标题解析。
			// **必须排在 `/:uid` 之前**（静态段先于通配段注册，否则 gin 直接 panic）。
			notes.GET("/suggest", noteH.Suggest)
			notes.POST("/resolve-titles", noteH.ResolveTitles)
			// 第七十二轮：全库出现过的自定义属性键（看板"分组依据"下拉的候选）。
			// 与 /suggest 同一条纪律 —— 静态段必须排在 `notes.GET("/:uid", ...)`
			// 之前，否则 gin 会把它当成 uid="property-keys" 的 GET。
			notes.GET("/property-keys", noteH.PropertyKeys)

			notes.GET("", noteH.List)
			notes.POST("", noteH.Create)
			notes.GET("/:uid", noteH.Get)
			notes.PUT("/:uid", noteH.Update)
			notes.PUT("/:uid/trash", noteH.Trash)
			notes.PUT("/:uid/restore", noteH.Restore)
			notes.DELETE("/:uid/permanent", noteH.DeletePermanent)
			notes.POST("/:uid/duplicate", noteH.Duplicate)
			notes.PUT("/:uid/pin", noteH.Pin)
			notes.PUT("/:uid/favorite", noteH.Favorite)
			notes.PUT("/:uid/archive", noteH.Archive)
			notes.PUT("/:uid/tags", noteH.SetTags)
			notes.PUT("/:uid/move", noteH.Move)
			// 第六十八轮：移除封面（清 metadata.cover + 释放附件）。
			// 与 /tags / move 同族 —— `:uid` 之后的静态子路径，同层无通配冲突。
			notes.DELETE("/:uid/cover", noteH.RemoveCover)
			// 第三十九轮：手动排序（拖拽落点）。与 pin/favorite 同族 ——
			// :uid 之后的静态子路径，同层无静态/通配冲突。
			notes.PUT("/:uid/reorder", noteH.Reorder)

			// ── 5.5 / 5.6 链接与提及 ──────────────────────────────────
			//
			// 这三个是 :uid 之后的静态子路径，与 /:uid/versions 同构，
			// gin 的路由树支持在参数段之后挂静态子节点（前者是**同层**才需静态优先）。
			notes.GET("/:uid/backlinks", linkH.Backlinks)
			notes.GET("/:uid/outgoing-links", linkH.OutgoingLinks)
			notes.GET("/:uid/mentions", linkH.Mentions)

			// ── 5.7.2 拖拽改任务状态 ──────────────────────────────────
			notes.PUT("/:uid/task-status", taskH.SetStatus)

			// ── 5.9 版本历史 ──────────────────────────────────────────
			notes.GET("/:uid/versions", verH.List)
			notes.GET("/:uid/versions/:vid", verH.Get)
			notes.GET("/:uid/versions/:vid/diff", verH.Diff)
			notes.POST("/:uid/restore/:vid", verH.Restore)

			// ── 5.11 单篇文档导出（第四十九轮）──────────────────────────
			//
			// Word 走服务端生成（真 .docx 文件，不是改扩展名）；PDF 走前端的
			// 专用打印视图（/print/:uid），不经过这里 —— 浏览器打印引擎就是
			// 我们能拿到的最好排版器，服务端再嵌一个无头 Chromium 得不偿失。
			//
			// 路径第一段是 `notes` 而非 `export`，因此不会命中迅雷那条
			// 「GET + 首段 = export」的拦截规则（见本节末尾 /api/exports 的注释）。
			notes.GET("/:uid/export/docx", exportH.NoteDOCX)
			// 【第六十五轮】PDF 也走 `notes` 段（同一条理由），由服务端排版成
			// 真 PDF 文件，不再走"打开打印页 + window.print()"。
			notes.GET("/:uid/export/pdf", exportH.NotePDF)
		}

		// ── 5.7 任务与看板（6.5）──────────────────────────────────
		api.GET("/tasks", taskH.List)

		// ── 5.15.4 每日笔记（6.3）─────────────────────────────────
		//
		// **静态段 /today 必须排在通配段 /:date 之前**：gin 的路由树不允许在
		// 通配子节点之后再插静态子节点（会 panic "conflicts with existing
		// wildcard"）。与 /api/notes/trash 先于 /api/notes/:uid 同理。
		daily := api.Group("/daily-notes")
		{
			daily.POST("/today", dailyH.Today)
			// 【第四十一轮】"往年今天"。GET 树里目前只有根 ""，加静态段不会与
			// POST /:date 冲突；仍按上面的规矩排在通配段之前。
			daily.GET("/on-this-day", dailyH.OnThisDay)
			daily.POST("/:date", dailyH.ByDate)
			daily.GET("", dailyH.Range)
		}

		// ── 5.8 写作统计（6.5）────────────────────────────────────
		stats := api.Group("/stats")
		{
			stats.GET("/heatmap", statH.Heatmap)
			stats.GET("/today", statH.Today)
		}

		// ── 5.10 附件与图床（6.5）─────────────────────────────────
		//
		// **静态段 /orphans 必须排在通配段 /:uid 之前**：gin 的路由树不允许在
		// 通配子节点之后再插静态子节点（会 panic "conflicts with existing
		// wildcard"）。与 /api/notes/trash 先于 /api/notes/:uid 同理。
		atts := api.Group("/attachments")
		{
			atts.POST("", attachH.Upload)
			atts.GET("/orphans", attachH.ListOrphans)
			atts.DELETE("/orphans", attachH.PurgeOrphans)
			// 第七十三轮：全量计数与占用（列表是游标分页的，前端算不出来）。
			// 与 /orphans 同为静态段，**必须排在 /:uid 之前**。
			atts.GET("/stats", attachH.Stats)
			atts.GET("", attachH.List)
			atts.GET("/:uid/content", attachH.Content)
			atts.DELETE("/:uid", attachH.Delete)
			atts.POST("/:uid/restore", attachH.Restore)
		}

		// ── 5.16 偏好（6.5）───────────────────────────────────────
		api.GET("/preferences", prefH.Get)
		api.PUT("/preferences", prefH.Update)

		// ── 9.7 运行期自检（M4.1）─────────────────────────────────
		//
		// 管理员可见 ⇒ 挂在 api 组内（已过 Auth），不放 authPub。
		// 只读运行期状态，无副作用，GET 即可。
		api.GET("/health", healthH.Health)

		// ── 6.4 搜索与图谱 ────────────────────────────────────────
		api.GET("/search", searchH.Search)
		api.GET("/graph", linkH.Graph)

		// ── 5.12 备份（6.5）────────────────────────────────────────
		//
		// 注意 `/api/backup/:jobId` 与 `/api/backups` 是两个不同的前缀：
		// 前者是任务轮询，后者是目录列表。Gin 的路由树能正确区分，
		// 但两者**不可**合并成 `/api/backups/:jobId` —— 那会让 "backups"
		// 这个字面段与 :jobId 冲突。
		api.POST("/backup", backupH.Create)
		api.GET("/backup/:jobId", backupH.Status)
		api.GET("/backups", backupH.List)
		api.DELETE("/backups/:name", backupH.Delete)
		// 整份备份打包下载（第八十轮 · 迁移能力）。与 `DELETE /backups/:name`
		// 共用前缀但多一段路径，gin 的路由树可以把它们区分开。
		api.GET("/backups/:name/archive", backupH.Archive)

		// ── 5.11 导入导出（6.5）──────────────────────────────────────
		//
		// `/api/import/:jobId` 与 `/api/export` 是两个不同前缀，不存在冲突。
		// 注意 GET /api/export 是**同步流式**：不落临时文件、无 jobId。
		api.GET("/export", exportH.Export)
		/*
		 * 【第四十五轮】导出下载的**第二个入口**，前端只走这一条。
		 *
		 * 为什么必须有它（用户实测报的"下载不下来"）：
		 * 迅雷的"高级集成"会在系统网络层**按精确路径拦 GET `/api/export`**，
		 * 直接回一个 `204` 空响应，`statusText` 写成
		 * `Intercepted by the Xunlei Advanced Integration`；
		 * 它自己再去下那个包，于是用户看到"另存为里是 export.txt、提示无法
		 * 从网站上提取文件、同时弹出迅雷"，而服务端日志里那次请求明明是 200 +
		 * 10 KB 的正常 ZIP。
		 *
		 * 实测定位（同一台机器、同一个浏览器）：
		 *   GET  /api/export               → 204 被拦截
		 *   GET  /api/export/download      → 204 被拦截（说明是**第一段**匹配）
		 *   POST /api/export               → 404 未被拦（规则只认 GET）
		 *   GET  /api/exportX              → 404 未被拦
		 *   GET  /api/exports              → 404 未被拦（复数就不匹配）
		 *   GET  /api/pack/export          → 404 未被拦（export 不在第一段就不拦）
		 *   GET  /api/notes?limit=1        → 200 正常
		 * 结论：规则是「**GET + 第一段路径等于 `export`**」。
		 * 故浏览器侧走 `exports`（复数）这一条，业务语义不变、参数不变。
		 *
		 * **保留 `/api/export`**：它是 6.5 写在方案书里的契约，脚本与第三方
		 * 集成在用；被下载器拦是客户端环境问题，不该由 API 形状来背。
		 * 两条路由指向**同一个 handler**，不存在第二套实现。
		 */
		api.GET("/exports/download", exportH.Export)
		api.POST("/import", importH.Create)
		api.GET("/import/:jobId", importH.Status)
		api.DELETE("/import/:jobId", importH.Cancel)
	}

	// ── 11.1 SPA 回退 ─────────────────────────────────────────────────
	// 所有 /api/ 前缀的请求不参与回退（否则接口 404 会变成 HTML 页面，
	// 前端 fetch 拿到 HTML 后会 JSON 解析失败，排查成本极高）。
	r.NoRoute(func(c *gin.Context) {
		if len(c.Request.URL.Path) >= 4 && c.Request.URL.Path[:4] == "/api" {
			c.JSON(http.StatusNotFound, apierr.ErrBody(apierr.NotFound, "接口不存在"))
			return
		}
		/*
		 * 【第四十四轮】必须先显式把状态码改成 200。
		 *
		 * Gin 的 `serveError(c, http.StatusNotFound, default404Body)` 在调用
		 * NoRoute 处理器**之前**就把 `writermem.status` 设成了 404，处理器随后
		 * 写进去的 body 并不会改回状态码 —— 于是每一个直接访问 / 深链刷新拿到的
		 * 都是 **404 + 一整个 index.html**。浏览器照样渲染（它不看状态码决定要不要
		 * 解析 body），所以界面上完全看不出来；代价是：
		 *   · 控制台一条 "Failed to load resource: 404"，把真正该看的报错淹掉；
		 *   · 部署方的反代 / 监控 / 预渲染把整个站点记成 404；
		 *   · 深链的缓存语义被当成"资源不存在"。
		 * 回退到 index.html 的语义是"这个路径由前端路由解释"，它是**成功**的响应。
		 */
		c.Status(http.StatusOK)
		serveSPA(c, d.Dist)
	})

	return r
}

// serveSPA 先尝试命中真实文件，缺失时回退 index.html，
// 保证 /note/<uid> 直接访问与刷新可用（11.1）。
//
// index.html 设 no-cache（它是入口，必须每次校验）；
// 带内容哈希的静态资源设长缓存由 11.1 的构建产物命名规则保证。
// serveSPA 先尝试命中真实文件，缺失时回退 index.html，
// 保证 /note/<uid> 直接访问与刷新可用（11.1）。
//
// 【审查修正 F8】按 11.1 设置缓存头：
//
//	index.html          → no-cache     （入口，必须每次校验）
//	assets/**           → immutable    （Vite 产物的文件名带内容哈希，可永久缓存）
//	其余（无哈希保证）    → no-cache     （保守，避免改了不生效）
func serveSPA(c *gin.Context, dist fs.FS) {
	cleaned := c.Request.URL.Path
	if cleaned == "/" {
		cleaned = "index.html"
	} else {
		cleaned = cleaned[1:] // 去掉前导 '/'
	}

	// 第 10 章 CSP：index.html 里的两个 <script> 带 nonce 占位符，
	// 必须在返回前替换成**本次请求**的 nonce（固定 nonce 等于没有 CSP）。
	// 因此入口页不走 http.ServeFileFS —— 它直接透传文件，没有替换的机会。
	if cleaned == "index.html" {
		serveIndexWithNonce(c, dist)
		return
	}
	if f, err := dist.Open(cleaned); err == nil {
		_ = f.Close()
		setCacheControl(c, cleaned)
		http.ServeFileFS(c.Writer, c.Request, dist, cleaned)
		return
	}
	/*
	 * 【第五十六轮】**回退分支也必须走 serveIndexWithNonce**。
	 *
	 * 这里曾经是 `http.ServeFileFS(c.Writer, c.Request, dist, "index.html")` ——
	 * 直接透传，没有 nonce 替换的机会。于是出现一个极难察觉的错位：
	 * 响应头 CSP 里是**本次请求**的真 nonce，而页面里三个 <script> 的
	 * nonce 属性仍是 `__CSP_NONCE__` 占位符 ⇒ 浏览器判定"内联脚本没有合法
	 * nonce"直接拦掉。受影响的是 index.html 里的主题引导脚本（首帧闪白回来了）
	 * 与启动护栏脚本（`__gnoteBootFail` / `__gnoteBoot` 都不存在，白屏时
	 * 那张诊断卡也不会出现）。
	 *
	 * 更糟的是它的**触发面恰好是主路径**：用户打开 `/` 时走的是上面
	 * `cleaned == "index.html"` 的分支（替换正常），而打开 `/note/<uid>`、
	 * 刷新笔记页、直接分享深链时走的是这里 —— 也就是说"首页正常、笔记页
	 * 主题闪一下、崩溃时没有任何提示"，很难被归到同一个原因上。
	 *
	 * 判据：m31 的 E5/E6 用真实路由请求 `/` 与 `/note/<uid>`，比对响应头
	 * nonce 与页面内 nonce 属性，并要求页面里不残留占位符。
	 */
	c.Header("Cache-Control", "no-cache")
	serveIndexWithNonce(c, dist)
}

// setCacheControl 见 serveSPA 注释（11.1）。
func setCacheControl(c *gin.Context, name string) {
	switch {
	case name == "index.html":
		c.Header("Cache-Control", "no-cache")
	case strings.HasPrefix(name, "assets/"):
		// 1 年 + immutable：文件名带内容哈希，内容变了文件名就变，不可能读到旧版本。
		c.Header("Cache-Control", "public, max-age=31536000, immutable")
	default:
		c.Header("Cache-Control", "no-cache")
	}
}

// serveIndexWithNonce 返回替换过 nonce 的 index.html。
//
// 与 serveSPA 的直接透传分支唯一的区别就是这一次替换；缓存头与 MIME 保持一致
// （index.html 恒 no-cache，见 11.1）。
//
// 替换失败（读不到文件 / 占位符缺失）时**回退到直接透传**而不是报错：
// 入口页打不开是"整个应用不可用"，而"这一帧没有 CSP"只是防护减弱一级。
// 但要点名记日志 —— 静默降级是最难排查的一类失效。
func serveIndexWithNonce(c *gin.Context, dist fs.FS) {
	raw, err := fs.ReadFile(dist, "index.html")
	if err != nil {
		http.ServeFileFS(c.Writer, c.Request, dist, "index.html")
		return
	}
	/*
	 * `gin.Context.Get` 返回 **(value, exists)** 两个值，不能在其结果上直接做
	 * 类型断言（`c.Get(k).(string)` 是"多值出现在单值上下文"，编译不过）。
	 * 必须先接住两个返回值，再对 value 断言。
	 *
	 * `exists` 也一并判：key 不存在与"存了但类型不对"最终走向同一种降级，
	 * 但分开写能让排查时一眼看出是 CSP 中间件没挂、还是挂了却没设值。
	 */
	v, exists := c.Get(middleware.CtxNonceKey)
	nonceStr, _ := v.(string)
	if !exists || nonceStr == "" {
		// 拿不到 nonce（如 CSP 中间件未挂载）就原样返回，
		// 页面上的占位符属性会被浏览器当作无效 nonce 忽略 —— 不会白屏，只是没 CSP。
		c.Header("Cache-Control", "no-cache")
		_, _ = c.Writer.Write(raw)
		return
	}
	out := bytes.ReplaceAll(raw,
		[]byte(middleware.NoncePlaceholder), []byte(nonceStr))
	c.Header("Content-Type", "text/html; charset=utf-8")
	c.Header("Cache-Control", "no-cache")
	_, _ = c.Writer.Write(out)
}
