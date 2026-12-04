package search

import (
	"strings"

	"github.com/Licoy/huncrow/internal/fsutil"
)

type overlayIndex struct {
	style      fsutil.PathStyle
	exact      map[string]string
	pathForKey map[string]string
}

func newOverlayIndex(overlay map[string]string, style fsutil.PathStyle) overlayIndex {
	if len(overlay) == 0 {
		return overlayIndex{style: style}
	}
	byKey := make(map[string]string, len(overlay))
	for path := range overlay {
		key := overlayPathKey(path, style)
		// When there is no exact match, use the first alias in lexical order.
		if preferred, ok := byKey[key]; !ok || path < preferred {
			byKey[key] = path
		}
	}
	return overlayIndex{style: style, exact: overlay, pathForKey: byKey}
}

func (o overlayIndex) text(path string) (string, bool) {
	if text, ok := o.exact[path]; ok {
		return text, true
	}
	if o.pathForKey == nil {
		return "", false
	}
	if original, ok := o.pathForKey[overlayPathKey(path, o.style)]; ok {
		return o.exact[original], true
	}
	return "", false
}

func overlayPathKey(path string, style fsutil.PathStyle) string {
	path = style.Clean(path)
	if !style.CaseSensitive() {
		return strings.Map(foldRune, path)
	}
	return path
}
