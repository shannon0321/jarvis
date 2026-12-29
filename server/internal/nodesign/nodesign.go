// Package nodesign signs the resident node's own program on a Mac with a code signing certificate of that Mac, under a
// fixed identifier: one node-signing.json names, else one the Mac makes for itself
// (AGENTS/operations/mac-node-signing.md).
//
// Go's linker signs darwin builds ad hoc and names them a.out. macOS privacy permissions (TCC: Full Disk Access,
// Accessibility, Documents, ...) remember a program by its designated requirement, which for ad-hoc code is the cdhash
// of that one build: every node update was a program TCC had never seen, and the owner granted everything again. A
// certificate's signature has a designated requirement made of the identifier and the certificate, which every build
// signed the same way meets. Re-signing ad hoc under a fixed identifier changes the name alone: the requirement stays
// the cdhash.
package nodesign

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/identity"
)

// File is the setting in the data directory (~/.persona/node-signing.json). Without it a Mac signs with the certificate
// it makes for itself (local.go); {"off": true} signs nothing.
const File = "node-signing.json"

// Config is that file.
type Config struct {
	// Identity is the certificate codesign signs with: its name as `security find-identity -v -p codesigning` prints
	// it (between the quotes), or its SHA-1. Its private key is in the login keychain.
	Identity string `json:"identity"`
	// Identifier is the code signing identifier; empty is DefaultIdentifier of the program.
	Identifier string `json:"identifier,omitempty"`
	// Off signs nothing: builds run with the signature they come with.
	Off bool `json:"off,omitempty"`
	// keychain and password are set for the certificate this Mac made for itself: codesign looks for it there alone.
	keychain, password string
}

var (
	identifierShape = lazyre.New(`^[A-Za-z0-9][A-Za-z0-9.-]{0,127}$`)
	sha1Shape       = lazyre.New(`^[0-9A-Fa-f]{40}$`)
)

// DefaultIdentifier is the identifier a program is signed under when the setting names none: com.shannon0321.jarvis.personad,
// com.shannon0321.jarvis.persona-node.
func DefaultIdentifier(program string) string {
	if program == "" {
		program = "personad"
	}
	return "com.shannon0321.jarvis." + program
}

// Path is this computer's setting file.
func Path() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(identity.DataDir(home), File)
}

// Load reads the setting at path. No file is the zero Config.
func Load(path string) (Config, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Config{}, nil
	}
	if err != nil {
		return Config{}, err
	}
	var c Config
	if err := json.Unmarshal(b, &c); err != nil {
		return Config{}, fmt.Errorf("%s: %w", path, err)
	}
	c.Identity, c.Identifier = strings.TrimSpace(c.Identity), strings.TrimSpace(c.Identifier)
	if err := c.check(); err != nil {
		return Config{}, fmt.Errorf("%s: %w", path, err)
	}
	return c, nil
}

// check refuses what cannot go into a code requirement as it is written: a quote, a backslash or a control character
// in the certificate's name, an identifier that is not a bundle-identifier-like name, ad hoc ("-") as the certificate.
func (c Config) check() error {
	switch {
	case c.Off:
		return nil
	case c.Identity == "":
		return errors.New(`"identity" is empty: the certificate's name as security find-identity -v -p codesigning prints it, or its SHA-1`)
	case c.Identity == "-":
		return errors.New(`"identity" "-" is ad hoc, whose designated requirement is the build's cdhash: name a certificate`)
	case len(c.Identity) > 256 || strings.ContainsAny(c.Identity, "\"\\") || strings.ContainsFunc(c.Identity, func(r rune) bool { return r < 0x20 || r == 0x7f }):
		return fmt.Errorf(`"identity" %q is not a certificate name codesign takes`, c.Identity)
	case c.Identifier != "" && !identifierShape.MatchString(c.Identifier):
		return fmt.Errorf(`"identifier" %q: letters, digits, dots and hyphens, like com.shannon0321.jarvis.personad`, c.Identifier)
	}
	return nil
}

