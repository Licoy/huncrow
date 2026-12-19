package search

import "testing"

func TestListingGlobs(t *testing.T) {
	tests := []struct {
		pattern string
		rel     string
		dir     bool
		want    bool
	}{
		{"*.go", "pkg/tool.go", false, true},
		{"*.go", "pkg/tool.gox", false, false},
		{"pkg/file?.[ch]", "pkg/file1.c", false, true},
		{"pkg/file?.[ch]", "a/pkg/file1.c", false, false},
		{"pkg/file?.[ch]", "pkg/a/file1.c", false, false},
		{"**/tool.go", "tool.go", false, true},
		{"**/tool.go", "a/b/tool.go", false, true},
		{"**/*.meta", "assets/scene.png.meta", false, true},
		{"**/*.meta", "assets/scene.meta.ts", false, false},
		{"**/*.meta", "assets/scene.meta/file", false, true},
		{"*.d.ts", "assets/script.d.ts", false, true},
		{"**/temp/", "assets/temp", false, false},
		{"**/temp/", "assets/temp/file", false, true},
		{"/temp/", "assets/temp/file", false, false},
		{"**/scene?.[jt]s", "assets/scene1.ts", false, true},
		{`**/scene\*.ts`, "assets/scene*.ts", false, true},
		{`**/scene\*.ts`, "assets/scene1.ts", false, false},
		{"pkg/**/test", "pkg/test/notes.txt", false, true},
		{"pkg/**/test", "pkg/a/b/test/notes.txt", false, true},
		{"pkg/**/test", "pkg/a/tests/notes.txt", false, false},
		{"pkg/**/test/**/tool.go", "pkg/test/a/test/tool.go", false, true},
		{"pkg/**", "pkg", false, false},
		{"pkg/**", "pkg/file.txt", false, true},
		{"{src,lib}/**/*.{go,rs}", "lib/tools/format.rs", false, true},
		{"{src,{lib,tool}}/**/main.go", "tool/main.go", false, true},
		{"literal{brace}", "src/literal{brace}", false, true},
		{"[a,b]{.go,.rs}", "src/,.go", false, true},
		{"vendor/", "src/vendor", true, true},
		{"vendor/", "src/vendor", false, false},
		{"vendor/", "src/vendor/data", false, true},
		{"/vendor", "src/vendor/data", false, false},
		{"/vendor", "vendor/data", false, true},
	}
	for _, tt := range tests {
		t.Run(tt.pattern+" on "+tt.rel, func(t *testing.T) {
			pattern, err := compileGlobs([]string{tt.pattern})
			if err != nil {
				t.Fatal(err)
			}
			if got := pattern.matchesPath(tt.rel, tt.dir); got != tt.want {
				t.Fatalf("matchesPath = %t, want %t", got, tt.want)
			}
		})
	}
	if _, err := compileGlobs([]string{"good", "bad["}); err == nil {
		t.Fatal("malformed glob was accepted")
	}
	if (globs(nil)).matchesPath("any", false) {
		t.Fatal("empty glob list unexpectedly matched")
	}
}
