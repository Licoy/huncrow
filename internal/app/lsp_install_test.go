package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/Licoy/huncrow/internal/lsp"
	"github.com/Licoy/huncrow/internal/lspinstall"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/workspace"
	"github.com/Licoy/huncrow/locales"
)

func TestLSPInstallSnapshotGeneration(t *testing.T) {
	s := lspInstallState{
		refreshGen: 1,
		jobs: map[string]lspInstallJob{
			"gopls":         {gen: 1, action: lspInstallRun},
			"rust-analyzer": {gen: 2, action: lspInstallRun},
			"clangd":        {gen: 3, action: lspInstallRun},
		},
	}
	progress := lspinstall.Progress{Stage: lspinstall.StageDownload, Done: 35, Total: 100}
	if s.applyProgress("gopls", 2, progress) || !s.applyProgress("gopls", 1, progress) || s.jobs["gopls"].progress != progress {
		t.Fatal("progress did not honor the individual job generation")
	}
	if !s.finishJob("gopls", 1, nil) || s.applyProgress("gopls", 1, progress) || !s.jobs["gopls"].finished {
		t.Fatal("completed installation should stay busy without accepting progress")
	}
	s.refreshGen = 2
	if !s.finishJob("rust-analyzer", 2, context.Canceled) || len(s.failures) != 0 {
		t.Fatal("another server's cancellation was ignored or shown as an error")
	}
	s.refreshGen = 3
	if fresh, _ := s.applySnapshot(2, lspInstallSnapshot{}); fresh {
		t.Fatal("an older refresh replaced the snapshot")
	}
	if len(s.jobs) != 3 || len(s.snapshot.commands) != 0 {
		t.Fatalf("stale snapshot mutated state: %+v", s.snapshot)
	}
	snapshot := lspInstallSnapshot{commands: map[string][]string{"gopls": {"managed-gopls"}}}
	if fresh, restart := s.applySnapshot(3, snapshot); !fresh || !restart {
		t.Fatal("latest refresh did not apply and request a restart")
	}
	if len(s.jobs) != 1 || s.jobs["clangd"].gen != 3 || !slices.Equal(s.snapshot.commands["gopls"], snapshot.commands["gopls"]) {
		t.Fatalf("refresh did not release completed jobs and install the new snapshot: jobs=%v, snapshot=%+v", s.jobs, s.snapshot)
	}
	if s.finishJob("gopls", 1, nil) {
		t.Fatal("stale completion was accepted after its job was released")
	}
}

