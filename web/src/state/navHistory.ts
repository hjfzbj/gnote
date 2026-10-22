// 4.8 导航历史（M3.10 第 6 批）：`Alt+←` / `Alt+→`（5.13.1）。
//
// 为什么不能用浏览器的 `history.back()`：SPA 的路由变化虽然也进 history，
// 但应用里有大量**不产生 history 记录**的路径变化（`router.push` 的 replace、
// 视图切换时的 query 变更），且浏览器后退键在"前进/后退"之外还会被用户用来
// 离开整个应用 —— 5.13.1 把这一点写成了注释："浏览器后退键在 SPA 内会离开应用，
// 故单列为一个动作"。故自建一条**应用内**的导航栈。
//
// 栈的形态（浏览器同款）：
//   · `push`：新路径入栈，**丢弃**当前位置之后的所有前进记录（与浏览器一致：
//     在历史中间点一个新链接，原来的"前进"就消失了）；
//   · `replace`：替换栈顶（如"打开笔记后回填标题"这类不产生新历史的变化）；
//   · `back` / `forward`：移动指针并 `router.push`。
//
// 这是纯本地状态（与打开哪些标签同性质），不持久化 —— 刷新后"从哪来"这条
// 信息没有意义（浏览器自己的历史栈才是那个角色）。

import { computed, ref } from 'vue'
import type { Router } from 'vue-router'

const stack = ref<string[]>([])
/** 指针：-1 = 空栈。 */
const index = ref(-1)
/** 由 `installNavHistory` 注入，避免模块直接依赖某个 router 实例。 */
let routerRef: Router | null = null

export const canBack = computed(() => index.value > 0)
export const canForward = computed(() => index.value >= 0 && index.value < stack.value.length - 1)

export function installNavHistory(router: Router): void {
  routerRef = router
  /*
   * 用 `afterEach` 而不是 `beforeEach`：前置守卫里目标路由可能还没确定
   * （重定向 / 守卫中断），把"没走成的"记进历史会让后退键跳到一个不存在的
   * 位置。`to.fullPath` 包含 query —— 视图切换（`/tasks?view=kanban`）也要能
   * 被后退键撤销，只记 `path` 会丢掉这一层。
   */
  router.afterEach((to) => {
    const p = to.fullPath
    if (index.value >= 0 && stack.value[index.value] === p) return
    /*
     * 相同路径的重复 push（点同一个标签两次）不入栈：它不产生"位置变化"，
     * 入栈会让用户按一次后退键却"什么都没发生"。
     */
    stack.value = [...stack.value.slice(0, index.value + 1), p]
    index.value = stack.value.length - 1
  })
}

export function back(): void {
  if (!canBack.value || !routerRef) return
  index.value -= 1
  void routerRef.push(stack.value[index.value])
}

export function forward(): void {
  if (!canForward.value || !routerRef) return
  index.value += 1
  void routerRef.push(stack.value[index.value])
}
