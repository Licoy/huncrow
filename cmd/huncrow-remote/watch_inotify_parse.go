package main

import (
	"bytes"
	"encoding/binary"
	"path"

	"github.com/Licoy/huncrow/internal/workspace"
)

// Standard Linux inotify mask bits (redefined here so parsing and event pairing
// logic can be unit-tested on any host OS).
const (
	inotifyEventHeaderSize = 16

	inModify     uint32 = 0x00000002
	inAttrib     uint32 = 0x00000004
	inCloseWrite uint32 = 0x00000008
	inMovedFrom  uint32 = 0x00000040
	inMovedTo    uint32 = 0x00000080
	inCreate     uint32 = 0x00000100
	inDelete     uint32 = 0x00000200
	inDeleteSelf uint32 = 0x00000400
	inMoveSelf   uint32 = 0x00000800
	inQOverflow  uint32 = 0x00004000
	inIgnored    uint32 = 0x00008000
	inIsDir      uint32 = 0x40000000
)

type inotifyRawEvent struct {
	Wd     int32
	Mask   uint32
	Cookie uint32
	Name   string
}

// parseInotifyBuffer decodes raw bytes read from a Linux inotify descriptor.
func parseInotifyBuffer(buf []byte, order binary.ByteOrder) []inotifyRawEvent {
	var events []inotifyRawEvent
	for offset := 0; offset+inotifyEventHeaderSize <= len(buf); {
		wd := int32(order.Uint32(buf[offset : offset+4]))
		mask := order.Uint32(buf[offset+4 : offset+8])
		cookie := order.Uint32(buf[offset+8 : offset+12])
		nameLen := int(order.Uint32(buf[offset+12 : offset+16]))
		offset += inotifyEventHeaderSize
		if nameLen < 0 || offset+nameLen > len(buf) {
			break
		}
		var name string
		if nameLen > 0 {
			rawName := buf[offset : offset+nameLen]
			if nul := bytes.IndexByte(rawName, 0); nul >= 0 {
				rawName = rawName[:nul]
			}
			name = string(rawName)
		}
		offset += nameLen
		events = append(events, inotifyRawEvent{
			Wd:     wd,
			Mask:   mask,
			Cookie: cookie,
			Name:   name,
		})
	}
	return events
}

type movedFromEntry struct {
	rel   string
	isDir bool
	used  bool
}

