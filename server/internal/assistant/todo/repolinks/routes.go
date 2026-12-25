package repolinks

import (
	"io"
	"net/http"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/repositorywire"
)

func readSet(w http.ResponseWriter, r *http.Request, canWrite func(*http.Request) bool, decode func([]byte) (repositorywire.SetInput, error)) (repositorywire.SetInput, error) {
	if !canWrite(r) {
		return repositorywire.SetInput{}, repositorywire.Problem("readonly")
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 256<<10))
	if err != nil {
		return repositorywire.SetInput{}, repositorywire.Problem("invalid")
	}
	return decode(raw)
}

func (d *Domain) RegisterRoutes(handle func(string, http.HandlerFunc), canWrite func(*http.Request) bool,
	decode func([]byte) (repositorywire.SetInput, error), writeError func(http.ResponseWriter, error)) {
	handle("GET /api/v1/todos/{id}/repositories", func(w http.ResponseWriter, r *http.Request) {
		set, err := d.Read(r.Context(), r.PathValue("id"))
		if err != nil {
			writeError(w, err)
			return
		}
		apierr.WriteJSON(w, set)
	})
	handle("PUT /api/v1/todos/{id}/repositories", func(w http.ResponseWriter, r *http.Request) {
		in, err := readSet(w, r, canWrite, decode)
		if err != nil {
			writeError(w, err)
			return
		}
		set, err := d.Set(r.Context(), r.PathValue("id"), in)
		if err != nil {
			writeError(w, err)
			return
		}
		apierr.WriteJSON(w, set)
	})
}
