package update

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestNewer(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"0.1.15", "0.1.14", true},
		{"0.1.14", "0.1.14", false},
		{"0.1.9", "0.1.10", false},
		{"0.2.0", "0.1.99", true},
		{"0.1.15", "dev", false},
		{"v0.1.20", "0.1.3", true},
		{"0.1", "0.1.0", false},
	}
	for _, c := range cases {
		if got := newer(c.a, c.b); got != c.want {
			t.Errorf("newer(%q, %q) = %v", c.a, c.b, got)
		}
	}
}

type release struct {
	srv      *httptest.Server
	mirror   *httptest.Server
	pub      ed25519.PublicKey
	direct   atomic.Int32 // GitHub 直连收到的请求数
	mirrored atomic.Int32
	failGH   bool
	files    map[string][]byte
}

func newRelease(t *testing.T, version string, pkg []byte, tamper bool) *release {
	t.Helper()
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	sum := sha256.Sum256(pkg)
	man := Manifest{Product: "lemon-paperplane-main", Version: version, Notes: "test",
		Assets: map[string]Asset{"test-key": {Name: "pkg-" + version + ".bin", Size: int64(len(pkg)), SHA256: hex.EncodeToString(sum[:])}}}
	body, _ := json.Marshal(man)
	sig := ed25519.Sign(priv, body)
	if tamper {
		body = []byte(strings.Replace(string(body), version, "9.9.9", 1))
	}
	r := &release{pub: pub, files: map[string][]byte{
		"update.json":     body,
		"update.json.sig": []byte(base64.StdEncoding.EncodeToString(sig)),
		man.Assets["test-key"].Name: pkg,
	}}
	serve := func(w http.ResponseWriter, req *http.Request, name string) {
		b, ok := r.files[name]
		if !ok {
			http.NotFound(w, req)
			return
		}
		http.ServeContent(w, req, name, time.Time{}, strings.NewReader(string(b)))
	}
	r.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.direct.Add(1)
		if r.failGH {
			http.Error(w, "down", http.StatusBadGateway)
			return
		}
		serve(w, req, strings.TrimPrefix(req.URL.Path, "/rel/"))
	}))
	// 加速镜像：/m/<完整原地址>
	r.mirror = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.mirrored.Add(1)
		full := strings.TrimPrefix(req.URL.Path, "/m/")
		serve(w, req, full[strings.LastIndex(full, "/")+1:])
	}))
	t.Cleanup(func() { r.srv.Close(); r.mirror.Close() })
	return r
}

func testManager(t *testing.T, r *release, version string) *Manager {
	t.Helper()
	m := New(Options{DataDir: t.TempDir(), Exe: "/nonexistent", Version: version,
		Mirrors: func() []string { return []string{r.mirror.URL + "/m/"} }})
	m.base, m.mirrors, m.pubKey = r.srv.URL+"/rel/", true, r.pub
	m.kind, m.assetKey, m.reason = "test", "test-key", ""
	m.st.Supported, m.st.Reason = true, ""
	return m
}

func TestCheckDownloadsAndVerifies(t *testing.T) {
	pkg := []byte(strings.Repeat("new build ", 50000))
	r := newRelease(t, "0.1.20", pkg, false)
	m := testManager(t, r, "0.1.14")
	m.RunCheck()
	st := m.Status()
	if st.State != StateReady || st.Latest == nil || st.Latest.Version != "0.1.20" || st.Percent != 100 {
		t.Fatalf("status = %+v", st)
	}
	got, _ := os.ReadFile(m.pkg)
	if string(got) != string(pkg) {
		t.Fatal("package content differs")
	}
	if r.mirrored.Load() != 0 {
		t.Error("mirror used although GitHub worked")
	}
}

func TestUpToDate(t *testing.T) {
	r := newRelease(t, "0.1.14", []byte("x"), false)
	m := testManager(t, r, "0.1.14")
	m.RunCheck()
	if st := m.Status(); st.State != StateUpToDate {
		t.Fatalf("state = %s", st.State)
	}
}

