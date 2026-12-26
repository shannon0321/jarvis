package knowledge

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	engine "github.com/shannon0321/jarvis/server/internal/knowledge"
)

// Lines are the main conversation's lines about changes of the owner's rules and memories; an undo is a line of its
// own that names the rule line it undid.
type Lines interface {
	Add(ctx context.Context, change engine.RuleChange) error
	AddMemory(ctx context.Context, change engine.MemoryChange) error
	// Line is the change line id tells of, and whether it was undone.
	Line(ctx context.Context, id string) (change engine.RuleChange, undone bool, err error)
	AddUndo(ctx context.Context, id string, change engine.RuleChange) error
}

// ownerSource marks the writes the owner makes in the app.
const ownerSource = "app/owner"

var errRuleRequest = errors.New("op is end, restore, clear_dispute or restore_dispute with a page, or undo with a line")

// rules are the owner's rules as Settings shows them.
func (d *Domain) rules(ctx context.Context) (assistantwire.KnowledgeRules, error) {
	out := assistantwire.KnowledgeRules{Rules: []assistantwire.KnowledgeRule{}, Ended: []assistantwire.KnowledgeRule{}}
	if !d.store.Mounted() {
		return out, nil
	}
	rules, err := d.store.Rules(ctx)
	if err != nil {
		return out, err
	}
	now := d.now()
	for _, r := range rules {
		row := assistantwire.KnowledgeRule{Page: r.Page, Rule: r.Text, Scope: r.Scope, Since: r.Since, Until: r.Until,
			Quotes: r.Quotes, Disputed: r.Disputed}
		switch {
		case r.InForce(now):
			out.Rules = append(out.Rules, row)
		case r.Status != "superseded":
			out.Ended = append(out.Ended, row)
		}
	}
	return out, nil
}

// changeRule is what the owner does to a rule in the app.
// For clear_dispute it returns the cleared dispute notes so the caller can offer undo.
func (d *Domain) changeRule(ctx context.Context, in assistantwire.KnowledgeRuleRequest) ([]string, error) {
	switch {
	case in.Op == assistantwire.KnowledgeRuleEnd && in.Page != "":
		_, err := d.store.EndRule(ctx, in.Page, ownerSource)
		return nil, err
	case in.Op == assistantwire.KnowledgeRuleRestore && in.Page != "":
		_, err := d.store.RestoreRule(ctx, in.Page, ownerSource)
		return nil, err
	case in.Op == assistantwire.KnowledgeRuleClearDispute && in.Page != "":
		cleared, _, err := d.store.ClearRuleDispute(ctx, in.Page, ownerSource)
		return cleared, err
	case in.Op == assistantwire.KnowledgeRuleRestoreDispute && in.Page != "" && len(in.Disputed) > 0:
		_, err := d.store.RestoreRuleDispute(ctx, in.Page, in.Disputed, ownerSource)
		return nil, err
	case in.Op == assistantwire.KnowledgeRuleUndo && in.Line != "" && d.lines != nil:
		change, undone, err := d.lines.Line(ctx, in.Line)
		if err != nil || undone { // a second press, or one on another device
			return nil, err
		}
		if _, err := d.store.UndoRule(ctx, change.Pages, ownerSource); err != nil {
			return nil, err
		}
		return nil, d.lines.AddUndo(ctx, in.Line, change)
	}
	return nil, errRuleRequest
}

func (d *Domain) serveRules(w http.ResponseWriter, r *http.Request) {
	var cleared []string
	if r.Method == http.MethodPost {
		var in assistantwire.KnowledgeRuleRequest
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10))
		dec.DisallowUnknownFields()
		if dec.Decode(&in) != nil {
			apierr.WriteCode(w, http.StatusBadRequest, "knowledge_rule_refused", i18n.Err("assistant-knowledge.rule_refused", i18n.Args{"reason": errRuleRequest.Error()}))
			return
		}
		var err error
		cleared, err = d.changeRule(r.Context(), in)
		switch {
		case errors.Is(err, engine.ErrRuleChangedSince):
			apierr.WriteCode(w, http.StatusConflict, "knowledge_rule_changed", i18n.Err("assistant-knowledge.rule_changed"))
			return
		case err != nil:
			apierr.WriteCode(w, http.StatusBadRequest, "knowledge_rule_refused", i18n.Err("assistant-knowledge.rule_refused", i18n.Args{"reason": err.Error()}))
			return
		}
	}
	rules, err := d.rules(r.Context())
	if err != nil {
		apierr.WriteCode(w, http.StatusServiceUnavailable, "knowledge_store_unavailable", i18n.Err("assistant-knowledge.store_unavailable"))
		return
	}
	rules.ClearedDisputed = cleared
	apierr.WriteJSON(w, rules)
}
