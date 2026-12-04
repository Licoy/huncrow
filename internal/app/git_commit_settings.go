package app

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/settings"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

const gitCommitPromptWarnBytes = settings.GitCommitMessagePromptMaxBytes * 3 / 4

type gitCommitPromptCheck struct {
	bytes     int
	maxBytes  int
	overBytes int
	nearLimit bool
	overLimit bool
	hasNUL    bool
	valid     bool
}

func validateGitCommitPrompt(text string) gitCommitPromptCheck {
	n := len(text)
	maxBytes := settings.GitCommitMessagePromptMaxBytes
	hasNUL := strings.ContainsRune(text, '\x00')
	overLimit := n > maxBytes
	overBytes := 0
	if overLimit {
		overBytes = n - maxBytes
	}
	return gitCommitPromptCheck{
		bytes:     n,
		maxBytes:  maxBytes,
		overBytes: overBytes,
		nearLimit: !overLimit && n >= gitCommitPromptWarnBytes,
		overLimit: overLimit,
		hasNUL:    hasNUL,
		valid:     !overLimit && !hasNUL,
	}
}

type gitCommitPromptState struct {
	draft       string
	synced      string
	initialized bool
	inputHandle ui.Handle
	wantFocus   bool
}

func (s *gitCommitPromptState) syncFromSetting(current string) {
	if !s.initialized || current != s.synced {
		s.draft = current
		s.synced = current
		s.initialized = true
	}
}

// applyDraft validates the current draft and, when valid, writes it back to
// *target and records it as synced. Invalid drafts (>2048 bytes or containing
// NUL) stay in s.draft without mutating *target so settings.Save is never
// called with an invalid value.
func (s *gitCommitPromptState) applyDraft(target *string) gitCommitPromptCheck {
	check := validateGitCommitPrompt(s.draft)
	if check.valid && target != nil && *target != s.draft {
		*target = s.draft
		s.synced = s.draft
	}
	return check
}

func gitCommitIncludeHistoryMatch(matches func(...string) bool) bool {
	return matches(
		"commit", "commit message", "history", "ai", "examples",
		"提交信息", "提交訊息", "历史", "歷史", "示例", "範例",
	)
}

func gitCommitPromptMatch(current string, matches func(...string) bool) bool {
	return matches(
		"commit", "commit message", "prompt", "ai", "style", "conventional",
		"提交信息", "提交訊息", "提示词", "提示詞",
		locales.GitCommitPromptConfigureAI(), current,
	)
}

func (w *Workbench) gitCommitPromptHeaderActions(c *ui.Context, p *theme.Palette) {
	settingsJumpLink(c.Key("git-commit-prompt-goto-ai"), p, locales.GitCommitPromptConfigureAI()).
		OnClick(w.jumpToAICommitSettings)
}

func (w *Workbench) gitCommitPromptControl(c *ui.Context, p *theme.Palette) {
	st := &w.page.gitCommitPrompt
	st.syncFromSetting(w.set.GitCommitMessagePrompt)

	check := validateGitCommitPrompt(st.draft)
	border := p.Line
	if !check.valid {
		border = p.Deleted
	} else if st.inputHandle.Focused(c) {
		border = p.Accent
	}

	ui.Column(c).AlignItems(ui.Stretch).Gap(theme.Space6).Children(func() {
		ta := ui.TextAreaBase(c.Key("git-commit-prompt-input"), &st.draft).Bind(&st.inputHandle).
			Height(theme.GitCommitPromptHeight).FillWidth().MinWidth(0).
			Padding(theme.Space8, theme.Space10).Radius(theme.RadiusM).
			Background(p.Elev).Border(theme.Hairline, border).
			FontSize(theme.FontUI).TextColor(p.Text).CaretColor(p.Accent).
			PlaceholderColor(p.Text3).Placeholder(locales.GitCommitPromptPlaceholder()).
			Label(settingName("git.commitMessagePrompt"))
		if ta.Changed() {
			check = st.applyDraft(&w.set.GitCommitMessagePrompt)
		}
		if st.wantFocus {
			st.wantFocus = false
			w.focusControl(c, &st.inputHandle)
		}

		if check.nearLimit || !check.valid {
			ui.Row(c.Key("git-commit-prompt-meta")).AlignItems(ui.Center).Gap(theme.Space12).MinWidth(0).Children(func() {
				if !check.valid {
					errMsg := locales.GitCommitPromptInvalidNUL()
					if check.overLimit {
						errMsg = locales.GitCommitPromptTooLong(check.maxBytes, check.overBytes)
					}
					ui.Text(c.Key("git-commit-prompt-err"), errMsg).
						FontSize(theme.FontSmall).TextColor(p.Deleted).Grow(1).MinWidth(0).Role(ui.RoleAlert)
				} else {
					ui.Spacer(c)
				}
				if check.nearLimit || check.overLimit {
					countColor := p.Warning
					if check.overLimit {
						countColor = p.Deleted
					}
					ui.Text(c.Key("git-commit-prompt-count"), locales.GitCommitPromptByteCount(check.bytes, check.maxBytes)).
						Font(theme.CodeFont).FontSize(theme.FontCaption).TextColor(countColor).SingleLine().Shrink(0).Role(ui.RoleStatus)
				}
			})
		}
	})
}
