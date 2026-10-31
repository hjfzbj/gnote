<script setup lang="ts">
// 5.7 任务汇总视图 + 看板视图（M3.7 第 5 批）。
//
// 硬约束，逐条对应方案书：
//  ① **两种模式共用同一端点**（5.7 表格）：列表模式 `GET /api/tasks`，
//     看板分组模式 `GET /api/tasks?view=kanban&groupBy=...`，以 `view` 区分；
//  ② **一律只读跳转**（4.10 编辑态约束）：点击条目跳到 `/note/:uid?line=<行号>`
//     （5.6 跳转协议），不在视图内提供正文编辑；
//  ③ **改状态走 `PUT /api/notes/:uid/task-status`**（5.7.2），body 携带
//     `{ lineNo, anchorHash, status, version }`；`version` 是笔记的乐观锁版本，
//     任务响应里没有它，故切换前先 `GET /api/notes/:uid` 取一次；
//  ④ **暂缓态禁用拖拽/勾选**（5.17 表格第 3 行）：离线时 task-status 不进 outbox
//     （anchorHash 三级定位重放的成本远超收益），整体禁用并提示"可在笔记内勾选"；
//  ⑤ **看板列 = 分组（tag / meta:<属性名>）**（5.7 验收 B③），列内再按状态分
//     「未完成 / 已完成」两区；拖拽（5.7.2）改的是**状态**——服务端没有"改任务
//     归属标签"的写端点，唯一可拖拽改变的维度就是 `- [ ]` ↔ `- [x]`；
//     【第六十六轮】拖拽因此**只在本列内成立**：跨列拖放不接受（不亮高亮、松手
//     不动作），否则是"拖进别的列 → 实际改了状态 → 卡片跳回原列"的假动作。
//     同一轮还修掉一个真 bug：拖拽发出的 status 被取反过（拖到已完成发的是 0）；
//  ⑥ **拖拽用 Pointer Events 自研**（4.3.6：不引入手势库），**只由把手发起**
//     （把手 `touch-action: none`，卡片本体 `touch-action: auto`）—— HTML5
//     Drag and Drop 在触屏上根本不派发事件，用它等于移动端没有拖拽。
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { Check, Circle, GripVertical } from '@lucide/vue'
import { api, ApiRequestError } from '../api/client'
import type { KanbanResult, TaskItem } from '@shared/types'
import { pushToast } from '../ui/toast'
import { status as syncStatus, subscribe as subscribeSync, type SyncStatus } from '../sync/connection'
import CalendarView from './CalendarView.vue'

const route = useRoute()
const router = useRouter()

// ── 模式（4.10：列表 / 看板两种模式；日历是独立路由）────────────────────
//
// 【第二十五轮】顶部的「列表 / 看板 / 日历」三标签已删除（理由见模板处
// 大注释）：导航归侧边栏。模式现在**只由 `?view=` query 决定**：
//   · 侧边栏「任务」→ /tasks            → list
//   · 侧边栏「看板」→ /tasks?view=kanban → kanban
//   · 侧边栏「日历」→ /calendar          → 独立路由（CalendarView，无本头部）
// `?view=calendar` 仍被识别（嵌入同一份 CalendarView 组件，移动端兜底），
// 但界面上不再有通向它的标签。
type Mode = 'list' | 'kanban' | 'calendar'
const mode = ref<Mode>('list')

// ── 列表模式 ────────────────────────────────────────────────────────────

const items = ref<TaskItem[]>([])
const cursor = ref<string | null>(null)
const loading = ref(false)
const loadingMore = ref(false)
const errorText = ref('')
/** 状态筛选：open = 未完成，done = 已完成，all = 两者（5.7：默认 200 条一页）。 */
const statusFilter = ref<'open' | 'done' | 'all'>('open')

const sync = ref<SyncStatus>(syncStatus())
let unsubSync: (() => void) | null = null
onMounted(() => {
  unsubSync = subscribeSync((s) => {
    sync.value = s
  })
  void loadList(true)
})
onBeforeUnmount(() => {
  unsubSync?.()
  detachDrag()
})

/** 5.17 表格第 3 行：暂缓态（离线）禁用任务状态交互。 */
const interactive = computed(() => sync.value.state !== 'deferred')

async function loadList(reset: boolean): Promise<void> {
  if (reset) {
    loading.value = true
    cursor.value = null
  } else {
    if (cursor.value === null || loadingMore.value) return
    loadingMore.value = true
  }
  errorText.value = ''
  try {
    const params = new URLSearchParams({ limit: '200' })
    if (statusFilter.value !== 'all') params.set('status', statusFilter.value)
    if (!reset && cursor.value) params.set('cursor', cursor.value)
    const r = await api.getList<TaskItem[]>(`/api/tasks?${params.toString()}`)
    const data = (r as { data?: TaskItem[] }).data ?? []
    const next = (r as { cursor?: string | null }).cursor ?? null
    if (reset) items.value = data
    else items.value.push(...data)
    cursor.value = next
  } catch (e) {
    errorText.value = e instanceof ApiRequestError ? e.message : '加载失败'
  } finally {
    loading.value = false
    loadingMore.value = false
  }
}

function onFilterChange(): void {
  void loadList(true)
}

// 5.7 表格：列表视图**按未完成 / 已完成分组**。
const openItems = computed(() => items.value.filter((t) => t.status === 0))
const doneItems = computed(() => items.value.filter((t) => t.status === 1))

