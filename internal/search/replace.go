package search

import (
	"context"
	"errors"
	"fmt"

	"github.com/Licoy/huncrow/internal/document"
	"github.com/Licoy/huncrow/internal/workspace"
)

type ReplaceTarget struct {
	Path  string
	Stamp document.Stamp
}

type ReplaceSummary struct {
	Files, Replacements int
	Skipped             []Skipped
}

type Skipped struct {
	Path   string
	Reason error
}

// Replace applies q to the specified files and skips targets that changed on disk.
// It ignores q.Overlay. Callers should exclude unsaved files from targets and
// apply ReplaceText to their buffers.
func Replace(ctx context.Context, root string, q Query, repl string, targets []ReplaceTarget) (ReplaceSummary, error) {
	var summary ReplaceSummary
	if err := ctx.Err(); err != nil || q.Pattern == "" {
		return summary, err
	}
	m, err := newLineMatcher(q)
	if err != nil {
		return summary, err
	}
	load, err := loadOptions(q.MaxFileSize)
	if err != nil {
		return summary, err
	}
	if q.Remote != nil {
		targetRoot := root
		if q.Workspace != nil && q.Workspace.Root() != "" {
			targetRoot = q.Workspace.Root()
		} else if targetRoot != "" {
			targetRoot = resolvePathStyle(q.PathStyle, q.Workspace).Clean(targetRoot)
		}
		return q.Remote.Replace(ctx, targetRoot, q, repl, targets)
	}
	// Latin-1 marks invalid UTF-8 without a BOM so their original bytes
	// can be checked for conflicts before rejecting an unrecognized encoding.
	load.Fallback = document.Latin1
	ws, err := searchWorkspace(root, q.Workspace)
	if err != nil {
		return summary, err
	}
	plan := replacement{matcher: m, regex: q.Regex, text: repl, load: load}
	for _, target := range targets {
		if err := ctx.Err(); err != nil {
			return summary, err
		}
		n, err := plan.replaceFile(ctx, ws, target)
		if err != nil {
			if ctx.Err() != nil {
				return summary, ctx.Err()
			}
			summary.Skipped = append(summary.Skipped, Skipped{Path: target.Path, Reason: err})
			continue
		}
		if n > 0 {
			summary.Files++
			summary.Replacements += n
		}
	}
	return summary, ctx.Err()
}

// ReplaceText applies the same line-by-line replacement as Replace to LF text
// and returns the updated text and number of replacements. It uses only
// Pattern, Regex, CaseSensitive and WholeWord from q.
func ReplaceText(q Query, repl, text string) (string, int, error) {
	if q.Pattern == "" {
		return text, 0, nil
	}
	m, err := newLineMatcher(q)
	if err != nil {
		return text, 0, err
	}
	r := replacement{matcher: m, regex: q.Regex, text: repl}
	updated, n := r.apply(context.Background(), text)
	if n > 0 {
		// Apply the same text preparation as document.Save.
		updated = document.PrepareText(updated, document.SaveOptions{})
	}
	return updated, n, nil
}

type replacement struct {
	matcher lineMatcher
	regex   bool
	text    string
	load    document.LoadOptions
}

func (r replacement) replaceFile(ctx context.Context, ws *workspace.Workspace, target ReplaceTarget) (int, error) {
	file := document.File{Path: target.Path, Workspace: ws}
	doc, err := file.Load(r.load)
	if err != nil {
		return 0, conflictIfMissing(err)
	}
	if !sameStamp(doc.Stamp, target.Stamp) || target.Stamp.WorkspaceTarget != "" && doc.Stamp.WorkspaceTarget != target.Stamp.WorkspaceTarget {
		return 0, document.ErrConflict
	}
	if !searchable(doc) {
		return 0, document.ErrNotText
	}
	if doc.ReadOnly {
		return 0, document.ErrReadOnly
	}
	if doc.Lossy {
		return 0, document.ErrLossy
	}
	if doc.Encoding == document.Latin1 {
		return 0, fmt.Errorf("%w: cannot determine original file encoding", document.ErrUnsupported)
	}
	updated, n := r.apply(ctx, doc.Text)
	if err := ctx.Err(); err != nil || n == 0 {
		return 0, err
	}
	_, err = file.Save(updated, doc.Encoding, doc.EOL, doc.Stamp, document.SaveOptions{Context: ctx})

	if err != nil {
		return 0, conflictIfMissing(err)
	}
	return n, nil
}

func sameStamp(a, b document.Stamp) bool {
	return a.Size == b.Size && a.Sum == b.Sum && a.ModTime.Equal(b.ModTime)
}

func conflictIfMissing(err error) error {
	if missingEntry(err) || errors.Is(err, document.ErrNotText) {
		return errors.Join(document.ErrConflict, err)
	}
	return err
}

func (r replacement) apply(ctx context.Context, text string) (string, int) {
	var updated []byte
	previous, count := 0, 0
	for hit := range r.matcher.matches(ctx, text, r.regex) {
		if updated == nil {
			updated = make([]byte, 0, len(text))
		}
		updated = append(updated, text[previous:hit.offset+hit.indices[0]]...)
		if r.regex {
			updated = r.matcher.original.ExpandString(updated, r.text, hit.line, hit.indices)
		} else {
			updated = append(updated, r.text...)
		}
		previous = hit.offset + hit.indices[1]
		count++
	}
	if count == 0 {
		return text, 0
	}
	updated = append(updated, text[previous:]...)
	// Normalize CRLF introduced by replacement text.
	return document.PrepareText(string(updated), document.SaveOptions{}), count
}
