package app

import (
	"fmt"
	"slices"
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/Licoy/huncrow/internal/session"
	"github.com/Licoy/huncrow/internal/theme"
	"github.com/Licoy/huncrow/locales"
)

func newMenuTestWorkbench(goos string) *Workbench {
	w := New(Options{})
	w.goos = goos
	w.rebuildKeymap()
	return w
}

func findMenuEntry(entries []menuEntry, label string) (menuEntry, bool) {
	for _, e := range entries {
		if e.Label == label {
			return e, true
		}
	}
	return menuEntry{}, false
}

func findNativeItem(items []*mygo.MenuItem, label string) *mygo.MenuItem {
	for _, it := range items {
		if it.Label == label {
			return it
		}
	}
	return nil
}

func findNativeItemByRole(items []*mygo.MenuItem, role mygo.MenuRole) *mygo.MenuItem {
	for _, it := range items {
		if it.Role == role {
			return it
		}
	}
	return nil
}

func TestMenuStructureSectionsAndActions(t *testing.T) {
	w := newMenuTestWorkbench("windows")
	sections := w.titleBarMenuSections()

	wantLabels := []string{
		locales.MenuFile(),
		menuLabelEdit(),
		locales.EditorMenuSelection(),
		locales.MenuView(),
		menuLabelGo(),
		locales.PanelTerminal(),
		menuLabelHelp(),
	}
	if len(sections) != len(wantLabels) {
		t.Fatalf("section count = %d; want %d", len(sections), len(wantLabels))
	}
	for i, want := range wantLabels {
		if sections[i].label != want {
			t.Errorf("section[%d].label = %q; want %q", i, sections[i].label, want)
		}
		entries := sections[i].build()
		if len(entries) == 0 {
			t.Errorf("section %q has no entries", want)
		}
		for j, e := range entries {
			if !e.Sep && !e.Header && e.Label == "" {
				t.Errorf("section %q entry[%d] has empty label", want, j)
			}
			if e.Sep && (j == 0 || j == len(entries)-1 || entries[j-1].Sep) {
				t.Errorf("section %q has invalid separator at index %d", want, j)
			}
			if !e.Sep && !e.Header && len(e.Sub) == 0 && e.Do == nil {
				t.Errorf("section %q entry %q has neither Do nor Sub", want, e.Label)
			}
		}
	}

	// File menu dynamic disabled states.
	fileEntries := w.appFileMenuEntries(true)
	if e, ok := findMenuEntry(fileEntries, locales.ActionCloseAllTabs()); !ok || !e.Disabled {
		t.Fatalf("Close All should be disabled with no tabs: ok=%v disabled=%v", ok, e.Disabled)
	}
	if e, ok := findMenuEntry(fileEntries, locales.ActionCloseFolder()); !ok || !e.Disabled {
		t.Fatalf("Close Folder should be disabled when ws==nil: ok=%v disabled=%v", ok, e.Disabled)
	}
	if e, ok := findMenuEntry(fileEntries, locales.MenuOpenRecent()); !ok || len(e.Sub) == 0 {
		t.Fatalf("Open Recent should have submenu in inline mode: ok=%v subLen=%d", ok, len(e.Sub))
	}
	if e, ok := findMenuEntry(fileEntries, locales.ActionProjectOpenRecent()); !ok {
		t.Fatal("File menu missing Open Recent Project…")
	} else {
		if want := w.shortcut(actionProjectOpenRecent).Text; e.Shortcut != want || want == "" {
			t.Fatalf("Open Recent Project… shortcut = %q; want non-empty %q", e.Shortcut, want)
		}
		e.Do()
		if !w.omni.open || w.omni.picker != pickProject {
			t.Fatalf("Open Recent Project… Do: open=%v picker=%v; want true, pickProject", w.omni.open, w.omni.picker)
		}
		w.closeOmni()
	}
	if e, ok := findMenuEntry(w.appFileMenuEntries(false), locales.ActionProjectOpenRecent()); !ok || e.Do == nil {
		t.Fatalf("File menu (hamburger mode) missing Open Recent Project…: ok=%v", ok)
	}

	// Go menu Back/Forward disabled state follows nav history.
	goEntries := w.appGoMenuEntries()
	if e, ok := findMenuEntry(goEntries, locales.ActionNavBack()); !ok || !e.Disabled {
		t.Fatalf("Go Back should be disabled when !CanBack(): ok=%v disabled=%v", ok, e.Disabled)
	}
	if e, ok := findMenuEntry(goEntries, locales.ActionNavForward()); !ok || !e.Disabled {
		t.Fatalf("Go Forward should be disabled when !CanForward(): ok=%v disabled=%v", ok, e.Disabled)
	}
	w.nav.Visit(navEntry{Path: "/tmp/a.go", Line: 1, Col: 1})
	goEntries = w.appGoMenuEntries()
	if e, ok := findMenuEntry(goEntries, locales.ActionNavBack()); !ok || e.Disabled {
		t.Fatalf("Go Back should be enabled after nav.Visit: ok=%v disabled=%v", ok, e.Disabled)
	}

	// Terminal menu Clear Terminal disabled with no active session.
	termEntries := w.appTerminalMenuEntries()
	if e, ok := findMenuEntry(termEntries, menuActionClearTerminal()); !ok || !e.Disabled {
		t.Fatalf("Clear Terminal should be disabled with no active session: ok=%v disabled=%v", ok, e.Disabled)
	}

	// View menu checkmarks and toggles.
	viewEntries := w.appViewMenuEntries()
	if e, ok := findMenuEntry(viewEntries, locales.ActionPanelLeft()); !ok || !e.Checked {
		t.Fatalf("Toggle Left Panel should be checked initially: ok=%v checked=%v", ok, e.Checked)
	}
	if e, ok := findMenuEntry(viewEntries, locales.SettingEditorWordWrap()); !ok || e.Checked {
		t.Fatalf("Word Wrap should be unchecked initially: ok=%v checked=%v", ok, e.Checked)
	} else {
		e.Do()
	}
	if !w.wrap || !w.set.EditorWordWrap {
		t.Fatalf("Word Wrap toggle failed: wrap=%v set.EditorWordWrap=%v", w.wrap, w.set.EditorWordWrap)
	}
	if e, ok := findMenuEntry(w.appViewMenuEntries(), locales.SettingWorkbenchTabsWrap()); !ok || e.Checked {
		t.Fatalf("Wrap Tabs should be unchecked initially: ok=%v checked=%v", ok, e.Checked)
	} else {
		e.Do()
	}
	if !w.set.WorkbenchTabsWrap {
		t.Fatal("Wrap Tabs toggle should set w.set.WorkbenchTabsWrap = true")
	}

	// View > Problems and View > Output open bottom panel on the requested section.
	if e, ok := findMenuEntry(viewEntries, locales.PanelProblems()); !ok {
		t.Fatal("expected Problems item in View menu")
	} else {
		e.Do()
	}
	if !w.bottomOpen || w.section != sectionProblems {
		t.Fatalf("Problems menu item: bottomOpen=%v section=%d; want true, %d", w.bottomOpen, w.section, sectionProblems)
	}
	if e, ok := findMenuEntry(viewEntries, locales.PanelOutput()); !ok {
		t.Fatal("expected Output item in View menu")
	} else {
		e.Do()
	}
	if !w.bottomOpen || w.section != sectionOutput {
		t.Fatalf("Output menu item: bottomOpen=%v section=%d; want true, %d", w.bottomOpen, w.section, sectionOutput)
	}

	// Help > Keyboard Shortcuts opens Settings page on catKeys.
	if e, ok := findMenuEntry(w.appHelpMenuEntries(), locales.SettingsCatKeys()); !ok {
		t.Fatal("expected Keyboard Shortcuts item in Help menu")
	} else {
		e.Do()
	}
	if w.page.cat != catKeys || w.activeTab() == nil || w.activeTab().kind != kindSettings {
		t.Fatalf("Keyboard Shortcuts menu item: cat=%v activeTab=%v", w.page.cat, w.activeTab())
	}
}

