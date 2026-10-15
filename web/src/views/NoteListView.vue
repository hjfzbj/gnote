<script setup lang="ts">
// 4.3.2 笔记列表视图 + 4.10 的列表框架。
//
// 本批范围（15.4 第 2 批 = M3.2 + M3.4）：列表与筛选（4.3.2 / 4.10 / 5.2.1）。
// 编辑器、搜索面板、五个视图、回收站视图分属第 3–5 批，不在此实现。
//
// 三处容易写错、且写错了不会报错的地方，已在下方各常量处注明理由。

import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { api, ApiRequestError } from '../api/client'
import { ListFilter, ListViewMode, type ApiResponse, type NoteListItem } from '@shared/types'
import NoteCard from '../components/NoteCard.vue'
import WelcomeGuide from '../components/WelcomeGuide.vue'
import FilterChip from '../components/FilterChip.vue'
import { clearListContext } from '../state/listContext'

/** 4.10 / 9.5：无限滚动到 2000 条停止加载并提示使用搜索。 */
const MAX_ITEMS = 2000
/** 5.2 批量接口上限；4.3.2 要求达到上限时"全选"自动截断并提示。 */
const MAX_SELECT = 200
/** 4.3.2：容器 < 420px 自动以紧凑样式渲染（渲染层自适应，不是另一个默认值）。 */
const NARROW_PX = 420
/**
 * 4.12：骨架屏条目数。
 *
 * 【审查修正 M3.2-R33】取 5 而非 3：骨架屏的作用是**占位**，若条数远少于真实
 * 首屏（limit=50，常见是一屏十几条），数据返回时列表高度会成倍增长，页面被
 * 撑开而抖动。条数与单条高度都要贴近真实值，切换才平顺。
 */
const SKELETON_COUNT = 5
const PAGE_SIZE = 50

const items = ref<NoteListItem[]>([])
const cursor = ref<string | null>(null)
const loading = ref(false)
const errorText = ref('')
/** 没有下一页了：不再发请求，避免"到底了还在转圈"。 */
const reachedEnd = ref(false)
/**
 * 【审查修正 M3.2-R31】"已经成功取到过（或至少尝试过）一次结果"。
 *
 * 修复前只用 `loading` 排除空态，但**首帧** loading 还是 false（onMounted 尚未
 * 跑），于是组件第一次渲染时 items=[] 且 loading=false —— `emptyText` 立刻判空
 * 并显示"还没有笔记"，下一帧 loading 变 true 才换成骨架屏。用户看到的就是
 * "先闪一句『还没有笔记』，再变成列表"。切筛选时同理（reload 先清空 items）。
 *
 * 这个闪烁比空白更像数据错乱：它先给出一个**确定**的结论（没有笔记），
 * 随后又自己推翻。故判空前必须先确认"确实取到过结果"，而不是只看 loading。
 */
const loadedOnce = ref(false)
/**
 * 达到 2000 条上限（4.10 / 9.5）。
 *
 * 【审查修正 M3.2-R3】此前与"到底了"共用一个 reachedCap，文案却固定写成
 * "更多结果请使用搜索"。于是笔记不足 2000 条时（绝大多数真实情况）用户会看到
 * 一句指向不存在的结果的提示 —— 提示本身成了误导。两者必须分开。
 */
const atCap = ref(false)

const filter = ref<ListFilter>(ListFilter.ALL)
/** 用户偏好值，跨设备同步（4.3.2）。窄列降级不改这个值。 */
const viewMode = ref<ListViewMode>(ListViewMode.CARD)
/** 渲染层按容器宽度的自动降级结果，与 viewMode 无关。 */
const narrow = ref(false)

const selectMode = ref(false)
const selected = ref<Set<string>>(new Set())

// ── 4.3.2 批量操作 ──────────────────────────────────────────────────
//
// 【审查修正 M3.2-R2】4.3.2 原文：多选模式"提供『全选（当前筛选结果）』、
// 批量移动 / 加标签 / 归档 / 删除"。此前只实现了"选"，四个操作一个都没有 ——
// 多选模式能进、能全选，却没有任何可执行动作，等于半个功能。
// 后端 POST /api/notes/batch 已支持 trash / archive / move / addTag，此处接上。