// translateInotifyDetailed converts raw inotify events into detailed
// workspace.WatchEvents (preserving Created/Renamed/Removed for directory watch
// synchronization), pairing IN_MOVED_FROM / IN_MOVED_TO by cookie.
func translateInotifyDetailed(
	raw []inotifyRawEvent,
	dirForWD func(wd int32) (string, bool),
	ignore func(rel string, isDir bool) bool,
	hintsOnly bool,
) []workspace.WatchEvent {
	movedFrom := make(map[uint32]*movedFromEntry)
	for _, ev := range raw {
		if ev.Mask&inMovedFrom != 0 && ev.Cookie != 0 {
			dirRel, ok := dirForWD(ev.Wd)
			if !ok {
				continue
			}
			rel := joinWatchRel(dirRel, ev.Name)
			movedFrom[ev.Cookie] = &movedFromEntry{rel: rel, isDir: ev.Mask&inIsDir != 0}
		}
	}

	var out []workspace.WatchEvent
	emit := func(we workspace.WatchEvent) {
		if ignore != nil && we.Path != "." && we.Op != workspace.Renamed {
			// When HintsOnly is set, workspace.WatchOptions guarantees Ignore is
			// only called for directories.
			if !hintsOnly || we.IsDir {
				if ignore(we.Path, we.IsDir) {
					return
				}
			}
		}
		out = append(out, we)
	}

	for _, ev := range raw {
		if ev.Mask&inQOverflow != 0 {
			out = append(out, workspace.WatchEvent{Op: workspace.Hint, Path: ".", IsDir: true})
			continue
		}
		if ev.Mask&inIgnored != 0 {
			continue
		}
		dirRel, ok := dirForWD(ev.Wd)
		if !ok {
			continue
		}
		isDir := ev.Mask&inIsDir != 0

		if ev.Mask&(inDeleteSelf|inMoveSelf) != 0 {
			if dirRel == "." {
				emit(workspace.WatchEvent{Op: workspace.Removed, Path: ".", IsDir: true})
			}
			continue
		}

		rel := joinWatchRel(dirRel, ev.Name)
		switch {
		case ev.Mask&inMovedTo != 0:
			if ev.Cookie != 0 {
				if from, matched := movedFrom[ev.Cookie]; matched && !from.used {
					from.used = true
					emit(workspace.WatchEvent{
						Op:      workspace.Renamed,
						Path:    rel,
						OldPath: from.rel,
						IsDir:   isDir || from.isDir,
					})
					continue
				}
			}
			emit(workspace.WatchEvent{Op: workspace.Created, Path: rel, IsDir: isDir})

		case ev.Mask&inMovedFrom != 0:
			if ev.Cookie != 0 {
				// Deferred until after loop so paired moves do not emit duplicate Removed.
				continue
			}
			emit(workspace.WatchEvent{Op: workspace.Removed, Path: rel, IsDir: isDir})

		case ev.Mask&inCreate != 0:
			emit(workspace.WatchEvent{Op: workspace.Created, Path: rel, IsDir: isDir})

		case ev.Mask&inDelete != 0:
			emit(workspace.WatchEvent{Op: workspace.Removed, Path: rel, IsDir: isDir})

		case ev.Mask&(inModify|inCloseWrite|inAttrib) != 0:
			emit(workspace.WatchEvent{Op: workspace.Modified, Path: rel, IsDir: isDir})
		}
	}

	// Emit Removed for any unpaired IN_MOVED_FROM (file moved outside watched tree).
	for _, ev := range raw {
		if ev.Mask&inMovedFrom != 0 && ev.Cookie != 0 {
			if from, ok := movedFrom[ev.Cookie]; ok && !from.used {
				from.used = true
				emit(workspace.WatchEvent{Op: workspace.Removed, Path: from.rel, IsDir: from.isDir})
			}
		}
	}

	return out
}

// collapseWatchEventsToHints collapses detailed watch events into deduplicated
// directory Hint events for HintsOnly subscriptions while preserving Removed ".".
func collapseWatchEventsToHints(events []workspace.WatchEvent, ignore func(rel string, isDir bool) bool) []workspace.WatchEvent {
	var out []workspace.WatchEvent
	seen := make(map[string]struct{}, len(events))
	addHint := func(dir string) {
		if dir == "" {
			dir = "."
		}
		if ignore != nil && dir != "." && ignore(dir, true) {
			return
		}
		if _, dup := seen[dir]; dup {
			return
		}
		seen[dir] = struct{}{}
		out = append(out, workspace.WatchEvent{Op: workspace.Hint, Path: dir, IsDir: true})
	}
	for _, we := range events {
		if we.Op == workspace.Removed && we.Path == "." {
			out = append(out, we)
			continue
		}
		if we.Op == workspace.Renamed && we.OldPath != "" {
			oldDir := path.Dir(we.OldPath)
			if oldDir == "" {
				oldDir = "."
			}
			addHint(oldDir)
		}
		dir := we.Path
		if !we.IsDir {
			dir = path.Dir(we.Path)
		}
		addHint(dir)
	}
	return out
}

// translateInotifyEvents converts raw inotify events into workspace.WatchEvents,
// pairing IN_MOVED_FROM / IN_MOVED_TO by cookie and honoring ignore / hintsOnly.
func translateInotifyEvents(
	raw []inotifyRawEvent,
	dirForWD func(wd int32) (string, bool),
	opts workspace.WatchOptions,
) []workspace.WatchEvent {
	detailed := translateInotifyDetailed(raw, dirForWD, opts.Ignore, opts.HintsOnly)
	if !opts.HintsOnly {
		return detailed
	}
	return collapseWatchEventsToHints(detailed, opts.Ignore)
}

func joinWatchRel(dirRel, name string) string {
	if name == "" {
		if dirRel == "" {
			return "."
		}
		return dirRel
	}
	if dirRel == "" || dirRel == "." {
		return name
	}
	return path.Join(dirRel, name)
}
