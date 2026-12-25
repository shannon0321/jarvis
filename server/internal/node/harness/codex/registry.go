package codex

import (
	"cmp"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/nodeclient"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// MergeInventory applies the hub's record to the discoveries made locally.
// The owner holds its registry transaction while applying it.
func MergeInventory(cfg *proto.CodexConfig, c proto.CodexConfig, ownerHome, defaultHome string, hasThreads bool) {
	for _, id := range c.BlockedIDs {
		if nodeclient.ValidSessionID(id) && !slices.Contains(cfg.BlockedIDs, id) {
			cfg.BlockedIDs = append(cfg.BlockedIDs, id)
		}
	}
	if c.Discovery != nil {
		v := *c.Discovery
		cfg.Discovery = &v
	}
	if c.LegacyHome != "" && !hasThreads {
		cfg.LegacyHome = CanonicalHome(c.LegacyHome, ownerHome)
	}
	if cfg.LegacyHome == "" {
		cfg.LegacyHome = CanonicalHome(cmp.Or(c.LegacyHome, defaultHome), ownerHome)
	}
	for _, home := range append(c.Homes, defaultHome) {
		p := CanonicalHome(home, ownerHome)
		if p != "" && !slices.Contains(cfg.Homes, p) && !cfg.HomeBlocked(p) {
			cfg.Homes = append(cfg.Homes, p)
		}
	}
	for _, s := range c.Servers {
		s.Home = CanonicalHome(s.Home, ownerHome)
		if s.ID == "" || s.Home == "" || s.Endpoint == "" || cfg.HomeBlocked(s.Home) {
			continue
		}
		i := slices.IndexFunc(cfg.Servers, func(v proto.CodexServer) bool { return v.ID == s.ID })
		if i >= 0 {
			cfg.Servers[i] = s
		} else {
			cfg.Servers = append(cfg.Servers, s)
		}
		if !slices.Contains(cfg.Homes, s.Home) {
			cfg.Homes = append(cfg.Homes, s.Home)
		}
	}
	if cfg.Joined == nil {
		cfg.Joined = map[string]string{}
	}
	for id, instance := range c.Joined {
		if nodeclient.ValidSessionID(id) {
			cfg.Joined[id] = instance
		}
	}
}

// CanonicalUsageHomes preserves the authoritative distinction between an empty
// inventory and one not yet received. Call only for an authoritative list.
func CanonicalUsageHomes(raw []string, ownerHome string) []string {
	homes := make([]string, 0, len(raw))
	for _, home := range raw {
		if p := CanonicalHome(home, ownerHome); p != "" {
			homes = append(homes, p)
		}
	}
	return homes
}

// LatestRolloutPath keeps the newest physical segment of a logical thread.
func LatestRolloutPath(previous, observed string) string {
	if observed == "" {
		return previous
	}
	if previous != "" && previous != observed {
		if old, err := os.Stat(previous); err == nil {
			if next, err := os.Stat(observed); err == nil && (old.ModTime().After(next.ModTime()) || old.ModTime().Equal(next.ModTime()) && previous > observed) {
				return previous
			}
		}
	}
	return observed
}

func ProcessEndpoint(home, endpoint string) string {
	switch endpoint {
	case "stdio://", "off":
		return ""
	case "unix://":
		return endpoint + filepath.Join(home, "app-server-control", "app-server-control.sock")
	default:
		return endpoint
	}
}

// RecordDiscovery adds a home and any previously unlisted control endpoint.
// Discovery can race a policy update, so the current record decides admission.
func RecordDiscovery(cfg *proto.CodexConfig, home, endpoint string, same func(proto.CodexServer) bool) bool {
	if cfg.HomeBlocked(home) {
		return false
	}
	added := !slices.Contains(cfg.Homes, home)
	if added {
		cfg.Homes = append(cfg.Homes, home)
	}
	if endpoint != "" && !slices.ContainsFunc(cfg.Servers, same) {
		cfg.Servers, added = append(cfg.Servers, DiscoveredServer(home, endpoint)), true
	}
	return added
}

// ApplyRolloutActivity projects the native turn recorded by a process or a recently written rollout.
func ApplyRolloutActivity(row *proto.Session, holder string, now, heldAt, turnAt time.Time, open, closed bool, freshFor time.Duration) {
	if holder != "" && !heldAt.IsZero() && now.Sub(heldAt) < 24*time.Hour {
		row.Status = proto.StatusUnknown
		if open {
			row.Status = proto.StatusWorking
		} else if closed {
			row.Status = proto.StatusDone
		}
		row.ReadOnlyReason = holder + " 正在运行，但未提供共享入口；只能同步本地历史"
	} else if open && !closed && !turnAt.IsZero() {
		if age := now.Sub(turnAt); age < freshFor && age >= -5*time.Minute {
			row.Status = proto.StatusWorking
		}
	}
}