// ── 任务状态切换（5.7.2 三级定位 + 乐观锁）───────────────────────────────

/** 正在切换的行（`noteUid + ':' + lineNo`），用于禁用该行的重复点击。 */
const pendingKey = ref('')

/**
 * 改任务状态（5.7.2 三级定位 + 乐观锁）。
 *
 * 【第六十六轮 · 修 bug】`next` 必须能**显式指定目标状态**。
 *
 * 原来的签名只吃一个 `t`，目标状态恒为 `t.status === 0 ? 1 : 0`。而拖拽路径传进来的
 * `moved` 已经把 `status` 改成了目标值（`{ ...d.task, status: target }`）——
 * 于是"拖到已完成"实际发出的是 `status: 0`。服务端幂等返回 200、toast 照弹
 * 「已完成」，界面重取后卡片纹丝不动：**看板拖拽从来没生效过**，且没有任何报错。
 *
 * 现在两条路径分开表达：点击 = "翻转"（不传 `next`），拖拽 = "置为某个值"。
 * 这也是语义上更诚实的形状 —— 拖拽的目标是"放到哪一区"，不是"取反"。
 */
async function toggleTask(t: TaskItem, next?: 0 | 1): Promise<boolean> {
  if (!interactive.value) {
    pushToast('当前离线，暂不能修改任务状态，可在笔记内勾选', 'info')
    return false
  }
  const key = `${t.noteUid}:${t.lineNo}`
  if (pendingKey.value === key) return false
  const target: 0 | 1 = next ?? (t.status === 0 ? 1 : 0)
  pendingKey.value = key
  try {
    // version 必须现取：任务响应不含笔记版本，而 PUT 的乐观锁要求它精确匹配。
    const note = await api.get<{ version?: number }>(`/api/notes/${t.noteUid}`)
    const version = Number(note?.version)
    if (!Number.isFinite(version) || version < 1) {
      pushToast('读取笔记版本失败，请重试', 'error')
      return false
    }
    await api.put(`/api/notes/${t.noteUid}/task-status`, {
      lineNo: t.lineNo,
      anchorHash: t.anchorHash,
      status: target,
      version,
    })
    // 写的是**原对象**：拖拽路径传的是原任务，这里改它，列表 / 看板两处引用同一份。
    t.status = target
    return true
  } catch (e) {
    if (e instanceof ApiRequestError && e.status === 409) {
      if (e.code === 'TASK_LINE_MOVED') {
        pushToast('任务已变化，已刷新列表', 'info')
        await loadList(true)
        return false
      }
      if (e.code === 'VERSION_CONFLICT') {
        pushToast('笔记已在其他设备被修改，请刷新后重试', 'error')
        return false
      }
    }
    pushToast(`操作失败：${e instanceof Error ? e.message : '未知错误'}`, 'error')
    return false
  } finally {
    pendingKey.value = ''
  }
}

async function onListToggle(t: TaskItem): Promise<void> {
  const before = t.status
  const ok = await toggleTask(t)
  if (ok) pushToast(before === 0 ? '已完成' : '已恢复未完成', 'info')
}

function openNote(t: TaskItem): void {
  void router.push({ path: `/note/${t.noteUid}`, query: { line: String(t.lineNo) } })
}

// ── 看板模式（5.7.1 分组语义四项）────────────────────────────────────────

const kanban = ref<KanbanResult | null>(null)
const kanbanLoading = ref(false)
const kanbanError = ref('')
/**
 * 分组依据：跨设备偏好走服务端 `preferences.kanban_group_by`（5.7 表格）。
 * 本地先有值即可渲染，切换时写回服务端。
 */
const groupBy = ref('tag')

async function loadKanban(): Promise<void> {
  kanbanLoading.value = true
  kanbanError.value = ''
  try {
    const params = new URLSearchParams({ view: 'kanban', limitGroups: '50' })
    if (groupBy.value) params.set('groupBy', groupBy.value)
    /*
     * 【第二十二轮 · 真实缺陷修复】必须带 `{ full: true }`。
     *
     * 6.5 的看板响应是**平铺对象** `{ groups, truncated, hiddenTasks }` ——
     * 后端 taskHandler 明写"无 cursor / data 包裹，原样输出"。而 `api.get`
     * 默认返回 `json.data`，这里恒得 `undefined`：
     *   · 看板永远显示"还没有任务"（`columns` 恒空）；
     *   · 5.7.1 / 6.5 的 500 行截断横幅**永不触发**（`totalTaskRows` 恒 0）。
     * 与 #107 同一根因（把已剥壳的返回值又当壳读一遍），类型断言还能骗过
     * `vue-tsc` —— 故判据必须落在"看板里真的有卡片"上。
     */
    kanban.value = await api.get<KanbanResult>(`/api/tasks?${params.toString()}`, { full: true })
  } catch (e) {
    kanbanError.value = e instanceof ApiRequestError ? e.message : '加载失败'
  } finally {
    kanbanLoading.value = false
  }
}

async function switchMode(m: Mode): Promise<void> {
  mode.value = m
  if (m === 'kanban') await loadKanban()
  else if (m === 'list') await loadList(true)
  // calendar 自己在其 onMounted / 月份切换里取数（CalendarView 独立可用）。
}

/**
 * `?view=kanban|calendar` 初始模式（AppShell 的侧边栏"看板 / 日历"入口用）。
 *
 * 不处理的话点了侧边栏"看板"只会进入列表模式 —— 入口看起来失效。
 * 用 `immediate` 的 watch 而不是只在 onMounted 里读一次：侧边栏在本视图
 * 已挂载时再次点击（同一个 `/tasks` 只改 query）不会重新挂载组件，
 * 只靠 onMounted 会"点了没反应"。
 */
