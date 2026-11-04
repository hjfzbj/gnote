<script setup lang="ts">
// 4.11 导入 / 导出（M3.8 第 5 批）。
//
// 口径（4.11 表格 + 5.11.0 / 5.11.2 / 5.11.3.5 / 5.11.3.6）：
//  ① **导入**：选择文件（ZIP 或若干 .md）→ `assetPolicy` / `cleanup` 两个下拉
//     （默认 `import` / `on`）→ 上传（`POST /api/import`，202 + jobId）→
//     **进度区**轮询 `GET /api/import/:jobId`（阶段文案见下表）→ **结果报告**；
//  ② **导出**：范围（全部 / 某文件夹 / 某标签）+ 模式（archive / portable）
//     → `GET /api/export?...` 直接触发浏览器下载。单篇 `.md` 在编辑器
//     "更多"菜单（纯前端，不在此页）；
//  ③ 导入的 `indexing` 阶段必须显示"正在建立全文索引，期间编辑将暂缓保存"；
//  ④ 结果报告含：笔记数、资源统计、失败清单表格 + "导出失败清单 CSV"按钮；
//  ⑤ 任务状态**只存服务端内存**（5.11.2）：进程重启后轮询得到 404，
//     此时明确提示"任务已丢失（服务可能重启过），请重新导入"。
import { computed, onBeforeUnmount, ref } from 'vue'
import { useRouter } from 'vue-router'
import { ChevronDown, Download, Upload } from '@lucide/vue'
import { api, ApiRequestError, downloadFile, exportZipFallbackName } from '../api/client'
import type { ImportJob } from '@shared/types'
import { pushToast } from '../ui/toast'

const router = useRouter()

// ── 导入 ────────────────────────────────────────────────────────────────

/**
 * 已选文件。`rel` 是**目录选择**时浏览器给的相对路径（`docs/a.md`），
 * 散装文件选择时为空串。
 *
 * 为什么不是"完整路径"：File API 出于安全**不暴露本机绝对路径** ——
 * 这是所有网页端导入器的共同限制（Apple Notes / Joplin 的网页版同样只给名字），
 * 不是本系统的取舍。能给的都给了：文件名、大小、以及选文件夹时的相对路径
 * （相对路径能看出目录结构，比裸文件名有用得多）。
 */
interface PickedFile {
  file: File
  rel: string
}

const picked = ref<PickedFile[]>([])
/** 隐藏的 file input（【第二十五轮】样式化文件选择：由按钮 programmatic click 触发）。 */
const fileInput = ref<HTMLInputElement | null>(null)
/** 选文件夹用的 input（`webkitdirectory`）：拿到 `webkitRelativePath`。 */
const dirInput = ref<HTMLInputElement | null>(null)
/** 资源处理：缺省 `local`（见下方 ASSET_POLICIES 的注释）。 */
const assetPolicy = ref<AssetPolicy>('local')
/**
 * 第三方语法转换：缺省**关**（第四十二轮）。
 *
 * 关掉时 `[[双链]]` 原样留在正文里（不渲染成链接，也不丢字）；打开才会转换，
 * 且未命中的 wiki 会降级成纯文本（丢语法）。口径是"格式不兼容也应当原样保留，
 * 需要转化的提供选项"，所以缺省不转。
 */
const cleanup = ref(false)
/** 正文 `#标签` 识别：缺省**关**，且打开后也**不改动正文**（第四十二轮）。 */
const inlineTags = ref(false)
/** frontmatter 处置：缺省 `strip`（剥离正文、原文存进 metadata.frontmatterRaw）。 */
const keepFrontmatter = ref(false)
/** 导入落点：`''` = 收件箱（顶层无归属），否则文件夹 id。 */
const targetFolder = ref('')
const jobId = ref<string | null>(null)
const job = ref<ImportJob | null>(null)
const submitting = ref(false)
/** 轮询定时器（页面卸载必须清掉，否则离开后还在打接口）。 */
let pollTimer = 0

/**
 * 失败清单的**安全视图**。
 *
 * 服务端在 `assets.failed` 为空时曾经给出 JSON `null`（`append([]T(nil), 0 项…)`
 * 返回 nil），模板里的 `job.assets.failed.length` 直接抛 TypeError —— Vue 渲染
 * 中断，整页变白，用户看到的是"导入完成后什么都没了"（实际导入是成功的）。
 * 服务端已改成输出 `[]`，这里再兜一层：**空值不该能让页面崩**。
 */
const assetFailures = computed(() => job.value?.assets?.failed ?? [])

/** 单次上限（与后端 MaxImportFiles 对齐，超出直接说清楚）。 */
const MAX_FILES = 2000

/** 文件夹树节点（只取导入落点 / 导出范围用得上的字段）。 */
interface FolderTreeNode {
  id: number
  name: string
  isSystem?: boolean
  children?: FolderTreeNode[]
}
interface FolderOption {
  id: number
  name: string
  isSystem: boolean
}

/** 展平后的文件夹（含子孙，prefix 用「父 / 子」拼出来）。 */
const folders = ref<FolderOption[]>([])
const tags = ref<{ id: number; name: string }[]>([])

/**
 * 可作导入落点的文件夹：**排除系统文件夹**。
 *
 * 收件箱也是系统文件夹，但它在落点选项里单独出现一次（值 = 空串 = 顶层无归属），
 * 这样"导入到收件箱"与"导入到某个文件夹"是两个语义不同的选项，
 * 不会因为收件箱的 id 恰好也是文件夹而出现两个长得一样的条目。
 */
const notebookOptions = computed(() => folders.value.filter((f) => !f.isSystem))

/** 阶段文案（5.11.3.5）：phase → 中文说明。 */
const PHASE_TEXT: Record<string, string> = {
  queued: '排队中',
  parsing: '正在解析文件',
  importing: '正在导入笔记',
  assets: '正在处理图片与附件',
  linking: '正在重写链接',
  indexing: '正在建立全文索引，期间编辑将暂缓保存',
  done: '导入完成',
  failed: '导入失败',
  cancelled: '已取消',
}

/** 【第二十五轮】按钮 → 隐藏 input：把系统文件选择器挂到有样式的按钮上。 */
function pickFiles(): void {
  fileInput.value?.click()
}

/** 选整个文件夹（保留目录结构：散装的 `note.md` 旁边的图片也能一起带上）。 */
function pickFolder(): void {
  dirInput.value?.click()
}

function takeFiles(list: FileList | null, fromDir: boolean): void {
  if (!list || list.length === 0) return
  const next = [...picked.value]
  // 去重键：名字 + 大小 + 修改时间 —— 三个都相同几乎必然是同一个文件。
  const seen = new Set(next.map((p) => `${p.file.name}|${p.file.size}|${p.file.lastModified}`))
  for (const f of Array.from(list)) {
    const key = `${f.name}|${f.size}|${f.lastModified}`
    if (seen.has(key)) continue
    seen.add(key)
    const rel = fromDir ? (f as File & { webkitRelativePath?: string }).webkitRelativePath || '' : ''
    next.push({ file: f, rel })
  }
  picked.value = next.slice(0, MAX_FILES)
}

function onPick(ev: Event): void {
  const input = ev.target as HTMLInputElement
  takeFiles(input.files, false)
  // 清空 value：否则"同一个文件再选一次"不触发 change（浏览器认为没变化）。
  input.value = ''
}

function onPickDir(ev: Event): void {
  const input = ev.target as HTMLInputElement
  takeFiles(input.files, true)
  input.value = ''
}

/*
 * ──【第七十七轮】拖放接收区 ────────────────────────────────────────────
 *
 * 用户要求"按行业标准美化"。文件导入这一步的行业标准形态**就是**一个拖放区：
 * Obsidian Importer 的第一屏是虚线框「Drop files here」、Joplin 的导入对话框
 * 同样支持拖入、Notion 的导入面板是「拖入或点击」。只有两个按钮的形态会让
 * 用户先猜"这软件支不支持拖"，再去找按钮 —— 多一次判断。
 *
 * 实现上只做三件事，不做"拖拽预览缩略图"这种花活：
 *   · `dragenter/dragover` 时 `preventDefault`（不阻止的话浏览器会拒绝投放）；
 *   · 用 `dragCounter` 而不是布尔量：拖过子元素也会触发 `dragleave`，
 *     布尔量会在子元素之间闪烁（这是拖放区最常见的 bug）；
 *   · 投放后复用 `takeFiles()` —— 与两个按钮**同一条入库路径**，
 *     去重键、上限、体积计算全都不必再写一遍。
 */
const dragOver = ref(false)
/** 进入 / 离开的计数：`dragleave` 会在每个子元素上各触发一次。 */
let dragDepth = 0

function onDragEnter(): void {
  dragDepth += 1
  dragOver.value = true
}

function onDragLeave(): void {
  dragDepth = Math.max(0, dragDepth - 1)
  if (dragDepth === 0) dragOver.value = false
}

