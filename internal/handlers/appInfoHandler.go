package handlers

import (
	"github.com/gin-gonic/gin"

	"notes/internal/version"
)

// AppInfoHandler 提供应用级运行期元数据（版本号 / 发布通道）。
//
// 与 versionHandler.go 的「笔记历史版本」是完全不同的两件事：
// 那个是 notes 表的乐观锁与快照，这里是整个应用自身的 SemVer。
type AppInfoHandler struct{}

// NewAppInfoHandler 构造应用信息 handler。
func NewAppInfoHandler() *AppInfoHandler { return &AppInfoHandler{} }

// Info 返回版本号与发布通道。
//
// 必须挂在需鉴权的 api 组内：登录页是唯一免鉴权可见的页面，预览版发布后
// 它对匿名访问者保持零部署信息；版本号只给已登录用户（设置 → 关于）看。
func (h *AppInfoHandler) Info(c *gin.Context) {
	WriteData(c, gin.H{
		"name":       "Notes",
		"version":    version.Version,
		"core":       version.Core(),
		"channel":    version.Channel(),
		"prerelease": version.IsPrerelease(),
	})
}
