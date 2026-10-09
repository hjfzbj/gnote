import { createApp } from 'vue'
import App from './App.vue'

// M0 阶段的占位入口：只保证 Vite 8（Rolldown）能构建出可运行的产物，
// 供 scripts/spikes/vite-build.mjs 校验分片与包体。真实路由与视图在 M3.1 落地。
createApp(App).mount('#app')