function onDrop(ev: DragEvent): void {
  dragDepth = 0
  dragOver.value = false
  takeFiles(ev.dataTransfer?.files ?? null, false)
}

function removeAt(i: number): void {
  const next = [...picked.value]
  next.splice(i, 1)
  picked.value = next
}

function clearPicked(): void {
  picked.value = []
}

/** 人类可读体积（只用于清单展示，1 位小数够）。 */
function fmtSize(n: number): string {
  if (n < 1024) return `${n} B`
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`
  return `${(n / 1024 / 1024).toFixed(1)} MB`
}

/** 落点名字（结果报告里说清"导到哪了"）。 */
const targetLabel = computed(() => {
  if (targetFolder.value === '') return '收件箱'
  const hit = folders.value.find((f) => String(f.id) === targetFolder.value)
  return hit ? hit.name : '所选文件夹'
})

/**
 * 报告里的落点：**用提交时的值**，不读当前下拉。
 *
 * 用户看完报告顺手把「导入到」改一下，报告就会改口说"导入到工作" —— 那是
 * 假话。`job.options.folderId` 是发起请求那一刻的快照。
 */
const reportTargetLabel = computed(() => {
  const o = job.value?.options
  if (!o) return targetLabel.value
  if (o.folderId === null || o.folderId === undefined) return '收件箱'
  const hit = folders.value.find((f) => f.id === o.folderId)
  return hit ? hit.name : `文件夹 #${o.folderId}`
})

/** 资源处理的三档（按**干预强度**递增，与后端 assetPolicy 一一对应）。 */
type AssetPolicy = 'import' | 'local' | 'keep'
interface AssetPolicyOption {
  value: AssetPolicy
  label: string
  desc: string
}

/**
 * 来源笔记软件（第四十三轮，第七十轮按 wiki 主语口径更新）。
 *
 * 为什么要这一排：用户手里的笔记不会凭空出现，绝大多数是从别处搬来的。
 * 各家导出的 .md **在正文层面都是 Markdown**，差别只在两处客观事实：
 *   ① 附件链接怎么写（Obsidian 用 `![[img.png]]`、Joplin 用 `:/<id>.png`、
 *      Notion 用 `Untitled%20Page/img.png`）；
 *   ② 缺省该开哪些选项（Obsidian 的 `![[图片]]` 嵌入不转换就不会被本地化）。
 * `[[笔记名]]` 双链**两种模式都原生支持**（第六十九轮起它是本系统主语法），
 * 不再是"不转换就点不动"的东西 —— cleanup 只影响 `![[嵌入]]` 这类非 GFM 形态。
 *
 * 所以这里**不是"另一套导入器"**：解析规则全库只有一套，来源只做
 * 「链接归一化（服务端）+ 选项预设（这里）」。行业口径亦然 —— Obsidian
 * Importer 也是"选来源 → 预设一遍选项 → 用户可改 → 预览"。
 *
 * 没有这一排时的实际后果：Joplin 用户导入后所有附件都"包内未找到"，
 * 而报告只会说"资源未找到"，看不出是格式没适配。
 */
type ImportSourceKey = 'plain' | 'obsidian' | 'joplin' | 'notion'
interface SourceOption {
  value: ImportSourceKey
  label: string
  how: string
  preset: { cleanup: boolean; assetPolicy: AssetPolicy }
}

const SOURCES: SourceOption[] = [
  {
    value: 'plain',
    label: '普通导入',
    how: '本系统导出的 ZIP / 备份包，或任意通用 Markdown（Typora、VS Code、手写 .md）',
    preset: { cleanup: false, assetPolicy: 'local' },
  },
  {
    value: 'obsidian',
    label: 'Obsidian',
    how: '把库目录（或单篇 .md）选进来；附件在相对路径下，双链是 [[笔记名]] 写法',
    preset: { cleanup: true, assetPolicy: 'local' },
  },
  {
    value: 'joplin',
    label: 'Joplin',
    how: '「文件 → 导出 → Markdown」得到的目录；附件在 resources/，正文写成 :/<id>.png',
    preset: { cleanup: false, assetPolicy: 'local' },
  },
  {
    value: 'notion',
    label: 'Notion',
    how: '「导出 → Markdown & CSV」解压后的目录；图片路径带 %20 编码，会自动解码',
    preset: { cleanup: false, assetPolicy: 'local' },
  },
]

const source = ref<ImportSourceKey>('plain')
const sourceMeta = computed(() => SOURCES.find((s) => s.value === source.value) ?? SOURCES[0])

/**
 * 选来源 = 套用一份**可改的预设**。
 *
 * 只碰那两个选项，不碰落点、不碰文件选择 —— 预设是建议，不是锁。
 * 用户改完再选回同一个来源会重新套用，这一点与 Obsidian Importer 的
 * "选项页默认值随来源变化"一致。
 */
function applySource(k: ImportSourceKey): void {
  source.value = k
  const p = sourceMeta.value.preset
  cleanup.value = p.cleanup
  assetPolicy.value = p.assetPolicy
}


/**
 * 三档资源策略的逐项说明（第四十二轮：从下拉改成单选项）。
 *
 * 为什么是"干预强度"这个顺序：`local` 是缺省，因为它只做**不联网的必要动作**
 * （把随包的图片落盘，否则正文里的相对路径指向不存在的文件 = 内容缺失）；
 * `import` 多做了"联网抓取"，属于附加动作，必须用户自己勾；
 * `keep` 是"我什么都不要你动"，连落盘都不要。
 *
 * 行业依据：Obsidian 的 Importer 在导入前有 output options 页并要求预览；
 * Joplin 导入 Evernote 时让用户选"简化 markdown"还是"保留 HTML"，
 * 原话是"文字永远完整导入，但复杂格式可能丢失，需要保留就换一种导入格式"——
 * 也就是说**转换程度是用户选的，不是导入器替用户定的**。
 */
const ASSET_POLICIES: AssetPolicyOption[] = [
  {
    value: 'local',
    label: '只收录随包 / 随选的本地资源（默认）',
    desc: '不联网。ZIP 里的图片、和 .md 一起选中的图片会落盘并改写链接；正文里的 http 外链保持不动。',
  },
  {
    value: 'import',
    label: '另外把外链图片也下载到本地',
    desc: '会联网抓取正文里的 http(s) 图片与内嵌的 data: 图片，断网也能看；耗时最长，抓不到的保留原链接并记入失败清单。',
  },
  {
    value: 'keep',
    label: '什么都不动，正文完全保持原样',
    desc: '连随包图片也不落盘、链接一个字都不改写。只想把文字搬进来时选它，图片仍指向原地址。',
  },
]

/** 报告里回显选项时用的短名。 */
function assetPolicyLabel(v: string): string {
  return ASSET_POLICIES.find((p) => p.value === v)?.label.split('（')[0] ?? v
}

async function submitImport(): Promise<void> {
  if (picked.value.length === 0) {
    pushToast('请先选择文件', 'error')
    return
  }
  submitting.value = true
  try {
    const fd = new FormData()
    for (const p of picked.value) fd.append('files', p.file)
    // 字段名不限（后端逐个遍历 form.File），这里统一用 files。
    const qs = new URLSearchParams({
      source: source.value,
      assetPolicy: assetPolicy.value,
      cleanup: cleanup.value ? 'on' : 'off',
      inlineTags: inlineTags.value ? 'on' : 'off',
      frontmatter: keepFrontmatter.value ? 'keep' : 'strip',
    })
    if (targetFolder.value !== '') qs.set('folderId', targetFolder.value)
    const r = await api.post<{ jobId: string }>(`/api/import?${qs.toString()}`, fd, {
      headers: {},
    })
    jobId.value = r.jobId
    job.value = null
    pollTimer = window.setInterval(() => void pollJob(), 800)
    void pollJob()
  } catch (e) {
    pushToast(`提交失败：${e instanceof Error ? e.message : '未知错误'}`, 'error')
  } finally {
    submitting.value = false
  }
}

async function pollJob(): Promise<void> {
  const id = jobId.value
  if (!id) return
  try {
    const prev = job.value?.status
    job.value = await api.get<ImportJob>(`/api/import/${id}`)
    const st = job.value.status
    if (st === 'done' || st === 'failed' || st === 'cancelled') {
      window.clearInterval(pollTimer)
      pollTimer = 0
      // 【第四十三轮】终态必须**主动说一声**。
      //
      // 原来只把结果写进页面下方的报告区：导入是异步的，用户提交后往往已经
      // 滚到别处或切了页签，回来只看到"页面变了"却不知道成不成 —— 用户实测
      // 的原话是"导入完成后没有提示"。toast 是这条链路上唯一不看位置就可见的反馈。
      if (prev !== st) {
        if (st === 'done') {
          const n = job.value.notes
          pushToast(
            n ? `导入完成：新建 ${n.created} 篇（共 ${n.total} 篇）` : '导入完成',
            'info',
            null,
            { label: '去看笔记', run: () => void router.push('/') },
          )
        } else if (st === 'failed') {
          pushToast(`导入失败：${job.value.error || '未知错误'}`, 'error')
        } else {
          pushToast('导入已取消', 'info')
        }
      }
    }
  } catch (e) {
    window.clearInterval(pollTimer)
    pollTimer = 0
    if (e instanceof ApiRequestError && e.status === 404) {
      // 5.11.2：任务状态只存内存，重启即丢失。
      job.value = {
        id,
        status: 'failed',
        progress: { phase: 'failed', current: null, total: null, percent: null },
        error: '任务不存在（服务可能重启过，任务状态只存内存），请重新导入',
        notes: null,
        assets: null,
        uidConflicts: 0,
      }
    } else {
      job.value = null
      pushToast(`查询进度失败：${e instanceof Error ? e.message : '未知错误'}`, 'error')
    }
  }
}

