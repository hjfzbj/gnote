// 1.3 / 5.17.3：客户端预生成标识的**唯一**实现。
//
// 为什么抽成模块：离线新建有两条路径（编辑器新建、快速捕获 Alt+Q），
// 两边各自抄一份 btoa 逻辑必然漂移 —— 尤其是"替换 + / 与去掉 = "这三个
// 步骤，漏一个就得到服务端会拒的 uid（或更糟：静默接受但跨端不一致）。
//
// 本文件提供两种**规格不同、用途不同**的标识，别混用：
//   · `generateUid()`    22 字符 base64url（16 字节随机）—— 笔记 uid 的规格（1.3）；
//   · `generateUuidV4()` 36 字符标准 UUID ────────────── 客户端会话 / 队列的本地标识。
//
// ──【第五十轮 · 真机白屏的真因】────────────────────────────────────────
//
// 用户在手机上用 `http://192.168.0.103:8080` 打开，白屏，护栏卡片报：
//
//     Uncaught TypeError: crypto.randomUUID is not a function
//     @ /assets/outbox-*.js
//
// 设备是 Chrome/135 内核（MIUI Browser 20.29），**一点都不旧**。真因是
// **安全上下文（secure context）**：`crypto.randomUUID` 与 `crypto.subtle`
// 只在 "HTTPS 或 localhost" 下存在；`http://192.168.x.x` 这种局域网明文地址
// **不是**安全上下文，于是该属性根本不存在。
//
// 这条约束很容易在开发期被忽略 —— 本地一律 `localhost`，天然是安全上下文，
// 写 `crypto.randomUUID()` 永远能跑；一部署到局域网给手机用就崩，而且崩在
// **模块顶层**（`export const CLIENT_ID = clientIdOf()`），整个入口模块图求值
// 失败 ⇒ 一片空白，连路由都没机会挂载。
//
// 可用的替代：`crypto.getRandomValues()` **不要求**安全上下文（它属于 Crypto
// 接口，不是 SubtleCrypto），所以降级链是
//   randomUUID（若存在）→ getRandomValues 手搓 v4 → Math.random（兜底，
//   只在连 Crypto 都没有的极老内核上才会走到，唯一性靠时间戳 + 计数器补）。
//
// 5.17.3 的口径不变：客户端标识**不承担安全强度**，只承担"同一台设备内不撞"。

/**
 * 22 字符 base64url（16 字节随机），与 1.3 / 5.17.3 的 uid 规格一致。
 *
 * 不依赖 `crypto.randomUUID`，只用 `getRandomValues`（非安全上下文可用）；
 * 连它都没有时退回 `Math.random`，保证**绝不抛错** —— 这个函数在编辑器挂载
 * 路径上，抛一次就是白屏，宁可牺牲一点随机质量。
 */
export function generateUid(): string {
  const b = new Uint8Array(16)
  fillRandom(b)
  let s = ''
  for (const x of b) s += String.fromCharCode(x)
  return btoa(s).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '')
}

/**
 * 标准 UUID v4（`xxxxxxxx-xxxx-4xxx-yxxx-xxxxxxxxxxxx`，36 字符）。
 *
 * 【为什么不能直接调 `crypto.randomUUID()`】见文件头：局域网 HTTP 下不存在。
 * 这里优先用原生（更快、更规范），不可用时按 RFC 4122 手搓 —— 版本位与变体位
 * 都要显式写进去，否则拿到的是"长得像 UUID 的随机串"，任何按 UUID 校验收敛
 * 的地方（日志、索引、外部工具）都会认不出来。
 */
export function generateUuidV4(): string {
  const c = globalThis.crypto as Crypto | undefined
  if (c && typeof c.randomUUID === 'function') {
    try {
      return c.randomUUID()
    } catch {
      // 极少数实现里属性存在但会抛（例如被策略禁用），落到手搓分支。
    }
  }
  const b = new Uint8Array(16)
  fillRandom(b)
  // 版本 4（高 4 位 = 0100）与 RFC 4122 变体（高 2 位 = 10）。
  b[6] = (b[6] & 0x0f) | 0x40
  b[8] = (b[8] & 0x3f) | 0x80
  let h = ''
  for (let i = 0; i < 16; i += 1) h += (b[i] + 0x100).toString(16).slice(1)
  return `${h.slice(0, 8)}-${h.slice(8, 12)}-${h.slice(12, 16)}-${h.slice(16, 20)}-${h.slice(20)}`
}

/** 填满 16 字节随机数：`getRandomValues` 优先，没有就退回 `Math.random`。 */
function fillRandom(b: Uint8Array): void {
  const c = globalThis.crypto as Crypto | undefined
  if (c && typeof c.getRandomValues === 'function') {
    try {
      c.getRandomValues(b)
      return
    } catch {
      // 落到下面的兜底。
    }
  }
  for (let i = 0; i < b.length; i += 1) b[i] = Math.floor(Math.random() * 256)
}
