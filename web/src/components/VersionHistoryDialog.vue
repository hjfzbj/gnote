<script setup lang="ts">
// 4.11 版本历史（M3.8 第 5 批）+ 5.9 / 5.9.1 的数据契约。
//
// 口径（4.11 表格 + 5.9.1）：
//  ① **左侧版本列表**（时间倒序，游标分页 `GET /api/notes/:uid/versions`），
//     列表**不含正文**（服务端只回 title / size / createdAt）；
//  ② **右侧与当前版本的 diff**（双栏）：`GET /api/notes/:uid/versions/:vid/diff`
//     返回**两段全文**，diff 在前端算（5.9.1）；支持 `?against=<vid>` 对比
//     任意两个历史版本；
//  ③ 顶部固定提示"保留最近 30 个版本"——**不得承诺 30 天内任意版本可回滚**
//     （5.9：双上限取交集，数量上限通常先触发）；
//  ④ 底部"恢复此版本"**二次确认**（4.12：破坏性操作），恢复前服务端会自动
//     把当前内容存入历史；恢复走乐观锁（5.9 验收 C）。
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { X } from '@lucide/vue'
import { api, ApiRequestError } from '../api/client'
import type { DiffResult, VersionItem } from '@shared/types'
import { diffRows, type DiffRow } from '../markdown/difflines'
import { pushToast } from '../ui/toast'
import ConfirmDialog from './ConfirmDialog.vue'

const props = defineProps<{ uid: string }>()
/**
 * `restored`：恢复成功。**宿主必须据此重新拉取正文**。
 *
 * 【第四十九轮 · 修真实缺陷】此前只有 `close` —— 恢复完成后对话框自己刷了版本列表
 * 与 diff，但**编辑器/列表毫不知情**：编辑器里的正文仍是恢复前那一份，标题也是。
 * 更糟的是紧接着的一次保存会把旧正文连同一个过期的 baseVersion 一起写回去：
 * 乐观锁会判 409（"笔记已在其他设备被修改"）—— 用户刚点完"恢复此版本"，回到编辑器
 * 打字却冲突，冲突内容还是他自己刚恢复掉的那一版。
 *
 * 行业口径（Notion / Google Docs / Confluence）都是"恢复后视图立即切到恢复结果"，
 * 不存在"恢复了但要刷新页面才看见"的中间态。
 */
const emit = defineEmits<{ (e: 'close'): void; (e: 'restored'): void }>()

const items = ref<VersionItem[]>([])
const cursor = ref<string | null>(null)
const loading = ref(false)
const loadingMore = ref(false)
const errorText = ref('')

/** 左侧选中的版本 id；null = 与当前版本对比。 */
const selected = ref<number | null>(null)
/** 双栏对比的另一方（against）；null = 当前版本。 */
const against = ref<number | null>(null)

const diffRowsData = ref<DiffRow[]>([])
const diffLoading = ref(false)
const diffError = ref('')
const diffTruncated = ref(false)

/** 恢复此版本的二次确认（4.12）。 */
const restoring = ref(false)
const confirmRestore = ref<number | null>(null)

/** 4.12：喂给全局 ConfirmDialog 的载荷。 */
const restorePayload = computed(() =>
  confirmRestore.value !== null
    ? {
        title: '恢复到此版本？',
        detail:
          '当前内容会先自动存入版本历史，然后被此版本覆盖。此操作可通过再次选择版本回退。',
        confirmText: '恢复',
      }
    : null,
)

// ── 4.12「模态框」行：`Esc` 关闭 + 焦点归还 ─────────────────────────────
//
// 此前本对话框**完全没有 Esc 处理**：打开后按 Esc 毫无反应，只能点「关闭」。
// 焦点归还同理 —— 关掉后焦点被扔回文档开头，读屏用户要重新找一遍。
//
// 嵌套顺序必须写清：二次确认开着时，Esc 只关确认框，**不关整个版本历史**
// （否则用户按一次 Esc 就从两层界面直接掉出去，恢复操作也无从取消）。
let prevFocus: HTMLElement | null = null