async function cancelImport(): Promise<void> {
  const id = jobId.value
  if (!id) return
  try {
    await api.del(`/api/import/${id}`)
    pushToast('已取消导入', 'info')
    void pollJob()
  } catch (e) {
    pushToast(`取消失败：${e instanceof Error ? e.message : '未知错误'}`, 'error')
  }
}

onBeforeUnmount(() => {
  if (pollTimer !== 0) window.clearInterval(pollTimer)
})

const progressText = computed(() => {
  const p = job.value?.progress
  if (!p) return ''
  const base = PHASE_TEXT[p.phase] ?? p.phase
  if (p.current !== null && p.total !== null && p.total > 0) {
    return `${base}（${p.current} / ${p.total}）`
  }
  if (p.percent !== null) return `${base} ${p.percent}%`
  return base
})

/** 5.11.3.6：失败清单 → CSV 下载（前端生成，无后端端点）。 */
function exportFailuresCsv(): void {
  const failed = assetFailures.value
  if (failed.length === 0) return
  const esc = (s: string) => `"${s.replace(/"/g, '""')}"`
  const lines = ['note,url,reason', ...failed.map((f) => [esc(f.note), esc(f.url), esc(f.reason)].join(','))]
  const blob = new Blob(['\uFEFF' + lines.join('\r\n')], { type: 'text/csv' })
  const a = document.createElement('a')
  a.href = URL.createObjectURL(blob)
  a.download = 'import-failures.csv'
  a.click()
  URL.revokeObjectURL(a.href)
}

// ── 导出 ────────────────────────────────────────────────────────────────
//
// 【第四十三轮】范围从 3 档扩到 7 档，理由是"导出粒度必须与列表页能看到的
// 范围同构"：收件箱 / 已归档 / 收藏这三档在列表页是一秒就能筛出来的视图，
// 此前却只能"全部导出再自己挑"。多选（`ids`）则对应列表页的"选择 → 导出所选"。
//
// 行业口径：Apple Notes 的导出跟着侧栏当前视图走，Joplin 跟当前笔记本走 ——
// **范围就是用户此刻看到的那个东西**，不是重新组织一次筛选条件。

type ExportScope =
  | 'all'
  | 'inbox'
  | 'archived'
  | 'favorite'
  | 'daily'
  | 'folder'
  | 'folders'
  | 'tag'
  | 'ids'

const exportScope = ref<ExportScope>('all')
const exportMode = ref<'archive' | 'portable'>('archive')
/**
 * 【第四十五轮】正在打包。
 *
 * 改走 `fetch` 之后"点一下立刻返回"不再成立：整个 ZIP 要等服务端写完、
 * 浏览器收完才算完成。没有这个态，用户点完会以为没反应，再点两次。
 */
const exporting = ref(false)
const scopeId = ref('')
/** 手选笔记（scope=ids）时的候选项与已选集合。 */
const noteChoices = ref<{ id: number; title: string }[]>([])
const pickedNotes = ref<number[]>([])
/** 多文件夹批量（scope=folders）时选中的文件夹 id。 */
const pickedFolders = ref<number[]>([])
const noteQuery = ref('')

function togglePickFolder(id: number): void {
  const i = pickedFolders.value.indexOf(id)
  if (i >= 0) pickedFolders.value.splice(i, 1)
  else pickedFolders.value.push(id)
}

/** 手选列表的过滤视图（标题里搜；超过 200 篇时靠它收敛）。 */
const filteredChoices = computed(() => {
  const q = noteQuery.value.trim().toLowerCase()
  if (q === '') return noteChoices.value
  return noteChoices.value.filter((n) => n.title.toLowerCase().includes(q))
})

function togglePickNote(id: number): void {
  const i = pickedNotes.value.indexOf(id)
  if (i >= 0) pickedNotes.value.splice(i, 1)
  else pickedNotes.value.push(id)
}

/** 范围变化时清掉上一次的目标，避免"选了文件夹 A、切到标签却仍带着 A 的 id"。 */
function onScopeChange(): void {
  scopeId.value = ''
}

async function loadScopeOptions(): Promise<void> {
  try {
    const [tree, tagList] = await Promise.all([
      api.get<FolderTreeNode[]>('/api/folders/tree'),
      api.get<{ id: number; name: string }[]>('/api/tags'),
    ])
    // 树是嵌套结构，展平出全部文件夹（含子孙，5.11.0：folder 递归包含）。
    const flat: FolderOption[] = []
    const walk = (list: FolderTreeNode[], prefix: string): void => {
      for (const f of list) {
        flat.push({ id: f.id, name: prefix + f.name, isSystem: f.isSystem === true })
        walk((f.children ?? []) as FolderTreeNode[], prefix + f.name + ' / ')
      }
    }
    walk(tree ?? [], '')
    folders.value = flat
    tags.value = (tagList ?? []) as { id: number; name: string }[]
  } catch {
    // 选项拉不到时保留手动输入 id 的能力。
  }
}

/** 手选清单：只在真的要看时才拉（一屏 200 篇，按最近修改排）。 */
async function loadNoteChoices(): Promise<void> {
  if (noteChoices.value.length > 0) return
  try {
    const rows = await api.get<{ id: number; title: string }[]>(
      '/api/notes?limit=200&sort=updated&order=desc',
    )
    noteChoices.value = (rows ?? []).map((n) => ({ id: n.id, title: n.title || '（无标题）' }))
  } catch {
    pushToast('笔记列表拉取失败，暂时只能按范围导出', 'error')
  }
}

function onExportScopeChange(): void {
  onScopeChange()
  if (exportScope.value === 'ids') void loadNoteChoices()
}

void loadScopeOptions()

async function doExport(): Promise<void> {
  const params = new URLSearchParams({ scope: exportScope.value, mode: exportMode.value })
  if (exportScope.value === 'folder' || exportScope.value === 'tag') {
    const id = scopeId.value.trim()
    if (!id) {
      pushToast('请先选择要导出的文件夹 / 标签', 'error')
      return
    }
    params.set('id', id)
  } else if (exportScope.value === 'ids') {
    if (pickedNotes.value.length === 0) {
      pushToast('请先勾选要导出的笔记', 'error')
      return
    }
    params.set('ids', pickedNotes.value.join(','))
  } else if (exportScope.value === 'folders') {
    if (pickedFolders.value.length === 0) {
      pushToast('请先勾选要导出的文件夹', 'error')
      return
    }
    params.set('folderIds', pickedFolders.value.join(','))
  }
  /*
   * 【第四十五轮】改成 `fetch → Blob → <a download="blob:…">`（`downloadFile`）。
   *
   * 原来是隐藏的 `<a href="/api/export?…" download>` —— 当时以为这只是"不导航"，
   * 实际是**把一个 http 链接交给了整个系统**：用户机器上装着迅雷，它按链接嗅探
   * 并抢走这条下载，于是同时出现两个下载项：
   *   · 迅雷那条：不带 Cookie（鉴权全在 Cookie 上）⇒「无法从网站上提取文件」；
   *   · 浏览器那条：URL 是 `/api/export`（无扩展名）且它读不到被抢走的响应头
   *     ⇒ 文件名退化成 `export.txt`，随即失败。
   * 三个症状（另存为里的 `export.txt` / 提示下载不下来 / 莫名弹出迅雷）都出自
   * 这里，与导出内容、范围参数无关。
   *
   * `blob:` 不在下载器的嗅探范围（它们只处理 http/https），文件名由
   * `a.download` 明确给出，服务端的 `{"error":{…}}` 也能读出来展示。
   * 代价是整个 ZIP 先在浏览器里落一份 Blob —— 具体论证见 `api/client.ts`
   * 的 `downloadFile` 注释。
   */
  exporting.value = true
  try {
    // 路径是 `/api/exports/download` 而不是 `/api/export`：迅雷的"高级集成"
    // 按「GET + 第一段路径 = export」拦截（回 204 空响应），复数即可绕开，
    // 详见 `internal/routes/router.go` 该路由处的实测记录。
    await downloadFile(`/api/exports/download?${params.toString()}`, exportZipFallbackName())
    pushToast('导出完成，已开始下载 ZIP 文件', 'info')
  } catch (e) {
    // 服务端的业务错误原文（如"所选范围内没有可导出的笔记"）在这里，别吞掉。
    pushToast(`导出失败：${e instanceof Error ? e.message : '未知错误'}`, 'error')
  } finally {
    exporting.value = false
  }
}
</script>

