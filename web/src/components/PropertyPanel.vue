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

import { computed, nextTick, onMounted, ref, watch } from 'vue'
import { Paperclip, Plus, X } from '@lucide/vue'
import PanelPopover from './PanelPopover.vue'
import { api, ApiRequestError } from '../api/client'
import type { Attachment, NoteTagRef, TagItem } from '@shared/types'
import { coverUid, coverUrl } from '../metadata/cover'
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
  /*
   * 只读只有一个来源：笔记在回收站（`readOnly` = `deletedAt` 非空）。
   * 第六十八轮曾把预览态也算进只读，第六十九轮回退（行业口径：预览只改变
   * 正文形态，属性照常可编辑）。来源唯一 ⇒ 文案也就唯一，曾经的 `readOnlyHint`
   * prop（双来源时期"文案由持有上下文的一方给"）已在第七十轮审计中删除。
   */
}>()

const emit = defineEmits<{
  /** metadata 变更：由编辑器的保存链路提交（PUT + 乐观锁）。 */
  (e: 'metadata', value: Record<string, unknown>): void
  /**
   * metadata 已由**服务端**落库（第六十八轮：移除封面）。
   *
   * 与 `metadata` 分开是因为两者对"脏标记"的语义相反：那个要置脏并触发一次
   * PUT，这个不能再 PUT（数据已经在库里了，再发一次只会白涨一个版本）。
   */
  (e: 'metadata-adopted', value: Record<string, unknown>): void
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
 * 4.4.2.5：**必须服务端过滤，不能前端本地过滤**。
 *
 * 全局列表是游标分页，单篇附件完全可能不在第一页；若前端拉前 N 页再本地筛，
 * 用户有几千附件时要么拉很久、要么漏掉本篇的附件。
 *
 * 【第二十六轮】参数从 `noteUid` 换成 **`referencedBy`**：前者是"上传时绑过
 * 本篇"（`attachments.note_id`），解除引用后就清空了，而别的笔记把这条
 * `![](...)` 复制过去用又不会改 `note_id`。拿它当"本篇附件"，跨笔记引用时
 * 这里会显示"本篇还没有附件"—— 界面在说反话。`referencedBy` 走
 * `noteRefsAttachmentExpr`（正文 + 封面），与删除守卫 / 待清理队列同源。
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
      `/api/attachments?referencedBy=${encodeURIComponent(props.uid)}&limit=${ATTACHMENT_LIMIT}`,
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

/**
 * 标签选择器（第七十四轮）。
 *
 * ── 为什么不再是"把所有标签平铺成一面墙" ──────────────────────────────
 *
 * 旧实现把**全库所有标签**渲染成一排 `aria-pressed` 按钮。库里有 12 个标签时，
 * 光是标签就吃掉面板 3 行；有 60 个时，用户要滚动两屏才能看到"笔记本"。
 * 更糟的是它有**两个语义**挤在同一个控件里：既是"这篇有哪些标签"（现状），
 * 又是"能给它加什么"（候选），而这两件事的选项集合完全不同 —— 已选中的
 * 混在候选里、未选中的混在现状里，读过一遍才知道哪几个是自己的。
 *
 * 行业口径（Notion 的 multi-select 属性、Obsidian 的属性面板、Bear 的标签
 * 输入框）一致分成两层：
 *   · **上层**只画"这篇的标签"（chips + ×）；
 *   · **下层**按需展开一个可搜索的候选列表（搜索是必须的：标签一多，翻找
 *     比打字慢一个数量级）。
 * 这样"现状"与"候选"不再同屏，面板高度只随**这篇的标签数**增长，而不是
 * 全库标签数。属性面板是检查器，不是标签管理页 —— 管理在「标签管理」。
 */
const tagPicker = ref(false)
const tagQuery = ref('')
const tagInput = ref<HTMLInputElement | null>(null)
/** 触发按钮（浮层锚点）：浮层定位要用它的 rect，故它必须**常驻 DOM**。 */
const tagBtn = ref<HTMLButtonElement | null>(null)
const tagAnchor = ref<HTMLElement | null>(null)

/**
 * 候选上限。
 *
 * 上限本身不是"省性能"，而是**语义**：候选超过三屏之后，继续渲染 500 行既没人
 * 会滚动着找，也让浮层第一次展开就要做 500 次组件创建。行业口径（Notion 的
 * select 候选、Obsidian 的标签建议）都是"给最近/最相关的一批 + 输入即筛选"。
 */
const TAG_CANDIDATE_LIMIT = 60

/**
 * 名称的小写索引（第七十六轮）。
 *
 * 旧写法在 `computed` 里对**全部标签**做 `t.name.toLowerCase()`。标签 2000 个时，
 * 每敲一个字符就是 2000 次字符串分配 —— 这正是"标签很多以后会不会卡"的真实
 * 来源（不是"循环次数"，而是每次输入都重新分配）。
 *
 * 索引只随 `allTags` 变化重建一次，按键只做 `includes` 比较（无分配）。
 */
const tagIndex = computed(() => allTags.value.map((t) => ({ t, k: t.name.toLowerCase() })))

/** 已选集合：`includes` 在 `filter` 里是 O(n·m)，换成 Set 是一次哈希。 */
const selectedTagSet = computed(() => new Set(selectedTagIds.value))

/** 未选中的标签总数（不受搜索词影响，用来判断"是否被上限截断"）。 */
const tagAvailableCount = computed(
  () => allTags.value.filter((t) => !selectedTagSet.value.has(t.id)).length,
)

/** 候选 = 未选中 ∩ 搜索词，取前 60。 */
const tagCandidates = computed(() => {
  const q = tagQuery.value.trim().toLowerCase()
  const out: TagItem[] = []
  for (const { t, k } of tagIndex.value) {
    if (selectedTagSet.value.has(t.id)) continue
    if (q !== '' && !k.includes(q)) continue
    out.push(t)
    if (out.length >= TAG_CANDIDATE_LIMIT) break
  }
  return out
})

/** 输入的名字与现有标签**逐字相同**时不给"新建"（否则会造出一条同名标签）。 */
const canCreateTag = computed(() => {
  const q = tagQuery.value.trim()
  if (!q) return false
  return !allTags.value.some((t) => t.name.trim() === q)
})

async function openTagPicker(): Promise<void> {
  if (props.readOnly) return
  if (tagPicker.value) {
    // 再点一次 = 收起（与所有"点按钮开浮层"的控件一致）。
    closeTagPicker()
    return
  }
  tagAnchor.value = tagBtn.value
  tagPicker.value = true
  tagQuery.value = ''
  await nextTick()
  tagInput.value?.focus()
}

function closeTagPicker(): void {
  tagPicker.value = false
  tagQuery.value = ''
}

/**
 * 回车：有候选就选第一个，没有候选才当作"新建"。
 *
 * 与命令面板、搜索面板同一条语义（见 `SearchPanel` 的 `onEnter`）：输入时
 * 候选已经算好摆在眼前，回车若还去"再搜一次"，用户就会怀疑候选是装饰。
 */
function onTagEnter(): void {
  const first = tagCandidates.value[0]
  if (first) void toggleTag(first.id)
  else if (canCreateTag.value) void createTag()
}

async function toggleTag(id: number): Promise<void> {
  if (props.readOnly || tagBusy.value) return
  const set = new Set(selectedTagIds.value)
  if (set.has(id)) set.delete(id)
  else set.add(id)
  await writeTags([...set])
  // 选完把搜索词清掉：下一次展开时不该还带着上次的过滤条件。
  tagQuery.value = ''
}

async function createTag(): Promise<void> {
  const name = tagQuery.value.trim()
  if (!name || props.readOnly) return
  tagBusy.value = true
  try {
    const t = await api.post<TagItem>('/api/tags', { name })
    tagQuery.value = ''
    allTags.value.push(t)
    await writeTags([...selectedTagIds.value, t.id])
    await nextTick()
    tagInput.value?.focus()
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

/** 「移除封面」的进行中标记（防连点发出两个 DELETE）。 */
const clearBusy = ref(false)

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

/**
 * 图标选择器是否展开（第七十四轮）。
 *
 * 24 枚 emoji 常驻时是 4 行、约 160px 的"贴纸墙"，而图标是**设一次就不再动**的
 * 属性 —— 它凭什么常驻占掉面板 1/4 的高度？行业口径（Notion 的图标按钮、
 * Obsidian 的 `icon` 属性）都是"先显示当前图标，点开才给候选"。
 *
 * 【第七十六轮】候选从**面板内的网格**改成**浮层**：网格展开同样会把下面
 * 「封面 / 别名 / 自定义属性」推下去（实测 +158px）。图标是单选题，本就不该
 * 在面板里占位。
 */
const iconPicker = ref(false)
const iconBtn = ref<HTMLButtonElement | null>(null)
const iconAnchor = ref<HTMLElement | null>(null)

function toggleIconPicker(): void {
  if (props.readOnly) return
  if (iconPicker.value) {
    iconPicker.value = false
    return
  }
  iconAnchor.value = iconBtn.value
  iconPicker.value = true
}

const icon = computed(() => metaString(props.metadata, 'icon'))
/** cover 的**原始取值**（新数据是附件 uid，历史数据是整条路径）。 */
const coverRaw = computed(() => metaString(props.metadata, 'cover'))
/** 预览用的图片地址 —— 一律经 `coverUrl()` 归一（口径只此一份）。 */
const coverSrc = computed(() => coverUrl(coverRaw.value))
const coverAttachmentUID = computed(() => coverUid(coverRaw.value))

/**
 * 写图标（`''` = 清除）。
 *
 * 【第七十六轮 · 修交互 bug】这里必须**关闭选择器**，而且只能在这里关。
 *
 * 用户报的现象：点「清除」→ 图标位变回 `+`，但 emoji 网格**没收起**；再点 `+`
 * 反而把网格收掉了（因为开关被按了一次）。根因是"选中"与"清除"两条路径各自
 * 决定要不要收浮层 —— 当时谁都没决定，于是浮层状态与图标状态脱钩。
 *
 * 行业口径（Notion / Obsidian / Craft）一致：图标是**单选**，选完即收；
 * 「清除」是另一种"选中"（选中"无"），同样收。把关闭写在这个唯一出口上，
 * 三条路径（选一枚 / 选同一枚 / 清除）就不会再漏。
 */
function setIcon(v: string): void {
  if (props.readOnly) return
  const next = { ...(props.metadata ?? {}) }
  if (v) next['icon'] = v
  else delete next['icon']
  commitMetadata(next)
  iconPicker.value = false
}

/**
 * 移除封面（第六十八轮）。
 *
 * 走 `DELETE /api/notes/:uid/cover` 而不是"清 metadata + 单独删附件"：
 * 后者需要判断"正文里是否还引用这张图"，面板看不到正文（它拿到的是编辑器可能
 * 尚未保存的内容），判错就会让正文里的图 404。服务端在同一个事务边界里做完
 * "清 metadata"，再在提交后按正文实际内容决定要不要把附件标为待清理。
 *
 * 服务端返回的是**更新后的笔记**，这里把 metadata 回灌给编辑器 —— 不回灌的话
 * 面板自己的 `metadata` prop 仍是旧值，"封面预览"要等下一次保存才消失。
 */
async function clearCover(): Promise<void> {
  if (props.readOnly || clearBusy.value) return
  clearBusy.value = true
  try {
    // `api.del` 默认剥掉外层 `data`，直接拿到笔记对象。
    const n = await api.del<{ metadata?: Record<string, unknown> }>(`/api/notes/${props.uid}/cover`)
    // 服务端已落库 ⇒ 不算"待保存的改动"，走 adopt 而非 commit。
    adoptFromServer(n?.metadata ?? withoutCover(props.metadata))
    /*
     * 本篇附件列表必须重拉（第六十九轮）。
     *
     * 移除封面时服务端会把附件标为待清理（`MarkOrphan`），它**不再是这篇的
     * 附件** —— 但那份列表是本组件自己 `loadRefs()` 拉的，metadata 变了不会
     * 让它变。之前只在"上传"路径手工 push 了一条，移除路径没管，于是用户看到的
     * 是"封面没了、附件还在，必须刷新页面才消失"。
     *
     * 这里不手工 `attachments.value = filter(...)`：服务端可能**不**释放附件
     * （正文里还引用着这张图），前端猜不出来，重拉才是唯一真相。
     */
    void loadRefs()
    emit('saved', '封面已移除')
  } catch (err) {
    emit('error', err instanceof ApiRequestError ? err.message : '移除封面失败')
  } finally {
    clearBusy.value = false
  }
}

/** 去掉 cover 键（服务端没回 metadata 时的兜底，保证界面一定会变）。 */
function withoutCover(m: Metadata): Record<string, unknown> {
  const next = { ...(m ?? {}) }
  delete next['cover']
  return next
}

/**
 * 把"服务端已确认的 metadata"并入本地引用。
 *
 * 与 `commitMetadata` 的区别只在**要不要置脏**：这条路径数据已经在库里了，
 * 再置脏会让 1.5s 后白发一次 PUT（且那一次提交的是同一份内容，只多一个版本）。
 */
function adoptFromServer(m: Record<string, unknown>): void {
  lastEmittedMeta = m
  emit('metadata-adopted', m)
}

// 别名：chips + 输入框（第七十四轮），参与 FTS 的 aliases 列与提及匹配。
//
// 旧实现是一个 `rows="3"` 的 textarea、一行一个。问题不在"能不能存"，而在
// **它长得像正文**：面板里唯一一块多行文本区，用户会以为那是"备注"而不是
// "一组标识符"。别名与标签在语义上同族（都是这篇笔记的短标识），行业口径
// （Obsidian 的 aliases、Notion 的 multi-select）也都是 chips。
//
// 回车追加、× 删除，每次变更立即 commit —— 与自定义属性的"失焦提交"不同：
// chips 没有半成品状态，+1 之后就该落库。
const aliasList = ref<string[]>([])
const aliasInput = ref('')
watch(
  () => props.metadata,
  (m) => {
    // 自己 emit 的不重建（见 lastEmittedMeta 的说明）。
    if (m === lastEmittedMeta) return
    aliasList.value = aliasesOf(m)
  },
  { immediate: true, deep: true },
)

function commitAliases(): void {
  commitMetadata(withAliases(props.metadata, aliasList.value))
}

function addAlias(): void {
  const v = aliasInput.value.trim()
  if (props.readOnly) return
  if (!v) return
  aliasInput.value = ''
  if (aliasList.value.includes(v)) return
  aliasList.value = [...aliasList.value, v]
  commitAliases()
}

function removeAlias(i: number): void {
  if (props.readOnly) return
  aliasList.value = aliasList.value.filter((_, k) => k !== i)
  commitAliases()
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
 * 触发封面文件选择（第七十四轮）。
 *
 * 原生 `<input type="file">` 露在面板里时，会自带一句 UA 文案「未选择任何文件」，
 * 那行字既不可控也不跟随主题 —— 是整块面板里最"没做完"的一处。行业口径
 * （Notion / Craft / Obsidian）一致是**一个按钮触发、选完立刻看到预览**。
 *
 * 键盘可达性由这个按钮承担（`<input>` 被移出 tab 序列），不靠隐藏控件本身。
 */
function pickCover(): void {
  if (props.readOnly || uploadBusy.value) return
  fileInput.value?.click()
}

/**
 * 封面的尺寸口径（第六十八轮）。
 *
 * 为什么必须定：旧实现"上传多大就存多大" —— 一张 4000×3000 的手机照片会原样
 * 落盘（6 MB），而卡片上它只显示成 16:9 的 300px 宽横幅。既浪费磁盘与带宽，
 * 又让列表滚动时解码大图。行业口径（Notion 封面 1500px、Twitter 1200px、
 * WordPress 大图上限 2560px）一致是"按显示尺寸留一点余量"。
 *
 * 取 1600×1600：卡片横幅在 2× 屏、宽栏下最长约 800px，1600 已够 2 倍图；
 * 单边超过就等比缩到 1600，**短边不裁切**（裁切会改变用户构图，那是编辑功能）。
 */
const COVER_MAX_SIDE = 1600
/** 允许直接上传的原始体积上限（超过就先压缩再看）。 */
const COVER_MAX_BYTES = 5 << 20
/** 服务端硬上限（单边像素），与 `services.MaxImageSide` 同值。 */
const COVER_HARD_SIDE = 12000

/**
 * 把选中的图片压到 `COVER_MAX_SIDE` 以内。
 *
 * 用 canvas 而不是交给服务端：服务端只有 512 字节文件头可用于嗅探，且标准库
 * 没有 WebP/AVIF 编码器；浏览器天生能解这些格式，也**不需要**把 6 MB 原图先
 * 传上去再缩。
 *
 * 返回**原图**（不压缩）的三个条件：本来就够小、浏览器解不开、压缩后反而更大。
 * 任何一条成立都退回原文件 —— 压缩是优化，不该成为上传失败的原因。
 */
async function shrinkCover(file: File): Promise<File> {
  if (!file.type.startsWith('image/') || file.type === 'image/gif') return file
  if (file.size <= COVER_MAX_BYTES) {
    // 体积小但像素可能很大（高压缩率 PNG），一并检查。
    const [w0, h0] = await imageSide(file)
    if (w0 === 0 || Math.max(w0, h0) <= COVER_MAX_SIDE) return file
  }
  try {
    const bmp = await createImageBitmap(file)
    const long = Math.max(bmp.width, bmp.height)
    if (long <= COVER_MAX_SIDE) {
      bmp.close?.()
      return file
    }
    const scale = COVER_MAX_SIDE / long
    const w = Math.max(1, Math.round(bmp.width * scale))
    const h = Math.max(1, Math.round(bmp.height * scale))
    const canvas = document.createElement('canvas')
    canvas.width = w
    canvas.height = h
    const ctx = canvas.getContext('2d')
    if (!ctx) {
      bmp.close?.()
      return file
    }
    ctx.imageSmoothingQuality = 'high'
    ctx.drawImage(bmp, 0, 0, w, h)
    bmp.close?.()
    // 统一转 WebP（无损保留透明度、体积通常比 JPEG 小 30%）。
    const blob = await new Promise<Blob | null>((resolve) => {
      canvas.toBlob((b) => resolve(b), 'image/webp', 0.92)
    })
    if (!blob || blob.size >= file.size) return file
    return new File([blob], file.name.replace(/\.[^.]+$/, '') + '.webp', { type: 'image/webp' })
  } catch {
    return file
  }
}

/** 读图片像素尺寸；解不开返回 `[0, 0]`（调用方据此放行）。 */
async function imageSide(file: File): Promise<[number, number]> {
  try {
    const bmp = await createImageBitmap(file)
    const r: [number, number] = [bmp.width, bmp.height]
    bmp.close?.()
    return r
  } catch {
    return [0, 0]
  }
}

/**
 * 上传走 `POST /api/attachments`（multipart），**不经 api.request** ——
 * 那层会强加 `Content-Type: application/json`，把 multipart 边界冲掉。
 * CSRF 头（5.1.1）必须自己带上，否则 403。
 */
async function onPickFile(e: Event): Promise<void> {
  if (props.readOnly) return
  const input = e.target as HTMLInputElement
  const picked = input.files?.[0]
  if (!picked) return
  uploadBusy.value = true
  try {
    if (!picked.type.startsWith('image/')) {
      throw new Error('封面必须是图片（PNG / JPEG / WebP / GIF）')
    }
    // 服务端硬上限先在前端拦一次：超过它必然被拒，先给出人能读懂的原因，
    // 而不是等上传完 6 MB 再看一句 400。
    const side = await imageSide(picked)
    if (side[0] > COVER_HARD_SIDE || side[1] > COVER_HARD_SIDE) {
      throw new Error(`图片尺寸过大（${side[0]}×${side[1]}），单边不得超过 ${COVER_HARD_SIDE} 像素`)
    }
    const file = await shrinkCover(picked)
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
    /*
     * 存的是**附件 uid**，不是整条 URL（第六十八轮）。
     *
     * 卡片按"cover 就是 uid"拼 `/api/attachments/<uid>/content`，两处口径必须
     * 一致；存整条路径时卡片会拼出两层的非法地址、封面永远不显示。历史数据由
     * `metadata/cover.ts` 统一兼容，不需要迁移。
     */
    const next = { ...(props.metadata ?? {}) }
    next['cover'] = json.data.uid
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
    <header class="pp-head">
      <h2 class="pp-title">属性</h2>
      <span class="pp-ver" :title="`当前版本 v${props.version}`">v{{ props.version }}</span>
    </header>

    <p v-if="props.readOnly" class="pp-ro" role="status">
      此笔记在回收站中，属性只读
    </p>

    <!-- ① 标签 -->
    <section class="pp-sec">
      <h3 class="pp-h">标签</h3>
      <div class="pp-tags">
        <!--
          只画**这篇的**标签（第七十四轮）。旧实现把全库标签平铺成一面墙，
          于是"这篇有什么"与"能加什么"同屏，两个语义互相污染。
        -->
        <span
          v-for="t in props.tags"
          :key="t.id"
          class="pp-tag"
          :style="{ '--tag-c': t.color || 'var(--c-muted)' }"
        >
          <i class="pp-tag-dot" aria-hidden="true" />
          <span class="pp-tag-name">{{ t.name }}</span>
          <button
            class="pp-tag-x"
            type="button"
            :aria-label="`移除标签 ${t.name}`"
            :disabled="props.readOnly || tagBusy"
            @click="toggleTag(t.id)"
          >
            <X :size="11" />
          </button>
        </span>

        <!--
          触发按钮**常驻**（不再 `v-if="!tagPicker"`）。
          它同时是浮层的定位锚点：一旦随展开而消失，`tagAnchor` 就成了被卸载的
          节点，浮层会停在最后一次算出的坐标上（面板滚动后完全不跟随）。
          展开态改用描边强调色表达，与「图标」一格同一套语言。
        -->
        <button
          ref="tagBtn"
          class="pp-add"
          :class="{ 'is-open': tagPicker }"
          type="button"
          :aria-expanded="tagPicker"
          :aria-haspopup="'dialog'"
          :disabled="props.readOnly"
          @click="openTagPicker"
        >
          <Plus :size="12" />
          添加标签
        </button>
      </div>

      <!--
        候选层（第七十六轮：由**内联块**改为**浮层**）。

        内联时展开会把 `.pp` 的 scrollHeight 从 877 抬到 1146（+269px），下面五节
        整体位移 270px 以上 —— 面板"伸缩"的观感与重排成本都来自这里。
        浮层是 fixed，不参与面板布局：面板高度、滚动位置、下方各节坐标一律不动。

        浮层内部自己滚动（`max-height` 由锚点上下可用空间实算），所以
        "标签很多"时被撑开的是浮层，不是面板。
      -->
      <PanelPopover
        :open="tagPicker"
        :anchor="tagAnchor"
        :min-width="272"
        :max-width="320"
        label="选择标签"
        @close="closeTagPicker"
      >
        <div class="pp-picker">
          <input
            ref="tagInput"
            v-model="tagQuery"
            class="pp-input pp-picker-input"
            type="text"
            placeholder="搜索或新建标签"
            aria-label="搜索或新建标签"
            @keydown.enter.prevent="onTagEnter"
          />
          <ul v-if="tagCandidates.length" class="pp-picker-list">
            <li v-for="t in tagCandidates" :key="t.id">
              <button class="pp-opt" type="button" :disabled="tagBusy" @click="toggleTag(t.id)">
                <i class="pp-tag-dot" :style="{ background: t.color || 'var(--c-muted)' }" />
                <span class="pp-opt-name">{{ t.name }}</span>
              </button>
            </li>
          </ul>
          <p v-else class="pp-empty">
            {{ tagQuery.trim() ? '没有匹配的标签' : '没有其它标签了' }}
          </p>
          <button v-if="canCreateTag" class="pp-opt pp-opt-new" type="button" @click="createTag">
            <Plus :size="12" />
            新建「{{ tagQuery.trim() }}」
          </button>
          <!--
            底栏回答两件用户会问的事："一共多少个"（会不会有我没看到的）与
            "怎么退出"（浮层没有边框可点，需要一个明确的出口）。
          -->
          <div class="pp-picker-foot">
            <span class="pp-picker-count">
              <template v-if="tagCandidates.length < tagAvailableCount">
                显示 {{ tagCandidates.length }} / {{ tagAvailableCount }} 个，输入可筛选
              </template>
              <template v-else>{{ tagAvailableCount }} 个可选</template>
            </span>
            <button class="pp-picker-done" type="button" @click="closeTagPicker">完成</button>
          </div>
        </div>
      </PanelPopover>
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

    <!-- ③ 图标：当前图标一行，点开才给候选（浮层，不占面板高度）。 -->
    <section class="pp-sec">
      <h3 class="pp-h">图标</h3>
      <div class="pp-row">
        <button
          ref="iconBtn"
          class="pp-icon-cur"
          :class="{ 'is-empty': !icon, 'is-open': iconPicker }"
          type="button"
          :aria-expanded="iconPicker"
          :aria-haspopup="'dialog'"
          :aria-label="icon ? `当前图标 ${icon}，点击更换` : '选择图标'"
          :disabled="props.readOnly"
          @click="toggleIconPicker"
        >
          <span v-if="icon" class="pp-icon-glyph">{{ icon }}</span>
          <Plus v-else :size="14" />
        </button>
        <span class="pp-hint-inline">{{ icon ? '' : '未设置' }}</span>
        <button
          v-if="icon"
          class="pp-link pp-link-end"
          type="button"
          :disabled="props.readOnly"
          @click="setIcon('')"
        >
          清除
        </button>
      </div>
      <!--
        图标候选（第七十六轮：由面板内网格改为浮层）。
        单选题 ⇒ 选完即收（关闭逻辑在 `setIcon` 唯一出口上，见那里的注释）。
      -->
      <PanelPopover
        :open="iconPicker"
        :anchor="iconAnchor"
        :min-width="252"
        :max-width="264"
        label="选择图标"
        @close="iconPicker = false"
      >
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
      </PanelPopover>
    </section>

    <!-- ④ 封面 -->
    <section class="pp-sec">
      <h3 class="pp-h">封面</h3>
      <div class="pp-cover-row">
        <!--
          预览地址一律经 `coverUrl()`：`metadata.cover` 存的是附件 uid，
          直接当 src 用会 404（这正是"列表卡片不显示封面"的同源缺陷）。
        -->
        <img v-if="coverSrc" class="pp-cover" :src="coverSrc" alt="封面预览" :title="coverAttachmentUID ? `附件 ${coverAttachmentUID}` : ''" />
        <div v-else class="pp-cover-ph" aria-hidden="true">
          <span>16:9</span>
        </div>
        <div class="pp-cover-acts">
          <!--
            原生文件控件藏在按钮后面：它自带的「未选择任何文件」是不可控、
            不跟主题的 UA 文案。键盘可达性由 `.pp-btn` 承担。
          -->
          <input
            ref="fileInput"
            class="pp-file"
            type="file"
            accept="image/*"
            aria-label="上传封面图片"
            tabindex="-1"
            :disabled="props.readOnly || uploadBusy"
            @change="onPickFile"
          />
          <button
            class="pp-btn"
            type="button"
            :disabled="props.readOnly || uploadBusy"
            @click="pickCover"
          >
            {{ uploadBusy ? '上传中…' : coverRaw ? '更换封面' : '上传封面' }}
          </button>
          <button
            v-if="coverRaw"
            class="pp-link"
            type="button"
            :disabled="props.readOnly || clearBusy"
            @click="clearCover"
          >
            移除
          </button>
        </div>
      </div>
      <!-- 尺寸口径必须写给用户看：不给数字，"没有尺寸要求吗"就只能靠猜。
           附件 uid 不上正文（那是排障信息），放在缩略图的 title 里。 -->
      <p class="pp-hint">
        建议 16:9 横图，单边不超过 {{ COVER_MAX_SIDE }} px（更大的会自动等比缩小）；
        单边硬上限 {{ COVER_HARD_SIDE }} px。
      </p>
    </section>

    <!-- ⑤ 别名（参与搜索与提及匹配） -->
    <section class="pp-sec">
      <h3 class="pp-h">别名</h3>
      <div class="pp-tags">
        <span v-for="(a, i) in aliasList" :key="`${a}-${i}`" class="pp-chip">
          <span class="pp-chip-name">{{ a }}</span>
          <button
            class="pp-tag-x"
            type="button"
            :aria-label="`移除别名 ${a}`"
            :disabled="props.readOnly"
            @click="removeAlias(i)"
          >
            <X :size="11" />
          </button>
        </span>
        <input
          v-model="aliasInput"
          class="pp-input pp-chip-input"
          type="text"
          placeholder="添加别名"
          aria-label="添加别名，回车确认"
          :disabled="props.readOnly"
          @keydown.enter.prevent="addAlias"
          @blur="addAlias"
        />
      </div>
      <p class="pp-hint">别名参与全文搜索，也可被 `[[别名]]` 直接引用。</p>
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
          <X :size="12" />
        </button>
      </div>
      <button class="pp-add" type="button" :disabled="props.readOnly" @click="addProp">
        <Plus :size="12" />
        添加属性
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
          <Paperclip :size="12" class="pp-att-ico" />
          <span class="pp-att-name" :title="a.filename">{{ a.filename }}</span>
          <span class="pp-att-size">{{ fmtSize(a.size) }}</span>
        </li>
      </ul>
      <p v-else class="pp-empty">本篇还没有附件</p>
    </section>
  </div>
</template>

<style scoped>
/*
 * 属性面板（第七十四轮重做）。
 *
 * ── 为什么重做 ────────────────────────────────────────────────────────
 *
 * 旧版是一串"标签 + 控件"的竖排表单：每节 14px 小标题、每节一条分隔线、
 * 24 枚 emoji 常驻 4 行、全库标签平铺成一面墙、文件控件的 UA 文案裸露。
 * 用户原话："太丑"。把它对着 Notion 的属性面板 / Obsidian 的属性区 / Craft
 * 的检查器看，缺的不是"美化"，是三件事：
 *
 *   ① **层级**：标题、字段名、值全在 14px 上下，读者只能靠分隔线断句。这里
 *      统一成"12px 半粗 muted 小标题 + 14px 正文值"两档，分组只留**一条**
 *      发丝线（在节与节之间），节内不再画线。
 *   ② **密度**：属性是一种"看一眼就走"的信息，不是需要逐行填写的表单。
 *      常驻内容只保留当前值，候选一律按需展开（图标、标签）。
 *   ③ **一致性**：输入框、按钮、chips 用同一套高度与圆角；不再出现"有的
 *      控件是盒子、有的是一行文字"。
 *
 * 结构上仍然是「一节一属性」，`<h3 class="pp-h">` 必须保持为 `.pp-sec` 的
 * **直接子元素**（判据按 `.pp-sec > .pp-h` 取六组标题）。
 */
.pp {
  display: flex;
  flex-direction: column;
  gap: 0;
  padding: var(--sp-4);
  overflow-y: auto;
  height: 100%;
  background: var(--c-surface);
}

/* 面板头：标题 + 版本号。版本号在这里而不是底部"信息"里 —— 它是这一屏的
 * 上下文（"我在看第几版"），贴着标题才有人读。 */
.pp-head {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: var(--sp-2);
  padding-bottom: var(--sp-1);
}
.pp-title {
  margin: 0;
  font-size: var(--fs-16);
  font-weight: 600;
  line-height: var(--lh-heading);
}
.pp-ver {
  flex: none;
  font-size: var(--fs-aux);
  color: var(--c-muted);
  font-variant-numeric: tabular-nums;
}

/* 只读提示：一条真正的提示条（旧版是一行橙字，与正文同权重，容易被当成字段）。 */
.pp-ro {
  margin: var(--sp-2) 0 0;
  padding: var(--sp-2) var(--sp-3);
  border-radius: var(--radius-sm);
  background: color-mix(in srgb, var(--c-warning) 12%, transparent);
  color: var(--c-warning);
  font-size: var(--fs-aux);
}

/* 节：节间一条发丝线，节内不再画线。 */
.pp-sec {
  display: flex;
  flex-direction: column;
  gap: var(--sp-2);
  padding: var(--sp-3) 0;
}
.pp-sec + .pp-sec {
  border-top: 1px solid var(--c-border);
}
.pp-sec:last-child {
  padding-bottom: 0;
}

/* 字段名：比正文小一档、半粗、静音色 —— 它回答"这是什么"，不参与阅读。 */
.pp-h {
  margin: 0;
  font-size: var(--fs-aux);
  font-weight: 600;
  color: var(--c-muted);
  letter-spacing: 0.03em;
}
.pp-h2 {
  margin: var(--sp-2) 0 0;
  font-size: var(--fs-aux);
  font-weight: 600;
  color: var(--c-muted);
  letter-spacing: 0.03em;
}

/* ── chips（标签 / 别名共用一套外形）───────────────────────────────── */
.pp-tags {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px;
  min-width: 0;
}
.pp-tag,
.pp-chip {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  max-width: 100%;
  height: 26px;
  padding: 0 3px 0 8px;
  border-radius: 999px;
  background: var(--c-bg);
  color: var(--c-text);
  font-size: var(--fs-aux);
  line-height: 1;
}
.pp-chip {
  padding-right: 3px;
}
/*
 * 色点：用标签**自己的颜色**。
 *
 * 标签色是用户数据（`tags.color`），不能直接当文字色（对比度不可控），
 * 但当 6px 的色点没有这个问题：色点只承担"区分"，不承担"可读"。
 */
.pp-tag-dot {
  flex: none;
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: var(--tag-c, var(--c-muted));
}
.pp-tag-name,
.pp-chip-name {
  max-width: 150px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
/* 移除按钮：16px 的圆点热区，hover 才显形（常显会让每个 chip 都像带个叉的按钮）。 */
.pp-tag-x {
  flex: none;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 18px;
  height: 18px;
  padding: 0;
  border: 0;
  border-radius: 50%;
  background: transparent;
  color: var(--c-muted);
}
.pp-tag-x:hover:not(:disabled) {
  background: var(--c-hover);
  color: var(--c-text);
}
.pp-tag-x:disabled {
  opacity: 0.4;
  cursor: not-allowed;
}

/* 「＋ 添加」：虚线胶囊，视觉上明确是"空位"而不是"一个按钮"。 */
.pp-add {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 26px;
  padding: 0 9px;
  border: 1px dashed var(--c-border);
  border-radius: 999px;
  background: transparent;
  color: var(--c-muted);
  font-size: var(--fs-aux);
}
.pp-add:hover:not(:disabled) {
  border-color: var(--c-accent);
  color: var(--c-accent);
}
/* 展开态：告诉用户"这张浮层是从这里出来的"。
 * 浮层是 fixed 且可能覆盖锚点，没有这个指示就只能靠猜。 */
.pp-add.is-open {
  border-style: solid;
  border-color: var(--c-accent);
  background: var(--c-selected-soft);
  color: var(--c-accent);
}
.pp-add:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}

/* 文字按钮（清除 / 移除）：无框，靠颜色表达可点。 */
.pp-link {
  padding: 0;
  border: 0;
  background: transparent;
  color: var(--c-muted);
  font-size: var(--fs-aux);
  text-decoration: underline;
  text-underline-offset: 2px;
}
.pp-link:hover:not(:disabled) {
  color: var(--c-accent);
}
.pp-link:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}

/* ── 标签选择器（浮层内容，第七十六轮）───────────────────────────────
 *
 * 容器不再自带边框与底色：浮层（`PanelPopover`）已经是一张卡片，
 * 里面再画一个框就是"盒子里的盒子"。
 *
 * 纵向结构：输入框（固定）→ 候选列表（唯一滚动区）→ 新建（固定）→ 底栏（固定）。
 * 只有列表滚 —— 搜索框与「完成」永远在手边，这是长候选列表能用的前提。
 */
.pp-picker {
  display: flex;
  flex-direction: column;
  gap: 6px;
  min-height: 0;
}
.pp-picker-input {
  flex: 0 0 auto;
  background: var(--c-surface);
}
.pp-picker-list {
  list-style: none;
  margin: 0;
  padding: 0;
  max-height: 208px;
  overflow-y: auto;
  overscroll-behavior: contain;
  display: flex;
  flex-direction: column;
  gap: 1px;
}
.pp-opt {
  display: flex;
  align-items: center;
  gap: 6px;
  width: 100%;
  padding: 5px 6px;
  border: 0;
  border-radius: var(--radius-xs);
  background: transparent;
  color: var(--c-text);
  font-size: var(--fs-aux);
  text-align: left;
}
.pp-opt:hover:not(:disabled) {
  background: var(--c-hover);
}
.pp-opt:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}
.pp-opt-name {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.pp-opt-new {
  flex: 0 0 auto;
  color: var(--c-accent);
}
/* 底栏：左侧是"一共多少个"（会不会有没显示出来的），右侧是明确出口。 */
.pp-picker-foot {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  padding-top: 6px;
  border-top: 1px solid color-mix(in srgb, var(--c-border) 60%, transparent);
}
.pp-picker-count {
  flex: 1 1 auto;
  min-width: 0;
  font-size: var(--fs-aux);
  color: var(--c-muted);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.pp-picker-done {
  flex: 0 0 auto;
  padding: 2px 6px;
  border: 0;
  border-radius: var(--radius-xs);
  background: transparent;
  color: var(--c-accent);
  font-size: var(--fs-aux);
  font-weight: 600;
}
.pp-picker-done:hover {
  background: var(--c-hover);
}

/* ── 表单控件（图标 / 封面 / 自定义属性共用）────────────────────────── */
.pp-row {
  display: flex;
  gap: var(--sp-2);
  align-items: center;
}
.pp-input {
  min-height: var(--tap-min);
  padding: 0 var(--sp-2);
  font-size: var(--fs-14);
  color: var(--c-text);
  background: var(--c-bg);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
  min-width: 0;
}
.pp-input:focus {
  border-color: var(--c-accent);
}
/* 行内的 chip 输入框：与 chip 同高、同圆角，否则它在 chips 里像个异物。 */
.pp-chip-input {
  flex: 1 1 90px;
  min-height: 26px;
  height: 26px;
  padding: 0 9px;
  border-radius: 999px;
  font-size: var(--fs-aux);
  background: transparent;
  border-style: dashed;
}
.pp-chip-input:focus {
  border-style: solid;
}
.pp-select {
  background-color: var(--c-bg);
  width: 100%;
}
.pp-btn {
  min-height: var(--tap-min);
  padding: 0 var(--sp-3);
  font-size: var(--fs-aux);
  color: var(--c-text);
  background: var(--c-surface);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
}
.pp-btn:hover:not(:disabled) {
  border-color: var(--c-accent);
  color: var(--c-accent);
}
.pp-btn:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}

/* 图标：当前值一个方块，点开才展开网格。 */
.pp-icon-cur {
  flex: none;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 40px;
  height: 40px;
  padding: 0;
  font-size: var(--fs-20);
  line-height: 1;
  background: var(--c-surface);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
}
.pp-icon-cur:hover:not(:disabled) {
  border-color: var(--c-accent);
}
.pp-icon-cur.is-empty {
  color: var(--c-muted);
  border-style: dashed;
  background: transparent;
}
/* 展开态（与 `.pp-add.is-open` 同一套语言）。 */
.pp-icon-cur.is-open {
  border-style: solid;
  border-color: var(--c-accent);
  background: var(--c-selected-soft);
}
.pp-icon-cur:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}
.pp-hint-inline {
  font-size: var(--fs-aux);
  color: var(--c-muted);
}
/* 行尾动作（清除 / 移除）顶到右缘：与左侧"当前值"拉开，避免读成
 * "点击更换 清除" 这样一串同色小字。 */
.pp-link-end {
  margin-left: auto;
}
/* 候选网格（第七十六轮：浮层内，6 列铺满浮层宽度）。
 *
 * 旧版是面板内的淡底方块，24 个格子各带一圈描边，整块看起来像表格。
 * 现在浮层自己是一张卡片，网格不再需要底色与内边距。
 */
.pp-emoji {
  display: grid;
  grid-template-columns: repeat(6, 1fr);
  gap: 2px;
}
.pp-emoji-btn {
  height: 32px;
  padding: 0;
  font-size: var(--fs-18);
  line-height: 1;
  background: transparent;
  border: 0;
  border-radius: var(--radius-xs);
}
.pp-emoji-btn:hover:not(:disabled) {
  background: var(--c-hover);
}
.pp-emoji-on {
  background: var(--c-selected-soft);
  box-shadow: inset 0 0 0 1px var(--c-accent);
}
.pp-emoji-btn:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}

/* 封面：缩略图 + 两个动作，横排一行。旧版是 16:9 大图加一个原生文件控件。 */
.pp-cover-row {
  display: flex;
  gap: var(--sp-3);
  align-items: center;
}
.pp-cover {
  flex: none;
  width: 96px;
  aspect-ratio: 16 / 9;
  object-fit: cover;
  border-radius: var(--radius-xs);
  border: 1px solid var(--c-border);
}
.pp-cover-ph {
  flex: none;
  display: flex;
  align-items: center;
  justify-content: center;
  width: 96px;
  aspect-ratio: 16 / 9;
  border: 1px dashed var(--c-border);
  border-radius: var(--radius-xs);
  color: var(--c-muted);
  font-size: var(--fs-aux);
}
.pp-cover-acts {
  position: relative;
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: 6px;
  min-width: 0;
}
/*
 * 原生文件控件**移出视觉与键盘序列**。
 *
 * 它自带的「未选择任何文件」是 UA 文案：不跟主题、不能本地化、和旁边的自绘
 * 按钮不是一个世界的。行业口径（Notion / Craft / Obsidian）都是一个按钮
 * 触发、选完立刻看到预览 —— 反馈由缩略图承担，比一行文件名更好。
 * 键盘可达性交给触发按钮（`.pp-btn`），故这里 `tabindex="-1"` + 1px 隐藏。
 */
.pp-file {
  position: absolute;
  width: 1px;
  height: 1px;
  padding: 0;
  border: 0;
  opacity: 0;
  overflow: hidden;
  pointer-events: none;
}

/* ── 自定义属性：无框行式输入（Notion / Obsidian 的属性行）──────────── */
.pp-kv {
  display: grid;
  grid-template-columns: minmax(0, 38%) minmax(0, 1fr) auto;
  gap: 2px;
  align-items: center;
  border-bottom: 1px solid color-mix(in srgb, var(--c-border) 55%, transparent);
}
.pp-kv .pp-input {
  min-height: 30px;
  padding: 0 var(--sp-1);
  background: transparent;
  border: 0;
  border-radius: 0;
}
.pp-kv .pp-input:focus {
  box-shadow: inset 0 -1px 0 var(--c-accent);
}
.pp-k {
  font-size: var(--fs-aux);
  color: var(--c-muted);
}
.pp-v {
  font-size: var(--fs-14);
}
.pp-x {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 22px;
  height: 22px;
  padding: 0;
  border: 0;
  border-radius: var(--radius-xs);
  background: transparent;
  color: var(--c-muted);
}
.pp-x:hover:not(:disabled) {
  background: var(--c-hover);
  color: var(--c-text);
}
.pp-x:disabled {
  opacity: 0.4;
  cursor: not-allowed;
}

/* ── 只读信息 ───────────────────────────────────────────────────────── */
.pp-dl {
  display: grid;
  grid-template-columns: auto minmax(0, 1fr);
  gap: 6px var(--sp-3);
  margin: 0;
  font-size: var(--fs-aux);
}
.pp-dl dt {
  color: var(--c-muted);
}
.pp-dl dd {
  margin: 0;
  text-align: right;
  font-variant-numeric: tabular-nums;
  overflow: hidden;
  text-overflow: ellipsis;
}
.pp-att {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: 4px;
}
.pp-att-item {
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
  font-size: var(--fs-aux);
}
.pp-att-ico {
  flex: none;
  color: var(--c-muted);
}
.pp-att-name {
  flex: 1 1 auto;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.pp-att-size {
  flex: none;
  color: var(--c-muted);
  font-variant-numeric: tabular-nums;
}
.pp-empty {
  margin: 0;
  font-size: var(--fs-aux);
  color: var(--c-muted);
}

/* 说明文字：解释"这个控件怎么用"，比内容更淡更小。 */
.pp-hint {
  margin: 0;
  font-size: var(--fs-aux);
  line-height: 1.5;
  color: var(--c-muted);
  overflow-wrap: anywhere;
}

/*
 * 【第十轮 · 属性面板字号审查】辅助文字统一引用 `--fs-aux`。
 *
 * 桌面：节标题 / chip / 计数 12px、属性值 / 输入 14px、面板标题 16px ——
 * 这是 Notion 属性面板与 VS Code 检查器的同一档信息密度，不需要改。
 * 触摸端属性面板是**底部抽屉**、手指操作、常在户外看：12px 中文辅助文字
 * 偏小，Apple HIG 的 caption 下限 12pt、Material 要求触控场景优先
 * body-medium 14sp，故窄屏抬到 14px。
 *
 * 实现刻意不在本组件写窄屏媒体查询：那会违反本仓库「移动优先、布局断点
 * 只用 min-width」的纪律（check_p P60 / P138）。档位由 tokens.css 的
 * `--fs-aux`（默认 14 / ≥840px 降 12）一处表达，组件只引用变量。
 * 文本输入框另由 tokens.css 的窄屏兜底升到 16px（防 iOS 自动缩放）。
 */
</style>
