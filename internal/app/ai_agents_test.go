package app

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/acp"
	"github.com/Licoy/huncrow/internal/agents"
	"github.com/Licoy/huncrow/internal/lspinstall"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

func TestAIAgentStatusMappingAndColors(t *testing.T) {
	p := &theme.Light
	presetNative := agents.Preset{ID: "antigravity", Name: "Antigravity", CLI: "agy", Kind: agents.KindNative, Homepage: "https://example.test"}
	presetAdapter := agents.Preset{ID: "codex", Name: "Codex", CLI: "codex", Kind: agents.KindAdapter, Adapter: "codex-acp", Homepage: "https://example.test"}
	launch := agents.LaunchCommand{Command: "/usr/local/bin/agy", Args: []string{"acp"}}

	for _, tc := range []struct {
		name     string
		agent    agents.Agent
		detect   bool
		loaded   bool
		adapter  lspInstallServer
		job      lspInstallJob
		failure  lspInstallFailure
		test     *aiAgentTestState
		wantKind aiStatusKind
		wantText string
		wantTip  string
		wantSpin bool
	}{
		{
			name:     "initial detecting",
			agent:    agents.Agent{ID: "antigravity", Preset: &presetNative, Status: agents.MissingCLI},
			detect:   true,
			loaded:   false,
			wantKind: aiStatusDetecting,
			wantText: locales.AiAgentDetecting(),
			wantSpin: true,
		},
		{
			name:     "installing adapter overrides status",
			agent:    agents.Agent{ID: "codex", Preset: &presetAdapter, Status: agents.MissingAdapter},
			job:      lspInstallJob{action: lspInstallRun, cancel: func() {}},
			wantKind: aiStatusProgress,
			wantText: locales.LspInstallPreparing(),
			wantTip:  locales.LspInstallPreparing(),
			wantSpin: true,
		},
		{
			name:     "install failure",
			agent:    agents.Agent{ID: "codex", Preset: &presetAdapter, Status: agents.MissingAdapter},
			failure:  lspInstallFailure{action: lspInstallRun, err: errors.New("network timeout")},
			wantKind: aiStatusInstallError,
			wantText: locales.LspInstallFailed(),
			wantTip:  "network timeout",
		},
		{
			name:     "testing connection",
			agent:    agents.Agent{ID: "antigravity", Preset: &presetNative, Status: agents.Ready, Launch: launch},
			loaded:   true,
			test:     &aiAgentTestState{running: true, launchKey: aiLaunchKey(launch)},
			wantKind: aiStatusTesting,
			wantText: locales.AiAgentTesting(),
			wantTip:  locales.AiAgentTesting(),
			wantSpin: true,
		},
		{
			name:   "test success uses title and version",
			agent:  agents.Agent{ID: "antigravity", Preset: &presetNative, Status: agents.Ready, Launch: launch},
			loaded: true,
			test: &aiAgentTestState{
				launchKey: aiLaunchKey(launch),
				info: &acp.AgentInfo{
					ProtocolVersion: 1,
					AgentInfo:       &acp.ClientInfo{Name: "agy", Title: "Antigravity", Version: "1.2.3"},
					AgentCapabilities: acp.AgentCapabilities{
						LoadSession:        true,
						PromptCapabilities: acp.PromptCapabilities{Image: true, EmbeddedContext: false},
					},
					AuthMethods: []acp.AuthMethod{{ID: "oauth", Name: "Google OAuth"}},
				},
			},
			wantKind: aiStatusTestSuccess,
			wantText: locales.AiAgentTestSuccess("Antigravity 1.2.3"),
			wantTip: strings.Join([]string{
				locales.AiAgentTipProtocol("1"),
				locales.AiAgentTipLoadSession(locales.AiAgentSupported()),
				locales.AiAgentTipPromptImage(locales.AiAgentSupported()),
				locales.AiAgentTipPromptEmbedded(locales.AiAgentNotSupported()),
				locales.AiAgentTipAuthMethods("Google OAuth"),
			}, "\n"),
		},
		{
			name:     "test failed",
			agent:    agents.Agent{ID: "antigravity", Preset: &presetNative, Status: agents.Ready, Launch: launch},
			loaded:   true,
			test:     &aiAgentTestState{launchKey: aiLaunchKey(launch), errText: "exit status 1\nfatal line"},
			wantKind: aiStatusTestFailed,
			wantText: locales.AiAgentTestFailed(),
			wantTip:  "exit status 1\nfatal line",
		},
		{
			name:     "stale test result ignored when launch changed",
			agent:    agents.Agent{ID: "antigravity", Preset: &presetNative, Status: agents.Ready, Launch: launch},
			loaded:   true,
			test:     &aiAgentTestState{launchKey: "other-cmd", errText: "old failure"},
			wantKind: aiStatusReady,
			wantText: locales.AiAgentReady(),
		},
		{
			name:     "ready",
			agent:    agents.Agent{ID: "antigravity", Preset: &presetNative, Status: agents.Ready, Launch: launch},
			loaded:   true,
			wantKind: aiStatusReady,
			wantText: locales.AiAgentReady(),
		},
		{
			name:     "missing CLI",
			agent:    agents.Agent{ID: "antigravity", Preset: &presetNative, Status: agents.MissingCLI, Detail: "not in PATH"},
			loaded:   true,
			wantKind: aiStatusMissingCLI,
			wantText: locales.AiAgentMissingCLI("agy"),
			wantTip:  "not in PATH",
		},
		{
			name:     "missing adapter",
			agent:    agents.Agent{ID: "codex", Preset: &presetAdapter, Status: agents.MissingAdapter},
			loaded:   true,
			adapter:  lspInstallServer{available: lspinstall.Availability{Supported: true}},
			wantKind: aiStatusMissingAdapter,
			wantText: locales.AiAgentMissingAdapter(),
			wantTip:  locales.AiAdapterMissingHint("codex-acp"),
		},
		{
			name:     "missing adapter unsupported reason",
			agent:    agents.Agent{ID: "codex", Preset: &presetAdapter, Status: agents.MissingAdapter},
			loaded:   true,
			adapter:  lspInstallServer{available: lspinstall.Availability{Reason: lspinstall.ReasonUnsupportedPlatform}},
			wantKind: aiStatusMissingAdapter,
			wantText: locales.AiAgentMissingAdapter(),
			wantTip:  locales.LspInstallUnsupportedPlatform(),
		},
		{
			name:     "needs node",
			agent:    agents.Agent{ID: "codex", Preset: &presetAdapter, Status: agents.NeedsNode},
			loaded:   true,
			wantKind: aiStatusNeedsNode,
			wantText: locales.AiAgentNeedsNode(),
			wantTip:  locales.LspInstallNeedsNode(),
		},
		{
			name:     "disabled",
			agent:    agents.Agent{ID: "antigravity", Preset: &presetNative, Status: agents.Disabled},
			loaded:   true,
			wantKind: aiStatusDisabled,
			wantText: locales.AiAgentDisabled(),
		},
		{
			name:     "invalid",
			agent:    agents.Agent{ID: "custom", Status: agents.Invalid, Detail: "empty command"},
			loaded:   true,
			wantKind: aiStatusInvalid,
			wantText: locales.AiAgentInvalid(),
			wantTip:  "empty command",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := aiAgentStatusFor(tc.agent, tc.detect, tc.loaded, tc.adapter, tc.job, tc.failure, tc.test)
			if got.kind != tc.wantKind || got.text != tc.wantText || got.tooltip != tc.wantTip || got.spinner != tc.wantSpin {
				t.Fatalf("status = %+v, want kind=%v text=%q tip=%q spin=%v",
					got, tc.wantKind, tc.wantText, tc.wantTip, tc.wantSpin)
			}
		})
	}

	if aiStatusColor(p, aiStatusReady) != p.Added ||
		aiStatusColor(p, aiStatusTestSuccess) != p.Added ||
		aiStatusColor(p, aiStatusProgress) != p.AccentText ||
		aiStatusColor(p, aiStatusTesting) != p.AccentText ||
		aiStatusColor(p, aiStatusDetecting) != p.AccentText ||
		aiStatusColor(p, aiStatusMissingCLI) != p.Warning ||
		aiStatusColor(p, aiStatusMissingAdapter) != p.Warning ||
		aiStatusColor(p, aiStatusNeedsNode) != p.Warning ||
		aiStatusColor(p, aiStatusInvalid) != p.Deleted ||
		aiStatusColor(p, aiStatusTestFailed) != p.Deleted ||
		aiStatusColor(p, aiStatusInstallError) != p.Deleted ||
		aiStatusColor(p, aiStatusDisabled) != p.Text3 {
		t.Fatal("unexpected AI status color mapping")
	}
}