<template>
  <main class="tr" aria-label="导入导出">
    <header class="tr-head">
      <h1>导入 / 导出</h1>
      <p class="tr-sub">在本地 ZIP 与本系统之间搬运笔记；导入完成后会重建全文索引。</p>
    </header>

    <!-- ── 导入 ─────────────────────────────────────────────────────── -->
    <section class="tr-card" aria-labelledby="tr-import-h">
      <div class="tr-card-head">
        <div class="tr-card-title">
          <span class="tr-card-ico" aria-hidden="true"><Upload :size="16" /></span>
          <h2 id="tr-import-h">导入</h2>
        </div>
        <span v-if="picked.length > 0" class="tr-chip">已选 {{ picked.length }} 个文件</span>
      </div>
      <p class="tr-desc">
        支持本系统导出的 ZIP 包，或散装的 <code>.md</code> 文件（可同时选中正文引用的图片等资源，一并导入）。
        单次上限 {{ MAX_FILES }} 个文件。
      </p>

      <!--
        【第四十三轮】「从哪儿导入」—— 一排来源卡。

        为什么必须有这一排：用户手里的笔记几乎都是从别处搬来的，而各家的
        **附件链接写法**不同（Obsidian `![[img.png]]`、Joplin `:/<id>.png`、
        Notion `Untitled%20Page/img.png`）。没有它，Joplin 用户导入后所有附件
        都会"包内未找到"，报告也不会说是因为格式没适配。

        作用范围被刻意限死：**只做选项预设**（服务端另做链接归一化），
        不是四套解析器 —— 解析规则全库只有一套，多一套就多一条会漂移的真相。
        选中后仍可改下面任何一项，预设有说明、不是锁。
      -->
      <fieldset class="tr-opts">
        <legend class="tr-legend">从哪儿导入</legend>
        <div class="tr-sources" role="radiogroup" aria-label="导入来源">
          <label v-for="s in SOURCES" :key="s.value" class="tr-source" :class="{ 'is-on': source === s.value }">
            <input
              type="radio"
              name="tr-source"
              class="tr-radio"
              :value="s.value"
              :checked="source === s.value"
              @change="applySource(s.value)"
            />
            <span class="tr-source-body">
              <span class="tr-source-title">{{ s.label }}</span>
              <span class="tr-source-desc">{{ s.how }}</span>
            </span>
          </label>
        </div>
        <p class="tr-hint tr-hint-block">
          {{ sourceMeta.label }}：已按这套格式预置下方选项（可以改）。正文处理规则不变 ——
          来源只影响附件链接怎么找、以及哪些选项默认打开。
        </p>
      </fieldset>
      <!--
        【第二十五轮】文件选择改为**有样式的按钮 + 隐藏的 input**。

        原实现直接摆一个原生 `<input type="file">`：它按操作系统原生样式
        渲染（Windows 上是一条灰底长框 + 一个更灰的"浏览"按钮），与本页
        其余控件（按钮 / 下拉都是 --c-surface + --c-border 的项目样式）
        完全两种视觉语言，用户实测报"选择文件按钮没有样式"。

        模式：按钮进 flex 流（位置由容器决定，不可能错位），input 用
        `display: none` 藏起来但保留在 DOM 里（`accept` / `multiple`
        约束不丢），由按钮的 click 转发触发 —— programmatic click 对
        display:none 的 file input 有效，这是把文件选择器挂到自定义
        按钮上的通行做法。

        【第四十一轮】**"选了 1 个文件"之外必须能看到是哪个文件**：
        加了一个清单（文件名 / 相对路径 + 体积 + 逐条移除），并补一个
        "选择文件夹"入口（`webkitdirectory`）—— 选目录时浏览器会给
        `webkitRelativePath`，这是网页端**唯一**能拿到的路径信息
        （File API 出于安全不给本机绝对路径，Apple Notes / Joplin 的
        网页端同样如此）。给不了路径就给结构 + 体积 + 可移除，
        这比一个计数有用得多。
      -->
      <!--
        【第七十七轮 · 拖放接收区】把原来的"两个按钮 + 一行状态"包进一个虚线区，
        见上面 `onDrop` 处对行业形态的说明。

        结构上刻意**不新增任何控件**：两个 `.tr-btn` 与水印文案原样留在里面
        （判据按 `.tr-btn` 序号取「选择文件…」），只是外面多了一层框。
      -->
      <div
        class="tr-drop"
        :class="{ 'is-over': dragOver, 'has-files': picked.length > 0 }"
        @dragenter.prevent="onDragEnter"
        @dragover.prevent="dragOver = true"
        @dragleave="onDragLeave"
        @drop.prevent="onDrop"
      >
        <div class="tr-drop-lead">
          <span class="tr-drop-ico" aria-hidden="true"><Upload :size="20" /></span>
          <span class="tr-drop-copy">
            <span class="tr-drop-title">把 ZIP 包或 .md 文件拖到这里</span>
            <span class="tr-drop-sub">也可以从本机选择；选文件夹时会保留其中的相对路径</span>
          </span>
        </div>
        <div class="tr-row tr-drop-acts">
          <button type="button" class="tr-btn" @click="pickFiles">选择文件…</button>
          <button type="button" class="tr-btn" @click="pickFolder">选择文件夹…</button>
          <input
            ref="fileInput"
            type="file"
            multiple
            accept=".zip,.md,.markdown,.mdown,.mkd,.png,.jpg,.jpeg,.gif,.webp,.svg,.avif,.bmp,.pdf,.mp3,.mp4,.webm,.wav,.txt,.json,.csv"
            class="tr-file-hidden"
            @change="onPick"
          />
          <input
            ref="dirInput"
            type="file"
            multiple
            webkitdirectory
            class="tr-file-hidden"
            @change="onPickDir"
          />
          <span v-if="picked.length > 0" class="tr-files">已选 {{ picked.length }} 个文件</span>
          <span v-else class="tr-files tr-files-none">未选择文件</span>
          <button v-if="picked.length > 0" type="button" class="tr-btn" @click="clearPicked">清空</button>
        </div>
      </div>

      <ul v-if="picked.length > 0" class="tr-filelist">
        <li v-for="(p, i) in picked" :key="p.rel + p.file.name + i" class="tr-fileitem">
          <span class="tr-fname" :title="p.rel || p.file.name">{{ p.rel || p.file.name }}</span>
          <span class="tr-fsize">{{ fmtSize(p.file.size) }}</span>
          <button type="button" class="tr-fdel" :aria-label="`移除 ${p.rel || p.file.name}`" @click="removeAt(i)">
            ×
          </button>
        </li>
      </ul>
      <p class="tr-hint tr-hint-block">
        浏览器不给网页本机完整路径（安全限制）；选文件夹时会显示相对路径。
      </p>

      <!--
        【第四十二轮 · 导入选项改为「默认最简 + 勾选式附加」】

        口径（用户要求）：最简单的导入 = 把笔记正文**原封不动**搬进来；其它
        一切（识别图片、下载外链、建标签、转语法）都是**附加动作**，必须由
        用户显式选择，默认一个都不做。

        行业依据：
         · Obsidian Importer 在导入前有独立的 output options 页并要求预览示例，
           它的 "move inline tags to properties" 是**选项**而不是默认；
         · Joplin 导入 Evernote 让用户选「简化 markdown」还是「保留 HTML」，
           原话是"文字永远完整导入，但复杂格式可能丢失"——转换程度由用户定；
         · 两家共同点：**没勾的东西绝不替用户做**。

        形态：资源三档是互斥的「干预强度」阶梯，用 radio；标签与语法转换是
        两个正交的附加能力，用 checkbox。原来四个下拉里有两个只提供"开启 /
        关闭"两种取值，把开关藏进菜单本身就是"看不懂"的一部分。
      -->
      <div class="tr-grid">
        <label class="tr-field">
          <span class="tr-label">导入到</span>
          <span class="tr-select-wrap">
            <select v-model="targetFolder" class="tr-select">
              <option value="">收件箱（默认）</option>
              <option v-for="f in notebookOptions" :key="f.id" :value="String(f.id)">{{ f.name }}</option>
            </select>
            <ChevronDown class="tr-chevron" :size="16" aria-hidden="true" />
          </span>
          <span class="tr-hint">
            散装文件落这里；ZIP 备份包按包内文件夹还原结构
          </span>
        </label>
      </div>

      <fieldset class="tr-opts">
        <legend class="tr-legend">资源处理</legend>
        <label v-for="p in ASSET_POLICIES" :key="p.value" class="tr-opt">
          <input
            v-model="assetPolicy"
            type="radio"
            name="tr-asset-policy"
            :value="p.value"
            class="tr-radio"
          />
          <span class="tr-opt-body">
            <span class="tr-opt-title">{{ p.label }}</span>
            <span class="tr-opt-desc">{{ p.desc }}</span>
          </span>
        </label>
      </fieldset>

      <fieldset class="tr-opts">
        <legend class="tr-legend">附加处理（默认保持最简）</legend>
        <label class="tr-opt">
          <input v-model="inlineTags" type="checkbox" class="tr-radio" />
          <span class="tr-opt-body">
            <span class="tr-opt-title">从正文识别 <code>#标签</code> 并建成标签</span>
            <span class="tr-opt-desc">
              <strong>正文一个字都不改</strong>，只是把认出来的词建成标签。只认独立的
              <code>#词</code>；<code>#1：</code>、<code>#3）</code> 这类编号也可能被误认成标签。
            </span>
          </span>
        </label>
        <label class="tr-opt">
          <input v-model="cleanup" type="checkbox" class="tr-radio" />
          <span class="tr-opt-body">
            <span class="tr-opt-title">把第三方语法转成本站格式</span>
            <span class="tr-opt-desc">
              <code>[[双链]]</code> → 站内链接、<code>![[图片]]</code> → 附件；没找到对应笔记的
              链接会被降级成纯文本（丢掉 <code>[[ ]]</code>）。不勾选则原文照留，报告里会说明
              正文有多少处这类语法。
            </span>
          </span>
        </label>
        <label class="tr-opt">
          <input v-model="keepFrontmatter" type="checkbox" class="tr-radio" />
          <span class="tr-opt-body">
            <span class="tr-opt-title">把 YAML frontmatter 原样留在正文里</span>
            <span class="tr-opt-desc">
              不勾（默认）：正文开头的 <code>---…---</code> 会从正文移走，标题 / 标签 / 别名进结构化
              字段，<strong>整段原文另存进 metadata.frontmatterRaw（一个字都不丢）</strong>。
              勾上则正文完全不动，那几行会作为普通文本显示在正文里。
            </span>
          </span>
        </label>
      </fieldset>

      <div class="tr-actions">
        <button type="button" class="tr-btn primary" :disabled="submitting || picked.length === 0" @click="submitImport">
          {{ submitting ? '提交中…' : `开始导入（导入到${targetLabel}）` }}
        </button>
      </div>

      <!-- 进度区（5.11.3.5 阶段文案）。 -->
      <div v-if="job" class="tr-progress" role="status" aria-live="polite">
        <div class="tr-progress-head">
          <p class="tr-phase">{{ progressText }}</p>
          <span v-if="job.progress.percent !== null" class="tr-percent">{{ job.progress.percent }}%</span>
        </div>
        <div v-if="job.progress.percent !== null" class="tr-bar">
          <div class="tr-bar-inner" :style="{ width: job.progress.percent + '%' }" />
        </div>
        <div v-if="job.status !== 'done' && job.status !== 'failed' && job.status !== 'cancelled'" class="tr-actions">
          <button type="button" class="tr-btn" @click="cancelImport">取消导入</button>
        </div>

        <!-- 结果报告（5.11.3.6）。 -->
        <template v-if="job.status === 'done' || job.status === 'failed' || job.status === 'cancelled'">
          <p v-if="job.error" class="tr-error" role="alert">{{ job.error }}</p>
          <div v-if="job.notes" class="tr-report">
            <h3>导入结果</h3>
            <p>
              笔记：共 {{ job.notes.total }} 篇，新建 {{ job.notes.created }} 篇，跳过 {{ job.notes.skipped }} 篇；
              uid 冲突 {{ job.uidConflicts }} 篇；<strong>落点：{{ reportTargetLabel }}</strong>。
            </p>
            <!--
              【第四十二轮】回显**本次生效**的选项。

              导入是异步的：提交后可能切页、刷新，回来时面板上的勾选已经不在了。
              不回显的话，报告里的「保留外链 N 个」「M 处非 GFM 语法」就无从解读
              —— 用户会当成 bug。数据源是 job.options（服务端快照），不是本地的 ref。
            -->
            <p v-if="job.options" class="tr-hint">
              本次选项：来源「{{ job.options.source === 'plain' ? '普通导入' : job.options.source }}」
              · 资源「{{ assetPolicyLabel(job.options.assetPolicy) }}」
              · 正文 <code>#标签</code> {{ job.options.inlineTags ? '已识别（正文未改动）' : '未识别' }}
              · 第三方语法 {{ job.options.cleanup ? '已转换' : '原样保留' }}
            </p>
            <div v-if="job.assets" class="tr-report">
              <p>
                资源：共 {{ job.assets.total }} 个，下载 {{ job.assets.downloaded }}，包内 {{ job.assets.fromPackage }}，
                data URI {{ job.assets.fromDataUri }}，去重 {{ job.assets.deduped }}，保留原链接 {{ job.assets.keptOriginal }}<template
                  v-if="job.assets.skippedExternal > 0"
                >（其中 {{ job.assets.skippedExternal }} 个外链按所选策略未下载，不算失败）</template>。
              </p>
              <table v-if="assetFailures.length > 0" class="tr-table">
                <caption>失败清单（{{ assetFailures.length }}）</caption>
                <thead>
                  <tr><th>笔记</th><th>URL</th><th>原因</th></tr>
                </thead>
                <tbody>
                  <tr v-for="(f, i) in assetFailures" :key="i">
                    <td>{{ f.note }}</td><td class="tr-url">{{ f.url }}</td><td>{{ f.reason }}</td>
                  </tr>
                </tbody>
              </table>
              <button v-if="assetFailures.length > 0" type="button" class="tr-btn" @click="exportFailuresCsv">
                导出失败清单 CSV
              </button>
            </div>
            <ul v-if="job.warnings && job.warnings.length > 0" class="tr-warnings">
              <li v-for="(w, i) in job.warnings" :key="i">{{ w }}</li>
            </ul>
          </div>
        </template>
      </div>
    </section>

    <!-- ── 导出 ─────────────────────────────────────────────────────── -->
    <section class="tr-card" aria-labelledby="tr-export-h">
      <div class="tr-card-head">
        <div class="tr-card-title">
          <span class="tr-card-ico" aria-hidden="true"><Download :size="16" /></span>
          <h2 id="tr-export-h">导出</h2>
        </div>
      </div>
      <p class="tr-desc">
        导出为 ZIP 包（含 <code>notes/</code> + <code>attachments/</code> + <code>metadata.json</code>）。
        <code>folder</code> 范围<strong>递归包含全部子孙文件夹</strong>；一律排除回收站笔记。
        <strong>范围跟着你在列表页能看到的视图走</strong>：收件箱 / 已归档 / 收藏都能整份导出。
        超过 10,000 篇时建议按文件夹分批。
      </p>
      <div class="tr-grid">
        <label class="tr-field">
          <span class="tr-label">范围</span>
          <span class="tr-select-wrap">
            <select v-model="exportScope" class="tr-select" @change="onExportScopeChange">
              <option value="all">全部笔记</option>
              <option value="inbox">收件箱（未归入文件夹的）</option>
              <option value="archived">已归档</option>
              <option value="favorite">收藏</option>
              <option value="daily">每日笔记</option>
              <option value="folder">某个文件夹</option>
              <option value="folders">多个文件夹（多选）</option>
              <option value="tag">某个标签</option>
              <option value="ids">手选笔记（多选）</option>
            </select>
            <ChevronDown class="tr-chevron" :size="16" aria-hidden="true" />
          </span>
          <span class="tr-hint">范围 = 列表页此刻能看到的那些，不必重新拼一遍筛选条件</span>
        </label>
        <label v-if="exportScope === 'folder'" class="tr-field">
          <span class="tr-label">文件夹</span>
          <span class="tr-select-wrap">
            <select v-model="scopeId" class="tr-select">
              <option value="">请选择</option>
              <option v-for="f in folders" :key="f.id" :value="String(f.id)">{{ f.name }}</option>
            </select>
            <ChevronDown class="tr-chevron" :size="16" aria-hidden="true" />
          </span>
        </label>
        <label v-else-if="exportScope === 'tag'" class="tr-field">
          <span class="tr-label">标签</span>
          <span class="tr-select-wrap">
            <select v-model="scopeId" class="tr-select">
              <option value="">请选择</option>
              <option v-for="t in tags" :key="t.id" :value="String(t.id)">{{ t.name }}</option>
            </select>
            <ChevronDown class="tr-chevron" :size="16" aria-hidden="true" />
          </span>
        </label>
        <label class="tr-field">
          <span class="tr-label">打包模式</span>
          <span class="tr-select-wrap">
            <select v-model="exportMode" class="tr-select">
              <option value="archive">备份包（archive）</option>
              <option value="portable">便携包（portable）</option>
            </select>
            <ChevronDown class="tr-chevron" :size="16" aria-hidden="true" />
          </span>
          <span class="tr-hint">portable 把图片改为相对路径，可被 Typora / Obsidian 直接打开</span>
        </label>
      </div>

      <!--
        【第四十三轮】多文件夹批量（"可以是多个文件夹，也就是可以批量选择导出"）。

        每个被勾的文件夹各自**递归含子孙**，服务端合并去重 —— 勾了父又勾子
        不会导出两遍。可选范围排除系统文件夹（收件箱另有 `inbox` 档，
        语义是"等于它 或 未归入"，不是普通文件夹的严格相等）。
      -->
      <div v-if="exportScope === 'folders'" class="tr-picknotes">
        <div class="tr-pickhead">
          <span class="tr-label">已选 {{ pickedFolders.length }} 个文件夹</span>
          <button v-if="pickedFolders.length > 0" type="button" class="tr-btn" @click="pickedFolders = []">
            清空
          </button>
        </div>
        <ul class="tr-notechosen">
          <li v-for="f in notebookOptions" :key="f.id">
            <label class="tr-noteitem">
              <input
                type="checkbox"
                class="tr-radio"
                :checked="pickedFolders.includes(f.id)"
                @change="togglePickFolder(f.id)"
              />
              <span class="tr-notetitle">{{ f.name }}</span>
            </label>
          </li>
        </ul>
        <p v-if="notebookOptions.length === 0" class="tr-hint">还没有可导出的文件夹</p>
      </div>

      <!--
        【第四十三轮】手选笔记（"导出粒度要细"的直接落地）。

        不复用列表页多选：用户要导出的常常是**跨文件夹**的一批笔记，而列表页
        一次只显示一个视图。清单按最近修改倒序、最多 200 篇 —— 更多就该用上面的
        范围选项，而不是手点两百次。
      -->
      <div v-if="exportScope === 'ids'" class="tr-picknotes">
        <div class="tr-pickhead">
          <span class="tr-label">已选 {{ pickedNotes.length }} 篇</span>
          <input v-model="noteQuery" type="search" class="tr-search" placeholder="按标题筛选…" />
          <button v-if="pickedNotes.length > 0" type="button" class="tr-btn" @click="pickedNotes = []">
            清空
          </button>
        </div>
        <ul class="tr-notechosen">
          <li v-for="n in filteredChoices" :key="n.id">
            <label class="tr-noteitem">
              <input
                type="checkbox"
                class="tr-radio"
                :checked="pickedNotes.includes(n.id)"
                @change="togglePickNote(n.id)"
              />
              <span class="tr-notetitle">{{ n.title }}</span>
            </label>
          </li>
        </ul>
        <p v-if="noteChoices.length === 0" class="tr-hint">正在读取笔记列表…</p>
        <p v-else-if="filteredChoices.length === 0" class="tr-hint">没有匹配的笔记</p>
        <p v-else-if="noteChoices.length >= 200" class="tr-hint">
          只列出最近修改的 200 篇；要导出更多请用上面的范围选项。
        </p>
      </div>
      <div class="tr-actions">
        <button type="button" class="tr-btn primary" :disabled="exporting" @click="doExport">
          {{ exporting ? '正在打包…' : '导出 ZIP' }}
        </button>
      </div>
      <p class="tr-note">
        单篇 <code>.md</code> 下载在编辑器标题栏「更多」菜单里（纯前端，不含附件）。
        导出大范围时浏览器会先把整份 ZIP 收完再落盘，请等进度结束。
      </p>
    </section>
  </main>
