package snippets

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/Licoy/huncrow/internal/completion"
	"github.com/Licoy/huncrow/internal/workspace"
)

// Library is an immutable snippet snapshot and is safe for concurrent use.
type Library struct{ snippets []Snippet }

var builtins = builtinSnippets()

// Load reads snippets from both directories and includes the built-in catalog.
// On cancellation it retains the entries already read and reports ctx.Err.
func Load(ctx context.Context, d Dirs) (*Library, []Problem) {
	var library Library
	var problems []Problem
	for _, level := range []Level{LevelProject, LevelUser} {
		if ctx.Err() != nil {
			break
		}
		if d.LevelDir(level) == "" {
			continue
		}
		entries, failed := loadDirectory(ctx, d, level)
		library.snippets = append(library.snippets, entries...)
		problems = append(problems, failed...)
	}
	if err := ctx.Err(); err != nil {
		problems = append(problems, Problem{Err: err})
	}
	library.snippets = append(library.snippets, builtins...)
	return &library, problems
}

func loadDirectory(ctx context.Context, d Dirs, level Level) (entries []Snippet, problems []Problem) {
	if level == LevelProject && d.isRemoteProject() {
		return loadRemoteProjectDirectory(ctx, d.Workspace, d.ProjectDir())
	}
	dir, err := snippetDirectory(d, level)
	if err != nil {
		return nil, []Problem{{File: d.LevelDir(level), Err: err}}
	}
	root, err := openSnippetDir(d, level, false)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, []Problem{{File: dir, Err: err}}
	}
	defer func() {
		if err := root.Close(); err != nil {
			problems = append(problems, Problem{File: dir, Err: err})
		}
	}()
	files, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return nil, []Problem{{File: dir, Err: err}}
	}
	for _, file := range files {
		if ctx.Err() != nil {
			break
		}
		if file.IsDir() || snippetExtension(file.Name()) == "" {
			continue
		}
		loaded, failed := loadSnippetFile(ctx, root, file.Name(), level, filepath.Join(dir, file.Name()))
		entries = append(entries, loaded...)
		problems = append(problems, failed...)
	}
	return entries, problems
}

func loadSnippetFile(ctx context.Context, root *os.Root, name string, level Level, path string) ([]Snippet, []Problem) {
	data, _, err := readSnippetFile(root, name)
	if err != nil {
		return nil, []Problem{{File: path, Err: err}}
	}
	return decodeSnippetFileData(ctx, data, level, path)
}

func loadRemoteProjectDirectory(ctx context.Context, ws *workspace.Workspace, dir string) ([]Snippet, []Problem) {
	items, err := ws.List(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, []Problem{{File: dir, Err: err}}
	}
	var entries []Snippet
	var problems []Problem
	for _, item := range items {
		if ctx.Err() != nil {
			break
		}
		if item.IsDir || snippetExtension(item.Name) == "" {
			continue
		}
		res, err := ws.ReadFile(ctx, item.Path, workspace.ReadFileOptions{MaxSize: maxRemoteSnippetFileSize})
		if err != nil {
			problems = append(problems, Problem{File: item.Path, Err: err})
			continue
		}
		if res.TooLarge {
			problems = append(problems, Problem{File: item.Path, Err: errors.New("snippet file too large")})
			continue
		}
		loaded, failed := decodeSnippetFileData(ctx, res.Data, LevelProject, item.Path)
		entries = append(entries, loaded...)
		problems = append(problems, failed...)
	}
	return entries, problems
}

func decodeSnippetFileData(ctx context.Context, data []byte, level Level, path string) ([]Snippet, []Problem) {
	if ctx.Err() != nil {
		return nil, nil
	}
	doc, err := parseDocument(data)
	if err != nil {
		return nil, []Problem{{File: path, Err: err}}
	}
	var entries []Snippet
	var problems []Problem
	seen := make(map[string]struct{}, len(doc.properties))
	for _, property := range doc.properties {
		if ctx.Err() != nil {
			break
		}
		if _, found := seen[property.name]; found {
			problems = append(problems, Problem{File: path, Name: property.name, Err: ErrNameExists})
			continue
		}
		entry, err := decodeSnippet(property.name, property.value, level, path)
		if err != nil {
			problems = append(problems, Problem{File: path, Name: property.name, Err: err})
			continue
		}
		seen[property.name] = struct{}{}
		entries = append(entries, entry)
	}
	return entries, problems
}

func builtinSnippets() []Snippet {
	var entries []Snippet
	indices := make(map[completion.Snippet]int)
	for _, lang := range completion.Languages() {
		for _, item := range completion.Snippets(lang) {
			if index, found := indices[item]; found {
				entries[index].Languages = append(entries[index].Languages, lang)
				continue
			}
			indices[item] = len(entries)
			entries = append(entries, Snippet{
				Name: item.Label, Prefixes: []string{item.Prefix}, Body: item.Body,
				Description: item.Description, Languages: []string{lang}, Level: LevelBuiltin,
			})
		}
	}
	return entries
}

// For returns independent copies of the matching snippets, with project
// snippets first, then user snippets, then built-in snippets.
func (l *Library) For(lang string, builtin bool) []Snippet {
	if l == nil {
		return nil
	}
	var matches []Snippet
	for _, snippet := range l.snippets {
		if snippet.appliesTo(lang, builtin) {
			matches = append(matches, snippet.clone())
		}
	}
	return matches
}

// All returns independent copies of every snippet, including built-ins.
func (l *Library) All() []Snippet {
	if l == nil {
		return nil
	}
	entries := make([]Snippet, len(l.snippets))
	for i, snippet := range l.snippets {
		entries[i] = snippet.clone()
	}
	return entries
}

// Items returns one completion item for each matching prefix.
func (l *Library) Items(lang, prefix string, builtin bool) []completion.Item {
	if l == nil {
		return nil
	}
	var items []completion.Item
	for _, snippet := range l.snippets {
		if !snippet.appliesTo(lang, builtin) {
			continue
		}
		source := completion.FromUserSnippet
		if snippet.Level == LevelBuiltin {
			source = completion.FromSnippet
		}
		for _, label := range snippet.Prefixes {
			if completion.MatchQuality(label, prefix) != 0 {
				items = append(items, completion.Item{
					Label: label, Detail: snippet.Name, Documentation: snippet.Description,
					Kind: completion.KindSnippet, Insert: snippet.Body, Snippet: true, Source: source,
				})
			}
		}
	}
	return items
}

// UsesVariable reports whether an applicable snippet references name.
func (l *Library) UsesVariable(lang, name string, builtin bool) bool {
	return l != nil && slices.ContainsFunc(l.snippets, func(snippet Snippet) bool {
		return snippet.appliesTo(lang, builtin) && usesVariable(snippet.Body, name)
	})
}

func (s Snippet) appliesTo(lang string, builtin bool) bool {
	if !builtin && s.Level == LevelBuiltin {
		return false
	}
	if len(s.Languages) == 0 {
		return true
	}
	if lang == "shell" || lang == "shellscript" {
		// Completion uses "shell" for the same language VS Code calls "shellscript".
		return slices.Contains(s.Languages, "shell") || slices.Contains(s.Languages, "shellscript")
	}
	return lang != "" && slices.Contains(s.Languages, lang)
}

func (s Snippet) clone() Snippet {
	s.Prefixes = slices.Clone(s.Prefixes)
	s.Languages = slices.Clone(s.Languages)
	return s
}
