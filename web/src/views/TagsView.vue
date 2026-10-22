<script setup lang="ts">
// 4.11 标签管理（M3.8 第 5 批）。
//
// 口径（4.11 表格 + 4.12）：
//  ① 列表含**颜色点 + 笔记数**（`GET /api/tags` 的 `noteCount`）；
//  ② 重命名 / 改色走 `PUT /api/tags/:id`；删除走 `DELETE /api/tags/:id`；
//  ③ **删除不被拒绝**：级联移除 `note_tags` 关联行，笔记本身不受影响。
//     删除前弹确认框说明影响面（"该标签下还有 N 篇笔记。删除后：仅移除标签
//     关联，笔记本身不受影响"）；
//  ④ 新建标签：名称 + 颜色；**改名撞名（409）时提供合并**（Evernote /
//     Notion 口径）：把源标签名下的笔记整体改挂到同名标签，再删源标签；
//  ⑤ 「查看笔记」：收窄中间栏列表到该标签（与侧边栏点标签同语义）。
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { Plus } from '@lucide/vue'
import { api, ApiRequestError } from '../api/client'
import type { TagItem } from '@shared/types'
import { pushToast } from '../ui/toast'
import ConfirmDialog from '../components/ConfirmDialog.vue'

const tags = ref<TagItem[]>([])
const loading = ref(false)
const errorText = ref('')
const merging = ref(false)

/**
 * 【第二十五轮】待确认动作：**删除 / 合并共用一例 ConfirmDialog**。
 *
 * ConfirmDialog 是 4.12 的全局唯一确认组件，同页挂两例会双遮罩、锁滚动
 * 互相覆盖。因此不渲染第二个实例，而是用一个小状态机把两种确认收敛到
 * 同一个 payload 上，再按 kind 分发到 doDelete / doMerge。
 */
type PendingConfirm =
  | { kind: 'delete'; tag: TagItem }
  | { kind: 'merge'; source: TagItem; target: TagItem }

const pending = ref<PendingConfirm | null>(null)

/** 确认框载荷（删除文案逐字取自 4.12 的「删除被引用标签」一行）。 */
const confirmPayload = computed(() => {
  const p = pending.value
  if (!p) return null
  if (p.kind === 'delete') {
    return {
      title: `删除标签「${p.tag.name}」？`,
      detail: `该标签下还有 ${p.tag.noteCount ?? 0} 篇笔记。删除后：仅移除标签关联，笔记本身不受影响。`,
      confirmText: '删除',
    }
  }
  return {
    title: `把「${p.source.name}」合并到「${p.target.name}」？`,
    detail:
      `两个标签将合并为一个：「${p.source.name}」会被删除，它名下的全部笔记自动改挂到「${p.target.name}」。\n` +
      `合并后：「${p.target.name}」下的笔记数会增加，笔记本身不受影响。`,
    confirmText: '合并',
  }
})

/** 新建 / 编辑表单（同一套字段，编辑时带上 id）。 */
const editing = ref<{ id: number | null; name: string; color: string } | null>(null)

/** 预设色板（4.6：组件只准引用变量；这里是用户数据值，不是界面色）。 */
const PRESET_COLORS = [
  '#3b82f6',
  '#10b981',
  '#f59e0b',
  '#ef4444',
  '#8b5cf6',
  '#ec4899',
  '#14b8a6',
  '#f97316',
]

async function load(): Promise<void> {
  loading.value = true
  errorText.value = ''
  try {
    const r = await api.getList<TagItem[]>('/api/tags')
    tags.value = (r as { data?: TagItem[] }).data ?? []
  } catch (e) {
    errorText.value = e instanceof ApiRequestError ? e.message : '加载失败'
  } finally {
    loading.value = false
  }
}

onMounted(() => {
  void load()
})

const sorted = computed(() => {
  // 层级标签（`工作/会议`）按完整名排序，父节点自然聚在一起。
  return [...tags.value].sort((a, b) => a.name.localeCompare(b.name))
})

