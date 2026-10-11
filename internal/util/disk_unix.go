//go:build !windows

package util

import (
	"fmt"

	"golang.org/x/sys/unix"
)

// FreeBytes 返回 dir 所在文件系统的可用字节数（5.10.3 的磁盘预检）。
//
// 用 Bavail（**非 root 用户**可用的块数）而不是 Bfree（文件系统总空闲块数）：
// ext4 默认预留 5% 给 root，用 Bfree 会高估约 5%，对"磁盘快满了"这一场景
// 恰好是最危险的偏差方向。
func FreeBytes(dir string) (uint64, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(dir, &st); err != nil {
		return 0, fmt.Errorf("查询磁盘余量失败: %w", err)
	}
	return uint64(st.Bavail) * uint64(st.Bsize), nil
}
