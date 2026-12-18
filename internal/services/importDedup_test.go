package services

// B10：data URI 去重键不能用前 64 字符。
//
// 同类型 data URI 的前缀完全一致（`data:image/png;base64,`），旧键会把整批图片
// 判成同一张：只解码第一张，其余在 got 里查不到 → 「读取解码结果失败」。

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"
)

func TestDedupKeyDistinguishesDataURIs(t *testing.T) {
	// 两张图只有末尾不同，base64 前缀（含 data URI 头）在前 64 字符完全一致。
	shared := strings.Repeat("A", 200)
	a := "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte(shared+"X"))
	b := "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte(shared+"Y"))
	if len(a) < 64 || a[:64] != b[:64] {
		t.Fatalf("前置条件不成立：两个 data URI 前 64 字符应相同")
	}
	if dedupKey(a) == dedupKey(b) {
		t.Fatalf("去重键仍相同：%q", dedupKey(a))
	}

	ctx := context.Background()
	got := downloadAll(ctx, t.TempDir(), []string{a, b})
	if len(got) != 2 {
		t.Fatalf("解码结果 = %d 项，期望 2", len(got))
	}
	for _, raw := range []string{a, b} {
		res, ok := got[raw]
		if !ok {
			t.Fatalf("缺少 %q 的结果", raw)
		}
		if res.Err != nil || res.Path == "" || res.Size == 0 {
			t.Fatalf("解码失败：%+v", res)
		}
	}
	if got[a].Path == got[b].Path {
		t.Fatalf("两张不同图片落到了同一个临时文件")
	}
}
