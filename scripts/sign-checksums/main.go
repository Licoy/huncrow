// Command sign-checksums signs a release SHA256SUMS manifest with the Ed25519
// key in MYGO_UPDATER_PRIVATE_KEY and verifies it against updates.publicKey in
// mygo.json.
package main

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/Licoy/huncrow/internal/remotessh"
)

func main() {
	configPath := flag.String("config", "mygo.json", "path to mygo.json")
	inPath := flag.String("in", "", "path to SHA256SUMS file to sign")
	outPath := flag.String("out", "", "path to output signature file (defaults to <in>.sig)")
	flag.Parse()

	if err := run(*configPath, *inPath, *outPath, os.Getenv("MYGO_UPDATER_PRIVATE_KEY")); err != nil {
		fmt.Fprintf(os.Stderr, "sign-checksums: %v\n", err)
		os.Exit(1)
	}
}

func run(configPath, inPath, outPath, rawPrivateKey string) error {
	if strings.TrimSpace(inPath) == "" {
		return errors.New("-in is required")
	}
	if strings.TrimSpace(outPath) == "" {
		outPath = inPath + ".sig"
	}
	privBytes, err := base64.StdEncoding.DecodeString(strings.TrimSpace(rawPrivateKey))
	if err != nil || len(privBytes) != ed25519.PrivateKeySize {
		return errors.New("MYGO_UPDATER_PRIVATE_KEY must be a base64-encoded 64-byte Ed25519 private key")
	}
	priv := ed25519.PrivateKey(privBytes)
	pub := priv.Public().(ed25519.PublicKey)

	cfgBytes, err := os.ReadFile(configPath)
	if err != nil {
		return fmt.Errorf("read config %s: %w", configPath, err)
	}
	relCfg, err := remotessh.ReleaseConfigFromAppConfig(cfgBytes)
	if err != nil {
		return fmt.Errorf("parse config %s: %w", configPath, err)
	}
	if len(relCfg.PublicKey) != ed25519.PublicKeySize {
		return fmt.Errorf("config %s is missing updates.publicKey", configPath)
	}
	if !pub.Equal(relCfg.PublicKey) {
		return errors.New("MYGO_UPDATER_PRIVATE_KEY does not match updates.publicKey in mygo.json")
	}

	sumsData, err := os.ReadFile(inPath)
	if err != nil {
		return fmt.Errorf("read %s: %w", inPath, err)
	}
	if _, err := remotessh.ParseSHA256Sums(sumsData); err != nil {
		return fmt.Errorf("validate %s: %w", inPath, err)
	}

	sig := ed25519.Sign(priv, sumsData)
	encoded := base64.StdEncoding.EncodeToString(sig) + "\n"
	if err := remotessh.VerifyEd25519Signature(relCfg.PublicKey, sumsData, []byte(encoded)); err != nil {
		return fmt.Errorf("self-verify signature: %w", err)
	}
	if err := os.WriteFile(outPath, []byte(encoded), 0o644); err != nil {
		return fmt.Errorf("write %s: %w", outPath, err)
	}
	return nil
}
