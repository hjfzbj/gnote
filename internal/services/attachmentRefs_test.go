package services

// 第七十三轮：附件的"引用计数"与"全库统计"。
//
// 两条都是"界面在说谎"型缺陷的根因，只有服务端能算对：
//
//  ① **删除仍被引用的附件**。前端只知道 `noteUid`（上传时绑定过），并不知道
//     正文里还有没有这段 URL、有没有别的笔记拿它当封面。于是"在附件管理里删掉
//     一张还在用的图"会静默把正文的图弄成 404、把卡片封面弄成空白。
//  ② **附件页头部的"共 N 个 / 总占用 X"**。列表是游标分页的，前端只能把
//     已加载的那一页求和 —— 300 个附件显示成"共 200 个"，用户据此决定要不要
//     清理，结论是错的。

import "testing"

// TestCountAttachmentRefs 正文引用、封面引用、以及"回收站里的笔记也算"。
//
// 最后一条最容易写错：只数 `deleted_at IS NULL` 的笔记，会给回收站里的笔记
// 一个"没人在用"的假结论 —— 而它随时可能被恢复，恢复后图必须还在。
func TestCountAttachmentRefs(t *testing.T) {
	ctx, d := newCoverTestDB(t)
	const (
		att        = "attRefsBody00000000001"
		noteBody   = "noteRefsBody00000000001"
		noteCover  = "noteRefsCover0000000002"
		noteBystan = "noteRefsNone00000000003"
	)
	seedNote(t, d, noteBody, "正文里插了图：\n\n![图](/api/attachments/"+att+"/content)\n", "{}")
	seedNote(t, d, noteCover, "正文没引用这张图。", `{"cover":"`+att+`"}`)
	seedNote(t, d, noteBystan, "完全无关的一篇。", "{}")

	refs, err := CountAttachmentRefs(ctx, d, att)
	if err != nil {
		t.Fatalf("统计引用失败：%v", err)
	}
	if refs.Notes != 1 || refs.Covers != 1 {
		t.Fatalf("正文引用 / 封面引用 = %d / %d，期望 1 / 1", refs.Notes, refs.Covers)
	}
	if refs.Total() != 2 {
		t.Fatalf("总引用处数 = %d，期望 2", refs.Total())
	}

	// 正文里那段 URL 被删掉后，正文引用归零（封面那篇还在）。
	if _, err := d.Exec(
		`UPDATE notes SET content = ? WHERE uid = ?`, "图删掉了。", noteBody); err != nil {
		t.Fatalf("改正文失败：%v", err)
	}
	refs, err = CountAttachmentRefs(ctx, d, att)
	if err != nil {
		t.Fatalf("二次统计失败：%v", err)
	}
	if refs.Notes != 0 || refs.Covers != 1 {
		t.Fatalf("改完正文后 = %d / %d，期望 0 / 1", refs.Notes, refs.Covers)
	}

	// 回收站里的笔记仍然算引用：恢复它以后图必须还在。
	if _, err := d.Exec(
		`UPDATE notes SET deleted_at = ? WHERE uid = ?`, coverTestNow, noteBody); err != nil {
		t.Fatalf("标记回收站失败：%v", err)
	}
	if _, err := d.Exec(
		`UPDATE notes SET content = ? WHERE uid = ?`,
		"![图](/api/attachments/"+att+"/content)", noteBody); err != nil {
		t.Fatalf("改回收站笔记正文失败：%v", err)
	}
	refs, err = CountAttachmentRefs(ctx, d, att)
	if err != nil {
		t.Fatalf("三次统计失败：%v", err)
	}
	if refs.Notes != 1 {
		t.Fatalf("回收站里的笔记未被计入引用：notes=%d（恢复后正文里的图会 404）", refs.Notes)
	}

	// 不存在的附件 uid：0 / 0，不报错（上层据 Total()==0 直接放行删除）。
	refs, err = CountAttachmentRefs(ctx, d, "noSuchAttachment00001")
	if err != nil || refs.Total() != 0 {
		t.Fatalf("不存在的 uid 应为 0/0，实际 %d 处、err=%v", refs.Total(), err)
	}
}

// TestGetAttachmentStatsIncludesOrphans 钉住"全量聚合"：
// count / totalBytes 覆盖**全部行**（含待清理），待清理部分单列。
func TestGetAttachmentStatsIncludesOrphans(t *testing.T) {
	ctx, d := newCoverTestDB(t)
	id1 := seedNote(t, d, "noteStats000000000001", "", "{}")
	id2 := seedNote(t, d, "noteStats000000000002", "", "{}")
	seedAttachment(t, d, id1, "attStats0000000000001")
	seedAttachment(t, d, id2, "attStats0000000000002")

	st, err := GetAttachmentStats(ctx, d)
	if err != nil {
		t.Fatalf("统计失败：%v", err)
	}
	if st.Count != 2 || st.TotalBytes != 2048 {
		t.Fatalf("count/totalBytes = %d/%d，期望 2/2048", st.Count, st.TotalBytes)
	}
	if st.OrphanCount != 0 || st.OrphanBytes != 0 {
		t.Fatalf("还没有孤儿，待清理应为 0/0，实际 %d/%d", st.OrphanCount, st.OrphanBytes)
	}

	if err := MarkOrphan(ctx, d, "attStats0000000000001", coverTestNow); err != nil {
		t.Fatalf("标记待清理失败：%v", err)
	}
	st, err = GetAttachmentStats(ctx, d)
	if err != nil {
		t.Fatalf("二次统计失败：%v", err)
	}
	// 待清理的行仍算在总数里（行还在、文件还在），只是单列出来。
	if st.Count != 2 || st.OrphanCount != 1 || st.OrphanBytes != 1024 {
		t.Fatalf("标记后 = count %d / orphan %d / orphanBytes %d，期望 2/1/1024",
			st.Count, st.OrphanCount, st.OrphanBytes)
	}
}
