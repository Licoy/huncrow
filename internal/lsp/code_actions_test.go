package lsp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	codeActionCapabilities        = `{"codeActionProvider":true,"textDocumentSync":2}`
	codeActionResolveCapabilities = `{"codeActionProvider":{"codeActionKinds":["quickfix","refactor","source.organizeImports"],"resolveProvider":true},"textDocumentSync":2}`
)

func TestCodeActionSupportAndCapabilities(t *testing.T) {
	for _, tc := range []struct {
		name, caps         string
		supported, resolve bool
	}{
		{"omitted", `{"textDocumentSync":2}`, false, false},
		{"false", `{"codeActionProvider":false,"textDocumentSync":2}`, false, false},
		{"true", codeActionCapabilities, true, false},
		{"options without resolve", `{"codeActionProvider":{"codeActionKinds":["quickfix"]},"textDocumentSync":2}`, true, false},
		{"options with resolve", codeActionResolveCapabilities, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			m, transcript := fakeManager(t, root, fakeConfig{
				Capabilities: json.RawMessage(tc.caps),
				CodeActions:  json.RawMessage(`[]`),
			})
			const path = "main.go"
			if got := m.CodeActionSupport(path); got != (CodeActionSupport{}) {
				t.Fatalf("unopened support = %+v, want zero", got)
			}
			m.Open(path, "go", 1, "package main")
			managerReady(t, m)
			want := CodeActionSupport{Server: true, Ready: true, Supported: tc.supported, Resolve: tc.resolve}
			if got := m.CodeActionSupport(filepath.Join(root, path)); got != want {
				t.Errorf("CodeActionSupport = %+v, want %+v", got, want)
			}

			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			res, err := m.CodeActions(ctx, path, Range{0, 7}, CodeActionOptions{})
			if tc.supported {
				if err != nil || res.Text != "package main" || len(res.Actions) != 0 {
					t.Errorf("CodeActions = %+v, %v, want empty result", res, err)
				}
			} else if !errors.Is(err, ErrUnsupported) {
				t.Errorf("CodeActions error = %v, want ErrUnsupported", err)
			}

			lazy := CodeAction{Title: "Lazy", raw: json.RawMessage(`{"title":"Lazy","data":{"id":1}}`), hasData: true}
			_, err = m.ResolveCodeAction(ctx, path, lazy)
			if tc.resolve {
				if err != nil {
					t.Errorf("ResolveCodeAction error = %v, want nil", err)
				}
			} else if !errors.Is(err, ErrUnsupported) {
				t.Errorf("ResolveCodeAction error = %v, want ErrUnsupported", err)
			}

			if _, err := m.Hover(ctx, path, 0); err != nil {
				t.Fatal(err)
			}
			if got := len(matchingEvents(t, transcript, codeActionMethod)); (got == 1) != tc.supported {
				t.Errorf("codeAction requests = %d, supported = %t", got, tc.supported)
			}
			if got := len(matchingEvents(t, transcript, codeActionResolveMethod)); (got == 1) != tc.resolve {
				t.Errorf("codeAction/resolve requests = %d, resolve = %t", got, tc.resolve)
			}
		})
	}
}

func TestCodeActionSupportWhileStartingAndAfterCrash(t *testing.T) {
	root := t.TempDir()
	gate := filepath.Join(root, "init-gate")
	m, transcript := fakeManager(t, root, fakeConfig{
		Gate:         gate,
		Capabilities: json.RawMessage(codeActionResolveCapabilities),
		CrashAt:      1,
	})
	defer testFile(t, gate)
	const path = "main.go"
	m.Open(path, "go", 1, "package main")
	waitFor(t, 5*time.Second, "initialize", func() bool {
		return len(matchingEvents(t, transcript, "initialize")) == 1
	})
	if got := m.CodeActionSupport(path); got != (CodeActionSupport{Server: true}) {
		t.Fatalf("starting support = %+v, want {Server:true}", got)
	}
	testFile(t, gate)
	managerReady(t, m)
	m.SetStartGuard(func() error { return errors.New("block restart") })
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, err := m.CodeActions(ctx, path, Range{0, 0}, CodeActionOptions{}); err == nil {
		t.Fatal("expected crash error")
	}
	waitFor(t, 5*time.Second, "crashed", func() bool { return m.Status()[0].State == Crashed })
	if got := m.CodeActionSupport(path); got != (CodeActionSupport{}) {
		t.Errorf("crashed support = %+v, want zero", got)
	}
}

