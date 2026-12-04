package remotessh

import (
	"bytes"
	"context"
	"errors"
	"os"
	"runtime"
	"strings"
	"testing"
)

func TestClassifyPrompt(t *testing.T) {
	tests := []struct {
		name            string
		raw             string
		wantKind        PromptKind
		wantHost        string
		wantKeyType     string
		wantFingerprint string
		wantKeyPath     string
		wantSecret      bool
	}{
		{
			name:            "host key ed25519",
			raw:             "The authenticity of host 'dev-box (10.0.0.5)' can't be established.\nED25519 key fingerprint is SHA256:47DEQpj8HBSa+/TImW+5JCeuQeRkm5NMpJWZG3hSuFU.\nAre you sure you want to continue connecting (yes/no/[fingerprint])? ",
			wantKind:        PromptHostKey,
			wantHost:        "dev-box (10.0.0.5)",
			wantKeyType:     "ED25519",
			wantFingerprint: "SHA256:47DEQpj8HBSa+/TImW+5JCeuQeRkm5NMpJWZG3hSuFU",
			wantSecret:      false,
		},
		{
			name:            "host key rsa md5",
			raw:             "The authenticity of host '[10.0.0.1]:2222 ([10.0.0.1]:2222)' can't be established.\nRSA key fingerprint is MD5:aa:bb:cc:dd.\nAre you sure you want to continue connecting (yes/no)? ",
			wantKind:        PromptHostKey,
			wantHost:        "[10.0.0.1]:2222 ([10.0.0.1]:2222)",
			wantKeyType:     "RSA",
			wantFingerprint: "MD5:aa:bb:cc:dd",
			wantSecret:      false,
		},
		{
			name:        "passphrase for key",
			raw:         "Enter passphrase for key '/Users/alice/.ssh/id_ed25519': ",
			wantKind:    PromptPassphrase,
			wantKeyPath: "/Users/alice/.ssh/id_ed25519",
			wantSecret:  true,
		},
		{
			name:       "password",
			raw:        "alice@10.0.0.5's password: ",
			wantKind:   PromptPassword,
			wantSecret: true,
		},
		{
			name:       "otp verification code",
			raw:        "Verification code: ",
			wantKind:   PromptOTP,
			wantSecret: true,
		},
		{
			name:       "otp one-time password wins over password",
			raw:        "One-time password (OATH) for `alice': ",
			wantKind:   PromptOTP,
			wantSecret: true,
		},
		{
			name:       "generic prompt",
			raw:        "Confirm user presence for key ED25519-SK",
			wantKind:   PromptGeneric,
			wantSecret: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := ClassifyPrompt(tc.raw)
			if got.Kind != tc.wantKind {
				t.Errorf("Kind = %q, want %q", got.Kind, tc.wantKind)
			}
			if got.Host != tc.wantHost {
				t.Errorf("Host = %q, want %q", got.Host, tc.wantHost)
			}
			if got.KeyType != tc.wantKeyType {
				t.Errorf("KeyType = %q, want %q", got.KeyType, tc.wantKeyType)
			}
			if got.Fingerprint != tc.wantFingerprint {
				t.Errorf("Fingerprint = %q, want %q", got.Fingerprint, tc.wantFingerprint)
			}
			if got.KeyPath != tc.wantKeyPath {
				t.Errorf("KeyPath = %q, want %q", got.KeyPath, tc.wantKeyPath)
			}
			if got.Secret != tc.wantSecret {
				t.Errorf("Secret = %v, want %v", got.Secret, tc.wantSecret)
			}
		})
	}
}

func TestRunAskPassFastPathWhenUnset(t *testing.T) {
	var buf bytes.Buffer
	code, handled := RunAskPass([]string{"Password:"}, func(string) string { return "" }, &buf)
	if handled || code != 0 || buf.Len() != 0 {
		t.Fatalf("RunAskPass unset = (%d, %v, %q), want (0, false, '')", code, handled, buf.String())
	}
}

