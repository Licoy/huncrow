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
	defs, refs, impls         []lsp.Location
	defErr, refErr, implErr   error
	defCalls, refCal, implCal int
}

func (f *fakeLocator) Definition(ctx context.Context, path string, offset int) ([]lsp.Location, error) {
	f.defCalls++
	return f.defs, f.defErr
}

func (f *fakeLocator) References(ctx context.Context, path string, offset int) ([]lsp.Location, error) {
	f.refCal++
	return f.refs, f.refErr
}

func (f *fakeLocator) Implementation(ctx context.Context, path string, offset int) ([]lsp.Location, error) {
	f.implCal++
	return f.impls, f.implErr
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
		kind         lookupKind
		loc          fakeLocator
		want         lookupResult
		defs, refs   int
		impls        int
		switchedOver bool
	}{
		{name: "definition elsewhere", loc: fakeLocator{defs: []lsp.Location{elsewhere}, refs: []lsp.Location{usage1}},
			want: lookupResult{locs: []lsp.Location{elsewhere}}, defs: 1},
		{name: "several definitions including self", loc: fakeLocator{defs: []lsp.Location{self, elsewhere}},
			want: lookupResult{locs: []lsp.Location{self, elsewhere}}, defs: 1},
		{name: "at declaration lists usages", loc: fakeLocator{defs: []lsp.Location{self}, refs: []lsp.Location{usage1, usage2, usage1}},
			want: lookupResult{locs: []lsp.Location{usage1, usage2}, kind: lookupUsages}, defs: 1, refs: 1, switchedOver: true},
		{name: "at declaration without usages", loc: fakeLocator{defs: []lsp.Location{self}},
			want: lookupResult{kind: lookupUsages}, defs: 1, refs: 1, switchedOver: true},
		{name: "no definition but usages", loc: fakeLocator{refs: []lsp.Location{usage1}},
			want: lookupResult{locs: []lsp.Location{usage1}, kind: lookupUsages}, defs: 1, refs: 1, switchedOver: true},
		{name: "nothing found keeps definition wording", loc: fakeLocator{},
			want: lookupResult{}, defs: 1, refs: 1, switchedOver: true},
		{name: "usages unsupported keeps definition", loc: fakeLocator{defs: []lsp.Location{self}, refErr: lsp.ErrUnsupported},
			want: lookupResult{locs: []lsp.Location{self}}, defs: 1, refs: 1, switchedOver: true},
		{name: "usages timeout", loc: fakeLocator{defs: []lsp.Location{self}, refErr: context.DeadlineExceeded},
			want: lookupResult{timedOut: true, kind: lookupUsages}, defs: 1, refs: 1, switchedOver: true},
		{name: "definition error skips usages", loc: fakeLocator{defErr: errors.New("boom")},
			want: lookupResult{err: errors.New("boom")}, defs: 1},
		{name: "usages only", kind: lookupUsages, loc: fakeLocator{defs: []lsp.Location{elsewhere}, refs: []lsp.Location{usage1}},
			want: lookupResult{locs: []lsp.Location{usage1}, kind: lookupUsages}, refs: 1},
		{name: "implementations", kind: lookupImplementation, loc: fakeLocator{defs: []lsp.Location{elsewhere}, impls: []lsp.Location{usage1, usage2, usage1}},
			want: lookupResult{locs: []lsp.Location{usage1, usage2}, kind: lookupImplementation}, impls: 1},
		{name: "implementation at the symbol itself", kind: lookupImplementation, loc: fakeLocator{impls: []lsp.Location{self}},
			want: lookupResult{locs: []lsp.Location{self}, kind: lookupImplementation}, impls: 1},
		{name: "no implementation does not fall back", kind: lookupImplementation, loc: fakeLocator{defs: []lsp.Location{elsewhere}, refs: []lsp.Location{usage1}},
			want: lookupResult{kind: lookupImplementation}, impls: 1},
		{name: "implementation unsupported", kind: lookupImplementation, loc: fakeLocator{implErr: lsp.ErrUnsupported},
			want: lookupResult{err: lsp.ErrUnsupported, kind: lookupImplementation}, impls: 1},
		{name: "implementation timeout", kind: lookupImplementation, loc: fakeLocator{implErr: context.DeadlineExceeded},
			want: lookupResult{timedOut: true, kind: lookupImplementation}, impls: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			switched := false
			got := lookupLocations(t.Context(), &tc.loc, fsutil.LocalStyle(), source, offset, tc.kind, func() { switched = true })
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("lookupLocations = %+v, want %+v", got, tc.want)
			}
			if tc.loc.defCalls != tc.defs || tc.loc.refCal != tc.refs {
				t.Errorf("calls = definition %d, references %d; want %d, %d", tc.loc.defCalls, tc.loc.refCal, tc.defs, tc.refs)
			}
			if tc.loc.implCal != tc.impls {
				t.Errorf("implementation calls = %d, want %d", tc.loc.implCal, tc.impls)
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
	if got := lookupLocations(ctx, loc, fsutil.LocalStyle(), "/a.go", 0, lookupDefinition, nil); !got.canceled {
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
	gen := s.begin(base, nil, 1, 1, 1, lookupUsages)
	s.tick(base.Add(definitionPendingDelay))
	if s.message != locales.LspUsagesPending() {
		t.Errorf("usages pending message = %q", s.message)
	}
	s.finishEmpty(gen, base.Add(time.Second), "", nil)
	if s.message != locales.LspNoUsages() {
		t.Errorf("usages empty message = %q", s.message)
	}

	gen = s.begin(base, nil, 1, 1, 1, lookupDefinition)
	s.tick(base.Add(definitionPendingDelay))
	if s.message != locales.LspDefinitionPending() {
		t.Errorf("definition pending message = %q", s.message)
	}
	s.switchToUsages(gen + 1)
	if s.kind != lookupDefinition || s.message != locales.LspDefinitionPending() {
		t.Errorf("stale switch changed state: kind=%d message=%q", s.kind, s.message)
	}
	s.switchToUsages(gen)
	if s.kind != lookupUsages || s.message != locales.LspUsagesPending() {
		t.Errorf("switch: kind=%d message=%q", s.kind, s.message)
	}
	s.finishTimeout(gen, base.Add(time.Second))
	if s.message != locales.LspUsagesTimeout() {
		t.Errorf("usages timeout message = %q", s.message)
	}
	s.clear()
	if s.kind != lookupDefinition {
		t.Error("clear kept usages wording")
	}

	s.showNoServer(base, nil, 1, 1, 1, lookupUsages)
	if s.message != locales.LspNoUsages() {
		t.Errorf("no server usages message = %q", s.message)
	}
	s.showNoServer(base, nil, 1, 1, 1, lookupDefinition)
	if s.message != locales.LspNoDefinition() {
		t.Errorf("no server definition message = %q", s.message)
	}
}
