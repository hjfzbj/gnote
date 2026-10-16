<script setup lang="ts">
// 4.4.1 左侧栏（自上而下四段）+ 4.4.3.1 文件夹树 / 标签的右键菜单。
//
// 【方案书第 15 章审查补录】4.4.1「三栏布局」此前未被 15.4 任何子阶段认领
// （M3.1 只写了 4.11 / 5.1 / 13 章 / 12 章 / 11.1），结果是三栏骨架无处落地：
// 列表页与编辑器页各自全屏，桌面端没有"左 240 / 中 320 / 右自适应"的结构。
// 现补入 **M3.1（第 1 批）**——它是其余所有页面的地基，与路由守卫同批。
//
// 本组件只负责左栏**内容**，宽度 / 折叠 / 抽屉形态由 AppShell（4.4.4）控制。
//
// 四段（4.4.1 明文，**顺序固定**）：
//   ① 快速访问（六项，不随使用频率变化）
//   ② 笔记本 + 文件夹树
//   ③ 标签
//   ④ 底部固定（写作热图迷你 + 设置）
// 另：任务 / 看板 / 日历 / 图谱是**视图**，单列在快速访问下方的独立分组
// （它们占右侧主区域，与"筛选笔记"不是一类东西）。
//
// 【刻意不引图标库】折叠态只有 56px，图标是常规做法；但本组件处于"补录"路径上，
// 引入新的图标名会把它变成**构建期才发现**的风险（图标名不存在则打包失败）。
// 故折叠态改用文字前两字的缩写块 —— 信息量不减，且零新增依赖。
//
// 【关于确认对话框】删除文件夹 / 删除标签走 4.12 的**全局**确认对话框
// （`ConfirmDialog.vue`）—— 4.12 把它列为"全局唯一、任何页面不得自造"的反馈
// 组件，且 C 项明写"页面不得各写一套"。原生 confirm 的按钮文案、默认焦点
// （4.12 要求落在"取消"）、主按钮危险色均不可控，且阻塞主线程。
//
// **新建 / 重命名仍用原生 `window.prompt`**：它们是输入型而非确认型，文案与
// 焦点要求都不适用；第 5 批（M3.8）的文件夹管理 / 标签管理页落地后，这三类
// 操作一并改走页面内的表单。

import { computed, onMounted, ref, watch } from 'vue'
import { api, ApiRequestError } from '../api/client'
import ConfirmDialog from './ConfirmDialog.vue'
import ContextMenu from './ContextMenu.vue'
import PickerDialog from './PickerDialog.vue'
import { pushToast } from '../ui/toast'

/** 4.4.1：快速访问六项，顺序固定。 */
type QuickKey = 'today' | 'inbox' | 'all' | 'favorite' | 'archived' | 'trash'
/** 4.4.1：视图分组（占右侧主区域）。 */
type ViewKey = 'tasks' | 'kanban' | 'calendar' | 'graph'

const emit = defineEmits<{
  (e: 'navigate', key: QuickKey | ViewKey): void
  /** 选中文件夹 / 标签 → 收窄列表。传 null 表示回到"全部"。 */
  (e: 'select-folder', id: number | null, name: string): void
  (e: 'select-tag', id: number | null, name: string): void
  /**
   * 折叠 / 展开。**状态仍由 AppShell 持有**（4.4.4：折叠是外壳的形态，不是
   * 导航的内容），导航只上报"用户点了"，避免两处各存一份 collapsed 而后漂移。
   */
  (e: 'toggle-collapse'): void
}>()

const props = withDefaults(
  defineProps<{
    collapsed?: boolean
    /**
     * ≤ 1080px 时用户选择"固定"（侧边栏占位而非浮层）。
     *
     * 只有它为真时折叠按钮才有意义：抽屉态下侧边栏根本不占栏位，
     * 折叠它没有任何可见效果（抽屉本就靠遮罩关闭）。
     */
    pinned?: boolean
  }>(),
  { collapsed: false, pinned: false },
)

