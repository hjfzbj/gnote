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
import { PanelLeftOpen } from '@lucide/vue'
import NoteListView from '../views/NoteListView.vue'
import SidebarNav from './SidebarNav.vue'
import { api, ApiRequestError } from '../api/client'
import { pushToast } from '../ui/toast'
import { ListFilter } from '@shared/types'

/** 5.16：纯本地 UI 状态，不进 preferences 白名单。 */
const LS_COLLAPSED = 'ui:sidebar-collapsed'
/** 4.4.4：Tablet Landscape 的"固定 / 折叠"选择，仅该断点生效。 */
const LS_PINNED = 'ui:sidebar-pinned'
/**
 * 【M3 第 4 批 · UI 修复】**沉浸模式**（收起第一栏 + 第二栏，只留编辑区）。
 *
 * 命名必须避开 5.13 的 `focusMode`（编辑器内的专注模式，作用是隐藏工具栏与
 * 状态栏）：那是**编辑器内**的状态，这是**布局级**的状态，二者可同时开启。
 * 共用名字会让「按 Alt+Z 之后侧边栏为什么没收起来」变成无法回答的问题。
 *
 * 它与 `collapsed`（第一栏变 56px 图标条）是**两个独立的本地状态**，
 * 各自持久化，互不覆盖：用户可能长期保持"图标条"，但只在写长文时进沉浸模式，
 * 退出后应当回到图标条而不是回到 240px。
 */
const LS_ZEN = 'ui:zen-mode'

// `settings` 是 4.4.1 ④ 的底部固定项，页面本身随 M3.8（第 5 批）落地。
type NavKey =
  | 'today' | 'inbox' | 'all' | 'favorite' | 'pinned' | 'archived' | 'trash'
  | 'tasks' | 'kanban' | 'calendar' | 'graph'
  | 'settings'

const route = useRoute()
const router = useRouter()

const collapsed = ref(false)
const pinned = ref(false)
const drawerOpen = ref(false)
/** 沉浸模式：只显示编辑区。窄屏（≤ 1080px）不启用（那里本来就是单列）。 */
const zenMode = ref(false)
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
  zenMode.value = localStorage.getItem(LS_ZEN) === '1'
})

watch(collapsed, (v) => localStorage.setItem(LS_COLLAPSED, v ? '1' : '0'))
watch(pinned, (v) => localStorage.setItem(LS_PINNED, v ? '1' : '0'))
watch(zenMode, (v) => localStorage.setItem(LS_ZEN, v ? '1' : '0'))

function toggleCollapsed(): void {
  collapsed.value = !collapsed.value
}

/**
 * 沉浸模式的开关。
 *
 * 【M3 第 4 批 · UI 修复】进入时**不动 `collapsed`**（用户的图标条偏好要保留），
 * 退出时也不需要重建它 —— 两个状态各管一件事，合成一个布尔值就会出现
 * "从沉浸模式退出来，侧边栏从 56px 变回 240px"这种用户没要求的变化。
 *
 * 只在**编辑器打开**时才有意义：没有笔记在编辑时收起两栏，屏幕上是空的。
 * 故未打开笔记时点击给出明确说明 —— 静默无反应会被判成"按钮坏了"。
 */
