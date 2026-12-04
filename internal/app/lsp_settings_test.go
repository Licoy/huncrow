package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/lsp"
	"github.com/Licoy/huncrow/internal/lspinstall"
	"github.com/Licoy/huncrow/internal/netproxy"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/shellenv"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/internal/workspace"
	"github.com/Licoy/huncrow/locales"
)

func TestLSPSettingsProbeTrustAndProxy(t *testing.T) {
	const helperArg = "lsp-proxy-test-helper"
	if os.Args[len(os.Args)-1] == helperArg {
		cwd, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintln(os.Stderr, cwd)
		fmt.Fprintln(os.Stderr, os.Getenv("http_proxy"))
		os.Exit(12)
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ws, err := workspace.Open(t.TempDir(), workspace.Options{})
	if err != nil {
		t.Fatal(err)
	}
	id, err := gitx.InspectWorkspace(ws.Root())
	if err != nil {
		t.Fatal(err)
	}
	service, err := netproxy.New(netproxy.Options{Path: filepath.Join(t.TempDir(), "settings.json")})
	if err != nil {
		t.Fatal(err)
	}
	_, err = service.Save(t.Context(), netproxy.Draft{BaseRevision: service.Current().Revision,
		Config: settings.ProxyConfig{Mode: settings.ProxyModeHTTP, Host: "proxy-test.invalid", Port: 8912,
			TestURL: "https://probe-test.invalid"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, trusted := range []bool{false, true} {
		name := "restricted"
		if trusted {
			name = "trusted"
		}
		t.Run(name, func(t *testing.T) {
			updates := make(chan func(), 1)
			w := &Workbench{ctx: t.Context(), ws: ws, updateFn: func(fn func()) { updates <- fn }}
			w.opts.Proxy = service
			w.opts.Environ = func() []string { return []string{"GORACE=atexit_sleep_ms=0"} }
			if trusted {
				w.trust = workspaceTrust{id: id, ctx: t.Context()}
			}
			d := &formDialog{open: true}
			w.form = d
			args := []string{executable, "-test.run=^TestLSPSettingsProbeTrustAndProxy$", "--", helperArg}
			f := lspServerForm{dialog: d, draft: &lspServerDraft{command: shellenv.JoinCommandLine(args)}}
			f.runProbe(w)
			runNextUpdate(t, updates, "LSP probe result")
			if f.test.running || f.test.errMessage != locales.LspProbeExited(12) {
				t.Fatalf("probe did not report its exit: %q", f.test.errMessage)
			}
			workingDir, proxy, _ := strings.Cut(f.test.stderr, "\n")
			if proxy != "http://proxy-test.invalid:8912" {
				t.Fatalf("probe did not receive the unauthenticated endpoint: %q", proxy)
			}
			if trusted {
				actual, err := filepath.EvalSymlinks(workingDir)
				if err != nil || actual != id.Workspace.Path {
					t.Fatalf("trusted probe directory = %q, %v", workingDir, err)
				}
			} else if !strings.HasPrefix(filepath.Base(workingDir), "huncrow-lsp-probe-") {
				t.Fatalf("restricted probe directory = %q", workingDir)
			} else if _, err := os.Stat(workingDir); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("probe temporary directory still exists: %v", err)
			}
		})
	}
}

func TestLSPServerDraftRoundTrip(t *testing.T) {
	for _, disabled := range []bool{true, false} {
		entry := settings.LSPServer{
			Command: []string{"/some dir/lua-ls", "--stdio", "a'b"}, Languages: []string{"lua"},
			FileTypes: []string{".lua", "LuaFile"}, RootMarkers: []string{"lua.json"},
			InitializationOptions: json.RawMessage(`[{"enable":true}]`), Settings: json.RawMessage(`{"lua": {"x":null}}`),
			Env: map[string]string{"KEY": "a=b  ", "EMPTY": ""}, Disabled: disabled,
		}
		draft := newLSPServerDraft("lua", entry)
		if !draft.advanced || draft.enabled == disabled {
			t.Errorf("advanced = %v, enabled = %v for disabled = %v", draft.advanced, draft.enabled, disabled)
		}
		name, got, message := draft.validate("lua", nil)
		if message != "" || name != "lua" || !reflect.DeepEqual(got, entry) {
			t.Errorf("draft round trip = (%q, %+v, %q), want lua, %+v and no error", name, got, message, entry)
		}
	}
	legacy := settings.LSPServer{
		Languages:   []string{"lua", "luau", "lua"},
		FileTypes:   []string{"LuaFile", ".lua", "LuaFile"},
		RootMarkers: []string{"lua.json", ".luarc.json", "lua.json"},
	}
	draft := newLSPServerDraft("lua", legacy)
	if !slices.Equal(draft.languages.tokens, []string{"lua", "luau"}) ||
		!slices.Equal(draft.fileTypes.tokens, []string{"LuaFile", ".lua"}) ||
		!slices.Equal(draft.rootMarkers.tokens, []string{"lua.json", ".luarc.json"}) {
		t.Errorf("legacy labels should keep only the first occurrence in order: %+v", draft)
	}
}

func TestLSPServerSettingsOverrides(t *testing.T) {
	defaults := lspServerDefaults("typescript-language-server")
	override := settings.LSPServer{
		Command: defaults.Command, Languages: defaults.Languages, FileTypes: []string{".js"},
		RootMarkers: defaults.RootMarkers, Disabled: true,
	}
	user := map[string]settings.LSPServer{"typescript": override, "javascript": {}, "other": {}}
	draft := newLSPServerDraft(defaults.Name, lspUserServer(user, defaults, defaults.Name))
	name, entry, message := draft.validate(defaults.Name, user)
	if message != "" {
		t.Fatal(message)
	}
	got := lspServerSettings(user, defaults, defaults.Name, name, &entry)
	want := map[string]settings.LSPServer{name: {FileTypes: []string{".js"}, Disabled: true}, "other": {}}
	if !reflect.DeepEqual(got, want) || len(user) != 3 {
		t.Errorf("migrated settings = %+v, original = %+v, want %+v and unchanged aliases", got, user, want)
	}
	draft.enabled = true
	draft.fileTypes.tokens = nil
	draft.settings = " \n\t"
	draft.initOptions = "\t"
	_, entry, message = draft.validate(name, user)
	if message != "" || entry.Settings != nil || entry.InitializationOptions != nil {
		t.Fatalf("blank JSON validation = %+v, %q", entry, message)
	}
	if got := lspServerSettings(user, defaults, name, name, &entry); !reflect.DeepEqual(got, map[string]settings.LSPServer{"other": {}}) {
		t.Errorf("default settings entry was retained: %+v", got)
	}
	if got := lspServerSettings(user, defaults, name, name, nil); !reflect.DeepEqual(got, map[string]settings.LSPServer{"other": {}}) {
		t.Errorf("reset settings retained aliases: %+v", got)
	}
}

func TestLSPServerSettingsRenamesCustom(t *testing.T) {
	user := map[string]settings.LSPServer{"old": {Command: []string{"server"}}, "other": {}}
	draft := newLSPServerDraft("old", lspUserServer(user, lsp.ServerSpec{}, "old"))
	draft.name = "  renamed  "
	draft.fileTypes.query = " .lua "
	name, entry, message := draft.validate("old", user)
	if message != "" {
		t.Fatal(message)
	}
	want := map[string]settings.LSPServer{"renamed": {Command: []string{"server"}, FileTypes: []string{".lua"}}, "other": {}}
	if got := lspServerSettings(user, lsp.ServerSpec{}, "old", name, &entry); !reflect.DeepEqual(got, want) || len(user) != 2 {
		t.Errorf("renamed settings = %+v, original = %+v, want %+v and unchanged original name", got, user, want)
	}
}

func TestLSPFormEnvironment(t *testing.T) {
	for _, tc := range []struct {
		text string
		want map[string]string
		ok   bool
	}{
		{" \n\t\r\n", nil, true},
		{"\n A = a=b = c  \r\nEMPTY=\n\n", map[string]string{"A": " a=b = c  ", "EMPTY": ""}, true},
		{"A=ready\nmissing equals", nil, false},
		{"  =blank key", nil, false},
		{"A=invalid\x00", nil, false},
	} {
		got, ok := parseLSPEnv(tc.text)
		if ok != tc.ok || !maps.Equal(got, tc.want) {
			t.Errorf("parseLSPEnv(%q) = %v, %t, want %v, %t", tc.text, got, ok, tc.want, tc.ok)
		}
	}
	old := settings.LSPServer{Env: map[string]string{"SCRIPT": "one\nNEXT=two", " preserved ": "value"}}
	draft := newLSPServerDraft("gopls", old)
	_, entry, message := draft.validate("gopls", nil)
	if message != "" || !maps.Equal(entry.Env, old.Env) {
		t.Errorf("legacy environment = %v, %q, want original %v", entry.Env, message, old.Env)
	}
}

func TestLSPValidationMessages(t *testing.T) {
	if got := lspValidationMessage(lsp.ValidOK); got != "" {
		t.Errorf("success validation returned %q", got)
	}
	seen := map[string]bool{locales.LspInvalidServer(): true}
	for code := lsp.InvalidName; code <= lsp.InvalidInitOptionsJSON; code++ {
		message := lspValidationMessage(code)
		if message == "" || seen[message] {
			t.Errorf("validation code %v returned a missing or duplicate message %q", code, message)
		}
		seen[message] = true
	}
}

func TestLSPProbeGeneration(t *testing.T) {
	d := &formDialog{open: true, generation: 2}
	input := lspProbeInput{command: "server", env: "A=1", initOptions: `{"a":1}`, settings: `{"b":2}`, lspGen: 10}
	if !lspProbeCurrent(d, d, 2, input, input) {
		t.Fatal("current probe was discarded")
	}
	for _, changed := range []lspProbeInput{
		{command: "other", env: "A=1", initOptions: `{"a":1}`, settings: `{"b":2}`, lspGen: 10},
		{command: "server", env: "A=2", initOptions: `{"a":1}`, settings: `{"b":2}`, lspGen: 10},
		{command: "server", env: "A=1", initOptions: `{"a":2}`, settings: `{"b":2}`, lspGen: 10},
		{command: "server", env: "A=1", initOptions: `{"a":1}`, settings: `{"b":3}`, lspGen: 10},
		{command: "server", env: "A=1", initOptions: `{"a":1}`, settings: `{"b":2}`, lspGen: 11},
	} {
		if lspProbeCurrent(d, d, 2, changed, input) {
			t.Errorf("stale result was accepted after input changed to %+v", changed)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	test := lspProbeTest{
		input:      input,
		cancel:     cancel,
		running:    true,
		errMessage: "pending",
		stderr:     "trace",
	}
	test.clear(d)
	if ctx.Err() == nil || test.active() || lspProbeCurrent(d, d, 2, input, input) {
		t.Fatal("a superseded probe was retained")
	}
	if lspProbeCurrent(&formDialog{open: true}, d, 3, input, input) {
		t.Fatal("result was accepted for a replaced form")
	}
	d.open = false
	if lspProbeCurrent(d, d, 3, input, input) {
		t.Fatal("result was accepted for a dismissed form")
	}
}

func TestLSPServerSettingsSearch(t *testing.T) {
	w := Workbench{set: settings.Settings{LSPServers: map[string]settings.LSPServer{
		"custom": {Languages: []string{"scriptlang"}, FileTypes: []string{"ScriptFile", ".script"}},
	}}}
	for _, query := range []string{"clangd", "typescriptreact", ".rs", "custom", "scriptlang", "scriptfile", ".script", "missing query"} {
		got := w.settingMatches("lsp.servers", func(texts ...string) bool {
			for _, s := range texts {
				if strings.Contains(strings.ToLower(s), query) {
					return true
				}
			}
			return false
		})
		if want := query != "missing query"; got != want {
			t.Errorf("lsp.servers search for %q = %t, want %t", query, got, want)
		}
	}
}

func TestLSPServerStatusFor(t *testing.T) {
	p := &theme.Light
	builtin := lsp.ServerSpec{Name: "gopls", Builtin: true, Command: []string{"gopls"}}
	disabled := builtin
	disabled.Disabled = true
	customNoCmd := lsp.ServerSpec{Name: "lua-ls"}
	needsGo := lspInstallServer{available: lspinstall.Availability{Reason: lspinstall.ReasonNeedsGo}}
	needsNode := lspInstallServer{available: lspinstall.Availability{Reason: lspinstall.ReasonNeedsNode}}

	for _, tc := range []struct {
		name     string
		spec     lsp.ServerSpec
		server   lspInstallServer
		job      lspInstallJob
		failure  lspInstallFailure
		statuses []lsp.ServerStatus
		active   bool
		wantKind lspStatusKind
		wantTip  string
		wantSpin bool
	}{
		{
			name:     "disabled hides status",
			spec:     disabled,
			statuses: []lsp.ServerStatus{{Name: "gopls", State: lsp.Ready}},
			active:   true,
			wantKind: lspStatusNone,
		},
		{
			name:     "stopped hides status",
			spec:     builtin,
			statuses: []lsp.ServerStatus{{Name: "gopls", State: lsp.Stopped}},
			active:   true,
			wantKind: lspStatusNone,
		},
		{
			name:     "no manager status hides status",
			spec:     builtin,
			active:   true,
			wantKind: lspStatusNone,
		},
		{
			name:     "inactive workspace hides runtime status",
			spec:     builtin,
			statuses: []lsp.ServerStatus{{Name: "gopls", State: lsp.Ready}},
			active:   false,
			wantKind: lspStatusNone,
		},
		{
			name:     "custom without command",
			spec:     customNoCmd,
			active:   false,
			wantKind: lspStatusNoCommand,
		},
		{
			name:     "running",
			spec:     builtin,
			statuses: []lsp.ServerStatus{{Name: "gopls", State: lsp.Ready}},
			active:   true,
			wantKind: lspStatusRunning,
		},
		{
			name:     "starting",
			spec:     builtin,
			statuses: []lsp.ServerStatus{{Name: "gopls", State: lsp.Starting}},
			active:   true,
			wantKind: lspStatusStarting,
			wantSpin: true,
		},
		{
			name:     "missing uses install reason tooltip",
			spec:     builtin,
			server:   needsGo,
			statuses: []lsp.ServerStatus{{Name: "gopls", State: lsp.Missing, Err: "not found"}},
			active:   true,
			wantKind: lspStatusMissing,
			wantTip:  locales.LspInstallNeedsGo(),
		},
		{
			name:     "missing preset uses install reason tooltip",
			spec:     lsp.ServerSpec{Name: "vue-language-server", Source: lsp.SourceUser, PresetDefault: true, Command: []string{"vue-language-server", "--stdio"}},
			server:   needsNode,
			statuses: []lsp.ServerStatus{{Name: "vue-language-server", State: lsp.Missing, Err: "not found"}},
			active:   true,
			wantKind: lspStatusMissing,
			wantTip:  locales.LspInstallNeedsNode(),
		},
		{
			name:     "crashed uses error tooltip",
			spec:     builtin,
			statuses: []lsp.ServerStatus{{Name: "gopls", State: lsp.Crashed, Err: "exit status 2"}},
			active:   true,
			wantKind: lspStatusCrashed,
			wantTip:  "exit status 2",
		},
		{
			name:     "installing overrides status",
			spec:     disabled,
			job:      lspInstallJob{action: lspInstallRun, cancel: func() {}},
			active:   false,
			wantKind: lspStatusProgress,
			wantTip:  locales.LspInstallPreparing(),
			wantSpin: true,
		},
		{
			name:     "install failure",
			spec:     builtin,
			failure:  lspInstallFailure{action: lspInstallRun, err: errors.New("boom")},
			active:   false,
			wantKind: lspStatusInstallError,
			wantTip:  "boom",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := lspServerStatusFor(tc.spec, tc.server, tc.job, tc.failure, tc.statuses, tc.active)
			if got.kind != tc.wantKind || got.tooltip != tc.wantTip || got.spinner != tc.wantSpin {
				t.Errorf("got %+v, want kind=%v tip=%q spin=%v", got, tc.wantKind, tc.wantTip, tc.wantSpin)
			}
			if tc.wantKind != lspStatusNone && got.text == "" {
				t.Errorf("expected non-empty status text for kind %v", tc.wantKind)
			}
		})
	}
	if lspStatusColor(p, lspStatusRunning) != p.Added ||
		lspStatusColor(p, lspStatusStarting) != p.AccentText ||
		lspStatusColor(p, lspStatusMissing) != p.Warning ||
		lspStatusColor(p, lspStatusNoCommand) != p.Warning ||
		lspStatusColor(p, lspStatusCrashed) != p.Deleted ||
		lspStatusColor(p, lspStatusInstallError) != p.Deleted {
		t.Fatal("unexpected status color mapping")
	}
}

func TestLSPServerMenuItems(t *testing.T) {
	installedUpdate := lspInstallServer{
		available: lspinstall.Availability{Supported: true, Version: "2.0"},
		installed: lspinstall.Installed{Version: "1.0"},
		update:    true,
	}
	for _, tc := range []struct {
		name   string
		spec   lsp.ServerSpec
		server lspInstallServer
		job    lspInstallJob
		want   []lspServerMenuItem
	}{
		{
			name: "builtin unmodified",
			spec: lsp.ServerSpec{Name: "gopls", Builtin: true},
			want: []lspServerMenuItem{
				{action: lspMenuEdit},
				{action: lspMenuOutput},
			},
		},
		{
			name: "builtin modified",
			spec: lsp.ServerSpec{Name: "gopls", Builtin: true, Overridden: true},
			want: []lspServerMenuItem{
				{action: lspMenuEdit},
				{action: lspMenuReset},
				{action: lspMenuOutput},
			},
		},
		{
			name: "custom",
			spec: lsp.ServerSpec{Name: "lua-ls"},
			want: []lspServerMenuItem{
				{action: lspMenuEdit},
				{action: lspMenuOutput},
				{action: lspMenuSep},
				{action: lspMenuDelete, danger: true},
			},
		},
		{
			name:   "huncrow installed with update",
			spec:   lsp.ServerSpec{Name: "clangd", Builtin: true, Source: lsp.SourceInstalled},
			server: installedUpdate,
			want: []lspServerMenuItem{
				{action: lspMenuEdit},
				{action: lspMenuUpdate},
				{action: lspMenuOutput},
				{action: lspMenuSep},
				{action: lspMenuUninstall, danger: true},
			},
		},
		{
			name:   "managed preset with update",
			spec:   lsp.ServerSpec{Name: "vue-language-server", Source: lsp.SourceInstalled, PresetDefault: true},
			server: installedUpdate,
			want: []lspServerMenuItem{
				{action: lspMenuEdit},
				{action: lspMenuUpdate},
				{action: lspMenuOutput},
				{action: lspMenuSep},
				{action: lspMenuUninstall, danger: true},
				{action: lspMenuDelete, danger: true},
			},
		},
		{
			name: "preset default not installed",
			spec: lsp.ServerSpec{Name: "vue-language-server", Source: lsp.SourceUser, PresetDefault: true},
			want: []lspServerMenuItem{
				{action: lspMenuEdit},
				{action: lspMenuOutput},
				{action: lspMenuSep},
				{action: lspMenuDelete, danger: true},
			},
		},
		{
			name:   "busy disables write actions only",
			spec:   lsp.ServerSpec{Name: "clangd", Builtin: true, Overridden: true, Source: lsp.SourceInstalled},
			server: installedUpdate,
			job:    lspInstallJob{action: lspInstallUpdate},
			want: []lspServerMenuItem{
				{action: lspMenuEdit, disabled: true},
				{action: lspMenuUpdate, disabled: true},
				{action: lspMenuReset, disabled: true},
				{action: lspMenuOutput, disabled: false},
				{action: lspMenuSep},
				{action: lspMenuUninstall, disabled: true, danger: true},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := lspServerMenuItems(tc.spec, tc.server, tc.job)
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("menu items = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestLSPServerTagManagedPreset(t *testing.T) {
	managed := lspInstallServer{installed: lspinstall.Installed{Version: "3.3.14"}}
	if got := lspServerTag(lsp.ServerSpec{Name: "vue-language-server", Source: lsp.SourceInstalled, PresetDefault: true}, managed); got != locales.LspInstallManaged("3.3.14") {
		t.Errorf("managed preset tag = %q", got)
	}
	if got := lspServerTag(lsp.ServerSpec{Name: "vue-language-server", Source: lsp.SourceUser, PresetDefault: true}, lspInstallServer{}); got != locales.LspServerCustom() {
		t.Errorf("unmanaged preset tag = %q", got)
	}
}

func TestLSPPresetDraftAndApply(t *testing.T) {
	preset := lsp.Preset{
		ID:          "jdtls",
		Language:    "Java",
		Name:        "jdtls",
		Command:     []string{"jdtls", "--stdio"},
		Languages:   []string{"java"},
		FileTypes:   map[string]string{".java": "java"},
		RootMarkers: []string{"pom.xml", "build.gradle"},
		InitOptions: json.RawMessage(`{"typescript":{"tsdk":"${workspaceFolder}/node_modules/typescript/lib"}}`),
		Settings:    json.RawMessage(`{"typescript":{"validate":{"enable":true}}}`),
	}
	draft := newLSPPresetDraft(preset)
	if draft.name != "jdtls" || draft.command != "jdtls --stdio" || !draft.enabled || !draft.advanced ||
		draft.initOptions != string(preset.InitOptions) || draft.settings != string(preset.Settings) ||
		!slices.Equal(draft.languages.tokens, []string{"java"}) ||
		!slices.Equal(draft.fileTypes.tokens, []string{".java"}) ||
		!slices.Equal(draft.rootMarkers.tokens, []string{"pom.xml", "build.gradle"}) {
		t.Fatalf("newLSPPresetDraft = %+v", draft)
	}
	name, entry, msg := draft.validate("", nil)
	if msg != "" || name != "jdtls" || !slices.Equal(entry.FileTypes, []string{".java"}) ||
		!reflect.DeepEqual(entry.InitializationOptions, preset.InitOptions) ||
		!reflect.DeepEqual(entry.Settings, preset.Settings) {
		t.Fatalf("preset draft validate = (%q, %+v, %q)", name, entry, msg)
	}

	// applyPreset fills command/languages/fileTypes/rootMarkers while preserving name and advanced settings.
	existing := &lspServerDraft{
		name:        "my-java",
		command:     "/usr/bin/java",
		env:         "JAVA_HOME=/jdk",
		initOptions: `{"bundles":[]}`,
		settings:    `{"java":{}}`,
		enabled:     false,
		advanced:    true,
	}
	existing.applyPreset(preset)
	if existing.name != "my-java" {
		t.Errorf("applyPreset overwrote name: got %q, want my-java", existing.name)
	}
	if existing.command != "jdtls --stdio" ||
		!slices.Equal(existing.languages.tokens, []string{"java"}) ||
		!slices.Equal(existing.fileTypes.tokens, []string{".java"}) ||
		!slices.Equal(existing.rootMarkers.tokens, []string{"pom.xml", "build.gradle"}) {
		t.Errorf("applyPreset did not populate preset fields: %+v", existing)
	}
	if existing.env != "JAVA_HOME=/jdk" || existing.initOptions != `{"bundles":[]}` || existing.settings != `{"java":{}}` || existing.enabled {
		t.Errorf("applyPreset did not preserve advanced settings: %+v", existing)
	}

	blank := &lspServerDraft{name: "astro"}
	blank.applyPreset(preset)
	if blank.initOptions != string(preset.InitOptions) || blank.settings != string(preset.Settings) {
		t.Errorf("applyPreset did not seed blank advanced settings: %+v", blank)
	}
}

func TestLSPPresetPickerRows(t *testing.T) {
	presets := lsp.Presets("darwin")
	user := map[string]settings.LSPServer{
		"jdtls": {Command: []string{"jdtls"}, FileTypes: []string{".java"}},
	}
	installed := map[string]bool{"lua-language-server": true}

	// Empty query returns all presets + fixed custom item at the end.
	all := lspPresetRows(presets, "", user, installed)
	if len(all) != len(presets)+1 || !all[len(all)-1].custom || all[len(all)-1].key != "lsp-preset-custom" {
		t.Fatalf("unexpected all rows: len=%d, last=%+v", len(all), all[len(all)-1])
	}

	// Filter by extension (.java) marks jdtls as added and disabled.
	javaRows := lspPresetRows(presets, ".java", user, installed)
	if len(javaRows) != 2 || javaRows[0].preset == nil || javaRows[0].preset.ID != "jdtls" || !javaRows[0].added {
		t.Fatalf("java filter rows = %+v", javaRows)
	}
	if got := lspPresetFirstEnabled(javaRows); got != 1 {
		t.Errorf("first enabled row = %d, want 1 (custom)", got)
	}

	// Filter by language ID (shellscript) matches bash-language-server.
	shRows := lspPresetRows(presets, "shellscript", user, installed)
	if len(shRows) != 2 || shRows[0].preset == nil || shRows[0].preset.ID != "bash-language-server" {
		t.Fatalf("shellscript filter rows = %+v", shRows)
	}

	// Filter by server name (lua-language-server) carries installed state.
	luaRows := lspPresetRows(presets, "lua-language-server", user, installed)
	if len(luaRows) != 2 || !luaRows[0].installed || luaRows[0].added {
		t.Fatalf("lua filter rows = %+v", luaRows)
	}

	// Unmatched query still keeps the fixed custom item.
	none := lspPresetRows(presets, "nonexistent-xyz", user, installed)
	if len(none) != 1 || !none[0].custom {
		t.Fatalf("unmatched query rows = %+v", none)
	}
}

func TestLSPRuntimeMisuseAdvice(t *testing.T) {
	presets := lsp.Presets("darwin")
	builtins := lsp.Builtin()

	// java -> matches jdtls preset.
	javaAdvice := lspRuntimeMisuseAdvice("/usr/bin/java", nil, []string{".java"}, presets, builtins)
	if javaAdvice.runtime != "Java" || javaAdvice.preset == nil || javaAdvice.preset.ID != "jdtls" {
		t.Errorf("java advice = %+v, want Java + jdtls preset", javaAdvice)
	}

	// python3 with no builtins -> warning only.
	pyNoBuiltin := lspRuntimeMisuseAdvice("python3", nil, nil, presets, nil)
	if pyNoBuiltin.runtime != "Python" || pyNoBuiltin.preset != nil || pyNoBuiltin.builtinName != "" {
		t.Errorf("python3 (no builtins) advice = %+v, want warning only", pyNoBuiltin)
	}

	// python3 with builtins -> suggests built-in pyright.
	pyBuiltin := lspRuntimeMisuseAdvice("python3", nil, nil, presets, builtins)
	if pyBuiltin.runtime != "Python" || pyBuiltin.preset != nil || pyBuiltin.builtinName != "pyright" {
		t.Errorf("python3 (with builtins) advice = %+v, want Python + pyright", pyBuiltin)
	}

	// perl -> no preset and no builtin -> warning only.
	perlAdvice := lspRuntimeMisuseAdvice("perl", nil, nil, presets, builtins)
	if perlAdvice.runtime != "Perl" || perlAdvice.preset != nil || perlAdvice.builtinName != "" {
		t.Errorf("perl advice = %+v, want Perl warning only", perlAdvice)
	}

	// Actual language server -> no warning.
	okAdvice := lspRuntimeMisuseAdvice("jdtls", []string{"java"}, []string{".java"}, presets, builtins)
	if okAdvice.runtime != "" {
		t.Errorf("jdtls advice = %+v, want empty", okAdvice)
	}
}

func TestLSPProbeTextMappings(t *testing.T) {
	for kind := lsp.ProbeNotFound; kind <= lsp.ProbeRejected; kind++ {
		msg := lspProbeErrorText("jdtls", &lsp.ProbeError{
			Kind:     kind,
			ExitCode: 1,
			Err:      errors.New("boom"),
		})
		if msg == "" {
			t.Errorf("ProbeErrorKind %v returned empty text", kind)
		}
	}

	supportedFeatures := []string{
		"codeAction", "completion", "definition", "diagnostics",
		"documentSymbol", "formatting", "hover",
	}
	for _, id := range supportedFeatures {
		if label := lspProbeFeatureLabel(id); label == "" || label == id {
			t.Errorf("feature %q returned unmapped label %q", id, label)
		}
	}
	if text := lspProbeFeaturesText(supportedFeatures); text == "" {
		t.Error("lspProbeFeaturesText returned empty text")
	}
	if text := lspProbeSuccessText(lsp.ProbeResult{ServerName: "gopls", Version: "v0.16.0", Elapsed: 250 * time.Millisecond}); text == "" {
		t.Error("lspProbeSuccessText returned empty text")
	}
	if text := lspProbeSuccessText(lsp.ProbeResult{Elapsed: 100 * time.Millisecond}); text == "" {
		t.Error("lspProbeSuccessText (no name) returned empty text")
	}
}

func TestLSPCrashedStatusAndTooltip(t *testing.T) {
	spec := lsp.ServerSpec{Name: "java", Command: []string{"/usr/bin/java"}}

	startFail := lspServerStatusFor(spec, lspInstallServer{}, lspInstallJob{}, lspInstallFailure{}, []lsp.ServerStatus{{
		Name:     "java",
		State:    lsp.Crashed,
		Err:      "exit status 1",
		Stderr:   "Usage: java [options]\nError: missing class\n",
		Restarts: 0,
	}}, true)
	if startFail.kind != lspStatusCrashed || startFail.text != locales.LspServerStartFailed() {
		t.Errorf("Restarts=0 status = %+v, want text=%q", startFail, locales.LspServerStartFailed())
	}
	if startFail.tooltip != "exit status 1\nError: missing class" {
		t.Errorf("Restarts=0 tooltip = %q, want err + last stderr line", startFail.tooltip)
	}

	crashed := lspServerStatusFor(spec, lspInstallServer{}, lspInstallJob{}, lspInstallFailure{}, []lsp.ServerStatus{{
		Name:     "java",
		State:    lsp.Crashed,
		Err:      "signal: killed",
		Restarts: 2,
	}}, true)
	if crashed.kind != lspStatusCrashed || crashed.text != locales.LspServerCrashed() {
		t.Errorf("Restarts=2 status = %+v, want text=%q", crashed, locales.LspServerCrashed())
	}
	if crashed.tooltip != "signal: killed" {
		t.Errorf("Restarts=2 tooltip = %q, want signal: killed", crashed.tooltip)
	}
}

func TestLSPCustomEmptyFileTypesValidation(t *testing.T) {
	// Even when language ID is a built-in language, custom server requires at least one file type in form validation.
	draft := &lspServerDraft{
		name:      "my-py",
		command:   "pylsp",
		languages: newLSPTokenDraft([]string{"python"}),
		enabled:   true,
	}
	_, _, msg := draft.validate("", nil)
	if msg != locales.LspFileTypesRequired() {
		t.Errorf("empty file types validation = %q, want %q", msg, locales.LspFileTypesRequired())
	}
}
