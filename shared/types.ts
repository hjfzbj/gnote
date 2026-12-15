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
  IMPORT_IN_PROGRESS: 'IMPORT_IN_PROGRESS',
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

/** 5.2.1 列表项的标签引用（每页一次批量二次查询后归并，禁止 JOIN）。 */
export interface NoteTagRef {
  id: number
  name: string
  color?: string
}

/**
 * 5.2.1 四份模板的统一字段。卡片所需的摘要 / 状态徽标 / 图标 / 封面全部在此，
 * 前端**不得**为展示这些字段而二次查询（5.2.1 明令禁止）。
 *
 * 【M3.2】与后端 internal/services/noteService.go 的 NoteListItem 逐字段对应。
 * 12 章：两份定义手动同步，改动 API 时两端同时更新。
 */
export interface NoteListItem {
  id: number
  uid: string
  title: string
  excerpt: string
  isPinned: boolean
  isFavorite: boolean
  isArchived: boolean
  /** 缺失时为 null（SQL NULL），前端按"无图标"处理。 */
  icon: string | null
  cover: string | null
  folderId: number | null
  createdAt: string
  updatedAt: string
  version: number
  tags: NoteTagRef[]
  /**
   * 映射日期（`YYYY-MM-DD`）——**只有每日笔记列表**（`GET /api/notes?daily=1`）
   * 才会带上这个字段（后端在该模式下多 SELECT 一列）。
   *
   * 为什么需要它：每日笔记的标题允许用户自由改（行业口径），而标题一改，
   * 列表里就再没有任何东西说明"这是哪一天"。日期是 `daily_notes` 映射里的
   * 客观事实，与标题无关，故单列回传。
   */
  dailyDate?: string
  /**
   * 手动排序的位置值 —— **只有 `sort=manual` 模式**才会下发（后端在该模式下
   * 多 SELECT 一列，`omitempty`）。
   *
   * 【第四十轮】语义是**视图内**位置：同一个 view_key（全部笔记 / 某文件夹 /
   * 某标签 / 收藏 / 归档）内的一条序，跨视图互不相干（见 migrations/006）。
   * 未在视图内排过的笔记，下发的值是 `note_id + 1e9` 的兜底值 —— 它保证
   * "未排序的整体排在已排序后面"且严格单调（游标不重不漏），但**不是**真实
   * 存储值，不要拿它做区间推理。
   *
   * 前端**不参与位置计算**：视图内中点插入 / 该视图重排全在服务端，reorder 只
   * 传前后邻居 uid。这个字段的用途只有两个：① 判据核对（acc-ui26 读它确认
   * 视图级别没有互相干扰）；② 调试。列表顺序由数组下标表达，渲染不读它。
   */
  position?: number
}

/**
 * 4.3.2 / 5.16：列表视图模式。
 *
 * **默认值只有一个 `card`，不按设备形态区分**（5.2 / 7.4 一致）。桌面窄列
 * 的紧凑样式是**渲染层按容器宽度自动降级**，不是另一个默认值——把自适应
 * 写成"桌面默认紧凑"会让跨设备同步的 preference 无法表达。
 */
export const ListViewMode = {
  CARD: 'card',
  LIST: 'list',
  COMPACT: 'compact',
} as const

export type ListViewMode = (typeof ListViewMode)[keyof typeof ListViewMode]

/**
 * 4.10：列表筛选 chip。
 *
 * 语义必须写死（4.10 原表）：列表 SQL 恒带 `is_archived = 0 AND deleted_at IS NULL`，
 * 因此"全部"= 不含归档、不含回收站；"归档"是**唯一**能看到归档笔记的入口。
 */
export const ListFilter = {
  ALL: 'all',
  FAVORITE: 'favorite',
  PINNED: 'pinned',
  ARCHIVED: 'archived',
} as const

export type ListFilter = (typeof ListFilter)[keyof typeof ListFilter]

/** 5.16：偏好项（前端只用得到其中一部分，故全部可选）。 */
export interface Preferences {
  list_view_mode?: ListViewMode
  trash_retain_days?: number
  [key: string]: unknown
}

