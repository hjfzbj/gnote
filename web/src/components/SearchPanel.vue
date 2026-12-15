<script setup lang="ts">
// 4.10 搜索面板（`Ctrl+K` 模态框）+ 5.4.3.1 的收窄与摘要口径。
//
// 四条硬约束，逐条对应方案书：
//  ① **覆盖层，不占栏**：模态框覆盖全屏（4.10 表格"桌面布局 = 覆盖层"）；
//  ② **收窄 chip 与列表复用同一套**（4.10 原文），两项**互斥**，
//     与 6.4 端点"`folderId` / `tagId` 不可同时传"一致；
//  ③ **摘要只用纯文本 + 偏移量**（5.4.3.1：服务端不返回任何由正文拼出的 HTML，
//     前端不得对搜索结果使用 `v-html`）；
//  ④ **`total` 上限 1000**：`hasMore` 为真时顶部必须提示"结果过多，仅显示前
//     1000 条，请用文件夹 / 标签收窄"（3.3 的统计上限）。
//
// ── 【第七十三轮】按行业标准重做外观与键盘交互 ────────────────────────────
//
// 用户反馈"当前搜索窗体太丑"。查了四款主流产品的 `Ctrl+K` 面板（Notion Quick
// Find、VS Code Quick Open、Obsidian 快速切换、Bear 搜索），它们的收敛形态是
// **同一套**，本面板此前缺的正是这套里的四件事：
//
//  ① **图标 + 无边框输入行**：放大镜在左、输入框无边框（边框由整行承担），
//     右侧一个次级控件（范围切换）。此前是"带边框的输入框 + 一个描述当前状态的
//     文字按钮"，两个方框并排，视觉重心落在按钮上而不是输入词上。
//  ② **范围是"分段控件"而不是"单按钮状态"**（标题 | 全文）：单按钮的文案描述的
//     是**当前状态**（"仅标题"），用户必须点一下才知道另一半是什么；分段控件把
//     两个选项同时摊开，当前项高亮 —— Notion 的"Search in"、GitHub 的 scope 都是
//     这个形态。**这不是审美问题**：范围选错（在标题里搜正文里的词）会得到 0 条
//     结果，而旧按钮把"当前范围"写成一句灰字，用户很难意识到自己选错过。
//  ③ **结果列表是真正的 listbox**：`↑↓` 移动、`Enter` 打开、当前项高亮、`Esc`
//     关闭，并带 `role=combobox` + `aria-activedescendant`（焦点始终留在输入框）。
//     键盘路径是这类面板的**主要**使用方式（VS Code / Obsidian / Raycast 都是打完
//     字直接回车），只有鼠标可点的结果列表等于少了一半功能。
//  ④ **空输入要有内容**：显示"最近搜索"（4.8）+「最近查看」（本地 50 条里的前 6
//     条）。此前空输入时面板下半部是一片空白，打开就让人觉得"是不是坏了"。
//
// 另外补了两处状态可见性：查询中显示轻量指示（`sp-busy`）与首屏骨架，底栏常驻
// 一行快捷键提示（与命令面板 `cp-foot` 同一口径，两个模态框不该有两种说法）。
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { Clock, CornerDownLeft, FileText, Search } from '@lucide/vue'
import { api, ApiRequestError } from '../api/client'
import type { SearchItem, SearchResult } from '@shared/types'
import { splitHighlight } from '../search/highlight'
import { hasMorePages, SEARCH_PAGE_SIZE } from '../search/paging'
import { listContext } from '../state/listContext'
import { armSearchNav } from '../state/searchNav'
import { pushRecentSearch, recentNotes, recentSearches } from '../state/recents'
import FilterChip from './FilterChip.vue'

const emit = defineEmits<{ (e: 'close'): void }>()
const router = useRouter()

// ── 查询状态 ──────────────────────────────────────────────────────────

const q = ref('')
/**
 * 5.4 表格：「`Ctrl+K` **默认标题模式**，可切换全文」。
 *
 * 默认 `title` 不是保守，而是这个面板的第一用途就是**快速切换**（按标题
 * 定位到某篇笔记跳过去）；全文检索是"想不起来在哪篇"时的第二用途，由用户显式切。
 */
