// 5.2 / 4.10：收件箱**系统文件夹**的 id 解析。
//
// 背景：`inbox_folder_id` 是系统内部值，5.16 明写**不在 preferences 白名单内、
// 不可通过 API 修改**（`GET /api/preferences` 不下发它）。而前端有两处需要它：
// ① 快速捕获 `Alt+Q` 保存至收件箱（5.13 / 4.3.1）；
// ② 侧边栏「收件箱」入口 = 按该文件夹收窄的列表（4.10）。
//
// 唯一可用的识别途径是 `GET /api/folders/tree`：后端在首次启动创建
// `key='inbox'` 的系统文件夹（folderService.EnsureInboxFolder），树节点带
// `isSystem: true`。全库**只有一个**系统文件夹，故 `isSystem` 即充份判据；
// 名字「收件箱」只作双保险（不改名语义，仅防止将来出现第二个系统文件夹时
// 误判）。
//
// 缓存一次即可：系统文件夹在首次启动后就不会再变（没有改名入口 ——
// 5.15.1 的管理操作不含系统文件夹）。

import { api } from '../api/client'

interface FolderNodeDTO {
  id: number
  name: string
  isSystem: boolean
  children?: FolderNodeDTO[]
}

let cached: number | null = null
let inflight: Promise<number | null> | null = null

/** 取收件箱文件夹 id；取不到（树为空 / 请求失败）返回 null。 */
export function inboxFolderId(): Promise<number | null> {
  if (cached !== null) return Promise.resolve(cached)
  if (inflight) return inflight
  inflight = api
    .get<FolderNodeDTO[]>('/api/folders/tree')
    .then((tree) => {
      cached = findInbox(tree ?? [])
      return cached
    })
    .catch(() => null)
    .finally(() => {
      inflight = null
    })
  return inflight
}

function findInbox(list: FolderNodeDTO[]): number | null {
  for (const n of list) {
    if (n.isSystem && n.name === '收件箱') return n.id
    const hit = findInbox(n.children ?? [])
    if (hit !== null) return hit
  }
  return null
}
