// 13 章：`web/src/api/client.ts` 是**唯一**的 API 出入口。
//
// 统一处理的三件事（13 章表格最后一行，M3.1 落地前两项，409 的 UI 分派在 M3.3
// 随 VersionDiffView 一起接上）：
//   · 401 → 清状态跳登录；
//   · 503 DB_BUSY → 自动重试 2 次后提示（8.1：写锁由后台任务持有，短暂等待即可）；
//   · **错误码到 UI 的映射只此一处**，页面组件不得各自 switch 错误码。
//
// 为什么必须有这一层：3.2 有 22 个错误码，若每个页面各自 switch，漏一个码就是
// "该码永远显示为未知错误"，而 3.2 的验收要求每个码都要有对应用例触发——分散
// switch 让"漏实现"无法被发现。
//
// **CSRF 头（5.1.1）**：所有非 GET/HEAD 请求必须带 `X-Notes-Client: 1`，
// 缺失时后端返回 403 FORBIDDEN。放在这里统一加，而不是每个调用点自己加——
// 漏一个就是"某个写操作在跨站场景下被静默拒绝"。

import { ErrorCode, type ApiResponse, type ApiError } from '@shared/types'

/** 服务端返回的业务错误。message 直接来自后端，可直接展示给用户。 */
export class ApiRequestError extends Error {
  readonly code: string
  readonly status: number
  /** 3.1：409 VERSION_CONFLICT 时携带服务端最新内容。 */
  readonly server?: ApiResponse<never>['data']
  /** 429 时由 Retry-After 解析出的秒数（无该头时为 null）。 */
  readonly retryAfter: number | null

  constructor(
    code: string,
    message: string,
    status: number,
    server?: unknown,
    retryAfter: number | null = null,
  ) {
    super(message)
    this.name = 'ApiRequestError'
    this.code = code
    this.status = status
    this.server = server as ApiResponse<never>['data']
    this.retryAfter = retryAfter
  }

  /** 是否可重试：503 DB_BUSY 才自动重试（8.1）。 */
  get retriable(): boolean {
    return this.code === ErrorCode.DB_BUSY
  }
}

/** 请求选项。 */
interface RequestOptions {
  method?: string
  body?: unknown
  /** 额外请求头。 */
  headers?: Record<string, string>
  /**
   * 是否禁用 503 DB_BUSY 的自动重试。
   *
   * 默认 false（即重试）。非幂等的写操作**不应**关掉它：DB_BUSY 是"后台任务
   * 持写锁"，重试是 8.1 明确要求的处理；真正需要关掉的是调用方自己已经做了
   * 重试逻辑的场景。
   */
  noRetry?: boolean
  signal?: AbortSignal
  /**
   * 自设超时（毫秒），默认 `REQUEST_TIMEOUT_MS`。
   *
   * 【第五十九轮】此前这个能力只是一组**从未被调用**的常量与类型：`request()`
   * 只透传 `opts.signal`，而全仓没有任何调用点传 signal（AbortController 只出现
   * 在预览与 stub 页）。后果是**请求可以无限挂起**：保存状态永远停在 `saving`、
   * 编辑器里的 `savingInFlight` 永远占着、后续每次自动保存都在排队等它，
   * 而防抖期间与在途期间都还没写草稿（草稿只在入队时写）—— 那个坏窗口没有上限。
   *
   * 超时属 5.17.1 的**歧义失败**（请求可能已到达服务端），因此不能当失败直接
   * 丢弃：保存链路会把它归为离线并走探活 + GET 三方比较，重复提交由版本号
   * 兜住，不会写出重复内容。
   */
  timeoutMs?: number
  /**
   * 是否返回**完整**响应体 `{ data, cursor }` 而不剥 data（列表类请求必需）。
   * 详见 request 的说明。
   */
  full?: boolean
}

/** 401 的处理钩子。由 router 注入（避免 api 层直接依赖 router 造成循环引用）。 */
let onUnauthorized: (() => void) | null = null

/** 注册 401 处理器（由 router/index.ts 在初始化时调用）。 */
export function setUnauthorizedHandler(fn: () => void): void {
  onUnauthorized = fn
}

/** 5.1.1：CSRF 自定义头。跨站表单/AJAX 无法设置自定义头（会被 CORS 预检拦截）。 */
const CSRF_HEADER = 'X-Notes-Client'

