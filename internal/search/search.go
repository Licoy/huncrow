// Package search searches and replaces workspace text and indexes workspace files.
package search

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Licoy/huncrow/internal/document"
	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/workspace"
)

const (
	defaultMaxResults  = 20_000
	defaultMaxFileSize = 20 << 20
	maxPreviewBytes    = 250
)

type Query struct {
	Workspace                       *workspace.Workspace // Optional open workspace identity.
	PathStyle                       fsutil.PathStyle     // Optional lexical path style; zero falls back to Workspace.Style() or LocalStyle().
	Remote                          RemoteBackend        // Optional remote search backend; bypasses local filesystem walking when set.
	Pattern                         string
	Regex, CaseSensitive, WholeWord bool
	Include, Exclude                []string
	UseIgnoreFiles                  bool
	MaxResults                      int   // Zero uses 20,000 matches.
	MaxFileSize                     int64 // Zero uses 20 MiB.
	Git                             string
	GitBin                          *gitx.Git
	GitTrust                        *gitx.WorkspaceIdentity
	WorkspaceOnly                   bool // Read ignore rules only inside the workspace.
	Env                             []string
	// Svn, when set, is the Subversion client that reads the svn:ignore and
	// svn:global-ignores rules of the working copy a local root is in, so
	// the search leaves out what they ignore.
	Svn string
	// Overlay maps absolute paths to LF-normalized editor text. Run uses it only
	// for files admitted by traversal and filters. Overlay contents are always
	// treated as text and MaxFileSize limits their byte length. FileResult.Stamp
	// still describes the disk file, or is zero if it has disappeared since listing.
	// Do not mutate the map during Run.
	Overlay map[string]string
}

// Match uses zero-based lines and byte offsets in decoded UTF-8 text.
type Match struct {
	Line       int
	Col, Len   int
	Preview    string
	PreviewCol int
}

type FileResult struct {
	Path    string // Absolute path.
	Matches []Match
	Stamp   document.Stamp
}

type Summary struct {
	Files, Matches, Searched int // Searched counts files scanned as text.
	Skipped                  int // Skipped counts directories and files left out because they could not be read.
	Truncated                bool
	Duration                 time.Duration
}

type searchOptions struct {
	matcher   lineMatcher
	mayMatch  func([]byte) bool
	include   globs
	filter    bool
	list      listOptions
	load      document.LoadOptions
	limit     int
	overlay   overlayIndex
	workspace *workspace.Workspace
}

// Run emits each matching file serially and stops at the match limit or cancellation.
func Run(ctx context.Context, root string, q Query, emit func(FileResult)) (Summary, error) {
	if err := ctx.Err(); err != nil || q.Pattern == "" {
		return Summary{}, err
	}
	start := time.Now()
	o, err := searchConfig(q)
	if err != nil {
		return Summary{}, err
	}
	if q.Remote != nil {
		targetRoot := root
		if q.Workspace != nil && q.Workspace.Root() != "" {
			targetRoot = q.Workspace.Root()
		} else if targetRoot != "" {
			targetRoot = resolvePathStyle(q.PathStyle, q.Workspace).Clean(targetRoot)
		}
		summary, err := q.Remote.Run(ctx, targetRoot, q, emit)
		if summary.Duration == 0 {
			summary.Duration = time.Since(start)
		}
		return summary, err
	}
	o.workspace, err = searchWorkspace(root, q.Workspace)
	if err != nil {
		return Summary{}, err
	}
	o.list.workspace = o.workspace
	summary, err := runSearch(ctx, o.workspace.Root(), o, emit)
	summary.Duration = time.Since(start)
	return summary, err
}

func searchWorkspace(root string, ws *workspace.Workspace) (*workspace.Workspace, error) {
	if ws != nil {
		return ws, nil
	}
	return workspace.Open(root, workspace.Options{})
}

func resolveRoot(root string) (string, error) {
	absolute, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(absolute)
}

func searchConfig(q Query) (searchOptions, error) {
	m, err := newLineMatcher(q)
	if err != nil {
		return searchOptions{}, err
	}
	include, err := compileGlobs(q.Include)
	if err != nil {
		return searchOptions{}, fmt.Errorf("search include: %w", err)
	}
	exclude, err := compileGlobs(q.Exclude)
	if err != nil {
		return searchOptions{}, fmt.Errorf("search exclude: %w", err)
	}
	load, err := loadOptions(q.MaxFileSize)
	if err != nil {
		return searchOptions{}, err
	}
	limit := q.MaxResults
	if limit < 0 {
		return searchOptions{}, fmt.Errorf("search: negative result limit %d", limit)
	}
	if limit == 0 {
		limit = defaultMaxResults
	}
	style := resolvePathStyle(q.PathStyle, q.Workspace)
	probe, lineProbe := utf8Candidate(m.original)
	m.mayMatchLine = lineProbe
	return searchOptions{
		matcher: m, mayMatch: probe, include: include, filter: len(q.Include) > 0,
		list: listOptions{exclude: exclude, useIgnoreFiles: q.UseIgnoreFiles, git: q.Git, gitBin: q.GitBin, trust: q.GitTrust, workspaceOnly: q.WorkspaceOnly, env: q.Env, svn: q.Svn},
		load: load, limit: limit, overlay: newOverlayIndex(q.Overlay, style),
	}, nil
}

func loadOptions(maxSize int64) (document.LoadOptions, error) {
	if maxSize < 0 {
		return document.LoadOptions{}, fmt.Errorf("search: negative file size limit %d", maxSize)
	}
	if maxSize == 0 {
		maxSize = defaultMaxFileSize
	}
	return document.LoadOptions{MaxSize: maxSize, TextOnly: true}, nil
}

