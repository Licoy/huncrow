package app

import (
	"slices"
	"strings"

	"github.com/Licoy/huncrow/internal/icons"
	"github.com/Licoy/huncrow/locales"
)

// projectPickerItems builds omnibar rows for w.recentFolders (and w.recentFiles)
// matching query, preferring matches in the name over matches in the path.
func (w *Workbench) projectPickerItems(query string) []omniItem {
	if len(w.recentFolders) == 0 && len(w.recentFiles) == 0 {
		return []omniItem{{title: locales.OmniNoRecentProjects(), icon: icons.Info, disabled: true}}
	}
	query = strings.TrimSpace(query)
	found := make([]scoredOmniItem, 0, len(w.recentFolders)+len(w.recentFiles))
	for i, entry := range w.recentFolders {
		title, _, displayPath, isWS := recentEntryDisplay(entry, w.opts.HomeDir)
		hl, score, ok := fuzzy(query, title)
		nameMatch := ok
		var dhl []int
		if !ok {
			if dp, ds, dok := fuzzy(query, displayPath); dok {
				dhl, score, ok = dp, ds, true
			}
		}
		if !ok {
			continue
		}
		if query == "" {
			score = -i
		}
		detail := displayPath
		if entry.Missing {
			missing := locales.RecentMissing()
			if displayPath == "" {
				detail = missing
			} else {
				prefix := missing + " · "
				detail = prefix + displayPath
				if len(dhl) > 0 {
					shifted := make([]int, len(dhl))
					for j, off := range dhl {
						shifted[j] = off + len(prefix)
					}
					dhl = shifted
				}
			}
		}
		current := !entry.Missing && w.ws != nil && sameFolder(w.ws.ID(), entry.Path)
		e := entry
		icon := icons.Project
		if isWS {
			icon = icons.Files
		}
		found = append(found, scoredOmniItem{
			it: omniItem{
				title:    title,
				hl:       hl,
				detail:   detail,
				dhl:      dhl,
				icon:     icon,
				on:       current,
				disabled: e.Missing,
				run: func(split bool) {
					if split {
						w.openRecentInNewWindow(e)
						return
					}
					w.openRecentProject(e, false)
				},
			},
			nameMatch: nameMatch,
			score:     score,
		})
	}
	found = append(found, w.matchedRecentFileItems(query, len(w.recentFolders))...)
	if len(found) == 0 {
		return []omniItem{{title: locales.OmniNoProjects(), icon: icons.Info, disabled: true}}
	}
	slices.SortStableFunc(found, func(a, b scoredOmniItem) int {
		if a.nameMatch != b.nameMatch {
			if a.nameMatch {
				return -1
			}
			return 1
		}
		return b.score - a.score
	})
	items := make([]omniItem, len(found))
	for i, f := range found {
		items[i] = f.it
	}
	return items
}
