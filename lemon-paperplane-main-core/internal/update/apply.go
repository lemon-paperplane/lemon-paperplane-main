package update

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"time"

	"github.com/lemon-paperplane/lemon-paperplane-main/lemon-paperplane-main-core/internal/i18n"
	"github.com/lemon-paperplane/lemon-paperplane-main/lemon-paperplane-main-core/internal/proc"
)

// Plan 是交给升级程序（paperplane __apply-update <计划文件>）的计划。
type Plan struct {
	Kind     string `json:"kind"`     // mac-app | windows-setup | windows-zip
	Package  string `json:"package"`  // 已校验的安装包（Mac 是已解压、已核对签名的 .app）
	Target   string `json:"target"`   // 要替换的 .app / 安装目录
	WaitPID  int    `json:"waitPid"`  // 等这个内核进程退出
	Relaunch string `json:"relaunch"` // ui | background
	Version  string `json:"version"`
	Log      string `json:"log"`
	// NoRelaunch：测试时不重新打开 App（只在隔离数据目录下由 PAPERPLANE_UPDATE_NO_RELAUNCH 打开）
	NoRelaunch bool `json:"noRelaunch,omitempty"`
}

// detect 判断这份程序怎么升级：返回 种类、清单里的安装包键名、不能升级的原因。
func detect(exe string, headless bool) (kind, key, reason string) {
	if os.Getenv("PAPERPLANE_NO_UPDATE") != "" {
		return "", "", i18n.T("update.disabledEnv")
	}
	if os.Getenv("PAPERPLANE_DATA_DIR") != "" {
		if k := os.Getenv("PAPERPLANE_UPDATE_TEST_KIND"); k != "" {
			// 测试：在隔离数据目录下模拟某种安装方式（如在 Mac 上测 linux-binary 的替换与原地重启）
			return k, os.Getenv("PAPERPLANE_UPDATE_TEST_KEY"), ""
		}
		if os.Getenv("PAPERPLANE_UPDATE_FORCE") == "" {
			return "", "", i18n.T("update.testDataDir")
		}
	}
	switch runtime.GOOS {
	case "darwin":
		app := appBundle(exe)
		if app == "" {
			return "", "", i18n.T("update.notInstalled")
		}
		home, _ := os.UserHomeDir()
		parent := filepath.Dir(app)
		if parent != "/Applications" && parent != filepath.Join(home, "Applications") && os.Getenv("PAPERPLANE_UPDATE_FORCE") == "" {
			return "", "", i18n.T("update.notInstalled")
		}
		return "mac-app", "darwin-universal", ""
	case "windows":
		dir := filepath.Dir(exe)
		if _, err := os.Stat(filepath.Join(dir, "LemonPaperplane.exe")); err != nil {
			return "", "", i18n.T("update.notInstalled")
		}
		arch := "x64"
		if runtime.GOARCH == "arm64" {
			arch = "arm64"
		}
		if _, err := os.Stat(filepath.Join(dir, "unins000.exe")); err == nil {
			return "windows-setup", "windows-" + arch + "-setup", ""
		}
		return "windows-zip", "windows-" + arch + "-zip", ""
	case "linux":
		if !headless {
			return "", "", i18n.T("update.notInstalled")
		}
		return "linux-binary", "linux-" + linuxArch(), ""
	}
	return "", "", i18n.T("update.notInstalled")
}

// appBundle：…/X.app/Contents/MacOS/paperplane → …/X.app
func appBundle(exe string) string {
	macos := filepath.Dir(exe)
	contents := filepath.Dir(macos)
	app := filepath.Dir(contents)
	if filepath.Base(macos) != "MacOS" || filepath.Base(contents) != "Contents" || !strings.HasSuffix(app, ".app") {
		return ""
	}
	return app
}

func linuxArch() string {
	switch runtime.GOARCH {
	case "arm":
		v := "7"
		if bi, ok := debug.ReadBuildInfo(); ok {
			for _, s := range bi.Settings {
				if s.Key == "GOARM" && s.Value != "" {
					v = strings.TrimSuffix(strings.TrimSuffix(s.Value, ",softfloat"), ",hardfloat")
				}
			}
		}
		return "armv" + v
	}
	return runtime.GOARCH
}

