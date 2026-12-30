package hub

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/dbpath"
	"github.com/shannon0321/jarvis/server/internal/hubedge"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/operations/backup"
	"github.com/shannon0321/jarvis/server/internal/update"
)

// developmentBackupRetainDefault is how many verified snapshots are kept when
// the operator did not choose another number.
const developmentBackupRetainDefault = 3

type developmentView struct {
	Configured bool   `json:"configured"`
	Why        string `json:"why,omitempty"` // localized: why it cannot be selected
	Branch     string `json:"branch"`
	// BackupDirectory is the effective snapshot folder, BackupDefaultDirectory
	// the recommended one under the runtime; BackupRetain how many verified
	// snapshots are kept. BuiltinQuiesce: the hub pauses its own writers.
	BackupDirectory          string `json:"backup_directory,omitempty"`
	BackupDefaultDirectory   string `json:"backup_default_directory,omitempty"`
	BackupDirectoryIsDefault bool   `json:"backup_directory_is_default"`
	BackupRetain             int    `json:"backup_retain,omitempty"`
	BuiltinQuiesce           bool   `json:"builtin_quiesce,omitempty"`
	CurrentCommit            string `json:"current_commit,omitempty"`
	CurrentUpdatedAt         string `json:"current_updated_at,omitempty"`
}

// Installation time is recorded by confirmation, never inferred from a build or Git date.
// Caller holds u.mu.
func (u *updater) currentUpdatedAtLocked() string {
	for i := len(u.settings.History) - 1; i >= 0; i-- {
		r := u.settings.History[i]
		if r.Result == "updated" && r.ToVersion == u.h.version && r.ToBuild == u.h.build.Number && !r.Ended.IsZero() {
			return r.Ended.Format(time.RFC3339)
		}
	}
	return ""
}

func (u *updater) developmentConfig() *update.DevelopmentConfig {
	if u.h.cfg == nil {
		return nil
	}
	return u.h.cfg.Update.Development
}

// hasOtherLocalManagers reports whether the runtime has any local manager
// besides the built-in assistant (managers/<id>/manager.json), which webdev.py
// inventories alongside the hub and built-in manager.
func hasOtherLocalManagers(home string) (bool, error) {
	if home == "" {
		return false, nil
	}
	managersDir := filepath.Join(home, "managers")
	entries, err := os.ReadDir(managersDir)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return true, err
	}
	for _, entry := range entries {
		if entry.Name() == assistantwire.AssistantID {
			continue
		}
		// Match webdev.py's managers/*/manager.json inventory: ignore stray
		// non-directory files (e.g. .DS_Store) while still checking directories
		// and symlinks that may resolve to a manager directory.
		if !entry.IsDir() && entry.Type()&os.ModeSymlink == 0 {
			continue
		}
		_, err := os.Lstat(filepath.Join(managersDir, entry.Name(), "manager.json"))
		if err == nil {
			return true, nil
		}
		if !errors.Is(err, os.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR) {
			return true, err
		}
	}
	return false, nil
}

func (u *updater) developmentQuiesceError(bc update.DevelopmentBackupConfig) error {
	if !bc.Coordinated() {
		if bc.RequiresExternalQuiesce() && len(bc.Quiesce) == 0 && len(bc.Resume) == 0 {
			return i18n.Err("hub-selfupdate.err_development_external_quiesce")
		}
		return i18n.Err("hub-selfupdate.err_development_config")
	}
	if !bc.ExternalQuiesce() && u.h.cfg != nil {
		if other, err := hasOtherLocalManagers(u.h.cfg.dir); err != nil || other {
			return i18n.Err("hub-selfupdate.err_development_external_quiesce")
		}
	}
	return nil
}

