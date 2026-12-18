// B3：保存入口必须只按 Promise<boolean> 契约返回结果。
//
// 旧实现的 `savingNow = p.finally(...)` 既让保存互斥永不释放，又会在 `saveItem`
// 抛出（典型是冲突弹窗的 UI 回调抛错）时留下未处理的 rejected Promise。
// 现实现用 saveChain 串行化，并在链尾兜住异常；本用例把"回调抛错"这条现实路径
// 钉死：save() 必须 resolve(false)，且不产生 unhandledrejection，后续保存仍可执行。

import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest'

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
let setSaveHandlers: typeof import('../src/sync/save')['setSaveHandlers']
let ConflictError: typeof import('../src/sync/save')['ConflictError']

beforeAll(async () => {
  vi.stubGlobal('localStorage', new MemStorage())
  const mod = await import('../src/sync/save')
  save = mod.save
  setSaveHandlers = mod.setSaveHandlers
  ConflictError = mod.ConflictError
})

afterEach(() => {
  putMock.mockReset()
  setSaveHandlers({ conflict: async () => {}, orphan: () => {} })
})

const item = (uid: string, content: string) => ({
  uid,
  title: '互斥测试',
  content,
  baseVersion: 1,
  baseContent: 'A',
  baseTitle: '互斥测试',
  isNew: false,
})

const conflict = () => new ConflictError({
  uid: 'note-mutex-1',
  title: '互斥测试',
  serverVersion: 2,
  serverTitle: '互斥测试',
  serverContent: '服务端',
  localTitle: '互斥测试',
  localContent: 'A',
})

describe('保存失败契约', () => {
  it('UI 回调抛错时 save 只返回 false，且后续保存不被中断', async () => {
    const rejections: unknown[] = []
    const onRejection = (e: unknown) => { rejections.push(e) }
    process.on('unhandledRejection', onRejection)
    try {
      setSaveHandlers({
        conflict: async () => { throw new Error('冲突弹窗回调失败') },
        orphan: () => {},
      })
      putMock.mockRejectedValueOnce(conflict())

      await expect(save(item('note-mutex-1', 'A'), { manual: true })).resolves.toBe(false)

      // 给 Node 一个检查点：若有落单的 rejected Promise，这里会被捕获。
      await new Promise(r => setTimeout(r, 0))
      expect(rejections).toEqual([])

      // 链没有被异常卡死：下一次保存照常发出并成功。
      putMock.mockResolvedValueOnce({ version: 2 })
      await expect(save(item('note-mutex-1', 'B'), { manual: true })).resolves.toBe(true)
      expect(putMock).toHaveBeenCalledTimes(2)
    } finally {
      process.off('unhandledRejection', onRejection)
    }
  })
})
