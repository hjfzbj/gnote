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
import { Plus, Search, Tag, FileText, Pencil, Trash2, X } from '@lucide/vue'
import { api, ApiRequestError } from '../api/client'
import { useViewRefresh } from '../composables/useViewRefresh'
import { DEFAULT_TAG_COLOR, PRESET_TAG_COLORS } from '../tags/palette'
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
/*
 * 【第七十三轮】色板与默认色移到 `tags/palette.ts`：侧栏段头的「+」也建标签，
 * 两处各写一个默认色会让"同一个动作"产出两种颜色的标签。
 */
const PRESET_COLORS = PRESET_TAG_COLORS

async function load(silent = false): Promise<void> {
  if (!silent) loading.value = true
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

/*
 * 【第七十一轮 · 真缺陷】`onMounted(load)` → `useViewRefresh(load)`。
 *
 * 用户实测："先点某个标签让第二栏变成该标签视图，再给笔记加标签，然后点
 * 「标签管理」，每个标签的篇数还是旧的；但点一下「全部笔记」再回来就同步了。"
 *
 * 根因是**本视图被 KeepAlive 缓存**（`.shell-main` 的 `<KeepAlive :max="2">`）：
 * 回到标签管理不会重新挂载，只会重新激活 ⇒ `onMounted` 不再跑 ⇒ 篇数停在
 * 上一次拉取的结果。而"绕一圈就好"正说明缓存把它挤出去了（真挂载才重跑）。
 * 详见 composables/useViewRefresh.ts 的注释。
 */
useViewRefresh((reason) => load(reason === 'activate'))

/*
 * 本页**可见时**也可能发生变更：第二栏的批量操作（打标签 / 归档 / 删除）就在
 * 旁边，`gnote:notes-changed` 由那边广播。左侧栏（SidebarNav）早就订阅了它，
 * 而本页此前没人听 —— 于是在标签管理页上做批量打标，页面上的篇数不动。
 */
function onNotesChanged(): void {
  void load(true)
}
onMounted(() => window.addEventListener('gnote:notes-changed', onNotesChanged))

const sorted = computed(() => {
  // 层级标签（`工作/会议`）按完整名排序，父节点自然聚在一起。
  return [...tags.value].sort((a, b) => a.name.localeCompare(b.name))
})

/**
 * 【第七十八轮】筛选框。
 *
 * 标签是"越用越多"的一类对象（几十个很常见，层级命名后会更多），而管理页的
 * 唯一任务就是"找到某一个 → 改它"。行业里这一档一定有一个就地过滤框
 * （Notion 数据库视图的 Filter、Bear 的标签搜索、Evernote 的标签栏搜索），
 * 而不是让用户用眼睛在长列表里扫。
 *
 * 只过滤**显示**，不影响 `sorted`（篇数统计与"共 N 个"仍按全量算）。
 */
const q = ref('')
const filtered = computed(() => {
  const k = q.value.trim().toLowerCase()
  if (!k) return sorted.value
  return sorted.value.filter((t) => t.name.toLowerCase().includes(k))
})

function startCreate(): void {
  openEditor({ id: null, name: '', color: DEFAULT_TAG_COLOR })
}

function startEdit(t: TagItem): void {
  openEditor({ id: t.id, name: t.name, color: t.color || DEFAULT_TAG_COLOR })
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
  window.removeEventListener('gnote:notes-changed', onNotesChanged)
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
      <div class="tg-head-copy">
        <h1>标签</h1>
        <p class="tg-sub">共 {{ sorted.length }} 个标签。标签跨文件夹归类，一篇可有多个。</p>
      </div>
      <button type="button" class="tg-new" @click="startCreate">
        <Plus :size="16" aria-hidden="true" />
        新建标签
      </button>
    </header>

    <!--
      【第七十八轮】筛选行。
      只在"有标签可筛"时出现 —— 空列表上再放一个搜索框，是给用户看一件他
      当下用不上的控件（M3 的 empty state 口径：空态只讲"下一步做什么"）。
    -->
    <div v-if="sorted.length > 0" class="tg-filter">
      <Search :size="16" aria-hidden="true" />
      <input
        v-model="q"
        type="search"
        class="tg-filter-input"
        placeholder="筛选标签…"
        aria-label="筛选标签"
      />
      <button v-if="q" type="button" class="tg-filter-clear" aria-label="清除筛选" @click="q = ''">
        <X :size="14" aria-hidden="true" />
      </button>
    </div>

    <p v-if="errorText" class="tg-error" role="alert">{{ errorText }}</p>
    <p v-if="loading" class="tg-loading">加载中…</p>

    <ul v-else class="tg-list">
      <li v-for="t in filtered" :key="t.id" class="tg-row">
        <span class="tg-dot" :style="{ background: t.color || 'var(--c-muted)' }" aria-hidden="true" />
        <span class="tg-name">{{ t.name }}</span>
        <span class="tg-count">{{ t.noteCount ?? 0 }} 篇</span>
        <span class="tg-acts">
          <button type="button" class="tg-act" @click="viewNotes(t)">
            <FileText :size="14" aria-hidden="true" />查看笔记
          </button>
          <button type="button" class="tg-act" @click="startEdit(t)">
            <Pencil :size="14" aria-hidden="true" />编辑
          </button>
          <button type="button" class="tg-act danger" @click="askDelete(t)">
            <Trash2 :size="14" aria-hidden="true" />删除
          </button>
        </span>
      </li>
      <!--
        空态：图标 + 一句"为什么需要它" + 一个动作。行业口径（Notion / Bear）
        的空态从不只写"暂无数据"，而是**把这页的用途和下一步**说清楚。
      -->
      <li v-if="filtered.length === 0" class="tg-empty">
        <Tag :size="22" aria-hidden="true" />
        <strong>{{ sorted.length === 0 ? '还没有标签' : '没有匹配的标签' }}</strong>
        <span>
          {{
            sorted.length === 0
              ? '标签用来跨文件夹归类：一篇笔记可以同时属于「工作」和「会议」。'
              : '换个关键词试试，或清除筛选。'
          }}
        </span>
        <button v-if="sorted.length === 0" type="button" class="tg-empty-btn" @click="startCreate">
          <Plus :size="14" aria-hidden="true" />新建第一个标签
        </button>
      </li>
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
/*
 * ── 【第七十八轮】标签管理的版式重做 ────────────────────────────────
 *
 * 旧版每一行都是一枚带边框的白卡片，右边三枚同样带边框的文字按钮 ——
 * 屏幕上出现 N×(1 卡 + 3 钮) 共 4N 个框，全是同一种视觉重量，读完看不出
 * "这一页的主体是标签"。
 *
 * 行业口径（Notion 的标签属性页 / Bear 的标签列表 / Evernote 标签栏）：
 *   · 页头 = 标题 + 一句用途说明 + **一枚主色实心**的新建钮；
 *   · 主体 = **一张卡片内的行列表**（发丝线分隔），而不是 N 张卡片；
 *   · 行内 = 颜色点 + 名称 + 右侧计数，**动作是次级**（幽灵按钮，行悬停时
 *     才提亮），计数与名称之间靠右对齐形成一条读数栏；
 *   · 空态 = 图标 + 一句"它用来干什么" + 一个动作。
 *
 * 结构类名一个没改（`.tg-row` / `.tg-name` / `.tg-count` / `.tg-act` 三枚
 * 按原顺序保留文案）：5 个 acc 脚本按 `textContent` 精确匹配这三枚按钮，
 * 加图标不会改变 `textContent`（SVG 没有文本节点），改文案才会。
 */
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
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
}
.tg-head-copy {
  min-width: 0;
}
.tg-head h1 {
  margin: 0;
  font-size: var(--fs-18);
  line-height: 1.3;
  color: var(--c-text);
}
.tg-sub {
  margin: 2px 0 0;
  font-size: var(--fs-12);
  line-height: 1.5;
  color: var(--c-muted);
}
/* 主操作：实心强调色。管理页的"新建"是这一页唯一的一等动作，用边框幽灵钮
 * 与行内动作同级，读起来像"这里也能点"，而不是"从这里开始"。 */
.tg-new {
  flex: 0 0 auto;
  display: inline-flex;
  align-items: center;
  gap: 6px;
  min-height: var(--tap-min);
  padding: 0 12px;
  border: 1px solid transparent;
  border-radius: var(--radius-sm);
  background: var(--c-accent);
  color: var(--c-on-accent);
  font-size: var(--fs-14);
  font-weight: 500;
  cursor: pointer;
  transition:
    background var(--dur-fast, 120ms) var(--ease-standard, ease),
    box-shadow var(--dur-fast, 120ms) var(--ease-standard, ease);
}
.tg-new:hover {
  background: var(--c-accent-hover, var(--c-accent));
}
.tg-new:focus-visible {
  outline: 2px solid var(--c-accent);
  outline-offset: 2px;
}

/* 筛选行：无边框输入行 + 前置图标（与全局搜索行同一种语汇）。 */
.tg-filter {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-top: 12px;
  padding: 0 10px;
  min-height: var(--tap-min);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
  background: var(--c-surface);
  color: var(--c-muted);
}
.tg-filter:focus-within {
  border-color: var(--c-accent);
  box-shadow: 0 0 0 3px color-mix(in srgb, var(--c-accent) 18%, transparent);
}
.tg-filter-input {
  flex: 1 1 auto;
  min-width: 0;
  border: 0;
  background: transparent;
  color: var(--c-text);
  font-size: var(--fs-14);
  outline: none;
}
.tg-filter-input::placeholder {
  color: var(--c-muted);
}
/* 搜索框自带的清除叉（WebKit）与我们的按钮重复，去掉原生那枚。 */
.tg-filter-input::-webkit-search-cancel-button {
  display: none;
}
.tg-filter-clear {
  flex: 0 0 auto;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 22px;
  height: 22px;
  border: 0;
  border-radius: var(--radius-xs);
  background: transparent;
  color: var(--c-muted);
  cursor: pointer;
}
.tg-filter-clear:hover {
  background: var(--c-hover);
  color: var(--c-text);
}

.tg-error {
  margin: 12px 0 0;
  color: var(--c-danger);
  font-size: var(--fs-14);
}
.tg-loading {
  margin: 12px 0 0;
  color: var(--c-muted);
  font-size: var(--fs-14);
}

/* 主体：**一张卡片**，行与行之间发丝线。 */
.tg-list {
  list-style: none;
  margin: 12px 0 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  overflow-y: auto;
  min-height: 0;
  border: 1px solid var(--c-border);
  border-radius: var(--radius-md);
  background: var(--c-surface);
  overscroll-behavior: contain;
}
/*
 * 行内排布**移动优先**（本仓库的纪律：这些视图里不写 `max-width` 断点 ——
 * 见 check_p 对"管理视图一律移动优先"的断言）。基础态就是窄屏形态：
 * 名称 + 计数一行，三个动作换行靠右；宽屏再收成一行。
 *
 * 不隐藏动作、也不缩成纯图标：手机上"编辑 / 删除"两枚图标歧义太大，而
 * 本页的测试按文字匹配。增长的是行高，不是信息量。
 */
.tg-row {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 10px;
  row-gap: 2px; /* 必须写在 gap 之后：gap 会把它一并重置 */
  padding: 8px 12px;
  min-height: 44px;
  border-top: 1px solid var(--c-border);
  background: transparent;
  transition: background var(--dur-fast, 120ms) var(--ease-standard, ease);
}
/* 首行不画线：卡片上缘已经有一条，双线会读成"两个容器"。 */
.tg-row:first-child {
  border-top: 0;
}
.tg-row:hover,
.tg-row:focus-within {
  background: var(--c-hover);
}
.tg-dot {
  width: 10px;
  height: 10px;
  border-radius: 50%;
  flex: 0 0 auto;
  /* 无边框：颜色本身是用户数据，加环会改掉它的观感；靠 10px + 间距定位。 */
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
  flex: 0 0 auto;
  margin-right: 4px;
  font-size: var(--fs-12);
  color: var(--c-muted);
  /* 数字等宽：一列"篇数"要能竖着对齐成一条读数栏。 */
  font-variant-numeric: tabular-nums;
}
.tg-acts {
  flex: 0 0 auto;
  display: flex;
  gap: 2px;
  /* 基础态（窄屏）：动作独占第二行、靠右。宽屏由下面的断点收成行内。 */
  width: 100%;
  justify-content: flex-end;
  /* 静止时略压低存在感（行本身就是主体），悬停整行再提到 100%。 */
  opacity: 0.75;
  transition: opacity var(--dur-fast, 120ms) var(--ease-standard, ease);
}
.tg-row:hover .tg-acts,
.tg-row:focus-within .tg-acts {
  opacity: 1;
}
.tg-act {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  min-height: var(--tap-min);
  padding: 0 8px;
  border: 0;
  border-radius: var(--radius-xs);
  background: transparent;
  color: var(--c-muted);
  font-size: var(--fs-12);
  cursor: pointer;
  transition:
    background var(--dur-fast, 120ms) var(--ease-standard, ease),
    color var(--dur-fast, 120ms) var(--ease-standard, ease);
}
.tg-act:hover {
  background: var(--c-surface-2);
  color: var(--c-text);
}
.tg-act:focus-visible {
  outline: 2px solid var(--c-accent);
  outline-offset: 1px;
}
.tg-act.danger:hover {
  color: var(--c-danger);
  background: color-mix(in srgb, var(--c-danger) 10%, transparent);
}

/* 空态：图标 + 用途 + 动作，垂直居中。 */
.tg-empty {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 6px;
  padding: 40px 24px;
  text-align: center;
  color: var(--c-muted);
  font-size: var(--fs-14);
}
.tg-empty strong {
  font-size: var(--fs-14);
  font-weight: 500;
  color: var(--c-text);
}
.tg-empty span {
  max-width: 34em;
  font-size: var(--fs-12);
  line-height: 1.6;
}
.tg-empty-btn {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  margin-top: 6px;
  min-height: var(--tap-min);
  padding: 0 12px;
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
  background: var(--c-surface);
  color: var(--c-text);
  font-size: var(--fs-14);
  cursor: pointer;
}
.tg-empty-btn:hover {
  border-color: var(--c-accent);
  color: var(--c-accent);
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
  /* 全站唯一的模态遮罩色（tokens.css）。纯 alpha，不含模糊。 */
  background: var(--scrim, rgb(0 0 0 / 45%));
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
  border: 0;
  border-radius: 50%;
  cursor: pointer;
  /* 选中环用 `outline` 而不是 `border`：border 会占掉直径，被选中的那颗会
   * 比别人小一圈（12 颗色板里唯独它缩水，很难看不出）。 */
  outline: 2px solid transparent;
  outline-offset: 2px;
}
.tg-swatch:hover {
  outline-color: var(--c-border);
}
.tg-swatch.on {
  outline-color: var(--c-text);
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
  .tg-swatch,
  .tg-new,
  .tg-row,
  .tg-acts {
    transition: none;
  }
}

/*
 * ≥ 601px：行内一行排完（名称 / 计数 / 三枚动作）。
 *
 * 只用 `min-width` 断点：本仓库对这批管理视图的判据是"**不得出现
 * `@media (max-width …)`**"（移动优先纪律，见 check_p 的对应断言），
 * 所以窄屏形态写在基础态里、宽屏靠这一条收拢。
 */
@media (min-width: 601px) {
  .tg-row {
    flex-wrap: nowrap;
    padding: 6px 12px;
  }
  .tg-acts {
    width: auto;
  }
}
</style>
