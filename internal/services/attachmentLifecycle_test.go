package services

// 附件生命周期的回归测试（第二十一轮）。
//
// 本轮审的是"删得对不对、建得对不对"，因此每条都**回读数据库与磁盘的真实状态**：
// 只看函数返回 200 / 不报错是不够的 —— 附件管理里最危险的两类事故（该删的没删、
// 不该删的删了）都不会抛错。

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"notes/internal/db"
)

// insertAttachmentAt 插一行附件并指定 created_at（未使用补标依赖它判断宽限期）。
func insertAttachmentAt(t *testing.T, d *sql.DB, noteID int64, uid, created string) {
	t.Helper()
	if _, err := d.Exec(
		`INSERT INTO attachments (uid, note_id, filename, filepath, mime_type, size, sha256, created_at)
		 VALUES (?, ?, 'life.png', 'x/life.png', 'image/png', 10, ?, ?)`,
		uid, noteID, "sha-"+uid, created); err != nil {
		t.Fatalf("插入附件失败：%v", err)
	}
}

// runMarkUnused 在写事务里跑一次未使用补标，返回标记条数。
func runMarkUnused(t *testing.T, d *sql.DB, now string) int {
	t.Helper()
	n := 0
	err := db.WithWriteTx(context.Background(), d, func(conn *sql.Conn) error {
		var e error
		n, e = MarkUnusedAttachments(context.Background(), conn, now, 200)
		return e
	})
	if err != nil {
		t.Fatalf("未使用补标失败：%v", err)
	}
	return n
}

// TestImageSizesIsNotAReference 钉住"metadata.imageSizes 不算引用"。
//
// 这是本轮最重要的一条：imageSizes 以附件 uid 为**键**记尺寸档位，前端只在改尺寸
// 时写入、从不删除。若拿它当引用，用户从正文里删掉图片后那条残留的键会把附件
// **永久**钉在"仍被引用"上 —— 既进不了待清理队列，也永远不会被删。
func TestImageSizesIsNotAReference(t *testing.T) {
	ctx, d := newCoverTestDB(t)
	const noteUID, attUID = "noteUnusedImg00000001", "attUnusedImg0000000001"
	// 正文不含该 uid，只有 imageSizes 里残留一个键。
	id := seedNote(t, d, noteUID, "正文里已经没有这张图了。",
		`{"imageSizes":{"`+attUID+`":"small"}}`)
	insertAttachmentAt(t, d, id, attUID, "2026-09-01T00:00:00Z")

	refs, err := CountAttachmentRefs(ctx, d, attUID)
	if err != nil {
		t.Fatalf("统计引用失败：%v", err)
	}
	if refs.Total() != 0 {
		t.Fatalf("imageSizes 的键被当成了引用：notes=%d covers=%d", refs.Notes, refs.Covers)
	}

	// 宽限期已过 → 必须被补标进待清理队列。
	if n := runMarkUnused(t, d, coverTestNow); n != 1 {
		t.Fatalf("未使用附件没有被补标（n=%d）—— 磁盘会只增不减", n)
	}
	if orp, noteID := orphanedAt(t, d, attUID); orp == "" || noteID != nil {
		t.Fatalf("补标后状态不对：orphaned_at=%q note_id=%v", orp, noteID)
	}
}

// TestKeptImageSizesDoesNotRevive 钉住反向的那一半：保存笔记时
// `rebindOrphanAttachments` 也不能拿 imageSizes 当引用把人拉回来。
//
// 两处口径若不一致，会互相抵消：白天保存一次拉回队列外、凌晨补标再推进去，
// 附件永远在"待清理"里晃，用户既看不懂也永远删不掉。
func TestKeptImageSizesDoesNotRevive(t *testing.T) {
	ctx, d := newCoverTestDB(t)
	const noteUID, attUID = "noteRebindImg00000001", "attRebindImg0000000001"
	meta := `{"imageSizes":{"` + attUID + `":"large"}}`
	id := seedNote(t, d, noteUID, "正文不含该图。", meta)
	insertAttachmentAt(t, d, id, attUID, "2026-09-01T00:00:00Z")

	if n := runMarkUnused(t, d, coverTestNow); n != 1 {
		t.Fatalf("前置条件不成立：附件没有被补标（n=%d）", n)
	}
	// 保存一次（正文与 metadata 都没变）→ 不能把附件拉出队列。
	err := db.WithWriteTx(ctx, d, func(conn *sql.Conn) error {
		return rebindOrphanAttachments(ctx, conn, id, "正文不含该图。", meta,
			"正文不含该图。", meta)
	})
	if err != nil {
		t.Fatalf("rebind 失败：%v", err)
	}
	if orp, _ := orphanedAt(t, d, attUID); orp == "" {
		t.Fatal("imageSizes 键在保存时把附件拉出了待清理队列（两处判据不一致）")
	}
}

