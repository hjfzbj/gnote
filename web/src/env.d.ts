/// <reference types="vite/client" />

// 2.2 的技术栈不含 vue-tsc，因此 tsc 无法解析 .vue 单文件组件的类型。
// 这里给出最小声明，使 `tsc --noEmit` 能通过（.vue 内部的类型检查交给构建期）。
declare module '*.vue' {
  import type { DefineComponent } from 'vue'
  const component: DefineComponent<Record<string, unknown>, Record<string, unknown>, unknown>
  export default component
}

// 以下官方插件（2.2）只提供 ESM 入口且不带类型声明，社区 @types 也已停更。
// 它们都是"装上去就能用"的极简规则插件，声明为 any 默认值即可，
// 不引入额外 @types 依赖（2.2 的技术栈里没有它们）。
declare module 'markdown-it-footnote'
declare module 'markdown-it-emoji'
declare module 'markdown-it-mark'