func TestCodeActionsLosslessIntegerDiagnosticRoundTrip(t *testing.T) {
	for _, mode := range []string{"pull", "push"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, "app.go")
			const source = "foo + bar"

			cfg := fakeConfig{
				CodeActions: json.RawMessage(`[]`),
			}
			if mode == "pull" {
				cfg.Capabilities = json.RawMessage(`{
					"diagnosticProvider": {"identifier": "typescript", "interFileDependencies": true},
					"codeActionProvider": {"resolveProvider": true},
					"textDocumentSync": 2
				}`)
				cfg.PullDiagnostics = []fakePullResponse{{
					Result: json.RawMessage(`{
						"kind": "full",
						"resultId": "ts-1",
						"items": [
							{
								"range": {"start":{"line":0,"character":0},"end":{"line":0,"character":3}},
								"severity": 1,
								"code": 2304,
								"source": "ts",
								"message": "Cannot find name 'foo'.",
								"tags": [1],
								"data": {"fixId": "addImport", "symbolId": 99}
							},
							{
								"range": {"start":{"line":0,"character":6},"end":{"line":0,"character":9}},
								"severity": 2,
								"code": 6133,
								"source": "ts",
								"message": "'bar' is declared but never read."
							}
						]
					}`),
				}}
			} else {
				cfg.Capabilities = json.RawMessage(codeActionCapabilities)
			}

			m, transcript := fakeManager(t, root, cfg)
			diags := captureDiagnostics(m)
			m.Open(path, "go", 1, source)
			managerReady(t, m)

			if mode == "push" {
				m.mu.Lock()
				s, session := m.servers[0], m.servers[0].session
				m.mu.Unlock()
				params, err := json.Marshal(map[string]any{
					"uri":     fileURI(path),
					"version": 1,
					"diagnostics": []json.RawMessage{
						json.RawMessage(`{
							"range": {"start":{"line":0,"character":0},"end":{"line":0,"character":3}},
							"severity": 1,
							"code": 2304,
							"source": "ts",
							"message": "Cannot find name 'foo'.",
							"tags": [1],
							"data": {"fixId": "addImport", "symbolId": 99}
						}`),
						json.RawMessage(`{
							"range": {"start":{"line":0,"character":6},"end":{"line":0,"character":9}},
							"severity": 2,
							"code": 6133,
							"source": "ts",
							"message": "'bar' is declared but never read."
						}`),
					},
				})
				if err != nil {
					t.Fatal(err)
				}
				m.notification(s, session, "textDocument/publishDiagnostics", params)
			}
			receiveDiag(t, diags)

			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()

			// 1. Cursor at end boundary of "foo" (byte 3): must overlap diagnostic 2304, NOT 6133.
			if _, err := m.CodeActions(ctx, path, Range{Start: 3, End: 3}, CodeActionOptions{
				Only:        []string{"quickfix"},
				TriggerKind: CodeActionTriggerInvoked,
			}); err != nil {
				t.Fatal(err)
			}

			// 2. Cursor in the gap between foo and bar (byte 4..5): must send empty array [], NOT null.
			if _, err := m.CodeActions(ctx, path, Range{Start: 4, End: 5}, CodeActionOptions{}); err != nil {
				t.Fatal(err)
			}

			reqs := matchingEvents(t, transcript, codeActionMethod)
			if len(reqs) != 2 {
				t.Fatalf("codeAction requests = %d, want 2", len(reqs))
			}

			// Inspect exact wire JSON of request 1: code MUST remain integer 2304, NOT "2304"!
			var req1 struct {
				TextDocument struct{ URI string } `json:"textDocument"`
				Range        protocolRange        `json:"range"`
				Context      struct {
					Diagnostics []struct {
						Range    protocolRange   `json:"range"`
						Severity int             `json:"severity"`
						Code     json.RawMessage `json:"code"`
						Source   string          `json:"source"`
						Message  string          `json:"message"`
						Tags     []int           `json:"tags"`
						Data     json.RawMessage `json:"data"`
					} `json:"diagnostics"`
					Only        []string `json:"only"`
					TriggerKind int      `json:"triggerKind"`
				} `json:"context"`
			}
			if err := json.Unmarshal(reqs[0].Params, &req1); err != nil {
				t.Fatal(err)
			}
			if req1.TextDocument.URI != fileURI(path) {
				t.Errorf("uri = %q, want %q", req1.TextDocument.URI, fileURI(path))
			}
			if !slices.Equal(req1.Context.Only, []string{"quickfix"}) || req1.Context.TriggerKind != CodeActionTriggerInvoked {
				t.Errorf("context only=%v triggerKind=%d", req1.Context.Only, req1.Context.TriggerKind)
			}
			if len(req1.Context.Diagnostics) != 1 {
				t.Fatalf("overlapping diagnostics = %d, want 1 (%s)", len(req1.Context.Diagnostics), reqs[0].Params)
			}
			d := req1.Context.Diagnostics[0]
			if string(d.Code) != "2304" {
				t.Fatalf("diagnostic code wire JSON = %s, want raw integer 2304 (not string)", d.Code)
			}
			if d.Severity != 1 || d.Source != "ts" || d.Message != "Cannot find name 'foo'." || !slices.Equal(d.Tags, []int{1}) {
				t.Errorf("diagnostic fields = %+v", d)
			}
			assertConfigurationJSON(t, d.Data, `{"fixId":"addImport","symbolId":99}`)

			// Inspect request 2: diagnostics must be [] (never null).
			var req2 struct {
				Context struct {
					Diagnostics json.RawMessage `json:"diagnostics"`
				} `json:"context"`
			}
			if err := json.Unmarshal(reqs[1].Params, &req2); err != nil {
				t.Fatal(err)
			}
			if string(req2.Context.Diagnostics) != "[]" {
				t.Errorf("non-overlapping diagnostics wire JSON = %s, want []", req2.Context.Diagnostics)
			}
		})
	}
}

