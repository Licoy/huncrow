package app

import (
	"context"
	"path/filepath"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/agents"
	"github.com/Licoy/huncrow/internal/document"
	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/gitx"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/locales"
)

// aiPendingPrompt is a prompt that has not reached the agent: kept while the AI
// panel is opening or connecting, queued behind a running turn, or being
// prepared. refs are those the user attached.
type aiPendingPrompt struct {
	text string
	refs []agents.Ref

	id       uint64      // in the conversation's queue, 0 when never queued
	implicit *agents.Ref // editor context when the user sent it
	buffers  map[string]string
}

type aiContextAction int

const (
	aiCtxAdd aiContextAction = iota
	aiCtxExplain
	aiCtxReview
	aiCtxReviewChanges
	aiCtxAsk
)

// aiRefsForTreePaths converts file tree paths into deduplicated AI references:
// workspace root becomes RefProject, directories become RefDir, files become RefFile.
func aiRefsForTreePaths(paths []string, root string, isDir func(string) bool) []agents.Ref {
	if len(paths) == 0 {
		return nil
	}
	cleanRoot := ""
	if root != "" {
		cleanRoot = filepath.Clean(root)
	}
	refs := make([]agents.Ref, 0, len(paths))
	for _, p := range paths {
		if p == "" {
			continue
		}
		clean := filepath.Clean(p)
		switch {
		case cleanRoot != "" && fsutil.EqualPath(clean, cleanRoot):
			refs = append(refs, agents.Ref{Kind: agents.RefProject, Path: cleanRoot})
		case isDir != nil && isDir(clean):
			refs = append(refs, agents.Ref{Kind: agents.RefDir, Path: clean})
		default:
			refs = append(refs, agents.Ref{Kind: agents.RefFile, Path: clean})
		}
	}
	return dedupAIRefs(nil, refs...)
}

// aiRefForProject builds a RefProject reference for root.
func aiRefForProject(root string) []agents.Ref {
	if root == "" {
		return nil
	}
	return []agents.Ref{{Kind: agents.RefProject, Path: filepath.Clean(root)}}
}

// aiEditorRef builds a RefSelection (when tab has a non-empty selection) or
// RefFile for a text editor tab.
func aiEditorRef(t *docTab) (agents.Ref, bool) {
	return aiEditorRefWithOptions(t, true, false)
}

// aiTabRef builds a RefFile for a text file tab.
func aiTabRef(t *docTab) (agents.Ref, bool) {
	if t == nil || t.kind != kindText || t.path == "" {
		return agents.Ref{}, false
	}
	return agents.Ref{Kind: agents.RefFile, Path: filepath.Clean(t.path)}, true
}

// aiGitDiffReader is the subset of gitx.Repo needed to assemble unified diffs
// for Git change references in the background.
type aiGitDiffReader interface {
	FileVersions(ctx context.Context, rel string) (gitx.FileVersions, error)
	Show(ctx context.Context, rev, name string) ([]byte, error)
}

const aiGitDiffContextLines = 3

// formatUnifiedDiff formats line changes between oldText and newText into a
// standard unified diff with contextLines of surrounding context.
func formatUnifiedDiff(rel, origRel, oldText, newText string, hasOld, hasNew bool, contextLines int) string {
	lines := buildCompactUnifiedDiff(oldText, newText, contextLines)
	if len(lines) == 0 {
		return ""
	}
	oldPath := "/dev/null"
	if hasOld {
		name := origRel
		if name == "" {
			name = rel
		}
		oldPath = "a/" + filepath.ToSlash(name)
	}
	newPath := "/dev/null"
	if hasNew {
		newPath = "b/" + filepath.ToSlash(rel)
	}
	var b strings.Builder
	b.WriteString("--- ")
	b.WriteString(oldPath)
	b.WriteByte('\n')
	b.WriteString("+++ ")
	b.WriteString(newPath)
	b.WriteByte('\n')
	for _, l := range lines {
		if l.Kind == '@' {
			b.WriteString(l.Text)
			b.WriteByte('\n')
			continue
		}
		b.WriteByte(l.Kind)
		b.WriteString(l.Text)
		b.WriteByte('\n')
	}
	return b.String()
}

