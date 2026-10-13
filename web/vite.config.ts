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
    // 【M0 实测】默认 500 kB 阈值会在 mermaid 那个 662 kB 的**异步** chunk 上报警。
    // 该 chunk 只在用户插入 Mermaid 代码块时才按需加载，与 2.3 的"首屏主包
    // < 250 KB gzip"无关（gzip 后 143 kB，且不在入口静态闭包里）。
    //
    // 真正的首屏体积闸门不在构建器这里，而在 scripts/spikes/vite-build.mjs ——
    // 它读 .vite/manifest.json 算入口的**静态 import 闭包**并断言 gzip < 250 KB。
    // 本阈值只兜"异步块异常膨胀"，**不设 0 关掉**。
    //
    // 【M3.2 决策】阈值**保持 700，不再跟随产物上调**。已知会触发它的只有
    // cpp-BXkqSLqP.js（≈797 kB min / 61 kB gzip）—— Shiki 的 C++ TextMate 语法本体，
    // 5.3.2 固定 16 种语言里 cpp 在列，且按语言懒加载（正文出现 ```cpp 才拉）。
    // 语法文件本身就这么大，压不下去。
    //
    // 之所以不把它抬到 900 消掉：那是"追着产物抬阈值"的军备竞赛 —— 将来再加一种
    // 语法大语言（如 C#）又会超，每次都要改配置，而配置改动本身会掩盖真实回归。
    // 这条告警因此**容忍**，登记在 docs/M3.2_验证步骤.md 的"已知构建告警"里。
    chunkSizeWarningLimit: 700,

    // 【M3.2 决策】Rolldown 的 `checks.bundlerTimings` 保持默认（开启），其输出
    //   [PLUGIN_TIMINGS] JavaScript callbacks ran for 4.6s of this 6.2s build (74%)
    //   - plugin vite:css-post renderChunk (55%, 3.4s, 131 calls)
    // 是**构建期性能建议**，不是正确性问题：131 次调用 ≈ chunk 数量（Shiki 按语言
    // 逐一切分所致），每次 ~26 ms。
    //
    // 曾考虑关掉它以避免每次构建刷屏，但最终**保留**：关掉等于丢掉唯一一条
    // perf 回归线索，而"刷屏"的代价只是多几行输出。该告警同样登记在
    // docs/M3.2_验证步骤.md 的"已知构建告警"里，判据是"构建耗时是否显著变长"。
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
