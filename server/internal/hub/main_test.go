package hub

import (
	"context"
	"log"
	"os"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/db/dbtest"
	"github.com/shannon0321/jarvis/server/internal/manager"
	"github.com/shannon0321/jarvis/server/internal/testhome"
	"github.com/shannon0321/jarvis/server/internal/update"
)

// TestMain isolates the tests from the live profile. The binary also acts as a
// fixture process for the assistant and listening-socket tests.
func TestMain(m *testing.M) {
	listenHelpers()
	if os.Getenv("PERSONA_TEST_ASSISTANT") == "1" {
		if err := manager.RunAssistant(context.Background(), update.Build{Version: "test"}, os.Stdin); err != nil {
			log.Fatal(err)
		}
		return
	}
	os.Exit(testhome.Main(func() int { return dbtest.Main(m) }))
}

// The package's tests never see the developer's HOME or PERSONA_HOME (testhome); the two tests that start the
// assistant need a database and skip in CI, this one keeps the TestMain wiring from being dropped there.
func TestTestsRunInAThrowAwayHome(t *testing.T) {
	if !testhome.Active() || os.Getenv("PERSONA_HOME") != "" {
		t.Fatalf("not isolated: active %v, PERSONA_HOME %q", testhome.Active(), os.Getenv("PERSONA_HOME"))
	}
}