func TestMenuDarwinNativeAppMenu(t *testing.T) {
	w := newMenuTestWorkbench("darwin")
	menu := w.buildAppMenu()
	if menu == nil {
		t.Fatal("buildAppMenu returned nil")
	}
	top := menu.Items()
	if len(top) != 9 {
		t.Fatalf("top-level macOS menus = %d; want 9 (App, File, Edit, Selection, View, Go, Terminal, Window, Help)", len(top))
	}

	if top[0].Role != mygo.RoleAppMenu {
		t.Errorf("top[0].Role = %q; want RoleAppMenu", top[0].Role)
	}
	if findNativeItemByRole(top[0].Submenu, mygo.RoleAbout) == nil {
		t.Error("App menu missing RoleAbout")
	}
	if findNativeItem(top[0].Submenu, menuActionSettingsEllipsis()) == nil {
		t.Error("App menu missing Settings…")
	}
	if findNativeItem(top[0].Submenu, menuActionCheckUpdates()) == nil {
		t.Error("App menu missing Check for Updates…")
	}
	if findNativeItemByRole(top[0].Submenu, mygo.RoleQuit) == nil {
		t.Error("App menu missing RoleQuit")
	}

	wantMiddle := []string{
		locales.MenuFile(),
		menuLabelEdit(),
		locales.EditorMenuSelection(),
		locales.MenuView(),
		menuLabelGo(),
		locales.PanelTerminal(),
	}
	for i, want := range wantMiddle {
		if got := top[i+1].Label; got != want {
			t.Errorf("top[%d].Label = %q; want %q", i+1, got, want)
		}
		if len(top[i+1].Submenu) == 0 {
			t.Errorf("top[%d] (%q) has empty submenu", i+1, want)
		}
	}
	if top[7].Role != mygo.RoleWindowMenu {
		t.Errorf("top[7].Role = %q; want RoleWindowMenu", top[7].Role)
	}
	if top[8].Role != mygo.RoleHelp || len(top[8].Submenu) == 0 {
		t.Errorf("top[8] = role %q submenuLen=%d; want RoleHelp with items", top[8].Role, len(top[8].Submenu))
	}

	// Verify Edit menu uses native responder roles + Find/Replace/Toggle Comment.
	editSub := top[2].Submenu
	for _, r := range []mygo.MenuRole{mygo.RoleUndo, mygo.RoleRedo, mygo.RoleCut, mygo.RoleCopy, mygo.RolePaste} {
		if findNativeItemByRole(editSub, r) == nil {
			t.Errorf("Edit menu missing role %q", r)
		}
	}
	if findNativeItem(editSub, locales.ActionEditorFind()) == nil {
		t.Error("Edit menu missing Find")
	}
	if findNativeItem(editSub, locales.EditorMenuToggleComment()) == nil {
		t.Error("Edit menu missing Toggle Comment")
	}

	// Verify View menu checkboxes and Full Screen role.
	viewSub := top[4].Submenu
	if findNativeItemByRole(viewSub, mygo.RoleToggleFullScreen) == nil {
		t.Error("View menu missing RoleToggleFullScreen")
	}
	wrapItem := findNativeItem(viewSub, locales.SettingEditorWordWrap())
	if wrapItem == nil || wrapItem.Type != mygo.MenuItemCheckbox || wrapItem.Checked {
		t.Fatalf("Word Wrap native item = %+v; want unchecked checkbox", wrapItem)
	}
	wrapItem.Click(wrapItem, nil)
	if !w.wrap || !w.set.EditorWordWrap {
		t.Fatalf("clicking native Word Wrap failed: wrap=%v set=%v", w.wrap, w.set.EditorWordWrap)
	}

	leftItem := findNativeItem(viewSub, locales.ActionPanelLeft())
	if leftItem == nil || leftItem.Type != mygo.MenuItemCheckbox || !leftItem.Checked {
		t.Fatalf("Toggle Left Panel native item = %+v; want checked checkbox", leftItem)
	}
	leftItem.Click(leftItem, nil)
	if w.leftOpen {
		t.Fatal("clicking native Toggle Left Panel should close left panel")
	}

	// Non-PassToApp Ctrl shortcuts (like Ctrl+G for Go to Line) must not hijack
	// terminal input via global macOS NSMenu accelerators.
	goSub := top[5].Submenu
	lineItem := findNativeItem(goSub, locales.StatusTooltipCursor())
	if lineItem == nil {
		t.Fatal("Go menu missing Go to Line/Column")
	}
	if lineItem.Accelerator != "" {
		t.Errorf("Go to Line/Column native accelerator = %q; want empty so terminal keeps Ctrl+G", lineItem.Accelerator)
	}
	fileItem := findNativeItem(goSub, locales.ActionOmnibarFiles())
	if fileItem == nil || fileItem.Accelerator != "Cmd+P" {
		t.Errorf("Go to File native accelerator = %q; want Cmd+P", fileItem.Accelerator)
	}

	// File menu has both Open Recent submenu and Open Recent Project… with Ctrl+R left off NSMenu.
	fileSub := top[1].Submenu
	if findNativeItem(fileSub, locales.MenuOpenRecent()) == nil {
		t.Error("File menu missing Open Recent submenu")
	}
	recentProjItem := findNativeItem(fileSub, locales.ActionProjectOpenRecent())
	if recentProjItem == nil {
		t.Fatal("File menu missing Open Recent Project…")
	}
	if recentProjItem.Accelerator != "" {
		t.Errorf("Open Recent Project… native accelerator = %q; want empty so terminal keeps Ctrl+R", recentProjItem.Accelerator)
	}
	recentProjItem.Click(recentProjItem, nil)
	if !w.omni.open || w.omni.picker != pickProject {
		t.Fatalf("clicking native Open Recent Project…: open=%v picker=%v; want true, pickProject", w.omni.open, w.omni.picker)
	}
}

