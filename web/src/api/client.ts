// 13 章：`web/src/api/client.ts` 是**唯一**的 API 出入口。
//
// 统一处理的三件事（13 章表格最后一行，M3.1 落地前两项，409 的 UI 分派在 M3.3
// 随 VersionDiffView 一起接上）：
//   · 401 → 清状态跳登录；
//   · 503 DB_BUSY → 自动重试 2 次后提示（8.1：写锁由后台任务持有，短暂等待即可）；
//   · **错误码到 UI 的映射只此一处**，页面组件不得各自 switch 错误码。
//
// 为什么必须有这一层：3.2 有 21 个错误码，若每个页面各自 switch，漏一个码就是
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
  if (opts.body !== undefined) {
    headers['Content-Type'] = 'application/json'
  }

  let lastErr: ApiRequestError | null = null
  const attempts = opts.noRetry ? 1 : RETRY_DELAYS_MS.length + 1

  for (let i = 0; i < attempts; i++) {
    const res = await fetch(path, {
      method,
      headers,
      credentials: 'same-origin', // Cookie 鉴权（5.1.1）
      body: opts.body === undefined ? undefined : JSON.stringify(opts.body),
      signal: opts.signal,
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
      await sleep(RETRY_DELAYS_MS[i])
      continue
    }
    throw lastErr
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
