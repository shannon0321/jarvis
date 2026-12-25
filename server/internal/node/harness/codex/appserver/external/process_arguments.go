package external

import (
	"regexp"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/herdr"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/nodeclient"
	"github.com/shannon0321/jarvis/server/internal/osproc"
)

// ProcessAdvertisement is the native app-server endpoint and terminal identity.
type ProcessAdvertisement struct {
	Home, Endpoint, Pane, HerdrSession string
}

func processEnvRE(name string) *regexp.Regexp {
	return regexp.MustCompile(`(?:^|[\x00\s])` + name + `=([^\x00\s]+)`)
}

var codexHomePS = lazyre.New(`(?:^|\s)CODEX_HOME=(.*?)(?:\s+[A-Za-z_][A-Za-z_0-9]*=|$)`)

func ProcessArguments(args []string, env string) (ProcessAdvertisement, bool) {
	at := -1
	for i, a := range args {
		if a == "app-server" {
			at = i
			break
		}
	}
	if len(args) == 0 {
		return ProcessAdvertisement{}, false
	}
	if at < 1 && osproc.ProgramName(args[0]) != "codex" { // progName: codex.exe on Windows
		return ProcessAdvertisement{}, false
	}
	p := ProcessAdvertisement{}
	if at >= 1 {
		p.Endpoint = "stdio://"
	}
	herdrEnv := map[string]string{}
	if strings.ContainsRune(env, '\x00') {
		for _, v := range strings.Split(env, "\x00") {
			if strings.HasPrefix(v, "HERDR_PANE_ID=") {
				p.Pane = strings.TrimPrefix(v, "HERDR_PANE_ID=")
			}
			for _, name := range []string{nodeclient.HerdrSessionEnv, nodeclient.HerdrSocketEnv} {
				if value, ok := strings.CutPrefix(v, name+"="); ok {
					herdrEnv[name] = value
				}
			}
			if strings.HasPrefix(v, "CODEX_HOME=") {
				p.Home = strings.TrimPrefix(v, "CODEX_HOME=")
			}
		}
	} else if m := codexHomePS.FindStringSubmatch(env); m != nil {
		p.Home = m[1]
	}
	if p.Pane == "" {
		if m := processEnvRE("HERDR_PANE_ID").FindStringSubmatch(env); m != nil {
			p.Pane = m[1]
		}
		for _, name := range []string{nodeclient.HerdrSessionEnv, nodeclient.HerdrSocketEnv} {
			if m := processEnvRE(name).FindStringSubmatch(env); m != nil {
				herdrEnv[name] = m[1]
			}
		}
	}
	if p.Pane != "" {
		p.HerdrSession = herdr.EnvSession(func(name string) string { return herdrEnv[name] })
	}
	for i := at + 1; i < len(args); i++ {
		if args[i] == "--listen" && i+1 < len(args) {
			p.Endpoint = args[i+1]
			break
		}
		if strings.HasPrefix(args[i], "--listen=") {
			p.Endpoint = strings.TrimPrefix(args[i], "--listen=")
			break
		}
	}
	return p, true
}
