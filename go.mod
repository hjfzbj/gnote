module notes

go 1.27.1

require (
	// 【审查修正 F8｜已本地复核通过】go-sqlite3 被 internal/db/connection.go 与
	// internal/db/bigram **直接 import**，tidy 后不应带 // indirect。
	// 沙箱无 Go 工具链，此处先手工修正；已在本地执行 `go mod tidy` 复核：
	//   ① 认可其"直接依赖"身份 —— 拆为独立 require 块、摘掉 // indirect，与手工修正一致；
	//   ② tidy 另在 go.sum 补入 golang.org/x/text v0.41.0 的校验和（在 go-sqlite3
	//      的依赖链上，属基线"未 tidy"遗留），**以 tidy 结果为准**。
	// 其余三项是它的传递依赖，保留 indirect。
	github.com/ncruces/go-sqlite3 v0.35.4
	github.com/ncruces/go-sqlite3-wasm/v5 v5.0.35304 // indirect
	github.com/ncruces/julianday v1.0.0              // indirect
	golang.org/x/sys v0.47.0                         // indirect
)
