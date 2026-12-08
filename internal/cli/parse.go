package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"

	"github.com/Licoy/huncrow/internal/remoteuri"
	"github.com/Licoy/huncrow/internal/workspace"
	"github.com/Licoy/huncrow/internal/wsl"
)

// Request contains the paths and window preferences for a CLI invocation.
//
// Remote targets (from --remote ssh-remote+<authority> or direct ssh://... URIs)
// bypass local filesystem probing: bare remote targets are recorded as canonical
// ssh:// URIs in Folders, while -g/--goto remote targets (with optional
// :line[:column]) are recorded in Files. RemoteAuthority is set when --remote
// is passed so empty-path invocations remain non-empty for application routing.
type Request struct {
	Folders         []string
	Files           []Target
	RemoteAuthority string
	ReuseWindow     bool
	NewWindow       bool
	Missing         []string
}

// Target is a file with an optional one-based line and column.
type Target struct {
	Path         string
	Line, Column int
}

// Empty reports whether the request had no paths or remote authority.
func (r Request) Empty() bool {
	return len(r.Folders) == 0 && len(r.Files) == 0 && len(r.Missing) == 0 && r.RemoteAuthority == ""
}

// UsageError identifies an invalid command-line argument.
type UsageError struct {
	Arg     string
	message string
}

func (e *UsageError) Error() string {
	if e.message != "" {
		return e.message
	}
	switch e.Arg {
	case "-g", "--goto":
		return fmt.Sprintf("%s requires a path", e.Arg)
	case "--remote":
		return fmt.Sprintf("%s requires a remote target (e.g. ssh-remote+<host>)", e.Arg)
	case "--wsl":
		return fmt.Sprintf("%s requires a distribution name", e.Arg)
	case "":
		return "empty path argument"
	default:
		return fmt.Sprintf("unknown option %q", e.Arg)
	}
}

var (
	ErrHelp    = errors.New("help requested")
	ErrVersion = errors.New("version requested")
)

// Usage returns the English command-line help for name.
func Usage(name string) string {
	return fmt.Sprintf(`Usage: %s [options] [path ...]

File-only requests open in the active window by default, or a new one if none exists.

Options:
  -g, --goto PATH[:LINE[:COLUMN]]  Open a file at the given location
  --remote ssh-remote+HOST         Open following POSIX paths on a remote SSH host
  --wsl DISTRO                     Resolve following Linux paths inside a WSL distribution (Windows only)
  -r, --reuse-window               Reuse an existing window
  -n, --new-window                 Open a new window
  -h, --help                       Show this help
  -v, --version                    Show the version
  --                               Treat all following arguments as paths
`, name)
}

type rawTarget struct {
	target   Target
	gotoFlag bool
}

// Parse interprets arguments without the program name and resolves paths from wd.
func Parse(args []string, wd string) (Request, error) {
	return parse(runtime.GOOS, args, wd)
}