func (m *Manager) apply(relaunch string) error {
	m.mu.Lock()
	pkg, man := m.pkg, m.manifest
	m.mu.Unlock()
	if pkg == "" || man == nil {
		return errors.New(i18n.T("update.notReady"))
	}
	m.set(func(s *Status) { s.State, s.Error = StateApplying, "" })
	fail := func(err error) error {
		m.opt.Logger.Printf("update: apply failed: %v", err)
		m.set(func(s *Status) { s.State, s.Error = StateReady, i18n.T("update.applyFailed", err.Error()) })
		return err
	}
	logPath := filepath.Join(m.opt.DataDir, "updates", "apply.log")
	if m.kind == "linux-binary" {
		if err := replaceBinary(m.opt.Exe, pkg, man.Version); err != nil {
			return fail(err)
		}
		m.opt.Logger.Printf("update: replaced %s with %s, restarting", m.opt.Exe, man.Version)
		if m.opt.Reexec != nil {
			go func() {
				time.Sleep(300 * time.Millisecond)
				m.opt.Reexec()
			}()
		}
		return nil
	}
	plan := Plan{Kind: m.kind, Package: pkg, WaitPID: os.Getpid(), Relaunch: relaunch, Version: man.Version, Log: logPath,
		NoRelaunch: os.Getenv("PAPERPLANE_DATA_DIR") != "" && os.Getenv("PAPERPLANE_UPDATE_NO_RELAUNCH") != ""}
	switch m.kind {
	case "mac-app":
		app, err := prepareMacApp(m.opt.DataDir, appBundle(m.opt.Exe), pkg)
		if err != nil {
			return fail(err)
		}
		plan.Package, plan.Target = app, appBundle(m.opt.Exe)
	case "windows-setup", "windows-zip":
		plan.Target = filepath.Dir(m.opt.Exe)
	default:
		return fail(errors.New(m.reason))
	}
	if err := startHelper(m.opt.DataDir, m.opt.Exe, plan); err != nil {
		return fail(err)
	}
	m.opt.Logger.Printf("update: helper started for %s (%s), shutting down", man.Version, m.kind)
	if m.opt.Shutdown != nil {
		go func() {
			time.Sleep(500 * time.Millisecond)
			m.opt.Shutdown()
		}()
	}
	return nil
}

// startHelper 把自己复制成 $DATA/updates/updater（不在要替换的目录里），写好计划，脱离内核启动它。
func startHelper(dataDir, exe string, plan Plan) error {
	dir := filepath.Join(dataDir, "updates")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	name := "updater"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	helper := filepath.Join(dir, name)
	_ = os.Remove(helper)
	if err := copyFile(exe, helper, 0o755); err != nil {
		return err
	}
	planPath := filepath.Join(dir, "plan.json")
	b, _ := json.MarshalIndent(plan, "", "  ")
	if err := os.WriteFile(planPath, b, 0o600); err != nil {
		return err
	}
	cmd := exec.Command(helper, "__apply-update", planPath)
	cmd.Env = append(os.Environ(), "PAPERPLANE_UPDATER=1")
	lf, _ := os.OpenFile(plan.Log, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if lf != nil {
		cmd.Stdout, cmd.Stderr = lf, lf
	}
	proc.PrepareDetached(cmd)
	if err := proc.StartDetached(cmd); err != nil {
		return err
	}
	if cmd.Process != nil {
		_ = cmd.Process.Release()
	}
	return nil
}

// RunHelper 是升级程序：等内核退出，换掉程序，再重新打开。
func RunHelper(args []string) error {
	if len(args) < 1 {
		return errors.New("usage: __apply-update <plan.json>")
	}
	b, err := os.ReadFile(args[0])
	if err != nil {
		return err
	}
	var plan Plan
	if err := json.Unmarshal(b, &plan); err != nil {
		return err
	}
	logger := log.New(os.Stderr, "updater ", log.LstdFlags)
	if plan.Log != "" {
		if f, err := os.OpenFile(plan.Log, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644); err == nil {
			logger.SetOutput(f)
			defer f.Close()
		}
	}
	logger.Printf("apply %s → %s (%s)", plan.Version, plan.Target, plan.Kind)
	waitExit(plan.WaitPID, 60*time.Second, logger)
	err = applyPlatform(plan, logger)
	if err != nil {
		logger.Printf("FAILED: %v", err)
	} else {
		logger.Printf("done")
	}
	if !plan.NoRelaunch {
		relaunch(plan, logger)
	}
	_ = os.Remove(args[0])
	return err
}

func waitExit(pid int, timeout time.Duration, logger *log.Logger) {
	if pid <= 0 {
		return
	}
	deadline := time.Now().Add(timeout)
	for proc.Alive(pid) && time.Now().Before(deadline) {
		time.Sleep(200 * time.Millisecond)
	}
	if proc.Alive(pid) {
		logger.Printf("pid %d still alive after %s, killing", pid, timeout)
		proc.KillGroup(pid)
		_ = proc.Kill(pid)
		time.Sleep(time.Second)
	}
}

func copyFile(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// replaceBinary（Linux 无头版）：新文件先放在旁边、确认能运行并报出新版本号，再原子替换自己。
func replaceBinary(exe, pkg, version string) error {
	tmp := exe + ".new"
	_ = os.Remove(tmp)
	if err := copyFile(pkg, tmp, 0o755); err != nil {
		if os.IsPermission(err) {
			return errors.New(i18n.T("update.noPermission", filepath.Dir(exe)))
		}
		return err
	}
	out, err := exec.Command(tmp, "version").Output()
	if err != nil || !strings.Contains(string(out), version) {
		_ = os.Remove(tmp)
		return errors.New(i18n.T("update.badBinary", strings.TrimSpace(string(out))))
	}
	if err := os.Rename(tmp, exe); err != nil {
		_ = os.Remove(tmp)
		if os.IsPermission(err) {
			return errors.New(i18n.T("update.noPermission", filepath.Dir(exe)))
		}
		return err
	}
	return nil
}
