package search

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"regexp/syntax"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/Licoy/huncrow/internal/document"
)

func searchTempDir(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func writeSearchFixture(t *testing.T, root, name, contents string) string {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func collectSearch(t *testing.T, root string, q Query) ([]FileResult, Summary) {
	t.Helper()
	var results []FileResult
	summary, err := Run(t.Context(), root, q, func(r FileResult) { results = append(results, r) })
	if err != nil {
		t.Fatal(err)
	}
	return results, summary
}

func TestRunPrefilterMatchesFullDecode(t *testing.T) {
	root := searchTempDir(t)
	for name, raw := range map[string]string{
		"utf8.txt":    "cat cAT\r\nſK aſK\n",
		"bom.txt":     "\xef\xbb\xbfCat\n",
		"utf16le.txt": "\xff\xfeC\x00a\x00T\x00\n\x00",
		"utf16be.txt": "\xfe\xff\x00C\x00a\x00T\x00\n",
		"gbk.txt":     "\xc4\xe3\xba\xc3 Cat\n", // GBK for 你好, with an ASCII suffix.
		"miss.txt":    "unrelated text",
		"multi.txt":   "unrelated\n中文\nCAT 𠮷\ncat\n" + strings.Repeat("x", runeCheckEvery) + " aſK\n",
		"empty.txt":   "",
	} {
		writeSearchFixture(t, root, name, raw)
	}
	ws, err := searchWorkspace(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := ws.Close(); err != nil {
			t.Error(err)
		}
	})
	for _, q := range []Query{
		{Pattern: "cat"},
		{Pattern: "cat", CaseSensitive: true},
		{Pattern: "ask", WholeWord: true},
		{Pattern: "sk"},
		{Pattern: "� Cat", CaseSensitive: true},
		{Pattern: `^cat|^�+ cat`, Regex: true},
		{Pattern: `cat(?: +cat)?$`, Regex: true},
		{Pattern: `^$`, Regex: true},
	} {
		t.Run(fmt.Sprintf("%+v", q.Pattern), func(t *testing.T) {
			q.Workspace = ws
			o, err := searchConfig(q)
			if err != nil {
				t.Fatal(err)
			}
			// Compare with the original full document load and line matcher.
			o.mayMatch, o.matcher.mayMatchLine = nil, nil
			want := make(map[string]FileResult)
			entries, err := os.ReadDir(ws.Root())
			if err != nil {
				t.Fatal(err)
			}
			for _, entry := range entries {
				path := filepath.Join(ws.Root(), entry.Name())
				doc, err := (document.File{Path: path, Workspace: ws}).Load(o.load)
				if err != nil {
					t.Fatal(err)
				}
				result := FileResult{Path: path, Stamp: doc.Stamp}
				o.matchText(t.Context(), doc.Text, &result)
				if len(result.Matches) > 0 {
					want[path] = result
				}
			}
			found, sum := collectSearch(t, root, q)
			got := make(map[string]FileResult)
			for _, result := range found {
				got[result.Path] = result
			}
			if sum.Searched != len(entries) || !reflect.DeepEqual(got, want) {
				t.Fatalf("searched %d of %d files, results = %+v, want %+v", sum.Searched, len(entries), got, want)
			}
		})
	}
}

func TestRunListsCreatedAndRemovedGitFiles(t *testing.T) {
	root, git, env := listingGitRepo(t)
	q := Query{Pattern: "needle", Git: git, Env: env, UseIgnoreFiles: true}
	check := func(want int) {
		t.Helper()
		if found, sum := collectSearch(t, root, q); len(found) != want || sum.Searched != want {
			t.Fatalf("results = %+v, summary = %+v, want %d files", found, sum, want)
		}
	}
	check(0)
	path := writeSearchFixture(t, root, "new.txt", "needle")
	check(1)
	runListingGit(t, git, env, root, "add", "new.txt")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	check(0)
}

func TestRunMatchingModes(t *testing.T) {
	root := searchTempDir(t)
	path := writeSearchFixture(t, root, "terms.txt", "cat Cat scatter CAT cat.cat 猫cat cat猫 ²cat cat² _cat cat_\n")
	for _, mode := range []struct {
		name    string
		query   Query
		matches string
	}{
		{"literal", Query{Pattern: "cat"}, "cat Cat cat CAT cat cat cat cat cat cat cat cat"},
		{"literal sensitive", Query{Pattern: "cat", CaseSensitive: true}, strings.TrimSpace(strings.Repeat("cat ", 10))},
		{"literal word", Query{Pattern: "cat", WholeWord: true}, "cat Cat CAT cat cat"},
		{"literal sensitive word", Query{Pattern: "cat", CaseSensitive: true, WholeWord: true}, "cat cat cat"},
		{"regex", Query{Pattern: "c[a]t", Regex: true}, "cat Cat cat CAT cat cat cat cat cat cat cat cat"},
		{"regex sensitive", Query{Pattern: "c[a]t", Regex: true, CaseSensitive: true}, strings.TrimSpace(strings.Repeat("cat ", 10))},
		{"regex word", Query{Pattern: "c[a]t", Regex: true, WholeWord: true}, "cat Cat CAT cat cat"},
		{"regex sensitive word", Query{Pattern: "c[a]t", Regex: true, CaseSensitive: true, WholeWord: true}, "cat cat cat"},
		{"regex word alternatives", Query{Pattern: "cat\\.?", Regex: true, WholeWord: true}, "cat Cat CAT cat cat"},
		{"regex quoted to end", Query{Pattern: `\Qcat`, Regex: true, WholeWord: true}, "cat Cat CAT cat cat"},
	} {
		t.Run(mode.name, func(t *testing.T) {
			results, summary := collectSearch(t, root, mode.query)
			if len(results) != 1 || results[0].Path != path || summary.Files != 1 || summary.Searched != 1 || summary.Duration < 0 {
				t.Fatalf("Run = %+v, %+v", results, summary)
			}
			var got []string
			for _, m := range results[0].Matches {
				got = append(got, m.Preview[m.PreviewCol:m.PreviewCol+m.Len])
			}
			if strings.Join(got, " ") != mode.matches || summary.Matches != len(got) || summary.Truncated {
				t.Fatalf("matches = %q, summary = %+v, want %q", got, summary, mode.matches)
			}
		})
	}
	writeSearchFixture(t, root, "metachar.txt", "c.t and cat")
	results, _ := collectSearch(t, root, Query{Pattern: "c.t"})
	if len(results) != 1 || !strings.HasSuffix(results[0].Path, "metachar.txt") || len(results[0].Matches) != 1 {
		t.Fatalf("literal metacharacter results = %+v", results)
	}
}

func TestRunDocumentKindsAndPositions(t *testing.T) {
	root := searchTempDir(t)
	path := filepath.Join(root, "encoded.txt")
	line := strings.Repeat("界", 120) + "猫" + strings.Repeat("🦊", 120)
	stamp, err := document.Save(path, "first\n"+line+"\n", document.UTF16LE, document.CRLF, document.Stamp{}, document.SaveOptions{})
	if err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, "binary.txt", "前\x00猫")
	writeSearchFixture(t, root, "photo.png", "\x89PNG\r\n\x1a\n猫")
	writeSearchFixture(t, root, "drawing.svg", "<svg><!-- 猫 --></svg>")
	writeSearchFixture(t, root, "oversized.txt", strings.Repeat("猫", 1024))
	results, summary := collectSearch(t, root, Query{Pattern: "猫", MaxFileSize: 2 << 10})
	if len(results) != 2 || summary.Files != 2 || summary.Matches != 2 || summary.Searched != 2 {
		t.Fatalf("Run = %+v, %+v", results, summary)
	}
	for _, result := range results {
		if result.Path == path {
			match := result.Matches[0]
			if !sameStamp(result.Stamp, stamp) || match.Line != 1 || match.Col != 360 || match.Len != 3 ||
				len(match.Preview) > 250 || !utf8.ValidString(match.Preview) || match.Preview[match.PreviewCol:match.PreviewCol+match.Len] != "猫" {
				t.Fatalf("decoded match = %+v, stamp = %+v", match, result.Stamp)
			}
			return
		}
	}
	t.Fatalf("missing encoded file: %+v", results)
}

