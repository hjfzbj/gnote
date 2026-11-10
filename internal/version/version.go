// Package version 是全应用版本号的**唯一真源**（SemVer 2.0.0）。
//
// 为什么前后端不各自维护版本号：本项目的 web/dist 在构建期由 `//go:embed`
// 嵌进同一个二进制，用户部署的是**一个产物**，一次升级必然同时换掉前后端。
// 前后端分别发版只适用于二者独立部署、可错峰滚动升级的形态（SaaS、微前端、
// 后端多版本灰度）。在这里拆成两个版本号只会制造「前端 1.0.0-rc.2 +
// 后端 1.0.0-rc.1」这种无法解释、也无法复现的组合。
//
// 故：应用只有一个版本号，本文件是唯一可写点。`web/package.json` 的 version
// 仅是 npm 私有包（private: true，从不发布）的元数据，必须与此处逐字一致，
// 由 `check_p` 的静态判据把关；`/api/version` 与备份 manifest.json 都从这里读，
// 不允许任何第二份硬编码。
//
// 预发布版本规则（SemVer 2.0.0 §9，见 README「版本与发布」）：
//   - RC 阶段每修复一个 bug → 递增预发布序号：1.0.0-rc.1 → rc.2 → rc.3
//     （预发布版本之间不比较 PATCH，rc.N 才是这个阶段的最小可辨识单位）
//   - 正式发布 → 去掉预发布后缀：1.0.0-rc.N → 1.0.0
//   - 正式版之后每修复一个 bug → 递增修订号 PATCH：1.0.0 → 1.0.1
//   - 新增向后兼容功能 → MINOR；不兼容变更 → MAJOR
//
// 每次递增必须同步写 CHANGELOG.md，并同步 `web/package.json` /
// `web/package-lock.json` / `web/public/manifest.json`。
package version

import "strings"

// Version 是当前应用版本。
//
// 构建时可用 `-ldflags "-X notes/internal/version.Version=..."` 覆盖；
// 但默认开发态也必须是合法 SemVer —— "单一真源"不等于"源码里没有版本"，
// 恰恰相反：本地 `go run` 跑出来的版本也必须能被 /api/version 正确报告。
var Version = "1.0.0-rc.3"

// PrereleasePrefix 是本项目采用的预发布标识（Release Candidate）。
const PrereleasePrefix = "rc."

// IsPrerelease 报告当前是否为预发布版本。
func IsPrerelease() bool {
	return strings.Contains(Version, "-")
}

// Channel 返回发布通道：rc / stable。
func Channel() string {
	if IsPrerelease() {
		return "rc"
	}
	return "stable"
}

// Core 返回不含预发布后缀与构建元数据的 X.Y.Z 部分。
func Core() string {
	s := Version
	if i := strings.IndexAny(s, "-+"); i >= 0 {
		s = s[:i]
	}
	return s
}
