package gates

import (
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
)

// PassHeader: a header of a request through a gate proxy (the command gates' or an effect broker's) that goes on to
// the API. A credential of the sender's own, cookies and forwarding headers stay here.
func PassHeader(name string, allowed []string) bool {
	switch name = strings.ToLower(name); name {
	case "accept", "accept-encoding", "accept-language", "content-type", "user-agent", "origin", "range", "if-none-match",
		"if-modified-since":
		return true
	}
	return name != "authorization" && slices.Contains(allowed, name)
}

var authRef = lazyre.New(`\$\{([A-Z_][A-Z0-9_]*)\}`)

// AuthValue is a gate's Auth.Value with its credentials filled in from env.
func AuthValue(tmpl string, env map[string]string) string {
	return authRef.ReplaceAllStringFunc(tmpl, func(m string) string { return env[m[2:len(m)-1]] })
}

// AuthRefs are the names of the credentials tmpl (an Auth.Value) fills in: the ones its proxy adds, never the process.
func AuthRefs(tmpl string) []string {
	var names []string
	for _, m := range authRef.FindAllStringSubmatch(tmpl, -1) {
		names = append(names, m[1])
	}
	return names
}
