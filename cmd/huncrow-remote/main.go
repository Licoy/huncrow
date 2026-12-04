package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"
)

func main() {
	// Never write diagnostic logs to stdout; stdout carries binary mux frames in stdio/proxy modes.
	log.SetOutput(os.Stderr)
	os.Exit(runCLI(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func runCLI(args []string, stdin io.ReadCloser, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printUsage(stderr)
		return 2
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	switch args[0] {
	case "version", "--version", "-v":
		_, _ = fmt.Fprintln(stdout, versionLine())
		return 0

	case "help", "-h", "--help":
		printUsage(stdout)
		return 0

	case "stdio":
		if err := runStdioCmd(ctx, args[1:], stdin, stdout, stderr); err != nil {
			_, _ = fmt.Fprintf(stderr, "huncrow-remote stdio: %v\n", err)
			return 1
		}
		return 0

	case "daemon":
		if err := runDaemonCmd(ctx, args[1:], stderr); err != nil {
			if errors.Is(err, errDaemonAlreadyRunning) {
				return 0
			}
			_, _ = fmt.Fprintf(stderr, "huncrow-remote daemon: %v\n", err)
			return 1
		}
		return 0

	case "proxy":
		if err := runProxyCmd(ctx, args[1:], stdin, stdout, stderr); err != nil {
			_, _ = fmt.Fprintf(stderr, "huncrow-remote proxy: %v\n", err)
			return 1
		}
		return 0

	default:
		_, _ = fmt.Fprintf(stderr, "huncrow-remote: unknown subcommand %q\n", args[0])
		printUsage(stderr)
		return 2
	}
}

func printUsage(w io.Writer) {
	_, _ = fmt.Fprintln(w, "Usage: huncrow-remote <version|stdio|daemon|proxy> [flags]")
	_, _ = fmt.Fprintln(w, "  version                                                     Print version and protocol info")
	_, _ = fmt.Fprintln(w, "  stdio  [--token <tok>] [--token-file <path>]                Serve a single session on stdin/stdout")
	_, _ = fmt.Fprintln(w, "  daemon --socket <path> --token-file <path> [--idle-timeout] Run persistent Unix socket daemon")
	_, _ = fmt.Fprintln(w, "  proxy  --socket <path> --token-file <path> [--idle-timeout] Bridge stdin/stdout to daemon socket")
}

func runStdioCmd(ctx context.Context, args []string, stdin io.ReadCloser, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("stdio", flag.ContinueOnError)
	fs.SetOutput(stderr)
	token := fs.String("token", "", "optional authentication token")
	tokenFile := fs.String("token-file", "", "optional path to token file")
	if err := fs.Parse(args); err != nil {
		return err
	}

	resolvedToken := strings.TrimSpace(*token)
	if resolvedToken == "" && *tokenFile != "" {
		data, err := os.ReadFile(*tokenFile)
		if err != nil {
			return fmt.Errorf("read token file: %w", err)
		}
		resolvedToken = strings.TrimSpace(string(data))
	}

	stdioCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	srv := newServer(serverOptions{
		Token:      resolvedToken,
		Version:    Version,
		SingleUse:  true,
		OnShutdown: cancel,
	})
	defer func() { _ = srv.Close() }()

	return srv.ServeConn(stdioCtx, &stdioRWC{r: stdin, w: stdout})
}

func runDaemonCmd(ctx context.Context, args []string, stderr io.Writer) error {
	fs := flag.NewFlagSet("daemon", flag.ContinueOnError)
	fs.SetOutput(stderr)
	socketPath := fs.String("socket", "", "Unix domain socket path")
	tokenFile := fs.String("token-file", "", "token file path")
	idleTimeout := fs.Duration("idle-timeout", defaultIdleTimeout, "idle exit timeout (0 exits immediately on disconnect)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	return runDaemon(ctx, daemonConfig{
		SocketPath:  *socketPath,
		TokenFile:   *tokenFile,
		IdleTimeout: *idleTimeout,
	})
}

func runProxyCmd(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("proxy", flag.ContinueOnError)
	fs.SetOutput(stderr)
	socketPath := fs.String("socket", "", "Unix domain socket path")
	tokenFile := fs.String("token-file", "", "token file path")
	idleTimeout := fs.Duration("idle-timeout", defaultIdleTimeout, "idle timeout passed if auto-starting daemon")
	if err := fs.Parse(args); err != nil {
		return err
	}
	return runProxy(ctx, proxyConfig{
		SocketPath:  *socketPath,
		TokenFile:   *tokenFile,
		IdleTimeout: *idleTimeout,
	}, stdin, stdout)
}

type stdioRWC struct {
	r io.ReadCloser
	w io.Writer
}

func (s *stdioRWC) Read(p []byte) (int, error)  { return s.r.Read(p) }
func (s *stdioRWC) Write(p []byte) (int, error) { return s.w.Write(p) }
func (s *stdioRWC) Close() error                { return s.r.Close() }
