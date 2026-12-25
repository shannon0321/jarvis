package hub

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"maps"
	"net/http"
	"slices"
	"sort"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/bus"
	"github.com/shannon0321/jarvis/server/internal/extwire"
)

// ---- merged lists ----

// mergedLists are the list routes whose answer the hub merges over every manager (route → the array that is the
// list); each item gets "manager". The rest of the answer is the default manager's.
var mergedLists = map[string]string{
	"GET /api/v1/todos":      "todos",
	"GET /api/v1/extensions": "extensions",
	"GET /api/v1/plugins":    "plugins",
}

// listAnswer is one manager's answer to a list request.
type listAnswer struct {
	id      string
	status  int
	header  http.Header
	body    []byte
	decoded *listValues
}

func (a listAnswer) ok() bool { return a.status >= 200 && a.status < 300 }

type listValues struct {
	top   map[string]json.RawMessage
	items []json.RawMessage
}

// A response belongs to one route. Totals and rows share the same decoding,
// including the decision to skip failed responses and invalid lists.
func (a *listAnswer) values(key string) *listValues {
	if a.decoded != nil {
		return a.decoded
	}
	v := new(listValues)
	a.decoded = v
	if !a.ok() || json.Unmarshal(a.body, &v.top) != nil {
		v.top = nil
	} else if raw, ok := v.top[key]; ok && json.Unmarshal(raw, &v.items) != nil {
		v.top = nil
	}
	return v
}

// bufferedWriter keeps what a handler writes (a manager's answer to a list request).
type bufferedWriter struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func newBufferedWriter() *bufferedWriter { return &bufferedWriter{header: http.Header{}} }

func (b *bufferedWriter) Header() http.Header { return b.header }
func (b *bufferedWriter) Write(p []byte) (int, error) {
	if b.status == 0 {
		b.status = http.StatusOK
	}
	return b.body.Write(p)
}
func (b *bufferedWriter) Flush() {} // a relayed answer flushes as it streams; this one is written whole

func (b *bufferedWriter) WriteHeader(code int) {
	if b.status == 0 {
		b.status = code
	}
}

// listManagers are the managers a merged list asks: the default first, then the others connected now, by id.
func (h *Hub) listManagers(ctx context.Context) []string {
	def := h.defaultOwner(ctx)
	out := []string{def}
	var rest []string
	for _, p := range h.busRoster() {
		if p.Role == bus.RoleManager && p.ID != def {
			rest = append(rest, p.ID)
		}
	}
	sort.Strings(rest)
	return append(out, rest...)
}

