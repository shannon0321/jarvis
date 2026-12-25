package gates

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

var (
	// curl flags a gated command passes on that cannot leak the token or reach another host, with whether they take a value.
	gateCurlFlags = map[string]bool{"--url-query": true, "-G": false, "--get": false, "--data-urlencode": true, "-d": true, "--data": true,
		"--data-raw": true, "-o": true, "--output": true, "-i": false, "--include": false, "-m": true, "--max-time": true, "-s": false,
		"-S": false, "-f": false, "--compressed": false, "-H": true, "--header": true, "--upload": true, "-X": true, "--request": true}
	// gateLeakFlags are curl flags that print the request's headers (with the credentials) or rewrite the request.
	gateLeakFlags = map[string]bool{"-v": true, "--verbose": true, "--trace": true, "--trace-ascii": true, "--trace-time": true, "-K": true,
		"--config": true, "--libcurl": true, "-w": true, "--write-out": true, "-D": true, "--dump-header": true}
)

// gateLeakDeny is why a gated call given flag (one of gateLeakFlags) is refused.
func gateLeakDeny(g proto.CommandGate, flag string) string {
	return "Do not give " + g.Command + " curl arguments that print request headers (with credentials) or rewrite the request (" + flag + ")."
}

// ParseGateCall reads `METHOD PATH [BODY] [curl flags]`, the words after a gated command.
func ParseGateCall(g proto.CommandGate, args []string, cwd string) (Call, string, bool) {
	if len(args) < 2 || !httpMethod.MatchString(strings.ToUpper(args[0])) {
		return Call{}, "", false // a subcommand of its own (ol events …): not a call the rules know
	}
	method := strings.ToUpper(args[0])
	path, _, _ := strings.Cut(args[1], "#") // curl never sends a URL fragment, including one after a raw path query.
	route, _, _ := strings.Cut(path, "?")
	// A dollar in the route may be a variable the script expands, which could hide a deletion action or a configured
	// deny rule; only a GET's query may keep one.
	if strings.Contains(route, "$") || strings.Contains(path, "$(") || strings.Contains(path, "`") || strings.Contains(path, "$") && method != "GET" {
		return Call{}, "", false
	}
	c := Call{Method: method}
	if g.PathPrefix != "" {
		path = strings.TrimPrefix(path, g.PathPrefix)
	}
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	c.Path, c.Query, _ = strings.Cut(path, "?")
	queryFlagSeen, queryFragment, get, hasData := false, false, false, false
	rest := args[2:]
	if len(rest) > 0 && (strings.HasPrefix(rest[0], "{") || strings.HasPrefix(rest[0], "[")) {
		c.Body, rest, hasData = rest[0], rest[1:], true
	} else if len(rest) > 0 && strings.HasPrefix(rest[0], "@") {
		c.Body, c.RelFile, rest = ReadBodyFile(rest[0][1:], cwd), !filepath.IsAbs(rest[0][1:]), rest[1:]
		hasData = true
	}
	for i := 0; i < len(rest); i++ {
		f := rest[i]
		if gateLeakFlags[f] {
			return Call{}, gateLeakDeny(g, f), false
		}
		name, val, inline := strings.Cut(f, "=")
		if strings.HasPrefix(f, "-X") && len(f) > 2 { // -XPOST
			name, val, inline = "-X", f[2:], true
		}
		takes, known := gateCurlFlags[name]
		if !known {
			return Call{}, "", false // a positional word would be another URL curl sends the token to
		}
		if takes && !inline {
			if i+1 >= len(rest) {
				return Call{}, "", false
			}
			i++
			val = rest[i]
		}
		switch name {
		case "-X", "--request":
			c.Method = strings.ToUpper(val) // curl takes the last -X
		case "-G", "--get":
			get = true
		case "-H", "--header":
			if h, _, _ := strings.Cut(val, ":"); !slices.Contains(g.Headers, strings.ToLower(strings.TrimSpace(h))) {
				return Call{}, "", false
			}
		case "--upload":
			c.Body = "上传文件 " + val
		case "--url-query":
			if gateCurlQueryExpansionUnknown(val) {
				c.QueryUnknown = true
			}
			query, relative := "", false
			if strings.HasPrefix(val, "+") {
				query = val[1:] // curl's leading plus says the rest is already encoded.
			} else if name, value, found := strings.Cut(val, "="); found {
				// A name is already literal: curl escapes only the value. A leading equals instead marks unnamed content,
				// which it encodes without emitting that equals sign.
				if name != "" {
					query = name + "="
				}
				query += gateCurlQueryEscape(value)
			} else if name, p, file := strings.Cut(val, "@"); file {
				// With no equals, name@file is curl's file form; @file is the same form without a name.
				if p == "-" {
					query = val
					c.QueryUnknown = true
				} else {
					relative = !filepath.IsAbs(p)
					if relative {
						p = filepath.Join(cwd, p)
					}
					b, err := os.ReadFile(p)
					if err != nil {
						return Call{}, "Cannot read the --url-query file " + p + ": " + err.Error(), false
					}
					if len(b) > 0 { // curl adds nothing for an empty file, even when it has a name.
						query = gateCurlQueryEscape(string(b))
						if name != "" {
							query = name + "=" + query
						}
					}
				}
			} else {
				query = gateCurlQueryEscape(val)
			}
			// A literal name or leading-plus content may introduce the final URL's fragment. Unlike a fragment already in
			// the path (which curl parses before applying query flags), everything appended after this marker belongs to
			// that fragment. Escaped values and file contents contain %23 instead and never set this state.
			query, _, hasFragment := strings.Cut(query, "#")
			c.RelFile = c.RelFile || relative
			if queryFragment {
				continue
			}
			if queryFlagSeen {
				// Every later query flag adds a separator, even when the preceding argument was empty or the URL query
				// already ended in one. Empty arguments and files therefore remain visible in the raw query identity.
				c.Query += "&"
			} else if c.Query != "" && !strings.HasSuffix(c.Query, "&") {
				// The first query flag appends to a nonempty URL query, but does not duplicate its trailing separator.
				c.Query += "&"
			}
			c.Query += query
			queryFlagSeen = true
			queryFragment = hasFragment
		case "-d", "--data", "--data-raw", "--data-urlencode":
			hasData = true
			if c.Body == "" {
				c.Body = val
			}
		}
	}
	if get && hasData {
		// Curl moves data into the URL query for -G, including GET/HEAD and even with -X POST, and its combination with
		// --url-query is not the order in which the flags appear. Mark every method Unknown: rule-allowed calls can still
		// go, while larkCheck refuses to create a confirmation grant for a different request.
		c.QueryUnknown = true
		c.DataInQuery = true
	}
	return c, "", true
}

