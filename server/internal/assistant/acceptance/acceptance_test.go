package acceptance

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

var clock = func() time.Time { return time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC) }

func TestDeclareRefusesByKindNumberAndArg(t *testing.T) {
	done := []string{"a", "b"}
	cases := []struct {
		name string
		in   []Declared
		want string
	}{
		{"command", []Declared{{Criterion: 1, Kind: "command", Arg: "ls"}}, "kind must be"},
		{"number", []Declared{{Criterion: 3, Kind: KindHTTP, Arg: "https://x.test/a"}}, "not a number from 1 to 2"},
		{"arg", []Declared{{Criterion: 1, Kind: "ci_green", Arg: "x"}}, "kind must be http"},
		{"url", []Declared{{Criterion: 1, Kind: KindHTTP, Arg: "ftp://x"}}, "http or https URL"},
		{"creds", []Declared{{Criterion: 1, Kind: KindHTTP, Arg: "https://u:p@x.test/"}}, "no credentials"},
	}
	for _, c := range cases {
		if _, err := Declare(done, c.in); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
	}
	got, err := Declare(done, []Declared{{Criterion: 2, Kind: KindHTTP, Arg: "https://x.test/h 204 ok"}, {Criterion: 1, Kind: KindHTTP, Arg: "https://x.test/a"}, {Criterion: 1, Kind: KindHTTP, Arg: "https://x.test/a"}})
	if err != nil || len(got) != 2 || got[0].Criterion != "b" || got[1].Criterion != "a" {
		t.Fatalf("declared: %+v %v", got, err)
	}
}

func TestChecksBelongToTheExactTextOfACriterion(t *testing.T) {
	checks := []Check{{Criterion: "a", Kind: KindHTTP, Arg: "https://x.test/a"}, {Criterion: "b", Kind: KindHTTP, Arg: "https://x.test/b"}}
	if got := Align([]string{"a", "b2"}, checks); len(got) != 1 || got[0].Criterion != "a" {
		t.Fatalf("an edited criterion keeps its check: %+v", got)
	}
	if got := Align([]string{"b"}, checks); len(got) != 1 || got[0].Criterion != "b" {
		t.Fatalf("a dropped criterion keeps its check: %+v", got)
	}
	merged, err := Merge([]string{"a", "b"}, checks, []Check{{Criterion: "a", Kind: KindHTTP, Arg: "https://x.test/c"}})
	if err != nil || len(merged) != 2 || merged[0].Criterion != "b" || merged[1] != (Check{Criterion: "a", Kind: KindHTTP, Arg: "https://x.test/c"}) {
		t.Fatalf("merge replaces the named criterion's checks: %+v", merged)
	}
	if Covered([]string{"a", "c"}, checks) || !Covered([]string{"a", "b"}, checks) || Covered(nil, checks) {
		t.Fatal("covered")
	}
}

func TestParseHTTPDefaultsAndLimits(t *testing.T) {
	got, err := ParseHTTP("https://h.test/health")
	if err != nil || got.Status != 200 || got.Contains != "" {
		t.Fatalf("%+v %v", got, err)
	}
	got, _ = ParseHTTP("https://h.test/health 204 all good")
	if got.Status != 204 || got.Contains != "all good" {
		t.Fatalf("%+v", got)
	}
	got, _ = ParseHTTP("https://h.test/health ready")
	if got.Status != 200 || got.Contains != "ready" {
		t.Fatalf("%+v", got)
	}
	for _, bad := range []string{"", "h.test/x", "https://h.test/x 99", "https://h.test/x 600"} {
		if _, err := ParseHTTP(bad); err == nil {
			t.Errorf("%q passed", bad)
		}
	}
}

func fetch(t *testing.T, h HTTP, u string) (Page, error) {
	t.Helper()
	return h.Fetch(context.Background(), u)
}

