// 5.17.5 离开页面拦截（三道，均不依赖 Service Worker）。
//
// **注册范围是全局，不是编辑器页**（5.17.5 原文强调）：用户完全可能在
// "编辑 → 断网 → 切到列表页 → 关闭标签"这条路径上丢内容，而列表页没有状态栏。
// beforeunload 的注册条件写死为"outbox 非空"，与当前处于哪个页面无关。
//
// 不引入 Service Worker（14.4）：标签页一旦关闭，探活循环、退避计时、重试全部
// 随之消失，**不存在"关掉页面后台还在悄悄重试"**。恢复的唯一途径是下次打开页面
// 时的草稿恢复。误以为存在后台能力，就会省略掉最关键的本文件。

import * as outbox from './outbox'
import { flushOnHide } from './save'

let installed = false
/** beforeunload 是否已注册（脏时注册、保存后移除）。 */
let beforeUnloadOn = false

/**
 * 在应用根级注册三道拦截。由 App.vue 的 onMounted 调用一次。
 */
export function installLifecycle(): () => void {
  if (installed) return () => {}
  installed = true

  // ① visibilitychange → hidden：最可靠。规范定义的会话结束信号；移动端切后台、
  // 关闭标签、跳转前必触发。
  const onHidden = (): void => {
    if (document.visibilityState !== 'hidden') return
    // 同步写草稿（localStorage 是同步 API，这一步必然完成）。
    for (const it of outbox.items()) outbox.writeDraft(it)
    // 暂缓态下只做第 ① 步：请求注定失败，而 keepalive 配额有限，不要浪费。
    flushOnHide()
    syncUnloadListener()
  }

  // ② pagehide：兜底，覆盖进入 bfcache 与个别不触发 visibilitychange 的路径。
  const onPageHide = (): void => {
    for (const it of outbox.items()) outbox.writeDraft(it)
    flushOnHide()
  }

  // ③ beforeunload：最弱但不可省。**动态注册**：脏时注册、保存成功后移除——
  // 常驻注册会让 Firefox 禁用 bfcache、Chrome 把页面标记为不可缓存。
  const onBeforeUnload = (e: BeforeUnloadEvent): void => {
    if (outbox.size() === 0) return
    // 弹的是浏览器原生对话框，自定义文案会被忽略。它只是"最后一张网"，
    // 绝不能替代状态栏与连接状态条。
    e.preventDefault()
    e.returnValue = ''
  }

  const syncUnloadListener = (): void => {
    const dirty = outbox.size() > 0
    if (dirty && !beforeUnloadOn) {
      window.addEventListener('beforeunload', onBeforeUnload)
      beforeUnloadOn = true
    } else if (!dirty && beforeUnloadOn) {
      window.removeEventListener('beforeunload', onBeforeUnload)
      beforeUnloadOn = false
    }
  }

  document.addEventListener('visibilitychange', onHidden)
  window.addEventListener('pagehide', onPageHide)

  // outbox 变化后同步 beforeunload 的注册态。
  const poll = window.setInterval(syncUnloadListener, 1000)

  return () => {
    document.removeEventListener('visibilitychange', onHidden)
    window.removeEventListener('pagehide', onPageHide)
    window.removeEventListener('beforeunload', onBeforeUnload)
    clearInterval(poll)
    installed = false
  }
}
