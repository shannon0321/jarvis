package nodeupdate

import (
	"context"
	"errors"
	"io"
	"log"
	"os"
	"path/filepath"
)

// Signing resolves this Mac's certificate. Only an explicit opt-out or another
// platform has no signer. A setup error must reach the update caller.
type Signing func() (Signer, error)

// Ready lets the supervisor wait for the host to sign an external install.
func (resolve Signing) Ready(ctx context.Context, path string) bool {
	if resolve == nil {
		return true
	}
	signer, err := resolve()
	return err == nil && (signer == nil || signer.Accepts(ctx, path))
}

// signedStage keeps the upload intact for retries. The watchdog and the
// confirming node must compare the installed bytes, including the signature.
func (m *Manager) signedStage(ctx context.Context, u *upload) (string, string, error) {
	path, err := m.signing.prepare(ctx, u.Path, u.InstalledPath, func(path string) error {
		return selfCheck(ctx, path, u.Spec, m.requireResidentHandover)
	})
	if err != nil || path == u.Path {
		return path, u.Spec.SHA256, err
	}
	sum, err := fileHash(path)
	if err != nil {
		_ = os.Remove(path)
		return "", "", err
	}
	m.logSign("node signing: update %s signed with the certificate", u.Spec.Version)
	return path, sum, nil
}

// prepare returns either the original file or a verified signed copy. Both
// RPC and external installers check it against the predecessor before swapping.
func (resolve Signing) prepare(ctx context.Context, src, previous string, check func(string) error) (string, error) {
	if resolve == nil {
		return src, nil
	}
	signer, err := resolve()
	if err != nil || signer == nil {
		return src, err
	}
	path := src
	if !signer.Accepts(ctx, src) {
		path, err = signedCopy(ctx, signer, src, check)
		if err != nil {
			return "", err
		}
	}
	if previous != "" {
		if err := signer.CheckUpdate(ctx, previous, path); err != nil {
			dropCopy(path, src)
			return "", err
		}
	}
	return path, nil
}

// SignInstalled signs an external install before reload. A pending transaction
// owns its bytes until confirmation, including updates staged by older nodes.
func (m *Manager) SignInstalled(ctx context.Context) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.signing == nil || m.exe == "" || m.closed {
		return false, nil
	}
	if updatePending(m.exe) {
		return false, nil
	}
	signed, err := m.signing.Install(ctx, m.Executable(), "")
	if err != nil {
		m.logSign("node signing: %s keeps its signature: %v", m.Executable(), err)
	} else if signed {
		m.logSign("node signing: %s signed with the certificate", m.Executable())
	}
	return signed, err
}

// Install prepares the executable before launchd can attribute a child to it.
// A same-PID exec cannot refresh an identity already recorded by macOS.
func (resolve Signing) Install(ctx context.Context, path, previous string) (bool, error) {
	exe, err := filepath.EvalSymlinks(path)
	if err != nil {
		return false, err
	}
	sum, err := fileHash(exe)
	if err != nil {
		return false, err
	}
	signed, err := resolve.prepare(ctx, exe, previous, func(path string) error {
		want, err := runCheck(ctx, exe)
		if err != nil {
			return err
		}
		got, err := runCheck(ctx, path)
		if err == nil && got != want {
			err = errors.New("the signed copy's node-update-check differs from the installed file's")
		}
		return err
	})
	if err != nil || signed == exe {
		return false, err
	}
	err = locked(exe, func() error {
		if updatePending(exe) {
			return errors.New("a node update began meanwhile")
		}
		if err := renameStill(signed, exe, sum); err != nil {
			return err
		}
		return syncDir(filepath.Dir(exe))
	})
	if err != nil {
		_ = os.Remove(signed)
		return false, err
	}
	return true, nil
}

// signedCopy signs a fresh inode because macOS caches running code signatures.
func signedCopy(ctx context.Context, signer Signer, src string, check func(string) error) (string, error) {
	f, err := os.CreateTemp(filepath.Dir(src), ".node-update-stage-*")
	if err != nil {
		return "", err
	}
	path := f.Name()
	err = copyInto(f, src)
	if err == nil {
		err = os.Chmod(path, 0o755)
	}
	if err == nil {
		err = signer.Sign(ctx, path)
	}
	if err == nil {
		err = check(path)
	}
	if err != nil {
		_ = os.Remove(path)
		return "", err
	}
	return path, nil
}

// copyInto writes src's bytes to f, then closes it.
func copyInto(f *os.File, src string) error {
	in, err := os.Open(src)
	if err == nil {
		defer in.Close()
		_, err = io.Copy(f, in)
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// dropCopy removes a signed copy Commit made of the upload and did not install.
func dropCopy(stage, upload string) {
	if stage != upload {
		_ = os.Remove(stage)
	}
}

// updatePending says an update transaction owns the program (its marker is there, or cannot be told apart from one).
func updatePending(exe string) bool {
	_, err := os.Stat(markerPath(exe))
	return !os.IsNotExist(err)
}

func (m *Manager) logSign(format string, args ...any) {
	if m.logf != nil {
		m.logf(format, args...)
		return
	}
	log.Printf(format, args...)
}
