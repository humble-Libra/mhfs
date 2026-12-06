//go:build !windows

package main

// consoleIsOurs 非 Windows 平台没有"双击独占控制台"的概念，按独占处理，
// 保证出错时提示不会一闪而过
func consoleIsOurs() bool { return true }
