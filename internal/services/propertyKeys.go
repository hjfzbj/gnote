package services

// 自定义属性键的**全库清单**（第七十二轮：`GET /api/notes/property-keys`）。
//
// 【为什么需要这个端点】
// 属性面板允许给任意一篇笔记加任意 key-value（`metadata` 是
// `additionalProperties: true`），而看板的分组依据语法 `groupBy=meta:<属性名>`
// 早在 6.5 就支持任意键 —— 但**前端的分组下拉里只写死了 `status` / `priority`
// 两项**。于是用户加的第三个键（比如 `rating`）在属性面板里能填能存，在整个
// 应用里**没有任何地方会用到它**：不是"保存失败"，也不是"看板不支持"，而是
// 根本没有入口可以选到它。这类"填了没用"的空转比报错更伤，因为用户会怀疑
// 自己填错了格式。
//
// 【行业口径】
// Notion 的 database view 里，"分组依据"下拉列的是**这个数据库里真实存在过的
// 属性**（不是一张固定清单）；Obsidian Bases 同理（`groupBy: note.rating`，
// 候选来自 frontmatter 里出现过的键）。共同点是：**候选由数据决定，不由代码
// 写死**。这里照此实现 —— 扫一遍库里出现过的键，按"有多少篇带它"排序。
//
// 【为什么排除保留键】
// `icon` / `cover` / `aliases` / `imageSizes` / `mergedInto` 也在 metadata 里，
// 但它们不是"属性"：各自有专用控件（图标 / 封面 / 别名）、或由服务端在别的
// 动作里写入（合并去向、图片尺寸）。把它们放进分组依据下拉，用户会看到一个
// 叫 `imageSizes` 的列分组，点进去全是附件 uid —— 那是实现细节漏到了界面。
// 这份名单与前端 `RESERVED_METADATA_KEYS` 同口径（那边没有 `mergedInto`，因为
// 它只由服务端写、前端从不展示）。

import (
	"context"
	"database/sql"
	"strings"
)

// PropertyKey 是"库里出现过的一个可分组属性"。
//
// NoteCount 参与排序（用得多的排前面），也直接展示给用户 —— 一个只有 1 篇
// 笔记带有的键，分组出来会是"1 列 + 一堆未分类"，先让人们看到这个数字比
// 选完再发现更好。
type PropertyKey struct {
	Name      string `json:"name"`
	NoteCount int    `json:"noteCount"`
}

// reservedMetadataKeys 是**不是属性**的系统槽位（见文件头注释）。
var reservedMetadataKeys = []string{"icon", "cover", "aliases", "imageSizes", "mergedInto"}

// ListPropertyKeys 扫描全库 metadata，返回可用于 `meta:<属性名>` 分组的键。
//
// 过滤条件（每一条都对应一种"选进去也没用"的键）：
//   - **软删除的笔记不算**：它们在回收站里，不会出现在看板上；
//   - **值必须是标量**（text / integer / real / true / false）：值是数组或对象时
//     分组没有意义 —— `grpExpr` 会把它们统一归到"未分类"，于是下拉里选了它，
//     看板只有一个装满一切的列，看起来像坏了；
//   - **键名必须能被 `ParseGroupBy` 接受**：见下面 `groupableKeyRe`。这一条最容易
//     被忽略 —— 面板允许任意键，但拼进 `json_extract` 路径的键必须是安全字符，
//     列出一个后端会 400 的键，比不列更糟。
func ListPropertyKeys(ctx context.Context, d *sql.DB) ([]PropertyKey, error) {
	// IN 子句按保留键个数动态生成，避免"Go 侧名单改了、SQL 字面量没改"。
	holders := strings.TrimSuffix(strings.Repeat("?,", len(reservedMetadataKeys)), ",")
	args := make([]any, 0, len(reservedMetadataKeys))
	for _, k := range reservedMetadataKeys {
		args = append(args, k)
	}
	q := `
SELECT je.key, COUNT(*) AS cnt
  FROM (SELECT metadata FROM notes
         WHERE deleted_at IS NULL
           AND metadata IS NOT NULL
           AND json_valid(metadata)) AS n,
       json_each(n.metadata) AS je
 WHERE je.type IN ('text','integer','real','true','false')
   AND je.key NOT IN (` + holders + `)
 GROUP BY je.key
 ORDER BY cnt DESC, je.key ASC`
	rows, err := d.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := make([]PropertyKey, 0, 8)
	for rows.Next() {
		var k PropertyKey
		if err := rows.Scan(&k.Name, &k.NoteCount); err != nil {
			return nil, err
		}
		// 分组语法不接受的键直接跳过（见上面的第三条）。
		if !groupableKeyRe.MatchString(k.Name) {
			continue
		}
		out = append(out, k)
	}
	return out, rows.Err()
}
