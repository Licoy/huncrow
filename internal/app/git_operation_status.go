package app

import (
	"context"
	"errors"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

func operationName(kind gitx.OperationKind) string {
	switch kind {
	case gitx.OpMerge:
		return locales.GitOpMerge()
	case gitx.OpRebase:
		return locales.GitOpRebase()
	case gitx.OpCherryPick:
		return locales.GitOpCherryPick()
	case gitx.OpRevert:
		return locales.GitOpRevert()
	}
	return ""
}

func operationStatus(st gitx.Status) (title, subject string) {
	op := st.Operation
	switch op.Kind {
	case gitx.OpMerge:
		return locales.GitOpMerging(nonempty(op.Head, op.Onto), nonempty(st.Branch, st.Head)), ""
	case gitx.OpRebase:
		if op.Stopped {
			return locales.GitOpStopped(nonempty(op.Subject, op.Head)), ""
		}
		head := nonempty(op.Head, st.Head)
		if op.Step > 0 && op.Total > 0 {
			return locales.GitOpRebasingStep(head, op.Onto, op.Step, op.Total), op.Subject
		}
		return locales.GitOpRebasing(head, op.Onto), op.Subject
	case gitx.OpCherryPick:
		return locales.GitOpCherryPicking(), op.Subject
	case gitx.OpRevert:
		return locales.GitOpReverting(), op.Subject
	}
	return "", ""
}

// rebaseOntoLabel accepts only a branch tip at the resolved onto commit.
// When several refs share it, prefer a local branch, then sort by name.
func rebaseOntoLabel(onto string, branches []gitx.Branch) string {
	best := gitx.Branch{}
	for _, branch := range branches {
		if !strings.HasPrefix(branch.Commit, onto) {
			continue
		}
		if best.Name == "" || best.Remote && !branch.Remote || branch.Remote == best.Remote && branch.Name < best.Name {
			best = branch
		}
	}
	return nonempty(best.Name, onto)
}

func nonempty(value, alternative string) string {
	if value == "" {
		return alternative
	}
	return value
}

func operationContinuesWithMessage(kind gitx.OperationKind) bool {
	return kind == gitx.OpMerge || kind == gitx.OpCherryPick || kind == gitx.OpRevert
}

func operationMessage(op gitx.Operation, draft string) string {
	if !operationContinuesWithMessage(op.Kind) {
		return ""
	}
	if strings.TrimSpace(draft) != "" {
		return draft
	}
	return operationDefaultMessage(op.Message)
}

// MERGE_MSG includes Git's generated conflict list. Passing it to
// Continue writes it with -F, which would keep that list in the commit.
func operationDefaultMessage(message string) string {
	trimmed := strings.TrimRight(message, "\n")
	i := strings.LastIndex(trimmed, "\n\n")
	if i < 0 {
		return message
	}
	prefix, paths, ok := strings.Cut(trimmed[i+2:], " Conflicts:\n")
	if !ok || prefix == "" || strings.ContainsAny(prefix, " \t\n") {
		return message
	}
	for path := range strings.SplitSeq(paths, "\n") {
		if !strings.HasPrefix(path, prefix+"\t") {
			return message
		}
	}
	return trimmed[:i]
}

func (g *gitState) updateOperationDraft(st gitx.Status) {
	prev, next := g.status.Operation, st.Operation
	if g.status.Head != st.Head || prev.Kind != next.Kind || prev.Step != next.Step || prev.Subject != next.Subject || prev.Onto != next.Onto ||
		g.opMsg == operationDefaultMessage(prev.Message) {
		g.opMsg = operationDefaultMessage(next.Message)
	}
}

func operationCanSkip(kind gitx.OperationKind) bool {
	return kind == gitx.OpRebase || kind == gitx.OpCherryPick || kind == gitx.OpRevert
}

func (w *Workbench) continueGitOperation() {
	g := &w.git
	rs := g.repoState
	if !rs.integrationBlocked() {
		return
	}
	op := rs.status.Operation
	msg := operationMessage(op, g.opMsg)
	w.startGitMutationFor(rs, "continue", false, func(ctx context.Context, r *gitx.Repo) error {
		return r.Continue(ctx, msg)
	}, func(err error) {
		if w.git.isActiveRepoState(rs) {
			w.finishGitOperation(op, "continue", err)
		}
	})
}

func (w *Workbench) skipGitOperation() {
	rs := w.git.repoState
	op := rs.status.Operation
	if operationCanSkip(op.Kind) {
		w.startGitMutationFor(rs, "skip", false, func(ctx context.Context, r *gitx.Repo) error { return r.Skip(ctx) }, func(err error) {
			if w.git.isActiveRepoState(rs) {
				w.finishGitOperation(op, "skip", err)
			}
		})
	}
}

func (w *Workbench) askAbortGitOperation() {
	g := &w.git
	rs := g.repoState
	op, gen := rs.status.Operation, rs.gen
	if !rs.integrationBlocked() || rs.writeBlocked() {
		return
	}
	w.ask = &askRequest{
		open: true, title: locales.GitOpAbortTitle(operationName(op.Kind)),
		body: locales.GitOpAbortHint(), confirm: locales.GitOpAbort(), danger: true,
		do: func() {
			if !g.repoIsCurrent(rs, gen) || op != rs.status.Operation {
				return
			}
			w.startGitMutationFor(rs, "abort", false, func(ctx context.Context, r *gitx.Repo) error { return r.Abort(ctx) }, func(err error) {
				if w.git.isActiveRepoState(rs) {
					w.finishGitOperation(op, "abort", err)
				}
			})
		},
	}
}

type operationOutcome int

const (
	operationFailed operationOutcome = iota
	operationFinished
	operationNeedsResolution
	operationConflictedAgain
)

func classifyOperationOutcome(err error) operationOutcome {
	if err == nil {
		return operationFinished
	}
	if !errors.Is(err, gitx.ErrUnresolved) {
		return operationFailed
	}
	// A later stop wraps Git's failed process in addition to ErrUnresolved.
	var exit interface{ ExitCode() int }
	if errors.As(err, &exit) {
		return operationConflictedAgain
	}
	return operationNeedsResolution
}

func (w *Workbench) finishGitOperation(op gitx.Operation, command string, err error) {
	switch classifyOperationOutcome(err) {
	case operationNeedsResolution:
		if w.git.conflicts == 0 {
			w.toast(locales.GitConflictNotice())
		}
		w.openGitConflicts(nil)
	case operationConflictedAgain:
		w.git.opMsg = operationDefaultMessage(w.git.status.Operation.Message)
		w.gitConflictToast(locales.GitOpConflictedAgain())
		if d := w.git.conflictDialog; d != nil {
			w.refreshConflictDialog(d)
		}
	case operationFinished:
		switch {
		case command == "abort":
			w.toast(locales.GitOpAborted(operationName(op.Kind)))
		case w.git.integrationBlocked():
			title, _ := w.git.operationStatus()
			w.toast(title)
		default:
			w.toast(locales.GitOpCompleted(operationName(op.Kind)))
		}
	default:
		w.gitFailed(err, command)
	}
}

func (w *Workbench) gitOperationStrip(c *ui.Context, p *theme.Palette, compact bool) {
	g := &w.git
	title, subject := g.operationStatus()
	if title == "" {
		return
	}
	if !compact {
		if subject != "" {
			title = locales.GitOpWithSubject(title, subject)
		}
		ui.Column(c).Shrink(0).AlignItems(ui.Stretch).Background(p.CanvasFill()).Children(func() {
			banner(c.Key("editor-operation"), p, icons.Warning, p.Warning, title, func() {
				w.gitOperationConflictButton(c, p)
				w.gitOperationButtons(c, p, false)
			})
		})
		return
	}
	ui.Column(c.Key("git-operation")).Shrink(0).AlignItems(ui.Stretch).Padding(theme.Space6, theme.Space10).
		Gap(theme.Space3).Background(p.Elev).BorderWidth(0, 0, theme.Hairline, 0).BorderColor(p.Line).Children(func() {
		ui.Row(c).Gap(theme.Space4).AlignItems(ui.Center).Children(func() {
			ui.Text(c, title).FontSize(theme.FontUI).FontWeight(theme.WeightSemibold).TextColor(p.Text).
				Tooltip(title).SingleLine().Grow(1).MinWidth(0).Shrink(1)
			w.gitOperationButtons(c, p, true)
		})
		if subject != "" || g.conflicts > 0 {
			ui.Row(c).Gap(theme.Space6).AlignItems(ui.Center).Children(func() {
				if subject != "" {
					ui.Text(c, subject).FontSize(theme.FontCaption).TextColor(p.Text2).
						Tooltip(subject).SingleLine().MinWidth(0).Shrink(1)
				}
				w.gitOperationConflictButton(c, p)
			})
		}
	})
}

func (w *Workbench) gitOperationConflictButton(c *ui.Context, p *theme.Palette) {
	if n := w.git.conflicts; n > 0 {
		ui.Text(c, locales.GitConflictCount(n)).FontSize(theme.FontCaption).TextColor(p.Warning).SingleLine().Shrink(0)
		IconButton{Icon: icons.Diff, Label: locales.GitResolveConflicts()}.
			Build(c.Key("op-conflicts")).OnClick(func() { w.openGitConflicts(nil) })
	}
}

func (w *Workbench) gitOperationButtons(c *ui.Context, p *theme.Palette, compact bool) {
	g := &w.git
	label := locales.GitOpContinue()
	blocked := g.writeBlocked()
	if compact {
		IconButton{Icon: icons.Play, Label: label, On: g.conflicts == 0, Disabled: blocked}.
			Build(c.Key("op-continue")).OnClick(w.continueGitOperation)
	} else {
		style := buttonSmall
		if g.conflicts == 0 {
			style = buttonSmallPrimary
		}
		setButtonDisabled(textButton(c.Key("op-continue"), p, label, style), blocked).OnClick(w.continueGitOperation)
	}
	if operationCanSkip(g.status.Operation.Kind) {
		IconButton{Icon: icons.Skip, Label: locales.GitOpSkip(), Disabled: blocked}.
			Build(c.Key("op-skip")).OnClick(w.skipGitOperation)
	}
	IconButton{Icon: icons.Close, Label: locales.GitOpAbort(), Disabled: blocked, Danger: true}.
		Build(c.Key("op-abort")).OnClick(w.askAbortGitOperation)
}
