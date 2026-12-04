package workspace

import (
	"fmt"
	"path"
	"path/filepath"
	"strings"
)

type excludeGlob struct {
	parts   []string
	dirOnly bool
}

func compileExcludes(patterns []string) ([]excludeGlob, error) {
	var globs []excludeGlob
	for _, pattern := range patterns {
		for _, alternative := range expandBraces(pattern) {
			parts := strings.Split(strings.Trim(alternative, "/"), "/")
			// Like search globs, a pattern without a slash matches a name at any depth.
			if !strings.Contains(strings.TrimSuffix(alternative, "/"), "/") {
				parts = append([]string{"**"}, parts...)
			}
			for _, part := range parts {
				if _, err := path.Match(part, ""); err != nil {
					return nil, fmt.Errorf("exclude pattern %q: %w", pattern, err)
				}
			}
			globs = append(globs, excludeGlob{parts: parts, dirOnly: strings.HasSuffix(alternative, "/")})
		}
	}
	return globs, nil
}

func expandBraces(pattern string) []string {
	for start := strings.IndexByte(pattern, '{'); start >= 0; {
		offset := strings.IndexByte(pattern[start+1:], '}')
		if offset < 0 {
			break
		}
		end := start + 1 + offset
		choices := strings.Split(pattern[start+1:end], ",")
		if len(choices) > 1 {
			var expanded []string
			for _, choice := range choices {
				expanded = append(expanded, expandBraces(pattern[:start]+choice+pattern[end+1:])...)
			}
			return expanded
		}
		next := strings.IndexByte(pattern[end+1:], '{')
		if next < 0 {
			break
		}
		start = end + 1 + next
	}
	return []string{pattern}
}

func excludedByGlobs(globs []excludeGlob, rel string, isDir bool) bool {
	if rel == "." || rel == "" || len(globs) == 0 {
		return false
	}
	parts := strings.Split(rel, "/")
	for _, glob := range globs {
		if glob.matchesPrefix(parts, isDir) {
			return true
		}
	}
	return false
}

func (w *localBackend) excluded(rel string, isDir bool) bool {
	return excludedByGlobs(w.globs, rel, isDir)
}

func (w *localBackend) excludedInput(input string, isDir bool) bool {
	abs, err := w.absolute(input)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(w.root, abs)
	return err == nil && filepath.IsLocal(rel) && w.excluded(filepath.ToSlash(rel), isDir)
}

func (w *localBackend) excludedChild(entry, target, name string, isDir bool) bool {
	return w.excluded(filepath.ToSlash(filepath.Join(entry, name)), isDir) ||
		(entry != target && w.excluded(filepath.ToSlash(filepath.Join(target, name)), isDir))
}

// A match on any directory prefix excludes all its descendants.
func (g excludeGlob) matchesPrefix(parts []string, isDir bool) bool {
	reachable := make([]bool, len(parts)+1)
	reachable[0] = true
	for _, pattern := range g.parts {
		if pattern == "**" {
			for i := 1; i < len(reachable); i++ {
				reachable[i] = reachable[i] || reachable[i-1]
			}
			continue
		}
		for i := len(parts); i > 0; i-- {
			matches, _ := path.Match(pattern, parts[i-1])
			reachable[i] = reachable[i-1] && matches
		}
		reachable[0] = false
	}
	last := len(parts)
	if g.dirOnly && !isDir {
		last--
	}
	for i := 1; i <= last; i++ {
		if reachable[i] {
			return true
		}
	}
	return false
}
