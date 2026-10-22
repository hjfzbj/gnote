// 1.3 / 5.17.3：客户端预生成 uid 的**唯一**实现。
//
// 为什么抽成模块：离线新建有两条路径（编辑器新建、快速捕获 Alt+Q），
// 两边各自抄一份 btoa 逻辑必然漂移 —— 尤其是"替换 + / 与去掉 = "这三个
// 步骤，漏一个就得到服务端会拒的 uid（或更糟：静默接受但跨端不一致）。
//
// 规格：22 字符 base64url（16 字节随机）。

/** 22 字符 base64url（16 字节随机），与 1.3 / 5.17.3 的 uid 规格一致。 */
export function generateUid(): string {
  const b = new Uint8Array(16)
  crypto.getRandomValues(b)
  let s = ''
  for (const x of b) s += String.fromCharCode(x)
  return btoa(s).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '')
}
