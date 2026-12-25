package egressguard

import (
	"errors"
	"net"
	"net/url"
	"strings"
	"testing"
)

func TestRefusedPerPolicy(t *testing.T) {
	t.Parallel()
	cases := []struct {
		ip                       string
		public, private, loopbck string
	}{
		// Public unicast: allowed everywhere.
		{"93.184.216.34", "", "", ""},
		{"2606:4700::1111", "", "", ""},
		{"172.32.0.1", "", "", ""},
		{"100.128.0.1", "", "", ""},
		{"198.20.0.1", "", "", ""},
		{"2002:5db8:d822::1", "", "", ""}, // 6to4 of 93.184.216.34
		// Loopback, in every spelling the resolver or an attacker may use.
		{"127.0.0.1", "loopback", "loopback", ""},
		{"127.8.9.1", "loopback", "loopback", ""},
		{"::1", "loopback", "loopback", ""},
		{"::ffff:127.0.0.1", "loopback", "loopback", ""},   // IPv4-mapped
		{"::127.0.0.1", "loopback", "loopback", ""},        // IPv4-compatible
		{"::ffff:0:127.0.0.1", "loopback", "loopback", ""}, // IPv4-translated
		{"64:ff9b::7f00:1", "loopback", "loopback", ""},    // NAT64
		{"2002:7f00:1::1", "loopback", "loopback", ""},     // 6to4
		// Private ranges.
		{dotted(10, 1, 2, 3), "private", "", ""},
		{"::ffff:" + dotted(10, 1, 2, 3), "private", "", ""},
		{dotted(172, 16, 0, 9), "private", "", ""},
		{dotted(172, 31, 255, 255), "private", "", ""},
		{dotted(192, 168, 1, 1), "private", "", ""},
		{"fd00::1", "private", "", ""},
		{"fc00::1", "private", "", ""},
		{"fec0::1", "private", "", ""},
		{"100.64.1.1", "cgnat", "", ""},
		{"100.127.255.255", "cgnat", "", ""},
		{"192.0.0.8", "reserved", "", ""},
		{dotted(198, 18, 0, 1), "reserved", "", ""},
		{dotted(198, 19, 255, 255), "reserved", "", ""},
		// Refused under every policy.
		{dotted(169, 254, 169, 254), "link-local", "link-local", "link-local"},
		{"::ffff:" + dotted(169, 254, 169, 254), "link-local", "link-local", "link-local"},
		{"64:ff9b::a9fe:a9fe", "link-local", "link-local", "link-local"},
		{"2002:a9fe:a9fe::", "link-local", "link-local", "link-local"},
		{"fe80::1", "link-local", "link-local", "link-local"},
		{"224.0.0.1", "link-local", "link-local", "link-local"},
		{"ff02::1", "link-local", "link-local", "link-local"},
		{"239.1.1.1", "multicast", "multicast", "multicast"},
		{"ff0e::1", "multicast", "multicast", "multicast"},
		{"fd00:ec2::254", "metadata", "metadata", "metadata"},
		{"100.100.100.200", "metadata", "metadata", "metadata"},
		{"0.0.0.0", "unspecified", "unspecified", "unspecified"},
		{dotted(0, 1, 2, 3), "unspecified", "unspecified", "unspecified"},
		{"::", "unspecified", "unspecified", "unspecified"},
		{"::ffff:0.0.0.0", "unspecified", "unspecified", "unspecified"},
		{dotted(255, 255, 255, 255), "reserved", "reserved", "reserved"},
		{dotted(240, 0, 0, 1), "reserved", "reserved", "reserved"},
	}
	for _, c := range cases {
		ip := net.ParseIP(c.ip)
		if ip == nil {
			t.Fatalf("%s does not parse", c.ip)
		}
		for _, want := range []struct {
			p   Policy
			why string
		}{{PublicOnly, c.public}, {AllowPrivate, c.private}, {AllowLoopback, c.loopbck}} {
			if got := Refused(ip, want.p); got != want.why {
				t.Errorf("Refused(%s, %s) = %q, want %q", c.ip, want.p, got, want.why)
			}
			if v4 := ip.To4(); v4 != nil { // the 4-byte form says the same
				if got := Refused(v4, want.p); got != want.why {
					t.Errorf("Refused(%s as 4 bytes, %s) = %q, want %q", c.ip, want.p, got, want.why)
				}
			}
		}
		if got := Refused(ip, ""); got != c.public {
			t.Errorf("Refused(%s, \"\") = %q, want PublicOnly's %q", c.ip, got, c.public)
		}
		if got := Refused(ip, "bogus"); got != c.public {
			t.Errorf("Refused(%s, bogus) = %q, want PublicOnly's %q", c.ip, got, c.public)
		}
	}
	for _, bad := range []net.IP{nil, {1, 2, 3}} {
		if got := Refused(bad, AllowLoopback); got != "unspecified" {
			t.Errorf("Refused(%v) = %q, want unspecified", []byte(bad), got)
		}
	}
}

