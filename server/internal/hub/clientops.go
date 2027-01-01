package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/hubstore"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

var clientOpUUID = lazyre.New(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// Body is encoded as bytes so JSONB cannot change whitespace or the original response bytes.
type clientOpResult struct {
	Status      int    `json:"status"`
	Body        []byte `json:"body"`
	ContentType string `json:"content_type,omitempty"`
}

func (h *Hub) withClientOp(kind string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		// Only clients that send X-Persona-Op-Id use receipts. Messages without it (today's iOS) are deduplicated by
		// client_msg_id in sendMessage (sent_messages), so a non-UUID client_msg_id must still go through.
		id := r.Header.Get("X-Persona-Op-Id")
		if id == "" {
			if kind != "message" { // message ownership is resolved by client_msg_id at sendMessage
				op, ok := h.sourceClients.Enter(r.Context(), "", "")
				defer op.Finish("")
				if !ok {
					return
				}
			}
			next(w, r)
			return
		}
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 32<<20))
		_ = r.Body.Close()
		if err != nil {
			writeBodyErr(w, err, err)
			return
		}
		params := normalizedOpParams(raw)
		object, _ := params.(map[string]any)
		if !clientOpUUID.MatchString(id) {
			writeErr(w, http.StatusBadRequest, errors.New("operation id must be a UUID"))
			return
		}
		id = strings.ToLower(id)
		if kind == "message" && (object != nil || len(bytes.TrimSpace(raw)) == 0) {
			if object == nil {
				object = map[string]any{}
			}
			object["client_msg_id"] = id
			params = object
			raw, _ = json.Marshal(object)
		}
		r.Body = io.NopCloser(bytes.NewReader(raw))
		r.ContentLength = int64(len(raw))
		if h.store == nil {
			writeErr(w, http.StatusServiceUnavailable, errors.New("no database"))
			return
		}
		target := devicewire.ClientOpTarget(r.URL.Path, r.URL.Query().Encode())
		valid := len(bytes.TrimSpace(raw)) == 0 || json.Valid(raw)
		digest := devicewire.ClientOpDigest(kind, target, valid, opDigestParams(kind, raw, params))
		var timing *sendTiming
		if kind == "message" {
			timing = &sendTiming{hub: h, id: proto.SendTraceID(id), start: started}
			timing.mark("admission_started", true)
		}
		op, claimed, err := h.store.BeginClientOp(r.Context(), hubstore.ClientOp{
			ID: id, DeviceID: principalOf(r.Context()).ID, Kind: kind, Target: target, Digest: digest,
		})
		timing.mark("admission_done", err == nil && op != nil)
		if err != nil || op == nil {
			writeErr(w, http.StatusServiceUnavailable, errors.New("operation receipt unavailable"))
			return
		}
		if op.Digest != digest || (principalOf(r.Context()).ID != "" && op.DeviceID != principalOf(r.Context()).ID) {
			writeErrorBody(w, http.StatusConflict, map[string]any{"code": "op_id_reused"})
			return
		}
		if !claimed {
			h.waitClientOp(w, r, op)
			return
		}
		h.executeClientOp(w, r, kind, id, next)
	}
}

// opDigestParams delegates receipt-digest normalization to devicewire.ClientOpDigestParams.
func opDigestParams(kind string, raw []byte, params any) any {
	return devicewire.ClientOpDigestParams(kind, raw, params)
}

