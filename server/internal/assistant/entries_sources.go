package assistant

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// These are trusted card resolutions. Model-supplied quotes enter as inferred
// until H1b verifies them against their source messages.
func (s *Service) ledgerCardDecisions(ctx context.Context, ix proto.Interaction, r proto.Resolution, status string) error {
	st := s.entriesDB()
	if st == nil || status != "resolved" || ix.Kind != proto.IxQuestion || ix.Secret || len(ix.Fields) > 0 || r.Dismiss || r.Cancel || r.AnsweredBy != "" {
		return nil
	}
	if s.isGuest(ctx, ix.MachineID, ix.SessionID) || s.isWorkMachine(ix.MachineID) {
		return nil
	}
	for _, q := range ix.Questions {
		answer, ok := r.Answers[q.Question]
		if !ok || strings.TrimSpace(answer) == "" {
			continue
		}
		options := []string{}
		selected := []string{}
		rejected := []string{}
		for _, o := range q.Options {
			options = append(options, o.Label)
		}
		// Resolution answers are display text, possibly a free-form answer or a
		// multi-selection. Preserve the exact answer rather than guessing splits.
		if !slices.Contains(options, answer) {
			options = append(options, answer)
		}
		selected = append(selected, answer)
		if !q.MultiSelect {
			for _, o := range q.Options {
				if o.Label != answer {
					rejected = append(rejected, o.Label)
				}
			}
		}
		e := proto.AssistantEntry{ID: entrySourceID("card", ix.MachineID, ix.ID, q.Question), Type: "decision", Text: q.Question + ": " + answer, Quote: answer,
			OriginSpace: s.entriesSourceSpace(ctx, ix.MachineID, ix.SessionID), Source: proto.AssistantEntrySource{Machine: ix.MachineID, Session: ix.SessionID, Card: ix.ID}, Scope: proto.AssistantEntryScope{Executor: "system", Machine: []string{ix.MachineID}, Personal: true},
			Trust: "user_verbatim", By: "user", Status: "active", Decision: &proto.AssistantEntryDecision{Options: options, Selected: selected, Rejected: rejected, Reason: r.Reason, Reversible: ix.Reversible}}
		if _, err := st.AppendAssistantEntry(ctx, e); err != nil {
			return err
		}
	}
	return nil
}

func entrySourceID(parts ...string) string {
	b, _ := json.Marshal(parts)
	sum := sha256.Sum256(b)
	return "entry_" + hex.EncodeToString(sum[:16])
}

func (s *Service) entriesSourceSpace(ctx context.Context, machine, session string) string {
	if row, ok := s.session(ctx, machine, session); ok {
		return spaceOf(row)
	}
	return ""
}