</template>

<style scoped>
/*
 * 版式口径（第二十九轮）：这是**设置类页面**，不是阅读页。
 *   · 内容列封顶 920px —— 表单/按钮铺到 1600px 会把「标签—控件」拉成
 *     一条横线，眼动距离过长（GitHub / Linear 的设置页同一做法）；
 *   · 字号只用 4.6 的阶梯：页标题 20、卡片标题 16、正文/控件 14、说明 12。
 *     原实现混用 13 / 12 / 18 / 16 四档且 13 不在阶梯内；
 *   · 按钮只有两级：primary（实心强调色）/ 默认（描边）。原实现里
 *     「开始导入 / 导出 ZIP」是实心、「选择文件 / 取消 / 导出 CSV」是描边，
 *     但缺 hover / active / focus 的成对定义，看起来像"颜色各不相同"。
 */
/*
 * 【第三十七轮 · 单栏视图统一居左】
 *
 * 原先这里是 `align-items: center` + 子项 `max-width: 920px`：内容宽 920px
 * 被**水平居中**，于是同一块屏幕在"有第二栏"时内容贴着第二栏左缘，在
 * "无第二栏"（导入导出是唯一一个第二栏恒收起的视图）时却缩到屏幕正中 ——
 * 用户报的"它的页面布局是居中的，和其它第三栏布局不一样"。
 *
 * 行业口径：内容区的**左缘固定**、右侧留白随视口增长（Notion / Evernote
 * 的设置页、VS Code 的设置页都是这条）。居中的阅读列是**正文**的特权
 * （Markdown 预览用 `max-width` + `margin-inline: auto` 是对的），表单/表格
 * 类页面不居中 —— 否则用户在"列表 → 视图"之间切换时视线要重找一次起点。
 *
 * 故改为 `stretch`：子项从容器左内边距开始排。宽度上限已在第五十四轮撤掉
 * （见下一条注释），此处只保留"居左"这一半。
 */
