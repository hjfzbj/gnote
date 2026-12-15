// P8：整包下载保持 fetch → Blob → <a download> 链路，大文件给出提示，
// 并确保 Blob URL 在下载触发后被回收；204 拦截提示必须原样保留。

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

const { pushToast } = vi.hoisted(() => ({ pushToast: vi.fn() }))

vi.mock('../src/ui/toast', () => ({ pushToast }))

import { downloadFile } from '../src/api/client'

function response(blob: { size: number }, init: Partial<Response> = {}) {
  return {
    ok: true,
    status: 200,
    statusText: 'OK',
    headers: { get: () => 'attachment; filename="export.zip"' },
    blob: async () => blob,
    json: async () => ({}),
    ...init,
  } as unknown as Response
}

describe('整包下载', () => {
  let click: ReturnType<typeof vi.fn>

  beforeEach(() => {
    vi.useFakeTimers()
    pushToast.mockReset()
    click = vi.fn()
    const anchor = {
      href: '', download: '', rel: '',
      click,
      remove: vi.fn(),
    }
    vi.stubGlobal('document', {
      createElement: () => anchor,
      body: { appendChild: vi.fn() },
    })
    vi.stubGlobal('window', { setTimeout: (fn: () => void, ms: number) => setTimeout(fn, ms) })
    Object.defineProperty(URL, 'createObjectURL', {
      value: vi.fn(() => 'blob:download'),
      configurable: true,
    })
    Object.defineProperty(URL, 'revokeObjectURL', {
      value: vi.fn(),
      configurable: true,
    })
  })

  afterEach(() => {
    vi.useRealTimers()
    vi.unstubAllGlobals()
  })

  it('小文件不提示；60 秒后 revoke Blob URL', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => response({ size: 1024 })))
    await downloadFile('/api/export?scope=all', 'fallback.zip')
    expect(click).toHaveBeenCalledTimes(1)
    expect(URL.createObjectURL).toHaveBeenCalledTimes(1)
    expect(pushToast).not.toHaveBeenCalled()
    expect(URL.revokeObjectURL).not.toHaveBeenCalled()

    await vi.advanceTimersByTimeAsync(60_000)
    expect(URL.revokeObjectURL).toHaveBeenCalledWith('blob:download')
  })

  it('大文件提示一次，且仍保留 Blob 下载链路', async () => {
    vi.useRealTimers()
    vi.stubGlobal('fetch', vi.fn(async () => response({ size: 60 * 1024 * 1024 })))
    await downloadFile('/api/export?scope=all', 'fallback.zip')
    await vi.waitFor(() => {
      expect(pushToast).toHaveBeenCalledWith(expect.stringContaining('文件较大'), 'info')
    })
    expect(click).toHaveBeenCalledTimes(1)
    expect(URL.createObjectURL).toHaveBeenCalledWith(expect.objectContaining({ size: 60 * 1024 * 1024 }))
  })

  it('204 空 body 仍给出下载器拦截提示', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => response(
      { size: 0 },
      { status: 204, statusText: 'Intercepted by the Xunlei Advanced Integration' },
    )))
    await expect(downloadFile('/api/export', 'fallback.zip')).rejects.toThrow(/迅雷/)
  })
})
