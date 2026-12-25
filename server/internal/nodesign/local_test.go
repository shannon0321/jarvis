package nodesign

import (
	"context"
	"crypto/sha1"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func certificateOf(t *testing.T, dir string) *x509.Certificate {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, localDir, localCertFile))
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode(b)
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	return cert
}

func TestOwnCertificateIsMadeOnce(t *testing.T) {
	dir := t.TempDir()
	got := make([]Config, 8)
	var wg sync.WaitGroup
	for i := range got {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, err := current(filepath.Join(dir, File), dir)
			if err != nil {
				t.Error(err)
			}
			got[i] = c
		}()
	}
	wg.Wait()
	cert := certificateOf(t, dir)
	hash := sha1.Sum(cert.Raw)
	for _, c := range got {
		if c != got[0] {
			t.Fatalf("two certificates: %+v and %+v", got[0], c)
		}
	}
	if got[0].Identity != hex.EncodeToString(hash[:]) || got[0].password == "" || got[0].keychain != filepath.Join(dir, localDir, localKeychain) {
		t.Fatalf("%+v", got[0])
	}
	if cert.IsCA || cert.KeyUsage != x509.KeyUsageDigitalSignature || !slices.Contains(cert.ExtKeyUsage, x509.ExtKeyUsageCodeSigning) ||
		cert.Subject.CommonName != localName || cert.NotAfter.Before(time.Now().AddDate(29, 0, 0)) {
		t.Fatalf("not a long-lived code signing certificate: %s ca=%v usage=%v ext=%v until %s", cert.Subject, cert.IsCA, cert.KeyUsage, cert.ExtKeyUsage, cert.NotAfter)
	}
	for _, f := range []string{"", localKeyFile, localCertFile} {
		st, err := os.Stat(filepath.Join(dir, localDir, f))
		if err != nil {
			t.Fatal(err)
		}
		want := fs.FileMode(0o600)
		if f == "" {
			want = 0o700
		}
		if st.Mode().Perm() != want {
			t.Errorf("%q is %o, want %o", f, st.Mode().Perm(), want)
		}
	}
	if left, _ := filepath.Glob(filepath.Join(dir, ".node-signing-*")); len(left) != 0 {
		t.Fatalf("left behind: %v", left)
	}
	again, err := current(filepath.Join(dir, File), dir)
	if err != nil || again != got[0] {
		t.Fatalf("after a restart: %+v %v", again, err)
	}
}

func TestSettingComesBeforeTheOwnCertificate(t *testing.T) {
	for name, tc := range map[string]struct {
		body string
		want Config
		bad  bool
	}{
		"named":  {body: `{"identity": "Apple Development: Someone (TEAMID1234)"}`, want: Config{Identity: "Apple Development: Someone (TEAMID1234)"}},
		"off":    {body: `{"off": true}`},
		"broken": {body: `{"identity": `, bad: true},
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, File), []byte(tc.body), 0o600); err != nil {
			t.Fatal(err)
		}
		c, err := current(filepath.Join(dir, File), dir)
		if (err != nil) != tc.bad || c != tc.want {
			t.Errorf("%s: %+v %v", name, c, err)
		}
		if _, err := os.Stat(filepath.Join(dir, localDir)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s: made a certificate beside a setting: %v", name, err)
		}
	}
}

func TestHalfRemovedCertificateIsNotReplaced(t *testing.T) {
	dir := t.TempDir()
	if _, err := localIdentity(dir); err != nil {
		t.Fatal(err)
	}
	before := certificateOf(t, dir).Raw
	if err := os.Remove(filepath.Join(dir, localDir, localKeyFile)); err != nil {
		t.Fatal(err)
	}
	if _, err := localIdentity(dir); err == nil || !strings.Contains(err.Error(), "delete the folder") {
		t.Fatalf("want a word on what to do: %v", err)
	}
	if !slices.Equal(certificateOf(t, dir).Raw, before) {
		t.Fatal("the certificate was made again")
	}
}

// fakeMac answers codesign and security as macOS 15 does: create-keychain leaves the search list alone, and codesign
// finds a --keychain identity only while that keychain is on the list.
type fakeMac struct {
	list     []string
	identity string // what find-identity shows for any keychain that exists
	calls    [][]string
	fail     string // a security subcommand, or "codesign", that fails
	warning  string // printed beside the search list
}

func (f *fakeMac) security(_ context.Context, args ...string) ([]byte, error) {
	f.calls = append(f.calls, args)
	if args[0] == f.fail {
		return []byte("boom"), errors.New("exit status 1")
	}
	switch args[0] {
	case "create-keychain":
		return nil, os.WriteFile(args[len(args)-1], nil, 0o600)
	case "delete-keychain":
		f.list = slices.DeleteFunc(f.list, func(p string) bool { return p == args[1] })
		return nil, os.Remove(args[1])
	case "find-identity":
		return []byte("  1) " + strings.ToUpper(f.identity) + ` "` + localName + `" (CSSMERR_TP_NOT_TRUSTED)`), nil
	case "list-keychains":
		if i := slices.Index(args, "-s"); i >= 0 {
			f.list = slices.Clone(args[i+1:])
			return nil, nil
		}
		var out strings.Builder
		out.WriteString(f.warning)
		for _, p := range f.list {
			out.WriteString(`    "` + p + `"` + "\n")
		}
		return []byte(out.String()), nil
	}
	return nil, nil
}