function onKeydown(e: KeyboardEvent): void {
  if (e.key !== 'Escape') return
  e.preventDefault()
  e.stopPropagation()
  if (confirmRestore.value !== null) {
    confirmRestore.value = null
    return
  }
  emit('close')
}

onMounted(() => {
  prevFocus = document.activeElement as HTMLElement | null
  document.addEventListener('keydown', onKeydown, true)
})

onBeforeUnmount(() => {
  document.removeEventListener('keydown', onKeydown, true)
  if (prevFocus && document.contains(prevFocus)) prevFocus.focus()
  prevFocus = null
})

async function load(reset: boolean): Promise<void> {
  if (reset) {
    loading.value = true
    cursor.value = null
  } else {
    if (cursor.value === null || loadingMore.value) return
    loadingMore.value = true
  }
  errorText.value = ''
  try {
    const params = new URLSearchParams({ limit: '50' })
    if (!reset && cursor.value) params.set('cursor', cursor.value)
    const r = await api.getList<VersionItem[]>(`/api/notes/${props.uid}/versions?${params.toString()}`)
    const data = (r as { data?: VersionItem[] }).data ?? []
    const next = (r as { cursor?: string | null }).cursor ?? null
    if (reset) items.value = data
    else items.value.push(...data)
    cursor.value = next
  } catch (e) {
    errorText.value = e instanceof ApiRequestError ? e.message : '加载失败'
  } finally {
    loading.value = false
    loadingMore.value = false
  }
}

onMounted(() => {
  void load(true)
})

/** 右侧标题：说明左右两侧各是什么版本。 */
const rightTitle = computed(() => {
  if (against.value !== null) {
    const a = items.value.find((v) => v.id === against.value)
    return a ? `对比版本 #${a.id}` : `对比版本 #${against.value}`
  }
  return '当前版本'
})

/** 左侧被选版本的元信息（时间 / 大小），用于对比页头。 */
const selectedMeta = computed(() => items.value.find((v) => v.id === selected.value) ?? null)

/**
 * 改动统计（`+N −M`）。
 *
 * 【第五十轮】对比页原来只有"版本 #6 → 当前版本"一行，**没有任何量化信息**：
 * 用户看不出这次改动是"改了一个字"还是"重写了全文"，只能一行行往下读。
 * GitHub / VS Code / Obsidian 的 diff 头部一律带 `+N −M`，那是用户判断
 * "要不要继续看"的唯一依据。
 */
const counts = computed(() => {
  let add = 0
  let del = 0
  for (const r of diffRowsData.value) {
    if (r.kind === 'add') add += 1
    else if (r.kind === 'del') del += 1
  }
  return { add, del }
})

async function loadDiff(): Promise<void> {
  const vid = selected.value
  if (vid === null) {
    diffRowsData.value = []
    return
  }
  diffLoading.value = true
  diffError.value = ''
  diffTruncated.value = false
  try {
    const params = new URLSearchParams()
    if (against.value !== null) params.set('against', String(against.value))
    const qs = params.toString()
    const r = await api.get<DiffResult>(
      `/api/notes/${props.uid}/versions/${vid}/diff${qs ? `?${qs}` : ''}`,
    )
    const rows = await diffRows(r.base.content ?? '', r.compareTo.content ?? '')
    diffRowsData.value = rows
    diffTruncated.value = Boolean(r.base.truncated || r.compareTo.truncated)
  } catch (e) {
    diffError.value = e instanceof ApiRequestError ? e.message : '对比失败'
  } finally {
    diffLoading.value = false
  }
}

function selectVersion(v: VersionItem): void {
  selected.value = v.id
  // 选新基准时清掉 against（否则两个历史版本的组合会让用户失去方位）。
  against.value = null
  void loadDiff()
}

function fmt(iso: string): string {
  const t = Date.parse(iso)
  if (Number.isNaN(t)) return iso
  const d = new Date(t)
  const p = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`
}

function fmtSize(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`
  return `${(bytes / 1024 / 1024).toFixed(1)} MB`
}

