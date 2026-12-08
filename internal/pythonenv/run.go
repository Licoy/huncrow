package pythonenv

import (
	"fmt"
	"path"
	"strings"

	"github.com/Licoy/huncrow/internal/fsutil"
)

// ShellKind identifies the command quoting rules for a terminal shell.
type ShellKind string

const (
	ShellPOSIX      ShellKind = "posix"
	ShellFish       ShellKind = "fish"
	ShellPowerShell ShellKind = "powershell"
	ShellCmd        ShellKind = "cmd"
)

// ShellKindFor infers the shell quoting dialect from a termsvc shell ID, shell
// executable path, and host GOOS.
func ShellKindFor(shellID, shellPath, goos string) ShellKind {
	id := strings.ToLower(strings.TrimSpace(shellID))
	switch {
	case id == "fish":
		return ShellFish
	case id == "pwsh" || id == "powershell":
		return ShellPowerShell
	case id == "cmd":
		return ShellCmd
	case id == "zsh" || id == "bash" || id == "sh" || id == "gitbash" || id == "wsl" || strings.HasPrefix(id, "wsl:"):
		return ShellPOSIX
	}

	base := strings.ToLower(path.Base(strings.ReplaceAll(strings.TrimSpace(shellPath), `\`, "/")))
	base = strings.TrimSuffix(base, ".exe")
	switch base {
	case "fish":
		return ShellFish
	case "pwsh", "powershell":
		return ShellPowerShell
	case "cmd":
		return ShellCmd
	case "zsh", "bash", "sh", "dash", "ksh", "wsl":
		return ShellPOSIX
	}

	if goos == "windows" {
		return ShellPowerShell
	}
	return ShellPOSIX
}

// QuoteArg quotes a single command argument for shell. Control characters
// (NUL, CR, LF) are rejected to prevent newline command injection.
func QuoteArg(shell ShellKind, arg string) (string, error) {
	if err := ValidatePath(arg); err != nil {
		return "", err
	}
	switch shell {
	case ShellFish:
		return quoteFish(arg), nil
	case ShellPowerShell:
		return quotePowerShell(arg), nil
	case ShellCmd:
		return quoteCmd(arg), nil
	default:
		return quotePOSIX(arg), nil
	}
}

// FormatRunCommand builds a single-line terminal command that invokes
// interpreter with script using shell's quoting and invocation syntax.
func FormatRunCommand(shell ShellKind, interpreter, script string) (string, error) {
	if strings.TrimSpace(interpreter) == "" {
		return "", &ResolveError{Err: ErrEmptyPath}
	}
	if strings.TrimSpace(script) == "" {
		return "", fmt.Errorf("pythonenv: empty script path")
	}
	qInterp, err := QuoteArg(shell, interpreter)
	if err != nil {
		return "", err
	}
	qScript, err := QuoteArg(shell, script)
	if err != nil {
		return "", err
	}
	if shell == ShellPowerShell {
		return "& " + qInterp + " " + qScript, nil
	}
	return qInterp + " " + qScript, nil
}

// WorkingDir chooses the terminal working directory for running filePath: the
// workspace root when filePath lies inside it, otherwise filePath's parent directory.
func WorkingDir(filePath, workspaceRoot string, style fsutil.PathStyle) string {
	if workspaceRoot != "" && filePath != "" && style.Within(workspaceRoot, filePath) {
		return style.Clean(workspaceRoot)
	}
	if filePath != "" {
		return style.Dir(filePath)
	}
	return workspaceRoot
}

// ActivationEnv returns environment overrides that activate env's virtual or
// Conda environment (VIRTUAL_ENV or CONDA_PREFIX plus PATH prefixing) for a
// newly launched terminal session. Returns nil when env has no Root.
func ActivationEnv(env Env, base []string, goos string) map[string]string {
	if env.Root == "" || env.Path == "" {
		return nil
	}
	p := probe{goos: goos}
	out := make(map[string]string, 3)

	var prefixDirs []string
	if env.IsConda {
		out["CONDA_PREFIX"] = env.Root
		if env.Name != "" {
			out["CONDA_DEFAULT_ENV"] = env.Name
		}
		if p.isWindows() {
			prefixDirs = []string{
				env.Root,
				p.join(env.Root, "Library", "mingw-w64", "bin"),
				p.join(env.Root, "Library", "usr", "bin"),
				p.join(env.Root, "Library", "bin"),
				p.join(env.Root, "Scripts"),
				p.join(env.Root, "bin"),
			}
		} else {
			prefixDirs = []string{p.join(env.Root, "bin")}
		}
	} else {
		out["VIRTUAL_ENV"] = env.Root
		if binDir := p.dir(env.Path); binDir != "" {
			prefixDirs = []string{binDir}
		}
	}

	if len(prefixDirs) > 0 {
		if curPath := p.envValue(base, "PATH"); curPath != "" {
			sep := ":"
			if p.isWindows() {
				sep = ";"
			}
			existing := p.splitList(curPath)
			var additions []string
			for _, dir := range prefixDirs {
				if !containsPath(p, existing, dir) && !containsPath(p, additions, dir) {
					additions = append(additions, dir)
				}
			}
			if len(additions) > 0 {
				out["PATH"] = strings.Join(additions, sep) + sep + curPath
			}
		}
	}
	return out
}

// ApplyActivationEnv returns a copy of env with pyEnv's activation variables
// applied (VIRTUAL_ENV / CONDA_PREFIX / CONDA_DEFAULT_ENV and PATH prefixing).
// Returns env unchanged when pyEnv has no Root.
func ApplyActivationEnv(env []string, pyEnv Env, goos string) []string {
	overrides := ActivationEnv(pyEnv, env, goos)
	if len(overrides) == 0 {
		return env
	}
	p := probe{goos: goos}
	win := p.isWindows()
	out := make([]string, len(env))
	copy(out, env)

	// Replace existing keys in-place (preserving Windows key casing if present).
	applied := make(map[string]bool, len(overrides))
	for i, entry := range out {
		name, _, ok := strings.Cut(entry, "=")
		if !ok || name == "" {
			continue
		}
		for k, v := range overrides {
			if name == k || (win && strings.EqualFold(name, k)) {
				out[i] = name + "=" + v
				applied[k] = true
			}
		}
	}
	for _, k := range []string{"VIRTUAL_ENV", "CONDA_PREFIX", "CONDA_DEFAULT_ENV", "PATH"} {
		if v, ok := overrides[k]; ok && !applied[k] {
			out = append(out, k+"="+v)
		}
	}
	return out
}

func containsPath(p probe, list []string, target string) bool {
	for _, item := range list {
		if p.equalPath(item, target) {
			return true
		}
	}
	return false
}

func isPOSIXSafe(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') {
			continue
		}
		switch c {
		case '_', '.', '/', ':', '@', '+', '-':
			continue
		default:
			return false
		}
	}
	return true
}

func quotePOSIX(s string) string {
	if isPOSIXSafe(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func quoteFish(s string) string {
	if isPOSIXSafe(s) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + 2)
	b.WriteByte('\'')
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			b.WriteString(`\\`)
		case '\'':
			b.WriteString(`\'`)
		default:
			b.WriteByte(s[i])
		}
	}
	b.WriteByte('\'')
	return b.String()
}

func quotePowerShell(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 2)
	b.WriteByte('\'')
	for _, r := range s {
		switch r {
		case '\'', '\u2018', '\u2019', '\u201a', '\u201b':
			b.WriteRune(r)
			b.WriteRune(r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('\'')
	return b.String()
}

func quoteCmd(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t\"&|<>^()%!;,='`") {
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + 2)
	b.WriteByte('"')
	backslashes := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			backslashes++
		case '"':
			for range backslashes*2 + 1 {
				b.WriteByte('\\')
			}
			backslashes = 0
			b.WriteByte('"')
		default:
			for range backslashes {
				b.WriteByte('\\')
			}
			backslashes = 0
			b.WriteByte(s[i])
		}
	}
	for range backslashes * 2 {
		b.WriteByte('\\')
	}
	b.WriteByte('"')
	return b.String()
}
