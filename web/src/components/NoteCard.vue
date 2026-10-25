<script setup lang="ts">
// 4.3.2 笔记卡片。
//
// 卡片是列表的**唯一**渲染单元（卡片 / 列表 / 紧凑三种模式共用本组件，
// 只切换样式类），避免"三种模式各写一份"导致的字段漂移。

import { computed } from 'vue'
import { GripVertical } from '@lucide/vue'
import type { NoteListItem } from '@shared/types'

const props = withDefaults(
  defineProps<{
    note: NoteListItem
    /** card / list / compact —— 4.3.2 三种视图。 */
    mode?: 'card' | 'list' | 'compact'
    /** 4.4.2.5：多选模式下的勾选框。 */
    selectable?: boolean
    selected?: boolean
    /**
     * 【M3 第 4 批 · UI 修复】是否为**当前打开的笔记**。
     *
     * 三栏笔记器的通用约定：中间栏与右侧编辑区是同一份数据的两个视图，
     * 列表里看不出"正在看哪一篇"，用户在两栏之间来回时必须靠标题文字比对。
     */
    current?: boolean
    /** 回收站模式：主操作是"恢复"，不是"打开"。 */
    trash?: boolean
    /** 剩余 N 天自动清理（trash_retain_days - 已过天数）。 */
    remainDays?: number | null
    /**
     * 删除时间（回收站卡片专用，4.3.2："删除时间 + 剩余 N 天"）。
     *
     * 【审查修正 M3.2-R4】此前直接拿 `note.updatedAt` 当删除时间显示。
     * 两个问题：
     *   1. 数值是错的 —— 回收站列表（5.2.2）有专门的 `deletedAt`，
     *      `updatedAt` 只是"最后编辑时间"，二者可以相差数月；
     *   2. 类型是错的 —— `NoteListItem` 里根本没有 deletedAt 字段，
     *      回收站用的是另一个结构 `TrashItem`，字段集不同。
     * 故显式作为独立 prop 传入：传了就显示，没传就不显示"删除时间"这一项，
     * **绝不拿别的字段冒充**（显示错误的日期比不显示更糟）。
     */
    deletedAt?: string | null
    /**
     * 【第三十八轮】每日笔记的**映射日期**（`YYYY-MM-DD`），只有每日笔记列表
     * 会传（后端 `?daily=1` 时多下发一列 `dailyDate`）。
     *
     * 为什么值得在卡片上占一格：每日笔记的标题**允许用户改**（行业口径），
     * 而标题一改，列表里就再没有任何东西说明"这是哪一天"—— 用户把日记改名
     * 成「周报」，时间线上它就成了一篇无名笔记。日期是映射里的客观事实。
     *
     * 与 `deletedAt` 同款分工：传了才显示，没传不占位，**绝不拿 updatedAt
     * 冒充**（那只是"最后编辑时间"，补写旧日记时两者相差数月）。
     */
    dailyDate?: string
    /**
     * 【M3 第 6 批 · 4.3.2 / 4.3.6】左滑 / 右滑**露出**的操作条在哪一侧。
     *
     * 语义是"露出"而不是"执行"：4.3.2 明文"滑动本身不执行任何操作，必须再
     * 点击按钮才执行"。故这里只渲染按钮，动作由 `swipe-action` 上抛给列表页
     * （卡片不知道怎么执行，与 `contextmenu` 同一条分工）。
     *
     *   · `'left'`  左滑 → 删除 / 归档
     *   · `'right'` 右滑 → 置顶 / 收藏
     *
     * 桌面端该 prop 恒为 null —— 滑动是移动端手势，桌面端由右键菜单承担
     * （4.13：手势是快捷方式，菜单等价入口始终存在）。
     */
    swipe?: 'left' | 'right' | null
    /**
     * 【第三十九轮】是否渲染**拖拽把手**（手动排序的起点）。
     *
     * 只有三个条件同时成立时列表页才传 true：排序方式 = 手动排序、不是每日笔记
     * 列表、不在多选态。做成 prop 而不是卡片自己判断，是因为这三个条件的所有权
     * 都在列表页（卡片看不到 sortKey / dailyMode / selectMode），让卡片猜一遍
     * 就会出现"把手在每日笔记里也显示"这类只在特定路径复现的问题。
     *
     * 把手是**唯一的拖拽起点**：卡片本体不响应拖拽（点卡片要能照常打开笔记，
     * 4.3.2 的主路径不能为拖拽让路）。这与看板任务卡的把手是同一条口径
     * （TasksView 的 `.tv-grip`）。
     */
    dragHandle?: boolean
    /**
     * 【第三十九轮】当前拖拽的**落点边**：拖拽者悬停在本卡的上半区 / 下半区。
     *
     * 只表达"松手后会插到哪"，不执行任何操作（与 4.3.2 滑动露按钮同款分工：
     * 过程可见、松手才生效）。null = 本卡不是当前落点。
     */
    dropSide?: 'top' | 'bottom' | null
    /** 【第三十九轮】本卡就是被拖的那张（降低不透明度，与 ghost 配合表意）。 */
    dragging?: boolean
  }>(),
  {
    mode: 'card',
    selectable: false,
    selected: false,
    trash: false,
    remainDays: null,
    deletedAt: null,
    dailyDate: '',
    swipe: null,
    dragHandle: false,
    dropSide: null,
    dragging: false,
  },
)

