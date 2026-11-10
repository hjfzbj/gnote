// 退出登录的**唯一出口**。
//
// 为什么不是各处写一遍 `api.post('/api/auth/logout')`：
// 登出有三件事必须同时发生，漏一件就会出现"看起来退出了、其实没有"：
//   ① 让服务端清掉 Cookie（`POST /api/auth/logout` → 204，见 5.1。它**不**
//      递增 token_version —— 那是改密的语义，登出只影响本设备）；
//   ② 丢掉内存里的一切：偏好缓存、SSE / 轮询订阅、待发队列、草稿镜像 ——
//      单页应用里这些活在模块作用域，不重新加载就会一直留着；
//   ③ 回到登录页，且**不留下历史记录**（否则在公用机器上按一下"后退"
//      又能看到上一个会话的列表页）。
//
// ② 只能靠**整页跳转**（`location.replace`）实现，SPA 路由做不到"丢弃模块状态"。
// 行业口径一致：Vaultwarden / Notion / GitHub 的退出都是整页 reload。
//
// 失败时**不跳转**：Cookie 还在，跳过去也会被路由守卫送回首页，用户会以为
// "点了没反应"。如实报错、让他重试，比假装成功好。

import { api } from '../api/client'

/** 登出并整页跳转到登录页；失败时抛错，由调用方提示。 */
export async function logoutNow(): Promise<void> {
  await api.post('/api/auth/logout')
  window.location.replace('/login')
}
