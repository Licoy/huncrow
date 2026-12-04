package app

import (
	"context"
	"errors"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/format"
	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/lsp"
	"github.com/Licoy/huncrow/internal/remotessh"
	"github.com/Licoy/huncrow/locales"
)

const (
	manualFormatTimeout = 10 * time.Second
	saveFormatTimeout   = 3 * time.Second
)

var errFormatRestricted = errors.New("format: workspace is restricted")

type tabFormatting struct {
	generation  uint64
	lastFailure string
	runExternal func(context.Context, format.Job) (string, error)
}

type formatRequest struct {
	path, name                   string
	buffer                       *editor.Buffer
	pathGen, generation, version uint64
	channel                      outputChannel
	manager                      *lsp.Manager
	trust                        context.Context
	ranged                       bool
}

type formatResult struct {
	text    string
	edits   []editor.Edit
	pending bool
}

// formatEligible excludes rendered Markdown previews, but not preview tabs:
// a tab a single click opened is an ordinary editable file.
func formatEligible(t *docTab) bool {
	return t != nil && t.canSaveOriginal() && t.st.Buffer != nil &&
		t.path != "" && t.mdMode != mdModePreview
}

func (w *Workbench) formatNeedsTrust(t *docTab) bool {
	return w.ws != nil && t.access != standaloneDocument
}

func (w *Workbench) formatResolution(t *docTab) (format.Resolution, lsp.FormatSupport) {
	var support lsp.FormatSupport
	state := format.LSPUnavailable
	if w.lsp.mgr != nil && t.access == workspaceDocument {
		support = w.lsp.mgr.FormatSupport(t.path)
		switch {
		case support.Server && !support.Ready:
			state = format.LSPPending
		case support.Document:
			state = format.LSPSupported
		case support.Ready:
			state = format.LSPUnsupported
		}
	}
	cfg := format.Config{Formatters: w.set.FormatFormatters, Default: w.set.FormatDefault}
	res := format.Resolve(cfg, t.path, w.lspLanguageForPath(t.path), state)
	if w.formatNeedsTrust(t) && w.trust.ctx == nil {
		res.Candidates = slices.DeleteFunc(res.Candidates, func(c format.Candidate) bool {
			return c.Kind == format.KindExternal
		})
		if res.Chosen != nil && res.Chosen.Kind == format.KindExternal {
			res.Chosen, res.Err, res.Ambiguous = nil, errFormatRestricted, false
		}
	}
	return res, support
}

// startFormat snapshots the document on the UI thread. A save continuation
// also runs when its result has become stale, so disk I/O can proceed.
func (w *Workbench) startFormat(t *docTab, candidate format.Candidate, selection *lsp.Range, done func()) {
	saving := done != nil
	if !w.hasTab(t) || !formatEligible(t) {
		if saving {
			done()
		}
		return
	}
	req := w.captureFormatRequest(t, candidate, selection != nil)
	if candidate.Kind == format.KindExternal && w.formatNeedsTrust(t) && req.trust == nil {
		w.finishFormat(t, req, formatResult{}, errFormatRestricted, done)
		return
	}
	parent := w.ctx
	if req.trust != nil {
		parent = req.trust
	}
	timeout := manualFormatTimeout
	if saving {
		timeout = saveFormatTimeout
	}
	size, style := w.indentOf(t)
	opts := lsp.FormattingOptions{
		TabSize: size, InsertSpaces: style == editor.IndentSpaces,
		TrimTrailingWhitespace: w.set.FilesTrimTrailing, InsertFinalNewline: w.set.FilesFinalNewline,
	}
	var run func(context.Context) (formatResult, error)
	if candidate.Kind == format.KindLSP {
		w.syncTabDocument(t)
		run = lspFormatTask(req, opts, selection)
	} else {
		run = w.externalFormatTask(t, candidate, req, opts)
	}
	go func() {
		ctx, cancel := context.WithTimeout(parent, timeout)
		defer cancel()
		result, err := run(ctx)
		w.update(func() { w.finishFormat(t, req, result, err, done) })
	}()
}

