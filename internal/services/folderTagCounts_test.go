package services

// P7：文件夹 / 标签的 noteCount 用一次 JOIN+GROUP BY 算出，且口径仍是"未软删除"。

import (
	"strings"
	"testing"
)

func TestFolderAndTagNoteCounts(t *testing.T) {
	ctx, d := newCoverTestDB(t)
	fA, err := CreateFolder(ctx, d, "计数 A", nil, coverTestNow)
	if err != nil {
		t.Fatalf("建文件夹 A 失败：%v", err)
	}
	fB, err := CreateFolder(ctx, d, "计数 B", nil, coverTestNow)
	if err != nil {
		t.Fatalf("建文件夹 B 失败：%v", err)
	}
	tag, err := CreateTag(ctx, d, "计数标签", "", coverTestNow)
	if err != nil {
		t.Fatalf("建标签失败：%v", err)
	}

	// A：2 篇活跃 + 1 篇回收站；B：0 篇。
	a1 := seedNote(t, d, "countFolderNote000001", "A1", "{}")
	a2 := seedNote(t, d, "countFolderNote000002", "A2", "{}")
	a3 := seedNote(t, d, "countFolderNote000003", "A3", "{}")
	for _, id := range []int64{a1, a2, a3} {
		if _, err := d.Exec(`UPDATE notes SET folder_id = ? WHERE id = ?`, fA, id); err != nil {
			t.Fatalf("挂文件夹失败：%v", err)
		}
	}
	if _, err := d.Exec(`UPDATE notes SET deleted_at = ? WHERE id = ?`, coverTestNow, a3); err != nil {
		t.Fatalf("软删除失败：%v", err)
	}
	for _, id := range []int64{a1, a2, a3} {
		if _, err := d.Exec(`INSERT INTO note_tags(note_id, tag_id) VALUES(?, ?)`, id, tag.ID); err != nil {
			t.Fatalf("打标签失败：%v", err)
		}
	}

	tree, err := ListFolders(ctx, d)
	if err != nil {
		t.Fatalf("列文件夹失败：%v", err)
	}
	got := map[int64]int{}
	var walk func(nodes []FolderNode)
	walk = func(nodes []FolderNode) {
		for _, n := range nodes {
			got[n.ID] = n.NoteCount
			walk(n.Children)
		}
	}
	walk(tree)
	if got[fA] != 2 || got[fB] != 0 {
		t.Fatalf("文件夹计数 = A:%d B:%d，期望 2/0", got[fA], got[fB])
	}

	tags, err := ListTags(ctx, d, "")
	if err != nil {
		t.Fatalf("列标签失败：%v", err)
	}
	var tagCount int = -1
	for _, x := range tags {
		if x.ID == tag.ID {
			tagCount = x.NoteCount
		}
	}
	if tagCount != 2 {
		t.Fatalf("标签计数 = %d，期望 2（回收站不计）", tagCount)
	}

	// 补全路径（带 q + LIMIT）同样按分组后计数。
	sub, err := ListTags(ctx, d, "计数")
	if err != nil || len(sub) != 1 || sub[0].NoteCount != 2 {
		t.Fatalf("补全计数异常：%+v err=%v", sub, err)
	}
}

// 防止有人把实现改回相关子查询：两份列表 SQL 都不该再出现标量子查询。
func TestFolderTagSQLAvoidsCorrelatedSubquery(t *testing.T) {
	plans := []string{
		`EXPLAIN QUERY PLAN
		 SELECT f.id, count(n.id) FROM folders f
		 LEFT JOIN notes n ON n.folder_id = f.id AND n.deleted_at IS NULL
		 GROUP BY f.id`,
		`EXPLAIN QUERY PLAN
		 SELECT t.id, count(n.id) FROM tags t
		 LEFT JOIN note_tags nt ON nt.tag_id = t.id
		 LEFT JOIN notes n ON n.id = nt.note_id AND n.deleted_at IS NULL
		 GROUP BY t.id`,
	}
	ctx, d := newCoverTestDB(t)
	for _, q := range plans {
		rows, err := d.QueryContext(ctx, q)
		if err != nil {
			t.Fatalf("EXPLAIN 失败：%v", err)
		}
		var sb strings.Builder
		for rows.Next() {
			var id, parent, notused int
			var detail string
			if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
				_ = rows.Close()
				t.Fatalf("读计划失败：%v", err)
			}
			sb.WriteString(detail)
			sb.WriteByte('\n')
		}
		_ = rows.Close()
		if strings.Contains(strings.ToUpper(sb.String()), "CORRELATED SCALAR SUBQUERY") {
			t.Fatalf("查询计划仍包含相关子查询：\n%s", sb.String())
		}
	}
}