func clickMenuItem(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	clickMenuItemRole(t, tt, ui.RoleMenuItem, label)
}

func clickMenuItemRole(t *testing.T, tt *ui.Tester, role ui.Role, label string) {
	t.Helper()
	info, ok := tt.AccessByRole(role, label)
	if !ok {
		t.Fatalf("no menu item with role %v and label %q (texts=%v)", role, label, tt.Texts())
	}
	if panel, ok := menuPanelContainingItem(tt, info.Bounds); ok {
		inset := theme.Space4 + theme.Hairline
		for range 24 {
			if info.Bounds.Y >= panel.Y+inset && info.Bounds.Y+info.Bounds.H <= panel.Y+panel.H-inset {
				break
			}
			var dy float32 = 120
			if info.Bounds.Y < panel.Y+inset {
				dy = -120
			}
			tt.Scroll(panel.X+panel.W/2, panel.Y+panel.H/2, 0, dy)
			info, ok = tt.AccessByRole(role, label)
			if !ok {
				t.Fatalf("menu item %q disappeared while scrolling menu panel", label)
			}
			if nextPanel, hasPanel := menuPanelContainingItem(tt, info.Bounds); hasPanel {
				panel = nextPanel
			}
		}
		if info.Bounds.Y < panel.Y || info.Bounds.Y+info.Bounds.H > panel.Y+panel.H {
			t.Fatalf("menu item %q (%+v) remained outside scrollable menu panel %+v", label, info.Bounds, panel)
		}
	}
	tt.ClickAt(info.Bounds.X+info.Bounds.W/2, info.Bounds.Y+info.Bounds.H/2)
}

