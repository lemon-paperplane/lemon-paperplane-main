// Package update 是自动升级：查 GitHub「最新构建」里签过名的 update.json，版本比自己新就在后台下载并校验，
// 下好后状态变成 ready；用户点「更新并重启」（或客户端让远程服务器升级）时 Apply：
//
//   - Mac / Windows：把自己复制成独立的升级程序（paperplane __apply-update 计划文件），内核退出后由它
//     整体替换 .app / 静默运行安装包 / 解压 zip，再把程序重新打开；
//   - Linux 无头版：替换自己这个可执行文件，停掉运行后原地重新执行（PID 不变，systemd 下也能用）。
//
// 下载顺序：GitHub 直连重试 3 次 → 公共加速镜像依次各试一次 → 失败。不管从哪下，清单都要用编在程序里的
// Ed25519 公钥验签，安装包要对上清单里的大小与 SHA-256。
package update

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/lemon-paperplane/lemon-paperplane-main/lemon-paperplane-main-core/internal/i18n"
)

const (
	// PublicKey 验证 update.json 的签名（私钥在仓库 Secrets UPDATE_SIGNING_KEY，备份在 ~/Documents/LemonPaperplane-更新签名密钥）
	PublicKey = "eebK+vXVsPyTHYMy1U1S17wT4wz0J88TIddzMa2JV2A="
	// PortalBase 是官网同步的「最新构建」：官网启动器从 GitHub 同步、验签，安装包全部到齐后才指向新构建。优先从这里取
	PortalBase  = "https://product.lemonit.cn/lemon-paperplane/releases/latest-build/"
	portalLabel = "product.lemonit.cn"
	// ReleaseBase 是 GitHub「最新构建」发行版的下载地址前缀（官网取不到时用）
	ReleaseBase = "https://github.com/lemon-paperplane/lemon-paperplane-main/releases/download/latest-build/"

	firstCheckDelay = 20 * time.Second
	checkInterval   = 6 * time.Hour
	githubAttempts  = 3
	stallTimeout    = 60 * time.Second
)

// DefaultMirrors：GitHub 直连不通时依次尝试的公共加速镜像（前缀 + 完整 GitHub 地址）。2026-12 实测 gh-proxy.com 最快。
var DefaultMirrors = []string{"https://gh-proxy.com/", "https://ghfast.top/", "https://ghproxy.net/"}

// Manifest 是 update.json。
type Manifest struct {
	Product     string           `json:"product"`
	Version     string           `json:"version"`
	Commit      string           `json:"commit"`
	PublishedAt string           `json:"publishedAt"`
	Notes       string           `json:"notes"`
	Assets      map[string]Asset `json:"assets"`
}

// Asset 是清单里的一个安装包。
type Asset struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// Release 是给界面看的新版本信息。
type Release struct {
	Version     string `json:"version"`
	Commit      string `json:"commit,omitempty"`
	PublishedAt string `json:"publishedAt,omitempty"`
	Notes       string `json:"notes,omitempty"`
	Size        int64  `json:"size,omitempty"`
}

// 状态
const (
	StateIdle        = "idle"
	StateChecking    = "checking"
	StateUpToDate    = "uptodate"
	StateAvailable   = "available" // 有新版本，但这份程序不能自动升级（开发构建等），或还没开始下载
	StateDownloading = "downloading"
	StateReady       = "ready" // 已下载并校验，点「更新并重启」即可
	StateApplying    = "applying"
	StateError       = "error"
)

// Status 是 update.status 的结果，也是 update.changed 事件的数据。
type Status struct {
	Current   string     `json:"current"`
	Kind      string     `json:"kind,omitempty"` // mac-app | windows-setup | windows-zip | linux-binary
	Supported bool       `json:"supported"`
	Reason    string     `json:"reason,omitempty"` // 不能自动升级的原因
	State     string     `json:"state"`
	Latest    *Release   `json:"latest,omitempty"`
	Percent   float64    `json:"percent"` // 下载进度 0～100
	Error     string     `json:"error,omitempty"`
	Source    string     `json:"source,omitempty"` // github 或镜像主机名
	CheckedAt *time.Time `json:"checkedAt,omitempty"`
	Auto      bool       `json:"auto"` // 自动检查（设置 autoUpdate）
}

