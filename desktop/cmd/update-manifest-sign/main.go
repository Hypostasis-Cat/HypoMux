package main

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/storage"
)

const privateKeyEnvironment = "UPDATE_MANIFEST_ED25519_PRIVATE_KEY"

func main() {
	os.Exit(run(os.Args[1:], os.Stderr))
}

func run(args []string, stderr io.Writer) int {
	flags := flag.NewFlagSet("update-manifest-sign", flag.ContinueOnError)
	flags.SetOutput(stderr)
	inputPath := flags.String("input", "", "path to the exact manifest bytes to sign")
	outputPath := flags.String("output", "", "path for the raw Ed25519 signature")
	verificationKey := flags.String("verify-public-key", "", "base64 Ed25519 public key that must verify the signature")
	verifyOnly := flags.Bool("verify-only", false, "verify an existing signature without reading the private key")
	// Recognize help before a string option can consume it as its value.
	for _, arg := range args {
		if arg == "--" {
			break
		}
		switch arg {
		case "-h", "--h", "-help", "--help":
			flags.Usage()
			return 0
		}
	}
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if flags.NArg() != 0 {
		fmt.Fprintln(stderr, "unexpected positional arguments")
		return 2
	}
	if *inputPath == "" || *outputPath == "" {
		fmt.Fprintln(stderr, "both -input and -output are required")
		return 2
	}
	if *verifyOnly {
		if *verificationKey == "" {
			fmt.Fprintln(stderr, "-verify-public-key is required with -verify-only")
			return 2
		}
		if err := verifyManifestSignature(*inputPath, *outputPath, *verificationKey); err != nil {
			fmt.Fprintln(stderr, "verify update manifest signature:", err)
			return 1
		}
		return 0
	}
	if err := signManifest(*inputPath, *outputPath, os.Getenv(privateKeyEnvironment), *verificationKey); err != nil {
		fmt.Fprintln(stderr, "sign update manifest:", err)
		return 1
	}
	return 0
}

func signManifest(inputPath, outputPath, encodedPrivateKey, verificationKey string) error {
	privateKey, err := base64.StdEncoding.DecodeString(strings.TrimSpace(encodedPrivateKey))
	if err != nil || len(privateKey) != ed25519.PrivateKeySize {
		return errors.New("private key secret must be base64-encoded raw Ed25519 private key bytes")
	}
	manifest, err := os.ReadFile(inputPath)
	if err != nil {
		return fmt.Errorf("read manifest: %w", err)
	}
	signature := ed25519.Sign(ed25519.PrivateKey(privateKey), manifest)
	if verificationKey != "" {
		if err := verifySignature(manifest, signature, verificationKey); err != nil {
			return fmt.Errorf("verify signature before writing: %w", err)
		}
	}
	if output, err := os.Stat(outputPath); err == nil {
		input, err := os.Stat(inputPath)
		if err != nil {
			return fmt.Errorf("check manifest path: %w", err)
		}
		if os.SameFile(input, output) {
			return errors.New("signature output must be a different file from the manifest")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("check signature path: %w", err)
	}
	if err := storage.WriteFile(outputPath, signature, 0o600); err != nil {
		return fmt.Errorf("write signature: %w", err)
	}
	return nil
}

func verifyManifestSignature(inputPath string, signaturePath string, encodedPublicKey string) error {
	manifest, err := os.ReadFile(inputPath)
	if err != nil {
		return fmt.Errorf("read manifest: %w", err)
	}
	signature, err := os.ReadFile(signaturePath)
	if err != nil {
		return fmt.Errorf("read signature: %w", err)
	}
	return verifySignature(manifest, signature, encodedPublicKey)
}

func verifySignature(manifest, signature []byte, encodedPublicKey string) error {
	publicKey, err := base64.StdEncoding.DecodeString(strings.TrimSpace(encodedPublicKey))
	if err != nil || len(publicKey) != ed25519.PublicKeySize {
		return errors.New("verification key must be base64-encoded raw Ed25519 public key bytes")
	}
	if len(signature) != ed25519.SignatureSize || !ed25519.Verify(ed25519.PublicKey(publicKey), manifest, signature) {
		return errors.New("signature does not match the supplied public key and manifest")
	}
	return nil
}
