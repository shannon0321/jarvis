package inbox

import (
	"context"
	"os"
	"os/exec"
	"testing"
	"time"
)

var raceEnabled bool

// isolated runs the calling test again in a fresh process and reports whether this is that process. TotalAlloc is
// process-wide and other tests can leave asynchronous work alive, so allocation bounds are measured there; the parent
// returns once the child passed.
func isolated(t *testing.T) bool {
	t.Helper()
	const child = "PERSONA_TEST_ALLOCATION_CHILD"
	if os.Getenv(child) == "1" {
		return true
	}
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^"+t.Name()+"$", "-test.count=1")
	cmd.Env = append(os.Environ(), child+"=1")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("isolated allocation check: %v\n%s", err, output)
	}
	return false
}
