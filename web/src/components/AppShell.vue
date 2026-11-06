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
import { railShiftPx as railShiftState } from '../state/layout'
// 【第五十三轮】抽屉开合升成共享 ref：手机底栏的「菜单」键要能切换（见 state/drawer.ts）。
import { drawerOpen as shellDrawerOpen } from '../state/drawer'
import NoteListView from '../views/NoteListView.vue'
import SidebarNav from './SidebarNav.vue'
import SettingsDialog from './SettingsDialog.vue'
import QuickCaptureDialog from './QuickCaptureDialog.vue'
import TabBar from './TabBar.vue'
import { api, ApiRequestError } from '../api/client'
import { inboxFolderId } from '../state/inbox'
import { dailyNoteTarget } from '../state/daily'
import { bindingFor, matches } from '../composables/useKeybindings'
import { onEdgeSwipe } from '../composables/useGestures'
import { pushToast } from '../ui/toast'
import { ListFilter, type Template } from '@shared/types'
// 【第五十二轮】沉浸把手的图标换成**单个方向箭头**（行业标准，见把手那段注释）。
import { PanelLeftOpen } from '@lucide/vue'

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

/**
 * 【第十三轮】同步读 localStorage 布尔值。
 *
 * 折叠 / 置顶 / 沉浸三个偏好必须在 **setup 阶段**就恢复到位 —— 此前在
 * `onMounted` 里才读，首帧渲染用的是 `false` 初始值，mount 后 Vue 再把
 * 类名切到折叠态，CSS 过渡看见"从未折叠变成折叠"就播了 240ms 动画。
 * 用户在刷新 / resize 触发重新加载时看到的"莫名动画"就是这么来的。
 */
function readLS(key: string): boolean {
  try {
    return localStorage.getItem(key) === '1'
  } catch {
    return false
  }
}

// `settings` 是 4.4.1 ④ 的底部固定项：【第二十轮】起它打开**设置窗体**
// （SettingsDialog，模态），不再是 toast 占位。窗体由本组件持有开合状态 ——
// 它是 App 级界面（将来快捷键 / 工具栏都可能打开它），挂在布局容器上，
// 不挂在 SidebarNav 上（侧边栏在 ≤1080px 是抽屉，模态的 Teleport 虽然能
// 绕过包含块问题，但开合状态属于整个 shell 而不是某一栏）。
type NavKey =
  | 'today' | 'inbox' | 'all' | 'favorite' | 'pinned' | 'archived' | 'trash'
  | 'tasks' | 'kanban' | 'calendar' | 'graph' | 'stats'
  | 'tags' | 'templates' | 'attachments' | 'transfer'
  | 'settings'

const route = useRoute()
const router = useRouter()

const collapsed = ref(readLS(LS_COLLAPSED))
const pinned = ref(readLS(LS_PINNED))
/*
 * 【第五十三轮】**抽屉开合升成共享 ref**（`state/drawer.ts`）。
 *
 * 手机底栏的「菜单」键要能"再点一次收起"，就必须读到开合状态 —— 而它只认识
 * 事件，不认识本组件的局部 state。旧实现里底栏只会发 `gnote:open-sidebar`，
 * 于是连点两次的净效果仍是"开着"，用户只能去点遮罩才能收回（第 2 条实测）。
 *
 * 写入者仍是本组件（点遮罩 / Esc / 边缘滑动 / 固定侧边栏），底栏只调
 * `toggleDrawer()`；所有权没有扩散，只是从"私有"变成"可观察"。
 */
const drawerOpen = shellDrawerOpen
/** 沉浸模式：只显示编辑区。窄屏（≤ 1080px）不启用（那里本来就是单列）。 */
const zenMode = ref(readLS(LS_ZEN))
const listRef = ref<InstanceType<typeof NoteListView> | null>(null)
/** 设置窗体开合（4.4.1 ④ / 4.6.1，第二十轮落地）。 */
const settingsOpen = ref(false)
/**
 * 打开设置时落到哪一栏（4.9 分类 id）。
 *
 * 4.10 把"完整写作统计"的桌面入口定在**设置页**，故侧边栏"写作统计"必须
 * 直接落到「写作」栏，而不是只把窗体翻到「外观」让用户自己找 —— 那等于
 * 给了个假入口。默认「外观」。
 */
const settingsCategory = ref('appearance')
/**
 * 【M3 第 5 批】快速捕获对话框开合（5.13 / 4.11：`Alt+Q` 全局呼出）。
 *
 * 挂在 shell 上而不是某个视图里：它是**应用级**入口 —— 5.13 键位表把
 * `Alt+Q` 定义为全局快捷键，列表页、编辑器、任何视图下都应能呼出。
 * （视图自己监听的话，切到没有该监听的视图时快捷键就"坏了"。）
 */
const quickCaptureOpen = ref(false)

/**
 * 右侧视图容器里的**管理视图**路由（占第三栏、与"笔记"互斥的九个视图）。
 *
 * 【第二十七轮】必须显式列出来：窄屏的单列档靠"路由属于哪一类"决定显示哪一栏
 * （见下方 `mainOpen`），而这个判定的口径此前只有 `/note/` 一条 —— 于是
 * ≤ 599px 时九个视图**整体不可见**（屏幕上是被留下的笔记列表），
 * 用户点侧栏「标签管理」只会看到"第二栏没变化"。
 *
 * 加新视图时这张表必须同步（与 router/index.ts 的 AppShell children 一一对应）。
 */
const VIEW_PATHS = new Set([
  '/tasks',
  '/calendar',
  '/graph',
  '/trash',
  '/tags',
  '/templates',
  '/attachments',
  '/transfer',
])

/** 右侧视图容器当前是否承载编辑器（决定窄屏显示哪一栏）。 */
const editorOpen = computed(() => route.path.startsWith('/note/'))

/** 右侧视图容器当前是否承载管理视图（同上，单列档的另一条显示理由）。 */
const viewOpen = computed(() => VIEW_PATHS.has(route.path))

/**
 * 【第二十七轮】单列档（< 600px）该显示**第三栏**还是第二栏。
 *
 * 4.2 把 Phone 档定为"单列全屏"，`4.4.1` 的三栏在那一档只剩一栏 —— 于是
 * "哪一栏"必须由**路由**决定，而不是由"有没有打开笔记"决定：
 *
 *   · 编辑器（`/note/:uid`）→ 第三栏（看/写这一篇）；
 *   · 九个管理视图（`/tags`、`/templates`…）→ 第三栏（管理器本身就是内容）；
 *   · 其余（首页、视图未打开）→ 第二栏（笔记列表）。
 *
 * 原实现只认第一条，第二条落到"其余"里 —— 手机点「标签管理」后列表占满屏、
 * 管理器一个像素都看不到，且管理器里没有任何返回入口（用户被困在列表页）。
 */
const mainOpen = computed(() => editorOpen.value || viewOpen.value)

/**
 * 【第三十六轮】**在管理视图里是否强制保留第二栏**。
 *
 * 背景（用户实测）：点「回收站 / 标签管理 / 任务 / 日历」这些入口后，第三栏
 * 换成了那个视图，但第二栏**原样停在上一篇笔记的列表**上 —— 屏幕上同时存在
 * 两个"当前内容"：列表标题写着"全部笔记"，右边却是回收站。用户不知道点
 * 有没有生效。
 *
 * 处置口径（与 Obsidian 打开 Graph view、Evernote 打开回收站一致）：
 *   · 管理视图是**整块内容**，它自己就占据主区 —— 此时第二栏默认**收起**，
 *     把宽度让给视图（否则 320px 永远显示一份与当前视图无关的列表）；
 *   · 但"标签管理 → 查看笔记"这个动作的**目的就是看列表**，故那条路径把
 *     `forceMid` 置真，让第二栏临时出现（第三栏仍停在标签管理，用户可以在
 *     管理器与结果列表之间对照）；
 *   · 路由一变（换了视图 / 回到首页）立即复位，不会把"临时展开"记成常态。
 *
 * 为什么不"清空列表"而"收起"：清空后那 320px 仍然占着，显示一句"这里没有
 * 内容"，比不显示更糟；收起是唯一能让第三栏真正拿到整块主区的做法。
 */
const forceMid = ref(false)
watch(
  () => route.path,
  () => {
    forceMid.value = false
  },
)


// 4.4.2.1：编辑器标题栏面包屑的段跳转 → 收窄中间栏列表。
//
// 编辑器和列表是**兄弟节点**（同在 AppShell 下），编辑器拿不到列表的实例引用。
// 用一次自定义事件通知外壳转发，比把列表实例提升到全局状态轻，也不留长期引用。
function onOpenFolder(ev: Event): void {
  const id = (ev as CustomEvent<{ id: number }>).detail?.id
  if (typeof id !== 'number') return
  listRef.value?.setScope({ folderId: id, tagId: null })
}

/**
 * 【第二十五轮】第三栏的管理页（标签管理等）请求**按标签收窄中间栏列表**。
 *
 * 与管理页自身的按钮走两条不同的路：SidebarNav 与 AppShell 是父子关系
 * （`select-tag` 事件），而管理页是路由视图、拿不到侧边栏的实例，故沿用
 * 本文件已有的 `gnote:open-folder` 同一条惯例——一次自定义事件转发。
 *
 * 语义与侧边栏点标签完全一致（`tagPrefix` 命中整棵子树，含虚拟父节点），
 * 不另设一条"只看精确 id"的路径 —— 两条路径给出不同结果集，是"同一个
 * 动作两套语义"的典型来源。
 */
function onNarrowTag(ev: Event): void {
  const d = (ev as CustomEvent<{ id?: number; name?: string }>).detail
  if (!d || typeof d.id !== 'number') return
  closeDrawer()
  /*
   * 【第三十六轮】这条路径**保留第三栏的标签管理**（用户正在管理器里点
   * "查看笔记"，管理器不能消失，否则他就不知道自己刚点了哪一行）。
   * 但第二栏在视图态默认收起 —— 不展开的话"查看笔记"点了什么也看不到。
   * 故这里临时展开第二栏，路由变化时由 `forceMid` 的 watch 复位。
   */
  forceMid.value = true
  listRef.value?.setScope({ folderId: null, tagId: d.id, tagName: d.name ?? '' })
}

/**
 * 【第二十五轮】模板管理页（第三栏）的「用此模板新建」。
 *
 * 模板管理页是路由视图，拿不到列表页实例；而"从模板新建"的完整实现
 * （变量替换、归属当前收窄、建完进编辑态）只在列表页 —— 与
 * `gnote:open-folder` / `gnote:narrow-tag` 同一条事件惯例转发过去，
 * 不在管理页里写第二份实现。
 */
function onCreateFromTemplate(ev: Event): void {
  const d = (ev as CustomEvent<{ id?: number; name?: string; content?: string }>).detail
  if (!d || typeof d.id !== 'number' || typeof d.content !== 'string') return
  closeDrawer()
  listRef.value?.createFromTemplate({ id: d.id, name: d.name ?? '', content: d.content } as Template)
}

/**
 * 【第四十四轮】日历视图点某一天 → 把**第二栏切到「每日笔记」上下文**。
 *
 * 用户实测的完整路径与问题：点日历上的某天 → 自动创建/打开当天的每日笔记 →
 * **第二栏变成「全部笔记」** → 编辑完必须去点第一栏「每日笔记」，列表里才刷出
 * 刚建的那篇 → 再点「全部笔记」，那篇才在全部笔记里出现。
 *
 * 根因是"三处说三件事"：第三栏已经是一篇**每日笔记**，第二栏却停在"全部笔记"，
 * 第一栏高亮也在"全部笔记"上。行业口径（Craft 的 Daily Notes、Day One 的日历 +
 * 条目列表）是**打开日记时列表就是日记列表** —— 两侧上下文必须同源。
 *
 * 日历视图是路由视图，拿不到列表实例，故沿用 `gnote:open-folder` 的同一条事件惯例
 * 转发（见本文件既有注释：视图 → 外壳 → 列表）。
 */
