<script setup lang="ts">
// 4.4.2.5 属性面板。
//
// 1.2 明确规定"不使用 `#tag` 行内标签（改用属性面板 + SQLite 存储）"。没有这个
// 面板，标签、别名（参与 FTS 三列搜索）、封面、图标、看板分组属性
// （`kanban_group_by = meta:<属性名>`）全部无处输入。
//
// ── 端点归属（4.4.2.5 明文：**不得一律走 PUT**）────────────────────
//
//   | 字段                        | 端点                       | version |
//   |-----------------------------|----------------------------|---------|
//   | 图标/封面/别名/自定义属性    | PUT /api/notes/:uid        | **带**  |
//   | 标签                        | PUT /api/notes/:uid/tags   | 不带    |
//   | 文件夹                      | PUT /api/notes/:uid/move   | 不带    |
//
// 前三者都在 `metadata` 里，走正常保存（触发版本历史与 FTS 重建）；后两者是
// 覆盖式写入、不存在"基于旧版本修改"的语义 —— 给它们加乐观锁只会制造无意义的
// 409（5.2 写接口表明确排除）。
//
// **metadata 的写操作不在本组件内发 PUT**：编辑器持有 baseVersion 与待落库队列，
// 本组件若自己发一次 PUT，会与自动保存争用同一个 version（"两个请求都拿同一个
// version 提交"→ 后者必然 409）。故 metadata 一律**上抛给编辑器**，由它的
// 保存链路统一提交。这是"面板改属性、编辑器正好有未保存正文"时不产生假冲突的
// 唯一办法。

import { computed, onMounted, ref, watch } from 'vue'
import { api, ApiRequestError } from '../api/client'
import type { Attachment, NoteTagRef, TagItem } from '@shared/types'
import {
  aliasesOf,
  customPropsOf,
  mergeCustomProps,
  metaString,
  withAliases,
  type CustomProp,
  type Metadata,
} from '../metadata/custom'

interface FolderNode {
  id: number
  name: string
  children?: FolderNode[]
}

const props = defineProps<{
  uid: string
  folderId: number | null
  tags: NoteTagRef[]
  metadata: Metadata
  version: number
  createdAt: string
  updatedAt: string
  charCount: number
  readOnly: boolean
}>()

const emit = defineEmits<{
  /** metadata 变更：由编辑器的保存链路提交（PUT + 乐观锁）。 */
  (e: 'metadata', value: Record<string, unknown>): void
  /** 标签已成功写入（本组件直接打端点，无需走保存链路）。 */
  (e: 'tags-changed', value: NoteTagRef[]): void
  /** 文件夹已成功写入。 */
  (e: 'folder-changed', value: number | null): void
  (e: 'error', message: string): void
  (e: 'saved', message: string): void
}>()

// ── 字典数据（标签 / 文件夹树 / 本篇附件）────────────────────────────

const allTags = ref<TagItem[]>([])
const folders = ref<{ id: number; name: string; depth: number }[]>([])
const attachments = ref<Attachment[]>([])
const loadingRefs = ref(true)

/**
 * 4.4.2.5：**必须加 `noteUid` 查询参数，不能前端本地过滤**。
 *
 * 全局列表是游标分页，单篇附件完全可能不在第一页；若前端拉前 N 页再本地筛，
 * 用户有几千附件时要么拉很久、要么漏掉本篇的附件。服务端过滤只在 SQL 上多一个
 * JOIN 条件，成本可忽略。
 */
const ATTACHMENT_LIMIT = 50

async function loadRefs(): Promise<void> {
  loadingRefs.value = true
  try {
    // `getList<T>` 的 T 是 **`ApiResponse<T>.data` 的类型**（一字不差），
    // 不是"数组元素类型" —— 取列表要写 `TagItem[]`，写 `TagItem` 会让
    // `tg.data` 被推断成单个对象，`vue-tsc` 报 TS2322。
    const tg = await api.getList<TagItem[]>('/api/tags')
    allTags.value = tg.data ?? []
  } catch {
    /* 字典加载失败不阻塞面板：下面三个字段仍可编辑，只是下拉为空 */
  }
  try {
    const tree = await api.get<FolderNode[]>('/api/folders/tree')
    folders.value = flattenTree(tree ?? [])
  } catch {
    /* 同上 */
  }
  try {
    const at = await api.getList<Attachment[]>(
      `/api/attachments?noteUid=${encodeURIComponent(props.uid)}&limit=${ATTACHMENT_LIMIT}`,
    )
    attachments.value = at.data ?? []
  } catch {
    attachments.value = []
  }
  loadingRefs.value = false
}

