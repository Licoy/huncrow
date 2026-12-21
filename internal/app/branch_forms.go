package app

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

type refFormName struct {
	value, checked, err string
}

func (n *refFormName) validation() string {
	if strings.TrimSpace(n.value) == "" {
		return locales.GitFieldRequired()
	}
	if strings.TrimSpace(n.value) != n.checked {
		return locales.GitRefInvalid()
	}
	return n.err
}

func (n *refFormName) check(w *Workbench, d *formDialog, except string, tags bool) {
	name := strings.TrimSpace(n.value)
	if name == n.checked {
		return
	}
	n.checked, n.err = name, ""
	d.err, d.disabled = "", true
	if name == "" {
		d.generation++
		return
	}
	gitFormRead(w, d, func(repo *gitx.Repo, ctx context.Context) (string, error) {
		return validateGitRef(ctx, repo, name, except, tags)
	}, func(message string, err error) {
		n.err = message
		d.disabled = message != "" || err != nil
		if err != nil {
			d.err = gitMessage(err)
		}
	})
}

func validateGitRef(ctx context.Context, repo *gitx.Repo, name, except string, tags bool) (string, error) {
	if !repo.ValidRefName(ctx, name) {
		return locales.GitRefInvalid(), nil
	}
	if tags {
		existing, err := repo.Tags(ctx)
		if slices.ContainsFunc(existing, func(tag gitx.Tag) bool { return tag.Name == name }) {
			return locales.GitRefTaken(), nil
		}
		return "", err
	}
	branches, err := repo.Branches(ctx)
	if slices.ContainsFunc(branches, func(br gitx.Branch) bool { return !br.Remote && br.Name == name && br.Name != except }) {
		return locales.GitRefTaken(), nil
	}
	return "", err
}

func (w *Workbench) openBranchForm(base, old string) {
	w.openBranchFormFor(w.git.repoState, base, old)
}

func (w *Workbench) openBranchFormFor(rs *repoState, base, old string) {
	if rs == nil {
		rs = w.git.repoState
	}
	if rs == nil || rs.repo == nil || rs.writeBlocked() {
		return
	}
	n := refFormName{value: old}
	checkout := !rs.integrationBlocked()
	d := &formDialog{id: "new-branch-dialog", title: locales.GitBranchNewTitle(), primary: locales.GitCreateRef(), disabled: old == ""}
	if base != "" && old == "" {
		d.title = locales.GitBranchFromTitle()
	}
	if old != "" {
		d.id, d.title, d.primary = "rename-branch-dialog", locales.GitBranchRenameTitle(), locales.ActionRename()
	}
	d.rules = []formRule{{&n.value, n.validation}}
	d.body = func(c *ui.Context, p *theme.Palette, d *formDialog) {
		d.field(c, p, "branch-name", locales.GitBranchName(), &n.value, true)
		n.check(w, d, old, false)
		if old == "" {
			d.check(c.Key("branch-checkout"), p, locales.GitBranchCheckoutNew(), &checkout, rs.integrationBlocked())
		}
	}
	d.submit = func() {
		name := strings.TrimSpace(n.value)
		if old != "" {
			w.submitGitForm(d, "branch -m", false, func(ctx context.Context, repo *gitx.Repo) error {
				return repo.RenameBranch(ctx, old, name)
			}, func() { w.toast(locales.GitBranchRenamed(name)) })
			return
		}
		if checkout && !rs.integrationBlocked() {
			w.form = nil
			w.checkoutBranchFor(rs, gitx.CheckoutTarget{Branch: name}, base, true)
			return
		}
		w.submitGitForm(d, "branch", false, func(ctx context.Context, repo *gitx.Repo) error {
			return repo.CreateBranch(ctx, name, base, false)
		}, func() { w.toast(locales.GitBranchCreated(name)) })
	}
	w.showGitFormFor(rs, d)
}

func (w *Workbench) openRevisionForm() {
	w.openRevisionFormFor(w.git.repoState)
}

