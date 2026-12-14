package app

import (
	"cmp"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/gitx"
)

type gitChangeRowKind uint8

const (
	changeRowFile gitChangeRowKind = iota
	changeRowDirectory
	changeRowRepo
	changeRowSection
	changeRowEmpty
)

// gitChangeItem pairs a changed file status with its owning repository.
type gitChangeItem struct {
	repo *repoState
	file gitx.FileStatus
}

// gitRepoFiles groups selected or target files belonging to one repository.
type gitRepoFiles struct {
	repo  *repoState
	files []gitx.FileStatus
}

type gitChangeRow struct {
	kind       gitChangeRowKind
	key        string
	path, name string
	depth      int
	repo       *repoState
	repoLabel  string
	branch     string
	section    int
	file       gitx.FileStatus
	files      []gitx.FileStatus
	items      []gitChangeItem
}

func (r gitChangeRow) directory() bool {
	return r.kind == changeRowDirectory || (r.kind == changeRowFile && r.files != nil)
}
func (r gitChangeRow) repoHeader() bool { return r.kind == changeRowRepo }
func (r gitChangeRow) isFile() bool     { return r.kind == changeRowFile && !r.directory() }
func (r gitChangeRow) rowKey() string {
	if r.key != "" {
		return r.key
	}
	return r.path
}

// gitChangeKey returns the unique key for a changed file in rs. When multi is
// false (single repository open), the key is rel so single-repo state and
// behavior remain identical.
func gitChangeKey(rs *repoState, rel string, multi bool) string {
	if !multi || rs == nil {
		return rel
	}
	return rs.key() + "\x00" + rel
}

// Both groups can contain the same directory. Its identity must include the
// section, while a file keeps its key as it moves from untracked to tracked.
func gitDirCollapseKey(section int, rs *repoState, dir string) string {
	owner := ""
	if rs != nil {
		owner = rs.key()
	}
	return "dir\x00" + strconv.Itoa(section) + "\x00" + owner + "\x00" + dir
}

// gitRepoGroupKey returns the collapse-state and list item key for a
// repository group header inside a changes section.
func gitRepoGroupKey(section int, rs *repoState) string {
	if rs == nil {
		return "repo\x00" + strconv.Itoa(section) + "\x00"
	}
	return "repo\x00" + strconv.Itoa(section) + "\x00" + rs.key()
}

func wrapChangeItems(rs *repoState, files []gitx.FileStatus) []gitChangeItem {
	if len(files) == 0 {
		return nil
	}
	items := make([]gitChangeItem, len(files))
	for i, f := range files {
		items[i] = gitChangeItem{repo: rs, file: f}
	}
	return items
}

func changeItemFiles(items []gitChangeItem) []gitx.FileStatus {
	if len(items) == 0 {
		return nil
	}
	files := make([]gitx.FileStatus, len(items))
	for i, it := range items {
		files[i] = it.file
	}
	return files
}

// groupChangesByRepo splits items by their owning repository, preserving repo
// order from order (then first-seen order) and sorting files within each repo
// by path.
func groupChangesByRepo(items []gitChangeItem, order []*repoState) []gitRepoFiles {
	if len(items) == 0 {
		return nil
	}
	byRepo := make(map[*repoState][]gitx.FileStatus)
	seen := make(map[*repoState]map[string]bool)
	var extraOrder []*repoState
	inOrder := make(map[*repoState]bool, len(order))
	for _, rs := range order {
		if rs != nil {
			inOrder[rs] = true
		}
	}
	for _, it := range items {
		if it.repo == nil {
			continue
		}
		m := seen[it.repo]
		if m == nil {
			m = make(map[string]bool)
			seen[it.repo] = m
			if !inOrder[it.repo] {
				extraOrder = append(extraOrder, it.repo)
			}
		}
		if m[it.file.Path] {
			continue
		}
		m[it.file.Path] = true
		byRepo[it.repo] = append(byRepo[it.repo], it.file)
	}
	var groups []gitRepoFiles
	appendGroup := func(rs *repoState) {
		files := byRepo[rs]
		if len(files) == 0 {
			return
		}
		slices.SortFunc(files, func(a, b gitx.FileStatus) int { return strings.Compare(a.Path, b.Path) })
		groups = append(groups, gitRepoFiles{repo: rs, files: files})
	}
	for _, rs := range order {
		appendGroup(rs)
	}
	for _, rs := range extraOrder {
		appendGroup(rs)
	}
	return groups
}