/** 树 → 带缩进层级的扁平列表（原生 `<select>` 无法表达层级）。 */
function flattenTree(nodes: FolderNode[], depth = 0): { id: number; name: string; depth: number }[] {
  const out: { id: number; name: string; depth: number }[] = []
  for (const n of nodes) {
    out.push({ id: n.id, name: n.name, depth })
    if (n.children?.length) out.push(...flattenTree(n.children, depth + 1))
  }
  return out
}

onMounted(loadRefs)
watch(() => props.uid, loadRefs)

// ── ① 标签（PUT /api/notes/:uid/tags，全量覆盖、不带 version）─────────

const selectedTagIds = computed(() => props.tags.map((t) => t.id))
const tagBusy = ref(false)
const newTagName = ref('')

async function toggleTag(id: number): Promise<void> {
  if (props.readOnly || tagBusy.value) return
  const set = new Set(selectedTagIds.value)
  if (set.has(id)) set.delete(id)
  else set.add(id)
  await writeTags([...set])
}

async function createTag(): Promise<void> {
  const name = newTagName.value.trim()
  if (!name || props.readOnly) return
  tagBusy.value = true
  try {
    const t = await api.post<TagItem>('/api/tags', { name })
    newTagName.value = ''
    allTags.value.push(t)
    await writeTags([...selectedTagIds.value, t.id])
  } catch (e) {
    emit('error', e instanceof ApiRequestError ? e.message : '创建标签失败')
  } finally {
    tagBusy.value = false
  }
}

/**
 * 覆盖式写入（5.2 写接口表：不带 version）。
 *
 * 成功后**不发 GET 重载整篇** —— 那会用服务端内容覆盖掉编辑器里尚未保存的
 * 正文（以及它对应的 baseVersion），是"改个标签把正在写的字弄丢"的典型路径。
 * 只把新的标签引用回传给父组件即可。
 */
async function writeTags(ids: number[]): Promise<void> {
  tagBusy.value = true
  try {
    await api.put(`/api/notes/${props.uid}/tags`, { tagIds: ids })
    const next = ids
      .map((id) => allTags.value.find((t) => t.id === id))
      .filter((t): t is TagItem => !!t)
      .map((t) => ({ id: t.id, name: t.name, color: t.color }))
    emit('tags-changed', next)
  } catch (e) {
    emit('error', e instanceof ApiRequestError ? e.message : '保存标签失败')
  } finally {
    tagBusy.value = false
  }
}

// ── ② 文件夹（PUT /api/notes/:uid/move，不带 version）────────────────

const moveBusy = ref(false)

async function onFolderChange(e: Event): Promise<void> {
  if (props.readOnly || moveBusy.value) return
  const raw = (e.target as HTMLSelectElement).value
  const folderId = raw === '' ? null : Number(raw)
  moveBusy.value = true
  try {
    await api.put(`/api/notes/${props.uid}/move`, { folderId })
    emit('folder-changed', folderId)
    emit('saved', '已移动笔记')
  } catch (err) {
    emit('error', err instanceof ApiRequestError ? err.message : '移动失败')
  } finally {
    moveBusy.value = false
  }
}

// ── ③ 图标 / ④ 封面 / ⑤ 别名 / ⑥ 自定义属性（全部走 metadata）───────

