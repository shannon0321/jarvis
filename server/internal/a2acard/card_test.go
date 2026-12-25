package a2acard

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

const baseCardJSON = `{
  "name": "Route Planner",
  "description": "Plans routes.",
  "supportedInterfaces": [
    {"url": "https://agent.example/a2a/v1", "protocolBinding": "JSONRPC", "protocolVersion": "1.0"},
    {"url": "https://agent.example/a2a/rest", "protocolBinding": "HTTP+JSON", "protocolVersion": "1.0"}
  ],
  "provider": {"url": "https://example.org", "organization": "Example Org"},
  "version": "1.2.0",
  "capabilities": {"streaming": true},
  "securitySchemes": {"bearer": {"httpAuthSecurityScheme": {"scheme": "Bearer"}}},
  "securityRequirements": [{"schemes": {"bearer": {"list": []}}}],
  "defaultInputModes": ["text/plain"],
  "defaultOutputModes": ["text/plain"],
  "skills": [
    {"id": "route", "name": "Route", "description": "Plans a route.", "tags": ["maps"], "examples": ["From A to B"]}
  ]
}`

// cardJSON is the base card with edit applied (numbers stay json.Number).
func cardJSON(t *testing.T, edit func(m map[string]any)) []byte {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(baseCardJSON))
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil {
		t.Fatal(err)
	}
	if edit != nil {
		edit(m)
	}
	out, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestParseValidCard(t *testing.T) {
	t.Parallel()
	card, warnings, err := Parse([]byte(baseCardJSON), false)
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 0 {
		t.Errorf("warnings = %v", warnings)
	}
	if card.Name != "Route Planner" || len(card.SupportedInterfaces) != 2 || len(card.Skills) != 1 ||
		card.SecuritySchemes["bearer"].Kind() != "httpAuth" || card.Capabilities.Streaming == nil {
		t.Fatalf("card = %+v", card)
	}
}

