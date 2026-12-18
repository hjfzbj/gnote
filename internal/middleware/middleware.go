// Package middleware 实现 5.1 的鉴权、CSRF 防护与限流，以及统一错误处理。
//
// 中间件的**装配顺序**见 routes/router.go：日志 → 安全头 → 统一错误处理 →
// 鉴权 / CSRF / 限流按路由分组挂载。
package middleware

import (
	"context"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"golang.org/x/time/rate"

	"notes/internal/apierr"
	"notes/internal/auth"
)

// ClientHeader 是 5.1.1 的 CSRF 第二道防线：所有非 GET/HEAD 的 /api/* 请求必须携带它。
//
// 跨站表单 / AJAX **无法设置自定义头**（会被 CORS 预检拦截），
// 因此这一条能挡住 SameSite 之外的攻击面。
const ClientHeader = "X-Notes-Client"

// Auth 校验 Cookie 签名、exp 与 **token_version 与库中值一致**（5.1 路由保护）。
//
// 返回 401 的两种码要分清：
//   - 无 Cookie / 签名无效 / 过期 → UNAUTHENTICATED
//   - tv 与库中 token_version 不一致（已改密）→ TOKEN_VERSION_MISMATCH
//
// 前端据此区分"该去登录"与"被踢下线"（4.x）。
func Auth(secret string, tokenVersionFn func(ctx context.Context) (int, error)) gin.HandlerFunc {
	return func(c *gin.Context) {
		claims, err := auth.Parse(secret, auth.ReadCookie(c))
		if err != nil {
			writeErr(c, apierr.New(apierr.Unauthenticated, "未认证或令牌已过期"))
			return
		}
		tv, err := tokenVersionFn(c.Request.Context())
		if err != nil {
			// 【审查修正 F7】错误本身已是 *apierr.Error 时**原样传播**，不要一律包成
			// 503 DB_BUSY。例如"库中尚无用户"是 401 UNAUTHENTICATED，被吞成 503 且
			// 消息改成"无法读取用户状态"会让排障方向跑偏。
			if ae, ok := err.(*apierr.Error); ok {
				writeErr(c, ae)
				return
			}
			writeErr(c, apierr.New(apierr.DBBusy, "无法读取用户状态"))
			return
		}
		if claims.TV != tv {
			writeErr(c, apierr.New(apierr.TokenVersionMismatch, "密码已修改，请重新登录"))
			return
		}
		c.Set("token_version", tv)
		c.Next()
	}
}

// AuthLite 只校验**签名与 exp**，不查库、不校验 token_version。
//
// 专供 5.17.2 的 GET /api/ping 探活端点：探活必须与 8.1 的长事务（导入 rebuild）
// 彻底解耦 —— 任何一次 DB 读都可能被持写锁阻塞，那会让"服务端活着"被误判为"离线"。
// token_version 的校验留给正常业务请求（那里已有 401 TOKEN_VERSION_MISMATCH）。
func AuthLite(secret string) gin.HandlerFunc {
	return func(c *gin.Context) {
		if _, err := auth.Parse(secret, auth.ReadCookie(c)); err != nil {
			writeErr(c, apierr.New(apierr.Unauthenticated, "未认证或令牌已过期"))
			return
		}
		c.Next()
	}
}

// CSRF 校验非 GET/HEAD 请求携带 X-Notes-Client: 1（5.1.1）。
func CSRF() gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.Method == http.MethodGet || c.Request.Method == http.MethodHead {
			c.Next()
			return
		}
		if c.GetHeader(ClientHeader) == "" {
			// 【审查修正 M2.8-A21】这里必须是 **403 FORBIDDEN**，不是 401。
			//
			// 方案书 5.1.1 的正文写"缺失返回 401"，而 10 章验收 B① 写"→ 403"，
			// 两者冲突。按行业标准取 403：
			//
			//   ① RFC 7235：401 表示"缺少/无效的身份凭证"且**必须**带
			//      WWW-Authenticate；走到这里的请求 Cookie 是合法的、已通过 Auth，
			//      它是"被拒绝"而不是"未认证"。
			//   ② 主流实现的口径一致：Django 的 CsrfViewMiddleware、gorilla/csrf、
			//      Go 生态的 csrf 中间件一律返回 403。
			//   ③ 401 会造成**真实的可用性伤害**：前端按 4.x/5.17 的约定，401 意味着
			//      "该去登录"（或被踢下线），于是把一个登录态完全正常的用户登出；
			//      而重新登录也修不好这个问题，只会形成登录循环，并可能丢掉编辑器里
			//      尚未保存的内容。403 才正确表达"这个请求被拒绝，别这么重试"。
			//   ④ 同一条验收还要求"未登录读附件 → 401"，说明作者是刻意区分两者的。
			writeErr(c, apierr.New(apierr.Forbidden, "缺少 X-Notes-Client 头"))
			return
		}
		c.Next()
	}
}

// ── 登录限流（5.1） ────────────────────────────────────────────────────