func repoSectionFiles(rs *repoState, section int) []gitx.FileStatus {
	if rs == nil {
		return nil
	}
	switch section {
	case 0:
		return rs.conflictFiles
	case 2:
		return rs.untrackedFiles
	default:
		return rs.trackedFiles
	}
}

type gitChangeDir struct {
	dirs  map[string]*gitChangeDir
	files []gitx.FileStatus
	all   []gitx.FileStatus
}

func gitChangeRows(files []gitx.FileStatus, tree bool, collapsed map[string]bool) []gitChangeRow {
	return buildRepoChangeRows(nil, 0, files, tree, 0, false, collapsed)
}

func buildRepoChangeRows(rs *repoState, section int, files []gitx.FileStatus, tree bool, baseDepth int, multi bool, collapsed map[string]bool) []gitChangeRow {
	files = slices.Clone(files)
	slices.SortFunc(files, func(a, b gitx.FileStatus) int { return strings.Compare(a.Path, b.Path) })
	var rows []gitChangeRow
	if !tree {
		for _, f := range files {
			rows = append(rows, gitChangeRow{
				kind:    changeRowFile,
				key:     gitChangeKey(rs, f.Path, multi),
				path:    f.Path,
				name:    path.Base(f.Path),
				depth:   baseDepth,
				repo:    rs,
				section: section,
				file:    f,
			})
		}
		return rows
	}
	root := &gitChangeDir{}
	for _, f := range files {
		dir := root
		if name := path.Dir(f.Path); name != "." {
			for component := range strings.SplitSeq(name, "/") {
				if dir.dirs == nil {
					dir.dirs = make(map[string]*gitChangeDir)
				}
				if dir.dirs[component] == nil {
					dir.dirs[component] = &gitChangeDir{}
				}
				dir = dir.dirs[component]
				dir.all = append(dir.all, f)
			}
		}
		dir.files = append(dir.files, f)
	}
	return appendGitChangeRows(rows, rs, section, root, "", baseDepth, multi, collapsed)
}

func appendGitChangeRows(rows []gitChangeRow, rs *repoState, section int, node *gitChangeDir, parent string, depth int, multi bool, collapsed map[string]bool) []gitChangeRow {
	names := make([]string, 0, len(node.dirs))
	for name := range node.dirs {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		dir := node.dirs[name]
		for len(dir.files) == 0 && len(dir.dirs) == 1 {
			for next, child := range dir.dirs {
				name, dir = name+"/"+next, child
			}
		}
		rel := path.Join(parent, name)
		key := gitDirCollapseKey(section, rs, rel)
		rows = append(rows, gitChangeRow{
			kind:    changeRowDirectory,
			key:     key,
			path:    rel,
			name:    name,
			depth:   depth,
			repo:    rs,
			section: section,
			files:   dir.all,
			items:   wrapChangeItems(rs, dir.all),
		})
		if !collapsed[key] {
			rows = appendGitChangeRows(rows, rs, section, dir, rel, depth+1, multi, collapsed)
		}
	}
	for _, f := range node.files {
		rows = append(rows, gitChangeRow{
			kind:    changeRowFile,
			key:     gitChangeKey(rs, f.Path, multi),
			path:    f.Path,
			name:    path.Base(f.Path),
			depth:   depth,
			repo:    rs,
			section: section,
			file:    f,
		})
	}
	return rows
}

type gitMergedChangeDir struct {
	dirs  map[string]*gitMergedChangeDir
	items []gitChangeItem
	all   []gitChangeItem
}

