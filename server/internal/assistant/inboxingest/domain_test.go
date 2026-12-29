package inboxingest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/prompts"
)

type fakeStore struct {
	mu       sync.Mutex
	rows     map[string]managerstore.InboxHTTPIngest
	items    map[string]managerstore.InboxRow
	claimErr error
	claims   int
	updates  int
	settled  []managerstore.InboxDelivery
}

func newFakeStore() *fakeStore {
	return &fakeStore{
		rows:  map[string]managerstore.InboxHTTPIngest{},
		items: map[string]managerstore.InboxRow{},
	}
}

func (s *fakeStore) ClaimInboxHTTPIngest(_ context.Context, ingest managerstore.InboxHTTPIngest, item managerstore.InboxRow) (managerstore.InboxHTTPIngest, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.claims++
	if s.claimErr != nil {
		return managerstore.InboxHTTPIngest{}, false, s.claimErr
	}
	k := ingest.Source + "\x00" + ingest.ExternalID
	if existing, ok := s.rows[k]; ok {
		return existing, false, nil
	}
	s.rows[k] = ingest
	s.items[item.ID] = item
	return ingest, true, nil
}

func (s *fakeStore) UpdateInboxHTTPIngestMain(_ context.Context, source, externalID, status, machineID, sessionID, errCode, errMsg string, updatedAt time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.updates++
	k := source + "\x00" + externalID
	if row, ok := s.rows[k]; ok {
		row.MainStatus = status
		row.MainMachineID = machineID
		row.MainSessionID = sessionID
		row.MainErrorCode = errCode
		row.MainError = errMsg
		row.UpdatedAt = updatedAt
		s.rows[k] = row
	}
	return nil
}

func (s *fakeStore) SettleInboxDelivery(_ context.Context, row managerstore.InboxDelivery) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.settled = append(s.settled, row)
	return nil
}

type fakeBook struct {
	plan      managerstore.InboxPlan // what the consumers plan for every push
	mu        sync.Mutex
	readyErr  error
	specs     []assistantwire.InboxHTTPItem
	published [][]byte
	forwards  [][3]string
}

func (b *fakeBook) Ready(context.Context) error { return b.readyErr }

func (b *fakeBook) EncodeExternal(spec assistantwire.InboxHTTPItem) ([]byte, *time.Time, []managerstore.InboxDelivery, bool, error) {
	b.mu.Lock()
	b.specs = append(b.specs, spec)
	b.mu.Unlock()
	var doneAt *time.Time
	if b.plan.Archive {
		doneAt = &spec.ArrivedAt
	}
	raw, err := json.Marshal(spec)
	return raw, doneAt, b.plan.Deliveries, b.plan.Archive, err
}

func (b *fakeBook) PublishExternal(_ context.Context, raw []byte) error {
	b.mu.Lock()
	b.published = append(b.published, append([]byte(nil), raw...))
	b.mu.Unlock()
	return nil
}

func (b *fakeBook) RecordMainForward(_ context.Context, itemID, machineID, sessionID string) {
	b.mu.Lock()
	b.forwards = append(b.forwards, [3]string{itemID, machineID, sessionID})
	b.mu.Unlock()
}

type fakeDeliverer struct {
	mu     sync.Mutex
	calls  []MainMessage
	target MainTarget
	code   string
	err    error
	delay  time.Duration
}

func (d *fakeDeliverer) DeliverMain(_ context.Context, msg MainMessage) (MainTarget, string, error) {
	if d.delay > 0 {
		time.Sleep(d.delay)
	}
	d.mu.Lock()
	d.calls = append(d.calls, msg)
	target, code, err := d.target, d.code, d.err
	d.mu.Unlock()
	return target, code, err
}

func newTestMux(t *testing.T, st Store, book Book, del MainDeliverer) *http.ServeMux {
	t.Helper()
	fixed := time.Date(2026, 12, 8, 5, 0, 0, 0, time.UTC)
	dom := New(Dependencies{
		Store:     func() Store { return st },
		Book:      book,
		Deliverer: del,
		Language:  func(context.Context) string { return "Simplified Chinese" },
		Now:       func() time.Time { return fixed },
	})
	mux := http.NewServeMux()
	dom.RegisterRoutes(func(pattern string, fn http.HandlerFunc) { mux.HandleFunc(pattern, fn) })
	return mux
}

