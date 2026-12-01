package update

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows/registry"
)

const uninstallKey = `Software\Microsoft\Windows\CurrentVersion\Uninstall\{6E0B8E2A-2F4C-4B53-9A8D-5C1E7F3A9B21}_is1`

func prepareMacApp(dataDir, current, zip string) (string, error) {
	return "", errors.New("not macOS")
}

// applyPlatform：结束界面 → 安装包静默安装（它自己会处理改名后的新目录）/ 解压 zip 覆盖安装目录。
func applyPlatform(plan Plan, logger *log.Logger) error {
	killUI(plan.Target, logger)
	switch plan.Kind {
	case "windows-setup":
		logf := filepath.Join(filepath.Dir(plan.Log), "setup.log")
		cmd := exec.Command(plan.Package, "/VERYSILENT", "/SUPPRESSMSGBOXES", "/NORESTART", "/SP-", "/NOCANCEL", "/LOG="+logf)
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("setup: %w (see %s)", err, logf)
		}
		return nil
	case "windows-zip":
		return extractZip(plan.Package, plan.Target)
	}
	return errors.New("unsupported kind " + plan.Kind)
}

// killUI 结束安装目录里的界面（LemonPaperplane.exe）。
func killUI(dir string, logger *log.Logger) {
	ui := filepath.Join(dir, "LemonPaperplane.exe")
	out, _ := exec.Command("tasklist", "/FI", "IMAGENAME eq LemonPaperplane.exe", "/NH").Output()
	if !strings.Contains(strings.ToLower(string(out)), "lemonpaperplane.exe") {
		return
	}
	logger.Printf("closing %s", ui)
	c := exec.Command("taskkill", "/IM", "LemonPaperplane.exe")
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	_ = c.Run()
	time.Sleep(3 * time.Second)
	c = exec.Command("taskkill", "/F", "/IM", "LemonPaperplane.exe")
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	_ = c.Run()
	time.Sleep(time.Second)
}

// extractZip 解压免安装版 zip 覆盖安装目录（zip 里最外层是一个 LemonPaperplane 文件夹，去掉它）。
func extractZip(zipPath, dir string) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer zr.Close()
	prefix := ""
	if len(zr.File) > 0 {
		first := strings.SplitN(strings.ReplaceAll(zr.File[0].Name, `\`, "/"), "/", 2)[0] + "/"
		all := true
		for _, f := range zr.File {
			if !strings.HasPrefix(strings.ReplaceAll(f.Name, `\`, "/"), first) {
				all = false
				break
			}
		}
		if all {
			prefix = first
		}
	}
	root := filepath.Clean(dir)
	for _, f := range zr.File {
		name := strings.TrimPrefix(strings.ReplaceAll(f.Name, `\`, "/"), prefix)
		if name == "" {
			continue
		}
		dst := filepath.Join(root, filepath.FromSlash(name))
		if !strings.HasPrefix(dst, root+string(filepath.Separator)) {
			continue
		}
		if f.FileInfo().IsDir() {
			_ = os.MkdirAll(dst, 0o755)
			continue
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
		if err != nil {
			rc.Close()
			return err
		}
		_, err = io.Copy(out, rc)
		rc.Close()
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// relaunch 打开安装目录里的界面（安装包可能把目录换成了改名后的新目录：以卸载信息里的为准）。
func relaunch(plan Plan, logger *log.Logger) {
	dir := plan.Target
	if plan.Kind == "windows-setup" {
		if k, err := registry.OpenKey(registry.CURRENT_USER, uninstallKey, registry.QUERY_VALUE); err == nil {
			if v, _, err := k.GetStringValue("Inno Setup: App Path"); err == nil && v != "" {
				dir = v
			}
			k.Close()
		}
	}
	ui := filepath.Join(dir, "LemonPaperplane.exe")
	var cmd *exec.Cmd
	if plan.Relaunch == "ui" {
		cmd = exec.Command(ui)
	} else {
		cmd = exec.Command(ui, "--background")
	}
	cmd.Dir = dir
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x00000008 | 0x01000000} // DETACHED_PROCESS | CREATE_BREAKAWAY_FROM_JOB
	if err := cmd.Start(); err != nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x00000008}
		if err := cmd.Start(); err != nil {
			logger.Printf("start %s: %v", ui, err)
		}
	}
}
