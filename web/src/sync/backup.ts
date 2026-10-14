// 5.17.4 / 4.12：兜底失效时的两个备份出口 —— 【复制正文】与【下载 .md】。
//
// 为什么单独成模块：这两个按钮会出现在**两个互不知情的位置** —— 4.4.2.4 的
// 编辑器状态栏（`error` 态）与 4.12 的顶部连接状态条（`reason='quota'`）。
// 而正文只存在于编辑器里，连接条拿不到它。若两端各写一份取内容的逻辑，
// 必然出现"连接条点了复制却复制到别的东西"。
//
// 故此处做一个**提供方注册**：编辑器挂载时登记取当前正文的函数，两个按钮
// 都从这里取。编辑器卸载时注销，避免指向已销毁组件。

export interface BackupPayload {
  title: string
  content: string
}

let provider: (() => BackupPayload | null) | null = null

/** 登记正文提供方，返回注销函数。 */
export function setBackupProvider(fn: () => BackupPayload | null): () => void {
  provider = fn
  return () => {
    if (provider === fn) provider = null
  }
}

export function backupPayload(): BackupPayload | null {
  try {
    return provider ? provider() : null
  } catch {
    return null
  }
}

/**
 * 复制正文到剪贴板。
 *
 * `navigator.clipboard` 在非安全上下文（局域网 HTTP 部署）下**不存在**，
 * 直接调用会抛 TypeError 而用户只看到"点了没反应"，故必须降级：
 * 退回 `document.execCommand('copy')`（已废弃但对这种场景仍是唯一可用的兜底），
 * 两者都失败则返回 false 让调用方明确提示。
 */
export async function copyContent(): Promise<boolean> {
  const p = backupPayload()
  if (!p) return false
  const text = p.content ?? ''
  try {
    if (navigator.clipboard?.writeText) {
      await navigator.clipboard.writeText(text)
      return true
    }
  } catch {
    /* 落到下面的兜底 */
  }
  try {
    const ta = document.createElement('textarea')
    ta.value = text
    ta.setAttribute('readonly', '')
    ta.style.position = 'fixed'
    ta.style.opacity = '0'
    document.body.appendChild(ta)
    ta.select()
    const ok = document.execCommand('copy')
    document.body.removeChild(ta)
    return ok
  } catch {
    return false
  }
}

/** 下载正文为 .md 文件。文件名取标题，非法字符替换为下划线。 */
export function downloadMarkdown(): boolean {
  const p = backupPayload()
  if (!p) return false
  const name = (p.title || 'note').replace(/[\\/:*?"<>|]/g, '_').slice(0, 80) || 'note'
  try {
    const blob = new Blob([p.content ?? ''], { type: 'text/markdown;charset=utf-8' })
    const url = URL.createObjectURL(blob)
    const a = document.createElement('a')
    a.href = url
    a.download = `${name}.md`
    document.body.appendChild(a)
    a.click()
    document.body.removeChild(a)
    // 立即 revoke 在部分浏览器会取消尚未开始的下载，延后一拍更安全。
    window.setTimeout(() => URL.revokeObjectURL(url), 1000)
    return true
  } catch {
    return false
  }
}
