package gitx

import (
	"slices"
	"testing"
)

func TestLogAndCommitDetails(t *testing.T) {
	repo := newTestRepo(t)
	ctx := t.Context()

	// Unborn repository returns empty log without error.
	res, err := repo.Log(ctx, LogOptions{Scope: LogAll})
	if err != nil {
		t.Fatalf("Log(LogAll) on unborn repo: %v", err)
	}
	if len(res.Commits) != 0 || res.HasMore {
		t.Fatalf("unborn LogAll = %+v; want empty", res)
	}
	res, err = repo.Log(ctx, LogOptions{Scope: LogHead})
	if err != nil {
		t.Fatalf("Log(LogHead) on unborn repo: %v", err)
	}
	if len(res.Commits) != 0 || res.HasMore {
		t.Fatalf("unborn LogHead = %+v; want empty", res)
	}

	// Root commit with body.
	putGitFile(t, repo, "a.txt", "hello\n")
	if err := repo.Stage(ctx, "a.txt"); err != nil {
		t.Fatal(err)
	}
	if err := repo.Commit(ctx, "initial commit\n\ndetailed body line", CommitOptions{}); err != nil {
		t.Fatal(err)
	}
	root := readLastCommit(t, repo)

	// Tag root commit.
	repoGit(t, repo, "tag", "v0.1.0")

	// Feature branch commit with rename + new file.
	repoGit(t, repo, "checkout", "-b", "feat/demo")
	repoGit(t, repo, "mv", "a.txt", "renamed.txt")
	putGitFile(t, repo, "feat.txt", "feature\n")
	if err := repo.Stage(ctx, "renamed.txt", "feat.txt"); err != nil {
		t.Fatal(err)
	}
	if err := repo.Commit(ctx, "feat: add demo", CommitOptions{}); err != nil {
		t.Fatal(err)
	}
	featCommit := readLastCommit(t, repo)

	// Back to main, add divergent commit, then merge --no-ff.
	repoGit(t, repo, "checkout", "main")
	putGitFile(t, repo, "main.txt", "main work\n")
	if err := repo.Stage(ctx, "main.txt"); err != nil {
		t.Fatal(err)
	}
	if err := repo.Commit(ctx, "chore: main change", CommitOptions{}); err != nil {
		t.Fatal(err)
	}
	repoGit(t, repo, "merge", "--no-ff", "feat/demo", "-m", "merge feat/demo")
	mergeCommit := readLastCommit(t, repo)

	// LogAll returns all 4 commits in topo order with HEAD, branches, and tag.
	allRes, err := repo.Log(ctx, LogOptions{Scope: LogAll, Limit: 2})
	if err != nil {
		t.Fatalf("Log(LogAll, limit=2): %v", err)
	}
	if len(allRes.Commits) != 2 || !allRes.HasMore {
		t.Fatalf("page 1 = %d commits, hasMore=%v; want 2, true", len(allRes.Commits), allRes.HasMore)
	}
	if allRes.Commits[0].Hash != mergeCommit.Hash || !allRes.Commits[0].IsHead || len(allRes.Commits[0].Parents) != 2 {
		t.Fatalf("top commit = %+v; want merge HEAD", allRes.Commits[0])
	}

	page2, err := repo.Log(ctx, LogOptions{Scope: LogAll, Skip: 2, Limit: 10})
	if err != nil {
		t.Fatalf("Log(LogAll, skip=2): %v", err)
	}
	if len(page2.Commits) != 2 || page2.HasMore {
		t.Fatalf("page 2 = %d commits, hasMore=%v; want 2, false", len(page2.Commits), page2.HasMore)
	}

	// Verify tag ref on root commit.
	last := page2.Commits[len(page2.Commits)-1]
	if last.Hash != root.Hash {
		t.Fatalf("last commit = %s; want root %s", last.Hash, root.Hash)
	}
	if !slices.Contains(last.Refs, CommitRef{Name: "v0.1.0", Kind: RefTag}) {
		t.Errorf("root refs = %+v; want tag v0.1.0", last.Refs)
	}

	// CommitDetails on root commit includes added file and body.
	rootDetail, err := repo.CommitDetails(ctx, root.Hash)
	if err != nil {
		t.Fatalf("CommitDetails(root): %v", err)
	}
	if rootDetail.Body != "detailed body line" || len(rootDetail.Files) != 1 || rootDetail.Files[0] != (CommitFile{Path: "a.txt", Status: 'A'}) {
		t.Fatalf("rootDetail = %+v", rootDetail)
	}

	// CommitDetails on feature commit detects rename + add.
	featDetail, err := repo.CommitDetails(ctx, featCommit.Hash)
	if err != nil {
		t.Fatalf("CommitDetails(feat): %v", err)
	}
	wantFeat := []CommitFile{
		{Path: "feat.txt", Status: 'A'},
		{Path: "renamed.txt", OrigPath: "a.txt", Status: 'R'},
	}
	if !slices.Equal(featDetail.Files, wantFeat) {
		t.Fatalf("featDetail.Files = %+v; want %+v", featDetail.Files, wantFeat)
	}

	// CommitDetails on merge commit diffs against first parent.
	mergeDetail, err := repo.CommitDetails(ctx, mergeCommit.Hash)
	if err != nil {
		t.Fatalf("CommitDetails(merge): %v", err)
	}
	if len(mergeDetail.Parents) != 2 || len(mergeDetail.Files) != 2 {
		t.Fatalf("mergeDetail = %+v; want 2 parents and 2 changed files", mergeDetail)
	}

	// Invalid revision is rejected.
	if _, err := repo.CommitDetails(ctx, "--bad"); err == nil {
		t.Error("CommitDetails accepted flag-like revision")
	}
}

