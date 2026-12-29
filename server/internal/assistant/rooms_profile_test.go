package assistant

import (
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

// What a colleague of a shared chat sees of the owner is what the owner said of themselves.
func TestAColleagueSeesTheOwnersNameAndTeam(t *testing.T) {
	s, _ := newQuietServiceOn(t, todoTestDB(t))
	name, team := "Alice", "Order storage"
	if _, err := s.owner.Set(t.Context(), assistantwire.OwnerPut{Name: &name, Team: &team}); err != nil {
		t.Fatal(err)
	}
	p, err := s.roomProfile(t.Context())
	if err != nil || p.Name != name || p.Team != team || p.Hue == "" {
		t.Fatalf("%+v %v", p, err)
	}
}