// ───────────────────────────────────────────────────────────────────────────
// 【M3.5 / M3.6（第 4 批）新增 DTO】
//
// 12 章：两份定义手动同步。以下每一项都与后端 `internal/services` 里对应的
// Go 结构体**逐字段对应**（字段名即 JSON tag，连大小写都不改），不在前端另起
// 别名 —— 别名会让"后端改了字段、前端静默读到 undefined"这类漂移无法被发现。
// ───────────────────────────────────────────────────────────────────────────

/** 5.4.3.1：匹配区间。**码点**偏移，基准是 `excerpt` 本身（不是原文）。 */
export interface SearchMatch {
  start: number
  end: number
}

/** 6.4 搜索结果的一项（对应 services.SearchItem）。 */
export interface SearchItem {
  uid: string
  title: string
  /** 纯文本摘要（服务端已剥掉 `<mark>`）；**不含任何 HTML**。 */
  excerpt: string
  matches: SearchMatch[]
  score: number
  /** 搜索是**全库检索**，归档笔记要出现并带"已归档"徽标（4.10）。 */
  isArchived: boolean
}

/** 6.4 搜索的专用响应契约：`{ data, total, hasMore }`，**没有 cursor**。 */
export interface SearchResult {
  data: SearchItem[]
  /** 最多统计到 1000（3.3）：真实命中更多时返回 1000 + hasMore。 */
  total: number
  hasMore: boolean
}

/** 5.5.1：命中行 ±1 行的上下文（对应 services.LinkContext）。 */
export interface LinkContext {
  line: number
  snippet: string
}

/** 5.5.1 反向链接的一条来源（对应 services.BacklinkRef）。同一来源可有多行命中。 */
export interface BacklinkRef {
  uid: string
  title: string
  contexts: LinkContext[]
}

/** 5.6 出链面板的一项（对应 services.OutgoingLink）。 */
export interface OutgoingLink {
  uid: string
  title: string
  line: number
  /** 目标笔记不存在（悬空链接）。 */
  isDangling: boolean
}

/** 5.5 未链接提及的一条（对应 services.MentionRef）：提到标题但未写成链接。 */
export interface MentionRef {
  uid: string
  title: string
  matchedText: string
  sourceLine: number
}

/** GET /api/notes/:uid/mentions 的双向结果。 */
export interface MentionsResult {
  /** 本篇提及了谁。 */
  outgoing: MentionRef[]
  /** 谁提及了本篇（反链面板的"未链接的提及"区）。 */
  incoming: MentionRef[]
}

/**
 * 6.5 附件（对应 services.Attachment）。
 *
 * `noteUid` **必须存在**（未绑定时为 `null`）—— 它是"上传时绑定过哪篇笔记"的
 * 来源信息（附件管理页的"打开来源笔记"用它）。
 *
 * 属性面板的"本篇附件列表"、预览区 PDF 内联所需的 uid→MIME 映射，都改用
 * `GET /api/attachments?referencedBy=<uid>`（按正文 + 封面实际引用过滤），
 * 不能拿 `noteUid` 顶替 —— 跨笔记引用时它会漏，解除引用后它会空。
 *
 * 【第二十六轮】`noteUid` 只表示"上传时绑定过哪篇笔记"，**不是引用状态**：
 * 用户在正文里把图片 markdown 整段删掉后，服务端会清掉 note_id，但在此之前
 * 以及"仅历史版本引用"的状态下它都可能非空。附件管理页的「使用中 / 未被引用」
 * 一律以 `referenced` 为准，不许拿 noteUid 冒充"已被笔记引用"。
 */
export interface Attachment {
  uid: string
  noteUid: string | null
  filename: string
  mimeType: string
  size: number
  sha256: string
  createdAt: string
  orphanedAt: string | null
  /** 现行正文 / 封面是否仍在引用（不含历史版本；历史版本只阻止物理删除）。 */
  referenced: boolean
}

/**
 * 5.15.2 标签（对应 services.Tag）。
 *
 * 与 `NoteTagRef` 的区别：本类型是**标签端点**的返回形态（含 `noteCount`），
 * `NoteTagRef` 是列表项里内联的标签引用（不含）。二者不可互相替代 ——
 * 用 `NoteTagRef` 去渲染标签管理页会永远读不到笔记数。
 */
export interface TagItem {
  id: number
  name: string
  color?: string
  noteCount?: number
}