func TestTheHTTPCheckAgainstAServer(t *testing.T) {
	var hits atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/ok", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Errorf("credentials sent: %v", r.Header)
		}
		_, _ = w.Write([]byte("service ready SECRET-BODY"))
	})
	mux.HandleFunc("/down", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(503) })
	mux.HandleFunc("/big", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("a", MostBody+10) + "tail"))
	})
	mux.HandleFunc("/hop/", func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		n := int(r.URL.Path[len("/hop/")] - '0')
		if n == 0 {
			_, _ = w.Write([]byte("end"))
			return
		}
		http.Redirect(w, r, "/hop/"+string(rune('0'+n-1)), http.StatusFound)
	})
	block := make(chan struct{})
	mux.HandleFunc("/slow", func(w http.ResponseWriter, r *http.Request) { <-block })
	srv := httptest.NewServer(mux)
	defer srv.Close()
	defer close(block)
	h := HTTP{Timeout: 100 * time.Millisecond, testLoopback: true}

	live := h
	cases := []struct {
		arg, state, in, notIn string
	}{
		{srv.URL + "/ok", Met, "answered 200", "SECRET"},
		{srv.URL + "/ok 200 service ready", Met, "required text found", "SECRET"},
		{srv.URL + "/ok 200 missing words", NotMet, "required text not found", "SECRET"},
		{srv.URL + "/down", NotMet, "answered 503 (expected 200)", ""},
		{srv.URL + "/down 503", Met, "answered 503", ""},
		{srv.URL + "/hop/3", Met, "answered 200", ""},
		{srv.URL + "/hop/4", Cannot, "more than 3 redirects", ""},
		{srv.URL + "/slow", Cannot, "cannot be fetched", "SECRET"},
	}
	for _, c := range cases {
		got := Run(context.Background(), []Check{{Criterion: "a", Kind: KindHTTP, Arg: c.arg}}, live, clock)[0]
		if got.State != c.state || !strings.Contains(got.Evidence, c.in) || c.notIn != "" && strings.Contains(got.Evidence, c.notIn) {
			t.Errorf("%s: %+v", c.arg, got)
		}
	}
	page, err := fetch(t, h, srv.URL+"/big")
	if err != nil || len(page.Body) != MostBody {
		t.Fatalf("the body is read to %d bytes: %d %v", MostBody, len(page.Body), err)
	}
	if _, err := fetch(t, h, "ftp://x.test/"); err == nil {
		t.Fatal("ftp fetched")
	}
}

func TestMergeRefusesMoreThanTheMostChecksWithTheirCount(t *testing.T) {
	var current, added []Check
	doneWhen := []string{"a", "b"}
	for i := 0; i < 7; i++ {
		current = append(current, Check{Criterion: "a", Kind: KindHTTP, Arg: fmt.Sprintf("https://h.test/%d", i)})
		added = append(added, Check{Criterion: "b", Kind: KindHTTP, Arg: fmt.Sprintf("https://h.test/b%d", i)})
	}
	got, err := Merge(doneWhen, current, added)
	if err == nil || !strings.Contains(err.Error(), "14 checks") || got != nil {
		t.Fatalf("%v %v", got, err)
	}
	if _, err := Apply(doneWhen, current, []Declared{{Criterion: 2, Kind: KindHTTP, Arg: "https://h.test/x"}}); err != nil {
		t.Fatalf("a declaration that fits: %v", err)
	}
	if got, err := Apply(doneWhen, current, nil); err != nil || len(got) != 7 {
		t.Fatalf("no declaration changes nothing: %v %v", got, err)
	}
}

func TestARunWithNothingOnTheReviewedTodoIsOnlyAcceptedWhileItIsAsItWas(t *testing.T) {
	since := time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC)
	ran := Ran{Pending: true, Since: since, DoneWhen: []string{"a"}, Checks: []Check{{Criterion: "a", Kind: KindHTTP, Arg: "https://x.test/a"}}}
	if !ran.Same(ran) {
		t.Fatal("the same")
	}
	for name, mutate := range map[string]func(r *Ran){
		"state":  func(r *Ran) { r.Pending = false },
		"since":  func(r *Ran) { r.Since = since.Add(time.Nanosecond) },
		"done":   func(r *Ran) { r.DoneWhen = []string{"b"} },
		"checks": func(r *Ran) { r.Checks = nil },
	} {
		o := ran
		mutate(&o)
		if ran.Same(o) {
			t.Errorf("%s changed and the run still holds", name)
		}
	}
}

