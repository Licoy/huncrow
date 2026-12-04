package lsp

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/Licoy/huncrow/internal/settings"
)

func TestManagerSkipsDisabledAndIncompleteServers(t *testing.T) {
	root := t.TempDir()
	specs := []ServerSpec{
		{Name: "disabled", Languages: []string{"disabled"}, Command: []string{"disabled"}, Disabled: true,
			FileTypes: map[string]string{".disabled": "disabled"}},
		{Name: "incomplete", Languages: []string{"incomplete"}, FileTypes: map[string]string{".incomplete": "incomplete"}},
		{Name: "active", Languages: []string{"active"}, Command: []string{"active"}},
	}
	m := NewManager(root, nil, specs)
	cleanupManager(t, m)
	if statuses := m.Status(); len(statuses) != 1 || statuses[0].Name != "active" || statuses[0].State != Stopped {
		t.Fatalf("unexpected server statuses: %+v", statuses)
	}
	for _, name := range []string{"disabled", "incomplete"} {
		path := filepath.Join(root, "file."+name)
		m.Open(path, "", 1, "")
		if doc := m.docs[path]; doc == nil || doc.lang != name || doc.server != nil {
			t.Errorf("unexpected document for %q: %+v", name, doc)
		}
	}
}

func TestManagerConfiguredServers(t *testing.T) {
	executable := copyFakeExecutable(t)
	dir, command := filepath.Dir(executable), filepath.Base(executable)
	const inherited = "HUNCROW_LSP_INHERITED"
	const changed = "HUNCROW_LSP_CHANGED"
	luaEnv, luaTranscript := fakeServerConfig(t, fakeConfig{
		ConfigurationItems:            json.RawMessage(`[{}, {"section":"analysis.right"}]`),
		ConfigurationDuringInitialize: true,
		EnvironmentKeys:               []string{"PATH", inherited, changed},
	})
	otherEnv, otherTranscript := fakeServerConfig(t, fakeConfig{ConfigurationItems: json.RawMessage(`[{}]`)})
	const overlay = `{"analysis":{"right":9007199254740993,"replace":null,"array":[2]},"replace":{"key":true}}`
	pathKey := "PATH"
	if runtime.GOOS == "windows" {
		pathKey = "Path"
	}
	specs := Specs(map[string]settings.LSPServer{
		"lua": {
			Command: []string{command}, FileTypes: []string{".lua"}, RootMarkers: []string{"lua-root"},
			InitializationOptions: json.RawMessage(`{"configured":true}`), Settings: json.RawMessage(overlay),
			Env: map[string]string{fakeServerEnv: luaEnv, pathKey: dir, changed: "per-server"},
		},
		"other": {
			Command: []string{command}, FileTypes: []string{".other"},
			Env: map[string]string{fakeServerEnv: otherEnv, pathKey: dir},
		},
	}, runtime.GOOS)
	base := append(os.Environ(), "PATH="+t.TempDir(), inherited+"=manager", changed+"=manager", fakeServerEnv+"=invalid")
	lua := specs[slices.IndexFunc(specs, func(spec ServerSpec) bool { return spec.Name == "lua" })]
	if got, err := LookCommand(base, lua); err != nil || got != executable {
		t.Fatalf("LookCommand = %q, %v, want %q", got, err, executable)
	}
	if _, err := LookCommand(base, ServerSpec{Command: []string{command}}); err == nil {
		t.Fatal("LookCommand unexpectedly resolved the command using the manager PATH")
	}
	root := t.TempDir()
	module := filepath.Join(root, "module")
	if err := os.Mkdir(module, 0700); err != nil {
		t.Fatal(err)
	}
	testFile(t, filepath.Join(module, "lua-root"))
	m := NewManager(root, base, specs)
	cleanupManager(t, m)
	clear(base)
	clear(lua.Command)
	clear(lua.Languages)
	clear(lua.RootMarkers)
	clear(lua.InitOptions)
	clear(lua.Settings)
	clear(lua.Env)
	clear(lua.FileTypes)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	luaPath, otherPath := filepath.Join(module, "script.LUA"), filepath.Join(root, "file.other")
	m.Open(luaPath, "", 1, "print('hi')")
	checkConfiguredResponse(t, m, ctx, luaPath, luaTranscript, 2, "["+overlay+",9007199254740993]")
	verifyConfiguredStartup(t, luaTranscript, module, map[string]string{"PATH": dir, inherited: "manager", changed: "per-server"})
	m.Open(otherPath, "", 1, "other")
	checkConfiguredResponse(t, m, ctx, otherPath, otherTranscript, 1, `[null]`)

	const global = `{"analysis":{"left":"global","replace":true,"array":[1]},"replace":[1],"extra":false}`
	const effective = `{"analysis":{"left":"global","right":9007199254740993,"replace":null,"array":[2]},"replace":{"key":true},"extra":false}`
	if err := m.SetConfiguration(json.RawMessage(global)); err != nil {
		t.Fatal(err)
	}
	checkConfiguredResponse(t, m, ctx, luaPath, luaTranscript, 3, "["+effective+",9007199254740993]")
	checkConfiguredResponse(t, m, ctx, otherPath, otherTranscript, 2, "["+global+"]")
	if err := m.SetConfiguration(nil); err != nil {
		t.Fatal(err)
	}
	checkConfiguredResponse(t, m, ctx, luaPath, luaTranscript, 4, "["+overlay+",9007199254740993]")
	checkConfiguredResponse(t, m, ctx, otherPath, otherTranscript, 3, `[null]`)
	assertConfigurationNotifications(t, luaTranscript, overlay, effective, overlay)
	assertConfigurationNotifications(t, otherTranscript, global, "null")
}

func copyFakeExecutable(t *testing.T) string {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(executable)
	if err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(t.TempDir(), filepath.Base(executable))
	if err := os.WriteFile(destination, data, 0700); err != nil {
		t.Fatal(err)
	}
	return destination
}

func checkConfiguredResponse(t *testing.T, m *Manager, ctx context.Context, path, transcript string, count int, want string) {
	t.Helper()
	if _, err := m.Completion(ctx, path, 0); err != nil {
		t.Fatal(err)
	}
	replies := waitForConfigurationResults(t, transcript, count)
	assertConfigurationJSON(t, replies[count-1].Params, want)
}

func verifyConfiguredStartup(t *testing.T, transcript, root string, environment map[string]string) {
	t.Helper()
	all := events(t, transcript)
	var methods []string
	for _, event := range all {
		methods = append(methods, event.Method)
	}
	want := []string{"start", "initialize", fakeConfigurationResult, "initialized", didChangeConfiguration,
		"textDocument/didOpen", "textDocument/completion", fakeConfigurationResult}
	if !slices.Equal(methods, want) {
		t.Fatalf("wire sequence = %v, want %v", methods, want)
	}
	if got := decodeParams[map[string]string](t, all[0]); !maps.Equal(got, environment) {
		t.Errorf("server environment = %v, want %v", got, environment)
	}
	init := decodeParams[struct {
		RootURI               string
		InitializationOptions map[string]bool
	}](t, all[1])
	if init.RootURI != fileURI(root) || !init.InitializationOptions["configured"] {
		t.Errorf("initialize = %+v", init)
	}
	open := decodeParams[struct{ TextDocument struct{ LanguageID string } }](t, all[5])
	if open.TextDocument.LanguageID != "lua" {
		t.Errorf("didOpen language = %q, want lua", open.TextDocument.LanguageID)
	}
	assertConfigurationJSON(t, all[2].Params, string(all[7].Params))
}
