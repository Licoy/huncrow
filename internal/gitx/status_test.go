package gitx

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestParsePorcelainStatus(t *testing.T) {
	const oid = "0123456789abcdef0123456789abcdef01234567"
	input := strings.Join([]string{
		"# branch.oid " + oid,
		"# branch.head feature/demo",
		"# branch.upstream origin/main",
		"# branch.ab +3 -12",
		"# future.header useful info",
		"1 .M N... 100644 100644 100644 abc def  文件\nwith tab\t ",
		"1 M. SC.. 160000 160000 160000 abc def module name",
		"2 R. N... 100644 100644 100644 abc def R100 new\tname",
		"old\nname",
		"2 C. N... 100644 100644 100644 abc def C85 copied",
		"source",
		"u UU N... 100644 100644 100644 100644 abc def fed conflict",
		"? :(glob)*",
		"! ignored",
		"",
	}, "\x00")
	got, err := parseStatus([]byte(input))
	want := Status{
		Branch: "feature/demo", Head: oid, Upstream: "origin/main", Ahead: 3, Behind: 12,
		Files: []FileStatus{
			{Path: " 文件\nwith tab\t ", Index: '.', Worktree: 'M'},
			{Path: "module name", Index: 'M', Worktree: '.', Submodule: true, SubmoduleState: SubmoduleState{CommitChanged: true}},
			{Path: "new\tname", OrigPath: "old\nname", Index: 'R', Worktree: '.'},
			{Path: "copied", OrigPath: "source", Index: 'C', Worktree: '.'},
			{Path: "conflict", Index: 'U', Worktree: 'U', Conflict: true},
			{Path: ":(glob)*", Index: '?', Worktree: '?'},
			{Path: "ignored", Index: '!', Worktree: '!'},
		},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("parseStatus = %+v, %v, want %+v", got, err, want)
	}
	got, err = parseStatus([]byte("# branch.oid " + oid + "\x00# branch.head (detached)\x00"))
	if err != nil || !got.Detached || got.Branch != oid[:7] || got.Head != oid {
		t.Fatalf("parseStatus detached = %+v, %v", got, err)
	}
	got, err = parseStatus([]byte("# branch.oid (initial)\x00# branch.head main\x00"))
	if err != nil || got.Head != "" || got.Branch != "main" || got.Detached {
		t.Fatalf("parseStatus unborn = %+v, %v", got, err)
	}
}

func TestParsePorcelainStatusMalformed(t *testing.T) {
	for _, record := range []string{
		"# branch.ab +not-a-number -2\x00", "# branch.ab +2 3\x00", "? incomplete",
		"1 M N... 100644 100644 100644 abc def file\x00", "u UU N...\x00", "unexpected x\x00",
		"2 R. N... 100644 100644 100644 abc def R100 name\x00",
	} {
		if _, err := parseStatus([]byte(record)); err == nil {
			t.Errorf("parseStatus(%q) succeeded", record)
		}
	}
}

func TestParseStatusSubmoduleState(t *testing.T) {
	for _, test := range []struct {
		field     string
		submodule bool
		state     SubmoduleState
	}{
		{"S..U", true, SubmoduleState{Untracked: true}},
		{"SC..", true, SubmoduleState{CommitChanged: true}},
		{"S.M.", true, SubmoduleState{Modified: true}},
		{"SCMU", true, SubmoduleState{CommitChanged: true, Modified: true, Untracked: true}},
		{"N...", false, SubmoduleState{}},
	} {
		t.Run(test.field, func(t *testing.T) {
			got, err := parseFileStatus("1 .M " + test.field + " 160000 160000 160000 abc def module")
			if err != nil || got.Submodule != test.submodule || got.SubmoduleState != test.state {
				t.Fatalf("parseFileStatus = %+v, %v, want submodule=%v state=%+v", got, err, test.submodule, test.state)
			}
		})
	}
}

func TestStatusSubmoduleState(t *testing.T) {
	repo, remote := newSubmoduleTestRepo(t)
	const path = "module name"
	repoGit(t, repo, "submodule", "add", "--", remote, path)
	repoGit(t, repo, "commit", "-m", "add submodule")
	module, err := repo.git.Open(filepath.Join(repo.Root(), path))
	if err != nil {
		t.Fatal(err)
	}
	repoGit(t, module, "checkout", "--detach", "HEAD^")
	putGitFile(t, module, "tracked.txt", "modified\n")
	putGitFile(t, module, "untracked.txt", "untracked\n")
	files := readGitStatus(t, repo).Files
	want := FileStatus{
		Path: path, Index: '.', Worktree: 'M', Submodule: true,
		SubmoduleState: SubmoduleState{CommitChanged: true, Modified: true, Untracked: true},
	}
	if len(files) != 1 || files[0] != want {
		t.Fatalf("status files = %+v, want [%+v]", files, want)
	}
}

