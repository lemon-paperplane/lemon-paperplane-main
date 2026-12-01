package app

import "errors"

// execSelf：Windows 不原地重启（由升级程序重新打开）。
func execSelf(exe string) error { return errors.New("re-exec is not supported on Windows") }