func TestBuildGraphContinuityAndMerges(t *testing.T) {
	// Topology:
	//   M (merge: parents [A, B])
	//   B (parent [Root])
	//   A (parent [Root])
	//   Root (no parents)
	commits := []LogCommit{
		{Hash: "M", Parents: []string{"A", "B"}, IsHead: true},
		{Hash: "B", Parents: []string{"Root"}},
		{Hash: "A", Parents: []string{"Root"}},
		{Hash: "Root"},
	}
	rows := BuildGraph(commits)
	if len(rows) != 4 {
		t.Fatalf("len(rows) = %d; want 4", len(rows))
	}
	if !rows[0].IsMerge || !rows[0].IsHead || rows[0].Lane != 0 {
		t.Fatalf("row 0 = %+v; want merge HEAD at lane 0", rows[0])
	}
	if rows[1].Lane != 1 {
		t.Fatalf("row 1 (B) lane = %d; want 1", rows[1].Lane)
	}
	if rows[2].Lane != 0 {
		t.Fatalf("row 2 (A) lane = %d; want 0", rows[2].Lane)
	}
	if rows[3].Lane != 0 {
		t.Fatalf("row 3 (Root) lane = %d; want 0", rows[3].Lane)
	}

	// Verify strict boundary continuity: outgoing column+color pairs of row i
	// match incoming column+color pairs of row i+1.
	type slot struct{ col, color int }
	for i := 0; i+1 < len(rows); i++ {
		var out, in []slot
		for _, e := range rows[i].Edges {
			if e.Kind == GraphBottom || e.Kind == GraphPass {
				out = append(out, slot{e.ToCol, e.Color})
			}
		}
		for _, e := range rows[i+1].Edges {
			if e.Kind == GraphTop || e.Kind == GraphPass {
				in = append(in, slot{e.FromCol, e.Color})
			}
		}
		for _, s := range in {
			if !slices.Contains(out, s) {
				t.Errorf("row %d -> %d continuity broken: incoming %+v missing from outgoing %+v", i, i+1, s, out)
			}
		}
	}
}

func TestBuildGraphSkipsParentsOutsideTheList(t *testing.T) {
	// Filtered logs keep real parent hashes for commits the filter dropped.
	// Those hashes must not leave a lane open for the rest of the graph.
	commits := []LogCommit{
		{Hash: "c3", Parents: []string{"hidden-3", "hidden-merge"}},
		{Hash: "c2", Parents: []string{"hidden-2"}},
		{Hash: "c1", Parents: []string{"hidden-1"}},
	}
	rows := BuildGraph(commits)
	if len(rows) != len(commits) {
		t.Fatalf("len(rows) = %d; want %d", len(rows), len(commits))
	}
	for i, row := range rows {
		if row.Lane != 0 || row.MaxLane != 0 {
			t.Fatalf("row %d = %+v; want a single lane", i, row)
		}
		for _, e := range row.Edges {
			if e.Kind == GraphPass || e.Kind == GraphBottom {
				t.Fatalf("row %d edge %+v; omitted parents must not open lanes", i, e)
			}
		}
	}
}

func TestBuildGraphConnectsParentLaterInList(t *testing.T) {
	commits := []LogCommit{
		{Hash: "child", Parents: []string{"parent"}},
		{Hash: "other", Parents: []string{"missing"}},
		{Hash: "parent"},
	}
	rows := BuildGraph(commits)
	if rows[0].Lane != 0 || rows[2].Lane != 0 {
		t.Fatalf("child/parent lanes = %d/%d; want 0/0", rows[0].Lane, rows[2].Lane)
	}
	if rows[1].Lane != 1 || rows[1].MaxLane != 1 {
		t.Fatalf("row 1 = %+v; want the unrelated commit beside the parent lane", rows[1])
	}
	var passed bool
	for _, e := range rows[1].Edges {
		if e.Kind == GraphPass && e.FromCol == 0 && e.ToCol == 0 {
			passed = true
		}
		if e.Kind == GraphBottom {
			t.Fatalf("row 1 edge %+v; missing parent must not continue", e)
		}
	}
	if !passed {
		t.Fatalf("row 1 edges = %+v; want the parent lane to pass through", rows[1].Edges)
	}
}
