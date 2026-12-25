package profile

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/claudeplugin"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// claudeAuthMinVersion: `claude auth login / status / logout` came with Claude Code 2.1.41. An older claude would
// reject the arguments (or, without --json, take them for a prompt), so it is not asked.
var claudeAuthMinVersion = [3]int{2, 1, 41}

// ProbeAuth reads native authentication evidence without initiating a model turn.
func ProbeAuth(ctx context.Context, version string, timeout time.Duration, invoke func(context.Context, string, string) string, decode func(string) (proto.ClaudeAuthStatus, bool)) (proto.ClaudeAuthStatus, error) {
	unknown := func(reason string) proto.ClaudeAuthStatus {
		return proto.ClaudeAuthStatus{State: proto.ClaudeAuthUnknown, Reason: reason}
	}
	if version != "" && !claudeplugin.VersionAtLeast(version, claudeAuthMinVersion) {
		st := unknown(proto.ClaudeAuthOld)
		st.Version = version
		return st, nil
	}
	dir, err := os.MkdirTemp("", "persona-auth-")
	if err != nil {
		return proto.ClaudeAuthStatus{}, err
	}
	defer os.RemoveAll(dir)
	ours := filepath.Join(dir, "auth-settings.json")
	if err := os.WriteFile(ours, []byte(`{"disableAllHooks":true}`), 0o600); err != nil {
		return proto.ClaudeAuthStatus{}, err
	}
	// --settings goes before the subcommand: a launcher appends its own arguments after "$@" no more than before it,
	// and `claude auth status` itself takes no --settings.
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	out := invoke(cctx, dir, ours)
	if cctx.Err() != nil {
		st := unknown(proto.ClaudeAuthTimeout)
		st.Version = version
		return st, nil
	}
	st, ok := decode(out)
	if !ok {
		st = unknown(proto.ClaudeAuthUnreadable)
	}
	st.Version = version
	return st, nil
}

// ParseAuthStatus reads `claude auth status --json`'s object out of what the shell printed (an interactive zsh
// may print banners and escape codes first): the last JSON object with a boolean loggedIn. Only the fields
// ClaudeAuthStatus carries are read; the account's email and organization stay here.
func ParseAuthStatus(out string, keySource func(string) string) (proto.ClaudeAuthStatus, bool) {
	var found *proto.ClaudeAuthStatus
	for i := strings.IndexByte(out, '{'); i >= 0; {
		var r struct {
			LoggedIn     *bool  `json:"loggedIn"`
			AuthMethod   string `json:"authMethod"`
			APIProvider  string `json:"apiProvider"`
			APIKeySource string `json:"apiKeySource"`
		}
		dec := json.NewDecoder(strings.NewReader(out[i:]))
		if dec.Decode(&r) == nil && r.LoggedIn != nil {
			st := proto.ClaudeAuthStatus{State: proto.ClaudeNotLoggedIn, AuthMethod: r.AuthMethod, APIProvider: r.APIProvider,
				KeySource: keySource(r.APIKeySource)}
			if *r.LoggedIn {
				st.State = proto.ClaudeLoggedIn
			}
			found = &st
			i += int(dec.InputOffset())
		} else {
			i++
		}
		next := strings.IndexByte(out[i:], '{')
		if next < 0 {
			break
		}
		i += next
	}
	if found == nil {
		return proto.ClaudeAuthStatus{}, false
	}
	return *found, true
}