const scope = ref<'title' | 'full'>('title')

const items = ref<SearchItem[]>([])
const total = ref(0)
const hasMore = ref(false)
const offset = ref(0)
const loading = ref(false)
const errorText = ref('')
/** 是否已发起过一次查询（区分"还没搜"与"搜了没有"）。 */
const searched = ref(false)

/** 键盘光标：结果列表里当前高亮的那一行（`-1` 表示没有可选项）。 */
const cursor = ref(0)

// ── 收窄 chip（与列表筛选器**同一套**组件，两项互斥）───────────────────

/**
 * 4.10：「chip 的默认值取自**当前列表所处的文件夹 / 标签上下文**（用户从"工作"
 * 文件夹列表里按 `Ctrl+K`，则默认选中"当前文件夹"），但可随时手动取消。」
 *
 * **上下文为空时 chip 禁用，而不是隐藏**：隐藏会让"顶部固定一行筛选 chip"这一
 * 条在大多数时候不成立（用户会以为根本没有收窄功能），而禁用 + `title` 说明
 * 原因则如实反映"当前列表没有按文件夹 / 标签筛选，故无可收窄的上下文"。
 */
const ctx = listContext()
const folderOn = ref(ctx.folderId !== null)
const tagOn = ref(ctx.tagId !== null)

const hasFolder = computed(() => ctx.folderId !== null)
const hasTag = computed(() => ctx.tagId !== null)

const folderLabel = computed(() => ctx.folderName || '当前文件夹')
const tagLabel = computed(() => ctx.tagName || '当前标签')

/**
 * 互斥：选中一个自动取消另一个。
 *
 * 这不是 UI 偏好——6.4 端点规定 `folderId` / `tagId` **不可同时传**，
 * 同时传会直接 400 INFINITE_ARGUMENT。
 */
function onFolderChip(): void {
  folderOn.value = !folderOn.value
  if (folderOn.value) tagOn.value = false
  resetAndSearch()
}
function onTagChip(): void {
  tagOn.value = !tagOn.value
  if (tagOn.value) folderOn.value = false
  resetAndSearch()
}

const activeFolderId = computed(() => (folderOn.value ? ctx.folderId : null))
const activeTagId = computed(() => (tagOn.value ? ctx.tagId : null))

// ── 查询 ──────────────────────────────────────────────────────────────

let seq = 0 // 请求序号：只有**最后一次**查询的结果才允许落地

async function run(reset: boolean): Promise<void> {
  const term = q.value.trim()
  if (term === '') {
    items.value = []
    total.value = 0
    hasMore.value = false
    searched.value = false
    loading.value = false
    cursor.value = 0
    return
  }
  if (reset) offset.value = 0
  const mine = ++seq
  loading.value = true
  errorText.value = ''
  try {
    const params = new URLSearchParams({
      q: term,
      scope: scope.value,
      offset: String(offset.value),
      limit: String(SEARCH_PAGE_SIZE),
    })
    const f = activeFolderId.value
    const t = activeTagId.value
    if (f !== null) params.set('folderId', String(f))
    if (t !== null) params.set('tagId', String(t))
    // 6.4 的搜索响应是专用契约 `{ data, total, hasMore }`（无 cursor、不经
    // WriteData 包装），必须 `full: true` 拿整个响应体——api.get 默认只解包
    // `json.data`，少了 full 会把 items 数组当成响应体，`r.total` 恒 undefined，
    // 表现为"搜任何词都显示无结果"。
    const r = await api.get<SearchResult>(`/api/search?${params.toString()}`, { full: true })
    if (mine !== seq) return // 已被更新的查询取代
    if (reset) items.value = r.data ?? []
    else items.value = [...items.value, ...(r.data ?? [])]
    total.value = r.total ?? 0
    hasMore.value = !!r.hasMore
    searched.value = true
    // 换关键词时把光标回到第一条；翻页追加时保持原位（否则用户按了 3 次 ↓
    // 再点"加载更多"，光标会莫名其妙跳回顶部）。
    if (reset) cursor.value = 0
  } catch (e) {
    if (mine !== seq) return
    errorText.value = e instanceof ApiRequestError ? e.message : '搜索失败'
    if (reset) items.value = []
  } finally {
    if (mine === seq) loading.value = false
  }
}

