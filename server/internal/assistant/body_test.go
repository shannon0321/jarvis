package assistant

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"runtime"
	"runtime/debug"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// startBody is what POST /api/v1/assistant/conversations decodes (start.go).
type startBody struct {
	Prompt         string        `json:"prompt"`
	Images         []proto.Image `json:"images"`
	Launcher       string        `json:"launcher"`
	PermissionMode string        `json:"permission_mode"`
	Effort         string        `json:"effort"`
	Main           bool          `json:"main"`
	Purpose        string        `json:"purpose"`
	MachineID      string        `json:"machine_id"`
	Space          string        `json:"space"`
	ReportTasks    bool          `json:"report_tasks"`
	Guest          *GuestSpec    `json:"guest"`
}

// TestRelayedBodyReads: a relayed request's body reads as before (bytes.NewReader), and is read once decoded.
func TestRelayedBodyReads(t *testing.T) {
	body := []byte(`{"prompt":"a"} trailing`)
	seen := map[string]string{}
	for _, p := range []assistantwire.HTTPRequest{
		{Method: http.MethodPost, Path: "/read", Body: body},
		{Method: http.MethodPost, Path: "/copy", Body: body},
		{Method: http.MethodPost, Path: "/decode", Body: body},
		{Method: http.MethodPost, Path: "/empty"},
	} {
		_, err := serveHTTP(context.Background(), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var b bytes.Buffer
			var err error
			switch r.URL.Path {
			case "/read":
				_, err = b.ReadFrom(struct{ io.Reader }{r.Body})
			case "/copy":
				_, err = io.Copy(&b, r.Body)
			case "/decode":
				var in startBody
				err = decodeLargeBody(w, r, &in, 1<<20)
				b.WriteString(in.Prompt + " then ")
				_, _ = b.ReadFrom(r.Body)
			case "/empty":
				_, err = b.ReadFrom(r.Body)
				if r.Body != http.NoBody {
					err = fmt.Errorf("body %T", r.Body)
				}
			}
			seen[r.URL.Path] = fmt.Sprintf("%T %q %v %d", r.Body, b.String(), err, r.ContentLength)
		}), p, nil)
		if err != nil {
			t.Fatal(err)
		}
	}
	want := map[string]string{
		"/read":   `*bodyjson.relayedBody "{\"prompt\":\"a\"} trailing" <nil> 23`,
		"/copy":   `*bodyjson.relayedBody "{\"prompt\":\"a\"} trailing" <nil> 23`,
		"/decode": `*bodyjson.relayedBody "a then " <nil> 23`,
		"/empty":  `http.noBody "" <nil> 0`,
	}
	if !reflect.DeepEqual(seen, want) {
		t.Errorf("got %q\nwant %q", seen, want)
	}
}

// TestDecodeLargeBodyCopiesOnce: a relayed 5.6 MB new conversation is decoded where it is, its prompt the one copy (the
// Decoder read it again, into buffers it grows: four times the body).
func TestDecodeLargeBodyCopiesOnce(t *testing.T) {
	if raceEnabled {
		t.Skip("the race detector's allocations")
	}
	p := assistantwire.HTTPRequest{Method: http.MethodPost, Path: "/api/v1/assistant/conversations", Body: largeStart(4 << 20)}
	var least uint64
	defer debug.SetGCPercent(debug.SetGCPercent(-1)) // no GC empties a pool in the middle of a run
	for i := range 3 {
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		res, err := serveHTTP(context.Background(), startDecoder, p, nil)
		runtime.ReadMemStats(&after)
		if err != nil || res.Status != http.StatusBadRequest {
			t.Fatal(res.Status, err)
		}
		if n := after.TotalAlloc - before.TotalAlloc; i == 0 || n < least {
			least = n
		}
	}
	if most := uint64(len(p.Body))*103/100 + 256<<10; least > most {
		t.Errorf("decoding a relayed %d-byte body allocated %d bytes, want at most %d", len(p.Body), least, most)
	}
}