func (w *Workbench) captureFormatRequest(t *docTab, candidate format.Candidate, ranged bool) formatRequest {
	buf := t.st.Buffer
	for _, peer := range w.tabs {
		if peer.st != nil && peer.st.Buffer == buf {
			peer.formatting.generation++
		}
	}
	req := formatRequest{
		path: t.path, name: w.formatterName(t, candidate), buffer: buf,
		pathGen: t.pathGen, generation: t.formatting.generation, version: buf.Version(),
		channel: outputApp, ranged: ranged,
	}
	if candidate.Kind == format.KindLSP {
		req.channel, req.manager = outputLSP, w.lsp.mgr
	} else if w.formatNeedsTrust(t) {
		req.trust = w.trust.ctx
	}
	return req
}

func lspFormatTask(req formatRequest, opts lsp.FormattingOptions, selection *lsp.Range) func(context.Context) (formatResult, error) {
	var span lsp.Range
	if selection != nil {
		span = *selection
	}
	return func(ctx context.Context) (formatResult, error) {
		if req.manager == nil {
			return formatResult{}, lsp.ErrUnsupported
		}
		var result lsp.FormatResult
		var err error
		if req.ranged {
			result, err = req.manager.FormatRange(ctx, req.path, span.Start, span.End, opts)
		} else {
			result, err = req.manager.Format(ctx, req.path, opts)
		}
		if err != nil {
			support := req.manager.FormatSupport(req.path)
			return formatResult{pending: support.Server && !support.Ready}, err
		}
		edits := make([]editor.Edit, len(result.Edits))
		for i, e := range result.Edits {
			edits[i] = editor.Edit{Start: e.Start, End: e.End, Text: e.NewText}
		}
		return formatResult{text: result.Text, edits: edits}, ctx.Err()
	}
}

func (w *Workbench) externalFormatTask(t *docTab, c format.Candidate, req formatRequest, opts lsp.FormattingOptions) func(context.Context) (formatResult, error) {
	isRemote := t.isRemoteTab()
	job := format.Job{
		Name: c.Name, Formatter: c.Formatter.Clone(), Path: req.path, Text: req.buffer.String(),
		TabSize: opts.TabSize, InsertSpaces: opts.InsertSpaces,
	}
	var sess *remotessh.Session
	var wsHandleID string
	if isRemote {
		sess = w.remote.session
		wsHandleID = w.remoteWorkspaceHandleID()
		if sess != nil && wsHandleID != "" {
			job.Remote = sess.FormatRunner(wsHandleID)
		}
	} else {
		job.Proxy = w.opts.Proxy
	}
	if req.trust != nil && t.scope != nil {
		job.Workspace = t.scope.Root()
	}
	var check func() error
	if req.trust != nil {
		check = w.trustGuard()
	}
	if isRemote {
		if len(w.gitEnv.env) != 0 {
			job.Env = slices.Clone(w.gitEnv.env)
		}
	} else if (w.lsp.install != nil && w.lsp.install.epoch != nil) || len(w.gitEnv.env) != 0 {
		job.Env = slices.Clone(w.lspEnvironment())
	}
	customRun := t.formatting.runExternal
	run := customRun
	if run == nil {
		run = format.Run
	}
	return func(ctx context.Context) (formatResult, error) {
		if isRemote {
			if job.Remote == nil && customRun == nil {
				return formatResult{}, remotessh.ErrSessionDisconnected
			}
		} else if job.Env == nil {
			job.Env = w.resolveLoginEnvironment(ctx)
		}
		if check != nil {
			if err := check(); err != nil {
				return formatResult{}, err
			}
		}
		text, err := run(ctx, job)
		if err != nil {
			return formatResult{}, err
		}
		if err := ctx.Err(); err != nil {
			return formatResult{}, err
		}
		changes := format.Edits(job.Text, text)
		edits := make([]editor.Edit, len(changes))
		for i, e := range changes {
			edits[i] = editor.Edit{Start: e.Start, End: e.End, Text: e.Text}
		}
		return formatResult{edits: edits}, ctx.Err()
	}
}

