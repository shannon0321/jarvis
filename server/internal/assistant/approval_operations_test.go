package assistant

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	approvalops "github.com/shannon0321/jarvis/server/internal/approval"
	"github.com/shannon0321/jarvis/server/internal/assistant/models"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestClarifiedApprovalRejectsStaleSetting(t *testing.T) {
	ft := newFleetTest(t)
	preparedTestConversation(ft)
	setSettings(t, ft.s, func(v *Settings) { on := true; v.MainTasksQuiet = &on })
	initial, err := ft.s.setMainTasksQuiet(context.Background(), json.RawMessage(`false`))
	if err != nil {
		t.Fatal(err)
	}
	proposal := initial.card(ft.s.lang(context.Background()))
	toolDone := make(chan approvalops.Outcome, 1)
	go func() {
		now := time.Now().UTC()
		out, err := ft.s.waitPreparedCard(context.Background(), proto.Interaction{ID: "ix_stale_setting", MachineID: "mac", SessionID: "s1",
			Kind: proto.IxPermission, ToolName: "persona_settings", Summary: proposal, SessionTitle: "Persona",
			CreatedAt: now, ExpiresAt: now.Add(settingCardWait)}, approvalops.Operation{
			Replacement: "mac\x00s1\x00setting\x00assistant.main_tasks_quiet",
			Apply: func(ctx context.Context, _ proto.Resolution) (string, error) {
				fresh, err := ft.s.setMainTasksQuiet(ctx, json.RawMessage(`false`))
				if err != nil || fresh == nil || fresh.apply == nil || fresh.card(ft.s.lang(ctx)) != proposal {
					return "", approvalops.ErrStale
				}
				return fresh.apply(ctx)
			},
		})
		if err != nil {
			t.Error(err)
		}
		toolDone <- out
	}()
	cards := ft.waitPending(1)
	if len(cards) != 1 {
		t.Fatalf("setting card = %+v", cards)
	}
	// The current value changes after the visible before→after proposal was
	// prepared. Rebuilding now yields no change, so the old apply must not run.
	setSettings(t, ft.s, func(v *Settings) { off := false; v.MainTasksQuiet = &off })
	allow := true
	if err := ft.s.resolve(cards[0].ID, proto.Resolution{Allow: &allow}); err != nil {
		t.Fatal(err)
	}
	select {
	case out := <-toolDone:
		if !strings.Contains(out.Text, "Nothing was applied") || !strings.Contains(out.Text, "fresh approval") {
			t.Fatalf("stale setting result = %q", out.Text)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("setting tool did not finish")
	}
	if off := ft.s.mainTasksQuiet(context.Background()); off {
		t.Fatal("stale setting apply changed the value back")
	}
}

func TestClarifiedModelTierApprovalKeepsOriginalRevisionGuard(t *testing.T) {
	ft := newFleetTest(t)
	preparedTestConversation(ft)
	putTierProfiles(t, ft.s, "economy", map[string]ModelTier{"review": {Launcher: "claude"}}, nil)
	change, err := ft.s.setModelTiers(context.Background(), json.RawMessage(`{"tier":"review","remove":true}`))
	if err != nil {
		t.Fatal(err)
	}
	toolDone := make(chan approvalops.Outcome, 1)
	go func() {
		now := time.Now().UTC()
		out, err := ft.s.waitPreparedCard(context.Background(), proto.Interaction{ID: "ix_stale_tier", MachineID: "mac", SessionID: "s1",
			Kind: proto.IxPermission, ToolName: "persona_settings", Summary: change.card(ft.s.lang(context.Background())), SessionTitle: "Persona",
			CreatedAt: now, ExpiresAt: now.Add(settingCardWait)}, approvalops.Operation{
			Replacement: "mac\x00s1\x00setting\x00model_profiles.tiers",
			Apply: func(ctx context.Context, _ proto.Resolution) (string, error) {
				return change.apply(ctx)
			},
		})
		if err != nil {
			t.Error(err)
		}
		toolDone <- out
	}()
	cards := ft.waitPending(1)
	if len(cards) != 1 {
		t.Fatalf("model-tier card = %+v", cards)
	}
	// This profile edit does not change the visible tier before/after text, but
	// it advances the revision. Rebuilding from current state must not rebase
	// the old card and remove a tier from a profile the owner never approved.
	edited, _ := storedTiers(t, ft.s)
	for i := range edited.Profiles {
		if edited.Profiles[i].ID == "economy" {
			edited.Profiles[i].Description = "edited while pending"
		}
	}
	edited.Revision++
	if err := ft.s.store().PutSetting(context.Background(), models.ProfilesKey, edited); err != nil {
		t.Fatal(err)
	}
	allow := true
	if err := ft.s.resolve(cards[0].ID, proto.Resolution{Allow: &allow}); err != nil {
		t.Fatal(err)
	}
	select {
	case out := <-toolDone:
		if !strings.Contains(out.Text, "Nothing was applied") || !strings.Contains(out.Text, "changed after the card") {
			t.Fatalf("stale model-tier result = %q", out.Text)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("model-tier tool did not finish")
	}
	profiles, _ := storedTiers(t, ft.s)
	if _, ok := tierOf(profiles, "economy", "review"); !ok {
		t.Fatal("the stale card removed the tier")
	}
}