func menuPanelContainingItem(tt *ui.Tester, item ui.Rect) (ui.Rect, bool) {
	cx := item.X + item.W/2
	for _, panel := range findMenuBounds(tt) {
		if cx >= panel.X && cx <= panel.X+panel.W {
			return panel, true
		}
	}
	return ui.Rect{}, false
}

func TestTitleBarMenuWindowsAndLinux(t *testing.T) {
	for _, goos := range []string{"windows", "linux"} {
		t.Run(goos+"_wide_inline_menu", func(t *testing.T) {
			w := newMenuTestWorkbench(goos)
			tt := ui.NewTester(w.View, 1280, 720)
			tt.SetTitleBar(ui.TitleBar{Height: theme.TitleBarHeight, Right: 138})
			tt.Frame()

			// All top-level inline menu triggers should be present on wide windows.
			for _, label := range []string{
				locales.MenuFile(),
				menuLabelEdit(),
				locales.EditorMenuSelection(),
				locales.MenuView(),
				menuLabelGo(),
				locales.PanelTerminal(),
				menuLabelHelp(),
			} {
				if _, ok := tt.AccessByRole(ui.RoleMenuButton, label); !ok {
					t.Fatalf("%s wide titlebar missing menu button %q (texts=%v)", goos, label, tt.Texts())
				}
			}

			// Click View -> Toggle Word Wrap.
			if err := tt.Click(locales.MenuView()); err != nil {
				t.Fatalf("Click(View): %v", err)
			}
			clickMenuItem(t, tt, locales.SettingEditorWordWrap())
			if !w.wrap || !w.set.EditorWordWrap {
				t.Fatalf("View > Word Wrap did not toggle wrap: wrap=%v set=%v", w.wrap, w.set.EditorWordWrap)
			}

			// Click View -> Toggle Left Panel.
			if err := tt.Click(locales.MenuView()); err != nil {
				t.Fatalf("Click(View) #2: %v", err)
			}
			clickMenuItemRole(t, tt, ui.RoleMenuItemCheckBox, locales.ActionPanelLeft())
			if w.leftOpen {
				t.Fatal("View > Toggle Left Panel should close left panel")
			}

			// Click View -> Color Theme… opens omnibar theme picker.
			if err := tt.Click(locales.MenuView()); err != nil {
				t.Fatalf("Click(View) #3: %v", err)
			}
			clickMenuItem(t, tt, locales.CommandPickTheme())
			if !w.omni.open || w.omni.picker != pickTheme {
				t.Fatalf("View > Color Theme…: omni.open=%v picker=%v; want true, pickTheme", w.omni.open, w.omni.picker)
			}
			w.closeOmni()
			tt.Frame()

			// Hover-scrubbing across open inline menu buttons switches menus smoothly
			// in both forward (File -> Help) and backward (Help -> File) directions
			// without double-binding panelHandle.
			if err := tt.Click(locales.MenuFile()); err != nil {
				t.Fatalf("Click(File): %v", err)
			}
			helpBtn, ok := tt.AccessByRole(ui.RoleMenuButton, menuLabelHelp())
			if !ok {
				t.Fatal("missing Help menu button")
			}
			tt.Move(helpBtn.Bounds.X+helpBtn.Bounds.W/2, helpBtn.Bounds.Y+helpBtn.Bounds.H/2)
			tt.Frame()
			if _, ok := tt.AccessByRole(ui.RoleMenuItem, menuActionGitHubRepo()); !ok {
				t.Fatalf("hovering Help while File menu is open should open Help menu, texts=%v", tt.Texts())
			}

			fileBtn, ok := tt.AccessByRole(ui.RoleMenuButton, locales.MenuFile())
			if !ok {
				t.Fatal("missing File menu button")
			}
			tt.Move(fileBtn.Bounds.X+fileBtn.Bounds.W/2, fileBtn.Bounds.Y+fileBtn.Bounds.H/2)
			tt.Frame()
			if _, ok := tt.AccessByRole(ui.RoleMenuItem, locales.ActionOpenFolderEllipsis()); !ok {
				t.Fatalf("hovering File while Help is open should switch back to File menu, texts=%v", tt.Texts())
			}

			// Clicking the open menu button toggles the menu bar closed.
			if err := tt.Click(locales.MenuFile()); err != nil {
				t.Fatalf("Click(File) to close: %v", err)
			}
			if w.menu.id != "" {
				t.Fatalf("expected menu to close on toggle click, got menu.id=%q", w.menu.id)
			}
		})

		t.Run(goos+"_narrow_hamburger_menu", func(t *testing.T) {
			w := newMenuTestWorkbench(goos)
			tt := ui.NewTester(w.View, 900, 640)
			tt.SetTitleBar(ui.TitleBar{Height: theme.TitleBarHeight, Right: 138})
			tt.Frame()

			// On narrow windows the inline text buttons collapse into the hamburger IconButton.
			if _, ok := tt.Find(menuBarLabel()); !ok {
				t.Fatalf("%s narrow titlebar missing hamburger button %q", goos, menuBarLabel())
			}
			if _, ok := tt.Find(menuLabelHelp()); ok {
				t.Fatalf("%s narrow titlebar should not render inline %q button", goos, menuLabelHelp())
			}

			// Clicking the hamburger button opens the cascading top-level sections menu.
			if err := tt.Click(menuBarLabel()); err != nil {
				t.Fatalf("Click(Application Menu): %v", err)
			}
			if !tt.HasText(locales.MenuView()) || !tt.HasText(menuLabelHelp()) {
				t.Fatalf("hamburger menu missing sections: texts=%v", tt.Texts())
			}

			// Hovering View opens its submenu; clicking Word Wrap toggles w.wrap.
			rView, ok := tt.Find(locales.MenuView())
			if !ok {
				t.Fatal("expected View entry in hamburger menu")
			}
			tt.Move(rView.X+rView.W/2, rView.Y+rView.H/2)
			if !tt.HasText(locales.SettingEditorWordWrap()) {
				t.Fatalf("hovering View in hamburger menu should open submenu, texts=%v", tt.Texts())
			}
			if err := tt.Click(locales.SettingEditorWordWrap()); err != nil {
				t.Fatalf("Click(Word Wrap) in hamburger submenu: %v", err)
			}
			if !w.wrap || !w.set.EditorWordWrap {
				t.Fatalf("hamburger View > Word Wrap did not toggle wrap")
			}
		})
	}

	// macOS uses the native application menu bar, so no custom title bar menu triggers render.
	t.Run("darwin_no_custom_titlebar_menu", func(t *testing.T) {
		w := newMenuTestWorkbench("darwin")
		tt := ui.NewTester(w.View, 1280, 720)
		tt.SetTitleBar(ui.TitleBar{Height: theme.TitleBarHeight, Left: 78})
		tt.Frame()

		if _, ok := tt.Find(menuBarLabel()); ok {
			t.Fatal("darwin titlebar should not show hamburger menu button")
		}
		if _, ok := tt.Find(menuLabelHelp()); ok {
			t.Fatal("darwin titlebar should not show inline menu bar buttons")
		}
	})
}