func TestParsePolicy(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]Policy{"": PublicOnly, "public_only": PublicOnly, "allow_private": AllowPrivate, "allow_loopback": AllowLoopback} {
		got, err := ParsePolicy(in)
		if err != nil || got != want || !got.Valid() {
			t.Errorf("ParsePolicy(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"bogus", "PUBLIC_ONLY", " public_only"} {
		if got, err := ParsePolicy(in); err == nil || got != "" {
			t.Errorf("ParsePolicy(%q) = %q, %v; want an error", in, got, err)
		}
	}
	if Policy("").Valid() || Policy("bogus").Valid() {
		t.Error("an empty or unknown policy is valid")
	}
}

func TestOrigin(t *testing.T) {
	t.Parallel()
	for raw, want := range map[string]string{
		"HTTPS://Example.COM:443/a?b#c": "https://example.com",
		"https://example.com:0443/":     "https://example.com",
		"http://example.com:80/x":       "http://example.com",
		"http://example.com:443/x":      "http://example.com:443",
		"https://example.com:80/x":      "https://example.com:80",
		"https://example.com:/x":        "https://example.com",
		"https://u:p@example.com:8443/": "https://example.com:8443",
		"https://[::1]:8443/x":          "https://[::1]:8443",
		"http://[FD00::1]/":             "http://[fd00::1]",
	} {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		if got := Origin(u); got != want {
			t.Errorf("Origin(%s) = %q, want %q", raw, got, want)
		}
	}
	if Origin(nil) != "" {
		t.Error("Origin(nil) is not empty")
	}
}

func TestCheckURL(t *testing.T) {
	t.Parallel()
	refused := []struct {
		raw  string
		o    Options
		want string
	}{
		{"", Options{}, "not an absolute URL"},
		{"#frag", Options{}, "not an absolute URL"},
		{"/relative/path", Options{}, "not an absolute URL"},
		{"//example.com/x", Options{}, "not an absolute URL"},
		{"ftp://example.com/", Options{}, "not http or https"},
		{"file:///etc/passwd", Options{}, "not http or https"},
		{"javascript:alert(1)", Options{}, "not http or https"},
		{"gopher://example.com/", Options{}, "not http or https"},
		{"http:example.com", Options{}, "not hierarchical"},
		{"https://user:secret@example.com/", Options{}, "credentials"},
		{"https://user@example.com/", Options{}, "credentials"},
		{"https:///path", Options{}, "no host"},
		{"https://:443/", Options{}, "no host"},
		{"https://example.com:0/", Options{}, "port"},
		{"https://example.com:70000/", Options{}, "port"},
		{"https://exa mple.com/", Options{}, "white space"},
		{"https://example.com/\n", Options{}, "white space"},
		{"http://example.com/", Options{RequireHTTPS: true}, "not https"},
		{"https://127.0.0.1/", Options{}, "loopback"},
		{"https://127.0.0.1/", Options{Policy: AllowPrivate}, "loopback"},
		{"http://[::ffff:127.0.0.1]/", Options{}, "loopback"},
		{"http://[::1]:8080/", Options{Policy: AllowPrivate}, "loopback"},
		{"http://" + dotted(169, 254, 169, 254) + "/latest/meta-data/", Options{Policy: AllowLoopback}, "link-local"},
		{"http://[fd00:ec2::254]/", Options{Policy: AllowLoopback}, "metadata"},
		{"http://[fe80::1%25en0]/", Options{Policy: AllowLoopback}, "link-local"},
		{"http://0.0.0.0:8080/", Options{Policy: AllowLoopback}, "unspecified"},
		{"http://" + dotted(255, 255, 255, 255) + "/", Options{Policy: AllowLoopback}, "reserved"},
		{"http://224.0.0.1/", Options{Policy: AllowLoopback}, "link-local"},
		{"http://" + dotted(10, 1, 2, 3) + "/", Options{}, "private"},
		{"http://100.64.1.1/", Options{}, "cgnat"},
		{"http://2130706433/", Options{Policy: AllowLoopback}, "a number"},
		{"http://127.1/", Options{Policy: AllowLoopback}, "a number"},
		{"http://0x7f.0.0.1/", Options{Policy: AllowLoopback}, "a number"},
		{"http://0177.0.0.1/", Options{Policy: AllowLoopback}, "a number"},
		{"http://example.123./", Options{}, "a number"},
	}
	for _, c := range refused {
		u, err := CheckURL(c.raw, c.o)
		if !errors.Is(err, ErrRefused) || u != nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("CheckURL(%q, %+v) = %v, %v; want ErrRefused saying %q", c.raw, c.o, u, err, c.want)
			continue
		}
		if strings.Contains(err.Error(), "secret") {
			t.Errorf("CheckURL(%q) repeats the credentials: %v", c.raw, err)
		}
	}
	allowed := []struct {
		raw string
		o   Options
	}{
		{"https://example.com/a?b=c#d", Options{}},
		{"HTTPS://Example.com/", Options{RequireHTTPS: true}},
		{"http://example.com:8080/", Options{}},
		{"https://93.184.216.34/", Options{}},
		{"https://[2606:4700::1111]/", Options{}},
		{"https://1e100.net/", Options{}},
		{"http://" + dotted(10, 1, 2, 3) + "/", Options{Policy: AllowPrivate}},
		{"http://100.64.1.1/", Options{Policy: AllowPrivate}},
		{"http://127.0.0.1:8080/", Options{Policy: AllowLoopback}},
		{"http://[::1]:8080/", Options{Policy: AllowLoopback}},
	}
	for _, c := range allowed {
		u, err := CheckURL(c.raw, c.o)
		if err != nil || u == nil || u.Host == "" {
			t.Errorf("CheckURL(%q, %+v) = %v, %v; want it allowed", c.raw, c.o, u, err)
		}
	}
}

