//go:build windows

package util

// 5.12.5：`DATA_DIR` 不得位于网络文件系统（Windows 实现）。
//
// 用 `GetDriveTypeW`：返回 `DRIVE_REMOTE`（4）即为网络驱动器（SMB 映射的网络盘、
// UNC 路径映射的盘符）。这与 Linux 侧 `Statfs` 判 `f_type` 是同一种语义。
//
// 不引入 `golang.org/x/sys/windows` 之外的依赖：kernel32 随系统自带，
// 用惰性加载调用即可，避免为一次启动期探测拉进新的模块。

import (
	"fmt"
	"syscall"
	"unsafe"
)

// DRIVE_REMOTE 是 GetDriveTypeW 对"网络驱动器"的返回值。
const driveRemote = 4

var (
	kernel32     = syscall.NewLazyDLL("kernel32.dll")
	getDriveType = kernel32.NewProc("GetDriveTypeW")
)

// OnNetworkFS 判断 dir 所在盘是否为网络驱动器。
//
// 返回值 (isNetwork, err)：err != nil 表示**探测本身失败**，调用方按"未知"处理。
func OnNetworkFS(dir string) (bool, error) {
	// GetDriveTypeW 接受根路径（如 `C:\` 或 `\\server\share\`）。
	root := volumeRoot(dir)
	p, err := syscall.UTF16PtrFromString(root)
	if err != nil {
		return false, err
	}
	r, _, errno := getDriveType.Call(uintptr(unsafe.Pointer(p)))
	// 0 = DRIVE_UNKNOWN、1 = DRIVE_NO_ROOT_DIR：都表示**探测失败**（路径不存在或
	// 无法判定），不是"确认不是网络盘"。必须报成 error，让调用方按"未知"处理。
	if r == 0 || r == 1 {
		return false, fmt.Errorf("GetDriveTypeW 无法判定 %q（返回值 %d, errno=%v）", root, r, errno)
	}
	return r == driveRemote, nil
}

// volumeRoot 取路径的卷根（`C:\` 形式）。已是根或无法取到时原样返回。
func volumeRoot(dir string) string {
	if len(dir) >= 3 && dir[1] == ':' {
		return dir[:3]
	}
	// UNC（`\\server\share\...`）或已处理过的形态：原样交给 GetDriveTypeW。
	return dir
}
