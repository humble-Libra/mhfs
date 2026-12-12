package main

import (
	"errors"
	"fmt"
)

// errNoGUI 表示当前会话没有图形界面，调用方可以静默跳过自动开浏览器
var errNoGUI = errors.New("no graphical session")

// pauseIfDoubleClick 双击启动时停住窗口，避免报错一闪而过
// 是否处于"独占控制台"由各平台的 consoleIsOurs 决定
func pauseIfDoubleClick() {
	if consoleIsOurs() {
		fmt.Print("\n按回车键退出...")
		fmt.Scanln()
	}
}