interface Entry {
  key: QuickKey | ViewKey
  text: string
  /** 第 5 批（M3.7 / M3.8）才落地的项：给出明确去向，不做假入口。 */
  pending?: boolean
}

const QUICK: Entry[] = [
  { key: 'today', text: '今日笔记' },
  { key: 'inbox', text: '收件箱', pending: true },
  { key: 'all', text: '全部笔记' },
  { key: 'favorite', text: '收藏' },
  { key: 'archived', text: '归档' },
  { key: 'trash', text: '回收站', pending: true },
]

const VIEWS: Entry[] = [
  { key: 'tasks', text: '任务', pending: true },
  { key: 'kanban', text: '看板', pending: true },
  { key: 'calendar', text: '日历', pending: true },
  { key: 'graph', text: '图谱', pending: true },
]

// ── 5.15.1 文件夹树 / 5.15.2 标签 ──────────────────────────────────────

interface FolderNodeDTO {
  id: number
  name: string
  noteCount: number
  isSystem: boolean
  children?: FolderNodeDTO[]
}
interface TagDTO {
  id: number
  name: string
  color: string
  noteCount: number
}

const tree = ref<FolderNodeDTO[]>([])
const tags = ref<TagDTO[]>([])
const expanded = ref<Set<number>>(new Set())
const activeFolder = ref<number | null>(null)
const activeTag = ref<number | null>(null)

async function loadTree(): Promise<void> {
  try {
    tree.value = (await api.get<FolderNodeDTO[]>('/api/folders/tree')) ?? []
  } catch {
    // 树加载失败不拖垮整个导航：其余段照常可用。
  }
}

async function loadTags(): Promise<void> {
  try {
    tags.value = (await api.get<TagDTO[]>('/api/tags')) ?? []
  } catch {
    // 同上。
  }
}

onMounted(() => {
  void loadTree()
  void loadTags()
})

// ── 4.4.3.1 文件夹树节点 / 标签的右键菜单 ────────────────────────────────

interface MenuItem {
  key: string
  text: string
  hint?: string
  danger?: boolean
}

const menuOpen = ref(false)
const menuX = ref(0)
const menuY = ref(0)
/** 菜单挂在什么上：文件夹节点 / 标签。 */
const menuKind = ref<'folder' | 'tag'>('folder')
const menuFolder = ref<FolderNodeDTO | null>(null)
// ── 4.12：确认对话框（全局唯一组件）───────────────────────────────────
const confirmPayload = ref<{ title: string; detail: string; confirmText: string } | null>(null)
/** 确认后要执行的动作：对话框是异步的，原同步流程拆成"存动作 + 稍后跑"。 */
const pendingAction = ref<(() => Promise<void>) | null>(null)

async function onConfirmed(): Promise<void> {
  const fn = pendingAction.value
  confirmPayload.value = null
  pendingAction.value = null
  if (!fn) return
  try {
    await fn()
  } catch (e) {
    pushToast(e instanceof Error ? e.message : '操作失败', 'error')
  }
}

function onConfirmClosed(): void {
  confirmPayload.value = null
  pendingAction.value = null
}

const menuTag = ref<TagDTO | null>(null)

/** 4.4.3.1 表格：新建子文件夹 / 重命名 / 移动到… / 上移 / 下移 / 删除。 */
const folderMenuItems = computed<MenuItem[]>(() => {
  const f = menuFolder.value
  if (!f) return []
  return [
    { key: 'new', text: '新建子文件夹' },
    { key: 'rename', text: '重命名', hint: f.isSystem ? '系统文件夹拒绝重命名（5.15.1）' : '' },
    { key: 'move', text: '移动到…', hint: f.isSystem ? '系统文件夹不可移动' : '' },
    { key: 'up', text: '上移' },
    { key: 'down', text: '下移' },
    { key: 'delete', text: '删除', danger: true },
  ]
})

/** 4.4.3.1 表格：重命名 / 改色 / 删除。 */
const TAG_MENU_ITEMS: MenuItem[] = [
  { key: 'rename', text: '重命名' },
  { key: 'color', text: '改色' },
  { key: 'delete', text: '删除', danger: true },
]

