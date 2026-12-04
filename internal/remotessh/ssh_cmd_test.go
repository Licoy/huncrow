package remotessh

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestMain lets the compiled test binary double as a fake `ssh` executable
// and as an `SSH_ASKPASS` helper subprocess when invoked with helper env vars.
func TestMain(m *testing.M) {
	if os.Getenv("HUNCROW_MOCK_SSH_HELPER") == "1" {
		os.Exit(runMockSSHHelper(os.Args[1:]))
	}
	if code, ok := RunAskPass(os.Args[1:], os.Getenv, os.Stdout); ok {
		os.Exit(code)
	}
	os.Exit(m.Run())
}

// runMockSSHHelper simulates OpenSSH behavior for ssh_cmd_test.go and bootstrap_test.go.
func runMockSSHHelper(args []string) int {
	// Record invoked args if requested.
	if logFile := os.Getenv("MOCK_SSH_ARGS_LOG"); logFile != "" {
		_ = os.WriteFile(logFile, []byte(strings.Join(args, "\n")), 0o600)
	}

	// Optional simulated AskPass prompt(s), separated by "||".
	if prompts := os.Getenv("MOCK_SSH_ASKPASS_PROMPTS"); prompts != "" {
		askPass := os.Getenv("SSH_ASKPASS")
		if askPass == "" {
			fmt.Fprintln(os.Stderr, "Permission denied (publickey,password).")
			return 255
		}
		var answers []string
		for _, p := range strings.Split(prompts, "||") {
			cmd := exec.Command(askPass, p)
			cmd.Env = mergeEnv(os.Environ(), nil, []string{"HUNCROW_MOCK_SSH_HELPER"})
			out, err := cmd.Output()
			if err != nil {
				if strings.Contains(strings.ToLower(p), "authenticity of host") {
					fmt.Fprintln(os.Stderr, "Host key verification failed.")
				} else {
					fmt.Fprintln(os.Stderr, "Permission denied, please try again.")
				}
				return 255
			}
			answers = append(answers, strings.TrimSpace(string(out)))
		}
		if ansFile := os.Getenv("MOCK_SSH_ASKPASS_OUT"); ansFile != "" {
			_ = os.WriteFile(ansFile, []byte(strings.Join(answers, "\n")), 0o600)
		}
	}

	switch os.Getenv("MOCK_SSH_MODE") {
	case "host_key_changed":
		fmt.Fprintln(os.Stderr, "@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@")
		fmt.Fprintln(os.Stderr, "@    WARNING: REMOTE HOST IDENTIFICATION HAS CHANGED!     @")
		fmt.Fprintln(os.Stderr, "@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@")
		fmt.Fprintln(os.Stderr, "Offending ED25519 key in /Users/test/.ssh/known_hosts:1")
		fmt.Fprintln(os.Stderr, "Host key verification failed.")
		return 255
	case "auth_failed":
		fmt.Fprintln(os.Stderr, "alice@10.0.0.5: Permission denied (publickey,password).")
		return 255
	case "leak_token":
		fmt.Fprintf(os.Stderr, "debug token=%s proxy=http://user:supersecretpass@proxy.local:8080\n", os.Getenv(EnvAskPassToken))
		fmt.Fprintln(os.Stderr, "ssh: connect to host 10.0.0.5 port 22: Connection refused")
		return 255
	case "hang":
		// Spawn a sleeping child process to verify process-group termination cleans up children too.
		if runtime.GOOS != "windows" {
			child := exec.Command("/bin/sh", "-c", "sleep 60")
			_ = child.Start()
		}
		time.Sleep(60 * time.Second)
		return 0
	case "echo_stdin":
		_, _ = io.Copy(os.Stdout, os.Stdin)
		return 0
	case "exec_sh":
		// Extract remoteCmd after "-- <host> <remoteCmd>".
		remoteCmd := extractMockRemoteCmd(args)
		if remoteCmd == "" {
			fmt.Fprintln(os.Stderr, "mock ssh: missing remote command")
			return 2
		}
		shCmd := exec.Command("/bin/sh", "-c", remoteCmd)
		shCmd.Stdin = os.Stdin
		shCmd.Stdout = os.Stdout
		shCmd.Stderr = os.Stderr
		if os.Getenv("MOCK_SSH_CORRUPT_UPLOAD") == "1" && strings.Contains(remoteCmd, "cat > ") {
			// Corrupt stdin stream to trigger remote SHA-256 mismatch detection.
			data, _ := io.ReadAll(os.Stdin)
			if len(data) > 0 {
				data[0] ^= 0xff
			} else {
				data = []byte("corrupted")
			}
			shCmd.Stdin = bytes.NewReader(data)
		}
		env := os.Environ()
		if fakeHome := os.Getenv("MOCK_REMOTE_HOME"); fakeHome != "" {
			env = mergeEnv(env, []string{"HOME=" + fakeHome}, nil)
		}
		shCmd.Env = env
		if err := shCmd.Run(); err != nil {
			if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
				return exitErr.ExitCode()
			}
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		return 0
	default:
		remoteCmd := extractMockRemoteCmd(args)
		fmt.Fprint(os.Stdout, remoteCmd)
		return 0
	}
}