function toggleZen(): void {
  if (!zenMode.value && !editorOpen.value) {
    pushToast('先打开一篇笔记，再进入沉浸模式', 'info')
    return
  }
  /*
   * 【M3 第 4 批 · 响应式 · 第四轮】进入沉浸模式**必须同时关掉抽屉**。
   *
   * 移动端走的是抽屉形态（`.shell-side` 为 `position: absolute`），沉浸模式的入口
   * 就在抽屉里。而沉浸模式把 `.shell-side` 设成 `display: none` —— 抽屉本体消失了，
   * 但 `drawerOpen` 仍是 true，于是 `.shell-mask`（`v-if="drawerOpen"`）**继续盖在
   * 屏幕上**：用户点完"沉浸模式"看到的是一层半透明黑，且此时侧边栏已经不可见、
   * 无从再点一次关掉它，只能盲点遮罩（遮罩的点击目标是"关抽屉"，但用户不知道
   * 自己正处在"抽屉已隐藏"的状态）。
   *
   * 桌面端抽屉恒为关闭态，这行是 no-op，不影响。
   */
  if (!zenMode.value) drawerOpen.value = false
  zenMode.value = !zenMode.value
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
async function onSelectFolder(id: number | null, name: string): Promise<void> {
  closeDrawer()
  // 【M3 第 4 批 · UI 修复】名字要往下传：中间栏顶部靠它显示"我在哪个文件夹"
  // 以及"新建"按钮的悬浮提示（后者要说明笔记会建在哪）。
  listRef.value?.setScope({ folderId: id, tagId: null, folderName: id === null ? '' : name })
}

/**
 * 【M3 第 4 批 · UI 修复】标签收窄也要传**完整名**。
 *
 * 层级标签的父节点可以是虚拟节点（`tags` 表里没有对应行、`id` 为 null），
 * 只传 id 的话虚拟节点点不动。名字走 `tagPrefix` 命中整棵子树（5.15.2）。
 */
async function onSelectTag(id: number | null, name: string): Promise<void> {
  closeDrawer()
  listRef.value?.setScope({ folderId: null, tagId: id, tagName: name })
}

/**
 * 左栏导航。
 *
 * 已落地的项直接生效；**尚未落地的项给出明确去向**（toast 说明批次），
 * 不做"点了没反应"的假入口 —— 静默无响应会被当成 bug 而不是"未实现"。
 */
/**
 * 4.14.4：桌面端三栏「宽度定死 + 折叠即平移」的位移量。
 *
 * 右主区（第三栏）的宽度在首次渲染后就**定死**为最大可见宽 `100vw - 24px`
 * （24px 是沉浸模式恢复竖条的宽度，即侧栏全部收起时的最小轨道）。折叠左栏 /
 * 中间栏**不再改变它的宽度**，只把它整体向左平移，让被折叠腾出的空间露出来。
 *
 *   rail    = 当前轨道宽（左栏宽 + 中间栏宽，沉浸模式为 24）
 *   shift   = rail - 24   ← 主区需要右移的量，使其左边缘正好落在 rail 上
 *
 * 平移量只走 `transform`（合成层，零重排）；内容列的居中补偿同理（见下方 CSS）。
 */
const railShiftPx = computed<string>(() => {
  // 沉浸模式：两栏一并收起，只有左缘 24px 竖条，主区无需位移。
  if (zenMode.value && editorOpen.value) return '0px'
  // 桌面端中间栏常驻 320px；左栏展开 240 / 折叠 56。
  return `${(collapsed.value ? 56 : 240) + 320 - 24}px`
})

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
    case 'pinned':
      /*
       * 【M3 第 4 批 · UI 修复】`filter=pinned` **只作为 API 契约保留**
       * （6.2 白名单不变、后端索引 idx_notes_pinned 仍有效），
       * **侧边栏不再提供该入口** —— 置顶是"排最前"的位置属性，与收藏（集合）
       * 分工不同；再给它一个"列出所有置顶"的入口等于把收藏复制一遍。
       * 保留此分支仅为契约完整，UI 无调用路径。
       */
      listRef.value?.setFilter(ListFilter.PINNED)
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
    :style="{ '--rail-shift': railShiftPx }"
    :class="{
      'shell-collapsed': collapsed,
      'shell-pinned': pinned,
      'shell-drawer': drawerOpen,
      'shell-editor': editorOpen,
      'shell-zen': zenMode && editorOpen,
    }"
  >
    <!-- 4.4.4：抽屉打开时的遮罩（Tablet Portrait / Phone 必带）。 -->
    <div v-if="drawerOpen" class="shell-mask" @click="closeDrawer" />

    <!--
      【M3 第 4 批 · UI 修复】沉浸模式的**恢复入口**：屏幕左边缘一条很窄的竖条。

      三条硬性要求：
        ① **必须常驻**：收起两栏后，如果没有这条，用户就只剩"再点一次同一个
           按钮"这一条退路，而那个按钮此刻已经被收进去了 —— 等于把自己锁死在
           沉浸模式里（这是自绘折叠最常见的致命缺陷）。
        ② **要窄**：它的作用是"存在"，不是"显示信息"。取 24px —— 足够鼠标命中
           （4.5 桌面端 36px 是**按钮**的最小尺寸，这条是**停靠带**，且它同时
           提供键盘可达的等价按钮，故不受该约束），又不明显挤占正文宽度。
        ③ **要能认出来**：带一条右侧分隔线与一个展开图标，鼠标悬停时底色变化，
           `aria-label` 与 `title` 都写"退出沉浸模式"，不能只放一根无标识的线。
    -->
    <button
      v-if="zenMode && editorOpen"
      class="shell-rail"
      type="button"
      aria-label="退出沉浸模式，恢复侧边栏与列表"
      title="退出沉浸模式（恢复侧边栏与列表）"
      @click="toggleZen"
    >
      <PanelLeftOpen :size="16" />
    </button>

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
        @toggle-zen="toggleZen"
        @expand="collapsed = false"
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
  /*
   * 【性能 · 固定画布】**三栏全展开时第三栏需要的左偏移量**。
   *
   *   rail(240 + 320) − 24（沉浸模式恢复条）= 536
   *
   * 桌面端的正文列宽 = 视口 − 560 = 盒子宽 − 536，**只随视口变化**，
   * 与折叠状态无关。折叠只改变 `--rail-shift`（第三栏平移量），正文列的
   * 布局宽度一次都不变 → 不重排、CM6 不重新测量。
   */
  --rail-shift-max: 536px;
  /*
   * 平移量本身的**基准值**：JS 的 computed 经 `:style` 内联覆盖它
   * （`--rail-shift: <px>`，模板根节点上）。这里给 0px 是让 CSS 侧有单一
   * 事实来源 —— 少了它，所有 `var(--rail-shift)` 都成了"引用一个任何地方
   * 都没定义的令牌"，只能靠 var() 兜底值蒙混（m35 R8 会直接判红）。
   */
  --rail-shift: 0px;
}

