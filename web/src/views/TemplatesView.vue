<script setup lang="ts">
// 4.11 模板管理（M3.8 第 5 批）。
//
// 口径（4.11 表格 + 5.15.3 + 5.2.4）：
//  ① 列表 + 预览 + 新建 / 编辑 / 删除；**内置模板标"内置"，但同样可删除**
//     （5.15.3 的 CRUD 表未排除它们；`is_builtin` 只标记来源。种子化的条件是
//     "templates 表为空"，故删掉内置模板后重启**不会复活**，见
//     `templateService.EnsureBuiltinTemplates` 的 F6 注释）；
//  ② 编辑页**常驻变量列表**（`{{date}}` / `{{time}}` / `{{title}}` / `{{folder}}`），
//     点击即插入光标处（5.2.4）—— 变量替换发生在**前端选模板后立即完成**，
//     不持久化模板来源关系到正文（5.15.3）；
//  ③ 新建笔记的"从模板"入口在 NoteListView 的新建菜单里（本批接入），
//     选中模板后替换变量再创建笔记。
import { computed, onMounted, ref } from 'vue'
import { Plus } from '@lucide/vue'
import { api, ApiRequestError } from '../api/client'
import type { Template } from '@shared/types'
import { pushToast } from '../ui/toast'
import ConfirmDialog from '../components/ConfirmDialog.vue'

const templates = ref<Template[]>([])
const loading = ref(false)
const errorText = ref('')

/** 左侧选中的模板（右侧预览 / 编辑）。 */
const activeId = ref<number | null>(null)

/** 编辑态：null = 纯预览；非 null = 编辑中的草稿。 */
const draft = ref<{ id: number | null; name: string; content: string } | null>(null)
const textarea = ref<HTMLTextAreaElement | null>(null)

/** 5.2.4 的四个变量（唯一集合）。 */
const VARIABLES = ['{{date}}', '{{time}}', '{{title}}', '{{folder}}']

async function load(): Promise<void> {
  loading.value = true
  errorText.value = ''
  try {
    const r = await api.getList<Template[]>('/api/templates')
    templates.value = (r as { data?: Template[] }).data ?? []
    if (activeId.value === null && templates.value.length > 0) activeId.value = templates.value[0].id
  } catch (e) {
    errorText.value = e instanceof ApiRequestError ? e.message : '加载失败'
  } finally {
    loading.value = false
  }
}

onMounted(() => {
  void load()
})

const active = computed(() => templates.value.find((t) => t.id === activeId.value) ?? null)

function startCreate(): void {
  draft.value = { id: null, name: '', content: '' }
}

function startEdit(t: Template): void {
  draft.value = { id: t.id, name: t.name, content: t.content }
}

/**
 * 【第二十五轮】「用此模板新建」：本页只管发事件，实现在列表页。
 *
 * 带全 `{ id, name, content }` 而不是只带 id：列表页的 `createFromTemplate`
 * 收的是 `Template` 对象（选择器那条路给的也是完整对象），只传 id 会让
 * 外壳再去拉一次 `/api/templates` —— 多一次往返不说，两处取到的模板
 * 还可能不一致（刚编辑过的那份在列表页内存里还是旧的）。
 */
function useTemplate(t: Template): void {
  window.dispatchEvent(
    new CustomEvent('gnote:create-from-template', {
      detail: { id: t.id, name: t.name, content: t.content },
    }),
  )
}

async function save(): Promise<void> {
  const d = draft.value
  if (!d) return
  const name = d.name.trim()
  if (!name) {
    pushToast('模板名不能为空', 'error')
    return
  }
  try {
    if (d.id === null) {
      /*
       * 建完**选中刚建的那份**。此前 `activeId` 停在原来那项（默认是列表第一
       * 个，而 `ListTemplates` 按 `is_builtin DESC` 排序 ⇒ 恒为内置模板），
       * 用户新建完看到的还是内置模板的预览 —— 记录里的"模板管理没有删除功能"
       * 就是这么来的（删除按钮当时只给非内置条目渲染）。
       */
      const created = await api.post<{ id: number }>('/api/templates', { name, content: d.content })
      if (created && typeof created.id === 'number') activeId.value = created.id
      pushToast('已创建模板', 'info')
    } else {
      await api.put(`/api/templates/${d.id}`, { name, content: d.content })
      pushToast('已保存', 'info')
    }
    draft.value = null
    await load()
  } catch (e) {
    pushToast(`保存失败：${e instanceof Error ? e.message : '未知错误'}`, 'error')
  }
}