/**
 * 自己 emit 出去的那个 metadata 对象（引用相等守卫）。
 *
 * 面板的本地态（别名文本 / 自定义属性行）是由 `props.metadata` **倒推**出来的。
 * 没有这道守卫时，每次 commit 都会走完"emit → 父组件替换 metadataObj →
 * props 回写 → watch 触发 → 本地态被重置"一整圈，用户看得到两个现象：
 *   ① 刚点「+ 添加属性」得到的空行，在别处失焦时被自己的 commit 抹掉；
 *   ② 自定义属性列表每次失焦都按 key 重排，行在眼前跳动。
 * 引用相等 ⇒ 这次变化就是我们自己发出的，本地态已经是最新，无需重建。
 */
let lastEmittedMeta: Record<string, unknown> | null = null

function commitMetadata(next: Record<string, unknown>): void {
  if (props.readOnly) return
  lastEmittedMeta = next
  emit('metadata', next)
}

/**
 * 4.4.2.5 的「emoji 选择器」。
 *
 * 不引入 emoji picker 依赖：那是一个数百 KB 的数据包，而属性面板要的是
 * "给笔记配一个一眼可辨的图形"，几十个常用 emoji 已覆盖绝大多数选择
 * （Obsidian / Notion 的图标选择器同样是有限集 + 搜索）。这里给一个常用网格
 * 加"清除"，用户想用别的 emoji 时走系统输入法的任意 Unicode 字符。
 */
const EMOJI_PRESETS = [
  '📝', '📄', '📌', '📎', '🔖', '🗂️',
  '💡', '🔥', '⭐', '🎯', '🚀', '⚡',
  '📊', '📈', '🧭', '🛠️', '🧪', '🔍',
  '🧠', '💬', '📚', '🗓️', '✅', '❗',
]

const icon = computed(() => metaString(props.metadata, 'icon'))
const cover = computed(() => metaString(props.metadata, 'cover'))

function setIcon(v: string): void {
  const next = { ...(props.metadata ?? {}) }
  if (v) next['icon'] = v
  else delete next['icon']
  commitMetadata(next)
}

function clearCover(): void {
  const next = { ...(props.metadata ?? {}) }
  delete next['cover']
  commitMetadata(next)
}

// 别名：多行输入（一行一个），参与 FTS 的 aliases 列与提及匹配。
const aliasText = ref('')
watch(
  () => props.metadata,
  (m) => {
    // 自己 emit 的不重建（见 lastEmittedMeta 的说明）：否则每次失焦都会把
    // 文本区按"一行一个"规范化一遍，正在编辑的中间态被抹掉。
    if (m === lastEmittedMeta) return
    aliasText.value = aliasesOf(m).join('\n')
  },
  { immediate: true, deep: true },
)

function commitAliases(): void {
  commitMetadata(withAliases(props.metadata, aliasText.value.split('\n')))
}

// 自定义属性：key-value 列表（`metadata` 的 additionalProperties: true）。
const customProps = ref<CustomProp[]>([])
watch(
  () => props.metadata,
  (m) => {
    if (m === lastEmittedMeta) return
    customProps.value = customPropsOf(m)
  },
  { immediate: true, deep: true },
)

function addProp(): void {
  customProps.value.push({ key: '', value: '' })
}

function removeProp(i: number): void {
  customProps.value.splice(i, 1)
  commitMetadata(mergeCustomProps(props.metadata, customProps.value))
}

function commitProps(): void {
  commitMetadata(mergeCustomProps(props.metadata, customProps.value))
}

// ── 封面上传 ──────────────────────────────────────────────────────────

const uploadBusy = ref(false)
const fileInput = ref<HTMLInputElement | null>(null)

/**
 * 上传走 `POST /api/attachments`（multipart），**不经 api.request** ——
 * 那层会强加 `Content-Type: application/json`，把 multipart 边界冲掉。
 * CSRF 头（5.1.1）必须自己带上，否则 403。
 */
