// Command sign manages Ed25519 release signing keys and signs or verifies SHA256SUMS.sig.
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/emresimseeek/kura/internal/update"
)

const signingKeyEnv = "UPDATE_SIGNING_KEY"

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "sign:", err)
		os.Exit(1)
	}
}

func run(args []string, out, errOut io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: go run ./internal/update/sign <keygen|sign|verify|images> [flags]")
	}
	switch args[0] {
	case "keygen":
		return runKeygen(args[1:], out, errOut)
	case "sign":
		return runSign(args[1:], out)
	case "verify":
		return runVerify(args[1:], out)
	case "images":
		return runImages(args[1:], out)
	default:
		return fmt.Errorf("unknown subcommand %q (expected keygen, sign, verify, or images)", args[0])
	}
}

func runKeygen(args []string, out, errOut io.Writer) error {
	flags := flag.NewFlagSet("keygen", flag.ContinueOnError)
	flags.SetOutput(errOut)
	outPath := flags.String("out", "", "write private key (one line of base64) to this file with mode 0600")
	toStdout := flags.Bool("stdout", false, "write private key to stdout and public key to stderr")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("keygen takes no positional arguments")
	}
	if (*outPath == "") == !*toStdout {
		return errors.New("specify either --out FILE or --stdout")
	}

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	privLine := base64.StdEncoding.EncodeToString(priv.Seed()) + "\n"
	pubHex := hex.EncodeToString(pub)

	if *toStdout {
		if _, err := io.WriteString(out, privLine); err != nil {
			return err
		}
		fmt.Fprintf(errOut, "Public key (add to internal/update/keys.go): %s\n", pubHex)
		return nil
	}

	if _, err := os.Lstat(*outPath); err == nil {
		return fmt.Errorf("%s already exists; refusing to overwrite", *outPath)
	}
	f, err := os.OpenFile(*outPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.WriteString(f, privLine); err != nil {
		_ = f.Close()
		_ = os.Remove(*outPath)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(*outPath)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(*outPath)
		return err
	}
	fmt.Fprintf(out, "Private key written to %s (mode 0600; store in GitHub secret %s and delete locally).\n", *outPath, signingKeyEnv)
	fmt.Fprintf(out, "Public key (add to internal/update/keys.go): %s\n", pubHex)
	return nil
}

func runSign(args []string, out io.Writer) error {
	flags := flag.NewFlagSet("sign", flag.ContinueOnError)
	flags.SetOutput(out)
	ver := flags.String("version", "", "release version (e.g. 2.1.0)")
	sumsPath := flags.String("sums", "", "path to SHA256SUMS")
	sigPath := flags.String("out", "", "path to write SHA256SUMS.sig (defaults to <sums>.sig)")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *ver == "" || *sumsPath == "" {
		return errors.New("usage: sign --version X.Y.Z --sums SHA256SUMS [--out SHA256SUMS.sig]")
	}
	normVer := strings.TrimPrefix(strings.TrimSpace(*ver), "v")
	if !update.IsReleaseVersion(normVer) {
		return fmt.Errorf("invalid release version %q (expected X.Y.Z without pre-release)", *ver)
	}

	rawKey := strings.TrimSpace(os.Getenv(signingKeyEnv))
	if rawKey == "" {
		return fmt.Errorf("environment variable %s is empty", signingKeyEnv)
	}
	if strings.ContainsAny(rawKey, "\r\n") {
		return fmt.Errorf("%s must be a single line of base64", signingKeyEnv)
	}
	seed, err := base64.StdEncoding.DecodeString(rawKey)
	if err != nil || len(seed) != ed25519.SeedSize {
		return fmt.Errorf("%s must decode to a %d-byte Ed25519 seed", signingKeyEnv, ed25519.SeedSize)
	}
	priv := ed25519.NewKeyFromSeed(seed)

	sums, err := os.ReadFile(*sumsPath)
	if err != nil {
		return err
	}
	sig := ed25519.Sign(priv, update.CanonicalMessage(normVer, sums))

	dst := *sigPath
	if dst == "" {
		dst = *sumsPath + ".sig"
	}
	if err := os.WriteFile(dst, sig, 0o644); err != nil {
		return err
	}
	fmt.Fprintf(out, "Signed %s for version %s -> %s\n", *sumsPath, normVer, dst)
	return nil
}

