package node

import (
	"slices"
	"strings"
	"testing"
)

const cxUpdate0169 = "  Update available · 0.169.0 → 0.170.0\n\n› 1. Update now\n  2. Skip\n  3. Skip until next version\n\n  enter continue · esc skip\n"

func TestCodexUpdateOfferUsesEscapeOnly(t *testing.T) {
	for _, offer := range []string{cxUpdateOffer, cxUpdate0169, strings.Replace(cxUpdate0169, "› 1.", "  1.", 1)} {
		if keys := codexSkipUpdateKeys(offer); !slices.Equal(keys, []string{"escape"}) {
			t.Fatalf("update offer keys %v", keys)
		}
	}
	for _, other := range []string{
		cxTrust0153, cxReady,
		strings.Replace(cxUpdate0169, "3. Skip until next version", "3. Delete history", 1),
		strings.Replace(cxUpdate0169, "Update available", "Other setup", 1),
		cxUpdate0169 + "\n› Ask Codex to do anything\n",
	} {
		if keys := codexSkipUpdateKeys(other); keys != nil {
			t.Fatalf("keys %v for a different dialog or quoted offer", keys)
		}
	}
}