func parse(goos string, args []string, wd string) (Request, error) {
	var req Request
	var targets []rawTarget
	var wslDistro string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--":
			for _, path := range args[i+1:] {
				targets = append(targets, rawTarget{target: Target{Path: path}})
			}
			return classifyPaths(req, applyWSLDistroRaw(targets, wslDistro), wd)
		case arg == "-h" || arg == "--help":
			return Request{}, ErrHelp
		case arg == "-v" || arg == "--version":
			return Request{}, ErrVersion
		case arg == "-r" || arg == "--reuse-window":
			req.ReuseWindow = true
		case arg == "-n" || arg == "--new-window":
			req.NewWindow = true
		case arg == "-g" || arg == "--goto":
			i++
			if i == len(args) || args[i] == "" || strings.HasPrefix(args[i], "-") {
				return Request{}, &UsageError{Arg: arg}
			}
			targets = append(targets, rawTarget{target: parseLocation(args[i]), gotoFlag: true})
		case arg == "--remote" || strings.HasPrefix(arg, "--remote="):
			var value string
			if arg == "--remote" {
				i++
				if i == len(args) || args[i] == "" || strings.HasPrefix(args[i], "-") {
					return Request{}, &UsageError{Arg: "--remote"}
				}
				value = args[i]
			} else {
				value = strings.TrimPrefix(arg, "--remote=")
				if value == "" {
					return Request{}, &UsageError{Arg: "--remote"}
				}
			}
			if wslDistro != "" {
				return Request{}, &UsageError{Arg: "--remote", message: "--wsl and --remote cannot be combined"}
			}
			authority, ok := remoteuri.ParseRemoteAuthority(value)
			if !ok {
				return Request{}, &UsageError{Arg: "--remote", message: fmt.Sprintf("invalid --remote value %q: expected ssh-remote+<authority>", value)}
			}
			req.RemoteAuthority = authority
		case arg == "--wsl":
			if req.RemoteAuthority != "" {
				return Request{}, &UsageError{Arg: arg, message: "--wsl and --remote cannot be combined"}
			}
			if goos != "windows" {
				return Request{}, &UsageError{Arg: arg, message: "--wsl is only available on Windows"}
			}
			i++
			if i == len(args) || args[i] == "" || strings.HasPrefix(args[i], "-") {
				return Request{}, &UsageError{Arg: arg}
			}
			wslDistro = args[i]
		case arg == "-NSDocumentRevisionsDebugMode":
			i++
		case strings.HasPrefix(arg, "-psn_") || strings.HasPrefix(arg, "-Apple"):
			continue
		case strings.HasPrefix(arg, "-"):
			return Request{}, &UsageError{Arg: arg}
		default:
			targets = append(targets, rawTarget{target: Target{Path: arg}})
		}
	}
	return classifyPaths(req, applyWSLDistroRaw(targets, wslDistro), wd)
}

func applyWSLDistro(targets []Target, distro string) []Target {
	if distro == "" {
		return targets
	}
	for i := range targets {
		if strings.HasPrefix(targets[i].Path, "/") {
			targets[i].Path = wsl.WindowsPath(distro, targets[i].Path)
		}
	}
	return targets
}

func applyWSLDistroRaw(targets []rawTarget, distro string) []rawTarget {
	if distro == "" {
		return targets
	}
	for i := range targets {
		if strings.HasPrefix(targets[i].target.Path, "/") {
			targets[i].target.Path = wsl.WindowsPath(distro, targets[i].target.Path)
		}
	}
	return targets
}

func parseLocation(path string) Target {
	if hasSSHScheme(path) {
		schemeEnd := strings.Index(path, "://") + len("://")
		slash := strings.IndexByte(path[schemeEnd:], '/')
		if slash < 0 {
			return Target{Path: path}
		}
		prefix := path[:schemeEnd+slash]
		target := parseLocationSuffix(path[schemeEnd+slash:])
		target.Path = prefix + target.Path
		return target
	}
	volume := filepath.VolumeName(path)
	target := parseLocationSuffix(path[len(volume):])
	target.Path = volume + target.Path
	return target
}

func parseLocationSuffix(rest string) Target {
	lastColon := strings.LastIndexByte(rest, ':')
	if lastColon <= 0 {
		return Target{Path: rest}
	}
	last := position(rest[lastColon+1:])
	if last == 0 {
		return Target{Path: rest}
	}
	prefix := rest[:lastColon]
	prevColon := strings.LastIndexByte(prefix, ':')
	if prevColon > 0 {
		if line := position(prefix[prevColon+1:]); line > 0 {
			return Target{Path: prefix[:prevColon], Line: line, Column: last}
		}
	}
	return Target{Path: prefix, Line: last}
}

func position(s string) int {
	if s == "" || s[0] < '0' || s[0] > '9' {
		return 0
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0
	}
	return n
}