func TestAIAgentMenuItems(t *testing.T) {
	presetNative := agents.Preset{ID: "antigravity", Name: "Antigravity", CLI: "agy", Kind: agents.KindNative, Homepage: "https://example.test"}
	presetAdapter := agents.Preset{ID: "claude-code", Name: "Claude Code", CLI: "claude", Kind: agents.KindAdapter, Adapter: "claude-agent-acp", Homepage: "https://example.test"}

	for _, tc := range []struct {
		name             string
		agent            agents.Agent
		overridden       bool
		adapterInstalled bool
		busy             bool
		testing          bool
		want             []aiAgentMenuItem
	}{
		{
			name:  "preset ready without override",
			agent: agents.Agent{ID: "antigravity", Preset: &presetNative, Status: agents.Ready},
			want: []aiAgentMenuItem{
				{action: aiMenuTest},
				{action: aiMenuEdit},
			},
		},
		{
			name:  "preset missing CLI offers homepage and disables test",
			agent: agents.Agent{ID: "antigravity", Preset: &presetNative, Status: agents.MissingCLI},
			want: []aiAgentMenuItem{
				{action: aiMenuTest, disabled: true},
				{action: aiMenuHomepage},
				{action: aiMenuEdit},
			},
		},
		{
			name:             "preset with override and installed adapter",
			agent:            agents.Agent{ID: "claude-code", Preset: &presetAdapter, Status: agents.Ready},
			overridden:       true,
			adapterInstalled: true,
			want: []aiAgentMenuItem{
				{action: aiMenuTest},
				{action: aiMenuEdit},
				{action: aiMenuOutput},
				{action: aiMenuReset},
				{action: aiMenuSep},
				{action: aiMenuUninstall, danger: true},
			},
		},
		{
			name:  "custom agent offers delete",
			agent: agents.Agent{ID: "my-qwen", Status: agents.Ready},
			want: []aiAgentMenuItem{
				{action: aiMenuTest},
				{action: aiMenuEdit},
				{action: aiMenuSep},
				{action: aiMenuDelete, danger: true},
			},
		},
		{
			name:             "testing disables menu actions",
			agent:            agents.Agent{ID: "claude-code", Preset: &presetAdapter, Status: agents.Ready},
			overridden:       true,
			adapterInstalled: true,
			testing:          true,
			want: []aiAgentMenuItem{
				{action: aiMenuTest, disabled: true},
				{action: aiMenuEdit, disabled: true},
				{action: aiMenuOutput},
				{action: aiMenuReset, disabled: true},
				{action: aiMenuSep},
				{action: aiMenuUninstall, disabled: true, danger: true},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := aiAgentMenuItems(tc.agent, tc.overridden, tc.adapterInstalled, tc.busy, tc.testing)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("menu items = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestAIAgentDraftConversionAndValidation(t *testing.T) {
	user := map[string]settings.AIAgent{
		"existing": {Name: "Existing", Command: []string{"existing-acp"}},
	}

	// Custom agent round-trip with quoted command and env.
	entry := settings.AIAgent{
		Name:    "My Agent",
		Command: []string{"/opt/my dir/agent", "--acp", "arg with space"},
		Env:     map[string]string{"KEY": "a=b", "EMPTY": ""},
	}
	draft := newAIAgentDraft("my-agent", entry)
	v := draft.validate("my-agent", nil, user)
	if !v.valid() || v.id != "my-agent" || !reflect.DeepEqual(v.agent, entry) {
		t.Fatalf("custom round-trip = %+v, want %+v", v, entry)
	}

	// New custom agent validation: invalid ID, duplicate ID, preset ID, empty command, bad quotes, bad env.
	for _, tc := range []struct {
		name           string
		draft          aiAgentDraft
		oldID          string
		preset         *agents.Preset
		wantIDErr      bool
		wantCommandErr bool
		wantEnvErr     bool
	}{
		{
			name:           "empty ID and empty command",
			draft:          aiAgentDraft{},
			wantIDErr:      true,
			wantCommandErr: true,
		},
		{
			name:      "invalid ID uppercase",
			draft:     aiAgentDraft{id: "MyAgent", command: "agent"},
			wantIDErr: true,
		},
		{
			name:      "duplicate custom ID",
			draft:     aiAgentDraft{id: "existing", command: "agent"},
			wantIDErr: true,
		},
		{
			name:      "duplicate preset ID",
			draft:     aiAgentDraft{id: "codex", command: "agent"},
			wantIDErr: true,
		},
		{
			name:           "unclosed command quote",
			draft:          aiAgentDraft{id: "valid-id", command: `"unclosed`},
			wantCommandErr: true,
		},
		{
			name:       "invalid env line",
			draft:      aiAgentDraft{id: "valid-id", command: "agent", env: "MISSING_EQUALS"},
			wantEnvErr: true,
		},
		{
			name:   "preset allows empty command and normalizes matching preset name",
			draft:  aiAgentDraft{id: "antigravity", name: "Antigravity", command: "", env: "FOO=bar"},
			oldID:  "antigravity",
			preset: aiAgentPreset("antigravity"),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := tc.draft.validate(tc.oldID, tc.preset, user)
			if (res.idErr != "") != tc.wantIDErr ||
				(res.commandErr != "") != tc.wantCommandErr ||
				(res.envErr != "") != tc.wantEnvErr {
				t.Fatalf("validation = %+v, want idErr=%v cmdErr=%v envErr=%v",
					res, tc.wantIDErr, tc.wantCommandErr, tc.wantEnvErr)
			}
			if tc.name == "preset allows empty command and normalizes matching preset name" {
				if res.agent.Name != "" || len(res.agent.Command) != 0 || !maps.Equal(res.agent.Env, map[string]string{"FOO": "bar"}) {
					t.Fatalf("preset normalized entry = %+v", res.agent)
				}
			}
		})
	}
}

func TestAIDefaultAgentOptions(t *testing.T) {
	list := []agents.Agent{
		{ID: "claude-code", Name: "Claude Code", Status: agents.MissingAdapter},
		{ID: "antigravity", Name: "Antigravity", Status: agents.Ready},
		{ID: "custom-a", Name: "Custom A", Status: agents.Ready},
	}

	// Empty configured -> Auto + ready agents.
	gotAuto := aiDefaultAgentOptions(list, "")
	wantAuto := []aiDefaultAgentOption{
		{id: "", label: locales.SettingAIDefaultAgentAuto()},
		{id: "antigravity", label: "Antigravity"},
		{id: "custom-a", label: "Custom A"},
	}
	if !reflect.DeepEqual(gotAuto, wantAuto) {
		t.Fatalf("auto options = %+v, want %+v", gotAuto, wantAuto)
	}

	// Ready configured -> no extra unavailable entry.
	gotReady := aiDefaultAgentOptions(list, "antigravity")
	if !reflect.DeepEqual(gotReady, wantAuto) {
		t.Fatalf("ready configured options = %+v, want %+v", gotReady, wantAuto)
	}

	// Unavailable known agent -> appended with its display name marked unavailable.
	gotUnavailKnown := aiDefaultAgentOptions(list, "claude-code")
	wantUnavailKnown := append(slices.Clone(wantAuto), aiDefaultAgentOption{
		id:          "claude-code",
		label:       locales.SettingAIDefaultAgentUnavailable("Claude Code"),
		unavailable: true,
	})
	if !reflect.DeepEqual(gotUnavailKnown, wantUnavailKnown) {
		t.Fatalf("unavailable known options = %+v, want %+v", gotUnavailKnown, wantUnavailKnown)
	}

	// Unavailable unknown/deleted ID -> appended with ID marked unavailable.
	gotUnavailUnknown := aiDefaultAgentOptions(list, "removed-agent")
	wantUnavailUnknown := append(slices.Clone(wantAuto), aiDefaultAgentOption{
		id:          "removed-agent",
		label:       locales.SettingAIDefaultAgentUnavailable("removed-agent"),
		unavailable: true,
	})
	if !reflect.DeepEqual(gotUnavailUnknown, wantUnavailUnknown) {
		t.Fatalf("unavailable unknown options = %+v, want %+v", gotUnavailUnknown, wantUnavailUnknown)
	}
}

func TestAITestConnectionGenerationDiscard(t *testing.T) {
	var state aiAgentsState
	launch := agents.LaunchCommand{Command: "/bin/agy", Args: []string{"acp"}}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	gen1 := state.beginTest("antigravity", launch, cancel)
	if gen1 != 1 || !state.tests["antigravity"].running {
		t.Fatalf("beginTest = gen %d, %+v", gen1, state.tests["antigravity"])
	}

	// Superseded generation is discarded.
	ctx2, cancel2 := context.WithCancel(t.Context())
	defer cancel2()
	gen2 := state.beginTest("antigravity", launch, cancel2)
	if gen2 != 2 || ctx.Err() == nil {
		t.Fatalf("second beginTest = gen %d, first ctx err = %v", gen2, ctx.Err())
	}
	if state.applyTestResult("antigravity", gen1, acp.AgentInfo{ProtocolVersion: 1}, nil) {
		t.Fatal("stale generation result was accepted")
	}
	if !state.tests["antigravity"].running || state.tests["antigravity"].info != nil {
		t.Fatalf("stale result modified running test: %+v", state.tests["antigravity"])
	}

	// Current generation is applied.
	if !state.applyTestResult("antigravity", gen2, acp.AgentInfo{ProtocolVersion: 1}, nil) {
		t.Fatal("current generation result was rejected")
	}
	if state.tests["antigravity"].running || state.tests["antigravity"].info == nil || ctx2.Err() != nil {
		t.Fatalf("applied test state = %+v", state.tests["antigravity"])
	}

	// Cleared test discards any late result.
	gen3 := state.beginTest("antigravity", launch, func() {})
	state.clearTest("antigravity")
	if state.applyTestResult("antigravity", gen3, acp.AgentInfo{ProtocolVersion: 1}, nil) {
		t.Fatal("late result after clearTest was accepted")
	}
}

func TestAITestErrorTooltipStderrTail(t *testing.T) {
	err := fmt.Errorf("acp: agent exited unexpectedly\nstderr: line1\nline2\nline3\nline4\nline5\nline6\nline7")
	got := aiTestErrorTooltip(err)
	want := "acp: agent exited unexpectedly\nline3\nline4\nline5\nline6\nline7"
	if got != want {
		t.Fatalf("aiTestErrorTooltip = %q, want %q", got, want)
	}
	if gotTimeout := aiTestErrorTooltip(context.DeadlineExceeded); gotTimeout != locales.AiAgentTestTimeout() {
		t.Fatalf("timeout tooltip = %q, want %q", gotTimeout, locales.AiAgentTestTimeout())
	}
}

func TestAIDisabledPanelAndSettingsSearchOrder(t *testing.T) {
	w := New(Options{SkipOnboarding: true})
	t.Cleanup(w.shutdown)
	w.set.AIEnabled = false
	w.applied = cloneSettings(w.set)
	w.aiOpen = true

	tt := ui.NewTester(w.View, 1280, 720)
	tt.Frame()

	if _, ok := tt.Find(locales.AiDisabledTitle()); !ok {
		t.Fatalf("disabled AI panel missing %q", locales.AiDisabledTitle())
	}
	if err := tt.Click(locales.AiGoToSettings()); err != nil {
		t.Fatalf("Click(%q): %v", locales.AiGoToSettings(), err)
	}
	if w.page.cat != catAI || w.activeTab() == nil || w.activeTab().kind != kindSettings {
		t.Fatalf("Go to Settings did not open catAI: cat=%v tab=%+v", w.page.cat, w.activeTab())
	}

	for _, key := range []string{"ai.enabled", "ai.panelSide", "ai.defaultAgent", "ai.agents"} {
		if _, ok := tt.Find(key); !ok {
			t.Errorf("catAI missing setting key %q", key)
		}
	}

	// Verify catAI ordering: ai.enabled < ai.panelSide < ai.defaultAgent < ai.agents.
	enabledRect, _ := tt.Find("ai.enabled")
	sideRect, _ := tt.Find("ai.panelSide")
	defaultRect, _ := tt.Find("ai.defaultAgent")
	agentsRect, _ := tt.Find("ai.agents")
	if !(enabledRect.Y < sideRect.Y && sideRect.Y < defaultRect.Y && defaultRect.Y < agentsRect.Y) {
		t.Fatalf("catAI order Y coords: enabled=%.1f side=%.1f default=%.1f agents=%.1f",
			enabledRect.Y, sideRect.Y, defaultRect.Y, agentsRect.Y)
	}

	// Settings search finds all AI keys and agent names.
	for _, query := range []string{"ai.enabled", "ai.defaultAgent", "ai.agents", "claude code", "antigravity"} {
		q := strings.ToLower(query)
		matches := false
		for _, k := range settings.Keys() {
			if categoryOf(k.Key) != catAI {
				continue
			}
			if w.settingMatches(k.Key, func(texts ...string) bool {
				for _, s := range texts {
					if strings.Contains(strings.ToLower(s), q) {
						return true
					}
				}
				return false
			}) {
				matches = true
				break
			}
		}
		if !matches {
			t.Errorf("settings search did not match %q", query)
		}
	}
}

func TestAIAdapterInstallActionsAndSnapshot(t *testing.T) {
	supported := lspInstallServer{available: lspinstall.Availability{Supported: true, Version: "1.0.0"}}
	installed := lspInstallServer{
		available: lspinstall.Availability{Supported: true, Version: "1.0.0"},
		installed: lspinstall.Installed{Version: "1.0.0", Command: []string{"/tmp/claude-agent-acp"}},
	}
	update := installed
	update.update = true
	unsupported := lspInstallServer{available: lspinstall.Availability{Reason: lspinstall.ReasonNeedsNode}}

	for _, tc := range []struct {
		name    string
		adapter lspInstallServer
		job     lspInstallJob
		want    lspInstallAction
	}{
		{"available", supported, lspInstallJob{}, lspInstallRun},
		{"installed", installed, lspInstallJob{}, lspInstallRemove},
		{"installed with update", update, lspInstallJob{}, lspInstallUpdate | lspInstallRemove},
		{"unsupported", unsupported, lspInstallJob{}, 0},
		{"installing", supported, lspInstallJob{action: lspInstallRun}, lspInstallCancel},
		{"removing", installed, lspInstallJob{action: lspInstallRemove}, 0},
		{"finished", supported, lspInstallJob{action: lspInstallRun, finished: true}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := aiAdapterInstallActionsFor(tc.adapter, tc.job); got != tc.want {
				t.Errorf("aiAdapterInstallActionsFor = %03b, want %03b", got, tc.want)
			}
		})
	}

	installer := lspinstall.New(lspinstall.Options{
		Root:     t.TempDir(),
		Env:      []string{"PATH=" + t.TempDir()},
		Platform: lspinstall.Platform{GOOS: "darwin", GOARCH: "arm64"},
	})
	snapshot := readLSPInstallSnapshot(t.Context(), installer, []string{"PATH=" + t.TempDir()}, nil)
	if !snapshot.adapters["claude-agent-acp"].available.Supported {
		t.Errorf("claude-agent-acp availability = %+v, want supported", snapshot.adapters["claude-agent-acp"].available)
	}
	if _, ok := snapshot.adapters["codex-acp"]; !ok {
		t.Fatal("missing codex-acp entry in adapter snapshot")
	}
	if len(snapshot.commands) != 0 {
		t.Fatalf("LSP commands polluted by adapters: %+v", snapshot.commands)
	}
}

func TestAIAgentFormAddAndEditFlow(t *testing.T) {
	w := New(Options{SkipOnboarding: true})
	t.Cleanup(w.shutdown)
	w.page.cat = catAI
	w.openSettingsPage()
	tt := ui.NewTester(w.View, 1100, 760)
	tt.Frame()

	// Open Add Agent form.
	if err := tt.Click(locales.AiAgentAdd()); err != nil {
		t.Fatalf("Click(%q): %v", locales.AiAgentAdd(), err)
	}
	if w.form == nil || w.form.id != "ai-agent-form" {
		t.Fatalf("expected ai-agent-form open, got %+v", w.form)
	}

	// Fill invalid ID and invalid env to check field-level errors.
	idBox, ok := tt.AccessByRole(ui.RoleTextField, locales.AiAgentID())
	if !ok {
		t.Fatal("missing AI ID field")
	}
	tt.ClickAt(idBox.Bounds.X+idBox.Bounds.W/2, idBox.Bounds.Y+idBox.Bounds.H/2)
	tt.Type("Bad ID")
	if _, ok := tt.Find(locales.AiAgentInvalidID()); !ok {
		t.Fatalf("expected invalid ID error %q", locales.AiAgentInvalidID())
	}

	// Fix ID and enter command, then submit.
	tt.Key(modFor(w.goos), ui.KeyA)
	tt.Type("my-qwen")
	cmdBox, ok := tt.AccessByRole(ui.RoleTextField, locales.AiAgentCommand())
	if !ok {
		t.Fatal("missing AI Command field")
	}
	tt.ClickAt(cmdBox.Bounds.X+cmdBox.Bounds.W/2, cmdBox.Bounds.Y+cmdBox.Bounds.H/2)
	tt.Type("qwen --acp")

	if err := tt.Click(locales.ActionSave()); err != nil {
		t.Fatalf("Click(%q): %v", locales.ActionSave(), err)
	}
	if w.form != nil {
		t.Fatalf("form remained open after save: %+v", w.form)
	}
	saved, ok := w.set.AIAgents["my-qwen"]
	if !ok || !slices.Equal(saved.Command, []string{"qwen", "--acp"}) {
		t.Fatalf("saved custom agent = %+v, ok=%v", saved, ok)
	}

	// Edit existing agent: ID should be read-only.
	w.openAIAgentForm("my-qwen")
	tt.Frame()
	idRO, ok := tt.AccessByRole(ui.RoleTextField, locales.AiAgentID())
	if !ok {
		t.Fatal("missing ID field when editing")
	}
	if idRO.Value != "my-qwen" {
		t.Fatalf("edit ID value = %q, want my-qwen", idRO.Value)
	}
	tt.ClickAt(idRO.Bounds.X+idRO.Bounds.W/2, idRO.Bounds.Y+idRO.Bounds.H/2)
	tt.Type("-changed")
	tt.Frame()
	if idRO2, _ := tt.AccessByRole(ui.RoleTextField, locales.AiAgentID()); idRO2.Value != "my-qwen" {
		t.Fatalf("read-only ID changed to %q", idRO2.Value)
	}
}

func TestSaveAIAgentCleanPresetRemoval(t *testing.T) {
	dir := t.TempDir()
	path := SettingsPath(dir)
	if err := os.WriteFile(path, []byte("// keep comment\n{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	w := New(Options{UserData: dir, SkipOnboarding: true})
	q := newUIQueue()
	w.updateFn = q.enqueue
	t.Cleanup(func() {
		w.shutdown()
		if w.lsp.install != nil {
			w.lsp.install.stop()
		}
	})
	waitForWrites := func() {
		waitUpdateUntil(t, q.ch, func() bool { return !w.settingsSaving }, "AI agent settings writes")
	}
	t.Cleanup(waitForWrites)

	// Disabling a preset writes it; re-enabling with no other overrides removes it cleanly.
	w.saveAIAgent(settings.AIAgentCodex, settings.AIAgent{Disabled: true})
	if !w.set.AIAgents[settings.AIAgentCodex].Disabled {
		t.Fatal("preset was not disabled in state")
	}
	w.saveAIAgent(settings.AIAgentCodex, settings.AIAgent{Disabled: false})
	if _, exists := w.set.AIAgents[settings.AIAgentCodex]; exists {
		t.Fatalf("empty preset override remained in state: %+v", w.set.AIAgents)
	}
	// The first write's UI callback starts the queued removal.
	waitForWrites()
	for _, toast := range w.toasts {
		if toast.ID == locales.SettingsSaveFailed() {
			t.Fatal("workbench failed to write AI agent settings")
		}
	}
	loaded, _, err := settings.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, exists := loaded.AIAgents[settings.AIAgentCodex]; exists {
		t.Fatalf("preset override remained on disk: %+v", loaded.AIAgents)
	}
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil || !strings.Contains(string(data), "// keep comment") {
		t.Fatalf("comment lost after save/remove: %q, err=%v", data, err)
	}
}
