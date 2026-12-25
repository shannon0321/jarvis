package node

import (
	"github.com/shannon0321/jarvis/server/internal/node/gates"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type larkCall = gates.Call
type larkRisk = gates.Risk

const larkCLIMissing = gates.CLIMissing
const larkProfileEnvName = gates.ProfileEnvName

// The root's gate callers retain the same classification shape while the syntax is evaluated in gates.
type larkVerdict struct {
	calls                    []larkCall
	deny                     string
	other, unknown, cliWrite bool
	unread                   []int
}

func classifyLark(cmd string, config []proto.CommandGate, cwd string, risk larkRisk) larkVerdict {
	v := gates.ClassifyLark(cmd, config, cwd, risk)
	return larkVerdict{v.Calls, v.Deny, v.Other, v.Unknown, v.CliWrite, v.Unread}
}

func parseGateCall(g proto.CommandGate, args []string, cwd string) (struct {
	larkCall
	queryUnknown bool
}, string, bool) {
	c, reason, ok := gates.ParseGateCall(g, args, cwd)
	return struct {
		larkCall
		queryUnknown bool
	}{c, c.QueryUnknown}, reason, ok
}

var commandShells = gates.CommandShells
var commandWrappers = gates.CommandWrappers
var flagValue = gates.FlagValue
var larkCLIActor = gates.LarkCLIActor
var larkCLISafeDownload = gates.LarkCLISafeDownload
var larkRiskOf = gates.LarkRiskOf
