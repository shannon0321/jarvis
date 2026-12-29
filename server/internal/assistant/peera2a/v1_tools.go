package peera2a

import (
	"context"
	"encoding/json"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/a2acard"
	"github.com/shannon0321/jarvis/server/internal/a2aengine"
	"github.com/shannon0321/jarvis/server/internal/a2awire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/prompts"
)

// Progressive disclosure: the four A2A tools stay four, and what they show of an external Agent grows only as the
// caller asks for it.
//
//	L0  a2a_sessions                      each peer in at most l0Bytes, at most l0Peers of them and a "more" line;
//	    a2a_sessions query=…              the l0Hits best skills (peer:<id>#skill:<sid>) in at most l0SearchBytes
//	L1  a2a_read peer:<id>                its card, summarized, in at most l1Bytes
//	L2  a2a_read peer:<id>#skill:<sid>    one skill in full, in at most l2Bytes
//	    a2a_read xa2a_…                   a task, in at most taskBytes
//	    a2a_read xa2a_…#artifact:<aid>    an artifact's content, cut at artifactBytes
//
// Whatever the agent said about itself or produced is cleaned and wrapped as untrusted (prompts.RenderUntrustedPeer).
const (
	l0Bytes        = 180
	l0Peers        = 20
	l0Hits         = 5
	l0SearchBytes  = 600
	l1Bytes        = 6 << 10
	l2Bytes        = 2 << 10
	taskBytes      = 3 << 10
	artifactBytes  = 32 << 10
	viewPartRunes  = 4000
	l1RecentTasks  = 5
	l1SkillsListed = 40
)

// peerL0 is a peer in a2a_sessions.
type peerL0 struct {
	Kind      string `json:"kind"`
	SessionID string `json:"session_id"`
	Title     string `json:"title"`
	About     string `json:"about,omitempty"`
	Status    string `json:"status"`
	Skills    int    `json:"skills,omitempty"`
}

// fitL0 clips a peer's line to l0Bytes: its about first, then its title.
func fitL0(v peerL0) peerL0 {
	for {
		raw, _ := json.Marshal(v)
		over := len(raw) - l0Bytes
		switch {
		case over <= 0:
			return v
		case v.About != "":
			v.About = clipBytes(v.About, len(v.About)-over-3)
		default:
			v.Title = clipBytes(v.Title, max(len(v.Title)-over-3, 8))
			raw, _ = json.Marshal(v)
			if len(raw) <= l0Bytes || len(v.Title) <= 8 {
				return v
			}
		}
	}
}

// clipBytes cuts s to at most n bytes on a rune boundary, marking the cut; "" when nothing fits.
func clipBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	if n <= 3 {
		return ""
	}
	cut := n - len("…")
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return strings.TrimSpace(s[:cut]) + "…"
}

func peerStatus(p managerstore.A2APeer) string {
	switch {
	case standard(p.Binding) && p.ReviewState != ReviewApproved:
		return "paused_review"
	case leased(p.Binding):
		return "available_pull"
	}
	return "available"
}

// PeerSessions lists the enabled peers for a2a_sessions (L0).
func (d *Domain) PeerSessions(ctx context.Context) ([]any, error) {
	st, err := d.store()
	if err != nil {
		return nil, err
	}
	rows, err := st.A2APeers(ctx)
	if err != nil {
		return nil, err
	}
	var out []any
	listed := 0
	for _, p := range rows {
		if !p.Enabled {
			continue
		}
		if listed++; listed > l0Peers {
			continue
		}
		v := toPeer(p)
		line := peerL0{Kind: "external", SessionID: a2awire.PeerPrefix + p.ID, Title: a2acard.CleanText(v.Name),
			About: a2acard.CleanText(strings.Join(strings.Fields(v.Description), " ")), Status: peerStatus(p),
			Skills: len(v.Capabilities)}
		out = append(out, fitL0(line))
	}
	if listed > l0Peers {
		out = append(out, struct {
			Kind  string `json:"kind"`
			Count int    `json:"count"`
			Hint  string `json:"hint"`
		}{"more", listed - l0Peers, "a2a_sessions query=<what you need> finds the right peer:<id>#skill:<sid>"})
	}
	return out, nil
}

// hit is a skill a2a_sessions query found.
type hit struct {
	SessionID string `json:"session_id"`
	Name      string `json:"name"`
	Score     int    `json:"score"`
}

