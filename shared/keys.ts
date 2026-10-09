// 12 章：preferences key 常量是**口径真源**，前后端各自引用等价实现。
// 后端 internal/shared 下需保持同一份集合（CI 比对关键枚举）。
//
// 3.2：key 不在本白名单时返回 400 INVALID_ARGUMENT。
export const PreferenceKeys = [
  'theme',
  'editorFontFamily',
  'editorFontSize',
  'editorLineHeight',
  'typewriterMode',
  'focusMode',
  'autoSaveDelayMs',
  'sidebarPinned',
  'defaultView',
  'dailyNoteFolderId',
  'writingGoalWords',
  'locale',
] as const

export type PreferenceKey = (typeof PreferenceKeys)[number]

export function isPreferenceKey(key: string): key is PreferenceKey {
  return (PreferenceKeys as readonly string[]).includes(key)
}
