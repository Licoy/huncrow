package termsvc

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/wsl"
)

// LinkTarget is the file or directory selected in terminal output.
type LinkTarget struct {
	Path         string // Clean, absolute path.
	Line, Column int    // One-based; zero when unspecified.
	IsDir        bool
}

var linkScheme = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*$`)

// IsLinkURL identifies URL targets, including file URLs. The caller decides
// which URL schemes can be opened in the system.
func IsLinkURL(link string) bool {
	scheme, rest, ok := strings.Cut(link, ":")
	if !ok {
		return false
	}
	// OSC 8 can also point to a URL without //.
	switch strings.ToLower(scheme) {
	case "http", "https", "mailto":
		return true
	}
	return strings.HasPrefix(rest, "//") && linkScheme.MatchString(scheme)
}

// ResolveLink resolves a terminal link to an existing local file or directory.
// Relative paths are tried from cwd first, then from each workspace root.
func ResolveLink(link, cwd, home string, roots []string) (LinkTarget, bool) {
	return ResolveLinkWithStat(link, cwd, home, roots, fsutil.LocalStyle(), localLinkStat)
}

// ResolveLinkWithStat resolves a terminal link using the provided PathStyle and
// stat callback without directly touching the local filesystem. Relative paths
// are tried from cwd first, then from each workspace root.
func ResolveLinkWithStat(link, cwd, home string, roots []string, style fsutil.PathStyle, stat func(path string) (isDir, exists bool)) (LinkTarget, bool) {
	if link == "" || stat == nil || IsLinkURL(link) {
		return LinkTarget{}, false
	}
	target := splitLinkLocationWithStyle(link, style)
	name := target.Path
	if !style.IsPOSIX() {
		name = wslLinkPath(name, cwd)
	}
	if hasHomePrefix(name, style) {
		if home == "" {
			return LinkTarget{}, false
		}
		return statLinkTargetWithStyle(target, style.Join(home, name[2:]), style, stat)
	}
	if style.IsAbs(name) {
		return statLinkTargetWithStyle(target, name, style, stat)
	}
	for _, base := range append([]string{cwd}, roots...) {
		if base != "" {
			if found, ok := statLinkTargetWithStyle(target, style.Join(base, name), style, stat); ok {
				return found, true
			}
		}
	}
	return LinkTarget{}, false
}

func hasHomePrefix(name string, style fsutil.PathStyle) bool {
	if len(name) < 2 || name[0] != '~' {
		return false
	}
	if style.IsPOSIX() {
		return name[1] == '/'
	}
	return os.IsPathSeparator(name[1])
}

var linkLocation = regexp.MustCompile(`:([0-9]+)(?::([0-9]+))?$`)

func splitLinkLocation(link string) LinkTarget {
	return splitLinkLocationWithStyle(link, fsutil.LocalStyle())
}

func splitLinkLocationWithStyle(link string, style fsutil.PathStyle) LinkTarget {
	loc := linkLocation.FindStringSubmatch(link)
	if loc == nil {
		return LinkTarget{Path: link}
	}
	end := len(link) - len(loc[0])
	if end == 0 || (!style.IsPOSIX() && end < len(filepath.VolumeName(link))) {
		return LinkTarget{Path: link}
	}
	line, err := strconv.Atoi(loc[1])
	if err != nil || line == 0 {
		return LinkTarget{Path: link}
	}
	target := LinkTarget{Path: link[:end], Line: line}
	if loc[2] != "" {
		column, err := strconv.Atoi(loc[2])
		if err != nil {
			return LinkTarget{Path: link}
		}
		target.Column = column
	}
	return target
}

func wslLinkPath(name, cwd string) string {
	if strings.HasPrefix(name, "/") && !strings.HasPrefix(name, "//") {
		if target, ok := wsl.ParsePath(cwd); ok {
			return wsl.WindowsPath(target.Distro, name)
		}
	}
	return name
}

func localLinkStat(path string) (isDir, exists bool) {
	info, err := os.Stat(path)
	if err != nil || (!info.IsDir() && !info.Mode().IsRegular()) {
		return false, false
	}
	return info.IsDir(), true
}

func statLinkTargetWithStyle(target LinkTarget, name string, style fsutil.PathStyle, stat func(path string) (isDir, exists bool)) (LinkTarget, bool) {
	var absolute string
	if style.IsPOSIX() {
		if !style.IsAbs(name) {
			return LinkTarget{}, false
		}
		absolute = style.Clean(name)
	} else {
		var err error
		absolute, err = filepath.Abs(name)
		if err != nil {
			return LinkTarget{}, false
		}
	}
	isDir, exists := stat(absolute)
	if !exists {
		return LinkTarget{}, false
	}
	return LinkTarget{Path: absolute, Line: target.Line, Column: target.Column, IsDir: isDir}, true
}