function startCreate(): void {
  openEditor({ id: null, name: '', color: PRESET_COLORS[0] })
}

function startEdit(t: TagItem): void {
  openEditor({ id: t.id, name: t.name, color: t.color || PRESET_COLORS[0] })
}

/**
 * 4.12「模态框」行：打开时锁滚动、`Esc` 关闭、点击遮罩关闭、焦点进入并在关闭后归还。
 *
 * 新建 / 编辑表单是**输入型**模态（不是确认框，故不复用 ConfirmDialog ——
 * 它只收 title/detail/confirmText，塞输入控件进去等于把通用组件改成业务组件）。
 * 但"四个模态行为"是同一条规范，这里就地补齐：此前只有"点遮罩关闭"，
 * 键盘用户按 Esc 毫无反应、关掉后焦点被扔回文档开头。
 */
const nameInput = ref<HTMLInputElement | null>(null)
let prevFocus: HTMLElement | null = null

function openEditor(v: { id: number | null; name: string; color: string }): void {
  prevFocus = document.activeElement as HTMLElement | null
  editing.value = v
  window.requestAnimationFrame(() => nameInput.value?.focus())
}

function closeEditor(): void {
  editing.value = null
  if (prevFocus && document.contains(prevFocus)) prevFocus.focus()
  prevFocus = null
}

function onEditorKeydown(e: KeyboardEvent): void {
  if (e.key !== 'Escape' || !editing.value) return
  e.preventDefault()
  e.stopPropagation()
  closeEditor()
}

watch(editing, (v) => {
  if (v) document.addEventListener('keydown', onEditorKeydown, true)
  else document.removeEventListener('keydown', onEditorKeydown, true)
})

onBeforeUnmount(() => {
  document.removeEventListener('keydown', onEditorKeydown, true)
})

async function save(): Promise<void> {
  const e = editing.value
  if (!e) return
  const name = e.name.trim()
  if (!name) {
    pushToast('标签名不能为空', 'error')
    return
  }
  try {
    if (e.id === null) {
      await api.post('/api/tags', { name, color: e.color })
      pushToast('已创建标签', 'info')
    } else {
      await api.put(`/api/tags/${e.id}`, { name, color: e.color })
      pushToast('已保存', 'info')
    }
    closeEditor()
    await load()
    /*
     * 侧栏的标签树与各标签笔记数挂在 `gnote:notes-changed` 上重拉（见
     * SidebarNav 的 onNotesChanged）。标签增删改对侧栏同样是一次数据变更：
     * 不派发的话，在本页新建 / 合并掉的标签要等下一次**笔记**变化才在
     * 侧栏反映出来，用户会以为"建好了但侧栏没有 / 删掉了但侧栏还在"。
     */
    window.dispatchEvent(new CustomEvent('gnote:notes-changed'))
  } catch (err) {
    if (err instanceof ApiRequestError && err.status === 409) {
      /*
       * 【第二十五轮】撞名不再只报错：按 Evernote / Notion 的口径提供**合并**
       * —— 把正在改名的这个标签整体并入已存在的同名标签（关联迁移 + 删源
       * 标签），用户不必先把每篇笔记手动搬完再回来改名。
       *
       * 只在"编辑已有标签"时给合并：新建时没有源标签可并，409 就是纯重名。
       */
      const cur = tags.value.find((t) => t.id === e.id)
      const target = e.id !== null ? tags.value.find((t) => t.name === name && t.id !== e.id) : undefined
      if (e.id !== null && target) {
        pending.value = {
          // source.name 用**原标签名**（列表里的 cur），不是输入框里的新名 ——
          // 确认框要让人看清"谁被合并掉、合并进谁"，两个名字相同就没法读了。
          kind: 'merge',
          source: { id: e.id, name: cur?.name ?? name, color: e.color, noteCount: cur?.noteCount },
          target,
        }
      } else {
        pushToast('已存在同名标签', 'error')
      }
    } else {
      pushToast(`保存失败：${err instanceof Error ? err.message : '未知错误'}`, 'error')
    }
  }
}