func (f *fakeMac) codesign(_ context.Context, _ time.Duration, args ...string) ([]byte, error) {
	f.calls = append(f.calls, append([]string{"codesign"}, args...))
	if i := slices.Index(args, "--keychain"); i >= 0 && !slices.Contains(f.list, args[i+1]) {
		return []byte("error: The specified item could not be found in the keychain."), errors.New("exit status 1")
	}
	if f.fail == "codesign" && args[0] == "--force" {
		return []byte("boom"), errors.New("exit status 1")
	}
	return nil, nil
}

// signing is the codesign call that signs.
func (f *fakeMac) signing(t *testing.T) []string {
	t.Helper()
	for _, c := range f.calls {
		if c[0] == "codesign" && c[1] == "--force" {
			return c
		}
	}
	t.Fatalf("nothing was signed: %q", f.calls)
	return nil
}

func (f *fakeMac) steps() (names []string) {
	for _, c := range f.calls {
		if c[0] != "codesign" {
			names = append(names, c[0])
		}
	}
	return names
}

func ownSigner(t *testing.T) (*Signer, *fakeMac) {
	t.Helper()
	dir := t.TempDir()
	c, err := localIdentity(dir)
	if err != nil {
		t.Fatal(err)
	}
	login := filepath.Join(dir, "login.keychain-db")
	if err := os.WriteFile(login, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	f := &fakeMac{list: []string{login}, identity: c.Identity}
	s := newSigner(c, "persona-node", f.codesign)
	s.security = f.security
	return s, f
}

func TestOwnCertificateSignsFromItsOwnKeychain(t *testing.T) {
	s, f := ownSigner(t)
	login := f.list[0]
	ctx := context.Background()
	if err := s.Sign(ctx, "/tmp/stage"); err != nil {
		t.Fatal(err)
	}
	listing := []string{"list-keychains", "list-keychains", "list-keychains", "list-keychains"} // on for the signing, off after
	want := append([]string{"delete-keychain", "create-keychain", "set-keychain-settings", "unlock-keychain", "import", "import", "set-key-partition-list"}, listing...)
	if got := f.steps(); !slices.Equal(got, want) {
		t.Fatalf("security ran %v, want %v", got, want)
	}
	if !slices.Equal(f.list, []string{login}) {
		t.Fatalf("the search list is %v, want only the login keychain", f.list)
	}
	req := `identifier "com.shannon0321.jarvis.persona-node" and certificate leaf = H"` + s.identity + `"`
	wantSign := []string{"codesign", "--force", "--sign", s.identity, "--identifier", "com.shannon0321.jarvis.persona-node", "--timestamp=none",
		"--keychain", s.keychain, "--requirements", "=designated => " + req, "/tmp/stage"}
	if got := f.signing(t); !slices.Equal(got, wantSign) {
		t.Fatalf("codesign ran\n%q\nwant\n%q", got, wantSign)
	}
	f.calls = nil
	if err := s.Sign(ctx, "/tmp/stage"); err != nil {
		t.Fatal(err)
	}
	if got := f.steps(); !slices.Equal(got, append([]string{"unlock-keychain", "find-identity"}, listing...)) {
		t.Fatalf("a second signing made the keychain again: %v", got)
	}
	// A keychain that lost the identity (or cannot be opened) is made again, from the same certificate.
	f.identity, f.calls = "0000000000000000000000000000000000000000", nil
	if err := s.Sign(ctx, "/tmp/stage"); err != nil {
		t.Fatal(err)
	}
	if got := f.steps(); !slices.Contains(got, "create-keychain") {
		t.Fatalf("not made again: %v", got)
	}
}

// Signing changes the search list by its own entry alone: a warning beside it is not taken for a keychain, and a list
// that reads empty is left alone.
func TestTheSearchListKeepsTheOwnersEntries(t *testing.T) {
	s, f := ownSigner(t)
	login := f.list[0]
	f.warning = "security: a warning about something\n"
	if err := s.Sign(context.Background(), "/tmp/stage"); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(f.list, []string{login}) {
		t.Fatalf("the search list is %v", f.list)
	}
	f.list, f.warning, f.calls = nil, "", nil
	if err := s.Sign(context.Background(), "/tmp/stage"); err == nil || !strings.Contains(err.Error(), "left as it is") {
		t.Fatalf("%v", err)
	}
	for _, c := range f.calls {
		if slices.Contains(c, "-s") && c[0] == "list-keychains" || c[0] == "codesign" {
			t.Fatalf("an empty list was rewritten, or signed with: %q", f.calls)
		}
	}
}

func TestAFailedSigningTakesTheKeychainOffTheList(t *testing.T) {
	s, f := ownSigner(t)
	login := f.list[0]
	f.fail = "codesign"
	if err := s.Sign(context.Background(), "/tmp/stage"); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("%v", err)
	}
	if !slices.Equal(f.list, []string{login}) {
		t.Fatalf("the search list is %v", f.list)
	}
	// The lock is let go: the next signing runs.
	f.fail = ""
	if err := s.Sign(context.Background(), "/tmp/stage"); err != nil {
		t.Fatal(err)
	}
}