// Options 是创建参数。
type Options struct {
	DataDir  string
	Exe      string
	Version  string
	Headless bool // Linux 无头版（单文件）
	Logger   *log.Logger
	Publish  func(Status)
	Auto     func() bool
	Mirrors  func() []string
	// Shutdown：升级程序接手后让内核退出（停掉运行）
	Shutdown func()
	// Reexec：Linux 无头版换好文件后，停掉运行并原地重新执行自己
	Reexec func()
}

// Manager 管理自动升级。
type Manager struct {
	opt      Options
	kind     string
	assetKey string
	reason   string
	pubKey   ed25519.PublicKey
	portal   string // 官网地址前缀；测试时为空
	base     string
	mirrors  bool
	client   *http.Client

	mu       sync.Mutex
	st       Status
	manifest *Manifest
	pkg      string // 已下载并校验的安装包
	running  bool
	pending  string // 下载完自动应用（relaunch 方式）
	kick     chan struct{}
	ctx      context.Context
	stop     context.CancelFunc
}

// New 创建升级管理器（不联网）。
func New(o Options) *Manager {
	if o.Logger == nil {
		o.Logger = log.New(io.Discard, "", 0)
	}
	ctx, cancel := context.WithCancel(context.Background())
	m := &Manager{opt: o, portal: PortalBase, base: ReleaseBase, mirrors: true, kick: make(chan struct{}, 1), ctx: ctx, stop: cancel}
	m.kind, m.assetKey, m.reason = detect(o.Exe, o.Headless)
	if _, ok := parseVersion(o.Version); !ok && m.reason == "" {
		m.reason = i18n.T("update.devVersion", o.Version)
	}
	key, _ := base64.StdEncoding.DecodeString(PublicKey)
	m.pubKey = ed25519.PublicKey(key)
	// 测试用（只在隔离数据目录下生效）：本地发行目录与测试公钥
	if os.Getenv("PAPERPLANE_DATA_DIR") != "" {
		if b := os.Getenv("PAPERPLANE_UPDATE_BASE"); b != "" {
			m.portal, m.base, m.mirrors = "", strings.TrimRight(b, "/")+"/", false
		}
		if k := os.Getenv("PAPERPLANE_UPDATE_PUBKEY"); k != "" {
			if kb, err := base64.StdEncoding.DecodeString(k); err == nil && len(kb) == ed25519.PublicKeySize {
				m.pubKey = ed25519.PublicKey(kb)
			}
		}
	}
	m.client = &http.Client{Transport: &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
		ForceAttemptHTTP2:     true,
		MaxIdleConnsPerHost:   2,
	}}
	m.st = Status{Current: o.Version, Kind: m.kind, Supported: m.reason == "", Reason: m.reason, State: StateIdle}
	return m
}

// Start 开始定时检查（启动后 20 秒第一次，之后每 6 小时；关了自动检查就只在手动检查时查）。
func (m *Manager) Start() {
	m.cleanDownloads("")
	go func() {
		t := time.NewTimer(firstCheckDelay)
		defer t.Stop()
		for {
			manual := false
			select {
			case <-m.ctx.Done():
				return
			case <-t.C:
			case <-m.kick:
				manual = true
			}
			if manual || m.auto() {
				m.runCheck()
			}
			if !t.Stop() {
				select {
				case <-t.C:
				default:
				}
			}
			t.Reset(checkInterval)
		}
	}()
}

// Close 停止。
func (m *Manager) Close() { m.stop() }

func (m *Manager) auto() bool { return m.opt.Auto == nil || m.opt.Auto() }

// Status 返回当前状态。
func (m *Manager) Status() Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.st
	s.Auto = m.auto()
	if m.st.Latest != nil {
		l := *m.st.Latest
		s.Latest = &l
	}
	return s
}

func (m *Manager) set(fn func(s *Status)) {
	m.mu.Lock()
	fn(&m.st)
	m.mu.Unlock()
	if m.opt.Publish != nil {
		m.opt.Publish(m.Status())
	}
}