func TestTitleBarRightButtonsOrderAndActions(t *testing.T) {
	cases := []struct {
		name  string
		goos  string
		mode  theme.Mode
		bar   ui.TitleBar
		width int
	}{
		{"darwin_light", "darwin", theme.ModeLight, ui.TitleBar{Height: theme.TitleBarHeight, Left: 78}, 1280},
		{"darwin_dark", "darwin", theme.ModeDark, ui.TitleBar{Height: theme.TitleBarHeight, Left: 78}, 1280},
		{"windows_light", "windows", theme.ModeLight, ui.TitleBar{Height: theme.TitleBarHeight, Right: 138}, 1280},
		{"linux_dark", "linux", theme.ModeDark, ui.TitleBar{Height: theme.TitleBarHeight, Right: 110}, 960},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := newMenuTestWorkbench(tc.goos)
			updates := &fakeUpdates{}
			w.opts.Updates = updates
			w.mode = tc.mode
			tt := ui.NewTester(w.View, tc.width, 720)
			tt.SetTitleBar(tc.bar)
			tt.Frame()

			rOmni, okOmni := tt.Find(locales.OmnibarPlaceholder())
			rUpdate, okUpdate := tt.Find(menuActionCheckUpdates())
			rGitHub, okGitHub := tt.Find(menuActionGitHub())
			if !okOmni || !okUpdate || !okGitHub {
				t.Fatalf("missing titlebar controls: omni=%v update=%v github=%v", okOmni, okUpdate, okGitHub)
			}

			// Exact order: Omnibar -> Update button -> GitHub button -> window caption buttons (bar.Right).
			if rOmni.X+rOmni.W > rUpdate.X {
				t.Errorf("omnibar overlaps Update button: omniRight=%.1f updateX=%.1f", rOmni.X+rOmni.W, rUpdate.X)
			}
			if rUpdate.X+rUpdate.W > rGitHub.X {
				t.Errorf("Update button must appear to the left of GitHub button: updateRight=%.1f githubX=%.1f",
					rUpdate.X+rUpdate.W, rGitHub.X)
			}
			if rightLimit := float32(tc.width) - tc.bar.Right; rGitHub.X+rGitHub.W > rightLimit+0.5 {
				t.Errorf("GitHub button overlaps window controls: githubRight=%.1f limit=%.1f",
					rGitHub.X+rGitHub.W, rightLimit)
			}

			// A manual check opens the updater even in a development build.
			if err := tt.Click(menuActionCheckUpdates()); err != nil {
				t.Fatalf("Click(Update): %v", err)
			}
			if updates.checks != 1 {
				t.Fatalf("update checks = %d; want 1", updates.checks)
			}

			// Clicking GitHub opens the repository URL.
			if err := tt.Click(menuActionGitHub()); err != nil {
				t.Fatalf("Click(GitHub): %v", err)
			}
			if got := tt.OpenedURLs(); !slices.Contains(got, huncrowRepoURL) {
				t.Fatalf("OpenedURLs() = %v; want %q", got, huncrowRepoURL)
			}

			// Feedback sits right of GitHub, and its menu opens the issues
			// or the QQ group.
			rFeedback, ok := tt.Find(locales.TitleFeedback())
			if !ok {
				t.Fatal("missing feedback button")
			}
			if rGitHub.X+rGitHub.W > rFeedback.X {
				t.Errorf("GitHub button must appear to the left of feedback: githubRight=%.1f feedbackX=%.1f",
					rGitHub.X+rGitHub.W, rFeedback.X)
			}
			if rightLimit := float32(tc.width) - tc.bar.Right; rFeedback.X+rFeedback.W > rightLimit+0.5 {
				t.Errorf("feedback button overlaps window controls: right=%.1f limit=%.1f",
					rFeedback.X+rFeedback.W, rightLimit)
			}
			for _, item := range []struct{ label, url string }{
				{locales.TitleFeedbackGitHub(), huncrowIssuesURL},
				{locales.TitleFeedbackQQGroup(), huncrowQQGroupURL},
			} {
				if err := tt.Click(locales.TitleFeedback()); err != nil {
					t.Fatalf("Click(Feedback): %v", err)
				}
				if err := tt.Click(item.label); err != nil {
					t.Fatalf("Click(%s): %v", item.label, err)
				}
				if got := tt.OpenedURLs(); !slices.Contains(got, item.url) {
					t.Fatalf("OpenedURLs() = %v; want %q", got, item.url)
				}
			}
		})
	}
}