interface FolderNodeDTO {
  id: number
  name: string
  children?: FolderNodeDTO[]
}
interface TagDTO {
  id: number
  name: string
}

const folders = ref<{ id: number; name: string }[]>([])
const tags = ref<TagDTO[]>([])
const moveTarget = ref<number | null>(null)
const tagTarget = ref<number | null>(null)
/** 批量操作进行中：禁用按钮，避免连点产生重复的批量请求。 */
const acting = ref(false)
/**
 * 【审查修正 M3.2-R32】批量操作的**成功**反馈。
 *
 * 修复前 batch() 成功后只调用 reload()，界面**没有任何提示**。而"移动"这个
 * 动作在"全部"筛选下**不会让笔记离开列表**（只是改了 folder_id，列表里看不出来），
 * 于是用户点完"移动"看到的是"什么都没发生" —— 实测反馈："测试了移动没反应"。
 *
 * 没有反馈的操作等于没执行：用户无法区分"成功了但看不出来"与"根本没生效"。
 * 成功反馈与错误同等重要，不能只做一半。
 */
const noticeText = ref('')
let noticeTimer: ReturnType<typeof setTimeout> | null = null

function notify(msg: string): void {
  noticeText.value = msg
  if (noticeTimer) clearTimeout(noticeTimer)
  // 4 秒足够读完一句短提示；不清空的话会长期占着一行。
  noticeTimer = setTimeout(() => {
    noticeText.value = ''
  }, 4000)
}

/** 按动作生成中文结果文案；trash 额外说明去向（回收站视图不在本批）。 */
function resultText(action: string, n: number): string {
  switch (action) {
    case 'move':
      return `已移动 ${n} 篇`
    case 'addTag':
      return `已为 ${n} 篇加标签`
    case 'archive':
      return `已归档 ${n} 篇（可在"归档"筛选中查看）`
    case 'trash':
      return `已将 ${n} 篇移入回收站（回收站视图随后续批次落地）`
    default:
      return `已完成 ${n} 篇`
  }
}

/** 文件夹树是嵌套的，下拉需要扁平列表（带缩进体现层级）。 */
function flattenFolders(nodes: FolderNodeDTO[], depth = 0): { id: number; name: string }[] {
  const out: { id: number; name: string }[] = []
  for (const n of nodes ?? []) {
    if (typeof n?.id === 'number') {
      out.push({ id: n.id, name: '　'.repeat(depth) + String(n.name ?? '') })
    }
    if (Array.isArray(n?.children)) out.push(...flattenFolders(n.children, depth + 1))
  }
  return out
}

async function loadBatchTargets(): Promise<void> {
  try {
    // 【审查修正 M3.2-R18】api 层已剥掉 `{ data }` 外壳，这里拿到的**就是数组**。
    // 泛型再包一层 ApiResponse 并取 `.data` 会恒为 undefined —— 静默空列表。
    const fr = await api.get<FolderNodeDTO[]>('/api/folders/tree')
    folders.value = flattenFolders(fr ?? [])
    if (folders.value.length > 0 && moveTarget.value === null) {
      moveTarget.value = folders.value[0].id
    }
  } catch {
    folders.value = [] // 取不到就不提供"移动"，其余批量操作不受影响。
  }
  try {
    const tr = await api.get<TagDTO[]>('/api/tags')
    tags.value = tr ?? []
    if (tags.value.length > 0 && tagTarget.value === null) {
      tagTarget.value = tags.value[0].id
    }
  } catch {
    tags.value = []
  }
}