func TestStageAndUnstageLiteralPaths(t *testing.T) {
	repo := newTestRepo(t)
	ctx := t.Context()
	const path = "work[1].txt"
	putGitFile(t, repo, path, "first")
	putGitFile(t, repo, "work1.txt", "sibling")
	if err := repo.Stage(ctx); err != nil {
		t.Fatal(err)
	}
	if status := readGitStatus(t, repo); status.Head != "" || status.Branch != "main" || len(status.Files) != 2 || status.Files[0].Index != '?' {
		t.Fatalf("initial status = %+v", status)
	}
	if err := repo.Stage(ctx, path); err != nil {
		t.Fatal(err)
	}
	putGitFile(t, repo, path, "working copy")
	if err := repo.Unstage(ctx); err != nil {
		t.Fatal(err)
	}
	if status := readGitStatus(t, repo); status.Files[0] != (FileStatus{Path: path, Index: 'A', Worktree: 'M'}) || status.Files[1].Index != '?' {
		t.Fatalf("literal stage = %+v", status)
	}
	if err := repo.Unstage(ctx, path); err != nil {
		t.Fatal(err)
	}
	if status := readGitStatus(t, repo); len(status.Files) != 2 || status.Files[0].Index != '?' || status.Files[1].Index != '?' {
		t.Fatalf("unborn unstage = %+v", status)
	}
	if contents, err := os.ReadFile(filepath.Join(repo.Root(), path)); err != nil || string(contents) != "working copy" {
		t.Fatalf("working copy = %q, %v", contents, err)
	}
	if err := repo.Commit(ctx, "root", CommitOptions{AllowEmpty: true}); err != nil {
		t.Fatal(err)
	}
	if err := repo.Stage(ctx, path); err != nil {
		t.Fatal(err)
	}
	if err := repo.Unstage(ctx, path); err != nil {
		t.Fatal(err)
	}
	if status := readGitStatus(t, repo); len(status.Files) != 2 || status.Files[0].Index != '?' || status.Files[1].Index != '?' {
		t.Fatalf("existing branch unstage = %+v", status)
	}
}

