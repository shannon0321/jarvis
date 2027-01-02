package launcherbind

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/extension/sandbox"
	"github.com/shannon0321/jarvis/server/internal/modelhttp"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/shellcmd"
)

const (
	codexHeaderBindingsEnv = "PERSONA_CODEX_HEADER_BINDINGS"
	openCodeSessionEnv     = modelhttp.OpenCodeSessionEnv
)

// CodexDeps injects Codex-specific profile helpers from the node composition root.
type CodexDeps struct {
	ResolveBinary     func(home string, systemDirs []string) (string, error)
	ChoosesProvider   func(args []string) bool
	ClearEnvironment  func(l proto.ManagedLauncher) []string
	SandboxInnerCheck func(argv, env []string, cwd, home string) *sandbox.StatusReason
}

type codexBinder struct {
	deps CodexDeps
}

func newCodexBinder(deps CodexDeps) RuntimeBinder {
	return codexBinder{deps: deps}
}

func (codexBinder) HarnessID() string { return "codex" }

func (b codexBinder) ResolveBinary(home string, systemDirs []string) (string, error) {
	if b.deps.ResolveBinary != nil {
		return b.deps.ResolveBinary(home, systemDirs)
	}
	return "codex", nil
}

func (codexBinder) DetectOwnService(ctx context.Context, probe OwnServiceProbe) proto.OwnServiceState {
	st := proto.OwnServiceState{Agent: "codex"}
	if probe == nil {
		return st
	}
	if probe.HasUserLauncher(ctx, "codex") {
		st.Known, st.Own, st.Via = true, true, "launcher"
		return st
	}
	loggedIn, known := probe.RunLoginCheck(ctx, "command -v codex >/dev/null 2>&1 || exit 3; codex login status </dev/null")
	st.Known = known
	if loggedIn {
		st.Own, st.Via = true, "login"
	}
	return st
}

func (b codexBinder) Environment(bundle proto.LaunchBundle) ([]string, []string) {
	var env []string
	if base := proto.APIBaseURL(bundle.BaseURL, string(proto.ProtocolOpenAIResponses)); base != "" {
		env = append(env, "OPENAI_BASE_URL="+base)
	}
	if bundle.APIKey != "" {
		env = append(env, "OPENAI_API_KEY="+bundle.APIKey)
	}
	env = withProxyEnv(env, bundle.Proxy, bundle.NoProxy)
	env = withCustomEnv(env, bundle.Env)
	env = withCodexHeaders(env, bundle.Headers)
	if effectiveBase := shellcmd.EnvValue(env, "OPENAI_BASE_URL"); modelhttp.OpenCodeGo(effectiveBase) && shellcmd.EnvValue(env, openCodeSessionEnv) == "" {
		session := cmp.Or(modelhttp.OpenCodeSessionHeaderValue(bundle.Headers), modelhttp.OpenCodeSessionID("launcher:"+cmp.Or(bundle.BindingID, effectiveBase)))
		env = append(env, openCodeSessionEnv+"="+session)
	}
	var clear []string
	if b.deps.ClearEnvironment != nil {
		clear = b.deps.ClearEnvironment(ToManagedLauncher(bundle))
	}
	if !slices.Contains(clear, openCodeSessionEnv) {
		clear = append(clear, openCodeSessionEnv)
	}
	return env, clear
}

func (b codexBinder) BuildArgv(bundle proto.LaunchBundle, bc BindContext, resolvedEnv []string, _ string) []string {
	cleanRespArgs := slices.Clone(bundle.Args)
	hasModel := hasFlagBeforeDashDash(bc.CallerArgs, "-m", "--model")
	if hasModel {
		cleanRespArgs = withoutModelArgs(cleanRespArgs)
	} else {
		hasModel = hasFlagBeforeDashDash(cleanRespArgs, "-m", "--model")
	}
	argv := append([]string{"codex"}, cleanRespArgs...)
	combinedArgs := append(slices.Clone(cleanRespArgs), bc.CallerArgs...)
	argv = insertBeforeDashDash(argv, b.providerArgs(combinedArgs, resolvedEnv, bc.CodexCatalog))
	model := cmp.Or(bc.Model, bundle.DefaultModel)
	if model != "" && !hasModel {
		argv = insertBeforeDashDash(argv, []string{"-m", model})
	}
	return append(argv, bc.CallerArgs...)
}

