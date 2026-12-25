package node

import "github.com/shannon0321/jarvis/server/internal/node/gates"

// The Codex memory reader applies the same shell constraints as the command gate.
var safeRedirect = gates.SafeRedirect
var timeoutArg = gates.TimeoutArg