async function onPickFile(e: Event): Promise<void> {
  if (props.readOnly) return
  const input = e.target as HTMLInputElement
  const file = input.files?.[0]
  if (!file) return
  uploadBusy.value = true
  try {
    const fd = new FormData()
    fd.append('file', file)
    const res = await fetch(`/api/attachments?noteUid=${encodeURIComponent(props.uid)}`, {
      method: 'POST',
      headers: { 'X-Notes-Client': '1' },
      credentials: 'same-origin',
      body: fd,
    })
    const json = (await res.json()) as { data?: Attachment; error?: { message?: string } }
    if (!res.ok || !json.data) {
      throw new Error(json.error?.message ?? `上传失败（HTTP ${res.status}）`)
    }
    const next = { ...(props.metadata ?? {}) }
    next['cover'] = `/api/attachments/${json.data.uid}/content`
    commitMetadata(next)
    // 本篇附件列表是**只读**展示，上传后要跟着变（否则用户以为没传上去）。
    attachments.value = [json.data, ...attachments.value].slice(0, ATTACHMENT_LIMIT)
    emit('saved', '封面已更新')
  } catch (err) {
    emit('error', err instanceof Error ? err.message : '上传失败')
  } finally {
    uploadBusy.value = false
    if (fileInput.value) fileInput.value.value = ''
  }
}

// ── 只读区 ────────────────────────────────────────────────────────────

function fmtTime(s: string): string {
  if (!s) return '—'
  // 后端是 ISO8601（UTC，services.NowISO()）。直接 new Date 解析即可，
  // 不做任何时区"修正"——改时区显示格式会让"修改时间"与服务端不一致。
  const d = new Date(s)
  if (Number.isNaN(d.getTime())) return s
  const p = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`
}

function fmtSize(n: number): string {
  if (n < 1024) return `${n} B`
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`
  return `${(n / 1024 / 1024).toFixed(1)} MB`
}
</script>