function applyViewQuery(): void {
  /*
   * 【第二十八轮 · 真 bug】**缺省必须落到列表**，"认得出才切"是错的。
   *
   * 原实现逐个比对 `v === 'kanban' || v === 'calendar' || v === 'list'`，
   * 三个都不等就**什么都不做**。而侧边栏「任务」入口 push 的是**裸**
   * `/tasks`（AppShell：`case 'tasks': router.push({ path: '/tasks' })`）——
   * `route.query.view` 为 `undefined`，一个分支都命中不了，于是：
   *
   *   看板 → 再点「任务」→ URL 变成 /tasks（无 query）→ 本函数静默返回
   *   → 第三栏仍旧是看板，且侧边栏高亮已经跳到「任务」（高亮由路由推导）。
   *   两处指示互相打架，用户看到的就是"切不回任务"。
   *
   * 对照看板入口：它 push 的是 `/tasks?view=kanban`，有 query 才能命中 ——
   * 所以"点看板能过去、点任务回不来"，单向失效，正是这个 asymmetry 的症状。
   *
   * 修法是**把缺省值显式化**：`view` 缺失或无法识别一律按列表，而不是
   * "不认识就不动"。语义上「任务」入口表达的本来就是列表模式，裸 `/tasks`
   * 就该等于 `?view=list`。
   */
  const v = route.query.view
  const target: Mode = v === 'kanban' || v === 'calendar' ? v : 'list'
  if (mode.value !== target) void switchMode(target)
}
watch(() => route.query.view, applyViewQuery)

/** 读取服务端分组依据偏好（5.16：跨设备同步）。 */
async function loadGroupByPref(): Promise<void> {
  try {
    const p = await api.get<{ kanban_group_by?: string }>('/api/preferences')
    const v = p?.kanban_group_by
    if (typeof v === 'string' && v) groupBy.value = v
  } catch {
    // 取不到用默认 tag（服务端 ResolveGroupBy 同口径回落）。
  }
}

async function changeGroupBy(v: string): Promise<void> {
  groupBy.value = v
  try {
    await api.put('/api/preferences', { kanban_group_by: v })
  } catch {
    pushToast('分组依据保存失败（跨设备同步未生效）', 'error')
  }
  await loadKanban()
}

/**
 * 列排序（5.7.1 四项之一）：**按组内任务数降序**，相同则分组名字典序升序；
 * "未分类"列**永远置于最右侧**，不参与排序、不受 50 组上限约束。
 */
const sortedColumns = computed(() => {
  const groups = kanban.value?.groups ?? []
  return [...groups].sort((a, b) => {
    if (a.key === null) return 1
    if (b.key === null) return -1
    if (b.tasks.length !== a.tasks.length) return b.tasks.length - a.tasks.length
    return a.label.localeCompare(b.label)
  })
})

/**
 * 6.5 / 5.7.1：**前端 500 行截断**。
 *
 * 口径必须先说清，否则会被实现成另一件事：
 *  · 500 是**行数**，不是"去重任务数"——标签分组是多归属，一篇笔记有 3 个标签
 *    就出现在 3 列，`Σ groups[].tasks.length` 才是渲染成本的真实来源；
 *  · 截断**由前端做**，服务端没有 `LIMIT`（步骤 2 只受 50 组约束，见 6.5）；
 *  · `hiddenTasks` **不覆盖**这一层（6.5 明文），所以本层要单独出文案。
 *
 * 原实现只写了横幅、**没有真截断**：`uniqueTaskCount > 500` 时提示"仅显示前
 * 500 条"，而 500 条全部照常渲染 —— 提示与行为相反，既没省下渲染成本，也让
 * 用户以为数据被裁剪过（实际没有）。计数还用了去重任务数，与"行"不同轴。
 *
 * 截断顺序 = 列的显示顺序（任务数降序、未分类最后）。整列被裁光则**不渲染该列**：
 * 保留一列没有卡片的空列头，除了多占横向空间没有任何信息量。
 */
const KANBAN_MAX_ROWS = 500

/** 截断前的总行数（同一任务在多标签列重复计 —— 与 500 的口径一致）。 */
const totalTaskRows = computed(() =>
  sortedColumns.value.reduce((s, c) => s + c.tasks.length, 0),
)

const columns = computed(() => {
  let budget = KANBAN_MAX_ROWS
  const out: typeof sortedColumns.value = []
  for (const col of sortedColumns.value) {
    if (budget <= 0) break
    if (col.tasks.length <= budget) {
      out.push(col)
      budget -= col.tasks.length
      continue
    }
    out.push({ ...col, tasks: col.tasks.slice(0, budget) })
    budget = 0
  }
  return out
})

/**
 * 只有一列、且那一列是「未分类」（`key === null`）—— 见模板里的说明。
 *
 * 这个标记只用来**解释**布局，不用来改变布局：把唯一一列藏起来或者强行拆成
 * "未完成 / 已完成"两列，都会让"列 = 分组属性"这个语义当场自相矛盾。
 */
const singleUntagged = computed(
  () => columns.value.length === 1 && (columns.value[0].key ?? null) === null,
)