func classifyPaths(req Request, targets []rawTarget, wd string) (Request, error) {
	seen := make(map[string]struct{}, len(targets))
	for _, entry := range targets {
		target := entry.target
		if target.Path == "" {
			return Request{}, &UsageError{Arg: target.Path}
		}
		if uri, remote, err := resolveRemoteTarget(target.Path, req.RemoteAuthority); err != nil {
			return Request{}, err
		} else if remote {
			if _, ok := seen[uri]; ok {
				continue
			}
			seen[uri] = struct{}{}
			if entry.gotoFlag {
				target.Path = uri
				req.Files = append(req.Files, target)
			} else {
				req.Folders = append(req.Folders, uri)
			}
			continue
		}
		path, err := fileURIPath(target.Path)
		if err != nil {
			return Request{}, err
		}
		absolute, err := absolutePath(path, wd)
		if err != nil {
			return Request{}, err
		}
		clean := filepath.Clean(absolute)
		if _, ok := seen[clean]; ok {
			continue
		}
		seen[clean] = struct{}{}
		info, err := os.Stat(clean)
		switch {
		case errors.Is(err, fs.ErrNotExist), errors.Is(err, syscall.ENOTDIR):
			req.Missing = append(req.Missing, absolute)
		case err != nil:
			return Request{}, err
		case info.IsDir():
			req.Folders = append(req.Folders, clean)
		case info.Mode().IsRegular() && !entry.gotoFlag && workspace.IsWorkspaceFile(clean):
			req.Folders = append(req.Folders, clean)
		case info.Mode().IsRegular():
			target.Path = clean
			req.Files = append(req.Files, target)
		default:
			req.Missing = append(req.Missing, absolute)
		}
	}
	return req, nil
}

func hasSSHScheme(arg string) bool {
	scheme, _, ok := strings.Cut(arg, "://")
	return ok && strings.EqualFold(scheme, "ssh")
}

func resolveRemoteTarget(rawPath, remoteAuthority string) (string, bool, error) {
	if hasSSHScheme(rawPath) {
		parsed, ok := remoteuri.Parse(rawPath)
		if !ok {
			return "", true, fmt.Errorf("invalid SSH URI: %q", rawPath)
		}
		return parsed.URI(), true, nil
	}
	if remoteAuthority == "" {
		return "", false, nil
	}
	if !strings.HasPrefix(rawPath, "/") {
		return "", true, &UsageError{
			Arg:     rawPath,
			message: fmt.Sprintf("remote path must be an absolute POSIX path: %q", rawPath),
		}
	}
	formatted, err := remoteuri.Format(remoteAuthority, rawPath)
	if err != nil {
		return "", true, err
	}
	return formatted, true, nil
}

// fileURIPath decodes local file URLs passed by desktop launchers.
func fileURIPath(arg string) (string, error) {
	scheme, _, ok := strings.Cut(arg, "://")
	if !ok || !strings.EqualFold(scheme, "file") {
		return arg, nil
	}
	u, err := url.Parse(arg)
	if err != nil {
		return "", err
	}
	if u.User != nil || (u.Host != "" && !strings.EqualFold(u.Host, "localhost")) {
		return "", fmt.Errorf("file URI must identify a local path: %q", arg)
	}
	path := nativeURIPath(u.Path)
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("file URI requires an absolute path: %q", arg)
	}
	return path, nil
}

func nativeURIPath(path string) string {
	path = filepath.FromSlash(path)
	if runtime.GOOS == "windows" {
		return strings.TrimPrefix(path, `\`) // file:///C:/path
	}
	return path
}

// Keep the user's path spelling so missing-path messages can display it.
func absolutePath(path, wd string) (string, error) {
	if filepath.IsAbs(path) {
		return path, nil
	}
	base, err := filepath.Abs(wd)
	if err != nil {
		return "", err
	}
	volume := filepath.VolumeName(path)
	if volume != "" && !strings.EqualFold(volume, filepath.VolumeName(base)) {
		// Windows resolves a path on another drive using that drive's directory.
		base, err = filepath.Abs(volume + ".")
		if err != nil {
			return "", err
		}
	}
	rest := path[len(volume):]
	if rest == "" {
		return base, nil
	}
	if os.IsPathSeparator(rest[0]) {
		return filepath.VolumeName(base) + rest, nil
	}
	if !os.IsPathSeparator(base[len(base)-1]) {
		base += string(filepath.Separator)
	}
	return base + rest, nil
}
