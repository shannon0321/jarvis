package a2acard

import (
	"encoding/base64"
	"encoding/json"
	"slices"
	"testing"
)

// The example of RFC 8785 §3.2.2 with its exact expected output.
func TestCanonicalizeRFC8785Sample(t *testing.T) {
	t.Parallel()
	in := `{
  "numbers": [333333333.33333329, 1E30, 4.50, 2e-3, 0.000000000000000000000000001],
  "string": "\u20ac$\u000F\u000aA'\u0042\u0022\u005c\\\"\/",
  "literals": [null, true, false]
}`
	want := `{"literals":[null,true,false],"numbers":[333333333.3333333,1e+30,4.5,0.002,1e-27],` +
		`"string":"€$\u000f\nA'B\"\\\\\"/"}`
	got, err := Canonicalize([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Fatalf("Canonicalize:\n got %s\nwant %s", got, want)
	}
}

// Property names sort by their UTF-16 code units (RFC 8785 §3.2.3): the emoji (a surrogate pair, 0xD83D…) comes
// before U+FB33, which code point order would put first.
func TestCanonicalizeSortsKeysByUTF16(t *testing.T) {
	t.Parallel()
	in := `{"\u20ac":"Euro Sign","\r":"Carriage Return","\ufb33":"Hebrew Letter Dalet With Dagesh","1":"One",` +
		`"\ud83d\ude00":"Emoji: Grinning Face","\u0080":"Control","\u00f6":"Latin Small Letter O With Diaeresis"}`
	want := "{\"\\r\":\"Carriage Return\",\"1\":\"One\",\"\u0080\":\"Control\"," +
		"\"\u00f6\":\"Latin Small Letter O With Diaeresis\",\"\u20ac\":\"Euro Sign\"," +
		"\"\U0001F600\":\"Emoji: Grinning Face\",\"\ufb33\":\"Hebrew Letter Dalet With Dagesh\"}"
	got, err := Canonicalize([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Fatalf("Canonicalize:\n got %q\nwant %q", got, want)
	}
}

func TestCanonicalizeNumbers(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"1e21":                   "1e+21",
		"1e20":                   "100000000000000000000",
		"1e-7":                   "1e-7",
		"-1e-7":                  "-1e-7",
		"-0":                     "0",
		"-0.0":                   "0",
		"0":                      "0",
		"333333333.33333329":     "333333333.3333333",
		"1E30":                   "1e+30",
		"4.50":                   "4.5",
		"2e-3":                   "0.002",
		"0.000001":               "0.000001",
		"1.0":                    "1",
		"100":                    "100",
		"-1.5":                   "-1.5",
		"0.1":                    "0.1",
		"123e-20":                "1.23e-18",
		"5e-324":                 "5e-324",
		"1.7976931348623157e308": "1.7976931348623157e+308",
		"9007199254740992":       "9007199254740992",
		"295147905179352830000":  "295147905179352830000",
		"1e-400":                 "0",
	} {
		got, err := Canonicalize([]byte("[" + in + "]"))
		if err != nil {
			t.Errorf("%s: %v", in, err)
			continue
		}
		if string(got) != "["+want+"]" {
			t.Errorf("%s: got %s, want [%s]", in, got, want)
		}
	}
	if _, err := Canonicalize([]byte(`[1e400]`)); err == nil {
		t.Error("1e400 (beyond float64) was accepted")
	}
}

func TestCanonicalizeStrings(t *testing.T) {
	t.Parallel()
	// Only '"', '\' and the C0 controls are escaped; everything else, "/", DEL, NBSP, U+2028 and <>& included, is
	// written as itself.
	in := `["\u000f", "\u001f\b\f\t\n\r", "a/b\u007f\u00a0\u2028\u2029<>&", "\ud83d\ude00", "caf\u00e9 东京"]`
	want := "[\"\\u000f\",\"\\u001f\\b\\f\\t\\n\\r\",\"a/b\u007f\u00a0\u2028\u2029<>&\",\"\U0001F600\",\"café 东京\"]"
	got, err := Canonicalize([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Fatalf("Canonicalize:\n got %q\nwant %q", got, want)
	}
}

func TestCanonicalizeNestedAndWhitespace(t *testing.T) {
	t.Parallel()
	got, err := Canonicalize([]byte(" { \"b\" : [ 1 , {\"d\":true,\"c\":null} ,[] ,{}] , \"a\":\"x\" }\n"))
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"a":"x","b":[1,{"c":null,"d":true},[],{}]}`; string(got) != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}

func TestCanonicalizeRefuses(t *testing.T) {
	t.Parallel()
	for name, in := range map[string]string{
		"duplicate key":          `{"a":1,"a":2}`,
		"nested duplicate key":   `{"a":{"b":1,"b":1}}`,
		"invalid UTF-8":          "{\"a\":\"\xff\"}",
		"encoded surrogate":      "{\"a\":\"\xed\xa0\x80\"}",
		"lone high surrogate":    `{"a":"\ud800"}`,
		"lone low surrogate":     `{"a":"\udc00"}`,
		"high then non-low":      `{"a":"\ud800\u0041"}`,
		"lone surrogate in key":  `{"\ud83d":1}`,
		"trailing data":          `{} {}`,
		"trailing garbage":       `{}x`,
		"not JSON":               `{a:1}`,
		"truncated":              `{"a":`,
		"number beyond float64":  `{"a":-1e309}`,
		"empty input":            ``,
		"truncated surrogate":    `{"a":"\ud83d\ude0"}`,
		"escaped quote not ends": `{"a":"\"}`,
	} {
		if got, err := Canonicalize([]byte(in)); err == nil {
			t.Errorf("%s: %q was accepted as %s", name, in, got)
		}
	}
	// An escaped backslash before a "u" is not a \u escape.
	if _, err := Canonicalize([]byte(`{"a":"\\ud800"}`)); err != nil {
		t.Errorf(`"\\ud800": %v`, err)
	}
}

func TestCardSHA256IgnoresFormatting(t *testing.T) {
	t.Parallel()
	a, err := CardSHA256([]byte(`{"name":"A","version":"1.0","n":1.50}`))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := CardSHA256([]byte("{\n  \"version\": \"1.0\",\n  \"n\": 1.5,\n  \"name\": \"A\"\n}"))
	c, _ := CardSHA256([]byte(`{"name":"B","version":"1.0","n":1.5}`))
	if a != b || a == c || len(a) != 64 {
		t.Fatalf("CardSHA256: %s %s %s", a, b, c)
	}
	if _, err := CardSHA256([]byte(`{"a":1,"a":1}`)); err == nil {
		t.Fatal("a card with duplicate keys has a hash")
	}
}

// signatureFor is a signature entry whose protected header names kid (it does not verify: SecurityDiff only reads
// the kid).
func signatureFor(kid string) map[string]any {
	h, _ := json.Marshal(map[string]any{"alg": "ES256", "typ": "JOSE", "kid": kid})
	return map[string]any{"protected": base64.RawURLEncoding.EncodeToString(h), "signature": "AAAA"}
}

func TestSecurityDiff(t *testing.T) {
	t.Parallel()
	base := cardJSON(t, nil)
	for _, tc := range []struct {
		name string
		edit func(m map[string]any)
		want []string
	}{
		{"description", func(m map[string]any) { m["description"] = "Now plans bike routes too." }, nil},
		{"skill", func(m map[string]any) {
			m["skills"] = append(m["skills"].([]any), map[string]any{"id": "x", "name": "X", "description": "", "tags": []any{}})
		}, nil},
		{"formatting and interface order", func(m map[string]any) {
			l := m["supportedInterfaces"].([]any)
			l[0], l[1] = l[1], l[0]
		}, nil},
		{"interface url", func(m map[string]any) {
			m["supportedInterfaces"].([]any)[0].(map[string]any)["url"] = "https://attacker.example/a2a/v1"
		}, []string{"interfaces"}},
		{"interface added", func(m map[string]any) {
			m["supportedInterfaces"] = append(m["supportedInterfaces"].([]any),
				map[string]any{"url": "https://agent.example/grpc", "protocolBinding": "GRPC", "protocolVersion": "1.0"})
		}, []string{"interfaces"}},
		{"interface tenant", func(m map[string]any) {
			m["supportedInterfaces"].([]any)[1].(map[string]any)["tenant"] = "other"
		}, []string{"interfaces"}},
		{"security scheme", func(m map[string]any) {
			m["securitySchemes"] = map[string]any{"bearer": map[string]any{
				"apiKeySecurityScheme": map[string]any{"location": "query", "name": "key"}}}
		}, []string{"securitySchemes"}},
		{"security requirements", func(m map[string]any) { delete(m, "securityRequirements") },
			[]string{"securityRequirements"}},
		{"new signer kid", func(m map[string]any) {
			m["signatures"] = []any{signatureFor("key-1"), signatureFor("key-2")}
		}, []string{"signers"}},
		{"url and signer", func(m map[string]any) {
			m["supportedInterfaces"].([]any)[0].(map[string]any)["url"] = "https://agent.example/v2"
			m["signatures"] = []any{signatureFor("key-9")}
		}, []string{"interfaces", "signers"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			old := cardJSON(t, func(m map[string]any) { m["signatures"] = []any{signatureFor("key-1")} })
			changed := cardJSON(t, func(m map[string]any) {
				m["signatures"] = []any{signatureFor("key-1")}
				if tc.edit != nil {
					tc.edit(m)
				}
			})
			if got := SecurityDiff(old, changed); !slices.Equal(got, tc.want) {
				t.Fatalf("SecurityDiff = %v, want %v", got, tc.want)
			}
			a, err := SecuritySHA256(old)
			if err != nil {
				t.Fatal(err)
			}
			b, err := SecuritySHA256(changed)
			if err != nil {
				t.Fatal(err)
			}
			if (a == b) != (len(tc.want) == 0) {
				t.Fatalf("SecuritySHA256 equal=%v, want changed parts %v", a == b, tc.want)
			}
		})
	}
	// Absent and empty security members are the same; an unreadable card differs in everything.
	empty := cardJSON(t, func(m map[string]any) { m["securitySchemes"] = map[string]any{}; delete(m, "securityRequirements") })
	absent := cardJSON(t, func(m map[string]any) { delete(m, "securitySchemes"); m["securityRequirements"] = []any{} })
	if got := SecurityDiff(empty, absent); got != nil {
		t.Errorf("SecurityDiff(empty, absent) = %v", got)
	}
	if got := SecurityDiff(base, []byte(`{"a":1,"a":2}`)); len(got) != 4 {
		t.Errorf("SecurityDiff with an unreadable card = %v", got)
	}
}