/**
 * 恢复到此版本。
 *
 * 【第四十九轮 · 修真实缺陷】**必须带乐观锁的 `version`。**
 *
 * 服务端的 `POST /api/notes/:uid/restore/:vid` 与 PUT 笔记同口径（5.9 验收 C：
 * 恢复也走乐观锁），body 里要 `{ version: 当前版本号 }`。此前这里发的是**空 body**
 * —— 服务端读到 `Version = 0`，与库里的版本号不等，于是**每一次恢复都 409**
 * （"笔记已在其他设备被修改"）。而且 409 被下面那个 catch 翻译成"版本冲突，
 * 请刷新后重试"，用户按提示刷新再试**还是 409**：这不是提示文案的问题，
 * 是这条链路从来没通过。
 *
 * 为什么在这里现取版本号，而不是让宿主把 `version` 传进来：
 *   · 版本历史有两个宿主（编辑器、列表页卡片右键），列表页手里的 `version`
 *     可能是几分钟前的，真正该用的是"点下恢复那一瞬间"的版本号；
 *   · 乐观锁的意义正是"提交时再比一次"。现取（`GET /api/notes/:uid` 只读）之后
 *     立刻提交，窗口极小；真被别人改了，409 就是**正确答案**，此时提示用户刷新。
 */
async function doRestore(): Promise<void> {
  const vid = confirmRestore.value
  confirmRestore.value = null
  if (vid === null) return
  restoring.value = true
  try {
    const cur = await api.get<{ version: number }>(`/api/notes/${props.uid}`)
    await api.post(`/api/notes/${props.uid}/restore/${vid}`, { version: cur.version })
    pushToast('已恢复到此版本', 'info')
    await load(true)
    await loadDiff()
    // 宿主据此重新拉正文（见 emit 声明处的说明）。
    emit('restored')
  } catch (e) {
    if (e instanceof ApiRequestError && e.status === 409) {
      pushToast('版本冲突：笔记已被其他设备修改，请刷新后重试', 'error')
    } else {
      pushToast(`恢复失败：${e instanceof Error ? e.message : '未知错误'}`, 'error')
    }
  } finally {
    restoring.value = false
  }
}
</script>