/** 列内按状态分区（5.7.2 拖拽的目标就是这两个区）。 */
function openOf(col: { tasks: TaskItem[] }): TaskItem[] {
  return col.tasks.filter((t) => t.status === 0)
}
function doneOf(col: { tasks: TaskItem[] }): TaskItem[] {
  return col.tasks.filter((t) => t.status === 1)
}

onMounted(() => {
  void loadGroupByPref()
  applyViewQuery()
})

// ── 看板拖拽（4.3.6：Pointer Events 自研 + 把手方案）──────────────────────
//
// 为什么不用 HTML5 Drag and Drop：它在触屏设备上**根本不派发** dragstart /
// drop（移动端浏览器不为触摸手势合成 DnD 事件），用了它移动端就没有拖拽。
// Pointer Events 一套代码同时覆盖鼠标 / 触摸 / 笔。
//
// 流程：pointerdown 在把手上（`touch-action: none`，浏览器不抢手势）→ 记录
// 待拖任务与一个跟随光标的浮动层 → pointermove 用 elementFromPoint 找当前
// 命中哪个放置区（`.tv-zone[data-status]`）→ pointerup 执行切换。

const dragging = ref<{ task: TaskItem; x: number; y: number; col: Element | null } | null>(null)
const overStatus = ref<number | null>(null)

function detachDrag(): void {
  window.removeEventListener('pointermove', onDragMove)
  window.removeEventListener('pointerup', onDragUp)
  window.removeEventListener('pointercancel', onDragUp)
}

function onHandleDown(e: PointerEvent, t: TaskItem): void {
  if (!interactive.value) {
    pushToast('当前离线，暂不能修改任务状态，可在笔记内勾选', 'info')
    return
  }
  e.preventDefault()
  // 记下起始列：拖拽只在**本列的两个状态区**之间成立，见 onDragMove。
  const col = (e.currentTarget as HTMLElement | null)?.closest('.tv-col') ?? null
  dragging.value = { task: t, x: e.clientX, y: e.clientY, col }
  window.addEventListener('pointermove', onDragMove)
  window.addEventListener('pointerup', onDragUp)
  window.addEventListener('pointercancel', onDragUp)
}

function onDragMove(e: PointerEvent): void {
  const d = dragging.value
  if (!d) return
  d.x = e.clientX
  d.y = e.clientY
  // 元素命中测试：浮动层自身要让开（pointer-events: none），否则它会被
  // elementFromPoint 当成分割目标，overStatus 恒为 null。
  const el = document.elementFromPoint(e.clientX, e.clientY)
  const zone = el?.closest<HTMLElement>('.tv-zone')
  /*
   * 【第六十六轮】只认**本列**的放置区。
   *
   * 列 = 分组维度（标签 / metadata），可拖拽改的只有「未完成 ↔ 已完成」这一个
   * 维度。跨列拖拽原来也会命中（把别的列当成放置区），结果是：卡片在视觉上被
   * 拖进「生活」，松手后却被判为"标记完成"，然后**跳回自己那一列** —— 用户读到的
   * 是"我明明拖过去了，它跑回去了"，而真正发生的事（改状态）完全不可见。
   *
   * 行业口径一致：Notion 的看板列就是那列的分组属性值，拖进另一列 = 改属性；
   * 分组维度不可写时不接受拖放（不是悄悄改成别的动作）。本项目的分组是**笔记的**
   * 标签，任务级别没有归属可改（改标签会动整篇笔记），故唯一诚实的做法是
   * **不接受跨列拖放**：不亮高亮、松手不动作。
   */
  const sameCol = zone && d.col && zone.closest('.tv-col') === d.col
  overStatus.value = sameCol ? Number(zone!.dataset.status) : null
}

async function onDragUp(): Promise<void> {
  const d = dragging.value
  detachDrag()
  dragging.value = null
  const target = overStatus.value
  overStatus.value = null
  if (!d || target === null || target === d.task.status) return
  // 传**原任务 + 显式目标**：传一份改过 status 的副本会让 toggleTask 再取反一次
  // （那条路径曾把"拖到已完成"发成 status=0，见 toggleTask 的说明）。
  const ok = await toggleTask(d.task, target === 1 ? 1 : 0)
  if (ok) {
    pushToast(target === 1 ? '已完成' : '已恢复未完成', 'info')
    await loadKanban()
  }
}

/** 卡片上「标记为完成 / 未完成」的菜单等价入口（4.3.6 可达性约束）。 */
async function onCardToggle(t: TaskItem): Promise<void> {
  const before = t.status
  const ok = await toggleTask(t)
  if (ok) {
    pushToast(before === 0 ? '已完成' : '已恢复未完成', 'info')
    await loadKanban()
  }
}
</script>