const confirmDelete = ref<Template | null>(null)

/**
 * 4.12：喂给全局 ConfirmDialog 的载荷（它只收 title / detail / confirmText）。
 *
 * 【第二十八轮】内置模板的文案单独写：删掉之后**不会**在重启时自动重建
 * （种子化看"表是否为空"），用户需要知道这一层后果，否则会以为和自定义
 * 模板一样只是"这一份没了"。
 */
const deletePayload = computed(() => {
  const t = confirmDelete.value
  if (!t) return null
  return {
    title: `删除模板「${t.name}」？`,
    detail: t.isBuiltin
      ? '这是内置模板。删除后不会在重启时自动重建，已用它创建过的笔记不受影响。'
      : '删除后不影响已用它创建过的笔记，但模板本身不可恢复。',
    confirmText: '删除',
  }
})

async function doDelete(): Promise<void> {
  const t = confirmDelete.value
  confirmDelete.value = null
  if (!t) return
  try {
    await api.del(`/api/templates/${t.id}`)
    pushToast(`已删除模板「${t.name}」`, 'info')
    if (activeId.value === t.id) activeId.value = null
    await load()
  } catch (e) {
    pushToast(`删除失败：${e instanceof Error ? e.message : '未知错误'}`, 'error')
  }
}

/** 5.2.4：点击变量 → 插入到 textarea 的光标处。 */
function insertVariable(v: string): void {
  const ta = textarea.value
  const d = draft.value
  if (!ta || !d) return
  const start = ta.selectionStart ?? d.content.length
  const end = ta.selectionEnd ?? d.content.length
  d.content = d.content.slice(0, start) + v + d.content.slice(end)
  // 插入后把光标移到变量之后（Vue 更新 DOM 后再设置选区）。
  requestAnimationFrame(() => {
    ta.focus()
    const pos = start + v.length
    ta.setSelectionRange(pos, pos)
  })
}
</script>