const COLORS: { key: string; text: string }[] = [
  { key: '#e05252', text: '红' },
  { key: '#e08a3c', text: '橙' },
  { key: '#4a9e5c', text: '绿' },
  { key: '#3f7fd0', text: '蓝' },
  { key: '#8a5cc4', text: '紫' },
  { key: '#8a8a8a', text: '灰' },
]

const pickerOpen = ref(false)
const pickerTitle = ref('')
const pickerOptions = ref<{ key: string; text: string }[]>([])
const pickerKind = ref<'folder-move' | 'tag-color'>('folder-move')

function openMenu(e: MouseEvent, kind: 'folder' | 'tag'): void {
  e.preventDefault()
  e.stopPropagation()
  menuKind.value = kind
  menuX.value = e.clientX
  menuY.value = e.clientY
  menuOpen.value = true
}

function onFolderContextMenu(e: MouseEvent, f: FolderNodeDTO): void {
  menuFolder.value = f
  openMenu(e, 'folder')
}

function onTagContextMenu(e: MouseEvent, t: TagDTO): void {
  menuTag.value = t
  openMenu(e, 'tag')
}

function errText(e: unknown, fallback: string): string {
  return e instanceof ApiRequestError ? e.message || fallback : fallback
}

/** 拍平树，供"移动到…"的目标列表使用（排除自身及其子孙，5.15.1 禁止成环）。 */
function flatten(nodes: FolderNodeDTO[], out: FolderNodeDTO[] = []): FolderNodeDTO[] {
  for (const n of nodes) {
    out.push(n)
    if (n.children?.length) flatten(n.children, out)
  }
  return out
}

function descendantsOf(id: number): Set<number> {
  const out = new Set<number>()
  const walk = (nodes: FolderNodeDTO[]): void => {
    for (const n of nodes) {
      out.add(n.id)
      if (n.children?.length) walk(n.children)
    }
  }
  const self = flatten(tree.value).find((n) => n.id === id)
  if (self?.children?.length) walk(self.children)
  return out
}

/** 找同层兄弟及其索引（上移 / 下移要用到）。 */
function siblingsOf(id: number): { list: FolderNodeDTO[]; index: number } | null {
  const walk = (nodes: FolderNodeDTO[]): { list: FolderNodeDTO[]; index: number } | null => {
    const i = nodes.findIndex((n) => n.id === id)
    if (i >= 0) return { list: nodes, index: i }
    for (const n of nodes) {
      if (n.children?.length) {
        const r = walk(n.children)
        if (r) return r
      }
    }
    return null
  }
  return walk(tree.value)
}

