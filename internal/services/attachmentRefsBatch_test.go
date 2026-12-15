package services

// P1：批量附件引用收集的语义回归。
//
// 必须与旧谓词等价：
//   - 正文里 uid 嵌在更长的连续串中仍算引用（裸 instr 语义）；
//   - 封面按 metadata.cover 原串做裸子串匹配；
//   - 历史版本按 `" uid "` 定界分词；
//   - 同一篇笔记多次出现同一 uid 只记一次。

import (
	"fmt"
	"testing"
)

func batchUID(n int) string { return fmt.Sprintf("b%03d%018d", n%1000, n) }

func TestCollectAttachmentRefsBatch(t *testing.T) {
	ctx, d := newCoverTestDB(t)
	uid1, uid2, uid3 := batchUID(1), batchUID(2), batchUID(3)
	if len(uid1) != 22 {
		t.Fatalf("测试 uid 长度 = %d，期望 22", len(uid1))
	}

	// ① 正文：uid1 嵌在更长的 base64url 串中，且出现两次。
	id1 := seedNote(t, d, batchUID(101), "prefix"+uid1+"suffix and again "+uid1, "{}")
	// ② 封面：cover 是任意包含 uid2 子串的值（模拟外链 / 带前缀形态）。
	id2 := seedNote(t, d, batchUID(102), "无关正文", `{"cover":"https://x/`+uid2+`/c.png"}`)
	// ③ 既无正文也无封面引用。
	id3 := seedNote(t, d, batchUID(103), "无关正文", "{}")

	// 历史版本仅引用 uid3。
	if _, err := d.Exec(
		`INSERT INTO note_versions(note_id, title, content, size, created_at, attach_refs)
		 VALUES(?, ?, x'00', 1, ?, ?)`,
		id3, "旧版", coverTestNow, " "+uid3+" "+uid1+" "); err != nil {
		t.Fatalf("插入历史版本失败：%v", err)
	}

	refs, version, err := collectAttachmentRefs(ctx, d,
		uidSetOf([]string{uid1, uid2, uid3}), nil)
	if err != nil {
		t.Fatalf("批量收集失败：%v", err)
	}
	if got := refs[uid1]; len(got) != 1 || got[0] != id1 {
		t.Fatalf("uid1 现行引用 = %v，期望仅 [%d]（同一篇多次出现只记一次）", got, id1)
	}
	if got := refs[uid2]; len(got) != 1 || got[0] != id2 {
		t.Fatalf("uid2 封面引用 = %v，期望 [%d]", got, id2)
	}
	if !version[uid3] {
		t.Fatalf("uid3 应被历史版本引用")
	}
	if !version[uid1] {
		t.Fatalf("uid1 也被历史版本引用，应登记")
	}

	// noteIDs 限定时只扫给定范围。
	refs, _, err = collectAttachmentRefs(ctx, d, uidSetOf([]string{uid1}), []int64{id2})
	if err != nil {
		t.Fatalf("限定范围收集失败：%v", err)
	}
	if len(refs[uid1]) != 0 {
		t.Fatalf("限定 id2 时不应命中 id1 的引用：%v", refs[uid1])
	}
}
