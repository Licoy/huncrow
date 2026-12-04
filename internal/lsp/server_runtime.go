package lsp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Licoy/huncrow/internal/fsutil"
	"github.com/Licoy/huncrow/internal/netproxy"
	"github.com/Licoy/huncrow/internal/wsl"
)

// ProcessConn abstracts the stdio streams and lifecycle of a running language
// server process (local, WSL, or remote). Implementations must be safe for
// concurrent calls to Wait, Kill, and Redact.
type ProcessConn interface {
	Stdin() io.WriteCloser
	Stdout() io.ReadCloser
	Stderr() io.ReadCloser
	Wait() error
	Kill() error
	Redact(string) string
}

// Runtime abstracts executable discovery, workspace root resolution, process
// startup, file URI conversion, and target file reads for language servers.
// Implementations must be safe for concurrent use.
type Runtime interface {
	LookCommand(ctx context.Context, env []string, command string) (string, error)
	FindServerRoot(ctx context.Context, workspaceRoot string, markers []string) (string, error)
	StartProcess(ctx context.Context, spec ServerSpec, serverRoot string, env []string, proxy *netproxy.Service) (ProcessConn, error)
	ReadTargetFile(ctx context.Context, path string) ([]byte, error)
	FileURI(path string) string
	URIPath(raw string) (string, bool)
	PathStyle() fsutil.PathStyle
	IsRemote() bool
}

// POSIXFileURI formats an absolute POSIX path as a file:// URI.
func POSIXFileURI(p string) string {
	return (&url.URL{Scheme: "file", Path: path.Clean(p)}).String()
}

// ParsePOSIXFileURI parses a file:// URI into a cleaned absolute POSIX path.
func ParsePOSIXFileURI(raw string) (string, bool) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "file" || u.Opaque != "" || u.User != nil ||
		u.ForceQuery || u.RawQuery != "" || u.Fragment != "" ||
		!strings.HasPrefix(u.Path, "/") || strings.ContainsRune(u.Path, 0) {
		return "", false
	}
	if u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
		return "", false
	}
	return path.Clean(u.Path), true
}

type serverRuntime struct {
	wslDistro string
	wslExe    string
}

type serverLaunch struct {
	root, executable string
	env              []string
	spec             ServerSpec
	proxy            *netproxy.Service
}

func serverRuntimeFor(goos, root string, env []string) serverRuntime {
	if goos != "windows" {
		return serverRuntime{}
	}
	if target, ok := wsl.ParsePath(root); ok {
		if exe := wsl.FindExecutable(env); exe != "" {
			return serverRuntime{wslDistro: target.Distro, wslExe: exe}
		}
	}
	return serverRuntime{}
}

func (r serverRuntime) LookCommand(ctx context.Context, env []string, command string) (string, error) {
	return r.lookCommand(ctx, env, []string{command})
}

func (r serverRuntime) FindServerRoot(_ context.Context, workspaceRoot string, markers []string) (string, error) {
	return serverRoot(workspaceRoot, "", markers), nil
}

func (r serverRuntime) StartProcess(ctx context.Context, spec ServerSpec, root string, env []string, proxy *netproxy.Service) (ProcessConn, error) {
	if len(spec.Command) == 0 {
		return nil, errors.New("lsp: empty server command")
	}
	executable := spec.Command[0]
	cmd, redact, err := r.prepareCommand(ctx, serverLaunch{
		root: root, executable: executable, env: env, spec: spec, proxy: proxy,
	})
	if err != nil {
		return nil, err
	}
	return startLocalProcessConn(cmd, redact)
}

func (r serverRuntime) ReadTargetFile(_ context.Context, targetPath string) ([]byte, error) {
	info, err := os.Stat(targetPath)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("lsp: definition target %q is not a regular file", targetPath)
	}
	return os.ReadFile(targetPath)
}

func (r serverRuntime) FileURI(p string) string {
	return fileURIForWSL(r.wslDistro, p)
}

func (r serverRuntime) URIPath(raw string) (string, bool) {
	p, err := uriPathForWSL(r.wslDistro, raw)
	return p, err == nil
}

func (r serverRuntime) PathStyle() fsutil.PathStyle {
	return fsutil.LocalStyle()
}

func (r serverRuntime) IsRemote() bool {
	return false
}

func runtimeLookSpec(ctx context.Context, rt Runtime, env []string, spec ServerSpec) (string, error) {
	if local, ok := rt.(serverRuntime); ok {
		return local.lookSpec(ctx, env, spec)
	}
	if len(spec.Command) == 0 {
		return "", errors.New("lsp: empty server command")
	}
	if len(spec.ProbeCommand) != 0 && !rt.IsRemote() {
		if _, err := rt.LookCommand(ctx, env, spec.ProbeCommand[0]); err != nil {
			return "", err
		}
	}
	return rt.LookCommand(ctx, env, spec.Command[0])
}

func runtimeURIPath(rt Runtime, raw string) (string, error) {
	if local, ok := rt.(serverRuntime); ok {
		return uriPathForWSL(local.wslDistro, raw)
	}
	p, ok := rt.URIPath(raw)
	if !ok {
		return "", fmt.Errorf("lsp: invalid file URI %q", raw)
	}
	return p, nil
}