// queryTerms are a query's words, lower-case; a run of Han characters also gives its bigrams.
func queryTerms(q string) []string {
	var out []string
	for _, w := range strings.FieldsFunc(strings.ToLower(q), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		out = append(out, w)
		rs := []rune(w)
		if len(rs) > 2 && unicode.Is(unicode.Han, rs[0]) {
			for i := 0; i+1 < len(rs); i++ {
				out = append(out, string(rs[i:i+2]))
			}
		}
	}
	return out
}

func score(terms []string, strong, weak string) int {
	n := 0
	for _, t := range terms {
		if strings.Contains(strong, t) {
			n += 3
		}
		if strings.Contains(weak, t) {
			n++
		}
	}
	return n
}

// PeerSearch finds the skills of the usable peers that best match query: a local, deterministic word match over
// their approved cards (skill id, name and tags weigh most; description, examples and the peer's name less).
func (d *Domain) PeerSearch(ctx context.Context, query string) (any, error) {
	terms := queryTerms(query)
	if len(terms) == 0 {
		return nil, badRequest("query needs at least one word")
	}
	st, err := d.store()
	if err != nil {
		return nil, err
	}
	rows, err := st.A2APeers(ctx)
	if err != nil {
		return nil, err
	}
	var hits []hit
	for _, p := range rows {
		if !p.Enabled || peerStatus(p) == "paused_review" {
			continue
		}
		card, ok := approvedCard(p)
		if !ok {
			continue
		}
		peerWords := strings.ToLower(p.ID + " " + card.Name)
		for _, s := range card.Skills {
			strong := strings.ToLower(s.ID + " " + s.Name + " " + strings.Join(s.Tags, " "))
			weak := strings.ToLower(s.Description+" "+strings.Join(s.Examples, " ")) + " " + peerWords
			if n := score(terms, strong, weak); n > 0 {
				hits = append(hits, hit{SessionID: a2awire.PeerPrefix + p.ID + a2awire.SkillFragment + s.ID,
					Name: a2acard.CleanText(s.Name), Score: n})
			}
		}
	}
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].Score != hits[j].Score {
			return hits[i].Score > hits[j].Score
		}
		return hits[i].SessionID < hits[j].SessionID
	})
	hits = hits[:min(len(hits), l0Hits)]
	for {
		raw, _ := json.Marshal(map[string]any{"hits": hits})
		if len(raw) <= l0SearchBytes || len(hits) == 0 {
			break
		}
		longest := 0
		for i := range hits {
			if len(hits[i].Name) > len(hits[longest].Name) {
				longest = i
			}
		}
		if len(hits[longest].Name) <= 12 {
			hits = hits[:len(hits)-1]
			continue
		}
		hits[longest].Name = clipBytes(hits[longest].Name, len(hits[longest].Name)-(len(raw)-l0SearchBytes)-3)
	}
	if hits == nil {
		hits = []hit{}
	}
	return map[string]any{"hits": hits}, nil
}

// untrusted wraps what peer said as untrusted data for a model.
func untrusted(peer string, v any) string {
	raw, _ := json.Marshal(v)
	return prompts.RenderUntrustedPeer(prompts.UntrustedPeer{Peer: peer, Body: string(raw)})
}

// fitJSON marshals head and the wrapped body within limit, shrinking body's slices and strings with shrink until it
// fits.
func fitText(head any, peer string, limit int, body func(level int) any) string {
	headRaw, _ := json.Marshal(head)
	for level := 0; ; level++ {
		b := body(level)
		out := string(headRaw)
		if b != nil {
			out += "\n" + untrusted(peer, b)
		}
		if len(out) <= limit || level > 12 {
			return clipBytes(out, limit)
		}
	}
}

// shrink is how many of n items, or runes, a level keeps.
func shrink(n, level int) int { return max(n>>level, 1) }

