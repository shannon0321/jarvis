package media

import (
	"context"
	"errors"
	"net/http"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/i18n"
)

func RegisterRoutes(handle func(string, http.HandlerFunc), canRead func(*http.Request) bool,
	load func(context.Context) error, content func(context.Context, string, string) (managerstore.TodoImage, error)) {
	handle("GET /api/v1/todos/{id}/images/{image}", func(w http.ResponseWriter, r *http.Request) {
		// Answer devices may draw the same to-do as full ones. An extension gets no media scope (route_scopes.txt).
		if !canRead(r) {
			apierr.Write(w, http.StatusForbidden, i18n.Err("assistant-todos.images_forbidden"))
			return
		}
		if err := load(r.Context()); err != nil {
			apierr.Write(w, http.StatusServiceUnavailable, err)
			return
		}
		img, err := content(r.Context(), r.PathValue("id"), r.PathValue("image"))
		if errors.Is(err, managerstore.ErrTodoImageNotFound) {
			apierr.Write(w, http.StatusNotFound, i18n.Err("assistant-todos.not_found"))
			return
		}
		if err != nil {
			apierr.Write(w, http.StatusInternalServerError, err)
			return
		}
		h := w.Header()
		h.Set("Content-Type", img.Mime)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Cache-Control", "private, no-store")
		_, _ = w.Write(img.Data)
	})
}
