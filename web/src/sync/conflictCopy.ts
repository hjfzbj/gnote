// D8：冲突弹窗「另存为副本」的属性补齐链路（纯编排，便于单测）。
//
// 既有行为只 POST 标题 + 正文，副本会丢掉文件夹、标签、metadata（图标/封面/别名/
// 自定义属性）。这里按报告要求的顺序复用现有端点：
//   GET 原笔记（拿服务端当前 folderId / tags / metadata）
//   → POST /api/notes（副本标题 + 本地正文 + folderId）
//   → PUT  /api/notes/:uid（副本标题、正文、metadata、version 四项齐全）
//   → PUT  /api/notes/:uid/tags（沿用原笔记的标签集合）
//
// 不能只用 POST 带 metadata：CreateNote 不接收 metadata；也不能只提交 metadata：
// Update 的 Title/Content 是无条件写入，漏传会清空副本标题与正文。
// 也不能改用 /duplicate：它复制服务端当前内容，会丢掉未保存的本地正文。

import { api } from '../api/client'
import type { ConflictPayload } from './save'

export interface ConflictNoteSnapshot {
  uid: string
  version: number
  folderId?: number | null
  metadata?: Record<string, unknown> | null
  tags?: { id: number }[]
}

/** ConflictDialog 只需要这三个方法；单独声明便于测试注入。 */
export interface ConflictCopyClient {
  get<T>(path: string): Promise<T>
  post<T>(path: string, body?: unknown): Promise<T>
  put<T>(path: string, body?: unknown): Promise<T>
}

export interface ConflictCopyResult {
  copyUID: string
  /** true = 副本已建，但 metadata 或标签至少一项没补上。 */
  partial: boolean
}

/** 副本标题：与原笔记区分开，且 ① ② 必须逐字一致。 */
export function conflictCopyTitle(p: ConflictPayload): string {
  return `${p.localTitle || p.title}（冲突副本）`
}

/**
 * 创建冲突副本。
 *
 * GET / POST 失败会抛出（此时副本未创建，调用方必须保持弹窗打开）；
 * 副本创建成功后的 PUT / 标签失败不抛出，只以 `partial=true` 返回，
 * 由调用方提示后继续收口 —— 正文已经安全落库，属性补齐属尽力而为。
 */
export async function createCopyFromConflict(
  p: ConflictPayload,
  client: ConflictCopyClient = api,
): Promise<ConflictCopyResult> {
  const copyTitle = conflictCopyTitle(p)
  // ① 取服务端当前的归属与标签；失败即中止（副本尚未创建）。
  const note = await client.get<ConflictNoteSnapshot>(`/api/notes/${p.uid}`)

  // ② 建副本：不带 uid，由服务端生成；只带 POST 接受的字段。
  const created = await client.post<{ uid: string; version: number }>('/api/notes', {
    title: copyTitle,
    content: p.localContent,
    folderId: note.folderId ?? null,
  })

  let partial = false
  // ③ 补 metadata：本地这次编辑的属性优先，否则用服务端当前值。
  // title/content 必须与 ② 逐字一致：否则 UpdateNote 会触发全库 wiki 改名跟随，
  // 也会平白记一条版本快照。
  try {
    await client.put(`/api/notes/${created.uid}`, {
      title: copyTitle,
      content: p.localContent,
      metadata: p.localMetadata ?? note.metadata ?? {},
      version: created.version,
    })
  } catch {
    partial = true
  }
  // ④ 补标签（全量覆盖式写入）；失败不影响副本存在。
  try {
    await client.put(`/api/notes/${created.uid}/tags`, {
      tagIds: (note.tags ?? []).map(t => t.id),
    })
  } catch {
    partial = true
  }
  return { copyUID: created.uid, partial }
}
