//go:build !windows

package app

import (
	"os"
	"syscall"
)

// execSelf 原地执行（升级后的）自己：PID 不变，参数与环境照旧。
func execSelf(exe string) error {
	return syscall.Exec(exe, os.Args, os.Environ())
}
