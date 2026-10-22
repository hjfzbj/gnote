// 4.8 多标签页（M3.10 第 6 批）。
//
// 归属（4.8 / 5.16 明文）：多标签是**纯本地临时 UI 状态** —— "我在这个浏览器里
// 打开了哪几篇笔记"换设备时不需要跟着走（另一台设备有它自己的打开集合）。
// 故存 `localStorage`，**不进 `preferences` 白名单**（4.9 验收 C 项专门把守这一条）。
//
// 为什么不做成路由的一部分：URL 只能表达"当前这一篇"，而标签条的语义是
// "这几篇都开着、可在其间来回"。把它塞进 URL 会同时带来两个问题 ——
// 刷新后标签顺序需要反序列化，且分享链接会带上别人的打开集合。
//
// 不引入 Pinia（2.2 锁定）：本模块只有一个数组 + 六个纯函数，
// 一个模块级 `ref` 就是全部需要的东西。

import { ref } from 'vue'

export interface Tab {
  uid: string
  title: string
  /** 固定标签：不被"关闭其它"清掉，且不渲染关闭按钮（避免误关）。 */
  pinned: boolean
}

const LS_KEY = 'ui:tabs'

export const tabs = ref<Tab[]>([])

function persist(): void {
  try {
    localStorage.setItem(LS_KEY, JSON.stringify(tabs.value))
  } catch {
    /* 隐私模式下写不了；标签条只是便利功能，失败不影响任何编辑能力 */
  }
}

export function loadTabs(): void {
  try {
    const raw = localStorage.getItem(LS_KEY)
    if (!raw) return
    const arr = JSON.parse(raw) as unknown
    if (!Array.isArray(arr)) return
    tabs.value = arr
      .filter((x): x is Tab => {
        const o = x as Partial<Tab> | null
        return !!o && typeof o.uid === 'string' && o.uid.length > 0
      })
      .map((o) => ({
        uid: o.uid,
        title: typeof o.title === 'string' ? o.title : '',
        pinned: o.pinned === true,
      }))
  } catch {
    tabs.value = []
  }
}

/** 打开 / 顶到最前。已在列表中则只更新标题（标题可能在外处被改过）。 */
export function openTab(uid: string, title = ''): void {
  if (!uid) return
  const i = tabs.value.findIndex((t) => t.uid === uid)
  if (i >= 0) {
    if (title && tabs.value[i].title !== title) {
      tabs.value[i] = { ...tabs.value[i], title }
      persist()
    }
    return
  }
  tabs.value = [...tabs.value, { uid, title, pinned: false }]
  persist()
}

/** 标题改名 / 加载出标题后回填（列表项不带标题，靠这里补）。 */
export function renameTab(uid: string, title: string): void {
  const i = tabs.value.findIndex((t) => t.uid === uid)
  if (i < 0) return
  if (tabs.value[i].title === title) return
  tabs.value[i] = { ...tabs.value[i], title }
  persist()
}

export function closeTab(uid: string): void {
  const next = tabs.value.filter((t) => t.uid !== uid)
  if (next.length === tabs.value.length) return
  tabs.value = next
  persist()
}

/**
 * 关闭 uid 并**返回"下一个应激活"的 uid**（没有剩余标签时返回 `''`）。
 *
 * 【第二十三轮 · 关闭标签的激活规则】此前 `closeTab` 只把标签从数组里摘掉，
 * **不碰路由** —— 于是"关掉当前标签"之后正文与标题栏仍停在刚被关掉的那篇上：
 * 标签条少了一个，内容区纹丝不动，两者当场失去同步。这不是视觉小瑕疵：
 * 若那篇随后被删除，编辑器会继续对一篇不存在的笔记自动保存（PUT 404 被
 * `reasonOf` 误判成"离线" ⇒ 无限重试 + 黄条常驻），用户看到的是"系统错乱"。
 *
 * 行业口径（Chrome / Firefox / Edge / VS Code / Obsidian 一致）：
 *   · 关闭**当前**标签 → 激活**右邻**；右侧没有（关的是最后一个）→ 激活**左邻**；
 *   · 关闭**非当前**标签 → 当前激活项**不动**；
 *   · 关到一条不剩 → 回到**空态**（由调用方决定，本函数只回 `''`）。
 *
 * 返回 `''` **不代表失败**：它就是"没有下一篇了"这个事实。
 */