func TestCodeActionsFilteringPreferredOrderingAndLegacyCommands(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "main.go")

	rawResponse := `[
		{"title": "Disabled fix", "kind": "quickfix", "disabled": {"reason": "no fix available"}},
		{"title": "Regular A", "kind": "quickfix", "data": {"id": "a"}},
		{"title": "Preferred 1", "kind": "quickfix", "isPreferred": true, "data": {"id": "p1"}},
		{"title": "Legacy Command", "command": "ts.applyFix", "arguments": [1, "two"]},
		{"title": "Command Action", "kind": "refactor", "command": {"title": "Run", "command": "ts.refactor", "arguments": [{"k":"v"}]}},
		{"title": "Preferred 2", "kind": "source.organizeImports", "isPreferred": true, "data": {"id": "p2"}}
	]`
	m, _ := fakeManager(t, root, fakeConfig{
		Capabilities: json.RawMessage(codeActionResolveCapabilities),
		CodeActions:  json.RawMessage(rawResponse),
	})
	m.Open(path, "go", 1, "package main")

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	res, err := m.CodeActions(ctx, path, Range{0, 7}, CodeActionOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var titles []string
	for _, a := range res.Actions {
		titles = append(titles, a.Title)
	}
	wantTitles := []string{"Preferred 1", "Preferred 2", "Regular A", "Legacy Command", "Command Action"}
	if !slices.Equal(titles, wantTitles) {
		t.Fatalf("action order = %v, want %v", titles, wantTitles)
	}
	if !res.Actions[0].IsPreferred || !res.Actions[0].NeedsResolve() {
		t.Errorf("Preferred 1 = %+v, want IsPreferred && NeedsResolve", res.Actions[0])
	}
	legacy := res.Actions[3]
	if legacy.Command == nil || legacy.Command.Command != "ts.applyFix" || legacy.Command.Title != "Legacy Command" {
		t.Errorf("legacy command = %+v", legacy.Command)
	}
	if string(legacy.Command.Arguments) != `[1,"two"]` {
		t.Errorf("legacy command args = %s, want [1,\"two\"]", legacy.Command.Arguments)
	}
	if legacy.NeedsResolve() {
		t.Error("legacy Command must not report NeedsResolve")
	}
	cmdAction := res.Actions[4]
	if cmdAction.Command == nil || cmdAction.Command.Command != "ts.refactor" || cmdAction.NeedsResolve() {
		t.Errorf("command-only CodeAction = %+v, want command and NeedsResolve=false", cmdAction)
	}
}

