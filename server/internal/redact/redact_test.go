package redact

import (
	"strings"
	"testing"
	"unicode"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
)

// cases are lines and what Text makes of them with the mark ***; want "" keeps the line as it is.
var cases = []struct{ in, want string }{
	{"", ""},
	{"nothing to hide", ""},
	// name: value
	{"AuThOrIzAtIoN: abcdef123", "AuThOrIzAtIoN: ***"},
	{"Authorization: Bearer abcdefghijklmnop", "Authorization: ***"},
	{"Authorization: Basic dXNlcjpwYXNz", "Authorization: ***"},
	{`"authorization": "Basic dXNlcjpwYXNz"`, `"authorization": "***"`},
	{"curl -H 'Authorization: Bearer abcDEF123' now", "curl -H 'Authorization: ***' now"},
	{"Cookie: session=abcdef123; theme=dark", "Cookie: ***; theme=dark"},
	{"ToKeN=abc rest", "ToKeN=*** rest"},
	{`{"password":"hunter2"}`, `{"password":"***"}`},
	{`{"password": "two words and a \" quote", "user": "ada"}`, `{"password": "***", "user": "ada"}`},
	{`{"body":"{\"api_key\":\"abc def\",\"n\":1}"}`, `{"body":"{\"api_key\":\"***\",\"n\":1}"}`},
	{`password: "cut off he`, `password: "***`},
	{"access_key = 'abcdef12'", "access_key = '***'"},
	{`PGPASSWORD="my pass phrase" psql`, `PGPASSWORD="***" psql`},
	{"MYSQL_PWD=pw1 GITHUB_TOKEN: ghx1 X-Auth-Token: abc1 GH_PAT=x", "MYSQL_PWD=*** GITHUB_TOKEN: *** X-Auth-Token: *** GH_PAT=***"},
	{"aws_secret_access_key=wJalrXUtnFEMI/K7MDENG/bPx", "aws_secret_access_key=***"},
	{"GET https://example.com/a?sig=abc&key=xyz&page=2", "GET https://example.com/a?sig=***&key=***&page=2"},
	{"to\u212aen=abcdef123", "to\u212aen=***"},   // U+212A (Kelvin sign) folds into k
	{"\u017fecret=abcdef123", "\u017fecret=***"}, // U+017F (long s) folds into s
	{"\xff\xfetoken=abcdef\xc5", "\xff\xfetoken=***"},
	{`{"accessToken":"abc","clientSecret":"x y"}`, `{"accessToken":"***","clientSecret":"***"}`},
	{"mytoken=abc xApiKey: abc", "mytoken=*** xApiKey: ***"},
	{"GET /x?\u212aey=abc", "GET /x?\u212aey=***"},
	// options
	{"mysql --password hunter2 -h db", "mysql --password *** -h db"},
	{"mysql --password='a b' db", "mysql --password='***' db"},
	{`gpg --passphrase "a b c" x`, `gpg --passphrase "***" x`},
	{"tool --api-key abc --token def", "tool --api-key *** --token ***"},
	{"tool --clientSecret abc --private-key 12", "tool --clientSecret *** --private-key ***"},
	{"tool --token --verbose", ""},
	{"curl -u admin:hunter2 https://example.com", "curl -u admin:*** https://example.com"},
	{"id -u admin", ""},
	// addresses
	{"dial socks5://ada:pw@proxy.example.com:1080/x", "dial socks5://ada:***@proxy.example.com:1080/x"},
	{"clone https://0a1b2c3d4e@git.example.com/a", "clone https://***@git.example.com/a"},
	{"clone ssh://git@git.example.com/a", ""},
	{"open https://example.com/a@b", ""},
	// forms
	{"sent with BeArEr abcdefgh", "sent with BeArEr ***"},
	{"use Basic dXNlcjpwYXNz here", "use Basic *** here"},
	{"my key is sk-abc123def456 ok", "my key is *** ok"},
	{"ghp_0123456789abcdef", "***"},
	{"jd_0123456789abcdef0123456789abcdef", "***"},
	{"jwt eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.sig", "jwt ***"},
	// not secrets
	{"basic authentication is required, then the token expiration time", ""},
	{"claude: auth: not signed in", ""},
	{"keyboard: x monkey=3 sort_key=name max_tokens=4096 PASSWORD_FILE=/run/x OLDPWD=/tmp", ""},
	{"monkey keyboard tokenizer design signal secretary", ""},
	{"see internal/assistant/downlink/pending.go --path /srv/app now", ""},
	{"id 0123456789abcdef0123456789abcdef", ""},
}

