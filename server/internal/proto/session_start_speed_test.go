package proto

import (
	"slices"
	"testing"
)

func TestSessionStartSpeedVocabulary(t *testing.T) {
	if !slices.Equal(Speeds, []string{"standard", "fast", "ultrafast"}) {
		t.Fatalf("shared speeds = %v, want standard, fast, ultrafast", Speeds)
	}
}