<template>
  <main class="tasks" aria-label="任务视图">
    <!--
      【第二十五轮】顶部原先有三个模式标签（列表 / 看板 / 日历），已删除。

      删除理由（对标行业标准 + 本项目自己的既定口径）：
        ① **导航归侧边栏**：第一栏"视图"组已有 任务 / 看板 / 日历 三个独立
           入口，且日历走独立路由（/calendar，顶部本来就没有这三个按钮）——
           同一组导航在屏幕上出现两次，正是第四轮从中间栏删掉那排筛选 chip
           的同一个病（"改了一处另一处不跟着变，会被直接判成筛选失效"）。
        ② 行业口径（Apple Reminders / Linear / Obsidian Tasks）：每个视图是
           一个**独立目的地**，切换走侧边栏；Notion 那种"库内视图切换条"
           成立的前提是侧边栏只有**一个**数据库入口 —— 我们侧边栏已经有三个，
           再留库内切换条就是第三份入口。
        ③ 移动端不受影响：底部导航第五位"菜单"开抽屉，日历 / 看板都在抽屉里
           （原注释担心的"底部导航没有第 6 位"不成立）。

      模式仍由 `?view=` query 决定（AppShell 的侧边栏"看板"入口带
      `?view=kanban`），URL 可直接进入任一模式；`?view=calendar` 仍可用
      （嵌入同一份 CalendarView 组件），只是不再有库内标签入口。
    -->
    <header class="tv-head">
      <div class="tv-head-main">
        <h1 class="tv-title">{{ mode === 'kanban' ? '看板' : '任务' }}</h1>
        <!--
          【第六十八轮】一句话说清「任务」与「看板」的关系。
          用户实测反馈："它和第一栏的任务是一个功能吗？"—— 它们是**同一批数据**
          （都读 `- [ ]`，同一端点）的两种视图，但侧栏两个入口长得像两个功能，
          页面上没有任何字说明这件事。行业口径（Notion database views /
          Todoist 的 List 与 Board / Linear 的 Board）都是"一个数据集、多个视图"，
          区别只在"维度不同"：列表按**状态**分组，看板按**分组依据**分列。
        -->
        <p class="tv-sub">
          <template v-if="mode === 'kanban'">
            与「任务」是同一批任务：列表按状态分组，看板按下面的「分组依据」分列。
          </template>
          <template v-else>
            汇总所有笔记里的 <code>- [ ]</code>；看板是同一批任务的分列视图。
          </template>
        </p>
      </div>
      <!-- 看板：顶部下拉切分组依据（4.10 桌面布局；移动端同样保留）。 -->
      <div v-if="mode === 'kanban'" class="tv-groupby">
        <label for="kanban-groupby">分组依据</label>
        <select
          id="kanban-groupby"
          class="field-select"
          :value="groupBy"
          @change="changeGroupBy(($event.target as HTMLSelectElement).value)"
        >
          <option value="tag">标签</option>
          <option value="meta:status">metadata.status</option>
          <option value="meta:priority">metadata.priority</option>
        </select>
      </div>
    </header>

    <!-- ── 列表模式 ─────────────────────────────────────────────────── -->
    <template v-if="mode === 'list'">
      <div class="tv-filter" role="group" aria-label="状态筛选">
        <button type="button" :class="{ on: statusFilter === 'open' }" @click="statusFilter = 'open'; onFilterChange()">
          未完成
        </button>
        <button type="button" :class="{ on: statusFilter === 'done' }" @click="statusFilter = 'done'; onFilterChange()">
          已完成
        </button>
        <button type="button" :class="{ on: statusFilter === 'all' }" @click="statusFilter = 'all'; onFilterChange()">
          全部
        </button>
      </div>

      <p v-if="errorText" class="tv-error" role="alert">{{ errorText }}</p>
      <p v-if="loading" class="tv-loading">加载中…</p>

      <template v-else-if="items.length > 0">
        <section v-if="openItems.length > 0" class="tv-group" aria-label="未完成">
          <h2>未完成（{{ openItems.length }}）</h2>
          <ul class="tv-list">
            <li v-for="t in openItems" :key="`${t.noteUid}:${t.lineNo}:${t.anchorHash}`">
              <button
                type="button"
                class="tv-check"
                :aria-label="`标记完成：${t.text}`"
                :disabled="pendingKey === `${t.noteUid}:${t.lineNo}`"
                @click="onListToggle(t)"
              >
                <Circle :size="18" aria-hidden="true" />
              </button>
              <button type="button" class="tv-text" @click="openNote(t)">
                <span class="tv-task-text">{{ t.text }}</span>
                <span class="tv-note">{{ t.noteTitle || '（无标题）' }}</span>
              </button>
            </li>
          </ul>
        </section>
        <section v-if="doneItems.length > 0" class="tv-group" aria-label="已完成">
          <h2>已完成（{{ doneItems.length }}）</h2>
          <ul class="tv-list">
            <li v-for="t in doneItems" :key="`${t.noteUid}:${t.lineNo}:${t.anchorHash}`">
              <button
                type="button"
                class="tv-check done"
                :aria-label="`标记未完成：${t.text}`"
                :disabled="pendingKey === `${t.noteUid}:${t.lineNo}`"
                @click="onListToggle(t)"
              >
                <Check :size="18" aria-hidden="true" />
              </button>
              <button type="button" class="tv-text done" @click="openNote(t)">
                <span class="tv-task-text">{{ t.text }}</span>
                <span class="tv-note">{{ t.noteTitle || '（无标题）' }}</span>
              </button>
            </li>
          </ul>
        </section>
        <div class="tv-more">
          <button v-if="cursor !== null" type="button" :disabled="loadingMore" @click="loadList(false)">
            {{ loadingMore ? '加载中…' : '加载更多' }}
          </button>
        </div>
      </template>

      <!--
        4.10 空状态：**只要一句说明**。

        【第二十三轮】此处原有的蓝色「去写笔记」按钮已删除，理由两条：
          ① 主操作在一个视图里只应有一处（4.1 第 5 条）—— 新建笔记的常驻
             入口是**中间栏顶部那枚「+」**，这里再放一枚就是同一个动作的
             第二处，且它只在"一篇任务都没有"时出现，用户会以为那是
             "任务视图专属的新建"（建出来才知道不是）；
          ② 它把空态从"一句提示"变成"一个表单页的入口"，视觉重心被按钮
             抢走，提示本身反而没人看。
        行业口径（Notion / Linear / Todoist 的空列表）：只给一句"这里会显示
        什么 + 怎么产生第一条"，不放主操作按钮。
      -->
      <div v-else class="tv-empty">
        <p>还没有在笔记中创建任务，在笔记里写 <code>- [ ]</code> 即可创建</p>
      </div>
    </template>

    <!-- ── 看板模式 ─────────────────────────────────────────────────── -->
    <template v-else-if="mode === 'kanban'">
      <p v-if="kanbanError" class="tv-error" role="alert">{{ kanbanError }}</p>
      <p v-if="kanbanLoading" class="tv-loading">加载中…</p>
      <template v-else-if="kanban">
        <!--
          两条截断提示**互不替代**、可能同时出现（6.5 明文）：
          ① 分组截断 —— N 只含"因分组过多"，取服务端 `hiddenTasks`；
          ② 行数截断 —— 500 行由**前端**做，`hiddenTasks` 不覆盖这一层（6.5）。
        -->
        <p v-if="kanban.truncated" class="tv-banner" role="status">
          分组过多，仅显示任务最多的 50 组。另有 {{ kanban.hiddenTasks }} 条任务因分组过多未显示，请用文件夹 / 标签收窄筛选。
        </p>
        <p v-if="totalTaskRows > KANBAN_MAX_ROWS" class="tv-banner" role="status">
          当前视图仅显示前 {{ KANBAN_MAX_ROWS }} 条任务，请用文件夹 / 标签收窄筛选。
        </p>
        <!-- 与列表档同一条口径：只给说明，不放主操作按钮（见上方注释）。 -->
        <div v-if="columns.length === 0" class="tv-empty">
          <p>还没有在笔记中创建任务，在笔记里写 <code>- [ ]</code> 即可创建</p>
        </div>
        <!--
          【第六十八轮】只有一列且那列是「未分类」时，说明**为什么**只有一列。
          这不是布局出错：看板列 = 分组属性（默认是笔记的标签），所有任务都来自
          没有标签的笔记时，按定义就只有一列 —— Notion 的 board 视图在分组属性
          为空时同样只给一个 "No value" 列。不解释的话，用户看到的就是一根窄柱，
          只能归因为"布局坏了"。
        -->
        <p v-if="singleUntagged" class="tv-banner tv-banner-soft" role="note">
          当前所有任务都来自<strong>没有标签</strong>的笔记，因此只有「未分类」一列。
          给笔记打上标签后，这里会按标签分列（列内仍按未完成 / 已完成分区）。
        </p>
        <div v-if="columns.length > 0" class="tv-board">
          <section
            v-for="col in columns"
            :key="col.key ?? '__none__'"
            class="tv-col"
          >
            <h2>
              <span v-if="col.color" class="tv-dot" :style="{ background: col.color }" aria-hidden="true" />
              {{ col.label }}
              <span class="tv-count">{{ col.tasks.length }}</span>
            </h2>
            <!-- 放置区：未完成（上）。拖拽到这里 = 恢复未完成。 -->
            <div
              class="tv-zone"
              data-status="0"
              :class="{ over: overStatus === 0 && dragging?.task.status === 1 }"
              role="region"
              aria-label="未完成"
            >
              <p v-if="openOf(col).length === 0" class="tv-zone-hint">未完成</p>
              <ul v-else class="tv-col-list">
                <li
                  v-for="t in openOf(col)"
                  :key="`${t.noteUid}:${t.lineNo}:${t.anchorHash}`"
                  class="tv-card"
                >
                  <button
                    type="button"
                    class="tv-grip"
                    title="拖动以切换完成状态"
                    aria-label="拖动把手"
                    @pointerdown="onHandleDown($event, t)"
                  >
                    <GripVertical :size="14" aria-hidden="true" />
                  </button>
                  <button type="button" class="tv-card-text" @click="openNote(t)">{{ t.text }}</button>
                  <span class="tv-card-note">{{ t.noteTitle || '（无标题）' }}</span>
                  <button
                    type="button"
                    class="tv-card-act"
                    title="标记为完成"
                    :aria-label="`标记为完成：${t.text}`"
                    @click="onCardToggle(t)"
                  >
                    <Circle :size="14" aria-hidden="true" />
                  </button>
                </li>
              </ul>
            </div>
            <!-- 放置区：已完成（下）。拖拽到这里 = 标记完成。 -->
            <div
              class="tv-zone tv-zone-done"
              data-status="1"
              :class="{ over: overStatus === 1 && dragging?.task.status === 0 }"
              role="region"
              aria-label="已完成"
            >
              <p v-if="doneOf(col).length === 0" class="tv-zone-hint">已完成</p>
              <ul v-else class="tv-col-list">
                <li
                  v-for="t in doneOf(col)"
                  :key="`${t.noteUid}:${t.lineNo}:${t.anchorHash}`"
                  class="tv-card done"
                >
                  <button
                    type="button"
                    class="tv-grip"
                    title="拖动以切换完成状态"
                    aria-label="拖动把手"
                    @pointerdown="onHandleDown($event, t)"
                  >
                    <GripVertical :size="14" aria-hidden="true" />
                  </button>
                  <button type="button" class="tv-card-text" @click="openNote(t)">{{ t.text }}</button>
                  <span class="tv-card-note">{{ t.noteTitle || '（无标题）' }}</span>
                  <button
                    type="button"
                    class="tv-card-act"
                    title="标记为未完成"
                    :aria-label="`标记为未完成：${t.text}`"
                    @click="onCardToggle(t)"
                  >
                    <Check :size="14" aria-hidden="true" />
                  </button>
                </li>
              </ul>
            </div>
          </section>
        </div>
      </template>
    </template>

    <!-- 日历模式（4.3.1：移动端第三个标签；桌面端另有 /calendar 独立入口）。 -->
    <CalendarView v-else-if="mode === 'calendar'" embedded />

    <!-- 拖拽跟随层：pointer-events: none，让 elementFromPoint 穿透到放置区。 -->
    <div
      v-if="dragging"
      class="tv-drag-ghost"
      :style="{ left: dragging.x + 'px', top: dragging.y + 'px' }"
      aria-hidden="true"
    >
      {{ dragging.task.text }}
    </div>
  </main>