// ───────────────────────────────────────────────────────────────────────────
// 【M3.7 / M3.8（第 5 批）新增 DTO】
//
// 12 章：两份定义手动同步。以下每一项都与后端 `internal/services` 里对应的
// Go 结构体**逐字段对应**（字段名即 JSON tag，连大小写都不改）。
// ───────────────────────────────────────────────────────────────────────────

/**
 * 6.5 任务行（对应 services.TaskItem）。
 *
 * **故意没有 id 字段**：后端 `tasks` 表每次保存都 DELETE + 批量 INSERT，
 * id 必然变化，既不能作业务定位依据（5.7.2）也不能作游标键（5.7.1）。
 * 定位一律用 `(noteUid, lineNo)`，改状态用 `(noteUid, lineNo, anchorHash, version)`。
 */
export interface TaskItem {
  noteUid: string
  noteTitle: string
  text: string
  /** 0 = 未完成，1 = 已完成。 */
  status: number
  lineNo: number
  anchorHash: string
}

/** 6.5 看板的一列（对应 services.KanbanColumn）。`key` 为 null 表示"未分类"兜底列。 */
export interface KanbanColumn {
  key: string | null
  label: string
  color?: string
  tasks: TaskItem[]
}

/** 6.5 看板响应（对应 services.KanbanResult）。 */
export interface KanbanResult {
  groups: KanbanColumn[]
  truncated: boolean
  totalGroups: number
  totalTasks: number
  /** 因分组超 50 组而未显示的任务数（**不含**行数截断的部分）。 */
  hiddenTasks: number
}

/** 5.5.4 图谱节点（对应 services.GraphNode）。 */
export interface GraphNode {
  uid: string
  title: string
  isArchived: boolean
  degree: number
}

/** 5.5.4 图谱边（对应 services.GraphEdge）。type 恒为 "link"。 */
export interface GraphEdge {
  source: string
  target: string
  type: string
}

/** 5.5.4 图谱响应（对应 services.GraphResult）。 */
export interface GraphResult {
  nodes: GraphNode[]
  edges: GraphEdge[]
  truncated: boolean
}

/** 5.15.4 日历的一行（对应 services.DailyNoteItem）。 */
export interface DailyNoteItem {
  date: string
  uid: string
  title: string
  wordCount: number
  updatedAt: string
}

/** 5.8.4 热图的一天（对应 services.DailyStatItem）。 */
export interface DailyStatItem {
  date: string
  wordsAdded: number
  notesTouched: number
  edits: number
}

/** 5.8.2 今日统计（对应 services.TodayStats）。 */
export interface TodayStats {
  date: string
  wordsAdded: number
  notesTouched: number
  edits: number
  goal: number
  progress: number
}

/** 5.9 版本列表项（对应 services.VersionItem，**不含正文**）。 */
export interface VersionItem {
  id: number
  title: string
  size: number
  createdAt: string
}

/** 5.9 单版本正文（对应 services.VersionDetail）。 */
export interface VersionDetail {
  versionId: number
  title: string
  content: string
  createdAt: string
  truncated: boolean
}

/** 5.9.1 diff 的一侧（对应 services.DiffSide）。 */
export interface DiffSide {
  versionId: number
  title: string
  content: string
  createdAt: string
  truncated: boolean
}

/** 5.9.1 diff 响应（对应 services.DiffResult：两段全文，diff 在前端算）。 */
export interface DiffResult {
  base: DiffSide
  compareTo: DiffSide
}

/** 5.15.3 模板（对应 services.Template）。 */
export interface Template {
  id: number
  name: string
  content: string
  isBuiltin: boolean
  createdAt: string
}

/**
 * 5.2.2 回收站的一行（对应 services.TrashItem）。
 *
 * 后端**嵌入 NoteListItem**（5.2.1：回收站列表与四份模板同一套字段定义），
 * 再补 deletedAt / remainingDays / trashRetainDays 三个回收站专属字段。
 * 前端靠它们渲染卡片上的"删除时间 + 剩余 N 天"（4.10 / 4.3.2）。
 */
export interface TrashItem extends NoteListItem {
  deletedAt: string
  remainingDays: number
  trashRetainDays: number
  /**
   * 删除前的文件夹路径（第八十轮），形如 `["工作","项目A"]`。
   *
   * 由"删除文件夹"连带产生的回收站笔记才有值；用户直接删的笔记是空数组
   * （它的归属仍在 `folderId` 上）。恢复时后端按这条路径把笔记挂回原位，
   * 所以界面必须显示出来 —— 用户有权在点"恢复"之前知道它回哪儿。
   */
  folderPath: string[]
}

