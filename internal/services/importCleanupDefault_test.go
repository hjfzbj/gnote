package services

// D4：导入语法转换默认 off（方案书 1.2 的"唯一例外通道"）。
// 未勾选时正文必须逐字节保留；显式 on 才转换。

import (
	"strings"
	"testing"
)

func TestImportCleanupDefaultsOff(t *testing.T) {
	for _, raw := range []string{"", "off", "  "} {
		on, ae := ParseCleanup(raw)
		if ae != nil || on {
			t.Fatalf("ParseCleanup(%q) = %v/%v，期望 false/nil", raw, on, ae)
		}
	}
	if on, ae := ParseCleanup("on"); ae != nil || !on {
		t.Fatalf("ParseCleanup(on) = %v/%v，期望 true/nil", on, ae)
	}
	if _, ae := ParseCleanup("yes"); ae == nil {
		t.Fatalf("非法 cleanup 值应报错")
	}

	const body = "![[img.png]]\n%%注释%%\n正文一字不动"
	if got, used := convertWiki(body, false); got != body || used != 0 {
		t.Fatalf("cleanup=off 改写了正文：%q used=%d", got, used)
	}
	got, used := convertWiki(body, true)
	if used == 0 || !strings.Contains(got, "![img.png](img.png)") {
		t.Fatalf("cleanup=on 未转换文件嵌入：%q used=%d", got, used)
	}
}
