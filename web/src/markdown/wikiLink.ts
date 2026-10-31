// `[[标题]]` 占位节点 → 真实链接的解析与回填（第六十九轮）。
//
// 渲染是同步的，而"标题 → uid"只有服务端知道（浏览器没有全库标题表）。所以
// 分两步：markdown-it 先产出 `<a class="wiki-link" data-wiki-title="…">`，
// 这里把它们**批量**解析成 `/note/<uid>`。
//
// 【为什么必须批量】分屏预览每 150 ms 重渲染一次，逐条解析会在长文里放大成
// 几十个请求；而且高频路径上的 N+1 是最典型的"平时看不出来、笔记一多就卡"。
//
// 【缓存】标题解析结果按标题缓存 60 s。缓存的是**未命中**（null）也一并存：
// 悬空链接在每次重渲染时都会重新查找的话，等于把"没有这篇"这个结论反复问
// 服务端一遍。笔记新建 / 保存后由 `invalidateWikiTitles()` 清空。

import { api } from '../api/client'

interface Entry {
  uid: string | null
  at: number
}

const CACHE_TTL_MS = 60_000
const cache = new Map<string, Entry>()
/** 正在请求中的标题：避免并发 hydrate 对同一标题重复发请求。 */
const inflight = new Set<string>()

/** 清空缓存（新建 / 保存笔记后调用，使新标题立刻可解析）。 */
export function invalidateWikiTitles(): void {
  cache.clear()
}

function fresh(e: Entry): boolean {
  return Date.now() - e.at < CACHE_TTL_MS
}

/** 把解析结果写回节点。uid 为空 → 悬空链接（不可点 + 虚线 + 原生提示）。 */
function apply(a: HTMLAnchorElement, uid: string | null): void {
  if (uid) {
    a.setAttribute('href', `/note/${encodeURIComponent(uid)}`)
    a.classList.remove('wiki-missing')
    a.removeAttribute('title')
    return
  }
  a.removeAttribute('href')
  a.classList.add('wiki-missing')
  a.setAttribute('title', '这篇笔记还不存在')
}

/**
 * 解析容器内所有 `[[标题]]` 占位节点并回填 href。
 *
 * 失败**不抛**：解析不了就当悬空处理（不可点），正文照常可读 —— 一个解析失败
 * 不该让整段预览变成错误页。
 */
export async function hydrateWikiLinks(root: HTMLElement): Promise<void> {
  const nodes = Array.from(
    root.querySelectorAll<HTMLAnchorElement>('a.wiki-link[data-wiki-title]'),
  )
  if (nodes.length === 0) return

  const need = new Set<string>()
  for (const n of nodes) {
    const t = n.dataset.wikiTitle ?? ''
    if (t === '') continue
    const hit = cache.get(t)
    if (hit && fresh(hit)) {
      apply(n, hit.uid)
      continue
    }
    if (!inflight.has(t)) need.add(t)
  }

  if (need.size > 0) {
    const titles = [...need]
    for (const t of titles) inflight.add(t)
    try {
      const map = await api.post<Record<string, string>>('/api/notes/resolve-titles', { titles })
      const now = Date.now()
      for (const t of titles) cache.set(t, { uid: map?.[t] ?? null, at: now })
    } catch {
      // 网络/服务异常：本次不回填，节点保持"未知"（既不可点也不标虚线）。
      // 下一次重渲染会重试 —— 比在这里抛出去更合适。
    } finally {
      for (const t of titles) inflight.delete(t)
    }
  }

  // 统一回填一次：并行 hydrate（分屏连续输入）时，可能别的调用刚把缓存填好，
  // 这里能立刻用上，不必等下一轮渲染。
  for (const n of nodes) {
    const t = n.dataset.wikiTitle ?? ''
    const hit = cache.get(t)
    if (hit) apply(n, hit.uid)
  }
}