/**
 * 5.12 一份备份（对应 services.BackupInfo，第八十轮补）。
 *
 * 界面此前从未展示过备份列表 —— 前端一次都没调过 `/api/backup*`，
 * 于是"自动备份已开启"对用户是不可见的：不知道最后一次备份是什么时候、
 * 有没有校验通过、怎么把它带走。这三个字段就是为回答这三件事而生。
 */
export interface BackupInfo {
  /** 目录名，形如 `backup-20261103-030000`。下载地址也用它。 */
  name: string
  createdAt: string
  noteCount: number
  attachmentCount: number
  /** 该备份产出后是否通过 quick_check + foreign_key_check。 */
  verified: boolean
  dbSize: number
}

/**
 * 删除文件夹的影响范围预检（第八十轮，`GET /api/folders/:id/delete-info`）。
 *
 * 两个数字前端算不出来：`folders` 要递归整棵子树，`notes` 是懒加载的。
 * 没有它，确认框只能写"还有 N 个子文件夹与其中的笔记"—— 用户无法判断
 * 这次删除到底动多少东西，而"可恢复"的承诺又不覆盖文件夹本身。
 */
export interface FolderDeleteInfo {
  /** 含自身在内的整棵子树节点数（1 = 没有子文件夹）。 */
  folders: number
  /** 子树里未在回收站的笔记数。 */
  notes: number
  /** 被连带删除的子文件夹名（最多 3 个，供文案举例）。 */
  folderNames: string[]
}

/** 5.10 待清理队列（对应 services.OrphanQueue）。count / totalBytes 是全量聚合。 */
export interface OrphanQueue {
  count: number
  totalBytes: number
  truncated: boolean
  items: Attachment[]
}

/**
 * 6.5 附件全量统计（对应 services.AttachmentStats，第七十三轮）。
 *
 * `GET /api/attachments` 是**游标分页**的，客户端手里只有已加载的几页，
 * 算不出"全库多少、一共多大"；头部那两个数字必须由服务端一次聚合给出，
 * 否则只要附件多于 200 个，界面就是在说谎。
 */
export interface AttachmentStats {
  count: number
  totalBytes: number
  /** 其中已进待清理队列的个数 / 体积（与 `GET /orphans` 同一时刻同一口径）。 */
  orphanCount: number
  orphanBytes: number
}

/** 5.11.3.5 导入进度（对应 services.ImportProgress）。 */
export interface ImportProgress {
  phase: string
  current: number | null
  total: number | null
  percent: number | null
}

/** 5.11.3.6 导入的资源统计（对应 services.ImportAssetStats）。 */
export interface ImportAssetStats {
  total: number
  downloaded: number
  fromPackage: number
  fromDataUri: number
  deduped: number
  keptOriginal: number
  /** 因策略未下载的外链数（不算失败）。 */
  skippedExternal: number
  failed: { note: string; url: string; reason: string }[]
}

/** 5.11.3.6 导入的笔记统计（对应 services.ImportNoteStats）。 */
export interface ImportNoteStats {
  total: number
  created: number
  skipped: number
}

/** 5.11.3.6 导入任务（对应 services.ImportJob，轮询 GET /api/import/:jobId）。 */
export interface ImportJob {
  id: string
  status: string
  progress: ImportProgress
  error?: string
  notes: ImportNoteStats | null
  assets: ImportAssetStats | null
  /**
   * 提交时**实际生效**的附加选项（第四十二轮）。
   *
   * 报告里要回显它而不是读页面上的复选框：导入是异步的，用户可能在任务跑完
   * 之前就改了选项、刷新了页面 —— 那时面板状态与这次导入无关。
   */
  options?: ImportOptionsEcho
  uidConflicts: number
  warnings?: string[]
}

/** POST /api/import 的选项在报告里的回显。 */
export interface ImportOptionsEcho {
  /** 来源笔记软件（plain / obsidian / joplin / notion）。 */
  source: 'plain' | 'obsidian' | 'joplin' | 'notion'
  assetPolicy: 'import' | 'local' | 'keep'
  cleanup: boolean
  inlineTags: boolean
  /** 提交时选定的落点（null = 收件箱 / 顶层）。 */
  folderId: number | null
}
