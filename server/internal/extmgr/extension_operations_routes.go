package extmgr

import (
	"encoding/json"
	"net/http"

	"github.com/shannon0321/jarvis/server/internal/extension"
	"github.com/shannon0321/jarvis/server/internal/i18n"
)

// previewWithOperation adds the synchronous operation ID to the presentation
// copy without changing the staged preview or its consent digest.
func previewWithOperation(pv *extension.Preview, op *extOp) any {
	if op == nil {
		return pv
	}
	return struct {
		*extension.Preview
		OperationID string `json:"operation_id"`
	}{pv, op.v.ID}
}

// writeOp localizes a detached snapshot. The stored operation remains the
// canonical source for subscribers in every language.
func (h *Manager) writeOp(w http.ResponseWriter, op *extOp) {
	l := i18n.OfWriter(w)
	v := h.snapshot(op)
	v.Error, v.ErrorDetail = i18n.ExtensionFailureText(l, v.Error, "extension-status.operation_failed")
	for _, step := range v.Steps {
		if m := step.Machines; m != nil {
			for id, text := range m.Errors {
				summary, detail := i18n.ExtensionFailureText(l, text, "extension-status.operation_failed")
				m.Errors[id] = summary
				if detail != "" {
					if m.ErrorDetails == nil {
						m.ErrorDetails = make(map[string]string)
					}
					m.ErrorDetails[id] = detail
				}
			}
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	if raw, err := json.Marshal(map[string]any{"operation": v}); err == nil {
		_, _ = w.Write(raw)
	}
}
