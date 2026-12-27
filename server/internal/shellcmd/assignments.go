package shellcmd

import (
	"slices"
	"strings"
	"unicode"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
)

// proxyNames are the proxy variables Claude Code (Node's fetch) reads in either spelling, the lower-case one first; an
// empty value falls through to the other one.
var proxyNames = []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY"}

// ProxySpellings is k's other spelling when k is one of proxyNames in either case, none otherwise.
func ProxySpellings(k string) []string {
	for _, p := range proxyNames {
		switch k {
		case p:
			return []string{strings.ToLower(p)}
		case strings.ToLower(p):
			return []string{p}
		}
	}
	return nil
}

// EnvAssignments is a launcher's own environment (Env), in order: one NAME=value a line, "export " before it is fine,
// a line starting with # is a comment. A value in quotes is what is inside them; one without loses a trailing " # …"
// comment, as in a shell. Lines that are no assignment are skipped: the hub refuses them (checkEnv, the same rules).
func EnvAssignments(raw string) [][2]string {
	var out [][2]string
	for _, line := range strings.Split(raw, "\n") {
		k, v, ok := EnvAssignment(line)
		if ok && k != "" {
			out = append(out, [2]string{k, v})
		}
	}
	return out
}

// EnvAssignment reads one line of a launcher's environment: k "" (and ok) for a blank line or a comment, ok false for a line
// that is no assignment.
func EnvAssignment(line string) (k, v string, ok bool) {
	line = strings.TrimFunc(line, func(r rune) bool { return unicode.IsSpace(r) || r == '\uFEFF' })
	if line == "" || strings.HasPrefix(line, "#") {
		return "", "", true
	}
	line = exportRe.ReplaceAllString(line, "")
	k, v, ok = strings.Cut(line, "=")
	k = strings.TrimSpace(k)
	if !ok || !envNameRe.MatchString(k) {
		return "", "", false
	}
	rest := strings.TrimLeft(v, " \t")
	if rest != v && strings.HasPrefix(rest, "#") {
		return k, "", true // `A= # a note`: empty, as in a shell
	}
	v = rest
	if v != "" && (v[0] == '"' || v[0] == '\'') {
		if end := strings.IndexByte(v[1:], v[0]); end >= 0 {
			return k, v[1 : end+1], true
		}
	}
	for _, sep := range []string{" #", "\t#"} { // a comment after the value
		if i := strings.Index(v, sep); i >= 0 {
			v = v[:i]
		}
	}
	return k, strings.TrimSpace(v), true
}

var envNameRe = lazyre.New(`^[A-Za-z_][A-Za-z0-9_]*$`)

var exportRe = lazyre.New(`^export\s+`)

// WithoutEnv is environ (KEY=value entries) without the variables clear names.
func WithoutEnv(environ, clear []string) []string {
	return slices.DeleteFunc(slices.Clone(environ), func(kv string) bool {
		key, _, _ := strings.Cut(kv, "=")
		for _, c := range clear {
			if p, ok := strings.CutSuffix(c, "*"); ok && strings.HasPrefix(key, p) || key == c {
				return true
			}
		}
		return false
	})
}

// LastModelArg is the model the last -m / --model in args names before a "--" (what follows it is the prompt), "" none.
func LastModelArg(args []string) string {
	return lastFlagValue(args, "--model", "-m")
}

// LastFlagValue returns the last explicit value of flag before the argument separator.
func LastFlagValue(args []string, flag string) string {
	return lastFlagValue(args, flag, "")
}

func lastFlagValue(args []string, flag, short string) string {
	var m string
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "--":
			return m
		case (a == flag || short != "" && a == short) && i+1 < len(args):
			i++
			m = args[i]
		case strings.HasPrefix(a, flag+"="):
			m = strings.TrimPrefix(a, flag+"=")
		}
	}
	return m
}

// EnvNames are the names env (KEY=value entries) sets.
func EnvNames(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		out = append(out, k)
	}
	return out
}
