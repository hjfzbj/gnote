package services

// 第十七轮 · 数据安全：附件"还有人用"的三种看不见的引用。
//
// 三条都是同一个形状 —— **库里有引用，但清理任务的谓词看不见它**，于是物理文件
// 被删、恢复时裂图，且不可恢复：
//
//  1. 历史版本快照（`note_versions.content` 是 zlib BLOB，正文扫描扫不到）
//  2. 恢复历史版本时把已进待清理队列的图拉回来
//  3. 替换封面后旧附件一直挂在 note_id 上，永远不进 GC（磁盘只增不减）
//
// 另加一条磁盘对账：uploads/ 下"库里没有行"的文件必须能被回收，但绝不能
// 在路径基线与当前 DATA_DIR 不符时动手（那会把全部附件当孤儿删光）。

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	"notes/internal/db"
)

// TestExtractAttachRefs 钉住"从正文抽附件 uid"的四个边界。
func TestExtractAttachRefs(t *testing.T) {
	const (
		a = "V1StGXR8_Z5jdHi6B-myT"
		b = "AbCdEfGhIjKlMnOpQrStUv"
	)
	cases := []struct {
		name    string
		content string
		want    string
	}{
		{"无引用", "纯文本，没有任何链接。", ""},
		{"标准图片", "![图](/api/attachments/" + a + "/content)", " " + a + " "},
		{
			"重复只记一次",
			"![](" + "/api/attachments/" + a + "/content) 再贴一次 ![](" +
				"/api/attachments/" + a + "/content)",
			" " + a + " ",
		},
		{
			"多个 uid 按出现顺序",
			"![](" + "/api/attachments/" + a + "/content)\n![](" +
				"/api/attachments/" + b + "/content)",
			" " + a + " " + b + " ",
		},
		// 畸形写法：前缀后面直接是分隔符，不该抽出空串或半截 uid。
		{"空 uid", "![](" + "/api/attachments/" + "/content)", ""},
		{"过短", "![](" + "/api/attachments/abc/content)", ""},
		// 行内代码里的同一段 URL 也算引用：宁可多保护，不可漏删。
		{"代码块里的 URL", "`/api/attachments/" + a + "/content`", " " + a + " "},
	}
	for _, c := range cases {
		if got := extractAttachRefs(c.content); got != c.want {
			t.Fatalf("%s：extractAttachRefs = %q，期望 %q", c.name, got, c.want)
		}
	}
}

// TestVersionRefProtectsAttachment 是 A9 的核心：**历史版本仍引用 ⇒ 不许删**。
//
// 复现路径（用户真实操作顺序）：贴图 → 保存（旧正文进版本）→ 从正文删掉这张图
// → 附件管理里删掉这个附件（进待清理队列）→ 30 天后清理任务跑 → 用户点"恢复
// 到上一版"。旧实现在第 4 步就把物理文件删了，恢复出来是一篇裂图的笔记。
func TestVersionRefProtectsAttachment(t *testing.T) {
	ctx, d := newCoverTestDB(t)
	const (
		noteUID = "noteVersionRef0000001"
		att     = "attVersionRef000000001"
	)
	oldContent := "![图](/api/attachments/" + att + "/content)"
	noteID := seedNote(t, d, noteUID, oldContent, "{}")
	seedAttachment(t, d, noteID, att)

	// 一次普通保存：旧正文（含图）进历史版本，attach_refs 同时落库。
	if err := db.WithWriteTx(ctx, d, func(conn *sql.Conn) error {
		return recordVersion(ctx, conn, noteID, "标题", oldContent, coverTestNow, true)
	}); err != nil {
		t.Fatalf("记录版本失败：%v", err)
	}
	var refs sql.NullString
	if err := d.QueryRow(`SELECT attach_refs FROM note_versions WHERE note_id = ?`, noteID).
		Scan(&refs); err != nil {
		t.Fatalf("读 attach_refs 失败：%v", err)
	}
	if !refs.Valid || refs.String != " "+att+" " {
		t.Fatalf("版本行没记下附件引用：%q", refs.String)
	}

	// 用户删掉正文里的图；随后这个附件被**系统**误标成孤儿（补记 / 批处理）。
	//
	// 注意不能用 MarkOrphan：它现在的语义是"用户显式删除"（写 force_deleted_at），
	// 而用户的显式意图优先于版本保护 —— 409 文案已经把"N 篇笔记的历史版本"算进
	// 引用里，用户看过并确认了。本用例要验的是**误标**这条安全网。
	if _, err := d.Exec(`UPDATE notes SET content = ? WHERE id = ?`, "图删掉了。", noteID); err != nil {
		t.Fatalf("改正文失败：%v", err)
	}
	if _, err := d.Exec(
		`UPDATE attachments SET note_id = NULL, orphaned_at = ? WHERE uid = ?`,
		coverTestNow, att); err != nil {
		t.Fatalf("造误标行失败：%v", err)
	}

	// 90 天后跑定时清理：版本仍引用它，**绝不物理删除**。
	//
	// 【第二十六轮反转判据】旧实现在这里还会"重绑 + 清 orphaned_at"：队列里的
	// 条目静默消失、磁盘一点没变、附件管理又写回"已被笔记引用" —— 用户既看不懂
	// 也删不掉。新口径是**保留在待清理队列**（不删、不重绑），如实呈现
	// "现行没人用、但历史版本还在用"，等版本被裁剪后下一轮自然释放。
	res, err := PruneOrphanAttachments(ctx, d, "2027-01-01T04:00:00Z")
	if err != nil {
		t.Fatalf("清理失败：%v", err)
	}
	if res.Deleted != 0 {
		t.Fatalf("被历史版本引用的附件被删了 %d 个（恢复旧版本会裂图）", res.Deleted)
	}
	if res.Skipped != 1 {
		t.Fatalf("被历史版本引用而保留的行数应回报 1，实际 %d（用户点立即清理看不到解释）", res.Skipped)
	}
	orp, nid := orphanedAt(t, d, att)
	if orp == "" {
		t.Fatalf("版本保护把队列标记清掉了：条目静默消失、磁盘没变")
	}
	if nid != nil {
		t.Fatalf("仅历史版本引用不该重绑 note_id（会伪装成'仍在被引用'），实际 %d", *nid)
	}
}

