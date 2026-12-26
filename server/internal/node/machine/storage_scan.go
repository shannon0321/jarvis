package machine

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

const (
	storageCodeBadRequest   = "bad_request"
	storageDefaultTimeout   = 10 * time.Second
	storageMaxTimeout       = 20 * time.Second
	storageMinTimeout       = 500 * time.Millisecond
	storageDefaultMaxDepth  = 4
	storageMaxDepthLimit    = 8
	storageMaxWalkEntries   = 40_000
	storageMaxCategoryItems = 12
)

// StorageHotspots handles machine.storage.hotspots: explicit on-demand bounded hotspot storage scan.
func (s *Service) StorageHotspotsRPC(ctx context.Context, params json.RawMessage) (proto.MachineStorageHotspotsReport, error) {
	var p proto.StorageHotspotsParams
	if len(params) > 0 {
		if err := json.Unmarshal(params, &p); err != nil {
			return proto.MachineStorageHotspotsReport{}, &rpc.Error{Code: storageCodeBadRequest, Message: err.Error()}
		}
	}
	return s.StorageHotspots(ctx, p)
}

func (s *Service) StorageHotspots(ctx context.Context, p proto.StorageHotspotsParams) (proto.MachineStorageHotspotsReport, error) {
	return collectMachineStorageHotspots(ctx, s.defaultStorageDeps(), p), nil
}

func clampStorageHotspotsLimits(p proto.StorageHotspotsParams) (time.Duration, int) {
	timeout := storageDefaultTimeout
	if p.TimeoutMS > 0 {
		timeout = time.Duration(p.TimeoutMS) * time.Millisecond
		if timeout < storageMinTimeout {
			timeout = storageMinTimeout
		}
		if timeout > storageMaxTimeout {
			timeout = storageMaxTimeout
		}
	}
	maxDepth := storageDefaultMaxDepth
	if p.MaxDepth > 0 {
		maxDepth = min(p.MaxDepth, storageMaxDepthLimit)
	}
	return timeout, maxDepth
}

func collectMachineStorageHotspots(ctx context.Context, deps storageDeps, params proto.StorageHotspotsParams) proto.MachineStorageHotspotsReport {
	start := deps.now()
	timeout, maxDepth := clampStorageHotspotsLimits(params)
	scanCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	procs := readStorageProcs(scanCtx, deps)
	partial := false

	categories := make([]proto.StorageHotspotCategory, 0, 9)

	// 1. Stale Git worktrees
	wtCat, wtPartial := scanGitWorktreesHotspot(scanCtx, deps, maxDepth)
	partial = partial || wtPartial
	categories = append(categories, wtCat)

	// 2. Docker system df
	dockerCat := scanDockerHotspot(scanCtx, deps)
	categories = append(categories, dockerCat)

	// 3. ~/.cache (or ~/Library/Caches)
	ucCat, ucPartial := scanUserCacheHotspot(scanCtx, deps, maxDepth)
	partial = partial || ucPartial
	categories = append(categories, ucCat)

	// 4. Toolchain caches (Go build, Go mod, npm, pip) and Persona logs/backups
	for _, spec := range storageDirTargets(deps) {
		cat, p := scanDirTargetHotspot(scanCtx, deps, spec, maxDepth, procs)
		partial = partial || p
		categories = append(categories, cat)
	}

	slices.SortFunc(categories, func(a, b proto.StorageHotspotCategory) int {
		return cmp.Or(cmp.Compare(b.Bytes, a.Bytes), cmp.Compare(a.ID, b.ID))
	})

	return proto.MachineStorageHotspotsReport{
		At:         start.Unix(),
		OS:         deps.goos,
		Partial:    partial || scanCtx.Err() != nil,
		DurationMS: max(deps.now().Sub(start).Milliseconds(), 0),
		Categories: categories,
	}
}

func scanUserCacheHotspot(ctx context.Context, deps storageDeps, maxDepth int) (proto.StorageHotspotCategory, bool) {
	dir := storageUserCacheDir(deps.goos, deps.home, deps.getenv)
	cat := proto.StorageHotspotCategory{
		ID:        proto.StorageCategoryUserCache,
		Path:      storageTilde(deps.home, dir),
		Status:    proto.StorageStatusEmpty,
		Cleanable: false,
		Note:      "advisory",
	}
	if dir == "" {
		cat.Status = proto.StorageStatusUnavailable
		return cat, false
	}
	realDir, err := guardStorageDir(deps.home, dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return cat, false
		}
		cat.Status = proto.StorageStatusUnavailable
		return cat, false
	}
	entries, err := os.ReadDir(realDir)
	if err != nil {
		cat.Status = proto.StorageStatusUnavailable
		return cat, false
	}
	var total int64
	partial := false
	items := make([]proto.StorageHotspotItem, 0, len(entries))
	budget := storageMaxWalkEntries
	for _, e := range entries {
		if ctx.Err() != nil {
			partial = true
			break
		}
		childPath := filepath.Join(realDir, e.Name())
		sz, _, done := boundedDirSize(ctx, childPath, max(maxDepth-1, 1), &budget)
		if !done {
			partial = true
		}
		total += sz
		if sz > 0 {
			items = append(items, proto.StorageHotspotItem{
				Label: e.Name(),
				Path:  storageTilde(deps.home, filepath.Join(dir, e.Name())),
				Bytes: sz,
			})
		}
	}
	slices.SortFunc(items, func(a, b proto.StorageHotspotItem) int {
		return cmp.Or(cmp.Compare(b.Bytes, a.Bytes), cmp.Compare(a.Label, b.Label))
	})
	cat.ItemCount = len(items)
	if len(items) > storageMaxCategoryItems {
		items = items[:storageMaxCategoryItems]
	}
	cat.Items = items
	cat.Bytes = total
	if partial {
		cat.Status = proto.StorageStatusPartial
	} else if total > 0 {
		cat.Status = proto.StorageStatusOK
	}
	return cat, partial
}

