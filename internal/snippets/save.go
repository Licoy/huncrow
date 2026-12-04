package snippets

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"unicode/utf8"
)

var (
	// ErrNameExists means the destination already contains the requested name.
	ErrNameExists = errors.New("snippet name already exists")
	// ErrConflict means a snippet or file changed since it was read.
	ErrConflict = errors.New("snippet changed on disk")
	// ErrNoProject means a project snippet was requested without a workspace.
	ErrNoProject = errors.New("no workspace for project snippet")
	// ErrReadOnly means the operation would modify a built-in snippet.
	ErrReadOnly = errors.New("built-in snippets are read-only")
)

const defaultSnippetFile = "default.code-snippets"

// ponytail: one process-wide lock covers both files in a move. Consider
// ordered directory locks if concurrent writes become a throughput concern.
var snippetWrites = make(chan struct{}, 1)

func lockSnippetWrites(ctx context.Context) (func(), error) {
	select {
	case snippetWrites <- struct{}{}:
		unlock := func() { <-snippetWrites }
		if err := ctx.Err(); err != nil {
			unlock()
			return nil, err
		}
		return unlock, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Save persists next, using prev to locate and compare the original snippet
// when editing. Pass nil prev to create a snippet, including built-in copies.
func Save(ctx context.Context, d Dirs, prev *Snippet, next Snippet) (Snippet, error) {
	if next.Level == LevelBuiltin || prev != nil && prev.Level == LevelBuiltin {
		return Snippet{}, ErrReadOnly
	}
	unlock, err := lockSnippetWrites(ctx)
	if err != nil {
		return Snippet{}, err
	}
	defer unlock()

	next, err = prepareSnippet(d, next)
	if err != nil {
		return Snippet{}, err
	}
	change := snippetChange{next: next}
	if prev != nil {
		file, index, err := openPreviousSnippet(ctx, d, *prev)
		if err != nil {
			return Snippet{}, err
		}
		defer file.close()
		change.source, change.index = file, index
		if next.Level == prev.Level && (snippetExtension(file.path) == ".code-snippets" || slices.Equal(next.Languages, prev.Languages)) {
			change.next.File = file.path
		}
		if change.next.File == file.path && next.Name == prev.Name && sameSnippetFields(*prev, next) {
			return change.next, ctx.Err()
		}
	}
	if err := change.save(ctx, d); err != nil {
		return Snippet{}, fmt.Errorf("save snippet %q in %q: %w", next.Name, change.next.File, err)
	}
	return change.next, nil
}

// Delete removes s only if the snippet in its source file still matches s.
func Delete(ctx context.Context, d Dirs, s Snippet) error {
	if s.Level == LevelBuiltin {
		return ErrReadOnly
	}
	unlock, err := lockSnippetWrites(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	file, index, err := openPreviousSnippet(ctx, d, s)
	if err != nil {
		return err
	}
	defer file.close()
	data := file.doc.remove(index)
	if _, err := parseDocument(data); err != nil {
		return fmt.Errorf("edit %q: %w", file.path, err)
	}
	if _, err := file.write(ctx, data, nil); err != nil {
		return fmt.Errorf("delete snippet %q from %q: %w", s.Name, file.path, err)
	}
	return nil
}

func prepareSnippet(d Dirs, next Snippet) (Snippet, error) {
	dir, err := snippetDirectory(d, next.Level)
	if err != nil {
		return Snippet{}, err
	}
	if len(next.Prefixes) == 0 {
		return Snippet{}, fmt.Errorf("snippet needs at least one prefix: %w", fs.ErrInvalid)
	}
	if !utf8.ValidString(next.Name) || !utf8.ValidString(next.Body) || !utf8.ValidString(next.Description) ||
		slices.ContainsFunc(next.Prefixes, invalidUTF8) || slices.ContainsFunc(next.Languages, invalidUTF8) {
		return Snippet{}, fmt.Errorf("snippet fields must be UTF-8: %w", fs.ErrInvalid)
	}
	next.Languages = splitScope(strings.Join(next.Languages, ","))
	next.Prefixes = slices.Clone(next.Prefixes)
	next.File = d.levelStyle(next.Level).Join(dir, defaultSnippetFile)
	return next, nil
}

func invalidUTF8(value string) bool { return !utf8.ValidString(value) }

func sameSnippetFields(a, b Snippet) bool {
	return slices.Equal(a.Prefixes, b.Prefixes) && a.Body == b.Body && a.Description == b.Description && slices.Equal(a.Languages, b.Languages)
}

func openPreviousSnippet(ctx context.Context, d Dirs, s Snippet) (snippetFile, int, error) {
	dir, err := snippetDirectory(d, s.Level)
	if err != nil {
		return snippetFile{}, -1, err
	}
	style := d.levelStyle(s.Level)
	path := style.Clean(s.File)
	name := style.Base(path)
	if !style.IsAbs(path) || style.Dir(path) != dir || snippetExtension(name) == "" || !style.IsLocal(name) {
		return snippetFile{}, -1, &fs.PathError{Op: "locate snippet in its level directory", Path: s.File, Err: fs.ErrInvalid}
	}
	file, err := openSnippetFileCtx(ctx, d, s.Level, path)
	if err != nil {
		if errors.Is(err, errInvalidSnippetDocument) {
			err = fmt.Errorf("%w: %w", ErrConflict, err)
		}
		return snippetFile{}, -1, fmt.Errorf("open snippets %q: %w", path, err)
	}
	index, err := file.previous(s)
	if err != nil {
		return snippetFile{}, -1, errors.Join(err, file.close())
	}
	return file, index, nil
}

type snippetChange struct {
	next   Snippet
	source snippetFile
	index  int
}

func (c snippetChange) save(ctx context.Context, d Dirs) error {
	if c.source.path == c.next.File {
		data, err := c.source.doc.update(c.index, c.next)
		if err != nil {
			return err
		}
		if _, err := parseDocument(data); err != nil {
			return err
		}
		_, err = c.source.write(ctx, data, nil)
		return err
	}
	target, err := openSnippetFileCtx(ctx, d, c.next.Level, c.next.File)
	if err != nil {
		return err
	}
	defer func() { target.close() }()
	data, err := target.doc.append(c.next)
	if err != nil {
		return err
	}
	if _, err := parseDocument(data); err != nil {
		return err
	}
	var removed []byte
	if c.source.hasBacking() {
		removed = c.source.doc.remove(c.index)
		if _, err := parseDocument(removed); err != nil {
			return fmt.Errorf("edit %q: %w", c.source.path, err)
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if target.ws == nil && target.root == nil {
		target.root, err = openSnippetDir(d, target.level, true)
		if err != nil {
			return err
		}
	}
	if removed != nil {
		return target.moveFrom(ctx, c.source, c.index, data, removed)
	}
	_, err = target.write(ctx, data, nil)
	return err
}