// TestCoverProtectsAttachment 是"该留的必须留"：正文没引用、但封面在用，
// 既不能被未使用补标，也要在引用统计里算作**封面**（文案才对得上）。
func TestCoverProtectsAttachment(t *testing.T) {
	ctx, d := newCoverTestDB(t)
	const noteUID, attUID = "noteCoverKeep00000001", "attCoverKeep0000000001"
	id := seedNote(t, d, noteUID, "", `{"cover":"`+attUID+`"}`)
	insertAttachmentAt(t, d, id, attUID, "2026-09-01T00:00:00Z")

	refs, err := CountAttachmentRefs(ctx, d, attUID)
	if err != nil {
		t.Fatalf("统计引用失败：%v", err)
	}
	if refs.Covers != 1 || refs.Notes != 0 {
		t.Fatalf("封面引用统计不对：notes=%d covers=%d", refs.Notes, refs.Covers)
	}
	if n := runMarkUnused(t, d, coverTestNow); n != 0 {
		t.Fatalf("封面在用的附件被补标成未使用（n=%d）", n)
	}

	// 历史写法（整条路径）同样要保护。
	const legacyNote, legacyAtt = "noteCoverKeepLegacy01", "attCoverKeepLegacy0001"
	id2 := seedNote(t, d, legacyNote, "",
		`{"cover":"/api/attachments/`+legacyAtt+`/content"}`)
	insertAttachmentAt(t, d, id2, legacyAtt, "2026-09-01T00:00:00Z")
	if n := runMarkUnused(t, d, coverTestNow); n != 0 {
		t.Fatalf("历史写法的封面没被认出来（n=%d）", n)
	}
}

// TestRestoreAttachmentSticks 钉住"恢复关联必须真的留住文件"。
//
// 恢复关联改的是 note_id，正文并不引用它 ⇒ 第二天的未使用补标会把它再标回去，
// 30 天后物理删除。用户明确说了"留着"，却被静默违背 —— 用 kept_at 记住这次
// 显式意图；只有用户再次删除或笔记被彻底删除，这个意图才失效。
func TestRestoreAttachmentSticks(t *testing.T) {
	ctx, d := newCoverTestDB(t)
	const noteUID, attUID = "noteRestore000000001", "attRestore00000000001"
	id := seedNote(t, d, noteUID, "", "{}")
	insertAttachmentAt(t, d, id, attUID, "2026-09-01T00:00:00Z")

	if err := MarkOrphan(ctx, d, attUID, "2026-10-01T00:00:00Z"); err != nil {
		t.Fatalf("标记孤儿失败：%v", err)
	}
	if _, err := RestoreAttachment(ctx, d, attUID, noteUID, "2026-10-02T00:00:00Z"); err != nil {
		t.Fatalf("恢复关联失败：%v", err)
	}

	// 恢复后：正文仍不引用它，但补标必须跳过（kept_at 非空）。
	if n := runMarkUnused(t, d, coverTestNow); n != 0 {
		t.Fatalf("恢复关联的附件又被标回待清理队列（n=%d）—— 恢复动作会失效", n)
	}
	if orp, noteID := orphanedAt(t, d, attUID); orp != "" || noteID == nil {
		t.Fatalf("恢复后状态不对：orphaned_at=%q note_id=%v", orp, noteID)
	}

	// 用户再次显式删除 → 保留意图失效，回到普通孤儿轨道。
	if err := MarkOrphan(ctx, d, attUID, "2026-10-03T00:00:00Z"); err != nil {
		t.Fatalf("再次删除失败：%v", err)
	}
	var kept sql.NullString
	if err := d.QueryRow(`SELECT kept_at FROM attachments WHERE uid = ?`, attUID).Scan(&kept); err != nil {
		t.Fatalf("读 kept_at 失败：%v", err)
	}
	if kept.Valid {
		t.Fatal("显式删除后 kept_at 仍非空：这条附件将永远无法被清理")
	}
}

