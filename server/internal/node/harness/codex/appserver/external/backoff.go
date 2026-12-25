package external

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/harness/codex/appserver"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A Unix control endpoint whose app-server never came up is not dialled every 5 s for good (#2439): discovered
// endpoints are never forgotten (the manager keeps them in the inventory it gives back), and each failed attempt
// ended in a whole session list for the manager. While its socket looks the same it waits 5, 10, 20, 40 s, then
// 60 s between attempts; any change to the socket (it appears, is replaced, its directory or alias target changes)
// is tried at once, so a restarted app-server is joined as fast as before. WebSocket endpoints keep the 5 s retry.
type Backoff map[string]RetryAttempt

// RetryAttempt is an endpoint's attempts that did not reach the handshake, since the last that did.
type RetryAttempt struct {
	spec     proto.CodexServer // what was dialled
	At       time.Time         // when the last attempt started
	print    string            // the socket as it looked then (EndpointFingerprint)
	Failures int
}

// Due: spec may be dialled at now, its socket looking like print. Callers hold r.mu.
func (r *Backoff) Due(spec proto.CodexServer, now time.Time, print string) bool {
	b, ok := (*r)[spec.ID]
	if !ok || b.Failures == 0 || b.spec != spec || print == "" || print != b.print {
		return true
	}
	return now.Sub(b.At) >= appserver.RetryWait(b.Failures)-appserver.RetrySlack
}

// Attempted: spec is being dialled from now, its socket looking like print. Callers hold r.mu.
func (r *Backoff) Attempted(spec proto.CodexServer, now time.Time, print string) {
	b := (*r)[spec.ID]
	if b.spec != spec {
		b = RetryAttempt{spec: spec}
	}
	b.At, b.print = now, print
	if *r == nil {
		*r = make(Backoff)
	}
	(*r)[spec.ID] = b
}

// Ended: the connection to spec ended; reached: its handshake had gone through. Callers hold r.mu.
func (r *Backoff) Ended(spec proto.CodexServer, reached bool) {
	b, ok := (*r)[spec.ID]
	if !ok || b.spec != spec {
		return
	}
	if reached {
		delete(*r, spec.ID)
		return
	}
	b.Failures++
	(*r)[spec.ID] = b
}

// EndpointFingerprint is how a Unix control endpoint's socket looks now: its directory and the path, and for an alias
// (codexSocketPath) the link's target and the target's directory, each as missing or its inode, mode and mtime. ""
// for any other endpoint.
func EndpointFingerprint(endpoint string) string {
	path, ok := strings.CutPrefix(endpoint, "unix://")
	if !ok || path == "" {
		return ""
	}
	var b strings.Builder
	look := func(p string) {
		st, err := os.Lstat(p)
		if err != nil {
			b.WriteString("-|")
			return
		}
		b.WriteString(strconv.FormatUint(fileInode(st), 10))
		b.WriteByte('/')
		b.WriteString(strconv.FormatUint(uint64(st.Mode()), 8))
		b.WriteByte('/')
		b.WriteString(strconv.FormatInt(st.ModTime().UnixNano(), 10))
		b.WriteByte('|')
	}
	look(filepath.Dir(path))
	look(path)
	if target, err := os.Readlink(path); err == nil {
		if !filepath.IsAbs(target) {
			target = filepath.Join(filepath.Dir(path), target)
		}
		b.WriteString(target)
		b.WriteByte('|')
		look(filepath.Dir(target))
		look(target)
	}
	return b.String()
}
