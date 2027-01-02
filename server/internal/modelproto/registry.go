// Package modelproto implements the pure, harness-agnostic HTTP wire protocol drivers used to normalize
// gateway URLs, apply authentication headers, probe endpoints, and parse model discovery responses.
package modelproto

import (
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Driver encapsulates one HTTP inference & discovery wire protocol.
type Driver interface {
	ID() proto.ProtocolID
	LegacyAliases() []string
	DisplayName() string
	NormalizeBaseURL(raw string) string
	SupportedAuth() []proto.AuthScheme
	DefaultAuth() proto.AuthScheme
	// ApplyHeaders sets protocol-specific headers and credential headers (never modifying caller-supplied custom headers
	// unless missing required defaults). When scheme is empty, implementations apply their compatibility behavior.
	ApplyHeaders(h http.Header, scheme proto.AuthScheme, apiKey string, hasBody bool)
	Endpoint(baseURL, path string) string
	ModelsEndpoint(baseURL string) string
	CapabilityProtocol() string
	ProbePath(model string) string
	BuildProbePayload(model string) map[string]any
	VerifyProbeBody(body io.Reader) bool
	// ParseModelsPage parses one /models response page into raw model metadata rows plus pagination state.
	ParseModelsPage(raw []byte) (entries []map[string]any, nextCursor string, hasMore bool, ok bool)
}

// Summary is the wire-safe protocol descriptor returned alongside HarnessDescriptors for Web UI and describe.
type Summary struct {
	ID            proto.ProtocolID   `json:"id"`
	DisplayName   string             `json:"display_name"`
	LegacyAliases []string           `json:"legacy_aliases,omitempty"`
	SupportedAuth []proto.AuthScheme `json:"supported_auth"`
	DefaultAuth   proto.AuthScheme   `json:"default_auth"`
}

var drivers = []Driver{
	anthropicMessagesDriver{},
	openAIResponsesDriver{},
	openAIChatDriver{},
	googleGenAIDriver{},
}

// All returns every registered protocol driver in canonical order.
func All() []Driver { return slices.Clone(drivers) }

// IDs returns all registered canonical ProtocolIDs in declaration order.
func IDs() []proto.ProtocolID {
	out := make([]proto.ProtocolID, 0, len(drivers))
	for _, d := range drivers {
		out = append(out, d.ID())
	}
	return out
}

// IDStrings returns all registered canonical ProtocolID strings.
func IDStrings() []string {
	out := make([]string, 0, len(drivers))
	for _, d := range drivers {
		out = append(out, string(d.ID()))
	}
	return out
}

// Summaries returns wire-safe descriptors for every registered protocol.
func Summaries() []Summary {
	out := make([]Summary, 0, len(drivers))
	for _, d := range drivers {
		out = append(out, Summary{
			ID:            d.ID(),
			DisplayName:   d.DisplayName(),
			LegacyAliases: slices.Clone(d.LegacyAliases()),
			SupportedAuth: slices.Clone(d.SupportedAuth()),
			DefaultAuth:   d.DefaultAuth(),
		})
	}
	return out
}

// For looks up a protocol driver by canonical ProtocolID.
func For(id proto.ProtocolID) (Driver, bool) {
	for _, d := range drivers {
		if d.ID() == id {
			return d, true
		}
	}
	return nil, false
}

// Resolve looks up a protocol driver by canonical ProtocolID or legacy alias ("messages", "responses", "chat", "genai").
func Resolve(raw string) (Driver, bool) {
	norm := proto.NormalizeProtocolID(raw)
	if d, ok := For(norm); ok {
		return d, true
	}
	s := strings.ToLower(strings.TrimSpace(raw))
	for _, d := range drivers {
		if slices.Contains(d.LegacyAliases(), s) {
			return d, true
		}
	}
	return nil, false
}

// NormalizeBaseURL normalizes raw for the named protocol (canonical or legacy alias).
func NormalizeBaseURL(protocol, raw string) string {
	if d, ok := Resolve(protocol); ok {
		return d.NormalizeBaseURL(raw)
	}
	return strings.TrimRight(strings.TrimSpace(raw), "/")
}