func TestStatusDetachedAndOperationMarkers(t *testing.T) {
	repo := newTestRepo(t)
	if err := repo.Commit(t.Context(), "root", CommitOptions{AllowEmpty: true}); err != nil {
		t.Fatal(err)
	}
	repoGit(t, repo, "config", "core.abbrev", "11")
	repoGit(t, repo, "checkout", "--detach")
	status := readGitStatus(t, repo)
	if !status.Detached || status.Branch != status.Head[:11] || status.Merging || status.Rebasing {
		t.Fatalf("detached status = %+v", status)
	}
	if err := os.WriteFile(filepath.Join(repo.GitDir(), "MERGE_HEAD"), []byte(status.Head+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, marker := range []string{"rebase-merge", "rebase-apply"} {
		path := filepath.Join(repo.GitDir(), marker)
		if err := os.Mkdir(path, 0o755); err != nil {
			t.Fatal(err)
		}
		if status := readGitStatus(t, repo); !status.Merging || !status.Rebasing {
			t.Fatalf("status with %s = %+v", marker, status)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
}

func readGitStatus(t *testing.T, repo *Repo) Status {
	t.Helper()
	status, err := repo.Status(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return status
}

func TestParseStatusRecordsSeparateIgnored(t *testing.T) {
	input := strings.Join([]string{
		"# branch.head main",
		"1 .M N... 100644 100644 100644 abc def tracked.go",
		"? fresh.txt",
		"! dist/",
		"! app.log",
		"! /",
		"",
	}, "\x00")
	got, err := parseStatusRecords([]byte(input), true)
	if err != nil {
		t.Fatal(err)
	}
	wantFiles := []FileStatus{
		{Path: "tracked.go", Index: '.', Worktree: 'M'},
		{Path: "fresh.txt", Index: '?', Worktree: '?'},
	}
	wantIgnored := []string{"dist", "app.log"}
	if !reflect.DeepEqual(got.Files, wantFiles) {
		t.Fatalf("Files = %+v; want %+v", got.Files, wantFiles)
	}
	if !reflect.DeepEqual(got.Ignored, wantIgnored) {
		t.Fatalf("Ignored = %+v; want %+v", got.Ignored, wantIgnored)
	}
}

func TestStatusWithOptionsIgnored(t *testing.T) {
	repo := newTestRepo(t)
	writeFile := func(rel, content string) {
		t.Helper()
		full := filepath.Join(repo.Root(), filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	makeDir := func(rel string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(repo.Root(), filepath.FromSlash(rel)), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	writeFile(".gitignore", strings.Join([]string{
		"dist/",
		"build",
		"empty_ign/",
		"*.log",
		"forced_dir/",
		"partial/*",
		"!partial/keep.txt",
		"*.d/",
		"!keep.d/",
		"中文目录/sub_ign/",
		"",
	}, "\n"))
	writeFile("dist/sub/bundle.js", "console.log(1)\n")
	writeFile("build/out/app.o", "bin\n")
	makeDir("empty_ign")
	writeFile("logs_only/app.log", "log\n")
	writeFile("forced_dir/tracked.txt", "v1\n")
	writeFile("forced_dir/ignored.txt", "ign\n")
	writeFile("forced_dir/nested/deep.txt", "deep\n")
	writeFile("partial/keep.txt", "keep\n")
	writeFile("partial/drop.txt", "drop\n")
	makeDir("drop.d")
	writeFile("keep.d/ok.txt", "ok\n")
	writeFile("sub/.gitignore", "local_ign/\n*.tmp\n")
	writeFile("sub/local_ign/cache.dat", "c\n")
	writeFile("sub/a.tmp", "t\n")
	writeFile("tracked_ign.log", "v1\n")
	writeFile("normal.txt", "n\n")
	writeFile("中文 空格 [1].log", "zh\n")
	writeFile("中文目录/sub_ign/a.txt", "zh\n")

	infoDir := filepath.Join(repo.CommonDir(), "info")
	if err := os.MkdirAll(infoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(infoDir, "exclude"), []byte("excluded_by_info.txt\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeFile("excluded_by_info.txt", "e\n")

	repoGit(t, repo, "add", ".gitignore", "normal.txt", "sub/.gitignore", "partial/keep.txt")
	repoGit(t, repo, "add", "-f", "tracked_ign.log", "forced_dir/tracked.txt")
	repoGit(t, repo, "commit", "-q", "-m", "initial")

	// Modify force-tracked ignored files to verify they stay in Files and out of Ignored.
	writeFile("tracked_ign.log", "v2\n")
	writeFile("forced_dir/tracked.txt", "v2\n")

	defaultStatus := readGitStatus(t, repo)
	if len(defaultStatus.Ignored) != 0 {
		t.Fatalf("Status().Ignored = %v; want empty", defaultStatus.Ignored)
	}
	for _, f := range defaultStatus.Files {
		if f.Index == '!' || f.Worktree == '!' {
			t.Fatalf("Status().Files unexpectedly contains ignored entry %+v", f)
		}
	}

	got, err := repo.StatusWithOptions(t.Context(), StatusOptions{IncludeIgnored: true})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Files, defaultStatus.Files) {
		t.Fatalf("StatusWithOptions Files = %+v; want %+v", got.Files, defaultStatus.Files)
	}
	for _, f := range got.Files {
		if f.Index == '!' || f.Worktree == '!' {
			t.Fatalf("StatusWithOptions Files must not include ignored entry %+v", f)
		}
	}

	gotIgnored := slices.Clone(got.Ignored)
	slices.Sort(gotIgnored)
	wantIgnored := []string{
		"build",
		"dist",
		"drop.d",
		"empty_ign",
		"excluded_by_info.txt",
		"forced_dir/ignored.txt",
		"forced_dir/nested",
		"logs_only/app.log",
		"partial/drop.txt",
		"sub/a.tmp",
		"sub/local_ign",
		"中文 空格 [1].log",
		"中文目录/sub_ign",
	}
	slices.Sort(wantIgnored)
	if !reflect.DeepEqual(gotIgnored, wantIgnored) {
		t.Fatalf("StatusWithOptions Ignored =\n  %q\nwant\n  %q", gotIgnored, wantIgnored)
	}
}

func TestStatusWithOptionsIgnoredUnbornHead(t *testing.T) {
	repo := newTestRepo(t)
	writeFile := func(rel, content string) {
		t.Helper()
		full := filepath.Join(repo.Root(), filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(".gitignore", "sub_ign/\n*.tmp\n")
	writeFile("untracked_parent/sub_ign/deep.txt", "1\n")
	writeFile("notes.tmp", "2\n")
	writeFile("readme.md", "hello\n")

	got, err := repo.StatusWithOptions(t.Context(), StatusOptions{IncludeIgnored: true})
	if err != nil {
		t.Fatal(err)
	}
	if got.Head != "" {
		t.Fatalf("unborn Head = %q; want empty", got.Head)
	}
	gotIgnored := slices.Clone(got.Ignored)
	slices.Sort(gotIgnored)
	wantIgnored := []string{"notes.tmp", "untracked_parent/sub_ign"}
	if !reflect.DeepEqual(gotIgnored, wantIgnored) {
		t.Fatalf("unborn Ignored = %q; want %q", gotIgnored, wantIgnored)
	}
	var filePaths []string
	for _, f := range got.Files {
		filePaths = append(filePaths, f.Path)
	}
	slices.Sort(filePaths)
	wantFiles := []string{".gitignore", "readme.md"}
	if !reflect.DeepEqual(filePaths, wantFiles) {
		t.Fatalf("unborn Files = %q; want %q", filePaths, wantFiles)
	}
}