function onOpenDailyList(): void {
  listRef.value?.setDaily(true)
}

onMounted(() => {
  window.addEventListener('gnote:open-folder', onOpenFolder)
  window.addEventListener('gnote:narrow-tag', onNarrowTag)
  window.addEventListener('gnote:create-from-template', onCreateFromTemplate)
  window.addEventListener('gnote:open-sidebar', onOpenSidebar)
  window.addEventListener('gnote:daily-list', onOpenDailyList)
  window.addEventListener('keydown', onKeydown)
  window.addEventListener('resize', onViewportResize)
  window.addEventListener('gnote:command', onCommand)
  window.addEventListener('gnote:open-note', onOpenNote)
  if (document.body) {
    unbindEdge = onEdgeSwipe(document.body, {
      onLeft: () => {
        if (!desktopNow.value) drawerOpen.value = true
      },
      onRight: () => {
        if (!desktopNow.value) onRightDrawer()
      },
    })
  }
  syncDesktop()
  // 【第十三轮】折叠 / 置顶 / 沉浸偏好已在 setup 阶段同步读取（readLS），
  // 不再在 mount 后恢复 —— 那会触发一次类切换，让 CSS 过渡在刷新时"莫名播放"。
})

watch(collapsed, (v) => localStorage.setItem(LS_COLLAPSED, v ? '1' : '0'))
watch(pinned, (v) => localStorage.setItem(LS_PINNED, v ? '1' : '0'))
watch(zenMode, (v) => localStorage.setItem(LS_ZEN, v ? '1' : '0'))

/*
 * 【第四十四轮】**删掉了"离开笔记就清 zenMode"那条 watch。**
 *
 * 它原本是为了修一个具体的坑：`zenMode` 只在 `editorOpen` 为真时生效，于是在
 * 空态下"状态在、效果不可见、也无从退出"，用户下次点「新建」时两栏瞬间消失
 * （"点新建就莫名折叠"）。
 *
 * 现在沉浸模式**在所有场景都生效**（见 `toggleZen`），那个"不可见状态"根本
 * 不存在了 —— 无论在哪个页面开启，界面都立刻是收起态，左缘的恢复条也立刻出现。
 * 再保留这条 watch 反而有害：用户在沉浸态从笔记页切到「标签管理」，会被
 * 无缘无故踢出沉浸模式。
 */

function toggleCollapsed(): void {
  collapsed.value = !collapsed.value
}

/**
 * 【第四十七轮】**平板横屏档（840–1080px）"固定侧边栏"**：抽屉 → 常驻占位栏。
 *
 * 4.2 断点表与 4.4.4 都写着这一档"**可固定或折叠**，用户选择存 localStorage"，
 * 但此前 `pinned` 只有读取（`localStorage.getItem === '1'`）**没有任何写入入口**，
 * 那个 '1' 永远写不进去 ⇒ 这一档实际退化成"只有抽屉"。而 iPad 横屏（1024px）
 * 上 Apple Notes / Notion 都是常驻三栏，抽屉态是明显低于行业口径的。
 *
 * 同时关抽屉：`pinned` 让 `.shell-side` 从 `absolute` 变回流内占位，而抽屉的
 * 遮罩（`.shell-mask`，`v-if="drawerOpen"`）不会自动消失 —— 不关的话，用户点完
 * "固定"看到的是一层半透明黑盖在常驻侧边栏上，还得再去点一次遮罩。
 */
function pinSidebar(): void {
  pinned.value = true
  drawerOpen.value = false
}

/**
 * 沉浸模式的开关。
 *
 * 【M3 第 4 批 · UI 修复】进入时**不动 `collapsed`**（用户的图标条偏好要保留），
 * 退出时也不需要重建它 —— 两个状态各管一件事，合成一个布尔值就会出现
 * "从沉浸模式退出来，侧边栏从 56px 变回 240px"这种用户没要求的变化。
 *
 * 【第四十四轮 · 用户要求评审"沉浸模式是否只在打开笔记时可用"】**改成全部场景可用。**
 *
 * 旧口径是"没打开笔记时收起两栏，屏幕上是空的"，所以未打开笔记时点它会弹一句
 * "先打开一篇笔记"。这条理由只在"第三栏什么都没有"时成立，而本系统的第三栏
 * **永远有内容**：空态有欢迎引导、九个管理视图（任务 / 看板 / 日历 / 图谱 /
 * 回收站 / 标签 / 模板 / 附件 / 导入导出）各自是一整块内容。在这些场景里，
 * 收起两栏恰恰是"让我专心看这块东西"，与写长文时的诉求一模一样。
 *
 * 行业口径也一致：VS Code 的 Zen Mode、Notion 的"全宽 + 隐藏侧栏"、Obsidian
 * 的 Toggle left sidebar 都**不检查当前打开了什么** —— 它是布局动作，不是文档动作。
 *
 * 代价与补偿：既然它随时可用，就必须保证**随时可退出** —— 左缘的恢复条
 * （`.shell-rail`）因此在沉浸态常驻，任何页面都能一步出来。
 */
function toggleZen(): void {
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
 * 【M3 第 6 批 · 4.3.6】左右**边缘滑动**呼出抽屉。
 *
 * 只在 ≤ 840px 接（那一档侧边栏是抽屉）：桌面档侧边栏常驻，边缘滑动没有
 * 对应动作，而左右边缘在桌面上还常常贴着滚动条，接上去只会误触。
 *
 * 右抽屉承载的是**信息面板的四项**（4.3.5：出链 / 反向链接 / 大纲 / 思维导图）。
 * 桌面端它们由 4.4.3.2 的右侧面板承担，移动端不引入"面板"概念（屏幕宽度不
 * 允许），故走抽屉 —— 二者是**同一套数据、不同容器**。编辑器页监听
 * `gnote:right-drawer` 打开自己的底部抽屉（与"更多"抽屉同一个组件）。
 */
let unbindEdge: (() => void) | null = null
function onRightDrawer(): void {
  window.dispatchEvent(new Event('gnote:right-drawer'))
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
    return
  }
  /*
   * 【M3 第 5 批】5.13：`Alt+Q` = 快速捕获（极简输入框，保存至收件箱）。
   *
   * 为什么是 Alt 而不是 Ctrl：`Ctrl+Shift+N` 是 Chrome 新建隐身窗口，
   * JS 无法拦截（5.13 明文）。Alt+Q 在 Windows / Linux / macOS 上都
   * 不产生字符，也不会与浏览器快捷键冲突。
   *
   * `e.altKey && !e.ctrlKey && !e.metaKey` 三个条件都要判：Alt+Ctrl+Q
   * 与 Alt+Q 是两回事，不区分会让"带 Ctrl 的变体"也触发，而用户按出
   * 变体时往往并不是要捕获。
   */
  if (e.altKey && !e.ctrlKey && !e.metaKey && (e.key === 'q' || e.key === 'Q')) {
    e.preventDefault()
    quickCaptureOpen.value = true
    return
  }
  /*
   * 【M3 第 6 批】4.7 / 5.13.1：其余**应用级**键位。
   *
   * 一律走 `bindingFor()` 取当前生效值，不硬编码 —— 键位可自定义（5.13.1），
   * 硬编码会让"用户改了键位之后按新键没反应、按旧键反而触发别人的动作"。
   *
   * `togglePreview`（`Ctrl+Shift+M`）虽作用于编辑器，但键位是**全局**的
   * （5.13.1 归属澄清把它列在全局五个里），故在这里收口后转给编辑器：
   * 外壳不持有编辑器状态，转发的仍是同一条命令总线。
   */
  if (matches(bindingFor('newNote'), e)) {
    e.preventDefault()
    void listRef.value?.createNoteInScope()
    return
  }
  if (matches(bindingFor('toggleSidebar'), e)) {
    e.preventDefault()
    toggleCollapsed()
    return
  }
  if (matches(bindingFor('togglePreview'), e)) {
    e.preventDefault()
    dispatchCommand('editor.preview')
  }
}

/**
 * 【第 6 批】命令总线：**应用级**分支（与 `gnote:open-folder` 同一惯例）。
 *
 * 命令面板（`Ctrl+P`）是根级模态框，拿不到本组件的实例；而把"新建笔记 /
 * 快速捕获 / 设置"这类动作的状态提升为全局，只为了让一个模态框能按到，
 * 会让这些状态多出第二个写入方。事件转发是这里最轻的解。
 */
function dispatchCommand(id: string, detail?: Record<string, unknown>): void {
  window.dispatchEvent(new CustomEvent('gnote:command', { detail: { id, ...(detail ?? {}) } }))
}

/**
 * 4.9：设置页里点"打开快捷键参考"。
 *
 * 快捷键参考是**独立模态**（要能被 `Ctrl+/` 从任何页面呼出），而设置页本身
 * 已经是模态 —— 两层遮罩叠在一起既看不清也管不好焦点。故先关设置，再由
 * 命令总线请根组件打开参考面板。
 */
function onSettingsShortcuts(): void {
  settingsOpen.value = false
  dispatchCommand('shortcuts')
}

/**
 * 打开设置窗体（4.9）。
 *
 * **统一入口**：默认落「外观」栏。任何"只是要打开设置"的入口都必须走这里，
 * 否则会把上一次 `stats` 设下的「写作」栏带过来 —— 用户点「设置」却看到
 * 写作统计，会以为点错了。
 */
function openSettings(cat = 'appearance'): void {
  settingsCategory.value = cat
  settingsOpen.value = true
}

/** 4.8：侧边栏"最近查看"点一条 → 打开该笔记（侧边栏不持有 router 的语义）。 */function onOpenNote(e: Event): void {
  const uid = (e as CustomEvent<{ uid?: string }>).detail?.uid
  if (uid) void router.push({ path: `/note/${uid}` })
}

function onCommand(e: Event): void {
  const d = (e as CustomEvent<{ id?: string }>).detail
  if (!d?.id) return
  switch (d.id) {
    case 'note.new':
      void listRef.value?.createNoteInScope()
      return
    case 'capture':
      quickCaptureOpen.value = true
      return
    case 'settings':
      openSettings()
      return
    /*
     * 【第五十五轮】命令面板的「快速访问」类命令（每日笔记 / 收件箱 / 收藏 /
     * 归档 / 全部笔记 / 写作统计）统一走这条转发。
     *
     * 不在命令面板里各自实现的原因见 `CommandPalette.run`：这六项里有一半
     * 要做"解析收件箱文件夹 id""幂等创建今天那篇"这种事，逻辑只应存在于
     * `onNavigate` 一处。
     */
    case 'navigate': {
      const key = (d as { key?: NavKey }).key
      if (key) void onNavigate(key)
      return
    }
    case 'toggleSidebar':
      toggleCollapsed()
      return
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
  /*
   * 【第三十六轮】在管理视图里点文件夹 = **换位置**，先退出视图。
   *
   * 不退出的话，第二栏默认是收起的（见 `forceMid`），点了文件夹什么都不会
   * 显示 —— 用户会判定"文件夹点击无效"。这里与「全部 / 收藏 / 归档」同一
   * 口径：列表目的地一律让出主区。
   * 例外是标签管理页里的「查看笔记」：它走 `gnote:narrow-tag` 事件，不经本函数
   * （那条路径刻意保留管理器，见 `onNarrowTag`）。
   */
  leaveViewIfOpen()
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
  // 同上：侧栏点标签是"换位置"，先退出管理视图，让列表真正可见。
  leaveViewIfOpen()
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
  // 沉浸模式：两栏一并收起，第三栏**完全移到最左侧**（左缘 = 0），位移为 0。
  // 【第四十四轮】判据去掉 `&& editorOpen`，与 `shell-zen` 类同源 —— 沉浸模式
  // 现在在**所有场景**都生效（见 toggleZen），这里若仍绑着"有没有打开笔记"，
  // 在管理视图里进沉浸会留下一整条 240px 的空白轨道。
  if (zenMode.value) return '0px'
  // 桌面端中间栏常驻 320px；左栏展开 240 / 折叠 56。
  /*
   * 【第三十六轮】管理视图态**第二栏已收起**（见上方 `forceMid`），轨道只剩
   * 第一栏 —— 若仍按 +320 算，第三栏会被多推 320px 到屏幕外，视图右侧内容
   * 直接看不见。这里必须与 `.shell-view .shell-mid { display: none }` 同源判断。
   */
  const mid = viewOpen.value && !forceMid.value ? 0 : 320
  // 【第六十一轮】用 `collapsedNow`：抽屉档恒为展开态（56px 图标条只在桌面档成立），
  // 否则平板档会按 56 算出 376 的位移量而实际轨道是 240 + 280。
  return `${(collapsedNow.value ? 56 : 240) + mid}px`
})