func TestParseWarnings(t *testing.T) {
	t.Parallel()
	scheme := func(name string, s map[string]any) func(m map[string]any) {
		return func(m map[string]any) { m["securitySchemes"].(map[string]any)[name] = s }
	}
	for _, tc := range []struct {
		name      string
		allowHTTP bool
		edit      func(m map[string]any)
		want      []string
	}{
		{"api key in query", false, scheme("k", map[string]any{
			"apiKeySecurityScheme": map[string]any{"location": "query", "name": "api_key"}}),
			[]string{"api_key_in_query"}},
		{"implicit flow", false, scheme("o", map[string]any{"oauth2SecurityScheme": map[string]any{
			"flows": map[string]any{"implicit": map[string]any{"authorizationUrl": "https://a.example/auth"}}}}),
			[]string{"deprecated_oauth_flow:implicit"}},
		{"password flow", false, scheme("o", map[string]any{"oauth2SecurityScheme": map[string]any{
			"flows": map[string]any{"password": map[string]any{"tokenUrl": "https://a.example/token"}}}}),
			[]string{"deprecated_oauth_flow:password"}},
		{"authorization code flow", false, scheme("o", map[string]any{"oauth2SecurityScheme": map[string]any{
			"flows": map[string]any{"authorizationCode": map[string]any{
				"authorizationUrl": "https://a.example/auth", "tokenUrl": "https://a.example/token"}}}}),
			[]string{"unsupported_oauth_flow:authorizationCode"}},
		{"client credentials over http", false, scheme("o", map[string]any{"oauth2SecurityScheme": map[string]any{
			"flows": map[string]any{"clientCredentials": map[string]any{"tokenUrl": "http://a.example/token"}}}}),
			[]string{"insecure_token_url"}},
		{"client credentials over https", false, scheme("o", map[string]any{"oauth2SecurityScheme": map[string]any{
			"flows": map[string]any{"clientCredentials": map[string]any{"tokenUrl": "https://a.example/token"}}}}),
			nil},
		{"openid connect", false, scheme("oidc", map[string]any{"openIdConnectSecurityScheme": map[string]any{
			"openIdConnectUrl": "https://a.example/.well-known/openid-configuration"}}),
			[]string{"unsupported_scheme:openIdConnect"}},
		{"mtls", false, scheme("m", map[string]any{"mtlsSecurityScheme": map[string]any{}}),
			[]string{"unsupported_scheme:mtls"}},
		{"digest auth", false, scheme("d", map[string]any{"httpAuthSecurityScheme": map[string]any{"scheme": "Digest"}}),
			[]string{"unsupported_http_auth"}},
		{"unknown scheme", false, scheme("u", map[string]any{"somethingElse": map[string]any{}}),
			[]string{"unknown_scheme"}},
		{"undeclared scheme reference", false, func(m map[string]any) {
			m["securityRequirements"] = []any{map[string]any{"schemes": map[string]any{"nope": map[string]any{"list": []any{}}}}}
		}, []string{"unknown_scheme_reference"}},
		{"grpc only", false, func(m map[string]any) {
			m["supportedInterfaces"] = []any{map[string]any{
				"url": "https://agent.example/grpc", "protocolBinding": "GRPC", "protocolVersion": "1.0"}}
		}, []string{"no_supported_binding"}},
		{"old protocol version", false, func(m map[string]any) {
			m["supportedInterfaces"] = []any{map[string]any{
				"url": "https://agent.example/a2a", "protocolBinding": "JSONRPC", "protocolVersion": "0.3"}}
		}, []string{"no_supported_binding"}},
		{"http interface allowed", true, func(m map[string]any) {
			m["supportedInterfaces"].([]any)[0].(map[string]any)["url"] = "http://127.0.0.1:8080/a2a"
		}, []string{"insecure_interface"}},
		{"loopback http interface allowed without allowHTTP", false, func(m map[string]any) {
			m["supportedInterfaces"].([]any)[0].(map[string]any)["url"] = "http://localhost:8080/a2a"
			m["supportedInterfaces"].([]any)[1].(map[string]any)["url"] = "http://[::1]:8080/rest"
		}, []string{"insecure_interface"}},
		{"hidden characters", false, func(m map[string]any) {
			m["name"] = "Route \u202ePlanner"
		}, []string{"hidden_characters"}},
		{"hidden characters in a skill id", false, func(m map[string]any) {
			m["skills"].([]any)[0].(map[string]any)["id"] = "ro\u200bute"
		}, []string{"hidden_characters"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, got, err := Parse(cardJSON(t, tc.edit), tc.allowHTTP)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("warnings = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestParseSanitizesText(t *testing.T) {
	t.Parallel()
	raw := cardJSON(t, func(m map[string]any) {
		m["name"] = "Route\u202e Planner\u200b"
		m["description"] = "第一行\n第二行\u2066\u2069\ufeff"
		m["skills"].([]any)[0].(map[string]any)["tags"] = []any{"ma\u00adps"}
	})
	card, warnings, err := Parse(raw, false)
	if err != nil {
		t.Fatal(err)
	}
	if card.Name != "Route Planner" || card.Description != "第一行\n第二行" || card.Skills[0].Tags[0] != "maps" {
		t.Fatalf("card = %q %q %q", card.Name, card.Description, card.Skills[0].Tags)
	}
	if !slices.Contains(warnings, WarnHiddenCharacters) {
		t.Fatalf("warnings = %v", warnings)
	}
}

func TestParseRefuses(t *testing.T) {
	t.Parallel()
	iface := func(field string, v any) func(m map[string]any) {
		return func(m map[string]any) { m["supportedInterfaces"].([]any)[0].(map[string]any)[field] = v }
	}
	for name, edit := range map[string]func(m map[string]any){
		"no name":                     func(m map[string]any) { delete(m, "name") },
		"hidden-only name":            func(m map[string]any) { m["name"] = "\u200b\u202e " },
		"no interfaces":               func(m map[string]any) { delete(m, "supportedInterfaces") },
		"empty interfaces":            func(m map[string]any) { m["supportedInterfaces"] = []any{} },
		"no protocolBinding":          iface("protocolBinding", ""),
		"relative url":                iface("url", "/a2a/v1"),
		"http url":                    iface("url", "http://agent.example/a2a"),
		"spoofed loopback http url":   iface("url", "http://localhost.evil.example/a2a"),
		"ipv4-mapped loopback http":   iface("url", "http://[::ffff:127.0.0.1]:8080/a2a"),
		"ftp url":                     iface("url", "ftp://agent.example/a2a"),
		"url without host":            iface("url", "https:///a2a"),
		"url with credentials":        iface("url", "https://user:pw@agent.example/a2a"),
		"url with hidden characters":  iface("url", "https://agent.example/\u202ea2a"),
		"wrong type":                  func(m map[string]any) { m["name"] = 5 },
		"interfaces is not an array":  func(m map[string]any) { m["supportedInterfaces"] = "https://agent.example" },
		"65 skills":                   func(m map[string]any) { m["skills"] = skills(65) },
		"url with control characters": iface("url", "https://agent.example/a\u0000b"),
	} {
		t.Run(name, func(t *testing.T) {
			if _, _, err := Parse(cardJSON(t, edit), false); !errors.Is(err, ErrInvalid) {
				t.Fatalf("Parse: %v, want ErrInvalid", err)
			}
		})
	}
	for name, raw := range map[string]string{
		"not an object": `[]`,
		"duplicate key": `{"name":"A","name":"B","supportedInterfaces":[{"url":"https://a.example","protocolBinding":"JSONRPC"}]}`,
		"invalid UTF-8": "{\"name\":\"\xff\",\"supportedInterfaces\":[]}",
		"trailing data": baseCardJSON + `{}`,
	} {
		if _, _, err := Parse([]byte(raw), false); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: Parse: %v, want ErrInvalid", name, err)
		}
	}
}

func skills(n int) []any {
	out := make([]any, n)
	for i := range out {
		out[i] = map[string]any{"id": fmt.Sprintf("s%d", i), "name": "S", "description": "", "tags": []any{}}
	}
	return out
}

func TestParseBounds(t *testing.T) {
	t.Parallel()
	// Depth: the card object is 1, so 15 nested arrays make 16 and 16 make 17.
	nested := func(n int) []byte {
		card := cardJSON(t, nil)
		return []byte(strings.TrimSuffix(string(card), "}") + `,"x":` + strings.Repeat("[", n) + strings.Repeat("]", n) + "}")
	}
	if _, _, err := Parse(nested(15), false); err != nil {
		t.Errorf("depth 16: %v", err)
	}
	if _, _, err := Parse(nested(16), false); !errors.Is(err, ErrInvalid) {
		t.Errorf("depth 17: %v, want ErrInvalid", err)
	}

	if _, _, err := Parse(cardJSON(t, func(m map[string]any) { m["skills"] = skills(MaxSkills) }), false); err != nil {
		t.Errorf("64 skills: %v", err)
	}
	if _, _, err := Parse(cardJSON(t, func(m map[string]any) { m["skills"] = skills(MaxSkills + 1) }), false); err == nil {
		t.Error("65 skills accepted")
	}

	card := cardJSON(t, nil)
	full := append(slices.Clone(card), bytes.Repeat([]byte(" "), MaxCardBytes-len(card))...)
	if _, _, err := Parse(full, false); err != nil {
		t.Errorf("64 KiB: %v", err)
	}
	if _, _, err := Parse(append(full, ' '), false); !errors.Is(err, ErrTooLarge) {
		t.Errorf("64 KiB + 1: %v, want ErrTooLarge", err)
	}
}

func TestCleanText(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"plain text":                     "plain text",
		"abc\u202edef":                   "abcdef", // right-to-left override
		"zero\u200bwidth":                "zerowidth",
		"\ufeffbom":                      "bom",
		"你好，世界\n第二行\t制表":                 "你好，世界\n第二行\t制表",
		"emoji 😀 stays":                  "emoji 😀 stays",
		"c0 \x00\x07\x1b[31m\r":          "c0 [31m",
		"c1 \u0085\u009b del \x7f":       "c1  del ",
		"bidi \u202a\u202b\u202c\u202d!": "bidi !",
		"isolates \u2066\u2067\u2068\u2069 \u200e\u200f\u061c": "isolates  ",
		"joiners \u200c\u200d\u2060\u180e":                     "joiners ",
		"soft\u00adhyphen":                                     "softhyphen",
		"tags \U000E0049\U000E0047\U000E004E":                  "tags ",
		"invisible \u2062times":                                "invisible times",
		"invalid \xff byte":                                    "invalid  byte",
		"replacement \ufffd kept":                              "replacement \ufffd kept",
		"":                                                     "",
	} {
		if got := CleanText(in); got != want {
			t.Errorf("CleanText(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSanitizeDoesNotModifyItsArgument(t *testing.T) {
	t.Parallel()
	card, _, err := Parse(cardJSON(t, nil), false)
	if err != nil {
		t.Fatal(err)
	}
	card.Skills[0].Tags[0] = "ma\u200bps"
	card.Provider.Organization = "Org\u202e"
	desc := "bearer\u200b"
	card.SecuritySchemes["bearer"].HTTPAuth.Description = desc
	clean := Sanitize(card)
	if clean.Skills[0].Tags[0] != "maps" || clean.Provider.Organization != "Org" ||
		clean.SecuritySchemes["bearer"].HTTPAuth.Description != "bearer" {
		t.Fatalf("Sanitize = %+v", clean)
	}
	if card.Skills[0].Tags[0] != "ma\u200bps" || card.Provider.Organization != "Org\u202e" ||
		card.SecuritySchemes["bearer"].HTTPAuth.Description != desc {
		t.Fatal("Sanitize modified the card passed in")
	}
}

func TestWellKnownURL(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"agent.example":                                      "https://agent.example/.well-known/agent-card.json",
		"  https://Agent.Example  ":                          "https://agent.example/.well-known/agent-card.json",
		"https://agent.example:8443/some/path?q=1#frag":      "https://agent.example:8443/.well-known/agent-card.json",
		"https://agent.example/cards/main.json#x":            "https://agent.example/cards/main.json",
		"https://agent.example/.well-known/agent-card.json":  "https://agent.example/.well-known/agent-card.json",
		"http://127.0.0.1:9000":                              "http://127.0.0.1:9000/.well-known/agent-card.json",
		"https://[2001:db8::1]/x":                            "https://[2001:db8::1]/.well-known/agent-card.json",
		"https://agent.example/v1/agent.JSON?signed=abc#top": "https://agent.example/v1/agent.JSON?signed=abc",
	} {
		got, err := WellKnownURL(in)
		if err != nil || got != want {
			t.Errorf("WellKnownURL(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"", "   ", "ftp://agent.example", "https://user:pw@agent.example", "https://", "https:///x",
		"javascript:alert(1)"} {
		if got, err := WellKnownURL(in); err == nil {
			t.Errorf("WellKnownURL(%q) = %q, want an error", in, got)
		}
	}
}

// recorder is an httptest handler's log of the requests it saw.
type recorder struct {
	mu   sync.Mutex
	reqs []*http.Request
}

func (r *recorder) add(req *http.Request) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reqs = append(r.reqs, req.Clone(context.Background()))
}

func (r *recorder) all() []*http.Request {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.reqs)
}

func TestFetchSendsNoCredentials(t *testing.T) {
	t.Parallel()
	var rec recorder
	card := cardJSON(t, nil)
	mux := http.NewServeMux()
	mux.HandleFunc("/whoami", func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, r.Header.Get("Cookie"))
	})
	mux.HandleFunc("/start", func(w http.ResponseWriter, r *http.Request) {
		rec.add(r)
		http.Redirect(w, r, "/.well-known/agent-card.json", http.StatusFound)
	})
	mux.HandleFunc("/.well-known/agent-card.json", func(w http.ResponseWriter, r *http.Request) {
		rec.add(r)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(card)
	})
	srv := httptest.NewTLSServer(mux)
	defer srv.Close()

	client := srv.Client()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(srv.URL)
	jar.SetCookies(u, []*http.Cookie{{Name: "session", Value: "owner-secret", Path: "/"}})
	client.Jar = jar

	// The jar works: a plain request with this client sends the cookie.
	resp, err := client.Get(srv.URL + "/whoami")
	if err != nil {
		t.Fatal(err)
	}
	var who bytes.Buffer
	_, _ = who.ReadFrom(resp.Body)
	resp.Body.Close()
	if !strings.Contains(who.String(), "owner-secret") {
		t.Fatalf("fixture: the jar sends no cookie (%q)", who.String())
	}

	got, err := Fetch(context.Background(), client, srv.URL+"/start")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, card) {
		t.Fatalf("Fetch = %s", got)
	}
	reqs := rec.all()
	if len(reqs) != 2 {
		t.Fatalf("requests = %d, want 2 (one redirect)", len(reqs))
	}
	for _, r := range reqs {
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" || len(r.Cookies()) != 0 {
			t.Errorf("%s sent credentials: %v", r.URL.Path, r.Header)
		}
		if r.Header.Get("Accept") != "application/json" {
			t.Errorf("%s: Accept = %q", r.URL.Path, r.Header.Get("Accept"))
		}
	}
	if client.Jar == nil {
		t.Error("Fetch modified the caller's client")
	}

	// A URL with userinfo is refused before any request; so is a redirect to one.
	before := len(rec.all())
	withUser := strings.Replace(srv.URL, "https://", "https://user:pw@", 1) + "/.well-known/agent-card.json"
	if _, err := Fetch(context.Background(), client, withUser); err == nil {
		t.Error("a card URL with credentials was fetched")
	}
	if len(rec.all()) != before {
		t.Error("a card URL with credentials reached the server")
	}
	mux.HandleFunc("/to-userinfo", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, withUser, http.StatusFound)
	})
	if _, err := Fetch(context.Background(), client, srv.URL+"/to-userinfo"); err == nil {
		t.Error("a redirect to a URL with credentials was followed")
	}
	if len(rec.all()) != before {
		t.Error("a redirect to a URL with credentials reached the server")
	}
}