func (u *updater) developmentUnavailableErr() error {
	if u.h.cfg == nil {
		return i18n.Err("hub-selfupdate.err_development_config")
	}
	if u.h.build.Channel == update.Docker {
		return i18n.Err("hub-selfupdate.err_development_docker")
	}
	if runtime.GOOS == "windows" {
		return i18n.Err("hub-selfupdate.err_development_platform")
	}
	var bc update.DevelopmentBackupConfig
	if c := u.developmentConfig(); c != nil {
		bc = c.Backup
	}
	if err := u.developmentQuiesceError(bc); err != nil {
		return err
	}
	if err := u.developmentTopology(); err != nil {
		return err
	}
	return nil
}

// developmentAvailable: the hub can prepare Web development updates. The hub
// pauses its own writers for the snapshot by default (quiesceDevelopmentWriters)
// when only the hub and built-in manager are snapshotted; hub.json's
// quiesce/resume hooks are an optional override and are required as a pair
// whenever extra databases, extra roots or another local manager are present.
// The topology check is part of availability so the Web UI does not offer a
// channel that its first check would refuse.
func (u *updater) developmentAvailable() bool {
	return u.h.cfg != nil && u.developmentUnavailableErr() == nil
}

// developmentUnavailableWhy is what the Web UI says when development updates
// cannot be selected, localized; "" when available or without config.
func (u *updater) developmentUnavailableWhy(l i18n.Lang) string {
	if u.h.cfg == nil {
		return ""
	}
	err := u.developmentUnavailableErr()
	if err == nil {
		return ""
	}
	return i18n.Localize(err, l)
}

// developmentBackupConfigLocked is the snapshot configuration in effect: the
// folder chosen in the Web UI (which may be the recommended one an operator
// chose over hub.json's), else hub.json's, else the recommended one under the
// runtime's update/ directory; the chosen retention, else three. Builtin says
// the hub itself pauses the writers. Caller holds u.mu.
func (u *updater) developmentBackupConfigLocked() update.DevelopmentBackupConfig {
	var c update.DevelopmentBackupConfig
	if u.h.cfg != nil && u.h.cfg.Update.Development != nil {
		c = u.h.cfg.Update.Development.Backup
	}
	if u.settings.DevelopmentBackupDirectory != nil {
		c.Directory = *u.settings.DevelopmentBackupDirectory
	} else if c.Directory == "" && u.h.cfg != nil {
		c.Directory = backup.RecommendedDevelopmentBackupDir(u.h.cfg.dir)
	}
	if u.settings.DevelopmentBackupRetain > 0 {
		c.Retain = u.settings.DevelopmentBackupRetain
	}
	if c.Retain <= 0 {
		c.Retain = developmentBackupRetainDefault
	}
	c.Builtin = !c.ExternalQuiesce()
	return c
}

// developmentRequestConfig is what one helper phase receives, with the snapshot
// settings resolved.
func (u *updater) developmentRequestConfig() *update.DevelopmentConfig {
	u.mu.Lock()
	defer u.mu.Unlock()
	return &update.DevelopmentConfig{Backup: u.developmentBackupConfigLocked()}
}

func (u *updater) developmentLocked() bool { return u.settings.Source == "web-dev" }

// adoptionUnresolved: an install that was cut short, or could not be undone, still needs its saved programs. Another
// one would save the mixed programs over them.
func (u *updater) adoptionUnresolved() bool {
	if _, err := os.Lstat(update.DevelopmentAdoptionPath(u.dir)); !errors.Is(err, os.ErrNotExist) {
		return true
	}
	var p update.Pending
	_, _ = update.Load(update.PendingPath(u.dir), &p)
	return p.Installing
}

func (u *updater) autoLocked() bool {
	if u.developmentLocked() {
		return u.settings.DevelopmentAuto
	}
	return u.settings.auto()
}

func (u *updater) selectedDevelopment() bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.developmentLocked()
}

func (u *updater) candidateNewer(r *update.Published) bool {
	if r == nil {
		return false
	}
	if r.Development != nil {
		return r.Development.BackupID == "" && (r.Development.Commit != u.h.build.Commit || u.partialSource.Load())
	}
	return u.h.build.Newer(r.Manifest.Build)
}

