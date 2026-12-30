package app

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/lsp"
	"github.com/Licoy/huncrow/internal/shellenv"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

const lspProbeTimeout = 20 * time.Second

type lspServerForm struct {
	oldName  string
	dialog   *formDialog
	draft    *lspServerDraft
	defaults lsp.ServerSpec
	preset   *lsp.Preset
	presets  []lsp.Preset
	builtins []lsp.ServerSpec
	test     lspProbeTest
}

func (w *Workbench) openLSPServerForm(oldName string) {
	defaults := lspServerDefaults(oldName)
	draft := newLSPServerDraft(oldName, lspUserServer(w.set.LSPServers, defaults, oldName))
	w.openLSPServerFormWith(oldName, defaults, draft, nil)
}

func (w *Workbench) openLSPPresetForm(preset lsp.Preset) {
	cp := preset
	w.openLSPServerFormWith("", lsp.ServerSpec{}, newLSPPresetDraft(preset), &cp)
}

func (w *Workbench) openLSPServerFormWith(oldName string, defaults lsp.ServerSpec, draft *lspServerDraft, preset *lsp.Preset) {
	d := &formDialog{
		id: "lsp-server-form", title: locales.LspServerAdd(), primary: locales.ActionSave(), wide: true, noEnterSubmit: true,
	}
	if oldName != "" {
		d.title = locales.LspServerEdit(oldName)
	}
	f := &lspServerForm{
		oldName:  oldName,
		dialog:   d,
		draft:    draft,
		defaults: defaults,
		preset:   preset,
		presets:  lsp.Presets(w.goos),
		builtins: lsp.Builtin(),
	}
	d.body = func(c *ui.Context, p *theme.Palette, _ *formDialog) { f.body(c, p, w) }
	d.rules = []formRule{{check: func() string {
		_, _, message := draft.validate(oldName, w.set.LSPServers)
		return message
	}}}
	d.cancel = func() { f.test.clear(d) }
	d.submit = func() {
		name, entry, message := draft.validate(oldName, w.set.LSPServers)
		if message == "" {
			var probed *lsp.ProbeResult
			if f.test.result != nil && f.test.input == f.testInput(w) {
				cp := *f.test.result
				probed = &cp
			}
			w.dismissForm(d)
			w.saveLSPServer(defaults, oldName, name, &entry)
			if oldName != "" && oldName != name {
				delete(w.lsp.probed, oldName)
			}
			if probed != nil {
				specs := w.lspSpecs()
				if i := slices.IndexFunc(specs, func(s lsp.ServerSpec) bool { return s.Name == name }); i >= 0 {
					w.recordLSPProbe(name, specs[i].Command, slices.Contains(probed.Features, "formatting"))
				}
			}
			// Saving unchanged settings restarts nothing, yet the user may
			// have fixed the server outside them (installed it, say).
			w.restartStuckLSPServer(name)
		}
	}
	w.showForm(d)
}

func (f *lspServerForm) body(c *ui.Context, p *theme.Palette, w *Workbench) {
	d, draft := f.dialog, f.draft
	if f.test.active() && f.test.input != f.testInput(w) {
		f.test.clear(d)
	}
	setupDialogScroll(c.Key("lsp-form-scroll")).Shrink(1).Gap(theme.Space8).Children(func() {
		if f.preset != nil {
			f.presetNote(c.Key("lsp-form-preset-note"), p, w, *f.preset)
		}
		if !f.defaults.Builtin {
			lspFormField(c.Key("name-field"), p, locales.LspServerName(), locales.LspServerNameHint(), func() {
				d.input(c.Key("lsp-form-name"), p, locales.LspServerName(), &draft.name, true).
					OnChange(func() { d.edit(nil) })
			})
		}
		f.commandField(c.Key("command-field"), p, w)
		languageExample := locales.LspServerLanguagesPlaceholder()
		if f.defaults.Builtin {
			languageExample = strings.Join(f.defaults.Languages, ", ")
		}
		f.tokenField(c.Key("languages-field"), p, lspTokenField{
			key: "lsp-form-languages", label: locales.LspServerLanguages(), example: languageExample,
			hint: locales.LspServerLanguagesHint(), draft: &draft.languages,
		})
		f.fileTypesField(c.Key("file-types-field"), p)
		d.check(c.Key("lsp-form-enabled"), p, locales.LspServerEnabled(), &draft.enabled, false)
		f.advancedFields(c.Key("advanced-fields"), p)
	})
}