/*
 * 【M3 第 4 批 · UI 修复】把位移量同步进共享状态。
 *
 * 编辑器页要按"分配给笔记区域的最大宽度"决定是否给得起舒适宽度（800px），
 * 而这个宽度 = 盒子宽 − rail-shift —— 折叠两栏时它会变大。编辑器拿不到本组件的
 * 状态（它是路由视图，不是本组件的子节点），故走一个共享 ref（见 state/layout.ts）。
 */
/**
 * 【M3 第 4 批 · UI 修复】桌面档判定（> 1080px，与 4.2 / `isDesktop` 同一条线）。
 *
 * 只有桌面档才存在"第三栏盒子被 rail-shift 平移"这回事 —— 840px 以下是单列 /
 * 双栏，第三栏就是它自己，没有位移。把它算进可用宽会让移动端的可用宽凭空少掉
 * 560px，窄宽判定直接崩掉。
 */
const desktopNow = ref(false)
/**
 * 【第十七轮】平板横屏（840–1080px）档位标记。
 *
 * 这一档默认第一栏是抽屉，但 `pinned` 为 true 时它是**占位栏**（`flex: 0 0 240px`），
 * 此时"折叠成 56px 图标条"与桌面档一样有意义，CSS 也早就为
 * `.shell-pinned.shell-collapsed` 配套写了 56px 的 flex-basis 规则。
 * （注释里别写出侧栏选择器的规则体开头：判据按 indexOf 找第一个选择器，
 *  注释排在真规则前面会被误当成规则体，P304 会假红。）
 */
const tabletLandscapeNow = ref(false)
/** 4.14：resize 每帧至多合并一次（不做逐次响应式更新）。 */
let vwRaf = 0
/**
 * 【第十四轮】窗口尺寸变化期间**全局挂起过渡**。
 *
 * 用户实测："桌面端改变浏览器尺寸，三栏变两栏时会有第一栏第二栏的折叠动画。"
 * 根因：跨 1081px 断点的那一刻，CSS 媒体查询与 Vue 的 `desktopNow` 类绑定在
 * 同一次样式重算里翻转 —— 桌面档的 `clip-path` / `transform` 过渡看见"值变了"
 * 就当真动画播一遍（收回抽屉的 180ms 平移同理）。这不是重载 bug 的残留
 * （那个已由 setup 阶段 readLS 修掉），是**断点切换本身的过渡误触发**。
 *
 * 修法（行业惯例：resize 期间禁动画，如 GitHub/Linear 的窗口拖拽期）：
 * 第一个 resize 事件**同步**给 `<html>` 打 `win-resizing` 标（必须同步 ——
 * rAF/vue 调度会晚于触发过渡的那次样式重算），最后一个事件 200ms 后撤标。
 * 拖拽调宽期间标一直在 ⇒ 跨断点时 `transition: none !important` 已生效，
 * 零动画；单发的"最大化"最坏也只漏 1 帧就被截停。
 */
let winResizeTimer: ReturnType<typeof setTimeout> | 0 = 0
function syncDesktop(): void {
  const desktop = window.matchMedia('(min-width: 1081px)').matches
  desktopNow.value = desktop
  // 与 AppShell.css 的 `@media (min-width: 840px) and (max-width: 1080px)` 同边界。
  tabletLandscapeNow.value = window.matchMedia(
    '(min-width: 840px) and (max-width: 1080px)',
  ).matches
  /*
   * 【第六十一轮】回到桌面档必须**收掉抽屉**。
   *
   * 抽屉只在 ≤1080px 存在（`.shell-side` 平移出屏 + `.shell-mask` 遮罩）。
   * 在平板档开着抽屉把窗口拉宽时，遮罩（`v-if="drawerOpen"`）不会自己消失，
   * 而桌面档的侧边栏早已常驻 —— 屏幕上只剩一层盖住全部内容的半透明黑，
   * 用户看到的就是"放大之后整个界面不能点了"。
   */
  if (desktop && drawerOpen.value) drawerOpen.value = false
}
function onViewportResize(): void {
  document.documentElement.classList.add('win-resizing')
  if (winResizeTimer !== 0) clearTimeout(winResizeTimer)
  winResizeTimer = setTimeout(() => {
    winResizeTimer = 0
    document.documentElement.classList.remove('win-resizing')
  }, 200)
  if (vwRaf !== 0) return
  vwRaf = requestAnimationFrame(() => {
    vwRaf = 0
    syncDesktop()
  })
}

/**
 * 【第六十一轮】**折叠（图标条）只在桌面档成立**。
 *
 * `ui:sidebar-collapsed` 是跨档持久的偏好，而 56px 图标条的前提是"第一栏是
 * 常驻的 240px 列"—— ≤1080px 时第一栏是**抽屉浮层**（`min(280px, 86vw)`），
 * 把抽屉里的导航切成图标条的结果是：一个 280px 宽的面板里居中摆着几枚 18px
 * 图标、文字全无、两侧大片空白（用户实测原话："侧边栏打开后很宽，但图标居中
 * 显示也没有文字，布局明显不合理图标两边留很多空白"）。
 *
 * 处置：抽屉档**恒为展开态**，用户的图标条偏好原样留在 localStorage，回到
 * 桌面档自动生效 —— 与 `pinned`（只在平板横屏档生效）同一取舍。
 *
 * 【第十七轮 · 用户实测修复】"桌面把宽度缩小后第一栏折叠不了，恢复宽度才折叠"。
 * 根因：CSS 在 840–1080px **且 pinned** 时显示折叠按钮（`.side-pinned
 * .side-collapse`），也写了 `.shell-pinned.shell-collapsed .shell-side` 的 56px
 * 规则；但 JS 判据只认 `desktopNow`（≥1081px）。于是这一档点折叠只改 `collapsed`
 * 并写 localStorage，视觉纹丝不动，等窗口拉回桌面档才"延迟渲染" ——
 * **按钮可见性与状态判据不同源**，是典型的假功能（状态记了、界面没动）。
 *
 * 修法：判据统一成 `sidebarDocked`（侧栏**确实占位**）= 桌面档 ∨
 * (平板横屏 ∧ pinned)。抽屉档仍恒展开（第六十一轮取舍不变），平板横屏
 * 固定档立即生效，与 CSS 完全同源；`pinned` 是 ref，切换"固定"也会立刻重算。
 */
const sidebarDocked = computed(
  () => desktopNow.value || (tabletLandscapeNow.value && pinned.value),
)
const collapsedNow = computed(() => collapsed.value && sidebarDocked.value)

watch(
  [railShiftPx, desktopNow],
  ([v, d]) => {
    railShiftState.value = d ? parseFloat(v) || 0 : 0
  },
  { immediate: true },
)

/**
 * 【第二十七轮】在管理视图上点"笔记类"导航 → **退出视图**。
 *
 * 背景：九个管理视图占第三栏，而"全部笔记 / 收藏 / 归档 / 收件箱"只改中间列表
 * 的筛选态、不产生路由变化。于是从「回收站」点「全部笔记」的结果是：
 * 侧栏高亮跳到「全部笔记」、第二栏确实变成全部笔记，但**第三栏仍是回收站** ——
 * 界面同时说两件事，用户以为点了没生效。
 *
 * 行业口径（Evernote / Bear / Obsidian / Apple Notes）：从"回收站 / 标签管理"
 * 这类目的地回到智能列表，是一次**位置切换**，右侧主区随之让出。
 * 故这里补一次显式退出；列表筛选仍旧照常生效（列表是常驻的，先改筛选再出视图）。
 *
 * **文件夹 / 标签的点击不走这里**：它们是"在列表上叠加收窄"，而标签管理页的
 * 「查看笔记」正是靠"收窄列表但保留管理器"实现（见 `gnote:narrow-tag`）——
 * 把这条一起改掉会让那个功能当场失效。
 */
function leaveViewIfOpen(): void {
  if (viewOpen.value) void router.push({ path: '/' })
}

async function onNavigate(key: NavKey): Promise<void> {
  closeDrawer()
  switch (key) {
    case 'settings':
      // 4.6.1：打开设置窗体（主题选择在其中）。关抽屉先 —— 抽屉形态下
      // （≤1080px）侧边栏盖在内容上，不关的话窗体虽然能开，视觉上像是
      // "抽屉还开着"，且抽屉的遮罩会压在模态遮罩下面显得多一层。
      openSettings()
      return
    case 'all':
      listRef.value?.setFilter(ListFilter.ALL)
      leaveViewIfOpen()
      return
    case 'favorite':
      listRef.value?.setFilter(ListFilter.FAVORITE)
      leaveViewIfOpen()
      return
    case 'archived':
      listRef.value?.setFilter(ListFilter.ARCHIVED)
      leaveViewIfOpen()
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
      leaveViewIfOpen()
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
        const r = await api.post<{ uid: string; content?: string }>('/api/daily-notes/today')
        if (r?.uid) {
          /*
           * 【第三十七轮】**先切列表上下文，再打开那篇**。
           *
           * 原先只 push 路由，第二栏停在点之前那个列表（常见是"全部笔记"）——
           * 左栏写着"今日笔记"、中间写着"全部笔记"、右栏是一篇日期笔记，
           * 三处说三件事（用户报的歧义）。现在第二栏显示**每日笔记列表**，
           * 当前那篇在其中高亮（与 Craft 的 Daily Notes 同款）。
           *
           * 顺序：`POST today` 先完成（列表里已有今天这篇）→ `setDaily(true)`
           * 触发的重新查询才能把它带回来。反过来会先查到一个"还没有今天"的
           * 列表，再等一次手动刷新。
           */
          leaveViewIfOpen()
          listRef.value?.setDaily(true)
          void router.push(dailyNoteTarget(r.uid, r.content))
        }
      } catch (e) {
        pushToast(e instanceof ApiRequestError ? e.message || '打开每日笔记失败' : '打开每日笔记失败', 'error')
      }
      return
    }
    case 'inbox': {
      // 4.10：收件箱 = 按收件箱**系统文件夹**收窄的中间栏列表。
      // 文件夹 id 走 state/inbox.ts（inbox_folder_id 不在 preferences
      // 白名单内，只能从 folders 树的 isSystem 节点识别）。
      const id = await inboxFolderId()
      if (id === null) {
        pushToast('找不到收件箱文件夹', 'error')
        return
      }
      listRef.value?.setScope({ folderId: id, tagId: null, folderName: '收件箱' })
      leaveViewIfOpen()
      return
    }
    case 'stats': {
      // 4.10：写作热图的桌面端入口 = 侧边栏底部固定区的迷你热图
      // （WritingStatsPanel，已内嵌）+ **设置页「写作」栏的完整版**（4.9 / M3.10）。
      // 完整版已落地，故这里直接打开设置并落到「写作」栏，不再给"尚未落地"
      // 的提示 —— 那会让已实现的功能看起来没做。
      settingsCategory.value = 'writing'
      settingsOpen.value = true
      return
    }
    case 'tasks':
      void router.push({ path: '/tasks' })
      return
    case 'kanban':
      // 看板是任务视图的一个模式（4.10：顶部标签切换），用 query 带初始模式。
      void router.push({ path: '/tasks', query: { view: 'kanban' } })
      return
    case 'calendar':
      void router.push({ path: '/calendar' })
      return
    case 'graph':
      void router.push({ path: '/graph' })
      return
    case 'trash':
      void router.push({ path: '/trash' })
      return
    case 'tags':
      void router.push({ path: '/tags' })
      return
    case 'templates':
      void router.push({ path: '/templates' })
      return
    case 'attachments':
      void router.push({ path: '/attachments' })
      return
    case 'transfer':
      void router.push({ path: '/transfer' })
      return
    default:
      pushToast(`${labelOf(key)}尚未落地`, 'info')
  }
}