async function batch(action: string, extra?: Record<string, unknown>): Promise<void> {
  const uids = Array.from(selected.value)
  if (uids.length === 0) {
    // 明确指向"先勾选"，而不是笼统的失败 —— 用户实测点了"移动"没反应，
    // 很可能就是没勾选，而错误提示离按钮较远容易被忽略。
    errorText.value = '请先勾选笔记，再执行批量操作'
    return
  }
  // 批量删除影响面大且可撤销（进回收站），但仍需一次确认 —— 4.12 的确认规范。
  if (action === 'trash' && !window.confirm(`将 ${uids.length} 篇笔记移入回收站，确定继续？`)) {
    return
  }
  acting.value = true
  errorText.value = ''
  try {
    await api.post('/api/notes/batch', { uids, action, ...extra })
    // 必须显式告知结果：移动在"全部"筛选下不改变可见条目，光靠界面变化
    // 用户根本看不出操作是否生效（R32）。
    notify(resultText(action, uids.length))
    // 操作后列表内容已变（归档 / 删除都会让条目离开当前筛选），必须重新拉取。
    reload()
  } catch (e) {
    errorText.value = e instanceof ApiRequestError ? e.message || '操作失败' : '操作失败'
  } finally {
    acting.value = false
  }
}

let resizeObserver: ResizeObserver | null = null
let sentinelObserver: IntersectionObserver | null = null
const listEl = ref<HTMLElement | null>(null)
const sentinelEl = ref<HTMLElement | null>(null)

const CHIPS: { key: ListFilter; text: string }[] = [
  { key: ListFilter.ALL, text: '全部' },
  { key: ListFilter.FAVORITE, text: '收藏' },
  { key: ListFilter.PINNED, text: '置顶' },
  { key: ListFilter.ARCHIVED, text: '归档' },
]

/** 4.3.2：紧凑是渲染层的降级结果；用户偏好值始终参与计算。 */
const effectiveMode = computed<'card' | 'list' | 'compact'>(() =>
  narrow.value ? 'compact' : (viewMode.value as 'card' | 'list'),
)

const selectedCount = computed(() => selected.value.size)

function query(): string {
  const p = new URLSearchParams({ limit: String(PAGE_SIZE) })
  // "全部"不传 filter（后端恒带 is_archived=0 AND deleted_at IS NULL）。
  if (filter.value !== ListFilter.ALL) p.set('filter', filter.value)
  if (cursor.value) p.set('cursor', cursor.value)
  return `/api/notes?${p.toString()}`
}

async function loadMore(): Promise<void> {
  if (loading.value || reachedEnd.value) return
  loading.value = true
  errorText.value = ''
  try {
    // 列表走 getList：cursor 是 data 的兄弟字段，用 api.get 会把它丢掉。
    const res = await api.getList<NoteListItem[]>(query())
    const batch = res.data ?? []
    items.value.push(...batch)
    cursor.value = res.cursor ?? null

    // 4.10：到 2000 条停止加载。
    if (items.value.length >= MAX_ITEMS) {
      atCap.value = true
      reachedEnd.value = true
    }
    // 没有下一页游标也停止（否则会一直用同一个游标重复拉同一页）。
    if (!cursor.value) reachedEnd.value = true
  } catch (e) {
    errorText.value = e instanceof ApiRequestError ? e.message || '加载失败' : '加载失败'
  } finally {
    loading.value = false
    // 失败也要置 true：否则会永远停在骨架屏，连错误提示都看不到。
    loadedOnce.value = true
  }
}

function reload(): void {
  items.value = []
  cursor.value = null
  loadedOnce.value = false
  reachedEnd.value = false
  atCap.value = false
  selected.value = new Set()
  void loadMore()
}

watch(filter, reload)

function setFilter(f: ListFilter): void {
  if (filter.value === f) return
  filter.value = f
}

function setMode(m: ListViewMode): void {
  viewMode.value = m
}

function toggleSelect(uid: string): void {
  const s = new Set(selected.value)
  if (s.has(uid)) s.delete(uid)
  else if (s.size < MAX_SELECT) s.add(uid)
  // 达上限时静默忽略会让用户以为点击失效，故给出提示。
  else errorText.value = `最多选择 ${MAX_SELECT} 篇`
  selected.value = s
}

function selectAll(): void {
  // 4.3.2：达到上限时"全选"自动截断并提示。
  const capped = items.value.slice(0, MAX_SELECT)
  selected.value = new Set(capped.map((n) => n.uid))
  if (items.value.length > MAX_SELECT) {
    errorText.value = `已选至上限 ${MAX_SELECT} 篇（当前筛选结果共 ${items.value.length} 篇）`
  }
}