// TestUploadSelfHealsDanglingFilepath 钉住"建得对不对"里最隐蔽的一条：
// 库里有行、盘上没文件时，sha256 去重若照样复用那条悬空路径，**新上传的附件
// 一出生就 404**。正确做法是改用自己的新文件，并把同 sha256 的存量行接回去。
func TestUploadSelfHealsDanglingFilepath(t *testing.T) {
	ctx, d := newCoverTestDB(t)
	dataDir := t.TempDir()
	const noteUID = "noteHealUpload0000001"
	seedNote(t, d, noteUID, "", "{}")

	// 一张真实可解码的 1×1 PNG（Upload 会嗅探魔数与尺寸）。
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("生成测试图片失败：%v", err)
	}
	data := buf.Bytes()
	sum := sha256.Sum256(data)
	sha := hex.EncodeToString(sum[:])

	// 存量行指向一个**不存在**的文件（模拟手工删过 uploads / 数据目录搬过）。
	missing := filepath.Join(dataDir, "uploads", "2026", "01", "gone.png")
	if _, err := d.Exec(
		`INSERT INTO attachments (uid, note_id, filename, filepath, mime_type, size, sha256, created_at)
		 VALUES ('attDangling00000000001', ?, 'old.png', ?, 'image/png', ?, ?, ?)`,
		seedNoteID(t, d, noteUID), missing, len(data), sha, "2026-01-01T00:00:00Z"); err != nil {
		t.Fatalf("插入悬空附件行失败：%v", err)
	}

	a, err := Upload(ctx, d, UploadParams{
		DataDir:  dataDir,
		NoteUID:  noteUID,
		Filename: "new.png",
		Src:      bytes.NewReader(data),
		SizeHint: int64(len(data)),
		Now:      coverTestNow,
	})
	if err != nil {
		t.Fatalf("上传失败：%v", err)
	}
	if a.UID == "" {
		t.Fatal("上传没有返回附件")
	}

	var newPath string
	if err := d.QueryRow(`SELECT filepath FROM attachments WHERE uid = ?`, a.UID).Scan(&newPath); err != nil {
		t.Fatalf("读回附件路径失败：%v", err)
	}
	if !fileExists(newPath) {
		t.Fatalf("新附件的物理文件不存在：%s（一出生就 404）", newPath)
	}
	// 存量悬空行必须被接到同一个文件上（自愈），否则它永远是裂图。
	var oldPath string
	if err := d.QueryRow(
		`SELECT filepath FROM attachments WHERE uid = 'attDangling00000000001'`).Scan(&oldPath); err != nil {
		t.Fatalf("读回存量行失败：%v", err)
	}
	if oldPath != newPath || !fileExists(oldPath) {
		t.Fatalf("悬空行没有被接回新文件：old=%q new=%q", oldPath, newPath)
	}
}

// seedNoteID 按 uid 取笔记整数 id。
func seedNoteID(t *testing.T, d *sql.DB, uid string) int64 {
	t.Helper()
	var id int64
	if err := d.QueryRow(`SELECT id FROM notes WHERE uid = ?`, uid).Scan(&id); err != nil {
		t.Fatalf("读回 note id 失败：%v", err)
	}
	return id
}