func runVerify(args []string, out io.Writer) error {
	flags := flag.NewFlagSet("verify", flag.ContinueOnError)
	flags.SetOutput(out)
	ver := flags.String("version", "", "release version (e.g. 2.1.0)")
	sumsPath := flags.String("sums", "", "path to SHA256SUMS")
	sigPath := flags.String("sig", "", "path to SHA256SUMS.sig")
	pubHex := flags.String("pub", "", "hex-encoded Ed25519 public key")
	compiled := flags.Bool("compiled", false, "verify against the public keys compiled into internal/update")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *ver == "" || *sumsPath == "" || *sigPath == "" {
		return errors.New("usage: verify (--compiled | --pub HEX) --version X.Y.Z --sums SHA256SUMS --sig SHA256SUMS.sig")
	}
	if (*pubHex == "") == !*compiled {
		return errors.New("specify either --compiled or --pub HEX")
	}

	rawKeys := update.ReleasePublicKeys
	if !*compiled {
		rawKeys = []string{*pubHex}
	}
	keys, err := update.ParsePublicKeys(rawKeys)
	if err != nil {
		return err
	}
	sums, err := os.ReadFile(*sumsPath)
	if err != nil {
		return err
	}
	sig, err := os.ReadFile(*sigPath)
	if err != nil {
		return err
	}
	normVer := strings.TrimPrefix(strings.TrimSpace(*ver), "v")
	if err := update.VerifySumsSignature(normVer, sums, sig, keys); err != nil {
		return err
	}
	fmt.Fprintf(out, "Valid signature for version %s.\n", normVer)
	return nil
}

func runImages(args []string, out io.Writer) error {
	flags := flag.NewFlagSet("images", flag.ContinueOnError)
	flags.SetOutput(out)
	ver := flags.String("version", "", "release version (e.g. 2.4.2)")
	kuraDigest := flags.String("kura", "", "sha256:... digest of kura image")
	runnerDigest := flags.String("runner", "", "sha256:... digest of kura-runner image")
	builderDigest := flags.String("builder", "", "sha256:... digest of kura-builder image")
	notesPath := flags.String("notes", "", "path to release notes extracted from CHANGELOG.md")
	addedList := flags.String("added-migrations", "", "path to newline-separated list of newly added migration files")
	minChangeover := flags.String("min-changeover", "", "oldest version allowed to change over side by side")
	outPath := flags.String("out", "", "path to write images.json")
	appendSums := flags.String("append-sums", "", "append images.json checksum to this SHA256SUMS file")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *ver == "" || *outPath == "" {
		return errors.New("usage: images --version X.Y.Z --kura sha256:... --runner sha256:... --builder sha256:... [--notes FILE] [--added-migrations FILE] [--min-changeover X.Y.Z] --out images.json [--append-sums SHA256SUMS]")
	}
	var notes string
	if *notesPath != "" {
		raw, err := os.ReadFile(*notesPath)
		if err != nil {
			return err
		}
		notes = string(raw)
	}
	added := map[string]string{}
	if *addedList != "" {
		raw, err := os.ReadFile(*addedList)
		if err != nil {
			return err
		}
		for line := range strings.Lines(string(raw)) {
			p := strings.TrimSpace(line)
			if p == "" {
				continue
			}
			body, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			added[p] = string(body)
		}
	}
	needsApproval := update.DetectNeedsApproval(notes, added)
	m, err := update.BuildImageManifest(*ver, *kuraDigest, *runnerDigest, *builderDigest, needsApproval, *minChangeover)
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if err := os.WriteFile(*outPath, data, 0o644); err != nil {
		return err
	}
	if *appendSums != "" {
		if err := update.AppendImagesChecksum(*appendSums, data); err != nil {
			return err
		}
	}
	fmt.Fprintf(out, "Wrote %s for version %s (needs_approval=%t, min_changeover_version=%s)\n", *outPath, m.Version, m.NeedsApproval, m.MinChangeoverVersion)
	return nil
}
