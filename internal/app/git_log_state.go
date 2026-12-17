package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/session"
	"github.com/Licoy/huncrow/locales"
)

const gitLogDebounce = 250 * time.Millisecond

type gitLogScrollMode uint8

const (
	gitLogScrollNone gitLogScrollMode = iota
	gitLogScrollRefresh
	gitLogScrollTop
	gitLogScrollCommit
)

// gitLogRepoRef tracks a selected repository and its lifetime generation in the
// Git Log view's repository filter (UI-only state, never persisted to session).
type gitLogRepoRef struct {
	rs  *repoState
	gen uint64
}

// gitLogEntry pairs a commit row in the Git Log table with its owning
// repository metadata. In single-repo mode repoKey is empty so key() equals
// commit.Hash; in merged multi-repo mode repoKey disambiguates identical commit
// hashes across repositories.
type gitLogEntry struct {
	repo      *repoState
	repoKey   string
	repoName  string
	repoTip   string
	repoIndex int
	commit    gitx.LogCommit
}

func (e gitLogEntry) key() string {
	return gitLogEntryKey(e.repoKey, e.commit.Hash)
}

func gitLogEntryKey(repoKey, hash string) string {
	if repoKey == "" {
		return hash
	}
	return repoKey + "\x00" + hash
}

func gitLogRepoKey(rs *repoState) string {
	if rs == nil {
		return ""
	}
	if k := rs.key(); k != "" {
		return k
	}
	if rs.target.Rel != "" {
		return rs.target.Rel
	}
	return fmt.Sprintf("ptr:%p", rs)
}

func gitLogRepoTooltip(rs *repoState) string {
	if rs == nil {
		return ""
	}
	name := rs.displayName()
	if rel := repoRelLabel(rs.target); rel != "" && name != "" {
		return name + " (" + rel + ")"
	}
	return name
}

// gitLogRepoStream buffers fetched commits for one repository during multi-repo
// K-way pagination so already-displayed rows stay stable when loading more pages.
type gitLogRepoStream struct {
	rs       *repoState
	gen      uint64
	repoKey  string
	name     string
	tip      string
	order    int
	colorIdx int
	offset   int
	hasMore  bool
	failed   bool
	buffer   []gitLogEntry
}

// gitLogMultiPageResult holds one repository's fetched page for applyMultiPage.
type gitLogMultiPageResult struct {
	rs       *repoState
	gen      uint64
	repoKey  string
	name     string
	tip      string
	order    int
	colorIdx int
	fetched  bool
	res      gitx.LogResult
	err      error
}

type gitLogState struct {
	repo                                             *repoState
	repoGen                                          uint64
	repoFilter                                       []gitLogRepoRef
	multi                                            bool
	historyDiff                                      *historyDiff
	historyLocal, historyPath, appliedFollowPath     string
	state                                            session.GitLog
	loaded, loading, more, dirty                     bool
	err                                              string
	generation, metadataGeneration, detailGeneration uint64
	cancel                                           context.CancelFunc
	offset                                           int
	commits                                          []gitx.LogCommit
	entries                                          []gitLogEntry
	streams                                          []gitLogRepoStream
	graph                                            []gitx.GraphRow
	graphWidth                                       float32
	exact, pinned                                    *gitx.LogCommit
	exactEntry, pinnedEntry, pendingJumpEntry        *gitLogEntry
	selected                                         ui.Selection[string]
	list                                             ui.ListState
	scroll                                           ui.ScrollState
	scrollMode                                       gitLogScrollMode
	scrollHash                                       string
	filter, pane, table                              ui.Handle
	focusFilter, focusTable, focused                 bool
	debounce                                         time.Time
	pushed                                           map[string]bool
	metadata                                         gitLogMetadata
	detail                                           gitx.CommitDetail
	detailRepo                                       *repoState
	detailRepoGen                                    uint64
	detailKey, detailHash, detailError               string
	files                                            ui.Selection[string]
	fileList, branchesList                           ui.ListState
	messageRatio                                     float32 // Percent of the detail column the commit message takes.
	collapsed                                        map[string]bool
	fileCollapsed                                    map[string]bool
	authorQuery                                      string
	menuKey, menuAction                              string
	menuRepo                                         *repoState
	menuCheck                                        *gitCommitCheck
	headerCols                                       gitLogHeaderHandles
	colResize                                        gitLogColResize
	jumpExact                                        bool
	rewriteGeneration                                uint64
	rebaseStashed                                    bool
	rebase                                           *gitRebaseEditor
}

