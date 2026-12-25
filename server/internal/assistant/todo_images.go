package assistant

import (
	"context"
	"net/http"

	"github.com/shannon0321/jarvis/server/internal/assistant/todo"

	"github.com/shannon0321/jarvis/server/internal/assistant/todo/media"
	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type TodoImage = todo.TodoImage

type todoImageStore interface {
	TodoImageContent(context.Context, string, string) (db.TodoImage, error)
	TodoImageContents(context.Context, string) ([]db.TodoImage, error)
}

var _ todoImageStore = (*db.DB)(nil)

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

func (s *Service) todoImageContent(ctx context.Context, todoID, imageID string) (db.TodoImage, error) {
	if st, ok := s.store().(todoImageStore); ok {
		return st.TodoImageContent(ctx, todoID, imageID)
	}
	t, ok := s.todoNow(todoID)
	if !ok {
		return db.TodoImage{}, db.ErrTodoImageNotFound
	}
	for _, meta := range t.Images {
		if meta.ID == imageID {
			data, ok := t.ImageData[imageID]
			if !ok {
				return db.TodoImage{}, db.ErrTodoImageNotFound
			}
			return db.TodoImage{TodoID: todoID, ID: meta.ID, Mime: meta.Mime, Width: meta.Width, Height: meta.Height,
				Name: meta.Name, Size: len(data), Data: data}, nil
		}
	}
	return db.TodoImage{}, db.ErrTodoImageNotFound
}

func (s *Service) todoImageContents(ctx context.Context, t Todo) ([]db.TodoImage, error) {
	if len(t.Images) == 0 {
		return nil, nil
	}
	if st, ok := s.store().(todoImageStore); ok {
		return st.TodoImageContents(ctx, t.ID)
	}
	out := make([]db.TodoImage, 0, len(t.Images))
	for _, meta := range t.Images {
		data, ok := t.ImageData[meta.ID]
		if !ok {
			return nil, db.ErrTodoImageNotFound
		}
		out = append(out, db.TodoImage{TodoID: t.ID, ID: meta.ID, Mime: meta.Mime, Width: meta.Width, Height: meta.Height,
			Name: meta.Name, Size: len(data), Data: data})
	}
	return out, nil
}

func todoProtoImages(rows []db.TodoImage) []proto.Image { return media.ProtocolImages(rows) }