func TestDockRecentPaths(t *testing.T) {
	many := make([]session.RecentEntry, 0, dockRecentDocsMax+3)
	var wantMany []string
	many = append(many, session.RecentEntry{Path: "/missing-first", Missing: true})
	for i := range dockRecentDocsMax + 2 {
		p := fmt.Sprintf("/proj/%02d", i)
		many = append(many, session.RecentEntry{Path: p})
		if len(wantMany) < dockRecentDocsMax {
			wantMany = append(wantMany, p)
		}
	}

	cases := []struct {
		name    string
		entries []session.RecentEntry
		want    []string
	}{
		{name: "nil", entries: nil, want: nil},
		{
			name: "all_missing_or_empty",
			entries: []session.RecentEntry{
				{Path: "/a", Missing: true},
				{Path: ""},
			},
			want: nil,
		},
		{
			name: "skips_missing_preserves_order",
			entries: []session.RecentEntry{
				{Path: "/newest"},
				{Path: "/gone", Missing: true},
				{Path: "/older"},
				{Path: "/oldest"},
			},
			want: []string{"/newest", "/older", "/oldest"},
		},
		{
			name:    "caps_at_dock_recent_docs_max",
			entries: many,
			want:    wantMany,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := dockRecentPaths(tc.entries)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("dockRecentPaths() = %v; want %v", got, tc.want)
			}
		})
	}
}