func TestCodeActionsWorkspaceEditChangesAndDocumentChanges(t *testing.T) {
	t.Run("changes across open and disk files with UTF-16", func(t *testing.T) {
		root := t.TempDir()
		srcPath := filepath.Join(root, "src.go")
		openOther := filepath.Join(root, "other.go")
		diskPath := filepath.Join(root, "disk.go")
		if err := os.WriteFile(diskPath, []byte("hello world"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(openOther, []byte("stale disk"), 0600); err != nil {
			t.Fatal(err)
		}

		// src text: "a😀z" -> 'a'=0..1 (UTF-16 0..1), '😀'=1..5 (UTF-16 1..3), 'z'=5..6 (UTF-16 3..4)
		response := fmt.Sprintf(`[{
			"title": "Add import and update files",
			"kind": "quickfix",
			"isPreferred": true,
			"edit": {
				"changes": {
					%q: [
						{"range":{"start":{"line":0,"character":3},"end":{"line":0,"character":4}},"newText":"Z"},
						{"range":{"start":{"line":0,"character":0},"end":{"line":0,"character":0}},"newText":"import \"x\"\n"}
					],
					%q: [
						{"range":{"start":{"line":0,"character":0},"end":{"line":0,"character":4}},"newText":"live"}
					],
					%q: [
						{"range":{"start":{"line":0,"character":6},"end":{"line":0,"character":11}},"newText":"tsgo"}
					]
				}
			}
		}]`, fileURI(srcPath), fileURI(openOther), fileURI(diskPath))

		m, _ := fakeManager(t, root, fakeConfig{
			Capabilities: json.RawMessage(codeActionCapabilities),
			CodeActions:  json.RawMessage(response),
		})
		m.Open(srcPath, "go", 1, "a😀z")
		m.Open(openOther, "go", 1, "open text")

		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		res, err := m.CodeActions(ctx, srcPath, Range{0, 6}, CodeActionOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Actions) != 1 || res.Actions[0].Edit == nil {
			t.Fatalf("actions = %+v", res.Actions)
		}
		if res.Actions[0].NeedsResolve() {
			t.Error("action with edit should not report NeedsResolve")
		}
		byPath := make(map[string]FileEdit)
		for _, fe := range res.Actions[0].Edit.Files {
			byPath[fe.Path] = fe
		}
		if got := byPath[srcPath]; got.Text != "a😀z" || !slices.Equal(got.Edits, []TextEdit{{0, 0, "import \"x\"\n"}, {5, 6, "Z"}}) {
			t.Errorf("src FileEdit = %+v", got)
		}
		if got := byPath[openOther]; got.Text != "open text" || !slices.Equal(got.Edits, []TextEdit{{0, 4, "live"}}) {
			t.Errorf("openOther FileEdit = %+v, want open buffer text (not disk)", got)
		}
		if got := byPath[diskPath]; got.Text != "hello world" || !slices.Equal(got.Edits, []TextEdit{{6, 11, "tsgo"}}) {
			t.Errorf("disk FileEdit = %+v", got)
		}
	})

	t.Run("documentChanges merges same file and supports AnnotatedTextEdit", func(t *testing.T) {
		root := t.TempDir()
		path := filepath.Join(root, "doc.go")
		response := fmt.Sprintf(`[{
			"title": "DocumentChanges fix",
			"kind": "quickfix",
			"edit": {
				"documentChanges": [
					{
						"textDocument": {"uri": %q, "version": 1},
						"edits": [{"range":{"start":{"line":0,"character":4},"end":{"line":0,"character":7}},"newText":"bar","annotationId":"a1"}]
					},
					{
						"textDocument": {"uri": %q, "version": null},
						"edits": [{"range":{"start":{"line":0,"character":0},"end":{"line":0,"character":3}},"newText":"let"}]
					}
				]
			}
		}]`, fileURI(path), fileURI(path))

		m, _ := fakeManager(t, root, fakeConfig{
			Capabilities: json.RawMessage(codeActionCapabilities),
			CodeActions:  json.RawMessage(response),
		})
		m.Open(path, "go", 1, "var foo")
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		res, err := m.CodeActions(ctx, path, Range{0, 7}, CodeActionOptions{})
		if err != nil {
			t.Fatal(err)
		}
		files := res.Actions[0].Edit.Files
		if len(files) != 1 || files[0].Path != path || !slices.Equal(files[0].Edits, []TextEdit{{0, 3, "let"}, {4, 7, "bar"}}) {
			t.Fatalf("merged documentChanges = %+v", files)
		}
	})

	t.Run("rejects unsupported resource operations", func(t *testing.T) {
		for _, op := range []struct {
			kind    string
			payload string
		}{
			{"create", `{"kind":"create","uri":"file:///tmp/new.ts"}`},
			{"rename", `{"kind":"rename","oldUri":"file:///tmp/a.ts","newUri":"file:///tmp/b.ts"}`},
			{"delete", `{"kind":"delete","uri":"file:///tmp/old.ts"}`},
		} {
			t.Run(op.kind, func(t *testing.T) {
				root := t.TempDir()
				path := filepath.Join(root, "main.go")
				response := fmt.Sprintf(`[{"title":"Op","kind":"refactor","edit":{"documentChanges":[%s]}}]`, op.payload)
				m, _ := fakeManager(t, root, fakeConfig{
					Capabilities: json.RawMessage(codeActionCapabilities),
					CodeActions:  json.RawMessage(response),
				})
				m.Open(path, "go", 1, "x")
				ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				defer cancel()
				_, err := m.CodeActions(ctx, path, Range{0, 1}, CodeActionOptions{})
				if err == nil || !strings.Contains(err.Error(), "unsupported workspace edit resource operation") || !strings.Contains(err.Error(), op.kind) {
					t.Fatalf("CodeActions(%s) err = %v, want explicit unsupported resource op error", op.kind, err)
				}
			})
		}
	})

	t.Run("rejects overlapping edits and stale version", func(t *testing.T) {
		root := t.TempDir()
		path := filepath.Join(root, "overlap.go")
		overlapResp := fmt.Sprintf(`[{
			"title": "Bad",
			"edit": {"changes": {%q: [
				{"range":{"start":{"line":0,"character":0},"end":{"line":0,"character":4}},"newText":"a"},
				{"range":{"start":{"line":0,"character":2},"end":{"line":0,"character":5}},"newText":"b"}
			]}}
		}]`, fileURI(path))
		m, _ := fakeManager(t, root, fakeConfig{
			Capabilities: json.RawMessage(codeActionCapabilities),
			CodeActions:  json.RawMessage(overlapResp),
		})
		m.Open(path, "go", 1, "hello")
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		if _, err := m.CodeActions(ctx, path, Range{0, 5}, CodeActionOptions{}); err == nil || !strings.Contains(err.Error(), "overlapping") {
			t.Fatalf("overlapping edits err = %v, want overlapping error", err)
		}

		// Stale version in documentChanges for an open document.
		staleResp := fmt.Sprintf(`[{
			"title": "Stale",
			"edit": {"documentChanges": [{
				"textDocument": {"uri": %q, "version": 99},
				"edits": [{"range":{"start":{"line":0,"character":0},"end":{"line":0,"character":1}},"newText":"x"}]
			}]}
		}]`, fileURI(path))
		m2, _ := fakeManager(t, root, fakeConfig{
			Capabilities: json.RawMessage(codeActionCapabilities),
			CodeActions:  json.RawMessage(staleResp),
		})
		m2.Open(path, "go", 1, "hello")
		if _, err := m2.CodeActions(ctx, path, Range{0, 5}, CodeActionOptions{}); err == nil || !strings.Contains(err.Error(), "version 99") {
			t.Fatalf("stale version err = %v, want version mismatch error", err)
		}
	})

	t.Run("WSL URI mapping in decodeWorkspaceEdit", func(t *testing.T) {
		m := NewManager(t.TempDir(), nil, nil)
		cleanupManager(t, m)
		winPath := `\\wsl.localhost\Ubuntu\home\dev\app.ts`
		editJSON := json.RawMessage(`{
			"changes": {
				"file:///home/dev/app.ts": [
					{"range":{"start":{"line":0,"character":0},"end":{"line":0,"character":3}},"newText":"bar"}
				]
			}
		}`)
		source := editSourceSnapshot{path: winPath, version: 1, text: "foo", valid: true}
		got, err := m.decodeWorkspaceEdit(t.Context(), editJSON, PositionUTF16, "Ubuntu", source)
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Files) != 1 || got.Files[0].Path != winPath || got.Files[0].Text != "foo" || !slices.Equal(got.Files[0].Edits, []TextEdit{{0, 3, "bar"}}) {
			t.Fatalf("WSL WorkspaceEdit = %+v", got)
		}
	})
}

func TestResolveCodeAction(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "resolve.go")
	lazyAction := `{"title":"Add import from './foo'","kind":"quickfix","isPreferred":true,"data":{"fixId":"import","code":2304}}`
	resolvedAction := fmt.Sprintf(`{
		"title": "Add import from './foo'",
		"kind": "quickfix",
		"isPreferred": true,
		"edit": {
			"changes": {
				%q: [{"range":{"start":{"line":0,"character":0},"end":{"line":0,"character":0}},"newText":"import { foo } from './foo';\n"}]
			}
		}
	}`, fileURI(path))

	m, transcript := fakeManager(t, root, fakeConfig{
		Capabilities:      json.RawMessage(codeActionResolveCapabilities),
		CodeActions:       json.RawMessage("[" + lazyAction + "]"),
		CodeActionResolve: json.RawMessage(resolvedAction),
	})
	m.Open(path, "go", 1, "foo()")

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	res, err := m.CodeActions(ctx, path, Range{0, 3}, CodeActionOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Actions) != 1 || !res.Actions[0].NeedsResolve() || res.Actions[0].Edit != nil {
		t.Fatalf("initial lazy action = %+v", res.Actions)
	}

	resolved, err := m.ResolveCodeAction(ctx, path, res.Actions[0])
	if err != nil {
		t.Fatal(err)
	}
	if resolved.NeedsResolve() || resolved.Edit == nil || len(resolved.Edit.Files) != 1 {
		t.Fatalf("resolved action = %+v", resolved)
	}
	wantEdits := []TextEdit{{0, 0, "import { foo } from './foo';\n"}}
	if got := resolved.Edit.Files[0]; got.Path != path || got.Text != "foo()" || !slices.Equal(got.Edits, wantEdits) {
		t.Errorf("resolved FileEdit = %+v", got)
	}

	// Verify exact original CodeAction JSON (including data) was sent to codeAction/resolve.
	resolveReqs := matchingEvents(t, transcript, codeActionResolveMethod)
	if len(resolveReqs) != 1 {
		t.Fatalf("resolve requests = %d, want 1", len(resolveReqs))
	}
	assertConfigurationJSON(t, resolveReqs[0].Params, lazyAction)

	// Resolving a legacy Command (no raw CodeAction payload) returns it unchanged.
	legacy := CodeAction{Title: "Cmd", Command: &Command{Title: "Cmd", Command: "run"}}
	unchanged, err := m.ResolveCodeAction(ctx, path, legacy)
	if err != nil || unchanged.Command == nil || unchanged.Command.Command != "run" {
		t.Fatalf("ResolveCodeAction(legacy) = %+v, %v", unchanged, err)
	}
}