// TestRestoreVersionRevivesOrphanedAttachment 是 A9 的另一半：
// 恢复版本后正文里重新出现的图，必须立刻从待清理队列里拉回来。
func TestRestoreVersionRevivesOrphanedAttachment(t *testing.T) {
	ctx, d := newCoverTestDB(t)
	const (
		noteUID = "noteVersionRestore001"
		att     = "attVersionRestore00001"
	)
	withImg := "![图](/api/attachments/" + att + "/content)"
	noteID := seedNote(t, d, noteUID, withImg, "{}")
	seedAttachment(t, d, noteID, att)

	// 记一版含图正文，然后把现行正文改成不含图，再把附件送进待清理队列。
	if err := db.WithWriteTx(ctx, d, func(conn *sql.Conn) error {
		return recordVersion(ctx, conn, noteID, "标题", withImg, coverTestNow, true)
	}); err != nil {
		t.Fatalf("记录版本失败：%v", err)
	}
	if _, err := d.Exec(`UPDATE notes SET content = ? WHERE id = ?`, "没有图了", noteID); err != nil {
		t.Fatalf("改正文失败：%v", err)
	}
	if err := MarkOrphan(ctx, d, att, coverTestNow); err != nil {
		t.Fatalf("标记待清理失败：%v", err)
	}
	var vid int64
	if err := d.QueryRow(`SELECT id FROM note_versions WHERE note_id = ?`, noteID).Scan(&vid); err != nil {
		t.Fatalf("读版本 id 失败：%v", err)
	}
	var ver int
	if err := d.QueryRow(`SELECT version FROM notes WHERE id = ?`, noteID).Scan(&ver); err != nil {
		t.Fatalf("读 version 失败：%v", err)
	}

	if _, _, err := RestoreVersion(ctx, d, noteID, vid, ver, "2026-11-01T10:00:00Z"); err != nil {
		t.Fatalf("恢复版本失败：%v", err)
	}
	orp, nid := orphanedAt(t, d, att)
	if orp != "" {
		t.Fatalf("恢复版本后附件仍在待清理队列（orphaned_at=%s）", orp)
	}
	if nid == nil || *nid != noteID {
		t.Fatalf("恢复版本后附件未重新绑定，note_id=%v", nid)
	}
}