// gitMergedChangeRows builds the rows for one changes section across repos.
// When only 1 repository is open, rows match single-repo behavior identically.
// When 2 or more repositories are open, rows are either grouped under
// collapsible repository headers (groupByRepo == true) or merged flat with
// dimmed repository names, in both cases optionally structured as a directory
// tree (tree == true).
func gitMergedChangeRows(repos []*repoState, section int, groupByRepo, tree bool, collapsed map[string]bool) []gitChangeRow {
	if len(repos) == 0 {
		return nil
	}
	if len(repos) == 1 {
		rs := repos[0]
		return buildRepoChangeRows(rs, section, repoSectionFiles(rs, section), tree, 0, false, collapsed)
	}
	if groupByRepo {
		var rows []gitChangeRow
		for _, rs := range repos {
			files := repoSectionFiles(rs, section)
			if len(files) == 0 {
				continue
			}
			sorted := slices.Clone(files)
			slices.SortFunc(sorted, func(a, b gitx.FileStatus) int { return strings.Compare(a.Path, b.Path) })
			groupKey := gitRepoGroupKey(section, rs)
			rows = append(rows, gitChangeRow{
				kind:    changeRowRepo,
				key:     groupKey,
				path:    rs.target.Rel,
				name:    rs.displayName(),
				depth:   0,
				repo:    rs,
				branch:  branchDisplayLabel(rs.status),
				section: section,
				files:   sorted,
				items:   wrapChangeItems(rs, sorted),
			})
			if !collapsed[groupKey] {
				rows = append(rows, buildRepoChangeRows(rs, section, sorted, tree, 1, true, collapsed)...)
			}
		}
		return rows
	}
	type orderedItem struct {
		item     gitChangeItem
		repoIdx  int
		repoKey  string
		repoName string
	}
	var all []orderedItem
	for idx, rs := range repos {
		repoKey := rs.key()
		repoName := rs.displayName()
		for _, f := range repoSectionFiles(rs, section) {
			all = append(all, orderedItem{
				item:     gitChangeItem{repo: rs, file: f},
				repoIdx:  idx,
				repoKey:  repoKey,
				repoName: repoName,
			})
		}
	}
	slices.SortFunc(all, func(a, b orderedItem) int {
		if c := strings.Compare(a.item.file.Path, b.item.file.Path); c != 0 {
			return c
		}
		if c := cmp.Compare(a.repoIdx, b.repoIdx); c != 0 {
			return c
		}
		return strings.Compare(a.repoKey, b.repoKey)
	})
	if !tree {
		rows := make([]gitChangeRow, 0, len(all))
		for _, it := range all {
			rows = append(rows, gitChangeRow{
				kind:      changeRowFile,
				key:       gitChangeKey(it.item.repo, it.item.file.Path, true),
				path:      it.item.file.Path,
				name:      path.Base(it.item.file.Path),
				depth:     0,
				repo:      it.item.repo,
				repoLabel: it.repoName,
				section:   section,
				file:      it.item.file,
			})
		}
		return rows
	}
	root := &gitMergedChangeDir{}
	for _, it := range all {
		dir := root
		if name := path.Dir(it.item.file.Path); name != "." {
			for component := range strings.SplitSeq(name, "/") {
				if dir.dirs == nil {
					dir.dirs = make(map[string]*gitMergedChangeDir)
				}
				if dir.dirs[component] == nil {
					dir.dirs[component] = &gitMergedChangeDir{}
				}
				dir = dir.dirs[component]
				dir.all = append(dir.all, it.item)
			}
		}
		dir.items = append(dir.items, it.item)
	}
	return appendMergedChangeRows(nil, section, root, "", 0, collapsed)
}

func appendMergedChangeRows(rows []gitChangeRow, section int, node *gitMergedChangeDir, parent string, depth int, collapsed map[string]bool) []gitChangeRow {
	names := make([]string, 0, len(node.dirs))
	for name := range node.dirs {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		dir := node.dirs[name]
		for len(dir.items) == 0 && len(dir.dirs) == 1 {
			for next, child := range dir.dirs {
				name, dir = name+"/"+next, child
			}
		}
		rel := path.Join(parent, name)
		key := gitDirCollapseKey(section, nil, rel)
		var owner *repoState
		if len(dir.all) > 0 {
			owner = dir.all[0].repo
			for _, it := range dir.all[1:] {
				if it.repo != owner {
					owner = nil
					break
				}
			}
		}
		rows = append(rows, gitChangeRow{
			kind:    changeRowDirectory,
			key:     key,
			path:    rel,
			name:    name,
			depth:   depth,
			repo:    owner,
			section: section,
			files:   changeItemFiles(dir.all),
			items:   dir.all,
		})
		if !collapsed[key] {
			rows = appendMergedChangeRows(rows, section, dir, rel, depth+1, collapsed)
		}
	}
	for _, it := range node.items {
		rows = append(rows, gitChangeRow{
			kind:      changeRowFile,
			key:       gitChangeKey(it.repo, it.file.Path, true),
			path:      it.file.Path,
			name:      path.Base(it.file.Path),
			depth:     depth,
			repo:      it.repo,
			repoLabel: it.repo.displayName(),
			section:   section,
			file:      it.file,
		})
	}
	return rows
}