func scanDirTargetHotspot(ctx context.Context, deps storageDeps, spec storageDirTarget, maxDepth int, procs storageProcSnapshot) (proto.StorageHotspotCategory, bool) {
	inUse, procsUnknown := storageToolchainInUse(spec.users, procs)
	cat := proto.StorageHotspotCategory{
		ID:              spec.categoryID,
		Status:          proto.StorageStatusEmpty,
		Cleanable:       true,
		CleanupTargetID: spec.targetID,
		InUse:           inUse,
	}
	if procsUnknown {
		cat.Note = "process_list_unavailable"
	}
	if len(spec.paths) > 0 {
		cat.Path = storageTilde(deps.home, spec.paths[0])
	}
	var guarded []string
	var guardedOrig []string
	for _, p := range spec.paths {
		realDir, err := guardStorageDirAnyRoot(spec.roots, p)
		if err != nil {
			continue
		}
		guarded = append(guarded, realDir)
		guardedOrig = append(guardedOrig, p)
	}
	var activeLogs map[string]bool
	if spec.rotatedLogsOnly && len(guarded) > 0 && deps.activeLogFiles != nil {
		activeLogs = deps.activeLogFiles(ctx, guarded)
	}
	var total int64
	var reclaimable int64
	var protectedCount int
	var items []proto.StorageHotspotItem
	partial := false
	budget := storageMaxWalkEntries
	for i, realDir := range guarded {
		p := guardedOrig[i]
		var sz, rec int64
		var count int
		var done bool
		if spec.rotatedLogsOnly {
			var prot int
			sz, rec, count, _, prot, done = scanLogRotations(ctx, realDir, maxDepth, &budget, activeLogs)
			protectedCount += prot
		} else {
			sz, count, done = boundedDirSize(ctx, realDir, maxDepth, &budget)
			rec = sz
		}
		if !done {
			partial = true
		}
		total += sz
		reclaimable += rec
		cat.ItemCount += count
		if sz > 0 {
			items = append(items, proto.StorageHotspotItem{
				Label:            filepath.Base(p),
				Path:             storageTilde(deps.home, p),
				Bytes:            sz,
				ReclaimableBytes: rec,
			})
		}
	}
	cat.Bytes = total
	cat.ReclaimableBytes = reclaimable
	if len(items) > 1 {
		cat.Items = items
	}
	if partial {
		cat.Status = proto.StorageStatusPartial
	} else if len(guarded) > 0 && total > 0 {
		cat.Status = proto.StorageStatusOK
	} else {
		cat.Status = proto.StorageStatusEmpty
		cat.Cleanable = false
	}
	if spec.rotatedLogsOnly && total > 0 && reclaimable == 0 && protectedCount > 0 {
		cat.Cleanable = false
		cat.InUse = true
		cat.Note = "active_logs_preserved"
	}
	return cat, partial
}

// boundedDirSize walks root up to maxDepth and entry budget, never following symlinks.
func boundedDirSize(ctx context.Context, root string, maxDepth int, budget *int) (bytes int64, entries int, complete bool) {
	info, err := os.Lstat(root)
	if err != nil || info.Mode()&fs.ModeSymlink != 0 {
		return 0, 0, true
	}
	if !info.IsDir() {
		return info.Size(), 1, true
	}
	type frame struct {
		path  string
		depth int
	}
	stack := []frame{{path: root, depth: 0}}
	complete = true
	for len(stack) > 0 {
		if ctx.Err() != nil {
			return bytes, entries, false
		}
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		dirEntries, err := os.ReadDir(cur.path)
		if err != nil {
			continue
		}
		for _, e := range dirEntries {
			if ctx.Err() != nil {
				return bytes, entries, false
			}
			if *budget <= 0 {
				return bytes, entries, false
			}
			*budget--
			if e.Type()&fs.ModeSymlink != 0 {
				continue
			}
			fi, err := e.Info()
			if err != nil {
				continue
			}
			entries++
			if fi.IsDir() {
				if cur.depth < maxDepth {
					stack = append(stack, frame{path: filepath.Join(cur.path, e.Name()), depth: cur.depth + 1})
				} else {
					complete = false
				}
			} else {
				bytes += fi.Size()
			}
		}
	}
	return bytes, entries, complete
}
