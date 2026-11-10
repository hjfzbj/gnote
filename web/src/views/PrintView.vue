<script setup lang="ts">
// 专用打印文档（`/print/:uid`）——「导出 PDF」的真正落点。
//
// 【第四十九轮】为什么要新开一个视图，而不是继续对应用界面按 Ctrl+P：
//
//   旧实现是 `window.print()` + `@media print` 隐藏外壳。它有三个绕不过去的
//   硬伤，而且都不是调样式能修的：
//     ① **打印的是应用，不是文档**：`.np-body` 在屏幕上是 `overflow-y: auto`
//        的滚动容器，打印时必须靠一堆 `!important` 把它掰成文档流，而任何一处
//        漏掉就是"只打出第一页"；
//     ② **拿不到文档级结构**：书本意义上的"标题页 / 目录 / 页眉"在应用界面里
//        根本不存在，只能事后拼；
//     ③ **用户看到什么取决于他此刻在哪个模式**：编辑态打印出来是一块空
//        （预览组件没挂载），预览态才勉强有内容。
//
//   行业里的通行做法（Obsidian 的 printToPDF、GitHub 的 print view、Joplin 的
//   导出预览）都是**先渲染一份只含这篇笔记的独立文档，再交给打印引擎**。
//   浏览器打印引擎本身就是我们能拿到的最好的排版器（分页、孤行控制、字距、
//   中文字体都在系统里），真正的差别在于**喂给它的是什么文档**。
//
//   本视图因此只做三件事：拉一篇笔记 → 渲染成一份带标题页与目录的文档 →
//   调起打印。屏幕上它就是一份"打印预览"（灰底 + 纸面），Ctrl+P 只是它的一个
//   快捷键。
//
// 关于目录：这里**不做锚点跳转**。打印出来的目录没有可点的概念，而屏幕上的
// 锚点依赖 markdown-it-anchor 生成的 id（标题重名时会带序号，前端重算容易对
// 不上，点不动又看不出来）。目录在本文档里的职责是"让人一眼看清结构"，
// 与 Word 侧的 Heading/TOC 是同一个目的、同一份数据（buildOutline）。
import { computed, nextTick, onMounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { Printer, ArrowLeft } from '@lucide/vue'
import { api, ApiRequestError } from '../api/client'
import NotePreview from '../components/NotePreview.vue'
import { buildOutline, type OutlineItem } from '../editor/outline'

/**
 * 本页只用到这几项，故不 import 编辑器页里的 `NoteDTO`（那份是**组件内部**
 * 类型，不对外导出，也不该为了一个只读视图把它提成公共契约）。
 */
interface PrintNote {
  uid: string
  title: string
  content: string
  updatedAt?: string
  tags?: { id: number; name: string; color?: string }[]
}

const route = useRoute()
const router = useRouter()

const uid = computed(() => String(route.params.uid ?? ''))
const note = ref<PrintNote | null>(null)
const loading = ref(true)
const errText = ref('')
const withToc = ref(true)
const rendered = ref(false)
const printing = ref(false)

/** 目录只取 1–3 级：4 级往下在纸面上已经比正文更细，列进目录只是噪音。 */
const tocItems = computed<OutlineItem[]>(() =>
  buildOutline(note.value?.content ?? '').filter((h) => h.level <= 3),
)

const metaLine = computed(() => {
  const n = note.value
  if (!n) return ''
  const parts: string[] = []
  if (n.tags && n.tags.length > 0) parts.push(n.tags.map((t) => `#${t.name}`).join(' '))
  if (n.updatedAt) parts.push(`更新于 ${fmt(n.updatedAt)}`)
  return parts.join(' · ')
})

function fmt(iso: string): string {
  const t = Date.parse(iso)
  if (Number.isNaN(t)) return iso
  const d = new Date(t)
  const p = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`
}

async function load(): Promise<void> {
  loading.value = true
  errText.value = ''
  try {
    note.value = await api.get<PrintNote>(`/api/notes/${uid.value}`)
  } catch (e) {
    errText.value = e instanceof ApiRequestError ? `加载失败：${e.message}` : '网络不可达'
  } finally {
    loading.value = false
  }
}

/**
 * 等"纸上已经画完"再调打印。
 *
 * 三件事都到位才叫画完：① 预览的异步渲染（shiki 高亮）已回；② 字体已加载
 * （`document.fonts.ready`：不等的话中文会先按回退字体排一版，打印对话框里
 * 的行宽与页数都是错的）；③ 所有图片解码完成（否则图片位置是 0×0，分页会少
 * 一大块，图片还会挤到最后一页）。
 */
async function waitPaint(): Promise<void> {
  await nextTick()
  if (document.fonts?.ready) {
    await document.fonts.ready.catch(() => undefined)
  }
  const imgs = Array.from(document.querySelectorAll<HTMLImageElement>('.pv-body img'))
  await Promise.all(
    imgs.map((img) =>
      img.complete
        ? Promise.resolve()
        : new Promise<void>((resolve) => {
            img.addEventListener('load', () => resolve(), { once: true })
            img.addEventListener('error', () => resolve(), { once: true })
            // 兜底：坏图永远不 load，不能因此卡住打印入口。
            window.setTimeout(resolve, 3000)
          }),
    ),
  )
}

async function doPrint(): Promise<void> {
  if (printing.value) return
  printing.value = true
  try {
    await waitPaint()
    window.print()
  } finally {
    printing.value = false
  }
}

function onPreviewRendered(): void {
  rendered.value = true
  void maybeAutoPrint()
}

let autoPrinted = false
async function maybeAutoPrint(): Promise<void> {
  if (autoPrinted) return
  if (route.query.auto !== '1') return
  if (!rendered.value) return
  autoPrinted = true
  await doPrint()
}

function back(): void {
  // 从编辑器点"导出 PDF"进来的（auto=1）：回上一页；
  // 直接打开链接（书签 / 新窗口）时回编辑页，避免退到浏览器空白页。
  if (window.history.length > 1 && route.query.auto === '1') {
    router.back()
    return
  }
  void router.push(`/note/${uid.value}`)
}

onMounted(() => {
  void load()
})

// 打印结束后自动回编辑器：用户点了"保存"却停在一张纸上，还得自己找回去。
// 只在主动打印（auto=1）时回，避免用户手动 Ctrl+P 浏览时被弹走。
window.addEventListener('afterprint', () => {
  if (route.query.auto === '1') back()
})
</script>

<template>
  <div class="pv-shell">
    <!-- 屏幕上的工具条：打印时整条消失（它不属于文档） -->
    <div class="pv-bar" role="toolbar" aria-label="打印操作">
      <button type="button" class="pv-btn" @click="back">
        <ArrowLeft :size="16" />
        <span>返回</span>
      </button>
      <label class="pv-check">
        <input v-model="withToc" type="checkbox" />
        <span>包含目录</span>
      </label>
      <button type="button" class="pv-btn primary" :disabled="printing || loading" @click="doPrint">
        <Printer :size="16" />
        <span>打印 / 保存为 PDF</span>
      </button>
    </div>

    <div v-if="loading" class="pv-state">正在生成文档…</div>
    <div v-else-if="errText" class="pv-state err" role="alert">{{ errText }}</div>

    <article v-else-if="note" class="pv-page">
      <header class="pv-head">
        <h1 class="pv-title">{{ note.title || '无标题' }}</h1>
        <p v-if="metaLine" class="pv-meta">{{ metaLine }}</p>
      </header>

      <nav v-if="withToc && tocItems.length >= 2" class="pv-toc" aria-label="目录">
        <h2 class="pv-toc-head">目录</h2>
        <ul>
          <li
            v-for="(h, i) in tocItems"
            :key="i"
            :class="`lv${h.level}`"
          >
            {{ h.text || '（无标题）' }}
          </li>
        </ul>
      </nav>

      <div class="pv-body">
        <NotePreview :content="note.content" :narrow="false" :disabled="true" @rendered="onPreviewRendered" />
      </div>

      <footer class="pv-foot">
        <span>{{ note.title || '无标题' }}</span>
      </footer>
    </article>
  </div>
</template>

<style scoped>
/*
 * 屏幕态 = 打印预览：灰底 + 居中纸面。
 *
 * 这不是装饰。用户点"打印/保存为 PDF"之前，唯一能判断"结果对不对"的机会就是
 * 这一屏；把它做成和应用界面同样的白底铺满，等于什么都没预览到。
 */
.pv-shell {
  min-height: 100vh;
  padding: 72px 16px 48px;
  background: var(--c-bg);
}

.pv-bar {
  position: fixed;
  top: 0;
  left: 0;
  right: 0;
  z-index: 10;
  display: flex;
  align-items: center;
  gap: 12px;
  padding: 10px 20px;
  background: color-mix(in srgb, var(--c-surface) 88%, transparent);
  -webkit-backdrop-filter: blur(12px) saturate(1.4);
  backdrop-filter: blur(12px) saturate(1.4);
  border-bottom: 1px solid var(--c-border);
}
.pv-btn {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  min-height: 32px;
  padding: 0 12px;
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
  background: var(--c-surface);
  color: var(--c-text);
  font-size: var(--fs-14);
  cursor: pointer;
}
.pv-btn:hover:not(:disabled) {
  background: var(--c-hover);
}
.pv-btn.primary {
  margin-left: auto;
  border-color: var(--c-accent);
  background: var(--c-accent);
  color: var(--c-on-accent);
}
.pv-btn:disabled {
  opacity: 0.6;
  cursor: default;
}
.pv-check {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: var(--fs-14);
  color: var(--c-text);
  cursor: pointer;
}
.pv-state {
  max-width: 190mm;
  margin: 0 auto;
  padding: 40px;
  background: var(--c-surface);
  color: var(--c-muted);
  text-align: center;
}
.pv-state.err {
  color: var(--c-danger);
}

/* 纸面：A4 比例、真实页边距（与 @page 的 15mm 对齐，屏幕预览才不会骗人） */
.pv-page {
  box-sizing: border-box;
  width: 210mm;
  max-width: 100%;
  min-height: 297mm;
  margin: 0 auto;
  padding: 15mm;
  /* 【第 30 轮 · 打印介质的显式例外】这里的白纸黑字与纸张投影是**固定**的：
     打印预览模拟的是一张物理 A4 纸，输出到纸面时主题色反而是错的（深色主题
     会打出一整页黑墨）。与 print.css 的 @media print 同源，不跟随 data-theme，
     属于经过审计的介质例外，不是漏接主题变量的死角。 */
  background: #fff;
  color: #1c1b19;
  box-shadow: 0 2px 8px rgb(0 0 0 / 8%), 0 18px 48px rgb(0 0 0 / 12%);
  border-radius: 2px;
}

.pv-head {
  padding-bottom: 12px;
  margin-bottom: 18px;
  border-bottom: 1px solid #e2e0dc;
}
.pv-title {
  margin: 0;
  font-size: var(--fs-24);
  line-height: 1.3;
  font-weight: 650;
}
.pv-meta {
  margin: 8px 0 0;
  font-size: var(--fs-12);
  color: #767472;
}

.pv-toc {
  margin: 0 0 20px;
  padding: 12px 16px;
  background: #faf9f7;
  border: 1px solid #eeede9;
  border-radius: 4px;
}
.pv-toc-head {
  margin: 0 0 8px;
  font-size: var(--fs-14);
  font-weight: 600;
  letter-spacing: 0.04em;
  color: #55524e;
}
.pv-toc ul {
  margin: 0;
  padding: 0;
  list-style: none;
}
.pv-toc li {
  font-size: var(--fs-14);
  line-height: 1.7;
  color: #33312c;
}
.pv-toc li.lv2 {
  padding-left: 16px;
  color: #55524e;
}
.pv-toc li.lv3 {
  padding-left: 32px;
  color: #767472;
}

/*
 * 预览组件在屏幕上是"限高 + 内部滚动"的容器；在纸上必须是**自然流**。
 * 这一层不改 NotePreview 自己（它在分屏里需要那条规则），只在本视图覆盖。
 */
.pv-body :deep(.np),
.pv-body :deep(.np-body) {
  height: auto;
  min-height: 0;
  overflow: visible;
  background: transparent;
}
.pv-body :deep(.np-body) {
  padding: 0;
  max-width: none;
}

.pv-body :deep(.code-copy),
.pv-body :deep(.code-copy-live) {
  display: none;
}

.pv-foot {
  margin-top: 28px;
  padding-top: 8px;
  border-top: 1px solid #eeede9;
  font-size: var(--fs-12);
  color: #a3a19d;
}

/*
 * 打印时：去掉一切屏幕装饰，只留纸面内容。
 * 页边距由 `@page`（print.css）负责，这里必须清零 —— 两处同时留边距会叠加成
 * 30mm，正文版心被压掉一大截。
 */
@media print {
  .pv-shell {
    min-height: 0;
    padding: 0;
    background: #fff;
  }
  .pv-bar {
    display: none !important;
  }
  .pv-page {
    width: auto;
    max-width: none;
    min-height: 0;
    margin: 0;
    padding: 0;
    box-shadow: none;
    border-radius: 0;
  }
  /* 目录与正文之间不要恰好断页 */
  .pv-toc {
    break-inside: avoid;
    page-break-inside: avoid;
  }
  .pv-foot {
    display: none;
  }
}
</style>