func TestRunIncludesAndExcludes(t *testing.T) {
	root := searchTempDir(t)
	want := writeSearchFixture(t, root, "src/keep.go", "found")
	for _, name := range []string{"src/build/drop.go", "src/drop.txt", "elsewhere/drop.go", "src/ignored.go"} {
		writeSearchFixture(t, root, name, "found")
	}
	writeSearchFixture(t, root, ".ignore", "ignored.go\n")
	results, summary := collectSearch(t, root, Query{
		Pattern: "found", Include: []string{"src/**/*.{go,md}"}, Exclude: []string{"build/"}, UseIgnoreFiles: true,
	})
	if len(results) != 1 || results[0].Path != want || summary.Searched != 1 {
		t.Fatalf("Run = %+v, %+v", results, summary)
	}
}

func TestRunEmptyAndInvalidPatterns(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing")
	results, summary := collectSearch(t, missing, Query{})
	if len(results) != 0 || summary != (Summary{}) {
		t.Fatalf("empty pattern = %+v, %+v", results, summary)
	}
	for _, pattern := range []string{"(", "x)(y"} {
		_, err := Run(t.Context(), missing, Query{Pattern: pattern, Regex: true}, nil)
		var parseErr *syntax.Error
		if !errors.As(err, &parseErr) {
			t.Fatalf("invalid regexp %q err = %v", pattern, err)
		}
	}
}