func TestAKeychainStepThatFailsSaysSo(t *testing.T) {
	s, f := ownSigner(t)
	f.fail = "set-key-partition-list"
	err := s.Sign(context.Background(), "/tmp/stage")
	if err == nil || !strings.Contains(err.Error(), "security set-key-partition-list") || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("%v", err)
	}
	for _, c := range f.calls {
		if c[0] == "codesign" {
			t.Fatalf("signed with a keychain that was not ready: %q", c)
		}
	}
}

func TestKeepsAnotherCertificatesSignature(t *testing.T) {
	s, _ := ownSigner(t)
	named := newSigner(Config{Identity: "Apple Development: Someone"}, "personad", nil)
	release := `designated => identifier "com.shannon0321.jarvis.persona-node" and anchor apple generic and certificate leaf[subject.OU] = "TEAM"`
	for name, tc := range map[string]struct {
		signer     *Signer
		dr         string
		verifyFail bool
		want       bool
	}{
		"release":         {signer: s, dr: release, want: true},
		"one build's":     {signer: s, dr: `designated => cdhash H"1234"`},
		"broken":          {signer: s, dr: release, verifyFail: true},
		"named elsewhere": {signer: named, dr: release},
	} {
		tc.signer.codesign = func(_ context.Context, _ time.Duration, args ...string) ([]byte, error) {
			if args[0] == "--verify" && tc.verifyFail {
				return nil, errors.New("exit status 1")
			}
			return []byte(tc.dr), nil
		}
		if got := tc.signer.Keeps(context.Background(), "/tmp/x"); got != tc.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

// On a Mac: two different builds signed with the certificate the Mac made for itself share one designated requirement,
// made of the identifier and that certificate, without anybody being asked anything, and the keychain is off the search
// list afterwards. A build signed with another Mac's certificate is one it keeps.
func TestRealOwnCertificateKeepsTheRequirementAcrossBuilds(t *testing.T) {
	codesignTool(t)
	ctx := context.Background()
	dir := t.TempDir()
	sign := func(name string) (*Signer, Config) {
		t.Helper()
		c, err := localIdentity(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		s := New(c, "persona-node")
		t.Cleanup(func() { _, _ = runSecurity(context.Background(), "delete-keychain", c.keychain) })
		return s, c
	}
	s, c := sign("mine")
	first, second := build(t, dir, "first", "1"), build(t, dir, "second", "2")
	for _, path := range []string{first, second} {
		if s.Meets(ctx, path) {
			t.Fatal("an unsigned build meets the requirement")
		}
		start := time.Now()
		if err := s.Sign(ctx, path); err != nil {
			t.Fatal(err)
		}
		t.Logf("signed %s in %s", filepath.Base(path), time.Since(start).Round(time.Millisecond))
		if !s.Meets(ctx, path) {
			t.Fatalf("%s does not meet %s", path, s.Requirement())
		}
		if out, err := exec.Command(path).CombinedOutput(); err != nil || !strings.HasPrefix(string(out), "build ") {
			t.Fatalf("the signed %s does not run: %v %s", path, err, out)
		}
		info := describe(t, "-dvvv", path)
		t.Logf("%s: Identifier=%s CDHash=%s designated => %s", filepath.Base(path), field(info, "Identifier"), field(info, "CDHash"), designated(t, path))
		if field(info, "Signature") == "adhoc" || field(info, "Identifier") != "com.shannon0321.jarvis.persona-node" {
			t.Fatalf("%s: %s", path, info)
		}
	}
	want := `identifier "com.shannon0321.jarvis.persona-node" and certificate leaf = H"` + c.Identity + `"`
	if a, b := designated(t, first), designated(t, second); a != want || b != want {
		t.Fatalf("designated requirements\n%s\n%s\nwant %s", a, b, want)
	}
	if out, err := runSecurity(ctx, "list-keychains", "-d", "user"); err != nil || strings.Contains(string(out), localKeychain) {
		t.Fatalf("the keychain is on the search list: %v %s", err, out)
	}
	// The keychain is gone (deleted by hand, a disk restored): made again, and the requirement is the same.
	if _, err := runSecurity(ctx, "delete-keychain", c.keychain); err != nil {
		t.Fatal(err)
	}
	third := build(t, dir, "third", "3")
	if err := s.Sign(ctx, third); err != nil {
		t.Fatal(err)
	}
	if got := designated(t, third); got != want {
		t.Fatalf("after the keychain was made again: %s", got)
	}
	other, _ := sign("another")
	if !other.Keeps(ctx, first) || other.Meets(ctx, first) {
		t.Fatalf("another certificate's signature: keeps=%v meets=%v", other.Keeps(ctx, first), other.Meets(ctx, first))
	}
	if other.Keeps(ctx, build(t, dir, "linked", "4")) {
		t.Fatal("kept the linker's ad-hoc signature")
	}
}