const RETRY_DELAYS_MS = [400, 1200]

function sleep(ms: number): Promise<void> {
  return new Promise((r) => setTimeout(r, ms))
}

/** 解析 Retry-After：既支持秒数也支持 HTTP 日期（RFC 7231 两种都合法）。 */
function parseRetryAfter(v: string | null): number | null {
  if (!v) return null
  const n = Number(v)
  if (Number.isFinite(n) && n >= 0) return Math.ceil(n)
  const t = Date.parse(v)
  if (Number.isNaN(t)) return null
  return Math.max(0, Math.ceil((t - Date.now()) / 1000))
}

/**
 * 发一个 API 请求。
 *
 * 非 2xx 一律抛 ApiRequestError —— **不返回 null、不返回 undefined**。
 * 返回空值会让调用方写出 `if (!res) return` 这种把失败当成功的分支，
 * 是"虚假通过"最常见的来源。
 *
 * 【审查修正 M3.2-R18】`full: true` 时**不剥 `data`**，原样返回 `{ data, cursor }`。
 *
 * 为什么需要它：3.3 的列表形态是 `{ data: T[], cursor }`，`cursor` 是 `data` 的
 * **兄弟字段**。默认路径返回 `json.data` 会把 cursor 一起丢掉，前端拿不到下一页游标
 * —— 于是"只能加载第一页"，而且不报错。列表类请求必须走 `full`。
 */
export async function request<T>(path: string, opts: RequestOptions = {}): Promise<T> {
  const method = (opts.method ?? 'GET').toUpperCase()
  const headers: Record<string, string> = { ...opts.headers }

  // GET/HEAD 不需要 CSRF 头（5.1.1 明文只约束非 GET/HEAD）。
  if (method !== 'GET' && method !== 'HEAD') {
    headers[CSRF_HEADER] = '1'
  }
  if (opts.body !== undefined && !(typeof FormData !== 'undefined' && opts.body instanceof FormData)) {
    headers['Content-Type'] = 'application/json'
  }

  let lastErr: ApiRequestError | null = null
  const attempts = opts.noRetry ? 1 : RETRY_DELAYS_MS.length + 1

  // FormData（5.11 导入上传）必须让浏览器自己写 `multipart/form-data` 与
  // boundary：手写 Content-Type 会丢掉 boundary，后端 `MultipartForm()`
  // 直接报"请求必须是 multipart/form-data"。故 FormData 分支不 stringify、
  // 不设 Content-Type —— 判定放在这里（唯一出入口），调用点零负担。
  const isForm = typeof FormData !== 'undefined' && opts.body instanceof FormData

  for (let i = 0; i < attempts; i++) {
    /*
     * 每次尝试各自一个控制器 + 计时器（5.17.1 的自设超时，第五十九轮起真正生效）。
     *
     * 用 `AbortController` 而不是 `AbortSignal.timeout`：后者要 Chrome 103+，
     * 而本项目构建目标是 es2021、仍要照顾 Chrome 91 一类旧内核（第 56 轮 CSP 的
     * wasm 降级就是按这条线定的）。手工计时器在所有目标内核上行为一致。
     *
     * 计时器要覆盖**整个尝试**（含读 body）：只包住 fetch 的话，"响应头已到、
     * body 永远读不完"的代理会照样把保存卡死在 saving。
     */
    const ctl = new AbortController()
    const timeoutMs = opts.timeoutMs ?? REQUEST_TIMEOUT_MS
    let timedOut = false
    const timer = setTimeout(() => {
      timedOut = true
      ctl.abort()
    }, timeoutMs)
    const relay = (): void => ctl.abort()
    if (opts.signal) {
      if (opts.signal.aborted) ctl.abort()
      else opts.signal.addEventListener('abort', relay, { once: true })
    }
    try {
      const res = await fetch(path, {
        method,
        headers,
        credentials: 'same-origin', // Cookie 鉴权（5.1.1）
        body:
          opts.body === undefined ? undefined : isForm ? (opts.body as FormData) : JSON.stringify(opts.body),
        signal: ctl.signal,
      })

      if (res.ok) {
        const text = await res.text()
        if (!text) return undefined as T
        const json = JSON.parse(text) as ApiResponse<T> | ApiError
        if ('error' in json && json.error) {
          // 2xx 却带 error 字段：后端契约异常，按错误处理而不是静默返回 data。
          throw new ApiRequestError(json.error.code, json.error.message, res.status)
        }
        if (opts.full) return json as T
        return (json as ApiResponse<T>).data as T
      }

      let payload: ApiError['error'] | null = null
      let server: unknown
      try {
        const body = (await res.json()) as ApiError & { server?: unknown }
        payload = body.error ?? null
        server = body.server
      } catch {
        // 非 JSON 响应（如代理返回 HTML 错误页）：保留 payload 为 null。
      }

      const code = payload?.code ?? ErrorCode.INTERNAL
      const message = payload?.message ?? `请求失败（HTTP ${res.status}）`
      const retryAfter = parseRetryAfter(res.headers.get('Retry-After'))
      lastErr = new ApiRequestError(code, message, res.status, server, retryAfter)

      if (res.status === 401) {
        // 401 不重试：要么是没登录，要么是 token_version 已失效（改密后所有设备
        // 下线），重试只会再拿一次 401。
        onUnauthorized?.()
        throw lastErr
      }

      // 503 DB_BUSY 是唯一自动重试的码（8.1）。DATABASE_CORRUPT 同为 503 但
      // **绝不能重试**——5.12.3 要求"绝不在损坏库上重试写入"。
      if (lastErr.retriable && i < attempts - 1) {
        // 本次尝试已结束，计时器先停掉，别让它在退避睡眠里空转。
        clearTimeout(timer)
        await sleep(RETRY_DELAYS_MS[i])
        continue
      }
      throw lastErr
    } catch (e) {
      /*
       * 自己超时导致的 AbortError 归一成 NetworkError（5.17.1 表格第 2 行），
       * 让所有调用方只需处理一种形状。**调用方主动取消**的 AbortError 原样
       * 抛出：那是调用者的决定，不该被改写成"网络超时"。
       */
      if (timedOut) throw new NetworkError('timeout', `请求超时（${timeoutMs} ms）`)
      throw e
    } finally {
      clearTimeout(timer)
      opts.signal?.removeEventListener('abort', relay)
    }
  }

  throw lastErr ?? new ApiRequestError(ErrorCode.INTERNAL, '请求失败', 0)
}