function resetAndSearch(): void {
  offset.value = 0
  void run(true)
}

/** 200 ms 防抖：中文输入法下每个候选字都会触发 input，不防抖会打爆 FTS。 */
let debounce: number | null = null
watch(q, () => {
  if (debounce !== null) clearTimeout(debounce)
  debounce = window.setTimeout(() => {
    debounce = null
    void run(true)
  }, 200)
})
watch(scope, resetAndSearch)

/**
 * 是否还能翻页。
 *
 * **判据本体在 `search/paging.ts`**（有单测）：6.4 规定 `hasMore` 的语义是
 * "命中数超过 `total`（即被截断）"，**不是"还有下一页"** —— "还有没有下一页"
 * 只有 `total` 知道。曾把判据写成"offset 没到 1000 就能翻"，结果 3 条结果
 * 也渲染一个"加载更多"：点一次发一个必然为空的请求，最后还显示
 * "已显示 3 条（上限 1000）"，把"全部显示完"说成"被上限截断"。
 */
const canLoadMore = computed(() =>
  hasMorePages({
    searched: searched.value,
    count: items.value.length,
    offset: offset.value,
    hasMore: hasMore.value,
    total: total.value,
  }),
)

function loadMore(): void {
  if (!canLoadMore.value) return
  offset.value += SEARCH_PAGE_SIZE
  void run(false)
}

onMounted(() => {
  // 打开即聚焦输入框（4.12：焦点进入模态框）。这里**不**代查一次：
  // 空查询时后端返回空结果集，"打开就列一圈笔记"不是 4.10 要求的行为
  // （空状态一栏定义的是"搜过了但没有结果"）。空输入时展示的是**本地**的
  // 最近搜索与最近查看，不发请求。
  void nextTick(() => inputEl.value?.focus())
})

// ── 结果渲染 ──────────────────────────────────────────────────────────

/**
 * 摘要高亮：**只切段，不拼 HTML**。
 *
 * `splitHighlight` 返回 `{text, hit}[]`，模板用 `{{ seg.text }}` 渲染 ——
 * 正文里就算写了 `<img src=x onerror=...>`，它也只是一段字符串，永远不会被
 * 解析成标签。这条路一旦改成 `v-html`（哪怕是"先转义再拼 <mark>"），
 * 就是 5.4.3.1 明文禁止的存储型 XSS。
 */
function segmentsOf(it: SearchItem) {
  return splitHighlight(it.excerpt, it.matches)
}

function onOpen(uid: string): void {
  armSearchNav(q.value)
  // 4.8：打开了某条结果 = 这次搜索"成了"，记进最近搜索（最多 10 条）。
  pushRecentSearch(q.value)
  emit('close')
  void router.push(`/note/${uid}`)
}

/**
 * 回车 = 一次**确定的**搜索（4.8：记入最近搜索）。
 *
 * 不能把记账挂在防抖的 `run()` 上：中文输入法下"周报"会先后触发"周""周报"
 * 两次查询，防抖只压掉中间态的**请求**，压不掉"用户其实想搜的是哪个词"。
 * 回车（以及点开某条结果）才是用户表达了意图的时刻。
 *
 * 【第七十三轮】有结果时回车直接打开光标所在的那条 —— 行业口径一致
 * （VS Code / Obsidian / Notion 的搜索面板里，Enter 是"打开当前项"而不是
 * "再搜一次"；再搜一次没有任何意义，输入时已经在搜了）。仅当**没有结果**时
 * 才退化成"重跑一次 + 记入最近搜索"，那是用户想确认"真的搜不到"。
 */
function onEnter(): void {
  const hit = items.value[cursor.value]
  if (hit) {
    onOpen(hit.uid)
    return
  }
  if (q.value.trim()) pushRecentSearch(q.value)
  resetAndSearch()
}

/** ↑↓ 移动光标：**夹紧**而不是环绕（列表末端再按 ↓ 停在最后一条）。 */
function moveCursor(delta: number): void {
  if (items.value.length === 0) return
  const next = Math.min(items.value.length - 1, Math.max(0, cursor.value + delta))
  if (next === cursor.value) return
  cursor.value = next
  // 让高亮项始终可见：滚动的是结果列表本身（`block: 'nearest'` 不会牵动整页）。
  void nextTick(() => {
    const el = document.getElementById(`sp-row-${next}`)
    el?.scrollIntoView({ block: 'nearest' })
  })
}

