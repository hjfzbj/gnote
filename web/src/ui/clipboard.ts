/**
 * 复制文本：`navigator.clipboard` 优先，失败降级 `document.execCommand('copy')`。
 *
 * 【为什么抽成独立模块】三处需要复制（代码块按钮、选区浮层复制/剪切、备份导出），
 * 原先各写一份：`fence.ts` 有完整降级、`backup.ts` 有完整降级、`FloatingToolbar.vue`
 * **只有 `navigator.clipboard` 一条路**。抽出来是为了让"降级"这件事没有第二种写法。
 *
 * 【两条降级路径，缺一不可】
 *   · `navigator.clipboard` 在**非安全上下文**（`http://192.168.x.x` 这类局域网明文
 *     地址）下**整个对象不存在** —— 不是方法不存在，是 `navigator.clipboard` 为
 *     undefined。直接写 `await navigator.clipboard.writeText()` 会抛 TypeError
 *     （第五十轮真机白屏就是同源的 `crypto.randomUUID` 问题，见 `state/uid.ts`）；
 *   · `execCommand('copy')` 已被标为废弃，但**不受安全上下文限制**，且各浏览器
 *     仍完整支持 —— 它正是局域网 HTTP 场景下唯一能用的那条路。
 *
 * `execCommand` 需要**用户手势**（在 click 的同步调用栈里或紧邻的微任务里）；
 * 本函数在 click 处理器里被 `await` 调用，手势仍在有效窗口内。
 */

/** 复制文本，返回是否成功。**不抛错** —— 调用方只需要一个布尔值决定 UI 反馈。 */
export async function copyText(text: string): Promise<boolean> {
  if (!text) return false
  try {
    if (navigator.clipboard?.writeText) {
      await navigator.clipboard.writeText(text)
      return true
    }
  } catch {
    // 落到下面的 execCommand 兜底。
  }
  try {
    const ta = document.createElement('textarea')
    ta.value = text
    // 必须可见且不可被滚动走，否则部分浏览器选不中。
    ta.setAttribute('readonly', '')
    ta.style.position = 'fixed'
    ta.style.top = '-1000px'
    ta.style.opacity = '0'
    document.body.append(ta)
    ta.select()
    const ok = document.execCommand('copy')
    ta.remove()
    return ok
  } catch {
    return false
  }
}
