// 4.2 / 4.4.4：窄屏（≤ 1080px）侧边栏抽屉的**开合状态**，唯一真源。
//
// 为什么必须升成共享 ref（它原本是 AppShell 的局部 `ref`）：
//
//   · 手机底栏的「菜单」按钮要能**切换**（点开、再点收起），就必须知道当前是
//     开还是关。旧实现里底栏只会 `dispatchEvent('gnote:open-sidebar')` —— 单向
//     的"打开"，于是同一个按钮连点两次的净效果是"还是开着"，用户只能去点遮罩
//     才能收回侧边栏（第五十三轮用户实测第二条）。
//   · 顺带还解决"菜单按钮要有按下态"：`aria-expanded` 与高亮都得读这个值。
//
// 为什么不用自定义事件双向同步：
//   事件是单向广播，要拿状态就得再发一条"状态变了"的事件回来，两个方向各一套
//   事件名，中间任何一处忘了转发就会静默错位（本项目已踩过同类坑：视图 → 外壳
//   → 列表三段转发，漏一段就"点了没反应"）。一个 `ref` 同时满足"立即、响应式、
//   可写"，代价为零 —— 与 `state/layout.ts` 的 `railShiftPx` 同一取舍。
//
// 写入者只有两处：AppShell（边缘滑动 / Esc / 点遮罩 / 固定侧边栏）与底栏（菜单键）。
import { ref } from 'vue'

/** 抽屉是否展开。`true` 时 `.shell-mask` 与 `.shell-drawer` 同时生效。 */
export const drawerOpen = ref(false)

/** 切换（底栏「菜单」键的语义：同一个键开、同一个键关）。 */
export function toggleDrawer(): void {
  drawerOpen.value = !drawerOpen.value
}