<template>
  <main class="tpl" aria-label="模板管理">
    <header class="tp-head">
      <h1>模板</h1>
      <button type="button" class="tp-new" @click="startCreate">
        <Plus :size="16" aria-hidden="true" />
        新建模板
      </button>
    </header>

    <p v-if="errorText" class="tp-error" role="alert">{{ errorText }}</p>
    <p v-if="loading" class="tp-loading">加载中…</p>

    <div v-else class="tp-body">
      <!-- 左：模板列表（内置模板标"内置"且不可删除）。 -->
      <aside class="tp-list" aria-label="模板列表">
        <ul>
          <li v-for="t in templates" :key="t.id">
            <button
              type="button"
              class="tp-item"
              :class="{ on: activeId === t.id && !draft }"
              :aria-current="activeId === t.id"
              @click="activeId = t.id; draft = null"
            >
              <span class="tp-item-name">{{ t.name }}</span>
              <span v-if="t.isBuiltin" class="tp-badge">内置</span>
            </button>
          </li>
        </ul>
      </aside>

      <!-- 右：预览 / 编辑。 -->
      <section class="tp-detail">
        <template v-if="draft">
          <label class="tp-field">
            模板名
            <input v-model="draft.name" type="text" autofocus />
          </label>
          <label class="tp-field">
            正文（纯 Markdown）
            <textarea ref="textarea" v-model="draft.content" rows="14" spellcheck="false" />
          </label>
          <!-- 5.2.4：常驻变量列表，点击插入光标处。 -->
          <div class="tp-vars" role="group" aria-label="可插入变量">
            <span class="tp-vars-label">变量：</span>
            <button v-for="v in VARIABLES" :key="v" type="button" class="tp-var" @click="insertVariable(v)">
              {{ v }}
            </button>
          </div>
          <div class="tp-acts">
            <button type="button" class="tp-btn" @click="draft = null">取消</button>
            <button type="button" class="tp-btn primary" @click="save">保存</button>
          </div>
        </template>

        <template v-else-if="active">
          <h2 class="tp-title">
            {{ active.name }}
            <span v-if="active.isBuiltin" class="tp-badge">内置</span>
          </h2>
          <pre class="tp-preview">{{ active.content || '（空白模板）' }}</pre>
          <div class="tp-acts">
            <!--
              【第二十五轮】「用此模板新建」：模板管理页的主操作。

              此前从模板新建只有中间栏顶部那枚模板图标 → 弹选择器一条路；
              在管理页里预览完一个模板，还要回到中间栏再走一次选择器。
              行业口径（Notion 模板库 / VS Code Snippets / Bear 模板）：
              管理页里每个条目都能**直接使用** —— "管理"与"使用"是同页的
              两件事，不是两个页面。

              实现不写第二份：经 `gnote:create-from-template` 事件请外壳
              转发给列表页的 `createFromTemplate`（变量替换、归属当前收窄、
              建完进编辑态全在那一份里），与 `gnote:open-folder` 同惯例。
            -->
            <button type="button" class="tp-btn primary" @click="useTemplate(active)">用此模板新建</button>
            <button type="button" class="tp-btn" @click="startEdit(active)">编辑</button>
            <!--
              【第二十八轮】删除按钮**对内置模板也渲染**。

              原来写的是 `v-if="!active.isBuiltin"`：后端 `DeleteTemplate` 的
              注释明确写着"内置模板同样允许删除（5.15.3 的 CRUD 表未排除它们，
              `is_builtin` 只标记来源）"，前端却把入口藏了 —— 前后端口径不一致。
              而 `ListTemplates` 按 `is_builtin DESC` 排序、页面默认选中第一项，
              于是**一进页面看到的永远是那个没有删除按钮的内置模板**，用户据此
              判断"模板管理没有删除功能"。

              内置模板的后果差异走 `deletePayload` 的文案（删除后不自动重建），
              不在按钮层做区别 —— 藏掉入口只会让人以为功能不存在。
            -->
            <button
              type="button"
              class="tp-btn danger"
              :title="active.isBuiltin ? '删除这份内置模板（重启后不会自动重建）' : '删除模板'"
              @click="confirmDelete = active"
            >
              删除
            </button>
          </div>
        </template>

        <p v-else class="tp-hint">在左侧选择一个模板，或新建一个</p>
      </section>
    </div>

    <!--
      4.12：删除确认走**全局唯一**的 ConfirmDialog（Esc / 焦点陷阱 / 焦点归还 /
      锁滚动都在它里面，页面自造的这四件事一个都没有）。
    -->
    <ConfirmDialog
      :payload="deletePayload"
      @confirm="doDelete"
      @close="confirmDelete = null"
    />
  </main>
</template>

