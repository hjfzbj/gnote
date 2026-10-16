<script setup lang="ts">
// 4.4.1 三栏布局 + 4.2 响应式断点 + 4.4.4 响应式侧边栏。
//
// 【方案书第 15 章审查补录】4.4.1 / 4.2 / 4.4.4 三节此前**未被 15.4 任何子阶段
// 认领**（M3.1 的范围只写了 4.11 / 5.1 / 13 章 / 12 章 / 11.1），导致桌面端
// "左 240 / 中 320 / 右自适应"的结构无处落地 —— 列表页与编辑器页各自全屏，
// 断点表与侧边栏形态也失去载体。现一并补入 **M3.1（第 1 批）**：布局骨架是
// 其余所有页面的地基，与路由守卫同理。
//
// 本组件是**唯一的布局容器**，三栏语义严格按 4.4.1：
//
//   · 左侧栏 240px（可折叠为 56px 图标条）—— 快速访问 / 文件夹树 / 标签 / 底部；
//   · 中间栏 320px（可调范围 280–420px）—— 笔记列表，**常驻**；
//   · 右侧主区域 —— **视图容器**：同一时刻只承载一个视图，互斥切换。
//
// 断点（4.2，唯一口径，与 4.4.2.3 的分屏 ≥ 1440px 不冲突）：
//
//   · > 1080px（Desktop）：三栏，侧边栏常驻（可折叠）；
//   · 840–1080px（Tablet Landscape）：双栏（列表 + 编辑器），侧边栏**可固定或
//     折叠**，用户选择存 localStorage；
//   · 600–840px（Tablet Portrait）与 < 600px（Phone）：单列，侧边栏为**抽屉**
//     （覆盖内容区 + 半透明遮罩）。
//
// 中间栏与右侧的"单列二选一"由路由决定（4.2：编辑 / 预览二选一，不分屏）：
// 打开某篇笔记时显示编辑器，否则显示列表。

import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import NoteListView from '../views/NoteListView.vue'
import SidebarNav from './SidebarNav.vue'
import { api, ApiRequestError } from '../api/client'
import { pushToast } from '../ui/toast'
import { ListFilter } from '@shared/types'

/** 5.16：纯本地 UI 状态，不进 preferences 白名单。 */
const LS_COLLAPSED = 'ui:sidebar-collapsed'
/** 4.4.4：Tablet Landscape 的"固定 / 折叠"选择，仅该断点生效。 */
const LS_PINNED = 'ui:sidebar-pinned'

// `settings` 是 4.4.1 ④ 的底部固定项，页面本身随 M3.8（第 5 批）落地。
type NavKey =
  | 'today' | 'inbox' | 'all' | 'favorite' | 'archived' | 'trash'
  | 'tasks' | 'kanban' | 'calendar' | 'graph'
  | 'settings'

const route = useRoute()
const router = useRouter()

const collapsed = ref(false)
const pinned = ref(false)
const drawerOpen = ref(false)
const listRef = ref<InstanceType<typeof NoteListView> | null>(null)

/** 右侧视图容器当前是否承载编辑器（决定窄屏显示哪一栏）。 */
const editorOpen = computed(() => route.path.startsWith('/note/'))

// 4.4.2.1：编辑器标题栏面包屑的段跳转 → 收窄中间栏列表。
//
// 编辑器和列表是**兄弟节点**（同在 AppShell 下），编辑器拿不到列表的实例引用。
// 用一次自定义事件通知外壳转发，比把列表实例提升到全局状态轻，也不留长期引用。
function onOpenFolder(ev: Event): void {
  const id = (ev as CustomEvent<{ id: number }>).detail?.id
  if (typeof id !== 'number') return
  listRef.value?.setScope({ folderId: id, tagId: null })
}

