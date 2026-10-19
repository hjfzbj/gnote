// 5.13.2 打字机模式实现路径。
//
// 【方案书第 15 章审查补录 · M3.3 第 3 批】5.13 表里只有"命令面板 → M3.10"
// "表格增强 → M4""草稿恢复 → M3.3"三项标了里程碑，**打字机模式没有任何子阶段
// 认领**。它依赖编辑器实例（`coordsAtPos` / `scrollDOM`），只能随编辑器本体
// 落地，故补入 M3.3。
//
// 实现严格按 5.13.2 的五步，其中第 4 步是**最容易写错**的一条：
// 用 `EditorView.scrollIntoView` 会和 CM6 自己的滚动策略打架（它按"最小滚动
// 距离"把光标带进视野，结果光标停在屏幕底部而不是中间）。因此直接改
// `scrollDOM.scrollTop`，把光标恒定钉在视口中线。

import { Facet, type Extension } from '@codemirror/state'
import { EditorView } from '@codemirror/view'

/** 开关状态（跨设备同步，存 `preferences.typewriter_mode`）。 */
export const typewriterEnabled = Facet.define<boolean, boolean>({
  combine: (values) => values.some((v) => v),
  static: true,
})

/*
 * 参数**必须写全两个类型实参** `Facet<boolean, boolean>`。
 *
 * `Facet.define<boolean, boolean>()` 返回的是**单值** facet（第二实参 = 值类型），
 * 而裸写 `Facet<boolean>` 时第二实参取默认 `readonly boolean[]`（多值 facet）。
 * 二者不是同一个类型：只写 `Facet<boolean>` 会让调用处传入 `typewriterEnabled`
 * 时报 TS2345（`boolean` 不能赋给 `readonly boolean[]`）。
 */
export function typewriterMode(enabled: Facet<boolean, boolean>): Extension {
  return [
    enabled.of(true),
    EditorView.updateListener.of((u) => {
      if (!u.view.state.facet(enabled)) return
      if (!u.selectionSet && !u.docChanged) return

      const view = u.view
      const scrollDOM = view.scrollDOM
      // 只在**可滚动**时才调：不可滚动时 scrollTop 恒为 0，算出来的位移会把
      // 光标推到看不见的地方（短文档实测表现为"一输入就跳一下"）。
      if (scrollDOM.scrollHeight <= scrollDOM.clientHeight) return

      // requestAnimationFrame 内取坐标：紧接 dispatch 时布局尚未更新，
      // coordsAtPos 拿到的是上一帧的位置。
      requestAnimationFrame(() => {
        if (!view.dom.isConnected) return
        const pos = view.state.selection.main.head
        const rect = view.coordsAtPos(pos)
        if (!rect) return
        const target = scrollDOM.scrollTop + (rect.top - scrollDOM.clientHeight / 2)
        scrollDOM.scrollTop = Math.max(0, target)
      })
    }),
  ]
}