// TestSweepRefusesMixedPathBaseline 钉住磁盘对账的安全阀。
//
// 库里如果有**两种**路径写法（相对 `data/uploads/…` 与绝对 `D:\…\uploads\…`，
// 来自不同次启动的 `-data-dir`），Walk 出来的绝对路径与相对写法匹配不上。
// 只要"至少一条在"就放行的话，相对写法的那些行会被当成"库里没有这个文件"而
// **删掉正在被引用的附件**。宁可整轮放弃。
func TestSweepRefusesMixedPathBaseline(t *testing.T) {
	ctx, d := newCoverTestDB(t)
	dataDir := t.TempDir()
	id := seedNote(t, d, "noteSweepMix000000001", "", "{}")

	abs := filepath.Join(dataDir, "uploads", "2026", "01", "keep.png")
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		t.Fatalf("建目录失败：%v", err)
	}
	if err := os.WriteFile(abs, []byte("png"), 0o644); err != nil {
		t.Fatalf("写文件失败：%v", err)
	}
	// 一条绝对写法（在 uploads 下）+ 一条相对写法（历史遗留）。
	if _, err := d.Exec(
		`INSERT INTO attachments (uid, note_id, filename, filepath, mime_type, size, sha256, created_at)
		 VALUES ('attSweepAbs0000000001', ?, 'a.png', ?, 'image/png', 3, 's1', ?),
		        ('attSweepRel0000000001', ?, 'b.png', 'uploads/2026/01/b.png', 'image/png', 3, 's2', ?)`,
		id, abs, coverTestNow, id, coverTestNow); err != nil {
		t.Fatalf("插入附件失败：%v", err)
	}

	res, err := SweepOrphanFiles(ctx, d, dataDir)
	if err == nil {
		t.Fatal("路径基线不一致时必须整轮放弃，实际照常执行")
	}
	if res.Deleted != 0 {
		t.Fatalf("基线不一致仍删了 %d 个文件", res.Deleted)
	}
	if _, e := os.Stat(abs); e != nil {
		t.Fatalf("库内仍引用的文件被删了：%v", e)
	}
}

// TestSweepStillWorksWithRelativeDataDir 是上一条的**另一半**，也是它的反转断言。
//
// 上一轮把安全阀从"至少一条在"改成"必须全部在"，挡住了误删；但只要库里混着
// 相对写法的存量行（早期版本写的库、外部脚本改过的行、从别处导入的数据），
// 前缀比较就对不上 ⇒ 对账**每轮都跳过**，盘上的垃圾一个也清不掉 ——
// 这就是 5.10 要消除的"磁盘只增不减"，只是从"删错"换成了"不删"。
//
// 两种写法指向的是同一批文件，归一成绝对路径后必须恢复正常：该删的删掉，
// 在用的一个都不能动。
func TestSweepStillWorksWithRelativeDataDir(t *testing.T) {
	ctx, d := newCoverTestDB(t)

	// 用相对 dataDir（复现 `-data-dir ./data` 的启动方式）。
	root := t.TempDir()
	t.Chdir(root)
	dataDir := "data"

	id := seedNote(t, d, "noteSweepRel000000001", "", "{}")
	dir := filepath.Join(dataDir, "uploads", "2026", "01")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("建目录失败：%v", err)
	}
	// 两个在用的文件：一个按绝对写法入库、一个按相对写法入库（历史遗留）。
	absFile := filepath.Join(root, dir, "abs.png")
	relFile := filepath.Join(dir, "rel.png")
	for _, p := range []string{absFile, relFile} {
		if err := os.WriteFile(p, []byte("png"), 0o644); err != nil {
			t.Fatalf("写文件失败：%v", err)
		}
	}
	// 一个真孤儿（库里没有任何行指向它），mtime 早于宽限期。
	orphan := filepath.Join(dir, "orphan.png")
	if err := os.WriteFile(orphan, []byte("png"), 0o644); err != nil {
		t.Fatalf("写孤儿文件失败：%v", err)
	}
	old := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(orphan, old, old); err != nil {
		t.Fatalf("改 mtime 失败：%v", err)
	}

	if _, err := d.Exec(
		`INSERT INTO attachments (uid, note_id, filename, filepath, mime_type, size, sha256, created_at)
		 VALUES ('attSweepAbs2000000001', ?, 'a.png', ?, 'image/png', 3, 'sa', ?),
		        ('attSweepRel2000000001', ?, 'r.png', ?, 'image/png', 3, 'sr', ?)`,
		id, absFile, coverTestNow, id, relFile, coverTestNow); err != nil {
		t.Fatalf("插入附件失败：%v", err)
	}

	res, err := SweepOrphanFiles(ctx, d, dataDir)
	if err != nil {
		t.Fatalf("同一批文件的两种写法被当成了基线不一致（对账永远跳过）：%v", err)
	}
	if res.Deleted != 1 {
		t.Fatalf("应只删掉 1 个真孤儿，实际 %d 个", res.Deleted)
	}
	for _, p := range []string{absFile, relFile} {
		if _, e := os.Stat(p); e != nil {
			t.Fatalf("仍在用的附件被删了：%s（%v）", p, e)
		}
	}
	if _, e := os.Stat(orphan); e == nil {
		t.Fatal("真孤儿文件没有被清理（磁盘仍只增不减）")
	}
}