function useRecent(w: string): void {
  q.value = w
  resetAndSearch()
}

/** 空状态的"新建该标题的笔记"入口（4.10 / 5.13）。 */
async function createWithTitle(): Promise<void> {
  const t = q.value.trim()
  if (!t) return
  try {
    const n = await api.post<{ uid: string }>('/api/notes', { title: t, content: '' })
    emit('close')
    void router.push(`/note/${n.uid}`)
  } catch (e) {
    errorText.value = e instanceof ApiRequestError ? e.message : '创建失败'
  }
}

// ── 4.12 模态框：锁滚动 / Esc 关闭 / 焦点归还 ─────────────────────────

const inputEl = ref<HTMLInputElement | null>(null)
let prevFocus: HTMLElement | null = null
let prevOverflow = ''

function onKey(e: KeyboardEvent): void {
  if (e.key === 'Escape') {
    e.stopPropagation()
    emit('close')
  }
}

onMounted(() => {
  prevFocus = document.activeElement as HTMLElement | null
  prevOverflow = document.body.style.overflow
  document.body.style.overflow = 'hidden'
  // 挂在 window 上而不是用 @keydown.esc：遮罩与面板都是 div，没有焦点时收不到
  // 键盘事件，写在元素上等于永远不触发（App.vue 的同款注释）。
  window.addEventListener('keydown', onKey, true)
})

onBeforeUnmount(() => {
  window.removeEventListener('keydown', onKey, true)
  document.body.style.overflow = prevOverflow
  if (debounce !== null) clearTimeout(debounce)
  // 焦点归还：不还会让键盘用户"关掉模态框后焦点丢失"，Tab 从 body 重新开始。
  prevFocus?.focus?.()
})

/** 可能原因：只在**确实搜过且无结果**时给出，避免对空输入说教。 */
const emptyHint = computed(() => {
  if (scope.value === 'title') return '试试切换到「全文」搜索，或换个关键词'
  if (activeFolderId.value !== null || activeTagId.value !== null)
    return '试试取消文件夹 / 标签收窄，改为全局搜索'
  return '检查关键词是否有错别字，或这篇笔记还没创建'
})

// 供模板判断：搜索词为空时不显示任何结果区（也就不显示"无结果"）。
const showEmptyState = computed(() => searched.value && items.value.length === 0 && !loading.value)

/** 空输入的落地页：本地最近查看（前 6 条），与命令面板同口径。 */
const idleRecents = computed(() => recentNotes.value.slice(0, 6))

/** 打开"最近查看"里的一条：不进最近搜索（那不是一次搜索）。 */
function openRecent(uid: string): void {
  emit('close')
  void router.push(`/note/${uid}`)
}
</script>

