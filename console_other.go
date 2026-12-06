//go:build !windows

package main

import (
	"bufio"
	"fmt"
	"os"
	"strings"
)

// interactiveStdin 判断标准输入是否连着终端（字符设备），而非管道/重定向
func interactiveStdin() bool {
	st, err := os.Stdin.Stat()
	if err != nil {
		return false
	}
	return st.Mode()&os.ModeCharDevice != 0
}

// readPassword 非 Windows 平台不关闭回显（避免引入 x/term 依赖），直接读一行
func readPassword(r *bufio.Reader, prompt string) string {
	fmt.Print(prompt)
	line, _ := r.ReadString('\n')
	fmt.Println()
	return strings.TrimSpace(line)
}