onMounted(() => {
  window.addEventListener('gnote:open-folder', onOpenFolder)
  window.addEventListener('gnote:open-sidebar', onOpenSidebar)
  window.addEventListener('keydown', onKeydown)
  collapsed.value = localStorage.getItem(LS_COLLAPSED) === '1'
  pinned.value = localStorage.getItem(LS_PINNED) === '1'
})

watch(collapsed, (v) => localStorage.setItem(LS_COLLAPSED, v ? '1' : '0'))
watch(pinned, (v) => localStorage.setItem(LS_PINNED, v ? '1' : '0'))

function toggleCollapsed(): void {
  collapsed.value = !collapsed.value
}

function closeDrawer(): void {
  drawerOpen.value = false
}

/**
 * 【响应式修正】窄屏（≤ 1080px）时左栏是**抽屉**，而抽屉此前**没有任何打开入口**
 * —— `drawerOpen` 只有 `closeDrawer()` 一处写入，从未被置为 true，于是 1080px
 * 以下侧边栏永远不可达：文件夹、标签、六个快速访问项全部点不到，导航整体失效。
 * 这是"响应式做的不好"里最硬的一条 —— 形态做对了，入口没做。
 *
 * 入口放在**两个视图各自的标题栏**里（汉堡按钮，纯 CSS 控制显隐），而不是在
 * 外壳里挂一个 absolute 悬浮按钮：
 *
 *   · 悬浮按钮要盖住内容，还得给两个视图各配一段 `:deep()` 避让 padding，
 *     外壳与视图的样式会就此耦在一起；
 *   · 按钮进 flex 流之后，布局由容器决定，不可能错位，也不需要协调 z-index。
 *
 * 视图拿到的是"自己被点了"，外壳拿不到视图的引用（与 `gnote:open-folder`
 * 同一条既有惯例），故仍用一次自定义事件转发。
 */
function onOpenSidebar(): void {
  drawerOpen.value = true
}

/**
 * 4.12：抽屉带遮罩即模态，**必须能用 Esc 关闭**。
 *
 * 抽屉打开时它盖在内容上，只留"点遮罩"一条退路会让键盘用户困在里面；
 * Esc 是模态的通用退路（4.12 把 Esc 列为对话框的必备交互）。
 */
function onKeydown(e: KeyboardEvent): void {
  if (e.key === 'Escape' && drawerOpen.value) {
    drawerOpen.value = false
  }
}

/**
 * 4.4.1：左栏选中文件夹 / 标签 → 收窄中间栏列表。
 *
 * 与"快速访问"的筛选 chip 是**两条不同的轴**：chip 是状态（全部 / 收藏 /
 * 置顶 / 归档），文件夹与标签是归属。二者叠加生效，故这里不重置 chip。
 */
async function onSelectFolder(id: number | null, _name: string): Promise<void> {
  closeDrawer()
  listRef.value?.setScope({ folderId: id, tagId: null })
}

async function onSelectTag(id: number | null, _name: string): Promise<void> {
  closeDrawer()
  listRef.value?.setScope({ folderId: null, tagId: id })
}

/**
 * 左栏导航。
 *
 * 已落地的项直接生效；**尚未落地的项给出明确去向**（toast 说明批次），
 * 不做"点了没反应"的假入口 —— 静默无响应会被当成 bug 而不是"未实现"。
 */
