// 4.12 Toast：全局唯一的轻量反馈组件。
//
// 之所以单独成模块而不是继续用 App.vue 内的一个 ref：4.12 规定 Toast 是
// **全局唯一**的反馈通道（"任何页面不得自造"），而触发点分布在编辑器、
// 同步层、列表页等互不引用的模块里。靠逐层 emit 传上来会让"某处失败没提示"
// 变成常态——缺的不是提示文案，是一条所有模块都能走到的路。
//
// 三条硬性规范（4.12 原文）：
//   · 屏幕底部居中，默认 3 s 自动消失；
//   · **同时最多 2 条**堆叠（多了会盖住正文）；
//   · 失败态常驻 5 s 并带「重试」按钮。
//
// 【第二十二轮 · 4.12 补齐】**可撤销动作**。
//
// 4.12 明文：「左滑删除后 Toast 显示『已移入回收站 · 撤销』，5 s 内可撤销」。
// 原实现只有 `retry`（失败重试），没有任何"动作"通道，于是列表页的左滑删除
// 只能弹一句"已移入回收站"——**撤销根本没有入口**，用户误滑后只能去回收站捞。
// 现在补 `action`：一条 Toast 至多带一个动作按钮，点了就把 Toast 收起并执行；
// 带动作的 Toast **常驻 5 s**（与失败态同口径，因为可撤销窗口就是 5 s）。

export type ToastKind = 'info' | 'error'

/** Toast 上的一个动作按钮（如「撤销」）。 */
export interface ToastAction {
  label: string
  run: () => void
}

export interface ToastItem {
  id: number
  text: string
  kind: ToastKind
  /** 失败态的「重试」回调；为空则不渲染该按钮。 */
  retry: (() => void) | null
  /** 4.12：可撤销动作（如「撤销」）；为空则不渲染该按钮。 */
  action: ToastAction | null
}

/** 4.12：同时最多 2 条堆叠。 */
const MAX_VISIBLE = 2
const INFO_MS = 3000
const ERROR_MS = 5000
/** 4.12：可撤销窗口固定 5 s —— 带动作的 Toast 不得按 3 s 提前消失。 */
const ACTION_MS = 5000

type Listener = (items: ToastItem[]) => void

const listeners = new Set<Listener>()
let items: ToastItem[] = []
let seq = 0
const timers = new Map<number, number>()

function emit(): void {
  // 超出上限时丢弃**最旧的**：新反馈才是用户当前动作的结果，
  // 保留旧的会让人以为刚才那一步还没结束。
  if (items.length > MAX_VISIBLE) {
    for (const drop of items.slice(0, items.length - MAX_VISIBLE)) {
      const t = timers.get(drop.id)
      if (t !== undefined) {
        window.clearTimeout(t)
        timers.delete(drop.id)
      }
    }
    items = items.slice(items.length - MAX_VISIBLE)
  }
  // 【第二十一轮 · 真实缺陷修复】**必须发新数组，不能发 items 本身**。
  //
  // 订阅方典型写法是 `toasts.value = items`（App.vue）。而 `ref` 的 setter 里
  // 先 `toReactive(newVal)` 再 `hasChanged(newVal, this._value)`：同一个底层数组
  // 取到的代理还是**同一个对象**，`Object.is` 判等成立 ⇒ 不触发更新 ⇒ 界面上
  // 一条 Toast 都出不来。而数组本身是模块级裸数组（push 在裸数组上做，不经过
  // 代理），也不会触发依赖 —— 于是整条反馈通道**静默失效**，只在真机上才看得见。
  // 发副本（每次都是新引用）即可，且顺带防止订阅方意外改写内部队列。
  const snapshot = items.slice()
  for (const l of listeners) l(snapshot)
}

export function subscribeToasts(l: Listener): () => void {
  listeners.add(l)
  l(items.slice())
  return () => listeners.delete(l)
}

export function dismissToast(id: number): void {
  const t = timers.get(id)
  if (t !== undefined) {
    window.clearTimeout(t)
    timers.delete(id)
  }
  items = items.filter((x) => x.id !== id)
  emit()
}

/**
 * 推一条 Toast。
 *
 * `retry` 只在失败态有意义 —— 4.12 的"失败态常驻 5 s 并带重试按钮"：
 * 成功提示给重试按钮会让用户以为刚才那一步失败了。
 *
 * `action` 是**可撤销动作**（4.12 的「撤销」）。与 `retry` 的区别是语义：
 * `retry` = 刚才那步**失败了**，再试一次；`action` = 刚才那步**成功了**，
 * 给你一个反悔的机会。两者可以同时给（失败重试 + 撤销回滚），UI 上并列。
 */
export function pushToast(
  text: string,
  kind: ToastKind = 'info',
  retry: (() => void) | null = null,
  action: ToastAction | null = null,
): number {
  const id = ++seq
  items.push({ id, text, kind, retry: kind === 'error' ? retry : null, action })
  emit()
  const ms = action ? ACTION_MS : kind === 'error' ? ERROR_MS : INFO_MS
  timers.set(
    id,
    window.setTimeout(() => dismissToast(id), ms),
  )
  return id
}
