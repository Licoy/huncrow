package search

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const searchBenchFiles = 100_000

func BenchmarkGlobalSearch(b *testing.B) {
	b.Run("Git10K", func(b *testing.B) {
		root, git, env := listingGitRepo(b)
		const packages, files = 20, 500
		body := strings.Repeat("\tvalue := readConfig(path) // read the next workspace setting\n", 128)
		for group := range packages {
			dir := filepath.Join(root, fmt.Sprintf("package-%02d", group))
			if err := os.Mkdir(dir, 0o700); err != nil {
				b.Fatal(err)
			}
			for i := range files {
				content := body
				if i%2 == 0 {
					content += "CommonMarker\n"
				}
				if i == 50 {
					content += "RareMarker\n"
				}
				name := filepath.Join(dir, fmt.Sprintf("file-%03d.go", i))
				if err := os.WriteFile(name, []byte(content), 0o600); err != nil {
					b.Fatal(err)
				}
			}
		}
		runListingGit(b, git, env, root, "add", ".")
		benchmarkQueries(b, root, Query{Git: git, Env: env, UseIgnoreFiles: true}, "raremarker", "commonmarker", "rare[m]arker", "common[m]arker")
	})
	b.Run("GoSource", func(b *testing.B) {
		if os.Getenv("HUNCROW_SEARCH_REAL_BENCH") != "1" {
			b.Skip("set HUNCROW_SEARCH_REAL_BENCH=1 to search GOROOT/src")
		}
		benchmarkQueries(b, filepath.Join(runtime.GOROOT(), "src"), Query{Include: []string{"**/*.go"}}, "func goenv(", "func Test", "func goenv[(]", "func Test[[:alnum:]_]+")
	})
}

func benchmarkQueries(b *testing.B, root string, q Query, patterns ...string) {
	for i, name := range []string{"LiteralFew", "LiteralMany", "RegexFew", "RegexMany"} {
		q.Pattern, q.Regex = patterns[i], i >= 2
		b.Run(name, func(b *testing.B) {
			benchmarkFullSearch(b, root, q)
		})
	}
}

func benchmarkFullSearch(b *testing.B, root string, q Query) {
	ws, err := searchWorkspace(root, nil)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() {
		if err := ws.Close(); err != nil {
			b.Error(err)
		}
	})
	q.Workspace = ws
	var firstElapsed, fullElapsed time.Duration
	var summary Summary
	for b.Loop() {
		start := time.Now()
		var first time.Duration
		summary, err = Run(b.Context(), root, q, func(FileResult) {
			if first == 0 {
				first = time.Since(start)
			}
		})
		fullElapsed += time.Since(start)
		if err != nil || first == 0 || summary.Truncated {
			b.Fatalf("first = %s, summary = %+v, error = %v", first, summary, err)
		}
		firstElapsed += first
	}
	b.ReportMetric(benchmarkMs(firstElapsed)/float64(b.N), "ms-first/op")
	b.ReportMetric(benchmarkMs(fullElapsed)/float64(b.N), "ms-full/op")
	b.ReportMetric(float64(summary.Searched), "text-files")
	b.ReportMetric(float64(summary.Matches), "matches")
	benchmarkSearchPhases(b, ws.Root(), q)
}

// Replay the stages serially outside the end-to-end timer so channel waits and
// worker overlap do not distort their relative costs.
func benchmarkSearchPhases(b *testing.B, root string, q Query) {
	ctx := b.Context()
	o, err := searchConfig(q)
	if err != nil {
		b.Fatal(err)
	}
	o.workspace, o.list.workspace = q.Workspace, q.Workspace
	var paths []string
	start := time.Now()
	o.list.readSvnIgnore(ctx, root)
	err = listFiles(ctx, root, o.list, func(rel string) error {
		if !o.filter || o.include.matchesPath(rel, false) {
			paths = append(paths, filepath.Join(root, filepath.FromSlash(rel)))
		}
		return nil
	})
	listElapsed := time.Since(start)
	if err != nil {
		b.Fatal(err)
	}
	var readElapsed, matchElapsed time.Duration
	for _, path := range paths {
		start = time.Now()
		text, file, err := o.fileText(ctx, path)
		readElapsed += time.Since(start)
		if err != nil {
			b.Fatal(err)
		}
		if file.Path == "" {
			continue
		}
		start = time.Now()
		o.matchText(ctx, text, &file)
		matchElapsed += time.Since(start)
	}
	b.ReportMetric(benchmarkMs(listElapsed), "ms-list")
	b.ReportMetric(benchmarkMs(readElapsed), "ms-read")
	b.ReportMetric(benchmarkMs(matchElapsed), "ms-match")
}

func benchmarkMs(elapsed time.Duration) float64 {
	return float64(elapsed) / float64(time.Millisecond)
}

func BenchmarkFileTree(b *testing.B) {
	if os.Getenv("HUNCROW_SEARCH_BENCH") != "1" {
		b.Skip("set HUNCROW_SEARCH_BENCH=1 to create the 100k-file fixture")
	}
	root := b.TempDir()
	for group := range searchBenchFiles / 1000 {
		dir := filepath.Join(root, fmt.Sprintf("package-%03d", group))
		if err := os.Mkdir(dir, 0o700); err != nil {
			b.Fatal(err)
		}
		for i := range 1000 {
			name := filepath.Join(dir, fmt.Sprintf("handler-%04d.go", i))
			if err := os.WriteFile(name, []byte("needle\n"), 0o600); err != nil {
				b.Fatal(err)
			}
		}
	}
	b.Run("Refresh", func(b *testing.B) {
		ix := NewIndex(root, IndexOptions{})
		for b.Loop() {
			if err := ix.Refresh(b.Context()); err != nil {
				b.Fatal(err)
			}
		}
		if ix.Len() != searchBenchFiles || ix.Truncated() {
			b.Fatalf("Refresh indexed %d files, truncated = %t", ix.Len(), ix.Truncated())
		}
	})
	b.Run("RunFirstResult", benchmarkRunFirst(root))
}

func benchmarkRunFirst(root string) func(b *testing.B) {
	return func(b *testing.B) {
		query := Query{Pattern: "needle"}
		var elapsed time.Duration
		for b.Loop() {
			ctx, cancel := context.WithCancel(b.Context())
			start := time.Now()
			var first time.Duration
			_, err := Run(ctx, root, query, func(FileResult) {
				if first == 0 {
					first = time.Since(start)
				}
				cancel()
			})
			cancel()
			if !errors.Is(err, context.Canceled) || first == 0 {
				b.Fatalf("first result = %v, Run = %v", first, err)
			}
			elapsed += first
		}
		b.ReportMetric(float64(elapsed.Nanoseconds())/float64(b.N)/1e6, "ms-first/op")
	}
}

func BenchmarkIndexFind(b *testing.B) {
	ix := NewIndex(".", IndexOptions{})
	for i := range searchBenchFiles {
		path := fmt.Sprintf("package-%03d/handler-%05d.go", i/1000, i)
		if err := addIndexedFile(ix.files, path, ix.max); err != nil {
			b.Fatal(err)
		}
	}
	for _, tt := range []struct{ name, pattern string }{
		{"Subsequence", "hnd7"},
		{"BroadBasename", "handler"},
		{"Directory", "package"},
	} {
		b.Run(tt.name, func(b *testing.B) {
			for b.Loop() {
				if found := ix.Find(tt.pattern, 50); len(found) != 50 {
					b.Fatalf("Find returned %d matches", len(found))
				}
			}
		})
	}
}
