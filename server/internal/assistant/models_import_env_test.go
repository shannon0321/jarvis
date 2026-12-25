package assistant

import (
	"reflect"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistant/models"
	"github.com/shannon0321/jarvis/server/internal/assistant/models/importenv"
)

// A proxy whose user and password Go's URL parser refuses (Node takes them), one without a scheme and one starting
// with // still carry a password: in every spelling the proxy is left empty and the variable named as a credential,
// and no part of the password reaches the preview. A plain proxy is imported.
func TestImportProxyCredentialsGoCannotParse(t *testing.T) {
	for i, c := range []struct{ value, password string }{
		{"http://user:Ab^9{x@proxy.example:8080", "Ab^9{x"},
		{"user:Sch3m3less-pw@proxy.example:8080", "Sch3m3less-pw"},
		{"//user:Rel4tive-pw@proxy.example:8080", "Rel4tive-pw"},
	} {
		spelling := importenv.ProxyVars[i%len(importenv.ProxyVars)]
		alias := zshrcAlias{Alias: "pcc", Command: "claude", Env: map[string]string{"ANTHROPIC_BASE_URL": "https://gw.example.com",
			"ANTHROPIC_API_KEY": importKeyA, "ANTHROPIC_MODEL": "m", spelling: c.value}}
		g := models.NewImportGroup("m1", alias, "https://gw.example.com")
		if g.Proxy != "" || g.HasEnv || !reflect.DeepEqual(g.SkippedEnv, []importenv.Skipped{{Name: spelling, Reason: "credential"}}) {
			t.Fatalf("%s=%s: proxy %q has env %t skipped %+v", spelling, c.value, g.Proxy, g.HasEnv, g.SkippedEnv)
		}
		_, mux := importTestHub(t, []zshrcAlias{alias}, nil)
		r := importRequest(mux, "GET", "")
		if r.Code != 200 || strings.Contains(r.Body.String(), c.password) || !strings.Contains(r.Body.String(), `"name":"`+spelling+`","reason":"credential"`) {
			t.Fatalf("%s: %d %s", c.value, r.Code, r.Body.String())
		}
	}
	plain := zshrcAlias{Alias: "pcc", Command: "claude", Env: map[string]string{"HTTPS_PROXY": "http://proxy.example:8080"}}
	if g := models.NewImportGroup("m1", plain, "https://gw.example.com"); g.Proxy != "http://proxy.example:8080" || g.SkippedEnv != nil {
		t.Fatalf("plain proxy: %q %+v", g.Proxy, g.SkippedEnv)
	}
}
