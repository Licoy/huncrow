package app

import (
	"context"
	"errors"
	"net/mail"
	"strings"
	"time"

	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/session"
	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/locales"
)

const commitHistoryLimit = 50

type commitEditorState struct {
	repo                    *repoState
	loaded, loading, edited bool
	configSeq               uint64
	identity                gitx.Identity
	identityKnown           bool
	signDefault, signReady  bool
	template                string
	recent, local           []string
	cycle                   *commitHistoryNavigation
	optionsOpen             bool
	optionsForm             formDialog
	messagePicker           *commitMessagePicker
	amendDraft              string
	amendReading            bool
	amendTried              bool
	amendSeq                uint64
	ai                      commitAIState
}

func (s *commitEditorState) closeRepo() {
	s.ai.invalidate()
	ai := commitAIState{
		scopeSeq:   s.ai.scopeSeq,
		draftRev:   s.ai.draftRev,
		generateFn: s.ai.generateFn,
		keyStoreFn: s.ai.keyStoreFn,
	}
	*s = commitEditorState{edited: s.edited, local: s.local, amendDraft: s.amendDraft, amendTried: s.amendTried, ai: ai}
}

func (g *gitState) commitAttemptStarted() {
	g.commitOptions.NoVerify = false
	g.commitEditor.optionsOpen, g.commitEditor.messagePicker = false, nil
	g.commitEditor.ai.invalidate()
}

func commitPreference(choice session.GitCommitChoice, fallback bool) bool {
	switch choice {
	case session.GitCommitOn:
		return true
	case session.GitCommitOff:
		return false
	default:
		return fallback
	}
}

func setCommitPreference(value bool) session.GitCommitChoice {
	if value {
		return session.GitCommitOn
	}
	return session.GitCommitOff
}

func (g *gitState) commitRequestOptions(s settings.Settings, now time.Time) gitx.CommitOptions {
	prefs, editor := g.commitOptions, &g.commitEditor
	o := gitx.CommitOptions{
		Amend: prefs.Amend, Author: strings.TrimSpace(prefs.Author), NoVerify: prefs.NoVerify,
		Signoff: commitPreference(prefs.Signoff, s.GitSignoff),
		Sign:    editor.signReady && commitPreference(prefs.Sign, editor.signDefault || s.GitCommitSign),
	}
	if prefs.Amend && prefs.AuthorNow {
		o.Date = now
	} else if prefs.Amend {
		o.Date = g.last.When
	}
	return o
}

func (g *gitState) commitRequestOptionsFor(plan commitPlan, s settings.Settings, now time.Time) gitx.CommitOptions {
	o := g.commitRequestOptions(s, now)
	if len(plan.targets) > 1 {
		o.Amend = false
		o.Date = time.Time{}
		o.All = plan.commitAll
		return o
	}
	if len(plan.targets) == 1 {
		target := plan.targets[0].repo
		if o.Amend {
			o.All = false
			if g.commitOptions.AuthorNow {
				o.Date = now
			} else if target != nil {
				o.Date = target.last.When
			}
		} else {
			o.All = plan.commitAll
		}
	}
	return o
}

func validCommitAuthor(author string) bool {
	author = strings.TrimSpace(author)
	if author == "" {
		return true
	}
	name, address, ok := strings.Cut(author, "<")
	if !ok || !strings.HasSuffix(address, ">") || strings.TrimSpace(name) == "" || strings.Count(author, "<")+strings.Count(author, ">") != 2 ||
		strings.ContainsAny(author, "\x00\r\n") {
		return false
	}
	email := strings.TrimSuffix(address, ">")
	parsed, err := mail.ParseAddress(email)
	return err == nil && parsed.Address == email
}

type commitEditorConfig struct {
	id                     gitx.Identity
	signDefault, signReady bool
	template               string
	recent                 []string
	idErr, signErr         error
	templateErr, recentErr error
}

func readCommitEditor(ctx context.Context, repo *gitx.Repo) commitEditorConfig {
	var result commitEditorConfig
	result.id, result.idErr = repo.Identity(ctx)
	result.signDefault, result.signReady, result.signErr = repo.SigningConfigured(ctx)
	result.template, result.templateErr = repo.CommitTemplate(ctx)
	result.recent, result.recentErr = repo.RecentMessages(ctx, commitHistoryLimit)
	return result
}