/** 便捷方法。 */
export const api = {
  get: <T>(path: string, opts?: RequestOptions) => request<T>(path, { ...opts, method: 'GET' }),
  post: <T>(path: string, body?: unknown, opts?: RequestOptions) =>
    request<T>(path, { ...opts, method: 'POST', body }),
  put: <T>(path: string, body?: unknown, opts?: RequestOptions) =>
    request<T>(path, { ...opts, method: 'PUT', body }),
  del: <T>(path: string, opts?: RequestOptions) => request<T>(path, { ...opts, method: 'DELETE' }),
  /**
   * 列表专用（3.3）：返回**完整** `{ data, cursor }`，不剥 data。
   *
   * 用 `api.get` 拿列表会丢 cursor（见 request 的注释），表现为"只加载第一页"
   * 且无任何报错。
   */
  getList: <T>(path: string, opts?: RequestOptions) =>
    request<ApiResponse<T>>(path, { ...opts, method: 'GET', full: true }),
}

// ───────────────────────────────────────────────────────────────────────────
// 5.17.1 网络层失败分类
//
// 网络层失败**没有 HTTP 状态码**（fetch 直接抛异常），必须由 api 层统一判定，
// 组件不得自行判断。判据写死在此处，理由同文件头：分散判断会让"漏一种形态"
// 无法被发现。
//
// 关键约束（5.17.1）：`navigator.onLine` **只作加速信号**，不得单独作为离线
// 判据。真正的离线判定依据是"写请求的实际结果"，解除依据是 `GET /api/ping`。
// ───────────────────────────────────────────────────────────────────────────

/** 网络层失败（无 HTTP 状态码）。5.17.1 的 "fetch TypeError" / "AbortError"。 */
export class NetworkError extends Error {
  readonly kind: 'unreachable' | 'timeout'
  constructor(kind: 'unreachable' | 'timeout', message: string) {
    super(message)
    this.name = 'NetworkError'
    this.kind = kind
  }
}

