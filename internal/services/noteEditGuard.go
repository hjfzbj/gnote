package services

// 4.10「回收站条目可打开，但只能只读查看」的**服务端唯一守卫**。
//
// 此前只有 UpdateNote 与 task-status 各自内联了一条 deleted_at 判断，其余写
// 端点（置顶 / 收藏 / 归档 / 移动 / 改标签 / 批量操作 / 版本回滚 / 合并 / 复制）
// 全都能绕过：前端的 readOnly 只是 UI 拦截，直接调 API 就能改一篇"只读"笔记。
// 后果不只是状态被悄悄改掉 —— 恢复后那篇笔记会凭空多出收藏 / 归档标记，
// 而版本回滚还会制造新的历史版本，与 4.10 的只读约定直接冲突。
//
// 统一成两个函数后，所有写操作在事务内、改动发生**之前**先过一次判定；
// 单写连接 + BEGIN IMMEDIATE 保证判定与写入之间没有并发窗口。

import (
	"context"
	"database/sql"
	"strings"

	"notes/internal/apierr"
)

// trashReadOnlyErr 是统一的拒绝原因，措辞与 UpdateNote 既有口径一致。
func trashReadOnlyErr() error {
	return apierr.New(apierr.InvalidArgument, "笔记在回收站中，请先恢复再编辑")
}

// requireEditableUID 按 uid 取 id，并确认笔记存在且不在回收站。
func requireEditableUID(ctx context.Context, conn *sql.Conn, uid string) (int64, error) {
	var id int64
	var deleted sql.NullString
	err := conn.QueryRowContext(ctx,
		`SELECT id, deleted_at FROM notes WHERE uid = ?`, uid).Scan(&id, &deleted)
	if err == sql.ErrNoRows {
		return 0, apierr.New(apierr.NotFound, "笔记不存在")
	}
	if err != nil {
		return 0, err
	}
	if deleted.Valid {
		return 0, trashReadOnlyErr()
	}
	return id, nil
}

// requireEditableID 按主键确认笔记存在且不在回收站（批量、标签、版本回滚用）。
func requireEditableID(ctx context.Context, conn *sql.Conn, id int64) error {
	var deleted sql.NullString
	err := conn.QueryRowContext(ctx,
		`SELECT deleted_at FROM notes WHERE id = ?`, id).Scan(&deleted)
	if err == sql.ErrNoRows {
		return apierr.New(apierr.NotFound, "笔记不存在")
	}
	if err != nil {
		return err
	}
	if deleted.Valid {
		return trashReadOnlyErr()
	}
	return nil
}

// requireAllEditable 批量版：一次 COUNT 判完，避免 N 次点查，同时保持
// "整批要么全做要么全不做"的事务语义。
func requireAllEditable(ctx context.Context, conn *sql.Conn, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	ph := make([]string, len(ids))
	args := make([]interface{}, len(ids))
	for i, id := range ids {
		ph[i] = "?"
		args[i] = id
	}
	var trashed int
	err := conn.QueryRowContext(ctx,
		`SELECT count(*) FROM notes WHERE id IN (`+strings.Join(ph, ",")+`) AND deleted_at IS NOT NULL`,
		args...).Scan(&trashed)
	if err != nil {
		return err
	}
	if trashed > 0 {
		return apierr.New(apierr.InvalidArgument, "所选笔记中有回收站笔记，请先恢复再操作")
	}
	return nil
}
