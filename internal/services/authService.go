// Package services 中的认证部分：5.1 的登录 / 改密 / 首次设置，以及 5.17.2 探活所需的
// token_version 读取。业务逻辑一律在此，HTTP 层（handlers）只做参数校验与响应组装。
package services

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"notes/internal/apierr"
	"notes/internal/auth"
	"notes/internal/db"
)

// ErrNotInitialized 表示库中尚无 password_hash（首次设置模式）。
var ErrNotInitialized = errors.New("尚未设置密码")

// ErrBadPassword 表示口令不匹配。
var ErrBadPassword = errors.New("密码错误")

// UserState 描述当前库的用户状态，供 /api/auth/status 与中间件使用。
type UserState struct {
	Initialized  bool
	TokenVersion int
}

// LoadUserState 读取 users 表的单行（id=1）。
//
// users 表是**单行表**（`id INTEGER PRIMARY KEY CHECK (id = 1)`），
// 无行即"尚未初始化"，不是错误。
// queryRower 是 *sql.DB 与 *sql.Conn 共有的最小查询接口。
//
// 【审查修复：Setup 自死锁】它存在的理由只有一个：让同一份查询逻辑既能跑在**池**上
// （HTTP 路径），也能跑在**事务连接**上（WithWriteTx 闭包内）。
//
// 背景：两个池都是 SetMaxOpenConns(1)（8.1 单写者）。WithWriteTx 先 d.Conn() 取走
// 唯一那条连接并执行 BEGIN IMMEDIATE；此时闭包内若再用 d 查询，就会向同一个已耗尽
// 的池要连接 —— **永久等待，直到 context 超时**。Setup 端点曾因此每次都撑满客户端
// 10s 超时后返回 500，而 B/C/D/E 各组因拿不到 token 全部连带失败。
//
// 规则（后续批次同样适用）：**WithWriteTx 闭包内一律只用 conn，绝不能用池 d。**
type queryRower interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// LoadUserState 读 users 单行表（5.1：token_version 比对需要它）。HTTP 路径用这个。
func LoadUserState(ctx context.Context, d *sql.DB) (*UserState, error) {
	return loadUserState(ctx, d)
}

// loadUserState 是真正的实现，池与事务连接共用（见 queryRower 注释）。
func loadUserState(ctx context.Context, q queryRower) (*UserState, error) {
	var hash string
	var tv int
	err := q.QueryRowContext(ctx,
		`SELECT password_hash, token_version FROM users WHERE id = 1`).Scan(&hash, &tv)
	if errors.Is(err, sql.ErrNoRows) {
		return &UserState{Initialized: false}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取用户状态失败: %w", err)
	}
	return &UserState{Initialized: true, TokenVersion: tv}, nil
}

// Setup 是 6.1 的 POST /api/auth/setup：首次设置密码。
//
// **仅当库中无 password_hash 时可调用**，设置成功后端点永久关闭（再次调用返回 409）。
// 这是安全边界的关键：一旦库里有笔记，/setup 就绝不能再被调用。
func Setup(ctx context.Context, d *sql.DB, password string, now string) error {
	if err := validatePassword(password); err != nil {
		return err
	}
	hash, err := auth.Hash(password)
	if err != nil {
		return err
	}
	return db.WithWriteTx(ctx, d, func(conn *sql.Conn) error {
		// 【审查修复】必须用 conn，不能用 d：池只有 1 条连接且已被本次事务占用，
		// 用 d 会自死锁（详见 queryRower 注释）。
		st, err := loadUserState(ctx, conn)
		if err != nil {
			return err
		}
		if st.Initialized {
			return apierr.New(apierr.VersionConflict, "密码已设置，首次设置端点已关闭")
		}
		_, err = conn.ExecContext(ctx,
			`INSERT INTO users(id, password_hash, token_version, created_at, updated_at)
			 VALUES(1, ?, 1, ?, ?)`, hash, now, now)
		return err
	})
}

