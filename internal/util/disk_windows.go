//go:build windows

package util

import (
	"fmt"
	"syscall"

	"golang.org/x/sys/windows"
)

// FreeBytes 返回 dir 所在卷的可用字节数（5.10.3 的磁盘预检）。
//
// 取第一个出参 freeBytesAvailableToCaller（**调用者可获得**的字节数），
// 而不是第三个 totalNumberOfFreeBytes —— 后者含配额外的部分，磁盘配额
// 开启时会高估。与 Unix 侧用 Bavail 而非 Bfree 是同一条原则。
func FreeBytes(dir string) (uint64, error) {
	var avail, total, totalFree uint64
	p, err := syscall.UTF16PtrFromString(dir)
	if err != nil {
		return 0, fmt.Errorf("转换路径失败: %w", err)
	}
	if err := windows.GetDiskFreeSpaceEx(p, &avail, &total, &totalFree); err != nil {
		return 0, fmt.Errorf("查询磁盘余量失败: %w", err)
	}
	return avail, nil
}
