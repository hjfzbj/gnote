// 4.4.2.5 属性面板 + 4.4.3.2 信息面板的**单一状态源**。
//
// 为什么两个面板共用一个状态变量、一个 localStorage 键：
//
//   4.4.3.2 明文要求「属性面板与信息面板**互斥**：同时只允许展开一个
//   （两者都占右侧 320px，同时展开会挤压正文行宽至不可用）」，同时要求
//   「与属性面板**对称**，同一套折叠组件与 `localStorage` 状态键规范」。
//
// 若各写一个 `propertyOpen` / `infoOpen` 布尔量，互斥就变成"每次点开一个都要
// 记得关另一个"的**约定**，而约定会在第三次改动时漏掉（两个面板会同时展开，
// 正文被挤到 320+320 之外）。改成"枚举取值 + null 表示折叠"之后，互斥由
// **类型本身**保证：一个变量不可能同时等于两个值。这是本文件存在的全部理由。

/** 面板种类。 */
export type PanelKind = 'property' | 'info'

/**
 * 5.16 / 4.8 的本地状态键规范：`域:名`。
 *
 * 两个面板**共用这一个键**（4.4.3.2 的"同一套键规范"）：值 = 当前展开的面板，
 * 空串 = 全部折叠。刻意不拆成两个键，理由见文件头。
 */
export const PANEL_STATE_KEY = 'editor:panel'

/** 面板宽度（4.4.2.5：320px，信息面板与之对称）。 */
export const PANEL_WIDTH_PX = 320

/*
 * 【第九轮】**挤压式作废** —— 面板在任何宽度下都只走"覆盖 + 平移"。
 *
 * 原先这里有一个 `PANEL_SQUEEZE_MIN_PX = 1440`：视口 ≥1440px 时把右侧停靠区
 * 拽进流内（`flex: 0 0 348px`），正文列随之收窄。实测（1280 / 1600 两档）暴露
 * 两个问题：
 *
 *   ① 开合面板会让正文列宽度真的变化（1600 下 1576 → 1228）—— 一次完整重排，
 *      长文下可感知地卡一下，与 4.14.4「折叠只走合成层」直接矛盾；
 *   ② 折叠左/中栏时第三栏盒子整体右移，而 `.panel-zone` 的 `right: 0` 是相对
 *      **盒子**（宽度 = 视口 − 24）算的 —— 面板被推到 `left = 1816`，落在屏幕
 *      外，用户报的"折叠之后信息面板再也不出现"就是它。
 *
 * 现在统一为：面板恒 320px 覆盖式，停靠区自己反向平移
 * （`translateX(-rail-shift)`）贴住**可见区**右缘。正文行宽在视口不变的前提下
 * 一次都不重算，符合 4.4.2.5「面板不改变正文行宽」的原始意图。
 *
 * 故此处**不再保留**分界常量：留一个没人读的 1440 只会让后来者以为挤压式还在。
 */

/** 从 localStorage 读回当前展开的面板（无 / 非法值 → null = 折叠）。 */
export function readPanelState(): PanelKind | null {
  try {
    const v = localStorage.getItem(PANEL_STATE_KEY)
    if (v === 'property' || v === 'info') return v
  } catch {
    // 隐私模式下 localStorage 可能直接抛异常；面板打不开不该让整页崩掉。
  }
  return null
}

/** 持久化当前展开的面板（null = 全部折叠）。 */
export function writePanelState(kind: PanelKind | null): void {
  try {
    if (kind === null) localStorage.removeItem(PANEL_STATE_KEY)
    else localStorage.setItem(PANEL_STATE_KEY, kind)
  } catch {
    /* 同 readPanelState：持久化失败只影响"下次打开时是否记得"，不影响本次功能 */
  }
}

/**
 * 切换面板：点同一个 → 收起；点另一个 → 直接替换（**互斥是结构性的**）。
 *
 * 这是"两个面板不得同时展开"的唯一实现点。任何新面板都要走这里，
 * 不要在自己的组件里另写一个开关。
 */
export function togglePanel(current: PanelKind | null, kind: PanelKind): PanelKind | null {
  return current === kind ? null : kind
}