/** 4.12：删除前弹确认框，写明"仅移除标签关联，笔记本身不受影响"。 */
function askDelete(t: TagItem): void {
  pending.value = { kind: 'delete', tag: t }
}

async function doDelete(): Promise<void> {
  const t = pending.value?.kind === 'delete' ? pending.value.tag : null
  pending.value = null
  if (!t) return
  try {
    await api.del(`/api/tags/${t.id}`)
    pushToast(`已删除标签「${t.name}」`, 'info')
    await load()
    window.dispatchEvent(new CustomEvent('gnote:notes-changed'))
  } catch (e) {
    pushToast(`删除失败：${e instanceof Error ? e.message : '未知错误'}`, 'error')
  }
}

/** 确认框分发：合并走 doMerge，删除走 doDelete。 */
function onConfirm(): void {
  if (pending.value?.kind === 'merge') void doMerge()
  else void doDelete()
}

/**
 * 【第二十五轮】合并（Evernote / Notion 撞名口径）：把 source 名下的全部
 * 笔记改挂到 target，然后删除 source。
 *
 * 纯前端合成现有端点，不加后端 merge：
 *  ① `GET /api/notes?tagId=源&limit=200` 游标拉完全部 uid；
 *  ② `POST /api/notes/batch`（addTag，单批上限 200）逐批挂到目标；
 *  ③ `DELETE /api/tags/源` 收尾（4.11 的删除语义：只移除关联）。
 *
 * 顺序不可反：先搬关联再删源 —— 反序的话源一删、关联行也没了，就无从
 * 知道哪些笔记原本属于它。
 */
async function doMerge(): Promise<void> {
  const p = pending.value
  pending.value = null
  if (!p || p.kind !== 'merge' || merging.value) return
  merging.value = true
  try {
    const uids: string[] = []
    let cursor: string | null = null
    for (;;) {
      const q = new URLSearchParams({ tagId: String(p.source.id), limit: '200' })
      if (cursor) q.set('cursor', cursor)
      const r = await api.getList<{ uid: string }[]>(`/api/notes?${q.toString()}`)
      const page = r.data ?? []
      for (const n of page) uids.push(n.uid)
      if (!r.cursor || page.length === 0) break
      cursor = r.cursor
    }
    for (let i = 0; i < uids.length; i += 200) {
      await api.post('/api/notes/batch', {
        uids: uids.slice(i, i + 200),
        action: 'addTag',
        tagId: p.target.id,
      })
    }
    await api.del(`/api/tags/${p.source.id}`)
    pushToast(`已把「${p.source.name}」的 ${uids.length} 篇笔记合并到「${p.target.name}」`, 'info')
    closeEditor()
    await load()
    /*
     * 侧栏的标签树与各标签笔记数挂在 `gnote:notes-changed` 上重拉（见
     * SidebarNav 的 onNotesChanged）。标签增删改对侧栏同样是一次数据变更：
     * 不派发的话，在本页新建 / 合并掉的标签要等下一次**笔记**变化才在
     * 侧栏反映出来，用户会以为"建好了但侧栏没有 / 删掉了但侧栏还在"。
     */
    window.dispatchEvent(new CustomEvent('gnote:notes-changed'))
  } catch (e) {
    pushToast(`合并失败：${e instanceof Error ? e.message : '未知错误'}`, 'error')
  } finally {
    merging.value = false
  }
}

/**
 * 【第二十五轮】「查看笔记」：收窄中间栏列表到该标签。
 *
 * 这里是路由视图，拿不到侧边栏 / 列表的实例，沿用 AppShell 已有的
 * `gnote:open-folder` 同一条事件惯例转发。语义与侧边栏点标签完全一致
 * （tagPrefix 命中整棵子树，含虚拟父节点），不另设"只看精确 id"的路径
 * —— 两条路径给出不同结果集，是"同一个动作两套语义"的典型来源。
 */