const emit = defineEmits<{
  (e: 'toggle-select', uid: string): void
  (e: 'restore', uid: string): void
  (e: 'purge', uid: string): void
  /**
   * 【第 15 章审查补录 · 4.4.3.1】桌面端右键菜单的挂载点。
   *
   * 卡片本身**不含任何菜单逻辑**（不知道有哪些操作、也不知道怎么执行）：
   * 只把事件上抛给列表页。理由是 4.4.3.1 的菜单表还要被文件夹树、标签、
   * 预览区图片复用，菜单内容必须由各自的宿主给，卡片只提供"被右键了"这一事实。
   */
  (e: 'contextmenu', ev: MouseEvent): void
  /**
   * 【第 15 章第二轮审查补录 · 4.4.3.1】桌面端多选的两种键鼠组合。
   *
   * `toggle` = Ctrl/Cmd + 点击（逐个增减）；`range` = Shift + 点击（区间选择）。
   * 之所以分成两个事件而不是一个带 mode 参数的：区间选择需要列表页持有
   * **上次点击的锚点**与**当前渲染顺序**，这两样都在列表页，卡片给不出来。
   */
  (e: 'multi-select', uid: string, mode: 'toggle' | 'range'): void
  /**
   * 【M3 第 6 批 · 4.3.2】滑动露出的按钮**被点击**才上报动作。
   *
   * 四个 key 与右键菜单的 `pin` / `favorite` / `archive` / `trash` **逐字相同**，
   * 列表页直接复用 `onMenuSelect` 的同一套实现 —— 手势与菜单是两条入口、
   * 同一个执行体，不存在第二份逻辑（4.13 的"等价入口"落到实处）。
   */
  (e: 'swipe-action', uid: string, key: 'trash' | 'archive' | 'pin' | 'favorite'): void
  /**
   * 【第三十九轮】把手上按下指针 → 开始拖拽（手动排序）。
   *
   * 卡片只报告"哪一篇、哪个指针事件"，状态机（移动 / 命中 / 落点 / 提交）全在
   * 列表页 —— 与 `contextmenu` / `swipe-action` 同一条分工：卡片提供事实，
   * 不提供执行。
   *
   * 为什么在**卡片里**就 `.stop`：列表页把左右滑、长按、下拉刷新三类手势挂在
   * `.list-body` 上（M3.9），它们靠 pointerdown 起手。若让这个事件冒泡出去，
   * 一次拖拽会同时触发滑动露出操作条、长按弹菜单 —— 三类手势与拖拽抢同一次
   * 按下。在这里拦掉，拖拽期间列表页的手势状态机根本不会启动，不需要额外的
   * "拖拽中禁用标志"。
   */
  (e: 'drag-start', uid: string, ev: PointerEvent): void
}>()