async function onMenuSelect(key: string): Promise<void> {
  menuOpen.value = false
  try {
    if (menuKind.value === 'folder') {
      const f = menuFolder.value
      if (!f) return
      switch (key) {
        case 'new': {
          const name = window.prompt('新建子文件夹的名称', '')
          if (!name) return
          await api.post('/api/folders', { name, parentId: f.id })
          await loadTree()
          emit('select-folder', f.id, f.name)
          return
        }
        case 'rename': {
          if (f.isSystem) {
            pushToast('系统文件夹不可重命名（5.15.1）', 'error')
            return
          }
          const name = window.prompt('重命名为', f.name)
          if (!name || name === f.name) return
          await api.put(`/api/folders/${f.id}`, { name })
          await loadTree()
          return
        }
        case 'move': {
          if (f.isSystem) {
            pushToast('系统文件夹不可移动', 'error')
            return
          }
          const skip = descendantsOf(f.id)
          skip.add(f.id)
          pickerKind.value = 'folder-move'
          pickerTitle.value = '移动到…（不能移动到自身子树）'
          pickerOptions.value = flatten(tree.value)
            .filter((n) => !skip.has(n.id))
            .map((n) => ({ key: String(n.id), text: n.name }))
          pickerOpen.value = true
          return
        }
        case 'up':
        case 'down': {
          const s = siblingsOf(f.id)
          if (!s) return
          const target = key === 'up' ? s.list[s.index - 1] : s.list[s.index + 1]
          if (!target) {
            pushToast(key === 'up' ? '已在最前' : '已在最后', 'info')
            return
          }
          // 5.15.1：reorder 用 beforeId / afterId 表达"置于某兄弟前后"。
          await api.put(`/api/folders/${f.id}/reorder`, {
            [key === 'up' ? 'beforeId' : 'afterId']: target.id,
          })
          await loadTree()
          return
        }
        case 'delete': {
          if (f.isSystem) {
            pushToast('系统文件夹不可删除（5.15.1）', 'error')
            return
          }
          const kids = flatten(f.children ?? []).length
          // 4.12：删除类确认必须写明实际后果，且走**全局唯一**的确认对话框
          // （原生 confirm 的文案 / 默认焦点 / 危险色都不可控）。
          confirmPayload.value = {
            title: '删除文件夹',
            detail: kids > 0
              ? `《${f.name}》下还有 ${kids} 个子文件夹与其中的笔记。\n删除后：子文件夹一并删除，其中笔记移入回收站（可恢复）。`
              : `将删除《${f.name}》，其中笔记移入回收站（可恢复）。`,
            confirmText: '删除',
          }
          pendingAction.value = async () => {
            await api.del(`/api/folders/${f.id}`)
            pushToast('已删除，其中笔记已移入回收站', 'info')
            await loadTree()
            emit('select-folder', null, '')
          }
          return
        }
      }
      return
    }

    const t = menuTag.value
    if (!t) return
    switch (key) {
      case 'rename': {
        const name = window.prompt('重命名为', t.name)
        if (!name || name === t.name) return
        await api.put(`/api/tags/${t.id}`, { name })
        await loadTags()
        return
      }
      case 'color': {
        pickerKind.value = 'tag-color'
        pickerTitle.value = '选择标签颜色'
        pickerOptions.value = COLORS
        pickerOpen.value = true
        return
      }
      case 'delete': {
        // 4.11：删除标签不被拒绝，级联移除 note_tags 关联行，笔记本身不受影响。
        confirmPayload.value = {
          title: '删除标签',
          detail: `该标签下还有 ${t.noteCount} 篇笔记。\n删除后：仅移除标签关联，笔记本身不受影响。`,
          confirmText: '删除',
        }
        pendingAction.value = async () => {
          await api.del(`/api/tags/${t.id}`)
          await loadTags()
        }
        return
      }
    }
  } catch (e) {
    pushToast(errText(e, '操作失败'), 'error')
  }
}

async function onPick(key: string): Promise<void> {
  try {
    if (pickerKind.value === 'folder-move') {
      const f = menuFolder.value
      if (!f) return
      await api.put(`/api/folders/${f.id}/move`, { parentId: Number(key) })
      await loadTree()
    } else {
      const t = menuTag.value
      if (!t) return
      await api.put(`/api/tags/${t.id}`, { color: key })
      await loadTags()
    }
  } catch (e) {
    pushToast(errText(e, '操作失败'), 'error')
  }
}

// ── 交互 ────────────────────────────────────────────────────────────

const showLabels = computed(() => !props.collapsed)

/** 折叠态的缩写：取前两字，56px 图标条内仍可辨认。 */
function abbrev(text: string): string {
  return text.slice(0, 2)
}

function toggleExpand(id: number): void {
  const s = new Set(expanded.value)
  if (s.has(id)) s.delete(id)
  else s.add(id)
  expanded.value = s
}

function pickFolder(f: FolderNodeDTO): void {
  activeTag.value = null
  activeFolder.value = f.id
  emit('select-folder', f.id, f.name)
  if (f.children?.length) toggleExpand(f.id)
}

function pickTag(t: TagDTO): void {
  activeFolder.value = null
  activeTag.value = t.id
  emit('select-tag', t.id, t.name)
}

