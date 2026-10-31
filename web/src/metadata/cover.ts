// 封面取值的**唯一**解析口径（第六十八轮）。
//
// 背景：`metadata.cover` 曾经存的是整条路径 `/api/attachments/<uid>/content`，
// 而第二栏的卡片按"它就是附件 uid"来拼 URL。两处口径不一致的直接后果是
// **列表里的封面永远不显示**（拼出 `/api/attachments//api/attachments/…/content/content`，
// 必然 404，且 `<img>` 静默空白、不报错）。
//
// 现在统一为"存 uid"，并由本文件兼容三种历史形态。所有用到 cover 的地方
// （属性面板预览、卡片横幅、将来的打印视图）都只调用这里 —— 口径只有一份，
// 才不会再次漂移。

/** 附件内容 URL 前缀（历史写法里 cover 的值就是这一整条）。 */
const ATTACHMENT_PREFIX = '/api/attachments/'

/**
 * 从 `metadata.cover` 的取值里取出**附件 uid**。
 *
 * 三种形态：
 *   · 新写法 `<uid>`（22 字符的不透明串）；
 *   · 历史写法 `/api/attachments/<uid>/content`；
 *   · 外部图片地址 `https://…` —— 不是附件，返回 ''（此时"移除封面"只清
 *     metadata，不去动附件表，否则会拿一个猜出来的串去删别人的附件）。
 */
export function coverUid(raw: string | null | undefined): string {
  const s = (raw ?? '').trim()
  if (s === '') return ''
  const i = s.indexOf(ATTACHMENT_PREFIX)
  if (i >= 0) {
    const rest = s.slice(i + ATTACHMENT_PREFIX.length)
    const j = rest.indexOf('/')
    return j >= 0 ? rest.slice(0, j) : rest
  }
  // 带协议 / 路径分隔符的一律不当作附件 uid。
  if (/[/:?#]/.test(s)) return ''
  return s
}

/**
 * 把 `metadata.cover` 的取值变成可直接放进 `<img src>` 的地址。
 *
 * 外链原样返回（历史数据里可能存过 `https://…`），其余按附件 uid 拼。
 */
export function coverUrl(raw: string | null | undefined): string {
  const s = (raw ?? '').trim()
  if (s === '') return ''
  if (s.startsWith(ATTACHMENT_PREFIX)) return s
  if (/^https?:\/\//i.test(s)) return s
  if (/^\//.test(s)) return s // 站内其它绝对路径，原样用
  return `${ATTACHMENT_PREFIX}${s}/content`
}
