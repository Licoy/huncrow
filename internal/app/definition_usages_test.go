package app

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/lsp"
	"github.com/Licoy/huncrow/locales"
)

type fakeLocator struct {
	defs, refs       []lsp.Location
	defErr, refErr   error
	defCalls, refCal int
}

func (f *fakeLocator) Definition(ctx context.Context, path string, offset int) ([]lsp.Location, error) {
	f.defCalls++
	return f.defs, f.defErr
}

func (f *fakeLocator) References(ctx context.Context, path string, offset int) ([]lsp.Location, error) {
	f.refCal++
	return f.refs, f.refErr
}

func TestLookupLocations(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "a.go")
	other := filepath.Join(dir, "b.go")
	const offset = 12
	self := lsp.Location{Path: source, Range: lsp.Range{Start: 10, End: 14}}
	elsewhere := lsp.Location{Path: other, Range: lsp.Range{Start: 3, End: 7}}
	usage1 := lsp.Location{Path: other, Range: lsp.Range{Start: 40, End: 44}}
	usage2 := lsp.Location{Path: source, Range: lsp.Range{Start: 90, End: 94}}

	for _, tc := range []struct {
		name         string
		usagesOnly   bool
		loc          fakeLocator
		want         lookupResult
		defs, refs   int
		switchedOver bool
	}{
		{name: "definition elsewhere", loc: fakeLocator{defs: []lsp.Location{elsewhere}, refs: []lsp.Location{usage1}},
			want: lookupResult{locs: []lsp.Location{elsewhere}}, defs: 1},
		{name: "several definitions including self", loc: fakeLocator{defs: []lsp.Location{self, elsewhere}},
			want: lookupResult{locs: []lsp.Location{self, elsewhere}}, defs: 1},
		{name: "at declaration lists usages", loc: fakeLocator{defs: []lsp.Location{self}, refs: []lsp.Location{usage1, usage2, usage1}},
			want: lookupResult{locs: []lsp.Location{usage1, usage2}, usages: true}, defs: 1, refs: 1, switchedOver: true},
		{name: "at declaration without usages", loc: fakeLocator{defs: []lsp.Location{self}},
			want: lookupResult{usages: true}, defs: 1, refs: 1, switchedOver: true},
		{name: "no definition but usages", loc: fakeLocator{refs: []lsp.Location{usage1}},
			want: lookupResult{locs: []lsp.Location{usage1}, usages: true}, defs: 1, refs: 1, switchedOver: true},
		{name: "nothing found keeps definition wording", loc: fakeLocator{},
			want: lookupResult{}, defs: 1, refs: 1, switchedOver: true},
		{name: "usages unsupported keeps definition", loc: fakeLocator{defs: []lsp.Location{self}, refErr: lsp.ErrUnsupported},
			want: lookupResult{locs: []lsp.Location{self}}, defs: 1, refs: 1, switchedOver: true},
		{name: "usages timeout", loc: fakeLocator{defs: []lsp.Location{self}, refErr: context.DeadlineExceeded},
			want: lookupResult{timedOut: true, usages: true}, defs: 1, refs: 1, switchedOver: true},
		{name: "definition error skips usages", loc: fakeLocator{defErr: errors.New("boom")},
			want: lookupResult{err: errors.New("boom")}, defs: 1},
		{name: "usages only", usagesOnly: true, loc: fakeLocator{defs: []lsp.Location{elsewhere}, refs: []lsp.Location{usage1}},
			want: lookupResult{locs: []lsp.Location{usage1}, usages: true}, refs: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			switched := false
			got := lookupLocations(t.Context(), &tc.loc, fsutil.LocalStyle(), source, offset, tc.usagesOnly, func() { switched = true })
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("lookupLocations = %+v, want %+v", got, tc.want)
			}
			if tc.loc.defCalls != tc.defs || tc.loc.refCal != tc.refs {
				t.Errorf("calls = definition %d, references %d; want %d, %d", tc.loc.defCalls, tc.loc.refCal, tc.defs, tc.refs)
			}
			if switched != tc.switchedOver {
				t.Errorf("onUsages called = %t, want %t", switched, tc.switchedOver)
			}
		})
	}
}

func TestLookupLocationsCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	loc := &fakeLocator{defErr: context.Canceled}
	if got := lookupLocations(ctx, loc, fsutil.LocalStyle(), "/a.go", 0, false, nil); !got.canceled {
		t.Errorf("lookupLocations after cancel = %+v, want canceled", got)
	}
	if loc.refCal != 0 {
		t.Errorf("references calls = %d after cancel, want 0", loc.refCal)
	}
}

func TestAtDeclaration(t *testing.T) {
	style := fsutil.LocalStyle()
	path := filepath.Join(t.TempDir(), "a.go")
	at := func(p string, start, end int) []lsp.Location {
		return []lsp.Location{{Path: p, Range: lsp.Range{Start: start, End: end}}}
	}
	for _, tc := range []struct {
		name   string
		offset int
		locs   []lsp.Location
		want   bool
	}{
		{"empty", 5, nil, true},
		{"inside", 5, at(path, 3, 8), true},
		{"at end", 8, at(path, 3, 8), true},
		{"before", 2, at(path, 3, 8), false},
		{"other file", 5, at(path+"x", 3, 8), false},
		{"two targets", 5, append(at(path, 3, 8), at(path, 20, 25)...), false},
	} {
		if got := atDeclaration(style, path, tc.offset, tc.locs); got != tc.want {
			t.Errorf("%s: atDeclaration = %t, want %t", tc.name, got, tc.want)
		}
	}
}

func TestDefStateUsagesWording(t *testing.T) {
	base := time.Unix(100, 0)
	var s defState
	gen := s.begin(base, nil, 1, 1, 1, true)
	s.tick(base.Add(definitionPendingDelay))
	if s.message != locales.LspUsagesPending() {
		t.Errorf("usages pending message = %q", s.message)
	}
	s.finishEmpty(gen, base.Add(time.Second), "", nil)
	if s.message != locales.LspNoUsages() {
		t.Errorf("usages empty message = %q", s.message)
	}

	gen = s.begin(base, nil, 1, 1, 1, false)
	s.tick(base.Add(definitionPendingDelay))
	if s.message != locales.LspDefinitionPending() {
		t.Errorf("definition pending message = %q", s.message)
	}
	s.switchToUsages(gen + 1)
	if s.usages || s.message != locales.LspDefinitionPending() {
		t.Errorf("stale switch changed state: usages=%t message=%q", s.usages, s.message)
	}
	s.switchToUsages(gen)
	if !s.usages || s.message != locales.LspUsagesPending() {
		t.Errorf("switch: usages=%t message=%q", s.usages, s.message)
	}
	s.finishTimeout(gen, base.Add(time.Second))
	if s.message != locales.LspUsagesTimeout() {
		t.Errorf("usages timeout message = %q", s.message)
	}
	s.clear()
	if s.usages {
		t.Error("clear kept usages wording")
	}

	s.showNoServer(base, nil, 1, 1, 1, true)
	if s.message != locales.LspNoUsages() {
		t.Errorf("no server usages message = %q", s.message)
	}
	s.showNoServer(base, nil, 1, 1, 1, false)
	if s.message != locales.LspNoDefinition() {
		t.Errorf("no server definition message = %q", s.message)
	}
}
