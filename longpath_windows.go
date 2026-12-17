//go:build windows

package main

import (
	"path/filepath"
	"syscall"
	"unsafe"
)

var procGetLongPathNameW = syscall.NewLazyDLL("kernel32.dll").NewProc("GetLongPathNameW")

func getLongPathName(path string) string {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return ""
	}
	n, _, _ := procGetLongPathNameW.Call(uintptr(unsafe.Pointer(p)), 0, 0)
	if n == 0 {
		return ""
	}
	buf := make([]uint16, int(n)+1)
	r, _, _ := procGetLongPathNameW.Call(uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if r == 0 || int(r) >= len(buf) {
		return ""
	}
	return syscall.UTF16ToString(buf[:int(r)])
}

// longFormPath 把路径里可能存在的 Windows 8.3 短名（如 ENV~1 / SSH~1）还原成长名。
// 目标文件可能尚不存在：逐级向上找到存在的祖先解析，再把剩余段拼回去。
func longFormPath(p string) string {
	clean := filepath.Clean(p)
	cur := clean
	var tail []string
	for {
		if lp := getLongPathName(cur); lp != "" {
			for i := len(tail) - 1; i >= 0; i-- {
				lp = filepath.Join(lp, tail[i])
			}
			return lp
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return ""
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
}
