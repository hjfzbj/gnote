// 「打开这个视图时应当重新取一次数」的唯一入口。
//
// ── 为什么需要它（第七十一轮 · 真缺陷）─────────────────────────────────
//
// 用户实测：第一栏点开「标签管理」看到每个标签的篇数 → 给笔记加/去一个标签
// → 再点「标签管理」，计数还是旧的；但先点「全部笔记」再回来就刷新了。
//
// 根因不在数据层（`gnote:notes-changed` 已经发了，侧栏左栏的计数是实时的），
// 而在**视图是被缓存复用的**：右侧主区（`.shell-main`）用
// `<KeepAlive :max="2">` 包着所有路由视图（保留草稿 / 滚动位置 / 光标），
// 于是"回到标签管理"这件事**不会重新挂载组件** —— 只会在缓存里把它重新激活。
// 而 `onMounted` 只在**第一次**挂载时跑一次 ⇒ 组件里那份 `tags` 数组永远停在
// 上次拉取的结果上。
//
// 为什么"点一下全部笔记再回来"就好了：`:max="2"` 只缓存最近两个视图，
// 中间进过一次别的视图后，标签管理被挤出缓存，再回来是**真挂载**，`onMounted`
// 自然重跑。这正好解释了用户观察到的"绕一圈就同步"。
//
// ── 口径 ────────────────────────────────────────────────────────────────
//
//   · 首次挂载 → 由 `onMounted` 负责（与改造前完全一致，不多发一次请求）；
//   · 之后每次被**重新激活** → 再取一次（这就是"回到这个页面"的语义）。
//
// 为什么不只写 `onActivated`：它在 KeepAlive 内首次挂载时也会触发（顺序在
// onMounted 之后），只用它要么漏掉"未缓存场景"、要么首屏发两次请求。
// 为什么不干脆让每个视图去监听 `gnote:notes-changed`：那条事件只覆盖"笔记 /
// 标签 / 文件夹变了"这一类变更，而**别的标签页、别的设备**改了数据、或者
// 用户从列表批量操作改了数据，都不会有本页的事件；"激活即重取"是唯一不依赖
// 谁记得广播的口径（也是 SPA 管理页的通行做法）。
//
// 用法：把 `onMounted(load)` 换成 `useViewRefresh(load)`。
//
// `load` 收到的 `reason` 用来决定**要不要显示"加载中"**：重新激活时列表里已经
// 有一份（刚渲染出来的）旧数据，把它换成"加载中…"再换回来，是一次纯粹的闪烁
// —— 用户看到的应该是"数字悄悄变成新的"。
import { onActivated, onMounted } from 'vue'

/** `mount` = 首次挂载（可显示加载态）；`activate` = 从缓存里被重新激活（应静默）。 */
export type ViewRefreshReason = 'mount' | 'activate'

export function useViewRefresh(refresh: (reason: ViewRefreshReason) => void | Promise<void>): void {
  // 首次挂载由 onMounted 负责；紧随其后的第一次 onActivated 必须跳过，
  // 否则首屏会连发两次请求（KeepAlive 内的组件挂载后立刻激活）。
  let firstActivation = true

  onMounted(() => {
    void refresh('mount')
  })

  onActivated(() => {
    if (firstActivation) {
      firstActivation = false
      return
    }
    void refresh('activate')
  })
}