<template>
  <div class="sp-mask" @click.self="emit('close')">
    <div class="sp" role="dialog" aria-modal="true" aria-label="搜索笔记">
      <!-- ① 输入行：左图标 + 无边框输入 + 右侧分段控件（见文件头注释） -->
      <div class="sp-top">
        <Search :size="16" class="sp-ico" aria-hidden="true" />
        <input
          ref="inputEl"
          v-model="q"
          class="sp-input"
          type="text"
          role="combobox"
          aria-expanded="true"
          aria-controls="sp-list"
          aria-autocomplete="list"
          :aria-activedescendant="items.length ? `sp-row-${cursor}` : undefined"
          placeholder="搜索笔记…"
          aria-label="搜索关键词"
          autocomplete="off"
          spellcheck="false"
          @keydown.enter.prevent="onEnter"
          @keydown.down.prevent="moveCursor(1)"
          @keydown.up.prevent="moveCursor(-1)"
        />
        <span v-if="loading" class="sp-busy" aria-hidden="true">搜索中…</span>
        <div class="sp-scope" role="group" aria-label="搜索范围">
          <button
            type="button"
            class="sp-seg"
            :class="{ on: scope === 'title' }"
            data-scope="title"
            :aria-pressed="scope === 'title'"
            title="只匹配笔记标题（适合按名字找）"
            @click="scope = 'title'"
          >
            标题
          </button>
          <button
            type="button"
            class="sp-seg"
            :class="{ on: scope === 'full' }"
            data-scope="full"
            :aria-pressed="scope === 'full'"
            title="匹配标题与正文（适合想不起在哪篇）"
            @click="scope = 'full'"
          >
            全文
          </button>
        </div>
      </div>

      <!--
        4.10：顶部固定一行筛选 chip，两项互斥，与列表筛选器同一套组件。
        【第十四轮】补 `kind`：文件夹与标签各有图标 + 外形（FilterChip 处的
        行业评审）——此前两者选中样式完全一样，用户无法区分在按哪个收窄。
      -->
      <div class="sp-chips">
        <FilterChip
          kind="folder"
          :text="folderLabel"
          :on="folderOn"
          :disabled="!hasFolder"
          :title="hasFolder ? folderLabel : '当前列表没有按文件夹筛选'"
          @click="onFolderChip"
        />
        <FilterChip
          kind="tag"
          :text="tagLabel"
          :on="tagOn"
          :disabled="!hasTag"
          :title="hasTag ? tagLabel : '当前列表没有按标签筛选'"
          @click="onTagChip"
        />
        <span class="sp-grow" />
        <span v-if="searched" class="sp-total">共 {{ total }} 条</span>
      </div>

      <!--
        D3：查询串语法边界。
        这是**独立静态元素**，不挂进 sp-recents、也不带 v-if：
        最近搜索为空（首次使用）时也必须能看到，避免用户反复尝试
        `foo AND bar` 却得不到预期结果。
      -->
      <p class="sp-syntax-hint">支持空格分词与引号短语；不支持 AND / OR / NOT 等操作符</p>

      <!--
        4.8：未输入时展示**最近搜索**（最多 10 条，纯本地）。
        独立成行而不是塞进输入框那一排：输入框右侧已有范围分段控件，
        再挤进几个词会让顶栏在小屏上换行，而这一行本身只在空输入时出现。
      -->
      <div v-if="recentSearches.length" class="sp-recents">
        <span class="sp-recents-label">最近搜索</span>
        <button
          v-for="w in recentSearches"
          :key="w"
          type="button"
          class="sp-recent"
          @click="useRecent(w)"
        >
          {{ w }}
        </button>
      </div>

      <!-- 3.3：total 上限 1000 的提示（hasMore 为真时必须出现） -->
      <p v-if="hasMore" class="sp-warn" role="status">
        结果过多，仅显示前 1000 条，请用文件夹 / 标签收窄
      </p>
      <p v-if="errorText" class="sp-err" role="status">{{ errorText }}</p>

      <!-- ② 结果列表：真正的 listbox（↑↓ / Enter / aria-activedescendant） -->
      <ul v-if="items.length" id="sp-list" class="sp-list" role="listbox" aria-label="搜索结果">
        <li
          v-for="(it, i) in items"
          :id="`sp-row-${i}`"
          :key="it.uid"
          class="sp-item"
          :class="{ 'is-cursor': i === cursor }"
          role="option"
          :aria-selected="i === cursor ? 'true' : 'false'"
          @mouseenter="cursor = i"
          @click="onOpen(it.uid)"
        >
          <FileText :size="15" class="sp-ico sp-item-ico" aria-hidden="true" />
          <span class="sp-item-main">
            <span class="sp-title">
              {{ it.title || '（无标题）' }}
              <span v-if="it.isArchived" class="sp-badge">已归档</span>
            </span>
            <!-- 纯文本切段渲染，全程不碰 v-html（5.4.3.1 P0） -->
            <span class="sp-excerpt">
              <template v-for="(seg, n) in segmentsOf(it)" :key="n">
                <span v-if="seg.hit" class="sp-hl">{{ seg.text }}</span>
                <template v-else>{{ seg.text }}</template>
              </template>
            </span>
          </span>
          <CornerDownLeft v-if="i === cursor" :size="14" class="sp-enter" aria-hidden="true" />
        </li>
        <li class="sp-listfoot" role="presentation">
          <button v-if="canLoadMore" class="sp-more" type="button" @click="loadMore">
            加载更多
          </button>
          <!--
            结束文案必须区分两种"到底了"：hasMore = 撞 1000 条硬上限（还有更多
            没显示）；!hasMore = 全部结果已显示。混成一句会让只有 3 条结果的
            搜索也显示"（上限 1000）"，用户以为搜索结果被截断了。
          -->
          <p v-else class="sp-end">
            <template v-if="hasMore">已显示 {{ items.length }} 条（上限 1000）</template>
            <template v-else>已显示全部 {{ items.length }} 条</template>
          </p>
        </li>
      </ul>

      <!-- ③ 查询中：骨架（比"一片空白"更能说明"正在搜"） -->
      <div v-else-if="loading" class="sp-list sp-skel" aria-hidden="true">
        <div v-for="i in 3" :key="`sk-${i}`" class="sp-skel-row">
          <span class="sp-skel-line w60" />
          <span class="sp-skel-line w90" />
        </div>
      </div>

      <!-- 4.10 空状态：一句说明 + 一个主操作按钮 + 一句提示 -->
      <div v-else-if="showEmptyState" class="sp-empty">
        <p class="sp-empty-t">无结果</p>
        <p class="sp-empty-h">{{ emptyHint }}</p>
        <button class="sp-create" type="button" @click="createWithTitle">
          新建「{{ q }}」这篇笔记
        </button>
      </div>

      <!-- ④ 空输入落地页：最近查看（本地）+ 一句怎么用的提示 -->
      <div v-else class="sp-idle">
        <template v-if="idleRecents.length">
          <p class="sp-idle-t">最近查看</p>
          <button
            v-for="r in idleRecents"
            :key="r.uid"
            type="button"
            class="sp-idle-item"
            @click="openRecent(r.uid)"
          >
            <Clock :size="15" class="sp-ico" aria-hidden="true" />
            <span class="sp-idle-text">{{ r.title || '未命名笔记' }}</span>
          </button>
        </template>
        <p v-else class="sp-idle-h">输入关键词，搜索笔记标题或正文</p>
      </div>

      <p class="sp-foot">↑↓ 选择 · Enter 打开 · Esc 关闭</p>
    </div>
  </div>