// TestUploadRepairsDanglingPathOnReuse 覆盖上一轮自愈留下的缺口。
//
// 同一份字节若有两行（别的笔记先传过、路径是好的；本篇笔记那行指向已丢失的文件），
// 去重会先命中"文件存在"的那条走复用分支，于是自愈分支根本不执行 —— 而**本篇那行**
// 的路径仍是悬空的，上传接口 200、取图 404。既然此刻手上就有一份同字节的好文件，
// 就地把它接到那行上即可。
func TestUploadRepairsDanglingPathOnReuse(t *testing.T) {
	ctx, d := newCoverTestDB(t)
	dataDir := t.TempDir()
	const noteGood, noteBad = "noteReuseGood00000001", "noteReuseBad000000001"
	seedNote(t, d, noteGood, "", "{}")
	badID := seedNote(t, d, noteBad, "", "{}")

	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("生成测试图片失败：%v", err)
	}
	data := buf.Bytes()
	sum := sha256.Sum256(data)
	sha := hex.EncodeToString(sum[:])

	// ① 先插"好"行：让 sha256 去重的 LIMIT 1 拿到它，从而走复用分支。
	good := filepath.Join(dataDir, "uploads", "2026", "01", "good.png")
	if err := os.MkdirAll(filepath.Dir(good), 0o755); err != nil {
		t.Fatalf("建目录失败：%v", err)
	}
	if err := os.WriteFile(good, data, 0o644); err != nil {
		t.Fatalf("写文件失败：%v", err)
	}
	goodNoteID := seedNoteID(t, d, noteGood)
	if _, err := d.Exec(
		`INSERT INTO attachments (uid, note_id, filename, filepath, mime_type, size, sha256, created_at)
		 VALUES ('attReuseGood00000001', ?, 'g.png', ?, 'image/png', ?, ?, ?)`,
		goodNoteID, good, len(data), sha, coverTestNow); err != nil {
		t.Fatalf("插入好行失败：%v", err)
	}
	// ② 再插"坏"行（本篇笔记，悬空路径）。
	missing := filepath.Join(dataDir, "uploads", "2026", "01", "gone.png")
	if _, err := d.Exec(
		`INSERT INTO attachments (uid, note_id, filename, filepath, mime_type, size, sha256, created_at)
		 VALUES ('attReuseBad000000001', ?, 'b.png', ?, 'image/png', ?, ?, ?)`,
		badID, missing, len(data), sha, coverTestNow); err != nil {
		t.Fatalf("插入坏行失败：%v", err)
	}

	a, err := Upload(ctx, d, UploadParams{
		DataDir: dataDir, NoteUID: noteBad, Filename: "b.png",
		Src: bytes.NewReader(data), SizeHint: int64(len(data)), Now: coverTestNow,
	})
	if err != nil {
		t.Fatalf("上传失败：%v", err)
	}
	if a.UID != "attReuseBad000000001" {
		t.Fatalf("同一篇笔记的同一份内容应复用原行，实际新行 uid=%s", a.UID)
	}
	var got string
	if err := d.QueryRow(
		`SELECT filepath FROM attachments WHERE uid = 'attReuseBad000000001'`).Scan(&got); err != nil {
		t.Fatalf("读回路径失败：%v", err)
	}
	if !fileExists(got) {
		t.Fatalf("复用行仍指向不存在的文件：%s（上传 200 但取图 404）", got)
	}
	if got != good {
		t.Fatalf("悬空路径没有被接回同字节的好文件：%q vs %q", got, good)
	}
	// 别的笔记的好文件绝不能被连累。
	if _, e := os.Stat(good); e != nil {
		t.Fatalf("共享文件被删掉了：%v", e)
	}
}

