// Package fetch 是「完成后取回」的客户端一侧，跑在客户端的本机内核里：
//
//   - 服务器（本机或远程）的运行配置上存「取哪些文件、什么时候取」（engine.FetchSpec）；
//   - 这台电脑上存「放到哪个文件夹、保留几次」（Target，按 服务器 instanceId + 工程 + 运行配置）；
//   - 本机内核盯着设了 Target 的服务器的运行事件，运行结束（按 when）就把匹配到的文件下载到
//     <文件夹>/<运行配置名>_<日期时间>/：每次取回整体一个新文件夹，先下到隐藏的 .partial 文件夹，全部完成再改名。
//
// 远程服务器经网关连接时由网关通知（Attach），网关关掉后访问密钥仍留在内存里继续盯，内核退出即忘；
// 界面启动时可以用 fetch.watch 把设了取回的其他服务器也交给内核盯。
package fetch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/lemon-paperplane/lemon-paperplane-main/lemon-paperplane-main-core/internal/engine"
	"github.com/lemon-paperplane/lemon-paperplane-main/lemon-paperplane-main-core/internal/i18n"
	"github.com/lemon-paperplane/lemon-paperplane-main/lemon-paperplane-main-core/internal/model"
)

const (
	historyMax  = 200
	maxKeep     = 1000
	workers     = 4
	publishGap  = 250 * time.Millisecond
	partialMark = ".partial"
)

// Target 是这台电脑上的取回设置。
type Target struct {
	ServerID    string    `json:"serverId"`
	ServerName  string    `json:"serverName"`
	URL         string    `json:"url,omitempty"` // 远程服务器的地址与指纹（不含密钥），界面启动时据此找出要交给内核盯的服务器
	Fingerprint string    `json:"fingerprint,omitempty"`
	Trusted     bool      `json:"trusted,omitempty"`
	ProjectID   string    `json:"projectId"`
	ConfigID    string    `json:"configId"`
	ConfigName  string    `json:"configName,omitempty"`
	Dir         string    `json:"dir"`  // 本机文件夹（绝对路径）；每次取回在里面新建一个文件夹
	Keep        int       `json:"keep"` // 只保留最近几次（0 = 全部保留）；多出来的移到废纸篓
	UpdatedAt   time.Time `json:"updatedAt"`
}

