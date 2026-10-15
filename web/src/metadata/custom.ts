// 4.4.2.5 属性面板的「自定义属性」（key-value 列表）。
//
// `metadata` 的 JSON Schema 是 `additionalProperties: true`，即"除已声明的键之外
// 任意键值对"——看板按 `meta:<属性名>` 分组（5.15 / 4.10）依赖的就是这些任意键。
//
// 难点在于**区分"自定义属性"与"面板自己管的键"**：图标 / 封面 / 别名 / 图片尺寸
// 同样存在 metadata 里，但它们在面板上有各自的专用控件。若把它们一并列进
// "自定义属性"列表，用户改了图标会看到一个莫名其妙的 `icon` 行，改一行等于改两处。

/** 由面板专用控件持有、**不**出现在自定义属性列表里的保留键。 */
export const RESERVED_METADATA_KEYS = ['icon', 'cover', 'aliases', 'imageSizes'] as const

export interface CustomProp {
  key: string
  value: string
}

/** metadata 的原始形态（后端是 json.RawMessage，解析失败时退化为 null）。 */
export type Metadata = Record<string, unknown> | null

function isPlainObject(v: unknown): v is Record<string, unknown> {
  return typeof v === 'object' && v !== null && !Array.isArray(v)
}

/** 把任意值规范成 metadata 对象（null / 非对象 → 空对象）。 */
export function normalizeMetadata(v: unknown): Record<string, unknown> {
  return isPlainObject(v) ? { ...v } : {}
}

/** 取出自定义属性（排除保留键），按 key 升序——顺序稳定，用户才好找。 */
export function customPropsOf(metadata: Metadata): CustomProp[] {
  const m = normalizeMetadata(metadata)
  const out: CustomProp[] = []
  for (const k of Object.keys(m)) {
    if (!isEditableKey(m, k)) continue
    out.push({ key: k, value: String(m[k]) })
  }
  out.sort((a, b) => (a.key < b.key ? -1 : a.key > b.key ? 1 : 0))
  return out
}

/**
 * 某个键是否出现在"自定义属性"列表里（即可被面板行内编辑）。
 *
 * 与 `customPropsOf` 的过滤条件**必须逐字一致** —— 两个函数一个负责"显示"、
 * 一个负责"写回"，条件不一致就会把用户看不见的键静默删掉（数据丢失）。
 * 判定：非保留键、值非 null/undefined、值不是对象/数组。
 */
function isEditableKey(m: Record<string, unknown>, k: string): boolean {
  if ((RESERVED_METADATA_KEYS as readonly string[]).includes(k)) return false
  const v = m[k]
  return v !== null && v !== undefined && typeof v !== 'object'
}

/**
 * 把自定义属性列表合并回 metadata。
 *
 * **只改可编辑的自定义键，其余键原样带回** —— 若按"白名单只保留保留键"的
 * 写法合并，用户在面板上"改个自定义属性"会顺手把两类东西弄丢，且没有任何提示：
 *   ① 嵌套对象 / 数组值的键（`customPropsOf` 不展示它们，但它们可能是别的
 *      功能写在 metadata 里的配置）；
 *   ② 值为 null 的键。
 *
 * 空 key 直接丢弃：JSON 允许空串键，但它既无法被看板的 `meta:` 语法引用，
 * 也会让输入框看起来是"一行没有名字的属性"。
 *
 * 不变量（有单测钉住）：`mergeCustomProps(m, customPropsOf(m))` 与 `m`
 * 在可编辑键上逐键相等，且**不丢弃任何不可编辑键**。
 */
export function mergeCustomProps(metadata: Metadata, props: CustomProp[]): Record<string, unknown> {
  const src = normalizeMetadata(metadata)
  const out: Record<string, unknown> = { ...src }
  for (const k of Object.keys(out)) {
    if (isEditableKey(out, k)) delete out[k]
  }
  for (const p of props) {
    const key = p.key.trim()
    if (!key) continue
    const orig = src[key]
    // 值没变时**保留原始类型**：面板是文本编辑，数字 1 经 String() 会变成
    // '1'，若无脑写回，"只改另一个属性"就会把没动过的 1 悄悄改成 '1' ——
    // 看板按 `meta:<名>` 分组、以及任何后续消费方看到的类型都变了。
    // 文本确实被用户改过时，以用户输入为准（就是字符串）。
    out[key] = orig !== null && orig !== undefined && String(orig) === p.value ? orig : p.value
  }
  return out
}

/** 取一个 metadata 键（带类型收窄），缺失时返回 fallback。 */
export function metaString(metadata: Metadata, key: string): string {
  const v = normalizeMetadata(metadata)[key]
  return typeof v === 'string' ? v : ''
}

/** 别名是一行一个（4.4.2.5："多行输入"），参与 FTS 的 aliases 列与提及匹配。 */
export function aliasesOf(metadata: Metadata): string[] {
  const v = normalizeMetadata(metadata)['aliases']
  if (Array.isArray(v)) return v.filter((x) => typeof x === 'string' && x.trim() !== '')
  if (typeof v === 'string') return v.split('\n').map((s) => s.trim()).filter(Boolean)
  return []
}

/** 把别名数组写回 metadata（空数组时**删除该键**，而不是留下一个空数组）。 */
export function withAliases(metadata: Metadata, aliases: string[]): Record<string, unknown> {
  const out = normalizeMetadata(metadata)
  const list = aliases.map((s) => s.trim()).filter(Boolean)
  if (list.length === 0) delete out['aliases']
  else out['aliases'] = list
  return out
}
