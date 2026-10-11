// 12 章：preferences key 常量是**口径真源**，前后端各自引用等价实现。
//
// 3.2：key 不在本白名单时返回 400 INVALID_ARGUMENT。
//
// 【审查修正 M2.6-R8】本文件原先是一套 camelCase 的 12 项
// （editorFontFamily / autoSaveDelayMs / sidebarPinned / defaultView /
// dailyNoteFolderId / writingGoalWords / locale …），与后端实际白名单**完全不交叉**：
// ① 白名单里的 17 项（list_view_mode / kanban_group_by / timezone / history_* /
//    trash_retain_days / attachment_retain_days / backup_* / backup_dir / keybindings /
//    daily_word_goal …）这里一个都没有；
// ② 这里的 11 项在后端根本不存在，前端一旦按它发 PUT，会被 400 全部拒绝。
//
// 12 章把本文件定为口径真源，而权威清单是 5.16 那张表（18 行）—— 后端
// internal/services/prefStore.go 的 prefKeys 已按全表落地。故本文件按 5.16 全表
// 18 项重写，命名与后端**逐字一致**（snake_case），避免"前端 camelCase → 后端
// snake_case"的转换层成为新的漂移点。

export const PreferenceKeys = [
  'theme',
  'list_view_mode',
  'kanban_group_by',
  'keybindings',
  'typewriter_mode',
  'editor_font_size',
  'daily_word_goal',
  'timezone',
  'history_enabled',
  'history_retain_days',
  'history_max_versions',
  'history_dedup_minutes',
  'trash_retain_days',
  'attachment_retain_days',
  'backup_enabled',
  'backup_interval_hours',
  'backup_retain_count',
  'backup_dir',
] as const

export type PreferenceKey = (typeof PreferenceKeys)[number]

export function isPreferenceKey(key: string): key is PreferenceKey {
  return (PreferenceKeys as readonly string[]).includes(key)
}

// 白名单外的内部项（后端存在，但**不可通过 API 读写**，见 5.16 / 7.4）。
// 列在这里是为了让前端知道"见到这些 key 是异常的"，不要拿它们去 PUT。
export const InternalPreferenceKeys = ['inbox_folder_id', 'daily_stats_retain_days'] as const
