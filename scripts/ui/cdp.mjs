// 最小 CDP 客户端：起一个 headless Chrome、连上、提供 send / evalJs / shot。
//
// 单独抽出来是因为截图（shots.mjs）与量布局（probe.mjs）需要同一套通道，
// 各抄一份必然漂移。这里只做"连接 + 发命令"，不含任何业务语义。

import { spawn } from 'node:child_process'
import { existsSync, mkdirSync, mkdtempSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'

export function arg(name, fallback) {
  const hit = process.argv.slice(2).find((a) => a.startsWith(`--${name}=`))
  return hit ? hit.slice(name.length + 3) : fallback
}

export function hasArg(name) {
  return process.argv.slice(2).includes(`--${name}`)
}

export const sleep = (ms) => new Promise((r) => setTimeout(r, ms))

const CHROME_CANDIDATES = [
  process.env.CHROME_PATH,
  'C:\\Program Files\\Google\\Chrome\\Application\\chrome.exe',
  'C:\\Program Files (x86)\\Google\\Chrome\\Application\\chrome.exe',
  'C:\\Program Files (x86)\\Microsoft\\Edge\\Application\\msedge.exe',
  'C:\\Program Files\\Microsoft\\Edge\\Application\\msedge.exe',
].filter(Boolean)

export function findChrome() {
  return CHROME_CANDIDATES.find((p) => existsSync(p))
}

/**
 * 启动浏览器并建立页面会话。
 *
 * @param {object} opts
 * @param {number} opts.port CDP 端口
 * @param {string} [opts.url] 建连后立即导航的地址
 * @param {string} [opts.cookie] auth_token 值（种 Cookie 必须在 navigate 之前）
 * @param {number} [opts.width] 初始视口宽
 * @param {number} [opts.height] 初始视口高
 * @param {boolean} [opts.hideScrollbars] 传 `false` 则**保留真实滚动条**
 *   （默认隐藏）。测"滚动条颤抖 / 拖不到底"这类问题时必须保留 —— 隐藏态下
 *   `clientHeight` 不含滚动条宽，几何与用户机器不一致。
 * @returns {Promise<{send, evalJs, setViewport, shot, close}>}
 */
export async function launch(opts = {}) {
  const CHROME = findChrome()
  if (!CHROME) throw new Error('未找到 Chrome / Edge，用环境变量 CHROME_PATH 指定')
  const port = opts.port ?? 9333
  const profile = mkdtempSync(join(tmpdir(), 'gnote-cdp-'))
  const chrome = spawn(
    CHROME,
    [
      '--headless=new',
      `--remote-debugging-port=${port}`,
      '--no-sandbox',
      '--disable-gpu',
      ...(opts.hideScrollbars === false ? [] : ['--hide-scrollbars']),
      '--force-device-scale-factor=1',
      '--no-first-run',
      `--user-data-dir=${profile}`,
      'about:blank',
    ],
    { stdio: 'ignore' },
  )

  let ws = null
  let sessionId = null
  let seq = 0
  const pending = new Map()

  const close = () => {
    try {
      chrome.kill()
    } catch {
      /* 已退出则忽略 */
    }
  }

  // 浏览器级（无 sessionId）与页面级（带 sessionId）共用一条通道。
  // sessionId 为 null 时**整个字段都不能带上**（带上空值会被 CDP 拒绝）。
  function send(method, params = {}) {
    const id = ++seq
    const msg = sessionId ? { id, method, params, sessionId } : { id, method, params }
    return new Promise((resolve, reject) => {
      pending.set(id, (m) =>
        m.error ? reject(new Error(`${method}: ${JSON.stringify(m.error)}`)) : resolve(m.result),
      )
      ws.send(JSON.stringify(msg))
    })
  }

  async function connect() {
    let ver = null
    for (let i = 0; i < 40; i += 1) {
      try {
        ver = await fetch(`http://127.0.0.1:${port}/json/version`).then((r) => r.json())
        break
      } catch {
        await sleep(250)
      }
    }
    if (!ver?.webSocketDebuggerUrl) throw new Error('无法连接 CDP（浏览器未就绪）')
    ws = new WebSocket(ver.webSocketDebuggerUrl)
    await new Promise((res, rej) => {
      ws.addEventListener('open', res, { once: true })
      ws.addEventListener('error', rej, { once: true })
    })
    ws.addEventListener('message', (ev) => {
      const msg = JSON.parse(ev.data)
      if (msg.id && pending.has(msg.id)) {
        pending.get(msg.id)(msg)
        pending.delete(msg.id)
        return
      }
      // 事件通知（无 id）：交给可选的 onEvent 回调，供脚本观察网络与控制台。
      if (!msg.id && typeof opts.onEvent === 'function') opts.onEvent(msg)
    })
  }

  await connect()

  const { targetId } = await send('Target.createTarget', { url: 'about:blank' })
  const attached = await send('Target.attachToTarget', { targetId, flatten: true })
  sessionId = attached.sessionId
  await send('Page.enable')
  await send('Runtime.enable')
  await send('Network.enable')

  if (opts.cookie) {
    const host = new URL(opts.url ?? 'http://127.0.0.1:18080').hostname
    await send('Network.setCookie', {
      name: 'auth_token',
      value: opts.cookie,
      domain: host,
      path: '/',
      secure: false,
      httpOnly: true,
      sameSite: 'Lax',
    })
  }

  async function evalJs(expression) {
    const r = await send('Runtime.evaluate', {
      expression,
      returnByValue: true,
      awaitPromise: true,
    })
    if (r.exceptionDetails) {
      throw new Error(
        r.exceptionDetails.text + ' ' + (r.exceptionDetails.exception?.description ?? ''),
      )
    }
    return r.result?.value
  }

  async function setViewport(width, height = 900) {
    await send('Emulation.setDeviceMetricsOverride', {
      width,
      height,
      deviceScaleFactor: 1,
      mobile: width < 700,
    })
    await sleep(180)
  }

  async function shot(name, outDir) {
    const { data } = await send('Page.captureScreenshot', {
      format: 'png',
      captureBeyondViewport: false,
    })
    const file = join(outDir, `${name}.png`)
    writeFileSync(file, Buffer.from(data, 'base64'))
    return file
  }

  if (opts.url) {
    await send('Page.navigate', { url: opts.url })
    await sleep(2000)
  }

  return { send, evalJs, setViewport, shot, close, chrome }
}
