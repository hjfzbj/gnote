<script setup lang="ts">
// M3.2 的笔记详情：只读预览 + 编辑器占位。
//
// 编辑器（4.4.2）与保存链路（5.2 / 5.17）属于第 3 批（M3.3），本批不实现。
// 但卡片已经链到 `/note/:uid`，若没有这条路由，点击卡片会被兜底路由
// 重定向回列表 —— 表现为"点了没反应"，且与"前端打包失败"无法区分。
//
// 【审查修正 M3.2-R23】本页**必须承载渲染管线的只读预览**。
//
// 原因：渲染管线（5.3 / 5.3.1-5.3.5）是**本批**的交付物，而 `enhance()` /
// `attachCodeCopy()` / `attachLightbox()` 在此之前**没有任何调用方** —— 它们要等
// M3.3 的编辑器容器才被挂载。结果是：本批的全部渲染能力（代码高亮、复制按钮、
// 图片灯箱、公式、mermaid）**在 M3.2 阶段完全不可见、不可验证**，用户实测只看到
// 一块纯文本，很难区分"没实现"与"没接上"。
//
// 无法验证的交付物等于没交付，故在此加一个只读预览区作为宿主：
// 它只做"取正文 → render → enhance"，**不含任何编辑与保存逻辑**，不与 M3.3 冲突
// （M3.3 会用真正的编辑器替换本页）。
//
// 只读预览不是编辑器：不提供 textarea、不做自动保存、不发 PUT。

import { nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import { api } from '../api/client'
import { render, renderWithMath } from '../markdown/pipeline'
import { enhance } from '../markdown/phase2'
import { attachCodeCopy } from '../markdown/fence'
import { attachLightbox, closeLightbox } from '../markdown/lightbox'

/**
 * 5.14：图片尺寸档位。`metadata.imageSizes` 的键是附件 uid。
 *
 * 取值是**档位名**而不是像素值 —— 前端据此追加 `img-size-small` 等 class，
 * 具体尺寸由 CSS 决定（与 imageSizes 类型严格一致，否则类型检查报不兼容）。
 */
type ImageSize = 'small' | 'medium' | 'full'

/** 后端 NoteDTO 中与本页相关的子集。 */
interface NoteDetail {
  uid: string
  title?: string
  content?: string
  metadata?: { imageSizes?: Record<string, ImageSize> }
  updatedAt?: string
}

const route = useRoute()
const uid = String(route.params.uid ?? '')

const note = ref<NoteDetail | null>(null)
const html = ref('')
const errText = ref('')
/** 非致命降级提示（公式插件不可用等）。 */
const renderWarn = ref('')
const previewEl = ref<HTMLElement | null>(null)

let detachCopy: (() => void) | null = null
let detachLightbox: (() => void) | null = null
let controller: AbortController | null = null

async function load(): Promise<void> {
  // 快速连点时取消上一次：否则两个渲染任务竞速，先完成的会被后完成的覆盖。
  controller?.abort()
  controller = new AbortController()
  const signal = controller.signal

  errText.value = ''
  renderWarn.value = ''

  // 分步捕获。**不合并成一个 try** —— 合并后拿到的只有一句"加载失败"，
  // 无法区分"取不到笔记"与"渲染管线抛错"，用户侧表现为同样的空白页。
  let n: NoteDetail
  try {
    n = await api.get<NoteDetail>(`/api/notes/${uid}`, { signal })
  } catch (e) {
    if (signal.aborted || (e instanceof Error && e.name === 'AbortError')) return
    // 显示**真实**错误信息与 status，而不是笼统的"加载失败"。
    const msg = e instanceof Error ? e.message : String(e)
    const st = e && typeof e === 'object' && 'status' in e ? `（HTTP ${(e as { status: number }).status}）` : ''
    errText.value = `取笔记失败：${msg}${st}`
    console.error('[NoteStubView] 取笔记失败', e)
    return
  }
  if (signal.aborted) return
  note.value = n

  // 渲染管线。公式插件（@vscode/markdown-it-katex）是**按需动态 import**，
  // 一旦该包的导出形态与预期不符就在这里抛错；此时若整页失败，用户只会看到
  // 空白而无从判断是"没实现"还是"插件加载失败"。
  // 故：降级为同步 render()（不含公式），正文照常显示，并把原因显示在页面上。
  try {
    html.value = await renderWithMath(n.content ?? '')
  } catch (e) {
    console.error('[NoteStubView] renderWithMath 失败，降级为同步 render', e)
    /*
     * 【审查修正 M3.2-R34】此前无论什么笔记都在页面顶部挂一句
     * "公式插件加载失败"，实测**几乎每篇都出现**（含完全不含公式的笔记），
     * 噪音大到掩盖真正需要处理的那篇。
     *
     * 正确的取舍：公式插件不可用只影响**含公式**的正文。对不含公式的笔记，
     * 降级后结果与完整渲染完全一致，用户不需要知道，写进 console 即可。
     * 只有正文真的含 `$` 时才提示，并且**带上真实原因** —— 否则只看到
     * "加载失败"四个字，无法定位是导出形态、包解析还是 KaTeX 本身的问题。
     */
    const content = n.content ?? ''
    const hasMath = /\$[^\s]/.test(content)
    if (hasMath) {
      const reason = e instanceof Error ? e.message : String(e)
      renderWarn.value = `公式未能渲染（已降级为纯文本）：${reason}`
    }
    try {
      html.value = render(content)
    } catch (e2) {
      console.error('[NoteStubView] 同步 render 也失败', e2)
      errText.value = `渲染失败：${e2 instanceof Error ? e2.message : String(e2)}`
    }
  }
}

// html 落地到 DOM 之后再挂交互与阶段二增强 —— 早于此拿到的是空容器。
watch(html, async () => {
  await nextTick()
  const el = previewEl.value
  if (!el) return

  detachCopy?.()
  detachCopy = attachCodeCopy(el)
  detachLightbox?.()
  detachLightbox = attachLightbox(el)

  const signal = controller?.signal
  try {
    await enhance(el, { imageSizes: note.value?.metadata?.imageSizes, signal })
  } catch {
    // 增强失败不阻断：正文已经渲染出来了，降级为"无高亮的纯文本"好过整页空白。
  }
})

onBeforeUnmount(() => {
  controller?.abort()
  detachCopy?.()
  detachLightbox?.()
  closeLightbox()
})

void load()
</script>

<template>
  <main class="ph">
    <router-link class="ph-back" to="/">← 返回列表</router-link>

    <h1 class="ph-title">{{ note?.title || '（无标题）' }}</h1>

    <p v-if="errText" class="ph-error" role="alert">{{ errText }}</p>
    <p v-if="renderWarn" class="ph-warn" role="status">{{ renderWarn }}</p>

    <!--
      只读预览：渲染管线（5.3）的宿主。
      v-html 的内容来自 renderWithMath，而管线已设 html:false（B13，第 10 章 XSS 防线），
      原始 HTML 不会被解析。
    -->
    <div ref="previewEl" class="ph-preview markdown-body" v-html="html"></div>

    <p class="ph-lead">编辑器与保存链路随第 3 批（M3.3）落地。</p>
  </main>
</template>

<style scoped>
.ph {
  max-width: var(--content-max-width);
  margin: 0 auto;
  padding: var(--sp-6) var(--sp-4);
}

.ph-back {
  font-size: var(--fs-14);
  color: var(--c-accent);
}

.ph-title {
  margin: var(--sp-4) 0 0;
  font-size: var(--fs-20);
}

.ph-error {
  margin: var(--sp-3) 0 0;
  color: var(--c-danger);
  font-size: var(--fs-14);
}

.ph-warn {
  margin: var(--sp-3) 0 0;
  color: var(--c-muted);
  font-size: var(--fs-14);
}

.ph-preview {
  margin-top: var(--sp-4);
}

.ph-lead {
  margin: var(--sp-6) 0 0;
  color: var(--c-muted);
  font-size: var(--fs-14);
}
</style>