func (u *updater) developmentHold(m *update.Manifest) string {
	// A known clean installed commit must be an ancestor for automatic adoption.
	// Unknown/dirty builds can still be updated manually, like release updates.
	return u.h.build.Hold(m)
}

func (u *updater) unreplacedCandidate(r *update.Published) error {
	if r.Development == nil {
		return u.unreplaced(r.Manifest)
	}
	// A rollback can have a lower build number, but must still replace every active split service.
	target, err := u.target()
	if err != nil {
		return err
	}
	self, _ := u.self()
	return unreplaced(r.Manifest, target, self, u.services)
}

func (u *updater) runDevelopment(ctx context.Context, operation string, input map[string]any, result any) error {
	if err := u.devRun(ctx, u.developmentRequestConfig(), filepath.Join(u.dir, "development"), operation, input, result); err != nil {
		return i18n.Err("hub-selfupdate.err_development_phase", i18n.Args{"phase": operation})
	}
	return nil
}

// quiesceDevelopmentWriters pauses the writers a snapshot must not see moving.
// With hub.json's quiesce/resume hooks the helper runs them itself; otherwise
// the hub pauses itself: request writes, the built-in child manager and the
// background writers.
// The returned resume always runs, including after a partial pause.
func (u *updater) quiesceDevelopmentWriters(ctx context.Context, cfg update.DevelopmentBackupConfig) (func(), error) {
	if err := u.developmentQuiesceError(cfg); err != nil {
		return nil, err
	}
	if cfg.ExternalQuiesce() {
		return func() {}, nil
	}
	if u.h.cfg == nil || !u.h.cfg.Assistant.StartsBuiltin() {
		return nil, i18n.Err("hub-selfupdate.err_development_topology")
	}
	u.h.assistantProc.mu.Lock()
	running := u.h.assistantProc.running
	u.h.assistantProc.mu.Unlock()
	if !running && u.h.slot != nil {
		return nil, errUpdateBusy
	}
	if running {
		release, err := hubedge.ReserveChild(filepath.Join(u.h.cfg.dir, "run"), os.Getpid())
		if err != nil {
			return nil, err
		}
		defer release()
	}
	if err := u.h.pauseDevelopmentWriters(ctx); err != nil {
		return nil, i18n.Err("hub-selfupdate.err_development_quiesce", i18n.Args{"error": i18n.Localize(err, u.h.userLang())})
	}
	resumed := false
	resume := func() {
		if resumed {
			return
		}
		resumed = true
		u.h.resumeDevelopmentWriters()
	}

	return resume, nil
}

func (u *updater) checkDevelopment(ctx context.Context) (*update.Published, error) {
	if err := u.developmentUnavailableErr(); err != nil {
		return nil, err
	}
	var candidate update.DevelopmentCandidate
	err := u.runDevelopment(ctx, "resolve", nil, &candidate)
	current := sourceStatus(u.h.cfg.dir)
	u.mu.Lock()
	u.lastCheck = time.Now()
	u.partialSource.Store(current["phase"] == "partial")
	installed := current["phase"] == "active" && current["commit"] == candidate.Commit
	if installed && !u.updateActiveLocked() {
		u.release = nil
	}
	u.mu.Unlock()
	if err != nil || installed {
		return nil, err
	}
	number := update.DevelopmentNumber(u.h.build.Number)
	m := &update.Manifest{Version: fmt.Sprintf("web-dev-%s-%d", candidate.Commit[:12], number), Build: number,
		Commit: candidate.Commit, Released: time.Now()}
	r := &update.Published{Manifest: m, Development: &candidate}
	u.mu.Lock()
	// A repeated check of the same object retains the attempt identity (including
	// its bad-build marker), rather than creating a new build to bypass rollback.
	if u.release != nil && u.release.Development != nil && u.release.Development.BackupID == "" && u.release.Development.Commit == candidate.Commit {
		copy := *u.release
		manifest := *copy.Manifest
		copy.Manifest = &manifest
		r = &copy
	}
	for _, record := range u.settings.History {
		if record.Source == "web-dev" && record.Commit == candidate.Commit && record.Result == "rolled_back" {
			r.Manifest.Build = record.ToBuild
			r.Manifest.Version = record.ToVersion
		}
	}
	if !u.updateActiveLocked() {
		u.release, u.blocked = r, nil
	}
	u.mu.Unlock()
	return r, nil
}