// 只认 `/api/attachments/` 时，正文写成 `attachment://<uid>`（导出 / 导入侧承认的
// 存量形态）的那些版本快照会存成空串 —— GC 据此断定"历史版本不引用它"，物理删除，
// 用户恢复旧版本时图已经没了。漏抽的方向是**误删**，所以两种都要扫。
func TestExtractAttachRefsCoversBothForms(t *testing.T) {
	const uid = "AttRefForm000000000001"
	body := "第一处 ![](" + attachRefPrefix + uid + "/content)\n" +
		"第二处 ![x](attachment://" + uid + ")\n" + // 同一张图，去重
		"第三处 ![y](attachment://OtherForm0000000002)"
	got := extractAttachRefs(body)
	want := " " + uid + " OtherForm0000000002 "
	if got != want {
		t.Fatalf("extractAttachRefs = %q，期望 %q", got, want)
	}
	// 正文里一个附件都没有时必须返回空串（与 NULL「未回填」语义区分开）。
	if s := extractAttachRefs("纯文本，没有任何链接。"); s != "" {
		t.Fatalf("无引用时应返回空串，实际 %q", s)
	}
}

// TestUploadKeepsSharedFileWhenAnotherRowExists 是反向断言：去重命中、且文件确实
// 存在时，**不得**动那条文件（删了就是误删别的笔记的附件）。
func TestUploadKeepsSharedFileWhenAnotherRowExists(t *testing.T) {
	ctx, d := newCoverTestDB(t)
	dataDir := t.TempDir()
	const noteA, noteB = "noteShareA00000000001", "noteShareB00000000001"
	seedNote(t, d, noteA, "", "{}")
	seedNote(t, d, noteB, "", "{}")

	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("生成测试图片失败：%v", err)
	}
	data := buf.Bytes()

	first, err := Upload(ctx, d, UploadParams{
		DataDir: dataDir, NoteUID: noteA, Filename: "a.png",
		Src: bytes.NewReader(data), SizeHint: int64(len(data)), Now: coverTestNow,
	})
	if err != nil {
		t.Fatalf("第一次上传失败：%v", err)
	}
	var firstPath string
	if err := d.QueryRow(`SELECT filepath FROM attachments WHERE uid = ?`, first.UID).Scan(&firstPath); err != nil {
		t.Fatalf("读回路径失败：%v", err)
	}

	second, err := Upload(ctx, d, UploadParams{
		DataDir: dataDir, NoteUID: noteB, Filename: "b.png",
		Src: bytes.NewReader(data), SizeHint: int64(len(data)), Now: coverTestNow,
	})
	if err != nil {
		t.Fatalf("第二次上传失败：%v", err)
	}
	var secondPath string
	if err := d.QueryRow(`SELECT filepath FROM attachments WHERE uid = ?`, second.UID).Scan(&secondPath); err != nil {
		t.Fatalf("读回路径失败：%v", err)
	}
	if secondPath != firstPath {
		t.Fatalf("同一份字节没有共用物理文件：%q vs %q", firstPath, secondPath)
	}
	if _, err := os.Stat(secondPath); err != nil {
		t.Fatalf("共享文件被删掉了（误删别的笔记的附件）：%v", err)
	}
}

