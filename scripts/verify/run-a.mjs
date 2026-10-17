// A 组（`verify_ui_a.py`，141 条源码级断言）的**无 Python 运行器**。
//
// 为什么需要它：A 组是本项目覆盖面最大的一组源码级判据（配色令牌、布局断点、
// 面板形态、击穿性能的写法、方案书口径一致性…）。本机没有 Python 时，跑不了
// `verify_ui_a.py` 就等于**这一整片判据没人看着** —— 而"改了但没人验"正是
// 上一轮踩过的坑（文档标"手动"的项从没真跑过，一跑暴露 3 个 P0）。
//
// 设计取舍：**不复制判据**，而是从 `verify_ui_a.py` 里**解析** (名字, 路径, 字符串)
// 三元组。判据的唯一事实来源仍是那个 .py —— 改判据只改一处，这里零漂移。
// 复刻的只有两件事：
//   ① 元组解析（含单引号串，如 A108 的 `'v-if="!readOnly"'`）；
//   ② `strip_comments` + 包含性判断，两条正则与 .py 逐字一致：
//        · `/\*.*?\*/`（含 s 标志）、`<!--.*?-->`、行首 `//`
//        · `.md` 文件**不剥离**（方案书正文里大量 `/*`，剥离会吞掉几十 KB）
//
// 用法：`node scripts/verify/run-a.mjs`（在仓库根执行）
import { readFileSync } from 'node:fs'
import { join } from 'node:path'

const root = process.cwd()
const PY = join(root, 'verify_ui_a.py')
const py = readFileSync(PY, 'utf8')
const cut = py.indexOf('MUST_NOT_HAVE = [')
if (cut < 0) throw new Error('未找到 MUST_NOT_HAVE 段：verify_ui_a.py 结构变了？')

// 双引号与单引号两种字符串字面量都要认（A108 用的是单引号）。
const TUPLE =
  /\("([^"]*)",\s*"([^"]*)",\s*(?:"((?:[^"\\]|\\.)*)"|'((?:[^'\\]|\\.)*)')\)/g
const decode = (s) => s.replace(/\\(.)/g, '$1')

function collect(src) {
  const out = []
  for (const m of src.matchAll(TUPLE)) {
    out.push({ name: m[1], rel: m[2], needle: decode(m[3] ?? m[4] ?? '') })
  }
  return out
}

const mustHave = collect(py.slice(0, cut))
const mustNotHave = collect(py.slice(cut))

function stripComments(s) {
  s = s.replace(/\/\*[\s\S]*?\*\//g, '')
  s = s.replace(/<!--[\s\S]*?-->/g, '')
  s = s.replace(/^[ \t]*\/\/.*$/gm, '')
  return s
}
// `.md` 不剥注释：那段正则是给源码写的，方案书的 `/*` 会跨段吞正文。
function haystack(src, rel) {
  return rel.endsWith('.md') ? src : stripComments(src)
}

let fail = 0
const fails = []
const run = (list, want) => {
  for (const { name, rel, needle } of list) {
    let src
    try {
      src = readFileSync(join(root, rel), 'utf8')
    } catch {
      console.log(`FAIL  ${name}  （文件不存在：${rel}）`)
      fail += 1
      fails.push(name)
      continue
    }
    const hit = haystack(src, rel).includes(needle)
    if (hit !== want) {
      console.log(`FAIL  ${name}  （${want ? '缺' : '仍存在'}：${needle}）`)
      fail += 1
      fails.push(name)
    }
  }
}
run(mustHave, true)
run(mustNotHave, false)

console.log(
  `\nA 组：应当存在 ${mustHave.length} 条 / 必须消失 ${mustNotHave.length} 条，失败 ${fail} 条`,
)
if (fails.length) console.log('FAILED: ' + fails.join(' | '))
process.exitCode = fails.length ? 1 : 0
