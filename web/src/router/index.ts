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
//
// 【手动 8 修正】status 查询失败要**区分失败性质**，只有 401 才送登录页：
//
//   · **401**：登录态确实失效 → 去 /login（与 setUnauthorizedHandler 同一出口）。
//   · **网络层失败**（服务未起 / 离线 / 超时）：**放行**。5.17 的离线流程靠
//     本地草稿与 outbox 承接（5.17.3），跳登录页会让"服务没起来"伪装成
//     "需要登录"——用户反复输密码却毫无进展，而真正该看到的编辑器页与
//     "检测到未保存的新笔记，是否创建？"被这道跳转吞掉。各页面自己会展示
//     加载失败（列表页）或草稿恢复提示（编辑器页）。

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
  //
  // 【第 15 章审查补录 · M3.1 第 1 批】4.4.1 三栏布局此前未被 15.4 任何子阶段
  // 认领，故骨架无处落地。自本批起 `/` 由 **AppShell** 承载：
  //
  //   · 中间栏列表**常驻**（不进路由，故切换右侧视图时列表不重建、滚动位置不丢）；
  //   · 右侧是 4.4.1 的**视图容器**，当前取值 = 编辑器 / 空态，第 5 批（M3.7）
  //     的任务 / 看板 / 日历 / 图谱接入同一容器。
  //
  // 列表页原先直接在 `/` 上，改成 shell 的固定子组件后路由结构变化，但
  // `/note/:uid` **对外 URL 不变** —— 直接访问、刷新、书签均不受影响。
  {
    path: '/',
    component: () => import('../components/AppShell.vue'),
    children: [
      { path: '', name: 'home', component: () => import('../views/EmptyView.vue') },
      // 【M3.3】编辑器接管 /note/:uid。M3.2 的 NoteStubView 是占位，自本批起由
      // 4.4.2 的四段结构（标题栏 / 工具栏 / 正文 / 状态栏）承载。
      // 若缺这条，点击卡片会被下面的兜底路由重定向回列表，表现为"点了没反应"。
      {
        path: 'note/:uid',
        name: 'note',
        component: () => import('../views/NoteEditorView.vue'),
      },
      // 【M3.7 第 5 批】五个视图（4.10：任务 / 看板 / 日历 / 图谱 / 热图）与
      // 【M3.8 第 5 批】回收站 + 4.11 其余页面，全部挂在 AppShell 的
      // **右侧视图容器**里（三栏骨架不变，中间栏列表常驻）。放 children 下
      // 而不是各起全屏路由：4.4.1 的容器语义是"同一时刻只承载一个视图"，
      // 且 4.4.4 验收 C① 要求切换时编辑器保持挂载（KeepAlive 在容器上）。
      { path: 'tasks', name: 'tasks', component: () => import('../views/TasksView.vue') },
      { path: 'calendar', name: 'calendar', component: () => import('../views/CalendarView.vue') },
      { path: 'graph', name: 'graph', component: () => import('../views/GraphView.vue') },
      { path: 'trash', name: 'trash', component: () => import('../views/TrashView.vue') },
      { path: 'tags', name: 'tags', component: () => import('../views/TagsView.vue') },
      { path: 'templates', name: 'templates', component: () => import('../views/TemplatesView.vue') },
      { path: 'attachments', name: 'attachments', component: () => import('../views/AttachmentsView.vue') },
      { path: 'transfer', name: 'transfer', component: () => import('../views/TransferView.vue') },
    ],
  },
  //
  // 【第四十九轮】`/print/:uid` —— 「导出 PDF」的落点。
  //
  // **刻意挂在 shell 之外**（不是 `/` 的 child）：这个页面的产物是一份文档，
  // 不是应用界面的一个视图。若挂进去，三栏骨架、侧栏、中间列表都会跟着渲染，
  // 打印时就得靠一层层 `@media print { display: none }` 把它们再藏掉 —— 而这
  // 正是旧实现（对应用界面按 Ctrl+P）出问题的根源：漏藏一处就多打一屏。
  //
  // 它仍然**需要登录**：路由守卫在 `beforeEach` 里统一判定，与本条的位置无关
  // （守卫读的是 `to.path`，不是路由层级）。未登录直接打开会被送去 /login，
  // 登录后按 `redirect` 回到这里。
  {
    path: '/print/:uid',
    name: 'print',
    component: () => import('../views/PrintView.vue'),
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
  let st: AuthStatus
  try {
    st = await api.get<AuthStatus>('/api/auth/status')
    lastStatusError = null
  } catch (e) {
    lastStatusError =
      e instanceof ApiRequestError ? e.message : e instanceof Error ? e.message : String(e)
    //
    // 只有 401 才送登录页。网络层失败（fetch 直接抛 TypeError / AbortError，
    // 没有 HTTP 状态码）一律放行——理由见文件头【手动 8 修正】。
    //
    if (e instanceof ApiRequestError && e.status === 401) {
      return { path: '/login', query: { reason: 'unauthorized' } }
    }
    // 离线/服务未起：让用户进到他想去的页面。编辑器页会据此走
    // checkOrphanDraft（5.13 / 5.17.3）给出草稿恢复入口。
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