func (w *Workbench) openRevisionFormFor(rs *repoState) {
	if rs == nil {
		rs = w.git.repoState
	}
	rev := ""
	d := &formDialog{id: "checkout-revision-dialog", title: locales.GitCheckoutRevisionTitle(), primary: locales.GitCheckout()}
	d.rules = []formRule{requiredField(&rev)}
	d.body = func(c *ui.Context, p *theme.Palette, d *formDialog) {
		d.field(c, p, "revision", locales.GitCheckoutRevisionLabel(), &rev, true)
	}
	d.submit = func() {
		w.form = nil
		rev = strings.TrimSpace(rev)
		w.confirmRevisionFor(rs, rev, rev)
	}
	w.showGitFormFor(rs, d)
}

func (w *Workbench) confirmRevision(rev, label string) {
	w.confirmRevisionFor(w.git.repoState, rev, label)
}

func (w *Workbench) confirmRevisionFor(rs *repoState, rev, label string) {
	if rs == nil {
		rs = w.git.repoState
	}
	if rs == nil {
		return
	}
	gen := rs.gen
	w.ask = &askRequest{title: locales.GitDetachedConfirm(label), confirm: locales.GitCheckout(), open: true, do: func() {
		if !w.git.repoValid(rs, gen) {
			return
		}
		w.startGitMutationFor(rs, "switch --detach", true, func(ctx context.Context, repo *gitx.Repo) error {
			return repo.CheckoutRevision(ctx, rev)
		}, func(err error) {
			if w.git.repoValid(rs, gen) {
				w.gitIntegrationDoneFor(rs, err, "switch --detach", locales.BranchSwitched(label))
			}
		})
	}}
}

func (w *Workbench) checkoutBranch(target gitx.CheckoutTarget, base string, create bool) {
	w.checkoutBranchFor(w.git.repoState, target, base, create)
}

func (w *Workbench) checkoutBranchFor(rs *repoState, target gitx.CheckoutTarget, base string, create bool) {
	if rs == nil {
		rs = w.git.repoState
	}
	if rs == nil {
		return
	}
	gen := rs.gen
	w.startGitMutationFor(rs, "checkout", true, func(ctx context.Context, repo *gitx.Repo) error {
		switch {
		case create:
			return repo.CreateBranch(ctx, target.Branch, base, true)
		case target.RemoteBranch != "":
			return repo.CheckoutRemote(ctx, target.RemoteBranch, target.Branch)
		default:
			return repo.Checkout(ctx, target.Branch)
		}
	}, func(err error) {
		if !w.git.repoValid(rs, gen) {
			return
		}
		var files *gitx.LocalChangesError
		if errors.As(err, &files) {
			if w.set.GitAutoStash {
				w.smartCheckoutFor(rs, target, base, create)
			} else {
				w.confirmSmartCheckoutFor(rs, target, base, create, files.Files)
			}
			return
		}
		w.gitIntegrationDoneFor(rs, err, "checkout", locales.BranchSwitched(target.Branch))
	})
}

func (w *Workbench) confirmSmartCheckout(target gitx.CheckoutTarget, base string, create bool, files []string) {
	w.confirmSmartCheckoutFor(w.git.repoState, target, base, create, files)
}

func (w *Workbench) confirmSmartCheckoutFor(rs *repoState, target gitx.CheckoutTarget, base string, create bool, files []string) {
	if rs == nil {
		rs = w.git.repoState
	}
	d := &formDialog{id: "smart-checkout-dialog", title: locales.GitBranchSmart(), primary: locales.GitBranchSmart()}
	d.focusPrimary = true
	d.body = func(c *ui.Context, p *theme.Palette, d *formDialog) {
		ui.Text(c, locales.GitBranchSmartFiles()).FontSize(theme.FontUI).TextColor(p.Text2)
		ui.Scroll(c.Key("smart-checkout-files")).MaxHeight(theme.DialogListMax).Padding(theme.Space8).Gap(theme.Space4).
			Background(p.Base).Radius(theme.RadiusM).Children(func() {
			for _, file := range files {
				w.gitChangedFileButton(c.Key(file), p, gitx.CommitFile{Path: file, Status: 'M'}).
					OnClick(func() { w.openFile(rs.absPath(file), true) })
			}
		})
	}
	d.submit = func() {
		w.form = nil
		w.smartCheckoutFor(rs, target, base, create)
	}
	w.showGitFormFor(rs, d)
}