</template>

<style scoped>
.sp-mask {
  position: fixed;
  inset: 0;
  /* 全站唯一的模态遮罩色（tokens.css）。纯 alpha，不含模糊。 */
  background: var(--scrim, rgb(0 0 0 / 45%));
  display: flex;
  align-items: flex-start;
  justify-content: center;
  /*
   * 【M3 第 4 批 · 响应式 · 第三轮】基础态（移动端）用**固定 16px** 而不是 `8vh`。
   *
   * 搜索面板一打开就要输入，键盘必然弹出。而 `vh` 是**大视口**单位 —— 移动端
   * 键盘弹出时可视高度可能只剩一半，`vh` 仍按完整高度取值，于是
   * `padding-top: 8vh` + `max-height: 76vh` 的面板会**伸到键盘底下**，
   * 下半部分（正是结果列表的尾部）被键盘盖住。
   *
   * `dvh` 是动态视口单位，随键盘/地址栏实时变化；先写 vh 作旧浏览器回退，
   * 再用 dvh 覆盖（不支持 dvh 的浏览器忽略第二条，仍是原来的行为）。
   */
  padding-top: var(--sp-4);
  padding-top: max(var(--sp-4), 4dvh);
  z-index: var(--z-modal);
}
.sp {
  width: min(640px, 92vw);
  max-height: 76vh;
  max-height: 76dvh;
  display: flex;
  flex-direction: column;
  background: var(--c-bg);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-lg);
  box-shadow: var(--shadow-3);
  overflow: hidden;
}

/* ── 输入行 ────────────────────────────────────────────────────────── */
.sp-top {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  padding: var(--sp-3) var(--sp-4);
  border-bottom: 1px solid var(--c-border);
}
.sp-ico {
  flex: 0 0 auto;
  color: var(--c-muted);
}
/*
 * 输入框**无边框**：边框与分隔线由整行承担。带边框的输入框套在带边框的面板里，
 * 会画出两个并排的方框（旧形态），视觉重心落在框上而不是输入词上。
 */
