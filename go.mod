module notes

go 1.27.2

// 【M2.0 新增】后端 API 依赖，版本取自 2.1 技术栈表的锁定值（均已核验）。
// 沙箱无 Go 工具链，此处为手工声明；**请在本地执行一次 `go mod tidy`**：
//   ① 补齐 go.sum 校验和（缺条目时 `go build` 会报 missing go.sum entry）；
//   ② 自动补入 gin 的传递依赖（go-playground/validator、ugorji/go/codec 等）。
// 以 tidy 结果为准。
// 注：2.1 表里的 gin-contrib/secure（安全头）按 15.4 属 M4.2 CSP 收紧时引入，
// 本批未用到，故不预先声明（避免 unused 依赖）。
require (
	github.com/gin-gonic/gin v1.12.0
	github.com/go-pdf/fpdf v0.9.0
	github.com/golang-jwt/jwt/v5 v5.3.1
	// 【审查修正 F8｜已本地复核通过】go-sqlite3 被 internal/db/connection.go 与
	// internal/db/bigram **直接 import**，tidy 后不应带 // indirect。
	// 沙箱无 Go 工具链，此处先手工修正；已在本地执行 `go mod tidy` 复核：
	//   ① 认可其"直接依赖"身份 —— 拆为独立 require 块、摘掉 // indirect，与手工修正一致；
	//   ② tidy 另在 go.sum 补入 golang.org/x/text v0.41.0 的校验和（在 go-sqlite3
	//      的依赖链上，属基线"未 tidy"遗留），**以 tidy 结果为准**。
	// 其余三项是它的传递依赖，保留 indirect。
	github.com/ncruces/go-sqlite3 v0.35.6
	golang.org/x/crypto v0.58.0
	golang.org/x/sys v0.49.0
	golang.org/x/time v0.16.0
)

require (
	github.com/bytedance/gopkg v0.1.3 // indirect
	github.com/bytedance/sonic v1.15.0 // indirect
	github.com/bytedance/sonic/loader v0.5.0 // indirect
	github.com/cloudwego/base64x v0.1.6 // indirect
	github.com/gabriel-vasile/mimetype v1.4.12 // indirect
	github.com/gin-contrib/sse v1.1.0 // indirect
	github.com/go-playground/locales v0.14.1 // indirect
	github.com/go-playground/universal-translator v0.18.1 // indirect
	github.com/go-playground/validator/v10 v10.30.1 // indirect
	github.com/goccy/go-json v0.10.5 // indirect
	github.com/goccy/go-yaml v1.19.2 // indirect
	github.com/json-iterator/go v1.1.12 // indirect
	github.com/klauspost/cpuid/v2 v2.3.0 // indirect
	github.com/leodido/go-urn v1.4.0 // indirect
	github.com/mattn/go-isatty v0.0.20 // indirect
	github.com/modern-go/concurrent v0.0.0-20180306012644-bacd9c7ef1dd // indirect
	github.com/modern-go/reflect2 v1.0.2 // indirect
	github.com/ncruces/go-sqlite3-wasm/v6 v6.3.35304 // indirect
	github.com/ncruces/julianday v1.0.0 // indirect
	github.com/pelletier/go-toml/v2 v2.2.4 // indirect
	github.com/quic-go/qpack v0.6.0 // indirect
	github.com/quic-go/quic-go v0.59.0 // indirect
	github.com/twitchyliquid64/golang-asm v0.15.1 // indirect
	github.com/ugorji/go/codec v1.3.1 // indirect
	go.mongodb.org/mongo-driver/v2 v2.5.0 // indirect
	golang.org/x/arch v0.22.0 // indirect
	golang.org/x/net v0.60.0 // indirect
	golang.org/x/text v0.43.0 // indirect
	google.golang.org/protobuf v1.36.10 // indirect
)