<template>
  <!--
    【第四十九轮 · 修 bug】必须 Teleport 到 body。

    用户报的是"桌面端布局不对，右侧被屏幕截掉了"——量下来是**containment** 的锅：
    `.shell-main` 上有 `contain: layout paint`（性能优化，见 AppShell.vue）。CSS
    Containment 规范里，`contain: paint` 会让该元素**成为 fixed 后代的包含块**，
    并按它的 padding box **裁剪**后代。

    于是 `.vh-mask { position: fixed; inset: 0 }` 根本不是"铺满视口"：它以
    `.shell-main` 的盒子为原点（这个盒子被 `translateX(--rail-shift)` 推到了
    480~560px 处、宽度仍是视口宽），880px 的对话框在其中居中 ⇒ 左缘落在
    840px 左右，右缘 1720px，**超出 1440 视口**；多出来的部分被 `contain: paint`
    直接裁掉。表现就是"右边被切掉一截"，且**视口越宽越明显**（居中偏移量随
    容器变宽而变大），窄屏反而看不出来 —— 这也解释了为什么此前几轮没抓到。

    修法只有一条正路：让对话框**脱离这个子树**。改 `position: absolute` 或调
    z-index 都没用 —— 包含块与裁剪是 containment 给的，只有 Teleport 能跳出。
    项目里 `ConfirmDialog` 本来就是 Teleport 到 body 的（它要叠在所有对话框之上），
    这里与之对齐，两层的层级关系也随之正确（确认框仍后挂载、仍在最上）。
  -->
  <Teleport to="body">
    <div class="vh-mask" @click.self="emit('close')">
    <div class="vh-dialog" role="dialog" aria-modal="true" aria-label="版本历史">
      <header class="vh-head">
        <h2>版本历史</h2>
        <!-- 5.9：双上限取交集，数量上限通常先触发 → 文案统一写"保留最近 30 个版本"。 -->
        <p class="vh-retain">保留最近 30 个版本（约 7.5 小时连续编辑）</p>
        <!--
          【第四十七轮 · 图标统一】关闭按钮原来是 `✕`（U+2715）**字符**：
          它是文本，随字体渲染，与全站 lucide 线性图标的线宽 / 圆角 / 视觉重量
          都不一致（同一个"关闭"动作在设置、快捷键、编辑器抽屉里都是 lucide `X`）。
          改为同一个 `X` 组件。
        -->
        <button type="button" class="vh-close" aria-label="关闭" @click="emit('close')">
          <X :size="16" />
        </button>
      </header>

      <div class="vh-body">
        <!-- 左：版本列表（时间倒序）。 -->
        <aside class="vh-list" aria-label="版本列表">
          <p v-if="errorText" class="vh-error" role="alert">{{ errorText }}</p>
          <p v-if="loading" class="vh-loading">加载中…</p>
          <ul v-else>
            <li v-for="v in items" :key="v.id">
              <button
                type="button"
                class="vh-item"
                :class="{ on: selected === v.id }"
                :aria-current="selected === v.id"
                @click="selectVersion(v)"
              >
                <span class="vh-item-title">{{ v.title || '（无标题）' }}</span>
                <span class="vh-item-meta">{{ fmt(v.createdAt) }} · {{ fmtSize(v.size) }}</span>
              </button>
            </li>
          </ul>
          <div class="vh-more">
            <button v-if="cursor !== null" type="button" :disabled="loadingMore" @click="load(false)">
              {{ loadingMore ? '加载中…' : '加载更多' }}
            </button>
          </div>
        </aside>

        <!-- 右：与当前版本（或另一历史版本）的对比。
             【第五十轮】布局与比对格式重做，逐条理由见下方 <style> 里的大段注释。 -->
        <section class="vh-diff" aria-label="版本对比">
          <div class="vh-diff-head">
            <span class="vh-side">
              <span class="vh-side-tag">版本 #{{ selected ?? '—' }}</span>
              <span v-if="selectedMeta" class="vh-side-meta">
                {{ fmt(selectedMeta.createdAt) }}
              </span>
            </span>
            <span class="vh-arrow" aria-hidden="true">→</span>
            <span class="vh-side">
              <span class="vh-side-tag">{{ rightTitle }}</span>
            </span>
            <span v-if="counts.add + counts.del > 0" class="vh-chips">
              <span class="vh-chip add">+{{ counts.add }}</span>
              <span class="vh-chip del">−{{ counts.del }}</span>
            </span>
          </div>
          <p v-if="diffTruncated" class="vh-banner" role="status">
            版本正文超过 500 KB，服务端已截断，对比结果可能不完整。
          </p>
          <p v-if="diffError" class="vh-error" role="alert">{{ diffError }}</p>
          <p v-if="diffLoading" class="vh-loading">计算对比中…</p>
          <p v-else-if="selected === null" class="vh-hint">
            在左侧选择一个版本，查看它与当前版本的差异
          </p>
          <div v-else class="vh-diff-scroll">
            <table class="vh-table">
              <!-- 固定列宽：行号从 9 变到 10 时不得让正文列横跳一步。 -->
              <colgroup>
                <col class="vh-c-no" />
                <col class="vh-c-no" />
                <col class="vh-c-sign" />
                <col />
              </colgroup>
              <tbody>
                <tr v-for="(r, i) in diffRowsData" :key="i" :class="r.kind">
                  <td class="vh-no">{{ r.oldNo ?? '' }}</td>
                  <td class="vh-no">{{ r.newNo ?? '' }}</td>
                  <td class="vh-sign" aria-hidden="true">
                    {{ r.kind === 'add' ? '+' : r.kind === 'del' ? '−' : '' }}
                  </td>
                  <td class="vh-line">
                    <!--
                      行内差异（第五十轮）：`.mark` 区间内的字符是**真正改动的部分**，
                      前后缀保持原样。没有 mark 的行（整行新增/删除、或完全相同）
                      走下面那条普通分支，整行着色即可。
                    -->
                    <template v-if="r.mark">
                      <span>{{ r.text.slice(0, r.mark[0]) }}</span
                      ><mark>{{ r.text.slice(r.mark[0], r.mark[1]) }}</mark
                      ><span>{{ r.text.slice(r.mark[1]) }}</span>
                    </template>
                    <template v-else>{{ r.text || ' ' }}</template>
                  </td>
                </tr>
              </tbody>
            </table>
          </div>
        </section>
      </div>

      <footer class="vh-foot">
        <button type="button" class="vh-btn" @click="emit('close')">关闭</button>
        <button
          v-if="selected !== null"
          type="button"
          class="vh-btn primary"
          :disabled="restoring"
          @click="confirmRestore = selected"
        >
          {{ restoring ? '恢复中…' : '恢复此版本' }}
        </button>
      </footer>

      <!--
        4.12：恢复此版本需二次确认（4.11 原文）→ 走**全局唯一**的 ConfirmDialog。
        它 Teleport 到 body，故叠在本对话框之上（DOM 顺序在后），z-order 正确。
        Esc 的嵌套语义见 script 里的 onKeydown：确认框开着时只关确认框。
      -->
      <ConfirmDialog
        :payload="restorePayload"
        @confirm="doRestore"
        @close="confirmRestore = null"
      />
      </div>
    </div>
  </Teleport>
