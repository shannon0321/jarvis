package nodeupdate

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The start time reads as ps prints it: an update begun by a version that asked ps is confirmed, or rolled back, by
// one that asks the kernel, and the other way round.
func TestProcessStartReadsAsPsPrintsIt(t *testing.T) {
	got, err := processStart(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	at, err := time.Parse(time.ANSIC, got)
	if err != nil || time.Since(at) < 0 || time.Since(at) > time.Hour {
		t.Fatalf("start %q (%v)", got, err)
	}
	c := func(name string, args ...string) (string, error) {
		cmd := exec.Command(name, args...)
		cmd.Env = append(os.Environ(), "LC_ALL=C", "TZ=UTC")
		out, err := cmd.Output()
		return strings.TrimSpace(string(out)), err
	}
	// ps prints strftime's %c; date does too, and runs where ps is refused.
	if want, err := c("date", "-r", strconv.FormatInt(at.Unix(), 10), "+%c"); err != nil || got != want {
		t.Fatalf("start %q, the C locale has %q (%v)", got, want, err)
	}
	if want, err := c("ps", "-p", strconv.Itoa(os.Getpid()), "-o", "lstart="); err == nil && got != want {
		t.Fatalf("start %q, ps says %q", got, want)
	}
	if got, err := processStart(1 << 30); err == nil {
		t.Fatalf("a process that does not exist started at %q", got)
	}
}
