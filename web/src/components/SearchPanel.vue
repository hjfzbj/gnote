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
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { api, ApiRequestError } from '../api/client'
import type { SearchItem, SearchResult } from '@shared/types'
import { splitHighlight } from '../search/highlight'
import { hasMorePages, SEARCH_PAGE_SIZE } from '../search/paging'
import { listContext } from '../state/listContext'
import { armSearchNav } from '../state/searchNav'
import { pushRecentSearch, recentSearches } from '../state/recents'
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

// ── 收窄 chip（与列表筛选器**同一套**组件，两项互斥）───────────────────

/**
 * 4.10：「chip 的默认值取自**当前列表所处的文件夹 / 标签上下文**（用户从"工作"
 * 文件夹列表里按 `Ctrl+K`，则默认选中"当前文件夹"），但可随时手动取消。」
 *
 * **上下文为空时 chip 禁用，而不是隐藏**：隐藏会让"顶部固定一行筛选 chip"这一
 * 条在大多数时候不成立（用户会以为根本没有收窄功能），而禁用 + `title` 说明
 * 原因则如实反映"当前列表没有按文件夹 / 标签筛选，故无可收窄的上下文"。
 *
 * 【本批登记为已知缺口】列表的文件夹 / 标签筛选入口（侧边栏导航，4.4.4）尚未
 * 落地，故 `listContext` 目前恒为空、两枚 chip 处于禁用态。它一旦落地，本组件
 * **不需要任何改动**——`listContext` 有值后 chip 自动可点、默认选中项自动生效。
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
  // （空状态一栏定义的是"搜过了但没有结果"）。带上下文收窄的列表能力归
  // 侧边栏落地后的 listContext，届时也是用户显式输入才查。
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
 */