/** 点"全部笔记"要把文件夹 / 标签的收窄一起清掉（两者互斥，见 6.4）。 */
function onItem(e: Entry): void {
  if (e.key === 'all') {
    activeFolder.value = null
    activeTag.value = null
    emit('select-folder', null, '')
  }
  emit('navigate', e.key)
}

// 树结构变化后，展开态里可能残留已删除的 id —— 清掉，避免下次渲染空分支。
watch(tree, (t) => {
  const ids = new Set(flatten(t).map((n) => n.id))
  expanded.value = new Set([...expanded.value].filter((id) => ids.has(id)))
})
</script>

<template>
  <ConfirmDialog :payload="confirmPayload" @confirm="onConfirmed" @close="onConfirmClosed" />
  <nav class="side" :class="{ 'side-collapsed': collapsed, 'side-pinned': pinned }" aria-label="主导航">
    <!--
      4.4.4：折叠 / 展开按钮**独占一行标题行**。

      【布局修正】此前这个按钮由 AppShell `position: absolute` 挂在侧边栏外面
      （`right: -1px` + `translateX(100%)`），于是：
        · 按钮与侧边栏之间凭空多出 17px 空白（用户报的"有一段空白宽度"）；
        · 按钮悬在中间列上方，把列表左侧 19px 连同它的内边距一起遮住
          （用户报的"第二列内容左边贴边、缺少左内边距"）。
      根因是它脱离了任何 flex 流，位置靠手算偏移维持 —— 手算的偏移在宽度一变
      （折叠 56px / 抽屉形态）就会漂。

      改法不是"换个偏移值"，而是**让它回到布局里**：按钮是标题行的 flex 项，
      位置由容器决定，展开态右对齐、折叠态居中，都不可能偏出侧边栏，
      也不可能盖住相邻列。这也是 Notion / 语雀 等把折叠入口放在侧边栏
      自身头部（而不是悬在内容区边缘）的原因。
    -->
    <div class="side-head">
      <button
        class="side-collapse"
        type="button"
        :aria-label="collapsed ? '展开侧边栏' : '折叠侧边栏'"
        :aria-expanded="!collapsed"
        :title="collapsed ? '展开侧边栏' : '折叠侧边栏'"
        @click="emit('toggle-collapse')"
      >
        {{ collapsed ? '»' : '«' }}
      </button>
    </div>
    <div class="side-scroll">
      <!-- 4.4.1 ① 快速访问：六项，顺序固定，不随使用频率变化。 -->
      <p v-if="showLabels" class="side-title">快速访问</p>
      <ul class="side-list">
        <li v-for="e in QUICK" :key="e.key">
          <button
            class="side-item"
            type="button"
            :title="e.pending ? `${e.text}（第 5 批 M3.7 / M3.8 落地）` : e.text"
            @click="onItem(e)"
          >
            <span v-if="!showLabels" class="side-abbr" aria-hidden="true">{{ abbrev(e.text) }}</span>
            <span v-else class="side-text">{{ e.text }}</span>
          </button>
        </li>
      </ul>

      <!-- 视图分组：占右侧主区域，与"筛选笔记"不是一类东西。 -->
      <p v-if="showLabels" class="side-title side-title-2">视图</p>
      <ul class="side-list">
        <li v-for="e in VIEWS" :key="e.key">
          <button
            class="side-item"
            type="button"
            :title="e.pending ? `${e.text}（第 5 批 M3.7 落地）` : e.text"
            @click="emit('navigate', e.key)"
          >
            <span v-if="!showLabels" class="side-abbr" aria-hidden="true">{{ abbrev(e.text) }}</span>
            <span v-else class="side-text">{{ e.text }}</span>
          </button>
        </li>
      </ul>

      <template v-if="showLabels">
        <!-- 4.4.1 ② 笔记本 + 文件夹树（5.15.1：一次返回全树）。 -->
        <p class="side-title side-title-2">文件夹</p>
        <ul class="side-list side-tree">
          <li v-for="f in tree" :key="f.id">
            <div
              class="side-item side-node"
              :class="{ 'side-active': activeFolder === f.id }"
              role="button"
              tabindex="0"
              @click="pickFolder(f)"
              @keydown.enter="pickFolder(f)"
              @contextmenu="onFolderContextMenu($event, f)"
            >
              <button
                v-if="f.children && f.children.length > 0"
                class="side-caret"
                type="button"
                :aria-label="expanded.has(f.id) ? '折叠' : '展开'"
                @click.stop="toggleExpand(f.id)"
              >
                {{ expanded.has(f.id) ? '▾' : '▸' }}
              </button>
              <span v-else class="side-caret side-caret-empty" aria-hidden="true"></span>
              <span class="side-text">{{ f.name }}</span>
              <span class="side-count">{{ f.noteCount }}</span>
            </div>
            <!-- 子层：个人场景层级有限，递归一层足够（更深层由管理页承担）。 -->
            <ul v-if="expanded.has(f.id) && f.children" class="side-list side-sub">
              <li v-for="c in f.children" :key="c.id">
                <div
                  class="side-item side-node side-node-sub"
                  :class="{ 'side-active': activeFolder === c.id }"
                  role="button"
                  tabindex="0"
                  @click="pickFolder(c)"
                  @keydown.enter="pickFolder(c)"
                  @contextmenu="onFolderContextMenu($event, c)"
                >
                  <span class="side-caret side-caret-empty" aria-hidden="true"></span>
                  <span class="side-text">{{ c.name }}</span>
                  <span class="side-count">{{ c.noteCount }}</span>
                </div>
              </li>
            </ul>
          </li>
        </ul>
        <p v-if="tree.length === 0" class="side-empty">暂无文件夹</p>

        <!-- 4.4.1 ③ 标签（5.15.2：含颜色点与笔记数）。 -->
        <p class="side-title side-title-2">标签</p>
        <ul class="side-list">
          <li v-for="t in tags" :key="t.id">
            <div
              class="side-item side-node"
              :class="{ 'side-active': activeTag === t.id }"
              role="button"
              tabindex="0"
              @click="pickTag(t)"
              @keydown.enter="pickTag(t)"
              @contextmenu="onTagContextMenu($event, t)"
            >
              <span class="side-dot" :style="{ background: t.color }" aria-hidden="true"></span>
              <span class="side-text">{{ t.name }}</span>
              <span class="side-count">{{ t.noteCount }}</span>
            </div>
          </li>
        </ul>
        <p v-if="tags.length === 0" class="side-empty">暂无标签</p>
      </template>
    </div>

    <!-- 4.4.1 ④ 底部固定段：写作热图迷你 + 设置。 -->
    <div class="side-foot">
      <!--
        4.4.1 ④ 底部固定段：写作热图迷你 + 设置。

        两者本身随 **M3.7 / M3.8（第 5 批）** 落地，此处只占位。占位必须
        **明确告知未落地**，不能默默执行一个不相干的动作 —— 此前"设置"按钮
        发的是 `navigate('all')`，点下去实际效果是**把列表筛选重置为"全部"**，
        用户以为进设置页，结果是自己的筛选被清掉了。

        与上方"视图"分组同一口径：用 `pending` 标记 + 点击给 Toast。
      -->
      <div v-if="showLabels" class="side-heatmap" aria-label="写作热图迷你">写作热图</div>
      <button
        class="side-item"
        type="button"
        title="设置（第 5 批 M3.8 落地）"
        @click="emit('navigate', 'settings')"
      >
        <span v-if="!showLabels" class="side-abbr" aria-hidden="true">设置</span>
        <span v-else class="side-text">设置</span>
      </button>
    </div>

    <!-- 4.4.3.1：文件夹树节点 / 标签的右键菜单。 -->
    <ContextMenu
      :open="menuOpen"
      :x="menuX"
      :y="menuY"
      :items="menuKind === 'folder' ? folderMenuItems : TAG_MENU_ITEMS"
      @select="onMenuSelect"
      @close="menuOpen = false"
    />
    <PickerDialog
      :open="pickerOpen"
      :title="pickerTitle"
      :options="pickerOptions"
      @pick="onPick"
      @close="pickerOpen = false"
    />
  </nav>
