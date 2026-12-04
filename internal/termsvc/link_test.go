package termsvc

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Licoy/huncrow/internal/fsutil"
)

func TestResolveLink(t *testing.T) {
	tmp := t.TempDir()
	root := filepath.Join(tmp, "root")
	cwd := filepath.Join(root, "nested")
	otherRoot := filepath.Join(tmp, "other")
	home := filepath.Join(tmp, "home")
	for _, path := range []string{
		filepath.Join(cwd, "src", "main.go"),
		filepath.Join(root, "src", "main.go"),
		filepath.Join(root, "src", "root.go"),
		filepath.Join(otherRoot, "src", "root.go"),
		filepath.Join(otherRoot, "diff.go"),
		filepath.Join(home, "my config"),
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	for _, tt := range []struct {
		name string
		link string
		want LinkTarget
	}{
		{"cwd precedes roots", "src/main.go", LinkTarget{Path: filepath.Join(cwd, "src", "main.go")}},
		{"first matching root", "src/root.go", LinkTarget{Path: filepath.Join(root, "src", "root.go")}},
		{"later root", "diff.go", LinkTarget{Path: filepath.Join(otherRoot, "diff.go")}},
		{"parent path", "../src/root.go", LinkTarget{Path: filepath.Join(root, "src", "root.go")}},
		{"home", "~/my config", LinkTarget{Path: filepath.Join(home, "my config")}},
		{"line", "./src/main.go:120", LinkTarget{Path: filepath.Join(cwd, "src", "main.go"), Line: 120}},
		{"line and column", "src/main.go:120:5", LinkTarget{Path: filepath.Join(cwd, "src", "main.go"), Line: 120, Column: 5}},
		{"absolute path", filepath.Join(root, "src", "root.go") + ":40:6", LinkTarget{Path: filepath.Join(root, "src", "root.go"), Line: 40, Column: 6}},
		{"directory", "./src/", LinkTarget{Path: filepath.Join(cwd, "src"), IsDir: true}},
		{"missing", "nosuch/file.go", LinkTarget{}},
		{"empty", "", LinkTarget{}},
		{"URL", "https://example.com:1234", LinkTarget{}},
		{"file URL", "file:///src/main.go", LinkTarget{}},
		{"mail URL", "mailto:alice@example.com", LinkTarget{}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := ResolveLink(tt.link, cwd, home, []string{root, otherRoot})
			if got != tt.want || ok != (tt.want.Path != "") {
				t.Fatalf("ResolveLink(%q) = (%+v, %t), want (%+v, %t)", tt.link, got, ok, tt.want, tt.want.Path != "")
			}
		})
	}
}

func TestIsLinkURL(t *testing.T) {
	for link, want := range map[string]bool{
		"https://example.com":     true,
		"HTTPS:example.com":       true,
		"MAILTO:a@example.com":    true,
		"git+ssh://example.com":   true,
		"file:///tmp/main.go":     true,
		"./src/main.go:120:5":     false,
		`C:\src\main.go:120:5`:    false,
		"C:/src/main.go:120:5":    false,
		"src/main.go://120:5":     false,
		"123scheme://example.com": false,
	} {
		if got := IsLinkURL(link); got != want {
			t.Errorf("IsLinkURL(%q) = %t, want %t", link, got, want)
		}
	}
}

func TestSplitLinkLocationWindowsDrive(t *testing.T) {
	for link, want := range map[string]LinkTarget{
		`C:\src\123`:           {Path: `C:\src\123`},
		`C:\src\main.go:120`:   {Path: `C:\src\main.go`, Line: 120},
		`C:\src\main.go:120:5`: {Path: `C:\src\main.go`, Line: 120, Column: 5},
		`D:/src/main.go:120:5`: {Path: `D:/src/main.go`, Line: 120, Column: 5},
		`C:\src\main.go:notes`: {Path: `C:\src\main.go:notes`},
	} {
		if got := splitLinkLocation(link); got != want {
			t.Errorf("splitLinkLocation(%q) = %+v, want %+v", link, got, want)
		}
	}
}

