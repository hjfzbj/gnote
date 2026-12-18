package services

// P9：登录鉴权保持"每请求一次 users 主键点查"，不引入进程内缓存；
// 改密后 token_version 递增，旧 token 在下一个请求即失效。

import (
	"strings"
	"testing"
)

func TestAuthLookupStaysPrimaryKeyPointQuery(t *testing.T) {
	ctx, d := newCoverTestDB(t)

	if err := Setup(ctx, d, "old-password-123", "2026-12-15T10:00:00Z"); err != nil {
		t.Fatalf("首次设置失败：%v", err)
	}
	st, err := LoadUserState(ctx, d)
	if err != nil || !st.Initialized || st.TokenVersion != 1 {
		t.Fatalf("初始状态 = %+v err=%v，期望已初始化且 tv=1", st, err)
	}

	if err := ChangePassword(ctx, d, "old-password-123", "new-password-456",
		"2026-12-15T10:05:00Z"); err != nil {
		t.Fatalf("改密失败：%v", err)
	}
	after, err := LoadUserState(ctx, d)
	if err != nil {
		t.Fatalf("改密后读取状态失败：%v", err)
	}
	if after.TokenVersion != st.TokenVersion+1 {
		t.Fatalf("改密后 token_version = %d，期望 %d（旧 token 必须失效）",
			after.TokenVersion, st.TokenVersion+1)
	}

	// 白盒：鉴权查询必须走 users 主键，不能退化成全表扫描。
	rows, err := d.Query(
		`EXPLAIN QUERY PLAN SELECT password_hash, token_version FROM users WHERE id = 1`)
	if err != nil {
		t.Fatalf("EXPLAIN 失败：%v", err)
	}
	defer func() { _ = rows.Close() }()
	plan := ""
	for rows.Next() {
		var id, parent, notUsed int
		var detail string
		if err := rows.Scan(&id, &parent, &notUsed, &detail); err != nil {
			t.Fatalf("读取执行计划失败：%v", err)
		}
		plan += detail + "\n"
	}
	if !strings.Contains(strings.ToUpper(plan), "INTEGER PRIMARY KEY") {
		t.Fatalf("鉴权查询未走主键点查：\n%s", plan)
	}
}
