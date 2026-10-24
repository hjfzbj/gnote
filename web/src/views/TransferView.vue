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
import { ChevronDown } from '@lucide/vue'
import { api, ApiRequestError } from '../api/client'
import type { ImportJob } from '@shared/types'
import { pushToast } from '../ui/toast'

// ── 导入 ────────────────────────────────────────────────────────────────

const files = ref<File[]>([])
/** 隐藏的 file input（【第二十五轮】样式化文件选择：由按钮 programmatic click 触发）。 */
const fileInput = ref<HTMLInputElement | null>(null)
const assetPolicy = ref<'import' | 'local' | 'keep'>('import')
const cleanup = ref(true)
const jobId = ref<string | null>(null)
const job = ref<ImportJob | null>(null)
const submitting = ref(false)
/** 轮询定时器（页面卸载必须清掉，否则离开后还在打接口）。 */
let pollTimer = 0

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

function onPick(ev: Event): void {
  const input = ev.target as HTMLInputElement
  files.value = input.files ? Array.from(input.files) : []
}

async function submitImport(): Promise<void> {
  if (files.value.length === 0) {
    pushToast('请先选择文件', 'error')
    return
  }
  submitting.value = true
  try {
    const fd = new FormData()
    for (const f of files.value) fd.append('files', f)
    // 字段名不限（后端逐个遍历 form.File），这里统一用 files。
    const qs = `assetPolicy=${encodeURIComponent(assetPolicy.value)}&cleanup=${cleanup.value ? 'on' : 'off'}`
    const r = await api.post<{ jobId: string }>(`/api/import?${qs}`, fd, {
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
    job.value = await api.get<ImportJob>(`/api/import/${id}`)
    const st = job.value.status
    if (st === 'done' || st === 'failed' || st === 'cancelled') {
      window.clearInterval(pollTimer)
      pollTimer = 0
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
  const failed = job.value?.assets?.failed ?? []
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

const exportScope = ref<'all' | 'folder' | 'tag'>('all')
const exportMode = ref<'archive' | 'portable'>('archive')
const scopeId = ref('')
const folders = ref<{ id: number; name: string }[]>([])
const tags = ref<{ id: number; name: string }[]>([])

async function loadScopeOptions(): Promise<void> {
  try {
    const [tree, tagList] = await Promise.all([
      api.get<{ id: number; name: string }[]>('/api/folders/tree'),
      api.get<{ id: number; name: string }[]>('/api/tags'),
    ])
    // 树是嵌套结构，展平出全部文件夹（含子孙，5.11.0：folder 递归包含）。
    const flat: { id: number; name: string }[] = []
    const walk = (list: { id: number; name: string; children?: unknown[] }[], prefix: string): void => {
      for (const f of list) {
        flat.push({ id: f.id, name: prefix + f.name })
        const kids = (f.children ?? []) as { id: number; name: string; children?: unknown[] }[]
        walk(kids, prefix + f.name + ' / ')
      }
    }
    walk((tree ?? []) as { id: number; name: string }[], '')
    folders.value = flat
    tags.value = (tagList ?? []) as { id: number; name: string }[]
  } catch {
    // 选项拉不到时保留手动输入 id 的能力。
  }
}

void loadScopeOptions()

async function doExport(): Promise<void> {
  const params = new URLSearchParams({ scope: exportScope.value, mode: exportMode.value })
  if (exportScope.value !== 'all') {
    const id = scopeId.value.trim()
    if (!id) {
      pushToast('请选择或输入目标 id', 'error')
      return
    }
    params.set('id', id)
  }
  /*
   * 触发下载用**隐藏的 `<a download>`**，不用 `window.location.href`。
   *
   * 两者的区别只在失败路径上，而失败路径恰恰是原来最糟的地方：
   *  - `location.href = ...` 是**导航**。服务端返回 400/500 的 JSON 错误体时
   *    浏览器会**离开 SPA** 停在那个 JSON 页上（用户刚填的筛选全丢，还得按后退），
   *    而我们已经先弹了一条"已开始导出"，说的是假话；
   *  - `<a download>` 让浏览器把响应当**文件**取走：同源、Cookie 鉴权照常生效，
   *    成功时按服务端的 `Content-Disposition` 落盘，失败时下载项标红，**页面不动**。
   *
   * 为什么不走 `fetch → Blob → download`：导出上限 10,000 篇，整个 ZIP 会先在
   * 内存里攒完再落盘（还绕过浏览器自带的进度与断点能力）。`<a download>` 是流式
   * 的，内存占用与服务端大小无关 —— 这是"大文件导出"的通行做法。
   */
  const url = `/api/export?${params.toString()}`
  const a = document.createElement('a')
  a.href = url
  a.download = ''
  a.rel = 'noopener'
  document.body.appendChild(a)
  a.click()
  a.remove()
  pushToast('已开始导出，浏览器将下载 ZIP 文件', 'info')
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
        <h2 id="tr-import-h">导入</h2>
        <span v-if="files.length > 0" class="tr-chip">已选 {{ files.length }} 个文件</span>
      </div>
      <p class="tr-desc">支持本系统导出的 ZIP 包，或散装的 <code>.md</code> 文件。单次上限 2000 个文件。</p>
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
      -->
      <div class="tr-row">
        <button type="button" class="tr-btn" @click="pickFiles">选择文件…</button>
        <input
          ref="fileInput"
          type="file"
          multiple
          accept=".zip,.md"
          class="tr-file-hidden"
          @change="onPick"
        />
        <span v-if="files.length > 0" class="tr-files">已选 {{ files.length }} 个文件</span>
        <span v-else class="tr-files tr-files-none">未选择文件</span>
      </div>

      <!--
        【第二十九轮 · 控件层重做】两个下拉收进统一的字段网格：
        标签在上、控件在下（横排是宽屏特权），下拉用 `appearance: none` +
        主题色 chevron —— 原生箭头在不同系统上形状/内边距都不同，与
        `--c-border` 的控件语言对不上（用户实测"下拉框太丑"）。
        选项文案同时收短：长括号说明移到字段下方的提示行，避免撑破控件。
      -->
      <div class="tr-grid">
        <label class="tr-field">
          <span class="tr-label">资源策略</span>
          <span class="tr-select-wrap">
            <select v-model="assetPolicy" class="tr-select">
              <option value="import">下载并转为本地附件</option>
              <option value="local">保留本地相对路径</option>
              <option value="keep">保留外链原样</option>
            </select>
            <ChevronDown class="tr-chevron" :size="16" aria-hidden="true" />
          </span>
          <span class="tr-hint">import 会下载外链图片；local / keep 不下载</span>
        </label>
        <label class="tr-field">
          <span class="tr-label">第三方语法转换</span>
          <span class="tr-select-wrap">
            <select v-model="cleanup" class="tr-select">
              <option :value="true">开启</option>
              <option :value="false">关闭</option>
            </select>
            <ChevronDown class="tr-chevron" :size="16" aria-hidden="true" />
          </span>
          <span class="tr-hint">转换 Frontmatter / [[wiki]] / #tag</span>
        </label>
      </div>

      <div class="tr-actions">
        <button type="button" class="tr-btn primary" :disabled="submitting || files.length === 0" @click="submitImport">
          {{ submitting ? '提交中…' : '开始导入' }}
        </button>
        <!-- 已选数量在上面文件选择行已提示，这里不再重复；无文件时按钮本身就是禁用态。 -->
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
              uid 冲突 {{ job.uidConflicts }} 篇。
            </p>
            <div v-if="job.assets" class="tr-report">
              <p>
                资源：共 {{ job.assets.total }} 个，下载 {{ job.assets.downloaded }}，包内 {{ job.assets.fromPackage }}，
                data URI {{ job.assets.fromDataUri }}，去重 {{ job.assets.deduped }}，保留外链 {{ job.assets.keptOriginal }}。
              </p>
              <table v-if="job.assets.failed.length > 0" class="tr-table">
                <caption>失败清单（{{ job.assets.failed.length }}）</caption>
                <thead>
                  <tr><th>笔记</th><th>URL</th><th>原因</th></tr>
                </thead>
                <tbody>
                  <tr v-for="(f, i) in job.assets.failed" :key="i">
                    <td>{{ f.note }}</td><td class="tr-url">{{ f.url }}</td><td>{{ f.reason }}</td>
                  </tr>
                </tbody>
              </table>
              <button v-if="job.assets.failed.length > 0" type="button" class="tr-btn" @click="exportFailuresCsv">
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
        <h2 id="tr-export-h">导出</h2>
      </div>
      <p class="tr-desc">
        导出为 ZIP 包（含 <code>notes/</code> + <code>attachments/</code> + <code>metadata.json</code>）。
        <code>folder</code> 范围<strong>递归包含全部子孙文件夹</strong>；一律排除回收站笔记，默认包含归档笔记。
        超过 10,000 篇时建议按文件夹分批。
      </p>
      <div class="tr-grid">
        <label class="tr-field">
          <span class="tr-label">范围</span>
          <span class="tr-select-wrap">
            <select v-model="exportScope" class="tr-select">
              <option value="all">全部笔记</option>
              <option value="folder">某个文件夹</option>
              <option value="tag">某个标签</option>
            </select>
            <ChevronDown class="tr-chevron" :size="16" aria-hidden="true" />
          </span>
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
      <div class="tr-actions">
        <button type="button" class="tr-btn primary" @click="doExport">导出 ZIP</button>
      </div>
      <p class="tr-note">单篇 <code>.md</code> 下载在编辑器标题栏「更多」菜单里（纯前端，不含附件）。</p>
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
 * 故改为 `stretch`：子项从容器左内边距开始排，宽度取 `min(100%, 920px)`。
 * 920 的上限保留（超宽屏下表单行不至于拉成一条横线），但不再居中。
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
.tr > * {
  width: 100%;
  max-width: 920px;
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
  background: var(--c-surface);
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
.tr-actions {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: var(--sp-2);
  margin-top: var(--sp-1);
}
.tr-files {
  font-size: var(--fs-14);
  color: var(--c-muted);
}
.tr-files-none {
  color: var(--c-muted);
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
