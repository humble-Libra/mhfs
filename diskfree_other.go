//go:build !windows

package main

import "syscall"

// diskFreeBytes 返回目录所在分区对当前用户可用的空闲字节数
func diskFreeBytes(dir string) (uint64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0, err
	}
	return uint64(st.Bavail) * uint64(st.Bsize), nil
}