</template>

<style scoped>
.vh-mask {
  position: fixed;
  inset: 0;
  z-index: var(--z-modal, 1000);
  display: flex;
  align-items: center;
  justify-content: center;
  background: rgba(0, 0, 0, 0.35);
}
.vh-mask.inner {
  position: absolute;
}
.vh-dialog {
  position: relative;
  display: flex;
  flex-direction: column;
  width: min(880px, calc(100vw - 48px));
  height: min(640px, calc(100vh - 48px));
  border: 1px solid var(--c-border);
  border-radius: var(--radius-md);
  background: var(--c-surface);
  box-shadow: var(--shadow-3, 0 16px 48px rgba(0, 0, 0, 0.24));
  overflow: hidden;
}
.vh-head {
  position: relative;
  padding: 16px 48px 12px 20px;
  border-bottom: 1px solid var(--c-border);
}
.vh-head h2 {
  margin: 0;
  font-size: var(--fs-16);
  color: var(--c-text);
}
.vh-retain {
  margin: 4px 0 0;
  font-size: var(--fs-12);
  color: var(--c-muted);
}
.vh-close {
  position: absolute;
  top: 12px;
  right: 12px;
  /* 图标形态（第四十七轮）：`✕` 字符改用 lucide `X` 后必须显式居中（SVG 是
   * 替换元素，不享受按钮 UA 的 `text-align: center` 垂直居中）。 */
  display: flex;
  align-items: center;
  justify-content: center;
  width: var(--tap-min);
  height: var(--tap-min);
  border: 0;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--c-muted);
  cursor: pointer;
}
.vh-close:hover {
  color: var(--c-text);
  background: var(--c-hover);
}

.vh-body {
  flex: 1 1 auto;
  min-height: 0;
  display: grid;
  /* 4.2【移动优先】：基础态单列（版本列表在上、diff 在下），宽屏才左右分栏。 */
  grid-template-columns: 1fr;
  grid-template-rows: 180px 1fr;
}
.vh-list {
  border-right: 0;
  border-bottom: 1px solid var(--c-border);
  overflow-y: auto;
  padding: 8px;
  display: flex;
  flex-direction: column;
}
.vh-list ul {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
}
.vh-item {
  width: 100%;
  display: flex;
  flex-direction: column;
  gap: 2px;
  align-items: flex-start;
  padding: 8px 10px;
  border: 1px solid transparent;
  border-radius: var(--radius-sm);
  background: transparent;
  text-align: left;
  cursor: pointer;
}
.vh-item:hover {
  background: var(--c-hover);
}
.vh-item.on {
  border-color: var(--c-accent);
  background: var(--c-selected-soft);
}
.vh-item-title {
  font-size: var(--fs-14);
  color: var(--c-text);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  max-width: 100%;
}
.vh-item-meta {
  font-size: var(--fs-12);
  color: var(--c-muted);
}
.vh-more {
  padding: 8px 0 0;
}
.vh-more button {
  min-height: var(--tap-min);
  padding: 0 12px;
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
  background: var(--c-surface);
  color: var(--c-text);
  font-size: var(--fs-14);
  cursor: pointer;
}