// Signer signs files as one Config says, with /usr/bin/codesign.
type Signer struct {
	identity, identifier string
	// keychain and password are those of the certificate this Mac made for itself; empty for a named one, whose key is in
	// the login keychain.
	keychain, password string
	// codesign runs codesign with args for at most timeout, security runs /usr/bin/security; variables for tests.
	codesign func(ctx context.Context, timeout time.Duration, args ...string) ([]byte, error)
	security func(ctx context.Context, args ...string) ([]byte, error)
}

const (
	// signTimeout bounds a codesign invocation waiting for a keychain dialog.
	signTimeout = 15 * time.Second
	// verifyTimeout bounds one check of a signature (it hashes the whole file).
	verifyTimeout = 20 * time.Second
)

// New is the signer c sets up for program, nil when it sets up none or this is not a Mac.
func New(c Config, program string) *Signer {
	if c.Off || c.Identity == "" || runtime.GOOS != "darwin" {
		return nil
	}
	return newSigner(c, program, runCodesign)
}

// Current is what this computer signs with: node-signing.json, and without one the certificate this Mac made for itself,
// made now when there is none. The zero Config off a Mac, and when the file says off.
func Current() (Config, error) {
	if runtime.GOOS != "darwin" {
		return Config{}, nil
	}
	home, _ := os.UserHomeDir()
	return current(Path(), identity.DataDir(home))
}

func current(path, dataDir string) (Config, error) {
	c, err := Load(path)
	switch {
	case err != nil || c.Off:
		return Config{}, err
	case c != (Config{}):
		return c, nil
	}
	if c, err = localIdentity(dataDir); err != nil {
		return Config{}, fmt.Errorf("this Mac's own certificate: %w", err)
	}
	return c, nil
}

// Resident is the signer the resident node signs program with (Current), nil when this computer signs nothing.
func Resident(program string) (*Signer, error) {
	c, err := Current()
	if err != nil {
		return nil, err
	}
	return New(c, program), nil
}

func newSigner(c Config, program string, run func(context.Context, time.Duration, ...string) ([]byte, error)) *Signer {
	id := c.Identifier
	if id == "" {
		id = DefaultIdentifier(program)
	}
	return &Signer{identity: c.Identity, identifier: id, keychain: c.keychain, password: c.password, codesign: run, security: runSecurity}
}

// Identifier is the identifier builds are signed under.
func (s *Signer) Identifier() string { return s.identifier }

// Requirement is what a file signed as configured meets: the identifier, and the certificate by its name or SHA-1.
// It names no anchor, so a certificate of any issuer can be configured.
func (s *Signer) Requirement() string {
	return `identifier "` + s.identifier + `" and ` + s.leaf()
}

func (s *Signer) leaf() string {
	leaf := `certificate leaf[subject.CN] = "` + s.identity + `"`
	if sha1Shape.MatchString(s.identity) {
		leaf = `certificate leaf = H"` + strings.ToLower(s.identity) + `"`
	}
	return leaf
}

// Meets says whether path has a valid signature that meets Requirement.
func (s *Signer) Meets(ctx context.Context, path string) bool {
	return s.satisfies(ctx, path, s.Requirement()) == nil
}

// Sign signs path with the certificate under the identifier, and checks the result meets Requirement. path must be a
// file nothing has run yet: macOS keeps what it read of a running program's signature.
func (s *Signer) Sign(ctx context.Context, path string) error {
	args := []string{"--force", "--sign", s.identity, "--identifier", s.identifier, "--timestamp=none"}
	if s.keychain != "" {
		release, err := s.useKeychain(ctx)
		if err != nil {
			return err
		}
		defer release()
		// The designated requirement is written, not left to what this macOS would derive: permissions follow it.
		args = append(args, "--keychain", s.keychain, "--requirements", "=designated => "+s.Requirement())
	}
	if out, err := s.codesign(ctx, signTimeout, append(args, path)...); err != nil {
		return explain("codesign with the certificate", out, err)
	}
	if err := s.satisfies(ctx, path, s.Requirement()); err != nil {
		return fmt.Errorf("%w (write the certificate's whole name as security find-identity -v -p codesigning prints it, or its SHA-1)", err)
	}
	return nil
}

