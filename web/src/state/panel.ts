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

/**
 * 挤压 / 覆盖的分界（4.4.2.5 + 4.4.3.2：同一套规则，不得各写一套）。
 *
 *   < 1440px → **覆盖式**：面板浮于正文之上，正文行宽保持 800px 不变；
 *   ≥ 1440px → **挤压式**：正文区收窄，行宽相应减小。
 */
export const PANEL_SQUEEZE_MIN_PX = 1440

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
