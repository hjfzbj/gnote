// 12 章：前端 shared/types.ts 与后端 internal/shared/types.go 为两份独立定义，
// **手动保持同步**。修改 API 时两端同时更新（Code Review 检查项）。
// CI 只比对关键枚举（错误码、status、action）的常量集合，不做全量类型生成。
//
// 【M3.1】后端侧 `internal/shared/types.go` 已随本批建立，12 章的验收 B 项
// （"故意改一侧枚举常量 → CI 失败"）自此**才真正可比**——此前只有本文件一侧，
// 比对永远通过，反而掩盖漂移。scripts/verify/m31 承担这项比对。

/** 3.2 错误码表。与后端 internal/shared/types.go 的 ErrorCode 集合必须**逐项相同**。 */
export const ErrorCode = {
  INVALID_ARGUMENT: 'INVALID_ARGUMENT',
  UNKNOWN_FIELD: 'UNKNOWN_FIELD',
  INVALID_CURSOR: 'INVALID_CURSOR',
  NOT_FOUND: 'NOT_FOUND',
  FILE_TOO_LARGE: 'FILE_TOO_LARGE',
  DISK_FULL: 'DISK_FULL',
  MIME_NOT_ALLOWED: 'MIME_NOT_ALLOWED',
  UNAUTHENTICATED: 'UNAUTHENTICATED',
  TOKEN_VERSION_MISMATCH: 'TOKEN_VERSION_MISMATCH',
  FORBIDDEN: 'FORBIDDEN',
  VERSION_CONFLICT: 'VERSION_CONFLICT',
  TASK_LINE_MOVED: 'TASK_LINE_MOVED',
  RATE_LIMITED: 'RATE_LIMITED',
  BACKUP_IN_PROGRESS: 'BACKUP_IN_PROGRESS',
  DB_BUSY: 'DB_BUSY',
  DATABASE_CORRUPT: 'DATABASE_CORRUPT',
  UID_EXISTS: 'UID_EXISTS',
  ALREADY_EXISTS: 'ALREADY_EXISTS',
  JOB_NOT_FOUND: 'JOB_NOT_FOUND',
  JOB_NOT_CANCELLABLE: 'JOB_NOT_CANCELLABLE',
  INTERNAL: 'INTERNAL',
} as const

export type ErrorCode = (typeof ErrorCode)[keyof typeof ErrorCode]

/** 笔记状态。与后端 NoteStatuses 必须一致。 */
export const NoteStatus = {
  ACTIVE: 'active',
  ARCHIVED: 'archived',
  DELETED: 'deleted',
} as const

export type NoteStatus = (typeof NoteStatus)[keyof typeof NoteStatus]

/** 版本历史 / 导入任务的动作枚举。与后端 Actions 必须一致。 */
export const Action = {
  CREATE: 'create',
  UPDATE: 'update',
  DELETE: 'delete',
  RESTORE: 'restore',
} as const

export type Action = (typeof Action)[keyof typeof Action]

/** 3 章：成功响应的通用形态（全文搜索是唯一例外，见 6.4）。 */
export interface ApiResponse<T> {
  data: T
  cursor?: string | null
}

export interface ApiError {
  error: {
    code: ErrorCode
    message: string
  }
}

/** 3.1：409 冲突响应额外携带服务端最新内容。 */
export interface VersionConflictPayload {
  error: {
    code: typeof ErrorCode.VERSION_CONFLICT
    message: string
  }
  server: {
    uid: string
    version: number
    title: string
    content: string
    updatedAt: string
  }
}

/**
 * 5.1：认证状态（GET /api/auth/status）。
 *
 * 字段名以**后端实际返回为准**：`authenticated` + `needsSetup`（见
 * internal/handlers/authHandler.go 的 Status）。这里不写 `initialized`——
 * 后端没这个字段，前端按它判定会永远读到 undefined，路由守卫会把
 * "已初始化但未登录"误判成"需要初始化"，把用户送去 /setup（该端点已永久关闭，
 * 于是卡死在 403）。
 */
export interface AuthStatus {
  authenticated: boolean
  needsSetup: boolean
}