func (w *Workbench) loadCommitEditor() {
	g := &w.git
	rs := g.repoState
	editor := &g.commitEditor
	if rs.repo == nil || editor.loaded || editor.loading {
		return
	}
	editor.repo = rs
	editor.loading = true
	editor.configSeq++
	gen, seq, ctx, repo := rs.gen, editor.configSeq, rs.ctx, rs.repo
	go func() {
		result := readCommitEditor(ctx, repo)
		w.updateCurrentRepo(rs, gen, func() {
			if seq != editor.configSeq {
				return
			}
			editor.loading, editor.loaded = false, true
			if result.idErr == nil {
				editor.identityKnown, editor.identity = true, result.id
			}
			editor.signDefault, editor.signReady = result.signDefault, result.signReady
			editor.template, editor.recent = result.template, result.recent
			for _, err := range []error{result.idErr, result.signErr, result.templateErr, result.recentErr} {
				if err != nil && !errors.Is(err, context.Canceled) {
					w.logf(outputGit, true, locales.OutputGitCommandFailed("config", gitMessage(err)))
				}
			}
			g.fillCommitTemplate()
		})
	}()
}

func (g *gitState) fillCommitTemplate() {
	if !g.commitEditor.edited && !g.commitOptions.Amend && g.msg == "" {
		g.msg = g.commitEditor.template
	}
}

func (g *gitState) setCommitMessage(msg string) {
	g.msg = msg
	g.commitEditor.edited = true
	g.commitEditor.cycle = nil
	g.commitEditor.ai.noteDraftEdited()
}

func (w *Workbench) setCommitAmend(enabled bool) {
	g, editor := &w.git, &w.git.commitEditor
	if g.commitOptions.Amend == enabled {
		return
	}
	g.commitOptions.Amend = enabled
	editor.ai.noteDraftEdited()
	editor.ai.invalidate()
	editor.amendSeq++
	editor.amendReading, editor.amendTried = false, false
	editor.cycle = nil
	if enabled {
		editor.amendDraft = g.msg
		w.fillAmendMessage()
	} else {
		g.msg = editor.amendDraft
		editor.amendDraft = ""
		g.fillCommitTemplate()
	}
}

func (w *Workbench) fillAmendMessage() {
	g, editor := &w.git, &w.git.commitEditor
	rs := g.repoState
	if !g.commitOptions.Amend || !rs.hasLast || rs.repo == nil || editor.amendReading || editor.amendTried || strings.TrimSpace(g.msg) != "" {
		return
	}
	editor.amendReading, editor.amendTried = true, true
	gen, seq, repo, ctx := rs.gen, editor.amendSeq, rs.repo, rs.ctx
	head, draft := rs.last.Hash, g.msg
	go func() {
		detail, err := repo.CommitDetails(ctx, head)
		w.updateCurrentRepo(rs, gen, func() {
			if seq != editor.amendSeq {
				return
			}
			editor.amendReading = false
			if err != nil {
				w.gitFailed(err, "show")
				return
			}
			if rs.last.Hash != head {
				editor.amendTried = false
				w.fillAmendMessage()
			} else if g.msg == draft {
				g.msg = gitCommitMessage(detail)
			}
		})
	}()
}

func (w *Workbench) cycleCommitMessage(step int) {
	if w.git.repo != nil && !w.git.integrationBlocked() {
		w.focusGitCommit()
		w.git.cycleCommitMessage(step)
	}
}

func (w *Workbench) invalidateCommitEditor() {
	s := &w.git.commitEditor
	s.configSeq++
	s.loaded, s.loading = false, false
	if w.leftOpen && w.view == viewGit {
		w.loadCommitEditor()
	}
}

// Alert only after an actual edit or an attempt to submit the author.
func commitAuthorRule(value *string) formRule {
	return formRule{value, func() string {
		if !validCommitAuthor(*value) {
			return locales.GitCommitAuthorInvalid()
		}
		return ""
	}}
}

func (s *commitEditorState) noteUserDraftEdited() {
	s.edited = true
	s.cycle = nil
	s.amendSeq++
	s.amendReading, s.amendTried = false, true
	s.ai.noteDraftEdited()
}