func TestEvidenceNamesSchemeHostAndPathOnly(t *testing.T) {
	if got := Place("https://u:p@h.test:8443/a/b?token=SECRET#frag"); got != "https://h.test:8443/a/b" {
		t.Fatalf("%q", got)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()
	f := HTTP{Timeout: time.Second, testLoopback: true}
	got := Run(context.Background(), []Check{{Criterion: "a", Kind: KindHTTP, Arg: srv.URL + "/x?token=SECRET"}}, f, clock)[0]
	if got.State != Met || !strings.Contains(got.Evidence, "/x answered 200") {
		t.Fatalf("%+v", got)
	}
	if strings.Contains(got.Evidence, "SECRET") || strings.Contains(got.Evidence, "?") {
		t.Fatalf("%q", got.Evidence)
	}
}

// v4 is an IPv4 address from its octets (the test sources hold no address literals).
func v4(a, b, c, d byte) net.IP { return net.IPv4(a, b, c, d) }

func TestTheHTTPCheckDoesNotReachTheHubsOwnMachine(t *testing.T) {
	for _, c := range []struct {
		ip  net.IP
		why string
	}{
		{v4(127, 0, 0, 1), "loopback"}, {v4(127, 8, 9, 1), "loopback"}, {net.IPv6loopback, "loopback"},
		{v4(169, 254, 169, 254), "link-local"}, {net.ParseIP("fe80::1"), "link-local"}, {v4(169, 254, 169, 254).To16(), "link-local"},
		{v4(0, 0, 0, 0), "unspecified"}, {net.IPv6unspecified, "unspecified"}, {v4(0, 1, 2, 3), "unspecified"},
		{v4(224, 0, 0, 1), "link-local"}, {net.ParseIP("ff02::1"), "link-local"}, {v4(239, 1, 1, 1), "multicast"}, {net.ParseIP("ff0e::1"), "multicast"},
		{v4(10, 1, 2, 3), ""}, {v4(192, 168, 1, 1), ""}, {v4(172, 16, 0, 9), ""}, {net.ParseIP("fd00::1"), ""}, {v4(93, 184, 216, 34), ""}, {net.ParseIP("2606:4700::1111"), ""},
	} {
		if got := Refused(c.ip); got != c.why {
			t.Errorf("%s: %q, want %q", c.ip, got, c.why)
		}
	}
	if got := Refused(net.ParseIP("::ffff:7f00:1")); got != "loopback" { // an IPv4-mapped loopback, as the resolver may spell it
		t.Errorf("mapped loopback: %q", got)
	}
}

// A name is resolved again for every connection, a redirect's included, and the connection goes to the address that was
// checked: a name that answers an allowed address first and the metadata address next is stopped the second time.
func TestAnHTTPNameThatResolvesDifferentlyTheSecondTimeIsStopped(t *testing.T) {
	var resolved atomic.Int32
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.Redirect(w, r, "http://rebind.test:"+r.URL.Query().Get("port")+"/second", http.StatusFound)
	}))
	defer srv.Close()
	port := srv.URL[strings.LastIndex(srv.URL, ":")+1:]
	h := HTTP{testLoopback: true, lookup: func(_ context.Context, host string) ([]net.IP, error) {
		if host != "rebind.test" {
			return []net.IP{net.ParseIP(host)}, nil
		}
		if resolved.Add(1) == 1 {
			return []net.IP{v4(127, 0, 0, 1)}, nil
		}
		return []net.IP{v4(169, 254, 169, 254)}, nil
	}}
	_, err := h.Fetch(context.Background(), "http://rebind.test:"+port+"/first?port="+port)
	if err == nil || !strings.Contains(err.Error(), "link-local") || hits.Load() != 1 || resolved.Load() != 2 {
		t.Fatalf("err %v, hits %d, resolutions %d", err, hits.Load(), resolved.Load())
	}
}

func TestAnHTTPRedirectToTheMetadataAddressIsRefusedAndLoopbackIsRefusedWithoutTheTestOption(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://"+v4(169, 254, 169, 254).String()+"/latest/meta-data/", http.StatusFound)
	}))
	defer srv.Close()
	if _, err := (HTTP{Timeout: time.Second}).Fetch(context.Background(), srv.URL); err == nil || !strings.Contains(err.Error(), "loopback") {
		t.Fatalf("loopback reached: %v", err)
	}
	_, err := (HTTP{Timeout: time.Second, testLoopback: true}).Fetch(context.Background(), srv.URL)
	if err == nil || !strings.Contains(err.Error(), "link-local") {
		t.Fatalf("the redirect was followed: %v", err)
	}
	if _, err := (HTTP{Timeout: time.Second}).Fetch(context.Background(), "http://[::ffff:127.0.0.1]:1/"); err == nil || !strings.Contains(err.Error(), "loopback") {
		t.Fatalf("mapped loopback: %v", err)
	}
}

func TestLegacyPRCheckCannotCoverAnAcceptanceCriterion(t *testing.T) {
	checks := []Check{{Criterion: "merge", Kind: "pr_merged", Arg: ""}, {Criterion: "ci", Kind: "ci_green", Arg: ""}, {Criterion: "deploy", Kind: "deployed", Arg: ""}, {Criterion: "health", Kind: KindHTTP, Arg: "https://example.com/health"}}
	doneWhen := []string{"merge", "ci", "deploy", "health"}
	kept := Align(doneWhen, checks)
	if len(kept) != 1 || kept[0] != checks[3] || Covered(doneWhen, kept) {
		t.Fatalf("active checks = %+v", kept)
	}
}
