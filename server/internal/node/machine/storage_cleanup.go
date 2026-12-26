package machine

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

const (
	storageCodeConfirmNeeded     = "confirmation_required"
	storageCleanupDefaultTimeout = 90 * time.Second // strictly shorter than hub's 120s cleanup RPC timeout
)

// StorageCleanup handles machine.storage.cleanup: preview (dry_run) or confirmation-gated selective cleanup.
func (s *Service) StorageCleanup(ctx context.Context, params json.RawMessage) (proto.StorageCleanupResult, error) {
	var p proto.StorageCleanupParams
	if err := json.Unmarshal(params, &p); err != nil {
		return proto.StorageCleanupResult{}, &rpc.Error{Code: storageCodeBadRequest, Message: err.Error()}
	}
	return runMachineStorageCleanup(ctx, s.defaultStorageDeps(), p)
}

func runMachineStorageCleanup(ctx context.Context, deps storageDeps, params proto.StorageCleanupParams) (proto.StorageCleanupResult, error) {
	if len(params.Targets) == 0 {
		return proto.StorageCleanupResult{}, &rpc.Error{Code: storageCodeBadRequest, Message: "no cleanup targets specified"}
	}
	for _, id := range params.Targets {
		if !slices.Contains(proto.StorageCleanupTargetIDs, id) {
			return proto.StorageCleanupResult{}, &rpc.Error{Code: storageCodeBadRequest, Message: fmt.Sprintf("unknown cleanup target %q", id)}
		}
	}
	if !params.DryRun && !params.Confirm {
		return proto.StorageCleanupResult{}, &rpc.Error{Code: storageCodeConfirmNeeded, Message: "selective cleanup requires dry_run=true or confirm=true"}
	}

	overallTimeout := deps.cleanupTimeout
	if overallTimeout <= 0 {
		overallTimeout = storageCleanupDefaultTimeout
	}
	cleanupCtx, cancelCleanup := context.WithTimeout(ctx, overallTimeout)
	defer cancelCleanup()

	dirTargets := map[string]storageDirTarget{}
	for _, spec := range storageDirTargets(deps) {
		dirTargets[spec.targetID] = spec
	}
	procs := readStorageProcs(cleanupCtx, deps)

	var before int64
	if !params.DryRun && deps.home != "" {
		before, _ = deps.available(deps.home)
	}

	out := proto.StorageCleanupResult{
		DryRun:          params.DryRun,
		AvailableBefore: before,
		Items:           make([]proto.StorageCleanupItem, 0, len(params.Targets)),
	}

	seen := map[string]bool{}
	var estimated int64
	var reportedCleaned int64

	for _, id := range params.Targets {
		if seen[id] {
			continue
		}
		seen[id] = true
		if cleanupCtx.Err() != nil {
			out.Items = append(out.Items, proto.StorageCleanupItem{
				TargetID: id,
				Status:   proto.StorageCleanupSkipped,
				Error:    "cleanup deadline exceeded",
			})
			continue
		}
		var item proto.StorageCleanupItem
		switch id {
		case proto.StorageTargetDockerBuildCache:
			item = cleanupDockerBuildCache(cleanupCtx, deps, params.DryRun)
		case proto.StorageTargetGitWorktreesPrune:
			item = cleanupGitWorktreesPrune(cleanupCtx, deps, params.DryRun)
		default:
			spec, ok := dirTargets[id]
			if !ok {
				item = proto.StorageCleanupItem{TargetID: id, Status: proto.StorageCleanupMissing}
			} else {
				item = cleanupDirTarget(cleanupCtx, deps, spec, procs, params.DryRun)
			}
		}
		if item.Status == proto.StorageCleanupPreview || item.Status == proto.StorageCleanupCleaned {
			estimated += item.Bytes
		}
		if item.Status == proto.StorageCleanupCleaned {
			reportedCleaned += item.Bytes
		}
		out.Items = append(out.Items, item)
	}

	out.EstimatedBytes = estimated
	if !params.DryRun {
		if deps.home != "" {
			after, ok := deps.available(deps.home)
			if ok {
				out.AvailableAfter = after
				out.FreedBytes = max(after-before, 0)
			}
		}
		if out.FreedBytes == 0 && reportedCleaned > 0 {
			out.FreedBytes = reportedCleaned
		}
	}
	return out, nil
}

