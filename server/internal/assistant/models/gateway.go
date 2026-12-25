package models

import (
	"net/url"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"golang.org/x/net/http/httpguts"
)

// CheckGateway is a gateway's base URL: http(s), a host, nothing that carries a credential.
func CheckGateway(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return i18n.Err("assistant-models_launchers.err_base_url")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return i18n.Err("assistant-models_launchers.err_base_url_parts")
	}
	return nil
}

// reservedHeaders are credentials or protocol fields owned by the request builders. User-Agent remains intentionally
// configurable; all other arbitrary HTTP field names follow the standard token and value rules.
func reservedHeader(name string) bool {
	switch strings.ToLower(name) {
	case "host", "content-length", "content-type", "authorization", "x-api-key",
		"anthropic-version", "accept", "accept-encoding", "connection", "transfer-encoding",
		"proxy-authorization", "trailer", "upgrade":
		return true
	}
	return false
}

// CheckHeaders: one "Name: value" a line (ANTHROPIC_CUSTOM_HEADERS); the error never quotes a value.
func CheckHeaders(raw string) error {
	for i, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		name, value, ok := strings.Cut(line, ":")
		name, value = strings.TrimSpace(name), strings.TrimSpace(value)
		if !ok || !httpguts.ValidHeaderFieldName(name) || !httpguts.ValidHeaderFieldValue(value) {
			return i18n.Err("assistant-models_launchers.err_header_line", i18n.Args{"line": i + 1})
		}
		if reservedHeader(name) {
			return i18n.Err("assistant-models_launchers.err_header_reserved", i18n.Args{"name": name})
		}
	}
	return nil
}

// CheckAPITransport rejects proxy settings the manager's direct calls cannot honor. Custom headers are carried by the
// same direct client on test, discovery and inference. Launcher transport settings remain available to the node.
func CheckAPITransport(kind, api, proxy, noProxy string) error {
	if strings.TrimSpace(proxy) == "" && strings.TrimSpace(noProxy) == "" {
		return nil
	}
	if api == "chat" {
		return ErrChatTransport
	}
	if kind == "api" {
		return ErrAPITransport
	}
	return nil
}

// ChatEffortForModel applies the provider's declared model capabilities without treating an empty list as a
// declaration of "no efforts" (empty currently means unknown). NoEffort is explicit and always wins. AllEfforts is
// the direct API's complete list when present; older Efforts-only entries keep off as a separate control.
func ChatEffortForModel(models []proto.ProviderModel, model, effort string) string {
	if effort == "" {
		return ""
	}
	for _, candidate := range models {
		if candidate.ID != model {
			continue
		}
		if candidate.NoEffort {
			return ""
		}
		levels, direct := candidate.Efforts, len(candidate.AllEfforts) > 0
		if direct {
			levels = candidate.AllEfforts
		}
		if len(levels) == 0 {
			return effort
		}
		wanted := effort
		switch strings.ToLower(strings.TrimSpace(effort)) {
		case "off", "none", "disabled":
			if !direct {
				return effort
			}
			wanted = "none"
		}
		if slices.Contains(levels, wanted) {
			return effort
		}
		return ""
	}
	return effort
}

var (
	ErrAPITransport   = i18n.Err("assistant-models_launchers.err_api_transport")
	ErrChatTransport  = i18n.Err("assistant-models_launchers.err_chat_transport")
	ErrRuntimeHeaders = i18n.Err("assistant-models_launchers.err_runtime_headers")
)