func TestRunTruncates(t *testing.T) {
	for _, tc := range []struct {
		name, content string
		limit, want   int
	}{
		{"at limit", "a a", 2, 2},
		{"long line", strings.Repeat("a", 32<<10), 3, 3},
		{"default", strings.Repeat("a\n", defaultMaxResults+1), 0, defaultMaxResults},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := searchTempDir(t)
			writeSearchFixture(t, root, "words", tc.content)
			results, summary := collectSearch(t, root, Query{Pattern: "a", MaxResults: tc.limit})
			if len(results) != 1 || len(results[0].Matches) != tc.want || summary.Matches != tc.want || !summary.Truncated {
				t.Fatalf("results files = %d, summary = %+v", len(results), summary)
			}
		})
	}
}

func TestRunCancellationStopsEmitting(t *testing.T) {
	root := searchTempDir(t)
	for i := range 32 {
		writeSearchFixture(t, root, fmt.Sprintf("file-%d", i), "match")
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var emitted atomic.Int32
	late := make(chan struct{}, 1)
	summary, err := Run(ctx, root, Query{Pattern: "match"}, func(FileResult) {
		if emitted.Add(1) == 1 {
			cancel()
		} else {
			select {
			case late <- struct{}{}:
			default:
			}
		}
	})
	if !errors.Is(err, context.Canceled) || summary.Files != 1 || emitted.Load() != 1 {
		t.Fatalf("Run = %+v, %v, callbacks = %d", summary, err, emitted.Load())
	}
	select {
	case <-late:
		t.Fatal("callback fired after cancellation")
	case <-time.After(15 * time.Millisecond):
	}
}

func TestLineMatcherPreservesRegexpContext(t *testing.T) {
	line := "cat scatter a猫 cat!"
	for _, pattern := range []string{`^|$`, `^cat|cat`, `\Acat|ca(t)`, `c|\b`, `a|\B`, `cat|()`, `a*`, `cat|(foo)`, `.+?`} {
		t.Run(pattern, func(t *testing.T) {
			m, err := newLineMatcher(Query{Pattern: pattern, CaseSensitive: true, Regex: true})
			if err != nil {
				t.Fatal(err)
			}
			for _, text := range []string{line, strings.Repeat("界", 1400) + line} {
				// Use a focused long line for the RuneReader route without
				// allocating a large table for zero-width matches.
				var got [][]int
				for hit := range m.inLine(t.Context(), text, true) {
					got = append(got, hit)
				}
				if want := regexp.MustCompile(pattern).FindAllStringSubmatchIndex(text, -1); !reflect.DeepEqual(got, want) {
					t.Fatalf("%q over %d bytes: matcher differs from Go regexp", pattern, len(text))
				}
			}
		})
	}
}