async function onNavigate(key: NavKey): Promise<void> {
  closeDrawer()
  switch (key) {
    case 'all':
      listRef.value?.setFilter(ListFilter.ALL)
      return
    case 'favorite':
      listRef.value?.setFilter(ListFilter.FAVORITE)
      return
    case 'archived':
      listRef.value?.setFilter(ListFilter.ARCHIVED)
      return
    case 'today': {
      // 5.15.4：今日笔记走"取今日 / 不存在则创建"的幂等端点。
      //
      // 端点是 **`/api/daily-notes/today`**（6.3 与 4.10 两处明文），
      // 它**不在 `/api/notes` 组下** —— `daily` 是与 `notes` 平级的独立
      // 路由组（`r.Group("/api")` 下各自挂 `/daily-notes` 与 `/notes`）。
      // 写成 `/api/notes/daily-notes/today` 会落到 404，"今日笔记"入口
      // 点了只有一句失败 Toast，从外部看像是"功能没做"而不是"路径写错"。
      try {
        const r = await api.post<{ uid: string }>('/api/daily-notes/today')
        if (r?.uid) void router.push({ path: `/note/${r.uid}` })
      } catch (e) {
        pushToast(e instanceof ApiRequestError ? e.message || '打开今日笔记失败' : '打开今日笔记失败', 'error')
      }
      return
    }
    default:
      pushToast(`${labelOf(key)}随第 5 批（M3.7 / M3.8）的视图页落地`, 'info')
  }
}

function labelOf(key: NavKey): string {
  const map: Record<string, string> = {
    inbox: '收件箱',
    trash: '回收站',
    tasks: '任务视图',
    kanban: '看板视图',
    calendar: '日历视图',
    settings: '设置页',
    graph: '图谱视图',
  }
  return map[key] ?? '该视图'
}

// 4.4.1：左栏点文件夹 → 收窄中间栏。事件来自 SidebarNav（跨组件、非父子关系）。
//
// **必须移除**：监听器挂在 window 上，不随组件卸载消失。AppShell 虽是根组件，
// 但热更新 / 路由重建时会重新挂载，重复注册会让一次点击触发多次 setScope
// （Esc 同理：不移除会挂出多份，关一次抽屉就取消多份）。
onBeforeUnmount(() => {
  window.removeEventListener('gnote:open-folder', onOpenFolder)
  window.removeEventListener('gnote:open-sidebar', onOpenSidebar)
  window.removeEventListener('keydown', onKeydown)
})
</script>

<template>
  <div
    class="shell"
    :class="{
      'shell-collapsed': collapsed,
      'shell-pinned': pinned,
      'shell-drawer': drawerOpen,
      'shell-editor': editorOpen,
    }"
  >
    <!-- 4.4.4：抽屉打开时的遮罩（Tablet Portrait / Phone 必带）。 -->
    <div v-if="drawerOpen" class="shell-mask" @click="closeDrawer" />

    <!--
      4.4.4 / 4.2：左栏。桌面端是三栏之首（240px，可折叠为 56px 图标条），
      ≤ 1080px 变成抽屉（见下方媒体查询）。

      【布局修正】折叠按钮**在 SidebarNav 自己的标题行里**，不在外壳里。
      此前它 `position: absolute` 挂在侧边栏外（right:-1px + translateX(100%)），
      于是按钮与侧边栏之间凭空多出 17px 空白，按钮本身则悬在中间列上方、
      遮住列表左侧 19px 的内容 —— 用户看到的就是"按钮和侧边栏之间有段空白"
      与"第二列内容左边贴边"。绝对定位悬挂在相邻列上方的做法，视觉上会让人
      以为那 19px 属于中间列，从而把内边距被遮挡误判成"没有内边距"。
      按钮进导航自身的 flex 行之后，位置由容器决定，不再可能偏移或遮挡。
    -->
    <aside class="shell-side" :aria-label="'侧边栏'">
      <SidebarNav
        :collapsed="collapsed"
        :pinned="pinned"
        @navigate="onNavigate"
        @select-folder="onSelectFolder"
        @select-tag="onSelectTag"
        @toggle-collapse="toggleCollapsed"
      />
    </aside>

    <!-- 4.4.1 中间栏：笔记列表常驻（不受路由影响）。 -->
    <div class="shell-mid">
      <NoteListView ref="listRef" />
    </div>

    <!--
      4.4.1 右侧主区域：**视图容器**。
      当前只有"编辑器 / 空态"两个取值；任务 / 看板 / 日历 / 图谱四个视图随
      第 5 批（M3.7）接入同一容器（届时按 4.4.1 实现"切换时编辑器保持挂载
      不销毁"）。容器语义在此先立住，避免每个视图各起一个全屏页。
    -->
    <div class="shell-main">
      <!--
        4.4.4 验收 C① / 4.4.1：右侧主区域是**互斥的视图容器**，
        **切换视图时编辑器保持挂载不销毁**（草稿、滚动位置、光标位置全部保留）。

        【第 15 章第二轮审查补录 · M3.1 第 1 批】第一轮只建了容器的"两态切换"
        （编辑器 / 空态），没有建"保持挂载"这条机制。当前容器里只有编辑器一个
        真视图，还看不出差别；等第 5 批把任务 / 看板 / 日历 / 图谱接进来，
        没有 KeepAlive 就会变成"切一次视图，草稿和光标全丢"—— 而那正是
        4.4.1 那条"切换时的行为"列要防的事。故机制随骨架一起落地。

        为什么用 `<KeepAlive>` 而不是自己缓存实例：缓存 CM6 实例要处理
        `destroy()` 时机、DOM 重挂、选区恢复三件事，且一旦自己实现就与
        Vue 的组件生命周期脱钩（onBeforeUnmount 里的 flush 会失效）。

        `:max="2"`：容器同一时刻只显示一个视图，缓存 2 个足够覆盖
        "当前 + 上一个"（来回切换是最高频路径），再多只占内存。
      -->
      <router-view v-slot="{ Component }">
        <KeepAlive :max="2">
          <component :is="Component" />
        </KeepAlive>
      </router-view>
    </div>
  </div>
