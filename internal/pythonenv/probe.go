package pythonenv

import (
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/Licoy/huncrow/internal/shellenv"
)

type fileStat struct {
	exists     bool
	isDir      bool
	isRegular  bool
	executable bool
}

type dirEntry struct {
	name  string
	isDir bool
}

type probe struct {
	goos     string
	stat     func(string) fileStat
	readFile func(string) ([]byte, error)
	readDir  func(string) ([]dirEntry, error)
	readLink func(string) (string, error)
	realPath func(string) (string, error)
	lookPath func([]string, string) (string, error)
}

func nativeProbe(goos string) probe {
	if goos == "" {
		goos = runtime.GOOS
	}
	return probe{
		goos: goos,
		stat: func(name string) fileStat {
			info, err := os.Stat(name)
			if err != nil {
				return fileStat{}
			}
			isDir := info.IsDir()
			isRegular := info.Mode().IsRegular()
			execOK := false
			if isRegular {
				if goos == "windows" {
					execOK = true
				} else {
					execOK = info.Mode().Perm()&0o111 != 0
				}
			}
			return fileStat{
				exists:     true,
				isDir:      isDir,
				isRegular:  isRegular,
				executable: execOK,
			}
		},
		readFile: os.ReadFile,
		readDir: func(dir string) ([]dirEntry, error) {
			entries, err := os.ReadDir(dir)
			if err != nil {
				return nil, err
			}
			out := make([]dirEntry, 0, len(entries))
			for _, e := range entries {
				isDir := e.IsDir()
				if !isDir && e.Type()&os.ModeSymlink != 0 {
					if info, err := os.Stat(filepath.Join(dir, e.Name())); err == nil {
						isDir = info.IsDir()
					}
				}
				out = append(out, dirEntry{name: e.Name(), isDir: isDir})
			}
			return out, nil
		},
		readLink: os.Readlink,
		realPath: filepath.EvalSymlinks,
		lookPath: func(env []string, name string) (string, error) {
			resolved, err := shellenv.LookPath(env, name)
			if err != nil {
				return "", err
			}
			return filepath.Abs(resolved)
		},
	}
}

func (p probe) isWindows() bool { return p.goos == "windows" }

func (p probe) isAbs(name string) bool {
	if p.isWindows() {
		return windowsIsAbs(name)
	}
	return strings.HasPrefix(name, "/")
}