/**
 * 4.12：首屏加载用**骨架屏**（复用卡片轮廓），禁止空白。
 *
 * 【审查修正 M3.2-R11】修复前首屏只有一行"加载中…"文字，且 `emptyText` 未排除
 * 加载态 —— items 为空 + loading 为真时会同时渲染"还没有笔记"。于是每次打开
 * 列表（含切筛选后的 reload）都会闪一下"还没有笔记"，再跳成列表。用户看到的是
 * "先说没有、又冒出来"，比空白更容易被当成数据错乱。
 *
 * 骨架屏只在 items 为空时出现；滚动追加时 items 非空，仍用"加载中…"即可。
 */
const showSkeleton = computed(
  () => !loadedOnce.value || (loading.value && items.value.length === 0),
)

const emptyText = computed(() => {
  // 加载中不判空：此时"空"只是还没取到，不是真的没有笔记。
  if (loading.value) return ''
  // 一次结果都还没拿到（首帧 / 切筛选后）也不判空 —— 见 R31。
  if (!loadedOnce.value) return ''
  if (errorText.value) return ''
  if (items.value.length > 0) return ''
  // 4.10：筛选无结果 ≠ 首次使用，两者文案不同。
  return filter.value === ListFilter.ALL
    ? '还没有笔记'
    : '无匹配笔记，试试清空筛选'
})

/**
 * 5.13 / 15.4「第 3 批补充」：首次使用（全部筛选下确认为零篇）显示欢迎引导，
 * 而不是一行占位文案。筛选无结果不是"首次使用"，不显示引导。
 */
const showWelcome = computed(
  () => emptyText.value !== '' && filter.value === ListFilter.ALL,
)

onMounted(async () => {
  // 4.10：搜索面板的收窄 chip 默认值取自"当前列表所处的文件夹 / 标签"。
  // 列表当前只有 全部/收藏/置顶/归档 四个 chip（文件夹 / 标签筛选入口在
  // 侧边栏，4.4.4，尚未落地），所以**每次进入列表都显式清空上下文**：
  // 不写的话模块级 ref 会带着上一次会话的值漂到这里，搜索面板的两枚 chip
  // 会带着一个列表根本不存在的筛选条件亮起来。侧边栏落地后，此处由
  // setListContext 接管（同一对函数，见 state/listContext.ts）。
  clearListContext()

  // 4.3.2：视图模式取自 preferences，默认 card。
  try {
    type Prefs = { list_view_mode?: ListViewMode }
    const res = await api.get<Prefs>('/api/preferences')
    const m = res?.list_view_mode
    if (m === 'card' || m === 'list' || m === 'compact') viewMode.value = m
  } catch {
    // 取不到偏好就用默认 card，不阻断列表渲染。
  }

  // 窄容器自动降级（ResizeObserver 而不是 matchMedia：中间栏宽度可变，
  // 视口媒体查询无法反映"三栏布局下中间栏被挤压"的情况）。
  if (listEl.value && typeof ResizeObserver !== 'undefined') {
    resizeObserver = new ResizeObserver((entries) => {
      const w = entries[0]?.contentRect.width ?? 0
      narrow.value = w > 0 && w < NARROW_PX
    })
    resizeObserver.observe(listEl.value)
  }

  // 无限滚动。
  if (sentinelEl.value && typeof IntersectionObserver !== 'undefined') {
    sentinelObserver = new IntersectionObserver((entries) => {
      if (entries.some((e) => e.isIntersecting)) void loadMore()
    })
    sentinelObserver.observe(sentinelEl.value)
  }

  // 批量移动 / 加标签的目标列表。失败不影响列表本身，故不 await 到底。
  void loadBatchTargets()

  await loadMore()
})

onBeforeUnmount(() => {
  if (noticeTimer) clearTimeout(noticeTimer)
  resizeObserver?.disconnect()
  sentinelObserver?.disconnect()
})
</script>

