package assistant

import (
	"context"
	"path"
	"slices"

	"github.com/shannon0321/jarvis/server/internal/assistant/rulefiles"
	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/prompts"
)

// A track's own directory (#13472): a track whose template is space has
// one on the assistant's machine, tracks/<slug> in the state directory, with its SPACE.md, inbox/, recordings/ and
// .space/. The manager names it on assistant.prepare (space); the node writes the first SPACE.md and the instructions,
// this baseline followed by the SPACE.md it reads there. The health space keeps its own directory and template.

// spaceTrack is registered track slug when it has a directory of its own here: not the health space (its own), not
// archived, its template space, its directory in this manager's tracks directory (tracks/<slug>), where every
// process tells its conversations from the path alone.
func (s *Service) spaceTrack(ctx context.Context, slug string) (trackEntry, bool) {
	e, ok := s.trackEntryOf(ctx, slug)
	if !ok || e.Archived || e.Config.Template != trackTemplateSpace || !identity.TrackDirOf(e.DirName, s.id) {
		return trackEntry{}, false
	}
	return e, true
}

// spaceTracks are the slugs of the tracks with a directory of their own here (spaceTrack), by slug.
func (s *Service) spaceTracks(ctx context.Context) []string {
	var out []string
	for _, e := range s.tracks(ctx) {
		if _, ok := s.spaceTrack(ctx, e.Slug); ok {
			out = append(out, e.Slug)
		}
	}
	slices.Sort(out)
	return out
}

// trackRel is track e's directory on a machine, relative to its home (node assistant.prepare), spelled as
// assistantRel is.
func trackRel(e trackEntry) string { return path.Join(compat.StateDir, e.DirName) }

// trackSpaceNode: machine's node keeps a track's directory (nodeproto.TrackSpaces).
func (s *Service) trackSpaceNode(machine string) bool {
	nodes, ok := s.physicalDevices().(nodeAnnouncer)
	return ok && nodes.NodeAnnounced(machine, nodeproto.TrackSpaces)
}

// spaceRules is the baseline of track e's instructions on machine here (prompts/assistant/space_rules.md); the
// node follows it with the track's SPACE.md.
func (s *Service) spaceRules(ctx context.Context, here string, e trackEntry) string {
	d, _, _ := s.spacePrompt(ctx, here, e)
	return prompts.RenderAssistantSpaceRules(d)
}

func (s *Service) spacePrompt(ctx context.Context, here string, e trackEntry) (prompts.AssistantSpaceRules, uint64, bool) {
	hello := s.hello(ctx)
	settings := s.settings(ctx)
	held, holdLayout := s.ruleFiles.Render(ctx, here, trackRel(e), rulefiles.Values{Notes: s.notesFor(ctx, settings), NotesRevision: settings.NotesRevision})
	d := prompts.AssistantSpaceRules{Name: hello.AssistantName, Owner: s.ownerName(ctx), Title: oneLine(e.Title), DirName: e.DirName,
		Notes: held.Notes, Language: answerLanguage(hello.Locale)}
	if d.Title == "" {
		d.Title = e.Slug
	}
	devices := s.devices(ctx)
	if i := slices.IndexFunc(devices, func(d Device) bool { return d.ID == here }); i >= 0 {
		if cwd := s.assistantCwd(devices[i]); cwd != "" {
			d.StateDir = path.Dir(cwd)
		}
	}
	return d, held.NotesRevision, holdLayout
}

// initialSpaceMD is the English scaffold for the track's first SPACE.md.
func (s *Service) initialSpaceMD(_ context.Context, e trackEntry) string {
	title := oneLine(e.Title)
	if title == "" {
		title = e.Slug
	}
	return prompts.RenderAssistantSpaceMD(prompts.AssistantSpaceMD{Title: title})
}