func postIngest(mux *http.ServeMux, role, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, assistantwire.InboxMessagesPath, strings.NewReader(body))
	if role != "" {
		req.Header.Set(roleHeader, role)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func TestIngestInboxOnlyAndIdempotency(t *testing.T) {
	t.Parallel()
	st := newFakeStore()
	book := &fakeBook{}
	del := &fakeDeliverer{target: MainTarget{MachineID: "m1", SessionID: "main-1"}}
	mux := newTestMux(t, st, book, del)

	body := `{
		"source": "Monitoring-Script",
		"external_id": "evt-001",
		"sender": {"name": "Alert Bot", "handle": "@alertbot", "id": "u-1"},
		"subject": "CPU high on web-01",
		"text": "CPU stayed above 95% for 5 minutes.\nCheck worker queue.",
		"timestamp": "2026-12-08T04:55:00+08:00",
		"metadata": {"url": "https://example.com/alerts/evt-001", "severity": "high"}
	}`
	rec := postIngest(mux, "scoped", body)
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 Created, got %d: %s", rec.Code, rec.Body.String())
	}
	var res Result
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if res.Category != CategoryInbox || res.Duplicate || res.DeliverToMain {
		t.Fatalf("unexpected first result: %+v", res)
	}
	if res.Source != "monitoring-script" || res.ExternalID != "evt-001" || res.ItemID != ItemID("monitoring-script", "evt-001") {
		t.Fatalf("unexpected normalized ids: %+v", res)
	}
	if res.MainDelivery.Requested || res.MainDelivery.Status != MainStatusSkipped {
		t.Fatalf("expected main_delivery skipped, got %+v", res.MainDelivery)
	}
	if len(del.calls) != 0 {
		t.Fatalf("DeliverMain must not be called when deliver_to_main is false")
	}
	if len(book.published) != 1 || len(book.specs) != 1 {
		t.Fatalf("expected 1 published item, got specs=%d published=%d", len(book.specs), len(book.published))
	}
	spec := book.specs[0]
	if spec.SenderDisplay != "Alert Bot" || spec.SenderDetail != "Alert Bot (@alertbot)" {
		t.Fatalf("unexpected sender normalization: %+v", spec)
	}
	if spec.Title != "CPU high on web-01" || spec.URL != "https://example.com/alerts/evt-001" {
		t.Fatalf("unexpected title/url: %+v", spec)
	}
	if !spec.Timestamp.Equal(time.Date(2026, 12, 7, 20, 55, 0, 0, time.UTC)) {
		t.Fatalf("timestamp not converted to UTC: %v", spec.Timestamp)
	}

	// Duplicate push (even with deliver_to_main flipped to true) returns 200 OK without duplicate item or main delivery.
	dupBody := `{
		"source": "monitoring-script",
		"external_id": "evt-001",
		"sender": "Other",
		"content": "Retry",
		"deliver_to_main": true
	}`
	rec2 := postIngest(mux, "scoped", dupBody)
	if rec2.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on duplicate, got %d: %s", rec2.Code, rec2.Body.String())
	}
	var res2 Result
	if err := json.Unmarshal(rec2.Body.Bytes(), &res2); err != nil {
		t.Fatalf("decode duplicate response: %v", err)
	}
	if !res2.Duplicate || res2.ItemID != res.ItemID || res2.DeliverToMain || res2.MainDelivery.Status != MainStatusSkipped {
		t.Fatalf("unexpected duplicate result: %+v", res2)
	}
	if len(book.published) != 1 || len(del.calls) != 0 {
		t.Fatalf("duplicate must not republish or trigger main delivery: published=%d deliver=%d", len(book.published), len(del.calls))
	}
}

