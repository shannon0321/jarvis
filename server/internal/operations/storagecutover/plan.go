// Package storagecutover coordinates the one-time PostgreSQL handoff through the existing Hub edge.
package storagecutover

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/dbpath"
	"github.com/shannon0321/jarvis/server/internal/managerconf"
)

const (
	drainedFilename = "manager-drained"
	activateFile    = "activate-manager"
	authorityFile   = "sqlite-authoritative"
	planFilename    = "plan.json"
)

type Plan struct {
	Commit         string `json:"commit"`
	RehearsalDir   string `json:"rehearsal_dir"`
	DatabaseDir    string `json:"database_dir"`
	ImporterSHA256 string `json:"importer_sha256"`
	dir            string
}

func Load(home, commit string) (*Plan, error) {
	if !digest(commit, 20) {
		return nil, nil // ad hoc builds cannot activate a production plan
	}
	dir := filepath.Join(home, "releases", "hub", "sqlite-cutover", commit)
	filename := filepath.Join(dir, planFilename)
	if _, err := os.Lstat(filename); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	fi, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if !fi.IsDir() || fi.Mode().Perm()&0o077 != 0 {
		return nil, errors.New("SQLite cutover requires a private staging directory")
	}
	raw, err := readPrivate(filename)
	if err != nil {
		return nil, err
	}
	var p Plan
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&p); err != nil {
		return nil, fmt.Errorf("SQLite cutover plan: %w", err)
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return nil, errors.New("SQLite cutover plan has trailing data")
	}
	if p.Commit != commit || !filepath.IsAbs(p.RehearsalDir) || !filepath.IsAbs(p.DatabaseDir) ||
		filepath.Clean(p.RehearsalDir) == filepath.Clean(p.DatabaseDir) || !digest(p.ImporterSHA256, 32) {
		return nil, errors.New("SQLite cutover plan does not match the candidate build and database paths")
	}
	p.dir = dir
	return &p, nil
}

func digest(s string, size int) bool {
	b, err := hex.DecodeString(s)
	return err == nil && len(b) == size && strings.ToLower(s) == s
}

func readPrivate(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 || info.Size() > 32<<10 {
		return nil, errors.New("SQLite cutover requires a private regular file")
	}
	return os.ReadFile(path)
}

// WaitForActivation is called by the candidate Manager after the old instance
// completed its native idle handoff and the service's single-process lock moved.
func (p *Plan) WaitForActivation(ctx context.Context) error {
	if err := managerconf.WriteFileAtomic(filepath.Join(p.dir, drainedFilename), []byte(strconv.Itoa(os.Getpid())+"\n"), 0o600); err != nil {
		return err
	}
	ticker := time.NewTicker(125 * time.Millisecond)
	defer ticker.Stop()
	for {
		marker, err := readPrivate(filepath.Join(p.dir, activateFile))
		if err == nil {
			if strings.TrimSpace(string(marker)) != p.Commit {
				return errors.New("SQLite Manager activation marker refers to another build")
			}
			if err := p.RequireAuthoritative(); err != nil {
				return err
			}
			return databaseCheck(ctx, p.DatabaseDir)
		}
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

// ValidateStandby runs while the old Hub still serves. The target is deliberately
// absent so that candidate services cannot accidentally open a rehearsal or stale DB.
func (p *Plan) ValidateStandby(ctx context.Context, target string) error {
	if filepath.Clean(p.DatabaseDir) != filepath.Clean(target) {
		return errors.New("SQLite cutover target differs from the configured database directory")
	}
	if _, err := os.Lstat(filepath.Join(p.dir, authorityFile)); !errors.Is(err, os.ErrNotExist) {
		return errors.New("SQLite cutover is already authoritative; start it without reimporting PostgreSQL")
	}
	if _, err := os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
		if err == nil {
			return errors.New("SQLite cutover target already exists")
		}
		return err
	}
	ready, err := readPrivate(filepath.Join(p.dir, drainedFilename))
	if err != nil {
		return fmt.Errorf("SQLite Manager has not completed the native drain: %w", err)
	}
	if pid, err := strconv.Atoi(strings.TrimSpace(string(ready))); err != nil || pid < 1 {
		return errors.New("invalid SQLite Manager drain receipt")
	}
	if err := p.checkImporter(); err != nil {
		return err
	}
	return databaseCheck(ctx, p.RehearsalDir)
}

func (p *Plan) importer() string { return filepath.Join(p.dir, "persona-migrate-sqlite") }

func (p *Plan) checkImporter() error {
	info, err := os.Lstat(p.importer())
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o022 != 0 {
		return errors.New("SQLite cutover importer is not a protected executable")
	}
	f, err := os.Open(p.importer())
	if err != nil {
		return err
	}
	defer f.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, f); err != nil {
		return err
	}
	if hex.EncodeToString(hash.Sum(nil)) != p.ImporterSHA256 {
		return errors.New("SQLite cutover importer digest differs from the armed plan")
	}
	return nil
}

// Import runs after the edge released and waited for the old Hub to exit.
// The importer requires quiescent legacy sources and atomically publishes
// both verified databases into the previously nonexistent final directory.
func (p *Plan) Import(ctx context.Context) ([]byte, error) {
	if err := p.checkImporter(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, p.importer(), "--from-persona-home", "--require-quiescent", "--output-dir", p.DatabaseDir)
	cmd.WaitDelay = time.Second
	output, err := cmd.CombinedOutput()
	if err != nil {
		return output, fmt.Errorf("final SQLite import: %w", err)
	}
	return output, databaseCheck(ctx, p.DatabaseDir)
}

func databaseCheck(ctx context.Context, dir string) error {
	if err := db.Check(ctx, filepath.Join(dir, dbpath.Hub)); err != nil {
		return fmt.Errorf("SQLite Hub snapshot: %w", err)
	}
	manager, err := db.AttachReadOnly(ctx, filepath.Join(dir, dbpath.Manager), db.ManagerSet)
	if err != nil {
		return err
	}
	defer manager.Close()
	_, schema, err := manager.SnapshotSchema(ctx)
	if err != nil {
		return err
	}
	if len(schema) == 0 || schema[0].Part != "manager" {
		return errors.New("SQLite Manager snapshot has no Manager schema")
	}
	return nil
}

// MarkAuthoritative is called only after the native edge confirmed this slot.
// Subsequent startups may recover on SQLite but may not rerun the import.
func (p *Plan) MarkAuthoritative() error {
	return managerconf.WriteFileAtomic(filepath.Join(p.dir, authorityFile), []byte(p.Commit+"\n"), 0o600)
}

func (p *Plan) RequireAuthoritative() error {
	marker, err := readPrivate(filepath.Join(p.dir, authorityFile))
	if err != nil {
		return fmt.Errorf("SQLite cutover has not committed authority: %w", err)
	}
	if strings.TrimSpace(string(marker)) != p.Commit {
		return errors.New("SQLite cutover authority belongs to another build")
	}
	return nil
}
