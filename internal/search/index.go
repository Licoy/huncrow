package search

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/workspace"
)

const defaultMaxFiles = 200_000

var errIndexFull = errors.New("search: file index is full")

type IndexOptions struct {
	Workspace      *workspace.Workspace
	PathStyle      fsutil.PathStyle // Optional lexical path style; zero falls back to Workspace.Style() or LocalStyle().
	Remote         RemoteBackend    // Optional remote backend; bypasses local os.OpenRoot when set.
	Exclude        []string
	UseIgnoreFiles bool
	Git            string
	GitBin         *gitx.Git
	GitTrust       *gitx.WorkspaceIdentity
	WorkspaceOnly  bool // Read ignore rules only inside the workspace.
	Env            []string
	MaxFiles       int // Zero uses 200,000 files.
	// Svn, when set, is the Subversion client that reads the svn:ignore and
	// svn:global-ignores rules of the working copy a local root is in, so
	// the index leaves out what they ignore. The rules are read again on
	// each Refresh.
	Svn string
}

type FileMatch struct {
	Path      string // Slash-separated path relative to the root (or folder-qualified in multi-root).
	Root      string // Optional absolute root path set by MultiIndex.
	Rel       string // Optional slash-separated path relative to Root set by MultiIndex.
	Score     int
	Positions []int // Byte offsets of matched characters in Path.
}

// Index is a concurrent-safe workspace file index.
type Index struct {
	root       string
	style      fsutil.PathStyle
	remote     RemoteBackend
	remoteOpts IndexOptions
	list       listOptions
	max        int
	initErr    error

	write    sync.Mutex // Serializes a refresh with workspace change batches.
	resolved string

	mu        sync.RWMutex
	files     map[string]int // Path to the byte offset of its basename.
	recent    map[string]int // Newest path has the largest rank.
	dirty     bool
	truncated bool
	skipped   skippedDirs
}

// skippedDirs counts the directories a listing left out because they
// could not be read, and keeps the first.
type skippedDirs struct {
	count int
	first string
}

func (s *skippedDirs) add(rel string) {
	if s.count == 0 {
		s.first = rel
	}
	s.count++
}

func NewIndex(root string, o IndexOptions) *Index {
	style := resolvePathStyle(o.PathStyle, o.Workspace)
	var absolute string
	var rootErr error
	if o.Remote != nil || (o.Workspace != nil && o.Workspace.IsRemote()) || style.IsPOSIX() {
		if root == "" && o.Workspace != nil {
			root = o.Workspace.Root()
		}
		if root == "" || !style.IsAbs(root) {
			rootErr = fmt.Errorf("search: remote index root %q must be absolute", root)
		} else {
			absolute = style.Clean(root)
		}
	} else {
		absolute, rootErr = filepath.Abs(root)
	}
	exclude, globErr := compileGlobs(o.Exclude)
	maxFiles := o.MaxFiles
	var limitErr error
	if maxFiles < 0 {
		limitErr = fmt.Errorf("search: negative file index limit %d", maxFiles)
	}
	if maxFiles == 0 {
		maxFiles = defaultMaxFiles
	}
	optsCopy := o
	optsCopy.PathStyle = style
	optsCopy.Exclude = slices.Clone(o.Exclude)
	optsCopy.Env = slices.Clone(o.Env)
	optsCopy.MaxFiles = maxFiles
	return &Index{
		root:       absolute,
		style:      style,
		remote:     o.Remote,
		remoteOpts: optsCopy,
		max:        maxFiles,
		initErr:    errors.Join(rootErr, globErr, limitErr),
		list:       listOptions{exclude: exclude, useIgnoreFiles: o.UseIgnoreFiles, git: o.Git, gitBin: o.GitBin, trust: o.GitTrust, workspaceOnly: o.WorkspaceOnly, workspace: o.Workspace, env: slices.Clone(o.Env), svn: o.Svn},
		files:      make(map[string]int),
		dirty:      true,
	}
}

// Refresh rebuilds the file index, keeping the previous snapshot on failure.
func (ix *Index) Refresh(ctx context.Context) error {
	ix.write.Lock()
	defer ix.write.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if ix.initErr != nil {
		return ix.initErr
	}
	if ix.remote != nil {
		paths, truncated, err := ix.remote.IndexSnapshot(ctx, ix.root, ix.remoteOpts)
		if err != nil {
			return err
		}
		files := make(map[string]int, min(len(paths), ix.max))
		for _, rel := range paths {
			if !validListedPathForStyle(rel, ix.style) || ix.list.exclude.matchesPath(rel, false) {
				continue
			}
			if err := addIndexedFile(files, rel, ix.max); errors.Is(err, errIndexFull) {
				truncated = true
				break
			}
		}
		ix.mu.Lock()
		defer ix.mu.Unlock()
		if err := ctx.Err(); err != nil {
			return err
		}
		ix.resolved = ix.root
		ix.files, ix.dirty, ix.truncated, ix.skipped = files, false, truncated, skippedDirs{}
		return nil
	}
	ws, err := searchWorkspace(ix.root, ix.list.workspace)
	if err != nil {
		return err
	}
	root := ws.Root()
	opts := ix.list
	opts.workspace = ws
	var skipped skippedDirs
	opts.skip = skipped.add
	opts.readSvnIgnore(ctx, root)
	files := make(map[string]int)
	err = listFiles(ctx, root, opts, func(rel string) error {
		return addIndexedFile(files, rel, ix.max)
	})
	truncated := errors.Is(err, errIndexFull)
	if err != nil && !truncated {
		return err
	}

	ix.mu.Lock()
	defer ix.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	ix.resolved = root
	ix.files, ix.dirty, ix.truncated, ix.skipped = files, false, truncated, skipped
	ix.list.svnIgnore = opts.svnIgnore // Workspace changes apply the same rules.
	return nil
}

func addIndexedFile(files map[string]int, rel string, limit int) error {
	if len(files) == limit {
		if _, found := files[rel]; !found {
			return errIndexFull
		}
	}
	files[rel] = strings.LastIndexByte(rel, '/') + 1
	return nil
}

func (ix *Index) NeedsRefresh() bool {
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	return ix.dirty
}

func (ix *Index) Truncated() bool {
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	return ix.truncated
}

// Skipped reports how many directories the last refresh left out because
// they could not be read, and the first of them, relative to the root.
func (ix *Index) Skipped() (count int, first string) {
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	return ix.skipped.count, ix.skipped.first
}

func (ix *Index) Len() int {
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	return len(ix.files)
}

// SetRecent records existing or future file paths in most-recently-used order.
func (ix *Index) SetRecent(paths []string) {
	recent := make(map[string]int, len(paths))
	for i, name := range paths {
		if _, present := recent[name]; !present {
			recent[name] = len(paths) - i
		}
	}
	ix.mu.Lock()
	defer ix.mu.Unlock()
	ix.recent = recent
}
