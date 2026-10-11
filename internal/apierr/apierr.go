// Package apierr 集中定义 3.2 的错误码与统一响应体。
//
// 集中定义的原因（3.2 C）：错误码常量必须只有一处，页面组件不得各自 switch 错误码
// （映射只在前端 api/client.ts）。后端同理 —— 散落的字面量会让"漏实现的错误码"
// 永远发现不了，而 3.2 的验收要求每个错误码至少被一条黑盒用例触发过。
package apierr

import "net/http"

// 错误码常量（3.2）。值与 HTTP 状态码的对应关系见 status。
const (
	InvalidArgument      = "INVALID_ARGUMENT"
	UnknownField         = "UNKNOWN_FIELD"
	InvalidCursor        = "INVALID_CURSOR"
	NotFound             = "NOT_FOUND"
	FileTooLarge         = "FILE_TOO_LARGE"
	DiskFull             = "DISK_FULL"
	MimeNotAllowed       = "MIME_NOT_ALLOWED"
	Unauthenticated      = "UNAUTHENTICATED"
	TokenVersionMismatch = "TOKEN_VERSION_MISMATCH"
	// Forbidden 是【审查修正 M2.8-A21】补录的 403 码：CSRF 头缺失专用。
	//
	// 3.2 的 HTTP 状态码表里有「403 无权限」这一行，但 3.2 错误码表**没有**对应的
	// code，导致实现只能借用 UNAUTHENTICATED（401）。见 middleware.CSRF 的说明。
	Forbidden        = "FORBIDDEN"
	VersionConflict  = "VERSION_CONFLICT"
	TaskLineMoved    = "TASK_LINE_MOVED"
	RateLimited      = "RATE_LIMITED"
	BackupInProgress = "BACKUP_IN_PROGRESS"
	DBBusy           = "DB_BUSY"
	// DatabaseCorrupt 是【审查修正 M2.11-B1】补录的 503 码：运行期检测到库损坏。
	//
	// 5.12.3 最后一行要求"任何 SQL 返回 SQLITE_CORRUPT / SQLITE_NOTADB 时，
	// 立即停止写入并置服务为只读降级态，HTTP 层返回 503"。3.2 表内此前没有对应
	// 的 code，而 DB_BUSY 的语义是"后台任务持写锁"（可重试），把"库坏了"
	// 报成可重试会让客户端反复重试 —— 与"绝不在损坏库上重试写入"直接冲突。
	DatabaseCorrupt = "DATABASE_CORRUPT"
	UIDExists       = "UID_EXISTS"
	AlreadyExists   = "ALREADY_EXISTS"
)

// status 是错误码 → HTTP 状态码的**唯一**映射表。
func status(code string) int {
	switch code {
	case InvalidArgument, UnknownField, InvalidCursor, FileTooLarge, MimeNotAllowed:
		return http.StatusBadRequest
	case Unauthenticated, TokenVersionMismatch:
		return http.StatusUnauthorized
	case Forbidden:
		return http.StatusForbidden
	case VersionConflict, TaskLineMoved, UIDExists, BackupInProgress, AlreadyExists:
		return http.StatusConflict
	case RateLimited:
		return http.StatusTooManyRequests
	case DiskFull:
		return http.StatusInsufficientStorage
	case DBBusy, DatabaseCorrupt:
		return http.StatusServiceUnavailable
	case NotFound:
		return http.StatusNotFound
	default:
		return http.StatusInternalServerError
	}
}

// Error 是带错误码的业务错误。handler 只需返回它，由统一中间件转出响应体。
type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

// New 构造一个业务错误。
func New(code, message string) *Error {
	return &Error{Code: code, Message: message}
}

// Status 返回该错误对应的 HTTP 状态码。
func (e *Error) Status() int { return status(e.Code) }

// Body 是统一响应体。
//
// 成功时 Error 为 nil，Data 视端点而定；409 的 VERSION_CONFLICT 额外带 Server
// 字段（3.1：409 必须携带服务端最新内容，否则前端无法渲染冲突对比弹窗）。
type Body struct {
	Error  *Error      `json:"error,omitempty"`
	Data   interface{} `json:"data,omitempty"`
	Server interface{} `json:"server,omitempty"`
}

// ConflictBody 构造 3.1 要求的 409 响应体：错误 + 服务端最新内容。
func ConflictBody(code, message string, server interface{}) Body {
	return Body{
		Error:  New(code, message),
		Server: server,
	}
}

// ErrBody 构造普通错误响应体。
func ErrBody(code, message string) Body {
	return Body{Error: New(code, message)}
}

// DataBody 构造成功响应体。
func DataBody(data interface{}) Body {
	return Body{Data: data}
}

// ListBody 是 3.3 的通用成功形态 `{ data, cursor }`。
//
// **末页 cursor 必须为 null**（3.3 的 B 级验收），故这里不能给 Cursor 加
// omitempty —— 加了就没这个字段，前端读到的是 undefined 而不是 null。
type ListBody struct {
	Data   interface{} `json:"data"`
	Cursor *string     `json:"cursor"`
}

// NewListBody 构造列表响应体。
func NewListBody(data interface{}, cursor *string) ListBody {
	return ListBody{Data: data, Cursor: cursor}
}
