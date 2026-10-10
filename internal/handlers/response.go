// Package handlers 是 HTTP 层：参数校验、调用 services、组装响应。
//
// **业务逻辑一律不在这里**（routes 只注册、services 只做业务、handlers 只做编排），
// 这样 13 章的目录树分工才不会退化成一个个巨型文件。
package handlers

import (
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"notes/internal/apierr"
)

// WriteError 把 error 转成 3.2 的统一响应体。
//
// 未归类的一律 500 且**不回显内部错误**（第 10 章：不得泄露实现细节给客户端）。
func WriteError(c *gin.Context, err error) {
	ae, ok := err.(*apierr.Error)
	if !ok {
		ae = apierr.New("INTERNAL", "服务器内部错误")
	}
	c.JSON(ae.Status(), apierr.ErrBody(ae.Code, ae.Message))
}

// WriteData 输出成功响应体（200）。
func WriteData(c *gin.Context, data interface{}) {
	c.JSON(http.StatusOK, apierr.DataBody(data))
}

// WriteCreated 输出 201。
func WriteCreated(c *gin.Context, data interface{}) {
	c.JSON(http.StatusCreated, apierr.DataBody(data))
}

// WriteNoContent 输出 204（登出、删除等）。
func WriteNoContent(c *gin.Context) {
	c.Status(http.StatusNoContent)
}

// WriteConflict 输出 3.1 要求的 409：错误 + 服务端最新内容。
func WriteConflict(c *gin.Context, code, message string, server interface{}) {
	c.JSON(http.StatusConflict, apierr.ConflictBody(code, message, server))
}

// ParseID 解析路径参数中的整数 id（管理对象一律用自增 id，见 7.3）。
// 非法时返回 0 并写出 400，调用方直接 return。
func ParseID(c *gin.Context, key string) (int64, bool) {
	raw := c.Param(key)
	if raw == "" {
		WriteError(c, apierr.New(apierr.InvalidArgument, "缺少 "+key))
		return 0, false
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		WriteError(c, apierr.New(apierr.InvalidArgument, key+" 必须是正整数"))
		return 0, false
	}
	return id, true
}
