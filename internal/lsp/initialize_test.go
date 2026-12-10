package lsp

import (
	"bytes"
	"encoding/json"
	"reflect"
	"slices"
	"testing"
)

func TestExpandWorkspaceFolder(t *testing.T) {
	root := t.TempDir()
	for _, tc := range []struct {
		name string
		raw  string
		want any
	}{
		{
			"nested path",
			`{"typescript":{"tsdk":"${workspaceFolder}/node_modules/typescript/lib"}}`,
			map[string]any{"typescript": map[string]any{"tsdk": root + "/node_modules/typescript/lib"}},
		},
		{
			"array and multiple placeholders",
			`{"args":["${workspaceFolder}",{"dir":"a${workspaceFolder}b"}],"enabled":true}`,
			map[string]any{"args": []any{root, map[string]any{"dir": "a" + root + "b"}}, "enabled": true},
		},
		{
			"no placeholder",
			`{"args":["x"],"count":2}`,
			map[string]any{"args": []any{"x"}, "count": float64(2)},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := expandWorkspaceFolder(json.RawMessage(tc.raw), root)
			if err != nil {
				t.Fatalf("expandWorkspaceFolder(%s) error: %v", tc.raw, err)
			}
			if !json.Valid(got) {
				t.Fatalf("expanded options are not valid JSON: %q", got)
			}
			var decoded any
			if err := json.Unmarshal(got, &decoded); err != nil {
				t.Fatalf("decode expanded options: %v", err)
			}
			if !reflect.DeepEqual(decoded, tc.want) {
				t.Errorf("expanded options = %#v, want %#v", decoded, tc.want)
			}
		})
	}
	if got, err := expandWorkspaceFolder(nil, root); err != nil || got != nil {
		t.Errorf("nil options = %q, %v; want nil, nil", got, err)
	}
	if _, err := expandWorkspaceFolder(json.RawMessage(`{"dir":"${workspaceFolder}"`), root); err == nil {
		t.Error("invalid JSON options containing the placeholder should fail")
	}
}

func TestExpandWorkspaceFolderEscapesPath(t *testing.T) {
	root := `C:\Users\ev\site "quoted"`
	got, err := expandWorkspaceFolder(json.RawMessage(`{"tsdk":"${workspaceFolder}/lib"}`), root)
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		TSDK string `json:"tsdk"`
	}
	if err := json.Unmarshal(got, &decoded); err != nil {
		t.Fatalf("expanded options are not valid JSON: %v (%s)", err, got)
	}
	if want := root + "/lib"; decoded.TSDK != want {
		t.Errorf("tsdk = %q, want %q", decoded.TSDK, want)
	}
	if bytes.Contains(got, []byte(`"quoted"`)) {
		t.Errorf("quote in root was not escaped: %s", got)
	}
}