/** 自设超时（毫秒）。超时属**歧义失败**——请求可能已到达服务端。 */
export const REQUEST_TIMEOUT_MS = 15000

/**
 * 把 fetch 抛出的异常归一为 NetworkError。
 *
 * `AbortError` 单独识别：它既可能是调用方主动 cancel，也可能是自设超时触发。
 * 只有后者才属于网络层失败（5.17.1 表格第 2 行）。
 */
export function classifyFetchError(e: unknown): NetworkError | null {
  if (e instanceof NetworkError) return e
  if (e instanceof DOMException && e.name === 'AbortError') {
    return new NetworkError('timeout', '请求超时')
  }
  if (e instanceof TypeError) {
    // "Failed to fetch" / "NetworkError when attempting to fetch resource"
    return new NetworkError('unreachable', e.message || '网络不可达')
  }
  return null
}

/**
 * 5.17.1：往 fetch 的 init 里注入超时信号与 keepalive。
 *
 * keepalive 用于 5.17.5 的"最后一次 flush"——它让浏览器在页面终止后代为把请求
 * 发完。**不能用 sendBeacon**：它无法携带自定义头，而所有非 GET 请求必须带
 * `X-Notes-Client: 1`（5.1 CSRF 双保险之一），且它读不到响应、无法判定成败。
 */
export interface SendOptions extends RequestOptions {
  /** 5.17.5：页面终止时的最后一次 flush。载荷上限 64 KiB，见 flushOnHide。 */
  keepalive?: boolean
  /** 超时毫秒数，默认 REQUEST_TIMEOUT_MS。 */
  timeoutMs?: number
}

// ───────────────────────────────────────────────────────────────────────────
// 【第四十五轮】文件下载（`GET /api/export` 的 ZIP）
//
// 这里必须走 `fetch → Blob → <a download="blob:…">`，**不能**把
// `<a href="/api/export?…">` 交给浏览器去下载。不是洁癖，是用户实测报上来的
// 三个症状，一条比一条难解释：
//
//   ① **下载被第三方下载器抢走**。`href` 是 http(s) 的可见 URL，迅雷 / IDM 这类
//      下载器按"链接"嗅探它，于是浏览器那条与下载器那条**同时**启动；
//      下载器不带 Cookie（我们的鉴权全在 Cookie 上）就报"无法从网站上提取文件"，
//      而浏览器那条被抢走连接后标红 —— 用户看到的就是"提示下载不下来"。
//   ② **文件名变成 `export.txt`**。`/api/export` 没有扩展名，下载器/浏览器在
//      拿不到 `Content-Disposition` 时会拿 URL 末段当名字、按未知类型补 `.txt`。
//      服务端**其实**发的是 `notes-export-YYYYMMDD.zip`（见 exportHandler），
//      被抢走的那条根本读不到这个头。
//   ③ **失败路径只能标红**。`<a download>` 拿不到响应体，服务端返回
//      400/404 的 `{"error":{…}}` 时用户只看到"下载失败"，看不到"所选范围内没有
//      可导出的笔记"。
//
// `blob:` 前缀不在下载器的嗅探范围里（它们只处理 http/https），文件名由
// `a.download` 明确给出，失败时能读到 JSON 并原样展示 message —— 三个症状
// 同时消失。
//
// **内存代价**：整个 ZIP 会先在浏览器里落成一个 Blob（上限 10,000 篇）。
// 这是刻意接受的：Chrome / Edge 的 Blob 超过内存阈值会自动落到磁盘缓存，
// 而 `<a href>` 那条路换来的"流式"在用户机器上是**下载不下来**。
// 用可靠性换一点内存，方向正确。
// ───────────────────────────────────────────────────────────────────────────

/**
 * 从 `Content-Disposition` 里取文件名。
 *
 * 两种写法都要认（服务端两种都发，见 `internal/util/disposition.go`）：
 *   · `filename*=UTF-8''%E7%AC%94%E8%AE%B0.zip` —— 支持非 ASCII，优先；
 *   · `filename="notes-export-20261026.zip"`    —— 只认 ASCII 的旧客户端回退。
 */
