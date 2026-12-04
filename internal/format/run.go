package format

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/Licoy/huncrow/internal/netproxy"
	"github.com/Licoy/huncrow/internal/settings"
)

// Job supplies the buffer and execution context for a formatter.
// Callers must synchronize shared access to Formatter and Env.
type Job struct {
	Name         string
	Formatter    settings.Formatter
	Path         string
	Workspace    string
	Text         string
	TabSize      int
	InsertSpaces bool
	Env          []string          // Host shell environment. WSL applies formatter overrides after its Linux login setup.
	Proxy        *netproxy.Service // Optional policy for launching the formatter.
	Remote       RemoteRunner      // Optional remote runner; when non-nil, Run delegates execution to it.
}

// RunError describes a failed formatter invocation.
type RunError struct {
	Name     string
	ExitCode int // -1 if no exit code was available.
	Stderr   string
	Err      error
}

func (e *RunError) Error() string {
	message := fmt.Sprintf("formatter %q", e.Name)
	if e.Err != nil {
		message += ": " + e.Err.Error()
	}
	if e.Stderr != "" {
		message += ": " + e.Stderr
	}
	return message
}

func (e *RunError) Unwrap() error { return e.Err }

// ErrEmptyOutput reports that a formatter erased non-whitespace input.
var ErrEmptyOutput = errors.New("formatter produced empty output")

const maxOutputSize = 64 << 20

var errOutputTooLarge = errors.New("formatter output exceeds 64 MiB")

// Run executes the formatter and returns the formatted UTF-8 text with LF line endings.
func Run(ctx context.Context, job Job) (text string, err error) {
	failure := RunError{Name: job.Name, ExitCode: -1}
	defer func() {
		if err != nil {
			text, failure.Err, err = "", err, &failure
		}
	}()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if field, err := job.Formatter.Validate(); err != nil {
		return "", fmt.Errorf("invalid %s: %w", field, err)
	}
	if job.Remote != nil {
		output, runErr := job.Remote.Run(ctx, job)
		if runErr != nil {
			if existing, ok := errors.AsType[*RunError](runErr); ok {
				failure = *existing
				if failure.Name == "" {
					failure.Name = job.Name
				}
				return "", failure.Err
			}
			return "", runErr
		}
		return normalizeOutput(job.Text, output)
	}
	target, err := runTarget(job, job.Formatter.Env)
	if err != nil {
		return "", err
	}
	var tempFile string
	if job.Formatter.Input == "file" {
		if target.filename() == "" {
			return "", errors.New("file input requires a filename")
		}
		dir, err := os.MkdirTemp("", "huncrow-format-")
		if err != nil {
			return "", err
		}
		defer func() {
			if cleanupErr := os.RemoveAll(dir); cleanupErr != nil {
				err = errors.Join(err, fmt.Errorf("remove formatter temporary directory: %w", cleanupErr))
			}
		}()
		tempFile = filepath.Join(dir, target.filename())
		if err := os.WriteFile(tempFile, []byte(job.Text), 0o600); err != nil {
			return "", err
		}
		target.file, err = target.toolPath(tempFile)
		if err != nil {
			return "", err
		}
	}
	output, err := runJob(ctx, target, job, tempFile, &failure)
	if err != nil {
		return "", err
	}
	return normalizeOutput(job.Text, output)
}

func runJob(ctx context.Context, target commandTarget, job Job, tempFile string, failure *RunError) (string, error) {
	args := target.expand(job)
	executable, err := target.resolve(ctx, args[0])
	if err != nil {
		return "", err
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	args[0] = executable
	cmd, diagnosticEnv, err := target.command(runCtx, job.Proxy, args)
	if err != nil {
		return "", err
	}
	if tempFile == "" {
		cmd.Stdin = strings.NewReader(job.Text)
	}
	stdout := limitedOutput{limit: maxOutputSize, discard: tempFile != "", cancel: cancel}
	failure.Stderr, err = cmd.capture(runCtx, &stdout, proxyStderrRedactor(diagnosticEnv))
	if cmd.ProcessState != nil {
		failure.ExitCode = cmd.ProcessState.ExitCode()
	}
	if err := ctx.Err(); err != nil {
		return "", errors.Join(err, cmd.cleanupErr)
	}
	if stdout.exceeded {
		return "", errors.Join(errOutputTooLarge, cmd.cleanupErr)
	}
	if err != nil {
		return "", err
	}
	if tempFile != "" {
		return readFormattedFile(tempFile)
	}
	return stdout.buf.String(), nil
}

func readFormattedFile(filename string) (string, error) {
	info, err := os.Lstat(filename)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("formatter output file is not a regular file")
	}
	if info.Size() > maxOutputSize {
		return "", errOutputTooLarge
	}
	file, err := os.Open(filename)
	if err != nil {
		return "", err
	}
	defer file.Close()
	out, err := io.ReadAll(io.LimitReader(file, maxOutputSize+1))
	if len(out) > maxOutputSize {
		return "", errOutputTooLarge
	}
	return string(out), err
}

func normalizeOutput(input, output string) (string, error) {
	if !utf8.ValidString(output) {
		return "", errors.New("formatter output is not valid UTF-8")
	}
	if output == "" && strings.TrimSpace(input) != "" {
		return "", ErrEmptyOutput
	}
	return strings.ReplaceAll(output, "\r\n", "\n"), nil
}

func (target commandTarget) expand(job Job) []string {
	replace := strings.NewReplacer(
		"${file}", target.file,
		"${fileBasename}", target.filename(),
		"${fileDirname}", target.dirname(),
		"${workspaceFolder}", target.workspace,
		"${tabSize}", strconv.Itoa(job.TabSize),
		"${insertSpaces}", strconv.FormatBool(job.InsertSpaces),
	)
	args := make([]string, len(job.Formatter.Command))
	for i, arg := range job.Formatter.Command {
		args[i] = replace.Replace(arg)
	}
	return args
}