</template>

<style scoped>
.tasks {
  display: flex;
  flex-direction: column;
  min-height: 0;
  height: 100%;
  overflow: hidden;
}

.tv-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 12px 16px;
  border-bottom: 1px solid var(--c-border);
  flex-wrap: wrap;
}

/*
 * 【第二十五轮】视图标题（顶部三个模式标签删除后新增）。
 *
 * 与其他第三栏视图（标签管理 / 模板管理 / 附件管理 / 导入导出的 h1）同规格：
 * 18px、常规字重。它回答"这是任务还是看板"——侧边栏高亮回答"我在哪个入口"，
 * 两条信息在切换频次上不同（后者只在导航时变），都保留，不互相替代。
 */
.tv-title {
  margin: 0;
  font-size: var(--fs-18);
  font-weight: 600;
  color: var(--c-text);
}

/* 标题下的副标题：说明「任务」与「看板」是同一批数据的两种视图（第六十八轮）。 */
.tv-head-main {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}
.tv-sub {
  margin: 0;
  font-size: var(--fs-12);
  line-height: 1.5;
  color: var(--c-muted);
}
.tv-sub code {
  padding: 0 3px;
  border-radius: var(--radius-sm);
  background: var(--c-bg);
}

.tv-groupby {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: var(--fs-14);
  color: var(--c-muted);
}
/*
 * 外观全部交给全局 `.field-select`（`tokens.css`）：`appearance: none` 去掉
 * 系统下拉的突起灰按钮与**聚焦内框线**（Windows/Blink 在未 none 时沿控件
 * 内缘画 outline，而 `outline-offset` 对替换元素不生效），chevron 用两道
 * 45° 渐变自绘、颜色取 `--c-muted` 随主题走，focus 环用 box-shadow。
 *
 * 这里只改一处语义：`.field-select` 默认 `display:block; width:100%`（为表单
 * 列设计），而它出现在标题行里，必须回到内容宽度，否则会把"分组依据"标签
 * 挤到左边、自己吃掉整个标题行右侧。
 */
