// 12 章：前端 shared/types.ts 与后端 internal/shared/types.go 为两份独立定义，
// **手动保持同步**。修改 API 时两端同时更新（Code Review 检查项）。
// CI 只比对关键枚举（错误码、status、action）的常量集合，不做全量类型生成。

/** 3.2 错误码表。与后端 internal/shared/types.go 必须一致。 */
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
  VERSION_CONFLICT: 'VERSION_CONFLICT',
  TASK_LINE_MOVED: 'TASK_LINE_MOVED',
  RATE_LIMITED: 'RATE_LIMITED',
  BACKUP_IN_PROGRESS: 'BACKUP_IN_PROGRESS',
  DB_BUSY: 'DB_BUSY',
  UID_EXISTS: 'UID_EXISTS',
} as const

export type ErrorCode = (typeof ErrorCode)[keyof typeof ErrorCode]

/** 笔记状态。 */
export const NoteStatus = {
  ACTIVE: 'active',
  ARCHIVED: 'archived',
  DELETED: 'deleted',
} as const

export type NoteStatus = (typeof NoteStatus)[keyof typeof NoteStatus]

/** 版本历史 / 导入任务的动作枚举。 */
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
