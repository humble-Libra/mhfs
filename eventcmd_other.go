//go:build !windows

package main

import (
	"context"
	"os/exec"
)

// newEventCmd 非 Windows 用 sh -c 执行命令行
func newEventCmd(ctx context.Context, cmdline string) *exec.Cmd {
	return exec.CommandContext(ctx, "sh", "-c", cmdline)
}