func (f *lspServerForm) presetNote(c *ui.Context, p *theme.Palette, w *Workbench, preset lsp.Preset) {
	ui.Column(c).AlignItems(ui.Stretch).Padding(theme.Space8, theme.Space10).Gap(theme.Space6).
		Radius(theme.RadiusM).Background(p.Chrome).Border(theme.Hairline, p.Line).Children(func() {
		if preset.InstallHint != "" {
			services, hint := c.Services(), preset.InstallHint
			note := locales.LspPresetInstallNote(preset.Language, preset.Name)
			if w.lspPresetCanManage(preset.ID) {
				note = locales.LspPresetManagedInstallNote(preset.Language, preset.Name)
			}
			ui.Text(c, note).
				FontSize(theme.FontSmall).TextColor(p.Text2)
			ui.Row(c).Gap(theme.Space6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, hint).Grow(1).MinWidth(0).Font(theme.CodeFont).FontSize(theme.FontSmall).
					TextColor(p.Text).Selectable()
				IconButton{Icon: icons.Copy, Label: locales.ActionCopyCommand()}.Build(c.Key("lsp-form-copy-install")).
					OnClick(func() {
						services.WriteClipboard(hint)
						w.toast(locales.LspCommandCopied())
					})
			})
			return
		}
		ui.Row(c).Wrap().Gap(theme.Space6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, locales.LspPresetHomepageNote(preset.Language, preset.Name)).
				FontSize(theme.FontSmall).TextColor(p.Text2)
			if preset.Homepage != "" {
				url := preset.Homepage
				lspLinkButton(c.Key("lsp-form-homepage"), p, locales.LspPresetHomepage(), icons.ExternalLink).
					OnClick(func() { w.services.OpenURL(url) })
			}
		})
	})
}

func (f *lspServerForm) fileTypesField(c *ui.Context, p *theme.Palette) {
	lspFormField(c, p, locales.LspServerFileTypes(), locales.LspServerFileTypesHint(), func() {
		ui.TokenField(c.Key("lsp-form-file-types"), &f.draft.fileTypes.tokens, nil).
			Placeholder(locales.LspServerFileTypesPlaceholder()).Label(locales.LspServerFileTypes()).
			Query(&f.draft.fileTypes.query).OnChange(func() { f.dialog.edit(nil) })
		if f.defaults.Builtin {
			defaults := strings.Join(slices.Sorted(maps.Keys(f.defaults.FileTypes)), ", ")
			ui.Text(c, locales.LspServerDefaultFileTypes(defaults)).FontSize(theme.FontSmall).TextColor(p.Text3)
		}
	})
}

func (f *lspServerForm) commandField(c *ui.Context, p *theme.Palette, w *Workbench) {
	d := f.dialog
	placeholder := locales.LspServerCommandPlaceholder()
	if f.defaults.Builtin {
		placeholder = shellenv.JoinCommandLine(w.lspDefaultCommand(f.defaults))
	}
	advice := lspRuntimeMisuseAdvice(
		f.draft.command, f.draft.languages.values(), f.draft.fileTypes.values(), f.presets, f.builtins,
	)
	hint := locales.LspServerCommandHint()
	if advice.runtime != "" {
		hint = ""
	}
	lspFormField(c, p, locales.LspServerCommand(), hint, func() {
		ui.Row(c).Gap(theme.Space6).AlignItems(ui.Center).Children(func() {
			command := d.input(c.Key("lsp-form-command"), p, locales.LspServerCommand(), &f.draft.command, f.defaults.Builtin).
				Font(theme.CodeFont).Placeholder(placeholder)
			command.OnChange(func() { d.edit(nil) })
			IconButton{Icon: icons.Play, Label: locales.LspTestServer(), Framed: true, Disabled: f.test.running}.
				Build(c.Key("lsp-form-test")).OnClick(func() { f.runProbe(w) })
		})
		if advice.runtime != "" {
			f.runtimeWarningView(c.Key("lsp-form-runtime-warning"), p, advice)
		}
		if f.test.active() {
			f.probeResultView(c.Key("lsp-form-test-result"), p, w)
			if f.test.isolated {
				ui.Text(c, locales.LspProbeIsolated()).FontSize(theme.FontSmall).TextColor(p.Text2)
			}
		}
	})
}

