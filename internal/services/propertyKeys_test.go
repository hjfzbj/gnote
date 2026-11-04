package services

// 自定义属性键清单的回归测试（第七十二轮）。
//
// 端点 `GET /api/notes/property-keys` 的**唯一用途**是给看板的"分组依据"
// 下拉提供候选，所以它错了的表现不是报错，而是"下拉里出现了选了没用的键"或
// "用户明明加过这个属性，下拉里却没有"。两类都不会抛异常，只能靠断言钉住：
//
//  1. 出现过的自定义键按"篇数"降序列出；
//  2. 系统保留键（icon/cover/aliases/imageSizes/mergedInto）**不出现**；
//  3. 回收站里的笔记不计入；
//  4. 值是 null / 数组 / 对象的键**不出现**（分组只会得到一列"未分类"）；
//  5. 分组语法不接受的键（含 `.` `'` 空格）**不出现**（列出来就是点不动的）；
//  6. 放宽后的 `groupableKeyRe` 真的能拼进 `json_extract` 路径取到值 ——
//     这一条是"支持中文键"的唯一证据：正则通过了但 SQLite 取不出来的话，
//     看板会安静地全员落进"未分类"。

import (
	"context"
	"database/sql"
	"encoding/json"
	"testing"

	"notes/internal/db"
)

