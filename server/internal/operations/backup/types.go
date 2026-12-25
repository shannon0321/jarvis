// Package backup implements verified, whole-install backup and recovery as an
// operations command. It deliberately does not extend the hub's business API.
package backup

import (
	"context"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db"
)

const (
	formatVersion         = 2
	legacyFormat          = 1
	manifestPath          = "manifest.json"
	hubDumpPath           = "db/hub.sqlite.zst"
	legacyHubDumpPath     = "db/hub.dump"
	managerDumpPath       = "db/manager.sqlite.zst"
	legacyManagerDumpPath = "db/manager.dump"
	managerKeyPath        = "runtime/managers/assistant/secret.key"
	hubKeyPath            = "runtime/secret.key"
)

// Target identifies a local database file and its storage directory.
type Target struct {
	Part     string
	URL      string
	Database string
}

type Migration = db.Migration

// DatabaseIdentity is the restorable schema and encryption-key identity. The
// server version is informational; verification compares schema and key data.
type DatabaseIdentity struct {
	ServerVersion string      `json:"server_version"`
	Schema        []Migration `json:"schema"`
	SealingKey    string      `json:"sealing_key_fingerprint,omitempty"`
	// SealedValues are the manager's sealed secrets, read only when no
	// sealing_key record names its key: verification then proves the bundled
	// key opens them. Never serialized.
	SealedValues []string `json:"-"`
}

// FileEntry authenticates one payload member. Payload is regular and
// owner-only: secrets and dumps are 0600; executables may be 0700.
type FileEntry struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
	Mode   uint32 `json:"mode"`
}

// Manifest is the versioned bundle identity. Key fingerprints are HMACs, not
// key material; the key material itself is hashed as ordinary payload content.
type Manifest struct {
	Format                int              `json:"format"`
	CreatedAt             time.Time        `json:"created_at"`
	Hub                   DatabaseIdentity `json:"hub"`
	Manager               DatabaseIdentity `json:"manager"`
	HubDatabase           string           `json:"hub_database"`
	ManagerDatabase       string           `json:"manager_database"`
	HubKeyFingerprint     string           `json:"hub_key_fingerprint"`
	ManagerKeyFingerprint string           `json:"manager_key_fingerprint"`
	RuntimeDirectories    []string         `json:"runtime_directories,omitempty"`
	Files                 []FileEntry      `json:"files"`
}

// Backend isolates snapshot and database file operations so failure,
// interruption, and rollback behavior is tested without a production server.
type Backend interface {
	Identity(context.Context, Target, string, string) (DatabaseIdentity, error)
	Quiesced(context.Context, Target, string, bool) error
	Dump(context.Context, Target, string) error
	Create(context.Context, Target, string) error
	Restore(context.Context, Target, string, string) error
	Drop(context.Context, Target, string) error
	Rename(context.Context, Target, string, string) error
	Exists(context.Context, Target, string) (bool, error)
}

// Options controls one backup operation.
type Options struct {
	Home           string
	Bundle         string
	Output         string
	WritesQuiesced bool
	DatabaseDir    string
	Retain         int
	Manifest       *Manifest
	BundleHome     string
}

// Result is safe operational output: no URLs, passwords, or key material.
type Result struct {
	Bundle            string
	Verified          bool
	Restored          bool
	PreviousHubDB     string
	PreviousManagerDB string
	PreviousFiles     string
	// KeptDockerPassword: the bundle has a docker/db-password, but the install's
	// own was kept (see restoreItems).
	KeptDockerPassword bool
	// Notes are printed after the result: for restore, what the bundle records as
	// empty and restore left in place (see leftInPlaceNotes).
	Notes []string
}