</template>

<style scoped>
.shell {
  position: relative;
  display: flex;
  height: 100%;
  min-height: 0;
  overflow: hidden;
}

/* ── 4.4.1 Desktop（> 1080px）：三栏 ───────────────────────────────── */
.shell-side {
  position: relative;
  flex: 0 0 240px;
  min-width: 0;
  display: flex;
  transition: flex-basis 0.15s ease;
}
.shell-collapsed .shell-side {
  flex-basis: 56px;
}
.shell-mid {
  flex: 0 0 320px;
  min-width: 0;
  border-right: 1px solid var(--c-border);
  display: flex;
  min-height: 0;
}
.shell-main {
  flex: 1 1 auto;
  min-width: 0;
  min-height: 0;
  display: flex;
}
.shell-mask {
  position: absolute;
  inset: 0;
  background: rgba(0, 0, 0, 0.35);
  z-index: calc(var(--z-drawer, 100) - 1);
}

/* ── 4.2 Tablet Landscape（840–1080px）：双栏，侧边栏可固定或折叠 ──── */
@media (max-width: 1080px) {
  .shell-side {
    position: absolute;
    left: 0;
    top: 0;
    bottom: 0;
    /*
     * 【响应式修正】抽屉**必须显式给宽度**。
     *
     * `position: absolute` 之后元素脱离 flex 流，`flex-basis: 240px` 对它不再
     * 起作用，宽度退化成 shrink-to-fit（内容宽）—— 抽屉宽度会随侧边栏里
     * "文件夹名 / 标签名"的长短变化，短名字时抽屉窄一条，长名字时又宽出来。
     * 抽屉是浮层（不是内容列），宽度必须由它自己定，故这里显式给出；
     * 手机上再用 86vw 兜住，否则 280px 的抽屉在 375px 屏上会顶到右边。
     */
    width: min(280px, 86vw);
    flex: 0 0 auto;
    z-index: var(--z-drawer, 100);
    transform: translateX(-100%);
    transition: transform 0.18s ease;
  }
  .shell-drawer .shell-side {
    transform: none;
    box-shadow: 0 0 24px rgba(0, 0, 0, 0.18);
  }
  /* 用户选择"固定"：抽屉变回占位栏，不覆盖内容区（宽度交回 flex）。 */
  .shell-pinned .shell-side {
    position: relative;
    width: auto;
    flex: 0 0 240px;
    transform: none;
    box-shadow: none;
  }
  .shell-pinned.shell-collapsed .shell-side {
    flex-basis: 56px;
  }
  /*
   * 4.4.1：中间栏可调范围 280–420px。
   * 桌面取 320（默认）；≤ 1080px 时右栏也要能读，取范围下限 280 给它让位，
   * 否则 900px 的窗口里中栏占掉三分之一，正文只剩 620px。
   */
  .shell-mid {
    flex-basis: 280px;
  }
}