/**
 * 4.4.3.1：桌面端多选。
 *
 * 只在**带修饰键**时才拦截 —— 裸点击必须照常跳进笔记（那条路径是列表的主用途，
 * 不能为了多选牺牲它）。
 *
 * `preventDefault` 兼两件事：① 阻止 `router-link` 把页面跳走；② 阻止浏览器
 * 把 Ctrl+点击 解释为"在新标签页打开"。
 */
function onCardClick(e: MouseEvent): void {
  const mod = e.ctrlKey || e.metaKey
  if (!mod && !e.shiftKey) return
  e.preventDefault()
  e.stopPropagation()
  emit('multi-select', props.note.uid, mod ? 'toggle' : 'range')
}

/** 4.3.2：标签最多显示 3 个，超出显示 +N。 */
const MAX_TAGS = 3

const shownTags = computed(() => props.note.tags.slice(0, MAX_TAGS))
const extraTagCount = computed(() => Math.max(0, props.note.tags.length - MAX_TAGS))

/** 4.3.2：封面只在**卡片视图**下作为 16:9 横幅显示；列表 / 紧凑不显示。 */
const showCover = computed(() => props.mode === 'card' && !!props.note.cover)

const coverUrl = computed(() =>
  props.note.cover ? `/api/attachments/${props.note.cover}/content` : '',
)

const badges = computed(() => {
  const out: { key: string; text: string }[] = []
  if (props.note.isPinned) out.push({ key: 'pinned', text: '置顶' })
  if (props.note.isFavorite) out.push({ key: 'favorite', text: '收藏' })
  if (props.note.isArchived) out.push({ key: 'archived', text: '已归档' })
  return out
})

/** 时间显示：同一天内只显示时间，跨年显示年份（列表高密度，长日期会挤掉标题）。 */
const timeText = computed(() => {
  const d = new Date(props.note.updatedAt)
  if (Number.isNaN(d.getTime())) return props.note.updatedAt
  const now = new Date()
  const sameDay = d.toDateString() === now.toDateString()
  if (sameDay) {
    return `${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`
  }
  if (d.getFullYear() === now.getFullYear()) {
    return `${d.getMonth() + 1}月${d.getDate()}日`
  }
  return `${d.getFullYear()}/${d.getMonth() + 1}/${d.getDate()}`
})

const title = computed(() => props.note.title || '未命名')

/**
 * 【第三十八轮】每日笔记卡片的日期角标。
 *
 * **标题就是日期时不显示**（`2026-10-21` 与 `10月21日` 是同一条信息的两种
 * 格式，重复一遍只会让元信息行更吵）；标题被用户改掉时才补上日期 ——
 * 身份不因改名而丢失，这是这个角标存在的全部理由。
 */
const showDailyDate = computed(
  () => props.dailyDate !== '' && props.note.title !== props.dailyDate,
)

/** `2026-10-21` → `10月21日`（跨年带年份，避免时间线里出现两个"10月21日"）。 */
const dailyDateText = computed(() => {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(props.dailyDate)
  if (!m) return props.dailyDate
  const [, y, mo, d] = m
  const year = Number(y)
  const now = new Date().getFullYear()
  const md = `${Number(mo)}月${Number(d)}日`
  return year === now ? md : `${y}年${md}`
})
</script>