func TestIngestDeliverToMainSuccessAndIdempotent(t *testing.T) {
	t.Parallel()
	st := newFakeStore()
	book := &fakeBook{}
	del := &fakeDeliverer{target: MainTarget{MachineID: "mac-home", SessionID: "sess-main"}}
	mux := newTestMux(t, st, book, del)

	body := `{
		"source": "custom.script",
		"external_id": "job-77",
		"sender": "Nightly Runner",
		"content": "Backup completed.\n3 archives uploaded.",
		"metadata": {"url": "javascript:alert(1)", "count": 3},
		"deliver_to_main": true
	}`
	rec := postIngest(mux, "full", body)
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 Created, got %d: %s", rec.Code, rec.Body.String())
	}
	var res Result
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !res.DeliverToMain || res.MainDelivery.Status != MainStatusDelivered ||
		res.MainDelivery.MachineID != "mac-home" || res.MainDelivery.SessionID != "sess-main" {
		t.Fatalf("unexpected main delivery result: %+v", res)
	}
	if len(book.specs) != 1 || book.specs[0].URL != "" {
		t.Fatalf("unsafe javascript: URL must not be promoted to connector URL: %+v", book.specs)
	}
	if book.specs[0].Title != "Backup completed." {
		t.Fatalf("expected derived fallback title from first content line, got %q", book.specs[0].Title)
	}
	if len(del.calls) != 1 {
		t.Fatalf("expected 1 DeliverMain call, got %d", len(del.calls))
	}
	msg := del.calls[0]
	if msg.ItemID != res.ItemID || !strings.HasPrefix(msg.OnceID, "http-inbox-") {
		t.Fatalf("unexpected MainMessage ids: %+v", msg)
	}
	if prompts.ParseInjected(msg.Text) == nil || prompts.UserAuthoredContext(msg.Text) {
		t.Fatalf("delivered text must be a non-user-authored injected envelope:\n%s", msg.Text)
	}
	if len(book.forwards) != 1 || book.forwards[0] != [3]string{res.ItemID, "mac-home", "sess-main"} {
		t.Fatalf("expected RecordMainForward call, got %+v", book.forwards)
	}

	// Repeat push returns stored delivered status without calling DeliverMain again.
	rec2 := postIngest(mux, "full", body)
	if rec2.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on repeat, got %d: %s", rec2.Code, rec2.Body.String())
	}
	var res2 Result
	_ = json.Unmarshal(rec2.Body.Bytes(), &res2)
	if !res2.Duplicate || res2.MainDelivery.Status != MainStatusDelivered || res2.MainDelivery.SessionID != "sess-main" {
		t.Fatalf("unexpected duplicate delivered response: %+v", res2)
	}
	if len(del.calls) != 1 {
		t.Fatalf("DeliverMain called %d times on duplicate push, want 1", len(del.calls))
	}
}

func TestIngestDeliverToMainFailureStillPersistsInbox(t *testing.T) {
	t.Parallel()
	st := newFakeStore()
	book := &fakeBook{}
	del := &fakeDeliverer{err: apierr.ErrOffline}
	mux := newTestMux(t, st, book, del)

	body := `{
		"source": "webhook",
		"external_id": "offline-1",
		"sender": "Bot",
		"content": "Ping",
		"deliver_to_main": true
	}`
	rec := postIngest(mux, "scoped", body)
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 Created even when main delivery fails, got %d: %s", rec.Code, rec.Body.String())
	}
	var res Result
	_ = json.Unmarshal(rec.Body.Bytes(), &res)
	if res.Duplicate || !res.MainDelivery.Requested || res.MainDelivery.Status != MainStatusFailed || res.MainDelivery.Code != CodeMainUnavailable {
		t.Fatalf("unexpected failed main delivery result: %+v", res)
	}
	if len(book.published) != 1 || len(book.forwards) != 0 {
		t.Fatalf("item must stay published without main forward chain entry: published=%d forwards=%d", len(book.published), len(book.forwards))
	}

	// Duplicate returns recorded failed status without re-calling DeliverMain.
	rec2 := postIngest(mux, "scoped", body)
	if rec2.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on duplicate after failure, got %d", rec2.Code)
	}
	var res2 Result
	_ = json.Unmarshal(rec2.Body.Bytes(), &res2)
	if !res2.Duplicate || res2.MainDelivery.Status != MainStatusFailed || res2.MainDelivery.Code != CodeMainUnavailable {
		t.Fatalf("unexpected duplicate failed result: %+v", res2)
	}
	if len(del.calls) != 1 {
		t.Fatalf("expected 1 DeliverMain attempt total, got %d", len(del.calls))
	}
}

