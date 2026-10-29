package middleware

// 第 10 章：CSP（M4.2 收紧为 nonce 方案）。
//
// 为什么不用 gin-contrib/secure：它要在 go.mod 新增直接依赖，而本阶段的目标是
// **零新增依赖**地把 CSP 立起来 —— CSP 本身只是一行响应头加一个占位符替换，
// 引入一个"安全头全家桶"会让 go.sum 多出十余条传递依赖，且它默认开启的
// HSTS / X-FrameOptions 等项需要逐项复核是否会与本项目的原生运行形态
// （11.4.1：无反向代理、HTTP 直连）冲突。自研 30 行能说清每一条指令的取舍。
//
// **不启用 'unsafe-eval'**（第 10 章明文）：自研 fence renderer + Shiki core
// 与 Mermaid 均不需要运行时 eval。若将来某依赖必须 unsafe-eval，视为
// **该依赖不适用的信号**，按 2.5 走回退路径，而不是放开 CSP。
//
// ── 【第五十六轮】补 'wasm-unsafe-eval'，这是一个真实线上缺陷的修复 ──────────
//
// 现场：打开含代码块与 Mermaid 的笔记 → 预览里**代码块没有配色、流程图是源码**，
// 且控制台**一条错误都没有**（被 NotePreview 的 catch 吞掉）。
//
// 根因：Shiki 的 Oniguruma 引擎是编译成 **WebAssembly** 的。按 CSP 规范，
// WebAssembly 的编译/实例化属于"脚本来源"，需要 `'unsafe-eval'` 或它的**专用窄
// 端口** `'wasm-unsafe-eval'`；两者都没有时编译器直接拒绝，`createHighlighterCore`
// 的 promise reject。而 `enhance()` 里它是**第一步**，reject 之后 Mermaid 与公式
// 回填整段没跑到 —— 于是一个指令缺失让三件事一起静默失效。
//
// 为什么不写 `'unsafe-eval'`：那一条会同时放开 `eval` / `new Function` /
// `setTimeout("字符串")`，等于把 CSP 挡 XSS 的能力还回去一大半。`'wasm-unsafe-eval'`
// 只放开 **WebAssembly 编译**，JS 动态求值仍然被禁 —— 这正是它的存在意义。
// 浏览器支持：Chrome/Edge 97+、Safari 15.4+、Firefox 102+。更旧的内核（例如用户
// 那台 UA 为 Chrome 91 的设备）不认识这条指令，wasm 仍被拦，此时 Shiki 高亮
// 降级为纯文本 —— 正文与其余增强照常，属于可接受的有序降级。
//
// 判据：check_p 的 P225 断言 script-src 含 'wasm-unsafe-eval' 且**不含**未加
// 前缀的 'unsafe-eval'。

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/gin-gonic/gin"
)

// CtxNonceKey 是 nonce 在 gin.Context 中的键名（供 serveSPA 取用）。
const CtxNonceKey = "csp_nonce"

// NoncePlaceholder 是 web/index.html 里的占位符，构建产物中同样保留，
// 由 serveSPA 在返回前替换成真 nonce。
//
// 用不可能出现在正常 HTML 里的形态（两侧双下划线 + 全大写），避免误替换。
const NoncePlaceholder = "__CSP_NONCE__"

// NewNonce 生成 16 字节（32 个 hex 字符）的随机 nonce。
//
// 每个请求都换：**固定 nonce 等于没有 CSP** —— 攻击者只要从任意一次响应里
// 抄到它，就能给注入的脚本带上合法 nonce。crypto/rand 失败时不应静默降级成
// 空串（那会让 `nonce-` 变成空指令、策略失效），故直接返回错误由调用方处理。
func NewNonce() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("生成 CSP nonce 失败: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// CSP 下发 Content-Security-Policy 响应头，并把 nonce 放进 Context。
//
// 只给 HTML 导航下发（脚本/样式/图片等静态资源不需要 CSP，且给每个 chunk
// 都加头是纯粹的带宽浪费）。判定依据是请求的 Accept 是否含 text/html。
func CSP() gin.HandlerFunc {
	return func(c *gin.Context) {
		nonce, err := NewNonce()
		if err != nil {
			// CSP 自身故障不应阻断服务：宁可这一帧没有 CSP，也不能让整个应用打不开。
			// 但必须留下日志 —— 静默降级成"没有 CSP"是最难排查的一类失效。
			c.Header("X-CSP-Status", "nonce-generation-failed")
			c.Next()
			return
		}
		c.Set(CtxNonceKey, nonce)

		// 只对 HTML 下发：静态资源带 CSP 无意义，且每个 chunk 都加头纯属浪费带宽。
		if strings.Contains(c.GetHeader("Accept"), "text/html") {
			c.Header("Content-Security-Policy", policy(nonce))
		}
		c.Next()
	}
}

// policy 组装 CSP 指令串。
//
// 逐条给出理由，改任何一条前先读这里的注释 —— CSP 的破坏性极强，
// 一条写错就是"整个应用白屏"，而白屏的报错信息通常完全指不到 CSP。
func policy(nonce string) string {
	return strings.Join([]string{
		// 兜底：未声明的指令类型一律只允许同源。
		"default-src 'self'",

		// 脚本：同源 + 本请求的 nonce。**不含 'unsafe-eval'**（第 10 章明文）。
		// 也不含 'unsafe-inline' —— 这正是 M4.2 收紧的目标：内联的 FOUC 脚本
		// 已带 nonce 占位符（web/index.html），不再需要放开全部内联脚本。
		//
		// 'wasm-unsafe-eval' 只放开 WebAssembly 编译（Shiki 的 Oniguruma 引擎
		// 是 wasm），不放开 JS 的 eval / new Function。缺它时高亮与流程图会
		// 一起静默失效，理由见文件头的第五十六轮记录。
		"script-src 'self' 'nonce-" + nonce + "' 'wasm-unsafe-eval'",

		// 样式：同源 + 'unsafe-inline'。**这是有意保留的妥协，不是遗漏**：
		// Shiki 代码高亮与 Mermaid 图都在运行时生成**内联 style 属性**，
		// 而 nonce 只作用于 <style>/<link> 标签、管不到 style 属性；
		// 收紧后代码高亮与流程图会全部失去配色（功能仍在，但视觉残缺）。
		// 行业口径（GitHub / Notion 的 CSP）同样保留 style 的 unsafe-inline：
		// XSS 的主要载荷是脚本，收紧 script-src 已挡住可执行的部分。
		"style-src 'self' 'unsafe-inline'",

		// 图片：附件走同源的 /api/attachments；预览与图床会用到 data: 与 blob:。
		"img-src 'self' data: blob:",

		// 字体：Shiki / KaTeX 会把 woff2 以 data: 内联进产物。
		"font-src 'self' data:",

		// 连接：只与同源 API 通信（11.6：没有跨设备同步，也不接第三方）。
		// 允许 blob: 是给 Web Worker 用的（Mermaid 的布局计算）。
		"connect-src 'self' blob:",

		// 禁止插件类内容（PDF 内嵌等），本项目无此需求。
		"object-src 'none'",

		// 防 <base> 劫持：攻击者插一个 base 标签就能让相对路径的资源全指向外站。
		"base-uri 'self'",

		// 禁止被 iframe 嵌套（无反向代理的原生运行形态下没有合法嵌套方）。
		"frame-ancestors 'none'",

		// 表单只能提交到同源，防数据外泄。
		"form-action 'self'",
	}, "; ")
}
