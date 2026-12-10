package search

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/workspace"
)

// SearchRoot describes one root folder in a multi-root search or file index.
type SearchRoot struct {
	Name      string
	Root      string
	Workspace *workspace.Workspace
	GitTrust  *gitx.WorkspaceIdentity
}

// RunMulti searches across all roots in order, enforcing q.MaxResults as a
// combined match limit and deduplicating identical file paths (for nested roots).
func RunMulti(ctx context.Context, roots []SearchRoot, q Query, emit func(FileResult)) (Summary, error) {
	if err := ctx.Err(); err != nil || q.Pattern == "" || len(roots) == 0 {
		return Summary{}, err
	}
	if len(roots) == 1 {
		r := roots[0]
		subQ := q
		if r.Workspace != nil {
			subQ.Workspace = r.Workspace
		}
		if r.GitTrust != nil {
			subQ.GitTrust = r.GitTrust
		}
		return Run(ctx, r.Root, subQ, emit)
	}
	start := time.Now()
	limit := q.MaxResults
	if limit < 0 {
		return Summary{}, errors.New("search: negative result limit")
	}
	if limit == 0 {
		limit = defaultMaxResults
	}

	style := resolvePathStyle(q.PathStyle, q.Workspace)
	seenPaths := make(map[string]struct{})
	var total Summary
	for _, r := range roots {
		if err := ctx.Err(); err != nil {
			total.Duration = time.Since(start)
			return total, err
		}
		remaining := limit - total.Matches
		if remaining <= 0 {
			total.Truncated = true
			break
		}
		subQ := q
		subQ.MaxResults = remaining
		subQ.Workspace = r.Workspace
		subQ.GitTrust = r.GitTrust
		if r.GitTrust == nil {
			subQ.Git = ""
			subQ.GitBin = nil
		}
		emittedFiles := 0
		emittedMatches := 0
		curRoot := r.Root
		sum, err := Run(ctx, curRoot, subQ, func(res FileResult) {
			// When roots are nested, let the deepest owning root emit the file
			// so its Stamp.WorkspaceTarget matches multi-root Workspace.ReadFile.
			if owner := deepestMatchingRoot(style, roots, res.Path); owner != "" && !style.Equal(owner, curRoot) {
				return
			}
			key := normalizedPathKey(style, res.Path)
			if _, dup := seenPaths[key]; dup {
				return
			}
			seenPaths[key] = struct{}{}
			emittedFiles++
			emittedMatches += len(res.Matches)
			if emit != nil {
				emit(res)
			}
		})
		total.Files += emittedFiles
		total.Matches += emittedMatches
		total.Searched += sum.Searched
		total.Skipped += sum.Skipped
		if sum.Truncated {
			total.Truncated = true
		}
		if err != nil {
			total.Duration = time.Since(start)
			return total, err
		}
		if total.Truncated {
			break
		}
	}
	total.Duration = time.Since(start)
	return total, nil
}

func normalizedPathKey(style fsutil.PathStyle, path string) string {
	clean := style.Clean(path)
	if !style.IsPOSIX() && fsutil.EqualPath("a", "A") {
		return strings.ToLower(clean)
	}
	return clean
}

func deepestMatchingRoot(style fsutil.PathStyle, roots []SearchRoot, path string) string {
	best := ""
	for _, r := range roots {
		if withinRoot(style, r.Root, path) && len(r.Root) > len(best) {
			best = r.Root
		}
	}
	return best
}

type subIndex struct {
	name  string
	root  string
	index *Index
}

// MultiIndex is a concurrent-safe workspace file index spanning one or more
// root folders.
type MultiIndex struct {
	style fsutil.PathStyle
	subs  []subIndex

	mu     sync.RWMutex
	recent map[string]int
}

// NewMultiIndex creates a MultiIndex across roots using shared base options.
func NewMultiIndex(roots []SearchRoot, base IndexOptions) *MultiIndex {
	style := resolvePathStyle(base.PathStyle, base.Workspace)
	subs := make([]subIndex, 0, len(roots))
	for _, r := range roots {
		opts := base
		opts.Workspace = r.Workspace
		opts.GitTrust = r.GitTrust
		if r.GitTrust == nil {
			opts.Git = ""
			opts.GitBin = nil
		}
		name := r.Name
		if name == "" {
			name = style.Base(r.Root)
		}
		subs = append(subs, subIndex{
			name:  name,
			root:  r.Root,
			index: NewIndex(r.Root, opts),
		})
	}
	return &MultiIndex{
		style: style,
		subs:  subs,
	}
}