.tv-groupby select {
  width: auto;
}

.tv-filter {
  display: flex;
  gap: 4px;
  padding: 8px 16px;
  border-bottom: 1px solid var(--c-border);
}
.tv-filter button {
  min-height: var(--tap-min);
  padding: 0 10px;
  border: 1px solid var(--c-border);
  border-radius: 999px;
  background: var(--c-surface);
  color: var(--c-muted);
  font-size: var(--fs-14);
  cursor: pointer;
}
.tv-filter button.on {
  color: var(--c-accent);
  border-color: var(--c-accent);
  background: var(--c-selected-soft);
}

.tv-error {
  margin: 8px 16px;
  color: var(--c-danger);
  font-size: var(--fs-14);
}
.tv-loading {
  margin: 8px 16px;
  color: var(--c-muted);
  font-size: var(--fs-14);
}
.tv-banner {
  margin: 8px 16px;
  padding: 8px 12px;
  border: 1px solid var(--c-warning);
  border-radius: var(--radius-sm);
  background: var(--c-surface);
  color: var(--c-text);
  font-size: var(--fs-14);
}

/*
 * 「说明」型横幅（第六十八轮）：解释"为什么只有一列"。
 *
 * 用中性描边而不是警告色 —— 它不是错误，也不是"数据被截断"那种需要用户处置的
 * 状态。把说明画成警告，用户会去排查一个并不存在的问题。
 */
.tv-banner-soft {
  border-color: var(--c-border);
  color: var(--c-muted);
}

.tv-group {
  padding: 8px 16px 0;
}
.tv-group h2 {
  margin: 8px 0;
  font-size: var(--fs-14);
  font-weight: 600;
  color: var(--c-muted);
}
.tv-list {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
}
.tv-list li {
  display: flex;
  align-items: flex-start;
  gap: 8px;
  border-radius: var(--radius-sm);
}
.tv-list li:hover {
  background: var(--c-hover);
}
.tv-check {
  flex: 0 0 auto;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: var(--tap-min);
  height: var(--tap-min);
  border: 0;
  border-radius: 50%;
  background: transparent;
  color: var(--c-muted);
  cursor: pointer;
}
.tv-check:hover {
  color: var(--c-accent);
}
.tv-check.done {
  color: var(--c-success);
}
.tv-check:disabled {
  opacity: 0.5;
  cursor: default;
}
.tv-text {
  flex: 1 1 auto;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
  align-items: flex-start;
  padding: 6px 8px 6px 0;
  border: 0;
  background: transparent;
  text-align: left;
  cursor: pointer;
  font-size: var(--fs-14);
  color: var(--c-text);
}
.tv-text.done .tv-task-text {
  text-decoration: line-through;
  color: var(--c-muted);
}
.tv-task-text {
  word-break: break-word;
}
.tv-note {
  font-size: var(--fs-12);
  color: var(--c-muted);
}

