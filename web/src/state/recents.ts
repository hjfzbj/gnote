// 4.8 最近查看 / 最近搜索（M3.10 第 6 批）。
//
// 归属：二者都是**纯本地临时状态**（5.16），存 `localStorage`，
// **不进 `preferences` 白名单** —— 4.9 验收 C 项专门把守这一条：
// "不得把 localStorage 类写进 preferences 白名单"。
//
// 上限是**硬规定**（4.8 表格：最近查看最多 50、最近搜索最多 10），
// 不是性能调优：超上限不截断会让侧边栏 / 搜索面板长出无限长的列表，
// 而"最近"的意义正是"只要最近那些"。

import { ref } from 'vue'

const LS_NOTES = 'ui:recent-notes'
const LS_SEARCHES = 'ui:recent-searches'

export const MAX_RECENT_NOTES = 50
export const MAX_RECENT_SEARCHES = 10

export interface RecentNote {
  uid: string
  /**
   * 标题随笔记改名而变，存的是**最后一次打开时的标题**。
   *
   * 只存 uid 的话侧边栏 / 命令面板要显示"最近查看"就得为每一条再发一次
   * `GET /api/notes/:uid`——50 条就是 50 个请求，而这个列表只是个捷径。
   */
  title: string
}

/** 最近查看的笔记（最近在前）。 */
export const recentNotes = ref<RecentNote[]>([])
/** 最近搜索的词（最近在前）。 */
export const recentSearches = ref<string[]>([])

function readNotes(): RecentNote[] {
  try {
    const raw = localStorage.getItem(LS_NOTES)
    if (!raw) return []
    const arr = JSON.parse(raw) as unknown
    if (!Array.isArray(arr)) return []
    const out: RecentNote[] = []
    for (const x of arr) {
      // 兼容早期"只存 uid 字符串"的写法，不兼容会让老用户的列表整个消失。
      if (typeof x === 'string' && x) out.push({ uid: x, title: '' })
      else {
        const o = x as Partial<RecentNote> | null
        if (o && typeof o.uid === 'string' && o.uid) {
          out.push({ uid: o.uid, title: typeof o.title === 'string' ? o.title : '' })
        }
      }
    }
    return out.slice(0, MAX_RECENT_NOTES)
  } catch {
    return []
  }
}

function readWords(key: string, max: number): string[] {
  try {
    const raw = localStorage.getItem(key)
    if (!raw) return []
    const arr = JSON.parse(raw) as unknown
    if (!Array.isArray(arr)) return []
    return arr.filter((x): x is string => typeof x === 'string' && x.length > 0).slice(0, max)
  } catch {
    return []
  }
}

function write(key: string, list: unknown): void {
  try {
    localStorage.setItem(key, JSON.stringify(list))
  } catch {
    /* 写失败只影响"下次打开时还在不在"，不影响本次功能 */
  }
}

export function loadRecents(): void {
  recentNotes.value = readNotes()
  recentSearches.value = readWords(LS_SEARCHES, MAX_RECENT_SEARCHES)
}

/** 把该篇顶到最前（已存在则先移除，避免列表里出现两份）。 */
export function pushRecentNote(uid: string, title = ''): void {
  if (!uid) return
  const head: RecentNote = { uid, title }
  const old = recentNotes.value.find((x) => x.uid === uid)
  // 未传标题时保留旧标题 —— 传空串覆盖会把已显示得好好的名字清成空白。
  if (old && !title) head.title = old.title
  const next = [head, ...recentNotes.value.filter((x) => x.uid !== uid)].slice(0, MAX_RECENT_NOTES)
  recentNotes.value = next
  write(LS_NOTES, next)
}

/**
 * 移除某条最近查看（笔记被彻底删除时调用）。
 *
 * 不清理的话，标签条 / 最近列表里会留下一个点开就 404 的条目 —— 而"最近查看"
 * 的语义是"我最近打开过的"，它指向的笔记已经不存在了。
 */
export function dropRecentNote(uid: string): void {
  const next = recentNotes.value.filter((x) => x.uid !== uid)
  if (next.length === recentNotes.value.length) return
  recentNotes.value = next
  write(LS_NOTES, next)
}

export function pushRecentSearch(q: string): void {
  const s = q.trim()
  if (!s) return
  const next = [s, ...recentSearches.value.filter((x) => x !== s)].slice(0, MAX_RECENT_SEARCHES)
  recentSearches.value = next
  write(LS_SEARCHES, next)
}

export function removeRecentSearch(q: string): void {
  const next = recentSearches.value.filter((x) => x !== q)
  recentSearches.value = next
  write(LS_SEARCHES, next)
}

export function clearRecentSearches(): void {
  recentSearches.value = []
  write(LS_SEARCHES, [])
}