func (w *Workbench) finishFormat(t *docTab, req formatRequest, result formatResult, err error, done func()) {
	if done != nil {
		defer done()
		if req.buffer.Version() != req.version {
			w.noteVimSaveEdited(req.buffer)
		}
	}
	if w.shutDown || !w.hasTab(t) || t.path != req.path || t.pathGen != req.pathGen {
		return
	}
	if !formatEligible(t) || t.st.Buffer != req.buffer || t.formatting.generation != req.generation ||
		req.trust != nil && req.trust.Err() != nil || req.manager != nil && req.manager != w.lsp.mgr ||
		(req.channel == outputApp || done != nil || req.ranged) && req.buffer.Version() != req.version ||
		req.channel == outputLSP && err == nil && !matchesSavedText(req.buffer, result.text) {
		w.logf(req.channel, false, locales.FormatLogDiscarded(req.path))
		if err != nil {
			w.logFormatFailure(req, err)
		}
		return
	}
	if err != nil {
		w.logFormatFailure(req, err)
		reason, key := formatErrorReason(result.pending, err)
		w.toastFormatFailure(t, locales.FormatErrorFailed(req.name, reason), req.name+"\x00"+key, done != nil)
		return
	}
	t.formatting.lastFailure = ""
	if len(result.edits) != 0 {
		req.buffer.Edit(result.edits...)
	}
}

func (w *Workbench) logFormatFailure(req formatRequest, err error) {
	detail, rest, _ := strings.Cut(err.Error(), "\n")
	w.logf(req.channel, true, locales.FormatLogFailure(req.path, req.name, detail))
	for line := range strings.SplitSeq(rest, "\n") {
		w.logf(req.channel, true, line)
	}
}

func (w *Workbench) toastFormatFailure(t *docTab, message, key string, saving bool) {
	if !saving || t.formatting.lastFailure != key {
		w.toast(message)
	}
	t.formatting.lastFailure = key
}

func formatErrorReason(pending bool, err error) (message, key string) {
	switch {
	case pending && errors.Is(err, context.DeadlineExceeded):
		return locales.FormatErrorLSPPending(), "pending"
	case errors.Is(err, context.DeadlineExceeded):
		return locales.FormatErrorTimeout(), "timeout"
	case errors.Is(err, lsp.ErrUnsupported):
		return locales.FormatErrorUnsupported(), "unsupported"
	case errors.Is(err, exec.ErrNotFound):
		return locales.FormatErrorExecutableMissing(), "missing executable"
	case errors.Is(err, format.ErrEmptyOutput):
		return locales.FormatErrorEmptyOutput(), "empty output"
	case errors.Is(err, errFormatRestricted) || errors.Is(err, gitx.ErrWorkspaceChanged):
		return locales.FormatErrorRestricted(), "restricted"
	}
	var runErr *format.RunError
	if errors.As(err, &runErr) {
		if runErr.ExitCode > 0 {
			return locales.FormatErrorExternalExit(runErr.ExitCode), "exit " + strconv.Itoa(runErr.ExitCode)
		}
		if runErr.Err != nil {
			err = runErr.Err
		}
	}
	return locales.FormatErrorUnexpected(), "error " + err.Error()
}

func (w *Workbench) reportFormatResolutionError(t *docTab, res format.Resolution, saving bool) {
	name := w.set.FormatDefault[res.Key]
	var message string
	switch {
	case errors.Is(res.Err, format.ErrFormatterNotFound):
		message = locales.FormatErrorFormatterNotFound(name)
	case errors.Is(res.Err, format.ErrFormatterDisabled):
		message = locales.FormatErrorFormatterDisabled(name)
	case errors.Is(res.Err, format.ErrLSPUnavailable):
		message = locales.FormatErrorServerUnavailable()
	case errors.Is(res.Err, errFormatRestricted):
		message = locales.FormatErrorRestricted()
	default:
		message = locales.FormatErrorUnexpected()
	}
	w.toastFormatFailure(t, message, "resolve\x00"+name+"\x00"+res.Err.Error(), saving)
}
