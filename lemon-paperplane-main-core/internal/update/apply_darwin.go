package update

import (
	"errors"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/lemon-paperplane/lemon-paperplane-main/lemon-paperplane-main-core/internal/i18n"
)

const lsregister = "/System/Library/Frameworks/CoreServices.framework/Frameworks/LaunchServices.framework/Support/lsregister"

// prepareMacApp 在内核还在时解压并核对新 App（出错能直接在界面上提示，不必等内核退出）：
// 签名完好、Bundle ID 相同；当前 App 是证书签名的（不是临时签名）时，新 App 必须满足同一个签名要求。
func prepareMacApp(dataDir, current, zip string) (string, error) {
	stage := filepath.Join(dataDir, "updates", "stage")
	_ = os.RemoveAll(stage)
	if err := os.MkdirAll(stage, 0o755); err != nil {
		return "", err
	}
	if out, err := exec.Command("ditto", "-x", "-k", zip, stage).CombinedOutput(); err != nil {
		return "", errors.New(i18n.T("update.unpackFailed", strings.TrimSpace(string(out))))
	}
	ents, _ := os.ReadDir(stage)
	app := ""
	for _, e := range ents {
		if e.IsDir() && strings.HasSuffix(e.Name(), ".app") {
			app = filepath.Join(stage, e.Name())
			break
		}
	}
	if app == "" {
		return "", errors.New(i18n.T("update.unpackFailed", "no .app"))
	}
	if out, err := exec.Command("codesign", "--verify", "--deep", "--strict", app).CombinedOutput(); err != nil {
		return "", errors.New(i18n.T("update.badSignatureApp", strings.TrimSpace(string(out))))
	}
	if bundleID(app) == "" || bundleID(app) != bundleID(current) {
		return "", errors.New(i18n.T("update.badSignatureApp", "bundle identifier"))
	}
	if req := designated(current); strings.Contains(req, "certificate") {
		if out, err := exec.Command("codesign", "--verify", "-R", "="+req, app).CombinedOutput(); err != nil {
			return "", errors.New(i18n.T("update.badSignatureApp", strings.TrimSpace(string(out))))
		}
	}
	return app, nil
}

func bundleID(app string) string {
	out, err := exec.Command("plutil", "-extract", "CFBundleIdentifier", "raw", "-o", "-", filepath.Join(app, "Contents", "Info.plist")).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// designated 取 App 的签名要求文本（codesign -d -r- 的 designated => 那一行）。
func designated(app string) string {
	out, _ := exec.Command("codesign", "-d", "-r-", app).CombinedOutput()
	for _, l := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(l, "designated => ") {
			return strings.TrimPrefix(l, "designated => ")
		}
	}
	return ""
}

// applyPlatform：结束旧 App 里还在跑的进程 → 旧 App 挪开 → 新 App 放到原位置（名字跟新 App；改过名时顺便换名）→ 登记。
// 失败时把旧 App 放回去。
func applyPlatform(plan Plan, logger *log.Logger) error {
	if plan.Kind != "mac-app" {
		return errors.New("unsupported kind " + plan.Kind)
	}
	target := plan.Target
	dest := filepath.Join(filepath.Dir(target), filepath.Base(plan.Package))
	killBundle(target, logger)
	if dest != target {
		killBundle(dest, logger)
	}
	backup := filepath.Join(filepath.Dir(filepath.Dir(plan.Package)), "previous.app")
	_ = os.RemoveAll(backup)
	moved := []string{}
	for _, p := range []string{target, dest} {
		if _, err := os.Lstat(p); err != nil {
			continue
		}
		b := backup
		if len(moved) > 0 {
			b = strings.TrimSuffix(backup, ".app") + "-2.app"
			_ = os.RemoveAll(b)
		}
		if err := os.Rename(p, b); err != nil {
			restore(moved, logger)
			return err
		}
		moved = append(moved, p+"\x00"+b)
	}
	if err := os.Rename(plan.Package, dest); err != nil {
		if out, err2 := exec.Command("ditto", plan.Package, dest).CombinedOutput(); err2 != nil {
			logger.Printf("ditto: %s", out)
			_ = os.RemoveAll(dest)
			restore(moved, logger)
			return err
		}
	}
	_ = exec.Command(lsregister, "-f", dest).Run()
	if dest != target {
		_ = exec.Command(lsregister, "-u", target).Run()
	}
	for _, m := range moved {
		_, b, _ := strings.Cut(m, "\x00")
		_ = os.RemoveAll(b)
	}
	_ = os.RemoveAll(filepath.Dir(plan.Package))
	return nil
}

func restore(moved []string, logger *log.Logger) {
	for _, m := range moved {
		orig, b, _ := strings.Cut(m, "\x00")
		if err := os.Rename(b, orig); err != nil {
			logger.Printf("restore %s: %v", orig, err)
		}
	}
}

// killBundle 结束从这个 App 里运行的进程（界面；旧版本界面可能在内核退出后又把它拉起来）。
func killBundle(app string, logger *log.Logger) {
	pat := app + "/Contents/MacOS/"
	if exec.Command("pgrep", "-f", pat).Run() != nil {
		return
	}
	logger.Printf("terminating processes in %s", app)
	_ = exec.Command("pkill", "-TERM", "-f", pat).Run()
	for i := 0; i < 50; i++ {
		time.Sleep(100 * time.Millisecond)
		if exec.Command("pgrep", "-f", pat).Run() != nil {
			return
		}
	}
	_ = exec.Command("pkill", "-KILL", "-f", pat).Run()
	time.Sleep(500 * time.Millisecond)
}

// relaunch 重新打开 App：ui 打开窗口，background 只在菜单栏（内核由界面拉起）。
func relaunch(plan Plan, logger *log.Logger) {
	app := filepath.Join(filepath.Dir(plan.Target), filepath.Base(plan.Package))
	if _, err := os.Stat(app); err != nil {
		app = plan.Target
	}
	args := []string{"-a", app}
	if plan.Relaunch != "ui" {
		args = []string{"-g", "-a", app, "--args", "--background"}
	}
	if out, err := exec.Command("open", args...).CombinedOutput(); err != nil {
		logger.Printf("open %s: %v %s", app, err, out)
	}
}