</template>

<style scoped>
.side {
  height: 100%;
  display: flex;
  flex-direction: column;
  min-height: 0;
  min-width: 0;
  background: var(--c-surface-2, var(--c-surface));
  border-right: 1px solid var(--c-border);
}
/*
 * 侧边栏自己的标题行：折叠按钮的容器。
 *
 * 高度 40px 与中间列表页的标题栏（.list-bar）对齐，三栏顶部才有同一条基线。
 * 按钮**右对齐**：快速访问的标题从下一行开始，按钮不与任何条目重叠。
 */
.side-head {
  flex: 0 0 auto;
  height: 40px;
  display: flex;
  align-items: center;
  justify-content: flex-end;
  padding: 0 var(--sp-2);
  border-bottom: 1px solid var(--c-border);
}
/*
 * 折叠态（56px 图标条）：侧边栏窄到装不下"右对齐 + 内边距"的那种排布，
 * 按钮改为**居中** —— 图标条的惯例是内容居中，右对齐会在左侧留一块死区。
 */
.side-collapsed .side-head {
  justify-content: center;
  padding: 0;
}
.side-collapse {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex: 0 0 auto;
  width: 28px;
  height: 28px;
  border: 1px solid transparent;
  background: transparent;
  color: var(--c-muted);
  border-radius: var(--radius-sm, 4px);
  font-size: 13px;
  cursor: pointer;
  padding: 0;
}
.side-collapse:hover {
  color: var(--c-text);
  border-color: var(--c-border);
}
/*
 * 4.2 / 4.4.4：≤ 1080px 且**未固定**时侧边栏是抽屉，此时它不占栏位，
 * 折叠按钮点了没有任何可见效果（抽屉本来就靠遮罩 / Esc 关闭）。
 * 留一个点了没反应的按钮，比没有这个按钮更糟 —— 用户会以为功能坏了。
 */
