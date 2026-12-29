// Package codexinventory reconciles the non-secret Codex record at both ends
// of node.configure. Only the node can resolve paths on its filesystem.
package codexinventory

import (
	"encoding/json"
	"encoding/json/jsontext"
	"slices"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

const (
	Event  = "codex.inventory"
	Config = "codex"
)

// Merge keeps local thread identity and applies the incoming discovery setting,
// homes and servers. A stable server ID has one slot, even in a legacy record
// containing several entries for it. The last definition wins.
func Merge(base, incoming proto.CodexConfig) proto.CodexConfig {
	if incoming.Discovery != nil {
		base.Discovery = proto.Bool(*incoming.Discovery)
	}
	var homes []string
	for _, list := range [][]string{base.Homes, incoming.Homes} {
		for _, home := range list {
			if !slices.Contains(homes, home) {
				homes = append(homes, home)
			}
		}
	}
	base.Homes = homes
	base.Servers = Servers(base.Servers, incoming.Servers)
	return base
}

// Servers selects the last definition for each ID before path validation.
// Dropping a blocked winner first would revive its superseded endpoint.
func Servers(lists ...[]proto.CodexServer) []proto.CodexServer {
	var out []proto.CodexServer
	for _, list := range lists {
		for _, s := range list {
			if i := slices.IndexFunc(out, func(v proto.CodexServer) bool { return v.ID == s.ID }); i >= 0 {
				out[i] = s
			} else {
				out = append(out, s)
			}
		}
	}
	return out
}

// Configure applies the machine's explicit inputs before filtering. A blocked
// replacement must not uncover an older endpoint with the same ID.
func Configure(kept, inputs proto.CodexConfig, home, real string) proto.CodexConfig {
	return Merge(kept, inputs).WithUsageHomes(inputs.Homes, Servers(inputs.Servers)).WithoutBlockedHomesOn(home, real)
}

// Report normalizes a snapshot from a peer that may still send duplicate IDs.
func Report(cfg proto.CodexConfig, home, real string) proto.CodexConfig {
	cfg.Servers = Servers(cfg.Servers)
	return cfg.WithoutBlockedHomesOn(home, real)
}

// nodeConfig keeps the extensions of the configuration and each server
// alongside the typed view used for filtering and handoff acknowledgement.
type nodeConfig struct {
	proto.CodexConfig
	Servers []nodeServer   `json:"servers,omitempty"`
	Other   jsontext.Value `json:",embed"`
}

type nodeServer struct {
	proto.CodexServer
	Other jsontext.Value `json:",embed"`
}

// ForNode applies the manager's current exclusions before disclosing the record
// to a peer that may not enforce them. Keep the reported patterns distinct so
// the node can acknowledge a change made while it was away.
func ForNode(fields map[string]json.RawMessage, home, real string) (*nodeConfig, error) {
	raw := fields[Config]
	var cfg *nodeConfig
	if err := json.Unmarshal(raw, &cfg); err != nil || cfg == nil {
		return nil, err
	}
	var patterns []string
	if b := fields["codex_homes_blocked"]; b != nil {
		if err := json.Unmarshal(b, &patterns); err != nil {
			return nil, err
		}
	}
	// Carry the last definition's extensions only for IDs retained by Report.
	extensions := make(map[string]jsontext.Value, len(cfg.Servers))
	for _, server := range cfg.Servers {
		cfg.CodexConfig.Servers = append(cfg.CodexConfig.Servers, server.CodexServer)
		extensions[server.ID] = server.Other
	}
	reported := cfg.BlockedHomes
	cfg.BlockedHomes = slices.Concat(reported, patterns)
	cfg.CodexConfig = Report(cfg.CodexConfig, home, real)
	cfg.BlockedHomes = reported
	cfg.Servers = cfg.Servers[:0]
	for _, server := range cfg.CodexConfig.Servers {
		cfg.Servers = append(cfg.Servers, nodeServer{server, extensions[server.ID]})
	}
	return cfg, nil
}

// IncludesHandoff checks only reports sent before node.configure replies.
// A successful reply cannot vouch for a startup snapshot already in transit.
// Joined IDs survive the merge even when the node resolves or excludes paths.
func IncludesHandoff(sent *proto.CodexConfig, raw json.RawMessage) bool {
	var report *proto.CodexConfig
	if json.Unmarshal(raw, &report) != nil || report == nil {
		return false
	}
	for id, instance := range sent.Joined {
		if got, ok := report.Joined[id]; !ok || got != instance {
			return false
		}
	}
	return len(sent.Homes)+len(sent.Servers) == 0 || len(report.Homes)+len(report.Servers) > 0
}
