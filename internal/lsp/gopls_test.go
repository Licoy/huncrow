package lsp

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Licoy/huncrow/internal/shellenv"
	"github.com/Licoy/huncrow/internal/workspace"
)

func TestGoplsSmoke(t *testing.T) {
	const source = `package smoke

func use() {
	_ = "中😀"; _ = Target
	_ = "中😀"; _ = Tar
}
`
	const target = `package smoke

const marker = "中😀"; func Target() int { return 1 }
`
	m, root := newGoplsSmoke(t, source, target)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	path := filepath.Join(root, "source.go")
	targetPath := filepath.Join(root, "target.go")
	diagnostic := make(chan Diagnostic, 1)
	prefixStart := strings.LastIndex(source, "Tar")
	prefix := Range{prefixStart, prefixStart + len("Tar")}
	m.OnDiagnostics(func(p string, version int, diagnostics []Diagnostic) {
		if p != path || version != 1 {
			return
		}
		for _, d := range diagnostics {
			if strings.Contains(d.Message, "Tar") {
				select {
				case diagnostic <- d:
				default:
				}
			}
		}
	})
	m.Open(path, "go", 1, source)

	items, err := m.Completion(ctx, path, prefix.End)
	if err != nil {
		t.Fatalf("gopls completion: %v, status: %+v", err, m.Status()[0])
	}
	i := slices.IndexFunc(items, func(item CompletionItem) bool { return item.Label == "Target" })
	if i < 0 || items[i].Replace == nil || *items[i].Replace != prefix {
		t.Fatalf("gopls completion at byte %d: got %+v, want Target with byte range %+v", prefix.End, items, prefix)
	}
	useStart := strings.Index(source, "Target")
	use := Range{useStart, useStart + len("Target")}
	hover, err := m.Hover(ctx, path, use.Start+1)
	if err != nil || hover == nil || !strings.Contains(hover.Contents, "Target") || hover.Range == nil || *hover.Range != use {
		t.Fatalf("gopls hover got %+v with %v, want Target at byte range %+v", hover, err, use)
	}
	defStart := strings.Index(target, "Target")
	want := Location{Path: targetPath, Range: Range{defStart, defStart + len("Target")}}
	locations, err := m.Definition(ctx, path, use.Start+1)
	if err != nil || !slices.Equal(locations, []Location{want}) {
		t.Fatalf("gopls definition got %+v with %v, want %+v", locations, err, want)
	}
	// gopls answers semantic token requests only once a setting turns them on.
	tokens, text, err := m.SemanticTokens(ctx, path)
	if err != nil || text != source || !slices.Contains(tokens, SemanticToken{Range: use, Kind: SemanticFunction}) {
		t.Fatalf("gopls semantic tokens got %+v with %v, want Target as a function at %+v", tokens, err, use)
	}
	select {
	case d := <-diagnostic:
		if d.Range != prefix || d.Severity != 1 {
			t.Fatalf("gopls diagnostic got %+v, want error at byte range %+v", d, prefix)
		}
	case <-ctx.Done():
		t.Fatalf("gopls did not publish the undefined Tar diagnostic: %v", ctx.Err())
	}
}

func TestGoplsFormatting(t *testing.T) {
	const source = `package smoke
func use( ){
  println("中😀" ,1)
}
`
	const want = "package smoke\n\nfunc use() {\n\tprintln(\"中😀\", 1)\n}\n"
	m, root := newGoplsSmoke(t, want, "package smoke\n")
	path := filepath.Join(root, "source.go")
	m.Open(path, "go", 1, source)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	result, err := m.Format(ctx, path, FormattingOptions{TabSize: 8})
	if err != nil {
		t.Fatalf("gopls formatting: %v (status %+v)", err, m.Status())
	}
	if support := m.FormatSupport(path); !support.Server || !support.Ready || !support.Document {
		t.Fatalf("gopls formatting support: %+v, want a ready server that supports document formatting", support)
	}
	if result.Text != source {
		t.Fatalf("gopls formatting snapshot = %q, want %q", result.Text, source)
	}
	var formatted strings.Builder
	cursor := 0
	for _, edit := range result.Edits {
		if edit.Start < cursor || edit.End < edit.Start || edit.End > len(result.Text) {
			t.Fatalf("invalid gopls formatting edit: %+v at cursor %d", edit, cursor)
		}
		formatted.WriteString(result.Text[cursor:edit.Start])
		formatted.WriteString(edit.NewText)
		cursor = edit.End
	}
	formatted.WriteString(result.Text[cursor:])
	if got := formatted.String(); got != want {
		t.Fatalf("gopls formatted text = %q, want %q", got, want)
	}
}