export function filenameFromDisposition(cd: string | null): string | null {
  if (!cd) return null
  const utf8 = /filename\*=UTF-8''([^;]+)/i.exec(cd)
  if (utf8 && utf8[1]) {
    try {
      return decodeURIComponent(utf8[1].trim())
    } catch {
      /* 非法百分号编码：退到下面的 filename= */
    }
  }
  const plain = /filename="?([^";]+)"?/i.exec(cd)
  return plain && plain[1] ? plain[1].trim() : null
}

/**
 * 下载一个二进制响应并落盘。
 *
 * 非 2xx 抛 `ApiRequestError`（与 `request` 同一套错误对象，调用方只需
 * `e.message`），401 走同一个 `onUnauthorized` 钩子。
 *
 * @param path 同源路径，如 `/api/export?scope=all&mode=archive`
 * @param fallbackName 服务端没给文件名时的兜底名（必须带扩展名）
 */
export async function downloadFile(path: string, fallbackName: string): Promise<void> {
  const res = await fetch(path, { credentials: 'same-origin', method: 'GET' })

  if (!res.ok) {    let payload: ApiError['error'] | null = null
    try {
      const body = (await res.json()) as ApiError
      payload = body.error ?? null
    } catch {
      /* 非 JSON（代理错误页）：保留 payload 为 null */
    }
    const err = new ApiRequestError(
      payload?.code ?? ErrorCode.INTERNAL,
      payload?.message ?? `下载失败（HTTP ${res.status}）`,
      res.status,
    )
    if (res.status === 401) onUnauthorized?.()
    throw err
  }

  const blob = await res.blob()
  if (blob.size === 0) {
    /*
     * 空 body 有两种来源，必须分开说，否则用户只能看到"下载失败"四个字：
     *   ① 服务端真的发了空包（正常不会）；
     *   ② **请求在系统网络层被下载器拦掉了**。迅雷的"高级集成"会按精确路径
     *      拦截 `GET /api/export`，直接回 `204` 并把 `statusText` 写成
     *      `Intercepted by the Xunlei Advanced Integration` —— 服务端日志里
     *      那次请求却是 200 + 一个完整 ZIP。`statusText` 是唯一能说明缘由的
     *      线索，原样带出来，用户一看就知道该去关谁。
     */
    const why =
      res.status === 204
        ? `服务器返回 204（${res.statusText || 'No Content'}），请求多半被浏览器扩展或下载器（如迅雷）拦截了；请把本站加入信任或暂停拦截后重试`
        : '服务端返回了空文件'
    throw new ApiRequestError(ErrorCode.INTERNAL, why, res.status)
  }

  const name = filenameFromDisposition(res.headers.get('Content-Disposition')) ?? fallbackName
  /*
   * P8：大文件提示。
   *
   * `fetch → Blob` 必须先把整个响应收进内存才能触发保存，导出包含 500 MB 资源时
   * 浏览器会在一段时间里"看起来卡住"。这里在开始落盘时给出可解释的反馈，
   * 用户不会误以为页面挂了而反复点击。
   * 动态 import：API 层不静态依赖 UI 层，避免循环引用与首屏包体增加。
   */
  const LARGE_DOWNLOAD_BYTES = 50 * 1024 * 1024
  if (blob.size >= LARGE_DOWNLOAD_BYTES) {
    void import('../ui/toast').then(({ pushToast }) => {
      pushToast(
        `文件较大（${Math.round(blob.size / 1024 / 1024)} MB），已接收完成，正在保存；浏览器短暂卡顿属正常现象`,
        'info',
      )
    })
  }
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = name
  a.rel = 'noopener'
  document.body.appendChild(a)
  a.click()
  a.remove()
  // 立刻 revoke 在部分浏览器会取消尚未开始的下载；给足时间让下载开始。
  window.setTimeout(() => URL.revokeObjectURL(url), 60_000)
}

/**
 * `GET /api/export` 的兜底文件名，与后端命名同源：
 * `notes-export-<用户时区的 YYYYMMDD>.zip`。
 *
 * 服务端**一定**会发 `Content-Disposition`（见 `exportHandler.go`），这个函数
 * 只是"头丢了也不至于存成 `export.txt`"的保险 —— 那个名字正是本轮要消灭的症状。
 */
export function exportZipFallbackName(): string {
  const d = new Date()
  const p = (n: number) => String(n).padStart(2, '0')
  return `notes-export-${d.getFullYear()}${p(d.getMonth() + 1)}${p(d.getDate())}.zip`
}