/* ============================================================================
 * 【M3 第 4 批 · 移动优先】断点体系从 **max-width（桌面优先）** 改为
 * **min-width（移动优先）**。
 *
 * 4.1 第 1 条明文要求移动优先，原实现却用 `max-width` 从桌面往下"降级"，
 * 那是桌面优先的写法，直接违反该条。两种写法的差别不只是方向：
 *
 *   · **max-width（桌面优先）**：基础样式是三栏，小屏要靠一堆
 *     `display:none` / `position:absolute` 去**撤销**已经生效的布局。
 *     每加一个断点都在"拆掉"上游的东西，规则互相打架，
 *     且小屏要下载并解析那些它永远用不上的桌面规则；
 *   · **min-width（移动优先）**：基础样式是**最小屏**的单列，断点只做
 *     **增强**。没有"撤销"，只有"添加"——规则单调叠加，不会互相抵消。
 *
 * 断点的**数值不变**（4.2 表格：840 / 1080），只是方向反过来：
 *   基础              → Phone / Phone Small（< 840px）  单列
 *   min-width: 840px  → Tablet Portrait 起              双栏
 *   min-width: 1080px → Desktop                        三栏
 *
 * 注意 840 与 1080 的**边界归属**也随之翻转：原来是 `max-width:840`（含 840），
 * 现在是 `min-width:840`（含 840）。4.2 表里 840 属于 Tablet Landscape 的下界、
 * 1080 属于 Desktop 的下界，正好与 min-width 的"含下界"一致 —— 断点语义没有
 * 错位，只是表达方式从"上限"换成"下限"。
 * ========================================================================== */

