package search

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Licoy/huncrow/internal/workspace"
)

// fakeSvnDir names the environment variable that turns the test binary into
// a fake svn: it logs each run to calls in that folder and prints the file
// named after the property it is asked for, or fails when there is none.
// As svn does, it writes the target's absolute path with forward slashes,
// in place of {root}.
const fakeSvnDir = "HUNCROW_TEST_FAKE_SVN"

func TestMain(m *testing.M) {
	if dir := os.Getenv(fakeSvnDir); dir != "" {
		os.Exit(runFakeSvn(dir, os.Args[1:]))
	}
	os.Exit(m.Run())
}

func runFakeSvn(dir string, args []string) int {
	if len(args) < 3 || args[0] != "propget" || !strings.HasSuffix(args[len(args)-1], "@") {
		return 2
	}
	target := filepath.ToSlash(strings.TrimSuffix(args[len(args)-1], "@"))
	log, err := os.OpenFile(filepath.Join(dir, "calls"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return 2
	}
	_, err = fmt.Fprintln(log, strings.Join(args, " "))
	if closeErr := log.Close(); err != nil || closeErr != nil {
		return 2
	}
	out, err := os.ReadFile(filepath.Join(dir, strings.ReplaceAll(args[1], ":", "_")+".xml"))
	if err != nil {
		return 1
	}
	_, err = os.Stdout.WriteString(strings.ReplaceAll(string(out), "{root}", target))
	if err != nil {
		return 2
	}
	return 0
}

// fakeSvn returns the client and environment that run the fake svn with
// the given propget outputs, and a function that counts its runs.
func fakeSvn(t *testing.T, outputs map[string]string) (string, []string, func() int) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for prop, out := range outputs {
		if err := os.WriteFile(filepath.Join(dir, strings.ReplaceAll(prop, ":", "_")+".xml"), []byte(out), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	calls := func() int {
		data, err := os.ReadFile(filepath.Join(dir, "calls"))
		if os.IsNotExist(err) {
			return 0
		}
		if err != nil {
			t.Fatal(err)
		}
		return strings.Count(string(data), "\n")
	}
	// A race-enabled binary otherwise waits a second each time it exits.
	return exe, append(os.Environ(), fakeSvnDir+"="+dir, "GORACE=atexit_sleep_ms=0"), calls
}

func TestListingSkipsVCSMetadata(t *testing.T) {
	root := searchTempDir(t)
	for _, name := range []string{
		"main.go", "lib/util.go",
		".svn/wc.db", ".svn/pristine/ab/abcd.svn-base", "lib/.svn/text-base/util.go.svn-base",
		".hg/store/data/main.go.i", ".SVN/entries",
	} {
		writeSearchFixture(t, root, name, "needle\n")
	}
	ix := NewIndex(root, IndexOptions{})
	refreshIndex(t, ix)
	checkIndexSet(t, ix, "lib/util.go", "main.go")

	results, _ := collectSearch(t, root, Query{Pattern: "needle"})
	var got []string
	for _, r := range results {
		rel, err := filepath.Rel(root, r.Path)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, filepath.ToSlash(rel))
	}
	slices.Sort(got)
	if want := []string{"lib/util.go", "main.go"}; !slices.Equal(got, want) {
		t.Fatalf("search matched %q, want %q", got, want)
	}

	pristine := writeSearchFixture(t, root, ".svn/pristine/cd/cdef.svn-base", "needle\n")
	ix.Apply([]workspace.Change{{Op: workspace.Created, Path: filepath.Dir(pristine), IsDir: true}, {Op: workspace.Created, Path: pristine}})
	checkIndexSet(t, ix, "lib/util.go", "main.go")
}

func TestParseSvnProperties(t *testing.T) {
	root := filepath.Join(searchTempDir(t), "wc")
	at := func(rel string) string { return filepath.ToSlash(filepath.Join(root, rel)) }
	out := `<?xml version="1.0" encoding="UTF-8"?>
<properties>
<target path="https://svn.example.com/repo/trunk">
<inherited_property name="svn:global-ignores">*.tmp
</inherited_property>
</target>
<target path="` + filepath.Dir(root) + `">
<inherited_property name="svn:global-ignores">*.bak</inherited_property>
</target>
<target path="` + at(".") + `">
<property name="svn:ignore">build
  *.log

bad[
deep/path
</property>
</target>
<target path="` + at("src/gen") + `">
<property name="svn:ignore" encoding="base64">b3V0Cg==</property>
</target>
<target path="` + filepath.Join(root, "docs") + `">
<property name="svn:ignore">_site</property>
</target>
<target path="` + filepath.ToSlash(filepath.Join(filepath.Dir(root), "other")) + `">
<property name="svn:ignore">outside</property>
</target>
<target path="relative">
<property name="svn:ignore">unknown</property>
</target>
</properties>
`
	got := parseSvnProperties([]byte(out), root)
	want := []svnProperty{
		{dir: ".", inherited: true, patterns: []string{"*.tmp"}},
		{dir: ".", inherited: true, patterns: []string{"*.bak"}},
		{dir: ".", patterns: []string{"build", "*.log"}},
		{dir: "src/gen", patterns: []string{"out"}},
		{dir: "docs", patterns: []string{"_site"}},
	}
	if len(got) != len(want) {
		t.Fatalf("parseSvnProperties = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i].dir != want[i].dir || got[i].inherited != want[i].inherited || !slices.Equal(got[i].patterns, want[i].patterns) {
			t.Fatalf("property %d = %+v, want %+v", i, got[i], want[i])
		}
	}
	if got := parseSvnProperties([]byte("svn: E155007: not a working copy"), root); got != nil {
		t.Fatalf("parse of an error = %+v, want none", got)
	}
}

func TestSvnIgnoreMatches(t *testing.T) {
	rules := &svnIgnore{
		local: map[string][]string{".": {"build"}, "src": {"*.gen.go"}},
		global: []svnGlobalIgnore{
			{patterns: []string{"*.tmp"}},
			{prefix: "web/", patterns: []string{"node_cache"}},
		},
	}
	for rel, want := range map[string]bool{
		".":                       false,
		"build":                   true,
		"build/out/a.o":           true,
		"src/build":               false, // svn:ignore covers only the folder's own children.
		"src/x.gen.go":            true,
		"src/sub/x.gen.go":        false,
		"src/x.go":                false,
		"deep/down/file.tmp":      true,
		"web/node_cache":          true,
		"web/app/node_cache/f.js": true,
		"node_cache":              false,
		"webby/node_cache":        false,
	} {
		if got := rules.ignored(rel); got != want {
			t.Errorf("ignored(%q) = %v, want %v", rel, got, want)
		}
	}
	if (*svnIgnore)(nil).ignored("build") {
		t.Fatal("no rules ignored a path")
	}
}

func TestSvnIgnoreListing(t *testing.T) {
	root := searchTempDir(t)
	for _, name := range []string{"src/main.go", "src/gen/out.go", "build/app.bin", "notes.tmp", "README"} {
		writeSearchFixture(t, root, name, "needle\n")
	}
	db := writeSearchFixture(t, root, ".svn/wc.db", "db")
	svn, env, calls := fakeSvn(t, map[string]string{
		"svn:ignore": `<properties>
<target path="{root}"><property name="svn:ignore">build</property></target>
<target path="{root}/src"><property name="svn:ignore">gen</property></target>
</properties>`,
		"svn:global-ignores": `<properties>
<target path="https://svn.example.com/repo"><inherited_property name="svn:global-ignores">*.tmp</inherited_property></target>
</properties>`,
	})

	ix := NewIndex(root, IndexOptions{Svn: svn, Env: env})
	refreshIndex(t, ix)
	checkIndexSet(t, ix, "README", "src/main.go")
	runs := calls()
	if runs != 2 {
		t.Fatalf("svn ran %d times for the first listing, want 2", runs)
	}

	// Workspace changes keep to the rules the last refresh read.
	ignored := writeSearchFixture(t, root, "src/gen/new.go", "needle\n")
	tmp := writeSearchFixture(t, root, "src/scratch.tmp", "needle\n")
	shown := writeSearchFixture(t, root, "src/util.go", "needle\n")
	ix.Apply([]workspace.Change{{Op: workspace.Created, Path: ignored}, {Op: workspace.Created, Path: tmp}, {Op: workspace.Created, Path: shown}})
	checkIndexSet(t, ix, "README", "src/main.go", "src/util.go")

	results, _ := collectSearch(t, root, Query{Pattern: "needle", Svn: svn, Env: env})
	if len(results) != 3 {
		t.Fatalf("search matched %d files, want README, src/main.go and src/util.go", len(results))
	}
	if calls() != runs {
		t.Fatal("search ran svn again though the working copy database is unchanged")
	}

	if err := os.WriteFile(db, []byte("database changed"), 0o600); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Minute)
	if err := os.Chtimes(db, later, later); err != nil {
		t.Fatal(err)
	}
	refreshIndex(t, ix)
	if calls() != runs+2 {
		t.Fatalf("svn ran %d times after the database changed, want %d", calls(), runs+2)
	}
}

