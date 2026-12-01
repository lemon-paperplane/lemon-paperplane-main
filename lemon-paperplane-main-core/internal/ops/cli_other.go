//go:build !windows

package ops

func installCLIWindows(exe string) (any, error) { return nil, nil }

func repairCLIPathWindows(exe string) []string { return nil }
