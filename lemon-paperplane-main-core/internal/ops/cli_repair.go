package ops

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// oldInstallName 是改名前的 App / 安装目录名（Lemon Paperplane.app、%LOCALAPPDATA%\Programs\Lemon Paperplane）。
const oldInstallName = "Lemon Paperplane"

// RepairCLILinks：App 改名或挪了位置后，之前「安装命令行工具」留下的 paperplane 链接（Mac）
// 或用户 PATH 里的安装目录（Windows）会指向已经不存在的旧位置，这里改成指向当前这一份。
// 只修指向已不存在位置的那些；测试数据目录（PAPERPLANE_DATA_DIR）下什么都不动。返回修过的位置。
func RepairCLILinks(exe string) []string {
	if exe == "" || os.Getenv("PAPERPLANE_DATA_DIR") != "" {
		return nil
	}
	switch runtime.GOOS {
	case "windows":
		return repairCLIPathWindows(exe)
	case "darwin":
		// 只认装在 /Applications 里的正式包，开发构建（DerivedData 等）不去改用户的链接
		if !strings.HasPrefix(exe, "/Applications/") || !strings.HasSuffix(exe, ".app/Contents/MacOS/paperplane") {
			return nil
		}
	default:
		return nil
	}
	home, _ := os.UserHomeDir()
	var fixed []string
	for _, d := range []string{"/usr/local/bin", filepath.Join(home, ".local", "bin")} {
		link := filepath.Join(d, "paperplane")
		st, err := os.Lstat(link)
		if err != nil || st.Mode()&os.ModeSymlink == 0 {
			continue
		}
		target, err := os.Readlink(link)
		if err != nil || target == exe || filepath.Base(target) != "paperplane" {
			continue
		}
		if _, err := os.Stat(target); err == nil {
			continue // 指向的程序还在（别的安装），不动
		}
		if os.Remove(link) == nil && os.Symlink(exe, link) == nil {
			fixed = append(fixed, link)
		}
	}
	return fixed
}