export function closeTabAndNext(uid: string): string {
  const i = tabs.value.findIndex((t) => t.uid === uid)
  if (i < 0) return ''
  const rest = tabs.value.filter((t) => t.uid !== uid)
  tabs.value = rest
  persist()
  if (rest.length === 0) return ''
  // `Math.min(i, len - 1)`：i 越界（关的是最后一个）时自动落回左邻，
  // 正是"右邻优先、无右邻取左邻"的一行写法。
  return rest[Math.min(i, rest.length - 1)].uid
}

/** 关闭除 uid 外的全部（固定的标签保留）。 */
export function closeOthers(uid: string): void {
  tabs.value = tabs.value.filter((t) => t.uid === uid || t.pinned)
  persist()
}

/*
 * 【第二十四轮】右键菜单的**方向性关闭**（关闭右侧 / 关闭左侧 / 全部关闭）。
 *
 * 4.8 只写了"关闭"与"关闭其它"，而"关闭右侧标签"是浏览器标签条通行了二十
 * 年的操作（Chrome / Edge / Firefox 的右键菜单都有，Firefox 还多一条"关闭
 * 左侧"）。只有"关闭"与"关闭其它"时，用户想留下左边三篇、清掉右边七篇，
 * 只能逐条点 × —— 八次点击做一个一次点击就能完成的事。
 *
 * 与"关闭其它"的分工：
 *   · 关闭其它 / 全部关闭 —— **保留固定标签**（固定的意义就是"别被批量清掉"，
 *     与 Chrome 固定标签不受"关闭其它标签"影响同口径）；
 *   · 关闭右侧 / 左侧 —— **按字面执行**，含固定标签。方向性指令表达的是
 *     "这一侧的都不要了"，此时还留下几个固定项会让结果与用户预期不符。
 *
 * 返回值沿用 `closeTabAndNext` 的口径：若**当前**标签被关掉了，返回下一个应
 * 该激活的 uid（右邻优先、无右邻取左邻）；否则返回 `''`（当前不动）。
 */

/**
 * 关闭某一侧（含）之外的标签，并在当前项被关掉时给出下一个激活项。
 *
 * @param keep 保留侧的判据：返回 true 表示这一项留下。
 */
function closeSide(keep: (i: number, uid: string) => boolean, currentUid: string): string {
  const before = tabs.value
  const i = before.findIndex((t) => t.uid === currentUid)
  const rest = before.filter((t, idx) => keep(idx, t.uid))
  if (rest.length === before.length) return ''
  tabs.value = rest
  persist()
  if (rest.length === 0) return ''
  if (i >= 0 && rest.some((t) => t.uid === currentUid)) return ''
  // 当前项被关掉了：取它原来位置上**新数组的同一处**，越界则落回末位。
  return rest[Math.min(Math.max(i, 0), rest.length - 1)].uid
}

/** 关闭 uid **右侧**的全部标签（不含 uid 自己）。 */
export function closeRight(uid: string, currentUid: string): string {
  const at = tabs.value.findIndex((t) => t.uid === uid)
  if (at < 0) return ''
  return closeSide((idx) => idx <= at, currentUid)
}

/** 关闭 uid **左侧**的全部标签（不含 uid 自己）。 */
export function closeLeft(uid: string, currentUid: string): string {
  const at = tabs.value.findIndex((t) => t.uid === uid)
  if (at < 0) return ''
  return closeSide((idx) => idx >= at, currentUid)
}

/** 全部关闭（固定的保留）。固定项一个都没有时等价于清空。 */
export function closeAll(currentUid: string): string {
  const rest = tabs.value.filter((t) => t.pinned)
  if (rest.length === 0) {
    tabs.value = []
    persist()
    return ''
  }
  return closeSide((_idx, id) => {
    const t = tabs.value.find((x) => x.uid === id)
    return t?.pinned === true
  }, currentUid)
}

export function togglePin(uid: string): void {
  const i = tabs.value.findIndex((t) => t.uid === uid)
  if (i < 0) return
  tabs.value[i] = { ...tabs.value[i], pinned: !tabs.value[i].pinned }
  persist()
}

/** 拖拽排序：把 from 位置的标签移到 to 位置。 */
export function moveTab(from: number, to: number): void {
  const n = tabs.value.length
  if (from < 0 || from >= n || to < 0 || to >= n || from === to) return
  const next = tabs.value.slice()
  const [item] = next.splice(from, 1)
  next.splice(to, 0, item)
  tabs.value = next
  persist()
}

export function isOpen(uid: string): boolean {
  return tabs.value.some((t) => t.uid === uid)
}

/** 标题兜底：未命名笔记在标签条上不能是空白（用户无从区分两个空标签）。 */
export function tabTitle(t: Tab): string {
  return t.title.trim() || '未命名笔记'
}
