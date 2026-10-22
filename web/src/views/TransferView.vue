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
    <h1>导入 / 导出</h1>

    <!-- ── 导入 ─────────────────────────────────────────────────────── -->
    <section class="tr-card" aria-label="导入">
      <h2>导入</h2>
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
      <div class="tr-row tr-opts">
        <label>
          资源策略
          <select v-model="assetPolicy">
            <option value="import">import（下载外链图片并转为本地附件）</option>
            <option value="local">local（保留本地相对路径引用）</option>
            <option value="keep">keep（保留外链原样）</option>
          </select>
        </label>
        <label>
          第三方语法转换
          <select v-model="cleanup">
            <option :value="true">on（转换 Frontmatter / [[wiki]] / #tag）</option>
            <option :value="false">off（保持原样）</option>
          </select>
        </label>
      </div>
      <div class="tr-row">
        <button type="button" class="tr-btn primary" :disabled="submitting || files.length === 0" @click="submitImport">
          {{ submitting ? '提交中…' : '开始导入' }}
        </button>
        <!-- 已选数量在上面文件选择行已提示，这里不再重复；无文件时按钮本身就是禁用态。 -->
      </div>

      <!-- 进度区（5.11.3.5 阶段文案）。 -->
      <div v-if="job" class="tr-progress" role="status" aria-live="polite">
        <p class="tr-phase">{{ progressText }}</p>
        <div v-if="job.progress.percent !== null" class="tr-bar">
          <div class="tr-bar-inner" :style="{ width: job.progress.percent + '%' }" />
        </div>
        <button
          v-if="job.status !== 'done' && job.status !== 'failed' && job.status !== 'cancelled'"
          type="button"
          class="tr-btn"
          @click="cancelImport"
        >
          取消导入
        </button>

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
    <section class="tr-card" aria-label="导出">
      <h2>导出</h2>
      <p class="tr-desc">
        导出为 ZIP 包（含 <code>notes/</code> + <code>attachments/</code> + <code>metadata.json</code>）。
        <code>folder</code> 范围<strong>递归包含全部子孙文件夹</strong>；一律排除回收站笔记，默认包含归档笔记。
        超过 10,000 篇时建议按文件夹分批。
      </p>
      <div class="tr-row tr-opts">
        <label>
          范围
          <select v-model="exportScope">
            <option value="all">全部</option>
            <option value="folder">某文件夹</option>
            <option value="tag">某标签</option>
          </select>
        </label>
        <label v-if="exportScope === 'folder'">
          文件夹
          <select v-model="scopeId">
            <option value="">请选择</option>
            <option v-for="f in folders" :key="f.id" :value="String(f.id)">{{ f.name }}</option>
          </select>
        </label>
        <label v-else-if="exportScope === 'tag'">
          标签
          <select v-model="scopeId">
            <option value="">请选择</option>
            <option v-for="t in tags" :key="t.id" :value="String(t.id)">{{ t.name }}</option>
          </select>
        </label>
        <label>
          模式
          <select v-model="exportMode">
            <option value="archive">archive（原样正文 + 附件打包，用于备份 / 回导本系统）</option>
            <option value="portable">portable（图片改相对路径，可用 Typora / Obsidian 直接打开）</option>
          </select>
        </label>
      </div>
      <div class="tr-row">
        <button type="button" class="tr-btn primary" @click="doExport">导出 ZIP</button>
      </div>
      <p class="tr-note">单篇 <code>.md</code> 下载在编辑器标题栏「更多」菜单里（纯前端，不含附件）。</p>
    </section>
  </main>
</template>

