//go:build windows

package main

import (
	"bufio"
	"fmt"
	"strings"
	"syscall"
	"unsafe"
)

// interactiveStdin 判断标准输入是否连着真实控制台（而非管道/重定向）
func interactiveStdin() bool {
	k := syscall.NewLazyDLL("kernel32.dll")
	p := k.NewProc("GetFileType")
	h, err := syscall.GetStdHandle(syscall.STD_INPUT_HANDLE)
	if err != nil {
		return false
	}
	r, _, _ := p.Call(uintptr(h))
	return r == 2 // FILE_TYPE_CHAR
}

// readPassword 关闭回显读取一行；终端不支持时退化为普通读取
func readPassword(r *bufio.Reader, prompt string) string {
	fmt.Print(prompt)
	k := syscall.NewLazyDLL("kernel32.dll")
	getMode := k.NewProc("GetConsoleMode")
	setMode := k.NewProc("SetConsoleMode")
	h, _ := syscall.GetStdHandle(syscall.STD_INPUT_HANDLE)
	var mode uint32
	const enableEcho = 0x0004
	okMode := false
	if r1, _, _ := getMode.Call(uintptr(h), uintptr(unsafe.Pointer(&mode))); r1 != 0 {
		okMode = true
		setMode.Call(uintptr(h), uintptr(mode&^enableEcho))
	}
	line, _ := r.ReadString('\n')
	if okMode {
		setMode.Call(uintptr(h), uintptr(mode))
		fmt.Println()
	}
	return strings.TrimSpace(line)
}