<style scoped>
.tpl {
  display: flex;
  flex-direction: column;
  min-height: 0;
  height: 100%;
  overflow: hidden;
  padding: 16px;
}
.tp-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
}
.tp-head h1 {
  margin: 0;
  font-size: var(--fs-18);
  color: var(--c-text);
}
.tp-new {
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
.tp-new:hover {
  border-color: var(--c-accent);
  color: var(--c-accent);
}
.tp-error {
  color: var(--c-danger);
  font-size: var(--fs-14);
}
.tp-loading {
  color: var(--c-muted);
  font-size: var(--fs-14);
}

.tp-body {
  flex: 1 1 auto;
  min-height: 0;
  display: grid;
  /* 4.2【移动优先】：基础态是单列（窄屏），宽屏才并成两栏。
     原来写的是 `grid-template-columns: 220px 1fr` + `@media (max-width: 720px)`
     反推单列 —— 那是桌面优先，断点方向与 4.2 相反。 */
  grid-template-columns: 1fr;
  grid-template-rows: 160px 1fr;
  gap: 12px;
  margin-top: 12px;
}
.tp-list {
  border: 1px solid var(--c-border);
  border-radius: var(--radius-md);
  background: var(--c-surface);
  overflow-y: auto;
  padding: 8px;
}
.tp-list ul {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
}
.tp-item {
  width: 100%;
  display: flex;
  align-items: center;
  gap: 6px;
  padding: 8px 10px;
  border: 1px solid transparent;
  border-radius: var(--radius-sm);
  background: transparent;
  text-align: left;
  cursor: pointer;
  font-size: var(--fs-14);
  color: var(--c-text);
}
.tp-item:hover {
  background: var(--c-hover);
}
.tp-item.on {
  border-color: var(--c-accent);
  background: var(--c-selected-soft);
}
.tp-item-name {
  flex: 1 1 auto;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.tp-badge {
  flex: 0 0 auto;
  padding: 1px 6px;
  border: 1px solid var(--c-border);
  border-radius: 999px;
  font-size: var(--fs-12);
  color: var(--c-muted);
}

.tp-detail {
  display: flex;
  flex-direction: column;
  gap: 12px;
  min-height: 0;
  overflow-y: auto;
  padding: 16px;
  border: 1px solid var(--c-border);
  border-radius: var(--radius-md);
  background: var(--c-surface);
}
.tp-title {
  display: flex;
  align-items: center;
  gap: 8px;
  margin: 0;
  font-size: var(--fs-16);
  color: var(--c-text);
}
.tp-field {
  display: flex;
  flex-direction: column;
  gap: 4px;
  font-size: var(--fs-14);
  color: var(--c-muted);
}
.tp-field input,
.tp-field textarea {
  min-height: var(--tap-min);
  padding: 8px 10px;
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
  background: var(--c-bg);
  color: var(--c-text);
  font-size: var(--fs-14);
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  resize: vertical;
}
.tp-preview {
  margin: 0;
  flex: 1 1 auto;
  min-height: 120px;
  padding: 12px;
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
  background: var(--c-bg);
  color: var(--c-text);
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  font-size: var(--fs-14);
  line-height: 1.5;
  white-space: pre-wrap;
  word-break: break-word;
  overflow: auto;
}
.tp-vars {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
}
.tp-vars-label {
  font-size: var(--fs-14);
  color: var(--c-muted);
}
.tp-var {
  min-height: var(--tap-min);
  padding: 0 10px;
  border: 1px solid var(--c-border);
  border-radius: 999px;
  background: var(--c-surface);
  color: var(--c-accent);
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  font-size: var(--fs-12);
  cursor: pointer;
}
.tp-var:hover {
  border-color: var(--c-accent);
}
.tp-acts {
  display: flex;
  gap: 8px;
}
.tp-btn {
  min-height: var(--tap-min);
  padding: 0 14px;
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
  background: var(--c-surface);
  color: var(--c-text);
  font-size: var(--fs-14);
  cursor: pointer;
}
.tp-btn.primary {
  border-color: var(--c-accent);
  background: var(--c-accent);
  color: var(--c-on-accent);
}
.tp-btn.danger {
  border-color: var(--c-danger);
  color: var(--c-danger);
}
.tp-btn.danger:hover {
  background: var(--c-danger);
  color: var(--c-on-danger);
}
.tp-hint {
  color: var(--c-muted);
  font-size: var(--fs-14);
}

/*
 * 【第二十五轮】删除 `.tp-mask` / `.tp-dialog` / `.tp-dlg-acts` 三条死规则：
 * 删除确认早在第 5 批就改走全局 ConfirmDialog（4.12：页面不得自造确认框），
 * 自造的这三层遮罩 / 对话框已无任何模板引用。留着就是"下次有人照抄它，
 * 页面级的确认框又回来了"——与第二十三轮删 `.tv-primary` 同一条纪律。
 */

/* 4.2【移动优先】：宽度够了两栏（列表 + 编辑器）。 */
@media (min-width: 721px) {
  .tp-body {
    grid-template-columns: 220px 1fr;
    grid-template-rows: auto;
  }
}

@media (prefers-reduced-motion: reduce) {
  .tp-btn,
  .tp-var,
  .tp-item {
    transition: none;
  }
}
</style>