func windowsIsAbs(name string) bool {
	s := strings.ReplaceAll(name, `\`, "/")
	if strings.HasPrefix(s, "//") {
		server, share, ok := strings.Cut(s[2:], "/")
		return ok && server != "" && share != "" && share[0] != '/'
	}
	return len(s) >= 3 && s[1] == ':' && s[2] == '/' && isASCIIAlpha(s[0])
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func (p probe) hasPathSep(name string) bool {
	if p.isWindows() {
		return strings.ContainsAny(name, `/\`) || (len(name) >= 2 && name[1] == ':' && isASCIIAlpha(name[0]))
	}
	return strings.ContainsRune(name, '/')
}

func (p probe) clean(name string) string {
	if name == "" {
		return ""
	}
	if !p.isWindows() {
		return path.Clean(name)
	}
	return windowsClean(name)
}

func windowsClean(name string) string {
	s := strings.ReplaceAll(name, `\`, "/")
	if strings.HasPrefix(s, "//") {
		rest := strings.TrimPrefix(s, "//")
		server, tail, ok := strings.Cut(rest, "/")
		if !ok || server == "" {
			return `\\` + strings.ReplaceAll(rest, "/", `\`)
		}
		share, sub, hasSub := strings.Cut(tail, "/")
		if !hasSub || share == "" {
			return `\\` + server + `\` + share
		}
		cleaned := path.Clean("/" + sub)
		if cleaned == "/" {
			return `\\` + server + `\` + share
		}
		return `\\` + server + `\` + share + strings.ReplaceAll(cleaned, "/", `\`)
	}
	if len(s) >= 2 && s[1] == ':' && isASCIIAlpha(s[0]) {
		vol := s[:2]
		rest := s[2:]
		if rest == "" {
			return vol + `\`
		}
		cleaned := path.Clean(rest)
		if cleaned == "." {
			return vol
		}
		return vol + strings.ReplaceAll(cleaned, "/", `\`)
	}
	return strings.ReplaceAll(path.Clean(s), "/", `\`)
}

func (p probe) join(elems ...string) string {
	var nonEmpty []string
	for _, e := range elems {
		if e != "" {
			nonEmpty = append(nonEmpty, e)
		}
	}
	if len(nonEmpty) == 0 {
		return ""
	}
	if !p.isWindows() {
		return path.Join(nonEmpty...)
	}
	joined := strings.ReplaceAll(nonEmpty[0], `\`, "/")
	for _, e := range nonEmpty[1:] {
		joined = strings.TrimRight(joined, "/") + "/" + strings.TrimLeft(strings.ReplaceAll(e, `\`, "/"), "/")
	}
	return windowsClean(joined)
}

func (p probe) dir(name string) string {
	cleaned := p.clean(name)
	if cleaned == "" {
		return ""
	}
	if !p.isWindows() {
		return path.Dir(cleaned)
	}
	s := strings.ReplaceAll(cleaned, `\`, "/")
	if strings.HasPrefix(s, "//") {
		rest := strings.TrimPrefix(s, "//")
		server, tail, ok := strings.Cut(rest, "/")
		if !ok {
			return cleaned
		}
		share, sub, hasSub := strings.Cut(tail, "/")
		if !hasSub || sub == "" {
			return `\\` + server + `\` + share
		}
		parent := path.Dir("/" + sub)
		if parent == "/" {
			return `\\` + server + `\` + share
		}
		return `\\` + server + `\` + share + strings.ReplaceAll(parent, "/", `\`)
	}
	if len(s) >= 2 && s[1] == ':' && isASCIIAlpha(s[0]) {
		vol := s[:2]
		rest := s[2:]
		if rest == "" || rest == "/" {
			return vol + `\`
		}
		parent := path.Dir(rest)
		if parent == "/" {
			return vol + `\`
		}
		if parent == "." {
			return vol
		}
		return vol + strings.ReplaceAll(parent, "/", `\`)
	}
	return strings.ReplaceAll(path.Dir(s), "/", `\`)
}

func (p probe) base(name string) string {
	cleaned := p.clean(name)
	if cleaned == "" {
		return ""
	}
	s := strings.ReplaceAll(cleaned, `\`, "/")
	return path.Base(s)
}

func (p probe) splitList(val string) []string {
	if val == "" {
		return nil
	}
	sep := ":"
	if p.isWindows() {
		sep = ";"
	}
	parts := strings.Split(val, sep)
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

func (p probe) pathKey(name string) string {
	cleaned := p.clean(name)
	if p.isWindows() || p.goos == "darwin" {
		return strings.ToLower(cleaned)
	}
	return cleaned
}

func (p probe) equalPath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	return p.pathKey(a) == p.pathKey(b)
}

func (p probe) envValue(env []string, key string) string {
	for _, entry := range slices.Backward(env) {
		name, value, ok := strings.Cut(entry, "=")
		if ok && (name == key || (p.isWindows() && strings.EqualFold(name, key))) {
			return value
		}
	}
	return ""
}

func (p probe) isWindowsStoreStub(interpreterPath string) bool {
	if !p.isWindows() {
		return false
	}
	slashed := strings.ToLower(strings.ReplaceAll(interpreterPath, `\`, "/"))
	return strings.Contains(slashed, "/microsoft/windowsapps/")
}

// inspectInterpreter builds an Env for a verified executable path without
// spawning Python subprocesses.
func (p probe) inspectInterpreter(interpreterPath string, source Source) Env {
	cleaned := p.clean(interpreterPath)
	e := Env{
		Path:   cleaned,
		Source: source,
	}

	binDir := p.dir(cleaned)
	binBase := strings.ToLower(p.base(binDir))
	parentDir := p.dir(binDir)

	// 1. Check for PEP 405 pyvenv.cfg (venv / virtualenv / poetry / uv).
	if (binBase == "bin" || binBase == "scripts") && parentDir != binDir {
		cfgPath := p.join(parentDir, "pyvenv.cfg")
		if p.stat(cfgPath).isRegular {
			e.Root = parentDir
			e.Name = p.base(parentDir)
			if e.Version == "" && p.readFile != nil {
				if data, err := p.readFile(cfgPath); err == nil {
					e.Version = parsePyvenvVersion(data)
				}
			}
		}
	}

	// 2. Check for Conda environment (conda-meta directory).
	condaCandidate := ""
	if (binBase == "bin" || binBase == "scripts") && parentDir != binDir && p.stat(p.join(parentDir, "conda-meta")).isDir {
		condaCandidate = parentDir
	} else if p.stat(p.join(binDir, "conda-meta")).isDir {
		condaCandidate = binDir
	}
	if condaCandidate != "" {
		e.Root = condaCandidate
		e.IsConda = true
		if e.Name == "" {
			e.Name = p.base(condaCandidate)
		}
		if e.Version == "" {
			e.Version = p.condaPythonVersion(condaCandidate)
		}
		if source == SourceSystem || source == SourceVirtualEnv {
			e.Source = SourceConda
		}
	} else if source == SourceConda {
		e.IsConda = true
	}

	// 3. Fallback version extraction from pyenv/uv/Windows install paths, symlink target, or filename.
	if e.Version == "" {
		e.Version = p.versionFromPath(cleaned)
	}
	if e.Version == "" && p.readLink != nil {
		if target, err := p.readLink(cleaned); err == nil && target != "" {
			e.Version = versionFromString(target)
		}
	}

	if e.Name == "" {
		if e.Root != "" {
			e.Name = p.base(e.Root)
		} else if name := p.nameFromPath(cleaned, source); name != "" {
			e.Name = name
		} else {
			e.Name = p.base(cleaned)
		}
	}

	return e
}

func (p probe) condaPythonVersion(root string) string {
	if p.readDir == nil {
		return ""
	}
	entries, err := p.readDir(p.join(root, "conda-meta"))
	if err != nil {
		return ""
	}
	for _, entry := range entries {
		if entry.isDir {
			continue
		}
		lower := strings.ToLower(entry.name)
		if !strings.HasPrefix(lower, "python-") || !strings.HasSuffix(lower, ".json") {
			continue
		}
		rest := entry.name[len("python-"):]
		ver, _, ok := strings.Cut(rest, "-")
		if ok && looksLikeVersion(ver) {
			return ver
		}
	}
	return ""
}

func (p probe) nameFromPath(interpreterPath string, source Source) string {
	slashed := strings.ReplaceAll(interpreterPath, `\`, "/")
	parts := strings.Split(slashed, "/")
	for i := len(parts) - 1; i >= 0; i-- {
		seg := parts[i]
		lower := strings.ToLower(seg)
		if source == SourcePyenv && lower == "versions" && i+1 < len(parts) {
			if i+3 < len(parts) && strings.ToLower(parts[i+2]) == "envs" {
				return parts[i+3]
			}
			return parts[i+1]
		}
		if source == SourceUV && strings.HasPrefix(lower, "cpython-") {
			return seg
		}
	}
	return ""
}

func (p probe) versionFromPath(interpreterPath string) string {
	slashed := strings.ReplaceAll(interpreterPath, `\`, "/")
	// Check filename first (e.g. python3.12, python3.12.exe).
	if ver := versionFromBinaryName(path.Base(slashed)); ver != "" {
		return ver
	}
	parts := strings.Split(slashed, "/")
	for i := len(parts) - 1; i >= 0; i-- {
		seg := parts[i]
		lower := strings.ToLower(seg)
		// pyenv versions/<ver> or Framework/Versions/<ver>
		if i > 0 && strings.EqualFold(parts[i-1], "versions") {
			if ver := leadingVersion(seg); ver != "" {
				return ver
			}
		}
		// uv cpython-3.12.4-macos-...
		if strings.HasPrefix(lower, "cpython-") {
			rest := seg[len("cpython-"):]
			if ver := leadingVersion(rest); ver != "" {
				return ver
			}
		}
		// Windows Python312 or Python311-32
		if strings.HasPrefix(lower, "python") && len(seg) >= len("python38") {
			rest := seg[len("python"):]
			rest, _, _ = strings.Cut(rest, "-")
			if ver := parseCompactWindowsVersion(rest); ver != "" {
				return ver
			}
		}
	}
	return ""
}

func versionFromString(s string) string {
	slashed := strings.ReplaceAll(s, `\`, "/")
	if ver := versionFromBinaryName(path.Base(slashed)); ver != "" {
		return ver
	}
	for _, seg := range strings.Split(slashed, "/") {
		if looksLikeVersion(seg) {
			return seg
		}
	}
	return ""
}

func versionFromBinaryName(name string) string {
	lower := strings.ToLower(strings.TrimSuffix(name, ".exe"))
	if !strings.HasPrefix(lower, "python") {
		return ""
	}
	rest := lower[len("python"):]
	if strings.Contains(rest, ".") {
		if ver := leadingVersion(rest); ver != "" {
			return ver
		}
	}
	return ""
}

func parseCompactWindowsVersion(s string) string {
	if len(s) < 2 || !isDigits(s) {
		return ""
	}
	// e.g. "312" -> "3.12", "39" -> "3.9"
	if s[0] == '3' || s[0] == '2' {
		return s[:1] + "." + s[1:]
	}
	return ""
}

func parsePyvenvVersion(data []byte) string {
	var fallback string
	for line := range strings.SplitSeq(string(data), "\n") {
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.ToLower(strings.TrimSpace(key))
		val = strings.TrimSpace(val)
		switch key {
		case "version":
			if ver := leadingVersion(val); ver != "" {
				return ver
			}
		case "version_info":
			if ver := leadingVersion(val); ver != "" {
				fallback = ver
			}
		}
	}
	return fallback
}

func leadingVersion(s string) string {
	// Extract leading X.Y or X.Y.Z numeric version prefix.
	end := 0
	dots := 0
	for end < len(s) {
		ch := s[end]
		if ch >= '0' && ch <= '9' {
			end++
			continue
		}
		if ch == '.' && dots < 2 && end > 0 && s[end-1] != '.' && end+1 < len(s) && s[end+1] >= '0' && s[end+1] <= '9' {
			dots++
			end++
			continue
		}
		break
	}
	ver := s[:end]
	if dots >= 1 && looksLikeVersion(ver) {
		return ver
	}
	return ""
}

func looksLikeVersion(s string) bool {
	parts := strings.Split(s, ".")
	if len(parts) < 2 || len(parts) > 3 {
		return false
	}
	for _, part := range parts {
		if !isDigits(part) {
			return false
		}
	}
	return true
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
