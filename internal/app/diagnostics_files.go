package app

import (
	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

// Selected names keep their accent. The error glyph remains distinct from
// the unsaved dot and the Git status letter.
func fileErrorIndicator(c *ui.Context, p *theme.Palette, count int) {
	ui.Icon(c, icons.Error).FontSize(theme.IconSmall).TextColor(p.Deleted).Shrink(0).
		Label(locales.StatusErrors(count))
}

// Keep the original spelling for the Problems panel, and index the counts
// alongside its existing totals so rendering a file never scans diagnostics.
type problemFileSummary struct {
	path   string
	errors int
}

func (w *Workbench) problemIndexKey(path string) string {
	style := w.pathStyle()
	if style.IsPOSIX() {
		return style.Clean(path)
	}
	return watchFileKey(path)
}

func (w *Workbench) problemFileKey(path string) string {
	if existing := w.problems.index[w.problemIndexKey(path)].path; existing != "" {
		return existing
	}
	return w.pathStyle().Clean(path)
}

func (w *Workbench) fileErrorCount(path string) int {
	if path == "" || w.problems.errors == 0 {
		return 0
	}
	return w.problems.index[w.problemIndexKey(path)].errors
}

// clearMatchingProblems also covers files without an open editor. Recount
// once for the whole directory or server being removed.
func (w *Workbench) clearMatchingProblems(matches func(string) bool) {
	before := len(w.problems.byFile)
	for path := range w.problems.byFile {
		if matches(path) {
			delete(w.problems.byFile, path)
			delete(w.problems.collapsed, path)
		}
	}
	if len(w.problems.byFile) != before {
		w.recountProblems()
	}
}

func (w *Workbench) clearProblemsUnder(path string) {
	style := w.pathStyle()
	w.clearMatchingProblems(func(file string) bool { return insideWithStyle(style, file, path) })
}

// Manager.Open assigns each language to the first matching server in spec
// order. Another server listing the same language must not clear its data.
func (w *Workbench) clearServerDiagnostics(name string) {
	owns := func(language string) bool {
		st, ok := selectLSPStatusForLang(w.lsp.statuses, language)
		return ok && st.Name == name
	}
	for _, t := range w.tabs {
		if t.st == nil || !owns(t.lspLang) {
			continue
		}
		t.diagVer = 0
		t.st.SetDiagnostics(t.st.Buffer.Version(), nil)
		w.clearBufferUnnecessary(t.st.Buffer)
		t.syncGitEditorInlays()
		t.st.LineBackgrounds = nil
	}
	w.clearMatchingProblems(func(path string) bool { return owns(w.lspLanguageForPath(path)) })
}
