// B3：连续保存必须串行，不能两发 PUT 带同一个 baseVersion 并发。
//
// 旧实现只让 flush 等待"最近一次"保存在途 Promise，save(A) 与 save(B) 仍会并发；
// 第一个把服务端 version 推到 N+1，第二个立刻 409，用户独自连续输入却被弹
// 「内容已在其它设备编辑」。本用例用可控的 api.put 把这条时序钉死。

import { beforeAll, describe, expect, it, vi } from 'vitest'

const { putMock } = vi.hoisted(() => ({ putMock: vi.fn() }))

vi.mock('../src/api/client', async () => {
  const actual = await vi.importActual<Record<string, unknown>>('../src/api/client')
  return {
    ...actual,
    api: {
      ...(actual.api as Record<string, unknown>),
      put: (...args: unknown[]) => putMock(...args),
      get: vi.fn(),
    },
  }
})

class MemStorage {
  private m = new Map<string, string>()
  get length(): number { return this.m.size }
  key(i: number): string | null { return [...this.m.keys()][i] ?? null }
  getItem(k: string): string | null { return this.m.has(k) ? this.m.get(k)! : null }
  setItem(k: string, v: string): void { this.m.set(k, v) }
  removeItem(k: string): void { this.m.delete(k) }
  clear(): void { this.m.clear() }
}

let save: typeof import('../src/sync/save')['save']

beforeAll(async () => {
  vi.stubGlobal('localStorage', new MemStorage())
  save = (await import('../src/sync/save')).save
})

const item = (content: string) => ({
  uid: 'note-serialize-1',
  title: '串行保存',
  content,
  baseVersion: 1,
  baseContent: 'A',
  baseTitle: '串行保存',
  isNew: false,
})

describe('保存串行链', () => {
  it('前一发未完成时第二发不发请求；完成后第二发使用推进后的 version', async () => {
    putMock.mockReset()
    let releaseFirst: (v: { version: number }) => void = () => {}
    putMock.mockImplementationOnce(() => new Promise<{ version: number }>(r => { releaseFirst = r }))
    putMock.mockResolvedValueOnce({ version: 3 })

    const p1 = save(item('A'))
    await Promise.resolve()
    // 第一发已在途；此时用户继续输入触发第二发，它必须排队。
    expect(putMock).toHaveBeenCalledTimes(1)
    expect(putMock.mock.calls[0][1]).toMatchObject({ content: 'A', version: 1 })

    const p2 = save(item('B'))
    await Promise.resolve()
    expect(putMock).toHaveBeenCalledTimes(1)

    releaseFirst({ version: 2 })
    await Promise.all([p1, p2])

    expect(putMock).toHaveBeenCalledTimes(2)
    // 关键断言：第二发读到了 advanceBase 推进后的 version=2，而不是旧的 1。
    expect(putMock.mock.calls[1][1]).toMatchObject({ content: 'B', version: 2 })
  })
})