func cleanupDirTarget(ctx context.Context, deps storageDeps, spec storageDirTarget, procs storageProcSnapshot, dryRun bool) proto.StorageCleanupItem {
	item := proto.StorageCleanupItem{
		TargetID: spec.targetID,
		Action:   spec.action,
		Status:   proto.StorageCleanupMissing,
	}
	if len(spec.paths) > 0 {
		item.Path = storageTilde(deps.home, spec.paths[0])
	}
	var guarded []string
	for _, p := range spec.paths {
		realDir, err := guardStorageDirAnyRoot(spec.roots, p)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			continue
		case err != nil:
			item.Status = proto.StorageCleanupFailed
			item.Error = sanitizeStorageErr(deps.home, err)
			return item
		default:
			guarded = append(guarded, realDir)
		}
	}
	if len(guarded) == 0 {
		return item
	}
	if spec.rotatedLogsOnly {
		return cleanupRotatedLogDirs(ctx, deps, guarded, item, dryRun)
	}
	sizeCtx, cancel := context.WithTimeout(ctx, storageDefaultTimeout)
	var totalBytes int64
	budget := storageMaxWalkEntries
	nonEmpty := false
	for _, d := range guarded {
		if !isStorageDirEmpty(d) {
			nonEmpty = true
		}
		sz, _, _ := boundedDirSize(sizeCtx, d, storageMaxDepthLimit, &budget)
		totalBytes += sz
	}
	cancel()
	if !nonEmpty && totalBytes == 0 {
		return item
	}
	item.Bytes = totalBytes
	if inUse, procsUnknown := storageToolchainInUse(spec.users, procs); inUse {
		item.Status = proto.StorageCleanupInUse
		if procsUnknown {
			item.Error = "process list unavailable"
		}
		return item
	}
	if dryRun {
		item.Status = proto.StorageCleanupPreview
		return item
	}
	for _, d := range guarded {
		if err := emptyStorageDirContents(ctx, d); err != nil {
			item.Status = proto.StorageCleanupFailed
			item.Error = sanitizeStorageErr(deps.home, err)
			return item
		}
	}
	item.Status = proto.StorageCleanupCleaned
	return item
}

func cleanupRotatedLogDirs(ctx context.Context, deps storageDeps, guarded []string, item proto.StorageCleanupItem, dryRun bool) proto.StorageCleanupItem {
	var activeLogs map[string]bool
	if deps.activeLogFiles != nil {
		activeLogs = deps.activeLogFiles(ctx, guarded)
	}
	sizeCtx, cancel := context.WithTimeout(ctx, storageDefaultTimeout)
	var totalBytes, reclaimableBytes int64
	var filesToRemove []logRotation
	protectedCount := 0
	budget := storageMaxWalkEntries
	for _, d := range guarded {
		sz, rec, _, cleanable, prot, complete := scanLogRotations(sizeCtx, d, storageMaxDepthLimit, &budget, activeLogs)
		if !complete {
			cancel()
			item.Status = proto.StorageCleanupSkipped
			return item
		}
		totalBytes += sz
		reclaimableBytes += rec
		filesToRemove = append(filesToRemove, cleanable...)
		protectedCount += prot
	}
	cancel()
	if len(filesToRemove) == 0 {
		if protectedCount > 0 || totalBytes > 0 {
			item.Status = proto.StorageCleanupInUse
			item.Error = "only active log files present"
		}
		return item
	}
	item.Bytes = reclaimableBytes
	if dryRun {
		item.Status = proto.StorageCleanupPreview
		return item
	}
	var firstErr error
	failed := 0
	if deps.activeLogFiles != nil {
		activeLogs = deps.activeLogFiles(ctx, guarded)
	}
	for _, p := range filesToRemove {
		if err := ctx.Err(); err != nil {
			item.Status = proto.StorageCleanupFailed
			item.Error = sanitizeStorageErr(deps.home, err)
			return item
		}
		if err := p.Remove(activeLogs); err != nil && !errors.Is(err, fs.ErrNotExist) {
			firstErr = cmp.Or(firstErr, err)
			failed++
		}
	}
	if failed > 0 {
		if failed > 1 {
			firstErr = fmt.Errorf("%w (and %d more)", firstErr, failed-1)
		}
		item.Status = proto.StorageCleanupFailed
		item.Error = sanitizeStorageErr(deps.home, firstErr)
		return item
	}
	item.Status = proto.StorageCleanupCleaned
	return item
}

func isStorageDirEmpty(dir string) bool {
	f, err := os.Open(dir)
	if err != nil {
		return true
	}
	defer f.Close()
	names, _ := f.Readdirnames(1)
	return len(names) == 0
}

func emptyStorageDirContents(ctx context.Context, dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var firstErr error
	failed := 0
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		p := filepath.Join(dir, e.Name())
		err := os.RemoveAll(p)
		if err != nil && e.IsDir() {
			makeStorageDirWritable(p)
			err = os.RemoveAll(p)
		}
		if err != nil {
			firstErr = cmp.Or(firstErr, err)
			failed++
		}
	}
	if failed > 1 {
		return fmt.Errorf("%w (and %d more)", firstErr, failed-1)
	}
	return firstErr
}

func makeStorageDirWritable(root string) {
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if d == nil || !d.IsDir() {
			return nil
		}
		if info, err := d.Info(); err == nil {
			_ = os.Chmod(p, info.Mode().Perm()|0o700)
		}
		return nil
	})
}