// buildAIGitChangeRef builds a RefDiff containing the unified diff for a Git
// change, falling back to RefFile if the diff cannot be computed (binary,
// unmerged, submodule, error, or empty diff).
func buildAIGitChangeRef(ctx context.Context, repo aiGitDiffReader, absPath, rel, origRel string, fallback document.Encoding) agents.Ref {
	if absPath == "" {
		return agents.Ref{}
	}
	clean := filepath.Clean(absPath)
	fallbackRef := agents.Ref{Kind: agents.RefFile, Path: clean}
	if repo == nil || rel == "" {
		return fallbackRef
	}
	versions, err := repo.FileVersions(ctx, rel)
	if err != nil {
		return fallbackRef
	}
	oldBytes, hasOld := versions.Head, versions.InHead
	if !hasOld && origRel != "" {
		if b, showErr := repo.Show(ctx, "HEAD", origRel); showErr == nil {
			oldBytes, hasOld = b, true
		}
	}
	newBytes, hasNew := versions.Worktree, versions.InWorktree
	oldText, okOld := blobText(rel, oldBytes, fallback)
	newText, okNew := blobText(rel, newBytes, fallback)
	if !okOld || !okNew {
		return fallbackRef
	}
	diffText := formatUnifiedDiff(rel, origRel, oldText, newText, hasOld, hasNew, aiGitDiffContextLines)
	if diffText == "" {
		return fallbackRef
	}
	return agents.Ref{
		Kind: agents.RefDiff,
		Path: clean,
		Text: diffText,
	}
}

// treeTargetPaths returns all selected tree paths when multi-selection includes
// path, or path alone otherwise, excluding entries outside the workspace.
func (w *Workbench) treeTargetPaths(path string) []string {
	if path == "" || w.tree.info[path].Outside {
		return nil
	}
	if sel, ok := w.tree.state.List.Selection.(*ui.Selection[string]); ok && sel != nil && sel.Has(path) {
		var paths []string
		for i := range w.tree.state.Rows() {
			p := w.tree.state.Item(i)
			if p == "" || p == newItemKey || w.tree.info[p].Outside {
				continue
			}
			if sel.Has(p) {
				paths = append(paths, p)
			}
		}
		if len(paths) > 0 {
			if !slices.Contains(paths, path) {
				paths = append(paths, path)
			}
			return paths
		}
	}
	return []string{path}
}

// aiContextMenuDisabledReason returns the localized reason AI context menu
// actions are disabled, or "" when available.
func (w *Workbench) aiContextMenuDisabledReason() string {
	if !w.set.AIEnabled {
		return locales.AiContextDisabled()
	}
	if w.ws == nil {
		return locales.AiContextNoFolder()
	}
	if w.trust.ctx == nil {
		return locales.AiContextUntrusted()
	}
	return ""
}

func (w *Workbench) aiSubmenuEntry(reviewLabel string, reviewAction aiContextAction, disabled bool, tooltip string, run func(aiContextAction)) menuEntry {
	item := func(icon *ui.SVG, label string, act aiContextAction) menuEntry {
		return menuEntry{
			Icon:     icon,
			Label:    label,
			Disabled: disabled,
			Tooltip:  tooltip,
			Do:       func() { run(act) },
		}
	}
	return menuEntry{
		Icon:  icons.AI,
		Label: locales.AiMenu(),
		Sub: []menuEntry{
			item(icons.Attach, locales.AiMenuAddToChat(), aiCtxAdd),
			item(icons.Brain, locales.AiMenuExplain(), aiCtxExplain),
			item(icons.Preview, reviewLabel, reviewAction),
			item(icons.NewChat, locales.AiMenuAsk(), aiCtxAsk),
		},
	}
}

func (w *Workbench) aiRefsMenuEntry(refs []agents.Ref) menuEntry {
	reason := w.aiContextMenuDisabledReason()
	disabled := reason != "" || len(refs) == 0
	cloned := slices.Clone(refs)
	return w.aiSubmenuEntry(locales.AiMenuReview(), aiCtxReview, disabled, reason, func(act aiContextAction) {
		w.aiExecuteContextAction(act, cloned)
	})
}

func (w *Workbench) aiTreeRowMenuEntry(path string) menuEntry {
	paths := w.treeTargetPaths(path)
	refs := aiRefsForTreePaths(paths, w.aiRootPath(), w.isDir)
	return w.aiRefsMenuEntry(refs)
}

func (w *Workbench) aiTreeRootMenuEntry(root string) menuEntry {
	return w.aiRefsMenuEntry(aiRefForProject(root))
}

func (w *Workbench) aiGitChangesMenuEntry(items []gitChangeItem) menuEntry {
	reason := w.aiContextMenuDisabledReason()
	disabled := reason != "" || len(items) == 0
	cloned := slices.Clone(items)
	return w.aiSubmenuEntry(locales.AiMenuReviewChanges(), aiCtxReviewChanges, disabled, reason, func(act aiContextAction) {
		w.aiRunGitChangesAction(act, cloned)
	})
}

