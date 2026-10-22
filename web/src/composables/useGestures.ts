// 4.3.6 手势判定（M3.9 第 6 批）：**Pointer Events 自研**，不引入手势库。
//
// 方案书原文：「手势一律用 **Pointer Events** 自研判定（不引入手势库），
// 阈值常量化（横向滑动阈值 60 px、长按 500 ms）。拖拽类手势**必须**设置
// `touch-action: none`，否则移动端会被浏览器的滚动手势打断。」
//
// 为什么自研：本项目只需要四个判定（边缘滑动 / 长按 / 下拉刷新 / 双击），
// 每个都是"按下 → 移动 → 抬起"的一次状态机，加起来不到 150 行。手势库带来
// 的是一套自己的事件模型与配置项，而阈值必须与方案书的数字一致 —— 自己写
// 反而保证数字只有一个来源。
//
// **可达性约束（4.3.6 硬性）**：手势是**快捷方式而非唯一路径**，每一项都必须在
// 菜单里有等价入口。故本模块的四个手势全部对应已有入口：
//   · 边缘滑动 → 汉堡按钮 / 底部导航"菜单"；
//   · 下拉刷新 → 列表的"刷新"（重拉）；
//   · 双击切换 → 标题栏的"编辑 / 预览"按钮；
//   · 长按 → 右键菜单（桌面端 4.4.3.1 已有同一套）。

/** 4.3.6：横向滑动阈值（px）。 */
export const SWIPE_PX = 60
/** 4.3.6：长按阈值（ms）。 */
export const LONG_PRESS_MS = 500
/** 边缘滑动的起手区宽度（px）：屏幕左右边缘各这么宽。 */
export const EDGE_PX = 24
/** 下拉刷新的触发位移（px）。 */
export const PULL_PX = 60
/** 双击的时间窗（ms）。 */
export const DOUBLE_TAP_MS = 300

type Unbind = () => void

/**
 * 判定"是否算一次横向手势"。
 *
 * `Math.abs(dx) > Math.abs(dy) * 1.5` 而不是简单的 `> dy`：斜向滑动（45°）
 * 在触屏上极常见，只比大小会让"想滚动却稍微斜了一点"被判成滑动，
 * 表现为"想上下滚列表，结果弹出了抽屉"。
 */
function horizontal(dx: number, dy: number): boolean {
  return Math.abs(dx) >= SWIPE_PX && Math.abs(dx) > Math.abs(dy) * 1.5
}

/**
 * 边缘滑动：从屏幕左 / 右边缘起手，横向拖过阈值 → 回调。
 *
 * 起手区限制在边缘是硬性要求：不限边缘的话，正文里任何一次横向滑动都会
 * 呼出抽屉，而横向滑动在触屏上（尤其是"想复制一段文字"）非常容易误触。
 *
 * 返回解绑函数。
 */
export function onEdgeSwipe(
  el: HTMLElement,
  handlers: { onLeft?: () => void; onRight?: () => void },
): Unbind {
  let startX = 0
  let startY = 0
  let fromEdge: 'left' | 'right' | null = null
  let fired = false

  function down(e: PointerEvent): void {
    const w = window.innerWidth
    if (e.clientX <= EDGE_PX) fromEdge = 'left'
    else if (w - e.clientX <= EDGE_PX) fromEdge = 'right'
    else fromEdge = null
    startX = e.clientX
    startY = e.clientY
    fired = false
  }

  function move(e: PointerEvent): void {
    if (!fromEdge || fired) return
    const dx = e.clientX - startX
    const dy = e.clientY - startY
    if (!horizontal(dx, dy)) return
    fired = true
    if (fromEdge === 'left' && dx > 0) handlers.onLeft?.()
    // 右侧边缘起手只能往左划（往右划是划出屏幕外，没有意义）。
    if (fromEdge === 'right' && dx < 0) handlers.onRight?.()
  }

  function up(): void {
    fromEdge = null
  }

  el.addEventListener('pointerdown', down)
  el.addEventListener('pointermove', move)
  el.addEventListener('pointerup', up)
  el.addEventListener('pointercancel', up)
  return () => {
    el.removeEventListener('pointerdown', down)
    el.removeEventListener('pointermove', move)
    el.removeEventListener('pointerup', up)
    el.removeEventListener('pointercancel', up)
  }
}

/**
 * 长按 500 ms（4.3.6）：手指不移动超过 10px 才算。
 *
 * 移动即取消：触屏上"按下后想滚一下"的初始 500ms 内手指常有小幅位移，
 * 不取消会让"滚动开始的那一下"同时弹出菜单。
 */