func normalizedOpParams(raw []byte) any {
	if len(bytes.TrimSpace(raw)) == 0 {
		return map[string]any{}
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var value, extra any
	if dec.Decode(&value) == nil && errors.Is(dec.Decode(&extra), io.EOF) {
		return value
	}
	// Invalid JSON still gets a stable digest, allowing a deterministic 400 to be replayed.
	return raw
}

type clientOpWriter struct {
	header    http.Header
	status    int
	body      bytes.Buffer
	reconnect bool // Manager refused admission before any dispatch
}

func (w *clientOpWriter) Header() http.Header { return w.header }
func (w *clientOpWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}
func (w *clientOpWriter) Write(b []byte) (int, error) {
	w.WriteHeader(http.StatusOK)
	return w.body.Write(b)
}

// clientOpForgetter drops a receipt claimed for nothing (db.DB): the operation's retry runs it again.
type clientOpForgetter interface {
	ForgetClientOp(ctx context.Context, id string) error
}

// clientOpRetry reports when a client-op receipt should be dropped so the caller can safely retry the same op id.
func clientOpRetry(kind string, body []byte) bool {
	var res struct {
		Code      string `json:"code"`
		Delivered string `json:"delivered"`
	}
	switch kind {
	case "message":
		_ = json.Unmarshal(body, &res)
		return (res.Code == assistantwire.CodeAssistantOffline && res.Delivered == "none") ||
			devicewire.MessageOpRetryable(res.Code, res.Delivered)
	case todoAnswerOp, todoRouteOp, todoCreateOp, "choose", "assistant_start":
		_ = json.Unmarshal(body, &res)
		return res.Code == assistantwire.CodeAssistantOffline
	}
	return false
}

// clientOpStoredKey carries a *bool that executeClientOp sets once it has stored the operation's receipt (or let it
// go, for the same op id to run again): a wrapper outside withClientOp says a final state only then (todo_receipts.go).
type clientOpStoredKey struct{}

func (h *Hub) executeClientOp(w http.ResponseWriter, r *http.Request, kind, id string, next http.HandlerFunc) {
	key := ""
	if kind == "message" {
		key = r.PathValue("mid") + "/" + r.PathValue("sid")
	}
	op, admitted := h.sourceClients.Enter(r.Context(), id, key)
	receipt := "unknown"
	defer func() { op.Finish(receipt) }()
	state := "unknown"
	var result json.RawMessage
	finished := false
	persist := func() error {
		// A disconnected caller must not prevent the operation's outcome from being recorded.
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return h.store.FinishClientOp(ctx, id, state, result)
	}
	defer func() {
		if !finished {
			_ = persist() // A panic may have happened after the side effect.
		}
	}()
	capture := &clientOpWriter{header: make(http.Header)}
	if admitted {
		next(capture, r)
	} else {
		writeErrorBody(capture, http.StatusServiceUnavailable, map[string]any{"code": assistantwire.CodeAssistantOffline, "delivered": "none"})
	}
	capture.WriteHeader(http.StatusOK)
	state = clientOpState(capture.status, capture.body.Bytes())
	if kind == todoAnswerOp || kind == todoRouteOp { // read as its final todo_send_state is (todo_receipts.go)
		state = todoReceiptState(capture.status, capture.body.Bytes())
	}
	saved := clientOpResult{Status: capture.status, Body: capture.body.Bytes(), ContentType: capture.header.Get("Content-Type")}
	result, _ = json.Marshal(saved)
	var err error
	if f, ok := h.store.(clientOpForgetter); ok && (capture.reconnect || clientOpRetry(kind, saved.Body)) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		err = f.ForgetClientOp(ctx, id)
		cancel()
		if err != nil { // kept, then: the stored answer comes back
			err = persist()
		}
	} else {
		err = persist()
	}
	finished = true
	if stored, ok := r.Context().Value(clientOpStoredKey{}).(*bool); ok {
		*stored = err == nil
	}
	if err != nil {
		writeErrorBody(w, http.StatusServiceUnavailable, map[string]any{"state": "unknown"})
		return
	}
	if capture.reconnect {
		receipt = "failed"
		// Only a released claim can be retried on the next connection.
		panic(http.ErrAbortHandler)
	}
	receipt = state
	if !admitted {
		receipt = "failed"
	}
	for key, values := range capture.header {
		w.Header()[key] = values
	}
	writeClientOpResult(w, saved)
}

func clientOpState(status int, body []byte) string {
	var reply struct {
		Delivered string `json:"delivered"`
	}
	_ = json.Unmarshal(body, &reply)
	if reply.Delivered == "unknown" || reply.Delivered == "yes" && status >= 400 {
		return "unknown"
	}
	if status >= 200 && status < 300 {
		return "done"
	}
	if status == http.StatusBadRequest || status == http.StatusConflict {
		return "failed"
	}
	return "unknown"
}

func writeClientOpResult(w http.ResponseWriter, result clientOpResult) {
	if result.ContentType != "" {
		w.Header().Set("Content-Type", result.ContentType)
	}
	localized := i18n.InboxJSON(i18n.OfWriter(w), result.Body)
	if !bytes.Equal(localized, result.Body) {
		w.Header().Del("Content-Length")
	}
	w.WriteHeader(result.Status)
	_, _ = w.Write(localized)
}

