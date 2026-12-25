package prompts

import (
	"strings"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// DecisionReceiptID is the content identity of an authored message about answered
// decisions, never a pasted reference or a client-supplied delivery id.
func DecisionReceiptID(text string) string {
	meta, _ := readSourceMetadata(text)
	if !meta.personaAuthored() {
		return ""
	}
	head, _, _ := strings.Cut(injectedBody(text), "\n")
	env, ok := parseEnvelopeHeader(head)
	if !ok || env.Channel != proto.EnvelopeChannelSystem || !tellsAnswers(env.Kind) {
		return ""
	}
	return env.ID
}

// tellsAnswers: a message of this kind says what was decided, to go on with (resumed) or to act on (dispatch).
func tellsAnswers(kind string) bool {
	return kind == string(DecisionResumeWake) || kind == string(DecisionDispatchWake)
}

var checkpointAttr = lazyre.New(`\bcheckpoint="(rov_[0-9a-f]+)"`)

// RolloverCheckpoint looks only at leading context headers. A protected owner
// marker stops the walk, including when the owner quotes a real checkpoint.
func RolloverCheckpoint(text string) string {
	for {
		m := messageContextRe.FindStringSubmatch(text)
		if m == nil {
			return ""
		}
		if sourceKindRe.MatchString(m[1]) && UserAuthoredContext(text) {
			return ""
		}
		if id := checkpointAttr.FindStringSubmatch(m[1]); id != nil {
			return id[1]
		}
		text = text[len(m[0]):]
	}
}

// LegacyResumedDecisions reads the fields actually retained in earlier prompts.
// Call only after TranscriptInjection has established the delivery's provenance.
func LegacyResumedDecisions(text string) []proto.ResumedDecision {
	body := StripPersonaEnvelope(injectedBody(text))
	rows, ok := strings.CutPrefix(body, DecisionResumedMarker+"\n")
	if !ok {
		return nil
	}
	var out []proto.ResumedDecision
	for line := range strings.SplitSeq(rows, "\n") {
		line = strings.TrimPrefix(line, "- ")
		if !strings.HasPrefix(line, "decision=") {
			break
		}
		var r proto.ResumedDecision
		var evidence string
		for _, field := range []struct {
			k string
			v *string
		}{
			{"todo", &r.TodoID}, {"note", &r.Note}, {"evidence", &evidence}, {"ref", &r.ExternalRef}, {"outcome", &r.Status}, {"answer", &r.Answer}, {"kind", nil}, {"custom", nil}, {"title", &r.Question},
		} {
			if before, after, ok := strings.Cut(line, " "+field.k+"="); ok {
				if field.v != nil {
					*field.v = after
				}
				line = before
			}
		}
		r.ID = strings.TrimPrefix(line, "decision=")
		if r.ID == "" || strings.ContainsAny(r.ID, " \t") {
			continue
		}
		if evidence != "" {
			r.Evidence = []string{evidence}
		}
		out = append(out, r)
	}
	if len(out) == 1 {
		_, after, found := strings.Cut(rows, "\nThe owner ")
		if found {
			if _, q, ok := strings.Cut(after, "\""); ok {
				if title, _, ok := strings.Cut(q, "\""); ok {
					out[0].Question = title
				}
			}
			if _, todo, ok := strings.Cut(after, "kept as a decision of "); ok {
				out[0].TodoID, _, _ = strings.Cut(todo, ". Act on it")
			}
		}
	}
	return out
}
