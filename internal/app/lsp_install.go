package app

import (
	"context"
	"path/filepath"
	"slices"

	"github.com/Licoy/huncrow/internal/lsp"
	"github.com/Licoy/huncrow/internal/lspinstall"
	"github.com/Licoy/huncrow/internal/netproxy"
	"github.com/Licoy/huncrow/locales"
)

func (w *Workbench) beginLSPInstaller() {
	if w.opts.UserData == "" {
		return
	}
	if w.lsp.install == nil {
		w.lsp.install = &lspInstallState{}
	}
	s := w.lsp.install
	if s.stopping || s.resolveCancel != nil || s.epoch != nil {
		return
	}
	// The app may already have another window when this one closes.
	ctx, cancel := context.WithCancel(context.Background())
	s.resolveCancel = cancel
	s.resolver.Go(func() {
		defer cancel()
		env := w.resolveLoginEnvironment(ctx)
		w.update(func() {
			s.resolveCancel = nil
			if s.epoch == nil {
				w.configureLSPInstaller(env)
			}
		})
	})
}

func (w *Workbench) loginEnvFunc() func(context.Context) ([]string, error) {
	if w.opts.LoginEnv != nil {
		return w.opts.LoginEnv
	}
	cache := &w.loginEnv
	return func(ctx context.Context) ([]string, error) {
		return cache.Resolve(ctx, shellEnvTimeout)
	}
}

func (w *Workbench) resolveLoginEnvironment(ctx context.Context) []string {
	env, err := w.loginEnvFunc()(ctx)
	if err != nil || len(env) == 0 {
		return w.processEnv()
	}
	return env
}