<template>
  <!--
    4.4.3.1 桌面端多选：`Ctrl/Cmd + 点击` 逐个选择、`Shift + 点击` 区间选择。

    【第 15 章第二轮审查补录 · M3.5 第 4 批】此前多选只能先点"选择"按钮进入
    多选模式（4.3.2 的移动端路径），桌面端那两种键鼠组合**完全没有实现** ——
    桌面用户在列表上按 Ctrl 点卡片，得到的是"打开笔记"。

    关键取舍：**只在带修饰键时拦截 click**，裸点击照常走 `router-link` 跳转。
    不能为了多选把整张卡片变成按钮 —— 那会牺牲"点标题进笔记"这条主路径。
  -->
  <article
    class="card"
    :class="[
      `card-${mode}`,
      {
        'card-selected': selected,
        'card-current': current,
        'card-swiped-left': swipe === 'left',
        'card-swiped-right': swipe === 'right',
        // 【第三十九轮】手动排序：落点边高亮 + 被拖卡片半透明。
        // 两条都是**过程反馈**，松手才真正改顺序（见 dropSide prop 的说明）。
        'card-drop-top': dropSide === 'top',
        'card-drop-bottom': dropSide === 'bottom',
        'card-dragging': dragging,
      },
    ]"
    :data-uid="note.uid"
    :data-mode="mode"
    @click="onCardClick"
    @contextmenu="$emit('contextmenu', $event)"
  >
    <img v-if="showCover" class="card-cover" :src="coverUrl" alt="" loading="lazy" />

    <div class="card-main" @click="onCardClick">
      <label v-if="selectable" class="card-check">
        <input
          type="checkbox"
          :checked="selected"
          :aria-label="`选择 ${title}`"
          @change="$emit('toggle-select', note.uid)"
        />
      </label>

      <div class="card-head">
        <!--
          【第三十九轮】手动排序的拖拽把手。

          放在标题之前（卡片 / 列表两态同一位置）："排顺序"的入口贴着被排的对象，
          行业通行（Notion 块把手、看板卡把手都在对象左缘）。

          `@pointerdown.stop` 是硬性的：见 emits 处 drag-start 的说明 —— 不拦的话
          一次拖拽会同时触发列表页的滑动 / 长按 / 下拉三类手势。
        -->
        <button
          v-if="dragHandle"
          class="card-grip"
          type="button"
          title="拖动调整顺序"
          aria-label="拖动调整顺序"
          @pointerdown.stop="$emit('drag-start', note.uid, $event)"
        >
          <GripVertical :size="14" aria-hidden="true" />
        </button>
        <span v-if="note.icon" class="card-icon" aria-hidden="true">{{ note.icon }}</span>
        <router-link class="card-title" :to="`/note/${note.uid}`">{{ title }}</router-link>
      </div>

      <!-- 4.3.2：摘要由服务端 substr(前 200) + 剥离标记生成，前端原样显示。 -->
      <!--
        【第十三轮】这里原是 `v-if="mode !== 'compact'"`，而 `Density` 只有
        `'card' | 'list'` 两个值 —— **条件恒真**，`vue-tsc` 报 TS2367。
        两种密度都要显示摘要（列表态是"标题 | 摘要 | 元信息"横向一行中的
        中间列，见 `.card-list .card-excerpt` 的一行截断），故直接无条件渲染。
        密度枚举若将来扩到三个值，再在这里加真实分支，不要留恒真的守卫。
      -->
      <p class="card-excerpt">{{ note.excerpt }}</p>

      <div class="card-meta">
        <span v-if="showDailyDate" class="card-daily">{{ dailyDateText }}</span>
        <span class="card-time">{{ timeText }}</span>
        <span v-for="b in badges" :key="b.key" class="card-badge" :data-kind="b.key">
          {{ b.text }}
        </span>
        <span v-for="t in shownTags" :key="t.id" class="card-tag">{{ t.name }}</span>
        <span v-if="extraTagCount > 0" class="card-tag card-tag-more">+{{ extraTagCount }}</span>
      </div>

      <!-- 4.3.2：回收站卡片显示"删除时间 + 剩余 N 天自动清理"。 -->
      <!-- deletedAt 缺失时只显示剩余天数，不拿 updatedAt 冒充（见 props 说明）。 -->
      <p v-if="trash" class="card-trash">
        <template v-if="deletedAt">删除于 {{ deletedAt.slice(0, 10) }}</template>
        <template v-if="remainDays !== null">
          {{ deletedAt ? ' · ' : '' }}剩余 {{ remainDays }} 天自动清理
        </template>
      </p>
    </div>

    <!--
      4.3.2 / 4.3.6：左滑露出的操作条（删除 / 归档）。

      按钮**不随卡片一起滑动**，而是常驻在卡片被滑开的那一侧 —— 卡片本体靠
      `transform` 位移让位（见下方 CSS），操作条是它的兄弟节点、位置固定。
      这样"滑动"只承担"露出"这一件事，按钮始终可点（手指不需要按住卡片不放）。

      4.5：按钮 48×48（移动端触摸目标下限）；4.13：这些动作与右键菜单逐条对应，
      手势不是唯一路径。
    -->
    <div v-if="swipe === 'left'" class="card-swipe card-swipe-left" role="group" aria-label="滑动操作">
      <button
        class="card-swipe-btn card-swipe-danger"
        type="button"
        @click.stop="emit('swipe-action', note.uid, 'trash')"
      >
        删除
      </button>
      <button
        class="card-swipe-btn"
        type="button"
        @click.stop="emit('swipe-action', note.uid, 'archive')"
      >
        归档
      </button>
    </div>
    <!-- 右滑：置顶 / 收藏。 -->
    <div v-if="swipe === 'right'" class="card-swipe card-swipe-right" role="group" aria-label="滑动操作">
      <button
        class="card-swipe-btn"
        type="button"
        @click.stop="emit('swipe-action', note.uid, 'pin')"
      >
        {{ note.isPinned ? '取消置顶' : '置顶' }}
      </button>
      <button
        class="card-swipe-btn"
        type="button"
        @click.stop="emit('swipe-action', note.uid, 'favorite')"
      >
        {{ note.isFavorite ? '取消收藏' : '收藏' }}
      </button>
    </div>

    <!-- 4.3.2：回收站主操作是"恢复"与"彻底删除"，不是"打开"。 -->
    <div v-if="trash" class="card-actions">
      <button class="card-btn" type="button" @click="$emit('restore', note.uid)">恢复</button>
      <button class="card-btn card-btn-danger" type="button" @click="$emit('purge', note.uid)">
        彻底删除
      </button>
    </div>
  </article>
