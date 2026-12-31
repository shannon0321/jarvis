package agyhost

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/node/harness/agy"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

type Occupancy uint8

const (
	Available Occupancy = iota
	ExternalTerminal
	OtherHost
)

func (o Occupancy) Reason(lang i18n.Lang) string {
	switch o {
	case OtherHost:
		return i18n.T(lang, "rpc-errors.agy_other_host")
	case ExternalTerminal:
		return i18n.T(lang, "rpc-errors.agy_external_terminal")
	default:
		return ""
	}
}

func (o Occupancy) Apply(s *proto.Session) {
	if o == Available {
		return
	}
	s.Capabilities = &proto.SessionCapabilities{Read: s.Capabilities.Read, TurnReceipts: s.TurnReceipts()}
	s.ReadOnlyReason = o.Reason(i18n.Default)
	if o == ExternalTerminal {
		s.AgentSurface = transcript.SurfaceCLI
	}
}

func (m *Manager) CheckPresence(session, cascade string) error {
	block := Presence(agy.PresenceHeld, m.config.Root, m.config.Data, session, cascade)
	if block == Available && m.config.History != "" {
		block = Presence(agy.PresenceHeld, m.config.Root, m.config.History, session, cascade)
	}
	if block == Available {
		return nil
	}
	where := "agy_cli"
	if block == OtherHost {
		where = "agy_managed"
	}
	data, _ := json.Marshal(map[string]string{"where": where, "delivered": "none"})
	return &rpc.Error{Code: "open_elsewhere", Message: block.Reason(i18n.Default), Data: data}
}

// Presence distinguishes lock files from held locks and identifies a holder by
// the running host record. A host may use its own cascade while holding its lock.
// held probes the lock: agy.PresenceHeld, or a Reader's listing for a session list.
func Presence(held func(data, cascade string) bool, hosts, data, session, cascade string) Occupancy {
	if !held(data, cascade) {
		return Available
	}
	pid := presencePID(filepath.Join(data, "presence", cascade+".lock"))
	if id := managedPresenceHost(hosts, pid); id != "" {
		if id == New(Config{Root: hosts}).sessionHost(session) {
			return Available
		}
		return OtherHost
	}
	return ExternalTerminal
}

func managedPresenceHost(root string, pid int) string {
	if pid <= 0 || root == "" {
		return ""
	}
	entries, _ := os.ReadDir(root)
	for _, entry := range entries {
		id := entry.Name()
		if !entry.IsDir() || !hostID.MatchString(id) {
			continue
		}
		var rec record
		if readJSON(filepath.Join(root, id, processRecord), &rec) == nil && rec.PID > 0 && ownedBy(pid, rec) {
			return id
		}
	}
	return ""
}