func TestFetchRefuses(t *testing.T) {
	t.Parallel()
	var hops atomic.Int32
	mux := http.NewServeMux()
	body := func(status int, b string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(b))
		}
	}
	mux.HandleFunc("/404", body(http.StatusNotFound, `{"error":"no"}`))
	mux.HandleFunc("/500", body(http.StatusInternalServerError, `{}`))
	mux.HandleFunc("/204", body(http.StatusNoContent, ``))
	mux.HandleFunc("/array", body(http.StatusOK, `[{"name":"x"}]`))
	mux.HandleFunc("/string", body(http.StatusOK, `"card"`))
	mux.HandleFunc("/null", body(http.StatusOK, `null`))
	mux.HandleFunc("/broken", body(http.StatusOK, `{"name":`))
	mux.HandleFunc("/html", body(http.StatusOK, `<html>{}</html>`))
	mux.HandleFunc("/huge", body(http.StatusOK, `{"x":"`+strings.Repeat("a", MaxCardBytes)+`"}`))
	exact := `{"x":"` + strings.Repeat("a", MaxCardBytes-8) + `"}`
	mux.HandleFunc("/exact", body(http.StatusOK, exact))
	mux.HandleFunc("/loop/", func(w http.ResponseWriter, r *http.Request) {
		hops.Add(1)
		http.Redirect(w, r, r.URL.Path+"x", http.StatusFound)
	})
	srv := httptest.NewTLSServer(mux)
	defer srv.Close()
	ctx := context.Background()

	for _, path := range []string{"/404", "/500", "/204"} {
		if _, err := Fetch(ctx, srv.Client(), srv.URL+path); err == nil || !strings.Contains(err.Error(), "HTTP") {
			t.Errorf("%s: %v, want an HTTP status error", path, err)
		}
	}
	for _, path := range []string{"/array", "/string", "/null", "/broken", "/html"} {
		if _, err := Fetch(ctx, srv.Client(), srv.URL+path); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v, want ErrInvalid", path, err)
		}
	}
	if _, err := Fetch(ctx, srv.Client(), srv.URL+"/huge"); !errors.Is(err, ErrTooLarge) {
		t.Errorf("/huge: %v, want ErrTooLarge", err)
	}
	if got, err := Fetch(ctx, srv.Client(), srv.URL+"/exact"); err != nil || len(got) != MaxCardBytes {
		t.Errorf("/exact: %d bytes, %v", len(got), err)
	}
	if _, err := Fetch(ctx, srv.Client(), srv.URL+"/loop/"); err == nil {
		t.Error("an endless redirect was followed")
	}
	if n := hops.Load(); n != MaxRedirects+1 {
		t.Errorf("requests along the redirect loop = %d, want %d", n, MaxRedirects+1)
	}
	for _, bad := range []string{"", "/relative", "ftp://x/y", "https://"} {
		if _, err := Fetch(ctx, srv.Client(), bad); err == nil {
			t.Errorf("Fetch(%q) succeeded", bad)
		}
	}
	if _, err := Fetch(ctx, nil, srv.URL+"/exact"); err == nil {
		t.Error("Fetch with a nil client succeeded")
	}
}