// PeerRead reads, by address: a peer's card (peer:<id>), one of its skills (peer:<id>#skill:<sid>), a delegated task
// (xa2a_…) or one of its artifacts (xa2a_…#artifact:<aid>).
func (d *Domain) PeerRead(ctx context.Context, id string) (any, error) {
	addr, ok := a2awire.ParseAddress(id)
	if !ok {
		return nil, badRequest("session_id must be peer:<id>, peer:<id>#skill:<sid>, xa2a_… or xa2a_…#artifact:<aid>")
	}
	st, err := d.store()
	if err != nil {
		return nil, err
	}
	switch {
	case addr.Task != "" && addr.Artifact != "":
		return d.readArtifact(ctx, st, addr)
	case addr.Task != "":
		return d.readTask(ctx, st, addr.Task)
	}
	p, found, err := st.A2APeer(ctx, addr.Peer)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, errPeerUnknown
	}
	if addr.Skill != "" {
		return readSkill(p, addr.Skill)
	}
	return d.readPeer(ctx, p)
}

// readPeer is L1: Persona's facts about the peer, its recent tasks, and its card summarized.
func (d *Domain) readPeer(ctx context.Context, p managerstore.A2APeer) (string, error) {
	v := toPeer(p)
	tasks, err := d.List(ctx, ListQuery{PeerID: p.ID, Limit: l1RecentTasks})
	if err != nil {
		return "", err
	}
	type line struct {
		TaskID string `json:"task_id"`
		State  string `json:"state"`
		At     string `json:"updated_at"`
	}
	recent := []line{}
	for _, t := range tasks {
		recent = append(recent, line{t.ID, t.State, t.UpdatedAt.Format("2006-01-02T15:04Z07:00")})
	}
	head := map[string]any{"session_id": a2awire.PeerPrefix + p.ID, "kind": "external", "binding": v.Binding,
		"trust_zone": v.TrustZone, "status": peerStatus(p), "enabled": v.Enabled, "tasks": recent,
		"next": "a2a_read peer:" + p.ID + "#skill:<sid> reads a skill; a2a_send peer:" + p.ID + "#skill:<sid> aims a task at it"}
	card, ok := approvedCard(p)
	if !ok {
		return fitText(head, p.ID, l1Bytes, func(int) any {
			return map[string]any{"name": v.Name, "description": a2acard.CleanText(v.Description), "capabilities": v.Capabilities}
		}), nil
	}
	return fitText(head, p.ID, l1Bytes, func(level int) any {
		type skill struct {
			ID   string   `json:"id"`
			Name string   `json:"name"`
			Tags []string `json:"tags,omitempty"`
		}
		skills := []skill{}
		for _, s := range card.Skills[:min(len(card.Skills), shrink(l1SkillsListed, level))] {
			skills = append(skills, skill{s.ID, clip(s.Name, 80), s.Tags[:min(len(s.Tags), 4)]})
		}
		out := map[string]any{"name": card.Name, "description": clip(card.Description, shrink(1500, level)),
			"version": card.Version, "skills": skills, "skill_count": len(card.Skills)}
		if card.Provider != nil {
			out["provider"] = card.Provider.Organization
		}
		return out
	}), nil
}

// readSkill is L2: one skill of the approved card in full.
func readSkill(p managerstore.A2APeer, sid string) (string, error) {
	card, ok := approvedCard(p)
	if !ok {
		return "", badRequest("peer " + p.ID + " has no approved card with skills")
	}
	for _, s := range card.Skills {
		if s.ID != sid {
			continue
		}
		head := map[string]any{"session_id": a2awire.PeerPrefix + p.ID + a2awire.SkillFragment + s.ID,
			"status": peerStatus(p), "send": "a2a_send session_id=peer:" + p.ID + "#skill:" + s.ID}
		return fitText(head, p.ID, l2Bytes, func(level int) any {
			return map[string]any{"id": s.ID, "name": s.Name, "description": clip(s.Description, shrink(1200, level)),
				"tags": s.Tags[:min(len(s.Tags), shrink(12, level))], "examples": s.Examples[:min(len(s.Examples), shrink(3, level))],
				"input_modes": s.InputModes, "output_modes": s.OutputModes}
		}), nil
	}
	return "", badRequest("peer " + p.ID + " lists no skill " + sid)
}