export function onLongPress(el: HTMLElement, cb: (e: PointerEvent) => void): Unbind {
  let timer: number | null = null
  let sx = 0
  let sy = 0
  /**
   * 长按已触发 → 在本手势结束前**拦掉原生 `contextmenu`**。
   *
   * 移动端 Chrome / Android WebView 在长按约 500 ms 时会弹出原生上下文菜单，
   * 时间点与我们的阈值几乎重合：不拦的话用户看到的是"原生菜单和我们自己的
   * 菜单叠在一起"。只在长按真的触发后拦（`suppressMenu`），而不是无条件
   * `preventDefault` —— 后者会把触屏上的长按选中文字、长按链接等正常能力一起废掉。
   */
  let suppressMenu = false

  function clear(): void {
    if (timer !== null) {
      clearTimeout(timer)
      timer = null
    }
  }

  function down(e: PointerEvent): void {
    // 鼠标长按不是手势：桌面端的等价入口是 4.4.3.1 的右键菜单（4.3.6 要求
    // "每项手势都有等价菜单入口"）。不判 pointerType 的话，桌面上按住鼠标
    // 500 ms 也会弹出自定义菜单，而鼠标用户的操作预期是右键。
    if (e.pointerType === 'mouse') return
    suppressMenu = false
    sx = e.clientX
    sy = e.clientY
    clear()
    timer = window.setTimeout(() => {
      timer = null
      suppressMenu = true
      cb(e)
    }, LONG_PRESS_MS)
  }
  function move(e: PointerEvent): void {
    if (timer === null) return
    if (Math.abs(e.clientX - sx) > 10 || Math.abs(e.clientY - sy) > 10) clear()
  }
  function up(): void {
    clear()
    suppressMenu = false
  }
  function onContextMenu(e: Event): void {
    if (!suppressMenu) return
    e.preventDefault()
    e.stopPropagation()
  }

  el.addEventListener('pointerdown', down)
  el.addEventListener('pointermove', move)
  el.addEventListener('pointerup', up)
  el.addEventListener('pointercancel', up)
  el.addEventListener('contextmenu', onContextMenu)
  return () => {
    clear()
    el.removeEventListener('pointerdown', down)
    el.removeEventListener('pointermove', move)
    el.removeEventListener('pointerup', up)
    el.removeEventListener('pointercancel', up)
    el.removeEventListener('contextmenu', onContextMenu)
  }
}

/**
 * 下拉刷新（4.3.6）：容器**已在顶部**时继续下拉 → 回调。
 *
 * 必须判 `scrollTop <= 0`：不判的话列表滚到中间往下拉一下也会触发刷新，
 * 用户想往上翻却看到列表被清空重拉。
 *
 * 容器需自行设 `overscroll-behavior-y: contain`（4.3.2 已落地），否则浏览器
 * 的原生下拉刷新会先接管手势。
 */
export function onPullToRefresh(el: HTMLElement, cb: () => void): Unbind {
  let startY = 0
  let armed = false
  let fired = false

  function down(e: PointerEvent): void {
    armed = el.scrollTop <= 0
    startY = e.clientY
    fired = false
  }
  function move(e: PointerEvent): void {
    if (!armed || fired) return
    const dy = e.clientY - startY
    if (dy >= PULL_PX) {
      fired = true
      cb()
    }
  }
  function up(): void {
    armed = false
  }

  el.addEventListener('pointerdown', down)
  el.addEventListener('pointermove', move)
  el.addEventListener('pointerup', up)
  el.addEventListener('pointercancel', up)
  return () => {
    el.removeEventListener('pointerdown', down)
    el.removeEventListener('pointermove', move)
    el.removeEventListener('pointerup', up)
    el.removeEventListener('pointercancel', up)
  }
}

/**
 * 双击（4.3.6：编辑器内切换编辑 / 预览）。
 *
 * 两次抬起的时间窗 300ms 且位移 < 24px。不判位移的话"双击选词"（触屏上的
 * 常见操作）会被判成双击。
 */
export function onDoubleTap(el: HTMLElement, cb: () => void): Unbind {
  let lastT = 0
  let lastX = 0
  let lastY = 0

  function up(e: PointerEvent): void {
    const t = e.timeStamp || Date.now()
    const near = Math.abs(e.clientX - lastX) <= 24 && Math.abs(e.clientY - lastY) <= 24
    if (t - lastT <= DOUBLE_TAP_MS && near) {
      cb()
      lastT = 0
      return
    }
    lastT = t
    lastX = e.clientX
    lastY = e.clientY
  }

  el.addEventListener('pointerup', up)
  return () => el.removeEventListener('pointerup', up)
}

/**
 * 横向滑动"露出"操作（4.3.2 / 4.3.6：左滑露删除 / 归档，右滑露置顶 / 收藏）。
 *
 * **滑动本身不执行任何操作** —— 只把位移报出去，由调用方决定是否露出按钮。
 * 这是 4.12 与 4.3.6 共同的硬规定：滑动即删除无法拦截误触。
 *
 * 回调返回位移 dx（负 = 左滑）。
 */
export function onHorizontalDrag(
  el: HTMLElement,
  cb: (dx: number, done: boolean) => void,
): Unbind {
  let sx = 0
  let sy = 0
  let active = false

  function down(e: PointerEvent): void {
    sx = e.clientX
    sy = e.clientY
    active = true
  }
  function move(e: PointerEvent): void {
    if (!active) return
    const dx = e.clientX - sx
    const dy = e.clientY - sy
    // 纵向为主 → 判定为滚动，交还给浏览器（不 setPointerCapture，
    // 也不阻止默认行为）。
    if (Math.abs(dy) > Math.abs(dx)) {
      active = false
      cb(0, true)
      return
    }
    cb(dx, false)
  }
  function up(e: PointerEvent): void {
    if (!active) return
    active = false
    cb(e.clientX - sx, true)
  }

  el.addEventListener('pointerdown', down)
  el.addEventListener('pointermove', move)
  el.addEventListener('pointerup', up)
  el.addEventListener('pointercancel', up)
  return () => {
    el.removeEventListener('pointerdown', down)
    el.removeEventListener('pointermove', move)
    el.removeEventListener('pointerup', up)
    el.removeEventListener('pointercancel', up)
  }
}