func TestExecuteCommandAndWorkspaceApplyEdit(t *testing.T) {
	t.Run("applies edit and allows nested RPC without deadlocking", func(t *testing.T) {
		root := t.TempDir()
		path := filepath.Join(root, "cmd.go")
		applyParams := fmt.Sprintf(`{
			"label": "Organize Imports",
			"edit": {
				"changes": {
					%q: [{"range":{"start":{"line":0,"character":0},"end":{"line":0,"character":3}},"newText":"bar"}]
				}
			}
		}`, fileURI(path))

		m, transcript := fakeManager(t, root, fakeConfig{
			Capabilities:            json.RawMessage(codeActionCapabilities),
			ExecuteCommandApplyEdit: json.RawMessage(applyParams),
		})
		m.Open(path, "go", 1, "foo")
		managerReady(t, m)

		var gotLabel string
		var gotEdit WorkspaceEdit
		var hoverErr error
		m.OnApplyEdit(func(label string, edit WorkspaceEdit) (bool, string) {
			gotLabel, gotEdit = label, edit
			// Nested RPC inside OnApplyEdit must not deadlock readLoop.
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_, hoverErr = m.Hover(ctx, path, 0)
			if hoverErr != nil {
				return false, hoverErr.Error()
			}
			return true, ""
		})

		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		err := m.ExecuteCommand(ctx, path, Command{
			Title:     "Organize Imports",
			Command:   "ts.organizeImports",
			Arguments: json.RawMessage(`["arg1",2]`),
		})
		if err != nil {
			t.Fatalf("ExecuteCommand error: %v", err)
		}
		if hoverErr != nil {
			t.Fatalf("nested Hover inside OnApplyEdit failed: %v", hoverErr)
		}
		if gotLabel != "Organize Imports" || len(gotEdit.Files) != 1 || gotEdit.Files[0].Path != path || !slices.Equal(gotEdit.Files[0].Edits, []TextEdit{{0, 3, "bar"}}) {
			t.Fatalf("OnApplyEdit received label=%q edit=%+v", gotLabel, gotEdit)
		}

		// Verify workspace/executeCommand arguments and workspace/applyEdit reply.
		execReqs := matchingEvents(t, transcript, executeCommandMethod)
		if len(execReqs) != 1 {
			t.Fatalf("executeCommand requests = %d, want 1", len(execReqs))
		}
		assertConfigurationJSON(t, execReqs[0].Params, `{"command":"ts.organizeImports","arguments":["arg1",2]}`)

		responses := matchingEvents(t, transcript, fakeServerResponse)
		if len(responses) != 1 {
			t.Fatalf("applyEdit responses = %d, want 1", len(responses))
		}
		reply := decodeParams[rpcMessage](t, responses[0])
		if reply.Error != nil {
			t.Fatalf("applyEdit reply error = %v", reply.Error)
		}
		assertConfigurationJSON(t, reply.Result, `{"applied":true}`)
	})

	t.Run("reports rejection reason from handler", func(t *testing.T) {
		root := t.TempDir()
		path := filepath.Join(root, "reject.go")
		applyParams := fmt.Sprintf(`{
			"label": "Fix",
			"edit": {"changes": {%q: [{"range":{"start":{"line":0,"character":0},"end":{"line":0,"character":1}},"newText":"y"}]}}
		}`, fileURI(path))
		m, transcript := fakeManager(t, root, fakeConfig{
			Capabilities:            json.RawMessage(codeActionCapabilities),
			ExecuteCommandApplyEdit: json.RawMessage(applyParams),
		})
		m.Open(path, "go", 1, "x")
		managerReady(t, m)
		m.OnApplyEdit(func(label string, edit WorkspaceEdit) (bool, string) {
			return false, "document changed"
		})
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		if err := m.ExecuteCommand(ctx, path, Command{Command: "ts.fix"}); err != nil {
			t.Fatal(err)
		}
		responses := matchingEvents(t, transcript, fakeServerResponse)
		if len(responses) != 1 {
			t.Fatalf("responses = %d, want 1", len(responses))
		}
		reply := decodeParams[rpcMessage](t, responses[0])
		assertConfigurationJSON(t, reply.Result, `{"applied":false,"failureReason":"document changed"}`)
	})

	t.Run("rejects unsupported resource op in workspace/applyEdit before calling handler", func(t *testing.T) {
		root := t.TempDir()
		path := filepath.Join(root, "badop.go")
		applyParams := `{"label":"Delete","edit":{"documentChanges":[{"kind":"delete","uri":"file:///tmp/x.ts"}]}}`
		m, transcript := fakeManager(t, root, fakeConfig{
			Capabilities:            json.RawMessage(codeActionCapabilities),
			ExecuteCommandApplyEdit: json.RawMessage(applyParams),
		})
		m.Open(path, "go", 1, "x")
		managerReady(t, m)
		called := false
		m.OnApplyEdit(func(label string, edit WorkspaceEdit) (bool, string) {
			called = true
			return true, ""
		})
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		if err := m.ExecuteCommand(ctx, path, Command{Command: "ts.delete"}); err != nil {
			t.Fatal(err)
		}
		if called {
			t.Error("OnApplyEdit was called for unsupported resource operation")
		}
		responses := matchingEvents(t, transcript, fakeServerResponse)
		if len(responses) != 1 {
			t.Fatalf("responses = %d, want 1", len(responses))
		}
		reply := decodeParams[rpcMessage](t, responses[0])
		var res struct {
			Applied       bool   `json:"applied"`
			FailureReason string `json:"failureReason"`
		}
		if err := json.Unmarshal(reply.Result, &res); err != nil {
			t.Fatal(err)
		}
		if res.Applied || !strings.Contains(res.FailureReason, "unsupported workspace edit resource operation") {
			t.Errorf("applyEdit reply = %+v, want applied=false with unsupported resource op reason", res)
		}
	})
}