<style scoped>
.tr {
  display: flex;
  flex-direction: column;
  gap: 16px;
  min-height: 0;
  height: 100%;
  overflow-y: auto;
  padding: 16px;
}
.tr h1 {
  margin: 0;
  font-size: 18px;
  color: var(--c-text);
}
.tr-card {
  padding: 16px;
  border: 1px solid var(--c-border);
  border-radius: var(--radius-md, 12px);
  background: var(--c-surface);
}
.tr-card h2 {
  margin: 0 0 8px;
  font-size: 16px;
  color: var(--c-text);
}
.tr-desc {
  margin: 0 0 12px;
  font-size: 13px;
  color: var(--c-muted);
}
.tr-desc code {
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  background: var(--c-surface-2);
  border-radius: 4px;
  padding: 1px 5px;
}
.tr-row {
  display: flex;
  align-items: center;
  gap: 12px;
  flex-wrap: wrap;
  margin-bottom: 12px;
}
/*
 * 【第二十七轮 · 移动优先】基础态（窄屏）：**标签在上、控件在下**。
 *
 * 原来写的是 `display: inline-flex` 横排，390px 下"第三方语法转换"被挤成两行、
 * "资源策略"竖排折字（实机截图可见）。横排只在宽屏给得起宽度，故把它放进
 * ≥600px 的增强块，基础态一律竖排 —— 与 4.1 的移动优先方向一致。
 */
.tr-opts label {
  display: flex;
  flex-direction: column;
  align-items: stretch;
  gap: 6px;
  width: 100%;
  font-size: 13px;
  color: var(--c-muted);
}
.tr-opts select {
  min-height: var(--tap-min);
  padding: 0 8px;
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm, 8px);
  background: var(--c-bg);
  color: var(--c-text);
  font-size: 13px;
  /* 窄屏铺满标签宽（竖排时右侧不留一条空白）；宽屏再收到 320（见下方增强块）。 */
  max-width: none;
}
@media (min-width: 600px) {
  .tr-opts label {
    flex-direction: row;
    align-items: center;
    width: auto;
  }
  .tr-opts select {
    max-width: 320px;
  }
}
.tr-files {
  font-size: 13px;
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
  min-height: var(--tap-min);
  padding: 0 14px;
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm, 8px);
  background: var(--c-surface);
  color: var(--c-text);
  font-size: 14px;
  cursor: pointer;
}
.tr-btn.primary {
  border-color: var(--c-accent);
  background: var(--c-accent);
  color: var(--c-on-accent);
}
.tr-btn:disabled {
  opacity: 0.6;
  cursor: default;
}
.tr-note {
  margin: 8px 0 0;
  font-size: 12px;
  color: var(--c-muted);
}
.tr-note code {
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  background: var(--c-surface-2);
  border-radius: 4px;
  padding: 1px 5px;
}

.tr-progress {
  margin-top: 12px;
  padding: 12px;
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm, 8px);
  background: var(--c-bg);
}
.tr-phase {
  margin: 0 0 8px;
  font-size: 14px;
  color: var(--c-text);
}
.tr-bar {
  height: 6px;
  border-radius: 999px;
  background: var(--c-surface-2);
  overflow: hidden;
  margin-bottom: 12px;
}
.tr-bar-inner {
  height: 100%;
  background: var(--c-accent);
}
.tr-error {
  margin: 8px 0;
  color: var(--c-danger);
  font-size: 13px;
}
.tr-report h3 {
  margin: 12px 0 6px;
  font-size: 14px;
  color: var(--c-text);
}
.tr-report p {
  margin: 0 0 6px;
  font-size: 13px;
  color: var(--c-muted);
}
.tr-table {
  width: 100%;
  border-collapse: collapse;
  margin: 8px 0;
  font-size: 12px;
}
.tr-table caption {
  text-align: left;
  padding: 4px 0;
  color: var(--c-muted);
  font-size: 12px;
}
.tr-table th,
.tr-table td {
  border: 1px solid var(--c-border);
  padding: 4px 8px;
  text-align: left;
  color: var(--c-text);
}
.tr-table th {
  background: var(--c-surface-2);
  font-weight: 600;
}
.tr-url {
  max-width: 240px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
}
.tr-warnings {
  margin: 8px 0 0;
  padding-left: 20px;
  font-size: 12px;
  color: var(--c-warning);
}

@media (prefers-reduced-motion: reduce) {
  .tr-btn {
    transition: none;
  }
}
</style>