// TestReleaseReplacedCover 替换封面 → 旧附件进待清理队列；仍被正文引用则不动。
func TestReleaseReplacedCover(t *testing.T) {
	ctx, d := newCoverTestDB(t)
	const (
		oldUID = "attCoverOld0000000001"
		newUID = "attCoverNew0000000002"
	)
	noteID := seedNote(t, d, "noteCoverSwap000000001", "正文不引用任何图。", `{"cover":"`+oldUID+`"}`)
	seedAttachment(t, d, noteID, oldUID)
	seedAttachment(t, d, noteID, newUID)

	// 真实顺序：PUT 已把新 metadata 写进库，提交后才调用本函数 —— 所以此刻
	// 库里的 cover 已经是新的；旧 uid 若仍被别的笔记正文引用才不许释放。
	// 历史版本引用不再挡"进队列"（第二十六轮，它只挡物理删除）。
	if _, err := d.Exec(`UPDATE notes SET metadata = ? WHERE id = ?`,
		`{"cover":"`+newUID+`"}`, noteID); err != nil {
		t.Fatalf("改 metadata 失败：%v", err)
	}
	ReleaseReplacedCover(ctx, d, `{"cover":"`+oldUID+`"}`, `{"cover":"`+newUID+`"}`, coverTestNow)
	if orp, _ := orphanedAt(t, d, oldUID); orp == "" {
		t.Fatalf("被替换掉的旧封面没有进入待清理队列（磁盘永远不会回收）")
	}
	if orp, _ := orphanedAt(t, d, newUID); orp != "" {
		t.Fatalf("新封面被误标为孤儿：%s", orp)
	}

	// 反向：旧封面仍被正文引用时不许标。
	const usedUID = "attCoverUsed0000000003"
	seedAttachment(t, d, noteID, usedUID)
	if _, err := d.Exec(`UPDATE notes SET content = ? WHERE id = ?`,
		"![图](/api/attachments/"+usedUID+"/content)", noteID); err != nil {
		t.Fatalf("改正文失败：%v", err)
	}
	ReleaseReplacedCover(ctx, d, `{"cover":"`+usedUID+`"}`, `{"cover":"`+newUID+`"}`, coverTestNow)
	if orp, _ := orphanedAt(t, d, usedUID); orp != "" {
		t.Fatalf("正文仍在引用的图被标成孤儿（会裂图）：%s", orp)
	}

	// 封面没变（同一条路径）时什么也不做。
	ReleaseReplacedCover(ctx, d, `{"cover":"`+newUID+`"}`, `{"cover":"`+newUID+`"}`, coverTestNow)
	if orp, _ := orphanedAt(t, d, newUID); orp != "" {
		t.Fatalf("封面未变化却被标成孤儿：%s", orp)
	}
}

// TestSweepOrphanFiles 磁盘对账：删"库里没有"的、留"库里有"的、跳过宽限期内的。
func TestSweepOrphanFiles(t *testing.T) {
	ctx, d := newCoverTestDB(t)
	dataDir := t.TempDir()
	dir := filepath.Join(dataDir, "uploads", "2026", "10")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("建目录失败：%v", err)
	}
	keep := filepath.Join(dir, "keep.png")
	orphan := filepath.Join(dir, "orphan.png")
	fresh := filepath.Join(dir, "fresh.png")
	for _, p := range []string{keep, orphan, fresh} {
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatalf("写文件失败：%v", err)
		}
	}
	noteID := seedNote(t, d, "noteSweep000000000001", "", "{}")
	if _, err := d.Exec(
		`INSERT INTO attachments (uid, note_id, filename, filepath, mime_type, size, sha256, created_at)
		 VALUES ('attSweep0000000000001', ?, 'keep.png', ?, 'image/png', 1, 'aa', ?)`,
		noteID, keep, coverTestNow); err != nil {
		t.Fatalf("插入附件失败：%v", err)
	}
	// 两个"无库内记录"的文件：一个 48 小时前（应删），一个刚刚（宽限期内，应留）。
	old := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(orphan, old, old); err != nil {
		t.Fatalf("改 mtime 失败：%v", err)
	}

	res, err := SweepOrphanFiles(ctx, d, dataDir)
	if err != nil {
		t.Fatalf("对账失败：%v", err)
	}
	if res.Deleted != 1 {
		t.Fatalf("删除数 = %d，期望 1（只删 24h 前那个无记录文件）", res.Deleted)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatalf("库内引用的文件被误删：%v", err)
	}
	if _, err := os.Stat(orphan); !os.IsNotExist(err) {
		t.Fatalf("无库内记录的旧文件没有被清理")
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Fatalf("宽限期内的新文件被误删：%v", err)
	}

	// 安全阀：库内路径全都不在当前数据目录下（数据目录被移动）时，必须整体放弃，
	// 不能把 uploads 下的文件当孤儿删光。
	other := t.TempDir()
	if err := os.MkdirAll(filepath.Join(other, "uploads"), 0o755); err != nil {
		t.Fatalf("建目录失败：%v", err)
	}
	if _, err := SweepOrphanFiles(ctx, d, other); err == nil {
		t.Fatalf("路径基线与库内 filepath 不符时应返回错误并放弃，实际静默执行了")
	}
}