<template>
  <main class="list">
    <header class="list-bar">
      <!--
        4.10：筛选 chip 与搜索面板顶部的收窄 chip **复用同一个组件**
        （FilterChip），样式 / 交互 / 选中态只有一份。此前是本视图 scoped 的
        `.chip`，搜索面板要用只能抄一份，抄完必然漂移。

        这里的语义是"切换列表口径"，故 `role="tab"`（父级 role="tablist"）；
        搜索面板那两枚是"叠加筛选条件"，用 `aria-pressed`。二者不可混用。
      -->
      <div class="list-chips" role="tablist" aria-label="列表筛选">
        <FilterChip
          v-for="c in CHIPS"
          :key="c.key"
          :text="c.text"
          :on="filter === c.key"
          role="tab"
          @click="setFilter(c.key)"
        />
      </div>

      <!-- 4.3.2：切换入口在中间栏右上角。 -->
      <div class="list-modes">
        <button
          class="mode"
          :class="{ 'mode-on': viewMode === 'card' }"
          type="button"
          aria-label="卡片视图"
          @click="setMode('card')"
        >
          卡片
        </button>
        <button
          class="mode"
          :class="{ 'mode-on': viewMode === 'list' }"
          type="button"
          aria-label="列表视图"
          @click="setMode('list')"
        >
          列表
        </button>
        <button
          class="mode"
          :class="{ 'mode-on': viewMode === 'compact' }"
          type="button"
          aria-label="紧凑视图"
          @click="setMode('compact')"
        >
          紧凑
        </button>
        <!-- 4.3.2 多选入口：必须常驻可见（见下方 selectbar 的修正说明）。 -->
        <button
          class="list-btn"
          type="button"
          :aria-pressed="selectMode"
          @click="selectMode = !selectMode"
        >
          {{ selectMode ? '退出选择' : '选择' }}
        </button>
      </div>
    </header>

    <!--
      【审查修正 M3.2-R30】"选择"按钮原本放在 `.list-selectbar` **内部**，
      而该容器的默认样式是 `display: none`，只有进入多选模式（selectMode=true）
      才显示 —— 于是"选择"按钮自己也是隐藏的，用户永远点不到它，也就永远
      进不了多选模式（实测："手动9 右上角有选择、移动，我没看到"）。
      这是个死锁：显示 selectbar 的前提是 selectMode，而 selectMode 只能靠
      selectbar 里的按钮切换。
      修复：把"选择 / 退出选择"移到 header（始终可见），selectbar 只承载
      进入多选**之后**才需要的操作项。
    -->
    <div class="list-selectbar" :class="{ 'list-selectbar-on': selectMode }">
      <template v-if="selectMode">
        <span class="list-count">已选 {{ selectedCount }}</span>
        <button class="list-btn" type="button" @click="selectAll">全选</button>

        <!--
          4.3.2：批量移动 / 加标签 / 归档 / 删除四项。

          【审查修正 M3.2-R32】移动 / 加标签原本整块包在 `v-if="folders.length > 0"`
          里 —— 一旦后端返回空（新建库里没有额外文件夹是完全正常的），
          **"移动"按钮会整个消失**，用户连入口都看不到，只会以为功能没做。
          改为：按钮常驻，目标为空时置灰并显示原因（"暂无文件夹"）。
          控件不可用时**给出理由**，比让它凭空消失好得多。

          另外给下拉加了可见的文字标签（"移动到" / "标签"）。修复前只有一个
          光秃秃的 <select>，紧挨着"移动"按钮，用户实测没意识到那是选目标的
          地方（"点了也没有弹出来要移动到哪里"）。
        -->
        <div class="list-field">
          <span class="list-field-label">移动到</span>
          <select
            v-if="folders.length > 0"
            v-model="moveTarget"
            class="list-select"
            aria-label="批量移动目标文件夹"
          >
            <option v-for="f in folders" :key="f.id" :value="f.id">{{ f.name }}</option>
          </select>
          <span v-else class="list-hint">暂无文件夹</span>
          <button
            class="list-btn"
            type="button"
            :disabled="acting || folders.length === 0 || moveTarget === null"
            @click="batch('move', { folderId: moveTarget })"
          >
            移动
          </button>
        </div>

        <div class="list-field">
          <span class="list-field-label">标签</span>
          <select
            v-if="tags.length > 0"
            v-model="tagTarget"
            class="list-select"
            aria-label="批量加标签目标"
          >
            <option v-for="t in tags" :key="t.id" :value="t.id">{{ t.name }}</option>
          </select>
          <span v-else class="list-hint">暂无标签</span>
          <button
            class="list-btn"
            type="button"
            :disabled="acting || tags.length === 0 || tagTarget === null"
            @click="batch('addTag', { tagId: tagTarget })"
          >
            加标签
          </button>
        </div>

        <button class="list-btn" type="button" :disabled="acting" @click="batch('archive')">
          归档
        </button>
        <button
          class="list-btn list-btn-danger"
          type="button"
          :disabled="acting"
          @click="batch('trash')"
        >
          删除
        </button>
      </template>
    </div>

    <p v-if="noticeText" class="list-notice" role="status" aria-live="polite">{{ noticeText }}</p>
    <p v-if="errorText" class="list-error" role="status" aria-live="polite">{{ errorText }}</p>

    <!-- overscroll-behavior-y: contain —— 4.3.2：否则下拉会触发浏览器原生刷新。 -->
    <div ref="listEl" class="list-body">
      <!--
        4.12：首屏骨架屏（复用卡片轮廓），只在这一屏还没有任何卡片时出现。

        【审查修正 M3.2-R33】骨架屏必须与真实卡片**同构**：加 `card-${mode}` 让
        它继承当前视图模式的排布（列表 / 紧凑是横排一行，卡片是竖排），紧凑态
        同样不渲染摘要线。修复前骨架屏一律是竖排三条线，而列表 / 紧凑的真实卡片
        是横排 —— 数据返回瞬间整块区域从"三行竖条"重排成"一行"，实测表现为
        "屏闪 + 抖动"。骨架屏的意义是**占位**，占位形状不像，切换就不会平顺。
      -->
      <template v-if="showSkeleton">
        <div
          v-for="i in SKELETON_COUNT"
          :key="`sk-${i}`"
          class="card card-skeleton"
          :class="`card-${effectiveMode}`"
          aria-hidden="true"
        >
          <div class="sk-line sk-title"></div>
          <div v-if="effectiveMode !== 'compact'" class="sk-line sk-excerpt"></div>
          <div class="sk-line sk-meta"></div>
        </div>
      </template>

      <NoteCard
        v-for="n in items"
        :key="n.uid"
        :note="n"
        :mode="effectiveMode"
        :selectable="selectMode"
        :selected="selected.has(n.uid)"
        @toggle-select="toggleSelect"
      />

      <WelcomeGuide v-if="showWelcome" />
      <!--
        4.12 全局规范：空状态「一律包含：一句说明 + 一个主操作按钮 +（可选）一句提示」。
        筛选无结果此前只有一行文字，缺主操作按钮 —— 4.10 的文案"试试清空筛选"
        本身就把主操作指向了"清空筛选"，这里把它做成可点击的按钮而非只写在文案里。
      -->
      <div v-else-if="emptyText" class="list-empty">
        <p class="list-empty-text">{{ emptyText }}</p>
        <button
          class="list-empty-btn"
          type="button"
          @click="setFilter(ListFilter.ALL)"
        >
          清空筛选
        </button>
      </div>

      <div ref="sentinelEl" class="list-sentinel" aria-hidden="true"></div>
      <!--
        骨架屏与"加载中…"**互斥**：两者同时出现时，数据回来后下方会凭空少一行
        文字，整块内容往上跳一次（实测"抖动"的一个来源）。
        骨架屏已经承担了"正在加载"的表达，此时再叠一行文字是重复且有害的。
      -->
      <p v-if="loading && !showSkeleton" class="list-loading">加载中…</p>
      <!-- 4.10：只有**真的撞上 2000 上限**才提示用搜索。 -->
      <!-- 仅"到底了"时不提示——否则笔记不足 2000 条也会看到指向不存在结果的文案。 -->
      <p v-if="atCap" class="list-cap">已加载 {{ items.length }} 条，更多结果请使用搜索</p>
    </div>
  </main>