</template>

<style scoped>
.card {
  display: flex;
  flex-direction: column;
  background: var(--c-surface);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
  overflow: hidden;
  /*
   * 【M3 第 6 批 · 4.3.2】滑动操作条是 `.card` 内的**绝对定位**兄弟节点，
   * 卡片必须有定位上下文，否则它会相对更外层的祖先定位、飘到列表别处。
   */
  position: relative;
}

/* ── 4.3.2 / 4.3.6：左滑 / 右滑露出的操作条 ──────────────────────────── */

/*
 * 位移量写死 `--swipe-w`（56×2 = 112px）：让位宽度与操作条宽度是**同一个数**，
 * 写成两个字面量必然漂移（露出一半或露出过多空白）。
 */
.card {
  --swipe-w: 112px;
}
.card-swipe {
  position: absolute;
  top: 0;
  bottom: 0;
  display: flex;
  align-items: stretch;
  z-index: 1;
}
.card-swipe-left {
  right: 0;
}
.card-swipe-right {
  left: 0;
}
/*
 * 4.5：移动端触摸目标 ≥ 48×48；宽度取 56（两个按钮共 112，与 --swipe-w 一致）。
 * 只位移 transform（合成层），不动 margin / width —— 后者会让整列重排。
 */
.card-swipe-btn {
  flex: 0 0 56px;
  min-width: 56px;
  height: 100%;
  min-height: 48px;
  display: flex;
  align-items: center;
  justify-content: center;
  border: 0;
  font-size: var(--fs-14);
  /*
   * 【第三十六轮】写死的 `#fff` 换成 `--c-on-accent`。
   *
   * 深色三套的 accent 是**亮色**（如 midnight #4493f8、espresso #e8a33d），
   * 白字铺上去只有 2.9–1.9:1，滑动露出的"置顶 / 收藏"字样几乎看不见。
   * `--c-on-accent` 在深色主题里是深字（#0d1117 / #211e1a），逐套验算 ≥ 4.5:1。
   */
  color: var(--c-on-accent);
  background: var(--c-accent);
  cursor: pointer;
}
.card-swipe-danger {
  background: var(--c-danger);
  color: var(--c-on-danger);
}
.card-swiped-left .card-main {
  transform: translateX(calc(-1 * var(--swipe-w)));
}
.card-swiped-right .card-main {
  transform: translateX(var(--swipe-w));
}
.card-main {
  transition: transform 160ms cubic-bezier(0.4, 0, 0.2, 1);
}
/* 4.6 / 4.13：`prefers-reduced-motion` 下不做位移。 */
@media (prefers-reduced-motion: reduce) {
  .card-main {
    transition: none;
  }
}