function onEnter(): void {
  if (q.value.trim()) pushRecentSearch(q.value)
  resetAndSearch()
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
</script>

<template>
  <div class="sp-mask" @click.self="emit('close')">
    <div class="sp" role="dialog" aria-modal="true" aria-label="搜索笔记">
      <div class="sp-top">
        <input
          ref="inputEl"
          v-model="q"
          class="sp-input"
          type="search"
          placeholder="搜索笔记标题…"
          aria-label="搜索关键词"
          @keydown.enter="onEnter"
        />
        <button
          class="sp-scope"
          type="button"
          :aria-pressed="scope === 'full'"
          :title="scope === 'title' ? '当前：仅标题，点击切全文' : '当前：全文，点击切仅标题'"
          @click="scope = scope === 'title' ? 'full' : 'title'"
        >
          {{ scope === 'title' ? '仅标题' : '全文' }}
        </button>
      </div>

      <!--
        4.8：未输入时展示**最近搜索**（最多 10 条，纯本地）。
        独立成行而不是塞进输入框那一排：输入框右侧已有"仅标题 / 全文"开关，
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

      <!-- 4.10：顶部固定一行筛选 chip，两项互斥，与列表筛选器同一套组件 -->
      <div class="sp-chips">
        <FilterChip
          :text="folderLabel"
          :on="folderOn"
          :disabled="!hasFolder"
          :title="hasFolder ? folderLabel : '当前列表没有按文件夹筛选'"
          @click="onFolderChip"
        />
        <FilterChip
          :text="tagLabel"
          :on="tagOn"
          :disabled="!hasTag"
          :title="hasTag ? tagLabel : '当前列表没有按标签筛选'"
          @click="onTagChip"
        />
        <span class="sp-grow" />
        <span v-if="searched" class="sp-total">共 {{ total }} 条</span>
      </div>

      <!-- 3.3：total 上限 1000 的提示（hasMore 为真时必须出现） -->
      <p v-if="hasMore" class="sp-warn" role="status">
        结果过多，仅显示前 1000 条，请用文件夹 / 标签收窄
      </p>
      <p v-if="errorText" class="sp-err" role="status">{{ errorText }}</p>

      <div class="sp-list">
        <template v-if="items.length">
          <button
            v-for="it in items"
            :key="it.uid"
            type="button"
            class="sp-item"
            @click="onOpen(it.uid)"
          >
            <span class="sp-title">
              {{ it.title || '（无标题）' }}
              <span v-if="it.isArchived" class="sp-badge">已归档</span>
            </span>
            <!-- 纯文本切段渲染，全程不碰 v-html（5.4.3.1 P0） -->
            <span class="sp-excerpt">
              <template v-for="(seg, i) in segmentsOf(it)" :key="i">
                <span v-if="seg.hit" class="sp-hl">{{ seg.text }}</span>
                <template v-else>{{ seg.text }}</template>
              </template>
            </span>
          </button>
          <button v-if="canLoadMore" class="sp-more" type="button" @click="loadMore">
            加载更多
          </button>
          <!--
            结束文案必须区分两种"到底了"：hasMore = 撞 1000 条硬上限（还有更多
            没显示）；!hasMore = 全部结果已显示。混成一句会让只有 3 条结果的
            搜索也显示"（上限 1000）"，用户以为搜索结果被截断了。
          -->
          <p v-else-if="items.length > 0" class="sp-end">
            <template v-if="hasMore">已显示 {{ items.length }} 条（上限 1000）</template>
            <template v-else>已显示全部 {{ items.length }} 条</template>
          </p>
        </template>

        <!-- 4.10 空状态：一句说明 + 一个主操作按钮 + 一句提示 -->
        <div v-else-if="showEmptyState" class="sp-empty">
          <p class="sp-empty-t">无结果</p>
          <p class="sp-empty-h">{{ emptyHint }}</p>
          <button class="sp-create" type="button" @click="createWithTitle">
            新建「{{ q }}」这篇笔记
          </button>
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.sp-mask {
  position: fixed;
  inset: 0;
  background: rgb(0 0 0 / 45%);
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
  background: var(--c-surface);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-lg);
  box-shadow: var(--shadow-3);
  overflow: hidden;
}
.sp-top {
  display: flex;
  gap: var(--sp-2);
  padding: var(--sp-3);
  border-bottom: 1px solid var(--c-border);
}
.sp-input {
  flex: 1 1 auto;
  min-width: 0;
  min-height: var(--tap-min);
  padding: var(--sp-2) var(--sp-3);
  font-size: var(--fs-16);
  color: var(--c-text);
  background: var(--c-bg);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
}
.sp-input:focus {
  border-color: var(--c-accent);
}
.sp-scope {
  flex: 0 0 auto;
  min-height: var(--tap-min);
  padding: 0 var(--sp-3);
  font-size: var(--fs-14);
  color: var(--c-muted);
  background: var(--c-bg);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
}
.sp-recents {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  flex-wrap: wrap;
  padding: var(--sp-2) var(--sp-3);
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
.sp-chips {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  padding: var(--sp-2) var(--sp-3);
  border-bottom: 1px solid var(--c-border);
}
.sp-grow {
  flex: 1 1 auto;
}
.sp-total {
  font-size: var(--fs-12);
  color: var(--c-muted);
}
.sp-warn {
  margin: 0;
  padding: var(--sp-2) var(--sp-3);
  font-size: var(--fs-12);
  color: var(--c-warning);
  background: var(--c-bg);
}
.sp-err {
  margin: 0;
  padding: var(--sp-2) var(--sp-3);
  font-size: var(--fs-12);
  color: var(--c-danger);
}
.sp-list {
  flex: 1 1 auto;
  min-height: 0;
  overflow-y: auto;
  padding: var(--sp-2) 0;
}
.sp-item {
  display: flex;
  flex-direction: column;
  gap: var(--sp-1);
  width: 100%;
  text-align: left;
  padding: var(--sp-2) var(--sp-3);
  background: transparent;
  border: none;
}
.sp-item:hover {
  background: var(--c-bg);
}
.sp-title {
  font-size: var(--fs-14);
  color: var(--c-text);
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
.sp-more {
  width: 100%;
  padding: var(--sp-2);
  font-size: var(--fs-14);
  color: var(--c-accent);
  background: transparent;
  border: none;
}
.sp-end {
  margin: 0;
  padding: var(--sp-2) var(--sp-3);
  font-size: var(--fs-12);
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
  background: var(--c-bg);
  border: 1px solid var(--c-accent);
  border-radius: var(--radius-sm);
  min-height: var(--tap-min);
}
</style>