</template>

<style scoped>
.list {
  display: flex;
  flex-direction: column;
  height: 100%;
  min-height: 0;
}

.list-bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--sp-3);
  padding: var(--sp-3);
  border-bottom: 1px solid var(--c-border);
}

.list-chips,
.list-modes {
  display: flex;
  gap: var(--sp-2);
}

/*
 * `.chip` / `.chip-on` **已从本视图删除**，改由 `components/FilterChip.vue`
 * 承载（4.10：搜索面板与列表筛选器复用同一套）。
 *
 * 为什么不留一份"兜底"：Vue 的 scoped 样式会把父级作用域属性打到子组件
 * **根节点**上，于是这里留下的 `.chip` 会照样命中 FilterChip —— 两处样式
 * 同时生效、特异性相同，胜负取决于编译顺序，改一个地方等于掷骰子。
 * `.mode`（视图切换）与 chip 只是碰巧长得像，语义不同，故保留在这里。
 */
.mode {
  padding: var(--sp-1) var(--sp-3);
  font-size: var(--fs-14);
  color: var(--c-muted);
  background: var(--c-surface);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-lg);
}

.mode-on {
  color: var(--c-text);
  border-color: var(--c-accent);
}

.list-selectbar {
  display: none;
  gap: var(--sp-2);
  align-items: center;
  padding: var(--sp-2) var(--sp-3);
  font-size: var(--fs-14);
}

