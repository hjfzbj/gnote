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

export type ToastKind = 'info' | 'error'

export interface ToastItem {
  id: number
  text: string
  kind: ToastKind
  /** 失败态的「重试」回调；为空则不渲染该按钮。 */
  retry: (() => void) | null
}

/** 4.12：同时最多 2 条堆叠。 */
const MAX_VISIBLE = 2
const INFO_MS = 3000
const ERROR_MS = 5000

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
  for (const l of listeners) l(items)
}

export function subscribeToasts(l: Listener): () => void {
  listeners.add(l)
  l(items)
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
 */
export function pushToast(text: string, kind: ToastKind = 'info', retry: (() => void) | null = null): number {
  const id = ++seq
  items.push({ id, text, kind, retry: kind === 'error' ? retry : null })
  emit()
  const ms = kind === 'error' ? ERROR_MS : INFO_MS
  timers.set(
    id,
    window.setTimeout(() => dismissToast(id), ms),
  )
  return id
}