// LoginLimiter 登录端点限流：按来源 IP **5 次/分钟**，触发返回 429 带 Retry-After；
// 连续 10 次失败后对该 IP **加倍退避**（内存计数，无需持久化）。
type LoginLimiter struct {
	mu        sync.Mutex
	perIP     map[string]*ipState
	perMin    int // 每分钟允许次数（5.1：5）
	failMax   int // 连续失败达此值后开始加倍退避
	lastSweep time.Time
}

type ipState struct {
	lim     *rate.Limiter
	fails   int
	backoff time.Duration // 当前退避时长，0 表示未退避
	until   time.Time     // 退避截止时刻
}

// NewLoginLimiter 构造限流器。perMinute 是允许的每分钟次数（5.1 为 5）。
func NewLoginLimiter(perMinute int) *LoginLimiter {
	if perMinute <= 0 {
		perMinute = 5
	}
	return &LoginLimiter{
		perIP:   make(map[string]*ipState),
		perMin:  perMinute,
		failMax: 10,
	}
}

// Allow 判定该 IP 本次是否放行。
//
// 返回值：ok（是否放行）、retryAfter（需等待的秒数，仅 !ok 时有意义）。
func (l *LoginLimiter) Allow(ip string) (bool, int) {
	l.mu.Lock()
	defer l.mu.Unlock()

	now := time.Now()
	// B9：顺手清理完全空闲的 IP 状态。每个 IP 一个 rate.Limiter + 退避字段，
	// 长期运行下会随来源 IP 单调增长（NAT / 扫描器 / 爬虫都在制造新 IP）。
	// 不用独立 ticker goroutine：测试里会留下永不停止的定时器，且服务关闭时
	// 还要额外管理生命周期；挂在 Allow 上每分钟最多扫一次，代价可忽略。
	l.sweepLocked(now)

	st, ok := l.perIP[ip]
	if !ok {
		// rate.Every 控制补充间隔，burst 允许一次突发（首次登录连点几次不该被拒）。
		st = &ipState{lim: rate.NewLimiter(
			rate.Every(time.Minute/time.Duration(l.perMin)), l.perMin)}
		l.perIP[ip] = st
	}

	// 退避期内一律拒绝。
	if !st.until.IsZero() && now.Before(st.until) {
		return false, int(time.Until(st.until).Seconds()) + 1
	}
	st.until = time.Time{}

	if !st.lim.Allow() {
		return false, 60
	}
	return true, 0
}

// sweepLocked 删除完全空闲的 IP 状态（调用方持锁）。
//
// 判据必须同时满足：没有失败计数、没有退避、没有未到期的封禁、令牌桶已回满。
// 只按"最后一次访问时间"清会让正在退避的 IP 提前解禁；只看 tokens 会漏掉
// 处于 backoff 但近期没请求的 IP。
func (l *LoginLimiter) sweepLocked(now time.Time) {
	if !l.lastSweep.IsZero() && now.Sub(l.lastSweep) < time.Minute {
		return
	}
	l.lastSweep = now
	for ip, st := range l.perIP {
		if st.fails != 0 || st.backoff != 0 {
			continue
		}
		if !st.until.IsZero() && now.Before(st.until) {
			continue
		}
		// 令牌桶未回满说明这一分钟内还有请求，保留。
		if st.lim.Tokens() < float64(l.perMin) {
			continue
		}
		delete(l.perIP, ip)
	}
}

// RecordFailure 记录一次失败；连续达到上限后启动/加倍退避。
func (l *LoginLimiter) RecordFailure(ip string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	st, ok := l.perIP[ip]
	if !ok {
		return
	}
	st.fails++
	if st.fails < l.failMax {
		return
	}
	// 加倍退避：从 1 分钟起，每再触发一轮翻一倍。
	if st.backoff == 0 {
		st.backoff = time.Minute
	} else {
		st.backoff *= 2
	}
	const maxBackoff = 30 * time.Minute
	if st.backoff > maxBackoff {
		st.backoff = maxBackoff
	}
	st.until = time.Now().Add(st.backoff)
}

// Reset 登录成功后清空失败计数与退避。
func (l *LoginLimiter) Reset(ip string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	st, ok := l.perIP[ip]
	if !ok {
		return
	}
	st.fails = 0
	st.backoff = 0
	st.until = time.Time{}
}

// RateLimit 把限流器挂成 Gin 中间件，供登录端点使用。
func RateLimit(l *LoginLimiter) gin.HandlerFunc {
	return func(c *gin.Context) {
		ok, retryAfter := l.Allow(c.ClientIP())
		if !ok {
			c.Header("Retry-After", strconv.Itoa(retryAfter))
			writeErr(c, apierr.New(apierr.RateLimited, "请求过于频繁，请稍后再试"))
			return
		}
		c.Next()
	}
}

// ── 统一错误响应 ───────────────────────────────────────────────────────

// writeErr 把业务错误转成 3.2 的统一响应体并中止链路。
func writeErr(c *gin.Context, err error) {
	ae, ok := err.(*apierr.Error)
	if !ok {
		// 未归类的一律 500，且**不回显内部错误**（第 10 章：不得泄露实现细节）。
		ae = apierr.New("INTERNAL", "服务器内部错误")
	}
	c.AbortWithStatusJSON(ae.Status(), apierr.ErrBody(ae.Code, ae.Message))
}
