package node

import (
	"context"
	"encoding/json"
	"errors"
	"runtime"
	"time"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/nodeclient"
)

// doctorClaudeProbeTimeout keeps node.doctor's Claude probe below the hub's 45 s RPC deadline so an unanswered launcher
// returns a warn report instead of failing the RPC.
const doctorClaudeProbeTimeout = 30 * time.Second

// The web machine page's "What this computer can do" card asks the node for the same report `personad node doctor` prints.
// The checks run in this process, so the sockets are looked at by the node that owns them.
// Read-only unless fix is requested. LaunchAgent repairs run from the command line.

// doctorOptions are the places this node looks at: the directory and program it writes its generated files for, the
// sockets it serves, and the user's Claude Code settings (read, never written).
func (n *Node) doctorOptions() DoctorOptions {
	if n.doctorAt != nil {
		return n.doctorAt()
	}
	probeClaude := func(ctx context.Context) (string, bool) {
		ctx, cancel := context.WithTimeout(ctx, doctorClaudeProbeTimeout)
		defer cancel()
		return n.probeClaudeVersion(ctx)
	}
	opts := DoctorOptions{
		Dir: n.dir, Bin: n.bin,
		NodeSock: nodeclient.SocketPath(), RuntimeSock: RuntimeSocketPath(),
		ClaudeConfigDir: claudeDirOf(n.home), ClaudeVersion: func(ctx context.Context) string { v, _ := probeClaude(ctx); return v }, ClaudeProbe: probeClaude,
	}
	if def, err := DefaultDoctorOptions(); err == nil {
		opts.HerdrSock, opts.AgyHome = def.HerdrSock, def.AgyHome
	}
	// The LaunchAgent is looked at, never reloaded from here: that would stop this node in the middle of the call.
	withDoctorLaunchd(&opts, n.home)
	opts.InsideNode = true
	if runtime.GOOS != "windows" {
		opts.Preflight = n.preflightIn
	}
	return opts
}

// node.doctor is the machine page's "What this computer can do": node doctor's report, read-only unless {"fix":true};
// node.doctor.fix takes the same path as `node doctor --fix`, on Persona's own generated files only.
func init() {
	nodeRPC("node.doctor", func(n *Node, ctx context.Context, params json.RawMessage) (any, error) {
		return n.doctor(ctx, params, false)
	})
	nodeRPC("node.doctor.fix", func(n *Node, ctx context.Context, params json.RawMessage) (any, error) {
		return n.doctor(ctx, params, true)
	})
}

// doctor is node.doctor ({"fix": bool, "preflight": bool, "locale": string}) and node.doctor.fix (always fix). The
// report is DoctorReport as it is. Missing locale keeps the legacy zh-Hans wording for old hubs and machine readers.
// "preflight": false leaves the path-access check out: the assistant's readiness only wants Claude Code's version,
// asks every few minutes, and should neither wait for the reads nor make them each time.
func (n *Node) doctor(ctx context.Context, params json.RawMessage, fix bool) (any, error) {
	var a struct {
		Fix       bool   `json:"fix"`
		Preflight *bool  `json:"preflight"`
		Locale    string `json:"locale"`
	}
	if len(params) > 0 {
		if err := json.Unmarshal(params, &a); err != nil {
			return nil, errors.New("bad node.doctor params")
		}
	}
	opts := n.doctorOptions()
	opts.Fix = fix || a.Fix
	opts.Lang = i18n.Resolve(a.Locale).Or(i18n.Default)
	if a.Preflight != nil && !*a.Preflight {
		opts.Preflight = nil
	}
	return n.doctorChecks.Run(ctx, opts), nil
}