func TestRecentDocsPlan(t *testing.T) {
	full := make([]string, dockRecentDocsMax)
	for i := range dockRecentDocsMax {
		full[i] = fmt.Sprintf("/proj/%02d", dockRecentDocsMax-1-i)
	}
	overflowDesired := append([]string{"/proj/new"}, full[:dockRecentDocsMax-1]...)

	cases := []struct {
		name        string
		current     []string
		desired     []string
		force       bool
		wantAdd     string
		wantRebuild bool
	}{
		{name: "equal_empty", current: nil, desired: nil},
		{name: "equal_non_empty", current: []string{"/b", "/a"}, desired: []string{"/b", "/a"}},
		{name: "new_folder_into_empty", current: nil, desired: []string{"/a"}, wantAdd: "/a"},
		{name: "new_folder_prepended", current: []string{"/a"}, desired: []string{"/b", "/a"}, wantAdd: "/b"},
		{name: "existing_moved_to_front", current: []string{"/c", "/b", "/a"}, desired: []string{"/a", "/c", "/b"}, wantAdd: "/a"},
		{name: "evicts_oldest_at_limit", current: full, desired: overflowDesired, wantAdd: "/proj/new"},
		{name: "remove_middle", current: []string{"/c", "/b", "/a"}, desired: []string{"/c", "/a"}, wantRebuild: true},
		{name: "remove_first", current: []string{"/b", "/a"}, desired: []string{"/a"}, wantRebuild: true},
		{name: "remove_last", current: []string{"/c", "/b", "/a"}, desired: []string{"/c", "/b"}, wantRebuild: true},
		{name: "multiple_changes", current: []string{"/a"}, desired: []string{"/c", "/b", "/a"}, wantRebuild: true},
		{name: "clear", current: []string{"/b", "/a"}, desired: nil, wantRebuild: true},
		{name: "force_when_equal", current: []string{"/b", "/a"}, desired: []string{"/b", "/a"}, force: true, wantRebuild: true},
		{name: "force_when_empty", current: nil, desired: nil, force: true, wantRebuild: true},
		{name: "force_when_incremental", current: []string{"/a"}, desired: []string{"/b", "/a"}, force: true, wantRebuild: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotAdd, gotRebuild := recentDocsPlan(tc.current, tc.desired, tc.force)
			if gotAdd != tc.wantAdd || gotRebuild != tc.wantRebuild {
				t.Fatalf("recentDocsPlan(%v, %v, %t) = (%q, %t); want (%q, %t)",
					tc.current, tc.desired, tc.force, gotAdd, gotRebuild, tc.wantAdd, tc.wantRebuild)
			}
		})
	}
}