/* ── 4.2 Tablet Portrait / Phone（≤ 840px）：单列，侧边栏恒为抽屉 ──── */
@media (max-width: 840px) {
  /* 4.4.4：Tablet Portrait 及以下**只有抽屉**，"固定"不再生效。 */
  .shell-pinned .shell-side {
    position: absolute;
    width: min(280px, 86vw);
    transform: translateX(-100%);
  }
  .shell-pinned.shell-drawer .shell-side {
    transform: none;
  }
  .shell-mid,
  .shell-main {
    display: none;
    flex: 1 1 auto;
    border-right: 0;
  }
  /* 编辑 / 预览二选一（4.2：840–1440px 不给分屏）。 */
  .shell-editor .shell-main {
    display: flex;
  }
  .shell:not(.shell-editor) .shell-mid {
    display: flex;
  }
}
</style>

<!--
  三栏的"视图根填满所在栏"规则**必须放在非 scoped 的全局块**里。

  原因是一次实测踩出来的坑：这些规则原本写在 `<style scoped>` 里，选择器
  `.shell-mid > .list` 编译后变成 `.shell-mid > .list[data-v-appshell]` ——
  作用域属性只加在**最后一个**复合选择器上。而 `.list` 是 NoteListView 的
  **根节点**，NoteListView 又是**多根组件**（ConfirmDialog / ContextMenu /
  PickerDialog 与 `<main class="list">` 并列）。Vue 只在子组件是**单根**时
  才把父组件的作用域属性继承到子根上；多根组件继承不到，于是这条规则
  **一条都匹配不上**，视图根按默认 shrink-to-fit 收缩（实测侧边栏 240px 的
  栏里 `.side` 只有 108px）。

  这不是"换个写法就行"的偶然，而是 scoped CSS 的能力边界：**跨组件边界的
  结构规则无法用 scoped 表达**。故这里用全局块，选择器靠 `.shell-side` /
  `.shell-mid` / `.shell-main` 三个只存在于本组件的类限定，不会外溢。
-->
<style>
/*
 * 视图根：填满所在栏，并**允许收缩到 min-content 以下**。
 *
 * `min-width: 0` 是重点：flex item 的自动最小尺寸是它的 min-content，不给 0
 * 时一旦正文里出现 min-content 很宽的内容（不分行的长行、宽表格、代码块、
 * 长 URL），item 就拒绝收缩，把所在栏撑破后被外壳的 `overflow: hidden` 裁掉
 * —— 用户看到的"一展开就右侧被屏幕截断"就是它。
 *
 * 只列**具体的视图根类名**，不用 `.shell-side > *` 这类通配：多根子组件里被
 * `v-if` 关掉的浮层会留下一个**空的占位元素**（`display:block`、内容宽 0），
 * 通配配上 flex-grow 会让它也参与分配，凭空分走一块宽度（实测 86px）。
 *
 * **新增视图时必须往这里加一行**（第 5 批的任务 / 看板 / 日历 / 图谱、
 * 第 6 批的设置页）—— 漏加的后果是该视图按 shrink-to-fit 收缩，表现是
 * "这一栏比该有的宽度窄一截"，且不随窗口变化，极易被误判成别的问题。
 */
.shell-side > .side,
.shell-mid > .list,
.shell-main > .list,
.shell-main > .editor {
  flex: 1 1 auto;
  min-width: 0;
}
</style>