/*
 * 4.3.2 三态视图。**三者必须有各自的规则，不得共用同一条选择器**。
 *
 * 【审查修正 M3.2-R22】原实现把 `.card-list` 与 `.card-compact` 写成**同一条规则**，
 * 于是两种视图渲染结果完全相同（实测现象：切到"紧凑"只少了摘要，其余与"列表"一样）。
 * 这违反了 4.3.2"三种视图"的语义 —— 用户切换后看不到任何变化，会以为切换失效。
 *
 * 另修两处叠加问题：
 * ① `.card` 在**没有封面时只有 `.card-main` 一个子元素**，此时 `flex-direction`
 *    在 row / column 之间切换**不产生任何视觉差异**（单子元素的排布方向无从体现）。
 *    因此三态的区分必须落在 padding / 边框 / 字号 / 摘要行数上，不能只靠方向；
 * ② `.card-main` 自带 padding，列表 / 紧凑若再给 `.card` 加 padding 会**内边距翻倍**
 *    （实测现象："列表的框框的内边距更大"）。故这两态把 `.card-main` 的 padding 归零，
 *    由外层统一控制。
 */

/*
 * 卡片：竖排 —— 标题 / 摘要 / 元信息各占一行，有边框圆角与背景，封面为顶部横幅。
 *
 * 【M3 第 4 批 · UI 修复】卡片与列表的差异必须落在**结构**上，只改内边距等于
 * 没改（实测反馈："卡片和列表的呈现样式完全一致，差别仅在内边距"）。
 * 卡片态的四条结构特征，缺一不可：
 *   ① 竖排三行（标题 / 摘要 / 元信息）；
 *   ② 有卡片框、圆角、与页面底色不同的表面色；
 *   ③ 摘要**两行**截断（列表只有一行）；
 *   ④ 有封面时封面是顶部 16:9 横幅（列表态不显示封面，只显示图标）。
 */
.card-card {
  flex-direction: column;
}
/* 卡片态的摘要是"预览"，两行；列表态被压成一行（见 .card-list 的覆写）。 */
.card-card .card-excerpt {
  -webkit-line-clamp: 2;
  line-clamp: 2;
}

/*
 * 列表：**横向一行** —— [标题] [摘要] [时间·徽标·标签]，只有底部一条分隔线，
 * **无卡片框、无背景**。
 *
 * 差异必须落在**结构**上（横排 vs 竖排、有无边框背景），不能只改内边距 ——
 * 只改 padding / radius 时两种视图在用户眼里仍然是"同一种卡片"。
 */
.card-list {
  flex-direction: row;
  align-items: center;
  background: transparent;
  border: none;
  border-bottom: 1px solid var(--c-border);
  border-radius: 0;
  padding: var(--sp-2) var(--sp-3);
}

.card-list .card-main {
  flex-direction: row;
  align-items: center;
  gap: var(--sp-3);
  padding: 0;
}

.card-list .card-excerpt {
  -webkit-line-clamp: 1;
  line-clamp: 1;
  flex: 1;
  min-width: 0;
}

/* 列表行的标题降一档（16 → 14）：卡片态标题是"封面下的主标题"，列表态是
 * 一行里的第一列，字号再大就与摘要、元信息抢权重。 */
.card-list .card-title {
  font-size: var(--fs-14);
  font-weight: 500;
}

/* 元信息推到行尾 —— 列表行的通行排布，也是"横排"最直观的证据。 */
.card-list .card-meta {
  margin-left: auto;
  /*
   * 【M3 第 4 批 · 响应式审查】由 `flex: none` 改为**可收缩**。
   *
   * 列表态是横排单行（标题 / 摘要 / 时间·徽标·标签）。`flex: none` 意味着 meta
   * 按 max-content 定宽、拒绝收缩 —— 在 840–1080px 的双栏下中间栏只有 280px，
   * 容器宽 248px，而 meta 可能含"时间 + 2 个徽标 + 3 个标签"（约 200px）；
   * 剩下 48px 要塞标题与摘要，标题被挤成两三个字、摘要直接消失。
   * 改为 `0 1 auto` + `overflow:hidden` 后，meta 让位于标题与摘要，
   * 极端情况下自身截断 —— 主信息（标题）优先，这是列表态的通则。
   */
  flex: 0 1 auto;
  min-width: 0;
  overflow: hidden;
}