.tr {
  display: flex;
  flex-direction: column;
  align-items: stretch;
  gap: var(--sp-4);
  min-height: 0;
  height: 100%;
  overflow-y: auto;
  padding: var(--sp-4);
  background: var(--c-bg);
}
/*
 * 【第五十四轮 · 去掉 920 的宽度上限】
 *
 * 用户原话："第一栏点击导入导出后，对应的第三栏的导入导出界面不是铺满宽度的，
 * 而视图这一分类下的其它按钮点击后……是占满宽度的，请评估是否要一致。"
 *
 * 结论是**要一致**，而且上一轮那条"920 上限保留"是错的：
 *
 *   · 第三栏的九个视图里，只有这一个自己加了 `max-width`（任务 / 回收站 /
 *     日历 / 标签管理 / 模板管理 / 附件管理 / 写作统计全部铺满）。同一个位置
 *     上八处铺满、一处留白 300px，用户读到的是"这个页面没做完"，不是"这个
 *     页面更讲究"。**一处例外就是不一致**，无论它单看多合理。
 *   · 第 37 轮把"居中"改成"居左"时保留上限，是把两件事混成了一件：**居中**
 *     才是那次要修的病（内容在屏幕正中、视线要重新定位），宽度上限只是它的
 *     伴生参数。居左之后上限已经不再承担"防乱"的职责。
 *   · 表单行不会被拉成一条横线：面板内部本来就是**网格**在管列数 ——
 *     `.tr-sources` 是 `auto-fit + minmax(220px, 1fr)`（容器变宽就多排一列，
 *     不是把卡片拉长），`.tr-grid` 是 1 → 2 列的两档。上限撤掉后它们同样是
 *     "宽度变多、列数变多"，与其它视图的表格/卡片同一条逻辑。
 *   · 行业口径同样不是"缩窄表单"，而是"表单栅格随宽度增列"（Notion 设置页、
 *     GitHub 设置页、VS Code 设置页都是满宽 + 多列）。
 */
.tr > * {
  width: 100%;
}
@media (min-width: 721px) {
  .tr {
    padding: var(--sp-6);
    gap: var(--sp-6);
  }
}
.tr-head {
  display: flex;
  flex-direction: column;
  gap: var(--sp-1);
}
.tr h1 {
  margin: 0;
  font-size: var(--fs-20);
  line-height: var(--lh-heading);
  font-weight: 600;
  color: var(--c-text);
}
.tr-sub {
  margin: 0;
  font-size: var(--fs-14);
  line-height: var(--lh-body);
  color: var(--c-muted);
}
.tr-card {
  padding: var(--sp-4);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-lg);
  background: var(--c-surface);
}
@media (min-width: 721px) {
  .tr-card {
    padding: var(--sp-6);
  }
}
.tr-card-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--sp-3);
  margin-bottom: var(--sp-2);
}
.tr-card h2 {
  margin: 0;
  font-size: var(--fs-16);
  line-height: var(--lh-heading);
  font-weight: 600;
  color: var(--c-text);
}
/*
 * 卡头：【第七十七轮】标题前加一枚 24px 的强调色图标。
 *
 * 一整页六组"小标题 + 一堆控件"读起来是一条灰色的长表单，用户扫不出
 * "这页只有两件事"（导入 / 导出）。图标是**分区路标**：不强加信息，
 * 只让两段各自有一张脸。行业里 GitHub / VS Code / Notion 的设置页都用同一手。
 *
 * 24px 方 + 12% 强调色底：与 16px 标题同一视觉重量，不会盖过标题。
 */
