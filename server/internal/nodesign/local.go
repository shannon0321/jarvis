package nodesign

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// The certificate a Mac makes for itself when node-signing.json names none (AGENTS/operations/mac-node-signing.md):
// self-signed, kept with its key in <data dir>/node-signing, and imported into a keychain of its own there, opened with a
// password made from the key. Signing with it asks nobody anything and leaves the login keychain alone. It is as safe as
// that folder: a program that runs as this user can sign with it, and so take the permissions given to the node.
const (
	localDir      = "node-signing"
	localKeyFile  = "key.pem"
	localCertFile = "cert.pem"
	localKeychain = "signing.keychain-db"
	localName     = "Persona Node Signing"
	// localYears is long on purpose: a new certificate is a new program to macOS, which asks for every permission again.
	localYears = 30
	// securityTimeout bounds one run of /usr/bin/security.
	securityTimeout = 30 * time.Second
)

// keychainMu: the node and its screen helper may sign at once, and each signing changes the keychain search list.
var keychainMu sync.Mutex

// localIdentity is the Mac's own certificate under dataDir, made first when there is none. One that is there is never
// made again: a half-removed folder is an error, not a reason to lose the permissions that follow it.
func localIdentity(dataDir string) (Config, error) {
	home := filepath.Join(dataDir, localDir)
	c, err := readLocal(home)
	if !errors.Is(err, fs.ErrNotExist) {
		return c, err
	}
	if err := makeLocal(dataDir, home); err != nil {
		return Config{}, err
	}
	if c, err = readLocal(home); errors.Is(err, fs.ErrNotExist) {
		err = fmt.Errorf("%s lacks its key or certificate; delete the folder to make a new one (macOS then asks for the permissions again): %w", home, err)
	}
	return c, err
}

func readLocal(home string) (Config, error) {
	key, err := os.ReadFile(filepath.Join(home, localKeyFile))
	if err != nil {
		return Config{}, err
	}
	cert, err := os.ReadFile(filepath.Join(home, localCertFile))
	if err != nil {
		return Config{}, err
	}
	block, _ := pem.Decode(cert)
	if block == nil || block.Type != "CERTIFICATE" {
		return Config{}, fmt.Errorf("%s holds no certificate", filepath.Join(home, localCertFile))
	}
	hash := sha1.Sum(block.Bytes)
	secret := sha256.Sum256(key)
	return Config{Identity: hex.EncodeToString(hash[:]), keychain: filepath.Join(home, localKeychain), password: hex.EncodeToString(secret[:16])}, nil
}

// makeLocal writes a new certificate and key into a folder of their own and names it home: whoever renames first wins,
// and a half-written one is never read.
func makeLocal(dataDir, home string) error {
	key, cert, err := newCertificate(time.Now())
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(dataDir, ".node-signing-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	if err := os.WriteFile(filepath.Join(tmp, localKeyFile), key, 0o600); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(tmp, localCertFile), cert, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, home); err == nil {
		log.Print("node signing: created this Mac's signing certificate. Allow the signed node once in Privacy & Security. Updates reuse this certificate.")
	} else if !errors.Is(err, fs.ErrExist) {
		return err
	}
	return nil
}

// newCertificate is a self-signed code signing certificate and its RSA key, both as PEM.
func newCertificate(now time.Time) (keyPEM, certPEM []byte, err error) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return nil, nil, err
	}
	template := &x509.Certificate{
		SerialNumber: serial, Subject: pkix.Name{CommonName: localName},
		NotBefore: now.Add(-24 * time.Hour), NotAfter: now.AddDate(localYears, 0, 0),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageCodeSigning},
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return nil, nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}),
		pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), nil
}

// useKeychain readies the keychain of the Mac's own certificate and puts it on the user's search list, where codesign
// must find the key even with --keychain (macOS answers "The specified item could not be found in the keychain"
// otherwise), until release takes it off again: a locked keychain left there is one more that other programs ask the
// owner to unlock.
func (s *Signer) useKeychain(ctx context.Context) (release func(), err error) {
	keychainMu.Lock()
	if err = s.openKeychain(ctx); err == nil {
		err = s.search(ctx, true)
	}
	if err != nil {
		keychainMu.Unlock()
		return nil, err
	}
	return func() {
		defer keychainMu.Unlock()
		// The entry goes even when the signing was cancelled. One that stays is taken off after the next signing.
		if err := s.search(context.WithoutCancel(ctx), false); err != nil {
			log.Printf("node signing: %v", err)
		}
	}, nil
}

// openKeychain readies the keychain: unlocked, and holding the certificate with its key. One that is missing, does not
// open or holds something else is made again from the two files.
func (s *Signer) openKeychain(ctx context.Context) error {
	if _, err := os.Stat(s.keychain); err == nil {
		if _, err := s.security(ctx, "unlock-keychain", "-p", s.password, s.keychain); err == nil {
			out, err := s.security(ctx, "find-identity", "-p", "codesigning", s.keychain)
			if err == nil && strings.Contains(strings.ToLower(string(out)), s.identity) {
				return nil
			}
		}
	}
	return s.makeKeychain(ctx)
}

func (s *Signer) makeKeychain(ctx context.Context) error {
	dir := filepath.Dir(s.keychain)
	_, _ = s.security(ctx, "delete-keychain", s.keychain) // also takes it off the search list
	if err := os.Remove(s.keychain); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	for _, step := range [][]string{
		{"create-keychain", "-p", s.password, s.keychain},
		{"set-keychain-settings", s.keychain}, // no automatic locking
		{"unlock-keychain", "-p", s.password, s.keychain},
		{"import", filepath.Join(dir, localKeyFile), "-k", s.keychain, "-T", "/usr/bin/codesign"},
		{"import", filepath.Join(dir, localCertFile), "-k", s.keychain, "-T", "/usr/bin/codesign"},
		{"set-key-partition-list", "-S", "apple-tool:,apple:,codesign:", "-s", "-k", s.password, s.keychain},
	} {
		if out, err := s.security(ctx, step...); err != nil {
			return explain("security "+step[0], out, err)
		}
	}
	return nil
}

// search puts the keychain on the user's search list, or takes it off; the other entries stay as they are.
func (s *Signer) search(ctx context.Context, add bool) error {
	out, err := s.security(ctx, "list-keychains", "-d", "user")
	if err != nil {
		return explain("security list-keychains", out, err)
	}
	ours, err := os.Stat(s.keychain)
	if err != nil {
		return err
	}
	var others []string
	listed := false
	for _, line := range strings.Split(string(out), "\n") {
		// Entries are quoted: a warning printed beside them must not become one.
		path, quoted := strings.CutPrefix(strings.TrimSpace(line), `"`)
		if path, quoted = strings.CutSuffix(path, `"`); !quoted {
			continue
		}
		if st, err := os.Stat(path); err == nil && os.SameFile(st, ours) {
			listed = true
			continue
		}
		others = append(others, path)
	}
	if !add && !listed {
		return nil
	}
	if len(others) == 0 {
		return errors.New("the keychain search list shows no keychain of the user's: left as it is")
	}
	if add {
		others = append([]string{s.keychain}, others...)
	}
	if out, err := s.security(ctx, append([]string{"list-keychains", "-d", "user", "-s"}, others...)...); err != nil {
		return explain("security list-keychains -s", out, err)
	}
	return nil
}
