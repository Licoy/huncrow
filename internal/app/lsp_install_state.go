package app

import (
	"context"
	"errors"
	"maps"
	"slices"
	"sync"

	"github.com/Licoy/huncrow/internal/lsp"
	"github.com/Licoy/huncrow/internal/lspinstall"
)

// Options.UserData is shared by the app's windows. Keep one installer and
// publish its snapshot and jobs on the UI thread for all of them.
type lspInstallState struct {
	epoch          *lspInstallEpoch
	resolveCancel  context.CancelFunc
	resolver       sync.WaitGroup
	stopping       bool
	cleanup        sync.Once
	refreshGen     uint64
	jobGen         uint64
	wantDetails    bool
	detailsLoaded  bool
	detailsLoading bool
	snapshot       lspInstallSnapshot
	jobs           map[string]lspInstallJob
	failures       map[string]lspInstallFailure
	restart        bool
	aiRefresh      bool
}

type lspInstallEpoch struct {
	env       []string
	ctx       context.Context
	cancel    context.CancelFunc
	workers   sync.WaitGroup
	installer *lspinstall.Installer
}

type lspInstallServer struct {
	available lspinstall.Availability
	installed lspinstall.Installed
	update    bool
	onPath    bool
}

type lspInstallSnapshot struct {
	full     bool
	servers  map[string]lspInstallServer
	adapters map[string]lspInstallServer
	commands map[string][]string
}

type lspInstallAction uint8

const (
	lspInstallRun lspInstallAction = 1 << iota
	lspInstallUpdate
	lspInstallRemove
	lspInstallCancel
)

type lspInstallJob struct {
	gen         uint64
	action      lspInstallAction
	cancel      context.CancelFunc
	progress    lspinstall.Progress
	hasProgress bool
	finished    bool
}

type lspInstallFailure struct {
	action lspInstallAction
	err    error
}

// stop waits only after MyGo has closed the windows and stopped its event loop.
func (s *lspInstallState) stop() {
	s.stopping = true
	s.refreshGen++
	clear(s.jobs)
	if s.resolveCancel != nil {
		s.resolveCancel()
	}
	if s.epoch != nil {
		s.epoch.cancel()
		s.epoch.workers.Wait()
	}
	s.resolver.Wait()
}

func (s *lspInstallState) busy() bool {
	for _, job := range s.jobs {
		if !job.finished {
			return true
		}
	}
	return false
}

func (s *lspInstallState) applySnapshot(gen uint64, snapshot lspInstallSnapshot) (fresh, restart bool) {
	if gen != s.refreshGen {
		return false, false
	}
	restart = s.restart || !maps.EqualFunc(s.snapshot.commands, snapshot.commands, slices.Equal)
	s.snapshot, s.restart = snapshot, false
	if snapshot.full {
		s.detailsLoaded = true
	}
	s.detailsLoading = false
	maps.DeleteFunc(s.jobs, func(_ string, job lspInstallJob) bool { return job.finished })
	return true, restart
}

func lspInstallActionsFor(spec lsp.ServerSpec, server lspInstallServer, job lspInstallJob) lspInstallAction {
	if !spec.Builtin && !spec.PresetDefault {
		return 0
	}
	if job.action != 0 {
		if !job.finished && job.action != lspInstallRemove {
			return lspInstallCancel
		}
		return 0
	}
	if spec.Source == lsp.SourceUser && !spec.PresetDefault {
		return 0
	}
	if spec.Source == lsp.SourceInstalled {
		if server.available.Supported && server.update {
			return lspInstallUpdate | lspInstallRemove
		}
		return lspInstallRemove
	}
	if server.available.Supported && !server.onPath {
		return lspInstallRun
	}
	return 0
}

func aiAdapterInstallActionsFor(adapter lspInstallServer, job lspInstallJob) lspInstallAction {
	if job.action != 0 {
		if !job.finished && job.action != lspInstallRemove {
			return lspInstallCancel
		}
		return 0
	}
	if len(adapter.installed.Command) > 0 {
		if adapter.available.Supported && adapter.update {
			return lspInstallUpdate | lspInstallRemove
		}
		return lspInstallRemove
	}
	if adapter.available.Supported {
		return lspInstallRun
	}
	return 0
}

func (s *lspInstallState) applyProgress(name string, gen uint64, progress lspinstall.Progress) bool {
	job := s.jobs[name]
	if job.gen != gen || job.finished {
		return false
	}
	job.progress, job.hasProgress = progress, true
	s.jobs[name] = job
	return true
}

func (s *lspInstallState) finishJob(name string, gen uint64, err error) bool {
	job := s.jobs[name]
	if job.gen != gen || job.finished {
		return false
	}
	job.finished, job.cancel = true, nil
	s.jobs[name] = job
	if err == nil {
		if isAIAdapter(name) {
			s.aiRefresh = true
		} else {
			s.restart = true
		}
	} else if !errors.Is(err, context.Canceled) {
		if s.failures == nil {
			s.failures = make(map[string]lspInstallFailure)
		}
		s.failures[name] = lspInstallFailure{action: job.action, err: err}
	}
	return true
}