function labelOf(key: NavKey): string {
  const map: Record<string, string> = {
    inbox: '收件箱',
    trash: '回收站',
    tasks: '任务视图',
    kanban: '看板视图',
    calendar: '日历视图',
    graph: '图谱视图',
    stats: '写作统计',
    tags: '标签管理',
    templates: '模板管理',
    attachments: '附件管理',
    transfer: '导入导出',
  }
  return map[key] ?? '该视图'
}

// 4.4.1：左栏点文件夹 → 收窄中间栏。事件来自 SidebarNav（跨组件、非父子关系）。
//
// **必须移除**：监听器挂在 window 上，不随组件卸载消失。AppShell 虽是根组件，
// 但热更新 / 路由重建时会重新挂载，重复注册会让一次点击触发多次 setScope
// （Esc 同理：不移除会挂出多份，关一次抽屉就取消多份）。
onBeforeUnmount(() => {
  if (winResizeTimer !== 0) clearTimeout(winResizeTimer)
  document.documentElement.classList.remove('win-resizing')
  window.removeEventListener('gnote:open-folder', onOpenFolder)
  window.removeEventListener('gnote:narrow-tag', onNarrowTag)
  window.removeEventListener('gnote:create-from-template', onCreateFromTemplate)
  window.removeEventListener('gnote:open-sidebar', onOpenSidebar)
  window.removeEventListener('gnote:daily-list', onOpenDailyList)
  window.removeEventListener('keydown', onKeydown)
  window.removeEventListener('resize', onViewportResize)
  window.removeEventListener('gnote:command', onCommand)
  window.removeEventListener('gnote:open-note', onOpenNote)
  unbindEdge?.()
  if (vwRaf !== 0) cancelAnimationFrame(vwRaf)
})
</script>

<template>
  <!--
    `shell-editor` 与 `shell-main-open` 是**两个**标记，不要合并：

      · `shell-editor`   = 在写笔记（沉浸模式、标签条等依赖它）；
      · `shell-main-open` = 第三栏有内容可显示（编辑器 **或** 九个管理视图）。

    单列档（< 600px）靠后者决定显示哪一栏 —— 只认前者的旧口径会让
    `/tags`、`/templates` 这类视图在手机上整屏被列表占住（见 `mainOpen`）。
  -->
  <div
    class="shell"
    :style="{ '--rail-shift': railShiftPx }"
    :class="{
      'shell-collapsed': collapsedNow,
      'shell-pinned': pinned,
      'shell-drawer': drawerOpen,
      'shell-editor': editorOpen,
      'shell-main-open': mainOpen,
      'shell-view': viewOpen && !forceMid,
      'shell-zen': zenMode,
    }"
  >
    <!-- 4.4.4：抽屉打开时的遮罩（Tablet Portrait / Phone 必带）。 -->
    <Transition name="scrim">
      <div v-if="drawerOpen" class="shell-mask" @click="closeDrawer" />
    </Transition>

    <!--
      【M3 第 4 批 · UI 修复】沉浸模式的**恢复入口**：屏幕左侧中部一枚贴边把手。

      ── 【第五十三轮 · 第九版：清空重来】────────────────────────────────

      用户原话："那个沉浸模式下左侧悬停和 hover 样式，现在越改越离谱，当前样式
      全部重来，重搞，看看还有没有其它方案，要求符合侧边栏标准，符合行业标准，
      hover 是可以是退出沉浸模式的图标，确保语义正确。"

      前八版的病历（每一版都是被一句具体的话否掉的，记在这里避免第九次回潮）：

        44 轮  4px 短竖线 + hover 长成页签        "太淡，客户体验不好"
        46 轮  20×56 + 1px 半透明描边             "像没画完的框"
        47 轮  26×64 贴边玻璃耳                   常态就是屏上最亮的一块
        48 轮  5×64 线 → 22×72 页签 + 玻璃        形对了，随后被要求"更炫酷"
        49 轮  hover 去掉箭头，改"炫酷"           去掉了唯一的方向信息
        50 轮  圆盘 + 锥形弧光 + 呼吸辉光          形状过关，材质被否
        51 轮  玻璃球（三层光）                    材质过关，被要求换图标
        52 轮  32×48 圆角矩形 + ChevronLeft        被要求"换一套专业点的"

      **八版的共同错误是同一个：把一枚"界面结构开关"当成了视觉作品在做。**
      每一版都在加东西（渐变 → 玻璃 → 锥形弧光 → 呼吸辉光 → 内底反光），
      而行业里这个位置什么都没有 —— 它就是**一条边**。

      成熟文档/编辑器产品的实际做法（逐家核对界面）：

        · **VS Code**：活动栏与侧栏之间那条 4px 的 `sash`，鼠标移上去变成
          `col-resize` 光标；"显示侧栏"是活动栏顶部一个 `PanelLeft` 图标钮；
        · **Obsidian**：侧栏右缘一条极细的分隔，hover 才浮出一枚小圆角方钮；
        · **Notion**：侧栏右缘中部 hover 才出现的「«」，无底色无阴影；
        · **Figma**：面板边缘一条 1px 线，hover 变宽成拖动条；
        · **Linear**：完全不提供边缘把手，只在顶栏给 `PanelLeft` 钮；
        · **JetBrains**：侧栏边缘一条 `StripeButton`，常态是一条 3px 的浅条，
          hover 才出现图标与浅底。

      共同点只有三条：**贴边、常态是一条线、hover 才出现图标与浅底**。
      JetBrains 的 `StripeButton` 是这里最贴切的参照（它就是"侧栏贴边按钮"的
      专有控件）：常态一条浅色窄条，鼠标进来才长出一个带浅底的小方块，
      上面是要执行的动作图标 —— 语义与形态都是这一档的标准答案。

      所以第九版把前面所有"作品化"的装饰全部删掉：
        · 删 `backdrop-filter`（玻璃）—— 8px 宽的东西不需要模糊，它只是白烧 GPU；
        · 删 `conic-gradient` + `@property --rail-spin`（弧光）；
        · 删 `::after` 呼吸辉光与 `gnote-rail-breathe`；
        · 删 back-out 过冲曲线（`cubic-bezier(.34,1.4,.64,1)` 会让人以为按钮在"弹"）。

      只留三段：
        ① **常态 = 一条贴边竖条**：6×48，`--c-muted` 30% 半透明，右缘 3px 圆角。
           它读作"这里有一条缝"，安静到可以忽略 —— 这正是它该有的存在感。
        ② **hover / focus-visible = 长成一枚页签**：34×48、右缘圆角 10、
           `--c-surface` 底 + 1px `--c-border` + 一层浅影，图标淡入。
           形变同时把左边的 6px 让成 0（`translateX` 不动，宽度从右往左长），
           读作"从边上抽出来"，而不是"弹出来"。
        ③ **图标 = `PanelLeftOpen`**。这是语义的关键：本按钮做的是
           "**把左侧栏显示出来**"，行业里这件事的图标就是 `PanelLeftOpen`
           （VS Code 的 Toggle Primary Side Bar / Obsidian / JetBrains 一致），
           而 `ChevronLeft` 只表示"向左"，`Ellipsis` 表示"更多操作"，
           `X` 表示"关闭当前对象" —— 三者都不准确。
           沉浸态 = 侧栏被藏起来，所以"展开侧栏"就是"退出沉浸"，一个图标
           同时说清两件事，不需要第二个符号。

      三条硬性要求（历版不变，继续保留）：
        ① **必须常驻**：收起两栏后如果它也消失，用户就没有任何退路
           （自绘折叠最常见的致命缺陷）；
        ② **要窄**：它的作用是"存在"，不是"显示信息"；
        ③ **要能认出来**：`aria-label`/`title` 写"显示侧边栏（退出沉浸模式）"。
    -->
    <button
      v-if="zenMode"
      class="shell-rail"
      type="button"
      aria-label="退出沉浸模式，显示侧边栏"
      title="显示侧边栏（退出沉浸模式）"
      @click="toggleZen"
    >
      <span class="shell-rail-tab" aria-hidden="true">
        <PanelLeftOpen class="shell-rail-ico" :size="16" />
      </span>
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
    <aside id="gnote-sidebar" class="shell-side" aria-label="侧边栏">
      <SidebarNav
        :collapsed="collapsedNow"
        :pinned="pinned"
        :zen="zenMode"
        @navigate="onNavigate"
        @select-folder="onSelectFolder"
        @select-tag="onSelectTag"
        @toggle-collapse="toggleCollapsed"
        @toggle-zen="toggleZen"
        @pin="pinSidebar"
        @expand="collapsed = false"
      />
    </aside>

    <!-- 4.4.1 中间栏：笔记列表常驻（不受路由影响）。 -->
    <div class="shell-mid">
      <NoteListView ref="listRef" />
    </div>

    <!--
      4.4.1 右侧主区域：**视图容器**。

      【M3 第 5 批】任务 / 看板 / 日历 / 图谱 / 回收站 / 标签 / 模板 /
      附件 / 导入导出九个视图已全部接入本容器（见 router/index.ts 的
      AppShell children）。它们与"编辑器 / 空态"共用同一套互斥切换语义：
      同一时刻只显示一个，切换时编辑器保持挂载不销毁（下方 KeepAlive）。
    -->
    <div class="shell-main">
      <!--
        【M3 第 6 批】4.8 多标签条：在**视图容器内部**的顶部，随容器一起
        互斥切换（切到任务视图时它跟着隐藏 —— 标签条描述的是"打开了哪几篇
        笔记"，在任务视图里没有意义）。

        放在容器内而不是外壳顶部：外壳顶部横跨三栏，而标签条属于右侧主区。
      -->
      <TabBar />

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

    <!-- 4.4.1 ④ / 4.6.1：设置窗体（模态，Teleport 到 body）。开合状态由
         本组件持有；主题等偏好改动即时生效并写回服务端（theme.ts）。 -->
    <SettingsDialog
      :open="settingsOpen"
      :initial-category="settingsCategory"
      @close="settingsOpen = false"
      @shortcuts="onSettingsShortcuts"
    />

    <!--
      【M3 第 5 批】5.13 快速捕获（`Alt+Q` 全局呼出；移动端长按 FAB 同效，
      见 4.3.1，随 M3.9 第 6 批接线）。保存至收件箱，离线进 outbox。
    -->
    <QuickCaptureDialog v-if="quickCaptureOpen" @close="quickCaptureOpen = false" />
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
   *   rail = 左栏宽 + 中间栏宽 = 240 + 320 = 560（左栏折叠时 56 + 320 = 376）
   *
   * 第三栏盒子恒为**视口宽**（`left: 0; width: 100%`），折叠只改变
   * `--rail-shift`（第三栏平移量）：左缘落在 rail 上，右缘溢出视口的那一段
   * 由 `padding-right` / 面板反向平移收回。盒子宽度一次都不变 → 第三栏自身的
   * 布局不重排（CM6 不重新测量）。
   *
   * 【沉浸模式】恢复竖条改为**浮在第三栏之上**的绝对定位元素（不再占流内的
   * 24px），故 rail 在沉浸模式为 0 —— 第三栏左缘落到 0，**完全贴到最左侧**，
   * 而不是像旧实现那样永远空出 24px 的一条。
   */
  --rail-shift-max: 560px;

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
  /*
   * 【第七十七轮 · 移动端层级修复】`absolute` → `fixed`。
   *
   * 用户原话："在移动端，点击底下的菜单，左边弹出来窗体层次不对，它应当是最高，
   * 结果它在底下一排菜单的下面一层。"
   *
   * 两处毛病叠在一起，缺一不可地都要改：
   *
   *   ① **几何**：`.shell` 在 `.app-main` 里，而 `.app-main.has-tabbar` 有
   *      `padding-bottom: 56px`；`height: 100%` 的子节点只能吃到**内容盒**，
   *      于是抽屉的下缘永远停在底栏上沿 —— 一个像素都伸不到底栏底下。
   *      底栏因此永远是"最后一条露在外面的东西"，读起来就像抽屉被它压住。
   *      改 `fixed` 后 `top/bottom: 0` 按**视口**算，抽屉真正覆盖到底栏下方；
   *      `overflow: hidden` 的祖先**不裁** fixed 后代（它不在包含块链里），
   *      所以不会被 `.shell` / `.app-main` 剪掉。
   *
   *   ② **层级**：`--z-drawer` 是 100，看着够高；但遮罩与底栏当时都写成
   *      `calc(--z-drawer - 1)` = 99，三者里有两个同值，胜负由 DOM 顺序决定，
   *      而底栏渲染在 AppShell 之后。已在 tokens.css 拆成三档独立令牌
   *      （底栏 90 / 遮罩 95 / 抽屉 100）。
   *
   * `fixed` 会顺带把"抽屉贴着视口左缘"这件事固定下来：`.shell` 若在页面滚动
   * 容器里，absolute 的抽屉会跟着滚，fixed 不会。抽屉本来就该像一张从边上
   * 抽出来的纸，钉在视口。
   */
  position: fixed;
  left: 0;
  top: 0;
  bottom: 0;
  width: min(280px, 86vw);
  flex: 0 0 auto;
  min-width: 0;
  display: flex;
  /*
   * 【第七十七轮 · 顺带补上的安全区】抽屉改成 fixed 之后下缘到了**视口底部**，
   * 也就是压在了 iPhone 的 Home 指示条上 —— 而侧栏底部正好是「设置」按钮。
   * 旧实现（absolute 在 `.shell` 里）因为下缘停在底栏上沿，这件事碰巧没暴露。
   *
   * `env()` 在桌面 / 无手势条的安卓上恒为 0，故不需要断点保护。
   */
  padding-bottom: env(safe-area-inset-bottom, 0px);
  z-index: var(--z-drawer, 100);
  /* 进出只动 transform：纯合成层，不触发布局（4.14）。 */
  transform: translateX(-100%);
  transition: transform var(--dur-base, 180ms) var(--ease-standard, ease);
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
  /*
   * 【M3 第 6 批】改为**纵向**：容器内现在是"标签条（34px） + 当前视图"两段。
   *
   * 此前它是横向的（只有一个子结点时横竖无所谓）。标签条作为兄弟节点进来后，
   * 横向会把标签条摆到视图**左边**、占掉 34px 宽 —— 而标签条是一条横跨顶部的
   * 横条。故方向必须显式写成 column，不能依赖"只有一个孩子时的巧合"。
   */
  flex-direction: column;
}

