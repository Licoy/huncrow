package lsp

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

const semanticTestLegend = `{"tokenTypes":["type","function","operator","variable"],"tokenModifiers":[]}`

func TestDecodeSemanticTokens(t *testing.T) {
	kinds := []SemanticKind{SemanticType, SemanticFunction, SemanticNone, SemanticVariable}
	const text = "a😀b fn\r\n\r\n  T 变量\n"
	for _, enc := range []PosEncoding{PositionUTF8, PositionUTF16, PositionUTF32} {
		t.Run(string(enc), func(t *testing.T) {
			var data []uint32
			line, char := 0, 0
			for _, tok := range []struct {
				text string
				kind uint32
			}{{"b", 0}, {"fn", 1}, {"T", 0}, {"变量", 3}} {
				start := strings.Index(text, tok.text)
				from, to := OffsetToPosition(text, start, enc), OffsetToPosition(text, start+len(tok.text), enc)
				if from.Line != line {
					char = 0
				}
				data = append(data, uint32(from.Line-line), uint32(from.Character-char), uint32(to.Character-from.Character), tok.kind, 0)
				line, char = from.Line, from.Character
			}
			raw, err := json.Marshal(map[string]any{"data": data})
			if err != nil {
				t.Fatal(err)
			}
			tokens, err := decodeSemanticTokens(raw, kinds, text, enc)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, tok := range tokens {
				got = append(got, fmt.Sprint(text[tok.Start:tok.End], tok.Kind))
			}
			if want := []string{"b1", "fn2", "T1", "变量3"}; !slices.Equal(got, want) {
				t.Fatalf("tokens = %v, want %v", got, want)
			}
		})
	}
}