// Server 描述一台可以取回的服务器。
type Server struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	URL         string `json:"url,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
	Trusted     bool   `json:"trusted,omitempty"`
	Watching    bool   `json:"watching"`
}

// RemoteServer 是网关交给取回管理器的一台远程服务器（访问密钥只在内存里）。
type RemoteServer struct {
	URL         string
	Fingerprint string
	Trusted     bool
	Token       string
	Client      *http.Client
	Info        json.RawMessage // 服务器的 system.info
}

type srcState struct {
	meta    Server
	src     source
	cancel  context.CancelFunc
	handled map[string]bool // 已处理（或连上时已经结束）的运行
}

type job struct {
	mu      sync.Mutex
	j       model.FetchJob
	cancel  context.CancelFunc
	lastPub time.Time
	done    atomic.Int64
}

func (j *job) snapshot() model.FetchJob {
	j.mu.Lock()
	defer j.mu.Unlock()
	s := j.j
	s.DoneBytes = j.done.Load()
	s.Unmatched = append([]string(nil), j.j.Unmatched...)
	return s
}

// Manager 管理取回。
type Manager struct {
	e      *engine.Engine
	dir    string
	logger *log.Logger
	ctx    context.Context
	stop   context.CancelFunc

	mu      sync.Mutex
	targets []*Target
	history []model.FetchJob // 已结束的，新的在后
	active  map[string]*job
	sources map[string]*srcState
	seq     int
}

// New 创建取回管理器并开始盯本机（有本机的取回设置时）。
func New(e *engine.Engine, logger *log.Logger) *Manager {
	ctx, cancel := context.WithCancel(context.Background())
	m := &Manager{e: e, dir: filepath.Join(e.Layout.Root, "fetch"), logger: logger, ctx: ctx, stop: cancel,
		active: map[string]*job{}, sources: map[string]*srcState{}}
	_ = os.MkdirAll(m.dir, 0o755)
	m.load()
	m.mu.Lock()
	m.sources[e.InstanceID()] = &srcState{meta: Server{ID: e.InstanceID(), Name: i18n.T("fetch.local")}, src: &localSource{e: e}, handled: map[string]bool{}}
	m.ensureWatchLocked(e.InstanceID())
	m.mu.Unlock()
	go m.cleanPartials()
	return m
}

// LocalID 是本机内核的 instanceId。
func (m *Manager) LocalID() string { return m.e.InstanceID() }

// Close 停止全部取回与监听。
func (m *Manager) Close() { m.stop() }

// ServerIDOf 从 system.info 算出服务器编号：新版本服务器有 instanceId；老版本用指纹或地址。
func ServerIDOf(info json.RawMessage, url, fingerprint string) (id, name string) {
	var si struct {
		InstanceID string `json:"instanceId"`
		Hostname   string `json:"hostname"`
	}
	_ = json.Unmarshal(info, &si)
	switch {
	case si.InstanceID != "":
		id = si.InstanceID
	case fingerprint != "":
		id = "fp:" + strings.ToLower(strings.TrimPrefix(fingerprint, "sha256:"))
	default:
		id = "url:" + url
	}
	name = si.Hostname
	if name == "" {
		name = url
	}
	return id, name
}

// AttachRemote 记下一台远程服务器（网关打开时、fetch.watch 时调用），有取回设置就开始盯它的运行。返回服务器编号。
func (m *Manager) AttachRemote(rs RemoteServer) string {
	id, name := ServerIDOf(rs.Info, rs.URL, rs.Fingerprint)
	if id == m.LocalID() {
		return id // 连的就是自己（测试时）
	}
	src := &remoteSource{base: strings.TrimRight(rs.URL, "/"), client: rs.Client, token: rs.Token}
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.sources[id]
	if st == nil {
		st = &srcState{handled: map[string]bool{}}
		m.sources[id] = st
	}
	changed := st.src == nil
	if old, ok := st.src.(*remoteSource); ok && (old.token != src.token || old.base != src.base) {
		changed = true
	}
	st.meta = Server{ID: id, Name: name, URL: rs.URL, Fingerprint: rs.Fingerprint, Trusted: rs.Trusted}
	if changed {
		if st.cancel != nil {
			st.cancel()
			st.cancel = nil
		}
		st.src = src
	}
	// 地址 / 指纹变了（换了 IP、换了证书）：更新取回设置里存的，界面启动时才找得到
	dirty := false
	for _, t := range m.targets {
		if t.ServerID == id && (t.URL != rs.URL || t.Fingerprint != rs.Fingerprint || t.Trusted != rs.Trusted || t.ServerName != name) {
			t.URL, t.Fingerprint, t.Trusted, t.ServerName = rs.URL, rs.Fingerprint, rs.Trusted, name
			dirty = true
		}
	}
	if dirty {
		m.saveTargetsLocked()
	}
	m.ensureWatchLocked(id)
	return id
}

// ensureWatchLocked：有这台服务器的取回设置且有来源就盯着，没有设置就停。
func (m *Manager) ensureWatchLocked(id string) {
	st := m.sources[id]
	if st == nil || st.src == nil {
		return
	}
	need := false
	for _, t := range m.targets {
		if t.ServerID == id {
			need = true
			break
		}
	}
	if !need {
		if st.cancel != nil {
			st.cancel()
			st.cancel = nil
		}
		return
	}
	if st.cancel != nil {
		return
	}
	ctx, cancel := context.WithCancel(m.ctx)
	st.cancel = cancel
	go m.watchLoop(ctx, id, st, st.src)
}

func (m *Manager) watchLoop(ctx context.Context, id string, st *srcState, src source) {
	backoff := 2 * time.Second
	first := true
	for ctx.Err() == nil {
		err := src.watch(ctx, func() {
			backoff = 2 * time.Second
			// 连上（或重连）后补一遍：第一次连上时已经结束的运行只记下不取；断线期间结束的照常取
			runs, err := src.runs(ctx)
			if err != nil {
				return
			}
			for _, r := range runs {
				if r.EndedAt == nil {
					continue
				}
				if first {
					m.mu.Lock()
					st.handled[r.ID] = true
					m.mu.Unlock()
					continue
				}
				m.onRun(id, st, r)
			}
			first = false
		}, func(r model.Run) { m.onRun(id, st, r) })
		if ctx.Err() != nil {
			return
		}
		if errors.Is(err, errUnauthorized) {
			m.logger.Printf("fetch: %s rejected the access key, stop watching", id)
			m.mu.Lock()
			if st.src == src {
				st.src = nil
				st.cancel = nil
			}
			m.mu.Unlock()
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		if backoff < 30*time.Second {
			backoff *= 2
		}
	}
}

// onRun：运行结束且这台电脑设了取回 → 按服务器上的 when 决定取不取。
func (m *Manager) onRun(serverID string, st *srcState, r model.Run) {
	if r.EndedAt == nil {
		return
	}
	m.mu.Lock()
	if st.handled[r.ID] {
		m.mu.Unlock()
		return
	}
	st.handled[r.ID] = true
	if len(st.handled) > 5000 {
		st.handled = map[string]bool{r.ID: true}
	}
	t := m.findTargetLocked(serverID, r.ProjectID, r.ConfigID)
	src := st.src
	m.mu.Unlock()
	if t == nil || src == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(m.ctx, 30*time.Second)
		defer cancel()
		spec, err := src.spec(ctx, r.ProjectID, r.ConfigID)
		if err != nil || spec == nil || len(spec.Rules) == 0 {
			return
		}
		switch spec.FetchWhen() {
		case "manual":
			return
		case "success":
			if !runSucceeded(r) {
				return
			}
		}
		_, _ = m.Start(serverID, r.ProjectID, r.ConfigID, r.Name, r.ID, "auto")
	}()
}

func runSucceeded(r model.Run) bool {
	if r.StoppedByUser || r.Error != "" || r.State == model.RunFailed {
		return false
	}
	return r.ExitCode == nil || *r.ExitCode == 0
}

func (m *Manager) findTargetLocked(serverID, projectID, configID string) *Target {
	for _, t := range m.targets {
		if t.ServerID == serverID && t.ProjectID == projectID && t.ConfigID == configID {
			cp := *t
			return &cp
		}
	}
	return nil
}

// ---------------------------------------------------------------- 本机设置

// GetTarget 取这台电脑上的取回设置（没有时为 nil）。
func (m *Manager) GetTarget(serverID, projectID, configID string) *Target {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.findTargetLocked(serverID, projectID, configID)
}

// SetTarget 设置（dir 为空时删除）这台电脑上的取回文件夹与保留次数。
func (m *Manager) SetTarget(serverID, projectID, configID, configName, dir string, keep int) (*Target, error) {
	dir = strings.TrimSpace(dir)
	if dir != "" {
		if strings.HasPrefix(dir, "~") {
			home, _ := os.UserHomeDir()
			dir = filepath.Join(home, strings.TrimPrefix(strings.TrimPrefix(dir, "~"), string(filepath.Separator)))
		}
		if !filepath.IsAbs(dir) {
			return nil, &engine.UserError{Msg: i18n.T("fetch.targetNotAbs", dir)}
		}
		dir = filepath.Clean(dir)
	}
	if keep < 0 || keep > maxKeep {
		return nil, &engine.UserError{Msg: i18n.T("fetch.keepRange")}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []*Target
	var found *Target
	for _, t := range m.targets {
		if t.ServerID == serverID && t.ProjectID == projectID && t.ConfigID == configID {
			found = t
			continue
		}
		out = append(out, t)
	}
	if dir == "" {
		m.targets = out
		m.saveTargetsLocked()
		m.ensureWatchLocked(serverID)
		return nil, nil
	}
	t := found
	if t == nil {
		t = &Target{ServerID: serverID, ProjectID: projectID, ConfigID: configID}
	}
	if st := m.sources[serverID]; st != nil {
		t.ServerName, t.URL, t.Fingerprint, t.Trusted = st.meta.Name, st.meta.URL, st.meta.Fingerprint, st.meta.Trusted
	}
	if configName != "" {
		t.ConfigName = configName
	}
	t.Dir, t.Keep, t.UpdatedAt = dir, keep, time.Now()
	m.targets = append(out, t)
	m.saveTargetsLocked()
	m.ensureWatchLocked(serverID)
	cp := *t
	return &cp, nil
}

// Servers 列出设了取回的服务器（界面启动时用地址 + 指纹找出对应的已保存服务器，用 fetch.watch 交给内核盯）。
func (m *Manager) Servers() []Server {
	m.mu.Lock()
	defer m.mu.Unlock()
	seen := map[string]bool{}
	var out []Server
	for _, t := range m.targets {
		if seen[t.ServerID] || t.ServerID == m.LocalID() {
			continue
		}
		seen[t.ServerID] = true
		s := Server{ID: t.ServerID, Name: t.ServerName, URL: t.URL, Fingerprint: t.Fingerprint, Trusted: t.Trusted}
		if st := m.sources[t.ServerID]; st != nil && st.cancel != nil {
			s.Watching = true
		}
		out = append(out, s)
	}
	return out
}

// ---------------------------------------------------------------- 取回

// Start 开始一次取回（同一个运行配置已经在取回时返回那一次）。
func (m *Manager) Start(serverID, projectID, configID, configName, runID, trigger string) (model.FetchJob, error) {
	m.mu.Lock()
	t := m.findTargetLocked(serverID, projectID, configID)
	if t == nil {
		m.mu.Unlock()
		return model.FetchJob{}, &engine.UserError{Msg: i18n.T("fetch.noTarget")}
	}
	st := m.sources[serverID]
	if st == nil || st.src == nil {
		m.mu.Unlock()
		return model.FetchJob{}, &engine.UserError{Msg: i18n.T("fetch.serverGone")}
	}
	for _, j := range m.active {
		s := j.snapshot()
		if s.ServerID == serverID && s.ProjectID == projectID && s.ConfigID == configID {
			m.mu.Unlock()
			return s, nil
		}
	}
	if configName == "" {
		configName = t.ConfigName
	}
	if configName == "" {
		configName = configID
	}
	if configName != t.ConfigName && configName != configID {
		// 记下最新的名字（文件夹名用它）
		for _, x := range m.targets {
			if x.ServerID == serverID && x.ProjectID == projectID && x.ConfigID == configID {
				x.ConfigName = configName
			}
		}
		m.saveTargetsLocked()
	}
	m.seq++
	ctx, cancel := context.WithCancel(m.ctx)
	j := &job{cancel: cancel, j: model.FetchJob{
		ID: fmt.Sprintf("f%d-%d", time.Now().UnixMilli(), m.seq), ServerID: serverID, ServerName: st.meta.Name,
		ProjectID: projectID, ConfigID: configID, ConfigName: configName, RunID: runID, Trigger: trigger,
		State: "running", StartedAt: time.Now(),
	}}
	m.active[j.j.ID] = j
	src := st.src
	m.mu.Unlock()
	m.publish(j, true)
	go m.execute(ctx, j, src, *t)
	return j.snapshot(), nil
}

// Cancel 取消进行中的取回。
func (m *Manager) Cancel(id string) error {
	m.mu.Lock()
	j := m.active[id]
	m.mu.Unlock()
	if j == nil {
		return &engine.UserError{Msg: i18n.T("fetch.notFound")}
	}
	j.cancel()
	return nil
}

// Jobs 返回某台服务器的取回（进行中的在前，然后是历史，新的在前）。projectID / configID 为空表示不限。
func (m *Manager) Jobs(serverID, projectID, configID string, activeOnly bool, limit int) []model.FetchJob {
	m.mu.Lock()
	defer m.mu.Unlock()
	ok := func(s model.FetchJob) bool {
		return s.ServerID == serverID && (projectID == "" || s.ProjectID == projectID) && (configID == "" || s.ConfigID == configID)
	}
	out := []model.FetchJob{}
	for _, j := range m.active {
		if s := j.snapshot(); ok(s) {
			out = append(out, s)
		}
	}
	sort.Slice(out, func(a, b int) bool { return out[a].StartedAt.After(out[b].StartedAt) })
	if !activeOnly {
		for i := len(m.history) - 1; i >= 0; i-- {
			if ok(m.history[i]) {
				out = append(out, m.history[i])
			}
		}
	}
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

func (m *Manager) publish(j *job, force bool) {
	j.mu.Lock()
	if !force && time.Since(j.lastPub) < publishGap {
		j.mu.Unlock()
		return
	}
	j.lastPub = time.Now()
	j.mu.Unlock()
	m.e.Bus.Publish(model.EvFetch, j.snapshot())
}

func (m *Manager) finish(j *job, state, dir, errMsg string) {
	now := time.Now()
	j.mu.Lock()
	j.j.State, j.j.Dir, j.j.Error, j.j.EndedAt, j.j.Current = state, dir, errMsg, &now, ""
	j.mu.Unlock()
	s := j.snapshot()
	m.mu.Lock()
	delete(m.active, s.ID)
	m.history = append(m.history, s)
	if len(m.history) > historyMax {
		m.history = m.history[len(m.history)-historyMax:]
	}
	m.saveHistoryLocked()
	m.mu.Unlock()
	m.publish(j, true)
	if state == "failed" {
		m.logger.Printf("fetch %s (%s/%s): %s", s.ID, s.ProjectID, s.ConfigName, errMsg)
	}
}

func (m *Manager) execute(ctx context.Context, j *job, src source, t Target) {
	defer j.cancel()
	fail := func(err error) {
		if ctx.Err() != nil {
			m.finish(j, "cancelled", "", i18n.T("fetch.cancelled"))
			return
		}
		m.finish(j, "failed", "", err.Error())
	}
	mctx, mcancel := context.WithTimeout(ctx, 2*time.Minute)
	match, err := src.match(mctx, t.ProjectID, t.ConfigID)
	mcancel()
	if err != nil {
		fail(err)
		return
	}
	if match.Spec == nil || len(match.Spec.Rules) == 0 {
		m.finish(j, "failed", "", i18n.T("fetch.noRules"))
		return
	}
	j.mu.Lock()
	j.j.Files, j.j.Bytes, j.j.Unmatched = len(match.Files), match.Bytes, match.Unmatched
	j.mu.Unlock()
	if len(match.Files) == 0 {
		m.finish(j, "empty", "", "")
		return
	}
	if err := os.MkdirAll(t.Dir, 0o755); err != nil {
		m.finish(j, "failed", "", i18n.T("fetch.mkdir", t.Dir, err.Error()))
		return
	}
	folder := safeName(j.j.ConfigName) + "_" + j.j.StartedAt.Format("20060102-150405")
	tmp := filepath.Join(t.Dir, "."+folder+partialMark)
	_ = os.RemoveAll(tmp)
	if err := os.Mkdir(tmp, 0o755); err != nil {
		m.finish(j, "failed", "", i18n.T("fetch.mkdir", tmp, err.Error()))
		return
	}
	m.publish(j, true)

	// 4 路并行下载（HTTP/2 同一条连接上多路复用，小文件多时不会被往返延迟拖慢）
	files := make(chan engine.FetchFile)
	var firstErr error
	var emu sync.Mutex
	setErr := func(err error) {
		emu.Lock()
		if firstErr == nil {
			firstErr = err
		}
		emu.Unlock()
	}
	dctx, dcancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for f := range files {
				if dctx.Err() != nil {
					continue
				}
				if err := m.download(dctx, j, src, t.ProjectID, tmp, f); err != nil {
					setErr(err)
					dcancel()
				}
			}
		}()
	}
	for _, f := range match.Files {
		if dctx.Err() != nil {
			break
		}
		files <- f
	}
	close(files)
	wg.Wait()
	dcancel()
	if firstErr == nil && ctx.Err() != nil {
		firstErr = ctx.Err()
	}
	if firstErr != nil {
		_ = os.RemoveAll(tmp)
		fail(firstErr)
		return
	}
	final := uniqueDir(t.Dir, folder)
	if err := os.Rename(tmp, final); err != nil {
		_ = os.RemoveAll(tmp)
		fail(err)
		return
	}
	m.finish(j, "succeeded", final, "")
	if t.Keep > 0 {
		m.prune(t)
	}
}

// download 下载一个文件到 .partial 文件夹里（目标位置不能跳出去：位置是服务器给的）。
func (m *Manager) download(ctx context.Context, j *job, src source, projectID, tmp string, f engine.FetchFile) error {
	rel := safeRel(f.Dest)
	if rel == "" {
		return nil
	}
	dest := filepath.Join(tmp, rel)
	if !strings.HasPrefix(dest, tmp+string(filepath.Separator)) {
		return nil
	}
	j.mu.Lock()
	j.j.Current = f.Dest
	j.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	rc, size, err := src.open(ctx, projectID, f.Path)
	if err != nil {
		return fmt.Errorf("%s: %w", f.Dest, err)
	}
	defer rc.Close()
	out, err := os.Create(dest)
	if err != nil {
		return err
	}
	pw := &progressWriter{w: out, add: func(n int64) {
		j.done.Add(n)
		m.publish(j, false)
	}}
	n, err := io.Copy(pw, rc)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("%s: %w", f.Dest, err)
	}
	if size >= 0 && n != size {
		return errors.New(i18n.T("fetch.incomplete", f.Dest, n, size))
	}
	if !f.ModTime.IsZero() {
		_ = os.Chtimes(dest, f.ModTime, f.ModTime)
	}
	j.mu.Lock()
	j.j.DoneFiles++
	j.mu.Unlock()
	m.publish(j, false)
	return nil
}

type progressWriter struct {
	w   io.Writer
	add func(int64)
}

func (p *progressWriter) Write(b []byte) (int, error) {
	n, err := p.w.Write(b)
	if n > 0 {
		p.add(int64(n))
	}
	return n, err
}

// prune：只保留最近 Keep 次，更早的取回文件夹移到废纸篓（只动自己建的、还在这个文件夹里的）。
func (m *Manager) prune(t Target) {
	m.mu.Lock()
	var dirs []string
	for i := len(m.history) - 1; i >= 0; i-- {
		h := m.history[i]
		if h.ServerID == t.ServerID && h.ProjectID == t.ProjectID && h.ConfigID == t.ConfigID && h.State == "succeeded" && h.Dir != "" &&
			filepath.Dir(h.Dir) == t.Dir {
			dirs = append(dirs, h.Dir)
		}
	}
	m.mu.Unlock()
	kept := 0
	for _, d := range dirs {
		if st, err := os.Stat(d); err != nil || !st.IsDir() {
			continue
		}
		kept++
		if kept > t.Keep {
			if err := engine.MoveToTrash(d); err != nil {
				m.logger.Printf("fetch: trash %s: %v", d, err)
			}
		}
	}
}

// cleanPartials：内核上次退出时没下完的 .partial 文件夹。
func (m *Manager) cleanPartials() {
	m.mu.Lock()
	dirs := map[string]bool{}
	for _, t := range m.targets {
		dirs[t.Dir] = true
	}
	m.mu.Unlock()
	for d := range dirs {
		ents, _ := os.ReadDir(d)
		for _, e := range ents {
			if e.IsDir() && strings.HasPrefix(e.Name(), ".") && strings.HasSuffix(e.Name(), partialMark) {
				_ = os.RemoveAll(filepath.Join(d, e.Name()))
			}
		}
	}
}

func uniqueDir(parent, name string) string {
	p := filepath.Join(parent, name)
	for i := 2; ; i++ {
		if _, err := os.Lstat(p); os.IsNotExist(err) {
			return p
		}
		p = filepath.Join(parent, fmt.Sprintf("%s-%d", name, i))
	}
}

// safeName 把运行配置名变成能当文件夹名的样子（两边系统都合法）。
func safeName(s string) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case r < 32, strings.ContainsRune(`<>:"/\|?*`, r):
			return '_'
		}
		return r
	}, strings.TrimSpace(s))
	s = strings.Trim(s, ". ")
	if len([]rune(s)) > 60 {
		s = string([]rune(s)[:60])
	}
	if s == "" {
		s = "fetch"
	}
	return s
}