type gitLogMetadata struct {
	branches []gitx.Branch
	remotes  []gitx.Remote
	tags     []gitx.Tag
	authors  []gitx.Author
	email    string
}

func mergeGitLogMetadata(list []gitLogMetadata) gitLogMetadata {
	var out gitLogMetadata
	seenBranch := make(map[string]int)
	seenRemote := make(map[string]bool)
	seenTag := make(map[string]bool)
	authorIdx := make(map[string]int)
	for _, m := range list {
		if out.email == "" && m.email != "" {
			out.email = m.email
		}
		for _, r := range m.remotes {
			if !seenRemote[r.Name] {
				seenRemote[r.Name] = true
				out.remotes = append(out.remotes, r)
			}
		}
		for _, b := range m.branches {
			k := "L:" + b.Name
			if b.Remote {
				k = "R:" + b.Name
			}
			if idx, ok := seenBranch[k]; ok {
				if b.Current {
					out.branches[idx].Current = true
				}
				continue
			}
			seenBranch[k] = len(out.branches)
			out.branches = append(out.branches, b)
		}
		for _, t := range m.tags {
			if !seenTag[t.Name] {
				seenTag[t.Name] = true
				out.tags = append(out.tags, t)
			}
		}
		for _, a := range m.authors {
			k := a.Name + "\x00" + a.Email
			if idx, ok := authorIdx[k]; ok {
				out.authors[idx].Commits += a.Commits
				continue
			}
			authorIdx[k] = len(out.authors)
			out.authors = append(out.authors, a)
		}
	}
	slices.SortFunc(out.authors, func(a, b gitx.Author) int {
		return cmp.Or(cmp.Compare(b.Commits, a.Commits), strings.Compare(a.Name, b.Name), strings.Compare(a.Email, b.Email))
	})
	return out
}

func cloneGitLogState(f session.GitLog) session.GitLog {
	f.Refs, f.Authors, f.Paths = slices.Clone(f.Refs), slices.Clone(f.Authors), slices.Clone(f.Paths)
	f.Columns = maps.Clone(f.Columns)
	return f
}

func gitLogStatesEqual(a, b session.GitLog) bool {
	return slices.Equal(a.Refs, b.Refs) && slices.Equal(a.Authors, b.Authors) && slices.Equal(a.Paths, b.Paths) &&
		a.Text == b.Text && a.Date == b.Date && a.Since == b.Since && a.Until == b.Until &&
		a.Head == b.Head && a.Regex == b.Regex && a.MatchCase == b.MatchCase && a.Follow == b.Follow &&
		a.FileTree == b.FileTree && a.BranchRatio == b.BranchRatio && a.DetailRatio == b.DetailRatio &&
		maps.Equal(a.Columns, b.Columns)
}

func gitLogOptions(f session.GitLog, now time.Time) (gitx.LogOptions, error) {
	o := gitx.LogOptions{Refs: slices.Clone(f.Refs), Authors: slices.Clone(f.Authors), Paths: slices.Clone(f.Paths),
		Text: strings.TrimSpace(f.Text), Regex: f.Regex, MatchCase: f.MatchCase, Follow: f.Follow && gitLogCanFollow(f.Paths)}
	if f.Head {
		o.Scope = gitx.LogHead
	}
	switch f.Date {
	case "24h":
		o.Since = now.Add(-24 * time.Hour)
	case "7d":
		o.Since = now.AddDate(0, 0, -7)
	case "30d":
		o.Since = now.AddDate(0, 0, -30)
	case "custom":
		var err error
		o.Since, err = gitLogDate(f.Since, now.Location())
		if err != nil {
			return o, err
		}
		o.Until, err = gitLogDate(f.Until, now.Location())
		if err != nil || (!o.Since.IsZero() && !o.Until.IsZero() && o.Until.Before(o.Since)) {
			return o, errors.New(locales.GitLogInvalidDate())
		}
		if !o.Until.IsZero() {
			o.Until = o.Until.AddDate(0, 0, 1).Add(-time.Second)
		}
	}
	return o, nil
}

func gitLogDate(value string, loc *time.Location) (time.Time, error) {
	if strings.TrimSpace(value) == "" {
		return time.Time{}, nil
	}
	d, err := time.ParseInLocation(time.DateOnly, strings.TrimSpace(value), loc)
	if err != nil {
		return time.Time{}, errors.New(locales.GitLogInvalidDate())
	}
	return d, nil
}

