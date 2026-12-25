package nodeupdate

import (
	"os"
	"path/filepath"
	"time"
)

// InstalledImage pins the bytes examined by a resident activation.
type InstalledImage struct {
	Info   os.FileInfo
	Digest string
}

func (m *Manager) InstalledImage(previous InstalledImage) (InstalledImage, error) {
	path, err := filepath.EvalSymlinks(m.Executable())
	if err != nil {
		return InstalledImage{}, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return InstalledImage{}, err
	}
	if previous.Info != nil && os.SameFile(info, previous.Info) &&
		info.Size() == previous.Info.Size() && info.ModTime().Equal(previous.Info.ModTime()) {
		return previous, nil
	}
	info, digest, err := snapshotExecutable(path)
	return InstalledImage{Info: info, Digest: digest}, err
}

func (m *Manager) VerifyInstalled(image InstalledImage) error {
	path, err := filepath.EvalSymlinks(m.Executable())
	if err != nil {
		return err
	}
	return verifyExecutable(path, image.Info, image.Digest)
}

// DeferActivation keeps the rollback watchdog armed while this predecessor
// still owns a staged RPC update. The watchdog keeps its normal deadline if
// the predecessor exits before handing over.
func (m *Manager) DeferActivation(id, digest string) error {
	exe := m.exe
	if exe == "" {
		return nil
	}
	return locked(exe, func() error {
		p, err := loadPending(markerPath(exe))
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if (id != "" && p.ID != id) || p.NewHash != digest || p.PID != os.Getpid() || p.Version == m.version {
			return errSuperseded
		}
		now := time.Now()
		if p.Deadline.Sub(now) < ConfirmTimeout-30*time.Second {
			p.Deadline = now.Add(ConfirmTimeout)
			return savePending(p)
		}
		return nil
	})
}

// StagedVersion reports the installed update before the resident activates it.
func (m *Manager) StagedVersion() string {
	if m.exe == "" {
		return ""
	}
	p, err := loadPending(markerPath(m.exe))
	if os.IsNotExist(err) {
		// Reusing the exact file already staged by the local installer
		// does not create a rollback marker.
		m.mu.Lock()
		u := m.upload
		if u == nil || !u.Accepted || u.Spec.Version == m.version || u.OldHash != u.Spec.SHA256 {
			m.mu.Unlock()
			return ""
		}
		version, installed := u.Spec.Version, u.Installed
		m.mu.Unlock()
		info, err := os.Stat(m.exe)
		if err == nil && os.SameFile(info, installed) {
			return version
		}
	}
	if err != nil || p.Version == m.version || p.PID != os.Getpid() {
		return ""
	}
	// The marker is written before the swap. The staging file's rename
	// distinguishes an installed image from a transaction still preparing it.
	if _, err := os.Stat(p.Stage); !os.IsNotExist(err) {
		return ""
	}
	return p.Version
}

// BeginActivation hands rollback authority to the watchdog only after the
// predecessor's drain and Manager barrier have been acknowledged.
func (m *Manager) BeginActivation(digest string) error {
	if m.exe == "" {
		return nil
	}
	return locked(m.exe, func() error {
		p, err := loadPending(markerPath(m.exe))
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if p.NewHash != digest || p.PID != os.Getpid() {
			return errSuperseded
		}
		if !p.AwaitingDrain {
			return nil
		}
		p.AwaitingDrain = false
		p.Deadline = time.Now().Add(ConfirmTimeout)
		return savePending(p)
	})
}