func TestLSPInstallCompletionRefreshesSnapshot(t *testing.T) {
	root := t.TempDir()
	env := []string{"PATH=" + t.TempDir()}
	installer := lspinstall.New(lspinstall.Options{
		Root: root, Env: env,
		Platform: lspinstall.Platform{GOOS: "darwin", GOARCH: "arm64"},
	})
	state := &lspInstallState{
		epoch:      &lspInstallEpoch{env: env, ctx: t.Context(), installer: installer},
		refreshGen: 1,
		snapshot:   readLSPInstallSnapshot(t.Context(), installer, env, nil),
		jobs:       map[string]lspInstallJob{"clangd": {gen: 1, action: lspInstallRun}},
	}
	if len(state.snapshot.commands) != 0 {
		t.Fatalf("initial commands = %v, want none", state.snapshot.commands)
	}
	command := filepath.Join(root, "clangd", "fixture", "clangd.exe")
	if err := os.MkdirAll(filepath.Dir(command), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(command, []byte("fixture"), 0o700); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(map[string]lspinstall.Installed{"clangd": {Version: "fixture", Command: []string{command}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "state.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	w := &Workbench{lsp: lspState{install: state}}
	w.completeLSPInstallAction("clangd", 1, nil)
	state.epoch.workers.Wait()
	if state.refreshGen != 2 || !state.jobs["clangd"].finished {
		t.Fatalf("installation completion did not queue a fresh read: generation=%d, jobs=%v", state.refreshGen, state.jobs)
	}
	snapshot := readLSPInstallSnapshot(t.Context(), installer, env, nil)
	if got := snapshot.servers["clangd"]; got.installed.Version != "fixture" || !got.update || !got.available.Supported {
		t.Fatalf("refreshed clangd = %+v, want an installed version with an update", got)
	}
	if fresh, restart := state.applySnapshot(2, snapshot); !fresh || !restart || !slices.Equal(state.snapshot.commands["clangd"], []string{command}) {
		t.Fatalf("the fresh snapshot did not register clangd: %+v", state.snapshot)
	}
}

func TestLSPInstallProgressText(t *testing.T) {
	for _, tc := range []struct {
		progress lspinstall.Progress
		want     string
	}{
		{lspinstall.Progress{Stage: lspinstall.StageDownload, Done: 35}, locales.LspInstallDownloading()},
		{lspinstall.Progress{Stage: lspinstall.StageDownload, Done: 5, Total: 14}, locales.LspInstallDownloadingPercent(35)},
		{lspinstall.Progress{Stage: lspinstall.StageDownload, Done: 7, Total: 7}, locales.LspInstallDownloadingPercent(100)},
		{lspinstall.Progress{Stage: lspinstall.StageVerify}, locales.LspInstallVerifying()},
		{lspinstall.Progress{Stage: lspinstall.StageExtract}, locales.LspInstallExtracting()},
		{lspinstall.Progress{Stage: lspinstall.StageInstall}, locales.LspInstallDependencies()},
	} {
		if got := lspInstallProgressText(tc.progress); got != tc.want {
			t.Errorf("progress %+v = %q, want %q", tc.progress, got, tc.want)
		}
	}
}

func TestLSPInstallFailureText(t *testing.T) {
	for _, tc := range []struct {
		action lspInstallAction
		err    error
		want   string
	}{
		{lspInstallRun, fmt.Errorf("wrapped: %w", lspinstall.ErrChecksum), locales.LspInstallChecksumFailed()},
		{lspInstallRun, fmt.Errorf("wrapped: %w", context.Canceled), ""},
		{lspInstallRun, errors.New("network error"), locales.LspInstallFailed()},
		{lspInstallRemove, errors.New("state error"), locales.LspInstallRemoveFailed()},
		{lspInstallRun, nil, ""},
	} {
		if got := lspInstallFailureText(lspInstallFailure{action: tc.action, err: tc.err}); got != tc.want {
			t.Errorf("error %v = %q, want %q", tc.err, got, tc.want)
		}
	}
}

func TestLSPInstallCommandSources(t *testing.T) {
	w := &Workbench{set: settings.Defaults()}
	w.set.LSPServers = map[string]settings.LSPServer{"go": {Command: []string{"user-gopls"}}}
	w.applied = cloneSettings(w.set)
	w.lsp.install = &lspInstallState{snapshot: lspInstallSnapshot{commands: map[string][]string{
		"gopls": {"managed-gopls"}, "clangd": {"managed-clangd"},
	}}}
	for _, spec := range w.lspSpecs() {
		switch spec.Name {
		case "gopls":
			if spec.Source != lsp.SourceUser || !slices.Equal(spec.Command, []string{"user-gopls"}) {
				t.Fatalf("configured gopls = %+v", spec)
			}
		case "clangd":
			if spec.Source != lsp.SourceInstalled || !slices.Equal(spec.Command, []string{"managed-clangd"}) {
				t.Fatalf("managed clangd = %+v", spec)
			}
		case "rust-analyzer":
			if spec.Source != lsp.SourcePath || !slices.Equal(spec.Command, []string{"rust-analyzer"}) {
				t.Fatalf("unmanaged rust-analyzer = %+v", spec)
			}
		}
	}
	defaults := lspServerDefaults("gopls")
	form := lspServerForm{defaults: defaults, draft: newLSPServerDraft("gopls", settings.LSPServer{})}
	spec, message := form.commandToCheck(w.lspDefaultCommand(defaults))
	if message != "" || !slices.Equal(spec.Command, []string{"managed-gopls"}) {
		t.Fatalf("blank command check = %v, %q, want the inherited managed command", spec.Command, message)
	}
	form.draft.command = "gopls"
	name, entry, message := form.draft.validate("gopls", w.set.LSPServers)
	if message != "" {
		t.Fatal(message)
	}
	w.saveLSPServer(defaults, name, name, &entry)
	if got := w.set.LSPServers[name].Command; !slices.Equal(got, []string{"gopls"}) {
		t.Fatalf("explicit PATH command = %v, want it preserved while a managed command exists", got)
	}
	entry.Command = nil
	w.saveLSPServer(defaults, name, name, &entry)
	if _, ok := w.set.LSPServers[name]; ok {
		t.Fatal("an empty command persisted the inherited managed path")
	}
}

func TestLSPInstallActions(t *testing.T) {
	available := lspInstallServer{available: lspinstall.Availability{Supported: true}}
	availableOnPath := available
	availableOnPath.onPath = true
	update := available
	update.update = true
	unsupported := lspInstallServer{available: lspinstall.Availability{Reason: lspinstall.ReasonNeedsGo}, update: true}
	for _, tc := range []struct {
		name   string
		spec   lsp.ServerSpec
		server lspInstallServer
		job    lspInstallJob
		want   lspInstallAction
	}{
		{"available", lsp.ServerSpec{Builtin: true}, available, lspInstallJob{}, lspInstallRun},
		{"available on path", lsp.ServerSpec{Builtin: true}, availableOnPath, lspInstallJob{}, 0},
		{"installed", lsp.ServerSpec{Builtin: true, Source: lsp.SourceInstalled}, available, lspInstallJob{}, lspInstallRemove},
		{"installed on path", lsp.ServerSpec{Builtin: true, Source: lsp.SourceInstalled}, availableOnPath, lspInstallJob{}, lspInstallRemove},
		{"new version", lsp.ServerSpec{Builtin: true, Source: lsp.SourceInstalled}, update, lspInstallJob{}, lspInstallUpdate | lspInstallRemove},
		{"unsupported", lsp.ServerSpec{Builtin: true}, unsupported, lspInstallJob{}, 0},
		{"unsupported update", lsp.ServerSpec{Builtin: true, Source: lsp.SourceInstalled}, unsupported, lspInstallJob{}, lspInstallRemove},
		{"user command", lsp.ServerSpec{Builtin: true, Source: lsp.SourceUser}, available, lspInstallJob{}, 0},
		{"custom", lsp.ServerSpec{}, available, lspInstallJob{}, 0},
		{"preset default", lsp.ServerSpec{PresetDefault: true, Source: lsp.SourceUser}, available, lspInstallJob{}, lspInstallRun},
		{"preset default on path", lsp.ServerSpec{PresetDefault: true, Source: lsp.SourceUser}, availableOnPath, lspInstallJob{}, 0},
		{"preset installed", lsp.ServerSpec{PresetDefault: true, Source: lsp.SourceInstalled}, available, lspInstallJob{}, lspInstallRemove},
		{"preset update", lsp.ServerSpec{PresetDefault: true, Source: lsp.SourceInstalled}, update, lspInstallJob{}, lspInstallUpdate | lspInstallRemove},
		{"preset modified command", lsp.ServerSpec{Source: lsp.SourceUser}, available, lspInstallJob{}, 0},
		{"preset unsupported", lsp.ServerSpec{PresetDefault: true, Source: lsp.SourceUser}, unsupported, lspInstallJob{}, 0},
		{"installing", lsp.ServerSpec{Builtin: true}, available, lspInstallJob{action: lspInstallRun}, lspInstallCancel},
		{"updating", lsp.ServerSpec{Builtin: true, Source: lsp.SourceInstalled}, update, lspInstallJob{action: lspInstallUpdate}, lspInstallCancel},
		{"uninstalling", lsp.ServerSpec{Builtin: true, Source: lsp.SourceInstalled}, update, lspInstallJob{action: lspInstallRemove}, 0},
		{"awaiting snapshot", lsp.ServerSpec{Builtin: true}, available, lspInstallJob{action: lspInstallRun, finished: true}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := lspInstallActionsFor(tc.spec, tc.server, tc.job); got != tc.want {
				t.Errorf("actions = %03b, want %03b", got, tc.want)
			}
		})
	}
}

func TestLSPInstallSnapshotOnPath(t *testing.T) {
	binDir := t.TempDir()
	name := "gopls"
	if os.PathSeparator == '\\' {
		name += ".exe"
	}
	if err := os.WriteFile(filepath.Join(binDir, name), []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	env := []string{"PATH=" + binDir}
	installer := lspinstall.New(lspinstall.Options{
		Root: t.TempDir(), Env: env,
		Platform: lspinstall.Platform{GOOS: "darwin", GOARCH: "arm64"},
	})
	snapshot := readLSPInstallSnapshot(t.Context(), installer, env, lsp.Builtin())
	if !snapshot.servers["gopls"].onPath {
		t.Fatal("gopls on PATH was not marked as onPath")
	}
	if snapshot.servers["clangd"].onPath {
		t.Fatal("missing clangd was marked as onPath")
	}
}

func TestLSPInstallSnapshotIncludesManagedPresets(t *testing.T) {
	binDir := t.TempDir()
	probe := "vue-language-server.cmd"
	if err := os.WriteFile(filepath.Join(binDir, probe), []byte("fixture"), 0o700); err != nil {
		t.Fatal(err)
	}
	env := []string{"PATH=" + binDir}
	installer := lspinstall.New(lspinstall.Options{
		Root: t.TempDir(), Env: env,
		Platform: lspinstall.Platform{GOOS: "darwin", GOARCH: "arm64"},
	})
	snapshot := readLSPInstallSnapshot(t.Context(), installer, env, []lsp.ServerSpec{
		{
			Name: "vue-language-server", Source: lsp.SourceUser, PresetDefault: true,
			Command: []string{"missing-wrapper", "--stdio"}, ProbeCommand: []string{probe, "--stdio"},
		},
		{Name: "lua-language-server", Source: lsp.SourceUser, PresetDefault: true, Command: []string{"lua-language-server"}},
		{Name: "custom", Source: lsp.SourceUser, Command: []string{"custom-server"}},
	})
	vue, ok := snapshot.servers["vue-language-server"]
	if !ok {
		t.Fatal("managed preset was not included in the snapshot")
	}
	if !vue.onPath || !vue.available.Supported || vue.available.Size != 0 {
		t.Fatalf("managed preset snapshot = %+v", vue)
	}
	if _, ok := snapshot.servers["lua-language-server"]; ok {
		t.Error("a preset without a manifest entry was included in the snapshot")
	}
	if _, ok := snapshot.servers["custom"]; ok {
		t.Error("a custom server was included in the snapshot")
	}
}

func TestLSPInstallPresetCommandSources(t *testing.T) {
	presets := lsp.Presets(runtime.GOOS)
	i := slices.IndexFunc(presets, func(preset lsp.Preset) bool { return preset.ID == "vue-language-server" })
	if i < 0 {
		t.Fatal("missing vue preset")
	}
	preset := presets[i]
	entry := settings.LSPServer{
		Command: preset.Command, Languages: preset.Languages,
		FileTypes: slices.Sorted(maps.Keys(preset.FileTypes)),
	}
	managed := []string{"/managed/node", "/managed/vue-language-server.js", "--stdio"}
	w := &Workbench{set: settings.Defaults(), goos: runtime.GOOS}
	w.set.LSPServers = map[string]settings.LSPServer{preset.Name: entry}
	w.lsp.install = &lspInstallState{snapshot: lspInstallSnapshot{
		commands: map[string][]string{preset.Name: managed},
	}}
	spec := testAppSpec(t, w.lspSpecs(), preset.Name)
	if spec.Source != lsp.SourceInstalled || !spec.PresetDefault || !slices.Equal(spec.Command, managed) {
		t.Fatalf("managed preset spec = %+v", spec)
	}

	entry.Command = []string{"custom-vue", "--stdio"}
	w.set.LSPServers = map[string]settings.LSPServer{preset.Name: entry}
	spec = testAppSpec(t, w.lspSpecs(), preset.Name)
	if spec.Source != lsp.SourceUser || spec.PresetDefault || !slices.Equal(spec.Command, entry.Command) {
		t.Fatalf("modified preset spec = %+v", spec)
	}
}

func testAppSpec(t *testing.T, specs []lsp.ServerSpec, name string) lsp.ServerSpec {
	t.Helper()
	i := slices.IndexFunc(specs, func(spec lsp.ServerSpec) bool { return spec.Name == name })
	if i < 0 {
		t.Fatalf("missing %q spec", name)
	}
	return specs[i]
}

func TestLSPInstallSnapshotFollowsServerSettings(t *testing.T) {
	for _, tc := range []struct {
		name string
		ws   *workspace.Workspace
	}{
		{"without workspace", nil},
		{"with workspace", &workspace.Workspace{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			state := &lspInstallState{epoch: &lspInstallEpoch{env: []string{"PATH="}, ctx: ctx, cancel: cancel}, refreshGen: 1}
			w := &Workbench{ws: tc.ws, set: settings.Defaults(), lsp: lspState{install: state}}
			w.set.LSPEnabled = false
			old := cloneSettings(w.set)
			w.set.LSPServers = map[string]settings.LSPServer{
				"vue-language-server": {Command: []string{"vue-language-server", "--stdio"}},
			}
			w.settingsChanged(old, w.set)
			state.epoch.workers.Wait()
			if state.refreshGen != 2 {
				t.Fatalf("server settings change did not refresh the install snapshot: generation=%d", state.refreshGen)
			}
		})
	}
}

func TestLSPFormProbeManagedPreset(t *testing.T) {
	winPresets := lsp.Presets("windows")
	i := slices.IndexFunc(winPresets, func(preset lsp.Preset) bool { return preset.ID == "vue-language-server" })
	if i < 0 {
		t.Fatal("missing windows vue preset")
	}
	preset := winPresets[i]
	managed := []string{"/managed/node", "/managed/vue-language-server.js", "--stdio"}
	w := &Workbench{
		set:  settings.Defaults(),
		goos: "windows",
		lsp: lspState{install: &lspInstallState{snapshot: lspInstallSnapshot{
			commands: map[string][]string{preset.Name: managed},
		}}},
	}

	// Editing an installed preset probes the managed command without ProbeCommand.
	form := &lspServerForm{
		oldName: preset.Name,
		draft:   newLSPPresetDraft(preset),
		presets: winPresets,
	}
	spec, message := form.commandToCheck(form.defaultCommandFor(w))
	if message != "" || !slices.Equal(spec.Command, managed) || len(spec.ProbeCommand) != 0 {
		t.Fatalf("managed preset probe spec = %+v, message=%q", spec, message)
	}

	// Renaming invalidates testInput and stops using the managed command.
	before := form.testInput(w)
	form.draft.name = "custom-vue"
	after := form.testInput(w)
	if before == after {
		t.Fatal("renaming a preset did not invalidate probe input")
	}
	spec, message = form.commandToCheck(form.defaultCommandFor(w))
	if message != "" || !slices.Equal(spec.Command, preset.Command) {
		t.Fatalf("renamed preset probe spec = %+v, message=%q", spec, message)
	}

	// Editing a preset with a modified command keeps the user's command.
	form.draft.name = preset.Name
	form.draft.command = "custom-vue --stdio"
	spec, message = form.commandToCheck(form.defaultCommandFor(w))
	if message != "" || !slices.Equal(spec.Command, []string{"custom-vue", "--stdio"}) || len(spec.ProbeCommand) != 0 {
		t.Fatalf("modified preset probe spec = %+v, message=%q", spec, message)
	}

	// An unmanaged Windows preset keeps ProbeCommand and InstallHint for probing.
	w.lsp.install = nil
	form.draft = newLSPPresetDraft(preset)
	spec, message = form.commandToCheck(form.defaultCommandFor(w))
	if message != "" || !slices.Equal(spec.Command, preset.Command) ||
		!slices.Equal(spec.ProbeCommand, []string{"vue-language-server.cmd", "--stdio"}) ||
		spec.InstallHint != preset.InstallHint {
		t.Fatalf("unmanaged windows preset probe spec = %+v, message=%q", spec, message)
	}
}

func TestLSPDeleteManagedPresetUninstallsPackage(t *testing.T) {
	userData := t.TempDir()
	lspRoot := filepath.Join(userData, "lsp")
	binDir := t.TempDir()
	nodeName := "node"
	if runtime.GOOS == "windows" {
		nodeName = "node.exe"
	}
	nodePath := filepath.Join(binDir, nodeName)
	if err := os.WriteFile(nodePath, []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	const presetName = "vue-language-server"
	const version = "3.3.14"
	versionDir := filepath.Join(lspRoot, presetName, version)
	entryPath := filepath.Join(versionDir, "node_modules", "@vue", "language-server", "bin", "vue-language-server.js")
	if err := os.MkdirAll(filepath.Dir(entryPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(entryPath, []byte("console.log('fixture')\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	managedCmd := []string{nodePath, entryPath, "--stdio"}
	stateData, err := json.Marshal(map[string]any{
		presetName: map[string]any{
			"version": version,
			"command": managedCmd,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lspRoot, "state.json"), stateData, 0o600); err != nil {
		t.Fatal(err)
	}

	env := []string{"PATH=" + binDir}
	installer := lspinstall.New(lspinstall.Options{Root: lspRoot, Env: env})
	if _, ok := installer.Installed(presetName); !ok {
		t.Fatal("fixture managed installation was not recognized as installed")
	}

	presets := lsp.Presets(runtime.GOOS)
	i := slices.IndexFunc(presets, func(preset lsp.Preset) bool { return preset.ID == presetName })
	if i < 0 {
		t.Fatal("missing vue preset")
	}
	preset := presets[i]

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	state := &lspInstallState{
		epoch: &lspInstallEpoch{env: env, ctx: ctx, cancel: cancel, installer: installer},
		snapshot: lspInstallSnapshot{
			servers: map[string]lspInstallServer{
				presetName: {installed: lspinstall.Installed{Version: version, Command: managedCmd}},
			},
			commands: map[string][]string{presetName: managedCmd},
		},
	}
	updates := make(chan func(), 16)
	w := &Workbench{
		ctx:      ctx,
		goos:     runtime.GOOS,
		opts:     Options{UserData: userData},
		set:      settings.Defaults(),
		lsp:      lspState{install: state},
		updateFn: func(fn func()) { updates <- fn },
	}
	w.set.LSPServers = map[string]settings.LSPServer{
		presetName: {
			Command: preset.Command, Languages: preset.Languages,
			FileTypes: slices.Sorted(maps.Keys(preset.FileTypes)),
		},
		"custom": {Command: []string{"custom-lsp"}, FileTypes: []string{".custom"}},
	}
	w.applied = cloneSettings(w.set)

	w.confirmDeleteLSPServer("custom")
	if w.ask == nil || w.ask.body != "" {
		t.Fatalf("custom server delete prompt = %+v, want empty body", w.ask)
	}
	w.confirmDeleteLSPServer(presetName)
	if w.ask == nil || w.ask.body != locales.LspServerDeleteManagedBody() {
		t.Fatalf("managed preset delete prompt = %+v, want managed uninstall body", w.ask)
	}

	w.deleteLSPServer(presetName)
	for len(state.jobs) > 0 {
		(<-updates)()
	}
	state.epoch.workers.Wait()
	w.settingsJobs.Wait()
	for len(updates) > 0 {
		(<-updates)()
	}

	if _, exists := w.set.LSPServers[presetName]; exists {
		t.Fatal("deleted preset remained in settings")
	}
	if _, ok := installer.Installed(presetName); ok {
		t.Fatal("deleting managed preset left package installed in state.json")
	}
	if _, err := os.Stat(versionDir); !os.IsNotExist(err) {
		t.Fatalf("version directory %s still exists after delete: %v", versionDir, err)
	}
}

func TestLSPPresetCanManageAndLookupCommand(t *testing.T) {
	w := &Workbench{}
	if w.lspPresetCanManage("vue-language-server") {
		t.Error("empty UserData must not advertise managed preset installation")
	}
	w.opts.UserData = t.TempDir()
	if !w.lspPresetCanManage("vue-language-server") {
		t.Error("vue-language-server should be manageable when UserData is configured")
	}
	if w.lspPresetCanManage("lua-language-server") {
		t.Error("lua-language-server should not be reported as manageable")
	}

	winPresets := lsp.Presets("windows")
	i := slices.IndexFunc(winPresets, func(preset lsp.Preset) bool { return preset.ID == "vue-language-server" })
	if i < 0 {
		t.Fatal("missing windows vue preset")
	}
	if got, want := lspPresetLookupCommand(winPresets[i]), []string{"vue-language-server.cmd", "--stdio"}; !slices.Equal(got, want) {
		t.Errorf("windows preset lookup command = %q, want %q", got, want)
	}
	linuxPresets := lsp.Presets("linux")
	i = slices.IndexFunc(linuxPresets, func(preset lsp.Preset) bool { return preset.ID == "vue-language-server" })
	if i < 0 {
		t.Fatal("missing linux vue preset")
	}
	if got, want := lspPresetLookupCommand(linuxPresets[i]), []string{"vue-language-server", "--stdio"}; !slices.Equal(got, want) {
		t.Errorf("linux preset lookup command = %q, want %q", got, want)
	}
}

func TestLSPInstallCancelKeepsServerBusy(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s := &lspInstallState{jobs: map[string]lspInstallJob{
		"clangd": {gen: 1, action: lspInstallRun, cancel: cancel},
	}}
	w := &Workbench{lsp: lspState{install: s}}
	w.cancelLSPInstall("clangd")
	if ctx.Err() != context.Canceled || s.jobs["clangd"].cancel != nil || s.jobs["clangd"].text() != locales.LspInstallCanceling() {
		t.Fatalf("cancel did not stop the job and retain its progress row: %+v", s.jobs["clangd"])
	}
}

func TestLSPInstallStopDrainsWorkers(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	resolveCtx, resolveCancel := context.WithCancel(t.Context())
	s := &lspInstallState{
		epoch: &lspInstallEpoch{ctx: ctx, cancel: cancel}, resolveCancel: resolveCancel, refreshGen: 1,
		jobs: map[string]lspInstallJob{"clangd": {gen: 1, action: lspInstallRun}},
	}
	var drainedEpoch, drainedResolver bool
	s.epoch.workers.Go(func() {
		<-ctx.Done()
		drainedEpoch = true
	})
	s.resolver.Go(func() {
		<-resolveCtx.Done()
		drainedResolver = true
	})
	s.stop()
	if !drainedEpoch || !drainedResolver {
		t.Fatal("shutdown returned before installer and environment work was drained")
	}
	if fresh, _ := s.applySnapshot(1, lspInstallSnapshot{}); fresh || s.finishJob("clangd", 1, nil) {
		t.Fatal("shutdown accepted a stale snapshot or operation completion")
	}
}

func TestLSPInstallEnvChangeKeepsRunningJobs(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s := &lspInstallState{
		epoch: &lspInstallEpoch{env: []string{"PATH=/a"}, ctx: ctx, cancel: cancel},
		jobs:  map[string]lspInstallJob{"clangd": {gen: 1, action: lspInstallRun}},
	}
	w := &Workbench{lsp: lspState{install: s}}
	if w.configureLSPInstaller([]string{"PATH=/b"}) || ctx.Err() != nil || len(s.jobs) != 1 {
		t.Fatal("another environment canceled a running install")
	}
	s.jobs["clangd"] = lspInstallJob{gen: 1, action: lspInstallRun, finished: true}
	if s.busy() {
		t.Fatal("a finished job still counts as running")
	}
}