.tr-card-title {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  min-width: 0;
}
.tr-card-ico {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex: 0 0 auto;
  width: 24px;
  height: 24px;
  color: var(--c-accent);
  background: color-mix(in srgb, var(--c-accent) 12%, transparent);
  border-radius: var(--radius-sm);
}
.tr-chip {
  flex: 0 0 auto;
  padding: 2px var(--sp-2);
  font-size: var(--fs-12);
  color: var(--c-text);
  background: var(--c-surface-2);
  border-radius: 999px;
}
.tr-desc {
  margin: 0 0 var(--sp-4);
  font-size: var(--fs-14);
  line-height: var(--lh-body);
  color: var(--c-muted);
}
.tr-desc code,
.tr-note code {
  padding: 1px 5px;
  font-family: var(--font-mono);
  font-size: 0.92em;
  background: var(--c-surface-2);
  border-radius: var(--radius-xs);
}
/*
 * 拖放接收区（第七十七轮）。
 *
 * 虚线而不是实线：实线框会被读成"又一个卡片"（本页已经有两张），虚线是
 * 操作系统与网页里"可以往里丢东西"的通用语汇（macOS 的投放目标、GitHub 的
 * 附件区、Obsidian 的导入页都是虚线）。
 *
 * **不铺底色**：本页的卡片本身是 `--c-surface`，再套一层浅底就变成"盒子里的
 * 盒子"（属性面板第六十七轮踩过的同一个坑）。区域感交给虚线与内边距。
 *
 * 拖入时只改边框色与内底色，**不动尺寸**：几何在拖拽过程中变化会让
 * `dragover` / `dragleave` 在边界上来回触发，投放在手抖时失败。
 */
.tr-drop {
  display: flex;
  flex-direction: column;
  gap: var(--sp-3);
  margin-bottom: var(--sp-4);
  padding: var(--sp-3);
  border: 1px dashed var(--c-border);
  border-radius: var(--radius-lg);
  transition:
    border-color var(--transition),
    background-color var(--transition);
}
.tr-drop.is-over {
  border-color: var(--c-accent);
  background: color-mix(in srgb, var(--c-accent) 6%, transparent);
}
.tr-drop-lead {
  display: flex;
  align-items: flex-start;
  gap: var(--sp-2);
  min-width: 0;
}
.tr-drop-ico {
  display: inline-flex;
  flex: 0 0 auto;
  padding-top: 1px;
  color: var(--c-muted);
}
.tr-drop.is-over .tr-drop-ico {
  color: var(--c-accent);
}
.tr-drop-copy {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}
.tr-drop-title {
  font-size: var(--fs-14);
  line-height: 1.5;
  color: var(--c-text);
}
.tr-drop-sub {
  font-size: var(--fs-12);
  line-height: 1.5;
  color: var(--c-muted);
}
/* `.tr-row` 自带下边距，嵌进投放区后由投放区统一管间距。 */
.tr-drop-acts {
  margin-bottom: 0;
}

.tr-row {
  display: flex;
  align-items: center;
  gap: var(--sp-3);
  flex-wrap: wrap;
  margin-bottom: var(--sp-4);
}
/*
 * 【第二十七轮 · 移动优先】基础态（窄屏）：**标签在上、控件在下**。
 * 横排只在宽屏给得起宽度，故放进 ≥600px 的增强块。
 */
.tr-grid {
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  gap: var(--sp-4);
  margin-bottom: var(--sp-4);
}
@media (min-width: 600px) {
  .tr-grid {
    grid-template-columns: repeat(2, minmax(0, 1fr));
    column-gap: var(--sp-4);
    row-gap: var(--sp-4);
  }
}
.tr-field {
  display: flex;
  flex-direction: column;
  gap: 6px;
  min-width: 0;
}
.tr-label {
  font-size: var(--fs-12);
  line-height: 1.5;
  color: var(--c-muted);
}
/*
 * 【第四十二轮】导入选项：从"四个下拉"改成"单选卡 + 复选卡"。
 *
 * 每张卡是「标题 + 一句人话解释」的上下两行，而不是把解释塞进 <option> ——
 * 下拉展开一次只能看一行，且选项文案一长就被截；解释型选项注定看不懂。
 * 卡片形态让三档资源策略的**差异**能并排比较，这正是"看不懂"要解决的问题。
 */
.tr-opts {
  border: 0;
  margin: 0 0 var(--sp-4);
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: var(--sp-2);
  min-width: 0;
}
.tr-legend {
  padding: 0;
  margin-bottom: var(--sp-2);
  font-size: var(--fs-12);
  line-height: 1.5;
  color: var(--c-muted);
}
.tr-opt {
  display: flex;
  gap: var(--sp-2);
  align-items: flex-start;
  padding: var(--sp-2) var(--sp-3);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-md);
  cursor: pointer;
  min-width: 0;
}
.tr-opt:hover {
  background: var(--c-surface-2);
}
/*
 * 单选 / 复选卡被勾上时**整行变强调色边框 + 淡底**（第七十七轮）。
 *
 * 这里没有 `.is-on` 类可用（`.tr-opt` 是 `<label>` 包着原生 input），故用
 * `:has(:checked)`。之所以值得为它加一个 `:has`：这六行是本页最需要"读到
 * 状态"的控件，而原生 radio 的圆点只有 13px、在 320px 宽的卡片里几乎看不见。
 *
 * `:has` 不被支持的浏览器只会少一层底色 —— 圆点与 `accent-color` 仍在，
 * 状态不会丢失，属于可接受的降级。
 */
.tr-opt:has(input:checked) {
  border-color: color-mix(in srgb, var(--c-accent) 65%, var(--c-border));
  background: color-mix(in srgb, var(--c-accent) 6%, var(--c-surface));
}
/* 键盘焦点必须看得见：勾选框被键盘 Tab 到时给一圈 2px 强调色环。 */
.tr-opt:has(input:focus-visible),
.tr-source:has(input:focus-visible) {
  outline: 2px solid color-mix(in srgb, var(--c-accent) 60%, transparent);
  outline-offset: 1px;
}

/*
 * 【第四十三轮】来源卡：与「资源处理」的单选卡同一套视觉语言（`tr-opt` 的
 * 边框 + 圆角 + hover），但用 `auto-fit` 网格 —— 四张卡摊成一列会把导入面板
 * 拉长一屏，而它们是一组互斥的同类选择（来源），并排才看得出"选一个"。
 *
 * 用 `auto-fit + minmax(220px, 1fr)` 而**不是** `@media (max-width: …)`：
 * 4.2 禁用 max-width 布局断点（断点看的是**视口**，而这里真正决定换行的是
 * 内容列的宽度 —— 同一屏在"有第二栏/没有第二栏"两种形态下宽度差一倍）。
 * auto-fit 让它自己换，面板在窄容器里自然退回单列。
 */
.tr-sources {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(220px, 1fr));
  gap: var(--sp-2);
}
.tr-source {
  display: flex;
  gap: var(--sp-2);
  align-items: flex-start;
  padding: var(--sp-2) var(--sp-3);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-md);
  cursor: pointer;
  min-width: 0;
}
.tr-source:hover {
  background: var(--c-surface-2);
}
/* 选中态：边框转强调色 + 一层 7% 的强调色底。
 *
 * 【第七十七轮】原来只有边框色。四张卡并排时，"哪张选上了"全靠一根 1px 的
 * 蓝边 —— 在浅色主题下细到需要找。加一层极淡的底之后，选中态在余光里就能
 * 看出来，且不改变文字对比度（7% 混色对正文色的影响 ≈ 0.3 个亮度级）。 */
.tr-source.is-on {
  border-color: var(--c-accent);
  background: color-mix(in srgb, var(--c-accent) 7%, var(--c-surface));
}
.tr-source-body {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}
.tr-source-title {
  font-size: var(--fs-14);
  line-height: 1.5;
  color: var(--c-text);
}
.tr-source-desc {
  font-size: var(--fs-12);
  line-height: 1.5;
  color: var(--c-muted);
}

