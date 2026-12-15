package handlers

// B8：PUT /api/notes/:uid 的 metadata 入口校验。
//
// 非对象 metadata 若放行，services.SetMentionTruncated 会把反序列化失败的输入
// 归一成 `{}` 并照常推进 version —— 用户看到 200，封面 / 别名 / 自定义属性却被
// 静默清空。本用例断言四类非对象请求返回 400 且库内内容与 version 不变。

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"notes/internal/db"
	"notes/internal/services"
)

func newNoteHandlerTest(t *testing.T) (*gin.Engine, *sql.DB) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	ctx := context.Background()
	st, err := db.OpenWithMigrations(ctx, t.TempDir())
	if err != nil {
		t.Fatalf("临时库启动失败：%v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	h := NewNoteHandler(st.DB)
	r := gin.New()
	r.PUT("/api/notes/:uid", h.Update)
	return r, st.DB
}

func TestUpdateNoteRejectsNonObjectMetadata(t *testing.T) {
	r, d := newNoteHandlerTest(t)
	ctx := context.Background()
	const richMeta = `{"cover":"coverUid0000000000001","aliases":["别名"],"icon":"📝","imageSizes":{"a":1}}`

	cases := []struct {
		name      string
		metadata  string
		wantCode  int
		wantMeta  string
		wantAfter int
	}{
		{name: "字符串", metadata: `"hello"`, wantCode: 400, wantMeta: richMeta, wantAfter: 1},
		{name: "数字", metadata: `123`, wantCode: 400, wantMeta: richMeta, wantAfter: 1},
		{name: "数组", metadata: `[1,2]`, wantCode: 400, wantMeta: richMeta, wantAfter: 1},
		{name: "null", metadata: `null`, wantCode: 400, wantMeta: richMeta, wantAfter: 1},
		{name: "空对象", metadata: `{}`, wantCode: 200, wantMeta: `{}`, wantAfter: 2},
		{name: "合法对象", metadata: `{"icon":"✅"}`, wantCode: 200, wantMeta: `{"icon":"✅"}`, wantAfter: 2},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			n, err := services.CreateNote(ctx, d, services.CreateNoteInput{
				Title: "metadata 校验", Content: "正文",
			}, "2026-12-15T10:00:00Z")
			if err != nil {
				t.Fatalf("建笔记失败：%v", err)
			}
			if _, err := d.Exec(`UPDATE notes SET metadata = ? WHERE id = ?`, richMeta, n.ID); err != nil {
				t.Fatalf("写入初始 metadata 失败：%v", err)
			}

			body, _ := json.Marshal(map[string]any{
				"title": "metadata 校验", "content": "正文",
				"metadata": json.RawMessage(tc.metadata), "version": 1,
			})
			req := httptest.NewRequest(http.MethodPut, "/api/notes/"+n.UID, bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)

			if w.Code != tc.wantCode {
				t.Fatalf("状态码 = %d，期望 %d，响应=%s", w.Code, tc.wantCode, w.Body.String())
			}
			var gotMeta string
			var gotVersion int
			if err := d.QueryRow(`SELECT metadata, version FROM notes WHERE id = ?`, n.ID).
				Scan(&gotMeta, &gotVersion); err != nil {
				t.Fatalf("读回失败：%v", err)
			}
			if gotVersion != tc.wantAfter {
				t.Fatalf("version = %d，期望 %d", gotVersion, tc.wantAfter)
			}
			if tc.wantCode == 400 && gotMeta != tc.wantMeta {
				t.Fatalf("非法请求改写了 metadata：%s", gotMeta)
			}
			if tc.wantCode == 200 && tc.name == "合法对象" && gotMeta != tc.wantMeta {
				t.Fatalf("合法对象未按请求写入：%s", gotMeta)
			}
		})
	}
}
