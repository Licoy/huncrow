package app

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui/editor"

	"github.com/Licoy/huncrow/internal/agents"
	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/internal/keymap"
	"github.com/Licoy/huncrow/locales"
)

// editorContextMenuEntries builds Huncrow's custom-drawn context menu for
// t's code editor, matching MyGo's built-in editor commands plus workbench
// split and file actions.
func (w *Workbench) editorContextMenuEntries(t *docTab) []menuEntry {
	if t == nil || t.st == nil {
		return nil
	}
	st := t.st
	ro := st.ReadOnly
	mod := w.editorModFlag()
	hasSel := editorHasNonEmptySelection(st)

	runCmd := func(cmd editor.Command) func() {
		return func() { w.runEditorCommand(t, cmd) }
	}

	var entries []menuEntry
	if isPythonTab(t) {
		tab := t
		entries = append(entries,
			menuEntry{
				Icon:     icons.Play,
				Label:    locales.ActionPythonRunFile(),
				Shortcut: w.shortcut(actionPythonRunFile).Text,
				Disabled: w.pythonRunDisabled(tab),
				Do:       func() { w.runPythonTab(tab) },
			},
			menuEntry{Sep: true},
		)
	}
	if st.OnDefinition != nil {
		entries = append(entries, menuEntry{
			Icon:     icons.CodeFile,
			Label:    locales.ActionEditorDefinition(),
			Shortcut: w.shortcut("editor.definition").Text,
			Do:       runCmd(editor.GoToDefinition),
		}, menuEntry{
			Icon:     icons.KindInterface,
			Label:    locales.ActionEditorImplementation(),
			Shortcut: w.shortcut("editor.implementation").Text,
			Do:       func() { w.goToImplementation(t, st.Cursor()) },
		}, menuEntry{
			Icon:     icons.Search,
			Label:    locales.ActionEditorReferences(),
			Shortcut: w.shortcut("editor.references").Text,
			Do:       func() { w.findUsages(t, st.Cursor()) },
		})
		if !ro {
			entries = append(entries,
				menuEntry{
					Icon:     icons.Thinking,
					Label:    locales.ActionEditorQuickFix(),
					Shortcut: w.shortcut(actionQuickFix).Text,
					Disabled: !w.canQuickFixTab(t),
					Do:       func() { w.requestQuickFix(t, nil) },
				},
				menuEntry{
					Icon:     icons.Code,
					Label:    locales.ActionEditorOrganizeImports(),
					Shortcut: w.shortcut(actionOrganizeImports).Text,
					Disabled: !w.canOrganizeImportsTab(t),
					Do:       func() { w.runOrganizeImports(t) },
				},
				menuEntry{
					Icon:     icons.Edit,
					Label:    locales.ActionEditorRename(),
					Shortcut: w.shortcut(actionRenameSymbol).Text,
					Disabled: w.renameUnavailable(t) != "",
					Do:       func() { w.startSymbolRename(t) },
				},
			)
		}
		entries = append(entries, menuEntry{
			Icon:     icons.Preview,
			Label:    locales.ActionEditorPeekDefinition(),
			Shortcut: w.shortcut(actionPeekDefinition).Text,
			Do:       func() { w.peekSymbol(t, lookupPeekDefinition) },
		}, menuEntry{
			Icon:     icons.Preview,
			Label:    locales.ActionEditorPeekImplementation(),
			Shortcut: w.shortcut(actionPeekImplementation).Text,
			Do:       func() { w.peekSymbol(t, lookupPeekImplementation) },
		}, menuEntry{Sep: true})
	}

	entries = append(entries,
		menuEntry{
			Icon:     icons.Edit,
			Label:    editorMenuCut(),
			Shortcut: w.editorShortcut(mod, "x"),
			Disabled: ro,
			Do:       runCmd(editor.Cut),
		},
		menuEntry{
			Icon:     icons.Copy,
			Label:    editorMenuCopy(),
			Shortcut: w.editorShortcut(mod, "c"),
			Do:       runCmd(editor.Copy),
		},
		menuEntry{
			Icon:     icons.OpenFile,
			Label:    editorMenuPaste(),
			Shortcut: w.editorShortcut(mod, "v"),
			Disabled: ro,
			Do:       runCmd(editor.Paste),
		},
		menuEntry{Sep: true},
		menuEntry{
			Icon:     icons.ReplaceAll,
			Label:    editorMenuSelectAll(),
			Shortcut: w.editorShortcut(mod, "a"),
			Do:       runCmd(editor.SelectAll),
		},
	)

	if !ro {
		entries = append(entries, menuEntry{
			Icon:     icons.Code,
			Label:    editorMenuToggleComment(),
			Shortcut: w.shortcut("editor.toggleComment").Text,
			Do:       runCmd(editor.ToggleComment),
		})
		entries = append(entries, menuEntry{Sep: true})
		entries = append(entries, w.formatMenuEntries(t)...)
		entries = append(entries, w.snippetMenuEntries(t)...)
	}

	entries = append(entries, menuEntry{
		Icon:  icons.KindText,
		Label: editorMenuSelection(),
		Sub: []menuEntry{
			{
				Label:    editorMenuSelectNextOccurrence(),
				Shortcut: w.shortcut("editor.selectNext").Text,
				Do:       runCmd(editor.SelectNext),
			},
			{
				Label:    editorMenuSelectAllOccurrences(),
				Shortcut: w.shortcut("editor.selectAllMatches").Text,
				Do:       runCmd(editor.SelectAllMatches),
			},
			{
				Label:    editorMenuExpandSelection(),
				Shortcut: w.shortcut("editor.selectLarger").Text,
				Do:       runCmd(editor.SelectLarger),
			},
			{
				Label:    editorMenuSplitIntoLines(),
				Disabled: !hasSel,
				Do:       runCmd(editor.SplitSelectionIntoLines),
			},
		},
	})

	if !ro {
		entries = append(entries, menuEntry{
			Icon:  icons.FontFamily,
			Label: editorMenuTransform(),
			Sub: []menuEntry{
				{Label: editorMenuUppercase(), Do: runCmd(editor.Uppercase)},
				{Label: editorMenuLowercase(), Do: runCmd(editor.Lowercase)},
				{Label: editorMenuTitleCase(), Do: runCmd(editor.TitleCase)},
				{Label: editorMenuSnakeCase(), Do: runCmd(editor.SnakeCase)},
				{Label: editorMenuKebabCase(), Do: runCmd(editor.KebabCase)},
				{Label: editorMenuCamelCase(), Do: runCmd(editor.CamelCase)},
				{Label: editorMenuPascalCase(), Do: runCmd(editor.PascalCase)},
				{Sep: true},
				{Label: editorMenuSortLines(), Do: runCmd(editor.SortLines)},
				{Label: editorMenuReverseLines(), Do: runCmd(editor.ReverseLines)},
				{Label: editorMenuUniqueLines(), Do: runCmd(editor.UniqueLines)},
				{Label: editorMenuJoinLines(), Shortcut: w.shortcut("editor.joinLines").Text, Do: runCmd(editor.JoinLines)},
				{Label: editorMenuTrimTrailingWhitespace(), Do: runCmd(editor.TrimTrailingWhitespace)},
			},
		})
	}

	if !st.NoFolding {
		entries = append(entries, menuEntry{
			Icon:  icons.CollapseAll,
			Label: editorMenuFolding(),
			Sub: []menuEntry{
				{Label: editorMenuFold(), Shortcut: w.shortcut("editor.fold").Text, Do: runCmd(editor.Fold)},
				{Label: editorMenuUnfold(), Shortcut: w.shortcut("editor.unfold").Text, Do: runCmd(editor.Unfold)},
				{Label: editorMenuFoldAll(), Shortcut: w.shortcut("editor.foldAll").Text, Do: runCmd(editor.FoldAll)},
				{Label: editorMenuUnfoldAll(), Shortcut: w.shortcut("editor.unfoldAll").Text, Do: runCmd(editor.UnfoldAll)},
			},
		})
	}

	tabID := t.id
	tabGroup := t.group
	canMove := w.splitOpen || len(w.groupTabs(tabGroup)) > 1
	entries = append(entries,
		menuEntry{Sep: true},
		menuEntry{
			Icon:     icons.SplitEditor,
			Label:    editorMenuSplitRight(),
			Disabled: !t.canSplit(),
			Shortcut: w.shortcut("editor.split").Text,
			Do:       func() { w.splitTab(tabID) },
		},
		menuEntry{
			Icon:     icons.ArrowRight,
			Label:    splitLabelMoveOtherGroup(),
			Shortcut: w.shortcut("editor.moveToOtherGroup").Text,
			Disabled: !canMove,
			Do:       func() { w.moveTabToOtherGroup(tabID) },
		},
	)
	if w.splitOpen {
		entries = append(entries, menuEntry{
			Icon:  icons.Close,
			Label: splitLabelCloseGroup(),
			Do:    func() { w.closeGroup(tabGroup) },
		})
	}

	if file := t.file(); file != "" {
		inWorkspace := w.ws != nil && w.ws.Contains(file)
		entries = append(entries,
			menuEntry{Sep: true},
			menuEntry{
				Icon:     icons.Focus,
				Label:    locales.ActionRevealInFiles(),
				Disabled: !inWorkspace,
				Do:       func() { w.revealPath(file) },
			},
			menuEntry{
				Icon:  icons.FolderOpen,
				Label: w.revealLabel(),
				Do:    func() { mygo.Shell.ShowItemInFolder(file) },
			},
			menuEntry{
				Icon:  icons.Copy,
				Label: locales.ActionCopyPath(),
				Do:    func() { w.services.WriteClipboard(file) },
			},
			menuEntry{
				Icon:  icons.Copy,
				Label: locales.ActionCopyRelativePath(),
				Do:    func() { w.services.WriteClipboard(w.relPath(file)) },
			},
		)
	}

	if ref, ok := aiEditorRef(t); ok {
		entries = append(entries, menuEntry{Sep: true}, w.aiRefsMenuEntry([]agents.Ref{ref}))
	}

	entries = append(entries, menuEntry{Sep: true})
	if hist, ok := w.gitHistoryEntry(t); ok {
		entries = append(entries, hist)
	}
	return append(entries, w.editorGitMenu(t))
}