/* ── 多选选中态 ──────────────────────────────────────────────────────────
 *
 * 【黑白配色】成片选中用"浅底 + 黑描边"，不用强调色实心底：
 * 选中可能一次覆盖几十行，实心黑底会把整屏变成黑白块，正文反而看不见。
 * 单行选中仍然可辨（底变深一档 + 描边转黑），且与"当前打开的笔记"的高亮
 * 方式不冲突（后者用左侧 2px 竖线，见 .card-current）。
 */
.card-selected {
  background: var(--c-selected-soft);
  border-color: var(--c-accent);
}

/*
 * 【M3 第 4 批 · UI 修复】**当前打开的笔记**在列表里的高亮。
 *
 * 三栏笔记器的通用约定：中间栏与右侧编辑区是同一份数据的两个视图，
 * 列表里看不出"正在看哪一篇"，用户在两栏之间来回时必须靠标题文字比对。
 *
 * 用**左侧一条 2px 竖线**而不是整行底色：底色会与"多选选中"（--c-selected-soft）
 * 撞在一起，两种状态同时出现时（选中若干篇、当前篇在其中）无法分辨；
 * 竖线是独立的视觉通道，与选中底色可以叠加而不冲突。
 */
.card-current {
  box-shadow: inset 2px 0 0 var(--c-accent);
}

/* ── 【第三十九轮】手动排序：把手 / 落点线 / 拖拽中态 ──────────────────────
 *
 * 三件套的分工（与 4.3.2 滑动露按钮同一原则：**过程可见、松手才生效**）：
 *   · 把手 = 起点，只在"手动排序 + 非每日笔记 + 非多选"时渲染（prop 由列表页判）；
 *   · 落点线 = 悬停上半区 / 下半区各一条 3px 强调线，预告"松手后插到哪"；
 *   · 半透明 = 被拖的那一张让位，配合跟随光标的 ghost（ghost 在列表页）。
 */

/*
 * 把手：24×24 的图标按钮，**无底无框**，悬停才出一层浅底。
 *
 * 不用 `--tap-min`（36/48）：把手是**鼠标优先**的精密操作（4.5 的触摸下限
 * 面向"手指直接点的目标"），48px 会把 320px 中间栏里的标题挤走；触摸用户
 * 的等价入口是右键 / 长按菜单里的「上移一位 / 下移一位」（4.13），不靠把手。
 */
.card-grip {
  flex: 0 0 auto;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 24px;
  height: 24px;
  padding: 0;
  border: 0;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--c-muted);
  cursor: grab;
  /*
   * 4.3.6 明文：**拖拽类手势必须设 `touch-action: none`**，否则移动端浏览器
   * 会把纵向拖动判成滚动、把手永远拖不出第一步（看板把手同款，实测过）。
   * 注意只设在把手上，卡片本体仍是 `auto` —— 列表的滚动不能被拖拽废掉。
   */
  touch-action: none;
  /* 拖动时不要选中文字：触屏长按会弹原生选区工具栏，盖住 ghost。 */
  user-select: none;
  -webkit-user-select: none;
}
.card-grip:hover {
  color: var(--c-text);
  background: var(--c-hover);
}
.card-grip:active {
  cursor: grabbing;
}

/*
 * 落点线：3px 强调色，贴在被悬停卡片的顶边 / 底边。
 *
 * 用 `::before` / `::after` 而不是插一个真实元素：不占布局、不参与 flex 计算，
 * 也不会在 DOM 里多出一个可能干扰 `elementFromPoint` 命中测试的节点
 * （命中测试要找到 `.card` 才能算 uid，多一层包裹不会影响 closest，但少一层
 * 就少一分风险）。`pointer-events: none` 同理。
 *
 * `z-index: 2` 压过 `.card-swipe`（z-index 1）：两态不会同时出现（把手只在
 * 非多选 + 手动排序下渲染，滑动是移动端手势），但层级仍应明确。
 */
