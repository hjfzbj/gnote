import { createApp } from 'vue'
import App from './App.vue'
import { router } from './router'
import './styles/tokens.css'
// 浮层进出场（遮罩淡入 / 抽屉滑入）—— 跨组件共用一组类，避免三份漂移。
import './styles/motion.css'
// 5.3 渲染产物的排版（代码块 / 行号 / 复制按钮）。缺它时 Shiki 的 .line 会首尾相接。
import './styles/markdown.css'
// 5.11：导出 PDF 依赖的打印样式（window.print + @media print）。
import './styles/print.css'
// 4.6.1：首屏主题由 index.html 的内联脚本定好，这里只做"与服务端偏好对齐"。
import { syncThemeFromServer } from './theme'
// 4.8（M3.10 第 6 批）：本地临时状态的装载 + 应用内导航栈。
import { loadTabs } from './state/tabs'
import { loadRecents } from './state/recents'
import { installNavHistory } from './state/navHistory'
// 5.16：排版偏好（字号 / 字体 / 行距 / 行宽）→ `:root` 上的 CSS 变量。
import { loadTypography } from './state/typography'
// 5.13.1：键位是服务端偏好（跨设备同步），要在首次按键之前读回来。
import { loadKeybindings } from './composables/useKeybindings'
// 【第十一轮】动效偏好：解析 system/full/reduced → `<html data-motion>`。
// 纯本地、无网络请求，必须在 mount 之前同步跑完（首屏第一帧就要定好）。
import { installMotionPreference } from './state/motion'

installMotionPreference()

// M3.1：真实入口（M0 的占位入口到此结束）。
//
// 挂载顺序有讲究：**先 use(router) 再 mount**。反过来会在首次渲染时拿不到
// 当前路由，路由守卫也就没机会在首屏前跑，表现为"直接访问 /note/xxx 时
// 先闪一下首页再跳转"。
createApp(App).use(router).mount('#app')

/*
 * 第五十轮：向 index.html 的启动护栏报到。
 *
 * 那段内联脚本的看门狗在 8 秒后检查 `#app` 是否为空，为空就当场把"页面没能启动"
 * 画在屏幕上（白屏是最不可接受的失败态：用户拿不到可操作信息，开发者拿不到线索）。
 * 挂载成功必须回报，否则正常启动也会被判成失败 —— 误报比不报更糟。
 *
 * 用可选调用而不是 if：护栏脚本理论上可能被 CSP / 浏览器挡掉，那时它不存在，
 * 而"护栏不在"绝不能反过来把应用搞崩。
 */
;(window as unknown as { __gnoteBoot?: { ok: () => void } }).__gnoteBoot?.ok()

// 主题：首屏已由内联脚本定好，这里异步与服务端对齐（不阻塞渲染）。
void syncThemeFromServer()

/*
 * 【M3 第 6 批】三样本地 / 服务端状态的装载。
 *
 * 都是"读一次放进响应式变量"，失败一律不影响主流程：
 *   · `loadTabs` / `loadRecents`：纯本地（4.8 / 5.16），读不到就是空列表；
 *   · `installNavHistory`：必须在**挂载之后**注册 `afterEach` —— 挂在之前会让
 *     首次导航（守卫放行那一刻）漏记，栈的起点变成第二个页面；
 *   · `loadKeybindings`：服务端偏好，失败回落默认键位表（键位不可用不能挡住应用）。
 *
 * 顺序无关，但都必须在 mount 之后：前两者写 localStorage、后者发请求，
 * 抢在首屏渲染之前只会拖慢首屏，而它们的内容没有一个是首屏需要的。
 */
loadTabs()
loadRecents()
installNavHistory(router)
void loadKeybindings()
/*
 * 【第六十一轮】排版偏好。放在 mount 之后、与键位同一批：
 * 它不是首屏必需（CSS 里已有同值的默认），但**早一点到**能避免"打开后字突然
 * 变了一号"的跳动 —— 用户把字号调到 20 之后，刷新页面看到的应当是 20。
 */
void loadTypography()
