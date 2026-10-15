import { createApp } from 'vue'
import App from './App.vue'
import { router } from './router'
import './styles/tokens.css'
// 5.3 渲染产物的排版（代码块 / 行号 / 复制按钮）。缺它时 Shiki 的 .line 会首尾相接。
import './styles/markdown.css'
// 5.11：导出 PDF 依赖的打印样式（window.print + @media print）。
import './styles/print.css'

// M3.1：真实入口（M0 的占位入口到此结束）。
//
// 挂载顺序有讲究：**先 use(router) 再 mount**。反过来会在首次渲染时拿不到
// 当前路由，路由守卫也就没机会在首屏前跑，表现为"直接访问 /note/xxx 时
// 先闪一下首页再跳转"。
createApp(App).use(router).mount('#app')