func (f *lspServerForm) runtimeWarningView(c *ui.Context, p *theme.Palette, advice lspRuntimeAdvice) {
	ui.Row(c).Wrap().Gap(theme.Space6).AlignItems(ui.Center).Children(func() {
		switch {
		case advice.preset != nil:
			preset := *advice.preset
			ui.Text(c, locales.LspRuntimeMisusePreset(advice.runtime, preset.Language, preset.Name)).
				FontSize(theme.FontSmall).TextColor(p.Warning)
			lspLinkButton(c.Key("lsp-form-use-preset"), p, locales.LspUsePreset(), nil).
				OnClick(func() {
					f.draft.applyPreset(preset)
					cp := preset
					f.preset = &cp
					f.test.clear(f.dialog)
					f.dialog.edit(nil)
				})
		case advice.builtinName != "":
			ui.Text(c, locales.LspRuntimeMisuseBuiltin(advice.runtime, advice.builtinName)).
				FontSize(theme.FontSmall).TextColor(p.Warning)
		default:
			ui.Text(c, locales.LspRuntimeMisuse(advice.runtime)).
				FontSize(theme.FontSmall).TextColor(p.Warning)
		}
	})
}

func (f *lspServerForm) probeResultView(c *ui.Context, p *theme.Palette, w *Workbench) {
	if f.test.running {
		ui.Row(c).Gap(theme.Space6).AlignItems(ui.Center).Children(func() {
			ui.Spinner(c).FontSize(theme.IconSmall).TextColor(p.Text2).Shrink(0)
			ui.Text(c, locales.LspTestingServer()).FontSize(theme.FontSmall).TextColor(p.Text2)
		})
		return
	}
	if f.test.result != nil {
		res := *f.test.result
		ui.Column(c).AlignItems(ui.Stretch).Gap(theme.Space4).Children(func() {
			ui.Row(c).Gap(theme.Space6).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, icons.Check).FontSize(theme.IconSmall).TextColor(p.Added).Shrink(0)
				ui.Text(c, lspProbeSuccessText(res)).FontSize(theme.FontSmall).TextColor(p.Added).Selectable()
			})
			if feat := lspProbeFeaturesText(res.Features); feat != "" {
				ui.Text(c, feat).FontSize(theme.FontSmall).TextColor(p.Text2).Selectable()
			}
		})
		return
	}
	ui.Column(c).AlignItems(ui.Stretch).Gap(theme.Space6).Children(func() {
		if f.test.errMessage != "" {
			ui.Text(c, f.test.errMessage).FontSize(theme.FontSmall).TextColor(p.Deleted).Selectable()
		}
		if f.test.hint != "" && f.preset == nil {
			services, hint := c.Services(), f.test.hint
			ui.Row(c).Gap(theme.Space6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, hint).Grow(1).MinWidth(0).Font(theme.CodeFont).FontSize(theme.FontSmall).TextColor(p.Text2).Selectable()
				IconButton{Icon: icons.Copy, Label: locales.ActionCopyCommand()}.Build(c.Key("lsp-form-copy-install")).
					OnClick(func() {
						services.WriteClipboard(hint)
						w.toast(locales.LspCommandCopied())
					})
			})
		}
		if f.test.stderr != "" {
			ui.Column(c).AlignItems(ui.Stretch).Gap(theme.Space4).Children(func() {
				ui.Text(c, locales.LspProbeStderrTitle()).FontSize(theme.FontSmall).TextColor(p.Text2)
				ui.Scroll(c.Key("lsp-form-test-stderr")).MaxHeight(theme.LSPStderrMaxHeight).
					Background(p.Base).Border(theme.Hairline, p.Line).Radius(theme.RadiusM).
					Padding(theme.Space6, theme.Space8).AlignItems(ui.Stretch).Children(func() {
					ui.Text(c, f.test.stderr).Font(theme.CodeFont).FontSize(theme.FontSmall).
						TextColor(p.Text2).Selectable()
				})
			})
		}
	})
}