// retainedListManagers also asks installed offline managers, so relayTo can serve their retained GET answers.
// Identities, never cache keys, decide who still belongs to the roster (kept a moment, busIdentities). An
// unreadable roster fails closed.
func (h *Hub) retainedListManagers(ctx context.Context) ([]string, error) {
	present := map[string]bool{}
	if h.builtinManager(assistantwire.AssistantID) {
		present[assistantwire.AssistantID] = true
	}
	if s := h.busStore(); s != nil {
		idents, err := h.busIdentities(ctx, s)
		if err != nil {
			return nil, err
		}
		for _, p := range idents {
			if p.Role == bus.RoleManager {
				present[p.ID] = true
			}
		}
	}
	for _, p := range h.busRoster() {
		if p.Role == bus.RoleManager {
			present[p.ID] = true
		}
	}
	def, err := h.defaultOwnerOrErr(ctx)
	if err != nil {
		return nil, err
	}
	var out []string
	for id := range present {
		if id != def {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	if present[def] { // a removed external default must not reappear from its retained answer
		out = append([]string{def}, out...)
	}
	return out, nil
}

// mergedAsk are the managers a merged request asks (mergeList) and the body each is asked with: the one the request is
// for (one it names, an extension's: its own, impliedManager), else every manager (listManagers; for a kept route also
// the installed offline ones, retainedListManagers). False when it answered.
func (h *Hub) mergedAsk(w http.ResponseWriter, r *http.Request) ([]string, []byte, bool) {
	ids := []string{}
	named, err := impliedManager(r)
	if err != nil {
		writeErrCode(w, http.StatusForbidden, codeOtherManager, err)
		return nil, nil, false
	}
	if named != "" {
		id, ok := h.owner(w, r, h.byRequest)
		if !ok {
			return nil, nil, false
		}
		ids = append(ids, id)
	} else if r.Method == http.MethodGet && slices.Contains(extwire.KeptRoutes, r.URL.Path) {
		ids, err = h.retainedListManagers(r.Context())
		if err != nil {
			writeErr(w, http.StatusServiceUnavailable, err)
			return nil, nil, false
		}
	} else {
		ids = h.listManagers(r.Context())
	}
	if len(ids) == 0 {
		writeErrCode(w, http.StatusServiceUnavailable, assistantwire.CodeAssistantOffline, errAssistantOffline)
		return nil, nil, false
	}
	body, err := readBody(w, r)
	if err != nil {
		return nil, nil, false
	}
	return ids, body, true
}

// mergeList answers a list request: a request for a manager (one it names, an extension's: its own, impliedManager) gets
// that manager's answer, else every manager is asked (ask, one after the other: the managers are few) and the lists under key merged, the default's first. Every
// item is stamped with its manager. A manager that does not answer is left out; when none does, the default's
// answer is given as it is.
func (h *Hub) mergeList(w http.ResponseWriter, r *http.Request, key string, ask func(w http.ResponseWriter, r *http.Request, id string)) {
	ids, body, ok := h.mergedAsk(w, r)
	if !ok {
		return
	}
	var answers []listAnswer
	for _, id := range ids {
		bw := newBufferedWriter()
		asked := withBody(r, body)
		if key == "todos" {
			asked.Header.Del("If-None-Match") // the merged list's validator is the hub's: a manager's 304 would leave its todos out
		}
		ask(bw, asked, id)
		ans := listAnswer{id: id, status: cmp.Or(bw.status, http.StatusOK), header: bw.header, body: bw.body.Bytes()}
		if key == "todos" && ans.ok() {
			h.noteTodoOwners(&ans)
		}
		answers = append(answers, ans)
	}
	if key == "todos" {
		writeTaggedList(w, r, key, answers, todoListSums(answers)) // the counts added up (todo_view.go)
		return
	}
	writeMerged(w, key, answers)
}

// writeTaggedList is writeMerged with a validator, for the to-dos (#9590): the merged list is the same bytes while
// nothing it lists changed, and most "todos" events change nothing it lists (a mark, a done to-do's note), yet each
// had every app read the whole list again (about 200 KB on a busy hub). A 200 carries ETag W/"t1-<the first 128 bits
// of the SHA-256 of its bytes>"; a request whose If-None-Match names it gets 304 with the 200's headers and no body.
// set are top-level members written instead of the default's (writeMergedSet), so the tag covers them too.
func writeTaggedList(w http.ResponseWriter, r *http.Request, key string, answers []listAnswer, set map[string]json.RawMessage) {
	out := newBufferedWriter()
	writeMergedSet(out, key, answers, set)
	status := cmp.Or(out.status, http.StatusOK)
	hd := w.Header()
	for k, v := range out.header {
		hd[k] = slices.Clone(v)
	}
	if status == http.StatusOK {
		sum := sha256.Sum256(out.body.Bytes())
		tag := `W/"t1-` + hex.EncodeToString(sum[:16]) + `"`
		hd.Set("ETag", tag)
		if inm := r.Header.Values("If-None-Match"); len(inm) > 0 && tagMatches(inm, tag) {
			hd.Del("Content-Length")
			w.WriteHeader(http.StatusNotModified)
			return
		}
	}
	w.WriteHeader(status)
	_, _ = w.Write(out.body.Bytes())
}

// tagMatches: an If-None-Match (its values, each a list) names tag by weak comparison, or is "*".
func tagMatches(values []string, tag string) bool {
	opaque := strings.TrimPrefix(tag, "W/")
	for _, v := range values {
		for _, t := range strings.Split(v, ",") {
			t = strings.TrimSpace(t)
			if t == "*" || strings.TrimPrefix(t, "W/") == opaque {
				return true
			}
		}
	}
	return false
}

// noteTodoOwners records the owner of each todo in a successful response.
func (h *Hub) noteTodoOwners(a *listAnswer) {
	for _, id := range decodedTodoIDs(a.body) {
		if id != "" {
			h.noteTodoOwner(id, a.id)
		}
	}
}

// decodedTodoIDs are the ids of a todos list's items as encoding/json reads them, "" for an item without one; none
// when the body does not decode.
func decodedTodoIDs(body []byte) []string {
	var t struct {
		Todos []struct {
			ID string `json:"id"`
		} `json:"todos"`
	}
	if json.Unmarshal(body, &t) != nil {
		return nil
	}
	ids := make([]string, len(t.Todos))
	for i, td := range t.Todos {
		ids[i] = td.ID
	}
	return ids
}

// writeMerged writes answers merged (see mergeList): the top level of the first answer that is a JSON object (the
// default's, unless it failed), its list under key holding every such answer's items stamped with their manager, keys
// sorted, as encoding/json writes a map. Nobody answered that way: the default's answer as it is.
func writeMerged(w http.ResponseWriter, key string, answers []listAnswer) {
	writeMergedSet(w, key, answers, nil)
}

// writeMergedSet is writeMerged with the top-level members of set (a JSON value by key, never key itself) written
// instead of the default's, or beside them when it has none: what the hub adds up over the managers (the to-dos'
// counts). Nobody answered: the default's answer as it is, without them.
func writeMergedSet(w http.ResponseWriter, key string, answers []listAnswer, set map[string]json.RawMessage) {
	var base *listAnswer
	items := make([]any, 0)
	var top map[string]json.RawMessage
	for i := range answers {
		a := &answers[i]
		v := a.values(key)
		if v.top == nil {
			continue
		}
		for _, it := range v.items {
			items = append(items, stampManager(it, a.id))
		}
		if base == nil {
			base, top = a, maps.Clone(v.top)
		}
	}
	if base == nil { // nobody answered: the default's answer as it is
		a := answers[0]
		copyHeader(w.Header(), a.header)
		w.WriteHeader(a.status)
		_, _ = w.Write(a.body)
		return
	}
	top[key], _ = json.Marshal(items)
	maps.Copy(top, set)
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(top)
	copyHeader(w.Header(), base.header)
	w.Header().Del("Content-Length")
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(base.status)
	_, _ = w.Write(buf.Bytes())
}

func copyHeader(dst, src http.Header) {
	for k, v := range src {
		dst[k] = v
	}
}

// appendJSONID appends id as json.Marshal writes it, quoting it by hand when nothing in it is escaped.
func appendJSONID(out []byte, id string) []byte {
	for i := 0; i < len(id); i++ {
		if c := id[i]; c < 0x20 || c > 0x7e || c == '"' || c == '\\' || c == '<' || c == '>' || c == '&' {
			b, _ := json.Marshal(id)
			return append(out, b...)
		}
	}
	out = append(out, '"')
	out = append(out, id...)
	return append(out, '"')
}

// stampManager keeps unknown members in their original order. An existing
// stamp uses the sorted map representation used by older hubs for replacement.
func stampManager(item json.RawMessage, id string) any {
	var header struct {
		Manager json.RawMessage `json:"manager"`
	}
	if jsontext.Value(item).Kind() != '{' || jsonv2.Unmarshal(item, &header, json.DefaultOptionsV1(), jsonv2.MatchCaseInsensitiveNames(false)) != nil {
		return item
	}
	if header.Manager != nil {
		var fields map[string]json.RawMessage
		_ = json.Unmarshal(item, &fields)
		fields[ManagerQuery], _ = json.Marshal(id)
		return fields
	}
	return struct {
		Manager string         `json:"manager"`
		Fields  jsontext.Value `json:",embed"`
	}{id, jsontext.Value(item)}
}

// readBody reads r's body (a list request has none, or a small one) so every manager can be asked with it; it
// answered when it fails.
func readBody(w http.ResponseWriter, r *http.Request) ([]byte, error) {
	if r.Body == nil || r.Body == http.NoBody {
		return nil, nil
	}
	var b bytes.Buffer
	if _, err := b.ReadFrom(http.MaxBytesReader(w, r.Body, busHTTPLimit)); err != nil {
		writeBodyErr(w, err, err)
		return nil, err
	}
	return b.Bytes(), nil
}

// withBody is r with body to read again.
func withBody(r *http.Request, body []byte) *http.Request {
	r2 := r.Clone(r.Context())
	if body == nil {
		r2.Body = http.NoBody
	} else {
		r2.Body = readCloser{bytes.NewReader(body)}
	}
	return r2
}

type readCloser struct{ *bytes.Reader }

func (readCloser) Close() error { return nil }

// notifyManagers sends every connected manager a one-way event (what the hub saw that is no one manager's: the apps
// it has, a mute, a source with something new); errBusOffline when none is connected.
func (h *Hub) notifyManagers(event string, params any) error {
	sent := false
	for _, p := range h.busRoster() {
		if p.Role == bus.RoleManager && h.notifyBus(p.ID, event, params) == nil {
			sent = true
		}
	}
	if !sent {
		return errBusOffline
	}
	return nil
}