/* ── 基础（< 840px）：Phone / Phone Small —— 单列全屏，侧边栏抽屉 ────── */

/*
 * 【M3 第 4 批 · 性能】三栏各自 `contain: layout paint`：把重排 / 重绘锁在栏内，
 * 任一栏内部变化都不会扩散到兄弟栏，尤其不会波及含 CM6 的编辑区。
 * `contain` 是 CSS 原生能力，代价为零。
 */
.shell-side {
  /*
   * 抽屉形态：**必须显式给宽度**。
   *
   * `position: absolute` 之后元素脱离 flex 流，`flex-basis` 不再起作用，宽度
   * 会退化成 shrink-to-fit（内容宽）—— 抽屉宽度会随侧边栏里"文件夹名 / 标签名"
   * 的长短变化，短名字时窄一条、长名字时又宽出来。
   * 抽屉是浮层（不是内容列），宽度由它自己定；再用 86vw 兜住，
   * 否则 280px 的抽屉在 375px 屏上会顶到右边。
   */
  position: absolute;
  left: 0;
  top: 0;
  bottom: 0;
  width: min(280px, 86vw);
  flex: 0 0 auto;
  min-width: 0;
  display: flex;
  z-index: var(--z-drawer, 100);
  /* 进出只动 transform：纯合成层，不触发布局（4.14）。 */
  transform: translateX(-100%);
  transition: transform 0.18s ease;
  contain: layout paint;
}
.shell-drawer .shell-side {
  transform: none;
  box-shadow: 0 0 24px rgba(0, 0, 0, 0.18);
}

/*
 * 单列：列表与编辑器**二选一**（4.2：Phone / Tablet Portrait 都是"编辑 / 预览
 * 二选一"）。未打开笔记时显示列表，打开笔记后显示编辑器 —— 手机上没有空间
 * 同时放两列，强行并排会让两边都窄得没法用。
 */
.shell-mid,
.shell-main {
  display: none;
  flex: 1 1 auto;
  min-width: 0;
  min-height: 0;
  border-right: 0;
  contain: layout paint;
}
.shell-editor .shell-main {
  display: flex;
}
.shell:not(.shell-editor) .shell-mid {
  display: flex;
}

.shell-mask {
  position: absolute;
  inset: 0;
  background: rgba(0, 0, 0, 0.35);
  z-index: calc(var(--z-drawer, 100) - 1);
}

/*
 * 沉浸模式：收起第一栏与第二栏，只留编辑区。
 *
 * `display: none` 而不是 `width: 0`：后者会让两栏继续参与 flex 计算
 * （min-width 是内容宽，压不到 0），正文拿不到全部空间；`display:none`
 * 是彻底移出布局流。
 */
.shell-zen .shell-side,
.shell-zen .shell-mid {
  display: none;
}

/*
 * 左边缘的恢复条：24px 竖条，贴在窗口最左边（Fitts 定律里屏幕边缘命中成本最低）。
 * 悬停时底色变浅、图标转强调色 —— 没有反馈的话它就是一条静态分隔线。
 */
.shell-rail {
  flex: 0 0 24px;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 0;
  border: 0;
  border-right: 1px solid var(--c-border);
  background: var(--c-bg);
  color: var(--c-muted);
  cursor: pointer;
  transition: background var(--transition), color var(--transition);
}
.shell-rail:hover {
  background: var(--c-hover);
  color: var(--c-accent);
}