// Refresh rebuilds every root's file index.
func (m *MultiIndex) Refresh(ctx context.Context) error {
	var errs []error
	for _, sub := range m.subs {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := sub.index.Refresh(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// Apply forwards workspace change batches to the matching root indexes.
func (m *MultiIndex) Apply(changes []workspace.Change) {
	if len(changes) == 0 || len(m.subs) == 0 {
		return
	}
	if len(m.subs) == 1 {
		m.subs[0].index.Apply(changes)
		return
	}
	perSub := make([][]workspace.Change, len(m.subs))
	for _, ch := range changes {
		if ch.Op == workspace.Degraded {
			for i := range m.subs {
				perSub[i] = append(perSub[i], ch)
			}
			continue
		}
		matched := false
		for i, sub := range m.subs {
			if changeBelongsToRoot(m.style, sub.root, ch) {
				perSub[i] = append(perSub[i], ch)
				matched = true
			}
		}
		if !matched && ch.Op == workspace.Hint && ch.Path == "" {
			for i := range m.subs {
				perSub[i] = append(perSub[i], ch)
			}
		}
	}
	for i, batch := range perSub {
		if len(batch) > 0 {
			m.subs[i].index.Apply(batch)
		}
	}
}

func changeBelongsToRoot(style fsutil.PathStyle, root string, ch workspace.Change) bool {
	if ch.Path != "" && withinRoot(style, root, ch.Path) {
		return true
	}
	if ch.OldPath != "" && withinRoot(style, root, ch.OldPath) {
		return true
	}
	return false
}

func withinRoot(style fsutil.PathStyle, root, path string) bool {
	if rel, err := style.Rel(root, path); err == nil && (rel == "." || style.IsLocal(rel)) {
		return true
	}
	return false
}

// NeedsRefresh reports whether any root sub-index needs a full refresh.
func (m *MultiIndex) NeedsRefresh() bool {
	for _, sub := range m.subs {
		if sub.index.NeedsRefresh() {
			return true
		}
	}
	return false
}

// Truncated reports whether any root sub-index hit its file limit.
func (m *MultiIndex) Truncated() bool {
	for _, sub := range m.subs {
		if sub.index.Truncated() {
			return true
		}
	}
	return false
}

// Skipped reports how many directories the last refreshes left out because
// they could not be read, and the first of them, qualified by its root's
// name.
func (m *MultiIndex) Skipped() (count int, first string) {
	for _, sub := range m.subs {
		n, rel := sub.index.Skipped()
		if count == 0 && n > 0 {
			first = sub.name + "/" + rel
		}
		count += n
	}
	return count, first
}

// Len returns the total count of indexed files across all roots.
func (m *MultiIndex) Len() int {
	total := 0
	for _, sub := range m.subs {
		total += sub.index.Len()
	}
	return total
}

// SetRecent records recently opened display paths in most-recently-used order.
// For single-root, paths are root-relative; for multi-root, paths are
// "<folderName>/<rel>".
func (m *MultiIndex) SetRecent(paths []string) {
	if len(m.subs) == 1 {
		m.subs[0].index.SetRecent(paths)
	}
	recent := make(map[string]int, len(paths))
	for i, p := range paths {
		if _, present := recent[p]; !present {
			recent[p] = len(paths) - i
		}
	}
	m.mu.Lock()
	m.recent = recent
	m.mu.Unlock()
}

// Find ranks files matching pattern across all roots.
func (m *MultiIndex) Find(pattern string, limit int) []FileMatch {
	if len(m.subs) == 0 {
		return nil
	}
	if len(m.subs) == 1 {
		matches := m.subs[0].index.Find(pattern, limit)
		for i := range matches {
			matches[i].Root = m.subs[0].root
			matches[i].Rel = matches[i].Path
		}
		return matches
	}

	query := []rune(pattern)
	for i, r := range query {
		query[i] = foldRune(r)
	}
	positions := make([]int, len(query))

	m.mu.RLock()
	recent := m.recent
	m.mu.RUnlock()

	seenAbs := make(map[string]struct{})
	var matches []FileMatch
	for _, sub := range m.subs {
		prefix := sub.name + "/"
		sub.index.mu.RLock()
		for rel, baseStart := range sub.index.files {
			abs := m.style.Join(sub.root, m.style.FromSlash(rel))
			key := normalizedPathKey(m.style, abs)
			if _, dup := seenAbs[key]; dup {
				continue
			}
			seenAbs[key] = struct{}{}

			qualified := prefix + rel
			start := len(prefix) + baseStart
			score := recent[qualified]
			if len(query) > 0 {
				rank, ok := fuzzyFileScore(qualified, start, query, positions)
				if !ok {
					continue
				}
				score = rank + 8*min(score, maxRecentBonus/8)
			}
			matches = append(matches, FileMatch{
				Path:  qualified,
				Root:  sub.root,
				Rel:   rel,
				Score: score,
			})
		}
		sub.index.mu.RUnlock()
	}

	slices.SortFunc(matches, compareFileMatches)
	if limit > 0 && limit < len(matches) {
		matches = matches[:limit]
	}
	if len(query) > 0 {
		for i := range matches {
			match := &matches[i]
			start := 0
			if match.Score >= basenameScore {
				start = strings.LastIndexByte(match.Path, '/') + 1
			}
			fuzzyPositions(match.Path[start:], query, positions)
			match.Positions = slices.Clone(positions)
			for j := range match.Positions {
				match.Positions[j] += start
			}
		}
	}
	return matches
}
