<script setup lang="ts">
// 4.3.2 笔记卡片。
//
// 卡片是列表的**唯一**渲染单元（卡片 / 列表 / 紧凑三种模式共用本组件，
// 只切换样式类），避免"三种模式各写一份"导致的字段漂移。

import { computed } from 'vue'
import type { NoteListItem } from '@shared/types'
import { coverUrl } from '../metadata/cover'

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

/**
 * 封面地址。
 *
 * 【第六十八轮】`note.cover` 是**附件 uid**（`metadata.cover` 的新口径），
 * 这里不再手写拼串，统一交给 `coverUrl()` —— 它同时兼容历史数据里存的整条路径
 * `/api/attachments/<uid>/content`。原来手拼 `/api/attachments/${cover}/content`
 * 遇到历史数据会拼出两层前缀，图片静默 404（`<img>` 不会报错，只是一片空白），
 * 这正是"上传了封面但列表里看不到"的直接原因。
 */
const coverSrc = computed(() => coverUrl(props.note.cover))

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
      },
    ]"
    :data-uid="note.uid"
    :data-mode="mode"
    @click="onCardClick"
    @contextmenu="$emit('contextmenu', $event)"
  >
    <img v-if="showCover" class="card-cover" :src="coverSrc" alt="" loading="lazy" />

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
 * 列表：**两行式** —— 第一行「标题 ……… 时间」，第二行「摘要」，底部一条分隔线，
 * 无卡片框、无圆角、无背景。
 *
 * 【第六十九轮重做】此前是"标题 | 摘要 | 元信息"横向挤一行，问题是**没有层级**：
 * 三个字段同一基线上平铺，标题被压成 2–3 个字、摘要消失、右列的标签宽度逐行
 * 不同导致整列参差 —— 看起来像一张没画好线的表格，不像列表。
 *
 * 行业口径（Obsidian 的 list view、Notion 的 List view、Apple Notes、Bear）一致
 * 是**两行**：标题独占第一行（主信息、可扫读），摘要另起一行做次要信息，时间
 * 右对齐在同一视线上。行高 56–64px，行间用极淡的分隔线，悬停整行变色。
 *
 * 差异必须落在**结构**上（banner / 两行 / 分隔线），不能只改内边距 —— 只改
 * padding 时两种视图在用户眼里仍然是"同一种卡片"。
 */
.card-list {
  display: block;
  background: transparent;
  border: none;
  border-bottom: 1px solid var(--c-border);
  border-radius: 0;
  padding: 0;
  transition: background-color 120ms ease;
}

/* 悬停整行变色（列表视图的通行反馈：列表行是"可点的一行"，不是"一张卡"）。 */
.card-list:hover {
  background: var(--c-hover);
}

/*
 * 两行两列：左列吃剩余宽度，右列放时间 / 徽标（宽度按内容，右对齐）。
 *
 * 用 `grid-template-areas` 而不是自动流：`.card-main` 里还有「多选勾选框」与
 * 「回收站的删除说明」两个可选子元素，自动流会把它们插到不该在的格子里。
 */
.card-list .card-main {
  display: grid;
  grid-template-columns: minmax(0, 1fr) auto;
  grid-template-rows: auto auto auto;
  grid-template-areas:
    'head meta'
    'excerpt meta'
    'trash meta';
  column-gap: var(--sp-3);
  row-gap: 2px;
  align-items: center;
  padding: var(--sp-3) var(--sp-4);
}

/* 多选态：勾选框靠左独立摆放，不参与两行的排布。 */
.card-list .card-check {
  position: absolute;
  left: var(--sp-3);
  top: 50%;
  transform: translateY(-50%);
}
.card-list:has(.card-check) .card-main {
  padding-left: calc(var(--sp-4) + 24px);
}

.card-list .card-head {
  grid-area: head;
  min-width: 0;
}

.card-list .card-excerpt {
  grid-area: excerpt;
  min-width: 0;
  -webkit-line-clamp: 1;
  line-clamp: 1;
  /* 列表态摘要降**两档**到 12px：它是次要信息，与标题拉不开档位就会两行等重，
   * 用户扫读时眼睛没有落点。字号阶梯只有 12/14/16…（不为此新增 13，阶梯本身
   * 就是设计要求）。 */
  font-size: var(--fs-12);
}

.card-list .card-meta {
  grid-area: meta;
  justify-self: end;
  margin-left: 0;
  flex-wrap: nowrap;
  /*
   * 右列**只放时间与状态徽标**，不放标签。
   *
   * 标签是变长内容（"工作" vs "2026 年度规划"），逐行宽度不同会让右列边缘
   * 参差 —— 这正是"丑"的主因。行业里 Obsidian 的 "Show tags in list" 默认
   * 是**关**的，Notion / Apple Notes 的列表也不显示标签：列表负责"定位"，
   * 标签在卡片视图和属性面板里看。
   */
}

.card-list .card-tag {
  display: none;
}

.card-list .card-trash {
  grid-area: trash;
}

/* 列表行的标题降一档（16 → 14）：卡片态标题是"封面下的主标题"，列表态是
 * 一行里的第一列，字号再大就与摘要、元信息抢权重。 */
.card-list .card-title {
  font-size: var(--fs-14);
  font-weight: 500;
}

/* 列表行的图标做小一档，避免 emoji 把行高撑起来。 */
.card-list .card-icon {
  font-size: var(--fs-14);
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