func TestSvnIgnoreFallsBack(t *testing.T) {
	root := searchTempDir(t)
	writeSearchFixture(t, root, "build/out.txt", "x")
	writeSearchFixture(t, root, "main.go", "x")
	db := writeSearchFixture(t, root, ".svn/wc.db", "db")

	// svn failing, as a client older than the working copy does, leaves the
	// listing as it would be without svn.
	svn, env, calls := fakeSvn(t, nil)
	ix := NewIndex(root, IndexOptions{Svn: svn, Env: env})
	refreshIndex(t, ix)
	checkIndexSet(t, ix, "build/out.txt", "main.go")
	if calls() != 2 {
		t.Fatalf("svn ran %d times, want 2", calls())
	}

	// A missing client and a folder outside any working copy run nothing.
	ix = NewIndex(root, IndexOptions{Svn: "huncrow-no-such-svn", Env: []string{"PATH=" + t.TempDir()}})
	refreshIndex(t, ix)
	checkIndexSet(t, ix, "build/out.txt", "main.go")
	if err := os.Remove(db); err != nil {
		t.Fatal(err)
	}
	plain := searchTempDir(t)
	writeSearchFixture(t, plain, "a.txt", "x")
	svn, env, calls = fakeSvn(t, nil)
	ix = NewIndex(plain, IndexOptions{Svn: svn, Env: env})
	refreshIndex(t, ix)
	checkIndexSet(t, ix, "a.txt")
	if calls() != 0 {
		t.Fatalf("svn ran %d times outside a working copy, want 0", calls())
	}
}