func gitDirectoryCheck(files []gitx.FileStatus) ui.CheckState {
	state := checkOf(files[0])
	for _, f := range files[1:] {
		if checkOf(f) != state {
			return ui.CheckMixed
		}
	}
	return state
}

type gitChangeSelection struct {
	paths          map[string]bool
	anchor, cursor string
}

func (s *gitChangeSelection) choose(paths []string, i int, toggle, extend bool) {
	previous := s.cursor
	s.cursor = paths[i]
	if extend {
		anchor := slices.Index(paths, s.anchor)
		if anchor < 0 {
			anchor = slices.Index(paths, previous)
			if anchor < 0 {
				anchor = i
			}
			s.anchor = paths[anchor]
		}
		s.replace(paths[min(i, anchor) : max(i, anchor)+1])
		return
	}
	s.anchor = s.cursor
	if !toggle {
		s.replace(paths[i : i+1])
		return
	}
	if s.paths == nil {
		s.paths = make(map[string]bool)
	}
	if s.paths[s.cursor] {
		delete(s.paths, s.cursor)
	} else {
		s.paths[s.cursor] = true
	}
}

func (s *gitChangeSelection) replace(paths []string) {
	s.paths = make(map[string]bool, len(paths))
	for _, p := range paths {
		s.paths[p] = true
	}
}

func (s *gitChangeSelection) retain(files map[string]gitx.FileStatus) {
	for p := range s.paths {
		if _, ok := files[p]; !ok {
			delete(s.paths, p)
		}
	}
	if _, ok := files[s.anchor]; !ok {
		s.anchor = ""
	}
	if _, ok := files[s.cursor]; !ok {
		s.cursor = ""
	}
}

func (s *gitChangeSelection) retainKeys(valid map[string]bool) {
	for k := range s.paths {
		if !valid[k] {
			delete(s.paths, k)
		}
	}
	if !valid[s.anchor] {
		s.anchor = ""
	}
	if !valid[s.cursor] {
		s.cursor = ""
	}
}

// migrateChangeSelectionKeys translates selection keys when the changes view
// switches between single-repo bare paths and multi-repo composite keys.
func (s *gitChangeSelection) migrateKeys(rs *repoState, toMulti bool) {
	if rs == nil {
		return
	}
	prefix := rs.key() + "\x00"
	if prefix == "\x00" {
		return
	}
	convert := func(k string) string {
		if k == "" {
			return ""
		}
		if toMulti {
			if strings.ContainsRune(k, '\x00') {
				return k
			}
			return prefix + k
		}
		if rest, ok := strings.CutPrefix(k, prefix); ok {
			return rest
		}
		return k
	}
	if len(s.paths) > 0 {
		next := make(map[string]bool, len(s.paths))
		for k := range s.paths {
			next[convert(k)] = true
		}
		s.paths = next
	}
	s.anchor = convert(s.anchor)
	s.cursor = convert(s.cursor)
}

type gitChangeCapabilities struct {
	stage, unstage, diff, open, rollback, reveal, ignore, extension, delete bool
}

func gitCapabilities(files []gitx.FileStatus) gitChangeCapabilities {
	var cap gitChangeCapabilities
	for _, f := range files {
		untracked := f.Index == '?'
		cap.stage = cap.stage || !f.Conflict && checkOf(f) != ui.CheckOn
		cap.unstage = cap.unstage || !f.Conflict && !untracked && f.Index != '.'
		cap.diff = cap.diff || !f.Submodule
		cap.open = cap.open || (!f.Submodule && (f.Conflict || gitChangeHasWorktree(f)))
		cap.rollback = cap.rollback || !f.Conflict
		cap.reveal = cap.reveal || gitChangeHasWorktree(f)
		cap.ignore = cap.ignore || untracked
		cap.extension = cap.extension || untracked && path.Ext(f.Path) != "" && path.Ext(f.Path) != "."
		cap.delete = cap.delete || untracked
	}
	return cap
}

func gitChangeHasWorktree(f gitx.FileStatus) bool {
	return f.Worktree != 'D' && (f.Index != 'D' || f.Worktree != '.')
}
