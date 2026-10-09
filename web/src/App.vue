<script setup lang="ts">
// M0 占位组件（M3.1 由真实视图替换）。
//
// 这里刻意保留了两条引用路径，它们是 2.5「Vite 8（Rolldown）」烟囱的验证对象：
//   - render() 同步引入 markdown-it 及其插件 → 应落在 md-vendor chunk；
//   - loadMermaid / loadKaTeX 等动态 import → 应各自独立成 chunk，不进主包。
import { render } from './markdown/pipeline'
import { langCount } from './markdown/shiki'
import {
  loadMermaid,
  loadKaTeX,
  loadCytoscape,
  loadMarkmap,
  loadDiff,
  loadShikiTransformers,
} from './markdown/lazy'
import { countWords } from '@shared/count'

const sample =
  '# 标题\n\n> [!NOTE]\n> 警示块\n\n- [x] 已完成任务\n\n==高亮== :smile:\n\n$E=mc^2$\n'

const html = render(sample)
const words = countWords(sample)

async function warmup() {
  await Promise.all([
    loadMermaid(),
    loadKaTeX(),
    loadCytoscape(),
    loadMarkmap(),
    loadDiff(),
    loadShikiTransformers(),
  ])
}
</script>

<template>
  <main>
    <p>Notes — M0 脚手架占位页</p>
    <p>shiki 语言数：{{ langCount }}；样本文字数：{{ words }}</p>
    <button type="button" @click="warmup">预取重型模块</button>
    <!-- 渲染结果由 markdown-it 产出，已设 html:false，不含原始 HTML -->
    <div v-html="html" />
  </main>
</template>
