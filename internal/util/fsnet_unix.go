//go:build !windows

package util

// 5.12.5：`DATA_DIR` 不得位于网络文件系统。
//
// SQLite 官方明确说明 WAL 模式不适用于网络文件系统：`-shm` 依赖的共享内存与
// POSIX 建议锁在 NFS / SMB 上语义不可靠，**可能直接导致数据库损坏**。而把自托管
// 服务的数据目录挂到 NAS 共享目录，恰恰是个人部署里最常见的做法之一。
//
// 命中 → 启动失败（由 cmd/server 决定），打印明确的恢复指引。
// **检测本身失败（系统调用出错 / 平台不支持）→ 只返回 false 并让调用方打 WARN，
// 不阻止启动**：宁可漏过一次，也不能因为一个探测把用户的服务卡在启动不了的状态。

import "golang.org/x/sys/unix"

// 常见的网络文件系统魔数。命中其中任一即判定为网络文件系统。
//
// 只列"确实常见且后果严重"的几种：NFS / SMB(CIFS) / SMB2 超级魔数 / Ceph / Lustre /
// 9P（容器与虚拟机共享目录常见）/ AFS / 部分 FUSE 之上跑的网络栈。
// 未覆盖的类型靠"检测失败不阻断"这一条兜底。
const (
	nfsSuperMagic   = 0x6969
	smbSuperMagic   = 0x517B
	smb2MagicNumber = 0xFE534D42
	cifsMagicNumber = 0xFF534D42
	cephSuperMagic  = 0x00C36400
	lustreSuperMag  = 0x0BD00BD0
	v9fsMagic       = 0x01021997
	afsSuperMagic   = 0x5346414F
	afsMagic        = 0x6B414653
	fuseSuperMagic  = 0x65735546
)

// OnNetworkFS 判断 dir 所在文件系统是否为网络文件系统。
//
// 返回值 (isNetwork, err)：err != nil 表示**探测本身失败**（不是"确认是网络盘"），
// 调用方必须按"未知"处理而不得据此阻断启动。
func OnNetworkFS(dir string) (bool, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(dir, &st); err != nil {
		return false, err
	}
	// st.Type 在不同架构上符号性不一致（如 386 上为 int32），统一转 uint64 比较。
	t := uint64(st.Type)
	switch t {
	case nfsSuperMagic, smbSuperMagic, smb2MagicNumber, cifsMagicNumber,
		cephSuperMagic, lustreSuperMag, v9fsMagic,
		afsSuperMagic, afsMagic, fuseSuperMagic:
		return true, nil
	}
	return false, nil
}
