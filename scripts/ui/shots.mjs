// 真实浏览器截图（Chrome DevTools Protocol）。
//
// 用途：UI 类改动不能只靠"编译通过"验收 —— 源码级判据只能证明"写了"，
// 证明不了"跑起来是对的"。本脚本在**真实 Chrome** 里按给定视口宽度截图，
// 用来核对布局、响应式断点与元素实际盒模型。
//
// 用法：
//   node scripts/ui/shots.mjs --url=http://127.0.0.1:18080 --out=tmp/shots \
//     --script=scripts/ui/flow-home.mjs
//
//   --url     目标地址（默认 http://127.0.0.1:18080）
//   --out     输出目录（默认 tmp/shots）
//   --widths  逗号分隔的视口宽度（默认 1600,1280,1024,900,760,600,390）
//   --script  可选：截图前先跑一段交互流程（见 scripts/ui/flow-*.mjs）
//   --cookie  可选：auth_token 值（由 scripts/ui/seed.mjs 输出），设上即可跳过登录页
//   --dump    额外把 URL / 标题 / body 文案打到 stdout，便于判断当前在哪个页面
//
// 典型用法（先造数据、再截图）：
//   node scripts/ui/seed.mjs                       # 打印 cookie
//   node scripts/ui/shots.mjs --cookie=$cookie --script=scripts/ui/flow-editor.mjs
//
// Chrome 路径：环境变量 CHROME_PATH 优先，否则按常见安装位置探测。

import { spawn } from 'node:child_process'
import { existsSync, mkdirSync, writeFileSync, mkdtempSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { pathToFileURL } from 'node:url'

function arg(name, fallback) {
  const hit = process.argv.slice(2).find((a) => a.startsWith(`--${name}=`))
  return hit ? hit.slice(name.length + 3) : fallback
}
function hasArg(name) {
  return process.argv.slice(2).includes(`--${name}`)
}

const URL_ = arg('url', 'http://127.0.0.1:18080')
const OUT = arg('out', 'tmp/shots')
const WIDTHS = arg('widths', '1600,1280,1024,900,760,600,390')
  .split(',')
  .map((s) => Number(s.trim()))
  .filter((n) => Number.isFinite(n) && n > 0)
const FLOW = arg('script', '')
const COOKIE = arg('cookie', '')
const DEBUG_PORT = Number(arg('cdp-port', '9333'))

const CHROME_CANDIDATES = [
  process.env.CHROME_PATH,
  'C:\\Program Files\\Google\\Chrome\\Application\\chrome.exe',
  'C:\\Program Files (x86)\\Google\\Chrome\\Application\\chrome.exe',
  'C:\\Program Files (x86)\\Microsoft\\Edge\\Application\\msedge.exe',
  'C:\\Program Files\\Microsoft\\Edge\\Application\\msedge.exe',
].filter(Boolean)
const CHROME = CHROME_CANDIDATES.find((p) => existsSync(p))
if (!CHROME) {
  console.error('未找到 Chrome / Edge，用环境变量 CHROME_PATH 指定')
  process.exit(1)
}

const sleep = (ms) => new Promise((r) => setTimeout(r, ms))

const profile = mkdtempSync(join(tmpdir(), 'gnote-shots-'))
const chrome = spawn(
  CHROME,
  [
    '--headless=new',
    `--remote-debugging-port=${DEBUG_PORT}`,
    '--no-sandbox',
    '--disable-gpu',
    '--hide-scrollbars',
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

function die(msg) {
  console.error(msg)
  try {
    chrome.kill()
  } catch {
    /* 已退出则忽略 */
  }
  process.exit(1)
}

async function connect() {
  let ver = null
  for (let i = 0; i < 40; i += 1) {
    try {
      ver = await fetch(`http://127.0.0.1:${DEBUG_PORT}/json/version`).then((r) => r.json())
      break
    } catch {
      await sleep(250)
    }
  }
  if (!ver?.webSocketDebuggerUrl) die('无法连接 CDP（浏览器未就绪）')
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
    }
  })
}

// 浏览器级（无 sessionId）与页面级（带 sessionId）共用一条通道。
// `sessionId` 为 null 时**整个字段都不能带上**（带上空值会被 CDP 拒绝）。
function send(method, params = {}) {
  const id = ++seq
  const msg = sessionId ? { id, method, params, sessionId } : { id, method, params }
  return new Promise((resolve, reject) => {
    pending.set(id, (m) => (m.error ? reject(new Error(`${method}: ${JSON.stringify(m.error)}`)) : resolve(m.result)))
    ws.send(JSON.stringify(msg))
  })
}

async function evalJs(expr) {
  const r = await send('Runtime.evaluate', {
    expression: expr,
    returnByValue: true,
    awaitPromise: true,
  })
  if (r.exceptionDetails) {
    throw new Error(r.exceptionDetails.text + ' ' + (r.exceptionDetails.exception?.description ?? ''))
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
  await sleep(200)
}

async function shot(name, width, height = 900) {
  await setViewport(width, height)
  await sleep(250)
  const { data } = await send('Page.captureScreenshot', { format: 'png', captureBeyondViewport: false })
  const file = join(OUT, `${name}.png`)
  writeFileSync(file, Buffer.from(data, 'base64'))
  console.log(`  ${file}  (${width}x${height})`)
}

async function main() {
  await connect()
  const { targetId } = await send('Target.createTarget', { url: 'about:blank' })
  const attached = await send('Target.attachToTarget', { targetId, flatten: true })
  sessionId = attached.sessionId
  await send('Page.enable')
  await send('Runtime.enable')
  await send('Network.enable')
  if (COOKIE) {
    // 种 Cookie 必须在 navigate 之前：首屏就是鉴权路由，晚了会被弹回登录页。
    const host = new URL(URL_).hostname
    await send('Network.setCookie', {
      name: 'auth_token',
      value: COOKIE,
      domain: host,
      path: '/',
      secure: false,
      httpOnly: true,
      sameSite: 'Lax',
    })
  }
  await send('Page.navigate', { url: URL_ })
  await sleep(2500)

  if (hasArg('dump')) {
    const info = await evalJs(
      'JSON.stringify({url:location.href,title:document.title,text:(document.body.innerText||"").slice(0,400)})',
    )
    console.log('--- page info ---')
    console.log(info)
  }

  mkdirSync(OUT, { recursive: true })

  if (FLOW) {
    // FLOW 是相对路径，`import('file:///scripts/...')` 会被当成盘符根路径而解析失败；
    // 必须用 pathToFileURL 转成绝对 file:// URL。
    const mod = await import(pathToFileURL(resolve(FLOW)).href)
    await mod.default({ evalJs, sleep, shot, setViewport, OUT, URL_ })
  }

  mkdirSync(OUT, { recursive: true })
  for (const w of WIDTHS) {
    await shot(`w${w}`, w)
  }
}

try {
  await main()
} catch (e) {
  console.error('shots 失败: ' + (e?.stack ?? e))
  process.exitCode = 1
} finally {
  try {
    chrome.kill()
  } catch {
    /* 忽略 */
  }
}
