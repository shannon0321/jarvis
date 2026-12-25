//go:build unix

package hubedge

import (
	"bufio"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// streamed is a long answer read as it comes: started once its first chunk is in, then the whole body (or what came
// before it was cut) and how its read ended.
type streamed struct {
	started chan struct{}
	result  chan streamResult
}

type streamResult struct {
	body string
	err  error
}

// stream asks for /stream: chunks lines spread over d, then the end line naming the slot that served it.
func (te *testEdge) stream(d time.Duration, chunks int) streamed {
	s := streamed{started: make(chan struct{}), result: make(chan streamResult, 1)}
	go func() {
		long := &http.Client{Timeout: d + 30*time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
		resp, err := long.Get(fmt.Sprintf("%s/stream?ms=%d&chunks=%d", te.url, d.Milliseconds(), chunks))
		if err != nil {
			close(s.started)
			s.result <- streamResult{err: err}
			return
		}
		defer resp.Body.Close()
		br := bufio.NewReader(resp.Body)
		first, err := br.ReadString('\n')
		close(s.started)
		rest, rerr := io.ReadAll(br)
		if err == nil {
			err = rerr
		}
		s.result <- streamResult{body: first + string(rest), err: err}
	}()
	return s
}

func wholeStream(chunks int, name, slot string) string {
	var b strings.Builder
	for i := range chunks {
		fmt.Fprintf(&b, "chunk %d\n", i)
	}
	fmt.Fprintf(&b, "end %s %s", name, slot)
	return b.String()
}

// order is what the slots appended to the order file: "activate v2", "exit v1", ...
func order(t *testing.T, path string) []string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

func before(lines []string, first, then string) bool {
	i, j := slices.Index(lines, first), slices.Index(lines, then)
	return i >= 0 && j >= 0 && i < j
}

// A build that changes no schema takes over at once: new requests go to it while the old slot finishes the long answer
// it was streaming, intact, and only then exits.
func TestOverlappedSwitchFinishesTheLongRequest(t *testing.T) {
	orderFile := filepath.Join(t.TempDir(), "order")
	t.Setenv(envTestOrder, orderFile)
	te := startEdge(t, "v1", nil)
	slot := strings.Fields(te.waitFor("v1"))[1]
	const chunks = 40
	long := te.stream(4*time.Second, chunks)
	<-long.started
	done, err := Switch(te.control, te.binary("v2"), te.binary("v1"), time.Minute, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !done.Overlap {
		t.Fatalf("the switch to a build without migrations did not overlap: %+v", done)
	}
	if body := te.waitFor("v2"); strings.Fields(body)[1] == slot {
		t.Fatalf("v2 serves under the draining slot's name %s", slot)
	}
	select {
	case r := <-long.result:
		t.Fatalf("the long answer ended before the new slot served new requests: %q %v", r.body, r.err)
	default:
	}
	r := <-long.result
	if want := wholeStream(chunks, "v1", slot); r.err != nil || r.body != want {
		t.Fatalf("the long answer across the overlapped switch: %q, %v; want it whole from v1", r.body, r.err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for !slices.Contains(order(t, orderFile), "exit v1") && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if lines := order(t, orderFile); !before(lines, "activate v2", "exit v1") {
		t.Fatalf("order %v: v2 should serve before v1 exits", lines)
	}
}

// A build with a migration (its standby does not say Overlap), and an edge told to be strict, keep the strict order:
// the old slot stops before the new one is activated, and a long answer is cut as before.
func TestStrictOrderForAMigrationBuild(t *testing.T) {
	for _, c := range []struct {
		name, to string
		strict   bool
	}{
		{"migration build", "m2", false},
		{"strict edge", "v2", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			orderFile := filepath.Join(t.TempDir(), "order")
			t.Setenv(envTestOrder, orderFile)
			te := startEdge(t, "v1", func(o *Options) { o.Strict = c.strict })
			slot := strings.Fields(te.waitFor("v1"))[1]
			long := te.stream(6*time.Second, 60)
			<-long.started
			done, err := Switch(te.control, te.binary(c.to), te.binary("v1"), time.Minute, nil)
			if err != nil {
				t.Fatal(err)
			}
			if done.Overlap {
				t.Fatalf("the switch to %s overlapped: %+v", c.to, done)
			}
			te.waitFor(c.to)
			if r := <-long.result; r.err == nil && r.body == wholeStream(60, "v1", slot) {
				t.Fatal("the long answer survived a strict switch: the old slot ran on beside the new one")
			}
			if lines := order(t, orderFile); !before(lines, "exit v1", "activate "+c.to) {
				t.Fatalf("order %v: v1 should exit before %s is activated", lines, c.to)
			}
		})
	}
}

// A switch while a drained slot still finishes its requests takes a name of its own: the drained slot's sockets stay
// its own until it exits, and its answer ends whole.
func TestSwitchWhileASlotDrains(t *testing.T) {
	te := startEdge(t, "v1", nil)
	first := strings.Fields(te.waitFor("v1"))[1]
	const chunks = 40
	long := te.stream(4*time.Second, chunks)
	<-long.started
	for _, to := range []string{"v2", "v1"} {
		if done, err := Switch(te.control, te.binary(to), "", time.Minute, nil); err != nil || !done.Overlap {
			t.Fatalf("switch to %s: %+v, %v", to, done, err)
		}
	}
	if now := strings.Fields(te.waitFor("v1"))[1]; now == first {
		t.Fatalf("v1 serves again under %s, the name the draining slot still has", first)
	}
	if r := <-long.result; r.err != nil || r.body != wholeStream(chunks, "v1", first) {
		t.Fatalf("the long answer across two switches: %q, %v", r.body, r.err)
	}
}