func (h *Hub) waitClientOp(w http.ResponseWriter, r *http.Request, op *hubstore.ClientOp) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		switch op.State {
		case "done", "failed":
			var result clientOpResult
			if json.Unmarshal(op.Result, &result) != nil || result.Status < 200 || result.Status > 599 {
				writeErrorBody(w, http.StatusServiceUnavailable, map[string]any{"state": "unknown"})
				return
			}
			writeClientOpResult(w, result)
			return
		case "unknown":
			// Start, checkout and reply retries must not repeat side effects or replace a recorded HTTP outcome.
			// A recovered pending operation has no result and remains explicitly unknown. An answer or a message to a to-do, replay what they answered, a definite failure
			// too (todo_receipts.go).
			if op.Kind == "start" || op.Kind == "assistant_start" || op.Kind == "worktree_create" || op.Kind == "lark_send" || op.Kind == "lark_thread_reply" ||
				op.Kind == todoAnswerOp || op.Kind == todoRouteOp || op.Kind == todoCreateOp {
				var result clientOpResult
				if json.Unmarshal(op.Result, &result) == nil && result.Status >= 200 && result.Status <= 599 {
					writeClientOpResult(w, result)
					return
				}
			}
			writeErrorBody(w, http.StatusAccepted, map[string]any{"state": "unknown"})
			return
		}
		select {
		case <-ctx.Done():
			writeErrorBody(w, http.StatusAccepted, map[string]any{"state": "pending"})
			return
		case <-ticker.C:
			fresh, err := h.store.ClientOp(ctx, op.ID)
			if ctx.Err() != nil {
				writeErrorBody(w, http.StatusAccepted, map[string]any{"state": "pending"})
				return
			}
			if err != nil || fresh == nil {
				writeErr(w, http.StatusServiceUnavailable, errors.New("operation receipt unavailable"))
				return
			}
			op = fresh
		}
	}
}

func (h *Hub) getClientOp(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !clientOpUUID.MatchString(id) {
		writeErr(w, http.StatusBadRequest, errors.New("operation id must be a UUID"))
		return
	}
	if h.store == nil {
		writeErr(w, http.StatusServiceUnavailable, errors.New("no database"))
		return
	}
	op, err := h.store.ClientOp(r.Context(), strings.ToLower(id))
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, err)
		return
	}
	if op == nil || (principalOf(r.Context()).ID != "" && op.DeviceID != principalOf(r.Context()).ID) {
		writeErr(w, http.StatusNotFound, errors.New("no such operation"))
		return
	}
	writeJSON(w, op)
}

// clientOpsCleanupEvery bounds the periodic client_ops cleanup (var for tests).
var clientOpsCleanupEvery = 24 * time.Hour

type clientOpsWake struct {
	mu       sync.Mutex
	wake     chan struct{}
	deferred bool
}

func (c *clientOpsWake) channel() chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.wake == nil {
		c.wake = make(chan struct{}, 1)
	}
	return c.wake
}

func (h *Hub) cleanupClientOps(ctx context.Context) {
	if h.store == nil {
		return
	}
	if !h.quiesce.beginOrDefer(func() {
		h.clientOps.mu.Lock()
		h.clientOps.deferred = true
		h.clientOps.mu.Unlock()
	}) {
		return
	}
	defer h.quiesce.end()
	cleanCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	err := h.store.CleanupClientOps(cleanCtx, time.Now().UTC().AddDate(0, 0, -30))
	cancel()
	if err != nil && ctx.Err() == nil {
		h.logf("clean client operations: %v", err)
	}
}

func (h *Hub) wakeClientOps() {
	h.clientOps.mu.Lock()
	deferred := h.clientOps.deferred
	h.clientOps.deferred = false
	ch := h.clientOps.wake
	h.clientOps.mu.Unlock()
	if !deferred || ch == nil {
		return
	}
	select {
	case ch <- struct{}{}:
	default:
	}
}

func (h *Hub) startClientOps(ctx context.Context) error {
	if err := h.store.RecoverClientOps(ctx); err != nil {
		return err
	}
	wake := h.clientOps.channel()
	go func() {
		ticker := time.NewTicker(clientOpsCleanupEvery)
		defer ticker.Stop()
		for {
			h.cleanupClientOps(ctx)
			select {
			case <-ctx.Done():
				return
			case <-wake:
			case <-ticker.C:
			}
		}
	}()
	return nil
}
