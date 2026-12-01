package engine

// 「完成后取回」服务器这一侧：运行配置上存取哪些文件、什么时候取（FetchSpec），按规则匹配文件（fetch.match），
// 以及给客户端流式下载单个文件（GET /api/v1/files/raw）。放到客户端哪个文件夹、什么时候真正去下载，由客户端本机内核决定。

import (
	"crypto/rand"
	"encoding/hex"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/lemon-paperplane/lemon-paperplane-main/lemon-paperplane-main-core/internal/model"
)

const (
	fetchMaxRules   = 50
	fetchMaxFiles   = 10000
	fetchMaxVisited = 200000
)

// InstanceID 是这个内核（数据目录）的固定编号，第一次用到时生成并存在数据目录里。
func (e *Engine) InstanceID() string {
	e.instanceOnce.Do(func() {
		p := filepath.Join(e.Layout.Root, "instance-id")
		if b, err := os.ReadFile(p); err == nil {
			if id := strings.TrimSpace(string(b)); len(id) >= 16 {
				e.instanceID = id
				return
			}
		}
		buf := make([]byte, 12)
		_, _ = rand.Read(buf)
		e.instanceID = hex.EncodeToString(buf)
		_ = os.WriteFile(p, []byte(e.instanceID+"\n"), 0o644)
	})
	return e.instanceID
}

// FetchSpecOf 返回运行配置的取回设置（没设置时为 nil）。
func (e *Engine) FetchSpecOf(projectID, configID string) (*model.FetchSpec, error) {
	p, ok := e.Store.Project(projectID)
	if !ok {
		return nil, ErrNotFound
	}
	if _, c := findConfig(p, configID); c == nil {
		return nil, ErrNotFound
	}
	if s := p.Fetch[configID]; s != nil {
		cp := *s
		cp.When = s.FetchWhen()
		return &cp, nil
	}
	return nil, nil
}

// SetFetchSpec 设置运行配置的取回规则；规则为空时删掉。
func (e *Engine) SetFetchSpec(projectID, configID string, rules []model.FetchRule, when string) (*model.FetchSpec, error) {
	clean, err := cleanFetchRules(rules)
	if err != nil {
		return nil, err
	}
	spec := &model.FetchSpec{Rules: clean, When: when}
	spec.When = spec.FetchWhen()
	_, err = e.Store.UpdateProject(projectID, func(p *model.Project) error {
		if _, c := findConfig(p, configID); c == nil {
			return ErrNotFound
		}
		if len(clean) == 0 {
			delete(p.Fetch, configID)
			return nil
		}
		if p.Fetch == nil {
			p.Fetch = map[string]*model.FetchSpec{}
		}
		p.Fetch[configID] = spec
		return nil
	})
	if err != nil {
		return nil, err
	}
	e.publishProject(projectID)
	if len(clean) == 0 {
		return nil, nil
	}
	return spec, nil
}

