package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/Licoy/huncrow/internal/remotessh"
)

func TestSignChecksumsRoundTripAndKeyMismatch(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	_, otherPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "mygo.json")
	cfgJSON := fmt.Sprintf(`{"version":"0.3.0","updates":{"github":"Licoy/huncrow","publicKey":%q}}`,
		base64.StdEncoding.EncodeToString(pub))
	if err := os.WriteFile(cfgPath, []byte(cfgJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	sumsPath := filepath.Join(dir, "SHA256SUMS")
	sumsData := []byte("e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855  huncrow-remote-0.3.0-linux-amd64.tar.gz\n")
	if err := os.WriteFile(sumsPath, sumsData, 0o644); err != nil {
		t.Fatal(err)
	}
	sigPath := filepath.Join(dir, "SHA256SUMS.sig")

	// Mismatched key must be rejected.
	if err := run(cfgPath, sumsPath, sigPath, base64.StdEncoding.EncodeToString(otherPriv)); err == nil {
		t.Fatal("expected error for mismatched private key")
	}

	// Matching key produces a signature accepted by remotessh.VerifyEd25519Signature.
	if err := run(cfgPath, sumsPath, sigPath, base64.StdEncoding.EncodeToString(priv)); err != nil {
		t.Fatalf("run() error = %v", err)
	}
	sigBytes, err := os.ReadFile(sigPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := remotessh.VerifyEd25519Signature(pub, sumsData, sigBytes); err != nil {
		t.Fatalf("VerifyEd25519Signature() error = %v", err)
	}
}