func extractMockRemoteCmd(args []string) string {
	for i := 0; i < len(args); i++ {
		if args[i] == "--" {
			if i+2 < len(args) {
				return args[i+2]
			}
			return ""
		}
	}
	return ""
}

func mockSSHCommandOptions(t *testing.T, extraEnv ...string) CommandOptions {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	env := mergeEnv(os.Environ(), append([]string{"HUNCROW_MOCK_SSH_HELPER=1"}, extraEnv...), nil)
	return CommandOptions{
		SSHPath:    exe,
		AskPassExe: exe,
		Target:     HostTarget{Host: "test-host", User: "alice", Port: 2222},
		Env:        env,
	}
}

func TestBuildSSHArgsHardening(t *testing.T) {
	args, err := BuildSSHArgs(CommandOptions{
		Target: HostTarget{
			Host:         "10.0.0.5",
			User:         "alice",
			Port:         2222,
			IdentityFile: "/home/alice/.ssh/id_ed25519",
			ProxyJump:    "bastion",
		},
		ConfigFile:        "/tmp/custom_ssh_config",
		ConnectTimeout:    20,
		KeepAliveInterval: 10,
	}, "echo 'hi'")
	if err != nil {
		t.Fatalf("BuildSSHArgs() error = %v", err)
	}

	joined := strings.Join(args, " ")
	if strings.Contains(joined, "StrictHostKeyChecking=no") {
		t.Fatalf("BuildSSHArgs MUST NEVER pass StrictHostKeyChecking=no: %v", args)
	}

	want := []string{
		"-T",
		"-o", "BatchMode=no",
		"-o", "StrictHostKeyChecking=ask",
		"-o", "ServerAliveInterval=10",
		"-o", "ServerAliveCountMax=3",
		"-o", "ConnectTimeout=20",
		"-F", "/tmp/custom_ssh_config",
		"-i", "/home/alice/.ssh/id_ed25519",
		"-J", "bastion",
		"-p", "2222",
		"-l", "alice",
		"--", "10.0.0.5", "echo 'hi'",
	}
	if !slices.Equal(args, want) {
		t.Fatalf("BuildSSHArgs() =\n%q\nwant:\n%q", args, want)
	}

	// Defaults when timeouts omitted.
	defArgs, err := BuildSSHArgs(CommandOptions{Target: HostTarget{Host: "dev"}}, "")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(defArgs, "ConnectTimeout=15") || !slices.Contains(defArgs, "ServerAliveInterval=15") {
		t.Errorf("default timeouts missing: %v", defArgs)
	}

	// Reject option injection in host.
	if _, err := BuildSSHArgs(CommandOptions{Target: HostTarget{Host: "-oStrictHostKeyChecking=no"}}, ""); err == nil {
		t.Fatal("expected error for host starting with '-'")
	}
}