// Build only this Hub and the platforms its registered computers last reported.
// Offline computers keep their platform; never-seen computers supply none yet.
func (u *updater) developmentPlatforms() []string {
	platforms := []string{runtime.GOOS + "-" + runtime.GOARCH}
	for _, mc := range u.h.knownEntries() {
		if m := u.h.machineByID(mc.ID); m != nil {
			s := m.snapshot()
			if s.OS != "" && s.Arch != "" {
				platforms = append(platforms, s.OS+"-"+s.Arch)
			}
		}
	}
	slices.Sort(platforms)
	return slices.Compact(platforms)
}

// applyDevelopmentSource keeps the in-app backup and adoption checks. The local
// executor owns builds, activation and confirmation across a slot handover.
func (u *updater) applyDevelopmentSource(ctx context.Context, r *update.Published, auto bool) (*update.DevelopmentBackup, error) {
	input := map[string]any{"candidate": r.Development, "runtime": u.h.cfg.dir}
	var source struct{ Ancestors []string }
	if err := u.runDevelopment(ctx, "source_checkout", input, &source); err != nil {
		return nil, err
	}
	if auto {
		ancestors, err := update.EncodeAncestors(source.Ancestors)
		if err != nil {
			return nil, err
		}
		r.Manifest.Ancestors = ancestors
		if why := u.developmentHold(r.Manifest); why != "" {
			return nil, errors.New(why)
		}
		u.mu.Lock()
		on := u.autoLocked()
		u.mu.Unlock()
		if !on {
			return nil, errUpdateAgain
		}
	}
	if len(u.h.updateBusy()) != 0 {
		return nil, errUpdateBusy
	}
	target, err := u.target()
	if err != nil {
		return nil, err
	}
	backup, err := u.backupDevelopment(ctx, r, target)
	if err != nil {
		return nil, err
	}
	u.set("building", "web/hub/node", "")
	input["attempt"] = updateRecord{FromVersion: u.h.version, ToVersion: r.Manifest.Version, ToBuild: r.Manifest.Build,
		Started: time.Now().UTC(), Source: "web-dev", Auto: auto, Commit: r.Manifest.Commit, Backup: backup}
	return backup, u.runDevelopment(ctx, "source_update", input, &struct{}{})
}

func (u *updater) prepareDevelopmentBackup(ctx context.Context, r *update.Published) error {
	u.set("applying_backup", "web/hub/node", "")
	var built struct{ Artifacts string }
	platforms := u.developmentPlatforms()
	if !u.nodesEnabled() {
		platforms = []string{runtime.GOOS + "-" + runtime.GOARCH}
	}
	err := u.runDevelopment(ctx, "prepare_backup", map[string]any{
		"candidate": r.Development, "version": r.Manifest.Version, "build": r.Manifest.Build,
		"backup_id": r.Development.BackupID, "runtime": u.h.cfg.dir,
		"platform": runtime.GOOS + "-" + runtime.GOARCH, "platforms": platforms, "release_url": u.h.updateURL()}, &built)
	if err != nil {
		return err
	}
	r.Source = (&url.URL{Scheme: "file", Path: built.Artifacts}).String()
	m, err := update.BuildManifest(built.Artifacts, *r.Manifest)
	if err != nil {
		return err
	}
	r.Manifest = m
	return nil
}