func cleanFetchRules(rules []model.FetchRule) ([]model.FetchRule, error) {
	var out []model.FetchRule
	includes := 0
	for _, r := range rules {
		p := strings.TrimSpace(r.Path)
		if p == "" || p == "!" {
			continue
		}
		into := strings.Trim(strings.ReplaceAll(strings.TrimSpace(r.Into), `\`, "/"), "/")
		if into != "" {
			if c := path.Clean(into); c == ".." || strings.HasPrefix(c, "../") || isAbsAnyOS(into) {
				return nil, Errf("err.fetchIntoOutside", r.Into)
			} else {
				into = c
			}
		}
		if strings.HasPrefix(p, "!") {
			into = ""
		} else {
			includes++
		}
		out = append(out, model.FetchRule{Path: p, Into: into})
	}
	if len(out) > fetchMaxRules {
		return nil, Errf("err.fetchTooManyRules", fetchMaxRules)
	}
	if len(out) > 0 && includes == 0 {
		return nil, Errf("err.fetchOnlyExcludes")
	}
	return out, nil
}

// FetchFile 是匹配到的一个文件。
type FetchFile struct {
	Path    string    `json:"path"` // 下载用：工程内是相对工程根的路径（/ 分隔），工程外是绝对路径
	Dest    string    `json:"dest"` // 放进取回文件夹里的相对位置（/ 分隔）
	Size    int64     `json:"size"`
	ModTime time.Time `json:"modTime"`
}

// FetchMatch 是 fetch.match 的结果。
type FetchMatch struct {
	Spec      *model.FetchSpec `json:"spec"` // 用来匹配的设置（传了 rules 时是传入的那份）
	Files     []FetchFile      `json:"files"`
	Bytes     int64            `json:"bytes"`
	Unmatched []string         `json:"unmatched,omitempty"` // 一个文件都没匹配到的规则
	Truncated bool             `json:"truncated,omitempty"` // 超过上限（1 万个文件 / 遍历 20 万项）只返回了前面的
}

// MatchFetch 按规则匹配服务器上的文件。rules 为 nil 时用运行配置上保存的规则（编辑时可以传未保存的规则预览）。
func (e *Engine) MatchFetch(projectID, configID string, rules []model.FetchRule) (*FetchMatch, error) {
	p, ok := e.Store.Project(projectID)
	if !ok {
		return nil, ErrNotFound
	}
	var spec *model.FetchSpec
	if rules != nil {
		clean, err := cleanFetchRules(rules)
		if err != nil {
			return nil, err
		}
		spec = &model.FetchSpec{Rules: clean, When: "success"}
	} else {
		if configID != "" {
			if _, c := findConfig(p, configID); c == nil {
				return nil, ErrNotFound
			}
		}
		if s := p.Fetch[configID]; s != nil {
			cp := *s
			cp.When = s.FetchWhen()
			spec = &cp
		}
	}
	return matchSpec(filepath.Clean(p.Path), spec), nil
}

// matchSpec 在工程根 root 下按 spec 匹配文件。
func matchSpec(root string, spec *model.FetchSpec) *FetchMatch {
	res := &FetchMatch{Spec: spec, Files: []FetchFile{}}
	if spec == nil {
		return res
	}
	var excludes []string
	for _, r := range spec.Rules {
		if strings.HasPrefix(r.Path, "!") {
			excludes = append(excludes, normPattern(strings.TrimPrefix(r.Path, "!")))
		}
	}
	seenSrc, seenDest := map[string]bool{}, map[string]bool{}
	visited := 0
	for _, r := range spec.Rules {
		if strings.HasPrefix(r.Path, "!") {
			continue
		}
		n := 0
		matchRule(root, r, excludes, &visited, func(abs string, info fs.FileInfo, dest string) bool {
			if len(res.Files) >= fetchMaxFiles {
				res.Truncated = true
				return false
			}
			n++
			key, dkey := abs, dest
			if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
				key, dkey = strings.ToLower(abs), strings.ToLower(dest)
			}
			if seenSrc[key] || seenDest[dkey] {
				return true
			}
			seenSrc[key], seenDest[dkey] = true, true
			res.Files = append(res.Files, FetchFile{Path: fetchPathOf(root, abs), Dest: dest, Size: info.Size(), ModTime: info.ModTime()})
			res.Bytes += info.Size()
			return true
		})
		if visited >= fetchMaxVisited {
			res.Truncated = true
		}
		if n == 0 {
			res.Unmatched = append(res.Unmatched, r.Path)
		}
	}
	sort.SliceStable(res.Files, func(i, j int) bool { return res.Files[i].Dest < res.Files[j].Dest })
	return res
}

// normPattern：\ 一律当路径分隔符（Windows 上用户会写 dist\*.exe），去掉开头的 ./
func normPattern(p string) string {
	p = strings.ReplaceAll(strings.TrimSpace(p), `\`, "/")
	for strings.HasPrefix(p, "./") {
		p = p[2:]
	}
	return p
}

// isAbsAnyOS：/x、C:/x、//server/share 都算绝对路径。
func isAbsAnyOS(p string) bool {
	p = strings.ReplaceAll(p, `\`, "/")
	if strings.HasPrefix(p, "/") {
		return true
	}
	return len(p) >= 3 && p[1] == ':' && p[2] == '/' && ((p[0] >= 'a' && p[0] <= 'z') || (p[0] >= 'A' && p[0] <= 'Z'))
}

func hasGlob(seg string) bool { return strings.ContainsAny(seg, "*?[") }

// matchRule 遍历一条包含规则匹配到的文件：emit(绝对路径, 信息, 放进取回文件夹的相对位置)，返回 false 停止。
// 目标位置 = Into + 相对「规则里通配符之前那段目录」的路径；没有通配符时相对文件（夹）所在的目录。
func matchRule(root string, r model.FetchRule, excludes []string, visited *int, emit func(string, fs.FileInfo, string) bool) {
	pat := normPattern(r.Path)
	abs := isAbsAnyOS(pat)
	var segs []string
	for _, s := range strings.Split(pat, "/") {
		if s != "" && s != "." {
			segs = append(segs, s)
		}
	}
	if len(segs) == 0 {
		return
	}
	first := len(segs)
	for i, s := range segs {
		if hasGlob(s) {
			first = i
			break
		}
	}
	join := func(parts []string) string {
		p := strings.Join(parts, "/")
		if abs {
			if strings.HasPrefix(pat, "//") {
				p = "//" + p
			} else if strings.HasPrefix(pat, "/") {
				p = "/" + p
			} else if len(parts) == 1 { // 只有盘符：C: → C:/
				p += "/"
			}
			return filepath.Clean(filepath.FromSlash(p))
		}
		return filepath.Join(root, filepath.FromSlash(p))
	}
	for _, s := range segs[:first] {
		if s == ".." {
			// 相对路径不允许跳出工程；要取工程外的文件请写绝对路径
			if !abs {
				return
			}
		}
	}
	place := func(rel string) string {
		if r.Into != "" {
			return r.Into + "/" + rel
		}
		return rel
	}
	excluded := func(absPath string) bool {
		if len(excludes) == 0 {
			return false
		}
		target := filepath.ToSlash(fetchPathOf(root, absPath))
		for _, x := range excludes {
			if !strings.Contains(x, "/") {
				if globSeg(x, path.Base(target)) {
					return true
				}
				continue
			}
			if globPath(splitSlash(x), splitSlash(target)) {
				return true
			}
		}
		return false
	}
	if first == len(segs) {
		// 没有通配符：一个文件，或整个文件夹（放进去时保留文件夹名）
		target := join(segs)
		st, err := os.Stat(target)
		if err != nil {
			return
		}
		parent := filepath.Dir(target)
		if !st.IsDir() {
			if st.Mode().IsRegular() && !excluded(target) {
				emit(target, st, place(st.Name()))
			}
			return
		}
		walkFetch(target, visited, func(p string, info fs.FileInfo) bool {
			if excluded(p) {
				return true
			}
			rel, _ := filepath.Rel(parent, p)
			return emit(p, info, place(filepath.ToSlash(rel)))
		})
		return
	}
	var base string
	if first == 0 {
		if abs {
			return // 绝对路径的第一段（盘符 / 根）不能有通配符
		}
		base = root
	} else {
		base = join(segs[:first])
	}
	rest := segs[first:]
	if st, err := os.Stat(base); err != nil || !st.IsDir() {
		return
	}
	walkFetch(base, visited, func(p string, info fs.FileInfo) bool {
		rel, _ := filepath.Rel(base, p)
		rel = filepath.ToSlash(rel)
		if !globPath(rest, splitSlash(rel)) || excluded(p) {
			return true
		}
		return emit(p, info, place(rel))
	})
}

// walkFetch 遍历目录下的普通文件（不跟随符号链接目录），超过遍历上限就停。
func walkFetch(dir string, visited *int, fn func(string, fs.FileInfo) bool) {
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		*visited++
		if *visited >= fetchMaxVisited {
			return fs.SkipAll
		}
		if d.IsDir() {
			return nil
		}
		info, err := os.Stat(p) // 跟随指向文件的符号链接
		if err != nil || !info.Mode().IsRegular() {
			return nil
		}
		if !fn(p, info) {
			return fs.SkipAll
		}
		return nil
	})
}

func splitSlash(p string) []string {
	var out []string
	for _, s := range strings.Split(p, "/") {
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

// globPath 按段匹配，** 匹配任意层（含零层）目录。Windows / macOS 不区分大小写。
func globPath(pat, segs []string) bool {
	if len(pat) == 0 {
		return len(segs) == 0
	}
	if pat[0] == "**" {
		for i := 0; i <= len(segs); i++ {
			if globPath(pat[1:], segs[i:]) {
				return true
			}
		}
		return false
	}
	if len(segs) == 0 || !globSeg(pat[0], segs[0]) {
		return false
	}
	return globPath(pat[1:], segs[1:])
}

func globSeg(pat, name string) bool {
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		pat, name = strings.ToLower(pat), strings.ToLower(name)
	}
	ok, err := path.Match(pat, name)
	return err == nil && ok
}

// fetchPathOf：工程内 → 相对工程根（/ 分隔）；工程外 → 绝对路径。
func fetchPathOf(root, abs string) string {
	if rel, err := filepath.Rel(root, abs); err == nil && rel != "." && !strings.HasPrefix(rel, "..") && !filepath.IsAbs(rel) {
		return filepath.ToSlash(rel)
	}
	return abs
}

// OpenFetchFile 打开 fetch.match 给出的一个文件供下载（工程内相对路径不能跳出工程；绝对路径照用——远程客户端本来就能在服务器上执行任意命令）。
func (e *Engine) OpenFetchFile(projectID, p string) (*os.File, fs.FileInfo, error) {
	if p == "" {
		return nil, nil, Errf("err.fetchNoPath")
	}
	var full string
	if isAbsAnyOS(p) && filepath.IsAbs(filepath.FromSlash(p)) {
		full = filepath.Clean(filepath.FromSlash(p))
	} else {
		_, abs, err := e.projectPath(projectID, p)
		if err != nil {
			return nil, nil, err
		}
		full = abs
	}
	f, err := os.Open(full)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil, ErrNotFound
		}
		return nil, nil, err
	}
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		f.Close()
		return nil, nil, Errf("err.fetchNotFile", p)
	}
	return f, st, nil
}

func fetchBrief(p *model.Project) map[string]string {
	if len(p.Fetch) == 0 {
		return nil
	}
	out := map[string]string{}
	for id, s := range p.Fetch {
		if _, c := findConfig(p, id); c != nil && s != nil && len(s.Rules) > 0 {
			out[id] = s.FetchWhen()
		}
	}
	return out
}

// MoveToTrash 把文件（夹）移到废纸篓 / 回收站（取回历史超过保留次数时用）。
func MoveToTrash(abs string) error { return moveToTrash(abs) }