func TestShellQuote(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", "''"},
		{"simple", "'simple'"},
		{"with space", "'with space'"},
		{"a'b'c", `'a'\''b'\''c'`},
		{"$(rm -rf /); `id`", "'$(rm -rf /); `id`'"},
	}
	for _, tc := range cases {
		if got := ShellQuote(tc.in); got != tc.want {
			t.Errorf("ShellQuote(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestClassifySSHError(t *testing.T) {
	dummyExit := errors.New("exit status 255")
	cases := []struct {
		name   string
		stderr string
		ctxErr error
		want   error
	}{
		{"host key changed", "WARNING: REMOTE HOST IDENTIFICATION HAS CHANGED!\nHost key verification failed.", nil, ErrHostKeyChanged},
		{"auth failed", "alice@host: Permission denied (publickey,password).", nil, ErrAuthFailed},
		{"connection refused", "ssh: connect to host 10.0.0.1 port 22: Connection refused", nil, ErrConnectionRefused},
		{"timeout stderr", "ssh: connect to host 10.0.0.1 port 22: Connection timed out", nil, ErrTimeout},
		{"timeout ctx", "", context.DeadlineExceeded, ErrTimeout},
		{"dns", "ssh: Could not resolve hostname bad.invalid: nodename nor servname provided", nil, ErrDNS},
		{"canceled ctx", "", context.Canceled, ErrCanceled},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ClassifySSHError(tc.stderr, dummyExit, tc.ctxErr)
			if !errors.Is(err, tc.want) {
				t.Errorf("ClassifySSHError() = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestFindSSHNotFound(t *testing.T) {
	_, err := FindSSH("", []string{"PATH=" + t.TempDir()})
	if runtime.GOOS != "windows" && !errors.Is(err, ErrSSHNotFound) {
		t.Fatalf("FindSSH on empty PATH = %v, want ErrSSHNotFound", err)
	}
	_, err = FindSSH(filepath.Join(t.TempDir(), "missing-ssh"), nil)
	if !errors.Is(err, ErrSSHNotFound) {
		t.Fatalf("FindSSH custom missing = %v, want ErrSSHNotFound", err)
	}
}

func TestRunSSHSubprocessHostKeyChangedAndRedaction(t *testing.T) {
	// 1. Host key changed classification.
	opts := mockSSHCommandOptions(t, "MOCK_SSH_MODE=host_key_changed")
	_, err := RunSSH(t.Context(), opts, "true", nil)
	if !errors.Is(err, ErrHostKeyChanged) {
		t.Fatalf("RunSSH host_key_changed = %v, want ErrHostKeyChanged", err)
	}

	// 2. Redaction of AskPass token and proxy credentials in stderr.
	opts = mockSSHCommandOptions(t,
		"MOCK_SSH_MODE=leak_token",
		"HTTPS_PROXY=http://user:supersecretpass@proxy.local:8080",
	)
	opts.Prompter = PrompterFunc(func(context.Context, PromptRequest) (PromptResponse, error) {
		return PromptResponse{Approved: false}, nil
	})
	res, err := RunSSH(t.Context(), opts, "true", nil)
	if !errors.Is(err, ErrConnectionRefused) {
		t.Fatalf("RunSSH leak_token err = %v, want ErrConnectionRefused", err)
	}
	if strings.Contains(res.Stderr, "supersecretpass") || strings.Contains(err.Error(), "supersecretpass") {
		t.Fatalf("proxy password leaked in stderr/error: stderr=%q err=%v", res.Stderr, err)
	}
	if !strings.Contains(res.Stderr, redactedText) {
		t.Fatalf("expected redaction marker in stderr=%q", res.Stderr)
	}
}

func TestRunSSHAskPassEndToEnd(t *testing.T) {
	ansFile := filepath.Join(t.TempDir(), "answers.txt")
	hostKeyPrompt := "The authenticity of host 'test-host (10.0.0.5)' can't be established.\nED25519 key fingerprint is SHA256:testfp.\nAre you sure you want to continue connecting (yes/no)? "
	passPrompt := "alice@test-host's password: "

	var seenKinds []PromptKind
	opts := mockSSHCommandOptions(t,
		"MOCK_SSH_ASKPASS_PROMPTS="+hostKeyPrompt+"||"+passPrompt,
		"MOCK_SSH_ASKPASS_OUT="+ansFile,
	)
	opts.Prompter = PrompterFunc(func(ctx context.Context, req PromptRequest) (PromptResponse, error) {
		seenKinds = append(seenKinds, req.Kind)
		switch req.Kind {
		case PromptHostKey:
			return PromptResponse{Approved: true}, nil
		case PromptPassword:
			return PromptResponse{Approved: true, Value: []byte("hunter2")}, nil
		default:
			return PromptResponse{Approved: false}, nil
		}
	})

	res, err := RunSSH(t.Context(), opts, "hello-world", nil)
	if err != nil {
		t.Fatalf("RunSSH askpass error = %v (stderr=%q)", err, res.Stderr)
	}
	if string(res.Stdout) != "hello-world" {
		t.Fatalf("stdout = %q, want hello-world", string(res.Stdout))
	}
	if !slices.Equal(seenKinds, []PromptKind{PromptHostKey, PromptPassword}) {
		t.Fatalf("seenKinds = %v, want [host_key password]", seenKinds)
	}
	ansBytes, err := os.ReadFile(ansFile)
	if err != nil {
		t.Fatal(err)
	}
	if string(ansBytes) != "yes\nhunter2" {
		t.Fatalf("askpass answers = %q, want %q", string(ansBytes), "yes\nhunter2")
	}

	// User denying host key prompt must classify as ErrCanceled (not ErrHostKeyChanged).
	optsDeny := mockSSHCommandOptions(t, "MOCK_SSH_ASKPASS_PROMPTS="+hostKeyPrompt)
	optsDeny.Prompter = PrompterFunc(func(context.Context, PromptRequest) (PromptResponse, error) {
		return PromptResponse{Approved: false}, nil
	})
	_, err = RunSSH(t.Context(), optsDeny, "true", nil)
	if !errors.Is(err, ErrCanceled) {
		t.Fatalf("denied host key prompt err = %v, want ErrCanceled", err)
	}
}

func TestStartSSHStreamingAndCancellation(t *testing.T) {
	// 1. Bidirectional streaming via Process.
	opts := mockSSHCommandOptions(t, "MOCK_SSH_MODE=echo_stdin")
	proc, err := StartSSH(t.Context(), opts, "ignored")
	if err != nil {
		t.Fatal(err)
	}
	payload := []byte("streamed payload bytes\n")
	if _, err := proc.Write(payload); err != nil {
		t.Fatal(err)
	}
	if err := proc.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(proc)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("echoed = %q, want %q", got, payload)
	}
	if err := proc.Wait(); err != nil {
		t.Fatalf("Wait() = %v", err)
	}
	if err := proc.Close(); err != nil {
		t.Fatalf("Close() = %v", err)
	}

	// 2. Context cancellation kills hanging process promptly.
	ctx, cancel := context.WithCancel(t.Context())
	hangOpts := mockSSHCommandOptions(t, "MOCK_SSH_MODE=hang")
	start := time.Now()
	go func() {
		time.Sleep(100 * time.Millisecond)
		cancel()
	}()
	_, err = RunSSH(ctx, hangOpts, "sleep 60", nil)
	if !errors.Is(err, ErrCanceled) {
		t.Fatalf("canceled RunSSH err = %v, want ErrCanceled", err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("cancellation took too long: %v", elapsed)
	}
}