func propTestDB(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()
	ctx := context.Background()
	st, err := db.OpenWithMigrations(ctx, t.TempDir())
	if err != nil {
		t.Fatalf("临时库启动失败：%v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return ctx, st.DB
}

// insertMeta 插一篇带 metadata 的笔记（json 为 nil 时写 NULL，用来验"没有 metadata"）。
func insertMeta(t *testing.T, ctx context.Context, d *sql.DB, uid string, meta any, deleted bool) {
	t.Helper()
	var raw any
	if meta != nil {
		b, err := json.Marshal(meta)
		if err != nil {
			t.Fatalf("序列化 metadata 失败：%v", err)
		}
		raw = string(b)
	}
	var deletedAt any
	if deleted {
		deletedAt = "2026-11-01T00:00:00Z"
	}
	if _, err := d.ExecContext(ctx,
		`INSERT INTO notes (uid, title, content, metadata, deleted_at, created_at, updated_at)
		 VALUES (?, ?, '', ?, ?, ?, ?)`,
		uid, uid, raw, deletedAt, propNow, propNow); err != nil {
		t.Fatalf("插入 %s 失败：%v", uid, err)
	}
}

const propNow = "2026-11-01T12:00:00Z"

func keyCount(t *testing.T, keys []PropertyKey, name string) (int, bool) {
	t.Helper()
	for _, k := range keys {
		if k.Name == name {
			return k.NoteCount, true
		}
	}
	return 0, false
}

func TestListPropertyKeys(t *testing.T) {
	ctx, d := propTestDB(t)

	insertMeta(t, ctx, d, "a", map[string]any{"rating": 5, "status": "todo", "icon": "📕"}, false)
	insertMeta(t, ctx, d, "b", map[string]any{"rating": 3, "status": "done"}, false)
	insertMeta(t, ctx, d, "c", map[string]any{"评分": "高", "cover": "u1"}, false)
	// 回收站：任何键都不该被它计数
	insertMeta(t, ctx, d, "d", map[string]any{"rating": 1, "ghost": "x"}, true)
	// 标量以外：null / 数组 / 对象
	insertMeta(t, ctx, d, "e", map[string]any{"nul": nil, "arr": []string{"a"}, "obj": map[string]any{"k": 1}}, false)
	// 分组语法不接受：含点 / 单引号 / 空格
	insertMeta(t, ctx, d, "f", map[string]any{"my.key": 1, "bad'quote": 1, "with space": 1}, false)
	// 空 metadata（列是 NOT NULL，缺省就是 `{}`）
	insertMeta(t, ctx, d, "g", map[string]any{}, false)

	keys, err := ListPropertyKeys(ctx, d)
	if err != nil {
		t.Fatalf("ListPropertyKeys 失败：%v", err)
	}

	// ① 篇数正确，且按篇数降序（rating 2 篇 > status 2 篇 同级时按键名，评分 1 篇）
	if n, ok := keyCount(t, keys, "rating"); !ok || n != 2 {
		t.Fatalf("rating 应为 2 篇，实际 %d（存在=%v），全部=%+v", n, ok, keys)
	}
	if n, ok := keyCount(t, keys, "status"); !ok || n != 2 {
		t.Fatalf("status 应为 2 篇，实际 %d（存在=%v）", n, ok)
	}
	for i := 1; i < len(keys); i++ {
		if keys[i-1].NoteCount < keys[i].NoteCount {
			t.Fatalf("必须按篇数降序，实际 %+v", keys)
		}
	}

	// ② 保留键不出现
	for _, r := range reservedMetadataKeys {
		if _, ok := keyCount(t, keys, r); ok {
			t.Fatalf("保留键 %q 不该出现在候选里：%+v", r, keys)
		}
	}

	// ③ 回收站里的键不出现
	if _, ok := keyCount(t, keys, "ghost"); ok {
		t.Fatalf("回收站笔记的键不该出现：%+v", keys)
	}

	// ④ 非标量值不出现
	for _, k := range []string{"nul", "arr", "obj"} {
		if _, ok := keyCount(t, keys, k); ok {
			t.Fatalf("值为 null / 数组 / 对象的键 %q 不该出现（分组只会得到未分类）", k)
		}
	}

	// ⑤ 分组语法不接受的键不出现
	for _, k := range []string{"my.key", "bad'quote", "with space"} {
		if _, ok := keyCount(t, keys, k); ok {
			t.Fatalf("键 %q 无法拼进 json_extract 路径，不该出现", k)
		}
	}

	// ⑥ 中文键出现（放宽正则的目的），并且真的能从 JSON 路径取到值
	if _, ok := keyCount(t, keys, "评分"); !ok {
		t.Fatalf("中文键「评分」应被列出：%+v", keys)
	}
	var got string
	if err := d.QueryRowContext(ctx,
		`SELECT CAST(json_extract(metadata, '$.评分') AS TEXT) FROM notes WHERE uid = 'c'`,
	).Scan(&got); err != nil {
		t.Fatalf("json_extract 取中文键失败：%v", err)
	}
	if got != "高" {
		t.Fatalf("中文键取值应为「高」，实际 %q", got)
	}
}

// TestGroupableKeyRe 钉住"哪些键名可以当分组依据"。
//
// 正向是"用户会写的键"（含中文与连字符）；反向全是**不会报错、只会静默分组为空**
// 的字符 —— 这类缺陷最难归因，必须在进 SQL 之前拦掉。
func TestGroupableKeyRe(t *testing.T) {
	ok := []string{"rating", "status", "priority", "my_key", "my-key", "评分", "优先级2", "a"}
	for _, s := range ok {
		if !groupableKeyRe.MatchString(s) {
			t.Fatalf("%q 应被接受", s)
		}
	}
	bad := []string{"", "my.key", "a'b", `a"b`, "a b", "a[b]", `a\b`, "a\nb"}
	for _, s := range bad {
		if groupableKeyRe.MatchString(s) {
			t.Fatalf("%q 不该被接受（会拼进 json_extract 路径或 SQL 字面量）", s)
		}
	}
	// 长度按 rune 计：32 个汉字合法，33 个不合法
	if !groupableKeyRe.MatchString("字字字字字字字字字字字字字字字字字字字字字字字字字字字字字字字字") {
		t.Fatal("32 个汉字应合法（正则按 rune 计数）")
	}
	if groupableKeyRe.MatchString("字字字字字字字字字字字字字字字字字字字字字字字字字字字字字字字字字") {
		t.Fatal("33 个汉字应超长")
	}
	// ParseGroupBy 与正则同口径
	if _, ae := ParseGroupBy("meta:评分"); ae != nil {
		t.Fatalf("ParseGroupBy 应接受中文属性名，实际 %v", ae)
	}
	if _, ae := ParseGroupBy("meta:my-key"); ae != nil {
		t.Fatalf("ParseGroupBy 应接受连字符，实际 %v", ae)
	}
	if _, ae := ParseGroupBy("meta:my.key"); ae == nil {
		t.Fatal("ParseGroupBy 必须拒绝含点的属性名")
	}
}
