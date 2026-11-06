import { api } from './client'

/**
 * 「合并至…」的目标候选：**全库**笔记的 `{ uid, title }`。
 *
 * 为什么必须拉全库而不是复用列表里已加载的项：第二栏只加载当前视图的游标页
 * （3.3，一页 50 条），而"合并到哪一篇"是用户脑子里的**目标**，与当前在看哪个
 * 文件夹、滚到第几页毫无关系。只拿已加载项会让用户在一个大库里"明明有那篇，
 * 却搜不到"—— 这正是第十六轮在编辑器里修过的同一个缺陷，当时只改了一处。
 *
 * 行业口径一致：Notion 的「Move to」、Evernote 的「合并笔记」都是全库可选 +
 * 输入即搜；没有哪家把候选限制在"当前滚动位置已渲染的 50 条"。
 *
 * 成本可控：只取 uid / title 两个字段，200/页、最多 50 页（3.3 的 limit 硬上限
 * 是 200），一万篇也只有几百 KB，且只在用户点开菜单时拉一次。
 */
export interface NoteOption {
  uid: string
  title: string
}

export async function fetchAllNoteOptions(): Promise<NoteOption[]> {
  const all: NoteOption[] = []
  let cur = ''
  for (let page = 0; page < 50; page++) {
    const qs = new URLSearchParams({ limit: '200' })
    if (cur) qs.set('cursor', cur)
    const r = await api.getList<NoteOption[]>(`/api/notes?${qs.toString()}`)
    const chunk = r.data ?? []
    all.push(...chunk)
    const next = r.cursor ?? ''
    // 双闸门：游标不再前进、或返回空页，都必须停 —— 异常 cursor 会造成死循环。
    if (!next || chunk.length === 0 || next === cur) break
    cur = next
  }
  return all
}
