package repository

import (
	"context"

	"github.com/shannon0321/jarvis/server/internal/repositorywire"
)

// Providers: GitHub and GitLab are built in and work offline as before; an
// extension's repository_providers contribution is the source of the hosts it claims, with the provider id
// ext:<extension>/<contribution>. The manager asks the extension (extmgr/repository_providers.go) and re-checks every
// answer using repositorywire. A transaction never waits on an extension: the service resolves an extension's links first (ResolvedLink).

const (
	GitHub = "github"
	GitLab = "gitlab"
)

// Provider states for clients: available, off (installed but switched off, failing or not running) and missing (the
// stored provider is no longer installed; computed by readers, never listed).
const (
	ProviderAvailable = repositorywire.ProviderAvailable
	ProviderMissing   = "missing"
)

// BuiltinHosts are the hosts Parse maps to the built-in providers. No extension may claim one
// (extension.ReservedRepositoryHosts is the same list; a test keeps them equal).
var BuiltinHosts = []string{"github.com", "www.github.com", "api.github.com", "ssh.github.com", "gitlab.com", "altssh.gitlab.com"}

// LinkLabel is a provider's own word for a link kind (MR for pull_request). Kinds stay issue and pull_request.
type LinkLabel = repositorywire.LinkLabel

// ProviderInfo is one source of repositories, as clients list it (GET /api/v1/assistant/repositories/providers).
type ProviderInfo = repositorywire.ProviderInfo

// Builtins are GitHub and GitLab. Their self-hosted instances are chosen explicitly, as before.
func Builtins() []ProviderInfo {
	return []ProviderInfo{
		{ID: GitHub, Name: "GitHub", Builtin: true, Hosts: []string{"github.com"}, State: ProviderAvailable},
		{ID: GitLab, Name: "GitLab", Builtin: true, Hosts: []string{"gitlab.com"}, State: ProviderAvailable},
	}
}

// Parsed is an address as its provider normalized it. ProviderName is an extension provider's name (the snapshot kept
// beside the identity); DisplayName the provider's own name for the repository. Both are empty for the built-ins.
type Parsed = repositorywire.Parsed

// ProviderError is why an extension provider did not answer.
type ProviderError = repositorywire.ProviderError

// AnswerError is an extension's answer the manager refused; Why says which rule it broke.
type AnswerError = repositorywire.AnswerError

// Extensions is the repository provider contract.
type Extensions = repositorywire.Extensions

// SplitExtensionProvider is the extension and contribution of an ext: provider id; false for the built-ins and for
// anything malformed.
func SplitExtensionProvider(provider string) (extension, contribution string, ok bool) {
	return repositorywire.SplitExtensionProvider(provider)
}

// IsExtensionProvider: provider is a well-formed ext: id.
func IsExtensionProvider(provider string) bool {
	return repositorywire.IsExtensionProvider(provider)
}

// Registry routes an address to its provider: the built-ins here, offline and unchanged, the rest to Extensions
// (nil: no provider extensions).
type Registry struct {
	Extensions Extensions
}

// Providers are the built-ins, then the installed extension providers.
func (r Registry) Providers() []ProviderInfo {
	out := Builtins()
	if r.Extensions != nil {
		out = append(out, r.Extensions.RepositoryProviders()...)
	}
	return out
}

// Provider is the extension provider an address or provider id names. ok is false for the built-ins: an explicit
// github or gitlab, and an address no installed extension claims (the built-in rules decide it, as before).
func (r Registry) Provider(remote, provider string) (ProviderInfo, bool, error) {
	if provider == GitHub || provider == GitLab {
		return ProviderInfo{}, false, nil
	}
	if provider != "" {
		if !IsExtensionProvider(provider) {
			return ProviderInfo{}, false, ErrRemote
		}
		if r.Extensions != nil {
			if info, ok := r.Extensions.RepositoryProvider(provider); ok {
				return info, true, nil
			}
		}
		_, contribution, _ := SplitExtensionProvider(provider)
		return ProviderInfo{}, false, &ProviderError{Code: "no_provider", Provider: contribution}
	}
	host, ok := RemoteHost(remote)
	if !ok || r.Extensions == nil {
		return ProviderInfo{}, false, nil
	}
	info, ok := r.Extensions.RepositoryProviderForHost(host)
	return info, ok, nil
}

// Parse normalizes an address: an explicit github or gitlab, or an address on a host no extension claims, with today's
// offline rules; anything else through its extension (repo.parse).
func (r Registry) Parse(ctx context.Context, remote, provider string) (Parsed, error) {
	info, ok, err := r.Provider(remote, provider)
	if err != nil {
		return Parsed{}, err
	}
	if !ok {
		id, err := Parse(remote, provider)
		return Parsed{Identity: id}, err
	}
	if err := CheckProviderRemote(info, remote); err != nil {
		return Parsed{}, ErrRemote
	}
	if info.State != ProviderAvailable {
		return Parsed{}, &ProviderError{Code: "provider_off", Provider: info.Name}
	}
	return r.Extensions.RepositoryParse(ctx, info.ID, remote)
}

// Link normalizes one link of repo: offline for the built-ins (NormalizeLink), through repo.link for an extension.
func (r Registry) Link(ctx context.Context, repo Identity, in LinkInput) (TaskLink, error) {
	if !IsExtensionProvider(repo.Provider) {
		return NormalizeLink(repo, in)
	}
	if r.Extensions == nil {
		_, contribution, _ := SplitExtensionProvider(repo.Provider)
		return TaskLink{}, &ProviderError{Code: "no_provider", Provider: contribution}
	}
	return r.Extensions.RepositoryLink(ctx, repo, in)
}

// RemoteHost is the lowercase host of an http(s), ssh:// or git@host:path address; false when it has none.
func RemoteHost(remote string) (string, bool) {
	return repositorywire.RemoteHost(remote)
}

// CheckProviderRemote: remote may be sent to the provider that claims info.Hosts: on one of them, with no credentials.
func CheckProviderRemote(info ProviderInfo, remote string) error {
	return repositorywire.CheckProviderRemote(info, remote)
}

// ParseAnswer is repo.parse's answer as the program sent it.
type ParseAnswer = repositorywire.ParseAnswer

// CheckParseAnswer re-checks repo.parse's answer: an https instance on one of the provider's hosts with nothing but an
// authority, a path of plain segments, canonical_url = instance_url/path, a credential-free clone address on its hosts
// and a one-line display name. The identity's provider is info.ID.
func CheckParseAnswer(info ProviderInfo, a ParseAnswer) (Parsed, error) {
	return repositorywire.CheckParseAnswer(info, a)
}

// CheckProviderClone: raw is a credential-free clone address on one of the provider's hosts (https, ssh://git@ or
// git@host:path).
func CheckProviderClone(info ProviderInfo, raw string) error {
	return repositorywire.CheckProviderClone(info, raw)
}