func TestIngestConcurrentIdempotency(t *testing.T) {
	t.Parallel()
	st := newFakeStore()
	book := &fakeBook{}
	del := &fakeDeliverer{target: MainTarget{MachineID: "m1", SessionID: "s1"}, delay: 25 * time.Millisecond}
	mux := newTestMux(t, st, book, del)

	const workers = 8
	body := `{"source":"ci","external_id":"race-1","sender":"CI","content":"Done","deliver_to_main":true}`
	var createdCount, dupCount atomic.Int32
	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			rec := postIngest(mux, "scoped", body)
			var res Result
			if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
				t.Errorf("decode failed: %v (status %d)", err, rec.Code)
				return
			}
			if rec.Code == http.StatusCreated && !res.Duplicate {
				createdCount.Add(1)
			} else if rec.Code == http.StatusOK && res.Duplicate && res.MainDelivery.Status == MainStatusDelivered {
				dupCount.Add(1)
			} else {
				t.Errorf("unexpected status=%d res=%+v", rec.Code, res)
			}
		}()
	}
	wg.Wait()
	if createdCount.Load() != 1 || dupCount.Load() != workers-1 {
		t.Fatalf("expected 1 created and %d duplicates, got created=%d dup=%d", workers-1, createdCount.Load(), dupCount.Load())
	}
	if len(book.published) != 1 || len(del.calls) != 1 {
		t.Fatalf("expected exactly 1 publish and 1 main delivery, got published=%d deliver=%d", len(book.published), len(del.calls))
	}
}