// configureLSPInstaller invalidates the old commands immediately. Its worker
// waits for the old installer to release the shared root before using it.
// Another window's environment never cancels a running install: the installer
// keeps its environment until its jobs finish.
func (w *Workbench) configureLSPInstaller(env []string) bool {
	s := w.lsp.install
	if s == nil || s.stopping || s.epoch != nil && (slices.Equal(s.epoch.env, env) || s.busy()) {
		return false
	}
	previous := s.epoch
	if previous != nil {
		previous.cancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.epoch = &lspInstallEpoch{env: slices.Clone(env), ctx: ctx, cancel: cancel}
	s.snapshot = lspInstallSnapshot{}
	s.restart = false
	s.detailsLoaded = false
	s.detailsLoading = false
	clear(s.jobs)
	w.refreshLSPInstall(previous, s.wantDetails)
	return true
}

func (w *Workbench) lspInstallerCommandsReady() bool {
	s := w.lsp.install
	return s == nil || s.epoch == nil || s.epoch.installer != nil
}

// ensureLSPInstallDetails lazily probes PATH availability and Node/Go install
// prerequisites once a UI surface actually displays install actions.
func (w *Workbench) ensureLSPInstallDetails() {
	if w.isRemote() || w.shutDown || w.opts.UserData == "" {
		return
	}
	w.beginLSPInstaller()
	s := w.lsp.install
	if s == nil || s.stopping {
		return
	}
	s.wantDetails = true
	if s.epoch == nil || s.detailsLoaded || s.detailsLoading {
		return
	}
	w.refreshLSPInstall(nil, true)
}

func (w *Workbench) forLSPInstallWindows(fn func(*Workbench)) {
	if app, ok := w.host.(*App); ok {
		for _, window := range app.windows {
			if wb, ok := window.wb.(*Workbench); ok && !wb.shutDown {
				fn(wb)
			}
		}
	} else if !w.shutDown {
		fn(w)
	}
}

func (w *Workbench) lspInstallChanged(restartLSP, refreshAI bool) {
	w.forLSPInstallWindows(func(wb *Workbench) {
		if restartLSP && !wb.isRemote() {
			wb.startLSP()
		}
		if refreshAI && (wb.aiAgents.started || wb.aiAgents.waitingEnv) {
			wb.detectAIAgents()
		}
		if wb.formatSettings.started {
			wb.lookUpFormatters()
		}
		if wb.win != nil {
			wb.win.Invalidate()
		}
	})
}

func (w *Workbench) refreshLSPInstall(previous *lspInstallEpoch, full bool) {
	s := w.lsp.install
	s.refreshGen++
	gen, epoch := s.refreshGen, s.epoch
	if full {
		s.detailsLoading = true
	}
	installer, root := epoch.installer, filepath.Join(w.opts.UserData, "lsp")
	specs := lsp.Specs(w.set.LSPServers, w.goos)
	epoch.workers.Go(func() {
		if previous != nil {
			previous.workers.Wait()
		}
		if epoch.ctx.Err() != nil {
			return
		}
		if installer == nil {
			installer = lspinstall.New(lspinstall.Options{Root: root, Env: epoch.env})
			s.cleanup.Do(func() {
				if err := installer.Cleanup(); err != nil {
					w.update(func() {
						w.forLSPInstallWindows(func(wb *Workbench) {
							wb.logf(outputLSP, true, locales.OutputLSPInstallCleanupFailed(err.Error()))
						})
					})
				}
			})
		}
		var snapshot lspInstallSnapshot
		if full {
			snapshot = readLSPInstallSnapshot(epoch.ctx, installer, epoch.env, specs)
		} else {
			snapshot = readLSPInstallCommandsSnapshot(epoch.ctx, installer, specs)
		}
		w.update(func() {
			firstReady := epoch.installer == nil
			if fresh, restart := s.applySnapshot(gen, snapshot); fresh {
				epoch.installer = installer
				refreshAI := firstReady || s.aiRefresh
				s.aiRefresh = false
				w.lspInstallChanged(firstReady || restart, refreshAI)
			}
		})
	})
}

func readLSPInstallCommandsSnapshot(ctx context.Context, installer *lspinstall.Installer, specs []lsp.ServerSpec) lspInstallSnapshot {
	if len(specs) == 0 {
		specs = lsp.Builtin()
	}
	snapshot := lspInstallSnapshot{
		servers:  make(map[string]lspInstallServer),
		adapters: make(map[string]lspInstallServer),
		commands: make(map[string][]string),
	}
	if ctx.Err() != nil {
		return snapshot
	}
	installedAll := installer.InstalledAll()
	for _, spec := range specs {
		if !spec.Builtin && (!spec.PresetDefault || !installer.Handles(spec.Name)) {
			continue
		}
		if installed, ok := installedAll[spec.Name]; ok {
			snapshot.servers[spec.Name] = lspInstallServer{
				installed: installed,
				update:    installer.HasUpdate(spec.Name, installed.Version),
			}
			snapshot.commands[spec.Name] = installed.Command
		}
	}
	for _, name := range aiAdapterNames() {
		if installed, ok := installedAll[name]; ok {
			snapshot.adapters[name] = lspInstallServer{
				installed: installed,
				update:    installer.HasUpdate(name, installed.Version),
			}
		}
	}
	return snapshot
}

func readLSPInstallSnapshot(ctx context.Context, installer *lspinstall.Installer, env []string, specs []lsp.ServerSpec) lspInstallSnapshot {
	if len(specs) == 0 {
		specs = lsp.Builtin()
	}
	snapshot := lspInstallSnapshot{
		full:     true,
		servers:  make(map[string]lspInstallServer),
		adapters: make(map[string]lspInstallServer),
		commands: make(map[string][]string),
	}
	installedAll := installer.InstalledAll()
	for _, spec := range specs {
		if !spec.Builtin && (!spec.PresetDefault || !installer.Handles(spec.Name)) {
			continue
		}
		if ctx.Err() != nil {
			break
		}
		probe := spec
		if len(spec.ProbeCommand) != 0 {
			probe.Command = spec.ProbeCommand
		}
		_, err := lsp.LookCommand(env, probe)
		server := lspInstallServer{
			available: installer.Available(spec.Name),
			onPath:    err == nil,
		}
		// For npm servers Available.Size only counts a possible Node download.
		if installer.NPM(spec.Name) {
			server.available.Size = 0
		}
		if installed, ok := installedAll[spec.Name]; ok {
			server.installed = installed
			server.update = installer.HasUpdate(spec.Name, installed.Version)
			snapshot.commands[spec.Name] = installed.Command
		}
		snapshot.servers[spec.Name] = server
	}
	for _, name := range aiAdapterNames() {
		if ctx.Err() != nil {
			break
		}
		adapter := lspInstallServer{
			available: installer.Available(name),
		}
		if name == "codex-acp" {
			adapter.available.Size = 0
		}
		if installed, ok := installedAll[name]; ok {
			adapter.installed = installed
			adapter.update = installer.HasUpdate(name, installed.Version)
		}
		snapshot.adapters[name] = adapter
	}
	return snapshot
}

func (w *Workbench) lspSpecs() []lsp.ServerSpec {
	if w.isRemote() {
		return lsp.Specs(w.set.LSPServers, w.remoteOS())
	}
	specs := lsp.Specs(w.set.LSPServers, w.goos)
	if s := w.lsp.install; s != nil && len(s.snapshot.commands) != 0 {
		return lsp.UseInstalled(specs, s.snapshot.commands)
	}
	return specs
}

func (w *Workbench) lspDefaultCommand(defaults lsp.ServerSpec) []string {
	if w.isRemote() {
		return defaults.Command
	}
	if s := w.lsp.install; s != nil && defaults.Builtin {
		if command := s.snapshot.commands[defaults.Name]; len(command) != 0 {
			return command
		}
	}
	return defaults.Command
}

func (w *Workbench) lspManagedCommand(name string) []string {
	if w.isRemote() {
		return nil
	}
	if s := w.lsp.install; s != nil {
		return s.snapshot.commands[name]
	}
	return nil
}

func (w *Workbench) lspPresetCanManage(id string) bool {
	if w.isRemote() || w.opts.UserData == "" {
		return false
	}
	if s := w.lsp.install; s != nil && s.epoch != nil && s.epoch.installer != nil {
		return s.epoch.installer.Handles(id)
	}
	return lspinstall.Handles(id)
}

func (w *Workbench) lspInstallActionsForName(name string) lspInstallAction {
	if w.isRemote() {
		return 0
	}
	if s := w.lsp.install; s != nil {
		specs := w.lspSpecs()
		if i := slices.IndexFunc(specs, func(spec lsp.ServerSpec) bool { return spec.Name == name }); i >= 0 {
			return lspInstallActionsFor(specs[i], s.snapshot.servers[name], s.jobs[name])
		}
		if isAIAdapter(name) {
			return aiAdapterInstallActionsFor(s.snapshot.adapters[name], s.jobs[name])
		}
	}
	return 0
}

func (w *Workbench) startLSPInstallAction(name string, action lspInstallAction) {
	if w.shutDown || w.lspInstallActionsForName(name)&action == 0 {
		return
	}
	w.runLSPInstallAction(name, action)
}

func (w *Workbench) runLSPInstallAction(name string, action lspInstallAction) {
	s := w.lsp.install
	if w.shutDown || s == nil || s.epoch == nil || s.epoch.installer == nil || s.jobs[name].action != 0 {
		return
	}
	epoch, installer := s.epoch, s.epoch.installer
	baseCtx := w.ctx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	ctx, cancel := context.WithCancel(baseCtx)
	stopEpochCancel := context.AfterFunc(epoch.ctx, cancel)
	if s.jobs == nil {
		s.jobs = make(map[string]lspInstallJob)
	}
	s.jobGen++
	gen := s.jobGen
	var proxy *netproxy.Snapshot
	if action != lspInstallRemove && w.opts.Proxy != nil {
		snapshot := w.opts.Proxy.Current()
		proxy = &snapshot
	}
	s.jobs[name] = lspInstallJob{gen: gen, action: action, cancel: cancel}
	delete(s.failures, name)
	if action != lspInstallRemove && isAIAdapter(name) {
		w.forLSPInstallWindows(func(wb *Workbench) {
			wb.logf(outputApp, false, locales.AiAdapterInstallStarted(name))
		})
	}
	w.lspInstallChanged(false, false)
	epoch.workers.Go(func() {
		defer cancel()
		defer stopEpochCancel()
		err := ctx.Err()
		if err == nil && action == lspInstallRemove {
			err = installer.Uninstall(name)
		} else if err == nil {
			_, err = installer.InstallWithOptions(ctx, name, lspinstall.InstallOptions{
				Proxy: proxy,
				Progress: func(progress lspinstall.Progress) {
					w.update(func() {
						if s.applyProgress(name, gen, progress) {
							w.lspInstallChanged(false, false)
						}
					})
				},
			})
		}
		w.update(func() {
			w.completeLSPInstallAction(name, gen, err)
		})
	})
}

func (w *Workbench) completeLSPInstallAction(name string, gen uint64, err error) {
	s := w.lsp.install
	if !s.finishJob(name, gen, err) {
		return
	}
	if s.jobs[name].action != lspInstallRemove && isAIAdapter(name) {
		w.reportAIAdapterInstall(name, err)
	} else if failure := s.failures[name]; failure.err != nil {
		ch := outputLSP
		if isAIAdapter(name) {
			ch = outputApp
		}
		w.forLSPInstallWindows(func(wb *Workbench) {
			wb.logf(ch, true, locales.OutputLSPInstallFailed(name, failure.err.Error()))
		})
	}
	w.refreshLSPInstall(nil, true)
	w.lspInstallChanged(false, false)
}

func (w *Workbench) cancelLSPInstall(name string) {
	s := w.lsp.install
	if job := s.jobs[name]; job.cancel != nil && job.action != lspInstallRemove {
		job.cancel()
		job.cancel = nil
		s.jobs[name] = job
		w.lspInstallChanged(false, false)
	}
}
