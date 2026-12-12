//go:build windows

package main

import (
	"os/exec"
	"syscall"
	"unsafe"
)

// consoleIsOurs 判断控制台是否只属于本进程（双击运行的情形）
func consoleIsOurs() bool {
	k := syscall.NewLazyDLL("kernel32.dll")
	p := k.NewProc("GetConsoleProcessList")
	var buf [8]uint32
	n, _, _ := p.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	return n == 1
}

// openURL 用系统默认浏览器打开地址，不等待进程退出
func openURL(url string) error {
	return exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
}
