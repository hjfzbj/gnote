// Package web 只做一件事：把 Vite 构建产物（web/dist）在**编译期**编进二进制。
//
// ## 为什么 embed 写在 web 包、而不是 cmd/server/main.go
//
// `//go:embed` 的模式是**相对「所在包的目录」**解析的，且**不允许出现 `..`**。
// 13 章的目录树把入口放在 cmd/server/main.go，若照 11.1 的字面写法
// `//go:embed all:web/dist` 直接写进该文件，编译器会去找
// `cmd/server/web/dist` —— 该路径不存在，于是编译期直接失败：
//
//	pattern all:web/dist: no matching files found
//
// 而 `all:../../web/dist` 又被 embed 规则禁止。因此这里把 embed 下沉到
// `web` 包（模式 `all:dist` 相对本目录正好命中 `web/dist`），
// cmd/server 通过 `import "notes/web"` 取用。语义与 11.1 完全一致：
// 嵌入的仍是 web/dist，二进制依旧自包含。
//
// ## 与 13.1.4 的关系
//
// `web/dist/` 是构建产物且必须被忽略，所以**仓库里不存任何 dist 内容**。
// 目录缺失时本文件同样编译失败（embed 是编译期行为，不是运行时才报错），
// 故 Makefile / scripts/build.sh 在所有构建目标前都先执行 `dist-fallback`
// （`mkdir -p web/dist` + 必要时写入占位 index.html）。
package web

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var distFS embed.FS

// Dist 返回以 web/dist 为根的文件系统（去掉 "dist" 这一层前缀），
// 便于直接 http.FileServer / http.ServeFileFS 使用。
func Dist() fs.FS {
	sub, err := fs.Sub(distFS, "dist")
	if err != nil {
		// fs.Sub 只在 name 不是合法 fs 路径时失败；"dist" 是常量且必然存在，
		// 走到这里说明 embed 本身已损坏，属于不可恢复的构建错误。
		panic("web.Dist: 嵌入的前端产物不可用: " + err.Error())
	}
	return sub
}
