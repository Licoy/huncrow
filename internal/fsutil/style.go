package fsutil

import (
	"fmt"
	"path"
	"path/filepath"
	"runtime"
	"strings"
)

// PathStyle defines lexical path semantics for a workspace or file tree.
// The zero value behaves as LocalStyle(). PathStyle is an immutable value type
// and is safe for concurrent use.
type PathStyle struct {
	posix bool
}

// LocalStyle returns the PathStyle matching the local host operating system.
func LocalStyle() PathStyle {
	return PathStyle{posix: false}
}

// POSIXStyle returns a PathStyle using strict '/' separators and case-sensitive
// POSIX path semantics regardless of the local host OS.
func POSIXStyle() PathStyle {
	return PathStyle{posix: true}
}

// IsPOSIX reports whether s uses strict POSIX semantics rather than local host rules.
func (s PathStyle) IsPOSIX() bool {
	return s.posix
}

// Separator returns the primary path separator byte for s.
func (s PathStyle) Separator() byte {
	if s.posix {
		return '/'
	}
	return filepath.Separator
}

// CaseSensitive reports whether Equal compares path components case-sensitively.
func (s PathStyle) CaseSensitive() bool {
	if s.posix {
		return true
	}
	return runtime.GOOS != "darwin" && runtime.GOOS != "windows"
}

// Clean returns the shortest path name equivalent to p by purely lexical processing.
func (s PathStyle) Clean(p string) string {
	if s.posix {
		return path.Clean(p)
	}
	return filepath.Clean(p)
}

// Join joins any number of path elements into a single path.
func (s PathStyle) Join(elem ...string) string {
	if s.posix {
		return path.Join(elem...)
	}
	return filepath.Join(elem...)
}

// Dir returns all but the last element of p, typically the path's directory.
func (s PathStyle) Dir(p string) string {
	if s.posix {
		return path.Dir(p)
	}
	return filepath.Dir(p)
}

// Base returns the last element of p.
func (s PathStyle) Base(p string) string {
	if s.posix {
		return path.Base(p)
	}
	return filepath.Base(p)
}

// Ext returns the file name extension used by p.
func (s PathStyle) Ext(p string) string {
	if s.posix {
		return path.Ext(p)
	}
	return filepath.Ext(p)
}

// IsAbs reports whether p is an absolute path under s.
func (s PathStyle) IsAbs(p string) bool {
	if s.posix {
		return path.IsAbs(p)
	}
	return filepath.IsAbs(p)
}

// ToSlash returns the result of replacing each separator character in p with '/'.
// For POSIXStyle, backslashes are valid filename characters and are preserved.
func (s PathStyle) ToSlash(p string) string {
	if s.posix {
		return p
	}
	return filepath.ToSlash(p)
}

// FromSlash returns the result of replacing each '/' character in p with the
// separator of s. For POSIXStyle, p is returned unchanged.
func (s PathStyle) FromSlash(p string) string {
	if s.posix {
		return p
	}
	return filepath.FromSlash(p)
}

// Equal reports whether cleaned paths a and b refer to the same lexical path under s.
func (s PathStyle) Equal(a, b string) bool {
	if s.posix {
		return path.Clean(a) == path.Clean(b)
	}
	return EqualPath(a, b)
}

// IsLocal reports whether p is a relative path that lexically stays within the
// starting directory under s.
func (s PathStyle) IsLocal(p string) bool {
	if !s.posix {
		return filepath.IsLocal(p)
	}
	return posixIsLocal(p)
}

// Rel returns a relative path that is lexically equivalent to targpath when
// joined to basepath with an intervening separator under s.
func (s PathStyle) Rel(basepath, targpath string) (string, error) {
	if !s.posix {
		return filepath.Rel(basepath, targpath)
	}
	return posixRel(basepath, targpath)
}

// Within reports whether target is lexically equal to or inside root under s,
// without accessing the local filesystem.
func (s PathStyle) Within(root, target string) bool {
	if root == "" || target == "" {
		return false
	}
	cleanRoot := s.Clean(root)
	cleanTarget := s.Clean(target)
	rootAbs := s.IsAbs(cleanRoot)
	targetAbs := s.IsAbs(cleanTarget)
	if rootAbs != targetAbs {
		return false
	}
	if rootAbs {
		for current := cleanTarget; ; {
			if s.Equal(cleanRoot, current) {
				return true
			}
			parent := s.Dir(current)
			if parent == current {
				return false
			}
			current = parent
		}
	}
	return s.relativeWithin(cleanRoot, cleanTarget)
}

func (s PathStyle) relativeWithin(cleanRoot, cleanTarget string) bool {
	rootParts := splitRelativeParts(s.ToSlash(cleanRoot))
	targetParts := splitRelativeParts(s.ToSlash(cleanTarget))
	if len(rootParts) == 0 {
		// cleanRoot == "."
		return len(targetParts) == 0 || targetParts[0] != ".."
	}
	if len(targetParts) < len(rootParts) {
		return false
	}
	for i := range rootParts {
		if !s.equalSegment(rootParts[i], targetParts[i]) {
			return false
		}
	}
	return true
}

func (s PathStyle) equalSegment(a, b string) bool {
	if s.CaseSensitive() {
		return a == b
	}
	return strings.EqualFold(a, b)
}

func splitRelativeParts(slashed string) []string {
	if slashed == "" || slashed == "." {
		return nil
	}
	return strings.Split(slashed, "/")
}

func posixIsLocal(p string) bool {
	if p == "" || p[0] == '/' || strings.IndexByte(p, 0) >= 0 {
		return false
	}
	depth := 0
	for p != "" {
		var part string
		part, p, _ = strings.Cut(p, "/")
		switch part {
		case "", ".":
		case "..":
			depth--
			if depth < 0 {
				return false
			}
		default:
			depth++
		}
	}
	return true
}

func posixRel(basepath, targpath string) (string, error) {
	base := path.Clean(basepath)
	targ := path.Clean(targpath)
	if targ == base {
		return ".", nil
	}
	if base == "." {
		base = ""
	}
	if targ == "." {
		targ = ""
	}
	baseSlashed := len(base) > 0 && base[0] == '/'
	targSlashed := len(targ) > 0 && targ[0] == '/'
	if baseSlashed != targSlashed {
		return "", fmt.Errorf("Rel: can't make %s relative to %s", targpath, basepath)
	}

	bl := len(base)
	tl := len(targ)
	var b0, bi, t0, ti int
	for {
		for bi < bl && base[bi] != '/' {
			bi++
		}
		for ti < tl && targ[ti] != '/' {
			ti++
		}
		if targ[t0:ti] != base[b0:bi] {
			break
		}
		if bi < bl {
			bi++
		}
		if ti < tl {
			ti++
		}
		b0 = bi
		t0 = ti
	}
	if base[b0:bi] == ".." {
		return "", fmt.Errorf("Rel: can't make %s relative to %s", targpath, basepath)
	}
	if b0 != bl {
		seps := strings.Count(base[b0:bl], "/")
		size := 2 + seps*3
		if tl != t0 {
			size += 1 + tl - t0
		}
		buf := make([]byte, size)
		n := copy(buf, "..")
		for range seps {
			buf[n] = '/'
			copy(buf[n+1:], "..")
			n += 3
		}
		if t0 != tl {
			buf[n] = '/'
			copy(buf[n+1:], targ[t0:])
		}
		return string(buf), nil
	}
	return targ[t0:], nil
}