/*
 * ── ≥ 600px：Tablet Portrait —— **双栏（列表 + 编辑器）** ──────────────
 *
 * 【M3 第 4 批 · 响应式 · 第四轮】这一档此前**缺失**，是方案书 4.2 的实打实违例。
 *
 * 4.2 断点表写得明确：
 *   Phone          400–600px  → 单列全屏
 *   Tablet Portrait 600–840px → **双栏（列表 + 编辑器）**，侧边栏仍是抽屉
 *   Tablet Landscape 840–1080px → 双栏，侧边栏可固定
 * 而实现里"双栏"是跟着 `min-width: 840px` 一起给的 —— 于是 600–839px 这一整档
 * （iPad 竖屏 768px、iPad mini 744px、手机横屏 844×390 全部落在里面）被当成
 * 手机处理，只剩单列。用户拿到 iPad 竖屏看到的是"点开一篇笔记，列表就没了"，
 * 与 4.2 的 Tablet Portrait 行不符，也与 iPad 上 Apple Notes / Notion 的双栏不符。
 *
 * 侧边栏形态**不在这一档变**：4.2 与 4.4.4 都写明 Tablet Portrait 的侧边栏仍是
 * **抽屉**（"可固定"自 840px 起，见下一个断点块）。故这里只动两栏的显示与宽度。
 */
@media (min-width: 600px) {
  .shell-mid {
    display: flex;
    /*
     * 4.4.1 的中间栏可调范围是 280–420px，取**下限 280**：600px 是这一档的下界，
     * 中栏再宽正文就不到 320px（连工具栏的紧凑档都放不下）。到 1081px 的三栏
     * 才放宽到 320（见下方 Desktop 块）。
     */
    flex: 0 0 280px;
    border-right: 1px solid var(--c-border);
  }
  .shell-main {
    display: flex;
  }
}

/* ── ≥ 840px：Tablet Landscape —— 双栏 + 侧边栏可固定 ────────────────── */
@media (min-width: 840px) {
  /*
   * 双栏与 280px 中栏已由上面的 600px 断点给出（600–1080px 全程沿用 280，
   * 到 Desktop 才放宽到 320），**这里不再重复**。
   *
   * 本档只加 840px 特有的"侧边栏可固定"（4.4.4：840–1080px 侧边栏**可固定或
   * 折叠**，偏好存 localStorage）：抽屉变回占位栏，不覆盖内容区，宽度交回 flex。
   */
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
}

/*
 * ── ≥ 1081px：Desktop —— 三栏，侧边栏常驻 ───────────────────────────
 *
 * 【M3 第 4 批 · 审查修正】断点取 **1081** 而不是 1080。
 *
 * 4.2 断点表与 4.4.4 都写明：Tablet Landscape 是 **840–1080px**、Desktop 是
 * **> 1080px**。即 **1080 这一像素属于 Tablet Landscape**，不属 Desktop。
 * 而 `min-width` 含下界 —— 写 `min-width: 1080px` 会把 1080 划进桌面档，
 * 与表格冲突。
 *
 * 更直接的证据：编辑器里 `isDesktop` 的 JS 判定用的是
 * `matchMedia('(min-width: 1081px)')`。CSS 写 1080、JS 写 1081，二者在
 * 1080px 这一像素上给出**相反答案** —— 表现为面包屑与侧边栏形态不一致。
 * 统一到 1081（即 `> 1080px`）后两处口径吻合。
 */