// Keeps preserves a verified release signature when no named identity overrides it.
func (s *Signer) Keeps(ctx context.Context, path string) bool {
	return s.keychain != "" && s.certificateSigned(ctx, path)
}

// Accepts keeps a verified publisher signature. A node signed by this
// certificate under a different identifier still needs the configured name.
func (s *Signer) Accepts(ctx context.Context, path string) bool {
	return s.Meets(ctx, path) || s.certificateSigned(ctx, path) && s.satisfies(ctx, path, s.leaf()) != nil
}

// certificateSigned checks a publisher's signature before preserving it.
func (s *Signer) certificateSigned(ctx context.Context, path string) bool {
	req, err := s.designated(ctx, path)
	if err != nil || req == "" {
		return false
	}
	_, err = s.codesign(ctx, verifyTimeout, "--verify", "--strict", path)
	return err == nil
}

// CheckUpdate checks the candidate against the identity macOS saw at launch.
// A same-PID exec can keep the predecessor's TCC attribution.
func (s *Signer) CheckUpdate(ctx context.Context, installed, candidate string) error {
	req, err := s.designated(ctx, installed)
	if err != nil || req == "" {
		return err
	}
	if err := s.satisfies(ctx, candidate, req); err != nil {
		return fmt.Errorf("the update changes the node's signing identity and needs a fresh launch: %w", err)
	}
	return nil
}

// designated returns a certificate-backed requirement. Linker signatures have
// only a per-build hash, so the first certificate must establish an identity.
func (s *Signer) designated(ctx context.Context, path string) (string, error) {
	out, err := s.codesign(ctx, verifyTimeout, "-d", "-r-", path)
	if err != nil {
		return "", explain("read the designated requirement", out, err)
	}
	for line := range strings.Lines(string(out)) {
		if req, ok := strings.CutPrefix(line, "designated => "); ok {
			if strings.HasPrefix(req, "identifier ") && strings.Contains(req, "certificate") && !strings.Contains(req, "cdhash") {
				return strings.TrimSpace(req), nil
			}
		}
	}
	return "", nil
}

func (s *Signer) satisfies(ctx context.Context, path, requirement string) error {
	out, err := s.codesign(ctx, verifyTimeout, "--verify", "--strict", "-R", "="+requirement, path)
	if err != nil {
		return explain("codesign --verify -R '"+requirement+"'", out, err)
	}
	return nil
}

// explain is a failed codesign run, with what to do about the failures that have a known cause.
func explain(what string, out []byte, err error) error {
	text := strings.Join(strings.Fields(string(out)), " ")
	if text == "" {
		text = err.Error()
	} else {
		text += " (" + err.Error() + ")"
	}
	switch {
	case strings.Contains(text, "errSecInternalComponent") || strings.Contains(text, "User interaction is not allowed"):
		text += ": codesign cannot use the key; a named certificate's login keychain is not open to this process unless the node runs as the launchd agent of the logged-in user (gui/<uid>)"
	case strings.Contains(text, "no identity found") || strings.Contains(text, "ambiguous"):
		text += ": security find-identity -v -p codesigning lists the certificates this keychain can sign with"
	case errors.Is(err, context.DeadlineExceeded):
		text += ": a keychain dialog may be waiting on the screen; answer it with Always Allow"
	}
	return fmt.Errorf("%s: %s", what, text)
}

func runCodesign(ctx context.Context, timeout time.Duration, args ...string) ([]byte, error) {
	return runTool(ctx, "/usr/bin/codesign", timeout, args...)
}

func runSecurity(ctx context.Context, args ...string) ([]byte, error) {
	return runTool(ctx, "/usr/bin/security", securityTimeout, args...)
}

func runTool(ctx context.Context, tool string, timeout time.Duration, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, tool, args...)
	cmd.WaitDelay = time.Second
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		err = fmt.Errorf("did not finish in %s: %w", timeout, context.DeadlineExceeded)
	}
	return out, err
}
