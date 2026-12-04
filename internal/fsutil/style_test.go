package fsutil

import (
	"path/filepath"
	"runtime"
	"testing"
)

func TestPathStylePOSIXRules(t *testing.T) {
	s := POSIXStyle()
	if !s.IsPOSIX() || s.Separator() != '/' || !s.CaseSensitive() {
		t.Fatalf("POSIXStyle flags = (posix=%v, sep=%q, cs=%v)", s.IsPOSIX(), s.Separator(), s.CaseSensitive())
	}

	// Absolute checks, including Windows-like strings that are NOT absolute in POSIX.
	for _, tc := range []struct {
		path string
		want bool
	}{
		{"/home/a", true},
		{"/", true},
		{"home/a", false},
		{"", false},
		{`C:\Users\alice`, false},
		{`C:/Users/alice`, false},
		{`\rooted`, false},
	} {
		if got := s.IsAbs(tc.path); got != tc.want {
			t.Errorf("POSIXStyle().IsAbs(%q) = %v, want %v", tc.path, got, tc.want)
		}
	}

	// Strict case sensitivity and slash cleaning.
	if s.Equal("/a/Foo", "/a/foo") {
		t.Error("POSIXStyle().Equal folded case")
	}
	if !s.Equal("/a//b/./c/", "/a/b/c") {
		t.Error("POSIXStyle().Equal failed on lexically equivalent paths")
	}
	if s.Equal(`/a/b\c`, `/a/b/c`) {
		t.Error("POSIXStyle().Equal treated backslash as separator")
	}

	// Backslash is a regular filename character in POSIX.
	if got := s.Join("/home/alice", `dir\name`, "file.txt"); got != `/home/alice/dir\name/file.txt` {
		t.Errorf("Join with backslash = %q", got)
	}
	if got := s.ToSlash(`/home/alice/a\b`); got != `/home/alice/a\b` {
		t.Errorf("ToSlash modified backslash: %q", got)
	}
	if got := s.FromSlash(`/home/alice/a\b`); got != `/home/alice/a\b` {
		t.Errorf("FromSlash modified path: %q", got)
	}
	if got := s.Dir(`/home/alice/a\b`); got != "/home/alice" {
		t.Errorf("Dir with backslash = %q, want /home/alice", got)
	}
	if got := s.Base(`/home/alice/a\b`); got != `a\b` {
		t.Errorf("Base with backslash = %q, want a\\b", got)
	}
	if got := s.Ext(`/home/alice/dir.ext/file`); got != "" {
		t.Errorf("Ext on dot-directory = %q, want empty", got)
	}
	if got := s.Ext(`/home/alice/a\b.TAR.GZ`); got != ".GZ" {
		t.Errorf("Ext = %q, want .GZ", got)
	}
	if got := s.Clean("/home//alice/./src/../main.go"); got != "/home/alice/main.go" {
		t.Errorf("Clean = %q, want /home/alice/main.go", got)
	}
}

func TestPathStylePOSIXRel(t *testing.T) {
	s := POSIXStyle()
	for _, tc := range []struct {
		base, targ string
		want       string
		wantErr    bool
	}{
		{"/a/b", "/a/b", ".", false},
		{"/a/b", "/a/b/", ".", false},
		{"/a/b", "/a/b/c/d", "c/d", false},
		{"/a/b", "/a/c", "../c", false},
		{"/", "/a/b", "a/b", false},
		{"/a/b", "/", "../..", false},
		{"/a/Foo", "/a/foo", "../foo", false},
		{".", "a/b", "a/b", false},
		{"a/b", ".", "../..", false},
		{"", "a", "a", false},
		{"a", "", "..", false},
		{"../a", "../b", "../b", false},
		{"a", "../b", "../../b", false},
		{"/a", "b", "", true},
		{"a", "/b", "", true},
		{"../a", "b", "", true},
	} {
		got, err := s.Rel(tc.base, tc.targ)
		if (err != nil) != tc.wantErr {
			t.Errorf("Rel(%q, %q) err = %v, wantErr = %v", tc.base, tc.targ, err, tc.wantErr)
			continue
		}
		if !tc.wantErr && got != tc.want {
			t.Errorf("Rel(%q, %q) = %q, want %q", tc.base, tc.targ, got, tc.want)
		}
		if runtime.GOOS != "windows" {
			// Verify parity with filepath.Rel on Unix hosts.
			ref, refErr := filepath.Rel(tc.base, tc.targ)
			if (refErr != nil) != tc.wantErr || (!tc.wantErr && got != ref) {
				t.Errorf("Rel(%q, %q) = (%q, %v), filepath.Rel = (%q, %v)", tc.base, tc.targ, got, err, ref, refErr)
			}
		}
	}
}