func TestGoplsImplementation(t *testing.T) {
	const source = `package smoke

import (
	"bytes"
	"io"
)

type Shape interface{ Area() int }

func use(s Shape, w io.Writer) {
	_ = s.Area()
	_, _ = w.Write(nil)
	_ = bytes.NewReader
}
`
	const target = `package smoke

type Square struct{}

func (Square) Area() int { return 1 }

type Circle struct{}

func (*Circle) Area() int { return 2 }
`
	m, root := newGoplsSmoke(t, source, target)
	ws, err := workspace.Open(root, workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ws.Close() })
	m.SetWorkspaceFiles(ws)
	path := filepath.Join(root, "source.go")
	targetPath := filepath.Join(root, "target.go")
	m.Open(path, "go", 1, source)
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()

	square, circle := strings.Index(target, "Area"), strings.LastIndex(target, "Area")
	want := []Location{
		{Path: targetPath, Range: Range{square, square + len("Area")}},
		{Path: targetPath, Range: Range{circle, circle + len("Area")}},
	}
	for name, offset := range map[string]int{
		"interface method": strings.Index(source, "Area"),
		"call":             strings.LastIndex(source, "Area"),
	} {
		got, err := m.Implementation(ctx, path, offset)
		slices.SortFunc(got, func(a, b Location) int { return a.Range.Start - b.Range.Start })
		if err != nil || !slices.Equal(got, want) {
			t.Fatalf("%s: implementations = %+v, %v, want %+v", name, got, err, want)
		}
	}

	// The concrete type leads back to its interface, as gopls decides.
	m.Open(targetPath, "go", 1, target)
	got, err := m.Implementation(ctx, targetPath, strings.Index(target, "Square"))
	shape := strings.Index(source, "Shape")
	if err != nil || !slices.Equal(got, []Location{{Path: path, Range: Range{shape, shape + len("Shape")}}}) {
		t.Fatalf("implementations of a concrete type = %+v, %v, want Shape", got, err)
	}

	got, err = m.Implementation(ctx, path, strings.Index(source, "Write(nil)"))
	if err != nil || !slices.ContainsFunc(got, func(l Location) bool {
		return !ws.Contains(l.Path) && filepath.Base(filepath.Dir(l.Path)) == "bytes" && filepath.Base(l.Path) == "buffer.go"
	}) {
		t.Fatalf("implementations of io.Writer.Write = %+v, %v, want bytes.Buffer from the standard library", got, err)
	}
}

func newGoplsSmoke(t *testing.T, source, target string) (*Manager, string) {
	t.Helper()
	env := os.Environ()
	if _, err := shellenv.LookPath(env, "gopls"); err != nil {
		t.Skipf("gopls unavailable: %v", err)
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for name, contents := range map[string]string{
		"go.mod":    "module example.com/huncrow/lsp-smoke\n\ngo 1.23\n",
		"source.go": source,
		"target.go": target,
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	log, err := os.CreateTemp(root, "gopls-stderr-*")
	if err != nil {
		t.Fatal(err)
	}
	env = append(env, "GOENV=off", "GOFLAGS=", "GOTOOLCHAIN=local", "GOWORK=off", "GOPROXY=off", "GOSUMDB=off", "GOPLSCACHE="+root)
	m := NewManager(root, env, nil)
	m.SetLog(log)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := m.Shutdown(ctx); err != nil {
			t.Errorf("gopls shutdown: %v", err)
		}
		if t.Failed() {
			if output, err := os.ReadFile(log.Name()); err == nil {
				t.Logf("gopls stderr:\n%s", output)
			}
		}
		log.Close()
	})
	return m, root
}

func TestGoplsCompletionAutoImport(t *testing.T) {
	const source = "package smoke\n\nfunc use() { _ = byt.NewReader(nil) }\n"
	// Include bytes in the module's dependencies without importing it into
	// source.go, so this also exercises a cold gopls index deterministically.
	m, root := newGoplsSmoke(t, source, "package smoke\n\nimport \"bytes\"\n\nvar _ = bytes.NewReader\n")
	path := filepath.Join(root, "source.go")
	m.Open(path, "go", 1, source)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	start := strings.Index(source, "byt")
	items, err := m.Completion(ctx, path, start+len("byt"))
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range items {
		if item.Label == "bytes" && item.Replace != nil && *item.Replace == (Range{start, start + len("byt")}) &&
			slices.ContainsFunc(item.AdditionalTextEdits, func(e TextEdit) bool {
				return e.End <= start && strings.Contains(e.NewText, `import "bytes"`)
			}) {
			return
		}
	}
	t.Fatalf("missing bytes completion with import: %+v", items)
}