func TestAskPassRoundTripAndSecretZeroing(t *testing.T) {
	secretBytes := []byte("super-secret-pass")
	var gotReq PromptRequest
	srv, err := NewAskPassServer(t.Context(), PrompterFunc(func(ctx context.Context, req PromptRequest) (PromptResponse, error) {
		gotReq = req
		if req.Kind == PromptHostKey {
			return PromptResponse{Approved: true}, nil
		}
		return PromptResponse{Approved: true, Value: secretBytes}, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	if runtime.GOOS != "windows" {
		info, err := os.Stat(srv.Addr())
		if err != nil {
			t.Fatalf("stat unix socket: %v", err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Errorf("socket perm = %o, want 0600", perm)
		}
	}

	envMap := envListToMap(srv.AskPassEnv("/path/to/huncrow"))
	if envMap["SSH_ASKPASS"] != "/path/to/huncrow" {
		t.Errorf("SSH_ASKPASS = %q", envMap["SSH_ASKPASS"])
	}
	if envMap["SSH_ASKPASS_REQUIRE"] != "force" {
		t.Errorf("SSH_ASKPASS_REQUIRE = %q", envMap["SSH_ASKPASS_REQUIRE"])
	}
	if envMap["DISPLAY"] != "huncrow:0" {
		t.Errorf("DISPLAY = %q", envMap["DISPLAY"])
	}
	if len(envMap[EnvAskPassToken]) != 64 {
		t.Errorf("token length = %d, want 64 hex chars", len(envMap[EnvAskPassToken]))
	}
	getenv := func(k string) string { return envMap[k] }

	// 1. Password roundtrip + secret buffer zeroing.
	var out bytes.Buffer
	code, ok := RunAskPass([]string{"alice@dev's password: "}, getenv, &out)
	if !ok || code != 0 {
		t.Fatalf("password RunAskPass = (%d, %v), want (0, true)", code, ok)
	}
	if out.String() != "super-secret-pass\n" {
		t.Fatalf("password stdout = %q, want %q", out.String(), "super-secret-pass\n")
	}
	if gotReq.Kind != PromptPassword {
		t.Errorf("gotReq.Kind = %q, want %q", gotReq.Kind, PromptPassword)
	}
	for i, b := range secretBytes {
		if b != 0 {
			t.Fatalf("secretBytes[%d] = %d, want zeroed", i, b)
		}
	}

	// 2. Host key confirmation defaults empty Value to "yes".
	out.Reset()
	prompt := "The authenticity of host 'dev (1.2.3.4)' can't be established.\nED25519 key fingerprint is SHA256:abc123.\nAre you sure you want to continue connecting (yes/no)? "
	code, ok = RunAskPass([]string{prompt}, getenv, &out)
	if !ok || code != 0 {
		t.Fatalf("hostkey RunAskPass = (%d, %v), want (0, true)", code, ok)
	}
	if out.String() != "yes\n" {
		t.Fatalf("hostkey stdout = %q, want yes\\n", out.String())
	}
	if gotReq.Kind != PromptHostKey || gotReq.Fingerprint != "SHA256:abc123" || gotReq.Host != "dev (1.2.3.4)" {
		t.Errorf("gotReq = %+v", gotReq)
	}
}

func TestAskPassRejectsBadTokenAndHandlesDeny(t *testing.T) {
	called := false
	srv, err := NewAskPassServer(t.Context(), PrompterFunc(func(ctx context.Context, req PromptRequest) (PromptResponse, error) {
		called = true
		return PromptResponse{Approved: false}, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	envMap := envListToMap(srv.AskPassEnv("/bin/huncrow"))

	// Wrong token must be rejected without calling prompter.
	var out bytes.Buffer
	code, ok := RunAskPass([]string{"Password:"}, func(k string) string {
		if k == EnvAskPassToken {
			return strings.Repeat("0", 64)
		}
		return envMap[k]
	}, &out)
	if !ok || code != 1 || out.Len() != 0 {
		t.Fatalf("bad token RunAskPass = (%d, %v, %q), want (1, true, '')", code, ok, out.String())
	}
	if called {
		t.Fatal("prompter must not be called for invalid token")
	}

	// Valid token + user denial -> exit 1 and UserCanceled() == true.
	code, ok = RunAskPass([]string{"Password:"}, func(k string) string { return envMap[k] }, &out)
	if !ok || code != 1 || out.Len() != 0 {
		t.Fatalf("denied RunAskPass = (%d, %v, %q), want (1, true, '')", code, ok, out.String())
	}
	if !called || !srv.UserCanceled() {
		t.Fatalf("called=%v, UserCanceled=%v, want true, true", called, srv.UserCanceled())
	}
}

func TestAskPassCloseCancelsInFlightPrompt(t *testing.T) {
	started := make(chan struct{})
	promptErr := make(chan error, 1)
	srv, err := NewAskPassServer(t.Context(), PrompterFunc(func(ctx context.Context, req PromptRequest) (PromptResponse, error) {
		close(started)
		<-ctx.Done()
		promptErr <- ctx.Err()
		return PromptResponse{}, ctx.Err()
	}))
	if err != nil {
		t.Fatal(err)
	}
	envMap := envListToMap(srv.AskPassEnv("/bin/huncrow"))

	done := make(chan int, 1)
	go func() {
		var out bytes.Buffer
		code, _ := RunAskPass([]string{"Password:"}, func(k string) string { return envMap[k] }, &out)
		done <- code
	}()

	<-started
	if err := srv.Close(); err != nil {
		t.Fatalf("Close() = %v", err)
	}
	if err := <-promptErr; !errors.Is(err, context.Canceled) {
		t.Fatalf("prompt ctx err = %v, want context.Canceled", err)
	}
	if code := <-done; code != 1 {
		t.Fatalf("canceled RunAskPass exit = %d, want 1", code)
	}

	// On Unix, temp socket path must be removed on Close().
	if runtime.GOOS != "windows" {
		if _, err := os.Stat(srv.Addr()); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("socket file still exists after Close(): %v", err)
		}
	}
}

func envListToMap(env []string) map[string]string {
	m := make(map[string]string, len(env))
	for _, entry := range env {
		if k, v, ok := strings.Cut(entry, "="); ok {
			m[k] = v
		}
	}
	return m
}
