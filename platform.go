package main

import "fmt"

// pauseIfDoubleClick 双击启动时停住窗口，避免报错一闪而过
// 是否处于"独占控制台"由各平台的 consoleIsOurs 决定
func pauseIfDoubleClick() {
	if consoleIsOurs() {
		fmt.Print("\n按回车键退出...")
		fmt.Scanln()
	}
}