func TestInitializeParamsAdvertisesPullDiagnosticsAndCodeActions(t *testing.T) {
	params, err := initializeParamsFor("", t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		Capabilities struct {
			Workspace struct {
				Configuration bool            `json:"configuration"`
				Diagnostics   json.RawMessage `json:"diagnostics"`
				WorkspaceEdit json.RawMessage `json:"workspaceEdit"`
			} `json:"workspace"`
			TextDocument struct {
				PublishDiagnostics json.RawMessage `json:"publishDiagnostics"`
				Diagnostic         json.RawMessage `json:"diagnostic"`
				CodeAction         json.RawMessage `json:"codeAction"`
			} `json:"textDocument"`
		} `json:"capabilities"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if !decoded.Capabilities.Workspace.Configuration {
		t.Error("workspace.configuration = false, want true")
	}
	assertConfigurationJSON(t, decoded.Capabilities.Workspace.Diagnostics, `{"refreshSupport":true}`)
	assertConfigurationJSON(t, decoded.Capabilities.Workspace.WorkspaceEdit, `{"documentChanges":true}`)
	assertConfigurationJSON(t, decoded.Capabilities.TextDocument.PublishDiagnostics, `{"versionSupport":true,"tagSupport":{"valueSet":[1]}}`)
	assertConfigurationJSON(t, decoded.Capabilities.TextDocument.Diagnostic, `{"dynamicRegistration":false,"relatedDocumentSupport":true,"tagSupport":{"valueSet":[1]}}`)
	assertConfigurationJSON(t, decoded.Capabilities.TextDocument.CodeAction, `{
		"dynamicRegistration": false,
		"codeActionLiteralSupport": {
			"codeActionKind": {
				"valueSet": [
					"",
					"quickfix",
					"refactor",
					"refactor.extract",
					"refactor.inline",
					"refactor.rewrite",
					"source",
					"source.organizeImports",
					"source.fixAll"
				]
			}
		},
		"isPreferredSupport": true,
		"disabledSupport": true,
		"dataSupport": true,
		"resolveSupport": {"properties": ["edit"]}
	}`)
}

func TestDecodeDiagnosticAndCodeActionProviders(t *testing.T) {
	for _, tc := range []struct {
		name       string
		raw        string
		enabled    bool
		identifier string
		interFile  bool
		wantErr    bool
	}{
		{"empty", "", false, "", false, false},
		{"null", "null", false, "", false, false},
		{"false", "false", false, "", false, false},
		{"true", "true", true, "", false, false},
		{"tsgo object", `{"identifier":"typescript","interFileDependencies":true,"workspaceDiagnostics":false}`, true, "typescript", true, false},
		{"invalid", "42", false, "", false, true},
	} {
		t.Run("diagnostic/"+tc.name, func(t *testing.T) {
			enabled, id, interFile, err := decodeDiagnosticProvider(json.RawMessage(tc.raw))
			if (err != nil) != tc.wantErr {
				t.Fatalf("decodeDiagnosticProvider(%s) err = %v, wantErr %t", tc.raw, err, tc.wantErr)
			}
			if enabled != tc.enabled || id != tc.identifier || interFile != tc.interFile {
				t.Errorf("decodeDiagnosticProvider(%s) = (%t, %q, %t), want (%t, %q, %t)",
					tc.raw, enabled, id, interFile, tc.enabled, tc.identifier, tc.interFile)
			}
		})
	}

	for _, tc := range []struct {
		name    string
		raw     string
		enabled bool
		resolve bool
		wantErr bool
	}{
		{"empty", "", false, false, false},
		{"null", "null", false, false, false},
		{"false", "false", false, false, false},
		{"true", "true", true, false, false},
		{"options without resolve", `{"codeActionKinds":["quickfix"]}`, true, false, false},
		{"options with resolve", `{"codeActionKinds":["quickfix"],"resolveProvider":true}`, true, true, false},
		{"invalid", `["bad"]`, false, false, true},
	} {
		t.Run("codeAction/"+tc.name, func(t *testing.T) {
			enabled, resolve, err := decodeCodeActionProvider(json.RawMessage(tc.raw))
			if (err != nil) != tc.wantErr {
				t.Fatalf("decodeCodeActionProvider(%s) err = %v, wantErr %t", tc.raw, err, tc.wantErr)
			}
			if enabled != tc.enabled || resolve != tc.resolve {
				t.Errorf("decodeCodeActionProvider(%s) = (%t, %t), want (%t, %t)",
					tc.raw, enabled, resolve, tc.enabled, tc.resolve)
			}
		})
	}

	for _, tc := range []struct {
		name    string
		raw     string
		enabled bool
		resolve bool
		kinds   []string
		wantErr bool
	}{
		{"boolean true", "true", true, false, nil, false},
		{"omitted kinds", `{"resolveProvider":true}`, true, true, nil, false},
		{"empty kinds", `{"codeActionKinds":[]}`, true, false, []string{}, false},
		{"explicit kinds", `{"codeActionKinds":["quickfix","source.organizeImports"],"resolveProvider":true}`, true, true, []string{"quickfix", "source.organizeImports"}, false},
		{"invalid kinds type", `{"codeActionKinds":"quickfix"}`, false, false, nil, true},
	} {
		t.Run("codeActionKinds/"+tc.name, func(t *testing.T) {
			enabled, resolve, kinds, err := decodeCodeActionCapabilities(json.RawMessage(tc.raw))
			if (err != nil) != tc.wantErr {
				t.Fatalf("decodeCodeActionCapabilities(%s) err = %v, wantErr %t", tc.raw, err, tc.wantErr)
			}
			if enabled != tc.enabled || resolve != tc.resolve || !slices.Equal(kinds, tc.kinds) {
				t.Errorf("decodeCodeActionCapabilities(%s) = (%t, %t, %v), want (%t, %t, %v)",
					tc.raw, enabled, resolve, kinds, tc.enabled, tc.resolve, tc.kinds)
			}
		})
	}
}
