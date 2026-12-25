package node

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	claudeprofile "github.com/shannon0321/jarvis/server/internal/node/harness/claude/profile"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// "default" records Claude's unset-directory behavior (~/.claude/projects but
// ~/.claude.json). An absolute ~/.claude is not equivalent: its global config
// is ~/.claude/.claude.json. "legacy" is an input only, resolved once and saved.
func (n *Node) assistantProfileSelection(ctx context.Context, id, launcher, asked string, resume bool) (string, error) {
	normalize := func(dir string) (string, error) {
		if dir == "legacy" {
			dir = n.legacyAssistantProfile(ctx, launcher)
		}
		normalized, ok := claudeprofile.NormalizeSelection(n.home, dir)
		if !ok {
			return "", errors.New("config_dir must be absolute, start with ~/, or be default or legacy")
		}
		return normalized, nil
	}
	if n.sessionScope != nil {
		if asked == "legacy" {
			asked = n.legacyAssistantProfile(ctx, launcher) // the dedicated node's own existing profile
		}
		if asked != "" && asked != n.sessionScope.claude {
			return "", errors.New("config_dir must stay in the node's session scope")
		}
		return n.sessionScope.claude, nil
	}
	// The launcher's own profile when it sets one (a wrapper), normalized; "" when any profile goes.
	ownProfile := func() (string, error) {
		if _, managed := n.managedLauncher(launcher); managed {
			return "", nil
		}
		if own := n.assistantLauncherProfile(ctx, launcher); own != "" {
			return normalize(own)
		}
		return "", nil
	}
	selected := ""
	held := false // a live process has the conversation: runs it on this launcher, or works in it (signedInResume)
	if resume {
		st, _ := n.state.Get(id)
		selected = st.ConfigDir
		n.mu.Lock()
		p := n.procs[id]
		n.mu.Unlock()
		running := false
		if p != nil {
			p.mu.Lock()
			if selected == "" {
				selected = p.model.ConfigDir
			}
			running = p.alive() && p.launcher == launcher && claudeprofile.SameSelection(p.model.ConfigDir, selected)
			held = running || p.alive() && p.workingLocked()
			p.mu.Unlock()
		}
		// When one id has several copies, the newest is the conversation (transcriptPath).
		// A recorded profile holding no copy (a launcher switch) would make Claude answer
		// "No conversation found": resume where the newest copy is. One holding only an
		// older copy (a rollback continued the conversation elsewhere) would resume from
		// the old point and drop the later turns, so it moves too, unless:
		//   - a live process of the conversation runs in it: the next message goes to
		//     that process, and the record keeps naming the profile it writes to;
		//   - the launcher sets its own profile and would refuse the newest copy's: an
		//     older copy in that profile resumes, whichever profile was recorded, as a
		//     conflict would refuse every message. With no copy there, nothing this
		//     launcher can open holds the conversation and the conflict stays.
		// A profile whose copy is the newest, its projects/ shared through a symlink
		// included, keeps the conversation. Copies with the same modification time are
		// a tie the recorded profile keeps.
		if path := n.transcriptPath(id); path != "" {
			if claudeprofile.FollowsNewerCopy(n.home, selected, path, running) {
				newest := claudeprofile.TranscriptSelection(n.home, path, n.legacyAssistantProfile(ctx, launcher))
				own, err := ownProfile()
				if err != nil {
					return "", err
				}
				selected = newest
				if to, err := normalize(newest); own != "" && (err != nil || !claudeprofile.SameSelection(to, own)) &&
					fileExists(claudeprofile.ProjectCopy(n.assistantConfigPath(own), path)) {
					// The wrapper's own profile holds an older copy: the only one it can resume. With no copy
					// there, every copy is where the wrapper cannot go, and the conflict below says so (#4310).
					selected = own
				}
			}
		}
		if selected == "" {
			selected = n.legacyAssistantProfile(ctx, launcher)
		}
	} else if asked != "" {
		selected = asked
	} else {
		selected = n.assistantLauncherProfile(ctx, launcher)
		if selected == "" {
			root := n.dir
			if root == "" {
				root = identity.DataDir(n.home)
			}
			selected = filepath.Join(root, "profiles", launcher)
		}
	}
	selected, err := normalize(selected)
	if err != nil {
		return "", err
	}
	// Another launcher's private profile this one is signed out of: resume where it is signed in (#11694). Not for a
	// start that names this very profile (a spawn after the send resolved it), nor for a launcher with a profile of its own.
	if resume && !held {
		if pinned, err := normalize(asked); asked == "" || err == nil && !claudeprofile.SameSelection(pinned, selected) {
			if own, err := ownProfile(); err == nil && own == "" {
				selected = n.signedInResume(ctx, id, launcher, selected)
			}
		}
	}
	if resume {
		profile := n.assistantConfigPath(selected)
		owner := filepath.Base(profile)
		// A managed connection's private profile is not the new launcher's
		// sign-in. Refuse before stopping the old process or delivering input,
		// including a provider-only model. Inspect the actual profile even if
		// an older node saved the wrong launcher (or no launcher) in state.
		if _, managed := n.managedCatalog(owner); managed && owner != launcher &&
			n.privateProfile(profile) && sameScopePath(profile, filepath.Join(n.assistantProfilesRoot(), owner)) {
			return "", refusal("assistant_launcher_profile_switch", i18n.T(i18n.From(ctx), "rpc-errors.assistant_launcher_profile_switch"), nil)
		}
	}
	if resume && asked != "" {
		explicit, err := normalize(asked)
		if err != nil {
			return "", err
		}
		if !claudeprofile.SameSelection(selected, explicit) {
			return "", errors.New("config_dir cannot move an existing conversation; start a new conversation instead")
		}
	}
	// A wrapper can override a prefix assignment. Refuse a conflicting wrapper
	// rather than claim to resume one profile while actually opening another.
	own, err := ownProfile()
	if err != nil {
		return "", err
	}
	if own != "" && !claudeprofile.SameSelection(selected, own) {
		return "", errors.New("config_dir conflicts with the launcher's own profile; restore that profile or use a compatible launcher")
	}
	return selected, nil
}