.sp-input {
  flex: 1 1 auto;
  min-width: 0;
  min-height: var(--tap-min);
  padding: 0;
  border: 0;
  background: transparent;
  color: var(--c-text);
  font-size: var(--fs-16);
  outline: none;
}
.sp-input::placeholder {
  color: var(--c-muted);
}
.sp-busy {
  flex: 0 0 auto;
  font-size: var(--fs-12);
  color: var(--c-muted);
}
/*
 * 范围切换：分段控件（两个互斥按钮 + 一个外框），当前段用 surface + 文字色，
 * 未选段透明 + muted。与 GitHub / Notion 的 scope 切换同构。
 */
.sp-scope {
  flex: 0 0 auto;
  display: inline-flex;
  padding: 2px;
  gap: 2px;
  border: 1px solid var(--c-border);
  border-radius: 999px;
  background: var(--c-surface);
}
.sp-seg {
  min-height: 26px;
  padding: 0 10px;
  border: 0;
  border-radius: 999px;
  background: transparent;
  color: var(--c-muted);
  font-size: var(--fs-12);
  cursor: pointer;
}
.sp-seg.on {
  background: var(--c-surface-2);
  color: var(--c-text);
  /* 【第十四轮】激活态不靠字重（P313/P314 同一纪律）：改字重会重排分段控件整条。 */
}
.sp-seg:hover:not(.on) {
  color: var(--c-text);
}

/* ── 收窄 chip / 最近搜索 ──────────────────────────────────────────── */
.sp-chips {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  padding: var(--sp-2) var(--sp-4);
  border-bottom: 1px solid var(--c-border);
}
.sp-grow {
  flex: 1 1 auto;
}
.sp-total {
  font-size: var(--fs-12);
  color: var(--c-muted);
}
.sp-recents {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  flex-wrap: wrap;
  padding: var(--sp-2) var(--sp-4);
  border-bottom: 1px solid var(--c-border);
}
.sp-recents-label {
  flex: 0 0 auto;
  font-size: var(--fs-12);
  color: var(--c-muted);
}
.sp-recent {
  flex: 0 0 auto;
  max-width: 160px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  padding: 2px var(--sp-2);
  font-size: var(--fs-12);
  color: var(--c-muted);
  background: transparent;
  border: 1px solid var(--c-border);
  border-radius: 999px;
  cursor: pointer;
}
.sp-recent:hover {
  background: var(--c-hover);
  color: var(--c-text);
}

/* ── 提示条 ────────────────────────────────────────────────────────── */
.sp-warn {
  margin: 0;
  padding: var(--sp-2) var(--sp-4);
  font-size: var(--fs-12);
  color: var(--c-warning);
  background: var(--c-surface);
}
/* D3：查询语法说明行（静态、始终可见）。 */
.sp-syntax-hint {
  margin: 0;
  padding: var(--sp-2) var(--sp-4);
  font-size: var(--fs-12);
  color: var(--c-muted);
}
.sp-err {
  margin: 0;
  padding: var(--sp-2) var(--sp-4);
  font-size: var(--fs-12);
  color: var(--c-danger);
}

/* ── 结果列表 ──────────────────────────────────────────────────────── */
.sp-list {
  flex: 1 1 auto;
  min-height: 0;
  margin: 0;
  padding: var(--sp-2);
  list-style: none;
  overflow-y: auto;
  overscroll-behavior: contain;
}
.sp-item {
  display: flex;
  align-items: flex-start;
  gap: var(--sp-2);
  padding: var(--sp-2) var(--sp-2);
  border-radius: var(--radius-sm);
  cursor: pointer;
}
/* 当前项（键盘光标 / 鼠标悬停）用选中态底色 —— 与命令面板同一口径。 */
.sp-item:hover,
.sp-item.is-cursor {
  background: var(--c-selected-soft);
}
.sp-item-ico {
  margin-top: 2px;
}
.sp-item-main {
  flex: 1 1 auto;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
}
.sp-title {
  font-size: var(--fs-14);
  color: var(--c-text);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.sp-badge {
  margin-left: var(--sp-2);
  padding: 0 var(--sp-1);
  font-size: var(--fs-12);
  color: var(--c-muted);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-lg);
}
.sp-excerpt {
  font-size: var(--fs-12);
  color: var(--c-muted);
  line-height: var(--lh-body);
  /* 摘要最多两行：超长正文的 snippet 不该把结果项撑成半屏。 */
  display: -webkit-box;
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
  overflow: hidden;
}
.sp-enter {
  flex: 0 0 auto;
  margin-top: 3px;
  color: var(--c-muted);
}
/*
 * 命中高亮：用**背景色 + 当前文字色**，不改文字颜色。
 * 深色主题下把命中文字改成强调色会让对比度掉到 AA 以下（4.6 对比度一行），
 * 而背景色块在两个主题下都稳定。
 *
 * 两行背景是**有意的降级链**：`color-mix()` 只有较新的浏览器认（Baseline
 * 2023），不认的旧浏览器直接忽略第二行、落到第一行的骨架色 —— 两个主题下
 * 都可见。少了第一行，旧浏览器上命中高亮会**整体消失**，而搜索命中了却
 * 看不出命中在哪里，比"高亮不够好看"严重得多。
 */