/*
 * ── 对比栏（第二栏）──────────────────────────────────────────────────────
 * 【第五十轮】用户反馈："第二栏的内容感觉布局不对，它的右侧贴边了。"
 *
 * 量下来是**两个独立缺陷叠在一起**：
 *   ① `.vh-diff-scroll` 只有 `padding: 8px 0`（左右都是 0），正文列自己的右内边距
 *      也是 0 ⇒ 最长的那几行**直接顶到对话框右缘**，连 1px 呼吸都没有。加上行级
 *      底色之后更明显：色块一路铺到边框，读作"内容被裁掉了"而不是"这里有一段
 *      留白"。修法不是给滚动容器加 padding（滚动条会浮在 padding 外面、内容还能
 *      滚到它下面），而是给**正文列**加右内边距 —— 色块仍然延伸到底，与 GitHub
 *      同口径。
 *   ② `word-break: break-all` 在**任意字符间**断行，把英文单词 / 路径 / URL 从中间
 *      劈开（`conte` + `nt-type`）。中文排版该用 `overflow-wrap: anywhere`：只在
 *      "一行放不下且找不到断点"时才强制断，正常文本按词断。
 *
 * 同时补齐"比对格式"缺的三样（缺了就不成立，逐条对标 GitHub / VS Code / Obsidian）：
 *   · **两列行号 + 符号列**：左号 = 旧版本、右号 = 新版本，各自从 1 独立计数 ——
 *     用户才能说清"旧版第 3 行改成了新版第 4 行"；
 *   · **改动统计** `+N −M`（模板里的 `.vh-chips`）：没有它，用户看不出这次是
 *     "改了一个字"还是"重写了全文"，只能一行行读过去；
 *   · **行内高亮**（`mark`）：行级着色只说"这行变了"，说不清"改了哪几个字"，
 *     改一个标点也整行涂红再涂绿 —— 这正是"比对格式感觉不对"的实质。
 */