// safeRel：服务器给的相对位置（/ 分隔）→ 本机相对路径；去掉 . / ..，Windows 上替换不能用的字符。
func safeRel(dest string) string {
	var parts []string
	for _, seg := range strings.Split(strings.ReplaceAll(dest, `\`, "/"), "/") {
		if seg == "" || seg == "." || seg == ".." {
			continue
		}
		if runtime.GOOS == "windows" {
			seg = strings.Map(func(r rune) rune {
				if r < 32 || strings.ContainsRune(`<>:"|?*`, r) {
					return '_'
				}
				return r
			}, seg)
			seg = strings.TrimRight(seg, ". ")
			if seg == "" {
				seg = "_"
			}
		} else if strings.ContainsRune(seg, 0) {
			continue
		}
		parts = append(parts, seg)
	}
	return filepath.Join(parts...)
}

// ---------------------------------------------------------------- 落盘

func (m *Manager) load() {
	if b, err := os.ReadFile(filepath.Join(m.dir, "targets.json")); err == nil {
		_ = json.Unmarshal(b, &m.targets)
	}
	if b, err := os.ReadFile(filepath.Join(m.dir, "history.json")); err == nil {
		_ = json.Unmarshal(b, &m.history)
	}
}

func (m *Manager) saveTargetsLocked() {
	if m.targets == nil {
		m.targets = []*Target{}
	}
	writeJSON(filepath.Join(m.dir, "targets.json"), m.targets)
}

func (m *Manager) saveHistoryLocked() { writeJSON(filepath.Join(m.dir, "history.json"), m.history) }

func writeJSON(p string, v any) {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return
	}
	tmp := p + ".tmp"
	if os.WriteFile(tmp, b, 0o644) == nil {
		_ = os.Rename(tmp, p)
	}
}
