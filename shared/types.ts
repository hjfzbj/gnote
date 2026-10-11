// 12 章：前端 shared/types.ts 与后端 internal/shared/types.go 为两份独立定义，
// **手动保持同步**。修改 API 时两端同时更新（Code Review 检查项）。
// CI 只比对关键枚举（错误码、status、action）的常量集合，不做全量类型生成。
//
// 【审查修正 M2.6-R13｜口径归口说明】`internal/shared/types.go` **目前尚不存在**
// （12 章要求的这一份随 M3.1 一并建立，见 15.4 的 M3.1 实现范围）。在此之前：
//   · 错误码常量集合的后端真源 = internal/apierr/apierr.go；
//   · preferences key 集合的后端真源 = internal/services/prefStore.go 的 prefKeys；
//   · 字数统计口径的真源 = shared/count.ts（本目录，前后端各自实现等价逻辑）。
// 本批（M2.6 / M2.9）不新建 internal/shared/types.go —— 那属于 12 章的整体交付，
// 提前建一个只装一部分类型的文件反而会成为第二处漂移源。

/** 3.2 错误码表。与后端 internal/apierr/apierr.go 必须一致。 */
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
