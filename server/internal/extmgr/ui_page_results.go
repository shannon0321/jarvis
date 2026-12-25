package extmgr

import (
	"encoding/json"
	"net/url"

	"github.com/shannon0321/jarvis/sdk/go/wire"
	"github.com/shannon0321/jarvis/server/internal/extension"
	"github.com/shannon0321/jarvis/server/internal/extension/uistream"
)

// pageResult checks the presentation-only schema and the existing native gates.
// Keep original bytes: optional false/empty properties are not DTO serialization.
func pageResult(s *pageSession, raw json.RawMessage) (json.RawMessage, error) {
	if len(raw) == 0 {
		return nil, nil
	} // older process bridges had no presentation result
	if err := uistream.ValidateActionResult(raw); err != nil {
		return nil, err
	}
	var result extension.ActionResult
	if err := json.Unmarshal(raw, &result); err != nil {
		return nil, err
	}
	if err := checkPushes(s.manifest, s.item, nil, result.Push); err != nil {
		return nil, err
	}
	if result.OpenURL != "" {
		target, err := url.Parse(result.OpenURL)
		if err != nil || target.User != nil {
			return nil, pageError("invalid")
		}
		if err := checkOpenURL(s.extension, s.item, "", result.OpenURL); err != nil {
			return nil, err
		}
	}
	if err := wire.CheckLines(result.Lines); err != nil {
		return nil, err
	}
	return append(json.RawMessage(nil), raw...), nil
}

// pageReceipt holds the accepted result separately from each delivery's request ID.
// The body fingerprint belongs only to the local replay check.
type pageReceipt struct {
	wire.UIStreamReceipt
	Result json.RawMessage `json:"result,omitempty"`
	body   [32]byte
}