<template>
  <div class="pp">
    <h2 class="pp-title">属性</h2>

    <p v-if="props.readOnly" class="pp-ro" role="status">
      此笔记在回收站中，属性只读
    </p>

    <!-- ① 标签 -->
    <section class="pp-sec">
      <h3 class="pp-h">标签</h3>
      <div class="pp-tags">
        <button
          v-for="t in allTags"
          :key="t.id"
          type="button"
          class="pp-tag"
          :class="{ 'pp-tag-on': selectedTagIds.includes(t.id) }"
          :aria-pressed="selectedTagIds.includes(t.id)"
          :disabled="props.readOnly || tagBusy"
          @click="toggleTag(t.id)"
        >
          {{ t.name }}
        </button>
        <span v-if="allTags.length === 0 && !loadingRefs" class="pp-empty">还没有标签</span>
      </div>
      <div class="pp-row">
        <input
          v-model="newTagName"
          class="pp-input"
          type="text"
          placeholder="新建标签"
          aria-label="新建标签名"
          :disabled="props.readOnly"
          @keydown.enter.prevent="createTag"
        />
        <button
          class="pp-btn"
          type="button"
          :disabled="props.readOnly || !newTagName.trim() || tagBusy"
          @click="createTag"
        >
          新建
        </button>
      </div>
    </section>

    <!-- ② 笔记本 / 文件夹 -->
    <section class="pp-sec">
      <h3 class="pp-h">笔记本</h3>
      <select
        class="pp-select field-select"
        :value="props.folderId ?? ''"
        :disabled="props.readOnly || moveBusy"
        aria-label="笔记本（文件夹）"
        @change="onFolderChange"
      >
        <option value="">未归入笔记本</option>
        <option v-for="f in folders" :key="f.id" :value="f.id">
          {{ '　'.repeat(f.depth) }}{{ f.name }}
        </option>
      </select>
    </section>

    <!-- ③ 图标 -->
    <section class="pp-sec">
      <h3 class="pp-h">图标</h3>
      <div class="pp-emoji">
        <button
          v-for="e in EMOJI_PRESETS"
          :key="e"
          type="button"
          class="pp-emoji-btn"
          :class="{ 'pp-emoji-on': icon === e }"
          :aria-label="`图标 ${e}`"
          :aria-pressed="icon === e"
          :disabled="props.readOnly"
          @click="setIcon(e)"
        >
          {{ e }}
        </button>
      </div>
      <button
        v-if="icon"
        class="pp-btn pp-btn-ghost"
        type="button"
        :disabled="props.readOnly"
        @click="setIcon('')"
      >
        清除图标
      </button>
    </section>

    <!-- ④ 封面 -->
    <section class="pp-sec">
      <h3 class="pp-h">封面</h3>
      <img v-if="cover" class="pp-cover" :src="cover" alt="封面预览" />
      <p v-else class="pp-empty">未设置封面</p>
      <div class="pp-row">
        <input
          ref="fileInput"
          class="pp-file"
          type="file"
          accept="image/*"
          aria-label="上传封面图片"
          :disabled="props.readOnly || uploadBusy"
          @change="onPickFile"
        />
        <button
          v-if="cover"
          class="pp-btn pp-btn-ghost"
          type="button"
          :disabled="props.readOnly"
          @click="clearCover"
        >
          移除
        </button>
      </div>
    </section>

    <!-- ⑤ 别名（参与搜索与提及匹配） -->
    <section class="pp-sec">
      <h3 class="pp-h">别名</h3>
      <textarea
        v-model="aliasText"
        class="pp-textarea"
        rows="3"
        placeholder="一行一个，例如：周报"
        aria-label="别名，一行一个"
        :readonly="props.readOnly"
        @blur="commitAliases"
      />
    </section>

    <!-- ⑥ 自定义属性（看板 `meta:<属性名>` 分组依赖它） -->
    <section class="pp-sec">
      <h3 class="pp-h">自定义属性</h3>
      <div v-for="(p, i) in customProps" :key="i" class="pp-kv">
        <input
          v-model="p.key"
          class="pp-input pp-k"
          type="text"
          placeholder="属性名"
          :aria-label="`第 ${i + 1} 个属性的名称`"
          :readonly="props.readOnly"
          @blur="commitProps"
        />
        <input
          v-model="p.value"
          class="pp-input pp-v"
          type="text"
          placeholder="属性值"
          :aria-label="`第 ${i + 1} 个属性的值`"
          :readonly="props.readOnly"
          @blur="commitProps"
        />
        <button
          class="pp-x"
          type="button"
          :aria-label="`删除第 ${i + 1} 个属性`"
          :disabled="props.readOnly"
          @click="removeProp(i)"
        >
          ×
        </button>
      </div>
      <button class="pp-btn pp-btn-ghost" type="button" :disabled="props.readOnly" @click="addProp">
        + 添加属性
      </button>
    </section>

    <!-- 只读区：创建 / 修改时间、字符数、当前版本、本篇附件列表 -->
    <section class="pp-sec pp-meta">
      <h3 class="pp-h">信息（只读）</h3>
      <dl class="pp-dl">
        <dt>创建时间</dt>
        <dd>{{ fmtTime(props.createdAt) }}</dd>
        <dt>修改时间</dt>
        <dd>{{ fmtTime(props.updatedAt) }}</dd>
        <dt>字符数</dt>
        <dd>{{ props.charCount }}</dd>
        <dt>当前版本</dt>
        <dd>v{{ props.version }}</dd>
      </dl>

      <h4 class="pp-h2">本篇附件（{{ attachments.length }}）</h4>
      <ul v-if="attachments.length" class="pp-att">
        <li v-for="a in attachments" :key="a.uid" class="pp-att-item">
          <span class="pp-att-name" :title="a.filename">{{ a.filename }}</span>
          <span class="pp-att-size">{{ fmtSize(a.size) }}</span>
        </li>
      </ul>
      <p v-else class="pp-empty">本篇还没有附件</p>
    </section>
  </div>
</template>

