//go:build windows

package main

import (
	"context"
	"os/exec"
	"syscall"
)

// newEventCmd Windows 下用 cmd /S /C 执行原始命令行（保留命令内部的引号与重定向）
func newEventCmd(ctx context.Context, cmdline string) *exec.Cmd {
	c := exec.CommandContext(ctx, "cmd")
	c.SysProcAttr = &syscall.SysProcAttr{CmdLine: `cmd /S /C "` + cmdline + `"`}
	return c
}
