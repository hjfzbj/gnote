package handlers

import (
	"database/sql"
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"notes/internal/apierr"
	"notes/internal/auth"
	"notes/internal/middleware"
	"notes/internal/services"
)

// AuthHandler 持有 6.1 五个端点与 5.17.2 探活端点所需的状态。
type AuthHandler struct {
	db      *sql.DB
	secret  string
	cookie  cookieOpts
	limiter *middleware.LoginLimiter
}

type cookieOpts struct {
	Domain string
	Secure bool
}

// NewAuthHandler 构造认证 handler。
func NewAuthHandler(db *sql.DB, secret, cookieDomain string, cookieSecure bool) *AuthHandler {
	return &AuthHandler{
		db:      db,
		secret:  secret,
		cookie:  cookieOpts{Domain: cookieDomain, Secure: cookieSecure},
		limiter: middleware.NewLoginLimiter(5), // 5.1：登录 5 次/分钟
	}
}

// LoginLimiterOf 暴露登录限流器，供路由层把 RateLimit 挂在 login 之前。
//
// 限流器属于 handler 而不是全局：它只保护登录这一个端点（5.1），
// 挂到全局会连 ping 一起限住 —— 而 5.17.2 明确要求 ping 排除在限流之外。
func LoginLimiterOf(h *AuthHandler) *middleware.LoginLimiter { return h.limiter }

// Setup 是 POST /api/auth/setup：首次设置密码（6.1 / 11.4.2）。
//
// **仅当库中无 password_hash 时可调用**，设置成功后端点**永久关闭**（再次调用 409）。
// 本端点**不需要 Cookie 鉴权** —— 此时尚无任何用户。
// 它是首次启动流程的唯一写入端点，遗漏会导致 /setup 页面 404、首次启动卡死。
func (h *AuthHandler) Setup(c *gin.Context) {
	var req struct {
		Password string `json:"password"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		WriteError(c, apierr.New(apierr.InvalidArgument, "请求体格式错误"))
		return
	}
	if err := services.Setup(c.Request.Context(), h.db, req.Password, services.NowISO()); err != nil {
		// 已设置过 → 409（端点永久关闭），不是 401。
		WriteError(c, err)
		return
	}
	c.JSON(http.StatusCreated, apierr.DataBody(gin.H{"initialized": true}))
}

// Status 是 GET /api/auth/status：前端路由守卫用。
//
// 免鉴权 —— 未登录时也要能拿到 `authenticated: false`。
// 首次设置模式下额外返回 `needsSetup: true`，前端据此重定向 /setup。
func (h *AuthHandler) Status(c *gin.Context) {
	st, err := services.LoadUserState(c.Request.Context(), h.db)
	if err != nil {
		WriteError(c, err)
		return
	}
	authenticated := false
	if st.Initialized {
		if _, err := auth.Parse(h.secret, auth.ReadCookie(c)); err == nil {
			authenticated = true
		}
	}
	WriteData(c, gin.H{
		"authenticated": authenticated,
		"needsSetup":    !st.Initialized,
	})
}

// Login 是 POST /api/auth/login。限流由路由层挂载（5 次/分钟 + 连续失败加倍退避）。
func (h *AuthHandler) Login(c *gin.Context) {
	var req struct {
		Password string `json:"password"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		WriteError(c, apierr.New(apierr.InvalidArgument, "请求体格式错误"))
		return
	}
	tv, err := services.Login(c.Request.Context(), h.db, req.Password)
	if err != nil {
		h.limiter.RecordFailure(c.ClientIP())
		switch {
		case errors.Is(err, services.ErrNotInitialized):
			WriteError(c, apierr.New(apierr.InvalidArgument, "尚未设置密码，请先完成 /setup"))
		case errors.Is(err, services.ErrBadPassword):
			// 口令错误一律 401 UNAUTHENTICATED，**不区分"用户不存在"与"密码错"**
			// （第 10 章：避免信息泄露）。本系统是单用户，本来也不存在用户名枚举。
			WriteError(c, apierr.New(apierr.Unauthenticated, "密码错误"))
		default:
			WriteError(c, err)
		}
		return
	}
	h.limiter.Reset(c.ClientIP())

	tok, err := auth.Issue(h.secret, tv, auth.DefaultTTL)
	if err != nil {
		WriteError(c, err)
		return
	}
	// 5.1：默认有效期 30 天。
	auth.SetCookie(c, tok, int(auth.DefaultTTL.Seconds()), h.cookie.Domain, h.cookie.Secure)
	WriteData(c, gin.H{"authenticated": true})
}

// Logout 是 POST /api/auth/logout：清除当前设备 Cookie → 204。
//
// 注意它**不递增 token_version** —— 5.1 明确"登出：清除当前设备 Cookie"，
// 只有改密才让所有设备下线。
func (h *AuthHandler) Logout(c *gin.Context) {
	auth.ClearCookie(c, h.cookie.Domain, h.cookie.Secure)
	WriteNoContent(c)
}

// ChangePassword 是 POST /api/auth/change-password → 204，所有设备下线。
func (h *AuthHandler) ChangePassword(c *gin.Context) {
	var req struct {
		OldPassword string `json:"oldPassword"`
		NewPassword string `json:"newPassword"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		WriteError(c, apierr.New(apierr.InvalidArgument, "请求体格式错误"))
		return
	}
	if err := services.ChangePassword(c.Request.Context(), h.db,
		req.OldPassword, req.NewPassword, services.NowISO()); err != nil {
		if errors.Is(err, services.ErrBadPassword) {
			WriteError(c, apierr.New(apierr.Unauthenticated, "旧密码不正确"))
			return
		}
		WriteError(c, err)
		return
	}
	// token_version 已 +1，当前 Cookie 也随之失效；清掉它让用户立即看到登录页。
	auth.ClearCookie(c, h.cookie.Domain, h.cookie.Secure)
	WriteNoContent(c)
}

// Ping 是 5.17.2 的 GET /api/ping：探活端点，**只校验 Cookie 签名与 exp**，
// 不查库、不校验 token_version。
//
// 必须与 8.1 的长事务（导入 rebuild）彻底解耦 —— 任何一次 DB 读都可能被持写锁阻塞，
// 那会让"服务端活着"被误判为"离线"，进而触发 5.17 的整套离线兜底（用户体验更差）。
//
// 响应 204 且带 `Cache-Control: no-store`（前端也禁止复用上一次结果）。
// 本端点**排除在限流之外** —— 它是保命信号，被限流会造成"服务端活着、客户端永远判定离线"。
func (h *AuthHandler) Ping(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	WriteNoContent(c)
}