// TestHardDeleteRebindsToRealReferrerNotALookalike 钉住第二十三轮发现的真缺陷。
//
// `markOrphaned` 查"历史版本里谁还引用它"的 SQL 原本写成
//
//	WHERE instr(attach_refs, ?) > 0 AND note_id NOT IN (?)
//
// 而参数是 `append(toArgs(ids), " "+uid+" ")` —— **先 ids 后 uid 串**，与占位符
// 顺序错位。SQLite 会把整数（被删笔记的 id）当文本做子串匹配，于是
//
//   - instr 实际找的是"attach_refs 里有没有字符 '9'"（本例被删笔记 id = 9）；
//   - note_id NOT IN (" uid ") 里那个字符串转数字是 0，等于不排除任何行。
//
// 结果：附件被重绑到一篇**毫不相关**的笔记（只因它的某个历史版本快照里恰好含
// `_9vqomz` 这一段），真正引用它的笔记反而被跳过 —— 那篇笔记再被删除时，这个
// 附件就成了孤儿，30 天后物理删除。
//
// 表现上完全不报错，只是"附件挂错了人"，所以必须有判据钉住。
func TestHardDeleteRebindsToRealReferrerNotALookalike(t *testing.T) {
	ctx, d := newCoverTestDB(t)
	const (
		dyingUID = "noteDyingForRebind0001"
		realUID  = "noteRealReferrer00001"
		noiseUID = "noteNoiseVersion00001"
		attUID   = "attRebindVictim0000001"
	)

	// 显式把"待删笔记"的 id 定成 9 —— 这是缺陷触发的必要条件（instr 拿到的
	// 就是 9）。不用 seedNote 是因为它拿自增 id（可能是 1，命中面太小）。
	if _, err := d.Exec(
		`INSERT INTO notes (id, uid, title, content, aliases, metadata, created_at, updated_at)
		 VALUES (9, ?, '待删', '正文里没有图', '', '{}', ?, ?)`,
		dyingUID, coverTestNow, coverTestNow); err != nil {
		t.Fatalf("插入待删笔记失败：%v", err)
	}
	realID := seedNote(t, d, realUID, "![](/api/attachments/"+attUID+"/content)", "{}")
	noiseID := seedNote(t, d, noiseUID, "与这张图无关。", "{}")

	// 无关笔记的历史版本里放一段含 '9' 的 uid：旧实现的 instr(…, 9) 会命中它。
	if _, err := d.Exec(
		`INSERT INTO note_versions (note_id, title, content, size, created_at, attach_refs)
		 VALUES (?, '无关', x'00', 1, ?, ' attZlbc8ZfkF_9vqomz ')`, noiseID, coverTestNow); err != nil {
		t.Fatalf("插入版本快照失败：%v", err)
	}

	insertAttachmentAt(t, d, 9, attUID, "2026-01-01T00:00:00Z")

	if err := DeletePermanent(ctx, d, dyingUID, coverTestNow); err != nil {
		t.Fatalf("硬删笔记失败：%v", err)
	}

	orp, noteID := orphanedAt(t, d, attUID)
	if noteID == nil {
		t.Fatalf("附件被当成了零引用（真正引用它的笔记 id=%d、无关笔记 id=%d）", realID, noiseID)
	}
	if *noteID != realID {
		t.Fatalf("附件被重绑到了错误的笔记：得到 %d，期望 %d（无关笔记 id=%d）"+
			" —— 版本查询的占位符顺序错位了", *noteID, realID, noiseID)
	}
	if orp != "" {
		t.Fatalf("仍被正文引用的附件不应带 orphaned_at：%q", orp)
	}
}

// TestHardDeleteKeepsAttachmentForVersionOnlyReferrer 是上一条的正向面：
// 只在**历史版本**里出现的图，硬删原笔记后必须重绑到那篇笔记 ——
// 否则用户恢复旧版本时图已经没了。
func TestHardDeleteKeepsAttachmentForVersionOnlyReferrer(t *testing.T) {
	ctx, d := newCoverTestDB(t)
	const (
		dyingUID = "noteDyingVersion00001"
		verUID   = "noteVersionOwner00001"
		attUID   = "attVersionOnly00000001"
	)
	dyingID := seedNote(t, d, dyingUID, "", "{}")
	verID := seedNote(t, d, verUID, "正文已经删掉图了。", "{}")
	if _, err := d.Exec(
		`INSERT INTO note_versions (note_id, title, content, size, created_at, attach_refs)
		 VALUES (?, '旧版', x'00', 1, ?, ?)`, verID, coverTestNow, " "+attUID+" "); err != nil {
		t.Fatalf("插入版本快照失败：%v", err)
	}
	insertAttachmentAt(t, d, dyingID, attUID, "2026-01-01T00:00:00Z")

	if err := DeletePermanent(ctx, d, dyingUID, coverTestNow); err != nil {
		t.Fatalf("硬删笔记失败：%v", err)
	}
	orp, noteID := orphanedAt(t, d, attUID)
	if noteID == nil || *noteID != verID {
		t.Fatalf("只在历史版本里被引用的附件没有重绑给该笔记：note_id=%v 期望 %d", noteID, verID)
	}
	if orp != "" {
		t.Fatalf("被历史版本引用的附件不应进待清理队列：%q", orp)
	}
}

