// Command notes-server —— M0 阶段的**占位入口**。
//
// 它存在的唯一目的：让 11.1 的前端 embed、11.2.4 的 tzdata、11.2 的六平台交叉编译
// 链路在 M0 就能被真实编译一遍（否则 13.1.4 的 web/dist 兜底、交叉编译矩阵、
// 产物命名规则都无法验证）。
//
// M2.0 将用 gin 替换这里的 net/http，并接入 5.1 认证、5.17.2 的 GET /api/ping
// 探活端点与 11.4.2 的配置分层；业务逻辑一律不在本文件展开。
package main

import (
	"io/fs"
	"log"
	"net/http"
	"os"

	"notes/web"

	// 11.2.4：Windows 没有 /usr/share/zoneinfo，缺此包 time.LoadLocation 会失败，
	// 日历与写作统计全部错乱。统一 embed（约 +450 KB）让二进制在任意平台自洽。
	_ "time/tzdata"
)

func main() {
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}

	// 11.1：前端产物在编译期嵌入二进制（详见 notes/web 包注释）。
	dist := web.Dist()

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		// 11.1：所有 /api/ 前缀的请求不参与 SPA 回退，避免把接口 404 变成 HTML 页面。
		if len(r.URL.Path) >= 4 && r.URL.Path[:4] == "/api" {
			http.NotFound(w, r)
			return
		}
		serveSPA(w, r, dist)
	})

	log.Printf("notes-server 占位入口监听 http://localhost:%s （M2.0 将接入认证与 API）", port)
	if err := http.ListenAndServe(":"+port, mux); err != nil { //nolint:gosec // 本机自托管，M4.4 统一收口超时
		log.Fatal(err)
	}
}

// serveSPA 先尝试命中真实文件，缺失时回退 index.html，
// 保证 /note/<uid> 直接访问与刷新可用（11.1）。
func serveSPA(w http.ResponseWriter, r *http.Request, dist fs.FS) {
	cleaned := r.URL.Path
	if cleaned == "/" {
		cleaned = "index.html"
	} else {
		cleaned = cleaned[1:] // 去掉前导 '/'
	}
	if f, err := dist.Open(cleaned); err == nil {
		_ = f.Close()
		http.ServeFileFS(w, r, dist, cleaned)
		return
	}
	http.ServeFileFS(w, r, dist, "index.html")
}
