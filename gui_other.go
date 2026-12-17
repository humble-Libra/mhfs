//go:build !windows

package main

// 非 Windows 平台没有图形界面版；-gui 由 main.go 先检查 guiSupported 并给出提示。
const guiSupported = false

func runGUI(s *Server, autoOpen bool) int { return 0 }
