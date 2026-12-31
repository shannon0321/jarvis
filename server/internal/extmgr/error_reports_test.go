package extmgr

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/sdk/go/wire"
	"github.com/shannon0321/jarvis/server/internal/errreport"
	pserve "github.com/shannon0321/jarvis/server/internal/extension/serve"
)

// serveErrorsExtensionForTest takes error reports and writes each delivery as a line of JSON to ERRORS_OUT.
func serveErrorsExtensionForTest() {
	var mu sync.Mutex
	out := os.Getenv("ERRORS_OUT")
	_ = pserve.Serve(context.Background(), os.Stdin, os.Stdout, pserve.Program{ID: "example-errors", Version: "1.0.0",
		Namespaces: map[string]pserve.Handler{
			"error_reports": func(_ context.Context, method string, params json.RawMessage) (any, error) {
				if method != "deliver" {
					return nil, pserve.UnknownMethod(method)
				}
				mu.Lock()
				defer mu.Unlock()
				f, err := os.OpenFile(out, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
				if err == nil {
					_, _ = f.Write(append(append([]byte{}, params...), '\n'))
					_ = f.Close()
				}
				return nil, nil
			}}})
}

// A report the gate let on that finds the queue full is not lost from the counts: the next one of its problem is
// not folded into it and carries it.
func TestErrorReportsFullQueueKeepsTheFold(t *testing.T) {
	h := &Manager{}
	now := time.Date(2026, 11, 6, 9, 0, 0, 0, time.UTC)
	h.errReports.once.Do(func() {
		h.errReports.gate = errreport.NewGate(func() time.Time { return now })
		h.errReports.queue = make(chan wire.ErrorReport, 1)
	})
	h.errReports.queue <- wire.ErrorReport{ID: "filler"}
	mk := func(id string) wire.ErrorReport {
		return wire.ErrorReport{ID: id, Source: wire.ErrorSourceHub, Kind: "log", Message: "inbox: round failed"}
	}
	hub := []string{wire.ErrorSourceHub}
	if h.takeErrorReport(mk("a"), "hub", hub, nil) {
		t.Fatal("no room: not taken")
	}
	<-h.errReports.queue
	now = now.Add(time.Second)
	if !h.takeErrorReport(mk("b"), "hub", hub, nil) {
		t.Fatal("the next one of the problem is not folded into one never delivered")
	}
	if r := <-h.errReports.queue; r.ID != "b" || r.Count != 2 {
		t.Fatalf("it carries the dropped one: %s %d", r.ID, r.Count)
	}
}

func TestAuthenticatedWebDiagnosticWithoutAnExtension(t *testing.T) {
	var logs []string
	h := &Manager{opts: Options{Logf: func(format string, args ...any) {
		logs = append(logs, fmt.Sprintf(format, args...))
	}}}
	body := `{"reports":[{"id":"browser-probe","source":"web","kind":"exception","message":"synthetic sensitive text",
		"exceptions":[{"type":"ComponentStack","frames":[
			{"function":"ComponentName","file":"/assets/App-Abcd1234.js","line":88,"column":2,"in_app":true}
		]},{"type":"Error","value":"private example value","frames":[
			{"file":"/assets/App-Abcd1234.js","line":1,"column":1,"in_app":true},
			{"file":"/assets/App-Abcd1234.js","line":2,"column":1,"in_app":true},
			{"file":"/assets/App-Abcd1234.js","line":3,"column":1,"in_app":true},
			{"file":"/assets/App-Abcd1234.js","line":4,"column":1,"in_app":true},
			{"function":"synthetic private name","file":"/assets/App-Abcd1234.js","line":5,"column":1,"in_app":true},
			{"function":"render","file":"/assets/App-Abcd1234.js","line":6,"column":7,"in_app":true},
			{"function":"outside","file":"https://example.com/assets/App-Abcd1234.js","line":8,"column":9,"in_app":true},
			{"function":"outside","file":"/assets/App-Abcd1234.js?key=private","line":8,"column":9,"in_app":true},
			{"function":"outside","file":"/assets/App-Abcd1234.js","line":8,"column":9}
		]}],
		"tags":{"mechanism":"page_boundary","category":"null_access"}}]}`
	post := func(who principal) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/error-reports", strings.NewReader(body))
		w := httptest.NewRecorder()
		h.postErrorReports(w, req.WithContext(withPrincipal(req.Context(), who)))
		return w
	}
	if !slices.Contains(h.features(), localWebReportsFeature) || slices.Contains(h.features(), errorReportsFeature) {
		t.Fatal("local reports must be independent of extension delivery")
	}
	if w := post(principal{Role: roleFull, Paired: true}); w.Code != http.StatusForbidden || len(logs) != 0 {
		t.Fatalf("paired device: %d, %v", w.Code, logs)
	}
	if w := post(principal{Role: roleFull, ID: "example-device"}); w.Code != http.StatusAccepted || !strings.Contains(w.Body.String(), `"accepted":1`) {
		t.Fatalf("full device: %d, %s", w.Code, w.Body)
	}
	if w := post(principal{Role: roleFull, ID: "example-device"}); !strings.Contains(w.Body.String(), `"accepted":0`) {
		t.Fatalf("duplicate: %s", w.Body)
	}
	body = strings.NewReplacer("browser-probe", "browser-probe-other", `"line":6,"column":7`, `"line":7,"column":7`).Replace(body)
	if w := post(principal{Role: roleFull, ID: "example-device"}); !strings.Contains(w.Body.String(), `"accepted":1`) {
		t.Fatalf("different exception stack: %s", w.Body)
	}
	first := "web diagnostic: page_boundary null_access (count=1) stack=[render /assets/App-Abcd1234.js:6:7, /assets/App-Abcd1234.js:5:1, /assets/App-Abcd1234.js:4:1, /assets/App-Abcd1234.js:3:1, /assets/App-Abcd1234.js:2:1]"
	if !slices.Equal(logs, []string{first, strings.Replace(first, ":6:7", ":7:7", 1)}) {
		t.Fatalf("journal included unexpected fields: %v", logs)
	}
}