.sp-hl {
  background: var(--c-skeleton);
  background: color-mix(in srgb, var(--c-accent) 22%, transparent);
  border-radius: 2px;
}
.sp-listfoot {
  padding: 0;
}
.sp-more {
  width: 100%;
  min-height: var(--tap-min);
  padding: var(--sp-2);
  font-size: var(--fs-14);
  color: var(--c-accent);
  background: transparent;
  border: none;
  border-radius: var(--radius-sm);
  cursor: pointer;
}
.sp-more:hover {
  background: var(--c-hover);
}
.sp-end {
  margin: 0;
  padding: var(--sp-2);
  font-size: var(--fs-12);
  color: var(--c-muted);
  text-align: center;
}

/* ── 加载骨架 ──────────────────────────────────────────────────────── */
.sp-skel-row {
  display: flex;
  flex-direction: column;
  gap: 6px;
  padding: var(--sp-3) var(--sp-2);
}
.sp-skel-line {
  display: block;
  height: 10px;
  border-radius: var(--radius-xs);
  background: var(--c-skeleton);
}
.sp-skel-line.w60 {
  width: 60%;
}
.sp-skel-line.w90 {
  width: 90%;
}

/* ── 空状态 / 空输入落地页 ─────────────────────────────────────────── */
.sp-idle {
  flex: 1 1 auto;
  min-height: 0;
  overflow-y: auto;
  padding: var(--sp-2);
}
.sp-idle-t {
  margin: 0;
  padding: var(--sp-2);
  font-size: var(--fs-12);
  color: var(--c-muted);
  letter-spacing: 0.04em;
}
.sp-idle-item {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  width: 100%;
  min-height: var(--tap-min);
  padding: var(--sp-2);
  border: 0;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--c-text);
  font-size: var(--fs-14);
  text-align: left;
  cursor: pointer;
}
.sp-idle-item:hover {
  background: var(--c-hover);
}
.sp-idle-text {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.sp-idle-h {
  margin: 0;
  padding: var(--sp-6) var(--sp-4);
  font-size: var(--fs-14);
  color: var(--c-muted);
  text-align: center;
}
.sp-empty {
  padding: var(--sp-6) var(--sp-4);
  text-align: center;
}
.sp-empty-t {
  margin: 0 0 var(--sp-2);
  font-size: var(--fs-16);
  color: var(--c-text);
}
.sp-empty-h {
  margin: 0 0 var(--sp-4);
  font-size: var(--fs-12);
  color: var(--c-muted);
}
.sp-create {
  padding: var(--sp-2) var(--sp-4);
  font-size: var(--fs-14);
  color: var(--c-text);
  background: var(--c-surface);
  border: 1px solid var(--c-accent);
  border-radius: var(--radius-sm);
  min-height: var(--tap-min);
  cursor: pointer;
}
.sp-create:hover {
  background: var(--c-hover);
}

/* ── 底栏快捷键提示（与命令面板 cp-foot 同一口径）──────────────────── */
.sp-foot {
  margin: 0;
  padding: var(--sp-2) var(--sp-4);
  border-top: 1px solid var(--c-border);
  font-size: var(--fs-12);
  color: var(--c-muted);
}
</style>
