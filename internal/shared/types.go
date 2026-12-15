// Package shared 是 12 章「前后端类型同步」的**后端侧真源**。
//
// 12 章要求：`shared/types.ts` 与 `internal/shared/types.go` 为两份独立定义，
// **手动保持同步**；CI 只比对关键枚举（错误码、`status`、`action`）的常量集合，
// 不做全量类型生成。
//
// 为什么这个文件到 M3.1 才建立、而不是 M2 期间就建：
// 12 章的验收 B 项是「故意改一侧枚举常量 → CI 失败」，即**两侧必须同时存在**
// 才有可比性。M2 期间前端尚未开始（`web/src` 只有 M0 占位组件），先建一侧等于
// 造出第二处漂移源——后端改了、前端还没人引用，比对永远"通过"，反而掩盖问题。
// 故随 15.4 的 M3.1 实现范围（12 章整体交付）一并建立。
//
// **本文件只装"跨端契约"**，即前端必须复刻的枚举与常量。纯后端结构（如
// services 内部的 row 结构）不放在这里，否则会被 CI 的一致性检查扫成
// "前端没有对应项"的假失败。
package shared

// 错误码（3.2）。与 shared/types.ts 的 ErrorCode 必须**逐项相同**。
//
// 值是 apierr 常量的副本而不是引用：apierr 在 internal/ 下，前端无法 import；
// 反过来让 apierr 引用本包也可以，但那会让 apierr 多一层依赖。CI 比对的是
// **字符串集合**，复制是这份契约最直接的写法——代价是改名要改两处，
// 而这正是 CI 检查要拦的事。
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
	Forbidden            = "FORBIDDEN"
	VersionConflict      = "VERSION_CONFLICT"
	TaskLineMoved        = "TASK_LINE_MOVED"
	RateLimited          = "RATE_LIMITED"
	BackupInProgress     = "BACKUP_IN_PROGRESS"
	ImportInProgress     = "IMPORT_IN_PROGRESS"
	DBBusy               = "DB_BUSY"
	DatabaseCorrupt      = "DATABASE_CORRUPT"
	UIDExists            = "UID_EXISTS"
	AlreadyExists        = "ALREADY_EXISTS"
	JobNotFound          = "JOB_NOT_FOUND"
	JobNotCancellable    = "JOB_NOT_CANCELLABLE"
	Internal             = "INTERNAL"
)

// ErrorCodes 是错误码的**全量集合**，供 CI / 验证脚本与前端比对。
//
// 用切片而不是 map：顺序稳定，比对失败时能直接打印"多出 / 少了哪几项"。
var ErrorCodes = []string{
	InvalidArgument,
	UnknownField,
	InvalidCursor,
	NotFound,
	FileTooLarge,
	DiskFull,
	MimeNotAllowed,
	Unauthenticated,
	TokenVersionMismatch,
	Forbidden,
	VersionConflict,
	TaskLineMoved,
	RateLimited,
	BackupInProgress,
	ImportInProgress,
	DBBusy,
	DatabaseCorrupt,
	UIDExists,
	AlreadyExists,
	JobNotFound,
	JobNotCancellable,
	Internal,
}

// 笔记状态（notes.status）。与 shared/types.ts 的 NoteStatus 必须一致。
const (
	StatusActive   = "active"
	StatusArchived = "archived"
	StatusDeleted  = "deleted"
)

// NoteStatuses 是笔记状态的全量集合。
var NoteStatuses = []string{StatusActive, StatusArchived, StatusDeleted}

// 版本历史 / 导入任务的动作枚举。与 shared/types.ts 的 Action 必须一致。
const (
	ActionCreate  = "create"
	ActionUpdate  = "update"
	ActionDelete  = "delete"
	ActionRestore = "restore"
)

// Actions 是动作枚举的全量集合。
var Actions = []string{ActionCreate, ActionUpdate, ActionDelete, ActionRestore}