func lspLinkButton(c *ui.Context, p *theme.Palette, label string, trailingIcon *ui.SVG) ui.Element {
	b := ui.ButtonBase(c).Padding(theme.Space2, theme.Space4).Gap(theme.Space4).AlignItems(ui.Center).
		Radius(theme.RadiusS).Role(ui.RoleLink).Label(label).Cursor(ui.CursorPointer)
	if b.Hovered() || b.Pressed() {
		b.Background(p.Hover)
	}
	b.Children(func() {
		ui.Text(c, label).FontSize(theme.FontSmall).TextColor(p.AccentText).SingleLine()
		if trailingIcon != nil {
			ui.Icon(c, trailingIcon).FontSize(theme.IconSmall).TextColor(p.AccentText).Shrink(0)
		}
	})
	return b
}

func (f *lspServerForm) advancedFields(c *ui.Context, p *theme.Palette) {
	draft := f.draft
	row := ui.ButtonBase(c.Key("lsp-form-advanced")).Justify(ui.Start).Gap(theme.Space6).
		Height(theme.ButtonHeight).Radius(theme.RadiusS).Padding(0, theme.Space6).
		Role(ui.RoleButton).Label(locales.LspServerAdvanced()).Expanded(draft.advanced).Cursor(ui.CursorPointer)
	if row.Hovered() || row.Pressed() {
		row.Background(p.Hover)
	}
	row.Children(func() {
		icon := icons.ChevronRight
		if draft.advanced {
			icon = icons.ChevronDown
		}
		ui.Icon(c, icon).FontSize(theme.IconSmall).TextColor(p.Text2)
		ui.Text(c, locales.LspServerAdvanced()).FontSize(theme.FontUI).FontWeight(theme.WeightSemibold).TextColor(p.Text)
	})
	row.OnClick(func() { draft.advanced = !draft.advanced })
	if !draft.advanced {
		return
	}
	f.tokenField(c.Key("root-markers-field"), p, lspTokenField{
		key: "lsp-form-root-markers", label: locales.LspServerRootMarkers(),
		example: strings.Join(f.defaults.RootMarkers, ", "), hint: locales.LspServerRootMarkersHint(), draft: &draft.rootMarkers,
	})
	envHint := locales.LspServerEnvHint()
	if draft.legacyEnv != nil {
		envHint = locales.LspServerEnvLegacy()
	}
	f.textArea(c.Key("env-field"), p, lspTextArea{
		key: "lsp-form-env", label: locales.LspServerEnv(), hint: envHint, value: &draft.env, readOnly: draft.legacyEnv != nil,
	})
	f.textArea(c.Key("init-options-field"), p, lspTextArea{
		key: "lsp-form-init-options", label: locales.LspServerInitOptions(), hint: locales.LspServerInitOptionsHint(), value: &draft.initOptions,
	})
	f.textArea(c.Key("settings-field"), p, lspTextArea{
		key: "lsp-form-settings", label: locales.LspServerSettings(), hint: locales.LspServerSettingsHint(), value: &draft.settings,
	})
}

func lspFormField(c *ui.Context, p *theme.Palette, label, hint string, build func()) {
	ui.Column(c).AlignItems(ui.Stretch).Gap(theme.Space4).Children(func() {
		ui.Text(c, label).FontSize(theme.FontSmall).TextColor(p.Text2)
		build()
		if hint != "" {
			ui.Text(c, hint).FontSize(theme.FontSmall).TextColor(p.Text3)
		}
	})
}

type lspTokenField struct {
	key, label, example, hint string
	draft                     *lspTokenDraft
}

func (f *lspServerForm) tokenField(c *ui.Context, p *theme.Palette, t lspTokenField) {
	lspFormField(c, p, t.label, t.hint, func() {
		ui.TokenField(c.Key(t.key), &t.draft.tokens, nil).Placeholder(t.example).Label(t.label).
			Query(&t.draft.query).OnChange(func() { f.dialog.edit(nil) })
	})
}