.list-selectbar-on {
  display: flex;
}

.list-count {
  color: var(--c-muted);
}

.list-btn {
  padding: var(--sp-1) var(--sp-3);
  font-size: var(--fs-14);
  color: var(--c-text);
  background: var(--c-surface);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
}

.list-btn:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}

.list-btn-danger {
  color: var(--c-danger);
  border-color: var(--c-danger);
}

/*
 * R32：批量操作的目标选择区。
 * .list-field 让"标签 + 下拉 + 按钮"成为一个视觉整体，避免下拉孤零零地
 * 夹在两个按钮之间被当成装饰。
 */
.list-field {
  display: flex;
  align-items: center;
  gap: var(--sp-1);
}

.list-field-label {
  color: var(--c-muted);
  font-size: var(--fs-12);
  white-space: nowrap;
}

/* 目标为空时说明原因，而不是让控件凭空消失。 */
.list-hint {
  padding: var(--sp-1) var(--sp-2);
  font-size: var(--fs-12);
  color: var(--c-muted);
  background: var(--c-surface);
  border: 1px dashed var(--c-border);
  border-radius: var(--radius-sm);
  white-space: nowrap;
}

/* 成功反馈：与错误同等重要（R32），不能只做错误不做成功。 */
.list-notice {
  margin: 0;
  padding: var(--sp-2) var(--sp-3);
  font-size: var(--fs-12);
  color: var(--c-accent);
  background: var(--c-surface);
  border-bottom: 1px solid var(--c-border);
}

.list-select {
  max-width: 140px;
  padding: var(--sp-1);
  font-size: var(--fs-14);
  color: var(--c-text);
  background: var(--c-surface);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
}

.list-body {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  overscroll-behavior-y: contain;
  display: flex;
  flex-direction: column;
  gap: var(--sp-3);
  padding: var(--sp-3);
}

/*
 * 【审查修正 M3.2-R28】列表项**禁止收缩**。
 *
 * 实测现象："笔记多了以后，卡片内边距下边贴底，甚至被底边截断"。
 *
 * 根因：`.list-body` 是 flex column 容器，子项默认 `flex-shrink: 1`；而
 * `.card` 带 `overflow: hidden`，按 CSS 规范 `overflow != visible` 的元素其
 * 自动最小尺寸（automatic minimum size）解析为 **0**，于是卡片可以被压缩到
 * 任意矮 —— 内容被 `overflow: hidden` 裁掉。笔记少时不触发（没超出容器高度），
 * 笔记多了超出后才出现，这也解释了"仅笔记多时出现"。
 *
 * 修复：显式 `flex: 0 0 auto`。
 */
.list-body > * {
  flex: 0 0 auto;
}

.list-error {
  margin: 0;
  padding: var(--sp-2) var(--sp-3);
  font-size: var(--fs-14);
  color: var(--c-danger);
}