func (u *updater) backupDevelopment(ctx context.Context, r *update.Published, target string) (*update.DevelopmentBackup, error) {
	if err := u.developmentTopology(); err != nil {
		return nil, err
	}
	// Immutable package pointers belong to the release publisher. Do not alter it
	// or silently leave development nodes on the previous release.
	if info, err := os.Lstat(identity.NodeBinaryDir()); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("node package directory is publisher-managed; configure a dedicated development installation")
	}
	u.set("backing_up", "", "")
	programs := map[string]string{"personad": target}
	for _, name := range update.ProgramNames {
		path := filepath.Join(filepath.Dir(target), name)
		if _, err := os.Stat(path); err == nil {
			programs[name] = path
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	var saved update.DevelopmentBackup
	u.mu.Lock()
	updatedAt := u.currentUpdatedAtLocked()
	cfg := u.developmentBackupConfigLocked()
	u.mu.Unlock()
	// The hub's own writers pause around every dump and the file archive; with
	// hub.json's hooks the helper does it instead.
	resume, err := u.quiesceDevelopmentWriters(ctx, cfg)
	if err != nil {
		return nil, err
	}
	defer resume()
	err = u.runDevelopment(ctx, "backup", map[string]any{
		"runtime": u.h.cfg.dir, "candidate": r.Development, "database_dir": filepath.Dir(dbpath.Path(u.h.cfg.dir, u.h.cfg.DatabaseDir, dbpath.Hub)),
		"snapshot_program": target,
		"from_version":     u.h.version, "from_commit": u.h.build.Commit, "from_build": u.h.build.Number,
		"from_updated_at": updatedAt, "platform": runtime.GOOS + "-" + runtime.GOARCH,
		"executables": programs, "node_directory": identity.NodeBinaryDir()}, &saved)
	if err != nil {
		return nil, err
	}
	u.mu.Lock()
	u.settings.DevelopmentBackup = &saved
	err = u.saveLocked(ctx)
	u.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return &saved, nil
}

// Only the built-in child manager is known to share this Hub's package directory
// and restart with it. Independent managers keep their original update channel.
func (u *updater) developmentTopology() error {
	if u.h.cfg == nil || !u.h.cfg.Assistant.StartsBuiltin() {
		return i18n.Err("hub-selfupdate.err_development_topology")
	}
	for _, mc := range u.h.knownEntries() {
		if u.h.entryOwner(mc.ID) != devicesOwner {
			return i18n.Err("hub-selfupdate.err_development_topology")
		}
	}
	return nil
}

func pendingSource(p update.Pending) string {
	if p.Development != nil {
		return "web-dev"
	}
	return "release"
}

func pendingCommit(p update.Pending) string {
	if p.Development != nil {
		return p.Development.Commit
	}
	return ""
}

// detachDevelopmentWeb makes the newly embedded Web authoritative. Keep a local
// override with the same transaction so rollback restores the old UI too.
func (u *updater) detachDevelopmentWeb(p *update.Pending) error {
	return update.DetachDevelopmentWeb(u.dir, filepath.Join(u.h.cfg.dir, "web"), p)
}

// Remove only the checkout built by this exact invocation, after the existing
// installer has copied its artifacts. The owned helper directory is not a Git checkout supplied by a user.
func (u *updater) removeDevelopmentBuild(r *update.Published) {
	if r.Source == "" {
		return
	}
	parsed, err := url.Parse(r.Source)
	if err != nil || parsed.Scheme != "file" {
		return
	}
	root := filepath.Dir(parsed.Path)
	if filepath.Dir(root) == filepath.Join(u.dir, "development") && (strings.HasPrefix(filepath.Base(root), "build-") || strings.HasPrefix(filepath.Base(root), "prepare_backup-")) {
		_ = os.RemoveAll(root)
	}
}