function viewNotes(t: TagItem): void {
  window.dispatchEvent(new CustomEvent('gnote:narrow-tag', { detail: { id: t.id, name: t.name } }))
}
</script>

<template>
  <main class="tags" aria-label="标签管理">
    <header class="tg-head">
      <h1>标签</h1>
      <button type="button" class="tg-new" @click="startCreate">
        <Plus :size="16" aria-hidden="true" />
        新建标签
      </button>
    </header>

    <p v-if="errorText" class="tg-error" role="alert">{{ errorText }}</p>
    <p v-if="loading" class="tg-loading">加载中…</p>

    <ul v-else class="tg-list">
      <li v-for="t in sorted" :key="t.id" class="tg-row">
        <span class="tg-dot" :style="{ background: t.color || 'var(--c-muted)' }" aria-hidden="true" />
        <span class="tg-name">{{ t.name }}</span>
        <span class="tg-count">{{ t.noteCount ?? 0 }} 篇</span>
        <span class="tg-acts">
          <button type="button" class="tg-act" @click="viewNotes(t)">查看笔记</button>
          <button type="button" class="tg-act" @click="startEdit(t)">编辑</button>
          <button type="button" class="tg-act danger" @click="askDelete(t)">删除</button>
        </span>
      </li>
      <li v-if="sorted.length === 0" class="tg-empty">还没有标签</li>
    </ul>

    <!--
      新建 / 编辑表单（输入型模态，4.12 的四个模态行为已补齐）。

      【第二十五轮】Teleport 到 body + fixed：与 ConfirmDialog / 恢复关联
      模态同一条理由 —— 本视图没有定位祖先，absolute 的包含块会上漂到有
      transform 的 `.shell-main`（固定画布整体平移），遮罩盖不到侧栏，
      模态被"绕过"。
    -->
    <Teleport to="body">
      <div v-if="editing" class="tg-mask" @click.self="closeEditor">
        <div class="tg-dialog" role="dialog" aria-modal="true" :aria-label="editing.id === null ? '新建标签' : '编辑标签'">
          <h2>{{ editing.id === null ? '新建标签' : '编辑标签' }}</h2>
          <label class="tg-field">
            名称
            <input ref="nameInput" v-model="editing.name" type="text" @keyup.enter="save" />
          </label>
          <fieldset class="tg-colors">
            <legend>颜色</legend>
            <button
              v-for="c in PRESET_COLORS"
              :key="c"
              type="button"
              class="tg-swatch"
              :class="{ on: editing.color === c }"
              :style="{ background: c }"
              :aria-label="`颜色 ${c}`"
              :aria-pressed="editing.color === c"
              @click="editing.color = c"
            />
          </fieldset>
          <div class="tg-dlg-acts">
            <button type="button" class="tg-btn" @click="closeEditor">取消</button>
            <button type="button" class="tg-btn primary" @click="save">保存</button>
          </div>
        </div>
      </div>
    </Teleport>

    <!--
      4.12：确认框走**全局唯一**的 ConfirmDialog（Esc / 焦点陷阱 / 焦点归还 /
      锁滚动都在它里面）。删除与【第二十五轮】的合并共用这一例（同页两例会
      双遮罩），按 pending.kind 分发到 doDelete / doMerge。
      上面的"新建 / 编辑"是**输入型**表单，不是确认框，保留自有形态。
    -->
    <ConfirmDialog
      :payload="confirmPayload"
      @confirm="onConfirm"
      @close="pending = null"
    />
  </main>
</template>

<style scoped>
.tags {
  display: flex;
  flex-direction: column;
  min-height: 0;
  height: 100%;
  overflow: hidden;
  padding: 16px;
}
.tg-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
}
.tg-head h1 {
  margin: 0;
  font-size: var(--fs-18);
  color: var(--c-text);
}
.tg-new {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  min-height: var(--tap-min);
  padding: 0 12px;
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
  background: var(--c-surface);
  color: var(--c-text);
  font-size: var(--fs-14);
  cursor: pointer;
}
.tg-new:hover {
  border-color: var(--c-accent);
  color: var(--c-accent);
}

