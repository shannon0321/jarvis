// Package codexinventory filters node.configure and checks the inventory handoff for Devices.
package codexinventory

import (
	"encoding/json"
	"encoding/json/jsontext"
	"slices"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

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
	raw := fields[proto.CodexInventoryConfig]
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
	// Carry the last definition's extensions only for IDs retained by InventoryReport.
	extensions := make(map[string]jsontext.Value, len(cfg.Servers))
	for _, server := range cfg.Servers {
		cfg.CodexConfig.Servers = append(cfg.CodexConfig.Servers, server.CodexServer)
		extensions[server.ID] = server.Other
	}
	reported := cfg.BlockedHomes
	cfg.BlockedHomes = slices.Concat(reported, patterns)
	cfg.CodexConfig = cfg.CodexConfig.InventoryReport(home, real)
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
