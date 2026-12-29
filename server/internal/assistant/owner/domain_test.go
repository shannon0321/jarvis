package owner

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	wire "github.com/shannon0321/jarvis/server/internal/assistantwire"
)

type memStore struct {
	mu   sync.Mutex
	vals map[string][]byte
}

func (m *memStore) Setting(_ context.Context, key string, out any) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	raw, ok := m.vals[key]
	if !ok {
		return false, nil
	}
	return true, json.Unmarshal(raw, out)
}

func (m *memStore) PutSetting(_ context.Context, key string, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.vals[key] = raw
	return nil
}

type harness struct {
	t     *testing.T
	store *memStore
	// configured is what manager.json names the owner.
	configured string
	// told are the owners the apps were told of.
	told []wire.Owner
	mux  *http.ServeMux
	d    *Domain
}

func newHarness(t *testing.T) *harness {
	h := &harness{t: t, store: &memStore{vals: map[string][]byte{}}, mux: http.NewServeMux()}
	h.d = New(Dependencies{
		Store:      func() Store { return h.store },
		Configured: func(context.Context) string { return h.configured },
		Event: func(_ context.Context, ev map[string]any) {
			if ev["type"] != "assistant_owner" || len(ev) != 2 {
				t.Errorf("event: %v", ev)
			}
			o, _ := ev["owner"].(wire.Owner)
			h.told = append(h.told, o)
		},
		Handle: func(pattern string, fn http.HandlerFunc) { h.mux.HandleFunc(pattern, fn) },
		Full:   func(r *http.Request) bool { return r.Header.Get("X-Example-Role") != "answer" },
	})
	return h
}

func (h *harness) now() wire.Owner {
	h.t.Helper()
	o, err := h.d.Now(context.Background())
	if err != nil {
		h.t.Fatal(err)
	}
	return o
}

// put sends body as the app does and returns the answer's status and body.
func (h *harness) put(role, body string) (int, map[string]any) {
	h.t.Helper()
	r := httptest.NewRequest(http.MethodPut, "/api/v1/assistant/owner", strings.NewReader(body))
	if role != "" {
		r.Header.Set("X-Example-Role", role)
	}
	w := httptest.NewRecorder()
	h.mux.ServeHTTP(w, r)
	var out map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		h.t.Fatalf("answer %d %q: %v", w.Code, w.Body, err)
	}
	return w.Code, out
}

func (h *harness) saves(body string) wire.Owner {
	h.t.Helper()
	code, out := h.put("", body)
	if code != http.StatusOK {
		h.t.Fatalf("PUT %.80s: %d %v", body, code, out)
	}
	raw, _ := json.Marshal(out)
	var o wire.Owner
	if err := json.Unmarshal(raw, &o); err != nil {
		h.t.Fatal(err)
	}
	return o
}

// sized is a small photo padded after its end to n bytes: the header still reads, so only its size differs.
func sized(t *testing.T, n int) string {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(photo(t, 64, 64), photoPrefix))
	if err != nil || len(raw) > n {
		t.Fatalf("%d bytes, %v", len(raw), err)
	}
	return photoPrefix + base64.StdEncoding.EncodeToString(append(raw, make([]byte, n-len(raw))...))
}

// photo is a w by h picture as a data URL.
func photo(t *testing.T, w, h int) string {
	t.Helper()
	img := image.NewGray(image.Rect(0, 0, w, h))
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	return photoPrefix + base64.StdEncoding.EncodeToString(b.Bytes())
}