func editorHasNonEmptySelection(st *editor.State) bool {
	for _, s := range st.Selections() {
		if s.Anchor != s.Head {
			return true
		}
	}
	return false
}

func (w *Workbench) editorModFlag() keymap.Mods {
	if w.goos == "darwin" {
		return keymap.Meta
	}
	return keymap.Ctrl
}

func (w *Workbench) editorShortcut(mods keymap.Mods, code string) string {
	return keymap.Format(keymap.Chord{{Mods: mods, Code: code}}, w.goos)
}

// Editor context menu localized label accessors.
func editorMenuCut() string                    { return locales.EditorMenuCut() }
func editorMenuCopy() string                   { return locales.EditorMenuCopy() }
func editorMenuPaste() string                  { return locales.EditorMenuPaste() }
func editorMenuSelectAll() string              { return locales.EditorMenuSelectAll() }
func editorMenuToggleComment() string          { return locales.EditorMenuToggleComment() }
func editorMenuSelection() string              { return locales.EditorMenuSelection() }
func editorMenuSelectNextOccurrence() string   { return locales.EditorMenuSelectNextOccurrence() }
func editorMenuSelectAllOccurrences() string   { return locales.EditorMenuSelectAllOccurrences() }
func editorMenuExpandSelection() string        { return locales.EditorMenuExpandSelection() }
func editorMenuSplitIntoLines() string         { return locales.EditorMenuSplitIntoLines() }
func editorMenuTransform() string              { return locales.EditorMenuTransform() }
func editorMenuUppercase() string              { return locales.EditorMenuUppercase() }
func editorMenuLowercase() string              { return locales.EditorMenuLowercase() }
func editorMenuTitleCase() string              { return locales.EditorMenuTitleCase() }
func editorMenuSnakeCase() string              { return locales.EditorMenuSnakeCase() }
func editorMenuKebabCase() string              { return locales.EditorMenuKebabCase() }
func editorMenuCamelCase() string              { return locales.EditorMenuCamelCase() }
func editorMenuPascalCase() string             { return locales.EditorMenuPascalCase() }
func editorMenuSortLines() string              { return locales.EditorMenuSortLines() }
func editorMenuReverseLines() string           { return locales.EditorMenuReverseLines() }
func editorMenuUniqueLines() string            { return locales.EditorMenuUniqueLines() }
func editorMenuJoinLines() string              { return locales.EditorMenuJoinLines() }
func editorMenuTrimTrailingWhitespace() string { return locales.EditorMenuTrimTrailingWhitespace() }
func editorMenuFolding() string                { return locales.EditorMenuFolding() }
func editorMenuFold() string                   { return locales.EditorMenuFold() }
func editorMenuUnfold() string                 { return locales.EditorMenuUnfold() }
func editorMenuFoldAll() string                { return locales.EditorMenuFoldAll() }
func editorMenuUnfoldAll() string              { return locales.EditorMenuUnfoldAll() }
func editorMenuSplitRight() string             { return locales.ActionSplitRight() }
