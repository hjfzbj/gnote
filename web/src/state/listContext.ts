// 4.10：搜索面板筛选 chip 的**默认值来源**。
//
// 方案书原文：「chip 的默认值取自**当前列表所处的文件夹 / 标签上下文**
// （用户从"工作"文件夹列表里按 `Ctrl+K`，则默认选中"当前文件夹"），
// 但可随时手动取消。」
//
// 这要求列表页与搜索面板之间有一条**极窄**的通道：列表页只写、搜索面板只读。
// 用 URL 传递做不到（列表筛选不一定进 URL），用 pinia 之类又太重（本项目
// 只有一个全局单例场景）。故这里放一个模块级 ref，接口收敛成"读 / 写 / 订阅"
// 三个函数，避免任何组件直接持有可变引用而互相踩。

import { ref } from 'vue'

export interface ListContext {
  folderId: number | null
  folderName: string
  tagId: number | null
  tagName: string
}

const EMPTY: ListContext = { folderId: null, folderName: '', tagId: null, tagName: '' }

const ctx = ref<ListContext>({ ...EMPTY })

/** 列表筛选变化时写入。folder 与 tag **互斥**（与列表 SQL 一致）。 */
export function setListContext(next: Partial<ListContext>): void {
  ctx.value = { ...EMPTY, ...next }
}

export function clearListContext(): void {
  ctx.value = { ...EMPTY }
}

/** 搜索面板打开时读一次，作为 chip 的默认选中项。 */
export function listContext(): ListContext {
  return ctx.value
}