func (b codexBinder) providerArgs(args, env []string, catalog string) []string {
	base := shellcmd.EnvValue(env, "OPENAI_BASE_URL")
	if base == "" {
		return nil
	}
	if b.deps.ChoosesProvider != nil && b.deps.ChoosesProvider(args) {
		return nil
	}
	q := func(s string) string { raw, _ := json.Marshal(s); return string(raw) }
	provider := "{name=" + q("Persona launcher") + ",base_url=" + q(base) + `,wire_api="responses"`
	if shellcmd.EnvValue(env, "OPENAI_API_KEY") != "" {
		provider += `,env_key="OPENAI_API_KEY"`
		if catalog != "" {
			provider += ",model_catalog_url=" + q(catalog)
		}
	}
	bindings := codexHeaderBindings(env)
	if modelhttp.OpenCodeGo(base) && shellcmd.EnvValue(env, openCodeSessionEnv) != "" {
		explicit := false
		for name := range bindings {
			if strings.EqualFold(name, modelhttp.OpenCodeSessionHeader) {
				explicit = true
				break
			}
		}
		if !explicit {
			bindings[modelhttp.OpenCodeSessionHeader] = openCodeSessionEnv
		}
	}
	if len(bindings) > 0 {
		names := make([]string, 0, len(bindings))
		for name := range bindings {
			names = append(names, name)
		}
		sort.Strings(names)
		entries := make([]string, 0, len(names))
		for _, name := range names {
			entries = append(entries, q(name)+"="+q(bindings[name]))
		}
		provider += `,env_http_headers={` + strings.Join(entries, ",") + `}`
	}
	return []string{"-c", `model_provider="persona-launcher"`, "-c", "model_providers.persona-launcher=" + provider + "}"}
}

func (codexBinder) Overlays(proto.LaunchBundle) (map[string]any, []OverlayFile) {
	return nil, nil
}

func (b codexBinder) SandboxInnerCheck(argv, env []string, cwd, home string) *sandbox.StatusReason {
	if b.deps.SandboxInnerCheck != nil {
		return b.deps.SandboxInnerCheck(argv, env, cwd, home)
	}
	return nil
}

func withCodexHeaders(env []string, raw string) []string {
	headers := providerHeadersMap(raw)
	if len(headers) == 0 {
		return env
	}
	used := make(map[string]bool, len(env))
	for _, name := range shellcmd.EnvNames(env) {
		used[name] = true
	}
	env = slices.DeleteFunc(env, func(kv string) bool { return strings.HasPrefix(kv, codexHeaderBindingsEnv+"=") })
	names := make([]string, 0, len(headers))
	for name := range headers {
		names = append(names, name)
	}
	sort.Strings(names)
	bindings := make([]string, 0, len(names))
	for _, name := range names {
		sum := sha256.Sum256([]byte(strings.ToLower(name)))
		variable := fmt.Sprintf("PERSONA_CODEX_HEADER_%x", sum)
		for used[variable] {
			variable += "X"
		}
		used[variable] = true
		env = append(env, variable+"="+headers[name])
		bindings = append(bindings, name+"\t"+variable)
	}
	return append(env, codexHeaderBindingsEnv+"="+strings.Join(bindings, "\n"))
}

func codexHeaderBindings(env []string) map[string]string {
	bindings := map[string]string{}
	for _, line := range strings.Split(shellcmd.EnvValue(env, codexHeaderBindingsEnv), "\n") {
		if name, variable, ok := strings.Cut(line, "\t"); ok && name != "" && variable != "" {
			bindings[name] = variable
		}
	}
	return bindings
}