// Check 马上检查一次（在后台进行，结果看状态 / 事件）。
func (m *Manager) Check() Status {
	select {
	case m.kick <- struct{}{}:
	default:
	}
	return m.Status()
}

// Apply 更新并重启。还没下载好时先下载，下好后自动应用。relaunch：ui = 重新打开窗口，background = 只在菜单栏 / 托盘。
func (m *Manager) Apply(relaunch string) error {
	if relaunch != "ui" {
		relaunch = "background"
	}
	m.mu.Lock()
	if m.reason != "" {
		m.mu.Unlock()
		return errors.New(m.reason)
	}
	state, pkg := m.st.State, m.pkg
	if state == StateApplying {
		m.mu.Unlock()
		return nil
	}
	if state != StateReady || pkg == "" {
		m.pending = relaunch
		m.mu.Unlock()
		m.Check()
		return nil
	}
	m.mu.Unlock()
	return m.apply(relaunch)
}

// RunCheck 同步检查一次（有新版本就下载），命令行 paperplane update 用。
func (m *Manager) RunCheck() { m.runCheck() }

func (m *Manager) runCheck() {
	m.mu.Lock()
	if m.running {
		m.mu.Unlock()
		return
	}
	m.running = true
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		m.running = false
		m.mu.Unlock()
	}()
	m.set(func(s *Status) { s.State, s.Error, s.Percent = StateChecking, "", 0 })
	ctx, cancel := context.WithTimeout(m.ctx, 2*time.Hour)
	defer cancel()
	man, src, err := m.fetchManifest(ctx)
	now := time.Now()
	if err != nil {
		m.opt.Logger.Printf("update: check failed: %v", err)
		m.set(func(s *Status) {
			s.State, s.Error, s.CheckedAt = StateError, i18n.T("update.checkFailed", err.Error()), &now
		})
		return
	}
	rel := &Release{Version: man.Version, Commit: man.Commit, PublishedAt: man.PublishedAt, Notes: man.Notes}
	asset, hasAsset := man.Assets[m.assetKey]
	if hasAsset {
		rel.Size = asset.Size
	}
	if !newer(man.Version, m.opt.Version) {
		m.set(func(s *Status) { s.State, s.Latest, s.CheckedAt, s.Source = StateUpToDate, rel, &now, src })
		return
	}
	m.mu.Lock()
	m.manifest = man
	m.mu.Unlock()
	if m.reason != "" {
		m.set(func(s *Status) { s.State, s.Latest, s.CheckedAt, s.Source = StateAvailable, rel, &now, src })
		return
	}
	if !hasAsset {
		m.set(func(s *Status) {
			s.State, s.Latest, s.CheckedAt, s.Error = StateError, rel, &now, i18n.T("update.noAsset", man.Version, m.assetKey)
		})
		return
	}
	m.set(func(s *Status) {
		s.State, s.Latest, s.CheckedAt, s.Source, s.Percent = StateDownloading, rel, &now, src, 0
	})
	path, src2, err := m.download(ctx, man.Version, asset, src)
	if err != nil {
		m.opt.Logger.Printf("update: download %s failed: %v", asset.Name, err)
		m.set(func(s *Status) { s.State, s.Error = StateError, i18n.T("update.downloadFailed", err.Error()) })
		m.mu.Lock()
		m.pending = ""
		m.mu.Unlock()
		return
	}
	m.cleanDownloads(man.Version)
	m.mu.Lock()
	m.pkg = path
	pending := m.pending
	m.pending = ""
	m.mu.Unlock()
	m.set(func(s *Status) { s.State, s.Percent, s.Source = StateReady, 100, src2 })
	m.opt.Logger.Printf("update: %s ready (%s)", man.Version, path)
	if pending != "" {
		if err := m.apply(pending); err != nil {
			m.opt.Logger.Printf("update: apply: %v", err)
		}
	}
}

// ---------------------------------------------------------------- 下载

type candidate struct {
	url, label string
}

