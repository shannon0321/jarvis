package references

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
)

const maxBodyBytes = 64 << 10

// RegisterRoutes mounts the read-only reference resolution route onto handle.
func (d *Domain) RegisterRoutes(handle func(string, http.HandlerFunc)) {
	handle(assistantwire.ReferencesResolveRoute, d.serveResolve)
}

func (d *Domain) serveResolve(w http.ResponseWriter, r *http.Request) {
	if !assistantwire.FullRole(r) {
		apierr.WriteCode(w, http.StatusForbidden, CodeForbidden, i18n.Err("assistant-references.err_forbidden"))
		return
	}
	var req assistantwire.ReferencesResolveRequest
	if !decodeBody(w, r, &req) {
		return
	}
	out, err := d.Resolve(r.Context(), req)
	if err != nil {
		writeErr(w, err)
		return
	}
	apierr.WriteJSON(w, out)
}

func decodeBody(w http.ResponseWriter, r *http.Request, out any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(out); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			writeErr(w, &Error{Status: http.StatusRequestEntityTooLarge, Code: CodeInvalid, Err: errors.New("request body exceeds 64 KiB")})
			return false
		}
		writeErr(w, invalid("invalid JSON request body: "+err.Error()))
		return false
	}
	if dec.Decode(new(any)) != io.EOF {
		writeErr(w, invalid("request body must contain a single JSON object"))
		return false
	}
	return true
}

func writeErr(w http.ResponseWriter, err error) {
	var e *Error
	if errors.As(err, &e) {
		apierr.WriteCode(w, e.Status, e.Code, e.Err)
		return
	}
	apierr.Write(w, http.StatusInternalServerError, err)
}