// readTask is a delegated task in at most taskBytes: Persona's record, and the agent's words wrapped.
func (d *Domain) readTask(ctx context.Context, st Store, id string) (string, error) {
	det, err := d.Get(ctx, id)
	if err != nil {
		return "", err
	}
	type artifact struct {
		ID    string `json:"artifact_id"`
		Name  string `json:"name,omitempty"`
		Bytes int    `json:"bytes"`
	}
	arts := []artifact{}
	for _, a := range det.Artifacts {
		arts = append(arts, artifact{a.ArtifactID, clip(a.Name, 60), a.Bytes})
	}
	events := det.Events[max(len(det.Events)-5, 0):]
	type event struct {
		State string `json:"state"`
		By    string `json:"by"`
		At    string `json:"at"`
	}
	evs := []event{}
	for _, e := range events {
		evs = append(evs, event{e.State, e.Source, e.At.Format("2006-01-02T15:04Z07:00")})
	}
	head := map[string]any{"task_id": det.ID, "peer": a2awire.PeerPrefix + det.PeerID, "binding": det.Binding,
		"state": det.State, "a2a_state": det.A2AState, "intent": det.Intent, "skill": det.SkillHint,
		"instruction": clip(det.Instruction, 300), "returns_to": det.CallbackRef, "artifacts": arts, "events": evs,
		"updated_at": det.UpdatedAt.Format("2006-01-02T15:04Z07:00")}
	if len(arts) > 0 {
		head["read_artifact"] = "a2a_read session_id=" + det.ID + "#artifact:<artifact_id>"
	}
	if det.State == StateNeedsInput && det.Binding != string(a2awire.BindingPersonaPush) {
		head["answer"] = "a2a_send session_id=" + det.ID + " text=<your answer>"
	}
	if det.Summary == "" && det.Error == "" {
		return fitText(head, det.PeerID, taskBytes, func(int) any { return nil }), nil
	}
	return fitText(head, det.PeerID, taskBytes, func(level int) any {
		return map[string]any{"summary": clip(det.Summary, shrink(1600, level)), "error": clip(det.Error, shrink(400, level))}
	}), nil
}

// readArtifact is an artifact's content, its text cut at artifactBytes.
func (d *Domain) readArtifact(ctx context.Context, st Store, addr a2awire.Address) (string, error) {
	r, found, err := st.PeerTask(ctx, addr.Task)
	if err != nil {
		return "", err
	}
	if !found {
		return "", errNotFound
	}
	arts, err := st.PeerTaskArtifacts(ctx, addr.Task)
	if err != nil {
		return "", err
	}
	for _, a := range arts {
		if a.ArtifactID != addr.Artifact {
			continue
		}
		var parts []a2awire.Part
		_ = json.Unmarshal(a.Parts, &parts)
		text := a2acard.CleanText(a2aengine.PartsText(parts))
		head := map[string]any{"task_id": r.ID, "artifact_id": a.ArtifactID, "name": a2acard.CleanText(a.Name),
			"bytes": len(text)}
		if len(text) > artifactBytes-1024 {
			head["truncated"] = "the first " + strconv.Itoa(artifactBytes-1024) + " of " + strconv.Itoa(len(text)) +
				" bytes; the owner sees it whole in the delegated task"
			text = clipBytes(text, artifactBytes-1024)
		}
		return prompts.RenderUntrustedPeer(prompts.UntrustedPeer{Peer: r.PeerID, Body: mustText(head) + "\n" + text}), nil
	}
	return "", badRequest("task " + addr.Task + " has no artifact " + addr.Artifact)
}

func mustText(v any) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}

// artifactView is an artifact as the API shows it, each text part clipped to n runes.
func artifactView(a managerstore.PeerArtifact, n int) ArtifactView {
	var parts []a2awire.Part
	_ = json.Unmarshal(a.Parts, &parts)
	out := ArtifactView{ArtifactID: a.ArtifactID, Name: a.Name, Description: a.Description, Parts: []PartView{},
		Bytes: a.Bytes, UpdatedAt: a.UpdatedAt}
	for _, p := range parts {
		v := PartView{Kind: p.Kind(), MediaType: p.MediaType, Filename: p.Filename}
		switch v.Kind {
		case a2awire.PartText:
			v.Text = clip(*p.Text, n)
		case a2awire.PartData:
			if len(p.Data) <= n {
				v.Data = p.Data
			} else {
				v.Text, v.Bytes = clip(string(p.Data), n), len(p.Data)
			}
		case a2awire.PartURL:
			v.URL = *p.URL
		case a2awire.PartRaw:
			v.Bytes = len(p.Raw)
		}
		out.Parts = append(out.Parts, v)
	}
	return out
}