.tv-more {
  padding: 12px 16px;
}
.tv-more button {
  min-height: var(--tap-min);
  padding: 0 14px;
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
  background: var(--c-surface);
  color: var(--c-text);
  cursor: pointer;
}

.tv-empty {
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 12px;
  flex: 1 1 auto;
  padding: 48px 16px;
  color: var(--c-muted);
  font-size: var(--fs-14);
}
.tv-empty code {
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  background: var(--c-surface-2);
  border-radius: var(--radius-xs);
  padding: 1px 5px;
}
/*
 * 【第二十三轮】`.tv-primary` 随空态里的蓝色「去写笔记」按钮一并删除 —— 全库
 * 再无引用，留着就是一条死规则（下次有人照抄它，空态的按钮又回来了）。
 */

/* ── 看板 ─────────────────────────────────────────────────────────── */
.tv-board {
  flex: 1 1 auto;
  min-height: 0;
  display: flex;
  gap: 12px;
  overflow-x: auto;
  padding: 12px 16px;
  align-items: flex-start;
}
/*
 * 【第六十八轮 · 布局真缺陷】列宽原来是 `flex: 0 0 260px`（**固定 260px、不参与
 * 分配**）。只有一组（绝大多数库都没给笔记打标签 ⇒ 全部落在「未分类」）时，
 * 屏幕上就是一根 260px 的窄柱贴着左边，右侧一片空白 —— 用户原话："只使用了一个
 * 窄列，右侧大片区域空白"。
 *
 * 改成 `flex: 1 1 260px`：260 变成**最小舒适宽度**而不是固定宽度。一列时铺满、
 * 两列时各占一半、四列以上仍从 260 起按比例分，超宽再横向滚动（Trello / Notion
 * 看板同款行为）。`min-width` 守住 240：再窄卡片里的标题会一行只剩两三个字。
 */
.tv-col {
  flex: 1 1 260px;
  min-width: 240px;
  display: flex;
  flex-direction: column;
  gap: 8px;
  max-height: 100%;
}
.tv-col h2 {
  display: flex;
  align-items: center;
  gap: 6px;
  margin: 0;
  font-size: var(--fs-14);
  font-weight: 600;
  color: var(--c-text);
}
.tv-count {
  margin-left: auto;
  color: var(--c-muted);
  font-weight: 400;
}
.tv-dot {
  width: 10px;
  height: 10px;
  border-radius: 50%;
  flex: 0 0 auto;
}

/* 放置区：列内的状态分区（5.7.2 拖拽的目标）。 */
.tv-zone {
  display: flex;
  flex-direction: column;
  gap: 6px;
  min-height: 48px;
  padding: 8px;
  border: 1px dashed transparent;
  border-radius: var(--radius-md);
  background: var(--c-surface-2);
  overflow-y: auto;
  min-height: 0;
}
.tv-zone.over {
  border-color: var(--c-accent);
  background: var(--c-selected-soft);
}
.tv-zone-done {
  background: var(--c-bg);
}
.tv-zone-hint {
  margin: 0;
  padding: 4px 2px;
  font-size: var(--fs-12);
  color: var(--c-muted);
}
.tv-col-list {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.tv-card {
  position: relative;
  display: grid;
  grid-template-columns: 20px 1fr auto;
  align-items: center;
  gap: 4px;
  padding: 8px 8px 8px 4px;
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
  background: var(--c-surface);
  /* 4.3.6：卡片本体允许浏览器正常横向滚动看板；拖拽只由把手发起。 */
  touch-action: auto;
}
.tv-card.done .tv-card-text {
  text-decoration: line-through;
  color: var(--c-muted);
}
.tv-card-text {
  border: 0;
  background: transparent;
  padding: 0;
  text-align: left;
  font-size: var(--fs-14);
  color: var(--c-text);
  cursor: pointer;
  word-break: break-word;
}
.tv-card-note {
  grid-column: 2;
  font-size: var(--fs-12);
  color: var(--c-muted);
}
.tv-grip {
  grid-row: 1 / span 2;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: var(--tap-min);
  height: var(--tap-min);
  border: 0;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--c-muted);
  cursor: grab;
  /* 4.3.6：拖拽把手必须 touch-action: none，否则触屏会被滚动手势抢走。 */
  touch-action: none;
}
.tv-grip:hover {
  color: var(--c-accent);
  background: var(--c-hover);
}
.tv-card-act {
  grid-row: 1 / span 2;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: var(--tap-min);
  height: var(--tap-min);
  border: 0;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--c-muted);
  cursor: pointer;
}
.tv-card-act:hover {
  color: var(--c-accent);
  background: var(--c-hover);
}

.tv-drag-ghost {
  position: fixed;
  z-index: 1100;
  max-width: 240px;
  padding: 6px 10px;
  transform: translate(-50%, -120%);
  border: 1px solid var(--c-accent);
  border-radius: var(--radius-sm);
  background: var(--c-surface);
  box-shadow: var(--shadow-2, 0 8px 24px rgba(0, 0, 0, 0.18));
  color: var(--c-text);
  font-size: var(--fs-14);
  pointer-events: none;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

@media (prefers-reduced-motion: reduce) {
  .tv-zone {
    transition: none;
  }
}
</style>
