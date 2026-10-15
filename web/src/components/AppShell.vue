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
// 但热更新 / 路由重建时会重新挂载，重复注册会让一次点击触发多次 setScope。
onBeforeUnmount(() => {
  window.removeEventListener('gnote:open-folder', onOpenFolder)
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

    <aside class="shell-side" :aria-label="'侧边栏'">
      <SidebarNav
        :collapsed="collapsed"
        @navigate="onNavigate"
        @select-folder="onSelectFolder"
        @select-tag="onSelectTag"
      />
      <button
        class="shell-collapse"
        type="button"
        :aria-label="collapsed ? '展开侧边栏' : '折叠侧边栏'"
        :title="collapsed ? '展开侧边栏' : '折叠侧边栏'"
        @click="toggleCollapsed"
      >
        {{ collapsed ? '»' : '«' }}
      </button>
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
.shell-collapse {
  position: absolute;
  right: -1px;
  top: 8px;
  transform: translateX(100%);
  z-index: 2;
  border: 1px solid var(--c-border);
  border-left: 0;
  background: var(--c-surface);
  color: var(--c-muted);
  border-radius: 0 4px 4px 0;
  width: 18px;
  height: 28px;
  font-size: 12px;
  cursor: pointer;
  padding: 0;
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
    z-index: var(--z-drawer, 100);
    transform: translateX(-100%);
    box-shadow: 0 0 0 rgba(0, 0, 0, 0);
  }
  .shell-drawer .shell-side {
    transform: none;
    box-shadow: 0 0 24px rgba(0, 0, 0, 0.18);
  }
  /* 用户选择"固定"：抽屉变回占位栏，不覆盖内容区。 */
  .shell-pinned .shell-side {
    position: relative;
    transform: none;
    box-shadow: none;
  }
  .shell-pinned.shell-collapsed .shell-side {
    flex-basis: 56px;
  }
}

/* ── 4.2 Tablet Portrait / Phone（≤ 840px）：单列，侧边栏恒为抽屉 ──── */
@media (max-width: 840px) {
  /* 4.4.4：Tablet Portrait 及以下**只有抽屉**，"固定"不再生效。 */
  .shell-pinned .shell-side {
    position: absolute;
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
