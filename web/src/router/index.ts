// 5.1「前端路由守卫」：Vue Router + beforeEach。
//
// 守卫是本批唯一的**鉴权边界**，三条规则（按序判定，顺序不可换）：
//
//   1. 库中无 password_hash（needsSetup=true）→ 强制去 /setup。
//      判定在**最前面**：此时 /login 根本不该出现（POST /api/auth/login 会失败），
//      先判 authenticated 会把用户送去 /login 再弹"密码错误"，而真正该做的是设密码。
//   2. 已认证却访问 /login 或 /setup → 回首页。
//      setup 端点设置成功后**永久关闭**（5.1），登录态下留在 /setup 再提交必是 403。
//   3. 未认证 → 去 /login。
//
// **为什么状态取 GET /api/auth/status 而不是读 Cookie**：httpOnly Cookie
// 前端读不到（5.1.1 的设定就是为了防 XSS 窃取），只能问服务端。且 status 同时
// 给出 needsSetup，一次请求拿全两个判定所需的信息。
//
// **status 每次导航都查，不缓存**：改密会递增 token_version 让**所有设备**下线
// （5.1），缓存会让已下线的客户端在缓存期内仍显示"已登录"，直到某个写操作 401
// 才暴露——那时用户可能已经写了一段内容。一次 GET 的代价远小于这个风险。

import { createRouter, createWebHistory, type RouteRecordRaw } from 'vue-router'
import { api, ApiRequestError, setUnauthorizedHandler } from '../api/client'
import { ErrorCode, type AuthStatus } from '@shared/types'

const routes: RouteRecordRaw[] = [
  { path: '/setup', name: 'setup', component: () => import('../views/SetupView.vue') },
  { path: '/login', name: 'login', component: () => import('../views/LoginView.vue') },
  {
    path: '/change-password',
    name: 'change-password',
    // 修改密码**必须已登录**（5.1：需要校验旧密码），故归入需认证区。
    component: () => import('../views/ChangePasswordView.vue'),
  },
  // 【M3.2】列表接管首页。M3.1 的 HomeView 是骨架占位，自本批起由真实列表承载。
  { path: '/', name: 'home', component: () => import('../views/NoteListView.vue') },
  // 【M3.2】笔记详情路由先挂占位（编辑器属第 3 批 M3.3）。
  // 若缺这条，点击卡片会被下面的兜底路由重定向回列表，表现为"点了没反应"。
  {
    path: '/note/:uid',
    name: 'note',
    component: () => import('../views/NoteStubView.vue'),
  },
  // 11.1 SPA 回退：后端已把未知路径回退到 index.html，但前端仍需一条兜底路由，
  // 否则直接访问 /note/<uid>（后续批次）会白屏且控制台无报错。
  { path: '/:pathMatch(.*)*', redirect: '/' },
]

export const router = createRouter({
  history: createWebHistory(),
  routes,
})

/** 无需认证即可访问的路径（守卫白名单）。 */
const PUBLIC_PATHS = new Set(['/setup', '/login'])

/** 认证状态查询失败（如服务未启动）时的处理：不跳转，交给页面显示错误。 */
let lastStatusError: string | null = null

export function getLastStatusError(): string | null {
  return lastStatusError
}

router.beforeEach(async (to) => {
  // status 自身失败（网络断开 / 服务未起）时**不放行也不跳转**：
  // 跳 /login 会让"服务没起来"伪装成"需要登录"，用户反复输密码却毫无进展。
  let st: AuthStatus
  try {
    st = await api.get<AuthStatus>('/api/auth/status')
    lastStatusError = null
  } catch (e) {
    lastStatusError =
      e instanceof ApiRequestError ? e.message : e instanceof Error ? e.message : String(e)
    // 首次进入时仍需要落到某个页面以显示错误，放 /login（它自身会展示该错误）。
    if (to.path !== '/login' && to.path !== '/setup') {
      return { path: '/login', query: { err: 'status' } }
    }
    return true
  }

  // 规则 1：首次设置模式优先。
  if (st.needsSetup) {
    return to.path === '/setup' ? true : { path: '/setup' }
  }

  // 规则 2：已登录不再停留在鉴权页。
  if (st.authenticated && (to.path === '/login' || to.path === '/setup')) {
    return { path: '/' }
  }

  // 规则 3：未认证。
  if (!st.authenticated && !PUBLIC_PATHS.has(to.path)) {
    return { path: '/login', query: to.path === '/' ? {} : { redirect: to.fullPath } }
  }

  return true
})

// 401 的统一出口（13 章：错误码到 UI 的映射只此一处）。
//
// 这里只做"离开当前页去登录"，**不在这里弹提示**——提示由触发请求的具体页面
// 负责（不同操作的失败文案不同）。
setUnauthorizedHandler(() => {
  if (router.currentRoute.value.path !== '/login') {
    void router.push({ path: '/login', query: { reason: 'unauthorized' } })
  }
})

/** 供页面判断是否为"状态查询失败"导致的跳转（用于展示更有用的文案）。 */
export const STATUS_ERROR_CODE = ErrorCode.INTERNAL