/*
 * ── 三栏的明度阶梯（【第三十六轮】定稿） ─────────────────────────────
 *
 * 三栏各自的底色**必须显式声明**，不能靠"继承 body 的 --c-bg"：第三栏里有
 * 三个不同来源的根节点（EmptyView / 九个管理视图 / 编辑器），只要有一个
 * 忘了写背景，它就会与第二栏撞成同一个颜色，而这种"漏一层"在代码里
 * 完全看不出来。
 *
 * 现行映射（三档语义表面，与主题令牌一一对应）：
 *   第一栏 导航     `--c-surface-2`   相对画布**再退后**一层
 *   第二栏 列表     `--c-bg`          画布本身（卡片是 surface，会浮起来）
 *   第三栏 内容     `--c-surface`     整屏最"实"的一层，视线终点
 *
 * 为什么第三栏最亮：paper 的注释从第一版就写着"卡片 / 正文纯白 #ffffff"，
 * 但落地时编辑器容器自己补了 surface、空态与九个视图却仍是画布色 ——
 * 于是"第三栏为空时"与第二栏是**同一个值**（#f7f6f3），中间只隔 1px 发丝线，
 * 用户实测"第二栏和第三栏配色接近，体验不好"。根因是**层级没有在容器上
 * 表达**，不是边框不够重；再加粗边框只会让三栏看起来像表格。
 *
 * 行业口径：Notion（侧栏灰 / 主区白）、Bear（导航最深 / 阅读面最亮）、
 * Apple Notes、Craft 一致 —— 明度朝内容递增，视线自然落在第三栏。
 * 深色三套按同一映射取令牌（surface-2 比 bg 亮），阶梯方向相反但层级语义
 * 一致，不需要为深浅各写一套。
 */
.shell-mid {
  background: var(--c-bg);
}
.shell-main {
  background: var(--c-surface);
}
/*
 * 单列档哪一栏可见 = **第三栏有没有内容**（编辑器或管理视图）。
 *
 * 【第二十七轮】此前这里只认 `.shell-editor`（编辑器），于是 `/tags`、`/templates`
 * 这些管理视图在 < 600px 时 `.shell-main` 恒为 `display:none` —— 点侧栏
 * 「标签管理」后列表占满屏，管理器一个像素都看不到（实测 390px：
 * `.shell-mid` flex 390×744、`.shell-main` none）。
 *
 * 口径改为 `.shell-main-open`（`mainOpen` = 编辑器 ∨ 九个视图路由）：
 * "第三栏有东西要显示"是**唯一**的判据，不必逐视图再写一遍。
 */
.shell-main-open .shell-main {
  display: flex;
}
.shell:not(.shell-main-open) .shell-mid {
  display: flex;
}

/*
 * 抽屉遮罩。
 *
 * ── 【第五十三轮 · 性能评审】用户问："侧边栏弹出后覆盖在主页上方、主页变暗，
 *    这个功能存在性能问题，请评审是否性能存在问题。我看有的是让主页变模糊，
 *    看看行业标准做法是什么，怎么样性能最好。"
 *
 * 结论：**变暗是这两种做法里便宜的那个，模糊是贵的那个。** 逐条说清：
 *
 *   ① 纯色遮罩（现在这条）= 一层全屏的 alpha 填充。合成器只需要在最后一步把
 *      这一层与下面的内容做一次 blend，**每帧一次全屏 blend，现代移动 GPU 上
 *      基本是免费的**，而且这个层在抽屉滑动的 180ms 里内容是静止的（缓存下来
 *      直接复用），不会重新采样底图。
 *
 *   ② `backdrop-filter: blur()` = 每次重绘都要把底下的像素重新采样一遍
 *      （读回 → 高斯模糊 → 合成）。全屏面积的模糊在安卓中端机上是**抽屉卡顿
 *      的头号原因**：1080×2340 的背景每一帧都要过一遍模糊核，还得为它单独开
 *      一个 backdrop root（会打断已有的合成层，浏览器因此常常被迫整页重绘）。
 *      它只在**小面积**上划算（顶栏 / 一枚按钮 / 一张小卡片），因为模糊的
 *      代价与面积成正比，而"高级感"的收益在面积超过几百像素后就不再增长了。
 *
 *   ③ 行业标准也正是这么分的：Material Design 3 的 modal drawer 用 **scrim**
 *      （黑色 32%，无模糊，且明确写着"不要给 scrim 加模糊"）；iOS 的
 *      `UISheetPresentationController` / `UIContextMenu` 在**全屏**遮罩上只做
 *      变暗，模糊只用于 `UIBlurEffect` 的小控件；Notion / Obsidian / Bear 的
 *      移动端抽屉全是纯色变暗。**没有任何一家给全屏抽屉遮罩做模糊。**
 *
 *   ④ 真正会掉帧的不是遮罩，是"遮罩出现时底下还在滚动"。iOS 的触摸事件会穿透
 *      遮罩落到 body 上，抽屉滑开之后手指仍在滑动 → 底下的列表跟着滚（橡皮筋
 *      回弹），视觉上读作"遮罩在抖"。故这里补 `touch-action: none`：一行声明，
 *      让遮罩自己吃掉手势，零成本。
 *
 * 也就是说：**当前实现已经是最省的那一档**，需要修的只有第 ④ 条。
 *
 * ── 【第七十七轮 · 补两条】────────────────────────────────────────────
 *
 * ⑤ **几何：遮罩也必须 fixed。** 用户这轮报"窗体弹出来，底下一排菜单还亮着"。
 *    遮罩原先是 `absolute; inset: 0`，跟着 `.shell` 走 —— 而 `.shell` 的下缘
 *    在底栏上沿（`.app-main` 有 56px padding），所以遮罩**从来没有盖住过底栏**，
 *    底栏那一排图标一直以满亮度留在屏底。改 `fixed` 后它按视口铺满。
 *
 * ⑥ **层级：不再用 `calc(--z-drawer - 1)`。** 那个表达式与底栏同值（99），
 *    同值只按 DOM 顺序决胜负；底栏在 App.vue 里、排在 AppShell 之后，于是
 *    底栏稳稳压在遮罩上。现在三档各占一个数：底栏 90 < 遮罩 95 < 抽屉 100。
 *
 * 颜色改读 `--scrim-soft`：全站遮罩的颜色从此只有 tokens.css 一处定义，
 * 前几轮"有的 35%、有的 45%、有的写成 rgba()"的离散状态一并收口。
 */
