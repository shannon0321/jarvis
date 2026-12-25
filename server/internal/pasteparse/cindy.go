package pasteparse

import (
	"encoding/json"
	"errors"
	"slices"
)

// CindyProvider is one provider of a cindy provider import (v1: a cindy:// link's JSON, or a provider file's; cindy's
// docs/provider-import-links.md), as far as Persona reads it.
type CindyProvider struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
	Auth struct {
		Method string `json:"method"`
		APIKey string `json:"apiKey"`
	} `json:"auth"`
	Endpoints []CindyEndpoint `json:"endpoints"`
	Models    []CindyModel    `json:"models"`
}

// CindyEndpoint is one of a cindy provider's endpoints: an API (protocol) at an address.
type CindyEndpoint struct {
	Protocol    string         `json:"protocol"`
	BaseURL     string         `json:"baseUrl"`
	RequestPath string         `json:"requestPath"`
	APIKey      string         `json:"apiKey"`
	Headers     map[string]any `json:"headers"`
	Models      []CindyModel   `json:"models"`
}

// CindyModel is a model as cindy lists it: its id alone, or an object.
type CindyModel struct {
	ID                     string   `json:"id"`
	Name                   string   `json:"name"`
	ContextWindow          int      `json:"contextWindow"`
	MaxOutputTokens        int      `json:"maxOutputTokens"`
	Reasoning              *bool    `json:"reasoning"`
	ReasoningEfforts       []string `json:"reasoningEfforts"`
	ReasoningDefaultEffort string   `json:"reasoningDefaultEffort"`
	SupportsImageInput     *bool    `json:"supportsImageInput"`
	SupportsToolCalls      *bool    `json:"supportsToolCalls"`
}

func (m *CindyModel) UnmarshalJSON(b []byte) error {
	if json.Unmarshal(b, &m.ID) == nil {
		return nil
	}
	type plain CindyModel
	var typed *json.UnmarshalTypeError
	if err := json.Unmarshal(b, (*plain)(m)); err != nil && !errors.As(err, &typed) {
		return err
	}
	return nil // a field of another type is left out, as anywhere else in a provider
}

// The cindy endpoint protocols Persona has an API for.
const (
	CindyMessages  = "anthropic-messages"
	CindyResponses = "openai-responses"
	CindyChat      = "openai-chat"
	CindyGoogle    = "google-generative-ai" // no Persona API: an endpoint of it is noted
)

// What cindy v1 defines of a provider's kind and an endpoint's protocol: a note names only these (CindyNamed),
// anything else may be a value pasted into the wrong field. A note names an auth method only as oauth or none.
var (
	CindyKinds     = []string{"custom", "preset", "builtin"}
	CindyProtocols = []string{CindyMessages, CindyResponses, CindyChat, CindyGoogle}
)

// CindyNamed is v when cindy defines it (one of known), else "" (the note goes without a name).
func CindyNamed(v string, known []string) string {
	if slices.Contains(known, v) {
		return v
	}
	return ""
}