// candidates：先官网，再 GitHub 直连重试 3 次，最后依次走公共加速镜像。prefer 是清单实际下载成功的来源：
// 清单是从某个镜像下到的（官网和 GitHub 都不通），安装包就先从那个镜像下，再试官网，最后再试一次 GitHub。
func (m *Manager) candidates(name, prefer string) []candidate {
	direct := m.base + name
	var site []candidate
	if m.portal != "" {
		site = append(site, candidate{m.portal + name, portalLabel})
	}
	var gh []candidate
	for i := 0; i < githubAttempts; i++ {
		gh = append(gh, candidate{direct, "github"})
	}
	if !m.mirrors {
		return append(site, gh...)
	}
	var ms []candidate
	mirrors := DefaultMirrors
	if m.opt.Mirrors != nil {
		if ms := m.opt.Mirrors(); len(ms) > 0 {
			mirrors = ms
		}
	}
	for _, p := range mirrors {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if !strings.HasSuffix(p, "/") {
			p += "/"
		}
		label := p
		if u, err := url.Parse(p); err == nil && u.Host != "" {
			label = u.Host
		}
		ms = append(ms, candidate{p + direct, label})
	}
	if prefer == "" || prefer == "github" || prefer == "cache" || prefer == portalLabel {
		return append(append(site, gh...), ms...)
	}
	var first, rest []candidate
	for _, c := range ms {
		if c.label == prefer {
			first = append(first, c)
		} else {
			rest = append(rest, c)
		}
	}
	return append(append(append(first, site...), rest...), gh[0])
}

func (m *Manager) fetchManifest(ctx context.Context) (*Manifest, string, error) {
	var lastErr error
	prev := ""
	for i, c := range m.candidates("update.json", "") {
		if c.label == "github" && prev == "github" {
			if err := sleepCtx(ctx, time.Duration(i)*2*time.Second); err != nil {
				return nil, "", err
			}
		}
		prev = c.label
		body, err := m.getSmall(ctx, c.url)
		if err != nil {
			lastErr = err
			continue
		}
		sigURL := strings.TrimSuffix(c.url, "update.json") + "update.json.sig"
		sig, err := m.getSmall(ctx, sigURL)
		if err != nil {
			lastErr = err
			continue
		}
		raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(sig)))
		if err != nil || !ed25519.Verify(m.pubKey, body, raw) {
			lastErr = errors.New(i18n.T("update.badSignature", c.label))
			continue
		}
		var man Manifest
		if err := json.Unmarshal(body, &man); err != nil || man.Version == "" {
			lastErr = errors.New(i18n.T("update.badManifest"))
			continue
		}
		return &man, c.label, nil
	}
	return nil, "", lastErr
}

func (m *Manager) getSmall(ctx context.Context, u string) ([]byte, error) {
	cctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, "GET", u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "LemonPaperplane/"+m.opt.Version)
	req.Header.Set("Cache-Control", "no-cache")
	resp, err := m.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("%s: HTTP %d", hostOf(u), resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 1<<20))
}

// download 下到 $DATA/updates/<版本>/<文件名>：断点续传，核对大小与 SHA-256。
func (m *Manager) download(ctx context.Context, version string, a Asset, prefer string) (string, string, error) {
	dir := filepath.Join(m.opt.DataDir, "updates", safeSeg(version))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", "", err
	}
	final := filepath.Join(dir, safeSeg(a.Name))
	if ok, _ := verifyFile(final, a); ok {
		return final, "cache", nil
	}
	part := final + ".part"
	var lastErr error
	prev := ""
	for i, c := range m.candidates(a.Name, prefer) {
		if c.label == "github" && prev == "github" {
			if err := sleepCtx(ctx, time.Duration(i)*3*time.Second); err != nil {
				return "", "", err
			}
		}
		prev = c.label
		m.set(func(s *Status) { s.Source = c.label })
		err := m.fetchTo(ctx, c.url, part, a.Size)
		if err != nil {
			if ctx.Err() != nil {
				return "", "", ctx.Err()
			}
			lastErr = fmt.Errorf("%s: %w", c.label, err)
			m.opt.Logger.Printf("update: %v", lastErr)
			continue
		}
		ok, err := verifyFile(part, a)
		if !ok {
			_ = os.Remove(part)
			if err == nil {
				err = errors.New(i18n.T("update.checksum", a.Name))
			}
			lastErr = fmt.Errorf("%s: %w", c.label, err)
			continue
		}
		if err := os.Rename(part, final); err != nil {
			return "", "", err
		}
		return final, c.label, nil
	}
	return "", "", lastErr
}

