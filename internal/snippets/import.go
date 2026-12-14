package snippets

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"
)

// ImportAllLanguages explicitly makes unscoped snippets global. An empty
// choice instead asks for filename detection, which can require user input.
const ImportAllLanguages = "*"

var (
	ErrImportFormat = errors.New("invalid VS Code snippet file")
	ErrImportEmpty  = errors.New("empty VS Code snippet file")
)

// ImportOptions selects a local snippet file and an optional language for
// entries without an explicit scope. It is safe to copy between goroutines.
type ImportOptions struct {
	Path, Language string
}

// ImportPreview holds a frozen batch and the exclusions shown before saving.
// Its exported fields are for display only. 只能单 goroutine 使用。
type ImportPreview struct {
	HasUnscoped bool
	Language    string
	Languages   []string
	Conflicts   []string
	Invalid     []Problem

	userDir string
	entries []Snippet
}

// Count is the number of snippets ready to save.
func (p ImportPreview) Count() int { return len(p.entries) }

// PreviewImport reads the selected file without creating the user directory.
// A blank Language with HasUnscoped requires choosing a language and previewing again.
func PreviewImport(ctx context.Context, d Dirs, opts ImportOptions) (*ImportPreview, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	dir, err := snippetDirectory(d, LevelUser)
	if err != nil {
		return nil, err
	}
	doc, err := readImportDocument(opts.Path)
	if err != nil {
		return nil, err
	}
	existing, err := userSnippetNames(ctx, dir)
	if err != nil {
		return nil, err
	}
	language := opts.Language
	if language == "" {
		language = importLanguage(opts.Path)
	} else if language != ImportAllLanguages && !slices.ContainsFunc(languages, func(l Language) bool { return l.ID == language }) {
		return nil, fs.ErrInvalid
	}
	p := &ImportPreview{userDir: dir, Language: language}
	seen := make(map[string]bool)
	for _, prop := range doc.properties {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		s, err := importEntry(prop)
		switch {
		case err != nil:
			p.Invalid = append(p.Invalid, Problem{File: opts.Path, Name: prop.name, Err: err})
		case seen[s.Name]:
			p.Conflicts = append(p.Conflicts, s.Name)
		default:
			seen[s.Name] = true
			p.add(s, existing[s.Name])
		}
	}
	slices.Sort(p.Languages)
	p.Languages = slices.Compact(p.Languages)
	return p, nil
}

func readImportDocument(path string) (document, error) {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".json", ".code-snippets":
	default:
		return document{}, ErrImportFormat
	}
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return document{}, err
	}
	data, _, err := readSnippetFile(root, filepath.Base(path))
	if err := errors.Join(err, root.Close()); err != nil {
		return document{}, err
	}
	if !utf8.Valid(data) {
		return document{}, ErrImportFormat
	}
	doc, err := parseDocument(data)
	if err != nil {
		return document{}, errors.Join(ErrImportFormat, err)
	}
	if len(doc.properties) == 0 {
		return document{}, ErrImportEmpty
	}
	return doc, nil
}

func importLanguage(path string) string {
	name := strings.ToLower(filepath.Base(path))
	if filepath.Ext(name) == ".code-snippets" {
		return ImportAllLanguages
	}
	stem := strings.TrimSuffix(name, ".json")
	for _, lang := range languages {
		if stem == lang.ID || strings.EqualFold(stem, lang.Name) {
			return lang.ID
		}
	}
	return LanguageForPath("file." + stem)
}

func importEntry(prop property) (Snippet, error) {
	// Decode as a .code-snippets entry so an arbitrary JSON filename cannot
	// discard an explicit scope or become an unrecognized language ID.
	s, err := decodeSnippet(prop.name, prop.value, LevelUser, defaultSnippetFile)
	if err != nil {
		return Snippet{}, err
	}
	if strings.TrimSpace(s.Name) == "" || slices.ContainsFunc(s.Prefixes, func(v string) bool { return strings.TrimSpace(v) == "" }) {
		return Snippet{}, ErrImportFormat
	}
	return s, Validate(s.Body)
}

func (p *ImportPreview) add(s Snippet, existing []Snippet) {
	if len(s.Languages) == 0 {
		p.HasUnscoped = true
		if p.Language == "" {
			return
		}
		if p.Language != ImportAllLanguages {
			s.Languages = []string{p.Language}
		}
	}
	if importConflict(s, existing) {
		p.Conflicts = append(p.Conflicts, s.Name)
		return
	}
	if len(s.Languages) == 0 {
		p.Languages = append(p.Languages, ImportAllLanguages)
	} else {
		p.Languages = append(p.Languages, s.Languages...)
	}
	p.entries = append(p.entries, s)
}

// Same-name snippets for disjoint languages can coexist in separate files.
// Different names sharing a trigger are distinct candidates in completion.Merge.
func importConflict(s Snippet, existing []Snippet) bool {
	for _, other := range existing {
		if len(s.Languages) == 0 || slices.ContainsFunc(s.Languages, func(lang string) bool {
			return other.appliesTo(lang, false)
		}) {
			return true
		}
	}
	return false
}

func userSnippetNames(ctx context.Context, dir string) (map[string][]Snippet, error) {
	entries, problems := loadDirectory(ctx, Dirs{User: dir}, LevelUser)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	byName := make(map[string][]Snippet)
	for _, s := range entries {
		byName[s.Name] = append(byName[s.Name], s)
	}
	for _, problem := range problems {
		if problem.Name == "" {
			return nil, fmt.Errorf("%s: %w", problem.File, problem.Err)
		}
		// The manager already reports invalid entries. Reserve their names
		// across all languages until their intended scope can be determined.
		byName[problem.Name] = []Snippet{{Name: problem.Name, Level: LevelUser}}
	}
	return byName, nil
}

// Save writes exactly the reviewed entries in a single create-only operation.
// Recheck names under the same lock as edits to avoid hiding a concurrent save.
func (p ImportPreview) Save(ctx context.Context) (err error) {
	if len(p.entries) == 0 || p.HasUnscoped && p.Language == "" {
		return fs.ErrInvalid
	}
	unlock, err := lockSnippetWrites(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	existing, err := userSnippetNames(ctx, p.userDir)
	if err != nil {
		return err
	}
	items := make(map[string]json.RawMessage, len(p.entries))
	for _, s := range p.entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		if importConflict(s, existing[s.Name]) {
			return ErrConflict
		}
		items[s.Name], err = encodeSnippet(s, "")
		if err != nil {
			return err
		}
	}
	data, err := json.MarshalIndent(items, "", "  ")
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	root, err := openUserSnippetDir(p.userDir, true)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	target := snippetFile{root: root, level: LevelUser, path: filepath.Join(p.userDir, "import-"+rand.Text()+".code-snippets")}
	_, err = target.write(ctx, append(data, '\n'), nil)
	return err
}
