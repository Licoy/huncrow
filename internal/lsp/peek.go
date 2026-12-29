package lsp

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
)

// PeekLocation is a value safe to share. Positions stay in server units
// until the user chooses this target and its current text is available.
type PeekLocation struct {
	Path       string
	Start, End Position
	Encoding   PosEncoding
}

// PeekDefinition requests only definitions, without reading target files.
func (m *Manager) PeekDefinition(ctx context.Context, path string, offset int) ([]PeekLocation, error) {
	raw, _, enc, err := m.query(ctx, path, offset, "textDocument/definition")
	if err != nil {
		return nil, err
	}
	return m.decodePeek(ctx, raw, enc)
}

// PeekImplementation requests implementations without reading target files.
func (m *Manager) PeekImplementation(ctx context.Context, path string, offset int) ([]PeekLocation, error) {
	raw, _, enc, err := m.query(ctx, path, offset, implementationMethod)
	if err != nil {
		return nil, err
	}
	return m.decodePeek(ctx, raw, enc)
}

func (m *Manager) decodePeek(ctx context.Context, raw json.RawMessage, enc PosEncoding) ([]PeekLocation, error) {
	items, err := decodeProtocolLocations(raw)
	if err != nil {
		return nil, err
	}
	style := m.pathStyle()
	var locs []PeekLocation
	for _, item := range items {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		path, span, err := item.destination(m.uriPath)
		if err != nil {
			return nil, err
		}
		a, b := span.Start, span.End
		if a.Line < 0 || a.Character < 0 || b.Character < 0 || b.Line < a.Line || b.Line == a.Line && b.Character < a.Character {
			return nil, fmt.Errorf("lsp: invalid location range for %q", path)
		}
		if !slices.ContainsFunc(locs, func(loc PeekLocation) bool {
			return loc.Start == a && loc.End == b && style.Equal(loc.Path, path)
		}) {
			locs = append(locs, PeekLocation{Path: path, Start: a, End: b, Encoding: enc})
		}
	}
	return locs, nil
}