func (r serverRuntime) lookCommand(ctx context.Context, env, command []string) (string, error) {
	if r.wslDistro != "" {
		return lookWSLCommand(ctx, r.wslExe, r.wslDistro, env, command)
	}
	return lookCommand(env, command)
}

func (r serverRuntime) lookSpec(ctx context.Context, env []string, spec ServerSpec) (string, error) {
	if len(spec.ProbeCommand) != 0 && r.wslDistro == "" {
		if _, err := r.lookCommand(ctx, env, spec.ProbeCommand); err != nil {
			return "", err
		}
	}
	return r.lookCommand(ctx, env, spec.Command)
}

func (r serverRuntime) prepareCommand(ctx context.Context, launch serverLaunch) (*exec.Cmd, func(string) string, error) {
	var effective []string
	var mode string
	if launch.proxy != nil {
		snapshot := launch.proxy.Current()
		mode = snapshot.Config.Mode
		base := launch.env
		if r.wslDistro != "" {
			base = wslProxyInput(base)
		}
		var err error
		effective, err = snapshot.ChildEnv(ctx, base, netproxy.Tool)
		if err != nil {
			return nil, nil, err
		}
	}
	if r.wslDistro != "" {
		return r.wslCommand(launch, effective, mode), processRedactor(effective), ctx.Err()
	}
	cmd := exec.Command(launch.executable, launch.spec.Command[1:]...)
	cmd.Dir, cmd.Env = launch.root, launch.env
	if launch.proxy != nil {
		cmd.Env = effective
	}
	return cmd, processRedactor(effective), ctx.Err()
}

func (r serverRuntime) wslCommand(launch serverLaunch, effective []string, mode string) *exec.Cmd {
	linuxRoot := ""
	if target, ok := wsl.ParsePath(launch.root); ok && strings.EqualFold(target.Distro, r.wslDistro) {
		linuxRoot = target.LinuxPath
	}
	guestEnv := launch.spec.Env
	if launch.proxy != nil {
		guestEnv = slices.DeleteFunc(slices.Clone(guestEnv), func(entry string) bool {
			key, _, ok := strings.Cut(entry, "=")
			return ok && isWSLProxyKey(strings.TrimPrefix(strings.ToLower(key), "huncrow_wsl_"))
		})
	}
	guest := wslServerCommand(guestEnv, append([]string{launch.executable}, launch.spec.Command[1:]...))
	host := launch.env
	if launch.proxy != nil {
		host, guest = (wsl.ProxyEnvironment{Base: host, Effective: effective, Mode: mode}).Command(guest)
	}
	cmd := exec.Command(r.wslExe, wsl.ShellCommandArgs(r.wslDistro, linuxRoot, guest)...)
	cmd.Env = host
	return cmd
}

func wslProxyInput(env []string) []string {
	// WSL.exe runs with Windows key semantics. Fold proxy keys so a later
	// ServerSpec override wins even when it uses a different spelling.
	base := slices.Clone(env)
	for i, entry := range base {
		key, value, ok := strings.Cut(entry, "=")
		if key = strings.ToLower(key); ok && isWSLProxyKey(key) {
			base[i] = key + "=" + value
		}
	}
	return base
}

func isWSLProxyKey(key string) bool {
	switch key {
	case "http_proxy", "https_proxy", "all_proxy", "no_proxy":
		return true
	}
	return false
}

func lookWSLCommand(ctx context.Context, wslExe, distro string, env, command []string) (string, error) {
	if len(command) == 0 {
		return "", errors.New("lsp: empty server command")
	}
	bin := command[0]
	check := `command -v "$1"`
	if strings.HasPrefix(bin, "/") {
		check = `test -x "$1" && printf '%s\n' "$1"`
	}
	cmd := exec.CommandContext(ctx, wslExe, wsl.CommandArgs(distro, "", "sh", "-lc", check, "_", bin)...)
	cmd.Env = env
	hideConsole(cmd)
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("lsp: %q not found in WSL %s: %w", bin, distro, err)
	}
	resolved := strings.TrimSpace(string(out))
	if resolved == "" {
		return "", fmt.Errorf("lsp: %q not found in WSL %s", bin, distro)
	}
	return resolved, nil
}

func wslServerCommand(specEnv, command []string) []string {
	if len(specEnv) == 0 {
		return command
	}
	out := make([]string, 0, 1+len(specEnv)+len(command))
	out = append(out, "env")
	out = append(out, specEnv...)
	out = append(out, command...)
	return out
}

func resolveManagerRoot(rawRoot string, rt Runtime) (string, error) {
	if rt != nil && rt.IsRemote() {
		style := rt.PathStyle()
		if rawRoot == "" {
			return "", errors.New("lsp: empty remote workspace root")
		}
		cleaned := style.Clean(rawRoot)
		if !style.IsAbs(cleaned) {
			return "", fmt.Errorf("lsp: remote workspace root %q must be absolute", rawRoot)
		}
		return cleaned, nil
	}
	return filepath.Abs(rawRoot)
}
