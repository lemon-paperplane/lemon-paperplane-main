//go:build !darwin && !windows

package update

import (
	"errors"
	"log"
)

func prepareMacApp(dataDir, current, zip string) (string, error) {
	return "", errors.New("not macOS")
}

// Linux 无头版在内核里直接替换自己（replaceBinary），不走升级程序。
func applyPlatform(plan Plan, logger *log.Logger) error {
	return errors.New("unsupported kind " + plan.Kind)
}

func relaunch(plan Plan, logger *log.Logger) {}