func gitLogCanFollow(paths []string) bool {
	return len(paths) == 1 && paths[0] != "." && !strings.HasSuffix(paths[0], "/")
}

func toggleGitLogValue(items []string, item string) []string {
	if i := slices.Index(items, item); i >= 0 {
		return slices.Concat(items[:i], items[i+1:])
	}
	return append(slices.Clone(items), item)
}

func (s *gitLogState) baseEntries(defaultRepo *repoState) []gitLogEntry {
	if s.multi || len(s.entries) == len(s.commits) && len(s.entries) > 0 {
		return s.entries
	}
	if len(s.commits) == 0 {
		return nil
	}
	entries := make([]gitLogEntry, len(s.commits))
	for i, cm := range s.commits {
		entries[i] = gitLogEntry{repo: defaultRepo, commit: cm}
	}
	return entries
}

func (s *gitLogState) tableEntries(defaultRepo *repoState) []gitLogEntry {
	base := s.baseEntries(defaultRepo)
	var pinned *gitLogEntry
	if s.pinnedEntry != nil {
		pinned = s.pinnedEntry
	} else if s.pinned != nil {
		e := gitLogEntry{repo: defaultRepo, commit: *s.pinned}
		pinned = &e
	}
	if pinned == nil || slices.ContainsFunc(base, func(e gitLogEntry) bool { return e.key() == pinned.key() }) {
		return base
	}
	out := make([]gitLogEntry, 0, len(base)+1)
	out = append(out, *pinned)
	out = append(out, base...)
	return out
}

func (s *gitLogState) selectedEntries(defaultRepo *repoState) []gitLogEntry {
	base := s.baseEntries(defaultRepo)
	var pinned *gitLogEntry
	if s.pinnedEntry != nil {
		pinned = s.pinnedEntry
	} else if s.pinned != nil {
		e := gitLogEntry{repo: defaultRepo, commit: *s.pinned}
		pinned = &e
	}
	if pinned != nil && s.selected.Has(pinned.key()) && !slices.ContainsFunc(base, func(e gitLogEntry) bool { return e.key() == pinned.key() }) {
		if at := keyboardRows(&s.list); *at == 0 || s.selected.Len() == 1 {
			return []gitLogEntry{*pinned}
		}
	}
	var out []gitLogEntry
	for _, e := range base {
		if s.selected.Has(e.key()) {
			out = append(out, e)
		}
	}
	return out
}

func (s *gitLogState) selectedCommits() []gitx.LogCommit {
	entries := s.selectedEntries(s.repo)
	if len(entries) == 0 {
		return nil
	}
	out := make([]gitx.LogCommit, len(entries))
	for i, e := range entries {
		out[i] = e.commit
	}
	return out
}

func gitLogEntryCommits(entries []gitLogEntry) []gitx.LogCommit {
	if len(entries) == 0 {
		return nil
	}
	out := make([]gitx.LogCommit, len(entries))
	for i, e := range entries {
		out[i] = e.commit
	}
	return out
}

// commonEntryRepo returns the single repository owning every entry in entries,
// or (nil, false) when entries is empty or spans multiple repositories.
func commonEntryRepo(entries []gitLogEntry, fallback *repoState) (*repoState, bool) {
	if len(entries) == 0 {
		return nil, false
	}
	first := entries[0].repo
	if first == nil {
		first = fallback
	}
	firstKey := entries[0].repoKey
	for _, e := range entries[1:] {
		rs := e.repo
		if rs == nil {
			rs = fallback
		}
		if rs != first || e.repoKey != firstKey {
			return nil, false
		}
	}
	return first, first != nil
}

func gitLogPath(value string) (string, bool) {
	raw := strings.TrimSpace(value)
	rel := path.Clean(raw)
	if raw == "" || !utf8.ValidString(raw) || strings.ContainsAny(raw, "\x00\r\n\\") || strings.HasPrefix(rel, "/") || rel == ".." || strings.HasPrefix(rel, "../") {
		return "", false
	}
	if rel != "." && strings.HasSuffix(raw, "/") {
		rel += "/"
	}
	return rel, true
}

func gitLogDateProblem(f session.GitLog) string {
	if _, err := gitLogOptions(f, time.Now()); err != nil {
		return err.Error()
	}
	return ""
}
