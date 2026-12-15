package services

// P4：图谱缓存有界 + BFS 边集在累积阶段就设硬上界。

import (
	"database/sql"
	"fmt"
	"testing"
)

func seedGraphNote(t *testing.T, d *sql.DB, uid, title string) int64 {
	t.Helper()
	res, err := d.Exec(
		`INSERT INTO notes(uid, title, content, aliases, metadata, created_at, updated_at)
		 VALUES(?, ?, '', '', '{}', ?, ?)`, uid, title, coverTestNow, coverTestNow)
	if err != nil {
		t.Fatalf("插入图谱笔记失败：%v", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		t.Fatalf("读回图谱笔记 id 失败：%v", err)
	}
	return id
}

func TestGraphCacheBounded(t *testing.T) {
	ctx, d := newCoverTestDB(t)
	graphMu.Lock()
	prevCache, prevOrder := graphCache, graphCacheOrder
	graphCache, graphCacheOrder = map[string]*GraphResult{}, nil
	graphMu.Unlock()
	t.Cleanup(func() {
		graphMu.Lock()
		graphCache, graphCacheOrder = prevCache, prevOrder
		graphMu.Unlock()
	})

	const n = 100
	uids := make([]string, 0, n)
	for i := 0; i < n; i++ {
		uid := fmt.Sprintf("graphCache%04d", i)
		seedGraphNote(t, d, uid, fmt.Sprintf("缓存 %d", i))
		uids = append(uids, uid)
	}
	for _, uid := range uids {
		if _, err := Graph(ctx, d, uid, 1, 20, false); err != nil {
			t.Fatalf("生成图谱失败：%v", err)
		}
	}
	graphMu.RLock()
	got := len(graphCache)
	graphMu.RUnlock()
	if got > graphCacheKeep {
		t.Fatalf("图谱缓存条目 = %d，超过上限 %d", got, graphCacheKeep)
	}
}

func TestGraphBFSStopsAtEdgeCap(t *testing.T) {
	ctx, d := newCoverTestDB(t)
	hubUID := "graphHub0000000000001"
	hubID := seedGraphNote(t, d, hubUID, "Hub")
	for i := 0; i < GraphMaxEdges+50; i++ {
		uid := fmt.Sprintf("graphLeaf%06d", i)
		id := seedGraphNote(t, d, uid, fmt.Sprintf("叶 %d", i))
		if _, err := d.Exec(
			`INSERT INTO note_links(source_note_id, target_note_id, target_uid,
			                        target_title, source_line, created_at)
			 VALUES(?, ?, ?, ?, 1, ?)`, hubID, id, uid, fmt.Sprintf("叶 %d", i), coverTestNow); err != nil {
			t.Fatalf("插入边失败：%v", err)
		}
	}
	res, err := bfsGraph(ctx, d, hubID, 1, GraphMaxNodes, false)
	if err != nil {
		t.Fatalf("BFS 失败：%v", err)
	}
	if !res.Truncated {
		t.Fatalf("hub 节点超过边上限时应置 Truncated=true")
	}
	if len(res.Edges) > GraphMaxEdges {
		t.Fatalf("边数 = %d，超过上限 %d", len(res.Edges), GraphMaxEdges)
	}
	if len(res.Nodes) > GraphMaxNodes {
		t.Fatalf("节点数 = %d，超过上限 %d", len(res.Nodes), GraphMaxNodes)
	}
}