func body(t *testing.T, fields map[string]any) string {
	t.Helper()
	raw, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestTheConfiguredNameStandsUntilOneIsSaved(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	if got := h.now(); got.Name != "" || got.Chosen || got.Photo != "" || !slices.Contains(hues[:], got.Hue) {
		t.Fatalf("with nothing known: %+v", got)
	}
	h.configured = "Alice"
	before := h.now()
	if before.Name != "Alice" || before.Chosen || before.Hue != hueOf("Alice") {
		t.Fatalf("with the file's name: %+v", before)
	}
	got := h.saves(`{"name":"  Bob  "}`)
	if want := (wire.Owner{Name: "Bob", Hue: hueOf("Bob"), Chosen: true}); got != want || h.now() != want {
		t.Fatalf("saved: %+v, read: %+v, want %+v", got, h.now(), want)
	}
	h.configured = "Carol"
	if got := h.now(); got.Name != "Bob" {
		t.Fatalf("the file's name over the saved one: %+v", got)
	}
}

func TestTheHueOfTheFirstSavedNameOutlivesRenames(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	// Two names of different colours, so that a hue worked out again would show.
	first, second := "Alice", "Bob"
	if hueOf(first) == hueOf(second) {
		t.Fatalf("%q and %q share a hue: pick another pair", first, second)
	}
	hue := h.saves(body(t, map[string]any{"name": first})).Hue
	if hue != hueOf(first) {
		t.Fatalf("hue of the first name: %s", hue)
	}
	if got := h.saves(body(t, map[string]any{"name": second})); got.Hue != hue || got.Name != second {
		t.Fatalf("renamed: %+v, the hue was %s", got, hue)
	}
}

func TestAChangeIsToldOnceAndOnlyWhenSomethingChanged(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.configured = "Alice"
	// Saving the name in effect is a change: it is chosen now.
	want := wire.Owner{Name: "Alice", Hue: hueOf("Alice"), Chosen: true}
	h.saves(`{"name":"Alice"}`)
	if !slices.Equal(h.told, []wire.Owner{want}) {
		t.Fatalf("told: %+v", h.told)
	}
	for _, same := range []string{`{"name":"Alice"}`, `{"name":" Alice "}`, `{}`, `{"photo":""}`} {
		if got := h.saves(same); got != want {
			t.Fatalf("PUT %s: %+v", same, got)
		}
	}
	if len(h.told) != 1 {
		t.Fatalf("told of no change: %+v", h.told)
	}
	face := photo(t, 160, 160)
	want.Photo = face
	if got := h.saves(body(t, map[string]any{"photo": face})); got != want || len(h.told) != 2 || h.told[1] != want {
		t.Fatalf("photo: %+v, told: %+v", got, h.told)
	}
	want.Photo = ""
	if got := h.saves(`{"photo":""}`); got != want || len(h.told) != 3 || h.told[2] != want {
		t.Fatalf("photo removed: %+v, told: %+v", got, h.told)
	}
}

// A photo alone chooses no name; its hue follows the name in effect until one is saved.
func TestAPhotoWithoutANameChoosesNoName(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.configured = "Alice"
	face := photo(t, 64, 64)
	got := h.saves(body(t, map[string]any{"photo": face}))
	if want := (wire.Owner{Name: "Alice", Photo: face, Hue: hueOf("Alice")}); got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	h.configured = "Bob"
	if got := h.now(); got.Hue != hueOf("Bob") || got.Photo != face {
		t.Fatalf("after the file's name changed: %+v", got)
	}
}

func TestAssistantPhotoIsSavedReplacedAndClearedIndependently(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	mine := photo(t, 160, 160)
	h.saves(body(t, map[string]any{"photo": mine}))
	for _, picture := range []string{photo(t, 64, 64), sized(t, photoMost), ""} {
		got := h.saves(body(t, map[string]any{"assistant_photo": picture}))
		if got.Photo != mine || got.AssistantPhoto != picture || h.now() != got || h.told[len(h.told)-1] != got {
			t.Fatal("the saved photos, response and push must agree")
		}
		if got := h.saves(`{"team":"Billing"}`); got.AssistantPhoto != picture {
			t.Fatal("an unrelated edit changed the assistant photo")
		}
	}
}

func TestARefusedChangeSaysWhyAndChangesNothing(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.saves(`{"name":"Alice"}`)
	before := h.now()
	var png64 bytes.Buffer
	if err := png.Encode(&png64, image.NewGray(image.Rect(0, 0, 64, 64))); err != nil {
		t.Fatal(err)
	}
	good := photo(t, 160, 160)
	for name, c := range map[string]struct{ body, code string }{
		"the app's name":           {body(t, map[string]any{"name": "persona"}), "reserved_name"},
		"an empty name":            {`{"name":"  "}`, "bad_name"},
		"a long name":              {body(t, map[string]any{"name": strings.Repeat("a", 41)}), "bad_name"},
		"a reversed name":          {`{"name":"a\u202eb"}`, "bad_name"},
		"no data URL":              {body(t, map[string]any{"photo": "https://example.com/a.jpg"}), "bad_photo"},
		"another type":             {body(t, map[string]any{"photo": "data:image/png;base64,aGk="}), "bad_photo"},
		"not base64":               {body(t, map[string]any{"photo": photoPrefix + "%%%"}), "bad_photo"},
		"not a JPEG":               {body(t, map[string]any{"photo": photoPrefix + base64.StdEncoding.EncodeToString(png64.Bytes())}), "bad_photo"},
		"wider than high":          {body(t, map[string]any{"photo": photo(t, 160, 120)}), "bad_photo"},
		"under 64 px":              {body(t, map[string]any{"photo": photo(t, 63, 63)}), "bad_photo"},
		"over 512 px":              {body(t, map[string]any{"photo": photo(t, 513, 513)}), "bad_photo"},
		"over 32 KB":               {body(t, map[string]any{"photo": sized(t, photoMost+1)}), "bad_photo"},
		"bad assistant photo":      {body(t, map[string]any{"photo": good, "assistant_photo": photo(t, 160, 120)}), "bad_photo"},
		"oversize assistant photo": {body(t, map[string]any{"assistant_photo": sized(t, photoMost+1)}), "bad_photo"},
		"good name and bad":        {body(t, map[string]any{"name": "Bob", "photo": photoPrefix}), "bad_photo"},
		"a long team":              {body(t, map[string]any{"team": strings.Repeat("a", 41)}), "bad_team"},
		"a team of lines":          {`{"team":"Billing\nand more"}`, "bad_team"},
		"a reversed team":          {`{"team":"a\u202eb"}`, "bad_team"},
		"good name, team":          {`{"name":"Bob","team":"\u0007"}`, "bad_team"},
		"bad name and good":        {body(t, map[string]any{"name": "Persona", "photo": good}), "reserved_name"},
	} {
		code, out := h.put("", c.body)
		if code != http.StatusBadRequest || out["code"] != c.code {
			t.Errorf("%s: %d %v", name, code, out)
		}
		// The refusal of the app's name repeats the word that was typed.
		var sent wire.OwnerPut
		if c.code == "reserved_name" {
			if err := json.Unmarshal([]byte(c.body), &sent); err != nil || !strings.Contains(out["error"].(string), *sent.Name) {
				t.Errorf("%s: %v", name, out)
			}
		}
	}
	if got := h.now(); got != before || len(h.told) != 1 {
		t.Fatalf("a refused change moved something: %+v, told %+v", got, h.told)
	}
	// The same bounds are fine just inside.
	h.saves(body(t, map[string]any{"photo": photo(t, 512, 512)}))
	h.saves(body(t, map[string]any{"photo": sized(t, photoMost)}))
}

// A team is trimmed and kept through other changes; no word is reserved, and "" takes it away.
func TestTheTeam(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.configured = "Alice"
	want := wire.Owner{Name: "Alice", Team: "Order storage", Hue: hueOf("Alice")}
	if got := h.saves(`{"team":"  Order storage "}`); got != want || h.now() != want || len(h.told) != 1 {
		t.Fatalf("saved: %+v, read: %+v, told: %+v", got, h.now(), h.told)
	}
	h.saves(`{"team":"Order storage"}`)
	if len(h.told) != 1 {
		t.Fatalf("told of no change: %+v", h.told)
	}
	if got := h.saves(`{"name":"Bob"}`); got.Team != "Order storage" {
		t.Fatalf("renamed: %+v", got)
	}
	for _, team := range []string{"Persona", strings.Repeat("é", 40)} {
		if got := h.saves(body(t, map[string]any{"team": team})); got.Team != team {
			t.Fatalf("%q: %+v", team, got)
		}
	}
	if got := h.saves(`{"team":""}`); got.Team != "" || got.Name != "Bob" || h.now().Team != "" {
		t.Fatalf("removed: %+v", got)
	}
	// none is said as "", never left out: a page offers the field only to a manager that sends it
	if _, out := h.put("", `{}`); out["team"] != "" {
		t.Fatalf("no team: %v", out["team"])
	}
}

func TestOnlyAFullDeviceChangesTheOwner(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	if code, out := h.put("answer", `{"name":"Alice"}`); code != http.StatusForbidden {
		t.Fatalf("%d %v", code, out)
	}
	if got := h.now(); got.Chosen {
		t.Fatalf("saved all the same: %+v", got)
	}
}

func TestWithoutADatabaseTheNameReadsAndNothingSaves(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	d := New(Dependencies{Configured: func(context.Context) string { return "Alice" },
		Handle: func(pattern string, fn http.HandlerFunc) { mux.HandleFunc(pattern, fn) }})
	if got, err := d.Now(context.Background()); err != nil || got.Name != "Alice" || got.Chosen {
		t.Fatalf("%+v %v", got, err)
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/api/v1/assistant/owner", strings.NewReader(`{"name":"Bob"}`)))
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}
