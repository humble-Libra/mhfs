//go:build !windows

package main

// 8.3 短名是 Windows 独有的文件系统行为，其它平台不需要还原
func longFormPath(p string) string { return "" }