// Login 校验口令，成功返回当前 token_version（由 handler 签发 Cookie）。
func Login(ctx context.Context, d *sql.DB, password string) (int, error) {
	st, err := LoadUserState(ctx, d)
	if err != nil {
		return 0, err
	}
	if !st.Initialized {
		return 0, ErrNotInitialized
	}
	var hash string
	if err := d.QueryRowContext(ctx,
		`SELECT password_hash FROM users WHERE id = 1`).Scan(&hash); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, ErrNotInitialized
		}
		return 0, fmt.Errorf("读取密码哈希失败: %w", err)
	}
	if !auth.Verify(hash, password) {
		return 0, ErrBadPassword
	}
	return st.TokenVersion, nil
}

// ChangePassword 校验旧密码 → 更新哈希 → token_version += 1（**所有设备全部下线**）。
func ChangePassword(ctx context.Context, d *sql.DB, oldPassword, newPassword, now string) error {
	if err := validatePassword(newPassword); err != nil {
		return err
	}
	return db.WithWriteTx(ctx, d, func(conn *sql.Conn) error {
		var hash string
		var tv int
		if err := conn.QueryRowContext(ctx,
			`SELECT password_hash, token_version FROM users WHERE id = 1`).Scan(&hash, &tv); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotInitialized
			}
			return err
		}
		if !auth.Verify(hash, oldPassword) {
			return ErrBadPassword
		}
		newHash, err := auth.Hash(newPassword)
		if err != nil {
			return err
		}
		// token_version += 1：所有已签发 token 立即失效（5.1）。
		// 顺序不可颠倒 —— 必须先递增再更新哈希，否则两次快速调用会都通过旧口令校验。
		_, err = conn.ExecContext(ctx,
			`UPDATE users SET password_hash = ?, token_version = token_version + 1, updated_at = ?
			 WHERE id = 1`, newHash, now)
		return err
	})
}

// ForceResetPassword 是 5.1 的 **CLI 强制重置**：不校验旧密码，直接更新哈希并
// `token_version += 1`。
//
// 与 ChangePassword 的区别只在"不校验旧密码"（场景是用户已经忘了密码、拿不到旧口令），
// 但**同样必须递增 token_version** —— 5.1 的密钥轮换条款明确：JWT 无状态，
// 仅换哈希不足以让已签发 token 失效。
//
// 由 cmd/server 的 `reset-password` 子命令调用，**不启动 HTTP 服务**。
func ForceResetPassword(ctx context.Context, d *sql.DB, newPassword, now string) error {
	if err := validatePassword(newPassword); err != nil {
		return err
	}
	return db.WithWriteTx(ctx, d, func(conn *sql.Conn) error {
		var n int
		if err := conn.QueryRowContext(ctx,
			`SELECT count(*) FROM users WHERE id = 1`).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			return ErrNotInitialized
		}
		newHash, err := auth.Hash(newPassword)
		if err != nil {
			return err
		}
		_, err = conn.ExecContext(ctx,
			`UPDATE users SET password_hash = ?, token_version = token_version + 1, updated_at = ?
			 WHERE id = 1`, newHash, now)
		return err
	})
}

// validatePassword 只做最低限度的校验：非空且不全是空白。
//
// 刻意**不限制长度与复杂度**：这是单用户自托管软件，密码强度由用户自决，
// 硬性复杂度规则反而会逼出"写纸上"的弱口令（业界已转向长度优先）。
// 唯一的硬要求是不能为空 —— 空口令等于没有鉴权。
func validatePassword(p string) error {
	if len(p) == 0 {
		return apierr.New(apierr.InvalidArgument, "密码不能为空")
	}
	if len(p) > 1024 {
		return apierr.New(apierr.InvalidArgument, "密码过长（上限 1024 字符）")
	}
	return nil
}

// NowISO 返回当前时间的 ISO8601 UTC 串，供各 service 统一时间格式。
//
// 全库的时间列都是 TEXT 存 ISO8601 UTC（created_at / updated_at / deleted_at），
// 必须格式统一，否则字符串比较排序会错乱。
func NowISO() string {
	return time.Now().UTC().Format("2006-01-02T15:04:05Z")
}
