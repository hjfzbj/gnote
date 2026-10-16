// 交互流程：进到某篇笔记的编辑器，供 shots.mjs 在截图前调用。
//
// 用法（由 shots.mjs 注入 ctx）：
//   node scripts/ui/shots.mjs --script=scripts/ui/flow-editor.mjs --cookie=... --widths=...
//
// 流程刻意只做"导航 + 等待渲染"，不在这里点任何按钮：
// 各种布局状态（折叠 / 分屏 / 面板 / 阅读宽度）由单独的小流程喂进来，
// 这样一个流程脚本只负责一件事，截图名与状态一一对应，好追溯。

export default async function flow({ evalJs, sleep }) {
  // 列表页必须先把卡片渲染出来，否则点击目标不存在。
  for (let i = 0; i < 30; i += 1) {
    const n = await evalJs('document.querySelectorAll(".card-title").length')
    if (n > 0) break
    await sleep(300)
  }

  const title = process.argv.slice(2).find((a) => a.startsWith('--title='))?.slice(8) ?? '项目周报'

  // 用 Vue Router 的链接真点一下（走 router-link），而不是直接改 location：
  // 直接改 URL 会整页重载，测不到 SPA 的响应式布局行为。
  const clicked = await evalJs(
    `(function(){
       var list = Array.from(document.querySelectorAll('.card-title'));
       var hit = list.find(function(a){ return a.textContent.trim() === ${JSON.stringify(title)}; }) || list[0];
       if (!hit) return '';
       hit.click();
       return hit.textContent.trim();
     })()`,
  )
  if (!clicked) throw new Error('列表里没有可点击的笔记卡片（种子数据没造出来？）')

  await sleep(1200)

  // 编辑器是异步加载正文的，等标题栏与正文宿主都出现再放行。
  for (let i = 0; i < 30; i += 1) {
    const ready = await evalJs(
      "!!(document.querySelector('.titlebar') && document.querySelector('.cm-host, .np-body'))",
    )
    if (ready) break
    await sleep(300)
  }
  await sleep(600)
}
