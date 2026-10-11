package middleware

// 5.12.3 只读降级态：库一旦在运行期被判定为损坏，非 GET/HEAD 请求一律 503，
// **不再往坏库里写一个字节**（在坏库上继续写会把损坏范围扩大到原本完好的页）。
//
// GET 仍然放行：用户至少要能把内容读出来（5.12.4 第 3 层"纯文本逃生舱"的前提是
// 库还能读）。真正读不动时，读请求自己也会报错，届时由启动自检（quick_check）接管。

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"notes/internal/apierr"
	"notes/internal/db"
)

// ReadOnlyGuard 在只读降级态下拒绝一切写请求。
func ReadOnlyGuard() gin.HandlerFunc {
	return func(c *gin.Context) {
		if !db.IsCorrupted() {
			c.Next()
			return
		}
		m := c.Request.Method
		if m == http.MethodGet || m == http.MethodHead {
			c.Next()
			return
		}
		writeErr(c, apierr.New(apierr.DatabaseCorrupt,
			"数据库已损坏，服务处于只读降级态，写入已被拒绝。请从 backups/ 恢复（见 5.12.4）"))
		c.Abort()
	}
}
