package workspace

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWorkspaceWatchIgnored(t *testing.T) {
	root := t.TempDir()
	ws, err := Open(root, Options{
		Exclude:      []string{"*.log"},
		WatchExclude: []string{"dist/"},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ws.Close() })
	root = ws.Root()

	outside := filepath.Join(t.TempDir(), "other.go")
	if err := os.WriteFile(outside, []byte("package other\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name string
		path string
		want bool
	}{
		{name: "empty", path: "", want: true},
		{name: "normal workspace file", path: filepath.Join(root, "main.go"), want: false},
		{name: "watch excluded dir", path: filepath.Join(root, "dist", "app.js"), want: true},
		{name: "node_modules", path: filepath.Join(root, "node_modules", "pkg", "index.js"), want: true},
		{name: "files exclude glob", path: filepath.Join(root, "debug.log"), want: true},
		{name: "svn metadata", path: filepath.Join(root, ".svn", "wc.db"), want: true},
		{name: "nested svn metadata", path: filepath.Join(root, "lib", ".svn", "pristine", "ab", "x.svn-base"), want: true},
		{name: "hg metadata", path: filepath.Join(root, ".hg", "store", "data"), want: true},
		{name: "svn-like name", path: filepath.Join(root, ".svnignore"), want: false},
		{name: "outside workspace", path: outside, want: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ws.WatchIgnored(tc.path); got != tc.want {
				t.Fatalf("WatchIgnored(%q) = %v; want %v", tc.path, got, tc.want)
			}
		})
	}
}