@media (max-width: 1080px) {
  .side:not(.side-pinned) .side-collapse {
    display: none;
  }
}
.side-scroll {
  flex: 1 1 auto;
  min-height: 0;
  overflow-y: auto;
  padding: 8px 6px;
}
.side-title {
  margin: 8px 8px 4px;
  font-size: 11px;
  color: var(--c-muted);
  letter-spacing: 0.04em;
}
.side-title-2 {
  margin-top: 14px;
}
.side-list {
  list-style: none;
  margin: 0;
  padding: 0;
}
.side-sub {
  padding-left: 14px;
}
.side-item {
  display: flex;
  align-items: center;
  gap: 8px;
  width: 100%;
  border: 0;
  background: transparent;
  color: var(--c-text);
  border-radius: 6px;
  padding: 8px 10px;
  min-height: 36px;
  font-size: 13px;
  cursor: pointer;
  text-align: left;
}
.side-item:hover {
  background: var(--c-hover, var(--c-border));
}
.side-active {
  background: var(--c-hover, var(--c-border));
  font-weight: 600;
}
.side-text {
  flex: 1 1 auto;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}
.side-abbr {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 32px;
  font-size: 12px;
  color: var(--c-muted);
}
.side-caret {
  flex: 0 0 auto;
  width: 14px;
  border: 0;
  background: transparent;
  color: var(--c-muted);
  font-size: 10px;
  cursor: pointer;
  padding: 0;
}
.side-caret-empty {
  cursor: default;
}
.side-dot {
  flex: 0 0 auto;
  width: 8px;
  height: 8px;
  border-radius: 50%;
}
.side-count {
  flex: 0 0 auto;
  font-size: 11px;
  color: var(--c-muted);
}
.side-empty {
  margin: 4px 10px;
  font-size: 12px;
  color: var(--c-muted);
}
.side-foot {
  flex: 0 0 auto;
  border-top: 1px solid var(--c-border);
  padding: 8px 6px;
}
.side-heatmap {
  font-size: 11px;
  color: var(--c-muted);
  padding: 6px 10px 8px;
}
</style>