func (w *Workbench) smartCheckout(target gitx.CheckoutTarget, base string, create bool) {
	w.smartCheckoutFor(w.git.repoState, target, base, create)
}

func (w *Workbench) smartCheckoutFor(rs *repoState, target gitx.CheckoutTarget, base string, create bool) {
	if rs == nil {
		rs = w.git.repoState
	}
	if rs == nil {
		return
	}
	gen := rs.gen
	created := false
	w.startGitMutationFor(rs, "smart checkout", true, func(ctx context.Context, repo *gitx.Repo) error {
		if create {
			if err := repo.CreateBranch(ctx, target.Branch, base, false); err != nil {
				return err
			}
			created = true
		}
		return repo.SmartCheckout(ctx, target)
	}, func(err error) {
		if !w.git.repoValid(rs, gen) {
			return
		}
		if errors.Is(err, gitx.ErrStashConflict) {
			w.gitConflictToastFor(rs, locales.GitConflictNotice())
			w.toastAction(locales.GitBranchSmartStash(), locales.GitViewStash(), func() {
				if w.git.repoIsCurrent(rs, gen) {
					w.focusGitStash()
				}
			})
			return
		}
		if err != nil && created {
			w.toast(locales.GitBranchCreatedCheckoutFailed(target.Branch))
		}
		w.gitIntegrationDoneFor(rs, err, "smart checkout", locales.BranchSwitched(target.Branch))
	})
}

func (w *Workbench) openUpstreamForm(branch, prior string, then func()) {
	w.openUpstreamFormFor(w.git.repoState, branch, prior, then)
}

func (w *Workbench) openUpstreamFormFor(rs *repoState, branch, prior string, then func()) {
	if rs == nil {
		rs = w.git.repoState
	}
	if rs == nil || rs.repo == nil || branch == "" {
		return
	}
	d := &formDialog{id: "git-upstream-dialog", title: locales.GitBranchUpstreamTitle(), primary: locales.GitBranchUpstreamTitle(), disabled: true}
	choice := strings.TrimPrefix(prior, "refs/remotes/")
	var choices []string
	d.body = func(c *ui.Context, p *theme.Palette, d *formDialog) {
		if len(choices) == 0 && !d.disabled {
			ui.Text(c, locales.GitBranchNoUpstreams()).FontSize(theme.FontUI).TextColor(p.Text2)
		}
		selectControl(c.Key("upstream"), p, locales.GitBranchUpstreamLabel(), &choice, choices, func(value string) string {
			if value == "" {
				return locales.GitBranchNoUpstreamChoice()
			}
			return value
		}, d.running || len(choices) == 0).OnChange(func() { d.edit(&choice) })
	}
	d.rules = []formRule{{&choice, func() string {
		if choice == "" && prior == "" {
			return locales.GitFieldRequired()
		}
		return ""
	}}}
	d.submit = func() {
		rev := choice
		if rev != "" {
			rev = "refs/remotes/" + rev
		}
		w.submitGitForm(d, "branch --set-upstream-to", false, func(ctx context.Context, repo *gitx.Repo) error {
			return repo.SetUpstream(ctx, branch, rev)
		}, func() {
			w.toast(locales.GitBranchUpstreamDone(branch))
			if then != nil {
				then()
			}
		})
	}
	w.showGitFormFor(rs, d)
	gitFormRead(w, d, (*gitx.Repo).Branches, func(branches []gitx.Branch, err error) {
		if err != nil {
			d.err = gitMessage(err)
			return
		}
		if prior != "" {
			choices = append(choices, "")
		}
		for _, br := range branches {
			if br.Remote {
				choices = append(choices, br.Name)
			}
		}
		if !slices.Contains(choices, choice) {
			choice = firstOr(choices, "")
		}
		d.disabled = false
	})
}