.card-drop-top::before,
.card-drop-bottom::after {
  content: '';
  position: absolute;
  left: 0;
  right: 0;
  height: 3px;
  background: var(--c-accent);
  z-index: 2;
  pointer-events: none;
}
.card-drop-top::before {
  top: 0;
}
.card-drop-bottom::after {
  bottom: 0;
}

/* 被拖的那张让位：0.4 是"仍在原处、但已不算数"的观感，再低就看不清原文。 */
.card-dragging {
  opacity: 0.4;
}

/* 4.6 / 4.13：reduced-motion 不影响这里（三条规则都不含动画），留空说明理由。 */

/*
 * 紧凑：单行更密 —— [标题] [元信息]，无摘要、无边框、无背景、小字号。
 *
 * 与列表的**可观察差异**：字号更小、行高更矮、无底部分隔线、无摘要。
 * 仅"少一条线 + 少一行摘要"不足以让用户确认切换生效，故字号与垂直密度
 * 也必须不同。
 */
.card-compact {
  flex-direction: row;
  align-items: center;
  background: transparent;
  border: none;
  border-radius: 0;
  padding: 2px var(--sp-3);
  font-size: var(--fs-12);
}

.card-compact .card-main {
  flex-direction: row;
  align-items: center;
  gap: var(--sp-2);
  padding: 0;
}

.card-compact .card-title {
  font-size: var(--fs-14);
}

.card-compact .card-meta {
  margin-left: auto;
  flex: none;
}

/* 4.3.2：封面 16:9 居中裁剪，仅卡片视图。 */
.card-cover {
  width: 100%;
  aspect-ratio: 16 / 9;
  object-fit: cover;
  display: block;
  background: var(--c-bg);
}

.card-main {
  display: flex;
  flex-direction: column;
  gap: var(--sp-2);
  padding: var(--sp-3);
  min-width: 0;
  flex: 1;
}

.card-head {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  min-width: 0;
}

.card-icon {
  flex: none;
  font-size: var(--fs-16);
}

.card-title {
  font-size: var(--fs-16);
  font-weight: 600;
  color: var(--c-text);
  text-decoration: none;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.card-excerpt {
  margin: 0;
  font-size: var(--fs-14);
  color: var(--c-muted);
  display: -webkit-box;
  -webkit-line-clamp: 2;
  line-clamp: 2;
  -webkit-box-orient: vertical;
  overflow: hidden;
}

.card-meta {
  display: flex;
  flex-wrap: wrap;
  gap: var(--sp-2);
  align-items: center;
  font-size: var(--fs-12);
  color: var(--c-muted);
}

/*
 * 【第三十八轮】每日笔记的日期角标。
 *
 * 用**文字色**而不是徽章描边：徽章（置顶 / 收藏 / 已归档）表达的是"这篇被打了
 * 什么标记"，日期不是标记而是**身份**，混在同一串描边块里会被读成又一个状态。
 * 日期排在该行最前 —— 它是这一行"是谁"的答案，时间只是"什么时候改的"。
 */
.card-daily {
  color: var(--c-text);
  font-variant-numeric: tabular-nums;
}

.card-badge {
  padding: 0 var(--sp-2);
  border-radius: var(--radius-sm);
  border: 1px solid var(--c-border);
}

.card-badge[data-kind='pinned'] {
  color: var(--c-accent);
  border-color: var(--c-accent);
}

.card-badge[data-kind='archived'] {
  color: var(--c-warning);
  border-color: var(--c-warning);
}

.card-tag {
  padding: 0 var(--sp-2);
  border-radius: var(--radius-sm);
  background: var(--c-bg);
}

.card-trash {
  margin: 0;
  font-size: var(--fs-12);
  color: var(--c-danger);
}

.card-actions {
  display: flex;
  gap: var(--sp-2);
  padding: var(--sp-3);
  border-top: 1px solid var(--c-border);
}

.card-btn {
  padding: var(--sp-1) var(--sp-3);
  font-size: var(--fs-14);
  color: var(--c-text);
  background: var(--c-surface);
  border: 1px solid var(--c-border);
  border-radius: var(--radius-sm);
}

.card-btn-danger {
  color: var(--c-danger);
  border-color: var(--c-danger);
}
</style>
