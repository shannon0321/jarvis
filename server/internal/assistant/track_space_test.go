package assistant

import (
	"context"
	"path"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
)

// spaceDevs are the manager's computers, whose nodes keep track directories unless old says otherwise.
type spaceDevs struct {
	*fleetDevs
	old bool
}

func (d spaceDevs) NodeAnnounced(_, capability string) bool {
	return !d.old && (capability == nodeproto.TrackSpaces)
}

// spaceTrackService is the health hub's assistant on a registry with a space track (qa-plain) and tracks that have
// no directory of their own here: one elsewhere, an archived one, one with another template.
func spaceTrackService(t *testing.T) (*Service, *fakeHub) {
	t.Helper()
	f := spaceHub()
	f.devices[0].Online = true
	gone := time.Unix(1_800_000_000, 0)
	st := &trackKindMemStore{trackRegistryStore: &trackRegistryStore{memStore: &memStore{}, rows: []managerstore.Track{
		{Slug: "qa-plain", Kind: trackKindSpace, Title: "QA plain", Template: trackTemplateSpace, Revision: 1},
		{Slug: "qa-elsewhere", Kind: trackKindSpace, Title: "QA elsewhere", Template: trackTemplateSpace, DirName: "kept/elsewhere", Revision: 1},
		{Slug: "qa-gone", Kind: trackKindSpace, Title: "QA gone", Template: trackTemplateSpace, ArchivedAt: &gone, Revision: 1},
		{Slug: "qa-health-like", Kind: trackKindSpace, Title: "QA health-like", Template: "health", Revision: 1},
	}}}
	s := newServiceOn(t, f, st)
	setSettings(t, s, func(v *Settings) { v.MachineID = "server" })
	return s, f
}

// A track whose template is space has a directory of its own (#13472): tracks/<slug> on the assistant's machine,
// prepared with its first SPACE.md and the space baseline, only on a node that keeps track directories; the health
// space and the assistant's own are prepared as before.
func TestSpaceTrackPrepare(t *testing.T) {
	ctx := context.Background()
	s, f := spaceTrackService(t)
	if got := s.spaceTracks(ctx); len(got) != 1 || got[0] != "qa-plain" {
		t.Fatalf("space tracks = %v, want qa-plain only", got)
	}
	d, _ := s.device(ctx, "server")
	if got := s.spaceCwd(ctx, d, "qa-plain"); got != "/home/me/.persona/tracks/qa-plain" {
		t.Errorf("qa-plain's directory = %q", got)
	}
	for _, slug := range []string{"qa-elsewhere", "qa-gone", "qa-health-like", "qa-unknown"} {
		if got := s.spaceCwd(ctx, d, slug); got != "" {
			t.Errorf("%s: directory %q, want none", slug, got)
		}
		if _, err := s.prepareSpace(ctx, "server", slug); err == nil {
			t.Errorf("%s: prepared", slug)
		}
	}
	if got := s.spaceCwd(ctx, d, testSpace); got != "" {
		t.Errorf("a track this registry does not know: directory %q, want none", got)
	}

	// A node that does not keep track directories is not asked.
	if _, err := s.prepareSpace(ctx, "server", "qa-plain"); err == nil || len(f.prepared) != 0 {
		t.Fatalf("an older node: %v, %d prepared", err, len(f.prepared))
	}
	s.refreshInstructions(ctx)
	if len(f.prepared) != 1 {
		t.Fatalf("an older node's refresh: %d prepared, want the assistant's", len(f.prepared))
	}

	s.devs = spaceDevs{fleetDevs: newFleetDevs()}
	f.prepared = nil
	if _, err := s.prepareSpace(ctx, "server", "qa-plain"); err != nil {
		t.Fatal(err)
	}
	p := f.prepared[0]
	space, _ := p["space"].(map[string]any)
	md, _ := p["rules_md"].(string)
	initial, _ := space["initial_space_md"].(string)
	trackDir := path.Join(compat.StateDir, "tracks/qa-plain")
	if p["dir"] != trackDir || space["slug"] != "qa-plain" || !strings.HasPrefix(initial, "# QA plain\n") {
		t.Errorf("prepare params: %v", p)
	}
	if !strings.Contains(md, "# Persona space: QA plain") || !strings.Contains(md, "`/home/me/.persona/tracks/qa-plain`") ||
		strings.Contains(md, "health assistant") || strings.Contains(md, "kb_update") {
		t.Errorf("qa-plain's instructions:\n%s", md)
	}

	// The refresh prepares the track too, and asks its node every time (its SPACE.md may have changed there).
	f.prepared = nil
	s.ruleFiles.ForgetAll()
	s.refreshInstructions(ctx)
	s.refreshInstructions(ctx)
	var dirs []string
	for _, p := range f.prepared {
		dirs = append(dirs, p["dir"].(string))
	}
	// The assistant's is written once, the track's node asked both times.
	if strings.Join(dirs, " ") != s.assistantRel()+" "+trackDir+" "+trackDir {
		t.Errorf("refreshed: %v", dirs)
	}
	if _, ok := f.prepared[0]["space"]; ok {
		t.Error("the assistant's own directory is prepared as a track")
	}
}

// A space track's baseline (#13472): the rules every assistant conversation keeps in every language, within 2 KB
// without the owner's notes.
func TestSpaceRules(t *testing.T) {
	ctx := context.Background()
	f := spaceHub()
	s := newTestService(t, f)
	e := trackEntry{Slug: "qa-plain", Kind: trackKindSpace, Title: "QA plain", Template: trackTemplateSpace, DirName: "tracks/qa-plain"}
	for _, locale := range []string{"", "zh-Hans", "en"} {
		f.hello.Locale = locale
		md := s.spaceRules(ctx, "server", e)
		for _, rule := range []string{
			"Decisions to confirm, lists, numbers, code or long content that the user must be able to read in full go in this turn's final reply, not only in the progress notes between tool calls.",
			"Every sentence you write for the user while working (notes between tool calls, progress, what you are waiting for) is in that language too, and does not switch to English because the code, logs or material you read are in English.",
		} {
			if !strings.Contains(md, rule) {
				t.Errorf("locale %q: no rule %q", locale, rule)
			}
		}
		if len(md) > 2048 {
			t.Errorf("locale %q: %d bytes, over 2 KB", locale, len(md))
		}
	}
}

// The space baseline and the first SPACE.md use English instructions.
func TestGoldenSpaceRules(t *testing.T) {
	ctx := context.Background()
	e := trackEntry{Slug: "qa-plain", Kind: trackKindSpace, Title: "Example space", Template: trackTemplateSpace, DirName: "tracks/qa-plain"}
	f := spaceHub()
	f.hello.Owner = "Example user"
	f.hello.OwnerNotes = "I run every day."
	f.hello.Locale = "en"
	s := newTestService(t, f)
	golden(t, "space_rules.en", s.spaceRules(ctx, "server", e))
	golden(t, "space_md.en", s.initialSpaceMD(ctx, e))
	s = newTestService(t, newFakeHub())
	golden(t, "space_rules.bare", s.spaceRules(ctx, "server", trackEntry{Slug: "qa-plain", DirName: "tracks/qa-plain"}))
}