// gateCurlQueryExpansionUnknown reports every shell expansion in a raw --url-query argument. Quote information is gone
// by this point, so even a previously assigned $NAME is unsafe to expand: single quotes would have kept it literal.
// Literal dollars that cannot start an expansion remain data; +a=%24value is the explicit preencoded literal alternative.
func gateCurlQueryExpansionUnknown(raw string) bool {
	if strings.Contains(raw, "`") || shellVarRef.MatchString(raw) {
		return true
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] != '$' || i+1 == len(raw) {
			continue
		}
		next := raw[i+1]
		if next == '{' || next == '(' || next == '[' || next >= '0' && next <= '9' ||
			next >= 'A' && next <= 'Z' || next >= 'a' && next <= 'z' || next == '_' || strings.ContainsRune("*@#?$!-", rune(next)) {
			return true // an unsupported, positional, special, arithmetic or command substitution
		}
		// Every other dollar is literal data (for example the $' in an already quoted reserved-byte argument).
	}
	return false
}

// gateCurlQueryEscape is curl --url-query's form escaping without its leading-plus or @file handling: unreserved bytes
// stay as they are, a space becomes plus, and every other byte becomes a lowercase percent escape. Escaping bytes rather
// than URL-parsing the argument also keeps existing percent signs, ampersands and equals signs from acquiring structure.
func gateCurlQueryEscape(s string) string {
	const hex = "0123456789abcdef"
	var out strings.Builder
	out.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("-_.~", rune(c)) {
			out.WriteByte(c)
		} else if c == ' ' {
			out.WriteByte('+')
		} else {
			out.WriteByte('%')
			out.WriteByte(hex[c>>4])
			out.WriteByte(hex[c&15])
		}
	}
	return out.String()
}

func ReadBodyFile(p, cwd string) string {
	if !filepath.IsAbs(p) {
		p = filepath.Join(cwd, p)
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return "（读不到 " + p + "）"
	}
	return textfmt.Clip(string(b), 4000)
}

var httpMethod = lazyre.New(`^(GET|HEAD|POST|PUT|PATCH|DELETE|OPTIONS)$`)

var (
	// TimeoutArg is the duration of a leading `timeout 20 …` (also read by readsOnlyMemory).
	TimeoutArg = lazyre.New(`^[0-9.]+[smh]?$`)
	// shellVarRef is a $NAME or ${NAME} reference.
	shellVarRef = lazyre.New(`\$\{?([A-Za-z_][A-Za-z0-9_]*)\}?`)
	// CommandNameRe is what safeCommandName lets onto PATH.
	CommandNameRe = lazyre.New(`^[a-z][a-z0-9_-]{0,31}$`)
)