@media (min-width: 1081px) {
  /* ==========================================================================
   * 【M3 第 4 批 · 性能 · 第九轮】**固定画布 + 纯平移**（原来只在 ≥1440 生效）
   *
   * 用户实测反馈：折叠第一栏时"第三栏整体变宽、然后重排重绘"。
   *
   * 原因很直接：1081–1439 这一档此前仍是**弹性布局** —— 折叠改的是
   * `flex-basis`（240 → 56），于是三栏全部重新分配宽度，第三栏（含 CM6 与
   * 预览区）的**布局宽度真的变了**。CM6 要重新测量每一行、正文要重新折行，
   * 长文下就是一次可感知的卡顿。
   *
   * 现在把 ≥1440 已有的那套做法下移到**整个桌面档**：三栏宽度在首屏按视口
   * **一次定死**，之后折叠 / 展开只改变 `transform`（合成层，零布局）。
   *
   *   ① 左栏：绝对定位，恒 240；折叠用 `clip-path` 裁成 56px 图标条
   *      （裁剪不影响布局，被裁区域不接收指针事件）；
   *   ② 中栏：绝对定位，恒 320；折叠 = `translateX(-184px)` 贴到图标条右侧；
   *   ③ 第三栏：宽度恒为 `100% - 24px`（视口宽 − 恢复条），折叠 = 整体平移
   *      `--rail-shift`，让左缘落在轨道（rail）右缘；
   *   ④ 正文列（`.body-main`）：宽度恒为「三栏全展开时的可见宽」即
   *      `100% - 536px`，折叠时**只做居中补偿平移**，宽度一次都不变；
   *      —— 这就是用户要的"第三栏移动到居中位置，但宽度不变"；
   *   ⑤ 右侧面板停靠区：贴住**可见区**右缘（`translateX(-shift)`），
   *      而不是宽盒子的右缘 —— 否则面板会被推到屏幕外（用户报的
   *      "折叠后信息面板再也不出现"）。
   *
   * 一句话：视口不变 ⇒ 折叠 / 面板开合全部只走合成层。
   * ========================================================================== */

  /* ① 左栏 */
  .shell-side {
    position: absolute;
    left: 0;
    top: 0;
    bottom: 0;
    width: 240px;
    flex: 0 0 240px;
    transform: none;
    transition: none;
    box-shadow: none;
  }
  .shell-collapsed .shell-side {
    clip-path: inset(0 184px 0 0);
  }
  /*
   * 折叠态可见性修复：clip-path 只裁渲染与命中测试，**不改变布局**，
   * 导航组件内部仍按 240px 排版 —— 图标居中在 x≈111，正好落在被裁掉的
   * 184px 里（表现为"图标不显示、折叠按钮也点不到"）。必须把导航根元素
   * 压到 56px，让它的居中计算按可见宽来。
   *
   * 只写 `width` 不够：`.side` 是 `flex: 1 1 auto`，width 只是 flex-basis，
   * 随后 grow 会把它拉回父级 240px。必须连 grow 一起关掉。
   */
  .shell-collapsed .shell-side :deep(.side) {
    width: 56px;
    flex: 0 0 56px;
  }
  .shell-zen .shell-side {
    transform: translateX(-100%);
    clip-path: none;
  }

  /* ② 中间栏 */
  .shell-mid {
    position: absolute;
    left: 240px;
    top: 0;
    bottom: 0;
    width: 320px;
    flex: 0 0 320px;
    transform: translateX(0);
  }
  .shell-collapsed .shell-mid {
    transform: translateX(-184px);
  }
  .shell-zen .shell-mid {
    transform: translateX(-100%);
  }

  /* ③ 第三栏：宽度定死，只平移。 */
  .shell-main {
    /*
     * `--note-base`：**三栏全展开时**分配给笔记内容的宽度 = 可见宽。
     * 100% 是盒子宽（视口 − 24），减 536 即 rail 全开时的偏移量。
     *
     * ⚠️ 里面含 `100%`，**只给"包含块就是 .shell-main"的元素用**（即 `.body-main`）。
     * 往下传一层（例如给 `.np-body`）时，百分比会在那一层的包含块上重新解析，
     * 凭空再减一次 536 —— 铺满态正文实测只有 504px（比窄栏 800 还窄），
     * 就是这条别名被下游复用造成的。见 ⑧ 处的说明。
     *
     * `--note-visible` 是 4.14.4 里的历史名字（"铺满"态按它收敛），指向同一个值，
     * **仅供语义对照，不要在更深层引用**。
     */
    --note-base: calc(100% - var(--rail-shift-max));
    --note-visible: var(--note-base);
    position: absolute;
    left: 24px;
    top: 0;
    bottom: 0;
    width: calc(100% - 24px);
    flex: none;
    transform: translateX(var(--rail-shift, 0px));
  }

  /*
   * ④ 正文列：宽度按视口定死（不随折叠变化），折叠时只做居中补偿。
   *
   * 补偿量推导：盒子左缘在 rail 上，正文列贴在盒子左边且恒宽 `base`
   * （= rail 全开时的可见宽）。折叠后可见区比 `base` 更宽，两侧各余
   * (536 − shift) / 2，故只需右移这么多就能居中：
   *   shift = 536（全展开）→ 0
   *   shift = 352（左栏折叠）→ 92
   *   shift = 0（沉浸）→ 268
   * 全程只改 transform，正文列的**布局宽度一次都不变**。
   */
  .shell-main:not(:has(.split-pane)) :deep(.body-main) {
    flex: 0 0 auto;
    width: var(--note-base);
    transform: translateX(calc((var(--rail-shift-max) - var(--rail-shift, 0px)) / 2));
  }

  /* ⑤ 面板停靠区贴可见区右缘：折叠只让它跟着平移，绝不掉出屏幕。 */
  .shell-main :deep(.panel-zone) {
    transform: translateX(calc(-1 * var(--rail-shift, 0px)));
  }

  /* ⑥ 有右对齐元素的条：把可用宽收回可见宽。 */
  .shell-main :deep(.titlebar),
  .shell-main :deep(.toolbar),
  .shell-main :deep(.statusbar) {
    padding-right: var(--rail-shift, 0px);
  }

  /* ⑦ 正文/预览列**不再单独补偿**：它们的容器 `.body-main` 已经整体居中了。 */
  .shell-main :deep(.cm-host),
  .shell-main :deep(.np-body.narrow) {
    transform: none;
  }

  /*
   * ⑧ 铺满态（全屏预览）：**不得再给内容列加宽度上限**。
   *
   * 可见宽由 `.body-main` 的 `width: var(--note-base)` 独占表达（它就是"分配
   * 给笔记区域的可见宽"），铺满态只需把内容列的 800px 上限摘掉。
   *
   * 【踩过的坑 · 必须记下来】这里原先写的是 `max-width: var(--note-visible)`，
   * 而 `--note-visible` 的值是 `calc(100% - 536px)` —— **自定义属性里的百分比
   * 是在"使用处"的包含块上解析的**，不是定义处。用在 `.body-main` 上时包含块是
   * `.shell-main`（1576 → 1040，正确）；同一个值用在 `.np-body` 上时包含块已经
   * 是 `.body-main`（1040 → 504），凭空再减一次 536 —— 实测铺满态正文只有
   * 504px，比窄栏的 800px 还窄。
   *
   * 结论：**百分比的派生宽度变量只能给它自己的那一层用**，往下传一层就会二次
   * 扣减。铺满在这里的正确表达就是"没有上限"。
   */
  .shell-main :deep(.np-body:not(.narrow)) { max-width: none; }

  /*
   * 分屏是**例外**：两栏按比例瓜分可见宽，容器必须跟着可见宽变化，
   * 故这里退回弹性布局。折叠时两个 CM6 / 预览都要重新测量一次 ——
   * 这是分屏固有的代价，不强行优化。
   */
  .shell-main:has(.split-pane) :deep(.body-main) {
    width: auto;
    flex: 1 1 auto;
    transform: none;
    padding-right: var(--rail-shift, 0px);
  }
  .shell-main:has(.split-pane) :deep(.cm-host),
  .shell-main:has(.split-pane) :deep(.np-body) {
    transform: none;
  }
  .shell-main:has(.split-pane) :deep(.np-body:not(.narrow)) {
    max-width: none;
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