func TestCodeActionsRejectsInvalidRange(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "range.go")
	m, transcript := fakeManager(t, root, fakeConfig{Capabilities: json.RawMessage(codeActionCapabilities)})
	m.Open(path, "go", 1, "abc")
	managerReady(t, m)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for _, span := range []Range{{-1, 0}, {2, 1}, {0, 4}} {
		if _, err := m.CodeActions(ctx, path, span, CodeActionOptions{}); err == nil {
			t.Errorf("CodeActions(%+v) succeeded, want error", span)
		}
	}
	if _, err := m.Hover(ctx, path, 0); err != nil {
		t.Fatal(err)
	}
	if count := len(matchingEvents(t, transcript, codeActionMethod)); count != 0 {
		t.Errorf("invalid range sent %d requests, want 0", count)
	}
}

func TestCodeActionKindSupportAndOrganizeImportsFiltering(t *testing.T) {
	t.Run("advertised codeActionKinds capability checks", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			caps string
			want bool
		}{
			{"disabled", `{"codeActionProvider":false,"textDocumentSync":2}`, false},
			{"boolean true", codeActionCapabilities, true},
			{"omitted kinds", `{"codeActionProvider":{"resolveProvider":true},"textDocumentSync":2}`, true},
			{"empty kinds", `{"codeActionProvider":{"codeActionKinds":[]},"textDocumentSync":2}`, true},
			{"generic empty kind", `{"codeActionProvider":{"codeActionKinds":["","quickfix"]},"textDocumentSync":2}`, true},
			{"generic source kind", `{"codeActionProvider":{"codeActionKinds":["quickfix","source"]},"textDocumentSync":2}`, true},
			{"exact organizeImports", codeActionResolveCapabilities, true},
			{"subkind organizeImports.ruff", `{"codeActionProvider":{"codeActionKinds":["quickfix","source.organizeImports.ruff"]},"textDocumentSync":2}`, true},
			{"only quickfix and refactor", `{"codeActionProvider":{"codeActionKinds":["quickfix","refactor"]},"textDocumentSync":2}`, false},
			{"source.fixAll only", `{"codeActionProvider":{"codeActionKinds":["source.fixAll"]},"textDocumentSync":2}`, false},
			{"non-dotted prefix mismatch", `{"codeActionProvider":{"codeActionKinds":["source.organizeImportsExtra"]},"textDocumentSync":2}`, false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				root := t.TempDir()
				path := filepath.Join(root, "main.go")
				m, transcript := fakeManager(t, root, fakeConfig{
					Capabilities: json.RawMessage(tc.caps),
					CodeActions:  json.RawMessage(`[]`),
				})
				if m.SupportsCodeActionKind(path, "source.organizeImports") {
					t.Fatal("SupportsCodeActionKind returned true before document open")
				}
				m.Open(path, "go", 1, "package main\n")
				managerReady(t, m)

				if got := m.SupportsCodeActionKind(path, "source.organizeImports"); got != tc.want {
					t.Errorf("SupportsCodeActionKind = %t, want %t", got, tc.want)
				}
				ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				defer cancel()
				_, err := m.CodeActions(ctx, path, Range{0, 12}, CodeActionOptions{
					Only:        []string{"source.organizeImports"},
					TriggerKind: CodeActionTriggerInvoked,
				})
				if tc.want {
					if err != nil {
						t.Errorf("CodeActions(organizeImports) err = %v, want nil", err)
					}
				} else if !errors.Is(err, ErrUnsupported) {
					t.Errorf("CodeActions(organizeImports) err = %v, want ErrUnsupported", err)
				}
				if _, err := m.Hover(ctx, path, 0); err != nil {
					t.Fatal(err)
				}
				wantReqs := 0
				if tc.want {
					wantReqs = 1
				}
				if got := len(matchingEvents(t, transcript, codeActionMethod)); got != wantReqs {
					t.Errorf("codeAction requests = %d, want %d", got, wantReqs)
				}
			})
		}
	})

	t.Run("client filters returned actions by opts.Only before decoding edits", func(t *testing.T) {
		root := t.TempDir()
		path := filepath.Join(root, "main.go")
		// Server ignores context.only and returns unrelated actions (including a
		// refactor with an unsupported resource op, a legacy Command, broader "source",
		// sibling "source.fixAll", and a non-dotted prefix) alongside matching
		// source.organizeImports actions.
		rawResponse := fmt.Sprintf(`[
			{"title": "Unrelated quickfix", "kind": "quickfix", "edit": {"changes": {%q: [{"range":{"start":{"line":0,"character":0},"end":{"line":0,"character":7}},"newText":"bad"}]}}},
			{"title": "Refactor with create op", "kind": "refactor", "edit": {"documentChanges": [{"kind": "create", "uri": "file:///tmp/x.go"}]}},
			{"title": "Legacy command", "command": "legacy.cmd"},
			{"title": "Broader source", "kind": "source", "data": {"id": "s"}},
			{"title": "Sibling fixAll", "kind": "source.fixAll", "data": {"id": "f"}},
			{"title": "Prefix mismatch", "kind": "source.organizeImportsExtra", "data": {"id": "e"}},
			{"title": "Disabled organize", "kind": "source.organizeImports", "disabled": {"reason": "none"}},
			{"title": "Ruff organize", "kind": "source.organizeImports.ruff", "data": {"id": "r"}},
			{"title": "Organize Imports", "kind": "source.organizeImports", "isPreferred": true, "edit": {"changes": {%q: [{"range":{"start":{"line":0,"character":0},"end":{"line":0,"character":0}},"newText":"// sorted\n"}]}}}
		]`, fileURI(path), fileURI(path))

		m, _ := fakeManager(t, root, fakeConfig{
			Capabilities: json.RawMessage(codeActionCapabilities),
			CodeActions:  json.RawMessage(rawResponse),
		})
		m.Open(path, "go", 1, "package main\n")
		managerReady(t, m)

		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		res, err := m.CodeActions(ctx, path, Range{0, 13}, CodeActionOptions{
			Only:        []string{"source.organizeImports"},
			TriggerKind: CodeActionTriggerInvoked,
		})
		if err != nil {
			t.Fatalf("CodeActions(organizeImports) err = %v", err)
		}
		var titles []string
		for _, a := range res.Actions {
			titles = append(titles, a.Title)
		}
		wantTitles := []string{"Organize Imports", "Ruff organize"}
		if !slices.Equal(titles, wantTitles) {
			t.Fatalf("filtered titles = %v, want %v", titles, wantTitles)
		}
		if res.Actions[0].Edit == nil || len(res.Actions[0].Edit.Files) != 1 {
			t.Fatalf("preferred organize action edit = %+v", res.Actions[0].Edit)
		}
	})
}
