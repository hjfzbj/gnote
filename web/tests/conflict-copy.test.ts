// D8：冲突副本的属性补齐顺序与载荷。
//
// 顺序必须是 GET → POST → PUT(metadata) → PUT(tags)；
// GET / POST 失败时副本不存在，不能收口；副本建成后属性失败只标记 partial。

import { describe, expect, it, vi } from 'vitest'
import {
  conflictCopyTitle,
  createCopyFromConflict,
  type ConflictCopyClient,
} from '../src/sync/conflictCopy'
import type { ConflictPayload } from '../src/sync/save'

const payload = (): ConflictPayload => ({
  uid: 'origUID0000000000001',
  title: '原笔记',
  serverVersion: 3,
  serverTitle: '原笔记',
  serverContent: '服务端正文',
  localTitle: '原笔记',
  localContent: '本地未保存正文',
  localMetadata: { icon: '🔥' },
})

function client(overrides: Partial<Record<'get' | 'post' | 'put', unknown>> = {}) {
  const calls: { method: string; path: string; body?: unknown }[] = []
  const c = {
    get: vi.fn(async (path: string) => {
      calls.push({ method: 'get', path })
      return overrides.get ?? {
        uid: 'origUID0000000000001',
        version: 3,
        folderId: 7,
        metadata: { icon: '📄', aliases: ['旧'] },
        tags: [{ id: 3 }, { id: 5 }],
      }
    }),
    post: vi.fn(async (path: string, body?: unknown) => {
      calls.push({ method: 'post', path, body })
      return overrides.post ?? { uid: 'copyUID0000000000002', version: 1 }
    }),
    put: vi.fn(async (path: string, body?: unknown) => {
      calls.push({ method: 'put', path, body })
      if (overrides.put instanceof Error) throw overrides.put
      return {}
    }),
  }
  return { c: c as unknown as ConflictCopyClient, calls }
}

describe('冲突副本创建', () => {
  it('按 GET → POST → PUT → PUT 串行，且标题/正文/属性正确', async () => {
    const { c, calls } = client()
    const p = payload()
    const r = await createCopyFromConflict(p, c)

    expect(r).toEqual({ copyUID: 'copyUID0000000000002', partial: false })
    expect(calls.map(x => x.method)).toEqual(['get', 'post', 'put', 'put'])
    expect(calls[0].path).toBe('/api/notes/origUID0000000000001')

    const post = calls[1].body as Record<string, unknown>
    expect(post.title).toBe(conflictCopyTitle(p))
    expect(post.title).toContain('（冲突副本）')
    expect(post.content).toBe(p.localContent)
    expect(post.folderId).toBe(7)
    expect(post.uid).toBeUndefined()

    const put = calls[2].body as Record<string, unknown>
    expect(put.title).toBe(post.title) // ② 与 ① 逐字一致
    expect(put.content).toBe(p.localContent)
    expect(put.metadata).toEqual({ icon: '🔥' }) // 本地 metadata 优先
    expect(put.version).toBe(1)

    expect(calls[3].path).toBe('/api/notes/copyUID0000000000002/tags')
    expect(calls[3].body).toEqual({ tagIds: [3, 5] })
  })

  it('本地没有 metadata 时回落到服务端当前值；属性失败标记 partial 但标签仍尝试', async () => {
    const { c, calls } = client({ put: new Error('boom') })
    const p = payload()
    delete p.localMetadata
    const r = await createCopyFromConflict(p, c)
    expect(r.partial).toBe(true)
    // 两次 PUT 都尝试了（metadata 失败不能阻断标签）
    expect(calls.filter(x => x.method === 'put')).toHaveLength(2)
    const put = calls[2].body as Record<string, unknown>
    expect(put.metadata).toEqual({ icon: '📄', aliases: ['旧'] })
  })

  it('GET 失败时不创建副本、不调用 POST', async () => {
    const { c, calls } = client({ get: new Error('network') })
    // get 覆盖值不是 resolve 的返回值：直接用 reject 版本
    c.get = vi.fn(async (path: string) => {
      calls.push({ method: 'get', path })
      throw new Error('network')
    })
    await expect(createCopyFromConflict(payload(), c)).rejects.toThrow('network')
    expect(calls.map(x => x.method)).toEqual(['get'])
  })
})