type lspTextArea struct {
	key, label, hint string
	value            *string
	readOnly         bool
}

func (f *lspServerForm) textArea(c *ui.Context, p *theme.Palette, a lspTextArea) {
	lspFormField(c, p, a.label, a.hint, func() {
		withEditMenu(c, ui.TextAreaBase(c.Key(a.key), a.value), nil).Height(theme.LSPFormAreaHeight).
			Font(theme.CodeFont).FontSize(theme.FontUI).TextColor(p.Text).CaretColor(p.Accent).
			Padding(theme.Space6, theme.Space8).Radius(theme.RadiusM).Background(p.Base).Border(theme.Hairline, p.Line).
			ReadOnly(a.readOnly).Label(a.label).OnChange(func() { f.dialog.edit(nil) })
	})
}

type lspProbeInput struct {
	name, command, env, initOptions, settings string
	lspGen                                    uint64
	defaultCommand                            string
}

type lspProbeTest struct {
	input      lspProbeInput
	cancel     context.CancelFunc
	running    bool
	isolated   bool
	result     *lsp.ProbeResult
	errMessage string
	hint       string
	stderr     string
}

func (t *lspProbeTest) active() bool {
	return t.running || t.result != nil || t.errMessage != "" || t.stderr != ""
}

func (t *lspProbeTest) clear(d *formDialog) {
	d.generation++
	if t.cancel != nil {
		t.cancel()
	}
	*t = lspProbeTest{}
}

func (f *lspServerForm) matchingPreset(command []string) (lsp.Preset, bool) {
	if f.defaults.Builtin {
		return lsp.Preset{}, false
	}
	name := strings.TrimSpace(f.draft.name)
	if name == "" {
		return lsp.Preset{}, false
	}
	for _, preset := range f.presets {
		if preset.Name == name && slices.Equal(command, preset.Command) {
			return preset, true
		}
	}
	return lsp.Preset{}, false
}

func (f *lspServerForm) defaultCommandFor(w *Workbench) []string {
	if f.defaults.Builtin {
		return w.lspDefaultCommand(f.defaults)
	}
	command, err := shellenv.SplitCommandLine(f.draft.command)
	if err != nil {
		return nil
	}
	if preset, ok := f.matchingPreset(command); ok {
		return w.lspManagedCommand(preset.Name)
	}
	return nil
}

func (f *lspServerForm) testInput(w *Workbench) lspProbeInput {
	return lspProbeInput{
		name:           f.draft.name,
		command:        f.draft.command,
		env:            f.draft.env,
		initOptions:    f.draft.initOptions,
		settings:       f.draft.settings,
		lspGen:         w.lsp.gen,
		defaultCommand: shellenv.JoinCommandLine(f.defaultCommandFor(w)),
	}
}

func lspProbeCurrent(current, original *formDialog, generation uint64, latest, checked lspProbeInput) bool {
	return current == original && original.open && original.generation == generation && latest == checked
}