type fileScan struct {
	result  FileResult
	err     error
	skipped bool // The file could not be read.
}

func runSearch(ctx context.Context, root string, o searchOptions, emit func(FileResult)) (Summary, error) {
	work, stop := context.WithCancel(ctx)
	defer stop()
	paths, results := make(chan string), make(chan fileScan)
	listErr := make(chan error, 1)
	var skippedDirs int
	list := o.list
	list.skip = func(string) { skippedDirs++ }
	list.readSvnIgnore(work, root)
	var group sync.WaitGroup
	group.Go(func() {
		defer close(paths)
		listErr <- listFiles(work, root, list, func(rel string) error {
			if o.filter && !o.include.matchesPath(rel, false) {
				return nil
			}
			select {
			case paths <- filepath.Join(root, filepath.FromSlash(rel)):
				return nil
			case <-work.Done():
				return work.Err()
			}
		})
	})
	for range min(runtime.NumCPU(), 8) {
		group.Go(func() { searchWorker(work, o, paths, results) })
	}
	go func() {
		group.Wait()
		close(results)
	}()

	summary, err := collectResults(ctx, results, o.limit, emit)
	stop()
	for range results {
		// Join all workers before returning, including after the match limit.
	}
	summary.Skipped += skippedDirs
	if ctx.Err() != nil {
		return summary, ctx.Err()
	}
	if err == nil && !summary.Truncated {
		err = <-listErr
	}
	return summary, err
}

func collectResults(ctx context.Context, results <-chan fileScan, limit int, emit func(FileResult)) (Summary, error) {
	var summary Summary
	for {
		select {
		case <-ctx.Done():
			return summary, ctx.Err()
		case scan, ok := <-results:
			if !ok || scan.err != nil {
				return summary, scan.err
			}
			if err := ctx.Err(); err != nil {
				return summary, err
			}
			if scan.skipped {
				summary.Skipped++
				continue
			}
			summary.Searched++
			if len(scan.result.Matches) == 0 {
				continue
			}
			remaining := min(limit-summary.Matches, len(scan.result.Matches))
			scan.result.Matches = scan.result.Matches[:remaining:remaining]
			summary.Files++
			summary.Matches += remaining
			if emit != nil {
				emit(scan.result)
			}
			if summary.Matches == limit {
				summary.Truncated = true
				return summary, nil
			}
		}
	}
}

func searchWorker(ctx context.Context, o searchOptions, paths <-chan string, results chan<- fileScan) {
	for path := range paths {
		if ctx.Err() != nil {
			return
		}
		result, err := searchFile(ctx, path, o)
		skipped := errors.Is(err, fs.ErrPermission)
		if skipped {
			err = nil
		} else if err == nil && result.Path == "" {
			continue
		}
		select {
		case results <- fileScan{result: result, err: err, skipped: skipped}:
		case <-ctx.Done():
			return
		}
	}
}

func searchFile(ctx context.Context, path string, o searchOptions) (FileResult, error) {
	text, result, err := o.fileText(ctx, path)
	if err != nil {
		return FileResult{}, fmt.Errorf("search: read %q: %w", path, err)
	}
	if result.Path == "" {
		return FileResult{}, nil
	}
	o.matchText(ctx, text, &result)
	return result, ctx.Err()
}

func (o searchOptions) matchText(ctx context.Context, text string, result *FileResult) {
	if text == "" && o.mayMatch != nil {
		return // A required literal cannot match empty or filtered text.
	}
	for hit := range o.matcher.matches(ctx, text, false) {
		col, end := hit.indices[0], hit.indices[1]
		preview, previewCol := matchPreview(hit.line, col, end)
		result.Matches = append(result.Matches, Match{Line: hit.number, Col: col, Len: end - col, Preview: preview, PreviewCol: previewCol})
		if len(result.Matches) == o.limit {
			break
		}
	}
}

func (o searchOptions) fileText(ctx context.Context, path string) (string, FileResult, error) {
	file := document.File{Path: path, Workspace: o.workspace}
	if text, ok := o.overlay.text(path); ok {
		if int64(len(text)) > o.load.MaxSize {
			return "", FileResult{}, nil
		}
		stamp, err := file.Stat()
		if missingEntry(err) {
			return text, FileResult{Path: path}, nil
		}
		if errors.Is(err, workspace.ErrOutsideWorkspace) {
			return "", FileResult{}, nil
		}
		if err != nil {
			return "", FileResult{}, err
		}
		return text, FileResult{Path: path, Stamp: stamp}, nil
	}
	load := o.load
	load.Context = ctx
	doc, err := file.ScanText(load, o.mayMatch)
	if missingEntry(err) || errors.Is(err, document.ErrNotText) || errors.Is(err, workspace.ErrOutsideWorkspace) {
		return "", FileResult{}, nil // The entry can disappear or change during enumeration.
	}
	if err != nil {
		return "", FileResult{}, err
	}
	if !searchable(doc) {
		return "", FileResult{}, nil
	}
	return doc.Text, FileResult{Path: path, Stamp: doc.Stamp}, nil
}

func searchable(doc *document.Doc) bool {
	return doc.Kind == document.Text
}

func matchPreview(line string, col, end int) (string, int) {
	if len(line) <= maxPreviewBytes {
		return strings.Clone(line), col
	}
	before := (maxPreviewBytes - min(end-col, maxPreviewBytes)) / 2
	start := min(max(0, col-before), len(line)-maxPreviewBytes)
	for !utf8.RuneStart(line[start]) {
		start++
	}
	stop := min(start+maxPreviewBytes, len(line))
	for stop < len(line) && !utf8.RuneStart(line[stop]) {
		stop--
	}
	return strings.Clone(line[start:stop]), col - start
}