func (w *Workbench) aiExecuteContextAction(action aiContextAction, refs []agents.Ref) {
	refs = dedupAIRefs(nil, refs...)
	if len(refs) == 0 || !w.aiCanConnect() {
		return
	}
	switch action {
	case aiCtxAdd:
		w.aiAddRefs(refs...)
	case aiCtxAsk:
		w.aiAddRefs(refs...)
		w.aiFocusInput()
	case aiCtxExplain:
		w.aiEnqueueOrSend(locales.AiPromptExplain(), refs)
	case aiCtxReview:
		w.aiEnqueueOrSend(locales.AiPromptReview(), refs)
	case aiCtxReviewChanges:
		w.aiEnqueueOrSend(locales.AiPromptReviewChanges(), refs)
	}
}

func (w *Workbench) aiRunGitChangesAction(action aiContextAction, items []gitChangeItem) {
	if len(items) == 0 || !w.aiCanConnect() {
		return
	}
	type diffTarget struct {
		repo    *gitx.Repo
		absPath string
		rel     string
		origRel string
	}
	targets := make([]diffTarget, 0, len(items))
	for _, it := range items {
		rs := it.repo
		if rs == nil {
			rs = w.git.repoState
		}
		if rs == nil || it.file.Path == "" {
			continue
		}
		targets = append(targets, diffTarget{
			repo:    rs.repo,
			absPath: rs.absPath(it.file.Path),
			rel:     it.file.Path,
			origRel: it.file.OrigPath,
		})
	}
	if len(targets) == 0 {
		return
	}
	w.aiOpen = true
	if action == aiCtxExplain || action == aiCtxReview || action == aiCtxReviewChanges {
		w.aiMaybeAutoConnect()
	}
	wsGen := w.wsGen
	enc := w.fallbackEncoding()
	ctx := w.trust.ctx
	if ctx == nil {
		ctx = w.ctx
	}
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		refs := make([]agents.Ref, 0, len(targets))
		for _, t := range targets {
			if ctx.Err() != nil {
				return
			}
			var reader aiGitDiffReader
			if t.repo != nil {
				reader = t.repo
			}
			if ref := buildAIGitChangeRef(ctx, reader, t.absPath, t.rel, t.origRel, enc); ref.Path != "" {
				refs = append(refs, ref)
			}
		}
		refs = dedupAIRefs(nil, refs...)
		if len(refs) == 0 {
			return
		}
		w.updateLive(func() {
			if w.wsGen != wsGen || !w.aiCanConnect() {
				return
			}
			w.aiExecuteContextAction(action, refs)
		})
	}()
}

// aiEnqueueOrSend sends prompt with refs immediately when the active chat is
// ready, queues it behind a running response, or keeps it in pendingSend while
// connecting or opening.
func (w *Workbench) aiEnqueueOrSend(prompt string, refs []agents.Ref) {
	if !w.aiCanConnect() {
		return
	}
	refs = dedupAIRefs(nil, refs...)
	w.aiOpen = true
	chat := w.ai.chat
	if chat != nil && (chat.status == aiChatReady || chat.running()) && chat.info.ID != "" {
		if !w.aiSendWithRefs(prompt, refs, false) {
			w.aiRestorePromptToDraft(prompt, refs)
		}
		return
	}
	if chat != nil && chat.status == aiChatAuthRequired {
		w.aiRestorePromptToDraft(prompt, refs)
		return
	}
	w.ai.pendingSend = &aiPendingPrompt{text: prompt, refs: refs}
	switch {
	case chat == nil:
		w.aiMaybeAutoConnect()
		if w.ai.chat == nil && w.aiAgents.loaded {
			w.aiRestorePendingSendToDraft()
		}
	case chat.status == aiChatConnecting:
		// Wait for aiFinishOpen to flush pendingSend.
	case chat.status == aiChatDisconnected:
		w.aiReconnect()
	case chat.status == aiChatError:
		w.aiRetryCurrent()
	default:
		w.aiMaybeAutoConnect()
	}
}

// aiRestorePendingSendToDraft discards any queued pendingSend and moves its
// text and references back into the composer draft.
func (w *Workbench) aiRestorePendingSendToDraft() {
	p := w.ai.pendingSend
	if p == nil {
		return
	}
	w.ai.pendingSend = nil
	w.aiRestorePromptToDraft(p.text, p.refs)
}

func (w *Workbench) aiRestorePromptToDraft(text string, refs []agents.Ref) {
	if len(refs) > 0 {
		w.ai.refs = dedupAIRefs(w.ai.refs, refs...)
	}
	w.ai.draft = aiJoinDraft(w.ai.draft, text)
	w.ai.focusInput = true
}

// aiJoinDraft adds text on a line of its own below what draft holds.
func aiJoinDraft(draft, text string) string {
	switch {
	case text == "":
		return draft
	case strings.TrimSpace(draft) == "":
		return text
	default:
		return draft + "\n" + text
	}
}
