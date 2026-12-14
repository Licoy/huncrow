package snippets

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestImportSnippetJSONCAndExplicitScope(t *testing.T) {
	d := Dirs{User: filepath.Join(t.TempDir(), "snippets")}
	path := filepath.Join(t.TempDir(), "team snippets.json")
	writeLibraryFixture(t, path, "\ufeff"+`{ // VS Code snippets
		"Log": {"prefix": ["log", "print",], "body": ["console.log(${1:value});", "$0",], "description":["first","second"]},
		/* Do not overwrite an explicit scope with the fallback language. */
		"Two languages": {"scope":"go, rust", "prefix":"ok", "body":"${1|true,false|}",},
	}`)
	preview, err := PreviewImport(t.Context(), d, ImportOptions{Path: path})
	if err != nil {
		t.Fatal(err)
	}
	if !preview.HasUnscoped || preview.Language != "" || !errors.Is(preview.Save(t.Context()), fs.ErrInvalid) {
		t.Fatalf("unknown filename must require a choice: %+v", preview)
	}
	preview, err = PreviewImport(t.Context(), d, ImportOptions{Path: path, Language: "javascript"})
	if err != nil || preview.Count() != 2 || !slices.Equal(preview.Languages, []string{"go", "javascript", "rust"}) {
		t.Fatalf("preview = %+v, %v", preview, err)
	}
	if _, err := os.Stat(d.User); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("preview created user directory: %v", err)
	}
	writeLibraryFixture(t, path, `{"Changed":{"prefix":"different","body":"other"}}`)
	if err := preview.Save(t.Context()); err != nil {
		t.Fatal(err)
	}
	lib, problems := Load(t.Context(), d)
	if len(problems) > 0 || len(lib.For("python", false)) != 0 {
		t.Fatalf("reloaded entries = %+v, problems = %v", lib.For("python", false), problems)
	}
	js := lib.For("javascript", false)
	if len(js) != 1 || js[0].Description != "first\nsecond" || !slices.Equal(js[0].Prefixes, []string{"log", "print"}) ||
		requireMyGoText(t, Expand(js[0].Body, Vars{})) != "console.log(value);\n" {
		t.Fatalf("saved JS snippets = %+v", js)
	}
	for _, lang := range []string{"go", "rust"} {
		if got := lib.For(lang, false); len(got) != 1 || got[0].Name != "Two languages" || got[0].Body != "${1|true,false|}" {
			t.Fatalf("saved %s snippets = %+v", lang, got)
		}
	}
}

func TestImportSnippetConflictsAndInvalidEntries(t *testing.T) {
	d := Dirs{User: t.TempDir()}
	original := filepath.Join(d.User, "go.json")
	const body = `{/* intact */"Keep":{"prefix":"keep","body":"old"}, "Reuse":{"prefix":"reuse","body":"old"}}`
	writeLibraryFixture(t, original, body)
	writeLibraryFixture(t, filepath.Join(d.User, "shell.json"), `{"Aliases":{"prefix":"a","body":"old"}}`)
	path := filepath.Join(t.TempDir(), "collection.code-snippets")
	writeLibraryFixture(t, path, `{
		"Keep":{"prefix":"changed","body":"new"},
		"Reuse":{"scope":"rust","prefix":"new","body":"new"},
		"Aliases":{"scope":"shellscript","prefix":"z","body":"new"},
		"Other":{"prefix":"keep","body":"also available"},
		"Other":{"prefix":"no","body":"duplicate"},
		"Prefix":{"prefix":[""],"body":"blank trigger"},
		"Body":{"prefix":"broken","body":[true]},
		"Broken":{"prefix":"bad","body":"${1:broken"}
	}`)
	opts := ImportOptions{Path: path}
	p, err := PreviewImport(t.Context(), d, opts)
	if err != nil || p.Count() != 2 || !slices.Equal(p.Languages, []string{ImportAllLanguages, "rust"}) ||
		len(p.Invalid) != 3 || !slices.Equal(p.Conflicts, []string{"Keep", "Aliases", "Other"}) {
		t.Fatalf("preview = %+v, %v", p, err)
	}
	if err := p.Save(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(original); err != nil || string(got) != body {
		t.Fatalf("existing user snippets changed: %q, %v", got, err)
	}
	p, err = PreviewImport(t.Context(), d, opts)
	if err != nil || p.Count() != 0 || len(p.Conflicts) != 5 || !errors.Is(p.Save(t.Context()), fs.ErrInvalid) {
		t.Fatalf("repeat preview = %+v, %v", p, err)
	}
}

func TestImportSnippetLanguageDetectionAndCancellation(t *testing.T) {
	d := Dirs{User: t.TempDir()}
	for file, want := range map[string]string{
		"Go.json": "go", "js.json": "javascript", "typescriptreact.json": "typescriptreact",
		"custom.code-snippets": ImportAllLanguages, "my snippets.json": "",
	} {
		opts := ImportOptions{Path: filepath.Join(t.TempDir(), file)}
		writeLibraryFixture(t, opts.Path, `{"Example":{"prefix":"x","body":"$0"}}`)
		p, err := PreviewImport(t.Context(), d, opts)
		if err != nil || p.Language != want {
			t.Fatalf("%s preview = %+v, %v", file, p, err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := PreviewImport(ctx, d, opts); !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled preview error = %v", err)
		}
		if want != "" && !errors.Is(p.Save(ctx), context.Canceled) {
			t.Fatal("canceled save did not return context.Canceled")
		}
	}
	if files, err := os.ReadDir(d.User); err != nil || len(files) != 0 {
		t.Fatalf("canceled import wrote files: %v, %v", files, err)
	}
}

func TestImportSnippetRechecksConflictsBeforeWrite(t *testing.T) {
	d := Dirs{User: t.TempDir()}
	path := filepath.Join(t.TempDir(), "go.json")
	writeLibraryFixture(t, path, `{"A":{"prefix":"a","body":"A"},"B":{"prefix":"b","body":"B"}}`)
	p, err := PreviewImport(t.Context(), d, ImportOptions{Path: path})
	if err != nil || p.Count() != 2 {
		t.Fatalf("preview = %+v, %v", p, err)
	}
	_, err = Save(t.Context(), d, nil, Snippet{Level: LevelUser, Name: "B", Prefixes: []string{"b"}, Body: "mine"})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Save(t.Context()); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale preview save = %v", err)
	}
	lib, problems := Load(t.Context(), d)
	if got := lib.For("go", false); len(problems) > 0 || len(got) != 1 || got[0].Body != "mine" {
		t.Fatalf("partial import or overwritten snippet: %+v, %v", got, problems)
	}
}

func TestImportSnippetInvalidFile(t *testing.T) {
	d := Dirs{User: t.TempDir()}
	path := filepath.Join(t.TempDir(), "test.json")
	for _, data := range []string{"[]", "{", "{/* unterminated", "{,}", "{\"bad\":\"\xff\"}"} {
		writeLibraryFixture(t, path, data)
		if _, err := PreviewImport(t.Context(), d, ImportOptions{Path: path}); !errors.Is(err, ErrImportFormat) {
			t.Fatalf("input %q, got %v", data, err)
		}
	}
	writeLibraryFixture(t, path, "{}")
	if _, err := PreviewImport(t.Context(), d, ImportOptions{Path: path}); !errors.Is(err, ErrImportEmpty) {
		t.Fatalf("empty file error = %v", err)
	}
	if _, err := PreviewImport(t.Context(), d, ImportOptions{Path: "test.txt"}); !errors.Is(err, ErrImportFormat) {
		t.Fatalf("wrong extension error = %v", err)
	}
}