func TestWindowErrorDiagnosticJournalsOnlyKnownReasonsAndShippedLocations(t *testing.T) {
	var logs []string
	h := &Manager{opts: Options{Logf: func(format string, args ...any) {
		logs = append(logs, fmt.Sprintf(format, args...))
	}}}
	body := `{"reports":[
		{"id":"error-one","source":"web","kind":"exception","message":"private",
		 "tags":{"mechanism":"onerror","category":"uncaught","reason":"not_callable"},
		 "exceptions":[{"type":"TypeError","value":"private","frames":[{"file":"/assets/main-Abcd1234.js","in_app":true,"line":42,"column":8}]}]},
		{"id":"error-two","source":"web","kind":"exception","tags":{"mechanism":"onerror","category":"uncaught","reason":"resize_observer_loop"}},
		{"id":"error-three","source":"web","kind":"exception","tags":{"mechanism":"onerror","category":"uncaught","reason":"private"},
		 "exceptions":[{"type":"private","value":"private","frames":[{"file":"/private","in_app":true,"line":1,"column":2}]}]}
	]}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/error-reports", strings.NewReader(body))
	w := httptest.NewRecorder()
	h.postErrorReports(w, req.WithContext(withPrincipal(req.Context(), principal{Role: roleFull, ID: "device"})))
	want := []string{
		"web diagnostic: onerror uncaught (count=1) type=TypeError reason=not_callable stack=[/assets/main-Abcd1234.js:42:8]",
		"web diagnostic: onerror uncaught (count=1) reason=resize_observer_loop",
		"web diagnostic: onerror uncaught (count=1)",
	}
	if w.Code != http.StatusAccepted || !slices.Equal(logs, want) {
		t.Fatalf("journal = %v, response %d", logs, w.Code)
	}
}
