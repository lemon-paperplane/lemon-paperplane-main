package engine

import (
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"testing"

	"github.com/lemon-paperplane/lemon-paperplane-main/lemon-paperplane-main-core/internal/model"
)

func fetchTree(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for _, f := range []string{
		"dist/app.exe", "dist/app.pdb", "dist/lib/a.dll", "dist/lib/deep/b.dll",
		"build/out/readme.txt", "build/out/sub/x.bin", "src/main.go", "notes.md",
	} {
		p := filepath.Join(root, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(f), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func dests(m *FetchMatch) []string {
	var out []string
	for _, f := range m.Files {
		out = append(out, f.Dest+"<-"+f.Path)
	}
	sort.Strings(out)
	return out
}

func TestMatchSpec(t *testing.T) {
	root := fetchTree(t)
	cases := []struct {
		name  string
		rules []model.FetchRule
		want  []string
		unm   []string
	}{
		{"star in folder, backslash", []model.FetchRule{{Path: `dist\*.exe`}}, []string{"app.exe<-dist/app.exe"}, nil},
		{"double star keeps structure", []model.FetchRule{{Path: "dist/**/*.dll"}},
			[]string{"lib/a.dll<-dist/lib/a.dll", "lib/deep/b.dll<-dist/lib/deep/b.dll"}, nil},
		{"into + exclude by name", []model.FetchRule{{Path: "dist/*", Into: "bin"}, {Path: "!*.pdb"}},
			[]string{"bin/app.exe<-dist/app.exe"}, nil},
		{"literal file", []model.FetchRule{{Path: "./notes.md"}}, []string{"notes.md<-notes.md"}, nil},
		{"literal folder keeps its name", []model.FetchRule{{Path: "build/out"}},
			[]string{"out/readme.txt<-build/out/readme.txt", "out/sub/x.bin<-build/out/sub/x.bin"}, nil},
		{"exclude with path", []model.FetchRule{{Path: "build/out"}, {Path: "!build/out/sub/**"}},
			[]string{"out/readme.txt<-build/out/readme.txt"}, nil},
		{"unmatched rule reported", []model.FetchRule{{Path: "dist/*.exe"}, {Path: "dist/*.msi"}},
			[]string{"app.exe<-dist/app.exe"}, []string{"dist/*.msi"}},
		{"parent escape ignored", []model.FetchRule{{Path: "../*"}}, nil, []string{"../*"}},
		{"duplicate dest kept once", []model.FetchRule{{Path: "dist/*.exe"}, {Path: "dist/app.exe"}},
			[]string{"app.exe<-dist/app.exe"}, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rules, err := cleanFetchRules(c.rules)
			if err != nil {
				t.Fatal(err)
			}
			m := matchSpec(root, &model.FetchSpec{Rules: rules})
			if got := dests(m); !reflect.DeepEqual(got, c.want) {
				t.Errorf("files = %v, want %v", got, c.want)
			}
			if !reflect.DeepEqual(m.Unmatched, c.unm) {
				t.Errorf("unmatched = %v, want %v", m.Unmatched, c.unm)
			}
		})
	}
}

func TestMatchSpecAbsolute(t *testing.T) {
	root := fetchTree(t)
	other := fetchTree(t)
	m := matchSpec(root, &model.FetchSpec{Rules: []model.FetchRule{{Path: filepath.ToSlash(filepath.Join(other, "dist")) + "/*.exe"}}})
	if len(m.Files) != 1 || m.Files[0].Dest != "app.exe" || !filepath.IsAbs(m.Files[0].Path) {
		t.Fatalf("absolute rule: %+v", m.Files)
	}
}

func TestCleanFetchRules(t *testing.T) {
	if _, err := cleanFetchRules([]model.FetchRule{{Path: "!*.pdb"}}); err == nil {
		t.Error("only excludes should fail")
	}
	if _, err := cleanFetchRules([]model.FetchRule{{Path: "a", Into: "../x"}}); err == nil {
		t.Error("into escaping should fail")
	}
	r, err := cleanFetchRules([]model.FetchRule{{Path: " ", Into: "x"}, {Path: "a/*", Into: `x\y\`}})
	if err != nil || len(r) != 1 || r[0].Into != "x/y" {
		t.Errorf("clean = %+v, %v", r, err)
	}
}

func TestGlobPath(t *testing.T) {
	cases := []struct {
		pat, path string
		ok        bool
	}{
		{"**", "a/b/c", true},
		{"**/*.go", "main.go", true},
		{"**/*.go", "a/b/main.go", true},
		{"a/**/c", "a/c", true},
		{"a/**/c", "a/x/y/c", true},
		{"a/*/c", "a/x/y/c", false},
		{"*.exe", "dir/app.exe", false},
	}
	for _, c := range cases {
		if got := globPath(splitSlash(c.pat), splitSlash(c.path)); got != c.ok {
			t.Errorf("globPath(%q, %q) = %v", c.pat, c.path, got)
		}
	}
}