func TestWSLLinkPath(t *testing.T) {
	const cwd = `\\wsl$\Ubuntu\home\dev\project`
	for name, want := range map[string]string{
		"/home/dev/src/main.go":           `\\wsl.localhost\Ubuntu\home\dev\src\main.go`,
		"/":                               `\\wsl.localhost\Ubuntu\`,
		"../src/main.go":                  "../src/main.go",
		"~/src/main.go":                   "~/src/main.go",
		"//wsl.localhost/Debian/home/dev": "//wsl.localhost/Debian/home/dev",
	} {
		if got := wslLinkPath(name, cwd); got != want {
			t.Errorf("wslLinkPath(%q, %q) = %q, want %q", name, cwd, got, want)
		}
	}
	if got := wslLinkPath("/home/dev/src/main.go", `C:\src`); got != "/home/dev/src/main.go" {
		t.Errorf("wslLinkPath with a non-WSL cwd = %q", got)
	}
}

func TestResolveLinkWithStatPOSIX(t *testing.T) {
	const (
		root      = "/remote-only/alice/repo"
		cwd       = "/remote-only/alice/repo/nested"
		otherRoot = "/remote-only/alice/other"
		home      = "/remote-only/alice"
	)
	entries := map[string]bool{
		cwd + "/src":                     true,
		cwd + "/src/main.go":             false,
		cwd + "/src/Main.go":             false,
		root + "/src/root.go":            false,
		otherRoot + "/diff.go":           false,
		home + "/my config":              false,
		"/usr/local/go/src/fmt/print.go": false,
	}
	stat := func(p string) (isDir, exists bool) {
		isDir, exists = entries[p]
		return isDir, exists
	}

	for _, tt := range []struct {
		name string
		link string
		want LinkTarget
	}{
		{"cwd precedes roots", "src/main.go", LinkTarget{Path: cwd + "/src/main.go"}},
		{"case-sensitive match", "src/Main.go:12:4", LinkTarget{Path: cwd + "/src/Main.go", Line: 12, Column: 4}},
		{"case mismatch misses", "src/MAIN.go", LinkTarget{}},
		{"first matching root", "src/root.go", LinkTarget{Path: root + "/src/root.go"}},
		{"later root", "diff.go:8", LinkTarget{Path: otherRoot + "/diff.go", Line: 8}},
		{"parent traversal", "../src/root.go:3:9", LinkTarget{Path: root + "/src/root.go", Line: 3, Column: 9}},
		{"home path", "~/my config", LinkTarget{Path: home + "/my config"}},
		{"backslash tilde not home on POSIX", `~\my config`, LinkTarget{}},
		{"absolute remote stdlib", "/usr/local/go/src/fmt/print.go:42:10", LinkTarget{Path: "/usr/local/go/src/fmt/print.go", Line: 42, Column: 10}},
		{"directory", "./src/", LinkTarget{Path: cwd + "/src", IsDir: true}},
		{"missing", "nosuch/file.go", LinkTarget{}},
		{"ssh url skipped", "ssh://dev-box/home/alice/repo", LinkTarget{}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := ResolveLinkWithStat(tt.link, cwd, home, []string{root, otherRoot}, fsutil.POSIXStyle(), stat)
			if got != tt.want || ok != (tt.want.Path != "") {
				t.Fatalf("ResolveLinkWithStat(%q) = (%+v, %t), want (%+v, %t)", tt.link, got, ok, tt.want, tt.want.Path != "")
			}
		})
	}

	// Nil stat or relative cwd without matching root fails cleanly.
	if _, ok := ResolveLinkWithStat("src/main.go", cwd, home, nil, fsutil.POSIXStyle(), nil); ok {
		t.Fatal("ResolveLinkWithStat accepted nil stat")
	}
	if _, ok := ResolveLinkWithStat("src/main.go", "relative/cwd", "", nil, fsutil.POSIXStyle(), stat); ok {
		t.Fatal("ResolveLinkWithStat resolved relative POSIX cwd")
	}
}