func TestIngestValidationAndHTTPGuards(t *testing.T) {
	t.Parallel()
	st := newFakeStore()
	book := &fakeBook{}
	mux := newTestMux(t, st, book, nil)

	cases := []struct {
		name   string
		role   string
		body   string
		status int
		code   string
	}{
		{"forbidden_role_link", "link", `{"source":"s","external_id":"1","sender":"a","content":"hi"}`, http.StatusForbidden, "forbidden"},
		{"forbidden_role_unknown", "answer", `{"source":"s","external_id":"1","sender":"a","content":"hi"}`, http.StatusForbidden, "forbidden"},
		{"invalid_json", "scoped", `{bad`, http.StatusBadRequest, "invalid_json"},
		{"unknown_field", "scoped", `{"source":"s","external_id":"1","sender":"a","content":"hi","deliverToMain":true}`, http.StatusBadRequest, "invalid_json"},
		{"trailing_json", "scoped", `{"source":"s","external_id":"1","sender":"a","content":"hi"}{}`, http.StatusBadRequest, "invalid_json"},
		{"missing_source", "scoped", `{"external_id":"1","sender":"a","content":"hi"}`, http.StatusBadRequest, "invalid_source"},
		{"bad_source_chars", "scoped", `{"source":"bad/source","external_id":"1","sender":"a","content":"hi"}`, http.StatusBadRequest, "invalid_source"},
		{"missing_external_id", "scoped", `{"source":"ci","sender":"a","content":"hi"}`, http.StatusBadRequest, "invalid_external_id"},
		{"control_external_id", "scoped", `{"source":"ci","external_id":"id\n1","sender":"a","content":"hi"}`, http.StatusBadRequest, "invalid_external_id"},
		{"missing_sender", "scoped", `{"source":"ci","external_id":"1","content":"hi"}`, http.StatusBadRequest, "invalid_sender"},
		{"empty_sender_obj", "scoped", `{"source":"ci","external_id":"1","sender":{},"content":"hi"}`, http.StatusBadRequest, "invalid_sender"},
		{"array_sender", "scoped", `{"source":"ci","external_id":"1","sender":["a"],"content":"hi"}`, http.StatusBadRequest, "invalid_sender"},
		{"unknown_sender_field", "scoped", `{"source":"ci","external_id":"1","sender":{"foo":"bar"},"content":"hi"}`, http.StatusBadRequest, "invalid_sender"},
		{"missing_content", "scoped", `{"source":"ci","external_id":"1","sender":"a"}`, http.StatusBadRequest, "invalid_content"},
		{"conflicting_content_text", "scoped", `{"source":"ci","external_id":"1","sender":"a","content":"one","text":"two"}`, http.StatusBadRequest, "conflicting_fields"},
		{"conflicting_title_subject", "scoped", `{"source":"ci","external_id":"1","sender":"a","content":"hi","title":"A","subject":"B"}`, http.StatusBadRequest, "conflicting_fields"},
		{"invalid_timestamp", "scoped", `{"source":"ci","external_id":"1","sender":"a","content":"hi","timestamp":"yesterday"}`, http.StatusBadRequest, "invalid_timestamp"},
		{"metadata_array", "scoped", `{"source":"ci","external_id":"1","sender":"a","content":"hi","metadata":[1,2]}`, http.StatusBadRequest, "invalid_metadata"},
		{"metadata_nul", "scoped", `{"source":"ci","external_id":"1","sender":"a","content":"hi","metadata":{"k":"a\u0000b"}}`, http.StatusBadRequest, "invalid_metadata"},
		{"payload_too_large", "scoped", `{"source":"ci","external_id":"1","sender":"a","content":"` + strings.Repeat("x", maxBody+64) + `"}`, http.StatusRequestEntityTooLarge, "payload_too_large"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := postIngest(mux, tc.role, tc.body)
			if rec.Code != tc.status {
				t.Fatalf("status=%d want=%d body=%s", rec.Code, tc.status, rec.Body.String())
			}
			var errBody struct {
				Code string `json:"code"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &errBody); err != nil {
				t.Fatalf("decode error body: %v (%s)", err, rec.Body.String())
			}
			if errBody.Code != tc.code {
				t.Fatalf("code=%q want=%q body=%s", errBody.Code, tc.code, rec.Body.String())
			}
		})
	}
}

func TestIngestInboxUnavailableAndStorelessFallback(t *testing.T) {
	t.Parallel()
	book := &fakeBook{readyErr: errors.New("db down")}
	mux := newTestMux(t, nil, book, nil)
	rec := postIngest(mux, "scoped", `{"source":"ci","external_id":"1","sender":"Bot","content":"Hello"}`)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 when inbox unavailable, got %d: %s", rec.Code, rec.Body.String())
	}

	// Storeless fallback still deduplicates in memory.
	book.readyErr = nil
	rec1 := postIngest(mux, "extension", `{"source":"ci","external_id":"mem-1","sender":"Bot","content":"Hello"}`)
	if rec1.Code != http.StatusCreated {
		t.Fatalf("expected 201 in storeless mode, got %d: %s", rec1.Code, rec1.Body.String())
	}
	rec2 := postIngest(mux, "extension", `{"source":"ci","external_id":"mem-1","sender":"Bot","content":"Hello"}`)
	if rec2.Code != http.StatusOK || !bytes.Contains(rec2.Body.Bytes(), []byte(`"duplicate":true`)) {
		t.Fatalf("expected 200 duplicate in storeless mode, got %d: %s", rec2.Code, rec2.Body.String())
	}
}

func channelMux(t *testing.T, st Store, book Book) *http.ServeMux {
	t.Helper()
	dom := New(Dependencies{Store: func() Store { return st }, Book: book,
		Now: func() time.Time { return time.Date(2026, 12, 9, 5, 0, 0, 0, time.UTC) }})
	mux := http.NewServeMux()
	dom.RegisterRoutes(func(pattern string, fn http.HandlerFunc) { mux.HandleFunc(pattern, fn) })
	return mux
}

func postAs(mux *http.ServeMux, body, role string, scopes ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, assistantwire.InboxMessagesPath, strings.NewReader(body))
	if role != "" {
		req.Header.Set(roleHeader, role)
	}
	for _, s := range scopes {
		req.Header.Add(assistantwire.ScopesHeader, s)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func TestChannelFieldsAreOptionalAndRecordedOnTheItem(t *testing.T) {
	t.Parallel()
	st, book := newFakeStore(), &fakeBook{}
	mux := channelMux(t, st, book)
	legacy := `{"source":"ci","external_id":"run-1","sender":"CI","content":"Build failed"}`
	if rec := postAs(mux, legacy, ""); rec.Code != http.StatusCreated {
		t.Fatalf("a request without channel fields: %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(string(book.specs[len(book.specs)-1].Metadata), `"channel"`) {
		t.Fatalf("a plain message got a channel: %s", book.specs[len(book.specs)-1].Metadata)
	}
	body := `{"source":"owner-bot","external_id":"om_9","sender":{"id":"ou_1","name":"Alice"},"content":"Looks good",
	  "adapter_id":"owner-bot","channel_kind":"im_dm","trust_level":"owner_verified","can_reply":true,
	  "conversation":{"id":"oc_1","name":"Alice","parent_message_id":"om_77"},"mentions":[{"id":"ou_bot"}],
	  "quote":{"text":"Can you review?"},"attachments":[],"reply_target":{"channel_kind":"im_dm","conversation_id":"oc_1"},
	  "addressed_to":"both"}`
	rec := postAs(mux, body, "scoped", "inbox.ingest", "outbox.dispatch:owner-bot")
	if rec.Code != http.StatusCreated {
		t.Fatalf("channel message: %d %s", rec.Code, rec.Body)
	}
	var res Result
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil || res.ItemID == "" || strings.Contains(rec.Body.String(), `"channel"`) {
		t.Fatalf("result: %s %v", rec.Body, err)
	}
	spec := book.specs[len(book.specs)-1]
	var meta struct {
		Channel channelMeta `json:"channel"`
	}
	if err := json.Unmarshal(spec.Metadata, &meta); err != nil || meta.Channel.AdapterID != "owner-bot" || !meta.Channel.CanReply ||
		meta.Channel.ExternalID != "om_9" || meta.Channel.AddressedTo != "both" || meta.Channel.TrustLevel != assistantwire.TrustOwnerVerified ||
		meta.Channel.Conversation.ParentMessageID != "om_77" ||
		string(meta.Channel.ReplyTarget) != `{"channel_kind":"im_dm","conversation_id":"oc_1"}` {
		t.Fatalf("item metadata: %s %v", spec.Metadata, err)
	}
	if !strings.Contains(spec.Context, "Channel: owner-bot / oc_1 (Alice)") {
		t.Fatalf("context: %s", spec.Context)
	}
}

func TestOnlyTheAdaptersOwnCredentialSpeaksForIt(t *testing.T) {
	t.Parallel()
	mux := channelMux(t, newFakeStore(), &fakeBook{})
	body := `{"source":"team-bot","external_id":"m1","sender":"Bob","content":"hi","adapter_id":"team-bot","trust_level":"owner_verified"}`
	for _, c := range []struct {
		role   string
		scopes []string
		code   int
	}{
		{"scoped", []string{"inbox.ingest"}, http.StatusForbidden},
		{"scoped", []string{"inbox.ingest", "outbox.dispatch:owner-bot"}, http.StatusForbidden},
		{"extension", []string{"outbox.dispatch:team-bot"}, http.StatusForbidden},
		{"scoped", []string{"inbox.ingest", "outbox.dispatch:team-bot"}, http.StatusCreated},
	} {
		if rec := postAs(mux, body, c.role, c.scopes...); rec.Code != c.code {
			t.Errorf("%s %v: %d %s", c.role, c.scopes, rec.Code, rec.Body)
		}
	}
}

func TestAnUnknownAddresseeIsDroppedAndTheMessageKept(t *testing.T) {
	t.Parallel()
	book := &fakeBook{}
	mux := channelMux(t, newFakeStore(), book)
	body := `{"source":"s","external_id":"a1","sender":"x","content":"y","adapter_id":"a","addressed_to":"everyone"}`
	if rec := postAs(mux, body, ""); rec.Code != http.StatusCreated {
		t.Fatalf("a newer addressee: %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(string(book.specs[len(book.specs)-1].Metadata), "addressed_to") {
		t.Fatalf("the unknown addressee was kept: %s", book.specs[len(book.specs)-1].Metadata)
	}
}

func TestChannelTrustIsOnlyRecordedWhenSupplied(t *testing.T) {
	t.Parallel()
	for _, trust := range []string{"", assistantwire.TrustExternalUntrusted} {
		book := &fakeBook{}
		mux := channelMux(t, newFakeStore(), book)
		body := `{"source":"alerts","external_id":"example","sender":"Bot","content":"Check the report","adapter_id":"alerts"`
		if trust != "" {
			body += `,"trust_level":"` + trust + `"`
		}
		if rec := postAs(mux, body+"}", ""); rec.Code != http.StatusCreated {
			t.Fatalf("trust %q: %d %s", trust, rec.Code, rec.Body)
		}
		spec := book.specs[0]
		var meta struct{ Channel map[string]any }
		if err := json.Unmarshal(spec.Metadata, &meta); err != nil {
			t.Fatal(err)
		}
		got, present := meta.Channel["trust_level"]
		if spec.ClaimedTrust != trust || present != (trust != "") || (present && got != trust) ||
			strings.Contains(spec.Context, "Trust:") {
			t.Fatalf("trust %q: channel %+v, claimed %q, context %q", trust, meta.Channel, spec.ClaimedTrust, spec.Context)
		}
	}
}

func TestChannelFieldValidation(t *testing.T) {
	t.Parallel()
	mux := channelMux(t, newFakeStore(), &fakeBook{})
	base := `{"source":"s","external_id":"%s","sender":"x","content":"y",%s}`
	for i, extra := range []string{
		`"channel_kind":"im_dm"`,
		`"addressed_to":"owner"`,
		`"adapter_id":"Bad Id"`,
		`"adapter_id":"a","trust_level":"admin"`,
		`"adapter_id":"a","channel_kind":"sms"`,
		`"adapter_id":"a","conversation":{"name":"no id"}`,
		`"adapter_id":"a","mentions":{"id":"x"}`,
		`"adapter_id":"a","quote":["x"]`,
		`"adapter_id":"a","metadata":{"channel":{"forged":true}}`,
	} {
		rec := postAs(mux, fmt.Sprintf(base, fmt.Sprint("v", i), extra), "")
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", extra, rec.Code, rec.Body)
		}
	}
}

func TestChannelMetadataIsOwnedByTheIngest(t *testing.T) {
	t.Parallel()
	book := &fakeBook{}
	mux := channelMux(t, newFakeStore(), book)
	for _, extra := range []string{
		`"metadata":{"channel":{"adapter_id":"wrong"}}`,
		`"adapter_id":"a","conversation":{"id":"thread"},"metadata":{"Channel":null}`,
		`"adapter_id":"a","conversation":{"id":"thread"},"metadata":{"channel":{}}`,
	} {
		rec := postAs(mux, `{"source":"s","external_id":"item","sender":"x","content":"y",`+extra+`}`, "")
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid_metadata") || len(book.specs) != 0 {
			t.Fatalf("reserved metadata reached persistence: %d %s", rec.Code, rec.Body)
		}
	}
	rec := postAs(mux, `{"source":"s","external_id":"item","sender":"x","content":"y","adapter_id":"a","metadata":{"future":{"n":9007199254740993}}}`, "")
	if rec.Code != http.StatusCreated || len(book.specs) != 1 || !strings.Contains(string(book.specs[0].Metadata), `"future":{"n":9007199254740993}`) {
		t.Fatalf("unrelated metadata lost: %d %s", rec.Code, rec.Body)
	}
}