// fetchTo 续传下载：.part 已有一部分就带 Range；60 秒没收到数据算卡住。
func (m *Manager) fetchTo(ctx context.Context, u, part string, total int64) error {
	var have int64
	if st, err := os.Stat(part); err == nil {
		have = st.Size()
		if total > 0 && have >= total {
			_ = os.Remove(part)
			have = 0
		}
	}
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, "GET", u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "LemonPaperplane/"+m.opt.Version)
	if have > 0 {
		req.Header.Set("Range", "bytes="+strconv.FormatInt(have, 10)+"-")
	}
	resp, err := m.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	flag := os.O_CREATE | os.O_WRONLY
	switch resp.StatusCode {
	case http.StatusPartialContent:
		flag |= os.O_APPEND
	case http.StatusOK:
		flag |= os.O_TRUNC
		have = 0
	default:
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	f, err := os.OpenFile(part, flag, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	timer := time.AfterFunc(stallTimeout, cancel)
	defer timer.Stop()
	buf := make([]byte, 64<<10)
	done := have
	lastPub := time.Time{}
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			timer.Reset(stallTimeout)
			if _, err := f.Write(buf[:n]); err != nil {
				return err
			}
			done += int64(n)
			if total > 0 && time.Since(lastPub) > 300*time.Millisecond {
				lastPub = time.Now()
				p := float64(done) * 100 / float64(total)
				m.set(func(s *Status) { s.Percent = float64(int(p*10)) / 10 })
			}
		}
		if rerr == io.EOF {
			return nil
		}
		if rerr != nil {
			if cctx.Err() != nil && ctx.Err() == nil {
				return errors.New(i18n.T("update.stalled"))
			}
			return rerr
		}
	}
}

func verifyFile(p string, a Asset) (bool, error) {
	f, err := os.Open(p)
	if err != nil {
		return false, nil
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return false, err
	}
	if a.Size > 0 && n != a.Size {
		return false, nil
	}
	return strings.EqualFold(hex.EncodeToString(h.Sum(nil)), a.SHA256), nil
}

// cleanDownloads 删掉其他版本的下载（keep 为空时只留 updates/ 下的升级程序与日志）。
func (m *Manager) cleanDownloads(keep string) {
	dir := filepath.Join(m.opt.DataDir, "updates")
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		if !e.IsDir() || e.Name() == safeSeg(keep) || strings.HasPrefix(e.Name(), "stage") {
			continue
		}
		if keep == "" && !newer(e.Name(), m.opt.Version) {
			_ = os.RemoveAll(filepath.Join(dir, e.Name()))
			continue
		}
		if keep != "" {
			_ = os.RemoveAll(filepath.Join(dir, e.Name()))
		}
	}
}

// ---------------------------------------------------------------- 版本

func parseVersion(v string) ([]int, bool) {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	if v == "" {
		return nil, false
	}
	var out []int
	for _, p := range strings.Split(v, ".") {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return nil, false
		}
		out = append(out, n)
	}
	return out, true
}

// newer：a 比 b 新（按数字逐段比较）。版本号是「主.次.main 提交数」，每次提交加一。
func newer(a, b string) bool {
	x, ok1 := parseVersion(a)
	y, ok2 := parseVersion(b)
	if !ok1 || !ok2 {
		return false
	}
	for i := 0; i < len(x) || i < len(y); i++ {
		var p, q int
		if i < len(x) {
			p = x[i]
		}
		if i < len(y) {
			q = y[i]
		}
		if p != q {
			return p > q
		}
	}
	return false
}

func safeSeg(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '/' || r == '\\' || r == ':' || r < 32 {
			return '_'
		}
		return r
	}, s)
}

func hostOf(u string) string {
	if p, err := url.Parse(u); err == nil {
		return p.Host
	}
	return u
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}
