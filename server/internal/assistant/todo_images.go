package assistant

import (
	"context"
	"net/http"

	"github.com/shannon0321/jarvis/server/internal/assistant/todo"

	"github.com/shannon0321/jarvis/server/internal/assistant/todo/media"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type TodoImage = todo.TodoImage

type todoImageStore interface {
	TodoImageContent(context.Context, string, string) (managerstore.TodoImage, error)
	TodoImageContents(context.Context, string) ([]managerstore.TodoImage, error)
}

var _ todoImageStore = (*managerstore.Store)(nil)

// newTodoImageID makes a UUID when an additive client did not supply one. randomHex is 128 bits from crypto/rand.
func newTodoImageID() string {
	raw := randomHex(16)
	raw = raw[:12] + "4" + raw[13:16] + "8" + raw[17:]
	return raw[:8] + "-" + raw[8:12] + "-" + raw[12:16] + "-" + raw[16:20] + "-" + raw[20:]
}

func (s *Service) todoImageRoutes() {
	media.RegisterRoutes(s.handle, func(r *http.Request) bool {
		return fullRole(r) || r.Header.Get(RoleHeader) == "answer"
	}, func(ctx context.Context) error {
		if err := s.ensureTodosLoaded(ctx); err != nil {
			return errTodosUnavailable
		}
		return nil
	}, s.todoImageContent)
}

func (s *Service) todoImageContent(ctx context.Context, todoID, imageID string) (managerstore.TodoImage, error) {
	if st, ok := s.store().(todoImageStore); ok {
		return st.TodoImageContent(ctx, todoID, imageID)
	}
	t, ok := s.todoNow(todoID)
	if !ok {
		return managerstore.TodoImage{}, managerstore.ErrTodoImageNotFound
	}
	for _, meta := range t.Images {
		if meta.ID == imageID {
			data, ok := t.ImageData[imageID]
			if !ok {
				return managerstore.TodoImage{}, managerstore.ErrTodoImageNotFound
			}
			return managerstore.TodoImage{TodoID: todoID, ID: meta.ID, Mime: meta.Mime, Width: meta.Width, Height: meta.Height,
				Name: meta.Name, Size: len(data), Data: data}, nil
		}
	}
	return managerstore.TodoImage{}, managerstore.ErrTodoImageNotFound
}

func (s *Service) todoImageContents(ctx context.Context, t Todo) ([]managerstore.TodoImage, error) {
	if len(t.Images) == 0 {
		return nil, nil
	}
	if st, ok := s.store().(todoImageStore); ok {
		return st.TodoImageContents(ctx, t.ID)
	}
	out := make([]managerstore.TodoImage, 0, len(t.Images))
	for _, meta := range t.Images {
		data, ok := t.ImageData[meta.ID]
		if !ok {
			return nil, managerstore.ErrTodoImageNotFound
		}
		out = append(out, managerstore.TodoImage{TodoID: t.ID, ID: meta.ID, Mime: meta.Mime, Width: meta.Width, Height: meta.Height,
			Name: meta.Name, Size: len(data), Data: data})
	}
	return out, nil
}

func todoProtoImages(rows []managerstore.TodoImage) []proto.Image { return media.ProtocolImages(rows) }