func TestDecodeSemanticTokensBounds(t *testing.T) {
	kinds := []SemanticKind{SemanticType, SemanticNone}
	tests := []struct {
		name, data string
		want       []Range
		fails      bool
	}{
		{name: "null", data: `null`},
		{name: "empty", data: `{"data":[]}`},
		{name: "clips at the line end", data: `{"data":[0,1,99,0,0]}`, want: []Range{{1, 3}}},
		{name: "drops past the end", data: `{"data":[0,0,1,0,0, 9,0,1,0,0]}`, want: []Range{{0, 1}}},
		{name: "drops overlaps", data: `{"data":[0,0,3,0,0, 0,1,1,0,0]}`, want: []Range{{0, 3}}},
		{name: "drops empty, unmapped and unknown types", data: `{"data":[0,0,0,0,0, 0,0,1,1,0, 0,1,1,7,0]}`},
		{name: "unmapped types keep positions", data: `{"data":[0,0,1,1,0, 1,1,1,0,0]}`, want: []Range{{5, 6}}},
		{name: "incomplete", data: `{"data":[0,0,1]}`, fails: true},
		{name: "negative", data: `{"data":[0,-1,1,0,0]}`, fails: true},
		{name: "out of range", data: `{"data":[4294967295,0,1,0,0]}`, fails: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tokens, err := decodeSemanticTokens(json.RawMessage(tc.data), kinds, "abc\ndef", PositionUTF16)
			if (err != nil) != tc.fails {
				t.Fatalf("error = %v, want failure %v", err, tc.fails)
			}
			var got []Range
			for _, tok := range tokens {
				got = append(got, tok.Range)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("ranges = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestManagerSemanticTokens(t *testing.T) {
	const text = "package main"
	tests := []struct {
		name, provider, method string
	}{
		{"missing", `null`, ""},
		{"neither", `{"legend":` + semanticTestLegend + `}`, ""},
		{"full", `{"legend":` + semanticTestLegend + `,"full":{"delta":true},"range":true}`, semanticTokensFullMethod},
		{"range only", `{"legend":` + semanticTestLegend + `,"full":false,"range":true}`, semanticTokensRangeMethod},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, "main.go")
			m, transcript := fakeManager(t, root, fakeConfig{
				Capabilities:   json.RawMessage(`{"semanticTokensProvider":` + tc.provider + `}`),
				SemanticTokens: json.RawMessage(`{"data":[0,0,7,2,0,0,8,4,3,0]}`),
			})
			m.Open(path, "go", 1, text)
			tokens, snapshot, err := m.SemanticTokens(t.Context(), path)
			if tc.method == "" {
				if !errors.Is(err, ErrUnsupported) {
					t.Fatalf("error = %v, want ErrUnsupported", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if want := []SemanticToken{{Range{8, 12}, SemanticVariable}}; snapshot != text || !reflect.DeepEqual(tokens, want) {
				t.Fatalf("tokens = %v for %q, want %v", tokens, snapshot, want)
			}
			requests := matchingEvents(t, transcript, tc.method)
			if len(requests) != 1 {
				t.Fatalf("%s requests = %d, want 1", tc.method, len(requests))
			}
			params := decodeParams[struct{ Range *protocolRange }](t, requests[0])
			if tc.method == semanticTokensRangeMethod {
				if params.Range == nil || *params.Range != (protocolRange{End: Position{Character: len(text)}}) {
					t.Fatalf("range = %+v, want the whole document", params.Range)
				}
			} else if params.Range != nil {
				t.Fatalf("full request carries range %+v", params.Range)
			}
		})
	}
}

func TestManagerSemanticTokensRetryable(t *testing.T) {
	for code, want := range map[int]bool{lspErrContentModified: true, lspErrServerCancelled: true, -32603: false} {
		root := t.TempDir()
		path := filepath.Join(root, "main.go")
		m, _ := fakeManager(t, root, fakeConfig{
			Capabilities:        json.RawMessage(`{"semanticTokensProvider":{"legend":` + semanticTestLegend + `,"full":true}}`),
			SemanticTokensError: &rpcError{Code: code, Message: "no"},
		})
		m.Open(path, "go", 1, "package main")
		if _, _, err := m.SemanticTokens(t.Context(), path); err == nil || SemanticTokensRetryable(err) != want {
			t.Errorf("code %d: retryable(%v) = %v, want %v", code, err, !want, want)
		}
	}
}

func TestManagerSemanticTokensRefresh(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "main.go")
	m, _ := fakeManager(t, root, fakeConfig{QueryEvents: [][]rpcMessage{{{
		Version: "2.0", ID: json.RawMessage(`"refresh"`), Method: semanticTokensRefreshMethod,
	}}}})
	refreshed := make(chan []string, 1)
	m.OnSemanticTokensRefresh(func(languages []string) { refreshed <- languages })
	m.Open(path, "go", 1, "package main")
	if _, err := m.Hover(t.Context(), path, 0); err != nil {
		t.Fatal(err)
	}
	select {
	case languages := <-refreshed:
		if !slices.Equal(languages, []string{"go", "javascript"}) {
			t.Fatalf("languages = %v", languages)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("refresh callback did not run")
	}
}

func TestBuiltinConfigurationYieldsToSettings(t *testing.T) {
	semantic := func(s *server, global map[string]any) any {
		return configurationSection(s.effectiveConfiguration(global), "gopls.semanticTokens")
	}
	off := map[string]any{"gopls": map[string]any{"semanticTokens": false, "staticcheck": true}}
	gopls := &server{spec: ServerSpec{Name: "gopls"}}
	if got := semantic(gopls, nil); got != true {
		t.Errorf("default = %v, want true", got)
	}
	if got := semantic(gopls, off); got != false {
		t.Errorf("with workspace settings = %v, want false", got)
	}
	gopls.settings = off
	if got := semantic(gopls, map[string]any{"gopls": map[string]any{"semanticTokens": true}}); got != false {
		t.Errorf("with the server's settings = %v, want false", got)
	}
	if got := (&server{spec: ServerSpec{Name: "pyright"}}).effectiveConfiguration(nil); got != nil {
		t.Errorf("other servers' default = %v, want none", got)
	}
}
