import { fileURLToPath, URL } from 'node:url'
import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'

// 2.3 的分片约束在此落地为**机器可验证的配置**，而不是"写了动态 import 就自然生效"。
//
// Vite 8 用 Rolldown 统一替换 esbuild + Rollup，分包配置随之改为
// build.rolldownOptions.output.codeSplitting（manualChunks 在 Rolldown 中已废弃）。
//
// 【M0 实测修正，与方案书 2.3 不同】2.3 写的是 output.advancedChunks.groups，
// 但在 Vite 8.3.4 / Rolldown 上该写法会打印
//   WARN  advancedChunks option is deprecated, please use codeSplitting instead.
// 即 advancedChunks 已被改名，形状不变（{ groups: [...] }）。2.3 需同步更正。
//
// 【M0 实测修正 —— 与方案书 2.3 的结论相反，必须按此实现】
//
// 2.3 要求给 Mermaid / KaTeX / cytoscape / markmap 单独写 test 组，理由是"防止它们
// 被同步路径间接引用而混入主包"。实测（Vite 8.3.4 / Rolldown）证明这条**在 Rolldown
// 上会起反作用**：
//
//   - 给"仅被动态 import 的依赖"指定命名分组后，Rolldown 会把它变成**入口的静态
//     chunk**，并写进 index.html 的 <link rel="modulepreload">。实测首屏因此多出
//     mermaid 912 KB gzip + katex 157 KB gzip + markmap 90 KB gzip，直接击穿
//     "主包 < 250 KB gzip"，且不报任何错（构建日志一切正常）。
//   - 不给它们分组时，Rolldown 的默认切分反而做得更好：mermaid 被拆成
//     mermaid.core / sequenceDiagram / architectureDiagram / … 多个异步 chunk，
//     首屏只加载真正需要的那一个；katex、cytoscape 也各自成异步 chunk。
//
// 因此这里**只给静态引入的 vendor 分组**（vue / cm6 / markdown-it，用于长期缓存），
// 重型依赖交给 Rolldown 默认切分。2.3 的判据（"重型依赖不得进首屏主包"）不变，
// 改变的只是达成方式——并由 scripts/spikes/vite-build.mjs 用 manifest 机器校验。
//
// build.manifest 打开就是为了那个校验：比正则扫产物可靠得多。
export default defineConfig({
  plugins: [vue()],
  resolve: {
    // 与 2.5「CodeMirror 6 子包版本对齐」烟囱联动。@codemirror/state 若被打进两份，
    // CM6 运行时会抛 "Unrecognized extension value" 且错误信息不指向版本重复。
    // vue 同理（2.2 明确不引入 Pinia，跨组件共享全靠 provide/inject）。
    dedupe: ['vue', '@codemirror/state', '@codemirror/view'],
    alias: {
      '@shared': fileURLToPath(new URL('../shared', import.meta.url)),
    },
  },
  build: {
    manifest: true,

    // 【M0 实测】默认 500 kB 阈值会在 mermaid 那个 662 kB 的**异步** chunk 上报警。
    // 该 chunk 只在用户插入 Mermaid 代码块时才按需加载，与 2.3 的"首屏主包
    // < 250 KB gzip"无关（gzip 后 143 kB，且不在入口静态闭包里）。
    //
    // 之所以敢把阈值抬到 700 而不是简单地设 0 关掉：真正的首屏体积闸门不在构建器
    // 这里，而在 scripts/spikes/vite-build.mjs —— 它读 .vite/manifest.json 算入口的
    // **静态 import 闭包**并断言 gzip < 250 KB。本阈值只用于兜住"异步块异常膨胀"
    // 这一类回归，仍会在超过 700 kB 时报警，不是静音。
    chunkSizeWarningLimit: 700,

    rolldownOptions: {
      output: {
        codeSplitting: {
          groups: [
            // 框架核心：单独成 chunk，长期缓存
            { name: 'vue-vendor', test: /[\\/]node_modules[\\/](vue|@vue|vue-router)[\\/]/, priority: 30 },

            // 编辑器核心（CM6 四个基础子包 + lang-markdown），首屏必需但不随业务变
            { name: 'cm6-vendor', test: /[\\/]node_modules[\\/]@codemirror[\\/]/, priority: 25 },

            // 渲染管线基础（markdown-it 及其插件），编辑器与预览都要用
            { name: 'md-vendor', test: /[\\/]node_modules[\\/](markdown-it|@mdit)[\\/]/, priority: 20 },

            // 【M0 实测修正】2.3 还写了一个 "其余 vendor 兜底（priority 5，
            // maxSize 300_000）" 的 catch-all 组。实测它同样有害：
            //   - 所有未匹配的 node_modules 都被命名为 vendor-*.js，
            //     cytoscape / katex / mermaid 的内部依赖也叫这个名字，
            //     产物可读性归零，无法用文件名判断"重型依赖是否独立"；
            //   - maxSize 触发的二次切分又额外产生两条**首屏静态** vendor chunk。
            // 去掉它之后，Rolldown 默认切分给出的名字（cytoscape.esm / katex /
            // mermaid.core / sequenceDiagram …）反而能直接反映模块归属。
            //
            // 因此这里只保留三个静态 vendor 组；重型依赖**一个组都不给**。
            // "不得进首屏主包"由 scripts/spikes/vite-build.mjs 用 manifest 断言。
          ],
        },
      },
    },
  },
})