func TestFallsBackToMirrorAfterThreeTries(t *testing.T) {
	r := newRelease(t, "0.1.20", []byte("pkg via mirror"), false)
	r.failGH = true
	m := testManager(t, r, "0.1.14")
	m.RunCheck()
	st := m.Status()
	if st.State != StateReady {
		t.Fatalf("state = %s (%s)", st.State, st.Error)
	}
	if n := r.direct.Load(); n != 3 {
		t.Errorf("GitHub tried %d times, want 3", n)
	}
	if !strings.Contains(st.Source, "127.0.0.1") {
		t.Errorf("source = %q, want the mirror", st.Source)
	}
}

func TestRejectsTamperedManifest(t *testing.T) {
	r := newRelease(t, "0.1.20", []byte("x"), true)
	m := testManager(t, r, "0.1.14")
	m.RunCheck()
	st := m.Status()
	if st.State != StateError || !strings.Contains(st.Error, "update.badSignature") && !strings.Contains(st.Error, "签名") && !strings.Contains(strings.ToLower(st.Error), "signature") {
		t.Fatalf("tampered manifest accepted: %+v", st)
	}
}

func TestRejectsWrongChecksum(t *testing.T) {
	r := newRelease(t, "0.1.20", []byte("good"), false)
	for k, v := range r.files {
		if strings.HasPrefix(k, "pkg-") {
			r.files[k] = []byte(strings.Repeat("b", len(v)))
		}
	}
	m := testManager(t, r, "0.1.14")
	m.RunCheck()
	if st := m.Status(); st.State != StateError {
		t.Fatalf("bad package accepted: %+v", st)
	}
}

func TestResumesPartialDownload(t *testing.T) {
	pkg := []byte(strings.Repeat("0123456789", 10000))
	r := newRelease(t, "0.1.20", pkg, false)
	m := testManager(t, r, "0.1.14")
	dir := filepath.Join(m.opt.DataDir, "updates", "0.1.20")
	_ = os.MkdirAll(dir, 0o755)
	_ = os.WriteFile(filepath.Join(dir, "pkg-0.1.20.bin.part"), pkg[:30000], 0o644)
	m.RunCheck()
	got, _ := os.ReadFile(m.pkg)
	if m.Status().State != StateReady || string(got) != string(pkg) {
		t.Fatalf("resume failed: %+v", m.Status())
	}
}



// 来源顺序：官网 → GitHub ×3 → 镜像；清单从某个镜像下到时安装包先走那个镜像，再官网，最后一次 GitHub
func TestCandidateOrder(t *testing.T) {
	m := &Manager{portal: PortalBase, base: ReleaseBase, mirrors: true}
	labels := func(cs []candidate) []string {
		var out []string
		for _, c := range cs {
			out = append(out, c.label)
		}
		return out
	}
	c := m.candidates("update.json", "")
	want := []string{"product.lemonit.cn", "github", "github", "github", "gh-proxy.com", "ghfast.top", "ghproxy.net"}
	if strings.Join(labels(c), ",") != strings.Join(want, ",") {
		t.Fatalf("顺序不对：%v", labels(c))
	}
	if c[0].url != PortalBase+"update.json" || c[1].url != ReleaseBase+"update.json" || c[4].url != "https://gh-proxy.com/"+ReleaseBase+"update.json" {
		t.Fatalf("地址不对：%v", c)
	}
	p := m.candidates("x.zip", "ghfast.top")
	if got := strings.Join(labels(p), ","); got != "ghfast.top,product.lemonit.cn,gh-proxy.com,ghproxy.net,github" {
		t.Fatalf("优先镜像时顺序不对：%s", got)
	}
	// 测试环境（本地发行目录）不走官网和镜像
	local := &Manager{base: "http://127.0.0.1:1/", mirrors: false}
	if got := strings.Join(labels(local.candidates("update.json", "")), ","); got != "github,github,github" {
		t.Fatalf("本地发行目录时顺序不对：%s", got)
	}
}