func TestPathStylePOSIXWithinAndIsLocal(t *testing.T) {
	s := POSIXStyle()
	for _, tc := range []struct {
		root, target string
		want         bool
	}{
		{"/home/alice", "/home/alice", true},
		{"/home/alice", "/home/alice/src/main.go", true},
		{"/home/alice/", "/home/alice/src/./a/../b", true},
		{"/home/alice", "/home/alice-other/file", false},
		{"/home/alice", "/home/ALICE/file", false},
		{"/home/alice", "/home/alice/../bob", false},
		{"/", "/etc/hosts", true},
		{"/", "/", true},
		{"/home/alice", "src/main.go", false},
		{"src", "/src/main.go", false},
		{"", "/a", false},
		{"/a", "", false},
		{".", "a/b", true},
		{".", ".", true},
		{".", "../a", false},
		{"a", "a/b", true},
		{"a", "a/../b", false},
		{"a", "ab", false},
		{"a", "A/b", false},
		{"../a", "../a/b", true},
		{"../a", "..", false},
	} {
		if got := s.Within(tc.root, tc.target); got != tc.want {
			t.Errorf("POSIXStyle().Within(%q, %q) = %v, want %v", tc.root, tc.target, got, tc.want)
		}
	}

	for _, tc := range []struct {
		path string
		want bool
	}{
		{"a/b", true},
		{".", true},
		{"a/../b", true},
		{"a/b/..", true},
		{"CON", true},
		{"C:foo", true},
		{`a\b`, true},
		{"", false},
		{"/", false},
		{"/a/b", false},
		{"..", false},
		{"../a", false},
		{"a/../../b", false},
		{"a\x00b", false},
	} {
		if got := s.IsLocal(tc.path); got != tc.want {
			t.Errorf("POSIXStyle().IsLocal(%q) = %v, want %v", tc.path, got, tc.want)
		}
	}
}

func TestPathStyleLocalDelegatesHostRules(t *testing.T) {
	var zero PathStyle
	local := LocalStyle()
	if zero != local {
		t.Fatalf("zero PathStyle %+v != LocalStyle() %+v", zero, local)
	}
	if local.IsPOSIX() {
		t.Fatal("LocalStyle().IsPOSIX() = true")
	}
	if local.Separator() != filepath.Separator {
		t.Errorf("Separator = %q, want %q", local.Separator(), filepath.Separator)
	}
	wantCS := runtime.GOOS != "darwin" && runtime.GOOS != "windows"
	if local.CaseSensitive() != wantCS {
		t.Errorf("CaseSensitive = %v, want %v", local.CaseSensitive(), wantCS)
	}
	if got := local.Equal("Foo", "foo"); got != !wantCS {
		t.Errorf("LocalStyle().Equal(Foo, foo) = %v, want %v", got, !wantCS)
	}

	root := t.TempDir()
	child := local.Join(root, "sub", "file.txt")
	if !local.IsAbs(root) {
		t.Errorf("LocalStyle().IsAbs(%q) = false", root)
	}
	if !local.Within(root, child) {
		t.Errorf("LocalStyle().Within(%q, %q) = false", root, child)
	}
	if local.Within(root, local.Join(local.Dir(root), "other")) {
		t.Error("LocalStyle().Within accepted sibling directory")
	}
	if local.Base(child) != "file.txt" || local.Ext(child) != ".txt" {
		t.Errorf("Base/Ext = (%q, %q)", local.Base(child), local.Ext(child))
	}
	rel, err := local.Rel(root, child)
	if err != nil || rel != filepath.Join("sub", "file.txt") {
		t.Errorf("Rel = (%q, %v)", rel, err)
	}
	if got := local.ToSlash(rel); got != "sub/file.txt" {
		t.Errorf("ToSlash = %q, want sub/file.txt", got)
	}
	if got := local.FromSlash("sub/file.txt"); got != rel {
		t.Errorf("FromSlash = %q, want %q", got, rel)
	}
	if !local.IsLocal("a/b") || local.IsLocal("../a") {
		t.Error("IsLocal mismatch")
	}
	if got := local.Within("a", "A/b"); got != !wantCS {
		t.Errorf("LocalStyle().Within(a, A/b) = %v, want %v", got, !wantCS)
	}
}