func (n *Node) assistantLauncherProfile(ctx context.Context, launcher string) string {
	var env map[string]string
	if l, managed := n.managedLauncher(launcher); managed {
		env = claudeProvider.Environment(l, "", "", true)
	} else if e, ok := n.launcherProfileEnv(ctx, launcher); ok { // not a login shell per message (#8947)
		env = e
	}
	return claudeprofile.LauncherSelection(n.home, launcher, env, n.claudeStartDir.Load())
}

// Capture the pre-change rules, only for a pre-existing unrecorded session (or
// an explicit new-session "legacy" request). Never guess the new private path.
func (n *Node) legacyAssistantProfile(ctx context.Context, launcher string) string {
	if own := n.assistantLauncherProfile(ctx, launcher); own != "" {
		return own
	}
	if launcher == "claude" {
		if d := n.claudeStartDir.Load(); d != nil && *d != "" {
			return proto.ExpandHome(*d, n.home)
		}
	}
	// Neither names one: the service's CLAUDE_CONFIG_DIR, or the one a login shell sets.
	dir := os.Getenv("CLAUDE_CONFIG_DIR")
	if recovery, _ := assistantRecoveryOf(ctx); recovery != nil {
		return claudeprofile.LegacySelection(n.home, dir, nil)
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := loginShell(ctx, claudeprofile.LegacySelectionProbe).Output()
	if err != nil {
		out = nil
	}
	return claudeprofile.LegacySelection(n.home, dir, out)
}

func (n *Node) assistantConfigDir(launcher, selected string) string {
	if n.sessionScope != nil {
		return n.sessionScope.claude
	}
	if selected == "" {
		root := n.dir
		if root == "" {
			root = identity.DataDir(n.home)
		}
		selected = filepath.Join(root, "profiles", launcher)
	}
	if selected == "default" {
		return ""
	}
	return proto.ExpandHome(selected, n.home)
}

func (n *Node) assistantConfigPath(selected string) string {
	return claudeprofile.Directory(n.home, selected)
}

func (n *Node) claudeProcessEnv(base []string, dir string) []string {
	if n.sessionScope != nil {
		dir = n.sessionScope.claude
	}
	return claudeprofile.Environment(base, dir)
}
