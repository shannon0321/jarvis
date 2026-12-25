package devices

import (
	"encoding/json"

	"github.com/shannon0321/jarvis/server/internal/devices/inputdelivery"
)

type languageParams[T any] struct {
	inputdelivery.RequestFields
	Language T `json:"prompt_language,omitempty"`
}

// The manager supplies the language; neither clients nor caller-supplied spelling
// variants may choose it. Old nodes ignore this optional display-only field.
func (d *Devices) promptLanguageParams(method string, raw json.RawMessage) (json.RawMessage, error) {
	if method != "session.send" && method != "codex.answer" {
		return raw, nil
	}
	var in languageParams[json.RawMessage]
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, err
	}
	out := languageParams[string]{RequestFields: in.RequestFields}
	if d.opts.PromptLanguage != nil {
		out.Language = d.opts.PromptLanguage()
	}
	if out.Language == "" && in.Language == nil && in.Other != nil { // null still becomes an empty object
		return raw, nil
	}
	return json.Marshal(out)
}
