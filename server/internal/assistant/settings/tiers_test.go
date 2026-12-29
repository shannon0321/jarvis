package settings

import (
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

func TestCheckModelTiers(t *testing.T) {
	if CheckTierModel("review", assistantwire.ModelTier{Launcher: "claude", Model: "x;rm"}) == nil || CheckTierModel("review", assistantwire.ModelTier{Launcher: "claude", Model: "gw/model-x[1m]"}) != nil {
		t.Error("CheckTierModel")
	}
	for name, tier := range map[string]assistantwire.ModelTier{
		"long description":     {Launcher: "claude", Description: strings.Repeat("长", modelTierAbout+1)},
		"two-line description": {Launcher: "claude", Description: "one\ntwo"},
		"unknown mode":         {Launcher: "claude", PermissionMode: "sometimes"},
		"long title":           {Launcher: "claude", Title: strings.Repeat("长", modelTierTitle+1)},
		"two-line title":       {Launcher: "claude", Title: "one\ntwo"},
	} {
		if err := CheckTiers(map[string]assistantwire.ModelTier{"review": tier}); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	for _, launcher := range []string{"codex"} {
		if err := CheckTiers(map[string]assistantwire.ModelTier{"review": {Launcher: launcher, PermissionMode: "plan"}}); err != nil {
			t.Errorf("a mode on %s: %v", launcher, err)
		}
	}
	tiers := map[string]assistantwire.ModelTier{"review": {Launcher: "claude", Model: "gw/model-x[1m]", Description: "  Code review  ", Title: " 审查 "}}
	if err := CheckTiers(tiers); err != nil || tiers["review"].Description != "Code review" || tiers["review"].Title != "审查" {
		t.Fatalf("a good tier: %v %+v", err, tiers)
	}
}

func TestApplyToIdleSessionsGoesWithASetAndNeverWithARemove(t *testing.T) {
	t.Parallel()
	e, err := ParseTierEdit([]byte(`{"tier":"work","model":"new","apply_to_idle_sessions":true}`))
	if err != nil || !e.ApplyToIdleSessions {
		t.Fatalf("%+v %v", e, err)
	}
	for _, raw := range []string{`{"tier":"work","remove":true,"apply_to_idle_sessions":true}`, `{"tier":"work","apply_to_idle_sessions":true}`} {
		if _, err := ParseTierEdit([]byte(raw)); err == nil {
			t.Fatalf("%s accepted", raw)
		}
	}
}

func TestTierSelectorsAreUnambiguous(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{
		`{"tiers":[],"model":"m"}`, `{"tiers":["a","Bad"],"model":"m"}`,
		`{"tier":"a","tiers":["b"],"model":"m"}`, `{"tier":"a","all":true,"model":"m"}`,
		`{"tiers":["b"],"all":true,"model":"m"}`, `{"tiers":["a"],"except":["b"],"model":"m"}`,
		`{"all":true,"except":["Bad"],"model":"m"}`, `{"all":true,"remove":true}`,
	} {
		if _, err := ParseTierEdit([]byte(raw)); err == nil {
			t.Errorf("%s accepted", raw)
		}
	}
}
