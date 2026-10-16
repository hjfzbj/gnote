// 交互流程：验证侧边栏"删除文件夹"的确认对话框真的弹得出来。
//
// 背景：SidebarNav 曾用了 `<ConfirmDialog>` 却**没有 import**，Vue 在生产构建里
// 把它当原生自定义元素渲染（`<confirmdialog>` 空元素）—— 不报错、构建通过，
// 但确认对话框永远不出现，用户点"删除"没有任何反应。本流程把这条链路走一遍。
//
// 用法（由 shots.mjs 注入 ctx）：
//   node scripts/ui/shots.mjs --script=scripts/ui/flow-delete-dialog.mjs --cookie=...

export default async function flow({ evalJs, sleep, shot, setViewport }) {
  for (const w of [1600, 900]) {
  console.log(`\n── 视口 ${w}px ──`)
  if (setViewport) await setViewport(w)
  await sleep(250)
  // ≤1080px 时侧边栏是抽屉，必须先唤出才能看到文件夹节点（真实路径）。
  if (w <= 1080) {
    const opened = await evalJs(
      `(function () {
         var b = document.querySelector('.list-burger');
         if (!b) return 'NO-BURGER';
         b.click();
         return 'OK';
       })()`,
    )
    if (opened !== 'OK') throw new Error('找不到汉堡按钮：' + opened)
    await sleep(450)
    const drawer = await evalJs(
      `(function () {
         var s = document.querySelector('.shell-side');
         return { transform: getComputedStyle(s).transform, x: Math.round(s.getBoundingClientRect().x) };
       })()`,
    )
    console.log('  抽屉已唤出：' + JSON.stringify(drawer))
  }
  // ① 右键点侧边栏里的"工作"文件夹
  const opened = await evalJs(
    `(function () {
       var nodes = Array.from(document.querySelectorAll('.side-node'));
       var hit = nodes.find(function (n) {
         return (n.querySelector('.side-text') || {}).textContent === '\u5de5\u4f5c';
       });
       if (!hit) return 'NO-NODE';
       var r = hit.getBoundingClientRect();
       hit.dispatchEvent(new MouseEvent('contextmenu', {
         bubbles: true, cancelable: true,
         clientX: r.x + 10, clientY: r.y + 10
       }));
       return 'OK';
     })()`,
  )
  if (opened !== 'OK') throw new Error('侧边栏里找不到「工作」文件夹节点：' + opened)
  await sleep(300)

  const menuShown = await evalJs(
    `(function () {
       var items = Array.from(document.querySelectorAll('.ctx button, [role="menu"] button'));
       var del = items.find(function (b) { return b.textContent.trim() === '\u5220\u9664'; });
       if (!del) return 'NO-DELETE-ITEM:' + items.map(function (b) { return b.textContent.trim(); }).join('/');
       del.click();
       return 'CLICKED';
     })()`,
  )
  if (menuShown !== 'CLICKED') throw new Error('右键菜单里没有「删除」项：' + menuShown)
  await sleep(400)

  // ② 确认对话框必须出现（这就是曾经坏掉的那一环）
  const dlg = await evalJs(
    `(function () {
       var mask = document.querySelector('.cd-mask');
       var box = document.querySelector('.cd-box');
       if (!mask || !box) {
         return { shown: false, html: document.querySelector('.shell-side').innerHTML.slice(0, 200) };
       }
       var r = box.getBoundingClientRect();
       var side = document.querySelector('.shell-side');
       var sr = side.getBoundingClientRect();
       return {
         shown: true,
         title: (box.querySelector('.cd-title') || {}).textContent,
         detail: ((box.querySelector('.cd-detail') || {}).textContent || '').slice(0, 60),
         left: Math.round(r.left), right: Math.round(r.right), w: Math.round(r.width),
         innerWidth: window.innerWidth,
         // .shell-side 在 ≤1080px 是 transform: translateX(-100%) 的抽屉，
         // 变换后的祖先会成为 fixed 定位的包含块 —— 这正是对话框会跑偏的原因。
         sideTransform: getComputedStyle(side).transform,
         inViewport: r.right <= window.innerWidth + 1 && r.left >= -1
       };
     })()`,
  )
  console.log('  确认对话框：' + JSON.stringify(dlg))
  if (!dlg.shown) {
    console.log('  FAIL 删除确认对话框没有出现（ConfirmDialog 未生效）')
    console.log('  .shell-side 片段：' + dlg.html)
  } else if (!dlg.inViewport) {
    console.log(`  FAIL 对话框超出视口：left=${dlg.left} right=${dlg.right} innerWidth=${dlg.innerWidth}`)
  } else {
    console.log('  OK 删除确认对话框正常弹出且在视口内')
  }
  if (shot) await shot(`delete-dialog-${w}`, w)

  // ③ 取消关闭，不留副作用（不真的删掉种子数据）
  await evalJs(
    `(function () {
       var box = document.querySelector('.cd-box');
       if (!box) return;
       var cancel = Array.from(box.querySelectorAll('button')).find(function (b) {
         return b.textContent.trim() === '\u53d6\u6d88';
       });
       if (cancel) cancel.click();
     })()`,
  )
  await sleep(300)
  const closed = await evalJs(`!document.querySelector('.cd-mask')`)
  console.log('  取消后面板消失：' + (closed ? 'OK' : 'FAIL'))
  }
}