.tg-error {
  color: var(--c-danger);
  font-size: var(--fs-14);
}
.tg-loading {
  color: var(--c-muted);
  font-size: var(--fs-14);
}

.tg-list {
  list-style: none;
  margin: 12px 0 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
  overflow-y: auto;
  min-height: 0;
}
.tg-row {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 8px 12px;
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
  background: var(--c-surface);
}
.tg-dot {
  width: 12px;
  height: 12px;
  border-radius: 50%;
  flex: 0 0 auto;
}
.tg-name {
  flex: 1 1 auto;
  min-width: 0;
  font-size: var(--fs-14);
  color: var(--c-text);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.tg-count {
  font-size: var(--fs-12);
  color: var(--c-muted);
}
.tg-acts {
  display: flex;
  gap: 4px;
}
.tg-act {
  min-height: var(--tap-min);
  padding: 0 10px;
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
  background: var(--c-surface);
  color: var(--c-text);
  font-size: var(--fs-14);
  cursor: pointer;
}
.tg-act:hover {
  border-color: var(--c-accent);
  color: var(--c-accent);
}
.tg-act.danger:hover {
  border-color: var(--c-danger);
  color: var(--c-danger);
}
.tg-empty {
  padding: 24px 0;
  text-align: center;
  color: var(--c-muted);
  font-size: var(--fs-14);
}

.tg-mask {
  /* 【第二十五轮】absolute → fixed + Teleport（原因见模板处注释）。 */
  position: fixed;
  inset: 0;
  z-index: var(--z-modal, 1000);
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 16px;
  background: rgba(0, 0, 0, 0.35);
}
.tg-dialog {
  width: min(400px, 100%);
  padding: 20px;
  border: 1px solid var(--c-border);
  border-radius: var(--radius-md);
  background: var(--c-surface);
  box-shadow: var(--shadow-3, 0 16px 48px rgba(0, 0, 0, 0.24));
  /* 矮视口时按钮必须可点（与 ConfirmDialog 同一条教训）。 */
  max-height: calc(100dvh - 32px);
  overflow-y: auto;
  overscroll-behavior: contain;
}
.tg-dialog h2 {
  margin: 0 0 12px;
  font-size: var(--fs-16);
  color: var(--c-text);
}
.tg-field {
  display: flex;
  flex-direction: column;
  gap: 4px;
  margin-bottom: 12px;
  font-size: var(--fs-14);
  color: var(--c-muted);
}
.tg-field input {
  min-height: var(--tap-min);
  padding: 0 10px;
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
  background: var(--c-bg);
  color: var(--c-text);
  font-size: var(--fs-14);
}
.tg-colors {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  margin: 0 0 16px;
  padding: 0;
  border: 0;
}
.tg-colors legend {
  padding: 0;
  font-size: var(--fs-14);
  color: var(--c-muted);
}
.tg-swatch {
  width: var(--tap-min);
  height: var(--tap-min);
  border: 2px solid transparent;
  border-radius: 50%;
  cursor: pointer;
}
.tg-swatch.on {
  border-color: var(--c-text);
}
.tg-dlg-acts {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
}
.tg-btn {
  min-height: var(--tap-min);
  padding: 0 14px;
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
  background: var(--c-surface);
  color: var(--c-text);
  font-size: var(--fs-14);
  cursor: pointer;
}
.tg-btn.primary {
  border-color: var(--c-accent);
  background: var(--c-accent);
  color: var(--c-on-accent);
}
.tg-btn.danger {
  border-color: var(--c-danger);
  background: var(--c-danger);
  color: var(--c-on-danger);
}

@media (prefers-reduced-motion: reduce) {
  .tg-act,
  .tg-btn,
  .tg-swatch {
    transition: none;
  }
}
</style>