// TestForcedDeleteIsNotRescuedByReferenceCheck 钉住第二十三轮抓到的功能缺陷。
//
// 用户在 409 弹窗里看过"删除后这些位置将显示不出来"并确认（force 删除）之后，
// 附件进入待清理队列。但清理前的引用复查（给"可能被误标"的孤儿用的安全网）
// 会把它重绑回某篇笔记并清掉 orphaned_at —— 于是：
//
//   - 队列里那条**凭空消失**（界面像删掉了）；
//   - 磁盘一点没变（30 天后也不会变，因为 orphaned_at 没了）；
//   - 用户重复操作也没有任何提示。
//
// 5.10 明文允许删除仍被引用的附件（"用户可能确实要回收空间"），所以这里必须
// 按用户的显式意图办：`force_deleted_at` 非空的行清理时不复查。
func TestForcedDeleteIsNotRescuedByReferenceCheck(t *testing.T) {
	ctx, d := newCoverTestDB(t)
	dataDir := t.TempDir()
	const (
		noteUID = "noteForcedDel00000001"
		attUID  = "attForcedDel000000001"
		keptUID = "attOrdinaryOrphan00001"
	)
	noteID := seedNote(t, d, noteUID,
		"正文仍然引用它：![](/api/attachments/"+attUID+"/content)", "{}")
	dir := filepath.Join(dataDir, "uploads", "2026", "01")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("建目录失败：%v", err)
	}
	writeFile := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatalf("写文件失败：%v", err)
		}
		return p
	}
	forcedPath := writeFile("forced.png", "forced")
	keptPath := writeFile("kept.png", "kept")
	for _, row := range []struct{ uid, path, sha string }{
		{attUID, forcedPath, "shaForcedDel"},
		{keptUID, keptPath, "shaOrdinaryOrphan"},
	} {
		if _, err := d.Exec(
			`INSERT INTO attachments (uid, note_id, filename, filepath, mime_type, size, sha256, created_at)
			 VALUES (?, ?, 'f.png', ?, 'image/png', 6, ?, ?)`,
			row.uid, noteID, row.path, row.sha, coverTestNow); err != nil {
			t.Fatalf("插入附件失败：%v", err)
		}
	}

	// ① 用户显式删除（409 已确认）→ force_deleted_at 非空
	if err := MarkOrphanForced(ctx, d, attUID, coverTestNow); err != nil {
		t.Fatalf("标记待清理失败：%v", err)
	}
	// ② 另一个孤儿是"误标"形态：已脱离、但正文/封面仍引用它 → 必须被救回
	var noteIDOfKept int64
	if err := d.QueryRow(`SELECT note_id FROM attachments WHERE uid = ?`, keptUID).Scan(&noteIDOfKept); err != nil {
		t.Fatalf("读 note_id 失败：%v", err)
	}
	if _, err := d.Exec(
		`UPDATE attachments SET note_id = NULL, orphaned_at = ? WHERE uid = ?`,
		coverTestNow, keptUID); err != nil {
		t.Fatalf("造误标行失败：%v", err)
	}
	// 让正文也引用它（两处 uid 都写在正文里，谓词同一口径）
	if _, err := d.Exec(
		`UPDATE notes SET content = content || char(10) || '![](/api/attachments/' || ? || '/content)'
		  WHERE id = ?`, keptUID, noteID); err != nil {
		t.Fatalf("补正文引用失败：%v", err)
	}

	res, err := PurgeOrphans(ctx, d)
	if err != nil {
		t.Fatalf("立即清理失败：%v", err)
	}
	if res.Deleted != 1 {
		t.Fatalf("清理结果不对：deleted=%d（期望 1：用户显式删除的那条；误标的应被救回）", res.Deleted)
	}
	var n int
	if err := d.QueryRow(`SELECT count(*) FROM attachments WHERE uid = ?`, attUID).Scan(&n); err != nil {
		t.Fatalf("查行失败：%v", err)
	}
	if n != 0 {
		t.Fatal("用户确认删除的附件行还在 —— 显式意图被复查推翻了")
	}
	if _, e := os.Stat(forcedPath); e == nil {
		t.Fatal("用户确认删除的附件物理文件还在（磁盘只增不减）")
	}
	// 反向：误标的那个必须被救回（行还在、重新绑定、脱离标记清掉、文件没删）
	orp, backID := orphanedAt(t, d, keptUID)
	if orp != "" || backID == nil || *backID != noteIDOfKept {
		t.Fatalf("被正文引用的误标孤儿没有被救回：orphaned=%q note=%v 期望 %d",
			orp, backID, noteIDOfKept)
	}
	if _, e := os.Stat(keptPath); e != nil {
		t.Fatalf("在用的附件文件被删了：%v", e)
	}
}
