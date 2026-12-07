package lspinstall

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/Licoy/huncrow/internal/fsutil"
)

type nodeRuntime struct {
	path    string
	version string // Set for runtimes managed by the installer.
}

func (in *Installer) installNPM(ctx context.Context, path string, spec packageSpec, opts InstallOptions) (nodeRuntime, func(), error) {
	node := nodeRuntime{path: in.systemNode(ctx, spec.minNode)}
	if err := ctx.Err(); err != nil {
		return nodeRuntime{}, nil, err
	}
	runner, cli := node.path, ""
	if runner != "" {
		cli = npmCLI(runner)
	}
	release := func() {}
	if cli == "" {
		portable, unpin, err := in.acquirePortableNode(ctx, opts)
		if err != nil {
			return nodeRuntime{}, nil, err
		}
		release = unpin
		runner, cli = portable.path, npmCLI(portable.path)
		if cli == "" || !nodeAtLeast(portable.version, spec.minNode) {
			release()
			return nodeRuntime{}, nil, fmt.Errorf("%w: portable Node %s does not provide a compatible npm", ErrNeedsNode, portable.version)
		}
		if node.path == "" {
			node = portable
		}
	}
	opts.Progress(Progress{Stage: StageInstall})
	args := []string{cli, "install", "--prefix", path, "--no-audit", "--no-fund", "--ignore-scripts", "--omit=dev"}
	cmd := in.command(ctx, runner, append(args, spec.packages...)...)
	cmd.Dir = path
	env, err := opts.npmEnv(ctx, cmd.Environ(), path)
	if err != nil {
		release()
		return nodeRuntime{}, nil, err
	}
	cmd.Env = env
	if _, err := runCommand(ctx, cmd, opts.Proxy); err != nil {
		release()
		return nodeRuntime{}, nil, err
	}
	return node, release, nil
}

func (in *Installer) acquirePortableNode(ctx context.Context, opts InstallOptions) (nodeRuntime, func(), error) {
	spec, known := in.packages["node"]
	if !known {
		return nodeRuntime{}, nil, ErrNeedsNode
	}
	unlock, err := in.lock(ctx, "node")
	if err != nil {
		return nodeRuntime{}, nil, err
	}
	defer unlock()
	installed, err := in.installLocked(ctx, "node", spec, opts)
	if errors.Is(err, ErrUnsupported) {
		return nodeRuntime{}, nil, fmt.Errorf("%w: %w", ErrNeedsNode, err)
	}
	if err != nil {
		return nodeRuntime{}, nil, fmt.Errorf("install portable Node: %w", err)
	}
	in.mu.Lock()
	in.nodeUse[installed.Version]++
	in.mu.Unlock()
	unpin := func() {
		in.mu.Lock()
		defer in.mu.Unlock()
		in.nodeUse[installed.Version]--
		if in.nodeUse[installed.Version] == 0 {
			delete(in.nodeUse, installed.Version)
		}
	}
	return nodeRuntime{installed.Command[0], installed.Version}, unpin, nil
}

func (in *Installer) systemNode(ctx context.Context, minimum string) string {
	node, _ := in.systemNodeAndNPM(ctx, minimum)
	return node
}

func (in *Installer) systemNodeAndNPM(ctx context.Context, minimum string) (node, cli string) {
	path, version, npm := in.probeSystemNode(ctx)
	if path == "" || !nodeAtLeast(version, minimum) {
		return "", ""
	}
	return path, npm
}

func (in *Installer) probeSystemNode(ctx context.Context) (path, version, cli string) {
	if ctx.Err() != nil {
		return "", "", ""
	}
	in.nodeMu.Lock()
	defer in.nodeMu.Unlock()
	if in.nodeProbed {
		return in.nodePath, in.nodeVersion, in.nodeNPMCLI
	}
	node, err := in.lookPath("node")
	if err == nil && in.rootErr == nil {
		// An installer-managed Node may appear on PATH. Acquire it as a
		// dependency so cleanup cannot remove it during or after install.
		if within, _ := fsutil.Within(filepath.Join(in.root, "node"), node); within {
			node = ""
		}
	}
	if err == nil && node != "" {
		ver, cmdErr := runCommand(ctx, in.command(ctx, node, "--version"), nil)
		if cmdErr != nil {
			if ctx.Err() != nil {
				return "", "", ""
			}
			node = ""
		} else {
			version = ver
			cli = npmCLI(node)
		}
	} else {
		node = ""
	}
	in.nodePath = node
	in.nodeVersion = version
	in.nodeNPMCLI = cli
	in.nodeProbed = true
	return in.nodePath, in.nodeVersion, in.nodeNPMCLI
}

func nodeAtLeast(version, minimum string) bool {
	current, ok := parseNodeVersion(version)
	required, valid := parseNodeVersion(minimum)
	if !ok || !valid {
		return false
	}
	for i, part := range current {
		if part != required[i] {
			return part > required[i]
		}
	}
	return true
}

func parseNodeVersion(version string) ([3]uint64, bool) {
	parts := strings.Split(strings.TrimPrefix(strings.TrimSpace(version), "v"), ".")
	var parsed [3]uint64
	if len(parts) != len(parsed) {
		return parsed, false
	}
	for i, part := range parts {
		value, err := strconv.ParseUint(part, 10, 64)
		if err != nil {
			return parsed, false
		}
		parsed[i] = value
	}
	return parsed, true
}

func npmCLI(node string) string {
	dir := filepath.Dir(node)
	var dirs []string
	dirs = append(dirs, dir)
	if target, err := filepath.EvalSymlinks(node); err == nil && !fsutil.EqualPath(filepath.Dir(target), dir) {
		dirs = append(dirs, filepath.Dir(target))
	}
	for _, dir := range dirs {
		npmPath := filepath.Join("node_modules", "npm", "bin", "npm-cli.js")
		for _, candidate := range []string{filepath.Join(dir, npmPath), filepath.Join(dir, "..", "lib", npmPath)} {
			if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
				return candidate
			}
		}
		// Debian and similar distributions expose npm as a symlink to the JS
		// entry point, which may live outside the Node installation prefix.
		if target, err := filepath.EvalSymlinks(filepath.Join(dir, "npm")); err == nil && filepath.Base(target) == "npm-cli.js" {
			if info, err := os.Stat(target); err == nil && info.Mode().IsRegular() {
				return target
			}
		}
	}
	return ""
}