.list-empty,
.list-loading,
.list-cap {
  margin: 0;
  padding: var(--sp-4);
  font-size: var(--fs-14);
  color: var(--c-muted);
  text-align: center;
}

.list-empty-text {
  margin: 0 0 var(--sp-3);
}

.list-empty-btn {
  padding: var(--sp-2) var(--sp-4);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--c-text);
  font-size: var(--fs-14);
  cursor: pointer;
}

.list-sentinel {
  height: 1px;
}

/*
 * 4.12 骨架屏：复用卡片轮廓，禁止首屏空白。
 *
 * 三条要点（实测"屏闪 / 抖动 / 黑影"逐条对应）：
 *
 * ① **黑影**：填充色不能复用 `--c-border`。border 色是为 1px 描边调的，拿来
 *    作大面积填充块明显偏重，脉动时整片区域像影子在闪。改用专用 `--c-skeleton`
 *    （只比背景略深）。同理，渐变两端**不能写 `transparent`** —— 它在渐变里
 *    等于 `rgba(0,0,0,0)`，与浅色高光插值时中段会经过"黑色透明"而发暗，
 *    这是 CSS 渐变的经典陷阱。这里两端直接用 `--c-skeleton` 自身，无透明插值。
 *
 * ② **屏闪**：用 shimmer（高光横向扫过）而不是整块 opacity 脉动。脉动是
 *    "整片一起亮灭"，对比强烈；shimmer 任一小块始终只有一条窄高光经过，
 *    其余部分恒定不动，视觉上平顺得多（这也是 Ant Design / Material 的做法）。
 *
 * ③ **抖动**：骨架屏必须与真实卡片**同构且等高**。同构由模板加 `card-${mode}`
 *    保证；等高由下面的 min-height 保证。占位形状不像、高度不接近，数据返回
 *    瞬间就会整体重排 —— 骨架屏的意义是占位，占位不像就失去了平顺切换的前提。
 */
.card-skeleton {
  gap: var(--sp-2);
  padding: var(--sp-3);
}

/* 高度贴近真实卡片：卡片态含两行摘要，列表 / 紧凑是单行。 */
.card-skeleton.card-card {
  min-height: 124px;
}

.card-skeleton.card-list {
  min-height: 44px;
}

.card-skeleton.card-compact {
  min-height: 36px;
}

.sk-line {
  height: 12px;
  border-radius: var(--radius-sm);
  background-color: var(--c-skeleton);
  background-image: linear-gradient(
    90deg,
    var(--c-skeleton) 0%,
    var(--c-skeleton-hi) 50%,
    var(--c-skeleton) 100%
  );
  background-repeat: no-repeat;
  background-size: 400% 100%;
  animation: sk-shimmer 1.4s ease-in-out infinite;
}

/* 竖排（卡片态）：标题 / 摘要 / 元信息各占一行。 */
.card-skeleton.card-card .sk-title {
  width: 45%;
  height: 16px;
}

.card-skeleton.card-card .sk-excerpt {
  width: 90%;
  /* 模拟两行摘要，让占位高度贴近真实卡片。 */
  height: 40px;
}

.card-skeleton.card-card .sk-meta {
  width: 30%;
}

/* 横排（列表 / 紧凑态）：三段挤在一行，与真实卡片一致。
   宽度必须改由 flex 分配 —— 竖排那套百分比在横排下会互相挤压换行。 */
.card-skeleton.card-list .sk-title,
.card-skeleton.card-compact .sk-title {
  flex: 0 1 30%;
  width: auto;
  height: 14px;
}

.card-skeleton.card-list .sk-excerpt {
  flex: 1 1 auto;
  width: auto;
  height: 14px;
}

.card-skeleton.card-compact .sk-excerpt {
  display: none;
}

.card-skeleton.card-list .sk-meta,
.card-skeleton.card-compact .sk-meta {
  flex: 0 0 22%;
  width: auto;
  height: 14px;
}

@keyframes sk-shimmer {
  0% {
    background-position: 100% 50%;
  }
  100% {
    background-position: 0 50%;
  }
}

@media (prefers-reduced-motion: reduce) {
  .sk-line {
    animation: none;
  }
}
</style>