.shell-mask {
  position: fixed;
  inset: 0;
  background: var(--scrim-soft, rgb(0 0 0 / 35%));
  z-index: var(--z-scrim, 95);
  /* 手指落在遮罩上时不要穿透到底下的列表（见上面第 ④ 条）。 */
  touch-action: none;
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
 * 沉浸模式的恢复入口：左侧贴边的**页签**（第九版，版本史见模板处）。
 *
 * 结构只有两层：外层 `.shell-rail` 是固定的命中区（44 × 72，`position: absolute`），
 * 内层 `.shell-rail-tab` 才是被看见的那个东西。命中区比可见体大得多，是为了让
 * "贴着屏幕最左缘"这条 Fitts 定律优势真正成立 —— 鼠标往左甩不会打空。
 *
 * 三条硬性要求（历版不变）：
 *   ① **不要边框**（指 `border-right` 那种"栏的分隔线"）：它是一条停靠把手，
 *      不是一栏。旧实现让左侧凭空多出一条贯通竖线，像"还有一栏没收干净"；
 *   ② **不占流内空间**：旧实现是 `flex: 0 0 24px` 的流内元素，第三栏因此永远
 *      左移 24px（用户报的"第三栏没有完全平移到最左侧"就是它）；
 *   ③ **常态极轻**：它的作用是"存在"，不是"显示信息"。
 */
.shell-rail {
  position: absolute;
  left: 0;
  top: 50%;
  transform: translateY(-50%);
  width: 44px;
  height: 72px;
  /* 高于第三栏（第三栏 z-index 为 auto），低于抽屉（--z-drawer）。 */
  z-index: var(--z-sticky, 10);
  display: flex;
  align-items: center;
  justify-content: flex-start;
  padding: 0;
  border: 0;
  background: transparent;
  color: var(--c-muted);
  cursor: pointer;
}

/*
 * 本体：常态 6 × 48 的贴边竖条，hover 长成 34 × 48 的页签。
 *
 * 宽度**从右往左长**（`left: 0` + 只改 `width`），不是以中线向两侧张：它贴在
 * 屏幕最左缘，居中张开会有一半行程落在视口外，看起来像"没长出来"。
 *
 * 只过渡 `width / border-radius / background-color / box-shadow` 四个属性，
 * 且都在同一个盒子上 —— 把手是绝对定位的固定尺寸热区的子元素，几何变化不影响
 * 任何兄弟节点（正文在另一条流里，一个像素都不动），因此不触发布局。
 *
 * **没有 `backdrop-filter`**：6px 宽的东西后面什么也看不见，模糊既不产生体积感
 * 也不产生可读性，只让合成器每帧多采样一次底图。前几版把"玻璃"当成高级感的
 * 来源，在这个面积上是纯粹的 GPU 开销。
 */
.shell-rail-tab {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex: 0 0 auto;
  /*
   * 【第十轮 · 性能审查】宽度**恒定 34px**，常态只靠 `clip-path` 露出左边 6px。
   *
   * 原来是 `width: 6px` ↔ `34px` 加 160ms 过渡 —— `width` 是布局属性，
   * hover 一次就逐帧重排。把手是贴边的小控件，范围虽小，但它是全站
   * 最后一处"动画布局属性"的残留；统一改成可插值的 `inset()` 裁剪
   * （两端都写 inset，不能用 `none`，否则按 css-masking-1 取离散值 ⇒ 瞬跳），
   * 只重绘、零布局。命中区由外层 `.shell-rail` 提供，被裁区域本来就不接事件。
   */
  width: 34px;
  height: 48px;
  border-radius: 0 10px 10px 0;
  clip-path: inset(0 28px 0 0);
  /* `--c-muted` 的 30%：在 6 套主题里与正文底色都有明确明度差，是"一眼能看见、
   * 又不构成一条边"的位置。`--c-border` 太淡（44 轮被判"太淡"），实色太抢
   * （47 轮被判"屏上最亮的一块"）。 */
  background: color-mix(in srgb, var(--c-muted) 30%, transparent);
  color: var(--c-muted);
  transition:
    clip-path var(--dur-fast, 120ms) var(--ease-standard, ease),
    background-color var(--dur-fast, 120ms) var(--ease-standard, ease),
    box-shadow var(--dur-fast, 120ms) var(--ease-standard, ease);
}

/*
 * 图标：常态完全不可见（6px 宽也放不下 16px 字形），hover 才淡入。
 *
 * 图标是 `PanelLeftOpen` —— "把左侧栏显示出来"。这是本按钮做的事，也是
 * VS Code / Obsidian / JetBrains 里同一个动作的同一个图标（语义论证见模板注释）。
 */
.shell-rail-ico {
  opacity: 0;
  /* 【第十四轮】旧写法 `opacity 120ms var(--transition)` 展开成 `120ms 200ms`
     —— 第二个时间值被解析成 **delay**，图标淡入凭空晚 200ms。时长/缓动各用
     各的令牌，不再让 `--transition`（时长）冒充缓动。 */
  transition: opacity var(--dur-fast, 120ms) var(--ease-standard, ease);
}

.shell-rail:hover .shell-rail-tab,
.shell-rail:focus-visible .shell-rail-tab {
  clip-path: inset(0 0 0 0);
  background: var(--c-surface);
  color: var(--c-text);
  /* 一层浅影 + 内发丝环：页签是"从边上抽出来的一张纸片"，需要一条边界和
   * 一丁点浮起。不要多余的光（历次被否的都不是缺光，而是光太多）。 */
  box-shadow:
    inset 0 0 0 1px var(--c-border),
    0 2px 8px rgb(0 0 0 / 10%);
}
.shell-rail:hover .shell-rail-ico,
.shell-rail:focus-visible .shell-rail-ico {
  opacity: 1;
}

/* 键盘聚焦要有可见轮廓（4.13 要求焦点圈可见）。
 * `outline-offset` 取**负值**：把手贴着 `left: 0`，正偏移画在盒子外面的那圈
 * 左边会被视口边界裁掉，看起来像"焦点圈缺一边"。 */
.shell-rail:focus-visible {
  outline: 2px solid var(--c-accent);
  outline-offset: -2px;
  border-radius: 8px;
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

/* ── 840–1080px：Tablet Landscape —— 双栏 + 侧边栏可固定 ──────────────── */
/*
 * 【第六十一轮 · 实测致命缺陷】**上界必须写出来**。
 *
 * 这里原本只有 `min-width: 840px`，注释却写着"本档只加 840px 特有的『侧边栏
 * 可固定』（4.4.4：**840–1080px**…）"—— 也就是**文档写了区间、代码漏了上界**。
 *
 * 后果不是"多一条无用规则"，而是桌面端布局被整条打坏，且**刷新不恢复**：
 *   · `.shell-pinned .shell-side` 的特异性是 (0,2,0)，高于下方 Desktop 块的
 *     `.shell-side` (0,1,0) —— 两条都命中 ≥1081px 时，先写的反而赢；
 *   · 于是桌面档的第一栏从 `position: absolute` 变回 `position: relative`，
 *     重新**占据流内空间**；而第二、三栏是绝对定位（`left: 240px` / `left: 0`），
 *     三栏当场合成一团：第一栏被压成一窄条、列表与正文叠在它下面；
 *   · `pinned` 存在 localStorage（`ui:sidebar-pinned`），所以**退出重进、
 *     重启浏览器都回不到正常布局** —— 用户只能手动点一次"取消固定"才救得回来，
 *     而固定按钮在桌面档根本不显示。
 *
 * 复现路径就是用户报的那条：桌面 → 缩到平板宽（在那一档点了"固定"，或此前
 * 点过）→ 再放大回桌面 → 第一栏坏掉。
 *
 * 修法：把区间写全。桌面档的侧栏形态**只由**下方 1081 块决定。
 */
@media (min-width: 840px) and (max-width: 1080px) {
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
  /*
   * 【第十二轮】右侧停靠区**在桌面档需要预留的宽度** = 停靠条 + 面板 320。
   *
   * 只有 ≥ 841px 才有停靠条（更窄时面板是底部抽屉、不占横向空间），
   * 故这个变量**只在本断点块里给出**：移动 / 平板档它不存在，
   * `var(--panel-reserve, 0px)` 取缺省 0 —— 窄宽左移算法在小屏自动退化为
   * "靠左"，不需要再写一条媒体查询去关掉它。
   *
   * ⚠️ **必须写在一条真实规则里，不能直接裸放在 @media 下**。
   * CSS 规范：`@media` 块内只允许出现**规则与 at-rule**，不允许直接出现
   * 声明 —— `--x: v` 是一条声明，裸放会让 lightningcss 在 minify 阶段报
   * `Invalid qualified rule`（Vite 8 用 lightningcss 压缩 CSS）。
   * 挂在 `.shell` 上还有一个好处：与 `--rail-shift` 同一宿主，
   * `.body-main` 等后代都能继承到。
   *
   * 【第三十一轮】与 `.panel-zone.zone-open` 的宽度**同源**
   * （`calc(320px + var(--tap-min))`，见 NoteEditorView 的同名规则）：
   * 此前把 348（= 停靠条 28 + 面板 320）写死，而停靠条早在触摸目标整改
   * （4.5）后改用 `--tap-min`（桌面档 36）⇒ 预留比实际停靠区窄 8px，
   * 折叠 / 沉浸态下信息面板会盖住正文列右缘 8px（实测 overlap=+8）。
   * 改成同源表达式后，"正文右缘贴面板左缘"在两种状态下都严格成立。
   */
  .shell {
    --panel-reserve: calc(320px + var(--tap-min));
  }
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
    /*
     * 【第八十轮 · 折叠动画的真正修法】**未折叠态也必须显式写 `inset(0 0 0 0)`**。
     *
     * 此前这里只有 `clip-path: none`（默认值），折叠态才写 `inset(0 184px 0 0)`。
     * 而 `none` ↔ `inset()` 之间**不可插值**（css-masking-1 规定一侧为 `none` 时
     * 取离散值），于是 `transition: clip-path` 形同虚设 —— 实测点下折叠按钮，
     * 第一帧采到的 clip-path 就已经是终态 `inset(0px 184px 0px 0px)`，整段
     * 采样里一动不动。用户看到的"瞬间跳变"就是这个，与时长设多少无关。
     *
     * 两端都是 `inset()` 才落在可插值区间，240ms 的裁剪收拢才成立。
     * 同时 `inset(0 0 0 0)` 与 `none` 视觉完全等价，不影响未折叠态。
     */
    clip-path: inset(0 0 0 0);
    transition: none;
    box-shadow: none;
  }
  .shell-collapsed .shell-side {
    clip-path: inset(0 184px 0 0);
  }
  /*
   * 【第七十八轮 · 折叠平滑度】`clip-path` 也要跟 `transform` 同一条过渡。
   *
   * 此前这一档只有第三栏（`.shell-main`）写了 160ms 的 `transform` 过渡，
   * 而左栏的裁剪与中栏的平移都是瞬时 —— 折叠一次，三个栏位"一半在滑、一半
   * 已跳到位"，观感就是用户说的"太生硬"。`clip-path` 的 `inset()` 是可插值
   * 的，且只在合成阶段生效，不产生逐帧 layout，代价与 transform 同量级。
   *
   * 时长 / 曲线与 `.shell-main` 那条**必须一致**（160ms + 同一条 cubic-bezier），
   * 否则三栏会互相错拍。
   */
  .shell-side {
    transition: clip-path var(--dur-slow, 240ms) var(--ease-standard, ease);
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
    /* 用 `inset(0)` 而不是 `none`：与未折叠态同一形态，进出沉浸模式时仍可插值。 */
    clip-path: inset(0 0 0 0);
  }

  /* ② 中间栏 */
  /*
   * 【第三十六轮】管理视图态收起第二栏（含其 320px 占位），把主区让给视图。
   * `display: none` 而非 `width: 0`：后者仍参与 flex 计算，且内部滚动容器会
   * 留下一道不可见的可滚区域（滚动事件仍会被它接住）。
   */
  .shell-view .shell-mid {
    display: none;
  }
  .shell-mid {
    position: absolute;
    left: 240px;
    top: 0;
    bottom: 0;
    width: 320px;
    flex: 0 0 320px;
    transform: translateX(0);
    /*
     * 【第七十八轮】与第三栏同一条过渡：折叠时中栏要"跟着左栏一起滑过去"，
     * 而不是先瞬移再等左栏的裁剪。参数与 `.shell-main` 那条严格一致。
     */
    transition: transform var(--dur-slow, 240ms) var(--ease-standard, ease);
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
    position: absolute;
    left: 0;
    top: 0;
    bottom: 0;
    width: 100%;
    flex: none;
    transform: translateX(var(--rail-shift, 0px));
    /*
     * 【第十二轮 · 平滑度】折叠改为 **160ms 的 transform 过渡**。
     *
     * 瞬时跳变本身就会被读成"抖"：眼睛跟不上位移，看起来像闪了一下。
     * 160ms 是侧栏收放的通行值（VS Code 100–200ms、Material 动效规范里
     * "大范围位移"一档），再长会让人等、再短看不出运动。
     *
     * 关键前提：这条过渡是**安全的**，因为上面的 ⑥ 已经把条内补偿全部换成
     * transform —— 全程只有 transform 在动，没有宽度 / padding 参与，
     * 不产生逐帧 layout（这与第 22 条砍掉的"150ms 宽度动画"是两回事：
     * 那个每帧都在重排正文，这个一帧都不排）。
     */
    transition: transform var(--dur-slow, 240ms) var(--ease-standard, ease);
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
  /*
   * ④ 正文列：**宽度 = min(舒适宽度, 可见宽)**，位置恒为**可见区左缘**。
   *
   * 盒子左缘经 `--rail-shift` 平移后正好落在 rail 上（= 可见区左缘），故正文列
   * 不需要任何位移补偿 —— `transform: none` 就是"居左"。
   *
   * 折叠两栏时可见宽变大，`min()` 的两个分支给出两种不同的代价：
   *   · 折叠前后**都能给得起** 800px → 宽度恒为 800，只有盒子的 transform 变了
   *     → **纯合成层移动，零重排**（这正是要争取的性能目标）；
   *   · 折叠前给不起、折叠后给得起 → 宽度从"可见宽"变成 800px，**必须重排一次**
   *     —— 这是用户明确要求的语义（"窄宽重新计算发现可以达到舒适宽度了，
   *     则一边移动一边重排重绘"），不是缺陷。
   *
   * 【为什么不再做居中补偿】旧实现把正文列按 `(max − shift) / 2` 居中补偿，
   * 代价是折叠后正文跑到了一块"更宽的画布"的正中间 —— 用户实测反馈是
   * "折叠后正文位置不对"。行业口径（Bear / Obsidian / Notion 折叠侧栏后）
   * 正文是**跟着左缘走**的：内容块与标题栏、工具栏的左对齐关系保持不变，
   * 居左才有"整体平移"的观感，居中反而像换了一个布局。
   */
  .shell-main :deep(.body-main) {
    flex: 0 0 auto;
    min-width: 0;
    width: min(var(--narrow-width), calc(100% - var(--rail-shift, 0px)));
    transform: none;
    /*
     * 【第十二轮】窄宽模式的**左移量**（用户给定的算法，写死在此）：
     *
     *   可用宽 W = 100% − rail-shift；窄宽 C = --narrow-width(800)；
     *   面板预留 P = --panel-reserve（= 停靠条 + 面板 320，与
     *   `.panel-zone.zone-open` 同源，见上方变量定义处）。
     *
     *   · C + P < W  →  左移 (W − P − C)：正文右缘正好贴住信息面板左缘，
     *                    面板展开时**不遮正文**（这才是"给面板留位置"的意义）；
     *   · C + P ≥ W  →  左移 0：留给面板就挤不下正文了，正文直接靠最左，
     *                    面板按既有的覆盖式浮在正文之上（4.14.1 的口径）。
     *
     * 合起来就是一行 `max(0px, W − P − C)` —— 两种情况由 max 自动分流，
     * 不需要 JS 分支，也就不需要等一次响应式往返（零额外重排）。
     *
     * 【为什么不按"面板当前是否展开"来算】展开与否会变 → 开合面板时正文会
     * 左右跳一下，那正是要避免的抖动。预留是**常量**，故面板开合**正文一动不动**。
     *
     * 【内外边距的处理】C 用的是**含内边距的盒宽** 800（正文左右各 16px 在盒内），
     * P 用的是**含停靠条的整个停靠区**。故"紧贴"= 盒右缘与面板左缘相接，
     * 视觉上的间隙由正文自身的 16px 右内边距提供 —— 不额外加 margin，
     * 否则实际间隙会变成 16+gap，与"紧贴"的意图不符。
     *
     * 【第十三轮 · 算法确认】移动量**不依赖窄宽设定 C**：折叠两栏时
     * W 增加 Δ、margin-left 增加 Δ、画布 transform 左移 Δ —— 三者抵消，
     * 正文列在屏幕坐标系中**纹丝不动**。正文右缘恒在 `100% − P`（面板左缘），
     * 只依赖 P。C 只决定正文列的**宽度**（`min(C, W)`），不决定位置。
     */
    margin-left: max(
      0px,
      calc(100% - var(--rail-shift, 0px) - var(--panel-reserve, 0px) - var(--narrow-width))
    );
    /*
     * 【第三十一轮】左移必须与画布平移**逐帧同步**。
     *
     * 折叠 / 沉浸切换时 `--rail-shift` 一变：画布（`.shell-main`）走 160ms
     * transform 过渡，而上面这条 `margin-left` 是**布局属性、默认瞬时生效**。
     * 实测（probe-anim，关掉 reduced-motion 后逐帧采样）两者错开一帧：
     *   · 折叠左栏：正文列先瞬跳 +76px，再随画布滑回位；
     *   · 进沉浸模式：先瞬跳 +452px（文本列右缘瞬间超出屏幕 212px），再滑回。
     * 用户看到的就是"折叠时正文跳一下"。
     *
     * 给 margin-left 补一条与画布**同曲线、同时长**的过渡即消除跳变：
     * 两个量逐帧相加，合成一次平滑位移。选 transition 而不是把左移改写
     * 成 transform —— transform 里的百分比参照**元素自身**宽（800），
     * 而本条 100% 参照**包含块**（`.body` = 画布宽），同一个表达式换到
     * translateX 里语义就变了；且 transform 会篡夺 `.body-main` 内绝对
     * 定位后代（CM6 浮层）的包含块。margin-left 过渡不改变布局模型，
     * 宽度恒定也不重折行（CM6 的 ResizeObserver 只看尺寸、不看位置，
     * 不会重新测量），代价只是 160ms 内每帧一次小布局。
     *
     * 已知取舍：拖动窗口边缘时可用宽连续变化，左移会带 ≤160ms 的缓动跟随
     * （仅在"左移量 > 0"的宽档可见）—— 折叠是刻意且高频的动作，优先保它。
     */
    /*
     * 【第十轮 · 性能审查】**不给 margin-left 做过渡**。
     *
     * 实测（CDP Performance.getMetrics，1440×900，rAF 逐帧计数，
     * `tmp/r84-perf.mjs` / `tmp/r84-bisect.mjs`）：折叠第一栏时 LayoutCount
     * **16 次**、LayoutDuration 2.9ms；把布局属性过渡全部关掉后是 **2 次 /
     * 0.46ms**；打开属性面板更极端 —— 17 次 / **39.1ms** → 禁掉布局属性过渡后
     * 4.1ms。逐帧重排 100% 来自 `margin-left` / `width` / `border-radius`
     * 这三条过渡，`clip-path` 只重绘、不重排（bisect 的 NO_PAINT 组证明）。
     *
     * 行业口径（web.dev「Avoid animating layout properties」/ Material 3
     * motion）：过渡只允许 `transform` 与 `opacity`，二者在合成层执行；
     * 需要改变布局时应当**一次提交布局，再动画合成层**（FLIP /
     * View Transitions 都是这个思路），而不是让浏览器在 240ms 里逐帧重排。
     *
     * 故这里让位置补偿在状态切换的那一帧一次到位；240ms 的视觉平滑由
     * `.shell-main` / `.shell-mid` / `.panel-zone` 的 transform（合成层）与
     * `.shell-side` 的 clip-path（重绘）承担，正文行的宽度一次都不变，
     * CM6 不重新测量。已知取舍：位置补偿与画布缓动在首帧有一帧错拍，
     * 这是"零逐帧重排"必须付的代价；不做 JS FLIP 是因为给 `.body-main`
     * 常驻 transform 会篡夺其内部 CM6 浮层的包含块（见下方 ④ 的注释）。
     */
    transition: none;
  }
  /*
   * 铺满态（用户点了宽度缩放按钮 / 双栏模式）：宽度 = 可见宽，**随折叠重排**。
   *
   * 这是"铺满"的定义本身要求的：铺满 = 占满分配给笔记区域的最大宽度，
   * 可见宽变了，铺满的结果必然跟着变。故这里不做"宽度恒定"的妥协。
   */
  /*
   * 铺满态：占满可见宽，**不左移**（算法的前提"窄宽且未占满"已不成立）。
   * 双栏（分屏）同理 —— 两栏按比例平分可见宽，没有"居中窄栏"这一档。
   */
  .shell-main :deep(.body-main.body-full) {
    width: calc(100% - var(--rail-shift, 0px));
    margin-left: 0;
  }
  /*
   * 空态（一篇笔记都没有时）：与正文列同一口径 —— 宽度取可见宽、位置居左，
   * 由它自己的 `align-items / justify-content: center` 在**可见区内**居中。
   * 少了这条，`.empty` 会撑满整个盒子（比可见区宽出 rail），文字中心偏右
   *  rail/2 —— 就是用户报的"空状态提示不居中，偏了"。
   *
   * 【第二十三轮】**第三栏里所有空态都要登记在这里**，此前只登记了 `.empty`
   * （编辑器空态）一个：任务 / 回收站 / 标签 / 模板 / 附件 / 日历 / 图谱七个
   * 视图的空态各自 `align-items: center`，但它们的**包含块是整个盒子**，
   * 于是全都按"盒子中心"居中 —— 比可见区中心偏左 rail/2（全展开时 280px），
   * 表现为"提示不居中、跑到了左边"。
   *
   * 根因是同一条（固定画布 + 平移，见本文件顶部），故修法也只能是同一条：
   * **不给空态整盒宽**，只给可见宽。新增视图时把它的空态类名加进这个列表。
   */
  /*
   * `flex: 1 1 auto` **不能写成 `0 0 auto`**：空态的垂直居中靠的是它自己的
   * `justify-content: center`，而那只在元素**占满剩余高度**时才成立 ——
   * 高度缩到内容高的话，文字会贴在顶部，水平方向再怎么居中也没用。
   *
   * 【第二十五轮】width 从 `calc(100% - var(--rail-shift))` 改回 `100%`：
   * 该规则写于第二十三轮，当时**视图根尚未收敛**，`100%` 相对 `.shell-main`
   * （固定画布，比可见区宽出 rail-shift）取到"整盒宽"，减一次 rail-shift
   * 正好是可见宽。而本轮九个视图根已按同一口径收敛（见下方桌面档块的
   * 视图根登记表）—— 再减一次就是**双重扣减**：`.tv-empty` 实测宽 480
   * （应为 1040），且 flex item 有显式 width 后不被 stretch、贴可见区左缘
   * 显示，文字中心从可见区中心 1080 偏到 800（acc-ui17 第 7 条实测）。
   * 父（视图根 / `.body-main`）都已收敛 ⇒ 这里取全宽即是可见宽。
   *
   * 【第二十八轮】上面那次"一起改回 100%"对**七个视图空态**成立，对
   * `.empty`（编辑器空态）**不成立** —— 它的包含块不是视图根，而是
   * `.shell-main` 本身（EmptyView 是 router-view 的组件根，中间没有别的
   * 盒子），而 `.shell-main` 是**固定画布、从未收敛**。于是取 100% 得到的是
   * 整盒宽（比可见区宽出 rail-shift），文字中心偏右 rail/2：1600 档实测
   * 盒内中心 1360、可见区中心 1080（偏 280px），用户报的"空态提示又不居中"
   * 就是它。故 `.empty` 必须**单独一条**，在它自己身上减一次。
   */
  .shell-main :deep(.empty) {
    flex: 1 1 auto;
    min-width: 0;
    min-height: 0;
    width: calc(100% - var(--rail-shift, 0px));
  }
  /*
   * 【第七十六轮】`.cal-empty` 已从这一组里移除。
   *
   * 这条规则的作用是"让空态占满剩余高度，好让 `justify-content: center` 把它
   * 垂直居中"。对 `.tv-empty` / `.tr-empty` / `.tg-empty` / `.gv-empty` /
   * `.at-empty` 都成立 —— 它们所在视图的主体就是空态本身。
   *
   * 但日历不一样：主体是**月网格**，空态只是网格下方的一句说明 + 一个入口。
   * 留在这一组里时它 `flex: 1 1 auto` 会与网格抢剩余空间（实测各分 148px，
   * 网格只有 676px 高、下面白白空一片），而且因为特异性更高，CalendarView
   * 里写 `flex: 0 0 auto` 根本不生效 —— "本地改了没反应"的坑就在这里。
   */
  .shell-main :deep(.tv-empty),
  .shell-main :deep(.tr-empty),
  .shell-main :deep(.tg-empty),
  .shell-main :deep(.gv-empty),
  .shell-main :deep(.at-empty) {
    flex: 1 1 auto;
    min-width: 0;
    min-height: 0;
    width: 100%;
  }

  /* ⑤ 面板停靠区贴可见区右缘：折叠只让它跟着平移，绝不掉出屏幕。 */
  .shell-main :deep(.panel-zone) {
    transform: translateX(calc(-1 * var(--rail-shift, 0px)));
    /* 与第三栏同一条曲线：面板跟着栏一起移动，不出现"栏先动、面板后追"。 */
    transition: transform var(--dur-slow, 240ms) var(--ease-standard, ease);
  }

  /*
   * ⑥ 【第十二轮 · 平滑度】条内元素的补偿**一律改走 transform**。
   *
   * 旧写法是给三条 bar 加 `padding-right: var(--rail-shift)` —— 那是**布局属性**：
   * 每折叠一次，标题栏 / 工具栏 / 状态栏各自重新排版一次，而盒子的平移是合成层
   * 的、瞬时完成的，两者错开一帧 → 用户实测的"变宽后有明显抖动 / 重影"。
   *
   * 新写法三处各取所需，全部只改 transform：
   *   · 工具栏：整排`居中`，相对盒子中心差 rail/2 → `translateX(-rail/2)`；
   *   · 标题栏右侧图标组、状态栏右段：贴在盒子右缘，相对可见区右缘差 rail
   *     → `translateX(-rail)`。
   * 三者都是纯合成层，与盒子的平移**同一条动画曲线**，观感是一整块在移动
   * （VS Code 折叠侧栏、Notion 折叠侧栏都是这个观感），且过程中零重排。
   */
  /*
   * ╔══════════════════════════════════════════════════════════════════╗
   * ║ 【第十三轮】**右缘补偿登记处** —— 新增任何"贴右 / 撑满"元素都必须 ║
   * ║ 在这里登记，否则它在折叠状态下会偏出屏幕。                        ║
   * ╚══════════════════════════════════════════════════════════════════╝
   *
   * 根因（一次性说清，避免以后重复踩）：
   *
   *   第三栏盒子 `.shell-main` 是**固定画布**：宽度恒为盒子宽（视口 − 24），
   *   靠 `translateX(var(--rail-shift))` 平移，让左缘落在可见区左缘。
   *   于是**盒子比可见区宽出 `--rail-shift`**（全展开 560px），
   *   盒子右缘的那一段永远在屏幕外。
   *
   *   盒子坐标系里有两种元素：
   *     · **左对齐** —— 从盒子内 x=0 起排，而 x=0 正是可见区左缘 ⇒ **天然正确**，
   *       不需要任何补偿；
   *     · **贴右 / 撑满 / 被 flex 推到行末** —— 会以"盒子右缘"为界 ⇒ **必然偏出
   *       屏幕**，必须补偿。
   *
   * 补偿手段**只能是 `translateX(-rail)`**（合成层，零重排），不能用
   * `padding-right` / `width`：那两个是布局属性，会与盒子的 transform 过渡
   * 错开一帧，正是第十二轮修掉的"折叠抖动"。
   *
   * 因此规则有两条，缺一不可：
   *   ① **贴右元素**：`position: absolute; right: <padding>` +
   *      `transform: translateX(calc(-1 * var(--rail-shift, 0px)))`；
   *   ② **流内元素**：一律**不得**依赖盒子右缘 —— 不得用 `space-between`
   *      把最后一项推到行末、不得给标题 `flex: 1` 把后续兄弟顶到行末。
   *      流内容全部**左对齐连续排布**，位置由内容决定、与折叠状态无关。
   *
   * 补偿量只有两种：
   *   · **居中**元素 → `−rail/2`（盒子中心与可见区中心差半个 shift）；
   *   · **贴右**元素 → `−rail`（盒子右缘与可见区右缘差一整个 shift）。
   *
   * 已登记（改这里时同步更新本列表 + m31 的 W16 判据）：
   *   · `.tb-row`      工具栏按钮排（居中 → −rail/2）
   *   · `.ro`          标题栏「预览中（只读）」（居中 → −rail/2）
   *   · `.st`          状态栏「已保存 / 正在保存 / 未保存」（居中 → −rail/2）
   *   · `.title-right` 标题栏右侧图标组（贴右 → −rail）
   *   · `.st-right`    状态栏右段（版本号 / 备份出口，贴右 → −rail）
   *   · `.panel-zone`  信息 / 属性面板停靠区（贴右 → −rail）
   *   · `.body-main`   正文列（宽度 = min(舒适宽, 可见宽)，等效于不越界）
   */
  .shell-main :deep(.tb-row) {
    position: absolute;
    top: 0;
    bottom: 0;
    left: 12px;
    right: 12px;
    transform: translateX(calc(-0.5 * var(--rail-shift, 0px)));
  }
  /*
   * 【第十三轮】**居中标签**的补偿（−rail/2）。
   *
   * `.ro` 与 `.st` 的基础态是 `left: 50% + translateX(-50%)`（见 NoteEditorView），
   * 这里的 `−50%` 必须与它们**合成**写 —— 只写 `−0.5 × rail-shift` 会丢掉
   * "自身一半"那一截，标签会右偏半个自身宽度。
   *
   * 两个标签都是用户明确要求还原的"居中"语义：折叠两栏后它们仍停在可见区
   * 正中间，而不是被盒子多出来的那一段推出屏幕。
   */
  .shell-main :deep(.ro),
  .shell-main :deep(.st) {
    transform: translateX(calc(-50% - 0.5 * var(--rail-shift, 0px)));
    /* 与第三栏同一条曲线：标签跟着栏一起移动，不出现"栏先动、标签后追"。 */
    transition: transform var(--dur-slow, 240ms) var(--ease-standard, ease);
  }
  .shell-main :deep(.title-right) {
    position: absolute;
    top: 0;
    bottom: 0;
    right: 12px;
    margin-left: 0;
    transform: translateX(calc(-1 * var(--rail-shift, 0px)));
  }
  .shell-main :deep(.st-right) {
    position: absolute;
    top: 0;
    bottom: 0;
    right: 12px;
    margin-left: 0;
    transform: translateX(calc(-1 * var(--rail-shift, 0px)));
  }

  /* ⑦ 正文/预览列**不再单独补偿**：它们的容器 `.body-main` 已经整体居中了。 */
  .shell-main :deep(.cm-host),
  .shell-main :deep(.np-body.narrow) {
    transform: none;
  }

  /*
   * ⑧ 铺满态（全屏预览）：**不得再给内容列加宽度上限**。
   *
   * 可见宽由 `.body-main` 那条 `width: min(舒适宽, 100% − rail-shift)` 独占表达
   * （它就是"分配给笔记区域的可见宽"），铺满态只需把内容列的 800px 上限摘掉。
   *
   * 【踩过的坑 · 必须记下来】这里原先写的是"给内容列加一条 max-width，值取自
   * 一个等于 `calc(100% - 536px)` 的变量" —— **自定义属性里的百分比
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
    margin-left: 0;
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
/*
 * **新增视图时必须往这里加一行**（第 5 批的任务 / 看板 / 日历 / 图谱 / 回收站 /
 * 标签 / 模板 / 附件 / 导入导出，第 6 批的设置页）—— 漏加的后果是该视图按
 * shrink-to-fit 收缩，表现是"这一栏比该有的宽度窄一截"，且不随窗口变化，
 * 极易被误判成别的问题。
 */
.shell-side > .side,
.shell-mid > .list,
.shell-main > .list,
.shell-main > .editor,
.shell-main > .tasks,
.shell-main > .cal,
.shell-main > .graph,
.shell-main > .trash,
.shell-main > .tags,
.shell-main > .tpl,
.shell-main > .att,
.shell-main > .tr {
  flex: 1 1 auto;
  min-width: 0;
  /* 纵向容器里"吃满剩余高度"靠的是这一条，缺了它会按内容高度撑开、溢出。 */
  min-height: 0;
}

/*
 * ── 【第二十五轮】第三栏各视图根：宽度收敛到**可见宽** ──────────────────
 *
 * 根因（一次说清，避免再按"某个视图的样式写错了"去修）：
 *
 *   `.shell-main` 是**固定画布**：宽度恒为 `100%`（视口宽），靠
 *   `translateX(var(--rail-shift))` 平移让左缘落在轨道（rail）上。于是
 *   **盒子比可见区宽出 rail-shift**（全展开 560px），盒子右缘那一永在
 *   屏幕外。编辑器靠两件事适配：内容列 `.body-main` 按可见宽收敛 +
 *   右缘元素逐条登记 transform 补偿（见上方桌面档块的"右缘补偿登记处"）。
 *
 *   而第 5 批接入的九个视图**两件事都没有**：视图根是 `.shell-main` 的
 *   flex item，默认 stretch 成盒子宽 ⇒ 整片右缘落在屏幕外。用户实测的
 *   "内容超出屏幕"全部是它 —— 标签管理的编辑/删除按钮、模板管理的新建
 *   按钮、附件管理的操作按钮，一个都点不到（实测右缘在 2131 / 2144px，
 *   视口只有 1600px），看起来就是"这个管理页没有功能"。
 *
 * 修法与既有的空态收敛（`.tv-empty` 等八条，见上方桌面档块）**同一条**：
 * 给可见宽，而不是给每个视图补一套右缘补偿 —— 后者要把九个视图里所有
 * 贴右元素逐一找出来登记，漏一个就复发一次，而根因始终是同一个。
 *
 * 【第十轮 · 性能审查】宽度**不做过渡**，在状态切换那一帧一次提交。
 *
 * 原先这里给 `width` 配了与画布 transform 同曲线、同时长的 240ms 过渡，
 * 目的是让右缘"始终钉在可见区右缘"。代价是每帧一次布局：这 9 个视图根
 * 与标签条都是横跨整屏的容器，逐帧重排会连带它们内部的全部子节点。
 * 实测这部分与 `.body-main` 的 margin-left 过渡合起来，折叠一次产生
 * 16 次 LayoutCount（其中 14 次是纯动画带来的），打开属性面板 39.1ms。
 *
 * 现在去掉过渡后：布局一次到位，右缘在这一帧可能有瞬态，但随后的
 * 240ms 位移完全由 `.shell-main` 的 transform（合成层）承担。
 * 见 `.body-main` 处那条长注释里的行业口径与取舍。
 *
 * 只在桌面档给：≤1080px 时 `.shell-main` 是弹性布局里的正常一栏，
 * `--rail-shift` 不参与其宽度（AppShell 的 railShiftState 在窄档置 0，
 * 同一条口径）。
 *
 * **不含 `.editor`**：编辑器的标题栏 / 工具栏 / 状态栏横跨整个画布、
 * 右缘元素已按"贴右 → −rail"登记过补偿；把编辑器根也收敛到可见宽会
 * 让那些补偿**反向超调**（多移一整个 rail）。编辑器维持既有机制。
 */
@media (min-width: 1081px) {
  .shell-main > .tasks,
  .shell-main > .cal,
  .shell-main > .graph,
  .shell-main > .trash,
  .shell-main > .tags,
  .shell-main > .tpl,
  .shell-main > .att,
  .shell-main > .tr {
    width: calc(100% - var(--rail-shift, 0px));
    /* 布局一次提交，逐帧位移交给父级 .shell-main 的 transform（第十轮性能审查）。 */
    transition: none;
  }
  /*
   * 标签条（TabBar）同一条理由：它是 `.shell-main` 的第一个子节点，
   * 横跨整个画布。它自带 `overflow-x: auto`，超出部分靠滚动够得着，
   * 但滚动条被隐藏（`scrollbar-width: none`）—— 收敛到可见宽后，
   * 未放不下的标签仍可横向滚动，而放得下的部分不再有 560px 的盲区。
   */
  .shell-main > .tb {
    width: calc(100% - var(--rail-shift, 0px));
    /* 布局一次提交，逐帧位移交给父级 .shell-main 的 transform（第十轮性能审查）。 */
    transition: none;
  }
}

/*
 * 4.13：减动效下把手不做形变过渡（P194 的降级判据钉着这一段）。
 *
 * 【第十二轮】块内补 full 覆盖：媒体查询的条件是**系统**偏好，而用户可以在
 * 设置 → 外观 里选「完整动画」把它覆盖掉。不补这两条时，"系统 reduce + 用户
 * 明确选了完整动画"下把手仍然硬切 —— 正是用户反复说的"改了还是没动画"。
 * 主规则的两条 transition 在这里原样复述一遍，数值不另立。
 */
@media (prefers-reduced-motion: reduce) {
  .shell-rail-tab,
  .shell-rail-ico {
    transition: none;
  }
  :root[data-motion='full'] .shell-rail-tab {
    transition:
      clip-path var(--dur-fast, 120ms) var(--ease-standard, ease),
      background-color var(--dur-fast, 120ms) var(--ease-standard, ease),
      box-shadow var(--dur-fast, 120ms) var(--ease-standard, ease);
  }
  :root[data-motion='full'] .shell-rail-ico {
    transition:
      opacity var(--dur-fast, 120ms) var(--ease-standard, ease);
  }
}
</style>
