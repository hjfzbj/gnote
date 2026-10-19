// 4.4.1：笔记改名从编辑器页流向列表页的**极窄通道**。
//
// 为什么需要它：第二栏（列表 / 卡片）就在标题栏旁边，标题改了而列表不变时，
// 同一屏上同一个名字显示两个值 —— 用户只会判定"没保存上"，而去点保存、
// 刷新、甚至重输一遍。行业口径（Notion / Bear / Apple Notes / 语雀）都是
// **改名即同步列表**，延迟同步等于给出两个互相矛盾的真相。
//
// 形态与 state/listContext.ts 一致（模块级 ref + 收敛的读写函数）：
// 本项目只有这一个"跨组件、非路由"的单例场景，不值得引入状态库。
//
// 只存**最新一次**改名：列表只需要"把这一条改掉"，历史值没有任何消费方。
// 不存 Map —— 那会无限增长（每篇改过的标题都留一份），而列表重拉后这些
// 记录全部作废。

import { ref } from 'vue'

export interface NoteTitlePatch {
  uid: string
  title: string
}

const patch = ref<NoteTitlePatch | null>(null)

/** 编辑器页在标题变化时写入（落库仍走既有的防抖保存，与本通道无关）。 */
export function publishNoteTitle(uid: string, title: string): void {
  if (!uid) return
  patch.value = { uid, title }
}

/** 列表页 watch 它，命中就改掉内存里那一条。 */
export function noteTitlePatch() {
  return patch
}