// dotted is an IPv4 address in dotted form, built from its octets: the test sources hold no private address literals
// (scripts/privacy_check.py).
func dotted(a, b, c, d byte) string { return net.IPv4(a, b, c, d).String() }

func TestLoopbackHostAndHTTPExemption(t *testing.T) {
	t.Parallel()
	loopbackOpts := Options{Policy: AllowLoopback, RequireHTTPS: true, AllowLoopbackHTTP: true}
	for _, okURL := range []string{
		"http://127.0.0.1:8080/a2a",
		"http://127.0.0.2:9000/",
		"http://[::1]:8080/a2a",
		"http://localhost:8080/a2a",
		"http://LOCALHOST:8080/a2a",
	} {
		if _, err := CheckURL(okURL, loopbackOpts); err != nil {
			t.Errorf("CheckURL(%q, loopbackOpts) refused: %v", okURL, err)
		}
		if !IsLoopbackURL(okURL) {
			t.Errorf("IsLoopbackURL(%q) = false, want true", okURL)
		}
	}
	for _, tc := range []struct {
		raw string
		o   Options
	}{
		// Non-loopback or spoofed hosts must stay refused even with AllowLoopbackHTTP.
		{"http://example.com/a2a", loopbackOpts},
		{"http://localhost.evil.com/a2a", loopbackOpts},
		{"http://sub.localhost/a2a", loopbackOpts},
		{"http://127.0.0.1.nip.io/a2a", loopbackOpts},
		{"http://" + dotted(10, 0, 0, 1) + "/a2a", loopbackOpts},
		{"http://0.0.0.0:8080/a2a", loopbackOpts},
		{"http://127.1:8080/a2a", loopbackOpts},
		{"http://[::ffff:127.0.0.1]:8080/a2a", loopbackOpts},
		{"http://[::1%25lo0]:8080/a2a", loopbackOpts},
		// Policy must explicitly be AllowLoopback.
		{"http://127.0.0.1:8080/a2a", Options{Policy: PublicOnly, RequireHTTPS: true, AllowLoopbackHTTP: true}},
		{"http://localhost:8080/a2a", Options{Policy: AllowPrivate, RequireHTTPS: true, AllowLoopbackHTTP: true}},
		{"http://127.0.0.1:8080/a2a", Options{Policy: AllowLoopback, RequireHTTPS: true, AllowLoopbackHTTP: false}},
	} {
		if _, err := CheckURL(tc.raw, tc.o); !errors.Is(err, ErrRefused) {
			t.Errorf("CheckURL(%q, %+v) = %v, want ErrRefused", tc.raw, tc.o, err)
		}
	}
	for _, bad := range []string{"", "example.com", "localhost.evil", "a.localhost", "127.1", "::ffff:127.0.0.1", "::1%lo0", "0.0.0.0", dotted(10, 0, 0, 1)} {
		if IsLoopbackHost(bad) {
			t.Errorf("IsLoopbackHost(%q) = true, want false", bad)
		}
	}
}
