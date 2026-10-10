// Package auth 实现 5.1 的口令与令牌：bcrypt 哈希、HS256 JWT 签发/校验、
// 以及 5.1.1 的 Cookie 构造（SameSite=Strict + httpOnly）。
//
// **本包只做"签名与过期"这一层，不查库**：token_version 的一致性由中间件查库比对
// （5.1 路由保护）。这样 5.17.2 的 GET /api/ping 探活端点可以只调 Parse ——
// 它与 8.1 的长事务（导入 rebuild）彻底解耦，任何一次 DB 读都可能被牵连。
package auth

import (
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"golang.org/x/crypto/bcrypt"
)

// CookieName 是承载 JWT 的 Cookie 名。
const CookieName = "auth_token"

// DefaultTTL 是 5.1 的默认有效期（30 天）。
const DefaultTTL = 30 * 24 * time.Hour

// bcryptCost 固定为 12（5.1 C 级验收项）。
const bcryptCost = 12

// Claims 是本项目使用的 JWT 声明集。
//
// tv（token_version）是 5.1 的关键设计：JWT 无状态，改密后仅换 secret 不足以让
// 已签发 token 失效，**必须递增 token_version** 并在每次请求时与库中值比对。
type Claims struct {
	TV int `json:"tv"`
	jwt.RegisteredClaims
}

// Issue 签发一个 HS256 token。
func Issue(secret string, tokenVersion int, ttl time.Duration) (string, error) {
	if ttl <= 0 {
		ttl = DefaultTTL
	}
	now := time.Now()
	claims := Claims{
		TV: tokenVersion,
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   "owner", // 单用户系统，sub 固定
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(ttl)),
		},
	}
	tok := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	signed, err := tok.SignedString([]byte(secret))
	if err != nil {
		return "", fmt.Errorf("签发令牌失败: %w", err)
	}
	return signed, nil
}

// ErrInvalidToken 是所有令牌校验失败的统一包装，便于调用方转为 401。
var ErrInvalidToken = errors.New("令牌无效")

// Parse 只做**签名与 exp 校验**，不查库、不校验 token_version。
//
// 必须显式限制算法为 HS256（jwt.WithValidMethods）：否则攻击者可把 alg 改成 none
// 或换成对称/非对称混淆的写法绕过签名（第 10 章安全清单）。
func Parse(secret, tokenString string) (*Claims, error) {
	if tokenString == "" {
		return nil, ErrInvalidToken
	}
	claims := &Claims{}
	_, err := jwt.ParseWithClaims(tokenString, claims, func(*jwt.Token) (interface{}, error) {
		return []byte(secret), nil
	}, jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Name}))
	if err != nil {
		return nil, ErrInvalidToken
	}
	return claims, nil
}

// Hash 生成 bcrypt 哈希（cost 12）。
func Hash(password string) (string, error) {
	b, err := bcrypt.GenerateFromPassword([]byte(password), bcryptCost)
	if err != nil {
		return "", fmt.Errorf("生成密码哈希失败: %w", err)
	}
	return string(b), nil
}

// Verify 比对明文与哈希。
func Verify(hash, password string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
}

// SetCookie 按 5.1.1 写入鉴权 Cookie。
//
// SameSite=Strict 是 CSRF 双保险的第一道（第二道是 X-Notes-Client 自定义头）。
// secure **不能硬编码**：局域网 HTTP 部署时必须显式设为 false，
// 否则浏览器不回传 Cookie，表现为"密码正确但登不进去"。
func SetCookie(c *gin.Context, token string, maxAge int, domain string, secure bool) {
	c.SetSameSite(http.SameSiteStrictMode)
	c.SetCookie(CookieName, token, maxAge, "/", domain, secure, true)
}

// ClearCookie 清除当前设备的 Cookie（登出）。
func ClearCookie(c *gin.Context, domain string, secure bool) {
	c.SetSameSite(http.SameSiteStrictMode)
	c.SetCookie(CookieName, "", -1, "/", domain, secure, true)
}

// ReadCookie 取出请求中的令牌，缺失返回空串（由调用方判 401）。
func ReadCookie(c *gin.Context) string {
	if v, err := c.Cookie(CookieName); err == nil {
		return v
	}
	return ""
}