<style scoped>
.pp {
  display: flex;
  flex-direction: column;
  gap: var(--sp-4);
  padding: var(--sp-4);
  overflow-y: auto;
  height: 100%;
}
.pp-title {
  margin: 0;
  font-size: var(--fs-18);
  line-height: var(--lh-heading);
}
.pp-ro {
  margin: 0;
  font-size: var(--fs-12);
  color: var(--c-warning);
}
.pp-sec {
  display: flex;
  flex-direction: column;
  gap: var(--sp-2);
  padding-bottom: var(--sp-4);
  border-bottom: 1px solid var(--c-border);
}
.pp-sec:last-child {
  border-bottom: none;
}
.pp-h {
  margin: 0;
  font-size: var(--fs-14);
  color: var(--c-muted);
  font-weight: 600;
}
.pp-h2 {
  margin: var(--sp-2) 0 0;
  font-size: var(--fs-12);
  color: var(--c-muted);
}
.pp-tags {
  display: flex;
  flex-wrap: wrap;
  gap: var(--sp-1);
}
.pp-tag {
  padding: 2px var(--sp-2);
  font-size: var(--fs-12);
  color: var(--c-muted);
  background: var(--c-surface);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-lg);
}
.pp-tag-on {
  color: var(--c-text);
  border-color: var(--c-accent);
}
.pp-row {
  display: flex;
  gap: var(--sp-2);
  align-items: center;
}
/*
 * 【第三十六轮】`.pp-select` 复用全局 `.field-select`（外观接管见 tokens.css），
 * 这里只保留两条本容器差异：底色内凹一层、宽度占满。
 * 去掉原来那份重复的 border / radius / focus 声明 —— 它与 `.st-select` 是
 * 同一件事的两份实现，"下拉框点击后里面有个内框线"正是两份实现里只有一份
 * 做了 `appearance: none` 造成的。
 */
.pp-input,
.pp-textarea {
  padding: var(--sp-1) var(--sp-2);
  font-size: var(--fs-14);
  color: var(--c-text);
  background: var(--c-bg);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
  min-height: var(--tap-min); /* 4.5 桌面端输入框最小高度 */
}
.pp-select {
  background-color: var(--c-bg);
}
.pp-input:focus,
.pp-textarea:focus {
  border-color: var(--c-accent);
}
.pp-input {
  flex: 1 1 auto;
  min-width: 0;
}
.pp-textarea {
  width: 100%;
}
.pp-textarea {
  resize: vertical;
  line-height: var(--lh-body);
}
.pp-btn {
  padding: var(--sp-1) var(--sp-3);
  font-size: var(--fs-14);
  color: var(--c-text);
  background: var(--c-surface);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
  min-height: var(--tap-min);
}
.pp-btn-ghost {
  align-self: flex-start;
  color: var(--c-muted);
}
.pp-btn:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}
.pp-emoji {
  display: grid;
  grid-template-columns: repeat(6, 1fr);
  gap: var(--sp-1);
}
.pp-emoji-btn {
  font-size: var(--fs-18);
  line-height: 1;
  padding: var(--sp-1);
  background: transparent;
  border: 1px solid transparent;
  border-radius: var(--radius-sm);
  min-height: var(--tap-min);
}
.pp-emoji-on {
  border-color: var(--c-accent);
  background: var(--c-bg);
}
.pp-cover {
  width: 100%;
  aspect-ratio: 16 / 9; /* 4.4.4：卡片封面 16:9，面板预览同比例 */
  object-fit: cover;
  border-radius: var(--radius-sm);
  border: 1px solid var(--c-border);
}
.pp-file {
  flex: 1 1 auto;
  min-width: 0;
  font-size: var(--fs-12);
}
.pp-kv {
  display: flex;
  gap: var(--sp-1);
  align-items: center;
}
.pp-k {
  flex: 0 0 40%;
}
.pp-v {
  flex: 1 1 auto;
}
.pp-x {
  flex: 0 0 auto;
  width: var(--tap-min);
  min-height: var(--tap-min);
  color: var(--c-muted);
  background: transparent;
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
}
.pp-dl {
  display: grid;
  grid-template-columns: auto 1fr;
  gap: var(--sp-1) var(--sp-3);
  margin: 0;
  font-size: var(--fs-12);
}
.pp-dl dt {
  color: var(--c-muted);
}
.pp-dl dd {
  margin: 0;
}
.pp-att {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: var(--sp-1);
}
.pp-att-item {
  display: flex;
  justify-content: space-between;
  gap: var(--sp-2);
  font-size: var(--fs-12);
}
.pp-att-name {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.pp-att-size {
  color: var(--c-muted);
  flex: 0 0 auto;
}
.pp-empty {
  margin: 0;
  font-size: var(--fs-12);
  color: var(--c-muted);
}
</style>
