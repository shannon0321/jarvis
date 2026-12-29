package speed

import (
	"slices"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestNativeSpeed(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		speed, tier string
	}{
		{speed: "fast", tier: "priority"},
		{speed: "ultrafast", tier: "ultrafast"},
		{speed: "standard", tier: "default"},
		{speed: "", tier: ""},
		{speed: "FAST", tier: ""},
		{speed: "ludicrous", tier: ""},
	} {
		if got := Tier(tc.speed); got != tc.tier {
			t.Errorf("Tier(%q) = %q, want %q", tc.speed, got, tc.tier)
		}
	}
}

func TestSpeedCatalogOnlyOffersAdvertisedChoices(t *testing.T) {
	t.Parallel()
	before := proto.LauncherModels{Models: []proto.AgentModel{{ID: "one", ServiceTiers: []proto.ServiceTier{{ID: "priority"}}}, {ID: "two"}}}
	got, err := Catalog(t.Context(), before)
	if err != nil || !slices.Equal(got.Models[0].Speeds, []string{"standard", "fast"}) || len(got.Models[1].Speeds) != 0 || before.Models[0].Speeds != nil {
		t.Fatalf("speed catalog: %+v %v", got, err)
	}
}