.vh-diff {
  display: flex;
  flex-direction: column;
  min-height: 0;
  min-width: 0;
}
.vh-diff-head {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 10px 16px;
  border-bottom: 1px solid var(--c-border);
  font-size: var(--fs-14);
  color: var(--c-muted);
  min-width: 0;
}
.vh-side {
  display: flex;
  align-items: baseline;
  gap: 6px;
  min-width: 0;
}
.vh-side-tag {
  color: var(--c-text);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.vh-side-meta {
  font-size: var(--fs-12);
  color: var(--c-muted);
  white-space: nowrap;
}
.vh-arrow {
  color: var(--c-accent);
  flex: 0 0 auto;
}
.vh-chips {
  margin-left: auto;
  display: flex;
  gap: 6px;
  flex: 0 0 auto;
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  font-size: var(--fs-12);
}
.vh-chip {
  padding: 1px 7px;
  border-radius: 999px;
}
.vh-chip.add {
  color: var(--c-success);
  background: color-mix(in srgb, var(--c-success) 14%, transparent);
}
.vh-chip.del {
  color: var(--c-danger);
  background: color-mix(in srgb, var(--c-danger) 14%, transparent);
}
.vh-banner {
  margin: 8px 16px 0;
  padding: 6px 10px;
  border: 1px solid var(--c-warning);
  border-radius: var(--radius-sm);
  font-size: var(--fs-12);
  color: var(--c-text);
}
.vh-error {
  margin: 8px 16px;
  color: var(--c-danger);
  font-size: var(--fs-14);
}
.vh-loading,
.vh-hint {
  margin: 8px 16px;
  color: var(--c-muted);
  font-size: var(--fs-14);
}
/* 空态在整栏里**居中**（`auto` 上下外边距吃掉剩余高度）：一栏空着、提示语贴在
 * 顶端，会让人以为下面还在加载。 */
.vh-hint {
  margin: auto 16px;
  text-align: center;
}
.vh-diff-scroll {
  flex: 1 1 auto;
  min-height: 0;
  overflow: auto;
  overscroll-behavior: contain;
}
.vh-table {
  width: 100%;
  /* 固定布局 + `<colgroup>`：行号从 9 变到 10 时正文列**不得横跳一步**。 */
  table-layout: fixed;
  border-collapse: collapse;
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  font-size: var(--fs-12);
  line-height: 1.6;
}
.vh-c-no {
  width: 3.4em;
}
.vh-c-sign {
  width: 1.8em;
}
.vh-table td {
  padding: 0 8px;
  vertical-align: top;
  white-space: pre-wrap;
  /* 见上文 ②：`break-all` 会劈开英文单词。 */
  overflow-wrap: anywhere;
}
/* 见上文 ①：正文列的右侧留白（色块仍铺到底，留白在色块内侧）。 */
.vh-table td:last-child {
  padding-right: 20px;
}
.vh-no {
  text-align: right;
  color: var(--c-muted);
  user-select: none;
  /* 两列行号之间一条发丝线，读作"左边是旧、右边是新"的分界。 */
}
.vh-table td.vh-no + td.vh-no {
  /* 行号区与内容区之间的发丝线：两列数字读作一个"行号槽"，槽与正文之间有边界。
   * 用相邻兄弟选择器而不是类名，是为了让模板少一个"第二个行号"的临时类。 */
  border-right: 1px solid var(--c-border);
}
.vh-sign {
  text-align: center;
  color: var(--c-muted);
  user-select: none;
  font-weight: 600;
}
.vh-line {
  color: var(--c-text);
}
/* 行级底色只铺在**符号列 + 正文列**：整行铺到行号上会让两列数字也带上色，
 * 一屏下来像三块彩条。 */
.vh-table tr.add .vh-sign,
.vh-table tr.add .vh-line {
  background: color-mix(in srgb, var(--c-success) 12%, var(--c-surface));
}
.vh-table tr.del .vh-sign,
.vh-table tr.del .vh-line {
  background: color-mix(in srgb, var(--c-danger) 12%, var(--c-surface));
}
.vh-table tr.add .vh-sign {
  color: var(--c-success);
}
.vh-table tr.del .vh-sign {
  color: var(--c-danger);
}
/* 行内差异：同一套色相加深一档 —— 用户一眼看出"这一行整体变了"里的"哪几个字变了"。 */
.vh-table mark {
  background: color-mix(in srgb, var(--c-success) 38%, transparent);
  color: inherit;
  border-radius: 2px;
}
.vh-table tr.del mark {
  background: color-mix(in srgb, var(--c-danger) 38%, transparent);
}

.vh-foot {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
  padding: 12px 20px;
  border-top: 1px solid var(--c-border);
}
.vh-btn {
  min-height: var(--tap-min);
  padding: 0 14px;
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
  background: var(--c-surface);
  color: var(--c-text);
  font-size: var(--fs-14);
  cursor: pointer;
}
.vh-btn.primary {
  border-color: var(--c-accent);
  background: var(--c-accent);
  color: var(--c-on-accent);
}
.vh-btn:disabled {
  opacity: 0.6;
  cursor: default;
}

.vh-confirm {
  width: min(420px, calc(100vw - 48px));
  padding: 20px;
  border: 1px solid var(--c-border);
  border-radius: var(--radius-md);
  background: var(--c-surface);
  box-shadow: var(--shadow-3, 0 16px 48px rgba(0, 0, 0, 0.24));
}
.vh-confirm h3 {
  margin: 0 0 8px;
  font-size: var(--fs-16);
  color: var(--c-text);
}
.vh-confirm p {
  margin: 0 0 16px;
  font-size: var(--fs-14);
  color: var(--c-muted);
}
.vh-confirm-acts {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
}

/* 4.2【移动优先】：宽度够了左右分栏（列表 + diff）。 */
@media (min-width: 721px) {
  .vh-body {
    grid-template-columns: 260px 1fr;
    grid-template-rows: auto;
  }
  .vh-list {
    border-right: 1px solid var(--c-border);
    border-bottom: 0;
  }
}

@media (prefers-reduced-motion: reduce) {
  .vh-item,
  .vh-btn {
    transition: none;
  }
}
</style>