/* 手选笔记清单：定高滚动，避免 200 条把整页顶长。 */
.tr-picknotes {
  margin-top: var(--sp-3);
  min-width: 0;
}
.tr-pickhead {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  margin-bottom: var(--sp-2);
  flex-wrap: wrap;
}
.tr-search {
  flex: 1 1 160px;
  min-width: 0;
  padding: var(--sp-1) var(--sp-2);
  font-size: var(--fs-14);
  color: var(--c-text);
  background: var(--c-surface);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-xs);
}
.tr-notechosen {
  list-style: none;
  margin: 0;
  padding: var(--sp-1) 0;
  max-height: 240px;
  overflow-y: auto;
  border: 1px solid var(--c-border);
  border-radius: var(--radius-md);
}
.tr-noteitem {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  padding: var(--sp-1) var(--sp-3);
  cursor: pointer;
  min-width: 0;
}
.tr-noteitem:hover {
  background: var(--c-surface-2);
}
.tr-notetitle {
  font-size: var(--fs-14);
  line-height: 1.5;
  color: var(--c-text);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.tr-radio {
  margin: 3px 0 0;
  flex: none;
  accent-color: var(--c-accent);
  cursor: pointer;
}
.tr-opt-body {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}
.tr-opt-title {
  font-size: var(--fs-14);
  line-height: 1.5;
  color: var(--c-text);
}
.tr-opt-desc {
  font-size: var(--fs-12);
  line-height: 1.6;
  color: var(--c-muted);
}
.tr-opt-desc code {
  font-size: inherit;
  padding: 0 2px;
  border-radius: var(--radius-xs);
  background: var(--c-surface-2);
}
.tr-select-wrap {
  position: relative;
  display: block;
  min-width: 0;
}
/*
 * 下拉：原生控件只保留交互，外观全部由主题令牌接管。
 * `appearance: none` 去掉系统箭头（Windows 上是一条凸起的灰按钮），
 * 再用同色 chevron 补一个可预期的指示符；`color-scheme` 已由 tokens.css
 * 按主题写死，展开后的原生列表也会跟随深浅色。
 */
.tr-select {
  width: 100%;
  min-height: var(--tap-min);
  padding: 0 36px 0 var(--sp-3);
  font-size: var(--fs-14);
  color: var(--c-text);
  /* 【第七十七轮】底色用画布色而不是卡片色：卡片本身已经是 `--c-surface`，
   * 控件再用同一个值就只剩一圈边框可认（"白底白框"）。画布色让输入框**陷进去**
   * 一层，这是表单控件在卡片上的通行做法（GitHub / Linear / Notion 设置页）。 */
  background: var(--c-bg);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
  appearance: none;
  -webkit-appearance: none;
  text-overflow: ellipsis;
  cursor: pointer;
  transition:
    border-color var(--transition),
    background-color var(--transition),
    box-shadow var(--transition);
}
.tr-select:hover {
  border-color: color-mix(in srgb, var(--c-muted) 45%, var(--c-border));
}
.tr-select:focus {
  border-color: var(--c-accent);
  /* 与全局 `.field-select:focus` 同款环：只用 border-color 变蓝在深色主题上
   * 几乎看不出焦点，而 `outline` 会在替换元素内缘画出"内框线"（用户报的那个）。 */
  box-shadow: 0 0 0 3px color-mix(in srgb, var(--c-accent) 20%, transparent);
}
.tr-select:disabled {
  opacity: 0.6;
  cursor: default;
}
.tr-chevron {
  position: absolute;
  right: var(--sp-3);
  top: 50%;
  transform: translateY(-50%);
  color: var(--c-muted);
  pointer-events: none;
}
.tr-hint {
  font-size: var(--fs-12);
  line-height: 1.5;
  color: var(--c-muted);
}
/*
 * 主操作栏（第七十七轮）：上方一条发丝线把它与表单分开。
 *
 * 原来"开始导入"直接跟在最后一张卡片下面，与上一条复选项只差 8px —— 读起来
 * 像第七个选项。发丝线 + 12px 间距把"填表单"与"提交"分成两段，这是设置类
 * 页面（GitHub / Linear / Notion）一致的做法。
 */
.tr-actions {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: var(--sp-2);
  margin-top: var(--sp-3);
  padding-top: var(--sp-3);
  border-top: 1px solid var(--c-border);
}
.tr-files {
  font-size: var(--fs-14);
  color: var(--c-muted);
}
.tr-files-none {
  color: var(--c-muted);
}
/*
 * 已选文件清单（第四十一轮）。
 *
 * 只用一条 200px 的滚动区：导入一次可能是 2000 个文件，清单不能把页面撑到
 * 看不见"开始导入"按钮；同时它是**只读回执**（能看见选了什么），不做成表格
 * —— 文件没有需要对齐比较的列，两栏（名字 + 体积）足够。
 */
.tr-filelist {
  margin: 0 0 var(--sp-3);
  padding: var(--sp-2);
  max-height: 200px;
  overflow-y: auto;
  list-style: none;
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
  background: var(--c-bg);
}
.tr-fileitem {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  padding: 3px var(--sp-2);
  font-size: var(--fs-12);
  color: var(--c-text);
  border-radius: var(--radius-xs);
}
.tr-fileitem:hover {
  background: var(--c-surface-2);
}
.tr-fname {
  flex: 1 1 auto;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-family: var(--font-mono);
}
.tr-fsize {
  flex: 0 0 auto;
  color: var(--c-muted);
  font-variant-numeric: tabular-nums;
}
.tr-fdel {
  flex: 0 0 auto;
  /* 24×24 是清单内的小热区下限；这里不套 --tap-min，否则一行就有 44px 高。 */
  width: 24px;
  height: 24px;
  line-height: 1;
  font-size: var(--fs-16);
  color: var(--c-muted);
  background: transparent;
  border: 0;
  border-radius: var(--radius-xs);
  cursor: pointer;
}
.tr-fdel:hover {
  color: var(--c-danger);
  background: var(--c-surface);
}
.tr-hint-block {
  display: block;
  margin: 0 0 var(--sp-4);
}
.tr-file-hidden {
  /* 藏在 DOM 里但保留 accept / multiple 约束，由按钮 programmatic click 触发。 */
  display: none;
}
.tr-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: var(--sp-2);
  min-height: var(--tap-min);
  padding: 0 var(--sp-4);
  font-size: var(--fs-14);
  line-height: 1.4;
  color: var(--c-text);
  background: var(--c-surface);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
  cursor: pointer;
  transition:
    background-color var(--transition),
    border-color var(--transition),
    color var(--transition);
}
.tr-btn:hover:not(:disabled) {
  background: var(--c-hover);
}
.tr-btn:active:not(:disabled) {
  background: var(--c-surface-2);
}
.tr-btn.primary {
  color: var(--c-on-accent);
  background: var(--c-accent);
  border-color: var(--c-accent);
}
.tr-btn.primary:hover:not(:disabled) {
  background: var(--c-accent-hover);
  border-color: var(--c-accent-hover);
}
.tr-btn.primary:active:not(:disabled) {
  background: var(--c-accent);
}
.tr-btn:disabled {
  opacity: 0.5;
  cursor: default;
}
.tr-note {
  margin: var(--sp-3) 0 0;
  font-size: var(--fs-12);
  line-height: 1.6;
  color: var(--c-muted);
}

.tr-progress {
  margin-top: var(--sp-4);
  padding: var(--sp-4);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
  background: var(--c-bg);
}
.tr-progress-head {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: var(--sp-3);
  margin-bottom: var(--sp-2);
}
.tr-phase {
  margin: 0;
  font-size: var(--fs-14);
  line-height: var(--lh-body);
  color: var(--c-text);
}
.tr-percent {
  font-size: var(--fs-12);
  color: var(--c-muted);
  font-variant-numeric: tabular-nums;
}
.tr-bar {
  height: 6px;
  border-radius: 999px;
  background: var(--c-surface-2);
  overflow: hidden;
  margin-bottom: var(--sp-3);
}
.tr-bar-inner {
  height: 100%;
  background: var(--c-accent);
  transition: width 200ms ease-out;
}
.tr-error {
  margin: var(--sp-2) 0;
  color: var(--c-danger);
  font-size: var(--fs-14);
}
.tr-report h3 {
  margin: var(--sp-4) 0 var(--sp-2);
  font-size: var(--fs-14);
  font-weight: 600;
  color: var(--c-text);
}
.tr-report p {
  margin: 0 0 6px;
  font-size: var(--fs-14);
  line-height: var(--lh-body);
  color: var(--c-muted);
}
.tr-table {
  width: 100%;
  border-collapse: collapse;
  margin: var(--sp-2) 0 var(--sp-3);
  font-size: var(--fs-14);
}
.tr-table caption {
  padding: var(--sp-1) 0;
  font-size: var(--fs-12);
  text-align: left;
  color: var(--c-muted);
}
.tr-table th,
.tr-table td {
  padding: var(--sp-2) var(--sp-3);
  text-align: left;
  color: var(--c-text);
  border-bottom: 1px solid var(--c-border);
}
.tr-table th {
  font-weight: 600;
  background: var(--c-surface-2);
}
.tr-table tr:last-child td {
  border-bottom: 0;
}
.tr-url {
  max-width: 240px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-family: var(--font-mono);
  font-size: 0.92em;
}
.tr-warnings {
  margin: var(--sp-2) 0 0;
  padding-left: 20px;
  font-size: var(--fs-12);
  line-height: 1.7;
  color: var(--c-warning);
}

@media (prefers-reduced-motion: reduce) {
  .tr-btn,
  .tr-select,
  .tr-bar-inner {
    transition: none;
  }
}
</style>
