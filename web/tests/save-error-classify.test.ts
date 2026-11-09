// 第 28 轮：保存失败的**分类**必须准确。
//
// 原实现把「除 401/409/429 之外的所有 4xx」一律当成 note_gone。于是正文超过
// 服务端 8 MiB 上界（或请求体格式错误）返回的 400，会被贴成「笔记已在别处删除」，
// 状态条引导用户「另存为副本」—— 内容没丢，但诊断方向完全错误，而另存副本还会
// 丢掉原笔记的版本历史 / 标签 / 文件夹关联。这里把真 note_gone 与请求被拒绝分开钉死。

import { beforeAll, describe, expect, it, vi } from 'vitest'
import { ApiRequestError } from '../src/api/client'
import { ErrorCode } from '@shared/types'

class MemStorage {
  private m = new Map<string, string>()
  get length(): number { return this.m.size }
  key(i: number): string | null { return [...this.m.keys()][i] ?? null }
  getItem(k: string): string | null { return this.m.has(k) ? this.m.get(k)! : null }
  setItem(k: string, v: string): void { this.m.set(k, v) }
  removeItem(k: string): void { this.m.delete(k) }
  clear(): void { this.m.clear() }
}

let isTerminalClientError: typeof import('../src/sync/save')['isTerminalClientError']
let reasonOf: typeof import('../src/sync/save')['reasonOf']

beforeAll(async () => {
  vi.stubGlobal('localStorage', new MemStorage())
  const mod = await import('../src/sync/save')
  isTerminalClientError = mod.isTerminalClientError
  reasonOf = mod.reasonOf
})

const e = (status: number, code: string, message: string) =>
  new ApiRequestError(code, message, status)

describe('4xx 不再一律等于「笔记已删除」', () => {
  it('400 请求体格式错误 / 正文过大 ⇒ 不是 note_gone，且归 request_rejected', () => {
    const err = e(400, ErrorCode.INVALID_ARGUMENT, '请求体格式错误')
    expect(isTerminalClientError(err)).toBe(false)
    expect(reasonOf(err)).toBe('request_rejected')
  })

  it('400 version < 1 ⇒ 不是 note_gone', () => {
    const err = e(400, ErrorCode.INVALID_ARGUMENT, 'version 必须大于等于 1')
    expect(isTerminalClientError(err)).toBe(false)
    expect(reasonOf(err)).toBe('request_rejected')
  })

  it('400 笔记在回收站 ⇒ 仍是 note_gone（原第 60 轮场景不能回退）', () => {
    const err = e(400, ErrorCode.INVALID_ARGUMENT, '笔记在回收站中，请先恢复再编辑')
    expect(isTerminalClientError(err)).toBe(true)
  })

  it('404 / 410 ⇒ note_gone', () => {
    expect(isTerminalClientError(e(404, ErrorCode.NOT_FOUND, '笔记不存在'))).toBe(true)
    expect(isTerminalClientError(e(410, ErrorCode.NOT_FOUND, '已彻底删除'))).toBe(true)
  })

  it('403 CSRF 失败不是 note_gone', () => {
    const err = e(403, ErrorCode.FORBIDDEN, 'CSRF 校验失败')
    expect(isTerminalClientError(err)).toBe(false)
    expect(reasonOf(err)).toBe('request_rejected')
  })
})

describe('既有失败分类保持不动', () => {
  it('401 → auth_expired', () => {
    const err = e(401, ErrorCode.UNAUTHENTICATED, '未认证')
    expect(isTerminalClientError(err)).toBe(false)
    expect(reasonOf(err)).toBe('auth_expired')
  })
  it('409 → 不当 terminal（交给 resolveAndPut 三方比较），仍是 offline', () => {
    const err = e(409, ErrorCode.VERSION_CONFLICT, '笔记已在其他设备被修改')
    expect(isTerminalClientError(err)).toBe(false)
    expect(reasonOf(err)).toBe('offline')
  })
  it('429 / 503 分别归 server_busy / db_busy', () => {
    expect(reasonOf(e(429, ErrorCode.RATE_LIMITED, '太频繁'))).toBe('server_busy')
    expect(reasonOf(e(503, ErrorCode.DB_BUSY, '忙'))).toBe('db_busy')
    expect(reasonOf(e(503, ErrorCode.INTERNAL, '忙'))).toBe('server_busy')
  })
  it('507 / DISK_FULL → disk_full', () => {
    expect(reasonOf(e(507, ErrorCode.DISK_FULL, '磁盘满'))).toBe('disk_full')
  })
  it('网络异常 → offline', () => {
    expect(reasonOf(new TypeError('fetch failed'))).toBe('offline')
    expect(isTerminalClientError(new TypeError('fetch failed'))).toBe(false)
  })
})
