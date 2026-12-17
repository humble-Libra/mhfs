//go:build !windows

package main

import (
	"os"
	"os/exec"
	"runtime"
)

// consoleIsOurs 非 Windows 平台没有"双击独占控制台"的概念，按独占处理，
// 保证出错时提示不会一闪而过
func consoleIsOurs() bool { return true }

// openURL 用系统默认浏览器打开地址，不等待进程退出。
// 无头 Linux（服务器/SSH/容器）没有 DISPLAY，直接返回错误，不去调 xdg-open
// 触发一堆 dbus/GTK 报错或阻塞。
func openURL(url string) error {
	if runtime.GOOS == "darwin" {
		return exec.Command("open", url).Start()
	}
	if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" && os.Getenv("XDG_SESSION_TYPE") != "wayland" {
		return errNoGUI
	}
	cmd := "xdg-open"
	if _, err := exec.LookPath(cmd); err != nil {
		return errNoGUI
	}
	return exec.Command(cmd, url).Start()
}

// markHiddenDir 非 Windows 平台没有隐藏属性，点开头的目录名本身就够用了
func markHiddenDir(path string) {}
