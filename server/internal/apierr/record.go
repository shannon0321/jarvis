package apierr

import (
	"bytes"
	"net/http"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
)

// Record buffers a localized handler response for the relayed HTTP transport.
func Record(r *http.Request, s http.Handler, language func() i18n.Lang) assistantwire.HTTPResponse {
	w := &recorder{header: http.Header{}, lang: func() i18n.Lang {
		if l := i18n.FromRequest(r); l != "" {
			return l
		}
		return language()
	}}
	s.ServeHTTP(w, r)
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return assistantwire.HTTPResponse{Status: w.status, Header: w.header, Body: w.body.Bytes()}
}

// recorder keeps a response to send back whole.
type recorder struct {
	header http.Header
	status int
	body   bytes.Buffer
	lang   func() i18n.Lang // the request's language, read only when an error is written (i18n.Carrier)
}

// Lang is the language apierr writes an i18n.Message in.
func (w *recorder) Lang() i18n.Lang {
	if w.lang == nil {
		return ""
	}
	return w.lang()
}

func (w *recorder) Header() http.Header { return w.header }

// Grow makes room for n more bytes of body: a route that knows its answer's size and writes it in pieces
// (writeInboxItems) then fills one buffer instead of growing it step by step.
func (w *recorder) Grow(n int) { w.body.Grow(n) }

func (w *recorder) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.body.Write(p)
}
func (w *recorder) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}