func TestText(t *testing.T) {
	for _, c := range cases {
		want := c.want
		if want == "" {
			want = c.in
		}
		got := Text(c.in, "***")
		if got != want {
			t.Errorf("%q\n got %q\nwant %q", c.in, got, want)
		}
		if again := Text(got, "***"); again != got {
			t.Errorf("%q changes again: %q", got, again)
		}
		checkTrigger(t, c.in)
	}
}

func TestStrictAlsoTakesWhatOnlyLooksRandom(t *testing.T) {
	for in, want := range map[string]string{
		"x 3f9a8b7c6d5e4f3a2b1c0d9e8f7a6b5c4d3e2f1a y":  "x ? y",
		"blob QWxhZGRpbjpvcGVuIHNlc2FtZQ1234567890abcd": "blob ?",
		"InboxViewModelLoadMoreItemsUseCaseImpl failed": "InboxViewModelLoadMoreItemsUseCaseImpl failed",
		"password=x": "password=?",
	} {
		if got := Strict(in, "?"); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

// checkTrigger fails when a pattern matches text that suspect lets pass.
func checkTrigger(t *testing.T, s string) {
	t.Helper()
	for i, re := range []*lazyre.Regexp{userPassword, userToken, named, shortNamed, option, optionUser, bearer, scheme, known} {
		if re.MatchString(s) && !suspect(s) {
			t.Errorf("pattern %d matches %q, which holds no trigger", i, s)
		}
	}
}

func FuzzAMatchHoldsATrigger(f *testing.F) {
	for _, c := range cases {
		f.Add(c.in)
	}
	f.Fuzz(checkTrigger)
}

// The triggers are looked for in ASCII, case aside, plus the two runes suspect knows: no other rune may fold into an
// ASCII letter, or (?i) would match a word suspect does not see.
func TestOnlyTwoRunesFoldIntoASCIILetters(t *testing.T) {
	for r := rune(0x80); r <= unicode.MaxRune; r++ {
		for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
			if f < 0x80 && unicode.IsLetter(f) && r != '\u017f' && r != '\u212a' {
				t.Errorf("%U folds into %q: suspect must look for it", r, f)
			}
		}
	}
}

var sink string

const plainShort = "2026-11-09T10:02:03.456Z INFO connector synced 42 messages from inbox in 315ms, cursor moved to 18734 (page 4)"

var plainLong = "[" + strings.Repeat(`{"id":1234,"name":"report-weekly","state":"done","items":[1,2,3],"path":"/var/lib/app/data/file.json"},`, 34) + "]"

// Most of what a program logs holds no secret: it costs one pass and no copy.
func TestPlainTextIsNotCopied(t *testing.T) {
	for _, line := range []string{plainShort, plainLong} {
		if n := testing.AllocsPerRun(100, func() { sink = Text(line, "***") }); n != 0 {
			t.Errorf("%d bytes without a secret: %v allocations, want 0", len(line), n)
		}
	}
}

func BenchmarkText(b *testing.B) {
	for name, line := range map[string]string{"plain_short": plainShort, "plain_long": plainLong,
		"with_secret": "GET /api/v1/feed?token=abcdef0123456789&page=2 sent with Authorization: Bearer abcdefghijklmnopqrstuvwxyz"} {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				sink = Text(line, "***")
			}
		})
	}
}