func (f *lspServerForm) runProbe(w *Workbench) {
	d := f.dialog
	f.test.clear(d)
	spec, message := f.commandToCheck(f.defaultCommandFor(w))
	if message != "" {
		f.test = lspProbeTest{input: f.testInput(w), errMessage: message}
		return
	}
	input, gen := f.testInput(w), d.generation
	options := lsp.ProbeOptions{Env: slices.Clone(w.lspEnvironment()), Spec: spec, Proxy: w.opts.Proxy}
	ctx, cancel := context.WithTimeout(w.ctx, lspProbeTimeout)
	var checkTrust func() error
	if w.ws != nil && w.trust.ctx != nil {
		options.Root = w.ws.Root()
		checkTrust = w.trustGuard()
		stop := context.AfterFunc(w.trust.ctx, cancel)
		cancelProbe := cancel
		cancel = func() { stop(); cancelProbe() }
	}
	if w.isRemote() {
		options.Proxy = nil
		if w.remote.session == nil || w.remoteWorkspaceHandleID() == "" || w.trust.ctx == nil {
			cancel()
			f.test = lspProbeTest{input: input, errMessage: locales.RemoteSSHErrRestricted()}
			return
		}
		options.Runtime = w.remote.session.LSPRuntime(w.remoteWorkspaceHandleID())
	}
	isolated, message := w.kotlinProbeTarget(input.name, spec.Command[0], options.Root)
	if message != "" {
		cancel()
		f.test = lspProbeTest{input: input, errMessage: message}
		return
	}
	if isolated {
		options.Root = ""
	}
	f.test = lspProbeTest{input: input, cancel: cancel, running: true, isolated: isolated}
	go func() {
		defer cancel()
		var res lsp.ProbeResult
		var err error
		if checkTrust != nil {
			err = checkTrust()
		}
		if err == nil {
			res, err = lsp.ProbeWithOptions(ctx, options)
		}
		w.updateLive(func() {
			if !lspProbeCurrent(w.form, d, gen, f.testInput(w), input) {
				return
			}
			if errors.Is(err, context.Canceled) && ctx.Err() == context.Canceled {
				f.test.clear(d)
				return
			}
			f.test.running = false
			if err == nil {
				cp := res
				f.test.result = &cp
				if f.oldName != "" && w.lspEffectiveSpecMatches(f.oldName, spec) {
					w.recordLSPProbe(f.oldName, spec.Command, slices.Contains(res.Features, "formatting"))
				}
				if f.oldName != "" && w.lspSpecMatches(f.oldName, spec) {
					w.restartStuckLSPServer(f.oldName)
				}
				return
			}
			var probeErr *lsp.ProbeError
			if errors.As(err, &probeErr) {
				probeName := spec.Command[0]
				if len(spec.ProbeCommand) != 0 {
					probeName = spec.ProbeCommand[0]
				}
				f.test.errMessage = lspProbeErrorText(probeName, probeErr)
				f.test.stderr = strings.TrimSpace(probeErr.Stderr)
				if probeErr.Kind == lsp.ProbeNotFound {
					f.test.hint = spec.InstallHint
				}
				return
			}
			f.test.errMessage = locales.LspProbeStartFailed(err.Error())
		})
	}()
}

func (f *lspServerForm) commandToCheck(defaultCommand []string) (lsp.ServerSpec, string) {
	draft := f.draft
	command, err := shellenv.SplitCommandLine(draft.command)
	switch {
	case err != nil:
		return lsp.ServerSpec{}, locales.LspInvalidCommandLine()
	case len(command) == 0:
		command = defaultCommand
	}
	if len(command) == 0 || slices.Contains(command, "") {
		return lsp.ServerSpec{}, locales.LspCommandRequired()
	}
	var probeCommand []string
	installHint := f.defaults.InstallHint
	if preset, ok := f.matchingPreset(command); ok {
		if len(defaultCommand) != 0 {
			command = slices.Clone(defaultCommand)
		} else {
			probeCommand = slices.Clone(preset.ProbeCommand)
		}
		if installHint == "" {
			installHint = preset.InstallHint
		}
	} else if f.preset != nil {
		if slices.Equal(command, f.preset.Command) {
			probeCommand = slices.Clone(f.preset.ProbeCommand)
		}
		if installHint == "" {
			installHint = f.preset.InstallHint
		}
	}
	env, valid := draft.environment()
	if !valid {
		return lsp.ServerSpec{}, locales.LspInvalidEnv()
	}
	var initOptions json.RawMessage
	if raw := strings.TrimSpace(draft.initOptions); raw != "" {
		if !json.Valid([]byte(raw)) || raw == "null" {
			return lsp.ServerSpec{}, locales.LspInvalidInitJson()
		}
		initOptions = json.RawMessage(raw)
	}
	var serverSettings json.RawMessage
	if raw := strings.TrimSpace(draft.settings); raw != "" {
		var obj map[string]any
		if json.Unmarshal([]byte(raw), &obj) != nil || obj == nil {
			return lsp.ServerSpec{}, locales.LspInvalidSettingsJson()
		}
		serverSettings = json.RawMessage(raw)
	}
	spec := lsp.ServerSpec{
		Command:      command,
		ProbeCommand: probeCommand,
		Env:          lspEnvEntries(env),
		InitOptions:  initOptions,
		Settings:     serverSettings,
		InstallHint:  installHint,
	}
	return spec, ""
}
