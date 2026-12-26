package machine

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

const (
	storageDockerCmdTimeout   = 5 * time.Second
	storageDockerPruneTimeout = 45 * time.Second
)

// scanDockerHotspot runs `docker system df --format json` with a strict timeout.
func scanDockerHotspot(ctx context.Context, deps storageDeps) proto.StorageHotspotCategory {
	cat := proto.StorageHotspotCategory{
		ID:     proto.StorageCategoryDocker,
		Status: proto.StorageStatusUnavailable,
	}
	if _, err := deps.lookPath("docker"); err != nil {
		cat.Note = "docker_not_installed"
		return cat
	}
	cmdCtx, cancel := context.WithTimeout(ctx, storageDockerCmdTimeout)
	defer cancel()
	out, err := deps.runCmd(cmdCtx, "docker", "system", "df", "--format", "json")
	if err != nil {
		cat.Note = "docker_unavailable"
		return cat
	}
	items, total, reclaimable, buildCacheReclaimable, ok := parseDockerSystemDF(out)
	if !ok {
		cat.Note = "docker_parse_failed"
		return cat
	}
	cat.Items = items
	cat.ItemCount = len(items)
	cat.Bytes = total
	cat.ReclaimableBytes = reclaimable
	if total > 0 {
		cat.Status = proto.StorageStatusOK
	} else {
		cat.Status = proto.StorageStatusEmpty
	}
	if buildCacheReclaimable > 0 {
		cat.Cleanable = true
		cat.CleanupTargetID = proto.StorageTargetDockerBuildCache
	}
	return cat
}

type dockerDFRow struct {
	Type        string `json:"Type"`
	TotalCount  string `json:"TotalCount"`
	Active      string `json:"Active"`
	Size        string `json:"Size"`
	Reclaimable string `json:"Reclaimable"`
}

func parseDockerSystemDF(raw []byte) (items []proto.StorageHotspotItem, total, reclaimable, buildCacheReclaimable int64, ok bool) {
	sc := bufio.NewScanner(bytes.NewReader(raw))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || !strings.HasPrefix(line, "{") {
			continue
		}
		var row dockerDFRow
		if err := json.Unmarshal([]byte(line), &row); err != nil || row.Type == "" {
			continue
		}
		ok = true
		sz := parseHumanBytes(row.Size)
		rec := parseHumanBytes(row.Reclaimable)
		total += sz
		reclaimable += rec
		if strings.EqualFold(row.Type, "Build Cache") {
			buildCacheReclaimable += rec
		}
		detail := ""
		if row.TotalCount != "" {
			detail = fmt.Sprintf("%s total, %s active", row.TotalCount, cmp.Or(row.Active, "0"))
		}
		items = append(items, proto.StorageHotspotItem{
			Label:            row.Type,
			Bytes:            sz,
			ReclaimableBytes: rec,
			Detail:           detail,
		})
	}
	return items, total, reclaimable, buildCacheReclaimable, ok
}

// parseHumanBytes parses Docker-style sizes like "1.23GB", "12.5MB (100%)", "512kB", "4.2GiB", "0B".
func parseHumanBytes(s string) int64 {
	s = strings.TrimSpace(s)
	if idx := strings.IndexByte(s, '('); idx >= 0 {
		s = strings.TrimSpace(s[:idx])
	}
	if s == "" || s == "0" || s == "0B" {
		return 0
	}
	i := 0
	for i < len(s) && ((s[i] >= '0' && s[i] <= '9') || s[i] == '.') {
		i++
	}
	if i == 0 {
		return 0
	}
	val, err := strconv.ParseFloat(s[:i], 64)
	if err != nil || math.IsNaN(val) || math.IsInf(val, 0) || val < 0 {
		return 0
	}
	unit := strings.TrimSpace(s[i:])
	var mult float64
	switch strings.ToLower(unit) {
	case "", "b":
		mult = 1
	case "kb":
		mult = 1e3
	case "mb":
		mult = 1e6
	case "gb":
		mult = 1e9
	case "tb":
		mult = 1e12
	case "kib":
		mult = 1 << 10
	case "mib":
		mult = 1 << 20
	case "gib":
		mult = 1 << 30
	case "tib":
		mult = 1 << 40
	default:
		return 0
	}
	return int64(math.Round(val * mult))
}

func cleanupDockerBuildCache(ctx context.Context, deps storageDeps, dryRun bool) proto.StorageCleanupItem {
	item := proto.StorageCleanupItem{
		TargetID: proto.StorageTargetDockerBuildCache,
		Action:   "docker builder prune -f",
		Status:   proto.StorageCleanupMissing,
	}
	if _, err := deps.lookPath("docker"); err != nil {
		item.Status = proto.StorageCleanupSkipped
		item.Error = "docker not installed"
		return item
	}
	dfCtx, cancelDF := context.WithTimeout(ctx, storageDockerCmdTimeout)
	raw, err := deps.runCmd(dfCtx, "docker", "system", "df", "--format", "json")
	cancelDF()
	if err != nil {
		item.Status = proto.StorageCleanupSkipped
		item.Error = "docker daemon unavailable"
		return item
	}
	_, _, _, buildReclaimable, ok := parseDockerSystemDF(raw)
	if !ok || buildReclaimable == 0 {
		return item
	}
	item.Bytes = buildReclaimable
	if dryRun {
		item.Status = proto.StorageCleanupPreview
		return item
	}
	pruneCtx, cancelPrune := context.WithTimeout(ctx, storageDockerPruneTimeout)
	out, err := deps.runCmd(pruneCtx, "docker", "builder", "prune", "-f")
	cancelPrune()
	if err != nil {
		item.Status = proto.StorageCleanupFailed
		item.Error = "docker builder prune failed"
		return item
	}
	if reclaimed := parseDockerReclaimedLine(out); reclaimed > 0 {
		item.Bytes = reclaimed
	}
	item.Status = proto.StorageCleanupCleaned
	return item
}

func parseDockerReclaimedLine(out []byte) int64 {
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if rest, ok := strings.CutPrefix(line, "Total reclaimed space:"); ok {
			return parseHumanBytes(strings.TrimSpace(rest))
		}
	}
	return 0
}
